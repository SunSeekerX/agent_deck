package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type fakeFeature struct {
	id              host.ModuleID
	meta            host.ModuleMeta
	h               host.HostContext
	initCalled      bool
	enterCount      int
	leaveCount      int
	renderCount     int
	overlayOpen     bool
	overlayRendered int
	demoLoaded      bool
	demoRefreshed   int
	tickCount       int
	loading         bool
	awakeActive     bool
	awakeReason     string
	navPayloads     []any
	commands        []host.CommandAction
	quitBlocker     *host.QuitBlocker
	shutdownOrder   *[]host.ModuleID
	shutdownMu      *sync.Mutex
	beforeRestoreFn func(context.Context) error
	afterRestoreFn  func(*storage.Hub)
	render          func(uikit.Palette)
}

func (f *fakeFeature) ID() host.ModuleID { return f.id }
func (f *fakeFeature) Meta() host.ModuleMeta {
	m := f.meta
	if m.ID == "" {
		m.ID = f.id
	}
	if m.Label == "" && m.LabelKey == "" {
		m.Label = string(f.id)
	}
	if m.Loading == nil {
		m.Loading = func() bool { return f.loading }
	}
	return m
}
func (f *fakeFeature) Init(h host.HostContext) error { f.h, f.initCalled = h, true; return nil }
func (f *fakeFeature) Render(p uikit.Palette) {
	f.renderCount++
	if f.render != nil {
		f.render(p)
		return
	}
	ui.Column().Key("fake-"+string(f.id)).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {

		ui.Text(string(f.id)).Style(s.TextColor(p.Text))
	})
}
func (f *fakeFeature) RegisterOverlays(stack *host.OverlayStack) {
	stack.Register(host.OverlaySpec{
		ID: "fake_ov_" + string(f.id), Kind: uistore.OverlayModal, Order: 30, SkipRenderWhenClosed: true,
		IsOpen:   func() bool { return f.overlayOpen },
		OnEscape: func() bool { f.overlayOpen = false; return true },
		Render: func(p uikit.Palette) {
			f.overlayRendered++
			ui.Box().Key("fake-ov-box-" + string(f.id)).Style(uikit.SizeAttr(10, 10))
		},
	})
}
func (f *fakeFeature) OnEnter()                          { f.enterCount++ }
func (f *fakeFeature) OnLeave()                          { f.leaveCount++ }
func (f *fakeFeature) BeforeQuit(bool) *host.QuitBlocker { return f.quitBlocker }
func (f *fakeFeature) Shutdown(context.Context) error {
	if f.shutdownOrder != nil {
		if f.shutdownMu != nil {
			f.shutdownMu.Lock()
			defer f.shutdownMu.Unlock()
		}
		*f.shutdownOrder = append(*f.shutdownOrder, f.id)
	}
	return nil
}
func (f *fakeFeature) OnTick(_ time.Time, _ int)      { f.tickCount++ }
func (f *fakeFeature) Commands() []host.CommandAction { return f.commands }
func (f *fakeFeature) OnNavigate(payload any)         { f.navPayloads = append(f.navPayloads, payload) }
func (f *fakeFeature) LoadDemoData()                  { f.demoLoaded = true }
func (f *fakeFeature) RefreshDemoLocalizedData()      { f.demoRefreshed++ }
func (f *fakeFeature) AwakeActivityReason() (bool, string) {
	return f.awakeActive, f.awakeReason
}
func (f *fakeFeature) BeforeStorageRestore(ctx context.Context) error {
	if f.beforeRestoreFn != nil {
		return f.beforeRestoreFn(ctx)
	}
	return nil
}
func (f *fakeFeature) AfterStorageRestore(hub *storage.Hub) {
	if f.afterRestoreFn != nil {
		f.afterRestoreFn(hub)
	}
}

type fakeWorkspacePort struct {
	width          float32
	sidebarRenders int
	jumpedPath     string
	jumpedLine     int
	jumpedCol      int
	droppedPaths   []string
	termOnly       bool
}

func (w *fakeWorkspacePort) IsWorkspaceMode() bool { return true }
func (w *fakeWorkspacePort) JumpToLocation(p string, l, c int) {
	w.jumpedPath, w.jumpedLine, w.jumpedCol = p, l, c
}
func (w *fakeWorkspacePort) HandleDroppedPaths(paths []string) {
	w.droppedPaths = append([]string(nil), paths...)
}
func (w *fakeWorkspacePort) OpenQuickOpen() {}
func (w *fakeWorkspacePort) RenderSidebar(p uikit.Palette) {
	w.sidebarRenders++

	ui.Text("workspace-tree").Style(s.TextColor(p.NavText))
}
func (w *fakeWorkspacePort) SidebarWidth() float32            { return w.width }
func (w *fakeWorkspacePort) SetSidebarWidth(v float32)        { w.width = v }
func (w *fakeWorkspacePort) IsTerminalOnlyLayout() bool       { return w.termOnly }
func (w *fakeWorkspacePort) SetProjectTerminalMode(enabled bool) { w.termOnly = enabled }
func (w *fakeWorkspacePort) FocusTerminalSession(string) bool { return false }

type fakeGatewayPort struct {
	running bool
	addr    string
}

func (g *fakeGatewayPort) Running() bool                                     { return g.running }
func (g *fakeGatewayPort) Addr() string                                      { return g.addr }
func (g *fakeGatewayPort) Start() error                                      { g.running = true; return nil }
func (g *fakeGatewayPort) Stop() error                                       { g.running = false; return nil }
func (g *fakeGatewayPort) Reload()                                           {}
func (g *fakeGatewayPort) RecentLogs() []model.GatewayLogRow                 { return nil }
func (g *fakeGatewayPort) Stats() model.GatewayStatsSummary                  { return model.GatewayStatsSummary{} }
func (g *fakeGatewayPort) HourlyBuckets(int) ([]storage.HourlyBucket, error) { return nil, nil }

type fakeNetworkPort struct{ total, pending, failed int }

func (n *fakeNetworkPort) AgentProbeResults() map[string]host.NetProbeInfo { return nil }
func (n *fakeNetworkPort) Summary() (int, int, int)                        { return n.total, n.pending, n.failed }
func (n *fakeNetworkPort) EnsureChecked()                                  {}

type fakeTerminalPort struct {
	opened  []host.TerminalLaunchRequest
	focused bool
}

func (t *fakeTerminalPort) Open(req host.TerminalLaunchRequest) error {
	t.opened = append(t.opened, req)
	return nil
}
func (t *fakeTerminalPort) ActiveAgentID() string      { return "claude" }
func (t *fakeTerminalPort) PasteToActive(string) error { return nil }
func (t *fakeTerminalPort) HasFocusedTerminal() bool   { return t.focused }
func (t *fakeTerminalPort) OpenLocalTerminalTab(req host.TerminalLaunchRequest, _ string) error {
	t.opened = append(t.opened, req)
	return nil
}

type fakeCmdGuidePort struct {
	openAgent string
	toggled   int
}

func (g *fakeCmdGuidePort) OpenDrawer(id string)     { g.openAgent = id }
func (g *fakeCmdGuidePort) ToggleDrawer()            { g.toggled++ }
func (g *fakeCmdGuidePort) IsDrawerOpen() bool       { return g.openAgent != "" }
func (g *fakeCmdGuidePort) OpenAgentGuide(id string) { g.openAgent = id }

func TestNewRegisterHostContextAndHubCallbacks(t *testing.T) {
	dir := t.TempDir()
	var openedLayout, closedLayout appcfg.DataLayout
	var openedHub *storage.Hub

	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, ShortcutKey: ui.Key1}}
	a := New(Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
		OnHubOpened:          func(l appcfg.DataLayout, h *storage.Hub) { openedLayout, openedHub = l, h },
		OnHubClosing:         func(l appcfg.DataLayout) { closedLayout = l },
	}, fAgents)
	if !fAgents.initCalled {
		t.Fatal("expected initial feature Init to be called")
	}
	if a.Hub() == nil || openedHub == nil || openedLayout.Root == "" {
		t.Fatalf("expected Hub and OnHubOpened callback, hub=%v layout=%+v", a.Hub(), openedLayout)
	}
	if !a.Writable() || a.DataDir() != openedLayout.Root || a.ConfigPath() == "" || a.SnapDir() == "" {
		t.Fatalf("unexpected HostContext layout accessors: writable=%v data=%q cfg=%q snap=%q", a.Writable(), a.DataDir(), a.ConfigPath(), a.SnapDir())
	}
	if a.HostContext() != a || a.Features() == nil || a.Overlays() == nil || a.Events() == nil || a.Services() == nil || a.SaveQueues() == nil {
		t.Fatal("expected non-nil HostContext subcomponents")
	}

	// UpdateConfig + RecordChange + Events + TerminalPort + EditorPort
	a.UpdateConfig(func(c *appcfg.Config) { c.IncludeWSL = false })
	if a.Config().IncludeWSL {
		t.Fatal("UpdateConfig did not mutate config")
	}
	var changeSeen bool
	uistore.Subscribe(a.Events(), func(ev host.ChangeLogAppendedEvent) {
		if ev.Category == "test_cat" {
			changeSeen = true
		}
	})
	a.RecordChange(appcfg.ChangeRecord{Category: "test_cat", Action: "update", Summary: "unit"})
	if !changeSeen {
		t.Fatal("expected ChangeLogAppendedEvent")
	}
	term := &fakeTerminalPort{}
	host.RegisterService[host.TerminalControlPort](a.Services(), term)
	if err := a.Terminal().Open(host.TerminalLaunchRequest{WorkDir: dir}); err != nil || len(term.opened) != 1 {
		t.Fatalf("Terminal() delegation failed: err=%v opened=%d", err, len(term.opened))
	}
	a.CopyToClipboard("hello-shell")
	if len(a.pendingToasts) == 0 {
		t.Fatal("expected CopyToClipboard toast")
	}

	if err := a.Shutdown(); err != nil {
		t.Fatalf("Shutdown error: %v", err)
	}
	if closedLayout.Root != openedLayout.Root || a.Hub() != nil {
		t.Fatalf("expected OnHubClosing and nil hub after Shutdown, closed=%+v hub=%v", closedLayout, a.Hub())
	}
	// Idempotent second shutdown
	if err := a.Shutdown(); err != nil {
		t.Fatalf("second Shutdown error: %v", err)
	}
}

func TestOverlayStackAndEscapeOrder(t *testing.T) {
	f := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true}, f)
	defer func() { _ = a.Shutdown() }()

	if a.Overlays().HasBlockingModal() {
		t.Fatal("expected no blocking modal initially")
	}
	f.overlayOpen = true
	a.OpenCommandPalette()
	a.Confirm(host.ConfirmSpec{Title: "Delete?", Message: "Confirm action"})
	if !a.Overlays().HasBlockingModal() {
		t.Fatal("expected blocking modal when Confirm is open")
	}
	// Escape closes topmost first: Confirm (48) -> Palette (44) -> Feature overlay (30)
	if !a.Overlays().HandleEscape() || a.confirmModal.Open || !a.hubUI.PaletteOpen {
		t.Fatal("first Escape should close Confirm modal only")
	}
	if !a.Overlays().HandleEscape() || a.hubUI.PaletteOpen || !f.overlayOpen {
		t.Fatal("second Escape should close Command Palette only")
	}
	if !a.Overlays().HandleEscape() || f.overlayOpen {
		t.Fatal("third Escape should close feature overlay")
	}
	if a.Overlays().HandleEscape() {
		t.Fatal("fourth Escape should return false when no modal is open")
	}

	// FileLock modal stays open on Escape when Busy
	a.fileLockModal = fileLockModalState{Open: true, Busy: true, Path: "a.toml"}
	a.Overlays().HandleEscape()
	if !a.fileLockModal.Open {
		t.Fatal("busy FileLock modal must not close on Escape")
	}
	a.fileLockModal.Busy = false
	a.Overlays().HandleEscape()
	if a.fileLockModal.Open {
		t.Fatal("idle FileLock modal should close on Escape")
	}
}

