package all_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"agent_deck/internal/drivers/protocols/all"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestAllSixOfficialCodecsRegisteredAndStarIRCrossTranslate(t *testing.T) {
	reg := ir.NewRegistry()
	all.RegisterInto(reg)

	registered := reg.Registered()
	if len(registered) != 6 {
		t.Fatalf("expected 6 official protocol codecs, got %d: %v", len(registered), registered)
	}

	// 验证同族判定：openai_responses 与 grok_responses 共享 responses 家族
	if !reg.SameFamily(ir.ProtocolOpenAIResponses, ir.ProtocolGrokResponses) {
		t.Fatal("expected openai_responses and grok_responses in same family")
	}
	if reg.SameFamily(ir.ProtocolAnthropicMessages, ir.ProtocolOpenAIChat) {
		t.Fatal("anthropic_messages and openai_chat must not share family")
	}

	// 验证全部入站端点匹配
	endpoints := []struct {
		path string
		want ir.ProtocolID
	}{
		{"/v1/messages", ir.ProtocolAnthropicMessages},
		{"/v1/messages/count_tokens", ir.ProtocolAnthropicMessages},
		{"/v1/responses", ir.ProtocolOpenAIResponses},
		{"/v1/chat/completions", ir.ProtocolOpenAIChat},
		{"/v1/grok/responses", ir.ProtocolGrokResponses},
		{"/v1beta/models/gemini-2.5-pro:generateContent", ir.ProtocolGemini},
		{"/generateAssistantResponse", ir.ProtocolKiroEventStream},
	}
	for _, ep := range endpoints {
		m, ok := reg.MatchInbound(http.MethodPost, ep.path, url.Values{})
		if !ok || m.Protocol != ep.want {
			t.Fatalf("MatchInbound(%q) = ok:%v proto:%q, want %q", ep.path, ok, m.Protocol, ep.want)
		}
	}

	// 星型 IR 跨协议验证：Anthropic -> Kiro EventStream -> OpenAI Chat
	anthCodec, _ := reg.Get(ir.ProtocolAnthropicMessages)
	kiroCodec, _ := reg.Get(ir.ProtocolKiroEventStream)
	chatCodec, _ := reg.Get(ir.ProtocolOpenAIChat)

	anthReq := []byte(`{
		"model": "claude-sonnet-4-6",
		"max_tokens": 256,
		"system": "x-anthropic-billing-header: cc=2.1;\n\nBe concise.",
		"messages": [{"role": "user", "content": "Explain CRC32"}],
		"tools": [{"name": "search", "description": "Search", "input_schema": {"type": "object"}}]
	}`)
	canon1, err := anthCodec.DecodeRequest(anthReq, "", false)
	if err != nil {
		t.Fatalf("anth DecodeRequest failed: %v", err)
	}
	kiroReq, err := kiroCodec.EncodeRequest(canon1, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("kiro EncodeRequest failed: %v", err)
	}
	if strings.Contains(string(kiroReq), "x-anthropic-billing-header") {
		t.Fatalf("billing header leaked into cross-protocol Kiro request: %s", kiroReq)
	}
	if !strings.Contains(string(kiroReq), `"conversationState"`) || !strings.Contains(string(kiroReq), `"toolSpecification"`) {
		t.Fatalf("invalid Kiro encoded request: %s", kiroReq)
	}

	canon2, err := kiroCodec.DecodeRequest(kiroReq, "", false)
	if err != nil {
		t.Fatalf("kiro DecodeRequest failed: %v", err)
	}
	chatReq, err := chatCodec.EncodeRequest(canon2, "gpt-5")
	if err != nil {
		t.Fatalf("chat EncodeRequest failed: %v", err)
	}
	if !strings.Contains(string(chatReq), `Explain CRC32`) || !strings.Contains(string(chatReq), `"search"`) || !strings.Contains(string(chatReq), `"gpt-5"`) {
		t.Fatalf("Kiro -> OpenAI Chat lost prompt, model, or tools: %s", chatReq)
	}
}
