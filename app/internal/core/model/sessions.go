package model

// BlockType identifies the semantic category of a structured content block in a session message.
type BlockType string

// BlockKind is an alias of BlockType for cross-module readability.
type BlockKind = BlockType

const (
	BlockText       BlockType = "text"
	BlockThinking   BlockType = "thinking"
	BlockToolCall   BlockType = "tool_call"
	BlockToolResult BlockType = "tool_result"
	BlockDiff       BlockType = "diff"
	BlockEvent      BlockType = "event"
)

// ToolKind classifies normalized tool invocation operations.
type ToolKind string

const (
	ToolShell  ToolKind = "shell"
	ToolRead   ToolKind = "read"
	ToolWrite  ToolKind = "write"
	ToolEdit   ToolKind = "edit"
	ToolSearch ToolKind = "search"
	ToolWeb    ToolKind = "web"
	ToolMCP    ToolKind = "mcp"
	ToolAgent  ToolKind = "agent"
	ToolOther  ToolKind = "other"
)

// SessionEndStatus classifies how a session most recently concluded.
const (
	SessionStatusUnknown      = ""
	SessionStatusCompleted    = "completed"
	SessionStatusWaitingReply = "waiting_reply"
	SessionStatusToolPending  = "tool_pending"
	SessionStatusInterrupted  = "interrupted"
	SessionStatusError        = "error"
	SessionStatusMaxTokens    = "max_tokens"
)

// CurrentSessionMetaVersion tracks the metadata extraction revision stored in sessions_meta.
// Existing persisted rows migrated from older schemas receive version 1 so incremental scans
// backfill FirstMessage / LastMessage / EndStatus once without invalidating body indexes.
const CurrentSessionMetaVersion = 3

// SessionMeta describes list-level metadata and source location of an Agent session.
type SessionMeta struct {
	Key               string `json:"key"`
	AgentID           string `json:"agentId"`
	AgentName         string `json:"agentName"`
	EnvID             string `json:"envId"`
	EnvLabel          string `json:"envLabel"`
	SessionID         string `json:"sessionId"`
	Title             string `json:"title"`
	Summary           string `json:"summary"`
	FirstMessage      string `json:"firstMessage,omitempty"`
	LastMessage       string `json:"lastMessage,omitempty"`
	LastMessageRole   string `json:"lastMessageRole,omitempty"`
	EndStatus         string `json:"endStatus,omitempty"`
	ProjectDir        string `json:"projectDir"`
	Model             string `json:"model"`
	CreatedAt         int64  `json:"createdAt"`
	LastActiveAt      int64  `json:"lastActiveAt"`
	MessageCount      int    `json:"messageCount"`
	TotalInputTokens  int64  `json:"totalInputTokens"`
	TotalOutputTokens int64  `json:"totalOutputTokens"`
	SourcePath        string `json:"sourcePath"`
	SourceSize        int64  `json:"sourceSize"`
	SourceMtime       int64  `json:"sourceMtime"`
	ResumeCommand     string `json:"resumeCommand"`
	Format            string `json:"format"`
	MetaVersion       int    `json:"-"`
}

// DiffSummary describes file change counts and preview snippet for a diff block.
type DiffSummary struct {
	FilePath string   `json:"filePath"`
	Files    []string `json:"files,omitempty"`
	Added    int      `json:"added"`
	Removed  int      `json:"removed"`
	Preview  string   `json:"preview,omitempty"`
}

// Paths returns recorded paths only. FilePath may be a display summary for multi-file patches.
func (d *DiffSummary) Paths() []string {
	if len(d.Files) > 0 {
		return d.Files
	}
	if d.FilePath != "" {
		return []string{d.FilePath}
	}
	return nil
}

