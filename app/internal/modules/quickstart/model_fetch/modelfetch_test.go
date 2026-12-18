package modelfetch

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/modules/quickstart/relay_dir"
)

func TestQuickstartCodexCatalogLimitAndVersion(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("client_version") != "0.178.0" || r.UserAgent() != "codex_cli_rs/0.178.0" {
			t.Errorf("unexpected probe: %s %s", r.URL, r.UserAgent())
			_, _ = w.Write([]byte(`{"data":[{"id":"fallback"}]}`))
			return
		}
		_, _ = w.Write(make([]byte, registry.CodexCatalogMaxResponseBytes+1))
	}))
	defer srv.Close()
	_, err := FetchModels(context.Background(), FetchRequest{BaseURL: srv.URL + "/v1", APIKey: "fixture", Protocol: appcfg.ProtocolOpenAIResponses, ProbeCodex: true, CodexVersion: "v0.178.0"})
	if !errors.Is(err, registry.ErrModelsResponseTooLarge) || calls.Load() != 1 {
		t.Fatalf("oversized catalog fell back: calls=%d err=%v", calls.Load(), err)
	}
}

func TestFetchModelsNewAPIFilterAndCompatSuffixFallback(t *testing.T) {
	var hitPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPaths = append(hitPaths, r.URL.Path)
		if r.URL.Path == "/v1/models" {
			if r.Header.Get("Authorization") != "Bearer sk-secret-1234" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "claude-sonnet-4-5", "owned_by": "anthropic", "supported_endpoint_types": []string{"anthropic", "openai"}},
					{"id": "claude-haiku-4-5", "owned_by": "anthropic", "supported_endpoint_types": []string{"anthropic"}},
					{"id": "flux-pro-image", "owned_by": "bfl", "supported_endpoint_types": []string{"image-generation"}},
					{"id": "text-embedding-3-large", "owned_by": "openai", "supported_endpoint_types": []string{"embeddings"}},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	// 传入带 /anthropic 兼容后缀的 BaseURL，验证自动剥离并回退至 /v1/models，且自动滤除生图与向量模型
	res, err := FetchModels(context.Background(), FetchRequest{
		BaseURL:  srv.URL + "/anthropic",
		APIKey:   "sk-secret-1234",
		Protocol: appcfg.ProtocolAnthropicMessages,
		Client:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("FetchModels failed: %v (paths=%v)", err, hitPaths)
	}
	if len(res.Models) != 2 {
		t.Fatalf("expected 2 chat models, got %d (%+v)", len(res.Models), res.Models)
	}
	if res.FilteredNonChat != 2 {
		t.Fatalf("expected FilteredNonChat=2, got %d", res.FilteredNonChat)
	}
	primary, fast := RecommendModels(res.Models, appcfg.ProtocolAnthropicMessages)
	if primary != "claude-sonnet-4-5" || fast != "claude-haiku-4-5" {
		t.Fatalf("unexpected recommended models: primary=%q fast=%q", primary, fast)
	}
}

func TestFetchModelsGeminiPaginationAndFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "AIza-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("pageToken") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "models/gemini-2.5-pro", "supportedGenerationMethods": []string{"generateContent"}, "inputTokenLimit": 1048576},
					{"name": "models/embedding-001", "supportedGenerationMethods": []string{"embedContent"}},
				},
				"nextPageToken": "p2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{
				{"name": "models/gemini-2.5-flash", "supportedGenerationMethods": []string{"streamGenerateContent"}},
			},
		})
	}))
	defer srv.Close()

	res, err := FetchModels(context.Background(), FetchRequest{
		BaseURL:  srv.URL,
		APIKey:   "AIza-test",
		Protocol: appcfg.ProtocolGemini,
		Client:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("FetchModels(gemini) failed: %v", err)
	}
	if len(res.Models) != 2 {
		t.Fatalf("expected 2 gemini models across 2 pages, got %+v", res.Models)
	}
}

