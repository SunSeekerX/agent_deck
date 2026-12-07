//go:build !windows

package termkit

// EnsureConsoleCtrlCEnabled 在非 Windows 平台上为空操作。
func EnsureConsoleCtrlCEnabled() {}
