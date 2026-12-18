package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	syncbundle "agent_deck/internal/modules/settings/sync_bundle"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// stubHost 实现最小化测试宿主上下文，用于无头验证设置/历史/热力图三积木
type stubHost struct {
	uiMu          sync.Mutex
	closed        bool
	cfg           appcfg.Config
	layout        appcfg.DataLayout
	dataDir       string
	snapDir       string
	cfgPath       string
	hub           *storage.Hub
	demo          bool
	nonDev        bool
	asyncUI       bool
	pendingUI     []func()
	active        host.ModuleID
	query         string
	overlays      *uistore.OverlayStack[uikit.Palette]
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveQueues    *host.SaveCoordinator
	toasts        []host.ToastSpec
	confirms      []host.ConfirmSpec
	navHistory    []host.ModuleID
	copiedText    string
	saveCount     int
	refreshCount  int
	relaunchCount int
	startedAt     time.Time
	envs          []envscan.Environment
}

func newStubHost(t *testing.T, demo bool) *stubHost {
	t.Helper()
	dir := t.TempDir()
	layout := appcfg.DataLayout{
		Root:         dir,
		Mode:         appcfg.DataModePortable,
		ConfigFile:   filepath.Join(dir, "config", "app.json"),
		SnapshotsDir: filepath.Join(dir, "snapshots"),
		BackupsDir:   filepath.Join(dir, "backups"),
		LogsDir:      filepath.Join(dir, "logs"),
	}
	h := &stubHost{
		cfg:        appcfg.DefaultConfig(),
		layout:     layout,
		dataDir:    dir,
		snapDir:    filepath.Join(dir, "snapshots"),
		cfgPath:    layout.ConfigFile,
		demo:       demo,
		active:     host.ModuleSettings,
		overlays:   &uistore.OverlayStack[uikit.Palette]{},
		events:     uistore.NewEventBus(),
		services:   host.NewServiceStore(),
		saveQueues: host.NewSaveCoordinator(),
		startedAt:  time.Now().Add(-5 * time.Minute),
	}
	t.Cleanup(func() {
		h.uiMu.Lock()
		h.closed = true
		h.uiMu.Unlock()
	})
	return h
}

func (s *stubHost) ActiveModule() host.ModuleID { return s.active }
func (s *stubHost) Navigate(id host.ModuleID, payload any) {
	s.active = id
	s.navHistory = append(s.navHistory, id)
}
func (s *stubHost) SetSidebarMode(mode string)          {}
func (s *stubHost) Confirm(spec host.ConfirmSpec)       { s.confirms = append(s.confirms, spec) }
func (s *stubHost) OpenFileLock(spec host.FileLockSpec) {}
func (s *stubHost) Toast(spec host.ToastSpec)           { s.toasts = append(s.toasts, spec) }
func (s *stubHost) Notify(spec host.NotificationSpec)   {}
func (s *stubHost) TrackFeature(cat, act, tgt string, props map[string]any) {
}
func (s *stubHost) UpdateUI(fn func()) {
	s.uiMu.Lock()
	if s.closed || fn == nil {
		s.uiMu.Unlock()
		return
	}
	if s.asyncUI {
		s.pendingUI = append(s.pendingUI, fn)
		s.uiMu.Unlock()
		return
	}
	defer s.uiMu.Unlock()
	fn()
}
func (s *stubHost) flushUI() {
	for {
		s.uiMu.Lock()
		if len(s.pendingUI) == 0 || s.closed {
			s.uiMu.Unlock()
			return
		}
		batch := append([]func(){}, s.pendingUI...)
		s.pendingUI = nil
		s.uiMu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}
func (s *stubHost) Config() appcfg.Config                          { return s.cfg }
func (s *stubHost) UpdateConfig(fn func(*appcfg.Config))           { fn(&s.cfg) }
func (s *stubHost) SaveConfigAsync()                               { s.saveCount++ }
func (s *stubHost) Layout() appcfg.DataLayout                      { return s.layout }
func (s *stubHost) DataDir() string                                { return s.dataDir }
func (s *stubHost) SnapDir() string                                { return s.snapDir }
func (s *stubHost) ConfigPath() string                             { return s.cfgPath }
func (s *stubHost) Hub() *storage.Hub                              { return s.hub }
func (s *stubHost) Writable() bool                                 { return true }
func (s *stubHost) IsDemo() bool                                   { return s.demo }
func (s *stubHost) IsDev() bool                                    { return !s.nonDev }
func (s *stubHost) DisableDesktop() bool                           { return true }
func (s *stubHost) IsRTL() bool                                    { return false }
func (s *stubHost) IsCJK() bool                                    { return true }
func (s *stubHost) EffectiveLocale() string                        { return "zh-CN" }
func (s *stubHost) StartedAt() time.Time                           { return s.startedAt }
func (s *stubHost) Query() string                                  { return s.query }
func (s *stubHost) SetQuery(q string)                              { s.query = q }
func (s *stubHost) Window() *mygo.Window                           { return nil }
func (s *stubHost) Overlays() *uistore.OverlayStack[uikit.Palette] { return s.overlays }
func (s *stubHost) Events() *uistore.EventBus                      { return s.events }
func (s *stubHost) Services() *host.ServiceStore                   { return s.services }
func (s *stubHost) SaveQueues() *host.SaveCoordinator              { return s.saveQueues }
func (s *stubHost) Terminal() host.TerminalPort                    { return nil }
func (s *stubHost) Editor() host.EditorPort                        { return nil }
func (s *stubHost) CopyToClipboard(text string)                    { s.copiedText = text }
func (s *stubHost) Environments() []envscan.Environment            { return s.envs }
func (s *stubHost) RefreshAll()                                    { s.refreshCount++ }
func (s *stubHost) RecordChange(rec appcfg.ChangeRecord)           {}
func (s *stubHost) RefreshChangeLogs()                             {}
func (s *stubHost) ShowAndFocus()                                  {}
func (s *stubHost) RequestQuitForRelaunch()                        { s.relaunchCount++ }

func TestFeaturesSharedControllerAndRoutes(t *testing.T) {
	h := newStubHost(t, true)
	sf := NewSettingsFeature()
	hf := NewHistoryFeature()
	hm := NewHeatmapFeature()

	if err := sf.Init(h); err != nil {
		t.Fatalf("SettingsFeature.Init failed: %v", err)
	}
	if err := hf.Init(h); err != nil {
		t.Fatalf("HistoryFeature.Init failed: %v", err)
	}
	if err := hm.Init(h); err != nil {
		t.Fatalf("HeatmapFeature.Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	if sf.ID() != host.ModuleSettings || hf.ID() != host.ModuleHistory || hm.ID() != host.ModuleHeatmap {
		t.Fatalf("unexpected module IDs: %q %q %q", sf.ID(), hf.ID(), hm.ID())
	}
	if sf.Controller() == nil || sf.Controller() != hf.Controller() || sf.Controller() != hm.Controller() {
		t.Fatal("expected all three features to share a single Controller via HostContext ServiceStore")
	}

	// RouteReceiver 跳转校验
	sf.OnNavigate("about")
	if sf.Controller().settingsSection != "about" || !sf.Controller().about.SnapshotLoaded {
		t.Fatalf("expected about section loaded, got section=%q loaded=%v", sf.Controller().settingsSection, sf.Controller().about.SnapshotLoaded)
	}
	sf.OnNavigate("sync")
	if sf.Controller().settingsSection != "storage" {
		t.Fatalf("expected sync route to jump to storage section, got %q", sf.Controller().settingsSection)
	}
	sf.OnNavigate(RoutePayload{Section: "appearance", Overlay: "ui_font"})
	if sf.Controller().settingsSection != "appearance" || !sf.Controller().settingsUIFontModalOpen {
		t.Fatalf("expected appearance + ui font modal open")
	}
	hm.OnNavigate("onboarding")
	if !sf.Controller().roleOnboardingOpen {
		t.Fatal("expected heatmap onboarding route to open role onboarding modal")
	}

	if len(sf.Commands()) == 0 || len(hf.Commands()) == 0 || len(hm.Commands()) == 0 {
		t.Fatal("expected non-empty commands on all three features")
	}
}

func TestOverlaysRegistrationAndEscapeDismissal(t *testing.T) {
	h := newStubHost(t, true)
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	if h.Overlays().Len() != 7 {
		t.Fatalf("expected 7 overlays registered, got %d", h.Overlays().Len())
	}

	ctrl.OpenDrawer()
	ctrl.OpenUIFontPickerModal()
	ctrl.OpenMonoFontPickerModal()
	ctrl.OpenSyncBundleModal()
	ctrl.OpenRoleOnboarding()
	ctrl.OpenUpdateModal()
	ctrl.historyDeleteModal.Open = true

	if h.Overlays().TopOpenID() != overlayHistoryDeleteModal {
		t.Fatalf("expected top overlay %q, got %q", overlayHistoryDeleteModal, h.Overlays().TopOpenID())
	}
	// 最高优先级 HistoryDeleteModal(55) 先关闭
	if !h.Overlays().HandleEscape() || ctrl.historyDeleteModal.Open {
		t.Fatal("expected Escape to close HistoryDeleteModal first")
	}
	if h.Overlays().TopOpenID() != overlayAppUpdateModal {
		t.Fatalf("expected next top overlay %q, got %q", overlayAppUpdateModal, h.Overlays().TopOpenID())
	}
	// 次高优先级 AppUpdateModal(54) 关闭
	if !h.Overlays().HandleEscape() || ctrl.appUpdate.modalOpen {
		t.Fatal("expected Escape to close AppUpdateModal second")
	}
	if h.Overlays().TopOpenID() != overlayRoleOnboarding {
		t.Fatalf("expected next top overlay %q, got %q", overlayRoleOnboarding, h.Overlays().TopOpenID())
	}
	// 依次关闭 RoleOnboarding(52), SyncBundle(50), MonoFont(49), UIFont(48), Drawer(22)
	for i := 0; i < 5; i++ {
		if !h.Overlays().HandleEscape() {
			t.Fatalf("expected Escape #%d to close an overlay", i+3)
		}
	}
	if h.Overlays().TopOpenID() != "" {
		t.Fatalf("expected all overlays closed after 7 Escapes, still open: %q", h.Overlays().TopOpenID())
	}
}

func TestAsyncBackupAndHistorySnapshotState(t *testing.T) {
	h := newStubHost(t, false)
	sf, hf, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if err := hf.Init(h); err != nil {
		t.Fatalf("History Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	// 创建临时快照文件与目标文件，验证异步 HistorySnapCache
	snapFile := filepath.Join(h.SnapDir(), "claude_settings.snap")
	targetFile := filepath.Join(h.DataDir(), "target.json")
	if err := os.MkdirAll(filepath.Dir(snapFile), 0o700); err != nil {
		t.Fatalf("mkdir snapDir: %v", err)
	}
	if err := os.WriteFile(snapFile, []byte(`{"model":"claude-sonnet-4"}`), 0o600); err != nil {
		t.Fatalf("write snap: %v", err)
	}
	if err := os.WriteFile(targetFile, []byte(`{"model":"claude-opus-4"}`), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}

	rec := appcfg.ChangeRecord{
		ID:           "chg-test-1",
		Timestamp:    time.Now().UTC(),
		Category:     "agent_config",
		Action:       "Save Config",
		AgentID:      "claude_code",
		AgentName:    "Claude Code",
		TargetPath:   targetFile,
		SnapshotPath: snapFile,
		CanRollback:  true,
	}
	ctrl.prependChangeRecord(rec)
	uistore.Publish(h.Events(), host.ChangeLogAppendedEvent{Category: rec.Category, RecordID: rec.ID})
	if len(ctrl.changeLogs) == 0 || ctrl.changeLogs[0].ID != "chg-test-1" {
		t.Fatalf("expected changelog record prepended, got %d", len(ctrl.changeLogs))
	}

	var snapSt HistorySnapStatus
	snapReady := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.UpdateUI(func() {
			if st, ok := ctrl.ensureHistorySnapChecked(rec); ok && st.Ready {
				snapSt = st
				snapReady = true
			}
		})
		if snapReady {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !snapReady {
		t.Fatal("timed out waiting for async history snapshot verification")
	}
	if !snapSt.Exists || !snapSt.FileExists {
		t.Fatalf("expected snapshot and target to exist, got %+v", snapSt)
	}

	// 验证 demo 备份创建、校验、迁移包和角色切换
	hDemo := newStubHost(t, true)
	sfDemo := NewSettingsFeature()
	if err := sfDemo.Init(hDemo); err != nil {
		t.Fatalf("demo Init failed: %v", err)
	}
	defer func() { _ = sfDemo.Shutdown(context.Background()) }()
	sfDemo.LoadDemoData()
	dc := sfDemo.Controller()

	beforeBk := len(dc.backups)
	dc.createManualBackupAsync()
	if len(dc.backups) != beforeBk+1 {
		t.Fatalf("expected demo backup count to increment from %d to %d, got %d", beforeBk, beforeBk+1, len(dc.backups))
	}
	dc.verifyBackupAsync(dc.backups[0].DirPath)
	if !dc.backupVerify[dc.backups[0].DirPath].OK {
		t.Fatal("expected demo backup verify OK")
	}

	// 同步包演示导出、解析与合入
	dc.syncBundle.ExportPassphrase = "secret-pass-123"
	dc.exportSyncBundleAsync()
	if dc.syncBundle.ExportLastPath == "" {
		t.Fatal("expected demo sync bundle export path")
	}
	dc.syncBundle.ImportPassphrase = "secret-pass-123"
	dc.inspectSyncBundleAsync()
	if dc.syncBundle.ImportSummary == nil || !dc.syncBundleModalOpen {
		t.Fatal("expected sync bundle inspect to populate summary and open modal")
	}
	dc.applySyncBundleAsync()
	if dc.syncBundle.ImportLastReport == nil || dc.syncBundleModalOpen {
		t.Fatal("expected sync bundle apply to record report and close modal")
	}

	// 角色切换
	dc.applyUserRole("devops_ssh", true)
	if hDemo.Config().UserRole != "devops_ssh" || !hDemo.Config().OnboardingDone {
		t.Fatalf("expected role persisted, got %q onboarded=%v", hDemo.Config().UserRole, hDemo.Config().OnboardingDone)
	}
}

func TestHeadlessRenderLightAndDark(t *testing.T) {
	h := newStubHost(t, true)
	sf, hf, hm := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init failed: %v", err)
	}
	if err := hf.Init(h); err != nil {
		t.Fatalf("History Init failed: %v", err)
	}
	if err := hm.Init(h); err != nil {
		t.Fatalf("Heatmap Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	sf.LoadDemoData()
	ctrl := sf.Controller()

	palettes := []struct {
		name string
		p    uikit.Palette
	}{
		{"light", uikit.SoftLightPalette()},
		{"dark", uikit.ObsidianDarkPalette()},
	}

	sections := []string{"general", "appearance", "terminal", "gateway", "storage", "heatmap", "about"}
	for _, pal := range palettes {
		p := pal.p
		for _, sec := range sections {
			ctrl.settingsSection = sec
			if sec == "appearance" {
				ctrl.settingsUIFontPickerOpen = true
				ctrl.settingsMonoFontPickerOpen = true
			}
			tt := ui.NewTester(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					sf.Render(p)
				})
			}, 1280, 800)
			tt.Frame()
		}

		// History feature headless render
		ttHist := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				hf.Render(p)
			})
		}, 1280, 800)
		ttHist.Frame()

		// Heatmap feature headless render
		ttHM := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				hm.Render(p)
			})
		}, 1280, 800)
		ttHM.Frame()

		// All 5 Overlays headless render
		ctrl.OpenDrawer()
		ctrl.OpenUIFontPickerModal()
		ctrl.OpenMonoFontPickerModal()
		ctrl.OpenRoleOnboarding()
		ctrl.seedDemoSyncBundlePreview()
		ctrl.OpenSyncBundleModal()

		ttOv := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				h.Overlays().RenderAll(p)
			})
		}, 1280, 800)
		ttOv.Frame()
	}
}

