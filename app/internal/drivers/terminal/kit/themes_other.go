//go:build !windows

package termkit

import "fmt"

// DiscoverWindowsTerminalSchemes 在非 Windows 平台返回提示
func DiscoverWindowsTerminalSchemes() ([]ColorScheme, string, error) {
	return nil, "", fmt.Errorf("仅 Windows 平台支持自动读取本机 Windows Terminal 配置")
}
