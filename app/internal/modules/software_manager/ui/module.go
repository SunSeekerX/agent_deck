package ui

import (
	"context"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Module 是已安装软件管理与专业卸载器的垂直业务 UI 积木。
type Module struct {
	host      host.HostContext
	ws        softwareWorkspaceState
	headerRev uikit.Rev
	listRev   uikit.Rev
	detailRev uikit.Rev
	modalRev  uikit.Rev
	iconRev   uikit.Rev
}

var (
	_ host.Feature               = (*Module)(nil)
	_ host.OverlayProvider       = (*Module)(nil)
	_ host.LifecycleHook         = (*Module)(nil)
	_ host.CommandProvider       = (*Module)(nil)
	_ host.RouteReceiver         = (*Module)(nil)
	_ host.ShortcutProvider      = (*Module)(nil)
	_ host.DemoLoader            = (*Module)(nil)
	_ host.AwakeActivityProvider = (*Module)(nil)
)

// New 创建软件管理垂直业务积木实例。
func New() *Module {
	m := &Module{}
	m.initState(nil, "")
	return m
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleSoftware
}

// Meta 返回导航轨元数据、快捷键与动态加载/数量徽标。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleSoftware,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_software",
		DescKey:      "t_nav_module_software_desc",
		Icon:         uikit.IconPackage,
		ShortcutHint: "Ctrl+Shift+A",
		Loading: func() bool {
			return m.isBusyLoading()
		},
		AccentDot: func() bool {
			return m.ws.Report.Summary.OrphanCount > 0 || m.ws.BatchModal.Running
		},
		Badge: func() string {
			return m.moduleBadge()
		},
	}
}

// Init 绑定宿主上下文并按运行模式初始化软件管理服务。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	snapDir := ""
	if h != nil && !h.IsDemo() {
		snapDir = h.SnapDir()
	}
	m.initState(nil, snapDir)
	if h != nil && h.IsDemo() {
		m.LoadDemoData()
	}
	return nil
}

// Render 渲染软件管理主工作台。
func (m *Module) Render(p uikit.Palette) {
	m.renderSoftwareModule(p)
}

// RegisterOverlays 向宿主统一浮层栈注册卸载、残留清理、批量队列与导出模态窗。
func (m *Module) RegisterOverlays(stack *uistore.OverlayStack[uikit.Palette]) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "software.uninstall",
		Kind:  uistore.OverlayModal,
		Order: 38,
		IsOpen: func() bool { return m.ws.UninstallModal.Open },
		OnEscape: func() bool {
			if !m.ws.UninstallModal.Open {
				return false
			}
			if m.ws.UninstallModal.Running {
				uikit.TriggerDialogMaskShake("software.uninstall")
				return true
			}
			m.ws.UninstallModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderUninstallModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "software.leftover",
		Kind:  uistore.OverlayModal,
		Order: 39,
		IsOpen: func() bool { return m.ws.LeftoverModal.Open },
		OnEscape: func() bool {
			if !m.ws.LeftoverModal.Open {
				return false
			}
			if m.ws.LeftoverModal.Scanning || m.ws.LeftoverModal.Cleaning {
				uikit.TriggerDialogMaskShake("software.leftover")
				return true
			}
			m.ws.LeftoverModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderLeftoverModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "software.batch",
		Kind:  uistore.OverlayModal,
		Order: 38,
		IsOpen: func() bool { return m.ws.BatchModal.Open },
		OnEscape: func() bool {
			if !m.ws.BatchModal.Open {
				return false
			}
			if m.ws.BatchModal.Running {
				uikit.TriggerDialogMaskShake("software.batch")
				return true
			}
			m.ws.BatchModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderBatchModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "software.export",
		Kind:  uistore.OverlayModal,
		Order: 37,
		IsOpen: func() bool { return m.ws.ExportModal.Open },
		OnEscape: func() bool {
			if !m.ws.ExportModal.Open {
				return false
			}
			if m.ws.ExportModal.Busy {
				uikit.TriggerDialogMaskShake("software.export")
				return true
			}
			m.ws.ExportModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderExportModal,
	})
}

// OnEnter 首次切入模块时按需触发极速注册表扫描。
func (m *Module) OnEnter() {
	m.ensureScanned()
}

// OnLeave 切出模块时保留内存清单缓存，再次切回秒开。
func (m *Module) OnLeave() {}

// BeforeQuit 当卸载任务仍在执行时温柔提示避免半途破坏卸载状态。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	if m.ws.UninstallModal.Running || m.ws.BatchModal.Running || m.ws.LeftoverModal.Cleaning {
		return &host.QuitBlocker{
			ModuleID:   host.ModuleSoftware,
			Reason:     i18n.T("t_software_quit_blocker_reason"),
			HasUnsaved: true,
			Discard: func() {
				m.cancelRunningOps()
			},
		}
	}
	return nil
}

// Shutdown 取消全部在途扫描与后台异步任务。
func (m *Module) Shutdown(_ context.Context) error {
	m.cancelRunningOps()
	return nil
}

// AwakeActivityReason 在批量卸载或残留深度清理运行期间请求智能防休眠。
func (m *Module) AwakeActivityReason() (bool, string) {
	if m.ws.BatchModal.Running || m.ws.UninstallModal.Running || m.ws.LeftoverModal.Cleaning {
		return true, "t_software_awake_reason"
	}
	return false, ""
}

