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

// TestRecheck29GeminiOutboundTargetModel 回归测试 #5：
// Gemini 入站转 Anthropic 上游时，发送给上游的 model 必须使用路由解析后的 targetModel，而非原始 gemini 模型名。
func TestRecheck29GeminiOutboundTargetModel(t *testing.T) {
	t.Parallel()
	var seenModel string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		seenModel = asString(body["model"])
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "msg_gm",
			"type":        "message",
			"role":        "assistant",
			"model":       seenModel,
			"content":     []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 5, "output_tokens": 2},
		})
	}))
	defer up.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "anth-up",
				Name:         "Anthropic",
				Protocol:     appcfg.ProtocolAnthropicMessages,
				BaseURL:      up.URL,
				APIKey:       "sk-anth",
				DefaultModel: "claude-sonnet-4-6",
				Priority:     1,
				Enabled:      true,
			},
		},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	reqBody := map[string]any{
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hello"}}},
		},
	}
	st, _, _ := mustDoJSON(t, gw.URL+"/v1beta/models/gemini-2.5-pro:generateContent", nil, reqBody)
	if st != http.StatusOK {
		t.Fatalf("expected 200, got %d", st)
	}
	if seenModel != "claude-sonnet-4-6" {
		t.Fatalf("expected upstream model claude-sonnet-4-6, got %q", seenModel)
	}
}

// TestRecheck29GeminiParametersJSONSchema 回归测试 #6：
// Gemini CLI 使用的 parametersJsonSchema 工具定义必须完整保留属性与 required 约束。
func TestRecheck29GeminiParametersJSONSchema(t *testing.T) {
	t.Parallel()
	gemReq := map[string]any{
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "read main.go"}}},
		},
		"tools": []any{
			map[string]any{
				"functionDeclarations": []any{
					map[string]any{
						"name":        "read_file",
						"description": "Read a file",
						"parametersJsonSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"path": map[string]any{"type": "string"},
							},
							"required": []any{"path"},
						},
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(gemReq)
	anthRaw, err := GeminiToAnthropicReq(raw, "claude-sonnet-4-6", false)
	if err != nil {
		t.Fatalf("GeminiToAnthropicReq failed: %v", err)
	}
	anthObj, err := decodeJSONMap(anthRaw)
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := anthObj["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("expected 1 tool, got %+v", anthObj["tools"])
	}
	tool0, _ := tools[0].(map[string]any)
	schema, _ := tool0["input_schema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	reqd, _ := schema["required"].([]any)
	if props["path"] == nil || len(reqd) != 1 || reqd[0] != "path" {
		t.Fatalf("parametersJsonSchema was lost/emptied: %+v", schema)
	}
}

// TestRecheck29ResponsesParallelArgumentsOrder 回归测试 #7：
// Responses 并发交错输出工具参数时，缓存的早期分片必须先于后续分片发送，拼接结果保持严格顺序。
func TestRecheck29ResponsesParallelArgumentsOrder(t *testing.T) {
	t.Parallel()
	respSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_p1","status":"in_progress"}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_a","type":"function_call","call_id":"call_a","name":"read_file","arguments":""}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":1,"item":{"id":"fc_b","type":"function_call","call_id":"call_b","name":"read_file","arguments":""}}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"{\"path\":\"a"}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_b","delta":"{\"path\":"}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":".go\"}"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"fc_a","type":"function_call","call_id":"call_a","name":"read_file","arguments":"{\"path\":\"a.go\"}"}}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_b","delta":"\"b.go\"}"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":1,"item":{"id":"fc_b","type":"function_call","call_id":"call_b","name":"read_file","arguments":"{\"path\":\"b.go\"}"}}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_p1","status":"completed","usage":{"input_tokens":10,"output_tokens":10}}}`,
		``,
	}, "\n")

	rec := httptest.NewRecorder()
	if _, err := StreamOpenAIResponsesToAnthropic(strings.NewReader(respSSE), rec, nil, "claude-sonnet-4-6"); err != nil {
		t.Fatalf("StreamOpenAIResponsesToAnthropic failed: %v", err)
	}
	events := parseSSEOutput(t, rec.Body.Bytes())
	argsByIdx := map[int]string{}
	for _, ev := range events {
		var m map[string]any
		if json.Unmarshal([]byte(ev.Data), &m) != nil {
			continue
		}
		if asString(m["type"]) == "content_block_delta" {
			idx, _ := asInt64(m["index"])
			if d, ok := m["delta"].(map[string]any); ok && asString(d["type"]) == "input_json_delta" {
				argsByIdx[int(idx)] += asString(d["partial_json"])
			}
		}
	}
	if argsByIdx[0] != `{"path":"a.go"}` || argsByIdx[1] != `{"path":"b.go"}` {
		t.Fatalf("parallel tool args out of order: %+v\nSSE:\n%s", argsByIdx, rec.Body.String())
	}
}

