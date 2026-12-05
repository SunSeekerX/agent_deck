package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
)

type testToolCallStore struct {
	dir      string
	writeErr error
}

func (s *testToolCallStore) Get(ns, key string) ([]byte, bool, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, ns+"_"+key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return raw, err == nil, err
}

func (s *testToolCallStore) PutSync(ns, key string, raw []byte) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	f, err := os.Create(filepath.Join(s.dir, ns+"_"+key))
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Write(raw); err != nil {
		return err
	}
	return f.Sync()
}

func toolCallHistory(t *testing.T, proto appcfg.Protocol, id string) []byte {
	t.Helper()
	var doc map[string]any
	args := map[string]any{"city": "Shanghai", "call_id": "literal user value"}
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		doc = map[string]any{"model": "client-model", "max_tokens": 100,
			"messages": []any{
				map[string]any{"role": "user", "content": "weather?"},
				map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": "weather", "input": args}}},
				map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "22C"}}},
			}}
	case appcfg.ProtocolOpenAIResponses:
		doc = map[string]any{"model": "client-model", "input": []any{
			map[string]any{"role": "user", "content": "weather?"},
			map[string]any{"type": "function_call", "call_id": id, "name": "weather", "arguments": marshalArgumentsJSON(args)},
			map[string]any{"type": "function_call_output", "call_id": id, "output": "22C"},
		}}
	case appcfg.ProtocolOpenAIChat:
		doc = map[string]any{"model": "client-model", "messages": []any{
			map[string]any{"role": "user", "content": "weather?"},
			map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": "weather", "arguments": marshalArgumentsJSON(args)}}}},
			map[string]any{"role": "tool", "tool_call_id": id, "content": "22C"},
		}}
	default:
		t.Fatalf("unsupported test protocol: %s", proto)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertGeminiRestoredCall(t *testing.T, body []byte, originalID, signature string) {
	t.Helper()
	doc, err := decodeJSONMap(body)
	if err != nil {
		t.Fatal(err)
	}
	contents := asSlice(doc["contents"])
	if len(contents) != 3 {
		t.Fatalf("tool history lost: %s", body)
	}
	part := asMap(asSlice(asMap(contents[1])["parts"])[0])
	call := asMap(part["functionCall"])
	result := asMap(asMap(asSlice(asMap(contents[2])["parts"])[0])["functionResponse"])
	if asString(call["id"]) != originalID || asString(result["id"]) != originalID || asString(part["thoughtSignature"]) != signature {
		t.Fatalf("tool call identity/signature did not survive restart: %s", body)
	}
}

func TestToolCallIDsLegacyHistoryAcrossProtocolsAndRestart(t *testing.T) {
	const originalID = "call_weather_1"
	signature := strings.Repeat("signed-gemini-context-", 40)
	legacyID := encodeGeminiCallIDWithSig(originalID, signature)
	storeDir := t.TempDir()
	ids := &toolCallIDs{store: &testToolCallStore{dir: storeDir}}
	wantAlias := shortToolCallID(legacyID)
	for _, source := range []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat} {
		for _, target := range []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat, appcfg.ProtocolGrokResponses} {
			t.Run(string(source)+"_to_"+string(target), func(t *testing.T) {
				out, _, err := ids.prepareOutboundBody(source, target, toolCallHistory(t, source, legacyID), "client-model", "upstream-model", false, false)
				if err != nil {
					t.Fatal(err)
				}
				doc, _ := decodeJSONMap(out)
				var got []string
				err = rewriteToolCallDocument(doc, target, func(id string) (string, error) {
					got = append(got, id)
					return id, nil
				})
				if err != nil || len(got) != 2 || got[0] != wantAlias || got[1] != wantAlias || !validToolCallID(wantAlias) {
					t.Fatalf("call/result IDs must stay paired and within 64 characters: %v, %s", got, out)
				}
				if !strings.Contains(string(out), "literal user value") || !strings.Contains(string(out), "22C") {
					t.Fatalf("tool input/result was changed: %s", out)
				}
			})
		}
		// 重新创建存储与转换器，不依赖全局签名缓存；源客户端只保留标准协议字段与短 ID。
		restarted := &toolCallIDs{store: &testToolCallStore{dir: storeDir}}
		out, _, err := restarted.prepareOutboundBody(source, appcfg.ProtocolGemini, toolCallHistory(t, source, wantAlias), "client-model", "gemini-3-pro", false, false)
		if err != nil {
			t.Fatal(err)
		}
		assertGeminiRestoredCall(t, out, originalID, signature)
	}
}

