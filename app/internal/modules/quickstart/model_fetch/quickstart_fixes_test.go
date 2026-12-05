package modelfetch

import (
	"agent_deck/internal/core/config"
	"agent_deck/internal/modules/quickstart/relay_dir"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type recheckTransport func(*http.Request) (*http.Response, error)

func (f recheckTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func recheckResp(r *http.Request, b string, ct string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{ct}}, Body: io.NopCloser(strings.NewReader(b)), Request: r}
}
func TestQuickstartFixProbeMarksErrorsSuccessful(t *testing.T) {
	for _, body := range []string{`{"error":{"type":"invalid_api_key","message":"Denied"}}`, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\"}}\n\n", `{"data":[]}`} {
		c := &http.Client{Transport: recheckTransport(func(r *http.Request) (*http.Response, error) { return recheckResp(r, body, "application/json"), nil })}
		res := ProbeConnection(context.Background(), FetchRequest{BaseURL: "https://relay.example/v1", APIKey: "fake", Protocol: appcfg.ProtocolOpenAIResponses, Model: "model", Client: c})
		if res.OK {
			t.Fatalf("error body reported success: %s", body)
		}
	}
}
func TestQuickstartFixPoolDebtUnlimited(t *testing.T) {
	c := &http.Client{Transport: recheckTransport(func(r *http.Request) (*http.Response, error) {
		return recheckResp(r, `{"code":0,"data":{"isActive":true,"balance":"0","balanceCostUsed":"0","dailyQuota":"0","usedQuota":"0","allowGlobalBalanceEffective":true,"userPool":{"balance":"-1","balanceBase":"10","balanceUsed":"11","dailyQuota":"0","usedQuota":"0","dailyRemaining":"0"}}}`, "application/json"), nil
	})}
	res := InspectKey(context.Background(), "https://relay.example/api/common", "fake", relaydir.AdapterLLYSC, c)
	if res.Balance.Valid || res.Balance.Unlimited || res.Balance.InvalidReason != "exhausted" {
		t.Fatal(res)
	}
}

func TestQuickstartFixProbeValidResults(t *testing.T) {
	cases := []struct {
		p        appcfg.Protocol
		ct, body string
	}{
		{appcfg.ProtocolOpenAIResponses, "application/json", `{"id":"resp_test","object":"response","status":"completed","output":[]}`},
		{appcfg.ProtocolAnthropicMessages, "application/json", `{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"text","text":"H"}],"stop_reason":"max_tokens"}`},
		{appcfg.ProtocolOpenAIChat, "application/json", `{"id":"chat_test","choices":[{"message":{"role":"assistant","content":"H"},"finish_reason":"length"}]}`},
		{appcfg.ProtocolGemini, "application/json", `{"candidates":[{"content":{"parts":[{"text":"H"}],"role":"model"},"finishReason":"MAX_TOKENS"}]}`},
		{appcfg.ProtocolOpenAIResponses, "text/event-stream", "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[]}}\n\n"},
		{appcfg.ProtocolAnthropicMessages, "text/event-stream", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"role\":\"assistant\",\"content\":[]}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"},
		{appcfg.ProtocolOpenAIChat, "text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"H\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n"},
	}
	for _, tc := range cases {
		if err := validateInferenceProbeResponse(tc.p, tc.ct, []byte(tc.body)); err != nil {
			t.Fatalf("%s valid response rejected: %v", tc.p, err)
		}
	}
}
func TestQuickstartFixRejectTruncatedStream(t *testing.T) {
	body := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"role\":\"assistant\",\"content\":[]}}\n\n"
	if err := validateInferenceProbeResponse(appcfg.ProtocolAnthropicMessages, "text/event-stream", []byte(body)); err == nil {
		t.Fatal("truncated stream passed")
	}
}

type brokenProbeBody struct{ sent bool }

func (b *brokenProbeBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, `{"id":"resp","output":[]}`), nil
	}
	return 0, io.ErrUnexpectedEOF
}
func (b *brokenProbeBody) Close() error { return nil }
func TestQuickstartFixProbeReadError(t *testing.T) {
	c := &http.Client{Transport: recheckTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: &brokenProbeBody{}, Request: r}, nil
	})}
	res := ProbeConnection(context.Background(), FetchRequest{BaseURL: "https://relay.example/v1", APIKey: "fake", Model: "m", Protocol: appcfg.ProtocolOpenAIResponses, Client: c})
	if res.OK || !strings.Contains(res.Detail, "unexpected EOF") {
		t.Fatal(res)
	}
}

func TestQuickstartFixDefaultProtocolStream(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"content\":\"H\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n"
	if err := validateInferenceProbeResponse("", "text/event-stream", []byte(body)); err != nil {
		t.Fatal(err)
	}
}
