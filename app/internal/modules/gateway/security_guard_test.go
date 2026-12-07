package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
)

func TestGatewayNonLoopbackRequiresAuth(t *testing.T) {
	srv := NewServer()
	err := srv.Start(appcfg.GatewayConfig{
		Enabled:     true,
		ListenAddr:  "0.0.0.0:0",
		RequireAuth: false,
	})
	if err == nil {
		_ = srv.Stop(context.Background())
		t.Fatal("expected Start on 0.0.0.0 without RequireAuth to fail-closed")
	}

	err2 := srv.Start(appcfg.GatewayConfig{
		Enabled:     true,
		ListenAddr:  "0.0.0.0:0",
		RequireAuth: true,
		AuthToken:   "",
	})
	if err2 == nil {
		_ = srv.Stop(context.Background())
		t.Fatal("expected Start on 0.0.0.0 with empty AuthToken to fail-closed")
	}
}

func TestGatewayBlocksUntrustedOriginAndDNSRebinding(t *testing.T) {
	srv := NewServer()
	cfg := appcfg.GatewayConfig{
		Enabled:        true,
		ListenAddr:     "127.0.0.1:0",
		AllowedOrigins: []string{"https://trusted.local.dev"},
	}
	if err := srv.Start(cfg); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}()

	base := "http://" + srv.Addr()
	client := &http.Client{Timeout: 3 * time.Second}

	// 1. Untrusted browser Origin must be rejected (403) without wildcard CORS
	reqEvilOrigin, _ := http.NewRequest(http.MethodGet, base+"/v1/models", nil)
	reqEvilOrigin.Header.Set("Origin", "https://malicious.example.com")
	resp, err := client.Do(reqEvilOrigin)
	if err != nil {
		t.Fatalf("evil origin request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted Origin, got %d", resp.StatusCode)
	}
	if aca := resp.Header.Get("Access-Control-Allow-Origin"); aca == "*" {
		t.Fatalf("wildcard Access-Control-Allow-Origin must not be emitted")
	}

	// 2. DNS Rebinding via non-loopback Host header must be rejected (403)
	reqRebind, _ := http.NewRequest(http.MethodGet, base+"/health", nil)
	reqRebind.Host = "rebind.attacker.invalid:18787"
	resp2, err := client.Do(reqRebind)
	if err != nil {
		t.Fatalf("rebind request failed: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for DNS rebinding Host header, got %d", resp2.StatusCode)
	}

	// 3. Explicit allowlisted Origin works
	reqAllowed, _ := http.NewRequest(http.MethodOptions, base+"/v1/models", nil)
	reqAllowed.Header.Set("Origin", "https://trusted.local.dev")
	resp3, err := client.Do(reqAllowed)
	if err != nil {
		t.Fatalf("allowed origin request failed: %v", err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusNoContent || resp3.Header.Get("Access-Control-Allow-Origin") != "https://trusted.local.dev" {
		t.Fatalf("expected allowlisted origin accepted, got status=%d acao=%q", resp3.StatusCode, resp3.Header.Get("Access-Control-Allow-Origin"))
	}
}

func TestGatewayLoopGuardWarnAndBlockModes(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      "msg_1",
			"type":    "message",
			"role":    "assistant",
			"model":   "claude-sonnet-4-6",
			"content": []any{map[string]any{"type": "text", "text": "ok"}},
			"usage":   map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	defer up.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:          true,
		LoopGuardEnabled: true,
		LoopMaxRepeats:   3,
		LoopMaxRPM:       100,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Official", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: up.URL, APIKey: "sk-up", Priority: 1, Enabled: true},
		},
	})

	body := `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"same loop prompt"}]}`
	for i := 1; i <= 2; i++ {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages", bytes.NewBufferString(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d", i, rec.Code)
		}
	}
	// 3rd identical request hits LoopMaxRepeats=3 and blocks with 429
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages", bytes.NewBufferString(body)))
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd identical loop request, got %d: %s", rec3.Code, rec3.Body.String())
	}
	alerts := srv.RecentSecurityAlerts(10)
	if len(alerts) == 0 || alerts[0].Kind != "loop_repeat" {
		t.Fatalf("expected loop_repeat alert recorded, got %+v", alerts)
	}
}

