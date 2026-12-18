package registry

import (
	"testing"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestAssistantModelUsesDiscoveredWireAndAuth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent, wire, method, model, expected string
		proto                                ir.ProtocolID
	}{
		{"claude", "", "auth_token", "m", "m", ir.ProtocolAnthropicMessages},
		{"codex", "chat", "api_key", "m", "m", ir.ProtocolOpenAIResponses},
		{"codex", "responses", "api_key", "m", "m", ir.ProtocolOpenAIResponses},
		{"grokbuild", "", "api_key", "m", "m", ir.ProtocolGrokResponses},
		{"grokbuild", "chat_completions", "api_key", "m", "m", ir.ProtocolOpenAIChat},
		{"grokbuild", "messages", "api_key", "m", "m", ir.ProtocolAnthropicMessages},
		{"gemini", "", "api_key", "models/m", "models/m", ir.ProtocolGemini},
		{"kiro", "", "api_key", "claude-sonnet-4", "claude-sonnet-4", ir.ProtocolKiroEventStream},
		{"opencode", "messages", "api_key", "provider/nested/m", "nested/m", ir.ProtocolAnthropicMessages},
	} {
		t.Run(tc.agent+tc.wire, func(t *testing.T) {
			base := "https://api.example.com/v1"
			ag := DiscoveredAgent{Key: "windows:" + tc.agent, Spec: AgentSpec{ID: tc.agent, Name: tc.agent}, Installed: true,
				Visual:   VisualConfig{BaseURL: base, APIKey: "sample", Model: tc.model, WireAPI: tc.wire},
				AuthInfo: EndpointAuthInfo{Kind: AuthKindRelay, MethodCode: tc.method, EffectiveEndpoint: base, KeyPresent: true},
			}
			m, ok := AssistantModel(ag)
			if !ok || m.Upstream.Protocol != tc.proto || m.Name != tc.expected || m.Upstream.BaseURL != base {
				t.Fatalf("wrong config, found=%v protocol=%q model=%q", ok, m.Upstream.Protocol, m.Name)
			}
			if (tc.method == "auth_token") != (m.Upstream.ExtraHeaders["X-Anthropic-Auth"] == "bearer") {
				t.Fatal("incorrect header type")
			}
		})
	}
}

func TestAssistantModelRejectsIneligibleCredentials(t *testing.T) {
	t.Parallel()
	base := "https://api.example.com/v1"
	ag := DiscoveredAgent{Key: "windows:codex", Spec: AgentSpec{ID: "codex", Name: "Codex"}, Installed: true,
		Visual:   VisualConfig{BaseURL: base, APIKey: "test-only", Model: "sample"},
		AuthInfo: EndpointAuthInfo{Kind: AuthKindRelay, MethodCode: "api_key", EffectiveEndpoint: base, KeyPresent: true},
	}
	for _, change := range []func(*DiscoveredAgent){
		func(a *DiscoveredAgent) { a.Installed = false },
		func(a *DiscoveredAgent) { a.AuthInfo.EffectiveEndpoint = "https://other.example.com/v1" },
		func(a *DiscoveredAgent) { a.AuthInfo.EnvironmentUnknown = true },
		func(a *DiscoveredAgent) { a.AuthInfo.HasEnvOverride = true },
		func(a *DiscoveredAgent) { a.AuthInfo.Kind = AuthKindOfficialOAuth },
		func(a *DiscoveredAgent) { a.AuthInfo.Kind = AuthKindCloudVertex },
		func(a *DiscoveredAgent) { a.AuthInfo.Kind = AuthKindGateway },
		func(a *DiscoveredAgent) { a.AuthInfo.MethodCode = "api_key_helper" },
		func(a *DiscoveredAgent) { a.AuthInfo.MaskedCredential = "different" },
		func(a *DiscoveredAgent) { a.Visual.AuthMode = "auth_token" },
		func(a *DiscoveredAgent) { a.AuthInfo.ProtocolWirePath = "/v1beta/interactions" },
		func(a *DiscoveredAgent) { a.Visual.APIKey = "PROXY_MANAGED" },
		func(a *DiscoveredAgent) { a.Visual.GatewayActive = true },
		func(a *DiscoveredAgent) { a.Env.Kind = envscan.KindSSH },
	} {
		copy := ag
		change(&copy)
		if _, ok := AssistantModel(copy); ok {
			t.Error("an ineligible config was offered")
		}
	}
	ag.Visual.BaseURL = "http://localhost:1234/v1"
	ag.AuthInfo = EndpointAuthInfo{Kind: AuthKindLocalProvider, MethodCode: "local", EffectiveEndpoint: ag.Visual.BaseURL}
	if m, ok := AssistantModel(ag); !ok || m.Upstream.APIKey != "" {
		t.Fatal("no-auth local profile must never inherit a saved key")
	}
}
