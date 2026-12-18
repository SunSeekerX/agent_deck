package inference

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
)

func TestModelWireContracts(t *testing.T) {
	for _, tt := range []struct {
		kind                    ir.ProtocolID
		path, key, body, result string
	}{
		{ir.ProtocolOpenAIChat, "/v1/chat/completions", "Authorization", "messages", `{"id":"c","choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`},
		{ir.ProtocolOpenAIResponses, "/v1/responses", "Authorization", "input", `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":3,"output_tokens":4}}`},
		{ir.ProtocolGrokResponses, "/v1/responses", "Authorization", "input", `{"id":"r","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":3,"output_tokens":4}}`},
		{ir.ProtocolAnthropicMessages, "/v1/messages", "X-Api-Key", "messages", `{"id":"msg_1","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":4}}`},
		{ir.ProtocolGemini, "/v1beta/models/m:generateContent", "X-Goog-Api-Key", "contents", `{"candidates":[{"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}`},
	} {
		t.Run(string(tt.kind), func(t *testing.T) {
			svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != tt.path || !strings.Contains(r.Header.Get(tt.key), "sample") || r.Header.Get("x-sample") != "active" {
					t.Errorf("bad method, path or headers: %s %s", r.Method, r.URL.Path)
				}
				data, _ := io.ReadAll(r.Body)
				var body map[string]any
				if json.Unmarshal(data, &body) != nil || body[tt.body] == nil || body["stream"] == true || !strings.Contains(string(data), "the task") || !strings.Contains(string(data), "system role") {
					t.Errorf("bad payload %s", data)
				}
				if strings.Contains(string(data), "the follow-up") {
					assertConversation(t, tt.kind, body, tt.body)
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tt.result)
			}))
			defer svc.Close()
			m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: svc.URL, APIKey: "sample", Protocol: tt.kind, ExtraHeaders: map[string]string{"x-sample": "active"}}}
			got, n, e := m.Generate(context.Background(), "system role", "the task")
			if e != nil || got != "answer" || n != 7 {
				t.Fatalf("%q tokens=%d err=%v", got, n, e)
			}
			got, n, e = m.GenerateMessages(context.Background(), "system role", []Message{
				{Role: "user", Text: "the task"},
				{Role: "assistant", Text: "we discussed the draft"},
				{Role: "user", Text: "the follow-up"},
			})
			if e != nil || got != "answer" || n != 7 {
				t.Fatalf("follow-up %q tokens=%d err=%v", got, n, e)
			}
		})
	}
}

func TestKiroEventStreamConversation(t *testing.T) {
	t.Parallel()
	codec, _ := registry.Get(ir.ProtocolKiroEventStream)
	body, err := codec.(ir.ResponseCodec).EncodeResponse(&ir.CanonicalResponse{
		Blocks: []ir.ContentBlock{{Kind: ir.BlockThinking, Thinking: "private"}, {Kind: ir.BlockText, Text: "delivered"}},
		Usage:  ir.Usage{InputTokens: 11, OutputTokens: 5},
	}, "sample")
	if err != nil {
		t.Fatal(err)
	}
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/generateAssistantResponse" || r.Header.Get("Accept") != "" || r.Header.Get("x-amzn-codewhisperer-optout") != "true" {
			t.Error("the protocol-specific event stream header or endpoint was discarded")
		}
		payload, _ := io.ReadAll(r.Body)
		msg, err := codec.DecodeRequest(payload, "", false)
		if err != nil || len(msg.Messages) != 3 || msg.Messages[1].Role != "assistant" || msg.Messages[2].Role != "user" {
			t.Errorf("missing prior conversation in %s, err %v", payload, err)
		}
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		w.Write(body)
	}))
	defer svc.Close()
	for _, proto := range []ir.ProtocolID{ir.ProtocolKiroEventStream, ir.ProtocolID("kiro")} {
		m := Model{Name: "sample", Upstream: ir.UpstreamSpec{BaseURL: svc.URL, Protocol: proto}}
		text, n, err := m.GenerateMessages(context.Background(), "system", []Message{{"user", "first"}, {"assistant", "answer"}, {"user", "next"}})
		if err != nil || text != "delivered" || n != 16 {
			t.Errorf("proto=%s got %q, tokens %d, err %v", proto, text, n, err)
		}
	}
}

