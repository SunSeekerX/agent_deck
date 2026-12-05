package shell

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	"github.com/egoist/mygo/ui"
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
func (f *fakeFeature) Render(c *ui.Context, p uikit.Palette) {
	f.renderCount++
	ui.Column(c.Key("fake-" + string(f.id))).Fill().Children(func() { ui.Text(c, string(f.id)).TextColor(p.Text) })
}
func (f *fakeFeature) RegisterOverlays(stack *host.OverlayStack) {
	stack.Register(host.OverlaySpec{
		ID: "fake_ov_" + string(f.id), Kind: uistore.OverlayModal, Order: 30, SkipRenderWhenClosed: true,
		IsOpen:   func() bool { return f.overlayOpen },
		OnEscape: func() bool { f.overlayOpen = false; return true },
		Render: func(c *ui.Context, p uikit.Palette) {
			f.overlayRendered++
			ui.Box(c.Key("fake-ov-box-"+string(f.id))).Size(10, 10)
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
	termOnly       bool
}

func (w *fakeWorkspacePort) IsWorkspaceMode() bool { return true }
func (w *fakeWorkspacePort) JumpToLocation(p string, l, c int) {
	w.jumpedPath, w.jumpedLine, w.jumpedCol = p, l, c
}
func (w *fakeWorkspacePort) OpenQuickOpen() {}
func (w *fakeWorkspacePort) RenderSidebar(c *ui.Context, p uikit.Palette) {
	w.sidebarRenders++
	ui.Text(c, "workspace-tree").TextColor(p.NavText)
}
func (w *fakeWorkspacePort) SidebarWidth() float32            { return w.width }
func (w *fakeWorkspacePort) SetSidebarWidth(v float32)        { w.width = v }
func (w *fakeWorkspacePort) IsTerminalOnlyLayout() bool       { return w.termOnly }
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
func (t *fakeTerminalPort) ActiveAgentID() string               { return "claude" }
func (t *fakeTerminalPort) PasteToActive(string) error          { return nil }
func (t *fakeTerminalPort) HasFocusedTerminal(*ui.Context) bool { return t.focused }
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
		ui.NewTester(func(c *ui.Context) { a.View(c) }, 1280, 800).Frame()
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
	tt := ui.NewTester(func(c *ui.Context) {
		a.View(c)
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
	// 点击窗口正中应命中模态框内部（不关闭），点击左上角背景蒙层应关闭模态框
	tt.ClickAt(winW/2, winH/2)
	if !a.confirmModal.Open {
		t.Fatalf("clicking viewport center (%d,%d) unexpectedly closed centered confirm modal (title rect=%+v)", winW/2, winH/2, rect)
	}
	tt.ClickAt(20, 20)
	if a.confirmModal.Open {
		t.Fatalf("clicking top-left backdrop (20,20) did not close confirm modal; panel may be stuck at top-left (title rect=%+v)", rect)
	}

	// 2. 全局命令面板（mode=1）必须水平居中于顶部偏移处（Top=54）
	a.OpenCommandPalette()
	tt.Frame()
	tt.ClickAt(winW/2, 90)
	if !a.hubUI.PaletteOpen {
		t.Fatal("clicking top-center of viewport unexpectedly closed command palette")
	}
	tt.ClickAt(20, 20)
	if a.hubUI.PaletteOpen {
		t.Fatal("clicking top-left backdrop did not close command palette")
	}
}
