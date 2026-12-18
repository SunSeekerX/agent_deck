package netproxy

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
)

// ProxyConfig summarizes process proxy environment variables and OS system proxy settings.
type ProxyConfig struct {
	EnvHTTPProxy     string `json:"envHttpProxy,omitempty"`
	EnvHTTPSProxy    string `json:"envHttpsProxy,omitempty"`
	EnvAllProxy      string `json:"envAllProxy,omitempty"`
	EnvNoProxy       string `json:"envNoProxy,omitempty"`
	SysProxyEnabled  bool   `json:"sysProxyEnabled"`
	SysProxyServer   string `json:"sysProxyServer,omitempty"`
	SysProxyOverride string `json:"sysProxyOverride,omitempty"`
	SysAutoConfigURL string `json:"sysAutoConfigUrl,omitempty"`
	EffectiveProxy   string `json:"effectiveProxy,omitempty"`
	Source           string `json:"source"`
	Warning          string `json:"warning,omitempty"`
}

// ProxyScriptSet holds shell-safe set/unset proxy commands for PowerShell, CMD, and Bash.
type ProxyScriptSet struct {
	ProxyURL        string
	PowerShellSet   string
	PowerShellUnset string
	CMDSet          string
	CMDUnset        string
	BashSet         string
	BashUnset       string
}

const proxyDetectCacheTTL = 3 * time.Second

type proxyEnvFingerprint struct {
	httpProxy  string
	httpsProxy string
	allProxy   string
	noProxy    string
	locale     string
}

type systemProxySnapshot struct {
	enabled    bool
	server     string
	override   string
	autoConfig string
}

var proxyDetectCache struct {
	mu          sync.RWMutex
	sysAt       time.Time
	sys         systemProxySnapshot
	hasResolved bool
	resolvedKey proxyEnvFingerprint
	resolved    ProxyConfig
}

// DetectProxyConfig reads process proxy environment variables and OS system proxy settings.
// OS registry proxy state is cached for 3s while process env vars and active locale immediately bust the resolved entry.
func DetectProxyConfig() ProxyConfig {
	return detectProxyConfig(false)
}

// DetectProxyConfigFresh 在网络探测边界重新核验系统代理，并同步刷新常规读取缓存。
func DetectProxyConfigFresh() ProxyConfig {
	return detectProxyConfig(true)
}

func detectProxyConfig(fresh bool) ProxyConfig {
	key := proxyEnvFingerprint{
		httpProxy:  firstNonEmpty(os.Getenv("HTTP_PROXY"), os.Getenv("http_proxy")),
		httpsProxy: firstNonEmpty(os.Getenv("HTTPS_PROXY"), os.Getenv("https_proxy")),
		allProxy:   firstNonEmpty(os.Getenv("ALL_PROXY"), os.Getenv("all_proxy")),
		noProxy:    firstNonEmpty(os.Getenv("NO_PROXY"), os.Getenv("no_proxy")),
		locale:     i18n.Active(),
	}
	now := time.Now()

	proxyDetectCache.mu.RLock()
	if !fresh && !proxyDetectCache.sysAt.IsZero() &&
		now.Sub(proxyDetectCache.sysAt) < proxyDetectCacheTTL &&
		proxyDetectCache.hasResolved &&
		proxyDetectCache.resolvedKey == key {
		cached := proxyDetectCache.resolved
		proxyDetectCache.mu.RUnlock()
		return cached
	}
	proxyDetectCache.mu.RUnlock()

	proxyDetectCache.mu.Lock()
	defer proxyDetectCache.mu.Unlock()
	if !fresh && !proxyDetectCache.sysAt.IsZero() &&
		now.Sub(proxyDetectCache.sysAt) < proxyDetectCacheTTL &&
		proxyDetectCache.hasResolved &&
		proxyDetectCache.resolvedKey == key {
		return proxyDetectCache.resolved
	}
	if fresh || proxyDetectCache.sysAt.IsZero() || now.Sub(proxyDetectCache.sysAt) >= proxyDetectCacheTTL {
		var sysCfg ProxyConfig
		readSystemProxy(&sysCfg)
		proxyDetectCache.sys = systemProxySnapshot{
			enabled:    sysCfg.SysProxyEnabled,
			server:     sysCfg.SysProxyServer,
			override:   sysCfg.SysProxyOverride,
			autoConfig: sysCfg.SysAutoConfigURL,
		}
		proxyDetectCache.sysAt = now
	}
	cfg := ProxyConfig{
		EnvHTTPProxy:     key.httpProxy,
		EnvHTTPSProxy:    key.httpsProxy,
		EnvAllProxy:      key.allProxy,
		EnvNoProxy:       key.noProxy,
		SysProxyEnabled:  proxyDetectCache.sys.enabled,
		SysProxyServer:   proxyDetectCache.sys.server,
		SysProxyOverride: proxyDetectCache.sys.override,
		SysAutoConfigURL: proxyDetectCache.sys.autoConfig,
	}
	resolved := ResolveProxyConfig(cfg)
	proxyDetectCache.resolvedKey = key
	proxyDetectCache.resolved = resolved
	proxyDetectCache.hasResolved = true
	return resolved
}