func TestInspectLLYSCKeyBalanceAndGroups(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/relay/key-query" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"data": map[string]any{
				"isActive":          true,
				"balance":           "50.00",
				"balanceCostUsed":   "12.50",
				"domain":            "https://nexus.itssx.com/api",
				"acceleratedDomain": "https://nexusacc.itssx.com/api",
				"allowedGroups": []map[string]any{
					{
						"id":   1,
						"slug": "codex",
						"name": "codex",
						"endpoints": []map[string]any{
							{"type": "codex", "url": "https://nexus.itssx.com/api/codex/codex", "urlAcc": "https://nexusacc.itssx.com/api/codex/codex"},
						},
						"models": []string{"gpt-6-astra", "gpt-5.6-sol"},
					},
					{
						"id":   2,
						"slug": "office3_2",
						"name": "claude_max",
						"endpoints": []map[string]any{
							{"type": "claude_code", "url": "https://nexus.itssx.com/api/claude_code/office3_2"},
						},
						"models": []string{"claude-opus-5-5"},
					},
				},
			},
		})
	}))
	defer srv.Close()

	info := InspectKey(context.Background(), srv.URL+"/api/common", "cr_sample_key", relaydir.AdapterLLYSC, srv.Client())
	if !info.Balance.Supported || !info.Balance.Valid || info.Balance.Remaining != 37.5 {
		t.Fatalf("unexpected llysc balance: %+v", info.Balance)
	}
	if len(info.Groups) != 3 { // unified + 2 groups
		t.Fatalf("expected 3 groups (unified + 2), got %d: %+v", len(info.Groups), info.Groups)
	}
	if !info.Groups[0].Unified || !info.Groups[2].ClaudeCodeOnly {
		t.Fatalf("expected group 0 unified and group 2 ClaudeCodeOnly, got %+v", info.Groups)
	}
	if got := info.Groups[1].AccEndpoints[appcfg.ProtocolOpenAIResponses]; !strings.HasSuffix(got, "/v1") {
		t.Fatalf("expected Codex endpoint normalized with /v1, got %q", got)
	}
}

func TestProbeConnectionRedactsAPIKey(t *testing.T) {
	secret := "sk-super-secret-value-999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid key: " + secret))
	}))
	defer srv.Close()

	pr := ProbeConnection(context.Background(), FetchRequest{
		BaseURL:  srv.URL,
		APIKey:   secret,
		Protocol: appcfg.ProtocolOpenAIResponses,
		Client:   srv.Client(),
	})
	if pr.OK || pr.Category != ProbeAuth {
		t.Fatalf("expected ProbeAuth failure, got %+v", pr)
	}
	if strings.Contains(pr.Detail, secret) {
		t.Fatalf("API key leaked in probe detail: %q", pr.Detail)
	}
}

func TestFetchModelsBlocksCrossOriginRedirectKeyLeak(t *testing.T) {
	leaked := false
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "" || r.Header.Get("x-goog-api-key") != "" {
			leaked = true
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer evil.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/v1/models", http.StatusFound)
	}))
	defer origin.Close()

	for _, proto := range []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolGemini, appcfg.ProtocolOpenAIResponses} {
		_, err := FetchModels(context.Background(), FetchRequest{
			BaseURL:  origin.URL,
			APIKey:   "sk-top-secret-key",
			Protocol: proto,
			Client:   origin.Client(),
		})
		if err == nil {
			t.Fatalf("expected cross-origin redirect to be blocked for %s", proto)
		}
	}
	if leaked {
		t.Fatalf("API key leaked to redirected cross-origin server")
	}
}

func TestProbeConnectionUsesRealInferenceEndpointAndRejectsEmptyPublicCatalog(t *testing.T) {
	var hitMethod, hitPath, hitModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitMethod = r.Method
		hitPath = r.URL.Path
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-real-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		hitModel, _ = body["model"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "resp_1", "output": []any{}})
	}))
	defer srv.Close()

	// 无效 Key 对带公开空 /v1/models 的站点，真请求探活必须返回 ProbeAuth 失败
	bad := ProbeConnection(context.Background(), FetchRequest{
		BaseURL:  srv.URL,
		APIKey:   "sk-invalid",
		Model:    "gpt-5.4",
		Protocol: appcfg.ProtocolOpenAIResponses,
		Client:   srv.Client(),
	})
	if bad.OK || bad.Category != ProbeAuth {
		t.Fatalf("invalid key must fail real inference probe, got %+v", bad)
	}

	// 有效 Key 必须真实 POST /v1/responses 且携带所选模型
	good := ProbeConnection(context.Background(), FetchRequest{
		BaseURL:  srv.URL,
		APIKey:   "sk-real-key",
		Model:    "gpt-5.4",
		Protocol: appcfg.ProtocolOpenAIResponses,
		Client:   srv.Client(),
	})
	if !good.OK || hitMethod != http.MethodPost || hitPath != "/v1/responses" || hitModel != "gpt-5.4" {
		t.Fatalf("expected real POST /v1/responses with model gpt-5.4, got ok=%v %s %s model=%q", good.OK, hitMethod, hitPath, hitModel)
	}
}

func TestFetchModelsRespectsEmptyProtocolScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "claude-sonnet-4-5"},
			},
			"modelsByType": map[string]any{
				"claude_code": []string{"claude-sonnet-4-5"},
				"codex":       []string{},
			},
		})
	}))
	defer srv.Close()

	res, err := FetchModels(context.Background(), FetchRequest{
		BaseURL:  srv.URL,
		APIKey:   "sk-test",
		Protocol: appcfg.ProtocolOpenAIResponses,
		Client:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("FetchModels failed: %v", err)
	}
	if !res.ProtocolScoped || len(res.Models) != 0 {
		t.Fatalf("empty codex modelsByType must strictly return 0 models, got scoped=%v models=%+v", res.ProtocolScoped, res.Models)
	}
}

