package netproxy

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeAndRedactProxyURL(t *testing.T) {
	if got := NormalizeProxyURL("127.0.0.1:7890", "http"); got != "http://127.0.0.1:7890" {
		t.Fatalf("NormalizeProxyURL bare host:port = %q", got)
	}
	if got := NormalizeProxyURL("SOCKS5://127.0.0.1:1080/", "http"); got != "socks5://127.0.0.1:1080" {
		t.Fatalf("NormalizeProxyURL socks5 = %q", got)
	}
	if got := NormalizeProxyURL("http://127.0.0.1:7890/?x=$(id)", "http"); got != "" {
		t.Fatalf("expected query injection rejected, got %q", got)
	}
	if got := NormalizeProxyURL("ftp://127.0.0.1:21", "http"); got != "" {
		t.Fatalf("expected unsupported scheme rejected, got %q", got)
	}
	if got := NormalizeProxyURL("http://127.0.0.1:99999", "http"); got != "" {
		t.Fatalf("expected invalid port rejected, got %q", got)
	}

	if red := RedactProxyURL("http://alice:s3cr3tPass@127.0.0.1:7890"); red != "http://127.0.0.1:7890" {
		t.Fatalf("RedactProxyURL with scheme = %q", red)
	}
	if red := RedactProxyURL("alice:s3cr3tPass@127.0.0.1:7890"); red != "127.0.0.1:7890" {
		t.Fatalf("RedactProxyURL without scheme = %q", red)
	}
}

func TestParseWindowsProxyAndResolveConfig(t *testing.T) {
	pref, byScheme := ParseWindowsProxyServer("127.0.0.1:7897")
	if pref != "http://127.0.0.1:7897" || byScheme["https"] != "http://127.0.0.1:7897" {
		t.Fatalf("unexpected single parse: pref=%q map=%v", pref, byScheme)
	}

	pref2, byScheme2 := ParseWindowsProxyServer("http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892")
	if pref2 != "http://127.0.0.1:7891" || byScheme2["socks"] != "socks5://127.0.0.1:7892" {
		t.Fatalf("unexpected multi-scheme parse: pref=%q map=%v", pref2, byScheme2)
	}

	resolvedSys := ResolveProxyConfig(ProxyConfig{
		SysProxyEnabled: true,
		SysProxyServer:  "127.0.0.1:7897",
	})
	if resolvedSys.EffectiveProxy != "http://127.0.0.1:7897" || resolvedSys.Source != "windows_system" || resolvedSys.Warning == "" {
		t.Fatalf("unexpected windows system resolution: %+v", resolvedSys)
	}

	resolvedMismatch := ResolveProxyConfig(ProxyConfig{
		EnvHTTPSProxy:   "http://user:pass@127.0.0.1:8080",
		SysProxyEnabled: true,
		SysProxyServer:  "127.0.0.1:7897",
	})
	if resolvedMismatch.Source != "env" || resolvedMismatch.EffectiveProxy != "http://user:pass@127.0.0.1:8080" {
		t.Fatalf("unexpected env precedence resolution: %+v", resolvedMismatch)
	}
	if strings.Contains(resolvedMismatch.Warning, "pass") {
		t.Fatalf("warning leaked credentials: %q", resolvedMismatch.Warning)
	}
}

func TestDetectProxyConfigFreshSkipsRegistryCache(t *testing.T) {
	// 用缓存哨兵模拟 Windows 代理例外变化，无需写系统注册表。
	const stale = "stale.invalid"
	_ = DetectProxyConfig()
	proxyDetectCache.mu.Lock()
	proxyDetectCache.sysAt = time.Now()
	proxyDetectCache.sys.override = stale
	proxyDetectCache.resolved.SysProxyOverride = stale
	proxyDetectCache.mu.Unlock()
	fresh := DetectProxyConfigFresh()
	if fresh.SysProxyOverride == stale || DetectProxyConfig().SysProxyOverride != fresh.SysProxyOverride {
		t.Error("fresh detection kept stale registry cache")
	}
}

func TestDetectProxyConfigAndBuildScripts(t *testing.T) {
	t.Setenv("http_proxy", "")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9090")
	t.Setenv("all_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")

	cfg := DetectProxyConfig()
	if cfg.EffectiveProxy != "http://127.0.0.1:9090" || cfg.Source != "env" || cfg.EnvNoProxy != "localhost,127.0.0.1" {
		t.Fatalf("unexpected DetectProxyConfig: %+v", cfg)
	}

	// Mutating env vars must immediately bust the TTL cache.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9191")
	cfg2 := DetectProxyConfig()
	if cfg2.EffectiveProxy != "http://127.0.0.1:9191" || cfg2.Source != "env" {
		t.Fatalf("DetectProxyConfig returned stale cached env proxy: %+v", cfg2)
	}

	scripts := BuildProxyScripts("127.0.0.1:7897")
	if !strings.Contains(scripts.PowerShellSet, `'http://127.0.0.1:7897'`) ||
		!strings.Contains(scripts.BashSet, `HTTPS_PROXY='http://127.0.0.1:7897'`) ||
		!strings.Contains(scripts.CMDSet, `set "HTTPS_PROXY=http://127.0.0.1:7897"`) {
		t.Fatalf("unexpected proxy scripts: %+v", scripts)
	}
}
