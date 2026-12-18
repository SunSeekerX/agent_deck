package registry

import (
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

// AssistantModel reuses only an effective local API configuration. Credentials
// managed by a client or environment stay with that client. This function
// uses discovery's snapshot and never reads configuration from the UI thread.
func AssistantModel(ag DiscoveredAgent) (inference.Model, bool) {
	v, auth := ag.Visual, ag.AuthInfo
	if !ag.Installed || ag.Key == "" || ag.Env.Kind == envscan.KindSSH || ag.Env.Kind == envscan.KindWSL ||
		v.GatewayActive || auth.EnvironmentUnknown || auth.HasEnvOverride {
		return inference.Model{}, false
	}
	switch auth.Kind {
	case AuthKindOfficialAPIKey, AuthKindOfficialToken, AuthKindRelay, AuthKindLocalProvider:
	default:
		return inference.Model{}, false
	}
	base := strings.TrimSpace(auth.EffectiveEndpoint)
	key := strings.TrimSpace(v.APIKey)
	if base == "" || isGatewayEndpoint(base, key) {
		return inference.Model{}, false
	}
	configured := strings.TrimRight(strings.TrimSpace(v.BaseURL), "/")
	if configured != strings.TrimRight(base, "/") && (configured != "" || !auth.IsOfficial) {
		return inference.Model{}, false
	}
	switch auth.MethodCode {
	case "api_key", "auth_token":
		if key == "" || !auth.KeyPresent || auth.MaskedCredential != "" && maskKeyHint(key) != auth.MaskedCredential {
			return inference.Model{}, false
		}
		if (v.AuthMode == "api_key" || v.AuthMode == "auth_token") && v.AuthMode != auth.MethodCode {
			return inference.Model{}, false
		}
	case "local":
		// A no-auth provider can coexist with a saved key for a different provider.
		key = ""
	default:
		return inference.Model{}, false
	}
	profile, ok := contract.DefaultRegistry.LookupProtocolProfile(ag.Spec.ID)
	if !ok {
		return inference.Model{}, false
	}
	code, path := auth.ProtocolCode, auth.ProtocolWirePath
	if path == "" {
		code, _, path = ResolveEffectiveProtocolNoIO(ag, auth)
	}
	var proto ir.ProtocolID
	switch path {
	case "/v1/chat/completions":
		proto = ir.ProtocolOpenAIChat
	case "/v1/responses":
		proto = ir.ProtocolOpenAIResponses
		if code == "grok_responses" {
			proto = ir.ProtocolGrokResponses
		}
	case "/v1/messages":
		proto = ir.ProtocolAnthropicMessages
	case "/v1beta/models":
		proto = ir.ProtocolGemini
	case "AWS EventStream", "/generateAssistantResponse", "/kiro/generateAssistantResponse":
		proto = ir.ProtocolKiroEventStream
	default:
		if code == "kiro" || code == "kiro_eventstream" {
			proto = ir.ProtocolKiroEventStream
		} else {
			return inference.Model{}, false
		}
	}
	name := strings.TrimSpace(v.Model)
	if profile.WireProtocol().DetectFromConfig {
		if _, model, ok := strings.Cut(name, "/"); ok {
			name = model
		}
	}
	up := ir.UpstreamSpec{BaseURL: base, APIKey: key, Protocol: proto}
	if proto == ir.ProtocolAnthropicMessages && auth.MethodCode == "auth_token" {
		up.ExtraHeaders = map[string]string{"X-Anthropic-Auth": "bearer"}
	}
	m := inference.Model{ID: "config:" + ag.Key, Label: ag.Spec.Name, Name: name, Upstream: up}
	return m, m.Valid()
}
