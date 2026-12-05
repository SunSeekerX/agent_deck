//go:build windows

package shell

import (
	"os"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

type nativeWindowPlacement struct {
	Length, Flags, ShowCmd   uint32
	MinPosition, MaxPosition struct{ X, Y int32 }
	NormalPosition           windows.Rect
}

type placementMonitorInfo struct {
	Size          uint32
	Monitor, Work windows.Rect
	Flags         uint32
}

var (
	procReadWindowPlacement  = trayUser32.NewProc("GetWindowPlacement")
	procPlacementMonitor     = trayUser32.NewProc("MonitorFromWindow")
	procPlacementMonitorInfo = trayUser32.NewProc("GetMonitorInfoW")
	procPlacementWindowStyle = trayUser32.NewProc("GetWindowLongPtrW")
)

func readWindowRestoreBounds(win *mygo.Window) (mygo.Rectangle, bool, bool) {
	if win == nil || win.IsDestroyed() || win.IsFullScreen() {
		return mygo.Rectangle{}, false, false
	}
	hwnd := win.NativeHandle()
	var owner uint32
	if _, _, _ = procTrayGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&owner))); hwnd == 0 || owner != uint32(os.Getpid()) {
		return mygo.Rectangle{}, false, false
	}
	pl := nativeWindowPlacement{Length: uint32(unsafe.Sizeof(nativeWindowPlacement{}))}
	if ok, _, _ := procReadWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&pl))); ok == 0 {
		return mygo.Rectangle{}, false, false
	}
	normal := placementRect(pl.NormalPosition)
	monitor, _, _ := procPlacementMonitor.Call(hwnd, 2)
	info, ok := readPlacementMonitorInfo(monitor)
	if normal.Width <= 0 || normal.Height <= 0 || !ok {
		return mygo.Rectangle{}, false, false
	}
	idx := int32(-20)
	exStyle, _, _ := procPlacementWindowStyle.Call(hwnd, uintptr(idx))
	normal = placementWorkspaceToScreen(normal, placementRect(info.Monitor), placementRect(info.Work), exStyle&0x80 != 0)
	var displays []windowPlacementDisplay
	for _, d := range mygo.Screen.Displays() {
		if mi, ok := readPlacementMonitorInfo(uintptr(d.ID)); ok {
			displays = append(displays, windowPlacementDisplay{Display: d, PixelBounds: placementRect(mi.Monitor)})
		}
	}
	bounds, ok := placementPixelsToDIPs(normal, displays)
	return bounds, placementRestoresMaximized(pl.ShowCmd, pl.Flags), ok
}

func readPlacementMonitorInfo(monitor uintptr) (placementMonitorInfo, bool) {
	info := placementMonitorInfo{Size: uint32(unsafe.Sizeof(placementMonitorInfo{}))}
	if monitor == 0 {
		return info, false
	}
	ok, _, _ := procPlacementMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	return info, ok != 0
}

func placementRect(r windows.Rect) mygo.Rectangle {
	return mygo.Rectangle{X: int(r.Left), Y: int(r.Top), Width: int(r.Right - r.Left), Height: int(r.Bottom - r.Top)}
}
