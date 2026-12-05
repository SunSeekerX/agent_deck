package gateway

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"agent_deck/internal/core/config"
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
	field := func(m map[string]any, key string) error {
		if id, ok := m[key].(string); ok && id != "" {
			next, err := rewrite(id)
			if err != nil {
				return err
			}
			m[key] = next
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
				delete(block, "thought_signature")
				delete(block, "thoughtSignature")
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
			return err
		}
		for _, raw := range asSlice(doc["messages"]) {
			if err := anthropicMessage(asMap(raw)); err != nil {
				return err
			}
		}
		if err := anthropicMessage(asMap(doc["message"])); err != nil {
			return err
		}
		return anthropicBlock(asMap(doc["content_block"]))
	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		for _, key := range []string{"input", "output"} {
			for _, raw := range asSlice(doc[key]) {
				if err := responseItem(asMap(raw)); err != nil {
					return err
				}
			}
		}
		if err := responseItem(asMap(doc["item"])); err != nil {
			return err
		}
		if response := asMap(doc["response"]); response != nil {
			for _, raw := range asSlice(response["output"]) {
				if err := responseItem(asMap(raw)); err != nil {
					return err
				}
			}
		}
	case appcfg.ProtocolOpenAIChat:
		for _, raw := range asSlice(doc["messages"]) {
			if err := chatMessage(asMap(raw)); err != nil {
				return err
			}
		}
		for _, raw := range asSlice(doc["choices"]) {
			choice := asMap(raw)
			for _, key := range []string{"message", "delta"} {
				if err := chatMessage(asMap(choice[key])); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func rewriteToolCallBody(body []byte, protocol appcfg.Protocol, rewrite func(string) (string, error)) ([]byte, error) {
	doc, err := decodeJSONMap(body)
	if err != nil {
		return nil, err
	}
	if err := rewriteToolCallDocument(doc, protocol, rewrite); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func (ids *toolCallIDs) prepareOutboundBody(sourceProto, targetProto appcfg.Protocol, body []byte, reqModel, targetModel string, isStream, isCountTokens bool) ([]byte, bool, error) {
	var err error
	if targetProto == appcfg.ProtocolGemini && sourceProto != appcfg.ProtocolGemini {
		body, err = rewriteToolCallBody(body, sourceProto, ids.restore)
		if err != nil {
			return nil, false, err
		}
	}
	out, sameProto, err := prepareOutboundBody(sourceProto, targetProto, body, reqModel, targetModel, isStream, isCountTokens)
	if err != nil || targetProto == appcfg.ProtocolGemini {
		return out, sameProto, err
	}
	out, err = rewriteToolCallBody(out, targetProto, ids.shorten)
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
