package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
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
	uiMu          sync.Mutex
	queueUI       bool
	pendingUI     []func()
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
	if fn == nil {
		return
	}
	if h.queueUI {
		h.uiMu.Lock()
		h.pendingUI = append(h.pendingUI, fn)
		h.uiMu.Unlock()
		return
	}
	fn()
}

func (h *stubSSHHost) DrainUI() {
	for {
		h.uiMu.Lock()
		if len(h.pendingUI) == 0 {
			h.uiMu.Unlock()
			return
		}
		batch := h.pendingUI
		h.pendingUI = nil
		h.uiMu.Unlock()
		for _, fn := range batch {
			fn()
		}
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
	if got := h.Overlays().Len(); got != 31 {
		t.Fatalf("expected 31 SSH overlays registered, got %d", got)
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
		{"ssh_cred_prompt_modal", func() { m.sshWS.credPromptModal.Open = true }},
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
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					m.Render(p)
				})
				h.Overlays().RenderAll(p)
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
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				m.Render(pDark)
			})
			h.Overlays().RenderAll(pDark)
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
		func() { m.openSSHImportModal("paste") },
		func() { m.openSSHExportModal(sshcore.ExportFormatURI) },
	}
	for _, openFn := range modalOpeners {
		openFn()
		for _, dark := range []bool{false, true} {
			p := uikit.PaletteFor(dark)
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					m.Render(p)
				})
				h.Overlays().RenderAll(p)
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
	ttEmpty := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mEmpty.Render(pLight)
		})
	}, 1280, 780)
	ttEmpty.Frame()
}

func TestSSHImportSingleDialogSelectableCopyAndRender(t *testing.T) {
	prevLang := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prevLang) })

	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.RegisterOverlays(h.Overlays())

	// 1. 打开单弹窗导入并灌入多协议 GB18030 预览 + 模拟错误与警告
	m.openSSHImportModal("paste")
	im := &m.sshWS.importModal
	im.FilePath = `C:\Users\ssx\Desktop\MobaXterm Sessions.mxtsessions`
	im.ShowPasteEditor = false
	im.ErrMsg = "simulated turso import error detail"
	items := make([]sshcore.ParsedHostItem, 0, 58)
	for i := 0; i < 6; i++ {
		items = append(items, sshcore.ParsedHostItem{
			FolderPath: "核心生产/Linux集群",
			Profile: sshcore.HostProfile{
				Name:     "prod-ssh-" + strconv.Itoa(i+1),
				Protocol: sshcore.ProtocolSSH,
				Host:     "10.10.1." + strconv.Itoa(i+10),
				Port:     22,
				User:     "root",
			},
		})
	}
	for i := 0; i < 52; i++ {
		items = append(items, sshcore.ParsedHostItem{
			FolderPath: "办公桌面/Windows节点",
			Profile: sshcore.HostProfile{
				Name:     "office-rdp-" + strconv.Itoa(i+1),
				Protocol: sshcore.ProtocolRDP,
				Host:     "10.20.2." + strconv.Itoa(i+10),
				Port:     63333,
				User:     "Administrator",
			},
			Duplicate: i == 0,
		})
	}
	prev := sshcore.ImportPreview{
		Source:           im.FilePath,
		DetectedFormat:   sshcore.ImportFormatMobaXterm,
		DetectedEncoding: "GB18030",
		Items:            items,
		Folders:          []string{"核心生产/Linux集群", "办公桌面/Windows节点"},
		DuplicateCount:   1,
		Warnings:         []string{"Skipped unsupported local shell entry"},
	}
	im.Preview = &prev
	im.ProtoCounts = sshcore.ImportPreviewProtocolCounts(prev)
	im.EnabledProtocols = map[sshcore.HostProtocol]bool{
		sshcore.ProtocolSSH: true,
		sshcore.ProtocolRDP: true,
	}
	m.rebuildEffectiveImportPreview()

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pDark)
		})
		h.Overlays().RenderAll(pDark)
	}, 1280, 820)
	tt.Frame()

	// 验证零 Tab：不再出现旧版 Segmented 双 Tab 切换
	if tt.HasText(i18n.T("t_ssh_portability_tab_file")) || tt.HasText(i18n.T("t_ssh_portability_tab_paste")) {
		t.Fatalf("legacy segmented tabs should be removed from single-dialog SSH import")
	}
	// 验证编码转码徽章与多协议筛选条可见
	if !tt.HasText("SSH (6)") || !tt.HasText("RDP (52)") {
		t.Fatalf("expected multi-protocol filter chips visible, texts=%v", tt.Texts())
	}

	// 验证弹窗内错误文本真实可选中并支持右键 Copy 菜单
	if err := tt.RightClick(im.ErrMsg); err != nil {
		t.Fatalf("RightClick on error text failed: %v", err)
	}
	menuItems := tt.Menu()
	if len(menuItems) == 0 {
		t.Fatalf("expected selectable text context menu on error banner, got empty menu")
	}
	tt.CloseMenu()

	// 验证点击「复制错误」按钮将完整错误写入剪贴板
	if err := tt.Click(i18n.T("t_ssh_portability_btn_copy_error")); err != nil {
		t.Fatalf("Click copy error button failed: %v", err)
	}
	if len(h.copiedTexts) == 0 || h.copiedTexts[len(h.copiedTexts)-1] != im.ErrMsg {
		t.Fatalf("expected error copied to clipboard, got %v", h.copiedTexts)
	}

	// 验证点击「仅 SSH」即时过滤为 6 条 SSH 主机
	if err := tt.Click(i18n.T("t_ssh_portability_proto_only_ssh")); err != nil {
		t.Fatalf("Click SSH Only button failed: %v", err)
	}
	if got := len(m.activeImportPreview().Items); got != 6 {
		t.Fatalf("expected 6 SSH items after clicking SSH Only, got %d", got)
	}

	// 可选导出视觉验收截图
	if capDir := os.Getenv("CAPTURE_SSH_IMPORT_DIR"); capDir != "" {
		_ = os.MkdirAll(capDir, 0o755)
		// 1. 暗色模式：全协议预览 + GB18030 转码徽章 + 错误复制条 + 分页栏
		im.EnabledProtocols[sshcore.ProtocolRDP] = true
		m.rebuildEffectiveImportPreview()
		tt.Frame()
		if f, err := os.Create(filepath.Join(capDir, "ssh_import_dark_preview.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		// 2. 亮色模式：默认空白初始单弹窗（顶部拖放/选文件/快捷键 + 可折叠粘贴框）
		m.openSSHImportModal("paste")
		pLight := uikit.PaletteFor(false)
		ttLight := ui.NewTester(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				m.Render(pLight)
			})
			h.Overlays().RenderAll(pLight)
		}, 1280, 820)
		ttLight.Frame()
		if f, err := os.Create(filepath.Join(capDir, "ssh_import_light_initial.png")); err == nil {
			_ = png.Encode(f, ttLight.Image())
			_ = f.Close()
		}
	}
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

