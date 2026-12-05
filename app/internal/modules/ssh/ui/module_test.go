package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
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
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type stubSSHEditorPort struct {
	openedFiles  []host.EditorOpenRequest
	openedAgents []string
}

func (e *stubSSHEditorPort) OpenFile(req host.EditorOpenRequest) error {
	e.openedFiles = append(e.openedFiles, req)
	return nil
}

func (e *stubSSHEditorPort) OpenAgentConfig(agentKey string, _ int) error {
	e.openedAgents = append(e.openedAgents, agentKey)
	return nil
}

type stubSSHHost struct {
	cfg           appcfg.Config
	activeMod     host.ModuleID
	navPayloads   []any
	query         string
	demo          bool
	writable      bool
	dataDir       string
	overlays      *host.OverlayStack
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveCoord     *host.SaveCoordinator
	editorPort    *stubSSHEditorPort
	toasts        []host.ToastSpec
	confirms      []host.ConfirmSpec
	copiedTexts   []string
	saveCfgCalled int
}

func newStubSSHHost(demo bool) *stubSSHHost {
	return &stubSSHHost{
		cfg:        appcfg.DefaultConfig(),
		activeMod:  host.ModuleSSH,
		demo:       demo,
		writable:   true,
		overlays:   &host.OverlayStack{},
		events:     uistore.NewEventBus(),
		services:   host.NewServiceStore(),
		saveCoord:  host.NewSaveCoordinator(),
		editorPort: &stubSSHEditorPort{},
	}
}

var _ host.HostContext = (*stubSSHHost)(nil)

func (h *stubSSHHost) ActiveModule() host.ModuleID { return h.activeMod }
func (h *stubSSHHost) Navigate(id host.ModuleID, payload any) {
	h.activeMod = id
	if payload != nil {
		h.navPayloads = append(h.navPayloads, payload)
	}
}
func (h *stubSSHHost) SetSidebarMode(_ string)                       {}
func (h *stubSSHHost) Confirm(spec host.ConfirmSpec)                 { h.confirms = append(h.confirms, spec) }
func (h *stubSSHHost) OpenFileLock(_ host.FileLockSpec)              {}
func (h *stubSSHHost) Toast(spec host.ToastSpec)                     { h.toasts = append(h.toasts, spec) }
func (h *stubSSHHost) Notify(_ host.NotificationSpec)                {}
func (h *stubSSHHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubSSHHost) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *stubSSHHost) Config() appcfg.Config { return h.cfg }
func (h *stubSSHHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubSSHHost) SaveConfigAsync()                  { h.saveCfgCalled++ }
func (h *stubSSHHost) Layout() appcfg.DataLayout         { return appcfg.DataLayout{} }
func (h *stubSSHHost) DataDir() string                   { return h.dataDir }
func (h *stubSSHHost) SnapDir() string                   { return "" }
func (h *stubSSHHost) ConfigPath() string                { return "" }
func (h *stubSSHHost) Hub() *storage.Hub                 { return nil }
func (h *stubSSHHost) Writable() bool                    { return h.writable }
func (h *stubSSHHost) IsDemo() bool                      { return h.demo }
func (h *stubSSHHost) IsDev() bool                       { return false }
func (h *stubSSHHost) DisableDesktop() bool              { return true }
func (h *stubSSHHost) IsRTL() bool                       { return false }
func (h *stubSSHHost) IsCJK() bool                       { return false }
func (h *stubSSHHost) EffectiveLocale() string           { return "en" }
func (h *stubSSHHost) StartedAt() time.Time              { return time.Now() }
func (h *stubSSHHost) Query() string                     { return h.query }
func (h *stubSSHHost) SetQuery(q string)                 { h.query = q }
func (h *stubSSHHost) Window() *mygo.Window              { return nil }
func (h *stubSSHHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubSSHHost) Events() *uistore.EventBus         { return h.events }
func (h *stubSSHHost) Services() *host.ServiceStore      { return h.services }
func (h *stubSSHHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubSSHHost) Terminal() host.TerminalPort       { return nil }
func (h *stubSSHHost) Editor() host.EditorPort           { return h.editorPort }
func (h *stubSSHHost) CopyToClipboard(text string)       { h.copiedTexts = append(h.copiedTexts, text) }
func (h *stubSSHHost) Environments() []envscan.Environment {
	return nil
}
func (h *stubSSHHost) RefreshAll()                        {}
func (h *stubSSHHost) RecordChange(_ appcfg.ChangeRecord) {}
func (h *stubSSHHost) RefreshChangeLogs()                 {}
func (h *stubSSHHost) ShowAndFocus()                      {}
func (h *stubSSHHost) RequestQuitForRelaunch()            {}

