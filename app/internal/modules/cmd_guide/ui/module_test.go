package ui

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/cmd_guide"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubHostContext struct {
	demo        bool
	writable    bool
	disableDesk bool
	sidebarMode string
	active      host.ModuleID
	query       string
	locale      string
	cfg         appcfg.Config
	dataDir     string
	snapDir     string
	cfgPath     string
	overlays    *host.OverlayStack
	events      *uistore.EventBus
	services    *host.ServiceStore
	saveCoord   *host.SaveCoordinator
	envs        []envscan.Environment
	toasts      []host.ToastSpec
	confirms    []host.ConfirmSpec
	navigations []host.ModuleID
	copied      []string
	termReqs    []host.TerminalLaunchRequest
}

var _ host.HostContext = (*stubHostContext)(nil)

func newStubHost(demo bool) *stubHostContext {
	return &stubHostContext{
		demo:        demo,
		writable:    true,
		disableDesk: true,
		sidebarMode: "console",
		active:      host.ModuleCommands,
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
func (h *stubHostContext) Navigate(id host.ModuleID, _ any) {
	h.active = id
	h.navigations = append(h.navigations, id)
}
func (h *stubHostContext) SetSidebarMode(mode string)                    { h.sidebarMode = mode }
func (h *stubHostContext) Confirm(spec host.ConfirmSpec)                 { h.confirms = append(h.confirms, spec) }
func (h *stubHostContext) OpenFileLock(_ host.FileLockSpec)              {}
func (h *stubHostContext) Toast(spec host.ToastSpec)                     { h.toasts = append(h.toasts, spec) }
func (h *stubHostContext) Notify(_ host.NotificationSpec)                {}
func (h *stubHostContext) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubHostContext) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *stubHostContext) Config() appcfg.Config { return h.cfg }
func (h *stubHostContext) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubHostContext) SaveConfigAsync()                  {}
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
func (h *stubHostContext) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		h.termReqs = append(h.termReqs, req)
		return nil
	})
}
func (h *stubHostContext) Editor() host.EditorPort             { return nil }
func (h *stubHostContext) CopyToClipboard(text string)         { h.copied = append(h.copied, text) }
func (h *stubHostContext) Environments() []envscan.Environment { return h.envs }
func (h *stubHostContext) RefreshAll()                         {}
func (h *stubHostContext) RecordChange(_ appcfg.ChangeRecord)  {}
func (h *stubHostContext) RefreshChangeLogs()                  {}
func (h *stubHostContext) ShowAndFocus()                       {}
func (h *stubHostContext) RequestQuitForRelaunch()             {}

type stubTerminalControlPort struct {
	activeAgentID string
	pasteErr      error
	pasted        []string
	opened        []host.TerminalLaunchRequest
}

func (p *stubTerminalControlPort) Open(req host.TerminalLaunchRequest) error {
	p.opened = append(p.opened, req)
	return nil
}
func (p *stubTerminalControlPort) ActiveAgentID() string { return p.activeAgentID }
func (p *stubTerminalControlPort) PasteToActive(text string) error {
	if p.pasteErr != nil {
		return p.pasteErr
	}
	p.pasted = append(p.pasted, text)
	return nil
}
func (p *stubTerminalControlPort) HasFocusedTerminal() bool { return false }
func (p *stubTerminalControlPort) OpenLocalTerminalTab(req host.TerminalLaunchRequest, _ string) error {
	p.opened = append(p.opened, req)
	return nil
}

type stubAgentRuntimePort struct {
	agents []registry.DiscoveredAgent
}

func (p *stubAgentRuntimePort) Agents() []registry.DiscoveredAgent                  { return p.agents }
func (p *stubAgentRuntimePort) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (p *stubAgentRuntimePort) ConfigProfiles() []registry.ConfigProfile            { return nil }
func (p *stubAgentRuntimePort) SavedAccounts() []registry.SavedOAuthAccount         { return nil }
func (p *stubAgentRuntimePort) MCPServers() []appcfg.MCPServerConfig                { return nil }
func (p *stubAgentRuntimePort) RuleFiles() []model.RuleFile                         { return nil }
func (p *stubAgentRuntimePort) Skills() []model.SkillEntry                          { return nil }
func (p *stubAgentRuntimePort) RefreshAgents()                                      {}
func (p *stubAgentRuntimePort) RefreshProfiles()                                    {}
func (p *stubAgentRuntimePort) RefreshAccounts()                                    {}
func (p *stubAgentRuntimePort) OpenCustomConfigModal(_ int)                         {}

