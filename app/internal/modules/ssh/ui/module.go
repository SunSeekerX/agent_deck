package ui

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// RoutePayload describes structured navigation parameters targeting the SSH workspace.
type RoutePayload struct {
	HostID       string
	LeftPanelTab int // -1 = keep current; 0 = Sessions, 1 = SFTP, 2 = Tunnels, 3 = Monitor
	OpenSFTP     bool
	RemotePath   string
	QuickConnect string
	Command      string
	LaunchReq    *host.TerminalLaunchRequest
}

var (
	backdropMotion = uikit.BackdropMotion
	modalMotion    = uikit.ModalMotion
)

// Module implements the standalone SSH, SFTP, Tunnel, Monitor & AI Ops Copilot vertical UI feature.
type Module struct {
	host   host.HostContext
	sshWS  *sshWorkspaceState
	sshCfg appcfg.SSHConfig

	stopMu  sync.Mutex
	stopCh  chan struct{}
	stopped bool

	windowHidden             atomic.Bool
	vaultActivityTouches     atomic.Int64
	lastFrameTerminalFocused bool
	lastSSHMonAt             time.Time
	syncingConfig            bool
	unsubConfig              func()

	// DuckDB historical host telemetry cache (migrated from workbench/p0_view_state.go)
	sshHistHostID   string
	sshHistLoading  bool
	sshHistSeq      uint64
	sshHistRecords  []storage.SSHMetricRecord
	sshHistLoadedAt time.Time
	sshHistErr      string

	// Self-contained Systemd unit inspector & journalctl state for the SSH Inspect drawer
	systemdHostID  string
	systemdUnits   []sshcore.RemoteSystemdUnit
	systemdFilter  string
	systemdLoading bool
	systemdErr     string
	systemdReqSeq  uint64

	journalOpen    bool
	journalHostID  string
	journalUnit    string
	journalLogs    string
	journalLoading bool
	journalErr     string
	journalReqSeq  uint64

	// Discovered remote host environments, AI agents, rules, sessions, and MCP servers
	remoteMu       sync.RWMutex
	remoteEnvs     map[string]envscan.Environment
	remoteAgents   map[string][]registry.DiscoveredAgent
	remoteRules    map[string][]model.RuleFile
	remoteSessions map[string][]model.SessionMeta
	remoteMCP      map[string][]sftpRemoteMCPServer
}

var (
	_ host.Feature                     = (*Module)(nil)
	_ host.OverlayProvider             = (*Module)(nil)
	_ host.LifecycleHook               = (*Module)(nil)
	_ host.StorageLifecycleHook        = (*Module)(nil)
	_ host.BackgroundTicker            = (*Module)(nil)
	_ host.RouteReceiver               = (*Module)(nil)
	_ host.CommandProvider             = (*Module)(nil)
	_ host.DemoLoader                  = (*Module)(nil)
	_ sshcore.WorkspacePort            = (*Module)(nil)
	_ sshcore.RemoteFilePort           = (*Module)(nil)
	_ registry.RemoteDiscoveryProvider = (*Module)(nil)
)

// New constructs a standalone SSH workspace vertical UI module.
func New() *Module {
	cfg := appcfg.DefaultSSHConfig()
	cfg.Normalize()
	return &Module{
		sshCfg:         cfg,
		stopCh:         make(chan struct{}),
		remoteEnvs:     map[string]envscan.Environment{},
		remoteAgents:   map[string][]registry.DiscoveredAgent{},
		remoteRules:    map[string][]model.RuleFile{},
		remoteSessions: map[string][]model.SessionMeta{},
		remoteMCP:      map[string][]sftpRemoteMCPServer{},
	}
}

// ID returns the canonical module identifier for SSH.
func (m *Module) ID() host.ModuleID {
	return host.ModuleSSH
}

// Meta returns navigation rail metadata, active connection dot, and tab/host badge.
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleSSH,
		Group:        host.GroupConnect,
		LabelKey:     "t_nav_module_ssh",
		DescKey:      "t_nav_module_ssh_desc",
		Icon:         uikit.IconSSH,
		ShortcutHint: "Ctrl+Shift+H",
		AccentDot: func() bool {
			return m.activeSSHHostCount() > 0 || m.activeSSHTabCount() > 0
		},
		Badge: func() string {
			if m.sshWS == nil {
				return ""
			}
			if n := len(m.sshWS.tabs); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			if n := len(m.sshWS.hosts); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			return ""
		},
	}
}

// Init binds the SSH module to HostContext, initializes the SSH workspace, and publishes sshcore.WorkspacePort.
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	m.ensureStopCh()
	m.ensureRemoteMaps()
	if h != nil {
		m.sshCfg = h.Config().SSH
		m.sshCfg.Normalize()
	} else {
		m.sshCfg = appcfg.DefaultSSHConfig()
		m.sshCfg.Normalize()
	}
	m.initSSHWorkspace()
	if h != nil {
		host.ProvideService[sshcore.WorkspacePort](h, m)
		host.ProvideService[sshcore.RemoteFilePort](h, m)
		host.ProvideService[sshcore.RemoteFileReaderPort](h, m)
		host.ProvideService[registry.RemoteDiscoveryProvider](h, m)
		if bus := h.Events(); bus != nil {
			m.unsubConfig = uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
				if m.syncingConfig || m.host == nil {
					return
				}
				if m.sshWS != nil && m.sshWS.settingsModalOpen {
					return
				}
				m.sshCfg = m.host.Config().SSH
				m.sshCfg.Normalize()
				m.applySSHSettingsRuntimeOnly()
			})
		}
	}
	return nil
}

// Render draws the SSH multi-pane workspace and updates terminal focus telemetry.
func (m *Module) Render(c *ui.Context, p uikit.Palette) {
	if c != nil {
		m.windowHidden.Store(c.WindowHidden())
	}
	m.renderSSHModule(c, p)
	m.lastFrameTerminalFocused = m.HasFocusedTerminalInContext(c)
}

