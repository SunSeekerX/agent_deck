package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/config"
)

// parseSSEOutput 解析测试响应中的全部 SSE 事件，便于校验标准事件链
func parseSSEOutput(t *testing.T, body []byte) []sseEvent {
	t.Helper()
	var events []sseEvent
	err := readSSEStream(bytes.NewReader(body), func(ev sseEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("解析 SSE 输出失败: %v", err)
	}
	return events
}

// mustDoJSON 向测试网关发送 POST JSON 请求并返回响应状态与正文
func mustDoJSON(t *testing.T, url string, headers map[string]string, payload any) (int, http.Header, []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化测试请求失败: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("构造 HTTP 请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求测试网关失败: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应体失败: %v", err)
	}
	return resp.StatusCode, resp.Header, body
}

// TestPassthroughAnthropicResponsesGemini 验证 Anthropic、Responses、Gemini 同协议透传与模型/认证头替换
func TestPassthroughAnthropicResponsesGemini(t *testing.T) {
	t.Parallel()
	// 1. 模拟 Anthropic 上游（含 /v1/messages 非流式、流式与 /v1/messages/count_tokens）
	var anthGotKey, anthGotVer, anthGotModel, anthGotSystem string
	anthUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anthGotKey = r.Header.Get("x-api-key")
		anthGotVer = r.Header.Get("anthropic-version")
		raw, _ := io.ReadAll(r.Body)
		body, _ := decodeJSONMap(raw)
		anthGotModel = asString(body["model"])
		anthGotSystem = asString(body["system"])

		if r.URL.Path == "/v1/messages/count_tokens" {
			writeJSON(w, http.StatusOK, map[string]any{"input_tokens": 42})
			return
		}
		if asBool(body["stream"]) {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_p1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello-anth\"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
			_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":7}}\n\n")
			_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "msg_pass",
			"type":        "message",
			"role":        "assistant",
			"model":       anthGotModel,
			"content":     []any{map[string]any{"type": "text", "text": "ok-anth"}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	defer anthUpstream.Close()

	// 2. 模拟 OpenAI Responses 上游
	var respGotAuth, respGotModel string
	respUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respGotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		body, _ := decodeJSONMap(raw)
		respGotModel = asString(body["model"])
		writeJSON(w, http.StatusOK, map[string]any{
			"id":     "resp_pass",
			"object": "response",
			"status": "completed",
			"model":  respGotModel,
			"output": []any{
				map[string]any{
					"id":      "msg_1",
					"type":    "message",
					"status":  "completed",
					"role":    "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": "ok-resp"}},
				},
			},
			"usage": map[string]any{"input_tokens": 15, "output_tokens": 8, "total_tokens": 23},
		})
	}))
	defer respUpstream.Close()

	// 3. 模拟 Gemini 上游
	var gemGotKey, gemGotPath, gemGotQuery string
	gemUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gemGotKey = r.Header.Get("x-goog-api-key")
		gemGotPath = r.URL.Path
		gemGotQuery = r.URL.RawQuery
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"gem-stream\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":9,\"candidatesTokenCount\":4}}\n\n")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"candidates": []any{
				map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "ok-gem"}}},
					"finishReason": "STOP",
				},
			},
			"usageMetadata": map[string]any{"promptTokenCount": 11, "candidatesTokenCount": 6},
		})
	}))
	defer gemUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:        true,
		EnableFailover: true,
		AgentModes: map[string]string{
			"claude": string(appcfg.RouteDirect),
			"codex":  string(appcfg.RouteDirect),
			"gemini": string(appcfg.RouteDirect),
		},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:       "up-anth",
				Name:     "Anthropic Official",
				Protocol: appcfg.ProtocolAnthropicMessages,
				BaseURL:  anthUpstream.URL,
				APIKey:   "sk-ant-real",
				ModelMap: map[string]string{"claude-alias": "claude-sonnet-4-6"},
				Priority: 1,
				Enabled:  true,
			},
			{
				ID:       "up-resp",
				Name:     "OpenAI Responses",
				Protocol: appcfg.ProtocolOpenAIResponses,
				BaseURL:  respUpstream.URL,
				APIKey:   "sk-openai-real",
				ModelMap: map[string]string{"codex-alias": "gpt-5-codex"},
				Priority: 1,
				Enabled:  true,
			},
			{
				ID:       "up-gem",
				Name:     "Gemini Official",
				Protocol: appcfg.ProtocolGemini,
				BaseURL:  gemUpstream.URL,
				APIKey:   "AIza-real",
				ModelMap: map[string]string{"gemini-alias": "gemini-2.5-pro"},
				Priority: 1,
				Enabled:  true,
			},
		},
	})

	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// 验证 Anthropic 非流式透传（含保留 billing header 与模型映射）
	status, _, body := mustDoJSON(t, gw.URL+"/proxy/claude/v1/messages", map[string]string{
		"x-api-key": "dummy-client-key",
	}, map[string]any{
		"model":      "claude-alias",
		"max_tokens": 128,
		"system":     "x-anthropic-billing-header: cc_version=2.1.0;\n\nKeep on passthrough",
		"messages":   []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if status != http.StatusOK {
		t.Fatalf("Anthropic 透传状态异常: %d body=%s", status, string(body))
	}
	if anthGotKey != "sk-ant-real" || anthGotVer != "2023-06-01" || anthGotModel != "claude-sonnet-4-6" {
		t.Fatalf("Anthropic 透传头部或模型不匹配: key=%q ver=%q model=%q", anthGotKey, anthGotVer, anthGotModel)
	}
	if !strings.HasPrefix(anthGotSystem, "x-anthropic-billing-header:") {
		t.Fatalf("同协议 Anthropic 透传不应剥离计费头: %q", anthGotSystem)
	}

	// 验证 Anthropic count_tokens 透传
	status, _, body = mustDoJSON(t, gw.URL+"/proxy/claude/v1/messages/count_tokens", nil, map[string]any{
		"model":    "claude-alias",
		"messages": []any{map[string]any{"role": "user", "content": "count me"}},
	})
	if status != http.StatusOK || !strings.Contains(string(body), `"input_tokens":42`) {
		t.Fatalf("Anthropic count_tokens 透传失败: %d body=%s", status, string(body))
	}

	// 验证 Anthropic SSE 流式透传与 Usage 提取
	status, _, body = mustDoJSON(t, gw.URL+"/proxy/claude/v1/messages", nil, map[string]any{
		"model":      "claude-alias",
		"max_tokens": 128,
		"stream":     true,
		"messages":   []any{map[string]any{"role": "user", "content": "stream"}},
	})
	if status != http.StatusOK || !strings.Contains(string(body), "hello-anth") {
		t.Fatalf("Anthropic 流式透传失败: %d body=%s", status, string(body))
	}

	// 验证 OpenAI Responses 透传
	status, _, body = mustDoJSON(t, gw.URL+"/proxy/codex/v1/responses", nil, map[string]any{
		"model": "codex-alias",
		"input": "hello",
	})
	if status != http.StatusOK || respGotAuth != "Bearer sk-openai-real" || respGotModel != "gpt-5-codex" {
		t.Fatalf("Responses 透传校验失败: status=%d auth=%q model=%q body=%s", status, respGotAuth, respGotModel, string(body))
	}

	// 验证 Gemini 非流式与流式透传
	status, _, body = mustDoJSON(t, gw.URL+"/proxy/gemini/v1beta/models/gemini-alias:generateContent", nil, map[string]any{
		"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}},
	})
	if status != http.StatusOK || gemGotKey != "AIza-real" || gemGotPath != "/v1beta/models/gemini-2.5-pro:generateContent" {
		t.Fatalf("Gemini 非流式透传失败: status=%d key=%q path=%q body=%s", status, gemGotKey, gemGotPath, string(body))
	}

	status, _, body = mustDoJSON(t, gw.URL+"/proxy/gemini/v1beta/models/gemini-alias:streamGenerateContent?alt=sse", nil, map[string]any{
		"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "stream"}}}},
	})
	if status != http.StatusOK || gemGotPath != "/v1beta/models/gemini-2.5-pro:streamGenerateContent" || !strings.Contains(gemGotQuery, "alt=sse") || !strings.Contains(string(body), "gem-stream") {
		t.Fatalf("Gemini 流式透传失败: status=%d path=%q query=%q body=%s", status, gemGotPath, gemGotQuery, string(body))
	}

	stats := srv.Stats()
	if stats.SuccessRequests != 6 || stats.TotalInputTokens == 0 || stats.TotalOutputTokens == 0 {
		t.Fatalf("透传统计数据异常: %+v", stats)
	}
}

// TestAnthropicOpenAIChatTranslation 验证 Anthropic <-> OpenAI Chat 非流式与 SSE 流式双向转换（含 thinking 与 tool_calls）
func TestAnthropicOpenAIChatTranslation(t *testing.T) {
	t.Parallel()
	var capturedReq map[string]any
	openaiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		capturedReq, _ = decodeJSONMap(raw)

		if asBool(capturedReq["stream"]) {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			chunks := []string{
				`{"id":"chatcmpl_1","model":"gpt-5","choices":[{"index":0,"delta":{"reasoning_content":"step 1. "},"finish_reason":null}]}`,
				`{"id":"chatcmpl_1","model":"gpt-5","choices":[{"index":0,"delta":{"reasoning_content":"step 2."},"finish_reason":null}]}`,
				`{"id":"chatcmpl_1","model":"gpt-5","choices":[{"index":0,"delta":{"content":"Checking "},"finish_reason":null}]}`,
				`{"id":"chatcmpl_1","model":"gpt-5","choices":[{"index":0,"delta":{"content":"weather."},"finish_reason":null}]}`,
				`{"id":"chatcmpl_1","model":"gpt-5","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_w1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}`,
				`{"id":"chatcmpl_1","model":"gpt-5","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Shanghai\"}"}}]},"finish_reason":"tool_calls"}]}`,
				`{"id":"chatcmpl_1","model":"gpt-5","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":40,"completion_tokens_details":{"reasoning_tokens":15}}}`,
			}
			for _, c := range chunks {
				_, _ = io.WriteString(w, "data: "+c+"\n\n")
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"id":    "chatcmpl_nonstream",
			"model": "gpt-5",
			"choices": []any{
				map[string]any{
					"index": 0,
					"message": map[string]any{
						"role":              "assistant",
						"reasoning_content": "analyze tool",
						"content":           "Let me look that up.",
						"tool_calls": []any{
							map[string]any{
								"id":   "call_abc",
								"type": "function",
								"function": map[string]any{
									"name":      "get_weather",
									"arguments": `{"city":"Beijing"}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     80,
				"completion_tokens": 30,
				"prompt_tokens_details": map[string]any{
					"cached_tokens": 20,
				},
			},
		})
	}))
	defer openaiUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "up-chat",
				Name:         "OpenAI Chat",
				Protocol:     appcfg.ProtocolOpenAIChat,
				BaseURL:      openaiUpstream.URL,
				APIKey:       "sk-chat",
				DefaultModel: "gpt-5",
				Priority:     1,
				Enabled:      true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	reqPayload := map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 512,
		"system": []any{
			map[string]any{"type": "text", "text": "x-anthropic-billing-header: cc_version=2.1.119; cch=abc;\n\nYou are a concise assistant."},
		},
		"thinking": map[string]any{"type": "enabled", "budget_tokens": 10000},
		"messages": []any{
			map[string]any{"role": "user", "content": "Weather in Beijing?"},
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "call_prev", "name": "get_weather", "input": map[string]any{"city": "Tokyo"}},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": "call_prev", "content": "22C sunny"},
					map[string]any{"type": "text", "text": "Now check Beijing."},
				},
			},
		},
		"tools": []any{
			map[string]any{
				"name":         "get_weather",
				"description":  "Query weather",
				"input_schema": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
			},
		},
	}

	// 1. 非流式校验
	status, _, body := mustDoJSON(t, gw.URL+"/v1/messages", nil, reqPayload)
	if status != http.StatusOK {
		t.Fatalf("Anthropic->Chat 非流式失败: %d body=%s", status, string(body))
	}
	// 验证出站剥离首行 billing header，且 gpt-5 使用 max_completion_tokens + reasoning_effort
	msgs := asSlice(capturedReq["messages"])
	if len(msgs) < 4 {
		t.Fatalf("转换后的 Chat messages 数量不足: %d", len(msgs))
	}
	sysMsg := asMap(msgs[0])
	if asString(sysMsg["role"]) != "system" || asString(sysMsg["content"]) != "You are a concise assistant." {
		t.Fatalf("系统提示词剥离 billing header 失败: %+v", sysMsg)
	}
	if _, hasOld := capturedReq["max_tokens"]; hasOld {
		t.Fatalf("gpt-5 不应输出 max_tokens")
	}
	if maxComp, ok := asInt64(capturedReq["max_completion_tokens"]); !ok || maxComp != 512 {
		t.Fatalf("gpt-5 必须输出 max_completion_tokens=512，实际: %v", capturedReq["max_completion_tokens"])
	}
	if asString(capturedReq["reasoning_effort"]) != "medium" {
		t.Fatalf("budget_tokens=10000 应映射为 reasoning_effort=medium，实际: %v", capturedReq["reasoning_effort"])
	}
	foundRoleTool := false
	for _, m := range msgs {
		mm := asMap(m)
		if asString(mm["role"]) == "tool" && asString(mm["tool_call_id"]) == "call_prev" {
			foundRoleTool = true
		}
	}
	if !foundRoleTool {
		t.Fatalf("tool_result 未正确拆分为 role=tool 消息: %+v", msgs)
	}

	respObj, err := decodeJSONMap(body)
	if err != nil {
		t.Fatalf("解析 Anthropic 响应失败: %v", err)
	}
	if asString(respObj["stop_reason"]) != "tool_use" {
		t.Fatalf("stop_reason 应为 tool_use，实际: %v", respObj["stop_reason"])
	}
	contentBlocks := asSlice(respObj["content"])
	if len(contentBlocks) != 3 {
		t.Fatalf("期望 3 个块 (thinking/text/tool_use)，实际 %d: %s", len(contentBlocks), string(body))
	}
	if asString(asMap(contentBlocks[0])["type"]) != "thinking" ||
		asString(asMap(contentBlocks[1])["type"]) != "text" ||
		asString(asMap(contentBlocks[2])["type"]) != "tool_use" {
		t.Fatalf("响应块类型顺序异常: %+v", contentBlocks)
	}

	// 2. 流式校验（完整 Anthropic SSE 事件链）
	reqPayload["stream"] = true
	status, _, body = mustDoJSON(t, gw.URL+"/v1/messages", nil, reqPayload)
	if status != http.StatusOK {
		t.Fatalf("Anthropic->Chat 流式失败: %d body=%s", status, string(body))
	}
	events := parseSSEOutput(t, body)
	var gotThinking, gotText, gotToolJSON strings.Builder
	var hasMsgStart, hasMsgDelta, hasMsgStop bool
	stopCount := 0
	for _, ev := range events {
		switch ev.Event {
		case "message_start":
			hasMsgStart = true
		case "content_block_delta":
			m, _ := decodeJSONMap([]byte(ev.Data))
			d := asMap(m["delta"])
			switch asString(d["type"]) {
			case "thinking_delta":
				gotThinking.WriteString(asString(d["thinking"]))
			case "text_delta":
				gotText.WriteString(asString(d["text"]))
			case "input_json_delta":
				gotToolJSON.WriteString(asString(d["partial_json"]))
			}
		case "content_block_stop":
			stopCount++
		case "message_delta":
			hasMsgDelta = true
		case "message_stop":
			hasMsgStop = true
		}
	}
	if !hasMsgStart || !hasMsgDelta || !hasMsgStop || stopCount != 3 {
		t.Fatalf("Anthropic SSE 生命周期不完整: start=%v delta=%v stop=%v blockStops=%d", hasMsgStart, hasMsgDelta, hasMsgStop, stopCount)
	}
	if gotThinking.String() != "step 1. step 2." || gotText.String() != "Checking weather." || gotToolJSON.String() != `{"city":"Shanghai"}` {
		t.Fatalf("SSE 增量还原不一致: thinking=%q text=%q tool=%q", gotThinking.String(), gotText.String(), gotToolJSON.String())
	}
}

// TestAnthropicOpenAIResponsesTranslation 验证 Anthropic <-> OpenAI/Grok Responses 非流式与 SSE 流式转换（含 max_output_tokens >= 16）
func TestAnthropicOpenAIResponsesTranslation(t *testing.T) {
	t.Parallel()
	var capturedReq map[string]any
	respUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		capturedReq, _ = decodeJSONMap(raw)

		if asBool(capturedReq["stream"]) {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			events := []struct {
				ev   string
				data string
			}{
				{"response.created", `{"type":"response.created","response":{"id":"resp_s1","model":"gpt-5.4","status":"in_progress"}}`},
				{"response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","status":"in_progress","summary":[]}}`},
				{"response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"plan first"}`},
				{"response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"plan first"}]}}`},
				{"response.output_item.added", `{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}}`},
				{"response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":"Running tool."}`},
				{"response.output_item.done", `{"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Running tool."}]}}`},
				{"response.output_item.added", `{"type":"response.output_item.added","output_index":2,"item":{"id":"fc_1","type":"function_call","status":"in_progress","call_id":"call_r1","name":"read_file","arguments":""}}`},
				{"response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":2,"delta":"{\"path\":\"a.go\"}"}`},
				{"response.output_item.done", `{"type":"response.output_item.done","output_index":2,"item":{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_r1","name":"read_file","arguments":"{\"path\":\"a.go\"}"}}`},
				{"response.completed", `{"type":"response.completed","response":{"id":"resp_s1","status":"completed","usage":{"input_tokens":50,"output_tokens":25,"output_tokens_details":{"reasoning_tokens":10}}}}`},
			}
			for _, item := range events {
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", item.ev, item.data)
			}
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"id":     "resp_ns1",
			"object": "response",
			"status": "completed",
			"model":  "gpt-5.4",
			"output": []any{
				map[string]any{
					"id":      "rs_ns",
					"type":    "reasoning",
					"summary": []any{map[string]any{"type": "summary_text", "text": "deep thought"}},
				},
				map[string]any{
					"id":      "msg_ns",
					"type":    "message",
					"status":  "completed",
					"role":    "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": "Done"}},
				},
				map[string]any{
					"id":        "fc_ns",
					"type":      "function_call",
					"status":    "completed",
					"call_id":   "call_ns1",
					"name":      "read_file",
					"arguments": `{"path":"main.go"}`,
				},
			},
			"usage": map[string]any{
				"input_tokens":          60,
				"output_tokens":         20,
				"total_tokens":          80,
				"output_tokens_details": map[string]any{"reasoning_tokens": 8},
			},
		})
	}))
	defer respUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "up-resp",
				Name:         "OpenAI Responses",
				Protocol:     appcfg.ProtocolOpenAIResponses,
				BaseURL:      respUpstream.URL,
				APIKey:       "sk-resp",
				DefaultModel: "gpt-5.4",
				Priority:     1,
				Enabled:      true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// 发送 max_tokens=1 探测请求验证下限抬升至 16，并校验扁平 input 项与 reasoning.effort
	reqPayload := map[string]any{
		"model":      "claude-opus-4-6",
		"max_tokens": 1,
		"system":     "x-anthropic-billing-header: cc_version=2.1.0;\n\nSystem instructions.",
		"thinking":   map[string]any{"type": "enabled", "budget_tokens": 20000},
		"messages": []any{
			map[string]any{"role": "user", "content": "Inspect main.go"},
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "call_0", "name": "read_file", "input": map[string]any{"path": "go.mod"}},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": "call_0", "content": "module agent_deck"},
				},
			},
		},
		"tools": []any{
			map[string]any{
				"name":         "read_file",
				"description":  "Read a file",
				"input_schema": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
			},
		},
	}

	status, _, body := mustDoJSON(t, gw.URL+"/v1/messages", nil, reqPayload)
	if status != http.StatusOK {
		t.Fatalf("Anthropic->Responses 非流式失败: %d body=%s", status, string(body))
	}
	if maxOut, ok := asInt64(capturedReq["max_output_tokens"]); !ok || maxOut != 16 {
		t.Fatalf("max_tokens=1 必须抬升至 max_output_tokens=16，实际: %v", capturedReq["max_output_tokens"])
	}
	if asString(capturedReq["instructions"]) != "System instructions." {
		t.Fatalf("instructions 剥离 billing header 失败: %v", capturedReq["instructions"])
	}
	if reasoning := asMap(capturedReq["reasoning"]); asString(reasoning["effort"]) != "high" {
		t.Fatalf("reasoning.effort 应为 high，实际: %+v", reasoning)
	}
	inputs := asSlice(capturedReq["input"])
	if len(inputs) != 3 ||
		asString(asMap(inputs[0])["type"]) != "message" ||
		asString(asMap(inputs[1])["type"]) != "function_call" ||
		asString(asMap(inputs[2])["type"]) != "function_call_output" {
		t.Fatalf("扁平化 input 项结构异常: %+v", inputs)
	}

	respObj, _ := decodeJSONMap(body)
	blocks := asSlice(respObj["content"])
	if len(blocks) != 3 || asString(respObj["stop_reason"]) != "tool_use" {
		t.Fatalf("Responses->Anthropic 非流式转换结果异常: %s", string(body))
	}

	// 流式校验
	reqPayload["stream"] = true
	status, _, body = mustDoJSON(t, gw.URL+"/v1/messages", nil, reqPayload)
	if status != http.StatusOK {
		t.Fatalf("Anthropic->Responses 流式失败: %d body=%s", status, string(body))
	}
	events := parseSSEOutput(t, body)
	var thinkBuf, textBuf, argBuf strings.Builder
	for _, ev := range events {
		if ev.Event == "content_block_delta" {
			m, _ := decodeJSONMap([]byte(ev.Data))
			d := asMap(m["delta"])
			switch asString(d["type"]) {
			case "thinking_delta":
				thinkBuf.WriteString(asString(d["thinking"]))
			case "text_delta":
				textBuf.WriteString(asString(d["text"]))
			case "input_json_delta":
				argBuf.WriteString(asString(d["partial_json"]))
			}
		}
	}
	if thinkBuf.String() != "plan first" || textBuf.String() != "Running tool." || argBuf.String() != `{"path":"a.go"}` {
		t.Fatalf("Responses->Anthropic 流式内容不匹配: think=%q text=%q arg=%q", thinkBuf.String(), textBuf.String(), argBuf.String())
	}

	// 单独验证 Grok Responses 清理规则
	grokOut, err := AnthropicToOpenAIResponsesReq([]byte(`{"model":"claude","max_tokens":5,"system":"x-anthropic-billing-header: x;\n\nHi","thinking":{"type":"enabled","budget_tokens":8000},"messages":[{"role":"user","content":"yo"}]}`), "grok-4.5", true)
	if err != nil {
		t.Fatalf("Grok 请求转换失败: %v", err)
	}
	grokMap, _ := decodeJSONMap(grokOut)
	if maxOut, _ := asInt64(grokMap["max_output_tokens"]); maxOut != 16 {
		t.Fatalf("Grok max_output_tokens 下限未抬至 16: %v", grokMap["max_output_tokens"])
	}
	if asString(asMap(grokMap["reasoning"])["effort"]) != "medium" {
		t.Fatalf("Grok reasoning.effort 映射异常: %+v", grokMap["reasoning"])
	}
}