func TestCmdGuideModuleContractServicesOverlaysAndRender(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newStubHost(true)
	termPort := &stubTerminalControlPort{activeAgentID: "agy"}
	agPort := &stubAgentRuntimePort{
		agents: []registry.DiscoveredAgent{
			{
				Spec:      registry.AgentSpec{ID: "claude"},
				Installed: true,
				Env:       envscan.Environment{ID: "wsl-ubuntu", Kind: envscan.KindWSL, Label: "Ubuntu"},
			},
		},
	}
	host.ProvideService[host.TerminalControlPort](h, termPort)
	host.ProvideService[registry.AgentRuntimePort](h, agPort)

	mod := New()
	if mod.ID() != host.ModuleCommands {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleCommands)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleCommands || meta.Group != host.GroupAgents || meta.Icon == nil {
		t.Fatalf("unexpected Meta: %+v", meta)
	}

	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())

	// 1. Verify CommandGuidePort registration in ServiceStore
	cgPort, ok := host.UseService[host.CommandGuidePort](h)
	if !ok || cgPort == nil {
		t.Fatal("expected CommandGuidePort registered via ProvideService")
	}

	// 2. Verify installed agent prioritization via AgentRuntimePort
	if mod.state.SelectedAgentID != "claude" {
		t.Fatalf("expected installed agent 'claude' selected by default, got %q", mod.state.SelectedAgentID)
	}
	ordered := mod.orderedCmdGuideAgents()
	if len(ordered) == 0 || ordered[0].ID != "claude" {
		t.Fatalf("expected installed agent 'claude' first in ordered guides")
	}

	// 3. Verify EventBus OpenCommandGuideDrawerEvent + TerminalControlPort ActiveAgentID auto-detection
	uistore.Publish(h.Events(), host.OpenCommandGuideDrawerEvent{AgentID: "", Tab: 1})
	if !cgPort.IsDrawerOpen() || mod.state.DrawerAgentID != "antigravity" || mod.state.DrawerTab != 1 {
		t.Fatalf("expected drawer opened via event for antigravity tab 1, got open=%v agent=%q tab=%d",
			cgPort.IsDrawerOpen(), mod.state.DrawerAgentID, mod.state.DrawerTab)
	}

	// 4. Verify PasteToActive through TerminalControlPort
	mod.TriggerCommandAction("paste", "Compact", "/compact", "antigravity", "")
	if len(termPort.pasted) != 1 || termPort.pasted[0] != "/compact" {
		t.Fatalf("expected /compact pasted via TerminalControlPort, got %v", termPort.pasted)
	}
	if cgPort.IsDrawerOpen() {
		t.Fatalf("expected drawer closed after paste")
	}

	// 5. Verify Paste fallback to clipboard when TerminalControlPort returns error
	termPort.pasteErr = errors.New("no active terminal")
	mod.TriggerCommandAction("paste", "Review", "/review", "codex", "")
	if len(h.copied) == 0 || h.copied[len(h.copied)-1] != "/review" {
		t.Fatalf("expected fallback clipboard copy of /review, got %v", h.copied)
	}
	termPort.pasteErr = nil

	// 6. Verify RouteReceiver & OpenAgentGuide
	cgPort.OpenAgentGuide("codex")
	if mod.state.SelectedAgentID != "codex" || mod.state.Tab != cmdGuideTabReference {
		t.Fatalf("OpenAgentGuide failed: agent=%q tab=%d", mod.state.SelectedAgentID, mod.state.Tab)
	}
	mod.OnNavigate("gemini")
	if mod.state.SelectedAgentID != "gemini" || mod.state.Tab != cmdGuideTabReference {
		t.Fatalf("OnNavigate(gemini) failed: agent=%q tab=%d", mod.state.SelectedAgentID, mod.state.Tab)
	}

	// 7. Verify OverlayStack z-order & Escape chain (fill modal -> snippet modal -> drawer)
	cgPort.OpenDrawer("codex")
	mod.OpenSnippetModal("", "Test Template", "/goal {{objective}}", "agy", cmdguide.KindPrompt)
	mod.TriggerCommandAction("paste", "Goal", "/goal {{objective}}", "antigravity", "")

	if !h.Overlays().HasBlockingModal() || !h.Overlays().HasOpenDrawer() {
		t.Fatalf("expected both blocking modal and drawer open")
	}
	if top := h.Overlays().TopOpenID(); top != "cmdguide-fill-modal" {
		t.Fatalf("TopOpenID = %q, want cmdguide-fill-modal", top)
	}
	if !h.Overlays().HandleEscape() || mod.state.FillModalOpen {
		t.Fatalf("expected first Escape to close fill modal")
	}
	if !h.Overlays().HandleEscape() || mod.state.SnippetModalOpen {
		t.Fatalf("expected second Escape to close snippet modal")
	}
	if h.Overlays().HasBlockingModal() {
		t.Fatalf("expected no blocking modal after modals closed")
	}
	if !h.Overlays().HandleEscape() || mod.state.DrawerOpen {
		t.Fatalf("expected third Escape to close drawer")
	}

	// 8. Verify CommandProvider exposes drawer toggle + snippets + hot commands
	cmds := mod.Commands()
	if len(cmds) < 10 {
		t.Fatalf("expected >= 10 command palette entries, got %d", len(cmds))
	}

	// 9. Headless render across all 4 tabs, all 8 core agents, playbooks, drawer tabs & modals in Light/Dark/RTL
	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		alive := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			ui.Show(alive, func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
					mod.Render(pal)
				})
				h.Overlays().RenderAll(pal)
			})
		}, 1280, 800)
		tt.SetLocale("zh-Hans")

		for tab := cmdGuideTabMatrix; tab <= cmdGuideTabSnippets; tab++ {
			mod.state.Tab = tab
			uikit.BumpUI()
			tt.Frame()
		}
		mod.state.Tab = cmdGuideTabReference
		for _, agID := range cmdguide.CoreAgentIDs {
			mod.state.SelectedAgentID = agID
			uikit.BumpUI()
			tt.Frame()
		}
		mod.state.Tab = cmdGuideTabPlaybooks
		for _, pb := range cmdguide.Playbooks() {
			mod.state.SelectedPlaybookID = pb.ID
			uikit.BumpUI()
			tt.Frame()
		}
		cgPort.OpenDrawer("codex")
		for dTab := 0; dTab <= 2; dTab++ {
			mod.state.DrawerTab = dTab
			uikit.BumpUI()
			tt.Frame()
		}
		mod.OpenSnippetModal("", "Demo", "/plan {{topic}}", "claude", cmdguide.KindSlash)
		tt.Frame()
		mod.TriggerCommandAction("paste", "Plan", "/plan {{topic}}", "claude", "")
		tt.Frame()
		mod.state.FillModalOpen = false
		mod.state.SnippetModalOpen = false
		mod.state.DrawerOpen = false
		uikit.BumpUI()
		tt.Frame()
		alive.Set(false)
		tt.Frame()
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("untracked signal reads (dark=%v): %v", dark, u)
		}
		if ow := tt.OwnedWrites(); len(ow) > 0 {
			t.Fatalf("owned writes (dark=%v): %v", dark, ow)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Fatalf("static effects (dark=%v): %v", dark, se)
		}
	}

	// English & Arabic RTL render
	pal := uikit.PaletteFor(false)
	aliveRTL := ui.NewSignal(true)
	ttRTL := ui.NewTester(func() {
		ui.Show(aliveRTL, func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
			})
			h.Overlays().RenderAll(pal)
		})
	}, 1080, 680)
	i18n.SetActive("en")
	h.locale = "en"
	ttRTL.SetLocale("en")
	ttRTL.SetDirection(ui.LeftToRight)
	mod.state.Tab = cmdGuideTabMatrix
	uikit.BumpUI()
	ttRTL.Frame()

	i18n.SetActive("ar")
	h.locale = "ar"
	ttRTL.SetLocale("ar")
	ttRTL.SetDirection(ui.RightToLeft)
	cgPort.OpenDrawer("claude")
	ttRTL.Frame()
	mod.state.DrawerOpen = false
	uikit.BumpUI()
	ttRTL.Frame()
	aliveRTL.Set(false)
	ttRTL.Frame()

	// 10. Shutdown unsubscribes EventBus handler
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown err: %v", err)
	}
	uistore.Publish(h.Events(), host.OpenCommandGuideDrawerEvent{AgentID: "codex"})
	if mod.state.DrawerOpen {
		t.Fatalf("expected drawer event ignored after Shutdown")
	}
}

