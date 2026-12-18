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

func TestOpenAIResponsesCustomToolAndSignatureOnlyReasoningCodec(t *testing.T) {
	t.Parallel()
	c := openairesponses.New()

	// 1. DecodeResponse preserves signature-only reasoning (with id) and custom_tool_call (with IsCustom: true).
	respBody := []byte(`{
		"id": "resp_sig_1",
		"status": "completed",
		"model": "gpt-5-codex",
		"output": [
			{"id": "rs_only_1", "type": "reasoning", "status": "completed", "encrypted_content": "gAAAA_enc_only", "summary": []},
			{"id": "ctc_1", "type": "custom_tool_call", "status": "completed", "call_id": "call_c1", "name": "apply_patch", "input": "*** Begin Patch\n*** End Patch"}
		],
		"usage": {"input_tokens": 10, "output_tokens": 5}
	}`)
	decoded, err := c.DecodeResponse(respBody, "gpt-5-codex")
	if err != nil {
		t.Fatalf("DecodeResponse failed: %v", err)
	}
	if decoded.StopReason != "tool_use" || decoded.Unfinished || len(decoded.Blocks) != 2 {
		t.Fatalf("unexpected decoded response: %+v", decoded)
	}
	if decoded.Blocks[0].Kind != ir.BlockThinking || decoded.Blocks[0].Thinking != "" || decoded.Blocks[0].ThoughtSignature != "gAAAA_enc_only" || ir.RawString(decoded.Blocks[0].RawExtras["id"]) != "rs_only_1" {
		t.Fatalf("signature-only reasoning not preserved: %+v", decoded.Blocks[0])
	}
	if decoded.Blocks[1].Kind != ir.BlockCustomTool || !decoded.Blocks[1].IsCustom || decoded.Blocks[1].RawInput != "*** Begin Patch\n*** End Patch" {
		t.Fatalf("custom_tool_call not preserved: %+v", decoded.Blocks[1])
	}

	// 2. EncodeRequest with store:false, signature-only BlockThinking, BlockToolUse{IsCustom: true}, and BlockToolResult.
	req := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolOpenAIResponses,
		Model:          "gpt-5-codex",
		RawExtras:      map[string]json.RawMessage{"store": json.RawMessage("false")},
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "apply"}}},
			{Role: "assistant", Blocks: []ir.ContentBlock{
				{
					Kind:             ir.BlockThinking,
					Thinking:         "",
					ThoughtSignature: "gAAAA_enc_only",
					RawExtras:        map[string]json.RawMessage{"id": json.RawMessage(`"rs_only_1"`)},
				},
				{
					Kind:       ir.BlockToolUse,
					ToolCallID: "call_c1",
					ToolName:   "apply_patch",
					ToolInput:  map[string]any{"input": "*** Begin Patch\n*** End Patch"},
					RawInput:   "*** Begin Patch\n*** End Patch",
					IsCustom:   true,
				},
				{
					Kind:       ir.BlockToolUse,
					ToolCallID: "call_c2",
					ToolName:   "apply_patch",
					ToolInput:  map[string]any{"input": "fallback raw"},
					IsCustom:   true,
				},
			}},
			{Role: "user", Blocks: []ir.ContentBlock{
				{Kind: ir.BlockToolResult, ToolCallID: "call_c1", ToolOutput: "ok1", IsCustom: true},
				// Even if IsCustom is omitted on result, matching prior custom ToolCallID still emits custom_tool_call_output.
				{Kind: ir.BlockToolResult, ToolCallID: "call_c2", ToolOutput: "ok2"},
			}},
		},
	}

	encoded, err := c.EncodeRequest(req, "gpt-5-codex")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["store"] != false {
		t.Fatalf("expected store=false: %s", encoded)
	}
	inputs, _ := doc["input"].([]any)
	if len(inputs) != 6 {
		t.Fatalf("expected 6 input items, got %d: %s", len(inputs), encoded)
	}
	rsItem, _ := inputs[1].(map[string]any)
	summaryArr, ok := rsItem["summary"].([]any)
	if rsItem["type"] != "reasoning" || rsItem["id"] != "rs_only_1" || rsItem["encrypted_content"] != "gAAAA_enc_only" || !ok || len(summaryArr) != 0 {
		t.Fatalf("unexpected reasoning input item: %#v", rsItem)
	}
	ctc1, _ := inputs[2].(map[string]any)
	if ctc1["type"] != "custom_tool_call" || ctc1["call_id"] != "call_c1" || ctc1["input"] != "*** Begin Patch\n*** End Patch" {
		t.Fatalf("unexpected custom_tool_call #1: %#v", ctc1)
	}
	ctc2, _ := inputs[3].(map[string]any)
	if ctc2["type"] != "custom_tool_call" || ctc2["call_id"] != "call_c2" || ctc2["input"] != "fallback raw" {
		t.Fatalf("unexpected custom_tool_call #2: %#v", ctc2)
	}
	out1, _ := inputs[4].(map[string]any)
	if out1["type"] != "custom_tool_call_output" || out1["call_id"] != "call_c1" || out1["output"] != "ok1" {
		t.Fatalf("unexpected custom_tool_call_output #1: %#v", out1)
	}
	out2, _ := inputs[5].(map[string]any)
	if out2["type"] != "custom_tool_call_output" || out2["call_id"] != "call_c2" || out2["output"] != "ok2" {
		t.Fatalf("unexpected custom_tool_call_output #2: %#v", out2)
	}

	// 3. EncodeResponse preserves signature-only reasoning and custom BlockToolUse.
	reRespBytes, err := c.EncodeResponse(&ir.CanonicalResponse{
		ID:         "resp_enc_1",
		Model:      "gpt-5-codex",
		StopReason: "tool_use",
		Blocks: []ir.ContentBlock{
			{Kind: ir.BlockThinking, ThoughtSignature: "gAAAA_enc_only", RawExtras: map[string]json.RawMessage{"id": json.RawMessage(`"rs_only_1"`)}},
			{Kind: ir.BlockToolUse, ToolCallID: "call_c1", ToolName: "apply_patch", RawInput: "raw", IsCustom: true},
		},
	}, "gpt-5-codex")
	if err != nil {
		t.Fatalf("EncodeResponse failed: %v", err)
	}
	reRespStr := string(reRespBytes)
	if !strings.Contains(reRespStr, `"encrypted_content":"gAAAA_enc_only"`) || !strings.Contains(reRespStr, `"summary":[]`) || !strings.Contains(reRespStr, `"type":"custom_tool_call"`) {
		t.Fatalf("EncodeResponse lost signature-only reasoning or custom_tool_call: %s", reRespStr)
	}

	// 4. DecodeResponse incomplete max_output_tokens takes precedence even when output contains tool calls.
	incBody := []byte(`{"id":"resp_inc","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"function_call","status":"incomplete","call_id":"call_1","name":"ls","arguments":"{"}]}`)
	incResp, err := c.DecodeResponse(incBody, "gpt-5-codex")
	if err != nil {
		t.Fatalf("DecodeResponse incomplete failed: %v", err)
	}
	if !incResp.Unfinished || incResp.StopReason != "max_tokens" {
		t.Fatalf("expected Unfinished=true StopReason=max_tokens, got %+v", incResp)
	}
}

