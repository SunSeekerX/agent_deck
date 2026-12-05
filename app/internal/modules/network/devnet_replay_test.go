//go:build !mygo_noinspector

package netcheck

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/kit/devnet"
)

// 复核 #4：经由真实 BuildHTTPClientWithBypass / BuildSpeedHTTPClientWithBypass 发起带认证代理请求后，
// 内存捕获保留认证信息使重放同样返回 200（不再因缺失代理认证返回 407），且界面/诊断包默认展示仍自动脱敏凭据。
func TestBuildHTTPClientProxyAuthPreservedForDevNetReplay(t *testing.T) {
	devnet.Clear()
	devnet.Enable(true)
	devnet.SetRecording(true)
	t.Cleanup(func() {
		devnet.Clear()
		devnet.Enable(false)
	})

	expectedAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:s3cr3t_proxy_pw"))
	var authOKHits atomic.Int32
	var authFailHits atomic.Int32

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != expectedAuth {
			authFailHits.Add(1)
			w.Header().Set("Proxy-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		authOKHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-authed-ok"))
	}))
	defer proxySrv.Close()

	authProxyURL := strings.Replace(proxySrv.URL, "http://", "http://alice:s3cr3t_proxy_pw@", 1)

	client, err := BuildHTTPClientWithBypass(authProxyURL, "", "", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()

	resp, err := client.Get("http://target.invalid/auth-check")
	if err != nil {
		t.Fatalf("original authenticated proxy request failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected original status 200, got %d", resp.StatusCode)
	}

	snap := devnet.Snapshot()
	if len(snap) != 1 {
		t.Fatalf("expected 1 captured entry, got %d", len(snap))
	}
	orig := snap[0]

	// 验证界面展示与诊断包导出默认不会泄漏代理用户名和密码
	if route := devnet.FormatProxyRoute(orig.ProxyPolicy, orig.ProxyURL, false); strings.Contains(route, "alice") || strings.Contains(route, "s3cr3t_proxy_pw") {
		t.Fatalf("FormatProxyRoute leaked proxy auth: %q", route)
	}
	if aiMD := devnet.FormatForAI(orig, false); strings.Contains(aiMD, "alice") || strings.Contains(aiMD, "s3cr3t_proxy_pw") {
		t.Fatalf("FormatForAI leaked proxy auth:\n%s", aiMD)
	}

	// 验证重放完整复用代理认证并返回 200（而非 407）
	newID, rerr := devnet.Replay(context.Background(), orig)
	if rerr != nil {
		t.Fatalf("Replay with authenticated proxy failed: %v", rerr)
	}
	replayed, ok := devnet.Get(newID)
	if !ok {
		t.Fatalf("replayed entry %d missing", newID)
	}
	if replayed.StatusCode != http.StatusOK {
		t.Fatalf("expected replayed status 200 (not 407), got %d", replayed.StatusCode)
	}
	if authFailHits.Load() != 0 || authOKHits.Load() != 2 {
		t.Fatalf("expected 2 authorized proxy hits and 0 407 hits, got ok=%d fail=%d", authOKHits.Load(), authFailHits.Load())
	}

	// 同步验证测速客户端同样保留认证代理用于重放（元数据模式 GET 无正文允许重放）
	speedCli, serr := BuildSpeedHTTPClientWithBypass(authProxyURL, "", "", 4)
	if serr != nil {
		t.Fatal(serr)
	}
	defer speedCli.CloseIdleConnections()

	sResp, serr := speedCli.Get("http://target.invalid/speed-ping")
	if serr != nil {
		t.Fatalf("speedtest proxy request failed: %v", serr)
	}
	_, _ = io.ReadAll(sResp.Body)
	_ = sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK {
		t.Fatalf("expected speedtest status 200, got %d", sResp.StatusCode)
	}
	speedSnap := devnet.Snapshot()
	speedID, srerr := devnet.Replay(context.Background(), speedSnap[0])
	if srerr != nil {
		t.Fatalf("speedtest replay failed: %v", srerr)
	}
	speedRec, ok := devnet.Get(speedID)
	if !ok || speedRec.StatusCode != http.StatusOK {
		t.Fatalf("expected speedtest replay status 200, got ok=%v status=%d", ok, speedRec.StatusCode)
	}
}

