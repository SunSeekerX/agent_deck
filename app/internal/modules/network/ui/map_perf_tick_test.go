package ui

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	netcheck "agent_deck/internal/modules/network"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSampleArcAtDistBinarySearch(t *testing.T) {
	t.Parallel()

	geom := cachedArcGeom{
		pixelSegs: [][]arcPt2{
			{{x: 0, y: 0}, {x: 10, y: 0}, {x: 10, y: 20}},
			{{x: 100, y: 0}, {x: 130, y: 0}},
		},
		segLens: [][]float64{
			{10, 20},
			{30},
		},
	}
	buildArcCumulativeIndex(&geom)

	if math.Abs(geom.totalLen-60) > 1e-6 {
		t.Fatalf("totalLen = %v, want 60", geom.totalLen)
	}
	if len(geom.cumLen) != 3 || geom.cumLen[0] != 10 || geom.cumLen[1] != 30 || geom.cumLen[2] != 60 {
		t.Fatalf("unexpected cumLen: %v", geom.cumLen)
	}

	cases := []struct {
		dist   float64
		wantX  float32
		wantY  float32
		wantOK bool
	}{
		{-1, 0, 0, false},
		{0, 0, 0, true},
		{5, 5, 0, true},
		{10, 10, 0, true},
		{20, 10, 10, true},
		{30, 10, 20, true},
		{45, 115, 0, true},
		{60, 130, 0, true},
		{99, 130, 0, true},
	}
	for _, tc := range cases {
		pt, ok := sampleArcAtDist(geom, tc.dist)
		if ok != tc.wantOK {
			t.Fatalf("dist=%v ok=%v, want %v", tc.dist, ok, tc.wantOK)
		}
		if !ok {
			continue
		}
		if math.Abs(float64(pt.x-tc.wantX)) > 1e-3 || math.Abs(float64(pt.y-tc.wantY)) > 1e-3 {
			t.Fatalf("dist=%v got (%v,%v), want (%v,%v)", tc.dist, pt.x, pt.y, tc.wantX, tc.wantY)
		}
	}
}

func TestGeoMapSceneCacheAndStaticAnimationReuse(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.netTab = netTabMap
	ms := mod.ensureRouteMapUI()
	ms.Mode = mapModeTrace
	ms.Style = mapStyleDotMatrix
	pal := uikit.PaletteFor(true)

	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 800, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	})
	tt.Frame()
	tt.Advance(16 * time.Millisecond)
	tt.Frame()

	buildsAfterWarmup := ms.sceneBuilds
	arcBuildsAfterWarmup := ms.arcGeomBuilds
	if buildsAfterWarmup == 0 || arcBuildsAfterWarmup == 0 {
		t.Fatalf("expected initial warmup builds > 0, got scene=%d arc=%d", buildsAfterWarmup, arcBuildsAfterWarmup)
	}
	if !ms.dotMatrixCache.valid || len(ms.dotMatrixCache.innerRects)+len(ms.dotMatrixCache.edgeRects) == 0 {
		t.Fatalf("expected precomputed dot-matrix basemap cache populated")
	}
	if !ms.gridCache.valid || ms.gridCache.gridPath == nil || !ms.nodeLayerCache.valid {
		t.Fatalf("expected static grid and node layer caches populated")
	}

	// Across 5 subsequent 60fps animation frames, zero scene or arc geometry rebuilds should occur.
	for i := 0; i < 5; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if ms.sceneBuilds != buildsAfterWarmup {
		t.Fatalf("expected 0 geoMapScene rebuilds across animation frames: before=%d after=%d", buildsAfterWarmup, ms.sceneBuilds)
	}
	if ms.arcGeomBuilds != arcBuildsAfterWarmup {
		t.Fatalf("expected 0 arcGeom rebuilds across animation frames: before=%d after=%d", arcBuildsAfterWarmup, ms.arcGeomBuilds)
	}

	// Changing selection must invalidate and rebuild the scene cache once.
	ms.SelectedNodeID = "hop-6"
	tt.Frame()
	if ms.sceneBuilds <= buildsAfterWarmup {
		t.Fatalf("expected scene cache rebuild on selection change: before=%d after=%d", buildsAfterWarmup, ms.sceneBuilds)
	}
}

