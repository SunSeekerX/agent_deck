package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// AnthropicBillingHeaderPrefix 为 Claude Code 系统提示词首行计费标识前缀。
	AnthropicBillingHeaderPrefix = "x-anthropic-billing-header:"
	// ResponsesMinMaxOutputTokens 为 OpenAI Responses API 强制要求的最小输出上限。
	ResponsesMinMaxOutputTokens int64 = 16
	// DefaultAnthropicVersion 为 Anthropic Messages API 默认版本头。
	DefaultAnthropicVersion = "2023-06-01"
)

var synthIDCounter atomic.Uint64

// NextSynthID 生成单调递增的合成对象 ID。
func NextSynthID(prefix string) string {
	seq := synthIDCounter.Add(1)
	return fmt.Sprintf("%s_%d_%d", prefix, time.Now().UnixMilli(), seq)
}

// DecodeJSONMap 使用 json.Number 解析 JSON 对象，避免大整数精度丢失。
func DecodeJSONMap(data []byte) (map[string]any, error) {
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

// DecodeRawMap 将顶层 JSON 对象解码为保留原始字节的键值映射。
func DecodeRawMap(data []byte) (map[string]json.RawMessage, error) {
	var out map[string]json.RawMessage
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return map[string]json.RawMessage{}, nil
	}
	return out, nil
}

// PatchModelInBody 在同协议透传路径中按需替换顶层 model 字段，其余字段保持原始 JSON 字节无损。
func PatchModelInBody(body []byte, reqModel, targetModel string) []byte {
	if len(body) == 0 || targetModel == "" || targetModel == reqModel {
		return body
	}
	rawMap, err := DecodeRawMap(body)
	if err != nil {
		return body
	}
	modelBytes, err := json.Marshal(targetModel)
	if err != nil {
		return body
	}
	rawMap["model"] = modelBytes
	patched, err := json.Marshal(rawMap)
	if err != nil {
		return body
	}
	return patched
}

// ExtractRawExtras 从顶层原始 JSON 映射中收集所有不在 known 集合内的扩展字段。
func ExtractRawExtras(rawMap map[string]json.RawMessage, known ...string) map[string]json.RawMessage {
	if len(rawMap) == 0 {
		return nil
	}
	knownSet := make(map[string]struct{}, len(known))
	for _, k := range known {
		knownSet[k] = struct{}{}
	}
	var extras map[string]json.RawMessage
	for k, v := range rawMap {
		if _, ok := knownSet[k]; ok {
			continue
		}
		if extras == nil {
			extras = make(map[string]json.RawMessage)
		}
		copied := make([]byte, len(v))
		copy(copied, v)
		extras[k] = copied
	}
	return extras
}

// MergeRawExtras 将保留的未知字段合并到目标 JSON 对象，跳过由编码器显式接管的键。
func MergeRawExtras(dst map[string]any, extras map[string]json.RawMessage, skip ...string) {
	if len(extras) == 0 || dst == nil {
		return
	}
	skipSet := make(map[string]struct{}, len(skip))
	for _, k := range skip {
		skipSet[k] = struct{}{}
	}
	for k, raw := range extras {
		if _, blocked := skipSet[k]; blocked || len(raw) == 0 {
			continue
		}
		if _, exists := dst[k]; exists {
			continue
		}
		copied := make([]byte, len(raw))
		copy(copied, raw)
		dst[k] = json.RawMessage(copied)
	}
}

// AsString 安全提取字符串值。
func AsString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// AsBool 安全提取布尔值。
func AsBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

// AsMap 安全提取 JSON 对象映射。
func AsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

// AsMapOrEmpty 确保返回非空 JSON 对象映射。
func AsMapOrEmpty(v any) map[string]any {
	if m := AsMap(v); m != nil {
		return m
	}
	return map[string]any{}
}

// AsSlice 安全提取 JSON 数组。
func AsSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

// AsInt64 安全提取整数值，兼容 json.Number、float64、整型与数字字符串。
func AsInt64(v any) (int64, bool) {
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

// AsFloat64 安全提取浮点数值。
func AsFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f, true
		}
		return 0, false
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return f, true
		}
		return 0, false
	default:
		return 0, false
	}
}

// ParseJSONArguments 将工具参数字符串解析为 JSON 对象，失败时兜底包装为 {"_raw": raw}。
func ParseJSONArguments(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}
	}
	if obj, err := DecodeJSONMap([]byte(trimmed)); err == nil {
		return obj
	}
	return map[string]any{"_raw": raw}
}