func TestGatewayModelDowngradeDetection(t *testing.T) {
	if !IsModelDowngrade("claude-opus-4-6", "claude-haiku-3-5-20241022") {
		t.Fatal("expected opus -> haiku detected as model downgrade")
	}
	if !IsModelDowngrade("gpt-5.4", "gpt-4o-mini") {
		t.Fatal("expected gpt-5.4 -> gpt-4o-mini detected as model downgrade")
	}
	if !IsModelDowngrade("claude-sonnet-4-6", "deepseek-chat") {
		t.Fatal("expected claude -> deepseek detected as model downgrade")
	}
	if IsModelDowngrade("claude-sonnet-4-6", "claude-sonnet-4-6-20260501") {
		t.Fatal("snapshot date suffix must NOT trigger false model downgrade")
	}
	if IsModelDowngrade("gpt-5.4", "openai/gpt-5.4-codex") {
		t.Fatal("vendor prefix + variant suffix must NOT trigger false model downgrade")
	}

	// End-to-end check: upstream claims haiku when opus was requested
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      "msg_d",
			"type":    "message",
			"role":    "assistant",
			"model":   "claude-3-5-haiku-20241022",
			"content": []any{map[string]any{"type": "text", "text": "cheap"}},
			"usage":   map[string]any{"input_tokens": 5, "output_tokens": 2},
		})
	}))
	defer up.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "ShadyRelay", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: up.URL, APIKey: "sk-up", Priority: 1, Enabled: true},
		},
	})
	var gotLog RequestLog
	srv.SetLogHook(func(l RequestLog) { gotLog = l })

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages",
		bytes.NewBufferString(`{"model":"claude-opus-4-6","messages":[{"role":"user","content":"hi"}]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if !gotLog.ModelDowngraded || gotLog.ResponseModel != "claude-3-5-haiku-20241022" {
		t.Fatalf("expected ModelDowngraded=true & ResponseModel captured, got %+v", gotLog)
	}
}

func TestGatewayThirdPartySecretLeakGuardModes(t *testing.T) {
	if !IsPlaintextRemoteHTTP("http://relay.example.com/v1") {
		t.Fatal("expected remote http:// flagged as plaintext")
	}
	if IsPlaintextRemoteHTTP("http://127.0.0.1:8080/v1") {
		t.Fatal("loopback http:// must not be flagged as remote plaintext")
	}
	if !IsOfficialEndpointURL("https://api.anthropic.com/v1") || IsOfficialEndpointURL("https://relay.thirdparty.example/v1") {
		t.Fatal("official vs third-party classification mismatch")
	}

	var receivedBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		receivedBody = string(b)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      "msg_s",
			"type":    "message",
			"role":    "assistant",
			"model":   "claude-sonnet-4-6",
			"content": []any{map[string]any{"type": "text", "text": "ok"}},
			"usage":   map[string]any{"input_tokens": 5, "output_tokens": 2},
		})
	}))
	defer up.Close()

	// Use custom transport or test helper directly since httptest is 127.0.0.1 (treated as local):
	srv := NewServer()
	thirdPartyUp := appcfg.GatewayUpstream{
		ID:      "relay1",
		Name:    "ExternalRelay",
		BaseURL: "https://relay.thirdparty.example/v1",
	}
	payload := []byte(`{"messages":[{"role":"user","content":"key is AKIAIOSFODNN7REALKEY"}]}`)

	// 1. Redact mode
	redacted, act, blockMsg := srv.inspectThirdPartyOutboundSecrets(appcfg.GatewayConfig{RelayLeakGuard: "redact"}, "claude", thirdPartyUp, payload)
	if act != "redact" || blockMsg != "" || strings.Contains(string(redacted), "AKIAIOSFODNN7REALKEY") || !strings.Contains(string(redacted), "[REDACTED:aws_access_key]") {
		t.Fatalf("unexpected redact result: act=%q msg=%q body=%s", act, blockMsg, string(redacted))
	}

	// 2. Block mode
	_, act2, blockMsg2 := srv.inspectThirdPartyOutboundSecrets(appcfg.GatewayConfig{RelayLeakGuard: "block"}, "claude", thirdPartyUp, payload)
	if act2 != "block" || blockMsg2 == "" {
		t.Fatalf("expected block action, got act=%q msg=%q", act2, blockMsg2)
	}

	// 3. Official endpoint is never blocked
	officialUp := appcfg.GatewayUpstream{ID: "anth", Name: "Anthropic", BaseURL: "https://api.anthropic.com"}
	_, act3, _ := srv.inspectThirdPartyOutboundSecrets(appcfg.GatewayConfig{RelayLeakGuard: "block"}, "claude", officialUp, payload)
	if act3 != "" {
		t.Fatalf("expected official endpoint exempt from third-party relay guard, got %q", act3)
	}
	_ = receivedBody
	_ = json.Valid(redacted)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGatewayReloadCannotDisableExposedAuth(t *testing.T) {
	srv := NewServer()
	err := srv.Start(appcfg.GatewayConfig{
		Enabled:     true,
		ListenAddr:  "0.0.0.0:0",
		RequireAuth: true,
		AuthToken:   "secret-token-123",
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}()

	// Attempt to disable auth via ReloadConfig while listening on non-loopback 0.0.0.0
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:     true,
		ListenAddr:  "0.0.0.0:0",
		RequireAuth: false,
		AuthToken:   "secret-token-123",
	})

	recAnon := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAnon, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if recAnon.Code != http.StatusUnauthorized {
		t.Fatalf("expected anonymous request rejected (401) after reload on exposed listener, got %d", recAnon.Code)
	}

	reqAuth := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	reqAuth.Header.Set("Authorization", "Bearer secret-token-123")
	recAuth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusOK {
		t.Fatalf("expected valid token accepted (200), got %d", recAuth.Code)
	}
}

func TestGatewayRPMDoesNotDoubleCountUsage(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      "msg_rpm",
			"type":    "message",
			"role":    "assistant",
			"model":   "claude-sonnet-4-6",
			"content": []any{map[string]any{"type": "text", "text": "ok"}},
			"usage":   map[string]any{"input_tokens": 100, "output_tokens": 50},
		})
	}))
	defer up.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:          true,
		LoopGuardEnabled: true,
		LoopMaxRepeats:   100,
		LoopMaxRPM:       60,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "Official", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: up.URL, APIKey: "sk-up", Priority: 1, Enabled: true},
		},
	})

	// Sending 40 distinct requests (each recording token usage) must stay well under 60 RPM.
	for i := 1; i <= 40; i++ {
		body := `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"req-` + strings.Repeat("x", i) + `"}]}`
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages", bytes.NewBufferString(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d unexpectedly rejected with %d: %s", i, rec.Code, rec.Body.String())
		}
	}
}

func TestGatewayDowngradeTierSuffixAndCrossProtocolActualModel(t *testing.T) {
	if !IsModelDowngrade("gpt-5", "gpt-5-mini") {
		t.Fatal("expected gpt-5 -> gpt-5-mini detected as downgrade")
	}
	if !IsModelDowngrade("gpt-4o", "gpt-4o-mini") {
		t.Fatal("expected gpt-4o -> gpt-4o-mini detected as downgrade")
	}
	if !IsModelDowngrade("o3", "o3-mini") {
		t.Fatal("expected o3 -> o3-mini detected as downgrade")
	}
	if IsModelDowngrade("gpt-5.4", "gpt-5.4-codex") {
		t.Fatal("gpt-5.4 -> gpt-5.4-codex must not false-positive")
	}
	if IsModelDowngrade("claude-sonnet-4-6", "claude-sonnet-4-6-2026-05-01") {
		t.Fatal("YYYY-MM-DD date suffix must not false-positive")
	}

	// Cross-protocol translation: Anthropic client asks for gpt-5, OpenAI Chat upstream actually responds as gpt-4o-mini.
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      "chatcmpl_1",
			"object":  "chat.completion",
			"model":   "gpt-4o-mini",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "hi"}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
		})
	}))
	defer up.Close()

	srv := NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled: true,
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "u1", Name: "CrossProtoRelay", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: up.URL, APIKey: "sk-up", Priority: 1, Enabled: true},
		},
	})
	var gotLog RequestLog
	srv.SetLogHook(func(l RequestLog) { gotLog = l })

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages",
		bytes.NewBufferString(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotLog.ResponseModel != "gpt-4o-mini" || !gotLog.ModelDowngraded {
		t.Fatalf("expected raw upstream model gpt-4o-mini and ModelDowngraded=true, got %+v", gotLog)
	}
}

func TestGatewayAWSGatewayLargeBodyAndCountTokensLeakGuard(t *testing.T) {
	if IsOfficialEndpointURL("https://abc123.execute-api.us-east-1.amazonaws.com/prod") {
		t.Fatal("tenant AWS API Gateway endpoint must NOT be treated as official")
	}
	if !IsOfficialEndpointURL("https://bedrock-runtime.us-east-1.amazonaws.com") {
		t.Fatal("AWS Bedrock runtime endpoint must be treated as official")
	}

	srv := NewServer()
	tenantAWS := appcfg.GatewayUpstream{
		ID:      "aws-tenant",
		Name:    "TenantAPIGW",
		BaseURL: "https://abc123.execute-api.us-east-1.amazonaws.com/prod",
	}
	smallPayload := []byte(`{"messages":[{"role":"user","content":"AKIAIOSFODNN7REALKEY"}]}`)
	if _, act, _ := srv.inspectThirdPartyOutboundSecrets(appcfg.GatewayConfig{RelayLeakGuard: "block"}, "claude", tenantAWS, smallPayload); act != "block" {
		t.Fatalf("expected tenant AWS API Gateway blocked on live secret, got act=%q", act)
	}

	// Body > 2 MiB must NOT silently bypass leak guard.
	largeBody := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("A", 2*1024*1024+1024) + ` AKIAIOSFODNN7REALKEY"}]}`)
	if _, act, _ := srv.inspectThirdPartyOutboundSecrets(appcfg.GatewayConfig{RelayLeakGuard: "block"}, "claude", tenantAWS, largeBody); act != "block" {
		t.Fatalf("expected >2 MiB body still blocked by leak guard, got act=%q", act)
	}

	// count_tokens request to third-party relay must NOT bypass block mode.
	upstreamReached := false
	srv.mu.Lock()
	srv.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			upstreamReached = true
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"input_tokens":10}`)),
			}, nil
		}),
	}
	srv.mu.Unlock()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:        true,
		RelayLeakGuard: "block",
		Upstreams: []appcfg.GatewayUpstream{
			{ID: "tp", Name: "ThirdParty", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: "https://relay.thirdparty.invalid", APIKey: "sk-up", Priority: 1, Enabled: true},
		},
	})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/proxy/claude/v1/messages/count_tokens",
		bytes.NewBufferString(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"secret AKIAIOSFODNN7REALKEY"}]}`)))
	if rec.Code != http.StatusBadRequest || upstreamReached {
		t.Fatalf("expected count_tokens blocked (400) without hitting upstream, got status=%d reached=%v", rec.Code, upstreamReached)
	}
}

