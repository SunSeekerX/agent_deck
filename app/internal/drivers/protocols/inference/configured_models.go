package inference

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/routing"
)

// ConfiguredModels reads a single UI configuration snapshot. It never opens
// a connection, resolves an environment reference or retrieves an OAuth token.
func ConfiguredModels(cfg appcfg.Config, runningAddr string) []Model {
	var out []Model
	routes := make([]appcfg.GatewayUpstream, 0, len(cfg.Gateway.Upstreams))
	owners := make(map[string]bool)
	for _, u := range cfg.Gateway.Upstreams {
		if !u.Enabled || strings.TrimSpace(u.BaseURL) == "" {
			continue
		}
		if !routing.MatchesAgentScope(u.AgentScope, "assistant", appcfg.RouteRouting) {
			continue
		}
		routes = append(routes, u)
		for _, owner := range []string{u.ID, u.Name} {
			if name := strings.ToLower(strings.TrimSpace(owner)); name != "" {
				owners[name] = true
			}
		}
	}

	// The local proxy can route and fail over across several providers. Bind
	// background approvals to that routing snapshot, including aliases.
	if base := localGateway(cfg, runningAddr); base != "" && len(routes) > 0 {
		id := gatewayRouteID(cfg.Gateway, routes)
		destinations := gatewayDestinations(routes)
		up := ir.UpstreamSpec{Protocol: ir.ProtocolOpenAIChat, BaseURL: base, APIKey: cfg.Gateway.AuthToken}
		seen := make(map[string]bool)
		add := func(raw string) {
			name := strings.TrimSpace(raw)
			if name == "" || name == "*" || seen[name] {
				return
			}
			seen[name] = true
			_, matchedRoutes, _ := routing.Candidates(&cfg.Gateway, "assistant", appcfg.ProtocolOpenAIChat, name)
			out = append(out, Model{
				ID:                   id,
				Label:                "AgentDeck",
				Name:                 name,
				Upstream:             up,
				destinations:         destinations,
				endpointDestinations: gatewayEndpointDestinations(matchedRoutes),
			})
		}
		for _, alias := range slices.Sorted(maps.Keys(cfg.Gateway.ModelRoutes)) {
			if owners[strings.ToLower(strings.TrimSpace(cfg.Gateway.ModelRoutes[alias]))] {
				add(alias)
			}
		}
		for _, u := range routes {
			add(u.DefaultModel)
			for _, name := range u.Models {
				add(name)
			}
			for _, alias := range slices.Sorted(maps.Keys(u.ModelMap)) {
				if strings.TrimSpace(u.ModelMap[alias]) != "" {
					add(alias)
				}
			}
		}
	}
	for _, u := range routes {
		label := strings.TrimSpace(u.Name)
		if label == "" {
			label = u.ID
		}
		up := ir.UpstreamSpec{Protocol: ir.ProtocolID(u.Protocol), BaseURL: strings.TrimSpace(u.BaseURL), APIKey: u.APIKey, ExtraHeaders: maps.Clone(u.ExtraHeaders)}
		add := func(raw string) {
			if name := strings.TrimSpace(raw); name != "" && name != "*" {
				out = append(out, Model{ID: "direct:" + u.ID, Label: label, Name: name, Upstream: up})
			}
		}
		add(u.DefaultModel)
		for _, name := range u.Models {
			add(name)
		}
	}
	for _, p := range cfg.Profiles {
		// Reuse only complete, explicit provider profiles. Env overrides need
		// the corresponding client's own resolution and credential handling.
		if p.ID == "" || p.Model == "" || p.Model == "*" || p.BaseURL == "" || p.APIKey == "" || len(p.Env) != 0 {
			continue
		}
		proto, ok := profileProtocol(p)
		if !ok {
			continue
		}
		out = append(out, Model{ID: "profile:" + p.ID, Label: p.Name, Name: strings.TrimSpace(p.Model),
			Upstream: ir.UpstreamSpec{Protocol: proto, BaseURL: strings.TrimSpace(p.BaseURL), APIKey: p.APIKey}})
	}
	return out
}

func gatewayDestinations(routes []appcfg.GatewayUpstream) string {
	origins := make(map[string]bool)
	for _, route := range routes {
		if u, err := url.Parse(strings.TrimSpace(route.BaseURL)); err == nil && u.Host != "" {
			origins[u.Scheme+"://"+u.Host] = true
		}
	}
	return strings.Join(slices.Sorted(maps.Keys(origins)), ", ")
}

func gatewayEndpointDestinations(routes []appcfg.GatewayUpstream) string {
	seen := make(map[string]bool, len(routes))
	out := make([]string, 0, len(routes))
	for _, route := range routes {
		ep := sanitizeEndpointURL(route.BaseURL)
		if ep == "" || seen[ep] {
			continue
		}
		seen[ep] = true
		out = append(out, ep)
	}
	return strings.Join(out, ", ")
}

func profileProtocol(p appcfg.ProviderProfile) (ir.ProtocolID, bool) {
	switch strings.ToLower(strings.TrimSpace(p.WireAPI)) {
	case "":
		return ir.ProtocolID(p.Protocol), p.Protocol != ""
	case "responses", "openai_responses":
		if p.Protocol == appcfg.ProtocolGrokResponses {
			return ir.ProtocolGrokResponses, true
		}
		return ir.ProtocolOpenAIResponses, true
	case "grok_responses":
		return ir.ProtocolGrokResponses, true
	case "chat", "chat_completions", "openai_chat", "openai_chat_completions":
		return ir.ProtocolOpenAIChat, true
	case "messages", "anthropic", "anthropic_messages", "claude_messages":
		return ir.ProtocolAnthropicMessages, true
	case "gemini", "gemini_generate":
		return ir.ProtocolGemini, true
	}
	return "", false
}

func localGateway(cfg appcfg.Config, addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" || (cfg.Gateway.RequireAuth || cfg.IsGatewayExposedAddr()) && strings.TrimSpace(cfg.Gateway.AuthToken) == "" {
		return ""
	}
	if !strings.Contains(addr, "://") {
		cfg.Gateway.ListenAddr = addr
		addr = "http://" + cfg.EffectiveGatewayClientAddr()
	}
	u, err := url.Parse(addr)
	if err != nil || u.User != nil || strings.ContainsAny(addr, "?#") || u.Path != "" && u.Path != "/" || u.Port() == "" {
		return ""
	}
	if !net.ParseIP(u.Hostname()).IsLoopback() && !strings.EqualFold(u.Hostname(), "localhost") {
		return ""
	}
	// The gateway uses the non-empty agent path when checking AgentScope.
	u.Path = "/proxy/assistant"
	return u.String()
}

func gatewayRouteID(g appcfg.GatewayConfig, routes []appcfg.GatewayUpstream) string {
	snapshot := slices.Clone(routes)
	for i := range snapshot {
		snapshot[i].APIKey = ""
		snapshot[i].ExtraHeaders = nil
	}
	override := make(map[string]map[string]string)
	modes := make(map[string]string)
	for key, value := range g.AgentModelMaps {
		if strings.EqualFold(strings.TrimSpace(key), "assistant") {
			override[key] = value
		}
	}
	for key, value := range g.AgentModes {
		if strings.EqualFold(strings.TrimSpace(key), "assistant") {
			modes[key] = value
		}
	}
	data, _ := json.Marshal([]any{snapshot, g.ModelRoutes, override, modes, g.EnableFailover, g.OAuthPoolEnabled, g.OAuthPoolAgents})
	sum := sha256.Sum256(data)
	return "gateway:" + hex.EncodeToString(sum[:])
}