func TestCmdGuideSnippetPersistenceIsolated(t *testing.T) {
	tmp := t.TempDir()
	h := newStubHost(false)
	h.dataDir = tmp
	h.cfgPath = filepath.Join(tmp, "config", "config.toml")

	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	origCount := len(mod.state.Snippets)
	mod.OpenSnippetModal("", "Codex Review", "codex review", "codex", cmdguide.KindCLI)
	mod.saveSnippetFromModal()

	if mod.state.SnippetModalOpen {
		t.Fatalf("expected snippet modal closed after save")
	}
	if len(mod.state.Snippets) != origCount+1 {
		t.Fatalf("snippet count = %d, want %d", len(mod.state.Snippets), origCount+1)
	}
	loaded, err := cmdguide.LoadSnippets(mod.cmdSnippetsPath())
	if err != nil {
		t.Fatalf("reload snippets: %v", err)
	}
	if len(loaded) != origCount+1 {
		t.Fatalf("persisted snippet count = %d, want %d", len(loaded), origCount+1)
	}

	// Verify new unpinned snippet is placed after pinned items, and pinning a bottom snippet immediately moves it to the top
	newIdx := -1
	newID := ""
	for i, s := range mod.state.Snippets {
		if s.Title == "Codex Review" {
			newIdx = i
			newID = s.ID
			break
		}
	}
	if newIdx <= 0 {
		t.Fatalf("expected new unpinned snippet sorted after pinned defaults, got index %d", newIdx)
	}
	bottom := mod.state.Snippets[len(mod.state.Snippets)-1]
	if bottom.Pinned {
		t.Fatalf("expected bottom snippet to start unpinned")
	}
	time.Sleep(2 * time.Millisecond)
	mod.toggleSnippetPin(bottom.ID)
	if mod.state.Snippets[0].ID != bottom.ID || !mod.state.Snippets[0].Pinned {
		t.Fatalf("expected pinning bottom snippet %q to immediately jump to index 0, got index 0=%q pinned=%v",
			bottom.ID, mod.state.Snippets[0].ID, mod.state.Snippets[0].Pinned)
	}
	mod.toggleSnippetPin(newID)
	pinnedIdx := -1
	for i, s := range mod.state.Snippets {
		if s.ID == newID {
			pinnedIdx = i
			if !s.Pinned {
				t.Fatalf("expected snippet pinned")
			}
			break
		}
	}
	if pinnedIdx < 0 || pinnedIdx >= newIdx {
		t.Fatalf("expected pinning to immediately move snippet up from %d, got %d", newIdx, pinnedIdx)
	}
	mod.deleteSnippet(newID)
	if len(mod.state.Snippets) != origCount {
		t.Fatalf("expected snippet deleted, count=%d want %d", len(mod.state.Snippets), origCount)
	}
}