func TestSSHSettingsModalScrollbackPresets100K(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.RegisterOverlays(h.Overlays())

	m.sshWS.settingsModalOpen = true
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pDark)
		})
		h.Overlays().RenderAll(pDark)
	}, 1280, 900)
	tt.Frame()

	for _, want := range []string{"2,000", "10,000", "32,767", "50,000", "100,000"} {
		if !tt.HasText(want) {
			t.Fatalf("expected SSH settings scrollback preset %q to render, texts=%v", want, tt.Texts())
		}
	}

	if err := tt.Click("50,000"); err != nil {
		t.Fatalf("Click 50,000 scrollback preset failed: %v", err)
	}
	if m.sshCfg.ScrollbackLines != 50000 {
		t.Fatalf("expected ScrollbackLines=50000 after clicking 50,000 preset, got %d", m.sshCfg.ScrollbackLines)
	}

	if err := tt.Click("100,000"); err != nil {
		t.Fatalf("Click 100,000 scrollback preset failed: %v", err)
	}
	if m.sshCfg.ScrollbackLines != 100000 {
		t.Fatalf("expected ScrollbackLines=100000 after clicking 100,000 preset, got %d", m.sshCfg.ScrollbackLines)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads in SSH settings modal, got %v", u)
	}
}

func TestSSHTerminalCanvasStableAcrossUIBump(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.RegisterOverlays(h.Overlays())

	tab := m.focusedTerminalTab()
	if tab == nil {
		t.Fatal("expected demo SSH workspace to have an active focused terminal tab")
	}

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pDark)
		})
		h.Overlays().RenderAll(pDark)
	}, 1280, 780)
	tt.Frame()

	if tab.widget == nil || !tab.widget.handle.Valid() {
		t.Fatal("expected terminal canvas widget handle to be mounted and valid")
	}
	origHandle := tab.widget.handle
	origHandle.Focus()
	tt.Frame()
	if !tab.widget.focused {
		t.Fatal("expected terminal canvas widget to receive focus")
	}

	// Trigger coarse UI bumps, sidebar switches, search bar toggle, and status updates.
	// The terminal canvas element MUST stay mounted and focused without remounting!
	tab.StatusText = "updated-status"
	m.sshWS.searchOpen = true
	m.sshWS.leftPanelTab = 1
	uikit.BumpUI()
	tt.Frame()

	m.sshWS.searchOpen = false
	m.sshWS.leftPanelTab = 0
	uikit.BumpUI()
	tt.Frame()

	if tab.widget.handle != origHandle || !tab.widget.handle.Valid() {
		t.Fatalf("terminal canvas remounted on coarse UIRev bump: orig=%v now=%v valid=%v", origHandle, tab.widget.handle, tab.widget.handle.Valid())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads in SSH workspace, got %v", u)
	}
}

