package host

import (
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"github.com/egoist/mygo/ui"
)

// NetProbeInfo 是跨模块共享的轻量网络连通性快照（避免业务域互相耦合 network 模块内部类型）。
type NetProbeInfo struct {
	TargetID  string
	URL       string
	OK        bool
	LatencyMs int64
	Status    int
	ErrorCode string
	CheckedAt time.Time
}

// SessionRuntimePort 暴露会话中心对其他模块的只读查询与跳转能力（如 Chat 交接、CostLedger 核算、MCP 检索）。
type SessionRuntimePort interface {
	AllSessions() []model.SessionMeta
	CurrentDetail() *model.SessionDetail
	Reader() model.SessionReader
	ReloadSessions()
	OpenSession(key string)
}

// GatewayRuntimePort 暴露本地代理网关对其他模块的状态查询、统计读取与启停控制。
type GatewayRuntimePort interface {
	Running() bool
	Addr() string
	Start() error
	Stop() error
	Reload()
	RecentLogs() []model.GatewayLogRow
	Stats() model.GatewayStatsSummary
	HourlyBuckets(hours int) ([]storage.HourlyBucket, error)
}

// NetworkProbePort 暴露网络诊断结果给 Agent 官网状态徽标、环境体检与底部状态栏。
type NetworkProbePort interface {
	AgentProbeResults() map[string]NetProbeInfo
	Summary() (total, pending, failed int)
	EnsureChecked()
}

// TerminalControlPort 扩展 TerminalPort，提供活跃终端 Agent 识别、粘贴与聚焦检测能力。
type TerminalControlPort interface {
	TerminalPort
	ActiveAgentID() string
	PasteToActive(text string) error
	HasFocusedTerminal(c *ui.Context) bool
	OpenLocalTerminalTab(req TerminalLaunchRequest, hostID string) error
}

// ActiveTerminalContext 描述当前活跃终端会话的只读上下文（用于命令速查感知 Agent、保留项目目录、环境与目标 Shell 族）。
type ActiveTerminalContext struct {
	SessionID    string
	PaneID       string
	Title        string
	AgentID      string
	WorkDir      string
	Env          envscan.Environment
	ProfileID    string
	ShellFamily  string // pwsh | powershell | cmd | bash | zsh | sh | ""
	ShellProgram string
	IsWSL        bool
	Distro       string
	HasActive    bool
}

// ActiveTerminalTarget 由持有原生内嵌终端会话的模块（终端指挥塔、代码工作台）按需实现，
// 供命令速查精准路由当前可见终端的 Agent 探测、安全粘贴与同目录/同环境新终端启动。
type ActiveTerminalTarget interface {
	TerminalPort
	ActiveTerminalContext() ActiveTerminalContext
	PasteToActiveTerminal(text string) error
}

// CommandLaunchPlanner resolves the actual terminal profile before parameter
// binding. Execution must use the returned request without choosing a new shell.
type CommandLaunchPlanner interface {
	PrepareCommandLaunch(TerminalLaunchRequest) (TerminalLaunchRequest, ActiveTerminalContext, error)
}

// CommandGuidePort 暴露伴随命令速查抽屉开关与 Agent 命令手册跳转能力。
type CommandGuidePort interface {
	OpenDrawer(agentID string)
	ToggleDrawer()
	IsDrawerOpen() bool
	OpenAgentGuide(agentID string)
}

// CodeWorkspacePort 暴露代码工作台与壳层侧栏切换、路径行号跳转、终端会话聚焦及快速打开弹窗能力。
type CodeWorkspacePort interface {
	IsWorkspaceMode() bool
	JumpToLocation(path string, line, col int)
	FocusTerminalSession(sessionID string) bool
	OpenQuickOpen()
	RenderSidebar(c *ui.Context, p uikit.Palette)
	SidebarWidth() float32
	SetSidebarWidth(w float32)
	IsTerminalOnlyLayout() bool
}

// RulesRuntimePort 暴露 MCP/Rules/Skills 同步中心管理的实时资产快照，供 Chat 蒸馏、MCP Server 等模块只读消费。
type RulesRuntimePort interface {
	RuleFiles() []model.RuleFile
	Skills() []model.SkillEntry
	MCPServers() []appcfg.MCPServerConfig
	ReloadAssets()
}

// EnvDoctorPort 暴露环境管理安装体检与依赖修复直跳能力。
type EnvDoctorPort interface {
	OpenAgentDoctor(agentID string)
	OpenVersionsForRuntime(runtimeID string)
}

// StorageRestorePort coordinates quiescing active storage engines, restoring a verified backup,
// and reopening the storage hub safely without holding database file locks.
type StorageRestorePort interface {
	RestoreBackup(backupDir, backupID string) error
}
