package ui

import (
	"context"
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

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubMCPSyncHost struct {
	cfg           appcfg.Config
	dataDir       string
	snapDir       string
	activeMod     host.ModuleID
	query         string
	demo          bool
	envs          []envscan.Environment
	overlays      *host.OverlayStack
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveCoord     *host.SaveCoordinator
	toasts        []host.ToastSpec
	confirms      []host.ConfirmSpec
	changes       []appcfg.ChangeRecord
	copiedTexts   []string
	saveCfgCalled int
	quitRequested int
	updateHook    func(func())
}

func newStubMCPSyncHost(demo bool) *stubMCPSyncHost {
	return &stubMCPSyncHost{
		cfg:       appcfg.DefaultConfig(),
		activeMod: host.ModuleMCP,
		demo:      demo,
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11 (24H2)", OSFamily: "windows11", HomeDir: `C:\Users\demo`, IsPrimary: true},
			{ID: "wsl:ubuntu-24.04:demo", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL · Ubuntu 24.04", OSFamily: "ubuntu", HomeDir: "/home/demo"},
		},
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

var _ host.HostContext = (*stubMCPSyncHost)(nil)

func (h *stubMCPSyncHost) ActiveModule() host.ModuleID      { return h.activeMod }
func (h *stubMCPSyncHost) Navigate(id host.ModuleID, _ any) { h.activeMod = id }
func (h *stubMCPSyncHost) SetSidebarMode(_ string)          {}
func (h *stubMCPSyncHost) Confirm(spec host.ConfirmSpec)    { h.confirms = append(h.confirms, spec) }
func (h *stubMCPSyncHost) OpenFileLock(_ host.FileLockSpec) {
}
func (h *stubMCPSyncHost) Toast(spec host.ToastSpec) { h.toasts = append(h.toasts, spec) }
func (h *stubMCPSyncHost) Notify(_ host.NotificationSpec) {
}
func (h *stubMCPSyncHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubMCPSyncHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	if h.updateHook != nil {
		h.updateHook(fn)
		return
	}
	fn()
}
func (h *stubMCPSyncHost) Config() appcfg.Config { return h.cfg }
func (h *stubMCPSyncHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubMCPSyncHost) SaveConfigAsync()                    { h.saveCfgCalled++ }
func (h *stubMCPSyncHost) Layout() appcfg.DataLayout           { return appcfg.DataLayout{Root: h.dataDir} }
func (h *stubMCPSyncHost) DataDir() string                     { return h.dataDir }
func (h *stubMCPSyncHost) SnapDir() string                     { return h.snapDir }
func (h *stubMCPSyncHost) ConfigPath() string                  { return "" }
func (h *stubMCPSyncHost) Hub() *storage.Hub                   { return nil }
func (h *stubMCPSyncHost) Writable() bool                      { return true }
func (h *stubMCPSyncHost) IsDemo() bool                        { return h.demo }
func (h *stubMCPSyncHost) IsDev() bool                         { return false }
func (h *stubMCPSyncHost) DisableDesktop() bool                { return true }
func (h *stubMCPSyncHost) IsRTL() bool                         { return false }
func (h *stubMCPSyncHost) IsCJK() bool                         { return false }
func (h *stubMCPSyncHost) EffectiveLocale() string             { return "en" }
func (h *stubMCPSyncHost) StartedAt() time.Time                { return time.Now() }
func (h *stubMCPSyncHost) Query() string                       { return h.query }
func (h *stubMCPSyncHost) SetQuery(q string)                   { h.query = q }
func (h *stubMCPSyncHost) Window() *mygo.Window                { return nil }
func (h *stubMCPSyncHost) Overlays() *host.OverlayStack        { return h.overlays }
func (h *stubMCPSyncHost) Events() *uistore.EventBus           { return h.events }
func (h *stubMCPSyncHost) Services() *host.ServiceStore        { return h.services }
func (h *stubMCPSyncHost) SaveQueues() *host.SaveCoordinator   { return h.saveCoord }
func (h *stubMCPSyncHost) Terminal() host.TerminalPort         { return nil }
func (h *stubMCPSyncHost) Editor() host.EditorPort             { return nil }
func (h *stubMCPSyncHost) CopyToClipboard(text string)         { h.copiedTexts = append(h.copiedTexts, text) }
func (h *stubMCPSyncHost) Environments() []envscan.Environment { return h.envs }
func (h *stubMCPSyncHost) RefreshAll()                         {}
func (h *stubMCPSyncHost) RecordChange(rec appcfg.ChangeRecord) {
	h.changes = append(h.changes, rec)
}
func (h *stubMCPSyncHost) RefreshChangeLogs()      {}
func (h *stubMCPSyncHost) ShowAndFocus()           {}
func (h *stubMCPSyncHost) RequestQuitForRelaunch() { h.quitRequested++ }

func TestMCPSyncBothFeaturesSharedControllerAndOverlays(t *testing.T) {
	h := newStubMCPSyncHost(true)
	reg := host.NewFeatureRegistry()

	fMCP := NewMCPFeature()
	fRules := NewRulesFeature()
	reg.Register(fMCP)
	reg.Register(fRules)

	if err := reg.InitAll(h); err != nil {
		t.Fatalf("InitAll failed: %v", err)
	}
	if fMCP.Controller() != fRules.Controller() {
		t.Fatal("expected MCPFeature and RulesFeature to share the same Controller via HostContext")
	}

	if fMCP.ID() != host.ModuleMCP || fRules.ID() != host.ModuleRules {
		t.Fatalf("unexpected IDs: %q, %q", fMCP.ID(), fRules.ID())
	}
	if got := fMCP.Meta().Badge(); got != "4" {
		t.Fatalf("MCP badge = %q, want 4", got)
	}
	if got := fRules.Meta().Badge(); got != "6" {
		t.Fatalf("Rules badge = %q, want 6", got)
	}

	reg.RegisterAllOverlays(h.Overlays())
	if h.Overlays().Len() != 7 {
		t.Fatalf("expected 7 overlays registered, got %d", h.Overlays().Len())
	}

	// Verify all MCP + Rules overlays open and close via Escape
	ctrl := fMCP.Controller()
	ctrl.OpenAddMCPModal()
	if h.Overlays().TopOpenID() != "mcp_editor_modal" {
		t.Fatalf("expected mcp_editor_modal top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close mcp_editor_modal")
	}

	ctrl.OpenPasteMCPModal()
	if h.Overlays().TopOpenID() != "mcp_paste_modal" {
		t.Fatalf("expected mcp_paste_modal top, got %q", h.Overlays().TopOpenID())
	}
	_ = h.Overlays().HandleEscape()

	ctrl.OpenTemplateMCPModal()
	if h.Overlays().TopOpenID() != "mcp_template_modal" {
		t.Fatalf("expected mcp_template_modal top, got %q", h.Overlays().TopOpenID())
	}
	_ = h.Overlays().HandleEscape()

	ctrl.OpenHooksSecurityModal()
	if h.Overlays().TopOpenID() != "mcp_hooks_security_modal" {
		t.Fatalf("expected mcp_hooks_security_modal top, got %q", h.Overlays().TopOpenID())
	}
	_ = h.Overlays().HandleEscape()

	ctrl.OpenNewSkillModal()
	if h.Overlays().TopOpenID() != "rules_new_skill_modal" {
		t.Fatalf("expected rules_new_skill_modal top, got %q", h.Overlays().TopOpenID())
	}
	_ = h.Overlays().HandleEscape()

	ctrl.OpenSyncAllMCPPreview()
	if h.Overlays().TopOpenID() != "mcp_sync_preview_modal" {
		t.Fatalf("expected mcp_sync_preview_modal top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close mcp_sync_preview_modal")
	}

	// Add MCP via modal commit
	ctrl.OpenAddMCPModal()
	ctrl.mcpModal.Name = "custom_fetch"
	ctrl.mcpModal.Transport = "http"
	ctrl.mcpModal.URL = "https://mcp.example.com"
	ctrl.mcpModal.HeadersText = "Authorization: Bearer sk-secret-1234"
	ctrl.commitMCPModal()
	if ctrl.mcpModal.Open || len(ctrl.MCPServers()) != 5 {
		t.Fatalf("expected 5 MCP servers after add, got %d (open=%v)", len(ctrl.MCPServers()), ctrl.mcpModal.Open)
	}

	// Commands & Shutdown
	if cmds := reg.CollectCommands(); len(cmds) < 6 {
		t.Fatalf("expected >=6 combined commands, got %d", len(cmds))
	}
	if err := reg.ShutdownAll(context.Background()); err != nil {
		t.Fatalf("ShutdownAll failed: %v", err)
	}
}

func TestRulesUnsavedDraftQuitBlockerAndCrossAgentSync(t *testing.T) {
	h := newStubMCPSyncHost(true)
	reg := host.NewFeatureRegistry()
	fMCP, fRules := NewFeaturePair()
	reg.Register(fMCP)
	reg.Register(fRules)
	if err := reg.InitAll(h); err != nil {
		t.Fatalf("InitAll failed: %v", err)
	}
	reg.RegisterAllOverlays(h.Overlays())

	ctrl := fRules.Controller()
	if reg.HasUnsavedDrafts() {
		t.Fatal("expected no unsaved drafts initially")
	}
	if blockers := reg.CollectQuitBlockers(false); len(blockers) != 0 {
		t.Fatalf("expected 0 quit blockers initially, got %d", len(blockers))
	}

	// Modify currently selected rule buffer
	if ctrl.ruleBuf == nil {
		t.Fatal("expected initial rule buffer selected")
	}
	ctrl.ruleBuf.Reset("# Updated CLAUDE.md\nAlways write tests.\n")
	if !fRules.HasUnsavedDrafts() || !reg.HasUnsavedDrafts() {
		t.Fatal("expected HasUnsavedDrafts() == true after buffer edit")
	}

	// BeforeQuit must return exactly one QuitBlocker for ModuleRules and open quit guard modal
	blockers := reg.CollectQuitBlockers(false)
	if len(blockers) != 1 || blockers[0].ModuleID != host.ModuleRules || !blockers[0].HasUnsaved {
		t.Fatalf("unexpected quit blockers: %+v", blockers)
	}
	if h.Overlays().TopOpenID() != "rules_draft_quit_modal" {
		t.Fatalf("expected rules_draft_quit_modal open, got %q", h.Overlays().TopOpenID())
	}

	// RetrySave saves the draft and clears the blocker
	if err := blockers[0].RetrySave(); err != nil {
		t.Fatalf("RetrySave failed: %v", err)
	}
	if fRules.HasUnsavedDrafts() || len(reg.CollectQuitBlockers(false)) != 0 {
		t.Fatal("expected unsaved drafts cleared after RetrySave")
	}

	// Cross-agent rule sync updates target rule files in demo mode
	src := ctrl.RuleFiles()[0]
	cands := ctrl.ruleSyncCandidatesFor(src)
	if len(cands) < 1 {
		t.Fatalf("expected >=1 rule sync target, got %d", len(cands))
	}
	ctrl.syncSelectedRuleToTargets(src, cands[:1])
	updatedTarget := ctrl.RuleFiles()[1]
	if updatedTarget.Content != "# Updated CLAUDE.md\nAlways write tests.\n" {
		t.Fatalf("expected synced target content updated, got %q", updatedTarget.Content)
	}

	// Edit again and test Discard path
	ctrl.ruleBuf.Reset("# Discarded edit\n")
	blockers2 := reg.CollectQuitBlockers(false)
	if len(blockers2) != 1 {
		t.Fatalf("expected 1 blocker before Discard, got %d", len(blockers2))
	}
	blockers2[0].Discard()
	if fRules.HasUnsavedDrafts() || len(reg.CollectQuitBlockers(false)) != 0 {
		t.Fatal("expected unsaved drafts cleared after Discard")
	}
}

func TestHeadlessRenderMCPAndRulesAllTabsAndModals(t *testing.T) {
	h := newStubMCPSyncHost(true)
	reg := host.NewFeatureRegistry()
	fMCP, fRules := NewFeaturePair()
	reg.Register(fMCP)
	reg.Register(fRules)
	if err := reg.InitAll(h); err != nil {
		t.Fatalf("InitAll failed: %v", err)
	}
	reg.RegisterAllOverlays(h.Overlays())

	ctrl := fMCP.Controller()
	ctrl.auditAllMCPAsync()
	ctrl.ruleSyncOpen = true

	// Light & Dark headless rendering across all MCP & Rules sub-tabs
	for _, dark := range []bool{false, true} {
		p := uikit.PaletteFor(dark)
		for mcpTab := 0; mcpTab <= 1; mcpTab++ {
			ctrl.mcpTab = mcpTab
			tt := ui.NewTester(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					fMCP.Render(p)
				})
				h.Overlays().RenderAll(p)
			}, 1280, 800)
			tt.Frame()
		}
		for rulesTab := 0; rulesTab <= 3; rulesTab++ {
			ctrl.rulesTab = rulesTab
			tt := ui.NewTester(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					fRules.Render(p)
				})
				h.Overlays().RenderAll(p)
			}, 1280, 800)
			tt.Frame()
		}
	}

	// Open all modals and render without panics
	ctrl.ruleBuf.Reset("# Dirty rule for modal\n")
	ctrl.OpenAddMCPModal()
	ctrl.OpenPasteMCPModal()
	ctrl.OpenTemplateMCPModal()
	ctrl.OpenHooksSecurityModal()
	ctrl.OpenNewSkillModal()
	ctrl.OpenSyncAllMCPPreview()
	ctrl.OpenRuleDraftQuitModal()

	p := uikit.PaletteFor(false)
	ttModals := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			fMCP.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 800)
	ttModals.Frame()
}