func TestSSHSessionTreeCompactSingleLineAndNoQuickConnect(t *testing.T) {
	prevLang := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prevLang) })

	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.RegisterOverlays(h.Overlays())

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pDark)
		})
		h.Overlays().RenderAll(pDark)
	}, 1280, 780)
	tt.Frame()

	texts := tt.Texts()
	hasExactText := func(target string) bool {
		for _, txt := range texts {
			if txt == target {
				return true
			}
		}
		return false
	}

	// 1. 确认已彻底移除冗余的「SSH 快速连接 / 直连」条
	if hasExactText(i18n.T("t_ssh_quick_connect_go")) || hasExactText(i18n.T("t_ssh_quick_connect_label")) || tt.HasText(i18n.T("t_ssh_quick_connect_placeholder")) {
		t.Fatalf("expected quick-connect bar removed from SSH tree panel, texts=%v", texts)
	}
	// 2. 选中首个主机时，常态下不在主机项下方展开多行「连接」「取消星标」「编辑」按钮条（保持紧凑单行）
	if hasExactText(i18n.T("t_ssh_host_btn_connect")) || hasExactText(i18n.T("t_ssh_host_btn_unpin")) || hasExactText(i18n.T("t_ssh_action_edit")) {
		t.Fatalf("expected compact single-line host row without expanded multi-button bar, texts=%v", texts)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads in compact SSH tree, got %v", u)
	}

	// 3. MobaXterm 导入预览展示「不含密码、分组默认收起」说明横幅
	m.openSSHImportModal("paste")
	im := &m.sshWS.importModal
	im.FilePath = `C:\Users\ssx\Desktop\MobaXterm Sessions.mxtsessions`
	im.ShowPasteEditor = false
	prev := sshcore.ImportPreview{
		Source:           im.FilePath,
		DetectedFormat:   sshcore.ImportFormatMobaXterm,
		DetectedEncoding: "GB18030",
		Folders:          []string{"archive/cluster_a"},
		Items: []sshcore.ParsedHostItem{
			{
				FolderPath: "archive/cluster_a",
				Profile: sshcore.HostProfile{
					Name:     "node-01",
					Protocol: sshcore.ProtocolSSH,
					Host:     "10.0.1.11",
					Port:     22,
					User:     "root",
				},
			},
		},
	}
	im.Preview = &prev
	m.rebuildEffectiveImportPreview()
	uikit.BumpUI()
	tt.Frame()
	if !tt.HasText(i18n.T("t_ssh_portability_mobaxterm_no_passwords_hint")) {
		t.Fatalf("expected MobaXterm no-password info banner in import modal")
	}

	// 4. Demo 导入落库后，新建分组默认收起
	m.commitImportModal()
	foundArchive := false
	for _, f := range m.sshWS.folders {
		if f.Name == "archive" || f.Name == "cluster_a" {
			foundArchive = true
			if f.Expanded || m.sshWS.folderExpanded[f.ID] {
				t.Fatalf("expected demo imported folder %q collapsed by default", f.Name)
			}
		}
	}
	if !foundArchive {
		t.Fatalf("expected demo imported MobaXterm folders created")
	}

	if capDir := os.Getenv("CAPTURE_SSH_TREE_DIR"); capDir != "" {
		_ = os.MkdirAll(capDir, 0o755)
		uikit.BumpUI()
		tt.Frame()
		if f, err := os.Create(filepath.Join(capDir, "ssh_tree_compact_dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		pLight := uikit.PaletteFor(false)
		ttLight := ui.NewTester(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				m.Render(pLight)
			})
			h.Overlays().RenderAll(pLight)
		}, 1280, 780)
		ttLight.Frame()
		if f, err := os.Create(filepath.Join(capDir, "ssh_tree_compact_light.png")); err == nil {
			_ = png.Encode(f, ttLight.Image())
			_ = f.Close()
		}
	}
}

