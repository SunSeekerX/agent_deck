package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
)

func TestSmoothWeightedRoundRobinSamePriorityAndCrossPriorityFailover(t *testing.T) {
	t.Parallel()
	cfg := appcfg.GatewayConfig{
		EnableFailover: true,
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:       "u-heavy",
				Name:     "Heavy",
				Protocol: appcfg.ProtocolOpenAIChat,
				BaseURL:  "http://heavy.local",
				Priority: 1,
				Weight:   300,
				Enabled:  true,
			},
			{
				ID:       "u-light",
				Name:     "Light",
				Protocol: appcfg.ProtocolOpenAIChat,
				BaseURL:  "http://light.local",
				Priority: 1,
				Weight:   100,
				Enabled:  true,
			},
			{
				ID:       "u-backup",
				Name:     "Backup",
				Protocol: appcfg.ProtocolOpenAIChat,
				BaseURL:  "http://backup.local",
				Priority: 2,
				Weight:   500,
				Enabled:  true,
			},
		},
	}

	router := NewRouter(cfg)
	counts := map[string]int{}
	seq := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		_, cands := router.SelectCandidates("codex", appcfg.ProtocolOpenAIChat, "gpt-5")
		if len(cands) != 3 {
			t.Fatalf("expected 3 candidates, got %d", len(cands))
		}
		if cands[2].ID != "u-backup" {
			t.Fatalf("round %d: cross-priority backup must stay last, got %s", i, cands[2].ID)
		}
		counts[cands[0].ID]++
		seq = append(seq, cands[0].ID)
	}
	if counts["u-heavy"] != 6 || counts["u-light"] != 2 {
		t.Fatalf("expected 6:2 smooth weighted distribution, got heavy=%d light=%d seq=%v", counts["u-heavy"], counts["u-light"], seq)
	}
	// 确定性 SWRR 周期内不应出现连续 6 次 heavy，应平滑穿插 light
	wantCycle := []string{"u-heavy", "u-heavy", "u-light", "u-heavy"}
	for i, want := range wantCycle {
		if seq[i] != want {
			t.Fatalf("unexpected SWRR order at %d: want %s got %s (full=%v)", i, want, seq[i], seq)
		}
	}

	// 验证未显式设置 Weight（<=0）时默认按 100 权重 1:1 轮询
	defaultCfg := appcfg.GatewayConfig{
		EnableFailover: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "a", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "http://a.local", Priority: 1, Weight: 0, Enabled: true},
			{ID: "b", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "http://b.local", Priority: 1, Weight: 0, Enabled: true},
		},
	}
	r2 := NewRouter(defaultCfg)
	_, c1 := r2.SelectCandidates("codex", appcfg.ProtocolOpenAIChat, "gpt-5")
	_, c2 := r2.SelectCandidates("codex", appcfg.ProtocolOpenAIChat, "gpt-5")
	if c1[0].ID == c2[0].ID {
		t.Fatalf("expected default weight=100 upstreams to alternate, got %s then %s", c1[0].ID, c2[0].ID)
	}
}

