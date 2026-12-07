package anthropic_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agent_deck/internal/drivers/protocols/anthropic"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestAnthropicMatchURLAndHeaders(t *testing.T) {
	c := anthropic.New()

	if m, ok := c.MatchInbound(http.MethodPost, "/v1/messages", nil); !ok || m.Protocol != ir.ProtocolAnthropicMessages || m.IsCountTokens {
		t.Fatalf("unexpected match for /v1/messages: ok=%v m=%+v", ok, m)
	}
	if m, ok := c.MatchInbound(http.MethodPost, "/v1/messages/count_tokens", nil); !ok || !m.IsCountTokens {
		t.Fatalf("unexpected match for /v1/messages/count_tokens: ok=%v m=%+v", ok, m)
	}
	if _, ok := c.MatchInbound(http.MethodGet, "/v1/messages", nil); ok {
		t.Fatal("GET /v1/messages should not match")
	}

	url1 := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://api.anthropic.com"}, "", false, false, "")
	if url1 != "https://api.anthropic.com/v1/messages" {
		t.Fatalf("got %q", url1)
	}
	url2 := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://ark.cn-beijing.volces.com/api/v3"}, "", false, true, "")
	if url2 != "https://ark.cn-beijing.volces.com/api/v3/messages/count_tokens" {
		t.Fatalf("got %q", url2)
	}

	// 验证 x-api-key + anthropic-beta 同协议透传
	req, _ := http.NewRequest(http.MethodPost, url1, nil)
	incoming := http.Header{}
	incoming.Set("anthropic-version", "2024-01-01")
	incoming.Set("anthropic-beta", "prompt-caching-2024-07-31")
	c.ApplyUpstreamHeaders(req, incoming, ir.UpstreamSpec{APIKey: "sk-ant-1"}, true, true)
	if req.Header.Get("x-api-key") != "sk-ant-1" || req.Header.Get("anthropic-version") != "2024-01-01" || req.Header.Get("anthropic-beta") != "prompt-caching-2024-07-31" {
		t.Fatalf("unexpected headers: %+v", req.Header)
	}

	// 验证 X-Anthropic-Auth: bearer 模式且剥离内部提示头
	req2, _ := http.NewRequest(http.MethodPost, url1, nil)
	c.ApplyUpstreamHeaders(req2, http.Header{}, ir.UpstreamSpec{
		APIKey:       "sk-ant-bearer",
		ExtraHeaders: map[string]string{"X-Anthropic-Auth": "bearer"},
	}, false, false)
	if req2.Header.Get("Authorization") != "Bearer sk-ant-bearer" || req2.Header.Get("x-api-key") != "" || req2.Header.Get("X-Anthropic-Auth") != "" {
		t.Fatalf("unexpected bearer headers: %+v", req2.Header)
	}
}

func TestAnthropicRoundTripPreservesThinkingCacheControlAndRawExtras(t *testing.T) {
	c := anthropic.New()

	orig := `{
		"model": "claude-sonnet-4-6",
		"max_tokens": 2048,
		"metadata": {"user_id": "u_42"},
		"service_tier": "auto",
		"output_config": {"effort": "high", "format": {"type": "json_schema"}},
		"thinking": {"type": "enabled", "budget_tokens": 4096},
		"system": [
			{"type": "text", "text": "x-anthropic-billing-header: cc=2.1;\n\nBe concise.", "cache_control": {"type": "ephemeral"}}
		],
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "hi", "cache_control": {"type": "ephemeral"}},
					{"type": "server_tool_use", "id": "srv_1", "name": "web_search", "input": {"query": "go"}}
				]
			}
		],
		"tools": [
			{"name": "read_file", "description": "Read", "input_schema": {"type": "object"}, "cache_control": {"type": "ephemeral"}}
		]
	}`

	canon, err := c.DecodeRequest([]byte(orig), "", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	if canon.Model != "claude-sonnet-4-6" || canon.Reasoning == nil || canon.Reasoning.BudgetTokens != 4096 || canon.Reasoning.Effort != "high" {
		t.Fatalf("unexpected decoded canonical request: %+v", canon)
	}
	if len(canon.RawExtras) < 3 || len(canon.SystemBlocks) != 1 || len(canon.SystemBlocks[0].CacheControl) == 0 {
		t.Fatalf("expected RawExtras and cache_control preserved: extras=%v sys=%+v", canon.RawExtras, canon.SystemBlocks)
	}

	reEncoded, err := c.EncodeRequest(canon, "claude-opus-4-6")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(reEncoded, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["model"] != "claude-opus-4-6" {
		t.Fatalf("expected target model claude-opus-4-6, got %v", doc["model"])
	}
	if doc["service_tier"] != "auto" || doc["metadata"] == nil || doc["output_config"] == nil {
		t.Fatalf("RawExtras lost on round-trip: %s", reEncoded)
	}
	if !strings.Contains(string(reEncoded), `"cache_control":{"type":"ephemeral"}`) {
		t.Fatalf("cache_control lost on round-trip: %s", reEncoded)
	}
	if !strings.Contains(string(reEncoded), `"server_tool_use"`) {
		t.Fatalf("unknown vendor block lost on round-trip: %s", reEncoded)
	}
}

func TestAnthropicExtractAndMergeUsage(t *testing.T) {
	c := anthropic.New()
	u := c.ExtractUsage([]byte(`{"usage":{"input_tokens":100,"output_tokens":40,"cache_read_input_tokens":300,"cache_creation_input_tokens":50}}`))
	if u.InputTokens != 450 || u.OutputTokens != 40 || u.CacheReadTokens != 300 || u.CacheWriteTokens != 50 {
		t.Fatalf("unexpected usage: %+v", u)
	}

	var streamUsage ir.Usage
	c.MergeStreamUsage([]byte(`{"type":"message_start","message":{"usage":{"input_tokens":20,"cache_read_input_tokens":80,"output_tokens":0}}}`), &streamUsage)
	c.MergeStreamUsage([]byte(`{"type":"message_delta","usage":{"output_tokens":15}}`), &streamUsage)
	if streamUsage.InputTokens != 100 || streamUsage.CacheReadTokens != 80 || streamUsage.OutputTokens != 15 {
		t.Fatalf("unexpected stream usage: %+v", streamUsage)
	}

	// Escaped JSON key "us\u0061ge" must not be skipped by byte gating.
	escapedBody := []byte(`{"us\u0061ge":{"input_tokens":10,"output_tokens":4}}`)
	eu := c.ExtractUsage(escapedBody)
	if eu.InputTokens != 10 || eu.OutputTokens != 4 {
		t.Fatalf("escaped ExtractUsage = %+v, want input=10 output=4", eu)
	}
	var esu ir.Usage
	c.MergeStreamUsage([]byte(`{"type":"message_start","message":{"us\u0061ge":{"input_tokens":10,"output_tokens":0}}}`), &esu)
	c.MergeStreamUsage([]byte(`{"type":"message_delta","us\u0061ge":{"output_tokens":4}}`), &esu)
	if esu.InputTokens != 10 || esu.OutputTokens != 4 {
		t.Fatalf("escaped MergeStreamUsage = %+v, want input=10 output=4", esu)
	}
}
