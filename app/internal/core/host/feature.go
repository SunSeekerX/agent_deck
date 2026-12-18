package host

import (
	"context"
	"time"

	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/uistore"
)

// OverlayStack 与 OverlaySpec 为 MyGo GPU 视图层提供强类型浮层栈别名
type (
	OverlayStack = uistore.OverlayStack[uikit.Palette]
	OverlaySpec  = uistore.OverlaySpec[uikit.Palette]
)

// Feature 是所有垂直业务积木（internal/modules/<domain>/ui）唯一必须实现的最小微内核契约。
// 其他能力通过下方可选能力接口按需实现，由 FeatureRegistry 通过类型断言自动发现。
type Feature interface {
	ID() ModuleID
	Meta() ModuleMeta
	Init(h HostContext) error
	Render(p uikit.Palette)
}

// OverlayProvider 可选能力接口：向宿主统一浮层栈注册模块自有抽屉或模态弹窗
type OverlayProvider interface {
	RegisterOverlays(stack *uistore.OverlayStack[uikit.Palette])
}

// LifecycleHook 可选能力接口：感知模块切入/切出、退出前未保存保护与有序关停
type LifecycleHook interface {
	OnEnter()
	OnLeave()
	BeforeQuit(sessionEnding bool) *QuitBlocker
	Shutdown(ctx context.Context) error
}

// BackgroundTicker 可选能力接口：订阅宿主统一低频后台节拍（无需各模块重复起独立定时器）。
// OnTick 在宿主 UI 线程调用，实现方必须非阻塞快速返回，严禁在其中同步等待 UpdateUI 回执或执行阻塞 I/O。
type BackgroundTicker interface {
	OnTick(now time.Time, tickCount int)
}

// TickNeedChecker is an optional capability interface for BackgroundTicker features.
// NeedsUITick may be invoked from the shell background timer goroutine (not the UI thread),
// so implementations must be concurrency-safe and return true whenever OnTick needs a UI-thread
// tick at (now, tick).
type TickNeedChecker interface {
	NeedsUITick(now time.Time, tick uint64) bool
}

// CommandProvider 可选能力接口：向全局命令面板贡献模块专属可搜索命令
type CommandProvider interface {
	Commands() []CommandAction
}

// ShortcutProvider 可选能力接口：响应当前活跃视图下的键盘快捷键（返回 true 表示已消费）
type ShortcutProvider interface {
	HandleShortcut() bool
}

// RouteReceiver 可选能力接口：接收来自 HostContext.Navigate(id, payload) 的路由参数
type RouteReceiver interface {
	OnNavigate(payload any)
}

// DemoLoader 可选能力接口：在演示模式与语言热切换时加载或本地化刷新演示数据
type DemoLoader interface {
	LoadDemoData()
	RefreshDemoLocalizedData()
}

// ExternalNavProvider 可选能力接口：向外暴露模块当前是否存在未保存草稿（供导航与退出守卫查询）
type ExternalNavProvider interface {
	HasUnsavedDrafts() bool
}

// TerminalQuitProvider 仅统计退出时会中断的内嵌终端，不触发保存或关闭。
type TerminalQuitProvider interface {
	RunningTerminalCount() int
}

// AwakeActivityProvider 可选能力接口：向智能防休眠报告模块当前是否存在正在运行的长任务（如活跃终端/Agent、下载、传输）。
type AwakeActivityProvider interface {
	AwakeActivityReason() (active bool, reasonKey string)
}

// StorageLifecycleHook allows feature modules holding Hub/DB handles or background writers
// to pause and release references before backup restoration and reattach after reopening.
type StorageLifecycleHook interface {
	BeforeStorageRestore(ctx context.Context) error
	AfterStorageRestore(hub *storage.Hub)
}
