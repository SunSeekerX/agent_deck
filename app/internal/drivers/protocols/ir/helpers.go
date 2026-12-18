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
	var knownSet map[string]struct{}
	if len(known) > 16 {
		knownSet = make(map[string]struct{}, len(known))
		for _, k := range known {
			knownSet[k] = struct{}{}
		}
	}
	var extras map[string]json.RawMessage
	for k, v := range rawMap {
		if knownSet != nil {
			if _, ok := knownSet[k]; ok {
				continue
			}
		} else {
			found := false
			for _, kn := range known {
				if k == kn {
					found = true
					break
				}
			}
			if found {
				continue
			}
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

// RawString extracts a JSON string value from raw JSON bytes without decoding surrounding fields.
func RawString(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) < 2 || b[0] != '"' {
		return ""
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		return s
	}
	return ""
}

// RawBool extracts a JSON boolean value from raw JSON bytes.
func RawBool(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 {
		return false
	}
	if bytes.Equal(b, []byte("true")) {
		return true
	}
	return false
}

// RawInt64 extracts an int64 value from a raw JSON number or numeric string.
func RawInt64(raw json.RawMessage) (int64, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return 0, false
	}
	var n int64
	if json.Unmarshal(b, &n) == nil {
		return n, true
	}
	var f float64
	if json.Unmarshal(b, &f) == nil {
		return int64(f), true
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		if i, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

// RawFloat64 extracts a float64 value from a raw JSON number or numeric string.
func RawFloat64(raw json.RawMessage) (float64, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return 0, false
	}
	var f float64
	if json.Unmarshal(b, &f) == nil {
		return f, true
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

// RawMap decodes a raw JSON object into map[string]any using json.Number (nil if absent or not an object).
func RawMap(raw json.RawMessage) map[string]any {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' {
		return nil
	}
	m, err := DecodeJSONMap(b)
	if err != nil {
		return nil
	}
	return m
}

// RawMapOrEmpty decodes a raw JSON object into map[string]any, returning an empty map if absent or non-object.
func RawMapOrEmpty(raw json.RawMessage) map[string]any {
	if m := RawMap(raw); m != nil {
		return m
	}
	return map[string]any{}
}

// RawSlice splits a raw JSON array into element RawMessage slices.
func RawSlice(raw json.RawMessage) []json.RawMessage {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '[' {
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal(b, &items) != nil {
		return nil
	}
	return items
}

// RawStringSlice decodes a raw JSON array of strings, skipping empty or non-string entries.
func RawStringSlice(raw json.RawMessage) []string {
	items := RawSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s := RawString(it); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// RawExtractToolResultText flattens a raw JSON tool-result content field into plain text in a single pass.
func RawExtractToolResultText(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return ""
	}
	if b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) == nil {
			return s
		}
		return ""
	}
	if b[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(b, &items) != nil {
			return ""
		}
		parts := make([]string, 0, len(items))
		for _, item := range items {
			ib := bytes.TrimSpace(item)
			if len(ib) == 0 {
				continue
			}
			if ib[0] == '"' {
				var s string
				if json.Unmarshal(ib, &s) == nil && s != "" {
					parts = append(parts, s)
				}
				continue
			}
			if ib[0] == '{' {
				var blk struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(ib, &blk) == nil {
					switch blk.Type {
					case "text", "input_text", "output_text":
						if blk.Text != "" {
							parts = append(parts, blk.Text)
						}
						continue
					}
				}
				if m, err := DecodeJSONMap(ib); err == nil {
					if compact, merr := json.Marshal(m); merr == nil {
						parts = append(parts, string(compact))
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var anyVal any
	if dec.Decode(&anyVal) == nil {
		return ExtractToolResultText(anyVal)
	}
	return ""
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
	baseModel := BaseModelName(AsString(body["model"]))
	if strings.HasPrefix(baseModel, "grok-4.5") || strings.HasPrefix(baseModel, "grok-4.6") {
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
				delete(item, "status")
				if val, exists := item["content"]; exists {
					if val == nil {
						delete(item, "content")
					} else if parts := AsSlice(val); len(parts) > 0 {
						for _, rawPart := range parts {
							if pm := AsMap(rawPart); pm != nil && AsString(pm["type"]) == "" {
								pm["type"] = "reasoning_text"
							}
						}
					}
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

var jsonUnicodeEscapePrefix = []byte(`\u`)

func hexNibbleValue(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// ContainsJSONEscapedIdent reports whether b contains any JSON \uXXXX escape sequence
// that decodes to an ASCII identifier byte ([A-Za-z0-9_-]) or a malformed \u escape.
// Standard HTML escapes emitted by encoding/json (\u003c, \u003e, \u0026) and non-ASCII
// code points (\u4e2d, etc.) return false so clean payloads remain on the zero-alloc fast path.
func ContainsJSONEscapedIdent(b []byte) bool {
	off := 0
	for off < len(b) {
		rel := bytes.Index(b[off:], jsonUnicodeEscapePrefix)
		if rel < 0 {
			return false
		}
		pos := off + rel
		if pos+6 > len(b) {
			return true
		}
		if b[pos+2] == '0' && b[pos+3] == '0' {
			hi, ok1 := hexNibbleValue(b[pos+4])
			lo, ok2 := hexNibbleValue(b[pos+5])
			if !ok1 || !ok2 {
				return true
			}
			ch := (hi << 4) | lo
			if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
				return true
			}
		} else {
			if _, ok1 := hexNibbleValue(b[pos+2]); !ok1 {
				return true
			}
			if _, ok2 := hexNibbleValue(b[pos+3]); !ok2 {
				return true
			}
			if _, ok3 := hexNibbleValue(b[pos+4]); !ok3 {
				return true
			}
			if _, ok4 := hexNibbleValue(b[pos+5]); !ok4 {
				return true
			}
		}
		off = pos + 6
	}
	return false
}

// ContainsJSONMarkerOrEscapedIdent returns true if b contains literal marker bytes
// or any JSON \uXXXX escape capable of spelling an ASCII identifier key/value.
func ContainsJSONMarkerOrEscapedIdent(b, marker []byte) bool {
	if len(marker) == 0 || bytes.Contains(b, marker) {
		return true
	}
	return ContainsJSONEscapedIdent(b)
}
