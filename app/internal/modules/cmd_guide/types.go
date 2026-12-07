package cmdguide

import "strings"

// CommandKind 标识命令形态：斜杠命令、CLI 启动/子命令、特殊前缀、提示词模板或日常 Shell
type CommandKind string

const (
	KindSlash  CommandKind = "slash"
	KindCLI    CommandKind = "cli"
	KindPrefix CommandKind = "prefix"
	KindShell  CommandKind = "shell"
	KindPrompt CommandKind = "prompt"
)

// CommandCategory 标识命令所属的功能语义分组
type CommandCategory string

const (
	CatDaily      CommandCategory = "daily"
	CatSession    CommandCategory = "session"
	CatModel      CommandCategory = "model"
	CatWorkflow   CommandCategory = "workflow"
	CatPermission CommandCategory = "permission"
	CatExt        CommandCategory = "ext"
	CatDiag       CommandCategory = "diag"
	CatHeadless   CommandCategory = "headless"
)

// RiskLevel 标识命令执行风险，用于 UI 徽章提示与安全护栏
type RiskLevel string

const (
	RiskSafe   RiskLevel = "safe"
	RiskConfig RiskLevel = "config"
	RiskDanger RiskLevel = "danger"
)

// CommandEntry 描述单条经过官方基准核对并按真实使用频次排序的 Agent 命令
type CommandEntry struct {
	ID           string          `json:"id"`
	AgentID      string          `json:"agentId"`
	Command      string          `json:"command"`
	Example      string          `json:"example,omitempty"`
	Kind         CommandKind     `json:"kind"`
	Category     CommandCategory `json:"category"`
	Risk         RiskLevel       `json:"risk"`
	Rank         int             `json:"rank"` // 真实高频权重（越大越靠前展示）
	Hot          bool            `json:"hot,omitempty"`
	DescKey      string          `json:"descKey"`
	NoteKey      string          `json:"noteKey,omitempty"`
	SupportsArgs bool            `json:"supportsArgs,omitempty"`
	Keywords     []string        `json:"keywords,omitempty"`
}

// ShortcutEntry 描述某个 Agent CLI/TUI 内置的键盘快捷键
type ShortcutEntry struct {
	AgentID string `json:"agentId"`
	Keys    string `json:"keys"`
	DescKey string `json:"descKey"`
}

// AgentGuide 汇总单个主力 Agent 的官方命令手册与快捷键
type AgentGuide struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	ShortName       string          `json:"shortName"`
	CLI             string          `json:"cli"`
	BrandIconID     string          `json:"brandIconId"`
	DocsURL         string          `json:"docsUrl"`
	VerifiedVersion string          `json:"verifiedVersion"`
	SummaryKey      string          `json:"summaryKey"`
	Commands        []CommandEntry  `json:"commands"`
	Shortcuts       []ShortcutEntry `json:"shortcuts"`
}

// MatrixCell 描述跨 Agent 对照矩阵中某个 Agent 对应同一意图的官方命令
type MatrixCell struct {
	Command string    `json:"command"`
	Risk    RiskLevel `json:"risk,omitempty"`
}

// MatrixRow 描述跨 Agent 命令对照矩阵中的一行语义意图（按真实日常使用频次排序）
type MatrixRow struct {
	ID        string                `json:"id"`
	Category  CommandCategory       `json:"category"`
	Rank      int                   `json:"rank"`
	Hot       bool                  `json:"hot,omitempty"`
	IntentKey string                `json:"intentKey"`
	DescKey   string                `json:"descKey"`
	Keywords  []string              `json:"keywords,omitempty"`
	Cells     map[string]MatrixCell `json:"cells"`
}

// PlaybookStep 描述场景实战教程中的可执行步骤
type PlaybookStep struct {
	ID       string      `json:"id"`
	TitleKey string      `json:"titleKey"`
	DescKey  string      `json:"descKey"`
	Command  string      `json:"command,omitempty"`
	AgentID  string      `json:"agentId,omitempty"`
	Kind     CommandKind `json:"kind,omitempty"`
	TipKey   string      `json:"tipKey,omitempty"`
}

// Playbook 描述一套面向真实研发流的场景实战教程
type Playbook struct {
	ID            string         `json:"id"`
	Level         string         `json:"level"` // beginner | workflow | advanced
	TitleKey      string         `json:"titleKey"`
	SummaryKey    string         `json:"summaryKey"`
	TargetAgents  []string       `json:"targetAgents"`
	LinkModuleID  string         `json:"linkModuleId,omitempty"`
	LinkActionKey string         `json:"linkActionKey,omitempty"`
	Steps         []PlaybookStep `json:"steps"`
}

// Snippet 描述用户收藏或自定义的常用命令/提示词片段模板
type Snippet struct {
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	Content    string      `json:"content"`
	AgentID    string      `json:"agentId,omitempty"` // 留空表示通用/任意终端
	Kind       CommandKind `json:"kind"`
	Group      string      `json:"group,omitempty"`
	Pinned     bool        `json:"pinned,omitempty"`
	UsageCount int         `json:"usageCount,omitempty"`
	Builtin    bool        `json:"builtin,omitempty"`
	CreatedAt  string      `json:"createdAt,omitempty"`
	UpdatedAt  string      `json:"updatedAt,omitempty"`
}

// NormalizeAgentID 将终端预设 ID 或别名归一化到命令手册标准 AgentID
func NormalizeAgentID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "claude", "claude-code", "claude_code", "cc":
		return "claude"
	case "codex", "codex-cli", "codex_desktop", "cx":
		return "codex"
	case "antigravity", "antigravity_cli", "agy":
		return "antigravity"
	case "gemini", "gemini-cli":
		return "gemini"
	case "grok", "grokbuild", "grok-build":
		return "grokbuild"
	case "opencode", "opencode_desktop":
		return "opencode"
	case "kiro", "kiro_cli", "kiro-cli", "q":
		return "kiro"
	case "cursor", "cursor_cli", "cursor-agent", "agent":
		return "cursor"
	default:
		return s
	}
}
