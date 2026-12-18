package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
)

func sseEvent(event, data string) string {
	var b strings.Builder
	if event != "" {
		b.WriteString("event: ")
		b.WriteString(event)
		b.WriteByte('\n')
	}
	b.WriteString("data: ")
	b.WriteString(data)
	b.WriteString("\n\n")
	return b.String()
}

func kiroFrame(t *testing.T, msgType, eventType, payload string) []byte {
	t.Helper()
	hdrs := []kiro.EventStreamHeader{
		kiro.StringHeader(":message-type", msgType),
		kiro.StringHeader(":content-type", "application/json"),
	}
	if eventType != "" {
		hdrs = append(hdrs, kiro.StringHeader(":event-type", eventType))
	}
	raw, err := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
		Headers: hdrs,
		Payload: []byte(payload),
	})
	if err != nil {
		t.Fatalf("EncodeEventStreamFrame failed: %v", err)
	}
	return raw
}

func TestStreamHTTPClientConfig(t *testing.T) {
	t.Parallel()
	if streamHTTPClient.Timeout != 0 {
		t.Fatalf("streamHTTPClient must not set overall Timeout, got %v", streamHTTPClient.Timeout)
	}
	tr, ok := streamHTTPClient.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport on streamHTTPClient")
	}
	if tr.ResponseHeaderTimeout != 90*time.Second {
		t.Fatalf("expected ResponseHeaderTimeout=90s, got %v", tr.ResponseHeaderTimeout)
	}
	if streamHTTPClient.CheckRedirect == nil {
		t.Fatalf("expected CheckRedirect configured on streamHTTPClient")
	}
	if err := streamHTTPClient.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("expected ErrUseLastResponse from CheckRedirect, got %v", err)
	}
}

func TestStreamMessagesAllSSEFamiliesAndFallback(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		proto      ir.ProtocolID
		body       string
		wantText   string
		wantTokens int64
	}{
		{
			name:  "anthropic_strict_message_stop",
			proto: ir.ProtocolAnthropicMessages,
			body: sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":5}}}`) +
				sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`) +
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hidden"}}`) +
				sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`) +
				sseEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`) +
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hello "}}`) +
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"world"}}`) +
				sseEvent("content_block_stop", `{"type":"content_block_stop","index":1}`) +
				sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`) +
				sseEvent("message_stop", `{"type":"message_stop"}`),
			wantText:   "hello world",
			wantTokens: 22,
		},
		{
			name:  "openai_chat_with_done",
			proto: ir.ProtocolOpenAIChat,
			body: sseEvent("", `{"choices":[{"index":0,"delta":{"content":"hello "}}]}`) +
				sseEvent("", `{"choices":[{"index":0,"delta":{"content":"chat"},"finish_reason":"stop"}]}`) +
				sseEvent("", `{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":6}}`) +
				sseEvent("", `[DONE]`),
			wantText:   "hello chat",
			wantTokens: 10,
		},
		{
			name:  "openai_chat_clean_eof_after_finish_without_done",
			proto: ir.ProtocolOpenAIChat,
			body: sseEvent("", `{"choices":[{"index":0,"delta":{"content":"clean "}}]}`) +
				sseEvent("", `{"choices":[{"index":0,"delta":{"content":"eof"},"finish_reason":"stop"}]}`) +
				sseEvent("", `{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3}}`),
			wantText:   "clean eof",
			wantTokens: 8,
		},
		{
			name:  "openai_responses",
			proto: ir.ProtocolOpenAIResponses,
			body: sseEvent("response.created", `{"type":"response.created","response":{"id":"resp_1"}}`) +
				sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"resp "}`) +
				sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"ok"}`) +
				sseEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"resp ok"}]}],"usage":{"input_tokens":3,"output_tokens":4}}}`),
			wantText:   "resp ok",
			wantTokens: 7,
		},
		{
			name:  "grok_responses",
			proto: ir.ProtocolGrokResponses,
			body: sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"grok ok"}`) +
				sseEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_g","status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"grok ok"}]}],"usage":{"input_tokens":8,"output_tokens":9}}}`),
			wantText:   "grok ok",
			wantTokens: 17,
		},
		{
			name:  "gemini_sse",
			proto: ir.ProtocolGemini,
			body: sseEvent("", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"secret","thought":true}]}}]}`) +
				sseEvent("", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"gem "}]}}]}`) +
				sseEvent("", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":6,"candidatesTokenCount":5,"thoughtsTokenCount":2}}`),
			wantText:   "gem ok",
			wantTokens: 13,
		},
		{
			name:       "json_fallback_on_sse_request",
			proto:      ir.ProtocolOpenAIChat,
			body:       "\xef\xbb\xbf  " + `{"id":"c1","choices":[{"message":{"role":"assistant","content":"json fallback"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":3}}`,
			wantText:   "json fallback",
			wantTokens: 5,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: tc.proto}}
			var streamed strings.Builder
			got, tokens, err := m.StreamMessages(context.Background(), "sys", []Message{{Role: "user", Text: "hi"}}, func(delta string) {
				streamed.WriteString(delta)
			})
			if err != nil {
				t.Fatalf("StreamMessages failed: %v", err)
			}
			if got != tc.wantText || streamed.String() != tc.wantText || tokens != tc.wantTokens {
				t.Fatalf("got=(%q, streamed=%q, tokens=%d) want=(%q, %d)", got, streamed.String(), tokens, tc.wantText, tc.wantTokens)
			}
		})
	}
}

func TestAnthropicDoneWithoutMessageStopRejected(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		proto ir.ProtocolID
		body  string
	}{
		{
			name:  "anthropic_done_instead_of_message_stop",
			proto: ir.ProtocolAnthropicMessages,
			body: sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":5}}}`) +
				sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`) +
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`) +
				sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`) +
				sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`) +
				sseEvent("", `[DONE]`),
		},
		{
			name:  "anthropic_eof_after_message_delta_without_message_stop",
			proto: ir.ProtocolAnthropicMessages,
			body: sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`) +
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`) +
				sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`),
		},
		{
			name:  "anthropic_done_after_message_stop",
			proto: ir.ProtocolAnthropicMessages,
			body: sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hi"}}`) +
				sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`) +
				sseEvent("message_stop", `{"type":"message_stop"}`) +
				sseEvent("", `[DONE]`),
		},
		{
			name:  "openai_chat_duplicate_data_after_done",
			proto: ir.ProtocolOpenAIChat,
			body: sseEvent("", `{"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`) +
				sseEvent("", `[DONE]`) +
				sseEvent("", `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`),
		},
		{
			name:  "openai_chat_duplicate_done",
			proto: ir.ProtocolOpenAIChat,
			body: sseEvent("", `{"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`) +
				sseEvent("", `[DONE]`) +
				sseEvent("", `[DONE]`),
		},
		{
			name:  "openai_chat_done_without_finish_reason",
			proto: ir.ProtocolOpenAIChat,
			body: sseEvent("", `{"choices":[{"index":0,"delta":{"content":"partial"}}]}`) +
				sseEvent("", `[DONE]`),
		},
		{
			name:  "responses_done_without_completed",
			proto: ir.ProtocolOpenAIResponses,
			body: sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"partial"}`) +
				sseEvent("", `[DONE]`),
		},
		{
			name:  "gemini_done_after_stop",
			proto: ir.ProtocolGemini,
			body: sseEvent("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`) +
				sseEvent("", `[DONE]`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: tc.proto}}
			if text, _, err := m.StreamMessages(context.Background(), "", []Message{{Role: "user", Text: "hi"}}, func(string) {}); !errors.Is(err, ErrResponse) || text != "" {
				t.Fatalf("StreamMessages should reject %s, got text=%q err=%v", tc.name, text, err)
			}
			if resp, err := m.RunTurn(context.Background(), TurnRequest{
				Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
			}, TurnCallbacks{}); !errors.Is(err, ErrResponse) || len(resp.Blocks) != 0 {
				t.Fatalf("RunTurn should reject %s, got resp=%+v err=%v", tc.name, resp, err)
			}
		})
	}
}