// SessionBlock describes a single structured content block inside a session message.
type SessionBlock struct {
	Type          BlockType    `json:"type"`
	Text          string       `json:"text,omitempty"`
	Summary       string       `json:"summary,omitempty"`
	Redacted      bool         `json:"redacted,omitempty"`
	CallID        string       `json:"callId,omitempty"`
	ToolName      string       `json:"toolName,omitempty"`
	ToolKind      ToolKind     `json:"toolKind,omitempty"`
	Title         string       `json:"title,omitempty"`
	Detail        string       `json:"detail,omitempty"`
	Server        string       `json:"server,omitempty"`
	InputPreview  string       `json:"inputPreview,omitempty"`
	OutputPreview string       `json:"outputPreview,omitempty"`
	Status        string       `json:"status,omitempty"`
	Diff          *DiffSummary `json:"diff,omitempty"`
	DurationMs    int64        `json:"durationMs,omitempty"`
}

// ContentBlock is an alias of SessionBlock for cross-module domain consumers.
type ContentBlock = SessionBlock

// MessageMeta records per-message model, token usage, cost, and stop reason.
type MessageMeta struct {
	ResponseID       string  `json:"responseId,omitempty"`
	Model            string  `json:"model,omitempty"`
	InputTokens      int64   `json:"inputTokens,omitempty"`
	OutputTokens     int64   `json:"outputTokens,omitempty"`
	CacheReadTokens  int64   `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64   `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  int64   `json:"reasoningTokens,omitempty"`
	CostUSD          float64 `json:"costUsd,omitempty"`
	StopReason       string  `json:"stopReason,omitempty"`
}

// SessionMessage describes a single conversation message in a session.
type SessionMessage struct {
	ID        string         `json:"id,omitempty"`
	TurnID    string         `json:"turnId,omitempty"`
	Role      string         `json:"role"`
	Timestamp int64          `json:"timestamp,omitempty"`
	Injected  bool           `json:"injected,omitempty"`
	Blocks    []SessionBlock `json:"blocks,omitempty"`
	PlainText string         `json:"plainText,omitempty"`
	Meta      *MessageMeta   `json:"meta,omitempty"`
}

// TurnAnchor describes a navigation anchor for a conversation turn outline.
type TurnAnchor struct {
	TurnID       string `json:"turnId"`
	MessageIndex int    `json:"messageIndex"`
	Title        string `json:"title"`
	Timestamp    int64  `json:"timestamp,omitempty"`
}

// SessionDetail describes a fully loaded session with messages and turn outline.
type SessionDetail struct {
	UsageRecords []ResponseUsage  `json:"usageRecords,omitempty"`
	Meta         SessionMeta      `json:"meta"`
	Messages     []SessionMessage `json:"messages"`
	Turns        []TurnAnchor     `json:"turns"`
}

// ResponseUsage contains one native response receipt; input includes cache and output includes reasoning.
type ResponseUsage struct {
	ResponseID       string `json:"responseId,omitempty"`
	Timestamp        int64  `json:"timestamp"`
	Model            string `json:"model,omitempty"`
	InputTokens      int64  `json:"inputTokens"`
	OutputTokens     int64  `json:"outputTokens"`
	CacheReadTokens  int64  `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64  `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  int64  `json:"reasoningTokens,omitempty"`
}

// SearchQuery defines filter and pagination parameters for querying indexed sessions.
type SearchQuery struct {
	Text       string `json:"text"`
	AgentID    string `json:"agentId"`
	EnvID      string `json:"envId"`
	EnvPrefix  string `json:"envPrefix"`
	ProjectDir string `json:"projectDir"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
}

// SearchResult pairs a matched SessionMeta with optional search relevance score.
type SearchResult struct {
	Meta      SessionMeta `json:"meta"`
	Score     float64     `json:"score,omitempty"`
	MatchKind string      `json:"matchKind,omitempty"`
}

// SessionReader defines a read-only cross-module contract for querying Agent sessions.
type SessionReader interface {
	LoadAllSessions() ([]SessionMeta, error)
	Search(q SearchQuery) ([]SearchResult, error)
	LoadDetail(meta SessionMeta) (*SessionDetail, error)
}
