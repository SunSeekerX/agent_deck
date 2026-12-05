package modelfetch

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/modules/quickstart/relay_dir"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 0.0001
}

func TestProbeConnection_ReasoningModelUsesMaxCompletionTokens(t *testing.T) {
	var capturedPayloads []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		capturedPayloads = append(capturedPayloads, body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl_probe",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "ok"}}},
		})
	}))
	defer srv.Close()

	for _, model := range []string{"o1", "o3-mini", "o4-mini", "gpt-5", "openai/gpt-5.4"} {
		res := ProbeConnection(context.Background(), FetchRequest{
			BaseURL:  srv.URL,
			APIKey:   "sk-test",
			Model:    model,
			Protocol: appcfg.ProtocolOpenAIChat,
			Client:   srv.Client(),
		})
		if !res.OK {
			t.Fatalf("probe failed for reasoning model %s: %+v", model, res)
		}
		last := capturedPayloads[len(capturedPayloads)-1]
		if _, hasOld := last["max_tokens"]; hasOld {
			t.Fatalf("reasoning model %s must not send max_tokens: %#v", model, last)
		}
		if v, ok := last["max_completion_tokens"].(float64); !ok || int(v) != 16 {
			t.Fatalf("reasoning model %s expected max_completion_tokens=16, got %#v", model, last)
		}
	}

	// Non-reasoning model keeps max_tokens=1
	res := ProbeConnection(context.Background(), FetchRequest{
		BaseURL:  srv.URL,
		APIKey:   "sk-test",
		Model:    "gpt-4o",
		Protocol: appcfg.ProtocolOpenAIChat,
		Client:   srv.Client(),
	})
	if !res.OK {
		t.Fatalf("probe failed for gpt-4o: %+v", res)
	}
	last := capturedPayloads[len(capturedPayloads)-1]
	if v, ok := last["max_tokens"].(float64); !ok || int(v) != 1 {
		t.Fatalf("classic model gpt-4o expected max_tokens=1, got %#v", last)
	}
	if _, hasNew := last["max_completion_tokens"]; hasNew {
		t.Fatalf("classic model gpt-4o should not send max_completion_tokens: %#v", last)
	}
}

func TestProbeConnection_KeylessLocalLoopbackAllowedAndRemoteRejected(t *testing.T) {
	if !isLocalLoopbackURL("http://localhost:11434") ||
		!isLocalLoopbackURL("http://127.0.0.1:11434/v1") ||
		!isLocalLoopbackURL("http://[::1]:11434") ||
		!isLocalLoopbackURL("http://host.docker.internal:11434") ||
		!isLocalLoopbackURL("http://mac-studio.local:11434") {
		t.Fatalf("expected all local loopback/LAN-local hosts to be recognized")
	}
	if isLocalLoopbackURL("https://api.openai.com/v1") {
		t.Fatalf("remote host must not be recognized as local loopback")
	}

	// Remote without API key still rejected immediately with ProbeAuth
	remoteRes := ProbeConnection(context.Background(), FetchRequest{
		BaseURL:  "https://api.openai.com/v1",
		APIKey:   "",
		Protocol: appcfg.ProtocolOpenAIChat,
	})
	if remoteRes.OK || remoteRes.Category != ProbeAuth {
		t.Fatalf("remote keyless probe must fail with ProbeAuth, got %+v", remoteRes)
	}

	// Local httptest server (127.0.0.1) succeeds without APIKey or Authorization header
	var sawAuthHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuthHeader = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl_local",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "hi"}}},
		})
	}))
	defer srv.Close()

	localRes := ProbeConnection(context.Background(), FetchRequest{
		BaseURL:  srv.URL,
		APIKey:   "",
		Model:    "qwen2.5-coder:7b",
		Protocol: appcfg.ProtocolOpenAIChat,
		Client:   srv.Client(),
	})
	if !localRes.OK {
		t.Fatalf("expected keyless local loopback probe to succeed, got %+v", localRes)
	}
	if sawAuthHeader != "" {
		t.Fatalf("expected no Authorization header for keyless local probe, got %q", sawAuthHeader)
	}
}

func TestFetchModels_KeylessLocalOllamaTagsFallback(t *testing.T) {
	var hitPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPaths = append(hitPaths, r.URL.Path)
		if r.URL.Path == "/api/tags" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"name":        "qwen2.5-coder:7b",
						"model":       "qwen2.5-coder:7b",
						"modified_at": "2026-12-01T00:00:00Z",
						"details":     map[string]any{"family": "qwen2"},
					},
					{
						"name":        "llama3.3:latest",
						"model":       "llama3.3:latest",
						"modified_at": "2026-12-01T00:00:00Z",
					},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	res, err := FetchModels(context.Background(), FetchRequest{
		BaseURL:  srv.URL + "/v1",
		APIKey:   "",
		Protocol: appcfg.ProtocolOpenAIChat,
		Client:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("FetchModels Ollama /api/tags fallback failed: %v (paths=%v)", err, hitPaths)
	}
	if len(res.Models) != 2 {
		t.Fatalf("expected 2 Ollama models, got %+v", res.Models)
	}
	if res.Models[0].ID != "llama3.3:latest" || res.Models[1].ID != "qwen2.5-coder:7b" {
		t.Fatalf("unexpected Ollama model IDs: %+v", res.Models)
	}
}

