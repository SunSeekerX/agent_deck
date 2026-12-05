//go:build !windows

package sysnet

import (
	"os"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// DefaultSystemProxyOverride 为推荐默认代理例外规则
const DefaultSystemProxyOverride = "localhost;127.*;10.*;172.16.*;192.168.*;<local>"

// ReadSystemProxy 在非 Windows 平台返回环境变量只读摘要（WinINet 写入仅支持 Windows）
func ReadSystemProxy() (SystemProxyConfig, error) {
	srv := firstNonEmptyStr(os.Getenv("HTTPS_PROXY"), os.Getenv("https_proxy"), os.Getenv("HTTP_PROXY"), os.Getenv("http_proxy"))
	ov := firstNonEmptyStr(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"))
	return SystemProxyConfig{
		Supported: false,
		Enabled:   strings.TrimSpace(srv) != "",
		Server:    srv,
		Override:  ov,
	}, nil
}

// WriteSystemProxy 在非 Windows 平台返回平台不支持错误
func WriteSystemProxy(_ SystemProxyConfig) error {
	return i18n.NewError("t_sysnet_err_proxy_unsupported", "WinINet system proxy switching is only supported on Windows", nil, nil)
}