func TestSharedTelemetryCollectorReuseAndShutdown(t *testing.T) {
	// 1. When HostContext registers a shared *telemetry.Collector, settings Controller reuses exact pointer and does NOT close it on Shutdown.
	h := newStubHost(t, false)
	shared := telemetry.NewCollector("", "test-v1", "ai_coder", true)
	defer shared.Close()
	host.ProvideService[*telemetry.Collector](h, shared)

	sf, _, hm := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("SettingsFeature.Init failed: %v", err)
	}
	if err := hm.Init(h); err != nil {
		t.Fatalf("HeatmapFeature.Init failed: %v", err)
	}

	ctrl := sf.Controller()
	if ctrl.Telemetry() != shared {
		t.Fatalf("expected Controller to reuse exact shared *telemetry.Collector pointer, got %p vs %p", ctrl.Telemetry(), shared)
	}
	if ctrl.ownsTelemetry {
		t.Fatal("expected ownsTelemetry=false when reusing host shared collector")
	}

	// Events tracked by the host on shared collector must be immediately visible via Controller.Telemetry().
	shared.Track(telemetry.CategoryClick, "host.topbar.refresh", "shell", nil)
	shared.Flush()
	snap := ctrl.Telemetry().Snapshot()
	if snap.TotalEvents == 0 {
		t.Fatalf("expected shared collector events visible via Controller.Telemetry(), got snapshot=%+v", snap)
	}

	// Shutting down SettingsFeature must NOT close the host-owned shared collector.
	if err := sf.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	shared.Track(telemetry.CategoryNav, "after.settings.shutdown", "shell", nil)
	shared.Flush()
	afterSnap := shared.Snapshot()
	if afterSnap.TotalEvents <= snap.TotalEvents {
		t.Fatalf("expected shared collector to remain open after settings Shutdown: before=%d after=%d", snap.TotalEvents, afterSnap.TotalEvents)
	}

	// 2. Fallback: without shared collector registered on HostContext, Controller creates and owns its own collector.
	hIso := newStubHost(t, false)
	sfIso := NewSettingsFeature()
	if err := sfIso.Init(hIso); err != nil {
		t.Fatalf("isolated Init failed: %v", err)
	}
	if sfIso.Controller().Telemetry() == nil || !sfIso.Controller().ownsTelemetry {
		t.Fatalf("expected isolated Controller to create and own standalone collector: ptr=%v owns=%v",
			sfIso.Controller().Telemetry(), sfIso.Controller().ownsTelemetry)
	}
	if err := sfIso.Shutdown(context.Background()); err != nil {
		t.Fatalf("isolated Shutdown failed: %v", err)
	}
}

type stubRestorePort struct {
	mu        sync.Mutex
	calls     int
	lastDir   string
	lastID    string
	returnErr error
}

func (p *stubRestorePort) RestoreBackup(dir, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.lastDir = dir
	p.lastID = id
	return p.returnErr
}

