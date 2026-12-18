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
	"strings"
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
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubHostContext struct {
	mu           sync.Mutex
	uiMu         sync.Mutex
	demo         bool
	disableDesk  bool
	writable     bool
	active       host.ModuleID
	query        string
	locale       string
	cfg          appcfg.Config
	dataDir      string
	snapDir      string
	cfgPath      string
	overlays     *host.OverlayStack
	events       *uistore.EventBus
	services     *host.ServiceStore
	saveCoord    *host.SaveCoordinator
	envs         []envscan.Environment
	toasts       []host.ToastSpec
	notifs       []host.NotificationSpec
	navigations  []host.ModuleID
	navPayloads  []any
	sidebarModes []string
	copied       []string
	saveCfgCnt   int
	focusCnt     int
	editorPort   host.EditorPort
	updateUI     func(func())
}

func TestCommandLaunchPlanPreservesSelectedCMD(t *testing.T) {
	h := newStubHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.ws.Profiles = []termkit.Profile{{ID: "test-cmd", Program: "cmd.exe", Kind: "windows", IsDefault: true}}
	req, ctx, err := m.PrepareCommandLaunch(host.TerminalLaunchRequest{Command: `codex -p "{{prompt}}"`, Env: envscan.Environment{ID: "windows", Kind: envscan.KindWindows}})
	if err != nil {
		t.Fatal(err)
	}
	if ctx.ShellFamily != "cmd" || !req.ExactProfile || req.ProfileID != "test-cmd" {
		t.Fatalf("unexpected plan: %+v %+v", req, ctx)
	}
	req.Command = `echo "$env:X $(whoami)"`
	sess, err := m.OpenEmbeddedTerminal(req)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Profile.ID != "test-cmd" {
		t.Fatalf("changed profile after binding: %s", sess.Profile.ID)
	}
	h.cfg.TerminalProfile = "cmd"
	m.ws.Profiles = []termkit.Profile{{ID: "default-ps", Program: "powershell.exe", IsDefault: true}, {ID: "external-cmd", Program: "cmd.exe"}}
	_, ctx, err = m.PrepareCommandLaunch(host.TerminalLaunchRequest{Command: "echo value", Env: envscan.Environment{ID: "windows", Kind: envscan.KindWindows}})
	if err != nil || ctx.ProfileID != "external-cmd" {
		t.Fatalf("external shell preference lost: %+v %v", ctx, err)
	}
}

var _ host.HostContext = (*stubHostContext)(nil)

func newStubHost(demo bool) *stubHostContext {
	return &stubHostContext{
		demo:        demo,
		disableDesk: true,
		writable:    true,
		active:      host.ModuleTerminal,
		locale:      "zh-Hans",
		cfg:         appcfg.DefaultConfig(),
		overlays:    &host.OverlayStack{},
		events:      uistore.NewEventBus(),
		services:    host.NewServiceStore(),
		saveCoord:   host.NewSaveCoordinator(),
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: `C:\Users\demo`},
		},
	}
}

func (h *stubHostContext) ActiveModule() host.ModuleID { return h.active }
func (h *stubHostContext) Navigate(id host.ModuleID, payload any) {
	h.active = id
	h.navigations = append(h.navigations, id)
	h.navPayloads = append(h.navPayloads, payload)
}
func (h *stubHostContext) SetSidebarMode(mode string) {
	h.sidebarModes = append(h.sidebarModes, mode)
}
func (h *stubHostContext) Confirm(_ host.ConfirmSpec)       {}
func (h *stubHostContext) OpenFileLock(_ host.FileLockSpec) {}
func (h *stubHostContext) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *stubHostContext) Notify(spec host.NotificationSpec) {
	h.mu.Lock()
	h.notifs = append(h.notifs, spec)
	h.mu.Unlock()
}
func (h *stubHostContext) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubHostContext) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	if h.updateUI != nil {
		h.updateUI(fn)
		return
	}
	h.uiMu.Lock()
	defer h.uiMu.Unlock()
	fn()
}
func (h *stubHostContext) Config() appcfg.Config { return h.cfg }
func (h *stubHostContext) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubHostContext) SaveConfigAsync()                  { h.saveCfgCnt++ }
func (h *stubHostContext) Layout() appcfg.DataLayout         { return appcfg.DataLayout{} }
func (h *stubHostContext) DataDir() string                   { return h.dataDir }
func (h *stubHostContext) SnapDir() string                   { return h.snapDir }
func (h *stubHostContext) ConfigPath() string                { return h.cfgPath }
func (h *stubHostContext) Hub() *storage.Hub                 { return nil }
func (h *stubHostContext) Writable() bool                    { return h.writable }
func (h *stubHostContext) IsDemo() bool                      { return h.demo }
func (h *stubHostContext) IsDev() bool                       { return false }
func (h *stubHostContext) DisableDesktop() bool              { return h.disableDesk }
func (h *stubHostContext) IsRTL() bool                       { return i18n.IsRTL(h.locale) }
func (h *stubHostContext) IsCJK() bool                       { return i18n.IsCJK(h.locale) }
func (h *stubHostContext) EffectiveLocale() string           { return h.locale }
func (h *stubHostContext) StartedAt() time.Time              { return time.Unix(0, 0) }
func (h *stubHostContext) Query() string                     { return h.query }
func (h *stubHostContext) SetQuery(q string)                 { h.query = q }
func (h *stubHostContext) Window() *mygo.Window              { return nil }
func (h *stubHostContext) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubHostContext) Events() *uistore.EventBus         { return h.events }
func (h *stubHostContext) Services() *host.ServiceStore      { return h.services }
func (h *stubHostContext) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubHostContext) Terminal() host.TerminalPort       { return nil }
func (h *stubHostContext) Editor() host.EditorPort           { return h.editorPort }
func (h *stubHostContext) CopyToClipboard(text string)       { h.copied = append(h.copied, text) }
func (h *stubHostContext) Environments() []envscan.Environment {
	return h.envs
}
func (h *stubHostContext) RefreshAll()                        {}
func (h *stubHostContext) RecordChange(_ appcfg.ChangeRecord) {}
func (h *stubHostContext) RefreshChangeLogs()                 {}
func (h *stubHostContext) ShowAndFocus()                      { h.focusCnt++ }
func (h *stubHostContext) RequestQuitForRelaunch()            {}

type stubCommandGuidePort struct {
	open        bool
	toggleCount int
	openedAgent string
}

func (p *stubCommandGuidePort) OpenDrawer(agentID string)     { p.open = true; p.openedAgent = agentID }
func (p *stubCommandGuidePort) ToggleDrawer()                 { p.open = !p.open; p.toggleCount++ }
func (p *stubCommandGuidePort) IsDrawerOpen() bool            { return p.open }
func (p *stubCommandGuidePort) OpenAgentGuide(agentID string) { p.openedAgent = agentID }

type stubCodeWorkspacePort struct {
	workspaceMode   bool
	focusResult     bool
	focusedSessions []string
	jumps           []struct {
		path string
		line int
		col  int
	}
}

func (p *stubCodeWorkspacePort) IsWorkspaceMode() bool { return p.workspaceMode }
func (p *stubCodeWorkspacePort) HandleDroppedPaths(_ []string) {}
func (p *stubCodeWorkspacePort) JumpToLocation(path string, line, col int) {
	p.jumps = append(p.jumps, struct {
		path string
		line int
		col  int
	}{path: path, line: line, col: col})
}
func (p *stubCodeWorkspacePort) FocusTerminalSession(sessionID string) bool {
	p.focusedSessions = append(p.focusedSessions, sessionID)
	return p.focusResult
}
func (p *stubCodeWorkspacePort) OpenQuickOpen()                {}
func (p *stubCodeWorkspacePort) RenderSidebar(_ uikit.Palette) {}
func (p *stubCodeWorkspacePort) SidebarWidth() float32         { return 280 }
func (p *stubCodeWorkspacePort) SetSidebarWidth(_ float32)     {}
func (p *stubCodeWorkspacePort) IsTerminalOnlyLayout() bool    { return false }
func (p *stubCodeWorkspacePort) SetProjectTerminalMode(bool)   {}

type stubEditorPort struct {
	opened []host.EditorOpenRequest
}

func (p *stubEditorPort) OpenFile(req host.EditorOpenRequest) error {
	p.opened = append(p.opened, req)
	return nil
}
func (p *stubEditorPort) OpenAgentConfig(_ string, _ int) error { return nil }

func newIsolatedTerminalModule(t *testing.T, demo bool) (*Module, *stubHostContext) {
	t.Helper()
	tmp := t.TempDir()
	h := newStubHost(demo)
	h.dataDir = tmp
	h.cfgPath = filepath.Join(tmp, "config", "config.toml")
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())
	return mod, h
}

func drainTerminalIO(t *testing.T, mod *Module, queue <-chan func()) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for len(mod.ws.PendingIO) > 0 {
		select {
		case fn := <-queue:
			fn()
		case <-deadline:
			t.Fatal("terminal IO did not finish")
		}
	}
}

