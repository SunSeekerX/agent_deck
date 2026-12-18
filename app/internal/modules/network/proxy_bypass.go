package netcheck

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
	"golang.org/x/net/proxy"
)

type proxyRouteCtxKey struct{}

// proxyRouteTracker 记录某次探测或测速请求实际是否经由代理（命中 NO_PROXY/ProxyOverride 时记录为直连）
type proxyRouteTracker struct {
	mu        sync.Mutex
	decided   bool
	usedProxy bool
	sawProxy  bool
	sawDirect bool
	mixed     bool
	proxyURL  string
}

func withProxyRouteTracker(ctx context.Context) (context.Context, *proxyRouteTracker) {
	if ctx == nil {
		ctx = context.Background()
	}
	t := &proxyRouteTracker{}
	return context.WithValue(ctx, proxyRouteCtxKey{}, t), t
}

func recordProxyRoute(ctx context.Context, usedProxy bool, proxyURL string) {
	if ctx == nil {
		return
	}
	t, ok := ctx.Value(proxyRouteCtxKey{}).(*proxyRouteTracker)
	if !ok || t == nil {
		return
	}
	t.mu.Lock()
	t.decided = true
	if usedProxy {
		t.usedProxy = true
		t.sawProxy = true
		if safe := RedactProxyURL(proxyURL); safe != "" {
			if t.proxyURL != "" && t.proxyURL != safe {
				t.mixed = true
			}
			t.proxyURL = safe
		}
	} else {
		t.sawDirect = true
	}
	t.mu.Unlock()
}

func (t *proxyRouteTracker) route(fallbackProxy string) string {
	if t == nil {
		return RedactProxyURL(fallbackProxy)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.decided {
		return RedactProxyURL(fallbackProxy)
	}
	if !t.usedProxy {
		return ""
	}
	if t.proxyURL != "" {
		return t.proxyURL
	}
	return RedactProxyURL(fallbackProxy)
}

// snapshot 返回该次请求（含重定向跳）的精确路由决策：是否经过代理、是否直连、是否发生混合跳转以及脱敏代理地址
func (t *proxyRouteTracker) snapshot() (decided, usedProxy, mixed bool, proxyURL string) {
	if t == nil {
		return false, false, false, ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.decided {
		return false, false, false, ""
	}
	if t.mixed || (t.sawProxy && t.sawDirect) {
		return true, t.sawProxy, true, t.proxyURL
	}
	return true, t.sawProxy, false, t.proxyURL
}

// effectiveRequestHostPort 为省略默认端口的 HTTP/HTTPS URL 补全 :80/:443，确保 NO_PROXY=host:443 等带端口例外规则准确命中
func effectiveRequestHostPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	hostPort := strings.TrimSpace(u.Host)
	if hostPort == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(hostPort); err == nil {
		return hostPort
	}
	host := strings.Trim(hostPort, "[]")
	switch strings.ToLower(strings.TrimSpace(u.Scheme)) {
	case "https", "wss":
		return net.JoinHostPort(host, "443")
	case "http", "ws":
		return net.JoinHostPort(host, "80")
	default:
		return hostPort
	}
}

// RedactProxyURL 剥离代理地址中的用户名与密码凭据，防止泄露至诊断文案、报告、缓存与数据库历史
func RedactProxyURL(raw string) string {
	return netproxy.RedactProxyURL(raw)
}

// AutoProxySnapshot 在一次任务内固定代理身份和例外规则，展示与缓存只保留脱敏名称和摘要。
type AutoProxySnapshot struct {
	proxy, source, bypass, override string
	err                             error
}

func ReadAutoProxy() *AutoProxySnapshot {
	cfg := netproxy.DetectProxyConfigFresh()
	return NewAutoProxySnapshot(cfg.EffectiveProxy, cfg.Source, cfg.EnvNoProxy, cfg.SysProxyOverride, nil)
}

func NewAutoProxySnapshot(proxy, source, bypass, override string, err error) *AutoProxySnapshot {
	return &AutoProxySnapshot{proxy: proxy, source: source, bypass: bypass, override: override, err: err}
}

func (p *AutoProxySnapshot) Display() string {
	if p == nil {
		return ""
	}
	return SanitizeAuditURL(p.proxy)
}

func (p *AutoProxySnapshot) Key() string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{p.proxy, p.source, p.bypass, p.override, fmt.Sprint(p.err != nil)}, "\x00"))))
}