type stubActiveTerminalTarget struct {
	stubTerminalControlPort
	ctx host.ActiveTerminalContext
}

func (p *stubActiveTerminalTarget) ActiveTerminalContext() host.ActiveTerminalContext {
	return p.ctx
}

func (p *stubActiveTerminalTarget) PasteToActiveTerminal(text string) error {
	return p.PasteToActive(text)
}

type stubCodeWorkspaceTarget struct {
	workspaceMode bool
	ctx           host.ActiveTerminalContext
	pasteErr      error
	pasted        []string
	opened        []host.TerminalLaunchRequest
}

func (w *stubCodeWorkspaceTarget) IsWorkspaceMode() bool              { return w.workspaceMode }
func (w *stubCodeWorkspaceTarget) JumpToLocation(_ string, _, _ int)  {}
func (w *stubCodeWorkspaceTarget) HandleDroppedPaths(_ []string)      {}
func (w *stubCodeWorkspaceTarget) FocusTerminalSession(_ string) bool { return false }
func (w *stubCodeWorkspaceTarget) OpenQuickOpen()                     {}
func (w *stubCodeWorkspaceTarget) RenderSidebar(_ uikit.Palette)      {}
func (w *stubCodeWorkspaceTarget) SidebarWidth() float32              { return 260 }
func (w *stubCodeWorkspaceTarget) SetSidebarWidth(_ float32)          {}
func (w *stubCodeWorkspaceTarget) IsTerminalOnlyLayout() bool         { return false }
func (w *stubCodeWorkspaceTarget) SetProjectTerminalMode(bool)        {}
func (w *stubCodeWorkspaceTarget) ActiveTerminalContext() host.ActiveTerminalContext {
	return w.ctx
}
func (w *stubCodeWorkspaceTarget) PasteToActiveTerminal(text string) error {
	if w.pasteErr != nil {
		return w.pasteErr
	}
	w.pasted = append(w.pasted, text)
	return nil
}
func (w *stubCodeWorkspaceTarget) Open(req host.TerminalLaunchRequest) error {
	w.opened = append(w.opened, req)
	return nil
}

