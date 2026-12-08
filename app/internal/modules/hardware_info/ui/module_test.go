package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	hw "agent_deck/internal/modules/hardware_info"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubHWHost struct {
	cfg      appcfg.Config
	demo     bool
	query    string
	copied   []string
	toasts   []host.ToastSpec
	navs     []host.ModuleID
	overlays *host.OverlayStack
	events   *uistore.EventBus
	services *host.ServiceStore
	saves    *host.SaveCoordinator
}

func newStubHWHost(demo bool) *stubHWHost {
	return &stubHWHost{
		cfg:      appcfg.DefaultConfig(),
		demo:     demo,
		overlays: &host.OverlayStack{},
		events:   uistore.NewEventBus(),
		services: host.NewServiceStore(),
		saves:    host.NewSaveCoordinator(),
	}
}

func (h *stubHWHost) ActiveModule() host.ModuleID                                 { return host.ModuleHardware }
func (h *stubHWHost) Navigate(id host.ModuleID, _ any)                            { h.navs = append(h.navs, id) }
func (h *stubHWHost) SetSidebarMode(string)                                       {}
func (h *stubHWHost) Config() appcfg.Config                                       { return h.cfg }
func (h *stubHWHost) UpdateConfig(fn func(*appcfg.Config))                        { fn(&h.cfg) }
func (h *stubHWHost) SaveConfigAsync()                                            {}
func (h *stubHWHost) Layout() appcfg.DataLayout                                   { return appcfg.DataLayout{} }
func (h *stubHWHost) DataDir() string                                             { return "" }
func (h *stubHWHost) SnapDir() string                                             { return "" }
func (h *stubHWHost) ConfigPath() string                                          { return "" }
func (h *stubHWHost) Hub() *storage.Hub                                           { return nil }
func (h *stubHWHost) Writable() bool                                              { return true }
func (h *stubHWHost) IsDemo() bool                                                { return h.demo }
func (h *stubHWHost) IsDev() bool                                                 { return false }
func (h *stubHWHost) DisableDesktop() bool                                        { return true }
func (h *stubHWHost) IsRTL() bool                                                 { return false }
func (h *stubHWHost) IsCJK() bool                                                 { return true }
func (h *stubHWHost) EffectiveLocale() string                                     { return i18n.Active() }
func (h *stubHWHost) StartedAt() time.Time                                        { return time.Now() }
func (h *stubHWHost) Query() string                                               { return h.query }
func (h *stubHWHost) SetQuery(q string)                                           { h.query = q }
func (h *stubHWHost) Window() *mygo.Window                                        { return nil }
func (h *stubHWHost) Overlays() *host.OverlayStack                                { return h.overlays }
func (h *stubHWHost) Events() *uistore.EventBus                                   { return h.events }
func (h *stubHWHost) Services() *host.ServiceStore                                { return h.services }
func (h *stubHWHost) SaveQueues() *host.SaveCoordinator                           { return h.saves }
func (h *stubHWHost) Terminal() host.TerminalPort                                 { return nil }
func (h *stubHWHost) Editor() host.EditorPort                                     { return nil }
func (h *stubHWHost) CopyToClipboard(text string)                                 { h.copied = append(h.copied, text) }
func (h *stubHWHost) Environments() []envscan.Environment                         { return nil }
func (h *stubHWHost) RefreshAll()                                                 {}
func (h *stubHWHost) RecordChange(appcfg.ChangeRecord)                            {}
func (h *stubHWHost) RefreshChangeLogs()                                          {}
func (h *stubHWHost) ShowAndFocus()                                               {}
func (h *stubHWHost) RequestQuitForRelaunch()                                     {}
func (h *stubHWHost) UpdateUI(fn func())                                          { fn() }
func (h *stubHWHost) Toast(spec host.ToastSpec)                                   { h.toasts = append(h.toasts, spec) }
func (h *stubHWHost) Notify(host.NotificationSpec)                                {}
func (h *stubHWHost) Confirm(host.ConfirmSpec)                                    {}
func (h *stubHWHost) OpenFileLock(host.FileLockSpec)                              {}
func (h *stubHWHost) TrackFeature(string, string, string, map[string]any)         {}