func TestToolCallIDsGatewayGeminiResponsesPersistBeforeSending(t *testing.T) {
	const originalID = "call_weather_1"
	signature := strings.Repeat("opaque-signature-", 40)
	for _, source := range []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_stream_%t", source, stream), func(t *testing.T) {
				geminiResponse := map[string]any{"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{map[string]any{
						"functionCall":     map[string]any{"id": originalID, "name": "weather", "args": map[string]any{"city": "Shanghai", "call_id": "literal user value"}},
						"thoughtSignature": signature,
					}}}, "finishReason": "STOP",
				}}}
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if stream {
						setSSEHeaders(w)
						_ = writeSSEDataOnly(w, nil, geminiResponse)
					} else {
						writeJSON(w, http.StatusOK, geminiResponse)
					}
				}))
				defer up.Close()
				dir := t.TempDir()
				srv := NewServer()
				srv.SetToolCallStore(&testToolCallStore{dir: dir})
				srv.ReloadConfig(appcfg.GatewayConfig{Upstreams: []appcfg.GatewayUpstream{{ID: "gem", Protocol: appcfg.ProtocolGemini, BaseURL: up.URL, DefaultModel: "gemini-3-pro", Enabled: true}}})
				gw := httptest.NewServer(srv.Handler())
				defer gw.Close()
				var path string
				req := map[string]any{"model": "client-model", "stream": stream}
				if source == appcfg.ProtocolOpenAIResponses {
					path = "/v1/responses"
					req["input"] = "weather?"
				} else {
					path = "/v1/chat/completions"
					if source == appcfg.ProtocolAnthropicMessages {
						path = "/v1/messages"
						req["max_tokens"] = 100
					}
					req["messages"] = []any{map[string]any{"role": "user", "content": "weather?"}}
				}
				status, _, body := mustDoJSON(t, gw.URL+path, nil, req)
				if status != http.StatusOK {
					t.Fatalf("gateway returned %d: %s", status, body)
				}
				var documents []map[string]any
				if stream {
					for _, event := range parseSSEOutput(t, body) {
						if event.Data != "[DONE]" {
							if doc, err := decodeJSONMap([]byte(event.Data)); err == nil {
								documents = append(documents, doc)
							}
						}
					}
				} else {
					doc, err := decodeJSONMap(body)
					if err != nil {
						t.Fatal(err)
					}
					documents = append(documents, doc)
				}
				var alias string
				for _, doc := range documents {
					if err := rewriteToolCallDocument(doc, source, func(id string) (string, error) {
						if !validToolCallID(id) || !strings.HasPrefix(id, toolCallIDPrefix) {
							t.Errorf("gateway leaked a noncanonical tool ID: length=%d", len(id))
						}
						if alias != "" && alias != id {
							t.Errorf("stream changed tool identity: %s != %s", alias, id)
						}
						alias = id
						return id, nil
					}); err != nil {
						t.Fatal(err)
					}
				}
				if alias == "" || strings.Contains(string(body), geminiThoughtSigIDMarker) || strings.Contains(string(body), signature) {
					t.Fatalf("response did not use persisted short identity: %s", body)
				}
				// 模拟应用完全重启：只依赖同一持久目录，新建 Server 后继续该会话。
				restarted := NewServer()
				restarted.SetToolCallStore(&testToolCallStore{dir: dir})
				restored, _, err := restarted.toolCalls.prepareOutboundBody(source, appcfg.ProtocolGemini, toolCallHistory(t, source, alias), "client-model", "gemini-3-pro", false, false)
				if err != nil {
					t.Fatal(err)
				}
				assertGeminiRestoredCall(t, restored, originalID, signature)
			})
		}
	}
}