type stubRemoteDiscoveryProvider struct {
	snap registry.RemoteDiscoverySnapshot
}

func (s *stubRemoteDiscoveryProvider) RemoteSnapshot() registry.RemoteDiscoverySnapshot {
	return s.snap
}

func TestRulesRuntimePortRefreshAndRemoteHostSync(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatalf("mkdir .claude: %v", err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "CLAUDE.md"), []byte("# Local Claude Rule\n"), 0o600); err != nil {
		t.Fatalf("write CLAUDE.md: %v", err)
	}

	h := newStubMCPSyncHost(false)
	h.envs = nil // start empty; environments arrive via RefreshRequestedEvent

	remoteEnv := envscan.Environment{ID: "ssh:prod-01", Kind: envscan.KindSSH, Label: "SSH · prod-01"}
	remoteProv := &stubRemoteDiscoveryProvider{
		snap: registry.RemoteDiscoverySnapshot{
			Envs: []envscan.Environment{remoteEnv},
			Rules: []model.RuleFile{
				{
					ID:        "ssh:prod-01:claude:claude_md",
					AgentID:   "claude",
					AgentName: "Claude Code",
					EnvID:     remoteEnv.ID,
					EnvLabel:  remoteEnv.Label,
					Path:      "ssh://prod-01/home/ops/.claude/CLAUDE.md",
					Exists:    true,
					Content:   "# Remote Prod Rule\n",
				},
			},
			MCPServers: []appcfg.MCPServerConfig{
				{
					ID:            "remote-github",
					Name:          "remote-github",
					Transport:     "stdio",
					Command:       "npx",
					Args:          []string{"-y", "@mcp/github"},
					EnabledAgents: map[string]bool{"claude": true},
				},
			},
		},
	}
	host.ProvideService[registry.RemoteDiscoveryProvider](h, remoteProv)

	fMCP, fRules := NewFeaturePair()
	if err := fMCP.Init(h); err != nil {
		t.Fatalf("MCPFeature.Init failed: %v", err)
	}
	if err := fRules.Init(h); err != nil {
		t.Fatalf("RulesFeature.Init failed: %v", err)
	}

	// 1. RulesRuntimePort registered on HostContext ServiceStore
	port, ok := host.UseService[host.RulesRuntimePort](h)
	if !ok || port == nil {
		t.Fatal("expected host.RulesRuntimePort registered in ServiceStore")
	}

	// 2. RefreshRequestedEvent discovers local rules from ev.Environments and merges remote snapshot
	localEnv := envscan.Environment{
		ID:        "windows",
		Kind:      envscan.KindWindows,
		Label:     "Windows Local",
		HomeDir:   homeDir,
		IsPrimary: true,
	}
	uistore.Publish(h.Events(), host.RefreshRequestedEvent{
		At:           time.Now(),
		Environments: []envscan.Environment{localEnv},
		Initial:      true,
	})

	rules := port.RuleFiles()
	hasLocal, hasRemote := false, false
	for _, rf := range rules {
		if rf.EnvID == "windows" && rf.Exists {
			hasLocal = true
		}
		if rf.ID == "ssh:prod-01:claude:claude_md" && rf.EnvID == remoteEnv.ID {
			hasRemote = true
		}
	}
	if !hasLocal || !hasRemote {
		t.Fatalf("expected both local and remote rules after RefreshRequestedEvent, hasLocal=%v hasRemote=%v rules=%+v", hasLocal, hasRemote, rules)
	}
	mcps := port.MCPServers()
	foundRemoteMCP := false
	for _, srv := range mcps {
		if srv.ID == "remote-github" {
			foundRemoteMCP = true
		}
	}
	if !foundRemoteMCP {
		t.Fatalf("expected remote MCP merged after RefreshRequestedEvent, got %+v", mcps)
	}

	// 3. RemoteHostSyncEvent merges updated remote rules for a second SSH host without wiping local or prod-01 rules
	remoteEnv2 := envscan.Environment{ID: "ssh:gpu-02", Kind: envscan.KindSSH, Label: "SSH · gpu-02"}
	remoteProv.snap.MCPServers = append(remoteProv.snap.MCPServers, appcfg.MCPServerConfig{
		ID:        "gpu-metrics-mcp",
		Name:      "gpu-metrics-mcp",
		Transport: "http",
		URL:       "http://127.0.0.1:9001/mcp",
	})
	uistore.Publish(h.Events(), host.RemoteHostSyncEvent{
		Env: remoteEnv2,
		Rules: []model.RuleFile{
			{
				ID:        "ssh:gpu-02:codex:agents_md",
				AgentID:   "codex",
				AgentName: "Codex CLI",
				EnvID:     remoteEnv2.ID,
				EnvLabel:  remoteEnv2.Label,
				Path:      "ssh://gpu-02/home/ops/.codex/AGENTS.md",
				Exists:    true,
				Content:   "# GPU-02 Codex Rule\n",
			},
		},
	})

	rulesAfter := port.RuleFiles()
	foundLocal, foundProd1, foundGPU2 := false, false, false
	for _, rf := range rulesAfter {
		if rf.EnvID == "windows" && rf.Exists {
			foundLocal = true
		}
		if rf.ID == "ssh:prod-01:claude:claude_md" {
			foundProd1 = true
		}
		if rf.ID == "ssh:gpu-02:codex:agents_md" {
			foundGPU2 = true
		}
	}
	if !foundLocal || !foundProd1 || !foundGPU2 {
		t.Fatalf("expected local + prod-01 + gpu-02 rules preserved, got local=%v prod1=%v gpu2=%v", foundLocal, foundProd1, foundGPU2)
	}
	foundGPU2MCP := false
	for _, srv := range port.MCPServers() {
		if srv.ID == "gpu-metrics-mcp" {
			foundGPU2MCP = true
		}
	}
	if !foundGPU2MCP {
		t.Fatalf("expected gpu-metrics-mcp merged on RemoteHostSyncEvent, got %+v", port.MCPServers())
	}

	// 4. Shutdown unsubscribes cleanly
	if err := fRules.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if h.Events().SubscriberCount() != 0 {
		t.Fatalf("expected 0 event subscribers after Shutdown, got %d", h.Events().SubscriberCount())
	}
}