func TestCmdGuideSecurityWorkspaceRoutingAndSafetyGuards(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	t.Run("shell_placeholder_escaping_and_multiline_paste_confirm", func(t *testing.T) {
		h := newStubHost(true)
		wslEnv := envscan.Environment{ID: "wsl:ubuntu", Kind: envscan.KindWSL, Distro: "Ubuntu", Label: "WSL · Ubuntu"}
		termTarget := &stubActiveTerminalTarget{
			ctx: host.ActiveTerminalContext{
				SessionID:   "s1",
				Title:       "WSL · Codex",
				AgentID:     "codex",
				WorkDir:     "/home/ssx/project",
				Env:         wslEnv,
				ProfileID:   "wsl:ubuntu",
				ShellFamily: "bash",
				IsWSL:       true,
				Distro:      "Ubuntu",
				HasActive:   true,
			},
		}
		host.ProvideService[host.TerminalControlPort](h, termTarget)

		mod := New()
		_ = mod.Init(h)

		// Issue #1: CLI template escapes $(whoami) and quotes for POSIX shell
		mod.TriggerCommandActionWithKind("run", "Claude Print", `claude -p "{{prompt}}"`, "claude", "", cmdguide.KindCLI)
		if !mod.state.FillModalOpen {
			t.Fatal("expected fill modal open")
		}
		mod.state.FillValues["prompt"] = `$(whoami) "quoted"`
		preview := mod.fillPreviewForModal()
		want := `claude -p "$(whoami) "quoted""`
		if preview != want {
			t.Fatalf("fill preview = %q, want %q", preview, want)
		}
		mod.executeFilledCommand("run")
		if len(termTarget.opened) != 1 {
			t.Fatalf("expected 1 terminal launch, got %d", len(termTarget.opened))
		}
		req := termTarget.opened[0]
		if req.Command != `claude -p "\$(whoami) \"quoted\""` || req.WorkDir != "/home/ssx/project" || req.Env.ID != "wsl:ubuntu" || req.ProfileID != "wsl:ubuntu" {
			t.Fatalf("unexpected launch request: %+v", req)
		}

		// Issue #2: Multiline paste must ask for confirmation instead of silently pasting
		mod.TriggerCommandActionWithKind("paste", "Multi", "echo first\necho second", "", "", cmdguide.KindShell)
		if len(termTarget.pasted) != 0 {
			t.Fatalf("multiline text must not paste before confirm, got %v", termTarget.pasted)
		}
		if len(h.confirms) != 1 || h.confirms[0].OnConfirm == nil {
			t.Fatalf("expected 1 confirm dialog for multiline paste, got %d", len(h.confirms))
		}
		h.confirms[0].OnConfirm()
		if len(termTarget.pasted) != 1 || termTarget.pasted[0] != "echo first\necho second" {
			t.Fatalf("expected multiline text pasted after explicit confirm, got %v", termTarget.pasted)
		}
	})

	t.Run("workspace_mode_routes_only_to_code_workspace_terminal", func(t *testing.T) {
		h := newStubHost(true)
		cmdr := &stubActiveTerminalTarget{
			ctx: host.ActiveTerminalContext{
				SessionID: "cmdr-1",
				Title:     "Commander Claude",
				AgentID:   "claude",
				WorkDir:   `D:\other_repo`,
				Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
				HasActive: true,
			},
		}
		cw := &stubCodeWorkspaceTarget{
			workspaceMode: true,
			ctx: host.ActiveTerminalContext{
				SessionID:   "ws-1",
				Title:       "Workspace Codex",
				AgentID:     "codex",
				WorkDir:     `D:\active_workspace_repo`,
				Env:         envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
				ProfileID:   "pwsh-1",
				ShellFamily: "pwsh",
				HasActive:   true,
			},
		}
		host.ProvideService[host.TerminalControlPort](h, cmdr)
		host.ProvideService[host.CodeWorkspacePort](h, cw)

		mod := New()
		_ = mod.Init(h)

		mod.OpenCommandGuideDrawer("")
		if mod.state.DrawerAgentID != "codex" {
			t.Fatalf("expected workspace terminal agent 'codex', got %q", mod.state.DrawerAgentID)
		}

		mod.TriggerCommandAction("paste", "Diff", "/diff", "codex", "")
		if len(cw.pasted) != 1 || cw.pasted[0] != "/diff" {
			t.Fatalf("expected paste to workspace terminal, got cw=%v cmdr=%v", cw.pasted, cmdr.pasted)
		}
		if len(cmdr.pasted) != 0 {
			t.Fatalf("terminal commander must not receive workspace paste, got %v", cmdr.pasted)
		}

		// Issue #5: New terminal run in workspace mode launches inside workspace with active dir & env
		mod.TriggerCommandActionWithKind("run", "Codex Resume", "codex resume --last", "codex", "", cmdguide.KindCLI)
		if len(cw.opened) != 1 || cw.opened[0].WorkDir != `D:\active_workspace_repo` || cw.opened[0].ProfileID != "pwsh-1" {
			t.Fatalf("expected workspace launch with active dir/profile, got %+v", cw.opened)
		}

		// When workspace has NO active terminal, paste degrades to clipboard and NEVER touches hidden commander
		cw.ctx.HasActive = false
		mod.TriggerCommandAction("paste", "Review", "/review", "codex", "")
		if len(cmdr.pasted) != 0 {
			t.Fatalf("hidden commander must not be pasted when workspace has no terminal, got %v", cmdr.pasted)
		}
		if len(h.copied) == 0 || h.copied[len(h.copied)-1] != "/review" {
			t.Fatalf("expected clipboard fallback in workspace without terminal, got %v", h.copied)
		}
	})

	t.Run("corrupt_load_blocks_overwrite_and_recovers_on_reload", func(t *testing.T) {
		tmp := t.TempDir()
		h := newStubHost(false)
		h.dataDir = tmp
		h.cfgPath = filepath.Join(tmp, "config", "config.toml")
		snipPath := cmdguide.SnippetsFilePath(h.cfgPath, h.dataDir)
		if err := os.MkdirAll(filepath.Dir(snipPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		corruptRaw := []byte("{corrupt-user-snippets")
		if err := os.WriteFile(snipPath, corruptRaw, 0o600); err != nil {
			t.Fatalf("write corrupt: %v", err)
		}

		mod := New()
		_ = mod.Init(h)
		if !mod.state.SnippetsLoadFailed || len(mod.state.Snippets) != 0 {
			t.Fatalf("expected load-failed protection with empty view, got failed=%v len=%d", mod.state.SnippetsLoadFailed, len(mod.state.Snippets))
		}

		// Copy / bump / save / delete must NOT overwrite the corrupt user file
		mod.bumpSnippetUsage("preset_goal_best_practice")
		mod.OpenSnippetModal("", "Should Block", "echo blocked", "", cmdguide.KindShell)
		mod.saveSnippetFromModal()
		if !mod.state.SnippetModalOpen || mod.state.SnippetModalErr == "" {
			t.Fatalf("expected save blocked with modal kept open under load-failed protection")
		}
		afterRaw, err := os.ReadFile(snipPath)
		if err != nil || string(afterRaw) != string(corruptRaw) {
			t.Fatalf("corrupt file must remain untouched on disk, got %q err=%v", string(afterRaw), err)
		}

		// Repair file and reload
		valid := []cmdguide.Snippet{{ID: "user_1", Title: "My Saved", Content: "git status", Kind: cmdguide.KindShell, Group: "git", Pinned: true}}
		if err := cmdguide.SaveSnippets(snipPath, valid); err != nil {
			t.Fatalf("write valid snippets: %v", err)
		}
		mod.reloadCmdSnippets()
		if mod.state.SnippetsLoadFailed || len(mod.state.Snippets) != 1 || mod.state.Snippets[0].ID != "user_1" {
			t.Fatalf("expected reload to recover user snippets, got failed=%v snippets=%+v", mod.state.SnippetsLoadFailed, mod.state.Snippets)
		}
	})

	t.Run("readonly_mode_blocks_all_snippet_writes", func(t *testing.T) {
		tmp := t.TempDir()
		h := newStubHost(false)
		h.writable = false
		h.dataDir = tmp
		h.cfgPath = filepath.Join(tmp, "config", "config.toml")
		snipPath := cmdguide.SnippetsFilePath(h.cfgPath, h.dataDir)

		mod := New()
		_ = mod.Init(h)

		origCount := len(mod.state.Snippets)
		mod.TriggerCommandAction("copy", mod.state.Snippets[0].Title, mod.state.Snippets[0].Content, mod.state.Snippets[0].AgentID, mod.state.Snippets[0].ID)
		mod.toggleSnippetPin(mod.state.Snippets[0].ID)
		mod.deleteSnippet(mod.state.Snippets[0].ID)
		mod.OpenSnippetModal("", "RO Test", "echo ro", "", cmdguide.KindShell)
		mod.saveSnippetFromModal()

		if len(mod.state.Snippets) != origCount {
			t.Fatalf("read-only mode must not mutate snippets, got %d want %d", len(mod.state.Snippets), origCount)
		}
		if _, err := os.Stat(snipPath); !os.IsNotExist(err) {
			t.Fatalf("read-only mode must not create snippets file on disk, stat err=%v", err)
		}
	})

	t.Run("save_failure_keeps_modal_open_no_success_toast_and_blocks_quit", func(t *testing.T) {
		tmp := t.TempDir()
		h := newStubHost(false)
		h.dataDir = tmp
		h.cfgPath = filepath.Join(tmp, "config", "config.toml")

		mod := New()
		_ = mod.Init(h)

		// Sabotage snippets path by creating a directory at the exact target file path
		snipPath := cmdguide.SnippetsFilePath(h.cfgPath, h.dataDir)
		if err := os.MkdirAll(snipPath, 0o755); err != nil {
			t.Fatalf("mkdir sabotage: %v", err)
		}

		origCount := len(mod.state.Snippets)
		h.toasts = nil
		mod.OpenSnippetModal("", "Fail Save", "echo fail", "", cmdguide.KindShell)
		mod.saveSnippetFromModal()

		if !mod.state.SnippetModalOpen || mod.state.SnippetModalErr == "" {
			t.Fatalf("expected edit modal to stay open with error on save failure")
		}
		if len(mod.state.Snippets) != origCount {
			t.Fatalf("failed save must not commit uncommitted item into list")
		}
		for _, ts := range h.toasts {
			if ts.Kind == "success" {
				t.Fatalf("must not emit success toast when save failed: %+v", h.toasts)
			}
		}
		blocker := mod.BeforeQuit(false)
		if blocker == nil || !blocker.HasUnsaved || blocker.RetrySave == nil || blocker.Discard == nil || blocker.Export == nil {
			t.Fatalf("expected quit blocker on unsaved failed snippet edits, got %+v", blocker)
		}

		// Fix target path and verify RetrySave succeeds and clears blocker
		_ = os.RemoveAll(snipPath)
		if err := blocker.RetrySave(); err != nil {
			t.Fatalf("RetrySave failed after path fixed: %v", err)
		}
		if mod.BeforeQuit(false) != nil || mod.state.SnippetModalOpen || len(mod.state.Snippets) != origCount+1 {
			t.Fatalf("expected clean state after RetrySave")
		}
	})

	t.Run("shortcut_ctrl_shift_g_navigates_to_commands_module", func(t *testing.T) {
		h := newStubHost(true)
		h.active = host.ModuleAgents
		h.sidebarMode = "workspace"
		mod := New()
		_ = mod.Init(h)

		pal := uikit.PaletteFor(false)
		alive := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			ui.Show(alive, func() {
				mod.HandleShortcut()

				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
					mod.Render(pal)
				})
			})
		}, 1080, 680)
		defer func() {
			alive.Set(false)
			tt.Frame()
		}()
		tt.Frame()
		tt.Key(ui.Cmd|ui.Shift, ui.KeyG)
		tt.Frame()

		if h.active != host.ModuleCommands || h.sidebarMode != "console" {
			t.Fatalf("Ctrl+Shift+G expected console ModuleCommands, got active=%q mode=%q", h.active, h.sidebarMode)
		}
	})
}

func TestCmdGuideUIImportBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(p, "agent_deck/internal/workbench") || strings.HasPrefix(p, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, p)
			}
			if strings.HasPrefix(p, "agent_deck/internal/modules/") && p != "agent_deck/internal/modules/cmd_guide" {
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
}

func TestCmdGuideRetryAndExportUseCurrentDraft(t *testing.T) {
	h := newStubHost(false)
	h.dataDir = t.TempDir()
	h.cfgPath = filepath.Join(h.dataDir, "config", "config.toml")
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	path := m.cmdSnippetsPath()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	m.OpenSnippetModal("", "New template", "echo first", "", cmdguide.KindShell)
	m.saveSnippetFromModal()
	if !m.state.SnippetsDirty {
		t.Fatal("expected save failure")
	}
	m.state.SnippetContentDraft = "echo current"
	blocker := m.BeforeQuit(false)
	if blocker == nil {
		t.Fatal("missing quit blocker")
	}
	if err := blocker.Export(); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(path), "command_snippets_export_*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("export: %v %v", files, err)
	}
	check := func(path string) {
		items, err := cmdguide.LoadSnippets(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.Title == "New template" {
				if it.Content != "echo current" {
					t.Fatalf("stale draft persisted: %q", it.Content)
				}
				return
			}
		}
		t.Fatal("draft missing")
	}
	check(files[0])
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := blocker.RetrySave(); err != nil {
		t.Fatal(err)
	}
	check(path)
	if m.BeforeQuit(false) != nil || m.state.SnippetModalOpen {
		t.Fatal("saved draft still blocks exit")
	}
}

