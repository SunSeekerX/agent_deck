package host

import (
	"context"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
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

// SessionVersionProvider is an optional interface alongside SessionRuntimePort exposing a monotonic
// revision counter so consumers can skip per-frame AllSessions() clones when nothing changed.
type SessionVersionProvider interface {
	SessionsVersion() uint64
}

// SessionLookupProvider is an optional interface alongside SessionRuntimePort providing O(1) lookup by key.
type SessionLookupProvider interface {
	FindSession(key string) (model.SessionMeta, bool)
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

// GatewayRevisionProvider is an optional interface alongside GatewayRuntimePort exposing a monotonic
// revision counter so consumers can skip per-frame Stats() / RecentLogs() clones when nothing changed.
type GatewayRevisionProvider interface {
	GatewayStatsRevision() uint64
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
	HasFocusedTerminal() bool
	OpenLocalTerminalTab(req TerminalLaunchRequest, hostID string) error
}

// TerminalAppearancePort 暴露终端外观与配色中心的可复用渲染能力，供偏好设置原地内嵌而不跨模块直接依赖 terminal。
type TerminalAppearancePort interface {
	RenderAppearanceInline(p uikit.Palette)
	RenderAppearanceFullHeight(p uikit.Palette)
	OpenAppearanceDrawer(tab int)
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
	RenderSidebar(p uikit.Palette)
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

// EcoCacheItemSummary 是跨模块共享的开发生态缓存条目轻量摘要（避免水平依赖 env_manager）。
type EcoCacheItemSummary struct {
	ID             string
	Name           string
	Ecosystem      string
	Path           string
	SizeBytes      int64
	FileCount      int
	CleanCmd       string
	Caution        bool
	CanDirectClean bool
}

// EcoCachePort 暴露开发环境生态缓存只读扫描与原生清理委托（由 env_manager 按需注册，缺失时优雅降级）。
type EcoCachePort interface {
	ScanWindowsEcoCaches(ctx context.Context) []EcoCacheItemSummary
	CleanWindowsEcoCache(ctx context.Context, id string) (freedBytes int64, err error)
}

// DiskWSLVHDXInfo 描述本机 WSL 发行版虚拟磁盘物理占用摘要（供垃圾清理重型维护卡片联动展示）。
type DiskWSLVHDXInfo struct {
	Distro    string
	VHDXPath  string
	SizeBytes int64
}

// DiskLensBridgePort 暴露空间分析中已发现的 WSL VHDX 信息与快速跳转能力（由 disk_lens 按需注册）。
type DiskLensBridgePort interface {
	DiscoverWSLVHDX() []DiskWSLVHDXInfo
	OpenPathInDiskLens(path string)
}

// StorageRestorePort coordinates quiescing active storage engines, restoring a verified backup,
// and reopening the storage hub safely without holding database file locks.
type StorageRestorePort interface {
	RestoreBackup(backupDir, backupID string) error
}

// TaskbarProgressState aliases int for Windows taskbar progress indicator states (ITaskbarList3 / OSC 9;4).
type TaskbarProgressState = int

const (
	TaskbarProgressNone          = 0
	TaskbarProgressNormal        = 1
	TaskbarProgressError         = 2
	TaskbarProgressIndeterminate = 3
	TaskbarProgressPaused        = 4
)

// JumpListTaskItem describes a Windows taskbar Jump List quick task entry.
type JumpListTaskItem struct {
	Title       string
	Description string
	Args        string
}

// WindowControlPort exposes native window chrome, taskbar progress, opacity, and Jump List operations.
type WindowControlPort interface {
	SetTaskbarProgress(state int, percent int)
	SetAlwaysOnTop(on bool)
	IsAlwaysOnTop() bool
	ToggleFullScreen()
	IsFullScreen() bool
	SetWindowOpacity(opacity float64)
	WindowOpacity() float64
	UpdateJumpList(tasks []JumpListTaskItem) error
	NativeWindowHandle() uintptr
}

// TerminalCommandDispatchPort exposes WT-compatible command-line dispatch, Quake drop-down toggle,
// and active terminal integration for cross-module callers.
type TerminalCommandDispatchPort interface {
	DispatchTerminalCommandLine(raw string) error
	ValidateTerminalCommandLine(raw string) (summary string, err error)
	ToggleQuakeTerminal()
	PasteIntoActiveTerminal(text string) bool
	RunInNewTerminal(command string) bool
	ActiveTerminalCWD() string
}
