package ui

import (
	"context"
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

// Module 是「驱动管理」垂直业务积木的 MyGo GPU UI 入口。
type Module struct {
	host       host.HostContext
	ws         driverWorkspaceState
	unsubEvent func()
	headerRev  uikit.Rev
	tabRev     uikit.Rev
	listRev    uikit.Rev
	detailRev  uikit.Rev
	modalRev   uikit.Rev
}

func (m *Module) bumpAll() {
	m.headerRev.Bump()
	m.tabRev.Bump()
	m.listRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpBusy() {
	m.headerRev.Bump()
	m.listRev.Bump()
	uikit.BumpChrome()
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

// New 创建驱动管理垂直业务积木实例。
func New() *Module {
	m := &Module{}
	m.initState("")
	return m
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleDrivers
}

// Meta 返回导航轨元数据、快捷键提示与动态加载/徽标。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleDrivers,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_drivers",
		DescKey:      "t_nav_module_drivers_desc",
		Icon:         uikit.IconDriver,
		ShortcutHint: "Ctrl+Shift+M",
		Loading:      m.isBusy,
		AccentDot: func() bool {
			return m.ws.Snapshot.ProblemDeviceCount > 0 || len(m.ws.Updates.WUACandidates) > 0
		},
		Badge: m.moduleBadge,
	}
}

// Init 绑定宿主上下文、加载模块配置节并订阅跨模块 DriverStore 变更事件。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	logsDir := ""
	if h != nil && !h.IsDemo() {
		logsDir = h.Layout().LogsDir
	}
	m.initState(logsDir)
	m.loadModuleConfig()
	if h != nil && h.IsDemo() {
		m.LoadDemoData()
		return nil
	}
	if h != nil && h.Events() != nil {
		m.unsubEvent = uistore.Subscribe(h.Events(), func(ev host.DriverStoreChangedEvent) {
			if ev.Source != "driver_manager" && m.ws.Loaded {
				m.ScanAsync(true)
			}
		})
	}
	return nil
}

// Render 渲染驱动管理主工作台视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderDriverModule(p)
}

// RegisterOverlays 向宿主统一浮层栈注册右侧详情抽屉、删前备份确认窗与备份恢复窗。
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:     "driver.detail",
		Kind:   uistore.OverlayDrawer,
		Order:  34,
		IsOpen: func() bool { return m.ws.DetailOpen },
		OnEscape: func() bool {
			if !m.ws.DetailOpen {
				return false
			}
			m.ws.DetailOpen = false
			m.detailRev.Bump()
			return true
		},
		Render: m.renderDetailDrawer,
	})
	stack.Register(host.OverlaySpec{
		ID:     "driver.delete_modal",
		Kind:   uistore.OverlayModal,
		Order:  42,
		IsOpen: func() bool { return m.ws.DeleteModal.Open },
		OnEscape: func() bool {
			if !m.ws.DeleteModal.Open {
				return false
			}
			if m.ws.DeleteModal.Running {
				uikit.TriggerDialogMaskShake("driver.delete_modal")
				return true
			}
			m.ws.DeleteModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderDeleteModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "driver.restore_modal",
		Kind:   uistore.OverlayModal,
		Order:  43,
		IsOpen: func() bool { return m.ws.RestoreModal.Open },
		OnEscape: func() bool {
			if !m.ws.RestoreModal.Open {
				return false
			}
			if m.ws.RestoreModal.Running {
				uikit.TriggerDialogMaskShake("driver.restore_modal")
				return true
			}
			m.ws.RestoreModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderRestoreModal,
	})
}

// OnEnter 切入驱动管理模块时惰性触发首次只读扫描与备份列表加载（冷启动 0 扫盘）。
func (m *Module) OnEnter() {
	m.ensureScanned()
}

// OnLeave 切出模块时保留状态以便快速返回。
func (m *Module) OnLeave() {}

// BeforeQuit 在驱动安装、删除、还原或备份进行期间阻止意外关闭，避免半途中断系统变更。
func (m *Module) BeforeQuit(sessionEnding bool) *host.QuitBlocker {
	if sessionEnding {
		return nil
	}
	if m.ws.ActionBusy || m.ws.DeleteModal.Running || m.ws.RestoreModal.Running {
		return &host.QuitBlocker{
			ModuleID: host.ModuleDrivers,
			Reason:   i18n.T("t_driver_quit_busy"),
			WaitOnly: true,
			RetrySave: func() error {
				if m.BeforeQuit(false) != nil {
					return fmt.Errorf("%s", i18n.T("t_driver_quit_busy"))
				}
				return nil
			},
		}
	}
	return nil
}

// Shutdown 有序取消全部后台扫描、更新检查与驱动任务并注销事件订阅。
func (m *Module) Shutdown(_ context.Context) error {
	m.cancelAllOps()
	if m.unsubEvent != nil {
		m.unsubEvent()
		m.unsubEvent = nil
	}
	return nil
}

// OnNavigate 支持跨模块带参路由跳转（如垃圾清理直达 "store:old" 或命令面板直达任意子页签）。
func (m *Module) OnNavigate(payload any) {
	if s, ok := payload.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "devices":
			m.ws.Tab = driverTabDevices
		case "store":
			m.ws.Tab = driverTabStore
		case "store:old", "old":
			m.ws.Tab = driverTabStore
			m.ws.StoreFilter = "old"
			m.ws.rev.Bump()
		case "updates":
			m.ws.Tab = driverTabUpdates
		case "backup", "backups":
			m.ws.Tab = driverTabBackups
			m.refreshBackupsAsync()
		case "diagnosis", "problems":
			m.ws.Tab = driverTabDiagnosis
		}
		m.tabRev.Bump()
		m.listRev.Bump()
	}
	m.ensureScanned()
}