func TestSSHTreeContextMenuSurvivesMouseMoveAndUnrelatedUIRev(t *testing.T) {
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive("zh-Hans") })

	h := newStubSSHHost(false)
	h.dataDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	fParent, err := m.sshWS.store.SaveFolder(sshcore.Folder{Name: "导入分组Alpha"})
	if err != nil {
		t.Fatalf("SaveFolder failed: %v", err)
	}
	if _, err := m.sshWS.store.SaveHost(sshcore.HostProfile{
		FolderID: fParent.ID,
		Name:     "子机-01",
		Protocol: sshcore.ProtocolSSH,
		Host:     "10.10.1.11",
		Port:     22,
		User:     "root",
	}); err != nil {
		t.Fatalf("SaveHost in folder failed: %v", err)
	}
	hRoot, err := m.sshWS.store.SaveHost(sshcore.HostProfile{
		Name:     "根主机-Alpha",
		Protocol: sshcore.ProtocolSSH,
		Host:     "10.10.1.20",
		Port:     22,
		User:     "ops",
	})
	if err != nil {
		t.Fatalf("SaveHost root failed: %v", err)
	}
	m.reloadSSHHostsAndFoldersOnly()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
	}, 1280, 780)
	tt.Frame()

	// 1. 先悬停在根主机上（触发 hoveredSig=true），再右键打开弹出菜单
	if err := tt.Hover("根主机-Alpha"); err != nil {
		t.Fatalf("Hover host failed: %v", err)
	}
	tt.Frame()
	if err := tt.RightClick("根主机-Alpha"); err != nil {
		t.Fatalf("RightClick host failed: %v", err)
	}
	tt.Frame()

	editLbl := i18n.T("t_ssh_host_menu_edit")
	selectHostLbl := i18n.T("t_ssh_host_menu_select")
	if !tt.HasExactText(editLbl) || !tt.HasExactText(selectHostLbl) {
		t.Fatalf("expected host context menu open with %q and %q, texts=%v", editLbl, selectHostLbl, tt.Texts())
	}

	// 2. 移动鼠标滑过多个菜单项（离开宿主行，触发 card.OnHover(false) + 菜单项高亮切换）并并发触发无关全局 UIRev / treeRev 刷新
	if rEdit, ok := tt.Find(editLbl); ok {
		tt.MoveTo(rEdit.Center())
		tt.Frame()
	}
	if rSel, ok := tt.Find(selectHostLbl); ok {
		tt.MoveTo(rSel.Center())
		tt.Frame()
	}
	uikit.BumpUI()
	tt.Frame()
	m.bumpTree()
	tt.Frame()
	uikit.BumpUI()
	tt.Frame()

	if !tt.HasExactText(selectHostLbl) {
		t.Fatalf("host context menu disappeared after mouse move + unrelated UIRev bumps! texts=%v", tt.Texts())
	}

	// 点击菜单中的「勾选（加入批量操作）」应真实生效
	if err := tt.Click(selectHostLbl); err != nil {
		t.Fatalf("Click host context menu item failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.selectedHostIDs[hRoot.ID] {
		t.Fatalf("expected clicking host context menu select item to select host %q", hRoot.ID)
	}
	m.clearSelectedSSHHosts()
	m.bumpTree()
	tt.Frame()

	// 3. 右键分组行，移动鼠标并触发无关 UIRev 刷新后，菜单保持不消失，且可点击「删除分组及全部主机」
	if err := tt.RightClick("导入分组Alpha"); err != nil {
		t.Fatalf("RightClick folder failed: %v", err)
	}
	tt.Frame()
	delWithHostsLbl := i18n.T("t_ssh_folder_delete_with_hosts")
	selFolderLbl := i18n.T("t_ssh_folder_menu_select")
	if !tt.HasExactText(delWithHostsLbl) || !tt.HasExactText(selFolderLbl) {
		t.Fatalf("expected folder context menu with %q and %q, texts=%v", delWithHostsLbl, selFolderLbl, tt.Texts())
	}
	if rDel, ok := tt.Find(delWithHostsLbl); ok {
		tt.MoveTo(rDel.Center())
		tt.Frame()
	}
	uikit.BumpUI()
	tt.Frame()
	m.bumpTree()
	tt.Frame()
	if !tt.HasExactText(delWithHostsLbl) {
		t.Fatalf("folder context menu disappeared after mouse move + UIRev bump!")
	}
	if err := tt.Click(delWithHostsLbl); err != nil {
		t.Fatalf("Click folder delete-with-hosts menu item failed: %v", err)
	}
	tt.Frame()
	if len(h.confirms) != 1 || !h.confirms[0].Danger || h.confirms[0].OnConfirm == nil {
		t.Fatalf("expected danger confirmation for delete folder with hosts, got %+v", h.confirms)
	}
	h.confirms[0].OnConfirm()
	tt.Frame()
	if len(m.sshWS.folders) != 0 || len(m.sshWS.hosts) != 1 || m.sshWS.hosts[0].ID != hRoot.ID {
		t.Fatalf("expected folder and its child host deleted while root host stays, folders=%d hosts=%+v", len(m.sshWS.folders), m.sshWS.hosts)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads during context menu test, got %v", u)
	}
}