func TestTerminalModuleContractServicesEventsAndPorts(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	if mod.ID() != host.ModuleTerminal {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleTerminal)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleTerminal || meta.Group != host.GroupConnect || meta.Icon == nil {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if meta.Badge == nil || meta.Badge() == "" {
		t.Fatalf("expected non-empty badge in demo mode")
	}
	if meta.AccentDot == nil || !meta.AccentDot() {
		t.Fatalf("expected AccentDot true when demo sessions/services exist")
	}

	// 1. Verify TerminalControlPort & TerminalPort registered in ServiceStore
	ctrlPort, ok := host.UseService[host.TerminalControlPort](h)
	if !ok || ctrlPort == nil {
		t.Fatal("expected TerminalControlPort registered via ProvideService")
	}
	termPort, ok := host.UseService[host.TerminalPort](h)
	if !ok || termPort == nil {
		t.Fatal("expected TerminalPort registered via ProvideService")
	}

	// 2. Verify SaveQueues registered both participants
	if _, ok := h.SaveQueues().Get(saveParticipantWorkspaces); !ok {
		t.Fatal("expected terminal_workspaces participant registered in SaveCoordinator")
	}
	if _, ok := h.SaveQueues().Get(saveParticipantArchives); !ok {
		t.Fatal("expected terminal_archives participant registered in SaveCoordinator")
	}

	// 3. Verify ActiveAgentID detection (including agy -> antigravity)
	sess := mod.activeTerminalSession()
	if sess == nil {
		t.Fatal("expected active demo session")
	}
	sess.AgentID = "agy"
	if got := ctrlPort.ActiveAgentID(); got != "antigravity" {
		t.Fatalf("ActiveAgentID(agy) = %q, want antigravity", got)
	}
	sess.AgentID = "claude"
	if got := ctrlPort.ActiveAgentID(); got != "claude" {
		t.Fatalf("ActiveAgentID(claude) = %q, want claude", got)
	}

	// 4. Verify PasteToActive & EventBus TerminalPasteRequestEvent
	beforeLines := len(sess.activePane().DemoLines)
	if err := ctrlPort.PasteToActive("/compact"); err != nil {
		t.Fatalf("PasteToActive failed: %v", err)
	}
	if len(sess.activePane().DemoLines) != beforeLines+1 {
		t.Fatalf("expected pasted line appended to demo pane")
	}
	uistore.Publish(h.Events(), host.TerminalPasteRequestEvent{Text: "/review"})
	if len(sess.activePane().DemoLines) != beforeLines+2 {
		t.Fatalf("expected TerminalPasteRequestEvent pasted into active pane")
	}

	// 5. Verify OpenLocalTerminalTab & horizontal/vertical split
	origCount := len(mod.ws.Sessions)
	if err := ctrlPort.OpenLocalTerminalTab(host.TerminalLaunchRequest{
		Title: "Local Tab",
		Env:   h.envs[0],
	}, ""); err != nil {
		t.Fatalf("OpenLocalTerminalTab failed: %v", err)
	}
	if len(mod.ws.Sessions) != origCount+1 {
		t.Fatalf("expected new session opened, got %d want %d", len(mod.ws.Sessions), origCount+1)
	}
	if err := ctrlPort.OpenLocalTerminalTab(host.TerminalLaunchRequest{Env: h.envs[0]}, "horizontal"); err != nil {
		t.Fatalf("OpenLocalTerminalTab horizontal split failed: %v", err)
	}
	if cur := mod.activeTerminalSession(); cur == nil || cur.paneCount() < 2 {
		t.Fatalf("expected horizontal split pane count >= 2")
	}

	// 6. Verify RouteReceiver.OnNavigate shortcuts
	mod.OnNavigate("appearance")
	if !mod.ws.Appearance.Open {
		t.Fatal("OnNavigate(appearance) did not open appearance drawer")
	}
	mod.ws.Appearance.Open = false
	mod.OnNavigate("batch")
	if !mod.ws.TaskModal.Open || !mod.ws.TaskModal.BatchMode {
		t.Fatal("OnNavigate(batch) did not open batch task modal")
	}
	mod.ws.TaskModal.Open = false
	mod.OnNavigate("grid")
	if !mod.ws.GridMode {
		t.Fatal("OnNavigate(grid) did not toggle grid mode")
	}
	mod.OnNavigate("services")
	if !mod.ws.ServiceDrawerOpen {
		t.Fatal("OnNavigate(services) did not open service drawer")
	}

	// 7. Verify CommandProvider includes base commands + dynamic attention command
	for _, s := range mod.ws.Sessions {
		if s != nil {
			s.NeedsAttention = false
		}
	}
	baseCmds := mod.Commands()
	if len(baseCmds) < 5 {
		t.Fatalf("expected >= 5 base commands, got %d", len(baseCmds))
	}
	sess.NeedsAttention = true
	attnCmds := mod.Commands()
	if len(attnCmds) != len(baseCmds)+1 {
		t.Fatalf("expected attention command appended, got %d want %d", len(attnCmds), len(baseCmds)+1)
	}

	// 8. Verify CommandGuidePort vs EventBus fallback
	var guideEvents []host.OpenCommandGuideDrawerEvent
	unsubGuide := uistore.Subscribe(h.Events(), func(ev host.OpenCommandGuideDrawerEvent) {
		guideEvents = append(guideEvents, ev)
	})
	defer unsubGuide()
	mod.toggleCommandGuideDrawer()
	if len(guideEvents) != 1 {
		t.Fatalf("expected OpenCommandGuideDrawerEvent published when CommandGuidePort absent, got %d", len(guideEvents))
	}
	cgStub := &stubCommandGuidePort{}
	host.ProvideService[host.CommandGuidePort](h, cgStub)
	mod.toggleCommandGuideDrawer()
	if !cgStub.IsDrawerOpen() || cgStub.toggleCount != 1 {
		t.Fatalf("expected CommandGuidePort.ToggleDrawer invoked")
	}

	// 9. Verify EventBus fallback to clipboard when no active session & unsubscribe on Shutdown
	mod.closeAllTerminals()
	h.copied = nil
	uistore.Publish(h.Events(), host.TerminalPasteRequestEvent{Text: "/plan"})
	if len(h.copied) != 1 || h.copied[0] != "/plan" {
		t.Fatalf("expected fallback clipboard copy of /plan, got %v", h.copied)
	}
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown err: %v", err)
	}
	h.copied = nil
	uistore.Publish(h.Events(), host.TerminalPasteRequestEvent{Text: "/after-shutdown"})
	if len(h.copied) != 0 {
		t.Fatalf("expected TerminalPasteRequestEvent ignored after Shutdown, got %v", h.copied)
	}
}

func TestTerminalLinkRoutingViaCodeWorkspaceAndEditorPorts(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	queue := make(chan func(), 16)
	h.updateUI = func(fn func()) { queue <- fn }

	existingFile := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(existingFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pane := &terminalPane{Spec: termkit.LaunchSpec{DisplayDir: filepath.Dir(existingFile)}}

	// Route through CodeWorkspacePort.JumpToLocation when workspace mode is active
	cwStub := &stubCodeWorkspacePort{workspaceMode: true}
	host.ProvideService[host.CodeWorkspacePort](h, cwStub)
	if !mod.handleTerminalLinkOpen(pane, "main.go:42:7") {
		t.Fatal("expected file link handled")
	}
	drainTerminalIO(t, mod, queue)
	if len(cwStub.jumps) != 1 || cwStub.jumps[0].line != 42 || cwStub.jumps[0].col != 7 {
		t.Fatalf("expected CodeWorkspacePort.JumpToLocation(42,7), got %+v", cwStub.jumps)
	}

	// Fallback to EditorPort if CodeWorkspacePort is replaced by nil-safe lookup
	edStub := &stubEditorPort{}
	h.editorPort = edStub
	if !mod.isWorkspaceMode() {
		t.Fatal("expected workspace mode active")
	}
	if err := h.Editor().OpenFile(host.EditorOpenRequest{Path: existingFile, Line: 10, Column: 2}); err != nil {
		t.Fatal(err)
	}
	if len(edStub.opened) != 1 || edStub.opened[0].Line != 10 {
		t.Fatalf("expected EditorPort.OpenFile called, got %+v", edStub.opened)
	}
}

func TestTerminalOverlaysZOrderAndEscapeChain(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.OpenTerminalAppearanceDrawer(0)
	mod.ws.Appearance.ImportModalOpen = true
	mod.ws.TaskModal.Open = true
	mod.ws.TaskModal.Launching = true
	mod.ws.ProjectModal.Open = true
	mod.ws.ServiceModal.Open = true
	mod.ws.ArchiveViewModal.Open = true
	mod.ws.LocalParity.DangerConfirm.Open = true

	if !h.Overlays().HasBlockingModal() || !h.Overlays().HasOpenDrawer() {
		t.Fatal("expected both blocking modal and drawer open")
	}
	if top := h.Overlays().TopOpenID(); top != "terminal.danger_confirm_modal" {
		t.Fatalf("TopOpenID = %q, want terminal.danger_confirm_modal", top)
	}

	// Escape unwinds modals in strict reverse Order: 46 -> 42 -> 41 -> 40 -> 38 (blocked by Launching!)
	for _, wantClosed := range []struct {
		id    string
		check func() bool
	}{
		{"terminal.danger_confirm_modal", func() bool { return mod.ws.LocalParity.DangerConfirm.Open }},
		{"terminal.archive_modal", func() bool { return mod.ws.ArchiveViewModal.Open }},
		{"terminal.service_modal", func() bool { return mod.ws.ServiceModal.Open }},
		{"terminal.project_modal", func() bool { return mod.ws.ProjectModal.Open }},
	} {
		if !h.Overlays().HandleEscape() || wantClosed.check() {
			t.Fatalf("expected Escape to close %s", wantClosed.id)
		}
	}

	// Task modal with Launching=true consumes Escape without closing
	if !h.Overlays().HandleEscape() || !mod.ws.TaskModal.Open {
		t.Fatal("expected launching TaskModal to consume Escape without closing")
	}
	mod.ws.TaskModal.Launching = false
	if !h.Overlays().HandleEscape() || mod.ws.TaskModal.Open {
		t.Fatal("expected idle TaskModal to close on Escape")
	}
	if !h.Overlays().HandleEscape() || mod.ws.Appearance.ImportModalOpen {
		t.Fatal("expected ImportModal to close on Escape")
	}
	if h.Overlays().HasBlockingModal() {
		t.Fatal("expected no blocking modal remaining")
	}
	if !h.Overlays().HandleEscape() || mod.ws.Appearance.Open {
		t.Fatal("expected Appearance drawer to close on final Escape")
	}
}

func TestTerminalAutoStartServicesGuardIdempotent(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	workDir := t.TempDir()
	mod.ws.Workspaces = []termkit.ProjectWorkspace{
		{
			ID:         "proj-auto",
			Name:       "AutoProject",
			WindowsDir: workDir,
			Services: []termkit.ServiceSpec{
				{ID: "svc-auto", Name: "API", Command: "echo api", ProfileID: "win:pwsh", AutoStart: true},
				{ID: "svc-manual", Name: "Worker", Command: "echo worker", ProfileID: "win:pwsh", AutoStart: false},
			},
		},
	}

	// Headless / DisableDesktop mode must NOT trigger autostart
	mod.triggerAutoStartServicesOnce()
	if mod.ws.autoStartBootstrapped {
		t.Fatal("expected DisableDesktop mode to skip autostart bootstrap")
	}

	// Enable desktop mode with mocked ValidateWorkDir (never spawns real PTY)
	h.disableDesk = false
	queue := make(chan func(), 16)
	h.updateUI = func(fn func()) { queue <- fn }
	var validateCalls atomic.Int32
	mod.ws.ValidateWorkDir = func(string, bool, string) error {
		validateCalls.Add(1)
		return os.ErrNotExist
	}

	mod.triggerAutoStartServicesOnce()
	drainTerminalIO(t, mod, queue)
	if !mod.ws.autoStartBootstrapped {
		t.Fatal("expected autoStartBootstrapped set")
	}
	if !mod.ws.autoStartedProjects["proj-auto"] || !mod.ws.autoStartedServices["proj-auto::svc-auto"] {
		t.Fatalf("expected project/service autostart guards populated: proj=%v svc=%v",
			mod.ws.autoStartedProjects, mod.ws.autoStartedServices)
	}
	if mod.ws.autoStartedServices["proj-auto::svc-manual"] {
		t.Fatal("manual service must not be auto-started")
	}
	if validateCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 autostart launch attempt, got %d", validateCalls.Load())
	}

	// Repeated calls must be no-ops (guard prevents duplicate launches)
	mod.triggerAutoStartServicesOnce()
	mod.triggerAutoStartServicesForProject("proj-auto")
	drainTerminalIO(t, mod, queue)
	if validateCalls.Load() != 1 {
		t.Fatalf("autoStart guard failed: expected 1 attempt total, got %d", validateCalls.Load())
	}
}