func TestSaveCoordinatorBeforeQuitAndLIFOShutdown(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var shutdownOrder []host.ModuleID
	retried := false
	f1 := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}, shutdownOrder: &shutdownOrder, shutdownMu: &mu}
	f2 := &fakeFeature{
		id: host.ModuleSessions, meta: host.ModuleMeta{Group: host.GroupAgents},
		quitBlocker: &host.QuitBlocker{
			ModuleID:  host.ModuleSessions,
			Reason:    "unsaved session draft",
			RetrySave: func() error { retried = true; return nil },
		},
		shutdownOrder: &shutdownOrder, shutdownMu: &mu,
	}
	f3 := &fakeFeature{id: host.ModuleGateway, meta: host.ModuleMeta{Group: host.GroupTools}, shutdownOrder: &shutdownOrder, shutdownMu: &mu}

	a := New(Options{DataDir: dir, DisableDesktop: true, DisableTrayAndHotKey: true}, f1, f2, f3)
	quitCh := make(chan struct{}, 2)
	a.quitRequestFn = func() { quitCh <- struct{}{} }
	a.uiUpdateHook = func(fn func()) { fn() }

	// Normal quit is blocked by f2 QuitBlocker
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	if !a.quitModal.Open || len(a.quitModal.Blockers) != 1 || a.quitApproved {
		t.Fatalf("expected quit blocker modal, open=%v blockers=%d approved=%v", a.quitModal.Open, len(a.quitModal.Blockers), a.quitApproved)
	}

	// Inject config save failure and bypass blocker to verify SaveCoordinator error surfacing + retry
	failSave := true
	a.cfgSaveFn = func(path string, cfg appcfg.Config) error {
		if failSave {
			return errors.New("disk full")
		}
		return appcfg.SaveAtomic(path, cfg)
	}
	a.SaveConfigAsync()
	if err := a.FlushConfigSave(); err == nil {
		t.Fatal("expected injected save error")
	}
	a.quitBlockersBypass = true
	a.requestSavedQuit(false)
	deadline := time.Now().Add(2 * time.Second)
	for a.quitModal.Busy && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if a.quitModal.Error == "" || a.quitApproved {
		t.Fatalf("expected quit modal error on failed flush, err=%q approved=%v", a.quitModal.Error, a.quitApproved)
	}

	// Now allow save to succeed and retry
	failSave = false
	_ = f2.quitBlocker.RetrySave()
	if !retried {
		t.Fatal("expected blocker RetrySave to run")
	}
	a.requestSavedQuit(true)
	select {
	case <-quitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approved quit request")
	}
	if !a.quitApproved {
		t.Fatal("expected quitApproved after successful retry")
	}

	// Cancel quit -> MarkQuitting(false) reopens save queues
	a.MarkQuitting(false)
	if a.quitApproved || a.quitBlockersBypass {
		t.Fatal("MarkQuitting(false) should reset quitApproved and blocker bypass")
	}

	// SessionEnding fast path approves quit immediately
	a.HandleBeforeQuit(&mygo.QuitEvent{SessionEnding: true})
	if !a.quitApproved || !a.quitting {
		t.Fatal("SessionEnding should approve quit immediately")
	}

	// Shutdown runs LIFO: f3 -> f2 -> f1
	if err := a.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	want := []host.ModuleID{host.ModuleGateway, host.ModuleSessions, host.ModuleAgents}
	if !slices.Equal(shutdownOrder, want) {
		t.Fatalf("expected LIFO shutdown order %v, got %v", want, shutdownOrder)
	}
}

func TestCommandPaletteAggregationAndRanking(t *testing.T) {
	f1 := &fakeFeature{
		id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents Hub", ShortcutHint: "Ctrl+1"},
		commands: []host.CommandAction{{ID: "agent:claude", Category: "agent", Title: "Launch Claude Code", Keywords: "anthropic cli", Priority: 80}},
	}
	fHidden := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Settings", Hidden: true}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true}, f1, fHidden)
	defer func() { _ = a.Shutdown() }()

	all := a.CollectCommandPaletteItems()
	var ids []string
	for _, it := range all {
		ids = append(ids, it.ID)
	}
	for _, mustHave := range []string{"mod:workspace", "mod:agents", "agent:claude", "act:refresh", "act:appearance", "act:notify", "act:keys"} {
		if !slices.Contains(ids, mustHave) {
			t.Fatalf("palette missing %q; got %v", mustHave, ids)
		}
	}
	if slices.Contains(ids, "mod:settings") {
		t.Fatalf("hidden module must not appear in palette module list: %v", ids)
	}

	// Category & fuzzy ranking
	agentOnly := filterAndRankCommands(all, "agent", "claude")
	if len(agentOnly) != 1 || agentOnly[0].ID != "agent:claude" {
		t.Fatalf("unexpected agent filter hits: %+v", agentOnly)
	}
	fuzzy := filterAndRankCommands(all, "all", "lcc") // subsequence of "Launch Claude Code"
	if len(fuzzy) == 0 || fuzzy[0].ID != "agent:claude" {
		t.Fatalf("expected subsequence match for 'lcc', got %+v", fuzzy)
	}
	if none := filterAndRankCommands(all, "all", "zzzz-nomatch-xyz"); len(none) != 0 {
		t.Fatalf("expected zero hits, got %d", len(none))
	}
}

func TestRoutingSecondInstanceImportAndOpenFileArg(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	fQS := &fakeFeature{id: host.ModuleQuickstart, meta: host.ModuleMeta{Group: host.GroupTools}}
	fSet := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Group: host.GroupTools, Hidden: true}}
	fHeat := &fakeFeature{id: host.ModuleHeatmap, meta: host.ModuleMeta{Group: host.GroupTools}}
	fSSH := &fakeFeature{id: host.ModuleSSH, meta: host.ModuleMeta{Group: host.GroupConnect}}
	fWS := &fakeFeature{id: host.ModuleCodeWorkspace, meta: host.ModuleMeta{Group: host.GroupTools, Hidden: true}}

	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true}, fAgents, fQS, fSet, fHeat, fSSH, fWS)
	defer func() { _ = a.Shutdown() }()

	wsPort := &fakeWorkspacePort{width: 260}
	host.RegisterService[host.CodeWorkspacePort](a.Services(), wsPort)
	cgPort := &fakeCmdGuidePort{}
	host.RegisterService[host.CommandGuidePort](a.Services(), cgPort)

	a.HandleImportURI("agentdeck://import?provider=demo")
	if a.ActiveModule() != host.ModuleQuickstart || len(fQS.navPayloads) == 0 || fQS.navPayloads[0] != "agentdeck://import?provider=demo" {
		t.Fatalf("HandleImportURI failed: mod=%s payloads=%v", a.ActiveModule(), fQS.navPayloads)
	}

	a.HandleSecondInstanceModule("about")
	if a.ActiveModule() != host.ModuleSettings || len(fSet.navPayloads) == 0 || fSet.navPayloads[0] != "about" {
		t.Fatalf("HandleSecondInstanceModule(about) failed: mod=%s payloads=%v", a.ActiveModule(), fSet.navPayloads)
	}
	a.HandleSecondInstanceModule("heatmap")
	if a.ActiveModule() != host.ModuleHeatmap {
		t.Fatalf("HandleSecondInstanceModule(heatmap) failed: mod=%s", a.ActiveModule())
	}
	a.HandleSecondInstanceModule("sftp")
	if a.ActiveModule() != host.ModuleSSH || len(fSSH.navPayloads) == 0 || fSSH.navPayloads[0] != "sftp" {
		t.Fatalf("HandleSecondInstanceModule(sftp) fallback to ssh failed: mod=%s payloads=%v", a.ActiveModule(), fSSH.navPayloads)
	}
	a.HandleSecondInstanceModule("workspace")
	if !a.isWorkspaceMode() {
		t.Fatal("HandleSecondInstanceModule(workspace) did not switch to workspace mode")
	}

	a.HandleOpenFileArg(`D:\proj\main.go:42:7`)
	if !a.isWorkspaceMode() || wsPort.jumpedLine != 42 || wsPort.jumpedCol != 7 || !strings.HasSuffix(filepath.ToSlash(wsPort.jumpedPath), "main.go") {
		t.Fatalf("HandleOpenFileArg failed: path=%q line=%d col=%d", wsPort.jumpedPath, wsPort.jumpedLine, wsPort.jumpedCol)
	}
	a.HandleOpenFileArg(`D:\proj\notes.md:15`)
	if wsPort.jumpedLine != 15 || wsPort.jumpedCol != 1 {
		t.Fatalf("HandleOpenFileArg line-only failed: line=%d col=%d", wsPort.jumpedLine, wsPort.jumpedCol)
	}

	// OpenCommandGuideDrawerEvent bridge
	uistore.Publish(a.Events(), host.OpenCommandGuideDrawerEvent{AgentID: "codex"})
	if cgPort.openAgent != "codex" {
		t.Fatalf("expected OpenCommandGuideDrawerEvent to open codex guide, got %q", cgPort.openAgent)
	}
}

func TestSmartAwakeAndNotificationCenter(t *testing.T) {
	f := &fakeFeature{id: host.ModuleDisk, meta: host.ModuleMeta{Group: host.GroupTools}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true}, f)
	defer func() { _ = a.Shutdown() }()

	now := time.Now()
	a.SetAwakeMode(appcfg.AwakeModeAlways)
	if !a.hubUI.AwakeActive || a.hubUI.AwakeReasonKey != "always" {
		t.Fatalf("expected always awake, active=%v reason=%q", a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey)
	}
	a.SetAwakeMode(appcfg.AwakeModeOff)
	if a.hubUI.AwakeActive {
		t.Fatal("expected awake off")
	}
	a.SetAwakeMode(appcfg.AwakeModeSmart)
	f.loading = true
	a.evaluateSmartAwakeAt(now)
	if !a.hubUI.AwakeActive || a.hubUI.AwakeReasonKey != "disk" {
		t.Fatalf("expected smart awake active for disk, active=%v reason=%q", a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey)
	}
	f.loading = false
	a.evaluateSmartAwakeAt(now.Add(10 * time.Second))
	if !a.hubUI.AwakeActive || a.hubUI.AwakeReasonKey != "grace" {
		t.Fatalf("expected grace period active, active=%v reason=%q", a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey)
	}
	a.evaluateSmartAwakeAt(now.Add(smartAwakeGracePeriod + time.Second))
	if a.hubUI.AwakeActive {
		t.Fatal("expected smart awake idle after grace period")
	}
	// AwakeActivityProvider keeps smart awake active even when Meta().Loading() is false
	f.awakeActive, f.awakeReason = true, "terminal"
	a.evaluateSmartAwakeAt(now.Add(smartAwakeGracePeriod + 2*time.Second))
	if !a.hubUI.AwakeActive || a.hubUI.AwakeReasonKey != "terminal" {
		t.Fatalf("expected smart awake active from AwakeActivityProvider, active=%v reason=%q", a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey)
	}
	f.awakeActive, f.awakeReason = false, ""
	a.StartAwakeTimer(90 * time.Minute)
	if !a.hubUI.AwakeActive || a.hubUI.AwakeReasonKey != "timer" {
		t.Fatalf("expected timer awake, active=%v reason=%q", a.hubUI.AwakeActive, a.hubUI.AwakeReasonKey)
	}
	if got := formatCountdown(90 * time.Minute); got != "1:30:00" {
		t.Fatalf("formatCountdown(90m) = %q, want 1:30:00", got)
	}
	a.StartAwakeTimer(0)

	// Notification cap & unread tracking
	for i := range maxNotifications + 5 {
		a.Notify(host.NotificationSpec{Category: "system", Title: "Title " + strconv.Itoa(i), Body: "Body", Level: "info"})
	}
	if len(a.hubUI.Notifications) != maxNotifications || a.hubUI.UnreadCount != maxNotifications {
		t.Fatalf("unexpected notification cap state: len=%d unread=%d", len(a.hubUI.Notifications), a.hubUI.UnreadCount)
	}
	a.markNotificationRead(a.hubUI.Notifications[0].ID)
	if a.hubUI.UnreadCount != maxNotifications-1 {
		t.Fatalf("expected unread=%d, got %d", maxNotifications-1, a.hubUI.UnreadCount)
	}
}

