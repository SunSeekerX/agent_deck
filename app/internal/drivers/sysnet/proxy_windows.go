//go:build windows

package sysnet

import (
	"errors"
	"strings"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

const (
	winINetSettingsRegPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

	internetOptionRefresh         = 37
	internetOptionSettingsChanged = 39

	// DefaultSystemProxyOverride 为 Windows 系统代理推荐默认例外规则
	DefaultSystemProxyOverride = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>"
)

var (
	modWinINetSysNet       = windows.NewLazySystemDLL("wininet.dll")
	procInternetSetOptionW = modWinINetSysNet.NewProc("InternetSetOptionW")
)

// ReadSystemProxy 纯 Go 读取当前用户 HKCU WinINet 系统代理设置（免 UAC、零子进程）
func ReadSystemProxy() (SystemProxyConfig, error) {
	cfg := SystemProxyConfig{Supported: true}
	k, err := winreg.OpenKey(winreg.CURRENT_USER, winINetSettingsRegPath, winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return cfg, nil
		}
		return cfg, i18n.NewError("t_sysnet_err_proxy_read_failed", "Failed to read Windows system proxy settings", nil, err)
	}
	defer k.Close()

	if en, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		cfg.Enabled = en != 0
	}
	if srv, _, err := k.GetStringValue("ProxyServer"); err == nil {
		cfg.Server = strings.TrimSpace(srv)
	}
	if ov, _, err := k.GetStringValue("ProxyOverride"); err == nil {
		cfg.Override = strings.TrimSpace(ov)
	}
	if pac, _, err := k.GetStringValue("AutoConfigURL"); err == nil {
		cfg.AutoConfigURL = strings.TrimSpace(pac)
	}
	if ad, _, err := k.GetIntegerValue("AutoDetect"); err == nil {
		cfg.AutoDetect = ad != 0
	}
	return cfg, nil
}

// WriteSystemProxy 纯 Go 写入 HKCU WinINet 系统代理并立即通过 InternetSetOptionW 广播生效（免 UAC）
func WriteSystemProxy(cfg SystemProxyConfig) error {
	server := strings.TrimSpace(cfg.Server)
	override := strings.TrimSpace(cfg.Override)
	pac := strings.TrimSpace(cfg.AutoConfigURL)

	if cfg.Enabled && server == "" {
		return i18n.NewError("t_sysnet_err_proxy_server_empty", "Proxy server address cannot be empty when enabling system proxy", nil, nil)
	}

	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, winINetSettingsRegPath, winreg.QUERY_VALUE|winreg.SET_VALUE)
	if err != nil {
		return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to open Windows Internet Settings registry key", nil, err)
	}
	defer k.Close()

	var enableVal uint32
	if cfg.Enabled {
		enableVal = 1
	}
	if err := k.SetDWordValue("ProxyEnable", enableVal); err != nil {
		return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to update ProxyEnable in registry", nil, err)
	}

	if server != "" {
		if err := k.SetStringValue("ProxyServer", server); err != nil {
			return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to update ProxyServer in registry", nil, err)
		}
	} else {
		if err := k.DeleteValue("ProxyServer"); err != nil && !errors.Is(err, winreg.ErrNotExist) {
			return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to clear ProxyServer in registry", nil, err)
		}
	}

	if override != "" {
		if err := k.SetStringValue("ProxyOverride", override); err != nil {
			return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to update ProxyOverride in registry", nil, err)
		}
	} else {
		if err := k.DeleteValue("ProxyOverride"); err != nil && !errors.Is(err, winreg.ErrNotExist) {
			return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to clear ProxyOverride in registry", nil, err)
		}
	}

	if pac != "" {
		if err := k.SetStringValue("AutoConfigURL", pac); err != nil {
			return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to update AutoConfigURL in registry", nil, err)
		}
	} else {
		if err := k.DeleteValue("AutoConfigURL"); err != nil && !errors.Is(err, winreg.ErrNotExist) {
			return i18n.NewError("t_sysnet_err_proxy_write_failed", "Failed to clear AutoConfigURL in registry", nil, err)
		}
	}

	// 通知 WinINet 立即刷新系统代理设置
	notifyWinINetProxyChanged()
	return nil
}

func notifyWinINetProxyChanged() {
	_, _, _ = procInternetSetOptionW.Call(0, internetOptionSettingsChanged, 0, 0)
	_, _, _ = procInternetSetOptionW.Call(0, internetOptionRefresh, 0, 0)
}