func TestTerminalSaveQueueFailureRetryDiscardReopenAndBeforeQuit(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	wantErr := errors.New("disk full")
	var fail atomic.Bool
	fail.Store(true)
	mod.ws.WorkspacesSaveFn = func(path string, list []termkit.ProjectWorkspace) error {
		if fail.Load() {
			return wantErr
		}
		return termkit.SaveWorkspacesAtomic(path, list)
	}
	mod.ws.ArchivesSaveFn = func(path string, list []termkit.ArchivedConversation) error {
		if fail.Load() {
			return wantErr
		}
		return termkit.SaveArchivesAtomic(path, list)
	}

	// 1. Multiple failed saves retain latest snapshot and succeed on RetryLatest
	for _, version := range []string{"old", "latest"} {
		mod.ws.Workspaces = []termkit.ProjectWorkspace{{ID: "p", Name: version}}
		mod.ws.Archives = []termkit.ArchivedConversation{{ID: "a", Transcript: version}}
		mod.saveTerminalWorkspacesAsync()
		mod.saveTerminalArchivesAsync()
		if err := mod.FlushTerminalCommanderSaves(); !errors.Is(err, wantErr) {
			t.Fatalf("expected flush error %v, got %v", wantErr, err)
		}
	}
	fail.Store(false)
	if err := mod.RetryLatestTerminalCommanderSaves(); err != nil {
		t.Fatalf("RetryLatest failed: %v", err)
	}
	wsLoaded, err := termkit.LoadWorkspaces(mod.terminalWorkspacesFilePath())
	if err != nil || len(wsLoaded) != 1 || wsLoaded[0].Name != "latest" {
		t.Fatalf("wrong workspace retry result: %+v %v", wsLoaded, err)
	}
	arcLoaded, err := termkit.LoadArchives(mod.terminalArchivesFilePath())
	if err != nil || len(arcLoaded) != 1 || arcLoaded[0].Transcript != "latest" {
		t.Fatalf("wrong archive retry result: %+v %v", arcLoaded, err)
	}

	// 2. BeforeQuit(false) returns QuitBlocker on archive failure without marking Archived,
	//    and RetrySave reuses the same archive ID with updated output!
	mod.ws.Archives = nil
	pane := &terminalPane{ID: "pane-1", Running: true, DemoLines: []string{"before failure"}}
	sess := &terminalSession{
		ID:           "sess-quit",
		AgentID:      "codex",
		ActivePaneID: pane.ID,
		Panes:        map[string]*terminalPane{pane.ID: pane},
	}
	mod.ws.Sessions = []*terminalSession{sess}

	fail.Store(true)
	blocker := mod.BeforeQuit(false)
	if blocker == nil || blocker.ModuleID != host.ModuleTerminal || !blocker.HasUnsaved {
		t.Fatalf("expected QuitBlocker on failed archive save, got %+v", blocker)
	}
	if sess.Archived {
		t.Fatal("session must not be marked Archived before save succeeds")
	}
	// sessionEnding=true must not block OS shutdown
	if sysBlocker := mod.BeforeQuit(true); sysBlocker != nil {
		t.Fatalf("expected nil blocker when sessionEnding=true, got %+v", sysBlocker)
	}

	// Update pane output and retry via QuitBlocker.RetrySave
	pane.DemoLines = append(pane.DemoLines, "after failure")
	fail.Store(false)
	if err := blocker.RetrySave(); err != nil {
		t.Fatalf("blocker.RetrySave failed: %v", err)
	}
	arcs, err := termkit.LoadArchives(mod.terminalArchivesFilePath())
	if err != nil || len(arcs) != 1 || !strings.Contains(arcs[0].Transcript, "after failure") {
		t.Fatalf("retry lost or duplicated quit archive: %+v %v", arcs, err)
	}

	// 3. Discard + Reopen via SaveCoordinator restores saving
	h.SaveQueues().DiscardAll()
	if !mod.quitDiscarded {
		t.Fatal("expected SaveCoordinator.DiscardAll to set quitDiscarded")
	}
	h.SaveQueues().ReopenAll()
	if mod.quitDiscarded {
		t.Fatal("expected SaveCoordinator.ReopenAll to clear quitDiscarded")
	}
	mod.ws.Workspaces = []termkit.ProjectWorkspace{{ID: "p", Name: "after-reopen"}}
	mod.saveTerminalWorkspacesAsync()
	if err := mod.FlushTerminalCommanderSaves(); err != nil {
		t.Fatalf("flush after reopen failed: %v", err)
	}
	wsAfter, err := termkit.LoadWorkspaces(mod.terminalWorkspacesFilePath())
	if err != nil || len(wsAfter) != 1 || wsAfter[0].Name != "after-reopen" {
		t.Fatalf("save after reopen failed: %+v %v", wsAfter, err)
	}
}

func TestTerminalSaveInFlightOldFailureCannotReplaceLatest(t *testing.T) {
	mod, _ := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	mod.ws.ArchivesSaveFn = func(path string, list []termkit.ArchivedConversation) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return errors.New("old write failed")
		}
		return termkit.SaveArchivesAtomic(path, list)
	}
	mod.ws.Archives = []termkit.ArchivedConversation{{ID: "a", Transcript: "old"}}
	mod.saveTerminalArchivesAsync()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("archive save did not start")
	}
	mod.ws.Archives[0].Transcript = "latest"
	mod.saveTerminalArchivesAsync()
	close(release)
	if err := mod.FlushTerminalCommanderSaves(); err != nil {
		t.Fatalf("old failure survived latest successful write: %v", err)
	}
	arcs, err := termkit.LoadArchives(mod.terminalArchivesFilePath())
	if err != nil || len(arcs) != 1 || arcs[0].Transcript != "latest" {
		t.Fatalf("old failure overwrote latest snapshot: %+v %v", arcs, err)
	}
}

func newRadarFixture(t *testing.T) (*Module, *stubHostContext, *terminalSession, *terminalPane) {
	t.Helper()
	mod, h := newIsolatedTerminalModule(t, false)
	h.active = host.ModuleAgents // unfocused by default
	p := &terminalPane{ID: "pane", Running: true, DemoLines: []string{"baseline"}}
	s := &terminalSession{
		ID:           "session",
		Panes:        map[string]*terminalPane{p.ID: p},
		ActivePaneID: p.ID,
		Activity:     "working",
		LastOutputAt: time.Now(),
	}
	mod.ws.Sessions = []*terminalSession{s}
	mod.ws.RadarUpdateUI = func(fn func()) { fn() }
	mod.pollTerminalRadar()
	return mod, h, s, p
}