func TestInspectKey_NewAPIBalanceBillingAndUserSelfAndErrors(t *testing.T) {
	t.Run("billing_subscription_and_usage", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer sk-newapi" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/v1/dashboard/billing/subscription":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object":         "billing_subscription",
					"hard_limit_usd": 100.0,
					"access_until":   time.Now().Add(24 * time.Hour).Unix(),
				})
			case "/v1/dashboard/billing/usage":
				// total_usage is in US cents (2350 cents = $23.50)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object":      "list",
					"total_usage": 2350.0,
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		res := InspectKey(context.Background(), srv.URL+"/v1", "sk-newapi", relaydir.AdapterNewAPI, srv.Client())
		b := res.Balance
		if !b.Supported || !b.Valid || b.Currency != "USD" || b.Adapter != relaydir.AdapterNewAPI {
			t.Fatalf("unexpected NewAPI billing balance meta: %+v", b)
		}
		if !almostEqual(b.Total, 100.0) || !almostEqual(b.Used, 23.5) || !almostEqual(b.Remaining, 76.5) {
			t.Fatalf("unexpected NewAPI billing numbers: total=%v used=%v rem=%v", b.Total, b.Used, b.Remaining)
		}
		if b.ExpireAt == "" {
			t.Fatalf("expected ExpireAt populated from access_until")
		}
	})

	t.Run("user_self_fallback_quota_units", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/user/self" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"data": map[string]any{
						"quota":      15000000, // $30 remaining
						"used_quota": 5000000,  // $10 used
						"status":     1,
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		res := InspectKey(context.Background(), srv.URL, "sk-self", relaydir.AdapterNewAPI, srv.Client())
		b := res.Balance
		if !b.Supported || !b.Valid {
			t.Fatalf("expected /api/user/self balance supported & valid, got %+v", b)
		}
		if !almostEqual(b.Remaining, 30.0) || !almostEqual(b.Used, 10.0) || !almostEqual(b.Total, 40.0) {
			t.Fatalf("unexpected /api/user/self numbers: total=%v used=%v rem=%v", b.Total, b.Used, b.Remaining)
		}
	})

	t.Run("unauthorized_401_and_404_and_timeout", func(t *testing.T) {
		srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv401.Close()

		res401 := InspectKey(context.Background(), srv401.URL, "sk-bad", relaydir.AdapterNewAPI, srv401.Client())
		if !res401.Balance.Supported || res401.Balance.Valid || res401.Balance.InvalidReason != "unauthorized" {
			t.Fatalf("expected unauthorized BalanceInfo on 401, got %+v", res401.Balance)
		}

		srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv404.Close()

		res404 := InspectKey(context.Background(), srv404.URL, "sk-404", relaydir.AdapterNewAPI, srv404.Client())
		if res404.Balance.Supported {
			t.Fatalf("expected Supported=false when all endpoints return 404, got %+v", res404.Balance)
		}

		srvSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srvSlow.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		resTimeout := InspectKey(ctx, srvSlow.URL, "sk-slow", relaydir.AdapterNewAPI, srvSlow.Client())
		if resTimeout.Balance.Supported {
			t.Fatalf("expected graceful unsupported result on timeout, got %+v", resTimeout.Balance)
		}
	})
}

func TestInspectKey_Sub2APIBalanceUsageAndFallback(t *testing.T) {
	t.Run("native_sub2api_v1_usage_quota_limited", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/usage" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"mode":    "quota_limited",
					"isValid": true,
					"status":  "active",
					"quota": map[string]any{
						"limit":     50.0,
						"used":      12.5,
						"remaining": 37.5,
						"unit":      "USD",
					},
					"remaining": 37.5,
					"unit":      "USD",
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		res := InspectKey(context.Background(), srv.URL, "sk-sub2", relaydir.AdapterSub2API, srv.Client())
		b := res.Balance
		if !b.Supported || !b.Valid || b.Adapter != relaydir.AdapterSub2API {
			t.Fatalf("unexpected Sub2API balance meta: %+v", b)
		}
		if !almostEqual(b.Total, 50.0) || !almostEqual(b.Used, 12.5) || !almostEqual(b.Remaining, 37.5) {
			t.Fatalf("unexpected Sub2API numbers: total=%v used=%v rem=%v", b.Total, b.Used, b.Remaining)
		}
	})

	t.Run("sub2api_fallback_to_user_self_usd_balance", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/user/self" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"data": map[string]any{
						"balance":      18.25,
						"used_balance": 6.75,
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		res := InspectKey(context.Background(), srv.URL, "sk-sub2-self", relaydir.AdapterSub2API, srv.Client())
		b := res.Balance
		if !b.Supported || !b.Valid || b.Adapter != relaydir.AdapterSub2API {
			t.Fatalf("expected Sub2API /api/user/self fallback to succeed, got %+v", b)
		}
		if !almostEqual(b.Remaining, 18.25) || !almostEqual(b.Used, 6.75) || !almostEqual(b.Total, 25.0) {
			t.Fatalf("unexpected Sub2API user/self numbers: total=%v used=%v rem=%v", b.Total, b.Used, b.Remaining)
		}
	})

	t.Run("sub2api_forbidden_403", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()

		res := InspectKey(context.Background(), srv.URL, "sk-forbid", relaydir.AdapterSub2API, srv.Client())
		if !res.Balance.Supported || res.Balance.Valid || res.Balance.InvalidReason != "unauthorized" {
			t.Fatalf("expected unauthorized on 403, got %+v", res.Balance)
		}
	})
}
