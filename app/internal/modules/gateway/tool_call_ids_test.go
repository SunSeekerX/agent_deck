package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	t.Parallel()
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
	t.Parallel()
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

func TestToolCallIDsFastPathZeroCopyAndTrapGuards(t *testing.T) {
	t.Parallel()
	ids := &toolCallIDs{store: &testToolCallStore{dir: t.TempDir()}}

	// 1. Body with no tool calls returns exact original byte slice (preserves key order for prompt cache).
	noTools := []byte(`{"z_key":1,"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hello"}]}`)
	out, same, err := ids.prepareOutboundBody(appcfg.ProtocolAnthropicMessages, appcfg.ProtocolAnthropicMessages, noTools, "claude-sonnet-4-5", "claude-sonnet-4-5", false, false)
	if err != nil || !same || string(out) != string(noTools) {
		t.Fatalf("expected byte-verbatim zero-copy for no-tool body: same=%v err=%v out=%s", same, err, out)
	}

	// 2. Native valid tool_use/tool_result IDs return exact original byte slice (preserves key order).
	validNative := []byte(`{"z_key":1,"model":"claude-sonnet-4-5","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01AbCdEf_123","name":"read","input":{"path":"a.go"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01AbCdEf_123","content":"ok"}]}]}`)
	out, same, err = ids.prepareOutboundBody(appcfg.ProtocolAnthropicMessages, appcfg.ProtocolAnthropicMessages, validNative, "claude-sonnet-4-5", "claude-sonnet-4-5", false, false)
	if err != nil || !same || string(out) != string(validNative) {
		t.Fatalf("expected byte-verbatim zero-copy for valid native tool IDs: same=%v err=%v out=%s", same, err, out)
	}

	// 3. User tool input containing invalid "id" falls back to full decode but returns original bytes untouched when !mutated.
	invalidInInput := []byte(`{"z_key":1,"model":"claude-sonnet-4-5","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01Valid","name":"save","input":{"id":"has spaces and invalid chars!"}}]}]}`)
	out, same, err = ids.prepareOutboundBody(appcfg.ProtocolAnthropicMessages, appcfg.ProtocolAnthropicMessages, invalidInInput, "claude-sonnet-4-5", "claude-sonnet-4-5", false, false)
	if err != nil || !same || string(out) != string(invalidInInput) {
		t.Fatalf("expected byte-verbatim return when no protocol tool ID mutated: same=%v err=%v out=%s", same, err, out)
	}

	// 4. TRAP GUARD: Anthropic tool_use with adk_tc_ ID and thought_signature/thoughtSignature MUST strip signatures!
	shortID := shortToolCallID("legacy_call_sig")
	withSig := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"` + shortID + `","name":"weather","input":{},"thought_signature":"sig_snake","thoughtSignature":"sig_camel"}]}]}`)
	out, same, err = ids.prepareOutboundBody(appcfg.ProtocolAnthropicMessages, appcfg.ProtocolAnthropicMessages, withSig, "claude-sonnet-4-5", "claude-sonnet-4-5", false, false)
	if err != nil || !same {
		t.Fatalf("prepareOutboundBody failed: same=%v err=%v", same, err)
	}
	if strings.Contains(string(out), "thought_signature") || strings.Contains(string(out), "thoughtSignature") {
		t.Fatalf("trap guard failed: thought_signature/thoughtSignature was not stripped from adk_tc_ block: %s", out)
	}

	// 5. Overlong tool call ID (> 64 chars) without __gts_ MUST still be shortened.
	overlong := "call_" + strings.Repeat("x", 80)
	overlongBody := []byte(`{"model":"gpt-5","input":[{"type":"function_call","call_id":"` + overlong + `","name":"run","arguments":"{}"}]}`)
	out, same, err = ids.prepareOutboundBody(appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIResponses, overlongBody, "gpt-5", "gpt-5", false, false)
	if err != nil || !same || strings.Contains(string(out), overlong) || !strings.Contains(string(out), toolCallIDPrefix) {
		t.Fatalf("expected overlong call_id to be shortened: same=%v err=%v out=%s", same, err, out)
	}
}

func TestExtractTopLevelModelAndStreamAndReloadTransportReuse(t *testing.T) {
	t.Parallel()
	// Top-level model/stream scanner handles start, end after nested objects/escaped strings, and malformed JSON.
	largeNested := `{"messages":[{"role":"user","content":"escaped \"model\":\"fake\" and \"stream\":true inside text \\"}],"stream":true,"model":"claude-sonnet-4-6"}`
	m, st := extractTopLevelModelAndStream([]byte(largeNested), true, true)
	if m != "claude-sonnet-4-6" || !st {
		t.Fatalf("extractTopLevelModelAndStream(largeNested) = (%q, %v), want (claude-sonnet-4-6, true)", m, st)
	}
	m2, st2 := extractTopLevelModelAndStream([]byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`), true, true)
	if m2 != "gpt-5.4" || st2 {
		t.Fatalf("extractTopLevelModelAndStream(nonStream) = (%q, %v), want (gpt-5.4, false)", m2, st2)
	}
	m3, st3 := extractTopLevelModelAndStream([]byte(`{"model":"bad", BROKEN`), true, true)
	if m3 != "" || st3 {
		t.Fatalf("extractTopLevelModelAndStream(malformed) = (%q, %v), want (\"\", false)", m3, st3)
	}

	// ReloadConfig keeps warm httpClient/Transport alive when DefaultTimeoutSec is unchanged.
	srv := NewServer()
	origClient := srv.httpClient
	srv.ReloadConfig(appcfg.GatewayConfig{DefaultTimeoutSec: defaultGatewayTimeoutSec, EnableFailover: true})
	if srv.httpClient != origClient {
		t.Fatal("ReloadConfig recreated httpClient despite unchanged DefaultTimeoutSec")
	}
	srv.ReloadConfig(appcfg.GatewayConfig{DefaultTimeoutSec: 300})
	if srv.httpClient == origClient {
		t.Fatal("ReloadConfig did not rebuild httpClient when DefaultTimeoutSec changed")
	}

	// passthroughSSE handles >64KiB oversized SSE data line and extracts usage cleanly.
	bigText := strings.Repeat("A", 70*1024)
	ssePayload := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"" + bigText + "\"}}\n\n" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":50,\"cache_read_input_tokens\":25,\"output_tokens\":0}}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":19}}\n\n"
	fakeResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(ssePayload)),
	}
	rec := httptest.NewRecorder()
	usage, err := passthroughSSE(fakeResp, rec, appcfg.ProtocolAnthropicMessages)
	if err != nil {
		t.Fatalf("passthroughSSE failed: %v", err)
	}
	if rec.Body.String() != ssePayload {
		t.Fatalf("passthroughSSE altered oversized SSE stream (got %d bytes, want %d)", rec.Body.Len(), len(ssePayload))
	}
	if usage.InputTokens != 75 || usage.CacheReadTokens != 25 || usage.OutputTokens != 19 {
		t.Fatalf("unexpected passthroughSSE usage: %+v", usage)
	}
}