// ParseWindowsProxyServer parses Windows registry ProxyServer strings (single address or semicolon-separated scheme map).
func ParseWindowsProxyServer(raw string) (preferred string, byScheme map[string]string) {
	byScheme = map[string]string{}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", byScheme
	}
	if !strings.Contains(s, "=") {
		norm := NormalizeProxyURL(s, "http")
		if norm != "" {
			byScheme["http"] = norm
			byScheme["https"] = norm
		}
		return norm, byScheme
	}

	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		schemeKey := strings.ToLower(strings.TrimSpace(k))
		defaultScheme := "http"
		if schemeKey == "socks" || schemeKey == "socks5" {
			defaultScheme = "socks5"
		}
		norm := NormalizeProxyURL(v, defaultScheme)
		if norm != "" {
			byScheme[schemeKey] = norm
		}
	}

	for _, key := range []string{"https", "http", "socks5", "socks"} {
		if v := byScheme[key]; v != "" {
			return v, byScheme
		}
	}
	return "", byScheme
}

// NormalizeProxyURL normalizes a proxy address into a valid URL and rejects control chars, whitespace, or non-proxy paths.
func NormalizeProxyURL(raw, defaultScheme string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n\x00\t ") {
		return ""
	}
	if defaultScheme == "" {
		defaultScheme = "http"
	}
	if !strings.Contains(s, "://") {
		s = defaultScheme + "://" + s
	}
	u, err := url.Parse(s)
	if err != nil || strings.TrimSpace(u.Hostname()) == "" {
		return ""
	}
	// Reject query parameters, fragments, or non-root paths to block injection payloads.
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ""
	}
	if portStr := u.Port(); portStr != "" {
		port, perr := strconv.Atoi(portStr)
		if perr != nil || port < 1 || port > 65535 {
			return ""
		}
	}
	u.Path = ""
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	u.RawFragment = ""
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		u.Scheme = strings.ToLower(u.Scheme)
		return u.String()
	default:
		return ""
	}
}

// RedactProxyURL strips username and password credentials from a proxy URL for safe display and persistence.
func RedactProxyURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	candidate := s
	hasScheme := strings.Contains(s, "://")
	if !hasScheme {
		candidate = "http://" + s
	}
	if u, err := url.Parse(candidate); err == nil && u.Host != "" {
		u.User = nil
		if !hasScheme {
			return u.Host
		}
		return u.String()
	}
	// Fallback stripping for malformed proxy strings containing user:pass@.
	if at := strings.LastIndex(s, "@"); at >= 0 {
		if idx := strings.Index(s, "://"); idx >= 0 && idx+3 <= at {
			return s[:idx+3] + s[at+1:]
		}
		return s[at+1:]
	}
	return s
}

func quotePowerShellSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func quoteBashSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sanitizeCMDSetValue(s string) string {
	// Strip quotes and control chars without doubling % so interactive CMD set preserves URL-encoded credentials.
	return strings.NewReplacer("\r", "", "\n", "", "\x00", "", `"`, "").Replace(s)
}

// ResolveProxyConfig combines environment variables and system proxy settings to compute EffectiveProxy and warnings.
func ResolveProxyConfig(cfg ProxyConfig) ProxyConfig {
	envProxy := firstNonEmpty(
		NormalizeProxyURL(cfg.EnvHTTPSProxy, "http"),
		NormalizeProxyURL(cfg.EnvHTTPProxy, "http"),
		NormalizeProxyURL(cfg.EnvAllProxy, "http"),
	)
	sysProxy := ""
	if cfg.SysProxyEnabled {
		sysProxy, _ = ParseWindowsProxyServer(cfg.SysProxyServer)
	}

	switch {
	case envProxy != "":
		cfg.EffectiveProxy = envProxy
		cfg.Source = "env"
		if sysProxy != "" && !strings.EqualFold(envProxy, sysProxy) {
			cfg.Warning = i18n.Lookupf("t_envmgr_proxy_warn_mismatch", "Environment proxy ({env}) differs from system proxy ({sys}); CLI tools prioritize environment variables", i18n.Args{
				"env": RedactProxyURL(envProxy),
				"sys": RedactProxyURL(sysProxy),
			})
		}
	case sysProxy != "":
		cfg.EffectiveProxy = sysProxy
		cfg.Source = "windows_system"
		cfg.Warning = i18n.Lookup("t_envmgr_proxy_warn_sys_only", "Windows system proxy is enabled without HTTP_PROXY/HTTPS_PROXY; some CLI tools may require manual injection")
	case strings.TrimSpace(cfg.SysAutoConfigURL) != "":
		cfg.Source = "windows_pac"
		cfg.Warning = i18n.Lookup("t_envmgr_proxy_warn_pac", "System uses PAC auto-config script; most CLI tools do not parse PAC")
	default:
		cfg.EffectiveProxy = ""
		cfg.Source = "none"
	}
	return cfg
}

// BuildProxyScripts generates injection-safe proxy set/unset scripts for PowerShell, CMD, and Bash.
func BuildProxyScripts(proxyURL string) ProxyScriptSet {
	norm := NormalizeProxyURL(proxyURL, "http")
	if norm == "" {
		norm = "http://127.0.0.1:7890"
	}
	noProxy := "localhost,127.0.0.1,::1,.local"
	psVal := quotePowerShellSingle(norm)
	psNoProxy := quotePowerShellSingle(noProxy)
	bashVal := quoteBashSingle(norm)
	bashNoProxy := quoteBashSingle(noProxy)
	cmdVal := sanitizeCMDSetValue(norm)
	cmdNoProxy := sanitizeCMDSetValue(noProxy)
	return ProxyScriptSet{
		ProxyURL:        norm,
		PowerShellSet:   fmt.Sprintf(`$env:HTTP_PROXY=%s; $env:HTTPS_PROXY=%s; $env:NO_PROXY=%s`, psVal, psVal, psNoProxy),
		PowerShellUnset: `Remove-Item Env:HTTP_PROXY,Env:HTTPS_PROXY,Env:ALL_PROXY,Env:NO_PROXY -ErrorAction SilentlyContinue`,
		CMDSet:          fmt.Sprintf(`set "HTTP_PROXY=%s" && set "HTTPS_PROXY=%s" && set "NO_PROXY=%s"`, cmdVal, cmdVal, cmdNoProxy),
		CMDUnset:        `set HTTP_PROXY= && set HTTPS_PROXY= && set ALL_PROXY= && set NO_PROXY=`,
		BashSet:         fmt.Sprintf(`export HTTP_PROXY=%s HTTPS_PROXY=%s NO_PROXY=%s`, bashVal, bashVal, bashNoProxy),
		BashUnset:       `unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy`,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