// RegisterOverlays registers all SSH workspace modals onto the host's unified OverlayStack.
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	reg := func(id string, order int, isOpen func() bool, onEscape func() bool, render func(*ui.Context, uikit.Palette)) {
		stack.Register(host.OverlaySpec{
			ID:    id,
			Kind:  uistore.OverlayModal,
			Order: order,
			IsOpen: func() bool {
				return m.sshWS != nil && isOpen()
			},
			OnEscape: func() bool {
				if m.sshWS == nil || !isOpen() {
					return false
				}
				return onEscape()
			},
			Render: func(c *ui.Context, p uikit.Palette) {
				if m.sshWS == nil {
					return
				}
				render(c, p)
			},
		})
	}

	reg("ssh_host_modal", 40,
		func() bool { return m.sshWS.hostModal.Open },
		func() bool { m.cancelHostModalTest(); m.sshWS.hostModal.Open = false; return true },
		m.renderSSHHostModal)
	reg("ssh_folder_modal", 41,
		func() bool { return m.sshWS.folderModal.Open },
		func() bool { m.sshWS.folderModal.Open = false; return true },
		m.renderSSHFolderModal)
	reg("ssh_tunnel_modal", 42,
		func() bool { return m.sshWS.tunnelModal.Open },
		func() bool { m.sshWS.tunnelModal.Open = false; return true },
		m.renderSSHTunnelModal)
	reg("ssh_import_modal", 43,
		func() bool { return m.sshWS.importModal.Open },
		func() bool { m.sshWS.importModal.Open = false; return true },
		m.renderSSHImportModal)
	reg("ssh_export_modal", 44,
		func() bool { return m.sshWS.exportModal.Open },
		func() bool { m.sshWS.exportModal.Open = false; return true },
		m.renderSSHExportModal)
	reg("ssh_snippet_modal", 45,
		func() bool { return m.sshWS.snippetModal.Open },
		func() bool { m.sshWS.snippetModal.Open = false; return true },
		m.renderSSHSnippetModal)
	reg("ssh_settings_modal", 46,
		func() bool { return m.sshWS.settingsModalOpen },
		func() bool { m.sshWS.settingsModalOpen = false; return true },
		m.renderSSHSettingsModal)
	reg("ssh_key_vault_modal", 47,
		func() bool { return m.sshWS.keyVaultModal.Open },
		func() bool { m.sshWS.keyVaultModal.Open = false; return true },
		m.renderSSHKeyVaultModal)
	reg("ssh_challenge_modal", 48,
		func() bool { return m.sshWS.challengeModal.Open },
		func() bool { m.submitChallengeModal(true); return true },
		m.renderSSHChallengeModal)
	reg("ssh_host_key_modal", 49,
		func() bool { return m.sshWS.hostKeyModal.Open },
		func() bool { m.submitHostKeyConfirmModal(false); return true },
		m.renderSSHHostKeyConfirmModal)
	reg("ssh_danger_guard_modal", 50,
		func() bool { return m.sshWS.dangerModal.Open },
		func() bool { m.sshWS.dangerModal.Open = false; return true },
		m.renderSSHDangerGuardModal)
	reg("ssh_snippet_param_modal", 51,
		func() bool { return m.sshWS.snippetParamModal.Open },
		func() bool { m.sshWS.snippetParamModal.Open = false; return true },
		m.renderSSHSnippetParamModal)
	reg("ssh_command_palette_modal", 52,
		func() bool { return m.sshWS.paletteModal.Open },
		func() bool { m.sshWS.paletteModal.Open = false; return true },
		m.renderSSHCommandPaletteModal)
	reg("ssh_sftp_op_modal", 53,
		func() bool { return m.sshWS.sftpOpModal.Open },
		func() bool { m.sshWS.sftpOpModal.Open = false; return true },
		m.renderSSHSFTPOpModal)
	reg("ssh_move_target_modal", 54,
		func() bool { return m.sshWS.moveTargetModal.Open },
		func() bool { m.sshWS.moveTargetModal.Open = false; return true },
		m.renderSSHMoveTargetModal)
	reg("ssh_macro_modal", 55,
		func() bool { return m.sshWS.macroModal.Open },
		func() bool { m.sshWS.macroModal.Open = false; return true },
		m.renderSSHMacroModal)
	reg("ssh_hl_rules_modal", 56,
		func() bool { return m.sshWS.hlRulesModal.Open },
		func() bool { m.sshWS.hlRulesModal.Open = false; return true },
		m.renderSSHHighlightRulesModal)
	reg("ssh_multiline_paste_modal", 57,
		func() bool { return m.sshWS.multilinePasteModal.Open },
		func() bool { m.sshWS.multilinePasteModal.Open = false; return true },
		m.renderSSHMultilinePasteModal)
	reg("ssh_watch_modal", 58,
		func() bool { return m.sshWS.watchModal.Open },
		func() bool { m.sshWS.watchModal.Open = false; return true },
		m.renderSSHWatchModal)
	reg("ssh_tab_rename_modal", 59,
		func() bool { return m.sshWS.tabRenameModal.Open },
		func() bool { m.sshWS.tabRenameModal.Open = false; return true },
		m.renderSSHTabRenameModal)
	reg("ssh_sftp_bookmark_modal", 60,
		func() bool { return m.sshWS.sftpBookmarkModal.Open },
		func() bool { m.sshWS.sftpBookmarkModal.Open = false; return true },
		m.renderSSHSFTPBookmarkModal)
	reg("ssh_sftp_search_modal", 61,
		func() bool { return m.sshWS.sftpSearchModal.Open },
		func() bool { m.sshWS.sftpSearchModal.Open = false; return true },
		m.renderSSHSFTPSearchModal)
	reg("ssh_sftp_tail_modal", 62,
		func() bool { return m.sshWS.sftpTailModal.Open },
		func() bool { m.closeSFTPTailModal(); return true },
		m.renderSSHSFTPTailModal)
	reg("ssh_sftp_diff_modal", 63,
		func() bool { return m.sshWS.sftpDiffModal.Open },
		func() bool { m.sshWS.sftpDiffModal.Open = false; return true },
		m.renderSSHSFTPDiffModal)
	reg("ssh_ext_edit_conflict_modal", 64,
		func() bool { return m.sshWS.extEditConflictModal.Open },
		func() bool { m.sshWS.extEditConflictModal.Open = false; return true },
		m.renderSSHExtEditConflictModal)
	reg("ssh_cluster_modal", 65,
		func() bool { return m.sshWS.clusterModal.Open },
		func() bool {
			if m.sshWS.clusterModal.Running && m.sshWS.clusterModal.Cancel != nil {
				m.sshWS.clusterModal.Cancel()
			}
			m.sshWS.clusterModal.Open = false
			return true
		},
		m.renderSSHClusterModal)
	reg("ssh_http_share_modal", 66,
		func() bool { return m.sshWS.httpShareModal.Open },
		func() bool { m.sshWS.httpShareModal.Open = false; return true },
		m.renderSSHHTTPShareModal)
	reg("ssh_rev_proxy_modal", 67,
		func() bool { return m.sshWS.revProxyModal.Open },
		func() bool { m.sshWS.revProxyModal.Open = false; return true },
		m.renderSSHRevProxyModal)
	reg("ssh_vault_lock_modal", 68,
		func() bool { return m.sshWS.vaultLockModal.Open },
		func() bool { m.sshWS.vaultLockModal.Open = false; return true },
		m.renderSSHVaultLockModal)
	reg("ssh_ai_copilot_modal", 69,
		func() bool { return m.sshWS.aiCopilotModal.Open },
		func() bool {
			if m.sshWS.aiCopilotModal.Cancel != nil {
				m.sshWS.aiCopilotModal.Cancel()
				m.sshWS.aiCopilotModal.Cancel = nil
			}
			m.sshWS.aiCopilotModal.Open = false
			return true
		},
		m.renderSSHAICopilotModal)
}