func assertConversation(t *testing.T, kind ir.ProtocolID, body map[string]any, field string) {
	t.Helper()
	items, _ := body[field].([]any)
	role := "assistant"
	switch kind {
	case ir.ProtocolOpenAIChat:
		if len(items) != 4 {
			t.Errorf("missing chat turns %v", items)
			return
		}
		first, _ := items[0].(map[string]any)
		if first["role"] != "system" {
			t.Errorf("expected separate system prompt %v", first)
		}
		items = items[1:]
	case ir.ProtocolGemini:
		role = "model"
	case ir.ProtocolOpenAIResponses, ir.ProtocolGrokResponses:
		if body["store"] != false || body["previous_response_id"] != nil {
			t.Errorf("provider state enabled in %v", body)
		}
	}
	if len(items) != 3 {
		t.Errorf("missing turns %v", items)
		return
	}
	for i, want := range []string{"user", role, "user"} {
		item, _ := items[i].(map[string]any)
		data, _ := json.Marshal(item)
		if item["role"] != want || !strings.Contains(string(data), []string{"the task", "we discussed the draft", "the follow-up"}[i]) {
			t.Errorf("bad turn %d: %s", i, data)
		}
	}
}

func TestInvalidConversationRejectedBeforeSending(t *testing.T) {
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid history reached the model")
	}))
	defer svc.Close()
	m := Model{Name: "model", Upstream: ir.UpstreamSpec{BaseURL: svc.URL, Protocol: ir.ProtocolOpenAIChat}}
	for _, msgs := range [][]Message{
		nil, {{"system", "bad"}}, {{"assistant", "bad"}}, {{"user", " "}}, {{"user", "a"}, {"assistant", "b"}},
		{{"user", "a"}, {"developer", "b"}, {"user", "c"}},
		{{"user", "a"}, {"user", "b"}, {"user", "c"}},
	} {
		if text, _, err := m.GenerateMessages(context.Background(), "", msgs); err == nil || text != "" {
			t.Errorf("accepted invalid turns %v", msgs)
		}
	}
}

func TestIncompleteModelResultsNeverBecomeDeliverables(t *testing.T) {
	for _, tc := range []struct {
		proto ir.ProtocolID
		raw   string
	}{
		{ir.ProtocolOpenAIResponses, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"declined"}]}]}`},
		{ir.ProtocolGrokResponses, `{"status":"completed","output":[{"type":"message","status":"incomplete","content":[{"type":"output_text","text":"partial"}]}]}`},
		{ir.ProtocolOpenAIResponses, `{"output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}]}`},
		{ir.ProtocolOpenAIResponses, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}],"error":{"message":"blocked"}}`},
		{ir.ProtocolOpenAIChat, `{"choices":[{"message":{"content":"partial","refusal":"declined"},"finish_reason":"stop"}]}`},
		{ir.ProtocolOpenAIChat, `{"choices":[{"message":{"content":"partial"},"finish_reason":"unexpected"}]}`},
		{ir.ProtocolOpenAIChat, `{"choices":[{"message":{"content":"partial"},"finish_reason":null}]}`},
		{ir.ProtocolGemini, `{"candidates":[{"content":{"parts":[{"text":"partial"}]},"finishReason":"OTHER"}]}`},
		{ir.ProtocolAnthropicMessages, `{"content":[{"type":"text","text":"partial"}],"stop_reason":"refusal"}`},
		{ir.ProtocolAnthropicMessages, `{"content":[{"type":"text","text":"partial"},{"type":"tool_use","id":"a","name":"x","input":{}}],"stop_reason":"end_turn"}`},
	} {
		t.Run(string(tc.proto), func(t *testing.T) {
			svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.raw) }))
			defer svc.Close()
			m := Model{Name: "model", Upstream: ir.UpstreamSpec{BaseURL: svc.URL, Protocol: tc.proto}}
			if text, _, err := m.Generate(context.Background(), "", "draft"); err == nil || text != "" {
				t.Errorf("returned %q for %s", text, tc.raw)
			}
		})
	}
}

func TestIncompleteAndRedirect(t *testing.T) {
	var code = 200
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code == 200 {
			io.WriteString(w, `{"status":"incomplete","output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}]}`)
			return
		}
		w.Header().Set("Location", "/private")
		w.WriteHeader(code)
	}))
	defer svc.Close()
	m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: svc.URL, Protocol: ir.ProtocolOpenAIResponses}}
	for _, state := range []int{200, 302, 401, 500} {
		code = state
		if v, _, e := m.Generate(context.Background(), "", "instruction"); e == nil || v != "" {
			t.Errorf("accepted %d partial response", state)
		}
	}
}
