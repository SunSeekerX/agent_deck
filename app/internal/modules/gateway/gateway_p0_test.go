package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/core/config"
)

func TestBuildUpstreamURL_ExplicitAPIVersionPaths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		upstream      appcfg.GatewayUpstream
		targetModel   string
		isStream      bool
		isCountTokens bool
		rawQuery      string
		want          string
	}{
		{
			name:     "volcengine_api_v3_openai_chat",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://ark.cn-beijing.volces.com/api/v3"},
			want:     "https://ark.cn-beijing.volces.com/api/v3/chat/completions",
		},
		{
			name:     "zhipu_api_paas_v4_openai_chat",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://open.bigmodel.cn/api/paas/v4/"},
			want:     "https://open.bigmodel.cn/api/paas/v4/chat/completions",
		},
		{
			name:     "gemini_openai_compat_v1beta_openai",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai"},
			want:     "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions",
		},
		{
			name:     "codex_backend_api_responses",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIResponses, BaseURL: "https://chatgpt.com/backend-api/codex"},
			want:     "https://chatgpt.com/backend-api/codex/responses",
		},
		{
			name:     "openai_suffix_chat",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://proxy.example.com/openai"},
			want:     "https://proxy.example.com/openai/chat/completions",
		},
		{
			name:     "explicit_v2_chat",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://api.example.com/v2"},
			want:     "https://api.example.com/v2/chat/completions",
		},
		{
			name:     "standard_bare_openai_chat",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://api.openai.com"},
			want:     "https://api.openai.com/v1/chat/completions",
		},
		{
			name:     "subdomain_v1_not_treated_as_path_version",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://v1.example.com"},
			want:     "https://v1.example.com/v1/chat/completions",
		},
		{
			name:     "standard_v1_openai_chat",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://api.openai.com/v1"},
			want:     "https://api.openai.com/v1/chat/completions",
		},
		{
			name:     "anthropic_bare_messages",
			upstream: appcfg.GatewayUpstream{Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: "https://api.anthropic.com"},
			want:     "https://api.anthropic.com/v1/messages",
		},
		{
			name:          "anthropic_explicit_v3_count_tokens",
			upstream:      appcfg.GatewayUpstream{Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: "https://ark.cn-beijing.volces.com/api/v3"},
			isCountTokens: true,
			want:          "https://ark.cn-beijing.volces.com/api/v3/messages/count_tokens",
		},
		{
			name:        "gemini_standard_bare",
			upstream:    appcfg.GatewayUpstream{Protocol: appcfg.ProtocolGemini, BaseURL: "https://generativelanguage.googleapis.com"},
			targetModel: "models/gemini-2.5-pro",
			want:        "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:generateContent",
		},
		{
			name:        "gemini_explicit_v1beta_stream",
			upstream:    appcfg.GatewayUpstream{Protocol: appcfg.ProtocolGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
			targetModel: "gemini-2.5-flash",
			isStream:    true,
			rawQuery:    "key=secret&foo=bar",
			want:        "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse&foo=bar",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildUpstreamURL(tc.upstream, tc.targetModel, tc.isStream, tc.isCountTokens, tc.rawQuery)
			if got != tc.want {
				t.Fatalf("buildUpstreamURL(%q) = %q, want %q", tc.upstream.BaseURL, got, tc.want)
			}
		})
	}
}

