//go:build !windows

package compare

import "errors"

// ShellExtensionStatus reports whether Windows Explorer integration is installed.
type ShellExtensionStatus struct {
	Installed bool   `json:"installed"`
	ExePath   string `json:"exePath"`
}

func QueryExplorerCompareMenu() ShellExtensionStatus { return ShellExtensionStatus{} }
func InstallExplorerCompareMenu(_, _, _ string) error {
	return errors.New("Explorer shell integration is only supported on Windows")
}
func UninstallExplorerCompareMenu() error { return nil }