func TestTerminalRadarRevisionBackgroundTickerAndNotifications(t *testing.T) {
	for _, event := range []string{"exit", "restart_same_id", "replace_pane", "switch_pane", "ready", "working", "bell", "seen"} {
		t.Run("interleaved_"+event, func(t *testing.T) {
			mod, _, s, p := newRadarFixture(t)
			defer func() { _ = mod.Shutdown(context.Background()) }()
			if event == "seen" {
				mod.onTerminalPaneBell(s.ID, "pending acknowledgement")
			}
			p.DemoLines = []string{"changed output"}
			calls := 0
			var wantActivity, wantReason string
			var wantAttention bool
			var wantHash uint64
			mod.ws.RadarUpdateUI = func(fn func()) {
				calls++
				if calls == 2 {
					switch event {
					case "exit":
						p.Running, p.Exited = false, true
						mod.onTerminalPaneExit(s.ID, 1)
					case "restart_same_id":
						if err := mod.RestartTerminalPane(s.ID, p.ID); err != nil {
							t.Fatal(err)
						}
					case "replace_pane":
						s.Panes[p.ID] = &terminalPane{ID: p.ID, Running: true}
					case "switch_pane":
						s.Panes["other"] = &terminalPane{ID: "other", Running: true}
						s.ActivePaneID = "other"
					case "ready":
						mod.onTerminalPaneTitle(s.ID, "task | Ready")
					case "working":
						mod.onTerminalPaneTitle(s.ID, "task | Working")
					case "bell":
						mod.onTerminalPaneBell(s.ID, "notification")
					case "seen":
						mod.MarkSessionSeen(s)
					}
					wantActivity, wantReason = s.Activity, s.AttentionReason
					wantAttention, wantHash = s.NeedsAttention, s.LastTextHash
				}
				fn()
			}
			mod.pollTerminalRadar()
			if calls != 2 || s.Activity != wantActivity || s.AttentionReason != wantReason || s.NeedsAttention != wantAttention || s.LastTextHash != wantHash {
				t.Fatalf("stale sample mutated event state: calls=%d activity=%q reason=%q attn=%v hash=%d",
					calls, s.Activity, s.AttentionReason, s.NeedsAttention, s.LastTextHash)
			}
		})
	}

	// Ready survives later output; acknowledged Ready does not revive; Working supersedes Ready
	t.Run("ready_and_silence_and_ticker", func(t *testing.T) {
		mod, h, s, p := newRadarFixture(t)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		mod.onTerminalPaneTitle(s.ID, "task | Ready")
		if s.Activity != "attention" || !s.NeedsAttention {
			t.Fatalf("expected attention after Ready title, got %+v", s)
		}
		p.DemoLines = []string{"late repaint"}
		mod.pollTerminalRadar()
		if !s.NeedsAttention || s.Activity != "attention" {
			t.Fatal("Ready must survive late output repaint")
		}
		if mod.AttentionTerminalCount() != 1 {
			t.Fatalf("AttentionTerminalCount = %d, want 1", mod.AttentionTerminalCount())
		}
		if !mod.JumpToNextAttentionTerminal() {
			t.Fatal("JumpToNextAttentionTerminal returned false")
		}
		if h.active != host.ModuleTerminal || mod.ws.ActiveSessionID != s.ID || s.NeedsAttention {
			t.Fatal("JumpToNextAttentionTerminal did not focus and acknowledge session")
		}

		// BackgroundTicker 2-second throttle
		now := time.Now()
		mod.OnTick(now, 1)
		p.DemoLines = []string{"tick_ignored_within_2s"}
		mod.OnTick(now.Add(500*time.Millisecond), 2)
		if s.LastTextHash == fnv64aTail("tick_ignored_within_2s", 2048) {
			t.Fatal("OnTick polled before 2s interval elapsed")
		}
		mod.OnTick(now.Add(2500*time.Millisecond), 3)
		if s.LastTextHash != fnv64aTail("tick_ignored_within_2s", 2048) {
			t.Fatal("OnTick did not poll after 2s interval elapsed")
		}
	})

	// Real desktop GUI regression: OnTick runs on the UI thread where HostContext.UpdateUI
	// enqueues callbacks onto the same UI thread message loop (cannot drain while OnTick blocks).
	t.Run("desktop_on_tick_non_blocking_with_queued_update_ui", func(t *testing.T) {
		mod, h := newIsolatedTerminalModule(t, false)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		queue := make(chan func(), 8)
		h.disableDesk = false
		h.updateUI = func(fn func()) { queue <- fn }
		mod.ws.RadarUpdateUI = nil

		// Idle desktop (0 running sessions) must return immediately without self-deadlocking or posting UpdateUI.
		start := time.Now()
		mod.OnTick(start, 1)
		if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
			t.Fatalf("OnTick blocked UI thread for %v with queued UpdateUI", elapsed)
		}
		if len(queue) != 0 {
			t.Fatalf("idle OnTick unexpectedly enqueued %d UpdateUI callbacks", len(queue))
		}
		if mod.radarPolling.Load() {
			t.Fatal("radarPolling stuck true after idle OnTick")
		}
	})

	// Kitty OSC 99 notification sniffer
	t.Run("osc99_sniffer", func(t *testing.T) {
		var sn osc99Sniffer
		notifs := sn.Feed([]byte("\x1b]99;i=1:d=0:p=title;Claude Code\x07\x1b]99;i=1:d=1:p=body;Build done\x1b\\"))
		if len(notifs) != 1 || notifs[0][0] != "Claude Code" || notifs[0][1] != "Build done" {
			t.Fatalf("osc99 parsed %+v, want [Claude Code, Build done]", notifs)
		}
	})

	// Localized Windows elevated title prefixes recognized and normalized via i18n
	t.Run("friendly_title_elevated_prefixes", func(t *testing.T) {
		prevLoc := i18n.Active()
		defer i18n.SetActive(prevLoc)
		i18n.SetActive("en")

		cases := []struct {
			raw  string
			want string
		}{
			{"Administrator: PowerShell", "Admin · PowerShell"},
			{string([]rune{0x7ba1, 0x7406, 0x5458, ':', ' '}) + "Claude Code", "Admin · Claude Code"},
			{string([]rune{0x7ba1, 0x7406, 0x8005, ':', ' '}) + "Codex", "Admin · Codex"},
			{"Администратор: bash", "Admin · bash"},
		}
		for _, tc := range cases {
			if got := friendlyTerminalTitle(tc.raw, ""); got != tc.want {
				t.Fatalf("friendlyTerminalTitle(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		}
	})
}

func TestTerminalAsyncIOValidationAndArchiveReopen(t *testing.T) {
	t.Run("service_validation_and_cancel", func(t *testing.T) {
		mod, h := newIsolatedTerminalModule(t, false)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		queue := make(chan func(), 16)
		h.updateUI = func(fn func()) { queue <- fn }
		mod.ws.Workspaces = []termkit.ProjectWorkspace{{
			ID:         "p",
			WindowsDir: t.TempDir(),
			Services:   []termkit.ServiceSpec{{ID: "s", Command: "echo test", ProfileID: "win:pwsh"}},
		}}

		started, release := make(chan struct{}), make(chan struct{})
		mod.ws.ValidateWorkDir = func(string, bool, string) error { close(started); <-release; return nil }
		mod.StartProjectServiceAsync("p", "s", false)
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("validation did not run")
		}
		mod.StopProjectService("p", "s")
		close(release)
		drainTerminalIO(t, mod, queue)
		if len(mod.ws.ServiceSessions) != 0 {
			t.Fatal("cancelled service started")
		}

		mod.ws.ValidateWorkDir = func(string, bool, string) error { return nil }
		mod.StartProjectServiceAsync("p", "s", false)
		drainTerminalIO(t, mod, queue)
		if len(mod.ws.ServiceSessions) != 1 {
			t.Fatal("validated service did not start")
		}

		// Failed restart preserves running instance
		orig := mod.ws.ServiceSessions[0]
		mod.ws.ValidateWorkDir = func(string, bool, string) error { return os.ErrNotExist }
		mod.StartProjectServiceAsync("p", "s", true)
		drainTerminalIO(t, mod, queue)
		if mod.findServiceSession("p", "s") != orig || !orig.hasRunningPane() {
			t.Fatal("failed restart destroyed existing service")
		}
	})

	t.Run("archive_strict_dir_and_wsl_distro", func(t *testing.T) {
		mod, _ := newIsolatedTerminalModule(t, false)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		missing := filepath.Join(t.TempDir(), "deleted")
		if err := mod.ReopenArchivedConversation(termkit.ArchivedConversation{
			WorkDir: missing, Command: "echo dangerous", ProfileID: "win:pwsh",
		}); err == nil {
			t.Fatal("missing directory accepted")
		}
		mod.ws.Profiles = append(mod.ws.Profiles, termkit.Profile{
			ID: "reassigned", Kind: "wsl", Program: "wsl.exe", Distro: "Ubuntu-22.04",
		})
		mod.ws.ValidateWorkDir = func(dir string, wsl bool, distro string) error {
			if dir != "/home/user/project" || !wsl || distro != "Ubuntu-24.04" {
				t.Errorf("wrong validation context %q %v %q", dir, wsl, distro)
			}
			return nil
		}
		if err := mod.ReopenArchivedConversation(termkit.ArchivedConversation{
			WorkDir: "/home/user/project", Command: "agy", IsWSL: true, Distro: "Ubuntu-24.04", ProfileID: "reassigned",
		}); err != nil {
			t.Fatal(err)
		}
		p := mod.activeTerminalSession().activePane()
		if p.Spec.Distro != "Ubuntu-24.04" || !p.LaunchOpts.StrictWorkDir || p.Env.Kind != envscan.KindWSL {
			t.Fatalf("archive context lost: %+v", p.Spec)
		}
	})

	t.Run("link_slow_stat_nonblocking", func(t *testing.T) {
		mod, h := newIsolatedTerminalModule(t, false)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		queue := make(chan func(), 16)
		h.updateUI = func(fn func()) { queue <- fn }
		entered, release := make(chan struct{}), make(chan struct{})
		mod.ws.StatPath = func(string) (os.FileInfo, error) { close(entered); <-release; return nil, os.ErrNotExist }
		pane := &terminalPane{Spec: termkit.LaunchSpec{IsWSL: true, Distro: "Ubuntu", DisplayDir: "/home/user"}}
		if !mod.handleTerminalLinkOpen(pane, "file.go:12") {
			t.Fatal("file link not handled")
		}
		select {
		case <-entered:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("stat did not start")
		}
		mod.ToggleServiceDrawer()
		if !mod.ws.ServiceDrawerOpen {
			t.Fatal("UI action blocked while stat running")
		}
		close(release)
		drainTerminalIO(t, mod, queue)
	})
}

func TestTerminalAppearanceAndParity(t *testing.T) {
	// 1. Appearance catalog, theme conversion & custom scheme import
	mod, _ := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	cat := mod.ensureThemeCatalogBuilt()
	if len(cat) < 10 {
		t.Fatalf("expected rich appearance catalog, got %d", len(cat))
	}
	if err := mod.ImportSchemesFromText(`{"name":"UnitTestScheme","background":"#101418","foreground":"#e6edf3","cursorColor":"#3b82f6","selectionBackground":"#264f78"}`, "UnitTestScheme"); err != nil {
		t.Fatalf("ImportSchemesFromText failed: %v", err)
	}
	if len(mod.ws.CustomSchemes) == 0 {
		t.Fatal("expected custom scheme imported from JSON text")
	}

	// 4. Local parity dangerous command guard
	activeSess := mod.activeTerminalSession()
	if activeSess == nil {
		t.Fatal("expected demo active session")
	}
	mod.sendTextToLocalTerminalGuarded(activeSess, "rm -rf /", true)
	if !mod.ws.LocalParity.DangerConfirm.Open {
		t.Fatal("expected DangerConfirm modal opened for dangerous command")
	}
	mod.ws.LocalParity.DangerConfirm.Open = false
}

func TestTerminalModuleHeadlessRenderLightDarkAndRTL(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	// Empty state render (no demo sessions)
	emptyMod, emptyHost := newIsolatedTerminalModule(t, false)
	defer func() { _ = emptyMod.Shutdown(context.Background()) }()
	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		tt := ui.NewTester(func() {

			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
				emptyMod.Render(pal)
			})
			emptyHost.Overlays().RenderAll(pal)
		}, 1280, 800)
		tt.SetLocale("zh-Hans")
		tt.Frame()
	}

	// Full demo state across Light & Dark palettes, Grid, Service Drawer, Parity Bar, Search Bar & all Overlays
	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	if sess := mod.activeTerminalSession(); sess != nil {
		mod.bindSessionWorktree(
			sess.ID,
			`D:\code\ssx\agent_deck`,
			`D:\code\ssx\agent_deck\.worktrees\feat_ui`,
			"",
			"feat/terminal-ui",
			1,
			3001,
			false,
			"",
		)
	}

	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		tt := ui.NewTester(func() {

			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
			})
			h.Overlays().RenderAll(pal)
		}, 1360, 860)
		tt.SetLocale("zh-Hans")

		// Normal view + search bar + parity bar + service drawer
		mod.ws.GridMode = false
		mod.ws.ServiceDrawerOpen = true
		mod.ws.LocalParity.OutputSearchOpen = true
		mod.ws.LocalParity.OutputSearchQuery = "AgentDeck"
		mod.ws.LocalParity.SnippetOpen = true
		mod.ws.LocalParity.SafePasteOpen = true
		tt.Frame()

		// 2x2 Monitor Grid mode
		mod.ws.GridMode = true
		tt.Frame()
		mod.ws.GridMode = false
		mod.ws.ServiceDrawerOpen = false
		mod.ws.LocalParity.OutputSearchOpen = false
		mod.ws.LocalParity.SnippetOpen = false
		mod.ws.LocalParity.SafePasteOpen = false

		// Appearance drawer (all 3 tabs) + Import modal
		mod.OpenTerminalAppearanceDrawer(0)
		for tab := 0; tab <= 2; tab++ {
			mod.ws.Appearance.Tab = tab
			tt.Frame()
		}
		mod.ws.Appearance.ImportModalOpen = true
		tt.Frame()
		mod.ws.Appearance.ImportModalOpen = false
		mod.ws.Appearance.Open = false

		// Task modal (single & batch + worktree)
		mod.OpenNewTaskModal(mod.activeTerminalProjectID(), false)
		tt.Frame()
		mod.ws.TaskModal.BatchMode = true
		mod.ws.TaskModal.UseWorktree = true
		tt.Frame()
		mod.ws.TaskModal.Open = false

		// Project modal, Service modal, Archive modal, Danger Confirm modal
		mod.OpenProjectModal("")
		tt.Frame()
		mod.ws.ProjectModal.Open = false

		if len(mod.ws.Workspaces) > 0 {
			mod.OpenServiceModal(mod.ws.Workspaces[0].ID, "")
			tt.Frame()
			mod.ws.ServiceModal.Open = false
		}

		if len(mod.ws.Archives) > 0 {
			mod.OpenArchiveViewer(mod.ws.Archives[0])
			tt.Frame()
			mod.ws.ArchiveViewModal.Open = false
		}

		mod.ws.LocalParity.DangerConfirm = localTermDangerConfirmState{
			Open:    true,
			RuleID:  "rm-rf",
			Pattern: "rm -rf",
			Command: "rm -rf /tmp/demo",
		}
		tt.Frame()
		mod.ws.LocalParity.DangerConfirm.Open = false
	}

	// English & Arabic RTL render
	pal := uikit.PaletteFor(false)
	ttRTL := ui.NewTester(func() {

		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1080, 680)
	i18n.SetActive("en")
	h.locale = "en"
	ttRTL.SetLocale("en")
	ttRTL.SetDirection(ui.LeftToRight)
	ttRTL.Frame()

	i18n.SetActive("ar")
	h.locale = "ar"
	ttRTL.SetLocale("ar")
	ttRTL.SetDirection(ui.RightToLeft)
	mod.OpenTerminalAppearanceDrawer(0)
	ttRTL.Frame()
	mod.ws.Appearance.Open = false
}

func TestTerminalUIImportBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(p, "agent_deck/internal/workbench") || strings.HasPrefix(p, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, p)
			}
			if strings.HasPrefix(p, "agent_deck/internal/modules/") && p != "agent_deck/internal/modules/terminal" {
				t.Errorf("%s imports sibling module %q", name, p)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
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
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("expected non-test .go files checked")
	}
}

func TestTerminalWorktreeActionRoutesStructuredWorkspacePayload(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	cwStub := &stubCodeWorkspacePort{workspaceMode: false}
	host.ProvideService[host.CodeWorkspacePort](h, cwStub)

	wt := sessionWorktreeBinding{
		RepoRoot:       `D:\repo\demo`,
		WorktreePath:   `D:\repo\demo\.worktrees\feat_x`,
		WorktreeBranch: "feat/x",
	}

	mod.openWorktreeAction("review", wt)
	if len(h.sidebarModes) != 1 || h.sidebarModes[0] != "workspace" {
		t.Fatalf("expected SetSidebarMode(workspace), got %v", h.sidebarModes)
	}
	if len(h.navigations) != 1 || h.navigations[0] != host.ModuleCodeWorkspace {
		t.Fatalf("expected Navigate(ModuleCodeWorkspace), got %v", h.navigations)
	}
	revPayload, ok := h.navPayloads[0].(host.WorkspaceRoutePayload)
	if !ok {
		t.Fatalf("expected host.WorkspaceRoutePayload, got %T", h.navPayloads[0])
	}
	if revPayload.GitAction != "review" || revPayload.Path != wt.WorktreePath || revPayload.Branch != wt.WorktreeBranch {
		t.Fatalf("unexpected review payload: %+v", revPayload)
	}

	mod.openWorktreeAction("merge", wt)
	if len(h.sidebarModes) != 2 || h.sidebarModes[1] != "workspace" {
		t.Fatalf("expected second SetSidebarMode(workspace), got %v", h.sidebarModes)
	}
	if len(h.navigations) != 2 || h.navigations[1] != host.ModuleCodeWorkspace {
		t.Fatalf("expected second Navigate(ModuleCodeWorkspace), got %v", h.navigations)
	}
	mrgPayload, ok := h.navPayloads[1].(host.WorkspaceRoutePayload)
	if !ok {
		t.Fatalf("expected host.WorkspaceRoutePayload for merge, got %T", h.navPayloads[1])
	}
	if mrgPayload.GitAction != "merge" || mrgPayload.Path != wt.RepoRoot || mrgPayload.Branch != wt.WorktreeBranch {
		t.Fatalf("unexpected merge payload: %+v", mrgPayload)
	}
}

func TestTerminalFocusSessionSmartKeepsSessionOwner(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()
	sess := mod.activeTerminalSession()
	if sess == nil {
		t.Fatal("expected demo active session")
	}
	cw := &stubCodeWorkspacePort{workspaceMode: true, focusResult: true}
	host.ProvideService[host.CodeWorkspacePort](h, cw)
	if mod.FocusTerminalSessionSmart("missing") || len(h.navigations) != 0 {
		t.Fatal("unknown session changed navigation")
	}
	for _, workspaceMode := range []bool{false, true} {
		cw.workspaceMode = workspaceMode
		h.active = host.ModuleAgents
		h.navigations, h.sidebarModes = nil, nil
		sess.NeedsAttention, sess.AttentionKind = true, "bell"
		if !mod.FocusTerminalSessionSmart(sess.ID) {
			t.Fatal("known session not focused")
		}
		if len(cw.focusedSessions) != 0 || len(cw.jumps) != 0 {
			t.Fatal("console session was delegated to workspace")
		}
		if len(h.sidebarModes) != 1 || h.sidebarModes[0] != "console" || h.active != host.ModuleTerminal {
			t.Fatal("session did not return to console")
		}
		if sess.NeedsAttention || mod.ws.ActiveSessionID != sess.ID {
			t.Fatal("session not acknowledged")
		}
	}
}

func TestTerminalAwakeActivityProvider(t *testing.T) {
	mod, _ := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	var provider host.AwakeActivityProvider = mod

	// Idle with no sessions
	if active, reason := provider.AwakeActivityReason(); active || reason != "" {
		t.Fatalf("expected idle AwakeActivityReason=(false, \"\"), got (%v, %q)", active, reason)
	}

	// Running terminal session
	pane := &terminalPane{ID: "p1", Running: true, Exited: false}
	sess := &terminalSession{
		ID:           "s1",
		ActivePaneID: "p1",
		Panes:        map[string]*terminalPane{"p1": pane},
	}
	mod.ws.Sessions = []*terminalSession{sess}
	if active, reason := provider.AwakeActivityReason(); !active || reason != "terminal" {
		t.Fatalf("expected running terminal AwakeActivityReason=(true, \"terminal\"), got (%v, %q)", active, reason)
	}

	// Exited terminal session -> idle
	pane.Running = false
	pane.Exited = true
	if active, reason := provider.AwakeActivityReason(); active || reason != "" {
		t.Fatalf("expected exited terminal AwakeActivityReason=(false, \"\"), got (%v, %q)", active, reason)
	}

	// Running service session
	svcPane := &terminalPane{ID: "sp1", Running: true, Exited: false}
	mod.ws.ServiceSessions = []*terminalSession{
		{
			ID:           "svc-sess-1",
			IsService:    true,
			ActivePaneID: "sp1",
			Panes:        map[string]*terminalPane{"sp1": svcPane},
		},
	}
	if active, reason := provider.AwakeActivityReason(); !active || reason != "terminal" {
		t.Fatalf("expected running service AwakeActivityReason=(true, \"terminal\"), got (%v, %q)", active, reason)
	}

	svcPane.Exited = true
	if active, reason := provider.AwakeActivityReason(); active || reason != "" {
		t.Fatalf("expected exited service AwakeActivityReason=(false, \"\"), got (%v, %q)", active, reason)
	}
}