func TestOpenAIResponsesCodexPathsHeadersCacheWriteAndNonFunctionTools(t *testing.T) {
	t.Parallel()
	c := openairesponses.New()

	// 1. /responses and /backend-api/codex/responses paths match inbound.
	for _, p := range []string{"/responses", "/v1/responses", "/backend-api/codex/responses"} {
		if m, ok := c.MatchInbound(http.MethodPost, p, nil); !ok || m.Protocol != ir.ProtocolOpenAIResponses {
			t.Fatalf("path %q failed MatchInbound: ok=%v m=%+v", p, ok, m)
		}
	}

	// 2. Codex headers forwarded + default originator injected for chatgpt.com/backend-api/codex.
	req, _ := http.NewRequest(http.MethodPost, "https://chatgpt.com/backend-api/codex/responses", nil)
	in := http.Header{}
	in.Set("chatgpt-account-id", "acct_123")
	in.Set("x-codex-turn-metadata", "turn_1")
	c.ApplyUpstreamHeaders(req, in, ir.UpstreamSpec{BaseURL: "https://chatgpt.com/backend-api/codex", APIKey: "tok"}, true, true)
	if req.Header.Get("chatgpt-account-id") != "acct_123" || req.Header.Get("x-codex-turn-metadata") != "turn_1" || req.Header.Get("originator") != "codex_cli_rs" {
		t.Fatalf("unexpected forwarded Codex headers: %+v", req.Header)
	}

	// 3. cache_write_tokens parsed and non-function tool parameters preserved on round-trip.
	u := c.ExtractUsage([]byte(`{"usage":{"input_tokens":80,"output_tokens":10,"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":15}}}`))
	if u.CacheWriteTokens != 15 || u.CacheReadTokens != 20 {
		t.Fatalf("unexpected cache usage: %+v", u)
	}
	canon, err := c.DecodeRequest([]byte(`{"model":"gpt-5","tools":[{"type":"tool_search","name":"search","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}],"input":"hi"}`), "", false)
	if err != nil {
		t.Fatal(err)
	}
	reEnc, err := c.EncodeRequest(canon, "gpt-5")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(reEnc), `"parameters":{"properties":{"q":{"type":"string"}},"type":"object"}`) {
		t.Fatalf("non-function tool parameters lost on roundtrip: %s", reEnc)
	}

	// 4. PatchSameProtocolBody strips gateway-tagged anth_sig: reasoning items while keeping native OpenAI encrypted_content.
	failoverResp := []byte(`{"model":"gpt-5","input":[{"type":"reasoning","summary":[{"type":"summary_text","text":"claude"}],"encrypted_content":"anth_sig:Eq0B_claude"},{"type":"reasoning","summary":[{"type":"summary_text","text":"openai"}],"encrypted_content":"gAAAA_native_openai"},{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	patchedResp := string(c.PatchSameProtocolBody(failoverResp, "gpt-5", "gpt-5"))
	if strings.Contains(patchedResp, "anth_sig:") || !strings.Contains(patchedResp, "gAAAA_native_openai") {
		t.Fatalf("PatchSameProtocolBody failed foreign anth_sig: cleanup: %s", patchedResp)
	}
}
