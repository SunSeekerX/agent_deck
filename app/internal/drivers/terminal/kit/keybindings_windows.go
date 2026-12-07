//go:build windows

package termkit

import (
	"fmt"
	"os"
	"path/filepath"

	appcfg "agent_deck/internal/core/config"
)

// DiscoverWindowsTerminalKeybindings 自动读取本机 Windows Terminal settings.json 中的自定义快捷键配置。
func DiscoverWindowsTerminalKeybindings() ([]appcfg.TerminalKeybinding, string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return nil, "", fmt.Errorf("LOCALAPPDATA not set")
	}
	candidates := []string{
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(localAppData, "Microsoft", "Windows Terminal", "settings.json"),
		filepath.Join(localAppData, "Microsoft", "Windows Terminal Preview", "settings.json"),
	}
	var firstFoundPath string
	var firstErr error
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if firstFoundPath == "" {
			firstFoundPath = p
		}
		kbs, perr := ParseWindowsTerminalKeybindings(string(data))
		if perr != nil {
			if firstErr == nil {
				firstErr = perr
			}
			continue
		}
		if len(kbs) > 0 {
			return kbs, p, nil
		}
	}
	if firstFoundPath != "" {
		return nil, firstFoundPath, firstErr
	}
	return nil, "", fmt.Errorf("Windows Terminal settings.json not found")
}
