package inference

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestConfiguredGatewayAndDirectDoNotExchangeCredentials(t *testing.T) {
	t.Parallel()
	server := func(path, auth string, direct bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path || r.Header.Get("Authorization") != "Bearer "+auth ||
				(r.Header.Get("X-Vendor") == "sample") != direct {
				t.Error("incorrect route or authentication scope")
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"ok","refusal":null},"finish_reason":"stop"}]}`)
		}))
	}
	gw := server("/proxy/assistant/v1/chat/completions", "local-only", false)
	defer gw.Close()
	up := server("/self/v1/chat/completions", "provider-only", true)
	defer up.Close()
	cfg := appcfg.Config{Gateway: appcfg.GatewayConfig{
		RequireAuth: true, AuthToken: "local-only", ModelRoutes: map[string]string{"routed": "a", "missing": "b", "private": "c"},
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "a", Enabled: true, BaseURL: up.URL + "/self/v1", APIKey: "provider-only", Protocol: appcfg.ProtocolOpenAIChat,
				ExtraHeaders: map[string]string{"X-Vendor": "sample"}, DefaultModel: "self", ModelMap: map[string]string{"mapped": "self", "*": "self"}},
			{ID: "b", DefaultModel: "excluded", BaseURL: up.URL, Protocol: appcfg.ProtocolOpenAIChat},
			{ID: "c", Enabled: true, AgentScope: "codex", DefaultModel: "not-authorized", BaseURL: up.URL, Protocol: appcfg.ProtocolOpenAIChat},
		},
	}}
	models := ConfiguredModels(cfg, gw.URL)
	cfg.Gateway.Upstreams[0].ExtraHeaders["X-Vendor"] = "changed"
	var got []string
	for _, model := range models {
		got = append(got, model.Name)
		target := up.URL
		if strings.HasPrefix(model.ID, "gateway:") {
			target = gw.URL + " → " + target
		}
		if model.Target() != target {
			t.Errorf("wrong confirmation scope %q", model.Target())
		}
		if v, _, err := model.Generate(context.Background(), "system", "hello"); v != "ok" || err != nil {
			t.Fatalf("generation failed for %q: %v", model.Name, err)
		}
	}
	if !slices.Equal(got, []string{"routed", "self", "mapped", "self"}) {
		t.Errorf("unexpected model list: %v", got)
	}
}

func TestGatewayIdentityPinsRouteAndRejectsForeignAddresses(t *testing.T) {
	t.Parallel()
	cfg := appcfg.Config{Gateway: appcfg.GatewayConfig{
		RequireAuth: true, AuthToken: "local-only",
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "a", Enabled: true, BaseURL: "https://first.example", APIKey: "provider-only", Protocol: appcfg.ProtocolOpenAIChat, DefaultModel: "x"},
		},
	}}
	first := ConfiguredModels(cfg, "0.0.0.0:4321")[0]
	if first.Upstream.BaseURL != "http://127.0.0.1:4321/proxy/assistant" || !strings.HasPrefix(first.ID, "gateway:") {
		t.Fatal("wildcard address did not resolve to the local gateway")
	}
	cfg.Gateway.AuthToken = "rotated"
	cfg.Gateway.Upstreams[0].APIKey = "another-provider-token"
	if got := ConfiguredModels(cfg, "[::]:4321")[0].ID; got != first.ID {
		t.Fatal("credential rotation changed routing identity")
	}
	cfg.Gateway.Upstreams[0].BaseURL = "https://second.example"
	second := ConfiguredModels(cfg, "127.0.0.1:4321")[0]
	if first.ID == second.ID {
		t.Fatal("the approved gateway identity followed a changed destination")
	}
	cfg.Gateway.Upstreams[0].ModelMap = map[string]string{"x": "y"}
	if got := ConfiguredModels(cfg, "127.0.0.1:4321")[0].ID; got == second.ID {
		t.Fatal("the approved gateway identity followed a changed model map")
	}
	for _, addr := range []string{"", "https://other.example:4321", "https://127.0.0.1:4321@other.example:4321", "https://127.0.0.1:4321/proxy/codex", "127.0.0.1:4321?key=other", "10.0.0.0:4321"} {
		if models := ConfiguredModels(cfg, addr); len(models) != 1 || models[0].ID != "direct:a" {
			t.Errorf("accepted foreign or absent gateway %q", addr)
		}
	}
	cfg.Gateway.AuthToken = ""
	if len(ConfiguredModels(cfg, "127.0.0.1:4321")) != 1 {
		t.Fatal("missing required gateway token")
	}
}

func TestExplicitProfileWireAndModelValidation(t *testing.T) {
	t.Parallel()
	base := appcfg.ProviderProfile{ID: "p", Name: "provider", Protocol: appcfg.ProtocolOpenAIResponses, WireAPI: "chat", BaseURL: "https://example.com/v1", Model: "x", APIKey: "sample"}
	cfg := appcfg.Config{Profiles: []appcfg.ProviderProfile{base}}
	if models := ConfiguredModels(cfg, ""); len(models) != 1 || models[0].Upstream.Protocol != ir.ProtocolOpenAIChat || !models[0].Valid() {
		t.Fatal("explicit wire choice was ignored")
	}
	cfg.Profiles[0].WireAPI = "future-wire"
	if len(ConfiguredModels(cfg, "")) != 0 {
		t.Error("unknown protocol fell back silently")
	}
	m := Model{Name: "m", Upstream: ir.UpstreamSpec{BaseURL: "http://127.0.0.1:11434/v1", Protocol: ir.ProtocolOpenAIChat}}
	if !m.Valid() {
		t.Error("local endpoint is usable without an API key")
	}
	for _, base := range []string{"http://example.com", "https://user@example.com", "https://example.com/?", "https://example.com/?token=x", "https://example.com/#x"} {
		m.Upstream.BaseURL = base
		if m.Valid() {
			t.Errorf("invalid base %q", base)
		}
	}
	m.Upstream = ir.UpstreamSpec{BaseURL: "https://example.com", Protocol: ir.ProtocolGemini}
	for _, name := range []string{"models/", "models/../x", "name?query", "name#fragment", "name%2fpath"} {
		m.Name = name
		if m.Valid() {
			t.Errorf("invalid Gemini path %q", name)
		}
	}
}

func TestGatewayModelEndpointRoutesPerModelAndCapturesActualHit(t *testing.T) {
	t.Parallel()

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-AgentDeck-Upstream-Endpoint", "https://relay.example.com/api/provider_b?secret=strip")
		w.Header().Set("X-AgentDeck-Upstream-Name", "Provider B")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"routed ok","refusal":null},"finish_reason":"stop"}]}`)
	}))
	defer gw.Close()

	cfg := appcfg.Config{Gateway: appcfg.GatewayConfig{
		ModelRoutes: map[string]string{"alias-a": "up-a"},
		AgentModes:  map[string]string{"assistant": string(appcfg.RouteAggregation)},
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "up-a", Name: "Provider A", Enabled: true, BaseURL: "https://relay.example.com/api/provider_a", APIKey: "k1", Protocol: appcfg.ProtocolOpenAIChat, DefaultModel: "model-a"},
			{ID: "up-b", Name: "Provider B", Enabled: true, BaseURL: "https://relay.example.com/api/provider_b", APIKey: "k2", Protocol: appcfg.ProtocolOpenAIChat, DefaultModel: "model-b"},
			{ID: "up-c", Name: "Provider C", Enabled: true, BaseURL: "https://other.example.com/v1", APIKey: "k3", Protocol: appcfg.ProtocolOpenAIChat, DefaultModel: "model-c"},
		},
	}}

	models := ConfiguredModels(cfg, gw.URL)
	byKey := map[string]Model{}
	for _, m := range models {
		key := m.ID[:min(len(m.ID), 7)] + ":" + m.Name
		if strings.HasPrefix(m.ID, "gateway:") {
			byKey["gw:"+m.Name] = m
		} else {
			byKey[key] = m
		}
	}

	// Each gateway model only lists its matched upstream endpoint with full path (never unrelated C).
	if ep := byKey["gw:alias-a"].Endpoint(); ep != gw.URL+" → https://relay.example.com/api/provider_a" {
		t.Fatalf("gw:alias-a Endpoint = %q", ep)
	}
	if ep := byKey["gw:model-b"].Endpoint(); ep != gw.URL+" → https://relay.example.com/api/provider_b" {
		t.Fatalf("gw:model-b Endpoint = %q", ep)
	}
	if ep := byKey["gw:model-c"].Endpoint(); ep != gw.URL+" → https://other.example.com/v1" {
		t.Fatalf("gw:model-c Endpoint = %q", ep)
	}

	// Direct upstreams on the same host preserve distinct paths.
	if byKey["direct::model-a"].Endpoint() == byKey["direct::model-b"].Endpoint() {
		t.Fatalf("direct same-host paths collapsed: %q", byKey["direct::model-a"].Endpoint())
	}

	// Runtime gateway response headers report actual hit upstream (with query stripped).
	gwModel := byKey["gw:alias-a"]
	_, _, resolvedTarget, resolvedName, err := gwModel.StreamMessagesWithMeta(context.Background(), "sys", []Message{{Role: "user", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("StreamMessagesWithMeta: %v", err)
	}
	wantResolved := gw.URL + " → https://relay.example.com/api/provider_b"
	if resolvedTarget != wantResolved || resolvedName != "Provider B" {
		t.Fatalf("resolved = (%q, %q), want (%q, %q)", resolvedTarget, resolvedName, wantResolved, "Provider B")
	}

	resp, err := gwModel.RunTurn(context.Background(), TurnRequest{
		System:   "sys",
		Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
	}, TurnCallbacks{})
	if err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if resp.ResolvedTarget != wantResolved || resp.ResolvedUpstream != "Provider B" {
		t.Fatalf("RunTurn resolved = (%q, %q), want (%q, %q)", resp.ResolvedTarget, resp.ResolvedUpstream, wantResolved, "Provider B")
	}

	// Non-gateway models must ignore spoofed X-AgentDeck-Upstream-* headers.
	directModel := Model{
		ID:       "direct:spoof",
		Label:    "Direct",
		Name:     "model-a",
		Upstream: ir.UpstreamSpec{Protocol: ir.ProtocolOpenAIChat, BaseURL: gw.URL},
	}
	_, _, spoofTarget, spoofName, err := directModel.StreamMessagesWithMeta(context.Background(), "sys", []Message{{Role: "user", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("direct StreamMessagesWithMeta: %v", err)
	}
	if spoofTarget != "" || spoofName != "" {
		t.Fatalf("non-gateway model trusted spoofed headers: (%q, %q)", spoofTarget, spoofName)
	}
}

func TestGatewayResolutionPrecedesStreamBody(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	seen := make(chan struct{})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-AgentDeck-Upstream-Endpoint", "https://relay.example/tenant%2Falpha/v1")
		w.Header().Set("X-AgentDeck-Upstream-Name", "Relay")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-seen:
		case <-ctx.Done():
			return
		}
		_, _ = io.WriteString(w, sseEvent("", `{"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":"stop"}]}`)+sseEvent("", `[DONE]`))
	}))
	defer gw.Close()
	m := Model{ID: "gateway:test", Name: "test", Upstream: ir.UpstreamSpec{Protocol: ir.ProtocolOpenAIChat, BaseURL: gw.URL + "/proxy/assistant"}}
	var result strings.Builder
	_, err := m.RunTurn(ctx, TurnRequest{Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "test"}}}}}, TurnCallbacks{
		OnResolved: func(target, name string) {
			if name != "Relay" || target != gw.URL+" → https://relay.example/tenant%2Falpha/v1" {
				t.Errorf("unexpected address %q %q", target, name)
			}
			close(seen)
		},
		OnTextDelta: func(s string) { result.WriteString(s) },
	})
	if err != nil || result.String() != "hello" {
		t.Fatalf("expected early metadata then stream, got %q %v", result.String(), err)
	}
}