func TestSixteenLanguagesHotSwitchAndHeadlessRender(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, ShortcutKey: ui.Key1, Badge: func() string { return "3" }}}
	fWS := &fakeFeature{id: host.ModuleCodeWorkspace, meta: host.ModuleMeta{Group: host.GroupTools, Hidden: true}}
	a := New(Options{Demo: true, DevMode: true, DisableDesktop: true, DisableTrayAndHotKey: true}, fAgents, fWS)
	defer func() { _ = a.Shutdown() }()

	host.RegisterService[host.CodeWorkspacePort](a.Services(), &fakeWorkspacePort{width: 260})
	host.RegisterService[host.GatewayRuntimePort](a.Services(), &fakeGatewayPort{running: true, addr: "127.0.0.1:18080"})
	host.RegisterService[host.NetworkProbePort](a.Services(), &fakeNetworkPort{total: 4, pending: 0, failed: 1})

	var localeEvents int
	uistore.Subscribe(a.Events(), func(host.LocaleChangedEvent) { localeEvents++ })

	// Hot-switch all 16 supported locales
	for _, loc := range i18n.SupportedLocales {
		a.SetLanguage(loc.Tag)
		if a.EffectiveLocale() != loc.Tag {
			t.Fatalf("SetLanguage(%q) -> active=%q", loc.Tag, a.EffectiveLocale())
		}
		if a.IsRTL() != (loc.Tag == "ar") {
			t.Fatalf("IsRTL(%q) = %v", loc.Tag, a.IsRTL())
		}
		if a.WindowTitle() == "" {
			t.Fatalf("empty WindowTitle for locale %q", loc.Tag)
		}
	}
	if localeEvents < len(i18n.SupportedLocales) || fAgents.demoRefreshed == 0 {
		t.Fatalf("expected locale events (%d) and demo refreshes (%d)", localeEvents, fAgents.demoRefreshed)
	}

	// Headless GPU rendering across Light / Dark / RTL / Workspace / Overlays / DevPanel
	renderFrame := func() {
		ui.NewTester(func() { a.View() }, 1280, 800).Frame()
	}

	a.SetLanguage("zh-Hans")
	a.opts.AppearanceOverride = appcfg.AppearanceLight
	renderFrame()

	a.SetLanguage("en")
	a.opts.AppearanceOverride = appcfg.AppearanceDark
	renderFrame()

	a.SetLanguage("ar")
	renderFrame()

	// Workspace mode + DevNetwork panel
	a.SetSidebarMode("workspace")
	a.ToggleDevNetworkPanel()
	renderFrame()
	a.ToggleDevNetworkPanel()
	a.SetSidebarMode("console")

	// Render every shell overlay cleanly without panic
	a.Notify(host.NotificationSpec{Category: "system", Title: "Build Done", Body: "All checks passed", Level: "success", OnClick: func() {}})
	a.OpenCommandPalette()
	renderFrame()
	a.OpenShortcutsModal()
	renderFrame()
	a.togglePopover(&a.hubUI.LangPopoverOpen)
	renderFrame()
	a.togglePopover(&a.hubUI.AwakePopoverOpen)
	renderFrame()
	a.ToggleNotificationCenter()
	renderFrame()
	a.Confirm(host.ConfirmSpec{Title: "Confirm", Message: "Proceed?", Details: "line1\nline2", Danger: true})
	renderFrame()
	a.confirmModal.Open = false
	a.fileLockModal = fileLockModalState{Open: true, Path: `D:\test\settings.toml`, StatusMsg: "1 locker", Lockers: []filelock.LockerProcess{{PID: 9999, Name: "notepad.exe"}}}
	renderFrame()
	a.fileLockModal.Open = false
	a.quitModal = quitModalState{Open: true, Error: "write failed", Blockers: []host.QuitBlocker{{ModuleID: host.ModuleAgents, Reason: "unsaved"}}}
	renderFrame()
	a.quitModal.Open = false

	if fAgents.renderCount == 0 || fWS.renderCount == 0 {
		t.Fatalf("expected console (%d) and workspace (%d) features to render", fAgents.renderCount, fWS.renderCount)
	}
	// Restore default locale
	a.SetLanguage("zh-Hans")
}

func TestWindowPlacementClampingAndBounds(t *testing.T) {
	displays := []mygo.Display{
		{ID: 1, Primary: true, ScaleFactor: 1.0, Bounds: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080}, WorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}},
		{ID: 2, Primary: false, ScaleFactor: 1.5, Bounds: mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 720}, WorkArea: mygo.Rectangle{X: 1920, Y: 0, Width: 1280, Height: 680}},
	}

	w, h := ClampMinWindowSizeToDisplays(1080, 680, displays)
	if w != 1080 || h != 680 {
		t.Fatalf("unexpected primary clamp: %dx%d", w, h)
	}
	w2, h2 := ClampMinWindowSizeForBounds(1400, 900, mygo.Rectangle{X: 1950, Y: 20, Width: 1000, Height: 600}, true, displays)
	if w2 != 1280 || h2 != 680 {
		t.Fatalf("expected secondary display clamp 1280x680, got %dx%d", w2, h2)
	}

	// Detached saved coordinates center on primary display
	fitted, ok := FitStartupWindowBounds(mygo.Rectangle{X: -4000, Y: -2000, Width: 2400, Height: 1500}, true, displays)
	if !ok || fitted.Width != 1920 || fitted.Height != 1040 || fitted.X != 0 || fitted.Y != 0 {
		t.Fatalf("unexpected detached fit: ok=%v bounds=%+v", ok, fitted)
	}
	// Partially off-screen window gets clamped inside active display
	clamped, ok := FitStartupWindowBounds(mygo.Rectangle{X: 1600, Y: 900, Width: 800, Height: 600}, true, displays)
	if !ok || clamped.X+clamped.Width > 1920 || clamped.Y+clamped.Height > 1040 {
		t.Fatalf("unexpected partial clamp: ok=%v bounds=%+v", ok, clamped)
	}
	if _, ok := FitStartupWindowBounds(mygo.Rectangle{Width: 1200, Height: 800}, false, nil); ok {
		t.Fatal("expected ok=false when no displays provided")
	}

	// Helpers
	sc := placementWorkspaceToScreen(mygo.Rectangle{X: 10, Y: 20, Width: 800, Height: 600}, mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080}, mygo.Rectangle{X: 0, Y: 40, Width: 1920, Height: 1040}, false)
	if sc.Y != 60 {
		t.Fatalf("expected workspace->screen Y=60, got %d", sc.Y)
	}
	if !placementRestoresMaximized(3, 0) || !placementRestoresMaximized(2, 2) || placementRestoresMaximized(1, 0) {
		t.Fatal("unexpected placementRestoresMaximized behavior")
	}
	if len(AppIconPNG()) == 0 || len(DevAppIconPNG()) == 0 {
		t.Fatal("expected non-empty embedded app icons")
	}
	if pal := PaletteForOptions("midnight", true, 0); !pal.Dark {
		t.Fatal("expected dark palette")
	}
}

func TestShellArchitectureAndCodeGuards(t *testing.T) {
	catRaw, err := os.ReadFile(filepath.Join("..", "kit", "i18n", "catalogs", "en.json"))
	if err != nil {
		t.Fatalf("read en.json: %v", err)
	}
	var catalog map[string]string
	if err := json.Unmarshal(catRaw, &catalog); err != nil {
		t.Fatalf("parse en.json: %v", err)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	fset := token.NewFileSet()
	totalRawLOC := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		totalRawLOC += strings.Count(string(src), "\n")
		if len(src) > 0 && src[len(src)-1] != '\n' {
			totalRawLOC++
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			for _, forbidden := range []string{"agent_deck/internal/modules", "agent_deck/internal/workbench", "agent_deck/internal/drivers"} {
				if strings.HasPrefix(p, forbidden) {
					t.Errorf("%s imports forbidden package %q", name, p)
				}
			}
		}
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
					t.Errorf("%s:%d contains hardcoded CJK string literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			if strings.HasPrefix(val, "t_") && !strings.HasSuffix(val, "_") && !strings.ContainsAny(val, " \t\n{}") {
				if _, ok := catalog[val]; !ok {
					t.Errorf("%s:%d references unknown i18n key %q", name, fset.Position(lit.Pos()).Line, val)
				}
			}
			return true
		})
	}
	if totalRawLOC >= 2500 {
		t.Errorf("total non-test raw LOC under internal/shell is %d, must be < 2500", totalRawLOC)
	}
	t.Logf("shell production raw LOC across non-test files: %d (< 2500 OK)", totalRawLOC)
}