func TestApplyUpstreamHeaders_AnthropicBearerAuth(t *testing.T) {
	t.Parallel()
	t.Run("explicit_authorization_header_skips_x_api_key", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
		upstream := appcfg.GatewayUpstream{
			Protocol: appcfg.ProtocolAnthropicMessages,
			APIKey:   "sk-ant-raw",
			ExtraHeaders: map[string]string{
				"authorization": "Bearer oauth-token-xyz",
				"X-Custom":      "ok",
			},
		}
		applyUpstreamHeaders(req, http.Header{}, upstream, true, false)
		if got := req.Header.Get("Authorization"); got != "Bearer oauth-token-xyz" {
			t.Fatalf("expected Authorization Bearer oauth-token-xyz, got %q", got)
		}
		if got := req.Header.Get("x-api-key"); got != "" {
			t.Fatalf("expected no x-api-key when Authorization provided, got %q", got)
		}
		if got := req.Header.Get("X-Custom"); got != "ok" {
			t.Fatalf("expected custom header preserved, got %q", got)
		}
	})

	t.Run("x_anthropic_auth_bearer_hint_uses_bearer_and_strips_hint", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, "https://relay.example.com/v1/messages", nil)
		upstream := appcfg.GatewayUpstream{
			Protocol: appcfg.ProtocolAnthropicMessages,
			APIKey:   "sk-ant-bearer-key",
			ExtraHeaders: map[string]string{
				"X-Anthropic-Auth": "bearer",
			},
		}
		applyUpstreamHeaders(req, http.Header{}, upstream, true, false)
		if got := req.Header.Get("Authorization"); got != "Bearer sk-ant-bearer-key" {
			t.Fatalf("expected Bearer auth from APIKey, got %q", got)
		}
		if got := req.Header.Get("x-api-key"); got != "" {
			t.Fatalf("expected no conflicting x-api-key, got %q", got)
		}
		if got := req.Header.Get("X-Anthropic-Auth"); got != "" {
			t.Fatalf("expected internal hint header X-Anthropic-Auth stripped, got %q", got)
		}
	})

	t.Run("default_anthropic_uses_x_api_key", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
		upstream := appcfg.GatewayUpstream{
			Protocol: appcfg.ProtocolAnthropicMessages,
			APIKey:   "sk-ant-default",
		}
		applyUpstreamHeaders(req, http.Header{}, upstream, true, false)
		if got := req.Header.Get("x-api-key"); got != "sk-ant-default" {
			t.Fatalf("expected x-api-key sk-ant-default, got %q", got)
		}
		if got := req.Header.Get("Authorization"); got != "" {
			t.Fatalf("expected no Authorization header by default, got %q", got)
		}
	})
}

func TestRouterAndServer_CircuitBreakerConfigAndReset(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cfg := appcfg.GatewayConfig{
		BreakerThreshold:   2,
		BreakerCooldownSec: 45,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Primary", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://a.example.com/v1", Priority: 1, Enabled: true},
			{ID: "u2", Name: "Backup", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://b.example.com/v1", Priority: 2, Enabled: true},
		},
	}

	router := NewRouter(cfg)
	router.nowFunc = func() time.Time { return now }

	// 1st failure should not trip breaker (threshold = 2)
	router.RecordFailure("u1", 50, "timeout 1")
	snap := router.HealthSnapshot()
	if !snap[0].Healthy {
		t.Fatalf("u1 should remain healthy after 1 failure with threshold=2")
	}

	// 2nd failure trips breaker for 45s
	router.RecordFailure("u1", 60, "timeout 2")
	router.RecordFailure("u2", 70, "err 1")
	router.RecordFailure("u2", 80, "err 2")
	snap = router.HealthSnapshot()
	if snap[0].Healthy || !snap[0].OpenUntil.Equal(now.Add(45*time.Second)) {
		t.Fatalf("expected u1 tripped until +45s, got %+v", snap[0])
	}
	if snap[1].Healthy {
		t.Fatalf("expected u2 tripped as well, got %+v", snap[1])
	}

	// ResetCircuitBreaker resets only u1
	if router.ResetCircuitBreaker("missing") {
		t.Fatalf("expected ResetCircuitBreaker(missing) to return false")
	}
	if !router.ResetCircuitBreaker("u1") {
		t.Fatalf("expected ResetCircuitBreaker(u1) to return true")
	}
	snap = router.HealthSnapshot()
	if !snap[0].Healthy || snap[0].ConsecutiveFailures != 0 || snap[0].LastError != "" || !snap[0].OpenUntil.IsZero() {
		t.Fatalf("expected u1 fully reset, got %+v", snap[0])
	}
	if snap[1].Healthy {
		t.Fatalf("expected u2 still tripped before ResetAllCircuitBreakers")
	}

	// ResetAllCircuitBreakers resets remaining u2
	router.ResetAllCircuitBreakers()
	snap = router.HealthSnapshot()
	if !snap[1].Healthy || snap[1].ConsecutiveFailures != 0 || !snap[1].OpenUntil.IsZero() {
		t.Fatalf("expected u2 fully reset after ResetAllCircuitBreakers, got %+v", snap[1])
	}

	// Verify Server delegation methods
	srv := NewServer()
	srv.ReloadConfig(cfg)
	srv.router.RecordFailure("u1", 10, "e1")
	srv.router.RecordFailure("u1", 10, "e2")
	if srv.HealthSnapshot()[0].Healthy {
		t.Fatalf("expected u1 tripped on Server")
	}
	if !srv.ResetCircuitBreaker("u1") {
		t.Fatalf("expected Server.ResetCircuitBreaker(u1) to return true")
	}
	if !srv.HealthSnapshot()[0].Healthy {
		t.Fatalf("expected u1 healthy after Server.ResetCircuitBreaker")
	}
	srv.router.RecordFailure("u2", 10, "e1")
	srv.router.RecordFailure("u2", 10, "e2")
	srv.ResetAllCircuitBreakers()
	if !srv.HealthSnapshot()[1].Healthy {
		t.Fatalf("expected u2 healthy after Server.ResetAllCircuitBreakers")
	}
}

