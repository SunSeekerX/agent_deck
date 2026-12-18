package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
)

// TestAuditGatewayAPIKeyAuthFailClosedAndHeaders 回归测试 #16：
// 启用鉴权后拒绝无 Key/错误 Key（401），空 Token 时默认拒绝（fail-closed），支持 Bearer / x-api-key / x-goog-api-key / ?key=，/health 保持开放。
func TestAuditGatewayAPIKeyAuthFailClosedAndHeaders(t *testing.T) {
	t.Parallel()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "msg_ok",
			"type":        "message",
			"role":        "assistant",
			"model":       "claude-sonnet-4-6",
			"content":     []any{map[string]any{"type": "text", "text": "authorized"}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 5, "output_tokens": 3},
		})
	}))
	defer up.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:     true,
		RequireAuth: true,
		AuthToken:   "", // fail-closed
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Anth", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: up.URL, APIKey: "sk-up", Priority: 1, Enabled: true},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// /health 不受鉴权阻塞
	resp, err := http.Get(gw.URL + "/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /health 200, got err=%v status=%v", err, resp)
	}
	_ = resp.Body.Close()

	payload := map[string]any{"model": "claude-sonnet-4-6", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}

	// fail-closed: 空 AuthToken 时一律 401
	if st, _, _ := mustDoJSON(t, gw.URL+"/v1/messages", map[string]string{"x-api-key": "anything"}, payload); st != http.StatusUnauthorized {
		t.Fatalf("expected 401 fail-closed when RequireAuth=true and AuthToken empty, got %d", st)
	}

	// 设置真实 Token
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:     true,
		RequireAuth: true,
		AuthToken:   "adk_secret_token_999",
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Anth", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: up.URL, APIKey: "sk-up", Priority: 1, Enabled: true},
		},
	})

	if st, _, _ := mustDoJSON(t, gw.URL+"/v1/messages", nil, payload); st != http.StatusUnauthorized {
		t.Fatalf("expected 401 without credentials, got %d", st)
	}
	if st, _, _ := mustDoJSON(t, gw.URL+"/v1/messages", map[string]string{"Authorization": "Bearer wrong"}, payload); st != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong bearer token, got %d", st)
	}

	for _, tc := range []struct {
		name    string
		url     string
		headers map[string]string
	}{
		{"x-api-key", gw.URL + "/v1/messages", map[string]string{"x-api-key": "adk_secret_token_999"}},
		{"bearer", gw.URL + "/v1/messages", map[string]string{"Authorization": "Bearer adk_secret_token_999"}},
		{"x-goog-api-key", gw.URL + "/v1/messages", map[string]string{"x-goog-api-key": "adk_secret_token_999"}},
		{"query-key", gw.URL + "/v1/messages?key=adk_secret_token_999", nil},
	} {
		if st, _, _ := mustDoJSON(t, tc.url, tc.headers, payload); st != http.StatusOK {
			t.Fatalf("auth method %s expected 200, got %d", tc.name, st)
		}
	}
}

// TestAuditStreamingErrorNotConvertedToCompleted 回归测试 #17：
// Anthropic 上游 SSE 报错事件转为 Responses 时必须输出 response.failed，绝不能补发 response.completed。
func TestAuditStreamingErrorNotConvertedToCompleted(t *testing.T) {
	t.Parallel()
	anthErrSSE := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_e1","role":"assistant","content":[],"model":"claude-sonnet-4-6","usage":{"input_tokens":10,"output_tokens":0}}}`,
		``,
		`event: error`,
		`data: {"type":"error","error":{"type":"overloaded_error","message":"upstream overloaded"}}`,
		``,
	}, "\n")

	rec := httptest.NewRecorder()
	_, err := StreamAnthropicToResponses(strings.NewReader(anthErrSSE), rec, nil, "gpt-5.4")
	if err == nil {
		t.Fatal("expected Go error returned when Anthropic SSE emits error event")
	}
	out := rec.Body.String()
	if strings.Contains(out, "response.completed") {
		t.Fatalf("upstream error was wrongly converted to response.completed:\n%s", out)
	}
	if !strings.Contains(out, "response.failed") || !strings.Contains(out, "upstream overloaded") {
		t.Fatalf("expected response.failed carrying upstream error message, got:\n%s", out)
	}

	// 反向：Responses 流式 response.failed 转 Anthropic 必须输出 event: error，不能正常结束
	respFailSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_f1","status":"in_progress"}}`,
		``,
		`event: response.failed`,
		`data: {"type":"response.failed","response":{"id":"resp_f1","status":"failed","error":{"code":"rate_limit","message":"quota exceeded"}}}`,
		``,
	}, "\n")

	arec := httptest.NewRecorder()
	_, err2 := StreamOpenAIResponsesToAnthropic(strings.NewReader(respFailSSE), arec, nil, "claude-sonnet-4-6")
	if err2 == nil {
		t.Fatal("expected Go error returned when Responses SSE emits response.failed")
	}
	aout := arec.Body.String()
	if !strings.Contains(aout, "event: error") || !strings.Contains(aout, "quota exceeded") {
		t.Fatalf("expected Anthropic error event, got:\n%s", aout)
	}
	if strings.Contains(aout, "event: message_stop") {
		t.Fatalf("failed Responses stream must not emit message_stop:\n%s", aout)
	}
}

