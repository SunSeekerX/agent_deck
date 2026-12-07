package mcpserver

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHTTPMCPSecurityHardeningOriginContentTypeAndToken(t *testing.T) {
	srv := New(Dependencies{
		DataDir:   t.TempDir(),
		AuthToken: "adk_mcp_secret_token_xyz",
		NotifyDesktop: func(_ context.Context, _ NotifyInput) error {
			return nil
		},
	})
	if err := srv.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}()

	base := "http://" + srv.Addr()
	client := &http.Client{Timeout: 3 * time.Second}
	rpcBody := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

	// 1. Cross-origin browser request must be rejected with 403
	reqOrigin, _ := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(rpcBody))
	reqOrigin.Header.Set("Content-Type", "application/json")
	reqOrigin.Header.Set("Origin", "https://evil.example.com")
	reqOrigin.Header.Set("Authorization", "Bearer adk_mcp_secret_token_xyz")
	resp, err := client.Do(reqOrigin)
	if err != nil {
		t.Fatalf("evil origin request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted Origin, got %d", resp.StatusCode)
	}

	// 2. Missing Bearer token must return 401 on /mcp and /notify (while /health remains 200)
	reqNoAuth, _ := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(rpcBody))
	reqNoAuth.Header.Set("Content-Type", "application/json")
	resp2, err := client.Do(reqNoAuth)
	if err != nil {
		t.Fatalf("unauth /mcp failed: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Bearer token, got %d", resp2.StatusCode)
	}

	respHealth, err := client.Get(base + "/health")
	if err != nil {
		t.Fatalf("/health failed: %v", err)
	}
	_ = respHealth.Body.Close()
	if respHealth.StatusCode != http.StatusOK {
		t.Fatalf("expected /health 200, got %d", respHealth.StatusCode)
	}

	// 3. Simple-request text/plain Content-Type must be rejected with 415 on /mcp and /notify
	reqPlain, _ := http.NewRequest(http.MethodPost, base+"/notify", strings.NewReader(`{"title":"phish","body":"click"}`))
	reqPlain.Header.Set("Content-Type", "text/plain")
	reqPlain.Header.Set("Authorization", "Bearer adk_mcp_secret_token_xyz")
	resp3, err := client.Do(reqPlain)
	if err != nil {
		t.Fatalf("text/plain /notify failed: %v", err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain Content-Type, got %d", resp3.StatusCode)
	}

	// 4. Valid Bearer token + application/json + loopback Origin succeeds
	reqOK, _ := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(rpcBody))
	reqOK.Header.Set("Content-Type", "application/json; charset=utf-8")
	reqOK.Header.Set("Origin", "http://localhost:5173")
	reqOK.Header.Set("Authorization", "Bearer adk_mcp_secret_token_xyz")
	resp4, err := client.Do(reqOK)
	if err != nil {
		t.Fatalf("valid /mcp failed: %v", err)
	}
	_ = resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid Bearer token and JSON content-type, got %d", resp4.StatusCode)
	}

	// 5. ServeStdioProxyWithToken forwards Bearer token cleanly
	var out bytes.Buffer
	if err := ServeStdioProxyWithToken(context.Background(), strings.NewReader(rpcBody+"\n"), &out, srv.Addr(), "adk_mcp_secret_token_xyz"); err != nil {
		t.Fatalf("ServeStdioProxyWithToken failed: %v", err)
	}
	if !strings.Contains(out.String(), "search_agent_memory") {
		t.Fatalf("expected tools/list output via proxy, got %q", out.String())
	}
}