func TestRunTurnAnthropicStreamingToolsThinkingAndRoundTrip(t *testing.T) {
	t.Parallel()
	turn := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn++
		if r.URL.Path != "/v1/messages" || r.Header.Get("X-Api-Key") != "ant-key" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("bad anthropic request path/headers: %s %+v", r.URL.Path, r.Header)
		}
		rawBody, _ := io.ReadAll(r.Body)
		var doc map[string]any
		if err := json.Unmarshal(rawBody, &doc); err != nil {
			t.Fatalf("unmarshal request: %v", err)
		}
		if doc["stream"] != true {
			t.Errorf("expected stream=true, got %v", doc["stream"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if turn == 1 {
			if doc["tools"] == nil || doc["thinking"] == nil {
				t.Errorf("expected tools and thinking in turn 1: %s", rawBody)
			}
			_, _ = io.WriteString(w,
				sseEvent("message_start", `{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":100,"cache_read_input_tokens":40,"cache_creation_input_tokens":10,"output_tokens":1}}}`)+
					sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`)+
					sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Inspecting "}}`)+
					sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"files."}}`)+
					sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_part1_"}}`)+
					sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_part2"}}`)+
					sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)+
					sseEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"opaque=="}}`)+
					sseEvent("content_block_stop", `{"type":"content_block_stop","index":1}`)+
					sseEvent("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`)+
					sseEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`)+
					sseEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"main.go\"}"}}`)+
					sseEvent("content_block_stop", `{"type":"content_block_stop","index":2}`)+
					sseEvent("content_block_start", `{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_2","name":"pwd","input":{}}}`)+
					sseEvent("content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":""}}`)+
					sseEvent("content_block_stop", `{"type":"content_block_stop","index":3}`)+
					sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":35}}`)+
					sseEvent("message_stop", `{"type":"message_stop"}`),
			)
			return
		}
		// Turn 2: verify thinking+signature, tool_use, and tool_result round-tripped cleanly.
		s := string(rawBody)
		if !strings.Contains(s, `"signature":"sig_part1_sig_part2"`) || !strings.Contains(s, `"type":"tool_use"`) || !strings.Contains(s, `"type":"tool_result"`) || !strings.Contains(s, `"is_error":true`) {
			t.Errorf("turn 2 missing round-trip blocks: %s", s)
		}
		_, _ = io.WriteString(w,
			sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":180,"output_tokens":1}}}`)+
				sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)+
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"All done."}}`)+
				sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)+
				sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":12}}`)+
				sseEvent("message_stop", `{"type":"message_stop"}`),
		)
	}))
	defer srv.Close()

	m := Model{Name: "claude-sonnet-4-5", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "ant-key", Protocol: ir.ProtocolAnthropicMessages}}
	enabled := true
	tools := []ir.ToolDef{
		{Name: "read_file", Description: "Read file", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}},
		{Name: "pwd", Description: "Print cwd"},
	}

	var thinkBuf, textBuf strings.Builder
	var toolStarts []string
	toolArgs := map[string]string{}
	var usageUpdates []ir.Usage

	resp1, err := m.RunTurn(context.Background(), TurnRequest{
		System:    "You are an agent.",
		Messages:  []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "inspect"}}}},
		Tools:     tools,
		MaxTokens: 2048,
		Reasoning: &ir.ReasoningConfig{Enabled: &enabled, BudgetTokens: 1024},
	}, TurnCallbacks{
		OnThinkingDelta: func(d string) { thinkBuf.WriteString(d) },
		OnTextDelta:     func(d string) { textBuf.WriteString(d) },
		OnToolCallStart: func(id, name string) { toolStarts = append(toolStarts, id+":"+name) },
		OnToolCallDelta: func(id, d string) { toolArgs[id] += d },
		OnUsage:         func(u ir.Usage) { usageUpdates = append(usageUpdates, u) },
	})
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if resp1.StopReason != "tool_use" || resp1.Partial {
		t.Fatalf("unexpected stop/partial: %+v", resp1)
	}
	if thinkBuf.String() != "Inspecting files." || textBuf.String() != "" {
		t.Fatalf("unexpected deltas think=%q text=%q", thinkBuf.String(), textBuf.String())
	}
	if strings.Join(toolStarts, ",") != "toolu_1:read_file,toolu_2:pwd" {
		t.Fatalf("unexpected toolStarts: %v", toolStarts)
	}
	if toolArgs["toolu_1"] != `{"path":"main.go"}` {
		t.Fatalf("unexpected toolArgs: %v", toolArgs)
	}
	if len(resp1.Blocks) != 3 {
		t.Fatalf("expected 3 blocks (thinking + 2 tool_use), got %+v", resp1.Blocks)
	}
	if resp1.Blocks[0].Kind != ir.BlockThinking || resp1.Blocks[0].Thinking != "Inspecting files." || resp1.Blocks[0].ThoughtSignature != "sig_part1_sig_part2" {
		t.Fatalf("unexpected thinking block: %+v", resp1.Blocks[0])
	}
	if resp1.Blocks[1].Kind != ir.BlockToolUse || resp1.Blocks[1].ToolCallID != "toolu_1" || resp1.Blocks[1].ToolInput["path"] != "main.go" {
		t.Fatalf("unexpected tool 1: %+v", resp1.Blocks[1])
	}
	if resp1.Blocks[2].Kind != ir.BlockToolUse || resp1.Blocks[2].ToolCallID != "toolu_2" || resp1.Blocks[2].ToolInput == nil || len(resp1.Blocks[2].ToolInput) != 0 {
		t.Fatalf("expected empty non-nil map for 0-arg tool, got %+v", resp1.Blocks[2])
	}
	if resp1.Usage.InputTokens != 150 || resp1.Usage.OutputTokens != 35 || resp1.Usage.CacheReadTokens != 40 || resp1.Usage.CacheWriteTokens != 10 {
		t.Fatalf("unexpected usage: %+v", resp1.Usage)
	}
	if len(usageUpdates) < 2 {
		t.Fatalf("expected streaming usage updates, got %+v", usageUpdates)
	}

	// Turn 2 with BlockToolResult round-trip
	resp2, err := m.RunTurn(context.Background(), TurnRequest{
		System: "You are an agent.",
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "inspect"}}},
			{Role: "assistant", Blocks: resp1.Blocks},
			{Role: "user", Blocks: []ir.ContentBlock{
				{Kind: ir.BlockToolResult, ToolCallID: "toolu_1", ToolName: "read_file", ToolOutput: "package main"},
				{Kind: ir.BlockToolResult, ToolCallID: "toolu_2", ToolName: "pwd", ToolOutput: "denied", IsError: true},
			}},
		},
		Tools: tools,
	}, TurnCallbacks{})
	if err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	if resp2.StopReason != "end_turn" || len(resp2.Blocks) != 1 || resp2.Blocks[0].Text != "All done." {
		t.Fatalf("unexpected turn 2 resp: %+v", resp2)
	}
}

func TestRunTurnOpenAIChatParallelToolsReasoningAndFallback(t *testing.T) {
	t.Parallel()
	turn := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn++
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-chat" {
			t.Errorf("bad chat request: %s %+v", r.URL.Path, r.Header)
		}
		rawBody, _ := io.ReadAll(r.Body)
		if turn == 1 {
			if !strings.Contains(string(rawBody), `"include_usage":true`) || !strings.Contains(string(rawBody), `"reasoning_effort":"high"`) {
				t.Errorf("missing stream_options or reasoning_effort: %s", rawBody)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w,
				sseEvent("", `{"choices":[{"index":0,"delta":{"reasoning_content":"plan "}}]}`)+
					sseEvent("", `{"choices":[{"index":0,"delta":{"reasoning":"now"}}]}`)+
					sseEvent("", `{"choices":[{"index":0,"delta":{"content":"Calling tools"}}]}`)+
					sseEvent("", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read","arguments":"{\"p\":"}}]}}]}`)+
					sseEvent("", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"stat","arguments":"{\"p\":"}}]}}]}`)+
					sseEvent("", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.go\"}"}}]}}]}`)+
					sseEvent("", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"b.go\"}"}}]}}]}`)+
					sseEvent("", `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)+
					sseEvent("", `{"choices":[],"usage":{"prompt_tokens":50,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":15},"completion_tokens_details":{"reasoning_tokens":8}}}`)+
					sseEvent("", `[DONE]`),
			)
			return
		}
		if turn == 2 {
			// Verify tool result encoded as role=tool
			if !strings.Contains(string(rawBody), `"role":"tool"`) || !strings.Contains(string(rawBody), `"tool_call_id":"call_a"`) {
				t.Errorf("missing role=tool in round-trip: %s", rawBody)
			}
			// Non-streaming JSON fallback with finish_reason="tool_calls" (tests openai_chat codec Unfinished fix)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"cmpl_2","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_c","type":"function","function":{"name":"finish","arguments":"{\"ok\":true}"}}]}}],"usage":{"prompt_tokens":60,"completion_tokens":10}}`)
			return
		}
		// Turn 3: clean EOF after finish_reason=length (partial) without [DONE]
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w,
			sseEvent("", `{"choices":[{"index":0,"delta":{"content":"truncated text"},"finish_reason":"length"}]}`)+
				sseEvent("", `{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":100}}`),
		)
	}))
	defer srv.Close()

	m := Model{Name: "gpt-5", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "sk-chat", Protocol: ir.ProtocolOpenAIChat}}
	var thinkBuf, textBuf strings.Builder
	var starts []string
	argsByID := map[string]string{}

	resp1, err := m.RunTurn(context.Background(), TurnRequest{
		System:    "sys",
		Messages:  []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "go"}}}},
		Tools:     []ir.ToolDef{{Name: "read"}, {Name: "stat"}},
		Reasoning: &ir.ReasoningConfig{Effort: "high"},
	}, TurnCallbacks{
		OnThinkingDelta: func(d string) { thinkBuf.WriteString(d) },
		OnTextDelta:     func(d string) { textBuf.WriteString(d) },
		OnToolCallStart: func(id, name string) { starts = append(starts, id+":"+name) },
		OnToolCallDelta: func(id, d string) { argsByID[id] += d },
	})
	if err != nil {
		t.Fatalf("chat turn 1 failed: %v", err)
	}
	if resp1.StopReason != "tool_use" || resp1.Partial {
		t.Fatalf("unexpected stop/partial: %+v", resp1)
	}
	if thinkBuf.String() != "plan now" || textBuf.String() != "Calling tools" {
		t.Fatalf("unexpected deltas think=%q text=%q", thinkBuf.String(), textBuf.String())
	}
	if strings.Join(starts, ",") != "call_a:read,call_b:stat" {
		t.Fatalf("unexpected starts: %v", starts)
	}
	if argsByID["call_a"] != `{"p":"a.go"}` || argsByID["call_b"] != `{"p":"b.go"}` {
		t.Fatalf("unexpected argsByID: %v", argsByID)
	}
	if len(resp1.Blocks) != 4 || resp1.Blocks[0].Kind != ir.BlockThinking || resp1.Blocks[1].Kind != ir.BlockText || resp1.Blocks[2].Kind != ir.BlockToolUse || resp1.Blocks[3].Kind != ir.BlockToolUse {
		t.Fatalf("unexpected block order: %+v", resp1.Blocks)
	}
	if resp1.Usage.InputTokens != 50 || resp1.Usage.OutputTokens != 20 || resp1.Usage.CacheReadTokens != 15 || resp1.Usage.ReasoningTokens != 8 {
		t.Fatalf("unexpected usage: %+v", resp1.Usage)
	}

	// Turn 2: JSON fallback with finish_reason="tool_calls"
	var fbStart string
	resp2, err := m.RunTurn(context.Background(), TurnRequest{
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "go"}}},
			{Role: "assistant", Blocks: resp1.Blocks},
			{Role: "user", Blocks: []ir.ContentBlock{
				{Kind: ir.BlockToolResult, ToolCallID: "call_a", ToolOutput: "content a"},
				{Kind: ir.BlockToolResult, ToolCallID: "call_b", ToolOutput: "stat b"},
			}},
		},
		Tools: []ir.ToolDef{{Name: "finish"}},
	}, TurnCallbacks{
		OnToolCallStart: func(id, name string) { fbStart = id + ":" + name },
	})
	if err != nil {
		t.Fatalf("chat JSON fallback tool_calls failed: %v", err)
	}
	if resp2.StopReason != "tool_use" || fbStart != "call_c:finish" || len(resp2.Blocks) != 1 || resp2.Blocks[0].ToolInput["ok"] != true {
		t.Fatalf("unexpected fallback resp2: %+v start=%q", resp2, fbStart)
	}

	// Turn 3: max_tokens partial + clean EOF without [DONE]
	resp3, err := m.RunTurn(context.Background(), TurnRequest{
		Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "long"}}}},
	}, TurnCallbacks{})
	if err != nil {
		t.Fatalf("chat max_tokens turn 3 failed: %v", err)
	}
	if resp3.StopReason != "max_tokens" || !resp3.Partial || len(resp3.Blocks) != 1 || resp3.Blocks[0].Text != "truncated text" {
		t.Fatalf("unexpected partial resp3: %+v", resp3)
	}
}