func TestFailoverOn401_402_403AndSingleUpstreamPassthrough(t *testing.T) {
	t.Parallel()
	codes := []int{http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden}
	for _, failCode := range codes {
		var primaryHits atomic.Int32
		var backupHits atomic.Int32

		primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			primaryHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(failCode)
			_, _ = w.Write([]byte(`{"error":"upstream auth or quota rejected"}`))
		}))
		defer primary.Close()

		backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			backupHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok from backup"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`))
		}))
		defer backup.Close()

		srv := NewServer()
		srv.ReloadConfig(appcfg.GatewayConfig{
			EnableFailover: true,
			Upstreams: []appcfg.GatewayUpstream{
				{ID: "u1", Name: "Primary", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: primary.URL, APIKey: "sk-bad", Priority: 1, Enabled: true},
				{ID: "u2", Name: "Backup", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: backup.URL, APIKey: "sk-good", Priority: 2, Enabled: true},
			},
		})

		req := httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status %d failover: expected 200 from backup, got %d body=%s", failCode, rec.Code, rec.Body.String())
		}
		if primaryHits.Load() != 1 || backupHits.Load() != 1 {
			t.Fatalf("status %d failover: expected primary=1 backup=1, got %d/%d", failCode, primaryHits.Load(), backupHits.Load())
		}
		if srv.Stats().FailoverCount != 1 {
			t.Fatalf("status %d failover: expected failoverCount=1, got %d", failCode, srv.Stats().FailoverCount)
		}

		// 单上游（无备选）时应原样透传 401/402/403
		singleSrv := NewServer()
		singleSrv.ReloadConfig(appcfg.GatewayConfig{
			EnableFailover: true,
			Upstreams: []appcfg.GatewayUpstream{
				{ID: "only", Name: "Only", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: primary.URL, APIKey: "sk-bad", Priority: 1, Enabled: true},
			},
		})
		req2 := httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`))
		rec2 := httptest.NewRecorder()
		singleSrv.Handler().ServeHTTP(rec2, req2)
		if rec2.Code != failCode {
			t.Fatalf("single upstream status %d: expected passthrough %d, got %d", failCode, failCode, rec2.Code)
		}
	}
}

func TestRetryAfterSecondsHTTPDateAndCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	if got := parseRetryAfter("45", now); got != 45*time.Second {
		t.Fatalf("expected 45s, got %v", got)
	}
	if got := parseRetryAfter("99999", now); got != 10*time.Minute {
		t.Fatalf("expected 10m cap, got %v", got)
	}
	httpDate := now.Add(90 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(httpDate, now); got != 90*time.Second {
		t.Fatalf("expected 90s from HTTP-Date, got %v", got)
	}
	farDate := now.Add(2 * time.Hour).Format(http.TimeFormat)
	if got := parseRetryAfter(farDate, now); got != 10*time.Minute {
		t.Fatalf("expected 10m cap for far HTTP-Date, got %v", got)
	}
	if got := parseRetryAfter("-10", now); got != 0 {
		t.Fatalf("expected 0 for negative seconds, got %v", got)
	}

	var primaryHits atomic.Int32
	var backupHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limited"}`))
	}))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"backup"},"finish_reason":"stop"}]}`))
	}))
	defer backup.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		EnableFailover:   true,
		BreakerThreshold: 5, // 验证单次 Retry-After 即可按动态时长熔断，无需等到 5 次
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u-primary", Name: "Primary", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: primary.URL, Priority: 1, Enabled: true},
			{ID: "u-backup", Name: "Backup", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: backup.URL, Priority: 2, Enabled: true},
		},
	})

	body := `{"model":"gpt-5","messages":[{"role":"user","content":"ping"}]}`
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/chat/completions", bytes.NewBufferString(body)))
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request failed: %d %s", rec1.Code, rec1.Body.String())
	}

	// 检查熔断状态已按 Retry-After 动态打开
	health := srv.HealthSnapshot()
	if len(health) < 1 || health[0].Healthy || time.Until(health[0].OpenUntil) < 90*time.Second {
		t.Fatalf("expected primary cooled down by Retry-After (~120s), got %+v", health)
	}

	// 第二次请求应直接跳过冷却中的 Primary
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/chat/completions", bytes.NewBufferString(body)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second request failed: %d", rec2.Code)
	}
	if primaryHits.Load() != 1 || backupHits.Load() != 2 {
		t.Fatalf("expected primary skipped on second request (1/2), got %d/%d", primaryHits.Load(), backupHits.Load())
	}
}

func TestCORS_GeminiModels_And_EmbeddingsEndpoints(t *testing.T) {
	t.Parallel()
	geminiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1beta/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro","displayName":"Gemini 2.5 Pro"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer geminiUpstream.Close()

	embedUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "text-embedding-3-small") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"text-embedding-3-small","usage":{"prompt_tokens":4,"total_tokens":4}}`))
	}))
	defer embedUpstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		EnableFailover: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u-gem", Name: "Gemini", Protocol: appcfg.ProtocolGemini, BaseURL: geminiUpstream.URL, APIKey: "gem-key", Models: []string{"gemini-2.5-pro"}, Priority: 1, Enabled: true},
			{ID: "u-oai", Name: "OpenAI", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: embedUpstream.URL, APIKey: "sk-oai", Models: []string{"text-embedding-3-small"}, Priority: 2, Enabled: true},
		},
	})

	// 1. CORS OPTIONS 预检
	optReq := httptest.NewRequest(http.MethodOptions, "/v1/chat/completions", nil)
	optReq.Header.Set("Origin", "http://localhost:5173")
	optRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for OPTIONS, got %d", optRec.Code)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("expected echoed localhost origin, got %q", got)
	}
	if !strings.Contains(optRec.Header().Get("Access-Control-Allow-Methods"), "OPTIONS") {
		t.Fatalf("missing CORS methods header: %q", optRec.Header().Get("Access-Control-Allow-Methods"))
	}

	// 2. GET /v1beta/models 转发到健康 Gemini 上游
	gmRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(gmRec, httptest.NewRequest(http.MethodGet, "/v1beta/models", nil))
	if gmRec.Code != http.StatusOK || !strings.Contains(gmRec.Body.String(), "models/gemini-2.5-pro") {
		t.Fatalf("unexpected /v1beta/models response: %d %s", gmRec.Code, gmRec.Body.String())
	}

	// 2b. 无 Gemini 上游时回退到本地聚合模型清单
	aggSrv := NewServer()
	aggSrv.ReloadConfig(appcfg.GatewayConfig{
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u-oai", Name: "OpenAI", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: embedUpstream.URL, Models: []string{"gpt-5"}, Priority: 1, Enabled: true},
		},
	})
	gmFallback := httptest.NewRecorder()
	aggSrv.Handler().ServeHTTP(gmFallback, httptest.NewRequest(http.MethodGet, "/v1beta/models", nil))
	if gmFallback.Code != http.StatusOK || !strings.Contains(gmFallback.Body.String(), "models/gpt-5") {
		t.Fatalf("expected aggregated fallback /v1beta/models, got %d %s", gmFallback.Code, gmFallback.Body.String())
	}

	// 3. POST /v1/embeddings 透明转发
	embReq := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewBufferString(`{"model":"text-embedding-3-small","input":"hello world"}`))
	embRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(embRec, embReq)
	if embRec.Code != http.StatusOK || !strings.Contains(embRec.Body.String(), `"object":"embedding"`) {
		t.Fatalf("unexpected /v1/embeddings response: %d %s", embRec.Code, embRec.Body.String())
	}
}