// --- host.LifecycleHook ---

// OnEnter syncs SSH configuration and marks visible terminal tabs active.
func (m *Module) OnEnter() {
	if m.host != nil {
		m.sshCfg = m.host.Config().SSH
		m.sshCfg.Normalize()
	}
	m.syncTerminalVisibility()
}

// OnLeave marks SSH terminal tabs invisible so PTY redraws pause while off-screen.
func (m *Module) OnLeave() {
	m.syncTerminalVisibility()
}

// BeforeQuit reports no blocking unsaved drafts for the SSH module.
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown cleanly tears down background watchers, active sessions, tunnels, proxies, SFTP clients, and stores.
func (m *Module) Shutdown(_ context.Context) error {
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
	m.closeStopCh()
	m.shutdownSSHWorkspace()
	return nil
}

// BeforeStorageRestore releases cached sshcore.Store handles before backup restore without terminating live SSH sessions.
func (m *Module) BeforeStorageRestore(_ context.Context) error {
	m.sshHistSeq++
	if m.sshWS == nil || m.isDemo() {
		return nil
	}
	if m.sshWS.store != nil {
		_ = m.sshWS.store.Close()
		m.sshWS.store = nil
	}
	return nil
}

// AfterStorageRestore reattaches sshcore.Store to the reopened Hub CoreDB and reloads SSH hosts and metadata.
func (m *Module) AfterStorageRestore(hub *storage.Hub) {
	if m.sshWS == nil || m.isDemo() {
		return
	}
	var st *sshcore.Store
	if hub != nil && hub.Core != nil && hub.Core.DB() != nil {
		if attached, err := sshcore.AttachDB(hub.Core.DB()); err == nil {
			st = attached
		}
	}
	m.updateUI(func() {
		if m.sshWS == nil || m.isDemo() {
			if st != nil {
				_ = st.Close()
			}
			return
		}
		m.sshWS.store = st
		m.sshWS.vaultLock = sshcore.NewVaultLockManager(st)
		m.sshHistRecords = nil
		m.sshHistLoadedAt = time.Time{}
		m.sshHistErr = ""
		m.reloadSSHStoreLocked()
	})
}

// --- host.BackgroundTicker ---

// OnTick performs periodic SSH host telemetry sampling, vault idle lock enforcement, and ~/.ssh/config watching.
// Host dispatches OnTick on the UI thread, so avoid re-enqueueing an unconditional UpdateUI repaint every second.
func (m *Module) OnTick(now time.Time, tickCount int) {
	if m.sshWS == nil || m.isDemo() {
		return
	}
	if m.sshCfg.BottomMonitorEnabled && m.activeModule() == host.ModuleSSH {
		interval := time.Duration(max(2, m.sshCfg.MonitorIntervalSec)) * time.Second
		if ft := m.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.Connected && now.Sub(m.lastSSHMonAt) >= interval {
			m.lastSSHMonAt = now
			m.refreshRemoteStatsAsync(ft.HostID, false)
		}
	}
	if tickCount > 0 && tickCount%10 == 0 {
		m.checkSSHVaultIdleLock()
		if m.sshCfg.WatchLocalSSHConfig && m.sshWS.sshCfgWatcher != nil && m.activeModule() == host.ModuleSSH {
			watcher := m.sshWS.sshCfgWatcher
			ws := m.sshWS
			go func() {
				if hosts, changed, err := watcher.RefreshIfChanged(); err == nil && changed {
					m.updateUI(func() {
						if m.sshWS == ws {
							m.sshWS.extSSHHosts = hosts
						}
					})
				}
			}()
		}
	}
}

// --- host.RouteReceiver ---

