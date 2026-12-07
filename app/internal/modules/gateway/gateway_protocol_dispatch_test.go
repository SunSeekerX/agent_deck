package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