func TestMCPSyncUIBoundaryAndNoHardcodedCJK(t *testing.T) {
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
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") && pathVal != "agent_deck/internal/modules/mcp_sync" {
				t.Errorf("%s imports sibling module %q", name, pathVal)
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

type stubMCPSyncDispatchPort struct {
	pasted  []string
	ran     []string
	pasteOK bool
	runOK   bool
}

func (s *stubMCPSyncDispatchPort) DispatchTerminalCommandLine(string) error           { return nil }
func (s *stubMCPSyncDispatchPort) ValidateTerminalCommandLine(string) (string, error) { return "", nil }
func (s *stubMCPSyncDispatchPort) ToggleQuakeTerminal()                               {}
func (s *stubMCPSyncDispatchPort) PasteIntoActiveTerminal(text string) bool {
	s.pasted = append(s.pasted, text)
	return s.pasteOK
}
func (s *stubMCPSyncDispatchPort) RunInNewTerminal(command string) bool {
	s.ran = append(s.ran, command)
	return s.runOK
}
func (s *stubMCPSyncDispatchPort) ActiveTerminalCWD() string { return "" }

func TestMCPSyncMarkdownCodeTerminalActions(t *testing.T) {
	h := newStubMCPSyncHost(true)
	var opened []host.TerminalLaunchRequest
	host.ProvideService[host.TerminalPort](h, host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		opened = append(opened, req)
		return nil
	}))
	var pasteEvents []string
	uistore.Subscribe(h.Events(), func(ev host.TerminalPasteRequestEvent) {
		pasteEvents = append(pasteEvents, ev.Text)
	})

	ctrl := NewController()
	if err := ctrl.init(h); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer ctrl.shutdown()

	if opts := ctrl.markdownOptions(uikit.PaletteFor(true)); opts == nil || opts.CodeBlock == nil {
		t.Fatal("expected markdownOptions with custom CodeBlock renderer")
	}

	ctrl.pasteMarkdownCodeToTerminal("claude mcp list\r\n")
	if len(pasteEvents) != 1 || pasteEvents[0] != "claude mcp list" {
		t.Fatalf("expected fallback paste event 'claude mcp list', got %#v", pasteEvents)
	}
	ctrl.runMarkdownCodeInTerminal("codex doctor\n")
	if len(opened) != 1 || opened[0].Command != "codex doctor" {
		t.Fatalf("expected TerminalPort fallback command 'codex doctor', got %+v", opened)
	}

	dp := &stubMCPSyncDispatchPort{pasteOK: true, runOK: true}
	host.ProvideService[host.TerminalCommandDispatchPort](h, dp)
	ctrl.pasteMarkdownCodeToTerminal("npm test\n")
	ctrl.runMarkdownCodeInTerminal("go test ./...\r\n")
	if len(dp.pasted) != 1 || dp.pasted[0] != "npm test" {
		t.Fatalf("expected dispatch paste 'npm test', got %#v", dp.pasted)
	}
	if len(dp.ran) != 1 || dp.ran[0] != "go test ./..." {
		t.Fatalf("expected dispatch run 'go test ./...', got %#v", dp.ran)
	}
}

