package gateway

import (
	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/kiro"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func makeKiroStreamFrame(t *testing.T, event string, payload any) []byte {
	t.Helper()
	raw, _ := json.Marshal(payload)
	b, e := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{Headers: []kiro.EventStreamHeader{kiro.StringHeader(":message-type", "event"), kiro.StringHeader(":event-type", event)}, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestKiroTruncatedFrameIsNotSuccess(t *testing.T) {
	first := makeKiroStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "partial"})
	next := makeKiroStreamFrame(t, "toolUseEvent", map[string]any{"name": "read_file", "toolUseId": "t1", "input": "{}", "stop": true})
	body := append(first, next[:12]...)
	w := httptest.NewRecorder()
	_, err := StreamKiroToAnthropic(bytes.NewReader(body), w, nil, "model")
	if err == nil {
		t.Fatalf("truncated frame accepted as successful completion: %s", w.Body.String())
	}
}
func TestKiroBadFirstFrameDoesNotReturnEmpty200(t *testing.T) {
	body := makeKiroStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "reply"})
	body[len(body)-1] ^= 1
	resp := &http.Response{Header: http.Header{"Content-Type": []string{kiro.EventStreamContentType}}, Body: io.NopCloser(bytes.NewReader(body))}
	w := httptest.NewRecorder()
	_, err := translateStreamResponse(appcfg.ProtocolAnthropicMessages, appcfg.ProtocolKiroEventStream, resp, w, "model", nil)
	if err == nil {
		t.Fatal("expected invalid CRC error")
	}
	if w.Code == 200 && !strings.Contains(w.Body.String(), "error") {
		t.Fatalf("upstream decode error exposed as empty success: status=%d body=%q err=%v", w.Code, w.Body.String(), err)
	}
}

func TestKiroInvalidFirstFrameAllClientProtocols(t *testing.T) {
	for _, proto := range []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses, appcfg.ProtocolGemini} {
		t.Run(string(proto), func(t *testing.T) {
			b := makeKiroStreamFrame(t, "assistantResponseEvent", map[string]any{"content": "reply"})
			b[len(b)-1] ^= 1
			w := httptest.NewRecorder()
			r := &http.Response{Body: io.NopCloser(bytes.NewReader(b))}
			_, err := translateStreamResponse(proto, appcfg.ProtocolKiroEventStream, r, w, "m", nil)
			if err == nil || w.Code != 502 {
				t.Fatalf("expected 502 before output, status=%d err=%v body=%s", w.Code, err, w.Body.String())
			}
		})
	}
}
func TestKiroToolArgumentsRequireStop(t *testing.T) {
	b := makeKiroStreamFrame(t, "toolUseEvent", map[string]any{"toolUseId": "t1", "name": "read_file", "input": "{\"path\":"})
	w := httptest.NewRecorder()
	_, err := StreamKiroToAnthropic(bytes.NewReader(b), w, nil, "m")
	if err == nil || strings.Contains(w.Body.String(), "event: message_stop") || !strings.Contains(w.Body.String(), "event: error") {
		t.Fatalf("unfinished tool must fail: %v %s", err, w.Body.String())
	}
}
