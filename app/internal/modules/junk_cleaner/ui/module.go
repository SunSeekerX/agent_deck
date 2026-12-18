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

// Module 是「垃圾清理」垂直业务积木的 MyGo GPU UI 入口。
type Module struct {
	host       host.HostContext
	ws         cleanerWorkspaceState
	unsubEvent func()
	headerRev  uikit.Rev
	tabRev     uikit.Rev
	listRev    uikit.Rev
	modalRev   uikit.Rev
}

func (m *Module) bumpAll() {
	m.headerRev.Bump()
	m.tabRev.Bump()
	m.listRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpProgress() {
	m.headerRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpList() {
	m.listRev.Bump()
	m.headerRev.Bump()
}

func (m *Module) bumpModal() {
	m.modalRev.Bump()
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

// New 创建垃圾清理垂直业务积木实例。
func New() *Module {
	m := &Module{}
	m.initState("")
	return m
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleCleaner
}

// Meta 返回导航轨元数据、快捷键与动态加载/可安全释放空间徽标。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleCleaner,
		Group:        host.GroupTools,
		LabelKey:     "t_nav_module_cleaner",
		DescKey:      "t_nav_module_cleaner_desc",
		Icon:         uikit.IconBroom,
		ShortcutHint: "Ctrl+Shift+J",
		Loading:      m.isBusy,
		AccentDot: func() bool {
			return m.ws.Scanned && m.ws.Report.SafeTotalBytes >= 512*(1<<20)
		},
		Badge: m.moduleBadge,
	}
}

// Init 绑定宿主上下文、加载模块配置节并订阅 DriverStore 跨模块事件（冷启动绝不自动扫盘）。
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
			if ev.Source != "junk_cleaner" && m.ws.Scanned {
				m.ScanAllAsync()
			}
		})
	}
	return nil
}

// Render 渲染垃圾清理主工作台视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderCleanerModule(p)
}

// RegisterOverlays 向宿主统一浮层栈注册清理前预览弹窗与清理完成报告弹窗。
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:     "cleaner.preview_modal",
		Kind:   uistore.OverlayModal,
		Order:  44,
		IsOpen: func() bool { return m.ws.PreviewModal.Open },
		OnEscape: func() bool {
			if !m.ws.PreviewModal.Open {
				return false
			}
			if m.ws.Cleaning {
				uikit.TriggerDialogMaskShake("cleaner.preview_modal")
				return true
			}
			m.ws.PreviewModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderPreviewModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "cleaner.result_modal",
		Kind:   uistore.OverlayModal,
		Order:  45,
		IsOpen: func() bool { return m.ws.ResultModal.Open },
		OnEscape: func() bool {
			if !m.ws.ResultModal.Open {
				return false
			}
			m.ws.ResultModal.Open = false
			m.modalRev.Bump()
			return true
		},
		Render: m.renderResultModal,
	})
}

// OnEnter 切入模块时刷新隔离区与审计历史列表（保持零被动扫盘，等用户点击一键扫描）。
func (m *Module) OnEnter() {
	m.refreshLightMeta()
}

// OnLeave 离开模块时保留已扫描结果以便切回秒看。
func (m *Module) OnLeave() {}

// BeforeQuit 在清理或重型维护执行期间阻止意外退出，防止半途中断或提权任务残留。
func (m *Module) BeforeQuit(sessionEnding bool) *host.QuitBlocker {
	if sessionEnding {
		return nil
	}
	if m.ws.Cleaning || m.ws.HeavyBusy {
		return &host.QuitBlocker{
			ModuleID: host.ModuleCleaner,
			Reason:   i18n.T("t_cleaner_quit_busy"),
			WaitOnly: true,
			RetrySave: func() error {
				if m.BeforeQuit(false) != nil {
					return fmt.Errorf("%s", i18n.T("t_cleaner_quit_busy"))
				}
				return nil
			},
		}
	}
	return nil
}

// Shutdown 有序取消全部活跃扫描、清理、构建产物与重型维护任务并注销事件监听。
func (m *Module) Shutdown(_ context.Context) error {
	m.cancelAllOps()
	if m.unsubEvent != nil {
		m.unsubEvent()
		m.unsubEvent = nil
	}
	return nil
}

// OnNavigate 支持按路由参数直达指定子页签（"regular" / "artifacts" / "heavy" / "history"）。
func (m *Module) OnNavigate(payload any) {
	if s, ok := payload.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "regular":
			m.ws.Tab = cleanerTabRegular
		case "artifacts", "dev":
			m.ws.Tab = cleanerTabArtifacts
		case "heavy", "system":
			m.ws.Tab = cleanerTabHeavy
		case "history", "rules":
			m.ws.Tab = cleanerTabHistory
		}
		m.tabRev.Bump()
	}
	m.refreshLightMeta()
}

// Commands 向全局命令面板贡献垃圾清理快捷命令。
func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:                  "cleaner.open",
			Category:            "module",
			Title:               i18n.T("t_nav_module_cleaner"),
			Subtitle:            i18n.T("t_nav_module_cleaner_desc"),
			Badge:               "Ctrl+Shift+J",
			Keywords:            "junk cleaner temp cache shader recycle bin node_modules winsxs msi",
			LanguageNeutralName: "Junk Cleaner",
			Icon:                uikit.IconBroom,
			Priority:            79,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleCleaner, nil)
				}
			},
		},
		{
			ID:                  "cleaner.scan_now",
			Category:            "action",
			Title:               i18n.T("t_cleaner_btn_scan_now"),
			Subtitle:            i18n.T("t_nav_module_cleaner"),
			Badge:               i18n.T("t_palette_cat_action"),
			Keywords:            "junk clean scan cache free disk space",
			LanguageNeutralName: "Scan Junk & Caches",
			Icon:                uikit.IconSparkle,
			Priority:            71,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleCleaner, "regular")
				}
				m.ScanAllAsync()
			},
		},
		{
			ID:                  "cleaner.artifacts",
			Category:            "action",
			Title:               i18n.T("t_cleaner_tab_artifacts"),
			Subtitle:            i18n.T("t_nav_module_cleaner"),
			Badge:               i18n.T("t_palette_cat_action"),
			Keywords:            "node_modules target build artifacts developer clean kondo npkill",
			LanguageNeutralName: "Clean Project Build Artifacts",
			Icon:                uikit.IconFolder,
			Priority:            67,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleCleaner, "artifacts")
				}
			},
		},
	}
}

// HandleShortcut 处理全局快捷键 Ctrl+Shift+J 切入垃圾清理模块。
func (m *Module) HandleShortcut() bool {
	c := ui.Current()
	if c == nil || m.host == nil {
		return false
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyJ, uikit.Action(func() {
		if cur := ui.Current(); cur != nil && cur.FocusTakesText() {
			return
		}
		m.host.Navigate(host.ModuleCleaner, nil)
	}))
	return false
}

// AwakeActivityReason 在批量清理/DISM/扫描构建产物期间阻止系统自动休眠。
func (m *Module) AwakeActivityReason() (bool, string) {
	if m.ws.Cleaning || m.ws.HeavyBusy || m.ws.ScanningArtifacts {
		return true, "t_cleaner_awake_reason"
	}
	return false, ""
}

func (m *Module) isBusy() bool {
	return m.ws.Scanning || m.ws.Cleaning || m.ws.ScanningArtifacts || m.ws.HeavyBusy || m.ws.ScanningMSI
}

func (m *Module) moduleBadge() string {
	if !m.ws.Scanned || m.ws.Report.SafeTotalBytes <= 0 {
		return ""
	}
	return formatBytesClean(m.ws.Report.SafeTotalBytes)
}
