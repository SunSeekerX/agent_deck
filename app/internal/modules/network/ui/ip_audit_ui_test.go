package ui

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestIPAuditHeadlessRenderMultiLocaleAndZeroUntracked(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)

	for _, tc := range []struct {
		locale string
		dark   bool
	}{
		{"zh-Hans", true},
		{"en", false},
		{"ar", true},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			i18n.SetActive(tc.locale)
			h := newMockNetworkHost(t, true)
			h.locale = tc.locale
			mod := New()
			if err := mod.Init(h); err != nil {
				t.Fatalf("Init: %v", err)
			}
			mod.OnNavigate("ip_audit")
			if mod.netTab != netTabIPAudit {
				t.Fatalf("expected netTabIPAudit, got %d", mod.netTab)
			}

			pal := uikit.PaletteFor(tc.dark)
			dir := ui.LeftToRight
			if i18n.IsRTL(tc.locale) {
				dir = ui.RightToLeft
			}
			tt := ui.NewTesterWith(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.SurfaceSub)).Direction(dir).Children(func() {
					mod.Render(pal)
				})
			}, 1280, 800, ui.TesterOptions{
				Dark: tc.dark,
				Now:  time.Date(2026, 12, 13, 0, 30, 0, 0, time.UTC),
			})
			tt.SetLocale(tc.locale)
			tt.Frame()
			tt.Advance(60 * time.Millisecond)
			tt.Frame()

			if got := tt.Untracked(); len(got) != 0 {
				t.Fatalf("locale %s had %d untracked signal reads: %v", tc.locale, len(got), got)
			}
			if outDir := strings.TrimSpace(os.Getenv("AGENT_DECK_CAPTURE_IP_AUDIT")); outDir != "" {
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					t.Fatalf("mkdir capture dir: %v", err)
				}
				if img := tt.Image(); img != nil {
					f, err := os.Create(filepath.Join(outDir, "ip_audit_"+tc.locale+".png"))
					if err != nil {
						t.Fatalf("create png: %v", err)
					}
					_ = png.Encode(f, img)
					_ = f.Close()
				}
			}

			mod.OnNavigate(netTabDiag)
			tt.Frame()
			if got := tt.Untracked(); len(got) != 0 {
				t.Fatalf("diag exit audit card had %d untracked signal reads: %v", len(got), got)
			}
		})
	}
}

func waitUIState(t *testing.T, h *mockNetworkHost, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ok := false
		h.UpdateUI(func() {
			ok = cond()
		})
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for UI state condition")
}