func TestLogBodiesRedactionCapAndClear(t *testing.T) {
	t.Parallel()
	largePadding := strings.Repeat("A", 40*1024)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"id":            "chatcmpl-redact",
			"object":        "chat.completion",
			"authorization": "Bearer resp_secret_token_999",
			"cookie":        "session_id=top_secret_cookie",
			"choices": []map[string]any{
				{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": "leaked sk-ant-secretvalue123456 " + largePadding},
					"finish_reason": "stop",
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer upstream.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		LogBodies: false,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Primary", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: upstream.URL, Priority: 1, Enabled: true},
		},
	})

	// 关闭 LogBodies 时不应抓取任何请求体
	reqPayload := `{"model":"gpt-5","api_key":"my_secret_api_key","messages":[{"role":"user","content":"Bearer my_bearer_tok sk-proj-secretkey987654"}]}`
	recOff := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOff, httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/chat/completions", bytes.NewBufferString(reqPayload)))
	if len(srv.RecentCapturedBodies()) != 0 {
		t.Fatalf("expected 0 captured bodies when LogBodies=false, got %d", len(srv.RecentCapturedBodies()))
	}

	// 开启 LogBodies 后应抓取、自动脱敏并按 32KB 截断
	srv.ReloadConfig(appcfg.GatewayConfig{
		LogBodies: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Primary", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: upstream.URL, Priority: 1, Enabled: true},
		},
	})
	recOn := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOn, httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/chat/completions", bytes.NewBufferString(reqPayload)))
	if recOn.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recOn.Code)
	}
	caps := srv.RecentCapturedBodies()
	if len(caps) != 1 {
		t.Fatalf("expected 1 captured body, got %d", len(caps))
	}
	got := caps[0]
	if !got.Truncated {
		t.Fatalf("expected Truncated=true for >32KB response body")
	}
	if len(got.ResponseBody) > maxCapturedBodyBytes+64 {
		t.Fatalf("expected response body capped at ~32KB, got %d", len(got.ResponseBody))
	}
	for _, secret := range []string{"my_secret_api_key", "my_bearer_tok", "sk-proj-secretkey987654", "resp_secret_token_999", "top_secret_cookie", "sk-ant-secretvalue123456"} {
		if strings.Contains(got.RequestBody, secret) || strings.Contains(got.ResponseBody, secret) {
			t.Fatalf("secret %q leaked into captured body: req=%q resp_prefix=%q", secret, got.RequestBody, got.ResponseBody[:min(len(got.ResponseBody), 200)])
		}
	}
	if !strings.Contains(got.RequestBody, "[REDACTED]") || !strings.Contains(got.ResponseBody, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] markers in captured bodies")
	}

	// 验证环形缓冲上限 50 条
	smallUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[]}`))
	}))
	defer smallUpstream.Close()
	srv.ReloadConfig(appcfg.GatewayConfig{
		LogBodies: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Primary", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: smallUpstream.URL, Priority: 1, Enabled: true},
		},
	})
	for i := 0; i < 55; i++ {
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-5","messages":[]}`)))
	}
	if n := len(srv.RecentCapturedBodies()); n != 50 {
		t.Fatalf("expected ring buffer cap 50, got %d", n)
	}
	srv.ClearCapturedBodies()
	if n := len(srv.RecentCapturedBodies()); n != 0 {
		t.Fatalf("expected 0 captured bodies after ClearCapturedBodies, got %d", n)
	}
}

