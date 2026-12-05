package main

import (
	"agent_deck/internal/core/config"
	"agent_deck/internal/modules/quickstart/relay_dir"
	"strings"
	"testing"
)

func TestQuickstartFixCollectorAppendsVersionToOperationPath(t *testing.T) {
	es := extractCandidatesFromMarkdown("[Chat API](https://relay.example/v1/chat/completions)", "test")
	if len(es) != 1 {
		t.Fatal(es)
	}
	u := es[0].Endpoints[appcfg.ProtocolOpenAIChat]
	if !strings.HasSuffix(u, "/v1") || strings.Contains(u, "/chat/completions") {
		t.Fatal(u)
	}
}

func TestQuickstartFixCollectorMultipleProtocols(t *testing.T) {
	items := extractCandidatesFromMarkdown("[Chat](https://api.example.com/v1/chat/completions)\n[Responses](https://api.example.com/v1/responses)\n[Messages](https://api.example.com/anthropic/v1/messages)", "fixture")
	merged := relaydir.MergeAndDedupe(items)
	if len(merged) != 1 {
		t.Fatal(merged)
	}
	for proto, want := range map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "https://api.example.com/v1", appcfg.ProtocolOpenAIResponses: "https://api.example.com/v1", appcfg.ProtocolAnthropicMessages: "https://api.example.com/anthropic"} {
		if merged[0].Endpoints[proto] != want {
			t.Fatal(proto, merged[0])
		}
	}
}
