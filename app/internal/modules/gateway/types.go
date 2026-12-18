package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
)

// Usage 记录单次模型调用的 Token 消耗明细
type Usage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64 `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  int64 `json:"reasoningTokens,omitempty"`
	UsageTruncated   bool  `json:"usageTruncated,omitempty"`
}

// RequestLog 记录本地代理网关单次转发的完整请求摘要
type RequestLog struct {
	ResponseID       string `json:"responseId,omitempty"`
	Timestamp        int64  `json:"timestamp"`
	AgentID          string `json:"agentId"`
	RouteMode        string `json:"routeMode"`
	SourceProtocol   string `json:"sourceProtocol"`
	TargetProtocol   string `json:"targetProtocol"`
	UpstreamID       string `json:"upstreamId"`
	UpstreamName     string `json:"upstreamName"`
	RequestModel     string `json:"requestModel"`
	UpstreamModel    string `json:"upstreamModel"`
	ResponseModel    string `json:"responseModel,omitempty"`
	ModelDowngraded  bool   `json:"modelDowngraded,omitempty"`
	SecretLeakAction string `json:"secretLeakAction,omitempty"`
	StatusCode       int    `json:"statusCode"`
	LatencyMs        int64  `json:"latencyMs"`
	InputTokens      int64  `json:"inputTokens"`
	OutputTokens     int64  `json:"outputTokens"`
	CacheReadTokens  int64  `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64  `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  int64  `json:"reasoningTokens,omitempty"`
	UsageTruncated   bool   `json:"usageTruncated,omitempty"`
	ErrorMsg         string `json:"errorMsg,omitempty"`
}

// Stats 汇总代理网关运行状态与累计流量统计
type Stats struct {
	Running                  bool   `json:"running"`
	ListenAddr               string `json:"listenAddr"`
	TotalRequests            int64  `json:"totalRequests"`
	SuccessRequests          int64  `json:"successRequests"`
	FailedRequests           int64  `json:"failedRequests"`
	TotalInputTokens         int64  `json:"totalInputTokens"`
	TotalOutputTokens        int64  `json:"totalOutputTokens"`
	TotalCacheReadTokens     int64  `json:"totalCacheReadTokens,omitempty"`
	TotalCacheWriteTokens    int64  `json:"totalCacheWriteTokens,omitempty"`
	TotalReasoningTokens     int64  `json:"totalReasoningTokens,omitempty"`
	FailoverCount            int64  `json:"failoverCount"`
	SSEUsageTruncatedStreams int64  `json:"sseUsageTruncatedStreams,omitempty"`
	UptimeSec                int64  `json:"uptimeSec"`
}

// UpstreamHealth 描述单条上游通道当前的健康状态与熔断信息
type UpstreamHealth struct {
	UpstreamID          string          `json:"upstreamId"`
	UpstreamName        string          `json:"upstreamName"`
	Protocol            appcfg.Protocol `json:"protocol"`
	Healthy             bool            `json:"healthy"`
	ConsecutiveFailures int             `json:"consecutiveFailures"`
	OpenUntil           time.Time       `json:"openUntil,omitempty"`
	LastError           string          `json:"lastError,omitempty"`
	LastLatencyMs       int64           `json:"lastLatencyMs"`
}

// CapturedBodyRecord 记录开启 LogBodies 时捕获的脱敏请求/响应体调试样本
type CapturedBodyRecord struct {
	ID           string `json:"id"`
	Timestamp    int64  `json:"timestamp"`
	Method       string `json:"method"`
	Path         string `json:"path"`
	AgentID      string `json:"agentId,omitempty"`
	UpstreamID   string `json:"upstreamId,omitempty"`
	UpstreamName string `json:"upstreamName,omitempty"`
	RequestModel string `json:"requestModel,omitempty"`
	StatusCode   int    `json:"statusCode"`
	LatencyMs    int64  `json:"latencyMs"`
	RequestBody  string `json:"requestBody"`
	ResponseBody string `json:"responseBody"`
	Truncated    bool   `json:"truncated,omitempty"`
}

// GeminiModelInfo 描述 Gemini /v1beta/models 响应中的单个模型对象
type GeminiModelInfo struct {
	Name                       string   `json:"name"`
	DisplayName                string   `json:"displayName,omitempty"`
	SupportedGenerationMethods []string `json:"supportedGenerationMethods,omitempty"`
}

// GeminiModelsListResponse 描述 Gemini 兼容的 /v1beta/models 列表响应
type GeminiModelsListResponse struct {
	Models []GeminiModelInfo `json:"models"`
}

const (
	// anthropicBillingHeaderPrefix 为 Claude Code 系统提示词首行计费标识前缀
	anthropicBillingHeaderPrefix = "x-anthropic-billing-header:"
	// responsesMinMaxOutputTokens 为 OpenAI Responses API 强制要求的最小输出上限
	responsesMinMaxOutputTokens int64 = 16
	// defaultAnthropicVersion 为 Anthropic Messages API 默认协议版本
	defaultAnthropicVersion = "2023-06-01"
)

var synthIDCounter atomic.Uint64

// nextSynthID 生成单调递增的合成对象 ID，避免跨协议转换时缺失主键
func nextSynthID(prefix string) string {
	seq := synthIDCounter.Add(1)
	return fmt.Sprintf("%s_%d_%d", prefix, time.Now().UnixMilli(), seq)
}

// decodeJSONMap 使用 json.Number 解析对象，避免整数精度丢失
func decodeJSONMap(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		return map[string]any{}, nil
	}
	return out, nil
}

// asString 安全提取字符串值
func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// asBool 安全提取布尔值
func asBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

// asMap 安全提取 JSON 对象映射
func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

// asSlice 安全提取 JSON 数组
func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

// asInt64 安全提取整数值，兼容 json.Number、float64 与整型
func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil {
			return int64(f), true
		}
		return 0, false
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return i, true
		}
		return 0, false
	default:
		return 0, false
	}
}

// stripLeadingBillingHeader 仅剥离系统提示词首行 x-anthropic-billing-header 及其紧随空行
func stripLeadingBillingHeader(text string) string {
	if !strings.HasPrefix(text, anthropicBillingHeaderPrefix) {
		return text
	}
	idx := strings.IndexAny(text, "\r\n")
	if idx < 0 {
		return ""
	}
	restStart := idx + 1
	if text[idx] == '\r' && restStart < len(text) && text[restStart] == '\n' {
		restStart++
	}
	rest := text[restStart:]
	switch {
	case strings.HasPrefix(rest, "\r\n"):
		return rest[2:]
	case strings.HasPrefix(rest, "\n"):
		return rest[1:]
	case strings.HasPrefix(rest, "\r"):
		return rest[1:]
	default:
		return rest
	}
}

// extractAnthropicSystemText 提取并合并 Anthropic system 字段，出站前自动剥离首行计费标识
func extractAnthropicSystemText(raw any) string {
	if raw == nil {
		return ""
	}
	if s, ok := raw.(string); ok {
		return stripLeadingBillingHeader(s)
	}
	arr := asSlice(raw)
	if len(arr) == 0 {
		return ""
	}
	parts := make([]string, 0, len(arr))
	for _, item := range arr {
		m := asMap(item)
		if m == nil {
			continue
		}
		text := asString(m["text"])
		if len(parts) == 0 {
			text = stripLeadingBillingHeader(text)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// baseModelName 剥离厂商前缀并转为小写，便于识别模型家族
func baseModelName(model string) string {
	m := strings.TrimSpace(model)
	if idx := strings.LastIndex(m, "/"); idx >= 0 {
		m = m[idx+1:]
	}
	return strings.ToLower(m)
}

// isOpenAIOSeries 判断是否为 OpenAI o1/o3/o4 等推理系列模型
func isOpenAIOSeries(model string) bool {
	name := baseModelName(model)
	return len(name) > 1 && name[0] == 'o' && name[1] >= '0' && name[1] <= '9'
}

// isOpenAIGPT5OrLater 判断是否为 OpenAI GPT-5 及更高主版本模型
func isOpenAIGPT5OrLater(model string) bool {
	name := baseModelName(model)
	if !strings.HasPrefix(name, "gpt-") || len(name) < 5 {
		return false
	}
	return name[4] >= '5' && name[4] <= '9'
}

// usesMaxCompletionTokens 判断 Chat Completions 模型是否必须使用 max_completion_tokens
func usesMaxCompletionTokens(model string) bool {
	return isOpenAIOSeries(model) || isOpenAIGPT5OrLater(model)
}

// supportsReasoningEffort 判断目标模型是否支持 reasoning_effort / reasoning.effort 参数
func supportsReasoningEffort(model string, isGrok bool) bool {
	name := baseModelName(model)
	if isOpenAIOSeries(name) || isOpenAIGPT5OrLater(name) {
		return true
	}
	if strings.HasPrefix(name, "grok-4") || strings.HasPrefix(name, "grok-build-") || strings.HasPrefix(name, "grok-3-mini") {
		return true
	}
	if isGrok && !strings.HasPrefix(name, "grok-2") {
		return true
	}
	return false
}

// resolveReasoningEffort 将 Anthropic thinking 或 output_config.effort 映射为标准推理档位
func resolveReasoningEffort(req map[string]any) string {
	thinking := asMap(req["thinking"])
	thinkingType := asString(thinking["type"])
	if thinkingType == "disabled" {
		return ""
	}
	if outCfg := asMap(req["output_config"]); outCfg != nil {
		switch strings.ToLower(strings.TrimSpace(asString(outCfg["effort"]))) {
		case "low":
			return "low"
		case "medium":
			return "medium"
		case "high":
			return "high"
		case "xhigh":
			return "xhigh"
		case "max":
			return "high"
		}
	}
	switch thinkingType {
	case "adaptive":
		return "high"
	case "enabled":
		budget, ok := asInt64(thinking["budget_tokens"])
		if !ok {
			return "high"
		}
		if budget < 4000 {
			return "low"
		}
		if budget < 16000 {
			return "medium"
		}
		return "high"
	default:
		return ""
	}
}

// extractToolResultText 将 Anthropic tool_result 内容扁平化为文本字符串
func extractToolResultText(content any) string {
	if content == nil {
		return ""
	}
	if s, ok := content.(string); ok {
		return s
	}
	if arr := asSlice(content); arr != nil {
		parts := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				if s != "" {
					parts = append(parts, s)
				}
				continue
			}
			m := asMap(item)
			if m == nil {
				continue
			}
			switch asString(m["type"]) {
			case "text", "input_text", "output_text":
				if t := asString(m["text"]); t != "" {
					parts = append(parts, t)
				}
			default:
				if raw, err := json.Marshal(m); err == nil {
					parts = append(parts, string(raw))
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	if raw, err := json.Marshal(content); err == nil {
		return string(raw)
	}
	return ""
}

// parseJSONArguments 将工具参数字符串解析为 JSON 对象，异常时兜底为空对象
func parseJSONArguments(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}
	}
	if obj, err := decodeJSONMap([]byte(trimmed)); err == nil {
		return obj
	}
	return map[string]any{"_raw": raw}
}

// marshalArgumentsJSON 将工具入参序列化为紧凑 JSON 字符串
func marshalArgumentsJSON(v any) string {
	if v == nil {
		return "{}"
	}
	if s, ok := v.(string); ok {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return "{}"
		}
		return trimmed
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

// sseEvent 表示一条解析完成的 SSE 事件
type sseEvent struct {
	Event string
	Data  string
}

// errStopSSERead 用于回调在收到终结事件（如 response.completed）后立即结束 SSE 读取，避免阻塞等待上游 EOF 或受后续断连影响。
var errStopSSERead = errors.New("stop SSE read")

// readSSEStream 使用无行长上限的流式读取解析 SSE 事件，兼容 LF 与 CRLF
func readSSEStream(r io.Reader, onEvent func(ev sseEvent) error) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var curEvent string
	var dataLines []string

	flush := func() error {
		if curEvent == "" && len(dataLines) == 0 {
			return nil
		}
		ev := sseEvent{
			Event: curEvent,
			Data:  strings.Join(dataLines, "\n"),
		}
		curEvent = ""
		dataLines = dataLines[:0]
		return onEvent(ev)
	}

	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if ferr := flush(); ferr != nil {
					if errors.Is(ferr, errStopSSERead) {
						return nil
					}
					return ferr
				}
			} else if strings.HasPrefix(line, ":") {
				// 忽略 SSE 心跳与注释行
			} else if strings.HasPrefix(line, "event:") {
				curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				data := strings.TrimPrefix(line, "data:")
				if strings.HasPrefix(data, " ") {
					data = data[1:]
				}
				dataLines = append(dataLines, data)
			}
		}
		if err != nil {
			if err == io.EOF {
				if ferr := flush(); ferr != nil && !errors.Is(ferr, errStopSSERead) {
					return ferr
				}
				return nil
			}
			return err
		}
	}
}

// writeSSEEvent 向响应流写入标准 SSE 事件并立即刷新缓冲
func writeSSEEvent(w io.Writer, flusher http.Flusher, event string, payload any) error {
	if rewriter, ok := w.(interface{ rewriteToolCalls(any) error }); ok {
		if err := rewriter.rewriteToolCalls(payload); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if event != "" {
		buf.WriteString("event: ")
		buf.WriteString(event)
		buf.WriteByte('\n')
	}
	buf.WriteString("data: ")
	buf.Write(raw)
	buf.WriteString("\n\n")
	if _, err := w.Write(buf.Bytes()); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

// buildAnthropicUsageMap 将统一 Usage 转换为 Anthropic usage JSON 结构
func buildAnthropicUsageMap(u Usage) map[string]any {
	inputTokens := u.InputTokens - u.CacheReadTokens - u.CacheWriteTokens
	if inputTokens < 0 {
		inputTokens = 0
	}
	out := map[string]any{
		"input_tokens":  inputTokens,
		"output_tokens": u.OutputTokens,
	}
	if u.CacheReadTokens > 0 {
		out["cache_read_input_tokens"] = u.CacheReadTokens
	}
	if u.CacheWriteTokens > 0 {
		out["cache_creation_input_tokens"] = u.CacheWriteTokens
	}
	return out
}

// isAnthropicServerToolType 判断 Anthropic tool 定义是否为服务端内置工具（如 web_search_20250305、bash_20250124 等）。
func isAnthropicServerToolType(toolType string) bool {
	tt := strings.ToLower(strings.TrimSpace(toolType))
	return tt != "" && tt != "custom" && tt != "function"
}

var errForcedToolUnavailable = errors.New("forced tool cannot be safely mapped to the upstream protocol")

func validateForcedFunction(req map[string]any) error {
	choice := asMap(req["tool_choice"])
	if !isForcedAnthropicToolChoice(choice) {
		return nil
	}
	for _, raw := range asSlice(req["tools"]) {
		tool := asMap(raw)
		name := asString(tool["name"])
		if name != "" && !isAnthropicServerToolType(asString(tool["type"])) && (choice["type"] == "any" || name == asString(choice["name"])) {
			return nil
		}
	}
	return errForcedToolUnavailable
}

// isForcedAnthropicToolChoice 判断 Anthropic tool_choice 是否强制要求模型调用工具（与 thinking: enabled 冲突）。
func isForcedAnthropicToolChoice(tc any) bool {
	m := asMap(tc)
	if m == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(asString(m["type"]))) {
	case "any", "tool":
		return true
	default:
		return false
	}
}

// buildResponsesUsageMap 将统一 Usage 转换为 OpenAI Responses usage JSON 结构
func buildResponsesUsageMap(u Usage) map[string]any {
	out := map[string]any{
		"input_tokens":  u.InputTokens,
		"output_tokens": u.OutputTokens,
		"total_tokens":  u.InputTokens + u.OutputTokens,
		"input_tokens_details": map[string]any{
			"cached_tokens": u.CacheReadTokens,
		},
		"output_tokens_details": map[string]any{
			"reasoning_tokens": u.ReasoningTokens,
		},
	}
	return out
}
