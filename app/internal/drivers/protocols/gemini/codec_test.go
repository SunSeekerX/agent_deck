package gemini_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"agent_deck/internal/drivers/protocols/gemini"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestGeminiMatchURLHeadersAndFastPath(t *testing.T) {
	c := gemini.New()

	m1, ok := c.MatchInbound(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", url.Values{})
	if !ok || m1.Protocol != ir.ProtocolGemini || m1.PathModel != "gemini-2.5-pro" || m1.IsStream {
		t.Fatalf("unexpected non-stream match: ok=%v m=%+v", ok, m1)
	}
	m2, ok := c.MatchInbound(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", url.Values{"alt": []string{"sse"}})
	if !ok || !m2.IsStream {
		t.Fatalf("unexpected stream match: ok=%v m=%+v", ok, m2)
	}
	if _, ok := c.MatchInbound(http.MethodPost, "/v1beta/models/no-action", nil); ok {
		t.Fatal("invalid Gemini path without :action should not match")
	}

	gotURL := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://generativelanguage.googleapis.com/v1beta"}, "gemini-2.5-flash", true, false, "key=secret&foo=bar")
	if gotURL != "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse&foo=bar" {
		t.Fatalf("unexpected Gemini stream URL: %q", gotURL)
	}

	req, _ := http.NewRequest(http.MethodPost, gotURL, nil)
	c.ApplyUpstreamHeaders(req, http.Header{}, ir.UpstreamSpec{APIKey: "AIza-123"}, true, true)
	if req.Header.Get("x-goog-api-key") != "AIza-123" || req.Header.Get("Accept") != "text/event-stream" {
		t.Fatalf("unexpected headers: %+v", req.Header)
	}

	raw := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	if patched := c.PatchSameProtocolBody(raw, "a", "b"); string(patched) != string(raw) {
		t.Fatalf("expected zero-copy passthrough for Gemini body, got %s", patched)
	}
}

func TestGeminiUsageDelayedInputBreakdown(t *testing.T) {
	var u ir.Usage
	gemini.MergeUsageMetadata(&u, 0, 0, 0, 0, 0, 140)
	gemini.MergeUsageMetadata(&u, 100, 0, 0, 0, 0, 0)
	gemini.MergeUsageMetadata(&u, 0, 25, 0, 0, 0, 0)
	if u.InputTokens != 125 || u.OutputTokens != 15 {
		t.Fatalf("incorrect estimated usage: %+v", u)
	}
	gemini.MergeUsageMetadata(&u, 0, 0, 10, 5, 0, 140)
	if u.OutputTokens != 15 || u.ReasoningTokens != 5 || u.EstimatedOutput {
		t.Fatalf("incorrect final usage: %+v", u)
	}
}

func TestGeminiRoundTripPreservesThoughtSignatureAndRawExtras(t *testing.T) {
	c := gemini.New()
	const sig = "Cg10aG91Z2h0X3NpZ18xMjM0NTY="
	orig := `{
		"systemInstruction": {"role": "user", "parts": [{"text": "Be precise."}]},
		"safetySettings": [{"category": "HARM_CATEGORY_HARASSMENT", "threshold": "BLOCK_NONE"}],
		"cachedContent": "cachedContents/abc123",
		"generationConfig": {
			"maxOutputTokens": 1024,
			"thinkingConfig": {"thinkingLevel": "high", "includeThoughts": true}
		},
		"contents": [
			{"role": "user", "parts": [{"text": "weather?"}]},
			{
				"role": "model",
				"parts": [
					{"thought": true, "text": "calling weather tool", "thoughtSignature": "` + sig + `"},
					{"functionCall": {"id": "fc_1", "name": "get_weather", "args": {"city": "Shanghai"}}, "thoughtSignature": "` + sig + `"}
				]
			},
			{"role": "user", "parts": [{"functionResponse": {"id": "fc_1", "name": "get_weather", "response": {"result": "22C"}}}]}
		],
		"tools": [
			{"functionDeclarations": [{"name": "get_weather", "parametersJsonSchema": {"type": "object", "properties": {"city": {"type": "string"}}, "required": ["city"]}}]}
		]
	}`

	canon, err := c.DecodeRequest([]byte(orig), "gemini-3-pro", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	if len(canon.Messages) != 3 || canon.Messages[1].Blocks[1].ThoughtSignature != sig {
		t.Fatalf("thoughtSignature lost during decode: %+v", canon.Messages)
	}
	if canon.RawExtras["safetySettings"] == nil || canon.RawExtras["cachedContent"] == nil {
		t.Fatalf("RawExtras lost during decode: %+v", canon.RawExtras)
	}

	encoded, err := c.EncodeRequest(canon, "gemini-3-pro")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["safetySettings"] == nil || doc["cachedContent"] == nil {
		t.Fatalf("RawExtras lost during encode: %s", encoded)
	}
	if !strings.Contains(string(encoded), sig) {
		t.Fatalf("thoughtSignature lost during encode: %s", encoded)
	}
	if !strings.Contains(string(encoded), `"thinkingLevel":"high"`) {
		t.Fatalf("expected gemini-3 thinkingLevel preserved: %s", encoded)
	}
}

func TestGeminiOfficialComplianceFixes(t *testing.T) {
	t.Parallel()
	c := gemini.New()

	// 1. :countTokens match & URL
	mCT, ok := c.MatchInbound(http.MethodPost, "/v1beta/models/gemini-2.5-pro:countTokens", url.Values{})
	if !ok || !mCT.IsCountTokens || mCT.IsStream || mCT.PathModel != "gemini-2.5-pro" {
		t.Fatalf("unexpected countTokens match: ok=%v m=%+v", ok, mCT)
	}
	ctURL := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://generativelanguage.googleapis.com"}, "gemini-2.5-pro", false, true, "")
	if ctURL != "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:countTokens" {
		t.Fatalf("unexpected countTokens URL: %q", ctURL)
	}

	// 2. SanitizeSchema: $ref resolution, enum stringification, format filtering, required pruning, array items.
	sanitized, err := gemini.SanitizeSchema(map[string]any{
		"$defs": map[string]any{
			"Item": map[string]any{"type": "string", "format": "uri"},
		},
		"type": "object",
		"properties": map[string]any{
			"item":   map[string]any{"$ref": "#/$defs/Item"},
			"status": map[string]any{"enum": []any{1, 2}},
			"tags":   map[string]any{"type": "array"},
		},
		"required": []any{"item", "missing_field"},
	})
	if err != nil {
		t.Fatal(err)
	}
	props := ir.AsMap(sanitized["properties"])
	if ir.AsString(ir.AsMap(props["item"])["type"]) != "string" || ir.AsMap(props["item"])["format"] != nil {
		t.Fatalf("$ref resolution or format filtering failed: %#v", props["item"])
	}
	if enumVals := ir.AsSlice(ir.AsMap(props["status"])["enum"]); len(enumVals) != 2 || enumVals[0] != "1" {
		t.Fatalf("enum stringification failed: %#v", props["status"])
	}
	if ir.AsMap(ir.AsMap(props["tags"])["items"]) == nil {
		t.Fatalf("array default items missing: %#v", props["tags"])
	}
	if reqs := ir.AsSlice(sanitized["required"]); len(reqs) != 1 || reqs[0] != "item" {
		t.Fatalf("required pruning failed: %#v", sanitized["required"])
	}

	// 3. Thinking guards & Gemini 3 sentinel signature for unsigned cross-protocol functionCall.
	enabled := true
	canon := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolAnthropicMessages,
		Reasoning:      &ir.ReasoningConfig{Enabled: &enabled, Effort: "medium", BudgetTokens: 50000},
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}},
			{Role: "assistant", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "tu_1", ToolName: "ls", ToolInput: map[string]any{}}}},
		},
	}
	// Non-thinking model must not get thinkingConfig.
	enc20, err := c.EncodeRequest(canon, "gemini-2.0-flash")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(enc20), "thinkingConfig") {
		t.Fatalf("gemini-2.0-flash must not receive thinkingConfig: %s", enc20)
	}
	// gemini-2.5-flash budget clamped to 24576.
	enc25, err := c.EncodeRequest(canon, "gemini-2.5-flash")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(enc25), `"thinkingBudget":24576`) {
		t.Fatalf("expected gemini-2.5-flash budget clamped to 24576: %s", enc25)
	}
	// gemini-3.1-pro keeps medium + adds skip_thought_signature_validator sentinel.
	enc31, err := c.EncodeRequest(canon, "gemini-3.1-pro")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(enc31), `"thinkingLevel":"medium"`) || !strings.Contains(string(enc31), gemini.SkipThoughtSignatureValidator) {
		t.Fatalf("expected gemini-3.1-pro medium + sentinel: %s", enc31)
	}

	// 4. EncodeResponse does not double-count thoughtsTokenCount in candidatesTokenCount; MergeStreamUsage merges fields & parses toolUsePromptTokenCount.
	encResp, err := c.EncodeResponse(&ir.CanonicalResponse{
		ID:     "gem_1",
		Model:  "gemini-2.5-pro",
		Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ok"}},
		Usage:  ir.Usage{InputTokens: 100, OutputTokens: 50, ReasoningTokens: 20},
	}, "gemini-2.5-pro")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encResp), `"candidatesTokenCount":30`) || !strings.Contains(string(encResp), `"thoughtsTokenCount":20`) {
		t.Fatalf("unexpected encoded Gemini usageMetadata: %s", encResp)
	}
	var su ir.Usage
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"promptTokenCount":100,"toolUsePromptTokenCount":25}}`), &su)
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"candidatesTokenCount":15,"thoughtsTokenCount":5}}`), &su)
	if su.InputTokens != 125 || su.OutputTokens != 20 || su.ReasoningTokens != 5 {
		t.Fatalf("field-level MergeStreamUsage mismatch: %+v", su)
	}

	// 5. Staged Gemini usage: independent buckets for prompt & toolUsePrompt (in-order, reversed, and duplicate snapshots).
	var staged ir.Usage
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"promptTokenCount":100}}`), &staged)
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"toolUsePromptTokenCount":25,"candidatesTokenCount":10}}`), &staged)
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"thoughtsTokenCount":7}}`), &staged)
	if staged.InputTokens != 125 || staged.OutputTokens != 17 || staged.ReasoningTokens != 7 {
		t.Fatalf("staged Gemini MergeStreamUsage mismatch: got %+v, want InputTokens=125 OutputTokens=17 ReasoningTokens=7", staged)
	}
	// Reversed order: toolUsePrompt=25 first, then prompt=100 -> must yield 125 (not 100).
	var rev ir.Usage
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"toolUsePromptTokenCount":25}}`), &rev)
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"promptTokenCount":100}}`), &rev)
	if rev.InputTokens != 125 {
		t.Fatalf("reversed Gemini MergeStreamUsage mismatch: got %+v, want InputTokens=125", rev)
	}
	// Repeated cumulative snapshot: prompt=100, toolUsePrompt=25, toolUsePrompt=25 again -> must stay 125 (not 150).
	var dup ir.Usage
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"promptTokenCount":100}}`), &dup)
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"toolUsePromptTokenCount":25}}`), &dup)
	c.MergeStreamUsage([]byte(`{"usageMetadata":{"toolUsePromptTokenCount":25}}`), &dup)
	if dup.InputTokens != 125 {
		t.Fatalf("duplicate snapshot Gemini MergeStreamUsage double-counted: got %+v, want InputTokens=125", dup)
	}
}

func TestGeminiRefBudgetWhitelistInboundAndSignatures(t *testing.T) {
	t.Parallel()
	c := gemini.New()

	// 1. Exponential DAG $ref schema expansion must be bounded (no OOM).
	defs := map[string]any{
		"leaf": map[string]any{"type": "string"},
	}
	prev := "leaf"
	for i := 0; i < 16; i++ {
		name := "node_" + string(rune('a'+i))
		defs[name] = map[string]any{
			"type": "object",
			"properties": map[string]any{
				"left":  map[string]any{"$ref": "#/$defs/" + prev},
				"right": map[string]any{"$ref": "#/$defs/" + prev},
			},
		}
		prev = name
	}
	dagSchema := map[string]any{
		"$defs": defs,
		"$ref":  "#/$defs/" + prev,
	}
	if _, err := gemini.SanitizeSchema(dagSchema); err == nil {
		t.Fatal("expanded DAG must be rejected")
	}
	// 2. MatchInbound must NOT hijack non-generation endpoints such as :embedContent.
	if _, ok := c.MatchInbound(http.MethodPost, "/v1/models/gemini-2.5-pro:embedContent", nil); ok {
		t.Fatal("MatchInbound must reject /v1/models/...:embedContent")
	}
	if _, ok := c.MatchInbound(http.MethodPost, "/v1beta/models/gemini-2.5-pro:batchEmbedContents", nil); ok {
		t.Fatal("MatchInbound must reject :batchEmbedContents")
	}
	if m, ok := c.MatchInbound(http.MethodPost, "/v1/models/gemini-2.5-pro:generateContent", nil); !ok || m.PathModel != "gemini-2.5-pro" {
		t.Fatalf("MatchInbound failed valid /v1/models/...:generateContent: ok=%v m=%+v", ok, m)
	}

	// 3. DecodeRequest enforces allowedFunctionNames multi-tool whitelist on ANY mode.
	reqBody := []byte(`{
		"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"tools":[{"functionDeclarations":[
			{"name":"read_file","parameters":{"type":"OBJECT"}},
			{"name":"search_code","parameters":{"type":"OBJECT"}},
			{"name":"delete_all","parameters":{"type":"OBJECT"}}
		]}],
		"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["read_file","search_code"]}}
	}`)
	canonReq, err := c.DecodeRequest(reqBody, "gemini-2.5-pro", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	if len(canonReq.Tools) != 2 {
		t.Fatalf("expected 2 whitelisted tools, got %+v", canonReq.Tools)
	}
	for _, tool := range canonReq.Tools {
		if tool.Name == "delete_all" {
			t.Fatalf("disallowed tool delete_all leaked through whitelist: %+v", canonReq.Tools)
		}
	}

	// 4. DecodeResponse & EncodeRequest preserve thoughtSignature on text parts and standalone empty-text parts.
	respBody := []byte(`{
		"candidates":[{
			"finishReason":"STOP",
			"content":{"role":"model","parts":[
				{"text":"answer text","thoughtSignature":"sig_on_text"},
				{"text":"","thoughtSignature":"sig_standalone"}
			]}
		}]
	}`)
	canonResp, err := c.DecodeResponse(respBody, "gemini-2.5-pro")
	if err != nil {
		t.Fatalf("DecodeResponse failed: %v", err)
	}
	var gotTextSig, gotStandaloneSig string
	for _, b := range canonResp.Blocks {
		if b.Kind == ir.BlockText && b.Text == "answer text" {
			gotTextSig = b.ThoughtSignature
		}
		if b.Kind == ir.BlockThinking && b.Thinking == "" {
			gotStandaloneSig = b.ThoughtSignature
		}
	}
	if gotTextSig != "sig_on_text" || gotStandaloneSig != "sig_standalone" {
		t.Fatalf("thoughtSignature lost in DecodeResponse: textSig=%q standaloneSig=%q blocks=%+v", gotTextSig, gotStandaloneSig, canonResp.Blocks)
	}
	reEncoded, err := c.EncodeRequest(&ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolAnthropicMessages,
		Messages: []ir.CanonicalMessage{
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "q"}}},
			{Role: "assistant", Blocks: canonResp.Blocks},
			{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "next"}}},
		},
	}, "gemini-2.5-pro")
	if err != nil {
		t.Fatalf("EncodeRequest round-trip failed: %v", err)
	}
	if !strings.Contains(string(reEncoded), `"thoughtSignature":"sig_on_text"`) || !strings.Contains(string(reEncoded), `"thoughtSignature":"sig_standalone"`) {
		t.Fatalf("EncodeRequest dropped text/standalone thoughtSignature: %s", reEncoded)
	}

	// 5. Large-description/enum $ref byte amplification is strictly bounded per-tool AND across many tools in one request.
	bigDesc := strings.Repeat("X", 32*1024)
	bigEnum := make([]any, 0, 200)
	for i := 0; i < 200; i++ {
		bigEnum = append(bigEnum, strings.Repeat("E", 256))
	}
	heavyProps := map[string]any{}
	for i := 0; i < 32; i++ {
		heavyProps["p_"+string(rune('a'+i%26))+string(rune('0'+i/26))] = map[string]any{"$ref": "#/$defs/heavy"}
	}
	heavySchema := map[string]any{
		"$defs": map[string]any{
			"heavy": map[string]any{
				"type":        "string",
				"description": bigDesc,
				"enum":        bigEnum,
			},
		},
		"type":       "object",
		"properties": heavyProps,
	}
	if _, err := gemini.SanitizeSchema(heavySchema); err == nil {
		t.Fatal("oversized schema must fail")
	}
	encode := func(schema map[string]any, count int) error {
		tools := make([]ir.ToolDef, count)
		for i := range tools {
			tools[i] = ir.ToolDef{Kind: "function", Name: "tool_" + string(rune('A'+i)), InputSchema: schema}
		}
		_, err := c.EncodeRequest(&ir.CanonicalRequest{SourceProtocol: ir.ProtocolAnthropicMessages, Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}}, Tools: tools}, "gemini-2.5-pro")
		return err
	}
	if err := encode(heavySchema, 1); err == nil {
		t.Fatal("request did not enforce individual limit")
	}
	if err := encode(map[string]any{"description": strings.Repeat("<", 50000)}, 1); err == nil {
		t.Fatal("escaped bytes must count")
	}
	medium := map[string]any{"type": "object", "description": strings.Repeat("a", 220*1024)}
	if err := encode(medium, 16); err != nil {
		t.Fatal(err)
	}
	if err := encode(medium, 20); err == nil {
		t.Fatal("request limit not applied")
	}
	// 6. VALIDATED mode maps to auto (NOT forced tool/any) while still filtering allowedFunctionNames.
	validatedReq := []byte(`{
		"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"tools":[{"functionDeclarations":[
			{"name":"read_file","parameters":{"type":"OBJECT"}},
			{"name":"delete_all","parameters":{"type":"OBJECT"}}
		]}],
		"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED","allowedFunctionNames":["read_file"]}}
	}`)
	canonVal, err := c.DecodeRequest(validatedReq, "gemini-2.5-pro", false)
	if err != nil {
		t.Fatalf("DecodeRequest VALIDATED failed: %v", err)
	}
	if canonVal.ToolChoice == nil || canonVal.ToolChoice.Mode != "auto" || len(canonVal.Tools) != 1 || canonVal.Tools[0].Name != "read_file" {
		t.Fatalf("VALIDATED mode must map to auto + whitelist filter, got choice=%+v tools=%+v", canonVal.ToolChoice, canonVal.Tools)
	}
}
