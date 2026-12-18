package ir

import (
	"encoding/json"
	"net/http"
	"net/url"

	"agent_deck/internal/core/config"
)

// ProtocolID 标识已注册的模型线协议，与 appcfg.Protocol 保持完全对齐。
type ProtocolID string

const (
	GeminiTextSignature    = "gem_text:"
	GeminiPartSignature    = "gem_part:"
	GeminiThoughtSignature = "gem_thought:"
)

type ResponseIdentityCodec interface {
	ResponseIdentityPaths() [][]string
}

const (
	ProtocolAnthropicMessages ProtocolID = ProtocolID(appcfg.ProtocolAnthropicMessages)
	ProtocolOpenAIResponses   ProtocolID = ProtocolID(appcfg.ProtocolOpenAIResponses)
	ProtocolOpenAIChat        ProtocolID = ProtocolID(appcfg.ProtocolOpenAIChat)
	ProtocolGrokResponses     ProtocolID = ProtocolID(appcfg.ProtocolGrokResponses)
	ProtocolGemini            ProtocolID = ProtocolID(appcfg.ProtocolGemini)
	ProtocolKiroEventStream   ProtocolID = "kiro_eventstream"
)

// ProtocolFamily 标识共享相同原生线协议语义的协议家族（同族允许 Fast-Path 透传）。
type ProtocolFamily string

const (
	FamilyAnthropic  ProtocolFamily = "anthropic"
	FamilyResponses  ProtocolFamily = "responses"
	FamilyOpenAIChat ProtocolFamily = "openai_chat"
	FamilyGemini     ProtocolFamily = "gemini"
	FamilyKiro       ProtocolFamily = "kiro"
)

// BlockKind 区分 CanonicalMessage 内部的内容块语义类型。
type BlockKind string

const (
	BlockText       BlockKind = "text"
	BlockThinking   BlockKind = "thinking"
	BlockImage      BlockKind = "image"
	BlockDocument   BlockKind = "document"
	BlockToolUse    BlockKind = "tool_use"
	BlockToolResult BlockKind = "tool_result"
	BlockCustomTool BlockKind = "custom_tool"
	BlockRaw        BlockKind = "raw"
)