func TestGatewayPreservesCacheAndReasoningTokens(t *testing.T) {
	t.Parallel()
	anthUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-ant-tok" || r.Header.Get("x-api-key") != "" || r.Header.Get("X-Anthropic-Auth") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "msg_cache_1",
			"type":        "message",
			"role":        "assistant",
			"model":       "claude-sonnet-4-5",
			"content":     []any{map[string]any{"type": "text", "text": "cached ok"}},
			"stop_reason": "end_turn",
			"usage": map[string]any{
				"input_tokens":                100,
				"output_tokens":               40,
				"cache_read_input_tokens":     300,
				"cache_creation_input_tokens": 50,
			},
		})
	}))
	defer anthUpstream.Close()

	chatUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      "chatcmpl_reason_1",
			"object":  "chat.completion",
			"model":   "o3-mini",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "42"}, "finish_reason": "stop"}},
			"usage": map[string]any{
				"prompt_tokens":     200,
				"completion_tokens": 120,
				"prompt_tokens_details": map[string]any{
					"cached_tokens": 80,
				},
				"completion_tokens_details": map[string]any{
					"reasoning_tokens": 90,
				},
			},
		})
	}))
	defer chatUpstream.Close()

	srv := NewServer()
	var mu sync.Mutex
	var logs []RequestLog
	srv.SetLogHook(func(l RequestLog) {
		mu.Lock()
		logs = append(logs, l)
		mu.Unlock()
	})

	cfg := appcfg.GatewayConfig{
		Enabled:           true,
		ListenAddr:        "127.0.0.1:0",
		DefaultTimeoutSec: 15,
		AgentModes: map[string]string{
			"claude": "routing",
			"openai": "routing",
		},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "anth_bearer",
				Name:         "Anthropic Bearer",
				Protocol:     appcfg.ProtocolAnthropicMessages,
				BaseURL:      anthUpstream.URL,
				APIKey:       "sk-ant-tok",
				DefaultModel: "claude-sonnet-4-5",
				Priority:     1,
				Enabled:      true,
				AgentScope:   "claude",
				ExtraHeaders: map[string]string{"X-Anthropic-Auth": "bearer"},
			},
			{
				ID:           "volc_chat",
				Name:         "Volc Chat",
				Protocol:     appcfg.ProtocolOpenAIChat,
				BaseURL:      chatUpstream.URL + "/api/v3",
				APIKey:       "sk-volc",
				DefaultModel: "o3-mini",
				Priority:     1,
				Enabled:      true,
				AgentScope:   "openai",
			},
		},
	}
	if err := srv.Start(cfg); err != nil {
		t.Fatalf("srv.Start failed: %v", err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	base := "http://" + srv.Addr()
	st1, _, _ := mustDoJSON(t, base+"/proxy/claude/v1/messages", nil, map[string]any{
		"model":      "claude-sonnet-4-5",
		"max_tokens": 64,
		"messages":   []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if st1 != http.StatusOK {
		t.Fatalf("anthropic bearer request expected 200, got %d", st1)
	}

	st2, _, _ := mustDoJSON(t, base+"/proxy/openai/v1/chat/completions", nil, map[string]any{
		"model":    "o3-mini",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if st2 != http.StatusOK {
		t.Fatalf("volc /api/v3 chat request expected 200, got %d", st2)
	}

	stats := srv.Stats()
	if stats.TotalCacheReadTokens != 380 {
		t.Fatalf("expected TotalCacheReadTokens=380 (300+80), got %d", stats.TotalCacheReadTokens)
	}
	if stats.TotalCacheWriteTokens != 50 {
		t.Fatalf("expected TotalCacheWriteTokens=50, got %d", stats.TotalCacheWriteTokens)
	}
	if stats.TotalReasoningTokens != 90 {
		t.Fatalf("expected TotalReasoningTokens=90, got %d", stats.TotalReasoningTokens)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(logs) != 2 {
		t.Fatalf("expected 2 request logs, got %d", len(logs))
	}
	if logs[0].CacheReadTokens != 300 || logs[0].CacheWriteTokens != 50 {
		t.Fatalf("anthropic log lost cache tokens: %+v", logs[0])
	}
	if logs[1].CacheReadTokens != 80 || logs[1].ReasoningTokens != 90 {
		t.Fatalf("openai chat log lost cache/reasoning tokens: %+v", logs[1])
	}
}