func TestExtractTopLevelModelAndStreamDuplicateKeysLastWins(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		body       string
		wantModel  string
		wantStream bool
	}{
		{
			name:       "duplicate_model_and_stream_last_wins",
			body:       `{"model":"route-a","stream":false,"messages":[{"role":"user","content":"hi"}],"model":"route-b","stream":true}`,
			wantModel:  "route-b",
			wantStream: true,
		},
		{
			name:       "duplicate_model_cleared_by_null",
			body:       `{"model":"route-a","stream":true,"model":null,"stream":false}`,
			wantModel:  "",
			wantStream: false,
		},
		{
			name:       "escaped_duplicate_keys",
			body:       `{"model":"route-a","stream":false,"mod\u0065l":"route-b","str\u0065am":true}`,
			wantModel:  "route-b",
			wantStream: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotModel, gotStream := extractTopLevelModelAndStream([]byte(tc.body), true, true)
			if gotModel != tc.wantModel || gotStream != tc.wantStream {
				t.Fatalf("extractTopLevelModelAndStream(%s) = (%q, %v), want (%q, %v)", tc.body, gotModel, gotStream, tc.wantModel, tc.wantStream)
			}
		})
	}
}

func TestToolCallIDEscapedKeysAndTypesNotBypassed(t *testing.T) {
	t.Parallel()

	ids := &toolCallIDs{store: &testToolCallStore{dir: t.TempDir()}}
	escapedPayloads := []string{
		`{"messages":[{"role":"assistant","content":[{"type":"tool_use","\u0069d":"bad id","name":"tool","input":{}}]}]}`,
		`{"messages":[{"role":"assistant","content":[{"type":"tool\u005fuse","id":"bad id","name":"tool","input":{}}]}]}`,
	}
	for _, raw := range escapedPayloads {
		out, err := rewriteToolCallBodyShorten([]byte(raw), appcfg.ProtocolAnthropicMessages, ids.shorten)
		if err != nil {
			t.Fatalf("rewriteToolCallBodyShorten failed: %v", err)
		}
		if strings.Contains(string(out), `"bad id"`) {
			t.Fatalf("escaped tool_use/id bypassed rewriting: %s", string(out))
		}
		if !strings.Contains(string(out), toolCallIDPrefix) {
			t.Fatalf("expected shortened adk_tc_ ID in rewritten output: %s", string(out))
		}
	}

	// Standard Go HTML escapes (\u003c / \u003e / \u0026) in clean tool payloads must stay on the zero-copy fast path.
	cleanWithHTML := []byte(`{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01CleanID_99","name":"write","input":{"html":"\u003cdiv\u003ea \u0026 b\u003c/div\u003e"}}]}]}`)
	outClean, err := rewriteToolCallBodyShorten(cleanWithHTML, appcfg.ProtocolAnthropicMessages, ids.shorten)
	if err != nil {
		t.Fatalf("rewriteToolCallBodyShorten(cleanWithHTML) failed: %v", err)
	}
	if len(outClean) != len(cleanWithHTML) || &outClean[0] != &cleanWithHTML[0] {
		t.Fatal("expected clean payload with HTML \\u003c/\\u0026 escapes to stay zero-copy")
	}

	// Escaped usage key in SSE passthrough must still be parsed instead of skipped.
	sseEscaped := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"us\\u0061ge\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"us\\u0061ge\":{\"output_tokens\":4}}\n\n"
	fakeResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseEscaped)),
	}
	rec := httptest.NewRecorder()
	u, err := passthroughSSE(fakeResp, rec, appcfg.ProtocolAnthropicMessages)
	if err != nil {
		t.Fatalf("passthroughSSE(escaped usage) failed: %v", err)
	}
	if u.InputTokens != 10 || u.OutputTokens != 4 {
		t.Fatalf("escaped SSE usage = %+v, want input=10 output=4", u)
	}
}

func TestRequestMetadataPreservesCaseSensitiveKeys(t *testing.T) {
	body := []byte(`{"model":"route-a","stream":false,"Model":"route-b","Stream":true}`)
	doc, err := decodeJSONMap(body)
	if err != nil {
		t.Fatal(err)
	}
	m, s := extractTopLevelModelAndStream(body, true, true)
	if m != asString(doc["model"]) || s != asBool(doc["stream"]) {
		t.Errorf("metadata=(%q,%v), exact JSON keys=(%q,%v)", m, s, doc["model"], doc["stream"])
	}
}