func TestSSHFeatureMetaInitAndWorkspacePort(t *testing.T) {
	// 1. Live (non-demo) initialization: verifies Store/Pool creation and WorkspacePort registration
	hLive := newStubSSHHost(false)
	mLive := New()
	if mLive.ID() != host.ModuleSSH {
		t.Fatalf("ID() = %q, want %q", mLive.ID(), host.ModuleSSH)
	}
	meta := mLive.Meta()
	if meta.ID != host.ModuleSSH || meta.Group != host.GroupConnect || meta.Icon == nil {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if err := mLive.Init(hLive); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() {
		_ = mLive.Shutdown(context.Background())
	})

	port, ok := host.UseService[sshcore.WorkspacePort](hLive)
	if !ok || port == nil {
		t.Fatal("expected sshcore.WorkspacePort registered in HostContext ServiceStore")
	}
	if port.Store() == nil || port.Pool() == nil {
		t.Fatalf("expected non-nil Store and Pool in live mode: store=%v pool=%v", port.Store(), port.Pool())
	}
	if port.HasFocusedTerminal() {
		t.Fatal("expected HasFocusedTerminal false before any terminal focus")
	}
	if err := port.OpenHostTerminal("nonexistent-host"); err == nil {
		t.Fatal("expected error when opening nonexistent host")
	}

	// 2. Demo initialization: verifies demo hosts/tabs/badge/AccentDot and WorkspacePort actions
	hDemo := newStubSSHHost(true)
	mDemo := New()
	if err := mDemo.Init(hDemo); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() {
		_ = mDemo.Shutdown(context.Background())
	})

	demoMeta := mDemo.Meta()
	if !demoMeta.AccentDot() {
		t.Fatal("expected AccentDot true in demo mode with active hosts/tabs")
	}
	if demoMeta.Badge() == "" {
		t.Fatal("expected non-empty Badge in demo mode")
	}

	demoPort, ok := host.UseService[sshcore.WorkspacePort](hDemo)
	if !ok || demoPort == nil {
		t.Fatal("expected sshcore.WorkspacePort registered in demo mode")
	}
	if err := demoPort.OpenHostTerminal("ssh-gpu-01"); err != nil {
		t.Fatalf("OpenHostTerminal(ssh-gpu-01) failed: %v", err)
	}
	demoPort.OpenRemoteFileInSFTP("ssh-gpu-01", "/home/deploy/.claude/settings.json")
	if mDemo.sshWS.leftPanelTab != 1 || mDemo.sshWS.sftpHostID != "ssh-gpu-01" || mDemo.sshWS.sftpPath != "/home/deploy/.claude" {
		t.Fatalf("OpenRemoteFileInSFTP state mismatch: tab=%d host=%q path=%q",
			mDemo.sshWS.leftPanelTab, mDemo.sshWS.sftpHostID, mDemo.sshWS.sftpPath)
	}
}