func TestRestoreBackupQuiescesClosesRestoresAndReopensHub(t *testing.T) {
	dir := t.TempDir()
	var (
		mu             sync.Mutex
		events         []string
		hubDuringClose *storage.Hub
		reopenedHub    *storage.Hub
		a              *App
	)
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	var failBefore atomicBoolForTest
	fHook := &fakeFeature{
		id:   host.ModuleGateway,
		meta: host.ModuleMeta{Group: host.GroupAgents},
		beforeRestoreFn: func(context.Context) error {
			record("before_restore")
			if a.Hub() == nil {
				t.Errorf("expected Hub to still be open during BeforeStorageRestore")
			}
			hubDuringClose = a.Hub()
			if failBefore.Load() {
				return errors.New("refuse restore while busy")
			}
			return nil
		},
		afterRestoreFn: func(h *storage.Hub) {
			record("after_restore")
			reopenedHub = h
		},
	}

	a = New(Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
		OnHubOpened: func(_ appcfg.DataLayout, _ *storage.Hub) {
			record("hub_opened")
		},
		OnHubClosing: func(_ appcfg.DataLayout) {
			record("hub_closing")
		},
	}, fHook)
	var uiMu sync.Mutex
	a.uiUpdateHook = func(fn func()) {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	}
	defer func() { _ = a.Shutdown() }()

	if a.Hub() == nil || a.Hub().Core == nil || a.Hub().KV == nil || a.Hub().Analytics == nil {
		t.Fatalf("expected full real storage hub (Core+KV+Analytics), got %+v", a.Hub())
	}

	restorePort, ok := host.LookupService[host.StorageRestorePort](a.Services())
	if !ok || restorePort == nil {
		t.Fatal("expected shell App to register host.StorageRestorePort")
	}

	// 1. 写入 V1 状态（Config + CoreDB + Pebble KV + DuckDB）
	a.UpdateConfig(func(c *appcfg.Config) {
		c.ThemePreset = "nord"
		c.IncludeWSL = false
	})
	a.SaveConfigAsync()
	if err := a.FlushConfigSave(); err != nil {
		t.Fatalf("FlushConfigSave V1: %v", err)
	}
	if err := a.Hub().Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:        "chg-v1",
		Timestamp: time.Now().UTC(),
		Category:  "agent_config",
		Action:    "save",
		Summary:   "v1 state",
	}, 100); err != nil {
		t.Fatalf("Core InsertChangeRecord V1: %v", err)
	}
	if err := a.Hub().KV.PutSync("restore_test", "k1", []byte("v1")); err != nil {
		t.Fatalf("KV PutSync V1: %v", err)
	}
	if err := a.Hub().Analytics.AppendGatewayLog(storage.GatewayLogRecord{
		Timestamp:    time.Now().UnixMilli(),
		AgentID:      "claude",
		RequestModel: "model-v1",
		StatusCode:   200,
		InputTokens:  100,
	}); err != nil {
		t.Fatalf("Analytics AppendGatewayLog V1: %v", err)
	}

	// 创建 V1 备份快照
	bk, err := a.Hub().CreateBackup("v1_snap")
	if err != nil {
		t.Fatalf("CreateBackup V1: %v", err)
	}

	// 2. 写入 V2 状态
	a.UpdateConfig(func(c *appcfg.Config) {
		c.ThemePreset = "dracula"
	})
	a.SaveConfigAsync()
	if err := a.FlushConfigSave(); err != nil {
		t.Fatalf("FlushConfigSave V2: %v", err)
	}
	if err := a.Hub().Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:        "chg-v2",
		Timestamp: time.Now().UTC(),
		Category:  "agent_config",
		Action:    "save",
		Summary:   "v2 state",
	}, 100); err != nil {
		t.Fatalf("Core InsertChangeRecord V2: %v", err)
	}
	if err := a.Hub().Analytics.AppendGatewayLog(storage.GatewayLogRecord{
		Timestamp:    time.Now().UnixMilli(),
		AgentID:      "codex",
		RequestModel: "model-v2",
		StatusCode:   200,
		InputTokens:  999,
	}); err != nil {
		t.Fatalf("Analytics AppendGatewayLog V2: %v", err)
	}

	// 3. 校验失败路径：损坏或不存在的备份路径不得触发 BeforeStorageRestore 或关闭 Hub
	oldHub := a.Hub()
	mu.Lock()
	events = nil
	mu.Unlock()
	if err := restorePort.RestoreBackup(filepath.Join(dir, "missing-backup"), "missing"); err == nil {
		t.Fatal("expected RestoreBackup to fail for nonexistent backup dir")
	}
	if a.Hub() != oldHub || len(events) != 0 {
		t.Fatalf("invalid backup must not touch running Hub or fire hooks: sameHub=%v events=%v", a.Hub() == oldHub, events)
	}

	// 4. 校验 BeforeStorageRestore 拒绝路径：不得关闭 Hub，并回调 AfterStorageRestore 恢复
	failBefore.Store(true)
	if err := restorePort.RestoreBackup(bk.DirPath, bk.ID); err == nil {
		t.Fatal("expected RestoreBackup to abort when BeforeStorageRestore returns error")
	}
	failBefore.Store(false)
	if a.Hub() != oldHub {
		t.Fatal("Hub must remain open when BeforeStorageRestore aborts")
	}
	wantAbortEvents := []string{"before_restore", "after_restore"}
	if !slices.Equal(events, wantAbortEvents) {
		t.Fatalf("abort hook events = %v, want %v", events, wantAbortEvents)
	}

	// 5. 执行正式备份还原，并监听 ConfigChangedEvent
	var cfgReason string
	uistore.Subscribe(a.Events(), func(ev host.ConfigChangedEvent) {
		cfgReason = ev.Reason
	})
	mu.Lock()
	events = nil
	mu.Unlock()
	reopenedHub = nil
	hubDuringClose = nil

	if err := restorePort.RestoreBackup(bk.DirPath, bk.ID); err != nil {
		t.Fatalf("RestoreBackup failed: %v", err)
	}

	// 验证严格生命周期顺序：BeforeStorageRestore -> OnHubClosing -> OnHubOpened -> AfterStorageRestore
	wantOrder := []string{"before_restore", "hub_closing", "hub_opened", "after_restore"}
	if !slices.Equal(events, wantOrder) {
		t.Fatalf("restore lifecycle order = %v, want %v", events, wantOrder)
	}
	if hubDuringClose != oldHub {
		t.Fatalf("BeforeStorageRestore saw hub=%p, want oldHub=%p", hubDuringClose, oldHub)
	}
	if a.Hub() == nil || a.Hub() == oldHub || reopenedHub != a.Hub() {
		t.Fatalf("expected new reopened hub passed to AfterStorageRestore: old=%p cur=%p after=%p", oldHub, a.Hub(), reopenedHub)
	}
	// 验证旧 Hub 确已关闭（不可再写入）
	if err := oldHub.KV.Put("restore_test", "after_close", []byte("fail")); err == nil {
		t.Fatal("expected old Hub Pebble KV to be closed after restore")
	}
	if err := oldHub.Analytics.AppendGatewayLog(storage.GatewayLogRecord{Timestamp: time.Now().UnixMilli(), StatusCode: 200}); err == nil {
		t.Fatal("expected old Hub DuckDB Analytics to be closed after restore")
	}

	// 验证 Config + CoreDB + DuckDB 精确回滚到 V1
	if a.Config().ThemePreset != "nord" || cfgReason != "backup_restore" {
		t.Fatalf("expected restored config ThemePreset=nord and ConfigChangedEvent(backup_restore), got preset=%q reason=%q", a.Config().ThemePreset, cfgReason)
	}
	recs, err := a.Hub().Core.ListChangeRecords(20)
	if err != nil {
		t.Fatalf("ListChangeRecords after restore: %v", err)
	}
	var hasV1, hasV2 bool
	for _, r := range recs {
		if r.ID == "chg-v1" {
			hasV1 = true
		}
		if r.ID == "chg-v2" {
			hasV2 = true
		}
	}
	if !hasV1 || hasV2 {
		t.Fatalf("CoreDB did not roll back cleanly to V1: hasV1=%v hasV2=%v recs=%+v", hasV1, hasV2, recs)
	}
	stats, err := a.Hub().Analytics.GatewayStats()
	if err != nil {
		t.Fatalf("GatewayStats after restore: %v", err)
	}
	if stats.TotalRequests != 1 || stats.TotalInputTokens != 100 {
		t.Fatalf("DuckDB did not roll back to V1: total=%d inputTokens=%d", stats.TotalRequests, stats.TotalInputTokens)
	}

	// 验证重开后的新 Hub（CoreDB + Pebble + DuckDB）完全可正常读写
	if err := a.Hub().Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:        "chg-v3",
		Timestamp: time.Now().UTC(),
		Category:  "agent_config",
		Action:    "save",
		Summary:   "post restore write",
	}, 100); err != nil {
		t.Fatalf("reopened CoreDB write failed: %v", err)
	}
	if err := a.Hub().KV.PutSync("restore_test", "post_restore", []byte("ok")); err != nil {
		t.Fatalf("reopened Pebble KV write failed: %v", err)
	}
	if got, found, err := a.Hub().KV.Get("restore_test", "post_restore"); err != nil || !found || string(got) != "ok" {
		t.Fatalf("reopened Pebble KV read mismatch: val=%q found=%v err=%v", string(got), found, err)
	}
	if err := a.Hub().Analytics.AppendGatewayLog(storage.GatewayLogRecord{
		Timestamp:    time.Now().UnixMilli(),
		AgentID:      "gemini",
		RequestModel: "model-v3",
		StatusCode:   200,
		InputTokens:  50,
	}); err != nil {
		t.Fatalf("reopened DuckDB write failed: %v", err)
	}
	statsAfter, err := a.Hub().Analytics.GatewayStats()
	if err != nil || statsAfter.TotalRequests != 2 || statsAfter.TotalInputTokens != 150 {
		t.Fatalf("reopened DuckDB stats mismatch: stats=%+v err=%v", statsAfter, err)
	}
}

type atomicBoolForTest struct {
	mu sync.Mutex
	v  bool
}

func (b *atomicBoolForTest) Store(v bool) {
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func (b *atomicBoolForTest) Load() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v
}

func TestShellNotifyDeduplicatesForegroundToastAndHonorsSilentBackground(t *testing.T) {
	// 1. Foreground: a single host.Notify produces exactly 1 Toast (bell kind, deduped by ID)
	a := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: true})
	defer a.Shutdown()
	clicked := 0
	spec := host.NotificationSpec{
		ID:          "term-alert-s1",
		Category:    "terminal",
		Title:       "Codex · Alert",
		Body:        "Task completed",
		Level:       "info",
		ToastKind:   "bell",
		ActionLabel: "View",
		Timeout:     4200 * time.Millisecond,
		Silent:      true,
		FlashFrame:  true,
		OnClick:     func() { clicked++ },
	}
	a.Notify(spec)
	if len(a.pendingToasts) != 1 {
		t.Fatalf("expected exactly 1 foreground toast, got %d", len(a.pendingToasts))
	}
	if got := a.pendingToasts[0]; got.ID != "term-alert-s1" || got.Kind != "bell" || got.Action != "View" {
		t.Fatalf("unexpected toast spec: %+v", got)
	}
	// Repeat notification for same session ID replaces toast in-place (still 1)
	spec.Body = "Updated body"
	a.Notify(spec)
	if len(a.pendingToasts) != 1 || a.pendingToasts[0].Description != "Updated body" {
		t.Fatalf("expected deduped toast replacement, got %+v", a.pendingToasts)
	}
	if a.pendingToasts[0].OnAction == nil {
		t.Fatal("expected OnAction wired on foreground toast")
	}
	a.pendingToasts[0].OnAction()
	if clicked != 1 {
		t.Fatalf("expected OnClick invoked once, got %d", clicked)
	}

	// 2. Background: exactly 1 desktop notification with Silent=true, 0 toasts
	a.pendingToasts = nil
	a.opts.DisableDesktop = false
	a.hidden.Store(true)
	a.cfg.NotifyDesktop = true
	var captured []mygo.NotificationOptions
	a.desktopNotifyHook = func(opts mygo.NotificationOptions, _ func()) {
		captured = append(captured, opts)
	}
	a.Notify(spec)
	if len(a.pendingToasts) != 0 {
		t.Fatalf("expected 0 in-app toasts when backgrounded, got %d", len(a.pendingToasts))
	}
	if len(captured) != 1 {
		t.Fatalf("expected exactly 1 background OS notification, got %d", len(captured))
	}
	if !captured[0].Silent || captured[0].ID != "agent-deck-term-alert-s1" {
		t.Fatalf("expected Silent=true and deduped ID on background OS notification, got %+v", captured[0])
	}
}

func TestRestoreOldestBackupAtMaxBackupsLimitPreservesTarget(t *testing.T) {
	dir := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dir})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	if err := layout.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	initCfg := appcfg.DefaultConfig()
	initCfg.ThemePreset = "nord"
	initCfg.IncludeWSL = false
	initCfg.Storage.MaxBackups = 2
	if err := appcfg.SaveAtomic(layout.ConfigFile, initCfg); err != nil {
		t.Fatalf("SaveAtomic initial config: %v", err)
	}

	a := New(Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	})
	var uiMu sync.Mutex
	a.uiUpdateHook = func(fn func()) {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	}
	defer func() { _ = a.Shutdown() }()

	if a.Hub() == nil || a.Hub().Core == nil {
		t.Fatalf("expected real storage hub with CoreDB, got %+v", a.Hub())
	}

	// 1. 写入 V1 状态并创建 B1
	if err := a.Hub().Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:        "chg-limit-v1",
		Timestamp: time.Now().UTC(),
		Category:  "agent_config",
		Action:    "save",
		Summary:   "v1 state",
	}, 100); err != nil {
		t.Fatalf("Core InsertChangeRecord V1: %v", err)
	}
	b1, err := a.Hub().CreateBackup("v1_oldest")
	if err != nil {
		t.Fatalf("CreateBackup B1: %v", err)
	}

	time.Sleep(25 * time.Millisecond)

	// 2. 写入 V2 状态并创建 B2（达到 MaxBackups = 2 上限）
	a.UpdateConfig(func(c *appcfg.Config) {
		c.ThemePreset = "dracula"
		c.Storage.MaxBackups = 2
	})
	a.SaveConfigAsync()
	if err := a.FlushConfigSave(); err != nil {
		t.Fatalf("FlushConfigSave V2: %v", err)
	}
	if err := a.Hub().Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:        "chg-limit-v2",
		Timestamp: time.Now().UTC(),
		Category:  "agent_config",
		Action:    "save",
		Summary:   "v2 state",
	}, 100); err != nil {
		t.Fatalf("Core InsertChangeRecord V2: %v", err)
	}
	if _, err := a.Hub().CreateBackup("v2_newer"); err != nil {
		t.Fatalf("CreateBackup B2: %v", err)
	}

	backupsBefore, err := storage.ListBackups(a.Layout().BackupsDir)
	if err != nil || len(backupsBefore) != 2 {
		t.Fatalf("expected 2 backups before restore, got len=%d err=%v", len(backupsBefore), err)
	}

	time.Sleep(25 * time.Millisecond)

	// 3. 写入 V3 状态
	a.UpdateConfig(func(c *appcfg.Config) {
		c.ThemePreset = "tokyo_night"
		c.Storage.MaxBackups = 2
	})
	a.SaveConfigAsync()
	if err := a.FlushConfigSave(); err != nil {
		t.Fatalf("FlushConfigSave V3: %v", err)
	}
	if err := a.Hub().Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:        "chg-limit-v3",
		Timestamp: time.Now().UTC(),
		Category:  "agent_config",
		Action:    "save",
		Summary:   "v3 state",
	}, 100); err != nil {
		t.Fatalf("Core InsertChangeRecord V3: %v", err)
	}

	// 4. 在达到 MaxBackups=2 上限时还原最旧备份 B1：必须成功、回滚到 V1、保留 B1 且保留 pre_restore_* 备份
	if err := a.RestoreBackup(b1.DirPath, b1.ID); err != nil {
		t.Fatalf("RestoreBackup(B1) at MaxBackups limit failed: %v", err)
	}
	if a.Config().ThemePreset != "nord" {
		t.Fatalf("expected ThemePreset rolled back to nord (V1), got %q", a.Config().ThemePreset)
	}
	recs, err := a.Hub().Core.ListChangeRecords(20)
	if err != nil {
		t.Fatalf("ListChangeRecords after restore: %v", err)
	}
	var hasV1, hasV2, hasV3 bool
	for _, r := range recs {
		switch r.ID {
		case "chg-limit-v1":
			hasV1 = true
		case "chg-limit-v2":
			hasV2 = true
		case "chg-limit-v3":
			hasV3 = true
		}
	}
	if !hasV1 || hasV2 || hasV3 {
		t.Fatalf("CoreDB did not roll back cleanly to V1: hasV1=%v hasV2=%v hasV3=%v recs=%+v", hasV1, hasV2, hasV3, recs)
	}

	// 验证目标备份 B1 未被裁剪删除且仍通过完整性校验
	if _, err := storage.VerifyBackup(b1.DirPath); err != nil {
		t.Fatalf("target oldest backup B1 was pruned or corrupted during restore: %v", err)
	}

	// 验证 pre_restore_* 备份同样完好存在并通过校验
	backupsAfter, err := storage.ListBackups(a.Layout().BackupsDir)
	if err != nil {
		t.Fatalf("ListBackups after restore: %v", err)
	}
	var preRestoreDir string
	for _, bk := range backupsAfter {
		if strings.HasPrefix(bk.Reason, "pre_restore_") {
			preRestoreDir = bk.DirPath
			break
		}
	}
	if preRestoreDir == "" {
		t.Fatalf("expected pre_restore_* backup preserved after restore, got backups=%+v", backupsAfter)
	}
	if _, err := storage.VerifyBackup(preRestoreDir); err != nil {
		t.Fatalf("pre_restore backup failed VerifyBackup: %v", err)
	}
}

