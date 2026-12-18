package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
)

// TestGatewayProtocolRegistryDispatchKiroAndGrok 验证网关经协议驱动注册表自动调度 Kiro EventStream 与 Grok Fast-Path。
func TestGatewayProtocolRegistryDispatchKiroAndGrok(t *testing.T) {
	t.Parallel()
	// 1. 模拟 Kiro AWS EventStream 上游（校验 URL、头与 conversationState，返回标准 CRC32 二进制帧）
	var kiroGotPath, kiroGotAuth, kiroGotBody string
	kiroUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kiroGotPath = r.URL.Path
		kiroGotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		kiroGotBody = string(raw)

		kc := kiro.New()
		binResp, err := kc.EncodeResponse(&ir.CanonicalResponse{
			ID:         "kiro_resp_1",
			Model:      "claude-sonnet-4",
			Role:       "assistant",
			StopReason: "end_turn",
			Blocks: []ir.ContentBlock{
				{Kind: ir.BlockText, Text: "Hello from Kiro binary stream"},
			},
			Usage: ir.Usage{InputTokens: 33, OutputTokens: 17},
		}, "claude-sonnet-4")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(binResp)
	}))
	defer kiroUpstream.Close()

	// 2. 模拟 Grok Responses 上游（校验同族 Fast-Path 清理 Grok 私有禁止字段）
	var grokGotBody string
	grokUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		grokGotBody = string(raw)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":     "resp_grok_1",
			"object": "response",
			"status": "completed",
			"model":  "grok-4.5",
			"output": []any{
				map[string]any{
					"id":      "msg_1",
					"type":    "message",
					"status":  "completed",
					"role":    "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": "grok-ok"}},
				},
			},
			"usage": map[string]any{"input_tokens": 11, "output_tokens": 5, "total_tokens": 16},
		})
	}))
	defer grokUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		ModelRoutes: map[string]string{
			"kiro-model": "up-kiro",
			"grok-4.5":   "up-grok",
		},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "up-kiro",
				Name:         "Kiro EventStream",
				Protocol:     appcfg.Protocol(ir.ProtocolKiroEventStream),
				BaseURL:      kiroUpstream.URL,
				APIKey:       "kiro-access-tok",
				DefaultModel: "claude-sonnet-4",
				ModelMap:     map[string]string{"kiro-model": "claude-sonnet-4"},
				Priority:     1,
				Enabled:      true,
			},
			{
				ID:           "up-grok",
				Name:         "Grok Responses",
				Protocol:     appcfg.ProtocolGrokResponses,
				BaseURL:      grokUpstream.URL,
				APIKey:       "xai-key",
				DefaultModel: "grok-4.5",
				Models:       []string{"grok-4.5"},
				Priority:     2,
				Enabled:      true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// 场景 A: Anthropic 客户端 -> 网关 -> Kiro AWS EventStream 上游（跨协议 Star IR 自动转换）
	status, _, body := mustDoJSON(t, gw.URL+"/v1/messages", nil, map[string]any{
		"model":      "kiro-model",
		"max_tokens": 128,
		"system":     "x-anthropic-billing-header: cc=2.1;\n\nBe helpful.",
		"messages":   []any{map[string]any{"role": "user", "content": "Say hi"}},
	})
	if status != http.StatusOK {
		t.Fatalf("Anthropic -> Kiro failed: status=%d body=%s", status, string(body))
	}
	if kiroGotPath != "/generateAssistantResponse" || kiroGotAuth != "Bearer kiro-access-tok" {
		t.Fatalf("unexpected Kiro upstream call: path=%q auth=%q", kiroGotPath, kiroGotAuth)
	}
	if !strings.Contains(kiroGotBody, `"conversationState"`) || strings.Contains(kiroGotBody, "x-anthropic-billing-header") {
		t.Fatalf("unexpected Kiro upstream body: %s", kiroGotBody)
	}
	if !strings.Contains(string(body), "Hello from Kiro binary stream") {
		t.Fatalf("expected translated Anthropic response from Kiro EventStream, got %s", string(body))
	}

	// 场景 B: Kiro 同协议入站 -> 网关 -> Kiro 上游（二进制 EventStream 原样透传与 Usage 提取）
	status, hdr, body := mustDoJSON(t, gw.URL+"/generateAssistantResponse", nil, map[string]any{
		"conversationState": map[string]any{
			"chatTriggerType": "MANUAL",
			"conversationId":  "c1",
			"currentMessage": map[string]any{
				"userInputMessage": map[string]any{
					"content": "ping kiro",
					"modelId": "kiro-model",
					"origin":  "AI_EDITOR",
				},
			},
		},
	})
	if status != http.StatusOK || !strings.Contains(hdr.Get("Content-Type"), kiro.EventStreamContentType) {
		t.Fatalf("Kiro passthrough failed: status=%d ct=%q", status, hdr.Get("Content-Type"))
	}
	frames, err := kiro.DecodeEventStreamAll(body)
	if err != nil || len(frames) == 0 {
		t.Fatalf("expected valid EventStream frames on passthrough: err=%v len=%d", err, len(frames))
	}
	if !strings.Contains(kiroGotBody, `"modelId":"claude-sonnet-4"`) {
		t.Fatalf("expected Kiro same-protocol modelId patched, got %s", kiroGotBody)
	}

	// 场景 C: OpenAI Responses 入站 -> Grok Responses 上游（同族 Fast-Path + 官方字段清理）
	status, _, body = mustDoJSON(t, gw.URL+"/v1/responses", nil, map[string]any{
		"model":                  "grok-4.5",
		"prompt_cache_retention": "24h",
		"safety_identifier":      "u_1",
		"presence_penalty":       0.3,
		"input":                  "hello grok",
	})
	if status != http.StatusOK || !strings.Contains(string(body), "grok-ok") {
		t.Fatalf("Responses -> Grok Fast-Path failed: status=%d body=%s", status, string(body))
	}
	if strings.Contains(grokGotBody, "prompt_cache_retention") || strings.Contains(grokGotBody, "safety_identifier") || strings.Contains(grokGotBody, "presence_penalty") {
		t.Fatalf("Grok Fast-Path did not sanitize forbidden fields: %s", grokGotBody)
	}

	stats := srv.Stats()
	if stats.SuccessRequests != 3 || stats.TotalInputTokens != 33+33+11 || stats.TotalOutputTokens != 17+17+5 {
		t.Fatalf("unexpected gateway stats after protocol dispatch: %+v", stats)
	}
}