func TestSSHOverlayProviderRegistrationAndEscape(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	m.RegisterOverlays(h.Overlays())
	if got := h.Overlays().Len(); got != 30 {
		t.Fatalf("expected 30 SSH overlays registered, got %d", got)
	}

	cases := []struct {
		id   string
		open func()
	}{
		{"ssh_host_modal", func() { m.openNewHostModal("") }},
		{"ssh_folder_modal", func() { m.sshWS.folderModal.Open = true }},
		{"ssh_tunnel_modal", func() { m.sshWS.tunnelModal.Open = true }},
		{"ssh_import_modal", func() { m.sshWS.importModal.Open = true }},
		{"ssh_export_modal", func() { m.sshWS.exportModal.Open = true }},
		{"ssh_snippet_modal", func() { m.sshWS.snippetModal.Open = true }},
		{"ssh_settings_modal", func() { m.sshWS.settingsModalOpen = true }},
		{"ssh_key_vault_modal", func() { m.sshWS.keyVaultModal.Open = true }},
		{"ssh_challenge_modal", func() { m.sshWS.challengeModal.Open = true }},
		{"ssh_host_key_modal", func() { m.sshWS.hostKeyModal.Open = true }},
		{"ssh_danger_guard_modal", func() { m.sshWS.dangerModal.Open = true }},
		{"ssh_snippet_param_modal", func() { m.sshWS.snippetParamModal.Open = true }},
		{"ssh_command_palette_modal", func() { m.openSSHCommandPalette() }},
		{"ssh_sftp_op_modal", func() { m.sshWS.sftpOpModal.Open = true }},
		{"ssh_move_target_modal", func() { m.sshWS.moveTargetModal.Open = true }},
		{"ssh_macro_modal", func() { m.sshWS.macroModal.Open = true }},
		{"ssh_hl_rules_modal", func() { m.sshWS.hlRulesModal.Open = true }},
		{"ssh_multiline_paste_modal", func() { m.sshWS.multilinePasteModal.Open = true }},
		{"ssh_watch_modal", func() { m.sshWS.watchModal.Open = true }},
		{"ssh_tab_rename_modal", func() { m.sshWS.tabRenameModal.Open = true }},
		{"ssh_sftp_bookmark_modal", func() { m.sshWS.sftpBookmarkModal.Open = true }},
		{"ssh_sftp_search_modal", func() { m.sshWS.sftpSearchModal.Open = true }},
		{"ssh_sftp_tail_modal", func() { m.sshWS.sftpTailModal.Open = true }},
		{"ssh_sftp_diff_modal", func() { m.sshWS.sftpDiffModal.Open = true }},
		{"ssh_ext_edit_conflict_modal", func() { m.sshWS.extEditConflictModal.Open = true }},
		{"ssh_cluster_modal", func() { m.sshWS.clusterModal.Open = true }},
		{"ssh_http_share_modal", func() { m.sshWS.httpShareModal.Open = true }},
		{"ssh_rev_proxy_modal", func() { m.sshWS.revProxyModal.Open = true }},
		{"ssh_vault_lock_modal", func() { m.sshWS.vaultLockModal.Open = true }},
		{"ssh_ai_copilot_modal", func() { m.openSSHAICommandGenModal(m.focusedTerminalTab(), "") }},
	}

	for _, tc := range cases {
		tc.open()
		if !h.Overlays().HasBlockingModal() || h.Overlays().TopOpenID() != tc.id {
			t.Fatalf("modal %s: expected TopOpenID=%q, got %q (blocking=%v)",
				tc.id, tc.id, h.Overlays().TopOpenID(), h.Overlays().HasBlockingModal())
		}
		if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
			t.Fatalf("modal %s: expected Escape to close modal", tc.id)
		}
	}
}

