//go:build !windows

package uikit

// SetWindowBorderColor is a safe no-op on non-Windows platforms.
func SetWindowBorderColor(_ uintptr, _ uint32, _ bool) error {
	return nil
}

// RegisterExplorerContextMenu is a safe no-op on non-Windows platforms.
func RegisterExplorerContextMenu(_, _ string) error {
	return nil
}

// UnregisterExplorerContextMenu is a safe no-op on non-Windows platforms.
func UnregisterExplorerContextMenu() error {
	return nil
}

// IsExplorerContextMenuRegistered always returns false on non-Windows platforms.
func IsExplorerContextMenuRegistered() bool {
	return false
}
