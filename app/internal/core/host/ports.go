package host

import (
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
)

// TerminalPort 定义跨模块发起终端会话或命令执行的窄服务端口
type TerminalPort interface {
	Open(req TerminalLaunchRequest) error
}

// TerminalPortFunc 将函数适配为 TerminalPort
type TerminalPortFunc func(req TerminalLaunchRequest) error

// Open 调用底层终端启动函数
func (f TerminalPortFunc) Open(req TerminalLaunchRequest) error {
	return f(req)
}

// EditorPort 定义跨模块打开文件或 Agent 配置编辑抽屉的窄服务端口
type EditorPort interface {
	OpenFile(req EditorOpenRequest) error
	OpenAgentConfig(agentKey string, fileIndex int) error
}

// NavigatorPort 定义模块间页面跳转与侧栏工作模式切换的窄服务端口
type NavigatorPort interface {
	ActiveModule() ModuleID
	Navigate(id ModuleID, payload any)
	SetSidebarMode(mode string)
}

// DialogPort 定义通用确认框与文件占用解锁弹窗的窄服务端口
type DialogPort interface {
	Confirm(spec ConfirmSpec)
	OpenFileLock(spec FileLockSpec)
}

// NotifyPort 定义 Toast 轻提示与通知中心写入的窄服务端口
type NotifyPort interface {
	Toast(spec ToastSpec)
	Notify(spec NotificationSpec)
}

// TelemetryPort 定义脱敏功能热力事件埋点的窄服务端口
type TelemetryPort interface {
	TrackFeature(cat, action, target string, props map[string]any)
}

// UIRunner 定义将后台协程状态安全回写到 UI 主线程的窄服务端口
type UIRunner interface {
	UpdateUI(fn func())
}

// HostContext 是微内核壳层（internal/shell）暴露给全部垂直业务积木的唯一受控上下文接口。
// 业务模块仅通过此接口与外部环境、存储、导航、浮层栈及事件总线交互，严禁跨越包边界耦合其他模块。
type HostContext interface {
	NavigatorPort
	DialogPort
	NotifyPort
	TelemetryPort
	UIRunner

	Config() appcfg.Config
	UpdateConfig(fn func(*appcfg.Config))
	SaveConfigAsync()
	Layout() appcfg.DataLayout
	DataDir() string
	SnapDir() string
	ConfigPath() string
	Hub() *storage.Hub
	Writable() bool
	IsDemo() bool
	IsDev() bool
	DisableDesktop() bool
	IsRTL() bool
	IsCJK() bool
	EffectiveLocale() string
	StartedAt() time.Time
	Query() string
	SetQuery(q string)
	Window() *mygo.Window
	Overlays() *uistore.OverlayStack[uikit.Palette]
	Events() *uistore.EventBus
	Services() *ServiceStore
	SaveQueues() *SaveCoordinator
	Terminal() TerminalPort
	Editor() EditorPort
	CopyToClipboard(text string)
	Environments() []envscan.Environment
	RefreshAll()
	RecordChange(rec appcfg.ChangeRecord)
	RefreshChangeLogs()
	ShowAndFocus()
	RequestQuitForRelaunch()
}

// CommandPalettePort 允许垂直业务模块（如代码工作台 Ctrl+P 输入 '>'）以初始查询词打开全局命令面板。
type CommandPalettePort interface {
	OpenCommandPaletteWithQuery(initialQuery string)
}