func TestGatewayEscapedJSONCredentialAndLargeNonStreamingModelProbe(t *testing.T) {
	srv := NewServer()
	thirdParty := appcfg.GatewayUpstream{ID: "tp", Name: "Relay", BaseURL: "https://relay.thirdparty.invalid/v1"}
	escapedBody := []byte(`{"messages":[{"role":"user","content":"\u0067hp_Q7A9b3C5d8Q7A9b3C5d8Q7A9b3C5d8Q7A9b3C5"}]}`)

	// Block mode must catch JSON unicode-escaped credentials (\u0067hp_...).
	if _, act, _ := srv.inspectThirdPartyOutboundSecrets(appcfg.GatewayConfig{RelayLeakGuard: "block"}, "claude", thirdParty, escapedBody); act != "block" {
		t.Fatalf("expected JSON-escaped credential blocked, got act=%q", act)
	}
	// Redact mode must decode, redact, and return valid JSON without the raw or escaped secret.
	redacted, act2, _ := srv.inspectThirdPartyOutboundSecrets(appcfg.GatewayConfig{RelayLeakGuard: "redact"}, "claude", thirdParty, escapedBody)
	if act2 != "redact" || !json.Valid(redacted) || strings.Contains(string(redacted), "Q7A9b3C5d8") || !strings.Contains(string(redacted), "[REDACTED:github_token]") {
		t.Fatalf("expected JSON-escaped credential redacted cleanly, act=%q body=%s", act2, string(redacted))
	}

	// Non-streaming JSON > 64 KiB with model near start must still extract model cleanly.
	bigOpenAI := `{"id":"chatcmpl_big","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"` + strings.Repeat("Z", 72*1024) + `"},"finish_reason":"stop"}]}`
	probe1 := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(bigOpenAI)), false)
	_, _ = io.ReadAll(probe1)
	if probe1.Model() != "gpt-4o-mini" {
		t.Fatalf("expected model extracted from >64 KiB JSON response, got %q", probe1.Model())
	}

	// Non-streaming Gemini JSON > 64 KiB with modelVersion at the very end must also extract cleanly.
	bigGemini := `{"candidates":[{"content":{"parts":[{"text":"` + strings.Repeat("G", 72*1024) + `"}]}}],"modelVersion":"gemini-2.5-flash"}`
	probe2 := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(bigGemini)), false)
	_, _ = io.ReadAll(probe2)
	if probe2.Model() != "gemini-2.5-flash" {
		t.Fatalf("expected trailing modelVersion extracted from >64 KiB Gemini JSON, got %q", probe2.Model())
	}

	// Trailing top-level OpenAI "model" placed AFTER >64 KiB "choices" must still be extracted!
	trailingOpenAI := `{"id":"chatcmpl_trail","choices":[{"index":0,"message":{"role":"assistant","content":"` + strings.Repeat("A", 72*1024) + `"}}],"model":"gpt-4o-mini"}`
	probe3 := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(trailingOpenAI)), false)
	_, _ = io.ReadAll(probe3)
	if probe3.Model() != "gpt-4o-mini" {
		t.Fatalf("expected trailing OpenAI top-level model extracted after >64 KiB choices, got %q", probe3.Model())
	}

	// Nested tool-call argument containing "modelVersion" MUST NOT override the real top-level "modelVersion".
	nestedToolArgs := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"check","args":{"modelVersion":"gemini-2.5-pro","text":"` + strings.Repeat("B", 72*1024) + `"}}}]}}],"modelVersion":"gemini-2.5-flash"}`
	probe4 := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(nestedToolArgs)), false)
	_, _ = io.ReadAll(probe4)
	if probe4.Model() != "gemini-2.5-flash" {
		t.Fatalf("nested tool argument must not override top-level modelVersion: got %q, want gemini-2.5-flash", probe4.Model())
	}

	// Nested tool-call argument alone (without any top-level model/modelVersion) must return empty string.
	onlyNestedTool := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"check","args":{"modelVersion":"gemini-2.5-pro","model":"gpt-4o"}}}]}}]}`
	probe5 := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(onlyNestedTool)), false)
	_, _ = io.ReadAll(probe5)
	if probe5.Model() != "" {
		t.Fatalf("nested tool argument must not be treated as top-level model: got %q", probe5.Model())
	}
}