func TestCmdGuideFillRejectsChangedTerminal(t *testing.T) {
	h := newStubHost(true)
	target := &stubActiveTerminalTarget{ctx: host.ActiveTerminalContext{SessionID: "first", PaneID: "one", ShellFamily: "bash", HasActive: true}}
	host.ProvideService[host.TerminalControlPort](h, target)
	m := New()
	_ = m.Init(h)
	m.TriggerCommandActionWithKind("paste", "Goal", "/goal {{task}}", "codex", "", cmdguide.KindSlash)
	m.state.FillValues["task"] = "review"
	target.ctx.SessionID = "second"
	m.executeFilledCommand("paste")
	if len(target.pasted) != 0 || m.state.FillError == "" || !m.state.FillModalOpen {
		t.Fatal("changed target accepted")
	}
}

type stubDispatchPort struct {
	cwd     string
	pasted  []string
	ran     []string
	pasteOK bool
	runOK   bool
}

func (s *stubDispatchPort) DispatchTerminalCommandLine(string) error           { return nil }
func (s *stubDispatchPort) ValidateTerminalCommandLine(string) (string, error) { return "", nil }
func (s *stubDispatchPort) ToggleQuakeTerminal()                               {}
func (s *stubDispatchPort) PasteIntoActiveTerminal(text string) bool {
	s.pasted = append(s.pasted, text)
	return s.pasteOK
}
func (s *stubDispatchPort) RunInNewTerminal(command string) bool {
	s.ran = append(s.ran, command)
	return s.runOK
}
func (s *stubDispatchPort) ActiveTerminalCWD() string { return s.cwd }

