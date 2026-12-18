package ui

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	sftpfs "agent_deck/internal/modules/sftp"
	"github.com/egoist/mygo/ui"
)

const bookmarkSaveParticipantName = "sftp_dual_bookmarks"

// RoutePayload describes a structured navigation target for the standalone SFTP dual-pane module.
type RoutePayload struct {
	Side       string // "left" | "right" (default "right" for remote, "left" for local)
	SourceType string // "local" | "ssh" (auto-inferred when empty)
	HostID     string
	Path       string
	RemotePath string
}

// Module implements the standalone Dual-Pane SFTP File Manager vertical UI feature.
type Module struct {
	host host.HostContext

	sftpMgr    *sftpfs.Manager
	xferQueue  *sftpfs.TransferQueue
	extEditMgr *sftpfs.ExternalEditManager

	dual       *sftpDualUIState
	hostsCache []sshcore.HostProfile

	bmSavePart  *host.SerialSaveParticipant[[]sftpDualBookmark]
	unsubLocale func()
	unsubConfig func()

	ctxMu               sync.RWMutex
	baseCtx             context.Context
	baseCancel          context.CancelFunc
	lastChromeActiveCnt int
	hasChromeActiveCnt  bool
	xferSnapMu          sync.RWMutex
	xferOrder           []sftpfs.TransferItem // Immutable initial rows for the virtual list.
	xferSnapByID        map[string]sftpfs.TransferItem
	xferOrderRev        uikit.Rev
	xferActiveCnt       int
	xferFailedCnt       int
	viewRefs            atomic.Int32

	localRev    uikit.Rev // left dual pane (default local)
	remoteRev   uikit.Rev // right dual pane (default remote)
	transferRev uikit.Rev // transfer queue, options, external edit watchers
	modalRev    uikit.Rev // modals and bookmarks strip
}

func (m *Module) paneRev(pane *sftpDualPaneState) *uikit.Rev {
	if pane != nil && pane.Side == "right" {
		return &m.remoteRev
	}
	return &m.localRev
}

func (m *Module) bumpAllRevs() {
	m.localRev.Bump()
	m.remoteRev.Bump()
	m.transferRev.Bump()
	m.modalRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
}

func (m *Module) togglePrivacyMask() {
	host.TogglePrivacyMask(m.host)
}

func (m *Module) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

func (m *Module) maskSSHEndpoint(user, hostAddr string, port int) string {
	ep := hostAddr
	if user != "" {
		ep = user + "@" + hostAddr
	}
	if port > 0 && port != 22 {
		ep = fmt.Sprintf("%s:%d", ep, port)
	}
	if !m.privacyMask() {
		return ep
	}
	return privacy.MaskSSHEndpoint(ep)
}

func (m *Module) maskFreeText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskFreeText(privacy.MaskPath(raw))
}