func TestExplicitOAuthPoolDefaultOffAndRotation(t *testing.T) {
	t.Parallel()
	var regularHits atomic.Int32
	var acc1Hits atomic.Int32
	var acc2Hits atomic.Int32
	var providerCalls atomic.Int32

	regular := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		regularHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_reg","type":"message","role":"assistant","content":[{"type":"text","text":"regular"}],"usage":{"input_tokens":2,"output_tokens":2}}`))
	}))
	defer regular.Close()

	poolSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch auth {
		case "Bearer oauth-tok-1":
			acc1Hits.Add(1)
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limited on acc1"}`))
		case "Bearer oauth-tok-2":
			acc2Hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_pool2","type":"message","role":"assistant","content":[{"type":"text","text":"from oauth acc2"}],"usage":{"input_tokens":3,"output_tokens":4}}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unexpected auth header"}`))
		}
	}))
	defer poolSrv.Close()

	srv := NewServer()
	srv.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		providerCalls.Add(1)
		if strings.EqualFold(baseAgentID(agentID), "claude") {
			return []OAuthPoolCredential{
				{
					AccountID:  "acc-1",
					Label:      "alice@example.com",
					AgentID:    "claude",
					BaseURL:    poolSrv.URL,
					Protocol:   appcfg.ProtocolAnthropicMessages,
					AuthHeader: "Authorization",
					Token:      "oauth-tok-1",
				},
				{
					AccountID:  "acc-2",
					Label:      "bob@example.com",
					AgentID:    "claude",
					BaseURL:    poolSrv.URL,
					Protocol:   appcfg.ProtocolAnthropicMessages,
					AuthHeader: "Authorization",
					Token:      "oauth-tok-2",
				},
			}
		}
		return nil
	})

	// 1. 默认严格关闭：OAuthPoolEnabled=false 时不调用 provider，直走常规上游
	srv.ReloadConfig(appcfg.GatewayConfig{
		EnableFailover:   true,
		OAuthPoolEnabled: false,
		OAuthPoolAgents:  []string{"claude"},
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u-reg", Name: "Regular", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: regular.URL, APIKey: "sk-reg", Priority: 1, Enabled: true},
		},
	})
	body := `{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	recOff := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOff, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages", bytes.NewBufferString(body)))
	if recOff.Code != http.StatusOK || regularHits.Load() != 1 || providerCalls.Load() != 0 {
		t.Fatalf("expected OAuth pool disabled by default: code=%d regHits=%d providerCalls=%d", recOff.Code, regularHits.Load(), providerCalls.Load())
	}

	// 2. 显式开启且仅启用 claude：未勾选的 codex 不走账号池
	srv.ReloadConfig(appcfg.GatewayConfig{
		EnableFailover:   true,
		OAuthPoolEnabled: true,
		OAuthPoolAgents:  []string{"claude"},
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u-reg", Name: "Regular", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: regular.URL, APIKey: "sk-reg", Priority: 1, Enabled: true},
		},
	})
	recOther := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOther, httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/messages", bytes.NewBufferString(body)))
	if recOther.Code != http.StatusOK || regularHits.Load() != 2 || providerCalls.Load() != 0 {
		t.Fatalf("expected non-opted-in agent to bypass OAuth pool: code=%d regHits=%d providerCalls=%d", recOther.Code, regularHits.Load(), providerCalls.Load())
	}

	// 3. 命中 claude：首请求 acc-1 遇 429 自动冷却并无缝切到 acc-2；次请求直接命中 acc-2 不再打 acc-1
	recPool1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recPool1, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages", bytes.NewBufferString(body)))
	if recPool1.Code != http.StatusOK || !strings.Contains(recPool1.Body.String(), "from oauth acc2") {
		t.Fatalf("expected rotation to acc-2, got %d %s", recPool1.Code, recPool1.Body.String())
	}
	if acc1Hits.Load() != 1 || acc2Hits.Load() != 1 {
		t.Fatalf("expected acc1=1 acc2=1 after rotation, got %d/%d", acc1Hits.Load(), acc2Hits.Load())
	}

	recPool2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recPool2, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages", bytes.NewBufferString(body)))
	if recPool2.Code != http.StatusOK || acc1Hits.Load() != 1 || acc2Hits.Load() != 2 {
		t.Fatalf("expected cooled-down acc-1 skipped on 2nd request (1/2), got code=%d acc1=%d acc2=%d", recPool2.Code, acc1Hits.Load(), acc2Hits.Load())
	}

	// 4. 验证 401/402/403 同样触发 OAuth 账号池无缝轮转
	for _, code := range []int{http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden} {
		var badHits atomic.Int32
		var okHits atomic.Int32
		rotSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "Bearer expired-tok" {
				badHits.Add(1)
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"error":"quota or auth failed"}`))
				return
			}
			okHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_ok","type":"message","role":"assistant","content":[{"type":"text","text":"rotated"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
		}))
		defer rotSrv.Close()

		s2 := NewServer()
		s2.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
			return []OAuthPoolCredential{
				{AccountID: "bad-acc", Label: "bad", AgentID: "claude", BaseURL: rotSrv.URL, Protocol: appcfg.ProtocolAnthropicMessages, AuthHeader: "Authorization", Token: "expired-tok"},
				{AccountID: "good-acc", Label: "good", AgentID: "claude", BaseURL: rotSrv.URL, Protocol: appcfg.ProtocolAnthropicMessages, AuthHeader: "Authorization", Token: "valid-tok"},
			}
		})
		s2.ReloadConfig(appcfg.GatewayConfig{
			EnableFailover:   true,
			OAuthPoolEnabled: true,
			OAuthPoolAgents:  []string{"claude"},
		})
		rec := httptest.NewRecorder()
		s2.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages", bytes.NewBufferString(body)))
		if rec.Code != http.StatusOK || badHits.Load() != 1 || okHits.Load() != 1 {
			t.Fatalf("status %d OAuth rotation failed: code=%d bad=%d ok=%d", code, rec.Code, badHits.Load(), okHits.Load())
		}
	}
}

func TestOpenCodeOAuthPoolStrictProviderRoutingAndNoCredentialLeak(t *testing.T) {
	t.Parallel()
	var openaiHits atomic.Int32
	var anthropicHits atomic.Int32
	var fallbackHits atomic.Int32

	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		openaiHits.Add(1)
		if r.URL.Path != "/v1/responses" {
			t.Errorf("openai upstream unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer oai-tok-1" {
			t.Errorf("openai upstream leaked or wrong Authorization header: %q", got)
		}
		if got := r.Header.Get("x-api-key"); got != "" {
			t.Errorf("openai upstream must not receive x-api-key: %q", got)
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "claude-") {
			t.Errorf("openai upstream must not receive claude model request: %s", string(raw))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_oai","object":"response","status":"completed","model":"gpt-5.4","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"from-openai-pool"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`))
	}))
	defer openaiSrv.Close()

	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anthropicHits.Add(1)
		if r.URL.Path != "/v1/messages" {
			t.Errorf("anthropic upstream unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "sk-ant-key-1" {
			t.Errorf("anthropic upstream wrong x-api-key: %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("anthropic api-key upstream must not receive Authorization header: %q", got)
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "gpt-") {
			t.Errorf("anthropic upstream must not receive gpt model request: %s", string(raw))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_ant","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"from-anthropic-pool"}],"stop_reason":"end_turn","usage":{"input_tokens":11,"output_tokens":6}}`))
	}))
	defer anthropicSrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl_fb","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"from-regular-fallback"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":3}}`))
	}))
	defer fallbackSrv.Close()

	srv := NewServer()
	srv.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		if !strings.EqualFold(baseAgentID(agentID), "opencode") {
			return nil
		}
		return []OAuthPoolCredential{
			{
				AccountID:  "oc-1:anthropic",
				Label:      "OpenCode (Anthropic)",
				AgentID:    "opencode",
				Provider:   "anthropic",
				BaseURL:    anthropicSrv.URL,
				Protocol:   appcfg.ProtocolAnthropicMessages,
				AuthHeader: "x-api-key",
				Token:      "sk-ant-key-1",
			},
			{
				AccountID:  "oc-1:openai",
				Label:      "OpenCode (OpenAI)",
				AgentID:    "opencode",
				Provider:   "openai",
				BaseURL:    openaiSrv.URL,
				Protocol:   appcfg.ProtocolOpenAIResponses,
				AuthHeader: "Authorization",
				Token:      "oai-tok-1",
			},
		}
	})
	srv.ReloadConfig(appcfg.GatewayConfig{
		EnableFailover:   true,
		OAuthPoolEnabled: true,
		OAuthPoolAgents:  []string{"opencode"},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:       "u-fallback",
				Name:     "Regular Fallback",
				Protocol: appcfg.ProtocolOpenAIChat,
				BaseURL:  fallbackSrv.URL,
				APIKey:   "sk-fb",
				Priority: 1,
				Enabled:  true,
			},
		},
	})

	// 1. claude-sonnet-4-5 via OpenAI Chat endpoint routes exclusively to Anthropic pool credential.
	recClaude := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recClaude, httptest.NewRequest(http.MethodPost, "/proxy/opencode/v1/chat/completions",
		bytes.NewBufferString(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)))
	if recClaude.Code != http.StatusOK || !strings.Contains(recClaude.Body.String(), "from-anthropic-pool") {
		t.Fatalf("expected claude model routed to anthropic pool, got %d %s", recClaude.Code, recClaude.Body.String())
	}
	if anthropicHits.Load() != 1 || openaiHits.Load() != 0 || fallbackHits.Load() != 0 {
		t.Fatalf("unexpected hit counts after claude request: ant=%d oai=%d fb=%d", anthropicHits.Load(), openaiHits.Load(), fallbackHits.Load())
	}

	// 2. gpt-5.4 via OpenAI Chat endpoint routes exclusively to OpenAI pool credential.
	recGPT := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGPT, httptest.NewRequest(http.MethodPost, "/proxy/opencode/v1/chat/completions",
		bytes.NewBufferString(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`)))
	if recGPT.Code != http.StatusOK || !strings.Contains(recGPT.Body.String(), "from-openai-pool") {
		t.Fatalf("expected gpt model routed to openai pool, got %d %s", recGPT.Code, recGPT.Body.String())
	}
	if anthropicHits.Load() != 1 || openaiHits.Load() != 1 || fallbackHits.Load() != 0 {
		t.Fatalf("unexpected hit counts after gpt request: ant=%d oai=%d fb=%d", anthropicHits.Load(), openaiHits.Load(), fallbackHits.Load())
	}

	// 3. Unknown model on Anthropic /v1/messages endpoint matches Anthropic by inbound protocol without leaking to OpenAI.
	recAnthProto := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAnthProto, httptest.NewRequest(http.MethodPost, "/proxy/opencode/v1/messages",
		bytes.NewBufferString(`{"model":"custom-alias","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)))
	if recAnthProto.Code != http.StatusOK || anthropicHits.Load() != 2 || openaiHits.Load() != 1 {
		t.Fatalf("expected /v1/messages custom alias to hit anthropic only: code=%d ant=%d oai=%d", recAnthProto.Code, anthropicHits.Load(), openaiHits.Load())
	}

	// 4. Unsupported vendor model (gemini-2.5-pro) skips OAuth pool and falls back to regular upstream.
	recGem := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGem, httptest.NewRequest(http.MethodPost, "/proxy/opencode/v1/chat/completions",
		bytes.NewBufferString(`{"model":"gemini-2.5-pro","messages":[{"role":"user","content":"hi"}]}`)))
	if recGem.Code != http.StatusOK || !strings.Contains(recGem.Body.String(), "from-regular-fallback") {
		t.Fatalf("expected gemini model to skip opencode OAuth pool and use fallback, got %d %s", recGem.Code, recGem.Body.String())
	}
	if anthropicHits.Load() != 2 || openaiHits.Load() != 1 || fallbackHits.Load() != 1 {
		t.Fatalf("unexpected hit counts after unsupported vendor request: ant=%d oai=%d fb=%d", anthropicHits.Load(), openaiHits.Load(), fallbackHits.Load())
	}

	// 5. Pool with only OpenAI credential must refuse claude-* request rather than leaking OpenAI token.
	srvOnlyOAI := NewServer()
	srvOnlyOAI.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		return []OAuthPoolCredential{
			{
				AccountID:  "oc-only:openai",
				AgentID:    "opencode",
				Provider:   "openai",
				BaseURL:    openaiSrv.URL,
				Protocol:   appcfg.ProtocolOpenAIResponses,
				AuthHeader: "Authorization",
				Token:      "oai-tok-1",
			},
		}
	})
	srvOnlyOAI.ReloadConfig(appcfg.GatewayConfig{
		OAuthPoolEnabled: true,
		OAuthPoolAgents:  []string{"opencode"},
	})
	recMismatch := httptest.NewRecorder()
	srvOnlyOAI.Handler().ServeHTTP(recMismatch, httptest.NewRequest(http.MethodPost, "/proxy/opencode/v1/messages",
		bytes.NewBufferString(`{"model":"claude-sonnet-4-5","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)))
	if recMismatch.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when pool only has openai for claude request, got %d body=%s", recMismatch.Code, recMismatch.Body.String())
	}
	if openaiHits.Load() != 1 {
		t.Fatalf("openai upstream must not be called for claude request, hits=%d", openaiHits.Load())
	}

	// 6. Credentials with mismatched provider/host/protocol must be rejected by selector guard.
	srvBad := NewServer()
	srvBad.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		return []OAuthPoolCredential{
			{
				AccountID:  "bad-host-mismatch",
				AgentID:    "opencode",
				Provider:   "anthropic",
				BaseURL:    "https://api.openai.com/v1",
				Protocol:   appcfg.ProtocolAnthropicMessages,
				AuthHeader: "Authorization",
				Token:      "ant-tok",
			},
			{
				AccountID:  "bad-unknown-vendor",
				AgentID:    "opencode",
				Provider:   "openrouter",
				BaseURL:    "https://api.openai.com/v1",
				Protocol:   appcfg.ProtocolOpenAIResponses,
				AuthHeader: "Authorization",
				Token:      "or-tok",
			},
		}
	})
	badCfg := appcfg.GatewayConfig{OAuthPoolEnabled: true, OAuthPoolAgents: []string{"opencode"}}
	if cands := srvBad.selectOAuthPoolCandidatesForRequest(badCfg, "opencode", appcfg.ProtocolAnthropicMessages, "claude-sonnet-4-5"); len(cands) != 0 {
		t.Fatalf("expected mismatched credentials rejected, got %+v", cands)
	}
}

func TestKiroOAuthPoolEndToEndEventStreamEndpoint(t *testing.T) {
	t.Parallel()
	var gotPath, gotAuth, gotAccept, gotOptOut string
	var gotBody string

	kiroUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotOptOut = r.Header.Get("x-amzn-codewhisperer-optout")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)

		encoded, err := kiro.New().EncodeResponse(&ir.CanonicalResponse{
			ID:         "kiro_resp_1",
			Model:      "claude-sonnet-4-5",
			Role:       "assistant",
			StopReason: "end_turn",
			Blocks: []ir.ContentBlock{
				{Kind: ir.BlockText, Text: "hello from kiro eventstream"},
			},
			Usage: ir.Usage{InputTokens: 18, OutputTokens: 9},
		}, "claude-sonnet-4-5")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(encoded)
	}))
	defer kiroUpstream.Close()

	srv := NewServer()
	srv.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		if !strings.EqualFold(baseAgentID(agentID), "kiro") {
			return nil
		}
		return []OAuthPoolCredential{
			{
				AccountID:  "kiro-acc-1",
				Label:      "Kiro BuilderId",
				AgentID:    "kiro",
				Provider:   "kiro",
				BaseURL:    kiroUpstream.URL,
				Protocol:   appcfg.ProtocolKiroEventStream,
				AuthHeader: "Authorization",
				Token:      "kiro-oauth-secret",
			},
		}
	})
	srv.ReloadConfig(appcfg.GatewayConfig{
		EnableFailover:   true,
		OAuthPoolEnabled: true,
		OAuthPoolAgents:  []string{"kiro"},
	})

	req := httptest.NewRequest(http.MethodPost, "/proxy/kiro/v1/messages",
		bytes.NewBufferString(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"ping kiro"}]}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("kiro OAuth pool request failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotPath != "/generateAssistantResponse" {
		t.Fatalf("expected Kiro request path /generateAssistantResponse, got %q", gotPath)
	}
	if gotAuth != "Bearer kiro-oauth-secret" || gotAccept != kiro.EventStreamContentType || gotOptOut != "true" {
		t.Fatalf("unexpected Kiro upstream headers: auth=%q accept=%q optout=%q", gotAuth, gotAccept, gotOptOut)
	}
	if !strings.Contains(gotBody, `"conversationState"`) {
		t.Fatalf("expected Kiro conversationState payload, got %s", gotBody)
	}
	if !strings.Contains(rec.Body.String(), "hello from kiro eventstream") {
		t.Fatalf("expected translated Kiro response content, got %s", rec.Body.String())
	}

	// Guard: a misconfigured Kiro credential with ProtocolOpenAIChat must be rejected.
	srvBadKiro := NewServer()
	srvBadKiro.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		return []OAuthPoolCredential{
			{
				AccountID:  "kiro-bad",
				AgentID:    "kiro",
				Provider:   "kiro",
				BaseURL:    kiroUpstream.URL,
				Protocol:   appcfg.ProtocolOpenAIChat,
				AuthHeader: "Authorization",
				Token:      "kiro-oauth-secret",
			},
		}
	})
	kiroCfg := appcfg.GatewayConfig{OAuthPoolEnabled: true, OAuthPoolAgents: []string{"kiro"}}
	if cands := srvBadKiro.selectOAuthPoolCandidatesForRequest(kiroCfg, "kiro", appcfg.ProtocolAnthropicMessages, "claude-sonnet-4-5"); len(cands) != 0 {
		t.Fatalf("expected Kiro credential with wrong openai_chat protocol to be rejected, got %+v", cands)
	}
}

func TestGeminiAndAntigravityOAuthPoolCredentialsRejected(t *testing.T) {
	t.Parallel()
	var regularHits atomic.Int32
	regularSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		regularHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"regular-gemini"}]},"finishReason":"STOP"}]}`))
	}))
	defer regularSrv.Close()

	srv := NewServer()
	srv.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		return []OAuthPoolCredential{
			{
				AccountID:  "legacy-gem",
				AgentID:    agentID,
				BaseURL:    "https://generativelanguage.googleapis.com",
				Protocol:   appcfg.ProtocolGemini,
				AuthHeader: "Authorization",
				Token:      "ya29.code-assist-only",
			},
		}
	})
	cfg := appcfg.GatewayConfig{
		EnableFailover:   true,
		OAuthPoolEnabled: true,
		OAuthPoolAgents:  []string{"gemini", "antigravity"},
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:       "u-gem-regular",
				Name:     "Regular Gemini API",
				Protocol: appcfg.ProtocolGemini,
				BaseURL:  regularSrv.URL,
				APIKey:   "AIza-regular",
				Priority: 1,
				Enabled:  true,
			},
		},
	}
	srv.ReloadConfig(cfg)

	for _, ag := range []string{"gemini", "antigravity"} {
		if cands := srv.selectOAuthPoolCandidatesForRequest(cfg, ag, appcfg.ProtocolGemini, "gemini-2.5-pro"); len(cands) != 0 {
			t.Fatalf("expected %s native OAuth cred rejected from public Gemini pool, got %+v", ag, cands)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
			"/proxy/"+ag+"/v1beta/models/gemini-2.5-pro:generateContent",
			bytes.NewBufferString(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "regular-gemini") {
			t.Fatalf("expected %s to safely fall back to regular upstream, got %d %s", ag, rec.Code, rec.Body.String())
		}
	}
	if regularHits.Load() != 2 {
		t.Fatalf("expected 2 fallback hits on regular Gemini upstream, got %d", regularHits.Load())
	}
}