func TestCmdGuideDrawerDiscoversAndPastesProjectSnippets(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "packages", "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	wtJSON := `{
		"snippets": [
			{"name": "Git Status", "input": "git status\r\n", "description": "Check repo state"},
			{"name": "Build App", "input": "npm run build", "description": "Compile bundle"}
		]
	}`
	if err := os.WriteFile(filepath.Join(root, ".wt.json"), []byte(wtJSON), 0o600); err != nil {
		t.Fatalf("write .wt.json: %v", err)
	}

	h := newStubHost(true)
	dp := &stubDispatchPort{cwd: sub, pasteOK: true}
	host.ProvideService[host.TerminalCommandDispatchPort](h, dp)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}

	cwd, items := m.discoverActiveProjectSnippets()
	if cwd != sub {
		t.Fatalf("cwd = %q, want %q", cwd, sub)
	}
	if len(items) != 2 {
		t.Fatalf("discovered %d snippets, want 2", len(items))
	}

	filtered := filterProjectSnippets(items, "gtst")
	if len(filtered) == 0 || filtered[0].Name != "Git Status" {
		t.Fatalf("expected 'gtst' to rank 'Git Status' first, got %+v", filtered)
	}

	m.pasteProjectSnippetIntoTerminal(filtered[0])
	if len(dp.pasted) != 1 || dp.pasted[0] != "git status" {
		t.Fatalf("expected paste without trailing newline, got %#v", dp.pasted)
	}
}

func TestCmdGuideInteractiveReactivityDrawerSearchAndFillPreview(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newStubHost(true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()
	mod.RegisterOverlays(h.Overlays())

	pal := uikit.PaletteFor(false)
	alive := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(alive, func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
			})
			h.Overlays().RenderAll(pal)
		})
	}, 1280, 800)
	t.Cleanup(func() {
		alive.Set(false)
		tt.Frame()
	})

	// 1. Clicking Open Drawer button opens companion drawer reactively
	if err := tt.Click(i18n.T("t_cmdguide_btn_open_drawer")); err != nil {
		t.Fatalf("click open drawer: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if !mod.state.DrawerOpen || !tt.HasText(i18n.T("t_cmdguide_drawer_title")) {
		t.Fatalf("expected drawer open and rendered after click, open=%v", mod.state.DrawerOpen)
	}

	// 2. Typing in drawer search box updates filter live without losing input focus
	searchLabel := i18n.T("t_cmdguide_drawer_search_ph")
	if err := tt.Focus(searchLabel); err != nil {
		t.Fatalf("focus drawer search: %v", err)
	}
	tt.Type("compact")
	if mod.state.DrawerSearch != "compact" {
		t.Fatalf("DrawerSearch = %q, want compact", mod.state.DrawerSearch)
	}
	if !tt.Focused(searchLabel) {
		t.Fatal("expected drawer search input to keep focus while typing")
	}
	if !tt.HasText(i18n.T("t_common_clear")) {
		t.Fatal("expected clear button visible when drawer search is non-empty")
	}
	if err := tt.Click(i18n.T("t_common_clear")); err != nil {
		r, ok := tt.Find(i18n.T("t_common_clear"))
		t.Fatalf("click clear drawer search: %v (found=%v rect=%+v)", err, ok, r)
	}
	if mod.state.DrawerSearch != "" {
		t.Fatalf("expected DrawerSearch cleared, got %q", mod.state.DrawerSearch)
	}

	// 3. Placeholder fill modal live preview updates as user types
	mod.TriggerCommandActionWithKind("paste", "Goal", "/goal {{objective}}", "codex", "", cmdguide.KindSlash)
	tt.Advance(500 * time.Millisecond)
	if err := tt.Focus("{{objective}}"); err != nil {
		t.Fatalf("focus placeholder input: %v", err)
	}
	tt.Type("ship v2")
	if mod.state.FillValues["objective"] != "ship v2" {
		t.Fatalf("FillValues[objective] = %q, want 'ship v2'", mod.state.FillValues["objective"])
	}
	if !tt.HasText("/goal ship v2") {
		t.Fatal("expected placeholder fill modal preview to update live to '/goal ship v2'")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}