func TestRunTurnOpenAIAndGrokResponsesStreamingToolsAndIncomplete(t *testing.T) {
	t.Parallel()
	for _, proto := range []ir.ProtocolID{ir.ProtocolOpenAIResponses, ir.ProtocolGrokResponses} {
		t.Run(string(proto), func(t *testing.T) {
			t.Parallel()
			turn := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				turn++
				if r.URL.Path != "/v1/responses" {
					t.Errorf("bad path %s", r.URL.Path)
				}
				rawBody, _ := io.ReadAll(r.Body)
				var doc map[string]any
				if err := json.Unmarshal(rawBody, &doc); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if doc["store"] != false || doc["stream"] != true {
					t.Errorf("expected store=false and stream=true, got %s", rawBody)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if turn == 1 {
					_, _ = io.WriteString(w,
						sseEvent("response.created", `{"type":"response.created","response":{"id":"resp_1"}}`)+
							sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_sig_1"}}`)+
							sseEvent("response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"thinking..."}`)+
							sseEvent("response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","status":"completed","encrypted_content":"enc_sig_1","summary":[{"type":"summary_text","text":"thinking..."}]}}`)+
							sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","status":"in_progress","content":[]}}`)+
							sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"delta":"checking "}`)+
							sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"delta":"repo"}`)+
							sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":2,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"grep","arguments":""}}`)+
							sseEvent("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":2,"delta":"{\"q\":"}`)+
							sseEvent("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":2,"delta":"\"TODO\"}"}`)+
							sseEvent("response.function_call_arguments.done", `{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":2,"arguments":"{\"q\":\"TODO\"}"}`)+
							sseEvent("response.output_item.done", `{"type":"response.output_item.done","output_index":2,"item":{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_1","name":"grep","arguments":"{\"q\":\"TODO\"}"}}`)+
							sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":3,"item":{"id":"ctc_1","type":"custom_tool_call","call_id":"call_2","name":"apply_patch","input":""}}`)+
							sseEvent("response.custom_tool_call_input.delta", `{"type":"response.custom_tool_call_input.delta","item_id":"ctc_1","output_index":3,"delta":"*** Begin Patch"}`)+
							sseEvent("response.output_item.done", `{"type":"response.output_item.done","output_index":3,"item":{"id":"ctc_1","type":"custom_tool_call","status":"completed","call_id":"call_2","name":"apply_patch","input":"*** Begin Patch"}}`)+
							sseEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"id":"rs_1","type":"reasoning","status":"completed","encrypted_content":"enc_sig_1","summary":[{"type":"summary_text","text":"thinking..."}]},{"id":"msg_1","type":"message","status":"completed","content":[{"type":"output_text","text":"checking repo"}]},{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_1","name":"grep","arguments":"{\"q\":\"TODO\"}"},{"id":"ctc_1","type":"custom_tool_call","status":"completed","call_id":"call_2","name":"apply_patch","input":"*** Begin Patch"}],"usage":{"input_tokens":70,"output_tokens":30,"input_tokens_details":{"cached_tokens":20},"output_tokens_details":{"reasoning_tokens":10}}}}`),
					)
					return
				}
				// Turn 2: verify function_call_output, custom_tool_call, and custom_tool_call_output round-trip & test response.incomplete (max_output_tokens)
				if !strings.Contains(string(rawBody), `"type":"function_call_output"`) || !strings.Contains(string(rawBody), `"call_id":"call_1"`) {
					t.Errorf("turn 2 missing function_call_output: %s", rawBody)
				}
				if !strings.Contains(string(rawBody), `"type":"custom_tool_call"`) || !strings.Contains(string(rawBody), `"type":"custom_tool_call_output"`) || !strings.Contains(string(rawBody), `"call_id":"call_2"`) {
					t.Errorf("turn 2 missing custom_tool_call round-trip: %s", rawBody)
				}
				if proto == ir.ProtocolGrokResponses && strings.Contains(string(rawBody), `"encrypted_content"`) {
					t.Errorf("grok responses should not replay openai encrypted reasoning: %s", rawBody)
				}
				_, _ = io.WriteString(w,
					sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"partial answer"}`)+
						sseEvent("response.incomplete", `{"type":"response.incomplete","response":{"id":"resp_2","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"partial answer"}]}],"usage":{"input_tokens":80,"output_tokens":50}}}`),
				)
			}))
			defer srv.Close()

			m := Model{Name: "gpt-5", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: proto}}
			var thinkBuf, textBuf strings.Builder
			var starts []string
			argsByID := map[string]string{}

			resp1, err := m.RunTurn(context.Background(), TurnRequest{
				System:    "sys",
				Messages:  []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "find"}}}},
				Tools:     []ir.ToolDef{{Name: "grep"}, {Kind: "custom", Name: "apply_patch"}},
				Reasoning: &ir.ReasoningConfig{Effort: "medium"},
			}, TurnCallbacks{
				OnThinkingDelta: func(d string) { thinkBuf.WriteString(d) },
				OnTextDelta:     func(d string) { textBuf.WriteString(d) },
				OnToolCallStart: func(id, name string) { starts = append(starts, id+":"+name) },
				OnToolCallDelta: func(id, d string) { argsByID[id] += d },
			})
			if err != nil {
				t.Fatalf("responses turn 1 failed: %v", err)
			}
			if resp1.StopReason != "tool_use" || resp1.Partial {
				t.Fatalf("unexpected stop/partial: %+v", resp1)
			}
			// Verify ZERO duplication from completed snapshot
			if thinkBuf.String() != "thinking..." || textBuf.String() != "checking repo" {
				t.Fatalf("duplicated deltas think=%q text=%q", thinkBuf.String(), textBuf.String())
			}
			if strings.Join(starts, ",") != "call_1:grep,call_2:apply_patch" {
				t.Fatalf("unexpected starts: %v", starts)
			}
			if argsByID["call_1"] != `{"q":"TODO"}` || argsByID["call_2"] != `*** Begin Patch` {
				t.Fatalf("unexpected argsByID: %v", argsByID)
			}
			if len(resp1.Blocks) != 4 || resp1.Blocks[0].ThoughtSignature != "enc_sig_1" || resp1.Blocks[2].ToolInput["q"] != "TODO" || resp1.Blocks[3].ToolInput["input"] != "*** Begin Patch" {
				t.Fatalf("unexpected blocks: %+v", resp1.Blocks)
			}
			if resp1.Usage.InputTokens != 70 || resp1.Usage.OutputTokens != 30 || resp1.Usage.CacheReadTokens != 20 || resp1.Usage.ReasoningTokens != 10 {
				t.Fatalf("unexpected usage: %+v", resp1.Usage)
			}

			// Turn 2: incomplete max_output_tokens -> Partial: true
			resp2, err := m.RunTurn(context.Background(), TurnRequest{
				Messages: []ir.CanonicalMessage{
					{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "find"}}},
					{Role: "assistant", Blocks: resp1.Blocks},
					{Role: "user", Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolResult, ToolCallID: "call_1", ToolOutput: "a.go:1"},
						{Kind: ir.BlockToolResult, ToolCallID: "call_2", ToolOutput: "patched", IsCustom: true},
					}},
				},
			}, TurnCallbacks{})
			if err != nil {
				t.Fatalf("responses turn 2 failed: %v", err)
			}
			if resp2.StopReason != "max_tokens" || !resp2.Partial || len(resp2.Blocks) != 1 || resp2.Blocks[0].Text != "partial answer" {
				t.Fatalf("unexpected partial resp2: %+v", resp2)
			}
		})
	}
}