func TestRestoreBackupDelegatesToHostStorageRestorePort(t *testing.T) {
	// 1. 未注册 StorageRestorePort 时必须明确报错，绝不直接调用 storage.RestoreBackupToLayout
	hNoPort := newStubHost(t, false)
	sfNoPort := NewSettingsFeature()
	if err := sfNoPort.Init(hNoPort); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sfNoPort.Shutdown(context.Background()) }()
	ctrlNoPort := sfNoPort.Controller()
	ctrlNoPort.restoreBackupAsync(storage.BackupInfo{ID: "bk-1", DirPath: filepath.Join(hNoPort.DataDir(), "backups", "bk-1")})
	if ctrlNoPort.backupRestoring {
		t.Fatal("expected restoreBackupAsync to abort synchronously when StorageRestorePort is unregistered")
	}
	if len(hNoPort.toasts) == 0 || hNoPort.toasts[len(hNoPort.toasts)-1].Kind != "error" {
		t.Fatalf("expected error toast when StorageRestorePort missing, got %+v", hNoPort.toasts)
	}

	// 2. 已注册 StorageRestorePort 时委托给宿主协调还原
	h := newStubHost(t, false)
	port := &stubRestorePort{}
	host.ProvideService[host.StorageRestorePort](h, port)
	sf := NewSettingsFeature()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	bkDir := filepath.Join(h.DataDir(), "backups", "bk-2")
	ctrl.restoreBackupAsync(storage.BackupInfo{ID: "bk-2", DirPath: bkDir})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var busy bool
		h.UpdateUI(func() { busy = ctrl.backupRestoring })
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	port.mu.Lock()
	calls, lastDir, lastID := port.calls, port.lastDir, port.lastID
	port.mu.Unlock()
	if calls != 1 || lastDir != bkDir || lastID != "bk-2" {
		t.Fatalf("expected StorageRestorePort called once with (%q, %q), got calls=%d (%q, %q)", bkDir, "bk-2", calls, lastDir, lastID)
	}

	// 3. 还原错误透传为 error toast
	port.returnErr = errors.New("backup checksum mismatch")
	ctrl.restoreBackupAsync(storage.BackupInfo{ID: "bk-bad", DirPath: bkDir})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var busy bool
		h.UpdateUI(func() { busy = ctrl.backupRestoring })
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var lastToast host.ToastSpec
	var toastCount int
	h.UpdateUI(func() {
		toastCount = len(h.toasts)
		if toastCount > 0 {
			lastToast = h.toasts[toastCount-1]
		}
	})
	if toastCount == 0 || lastToast.Kind != "error" {
		t.Fatalf("expected error toast on restore failure, got count=%d last=%+v", toastCount, lastToast)
	}
}

func TestSyncBundleInspectReloadsWhenPathChanges(t *testing.T) {
	h := newStubHost(t, false)
	sf := NewSettingsFeature()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	tmp := t.TempDir()
	cfgA := appcfg.DefaultConfig()
	cfgA.ThemePreset = "nord"
	blobA, err := syncbundle.SealBundle(syncbundle.BundlePayload{
		SchemaVersion: syncbundle.CurrentSchemaVersion,
		AppVersion:    "v10",
		MachineHint:   "HOST-A",
		Config:        &cfgA,
	}, "pass-alpha-123")
	if err != nil {
		t.Fatalf("SealBundle A: %v", err)
	}
	pathA := filepath.Join(tmp, "bundle_a"+syncbundle.BundleFileExtension)
	if err := os.WriteFile(pathA, blobA, 0o600); err != nil {
		t.Fatalf("write bundle A: %v", err)
	}

	cfgBSamePass := appcfg.DefaultConfig()
	cfgBSamePass.ThemePreset = "tokyo_night"
	blobBSamePass, err := syncbundle.SealBundle(syncbundle.BundlePayload{
		SchemaVersion: syncbundle.CurrentSchemaVersion,
		AppVersion:    "v11",
		MachineHint:   "HOST-B-SAME-PASS",
		Config:        &cfgBSamePass,
	}, "pass-alpha-123")
	if err != nil {
		t.Fatalf("SealBundle B same pass: %v", err)
	}
	pathBSamePass := filepath.Join(tmp, "bundle_b_same"+syncbundle.BundleFileExtension)
	if err := os.WriteFile(pathBSamePass, blobBSamePass, 0o600); err != nil {
		t.Fatalf("write bundle B same pass: %v", err)
	}

	cfgBDiffPass := appcfg.DefaultConfig()
	cfgBDiffPass.ThemePreset = "dracula"
	blobBDiffPass, err := syncbundle.SealBundle(syncbundle.BundlePayload{
		SchemaVersion: syncbundle.CurrentSchemaVersion,
		AppVersion:    "v12",
		MachineHint:   "HOST-B-DIFF-PASS",
		Config:        &cfgBDiffPass,
	}, "pass-beta-456")
	if err != nil {
		t.Fatalf("SealBundle B diff pass: %v", err)
	}
	pathBDiffPass := filepath.Join(tmp, "bundle_b_diff"+syncbundle.BundleFileExtension)
	if err := os.WriteFile(pathBDiffPass, blobBDiffPass, 0o600); err != nil {
		t.Fatalf("write bundle B diff pass: %v", err)
	}

	waitInspect := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var busy bool
			h.UpdateUI(func() { busy = ctrl.syncBundle.ImportBusy })
			if !busy {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for inspectSyncBundleAsync")
	}

	// 1. 预览包 A
	ctrl.syncBundle.ImportFilePath = pathA
	ctrl.syncBundle.ImportPassphrase = "pass-alpha-123"
	ctrl.inspectSyncBundleAsync()
	waitInspect()
	if ctrl.syncBundle.ImportSummary == nil || ctrl.syncBundle.ImportSummary.MachineHint != "HOST-A" {
		t.Fatalf("expected bundle A summary, got %+v (err=%q)", ctrl.syncBundle.ImportSummary, ctrl.syncBundle.ImportErr)
	}
	if ctrl.syncBundle.ImportBlobOrigin != "file" || ctrl.syncBundle.ImportBlobPath != pathA {
		t.Fatalf("unexpected blob origin/path for A: origin=%q path=%q", ctrl.syncBundle.ImportBlobOrigin, ctrl.syncBundle.ImportBlobPath)
	}

	// 2. 更换路径为同口令的包 B：必须从磁盘重新读取 B，绝不复用缓存的 A
	ctrl.syncBundle.ImportFilePath = pathBSamePass
	ctrl.inspectSyncBundleAsync()
	waitInspect()
	if ctrl.syncBundle.ImportSummary == nil || ctrl.syncBundle.ImportSummary.MachineHint != "HOST-B-SAME-PASS" {
		t.Fatalf("expected bundle B (same pass) after path change, got %+v (err=%q)", ctrl.syncBundle.ImportSummary, ctrl.syncBundle.ImportErr)
	}
	if ctrl.syncBundle.ImportPayload == nil || ctrl.syncBundle.ImportPayload.Config == nil || ctrl.syncBundle.ImportPayload.Config.ThemePreset != "tokyo_night" {
		t.Fatalf("expected bundle B config tokyo_night, got %+v", ctrl.syncBundle.ImportPayload)
	}
	if ctrl.syncBundle.ImportBlobPath != pathBSamePass {
		t.Fatalf("expected ImportBlobPath=%q, got %q", pathBSamePass, ctrl.syncBundle.ImportBlobPath)
	}

	// 3. 更换路径为不同口令的包 B（仍用旧口令）：必须失败并清空陈旧预览，绝不残留旧包
	ctrl.syncBundle.ImportFilePath = pathBDiffPass
	ctrl.inspectSyncBundleAsync()
	waitInspect()
	if ctrl.syncBundle.ImportErr == "" || ctrl.syncBundle.ImportPayload != nil || ctrl.syncBundle.ImportSummary != nil || len(ctrl.syncBundle.ImportRawBlob) != 0 {
		t.Fatalf("expected stale preview cleared on wrong passphrase for new file: err=%q payload=%v summary=%v blobLen=%d",
			ctrl.syncBundle.ImportErr, ctrl.syncBundle.ImportPayload, ctrl.syncBundle.ImportSummary, len(ctrl.syncBundle.ImportRawBlob))
	}

	// 4. 输入正确口令后成功读取包 B
	ctrl.syncBundle.ImportPassphrase = "pass-beta-456"
	ctrl.inspectSyncBundleAsync()
	waitInspect()
	if ctrl.syncBundle.ImportErr != "" || ctrl.syncBundle.ImportSummary == nil || ctrl.syncBundle.ImportSummary.MachineHint != "HOST-B-DIFF-PASS" {
		t.Fatalf("expected bundle B (diff pass) decoded cleanly, got summary=%+v err=%q", ctrl.syncBundle.ImportSummary, ctrl.syncBundle.ImportErr)
	}
	if ctrl.syncBundle.ImportPayload == nil || ctrl.syncBundle.ImportPayload.Config == nil || ctrl.syncBundle.ImportPayload.Config.ThemePreset != "dracula" {
		t.Fatalf("expected bundle B config dracula, got %+v", ctrl.syncBundle.ImportPayload)
	}

	// 5. WebDAV 内存包回退场景：当 ImportFilePath 为空且 ImportRawBlob 来自 WebDAV 时仍可正常解密预览
	ctrl.syncBundle.ImportFilePath = ""
	ctrl.syncBundle.ImportRawBlob = blobA
	ctrl.syncBundle.ImportBlobOrigin = "webdav"
	ctrl.syncBundle.ImportBlobPath = ""
	ctrl.syncBundle.ImportPassphrase = "pass-alpha-123"
	ctrl.inspectSyncBundleAsync()
	waitInspect()
	if ctrl.syncBundle.ImportErr != "" || ctrl.syncBundle.ImportSummary == nil || ctrl.syncBundle.ImportSummary.MachineHint != "HOST-A" || ctrl.syncBundle.ImportBlobOrigin != "webdav" {
		t.Fatalf("expected WebDAV memory blob inspect to succeed, got summary=%+v origin=%q err=%q", ctrl.syncBundle.ImportSummary, ctrl.syncBundle.ImportBlobOrigin, ctrl.syncBundle.ImportErr)
	}
}

