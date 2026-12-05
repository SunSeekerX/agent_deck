//go:build windows

package termkit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DiscoverWindowsTerminalSchemes 自动读取本机 Windows Terminal settings.json 中配置的全部自定义配色方案
func DiscoverWindowsTerminalSchemes() ([]ColorScheme, string, error) {
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localAppData == "" {
		return nil, "", fmt.Errorf("未检测到 LOCALAPPDATA 环境变量")
	}
	candidates := []string{
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(localAppData, "Microsoft", "Windows Terminal", "settings.json"),
		filepath.Join(localAppData, "Microsoft", "Windows Terminal Preview", "settings.json"),
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		schemes, _, err := ImportColorSchemes(raw, "Windows Terminal")
		if err != nil {
			return nil, path, fmt.Errorf("本机 Windows Terminal 配置文件中暂无自定义 schemes 条目")
		}
		return schemes, path, nil
	}
	return nil, "", fmt.Errorf("未找到本机 Windows Terminal settings.json")
}