// TestAnthropicGeminiTranslation 验证 Anthropic <-> Gemini 非流式与 SSE 流式转换（含 thought 与 functionCall）
func TestAnthropicGeminiTranslation(t *testing.T) {
	t.Parallel()
	var capturedReq map[string]any
	var capturedKey, capturedPath string

	gemUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedKey = r.Header.Get("x-goog-api-key")
		capturedPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		capturedReq, _ = decodeJSONMap(raw)

		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			chunks := []string{
				`{"responseId":"gem_s1","modelVersion":"gemini-2.5-pro","candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"thinking silently"}]}}]}`,
				`{"responseId":"gem_s1","modelVersion":"gemini-2.5-pro","candidates":[{"content":{"role":"model","parts":[{"text":"Answer ready."}]}}]}`,
				`{"responseId":"gem_s1","modelVersion":"gemini-2.5-pro","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"fc_g1","name":"search","args":{"q":"go"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":40,"candidatesTokenCount":12,"thoughtsTokenCount":8}}`,
			}
			for _, c := range chunks {
				_, _ = io.WriteString(w, "data: "+c+"\n\n")
			}
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"responseId":   "gem_ns1",
			"modelVersion": "gemini-2.5-pro",
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role": "model",
						"parts": []any{
							map[string]any{"thought": true, "text": "chain of thought"},
							map[string]any{"text": "Let me search."},
							map[string]any{"functionCall": map[string]any{"id": "fc_ns", "name": "search", "args": map[string]any{"q": "agent_deck"}}},
						},
					},
					"finishReason": "STOP",
				},
			},
			"usageMetadata": map[string]any{
				"promptTokenCount":     55,
				"candidatesTokenCount": 14,
				"thoughtsTokenCount":   6,
			},
		})
	}))
	defer gemUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "up-gem",
				Name:         "Gemini",
				Protocol:     appcfg.ProtocolGemini,
				BaseURL:      gemUpstream.URL,
				APIKey:       "AIza-test",
				DefaultModel: "gemini-2.5-pro",
				Priority:     1,
				Enabled:      true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	reqPayload := map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 256,
		"system":     "x-anthropic-billing-header: cc_version=2.1;\n\nBe accurate.",
		"thinking":   map[string]any{"type": "enabled", "budget_tokens": 4096},
		"messages": []any{
			map[string]any{"role": "user", "content": "Find agent_deck"},
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "fc_prev", "name": "search", "input": map[string]any{"q": "prev"}},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": "fc_prev", "content": "found 1"},
				},
			},
		},
		"tools": []any{
			map[string]any{
				"name":        "search",
				"description": "Search docs",
				"input_schema": map[string]any{
					"$schema":              "https://json-schema.org/draft/2020-12/schema",
					"type":                 "object",
					"additionalProperties": false,
					"properties":           map[string]any{"q": map[string]any{"type": "string"}},
				},
			},
		},
	}

	// 1. 非流式校验
	status, _, body := mustDoJSON(t, gw.URL+"/v1/messages", nil, reqPayload)
	if status != http.StatusOK {
		t.Fatalf("Anthropic->Gemini 非流式失败: %d body=%s", status, string(body))
	}
	if capturedKey != "AIza-test" || capturedPath != "/v1beta/models/gemini-2.5-pro:generateContent" {
		t.Fatalf("Gemini 上游头或路径异常: key=%q path=%q", capturedKey, capturedPath)
	}
	// 验证官方 systemInstruction: {role:"user", parts:[...]}
	sysInst := asMap(capturedReq["systemInstruction"])
	if asString(sysInst["role"]) != "user" {
		t.Fatalf("Gemini systemInstruction 必须带 role=user: %+v", sysInst)
	}
	sysParts := asSlice(sysInst["parts"])
	if len(sysParts) == 0 || asString(asMap(sysParts[0])["text"]) != "Be accurate." {
		t.Fatalf("Gemini systemInstruction 内容异常: %+v", sysInst)
	}
	// 验证 tools: [{functionDeclarations:[...]}] 及 schema 清洗
	tools := asSlice(capturedReq["tools"])
	decls := asSlice(asMap(tools[0])["functionDeclarations"])
	if len(decls) != 1 || asString(asMap(decls[0])["name"]) != "search" {
		t.Fatalf("Gemini functionDeclarations 转换异常: %+v", tools)
	}
	params := asMap(asMap(decls[0])["parameters"])
	if _, hasSchema := params["$schema"]; hasSchema {
		t.Fatalf("Gemini schema 未清理 $schema 字段")
	}

	respObj, _ := decodeJSONMap(body)
	blocks := asSlice(respObj["content"])
	if len(blocks) != 3 ||
		asString(asMap(blocks[0])["type"]) != "thinking" ||
		asString(asMap(blocks[1])["type"]) != "text" ||
		asString(asMap(blocks[2])["type"]) != "tool_use" {
		t.Fatalf("Gemini->Anthropic 非流式内容块异常: %s", string(body))
	}
	uMap := asMap(respObj["usage"])
	if inTok, _ := asInt64(uMap["input_tokens"]); inTok != 55 {
		t.Fatalf("Gemini usage input_tokens 异常: %v", uMap)
	}
	if outTok, _ := asInt64(uMap["output_tokens"]); outTok != 20 {
		t.Fatalf("Gemini usage output_tokens 应合并 candidates+thoughts=20，实际: %v", uMap)
	}

	// 2. 流式校验
	reqPayload["stream"] = true
	status, _, body = mustDoJSON(t, gw.URL+"/v1/messages", nil, reqPayload)
	if status != http.StatusOK {
		t.Fatalf("Anthropic->Gemini 流式失败: %d body=%s", status, string(body))
	}
	events := parseSSEOutput(t, body)
	var thinkBuf, textBuf, toolBuf strings.Builder
	for _, ev := range events {
		if ev.Event == "content_block_delta" {
			m, _ := decodeJSONMap([]byte(ev.Data))
			d := asMap(m["delta"])
			switch asString(d["type"]) {
			case "thinking_delta":
				thinkBuf.WriteString(asString(d["thinking"]))
			case "text_delta":
				textBuf.WriteString(asString(d["text"]))
			case "input_json_delta":
				toolBuf.WriteString(asString(d["partial_json"]))
			}
		}
	}
	if thinkBuf.String() != "thinking silently" || textBuf.String() != "Answer ready." || toolBuf.String() != `{"q":"go"}` {
		t.Fatalf("Gemini->Anthropic 流式内容不匹配: think=%q text=%q tool=%q", thinkBuf.String(), textBuf.String(), toolBuf.String())
	}

	// 验证跨协议 count_tokens 本地估算兜底
	status, _, body = mustDoJSON(t, gw.URL+"/v1/messages/count_tokens", nil, map[string]any{
		"model":    "claude-sonnet-4-6",
		"messages": []any{map[string]any{"role": "user", "content": "estimate tokens"}},
	})
	if status != http.StatusOK || !strings.Contains(string(body), `"input_tokens"`) {
		t.Fatalf("跨协议 count_tokens 兜底失败: %d body=%s", status, string(body))
	}
}