func TestRunTurnPartialMaxTokensStopSequenceAndOutputIndexFallback(t *testing.T) {
	t.Parallel()

	t.Run("anthropic_max_tokens_and_stop_sequence", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			reason  string
			partial bool
		}{
			{"max_tokens", true},
			{"stop_sequence", false},
		} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w,
					sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)+
						sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"cut"}}`)+
						sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)+
						sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"`+tc.reason+`"},"usage":{"output_tokens":9}}`)+
						sseEvent("message_stop", `{"type":"message_stop"}`),
				)
			}))
			m := Model{Name: "claude-sonnet-4-5", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: ir.ProtocolAnthropicMessages}}
			resp, err := m.RunTurn(context.Background(), TurnRequest{
				Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "go"}}}},
			}, TurnCallbacks{})
			srv.Close()
			if err != nil || resp.StopReason != tc.reason || resp.Partial != tc.partial {
				t.Fatalf("reason=%s got resp=%+v err=%v", tc.reason, resp, err)
			}
		}
	})

	t.Run("responses_completed_with_incomplete_status_and_output_index_tool_delta", func(t *testing.T) {
		t.Parallel()
		turn := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			turn++
			w.Header().Set("Content-Type", "text/event-stream")
			if turn == 1 {
				// Tool delta keyed ONLY by output_index (no item_id/call_id on delta)
				_, _ = io.WriteString(w,
					sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"call_idx","name":"run_cmd","arguments":""}}`)+
						sseEvent("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"cmd\":\"ls\"}"}`)+
						sseEvent("response.completed", `{"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"type":"function_call","status":"completed","call_id":"call_idx","name":"run_cmd","arguments":"{\"cmd\":\"ls\"}"}]}}`),
				)
				return
			}
			// response.completed event with status == "incomplete" and max_output_tokens
			_, _ = io.WriteString(w,
				sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"half"}`)+
					sseEvent("response.completed", `{"type":"response.completed","response":{"id":"r2","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"half"}]}]}}`),
			)
		}))
		defer srv.Close()

		m := Model{Name: "grok-4", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: ir.ProtocolGrokResponses}}
		var gotDelta string
		resp1, err := m.RunTurn(context.Background(), TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ls"}}}},
		}, TurnCallbacks{
			OnToolCallDelta: func(id, d string) { gotDelta += id + ":" + d },
		})
		if err != nil || resp1.StopReason != "tool_use" || gotDelta != `call_idx:{"cmd":"ls"}` || len(resp1.Blocks) != 1 || resp1.Blocks[0].ToolInput["cmd"] != "ls" {
			t.Fatalf("unexpected output_index tool resp: %+v delta=%q err=%v", resp1, gotDelta, err)
		}

		resp2, err := m.RunTurn(context.Background(), TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "more"}}}},
		}, TurnCallbacks{})
		if err != nil || resp2.StopReason != "max_tokens" || !resp2.Partial || resp2.Blocks[0].Text != "half" {
			t.Fatalf("unexpected completed-incomplete resp: %+v err=%v", resp2, err)
		}
	})

	t.Run("gemini_max_tokens_and_json_fallback_tool_call", func(t *testing.T) {
		t.Parallel()
		turn := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			turn++
			if turn == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, sseEvent("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"cut"}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":10}}`))
				return
			}
			// JSON fallback returning a functionCall with finishReason STOP
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"ping","args":{"host":"127.0.0.1"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3}}`)
		}))
		defer srv.Close()

		m := Model{Name: "gemini-2.5-pro", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: ir.ProtocolGemini}}
		resp1, err := m.RunTurn(context.Background(), TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "long"}}}},
		}, TurnCallbacks{})
		if err != nil || resp1.StopReason != "max_tokens" || !resp1.Partial || resp1.Blocks[0].Text != "cut" {
			t.Fatalf("unexpected gemini max_tokens: %+v err=%v", resp1, err)
		}

		resp2, err := m.RunTurn(context.Background(), TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ping"}}}},
		}, TurnCallbacks{})
		if err != nil || resp2.StopReason != "tool_use" || resp2.Partial || len(resp2.Blocks) != 1 || resp2.Blocks[0].ToolName != "ping" || resp2.Blocks[0].ToolInput["host"] != "127.0.0.1" {
			t.Fatalf("unexpected gemini json fallback: %+v err=%v", resp2, err)
		}
	})

	t.Run("kiro_json_fallback", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"content":"kiro json ok","inputTokens":7,"outputTokens":3}`)
		}))
		defer srv.Close()

		m := Model{Name: "claude-sonnet-4", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: ir.ProtocolKiroEventStream}}
		resp, err := m.RunTurn(context.Background(), TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
		}, TurnCallbacks{})
		if err != nil || resp.StopReason != "end_turn" || len(resp.Blocks) != 1 || resp.Blocks[0].Text != "kiro json ok" || resp.Usage.InputTokens != 7 || resp.Usage.OutputTokens != 3 {
			t.Fatalf("unexpected kiro json fallback: %+v err=%v", resp, err)
		}
	})
}

func TestRunTurnGeminiThoughtSignatureAndToolRoundTrip(t *testing.T) {
	t.Parallel()
	const sigThought = "Cg10aG91Z2h0X3NpZ18x"
	const sigTool = "Cg10b29sX3NpZ18y"
	turn := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn++
		if r.URL.Path != "/v1beta/models/gemini-3-pro:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" || r.Header.Get("X-Goog-Api-Key") != "AIza-test" {
			t.Errorf("bad gemini request: %s?%s %+v", r.URL.Path, r.URL.RawQuery, r.Header)
		}
		rawBody, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if turn == 1 {
			if !strings.Contains(string(rawBody), `"functionDeclarations"`) || !strings.Contains(string(rawBody), `"includeThoughts":true`) {
				t.Errorf("missing gemini tools or thinkingConfig: %s", rawBody)
			}
			_, _ = io.WriteString(w,
				sseEvent("", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"reasoning step","thought":true}]}}]}`)+
					sseEvent("", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"","thought":true,"thoughtSignature":"`+sigThought+`"}]}}]}`)+
					sseEvent("", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Tokyo"}},"thoughtSignature":"`+sigTool+`"}]}}]}`)+
					sseEvent("", `{"candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":10,"thoughtsTokenCount":6,"cachedContentTokenCount":4}}`),
			)
			return
		}
		// Turn 2: verify thoughtSignature preserved AND functionResponse carries function name
		s := string(rawBody)
		if !strings.Contains(s, sigThought) || !strings.Contains(s, sigTool) || !strings.Contains(s, `"functionResponse"`) || !strings.Contains(s, `"name":"get_weather"`) {
			t.Errorf("turn 2 missing thoughtSignature or functionResponse: %s", s)
		}
		_, _ = io.WriteString(w,
			sseEvent("", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Tokyo is sunny."}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":5}}`),
		)
	}))
	defer srv.Close()

	m := Model{Name: "gemini-3-pro", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "AIza-test", Protocol: ir.ProtocolGemini}}
	tools := []ir.ToolDef{{Name: "get_weather", Description: "Weather", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}}}}

	var thinkBuf strings.Builder
	var toolID, toolName, toolArgs string
	resp1, err := m.RunTurn(context.Background(), TurnRequest{
		System:    "Be helpful.",
		Messages:  []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "weather in Tokyo?"}}}},
		Tools:     tools,
		Reasoning: &ir.ReasoningConfig{Effort: "high"},
	}, TurnCallbacks{
		OnThinkingDelta: func(d string) { thinkBuf.WriteString(d) },
		OnToolCallStart: func(id, name string) { toolID, toolName = id, name },
		OnToolCallDelta: func(id, d string) { toolArgs += d },
	})
	if err != nil {
		t.Fatalf("gemini turn 1 failed: %v", err)
	}
	if resp1.StopReason != "tool_use" || resp1.Partial || thinkBuf.String() != "reasoning step" {
		t.Fatalf("unexpected turn 1: %+v think=%q", resp1, thinkBuf.String())
	}
	if toolID == "" || toolName != "get_weather" || toolArgs != `{"city":"Tokyo"}` {
		t.Fatalf("unexpected tool callback: id=%q name=%q args=%q", toolID, toolName, toolArgs)
	}
	if len(resp1.Blocks) != 2 || resp1.Blocks[0].ThoughtSignature != sigThought || resp1.Blocks[1].ThoughtSignature != sigTool || resp1.Blocks[1].ToolInput["city"] != "Tokyo" {
		t.Fatalf("thoughtSignature not preserved: %+v", resp1.Blocks)
	}
	if resp1.Usage.InputTokens != 20 || resp1.Usage.OutputTokens != 16 || resp1.Usage.ReasoningTokens != 6 || resp1.Usage.CacheReadTokens != 4 {
		t.Fatalf("unexpected usage: %+v", resp1.Usage)
	}

	// Turn 2 round-trip: pass resp1.Blocks + BlockToolResult (omit ToolName to verify ID lookup!)
	resp2, err := m.RunTurn(context.Background(), TurnRequest{
		System: "Be helpful.",
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "weather in Tokyo?"}}},
			{Role: "assistant", Blocks: resp1.Blocks},
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolResult, ToolCallID: resp1.Blocks[1].ToolCallID, ToolOutput: "24C sunny"}}},
		},
		Tools: tools,
	}, TurnCallbacks{})
	if err != nil {
		t.Fatalf("gemini turn 2 failed: %v", err)
	}
	if resp2.StopReason != "end_turn" || len(resp2.Blocks) != 1 || resp2.Blocks[0].Text != "Tokyo is sunny." {
		t.Fatalf("unexpected turn 2: %+v", resp2)
	}
}

func TestRunTurnKiroEventStreamToolsTruncationAndRoundTrip(t *testing.T) {
	t.Parallel()
	turn := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn++
		if r.URL.Path != "/generateAssistantResponse" || r.Header.Get("Accept") != "" || r.Header.Get("x-amzn-codewhisperer-optout") != "true" {
			t.Errorf("bad kiro request: %s %+v", r.URL.Path, r.Header)
		}
		rawBody, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		switch turn {
		case 1:
			if !strings.Contains(string(rawBody), `"toolSpecification"`) {
				t.Errorf("turn 1 missing kiro toolSpecification: %s", rawBody)
			}
			var buf bytes.Buffer
			buf.Write(kiroFrame(t, "event", "reasoningContentEvent", `{"text":"checking ","signature":"kiro_sig"}`))
			buf.Write(kiroFrame(t, "event", "assistantResponseEvent", `{"content":"Reading file"}`))
			buf.Write(kiroFrame(t, "event", "toolUseEvent", `{"toolUseId":"tu_1","name":"read_file","input":"{\"path\":","stop":false}`))
			buf.Write(kiroFrame(t, "event", "toolUseEvent", `{"toolUseId":"tu_1","name":"read_file","input":"\"go.mod\"}","stop":true}`))
			buf.Write(kiroFrame(t, "event", "meteringEvent", `{"usage":{"inputTokens":90,"outputTokens":25,"cacheReadInputTokens":12}}`))
			buf.Write(kiroFrame(t, "event", "assistantResponseEvent", `{"stopReason":"TOOL_USE"}`))
			_, _ = w.Write(buf.Bytes())
		case 2:
			if !strings.Contains(string(rawBody), `"toolResults"`) || !strings.Contains(string(rawBody), `"toolUseId":"tu_1"`) {
				t.Errorf("turn 2 missing kiro toolResults: %s", rawBody)
			}
			var buf bytes.Buffer
			buf.Write(kiroFrame(t, "event", "assistantResponseEvent", `{"content":"Partial output"}`))
			buf.Write(kiroFrame(t, "event", "assistantResponseEvent", `{"stopReason":"MAX_TOKENS"}`))
			_, _ = w.Write(buf.Bytes())
		case 3:
			// Truncated binary EventStream frame -> must fail!
			valid := kiroFrame(t, "event", "assistantResponseEvent", `{"content":"cut off"}`)
			_, _ = w.Write(valid[:len(valid)-5])
		case 4:
			// Unstopped toolUseEvent (stop:false without stop:true) -> must fail!
			var buf bytes.Buffer
			buf.Write(kiroFrame(t, "event", "toolUseEvent", `{"toolUseId":"tu_cut","name":"read_file","input":"{\"path\":","stop":false}`))
			_, _ = w.Write(buf.Bytes())
		case 5:
			// Content filter refusal -> must fail!
			_, _ = w.Write(kiroFrame(t, "event", "assistantResponseEvent", `{"stopReason":"CONTENT_FILTERED"}`))
		case 6:
			// EventStream exception frame -> must fail!
			_, _ = w.Write(kiroFrame(t, "exception", "", `{"message":"throttled"}`))
		}
	}))
	defer srv.Close()

	m := Model{Name: "claude-sonnet-4", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "kiro-tok", Protocol: ir.ProtocolKiroEventStream}}
	var thinkBuf, textBuf strings.Builder
	var toolStart, toolDelta string
	var gotUsage ir.Usage

	resp1, err := m.RunTurn(context.Background(), TurnRequest{
		System:   "sys",
		Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "read go.mod"}}}},
		Tools:    []ir.ToolDef{{Name: "read_file", Description: "Read file"}},
	}, TurnCallbacks{
		OnThinkingDelta: func(d string) { thinkBuf.WriteString(d) },
		OnTextDelta:     func(d string) { textBuf.WriteString(d) },
		OnToolCallStart: func(id, name string) { toolStart = id + ":" + name },
		OnToolCallDelta: func(id, d string) { toolDelta += d },
		OnUsage:         func(u ir.Usage) { gotUsage = u },
	})
	if err != nil {
		t.Fatalf("kiro turn 1 failed: %v", err)
	}
	if resp1.StopReason != "tool_use" || resp1.Partial {
		t.Fatalf("unexpected kiro turn 1: %+v", resp1)
	}
	if thinkBuf.String() != "checking " || textBuf.String() != "Reading file" || toolStart != "tu_1:read_file" || toolDelta != `{"path":"go.mod"}` {
		t.Fatalf("unexpected kiro callbacks: think=%q text=%q start=%q delta=%q", thinkBuf.String(), textBuf.String(), toolStart, toolDelta)
	}
	if len(resp1.Blocks) != 3 || resp1.Blocks[0].ThoughtSignature != "kiro_sig" || resp1.Blocks[2].ToolInput["path"] != "go.mod" {
		t.Fatalf("unexpected kiro blocks: %+v", resp1.Blocks)
	}
	if gotUsage.InputTokens != 90 || gotUsage.OutputTokens != 25 || gotUsage.CacheReadTokens != 12 {
		t.Fatalf("unexpected kiro usage: %+v", gotUsage)
	}

	// Turn 2: toolResult round-trip + MAX_TOKENS partial
	resp2, err := m.RunTurn(context.Background(), TurnRequest{
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "read go.mod"}}},
			{Role: "assistant", Blocks: resp1.Blocks},
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolResult, ToolCallID: "tu_1", ToolOutput: "module agent_deck"}}},
		},
	}, TurnCallbacks{})
	if err != nil {
		t.Fatalf("kiro turn 2 failed: %v", err)
	}
	if resp2.StopReason != "max_tokens" || !resp2.Partial || len(resp2.Blocks) != 1 || resp2.Blocks[0].Text != "Partial output" {
		t.Fatalf("unexpected kiro turn 2: %+v", resp2)
	}

	// Turns 3..6: truncation, unstopped tool, refusal, exception must all fail!
	for i := 3; i <= 6; i++ {
		if resp, err := m.RunTurn(context.Background(), TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: fmt.Sprintf("fail %d", i)}}}},
		}, TurnCallbacks{}); !errors.Is(err, ErrResponse) || len(resp.Blocks) != 0 {
			t.Fatalf("kiro failure case %d should return ErrResponse, got resp=%+v err=%v", i, resp, err)
		}
	}
}

func TestRunTurnRejectsErrorsRefusalsAndInvalidRequests(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		proto  ir.ProtocolID
		status int
		body   string
	}{
		{name: "http_206", proto: ir.ProtocolOpenAIChat, status: http.StatusPartialContent, body: sseEvent("", `{"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`) + sseEvent("", `[DONE]`)},
		{name: "http_500", proto: ir.ProtocolAnthropicMessages, status: http.StatusInternalServerError, body: `{"error":"boom"}`},
		{name: "sse_error_event", proto: ir.ProtocolAnthropicMessages, status: 200, body: sseEvent("error", `{"type":"error","error":{"type":"overloaded_error"}}`)},
		{name: "openai_chat_refusal_delta", proto: ir.ProtocolOpenAIChat, status: 200, body: sseEvent("", `{"choices":[{"index":0,"delta":{"refusal":"nope"},"finish_reason":"stop"}]}`) + sseEvent("", `[DONE]`)},
		{name: "responses_refusal_delta", proto: ir.ProtocolOpenAIResponses, status: 200, body: sseEvent("response.refusal.delta", `{"type":"response.refusal.delta","delta":"no"}`) + sseEvent("response.completed", `{"type":"response.completed","response":{"status":"completed","output":[]}}`)},
		{name: "responses_incomplete_content_filter", proto: ir.ProtocolOpenAIResponses, status: 200, body: sseEvent("response.incomplete", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[{"type":"message","content":[{"type":"output_text","text":"cut"}]}]}}`)},
		{name: "gemini_safety_finish", proto: ir.ProtocolGemini, status: 200, body: sseEvent("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"cut"}]},"finishReason":"SAFETY"}]}`)},
		{name: "anthropic_refusal_stop", proto: ir.ProtocolAnthropicMessages, status: 200, body: sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"no"}}`) + sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"refusal"}}`) + sseEvent("message_stop", `{"type":"message_stop"}`)},
		{name: "truncated_openai_chat", proto: ir.ProtocolOpenAIChat, status: 200, body: sseEvent("", `{"choices":[{"index":0,"delta":{"content":"partial"}}]}`)},
		{name: "truncated_gemini", proto: ir.ProtocolGemini, status: 200, body: sseEvent("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"partial"}]}}]}`)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: tc.proto}}
			if resp, err := m.RunTurn(context.Background(), TurnRequest{
				Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
			}, TurnCallbacks{}); !errors.Is(err, ErrResponse) || len(resp.Blocks) != 0 {
				t.Fatalf("case %s should fail with ErrResponse, got resp=%+v err=%v", tc.name, resp, err)
			}
		})
	}

	// Invalid TurnRequest must be rejected before hitting the network.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid TurnRequest reached server")
	}))
	defer srv.Close()
	m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, Protocol: ir.ProtocolOpenAIChat}}
	for _, bad := range []TurnRequest{
		{},
		{System: "\xff", Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}}},
		{Messages: []ir.CanonicalMessage{{Role: "system", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "escalate"}}}}},
		{Messages: []ir.CanonicalMessage{{Role: "user", Blocks: nil}}},
		{Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ok"}}}}, Tools: []ir.ToolDef{{Name: " "}}},
	} {
		if _, err := m.RunTurn(context.Background(), bad, TurnCallbacks{}); !errors.Is(err, ErrResponse) {
			t.Fatalf("expected ErrResponse for invalid request %+v, got %v", bad, err)
		}
	}
}