func TestNetworkModuleNeedsUITickIdleAndActiveGuards(t *testing.T) {
	h := newMockNetworkHost(t, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	var checker host.TickNeedChecker = mod
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// 1. Idle Network diagnostics view (and async push-driven batch/exit probes) must wake at 0Hz.
	mod.netTab = netTabDiag
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now, 1) || checker.NeedsUITick(now.Add(30*time.Second), 30) {
		t.Fatal("expected idle Network diagnostics tab to report NeedsUITick=false")
	}
	mod.netRunning = true
	mod.ensureRouteMapUI().ExitAuditRunning = true
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now, 1) {
		t.Fatal("expected async push-driven netRunning/ExitAuditRunning to report NeedsUITick=false")
	}
	mod.netRunning = false
	mod.ensureRouteMapUI().ExitAuditRunning = false

	// 2. Active speedtest / ping / traceroute must report NeedsUITick=true.
	mod.speedWS.Running = true
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 1) {
		t.Fatal("expected active speedtest to report NeedsUITick=true")
	}
	mod.speedWS.Running = false

	st := mod.ensureSysNetUI()
	st.PingRunning = true
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 2) {
		t.Fatal("expected active ICMP ping to report NeedsUITick=true")
	}
	st.PingRunning = false

	ms := mod.ensureRouteMapUI()
	ms.TraceRunning = true
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 3) {
		t.Fatal("expected active route trace to report NeedsUITick=true")
	}
	ms.TraceRunning = false

	// 3. Map tab: active packet animation returns true, paused returns false unless live auto-refresh is due.
	mod.netTab = netTabMap
	ms.Mode = mapModeTrace
	ms.AnimPaused = false
	ms.lastSceneArcCount = 3
	mod.syncTickNeedFlags()
	if !checker.NeedsUITick(now, 4) {
		t.Fatal("expected active map packet animation to report NeedsUITick=true")
	}
	ms.AnimPaused = true
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now, 5) {
		t.Fatal("expected paused map without live monitor to report NeedsUITick=false")
	}

	// 4. Continuous live connections monitor wakes only after 3s interval.
	ms.Mode = mapModeConnections
	ms.LiveAutoRefresh = true
	ms.LiveScanning = false
	ms.LiveLastAt = now
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now.Add(2*time.Second), 6) {
		t.Fatal("expected live monitor before 3s interval to report NeedsUITick=false")
	}
	if !checker.NeedsUITick(now.Add(3*time.Second), 7) {
		t.Fatal("expected live monitor at 3s interval to report NeedsUITick=true")
	}

	// 5. Continuous ports perf monitor wakes only after 10s interval.
	mod.netTab = netTabPorts
	st.PortsLoaded = true
	st.PortsScanning = false
	st.PerfRefreshing = false
	st.LastPerfRefresh = now
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now.Add(5*time.Second), 8) {
		t.Fatal("expected ports perf monitor before 10s interval to report NeedsUITick=false")
	}
	if !checker.NeedsUITick(now.Add(10*time.Second), 9) {
		t.Fatal("expected ports perf monitor at 10s interval to report NeedsUITick=true")
	}

	// 6. Leaving Network module must drop to 0Hz immediately.
	h.activeModule = host.ModuleAgents
	mod.OnLeave()
	if checker.NeedsUITick(now.Add(20*time.Second), 10) {
		t.Fatal("expected inactive Network module after OnLeave to report NeedsUITick=false")
	}
}

func TestSpeedtestLazyCopyAndLocalizedSummaryCache(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// Lazy copy button must NOT invoke buildValue on render frames.
	pal := uikit.PaletteFor(true)
	formatCalls := 0
	tt := ui.NewTesterWith(func() {
		ui.Row().Children(func() {
			renderLazyCopyIconButton(pal, "lazy-test", "Report", func() string {
				formatCalls++
				return "formatted-speed-report"
			}, mod.copyTextToClipboard)
		})
	}, 200, 60, ui.TesterOptions{Dark: true})
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if formatCalls != 0 {
		t.Fatalf("expected 0 FormatSpeedReport calls during render frames, got %d", formatCalls)
	}

	// LocalizedSummary memo returns consistent summary and updates on locale switch.
	sumEn1 := mod.localizedReportSummary(mod.netReport)
	sumEn2 := mod.localizedReportSummary(mod.netReport)
	if sumEn1.Headline == "" || sumEn1.Headline != sumEn2.Headline {
		t.Fatalf("unexpected cached EN summary: %q vs %q", sumEn1.Headline, sumEn2.Headline)
	}
	i18n.SetActive("zh-Hans")
	sumZh := mod.localizedReportSummary(mod.netReport)
	if sumZh.Headline == "" || sumZh.Headline == sumEn1.Headline {
		t.Fatalf("expected LocalizedSummary cache to invalidate on locale switch: en=%q zh=%q", sumEn1.Headline, sumZh.Headline)
	}
}