func TestInspectLLYSCSharedUserPoolNotExhausted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"data": map[string]any{
				"isActive":                    true,
				"balance":                     "0",
				"balanceCostUsed":             "0",
				"allowGlobalBalanceEffective": true,
				"userPool": map[string]any{
					"balance":     "88.00",
					"balanceBase": "100.00",
					"balanceUsed": "12.00",
				},
			},
		})
	}))
	defer srv.Close()

	info := InspectKey(context.Background(), srv.URL+"/api/common", "cr_shared_pool_key", relaydir.AdapterLLYSC, srv.Client())
	if !info.Balance.Supported || !info.Balance.Valid || info.Balance.InvalidReason != "" || info.Balance.Remaining != 88 {
		t.Fatalf("shared userPool key must not be marked exhausted: %+v", info.Balance)
	}
}

func TestFetchModelsDeadHostShortCircuitsRemainingCandidates(t *testing.T) {
	var attempts atomic.Int32
	client := &http.Client{
		Transport: recheckTransport(func(r *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return nil, &net.OpError{
				Op:  "dial",
				Net: "tcp",
				Err: errors.New("connect: connection refused"),
			}
		}),
	}
	// /anthropic generates 4 candidate URLs x 2 Anthropic auth styles = up to 8 requests without short-circuit.
	_, err := FetchModels(context.Background(), FetchRequest{
		BaseURL:  "https://dead-relay.invalid/anthropic",
		APIKey:   "sk-test-dead",
		Protocol: appcfg.ProtocolAnthropicMessages,
		Client:   client,
	})
	if err == nil {
		t.Fatal("expected error on dead host")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 transport attempt before dead-host short-circuit, got %d", got)
	}
}

func TestInspectKeyShortCircuitsSecondaryProbesOnDeadHostAnd401(t *testing.T) {
	t.Run("sub2api_dead_host_single_probe", func(t *testing.T) {
		var attempts atomic.Int32
		client := &http.Client{
			Transport: recheckTransport(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return nil, &net.DNSError{Err: "no such host", Name: "dead-sub2.invalid"}
			}),
		}
		res := InspectKey(context.Background(), "https://dead-sub2.invalid", "sk-dead", relaydir.AdapterSub2API, client)
		if res.Balance.Supported {
			t.Fatalf("expected unsupported on dead host, got %+v", res.Balance)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("expected 1 attempt on dead Sub2API host, got %d", got)
		}
	})

	t.Run("sub2api_401_skips_secondary_billing", func(t *testing.T) {
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		res := InspectKey(context.Background(), srv.URL, "sk-bad", relaydir.AdapterSub2API, srv.Client())
		if !res.Balance.Supported || res.Balance.Valid || res.Balance.InvalidReason != "unauthorized" {
			t.Fatalf("expected unauthorized on Sub2API 401, got %+v", res.Balance)
		}
		if len(paths) != 1 || paths[0] != "/v1/usage" {
			t.Fatalf("expected Sub2API 401 to skip secondary probes, got paths=%v", paths)
		}
	})

	t.Run("newapi_401_skips_stage2_probes", func(t *testing.T) {
		var hitStage2 atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/dashboard/billing/subscription" || r.URL.Path == "/api/user/self" {
				hitStage2.Store(true)
			}
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		res := InspectKey(context.Background(), srv.URL, "sk-bad", relaydir.AdapterNewAPI, srv.Client())
		if !res.Balance.Supported || res.Balance.Valid || res.Balance.InvalidReason != "unauthorized" {
			t.Fatalf("expected unauthorized on New-API 401, got %+v", res.Balance)
		}
		if hitStage2.Load() {
			t.Fatal("expected New-API 401 to skip /dashboard/billing/subscription and /api/user/self")
		}
	})
}

func TestFetchModelsEndpointHeaderTimeoutFallsBackToSameHost(t *testing.T) {
	releaseHang := make(chan struct{})
	defer close(releaseHang)

	var fallbackHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/anthropic/v1/models":
			// Simulate one stalled compatibility path while the server itself is reachable.
			select {
			case <-releaseHang:
			case <-r.Context().Done():
			}
		case "/v1/models":
			fallbackHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-6","owned_by":"anthropic"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &http.Client{Timeout: 80 * time.Millisecond}
	res, err := FetchModels(context.Background(), FetchRequest{
		BaseURL:  srv.URL + "/anthropic",
		APIKey:   "sk-test-fallback",
		Protocol: appcfg.ProtocolAnthropicMessages,
		Client:   client,
	})
	if err != nil {
		t.Fatalf("expected healthy same-host /v1/models fallback to succeed after /anthropic/v1/models header timeout, got err=%v (fallbackHits=%d)", err, fallbackHits.Load())
	}
	if fallbackHits.Load() < 1 {
		t.Fatal("expected fallback /v1/models endpoint to be called")
	}
	if len(res.Models) != 1 || res.Models[0].ID != "claude-sonnet-4-6" {
		t.Fatalf("unexpected fallback models: %+v", res.Models)
	}
}