// TestIPAuditConcurrentCurrentExitDuringBatchDoesNotCorruptOrDropRows 覆盖 P1-4 与 P3-18（无数据竞争）
func TestIPAuditConcurrentCurrentExitDuringBatchDoesNotCorruptOrDropRows(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newMockNetworkHost(t, false)
	h.locale = "zh-Hans"
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}

	batchStarted := make(chan struct{})
	releaseBatch := make(chan struct{})
	mod.ipAuditBatchRunner = func(_ context.Context, inputs []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, onProgress func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		close(batchStarted)
		<-releaseBatch
		out := make([]netcheck.IPAuditResult, len(inputs))
		for i, in := range inputs {
			out[i] = netcheck.IPAuditResult{
				Input:            in,
				Status:           netcheck.CNSendClean,
				ReasonCode:       "geo_consensus_overseas",
				ResolvedIP:       in.Target,
				ConsensusCountry: "US",
				CheckedAt:        time.Now(),
			}
			if onProgress != nil {
				onProgress(netcheck.IPAuditProgress{
					Done:   i + 1,
					Total:  len(inputs),
					Index:  i,
					Latest: out[i],
				})
			}
		}
		return out
	}
	mod.ipAuditSingleRunner = func(_ context.Context, in netcheck.IPAuditInput, _ netcheck.IPAuditOptions) netcheck.IPAuditResult {
		return netcheck.IPAuditResult{
			Input:             in,
			Status:            netcheck.CNSendSuspected,
			ReasonCode:        "channel_google_cn_unproven_exit",
			LiveMode:          true,
			ResolvedIP:        "38.147.160.22",
			YouTubeRegionCode: "CN",
			CheckedAt:         time.Now(),
		}
	}

	h.UpdateUI(func() {
		mod.JumpToIPAudit("1.1.1.1", "8.8.8.8", "9.9.9.9")
	})
	<-batchStarted

	// 批量运行期间触发「检测当前出口」，在头部插入当前出口记录
	h.UpdateUI(func() {
		mod.StartCurrentExitIPAuditAsync()
	})
	waitUIState(t, h, func() bool {
		st := mod.ensureIPAuditUI()
		return !st.hasActiveSingles() && len(st.Results) == 4 && st.Results[0].ResolvedIP == "38.147.160.22"
	})

	// 释放批量任务，验证所有批量行按 ID 精确归位且不覆盖/抹掉当前出口行
	close(releaseBatch)
	waitUIState(t, h, func() bool {
		return !mod.ensureIPAuditUI().Running
	})

	h.UpdateUI(func() {
		st := mod.ensureIPAuditUI()
		if len(st.Results) != 4 {
			t.Fatalf("expected 4 rows (current exit + 3 batch), got %d: %+v", len(st.Results), st.Results)
		}
		if st.Results[0].Input.Kind != netcheck.IPAuditKindCurrentExit || st.Results[0].ResolvedIP != "38.147.160.22" || st.Results[0].Status != netcheck.CNSendSuspected {
			t.Fatalf("current exit row corrupted or overwritten: %+v", st.Results[0])
		}
		wantIPs := []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"}
		for i, want := range wantIPs {
			row := st.Results[i+1]
			if row.Input.Target != want || row.ResolvedIP != want || row.Status != netcheck.CNSendClean {
				t.Fatalf("batch row %d misaligned: got %+v, want %s", i+1, row, want)
			}
		}
		if mod.NeedsUITick(time.Now(), 2) {
			t.Fatalf("completed IP audit tab must return to 0Hz NeedsUITick")
		}
	})
}

// TestIPAuditProxySwitchInvalidatesInFlightAndRefreshesRetestDisplay 覆盖 P1-5
func TestIPAuditProxySwitchInvalidatesInFlightAndRefreshesRetestDisplay(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newMockNetworkHost(t, false)
	h.locale = "zh-Hans"
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}

	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	mod.ipAuditSingleRunner = func(_ context.Context, in netcheck.IPAuditInput, opts netcheck.IPAuditOptions) netcheck.IPAuditResult {
		if strings.Contains(opts.CustomProxy, "7890") {
			close(startedA)
			<-releaseA
			return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendClean, ResolvedIP: "1.1.1.1"}
		}
		return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendSuspected, ResolvedIP: "2.2.2.2", LiveMode: true}
	}

	h.UpdateUI(func() {
		mod.SetNetworkProxyMode(netcheck.ProxyCustom)
		mod.SetCustomProxyAddress("http://127.0.0.1:7890")
		mod.StartCurrentExitIPAuditAsync()
	})
	<-startedA

	// 在途切换代理 B：立即失效代理 A 的当前出口记录并取消旧任务
	h.UpdateUI(func() {
		mod.SetCustomProxyAddress("http://127.0.0.1:7897")
	})
	close(releaseA)
	time.Sleep(40 * time.Millisecond)

	h.UpdateUI(func() {
		st := mod.ensureIPAuditUI()
		if len(st.Results) != 0 {
			t.Fatalf("stale proxy A current exit result survived proxy switch: %+v", st.Results)
		}
		// 注入一条旧 DisplayTarget 的 current_exit 记录并触发单行重测，验证重测刷新 DisplayTarget 为新代理 B
		st.Results = []netcheck.IPAuditResult{{
			Input: netcheck.IPAuditInput{
				ID:            "current-exit",
				Kind:          netcheck.IPAuditKindCurrentExit,
				DisplayTarget: "http://127.0.0.1:7890",
				Target:        "http://127.0.0.1:7890",
			},
			Status: netcheck.CNSendUnverified,
		}}
		mod.RetestSingleIPAuditAsync("current-exit")
	})

	waitUIState(t, h, func() bool {
		st := mod.ensureIPAuditUI()
		return !st.hasActiveSingles() && len(st.Results) == 1 && st.Results[0].ResolvedIP == "2.2.2.2"
	})

	h.UpdateUI(func() {
		gotDisp := mod.ensureIPAuditUI().Results[0].Input.DisplayTarget
		if gotDisp != "http://127.0.0.1:7897" {
			t.Fatalf("retested current exit kept stale proxy A DisplayTarget %q, want proxy B", gotDisp)
		}
	})
}

