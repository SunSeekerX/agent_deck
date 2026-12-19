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

// CodeWorkspacePort 暴露代码工作台与壳层侧栏切换、路径行号跳转、终端会话聚焦、文件拖放打开及快速打开弹窗能力。
type CodeWorkspacePort interface {
	IsWorkspaceMode() bool
	JumpToLocation(path string, line, col int)
	HandleDroppedPaths(paths []string)
	FocusTerminalSession(sessionID string) bool
	OpenQuickOpen()
	RenderSidebar(p uikit.Palette)
	SidebarWidth() float32
	SetSidebarWidth(w float32)
	IsTerminalOnlyLayout() bool
	SetProjectTerminalMode(enabled bool)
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

// ComparePort 暴露全能对比与合并工作台的窄服务端口（由 compare 模块按需注册，缺失时优雅降级）。
type ComparePort interface {
	OpenCompare(req CompareRoutePayload)
	SetPendingLeft(path, hostID string)
	PendingLeft() (path, hostID string)
	HandleDroppedPaths(paths []string)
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

// OccupiedProjectItem 描述跨模块（如终端指挥塔）在指定项目目录及其子树下占用的终端会话或常驻开发服务。
type OccupiedProjectItem struct {
	RootPIDs      []uint32
	PaneSignature string
	ID            string
	Title         string
	WorkDir       string
	Kind          string // "terminal" | "service"
	Running       bool
}

// ProjectTerminalOccupancyPort 暴露按目录查询与关闭关联终端会话/常驻服务的窄服务端口（由 terminal 模块按需注册，缺失时优雅降级）。
type ProjectTerminalOccupancyPort interface {
	ListOccupiedByDir(dirPath string) []OccupiedProjectItem
	CloseOccupiedByID(id string) bool
}

// AppUpdatePhase 描述应用内自动更新状态机的当前阶段。
type AppUpdatePhase string

const (
	AppUpdateIdle        AppUpdatePhase = "idle"
	AppUpdateChecking    AppUpdatePhase = "checking"
	AppUpdateAvailable   AppUpdatePhase = "available"
	AppUpdateDownloading AppUpdatePhase = "downloading"
	AppUpdateReady       AppUpdatePhase = "ready"
	AppUpdateApplying    AppUpdatePhase = "applying"
	AppUpdateError       AppUpdatePhase = "error"
)

// AppUpdateSnapshot 是跨模块与壳层只读消费的应用更新状态快照（零分配单真源）。
type AppUpdateSnapshot struct {
	Phase             AppUpdatePhase
	CurrentVersion    string
	LatestVersion     string
	Notes             string
	PublishedAt       string
	TotalBytes        int64
	DownloadedBytes   int64
	SpeedBytesPerSec  float64
	Percent           int
	IsDelta           bool
	FullSizeBytes     int64
	Error             string
	CheckedAt         time.Time
	CanAutoUpdate     bool
	RequiresElevation bool
	IgnoredVersion    string
	ModalOpen         bool
}

// AppUpdaterPort 暴露应用内自动更新引擎的状态读取与操作入口，供壳层顶栏胶囊、版本号芯片、托盘菜单与代码工作台安全调用。
type AppUpdaterPort interface {
	Snapshot() AppUpdateSnapshot
	Revision() uint64
	CheckNow(userInitiated bool)
	StartDownload()
	CancelDownload()
	ApplyAndRestart()
	IgnoreVersion(version string)
	OpenUpdateModal()
	CloseUpdateModal()
}

// ReviewLoopTaskSummary is a lightweight cross-module projection of an orchestration task
// exposed to Code Workspace, Infinite Canvas, and MCP Server without horizontal module imports.
type ReviewLoopTaskSummary struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	ProjectRoot    string `json:"projectRoot"`
	WorktreePath   string `json:"worktreePath,omitempty"`
	Branch         string `json:"branch,omitempty"`
	Status         string `json:"status"`
	Round          int    `json:"round"`
	MaxRounds      int    `json:"maxRounds"`
	FindingP0      int    `json:"findingP0"`
	FindingP1      int    `json:"findingP1"`
	FindingP2      int    `json:"findingP2"`
	DevEnvLabel    string `json:"devEnvLabel,omitempty"`
	ReviewEnvLabel string `json:"reviewEnvLabel,omitempty"`
	NeedsAttention bool   `json:"needsAttention"`
	PausedBranch   string `json:"pausedBranch,omitempty"`
}

// OrchestrationPanePort exposes the AGY×Codex orchestration rail & main view under the
// top-level Chat mode ("Chat | Orchestrate | Schedules") and lightweight workspace bridge
// without horizontal coupling between modules/assistant, modules/code_workspace, and modules/review_loop.
type OrchestrationPanePort interface {
	RenderRail(p uikit.Palette)
	RenderMain(p uikit.Palette)
	AttentionBadgeCount() int
	Revision() uint64
	TaskSummaries() []ReviewLoopTaskSummary
	OpenTask(taskID string)
	SendSnippetToActiveTask(file string, lineStart, lineEnd int, snippet string) bool
}

// ReviewLoopMCPPort exposes structured orchestration operations to the built-in MCP Server
// so AGY or Codex can inspect tasks, submit code for independent review, or read findings.
type ReviewLoopMCPPort interface {
	MCPListTasks(ctx context.Context) (any, error)
	MCPGetTask(ctx context.Context, taskID string) (any, error)
	MCPSubmitForReview(ctx context.Context, taskID string) (any, error)
	MCPListFindings(ctx context.Context, taskID string, round int) (any, error)
	MCPRecordDecision(ctx context.Context, taskID, decision string) (any, error)
}

// HookReceiverPort exposes loopback Hook receiver lifecycle and coordinate path lookup
// so enabling terminal hooks ensures the receiver is running and terminals inject the exact coord file.
type HookReceiverPort interface {
	EnsureHookReceiver() (coordPath string, err error)
	HookCoordFilePath() string
}