func TestRenderSheetCentersConfirmAndPaletteModals(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	a := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: true}, fAgents)
	defer func() { _ = a.Shutdown() }()

	const winW, winH = 1280, 800
	tt := ui.NewTester(func() {
		a.View()
	}, winW, winH)

	// 1. 确认弹窗（mode=0）必须水平垂直居中于窗口正中，不得停留在左上角 (0,0)
	a.Confirm(host.ConfirmSpec{
		Title:        "Remove PATH Entry",
		Message:      `About to remove %ANDROID_HOME%\tools from machine PATH.`,
		Details:      `[machine] %ANDROID_HOME%\tools`,
		ConfirmLabel: "Backup & Remove",
		Danger:       true,
	})
	tt.Frame()

	rect, ok := tt.Find("Remove PATH Entry")
	if !ok {
		t.Fatal("expected confirm modal title to be rendered")
	}
	if rect.X < 350 || rect.X > 750 || rect.Y < 160 || rect.Y > 520 {
		t.Fatalf("expected confirm modal title centered in 1280x800 viewport, got rect=%+v", rect)
	}
	// 点击窗口正中应命中模态框内部（不关闭）；高危确认弹窗强锁遮罩，单击与快速双击背景蒙层均不关闭，点击取消关闭
	tt.ClickAt(ui.Point{X: winW / 2, Y: winH / 2})
	if !a.confirmModal.Open {
		t.Fatalf("clicking viewport center (%d,%d) unexpectedly closed centered confirm modal (title rect=%+v)", winW/2, winH/2, rect)
	}
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	tt.Advance(100 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	if !a.confirmModal.Open {
		t.Fatalf("danger confirm modal must stay open on backdrop single/double click (title rect=%+v)", rect)
	}
	if !tt.HasText(i18n.T("t_dialog_mask_no_close")) {
		t.Fatalf("expected strict no-close hint on danger confirm modal")
	}
	a.finishConfirmation(false)
	tt.Frame()

	// 普通确认弹窗（Danger=false）：单击背景蒙层仅抖动不关闭，350ms 内快速双击蒙层关闭
	a.Confirm(host.ConfirmSpec{
		Title:   "Switch Profile",
		Message: "Apply selected profile now?",
		Danger:  false,
	})
	tt.Frame()
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	if !a.confirmModal.Open {
		t.Fatal("single click on normal confirm backdrop must not close modal")
	}
	tt.Advance(120 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	tt.Frame()
	if a.confirmModal.Open {
		t.Fatal("quick double click on normal confirm backdrop should close modal")
	}

	// 2. 全局命令面板（mode=1）必须水平居中于顶部偏移处（Top=54）
	a.OpenCommandPalette()
	tt.Frame()
	tt.ClickAt(ui.Point{X: winW / 2, Y: 90})
	if !a.hubUI.PaletteOpen {
		t.Fatal("clicking top-center of viewport unexpectedly closed command palette")
	}
	tt.ClickAt(ui.Point{X: 20, Y: 20})
	if a.hubUI.PaletteOpen {
		t.Fatal("clicking top-left backdrop did not close command palette")
	}
}

type fakeTermDispatchPort struct {
	dispatched   []string
	validated    []string
	quakeToggled int
	valSummary   string
	valErr       error
}

func (f *fakeTermDispatchPort) DispatchTerminalCommandLine(raw string) error {
	f.dispatched = append(f.dispatched, raw)
	return nil
}
func (f *fakeTermDispatchPort) ValidateTerminalCommandLine(raw string) (string, error) {
	f.validated = append(f.validated, raw)
	return f.valSummary, f.valErr
}
func (f *fakeTermDispatchPort) ToggleQuakeTerminal()                { f.quakeToggled++ }
func (f *fakeTermDispatchPort) PasteIntoActiveTerminal(string) bool { return true }
func (f *fakeTermDispatchPort) RunInNewTerminal(string) bool        { return true }
func (f *fakeTermDispatchPort) ActiveTerminalCWD() string           { return "" }

func TestWindowControlPortPaletteLivePreviewAndCLIMode(t *testing.T) {
	var previewed, cancelled, executed int
	fTerm := &fakeFeature{
		id:   host.ModuleTerminal,
		meta: host.ModuleMeta{Group: host.GroupConnect, Label: "Terminal"},
		commands: []host.CommandAction{
			{
				ID:                  "theme:preview_demo",
				Category:            "action",
				Title:               "Preview Nord Theme",
				LanguageNeutralName: "Preview Nord Theme",
				Priority:            999,
				OnPreview:           func() { previewed++ },
				OnCancelPreview:     func() { cancelled++ },
				Execute:             func() { executed++ },
			},
		},
	}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fTerm)
	defer func() { _ = a.Shutdown() }()

	// 1. WindowControlPort registration & bounds clamping
	wc, ok := host.LookupService[host.WindowControlPort](a.Services())
	if !ok || wc == nil {
		t.Fatal("expected shell App to register host.WindowControlPort")
	}
	wc.SetTaskbarProgress(host.TaskbarProgressNormal, 50)
	wc.SetAlwaysOnTop(true)
	if !wc.IsAlwaysOnTop() {
		t.Fatal("expected IsAlwaysOnTop=true")
	}
	wc.ToggleFullScreen()
	if !wc.IsFullScreen() {
		t.Fatal("expected IsFullScreen=true")
	}
	wc.SetWindowOpacity(0.1)
	if wc.WindowOpacity() != 0.3 {
		t.Fatalf("expected opacity clamped to 0.3, got %v", wc.WindowOpacity())
	}
	wc.SetWindowOpacity(1.5)
	if wc.WindowOpacity() != 1.0 {
		t.Fatalf("expected opacity clamped to 1.0, got %v", wc.WindowOpacity())
	}
	if err := wc.UpdateJumpList([]host.JumpListTaskItem{{Title: "New Tab", Args: `term new-tab -p "PowerShell 7"`}}); err != nil {
		t.Fatalf("UpdateJumpList failed: %v", err)
	}
	if got := splitJumpArgs(`term new-tab -p "PowerShell 7"`); !slices.Equal(got, []string{"term", "new-tab", "-p", "PowerShell 7"}) {
		t.Fatalf("splitJumpArgs unexpected: %#v", got)
	}
	if wc.NativeWindowHandle() != 0 {
		t.Fatalf("expected 0 native handle in headless mode, got %d", wc.NativeWindowHandle())
	}

	// 2. HandleTerminalCLIArgs + new global commands
	td := &fakeTermDispatchPort{valSummary: "new-tab(dir=D:\\code) -> split-pane(V)"}
	host.RegisterService[host.TerminalCommandDispatchPort](a.Services(), td)
	a.HandleTerminalCLIArgs(`nt -d D:\code ; sp -V`)
	if len(td.dispatched) != 1 || td.dispatched[0] != `nt -d D:\code ; sp -V` {
		t.Fatalf("HandleTerminalCLIArgs did not dispatch: %#v", td.dispatched)
	}
	all := a.CollectCommandPaletteItems()
	var ids []string
	for _, it := range all {
		ids = append(ids, it.ID)
	}
	for _, need := range []string{"act:always_on_top", "act:fullscreen", "act:quake", "act:restore_closed"} {
		if !slices.Contains(ids, need) {
			t.Fatalf("missing palette action %q in %v", need, ids)
		}
	}

	// 3. Action Live Preview & Escape rollback
	tt := ui.NewTester(func() { a.View() }, 1280, 800)
	a.OpenCommandPalette()
	a.SetPaletteQuery("Preview Nord Theme")
	tt.Frame()
	if previewed != 1 || cancelled != 0 {
		t.Fatalf("expected live preview triggered once, got previewed=%d cancelled=%d", previewed, cancelled)
	}
	if !a.Overlays().HandleEscape() || a.hubUI.PaletteOpen {
		t.Fatal("expected Escape to close command palette")
	}
	if cancelled != 1 {
		t.Fatalf("expected Escape rollback to call OnCancelPreview once, got %d", cancelled)
	}

	// 4. Executing previewed item keeps changes without rollback
	a.OpenCommandPalette()
	a.SetPaletteQuery("Preview Nord Theme")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if executed != 1 || cancelled != 1 {
		t.Fatalf("expected Execute without extra cancel, got executed=%d cancelled=%d", executed, cancelled)
	}

	// 5. ">" inline terminal CLI mode validation & dispatch
	a.OpenCommandPalette()
	a.SetPaletteQuery(`> nt -d D:\code ; sp -V`)
	tt.Frame()
	if len(td.validated) == 0 || td.validated[len(td.validated)-1] != `nt -d D:\code ; sp -V` {
		t.Fatalf("expected CLI validation in '>' mode, got %#v", td.validated)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(td.dispatched) != 2 || td.dispatched[1] != `nt -d D:\code ; sp -V` {
		t.Fatalf("expected Enter in '>' mode to dispatch CLI command, got %#v", td.dispatched)
	}
}

type smartIdleFeature struct {
	fakeFeature
	needTick bool
}

func (f *smartIdleFeature) NeedsUITick(_ time.Time, _ uint64) bool { return f.needTick }

type countingCommandFeature struct {
	fakeFeature
	cmdCalls int
}

func (f *countingCommandFeature) Commands() []host.CommandAction {
	f.cmdCalls++
	return f.fakeFeature.Commands()
}

func TestZeroWakeupIdleTrayTicksPreloadedConfigAndPaletteCache(t *testing.T) {
	// 1. Pre-loaded InitialLayout + InitialConfig reuse skips redundant disk config load
	dir := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dir})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	preCfg := appcfg.DefaultConfig()
	preCfg.ThemePreset = "celadon"
	preCfg.IncludeWSL = false
	aPre := New(Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		InitialLayout:        &layout,
		InitialConfig:        &preCfg,
	})
	defer func() { _ = aPre.Shutdown() }()
	if aPre.Config().ThemePreset != "celadon" || aPre.Layout().Root != layout.Root || !aPre.Writable() {
		t.Fatalf("expected InitialLayout/InitialConfig reused: preset=%q root=%q writable=%v", aPre.Config().ThemePreset, aPre.Layout().Root, aPre.Writable())
	}

	// 2. Zero-wakeup idle / tray background ticks
	sf := &smartIdleFeature{
		fakeFeature: fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}},
	}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, sf)
	defer func() { _ = a.Shutdown() }()
	if a.EnvironmentCount() != len(a.Environments()) || a.EnvironmentCount() == 0 {
		t.Fatalf("EnvironmentCount=%d vs len(Environments)=%d", a.EnvironmentCount(), len(a.Environments()))
	}

	uiCalls := 0
	a.uiUpdateHook = func(fn func()) { uiCalls++; fn() }
	now := time.Now()

	// Visible + idle: ticks 1..9 trigger 0 UpdateUI calls and 0 OnTick calls
	a.setVisible(true)
	for tick := 1; tick <= 9; tick++ {
		a.handleBackgroundTick(now, tick)
	}
	if uiCalls != 0 || sf.tickCount != 0 {
		t.Fatalf("visible idle ticks 1..9 expected 0 uiCalls / 0 ticks, got uiCalls=%d ticks=%d", uiCalls, sf.tickCount)
	}
	// Tick 10 runs silent awake check without UpdateUI repaint
	a.handleBackgroundTick(now, 10)
	if uiCalls != 0 || sf.tickCount != 0 {
		t.Fatalf("visible idle tick 10 expected 0 uiCalls, got uiCalls=%d ticks=%d", uiCalls, sf.tickCount)
	}

	// Hidden in tray with active needTick: runs OnTick silently WITHOUT calling UpdateUI (0 GPU repaints!)
	sf.needTick = true
	a.setVisible(false)
	a.handleBackgroundTick(now, 11)
	if uiCalls != 0 || sf.tickCount != 1 {
		t.Fatalf("hidden tray active tick expected 0 uiCalls and 1 silent OnTick, got uiCalls=%d ticks=%d", uiCalls, sf.tickCount)
	}

	// Visible with active needTick: invokes UpdateUI + OnTick
	a.setVisible(true)
	a.handleBackgroundTick(now, 12)
	if uiCalls != 1 || sf.tickCount != 2 {
		t.Fatalf("visible active tick expected 1 uiCall and 2 total ticks, got uiCalls=%d ticks=%d", uiCalls, sf.tickCount)
	}

	// 3. CommandPaletteCache avoids re-collecting commands across repeated frames
	cf := &countingCommandFeature{
		fakeFeature: fakeFeature{
			id:       host.ModuleGateway,
			meta:     host.ModuleMeta{Group: host.GroupAgents, Label: "Gateway"},
			commands: []host.CommandAction{{ID: "gw:test", Category: "action", Title: "Gateway Action", Priority: 50}},
		},
	}
	_ = a.RegisterFeature(cf)
	tt := ui.NewTester(func() { a.View() }, 1280, 800)
	a.OpenCommandPalette()
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if cf.cmdCalls != 1 {
		t.Fatalf("expected CommandPaletteCache to collect commands once across 3 identical frames, got %d", cf.cmdCalls)
	}
	a.OpenCommandPalette()
	tt.Frame()
	if cf.cmdCalls != 2 {
		t.Fatalf("expected reopening palette to invalidate cache and re-collect once, got %d", cf.cmdCalls)
	}
}

