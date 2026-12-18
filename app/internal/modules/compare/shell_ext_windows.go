//go:build windows

package compare

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	shellExtSelectLeftKey = "AgentDeckCompareSelectLeft"
	shellExtCompareToKey  = "AgentDeckCompareWithLeft"
)

// ShellExtensionStatus reports whether AgentDeck Compare Explorer context menus are installed under HKCU.
type ShellExtensionStatus struct {
	Installed bool   `json:"installed"`
	ExePath   string `json:"exePath"`
}

// QueryExplorerCompareMenu inspects HKCU\Software\Classes for AgentDeck Compare shell context entries (zero UAC).
func QueryExplorerCompareMenu() ShellExtensionStatus {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\*\shell\`+shellExtSelectLeftKey+`\command`, registry.QUERY_VALUE)
	if err != nil {
		return ShellExtensionStatus{}
	}
	defer k.Close()
	cmd, _, err := k.GetStringValue("")
	if err != nil || strings.TrimSpace(cmd) == "" {
		return ShellExtensionStatus{}
	}
	return ShellExtensionStatus{Installed: true, ExePath: cmd}
}

// InstallExplorerCompareMenu registers Beyond Compare-style right-click entries ("Select Left for Compare" &
// "Compare with Selected") for files and folders under HKCU\Software\Classes (no UAC needed).
func InstallExplorerCompareMenu(exePath string, selectLeftLabel, compareToLabel string) error {
	exe := strings.TrimSpace(exePath)
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return err
		}
	}
	exe = filepath.Clean(exe)
	if strings.TrimSpace(selectLeftLabel) == "" {
		selectLeftLabel = "AgentDeck: Select Left for Compare"
	}
	if strings.TrimSpace(compareToLabel) == "" {
		compareToLabel = "AgentDeck: Compare with Selected"
	}

	roots := []string{
		`Software\Classes\*\shell`,
		`Software\Classes\Directory\shell`,
	}
	for _, base := range roots {
		if err := writeShellMenuEntry(base+`\`+shellExtSelectLeftKey, selectLeftLabel, exe, fmt.Sprintf(`"%s" compare --select-left "%%1"`, exe)); err != nil {
			return err
		}
		if err := writeShellMenuEntry(base+`\`+shellExtCompareToKey, compareToLabel, exe, fmt.Sprintf(`"%s" compare --with-left "%%1"`, exe)); err != nil {
			return err
		}
	}
	return nil
}

// UninstallExplorerCompareMenu removes AgentDeck Compare Explorer context menu keys cleanly.
func UninstallExplorerCompareMenu() error {
	roots := []string{
		`Software\Classes\*\shell`,
		`Software\Classes\Directory\shell`,
	}
	for _, base := range roots {
		_ = deleteRegistryKeyRecursive(registry.CURRENT_USER, base+`\`+shellExtSelectLeftKey)
		_ = deleteRegistryKeyRecursive(registry.CURRENT_USER, base+`\`+shellExtCompareToKey)
	}
	return nil
}

func writeShellMenuEntry(keyPath, label, iconExe, command string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	_ = k.SetStringValue("", label)
	_ = k.SetStringValue("Icon", iconExe)
	_ = k.Close()

	ck, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath+`\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer ck.Close()
	return ck.SetStringValue("", command)
}

func deleteRegistryKeyRecursive(root registry.Key, keyPath string) error {
	k, err := registry.OpenKey(root, keyPath, registry.ENUMERATE_SUB_KEYS)
	if err == nil {
		if subs, serr := k.ReadSubKeyNames(-1); serr == nil {
			for _, sub := range subs {
				_ = deleteRegistryKeyRecursive(root, keyPath+`\`+sub)
			}
		}
		_ = k.Close()
	}
	return registry.DeleteKey(root, keyPath)
}