// TestResponsesToAnthropicAndChatTranslation 验证 Responses <-> Anthropic 与 Responses <-> OpenAI Chat 非流式与 SSE 流式转换
func TestResponsesToAnthropicAndChatTranslation(t *testing.T) {
	t.Parallel()
	// 1. 模拟 Anthropic 上游（服务 Responses 下游）
	var anthReq map[string]any
	anthUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		anthReq, _ = decodeJSONMap(raw)
		if asBool(anthReq["stream"]) {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			lines := []string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"id":"msg_a1","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","usage":{"input_tokens":30,"output_tokens":0}}}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"think-anth"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":0}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hi-from-anth"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":1}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"run_cmd","input":{}}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\":\"ls\"}"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":2}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":18}}`,
				``,
				`event: message_stop`,
				`data: {"type":"message_stop"}`,
				``,
			}
			_, _ = io.WriteString(w, strings.Join(lines, "\n")+"\n")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":    "msg_a_ns",
			"type":  "message",
			"role":  "assistant",
			"model": "claude-sonnet-4-6",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "reason-ns"},
				map[string]any{"type": "text", "text": "hello-ns"},
				map[string]any{"type": "tool_use", "id": "toolu_ns", "name": "run_cmd", "input": map[string]any{"cmd": "pwd"}},
			},
			"stop_reason": "tool_use",
			"usage":       map[string]any{"input_tokens": 22, "output_tokens": 11},
		})
	}))
	defer anthUpstream.Close()

	// 2. 模拟 OpenAI Chat 上游（服务 Responses 下游）
	var chatReq map[string]any
	chatUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		chatReq, _ = decodeJSONMap(raw)
		if asBool(chatReq["stream"]) {
			setSSEHeaders(w)
			w.WriteHeader(http.StatusOK)
			chunks := []string{
				`{"id":"chat_r1","model":"gpt-5","choices":[{"index":0,"delta":{"reasoning_content":"chat-reason"},"finish_reason":null}]}`,
				`{"id":"chat_r1","model":"gpt-5","choices":[{"index":0,"delta":{"content":"chat-text"},"finish_reason":null}]}`,
				`{"id":"chat_r1","model":"gpt-5","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_c1","type":"function","function":{"name":"run_cmd","arguments":"{\"cmd\":\"date\"}"}}]},"finish_reason":"tool_calls"}]}`,
				`{"id":"chat_r1","model":"gpt-5","choices":[],"usage":{"prompt_tokens":44,"completion_tokens":19}}`,
			}
			for _, c := range chunks {
				_, _ = io.WriteString(w, "data: "+c+"\n\n")
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":    "chat_ns",
			"model": "gpt-5",
			"choices": []any{
				map[string]any{
					"index": 0,
					"message": map[string]any{
						"role":              "assistant",
						"reasoning_content": "chat-think-ns",
						"content":           "chat-reply-ns",
						"tool_calls": []any{
							map[string]any{
								"id":       "call_c_ns",
								"type":     "function",
								"function": map[string]any{"name": "run_cmd", "arguments": `{"cmd":"whoami"}`},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
			"usage": map[string]any{"prompt_tokens": 35, "completion_tokens": 15},
		})
	}))
	defer chatUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		ModelRoutes: map[string]string{
			"route-to-anth": "up-anth",
			"route-to-chat": "up-chat",
		},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "up-anth",
				Name:         "Anthropic",
				Protocol:     appcfg.ProtocolAnthropicMessages,
				BaseURL:      anthUpstream.URL,
				APIKey:       "sk-ant",
				DefaultModel: "claude-sonnet-4-6",
				Priority:     1,
				Enabled:      true,
			},
			{
				ID:           "up-chat",
				Name:         "OpenAI Chat",
				Protocol:     appcfg.ProtocolOpenAIChat,
				BaseURL:      chatUpstream.URL,
				APIKey:       "sk-chat",
				DefaultModel: "gpt-5",
				Priority:     2,
				Enabled:      true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	baseReq := func(model string, stream bool) map[string]any {
		return map[string]any{
			"model":             model,
			"instructions":      "You are Codex.",
			"max_output_tokens": 256,
			"reasoning":         map[string]any{"effort": "medium"},
			"stream":            stream,
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "run something"}}},
				map[string]any{"type": "function_call", "call_id": "call_0", "name": "run_cmd", "arguments": `{"cmd":"echo hi"}`},
				map[string]any{"type": "function_call_output", "call_id": "call_0", "output": "hi"},
			},
			"tools": []any{
				map[string]any{
					"type":        "function",
					"name":        "run_cmd",
					"description": "Run shell command",
					"parameters":  map[string]any{"type": "object", "properties": map[string]any{"cmd": map[string]any{"type": "string"}}},
				},
			},
		}
	}

	// Responses -> Anthropic 非流式
	status, _, body := mustDoJSON(t, gw.URL+"/v1/responses", nil, baseReq("route-to-anth", false))
	if status != http.StatusOK {
		t.Fatalf("Responses->Anthropic 非流式失败: %d body=%s", status, string(body))
	}
	if asString(anthReq["system"]) != "You are Codex." {
		t.Fatalf("Responses instructions 未映射为 Anthropic system: %v", anthReq["system"])
	}
	respMap, _ := decodeJSONMap(body)
	if len(asSlice(respMap["output"])) != 3 || asString(respMap["status"]) != "completed" {
		t.Fatalf("Anthropic->Responses 非流式输出异常: %s", string(body))
	}

	// Responses -> Anthropic 流式
	status, _, body = mustDoJSON(t, gw.URL+"/v1/responses", nil, baseReq("route-to-anth", true))
	if status != http.StatusOK {
		t.Fatalf("Responses->Anthropic 流式失败: %d body=%s", status, string(body))
	}
	verifyResponsesSSE(t, parseSSEOutput(t, body), "think-anth", "hi-from-anth", `{"cmd":"ls"}`)

	// Responses -> OpenAI Chat 非流式
	status, _, body = mustDoJSON(t, gw.URL+"/v1/responses", nil, baseReq("route-to-chat", false))
	if status != http.StatusOK {
		t.Fatalf("Responses->Chat 非流式失败: %d body=%s", status, string(body))
	}
	if maxComp, ok := asInt64(chatReq["max_completion_tokens"]); !ok || maxComp != 256 {
		t.Fatalf("Responses->Chat gpt-5 应映射为 max_completion_tokens=256，实际: %v", chatReq["max_completion_tokens"])
	}
	respMap, _ = decodeJSONMap(body)
	if len(asSlice(respMap["output"])) != 3 {
		t.Fatalf("Chat->Responses 非流式输出异常: %s", string(body))
	}

	// Responses -> OpenAI Chat 流式
	status, _, body = mustDoJSON(t, gw.URL+"/v1/responses", nil, baseReq("route-to-chat", true))
	if status != http.StatusOK {
		t.Fatalf("Responses->Chat 流式失败: %d body=%s", status, string(body))
	}
	verifyResponsesSSE(t, parseSSEOutput(t, body), "chat-reason", "chat-text", `{"cmd":"date"}`)
}

// verifyResponsesSSE 校验标准 Responses SSE 关键事件链与增量拼接结果
func verifyResponsesSSE(t *testing.T, events []sseEvent, wantReason, wantText, wantArgs string) {
	t.Helper()
	var gotReason, gotText, gotArgs strings.Builder
	var hasCreated, hasAdded, hasDone, hasCompleted bool
	for _, ev := range events {
		m, _ := decodeJSONMap([]byte(ev.Data))
		switch ev.Event {
		case "response.created":
			hasCreated = true
		case "response.output_item.added":
			hasAdded = true
		case "response.reasoning_summary_text.delta":
			gotReason.WriteString(asString(m["delta"]))
		case "response.output_text.delta":
			gotText.WriteString(asString(m["delta"]))
		case "response.function_call_arguments.delta":
			gotArgs.WriteString(asString(m["delta"]))
		case "response.output_item.done":
			hasDone = true
		case "response.completed":
			hasCompleted = true
		}
	}
	if !hasCreated || !hasAdded || !hasDone || !hasCompleted {
		t.Fatalf("Responses SSE 事件链不完整: created=%v added=%v done=%v completed=%v", hasCreated, hasAdded, hasDone, hasCompleted)
	}
	if gotReason.String() != wantReason || gotText.String() != wantText || gotArgs.String() != wantArgs {
		t.Fatalf("Responses SSE 内容不一致: reason=%q(want %q) text=%q(want %q) args=%q(want %q)",
			gotReason.String(), wantReason, gotText.String(), wantText, gotArgs.String(), wantArgs)
	}
}

// TestAggregationModelsAndRouting 验证 Aggregation 模式 /v1/models 聚合与按模型名精确路由
func TestAggregationModelsAndRouting(t *testing.T) {
	t.Parallel()
	var hitClaude, hitOpenAI, hitGemini atomic.Int32

	upClaude := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitClaude.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{
			"id": "m1", "type": "message", "role": "assistant", "model": "claude-sonnet-4-6",
			"content": []any{map[string]any{"type": "text", "text": "from-claude"}}, "stop_reason": "end_turn",
			"usage": map[string]any{"input_tokens": 5, "output_tokens": 3},
		})
	}))
	defer upClaude.Close()

	upOpenAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitOpenAI.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{
			"id": "c1", "model": "gpt-4o",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "from-openai"}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 6, "completion_tokens": 4},
		})
	}))
	defer upOpenAI.Close()

	upGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitGemini.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{
			"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": "from-gemini"}}}, "finishReason": "STOP"}},
			"usageMetadata": map[string]any{"promptTokenCount": 7, "candidatesTokenCount": 5},
		})
	}))
	defer upGemini.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		AgentModes: map[string]string{
			"claude": string(appcfg.RouteAggregation),
		},
		ModelRoutes: map[string]string{
			"fast-alias": "u-gem",
		},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "u-anth",
				Name:         "Anthropic",
				Protocol:     appcfg.ProtocolAnthropicMessages,
				BaseURL:      upClaude.URL,
				DefaultModel: "claude-sonnet-4-6",
				Models:       []string{"claude-sonnet-4-6", "claude-opus-4-6"},
				Priority:     1,
				Enabled:      true,
			},
			{
				ID:           "u-openai",
				Name:         "OpenAI",
				Protocol:     appcfg.ProtocolOpenAIChat,
				BaseURL:      upOpenAI.URL,
				DefaultModel: "gpt-4o",
				Models:       []string{"gpt-4o"},
				ModelMap:     map[string]string{"my-gpt": "gpt-4o"},
				Priority:     2,
				Enabled:      true,
			},
			{
				ID:           "u-gem",
				Name:         "Gemini",
				Protocol:     appcfg.ProtocolGemini,
				BaseURL:      upGemini.URL,
				DefaultModel: "gemini-2.5-flash",
				Models:       []string{"gemini-2.5-flash"},
				Priority:     3,
				Enabled:      true,
			},
			{
				ID:           "u-disabled",
				Name:         "Disabled",
				Protocol:     appcfg.ProtocolOpenAIChat,
				BaseURL:      "http://127.0.0.1:1",
				DefaultModel: "hidden-model",
				Models:       []string{"hidden-model"},
				Priority:     4,
				Enabled:      false,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	// 1. 校验 GET /v1/models 汇总全部启用上游模型且排除禁用上游
	resp, err := http.Get(gw.URL + "/v1/models")
	if err != nil {
		t.Fatalf("请求 /v1/models 失败: %v", err)
	}
	defer resp.Body.Close()
	var modelsResp ModelsListResponse
	if err := json.NewDecoder(resp.Body).Decode(&modelsResp); err != nil {
		t.Fatalf("解析 /v1/models 失败: %v", err)
	}
	gotIDs := make(map[string]bool)
	for _, m := range modelsResp.Data {
		gotIDs[m.ID] = true
	}
	for _, want := range []string{"claude-sonnet-4-6", "claude-opus-4-6", "gpt-4o", "my-gpt", "gemini-2.5-flash", "fast-alias"} {
		if !gotIDs[want] {
			t.Fatalf("/v1/models 缺少预期模型 %q，实际: %+v", want, gotIDs)
		}
	}
	if gotIDs["hidden-model"] {
		t.Fatalf("/v1/models 不应包含已禁用上游的模型")
	}

	// 2. 分别按 Models、ModelMap、ModelRoutes 路由至对应上游
	cases := []struct {
		model    string
		wantText string
	}{
		{"claude-opus-4-6", "from-claude"},
		{"my-gpt", "from-openai"},
		{"fast-alias", "from-gemini"},
	}
	for _, tc := range cases {
		status, _, body := mustDoJSON(t, gw.URL+"/proxy/claude/v1/messages", nil, map[string]any{
			"model":      tc.model,
			"max_tokens": 64,
			"messages":   []any{map[string]any{"role": "user", "content": "ping"}},
		})
		if status != http.StatusOK || !strings.Contains(string(body), tc.wantText) {
			t.Fatalf("模型 %q 聚合路由结果异常: status=%d body=%s", tc.model, status, string(body))
		}
	}
	if hitClaude.Load() != 1 || hitOpenAI.Load() != 1 || hitGemini.Load() != 1 {
		t.Fatalf("各上游命中次数不符合预期: claude=%d openai=%d gemini=%d", hitClaude.Load(), hitOpenAI.Load(), hitGemini.Load())
	}
}

// TestFailoverCircuitBreakerAndServerLifecycle 验证优先级故障转移、熔断器打开/半开恢复与服务启停统计
func TestFailoverCircuitBreakerAndServerLifecycle(t *testing.T) {
	t.Parallel()
	var primaryHits, backupHits atomic.Int32
	var primaryHealthy atomic.Bool

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if !primaryHealthy.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":"rate limited"}`)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": "m_primary", "type": "message", "role": "assistant", "model": "claude-sonnet-4-6",
			"content": []any{map[string]any{"type": "text", "text": "from-primary"}}, "stop_reason": "end_turn",
			"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{
			"id": "m_backup", "type": "message", "role": "assistant", "model": "claude-sonnet-4-6",
			"content": []any{map[string]any{"type": "text", "text": "from-backup"}}, "stop_reason": "end_turn",
			"usage": map[string]any{"input_tokens": 12, "output_tokens": 6},
		})
	}))
	defer backup.Close()

	srv := NewServer()
	now := time.Now()
	var clockMu sync.Mutex
	srv.router.nowFunc = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	var hookLogs []RequestLog
	var hookMu sync.Mutex
	srv.SetLogHook(func(entry RequestLog) {
		hookMu.Lock()
		hookLogs = append(hookLogs, entry)
		hookMu.Unlock()
	})

	cfg := appcfg.GatewayConfig{
		Enabled:        true,
		ListenAddr:     "127.0.0.1:0",
		EnableFailover: true,
		AgentModes: map[string]string{
			"claude": string(appcfg.RouteRouting),
		},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:       "u-primary",
				Name:     "Primary",
				Protocol: appcfg.ProtocolAnthropicMessages,
				BaseURL:  primary.URL,
				APIKey:   "k1",
				Priority: 1,
				Enabled:  true,
			},
			{
				ID:       "u-backup",
				Name:     "Backup",
				Protocol: appcfg.ProtocolAnthropicMessages,
				BaseURL:  backup.URL,
				APIKey:   "k2",
				Priority: 2,
				Enabled:  true,
			},
		},
	}

	if err := srv.Start(cfg); err != nil {
		t.Fatalf("启动网关失败: %v", err)
	}
	defer func() {
		_ = srv.Stop(context.Background())
	}()

	if !srv.Running() || srv.Addr() == "" {
		t.Fatalf("网关运行状态或监听地址异常: running=%v addr=%q", srv.Running(), srv.Addr())
	}
	baseURL := "http://" + srv.Addr()

	// 验证 GET /health
	hResp, err := http.Get(baseURL + "/health")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("健康检查接口失败: err=%v resp=%v", err, hResp)
	}
	_ = hResp.Body.Close()

	reqBody := map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 64,
		"messages":   []any{map[string]any{"role": "user", "content": "ping"}},
	}

	// 连续 3 次请求：每次主上游返回 429 后自动切换至备上游成功，第 3 次后触发主上游熔断
	for i := 0; i < 3; i++ {
		status, _, body := mustDoJSON(t, baseURL+"/proxy/claude/v1/messages", nil, reqBody)
		if status != http.StatusOK || !strings.Contains(string(body), "from-backup") {
			t.Fatalf("第 %d 次故障转移失败: status=%d body=%s", i+1, status, string(body))
		}
	}
	if primaryHits.Load() != 3 || backupHits.Load() != 3 {
		t.Fatalf("前 3 次请求命中计数异常: primary=%d backup=%d", primaryHits.Load(), backupHits.Load())
	}

	// 核验主上游熔断器已打开
	snap := srv.HealthSnapshot()
	if len(snap) != 2 || snap[0].UpstreamID != "u-primary" || snap[0].Healthy || snap[0].ConsecutiveFailures != 3 || snap[0].OpenUntil.IsZero() {
		t.Fatalf("主上游熔断状态异常: %+v", snap)
	}

	// 第 4 次请求处于 30s 冷却期内，应直接跳过主上游不发起探测
	status, _, body := mustDoJSON(t, baseURL+"/proxy/claude/v1/messages", nil, reqBody)
	if status != http.StatusOK || !strings.Contains(string(body), "from-backup") {
		t.Fatalf("熔断期间路由至备上游失败: status=%d body=%s", status, string(body))
	}
	if primaryHits.Load() != 3 || backupHits.Load() != 4 {
		t.Fatalf("熔断期间不应访问主上游: primary=%d backup=%d", primaryHits.Load(), backupHits.Load())
	}

	// 推进时钟超过 30s 冷却期并恢复主上游，验证半开试探成功后熔断复位
	primaryHealthy.Store(true)
	clockMu.Lock()
	now = now.Add(31 * time.Second)
	clockMu.Unlock()

	status, _, body = mustDoJSON(t, baseURL+"/proxy/claude/v1/messages", nil, reqBody)
	if status != http.StatusOK || !strings.Contains(string(body), "from-primary") {
		t.Fatalf("半开恢复后主上游应恢复接流: status=%d body=%s", status, string(body))
	}
	if primaryHits.Load() != 4 {
		t.Fatalf("半开试探应命中主上游第 4 次，实际: %d", primaryHits.Load())
	}

	snap = srv.HealthSnapshot()
	if !snap[0].Healthy || snap[0].ConsecutiveFailures != 0 || !snap[0].OpenUntil.IsZero() {
		t.Fatalf("半开恢复后主上游应复位健康状态: %+v", snap[0])
	}

	stats := srv.Stats()
	if stats.TotalRequests != 5 || stats.SuccessRequests != 5 || stats.FailedRequests != 0 || stats.FailoverCount != 3 {
		t.Fatalf("网关统计计数异常: %+v", stats)
	}
	recent := srv.RecentLogs(3)
	if len(recent) != 3 || recent[0].UpstreamID != "u-primary" {
		t.Fatalf("RecentLogs 倒序结果异常: %+v", recent)
	}
	hookMu.Lock()
	hookCount := len(hookLogs)
	hookMu.Unlock()
	if hookCount != 5 {
		t.Fatalf("SetLogHook 回调次数应为 5，实际: %d", hookCount)
	}

	if err := srv.Stop(context.Background()); err != nil {
		t.Fatalf("停止网关失败: %v", err)
	}
	if srv.Running() {
		t.Fatalf("Stop 后 Running 应为 false")
	}
}

