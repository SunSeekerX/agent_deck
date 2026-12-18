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

func TestAnthropicOfficialComplianceFixes(t *testing.T) {
	t.Parallel()
	c := anthropic.New()

	// 1. OAuth Bearer URL injects ?beta=true and preserves incoming query; headers join multiple anthropic-beta values + oauth & token-counting betas.
	oauthSpec := ir.UpstreamSpec{
		BaseURL:      "https://api.anthropic.com",
		ExtraHeaders: map[string]string{"Authorization": "Bearer sk-ant-oat-123"},
	}
	gotURL := c.BuildUpstreamURL(oauthSpec, "", false, true, "foo=bar")
	if gotURL != "https://api.anthropic.com/v1/messages/count_tokens?beta=true&foo=bar" {
		t.Fatalf("unexpected OAuth count_tokens URL: %q", gotURL)
	}
	req, _ := http.NewRequest(http.MethodPost, gotURL, nil)
	incoming := http.Header{}
	incoming.Add("anthropic-beta", "prompt-caching-2024-07-31")
	incoming.Add("anthropic-beta", "interleaved-thinking-2025-05-14")
	c.ApplyUpstreamHeaders(req, incoming, oauthSpec, true, false)
	beta := req.Header.Get("anthropic-beta")
	for _, want := range []string{"prompt-caching-2024-07-31", "interleaved-thinking-2025-05-14", "oauth-2025-04-20", "token-counting-2024-11-01"} {
		if !strings.Contains(beta, want) {
			t.Fatalf("anthropic-beta %q missing %q", beta, want)
		}
	}

	// 2. Zero-input 100% cache hit in MergeStreamUsage + non-double-counting cache write in EncodeResponse.
	var su ir.Usage
	c.MergeStreamUsage([]byte(`{"type":"message_delta","usage":{"input_tokens":0,"cache_read_input_tokens":400,"cache_creation_input_tokens":50,"output_tokens":20}}`), &su)
	if su.InputTokens != 450 || su.CacheReadTokens != 400 || su.CacheWriteTokens != 50 || su.OutputTokens != 20 {
		t.Fatalf("zero-input cache-hit MergeStreamUsage mismatch: %+v", su)
	}
	encodedResp, err := c.EncodeResponse(&ir.CanonicalResponse{
		ID:     "msg_1",
		Model:  "claude-sonnet-4-6",
		Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ok"}},
		Usage:  ir.Usage{InputTokens: 500, OutputTokens: 30, CacheReadTokens: 300, CacheWriteTokens: 120},
	}, "claude-sonnet-4-6")
	if err != nil {
		t.Fatal(err)
	}
	var respDoc map[string]any
	if err := json.Unmarshal(encodedResp, &respDoc); err != nil {
		t.Fatal(err)
	}
	uMap := ir.AsMap(respDoc["usage"])
	if in, _ := ir.AsInt64(uMap["input_tokens"]); in != 80 {
		t.Fatalf("expected uncached input_tokens=80 (500-300-120), got %v", uMap["input_tokens"])
	}

	// 3. Thinking strips top_p/top_k, omits unsigned thinking blocks on request, and disables thinking on forced tool_choice.
	topP := 0.9
	topK := int64(40)
	enabled := true
	reqWithThinking := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolOpenAIChat,
		Model:          "claude-sonnet-4-6",
		TopP:           &topP,
		TopK:           &topK,
		Reasoning:      &ir.ReasoningConfig{Enabled: &enabled, BudgetTokens: 4096},
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}},
			{Role: "assistant", Blocks: []ir.ContentBlock{
				{Kind: ir.BlockThinking, Thinking: "unsigned"},
				{Kind: ir.BlockText, Text: "hello"},
			}},
		},
	}
	enc1, err := c.EncodeRequest(reqWithThinking, "claude-sonnet-4-6")
	if err != nil {
		t.Fatal(err)
	}
	s1 := string(enc1)
	if strings.Contains(s1, `"top_p"`) || strings.Contains(s1, `"top_k"`) || strings.Contains(s1, `"unsigned"`) {
		t.Fatalf("expected top_p/top_k/unsigned thinking stripped: %s", s1)
	}

	reqWithThinking.ToolChoice = &ir.ToolChoice{Mode: "any"}
	enc2, err := c.EncodeRequest(reqWithThinking, "claude-sonnet-4-6")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(enc2), `"thinking"`) {
		t.Fatalf("expected thinking disabled when tool_choice is forced: %s", enc2)
	}

	// 4. BuildUpstreamURL strips sensitive auth query params while preserving non-auth params like beta=true.
	sanitizedURL := c.BuildUpstreamURL(
		ir.UpstreamSpec{BaseURL: "https://api.anthropic.com"},
		"claude-sonnet-4-6", false, false, "key=gw-secret&api_key=leak&token=t1&beta=true&foo=bar",
	)
	if strings.Contains(sanitizedURL, "gw-secret") || strings.Contains(sanitizedURL, "leak") || strings.Contains(sanitizedURL, "token=") {
		t.Fatalf("BuildUpstreamURL leaked auth query params: %s", sanitizedURL)
	}
	if !strings.Contains(sanitizedURL, "beta=true") || !strings.Contains(sanitizedURL, "foo=bar") {
		t.Fatalf("BuildUpstreamURL dropped legitimate query params: %s", sanitizedURL)
	}

	// 5. Staged MergeStreamUsage: input_tokens=100 then cache_read_input_tokens=50 must total 150 (not 100).
	var staged ir.Usage
	c.MergeStreamUsage([]byte(`{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`), &staged)
	c.MergeStreamUsage([]byte(`{"type":"message_delta","usage":{"cache_read_input_tokens":50,"output_tokens":12}}`), &staged)
	if staged.InputTokens != 150 || staged.CacheReadTokens != 50 || staged.OutputTokens != 12 {
		t.Fatalf("staged Anthropic usage merge mismatch: got %+v, want InputTokens=150 CacheReadTokens=50 OutputTokens=12", staged)
	}

	// 6. PatchSameProtocolBody strips gateway-tagged rs_enc: thinking blocks while keeping native Claude signatures intact.
	failoverBody := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"thinking","thinking":"from-openai","signature":"rs_enc:gAAAA_openai"},{"type":"thinking","thinking":"from-claude","signature":"Eq0B_native_claude"},{"type":"text","text":"ans"}]}]}`)
	patchedAnth := string(c.PatchSameProtocolBody(failoverBody, "claude-sonnet-4-6", "claude-sonnet-4-6"))
	if strings.Contains(patchedAnth, "rs_enc:") || strings.Contains(patchedAnth, "from-openai") || !strings.Contains(patchedAnth, "Eq0B_native_claude") {
		t.Fatalf("PatchSameProtocolBody failed foreign rs_enc: cleanup: %s", patchedAnth)
	}
}
