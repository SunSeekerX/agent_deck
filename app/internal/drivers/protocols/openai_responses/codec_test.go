package openairesponses_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agent_deck/internal/drivers/protocols/ir"
	openairesponses "agent_deck/internal/drivers/protocols/openai_responses"
)

func TestOpenAIResponsesMatchURLAndUsage(t *testing.T) {
	c := openairesponses.New()
	if m, ok := c.MatchInbound(http.MethodPost, "/v1/responses", nil); !ok || m.Protocol != ir.ProtocolOpenAIResponses {
		t.Fatalf("unexpected match: ok=%v m=%+v", ok, m)
	}
	gotURL := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://chatgpt.com/backend-api/codex"}, "", false, false, "")
	if gotURL != "https://chatgpt.com/backend-api/codex/responses" {
		t.Fatalf("unexpected URL: %q", gotURL)
	}

	u := c.ExtractUsage([]byte(`{"usage":{"input_tokens":60,"output_tokens":20,"input_tokens_details":{"cached_tokens":12},"output_tokens_details":{"reasoning_tokens":8}}}`))
	if u.InputTokens != 60 || u.OutputTokens != 20 || u.CacheReadTokens != 12 || u.ReasoningTokens != 8 {
		t.Fatalf("unexpected usage: %+v", u)
	}
}

func TestOpenAIResponsesRoundTripPreservesReasoningPrevIDCustomToolAndExtras(t *testing.T) {
	c := openairesponses.New()
	orig := `{
		"model": "gpt-5-codex",
		"instructions": "Be thorough.",
		"previous_response_id": "resp_prev_99",
		"max_output_tokens": 512,
		"reasoning": {"effort": "high", "summary": "auto"},
		"store": true,
		"include": ["reasoning.encrypted_content"],
		"prompt_cache_key": "sess_1",
		"tools": [
			{"type": "custom", "name": "apply_patch", "description": "Apply patch", "format": {"type": "grammar", "syntax": "lark"}}
		],
		"input": [
			{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "patch file"}]},
			{"type": "custom_tool_call", "call_id": "call_1", "name": "apply_patch", "input": "*** Begin Patch\n*** End Patch"},
			{"type": "custom_tool_call_output", "call_id": "call_1", "output": "ok"}
		]
	}`

	canon, err := c.DecodeRequest([]byte(orig), "", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	if canon.PreviousResponseID != "resp_prev_99" || canon.Reasoning == nil || canon.Reasoning.Effort != "high" {
		t.Fatalf("unexpected decoded request: %+v", canon)
	}
	if len(canon.Tools) != 1 || canon.Tools[0].Kind != "custom" || canon.Tools[0].Name != "apply_patch" {
		t.Fatalf("custom tool not preserved: %+v", canon.Tools)
	}

	out, err := c.EncodeRequest(canon, "gpt-5.4")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["model"] != "gpt-5.4" || doc["previous_response_id"] != "resp_prev_99" || doc["prompt_cache_key"] != "sess_1" || doc["store"] != true {
		t.Fatalf("fields or RawExtras lost: %s", out)
	}
	if !strings.Contains(string(out), `"type":"custom_tool_call"`) || !strings.Contains(string(out), `"type":"custom_tool_call_output"`) {
		t.Fatalf("custom tool call history lost: %s", out)
	}

	// 验证最小 max_output_tokens >= 16 保护
	canon.MaxTokens = 1
	clamped, err := c.EncodeRequest(canon, "gpt-5.4")
	if err != nil {
		t.Fatal(err)
	}
	clampedMap, _ := ir.DecodeJSONMap(clamped)
	if v, _ := ir.AsInt64(clampedMap["max_output_tokens"]); v != 16 {
		t.Fatalf("expected max_output_tokens clamped to 16, got %v", clampedMap["max_output_tokens"])
	}
}