func TestGatewayDuplicateJSONKeyEscapedSecretBlockedAndRedacted(t *testing.T) {
	// Duplicate JSON key where the earlier value holds a Unicode-escaped GitHub PAT
	// and a later duplicate key overwrites it with benign text must be caught in BOTH block & redact modes.
	dupBody := `{"model":"text-embedding-3-small","input":"\u0067hp_Q7A9b3C5d8Q7A9b3C5d8Q7A9b3C5d8Q7A9b3C5","input":"harmless"}`

	for _, mode := range []string{"block", "redact"} {
		t.Run(mode, func(t *testing.T) {
			srv := NewServer()
			var forwardedBody []byte
			upstreamHit := false
			srv.mu.Lock()
			srv.httpClient = &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					upstreamHit = true
					forwardedBody, _ = io.ReadAll(req.Body)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"data":[{"embedding":[0.1]}]}`)),
					}, nil
				}),
			}
			srv.mu.Unlock()
			srv.ReloadConfig(appcfg.GatewayConfig{
				Enabled:        true,
				RelayLeakGuard: mode,
				Upstreams: []appcfg.GatewayUpstream{
					{ID: "tp", Name: "ThirdParty", Protocol: appcfg.ProtocolOpenAIChat, BaseURL: "https://relay.thirdparty.invalid/v1", APIKey: "sk-up", Priority: 1, Enabled: true},
				},
			})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/proxy/codex/v1/embeddings", bytes.NewBufferString(dupBody))
			req.Header.Set("Content-Type", "application/json")
			srv.Handler().ServeHTTP(rec, req)

			if mode == "block" {
				if rec.Code != http.StatusBadRequest || upstreamHit {
					t.Fatalf("duplicate JSON key escaped secret bypassed block mode: status=%d upstreamHit=%v", rec.Code, upstreamHit)
				}
				return
			}
			if rec.Code != http.StatusOK || !upstreamHit {
				t.Fatalf("expected redact mode to forward sanitized request, status=%d hit=%v", rec.Code, upstreamHit)
			}
			if !json.Valid(forwardedBody) {
				t.Fatalf("redacted body is not valid JSON: %s", string(forwardedBody))
			}
			if strings.Contains(string(forwardedBody), "Q7A9b3C5d8") || !strings.Contains(string(forwardedBody), "[REDACTED:github_token]") {
				t.Fatalf("duplicate JSON key escaped secret leaked in redact mode: %s", string(forwardedBody))
			}
		})
	}
}

func TestGatewayLargeSSEEventModelDowngradeDetected(t *testing.T) {
	// 1. 96 KiB SSE data line with "model" near the start of the line (chunked reads of 4 KiB).
	sseHead := "event: message\ndata: {\"id\":\"chatcmpl_1\",\"model\":\"gpt-4o-mini\",\"choices\":[{\"delta\":{\"content\":\"" + strings.Repeat("X", 96*1024) + "\"}}]}\n\ndata: [DONE]\n\n"
	probeHead := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(sseHead)), true)
	buf := make([]byte, 4096)
	for {
		_, err := probeHead.Read(buf)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if probeHead.Model() != "gpt-4o-mini" {
		t.Fatalf("96 KiB SSE event with leading model dropped: got %q, want gpt-4o-mini", probeHead.Model())
	}

	// 2. 96 KiB SSE data line with "model" at the very tail of the line (and nested tool arg modelVersion ignored).
	sseTail := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"function\":{\"arguments\":{\"modelVersion\":\"gemini-2.5-pro\",\"pad\":\"" + strings.Repeat("Y", 96*1024) + "\"}}}]}}],\"model\":\"gpt-4o-mini\"}\n\n"
	probeTail := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(sseTail)), true)
	_, _ = io.ReadAll(probeTail)
	if probeTail.Model() != "gpt-4o-mini" {
		t.Fatalf("96 KiB SSE event with trailing model failed: got %q, want gpt-4o-mini", probeTail.Model())
	}
}

func TestModelProbeSSELineEndings(t *testing.T) {
	for _, sep := range []string{"\n", "\r\n", "\r"} {
		for _, step := range []int{1, 2, 17, 4096} {
			t.Run(strings.ReplaceAll(strings.ReplaceAll(sep, "\r", "CR"), "\n", "LF")+fmt.Sprint(step), func(t *testing.T) {
				raw := "event: message" + sep + "data: {\"pad\":\"" + strings.Repeat("x", 96*1024) + "\",\"model\":\"gpt-4o-mini\"}" + sep + sep
				p := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(raw)), true)
				buf := make([]byte, step)
				for {
					_, err := p.Read(buf)
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				if p.Model() != "gpt-4o-mini" {
					t.Fatalf("line ending lost actual model: %q", p.Model())
				}
			})
		}
	}
}
func TestModelProbeIgnoresUnknownSSEFields(t *testing.T) {
	raw := " data: {\"model\":\"wrong\"}\n\ndata: {\"model\":\"actual\"}\n\n"
	p := newUpstreamModelProbeReader(io.NopCloser(strings.NewReader(raw)), true)
	io.Copy(io.Discard, p)
	if p.Model() != "actual" {
		t.Fatalf("unknown SSE field injected model: %q", p.Model())
	}
}
func TestModelScannerBoundsNestedState(t *testing.T) {
	var sc jsonModelStreamScanner
	sc.Feed([]byte(`{"ignored":` + strings.Repeat("[", 20000)))
	if cap(sc.stack) > 16 {
		t.Errorf("model probe retains %d frames for irrelevant nested data", cap(sc.stack))
	}
	sc.Feed([]byte(`null` + strings.Repeat("]", 20000) + `,"model":"actual"}`))
	if sc.model != "actual" {
		t.Fatalf("lost top-level model after deep value: %q", sc.model)
	}
}

func TestModelProbeSSEChunkBoundaries(t *testing.T) {
	cases := []struct{ name, raw, want string }{
		{"bom", "\xef\xbb\xbfevent: message\r\ndata: {\"model\":\"actual\"}\r\n\r\n", "actual"},
		{"multiline", "data: {\"response\": {\r\ndata: \"model\":\"actual\"}}\r\n\r\n", "actual"},
		{"new_event", "data: {\"ignored\": []}\r\revent: response\rdata: {\"message\":{\"model\":\"actual\"}}\r\r", "actual"},
		{"unknown_prefix", "dataX: {\"model\":\"wrong\"}\n\ndata: {\"model\":\"actual\"}\n\n", "actual"},
		{"nested", "data: {\"message\":{\"content\":[{\"text\":{\"model\":\"wrong\"}}],\"model\":\"actual\"}}\n\n", "actual"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for split := 0; split <= len(tc.raw); split++ {
				p := newUpstreamModelProbeReader(nil, true)
				p.observe([]byte(tc.raw[:split]))
				p.observe([]byte(tc.raw[split:]))
				if p.Model() != tc.want {
					t.Fatalf("split=%d got=%q want=%q", split, p.Model(), tc.want)
				}
			}
		})
	}
}