func TestSSHLifecycleRoutesCommandsHistoryAndPorts(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	// Routes
	m.OnNavigate("tunnels")
	if m.sshWS.leftPanelTab != 2 {
		t.Fatalf("OnNavigate(tunnels): leftPanelTab = %d, want 2", m.sshWS.leftPanelTab)
	}
	m.OnNavigate("monitor")
	if m.sshWS.leftPanelTab != 3 {
		t.Fatalf("OnNavigate(monitor): leftPanelTab = %d, want 3", m.sshWS.leftPanelTab)
	}
	m.OnNavigate(RoutePayload{HostID: "ssh-gpu-01", OpenSFTP: true, RemotePath: "/home/deploy/projects/Makefile"})
	if m.sshWS.leftPanelTab != 1 || m.sshWS.sftpPath != "/home/deploy/projects" {
		t.Fatalf("RoutePayload OpenSFTP mismatch: tab=%d path=%q", m.sshWS.leftPanelTab, m.sshWS.sftpPath)
	}

	// Commands
	cmds := m.Commands()
	if len(cmds) < 5 {
		t.Fatalf("expected >=5 command palette actions (base + demo hosts), got %d", len(cmds))
	}

	// DemoLoader & Lifecycle & Ticker
	m.RefreshDemoLocalizedData()
	m.OnEnter()
	m.OnTick(time.Now(), 10)
	m.OnLeave()
	if blk := m.BeforeQuit(false); blk != nil {
		t.Fatalf("expected nil QuitBlocker, got %+v", blk)
	}

	// DuckDB historical telemetry slice
	m.ensureSSHMetricsHistoryLoaded("ssh-gpu-01", true)
	if len(m.sshHistRecords) != 48 || m.sshHistHostID != "ssh-gpu-01" {
		t.Fatalf("expected 48 demo ssh metrics records, got %d (host=%q)", len(m.sshHistRecords), m.sshHistHostID)
	}

	// Systemd confirm routes through HostContext.Confirm
	m.confirmSystemdServiceAction("ssh-gpu-01", "prod-gpu-01", "vllm.service", "restart")
	if len(h.confirms) != 1 || !h.confirms[0].Danger {
		t.Fatalf("expected danger ConfirmSpec for systemd restart, got %+v", h.confirms)
	}
	m.fetchSystemdJournalAsync("ssh-gpu-01", "vllm.service", 100)
	if !m.journalOpen || m.journalLogs == "" {
		t.Fatalf("expected demo journal logs populated, open=%v len=%d", m.journalOpen, len(m.journalLogs))
	}

	// Remote file editor routes through HostContext.Editor().OpenFile(...)
	m.OpenRemoteFileInEditor("ssh-gpu-01", "/home/deploy/.claude/settings.json")
	if len(h.editorPort.openedFiles) != 1 {
		t.Fatalf("expected 1 Editor.OpenFile call, got %d", len(h.editorPort.openedFiles))
	}
	req := h.editorPort.openedFiles[0]
	if req.RemoteHost != "ssh-gpu-01" || req.RemotePath != "/home/deploy/.claude/settings.json" {
		t.Fatalf("unexpected EditorOpenRequest: %+v", req)
	}

	// Config persistence propagates back to HostContext
	m.sshCfg.FontSize = 15
	m.applySSHSettingsToTabs()
	if h.Config().SSH.FontSize != 15 || h.saveCfgCalled == 0 {
		t.Fatalf("expected SSH config persisted through HostContext, got FontSize=%v saveCalls=%d",
			h.Config().SSH.FontSize, h.saveCfgCalled)
	}
}