func TestMCPSyncReactivitySwitchEditorAndSecurityRemoval(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newStubMCPSyncHost(true)
	reg := host.NewFeatureRegistry()
	fMCP, fRules := NewFeaturePair()
	reg.Register(fMCP)
	reg.Register(fRules)
	if err := reg.InitAll(h); err != nil {
		t.Fatalf("InitAll failed: %v", err)
	}
	reg.RegisterAllOverlays(h.Overlays())

	ctrl := fMCP.Controller()
	p := uikit.PaletteFor(true)

	// 1. MCP view: switch toggle, segmented tab switch, and permission/hook removal
	ctrl.mcpTab = 0
	ttMCP := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			fMCP.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 860)
	ttMCP.Frame()

	firstName := ctrl.mcpServers[0].Name
	initialDisabled := ctrl.mcpServers[0].Disabled
	swLabel := i18n.Tf("t_mcp_switch_enable_a11y", i18n.Args{"name": firstName})
	if err := ttMCP.Click(swLabel); err != nil {
		t.Fatalf("click MCP enable switch %q: %v", swLabel, err)
	}
	if ctrl.mcpServers[0].Disabled == initialDisabled {
		t.Fatalf("expected clicking MCP switch to toggle Disabled from %v", initialDisabled)
	}

	// Switch to Hooks & Permissions Security tab and verify Remove buttons actually remove rules/hooks
	if err := ttMCP.Click(i18n.T("t_rules_tab_security")); err != nil {
		t.Fatalf("click security tab: %v", err)
	}
	if ctrl.mcpTab != 1 {
		t.Fatalf("expected mcpTab=1 after clicking security segment, got %d", ctrl.mcpTab)
	}
	st := ctrl.ensureMCPSecUI()
	st.ClaudeSec.Permissions.Allow = []string{"Read(src/**)"}
	st.ClaudeSec.Hooks = map[string][]syncmgr.ClaudeHookMatcher{
		"PreToolUse": {
			{Matcher: "Bash", Hooks: []syncmgr.ClaudeHookCommand{{Type: "command", Command: "echo check"}}},
		},
	}
	st.HookActiveEvent = "PreToolUse"
	uikit.BumpUI()
	ttMCP.Frame()

	if !ttMCP.HasText("Read(src/**)") {
		t.Fatal("expected Read(src/**) permission rule rendered")
	}
	if err := ttMCP.Click(i18n.T("t_sec_btn_remove")); err != nil {
		t.Fatalf("click remove permission rule: %v", err)
	}
	if len(st.ClaudeSec.Permissions.Allow) != 0 {
		t.Fatalf("expected permission rule removed on click, still have %v", st.ClaudeSec.Permissions.Allow)
	}

	if u := ttMCP.Untracked(); len(u) > 0 {
		t.Fatalf("MCP view untracked signal reads: %v", u)
	}
	if w := ttMCP.OwnedWrites(); len(w) > 0 {
		t.Fatalf("MCP view owned writes: %v", w)
	}
	if se := ttMCP.StaticEffects(); len(se) > 0 {
		t.Fatalf("MCP view static effects: %v", se)
	}

	// 2. Rules view: editor.View stays stable across sync-panel toggle and updates Modified badge on edit
	ctrl.rulesTab = 0
	ctrl.ruleSyncOpen = false
	ttRules := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			fRules.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 860)
	ttRules.Frame()

	if ttRules.HasText(i18n.T("t_agents_raw_modified")) {
		t.Fatal("did not expect Modified badge before editing rule")
	}
	edBefore := ctrl.ruleEditor
	edNode, okEd := ttRules.AccessByRole(ui.RoleTextField, "Code editor")
	if !okEd {
		t.Fatal("expected mounted rule editor text field")
	}
	ttRules.ClickAt(edNode.Bounds.Center())
	ttRules.Type("# Live edited rule\n")
	ttRules.Frame()
	if !ttRules.HasText(i18n.T("t_agents_raw_modified")) {
		t.Fatal("expected Modified badge to appear reactively after typing in editor")
	}

	// Toggling cross-agent sync panel must update header without remounting/replacing ruleEditor
	if err := ttRules.Click(i18n.T("t_rules_sync_open_btn")); err != nil {
		t.Fatalf("click rule sync toggle: %v", err)
	}
	if !ctrl.ruleSyncOpen || !ttRules.HasText(i18n.T("t_rules_sync_panel_title")) {
		t.Fatal("expected cross-agent rule sync panel to open")
	}
	if ctrl.ruleEditor != edBefore {
		t.Fatal("expected ruleEditor pointer to remain stable")
	}

	if u := ttRules.Untracked(); len(u) > 0 {
		t.Fatalf("Rules view untracked signal reads: %v", u)
	}
	if w := ttRules.OwnedWrites(); len(w) > 0 {
		t.Fatalf("Rules view owned writes: %v", w)
	}
	if se := ttRules.StaticEffects(); len(se) > 0 {
		t.Fatalf("Rules view static effects: %v", se)
	}
}

func TestMCPEndpointChangeDropsInheritedHeaders(t *testing.T) {
	h := newStubMCPSyncHost(true)
	reg := host.NewFeatureRegistry()
	f := NewMCPFeature()
	reg.Register(f)
	if err := reg.InitAll(h); err != nil {
		t.Fatal(err)
	}
	ctrl := f.Controller()
	ctrl.mcpServers = []appcfg.MCPServerConfig{{ID: "remote", Name: "Remote", Transport: "http", URL: "https://one.example", Headers: map[string]string{"Authorization": "Bearer private", "Cookie": "private", "Accept": "application/json"}}}
	ctrl.openMCPEditor(0)
	ctrl.mcpModal.URL = "https://two.example"
	ctrl.mcpModal.HeadersText += "\nX-API-Key: replacement"
	ctrl.commitMCPModal()
	after := ctrl.mcpServers[0]
	if after.Headers["Authorization"] != "" || after.Headers["Cookie"] != "" || after.Headers["Accept"] != "application/json" || after.Headers["X-API-Key"] != "replacement" {
		t.Fatal("unsafe inherited credentials")
	}
}