// OnNavigate 接收来自空间分析等模块的软件定位跳转请求（支持传入软件名称字符串）。
func (m *Module) OnNavigate(payload any) {
	m.ensureScanned()
	switch v := payload.(type) {
	case string:
		q := strings.TrimSpace(v)
		if q != "" {
			if m.host != nil {
				m.host.SetQuery(q)
			}
			m.ws.SourceFilter = "all"
			m.ws.rev.Bump()
			m.selectFirstMatchingEntry(q)
			m.headerRev.Bump()
			m.listRev.Bump()
			m.detailRev.Bump()
		}
	}
}

// Commands 向全局命令面板贡献软件管理快捷操作。
func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "software.open",
			Category: "module",
			Title:    i18n.T("t_nav_module_software"),
			Subtitle: i18n.T("t_nav_module_software_desc"),
			Badge:    i18n.T("t_palette_cat_module"),
			Keywords: "software apps uninstall manager programs appx winget leftover junk",
			Icon:     uikit.IconPackage,
			Priority: 82,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSoftware, nil)
				}
			},
		},
		{
			ID:       "software.refresh",
			Category: "action",
			Title:    i18n.T("t_software_cmd_refresh"),
			Subtitle: i18n.T("t_nav_module_software"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "software refresh rescan registry appx",
			Icon:     uikit.IconRefresh,
			Priority: 68,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSoftware, nil)
				}
				m.ScanAllAsync(true)
			},
		},
		{
			ID:       "software.winget_sync",
			Category: "action",
			Title:    i18n.T("t_software_btn_sync_winget"),
			Subtitle: i18n.T("t_nav_module_software"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "software winget match upgrade sync",
			Icon:     uikit.IconLink,
			Priority: 64,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSoftware, nil)
				}
				m.SyncWinGetAsync()
			},
		},
		{
			ID:       "software.filter_orphans",
			Category: "action",
			Title:    i18n.T("t_software_cmd_orphans"),
			Subtitle: i18n.T("t_nav_module_software"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "software orphan broken ghost uninstall registry",
			Icon:     uikit.IconAlert,
			Priority: 62,
			Execute: func() {
				m.ws.SourceFilter = "orphan"
				m.ws.rev.Bump()
				m.headerRev.Bump()
				m.listRev.Bump()
				if m.host != nil {
					m.host.Navigate(host.ModuleSoftware, nil)
				}
			},
		},
		{
			ID:       "software.export",
			Category: "action",
			Title:    i18n.T("t_software_btn_export"),
			Subtitle: i18n.T("t_nav_module_software"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "software export list csv json markdown backup",
			Icon:     uikit.IconDownload,
			Priority: 60,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSoftware, nil)
				}
				m.OpenExportModal()
			},
		},
	}
}

// HandleShortcut 处理全局 Ctrl+Shift+A 切入软件管理（模块内 Ctrl+A 与 Esc 随视图挂载注册）。
func (m *Module) HandleShortcut() bool {
	c := ui.Current()
	if c == nil || m.host == nil {
		return false
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyA, uikit.Action(func() {
		if cur := ui.Current(); cur != nil && cur.FocusTakesText() {
			return
		}
		m.host.Navigate(host.ModuleSoftware, nil)
	}))
	return false
}

// LoadDemoData 加载隔离演示软件清单。
func (m *Module) LoadDemoData() {
	m.loadDemoSoftware()
}

// RefreshDemoLocalizedData 在语言切换后刷新演示条目动态派生状态。
func (m *Module) RefreshDemoLocalizedData() {
	m.ws.rev.Bump()
	m.headerRev.Bump()
	m.listRev.Bump()
	m.detailRev.Bump()
	m.modalRev.Bump()
}

// AttachTestBackend 仅用于隔离单元测试注入内存替身后端。
func (m *Module) AttachTestBackend(b softwaremgr.Backend, snapDir string) {
	m.ws.Service = softwaremgr.NewService(b, snapDir)
}

// --- 宿主桥接辅助 ---

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (m *Module) activeQuery() string {
	if m.host == nil || m.host.ActiveModule() != host.ModuleSoftware {
		return ""
	}
	return m.host.Query()
}

func (m *Module) window() *mygo.Window {
	if m.host != nil {
		return m.host.Window()
	}
	return nil
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	wrapped := func() {
		fn()
		m.headerRev.Bump()
		m.listRev.Bump()
		m.detailRev.Bump()
		m.modalRev.Bump()
		uikit.BumpChrome()
	}
	if m.host != nil {
		m.host.UpdateUI(wrapped)
		return
	}
	wrapped()
}

func (m *Module) bumpIconsUI() {
	if m.host != nil {
		m.host.UpdateUI(func() {
			m.iconRev.Bump()
		})
		return
	}
	m.iconRev.Bump()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{
			Title:       title,
			Description: desc,
			Kind:        kind,
		})
	}
}

func (m *Module) copyText(label, value string) {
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
	m.toast(title, uikit.TruncateText(val, 68), "success")
}

func (m *Module) recordChange(action, target, detail string, ok bool) {
	if m.host == nil || m.isDemo() {
		return
	}
	summary := detail
	if !ok {
		summary = "FAILED: " + detail
	}
	m.host.RecordChange(appcfg.ChangeRecord{
		Category:   "software",
		Action:     action,
		ActionCode: action,
		AgentID:    "software_manager",
		AgentName:  target,
		EnvID:      "windows",
		EnvLabel:   "Windows",
		TargetPath: target,
		Summary:    summary,
	})
}

func (m *Module) hasBlockingModal() bool {
	if m.ws.UninstallModal.Open || m.ws.LeftoverModal.Open || m.ws.BatchModal.Open || m.ws.ExportModal.Open {
		return true
	}
	if m.host != nil && m.host.Overlays() != nil && m.host.Overlays().HasBlockingModal() {
		return true
	}
	return false
}

func (m *Module) modalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	winW := c.Size().Get().Width
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}
