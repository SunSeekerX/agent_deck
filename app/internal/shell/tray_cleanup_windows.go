//go:build windows

package shell

import "golang.org/x/sys/windows"

var (
	trayUser32            = windows.NewLazySystemDLL("user32.dll")
	procTrayFindWindowExW = trayUser32.NewProc("FindWindowExW")
	procTrayGetWindowPID  = trayUser32.NewProc("GetWindowThreadProcessId")
	procTrayPostMessageW  = trayUser32.NewProc("PostMessageW")
)