func TestTerminalAlertRegressionsAllConfirmedIssues(t *testing.T) {
	t.Run("bel_and_osc_survive_later_output", func(t *testing.T) {
		for _, mode := range []string{"bell", "notify"} {
			t.Run(mode, func(t *testing.T) {
				mod, _, s, p := newRadarFixture(t)
				defer func() { _ = mod.Shutdown(context.Background()) }()

				if mode == "bell" {
					mod.onTerminalPaneBell(s.ID, "bell ring")
				} else {
					mod.onTerminalPaneNotify(s.ID, "Claude", "Task finished")
				}
				if !s.NeedsAttention || s.AttentionKind != mode || s.Activity != "attention" {
					t.Fatalf("expected unread %s alert, got %+v", mode, s)
				}

				// Follow-up final output / shell prompt repaint must NOT wipe unread BEL/OSC alert
				p.DemoLines = []string{"Final answer printed after notification", "PS D:\\repo> "}
				mod.pollTerminalRadar()
				if !s.NeedsAttention || s.AttentionKind != mode || s.Activity != "attention" {
					t.Fatalf("later output wiped unread %s alert: attn=%v kind=%q act=%q",
						mode, s.NeedsAttention, s.AttentionKind, s.Activity)
				}

				// Once acknowledged, later output can transition back to working
				mod.MarkSessionSeen(s)
				if s.NeedsAttention || s.Activity != "idle" {
					t.Fatalf("MarkSessionSeen did not clear alert: attn=%v act=%q", s.NeedsAttention, s.Activity)
				}
				p.DemoLines = []string{"Next user task running..."}
				mod.pollTerminalRadar()
				if s.Activity != "working" || !s.WorkCyclePending {
					t.Fatalf("expected new output after MarkSessionSeen to resume working, got act=%q pending=%v",
						s.Activity, s.WorkCyclePending)
				}
			})
		}
	})

	t.Run("acknowledged_ready_does_not_revive_without_new_work", func(t *testing.T) {
		mod, h, s, _ := newRadarFixture(t)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		// Cycle 1: Working -> Ready triggers unread alert
		mod.onTerminalPaneTitle(s.ID, "proj | Working")
		mod.onTerminalPaneTitle(s.ID, "proj | Ready")
		if !s.NeedsAttention || s.AttentionKind != "ready" {
			t.Fatalf("expected Ready alert after Working, got attn=%v kind=%q", s.NeedsAttention, s.AttentionKind)
		}
		// User views and clears alert
		mod.MarkSessionSeen(s)
		h.notifs = nil
		s.LastAlertSoundAt = time.Time{}

		// Repeated Ready title update without any new work must NOT revive unread state
		mod.onTerminalPaneTitle(s.ID, "proj (2) | Ready")
		if s.NeedsAttention || s.Activity != "idle" || len(h.notifs) != 0 {
			t.Fatalf("acknowledged Ready revived without new work: attn=%v act=%q notifs=%d",
				s.NeedsAttention, s.Activity, len(h.notifs))
		}

		// Cycle 2: Explicit new Working -> Ready alerts again
		mod.onTerminalPaneTitle(s.ID, "proj | Working")
		mod.onTerminalPaneTitle(s.ID, "proj | Ready")
		if !s.NeedsAttention || s.AttentionKind != "ready" || len(h.notifs) != 1 {
			t.Fatalf("second Working->Ready failed to alert: attn=%v kind=%q notifs=%d",
				s.NeedsAttention, s.AttentionKind, len(h.notifs))
		}
	})

	t.Run("cjk_word_boundary_and_initial_approval", func(t *testing.T) {
		mod, h := newIsolatedTerminalModule(t, false)
		defer func() { _ = mod.Shutdown(context.Background()) }()
		h.active = host.ModuleAgents
		p := &terminalPane{ID: "p1", Running: true}
		s := &terminalSession{
			ID:           "s-fresh",
			Panes:        map[string]*terminalPane{p.ID: p},
			ActivePaneID: p.ID,
			Activity:     "idle",
		}
		mod.ws.Sessions = []*terminalSession{s}

		// CJK/Unicode titles containing English substrings must NOT false-trigger Ready
		for _, badTitle := range []string{"项目 | already", "项目 | abandoned", "✓ already", "✓ abandoned"} {
			mod.onTerminalPaneTitle(s.ID, badTitle)
			if s.NeedsAttention || len(h.notifs) != 0 {
				t.Fatalf("title %q falsely triggered attention: attn=%v notifs=%d", badTitle, s.NeedsAttention, len(h.notifs))
			}
		}

		// Fresh session receiving Chinese approval prompt must alert immediately even before ever working
		mod.onTerminalPaneTitle(s.ID, "项目 | 待确认")
		if !s.NeedsAttention || s.AttentionKind != "action_required" || len(h.notifs) != 1 {
			t.Fatalf("initial Chinese approval was dropped: attn=%v kind=%q notifs=%d",
				s.NeedsAttention, s.AttentionKind, len(h.notifs))
		}
	})

	t.Run("single_notify_and_always_silent_os_notification", func(t *testing.T) {
		for _, soundOn := range []bool{false, true} {
			mod, h := newIsolatedTerminalModule(t, false)
			defer func() { _ = mod.Shutdown(context.Background()) }()
			h.active = host.ModuleAgents
			h.UpdateConfig(func(c *appcfg.Config) {
				c.Terminal.DisableNotifySound = !soundOn
			})
			p := &terminalPane{ID: "p1", Running: true}
			s := &terminalSession{
				ID:           "s-notify",
				Panes:        map[string]*terminalPane{p.ID: p},
				ActivePaneID: p.ID,
				Activity:     "working",
			}
			mod.ws.Sessions = []*terminalSession{s}

			mod.onTerminalPaneBell(s.ID, "done")
			if len(h.notifs) != 1 {
				t.Fatalf("soundOn=%v: expected exactly 1 host.Notify call, got %d", soundOn, len(h.notifs))
			}
			if len(h.toasts) != 0 {
				t.Fatalf("soundOn=%v: expected 0 direct host.Toast calls (host.Notify owns toast dispatch), got %d", soundOn, len(h.toasts))
			}
			nf := h.notifs[0]
			if !nf.Silent {
				t.Fatalf("soundOn=%v: expected NotificationSpec.Silent=true, got false", soundOn)
			}
			if nf.ID != "term-alert-terminal-"+s.ID || nf.ToastKind != "bell" {
				t.Fatalf("soundOn=%v: unexpected notification spec: %+v", soundOn, nf)
			}
		}
	})

	t.Run("idle_attention_fallback_visibility", func(t *testing.T) {
		mod, h, s, _ := newRadarFixture(t)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		s.NeedsAttention = true
		s.AttentionKind = "idle"
		s.Activity = "attention"

		// Default off: idle alerts remain hidden
		h.UpdateConfig(func(c *appcfg.Config) { c.Terminal.IdleAttentionFallback = false })
		if mod.hasVisibleTerminalAlert(s) || mod.AttentionTerminalCount() != 0 || mod.JumpToNextAttentionTerminal() {
			t.Fatalf("idle alert should be hidden when IdleAttentionFallback=false: count=%d", mod.AttentionTerminalCount())
		}

		// Explicitly enabled: idle alerts surface in count, sidebar visibility, and Alt+N jump
		h.UpdateConfig(func(c *appcfg.Config) { c.Terminal.IdleAttentionFallback = true })
		if !mod.hasVisibleTerminalAlert(s) || mod.AttentionTerminalCount() != 1 {
			t.Fatalf("idle alert should be visible when IdleAttentionFallback=true: visible=%v count=%d",
				mod.hasVisibleTerminalAlert(s), mod.AttentionTerminalCount())
		}
		if !mod.JumpToNextAttentionTerminal() || s.NeedsAttention {
			t.Fatalf("Alt+N jump did not focus and clear idle alert when IdleAttentionFallback=true")
		}
	})
}

func TestTerminalActiveTerminalTargetContext(t *testing.T) {
	mod, _ := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	var target host.ActiveTerminalTarget = mod
	ctx := target.ActiveTerminalContext()
	if !ctx.HasActive || ctx.SessionID == "" || ctx.WorkDir == "" {
		t.Fatalf("expected active terminal commander context with WorkDir, got %+v", ctx)
	}
	if err := target.PasteToActiveTerminal("/compact"); err != nil {
		t.Fatalf("PasteToActiveTerminal failed: %v", err)
	}
}

func TestTerminalPureTopTabBarAndOptionalSidebar(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	// 1. 原生终端默认展开纯终端会话侧栏（ShowSidebar=true, SidebarShowGroups=false），
	// 即使后台存在项目分组/工作台文件夹也不默认铺在侧栏里，不渲染「项目工作区 / 3 秒启动 Agent 任务 / 新建项目分组」主引导。
	mod, h := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	for _, s := range append([]*terminalSession(nil), mod.ws.Sessions...) {
		mod.CloseTerminalSession(s.ID)
	}
	if !mod.cfg().Terminal.ShowSidebar {
		t.Fatalf("expected ShowSidebar default true for native terminal session sidebar")
	}
	if mod.cfg().Terminal.SidebarShowGroups {
		t.Fatalf("expected SidebarShowGroups default false so workbench/project folders stay hidden")
	}

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pDark.Canvas)).Children(func() {
			mod.Render(pDark)
		})
		h.Overlays().RenderAll(pDark)
	}, 1280, 780)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	for _, forbidden := range []string{
		i18n.T("t_terminal_empty_header"),
		i18n.T("t_termcmd_action_quick_launch_task"),
		i18n.T("t_termcmd_action_batch_split"),
		i18n.T("t_termcmd_action_new_proj_group"),
		"xb-platform",
	} {
		for _, txt := range tt.Texts() {
			if txt == forbidden {
				t.Fatalf("pure terminal sidebar default state should not show workspace/project prompt or folder %q", forbidden)
			}
		}
	}

	if capDir := os.Getenv("CAPTURE_TERM_PURE_DIR"); capDir != "" {
		_ = os.MkdirAll(capDir, 0o755)
		if f, err := os.Create(filepath.Join(capDir, "term_empty_dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		pLight := uikit.PaletteFor(false)
		ttL := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pLight.Canvas)).Children(func() {
				mod.Render(pLight)
			})
			h.Overlays().RenderAll(pLight)
		}, 1280, 780)
		ttL.SetLocale("zh-Hans")
		ttL.Frame()
		if f, err := os.Create(filepath.Join(capDir, "term_empty_light.png")); err == nil {
			_ = png.Encode(f, ttL.Image())
			_ = f.Close()
		}
	}

	// 2. 点击「新建」直接开启默认 Shell 标签页，不弹 Agent 任务弹窗，且默认收起增强工具条
	if err := tt.Click(i18n.T("t_terminal_action_new_default_tip")); err != nil {
		t.Fatalf("Click + 新建 failed: %v", err)
	}
	tt.Frame()
	if mod.ws.TaskModal.Open {
		t.Fatalf("clicking + New should directly launch default shell, not open Agent Task modal")
	}
	if len(mod.ws.Sessions) != 1 {
		t.Fatalf("expected 1 terminal tab after clicking + New, got %d", len(mod.ws.Sessions))
	}
	if mod.shouldShowLocalParityBar(mod.activeTerminalSession()) {
		t.Fatalf("expected parity toolbar auto-hidden by default for clean terminal canvas")
	}

	// 再开第 2 个标签页，验证横向标签与纯会话侧栏同步展示
	if err := tt.Click(i18n.T("t_terminal_action_new_default_tip")); err != nil {
		t.Fatalf("Click + 新建 2nd tab failed: %v", err)
	}
	tt.Frame()
	if len(mod.ws.Sessions) != 2 {
		t.Fatalf("expected 2 terminal tabs, got %d", len(mod.ws.Sessions))
	}

	if capDir := os.Getenv("CAPTURE_TERM_PURE_DIR"); capDir != "" {
		if f, err := os.Create(filepath.Join(capDir, "term_tabs_dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		pLight := uikit.PaletteFor(false)
		ttL := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pLight.Canvas)).Children(func() {
				mod.Render(pLight)
			})
			h.Overlays().RenderAll(pLight)
		}, 1280, 780)
		ttL.SetLocale("zh-Hans")
		ttL.Frame()
		if f, err := os.Create(filepath.Join(capDir, "term_tabs_light.png")); err == nil {
			_ = png.Encode(f, ttL.Image())
			_ = f.Close()
		}
	}

	// 3. 点击侧栏「分组」开关可按需显示/隐藏项目分组
	if err := tt.Click(i18n.T("t_terminal_sidebar_groups_tip")); err != nil {
		t.Fatalf("Click sidebar groups toggle on failed: %v", err)
	}
	tt.Frame()
	if !mod.cfg().Terminal.SidebarShowGroups {
		t.Fatalf("expected SidebarShowGroups toggled true")
	}
	foundGroup := false
	for _, txt := range tt.Texts() {
		if txt == "xb-platform" {
			foundGroup = true
			break
		}
	}
	if !foundGroup {
		t.Fatalf("expected project group xb-platform visible when SidebarShowGroups is enabled")
	}
	if err := tt.Click(i18n.T("t_terminal_sidebar_groups_tip")); err != nil {
		t.Fatalf("Click sidebar groups toggle off failed: %v", err)
	}
	tt.Frame()
	if mod.cfg().Terminal.SidebarShowGroups {
		t.Fatalf("expected SidebarShowGroups toggled back to false")
	}
	for _, txt := range tt.Texts() {
		if txt == "xb-platform" {
			t.Fatalf("expected project group xb-platform hidden after disabling SidebarShowGroups")
		}
	}

	// 4. 点击「侧栏」可按需收起/重新展开侧边栏并记录用户显式偏好
	if err := tt.Click(i18n.T("t_terminal_tab_sidebar_short")); err != nil {
		t.Fatalf("Click sidebar toggle off failed: %v", err)
	}
	tt.Frame()
	if mod.cfg().Terminal.ShowSidebar || !mod.cfg().Terminal.SidebarPrefSet {
		t.Fatalf("expected ShowSidebar=false and SidebarPrefSet=true after collapsing sidebar, got show=%v prefSet=%v", mod.cfg().Terminal.ShowSidebar, mod.cfg().Terminal.SidebarPrefSet)
	}
	if err := tt.Click(i18n.T("t_terminal_tab_sidebar_short")); err != nil {
		t.Fatalf("Click sidebar toggle on failed: %v", err)
	}
	tt.Frame()
	if !mod.cfg().Terminal.ShowSidebar {
		t.Fatalf("expected ShowSidebar toggled back to true")
	}

	// 5. 无关全局 BumpUI 必须保持 0 节点重建且 0 未追踪信号读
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

