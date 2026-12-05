package openaichat_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"agent_deck/internal/drivers/protocols/ir"
	openaichat "agent_deck/internal/drivers/protocols/openai_chat"
)

func TestOpenAIChatURLHeadersAndUsage(t *testing.T) {
	c := openaichat.New()
	if m, ok := c.MatchInbound(http.MethodPost, "/v1/chat/completions", nil); !ok || m.Protocol != ir.ProtocolOpenAIChat {
		t.Fatalf("unexpected match: ok=%v m=%+v", ok, m)
	}
	if got := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://open.bigmodel.cn/api/paas/v4/"}, "", false, false, ""); got != "https://open.bigmodel.cn/api/paas/v4/chat/completions" {
		t.Fatalf("unexpected URL: %q", got)
	}
	if got := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://api.openai.com"}, "", false, false, ""); got != "https://api.openai.com/v1/chat/completions" {
		t.Fatalf("unexpected bare URL: %q", got)
	}

	u := c.ExtractUsage([]byte(`{"usage":{"prompt_tokens":200,"completion_tokens":120,"prompt_tokens_details":{"cached_tokens":80},"completion_tokens_details":{"reasoning_tokens":90}}}`))
	if u.InputTokens != 200 || u.OutputTokens != 120 || u.CacheReadTokens != 80 || u.ReasoningTokens != 90 {
		t.Fatalf("unexpected usage: %+v", u)
	}
}

func TestOpenAIChatRoundTripReasoningEffortToolCallsAndRawExtras(t *testing.T) {
	c := openaichat.New()
	orig := `{
		"model": "gpt-5",
		"max_completion_tokens": 512,
		"reasoning_effort": "medium",
		"seed": 12345,
		"response_format": {"type": "json_object"},
		"stream": true,
		"messages": [
			{"role": "system", "content": "Sys."},
			{"role": "user", "content": "Check weather"},
			{"role": "assistant", "content": null, "tool_calls": [{"id": "call_1", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Shanghai\"}"}}]},
			{"role": "tool", "tool_call_id": "call_1", "content": "22C"}
		],
		"tools": [
			{"type": "function", "function": {"name": "get_weather", "parameters": {"type": "object"}}}
		]
	}`

	canon, err := c.DecodeRequest([]byte(orig), "", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	if canon.Reasoning == nil || canon.Reasoning.Effort != "medium" || canon.MaxTokens != 512 {
		t.Fatalf("unexpected canonical request: %+v", canon)
	}

	encoded, err := c.EncodeRequest(canon, "gpt-5")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["reasoning_effort"] != "medium" || doc["max_completion_tokens"] == nil || doc["max_tokens"] != nil {
		t.Fatalf("expected gpt-5 max_completion_tokens + reasoning_effort: %s", encoded)
	}
	if doc["seed"] == nil || doc["response_format"] == nil {
		t.Fatalf("RawExtras lost on round-trip: %s", encoded)
	}
	if doc["stream_options"] == nil {
		t.Fatalf("expected stream_options injected for stream=true: %s", encoded)
	}
}