// TestRecheck29TruncatedStreamMustNotSucceed 回归测试 #8：
// 任意流式协议转换遇到缺少终止事件的提前 EOF，都必须返回错误且绝不能伪造完成事件。
func TestRecheck29TruncatedStreamMustNotSucceed(t *testing.T) {
	t.Parallel()
	truncatedAnth := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_trunc\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-4-6\"}}\n\n"

	recResp := httptest.NewRecorder()
	if _, err := StreamAnthropicToResponses(strings.NewReader(truncatedAnth), recResp, nil, "gpt-5.4"); err == nil {
		t.Fatal("StreamAnthropicToResponses must return error on premature EOF")
	}
	if strings.Contains(recResp.Body.String(), "response.completed") {
		t.Fatalf("StreamAnthropicToResponses fabricated response.completed on EOF:\n%s", recResp.Body.String())
	}
	if !strings.Contains(recResp.Body.String(), "response.failed") {
		t.Fatalf("StreamAnthropicToResponses expected response.failed on EOF:\n%s", recResp.Body.String())
	}

	recChat := httptest.NewRecorder()
	if _, err := StreamAnthropicToOpenAIChat(strings.NewReader(truncatedAnth), recChat, nil, "gpt-4o"); err == nil {
		t.Fatal("StreamAnthropicToOpenAIChat must return error on premature EOF")
	}

	recGem := httptest.NewRecorder()
	if _, err := StreamAnthropicToGemini(strings.NewReader(truncatedAnth), recGem, nil, "gemini-2.5-pro"); err == nil {
		t.Fatal("StreamAnthropicToGemini must return error on premature EOF")
	}

	truncatedResp := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\",\"status\":\"in_progress\"}}\n\n"
	recA1 := httptest.NewRecorder()
	if _, err := StreamOpenAIResponsesToAnthropic(strings.NewReader(truncatedResp), recA1, nil, "claude-sonnet-4-6"); err == nil {
		t.Fatal("StreamOpenAIResponsesToAnthropic must return error on premature EOF")
	}
	if strings.Contains(recA1.Body.String(), "message_stop") {
		t.Fatalf("StreamOpenAIResponsesToAnthropic fabricated message_stop on EOF:\n%s", recA1.Body.String())
	}

	truncatedChat := "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"}}]}\n\n"
	recA2 := httptest.NewRecorder()
	if _, err := StreamOpenAIChatToAnthropic(strings.NewReader(truncatedChat), recA2, nil, "claude-sonnet-4-6"); err == nil {
		t.Fatal("StreamOpenAIChatToAnthropic must return error on premature EOF")
	}
	recR2 := httptest.NewRecorder()
	if _, err := StreamOpenAIChatToResponses(strings.NewReader(truncatedChat), recR2, nil, "gpt-5.4"); err == nil {
		t.Fatal("StreamOpenAIChatToResponses must return error on premature EOF")
	}
	if strings.Contains(recR2.Body.String(), "response.completed") {
		t.Fatalf("StreamOpenAIChatToResponses fabricated response.completed on EOF:\n%s", recR2.Body.String())
	}

	truncatedGem := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"partial\"}]}}]}\n\n"
	recA3 := httptest.NewRecorder()
	if _, err := StreamGeminiToAnthropic(strings.NewReader(truncatedGem), recA3, nil, "claude-sonnet-4-6"); err == nil {
		t.Fatal("StreamGeminiToAnthropic must return error on premature EOF")
	}
}