// TestIPAuditImportPrivacyUsableTargetAndGlobalSearchReset 覆盖 P1-6、P2-13、P3-17
func TestIPAuditImportPrivacyUsableTargetAndGlobalSearchReset(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newMockNetworkHost(t, false)
	h.locale = "zh-Hans"
	h.cfg.PrivacyMask = true
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	mod.ipAuditBatchRunner = func(_ context.Context, inputs []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, _ func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		return netcheck.PendingIPAuditResults(inputs)
	}

	// P1-6 + P2-13: 隐私打码开启时，导入已探测出口既绝不泄漏自定义代理凭据，也绝不把真实公网 IP 回填到明文输入框，而是直接启动体检
	h.UpdateUI(func() {
		mod.SetNetworkProxyMode(netcheck.ProxyCustom)
		mod.SetCustomProxyAddress("http://alice:supersecret@127.0.0.1:7890?token=xyz")
		ms := mod.ensureRouteMapUI()
		ms.ExitAuditLoaded = true
		ms.ExitAuditProxyKey = mod.currentProxyContextKey()
		ms.ExitAudit.GlobalExit.IP = "38.147.160.22"
		ms.ExitAudit.DomesticExit.IP = "116.231.42.88"
		mod.ImportDetectedExitsToIPAudit()
		raw := mod.ensureIPAuditUI().RawInput
		if strings.Contains(raw, "supersecret") || strings.Contains(raw, "alice") || strings.Contains(raw, "token=xyz") {
			t.Fatalf("ImportDetectedExitsToIPAudit leaked proxy credentials into plaintext input: %q", raw)
		}
		if strings.Contains(raw, "38.147.160.22") || strings.Contains(raw, "116.231.42.88") {
			t.Fatalf("ImportDetectedExitsToIPAudit leaked real public exit IP into visible RawInput while privacyMask=true: %q", raw)
		}
		if len(mod.ensureIPAuditUI().Results) != 2 {
			t.Fatalf("expected direct batch launch with 2 exit targets under privacyMask=true, got %d", len(mod.ensureIPAuditUI().Results))
		}
	})
	// P3-18: 等待异步批量任务完全收尾后再继续，杜绝与后续 LoadDemoData/Render 竞态
	waitUIState(t, h, func() bool {
		return !mod.ensureIPAuditUI().Running
	})

	// 关闭隐私打码后，导入已探测出口正常填入明文输入框且仍绝不泄漏代理凭据
	h.UpdateUI(func() {
		h.cfg.PrivacyMask = false
		mod.ImportDetectedExitsToIPAudit()
		raw := mod.ensureIPAuditUI().RawInput
		if strings.Contains(raw, "supersecret") || strings.Contains(raw, "alice") || strings.Contains(raw, "token=xyz") {
			t.Fatalf("ImportDetectedExitsToIPAudit leaked proxy credentials when privacyMask=false: %q", raw)
		}
		if !strings.Contains(raw, "38.147.160.22") {
			t.Fatalf("expected detected global exit IP in input when privacyMask=false, got %q", raw)
		}
		h.cfg.PrivacyMask = true
	})
	waitUIState(t, h, func() bool {
		return !mod.ensureIPAuditUI().Running
	})

	// P1-6: 隐私打码模式下展示辅助函数必须屏蔽明文 IP 与凭据
	if masked := formatAuditRowDisplayIP("socks5://u:pw@38.147.160.22:10808?k=1", true); strings.Contains(masked, "pw") || strings.Contains(masked, "38.147.160.22") || strings.Contains(masked, "k=1") {
		t.Fatalf("formatAuditRowDisplayIP leaked info under privacy mask: %q", masked)
	}
	if maskedLbl := formatAuditRowLabel("exit 38.147.160.22 http://u:pw@1.2.3.4:8080?k=1", true); strings.Contains(maskedLbl, "pw") || strings.Contains(maskedLbl, "38.147.160.22") || strings.Contains(maskedLbl, "k=1") {
		t.Fatalf("formatAuditRowLabel leaked info under privacy mask: %q", maskedLbl)
	}

	// P2-13: 经代理测速的 ResolvedIP（如 127.0.0.1）不得被 isUsableTargetIP 放行
	if isUsableTargetIP(netcheck.ProbeResult{ResolvedIP: "127.0.0.1", ViaProxy: "http://127.0.0.1:7890"}) {
		t.Fatalf("proxied loopback IP must not be treated as usable target IP")
	}
	if !isUsableTargetIP(netcheck.ProbeResult{ResolvedIP: "1.1.1.1"}) {
		t.Fatalf("direct public IP should be usable target IP")
	}

	// P3-17: 全局搜索过滤导致空列表，点击「显示全部」后应同步清除宿主全局搜索词
	h.UpdateUI(func() {
		mod.LoadDemoData()
		mod.OnNavigate(netTabIPAudit)
		h.SetQuery("definitely-not-matching-anything")
		st := mod.ensureIPAuditUI()
		if got := mod.filteredIPAuditResults(st, h.Query()); len(got) != 0 {
			t.Fatalf("expected 0 results under non-matching global query, got %d", len(got))
		}
	})

	pal := uikit.PaletteFor(true)
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.SurfaceSub)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 800, ui.TesterOptions{Dark: true})
	tt.Frame()
	if err := tt.Click(i18n.T("t_network_btn_show_all")); err != nil {
		t.Fatalf("expected show-all reset button when global query empties results: %v", err)
	}
	tt.Frame()
	if h.Query() != "" {
		t.Fatalf("expected clicking netip-reset-filter to clear host global query, still %q", h.Query())
	}
}