func (m *Module) maskBreadcrumbLabel(bcPath, label string) string {
	if !m.privacyMask() {
		return label
	}
	masked := privacy.MaskPath(bcPath)
	if masked == bcPath {
		return label
	}
	trimmed := strings.TrimRight(masked, `/\`)
	if strings.HasSuffix(trimmed, "/***") || strings.HasSuffix(trimmed, `\***`) {
		return "***"
	}
	return label
}

var (
	_ host.Feature         = (*Module)(nil)
	_ host.OverlayProvider = (*Module)(nil)
	_ host.LifecycleHook   = (*Module)(nil)
	_ host.RouteReceiver   = (*Module)(nil)
	_ host.CommandProvider = (*Module)(nil)
	_ host.DemoLoader      = (*Module)(nil)
)

// New constructs a standalone Dual-Pane SFTP UI module instance.
func New() *Module {
	mgr := sftpfs.NewManager()
	q := sftpfs.NewTransferQueue(mgr, 3)
	ctx, cancel := context.WithCancel(context.Background())
	return &Module{
		sftpMgr:    mgr,
		xferQueue:  q,
		extEditMgr: sftpfs.NewExternalEditManager(),
		baseCtx:    ctx,
		baseCancel: cancel,
	}
}

// ID returns the canonical module identifier for SFTP Files.
func (m *Module) ID() host.ModuleID {
	return host.ModuleSFTP
}

// Meta returns navigation rail metadata, shortcut hint, and live transfer indicators.
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleSFTP,
		Group:        host.GroupConnect,
		LabelKey:     "t_nav_module_sftp",
		DescKey:      "t_nav_module_sftp_desc",
		Icon:         uikit.IconSFTP,
		ShortcutHint: "Ctrl+Shift+T",
		Loading: func() bool {
			if m.dual != nil && (m.dual.Left.Loading || m.dual.Left.Connecting || m.dual.Right.Loading || m.dual.Right.Connecting) {
				return true
			}
			return m.activeTransferCount() > 0
		},
		AccentDot: func() bool {
			return m.activeTransferCount() > 0
		},
		Badge: func() string {
			if n := m.activeTransferCount(); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			return ""
		},
	}
}

// Init binds HostContext, initializes SFTP runtime engines, hooks transfer updates, and loads bookmarks or demo data.
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	m.ensureRuntime()
	m.applyConfigTransferOptions()
	m.refreshHostsFromStore()
	m.ensureState()
	m.registerBookmarkSaveParticipant()

	if h != nil {
		if bus := h.Events(); bus != nil {
			m.unsubLocale = uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
				if m.isDemo() {
					m.RefreshDemoLocalizedData()
				}
			})
			m.unsubConfig = uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
				m.bumpAllRevs()
			})
		}
		if h.IsDemo() {
			m.LoadDemoData()
		} else {
			m.ensureDualBookmarksLoaded()
		}
	}
	return nil
}

// Render renders the dual-pane local/remote SFTP file manager workspace.
func (m *Module) Render(p uikit.Palette) {
	m.renderSFTPModule(p)
}

// RegisterOverlays registers SFTP modal dialogs into the host's unified overlay stack.
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "sftp.dual_action",
		Kind:  uistore.OverlayModal,
		Order: 44,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.dual != nil && m.dual.Modal.Open
		},
		OnEscape: func() bool {
			if m.dual == nil || !m.dual.Modal.Open {
				return false
			}
			if m.dual.Modal.Busy {
				uikit.TriggerDialogMaskShake("sftp.dual_action")
				return true
			}
			m.dual.Modal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderSFTPDualModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "sftp.remote_conflict",
		Kind:  uistore.OverlayModal,
		Order: 45,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.dual != nil && m.dual.RemoteConflictModal.Open
		},
		OnEscape: func() bool {
			if m.dual == nil || !m.dual.RemoteConflictModal.Open {
				return false
			}
			m.dual.RemoteConflictModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderRemoteSaveConflictModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "sftp.ext_edit_conflict",
		Kind:  uistore.OverlayModal,
		Order: 46,
		IsOpen: func() bool {
			_ = m.modalRev.Get()
			return m.dual != nil && m.dual.ExtEditConflictModal.Open
		},
		OnEscape: func() bool {
			if m.dual == nil || !m.dual.ExtEditConflictModal.Open {
				return false
			}
			if m.dual.ExtEditConflictModal.Busy {
				uikit.TriggerDialogMaskShake("sftp.ext_edit_conflict")
				return true
			}
			m.dual.ExtEditConflictModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderExtEditConflictModal,
	})
}

// OnEnter refreshes configured SSH hosts and lazily initializes panes and bookmarks when entering the module.
func (m *Module) OnEnter() {
	m.refreshHostsFromStore()
	d := m.ensureState()
	if !m.isDemo() {
		m.ensureDualBookmarksLoaded()
	}
	m.ensureDualPaneInitialized(&d.Left)
	m.ensureDualPaneInitialized(&d.Right)
}

// OnLeave preserves pane state and active transfers when navigating away.
func (m *Module) OnLeave() {}

// BeforeQuit flushes pending bookmark persistence and reports a QuitBlocker if writing fails.
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	if m.bmSavePart == nil {
		return nil
	}
	if err := m.bmSavePart.Flush(); err != nil {
		part := m.bmSavePart
		return &host.QuitBlocker{
			ModuleID:   host.ModuleSFTP,
			Reason:     i18n.FormatError(err),
			HasUnsaved: true,
			RetrySave:  part.RetryLatest,
			Discard:    part.Discard,
		}
	}
	return nil
}

// Shutdown cancels all in-flight operations, active transfers, and external edit watchers, then flushes bookmarks.
func (m *Module) Shutdown(_ context.Context) error {
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
	}
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}

	m.ctxMu.Lock()
	if m.baseCancel != nil {
		m.baseCancel()
	}
	m.baseCtx, m.baseCancel = context.WithCancel(context.Background())
	m.ctxMu.Unlock()

	m.cancelAllActiveTransfers()
	m.stopAllExternalEdits()

	if m.sftpMgr != nil {
		m.sftpMgr.CloseAll()
	}
	return m.FlushBookmarks()
}

// OnNavigate routes direct navigation requests to a local directory or SSH host/remote path.
func (m *Module) OnNavigate(payload any) {
	if payload == nil {
		return
	}
	m.refreshHostsFromStore()
	switch v := payload.(type) {
	case RoutePayload:
		m.applyRoutePayload(v)
	case *RoutePayload:
		if v != nil {
			m.applyRoutePayload(*v)
		}
	case string:
		raw := strings.TrimSpace(v)
		if raw == "" {
			return
		}
		if hostID, remotePath, ok := sftpfs.ParseRemoteURI(raw); ok {
			m.applyRoutePayload(RoutePayload{
				Side:       "right",
				SourceType: "ssh",
				HostID:     hostID,
				RemotePath: remotePath,
			})
			return
		}
		if _, ok := m.findSSHHost(raw); ok {
			m.applyRoutePayload(RoutePayload{
				Side:       "right",
				SourceType: "ssh",
				HostID:     raw,
			})
			return
		}
		m.applyRoutePayload(RoutePayload{
			Side:       "left",
			SourceType: "local",
			Path:       raw,
		})
	case map[string]any:
		rp := RoutePayload{
			Side:       mapString(v, "side"),
			SourceType: firstNonEmpty(mapString(v, "sourceType"), mapString(v, "source_type")),
			HostID:     firstNonEmpty(mapString(v, "hostId"), mapString(v, "hostID"), mapString(v, "host_id")),
			RemotePath: firstNonEmpty(mapString(v, "remotePath"), mapString(v, "remote_path")),
			Path:       mapString(v, "path"),
		}
		m.applyRoutePayload(rp)
	}
}

// Commands contributes SFTP file manager actions to the global command palette.
func (m *Module) Commands() []host.CommandAction {
	catMod := i18n.T("t_palette_cat_module")
	catAct := i18n.T("t_palette_cat_action")
	badge := i18n.T("t_nav_module_sftp")
	return []host.CommandAction{
		{
			ID:       "sftp.open",
			Category: catMod,
			Title:    i18n.T("t_nav_module_sftp"),
			Subtitle: i18n.T("t_nav_module_sftp_desc"),
			Badge:    catMod,
			Keywords: "sftp files dual pane upload download ssh remote transfer",
			Icon:     uikit.IconSFTP,
			Priority: 78,
			Execute: func() {
				m.navigateSelf()
			},
		},
		{
			ID:       "sftp.swap_panes",
			Category: catAct,
			Title:    i18n.T("t_sftp_btn_swap"),
			Subtitle: i18n.T("t_nav_module_sftp"),
			Badge:    badge,
			Keywords: "sftp swap left right panes dual",
			Icon:     uikit.IconSwitch,
			Priority: 64,
			Execute: func() {
				m.navigateSelf()
				m.swapDualPanes()
			},
		},
		{
			ID:       "sftp.toggle_queue",
			Category: catAct,
			Title:    i18n.T("t_sftp_btn_queue"),
			Subtitle: i18n.T("t_nav_module_sftp"),
			Badge:    badge,
			Keywords: "sftp transfer queue progress upload download",
			Icon:     uikit.IconBottomPanel,
			Priority: 62,
			Execute: func() {
				m.navigateSelf()
				d := m.ensureState()
				d.QueueOpen = !d.QueueOpen
				m.transferRev.Bump()
			},
		},
		{
			ID:       "sftp.refresh_panes",
			Category: catAct,
			Title:    i18n.T("t_sftp_btn_refresh"),
			Subtitle: i18n.T("t_nav_module_sftp"),
			Badge:    badge,
			Keywords: "sftp refresh reload local remote directory",
			Icon:     uikit.IconRefresh,
			Priority: 60,
			Execute: func() {
				m.navigateSelf()
				d := m.ensureState()
				m.loadDualSFTPPaneAsync(&d.Left, d.Left.Path)
				m.loadDualSFTPPaneAsync(&d.Right, d.Right.Path)
			},
		},
		{
			ID:       "sftp.open_host_terminal",
			Category: catAct,
			Title:    i18n.T("t_nav_module_terminal"),
			Subtitle: i18n.T("t_nav_module_sftp"),
			Badge:    badge,
			Keywords: "sftp ssh terminal open remote shell host",
			Icon:     uikit.IconTerminal,
			Priority: 58,
			Execute: func() {
				d := m.ensureState()
				hostID := ""
				if d.Right.SourceType == "ssh" && d.Right.HostID != "" {
					hostID = d.Right.HostID
				} else if d.Left.SourceType == "ssh" && d.Left.HostID != "" {
					hostID = d.Left.HostID
				}
				if hostID != "" {
					m.openHostTerminal(hostID)
				}
			},
		},
	}
}

// LoadDemoData seeds standalone demo SSH hosts, local/remote directory fixtures, bookmarks, and transfers.
func (m *Module) LoadDemoData() {
	m.seedDemoData()
	m.bumpAllRevs()
}

// RefreshDemoLocalizedData refreshes demo state on live locale switches.
func (m *Module) RefreshDemoLocalizedData() {
	if !m.isDemo() {
		return
	}
	if m.dual == nil {
		m.seedDemoData()
	}
	m.bumpAllRevs()
}

// RefreshHosts reloads configured SSH hosts from sshcore.WorkspacePort.Store().
func (m *Module) RefreshHosts() {
	m.refreshHostsFromStore()
}

// --- Runtime and host bridge helpers ---

func (m *Module) ensureRuntime() {
	if m.sftpMgr == nil {
		m.sftpMgr = sftpfs.NewManager()
	}
	if m.xferQueue == nil {
		m.xferQueue = sftpfs.NewTransferQueue(m.sftpMgr, 3)
	}
	if m.extEditMgr == nil {
		m.extEditMgr = sftpfs.NewExternalEditManager()
	}
	m.ctxMu.Lock()
	if m.baseCtx == nil {
		m.baseCtx, m.baseCancel = context.WithCancel(context.Background())
	}
	m.ctxMu.Unlock()
	m.xferQueue.SetChangeHook(m.onTransferQueueChanged)
}

func (m *Module) baseContext() context.Context {
	m.ctxMu.RLock()
	ctx := m.baseCtx
	m.ctxMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (m *Module) sshWorkspace() (sshcore.WorkspacePort, bool) {
	ws, ok := host.UseService[sshcore.WorkspacePort](m.host)
	if !ok || ws == nil {
		return nil, false
	}
	return ws, true
}

func (m *Module) sshPool() *sshcore.Pool {
	if ws, ok := m.sshWorkspace(); ok {
		return ws.Pool()
	}
	return nil
}

func (m *Module) sshStore() *sshcore.Store {
	if ws, ok := m.sshWorkspace(); ok {
		return ws.Store()
	}
	return nil
}

func (m *Module) refreshHostsFromStore() {
	st := m.sshStore()
	if st == nil {
		return
	}
	list, err := st.ListHosts()
	if err == nil {
		m.hostsCache = list
	}
}

func (m *Module) sshHosts() []sshcore.HostProfile {
	if len(m.hostsCache) > 0 {
		return m.hostsCache
	}
	if m.isDemo() && m.dual != nil && len(m.dual.demoHosts) > 0 {
		return m.dual.demoHosts
	}
	return nil
}

func (m *Module) findSSHHost(hostID string) (sshcore.HostProfile, bool) {
	id := strings.TrimSpace(hostID)
	if id == "" {
		return sshcore.HostProfile{}, false
	}
	for _, h := range m.sshHosts() {
		if h.ID == id {
			return h, true
		}
	}
	if !m.isDemo() {
		if st := m.sshStore(); st != nil {
			if h, ok, err := st.GetHost(id); err == nil && ok {
				m.hostsCache = append(m.hostsCache, h)
				return h, true
			}
		}
	}
	return sshcore.HostProfile{}, false
}

func (m *Module) openHostTerminal(hostID string) {
	id := strings.TrimSpace(hostID)
	if id == "" {
		return
	}
	if ws, ok := m.sshWorkspace(); ok {
		if err := ws.OpenHostTerminal(id); err != nil {
			m.toast(i18n.T("t_sftp_toast_connect_failed"), i18n.FormatError(err), "error")
		}
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_ssh_toast_demo_mode"), id, "info")
		return
	}
	m.toast(i18n.T("t_sftp_toast_connect_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
}

func (m *Module) openRemoteFileInEditor(hostID, remotePath string) {
	if strings.TrimSpace(hostID) == "" || strings.TrimSpace(remotePath) == "" {
		return
	}
	if m.host != nil && m.host.Editor() != nil {
		if err := m.host.Editor().OpenFile(host.EditorOpenRequest{
			RemoteHost: hostID,
			RemotePath: remotePath,
			Title:      path.Base(remotePath),
		}); err != nil {
			m.toast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.FormatError(err), "error")
		}
	}
}

func (m *Module) openLocalFileInEditor(localPath string) {
	p := strings.TrimSpace(localPath)
	if p == "" || m.host == nil {
		return
	}
	if ed := m.host.Editor(); ed != nil {
		if err := ed.OpenFile(host.EditorOpenRequest{
			Path:  p,
			Title: path.Base(strings.ReplaceAll(p, `\`, "/")),
		}); err != nil {
			m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.FormatError(err), "error")
			return
		}
	}
	m.host.SetSidebarMode("workspace")
}

func (m *Module) config() appcfg.Config {
	if m.host != nil {
		return m.host.Config()
	}
	return appcfg.DefaultConfig()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (m *Module) dataDir() string {
	if m.host != nil {
		return m.host.DataDir()
	}
	return ""
}

func (m *Module) fileIconPack() uikit.FileIconPackID {
	return uikit.ParseFileIconPack(m.config().FileIconTheme)
}

func (m *Module) trackMountedView() {
	m.viewRefs.Add(1)
	ui.OnCleanup(func() {
		m.viewRefs.Add(-1)
	})
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(fn)
		return
	}
	uikit.BatchUI(fn)
}

func (m *Module) toast(title, desc, kind string) {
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

func (m *Module) navigateSelf() {
	if m.host == nil {
		return
	}
	if m.host.ActiveModule() != host.ModuleSFTP {
		m.host.Navigate(host.ModuleSFTP, nil)
	}
}

func (m *Module) copyTextToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil && !m.host.DisableDesktop() {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.config().PrivacyMask {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
}

func (m *Module) modalWidthFor(winW, cjkW, nonCJKDelta float32) float32 {
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

func (m *Module) applyConfigTransferOptions() {
	if m.xferQueue == nil {
		return
	}
	sshCfg := m.config().SSH
	m.xferQueue.SetDefaultOptions(sftpfs.TransferOptions{
		Conflict:       sftpfs.ConflictPolicy(firstNonEmpty(sshCfg.SFTPConflictPolicy, string(sftpfs.ConflictOverwrite))),
		Resume:         sshCfg.SFTPResumeEnabled,
		PackSmallFiles: sshCfg.SFTPPackSmallFiles,
		PackThreshold:  sftpfs.DefaultPackThreshold,
	})
}

func mapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return ""
	}
	if s, ok := raw.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
