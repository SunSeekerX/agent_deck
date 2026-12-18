package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
)

const (
	toolCallIDNamespace = "gateway_tool_call_ids_v1"
	toolCallIDPrefix    = "adk_tc_"
	maxToolCallIDLength = 64
)

// ToolCallStore 保存工具 ID 的可逆映射；PutSync 必须在返回前完成持久化，不可按缓存清理。
type ToolCallStore interface {
	Get(namespace, key string) ([]byte, bool, error)
	PutSync(namespace, key string, value []byte) error
}

type toolCallIdentity struct {
	OriginalID string `json:"original_id"`
}

type toolCallIDs struct {
	store ToolCallStore
}

// SetToolCallStore 在启动网关前接入持久 KV；正在执行的请求继续使用其原有存储实例。
func (s *Server) SetToolCallStore(store ToolCallStore) {
	s.mu.Lock()
	s.toolCalls = &toolCallIDs{store: store}
	s.mu.Unlock()
}

func shortToolCallID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return toolCallIDPrefix + base64.RawURLEncoding.EncodeToString(sum[:])
}

func validToolCallID(id string) bool {
	if len(id) > maxToolCallIDLength {
		return false
	}
	for _, c := range id {
		if c != '_' && c != '-' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func (ids *toolCallIDs) shorten(id string) (string, error) {
	if id == "" || (validToolCallID(id) && !strings.Contains(id, geminiThoughtSigIDMarker)) {
		return id, nil
	}
	alias := shortToolCallID(id)
	if ids == nil || ids.store == nil {
		return "", fmt.Errorf("persistent tool-call ID storage is unavailable")
	}
	raw, found, err := ids.store.Get(toolCallIDNamespace, alias)
	if err != nil {
		return "", fmt.Errorf("read tool-call ID mapping: %w", err)
	}
	if found {
		var existing toolCallIdentity
		if err := json.Unmarshal(raw, &existing); err != nil || existing.OriginalID != id {
			return "", fmt.Errorf("invalid tool-call ID mapping for %s", alias)
		}
		return alias, nil
	}
	raw, err = json.Marshal(toolCallIdentity{OriginalID: id})
	if err != nil {
		return "", err
	}
	if err := ids.store.PutSync(toolCallIDNamespace, alias, raw); err != nil {
		return "", fmt.Errorf("persist tool-call ID mapping: %w", err)
	}
	return alias, nil
}

func (ids *toolCallIDs) restore(id string) (string, error) {
	if !strings.HasPrefix(id, toolCallIDPrefix) {
		return id, nil
	}
	if ids == nil || ids.store == nil {
		return "", fmt.Errorf("persistent tool-call ID storage is unavailable")
	}
	raw, found, err := ids.store.Get(toolCallIDNamespace, id)
	if err != nil {
		return "", fmt.Errorf("read tool-call ID mapping: %w", err)
	}
	if !found {
		return "", fmt.Errorf("tool-call ID mapping is missing for %s; Gemini history cannot be restored", id)
	}
	var identity toolCallIdentity
	if err := json.Unmarshal(raw, &identity); err != nil || identity.OriginalID == "" || shortToolCallID(identity.OriginalID) != id {
		return "", fmt.Errorf("invalid tool-call ID mapping for %s", id)
	}
	return identity.OriginalID, nil
}

// rewriteToolCallDocument 只遍历协议定义的容器，避免更改工具参数或工具结果正文中的同名字段。
func rewriteToolCallDocument(doc map[string]any, protocol appcfg.Protocol, rewrite func(string) (string, error)) error {
	_, err := rewriteToolCallDocumentTracked(doc, protocol, rewrite)
	return err
}

func rewriteToolCallDocumentTracked(doc map[string]any, protocol appcfg.Protocol, rewrite func(string) (string, error)) (bool, error) {
	mutated := false
	field := func(m map[string]any, key string) error {
		if id, ok := m[key].(string); ok && id != "" {
			next, err := rewrite(id)
			if err != nil {
				return err
			}
			if next != id {
				m[key] = next
				mutated = true
			}
		}
		return nil
	}
	anthropicBlock := func(block map[string]any) error {
		switch asString(block["type"]) {
		case "tool_use":
			if err := field(block, "id"); err != nil {
				return err
			}
			if strings.HasPrefix(asString(block["id"]), toolCallIDPrefix) {
				if _, exists := block["thought_signature"]; exists {
					delete(block, "thought_signature")
					mutated = true
				}
				if _, exists := block["thoughtSignature"]; exists {
					delete(block, "thoughtSignature")
					mutated = true
				}
			}
		case "tool_result":
			return field(block, "tool_use_id")
		}
		return nil
	}
	anthropicMessage := func(msg map[string]any) error {
		for _, raw := range asSlice(msg["content"]) {
			if err := anthropicBlock(asMap(raw)); err != nil {
				return err
			}
		}
		return nil
	}
	responseItem := func(item map[string]any) error {
		switch asString(item["type"]) {
		case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output":
			return field(item, "call_id")
		}
		return nil
	}
	chatMessage := func(msg map[string]any) error {
		if asString(msg["role"]) == "tool" {
			if err := field(msg, "tool_call_id"); err != nil {
				return err
			}
		}
		for _, raw := range asSlice(msg["tool_calls"]) {
			if err := field(asMap(raw), "id"); err != nil {
				return err
			}
		}
		return nil
	}
	switch protocol {
	case appcfg.ProtocolAnthropicMessages:
		if err := anthropicMessage(doc); err != nil {
			return mutated, err
		}
		for _, raw := range asSlice(doc["messages"]) {
			if err := anthropicMessage(asMap(raw)); err != nil {
				return mutated, err
			}
		}
		if err := anthropicMessage(asMap(doc["message"])); err != nil {
			return mutated, err
		}
		if err := anthropicBlock(asMap(doc["content_block"])); err != nil {
			return mutated, err
		}
	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		for _, key := range []string{"input", "output"} {
			for _, raw := range asSlice(doc[key]) {
				if err := responseItem(asMap(raw)); err != nil {
					return mutated, err
				}
			}
		}
		if err := responseItem(asMap(doc["item"])); err != nil {
			return mutated, err
		}
		if response := asMap(doc["response"]); response != nil {
			for _, raw := range asSlice(response["output"]) {
				if err := responseItem(asMap(raw)); err != nil {
					return mutated, err
				}
			}
		}
	case appcfg.ProtocolOpenAIChat:
		for _, raw := range asSlice(doc["messages"]) {
			if err := chatMessage(asMap(raw)); err != nil {
				return mutated, err
			}
		}
		for _, raw := range asSlice(doc["choices"]) {
			choice := asMap(raw)
			for _, key := range []string{"message", "delta"} {
				if err := chatMessage(asMap(choice[key])); err != nil {
					return mutated, err
				}
			}
		}
	}
	return mutated, nil
}

var (
	tcMarkerToolUse          = []byte("tool_use")
	tcMarkerToolResult       = []byte("tool_result")
	tcMarkerFunctionCall     = []byte("function_call")
	tcMarkerCustomToolCall   = []byte("custom_tool_call")
	tcMarkerToolCalls        = []byte("tool_calls")
	tcMarkerToolCallID       = []byte("tool_call_id")
	tcMarkerGeminiThoughtSig = []byte(geminiThoughtSigIDMarker)
	tcMarkerShortPrefix      = []byte(toolCallIDPrefix)
	tcMarkerThoughtSigSnake  = []byte("thought_signature")
	tcMarkerThoughtSigCamel  = []byte("thoughtSignature")

	tcKeyID         = []byte(`"id"`)
	tcKeyToolUseID  = []byte(`"tool_use_id"`)
	tcKeyCallID     = []byte(`"call_id"`)
	tcKeyToolCallID = []byte(`"tool_call_id"`)
)

func protocolSupportsToolCallRewrite(protocol appcfg.Protocol) bool {
	switch protocol {
	case appcfg.ProtocolAnthropicMessages,
		appcfg.ProtocolOpenAIResponses,
		appcfg.ProtocolGrokResponses,
		appcfg.ProtocolOpenAIChat:
		return true
	default:
		return false
	}
}

func bodyMayContainProtocolToolCalls(body []byte, protocol appcfg.Protocol) bool {
	if !protocolSupportsToolCallRewrite(protocol) {
		return false
	}
	if ir.ContainsJSONEscapedIdent(body) {
		return true
	}
	switch protocol {
	case appcfg.ProtocolAnthropicMessages:
		return bytes.Contains(body, tcMarkerToolUse) || bytes.Contains(body, tcMarkerToolResult)
	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		return bytes.Contains(body, tcMarkerFunctionCall) || bytes.Contains(body, tcMarkerCustomToolCall)
	case appcfg.ProtocolOpenAIChat:
		return bytes.Contains(body, tcMarkerToolCalls) || bytes.Contains(body, tcMarkerToolCallID)
	default:
		return false
	}
}

func isValidToolCallIDByte(c byte) bool {
	return c == '_' || c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// allFieldValuesAreValidToolCallIDs scans occurrences of JSON object key token `keyTok` (e.g. `"call_id"`)
// and verifies every string value assigned to it is already a valid unescaped tool-call ID (<= 64 bytes, [A-Za-z0-9_-]).
// Returns false on any invalid, escaped, overlong, or ambiguous value so the caller safely falls back to full JSON decode.
func allFieldValuesAreValidToolCallIDs(body []byte, keyTok []byte) bool {
	off := 0
	for off < len(body) {
		rel := bytes.Index(body[off:], keyTok)
		if rel < 0 {
			return true
		}
		pos := off + rel
		afterKey := pos + len(keyTok)
		off = afterKey
		// A JSON object key's opening quote is never escaped by a preceding backslash.
		if pos > 0 && body[pos-1] == '\\' {
			continue
		}
		j := afterKey
		for j < len(body) && (body[j] == ' ' || body[j] == '\t' || body[j] == '\r' || body[j] == '\n') {
			j++
		}
		if j >= len(body) || body[j] != ':' {
			continue
		}
		j++
		for j < len(body) && (body[j] == ' ' || body[j] == '\t' || body[j] == '\r' || body[j] == '\n') {
			j++
		}
		if j >= len(body) {
			return false
		}
		if body[j] != '"' {
			// Non-string JSON literals (null/bool/number/object/array) are never rewritten by field().
			switch body[j] {
			case 'n', 't', 'f', '-', '{', '[':
				continue
			default:
				if body[j] >= '0' && body[j] <= '9' {
					continue
				}
				return false
			}
		}
		// Inspect the JSON string value byte-by-byte up to maxToolCallIDLength.
		valStart := j + 1
		end := valStart
		for end < len(body) {
			c := body[end]
			if c == '"' {
				break
			}
			if end-valStart >= maxToolCallIDLength || !isValidToolCallIDByte(c) {
				return false
			}
			end++
		}
		if end >= len(body) {
			return false
		}
		off = end + 1
	}
	return true
}

func canSkipShortenRewrite(body []byte, protocol appcfg.Protocol) bool {
	if !protocolSupportsToolCallRewrite(protocol) {
		return true
	}
	if ir.ContainsJSONEscapedIdent(body) {
		return false
	}
	if !bodyMayContainProtocolToolCalls(body, protocol) {
		return true
	}
	// Any legacy Gemini thought-sig marker requires full decode + shortening.
	if bytes.Contains(body, tcMarkerGeminiThoughtSig) {
		return false
	}
	// Anthropic tool_use blocks carrying adk_tc_ IDs must strip thought_signature / thoughtSignature.
	if protocol == appcfg.ProtocolAnthropicMessages &&
		bytes.Contains(body, tcMarkerShortPrefix) &&
		(bytes.Contains(body, tcMarkerThoughtSigSnake) || bytes.Contains(body, tcMarkerThoughtSigCamel)) {
		return false
	}
	switch protocol {
	case appcfg.ProtocolAnthropicMessages:
		return allFieldValuesAreValidToolCallIDs(body, tcKeyID) &&
			allFieldValuesAreValidToolCallIDs(body, tcKeyToolUseID)
	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		return allFieldValuesAreValidToolCallIDs(body, tcKeyCallID)
	case appcfg.ProtocolOpenAIChat:
		return allFieldValuesAreValidToolCallIDs(body, tcKeyID) &&
			allFieldValuesAreValidToolCallIDs(body, tcKeyToolCallID)
	default:
		return true
	}
}

func canSkipRestoreRewrite(body []byte, protocol appcfg.Protocol) bool {
	if !protocolSupportsToolCallRewrite(protocol) {
		return true
	}
	if ir.ContainsJSONEscapedIdent(body) {
		return false
	}
	if !bytes.Contains(body, tcMarkerShortPrefix) {
		return true
	}
	return !bodyMayContainProtocolToolCalls(body, protocol)
}

func rewriteToolCallBody(body []byte, protocol appcfg.Protocol, rewrite func(string) (string, error)) ([]byte, error) {
	if len(body) == 0 || !protocolSupportsToolCallRewrite(protocol) || !bodyMayContainProtocolToolCalls(body, protocol) {
		return body, nil
	}
	doc, err := decodeJSONMap(body)
	if err != nil {
		return nil, err
	}
	mutated, err := rewriteToolCallDocumentTracked(doc, protocol, rewrite)
	if err != nil {
		return nil, err
	}
	if !mutated {
		return body, nil
	}
	return json.Marshal(doc)
}

func rewriteToolCallBodyShorten(body []byte, protocol appcfg.Protocol, shorten func(string) (string, error)) ([]byte, error) {
	if len(body) == 0 || canSkipShortenRewrite(body, protocol) {
		return body, nil
	}
	return rewriteToolCallBody(body, protocol, shorten)
}

func rewriteToolCallBodyRestore(body []byte, protocol appcfg.Protocol, restore func(string) (string, error)) ([]byte, error) {
	if len(body) == 0 || canSkipRestoreRewrite(body, protocol) {
		return body, nil
	}
	return rewriteToolCallBody(body, protocol, restore)
}

func (ids *toolCallIDs) restoreForResponses(id string) (string, bool, error) {
	if !strings.HasPrefix(id, toolCallIDPrefix) || ids == nil || ids.store == nil {
		return id, false, nil
	}
	raw, found, err := ids.store.Get(toolCallIDNamespace, id)
	if err != nil {
		return "", false, fmt.Errorf("read tool-call ID mapping: %w", err)
	}
	if !found {
		return id, false, nil
	}
	var identity toolCallIdentity
	if err := json.Unmarshal(raw, &identity); err != nil || identity.OriginalID == "" || shortToolCallID(identity.OriginalID) != id {
		return "", false, fmt.Errorf("invalid tool-call ID mapping for %s", id)
	}
	// 源自 Gemini 思考签名的短 ID 仅在回传 Gemini 时展开，面向 Responses 上游继续保持合法短 ID。
	if strings.Contains(identity.OriginalID, geminiThoughtSigIDMarker) {
		return id, false, nil
	}
	return identity.OriginalID, true, nil
}

func (ids *toolCallIDs) prepareOutboundBody(sourceProto, targetProto appcfg.Protocol, body []byte, reqModel, targetModel string, isStream, isCountTokens bool) ([]byte, bool, error) {
	var err error
	var restoredOriginals map[string]bool
	if targetProto == appcfg.ProtocolGemini && sourceProto != appcfg.ProtocolGemini {
		body, err = rewriteToolCallBodyRestore(body, sourceProto, ids.restore)
		if err != nil {
			return nil, false, err
		}
	} else if (targetProto == appcfg.ProtocolOpenAIResponses || targetProto == appcfg.ProtocolGrokResponses) && sourceProto != targetProto {
		body, err = rewriteToolCallBodyRestore(body, sourceProto, func(id string) (string, error) {
			orig, restored, rerr := ids.restoreForResponses(id)
			if rerr != nil {
				return "", rerr
			}
			if restored {
				if restoredOriginals == nil {
					restoredOriginals = map[string]bool{}
				}
				restoredOriginals[orig] = true
				if stripped, ok := decodeResponsesCustomCallID(orig); ok {
					restoredOriginals[stripped] = true
				}
			}
			return orig, nil
		})
		if err != nil {
			return nil, false, err
		}
	}
	out, sameProto, err := prepareOutboundBody(sourceProto, targetProto, body, reqModel, targetModel, isStream, isCountTokens)
	if err != nil || targetProto == appcfg.ProtocolGemini {
		return out, sameProto, err
	}
	shortenFn := ids.shorten
	if len(restoredOriginals) > 0 {
		shortenFn = func(id string) (string, error) {
			if restoredOriginals[id] {
				return id, nil
			}
			return ids.shorten(id)
		}
	}
	out, err = rewriteToolCallBodyShorten(out, targetProto, shortenFn)
	return out, sameProto, err
}

type toolCallResponseWriter struct {
	http.ResponseWriter
	ids      *toolCallIDs
	protocol appcfg.Protocol
}

func (w *toolCallResponseWriter) rewriteToolCalls(payload any) error {
	return rewriteToolCallDocument(asMap(payload), w.protocol, w.ids.shorten)
}

func (w *toolCallResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