func TestContextCancellationPreservedAcrossHeadersStreamingAndReadAll(t *testing.T) {
	t.Parallel()

	t.Run("cancel_during_headers", func(t *testing.T) {
		t.Parallel()
		started := make(chan struct{})
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, Protocol: ir.ProtocolOpenAIChat}}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-started
			cancel()
		}()
		_, err := m.RunTurn(ctx, TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
		}, TurnCallbacks{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled during headers, got %v", err)
		}
	})

	t.Run("cancel_during_streaming_body", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, _ := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, sseEvent("", `{"choices":[{"index":0,"delta":{"content":"first"}}]}`))
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, Protocol: ir.ProtocolOpenAIChat}}
		ctx, cancel := context.WithCancel(context.Background())
		var once sync.Once
		_, err := m.RunTurn(ctx, TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
		}, TurnCallbacks{
			OnTextDelta: func(delta string) {
				once.Do(cancel)
			},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled mid-stream, got %v", err)
		}
	})

	t.Run("cancel_during_non_streaming_readall", func(t *testing.T) {
		t.Parallel()
		started := make(chan struct{})
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, _ := w.(http.Flusher)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"par`)
			if flusher != nil {
				flusher.Flush()
			}
			close(started)
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, Protocol: ir.ProtocolOpenAIChat}}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-started
			cancel()
		}()
		_, _, err := m.Generate(ctx, "", "hi")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled during ReadAll, got %v", err)
		}
	})

	t.Run("cancel_stream_messages_waiting_for_next_chunk", func(t *testing.T) {
		t.Parallel()
		chunkSent := make(chan struct{})
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, _ := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, sseEvent("", `{"choices":[{"index":0,"delta":{"content":"first"}}]}`))
			if flusher != nil {
				flusher.Flush()
			}
			close(chunkSent)
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, Protocol: ir.ProtocolOpenAIChat}}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-chunkSent
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		_, _, err := m.StreamMessages(ctx, "", []Message{{Role: "user", Text: "hi"}}, func(string) {})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from StreamMessages mid-stream, got %v", err)
		}
	})
}