func TestTerminalTopTabsReachableWithManyTabsAndContextMenuSurvivesActivity(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	mod, h := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	// 本用例专项验证顶部横向标签栏在 1080px 下的滚动与右键菜单稳定性，显式收起侧栏避免与侧栏会话卡片重名定位冲突
	mod.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.ShowSidebar = false
		ac.Terminal.SidebarCollapsed = true
		ac.Terminal.SidebarPrefSet = true
	})
	for _, s := range append([]*terminalSession(nil), mod.ws.Sessions...) {
		mod.CloseTerminalSession(s.ID)
	}

	// 打开 10 个不同标题的标签页，验证最小窗口宽度 1080px 下「新建」与全部标签可达
	for i := 1; i <= 10; i++ {
		sess, err := mod.OpenEmbeddedTerminal(host.TerminalLaunchRequest{})
		if err != nil {
			t.Fatalf("OpenEmbeddedTerminal %d failed: %v", i, err)
		}
		sess.CustomTitle = "Tab-" + strconv.Itoa(i)
	}
	mod.bumpSessionsAndChrome()

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pDark.Canvas)).Children(func() {
			mod.Render(pDark)
		})
		h.Overlays().RenderAll(pDark)
	}, 1080, 780)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	newBounds, ok := tt.Find(i18n.T("t_terminal_action_new_default_tip"))
	if !ok {
		t.Fatalf("term-tab-new button not found")
	}
	if newBounds.X < 0 || newBounds.X+newBounds.W > 1080 {
		t.Fatalf("term-tab-new pushed out of 1080px viewport: bounds=%+v", newBounds)
	}
	if err := tt.Click(i18n.T("t_terminal_action_new_default_tip")); err != nil {
		t.Fatalf("clicking + New with 10 tabs failed: %v", err)
	}
	tt.Frame()
	if len(mod.ws.Sessions) != 11 {
		t.Fatalf("expected 11 tabs after clicking + New with 10 tabs open, got %d", len(mod.ws.Sessions))
	}

	// 核验最右侧的尾部标签（因 OpenEmbeddedTerminal 新会话插入队首，最右侧为 mod.ws.Sessions[len-1]）可通过横向滚动点击切换
	tailTab := mod.ws.Sessions[len(mod.ws.Sessions)-1]
	tailTitle := tailTab.displayTitle()
	tailBounds, ok := tt.Find(tailTitle)
	if !ok {
		t.Fatalf("tail tab %q not found", tailTitle)
	}
	t.Logf("1080px 11-tab layout: tail(%s)=%+v newBtn=%+v", tailTitle, tailBounds, newBounds)
	if tailBounds.X+tailBounds.W > newBounds.X {
		// 滚动横向标签栏使最右侧尾部标签进入可见区域（支持水平滚轮与垂直滚轮）
		scrollPt := ui.Point{X: newBounds.X / 2, Y: newBounds.Y + newBounds.H/2}
		tt.Scroll(scrollPt, -1600, 0)
		tt.Frame()
		tailBounds, _ = tt.Find(tailTitle)
		if tailBounds.X+tailBounds.W > newBounds.X {
			tt.Scroll(scrollPt, 1600, 0)
			tt.Frame()
			tailBounds, _ = tt.Find(tailTitle)
		}
		t.Logf("after horizontal scroll: tail(%s)=%+v newBtn=%+v", tailTitle, tailBounds, newBounds)
	}
	if tailBounds.X < 0 || tailBounds.X+tailBounds.W > newBounds.X+2 {
		t.Fatalf("expected tail tab %q reachable to the left of + New (%+v), got %+v", tailTitle, newBounds, tailBounds)
	}
	if err := tt.Click(tailTitle); err != nil {
		t.Fatalf("clicking tail tab %q failed: %v", tailTitle, err)
	}
	tt.Frame()
	if mod.ws.ActiveSessionID != tailTab.ID {
		t.Fatalf("expected tail tab %q activated on click, active=%q want=%q", tailTitle, mod.ws.ActiveSessionID, tailTab.ID)
	}

	// 核验标签右键菜单在另一个标签（以及自身）后台活动态变化后保持打开不消失
	tabA := mod.ws.Sessions[0]
	tabB := mod.ws.Sessions[1]
	// 滚回左侧确保首标签可见
	scrollPt := ui.Point{X: newBounds.X / 2, Y: newBounds.Y + newBounds.H/2}
	tt.Scroll(scrollPt, -2400, 0)
	tt.Frame()
	if ab, ok := tt.Find(tabA.displayTitle()); !ok || ab.X < 0 {
		tt.Scroll(scrollPt, 2400, 0)
		tt.Frame()
	}
	if err := tt.RightClick(tabA.displayTitle()); err != nil {
		t.Fatalf("RightClick %q failed: %v", tabA.displayTitle(), err)
	}
	tt.Frame()

	hasRename := func() bool {
		want := i18n.T("t_terminal_menu_rename_session")
		return tt.HasExactText(want)
	}
	if !hasRename() {
		t.Fatalf("expected %q context menu to open with rename item, texts=%v", tabA.displayTitle(), tt.Texts())
	}

	// 更新另一标签的后台活动态并触发刷新
	tabB.Activity = "working"
	tabB.NeedsAttention = true
	mod.bumpSessionsAndChrome()
	tt.Frame()
	if !hasRename() {
		t.Fatalf("context menu disappeared when another tab changed activity")
	}

	// 即使自身活动态刷新，外层 ButtonBase 未重建，右键菜单仍保持打开
	tabA.Activity = "working"
	mod.bumpSessionsAndChrome()
	tt.Frame()
	if !hasRename() {
		t.Fatalf("context menu disappeared when the tab updated its own activity")
	}

	if capDir := os.Getenv("CAPTURE_TERM_PURE_DIR"); capDir != "" {
		_ = os.MkdirAll(capDir, 0o755)
		tt.CloseMenu()
		tt.Frame()
		if f, err := os.Create(filepath.Join(capDir, "term_10tabs_1080_dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
}

func TestTerminalFloatingTearOutPinToggleAndReattach(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	mod, _ := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	if len(mod.ws.Sessions) == 0 {
		t.Fatal("expected demo sessions")
	}
	sess := mod.ws.Sessions[0]
	if err := mod.TearOutSession(sess.ID); err != nil {
		t.Fatalf("TearOutSession failed: %v", err)
	}
	entry := mod.ws.TearOutWindows[sess.ID]
	if entry == nil || !entry.Pinned {
		t.Fatalf("expected TearOutSession to default to pinned floating window, got %+v", entry)
	}
	tt := ui.NewTester(func() {
		mod.renderTearOutWindow(entry)
	}, 960, 600)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if _, ok := tt.Find(i18n.T("t_term_tearout_pinned")); !ok {
		t.Fatalf("expected pinned toggle button rendered in floating terminal window")
	}
	mod.ToggleTearOutPinned(sess.ID)
	tt.Frame()
	if entry.Pinned {
		t.Fatal("expected ToggleTearOutPinned to toggle Pinned=false")
	}
	mod.ReattachAllTearOutSessions()
	if len(mod.ws.TearOutWindows) != 0 {
		t.Fatalf("expected TearOutWindows empty after ReattachAllTearOutSessions")
	}
	if mod.ws.ActiveSessionID != sess.ID {
		t.Fatalf("expected reattached session active, got %q want %q", mod.ws.ActiveSessionID, sess.ID)
	}
}

func TestTerminalSplitCrossEnvPreservesWorkDirAndResolvesEnv(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	mod, h := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: `C:\Users\ssx`, IsPrimary: true}
	wslEnv := envscan.Environment{ID: "wsl:ubuntu-22.04", Kind: envscan.KindWSL, Distro: "Ubuntu-22.04", Label: "WSL Ubuntu-22.04", HomeDir: `\\wsl.localhost\Ubuntu-22.04\home\ssx`}
	h.envs = []envscan.Environment{winEnv, wslEnv}

	winProf := termkit.Profile{ID: "win-pwsh", Name: "PowerShell 7", Kind: "windows", Program: "pwsh.exe", OSFamily: "windows11", IsDefault: true}
	wslProf := termkit.Profile{ID: "wsl-ubuntu", Name: "Ubuntu-22.04", Kind: "wsl", Distro: "Ubuntu-22.04", Program: "wsl.exe", OSFamily: "ubuntu"}
	mod.ws.Profiles = []termkit.Profile{winProf, wslProf}

	sess, err := mod.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		ProfileID: winProf.ID,
		Env:       winEnv,
		WorkDir:   `D:\code\ssx\agent_deck`,
	})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal failed: %v", err)
	}
	mod.SelectTerminalSession(sess.ID)

	// 1. Windows 窗格跨环境分屏到 WSL Ubuntu：应解析 KindWSL 并保留项目路径 /mnt/d/code/ssx/agent_deck
	if err := mod.SplitActiveTerminalPane(termkit.SplitHorizontal, wslProf.ID); err != nil {
		t.Fatalf("SplitActiveTerminalPane(WSL) failed: %v", err)
	}
	wslPane := sess.activePane()
	if wslPane == nil || wslPane.Env.Kind != envscan.KindWSL || wslPane.Profile.Distro != "Ubuntu-22.04" {
		t.Fatalf("expected split pane in WSL Ubuntu-22.04, got profile=%+v env=%+v", wslPane.Profile, wslPane.Env)
	}
	if wslPane.WorkDir != "/mnt/d/code/ssx/agent_deck" {
		t.Fatalf("expected Windows->WSL workDir /mnt/d/code/ssx/agent_deck, got %q", wslPane.WorkDir)
	}

	// 2. WSL 窗格跨环境分屏回 Windows PowerShell：应解析 KindWindows 并映射回 D:\code\ssx\agent_deck
	if err := mod.SplitActiveTerminalPane(termkit.SplitVertical, winProf.ID); err != nil {
		t.Fatalf("SplitActiveTerminalPane(Win) failed: %v", err)
	}
	winPane := sess.activePane()
	if winPane == nil || winPane.Env.Kind != envscan.KindWindows || winPane.Profile.ID != winProf.ID {
		t.Fatalf("expected split pane in Windows PowerShell, got profile=%+v env=%+v", winPane.Profile, winPane.Env)
	}
	if winPane.WorkDir != `D:\code\ssx\agent_deck` {
		t.Fatalf("expected WSL->Windows workDir D:\\code\\ssx\\agent_deck, got %q", winPane.WorkDir)
	}

	// 3. WSL 原生目录切到 Windows Shell 保持 UNC 路径
	if got := adaptSplitWorkDirForProfile("/home/ssx/project", winProf, winEnv, "Ubuntu-22.04"); got != `\\wsl.localhost\Ubuntu-22.04\home\ssx\project` {
		t.Fatalf("expected WSL native dir UNC mapping, got %q", got)
	}
}

