package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/windrv"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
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
	dataDir     string
	overlays    *host.OverlayStack
	events      *uistore.EventBus
	services    *host.ServiceStore
	saveCoord   *host.SaveCoordinator
	toasts      []host.ToastSpec
	confirms    []host.ConfirmSpec
	navigations []host.ModuleID
	navPayloads []any
	changes     []appcfg.ChangeRecord
	copied      []string
}

var _ host.HostContext = (*stubHost)(nil)

func newStubHost(t *testing.T, demo bool) *stubHost {
	t.Helper()
	return &stubHost{
		demo:      demo,
		active:    host.ModuleDrivers,
		locale:    "zh-Hans",
		cfg:       appcfg.DefaultConfig(),
		dataDir:   t.TempDir(),
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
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
func (h *stubHost) OpenFileLock(_ host.FileLockSpec)              {}
func (h *stubHost) Toast(spec host.ToastSpec)                     { h.toasts = append(h.toasts, spec) }
func (h *stubHost) Notify(_ host.NotificationSpec)                {}
func (h *stubHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubHost) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *stubHost) Config() appcfg.Config { return h.cfg }
func (h *stubHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubHost) SaveConfigAsync()                     {}
func (h *stubHost) Layout() appcfg.DataLayout            { return appcfg.DataLayout{Root: h.dataDir} }
func (h *stubHost) DataDir() string                      { return h.dataDir }
func (h *stubHost) SnapDir() string                      { return h.dataDir }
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

func TestDriverManagerModuleContractAndHeadlessRender(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newStubHost(t, true)
	mod := New()

	if mod.ID() != host.ModuleDrivers {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleDrivers)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleDrivers || meta.Group != host.GroupTools || meta.Icon == nil || meta.LabelKey == "" {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())
	mod.OnEnter()
	if mod.BeforeQuit(false) != nil {
		t.Fatalf("expected nil QuitBlocker when idle")
	}
	if cmds := mod.Commands(); len(cmds) < 3 {
		t.Fatalf("expected >= 3 commands, got %d", len(cmds))
	}

	// Render all 5 tabs + overlays in Light, Dark, and Arabic RTL without panic
	for _, tc := range []struct {
		locale string
		dark   bool
		dir    ui.Direction
	}{
		{"zh-Hans", false, ui.LeftToRight},
		{"en", true, ui.LeftToRight},
		{"ar", false, ui.RightToLeft},
	} {
		h.locale = tc.locale
		i18n.SetActive(tc.locale)
		pal := uikit.PaletteFor(tc.dark)
		tt := ui.NewTester(func() {

			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
				h.Overlays().RenderAll(pal)
			})
		}, 1280, 800)
		tt.SetLocale(tc.locale)
		tt.SetDirection(tc.dir)

		for tab := driverTabDevices; tab <= driverTabDiagnosis; tab++ {
			mod.ws.Tab = tab
			uikit.BumpUI()
			tt.Frame()
		}

		// Open Detail Drawer (device + package) and Delete Modal and render
		if len(mod.ws.Snapshot.Devices) > 0 {
			mod.OpenDeviceDetail(mod.ws.Snapshot.Devices[0])
			uikit.BumpUI()
			tt.Frame()
		}
		if len(mod.ws.Snapshot.Packages) > 0 {
			mod.OpenPackageDetail(mod.ws.Snapshot.Packages[0])
			uikit.BumpUI()
			tt.Frame()
		}
		mod.ws.DetailOpen = false

		mod.SelectAllSafeOldPackages()
		picked, _ := mod.selectedPackages()
		if len(picked) == 0 {
			t.Fatalf("expected safe old demo packages selected")
		}
		mod.OpenDeleteModal(picked)
		uikit.BumpUI()
		tt.Frame()
		mod.ws.DeleteModal.Open = false
	}

	// Verify OnNavigate routes
	mod.OnNavigate("store")
	if mod.ws.Tab != driverTabStore {
		t.Fatalf("OnNavigate(store) tab = %d, want %d", mod.ws.Tab, driverTabStore)
	}
	mod.OnNavigate("updates")
	if mod.ws.Tab != driverTabUpdates {
		t.Fatalf("OnNavigate(updates) tab = %d, want %d", mod.ws.Tab, driverTabUpdates)
	}
	mod.OnNavigate("diagnosis")
	if mod.ws.Tab != driverTabDiagnosis {
		t.Fatalf("OnNavigate(diagnosis) tab = %d, want %d", mod.ws.Tab, driverTabDiagnosis)
	}

	// Verify Demo actions: CheckUpdates, Delete
	mod.CheckUpdatesAsync(true)
	if !mod.ws.UpdatesLoaded {
		t.Fatalf("expected demo official update check to complete")
	}
	mod.SelectAllSafeOldPackages()
	picked, _ := mod.selectedPackages()
	beforeCount := len(mod.ws.Snapshot.Packages)
	mod.OpenDeleteModal(picked)
	mod.ConfirmDeleteModalAsync()
	if len(mod.ws.Snapshot.Packages) >= beforeCount {
		t.Fatalf("expected demo delete to remove old packages: before=%d after=%d", beforeCount, len(mod.ws.Snapshot.Packages))
	}

	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestDriverManagerSafetyGuardsUninstallLockQuitAndSummary(t *testing.T) {
	h := newStubHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 1. 普通打开删除弹窗针对在用驱动默认不得自动勾选卸载设备，未显式勾选时确认必须拦截
	var activePkg windrv.DriverPackage
	for _, p := range mod.ws.Snapshot.Packages {
		if p.InUse {
			activePkg = p
			break
		}
	}
	if activePkg.PublishedName == "" {
		t.Fatalf("expected an InUse demo package")
	}
	mod.OpenDeleteModal([]windrv.DriverPackage{activePkg})
	if !mod.ws.DeleteModal.Open || !mod.ws.DeleteModal.HasInUse {
		t.Fatalf("expected DeleteModal open with HasInUse=true")
	}
	if mod.ws.DeleteModal.UninstallDevices {
		t.Fatalf("ordinary delete must NOT silently set UninstallDevices=true")
	}
	beforeLen := len(mod.ws.Snapshot.Packages)
	mod.ConfirmDeleteModalAsync()
	if len(mod.ws.Snapshot.Packages) != beforeLen || mod.ws.DeleteModal.Error == "" {
		t.Fatalf("deleting InUse package without explicit UninstallDevices opt-in must be blocked")
	}
	mod.ws.DeleteModal.Open = false

	// 2. 勾选旧驱动后点击锁定保护，必须立即移出批量选择集合并禁止进入删除弹窗
	mod.SelectAllSafeOldPackages()
	picked, _ := mod.selectedPackages()
	if len(picked) == 0 {
		t.Fatalf("expected selectable old demo package")
	}
	lockedPkg := picked[0]
	mod.ToggleProtection(lockedPkg)
	if mod.ws.StoreSelection.Has(lockedPkg.PublishedName) {
		t.Fatalf("locking package %s must immediately remove it from StoreSelection", lockedPkg.PublishedName)
	}
	lockedPkg.Protected = true
	mod.OpenDeleteModal([]windrv.DriverPackage{lockedPkg})
	if mod.ws.DeleteModal.Open {
		t.Fatalf("protected package must not open DeleteModal")
	}

	// 3. 执行期间 BeforeQuit 必须阻断退出
	mod.ws.ActionBusy = true
	blk := mod.BeforeQuit(false)
	if blk == nil || !blk.WaitOnly || blk.Discard != nil || blk.RetrySave == nil || blk.RetrySave() == nil {
		t.Fatal("busy driver operation must not be bypassed by retry or discard")
	}
	mod.ws.ActionBusy = false
	if err := blk.RetrySave(); err != nil {
		t.Fatal(err)
	}

	// 4. 全部失败时 summarizeDriverResults 必须返回 okCnt=0 与真实错误原因
	okCnt, failCnt, firstErr := summarizeDriverResults([]windrv.DeleteResult{
		{PublishedName: "oem1.inf", OK: false, Error: "pnputil exit 5: access denied"},
	}, errors.New("fallback"))
	if okCnt != 0 || failCnt != 1 || firstErr != "pnputil exit 5: access denied" {
		t.Fatalf("unexpected summarizeDriverResults: ok=%d fail=%d err=%q", okCnt, failCnt, firstErr)
	}
}

func TestDriverResultSummaryIncludesSkippedPackages(t *testing.T) {
	ok, failed, msg := summarizeDriverResults([]windrv.DeleteResult{{PublishedName: "oem1.inf", OK: true}}, nil, map[string]string{"oem2.inf": "backup changed"})
	if ok != 1 || failed != 1 || msg != "oem2.inf: backup changed" {
		t.Fatalf("summary=%d/%d %q", ok, failed, msg)
	}
}