func TestHeadlessRenderSSHWorkspaceLightDarkAndModals(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})
	m.RegisterOverlays(h.Overlays())

	// Render in Light and Dark themes across all 4 left sidebar tabs
	for _, dark := range []bool{false, true} {
		p := uikit.PaletteFor(dark)
		for leftTab := 0; leftTab <= 3; leftTab++ {
			m.sshWS.leftPanelTab = leftTab
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					m.Render(c, p)
				})
				h.Overlays().RenderAll(c, p)
			}, 1280, 780)
			tt.Frame()
		}
	}

	// Render bottom Inspect drawer across all 7 sub-tabs (including History & Systemd+Journal)
	m.sshWS.leftPanelTab = 0
	m.openSSHInspectDrawer("ssh-gpu-01", 0)
	m.fetchSystemdJournalAsync("ssh-gpu-01", "vllm.service", 100)
	pDark := uikit.PaletteFor(true)
	for subTab := 0; subTab <= 6; subTab++ {
		m.sshWS.inspectDrawer.SubTab = subTab
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				m.Render(c, pDark)
			})
			h.Overlays().RenderAll(c, pDark)
		}, 1280, 780)
		tt.Frame()
	}
	m.sshWS.inspectDrawer.Open = false

	// Render key modals through OverlayStack in both Light & Dark themes
	modalOpeners := []func(){
		func() { m.openNewHostModal("") },
		func() { m.sshWS.folderModal.Open = true },
		func() { m.sshWS.tunnelModal.Open = true },
		func() { m.sshWS.snippetModal.Open = true },
		func() { m.sshWS.settingsModalOpen = true },
		func() { m.sshWS.vaultLockModal.Open = true },
		func() { m.openSSHAICommandGenModal(m.focusedTerminalTab(), "") },
		func() { m.sshWS.clusterModal.Open = true },
		func() { m.sshWS.sftpSearchModal.Open = true },
		func() { m.sshWS.sftpDiffModal.Open = true },
	}
	for _, openFn := range modalOpeners {
		openFn()
		for _, dark := range []bool{false, true} {
			p := uikit.PaletteFor(dark)
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					m.Render(c, p)
				})
				h.Overlays().RenderAll(c, p)
			}, 1280, 780)
			tt.Frame()
		}
		h.Overlays().HandleEscape()
	}

	// Empty live (non-demo) workspace render
	hEmpty := newStubSSHHost(false)
	mEmpty := New()
	if err := mEmpty.Init(hEmpty); err != nil {
		t.Fatalf("Init empty failed: %v", err)
	}
	t.Cleanup(func() {
		_ = mEmpty.Shutdown(context.Background())
	})
	pLight := uikit.PaletteFor(false)
	ttEmpty := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			mEmpty.Render(c, pLight)
		})
	}, 1280, 780)
	ttEmpty.Frame()
}