func TestTerminalRenameInputShownWhenProjectGroupCollapsedAndTabAutoFocus(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	mod, h := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ShowSidebar = true
		c.Terminal.SidebarShowGroups = true
	})
	mod.ws.Workspaces = []termkit.ProjectWorkspace{
		{ID: "proj-folded", Name: "Folded Project", Collapsed: true},
	}
	if len(mod.ws.Sessions) < 2 {
		t.Fatalf("expected >= 2 demo sessions, got %d", len(mod.ws.Sessions))
	}
	s1 := mod.ws.Sessions[0]
	s2 := mod.ws.Sessions[1]
	s1.ProjectID = "proj-folded"

	// #7: 项目分组折叠时，侧栏不渲染该会话卡片，因此顶部标签必须接管重命名输入框
	if mod.sidebarOwnsSessionRename(s1) {
		t.Fatal("expected sidebarOwnsSessionRename=false when project group is collapsed")
	}
	mod.ws.RenamingSessionID = s1.ID
	mod.ws.RenameDraft = s1.displayTitle()
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pDark.Canvas)).Children(func() {
			mod.Render(pDark)
		})
	}, 1280, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if _, ok := tt.Find(i18n.T("t_terminal_action_rename_session")); !ok {
		t.Fatal("expected top tab rename input visible when sidebar project group is collapsed")
	}

	// 展开分组后，侧栏重新接管重命名
	mod.ws.Workspaces[0].Collapsed = false
	if !mod.sidebarOwnsSessionRename(s1) {
		t.Fatal("expected sidebarOwnsSessionRename=true when project group is expanded")
	}
	mod.ws.RenamingSessionID = ""

	// 切换标签页自动聚焦新标签页内部终端（设置 PendingFocus=true）
	if ap := s2.activePane(); ap != nil {
		ap.PendingFocus = false
	}
	mod.SelectTerminalSession(s2.ID)
	if ap := s2.activePane(); ap == nil || !ap.PendingFocus {
		t.Fatal("expected SelectTerminalSession to set PendingFocus=true for unmounted target pane")
	}
}

func TestTearOutAndQuakeWindowsFollowGlobalFontSizeChanges(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	mod, h := newIsolatedTerminalModule(t, true)
	h.cfg.FontSize = 14
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	sess, err := mod.OpenEmbeddedTerminal(host.TerminalLaunchRequest{})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal failed: %v", err)
	}
	entry := &tearOutWindowEntry{Session: sess}

	var tearCtx, quakeCtx *ui.Context
	ttTear := ui.NewTesterWith(func() {
		tearCtx = ui.Current()
		mod.renderTearOutWindow(entry)
	}, 860, 520, ui.TesterOptions{Dark: true})
	t.Cleanup(ttTear.Close)
	ttTear.Frame()

	ttQuake := ui.NewTesterWith(func() {
		quakeCtx = ui.Current()
		mod.renderQuakeWindow()
	}, 860, 420, ui.TesterOptions{Dark: true})
	t.Cleanup(ttQuake.Close)
	ttQuake.Frame()

	if got := tearCtx.Theme().FontSize; got < 11.95 || got > 12.05 {
		t.Fatalf("initial tearout Theme.FontSize = %.2f, want 12.00", got)
	}
	if got := quakeCtx.Theme().FontSize; got < 11.95 || got > 12.05 {
		t.Fatalf("initial quake Theme.FontSize = %.2f, want 12.00", got)
	}

	// 打开两个副窗口的悬浮查找栏，记录字号变更前按钮文字的布局尺寸
	mod.openSessionSearch(sess)
	if mod.ws.Quake.Session != nil {
		mod.openSessionSearch(mod.ws.Quake.Session)
	}
	ttTear.Frame()
	ttQuake.Frame()

	prevLbl := i18n.T("t_codews_find_prev")
	tearFindBefore, ok := ttTear.Find(prevLbl)
	if !ok {
		t.Fatalf("expected tearout floating find bar button %q before font change", prevLbl)
	}
	quakeFindBefore, ok := ttQuake.Find(prevLbl)
	if !ok {
		t.Fatalf("expected quake floating find bar button %q before font change", prevLbl)
	}

	// 修改全局字号 14 -> 20 并触发全局刷新，已打开的浮窗与 Quake 窗菜单字号与查找栏均须同步更新。
	h.cfg.FontSize = 20
	uikit.BumpUI()
	ttTear.Frame()
	ttQuake.Frame()

	wantFS := float32(12) * (float32(20) / float32(14))
	if got := tearCtx.Theme().FontSize; got < wantFS-0.05 || got > wantFS+0.05 {
		t.Fatalf("after FontSize 14->20, tearout Theme.FontSize = %.2f, want %.2f", got, wantFS)
	}
	if got := quakeCtx.Theme().FontSize; got < wantFS-0.05 || got > wantFS+0.05 {
		t.Fatalf("after FontSize 14->20, quake Theme.FontSize = %.2f, want %.2f", got, wantFS)
	}
	tearFindAfter, ok := ttTear.Find(prevLbl)
	if !ok || tearFindAfter.W <= tearFindBefore.W+4 {
		t.Fatalf("tearout floating find bar did not scale with global font size: before=%+v after=%+v", tearFindBefore, tearFindAfter)
	}
	quakeFindAfter, ok := ttQuake.Find(prevLbl)
	if !ok || quakeFindAfter.W <= quakeFindBefore.W+4 {
		t.Fatalf("quake floating find bar did not scale with global font size: before=%+v after=%+v", quakeFindBefore, quakeFindAfter)
	}

	// 关闭后重新打开查找栏，仍必须使用更新后的新字号
	mod.closeSessionSearch(sess)
	if mod.ws.Quake.Session != nil {
		mod.closeSessionSearch(mod.ws.Quake.Session)
	}
	ttTear.Frame()
	ttQuake.Frame()
	mod.openSessionSearch(sess)
	if mod.ws.Quake.Session != nil {
		mod.openSessionSearch(mod.ws.Quake.Session)
	}
	ttTear.Frame()
	ttQuake.Frame()
	tearFindReopen, ok := ttTear.Find(prevLbl)
	if !ok || tearFindReopen.W <= tearFindBefore.W+4 {
		t.Fatalf("reopened tearout floating find bar reverted to old font size: before=%+v reopen=%+v", tearFindBefore, tearFindReopen)
	}
	quakeFindReopen, ok := ttQuake.Find(prevLbl)
	if !ok || quakeFindReopen.W <= quakeFindBefore.W+4 {
		t.Fatalf("reopened quake floating find bar reverted to old font size: before=%+v reopen=%+v", quakeFindBefore, quakeFindReopen)
	}
	if untracked := ttTear.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads in tearout window: %v", untracked)
	}
	if untracked := ttQuake.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads in quake window: %v", untracked)
	}
}