func TestSyncBundleInspectDiscardsStaleResultWhenPathChangesInFlight(t *testing.T) {
	tmp := t.TempDir()
	const pass = "pass-race-123"

	cfgA := appcfg.DefaultConfig()
	cfgA.ThemePreset = "nord"
	blobA, err := syncbundle.SealBundle(syncbundle.BundlePayload{
		SchemaVersion: syncbundle.CurrentSchemaVersion,
		AppVersion:    "v20",
		MachineHint:   "HOST-A",
		Config:        &cfgA,
	}, pass)
	if err != nil {
		t.Fatalf("SealBundle A: %v", err)
	}
	pathA := filepath.Join(tmp, "bundle_a"+syncbundle.BundleFileExtension)
	if err := os.WriteFile(pathA, blobA, 0o600); err != nil {
		t.Fatalf("write bundle A: %v", err)
	}

	cfgB := appcfg.DefaultConfig()
	cfgB.ThemePreset = "tokyo_night"
	blobB, err := syncbundle.SealBundle(syncbundle.BundlePayload{
		SchemaVersion: syncbundle.CurrentSchemaVersion,
		AppVersion:    "v21",
		MachineHint:   "HOST-B",
		Config:        &cfgB,
	}, pass)
	if err != nil {
		t.Fatalf("SealBundle B: %v", err)
	}
	pathB := filepath.Join(tmp, "bundle_b"+syncbundle.BundleFileExtension)
	if err := os.WriteFile(pathB, blobB, 0o600); err != nil {
		t.Fatalf("write bundle B: %v", err)
	}

	// 场景 1：预览 A 阻塞解密期间更换路径为 B，不重新点击预览直接放行 A -> A 迟到结果不得回写或弹窗
	t.Run("change_path_without_repreview_discards_late_A", func(t *testing.T) {
		h := newStubHost(t, false)
		sf := NewSettingsFeature()
		if err := sf.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		defer func() { _ = sf.Shutdown(context.Background()) }()
		ctrl := sf.Controller()

		aStarted := make(chan struct{})
		releaseA := make(chan struct{})
		aReturned := make(chan struct{})
		ctrl.syncBundle.importOpenFn = func(blob []byte, p string) (syncbundle.BundlePayload, error) {
			if bytes.Equal(blob, blobA) {
				close(aStarted)
				<-releaseA
				defer close(aReturned)
			}
			return syncbundle.OpenBundle(blob, p)
		}

		h.UpdateUI(func() {
			ctrl.syncBundle.ImportFilePath = pathA
			ctrl.syncBundle.ImportPassphrase = pass
			ctrl.inspectSyncBundleAsync()
		})

		select {
		case <-aStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for inspect A to enter decryption")
		}

		var toastsBefore int
		h.UpdateUI(func() {
			ctrl.syncBundle.ImportFilePath = pathB
			ctrl.onImportFilePathChanged()
			toastsBefore = len(h.toasts)
			if ctrl.syncBundle.ImportBusy {
				t.Fatalf("expected ImportBusy reset to false on path change so user can immediately preview B")
			}
		})

		close(releaseA)
		select {
		case <-aReturned:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for stale inspect A to finish")
		}
		time.Sleep(40 * time.Millisecond)

		h.UpdateUI(func() {
			if ctrl.syncBundle.ImportPayload != nil || ctrl.syncBundle.ImportSummary != nil || len(ctrl.syncBundle.ImportRawBlob) != 0 {
				t.Fatalf("stale inspect A leaked into preview state: payload=%v summary=%+v blobLen=%d",
					ctrl.syncBundle.ImportPayload, ctrl.syncBundle.ImportSummary, len(ctrl.syncBundle.ImportRawBlob))
			}
			if ctrl.syncBundleModalOpen {
				t.Fatal("stale inspect A must not open sync bundle modal")
			}
			if ctrl.syncBundle.ImportErr != "" || len(h.toasts) != toastsBefore {
				t.Fatalf("stale inspect A must not set error or emit toast: err=%q toasts=%d (want %d)",
					ctrl.syncBundle.ImportErr, len(h.toasts), toastsBefore)
			}
		})
	})

	// 场景 2：预览 A 阻塞期间更换路径为 B 并立即预览 B，待 B 完成后再放行迟到的 A -> 状态必须严格保持为 B
	t.Run("change_path_and_preview_B_keeps_B_when_late_A_returns", func(t *testing.T) {
		h := newStubHost(t, false)
		sf := NewSettingsFeature()
		if err := sf.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		defer func() { _ = sf.Shutdown(context.Background()) }()
		ctrl := sf.Controller()

		aStarted := make(chan struct{})
		releaseA := make(chan struct{})
		aReturned := make(chan struct{})
		ctrl.syncBundle.importOpenFn = func(blob []byte, p string) (syncbundle.BundlePayload, error) {
			if bytes.Equal(blob, blobA) {
				close(aStarted)
				<-releaseA
				defer close(aReturned)
			}
			return syncbundle.OpenBundle(blob, p)
		}

		h.UpdateUI(func() {
			ctrl.syncBundle.ImportFilePath = pathA
			ctrl.syncBundle.ImportPassphrase = pass
			ctrl.inspectSyncBundleAsync()
		})

		select {
		case <-aStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for inspect A to enter decryption")
		}

		h.UpdateUI(func() {
			ctrl.syncBundle.ImportFilePath = pathB
			ctrl.onImportFilePathChanged()
			ctrl.inspectSyncBundleAsync()
		})

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var ready bool
			h.UpdateUI(func() {
				ready = !ctrl.syncBundle.ImportBusy && ctrl.syncBundle.ImportSummary != nil
			})
			if ready {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		h.UpdateUI(func() {
			if ctrl.syncBundle.ImportSummary == nil || ctrl.syncBundle.ImportSummary.MachineHint != "HOST-B" {
				t.Fatalf("expected bundle B summary ready before releasing A, got %+v (err=%q)", ctrl.syncBundle.ImportSummary, ctrl.syncBundle.ImportErr)
			}
		})

		// 放行迟到的 A
		close(releaseA)
		select {
		case <-aReturned:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for late inspect A to finish")
		}
		time.Sleep(40 * time.Millisecond)

		h.UpdateUI(func() {
			if ctrl.syncBundle.ImportSummary == nil || ctrl.syncBundle.ImportSummary.MachineHint != "HOST-B" {
				t.Fatalf("late inspect A overwrote bundle B summary: %+v", ctrl.syncBundle.ImportSummary)
			}
			if ctrl.syncBundle.ImportPayload == nil || ctrl.syncBundle.ImportPayload.Config == nil || ctrl.syncBundle.ImportPayload.Config.ThemePreset != "tokyo_night" {
				t.Fatalf("late inspect A overwrote bundle B payload: %+v", ctrl.syncBundle.ImportPayload)
			}
			if ctrl.syncBundle.ImportBlobPath != pathB || !ctrl.syncBundleModalOpen {
				t.Fatalf("expected bundle B blobPath=%q and modal open, got path=%q open=%v",
					pathB, ctrl.syncBundle.ImportBlobPath, ctrl.syncBundleModalOpen)
			}
		})
	})

	// 场景 3：即便解密完成时 ctx 未取消，updateUI 回调中的路径与代次双校验仍必须丢弃过期 A
	t.Run("ui_callback_guard_discards_stale_A_without_cancel", func(t *testing.T) {
		h := newStubHost(t, false)
		sf := NewSettingsFeature()
		if err := sf.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		defer func() { _ = sf.Shutdown(context.Background()) }()
		ctrl := sf.Controller()

		aDone := make(chan struct{})
		ctrl.syncBundle.importOpenFn = func(blob []byte, p string) (syncbundle.BundlePayload, error) {
			payload, err := syncbundle.OpenBundle(blob, p)
			h.UpdateUI(func() {
				ctrl.syncBundle.ImportFilePath = pathB
			})
			close(aDone)
			return payload, err
		}

		var toastsBefore int
		h.UpdateUI(func() {
			ctrl.syncBundle.ImportFilePath = pathA
			ctrl.syncBundle.ImportPassphrase = pass
			toastsBefore = len(h.toasts)
			ctrl.inspectSyncBundleAsync()
		})

		select {
		case <-aDone:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for inspect A openFn")
		}
		time.Sleep(40 * time.Millisecond)

		h.UpdateUI(func() {
			if ctrl.syncBundle.ImportPayload != nil || ctrl.syncBundle.ImportSummary != nil || ctrl.syncBundleModalOpen || len(h.toasts) != toastsBefore {
				t.Fatalf("updateUI path guard failed to discard stale A: payload=%v summary=%+v open=%v toasts=%d/%d",
					ctrl.syncBundle.ImportPayload, ctrl.syncBundle.ImportSummary, ctrl.syncBundleModalOpen, len(h.toasts), toastsBefore)
			}
		})
	})
}

func TestAboutOpenSourceLibrariesClickable(t *testing.T) {
	h := newStubHost(t, true)
	h.cfg.Updater.GitHubRepo = "ssx/agent_deck"
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	sf.LoadDemoData()
	ctrl := sf.Controller()
	ctrl.settingsSection = "about"
	ctrl.refreshAboutSnapshot()

	var opened []string
	ctrl.openURLFn = func(u string) error {
		opened = append(opened, u)
		return nil
	}

	p := uikit.SoftLightPalette()
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 2800)
	tt.Frame()

	// 0. 默认折叠底层技术与依赖卡片，但主仓库地址立即可见；展开后全部开源地址均明文展示
	if !tt.HasText("https://github.com/ssx/agent_deck") {
		t.Fatal("expected project repo URL visible when technical details are collapsed")
	}
	if tt.HasText("https://github.com/tursodatabase/turso") {
		t.Fatal("expected technical stack cards collapsed by default")
	}
	if err := tt.Click(i18n.T("t_about_btn_show_tech_details")); err != nil {
		t.Fatalf("failed to expand about technical details: %v", err)
	}
	tt.Frame()

	// 1. 验证项目自身与所有开源库 GitHub 地址均明文展示在界面上
	for _, mustURL := range []string{
		"https://github.com/ssx/agent_deck",
		"https://github.com/egoist/mygo",
		"https://github.com/golang/go",
		"https://github.com/tursodatabase/turso",
		"https://github.com/duckdb/duckdb",
		"https://github.com/ghostty-org/ghostty",
		"https://github.com/zvec-ai/zvec-go",
		"https://github.com/googlefonts/nunito",
		"https://github.com/duckdb/duckdb-go",
	} {
		if !tt.HasText(mustURL) {
			t.Fatalf("expected visible open-source URL %q in about page", mustURL)
		}
	}

	// 2. 直接点击明文 GitHub 地址 -> 打开对应开源仓库
	clickURLs := []string{
		"https://github.com/ssx/agent_deck",
		"https://github.com/egoist/mygo",
		"https://github.com/ghostty-org/ghostty",
		"https://github.com/googlefonts/nunito",
		"https://github.com/duckdb/duckdb-go",
	}
	for _, u := range clickURLs {
		if err := tt.Click(u); err != nil {
			t.Fatalf("click URL %q failed: %v", u, err)
		}
	}
	if len(opened) != len(clickURLs) {
		t.Fatalf("opened URLs count = %d (%v), want %d (%v)", len(opened), opened, len(clickURLs), clickURLs)
	}
	for i, want := range clickURLs {
		if opened[i] != want {
			t.Errorf("opened[%d] = %q, want %q", i, opened[i], want)
		}
	}

	// 3. 点击紧邻的「复制」按钮 -> 精确复制对应 GitHub 地址到剪贴板，且不误触打开浏览器
	openedBeforeCopy := len(opened)
	copyLabel := "复制"
	if !tt.HasText(copyLabel) {
		copyLabel = "Copy"
	}
	if !tt.HasText(copyLabel) {
		t.Fatalf("expected Copy buttons rendered alongside open-source URLs")
	}
	for _, u := range []string{
		"https://github.com/ssx/agent_deck",
		"https://github.com/egoist/mygo",
		"https://github.com/ghostty-org/ghostty",
		"https://github.com/googlefonts/nunito",
		"https://github.com/duckdb/duckdb-go",
	} {
		h.copiedText = ""
		toastsBefore := len(h.toasts)
		if err := tt.Click(copyLabel + " " + u); err != nil {
			t.Fatalf("click Copy for %q failed: %v", u, err)
		}
		if h.copiedText != u {
			t.Fatalf("copiedText = %q, want %q", h.copiedText, u)
		}
		if len(h.toasts) <= toastsBefore {
			t.Fatalf("expected copy confirmation toast after copying %q", u)
		}
	}
	if len(opened) != openedBeforeCopy {
		t.Fatalf("clicking Copy buttons unexpectedly triggered openURL: before=%d after=%d (%v)", openedBeforeCopy, len(opened), opened)
	}

	// 4. 验证抽屉宽度（520px）下开源地址以单列完整渲染且同样可点击/可复制
	ttDrawer := ui.NewTester(func() {
		ui.Column().Style(style.Width(520), style.Padding(12), style.Gap(10)).Children(func() {
			ctrl.renderSettingsSectionAbout(p, 10, p.Card, true)
		})
	}, 520, 3200)
	ttDrawer.Frame()
	for _, mustURL := range []string{
		"https://github.com/ghostty-org/ghostty",
		"https://github.com/zvec-ai/zvec-go",
		"https://github.com/googlefonts/nunito",
		"https://github.com/googlefonts/rubik",
	} {
		if !ttDrawer.HasText(mustURL) {
			t.Fatalf("drawer mode missing open-source URL %q", mustURL)
		}
	}
}