// TestAuditParallelInterleavedToolCallsNoDeltaAfterStop 回归测试 #18：
// OpenAI Chat 流式并发交错输出 tool index 0 与 index 1 的增量参数时，绝不得在 content_block_stop(idx) 之后继续向 idx 发送 delta。
func TestAuditParallelInterleavedToolCallsNoDeltaAfterStop(t *testing.T) {
	t.Parallel()
	chatSSE := strings.Join([]string{
		`data: {"id":"chatcmpl-1","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a"}}]}}]}`,
		``,
		`data: {"id":"chatcmpl-1","model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b"}}]}}]}`,
		``,
		`data: {"id":"chatcmpl-1","model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":".go\"}"}}]}}]}`,
		``,
		`data: {"id":"chatcmpl-1","model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":".go\"}"}}]}}]}`,
		``,
		`data: {"id":"chatcmpl-1","model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":15}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	rec := httptest.NewRecorder()
	if _, err := StreamOpenAIChatToAnthropic(strings.NewReader(chatSSE), rec, nil, "claude-sonnet-4-6"); err != nil {
		t.Fatalf("StreamOpenAIChatToAnthropic failed: %v", err)
	}

	events := parseSSEOutput(t, rec.Body.Bytes())
	stopped := map[int]bool{}
	argsByIdx := map[int]string{}
	for _, ev := range events {
		var m map[string]any
		if err := json.Unmarshal([]byte(ev.Data), &m); err != nil {
			continue
		}
		typ := asString(m["type"])
		rawIdx, _ := asInt64(m["index"])
		idx := int(rawIdx)
		switch typ {
		case "content_block_stop":
			stopped[idx] = true
		case "content_block_delta":
			if stopped[idx] {
				t.Fatalf("protocol violation: received content_block_delta for already-stopped block index %d! full SSE:\n%s", idx, rec.Body.String())
			}
			if d, ok := m["delta"].(map[string]any); ok && asString(d["type"]) == "input_json_delta" {
				argsByIdx[idx] += asString(d["partial_json"])
			}
		}
	}
	if len(argsByIdx) != 2 {
		t.Fatalf("expected 2 complete tool_use blocks, got %+v\nSSE:\n%s", argsByIdx, rec.Body.String())
	}
	joined := argsByIdx[0] + "|" + argsByIdx[1]
	if !strings.Contains(joined, `{"path":"a.go"}`) || !strings.Contains(joined, `{"path":"b.go"}`) {
		t.Fatalf("expected complete reassembled JSON args for both tools, got %+v", argsByIdx)
	}
}

// TestAuditCodexCustomToolApplyPatchRoundTrip 回归测试 #19：
// Codex custom 工具（apply_patch）与 custom_tool_call/custom_tool_call_output 经过 Responses <-> Anthropic 互转不得静默丢失。
func TestAuditCodexCustomToolApplyPatchRoundTrip(t *testing.T) {
	t.Parallel()
	reqBody := map[string]any{
		"model": "gpt-5-codex",
		"tools": []any{
			map[string]any{
				"type":        "custom",
				"name":        "apply_patch",
				"description": "Apply a unified patch to files",
				"format":      map[string]any{"type": "grammar", "syntax": "lark"},
			},
		},
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "patch main.go"},
			map[string]any{"type": "custom_tool_call", "call_id": "call_p1", "name": "apply_patch", "input": "*** Begin Patch\n*** End Patch"},
			map[string]any{"type": "custom_tool_call_output", "call_id": "call_p1", "output": "patched ok"},
		},
	}

	reqRaw, _ := json.Marshal(reqBody)
	anthReqRaw, err := ResponsesToAnthropicReq(reqRaw, "claude-sonnet-4-6")
	if err != nil {
		t.Fatalf("ResponsesToAnthropicReq failed: %v", err)
	}
	anthReq, err := decodeJSONMap(anthReqRaw)
	if err != nil {
		t.Fatalf("decode anthReq failed: %v", err)
	}
	tools, _ := anthReq["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("expected custom tool apply_patch preserved in Anthropic tools, got %+v", anthReq["tools"])
	}
	firstTool, _ := tools[0].(map[string]any)
	if asString(firstTool["name"]) != "apply_patch" {
		t.Fatalf("expected apply_patch tool name, got %+v", firstTool)
	}

	// 验证 Anthropic 返回 apply_patch tool_use 转回 Responses 时还原为 custom_tool_call
	customNames := extractCustomToolNames(reqRaw)
	if !customNames["apply_patch"] {
		t.Fatalf("expected apply_patch extracted as custom tool name, got %+v", customNames)
	}
	anthResp := map[string]any{
		"id":          "msg_cp1",
		"role":        "assistant",
		"stop_reason": "tool_use",
		"content": []any{
			map[string]any{
				"type":  "tool_use",
				"id":    "call_p2",
				"name":  "apply_patch",
				"input": map[string]any{"input": "*** Begin Patch\n+hello\n*** End Patch"},
			},
		},
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 20},
	}
	anthRespRaw, _ := json.Marshal(anthResp)
	respOutRaw, _, err := anthropicToResponsesRespWithCustom(anthRespRaw, "gpt-5-codex", customNames, true)
	if err != nil {
		t.Fatalf("anthropicToResponsesRespWithCustom failed: %v", err)
	}
	respOut, err := decodeJSONMap(respOutRaw)
	if err != nil {
		t.Fatalf("decode respOut failed: %v", err)
	}
	items, _ := respOut["output"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 output item, got %+v", respOut)
	}
	item, _ := items[0].(map[string]any)
	if asString(item["type"]) != "custom_tool_call" || asString(item["name"]) != "apply_patch" || !strings.Contains(asString(item["input"]), "+hello") {
		t.Fatalf("expected custom_tool_call restored with raw patch input, got %+v", item)
	}
}

// TestAuditGemini3ThoughtSignatureCaptureAndRestore 回归测试 #20：
// Gemini 响应中的 functionCall.thoughtSignature 必须被记录并在下一轮请求转换回 Gemini 时完整回传。
func TestAuditGemini3ThoughtSignatureCaptureAndRestore(t *testing.T) {
	sig := "Cg10aG91Z2h0X3NpZ18xMjM0NTY="
	gemResp := map[string]any{
		"candidates": []any{
			map[string]any{
				"content": map[string]any{
					"role": "model",
					"parts": []any{
						map[string]any{
							"functionCall": map[string]any{
								"name": "get_weather",
								"args": map[string]any{"city": "Shanghai"},
							},
							"thoughtSignature": sig,
						},
					},
				},
				"finishReason": "STOP",
			},
		},
		"usageMetadata": map[string]any{"promptTokenCount": 12, "candidatesTokenCount": 8},
	}

	gemRespRaw, _ := json.Marshal(gemResp)
	anthRespRaw, _, err := GeminiToAnthropicResp(gemRespRaw, "gemini-3-pro")
	if err != nil {
		t.Fatalf("GeminiToAnthropicResp failed: %v", err)
	}
	anthResp, err := decodeJSONMap(anthRespRaw)
	if err != nil {
		t.Fatalf("decode anthResp failed: %v", err)
	}
	blocks, _ := anthResp["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("expected 1 tool_use block, got %+v", anthResp)
	}
	tu, _ := blocks[0].(map[string]any)
	tuID := asString(tu["id"])
	if tuID == "" {
		t.Fatal("expected generated tool_use id")
	}

	// 模拟下一轮 Anthropic 请求携带该 tool_use 历史回传给 Gemini
	nextAnthReq := map[string]any{
		"model": "gemini-3-pro",
		"messages": []any{
			map[string]any{"role": "user", "content": "weather?"},
			map[string]any{"role": "assistant", "content": []any{tu}},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": tuID, "content": "22C sunny"},
				},
			},
		},
	}
	nextAnthRaw, _ := json.Marshal(nextAnthReq)
	gemReqRaw, err := AnthropicToGeminiReq(nextAnthRaw, "gemini-3-pro")
	if err != nil {
		t.Fatalf("AnthropicToGeminiReq failed: %v", err)
	}
	if !strings.Contains(string(gemReqRaw), sig) {
		t.Fatalf("expected Gemini 3 thoughtSignature %q restored in outgoing Gemini request, got:\n%s", sig, string(gemReqRaw))
	}
}

// TestAuditInboundGeminiAndOpenAIChatCrossProtocolAndPerEnvModes 回归测试 #27 & #28
func TestAuditInboundGeminiAndOpenAIChatCrossProtocolAndPerEnvModes(t *testing.T) {
	t.Parallel()
	anthUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body, _ := decodeJSONMap(raw)
		if asBool(body["stream"]) {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":8,\"output_tokens\":0}}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"cross-proto-ok\"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
			_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
			_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "msg_x",
			"type":        "message",
			"role":        "assistant",
			"model":       "claude-sonnet-4-6",
			"content":     []any{map[string]any{"type": "text", "text": "cross-proto-json"}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 7, "output_tokens": 4},
		})
	}))
	defer anthUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:        true,
		EnableFailover: true,
		AgentModes: map[string]string{
			"windows:gemini":    string(appcfg.RouteRouting),
			"wsl:ubuntu:gemini": string(appcfg.RouteDirect),
			"windows:chat":      string(appcfg.RouteRouting),
		},
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "up-anth", Name: "Anthropic", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: anthUpstream.URL, APIKey: "sk-ant", DefaultModel: "claude-sonnet-4-6", Priority: 1, Enabled: true},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// #28: 验证不同环境的同款 Agent 模式互相隔离
	if m := srv.router.RouteModeForAgent("windows:gemini", ""); m != appcfg.RouteRouting {
		t.Fatalf("expected windows:gemini=routing, got %s", m)
	}
	if m := srv.router.RouteModeForAgent("wsl:ubuntu:gemini", ""); m != appcfg.RouteDirect {
		t.Fatalf("expected wsl:ubuntu:gemini=direct, got %s", m)
	}

	// #27a: Gemini 入站 -> Anthropic 上游（非流式）
	st, _, body := mustDoJSON(t, gw.URL+"/proxy/windows:gemini/v1beta/models/gemini-2.5-pro:generateContent", nil, map[string]any{
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hello"}}},
		},
	})
	if st != http.StatusOK || !strings.Contains(string(body), "cross-proto-json") {
		t.Fatalf("expected Gemini -> Anthropic non-streaming 200 with translated candidates, got %d: %s", st, string(body))
	}

	// #27b: Gemini 入站 -> Anthropic 上游（流式）
	stS, _, bodyS := mustDoJSON(t, gw.URL+"/proxy/windows:gemini/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil, map[string]any{
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "stream hello"}}},
		},
	})
	if stS != http.StatusOK || !strings.Contains(string(bodyS), "cross-proto-ok") {
		t.Fatalf("expected Gemini -> Anthropic streaming 200, got %d: %s", stS, string(bodyS))
	}

	// #27c: OpenAI Chat 入站 -> Anthropic 上游（流式）
	stC, _, bodyC := mustDoJSON(t, gw.URL+"/proxy/windows:chat/v1/chat/completions", nil, map[string]any{
		"model":    "gpt-4o",
		"stream":   true,
		"messages": []any{map[string]any{"role": "user", "content": "hi chat"}},
	})
	if stC != http.StatusOK || !strings.Contains(string(bodyC), "cross-proto-ok") || !strings.Contains(string(bodyC), "[DONE]") {
		t.Fatalf("expected OpenAI Chat -> Anthropic streaming 200 with [DONE], got %d: %s", stC, string(bodyC))
	}
}