func TestToolCallIDsStorageErrorsFailClosed(t *testing.T) {
	legacyID := encodeGeminiCallIDWithSig("call_one", strings.Repeat("signature", 30))
	for _, store := range []ToolCallStore{nil, &testToolCallStore{dir: t.TempDir(), writeErr: errors.New("disk full")}} {
		ids := &toolCallIDs{store: store}
		if _, err := ids.shorten(legacyID); err == nil {
			t.Fatal("must not expose an identity whose signature was not persisted")
		}
		rec := httptest.NewRecorder()
		writer := &toolCallResponseWriter{ResponseWriter: rec, ids: ids, protocol: appcfg.ProtocolAnthropicMessages}
		err := writeSSEEvent(writer, nil, "content_block_start", map[string]any{
			"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "tool_use", "id": legacyID, "name": "weather", "input": map[string]any{}},
		})
		if err == nil || rec.Body.Len() != 0 {
			t.Fatalf("tool block was sent before durable mapping: error=%v body=%s", err, rec.Body.String())
		}
	}
	ids := &toolCallIDs{store: &testToolCallStore{dir: t.TempDir()}}
	if _, _, err := ids.prepareOutboundBody(appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGemini, toolCallHistory(t, appcfg.ProtocolOpenAIResponses, shortToolCallID(legacyID)), "client-model", "gemini-3-pro", false, false); err == nil {
		t.Fatal("missing durable mapping must not silently discard the Gemini signature")
	}
	var noStore *toolCallIDs
	if got, err := noStore.shorten("call_native_123"); err != nil || got != "call_native_123" {
		t.Fatalf("ordinary native calls must not depend on persistent storage: %q %v", got, err)
	}
}

func TestToolCallIDsDoNotRewriteToolData(t *testing.T) {
	legacyID := encodeGeminiCallIDWithSig("call_literal", strings.Repeat("signature", 30))
	doc := map[string]any{"messages": []any{
		map[string]any{"role": "assistant", "content": []any{map[string]any{
			"type": "tool_use", "id": legacyID, "name": "save_data",
			"input": map[string]any{"id": legacyID, "call_id": legacyID, "tool_use_id": legacyID},
		}}},
		map[string]any{"role": "user", "content": []any{map[string]any{
			"type": "tool_result", "tool_use_id": legacyID, "content": []any{map[string]any{"type": "text", "text": legacyID}},
		}}},
	}}
	ids := &toolCallIDs{store: &testToolCallStore{dir: t.TempDir()}}
	if err := rewriteToolCallDocument(doc, appcfg.ProtocolAnthropicMessages, ids.shorten); err != nil {
		t.Fatal(err)
	}
	msgs := asSlice(doc["messages"])
	call := asMap(asSlice(asMap(msgs[0])["content"])[0])
	for _, value := range asMap(call["input"]) {
		if value != legacyID {
			t.Fatal("rewrote a user-supplied tool argument")
		}
	}
	result := asMap(asSlice(asMap(msgs[1])["content"])[0])
	if asString(asMap(asSlice(result["content"])[0])["text"]) != legacyID || call["id"] != result["tool_use_id"] {
		t.Fatal("tool result data or call/result pairing was changed")
	}
	// Codex 自由格式工具仍以 custom_tool_call/output 成对保留，补丁正文不可参与 ID 改写。
	custom := map[string]any{"model": "client-model", "input": []any{
		map[string]any{"type": "custom_tool_call", "call_id": legacyID, "name": "apply_patch", "input": "*** Begin Patch\n" + legacyID + "\n*** End Patch"},
		map[string]any{"type": "custom_tool_call_output", "call_id": legacyID, "output": "applied"},
	}}
	raw, _ := json.Marshal(custom)
	out, same, err := ids.prepareOutboundBody(appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIResponses, raw, "client-model", "client-model", false, false)
	if err != nil || !same {
		t.Fatalf("normalize native Responses history: %v", err)
	}
	parsed, _ := decodeJSONMap(out)
	items := asSlice(parsed["input"])
	if len(items) != 2 || asString(asMap(items[0])["type"]) != "custom_tool_call" || asString(asMap(items[1])["type"]) != "custom_tool_call_output" {
		t.Fatalf("custom tool history was lost: %s", out)
	}
	if asMap(items[0])["call_id"] != asMap(items[1])["call_id"] || !strings.Contains(asString(asMap(items[0])["input"]), legacyID) {
		t.Fatalf("custom tool identity or raw patch was altered: %s", out)
	}
}
