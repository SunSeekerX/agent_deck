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