type wakeTrackingNetHost struct {
	*queuedMapHost
	wakes   atomic.Int64
	desktop bool
}

func (h *wakeTrackingNetHost) WakeScheduler()       { h.wakes.Add(1) }
func (h *wakeTrackingNetHost) DisableDesktop() bool { return !h.desktop }

func TestNetworkPrivacyCustomURLSameHostDynamicTargetAndAutoProxyReentry(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	baseHost := newMockNetworkHost(t, false)
	baseHost.cfg.PrivacyMask = true
	h := &wakeTrackingNetHost{
		queuedMapHost: &queuedMapHost{mockNetworkHost: baseHost, updates: make(chan func(), 64)},
	}
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// 1. Review #4 & #5: Custom probe URL with embedded credentials + query token + private host
	// must be masked across input, running banner, result card, list row text, a11y labels, copy, and external open;
	// AND probing /api/a then /api/b on the same host must update row URL text, a11y label, copy, DNS, TLS, and retest target.
	rawA := "https://admin:TopSecret99@internal.itssx.com:8443/api/a?token=sk-live-secret123#fragToken"
	tgA, err := netcheck.NormalizeUserTarget(rawA)
	if err != nil {
		t.Fatalf("NormalizeUserTarget(A): %v", err)
	}
	resA := netcheck.ProbeResult{
		Target: tgA, Status: netcheck.StatusOK, Reachable: true, StatusCode: 200, TotalMs: 42, CheckedAt: time.Now(),
	}
	mod.netCustomURL = rawA
	mod.netCustomResult = &resA
	mod.netReport.Results = []netcheck.ProbeResult{resA}
	mod.netReport.Summary = netcheck.BuildSummary(mod.netReport.Results, "", "direct")
	mod.netReportRev.Bump()
	mod.probeRev.Bump()

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1440, 900)
	t.Cleanup(tt.Close)
	tt.Frame()

	assertNoSecretLeak := func(stage string) {
		allTexts := strings.Join(tt.Texts(), "\n")
		for _, secret := range []string{"TopSecret99", "sk-live-secret123", "fragToken", "internal.itssx.com"} {
			if strings.Contains(allTexts, secret) {
				t.Fatalf("%s leaked %q in visible texts: %s", stage, secret, allTexts)
			}
		}
		for _, acc := range tt.AccessAll() {
			blob := acc.Name + " " + acc.Description + " " + acc.Value
			for _, secret := range []string{"TopSecret99", "sk-live-secret123", "fragToken", "internal.itssx.com"} {
				if strings.Contains(blob, secret) {
					t.Fatalf("%s leaked %q in accessibility node: %+v", stage, secret, acc)
				}
			}
		}
	}
	assertNoSecretLeak("custom_result_A")

	// Also verify running banner masks raw schemeless custom URL with query token.
	mod.netCustomRunning = true
	mod.netCustomURL = "internal.itssx.com/api/a?token=sk-live-secret123#fragToken"
	mod.probeRev.Bump()
	tt.Frame()
	assertNoSecretLeak("custom_running_banner")
	mod.netCustomRunning = false

	// Now replace same host custom:internal.itssx.com:8443 with /api/b under PrivacyMask=false to verify dynamic row update (#5).
	h.cfg.PrivacyMask = false
	rawB := "https://internal.itssx.com:8443/api/b"
	tgB, err := netcheck.NormalizeUserTarget(rawB)
	if err != nil {
		t.Fatalf("NormalizeUserTarget(B): %v", err)
	}
	if tgB.ID != tgA.ID {
		t.Fatalf("expected same host custom ID %q == %q", tgB.ID, tgA.ID)
	}
	resB := netcheck.ProbeResult{
		Target: tgB, Status: netcheck.StatusOK, Reachable: true, StatusCode: 200, TotalMs: 88, CheckedAt: time.Now(),
	}
	mod.netCustomURL = rawB
	mod.netCustomResult = &resB
	mod.netReport.Results[0] = resB
	mod.netReportRev.Bump()
	mod.probeRev.Bump()
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, "/api/a") || !strings.Contains(joined, "/api/b") {
		t.Fatalf("expected row URL updated from /api/a to /api/b, got:\n%s", joined)
	}

	// Verify O(1) probeResultByID index (#9) returns updated /api/b target.
	gotByID, ok := mod.probeResultByID(tgA.ID)
	if !ok || gotByID.Target.URL != rawB || mod.netResultIdxRev != mod.netReportRev.Value() {
		t.Fatalf("probeResultByID index mismatch: ok=%v got=%+v", ok, gotByID)
	}

	// 2. Review #6: Auto-proxy change while away must invalidate netLiveChecked and re-run both check & exit audit on re-entry.
	var curProxy atomic.Value
	curProxy.Store("http://127.0.0.1:7890")
	mod.netMode = netcheck.ProxyAuto
	mod.autoProxyResolver = func() (string, string, string, string, error) {
		return curProxy.Load().(string), "env", "", "", nil
	}
	var checkRuns, exitRuns atomic.Int32
	mod.netCheckRunner = func(_ context.Context, targets []netcheck.ProbeTarget, _ netcheck.Options, onProg func(netcheck.ProgressEvent)) netcheck.CheckReport {
		checkRuns.Add(1)
		if len(targets) > 0 && onProg != nil {
			onProg(netcheck.ProgressEvent{Done: 1, Total: len(targets), Latest: netcheck.ProbeResult{Target: targets[0], Status: netcheck.StatusOK, Reachable: true}})
		}
		return netcheck.CheckReport{Mode: netcheck.ProxyAuto, FinishedAt: time.Now(), Results: netcheck.PendingResults(targets[:min(1, len(targets))], netcheck.StatusOK)}
	}
	mod.exitAuditRunner = func(_ context.Context, _ netcheck.ExitAuditOptions, _ *netcheck.GeoResolver) netcheck.ExitAuditReport {
		exitRuns.Add(1)
		return netcheck.ExitAuditReport{ProxyMode: netcheck.ProxyAuto, GlobalExit: netcheck.GeoPoint{IP: "1.1.1.1"}}
	}
	mod.refreshAutoProxySnapshot()
	mod.netLiveChecked = true
	ms := mod.ensureRouteMapUI()
	ms.ProxyContextKey = mod.currentProxyContextKey()
	ms.ExitAuditProxyKey = ms.ProxyContextKey
	ms.ExitAuditLoaded = true

	// Change system proxy while user is away, then re-enter Network Check.
	curProxy.Store("http://127.0.0.1:7899")
	chromeBefore := uikit.ChromeRev().Peek()
	mod.refreshAutoProxySnapshotAsync()

	// Drain async runner callbacks triggered by proxy-change re-probe + verify BumpChrome (#10).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (checkRuns.Load() == 0 || exitRuns.Load() == 0 || mod.netRunning || ms.ExitAuditRunning) {
		select {
		case fn := <-h.updates:
			fn()
		case <-time.After(15 * time.Millisecond):
		}
	}
	if checkRuns.Load() == 0 || exitRuns.Load() == 0 {
		t.Fatalf("expected auto-proxy change to re-trigger both connectivity check (%d) and exit audit (%d)", checkRuns.Load(), exitRuns.Load())
	}
	if uikit.ChromeRev().Peek() <= chromeBefore {
		t.Fatal("expected streaming/completion probe update to bump ChromeRev for bottom StatusBar progress")
	}

	// 3. Review #7: Finishing LiveScanning (and PerfRefreshing) wakes idle host scheduler immediately.
	mod.netTab = netTabMap
	ms.Mode = mapModeConnections
	ms.LiveAutoRefresh = true
	mod.liveConnsLister = func(context.Context, bool) ([]sysnet.ActiveConnection, error) {
		return nil, nil
	}
	mod.syncTickNeedFlags()
	// Simulate scan starting (drops tickNeedFast to false) then completing (flips tickNeedFast false -> true -> WakeScheduler).
	mod.RefreshLiveConnectionsAsync(true)
	wakesDuringScan := h.wakes.Load()
	applyMapUpdate(t, h.queuedMapHost)
	if h.wakes.Load() <= wakesDuringScan {
		t.Fatalf("expected LiveConnections scan completion to call WakeScheduler (%d -> %d)", wakesDuringScan, h.wakes.Load())
	}

	// 4. Review #8 (Network): Switching to Workbench mode within 160ms in desktop mode prevents delayed OnEnter from starting probes.
	h.desktop = true
	beforeChecks := checkRuns.Load()
	mod.netLiveChecked = false
	h.cfg.SidebarMode = "console"
	mod.OnEnter()
	h.cfg.SidebarMode = "workspace"
	time.Sleep(210 * time.Millisecond)
	for len(h.updates) > 0 {
		fn := <-h.updates
		fn()
	}
	if checkRuns.Load() != beforeChecks {
		t.Fatalf("delayed OnEnter started probe after switching to Workbench mode (%d -> %d)", beforeChecks, checkRuns.Load())
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestPrivacyFailureLeaksSnapshotQueryRedactionMidProbeProxySwitchAndSameHostRace(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	kv, err := storage.OpenKV(filepath.Join(t.TempDir(), "kv"))
	if err != nil {
		t.Fatalf("OpenKV: %v", err)
	}
	defer func() { _ = kv.Close() }()

	baseHost := newMockNetworkHost(t, false)
	baseHost.hub = &storage.Hub{KV: kv}
	baseHost.cfg.PrivacyMask = true
	h := &wakeTrackingNetHost{
		queuedMapHost: &queuedMapHost{mockNetworkHost: baseHost, updates: make(chan func(), 128)},
	}
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()
	mod.netMode = netcheck.ProxyDirect

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1440, 920)
	t.Cleanup(tt.Close)
	tt.Frame()

	drainUI := func(cond func() bool, maxWait time.Duration) {
		deadline := time.Now().Add(maxWait)
		for time.Now().Before(deadline) {
			select {
			case fn := <-h.updates:
				fn()
				tt.Frame()
			default:
				if cond != nil && cond() {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		for len(h.updates) > 0 {
			fn := <-h.updates
			fn()
			tt.Frame()
		}
	}

	assertZeroSecretLeakEverywhere := func(stage string, secrets ...string) {
		t.Helper()
		visible := strings.Join(tt.Texts(), "\n")
		for _, sec := range secrets {
			if strings.Contains(visible, sec) {
				t.Fatalf("%s leaked %q in visible UI texts:\n%s", stage, sec, visible)
			}
		}
		for _, acc := range tt.AccessAll() {
			blob := acc.Name + " " + acc.Description + " " + acc.Value
			for _, sec := range secrets {
				if strings.Contains(blob, sec) {
					t.Fatalf("%s leaked %q in a11y node: %+v", stage, sec, acc)
				}
			}
		}
		h.mu.Lock()
		toastsCopy := append([]host.ToastSpec(nil), h.toasts...)
		h.mu.Unlock()
		for _, ts := range toastsCopy {
			blob := ts.Title + " " + ts.Description
			for _, sec := range secrets {
				if strings.Contains(blob, sec) {
					t.Fatalf("%s leaked %q in toast notification: %+v", stage, sec, ts)
				}
			}
		}
	}

	// 1. Round-2 P1 #1 & #2: Real failed connection-refused probe + single-target retest + invalid URL toast
	// under PrivacyMask=true, AND real Pebble KV snapshot persistence query/fragment redaction.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	mod.netCustomURL = "http://admin:SuperPass88@" + closedAddr + "/v1/hook?token=sk-query-secret-999&sig=hmac_sig_777&bare_query_tok#frag_secret_666"
	mod.probeRev.Bump()
	tt.Frame()
	if err := tt.Click(i18n.T("t_network_custom_probe_btn")); err != nil {
		t.Fatalf("click custom probe button failed: %v", err)
	}
	drainUI(func() bool { return !mod.netCustomRunning && mod.netCustomResult != nil }, 4*time.Second)
	if mod.netCustomResult == nil || mod.netCustomResult.Reachable {
		t.Fatalf("expected failed custom probe against closed port, got %+v", mod.netCustomResult)
	}

	// Keep an internal target so the snapshot also exercises mixed reports.
	builtin := netcheck.BuiltinCoreTargets()[0]
	mod.netReport.Results = append(mod.netReport.Results, netcheck.ProbeResult{Target: builtin, Status: netcheck.StatusOK, Reachable: true})
	mod.netReportRev.Bump()
	// Click real single-target Retest button on the failed custom row to exercise retest failure toast + snapshot write.
	if err := tt.Click(i18n.T("t_network_btn_retest_short")); err != nil {
		t.Fatalf("click row retest button failed: %v", err)
	}
	drainUI(func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.toasts) > 0
	}, 4*time.Second)

	// Submit malformed URL containing query token & fragment via real button click to exercise invalid URL toast.
	mod.netCustomURL = "://bad host?token=sk-invalid-toast-555#bad_frag_444"
	mod.probeRev.Bump()
	tt.Frame()
	if err := tt.Click(i18n.T("t_network_custom_probe_btn")); err != nil {
		t.Fatalf("click custom probe button for invalid URL failed: %v", err)
	}
	tt.Frame()

	secrets := []string{
		"SuperPass88", "sk-query-secret-999", "hmac_sig_777", "bare_query_tok", "frag_secret_666",
		"sk-invalid-toast-555", "bad_frag_444",
	}
	assertZeroSecretLeakEverywhere("failed_probe_and_toasts_privacy", secrets...)

	// Wait briefly for saveNetworkSnapshotAsync goroutine to flush to Pebble KV and inspect raw persisted bytes.
	var snapRaw []byte
	snapDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(snapDeadline) {
		raw, ok, gerr := kv.GetCompressed(netSnapshotKVNamespace, netSnapshotKVKey)
		if gerr == nil && ok && len(raw) > 0 {
			snapRaw = raw
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(snapRaw) == 0 {
		t.Fatal("expected network snapshot persisted to Pebble KV")
	}
	var saved cachedNetworkSnapshot
	if err := json.Unmarshal(snapRaw, &saved); err != nil || len(saved.Report.Results) != 1 ||
		saved.Report.Results[0].Target.ID != builtin.ID || saved.Report.Summary.Total != 1 || strings.Contains(string(snapRaw), closedAddr) {
		t.Fatalf("expected only the built-in result and its summary, err=%v", err)
	}
	snapStr := string(snapRaw)
	for _, sec := range secrets {
		if strings.Contains(snapStr, sec) {
			t.Fatalf("persisted Pebble KV snapshot leaked sensitive credential/query/fragment %q:\n%s", sec, snapStr)
		}
	}

	// A pre-upgrade snapshot may still contain a custom target.
	saved.Report.Results = append(saved.Report.Results, *mod.netCustomResult)
	legacy, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := kv.PutCompressed(netSnapshotKVNamespace, netSnapshotKVKey, legacy); err != nil {
		t.Fatal(err)
	}
	restored := New()
	if err := restored.Init(h); err != nil {
		t.Fatal(err)
	}
	if rows := restored.netReport.Results; len(rows) != 1 || rows[0].Target.ID != builtin.ID || restored.netReport.Summary.Total != 1 {
		t.Fatal("legacy snapshot restored a session-only target")
	}
	_ = restored.Shutdown(context.Background())

	// 2. Round-2 P2 #5: Out-of-order concurrent completion on same host (/api/a finishes AFTER /api/b).
	h.cfg.PrivacyMask = false
	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/a" {
			select {
			case <-enteredA:
			default:
				close(enteredA)
			}
			<-releaseA
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tgSlowA, err := netcheck.NormalizeUserTarget(srv.URL + "/api/a")
	if err != nil {
		t.Fatal(err)
	}
	mod.netReport.Results = []netcheck.ProbeResult{{Target: tgSlowA, Status: netcheck.StatusOK, Reachable: true, StatusCode: 200}}
	mod.netReportRev.Bump()
	mod.probeRev.Bump()
	tt.Frame()

	// Start single-target retest for /api/a via UI click, wait until server receives /api/a, then submit /api/b via UI click.
	if err := tt.Click(i18n.T("t_network_btn_retest_short")); err != nil {
		t.Fatalf("click retest for /api/a failed: %v", err)
	}
	select {
	case <-enteredA:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for /api/a request to enter server")
	}

	mod.netCustomURL = srv.URL + "/api/b"
	mod.probeRev.Bump()
	tt.Frame()
	if err := tt.Click(i18n.T("t_network_custom_probe_btn")); err != nil {
		t.Fatalf("click custom probe for /api/b failed: %v", err)
	}
	drainUI(func() bool {
		return !mod.netCustomRunning && mod.netCustomResult != nil && strings.HasSuffix(mod.netCustomResult.Target.URL, "/api/b")
	}, 3*time.Second)

	// Now let /api/a finish late and drain all queued UI callbacks.
	close(releaseA)
	time.Sleep(60 * time.Millisecond)
	drainUI(func() bool { return len(h.updates) == 0 }, 500*time.Millisecond)

	gotRaceRow, ok := mod.probeResultByID(tgSlowA.ID)
	if !ok || !strings.HasSuffix(gotRaceRow.Target.URL, "/api/b") || !strings.Contains(strings.Join(tt.Texts(), "\n"), "/api/b") {
		t.Fatalf("late /api/a overwrote newer /api/b result: row=%+v", gotRaceRow)
	}

	// 3. Round-2 P2 #4: Mid-probe auto-proxy change discovered FIRST by acceptsProxyResult must auto-recheck both check & exit audit.
	var curAutoProxy atomic.Value
	curAutoProxy.Store("http://127.0.0.1:7890")
	mod.autoProxyResolver = func() (string, string, string, string, error) {
		return curAutoProxy.Load().(string), "sys", "", "", nil
	}
	mod.netMode = netcheck.ProxyAuto
	mod.refreshAutoProxySnapshot()
	mod.netLiveChecked = false

	checkGate := make(chan struct{})
	var checkEntered atomic.Bool
	var checkCallsForNewProxy, auditCallsForNewProxy atomic.Int32

	mod.netCheckRunner = func(_ context.Context, targets []netcheck.ProbeTarget, opts netcheck.Options, _ func(netcheck.ProgressEvent)) netcheck.CheckReport {
		pURL := opts.AutoProxy.Display()
		if strings.Contains(pURL, "7890") && checkEntered.CompareAndSwap(false, true) {
			<-checkGate
		}
		if strings.Contains(pURL, "10809") {
			checkCallsForNewProxy.Add(1)
		}
		return netcheck.CheckReport{
			Mode:           netcheck.ProxyAuto,
			EffectiveProxy: pURL,
			ProxySource:    "sys",
			FinishedAt:     time.Now(),
			Results:        netcheck.PendingResults(targets[:min(1, len(targets))], netcheck.StatusOK),
		}
	}
	mod.exitAuditRunner = func(_ context.Context, opts netcheck.ExitAuditOptions, _ *netcheck.GeoResolver) netcheck.ExitAuditReport {
		pURL := opts.AutoProxy.Display()
		if strings.Contains(pURL, "10809") {
			auditCallsForNewProxy.Add(1)
		}
		return netcheck.ExitAuditReport{ProxyMode: netcheck.ProxyAuto, EffectiveProxy: pURL, CheckedAt: time.Now(), GlobalExit: netcheck.GeoPoint{IP: "8.8.8.8"}}
	}

	mod.RunNetworkCheckAsync(false, false)
	waitGate := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitGate) && !checkEntered.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !checkEntered.Load() {
		t.Fatal("first auto-proxy check did not enter runner")
	}
	// Mutate system proxy mid-probe WITHOUT calling refreshAutoProxySnapshotAsync first!
	curAutoProxy.Store("http://127.0.0.1:10809")
	close(checkGate)

	drainUI(func() bool {
		ms := mod.ensureRouteMapUI()
		return checkCallsForNewProxy.Load() >= 1 && auditCallsForNewProxy.Load() >= 1 && mod.netLiveChecked && ms.ExitAuditLoaded
	}, 3*time.Second)

	ms := mod.ensureRouteMapUI()
	if checkCallsForNewProxy.Load() == 0 || auditCallsForNewProxy.Load() == 0 || !mod.netLiveChecked || !ms.ExitAuditLoaded {
		t.Fatalf("mid-probe auto-proxy change left stale/blank results: newChecks=%d newAudits=%d liveChecked=%v auditLoaded=%v",
			checkCallsForNewProxy.Load(), auditCallsForNewProxy.Load(), mod.netLiveChecked, ms.ExitAuditLoaded)
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}