func TestActiveWorkCannotBypassQuitViaRetryOrDiscard(t *testing.T) {
	feature := &fakeFeature{id: host.ModuleCleaner, meta: host.ModuleMeta{Group: host.GroupTools}, quitBlocker: &host.QuitBlocker{WaitOnly: true, Reason: "busy"}}
	app := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: true}, feature)
	defer app.Shutdown()
	quit := make(chan struct{}, 1)
	app.quitRequestFn = func() { quit <- struct{}{} }
	app.uiUpdateHook = func(fn func()) { fn() }
	app.quitBlockersBypass = true
	app.requestSavedQuit(true)
	if app.quitApproved || !app.quitModal.Open || !host.HasWaitOnlyBlocker(app.quitModal.Blockers) {
		t.Fatal("retry bypassed active work")
	}
	app.discardAndQuit()
	if app.quitApproved || app.quitDiscard {
		t.Fatal("discard bypassed active work")
	}
	select {
	case <-quit:
		t.Fatal("quit requested during active work")
	default:
	}
	feature.quitBlocker = nil
	app.requestSavedQuit(true)
	select {
	case <-quit:
	case <-time.After(2 * time.Second):
		t.Fatal("quit should succeed after work completes")
	}
}

func TestClosedOverlaysAndBatchUIAndChromeZeroRebuild(t *testing.T) {
	f := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, f)
	defer func() { _ = a.Shutdown() }()

	// Register a closed overlay with SkipRenderWhenClosed == false (matches all 71 module overlays).
	closedOpen := false
	closedRenderCount := 0
	a.Overlays().Register(host.OverlaySpec{
		ID:     "test_closed_module_overlay",
		Kind:   uistore.OverlayModal,
		Order:  35,
		IsOpen: func() bool { return closedOpen },
		Render: func(p uikit.Palette) {
			closedRenderCount++
			ui.Box().Key("test-closed-ov").Style(uikit.SizeAttr(10, 10))
		},
	})

	// Queue a toast before initial View() mount to verify zero signal-write-in-body warnings.
	a.Toast(host.ToastSpec{ID: "pre-mount-toast", Title: "Ready", Kind: "info"})

	tt := ui.NewTester(func() { a.View() }, 1280, 800)
	tt.Frame()
	if closedRenderCount != 0 {
		t.Fatalf("closed overlay with SkipRenderWhenClosed=false must not render when closed; got %d", closedRenderCount)
	}

	// Multiple BumpUI calls while closed must keep closed overlay render count at 0.
	uikit.BumpUI()
	tt.Frame()
	uikit.BumpUI()
	tt.Frame()
	if closedRenderCount != 0 {
		t.Fatalf("closed overlay must stay at 0 renders across BumpUI; got %d", closedRenderCount)
	}

	// Opening the overlay renders it once; subsequent unrelated BumpUI must NOT remount it.
	closedOpen = true
	uikit.BumpUI()
	tt.Frame()
	if closedRenderCount != 1 {
		t.Fatalf("expected 1 render when opened, got %d", closedRenderCount)
	}
	uikit.BumpUI()
	tt.Frame()
	if closedRenderCount != 1 {
		t.Fatalf("open overlay shell must not remount on unrelated BumpUI; got %d", closedRenderCount)
	}

	// BatchUI coalesces nested BumpUI calls into a single UIRev increment.
	before := uikit.UIRev().Peek()
	uikit.BatchUI(func() {
		uikit.BumpUI()
		uikit.BumpUI()
		uikit.BatchUI(func() {
			uikit.BumpUI()
		})
	})
	if got := uikit.UIRev().Peek() - before; got != 1 {
		t.Fatalf("expected BatchUI to coalesce 3 nested BumpUI calls into 1 increment, got %d", got)
	}
}

func TestTopBarButtonsClickableWithToastViewportMounted(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	fSettings := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Settings", Hidden: true}}
	fWS := &fakeFeature{id: host.ModuleCodeWorkspace, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Workspace", Hidden: true}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents, fSettings, fWS)
	defer func() { _ = a.Shutdown() }()

	wsPort := &fakeWorkspacePort{width: 260}
	host.RegisterService[host.CodeWorkspacePort](a.Services(), wsPort)
	a.SetSidebarMode("workspace")
	a.cfg.SidebarCollapsed = false

	mounted := ui.NewSignal(true)
	defer mounted.Set(false)
	tt := ui.NewTester(func() { ui.Show(mounted.Get, a.View) }, 1280, 800)
	tt.Frame()

	// Helper to locate a button by its visible text and click its center.
	clickText := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("could not find %q in top bar", label)
		}
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt.Frame()
	}

	// 1) In workspace mode with shell_toasts mounted (0 active toasts), clicking Console switches mode.
	clickText(i18n.T("t_codews_mode_console"))
	if a.cfg.SidebarMode != "console" {
		t.Fatalf("clicking Console button in workspace mode did not switch mode: got %q (likely blocked by top layer)", a.cfg.SidebarMode)
	}

	// 2) Even while a toast is actively displayed at bottom-right, TopBar buttons remain clickable.
	a.Toast(host.ToastSpec{ID: "topbar-toast-check", Title: "Notice", Description: "Bottom-right toast", Kind: "info"})
	tt.Frame()

	clickText(i18n.T("t_nav_action_settings"))
	if a.ActiveModule() != host.ModuleSettings {
		t.Fatalf("clicking Settings button with active toast failed: active=%q", a.ActiveModule())
	}

	// 3) Clicking Workspace switches back from console mode.
	clickText(i18n.T("t_codews_mode_workbench"))
	if a.cfg.SidebarMode != "workspace" {
		t.Fatalf("clicking Workspace button in console mode did not switch mode: got %q", a.cfg.SidebarMode)
	}

	// 4) Sidebar toggle button in TopBar is clickable.
	wasCollapsed := a.cfg.SidebarCollapsed
	clickText(i18n.T("t_nav_topbar_collapse_sidebar"))
	if a.cfg.SidebarCollapsed == wasCollapsed {
		t.Fatalf("clicking sidebar collapse button in TopBar did not toggle collapsed state")
	}
}

func TestShellDialogPlaysEnterAndExitAnimations(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents)
	defer func() { _ = a.Shutdown() }()

	mounted := ui.NewSignal(true)
	defer mounted.Set(false)
	tt := ui.NewTester(func() { ui.Show(mounted.Get, a.View) }, 1280, 800)
	tt.Frame()
	for tt.Animating() {
		tt.Advance(50 * time.Millisecond)
	}

	// 1) Opening Confirm dialog triggers GPU Enter animation (BackdropMotion + ModalMotion).
	a.Confirm(host.ConfirmSpec{
		Title:        "Confirm Motion Check",
		Message:      "Verify dialog enter and exit animations",
		ConfirmLabel: "Confirm",
	})
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected shell confirm dialog to animate on enter (tt.Animating() == false)")
	}
	for tt.Animating() {
		tt.Advance(50 * time.Millisecond)
	}

	// 2) Closing Confirm dialog triggers GPU Exit animation before layer removal.
	a.finishConfirmation(false)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected shell confirm dialog to animate on exit (tt.Animating() == false)")
	}
	for tt.Animating() {
		tt.Advance(50 * time.Millisecond)
	}
}

func TestScopedModuleOverlayOpensInstantlyWithAnimationsAndZeroCrosstalk(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents)
	defer func() { _ = a.Shutdown() }()

	var modRev, unrelatedRev uikit.Rev
	open := false
	renderCalls := 0
	a.Overlays().Register(host.OverlaySpec{
		ID:     "test_scoped_mod_dialog",
		Kind:   uistore.OverlayModal,
		Order:  30,
		IsOpen: func() bool { return open },
		Render: func(p uikit.Palette) {
			renderCalls++
			ui.Show(func() bool {
				modRev.Track()
				return open
			}, func() {
				ui.Overlay(func() {
					ui.Box().Key("scoped-mod-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(30), uikit.BackdropMotion)
					ui.Column().Key("scoped-mod-panel").Selectable().Style(s.Position(s.Absolute), s.Left(100), s.Top(80), s.Width(400), s.Height(240), s.ZIndex(31), uikit.ModalMotion).Modal().Role(ui.RoleDialog).Label("Scoped Dialog").Children(func() {
						ui.Text("Scoped Dialog Title")
					})
				})
			})
		},
	})

	mounted := ui.NewSignal(true)
	defer mounted.Set(false)
	tt := ui.NewTester(func() { ui.Show(mounted.Get, a.View) }, 1280, 800)
	tt.Frame()
	for tt.Animating() {
		tt.Advance(50 * time.Millisecond)
	}
	if renderCalls != 0 {
		t.Fatalf("closed scoped overlay must not render; got %d", renderCalls)
	}

	// Unrelated scoped Rev bump while closed must not mount overlay or rebuild nodes.
	beforeUIRev := uikit.UIRev().Peek()
	beforeMade := tt.Stats().Made
	unrelatedRev.Bump()
	tt.Frame()
	if renderCalls != 0 || tt.Stats().Made != beforeMade {
		t.Fatalf("unrelated scoped Rev caused crosstalk: renderCalls=%d deltaMade=%d", renderCalls, tt.Stats().Made-beforeMade)
	}

	// Opening via ONLY modRev.Action (simulating agents.OpenAgentEditor) must open on the VERY FIRST frame
	// WITHOUT bumping global UIRev, and must immediately play GPU Enter animation.
	modRev.Action(func() { open = true })()
	if uikit.UIRev().Peek() != beforeUIRev {
		t.Fatalf("scoped modal open unexpectedly bumped global UIRev")
	}
	tt.Frame()
	if _, ok := tt.Find("Scoped Dialog Title"); !ok {
		t.Fatal("scoped module dialog failed to open on the first frame after scoped Rev bump")
	}
	if !tt.Animating() {
		t.Fatal("scoped module dialog failed to start GPU Enter animation on open")
	}
	for tt.Animating() {
		tt.Advance(50 * time.Millisecond)
	}

	// Closing via ONLY modRev.Action must immediately start GPU Exit animation and cleanly unmount.
	modRev.Action(func() { open = false })()
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("scoped module dialog failed to start GPU Exit animation on close")
	}
	for tt.Animating() {
		tt.Advance(50 * time.Millisecond)
	}
	if _, ok := tt.Find("Scoped Dialog Title"); ok {
		t.Fatal("scoped module dialog remained mounted after exit animation finished")
	}
}