// SystemBlock 表示带可选缓存控制与原始扩展的系统提示块。
type SystemBlock struct {
	Text         string                     `json:"text"`
	CacheControl map[string]any             `json:"cache_control,omitempty"`
	RawExtras    map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// ContentBlock 表示无损承载各官方协议内容语义的规范内容块。
type ContentBlock struct {
	Kind BlockKind `json:"kind"`

	Text             string `json:"text,omitempty"`
	Thinking         string `json:"thinking,omitempty"`
	ThoughtSignature string `json:"thought_signature,omitempty"`

	SourceType string `json:"source_type,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	Data       string `json:"data,omitempty"`
	URL        string `json:"url,omitempty"`
	Filename   string `json:"filename,omitempty"`

	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolName   string         `json:"tool_name,omitempty"`
	ToolInput  map[string]any `json:"tool_input,omitempty"`
	RawInput   string         `json:"raw_input,omitempty"`
	ToolOutput string         `json:"tool_output,omitempty"`
	IsError    bool           `json:"is_error,omitempty"`
	IsCustom   bool           `json:"is_custom,omitempty"`

	CacheControl map[string]any             `json:"cache_control,omitempty"`
	RawBlock     json.RawMessage            `json:"raw_block,omitempty"`
	RawExtras    map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// CanonicalMessage 表示对话中的单条消息及其结构化内容块序列。
type CanonicalMessage struct {
	Role      string                     `json:"role"`
	Blocks    []ContentBlock             `json:"blocks,omitempty"`
	RawExtras map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// ToolDef 表示标准化工具声明，同时兼容 function 与 Codex custom 自由格式工具。
type ToolDef struct {
	Kind         string                     `json:"kind,omitempty"`
	Name         string                     `json:"name"`
	Description  string                     `json:"description,omitempty"`
	InputSchema  map[string]any             `json:"input_schema,omitempty"`
	Format       map[string]any             `json:"format,omitempty"`
	CacheControl map[string]any             `json:"cache_control,omitempty"`
	RawExtras    map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// ToolChoice 表示工具调用选择策略。
type ToolChoice struct {
	Mode      string                     `json:"mode,omitempty"`
	ToolName  string                     `json:"tool_name,omitempty"`
	ToolKind  string                     `json:"tool_kind,omitempty"`
	RawExtras map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// ReasoningConfig 统一描述各厂商的思考/推理控制参数。
type ReasoningConfig struct {
	Enabled         *bool                      `json:"enabled,omitempty"`
	Adaptive        bool                       `json:"adaptive,omitempty"`
	Effort          string                     `json:"effort,omitempty"`
	BudgetTokens    int64                      `json:"budget_tokens,omitempty"`
	IncludeThoughts bool                       `json:"include_thoughts,omitempty"`
	RawExtras       map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// CanonicalRequest 为星型协议中枢的规范请求表示，保留完整官方语义与未知字段。
type CanonicalRequest struct {
	SourceProtocol     ProtocolID                 `json:"source_protocol,omitempty"`
	Model              string                     `json:"model"`
	SystemBlocks       []SystemBlock              `json:"system_blocks,omitempty"`
	Messages           []CanonicalMessage         `json:"messages,omitempty"`
	MaxTokens          int64                      `json:"max_tokens,omitempty"`
	Temperature        *float64                   `json:"temperature,omitempty"`
	TopP               *float64                   `json:"top_p,omitempty"`
	TopK               *int64                     `json:"top_k,omitempty"`
	StopSequences      []string                   `json:"stop_sequences,omitempty"`
	Stream             bool                       `json:"stream,omitempty"`
	Tools              []ToolDef                  `json:"tools,omitempty"`
	ToolChoice         *ToolChoice                `json:"tool_choice,omitempty"`
	Reasoning          *ReasoningConfig           `json:"reasoning,omitempty"`
	PreviousResponseID string                     `json:"previous_response_id,omitempty"`
	RawExtras          map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// Usage 记录单次模型调用的完整 Token 统计明细。
type Usage struct {
	InputTokens       int64 `json:"input_tokens"`
	OutputTokens      int64 `json:"output_tokens"`
	CacheReadTokens   int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens  int64 `json:"cache_write_tokens,omitempty"`
	ReasoningTokens   int64 `json:"reasoning_tokens,omitempty"`
	EstimatedOutput   bool  `json:"-"`
	StreamTotalTokens int64 `json:"-"`
	ToolPromptTokens  int64 `json:"-"` // Gemini toolUsePromptTokenCount 独立分桶，保障乱序与重复快照合并幂等
}

// CanonicalResponse 表示非流式响应的规范表示。
type CanonicalResponse struct {
	// Unfinished prevents a partial provider response from authorizing a downstream action.
	Unfinished bool                       `json:"-"`
	ID         string                     `json:"id"`
	Model      string                     `json:"model"`
	Role       string                     `json:"role,omitempty"`
	Blocks     []ContentBlock             `json:"blocks,omitempty"`
	StopReason string                     `json:"stop_reason,omitempty"`
	Usage      Usage                      `json:"usage"`
	RawExtras  map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// StreamEventKind 区分流式规范事件的类型。
type StreamEventKind string

const (
	StreamEventStart      StreamEventKind = "start"
	StreamEventTextDelta  StreamEventKind = "text_delta"
	StreamEventThinkDelta StreamEventKind = "thinking_delta"
	StreamEventToolStart  StreamEventKind = "tool_start"
	StreamEventToolDelta  StreamEventKind = "tool_delta"
	StreamEventToolEnd    StreamEventKind = "tool_end"
	StreamEventUsage      StreamEventKind = "usage"
	StreamEventDone       StreamEventKind = "done"
	StreamEventError      StreamEventKind = "error"
)

// StreamEvent 表示流式传输过程中的单条规范事件。
type StreamEvent struct {
	Kind             StreamEventKind            `json:"kind"`
	ResponseID       string                     `json:"response_id,omitempty"`
	Model            string                     `json:"model,omitempty"`
	Index            int                        `json:"index,omitempty"`
	TextDelta        string                     `json:"text_delta,omitempty"`
	ThinkingDelta    string                     `json:"thinking_delta,omitempty"`
	ThoughtSignature string                     `json:"thought_signature,omitempty"`
	ToolCallID       string                     `json:"tool_call_id,omitempty"`
	ToolName         string                     `json:"tool_name,omitempty"`
	ToolArgsDelta    string                     `json:"tool_args_delta,omitempty"`
	StopReason       string                     `json:"stop_reason,omitempty"`
	Usage            *Usage                     `json:"usage,omitempty"`
	ErrorCode        string                     `json:"error_code,omitempty"`
	ErrorMessage     string                     `json:"error_message,omitempty"`
	RawExtras        map[string]json.RawMessage `json:"raw_extras,omitempty"`
}

// InboundMatch 描述网关入站路径命中某个协议驱动后的解析结果。
type InboundMatch struct {
	Protocol      ProtocolID
	PathModel     string
	IsStream      bool
	IsCountTokens bool
	Matched       bool
}

// UpstreamSpec 描述向目标上游发起调用所需的协议与鉴权元数据。
type UpstreamSpec struct {
	BaseURL      string
	APIKey       string
	Protocol     ProtocolID
	ExtraHeaders map[string]string
}

// Codec 定义可插拔官方协议驱动必须实现的统一契约。
type Codec interface {
	ID() ProtocolID
	Family() ProtocolFamily
	MatchInbound(method, subPath string, query url.Values) (InboundMatch, bool)
	BuildUpstreamURL(spec UpstreamSpec, targetModel string, isStream, isCountTokens bool, rawQuery string) string
	ApplyUpstreamHeaders(req *http.Request, incoming http.Header, spec UpstreamSpec, sameProto, isStream bool)
	PatchSameProtocolBody(body []byte, reqModel, targetModel string) []byte
	ExtractUsage(body []byte) Usage
	DecodeRequest(body []byte, model string, isStream bool) (*CanonicalRequest, error)
	EncodeRequest(req *CanonicalRequest, targetModel string) ([]byte, error)
}

// StreamUsageExtractor 为可选能力接口，支持在同协议 SSE 透传中增量提取 Usage。
type StreamUsageExtractor interface {
	MergeStreamUsage(data []byte, dst *Usage)
}

// ResponseCodec 为可选能力接口，支持非流式响应经 CanonicalResponse 的星型互转。
type ResponseCodec interface {
	DecodeResponse(body []byte, reqModel string) (*CanonicalResponse, error)
	EncodeResponse(resp *CanonicalResponse, reqModel string) ([]byte, error)
}

// RequestMetaExtractor 为可选能力接口，从非顶层 model 字段的协议载荷中提取模型名与流式标志。
type RequestMetaExtractor interface {
	ExtractRequestMeta(body []byte) (model string, isStream bool)
}