// MarshalArgumentsJSON 将工具参数序列化为紧凑 JSON 字符串。
func MarshalArgumentsJSON(v any) string {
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

// StripLeadingBillingHeader 剥离系统提示词首行 x-anthropic-billing-header 及紧随空行。
func StripLeadingBillingHeader(text string) string {
	if !strings.HasPrefix(text, AnthropicBillingHeaderPrefix) {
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

// SystemBlocksText 合并系统提示块为纯文本，跨协议出站时可选剥离首行计费标识。
func SystemBlocksText(blocks []SystemBlock, stripBilling bool) string {
	if len(blocks) == 0 {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		text := b.Text
		if stripBilling && len(parts) == 0 {
			text = StripLeadingBillingHeader(text)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// ExtractToolResultText 将工具结果内容扁平化为纯文本。
func ExtractToolResultText(content any) string {
	if content == nil {
		return ""
	}
	if s, ok := content.(string); ok {
		return s
	}
	if arr := AsSlice(content); arr != nil {
		parts := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				if s != "" {
					parts = append(parts, s)
				}
				continue
			}
			m := AsMap(item)
			if m == nil {
				continue
			}
			switch AsString(m["type"]) {
			case "text", "input_text", "output_text":
				if t := AsString(m["text"]); t != "" {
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

// ParseDataURI 解析 data:<mime>;base64,<data> 格式 URI。
func ParseDataURI(u string) (mediaType, data string, ok bool) {
	if !strings.HasPrefix(u, "data:") {
		return "", "", false
	}
	comma := strings.IndexByte(u, ',')
	if comma <= 5 {
		return "", "", false
	}
	meta := u[5:comma]
	mt := strings.TrimSuffix(meta, ";base64")
	if mt == "" {
		mt = "image/png"
	}
	return mt, u[comma+1:], true
}

// BaseModelName 剥离厂商路径前缀并规范化为小写模型名。
func BaseModelName(model string) string {
	m := strings.TrimSpace(model)
	if idx := strings.LastIndex(m, "/"); idx >= 0 {
		m = m[idx+1:]
	}
	return strings.ToLower(m)
}

// IsOpenAIOSeries 判断是否为 OpenAI o1/o3/o4 等推理系列模型。
func IsOpenAIOSeries(model string) bool {
	name := BaseModelName(model)
	return len(name) > 1 && name[0] == 'o' && name[1] >= '0' && name[1] <= '9'
}

// IsOpenAIGPT5OrLater 判断是否为 OpenAI GPT-5 及更高主版本模型。
func IsOpenAIGPT5OrLater(model string) bool {
	name := BaseModelName(model)
	if !strings.HasPrefix(name, "gpt-") || len(name) < 5 {
		return false
	}
	return name[4] >= '5' && name[4] <= '9'
}

// UsesMaxCompletionTokens 判断 Chat Completions 模型是否必须使用 max_completion_tokens。
func UsesMaxCompletionTokens(model string) bool {
	return IsOpenAIOSeries(model) || IsOpenAIGPT5OrLater(model)
}

// SupportsReasoningEffort 判断目标模型是否支持 reasoning_effort / reasoning.effort 参数。
func SupportsReasoningEffort(model string, isGrok bool) bool {
	name := BaseModelName(model)
	if IsOpenAIOSeries(name) || IsOpenAIGPT5OrLater(name) {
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

// ResolveReasoningEffort 将 Canonical ReasoningConfig 归一为标准推理档位字符串。
func ResolveReasoningEffort(cfg *ReasoningConfig) string {
	if cfg == nil {
		return ""
	}
	if cfg.Enabled != nil && !*cfg.Enabled {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Effort)) {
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
	if cfg.Adaptive {
		return "high"
	}
	if cfg.Enabled != nil && *cfg.Enabled {
		if cfg.BudgetTokens <= 0 {
			return "high"
		}
		if cfg.BudgetTokens < 4000 {
			return "low"
		}
		if cfg.BudgetTokens < 16000 {
			return "medium"
		}
		return "high"
	}
	return ""
}

// ReasoningBudgetFromEffort 将标准推理档位转换为保守的思考 Token 预算。
func ReasoningBudgetFromEffort(effort string) int64 {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high", "xhigh", "max":
		return 16384
	default:
		return 0
	}
}

// BuildCustomToolSchema 将 Codex 自由格式 custom 工具包装为标准 JSON Schema 函数描述。
func BuildCustomToolSchema(t ToolDef) (desc string, schema map[string]any) {
	desc = strings.TrimSpace(t.Description)
	if len(t.Format) > 0 {
		if def := strings.TrimSpace(AsString(t.Format["definition"])); def != "" {
			if desc != "" {
				desc += "\n\nFormat grammar:\n" + def
			} else {
				desc = "Format grammar:\n" + def
			}
		}
	}
	schema = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"input": map[string]any{
				"type":        "string",
				"description": "Raw text input for the custom tool.",
			},
		},
		"required": []string{"input"},
	}
	return desc, schema
}

// SanitizeGrokResponsesBody 清理 xAI Grok Responses 严格反序列化器拒绝的私有或版本不兼容字段。
func SanitizeGrokResponsesBody(body map[string]any) {
	if body == nil {
		return
	}
	delete(body, "prompt_cache_retention")
	delete(body, "safety_identifier")
	if strings.HasPrefix(BaseModelName(AsString(body["model"])), "grok-4.5") {
		delete(body, "presence_penalty")
		delete(body, "frequency_penalty")
		delete(body, "stop")
	}
	if inc := AsSlice(body["include"]); len(inc) > 0 {
		filtered := make([]any, 0, len(inc))
		for _, v := range inc {
			if AsString(v) == "output.encrypted_content" {
				continue
			}
			filtered = append(filtered, v)
		}
		if len(filtered) == 0 {
			delete(body, "include")
		} else {
			body["include"] = filtered
		}
	}
	if inputs := AsSlice(body["input"]); len(inputs) > 0 {
		for _, raw := range inputs {
			item := AsMap(raw)
			if item == nil {
				continue
			}
			if AsString(item["type"]) == "reasoning" {
				if val, exists := item["content"]; exists && val == nil {
					delete(item, "content")
				}
			}
		}
	}
	removeFieldRecursive(body, "external_web_access")
}

func removeFieldRecursive(v any, key string) {
	switch node := v.(type) {
	case map[string]any:
		delete(node, key)
		for _, child := range node {
			removeFieldRecursive(child, key)
		}
	case []any:
		for _, child := range node {
			removeFieldRecursive(child, key)
		}
	}
}