func TestSSHMultiSelectModeAndBatchDeleteFoldersAndHosts(t *testing.T) {
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive("zh-Hans") })

	h := newStubSSHHost(false)
	h.dataDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	// 构造典型 MobaXterm 导入后场景：多个默认收起的分组（含嵌套子分组与主机）+ 根级主机
	fImpA, err := m.sshWS.store.SaveFolder(sshcore.Folder{Name: "导入组A"})
	if err != nil {
		t.Fatal(err)
	}
	_ = m.sshWS.store.SetFolderExpanded(fImpA.ID, false)
	fImpASub, err := m.sshWS.store.SaveFolder(sshcore.Folder{ParentID: fImpA.ID, Name: "导入组A子目录"})
	if err != nil {
		t.Fatal(err)
	}
	_ = m.sshWS.store.SetFolderExpanded(fImpASub.ID, false)
	fImpB, err := m.sshWS.store.SaveFolder(sshcore.Folder{Name: "导入组B"})
	if err != nil {
		t.Fatal(err)
	}
	_ = m.sshWS.store.SetFolderExpanded(fImpB.ID, false)
	fKeep, err := m.sshWS.store.SaveFolder(sshcore.Folder{Name: "保留分组"})
	if err != nil {
		t.Fatal(err)
	}
	_ = m.sshWS.store.SetFolderExpanded(fKeep.ID, false)

	for _, hp := range []sshcore.HostProfile{
		{FolderID: fImpA.ID, Name: "a-host-1", Protocol: sshcore.ProtocolSSH, Host: "10.20.0.1", Port: 22, User: "root"},
		{FolderID: fImpASub.ID, Name: "a-sub-host-2", Protocol: sshcore.ProtocolSSH, Host: "10.20.0.2", Port: 22, User: "root"},
		{FolderID: fImpB.ID, Name: "b-host-1", Protocol: sshcore.ProtocolSSH, Host: "10.20.0.3", Port: 22, User: "root"},
		{FolderID: fKeep.ID, Name: "keep-in-folder", Protocol: sshcore.ProtocolSSH, Host: "10.20.0.4", Port: 22, User: "root"},
		{Name: "root-del", Protocol: sshcore.ProtocolSSH, Host: "10.20.0.5", Port: 22, User: "root"},
		{Name: "root-keep", Protocol: sshcore.ProtocolSSH, Host: "10.20.0.6", Port: 22, User: "root"},
	} {
		if _, err := m.sshWS.store.SaveHost(hp); err != nil {
			t.Fatal(err)
		}
	}
	m.reloadSSHHostsAndFoldersOnly()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
	}, 1280, 780)
	tt.Frame()

	// 1. 点击顶部的「多选」按钮进入多选模式
	if err := tt.Click(i18n.T("t_ssh_tree_multi_select")); err != nil {
		t.Fatalf("Click multi-select chip failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.multiSelectMode {
		t.Fatal("expected multiSelectMode=true after clicking multi-select chip")
	}
	if !tt.HasExactText(i18n.T("t_ssh_tree_batch_pick_hint")) || !tt.HasExactText(i18n.T("t_ssh_tree_batch_select_all")) {
		t.Fatalf("expected batch action bar with pick hint and select-all, texts=%v", tt.Texts())
	}

	// 2. 在多选模式下直接点击折叠分组「导入组A」和主机「root-del」即可勾选，无需按住 Ctrl
	if err := tt.Click("导入组A"); err != nil {
		t.Fatalf("Click folder in multi-select mode failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.selectedFolderIDs[fImpA.ID] || m.sshWS.folderExpanded[fImpA.ID] {
		t.Fatalf("expected folder selected without expanding: selected=%v expanded=%v", m.sshWS.selectedFolderIDs[fImpA.ID], m.sshWS.folderExpanded[fImpA.ID])
	}
	if err := tt.Click("root-del"); err != nil {
		t.Fatalf("Click host in multi-select mode failed: %v", err)
	}
	tt.Frame()
	if len(m.sshWS.selectedFolderIDs) != 1 || len(m.sshWS.selectedHostIDs) != 1 {
		t.Fatalf("expected 1 folder + 1 host selected, got folders=%d hosts=%d", len(m.sshWS.selectedFolderIDs), len(m.sshWS.selectedHostIDs))
	}

	// 多选模式下点击分组的展开箭头仍可展开/折叠分组
	if err := tt.Click("toggle-" + fKeep.ID); err != nil {
		t.Fatalf("Click folder expand toggle in multi-select mode failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.folderExpanded[fKeep.ID] || m.sshWS.selectedFolderIDs[fKeep.ID] {
		t.Fatalf("expected chevron toggle to expand without selecting: expanded=%v selected=%v", m.sshWS.folderExpanded[fKeep.ID], m.sshWS.selectedFolderIDs[fKeep.ID])
	}

	if capDir := os.Getenv("CAPTURE_SSH_MULTISELECT_DIR"); capDir != "" {
		_ = os.MkdirAll(capDir, 0o755)
		if f, err := os.Create(filepath.Join(capDir, "ssh_multiselect_dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		pLight := uikit.PaletteFor(false)
		ttLight := ui.NewTester(func() {
			ui.Current().SetMenuPresentation(ui.PopoverMenus)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				m.Render(pLight)
			})
		}, 1280, 780)
		ttLight.Frame()
		if f, err := os.Create(filepath.Join(capDir, "ssh_multiselect_light.png")); err == nil {
			_ = png.Encode(f, ttLight.Image())
			_ = f.Close()
		}
	}

	// 3. 点击「批量删除」-> 确认框应准确列出递归展开的 2 个分组（导入组A + 子目录）与 3 台主机（a-host-1, a-sub-host-2, root-del）
	if err := tt.Click(i18n.T("t_ssh_tree_batch_delete")); err != nil {
		t.Fatalf("Click batch delete failed: %v", err)
	}
	tt.Frame()
	if len(h.confirms) != 1 || !h.confirms[0].Danger || h.confirms[0].OnConfirm == nil {
		t.Fatalf("expected batch delete confirmation dialog, got %+v", h.confirms)
	}
	wantMsg := i18n.Tf("t_ssh_tree_batch_delete_mixed_msg", i18n.Args{"folders": 2, "hosts": 3})
	if h.confirms[0].Message != wantMsg {
		t.Fatalf("batch delete confirm message mismatch:\ngot:  %q\nwant: %q", h.confirms[0].Message, wantMsg)
	}

	// 执行确认删除并校验 SQLite 与内存状态同步
	h.confirms[0].OnConfirm()
	tt.Frame()
	if m.sshWS.multiSelectMode || len(m.sshWS.selectedFolderIDs) != 0 || len(m.sshWS.selectedHostIDs) != 0 {
		t.Fatalf("expected multi-select cleared after batch delete: mode=%v folders=%d hosts=%d", m.sshWS.multiSelectMode, len(m.sshWS.selectedFolderIDs), len(m.sshWS.selectedHostIDs))
	}
	if len(m.sshWS.folders) != 2 || len(m.sshWS.hosts) != 3 {
		t.Fatalf("expected 2 folders and 3 hosts remaining after batch delete, got folders=%d hosts=%d", len(m.sshWS.folders), len(m.sshWS.hosts))
	}

	// 4. 再次进入多选模式验证「全选可见」「清空」「完成」
	if err := tt.Click(i18n.T("t_ssh_tree_multi_select")); err != nil {
		t.Fatalf("Re-enter multi-select failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("t_ssh_tree_batch_select_all")); err != nil {
		t.Fatalf("Click select-all visible failed: %v", err)
	}
	tt.Frame()
	if len(m.sshWS.selectedFolderIDs) != 2 || len(m.sshWS.selectedHostIDs) != 2 {
		t.Fatalf("expected select-all visible to select 2 visible folders and 2 visible hosts (keep-in-folder + root-keep), got folders=%d hosts=%d", len(m.sshWS.selectedFolderIDs), len(m.sshWS.selectedHostIDs))
	}
	if err := tt.Click(i18n.T("t_ssh_tree_batch_clear")); err != nil {
		t.Fatalf("Click clear selection failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.multiSelectMode || len(m.sshWS.selectedFolderIDs) != 0 || len(m.sshWS.selectedHostIDs) != 0 {
		t.Fatalf("expected clear to empty selection while keeping multi-select mode active")
	}
	if err := tt.Click(i18n.T("t_ssh_tree_multi_select_done")); err != nil {
		t.Fatalf("Click multi-select done failed: %v", err)
	}
	tt.Frame()
	if m.sshWS.multiSelectMode {
		t.Fatalf("expected multi-select mode exited after clicking done")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads during multi-select test, got %v", u)
	}
}

func TestSSHCredPromptModalInteractionAndCredentialSave(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})
	m.RegisterOverlays(h.Overlays())

	dbPath := filepath.Join(t.TempDir(), "ssh_cred_prompt.db")
	st, err := sshcore.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m.sshWS.store = st

	// 模拟从 MobaXterm 导入的无密码主机
	savedHost, err := st.SaveHost(sshcore.HostProfile{
		Name:     "prod-db-01",
		Host:     "10.20.30.40",
		Port:     22,
		User:     "root",
		AuthType: sshcore.AuthPassword,
	})
	if err != nil {
		t.Fatalf("SaveHost failed: %v", err)
	}
	m.reloadSSHStoreLocked()

	type promptRes struct {
		resp sshcore.CredentialPromptResponse
		err  error
	}
	resCh := make(chan promptRes, 1)
	go func() {
		resp, perr := m.handlePoolCredentialPrompt(context.Background(), sshcore.CredentialPromptRequest{
			Kind:       sshcore.CredentialPromptPassword,
			HostID:     savedHost.ID,
			HostName:   savedHost.Name,
			Endpoint:   savedHost.EndpointLabel(),
			User:       savedHost.User,
			Attempt:    2,
			Reason:     i18n.T("t_ssh_cred_err_auth_retry"),
			CanSave:    true,
			IsJumpHost: true,
		})
		resCh <- promptRes{resp: resp, err: perr}
	}()

	// 等待异步弹窗打开
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m.sshWS.authModalMu.Lock()
		open := m.sshWS.credPromptModal.Open
		m.sshWS.authModalMu.Unlock()
		if open {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !m.sshWS.credPromptModal.Open {
		t.Fatalf("expected ssh_cred_prompt_modal to open")
	}

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pDark)
			m.renderSSHCredPromptModal(pDark)
		})
	}, 1280, 780)
	tt.Frame()

	// 1. 空密码点击连接：弹窗应保持打开并展示行内错误提示
	if err := tt.Click(i18n.T("t_ssh_cred_submit_btn")); err != nil {
		t.Fatalf("Click connect with empty password failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.credPromptModal.Open || m.sshWS.credPromptModal.ErrMsg != i18n.T("t_ssh_cred_err_empty_password") {
		t.Fatalf("expected modal stay open with empty password error, open=%v err=%q", m.sshWS.credPromptModal.Open, m.sshWS.credPromptModal.ErrMsg)
	}

	// 2. 切换明文显示、勾选「记住密码」、使用真实键盘输入密码并修正用户名
	if err := tt.Click(i18n.T("t_ssh_cred_show_secret")); err != nil {
		t.Fatalf("Click show secret toggle failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.credPromptModal.ShowSecret {
		t.Fatalf("expected ShowSecret toggled true")
	}
	tt.Type("demo-pass-123")
	tt.Frame()
	if m.sshWS.credPromptModal.Secret != "demo-pass-123" {
		t.Fatalf("expected typed password captured via AutoFocus, got %q", m.sshWS.credPromptModal.Secret)
	}
	if err := tt.Click(i18n.T("t_ssh_cred_save_password")); err != nil {
		t.Fatalf("Click save password row failed: %v", err)
	}
	tt.Frame()
	if !m.sshWS.credPromptModal.Save {
		t.Fatalf("expected Save toggled true")
	}
	m.sshWS.credPromptModal.Username = "ops"
	m.sshWS.credPromptModal.ErrMsg = i18n.T("t_ssh_cred_err_auth_retry")
	m.bumpModal()
	tt.Frame()

	if capDir := os.Getenv("CAPTURE_SSH_CRED_DIR"); capDir != "" {
		_ = os.MkdirAll(capDir, 0o755)
		if f, err := os.Create(filepath.Join(capDir, "ssh_cred_prompt_dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		pLight := uikit.PaletteFor(false)
		ttLight := ui.NewTester(func() {
			ui.Current().SetMenuPresentation(ui.PopoverMenus)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				m.Render(pLight)
				m.renderSSHCredPromptModal(pLight)
			})
		}, 1280, 780)
		ttLight.Frame()
		if f, err := os.Create(filepath.Join(capDir, "ssh_cred_prompt_light.png")); err == nil {
			_ = png.Encode(f, ttLight.Image())
			_ = f.Close()
		}
	}

	// 3. 点击「连接」提交并校验后台协程收到完整凭据
	if err := tt.Click(i18n.T("t_ssh_cred_submit_btn")); err != nil {
		t.Fatalf("Click connect button failed: %v", err)
	}
	tt.Frame()

	select {
	case got := <-resCh:
		if got.err != nil {
			t.Fatalf("unexpected error from prompt: %v", got.err)
		}
		if got.resp.Secret != "demo-pass-123" || got.resp.Username != "ops" || !got.resp.Save {
			t.Fatalf("unexpected prompt response: %+v", got.resp)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for credential prompt response")
	}

	// 4. 验证登录成功后的持久化回调将密码加密落盘并同步主机树元数据
	m.handlePoolCredentialSaved(savedHost, sshcore.CredentialPromptPassword, "demo-pass-123", "ops")
	reloaded, ok, err := st.GetHostWithSecrets(savedHost.ID)
	if err != nil || !ok {
		t.Fatalf("GetHostWithSecrets failed: ok=%v err=%v", ok, err)
	}
	if reloaded.Password != "demo-pass-123" || reloaded.User != "ops" {
		t.Fatalf("expected persisted password & user, got user=%q pw=%q", reloaded.User, reloaded.Password)
	}
	foundUpdated := false
	for _, host := range m.sshWS.hosts {
		if host.ID == savedHost.ID {
			foundUpdated = host.HasPassword && host.User == "ops"
			break
		}
	}
	if !foundUpdated {
		t.Fatalf("expected in-memory ws.hosts updated with HasPassword=true and User=ops")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads during cred prompt modal test, got %v", u)
	}
}

func TestSSHDisconnectedTabPressRAndEnterReconnects(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	h := newStubSSHHost(true)
	h.queueUI = true
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.RegisterOverlays(h.Overlays())

	// 模拟连接失败 / 未输入密码取消后的未连接页签（tab.session == nil, Connected == false, Connecting == false）
	tab := m.focusedTerminalTab()
	if tab == nil {
		t.Fatalf("expected focused demo SSH tab")
	}
	tab.session = nil
	tab.Connected = false
	tab.Connecting = false
	tab.StatusText = i18n.T("t_ssh_status_auth_canceled")
	tab.widget.pendingFocus = true

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pDark)
		})
		h.Overlays().RenderAll(pDark)
	}, 1280, 780)
	tt.Frame()

	// 1. 直接按 r 键（无需再次点击终端画布）即可触发一键重连
	prevSeq := tab.ConnectSeq
	tt.Key(0, ui.KeyR)
	tt.Frame()
	if tab.ConnectSeq <= prevSeq || !tab.Connected {
		t.Fatalf("expected pressing R on disconnected tab to reconnect: seq %d->%d connected=%v", prevSeq, tab.ConnectSeq, tab.Connected)
	}

	// 2. 已建立过会话后意外断线（session != nil, Connected == false）按大写 R（Shift+R）同样可重连
	tab.Connected = false
	tab.Connecting = false
	prevSeq = tab.ConnectSeq
	tt.Key(ui.Shift, ui.KeyR)
	tt.Frame()
	if tab.ConnectSeq <= prevSeq || !tab.Connected {
		t.Fatalf("expected pressing Shift+R on exited tab to reconnect: seq %d->%d connected=%v", prevSeq, tab.ConnectSeq, tab.Connected)
	}

	// 3. 模拟密码弹窗取消后焦点自动回到终端画布，直接按 r 立即重连
	tab.session = nil
	tab.Connected = false
	tab.Connecting = false
	m.sshWS.credPromptModal.Open = true
	m.sshWS.credPromptModal.Seq++
	m.bumpModal()
	tt.Frame()
	m.submitCredentialPromptModal(true)
	tt.Frame()
	// 退场动画走完后再按 r，确认焦点恢复且不被遮罩吞掉
	for i := 0; i < 20 && tt.Animating(); i++ {
		tt.Advance(50 * time.Millisecond)
	}
	prevSeq = tab.ConnectSeq
	tt.Key(0, ui.KeyR)
	tt.Frame()
	if tab.ConnectSeq <= prevSeq || !tab.Connected {
		t.Fatalf("expected pressing R right after canceling password modal to reconnect: seq %d->%d connected=%v", prevSeq, tab.ConnectSeq, tab.Connected)
	}

	// 4. 在线正常态按 r 绝不能误触发重连
	prevSeq = tab.ConnectSeq
	tt.Key(0, ui.KeyR)
	tt.Frame()
	if tab.ConnectSeq != prevSeq {
		t.Fatalf("pressing R while connected must not reconnect: seq %d->%d", prevSeq, tab.ConnectSeq)
	}
}