func TestSSHRemoteFilePortAndRemoteDiscoveryProvider(t *testing.T) {
	// 1. Demo mode: RemoteFilePort read/write round-trip & RemoteDiscoveryProvider snapshot
	hDemo := newStubSSHHost(true)
	mDemo := New()
	if err := mDemo.Init(hDemo); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = mDemo.Shutdown(context.Background()) })

	rfPort, ok := host.UseService[sshcore.RemoteFilePort](hDemo)
	if !ok || rfPort == nil {
		t.Fatal("expected sshcore.RemoteFilePort registered in HostContext ServiceStore")
	}
	raw, hostName, mtime, err := rfPort.ReadRemoteFile(context.Background(), "ssh-gpu-01", "/home/deploy/.claude/settings.json")
	if err != nil {
		t.Fatalf("ReadRemoteFile demo failed: %v", err)
	}
	if len(raw) == 0 || !strings.Contains(string(raw), "claude") || hostName == "" || mtime.IsZero() {
		t.Fatalf("unexpected demo ReadRemoteFile result: host=%q mtime=%v content=%q", hostName, mtime, string(raw))
	}

	updated := []byte("{\"model\":\"claude-opus-4-6\"}\n")
	writeMtime, err := rfPort.WriteRemoteFile(context.Background(), "ssh-gpu-01", "/home/deploy/.claude/settings.json", updated)
	if err != nil || writeMtime.IsZero() {
		t.Fatalf("WriteRemoteFile demo failed: mtime=%v err=%v", writeMtime, err)
	}
	raw2, _, _, err := rfPort.ReadRemoteFile(context.Background(), "ssh-gpu-01", "/home/deploy/.claude/settings.json")
	if err != nil || string(raw2) != string(updated) {
		t.Fatalf("expected demo WriteRemoteFile round-trip, got %q (err=%v)", string(raw2), err)
	}

	// 2. Live mode: RemoteDiscoveryProvider + RemoteHostSyncEvent emission + disconnected host error
	hLive := newStubSSHHost(false)
	mLive := New()
	if err := mLive.Init(hLive); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = mLive.Shutdown(context.Background()) })

	rfLive, ok := host.UseService[sshcore.RemoteFilePort](hLive)
	if !ok || rfLive == nil {
		t.Fatal("expected sshcore.RemoteFilePort registered in live mode")
	}
	if _, _, _, err := rfLive.ReadRemoteFile(context.Background(), "unknown-host", "/etc/hosts"); err == nil {
		t.Fatal("expected ReadRemoteFile to fail for unknown disconnected host in live mode")
	}

	prov, ok := host.UseService[registry.RemoteDiscoveryProvider](hLive)
	if !ok || prov == nil {
		t.Fatal("expected registry.RemoteDiscoveryProvider registered in HostContext ServiceStore")
	}

	var syncEvents []host.RemoteHostSyncEvent
	unsub := uistore.Subscribe(hLive.Events(), func(ev host.RemoteHostSyncEvent) {
		syncEvents = append(syncEvents, ev)
	})
	defer unsub()

	remoteEnv := envscan.Environment{
		ID:      "ssh:prod-01",
		Kind:    envscan.KindSSH,
		Label:   "SSH · prod-01",
		SSHHost: "10.0.0.10",
		HomeDir: "/home/ops",
	}
	claudeSpec, _ := registry.FindSpec("claude")
	mLive.applyRemoteDiscoveryResult("prod-01", sftpRemoteDiscoveryResult{
		Env: remoteEnv,
		Agents: []registry.DiscoveredAgent{
			{
				Key:               "ssh:prod-01:claude",
				Spec:              claudeSpec,
				Env:               remoteEnv,
				Installed:         true,
				PrimaryConfigPath: "ssh://prod-01/home/ops/.claude/settings.json",
			},
		},
		Sessions: []model.SessionMeta{
			{Key: "ssh:prod-01:claude:s1", AgentID: "claude", EnvID: remoteEnv.ID, LastActiveAt: 1000},
		},
		Rules: []model.RuleFile{
			{ID: "ssh:prod-01:claude:claude_md", AgentID: "claude", EnvID: remoteEnv.ID, EnvLabel: remoteEnv.Label, Path: "ssh://prod-01/home/ops/.claude/CLAUDE.md", Exists: true, Content: "# Remote rule"},
		},
		MCPServers: []sftpRemoteMCPServer{
			{
				MCPServerConfig: appcfg.MCPServerConfig{
					ID:            "remote-fs",
					Name:          "remote-fs",
					Transport:     "stdio",
					Command:       "npx",
					Args:          []string{"-y", "@mcp/fs"},
					EnabledAgents: map[string]bool{"claude": true},
				},
				EnvID:    remoteEnv.ID,
				EnvLabel: remoteEnv.Label,
			},
		},
	})

	if len(syncEvents) != 1 {
		t.Fatalf("expected 1 RemoteHostSyncEvent emitted, got %d", len(syncEvents))
	}
	if syncEvents[0].Env.ID != remoteEnv.ID || len(syncEvents[0].Sessions) != 1 || len(syncEvents[0].Rules) != 1 {
		t.Fatalf("unexpected RemoteHostSyncEvent payload: %+v", syncEvents[0])
	}

	snap := prov.RemoteSnapshot()
	if len(snap.Envs) != 1 || len(snap.Agents) != 1 || len(snap.Sessions) != 1 || len(snap.Rules) != 1 || len(snap.MCPServers) != 1 {
		t.Fatalf("unexpected RemoteSnapshot counts: envs=%d agents=%d sessions=%d rules=%d mcp=%d",
			len(snap.Envs), len(snap.Agents), len(snap.Sessions), len(snap.Rules), len(snap.MCPServers))
	}
	// Mutating returned snapshot must not mutate internal state
	snap.MCPServers[0].Name = "mutated"
	snap.MCPServers[0].EnabledAgents["claude"] = false
	snap2 := prov.RemoteSnapshot()
	if snap2.MCPServers[0].Name != "remote-fs" || !snap2.MCPServers[0].EnabledAgents["claude"] {
		t.Fatalf("expected defensive copy in RemoteSnapshot, got %+v", snap2.MCPServers[0])
	}
}

func TestSSHUIBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	checkedFiles := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checkedFiles++
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/modules/") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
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
	if checkedFiles < 20 {
		t.Fatalf("expected >=20 non-test Go files checked, got %d", checkedFiles)
	}
}