func (p *AutoProxySnapshot) resolve(mode ProxyMode, custom string) (string, string, string, string, error) {
	if p != nil && mode == ProxyAuto {
		return p.proxy, p.source, p.bypass, p.override, p.err
	}
	return ResolveEffectiveProxyWithBypass(mode, custom)
}

// ResolveEffectiveProxyWithBypass 根据检测模式解析最终生效代理 URL、来源以及 NO_PROXY / Windows 系统代理例外规则
func ResolveEffectiveProxyWithBypass(mode ProxyMode, customProxy string) (proxyURL, source, noProxy, sysOverride string, err error) {
	switch mode {
	case ProxyDirect:
		return "", "direct", "", "", nil
	case ProxyCustom:
		norm := netproxy.NormalizeProxyURL(customProxy, "http")
		if norm == "" {
			return "", "custom", "", "", i18n.NewError("t_err_net_invalid_custom_proxy", "Invalid custom proxy address, e.g. http://127.0.0.1:7890 or socks5://127.0.0.1:7897", nil, nil)
		}
		return norm, "custom", "", "", nil
	default:
		cfg := netproxy.DetectProxyConfig()
		if cfg.EffectiveProxy != "" {
			return cfg.EffectiveProxy, cfg.Source, cfg.EnvNoProxy, cfg.SysProxyOverride, nil
		}
		return "", "direct", cfg.EnvNoProxy, cfg.SysProxyOverride, nil
	}
}

func detectDefaultBypassRules(proxyURL string) (noProxy, sysOverride string) {
	noProxy = strings.TrimSpace(os.Getenv("NO_PROXY"))
	if noProxy == "" {
		noProxy = strings.TrimSpace(os.Getenv("no_proxy"))
	}
	if strings.TrimSpace(proxyURL) == "" {
		return noProxy, ""
	}
	cfg := netproxy.DetectProxyConfig()
	if noProxy == "" {
		noProxy = cfg.EnvNoProxy
	}
	if cfg.SysProxyEnabled && cfg.SysProxyOverride != "" && strings.EqualFold(cfg.EffectiveProxy, strings.TrimSpace(proxyURL)) {
		sysOverride = cfg.SysProxyOverride
	}
	return noProxy, sysOverride
}

func applyProxyToTransport(tr *http.Transport, dialer *net.Dialer, proxyURL, noProxy, sysOverride string) error {
	p := strings.TrimSpace(proxyURL)
	if p == "" {
		return nil
	}
	u, err := url.Parse(p)
	if err != nil || u.Host == "" {
		return i18n.NewError("t_err_net_proxy_parse_failed", "Failed to parse proxy address: {proxy}", i18n.Args{"proxy": RedactProxyURL(p)}, nil)
	}
	safeProxy := RedactProxyURL(p)
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && shouldBypassProxy(effectiveRequestHostPort(req.URL), noProxy, sysOverride) {
				recordProxyRoute(req.Context(), false, "")
				return nil, nil
			}
			if req != nil {
				recordProxyRoute(req.Context(), true, safeProxy)
			}
			return u, nil
		}
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			pwd, _ := u.User.Password()
			auth = &proxy.Auth{
				User:     u.User.Username(),
				Password: pwd,
			}
		}
		socksDialer, serr := proxy.SOCKS5("tcp", u.Host, auth, dialer)
		if serr != nil {
			return i18n.NewError("t_err_net_socks5_init_failed", "Failed to initialize SOCKS5 proxy", nil, serr)
		}
		// 即使 SOCKS5 在 DialContext 拨号，仍通过 tr.Proxy 为每次请求（含复用连接）准确记录真实路由
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil {
				bypassed := shouldBypassProxy(effectiveRequestHostPort(req.URL), noProxy, sysOverride)
				recordProxyRoute(req.Context(), !bypassed, safeProxy)
			}
			return nil, nil
		}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if shouldBypassProxy(addr, noProxy, sysOverride) {
				recordProxyRoute(ctx, false, "")
				return dialer.DialContext(ctx, network, addr)
			}
			recordProxyRoute(ctx, true, safeProxy)
			if cd, ok := socksDialer.(proxy.ContextDialer); ok {
				return cd.DialContext(ctx, network, addr)
			}
			return socksDialer.Dial(network, addr)
		}
	default:
		return i18n.NewError("t_err_net_unsupported_proxy_scheme", "Unsupported proxy protocol: {scheme}", i18n.Args{"scheme": u.Scheme}, nil)
	}
	return nil
}