// OnNavigate handles cross-module navigation payloads targeting hosts, SFTP paths, panels, or local/remote terminal launches.
func (m *Module) OnNavigate(payload any) {
	if payload == nil || m.sshWS == nil {
		return
	}
	switch v := payload.(type) {
	case RoutePayload:
		m.applyRoutePayload(v)
	case *RoutePayload:
		if v != nil {
			m.applyRoutePayload(*v)
		}
	case host.TerminalLaunchRequest:
		_ = m.OpenLocalTerminalTab(v, "")
	case *host.TerminalLaunchRequest:
		if v != nil {
			_ = m.OpenLocalTerminalTab(*v, "")
		}
	case map[string]any:
		rp := RoutePayload{LeftPanelTab: -1}
		if s, ok := v["hostId"].(string); ok {
			rp.HostID = s
		}
		if s, ok := v["remotePath"].(string); ok {
			rp.RemotePath = s
		}
		if b, ok := v["openSftp"].(bool); ok {
			rp.OpenSFTP = b
		}
		if tab, ok := v["leftPanelTab"].(int); ok {
			rp.LeftPanelTab = tab
		}
		if qc, ok := v["quickConnect"].(string); ok {
			rp.QuickConnect = qc
		}
		if cmd, ok := v["command"].(string); ok {
			rp.Command = cmd
		}
		m.applyRoutePayload(rp)
	case string:
		raw := strings.TrimSpace(v)
		if raw == "" {
			return
		}
		switch strings.ToLower(raw) {
		case "sessions", "hosts":
			m.sshWS.leftCollapsed = false
			m.sshWS.leftPanelTab = 0
			return
		case "sftp":
			m.sshWS.leftCollapsed = false
			m.sshWS.leftPanelTab = 1
			return
		case "tunnels":
			m.sshWS.leftCollapsed = false
			m.sshWS.leftPanelTab = 2
			return
		case "monitor":
			m.sshWS.leftCollapsed = false
			m.sshWS.leftPanelTab = 3
			return
		}
		if strings.HasPrefix(raw, sftpRemotePathPrefix) {
			m.openRemoteParentInSFTP(raw)
			return
		}
		if h, ok := m.findSSHHost(raw); ok {
			m.ConnectSSHHost(h, "", "")
		}
	}
}

func (m *Module) applyRoutePayload(rp RoutePayload) {
	if m.sshWS == nil {
		return
	}
	if rp.LaunchReq != nil {
		_ = m.OpenLocalTerminalTab(*rp.LaunchReq, "")
		return
	}
	if rp.LeftPanelTab >= 0 && rp.LeftPanelTab <= 3 {
		m.sshWS.leftCollapsed = false
		m.sshWS.leftPanelTab = rp.LeftPanelTab
	}
	if rp.OpenSFTP {
		m.OpenRemoteFileInSFTP(rp.HostID, rp.RemotePath)
		return
	}
	if strings.TrimSpace(rp.QuickConnect) != "" {
		m.QuickConnectSSH(rp.QuickConnect)
		return
	}
	if hid := strings.TrimSpace(rp.HostID); hid != "" {
		if h, ok := m.findSSHHost(hid); ok {
			m.ConnectSSHHost(h, "", rp.Command)
		}
	}
}

// --- host.CommandProvider ---

// Commands exposes SSH module actions and every configured host to the global command palette.
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_nav_module_ssh")
	actions := []host.CommandAction{
		{
			ID:       "ssh.open",
			Category: cat,
			Title:    i18n.T("t_nav_module_ssh"),
			Subtitle: i18n.T("t_nav_module_ssh_desc"),
			Keywords: "ssh sftp tunnel remote server terminal",
			Icon:     uikit.IconSSH,
			Priority: 70,
			Execute: func(_ *ui.Context) {
				m.navigate(host.ModuleSSH)
			},
		},
		{
			ID:       "ssh.new_host",
			Category: cat,
			Title:    i18n.T("t_ssh_empty_new_host_btn"),
			Subtitle: i18n.T("t_nav_module_ssh_desc"),
			Keywords: "ssh add new host server connection",
			Icon:     uikit.IconPlus,
			Priority: 68,
			Execute: func(_ *ui.Context) {
				m.navigate(host.ModuleSSH)
				m.openNewHostModal("")
			},
		},
		{
			ID:       "ssh.palette",
			Category: cat,
			Title:    i18n.T("t_ssh_palette_title"),
			Subtitle: i18n.T("t_nav_module_ssh"),
			Keywords: "ssh quick palette connect snippet tunnel",
			Icon:     uikit.IconSearch,
			Priority: 66,
			Execute: func(_ *ui.Context) {
				m.navigate(host.ModuleSSH)
				m.openSSHCommandPalette()
			},
		},
		{
			ID:       "ssh.ai_copilot",
			Category: cat,
			Title:    i18n.T("t_ssh_ai_modal_title"),
			Subtitle: i18n.T("t_nav_module_ssh"),
			Keywords: "ssh ai copilot diagnose command generate ops",
			Icon:     uikit.IconSparkle,
			Priority: 64,
			Execute: func(_ *ui.Context) {
				m.navigate(host.ModuleSSH)
				m.openSSHAICommandGenModal(m.focusedTerminalTab(), "")
			},
		},
	}

	if m.sshWS != nil {
		for _, h := range m.sshWS.hosts {
			hCopy := h
			proto := strings.ToUpper(string(hCopy.EffectiveProtocol()))
			addr := hCopy.Host
			if hCopy.User != "" && addr != "" {
				addr = fmt.Sprintf("%s@%s:%d", hCopy.User, hCopy.Host, hCopy.EffectivePort())
			} else if addr != "" {
				addr = fmt.Sprintf("%s:%d", hCopy.Host, hCopy.EffectivePort())
			}
			prio := 74
			if hCopy.Pinned {
				prio = 82
			}
			actions = append(actions, host.CommandAction{
				ID:       "ssh:" + hCopy.ID,
				Category: "ssh",
				Title:    firstNonEmpty(hCopy.Name, hCopy.Host, hCopy.ID),
				Subtitle: firstNonEmpty(addr, hCopy.Notes),
				Badge:    proto,
				Keywords: strings.Join(hCopy.Tags, " ") + " " + hCopy.Host + " " + hCopy.User + " " + hCopy.EnvTier + " " + proto + " ssh sftp",
				Icon:     uikit.IconSSH,
				Priority: prio,
				Execute: func(_ *ui.Context) {
					m.navigate(host.ModuleSSH)
					m.ConnectSSHHost(hCopy, "", "")
				},
			})
		}
	}
	return actions
}

