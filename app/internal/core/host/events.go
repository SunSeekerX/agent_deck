package host

import (
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
)

// DomainEvents 定义跨垂直积木通过 kit/uistore.EventBus 协作的强类型领域事件。

// RefreshRequestedEvent 在应用首次启动或用户点击全局刷新（Ctrl+R）完成环境探测后发布，
// 通知 Agent、Sessions、Rules/Skills 等领域积木按最新环境列表执行异步扫描。
type RefreshRequestedEvent struct {
	At           time.Time
	Environments []envscan.Environment
	Initial      bool
}

// SessionAnnotationsChangedEvent 在共享会话收藏/备注/标签发生更新或完成磁盘加载后发布。
type SessionAnnotationsChangedEvent struct {
	SessionKey string
}

// RemoteHostSyncEvent 在 SSH 远端主机完成远程 Agent/会话/Rules 同步后发布，
// 驱动壳层与各全局模块合并展示远程主机发现结果。
type RemoteHostSyncEvent struct {
	Env      envscan.Environment
	Sessions []model.SessionMeta
	Rules    []model.RuleFile
}

// AgentsRefreshedEvent 在全环境 Agent 扫描或配置切换完成后发布。
type AgentsRefreshedEvent struct {
	At    time.Time
	Count int
}

// SessionsRefreshedEvent 在会话扫描或索引更新完成后发布。
type SessionsRefreshedEvent struct {
	At    time.Time
	Count int
}

// PrivacyRelockEvent 收起临时明文预览，不改变持久化的全局隐私偏好。
type PrivacyRelockEvent struct{}

// ConfigChangedEvent 在应用配置发生变更并排队保存时发布。
type ConfigChangedEvent struct {
	Reason string
}

// LocaleChangedEvent 在界面语言热切换后发布。
type LocaleChangedEvent struct {
	Locale string
	RTL    bool
}

// GatewayStateChangedEvent 在本地代理网关启停或重载后发布。
type GatewayStateChangedEvent struct {
	Running bool
	Addr    string
}

// NetworkProbeUpdatedEvent 在网络诊断或 Agent 官网探测结果刷新时发布。
type NetworkProbeUpdatedEvent struct {
	Total  int
	Failed int
}

// ChangeLogAppendedEvent 在写入新的可回退审计变更记录时发布。
type ChangeLogAppendedEvent struct {
	Category string
	RecordID string
}

// OpenCommandGuideDrawerEvent 请求打开终端伴随命令速查抽屉。
type OpenCommandGuideDrawerEvent struct {
	AgentID string
	Tab     int
}

// TerminalPasteRequestEvent 请求将命令文本粘贴到当前活跃终端（不自动执行）。
type TerminalPasteRequestEvent struct {
	Text string
}

// DriverStoreChangedEvent 在驱动管理或垃圾清理删除/恢复/安装驱动包后发布，驱动双方同步刷新仓库状态。
type DriverStoreChangedEvent struct {
	Source string
}

// AppUpdateStateChangedEvent 在应用内版本检查、后台下载进度、就绪或报错状态变化时发布，
// 驱动壳层顶栏动态胶囊、版本号芯片与系统托盘菜单联动刷新。
type AppUpdateStateChangedEvent struct {
	Phase         AppUpdatePhase
	LatestVersion string
	Percent       int
}

// ReviewLoopChangedEvent 在编排任务状态、待审查计数或审查轮次变化时发布，
// 驱动「对话 | 编排 | 定时」分段徽标与壳层状态联动刷新。
type ReviewLoopChangedEvent struct {
	TaskID         string
	AttentionCount int
}

// AgentProgramHookEvent 在内置 /hook/<agent> 端点收到外部 CLI（AGY/Codex/Claude）
// 按 AGENT_DECK_SESSION_ID 门控上报的生命周期 Hook 时发布。
type AgentProgramHookEvent struct {
	AgentID    string
	SessionID  string
	EventName  string // PreInvocation | PostInvocation | PreToolUse | PostToolUse | PermissionRequest | Stop | Interrupt | SessionStart | UserPromptSubmit
	State      string // working | waiting | done | error | idle
	ToolName   string
	NativeID   string
	WorkDir    string
	Message    string
	FullyIdle  bool
	ReceivedAt time.Time
}

// TerminalProgramStatusEvent 在终端 OSC 7501/21337 捕获程序状态变化时广播，
// 供编排模块与通知系统做跨模块事件驱动联动（零轮询）。
type TerminalProgramStatusEvent struct {
	SessionID string
	AgentID   string
	WorkDir   string
	State     string // working | waiting | done | error | idle
	Kind      string
	Title     string
	Message   string
	At        time.Time
}

// DataStoreSnapshot 描述跨模块共享的只读应用目录与启动元数据。
type DataStoreSnapshot struct {
	DataDir        string
	SnapDir        string
	ConfigPath     string
	DisableDesktop bool
	StartedAt      time.Time
}