func TestGatewayStandaloneSignatureBeforeText(t *testing.T) {
	raw, _, err := GeminiToAnthropicResp([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"one","text":""},{"text":"answer","thoughtSignature":"two"}]}}]}`), "gemini-3-pro")
	if err != nil {
		t.Fatal(err)
	}
	resp, _ := decodeJSONMap(raw)
	body, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "assistant", "content": resp["content"]}}})
	out, err := AnthropicToGeminiReq(body, "gemini-3-pro")
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := decodeJSONMap(out)
	parts := asSlice(asMap(asSlice(doc["contents"])[0])["parts"])
	if len(parts) != 2 || asMap(parts[0])["thoughtSignature"] != "one" || asMap(parts[1])["thoughtSignature"] != "two" {
		t.Fatalf("independent signatures merged: %s", out)
	}
	clean, _, err := prepareOutboundBody(appcfg.ProtocolAnthropicMessages, appcfg.ProtocolAnthropicMessages, body, "", "", false, false)
	if err != nil || bytes.Contains(clean, []byte("gem_")) || !bytes.Contains(clean, []byte("answer")) {
		t.Fatalf("signature not stripped: %s, %v", clean, err)
	}
}

func TestCodexAggregateIndexedPartsAndTerminalStatus(t *testing.T) {
	for _, status := range []string{"completed", "incomplete"} {
		events := []string{
			`{"type":"response.created","response":{"id":"r","status":"in_progress"}}`,
			`{"type":"response.output_text.done","output_index":1,"content_index":1,"text":"b"}`,
			`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"a"}`,
			`{"type":"response.reasoning_summary_text.done","output_index":0,"summary_index":1,"text":"second"}`,
			`{"type":"response.reasoning_summary_text.done","output_index":0,"summary_index":0,"text":"first"}`,
			`{"type":"response.` + status + `","response":{"id":"r"}}`,
		}
		body, err := collectResponsesSSEToJSON(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\n"))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := decodeJSONMap(body)
		output := asSlice(doc["output"])
		if err != nil || doc["status"] != status || len(output) != 2 {
			t.Fatalf("bad terminal envelope %s", body)
		}
		for i, field := range []string{"summary", "content"} {
			parts := asSlice(asMap(output[i])[field])
			if len(parts) != 2 || asMap(parts[0])["text"] != []string{"first", "a"}[i] || asMap(parts[1])["text"] != []string{"second", "b"}[i] {
				t.Fatalf("part order or text lost: %s", body)
			}
		}
	}
}

func TestGatewayToolConstraintsAndCallIDs(t *testing.T) {
	forced := []byte(`{"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":1},{"name":"other","input_schema":{"type":"object"}}],"tool_choice":{"type":"tool","name":"web_search"},"messages":[{"role":"user","content":"hi"}]}`)
	if _, err := AnthropicToOpenAIResponsesReq(forced, "gpt-5", false); err != errForcedToolUnavailable {
		t.Fatal("blocked tool became optional")
	}
	if _, err := AnthropicToGeminiReq(forced, "gemini-3-pro"); err != errForcedToolUnavailable {
		t.Fatal("forced tool lost in Gemini")
	}
	if _, err := AnthropicToOpenAIChatReq(forced, "gpt-5"); err != errForcedToolUnavailable {
		t.Fatal("forced tool lost in Chat")
	}
	for _, id := range []string{"normal", "id__adk_ct__", "id__adk_fn__"} {
		if got, ok := decodeResponsesCustomCallID(encodeResponsesCustomCallID(id)); !ok || got != id {
			t.Fatal("custom ID collision")
		}
		if got, ok := decodeResponsesCustomCallID(encodeResponsesFunctionID(id)); ok || got != id {
			t.Fatal("function ID collision")
		}
	}
	big := []byte(`{"tools":[{"name":"large","input_schema":{"type":"object","description":"` + strings.Repeat("x", 300*1024) + `"}}],"messages":[{"role":"user","content":"hi"}]}`)
	if _, err := AnthropicToGeminiReq(big, "gemini-3-pro"); err == nil {
		t.Fatal("gateway accepted oversized schema")
	}
}

// TestGatewayKiroCrossProtocolStreaming 验证 Kiro 上游跨协议流式请求（Anthropic / OpenAI Chat / Responses / Gemini）
// 均可正确流式输出 SSE 且无空 200；不支持的流式协议组合必须在提交 200 前返回 502 错误。
func TestGatewayKiroCrossProtocolStreaming(t *testing.T) {
	t.Parallel()
	kiroUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kc := kiro.New()
		binResp, err := kc.EncodeResponse(&ir.CanonicalResponse{
			ID:         "kiro_stream_1",
			Model:      "claude-sonnet-4",
			Role:       "assistant",
			StopReason: "tool_use",
			Blocks: []ir.ContentBlock{
				{Kind: ir.BlockThinking, Thinking: "plan step"},
				{Kind: ir.BlockText, Text: "Hello stream from Kiro"},
				{Kind: ir.BlockToolUse, ToolCallID: "toolu_k1", ToolName: "read_file", ToolInput: map[string]any{"path": "main.go"}},
			},
			Usage: ir.Usage{InputTokens: 40, OutputTokens: 22},
		}, "claude-sonnet-4")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(binResp)
	}))
	defer kiroUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		ModelRoutes: map[string]string{
			"kiro-stream": "up-kiro",
		},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "up-kiro",
				Name:         "Kiro Stream",
				Protocol:     appcfg.ProtocolKiroEventStream,
				BaseURL:      kiroUpstream.URL,
				APIKey:       "kiro-tok",
				DefaultModel: "claude-sonnet-4",
				Priority:     1,
				Enabled:      true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// 1. Anthropic Messages 流式 -> Kiro 上游
	status, hdr, body := mustDoJSON(t, gw.URL+"/v1/messages", nil, map[string]any{
		"model":      "kiro-stream",
		"max_tokens": 128,
		"stream":     true,
		"messages":   []any{map[string]any{"role": "user", "content": "Hi"}},
	})
	sBody := string(body)
	if status != http.StatusOK || !strings.Contains(hdr.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("Anthropic stream -> Kiro failed: status=%d ct=%q body=%s", status, hdr.Get("Content-Type"), sBody)
	}
	for _, want := range []string{"event: message_start", "thinking_delta", "plan step", "Hello stream from Kiro", `"name":"read_file"`, "event: message_stop"} {
		if !strings.Contains(sBody, want) {
			t.Fatalf("Anthropic SSE missing %q, body:\n%s", want, sBody)
		}
	}

	// 2. OpenAI Chat Completions 流式 -> Kiro 上游
	status, hdr, body = mustDoJSON(t, gw.URL+"/v1/chat/completions", nil, map[string]any{
		"model":    "kiro-stream",
		"stream":   true,
		"messages": []any{map[string]any{"role": "user", "content": "Hi"}},
	})
	sBody = string(body)
	if status != http.StatusOK || !strings.Contains(hdr.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("OpenAI Chat stream -> Kiro failed: status=%d ct=%q body=%s", status, hdr.Get("Content-Type"), sBody)
	}
	if !strings.Contains(sBody, "Hello stream from Kiro") || !strings.Contains(sBody, "data: [DONE]") {
		t.Fatalf("OpenAI Chat SSE from Kiro invalid:\n%s", sBody)
	}

	// 3. OpenAI Responses 流式 -> Kiro 上游
	status, hdr, body = mustDoJSON(t, gw.URL+"/v1/responses", nil, map[string]any{
		"model":  "kiro-stream",
		"stream": true,
		"input":  "Hi",
	})
	sBody = string(body)
	if status != http.StatusOK || !strings.Contains(hdr.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("OpenAI Responses stream -> Kiro failed: status=%d ct=%q body=%s", status, hdr.Get("Content-Type"), sBody)
	}
	if !strings.Contains(sBody, "Hello stream from Kiro") || !strings.Contains(sBody, "response.completed") {
		t.Fatalf("OpenAI Responses SSE from Kiro invalid:\n%s", sBody)
	}

	// 4. Gemini streamGenerateContent -> Kiro 上游
	status, hdr, body = mustDoJSON(t, gw.URL+"/v1beta/models/kiro-stream:streamGenerateContent?alt=sse", nil, map[string]any{
		"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "Hi"}}}},
	})
	sBody = string(body)
	if status != http.StatusOK || !strings.Contains(hdr.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("Gemini stream -> Kiro failed: status=%d ct=%q body=%s", status, hdr.Get("Content-Type"), sBody)
	}
	if !strings.Contains(sBody, "Hello stream from Kiro") {
		t.Fatalf("Gemini SSE from Kiro invalid:\n%s", sBody)
	}

	stats := srv.Stats()
	if stats.FailedRequests != 0 || stats.SuccessRequests != 4 || stats.TotalInputTokens != 160 || stats.TotalOutputTokens != 88 {
		t.Fatalf("unexpected Kiro streaming gateway stats: %+v", stats)
	}

	// 5. 不支持的流式协议组合不得返回空 200，必须返回 502 JSON 错误
	rec := httptest.NewRecorder()
	fakeResp := &http.Response{Body: io.NopCloser(strings.NewReader(""))}
	_, err := translateStreamResponse(appcfg.Protocol("unknown_src"), appcfg.Protocol("unknown_dst"), fakeResp, rec, "m", nil)
	if err == nil {
		t.Fatal("expected error for unsupported stream translation pair")
	}
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "unsupported streaming response translation") {
		t.Fatalf("expected 502 error body for unsupported stream pair, got status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestGatewayCodexWS426ZstdAndAnthropicCountTokensFallback(t *testing.T) {
	t.Parallel()
	var gotBody string
	var gotCTBody string
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/messages/count_tokens" {
			gotCTBody = string(raw)
			http.NotFound(w, r)
			return
		}
		gotBody = string(raw)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":     "resp_zstd_1",
			"object": "response",
			"status": "completed",
			"model":  "gpt-5-codex",
			"output": []any{map[string]any{
				"id": "msg_1", "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "zstd-ok"}},
			}},
			"usage": map[string]any{"input_tokens": 5, "output_tokens": 2, "total_tokens": 7},
		})
	}))
	defer mockUp.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID: "up-resp", Name: "Responses", Protocol: appcfg.ProtocolOpenAIResponses,
				BaseURL: mockUp.URL, APIKey: "sk-1", DefaultModel: "gpt-5-codex",
				Models: []string{"gpt-5-codex"}, Priority: 1, Enabled: true,
			},
			{
				ID: "up-anth", Name: "Anthropic", Protocol: appcfg.ProtocolAnthropicMessages,
				BaseURL: mockUp.URL, APIKey: "sk-ant", DefaultModel: "claude-sonnet-4-6",
				Models: []string{"claude-sonnet-4-6"}, Priority: 2, Enabled: true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// 1. WebSocket upgrade to /proxy/codex/responses returns 426 Upgrade Required.
	wsReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/proxy/codex/responses", nil)
	wsReq.Header.Set("Upgrade", "websocket")
	wsReq.Header.Set("Connection", "Upgrade")
	wsResp, err := http.DefaultClient.Do(wsReq)
	if err != nil {
		t.Fatal(err)
	}
	wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 Upgrade Required on WS /responses, got %d", wsResp.StatusCode)
	}

	// 2. Zstd-compressed POST /proxy/codex/responses is transparently decompressed.
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	zBody := enc.EncodeAll([]byte(`{"model":"gpt-5-codex","input":"hello zstd"}`), nil)
	enc.Close()
	zReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/proxy/codex/responses", bytes.NewReader(zBody))
	zReq.Header.Set("Content-Type", "application/json")
	zReq.Header.Set("Content-Encoding", "zstd")
	zResp, err := http.DefaultClient.Do(zReq)
	if err != nil {
		t.Fatal(err)
	}
	zRespBytes, _ := io.ReadAll(zResp.Body)
	zResp.Body.Close()
	if zResp.StatusCode != http.StatusOK || !strings.Contains(string(zRespBytes), "zstd-ok") || !strings.Contains(gotBody, "hello zstd") {
		t.Fatalf("zstd proxy failed: status=%d resp=%s upstream=%s", zResp.StatusCode, zRespBytes, gotBody)
	}

	// 3. Anthropic count_tokens strips generation fields and falls back locally when upstream returns 404.
	status, _, ctResp := mustDoJSON(t, gw.URL+"/proxy/claude/v1/messages/count_tokens", nil, map[string]any{
		"model":       "claude-sonnet-4-6",
		"max_tokens":  1024,
		"temperature": 0.5,
		"stream":      true,
		"messages":    []any{map[string]any{"role": "user", "content": "count me"}},
	})
	if status != http.StatusOK || !strings.Contains(string(ctResp), `"input_tokens"`) {
		t.Fatalf("expected count_tokens 404 local fallback 200, got status=%d body=%s", status, ctResp)
	}
	if strings.Contains(gotCTBody, "max_tokens") || strings.Contains(gotCTBody, "temperature") || strings.Contains(gotCTBody, "stream") {
		t.Fatalf("count_tokens did not strip generation fields before upstream call: %s", gotCTBody)
	}

	// 4. sanitizeChatGPTCodexBody forces store=false, stream=true, instructions, structured input, and strips unsupported sampling fields.
	sanBytes, forced := sanitizeChatGPTCodexBody([]byte(`{"model":"gpt-5-codex","store":true,"temperature":0.2,"top_p":0.9,"max_output_tokens":100,"input":"hi"}`))
	san := string(sanBytes)
	if !forced || !strings.Contains(san, `"store":false`) || !strings.Contains(san, `"stream":true`) ||
		!strings.Contains(san, `"instructions"`) || !strings.Contains(san, `"input_text"`) ||
		strings.Contains(san, "temperature") || strings.Contains(san, "top_p") || strings.Contains(san, "max_output_tokens") {
		t.Fatalf("unexpected sanitized ChatGPT Codex body (forced=%v): %s", forced, san)
	}
}

func TestGatewaySecurityLeakRedactionZstdAndCountTokens501(t *testing.T) {
	t.Parallel()

	// 1. Anthropic upstream must never receive local ?key= gateway secret, and /health must redact secrets on dial errors.
	var gotUpstreamQuery string
	anthUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUpstreamQuery = r.URL.RawQuery
		if r.URL.Path == "/v1/messages/count_tokens" {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(`{"error":"not implemented"}`))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "msg_sec_1",
			"type":        "message",
			"role":        "assistant",
			"model":       "claude-sonnet-4-6",
			"stop_reason": "end_turn",
			"content":     []any{map[string]any{"type": "text", "text": "ok"}},
			"usage":       map[string]any{"input_tokens": 3, "output_tokens": 1},
		})
	}))
	defer anthUp.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:     true,
		RequireAuth: true,
		AuthToken:   "gw-super-secret-token",
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID: "up-anth", Name: "Anthropic", Protocol: appcfg.ProtocolAnthropicMessages,
				BaseURL: anthUp.URL, APIKey: "sk-ant-real", DefaultModel: "claude-sonnet-4-6",
				Models: []string{"claude-sonnet-4-6"}, Priority: 1, Enabled: true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	status, _, body := mustDoJSON(t, gw.URL+"/v1/messages?key=gw-super-secret-token&beta=true", nil, map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 64,
		"messages":   []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if status != http.StatusOK || !strings.Contains(string(body), "msg_sec_1") {
		t.Fatalf("Anthropic ?key auth failed: status=%d body=%s", status, body)
	}
	if strings.Contains(gotUpstreamQuery, "gw-super-secret-token") || strings.Contains(gotUpstreamQuery, "key=") {
		t.Fatalf("gateway leaked local ?key= secret to Anthropic upstream: %q", gotUpstreamQuery)
	}
	if !strings.Contains(gotUpstreamQuery, "beta=true") {
		t.Fatalf("expected beta=true preserved in upstream query, got %q", gotUpstreamQuery)
	}

	// 2. Anthropic count_tokens returning 501 with stream=true falls back locally to 200 JSON without tripping breaker.
	ctStatus, ctHdr, ctBody := mustDoJSON(t, gw.URL+"/v1/messages/count_tokens?key=gw-super-secret-token", nil, map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 64,
		"stream":     true,
		"messages":   []any{map[string]any{"role": "user", "content": "count me"}},
	})
	if ctStatus != http.StatusOK || !strings.Contains(ctHdr.Get("Content-Type"), "application/json") || !strings.Contains(string(ctBody), `"input_tokens"`) {
		t.Fatalf("Anthropic count_tokens 501 fallback failed: status=%d ct=%q body=%s", ctStatus, ctHdr.Get("Content-Type"), ctBody)
	}

	// 3. Gemini countTokens routed to Anthropic upstream returns local {"totalTokens": ...} without calling upstream.
	gotUpstreamQuery = "UNTOUCHED"
	gemStatus, _, gemBody := mustDoJSON(t, gw.URL+"/v1beta/models/claude-sonnet-4-6:countTokens?key=gw-super-secret-token", nil, map[string]any{
		"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hello gemini count"}}}},
	})
	if gemStatus != http.StatusOK || !strings.Contains(string(gemBody), `"totalTokens"`) || gotUpstreamQuery != "UNTOUCHED" {
		t.Fatalf("Gemini countTokens -> Anthropic local fallback failed: status=%d body=%s upstreamQuery=%q", gemStatus, gemBody, gotUpstreamQuery)
	}

	// 4. Connection error containing URL secret is redacted before /health exposes LastError (both unit & E2E /health).
	redacted := redactURLSecretsInError(`Post "https://api.example.com/v1/messages?key=gw-super-secret-token&beta=true": dial tcp: refused`)
	if strings.Contains(redacted, "gw-super-secret-token") || !strings.Contains(redacted, "key=[REDACTED]") {
		t.Fatalf("URL secret not redacted from error: %q", redacted)
	}
	badUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	badURL := badUp.URL
	badUp.Close() // Force immediate dial error
	srvDial := NewServer()
	srvDial.ReloadConfig(appcfg.GatewayConfig{
		Enabled:     true,
		RequireAuth: true,
		AuthToken:   "gw-super-secret-token",
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID: "up-dead", Name: "Dead Anthropic", Protocol: appcfg.ProtocolAnthropicMessages,
				BaseURL: badURL, APIKey: "sk-ant-dead", DefaultModel: "claude-sonnet-4-6",
				Models: []string{"claude-sonnet-4-6"}, Priority: 1, Enabled: true,
			},
		},
	})
	gwDial := httptest.NewServer(srvDial.Handler())
	defer gwDial.Close()
	_, _, _ = mustDoJSON(t, gwDial.URL+"/v1/messages?key=gw-super-secret-token", nil, map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 16,
		"messages":   []any{map[string]any{"role": "user", "content": "hi"}},
	})
	hResp, herr := http.Get(gwDial.URL + "/health")
	if herr != nil {
		t.Fatalf("GET /health failed: %v", herr)
	}
	hBody, _ := io.ReadAll(hResp.Body)
	hResp.Body.Close()
	if strings.Contains(string(hBody), "gw-super-secret-token") {
		t.Fatalf("/health leaked gateway secret in LastError: %s", hBody)
	}

	// 5. Zstd decompression rejects payloads exceeding maxGatewayBodyBytes cleanly without OOM.
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	bombPlain := bytes.Repeat([]byte("A"), maxGatewayBodyBytes+4096)
	bombZstd := enc.EncodeAll(bombPlain, nil)
	enc.Close()
	zReq := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(bombZstd))
	zReq.Header.Set("Content-Encoding", "zstd")
	if _, rerr := readGatewayRequestBody(zReq); rerr != errGatewayBodyTooLarge {
		t.Fatalf("expected errGatewayBodyTooLarge for zstd bomb, got %v", rerr)
	}
}

func TestGatewayProtocolTranslationEdgeCases(t *testing.T) {
	t.Parallel()

	// #4: Claude web_search preserves allowed_domains + user_location and fail-closed skips blocked_domains / max_uses.
	wsReq, err := AnthropicToOpenAIResponsesReq([]byte(`{
		"model":"gpt-5",
		"messages":[{"role":"user","content":"search"}],
		"tools":[
			{"type":"web_search_20250305","name":"web_search","allowed_domains":["docs.go.dev"],"user_location":{"type":"approximate","country":"US"}},
			{"type":"web_search_20250305","name":"web_search_blocked","blocked_domains":["evil.example"]},
			{"type":"web_search_20250305","name":"web_search_capped","max_uses":2}
		]
	}`), "gpt-5", false)
	if err != nil {
		t.Fatalf("AnthropicToOpenAIResponsesReq web_search failed: %v", err)
	}
	var wsDoc map[string]any
	if err := json.Unmarshal(wsReq, &wsDoc); err != nil {
		t.Fatal(err)
	}
	wsTools := asSlice(wsDoc["tools"])
	if len(wsTools) != 1 {
		t.Fatalf("expected only 1 safe web_search tool (skipping blocked_domains & max_uses), got %s", wsReq)
	}
	ws0 := asMap(wsTools[0])
	filters := asMap(ws0["filters"])
	loc := asMap(ws0["user_location"])
	if len(asSlice(filters["allowed_domains"])) != 1 || asString(loc["country"]) != "US" {
		t.Fatalf("expected allowed_domains & user_location preserved, got %s", wsReq)
	}

	// #5: Gemini ANY + multi-tool allowedFunctionNames filters Claude tools to whitelist only.
	gemWL, err := GeminiToAnthropicReq([]byte(`{
		"contents":[{"role":"user","parts":[{"text":"run"}]}],
		"tools":[{"functionDeclarations":[
			{"name":"read_file","parameters":{"type":"OBJECT"}},
			{"name":"search_code","parameters":{"type":"OBJECT"}},
			{"name":"delete_file","parameters":{"type":"OBJECT"}}
		]}],
		"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["read_file","search_code"]}}
	}`), "claude-sonnet-4-6", false)
	if err != nil {
		t.Fatalf("GeminiToAnthropicReq whitelist failed: %v", err)
	}
	if strings.Contains(string(gemWL), `"delete_file"`) || !strings.Contains(string(gemWL), `"read_file"`) || !strings.Contains(string(gemWL), `"search_code"`) {
		t.Fatalf("Gemini multi-tool whitelist failed to drop disallowed tool: %s", gemWL)
	}

	// #8: collectResponsesSSEToJSON assembles forced-stream Codex SSE back into standard JSON.
	codexSSE := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_codex_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}]}}\n\n"
	aggJSON, err := collectResponsesSSEToJSON(strings.NewReader(codexSSE))
	if err != nil || !strings.Contains(string(aggJSON), `"id":"resp_codex_1"`) {
		t.Fatalf("collectResponsesSSEToJSON failed: err=%v json=%s", err, aggJSON)
	}

	// #9: Cross-vendor reasoning signature isolation & round-trip.
	// 9a: Responses encrypted_content -> Anthropic signature (rs_enc:...) -> Responses restores encrypted_content,
	// while native Claude signature is NOT sent as OpenAI encrypted_content.
	respWithEnc := []byte(`{"id":"r1","model":"gpt-5","status":"completed","output":[
		{"type":"reasoning","summary":[{"type":"summary_text","text":"think"}],"encrypted_content":"enc_openai_blob"},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}
	]}`)
	anthFromResp, _, err := OpenAIResponsesToAnthropicResp(respWithEnc, "gpt-5")
	if err != nil {
		t.Fatalf("OpenAIResponsesToAnthropicResp failed: %v", err)
	}
	if !strings.Contains(string(anthFromResp), responsesEncryptedSigPrefix+"enc_openai_blob") {
		t.Fatalf("expected rs_enc-tagged signature in Anthropic response: %s", anthFromResp)
	}
	roundTripRespReq, err := AnthropicToOpenAIResponsesReq([]byte(`{
		"model":"gpt-5",
		"messages":[
			{"role":"user","content":"q"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"t1","signature":"`+responsesEncryptedSigPrefix+`enc_openai_blob"},
				{"type":"thinking","thinking":"t2","signature":"native_claude_sig_must_not_leak"},
				{"type":"text","text":"a"}
			]},
			{"role":"user","content":"next"}
		]
	}`), "gpt-5", false)
	if err != nil {
		t.Fatalf("AnthropicToOpenAIResponsesReq round-trip failed: %v", err)
	}
	if !strings.Contains(string(roundTripRespReq), `"encrypted_content":"enc_openai_blob"`) || strings.Contains(string(roundTripRespReq), "native_claude_sig_must_not_leak") {
		t.Fatalf("cross-vendor signature isolation failed in Anthropic->Responses: %s", roundTripRespReq)
	}
	// 9b: Anthropic thinking signature -> Responses encrypted_content (anth_sig:...) -> Anthropic restores thinking,
	// while raw OpenAI encrypted_content is ignored.
	respFromAnth, _, err := AnthropicToResponsesResp([]byte(`{
		"id":"msg_9","type":"message","role":"assistant","model":"claude-sonnet-4-6","stop_reason":"end_turn",
		"content":[{"type":"thinking","thinking":"deep","signature":"anth_real_sig"},{"type":"text","text":"ans"}]
	}`), "claude-sonnet-4-6")
	if err != nil {
		t.Fatalf("AnthropicToResponsesResp failed: %v", err)
	}
	if !strings.Contains(string(respFromAnth), anthropicNativeSigPrefix+"anth_real_sig") {
		t.Fatalf("expected anth_sig-tagged encrypted_content: %s", respFromAnth)
	}
	anthTurn2, err := ResponsesToAnthropicReq([]byte(`{
		"model":"claude-sonnet-4-6",
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"q"}]},
			{"type":"reasoning","summary":[{"type":"summary_text","text":"deep"}],"encrypted_content":"`+anthropicNativeSigPrefix+`anth_real_sig"},
			{"type":"reasoning","summary":[{"type":"summary_text","text":"foreign"}],"encrypted_content":"raw_openai_encrypted_blob"},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ans"}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"follow"}]}
		]
	}`), "claude-sonnet-4-6")
	if err != nil {
		t.Fatalf("ResponsesToAnthropicReq reasoning round-trip failed: %v", err)
	}
	if !strings.Contains(string(anthTurn2), `"signature":"anth_real_sig"`) || strings.Contains(string(anthTurn2), "raw_openai_encrypted_blob") {
		t.Fatalf("cross-vendor signature isolation failed in Responses->Anthropic: %s", anthTurn2)
	}

	// #10: custom_tool_call Turn 1 -> Turn 2 stays custom_tool_call / custom_tool_call_output with raw input via stateless marker,
	// with ZERO cross-session pollution when another session reuses the same bare call_id for a normal function tool.
	turn1Anth, _, err := OpenAIResponsesToAnthropicResp([]byte(`{
		"id":"r_ct","model":"gpt-5","status":"completed",
		"output":[{"type":"custom_tool_call","call_id":"call_patch_99","name":"apply_patch","input":"*** Begin Patch"}]
	}`), "gpt-5")
	if err != nil {
		t.Fatalf("Turn 1 custom_tool_call resp failed: %v", err)
	}
	var turn1Doc map[string]any
	if err := json.Unmarshal(turn1Anth, &turn1Doc); err != nil {
		t.Fatal(err)
	}
	turn1Blocks := asSlice(turn1Doc["content"])
	if len(turn1Blocks) != 1 {
		t.Fatalf("expected 1 tool_use block, got %s", turn1Anth)
	}
	turn1ID := asString(asMap(turn1Blocks[0])["id"])
	if turn1ID != encodeResponsesCustomCallID("call_patch_99") {
		t.Fatalf("expected marked custom tool_use.id, got %q", turn1ID)
	}

	ctTurn2, err := AnthropicToOpenAIResponsesReq([]byte(`{
		"model":"gpt-5",
		"tools":[{"type":"custom","name":"normal_bash","input_schema":{"type":"object","properties":{"cmd":{"type":"string"}}}}],
		"messages":[
			{"role":"user","content":"patch it"},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"`+turn1ID+`","name":"apply_patch","input":{"input":"*** Begin Patch"}},
				{"type":"tool_use","id":"call_patch_99","name":"normal_bash","input":{"cmd":"ls"}}
			]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"`+turn1ID+`","content":"patched ok"},
				{"type":"tool_result","tool_use_id":"call_patch_99","content":"file.go"}
			]}
		]
	}`), "gpt-5", false)
	if err != nil {
		t.Fatalf("Turn 2 custom_tool_call req failed: %v", err)
	}
	sCT2 := string(ctTurn2)
	if !strings.Contains(sCT2, `"type":"custom_tool_call"`) ||
		!strings.Contains(sCT2, `"call_id":"call_patch_99"`) ||
		strings.Contains(sCT2, responsesCustomToolIDMarker) ||
		!strings.Contains(sCT2, `"input":"*** Begin Patch"`) ||
		!strings.Contains(sCT2, `"type":"custom_tool_call_output"`) ||
		!strings.Contains(sCT2, `"type":"function_call"`) ||
		!strings.Contains(sCT2, `"type":"function_call_output"`) {
		t.Fatalf("custom_tool_call / zero-pollution function_call round-trip mismatch: %s", sCT2)
	}

	// #11: incomplete status takes precedence over hasToolUse (never marks truncated/filtered tool call as tool_use).
	incResp, _, err := OpenAIResponsesToAnthropicResp([]byte(`{
		"id":"r_inc","model":"gpt-5","status":"incomplete",
		"incomplete_details":{"reason":"max_output_tokens"},
		"output":[{"type":"function_call","call_id":"call_cut","name":"write_file","arguments":"{\"a\":"}]
	}`), "gpt-5")
	if err != nil {
		t.Fatalf("incomplete Responses resp failed: %v", err)
	}
	if !strings.Contains(string(incResp), `"stop_reason":"max_tokens"`) {
		t.Fatalf("expected stop_reason=max_tokens for incomplete tool call, got %s", incResp)
	}
	cfResp, _, err := OpenAIResponsesToAnthropicResp([]byte(`{
		"id":"r_cf","model":"gpt-5","status":"incomplete",
		"incomplete_details":{"reason":"content_filter"},
		"output":[{"type":"function_call","call_id":"call_cf","name":"run","arguments":"{}"}]
	}`), "gpt-5")
	if err != nil {
		t.Fatalf("content_filter Responses resp failed: %v", err)
	}
	if !strings.Contains(string(cfResp), `"stop_reason":"refusal"`) {
		t.Fatalf("expected stop_reason=refusal for content_filter tool call, got %s", cfResp)
	}

	// #14: Gemini->Anthropic preserves text/standalone thoughtSignature, reads snake_case thought_signature, skips unsigned thinking.
	gemSigResp, _, err := GeminiToAnthropicResp([]byte(`{
		"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[
			{"text":"hello","thoughtSignature":"sig_text_1"},
			{"text":"","thoughtSignature":"sig_empty_2"}
		]}}]
	}`), "gemini-2.5-pro")
	if err != nil {
		t.Fatalf("GeminiToAnthropicResp signature preservation failed: %v", err)
	}
	if !strings.Contains(string(gemSigResp), `"signature":"gem_text:sig_text_1"`) || !strings.Contains(string(gemSigResp), `"signature":"gem_part:sig_empty_2"`) {
		t.Fatalf("Gemini->Anthropic dropped text/standalone signatures: %s", gemSigResp)
	}
	gemInReq, err := GeminiToAnthropicReq([]byte(`{
		"contents":[
			{"role":"user","parts":[{"text":"hi"}]},
			{"role":"model","parts":[
				{"thought":true,"text":"unsigned internal thought"},
				{"thought":true,"text":"signed thought","thought_signature":"snake_sig_1"},
				{"text":"reply"}
			]},
			{"role":"user","parts":[{"text":"next"}]}
		]
	}`), "claude-sonnet-4-6", false)
	if err != nil {
		t.Fatalf("GeminiToAnthropicReq thought_signature failed: %v", err)
	}
	if strings.Contains(string(gemInReq), "unsigned internal thought") || !strings.Contains(string(gemInReq), `"signature":"snake_sig_1"`) {
		t.Fatalf("GeminiToAnthropicReq unsigned filter / snake_case thought_signature failed: %s", gemInReq)
	}

	// #16: "kiro" alias resolves stream translator cleanly.
	if fn, err := resolveStreamTranslator(appcfg.ProtocolAnthropicMessages, appcfg.Protocol("kiro"), nil); err != nil || fn == nil {
		t.Fatalf("resolveStreamTranslator failed for kiro alias: fn=%v err=%v", fn != nil, err)
	}
}

func TestGatewaySecondReviewRealChainRegressions(t *testing.T) {
	t.Parallel()

	// #4 & #5: Codex SSE minimal response.completed (only id!) assembles output_item.done & returns immediately without waiting for EOF.
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() {
		_, _ = io.WriteString(pw,
			"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Hello\"}],\"phase\":\"commentary\"}}\n\n"+
				"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_42\",\"name\":\"run_cmd\",\"arguments\":\"{\\\"cmd\\\":\\\"ls\\\"}\"}}\n\n"+
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_min_1\"}}\n\n",
		)
		// Intentionally do NOT close pw to simulate keep-alive open connection after response.completed!
	}()
	type aggRes struct {
		raw []byte
		err error
	}
	ch := make(chan aggRes, 1)
	go func() {
		b, err := collectResponsesSSEToJSON(pr)
		ch <- aggRes{b, err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("collectResponsesSSEToJSON failed: %v", res.err)
		}
		var doc map[string]any
		if err := json.Unmarshal(res.raw, &doc); err != nil {
			t.Fatal(err)
		}
		outs := asSlice(doc["output"])
		if asString(doc["id"]) != "resp_min_1" || len(outs) != 2 ||
			!strings.Contains(string(res.raw), `"text":"Hello"`) ||
			!strings.Contains(string(res.raw), `"call_id":"call_42"`) {
			t.Fatalf("Codex minimal response.completed lost output items: %s", res.raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("collectResponsesSSEToJSON hung waiting for EOF after response.completed")
	}

	// #6: Gemini VALIDATED mode -> Claude tool_choice=auto (NOT forced tool/any) while keeping thinking enabled & whitelist enforced.
	valReq, err := GeminiToAnthropicReq([]byte(`{
		"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"generationConfig":{"thinkingConfig":{"thinkingBudget":4096}},
		"tools":[{"functionDeclarations":[
			{"name":"read_file","parameters":{"type":"OBJECT"}},
			{"name":"delete_all","parameters":{"type":"OBJECT"}}
		]}],
		"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED","allowedFunctionNames":["read_file"]}}
	}`), "claude-sonnet-4-6", false)
	if err != nil {
		t.Fatalf("GeminiToAnthropicReq VALIDATED failed: %v", err)
	}
	sVal := string(valReq)
	if !strings.Contains(sVal, `"tool_choice":{"type":"auto"}`) || !strings.Contains(sVal, `"thinking"`) ||
		strings.Contains(sVal, `"delete_all"`) || !strings.Contains(sVal, `"read_file"`) {
		t.Fatalf("Gemini VALIDATED must map to auto + keep thinking + enforce whitelist: %s", sVal)
	}

	// #7: Claude web_search forced tool_choice maps to {"type":"web_search"} when allowed, and fails when unavailable.
	wsForcedOK, err := AnthropicToOpenAIResponsesReq([]byte(`{
		"model":"gpt-5",
		"messages":[{"role":"user","content":"search"}],
		"tools":[{"type":"web_search_20250305","name":"web_search","allowed_domains":["go.dev"]}],
		"tool_choice":{"type":"tool","name":"web_search"}
	}`), "gpt-5", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wsForcedOK), `"tool_choice":{"type":"web_search"}`) {
		t.Fatalf("expected hosted web_search tool_choice, got %s", wsForcedOK)
	}
	wsForcedSkipped, err := AnthropicToOpenAIResponsesReq([]byte(`{
		"model":"gpt-5",
		"messages":[{"role":"user","content":"search"}],
		"tools":[{"type":"web_search_20250305","name":"web_search","blocked_domains":["bad.example"]}],
		"tool_choice":{"type":"tool","name":"web_search"}
	}`), "gpt-5", false)
	if err != errForcedToolUnavailable || wsForcedSkipped != nil {
		t.Fatalf("expected rejection for forced skipped tool, got %s %v", wsForcedSkipped, err)
	}
	// #8: Gemini signed text part + functionCall AND trailing standalone signature round-trip back to exact Gemini parts.
	gemTurn1, _, err := GeminiToAnthropicResp([]byte(`{
		"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[
			{"text":"let me check","thoughtSignature":"sig_text_exact"},
			{"functionCall":{"id":"fc_1","name":"ls","args":{}},"thoughtSignature":"sig_fc_exact"}
		]}}]
	}`), "gemini-3-pro")
	if err != nil {
		t.Fatal(err)
	}
	var gemTurn1Doc map[string]any
	if err := json.Unmarshal(gemTurn1, &gemTurn1Doc); err != nil {
		t.Fatal(err)
	}
	turn2AnthBody, _ := json.Marshal(map[string]any{
		"model": "gemini-3-pro",
		"messages": []any{
			map[string]any{"role": "user", "content": "q"},
			map[string]any{"role": "assistant", "content": gemTurn1Doc["content"]},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": asString(asMap(asSlice(gemTurn1Doc["content"])[2])["id"]), "content": "ok"},
			}},
		},
	})
	gemTurn2, err := AnthropicToGeminiReq(turn2AnthBody, "gemini-3-pro")
	if err != nil {
		t.Fatal(err)
	}
	var gemTurn2Doc map[string]any
	if err := json.Unmarshal(gemTurn2, &gemTurn2Doc); err != nil {
		t.Fatal(err)
	}
	modelParts := asSlice(asMap(asSlice(gemTurn2Doc["contents"])[1])["parts"])
	if len(modelParts) != 2 ||
		asString(asMap(modelParts[0])["text"]) != "let me check" ||
		asString(asMap(modelParts[0])["thoughtSignature"]) != "sig_text_exact" ||
		asString(asMap(modelParts[1])["thoughtSignature"]) != "sig_fc_exact" {
		t.Fatalf("Gemini signed text + functionCall round-trip misplaced signatures: %s", gemTurn2)
	}
	// Trailing standalone signature without any tool calls must survive round-trip.
	gemTrail1, _, err := GeminiToAnthropicResp([]byte(`{
		"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[
			{"text":"final answer"},
			{"text":"","thoughtSignature":"sig_trailing_only"}
		]}}]
	}`), "gemini-3-pro")
	if err != nil {
		t.Fatal(err)
	}
	var gemTrail1Doc map[string]any
	_ = json.Unmarshal(gemTrail1, &gemTrail1Doc)
	trailReqBody, _ := json.Marshal(map[string]any{
		"model": "gemini-3-pro",
		"messages": []any{
			map[string]any{"role": "user", "content": "q"},
			map[string]any{"role": "assistant", "content": gemTrail1Doc["content"]},
			map[string]any{"role": "user", "content": "follow"},
		},
	})
	gemTrail2, err := AnthropicToGeminiReq(trailReqBody, "gemini-3-pro")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gemTrail2), `"thoughtSignature":"sig_trailing_only"`) {
		t.Fatalf("Gemini trailing standalone thoughtSignature lost on Turn 2: %s", gemTrail2)
	}

	// #9: Intermediate Gemini -> Anthropic -> Responses must NOT stamp anth_sig: onto Gemini signatures!
	gemUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"candidates": []any{map[string]any{
				"finishReason": "STOP",
				"content": map[string]any{
					"role": "model",
					"parts": []any{
						map[string]any{"thought": true, "text": "gem plan", "thoughtSignature": "gemini_native_sig_xyz"},
						map[string]any{"text": "gem reply"},
					},
				},
			}},
		})
	}))
	defer gemUp.Close()
	srvPipe := NewServer()
	srvPipe.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{{
			ID: "up-gem", Name: "Gem", Protocol: appcfg.ProtocolGemini,
			BaseURL: gemUp.URL, APIKey: "k", DefaultModel: "gemini-2.5-pro",
			Models: []string{"gemini-2.5-pro"}, Priority: 1, Enabled: true,
		}},
	})
	gwPipe := httptest.NewServer(srvPipe.Handler())
	defer gwPipe.Close()
	stPipe, _, bodyPipe := mustDoJSON(t, gwPipe.URL+"/v1/responses", nil, map[string]any{
		"model": "gemini-2.5-pro",
		"input": "hi",
	})
	if stPipe != http.StatusOK || strings.Contains(string(bodyPipe), anthropicNativeSigPrefix) {
		t.Fatalf("Gemini->Anthropic->Responses wrongly stamped anth_sig: status=%d body=%s", stPipe, bodyPipe)
	}
	// Streaming Kiro -> Anthropic -> Responses must also NOT stamp anth_sig: onto Kiro thinking signatures.
	kiroSigFrame, _ := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
		Headers: []kiro.EventStreamHeader{
			kiro.StringHeader(":message-type", "event"),
			kiro.StringHeader(":event-type", "reasoningContentEvent"),
			kiro.StringHeader(":content-type", "application/json"),
		},
		Payload: []byte(`{"text":"kiro thought","signature":"kiro_native_sig_9"}`),
	})
	kiroTextFrame, _ := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
		Headers: []kiro.EventStreamHeader{
			kiro.StringHeader(":message-type", "event"),
			kiro.StringHeader(":event-type", "assistantResponseEvent"),
			kiro.StringHeader(":content-type", "application/json"),
		},
		Payload: []byte(`{"content":"kiro ans"}`),
	})
	kiroStopFrame, _ := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
		Headers: []kiro.EventStreamHeader{
			kiro.StringHeader(":message-type", "event"),
			kiro.StringHeader(":event-type", "messageStopEvent"),
			kiro.StringHeader(":content-type", "application/json"),
		},
		Payload: []byte(`{"stopReason":"END_TURN"}`),
	})
	var kiroStreamBuf bytes.Buffer
	kiroStreamBuf.Write(kiroSigFrame)
	kiroStreamBuf.Write(kiroTextFrame)
	kiroStreamBuf.Write(kiroStopFrame)
	kiroPipeRec := httptest.NewRecorder()
	trKiroResp, err := resolveStreamTranslator(appcfg.ProtocolOpenAIResponses, appcfg.ProtocolKiroEventStream, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := trKiroResp(bytes.NewReader(kiroStreamBuf.Bytes()), kiroPipeRec, nil, "claude-sonnet-4"); err != nil {
		t.Fatalf("Kiro->Responses stream failed: %v", err)
	}
	if strings.Contains(kiroPipeRec.Body.String(), anthropicNativeSigPrefix) {
		t.Fatalf("Kiro->Anthropic->Responses stream wrongly stamped anth_sig: %s", kiroPipeRec.Body.String())
	}

	// #11: Overlong 60-char custom_tool_call ID (>64 with marker -> shortened to adk_tc_) survives Server restart & restores exact original call_id!
	const longOrigCallID = "call_custom_0123456789_0123456789_0123456789_0123456789_abcd" // 60 chars (+10 marker = 70 > 64)
	var turn2UpstreamBody string
	turnNum := 0
	respCustomUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turnNum++
		raw, _ := io.ReadAll(r.Body)
		if turnNum == 1 {
			writeJSON(w, http.StatusOK, map[string]any{
				"id": "resp_long_1", "object": "response", "status": "completed", "model": "gpt-5",
				"output": []any{map[string]any{
					"id": "ctc_long", "type": "custom_tool_call", "status": "completed",
					"call_id": longOrigCallID, "name": "apply_patch", "input": "*** Begin Patch\n+ok\n*** End Patch",
				}},
				"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
			})
			return
		}
		turn2UpstreamBody = string(raw)
		writeJSON(w, http.StatusOK, map[string]any{
			"id": "resp_long_2", "object": "response", "status": "completed", "model": "gpt-5",
			"output": []any{map[string]any{
				"id": "msg_2", "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "applied"}},
			}},
			"usage": map[string]any{"input_tokens": 20, "output_tokens": 3},
		})
	}))
	defer respCustomUp.Close()

	storeDir := t.TempDir()
	mkSrv := func() *httptest.Server {
		s := NewServer()
		s.SetToolCallStore(&testToolCallStore{dir: storeDir})
		s.ReloadConfig(appcfg.GatewayConfig{
			Enabled: true,
			Upstreams: []appcfg.GatewayUpstream{{
				ID: "up-resp", Name: "Resp", Protocol: appcfg.ProtocolOpenAIResponses,
				BaseURL: respCustomUp.URL, APIKey: "sk-1", DefaultModel: "gpt-5",
				Models: []string{"gpt-5"}, Priority: 1, Enabled: true,
			}},
		})
		return httptest.NewServer(s.Handler())
	}
	gw1 := mkSrv()
	st1, _, b1 := mustDoJSON(t, gw1.URL+"/v1/messages", nil, map[string]any{
		"model": "gpt-5", "max_tokens": 64,
		"messages": []any{map[string]any{"role": "user", "content": "patch"}},
	})
	gw1.Close() // Simulate full gateway shutdown/restart before Turn 2!
	if st1 != http.StatusOK {
		t.Fatalf("Turn 1 long custom_tool_call failed: status=%d body=%s", st1, b1)
	}
	var resp1Doc map[string]any
	_ = json.Unmarshal(b1, &resp1Doc)
	shortID := asString(asMap(asSlice(resp1Doc["content"])[0])["id"])
	if !strings.HasPrefix(shortID, toolCallIDPrefix) || len(shortID) > maxToolCallIDLength {
		t.Fatalf("expected shortened adk_tc_ ID for 70-char custom call, got %q", shortID)
	}

	gw2 := mkSrv() // Brand new server instance reading only durable ToolCallStore
	defer gw2.Close()
	st2, _, b2 := mustDoJSON(t, gw2.URL+"/v1/messages", nil, map[string]any{
		"model": "gpt-5", "max_tokens": 64,
		"messages": []any{
			map[string]any{"role": "user", "content": "patch"},
			map[string]any{"role": "assistant", "content": resp1Doc["content"]},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": shortID, "content": "patch succeeded"},
			}},
		},
	})
	if st2 != http.StatusOK || !strings.Contains(string(b2), "applied") {
		t.Fatalf("Turn 2 restarted custom_tool_call failed: status=%d body=%s", st2, b2)
	}
	if !strings.Contains(turn2UpstreamBody, `"type":"custom_tool_call"`) ||
		!strings.Contains(turn2UpstreamBody, `"type":"custom_tool_call_output"`) ||
		!strings.Contains(turn2UpstreamBody, `"call_id":"`+longOrigCallID+`"`) ||
		!strings.Contains(turn2UpstreamBody, "*** Begin Patch\\n+ok\\n*** End Patch") {
		t.Fatalf("Turn 2 after restart failed to restore custom_tool_call + exact 60-char call_id: %s", turn2UpstreamBody)
	}

	// #13: StreamGeminiToAnthropic with reversed & repeated usageMetadata snapshots stays idempotent (125, not 100 or 150).
	gemSSE := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]}}],\"usageMetadata\":{\"toolUsePromptTokenCount\":25}}\n\n" +
		"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"!\"}]}}],\"usageMetadata\":{\"promptTokenCount\":100,\"toolUsePromptTokenCount\":25}}\n\n" +
		"data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[]}}],\"usageMetadata\":{\"toolUsePromptTokenCount\":25,\"candidatesTokenCount\":8}}\n\n"
	rec := httptest.NewRecorder()
	uStream, serr := StreamGeminiToAnthropic(strings.NewReader(gemSSE), rec, nil, "gemini-2.5-pro")
	if serr != nil || uStream.InputTokens != 125 || uStream.OutputTokens != 8 {
		t.Fatalf("StreamGeminiToAnthropic out-of-order/duplicate usage mismatch: usage=%+v err=%v", uStream, serr)
	}
}