// TestFailoverOn5xxAndConnectionError 验证 5xx 与连接拒绝场景在未写出下游字节前自动切换上游
func TestFailoverOn5xxAndConnectionError(t *testing.T) {
	// 创建一个已关闭的临时监听地址用于稳定复现连接拒绝错误
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	err500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"internal error"}`)
	}))
	defer err500.Close()

	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id": "m_ok", "type": "message", "role": "assistant", "model": "claude-sonnet-4-6",
			"content": []any{map[string]any{"type": "text", "text": "third-tier-ok"}}, "stop_reason": "end_turn",
			"usage": map[string]any{"input_tokens": 8, "output_tokens": 4},
		})
	}))
	defer healthy.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:        true,
		EnableFailover: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u-dead", Name: "Dead", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: deadURL, Priority: 1, Enabled: true},
			{ID: "u-500", Name: "Err500", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: err500.URL, Priority: 2, Enabled: true},
			{ID: "u-ok", Name: "Healthy", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: healthy.URL, Priority: 3, Enabled: true},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()
	defer func() { _ = srv.Stop(context.Background()) }()

	status, _, body := mustDoJSON(t, gw.URL+"/v1/messages", nil, map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 64,
		"messages":   []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if status != http.StatusOK || !strings.Contains(string(body), "third-tier-ok") {
		t.Fatalf("连接错误+5xx 链式故障转移失败: status=%d body=%s", status, string(body))
	}
	if fc := srv.Stats().FailoverCount; fc != 2 {
		t.Fatalf("预期触发 2 次故障转移，实际: %d", fc)
	}
}

func TestRouterResolveAgentModelOverride(t *testing.T) {
	t.Parallel()
	r := NewRouter(appcfg.GatewayConfig{
		Enabled: true,
		AgentModelMaps: map[string]map[string]string{
			"windows:claude": {
				"claude-sonnet-4-5": "deepseek-chat",
				"*":                 "deepseek-reasoner",
			},
			"codex": {
				"gpt-5.4": "claude-opus-4-6",
			},
		},
	})

	// 精确环境键匹配（大小写无关）与通配符回退
	if got := r.ResolveAgentModelOverride("windows:claude", "Claude-Sonnet-4-5"); got != "deepseek-chat" {
		t.Fatalf("exact env key override = %q, want deepseek-chat", got)
	}
	if got := r.ResolveAgentModelOverride("windows:claude", "claude-haiku-4-5"); got != "deepseek-reasoner" {
		t.Fatalf("wildcard override = %q, want deepseek-reasoner", got)
	}
	// 带环境前缀的请求路径自动回退到基础产品 ID 规则
	if got := r.ResolveAgentModelOverride("wsl:ubuntu:root:codex", "gpt-5.4"); got != "claude-opus-4-6" {
		t.Fatalf("baseAgentID fallback override = %q, want claude-opus-4-6", got)
	}
	// 无匹配时原样返回
	if got := r.ResolveAgentModelOverride("gemini", "gemini-2.5-pro"); got != "gemini-2.5-pro" {
		t.Fatalf("unmatched model = %q, want gemini-2.5-pro", got)
	}
}