func TestHardwareModuleRenderAllTabsAndTickGuard(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	h := newStubHWHost(true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	// 1. 离页前必须 0Hz 零唤醒
	now := time.Now()
	if mod.NeedsUITick(now, 1) {
		t.Fatal("expected NeedsUITick=false before OnEnter (0Hz idle wakeup)")
	}
	mod.OnEnter()
	if mod.NeedsUITick(time.Now(), 2) {
		t.Fatal("expected NeedsUITick=false immediately after initial live sample (<2s)")
	}
	if !mod.NeedsUITick(time.Now().Add(3*time.Second), 3) {
		t.Fatal("expected NeedsUITick=true after >=2s interval while active & live enabled")
	}

	// 暂停实时监控后必须 0Hz
	mod.ToggleLiveMonitor()
	if mod.NeedsUITick(time.Now().Add(10*time.Second), 4) {
		t.Fatal("expected NeedsUITick=false when live monitor paused")
	}
	mod.ToggleLiveMonitor()

	// 离页后必须立即 0Hz
	mod.OnLeave()
	if mod.NeedsUITick(time.Now().Add(10*time.Second), 5) {
		t.Fatal("expected NeedsUITick=false after OnLeave")
	}
	mod.OnEnter()

	// 2. 渲染全部 5 个子页签，验证零 panic 与零未追踪信号读
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pDark.Canvas)).Children(func() {
			mod.Render(pDark)
		})
	}, 1280, 820)
	tt.SetLocale("zh-Hans")

	for _, tab := range []int{hwTabOverview, hwTabCompute, hwTabGraphics, hwTabStorage, hwTabAI} {
		mod.ws.Tab = tab
		mod.tabRev.Bump()
		tt.Frame()
	}

	// 切回总览并验证一键复制配置单 & 联动跳转
	mod.ws.Tab = hwTabOverview
	mod.tabRev.Bump()
	tt.Frame()

	if err := tt.Click(i18n.T("t_hw_btn_copy_spec")); err != nil {
		t.Fatalf("Click copy spec sheet failed: %v", err)
	}
	tt.Frame()
	if len(h.copied) == 0 || !strings.Contains(h.copied[len(h.copied)-1], "RTX 4090") {
		t.Fatalf("expected spec sheet copied to clipboard, got %v", h.copied)
	}

	// 3. 无关全局 BumpUI 必须保持 0 节点重建且 0 未追踪读
	before := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	after := tt.Stats()
	if delta := after.Made - before.Made; delta != 0 {
		t.Fatalf("expected 0 nodes rebuilt on unrelated global BumpUI, got delta=%d", delta)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked signal reads, got %v", u)
	}
}

func TestHardwareOverviewFitsCompactViewportAllSections(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	h := newStubHWHost(true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	// 按最小内容视口 (920x630，对应 1080x680 主窗去掉侧栏与标题栏) 渲染总览，验证全 8 类硬件紧凑同屏展示
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pDark.Canvas)).Children(func() {
			mod.Render(pDark)
		})
	}, 920, 630)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	for _, secKey := range []string{
		"t_hw_sec_cpu",
		"t_hw_sec_gpu",
		"t_hw_sec_memory",
		"t_hw_sec_board",
		"t_hw_sec_storage",
		"t_hw_sec_displays",
		"t_hw_sec_networks",
		"t_hw_sec_audio",
	} {
		want := i18n.T(secKey)
		if !tt.HasText(want) {
			t.Fatalf("expected compact overview to render section %q (%s)", want, secKey)
		}
	}

	// 验证左列最后一行（操作系统）与右列最后一项（音频设备）均落在 630px 单屏视口内，实现一屏全览
	osRect, ok := tt.Find(i18n.T("t_hw_field_os"))
	if !ok {
		t.Fatal("expected OS row in compact overview")
	}
	lastAudio := mod.ws.Snapshot.Audio[len(mod.ws.Snapshot.Audio)-1].Name
	audRect, ok := tt.Find(lastAudio)
	if !ok {
		t.Fatalf("expected last audio item %q in compact overview", lastAudio)
	}
	osBottom := osRect.Y + osRect.H
	audBottom := audRect.Y + audRect.H
	t.Logf("compact overview (920x630): left-col bottom=%.1fpx, right-col bottom=%.1fpx", osBottom, audBottom)
	if osBottom > 620 || audBottom > 620 {
		t.Fatalf("compact overview overflows single 630px viewport: left=%.1fpx, right=%.1fpx", osBottom, audBottom)
	}
}