// buildDevNetProxyResolver 构造与 applyProxyToTransport 完全一致的按请求代理判定回调：
// 命中 NO_PROXY / Windows ProxyOverride 例外时记录为直连，否则保留含认证信息的原始代理地址供开发态重放复现（界面与导出层自动脱敏）。
func buildDevNetProxyResolver(proxyURL, noProxy, sysOverride string) func(*http.Request) (string, string) {
	rawProxy := strings.TrimSpace(proxyURL)
	if rawProxy == "" {
		return nil
	}
	return func(req *http.Request) (string, string) {
		if req != nil && req.URL != nil {
			if shouldBypassProxy(effectiveRequestHostPort(req.URL), noProxy, sysOverride) {
				return devnet.ProxyPolicyDirect, ""
			}
		}
		return devnet.ProxyPolicyCustom, rawProxy
	}
}

// shouldBypassProxy 判断目标 host[:port] 是否命中 NO_PROXY 或 Windows ProxyOverride 例外规则
func shouldBypassProxy(hostPort, envNoProxy, sysOverride string) bool {
	if strings.TrimSpace(envNoProxy) == "" && strings.TrimSpace(sysOverride) == "" {
		return false
	}
	raw := strings.TrimSpace(hostPort)
	if raw == "" {
		return false
	}
	host := raw
	port := ""
	if h, p, err := net.SplitHostPort(raw); err == nil {
		host, port = h, p
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "" {
		return false
	}
	ip := net.ParseIP(host)

	matchList := func(spec string) bool {
		if strings.TrimSpace(spec) == "" {
			return false
		}
		fields := strings.FieldsFunc(spec, func(r rune) bool {
			return r == ',' || r == ';'
		})
		for _, entry := range fields {
			rule := strings.ToLower(strings.TrimSpace(entry))
			if rule == "" {
				continue
			}
			if rule == "*" {
				return true
			}
			// Windows WinINET <local> 规则：匹配无点号内网主机名及本机环回
			if rule == "<local>" {
				if !strings.Contains(host, ".") || host == "localhost" || host == "127.0.0.1" || host == "::1" {
					return true
				}
				continue
			}
			// 剥离规则中的协议前缀（如 http://example.com）
			if idx := strings.Index(rule, "://"); idx >= 0 {
				rule = rule[idx+3:]
			}
			if slash := strings.Index(rule, "/"); slash >= 0 {
				// CIDR 网段匹配（如 10.0.0.0/8, 127.0.0.0/8）
				if ip != nil {
					if _, ipNet, err := net.ParseCIDR(rule); err == nil && ipNet.Contains(ip) {
						return true
					}
				}
				continue
			}
			// 支持 host:port 精确规则
			ruleHost := rule
			rulePort := ""
			if rh, rp, err := net.SplitHostPort(rule); err == nil {
				ruleHost, rulePort = rh, rp
			}
			ruleHost = strings.Trim(ruleHost, "[]")
			if rulePort != "" && port != "" && rulePort != port {
				continue
			}
			if rulePort != "" && port == "" {
				continue
			}
			if strings.Contains(ruleHost, "*") {
				if wildcardMatch(ruleHost, host) {
					return true
				}
				continue
			}
			// 域名后缀匹配（.example.com 或 example.com 匹配 example.com 及 sub.example.com）
			cleanRule := strings.TrimPrefix(ruleHost, ".")
			if host == cleanRule {
				return true
			}
			if ip == nil && cleanRule != "" && strings.HasSuffix(host, "."+cleanRule) {
				return true
			}
		}
		return false
	}

	return matchList(envNoProxy) || matchList(sysOverride)
}

func wildcardMatch(pattern, s string) bool {
	if pattern == "*" {
		return true
	}
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	rest := s[len(parts[0]):]
	last := parts[len(parts)-1]
	if !strings.HasSuffix(rest, last) {
		return false
	}
	rest = rest[:len(rest)-len(last)]
	for _, mid := range parts[1 : len(parts)-1] {
		if mid == "" {
			continue
		}
		idx := strings.Index(rest, mid)
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(mid):]
	}
	return true
}