func TestSSHFavoriteAndRecentConnectUsesEditedHostProfile(t *testing.T) {
	prev := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prev) })

	h := newStubSSHHost(true)
	h.queueUI = true
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	editedID := "fav-edit-host"
	m.sshWS.hosts = []sshcore.HostProfile{
		{
			ID:         editedID,
			Name:       "fav-box",
			Host:       "10.0.0.10",
			Port:       22,
			User:       "old-user",
			AuthType:   sshcore.AuthPassword,
			Pinned:     true,
			LastUsedAt: time.Now().Unix(),
		},
	}
	m.sshWS.favoritesExpanded = true
	m.sshWS.recentExpanded = false
	m.sshWS.treeRev++
	m.bumpTree()

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pDark)
		})
	}, 1280, 780)
	tt.Frame()

	// 编辑主机为新用户名与端口 2222（名称/IP 均保持不变，确保收藏行与最近行不会因签名遗漏保留旧对象）
	m.sshWS.hosts[0].User = "new-user"
	m.sshWS.hosts[0].Port = 2222
	m.sshWS.hosts[0].AuthType = sshcore.AuthKey
	m.sshWS.treeRev++
	m.bumpTree()
	tt.Frame()

	// 双击收藏行验证连接使用的是最新配置
	favBounds, ok := tt.Find("fav-box")
	if !ok {
		t.Fatalf("favorite host row fav-box not found")
	}
	favPt := favBounds.Center()
	tt.ClickCount(favPt, 1)
	tt.ClickCount(favPt, 2)
	tt.Frame()

	tab := m.focusedTerminalTab()
	if tab == nil || tab.Profile == nil {
		t.Fatalf("expected terminal tab opened from favorite host double-click")
	}
	if tab.Profile.User != "new-user" || tab.Profile.Port != 2222 || tab.Profile.AuthType != sshcore.AuthKey {
		t.Fatalf("favorite row connected with stale profile: user=%q port=%d auth=%q", tab.Profile.User, tab.Profile.Port, tab.Profile.AuthType)
	}

	// 收起收藏并展开最近连接，修改为新配置后双击最近行验证同样使用最新配置
	m.sshWS.favoritesExpanded = false
	m.sshWS.recentExpanded = true
	m.sshWS.hosts[0].User = "recent-user"
	m.sshWS.hosts[0].Port = 2223
	m.sshWS.treeRev++
	m.bumpTree()
	tt.Frame()

	recBounds, ok := tt.Find("fav-box")
	if !ok {
		t.Fatalf("recent host row fav-box not found")
	}
	recPt := recBounds.Center()
	tt.ClickCount(recPt, 1)
	tt.ClickCount(recPt, 2)
	tt.Frame()

	tab2 := m.focusedTerminalTab()
	if tab2 == nil || tab2.Profile == nil {
		t.Fatalf("expected terminal tab opened from recent host double-click")
	}
	if tab2.Profile.User != "recent-user" || tab2.Profile.Port != 2223 {
		t.Fatalf("recent row connected with stale profile: user=%q port=%d", tab2.Profile.User, tab2.Profile.Port)
	}
}