func TestHardwareGraphicsLiveRefreshMultiGPUMatchingAndRealScanFit(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	// #8 & #9: 多显卡按显存排序后仍精确按 NVMLIndex / 名称 1-to-1 匹配，且显卡详情页随 liveRev 实时刷新
	h := newStubHWHost(true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	// 模拟按显存降序排列的两张 NVIDIA 显卡（GPU[0]=RTX 4090 实际 NVML=1，GPU[1]=RTX 3060 实际 NVML=0）
	mod.ws.Snapshot.GPUs = []hw.GPUInfo{
		{Index: 0, Name: "NVIDIA GeForce RTX 4090", VRAMBytes: 24 << 30, Discrete: true, IsNVIDIA: true, HasNVMLIndex: true, NVMLIndex: 1, TelemetryAvailable: true, UtilizationPct: 10, TempC: 35},
		{Index: 1, Name: "NVIDIA GeForce RTX 3060", VRAMBytes: 12 << 30, Discrete: true, IsNVIDIA: true, HasNVMLIndex: true, NVMLIndex: 0, TelemetryAvailable: true, UtilizationPct: 5, TempC: 31},
	}
	mod.ws.Tab = hwTabGraphics
	mod.bumpAll()

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pDark.Canvas)).Children(func() {
			mod.Render(pDark)
		})
	}, 1100, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 推送新遥测样本（NVML 0=RTX 3060 41°C，NVML 1=RTX 4090 91% / 83°C），仅 Bump liveRev
	mod.applyLiveSampleLocked(hw.LiveTelemetry{
		GPUs: []hw.GPULiveSample{
			{Index: 0, Name: "NVIDIA GeForce RTX 3060", Available: true, UtilizationPct: 22, TempC: 41, PowerW: 45, VRAMUsedBytes: 2 << 30, VRAMTotalBytes: 12 << 30},
			{Index: 1, Name: "NVIDIA GeForce RTX 4090", Available: true, UtilizationPct: 91, TempC: 83, PowerW: 360, VRAMUsedBytes: 18 << 30, VRAMTotalBytes: 24 << 30},
		},
	})
	mod.liveRev.Bump()
	tt.Frame()

	if mod.ws.Snapshot.GPUs[0].TempC != 83 || mod.ws.Snapshot.GPUs[0].UtilizationPct != 91 {
		t.Fatalf("GPU[0] (RTX 4090) matched wrong live sample: %+v", mod.ws.Snapshot.GPUs[0])
	}
	if mod.ws.Snapshot.GPUs[1].TempC != 41 || mod.ws.Snapshot.GPUs[1].UtilizationPct != 22 {
		t.Fatalf("GPU[1] (RTX 3060) matched wrong live sample: %+v", mod.ws.Snapshot.GPUs[1])
	}
	if !tt.HasText("GPU 91% · 83°C") || !tt.HasText("GPU 22% · 41°C") {
		t.Fatalf("expected Graphics detail tab to reflect refreshed live GPU telemetry on liveRev bump")
	}

	// 总览卡片的 GPU 温度必须同样订阅 liveRev，无需 contentRev 重建即同步刷新
	mod.ws.Tab = hwTabOverview
	mod.tabRev.Bump()
	mod.contentRev.Bump()
	tt.Frame()
	if !tt.HasText("- · 83°C") || !tt.HasText("- · 41°C") {
		t.Fatalf("expected overview GPU card to show initial 83°C / 41°C before live update, texts=%v", tt.Texts())
	}
	mod.applyLiveSampleLocked(hw.LiveTelemetry{
		GPUs: []hw.GPULiveSample{
			{Index: 0, Name: "NVIDIA GeForce RTX 3060", Available: true, UtilizationPct: 18, TempC: 39, PowerW: 40, VRAMUsedBytes: 2 << 30, VRAMTotalBytes: 12 << 30},
			{Index: 1, Name: "NVIDIA GeForce RTX 4090", Available: true, UtilizationPct: 95, TempC: 88, PowerW: 390, VRAMUsedBytes: 20 << 30, VRAMTotalBytes: 24 << 30},
		},
	})
	mod.liveRev.Bump()
	tt.Frame()
	if !tt.HasText("- · 88°C") || !tt.HasText("- · 39°C") {
		t.Fatalf("expected overview GPU card temperatures to refresh on liveRev bump without contentRev, texts=%v", tt.Texts())
	}

	// #11: 使用本机真实扫描结果在 920x630 最小内容视口下验证一屏完整显示
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	realSnap, err := hw.NewService().Scan(ctx)
	if err != nil {
		t.Fatalf("real hardware scan failed: %v", err)
	}
	mod.ws.Snapshot = realSnap
	mod.ws.Loaded = true
	mod.ws.Tab = hwTabOverview
	mod.bumpAll()

	ttReal := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pDark.Canvas)).Children(func() {
			mod.Render(pDark)
		})
	}, 920, 630)
	ttReal.SetLocale("zh-Hans")
	ttReal.Frame()

	osRect, ok := ttReal.Find(i18n.T("t_hw_field_os"))
	if !ok {
		t.Fatal("expected OS row rendered for real scan")
	}
	leftBottom := osRect.Y + osRect.H
	rightBottom := float32(0)
	if len(realSnap.Audio) > 0 {
		idx := min(len(realSnap.Audio)-1, 2)
		if r, ok := ttReal.Find(realSnap.Audio[idx].Name); ok {
			rightBottom = r.Y + r.H
		}
	}
	if rightBottom == 0 {
		if r, ok := ttReal.Find(i18n.T("t_hw_sec_audio")); ok {
			rightBottom = r.Y + r.H
		}
	}
	t.Logf("real-machine compact overview (920x630): left-col bottom=%.1fpx, right-col bottom=%.1fpx", leftBottom, rightBottom)
	if leftBottom > 625 || rightBottom > 625 {
		t.Fatalf("real-machine compact overview overflows 630px viewport: left=%.1fpx, right=%.1fpx", leftBottom, rightBottom)
	}
}
