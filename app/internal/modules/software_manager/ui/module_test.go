package ui

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubHost struct {
	demo        bool
	active      host.ModuleID
	query       string
	locale      string
	cfg         appcfg.Config
	overlays    *host.OverlayStack
	events      *uistore.EventBus
	services    *host.ServiceStore
	saveCoord   *host.SaveCoordinator
	toasts      []host.ToastSpec
	confirms    []host.ConfirmSpec
	locks       []host.FileLockSpec
	navigations []host.ModuleID
	navPayloads []any
	changes     []appcfg.ChangeRecord
	copied      []string
	uiQueue     chan func()
}

var _ host.HostContext = (*stubHost)(nil)

func newStubHost(demo bool) *stubHost {
	return &stubHost{
		demo:      demo,
		active:    host.ModuleSoftware,
		locale:    "zh-Hans",
		cfg:       appcfg.DefaultConfig(),
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

func newAsyncStubHost() *stubHost {
	h := newStubHost(false)
	h.uiQueue = make(chan func(), 128)
	return h
}

func (h *stubHost) drainUI() int {
	n := 0
	for {
		select {
		case fn := <-h.uiQueue:
			if fn != nil {
				fn()
			}
			n++
		default:
			return n
		}
	}
}

func (h *stubHost) waitUI(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		h.drainUI()
		if cond() {
			return
		}
		select {
		case fn := <-h.uiQueue:
			if fn != nil {
				fn()
			}
		case <-time.After(10 * time.Millisecond):
		}
	}
	h.drainUI()
	if !cond() {
		t.Fatalf("condition not satisfied within %s", timeout)
	}
}

func (h *stubHost) ActiveModule() host.ModuleID { return h.active }
func (h *stubHost) Navigate(id host.ModuleID, payload any) {
	h.active = id
	h.navigations = append(h.navigations, id)
	h.navPayloads = append(h.navPayloads, payload)
}
func (h *stubHost) SetSidebarMode(_ string)                       {}
func (h *stubHost) Confirm(spec host.ConfirmSpec)                 { h.confirms = append(h.confirms, spec) }
func (h *stubHost) OpenFileLock(spec host.FileLockSpec)           { h.locks = append(h.locks, spec) }
func (h *stubHost) Toast(spec host.ToastSpec)                     { h.toasts = append(h.toasts, spec) }
func (h *stubHost) Notify(_ host.NotificationSpec)                {}
func (h *stubHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	if h.uiQueue != nil {
		h.uiQueue <- fn
		return
	}
	fn()
}
func (h *stubHost) Config() appcfg.Config                { return h.cfg }
func (h *stubHost) UpdateConfig(fn func(*appcfg.Config)) { fn(&h.cfg) }
func (h *stubHost) SaveConfigAsync()                     {}
func (h *stubHost) Layout() appcfg.DataLayout            { return appcfg.DataLayout{} }
func (h *stubHost) DataDir() string                      { return "" }
func (h *stubHost) SnapDir() string                      { return "" }
func (h *stubHost) ConfigPath() string                   { return "" }
func (h *stubHost) Hub() *storage.Hub                    { return nil }
func (h *stubHost) Writable() bool                       { return true }
func (h *stubHost) IsDemo() bool                         { return h.demo }
func (h *stubHost) IsDev() bool                          { return false }
func (h *stubHost) DisableDesktop() bool                 { return true }
func (h *stubHost) IsRTL() bool                          { return i18n.IsRTL(h.locale) }
func (h *stubHost) IsCJK() bool                          { return i18n.IsCJK(h.locale) }
func (h *stubHost) EffectiveLocale() string              { return h.locale }
func (h *stubHost) StartedAt() time.Time                 { return time.Unix(0, 0) }
func (h *stubHost) Query() string                        { return h.query }
func (h *stubHost) SetQuery(q string)                    { h.query = q }
func (h *stubHost) Window() *mygo.Window                 { return nil }
func (h *stubHost) Overlays() *host.OverlayStack         { return h.overlays }
func (h *stubHost) Events() *uistore.EventBus            { return h.events }
func (h *stubHost) Services() *host.ServiceStore         { return h.services }
func (h *stubHost) SaveQueues() *host.SaveCoordinator    { return h.saveCoord }
func (h *stubHost) Terminal() host.TerminalPort          { return nil }
func (h *stubHost) Editor() host.EditorPort              { return nil }
func (h *stubHost) CopyToClipboard(text string)          { h.copied = append(h.copied, text) }
func (h *stubHost) Environments() []envscan.Environment  { return nil }
func (h *stubHost) RefreshAll()                          {}
func (h *stubHost) RecordChange(rec appcfg.ChangeRecord) { h.changes = append(h.changes, rec) }
func (h *stubHost) RefreshChangeLogs()                   {}
func (h *stubHost) ShowAndFocus()                        {}
func (h *stubHost) RequestQuitForRelaunch()              {}

type mockBackend struct {
	mu               sync.Mutex
	win32            []softwaremgr.SoftwareEntry
	appx             []softwaremgr.SoftwareEntry
	appxErr          error
	wingets          []softwaremgr.WinGetMatch
	cleaned          int
	orphans          int
	measureFn        func(ctx context.Context, dir string) (int64, bool, error)
	uninstallFn      func(ctx context.Context, entry softwaremgr.SoftwareEntry, plan softwaremgr.UninstallPlan) softwaremgr.UninstallResult
	scanLeftoversFn  func(ctx context.Context, target softwaremgr.SoftwareEntry, remaining []softwaremgr.SoftwareEntry) softwaremgr.LeftoverScanResult
	cleanLeftoversFn func(ctx context.Context, items []softwaremgr.LeftoverItem, snapshotDir string) softwaremgr.CleanupResult
}

func (b *mockBackend) IsElevated() bool { return false }
func (b *mockBackend) ScanWin32Registry(_ context.Context) ([]softwaremgr.SoftwareEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]softwaremgr.SoftwareEntry(nil), b.win32...), nil
}
func (b *mockBackend) ScanAppXPackages(_ context.Context) ([]softwaremgr.SoftwareEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.appxErr != nil {
		return nil, b.appxErr
	}
	return append([]softwaremgr.SoftwareEntry(nil), b.appx...), nil
}
func (b *mockBackend) ScanWinGetMatches(_ context.Context) ([]softwaremgr.WinGetMatch, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]softwaremgr.WinGetMatch(nil), b.wingets...), nil
}
func (b *mockBackend) MeasureDirSize(ctx context.Context, dir string) (int64, bool, error) {
	b.mu.Lock()
	fn := b.measureFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, dir)
	}
	return 99 << 20, true, nil
}
func (b *mockBackend) IsEntryStillRegistered(context.Context, softwaremgr.SoftwareEntry) (bool, error) {
	return false, nil
}
func (b *mockBackend) ExecuteUninstall(ctx context.Context, entry softwaremgr.SoftwareEntry, plan softwaremgr.UninstallPlan) softwaremgr.UninstallResult {
	b.mu.Lock()
	fn := b.uninstallFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, entry, plan)
	}
	return softwaremgr.UninstallResult{
		AppID:     entry.ID,
		AppName:   entry.DisplayName,
		Mode:      plan.Mode,
		Command:   plan.DisplayCommand,
		ElapsedMs: 120,
	}
}
func (b *mockBackend) ScanLeftovers(ctx context.Context, target softwaremgr.SoftwareEntry, remaining []softwaremgr.SoftwareEntry) softwaremgr.LeftoverScanResult {
	b.mu.Lock()
	fn := b.scanLeftoversFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, target, remaining)
	}
	return softwaremgr.FinalizeLeftoverScan(softwaremgr.LeftoverScanResult{
		AppID:   target.ID,
		AppName: target.DisplayName,
		Items: []softwaremgr.LeftoverItem{
			{ID: "dir-1", Kind: softwaremgr.LeftoverDir, Path: `C:\Users\demo\AppData\Local\` + target.DisplayName, SizeBytes: 42 << 20, Confidence: softwaremgr.ConfidenceHigh, ReasonCode: "appdata_exact", Selected: true},
		},
	})
}
func (b *mockBackend) CleanLeftovers(ctx context.Context, items []softwaremgr.LeftoverItem, snapshotDir string) softwaremgr.CleanupResult {
	b.mu.Lock()
	fn := b.cleanLeftoversFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, items, snapshotDir)
	}
	b.mu.Lock()
	b.cleaned += len(items)
	b.mu.Unlock()
	removed := make([]string, 0, len(items))
	for _, it := range items {
		if it.Selected && !it.Protected {
			removed = append(removed, it.ID)
		}
	}
	return softwaremgr.CleanupResult{
		RemovedCount:   len(removed),
		RemovedIDs:     removed,
		ReclaimedBytes: 42 << 20,
		LockedPaths:    []string{`C:\Users\demo\AppData\Local\LockedApp\lock.dll`},
	}
}
func (b *mockBackend) RemoveOrphanKey(_ context.Context, _ softwaremgr.SoftwareEntry, _ string) (string, error) {
	b.mu.Lock()
	b.orphans++
	b.mu.Unlock()
	return "backup.reg", nil
}
func (b *mockBackend) OpenInstallLocation(_ string) error { return nil }
func (b *mockBackend) OpenRegistryKey(_, _ string) error  { return nil }
func (b *mockBackend) OpenExternalURL(_ string) error     { return nil }

func TestSoftwareModuleDemoAnd16LocaleRender(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)

	h := newStubHost(true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())

	if mod.ID() != host.ModuleSoftware {
		t.Fatalf("unexpected module ID: %s", mod.ID())
	}
	if len(mod.Commands()) < 4 {
		t.Fatalf("expected >=4 command palette actions")
	}

	// 验证 Demo 渲染覆盖全部 16 语种（含阿拉伯语 RTL）、日夜模式、最小窗口 1080x680 及 4 个弹窗无 panic
	var activePal uikit.Palette
	tt := ui.NewTester(func() {

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(activePal.Canvas)).Children(func() {
			mod.Render(activePal)
		})
		h.Overlays().RenderAll(activePal)
	}, 1280, 760)

	for _, info := range i18n.SupportedLocales {
		i18n.SetActive(info.Tag)
		h.locale = info.Tag
		mod.RefreshDemoLocalizedData()
		activePal = uikit.PaletteForOptions("default", info.Tag == "ar", 100)
		tt.SetLocale(info.Tag)
		if info.Tag == "ar" {
			tt.SetDirection(ui.RightToLeft)
		} else {
			tt.SetDirection(ui.LeftToRight)
		}
		uikit.BumpUI()
		tt.Frame()
	}

	// 验证最小窗口 1080x680 护眼日夜模式渲染并确认代表性软件真实可见
	i18n.SetActive("zh-Hans")
	h.locale = "zh-Hans"
	activePal = uikit.PaletteFor(false)
	minTT := ui.NewTester(func() {

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(activePal.Canvas)).Children(func() {
			mod.Render(activePal)
		})
		h.Overlays().RenderAll(activePal)
	}, 1080, 680)
	minTT.SetLocale("zh-Hans")
	minTT.Frame()
	if !minTT.HasText("Docker Desktop") {
		t.Fatalf("expected Docker Desktop rendered in software list")
	}

	// 测试单软件卸载 -> 渲染弹窗 -> 自动进入残留扫描 -> 渲染弹窗 -> 清理闭环
	target := mod.ws.Report.Entries[0]
	mod.OpenUninstallModal(target, true)
	uikit.BumpUI()
	minTT.Frame()
	mod.StartSingleUninstallAsync()
	if !mod.ws.LeftoverModal.Open || len(mod.ws.LeftoverModal.ScanResult.Items) == 0 {
		t.Fatalf("expected auto leftover scan modal after demo uninstall")
	}
	uikit.BumpUI()
	minTT.Frame()
	mod.CleanSelectedLeftoversAsync()
	if !mod.ws.LeftoverModal.CleanDone || mod.ws.LeftoverModal.CleanRes.RemovedCount == 0 {
		t.Fatalf("expected demo leftover cleanup success")
	}
	mod.ws.LeftoverModal.Open = false

	// 测试批量队列 + 跨模块跳转到空间分析 + 路由接收定位
	mod.toggleChecked(mod.ws.Report.Entries[0].ID)
	mod.OpenBatchModal(true)
	if !mod.ws.BatchModal.Open || len(mod.ws.BatchModal.Rows) != 1 {
		t.Fatalf("expected batch modal with 1 queued app")
	}
	uikit.BumpUI()
	minTT.Frame()
	mod.StartBatchUninstallAsync()

	mod.AnalyzeInDiskLens(softwaremgr.SoftwareEntry{InstallLocation: `C:\Program Files\Demo`})
	if len(h.navigations) == 0 || h.navigations[len(h.navigations)-1] != host.ModuleDisk {
		t.Fatalf("expected navigation to ModuleDisk")
	}

	mod.OnNavigate("Discord")
	if h.Query() != "Discord" {
		t.Fatalf("OnNavigate should set search query, got %q", h.Query())
	}

	// 测试导出弹窗与文件占用解锁联动
	mod.OpenExportModal()
	uikit.BumpUI()
	minTT.Frame()
	mod.CopyExportedList()
	if len(h.copied) == 0 {
		t.Fatalf("expected copied export content")
	}
	mod.RequestUnlockLockedPath(`C:\Temp\locked.dll`)
	if len(h.locks) != 1 {
		t.Fatalf("expected filelock dialog request")
	}
}

func TestCaptureSoftwareDesignSnapshots(t *testing.T) {
	outDir := os.Getenv("CAPTURE_SOFTWARE_DIR")
	if outDir == "" {
		t.Skip("CAPTURE_SOFTWARE_DIR not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir snapshot dir: %v", err)
	}
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("zh-Hans")

	h := newStubHost(true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())

	var activePal uikit.Palette
	tt := ui.NewTester(func() {
		c := ui.Current()

		c.Root().Lang("zh-Hans").Direction(ui.LeftToRight).Style(s.Background(activePal.Canvas), s.TextColor(activePal.Text))

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(activePal.Canvas)).Children(func() {
			mod.Render(activePal)
		})
		h.Overlays().RenderAll(activePal)
	}, 1280, 760)
	tt.SetScale(2)
	tt.SetLocale("zh-Hans")

	saveShot := func(name string) {
		t.Helper()
		uikit.BumpUI()
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		img := tt.Image()
		if img == nil {
			t.Fatalf("nil image for %s", name)
		}
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
	}

	// 1. 护眼日间模式 + 详情面板
	activePal = uikit.PaletteFor(false)
	saveShot("01_software_light_detail.png")

	// 2. 曜石夜间模式 + 多选批量栏
	activePal = uikit.PaletteFor(true)
	mod.toggleChecked(mod.ws.Report.Entries[0].ID)
	mod.toggleChecked(mod.ws.Report.Entries[1].ID)
	saveShot("02_software_dark_batch.png")

	// 3. 卸载确认弹窗
	mod.OpenUninstallModal(mod.ws.Report.Entries[0], true)
	saveShot("03_software_uninstall_modal.png")
	mod.ws.UninstallModal.Open = false

	// 4. 深度残留扫描与安全清理弹窗
	mod.OpenLeftoverScanModal(mod.ws.Report.Entries[0])
	saveShot("04_software_leftover_modal.png")
}

func TestSoftwareModuleAsyncMockBackendWorkflow(t *testing.T) {
	h := newAsyncStubHost()
	mb := &mockBackend{
		win32: []softwaremgr.SoftwareEntry{
			{
				ID:              "reg:1",
				DisplayName:     "MockApp",
				Version:         "1.0.0",
				Source:          softwaremgr.SourceWin32User,
				Scope:           "user",
				InstallerKind:   softwaremgr.InstallerInno,
				InstallLocation: `C:\Users\demo\AppData\Local\MockApp`,
				UninstallString: `"C:\Users\demo\AppData\Local\MockApp\unins000.exe"`,
				RegistryRoot:    "HKCU",
				RegistryKeyPath: `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\MockApp`,
			},
			{
				ID:              "reg:orphan",
				DisplayName:     "BrokenApp",
				Source:          softwaremgr.SourceWin32User,
				Scope:           "user",
				RegistryRoot:    "HKCU",
				RegistryKeyPath: `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\BrokenApp`,
				IsOrphaned:      true,
			},
		},
		appx: []softwaremgr.SoftwareEntry{
			{
				ID:              "appx:1",
				DisplayName:     "MockStoreApp",
				Source:          softwaremgr.SourceAppX,
				PackageFullName: "Mock.StoreApp_1.0_x64__abc",
			},
		},
		wingets: []softwaremgr.WinGetMatch{
			{Name: "MockApp", ID: "Vendor.MockApp", Version: "1.0.0", Available: "1.1.0", Source: "winget"},
		},
	}

	mod := New()
	_ = mod.Init(h)
	mod.AttachTestBackend(mb, t.TempDir())
	mod.ScanAllAsync(true)

	h.waitUI(t, 2*time.Second, func() bool {
		return mod.ws.Loaded && mod.ws.Report.AppXLoaded && len(mod.ws.Report.Entries) == 3
	})

	mod.SyncWinGetAsync()
	h.waitUI(t, 2*time.Second, func() bool {
		return mod.ws.Report.WinGetLoaded
	})
	if mod.ws.Report.Summary.WinGetCount != 1 {
		t.Fatalf("expected 1 winget match, got %d", mod.ws.Report.Summary.WinGetCount)
	}

	// 测试强删孤儿项确认与执行
	mod.RequestRemoveOrphanKey(mb.win32[1])
	if len(h.confirms) != 1 {
		t.Fatalf("expected confirm modal before orphan removal")
	}
	h.confirms[0].OnConfirm()
	h.waitUI(t, 2*time.Second, func() bool {
		mb.mu.Lock()
		defer mb.mu.Unlock()
		return mb.orphans == 1
	})

	_ = mod.Shutdown(context.Background())
}

func TestUninstallStillRegisteredBlocksLeftoverCleanup(t *testing.T) {
	h := newAsyncStubHost()
	app := softwaremgr.SoftwareEntry{
		ID:              "reg:live",
		DisplayName:     "StillRunningApp",
		Source:          softwaremgr.SourceWin32User,
		Scope:           "user",
		UninstallString: `"C:\Users\demo\AppData\Local\StillRunningApp\unins000.exe"`,
		RegistryRoot:    "HKCU",
		RegistryKeyPath: `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\StillRunningApp`,
	}
	mb := &mockBackend{
		win32: []softwaremgr.SoftwareEntry{app},
		uninstallFn: func(_ context.Context, entry softwaremgr.SoftwareEntry, plan softwaremgr.UninstallPlan) softwaremgr.UninstallResult {
			return softwaremgr.UninstallResult{
				AppID:           entry.ID,
				AppName:         entry.DisplayName,
				Mode:            plan.Mode,
				Command:         plan.DisplayCommand,
				StillRegistered: true,
			}
		},
	}

	mod := New()
	_ = mod.Init(h)
	mod.AttachTestBackend(mb, t.TempDir())
	mod.ScanAllAsync(true)
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.Loaded })

	mod.OpenUninstallModal(app, false)
	mod.ws.UninstallModal.ScanLeftoverNext = true
	mod.StartSingleUninstallAsync()
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.UninstallModal.Done })

	if mod.ws.LeftoverModal.Open {
		t.Fatalf("StillRegistered=true MUST NOT auto-open leftover scan modal")
	}
	if _, exists := mod.findEntryByID(app.ID); !exists {
		t.Fatalf("StillRegistered=true MUST NOT remove app from inventory")
	}
	foundWarn := false
	for _, ts := range h.toasts {
		if ts.Kind == "warning" {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected warning toast when StillRegistered=true, got: %+v", h.toasts)
	}
	_ = mod.Shutdown(context.Background())
}

func TestBatchStopRemainingAndAsyncAutoLeftoverRender(t *testing.T) {
	// Part A: RequestStopRemainingBatch 绝不取消当前运行项的 context，仅中止后续队列项
	h := newAsyncStubHost()
	app1 := softwaremgr.SoftwareEntry{
		ID: "reg:b1", DisplayName: "BatchAppOne", Source: softwaremgr.SourceWin32User, Scope: "user",
		UninstallString: `"C:\Apps\One\unins000.exe"`,
	}
	app2 := softwaremgr.SoftwareEntry{
		ID: "reg:b2", DisplayName: "BatchAppTwo", Source: softwaremgr.SourceWin32User, Scope: "user",
		UninstallString: `"C:\Apps\Two\unins000.exe"`,
	}
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstCtxCancelled atomic.Bool
	var secondStarted atomic.Bool

	mb := &mockBackend{
		win32: []softwaremgr.SoftwareEntry{app1, app2},
		uninstallFn: func(ctx context.Context, entry softwaremgr.SoftwareEntry, plan softwaremgr.UninstallPlan) softwaremgr.UninstallResult {
			if entry.ID == app1.ID {
				close(firstStarted)
				<-releaseFirst
				if ctx.Err() != nil {
					firstCtxCancelled.Store(true)
				}
				return softwaremgr.UninstallResult{AppID: entry.ID, AppName: entry.DisplayName, Mode: plan.Mode}
			}
			secondStarted.Store(true)
			return softwaremgr.UninstallResult{AppID: entry.ID, AppName: entry.DisplayName, Mode: plan.Mode}
		},
	}

	mod := New()
	_ = mod.Init(h)
	mod.AttachTestBackend(mb, t.TempDir())
	mod.ScanAllAsync(true)
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.Loaded })

	mod.toggleChecked(app1.ID)
	mod.toggleChecked(app2.ID)
	mod.OpenBatchModal(false)
	mod.StartBatchUninstallAsync()

	<-firstStarted
	mod.RequestStopRemainingBatch()
	close(releaseFirst)

	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.BatchModal.Done })
	if firstCtxCancelled.Load() {
		t.Fatalf("RequestStopRemainingBatch MUST NOT cancel currently running uninstall context")
	}
	if secondStarted.Load() {
		t.Fatalf("RequestStopRemainingBatch MUST prevent queued pending item from starting")
	}
	if mod.ws.BatchModal.Rows[0].Status != "done" || mod.ws.BatchModal.Rows[1].Status != "cancelled" {
		t.Fatalf("unexpected batch statuses after graceful stop: row0=%s row1=%s", mod.ws.BatchModal.Rows[0].Status, mod.ws.BatchModal.Rows[1].Status)
	}
	if mod.ws.LeftoverModal.Open {
		t.Fatalf("aborted batch should not auto-open leftover modal")
	}
	_ = mod.Shutdown(context.Background())

	// Part B: 异步排队的 UpdateUI 下，批量卸载正常完成后必须自动打开合并残留弹窗，且多软件渲染无重复控件 key panic
	h2 := newAsyncStubHost()
	mb2 := &mockBackend{
		win32: []softwaremgr.SoftwareEntry{app1, app2},
		scanLeftoversFn: func(_ context.Context, target softwaremgr.SoftwareEntry, _ []softwaremgr.SoftwareEntry) softwaremgr.LeftoverScanResult {
			// 刻意两款软件都返回相同局部 ID "dir-1"，验证 FinalizeLeftoverScan 去重区分
			return softwaremgr.LeftoverScanResult{
				AppID:   target.ID,
				AppName: target.DisplayName,
				Items: []softwaremgr.LeftoverItem{
					{ID: "dir-1", Kind: softwaremgr.LeftoverDir, Path: `C:\Users\demo\AppData\Local\` + target.DisplayName, SizeBytes: 10 << 20, Confidence: softwaremgr.ConfidenceHigh, Selected: true},
				},
			}
		},
	}
	mod2 := New()
	_ = mod2.Init(h2)
	mod2.RegisterOverlays(h2.Overlays())
	mod2.AttachTestBackend(mb2, t.TempDir())
	mod2.ScanAllAsync(true)
	h2.waitUI(t, 2*time.Second, func() bool { return mod2.ws.Loaded })

	mod2.toggleChecked(app1.ID)
	mod2.toggleChecked(app2.ID)
	mod2.OpenBatchModal(false)
	mod2.ws.BatchModal.ScanLeftoverNext = true
	mod2.StartBatchUninstallAsync()

	// 先等待后台协程全部完成（确保 defer hardCancel() 已先执行），再集中消费主线程 UI 队列
	time.Sleep(80 * time.Millisecond)
	h2.waitUI(t, 2*time.Second, func() bool {
		return mod2.ws.LeftoverModal.Open && !mod2.ws.LeftoverModal.Scanning
	})
	if len(mod2.ws.LeftoverModal.ScanResult.Items) != 2 {
		t.Fatalf("expected 2 merged leftover items, got %d", len(mod2.ws.LeftoverModal.ScanResult.Items))
	}
	if mod2.ws.LeftoverModal.ScanResult.Items[0].ID == mod2.ws.LeftoverModal.ScanResult.Items[1].ID {
		t.Fatalf("merged batch leftover items have duplicate IDs: %+v", mod2.ws.LeftoverModal.ScanResult.Items)
	}

	// 真实 MyGo Tester 渲染两款软件合并残留弹窗，验证绝不报重复 widget key
	pal := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod2.Render(pal)
		})
		h2.Overlays().RenderAll(pal)
	}, 1280, 760)
	tt.Frame()
	_ = mod2.Shutdown(context.Background())
}

func TestLeftoverPartialCleanupRetentionAndUnlockRetryRaceSafety(t *testing.T) {
	h := newAsyncStubHost()
	var cleanCalls atomic.Int32
	mb := &mockBackend{
		cleanLeftoversFn: func(_ context.Context, items []softwaremgr.LeftoverItem, _ string) softwaremgr.CleanupResult {
			call := cleanCalls.Add(1)
			if call == 1 {
				// 仅清理第一项；第二项注册表失败；第三项未处理（模拟超时中断）
				return softwaremgr.CleanupResult{
					RemovedCount: 1,
					RemovedIDs:   []string{items[0].ID},
					FailedCount:  1,
					FailedIDs:    map[string]string{items[1].ID: "backup failed"},
					Errors:       []string{"reg backup failed"},
				}
			}
			// 第二次（解锁重试）清理剩余项
			removed := make([]string, 0, len(items))
			for _, it := range items {
				if it.Selected {
					removed = append(removed, it.ID)
				}
			}
			return softwaremgr.CleanupResult{
				RemovedCount: len(removed),
				RemovedIDs:   removed,
			}
		},
	}

	mod := New()
	_ = mod.Init(h)
	mod.AttachTestBackend(mb, t.TempDir())
	mod.ws.LeftoverModal = leftoverModalState{
		Open: true,
		Target: softwaremgr.SoftwareEntry{
			ID: "removed:1", DisplayName: "OldApp",
		},
		FilterConf: "all",
		ScanResult: softwaremgr.FinalizeLeftoverScan(softwaremgr.LeftoverScanResult{
			Items: []softwaremgr.LeftoverItem{
				{Kind: softwaremgr.LeftoverDir, Path: `C:\Users\demo\AppData\Local\OldApp\Cache`, Confidence: softwaremgr.ConfidenceHigh, Selected: true},
				{Kind: softwaremgr.LeftoverRegistryKey, Path: `HKCU\Software\OldApp`, RegistryRoot: "HKCU", RegistryPath: `Software\OldApp`, Confidence: softwaremgr.ConfidenceHigh, Selected: true},
				{Kind: softwaremgr.LeftoverFile, Path: `C:\Users\demo\AppData\Local\OldApp\pending.dat`, Confidence: softwaremgr.ConfidenceHigh, Selected: true},
			},
		}),
	}

	mod.CleanSelectedLeftoversAsync()
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.LeftoverModal.CleanDone && !mod.ws.LeftoverModal.Cleaning })

	// 严格仅移除 RemovedIDs 中的第 1 项；失败项与超时未处理项均必须保留在界面中供重试
	if len(mod.ws.LeftoverModal.ScanResult.Items) != 2 {
		t.Fatalf("failed and unprocessed leftover items must remain in UI, got %d items", len(mod.ws.LeftoverModal.ScanResult.Items))
	}

	// 验证 RequestUnlockLockedPath 的 RetryAction 从后台 goroutine 触发时，经主线程 UpdateUI 调度无数据竞争 (-race)
	mod.RequestUnlockLockedPath(`C:\Users\demo\AppData\Local\OldApp\pending.dat`)
	if len(h.locks) != 1 || h.locks[0].RetryAction == nil {
		t.Fatalf("expected filelock spec with RetryAction")
	}

	retryDone := make(chan struct{})
	go func() {
		defer close(retryDone)
		_ = h.locks[0].RetryAction()
	}()
	// 主线程并发读取弹窗状态并消费 UI 队列
	<-retryDone
	h.waitUI(t, 2*time.Second, func() bool {
		return cleanCalls.Load() == 2 && mod.ws.LeftoverModal.CleanDone && !mod.ws.LeftoverModal.Cleaning
	})
	if len(mod.ws.LeftoverModal.ScanResult.Items) != 0 {
		t.Fatalf("expected all remaining leftovers cleaned on retry, left=%d", len(mod.ws.LeftoverModal.ScanResult.Items))
	}
	_ = mod.Shutdown(context.Background())
}

func TestAppXRefreshErrorPreservesPreviousInventory(t *testing.T) {
	h := newAsyncStubHost()
	mb := &mockBackend{
		win32: []softwaremgr.SoftwareEntry{
			{ID: "reg:1", DisplayName: "DesktopApp", Source: softwaremgr.SourceWin32X64},
		},
		appx: []softwaremgr.SoftwareEntry{
			{ID: "appx:1", DisplayName: "StoreCalculator", Source: softwaremgr.SourceAppX, PackageFullName: "Microsoft.Calc_1.0_x64__abc"},
		},
	}

	// 1. 首次扫描 AppX 失败时：绝不伪造 AppXLoaded=true，并写入 AppXWarning
	mb.appxErr = errors.New("powershell appx timeout")
	mod := New()
	_ = mod.Init(h)
	mod.AttachTestBackend(mb, t.TempDir())
	mod.ScanAllAsync(true)
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.Loaded && !mod.ws.ScanningAppX })
	if mod.ws.Report.AppXLoaded {
		t.Fatalf("AppXLoaded must remain false when ScanAppX fails")
	}
	if mod.ws.Report.AppXWarning == "" {
		t.Fatalf("AppXWarning must be populated when ScanAppX fails")
	}

	// 2. 第二次扫描成功加载商店应用
	mb.mu.Lock()
	mb.appxErr = nil
	mb.mu.Unlock()
	mod.ScanAllAsync(true)
	h.waitUI(t, 2*time.Second, func() bool { return !mod.ws.ScanningAppX && mod.ws.Report.AppXLoaded })
	if len(mod.ws.Report.Entries) != 2 || mod.ws.Report.AppXWarning != "" {
		t.Fatalf("expected 2 entries and cleared AppXWarning, got count=%d warn=%q", len(mod.ws.Report.Entries), mod.ws.Report.AppXWarning)
	}

	// 3. 第三次刷新时 AppX 再次超时失败：必须保留上次商店应用清单，不得清空，且设置警告
	mb.mu.Lock()
	mb.appxErr = errors.New("appx refresh failed")
	mb.mu.Unlock()
	mod.ScanAllAsync(true)
	h.waitUI(t, 2*time.Second, func() bool { return !mod.ws.ScanningAppX && mod.ws.Report.AppXWarning != "" })
	foundStore := false
	for _, e := range mod.ws.Report.Entries {
		if e.ID == "appx:1" {
			foundStore = true
		}
	}
	if !foundStore {
		t.Fatalf("AppX failure on refresh MUST preserve previous AppX entries")
	}
	_ = mod.Shutdown(context.Background())
}

func TestClickSizeMeasurementPreservesRowOrderAndRespectsTruncation(t *testing.T) {
	h := newAsyncStubHost()
	var measureBytes atomic.Int64
	var measureExact atomic.Bool

	mb := &mockBackend{
		win32: []softwaremgr.SoftwareEntry{
			{ID: "reg:big", DisplayName: "BigApp", Source: softwaremgr.SourceWin32X64, SizeBytes: 200 << 20, InstallLocation: `C:\Apps\BigApp`},
			{ID: "reg:mid", DisplayName: "MidApp", Source: softwaremgr.SourceWin32X64, SizeBytes: 100 << 20, InstallLocation: `C:\Apps\MidApp`},
			{ID: "reg:small", DisplayName: "SmallApp", Source: softwaremgr.SourceWin32X64, SizeBytes: 10 << 20, InstallLocation: `C:\Apps\SmallApp`},
		},
		measureFn: func(_ context.Context, _ string) (int64, bool, error) {
			return measureBytes.Load(), measureExact.Load(), nil
		},
	}

	mod := New()
	_ = mod.Init(h)
	mod.AttachTestBackend(mb, t.TempDir())
	mod.ScanAllAsync(true)
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.Loaded && !mod.ws.ScanningAppX })

	// 默认按体积降序排列：BigApp (200MB), MidApp (100MB), SmallApp (10MB)
	before := mod.filteredEntries()
	if len(before) != 3 || before[0].ID != "reg:big" || before[1].ID != "reg:mid" || before[2].ID != "reg:small" {
		t.Fatalf("unexpected initial order: %+v", before)
	}

	// 1. 截断估算（50MB, exact=false）点击 MidApp (100MB)：绝不标为 SizeExact=true，也绝不把 100MB 覆写小成 50MB
	measureBytes.Store(50 << 20)
	measureExact.Store(false)
	mod.selectEntry(before[1], true)
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.MeasuringID == "" })
	mid, _ := mod.findEntryByID("reg:mid")
	if mid.SizeExact || mid.SizeBytes != 100<<20 {
		t.Fatalf("truncated measurement must not set SizeExact=true or shrink estimate: exact=%v size=%d", mid.SizeExact, mid.SizeBytes)
	}

	// 2. 精确测算（500MB, exact=true）点击末行 SmallApp (10MB)：体积必须实时更新为 500MB，但列表行顺序必须保持不动（绝不跳行）
	measureBytes.Store(500 << 20)
	measureExact.Store(true)
	mod.selectEntry(before[2], true)
	h.waitUI(t, 2*time.Second, func() bool { return mod.ws.MeasuringID == "" })

	after := mod.filteredEntries()
	if len(after) != 3 || after[0].ID != "reg:big" || after[1].ID != "reg:mid" || after[2].ID != "reg:small" {
		t.Fatalf("clicking an app and updating its size MUST NOT jump list order; got [%s, %s, %s]", after[0].ID, after[1].ID, after[2].ID)
	}
	if after[2].SizeBytes != 500<<20 || !after[2].SizeExact {
		t.Fatalf("displayed entry size must refresh live in place: size=%d exact=%v", after[2].SizeBytes, after[2].SizeExact)
	}

	// 3. 显式手动切换排序或刷新后，才按新体积重新排序
	mod.ws.rev.Bump()
	resorted := mod.filteredEntries()
	if resorted[0].ID != "reg:small" {
		t.Fatalf("explicit rev bump should apply updated size sort, got first=%s", resorted[0].ID)
	}
	_ = mod.Shutdown(context.Background())
}

func TestSoftwareUINoHardcodedCJK(t *testing.T) {
	files := []string{"module.go", "state.go", "view.go", "modals.go", "demo.go"}
	fset := token.NewFileSet()
	for _, fn := range files {
		raw, err := os.ReadFile(fn)
		if err != nil {
			t.Fatalf("read %s: %v", fn, err)
		}
		parsed, err := parser.ParseFile(fset, fn, raw, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", fn, err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s: hardcoded CJK string literal %q", fset.Position(lit.Pos()), val)
					break
				}
			}
			return true
		})
	}
}