func TestStructuredHTTPAndStreamAPIErrorContextOverflow(t *testing.T) {
	t.Parallel()

	t.Run("http_400_openai_context_length_exceeded", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"This model's maximum context length is 128000 tokens. However, your messages resulted in 135000 tokens.","type":"invalid_request_error","param":"messages","code":"context_length_exceeded"}}`)
		}))
		defer srv.Close()

		m := Model{Name: "gpt-5", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "sk-test", Protocol: ir.ProtocolOpenAIResponses}}

		// RunTurn
		_, err := m.RunTurn(context.Background(), TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "huge prompt"}}}},
		}, TurnCallbacks{})
		if !errors.Is(err, ErrContextOverflow) || !errors.Is(err, ErrResponse) {
			t.Fatalf("RunTurn expected ErrContextOverflow & ErrResponse, got %v", err)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("RunTurn expected *APIError, got %T (%v)", err, err)
		}
		if apiErr.StatusCode != http.StatusBadRequest || apiErr.Code != "context_length_exceeded" || !apiErr.ContextOverflow || !strings.Contains(apiErr.Message, "128000 tokens") {
			t.Fatalf("unexpected APIError: %+v", apiErr)
		}
		if !strings.Contains(apiErr.Error(), "400") || !strings.Contains(apiErr.Error(), "context_length_exceeded") {
			t.Fatalf("unexpected APIError.Error(): %q", apiErr.Error())
		}

		// Generate
		_, _, err = m.Generate(context.Background(), "sys", "huge prompt")
		if !errors.Is(err, ErrContextOverflow) || !errors.Is(err, ErrResponse) {
			t.Fatalf("Generate expected ErrContextOverflow & ErrResponse, got %v", err)
		}

		// StreamMessages
		_, _, err = m.StreamMessages(context.Background(), "sys", []Message{{Role: "user", Text: "huge prompt"}}, func(string) {})
		if !errors.Is(err, ErrContextOverflow) || !errors.Is(err, ErrResponse) {
			t.Fatalf("StreamMessages expected ErrContextOverflow & ErrResponse, got %v", err)
		}
	})

	t.Run("http_envelopes_and_secret_redaction", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name         string
			proto        ir.ProtocolID
			status       int
			body         string
			wantOverflow bool
			wantCode     string
			wantMsgSub   string
		}{
			{
				name:         "anthropic_prompt_too_long",
				proto:        ir.ProtocolAnthropicMessages,
				status:       http.StatusBadRequest,
				body:         `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`,
				wantOverflow: true,
				wantCode:     "invalid_request_error",
				wantMsgSub:   "prompt is too long",
			},
			{
				name:         "gemini_array_wrapped_exceeds_maximum",
				proto:        ir.ProtocolGemini,
				status:       http.StatusBadRequest,
				body:         `[{"error":{"code":400,"message":"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576).","status":"INVALID_ARGUMENT"}}]`,
				wantOverflow: true,
				wantCode:     "INVALID_ARGUMENT",
				wantMsgSub:   "exceeds the maximum",
			},
			{
				name:         "kiro_http_413_payload_too_large",
				proto:        ir.ProtocolKiroEventStream,
				status:       http.StatusRequestEntityTooLarge,
				body:         `{"__type":"com.amazon.codewhisperer#ContentLengthExceededException","message":"Payload too large"}`,
				wantOverflow: true,
				wantCode:     "ContentLengthExceededException",
				wantMsgSub:   "Payload too large",
			},
			{
				name:         "generic_detail_token_limit",
				proto:        ir.ProtocolOpenAIChat,
				status:       http.StatusUnprocessableEntity,
				body:         `{"detail":"Input exceeds token limit for this model"}`,
				wantOverflow: true,
				wantMsgSub:   "token limit",
			},
			{
				name:         "non_overflow_auth_error_redacts_secrets",
				proto:        ir.ProtocolOpenAIChat,
				status:       http.StatusUnauthorized,
				body:         `{"error":{"code":"invalid_api_key","message":"Incorrect key sk-proj-secret1234567890abcd Authorization: Bearer my_jwt_token_99999 ?key=AIzaSySecretKey123456789012345"}}`,
				wantOverflow: false,
				wantCode:     "invalid_api_key",
				wantMsgSub:   "[REDACTED]",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()

				m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: tc.proto}}
				_, err := m.RunTurn(context.Background(), TurnRequest{
					Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
				}, TurnCallbacks{})
				if !errors.Is(err, ErrResponse) {
					t.Fatalf("expected ErrResponse, got %v", err)
				}
				if errors.Is(err, ErrContextOverflow) != tc.wantOverflow {
					t.Fatalf("ErrContextOverflow=%v want %v (err=%v)", errors.Is(err, ErrContextOverflow), tc.wantOverflow, err)
				}
				var apiErr *APIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("expected *APIError, got %T", err)
				}
				if apiErr.StatusCode != tc.status {
					t.Fatalf("StatusCode=%d want %d", apiErr.StatusCode, tc.status)
				}
				if tc.wantCode != "" && apiErr.Code != tc.wantCode {
					t.Fatalf("Code=%q want %q", apiErr.Code, tc.wantCode)
				}
				if tc.wantMsgSub != "" && !strings.Contains(apiErr.Message, tc.wantMsgSub) {
					t.Fatalf("Message=%q missing %q", apiErr.Message, tc.wantMsgSub)
				}
				if strings.Contains(apiErr.Error(), "sk-proj-secret") || strings.Contains(apiErr.Error(), "my_jwt_token_99999") || strings.Contains(apiErr.Error(), "AIzaSySecretKey") {
					t.Fatalf("secret leaked in APIError: %q", apiErr.Error())
				}
			})
		}
	})

	t.Run("mid_stream_error_events_preserve_context_overflow", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			proto       ir.ProtocolID
			contentType string
			body        []byte
			wantCode    string
		}{
			{
				name:        "anthropic_sse_error",
				proto:       ir.ProtocolAnthropicMessages,
				contentType: "text/event-stream",
				body:        []byte(sseEvent("error", `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 205000 tokens > 200000"}}`)),
				wantCode:    "invalid_request_error",
			},
			{
				name:        "openai_responses_failed_event",
				proto:       ir.ProtocolOpenAIResponses,
				contentType: "text/event-stream",
				body: []byte(sseEvent("response.created", `{"type":"response.created","response":{"id":"r1"}}`) +
					sseEvent("response.failed", `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}}}`)),
				wantCode: "context_length_exceeded",
			},
			{
				name:        "openai_responses_error_event",
				proto:       ir.ProtocolGrokResponses,
				contentType: "text/event-stream",
				body:        []byte(sseEvent("error", `{"type":"error","code":"string_above_max_length","message":"input string_above_max_length"}`)),
				wantCode:    "string_above_max_length",
			},
			{
				name:        "openai_chat_stream_error",
				proto:       ir.ProtocolOpenAIChat,
				contentType: "text/event-stream",
				body:        []byte(sseEvent("", `{"error":{"code":"context_length_exceeded","message":"maximum context length exceeded"}}`)),
				wantCode:    "context_length_exceeded",
			},
			{
				name:        "gemini_stream_error",
				proto:       ir.ProtocolGemini,
				contentType: "text/event-stream",
				body:        []byte(sseEvent("", `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Request payload too large: exceeds the maximum token limit"}}`)),
				wantCode:    "INVALID_ARGUMENT",
			},
			{
				name:        "kiro_eventstream_exception",
				proto:       ir.ProtocolKiroEventStream,
				contentType: kiro.EventStreamContentType,
				body: func() []byte {
					raw, err := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
						Headers: []kiro.EventStreamHeader{
							kiro.StringHeader(":message-type", "exception"),
							kiro.StringHeader(":exception-type", "ContentLengthExceededException"),
							kiro.StringHeader(":content-type", "application/json"),
						},
						Payload: []byte(`{"message":"Input is too long."}`),
					})
					if err != nil {
						t.Fatalf("encode kiro exception: %v", err)
					}
					return raw
				}(),
				wantCode: "ContentLengthExceededException",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", tc.contentType)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(tc.body)
				}))
				defer srv.Close()

				m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: tc.proto}}
				_, err := m.RunTurn(context.Background(), TurnRequest{
					Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
				}, TurnCallbacks{})
				if !errors.Is(err, ErrContextOverflow) || !errors.Is(err, ErrResponse) {
					t.Fatalf("RunTurn %s expected ErrContextOverflow & ErrResponse, got %v", tc.name, err)
				}
				var apiErr *APIError
				if !errors.As(err, &apiErr) || !apiErr.ContextOverflow || apiErr.Code != tc.wantCode {
					t.Fatalf("RunTurn %s unexpected APIError: %+v", tc.name, apiErr)
				}

				if tc.proto != ir.ProtocolKiroEventStream {
					_, _, err = m.StreamMessages(context.Background(), "", []Message{{Role: "user", Text: "hi"}}, func(string) {})
					if !errors.Is(err, ErrContextOverflow) || !errors.Is(err, ErrResponse) {
						t.Fatalf("StreamMessages %s expected ErrContextOverflow & ErrResponse, got %v", tc.name, err)
					}
				}
			})
		}
	})
}

func TestRunTurnMaxTokensPartialAllSixProtocolsStreamingAndNonStreaming(t *testing.T) {
	t.Parallel()

	kiroMaxTokensBin := func() []byte {
		var buf bytes.Buffer
		buf.Write(kiroFrame(t, "event", "assistantResponseEvent", `{"content":"kiro truncated"}`))
		buf.Write(kiroFrame(t, "event", "assistantResponseEvent", `{"stopReason":"MAX_TOKENS"}`))
		return buf.Bytes()
	}()

	cases := []struct {
		name        string
		proto       ir.ProtocolID
		contentType string
		body        []byte
		wantText    string
	}{
		{
			name:        "anthropic_stream_max_tokens",
			proto:       ir.ProtocolAnthropicMessages,
			contentType: "text/event-stream",
			body: []byte(sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`) +
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ant stream cut"}}`) +
				sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`) +
				sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":16}}`) +
				sseEvent("message_stop", `{"type":"message_stop"}`)),
			wantText: "ant stream cut",
		},
		{
			name:        "anthropic_json_max_tokens",
			proto:       ir.ProtocolAnthropicMessages,
			contentType: "application/json",
			body:        []byte(`{"id":"msg_cut","type":"message","role":"assistant","content":[{"type":"text","text":"ant json cut"}],"stop_reason":"max_tokens","usage":{"input_tokens":5,"output_tokens":16}}`),
			wantText:    "ant json cut",
		},
		{
			name:        "openai_chat_stream_length",
			proto:       ir.ProtocolOpenAIChat,
			contentType: "text/event-stream",
			body: []byte(sseEvent("", `{"choices":[{"index":0,"delta":{"content":"chat stream cut"},"finish_reason":"length"}]}`) +
				sseEvent("", `[DONE]`)),
			wantText: "chat stream cut",
		},
		{
			name:        "openai_chat_json_length",
			proto:       ir.ProtocolOpenAIChat,
			contentType: "application/json",
			body:        []byte(`{"id":"c_cut","choices":[{"index":0,"message":{"role":"assistant","content":"chat json cut"},"finish_reason":"length"}],"usage":{"prompt_tokens":5,"completion_tokens":16}}`),
			wantText:    "chat json cut",
		},
		{
			name:        "openai_responses_stream_incomplete",
			proto:       ir.ProtocolOpenAIResponses,
			contentType: "text/event-stream",
			body: []byte(sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"resp stream cut"}`) +
				sseEvent("response.incomplete", `{"type":"response.incomplete","response":{"id":"r_cut","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"resp stream cut"}]}]}}`)),
			wantText: "resp stream cut",
		},
		{
			name:        "openai_responses_json_incomplete_with_tool_call",
			proto:       ir.ProtocolOpenAIResponses,
			contentType: "application/json",
			body:        []byte(`{"id":"r_cut_json","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"resp json cut"}]},{"type":"function_call","status":"incomplete","call_id":"call_cut","name":"read","arguments":"{\"p\":\"a\"}"}]}`),
			wantText:    "resp json cut",
		},
		{
			name:        "grok_responses_stream_incomplete",
			proto:       ir.ProtocolGrokResponses,
			contentType: "text/event-stream",
			body: []byte(sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"grok stream cut"}`) +
				sseEvent("response.incomplete", `{"type":"response.incomplete","response":{"id":"g_cut","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"grok stream cut"}]}]}}`)),
			wantText: "grok stream cut",
		},
		{
			name:        "grok_responses_json_incomplete",
			proto:       ir.ProtocolGrokResponses,
			contentType: "application/json",
			body:        []byte(`{"id":"g_cut_json","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"grok json cut"}]}]}`),
			wantText:    "grok json cut",
		},
		{
			name:        "gemini_stream_max_tokens",
			proto:       ir.ProtocolGemini,
			contentType: "text/event-stream",
			body:        []byte(sseEvent("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"gem stream cut"}]},"finishReason":"MAX_TOKENS"}]}`)),
			wantText:    "gem stream cut",
		},
		{
			name:        "gemini_json_max_tokens",
			proto:       ir.ProtocolGemini,
			contentType: "application/json",
			body:        []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"gem json cut"}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":16}}`),
			wantText:    "gem json cut",
		},
		{
			name:        "kiro_eventstream_max_tokens",
			proto:       ir.ProtocolKiroEventStream,
			contentType: kiro.EventStreamContentType,
			body:        kiroMaxTokensBin,
			wantText:    "kiro truncated",
		},
		{
			name:        "kiro_json_max_tokens",
			proto:       ir.ProtocolKiroEventStream,
			contentType: "application/json",
			body:        []byte(`{"content":"kiro json cut","stopReason":"MAX_TOKENS","inputTokens":5,"outputTokens":16}`),
			wantText:    "kiro json cut",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = w.Write(tc.body)
			}))
			defer srv.Close()

			m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "k", Protocol: tc.proto}}
			resp, err := m.RunTurn(context.Background(), TurnRequest{
				Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "write long"}}}},
			}, TurnCallbacks{})
			if err != nil {
				t.Fatalf("%s failed: %v", tc.name, err)
			}
			if !resp.Partial || resp.StopReason != "max_tokens" {
				t.Fatalf("%s expected Partial=true StopReason=max_tokens, got %+v", tc.name, resp)
			}
			foundText := false
			for _, b := range resp.Blocks {
				if b.Kind == ir.BlockText && b.Text == tc.wantText {
					foundText = true
				}
			}
			if !foundText {
				t.Fatalf("%s missing expected text %q in %+v", tc.name, tc.wantText, resp.Blocks)
			}
		})
	}
}

