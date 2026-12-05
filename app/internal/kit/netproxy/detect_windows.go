//go:build windows

package netproxy

import (
	"strings"

	winreg "golang.org/x/sys/windows/registry"
)

func readSystemProxy(cfg *ProxyConfig) {
	if cfg == nil {
		return
	}
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, winreg.QUERY_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if enabled, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		cfg.SysProxyEnabled = enabled != 0
	}
	if srv, _, err := k.GetStringValue("ProxyServer"); err == nil {
		cfg.SysProxyServer = strings.TrimSpace(srv)
	}
	if ov, _, err := k.GetStringValue("ProxyOverride"); err == nil {
		cfg.SysProxyOverride = strings.TrimSpace(ov)
	}
	if pac, _, err := k.GetStringValue("AutoConfigURL"); err == nil {
		cfg.SysAutoConfigURL = strings.TrimSpace(pac)
	}
}