// --- host.DemoLoader ---

// LoadDemoData seeds the full interactive SSH demo workspace (hosts, split tabs, SFTP, tunnels, snippets, telemetry).
func (m *Module) LoadDemoData() {
	if m.sshWS == nil {
		m.initSSHWorkspace()
	}
	m.loadDemoSSHWorkspace()
}

// RefreshDemoLocalizedData re-localizes demo SSH folder, tunnel, and snippet titles after a hot locale switch.
func (m *Module) RefreshDemoLocalizedData() {
	if m.sshWS == nil || !m.isDemo() {
		return
	}
	ws := m.sshWS
	for i := range ws.folders {
		switch ws.folders[i].ID {
		case "fld-prod":
			ws.folders[i].Name = i18n.T("t_ssh_demo_folder_prod")
		case "fld-gpu":
			ws.folders[i].Name = i18n.T("t_ssh_demo_folder_gpu")
		case "fld-bastion":
			ws.folders[i].Name = i18n.T("t_ssh_demo_folder_bastion")
		}
	}
	for i := range ws.tunnelRules {
		switch ws.tunnelRules[i].ID {
		case "tun-vllm":
			ws.tunnelRules[i].Name = i18n.T("t_ssh_demo_tunnel_vllm")
		case "tun-socks":
			ws.tunnelRules[i].Name = i18n.T("t_ssh_demo_tunnel_socks")
		case "tun-gw":
			ws.tunnelRules[i].Name = i18n.T("t_ssh_demo_tunnel_gw")
		}
	}
	for i := range ws.snippets {
		switch ws.snippets[i].ID {
		case "snip-1":
			ws.snippets[i].Name = i18n.T("t_ssh_demo_snip_gpu_name")
			ws.snippets[i].Category = i18n.T("t_ssh_demo_snip_gpu_cat")
		case "snip-2":
			ws.snippets[i].Name = i18n.T("t_ssh_demo_snip_sys_name")
			ws.snippets[i].Category = i18n.T("t_ssh_demo_snip_sys_cat")
		case "snip-3":
			ws.snippets[i].Name = i18n.T("t_ssh_demo_snip_claude_name")
		case "snip-4":
			ws.snippets[i].Name = i18n.T("t_ssh_demo_snip_proj_name")
			ws.snippets[i].Category = i18n.T("t_ssh_demo_snip_proj_cat")
		case "snip-5":
			ws.snippets[i].Name = i18n.T("t_ssh_demo_snip_logs_name")
		}
	}
}

// --- sshcore.WorkspacePort implementation ---

// Pool returns the active SSH connection pool managed by this module.
func (m *Module) Pool() *sshcore.Pool {
	if m.sshWS == nil {
		return nil
	}
	return m.sshWS.pool
}

// Store returns the SSH vault SQLite store managed by this module.
func (m *Module) Store() *sshcore.Store {
	if m.sshWS == nil {
		return nil
	}
	return m.sshWS.store
}

// OpenHostTerminal connects to the given SSH host ID and focuses the SSH workspace.
func (m *Module) OpenHostTerminal(hostID string) error {
	if m.sshWS == nil {
		return i18n.NewError("t_ssh_err_workbench_uninitialized", "Embedded terminal workbench is not initialized", nil, nil)
	}
	hid := strings.TrimSpace(hostID)
	h, ok := m.findSSHHost(hid)
	if !ok {
		return fmt.Errorf("ssh host not found: %s", hid)
	}
	m.navigate(host.ModuleSSH)
	m.ConnectSSHHost(h, "", "")
	return nil
}

// OpenRemoteFileInSFTP switches to the SSH module's SFTP panel and navigates to the remote file's parent directory.
func (m *Module) OpenRemoteFileInSFTP(hostID, remotePath string) {
	if m.sshWS == nil {
		return
	}
	if m.guardSSHVaultLocked() {
		return
	}
	m.touchSSHVaultActivity()
	hid := strings.TrimSpace(hostID)
	rp := strings.TrimSpace(remotePath)
	if strings.HasPrefix(rp, sftpRemotePathPrefix) {
		if parsedHost, parsedPath, ok := sftpParseRemoteURI(rp); ok {
			if hid == "" {
				hid = parsedHost
			}
			rp = parsedPath
		}
	}
	if hid == "" {
		return
	}
	targetDir := "~"
	if rp != "" {
		if rp == "~" || rp == "/" || strings.HasSuffix(rp, "/") {
			targetDir = rp
		} else {
			dir := path.Dir(rp)
			if dir != "" && dir != "." {
				targetDir = dir
			}
		}
	}
	m.sshWS.leftCollapsed = false
	m.sshWS.leftPanelTab = 1
	m.sshWS.selectedHostID = hid
	m.navigate(host.ModuleSSH)
	m.loadSFTPDirAsync(hid, targetDir)
}

// HasFocusedTerminal reports whether an embedded SSH terminal pane held focus on the most recent UI frame.
func (m *Module) HasFocusedTerminal() bool {
	return m.lastFrameTerminalFocused
}

// HasFocusedTerminalInContext reports whether any SSH terminal pane currently has keyboard focus in c.
func (m *Module) HasFocusedTerminalInContext(c *ui.Context) bool {
	if c == nil || m.sshWS == nil {
		return false
	}
	for _, tab := range m.sshWS.tabs {
		if tab != nil && tab.widget != nil && (tab.widget.handle.Focused(c) || tab.widget.handle.FocusWithin(c)) {
			return true
		}
	}
	return false
}