func TestConsoleSidebarHoverNoRebuildAndClickReliableOnBadgeTick(t *testing.T) {
	badgeVal := "1"
	loadingVal := false
	fAgents := &fakeFeature{
		id: host.ModuleAgents,
		meta: host.ModuleMeta{
			Group: host.GroupAgents,
			Label: "Agents",
			Badge: func() string { return badgeVal },
			Loading: func() bool { return loadingVal },
		},
	}
	fTerminal := &fakeFeature{
		id: host.ModuleTerminal,
		meta: host.ModuleMeta{
			Group: host.GroupTools,
			Label: "Terminal",
		},
	}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents, fTerminal)
	defer func() { _ = a.Shutdown() }()
	a.SetSidebarMode("console")
	a.cfg.SidebarCollapsed = false

	mounted := ui.NewSignal(true)
	defer mounted.Set(false)
	tt := ui.NewTester(func() { ui.Show(mounted.Get, a.View) }, 1280, 800)
	tt.Frame()

	// Hover the Terminal sidebar item
	termRect, ok := tt.Find("Terminal")
	if !ok {
		t.Fatal("expected Terminal sidebar item")
	}
	tt.MoveTo(termRect.Center())
	tt.Frame()

	// Press pointer down on Terminal, then fire a background badge/loading update on Agents BEFORE releasing
	tt.Press(termRect.Center(), 0)
	badgeVal = "2"
	loadingVal = true
	uikit.BumpChrome()
	tt.Frame()
	// Release pointer on Terminal: because the nav button was NOT destroyed/rebuilt, the click MUST succeed!
	tt.Release(termRect.Center())
	tt.Frame()
	if a.ActiveModule() != host.ModuleTerminal {
		t.Fatalf("expected click on hovered console nav item to survive background badge tick, active=%q", a.ActiveModule())
	}

	// Verify further badge ticks while hovering do not rebuild the sidebar button tree (only tiny badge node)
	agentsRect, ok := tt.Find("Agents")
	if !ok {
		t.Fatal("expected Agents sidebar item")
	}
	tt.MoveTo(agentsRect.Center())
	tt.Frame()
	beforeMade := tt.Stats().Made
	loadingVal = false
	badgeVal = "3"
	uikit.BumpChrome()
	tt.Frame()
	// Only the tiny trailing badge (box + text = 2 nodes) should be made, NOT the entire sidebar (~30+ nodes).
	if delta := tt.Stats().Made - beforeMade; delta > 6 {
		t.Fatalf("expected fine-grained sidebar badge update (<=6 nodes), got Made delta=%d", delta)
	}
}

func TestFocusedEditorZoomAdjustsEditorFontWithoutChangingUIScale(t *testing.T) {
	ui.TakeTurn(t)
	edState := &editor.State{Buffer: editor.NewBuffer("package main\nfunc main() {}\n")}
	fEditor := &fakeFeature{
		id: host.ModuleAgents,
		meta: host.ModuleMeta{
			Group: host.GroupAgents,
			Label: "EditorHost",
		},
		render: func(p uikit.Palette) {
			uikit.AttachEditorFont(edState, p, 0)
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				editor.View(edState).Key("shell-focused-editor").Style(s.Grow(1), s.Width(s.Fill))
			})
		},
	}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fEditor)
	defer func() { _ = a.Shutdown() }()
	a.SetSidebarMode("console")
	a.cfg.SidebarCollapsed = false

	mounted := ui.NewSignal(true)
	defer mounted.Set(false)
	tt := ui.NewTester(func() { ui.Show(mounted.Get, a.View) }, 1280, 800)
	defer tt.Close()
	tt.Frame()

	edRect, ok := tt.Find("Code editor")
	if !ok {
		t.Fatal("expected mounted editor view")
	}
	tt.ClickAt(edRect.Center())
	tt.Frame()
	if !edState.Focused() {
		t.Fatal("expected editor focused after clicking editor area")
	}

	// 1. Focused in editor: Ctrl+= / Ctrl+Shift+= / Ctrl+- / Ctrl+0 resize ONLY editor text, NEVER global UIScale.
	tt.KeyPress(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.cfg.EffectiveUIScale() != appcfg.DefaultUIScale {
		t.Fatalf("focused editor Ctrl+= must not change global UIScale, got %d", a.cfg.EffectiveUIScale())
	}
	if a.cfg.EffectiveEditorFontSize() != 14 || edState.Font.Size != 14 || !edState.Focused() {
		t.Fatalf("after editor Ctrl+=: cfg=%d font=%v focused=%v", a.cfg.EffectiveEditorFontSize(), edState.Font.Size, edState.Focused())
	}

	tt.KeyPress(ui.Cmd|ui.Shift, ui.KeyEqual)
	tt.Frame()
	if a.cfg.EffectiveUIScale() != appcfg.DefaultUIScale || a.cfg.EffectiveEditorFontSize() != 15 || edState.Font.Size != 15 {
		t.Fatalf("after editor Ctrl+Shift+=: scale=%d cfg=%d font=%v", a.cfg.EffectiveUIScale(), a.cfg.EffectiveEditorFontSize(), edState.Font.Size)
	}

	tt.KeyPress(ui.Cmd, ui.KeyMinus)
	tt.Frame()
	if a.cfg.EffectiveEditorFontSize() != 14 || edState.Font.Size != 14 {
		t.Fatalf("after editor Ctrl+-: cfg=%d font=%v", a.cfg.EffectiveEditorFontSize(), edState.Font.Size)
	}

	tt.KeyPress(ui.Cmd, ui.Key0)
	tt.Frame()
	if a.cfg.EffectiveEditorFontSize() != appcfg.DefaultEditorFontSize || edState.Font.Size != float32(appcfg.DefaultEditorFontSize) {
		t.Fatalf("after editor Ctrl+0: cfg=%d font=%v", a.cfg.EffectiveEditorFontSize(), edState.Font.Size)
	}

	// Even when already at MaxEditorFontSize, Ctrl+= in focused editor must not bleed into global UIScale.
	uikit.SetEditorFontSize(appcfg.MaxEditorFontSize)
	a.cfg.EditorFontSize = appcfg.MaxEditorFontSize
	tt.Frame()
	tt.KeyPress(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.cfg.EffectiveUIScale() != appcfg.DefaultUIScale {
		t.Fatalf("editor Ctrl+= at ceiling leaked into global UIScale: got %d", a.cfg.EffectiveUIScale())
	}

	// 2. Blur editor (click sidebar nav item) -> Ctrl+= now adjusts global UIScale, leaving EditorFontSize unchanged.
	navRect, ok := tt.Find("EditorHost")
	if !ok {
		t.Fatal("expected EditorHost sidebar item")
	}
	tt.ClickAt(navRect.Center())
	tt.Frame()
	if edState.Focused() {
		t.Fatal("expected editor blurred after clicking sidebar nav item")
	}

	tt.KeyPress(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.cfg.EffectiveUIScale() != appcfg.DefaultUIScale+5 {
		t.Fatalf("unfocused Ctrl+= should adjust global UIScale to %d, got %d", appcfg.DefaultUIScale+5, a.cfg.EffectiveUIScale())
	}
	if a.cfg.EffectiveEditorFontSize() != appcfg.MaxEditorFontSize {
		t.Fatalf("unfocused Ctrl+= must not change EditorFontSize, got %d", a.cfg.EffectiveEditorFontSize())
	}
}

func TestShellViewHasNoUntrackedLayoutSignalReads(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents)
	defer func() { _ = a.Shutdown() }()

	tt := ui.NewTester(a.View, 1280, 800)
	t.Cleanup(tt.Close)
	tt.Frame()
	for _, msg := range tt.Untracked() {
		if strings.Contains(msg, "shell/layout.go") {
			t.Fatalf("unexpected untracked signal read in shell/layout.go: %s", msg)
		}
	}
	pal := uikit.PaletteFor(true)
	pal.FontScale = a.cfg.EffectiveFontScale()
	if got := a.themeFor(pal).FontSize; got != pal.FS(12) {
		t.Fatalf("expected shell ui.Theme FontSize = %v (matching menus/controls), got %v", pal.FS(12), got)
	}
}

func TestConfirmModalBackdropRetriggerConfirmsOnSecondClick(t *testing.T) {
	confirmed, cancelled := 0, 0
	dangerMode := true
	var triggerBtn ui.Element
	var app *App

	f := &fakeFeature{
		id:   host.ModuleCodeWorkspace,
		meta: host.ModuleMeta{Group: host.GroupTools, Label: "Workspace"},
		render: func(p uikit.Palette) {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).Children(func() {
				triggerBtn = ui.ButtonBase().Key("layer-close-x").Style(
					s.Position(s.Absolute), s.Left(80), s.Top(80), s.Width(24), s.Height(24),
				).Label("CloseLayerX")
				triggerBtn.OnClick(func() {
					app.Confirm(host.ConfirmSpec{
						Title:         "Close Layer?",
						Message:       "Layer has 2 tabs",
						ConfirmLabel:  "Close",
						Danger:        dangerMode,
						RetriggerRect: triggerBtn.Bounds(),
						RetriggerKey:  "close_layer:host-1",
						OnConfirm:     func() { confirmed++ },
						OnCancel:      func() { cancelled++ },
					})
				})
			})
		},
	}
	app = New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, f)
	defer func() { _ = app.Shutdown() }()
	app.activeModule = host.ModuleCodeWorkspace

	tt := ui.NewTester(app.View, 1280, 800)
	t.Cleanup(tt.Close)
	tt.Frame()

	btnRect, ok := tt.Find("CloseLayerX")
	if !ok {
		t.Fatal("expected trigger close button in view")
	}

	// 1. Danger confirm: clicking the original × position MUST NOT pierce backdrop or execute confirm.
	tt.ClickAt(btnRect.Center())
	tt.Frame()
	if !app.confirmModal.Open || confirmed != 0 || cancelled != 0 {
		t.Fatalf("expected danger confirm modal open after first click, open=%v confirmed=%d cancelled=%d", app.confirmModal.Open, confirmed, cancelled)
	}
	tt.ClickAt(btnRect.Center())
	tt.Advance(100 * time.Millisecond)
	tt.ClickAt(btnRect.Center())
	tt.Frame()
	if !app.confirmModal.Open || confirmed != 0 || cancelled != 0 {
		t.Fatalf("danger confirm must never pierce backdrop via RetriggerRect, open=%v confirmed=%d cancelled=%d", app.confirmModal.Open, confirmed, cancelled)
	}
	// Clicking elsewhere on danger backdrop also stays open; Escape cancels cleanly.
	tt.ClickAt(ui.Point{X: 30, Y: 760})
	tt.Advance(100 * time.Millisecond)
	tt.ClickAt(ui.Point{X: 30, Y: 760})
	tt.Frame()
	if !app.confirmModal.Open || confirmed != 0 || cancelled != 0 {
		t.Fatalf("expected danger backdrop clicks to stay open, open=%v confirmed=%d cancelled=%d", app.confirmModal.Open, confirmed, cancelled)
	}
	app.Overlays().HandleEscape()
	tt.Frame()
	if app.confirmModal.Open || confirmed != 0 || cancelled != 1 {
		t.Fatalf("expected Escape to cancel danger confirm modal, open=%v confirmed=%d cancelled=%d", app.confirmModal.Open, confirmed, cancelled)
	}

	// 2. Non-danger confirm: RetriggerRect hotspot and RetriggerKey deduplication still confirm on second click.
	dangerMode = false
	tt.ClickAt(btnRect.Center())
	tt.Frame()
	if !app.confirmModal.Open {
		t.Fatal("expected non-danger confirm modal open")
	}
	tt.ClickAt(btnRect.Center())
	tt.Frame()
	if app.confirmModal.Open || confirmed != 1 || cancelled != 1 {
		t.Fatalf("expected non-danger hotspot second click to confirm, open=%v confirmed=%d cancelled=%d", app.confirmModal.Open, confirmed, cancelled)
	}
	tt.ClickAt(btnRect.Center())
	tt.Frame()
	app.Confirm(host.ConfirmSpec{
		Title:        "Close Layer?",
		Danger:       false,
		RetriggerKey: "close_layer:host-1",
		OnConfirm:    func() { confirmed++ },
		OnCancel:     func() { cancelled++ },
	})
	if app.confirmModal.Open || confirmed != 2 || cancelled != 1 {
		t.Fatalf("expected same RetriggerKey on non-danger confirm to confirm active modal, open=%v confirmed=%d cancelled=%d", app.confirmModal.Open, confirmed, cancelled)
	}
}

func TestShutdownDropsLateConcurrentUpdateUI(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	app := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: true}, fAgents)
	if err := app.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	var ran atomic.Int64
	var wg sync.WaitGroup
	var rev uikit.Rev
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				app.UpdateUI(func() {
					ran.Add(1)
					rev.Bump()
				})
			}
		}()
	}
	wg.Wait()
	if got := ran.Load(); got != 0 {
		t.Fatalf("expected UpdateUI callbacks dropped after Shutdown, executed %d", got)
	}
}

