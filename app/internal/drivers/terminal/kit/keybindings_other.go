//go:build !windows

package termkit

import (
	"fmt"

	appcfg "agent_deck/internal/core/config"
)

// DiscoverWindowsTerminalKeybindings 在非 Windows 平台返回不可用提示。
func DiscoverWindowsTerminalKeybindings() ([]appcfg.TerminalKeybinding, string, error) {
	return nil, "", fmt.Errorf("Windows Terminal settings.json is only available on Windows")
}