// --- sshcore.RemoteFilePort implementation ---

func normalizeRemoteFileTarget(hostID, remotePath string) (string, string) {
	hid := strings.TrimSpace(hostID)
	rp := strings.TrimSpace(remotePath)
	switch {
	case strings.HasPrefix(rp, sftpRemotePathPrefix):
		if parsedHost, parsedPath, ok := sftpParseRemoteURI(rp); ok {
			if hid == "" {
				hid = parsedHost
			}
			rp = parsedPath
		}
	case strings.HasPrefix(rp, "sftp://"):
		rest := strings.TrimPrefix(rp, "sftp://")
		if hPart, pPart, found := strings.Cut(rest, "/"); found && strings.TrimSpace(hPart) != "" {
			if hid == "" {
				hid = strings.TrimSpace(hPart)
			}
			rp = "/" + pPart
		}
	}
	return hid, rp
}

func (m *Module) resolveHostDisplayName(hostID string) string {
	if h, ok := m.findSSHHost(hostID); ok {
		return firstNonEmpty(h.Name, h.Host, hostID)
	}
	if m.sshWS != nil && m.sshWS.store != nil {
		if h, ok, err := m.sshWS.store.GetHost(hostID); err == nil && ok {
			return firstNonEmpty(h.Name, h.Host, hostID)
		}
	}
	return hostID
}