// 复核 #5：原请求命中 NO_PROXY 或 Windows ProxyOverride 绕过代理直连时，捕获记录为 direct，重放保持直连不误入代理
func TestBuildHTTPClientProxyBypassPreservedForDevNetReplay(t *testing.T) {
	devnet.Clear()
	devnet.Enable(true)
	devnet.SetRecording(true)
	t.Cleanup(func() {
		devnet.Clear()
		devnet.Enable(false)
	})

	var directHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("direct-ok"))
	}))
	defer targetSrv.Close()

	var proxyHits atomic.Int32
	trapProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer trapProxy.Close()

	// 场景 A：命中 NO_PROXY=127.0.0.1
	cliNoProxy, err := BuildHTTPClientWithBypass(trapProxy.URL, "127.0.0.1,localhost", "", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer cliNoProxy.CloseIdleConnections()

	resp, err := cliNoProxy.Get(targetSrv.URL + "/bypass-noproxy")
	if err != nil {
		t.Fatalf("bypassed NO_PROXY request failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	entryA := devnet.Snapshot()[0]
	if entryA.ProxyPolicy != devnet.ProxyPolicyDirect || entryA.ProxyURL != "" {
		t.Fatalf("expected bypassed NO_PROXY entry recorded as direct, got policy=%q url=%q", entryA.ProxyPolicy, entryA.ProxyURL)
	}

	// 即使当前环境存在 HTTP_PROXY，重放仍必须直连而非走代理
	t.Setenv("HTTP_PROXY", trapProxy.URL)
	t.Setenv("NO_PROXY", "")
	replayIDA, rerr := devnet.Replay(context.Background(), entryA)
	if rerr != nil {
		t.Fatalf("replay of NO_PROXY bypassed request failed: %v", rerr)
	}
	recA, ok := devnet.Get(replayIDA)
	if !ok || recA.StatusCode != http.StatusOK || recA.ProxyPolicy != devnet.ProxyPolicyDirect {
		t.Fatalf("unexpected NO_PROXY replay record: ok=%v status=%d policy=%q", ok, recA.StatusCode, recA.ProxyPolicy)
	}

	// 场景 B：命中 Windows ProxyOverride（如 127.*;<local>）
	cliSysOverride, err := BuildHTTPClientWithBypass(trapProxy.URL, "", "<local>;127.*", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer cliSysOverride.CloseIdleConnections()

	resp2, err := cliSysOverride.Get(targetSrv.URL + "/bypass-sysoverride")
	if err != nil {
		t.Fatalf("bypassed ProxyOverride request failed: %v", err)
	}
	_, _ = io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()

	entryB := devnet.Snapshot()[0]
	if entryB.ProxyPolicy != devnet.ProxyPolicyDirect || entryB.ProxyURL != "" {
		t.Fatalf("expected bypassed ProxyOverride entry recorded as direct, got policy=%q url=%q", entryB.ProxyPolicy, entryB.ProxyURL)
	}
	replayIDB, rerr := devnet.Replay(context.Background(), entryB)
	if rerr != nil {
		t.Fatalf("replay of ProxyOverride bypassed request failed: %v", rerr)
	}
	recB, ok := devnet.Get(replayIDB)
	if !ok || recB.StatusCode != http.StatusOK {
		t.Fatalf("unexpected ProxyOverride replay record: ok=%v status=%d", ok, recB.StatusCode)
	}

	if proxyHits.Load() != 0 {
		t.Fatalf("expected trap proxy NEVER hit for bypassed requests and replays, got proxyHits=%d", proxyHits.Load())
	}
	if directHits.Load() != 4 {
		t.Fatalf("expected 4 direct hits (2 original + 2 replay), got %d", directHits.Load())
	}
}