// Commands 向全局命令面板贡献驱动管理快捷入口与高频动作。
func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:                  "driver.open",
			Category:            "module",
			Title:               i18n.T("t_nav_module_drivers"),
			Subtitle:            i18n.T("t_nav_module_drivers_desc"),
			Badge:               "Ctrl+Shift+M",
			Keywords:            "driver manager hardware device store inf backup rollback wua pnputil",
			LanguageNeutralName: "Driver Manager",
			Icon:                uikit.IconDriver,
			Priority:            78,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDrivers, nil)
				}
			},
		},
		{
			ID:                  "driver.store_old",
			Category:            "action",
			Title:               i18n.T("t_driver_cmd_clean_old"),
			Subtitle:            i18n.T("t_nav_module_drivers"),
			Badge:               i18n.T("t_palette_cat_action"),
			Keywords:            "driverstore old superseded oem inf cleanup free space",
			LanguageNeutralName: "Clean Old Driver Packages",
			Icon:                uikit.IconTrash,
			Priority:            70,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDrivers, "store:old")
				}
			},
		},
		{
			ID:                  "driver.check_updates",
			Category:            "action",
			Title:               i18n.T("t_driver_btn_check_updates"),
			Subtitle:            i18n.T("t_nav_module_drivers"),
			Badge:               i18n.T("t_palette_cat_action"),
			Keywords:            "driver update windows update wua catalog official",
			LanguageNeutralName: "Check Official Driver Updates",
			Icon:                uikit.IconRefresh,
			Priority:            68,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleDrivers, "updates")
				}
				m.CheckUpdatesAsync(m.ws.Cfg.EnableCatalogCheck)
			},
		},
	}
}

// HandleShortcut 处理全局快捷键 Ctrl+Shift+M 切入驱动管理模块。
func (m *Module) HandleShortcut() bool {
	c := ui.Current()
	if c == nil || m.host == nil {
		return false
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyM, uikit.Action(func() {
		if cur := ui.Current(); cur != nil && cur.FocusTakesText() {
			return
		}
		m.host.Navigate(host.ModuleDrivers, nil)
	}))
	return false
}

// AwakeActivityReason 在执行驱动备份/恢复/删除/更新安装期间上报活跃状态防止系统自动休眠。
func (m *Module) AwakeActivityReason() (bool, string) {
	if m.ws.ActionBusy || m.ws.DeleteModal.Running || m.ws.RestoreModal.Running {
		return true, "t_driver_awake_reason"
	}
	return false, ""
}

func (m *Module) isBusy() bool {
	return m.ws.Scanning || m.ws.CheckingUpdates || m.ws.ActionBusy || m.ws.DeleteModal.Running || m.ws.RestoreModal.Running
}

func (m *Module) moduleBadge() string {
	if !m.ws.Loaded {
		return ""
	}
	if m.ws.Snapshot.ProblemDeviceCount > 0 {
		return fmt.Sprintf("!%d", m.ws.Snapshot.ProblemDeviceCount)
	}
	if m.ws.Snapshot.OldPackagesCount > 0 {
		return fmt.Sprintf("%d", m.ws.Snapshot.OldPackagesCount)
	}
	return ""
}