func (m *Module) acquireRemoteFileLease(ctx context.Context, hostID string) (*sshcore.Lease, bool, error) {
	ws := m.sshWS
	if ws == nil || ws.pool == nil {
		return nil, false, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if lease, ok := ws.pool.GetActiveLease(hostID); ok && lease != nil && !lease.IsClosed() {
		return lease, false, nil
	}
	prof, found := m.findSSHHost(hostID)
	if !found && ws.store != nil {
		if stored, ok, err := ws.store.GetHost(hostID); err == nil && ok {
			prof = stored
			found = true
		}
	}
	if !found {
		return nil, false, i18n.NewError("t_ssh_toast_remote_not_connected_desc", "SSH is not connected. Connect to {host} first.", i18n.Args{"host": hostID}, nil)
	}
	if ws.vaultLock != nil && ws.vaultLock.IsLocked() {
		return nil, false, i18n.NewError("t_ssh_vault_locked_desc", "SSH credential vault is locked", nil, nil)
	}
	effective, _ := sshcore.ResolveEffectiveHost(prof, ws.folders)
	if effective.EffectiveProtocol() != sshcore.ProtocolSSH {
		return nil, false, fmt.Errorf("host %s does not support SFTP file operations", hostID)
	}
	if effective.KeepAliveSec == 0 {
		if m.sshCfg.KeepAliveSec == 0 {
			effective.KeepAliveSec = -1
		} else {
			effective.KeepAliveSec = m.sshCfg.KeepAliveSec
		}
	}
	if effective.ConnectTimeoutSec == 0 {
		effective.ConnectTimeoutSec = m.sshCfg.ConnectTimeoutSec
	}
	lease, err := ws.pool.Acquire(ctx, effective)
	if err != nil {
		return nil, false, err
	}
	return lease, true, nil
}

func defaultDemoRemoteConfigContent(hostName, remotePath string) string {
	lower := strings.ToLower(remotePath)
	switch {
	case strings.HasSuffix(lower, ".toml"):
		return fmt.Sprintf("# Remote config on %s (%s)\nmodel = \"gpt-5.4\"\nmodel_provider = \"agentdeck\"\n\n[model_providers.agentdeck]\nname = \"AgentDeck Gateway\"\nbase_url = \"http://127.0.0.1:18787/proxy/codex\"\nwire_api = \"responses\"\n", hostName, remotePath)
	case strings.HasSuffix(lower, ".md"):
		return fmt.Sprintf("# Remote Agent Rules (%s)\n\n- Keep patches minimal and well-tested.\n- Never leak secrets into remote configs.\n", hostName)
	case strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml"):
		return fmt.Sprintf("# Remote config on %s\nservice:\n  host: %s\n  path: %s\n", hostName, hostName, remotePath)
	default:
		return "{\n  \"model\": \"claude-sonnet-4-5-20250929\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"http://127.0.0.1:18787/proxy/claude\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"agentdeck-gateway\"\n  }\n}\n"
	}
}

// ReadRemoteFile reads a remote file over SFTP (or returns realistic demo content in demo mode).
func (m *Module) ReadRemoteFile(ctx context.Context, hostID, remotePath string) ([]byte, string, time.Time, error) {
	hid, rp := normalizeRemoteFileTarget(hostID, remotePath)
	if hid == "" || rp == "" {
		return nil, hid, time.Time{}, fmt.Errorf("remote host and path are required")
	}
	hostName := m.resolveHostDisplayName(hid)
	if m.isDemo() {
		m.remoteMu.RLock()
		var content string
		var ok bool
		if m.sshWS != nil && m.sshWS.demoSFTPFiles != nil {
			content, ok = m.sshWS.demoSFTPFiles[rp]
		}
		m.remoteMu.RUnlock()
		if !ok {
			content = defaultDemoRemoteConfigContent(hostName, rp)
		}
		return []byte(content), hostName, time.Now(), nil
	}
	ws := m.sshWS
	if ws == nil || ws.sftpMgr == nil || ws.pool == nil {
		return nil, hostName, time.Time{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
	}
	lease, ownedLease, err := m.acquireRemoteFileLease(ctx, hid)
	if err != nil {
		return nil, hostName, time.Time{}, err
	}
	if ownedLease {
		defer ws.pool.Release(lease.HostID, false)
	}
	text, info, err := ws.sftpMgr.ReadTextFile(ctx, lease, rp, sftpDefaultMaxEditBytes)
	if err != nil {
		return nil, hostName, time.Time{}, err
	}
	var mtime time.Time
	if info != nil {
		mtime = info.ModTime()
	}
	return []byte(text), hostName, mtime, nil
}

// WriteRemoteFile writes content atomically to a remote file over SFTP (or updates demo state in demo mode).
func (m *Module) WriteRemoteFile(ctx context.Context, hostID, remotePath string, content []byte) (time.Time, error) {
	hid, rp := normalizeRemoteFileTarget(hostID, remotePath)
	if hid == "" || rp == "" {
		return time.Time{}, fmt.Errorf("remote host and path are required")
	}
	if m.isDemo() {
		m.remoteMu.Lock()
		if m.sshWS != nil {
			if m.sshWS.demoSFTPFiles == nil {
				m.sshWS.demoSFTPFiles = map[string]string{}
			}
			m.sshWS.demoSFTPFiles[rp] = string(content)
		}
		m.remoteMu.Unlock()
		return time.Now(), nil
	}
	ws := m.sshWS
	if ws == nil || ws.sftpMgr == nil || ws.pool == nil {
		return time.Time{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
	}
	lease, ownedLease, err := m.acquireRemoteFileLease(ctx, hid)
	if err != nil {
		return time.Time{}, err
	}
	if ownedLease {
		defer ws.pool.Release(lease.HostID, false)
	}
	if err := ws.sftpMgr.WriteTextFileAtomic(ctx, lease, rp, string(content)); err != nil {
		return time.Time{}, err
	}
	mtime := time.Now()
	if cli, home, serr := ws.sftpMgr.Client(ctx, lease); serr == nil {
		if st, stErr := cli.Stat(sftpResolvePath(rp, home)); stErr == nil {
			mtime = st.ModTime()
		}
	}
	return mtime, nil
}

// --- registry.RemoteDiscoveryProvider implementation ---

func cloneMCPServerConfig(src appcfg.MCPServerConfig) appcfg.MCPServerConfig {
	dst := src
	if len(src.Args) > 0 {
		dst.Args = append([]string(nil), src.Args...)
	}
	if len(src.Env) > 0 {
		dst.Env = make(map[string]string, len(src.Env))
		for k, v := range src.Env {
			dst.Env[k] = v
		}
	}
	if len(src.Headers) > 0 {
		dst.Headers = make(map[string]string, len(src.Headers))
		for k, v := range src.Headers {
			dst.Headers[k] = v
		}
	}
	if len(src.EnabledAgents) > 0 {
		dst.EnabledAgents = make(map[string]bool, len(src.EnabledAgents))
		for k, v := range src.EnabledAgents {
			dst.EnabledAgents[k] = v
		}
	}
	return dst
}

// RemoteSnapshot returns defensive copies of all remote SSH environments, agents, sessions, rules, and MCP servers.
func (m *Module) RemoteSnapshot() registry.RemoteDiscoverySnapshot {
	m.remoteMu.RLock()
	defer m.remoteMu.RUnlock()

	var snap registry.RemoteDiscoverySnapshot
	envIDs := make([]string, 0, len(m.remoteEnvs))
	seenEnv := make(map[string]bool, len(m.remoteEnvs))
	for id := range m.remoteEnvs {
		envIDs = append(envIDs, id)
		seenEnv[id] = true
	}
	for id := range m.remoteAgents {
		if !seenEnv[id] {
			envIDs = append(envIDs, id)
			seenEnv[id] = true
		}
	}
	for id := range m.remoteSessions {
		if !seenEnv[id] {
			envIDs = append(envIDs, id)
			seenEnv[id] = true
		}
	}
	for id := range m.remoteRules {
		if !seenEnv[id] {
			envIDs = append(envIDs, id)
			seenEnv[id] = true
		}
	}
	for id := range m.remoteMCP {
		if !seenEnv[id] {
			envIDs = append(envIDs, id)
			seenEnv[id] = true
		}
	}
	sort.Strings(envIDs)

	for _, envID := range envIDs {
		if env, ok := m.remoteEnvs[envID]; ok {
			snap.Envs = append(snap.Envs, env)
		}
		for _, ag := range m.remoteAgents[envID] {
			agCopy := ag
			if len(ag.Files) > 0 {
				agCopy.Files = append([]registry.DiscoveredFile(nil), ag.Files...)
			}
			snap.Agents = append(snap.Agents, agCopy)
		}
		if list := m.remoteSessions[envID]; len(list) > 0 {
			snap.Sessions = append(snap.Sessions, list...)
		}
		if list := m.remoteRules[envID]; len(list) > 0 {
			snap.Rules = append(snap.Rules, list...)
		}
		for _, srv := range m.remoteMCP[envID] {
			snap.MCPServers = append(snap.MCPServers, cloneMCPServerConfig(srv.MCPServerConfig))
		}
	}
	if len(snap.Sessions) > 1 {
		sort.Slice(snap.Sessions, func(i, j int) bool {
			if snap.Sessions[i].LastActiveAt != snap.Sessions[j].LastActiveAt {
				return snap.Sessions[i].LastActiveAt > snap.Sessions[j].LastActiveAt
			}
			return snap.Sessions[i].Key < snap.Sessions[j].Key
		})
	}
	return snap
}

// --- HostContext adapter helpers ---

func (m *Module) ensureStopCh() {
	m.stopMu.Lock()
	if m.stopCh == nil || m.stopped {
		m.stopCh = make(chan struct{})
		m.stopped = false
	}
	m.stopMu.Unlock()
}

func (m *Module) closeStopCh() {
	m.stopMu.Lock()
	if m.stopCh != nil && !m.stopped {
		close(m.stopCh)
		m.stopped = true
	}
	m.stopMu.Unlock()
}

func (m *Module) ensureRemoteMaps() {
	if m.remoteEnvs == nil {
		m.remoteEnvs = map[string]envscan.Environment{}
	}
	if m.remoteAgents == nil {
		m.remoteAgents = map[string][]registry.DiscoveredAgent{}
	}
	if m.remoteRules == nil {
		m.remoteRules = map[string][]model.RuleFile{}
	}
	if m.remoteSessions == nil {
		m.remoteSessions = map[string][]model.SessionMeta{}
	}
	if m.remoteMCP == nil {
		m.remoteMCP = map[string][]sftpRemoteMCPServer{}
	}
}

func (m *Module) hostConfig() appcfg.Config {
	if m.host == nil {
		cfg := appcfg.DefaultConfig()
		cfg.SSH = m.sshCfg
		return cfg
	}
	cfg := m.host.Config()
	cfg.SSH = m.sshCfg
	return cfg
}

func (m *Module) saveSSHConfigAsync() {
	m.sshCfg.Normalize()
	if m.host == nil {
		return
	}
	m.syncingConfig = true
	m.host.UpdateConfig(func(c *appcfg.Config) {
		c.SSH = m.sshCfg
	})
	m.host.SaveConfigAsync()
	m.syncingConfig = false
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	fn()
}

func (m *Module) pushToast(title, desc, kind string) {
	if m.host == nil {
		return
	}
	m.host.Toast(host.ToastSpec{
		Title:       title,
		Description: desc,
		Kind:        kind,
	})
}

func (m *Module) confirm(spec host.ConfirmSpec) {
	if m.host == nil {
		return
	}
	m.host.Confirm(spec)
}

func (m *Module) navigate(id host.ModuleID) {
	if m.host == nil {
		return
	}
	m.host.Navigate(id, nil)
}

func (m *Module) navigateWithPayload(id host.ModuleID, payload any) {
	if m.host == nil {
		return
	}
	m.host.Navigate(id, payload)
}

func (m *Module) showAndFocus() {
	if m.host != nil {
		m.host.ShowAndFocus()
	}
}

func (m *Module) activeModule() host.ModuleID {
	if m.host == nil {
		return host.ModuleSSH
	}
	return m.host.ActiveModule()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host == nil || m.host.DisableDesktop()
}

func (m *Module) isWritable() bool {
	if m.host == nil {
		return true
	}
	return m.host.Writable()
}

func (m *Module) dataDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.DataDir()
}

func (m *Module) win() *mygo.Window {
	if m.host == nil {
		return nil
	}
	return m.host.Window()
}

func (m *Module) hub() *storage.Hub {
	if m.host == nil {
		return nil
	}
	return m.host.Hub()
}

func (m *Module) searchQuery() string {
	if m.host == nil {
		return ""
	}
	return m.host.Query()
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (m *Module) effectiveLocale() string {
	if m.host != nil {
		return m.host.EffectiveLocale()
	}
	return i18n.Active()
}

func (m *Module) kvLabelWidth(cjkW, nonCJKW float32) float32 {
	return uikit.KVLabelWidth(m.effectiveLocale(), cjkW, nonCJKW)
}

func (m *Module) effectiveTimeLocation() *time.Location {
	if m == nil {
		return time.Local
	}
	return m.hostConfig().EffectiveLocation()
}

func (m *Module) formatShortTime(ms int64) string {
	return uikit.FormatShortTime(ms, m.effectiveTimeLocation())
}

func (m *Module) formatDateTimeWithTZ(t time.Time) string {
	cfg := m.hostConfig()
	return uikit.FormatDateTimeWithTZ(t, cfg.EffectiveLocation(), cfg.NormalizedTimeZone())
}

func (m *Module) effectiveFileIconPack() uikit.FileIconPackID {
	return uikit.ParseFileIconPack(m.hostConfig().FileIconTheme)
}

func (m *Module) isWorkspaceMode() bool {
	if cw, ok := host.UseService[host.CodeWorkspacePort](m.host); ok && cw != nil {
		return cw.IsWorkspaceMode()
	}
	return false
}

func (m *Module) isMainWindowInteractable() bool {
	if m.windowHidden.Load() {
		return false
	}
	if !m.disableDesktop() {
		if w := m.win(); w != nil {
			if w.IsMinimized() || !w.IsVisible() {
				return false
			}
			return w.IsFocused()
		}
	}
	return true
}

func (m *Module) isWindowVisible() bool {
	return m.win() != nil && !m.windowHidden.Load()
}

func (m *Module) copyTextToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.hostConfig().PrivacyMask {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.pushToast(title, preview, "success")
}

func (m *Module) openAgentConfig(agentKey string, fileIndex int) {
	if m.host != nil && m.host.Editor() != nil {
		if err := m.host.Editor().OpenAgentConfig(agentKey, fileIndex); err != nil {
			m.pushToast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.FormatError(err), "error")
		}
	}
}

func (m *Module) remoteAgentsForEnv(envID string) []registry.DiscoveredAgent {
	seen := map[string]bool{}
	var out []registry.DiscoveredAgent
	if port, ok := host.UseService[registry.AgentRuntimePort](m.host); ok && port != nil {
		for _, ag := range port.Agents() {
			if ag.Env.ID == envID && ag.Installed {
				seen[ag.Key] = true
				out = append(out, ag)
			}
		}
	}
	m.remoteMu.RLock()
	localRemote := append([]registry.DiscoveredAgent(nil), m.remoteAgents[envID]...)
	m.remoteMu.RUnlock()
	for _, ag := range localRemote {
		if ag.Env.ID == envID && ag.Installed && !seen[ag.Key] {
			seen[ag.Key] = true
			out = append(out, ag)
		}
	}
	return out
}

func (m *Module) renderCompactIconBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, tip string, active bool) bool {
	btn := ui.ButtonBase(c.Key("cib-"+key)).Size(26, 26).Radius(6).Center().
		Cursor(ui.CursorPointer).Label(tip)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub)
	}
	col := p.TextSecondary
	if active {
		col = p.Accent
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(13.5, 13.5).TextColor(col)
	})
	return btn.Clicked()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
