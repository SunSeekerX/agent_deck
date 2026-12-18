//go:build !windows

package uikit

// RaiseAndFocusWindow is a no-op on non-Windows platforms where host window methods handle activation.
func RaiseAndFocusWindow(_ uintptr, _ bool) {}
