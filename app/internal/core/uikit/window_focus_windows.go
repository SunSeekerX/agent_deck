//go:build windows

package uikit

import "golang.org/x/sys/windows"

const (
	swShowFocus   = 5
	swRestore     = 9
	hwndTopmost   = ^uintptr(0)
	hwndNotopmost = ^uintptr(1)
	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpShowWindow = 0x0040
)

var (
	user32Focus             = windows.NewLazySystemDLL("user32.dll")
	procBringWindowToTop    = user32Focus.NewProc("BringWindowToTop")
	procIsIconic            = user32Focus.NewProc("IsIconic")
	procIsWindow            = user32Focus.NewProc("IsWindow")
	procIsWindowVisible     = user32Focus.NewProc("IsWindowVisible")
	procSetForegroundWindow = user32Focus.NewProc("SetForegroundWindow")
	procSetWindowPos        = user32Focus.NewProc("SetWindowPos")
	procShowWindow          = user32Focus.NewProc("ShowWindow")
)

// RaiseAndFocusWindow raises hwnd to the top of the Z-order and requests foreground focus
// without attaching foreign thread input queues, preserving HWND_TOPMOST only when keepAlwaysOnTop is true.
func RaiseAndFocusWindow(hwnd uintptr, keepAlwaysOnTop bool) {
	if hwnd == 0 {
		return
	}
	if valid, _, _ := procIsWindow.Call(hwnd); valid == 0 {
		return
	}
	if minimized, _, _ := procIsIconic.Call(hwnd); minimized != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
	} else if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
		_, _, _ = procShowWindow.Call(hwnd, swShowFocus)
	}
	_, _, _ = procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	if !keepAlwaysOnTop {
		_, _, _ = procSetWindowPos.Call(hwnd, hwndNotopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	}
	_, _, _ = procBringWindowToTop.Call(hwnd)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}
