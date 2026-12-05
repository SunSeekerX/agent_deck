package envmgr

import (
	"strings"

	"agent_deck/internal/kit/netproxy"
)

// ParseWindowsProxyServer 解析 Windows 注册表 ProxyServer 字符串（转发至 L0 kit/netproxy）
func ParseWindowsProxyServer(raw string) (preferred string, byScheme map[string]string) {
	return netproxy.ParseWindowsProxyServer(raw)
}

// NormalizeProxyURL 将可能省略协议头的代理地址标准化为合法 URL（转发至 L0 kit/netproxy）
func NormalizeProxyURL(raw, defaultScheme string) string {
	return netproxy.NormalizeProxyURL(raw, defaultScheme)
}

// RedactProxyURL 剥离代理 URL 中的用户名与密码凭据（转发至 L0 kit/netproxy）
func RedactProxyURL(raw string) string {
	return netproxy.RedactProxyURL(raw)
}

// ResolveProxyConfig 综合环境变量与 Windows 系统代理计算最终有效代理（转发至 L0 kit/netproxy）
func ResolveProxyConfig(cfg ProxyConfig) ProxyConfig {
	return ProxyConfig(netproxy.ResolveProxyConfig(netproxy.ProxyConfig(cfg)))
}

// BuildProxyScripts 为指定代理 URL 生成防注入的 PowerShell / CMD / Bash 脚本（转发至 L0 kit/netproxy）
func BuildProxyScripts(proxyURL string) ProxyScriptSet {
	return ProxyScriptSet(netproxy.BuildProxyScripts(proxyURL))
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