// TestIPAuditDoubleClickIdleStopRetryAndRaceIsolation 覆盖 P1-4（无协议头 UI）、P2-6、P2-7、P2-8、P2-9
func TestIPAuditDoubleClickIdleStopRetryAndRaceIsolation(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	t.Run("P2_6_rapid_double_click_returns_to_0hz_idle", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		mod.OnNavigate(netTabIPAudit)

		var callNum atomic.Int32
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		mod.ipAuditSingleRunner = func(ctx context.Context, in netcheck.IPAuditInput, _ netcheck.IPAuditOptions) netcheck.IPAuditResult {
			if callNum.Add(1) == 1 {
				close(firstStarted)
				<-releaseFirst
				return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendUnverified, ResolvedIP: "1.1.1.1"}
			}
			return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendClean, ResolvedIP: "8.8.8.8", LiveMode: true}
		}

		// P1-4 顺带验证无协议头自定义代理凭据绝不泄露至 DisplayTarget
		h.UpdateUI(func() {
			mod.SetNetworkProxyMode(netcheck.ProxyCustom)
			mod.SetCustomProxyAddress("alice:ExamplePassword@proxy.example.com:8080")
			mod.StartCurrentExitIPAuditAsync()
		})
		<-firstStarted
		// 立即再次点击「检测当前出口」，取消第 1 次任务并启动第 2 次
		h.UpdateUI(func() {
			mod.StartCurrentExitIPAuditAsync()
		})
		close(releaseFirst)

		waitUIState(t, h, func() bool {
			st := mod.ensureIPAuditUI()
			return !st.hasActiveSingles() && len(st.Results) == 1 && st.Results[0].ResolvedIP == "8.8.8.8"
		})
		h.UpdateUI(func() {
			st := mod.ensureIPAuditUI()
			if strings.Contains(st.Results[0].Input.DisplayTarget, "ExamplePassword") || strings.Contains(st.Results[0].Input.DisplayTarget, "alice") {
				t.Fatalf("schemeless proxy credentials leaked into current exit DisplayTarget: %q", st.Results[0].Input.DisplayTarget)
			}
			if mod.Meta().Loading() {
				t.Fatalf("module stayed permanently Loading after double-clicking current exit")
			}
			if mod.NeedsUITick(time.Now(), 2) {
				t.Fatalf("module failed to return to 0Hz idle after double-click cancellation")
			}
		})
	})

	t.Run("P2_7_stop_during_retry_failed_resets_current_exit_from_pending", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		batchStarted := make(chan struct{})
		releaseBatch := make(chan struct{})
		mod.ipAuditBatchRunner = func(ctx context.Context, inputs []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, _ func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
			close(batchStarted)
			select {
			case <-ctx.Done():
			case <-releaseBatch:
			}
			return netcheck.PendingIPAuditResults(inputs)
		}

		h.UpdateUI(func() {
			st := mod.ensureIPAuditUI()
			st.Results = []netcheck.IPAuditResult{
				{
					Input:  netcheck.IPAuditInput{ID: "current-exit", Kind: netcheck.IPAuditKindCurrentExit, DisplayTarget: "Direct", Target: "Direct"},
					Status: netcheck.CNSendUnverified,
				},
				{
					Input:  netcheck.IPAuditInput{ID: "b1-1", Kind: netcheck.IPAuditKindIP, DisplayTarget: "1.1.1.1", Target: "1.1.1.1"},
					Status: netcheck.CNSendUnverified,
				},
			}
			mod.RetryFailedIPAuditsAsync()
		})
		<-batchStarted
		h.UpdateUI(func() {
			mod.StopBatchIPAudit()
		})
		close(releaseBatch)
		waitUIState(t, h, func() bool {
			return !mod.ensureIPAuditUI().Running
		})
		h.UpdateUI(func() {
			st := mod.ensureIPAuditUI()
			for _, r := range st.Results {
				if r.Status != netcheck.CNSendUnverified || r.ReasonCode != "canceled" {
					t.Fatalf("StopBatchIPAudit left row stuck in %s (%s): %+v", r.Status, r.ReasonCode, r)
				}
			}
		})
	})

	t.Run("P2_8_batch_retry_cannot_overwrite_newer_standalone_current_exit", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		batchStarted := make(chan struct{})
		releaseBatch := make(chan struct{})
		mod.ipAuditBatchRunner = func(_ context.Context, inputs []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, onProgress func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
			close(batchStarted)
			<-releaseBatch
			out := make([]netcheck.IPAuditResult, len(inputs))
			for i, in := range inputs {
				out[i] = netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendUnverified, ResolvedIP: "1.1.1.1"}
				if onProgress != nil {
					onProgress(netcheck.IPAuditProgress{Done: i + 1, Total: len(inputs), Index: i, Latest: out[i]})
				}
			}
			return out
		}
		mod.ipAuditSingleRunner = func(_ context.Context, in netcheck.IPAuditInput, _ netcheck.IPAuditOptions) netcheck.IPAuditResult {
			return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendClean, ResolvedIP: "2.2.2.2", LiveMode: true}
		}

		h.UpdateUI(func() {
			st := mod.ensureIPAuditUI()
			st.Results = []netcheck.IPAuditResult{
				{
					Input:  netcheck.IPAuditInput{ID: "current-exit", Kind: netcheck.IPAuditKindCurrentExit, DisplayTarget: "Direct", Target: "Direct"},
					Status: netcheck.CNSendUnverified,
				},
			}
			mod.RetryFailedIPAuditsAsync()
		})
		<-batchStarted

		// 批量重测进行中点击「检测当前出口」，后启动的独立检测先完成返回 2.2.2.2
		h.UpdateUI(func() {
			mod.StartCurrentExitIPAuditAsync()
		})
		waitUIState(t, h, func() bool {
			st := mod.ensureIPAuditUI()
			return !st.hasActiveSingles() && len(st.Results) == 1 && st.Results[0].ResolvedIP == "2.2.2.2"
		})

		// 放行旧批量重测返回 1.1.1.1，绝不能覆盖更新的 2.2.2.2
		close(releaseBatch)
		waitUIState(t, h, func() bool {
			return !mod.ensureIPAuditUI().Running
		})
		h.UpdateUI(func() {
			st := mod.ensureIPAuditUI()
			if len(st.Results) != 1 || st.Results[0].ResolvedIP != "2.2.2.2" || st.Results[0].Status != netcheck.CNSendClean {
				t.Fatalf("stale batch retry overwrote newer standalone current-exit result: %+v", st.Results)
			}
		})
	})

	t.Run("P2_9_auto_proxy_live_switch_invalidates_stale_display_and_import", func(t *testing.T) {
		h := newMockNetworkHost(t, false)
		mod := New()
		if err := mod.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}

		var autoMu sync.Mutex
		activeAutoProxy := "http://127.0.0.1:7890"
		mod.autoProxyResolver = func() (string, string, string, string, error) {
			autoMu.Lock()
			defer autoMu.Unlock()
			return activeAutoProxy, "windows_system", "", "", nil
		}

		startedA := make(chan struct{})
		releaseA := make(chan struct{})
		mod.ipAuditSingleRunner = func(_ context.Context, in netcheck.IPAuditInput, _ netcheck.IPAuditOptions) netcheck.IPAuditResult {
			if strings.Contains(in.DisplayTarget, "7890") {
				close(startedA)
				<-releaseA
				return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendClean, ResolvedIP: "1.1.1.1"}
			}
			return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendClean, ResolvedIP: "9.9.9.9", LiveMode: true}
		}

		// netReport 仍留着旧代理 C 与旧 ExitIP，但系统自动代理已是 7890；发起检测必须显示 7890 而非旧报告
		h.UpdateUI(func() {
			mod.netMode = netcheck.ProxyAuto
			mod.netReport = netcheck.CheckReport{
				Mode:           netcheck.ProxyAuto,
				EffectiveProxy: "http://127.0.0.1:7000",
				ExitIP:         netcheck.ExitIPInfo{GlobalIP: "45.32.10.1"},
			}
			mod.StartCurrentExitIPAuditAsync()
			st := mod.ensureIPAuditUI()
			if len(st.Results) != 1 || st.Results[0].Input.DisplayTarget != "http://127.0.0.1:7890" {
				t.Fatalf("auto mode used stale netReport proxy instead of live auto proxy: %+v", st.Results)
			}
		})
		<-startedA

		// 探测期间系统自动代理从 A (7890) 切到 B (7897)：旧代理 A 的结果必须被丢弃
		autoMu.Lock()
		activeAutoProxy = "http://127.0.0.1:7897"
		autoMu.Unlock()
		close(releaseA)
		waitUIState(t, h, func() bool {
			return !mod.ensureIPAuditUI().hasActiveSingles()
		})
		h.UpdateUI(func() {
			st := mod.ensureIPAuditUI()
			if len(st.Results) != 0 {
				t.Fatalf("stale auto-proxy A result survived mid-flight OS proxy change to B: %+v", st.Results)
			}
			// 切代理后点击「导入已探测出口」绝不能导入旧代理 C 的 45.32.10.1，应转为实时检测当前出口 7897
			mod.ImportDetectedExitsToIPAudit()
		})
		waitUIState(t, h, func() bool {
			st := mod.ensureIPAuditUI()
			return !st.hasActiveSingles() && len(st.Results) == 1 && st.Results[0].ResolvedIP == "9.9.9.9"
		})
		h.UpdateUI(func() {
			st := mod.ensureIPAuditUI()
			if st.Results[0].Input.Kind != netcheck.IPAuditKindCurrentExit || st.Results[0].Input.DisplayTarget != "http://127.0.0.1:7897" {
				t.Fatalf("ImportDetectedExitsToIPAudit imported stale exit IP instead of checking live auto proxy B: %+v", st.Results)
			}
		})
	})
}
