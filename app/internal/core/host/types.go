package host

import (
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// ModuleGroup 标识集合工作台侧栏分组
type ModuleGroup string

const (
	GroupAgents  ModuleGroup = "agents"
	GroupTools   ModuleGroup = "tools"
	GroupConnect ModuleGroup = "connect"
)

// ModuleID 标识工作台内各垂直业务积木模块
type ModuleID string

const (
	ModuleQuickstart    ModuleID = "quickstart"
	ModuleAgents        ModuleID = "agents"
	ModuleAccounts      ModuleID = "accounts"
	ModuleSessions      ModuleID = "sessions"
	ModuleMCP           ModuleID = "mcp"
	ModuleRules         ModuleID = "rules"
	ModuleGateway       ModuleID = "gateway"
	ModuleHistory       ModuleID = "history"
	ModuleSupported     ModuleID = "supported"
	ModuleCommands      ModuleID = "commands"
	ModuleEnv           ModuleID = "env"
	ModuleNetwork       ModuleID = "network"
	ModuleWinTweak      ModuleID = "wintweak"
	ModuleDisk          ModuleID = "disk"
	ModuleSoftware      ModuleID = "software"
	ModuleDrivers       ModuleID = "drivers"
	ModuleHardware      ModuleID = "hardware"
	ModuleCleaner       ModuleID = "cleaner"
	ModuleHeatmap       ModuleID = "heatmap"
	ModuleSettings      ModuleID = "settings"
	ModuleTerminal      ModuleID = "terminal"
	ModuleSSH           ModuleID = "ssh"
	ModuleChat          ModuleID = "chat"
	ModuleAssistant     ModuleID = "assistant"
	ModuleSFTP          ModuleID = "sftp"
	ModuleCompare       ModuleID = "compare"
	ModuleCostLedger    ModuleID = "cost_ledger"
	ModuleCodeWorkspace ModuleID = "code_workspace"
	ModuleReviewLoop    ModuleID = "review_loop"
)

// ModuleMeta 描述垂直业务积木的导航轨展示、快捷键与动态状态指示器元数据
type ModuleMeta struct {
	ID           ModuleID
	Group        ModuleGroup
	Label        string
	LabelKey     string
	Description  string
	DescKey      string
	Icon         *ui.SVG
	ShortcutKey  ui.Key
	ShortcutHint string
	Badge        func() string
	AccentDot    func() bool
	Loading      func() bool
	Hidden       bool
}

// DisplayLabel 返回当前活跃语言下的模块标题（优先按 LabelKey 查词条，兼容动态注册模块）
func (m ModuleMeta) DisplayLabel() string {
	if m.LabelKey != "" {
		if m.Label != "" {
			return i18n.Lookup(m.LabelKey, m.Label)
		}
		return i18n.T(m.LabelKey)
	}
	return m.Label
}

// DisplayDescription 返回当前活跃语言下的模块说明（优先按 DescKey 查词条，兼容动态注册模块）
func (m ModuleMeta) DisplayDescription() string {
	if m.DescKey != "" {
		if m.Description != "" {
			return i18n.Lookup(m.DescKey, m.Description)
		}
		return i18n.T(m.DescKey)
	}
	return m.Description
}

// TerminalLaunchRequest 统一描述跨模块发起的终端启动/会话恢复请求
type TerminalLaunchRequest struct {
	Title             string
	WorkDir           string
	Command           string
	Env               envscan.Environment
	ExtraEnv          map[string]string
	ProfileID         string
	ForceExternal     bool
	WTProfile         string
	ProjectID         string
	AgentID           string
	StayInCurrentView bool
	StrictWorkDir     bool
	ExactProfile      bool
	SanitizeEnv       bool
}

// EditorOpenRequest 描述跨模块请求打开配置或源码文件的参数
type EditorOpenRequest struct {
	Path       string
	Title      string
	AgentKey   string
	FileIndex  int
	SubTab     int
	Line       int
	Column     int
	ReadOnly   bool
	RemoteHost string
	RemotePath string
}

// ConfirmSpec 描述通用二次确认或高风险操作弹窗规格
type ConfirmSpec struct {
	Title         string
	Message       string
	MaskedMessage string // 无法从自由文本推断的账号等，由业务域提供脱敏版本。
	Details       string
	ConfirmLabel  string
	Danger        bool
	OnConfirm     func()
	OnCancel      func()
	RetriggerRect ui.Rect // 可选：触发按钮（如关闭 ×）的窗口热区，弹窗展开后再次点击该热区穿透蒙层直接确认
	RetriggerKey  string  // 可选：同一操作防重入键，已打开同键确认弹窗时再次触发直接确认
}

// ToastSpec 描述轻提示通知规格
type ToastSpec struct {
	ID          string
	Title       string
	Description string
	Kind        string // info | success | warning | error | bell
	Timeout     time.Duration
	Action      string
	OnAction    func()
}

// NotificationSpec 描述进入全局通知中心的持久化事件规格，并由宿主统一路由应用内 Toast 或系统桌面通知
type NotificationSpec struct {
	ID          string // 可选稳定去重 ID（按会话/来源去重替换 Toast 与系统通知）
	Category    string
	Title       string
	Body        string
	Level       string        // info | success | warning | error
	ToastKind   string        // 可选应用内 Toast 样式（如 "bell"），为空时沿用 Level
	ActionLabel string        // 可选动作按钮文案，为空且 OnClick 非空时默认「查看」
	Timeout     time.Duration // 可选 Toast 展示时长，<=0 时沿用宿主默认时长
	Silent      bool          // 为 true 时系统原生桌面通知保持静音
	FlashFrame  bool          // 窗口在后台且未隐藏时触发柔和任务栏闪烁
	OnClick     func()
}

// FileLockSpec 描述触发文件占用探测与进程解锁弹窗的请求规格
type FileLockSpec struct {
	Path        string
	Operation   string
	RetryLabel  string
	RetryAction func() error
}

// CommandAction 描述模块向全局命令面板暴露的一条可检索快捷指令
type CommandAction struct {
	ID                  string
	Category            string
	Title               string
	Subtitle            string
	Badge               string
	Keywords            string
	LanguageNeutralName string
	Icon                *ui.SVG
	AgentBrand          string
	Priority            int
	Execute             func()
	OnPreview           func()
	OnCancelPreview     func()
}

// QuitBlocker 描述模块在应用退出前声明的未落盘/未保存阻塞项及恢复回调
type QuitBlocker struct {
	ModuleID   ModuleID
	Reason     string
	HasUnsaved bool
	WaitOnly   bool // 执行中的任务必须完成；不可通过重试保存或放弃退出绕过。
	RetrySave  func() error
	Discard    func()
	Export     func() error
}

func HasWaitOnlyBlocker(blockers []QuitBlocker) bool {
	for _, blocker := range blockers {
		if blocker.WaitOnly {
			return true
		}
	}
	return false
}

// WorkspaceRoutePayload 描述跨模块导航到代码工作台时的结构化意图（文件跳转、Git 审查/合并、终端聚焦等）。
type WorkspaceRoutePayload struct {
	Path           string
	Line           int
	Col            int
	GitAction      string // "review" | "merge" | "worktrees"
	Branch         string
	FocusSessionID string
	Layout         string
}

// CompareRoutePayload 描述跨模块或 CLI 唤起全能对比与合并工作台（Compare Studio）的结构化意图。
type CompareRoutePayload struct {
	SessionKind string // auto | folder | folder_merge | folder_sync | text | text_merge | table | hex | picture | mp3 | version | registry | home
	Left        string
	Right       string
	Base        string // 3-way merge 共同祖先（Center）
	Output      string // 3-way merge 输出路径
	LeftHostID  string // 可选：SSH/SFTP 主机 ID
	RightHostID string // 可选：SSH/SFTP 主机 ID
	Title       string
	Clipboard   bool // 打开剪贴板对比
	SelectLeft  bool // 仅将 Left 记录为待对比左侧项（仿 Explorer Select Left）
	LeftText    string
	RightText   string
	BaseText    string
}