func TestHandleWindowDroppedFilesAndOpenPathsArg(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	app := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: true}, fAgents)
	defer func() { _ = app.Shutdown() }()

	wsPort := &fakeWorkspacePort{width: 260}
	host.RegisterService[host.CodeWorkspacePort](app.Services(), wsPort)

	// 1. Window drop switches to workspace mode and forwards paths
	app.SetSidebarMode("console")
	app.HandleWindowDroppedFiles([]string{`D:\tmp\a.go`, `D:\tmp\b.go`})
	if app.Config().NormalizedSidebarMode() != "workspace" {
		t.Fatalf("expected window drop to switch sidebar mode to workspace")
	}
	if len(wsPort.droppedPaths) != 2 || wsPort.droppedPaths[0] != `D:\tmp\a.go` {
		t.Fatalf("expected window drop forwarded to CodeWorkspacePort, got %+v", wsPort.droppedPaths)
	}

	// 2. Blocking modal guards window-level fallback drop
	wsPort.droppedPaths = nil
	app.Confirm(host.ConfirmSpec{Title: "Blocking"})
	app.HandleWindowDroppedFiles([]string{`D:\tmp\blocked.go`})
	if len(wsPort.droppedPaths) != 0 {
		t.Fatalf("expected blocking modal to guard window-level drop, got %+v", wsPort.droppedPaths)
	}
	app.finishConfirmation(false)

	// 3. HandleOpenPathsArg routes single path:line:col to JumpToLocation, multi-path to HandleDroppedPaths
	app.HandleOpenPathsArg([]string{`D:\tmp\foo.go:42:5`})
	if wsPort.jumpedPath != `D:\tmp\foo.go` || wsPort.jumpedLine != 42 || wsPort.jumpedCol != 5 {
		t.Fatalf("expected path:line:col jump, got %q:%d:%d", wsPort.jumpedPath, wsPort.jumpedLine, wsPort.jumpedCol)
	}
	app.HandleOpenPathsArg([]string{`D:\tmp\one.go`, `D:\tmp\two.go`})
	if len(wsPort.droppedPaths) != 2 || wsPort.droppedPaths[1] != `D:\tmp\two.go` {
		t.Fatalf("expected multi-path open forwarded to HandleDroppedPaths, got %+v", wsPort.droppedPaths)
	}
}

type fakeCompareDropPort struct {
	dropped []string
}

func (f *fakeCompareDropPort) OpenCompare(host.CompareRoutePayload) {}
func (f *fakeCompareDropPort) SetPendingLeft(string, string)        {}
func (f *fakeCompareDropPort) PendingLeft() (string, string)        { return "", "" }
func (f *fakeCompareDropPort) HandleDroppedPaths(paths []string)    { f.dropped = append([]string(nil), paths...) }

func TestHandleWindowDroppedFilesRoutesToCompareStudioWhenActive(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	fCmp := &fakeFeature{id: host.ModuleCompare, meta: host.ModuleMeta{Group: host.GroupConnect}}
	app := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: true}, fAgents, fCmp)
	defer func() { _ = app.Shutdown() }()

	wsPort := &fakeWorkspacePort{width: 260}
	cmpPort := &fakeCompareDropPort{}
	host.RegisterService[host.CodeWorkspacePort](app.Services(), wsPort)
	host.RegisterService[host.ComparePort](app.Services(), cmpPort)

	app.SetSidebarMode("console")
	app.Navigate(host.ModuleCompare, nil)
	app.HandleWindowDroppedFiles([]string{`D:\dir_a`, `D:\dir_b`})
	if len(cmpPort.dropped) != 2 || cmpPort.dropped[0] != `D:\dir_a` {
		t.Fatalf("expected drop routed to ComparePort when ModuleCompare active, got %+v", cmpPort.dropped)
	}
	if len(wsPort.droppedPaths) != 0 {
		t.Fatalf("expected CodeWorkspacePort not hijacked when ModuleCompare active, got %+v", wsPort.droppedPaths)
 }
 app.SetSidebarMode("workspace")
 app.HandleWindowDroppedFiles([]string{"workspace.go"})
 if len(wsPort.droppedPaths)!=1||wsPort.droppedPaths[0]!="workspace.go"||len(cmpPort.dropped)!=2{t.Fatalf("workspace drop incorrectly routed: workspace=%v compare=%v",wsPort.droppedPaths,cmpPort.dropped)}
}

type stubFocusWindow struct {
	minimized   bool
	alwaysOnTop bool
	handle      uintptr
	ops         []string
}

func (w *stubFocusWindow) IsMinimized() bool { return w.minimized }
func (w *stubFocusWindow) Restore()          { w.minimized = false; w.ops = append(w.ops, "restore") }
func (w *stubFocusWindow) Show()             { w.ops = append(w.ops, "show") }
func (w *stubFocusWindow) SetAlwaysOnTop(on bool) {
	w.alwaysOnTop = on
	if on {
		w.ops = append(w.ops, "top:true")
	} else {
		w.ops = append(w.ops, "top:false")
	}
}
func (w *stubFocusWindow) Focus()                { w.ops = append(w.ops, "focus") }
func (w *stubFocusWindow) NativeHandle() uintptr { return w.handle }

func TestAlwaysOnTopTrayMenuAndShowAndFocusPreservesPinState(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	app := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "zh-Hans"}, fAgents)
	defer func() { _ = app.Shutdown() }()

	win := &stubFocusWindow{minimized: true, handle: 0xABCD}
	app.testWin = win
	app.raiseHook = func(hwnd uintptr, pinned bool) {
		if pinned {
			win.ops = append(win.ops, fmt.Sprintf("raise:%x:true", hwnd))
		} else {
			win.ops = append(win.ops, fmt.Sprintf("raise:%x:false", hwnd))
		}
	}

	// 1. Unpinned ShowAndFocus restores before Show, transiently raises topmost->notopmost, and focuses.
	app.ShowAndFocus()
	wantUnpinned := []string{"restore", "show", "top:true", "top:false", "focus", "raise:abcd:false"}
	if !slices.Equal(win.ops, wantUnpinned) {
		t.Fatalf("unpinned ShowAndFocus ops = %v, want %v", win.ops, wantUnpinned)
	}
	if app.IsAlwaysOnTop() || win.alwaysOnTop {
		t.Fatalf("expected alwaysOnTop=false after unpinned ShowAndFocus, got app=%v win=%v", app.IsAlwaysOnTop(), win.alwaysOnTop)
	}

	// 2. Tray menu places checkbox right below t_nav_tray_open and ignores mygo pre-toggling item.Checked.
	items := app.buildTrayMenuItems()
	if len(items) < 2 || items[0].Label != i18n.T("t_nav_tray_open") {
		t.Fatalf("unexpected first tray menu item: %+v", items)
	}
	pinItem := items[1]
	if pinItem.Label != i18n.T("t_term_act_always_on_top") || pinItem.Type != mygo.MenuItemCheckbox || pinItem.Checked {
		t.Fatalf("expected unchecked checkbox %q at index 1, got %+v", i18n.T("t_term_act_always_on_top"), pinItem)
	}

	win.ops = nil
	win.minimized = true
	// Simulate mygo toggling item.Checked BEFORE calling Click.
	pinItem.Checked = true
	pinItem.Click(pinItem, nil)

	if !app.IsAlwaysOnTop() || !win.alwaysOnTop {
		t.Fatalf("expected tray checkbox click to enable AlwaysOnTop, got app=%v win=%v", app.IsAlwaysOnTop(), win.alwaysOnTop)
	}
	wantPinned := []string{"restore", "show", "top:true", "focus", "raise:abcd:true"}
	if !slices.Equal(win.ops, wantPinned) {
		t.Fatalf("enabling AlwaysOnTop ops = %v, want %v", win.ops, wantPinned)
	}
	if refreshed := app.buildTrayMenuItems(); !refreshed[1].Checked {
		t.Fatal("expected refreshed tray menu checkbox Checked=true")
	}

	// 3. Subsequent ShowAndFocus while pinned MUST preserve AlwaysOnTop=true.
	win.ops = nil
	app.ShowAndFocus()
	wantPinnedShow := []string{"show", "top:true", "focus", "raise:abcd:true"}
	if !slices.Equal(win.ops, wantPinnedShow) || !app.IsAlwaysOnTop() || !win.alwaysOnTop {
		t.Fatalf("pinned ShowAndFocus did not preserve AlwaysOnTop: ops=%v app=%v win=%v", win.ops, app.IsAlwaysOnTop(), win.alwaysOnTop)
	}

	// 4. Toggling off clears AlwaysOnTop on window and tray menu without re-showing.
	win.ops = nil
	nextItems := app.buildTrayMenuItems()
	nextItems[1].Checked = false // Simulate mygo pre-toggle on uncheck
	nextItems[1].Click(nextItems[1], nil)
	if app.IsAlwaysOnTop() || win.alwaysOnTop {
		t.Fatalf("expected AlwaysOnTop=false after unchecking, got app=%v win=%v", app.IsAlwaysOnTop(), win.alwaysOnTop)
	}
	if !slices.Equal(win.ops, []string{"top:false"}) {
		t.Fatalf("disabling AlwaysOnTop ops = %v, want [top:false]", win.ops)
	}
	if refreshed := app.buildTrayMenuItems(); refreshed[1].Checked {
		t.Fatal("expected refreshed tray menu checkbox Checked=false")
	}
}

type stubBootstrapNetProbe struct {
	checked chan struct{}
}

func (p *stubBootstrapNetProbe) AgentProbeResults() map[string]host.NetProbeInfo { return nil }
func (p *stubBootstrapNetProbe) Summary() (int, int, int)                        { return 0, 0, 0 }
func (p *stubBootstrapNetProbe) EnsureChecked() {
	select {
	case p.checked <- struct{}{}:
	default:
	}
}

func TestEarlyShowAndFocusBeforeRevealInitialWindowStillBootstrapsTray(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents}}
	app := New(Options{DataDir: t.TempDir(), DisableDesktop: true, DisableTrayAndHotKey: false, LanguageOverride: "zh-Hans"}, fAgents)
	defer func() { _ = app.Shutdown() }()

	win := &stubFocusWindow{handle: 0x1357}
	app.testWin = win
	app.raiseHook = func(uintptr, bool) {}
	app.uiUpdateHook = func(fn func()) { fn() }
	app.lastScanAt = time.Now()
	app.initialScanDelay = 5 * time.Millisecond
	app.cfg.EnableTray = true
	app.cfg.CloseToTray = true

	netProbe := &stubBootstrapNetProbe{checked: make(chan struct{}, 1)}
	host.RegisterService[host.NetworkProbePort](app.services, netProbe)

	var trayCreates int
	var trayLive atomic.Bool
	trayLive.Store(true)
	app.trayCreateHook = func(id string) bool {
		trayCreates++
		return id == "agent-deck-main"
	}
	app.trayVerifyHook = func(string) bool {
		return trayLive.Load()
	}

	// Simulate second instance waking primary BEFORE OnReadyToShow calls RevealInitialWindow.
	app.ShowAndFocus()
	if !app.revealed || app.initialBootstrapped {
		t.Fatalf("after early ShowAndFocus expected revealed=true initialBootstrapped=false, got revealed=%v bootstrapped=%v", app.revealed, app.initialBootstrapped)
	}
	if trayCreates != 0 {
		t.Fatalf("ShowAndFocus should not have bootstrapped tray yet, got %d", trayCreates)
	}

	// Subsequent RevealInitialWindow MUST still run tray sync and startup bootstrap hooks.
	app.RevealInitialWindow()
	if !app.initialBootstrapped {
		t.Fatal("expected initialBootstrapped=true after RevealInitialWindow")
	}
	if trayCreates != 1 {
		t.Fatalf("expected RevealInitialWindow to execute tray bootstrap once, got %d", trayCreates)
	}
	if !app.CanKeepAliveInTray() {
		t.Fatal("expected CanKeepAliveInTray() == true when tray registration verified")
	}

	select {
	case <-netProbe.checked:
	case <-time.After(time.Second):
		t.Fatal("expected RevealInitialWindow delayed startup hook to run even after early ShowAndFocus")
	}

	// Calling RevealInitialWindow again must be idempotent.
	app.RevealInitialWindow()
	if trayCreates != 1 {
		t.Fatalf("expected second RevealInitialWindow to be no-op, got trayCreates=%d", trayCreates)
	}

	// If Explorer drops/rejects the tray icon later, CanKeepAliveInTray MUST return false so closing exits cleanly.
	trayLive.Store(false)
	if app.CanKeepAliveInTray() {
		t.Fatal("expected CanKeepAliveInTray() == false when tray verification reports icon absent")
	}
}
