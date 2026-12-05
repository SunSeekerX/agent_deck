package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestResponseIdentityObservesClientWireWithoutChangingIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		proto  ir.ProtocolID
		wire   string
		id     string
		stream bool
	}{
		{"claude", ir.ProtocolAnthropicMessages, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_native\"}}\n\n", "msg_native", true},
		{"responses", ir.ProtocolOpenAIResponses, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_native\"}}\n\n", "resp_native", true},
		{"json_prefix", ir.ProtocolOpenAIResponses, `{"id":"resp_large","output":"` + strings.Repeat("x", 100000) + `"}`, "resp_large", false},
		{"tool_is_not_response", ir.ProtocolOpenAIResponses, "data: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"tool_id\"}}\n\n", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRecorder()
			w := newResponseIdentityWriter(r, tc.proto, tc.stream)
			for i := 0; i < len(tc.wire); i += 7 {
				if _, err := w.Write([]byte(tc.wire[i:min(i+7, len(tc.wire))])); err != nil {
					t.Fatal(err)
				}
			}
			if w.id != tc.id {
				t.Fatalf("id=%q want=%q", w.id, tc.id)
			}
			if r.Body.String() != tc.wire {
				t.Fatal("wire changed")
			}
		})
	}
}

func TestResponseIdentitySurvivesGatewayLogAndStorage(t *testing.T) {
	for _, translated := range []bool{false, true} {
		t.Run(map[bool]string{false: "native", true: "translated"}[translated], func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if translated {
					_, _ = w.Write([]byte(`{"id":"chatcmpl_native","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`))
				} else {
					_, _ = w.Write([]byte(`{"id":"msg_native","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":100,"output_tokens":20},"stop_reason":"end_turn"}`))
				}
			}))
			defer up.Close()
			proto := appcfg.ProtocolAnthropicMessages
			if translated {
				proto = appcfg.ProtocolOpenAIChat
			}
			s := NewServer()
			s.ReloadConfig(appcfg.GatewayConfig{AgentModes: map[string]string{"claude": string(appcfg.RouteRouting)}, Upstreams: []appcfg.GatewayUpstream{{ID: "u", Name: "u", Protocol: proto, BaseURL: up.URL, Enabled: true}}})
			logged := make(chan RequestLog, 1)
			s.SetLogHook(func(r RequestLog) { logged <- r })
			rr := httptest.NewRecorder()
			s.Handler().ServeHTTP(rr, httptest.NewRequest("POST", "/proxy/claude/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":20,"messages":[{"role":"user","content":"hello"}]}`)))
			if rr.Code != 200 {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			var body struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			var log RequestLog
			select {
			case log = <-logged:
			case <-time.After(time.Second):
				t.Fatal("log missing")
			}
			if body.ID == "" || log.ResponseID != body.ID {
				t.Fatalf("client id=%q log id=%q", body.ID, log.ResponseID)
			}
			adb, err := storage.OpenAnalyticsDB(":memory:", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer adb.Close()
			store := OpenStore(&storage.Hub{Analytics: adb})
			if err := store.AppendLog(model.GatewayLogRow{ResponseID: log.ResponseID, Timestamp: log.Timestamp, AgentID: log.AgentID, StatusCode: log.StatusCode, UpstreamModel: log.UpstreamModel, InputTokens: log.InputTokens, OutputTokens: log.OutputTokens}); err != nil {
				t.Fatal(err)
			}
			rows, err := store.RecentLogs(1)
			if err != nil || len(rows) != 1 || rows[0].ResponseID != body.ID {
				t.Fatalf("stored receipt: %+v err=%v", rows, err)
			}
		})
	}
}