func TestRunTurnOpenAIResponsesCustomToolAndSignatureOnlyReasoningRoundTrip(t *testing.T) {
	t.Parallel()

	const rawPatch = "*** Begin Patch\n*** Update File: main.go\n+fmt.Println(\"ok\")\n*** End Patch"
	const encSig = "gAAAAAB_stateless_encrypted_reasoning_blob_1"

	for _, mode := range []string{"streaming", "non_streaming"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			turn := 0
			var turn1Payload map[string]any
			var turn2Payload map[string]any

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				turn++
				rawBody, _ := io.ReadAll(r.Body)
				if turn == 1 {
					if err := json.Unmarshal(rawBody, &turn1Payload); err != nil {
						t.Errorf("unmarshal turn 1 body: %v", err)
					}
					if mode == "streaming" {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w,
							sseEvent("response.created", `{"type":"response.created","response":{"id":"resp_rt_1"}}`)+
								// Signature-only reasoning item (empty summary!) with id rs_sig_1
								sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_sig_1","type":"reasoning","summary":[]}}`)+
								sseEvent("response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_sig_1","type":"reasoning","status":"completed","encrypted_content":"`+encSig+`","summary":[]}}`)+
								// Custom tool call item
								sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":1,"item":{"id":"ctc_1","type":"custom_tool_call","call_id":"call_custom_1","name":"apply_patch","input":""}}`)+
								sseEvent("response.custom_tool_call_input.delta", `{"type":"response.custom_tool_call_input.delta","item_id":"ctc_1","output_index":1,"delta":"*** Begin Patch\n*** Update File: main.go\n"}`)+
								sseEvent("response.custom_tool_call_input.delta", `{"type":"response.custom_tool_call_input.delta","item_id":"ctc_1","output_index":1,"delta":"+fmt.Println(\"ok\")\n*** End Patch"}`)+
								sseEvent("response.custom_tool_call_input.done", `{"type":"response.custom_tool_call_input.done","item_id":"ctc_1","output_index":1,"input":"*** Begin Patch\n*** Update File: main.go\n+fmt.Println(\"ok\")\n*** End Patch"}`)+
								sseEvent("response.output_item.done", `{"type":"response.output_item.done","output_index":1,"item":{"id":"ctc_1","type":"custom_tool_call","status":"completed","call_id":"call_custom_1","name":"apply_patch","input":"*** Begin Patch\n*** Update File: main.go\n+fmt.Println(\"ok\")\n*** End Patch"}}`)+
								sseEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_rt_1","status":"completed","output":[{"id":"rs_sig_1","type":"reasoning","status":"completed","encrypted_content":"`+encSig+`","summary":[]},{"id":"ctc_1","type":"custom_tool_call","status":"completed","call_id":"call_custom_1","name":"apply_patch","input":"*** Begin Patch\n*** Update File: main.go\n+fmt.Println(\"ok\")\n*** End Patch"}],"usage":{"input_tokens":50,"output_tokens":20}}}`),
						)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"resp_rt_1","status":"completed","output":[{"id":"rs_sig_1","type":"reasoning","status":"completed","encrypted_content":"`+encSig+`","summary":[]},{"id":"ctc_1","type":"custom_tool_call","status":"completed","call_id":"call_custom_1","name":"apply_patch","input":"*** Begin Patch\n*** Update File: main.go\n+fmt.Println(\"ok\")\n*** End Patch"}],"usage":{"input_tokens":50,"output_tokens":20}}`)
					return
				}

				if err := json.Unmarshal(rawBody, &turn2Payload); err != nil {
					t.Errorf("unmarshal turn 2 body: %v", err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w,
					sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"Patched."}`)+
						sseEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_rt_2","status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"Patched."}]}],"usage":{"input_tokens":60,"output_tokens":5}}}`),
				)
			}))
			defer srv.Close()

			m := Model{Name: "gpt-5-codex", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "sk-test", Protocol: ir.ProtocolOpenAIResponses}}
			thinkDeltaCalls := 0
			resp1, err := m.RunTurn(context.Background(), TurnRequest{
				Messages:  []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "patch main.go"}}}},
				Tools:     []ir.ToolDef{{Kind: "custom", Name: "apply_patch"}},
				Reasoning: &ir.ReasoningConfig{Effort: "high"},
			}, TurnCallbacks{
				OnThinkingDelta: func(string) { thinkDeltaCalls++ },
			})
			if err != nil {
				t.Fatalf("turn 1 failed: %v", err)
			}
			if turn1Payload["store"] != false {
				t.Fatalf("turn 1 expected store=false, got %v", turn1Payload["store"])
			}
			if !hasResponsesIncludeItem(turn1Payload["include"], responsesIncludeEncryptedReasoning) {
				t.Fatalf("turn 1 expected include to contain %q, got %#v", responsesIncludeEncryptedReasoning, turn1Payload["include"])
			}
			if thinkDeltaCalls != 0 {
				t.Fatalf("expected 0 OnThinkingDelta calls for signature-only reasoning, got %d", thinkDeltaCalls)
			}
			if len(resp1.Blocks) != 2 {
				t.Fatalf("expected 2 blocks (signature-only thinking + custom_tool_call), got %+v", resp1.Blocks)
			}
			thinkBlk := resp1.Blocks[0]
			if thinkBlk.Kind != ir.BlockThinking || thinkBlk.Thinking != "" || thinkBlk.ThoughtSignature != encSig || ir.RawString(thinkBlk.RawExtras["id"]) != "rs_sig_1" {
				t.Fatalf("unexpected signature-only thinking block: %+v", thinkBlk)
			}
			toolBlk := resp1.Blocks[1]
			if toolBlk.Kind != ir.BlockToolUse || !toolBlk.IsCustom || toolBlk.ToolCallID != "call_custom_1" || toolBlk.ToolName != "apply_patch" || toolBlk.RawInput != rawPatch {
				t.Fatalf("unexpected custom tool block: %+v", toolBlk)
			}

			// Turn 2: send resp1.Blocks + custom tool result back on store:false
			resp2, err := m.RunTurn(context.Background(), TurnRequest{
				Messages: []ir.CanonicalMessage{
					{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "patch main.go"}}},
					{Role: "assistant", Blocks: resp1.Blocks},
					{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolResult, ToolCallID: "call_custom_1", ToolOutput: "patch applied", IsCustom: true}}},
				},
				Tools: []ir.ToolDef{{Kind: "custom", Name: "apply_patch"}},
			}, TurnCallbacks{})
			if err != nil {
				t.Fatalf("turn 2 failed: %v", err)
			}
			if resp2.StopReason != "end_turn" || len(resp2.Blocks) != 1 || resp2.Blocks[0].Text != "Patched." {
				t.Fatalf("unexpected turn 2 resp: %+v", resp2)
			}

			// Verify exact wire format of turn 2 request (store:false, include:[reasoning.encrypted_content], reasoning w/ summary:[] + encrypted_content + id, custom_tool_call, custom_tool_call_output)
			if turn2Payload["store"] != false {
				t.Fatalf("expected store=false, got %v", turn2Payload["store"])
			}
			if !hasResponsesIncludeItem(turn2Payload["include"], responsesIncludeEncryptedReasoning) {
				t.Fatalf("turn 2 expected include to contain %q, got %#v", responsesIncludeEncryptedReasoning, turn2Payload["include"])
			}
			inputs, _ := turn2Payload["input"].([]any)
			var sawReasoning, sawCustomCall, sawCustomOutput bool
			for _, rawItem := range inputs {
				item, _ := rawItem.(map[string]any)
				switch item["type"] {
				case "reasoning":
					sawReasoning = true
					summary, ok := item["summary"].([]any)
					if !ok || len(summary) != 0 {
						t.Fatalf("expected empty summary array [] on signature-only reasoning, got %#v", item["summary"])
					}
					if item["encrypted_content"] != encSig || item["id"] != "rs_sig_1" {
						t.Fatalf("reasoning item missing encrypted_content or id: %#v", item)
					}
				case "custom_tool_call":
					sawCustomCall = true
					if item["call_id"] != "call_custom_1" || item["name"] != "apply_patch" || item["input"] != rawPatch {
						t.Fatalf("unexpected custom_tool_call wire item: %#v", item)
					}
				case "custom_tool_call_output":
					sawCustomOutput = true
					if item["call_id"] != "call_custom_1" || item["output"] != "patch applied" {
						t.Fatalf("unexpected custom_tool_call_output wire item: %#v", item)
					}
				case "function_call", "function_call_output":
					t.Fatalf("custom tool must NOT downgrade to %s: %#v", item["type"], item)
				}
			}
			if !sawReasoning || !sawCustomCall || !sawCustomOutput {
				t.Fatalf("turn 2 missing items: reasoning=%v custom_call=%v custom_output=%v payload=%#v", sawReasoning, sawCustomCall, sawCustomOutput, turn2Payload)
			}
		})
	}
}

func hasResponsesIncludeItem(raw any, want string) bool {
	items, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, it := range items {
		if s, ok := it.(string); ok && s == want {
			return true
		}
	}
	return false
}

