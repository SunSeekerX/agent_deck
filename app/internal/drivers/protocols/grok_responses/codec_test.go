package grokresponses_test

import (
	"encoding/json"
	"strings"
	"testing"

	grokresponses "agent_deck/internal/drivers/protocols/grok_responses"
	"agent_deck/internal/drivers/protocols/ir"
	openairesponses "agent_deck/internal/drivers/protocols/openai_responses"
)

func TestGrokResponsesFamilyAndSanitization(t *testing.T) {
	gc := grokresponses.New()
	oc := openairesponses.New()

	if gc.Family() != ir.FamilyResponses || gc.Family() != oc.Family() {
		t.Fatalf("expected grok_responses and openai_responses to share responses family")
	}

	raw := `{
		"model": "gpt-5",
		"prompt_cache_retention": "24h",
		"safety_identifier": "user_1",
		"presence_penalty": 0.5,
		"frequency_penalty": 0.2,
		"stop": ["END"],
		"include": ["output.encrypted_content", "reasoning.encrypted_content"],
		"tools": [{"type": "web_search", "external_web_access": true}],
		"input": [
			{"type": "reasoning", "summary": [{"type": "summary_text", "text": "plan"}], "content": null},
			{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "hello"}]}
		]
	}`

	patched := gc.PatchSameProtocolBody([]byte(raw), "gpt-5", "grok-4.5-fast")
	var doc map[string]any
	if err := json.Unmarshal(patched, &doc); err != nil {
		t.Fatalf("unmarshal patched failed: %v", err)
	}
	if doc["model"] != "grok-4.5-fast" {
		t.Fatalf("expected target model grok-4.5-fast, got %v", doc["model"])
	}
	for _, forbidden := range []string{"prompt_cache_retention", "safety_identifier", "presence_penalty", "frequency_penalty", "stop"} {
		if _, exists := doc[forbidden]; exists {
			t.Fatalf("expected Grok forbidden field %q stripped: %s", forbidden, patched)
		}
	}
	if strings.Contains(string(patched), "output.encrypted_content") {
		t.Fatalf("expected output.encrypted_content filtered from include: %s", patched)
	}
	if strings.Contains(string(patched), "external_web_access") {
		t.Fatalf("expected nested external_web_access stripped: %s", patched)
	}
	if !strings.Contains(string(patched), "reasoning.encrypted_content") {
		t.Fatalf("expected valid include item preserved: %s", patched)
	}
	inputs := ir.AsSlice(doc["input"])
	if len(inputs) == 0 {
		t.Fatal("input items missing")
	}
	if _, hasNullContent := ir.AsMap(inputs[0])["content"]; hasNullContent {
		t.Fatalf("expected null reasoning.content stripped: %s", patched)
	}

	// 验证经 Canonical IR 编码也会执行 Grok 官方清理
	canon, err := oc.DecodeRequest([]byte(raw), "", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	encoded, err := gc.EncodeRequest(canon, "grok-4.5")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	if strings.Contains(string(encoded), "prompt_cache_retention") || strings.Contains(string(encoded), "external_web_access") {
		t.Fatalf("EncodeRequest leaked Grok-forbidden fields: %s", encoded)
	}
}

func TestGrokResponsesSameProtocolZeroCopyFastPath(t *testing.T) {
	gc := grokresponses.New()

	// Clean Grok body with same model must return byte-verbatim original slice without re-marshaling.
	clean := []byte(`{"z_order":1,"model":"grok-4.7","input":[{"type":"message","role":"user","content":"hi"}]}`)
	patched := gc.PatchSameProtocolBody(clean, "grok-4.7", "grok-4.7")
	if string(patched) != string(clean) {
		t.Fatalf("expected byte-verbatim zero-copy passthrough for clean Grok body, got %s", patched)
	}

	// Clean Grok body with model change must preserve unknown fields while updating model.
	retargeted := gc.PatchSameProtocolBody(clean, "grok-4.7", "grok-4.8")
	if !strings.Contains(string(retargeted), `"model":"grok-4.8"`) || !strings.Contains(string(retargeted), `"z_order":1`) {
		t.Fatalf("expected clean model patch to preserve fields, got %s", retargeted)
	}

	// grok-4.5 with stop field must still trigger sanitization even when model is unchanged.
	withStop := []byte(`{"model":"grok-4.5","stop":["END"],"input":"hi"}`)
	sanitized := gc.PatchSameProtocolBody(withStop, "grok-4.5", "grok-4.5")
	if strings.Contains(string(sanitized), `"stop"`) {
		t.Fatalf("expected stop stripped for grok-4.5, got %s", sanitized)
	}
}