func TestAboutRefreshReloadsStorageStats(t *testing.T) {
	h := newStubHost(t, false)
	h.hub = &storage.Hub{Layout: h.layout}
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()
	ctrl.settingsSection = "about"

	// 首次刷新（初始空目录 -> 0 字节、0 备份）
	ctrl.refreshAboutSnapshot()
	waitUntil := func(cond func() bool) bool {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ok := false
			h.UpdateUI(func() {
				ok = cond()
			})
			if ok {
				return true
			}
			time.Sleep(15 * time.Millisecond)
		}
		return false
	}
	if !waitUntil(func() bool { return !ctrl.storageStatsLoading }) {
		t.Fatal("timed out waiting for initial storage stats refresh")
	}
	if ctrl.about.Snapshot.Storage.TotalDiskBytes != 0 || ctrl.about.Snapshot.Storage.BackupCount != 0 {
		t.Fatalf("expected initial storage stats 0/0, got bytes=%d backups=%d",
			ctrl.about.Snapshot.Storage.TotalDiskBytes, ctrl.about.Snapshot.Storage.BackupCount)
	}

	// 新增 4096 字节快照文件与 1 份备份清单，模拟磁盘状态变化
	if err := os.MkdirAll(h.layout.SnapshotsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.layout.SnapshotsDir, "snap_4096.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	bkDir := filepath.Join(h.layout.BackupsDir, "bk-test-1")
	if err := os.MkdirAll(bkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bkDir, "backup_manifest.json"), []byte(`{"id":"bk-test-1","reason":"manual"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 再次刷新快照 -> 异步重采 hub.Stats() 并回写 about.Snapshot.Storage
	ctrl.refreshAboutSnapshot()
	if !waitUntil(func() bool {
		return ctrl.about.Snapshot.Storage.TotalDiskBytes >= 4096 && ctrl.about.Snapshot.Storage.BackupCount == 1
	}) {
		t.Fatalf("expected refreshed storage stats >=4096 bytes & 1 backup, got bytes=%d backups=%d",
			ctrl.about.Snapshot.Storage.TotalDiskBytes, ctrl.about.Snapshot.Storage.BackupCount)
	}
}

func TestAboutRuntimeMetricsLocalized(t *testing.T) {
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)

	h := newStubHost(t, true)
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	sf.LoadDemoData()
	ctrl := sf.Controller()
	ctrl.settingsSection = "about"
	ctrl.refreshAboutSnapshot()
	p := uikit.SoftLightPalette()

	// 1. 简体中文界面：展开技术详情后全部运行指标均应译为中文，不泄漏硬编码英文
	i18n.SetActive("zh-Hans")
	ctrl.about.ShowTechDetails = true
	ttZH := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 1400)
	ttZH.Frame()
	for _, want := range []string{"堆内存占用", "活跃协程", "智能体", "本地存储"} {
		if !ttZH.HasText(want) {
			t.Fatalf("zh-Hans about page missing localized metric label %q", want)
		}
	}
	for _, forbidden := range []string{"Heap Alloc", "Goroutines", "Storage"} {
		if ttZH.HasText(forbidden) {
			t.Fatalf("zh-Hans about page leaked hardcoded English metric label %q", forbidden)
		}
	}

	// 2. 日语界面：验证多语言同步生效
	i18n.SetActive("ja")
	ttJA := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 1400)
	ttJA.Frame()
	for _, want := range []string{"ヒープ使用量", "ゴルーチン", "エージェント", "ローカル保存領域"} {
		if !ttJA.HasText(want) {
			t.Fatalf("ja about page missing localized metric label %q", want)
		}
	}
}

func TestASTImportBoundaryAndZeroCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s failed: %v", name, err)
		}

		// 1. 严格导入边界守卫
		for _, imp := range file.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s invalid import %s", name, imp.Path.Value)
			}
			if strings.HasPrefix(p, "agent_deck/") {
				allowed := strings.HasPrefix(p, "agent_deck/internal/kit/") ||
					strings.HasPrefix(p, "agent_deck/internal/core/") ||
					strings.HasPrefix(p, "agent_deck/internal/drivers/") ||
					p == "agent_deck/internal/modules/settings/sync_bundle" ||
					strings.HasPrefix(p, "agent_deck/internal/modules/settings/sync_bundle/")
				if !allowed {
					t.Errorf("FORBIDDEN import %q in %s (must not import workbench, shell, or sibling modules)", p, name)
				}
			}
		}

		// 2. 非测试源码零硬编码中文字符守卫
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					pos := fset.Position(lit.Pos())
					t.Errorf("FORBIDDEN hardcoded CJK rune %q in string literal at %s:%d: %s", string(r), pos.Filename, pos.Line, lit.Value)
					break
				}
			}
			return true
		})
	}
}

func TestResolveEnvironmentForReloadPreservesWSLDistroAndHome(t *testing.T) {
	h := newStubHost(t, false)
	h.envs = []envscan.Environment{
		{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11", HomeDir: `C:\Users\demo`},
		{ID: "wsl:Ubuntu-24.04:demo", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL · Ubuntu 24.04", HomeDir: `\\wsl.localhost\Ubuntu-24.04\home\demo`},
	}
	ctrl := &Controller{host: h}

	// 1. 宿主环境列表命中时，完整保留 Distro 与 HomeDir
	env, ok := ctrl.resolveEnvironmentForReload("wsl:Ubuntu-24.04:demo", "WSL · Ubuntu 24.04", `\\wsl.localhost\Ubuntu-24.04\home\demo\.codex\config.toml`)
	if !ok || env.Kind != envscan.KindWSL || env.Distro != "Ubuntu-24.04" || env.HomeDir != `\\wsl.localhost\Ubuntu-24.04\home\demo` {
		t.Fatalf("expected full WSL env from host, got ok=%v env=%+v", ok, env)
	}

	// 2. 宿主环境列表未命中但目标路径含 WSL UNC 路径时，从 UNC 路径安全还原 Distro 与 HomeDir
	h.envs = nil
	env2, ok2 := ctrl.resolveEnvironmentForReload("wsl:Debian", "Debian", `\\wsl.localhost\Debian\home\alice\.codex\config.toml`)
	if !ok2 || env2.Distro != "Debian" || env2.HomeDir != `\\wsl.localhost\Debian\home\alice` {
		t.Fatalf("expected WSL env parsed from UNC path, got ok=%v env=%+v", ok2, env2)
	}

	// 3. 既无宿主记录又无 UNC HomeDir 的不完整 WSL 记录必须返回 ok=false，阻止误扫 Windows 目录或默认发行版
	_, ok3 := ctrl.resolveEnvironmentForReload("wsl:Unknown", "Unknown", "")
	if ok3 {
		t.Fatalf("incomplete WSL env without HomeDir must return ok=false")
	}
}

func TestSettingsVibrancyQuakeShortcutAndExplorerMenu(t *testing.T) {
	h := newStubHost(t, true)
	sf := NewSettingsFeature()
	if err := sf.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	cfgEvents := 0
	uistore.Subscribe(h.Events(), func(ev host.ConfigChangedEvent) {
		cfgEvents++
	})

	// 1. Window vibrancy updates config & normalizes invalid values to "none".
	for _, mode := range []string{"mica", "acrylic", "tabbed", "none"} {
		ctrl.setWindowVibrancy(mode)
		if got := h.Config().Terminal.WindowVibrancy; got != mode {
			t.Fatalf("WindowVibrancy = %q, want %q", got, mode)
		}
	}
	ctrl.setWindowVibrancy("unsupported")
	if got := h.Config().Terminal.WindowVibrancy; got != "none" {
		t.Fatalf("invalid WindowVibrancy normalized = %q, want none", got)
	}

	// 2. Quake shortcut presets cover off + 3 hotkeys and emit ConfigChangedEvent.
	if len(PresetQuakeShortcuts) != 4 {
		t.Fatalf("PresetQuakeShortcuts len = %d, want 4", len(PresetQuakeShortcuts))
	}
	prevEvents := cfgEvents
	ctrl.setQuakeShortcut("Alt+Backquote")
	if got := h.Config().Terminal.QuakeShortcut; got != "Alt+Backquote" {
		t.Fatalf("QuakeShortcut = %q, want Alt+Backquote", got)
	}
	if cfgEvents <= prevEvents {
		t.Fatal("expected setQuakeShortcut to emit ConfigChangedEvent")
	}

	// 3. Explorer context menu toggles state, updates config, and emits feedback toast.
	prevToasts := len(h.toasts)
	ctrl.refreshExplorerMenuStateAsync()
	if !ctrl.explorerMenuChecked || ctrl.explorerMenuRegistered {
		t.Fatalf("unexpected initial explorer menu state: checked=%v reg=%v", ctrl.explorerMenuChecked, ctrl.explorerMenuRegistered)
	}
	ctrl.toggleExplorerContextMenu()
	if !ctrl.explorerMenuRegistered || !h.Config().Terminal.ExplorerContextMenu {
		t.Fatal("expected explorer menu registered after toggle")
	}
	if len(h.toasts) <= prevToasts {
		t.Fatal("expected toast feedback after explorer menu toggle")
	}
	ctrl.toggleExplorerContextMenu()
	if ctrl.explorerMenuRegistered || h.Config().Terminal.ExplorerContextMenu {
		t.Fatal("expected explorer menu unregistered after second toggle")
	}
}

func TestSettingsTerminalScrollbackConfigAndSearchKeywords(t *testing.T) {
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)
	i18n.SetActive("en")

	h := newStubHost(t, true)
	sf := NewSettingsFeature()
	if err := sf.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	sf.LoadDemoData()
	ctrl := sf.Controller()
	ctrl.settingsSection = "terminal"

	// 1. Default scrollback is 0 (effective 128 MB) and clamping enforces [4, 512].
	if got := h.Config().Terminal.EffectiveScrollbackMB(); got != appcfg.DefaultTerminalScrollbackMB {
		t.Fatalf("default EffectiveScrollbackMB = %d, want %d", got, appcfg.DefaultTerminalScrollbackMB)
	}
	ctrl.setTerminalScrollbackMB(2)
	if got := h.Config().Terminal.ScrollbackMB; got != appcfg.MinTerminalScrollbackMB {
		t.Fatalf("clamped min ScrollbackMB = %d, want %d", got, appcfg.MinTerminalScrollbackMB)
	}
	ctrl.setTerminalScrollbackMB(999)
	if got := h.Config().Terminal.ScrollbackMB; got != appcfg.MaxTerminalScrollbackMB {
		t.Fatalf("clamped max ScrollbackMB = %d, want %d", got, appcfg.MaxTerminalScrollbackMB)
	}
	ctrl.scrollbackMBInput = "192"
	ctrl.commitTerminalScrollbackInput()
	if got := h.Config().Terminal.ScrollbackMB; got != 192 {
		t.Fatalf("custom ScrollbackMB = %d, want 192", got)
	}
	ctrl.scrollbackMBInput = ""
	ctrl.commitTerminalScrollbackInput()
	if got := h.Config().Terminal.ScrollbackMB; got != 0 || h.Config().Terminal.EffectiveScrollbackMB() != 128 {
		t.Fatalf("reset ScrollbackMB = %d (eff %d), want 0 (eff 128)", got, h.Config().Terminal.EffectiveScrollbackMB())
	}

	// 2. Interactive headless render: Scrollback card visible and clicking preset chips updates config & UI reactively.
	p := uikit.ObsidianDarkPalette()
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 900)
	tt.Frame()

	if !tt.HasText(i18n.T("t_term_cfg_scrollback_title")) {
		t.Fatalf("expected Scrollback Buffer Limit card title in terminal settings")
	}
	if !tt.HasText(i18n.Tf("t_term_cfg_scrollback_effective", i18n.Args{"mb": 128})) {
		t.Fatalf("expected default effective 128 MB badge")
	}

	if err := tt.Click("256 MB"); err != nil {
		t.Fatalf("click 256 MB chip failed: %v", err)
	}
	tt.Frame()
	if got := h.Config().Terminal.ScrollbackMB; got != 256 {
		t.Fatalf("after clicking 256 MB chip: ScrollbackMB = %d, want 256", got)
	}
	if !tt.HasText(i18n.Tf("t_term_cfg_scrollback_effective", i18n.Args{"mb": 256})) {
		t.Fatalf("expected effective badge updated reactively to 256 MB")
	}

	if err := tt.Click(i18n.T("t_term_cfg_scrollback_auto")); err != nil {
		t.Fatalf("click Default (128 MB) chip failed: %v", err)
	}
	tt.Frame()
	if got := h.Config().Terminal.ScrollbackMB; got != 0 {
		t.Fatalf("after clicking auto chip: ScrollbackMB = %d, want 0", got)
	}

	// 3. Search keywords (ASCII & localized CJK via i18n) match the terminal section & render scrollback card.
	for _, query := range []string{"scrollback", "buffer", "history"} {
		h.SetQuery(query)
		ttQ := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				sf.Render(p)
			})
		}, 1280, 900)
		ttQ.Frame()
		if !ttQ.HasText(i18n.T("t_term_cfg_scrollback_title")) {
			t.Fatalf("search query %q did not match terminal scrollback card", query)
		}
	}

	i18n.SetActive("zh-Hans")
	h.SetQuery(i18n.T("t_term_cfg_scrollback_title"))
	ttZH := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 900)
	ttZH.Frame()
	if !ttZH.HasText(i18n.T("t_term_cfg_scrollback_title")) {
		t.Fatalf("localized zh-Hans scrollback title search did not match terminal section")
	}
}

func TestSettingsReactiveDiagnosticsAndInteractions(t *testing.T) {
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)
	i18n.SetActive("en")

	h := newStubHost(t, true)
	sf, hf, hm := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init: %v", err)
	}
	if err := hf.Init(h); err != nil {
		t.Fatalf("History Init: %v", err)
	}
	if err := hm.Init(h); err != nil {
		t.Fatalf("Heatmap Init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	sf.LoadDemoData()
	ctrl := sf.Controller()
	p := uikit.SoftLightPalette()

	checkDiag := func(name string, tt *ui.Tester) {
		t.Helper()
		if got := tt.Untracked(); len(got) > 0 {
			t.Errorf("%s: unexpected untracked signal reads: %v", name, got)
		}
		if got := tt.OwnedWrites(); len(got) > 0 {
			t.Errorf("%s: unexpected owned-scope signal writes: %v", name, got)
		}
		if got := tt.StoreWrites(); len(got) > 0 {
			t.Errorf("%s: unexpected store writes outside Update: %v", name, got)
		}
		if got := tt.StaticEffects(); len(got) > 0 {
			t.Errorf("%s: unexpected static effects: %v", name, got)
		}
	}

	// 1. Settings page: interactive section switching + switch toggle + theme chip click
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 1200)
	tt.Frame()

	// Toggle RememberWindowBounds switch in General section
	beforeRem := h.Config().RememberWindowBounds
	if err := tt.Click(i18n.T("t_settings_window_remember_bounds_a11y")); err != nil {
		t.Fatalf("click RememberWindowBounds switch failed: %v", err)
	}
	tt.Frame()
	if h.Config().RememberWindowBounds == beforeRem {
		t.Fatalf("RememberWindowBounds did not toggle after clicking switch")
	}

	// Navigate to Appearance via sidebar click and pick a theme preset swatch chip
	if err := tt.Click(i18n.T("t_settings_sec_appearance")); err != nil {
		t.Fatalf("click appearance nav failed: %v", err)
	}
	tt.Frame()
	if ctrl.settingsSection != "appearance" {
		t.Fatalf("settingsSection = %q, want appearance", ctrl.settingsSection)
	}
	if err := tt.Click(i18n.Tf("t_settings_theme_swatch_a11y", i18n.Args{"name": uikit.ThemePresetName("liquid_glass")})); err != nil {
		t.Fatalf("click liquid_glass theme swatch chip failed: %v", err)
	}
	tt.Frame()
	if got := h.Config().ThemePreset; got != "liquid_glass" {
		t.Fatalf("ThemePreset = %q, want liquid_glass", got)
	}

	// Navigate to Gateway and toggle EnableTray switch
	if err := tt.Click(i18n.T("t_settings_sec_gateway")); err != nil {
		t.Fatalf("click gateway nav failed: %v", err)
	}
	tt.Frame()
	if ctrl.settingsSection != "gateway" {
		t.Fatalf("settingsSection = %q, want gateway", ctrl.settingsSection)
	}
	beforeTray := h.Config().EnableTray
	if err := tt.Click(i18n.T("t_settings_desktop_enable_tray_a11y")); err != nil {
		t.Fatalf("click EnableTray switch failed: %v", err)
	}
	tt.Frame()
	if h.Config().EnableTray == beforeTray {
		t.Fatalf("EnableTray did not toggle after clicking switch")
	}
	checkDiag("settings_page", tt)

	// 2. History & Heatmap & Overlays reactive diagnostics
	ttHist := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			hf.Render(p)
		})
	}, 1280, 800)
	ttHist.Frame()
	checkDiag("history", ttHist)

	ttHM := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			hm.Render(p)
		})
	}, 1280, 800)
	ttHM.Frame()
	checkDiag("heatmap", ttHM)

	ctrl.OpenDrawer()
	ctrl.OpenUIFontPickerModal()
	ctrl.OpenMonoFontPickerModal()
	ctrl.OpenRoleOnboarding()
	ctrl.seedDemoSyncBundlePreview()
	ctrl.OpenSyncBundleModal()
	ttOv := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			h.Overlays().RenderAll(p)
		})
	}, 1280, 900)
	ttOv.Frame()
	checkDiag("overlays", ttOv)
}

func TestHistoryDetailDiffScrollsDown(t *testing.T) {
	ui.TakeTurn(t)
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)
	i18n.SetActive("zh-Hans")

	h := newStubHost(t, true)
	h.active = host.ModuleHistory
	sf, hf, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init: %v", err)
	}
	if err := hf.Init(h); err != nil {
		t.Fatalf("History Init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	var diffLines []string
	for i := 0; i < 120; i++ {
		if i%2 == 0 {
			diffLines = append(diffLines, fmt.Sprintf("+ added_config_key_%03d = \"value_%03d\"", i, i))
		} else {
			diffLines = append(diffLines, fmt.Sprintf("- removed_config_key_%03d = \"old_%03d\"", i, i))
		}
	}
	ctrl := sf.Controller()
	ctrl.changeLogs = []appcfg.ChangeRecord{
		{
			ID:           "chg-long-diff",
			Timestamp:    time.Now(),
			Category:     "agent_config",
			Action:       "源码修改",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvLabel:     "Windows",
			TargetPath:   `C:\Users\demo\.claude\settings.json`,
			Summary:      "大段配置变更用于测试 Diff 窗口内独立纵向滚动",
			AddedLines:   60,
			RemovedLines: 60,
			DiffPreview:  strings.Join(diffLines, "\n"),
		},
	}
	ctrl.selectedChangeID = "chg-long-diff"
	ctrl.historyRev.Bump()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			hf.Render(p)
		})
	}, 1280, 720)
	defer tt.Close()
	tt.Frame()

	maskedTarget := privacy.MaskPath(`C:\Users\demo\.claude\settings.json`)
	hdrBefore, ok := tt.Find(maskedTarget)
	if !ok {
		t.Fatalf("header target path %q not found", maskedTarget)
	}
	if ctrl.historySummaryEditor != nil || !tt.HasText(i18n.T("t_history_diff_counts_only")) {
		t.Fatal("without snapshots the editor must start locked")
	}
	if err := tt.Click(i18n.T("t_history_diff_reveal_preview")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ed := ctrl.historySummaryEditor
	if ed == nil || ed.Buffer == nil || ed.Buffer.LineCount() != 120 {
		t.Fatalf("expected summary diff editor with 120 lines, got %+v", ed)
	}
	edRect, ok := tt.Find("Code editor")
	if !ok || edRect.Y < hdrBefore.Y || edRect.H < 100 {
		t.Fatalf("summary diff editor not laid out below header: ok=%v rect=%+v hdr=%+v", ok, edRect, hdrBefore)
	}
	firstVis0, lastVis0 := ed.VisibleLines()
	if firstVis0 != 0 || lastVis0 >= 119 {
		t.Fatalf("expected initial summary diff viewport at top of 120-line diff, got visible=%d..%d", firstVis0, lastVis0)
	}

	// 在 Diff 窗口内向下滚轮（正 dy 为向下滚动），验证窗口内独立滚动到底部且顶部信息卡固定不动
	scrollPt := edRect.Center()
	for i := 0; i < 20; i++ {
		tt.Scroll(scrollPt, 0, 220)
	}
	tt.Frame()

	hdrAfter, ok := tt.Find(maskedTarget)
	if !ok {
		t.Fatalf("header target path missing after scrolling diff window")
	}
	if hdrAfter.Y != hdrBefore.Y {
		t.Fatalf("expected header card pinned during in-window diff scroll: Y %.1f -> %.1f", hdrBefore.Y, hdrAfter.Y)
	}
	firstVisDown, lastVisDown := ed.VisibleLines()
	if ed.ScrollY() <= 0 || lastVisDown < 110 {
		t.Fatalf("expected summary diff editor scrolled near bottom: scrollY=%.1f visible=%d..%d", ed.ScrollY(), firstVisDown, lastVisDown)
	}

	// 再滚回顶部，确认首行重新进入视口
	for i := 0; i < 25; i++ {
		tt.Scroll(scrollPt, 0, -220)
	}
	tt.Frame()
	firstVisTop, _ := ed.VisibleLines()
	if ed.ScrollY() > 1 || firstVisTop != 0 {
		t.Fatalf("after scrolling back up, first diff line not visible: scrollY=%.1f firstVis=%d", ed.ScrollY(), firstVisTop)
	}
}

func TestHistoryFullSnapshotDiffLoadsCompleteAndScrollsInWindow(t *testing.T) {
	ui.TakeTurn(t)
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)
	i18n.SetActive("zh-Hans")

	h := newStubHost(t, false)
	h.active = host.ModuleHistory
	h.asyncUI = true
	sf, hf, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init: %v", err)
	}
	if err := hf.Init(h); err != nil {
		t.Fatalf("History Init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	tmp := t.TempDir()
	targetPath := filepath.Join(tmp, "settings.json")
	snapV1 := filepath.Join(tmp, "settings_v1.snap")
	snapV2 := filepath.Join(tmp, "settings_v2.snap")

	mkConfig := func(topVal, bottomVal string, editedCount int) string {
		lines := make([]string, 0, 220)
		lines = append(lines, "{")
		lines = append(lines, fmt.Sprintf(`  "topModel": %q,`, topVal))
		for i := 1; i <= 200; i++ {
			if i <= editedCount {
				lines = append(lines, fmt.Sprintf(`  "setting_%03d": "updated_%03d",`, i, i))
			} else {
				lines = append(lines, fmt.Sprintf(`  "setting_%03d": "unchanged_%03d",`, i, i))
			}
		}
		lines = append(lines, fmt.Sprintf(`  "bottomModel": %q`, bottomVal))
		lines = append(lines, "}")
		return strings.Join(lines, "\n") + "\n"
	}

	v1 := mkConfig("claude-sonnet-4", "gpt-5.2", 0)
	v2 := mkConfig("claude-opus-4-1", "gpt-5.3", 58)
	v3 := mkConfig("claude-opus-4-1", "gpt-5.4", 58)
	if err := os.WriteFile(snapV1, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snapV2, []byte(v2), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, []byte(v3), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	ctrl := sf.Controller()
	// 使启动时排队的空历史扫描失效，避免覆盖测试提供的两份快照。
	ctrl.changeLogReloadMu.Lock()
	ctrl.changeLogGen++
	ctrl.changeLogReloadMu.Unlock()
	// 两条按时间倒序排列的记录：r2(最新)对比 snapV2<->targetPath；r1(较早)精确对比 snapV1<->snapV2
	ctrl.changeLogs = []appcfg.ChangeRecord{
		{
			ID:           "chg-v2-to-v3",
			Timestamp:    now,
			Category:     "agent_config",
			Action:       "源码修改",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvLabel:     "Windows",
			TargetPath:   targetPath,
			SnapshotPath: snapV2,
			Summary:      "更新底部模型配置",
			AddedLines:   1,
			RemovedLines: 1,
			DiffPreview:  "-   \"bottomModel\": \"gpt-5.3\"\n+   \"bottomModel\": \"gpt-5.4\"\n  ...（其余差异已省略，共 +517 -517 行）",
			CanRollback:  true,
		},
		{
			ID:           "chg-v1-to-v2",
			Timestamp:    now.Add(-5 * time.Minute),
			Category:     "agent_config",
			Action:       "源码修改",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvLabel:     "Windows",
			TargetPath:   targetPath,
			SnapshotPath: snapV1,
			Summary:      "同时更新首尾两处模型配置",
			AddedLines:   517,
			RemovedLines: 517,
			DiffPreview:  "-   \"topModel\": \"claude-sonnet-4\",\n+   \"topModel\": \"claude-opus-4-1\",\n  ...（其余差异已省略，共 +517 -517 行）",
			CanRollback:  true,
		},
	}
	ctrl.selectedChangeID = "chg-v1-to-v2"
	ctrl.resetHistoryDiffCache()
	ctrl.historyRev.Bump()

	// 先触发并等待异步完整快照 Diff 加载就绪，避免后台线程与 Tester 同帧竞争
	_ = ctrl.ensureHistoryFullDiff(ctrl.changeLogs[1])
	_ = ctrl.ensureHistoryFullDiff(ctrl.changeLogs[0])
	deadline := time.Now().Add(5 * time.Second)
	k1 := historyDiffCacheKey("chg-v1-to-v2", targetPath)
	k2 := historyDiffCacheKey("chg-v2-to-v3", targetPath)
	for time.Now().Before(deadline) {
		h.flushUI()
		e1 := ctrl.historyFullDiffCache[k1]
		e2 := ctrl.historyFullDiffCache[k2]
		if e1 != nil && e1.Ready && e2 != nil && e2.Ready {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	e1 := ctrl.historyFullDiffCache[k1]
	if e1 == nil || !e1.Available || e1.Viewer == nil {
		t.Fatalf("expected full diff available for chg-v1-to-v2, got %+v", e1)
	}
	if e1.CompareKind != "next_snapshot" {
		t.Fatalf("expected chg-v1-to-v2 to compare against next snapshot, got %q", e1.CompareKind)
	}
	if e1.AddedLines != 60 || e1.RemovedLines != 60 {
		t.Fatalf("expected exact +60 -60 for chg-v1-to-v2, got +%d -%d", e1.AddedLines, e1.RemovedLines)
	}
	e2 := ctrl.historyFullDiffCache[k2]
	if e2 == nil || !e2.Available || e2.CompareKind != "current_file" {
		t.Fatalf("expected latest record chg-v2-to-v3 to compare against current_file, got %+v", e2)
	}
	// 等待后台快照存在性核验完成，避免 Tester 运行期触发并发 UI 回调
	_, _ = ctrl.ensureHistorySnapChecked(ctrl.changeLogs[1])
	for time.Now().Before(deadline) {
		h.flushUI()
		if st, ok := ctrl.historySnapCache["chg-v1-to-v2"]; ok && st.Ready {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
			hf.Render(p)
		})
	}, 1280, 760)
	defer tt.Close()
	tt.SetDark(true)
	tt.Frame()
	for i := 0; i < 20 && e1.Viewer.Comparing(); i++ {
		time.Sleep(15 * time.Millisecond)
		tt.Frame()
	}

	// 验证默认自动进入「完整差异」模式且工具栏展示模式/分栏切换按钮
	if tt.HasText(i18n.T("t_history_diff_mode_summary")) || !tt.HasText(i18n.T("t_codews_ext_diff_split")) {
		t.Fatalf("expected full diff & split view controls rendered, texts=%v", tt.Texts())
	}
	if !tt.HasText(i18n.T("t_history_diff_src_next_snap")) {
		t.Fatalf("expected next_snapshot source badge rendered")
	}

	// 在完整 Diff 窗口内滚轮下滑，验证原生 editor.DiffView 窗口内独立滚动且顶部卡片固定不动
	maskedTarget := privacy.MaskPath(targetPath)
	hdrBefore, ok := tt.Find(maskedTarget)
	if !ok {
		t.Fatalf("header target path %q not found", maskedTarget)
	}
	beforeSY := e1.Viewer.ScrollY()
	for i := 0; i < 12; i++ {
		tt.Scroll(ui.Point{X: 820, Y: 540}, 0, 180)
	}
	tt.Frame()
	if e1.Viewer.ScrollY() <= beforeSY {
		t.Fatalf("expected full DiffView to scroll down inside panel: scrollY %.1f -> %.1f", beforeSY, e1.Viewer.ScrollY())
	}
	if hdrAfter, ok := tt.Find(maskedTarget); !ok || hdrAfter.Y != hdrBefore.Y {
		t.Fatalf("expected header card pinned while scrolling full DiffView: before=%+v after=%+v", hdrBefore, hdrAfter)
	}

	// 点击「分栏对比」切换到 Split 模式
	if err := tt.Click(i18n.T("t_codews_ext_diff_split")); err != nil {
		t.Fatalf("click split diff toggle failed: %v", err)
	}
	tt.Frame()
	for i := 0; i < 20 && e1.Viewer.Comparing(); i++ {
		time.Sleep(15 * time.Millisecond)
		tt.Frame()
	}
	if ctrl.historyDiffLayout != editor.DiffSplit {
		t.Fatalf("expected historyDiffLayout=DiffSplit, got %v", ctrl.historyDiffLayout)
	}

	// 若设置了截图输出目录，保存深色分栏完整 Diff 效果图供视觉核验
	if dir := strings.TrimSpace(os.Getenv("CAPTURE_HISTORY_DIFF_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if img := tt.Image(); img != nil {
			f, err := os.Create(filepath.Join(dir, "history_full_diff_dark.png"))
			if err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}

	// 全局明文态保留完整/摘要切换。
	if err := tt.Click(i18n.T("t_privacy_pill_on")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		h.flushUI()
		tt.Frame()
		if e := ctrl.historyFullDiffCache[k1]; e != nil && e.Ready && !e.Masked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// 点击「变更摘要」切换回摘要视图
	if err := tt.Click(i18n.T("t_history_diff_mode_summary")); err != nil {
		t.Fatalf("click summary toggle failed: %v", err)
	}
	tt.Frame()
	if ctrl.historyDiffModeOverride["chg-v1-to-v2"] != "preview" {
		t.Fatalf("expected mode override switched to preview, got %q", ctrl.historyDiffModeOverride["chg-v1-to-v2"])
	}
}

func TestSettingsFullPageOmitsRedundantHeaderAndKeepsLayoutOptionInGeneral(t *testing.T) {
	prevLocale := i18n.Active()
	t.Cleanup(func() { i18n.SetActive(prevLocale) })
	i18n.SetActive("zh-Hans")

	h := newStubHost(t, true)
	sf := NewSettingsFeature()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()
	ctrl.settingsSection = "general"
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 800)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 顶部重复的「偏好设置 · 常规与布局」及副标题/返回/切抽屉栏应已移除
	if tt.HasText(i18n.T("t_settings_sec_general_desc")) {
		t.Fatal("expected verbose general section subtitle removed from full-page settings header")
	}
	if _, ok := tt.Find(i18n.T("t_settings_btn_switch_drawer")); ok {
		t.Fatal("expected redundant top-bar drawer switch button removed")
	}
	if _, ok := tt.Find(i18n.T("t_settings_btn_back")); ok {
		t.Fatal("expected redundant top-bar back button removed")
	}
	// 打开方式（完整页面 / 右侧抽屉）保留在「常规与布局」内容区内，且去掉冗长双行说明文案
	if !tt.HasText(i18n.T("t_settings_layout_title")) || !tt.HasText(i18n.T("t_settings_layout_drawer_title")) {
		t.Fatal("expected open-mode layout selector preserved inside General section")
	}
	if tt.HasText(i18n.T("t_settings_layout_hint")) || tt.HasText(i18n.T("t_settings_layout_page_desc")) || tt.HasText(i18n.T("t_settings_layout_drawer_desc")) {
		t.Fatal("expected verbose open-mode descriptions removed from General section")
	}

	// 切换分区时滚动归零，且不同模式（scroll vs terminal）保持一致的内容左对齐 X 基准
	genRect, ok := tt.Find(i18n.T("t_settings_layout_title"))
	if !ok {
		t.Fatal("expected general section first label rendered")
	}
	if ctrl.pageScroll != nil && ctrl.pageScroll.MaxY() > 0 {
		ctrl.pageScroll.ScrollTo(0, 120)
		tt.Frame()
	}
	if err := tt.Click(i18n.T("t_settings_sec_appearance")); err != nil {
		t.Fatalf("click appearance nav failed: %v", err)
	}
	tt.Frame()
	if ctrl.pageScroll != nil && ctrl.pageScroll.Y() > 0.5 {
		t.Fatalf("expected switching settings section to reset scrollY to 0, got %.1f", ctrl.pageScroll.Y())
	}
	if err := tt.Click(i18n.T("t_settings_sec_terminal")); err != nil {
		t.Fatalf("click terminal nav failed: %v", err)
	}
	tt.Frame()
	termRect, ok := tt.Find(i18n.T("t_settings_scan_title"))
	if !ok {
		t.Fatal("expected terminal section scan card rendered")
	}
	if math.Abs(float64(termRect.X-genRect.X)) > 2 {
		t.Fatalf("expected terminal and general sections to share same left X alignment: general=%.1f terminal=%.1f", genRect.X, termRect.X)
	}
}

func TestHistorySummaryDiffSelectableAndFullDiffDefaultsSplit(t *testing.T) {
	ui.TakeTurn(t)
	h := newStubHost(t, true)
	sf, hf, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init settings failed: %v", err)
	}
	if err := hf.Init(h); err != nil {
		t.Fatalf("Init history failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()

	ctrl := sf.Controller()
	if ctrl.historyDiffLayout != editor.DiffSplit {
		t.Fatalf("expected default historyDiffLayout=DiffSplit so both old and new lines are selectable, got %v", ctrl.historyDiffLayout)
	}

	diffText := "@@ -1,2 +1,2 @@\n-old_api_key = \"sk-old\"\n+new_api_key = \"sk-new\"\n"
	rec := appcfg.ChangeRecord{
		ID:           "chg-sel-1",
		Timestamp:    time.Now(),
		Category:     "config",
		Action:       "save_config",
		Summary:      "update codex key",
		DiffPreview:  diffText,
		AddedLines:   1,
		RemovedLines: 1,
	}
	ctrl.changeLogs = []appcfg.ChangeRecord{rec}
	ctrl.selectedChangeID = rec.ID

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
			hf.Render(p)
		})
	}, 1100, 700)
	t.Cleanup(func() { h.UpdateUI(tt.Close) })
	tt.Frame()

	if ctrl.historySummaryEditor != nil || !tt.HasText(i18n.T("t_history_diff_counts_only")) {
		t.Fatal("no raw or partially redacted preview should mount before explicit reveal")
	}
	if err := tt.Click(i18n.T("t_history_diff_reveal_preview")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ed := ctrl.historySummaryEditor
	if ed == nil || !ed.ReadOnly || !h.Config().PrivacyMask {
		t.Fatal("expected a local read-only preview without changing the global preference")
	}
	ed.Select(0, len(diffText))
	tt.Frame()
	if got := ed.SelectedText(); got != diffText {
		t.Fatalf("local preview selection got %q, want %q", got, diffText)
	}
	uistore.Publish(h.Events(), host.PrivacyRelockEvent{})
	tt.Frame()
	if _, found := tt.Find("Code editor"); found || ctrl.historySummaryEditor != nil {
		t.Fatal("window deactivation must clear the temporary preview")
	}
	// Global plaintext mode still shows exactly the recorded summary.
	if err := tt.Click(i18n.T("t_privacy_pill_on")); err != nil {
		t.Fatalf("click hist-privacy failed: %v", err)
	}
	tt.Frame()
	ed = ctrl.historySummaryEditor
	if ed == nil || !ed.ReadOnly {
		t.Fatalf("expected cached read-only editor.State after disabling privacy, got %+v", ed)
	}
	ed.Select(0, len(diffText))
	tt.Frame()
	if got := ed.SelectedText(); got != diffText {
		t.Fatalf("summary diff SelectedText() = %q, want %q", got, diffText)
	}
	if len(ed.LineBackgrounds) < 3 {
		t.Fatalf("expected hunk/del/add LineBackgrounds populated, got %+v", ed.LineBackgrounds)
	}
}
