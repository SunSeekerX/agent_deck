package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestAssistantRoutePreviewAndObservedService(t *testing.T) {
	t.Parallel()
	var primaryCalls, backupCalls atomic.Int32
	var failPrimary atomic.Bool
	upstream := func(calls *atomic.Int32, primary bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if primary && failPrimary.Load() {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
		}))
	}
	a := upstream(&primaryCalls, true)
	defer a.Close()
	b := upstream(&backupCalls, false)
	defer b.Close()
	cfg := appcfg.Config{Gateway: appcfg.GatewayConfig{
		Enabled: true, EnableFailover: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "b", Name: "Backup", Protocol: appcfg.ProtocolOpenAIChat, Enabled: true, Priority: 2, BaseURL: b.URL + "/tenant/b", DefaultModel: "beta"},
			{ID: "a", Name: "Primary", Protocol: appcfg.ProtocolOpenAIChat, Enabled: true, Priority: 1, BaseURL: a.URL + "/tenant/a", DefaultModel: "alpha"},
		},
	}}
	srv := NewServer()
	srv.ReloadConfig(cfg.Gateway)
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()
	model := func() inference.Model {
		for _, m := range inference.ConfiguredModels(cfg, gw.URL) {
			if strings.HasPrefix(m.ID, "gateway:") && m.Name == "beta" {
				return m
			}
		}
		t.Fatal("missing gateway model")
		return inference.Model{}
	}
	wantA := gw.URL + " → " + a.URL + "/tenant/a"
	wantB := gw.URL + " → " + b.URL + "/tenant/b"
	if got := model().Endpoint(); got != wantA+", "+b.URL+"/tenant/b" {
		t.Fatalf("routing preview %q", got)
	}
	var contacts []string
	send := func(wantTarget, wantName string) {
		t.Helper()
		contacts = nil
		var seenTarget, seenName string
		resp, err := model().RunTurn(context.Background(), inference.TurnRequest{
			Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hello"}}}},
		}, inference.TurnCallbacks{OnResolved: func(target, name string) { seenTarget, seenName = target, name; contacts = append(contacts, target) }})
		if err != nil || resp.ResolvedTarget != wantTarget || seenTarget != wantTarget || resp.ResolvedUpstream != wantName || seenName != wantName {
			t.Fatalf("target=%q name=%q live=%q,%q err=%v", resp.ResolvedTarget, resp.ResolvedUpstream, seenTarget, seenName, err)
		}
	}
	send(wantA, "Primary")
	failPrimary.Store(true)
	send(wantB, "Backup")
	if len(contacts) != 2 || contacts[0] != wantA || contacts[1] != wantB {
		t.Fatalf("failover history: %q", contacts)
	}
	if primaryCalls.Load() != 2 || backupCalls.Load() != 1 {
		t.Fatal("real failover was not exercised")
	}
	failPrimary.Store(false)
	cfg.Gateway.AgentModes = map[string]string{"assistant": string(appcfg.RouteAggregation)}
	srv.ReloadConfig(cfg.Gateway)
	if got := model().Endpoint(); got != wantB {
		t.Fatalf("aggregation preview %q", got)
	}
	send(wantB, "Backup")
	cfg.Gateway.ModelRoutes = map[string]string{"beta": "a"}
	srv.ReloadConfig(cfg.Gateway)
	if got := model().Endpoint(); got != wantA+", "+b.URL+"/tenant/b" {
		t.Fatalf("pinned + fallback preview %q", got)
	}
	send(wantA, "Primary")
	cfg.Gateway.AgentModes["assistant"] = string(appcfg.RouteDirect)
	cfg.Gateway.Upstreams[1].Protocol = appcfg.ProtocolAnthropicMessages
	srv.ReloadConfig(cfg.Gateway)
	if got := model().Endpoint(); got != wantB {
		t.Fatalf("direct preview %q", got)
	}
	send(wantB, "Backup")
}

func TestAssistantServiceHeadersAreLocalAndScoped(t *testing.T) {
	t.Parallel()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()
	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{Enabled: true, Upstreams: []appcfg.GatewayUpstream{{
		ID: "only", Name: "Local test", BaseURL: up.URL + "/one%2Ftwo", Enabled: true, Protocol: appcfg.ProtocolOpenAIChat, DefaultModel: "test",
	}}})
	for _, tc := range []struct {
		path, remote string
		want         bool
	}{
		{"/proxy/assistant/v1/chat/completions", "127.0.0.1:4321", true},
		{"/proxy/assistant/v1/chat/completions", "[::1]:4321", true},
		{"/proxy/assistant/v1/chat/completions", "192.0.2.8:4321", false},
		{"/proxy/claude/v1/chat/completions", "127.0.0.1:4321", false},
		{"/v1/chat/completions", "127.0.0.1:4321", false},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8300"+tc.path, strings.NewReader(`{"model":"test","messages":[{"role":"user","content":"hello"}]}`))
		req.RemoteAddr = tc.remote
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		target := rec.Header().Get("X-AgentDeck-Upstream-Endpoint")
		name := rec.Header().Get("X-AgentDeck-Upstream-Name")
		if rec.Code != 200 || (tc.want && (target != up.URL+"/one%2Ftwo" || name != "Local test")) || (!tc.want && (target != "" || name != "")) {
			t.Errorf("%s %s got status=%d target=%q name=%q", tc.path, tc.remote, rec.Code, target, name)
		}
	}
}