func TestOpenCodeChatGPTOAuthCodexEndpointAcceptedByPool(t *testing.T) {
	t.Parallel()
	srv := NewServer()
	srv.SetOAuthPoolProvider(func(agentID string) []OAuthPoolCredential {
		if !strings.EqualFold(baseAgentID(agentID), "opencode") {
			return nil
		}
		return []OAuthPoolCredential{
			{
				AccountID:  "oc-chatgpt-oauth:openai",
				Label:      "OpenCode ChatGPT OAuth (OpenAI)",
				AgentID:    "opencode",
				Provider:   "openai",
				BaseURL:    "https://chatgpt.com/backend-api/codex",
				Protocol:   appcfg.ProtocolOpenAIResponses,
				AuthHeader: "Authorization",
				Token:      "chatgpt-oauth-tok",
			},
			{
				AccountID:  "oc-api-key:openai",
				Label:      "OpenCode API Key (OpenAI)",
				AgentID:    "opencode",
				Provider:   "openai",
				BaseURL:    "https://api.openai.com/v1",
				Protocol:   appcfg.ProtocolOpenAIResponses,
				AuthHeader: "Authorization",
				Token:      "sk-openai-api",
			},
		}
	})
	cfg := appcfg.GatewayConfig{
		EnableFailover:   true,
		OAuthPoolEnabled: true,
		OAuthPoolAgents:  []string{"opencode"},
	}

	cands := srv.selectOAuthPoolCandidatesForRequest(cfg, "opencode", appcfg.ProtocolOpenAIChat, "gpt-5.4")
	if len(cands) != 2 {
		t.Fatalf("expected both chatgpt.com/backend-api/codex OAuth and api.openai.com/v1 API key accepted, got %d: %+v", len(cands), cands)
	}
	if cands[0].BaseURL != "https://chatgpt.com/backend-api/codex" || cands[0].Protocol != appcfg.ProtocolOpenAIResponses || cands[0].AuthHeader != "Authorization" {
		t.Fatalf("unexpected ChatGPT OAuth candidate: %+v", cands[0])
	}
	if cands[1].BaseURL != "https://api.openai.com/v1" || cands[1].Protocol != appcfg.ProtocolOpenAIResponses || cands[1].AuthHeader != "Authorization" {
		t.Fatalf("unexpected OpenAI API key candidate: %+v", cands[1])
	}

	// Ensure strict provider isolation still blocks non-OpenAI models.
	if claudeCands := srv.selectOAuthPoolCandidatesForRequest(cfg, "opencode", appcfg.ProtocolAnthropicMessages, "claude-sonnet-4-5"); len(claudeCands) != 0 {
		t.Fatalf("expected OpenCode OpenAI credentials rejected for claude model, got %+v", claudeCands)
	}
}
