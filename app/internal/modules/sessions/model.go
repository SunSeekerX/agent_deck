package sessions

import "agent_deck/internal/core/model"

// BlockType 描述会话消息中内容块的统一语义类别
type BlockType = model.BlockType

const (
	BlockText       = model.BlockText
	BlockThinking   = model.BlockThinking
	BlockToolCall   = model.BlockToolCall
	BlockToolResult = model.BlockToolResult
	BlockDiff       = model.BlockDiff
	BlockEvent      = model.BlockEvent
)

// ToolKind 描述工具调用归一化后的操作类别
type ToolKind = model.ToolKind

const (
	ToolShell  = model.ToolShell
	ToolRead   = model.ToolRead
	ToolWrite  = model.ToolWrite
	ToolEdit   = model.ToolEdit
	ToolSearch = model.ToolSearch
	ToolWeb    = model.ToolWeb
	ToolMCP    = model.ToolMCP
	ToolAgent  = model.ToolAgent
	ToolOther  = model.ToolOther
)

// SessionEndStatus 常量别名，保持域内使用清晰统一
const (
	SessionStatusUnknown      = model.SessionStatusUnknown
	SessionStatusCompleted    = model.SessionStatusCompleted
	SessionStatusWaitingReply = model.SessionStatusWaitingReply
	SessionStatusToolPending  = model.SessionStatusToolPending
	SessionStatusInterrupted  = model.SessionStatusInterrupted
	SessionStatusError        = model.SessionStatusError
	SessionStatusMaxTokens    = model.SessionStatusMaxTokens

	CurrentSessionMetaVersion = model.CurrentSessionMetaVersion
)

// SessionMeta 描述单条会话的列表元信息与来源定位
type SessionMeta = model.SessionMeta

// DiffSummary 描述文件改动统计与差异预览
type DiffSummary = model.DiffSummary

// SessionBlock 描述消息内单个结构化展示块
type SessionBlock = model.SessionBlock

// MessageMeta 描述单条回复的模型、Token 用量与停止原因
type MessageMeta = model.MessageMeta

// SessionMessage 描述会话中的单条对话消息
type SessionMessage = model.SessionMessage

// TurnAnchor 描述对话大纲中的单轮导航锚点
type TurnAnchor = model.TurnAnchor

// SessionDetail 描述完整加载后的会话详情与轮次大纲
type SessionDetail = model.SessionDetail

// SearchQuery 描述会话索引查询过滤条件
type SearchQuery = model.SearchQuery

// GatewayLogRow 描述本地代理网关的单条请求流水记录
type GatewayLogRow = model.GatewayLogRow

// GatewayStatsSummary 描述代理网关请求统计汇总（含 DuckDB 2.0 分位延迟）
type GatewayStatsSummary = model.GatewayStatsSummary
