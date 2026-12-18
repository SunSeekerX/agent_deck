//go:build !windows

package uikit

// WindowCornerPreference selects the native Windows 11 DWM outer window corner style.
type WindowCornerPreference uint32

const (
	WindowCornerDefault    WindowCornerPreference = 0
	WindowCornerDoNotRound WindowCornerPreference = 1
	WindowCornerRound      WindowCornerPreference = 2
	WindowCornerRoundSmall WindowCornerPreference = 3
)

// SetWindowCornerPreference is a safe no-op on non-Windows platforms.
func SetWindowCornerPreference(_ uintptr, _ WindowCornerPreference) error {
	return nil
}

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