// TestRecheck29GeminiSignatureSurvivesRestart 回归测试 #10：
// Gemini 3 thoughtSignature 经无状态 tool_use.id 载体回传，即使清空内存缓存（模拟网关重启）也能无损重建 thoughtSignature。
func TestRecheck29GeminiSignatureSurvivesRestart(t *testing.T) {
	const rawSig = "EpQBCk8IAhABGh10aG91Z2h0LXNpZy1zdXJ2aXZlcy1yZXN0YXJ0"
	gemResp := map[string]any{
		"candidates": []any{
			map[string]any{
				"finishReason": "STOP",
				"content": map[string]any{
					"role": "model",
					"parts": []any{
						map[string]any{
							"thoughtSignature": rawSig,
							"functionCall": map[string]any{
								"id":   "call_weather_1",
								"name": "get_weather",
								"args": map[string]any{"city": "Shanghai"},
							},
						},
					},
				},
			},
		},
		"usageMetadata": map[string]any{"promptTokenCount": 12, "candidatesTokenCount": 8},
	}
	gemRaw, _ := json.Marshal(gemResp)
	anthRaw, _, err := GeminiToAnthropicResp(gemRaw, "gemini-3-pro")
	if err != nil {
		t.Fatalf("GeminiToAnthropicResp failed: %v", err)
	}
	anthObj, _ := decodeJSONMap(anthRaw)
	content, _ := anthObj["content"].([]any)
	var toolUseID string
	for _, blk := range content {
		m, _ := blk.(map[string]any)
		if asString(m["type"]) == "tool_use" {
			toolUseID = asString(m["id"])
		}
	}
	if toolUseID == "" {
		t.Fatalf("expected tool_use block in Anthropic response: %+v", anthObj)
	}

	// 模拟网关完全重启：清空内存 thoughtSignature 缓存，且只回传标准 Anthropic tool_use(id/name/input) + tool_result（不带自定义字段）
	geminiThoughtSigMu.Lock()
	geminiThoughtSigByKey = map[string]string{}
	geminiThoughtSigOrder = geminiThoughtSigOrder[:0]
	geminiThoughtSigMu.Unlock()

	nextTurn := map[string]any{
		"model": "gemini-3-pro",
		"messages": []any{
			map[string]any{"role": "user", "content": "weather?"},
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{
						"type":  "tool_use",
						"id":    toolUseID,
						"name":  "get_weather",
						"input": map[string]any{"city": "Shanghai"},
					},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": toolUseID,
						"content":     "22C Sunny",
					},
				},
			},
		},
	}
	nextRaw, _ := json.Marshal(nextTurn)
	rebuiltGemRaw, err := AnthropicToGeminiReq(nextRaw, "gemini-3-pro")
	if err != nil {
		t.Fatalf("AnthropicToGeminiReq failed: %v", err)
	}
	rebuilt, _ := decodeJSONMap(rebuiltGemRaw)
	contents, _ := rebuilt["contents"].([]any)
	if len(contents) < 3 {
		t.Fatalf("unexpected rebuilt contents: %+v", rebuilt)
	}
	modelTurn, _ := contents[1].(map[string]any)
	parts, _ := modelTurn["parts"].([]any)
	foundSig := ""
	foundCallID := ""
	for _, rawP := range parts {
		p, _ := rawP.(map[string]any)
		if fc, ok := p["functionCall"].(map[string]any); ok {
			foundSig = asString(p["thoughtSignature"])
			foundCallID = asString(fc["id"])
		}
	}
	if foundSig != rawSig {
		t.Fatalf("thoughtSignature did NOT survive gateway restart! want %q, got %q\nfull=%s", rawSig, foundSig, string(rebuiltGemRaw))
	}
	if foundCallID != "call_weather_1" {
		t.Fatalf("expected clean stripped Gemini call id call_weather_1, got %q", foundCallID)
	}
}