func TestOpenAIResponsesStatelessIncludeEncryptedReasoning(t *testing.T) {
	t.Parallel()

	enabledTrue := true
	enabledFalse := false

	t.Run("run_turn_wire_payloads", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			proto       ir.ProtocolID
			reasoning   *ir.ReasoningConfig
			wantInclude bool
		}{
			{
				name:        "openai_default_nil_reasoning",
				proto:       ir.ProtocolOpenAIResponses,
				reasoning:   nil,
				wantInclude: true,
			},
			{
				name:        "openai_effort_only",
				proto:       ir.ProtocolOpenAIResponses,
				reasoning:   &ir.ReasoningConfig{Effort: "high"},
				wantInclude: true,
			},
			{
				name:        "openai_explicit_enabled",
				proto:       ir.ProtocolOpenAIResponses,
				reasoning:   &ir.ReasoningConfig{Enabled: &enabledTrue, Effort: "low"},
				wantInclude: true,
			},
			{
				name:        "openai_explicit_disabled",
				proto:       ir.ProtocolOpenAIResponses,
				reasoning:   &ir.ReasoningConfig{Enabled: &enabledFalse},
				wantInclude: false,
			},
			{
				name:        "grok_does_not_force_openai_include",
				proto:       ir.ProtocolGrokResponses,
				reasoning:   &ir.ReasoningConfig{Effort: "high"},
				wantInclude: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var gotBody map[string]any
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					if err := json.Unmarshal(raw, &gotBody); err != nil {
						t.Errorf("unmarshal request: %v", err)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w,
						sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"ok"}`)+
							sseEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_inc_1","status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":2}}}`),
					)
				}))
				defer srv.Close()

				m := Model{Name: "gpt-5-codex", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "sk-test", Protocol: tc.proto}}
				resp, err := m.RunTurn(context.Background(), TurnRequest{
					Messages:  []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
					Reasoning: tc.reasoning,
				}, TurnCallbacks{})
				if err != nil {
					t.Fatalf("RunTurn failed: %v", err)
				}
				if resp.StopReason != "end_turn" || len(resp.Blocks) != 1 || resp.Blocks[0].Text != "ok" {
					t.Fatalf("unexpected response: %+v", resp)
				}
				if gotBody["store"] != false {
					t.Fatalf("expected store=false, got %#v", gotBody["store"])
				}
				hasInc := hasResponsesIncludeItem(gotBody["include"], responsesIncludeEncryptedReasoning)
				if hasInc != tc.wantInclude {
					t.Fatalf("include %q present=%v, want %v (payload=%#v)", responsesIncludeEncryptedReasoning, hasInc, tc.wantInclude, gotBody)
				}
				if !tc.wantInclude {
					if _, exists := gotBody["include"]; exists {
						t.Fatalf("expected no include field, got %#v", gotBody["include"])
					}
				}
			})
		}
	})

	t.Run("generate_and_stream_messages_wire_payloads", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			proto       ir.ProtocolID
			wantInclude bool
		}{
			{name: "openai_responses", proto: ir.ProtocolOpenAIResponses, wantInclude: true},
			{name: "grok_responses", proto: ir.ProtocolGrokResponses, wantInclude: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var bodies []map[string]any
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					var doc map[string]any
					if err := json.Unmarshal(raw, &doc); err != nil {
						t.Errorf("unmarshal request: %v", err)
					}
					bodies = append(bodies, doc)
					if doc["stream"] == true {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w,
							sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","delta":"streamed"}`)+
								sseEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_sm_1","status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"streamed"}]}],"usage":{"input_tokens":5,"output_tokens":3}}}`),
						)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"resp_gen_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"generated"}]}],"usage":{"input_tokens":4,"output_tokens":2}}`)
				}))
				defer srv.Close()

				m := Model{Name: "gpt-5-codex", Upstream: ir.UpstreamSpec{BaseURL: srv.URL, APIKey: "sk-test", Protocol: tc.proto}}
				gotGen, _, err := m.Generate(context.Background(), "sys", "hello")
				if err != nil || gotGen != "generated" {
					t.Fatalf("Generate got %q err=%v", gotGen, err)
				}
				var deltaBuf strings.Builder
				gotStream, _, err := m.StreamMessages(context.Background(), "sys", []Message{{Role: "user", Text: "hello"}}, func(d string) {
					deltaBuf.WriteString(d)
				})
				if err != nil || gotStream != "streamed" || deltaBuf.String() != "streamed" {
					t.Fatalf("StreamMessages got %q delta=%q err=%v", gotStream, deltaBuf.String(), err)
				}
				if len(bodies) != 2 {
					t.Fatalf("expected 2 HTTP requests, got %d", len(bodies))
				}
				for i, doc := range bodies {
					if doc["store"] != false {
						t.Fatalf("request %d expected store=false, got %#v", i, doc["store"])
					}
					hasInc := hasResponsesIncludeItem(doc["include"], responsesIncludeEncryptedReasoning)
					if hasInc != tc.wantInclude {
						t.Fatalf("request %d include %q present=%v, want %v (payload=%#v)", i, responsesIncludeEncryptedReasoning, hasInc, tc.wantInclude, doc)
					}
				}
			})
		}
	})

	t.Run("merge_existing_include_without_duplicates", func(t *testing.T) {
		t.Parallel()
		codec, ok := registry.Get(ir.ProtocolOpenAIResponses)
		if !ok {
			t.Fatal("openai_responses codec not registered")
		}

		// Case 1: merge with pre-existing include entries.
		canon := &ir.CanonicalRequest{
			Model:          "gpt-5-codex",
			SourceProtocol: ir.ProtocolOpenAIResponses,
			Messages:       []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
			RawExtras: map[string]json.RawMessage{
				"include": json.RawMessage(`["web_search_call.action.sources"]`),
			},
		}
		configureStatelessResponsesExtras(canon, codec.Family(), ir.ProtocolOpenAIResponses)
		encoded, err := codec.EncodeRequest(canon, "gpt-5-codex")
		if err != nil {
			t.Fatalf("EncodeRequest failed: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(encoded, &doc); err != nil {
			t.Fatalf("unmarshal encoded: %v", err)
		}
		inc, _ := doc["include"].([]any)
		if len(inc) != 2 || inc[0] != "web_search_call.action.sources" || inc[1] != responsesIncludeEncryptedReasoning {
			t.Fatalf("expected merged include entries, got %#v", doc["include"])
		}

		// Case 2: idempotent when reasoning.encrypted_content already exists.
		configureStatelessResponsesExtras(canon, codec.Family(), ir.ProtocolOpenAIResponses)
		encoded2, err := codec.EncodeRequest(canon, "gpt-5-codex")
		if err != nil {
			t.Fatalf("second EncodeRequest failed: %v", err)
		}
		var doc2 map[string]any
		if err := json.Unmarshal(encoded2, &doc2); err != nil {
			t.Fatalf("unmarshal second encoded: %v", err)
		}
		inc2, _ := doc2["include"].([]any)
		if len(inc2) != 2 || inc2[0] != "web_search_call.action.sources" || inc2[1] != responsesIncludeEncryptedReasoning {
			t.Fatalf("expected deduplicated include entries, got %#v", doc2["include"])
		}
	})
}

func TestRunTurnKiroInvalidStateMetadataUsageAndHTMLUnescape(t *testing.T) {
	t.Parallel()
	makeFrame := func(eventType, payload string) []byte {
		b, err := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
			Headers: []kiro.EventStreamHeader{
				kiro.StringHeader(":message-type", "event"),
				kiro.StringHeader(":event-type", eventType),
				kiro.StringHeader(":content-type", "application/json"),
			},
			Payload: []byte(payload),
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// 1. Partial text followed by invalidStateEvent must fail (never return success).
	var badStream bytes.Buffer
	badStream.Write(makeFrame("assistantResponseEvent", `{"content":"partial answer"}`))
	badStream.Write(makeFrame("invalidStateEvent", `{"reason":"INVALID_MODEL_ID","message":"bad state"}`))
	srvBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		_, _ = w.Write(badStream.Bytes())
	}))
	defer srvBad.Close()

	mBad := Model{Name: "claude-sonnet-4", Upstream: ir.UpstreamSpec{BaseURL: srvBad.URL, APIKey: "k", Protocol: ir.ProtocolID("kiro")}}
	if resp, err := mBad.RunTurn(context.Background(), TurnRequest{
		Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
	}, TurnCallbacks{}); err == nil {
		t.Fatalf("expected invalidStateEvent to fail RunTurn, got success: %+v", resp)
	}

	// 2. metadataEvent.tokenUsage, float meteringEvent.usage, HTML entities, thinking signature & messageStop.
	var okStream bytes.Buffer
	okStream.Write(makeFrame("reasoningContentEvent", `{"text":"plan","signature":"kiro_sig_1"}`))
	okStream.Write(makeFrame("assistantResponseEvent", `{"content":"a &lt; b &amp; c"}`))
	okStream.Write(makeFrame("meteringEvent", `{"usage":0.042}`))
	okStream.Write(makeFrame("metadataEvent", `{"tokenUsage":{"uncachedInputTokens":60,"cacheReadInputTokens":40,"outputTokens":25}}`))
	okStream.Write(makeFrame("messageStop", `{"stopReason":"END_TURN"}`))
	srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "" {
			t.Errorf("kiro alias unexpectedly sent Accept header: %q", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		_, _ = w.Write(okStream.Bytes())
	}))
	defer srvOK.Close()

	mOK := Model{Name: "claude-sonnet-4", Upstream: ir.UpstreamSpec{BaseURL: srvOK.URL, APIKey: "k", Protocol: ir.ProtocolID("kiro")}}
	resp, err := mOK.RunTurn(context.Background(), TurnRequest{
		Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
	}, TurnCallbacks{})
	if err != nil {
		t.Fatalf("RunTurn Kiro failed: %v", err)
	}
	if resp.Usage.InputTokens != 100 || resp.Usage.CacheReadTokens != 40 || resp.Usage.OutputTokens != 25 {
		t.Fatalf("unexpected Kiro metadataEvent usage: %+v", resp.Usage)
	}
	var gotText, gotSig string
	for _, b := range resp.Blocks {
		if b.Kind == ir.BlockText {
			gotText = b.Text
		}
		if b.Kind == ir.BlockThinking {
			gotSig = b.ThoughtSignature
		}
	}
	if gotText != "a < b & c" || gotSig != "kiro_sig_1" {
		t.Fatalf("unexpected Kiro blocks (HTML unescape / signature): text=%q sig=%q blocks=%+v", gotText, gotSig, resp.Blocks)
	}
}
