//go:build windows

package uikit

import (
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"runtime/debug"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var (
	testCreateWindowExW   = trayUser32.NewProc("CreateWindowExW")
	testDestroyWindow     = trayUser32.NewProc("DestroyWindow")
	testGetWindowLongPtrW = trayUser32.NewProc("GetWindowLongPtrW")
	testIsZoomed          = trayUser32.NewProc("IsZoomed")
	testFindWindowW       = trayUser32.NewProc("FindWindowW")
	testLoadIconW         = trayUser32.NewProc("LoadIconW")
)

func requireLiveWin32UITest(t *testing.T) {
	t.Helper()
	if os.Getenv("MYGO_LIVE_WIN32_UI_TEST") != "1" {
		t.Skip("跳过真实 Win32 桌面弹窗/最大化/托盘测试（避免后台测试闪窗抢焦点）；设置 MYGO_LIVE_WIN32_UI_TEST=1 可启用实机验证")
	}
}

func createTestWin32Window(t *testing.T, titleStr string, style uintptr) uintptr {
	t.Helper()
	cls, err := syscall.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	title, err := syscall.UTF16PtrFromString(titleStr)
	if err != nil {
		t.Fatal(err)
	}
	hwnd, _, callErr := testCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		style,
		100, 100, 420, 320,
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW failed: %v", callErr)
	}
	return hwnd
}

func TestMyGoTrayVersionAndUIPIMessageFilter(t *testing.T) {
	for _, valid := range []string{"v1.0.0-beta.11", "v1.0.0-beta.12", "v1.0.0-beta.13"} {
		if !isVerifiedMyGoTrayVersion(valid) {
			t.Fatalf("expected isVerifiedMyGoTrayVersion(%q) == true", valid)
		}
	}
	for _, invalid := range []string{"", "v1.0.0-beta.10", "v1.0.0-beta.14", "v0.9.0"} {
		if isVerifiedMyGoTrayVersion(invalid) {
			t.Fatalf("expected isVerifiedMyGoTrayVersion(%q) == false", invalid)
		}
	}
	if !isVerifiedMyGoTrayABI() {
		t.Fatal("expected debug.ReadBuildInfo() check to accept current go.mod mygo version")
	}
	if isVerifiedMyGoTrayBuildInfo(&debug.BuildInfo{
		Deps: []*debug.Module{{
			Path:    "github.com/egoist/mygo",
			Version: "v1.0.0-beta.13",
			Replace: &debug.Module{Path: "../local-mygo"},
		}},
	}) {
		t.Fatal("expected replaced mygo module to be rejected by ABI guard")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const wsOverlappedWindow = 0x00CF0000
	hwnd := createTestWin32Window(t, "AgentDeckTrayFilterTest", wsOverlappedWindow)
	defer testDestroyWindow.Call(hwnd)

	if registerTaskbarCreatedMsg() == 0 {
		t.Fatal("RegisterWindowMessageW(TaskbarCreated) returned 0")
	}
	if !syncTrayCallbackFilter(hwnd, false) {
		t.Fatal("production tray callback policy rejected the process window")
	}
	t.Run("Elevated", func(t *testing.T) {
		if !windows.GetCurrentProcessToken().IsElevated() {
			t.Skip("requires an elevated test process")
		}
		if !isVerifiedMyGoTrayABI() {
			t.Fatal("missing verified MyGo ABI")
		}
	})
	syncTrayCallbackFilter(0, false)
	if !syncTrayCallbackFilter(hwnd, true) {
		t.Fatal("syncTrayCallbackFilter(hwnd, true) failed on real Win32 HWND")
	}
	if !syncTrayCallbackFilter(hwnd, true) {
		t.Fatal("idempotent syncTrayCallbackFilter(hwnd, true) returned false")
	}
	if syncTrayCallbackFilter(0, true) {
		t.Fatal("syncTrayCallbackFilter(0, true) must reset and return false")
	}

	uid := mygoTrayUID("agent-deck-win32-probe-test")
	if isWindowsTrayIconRegistered(hwnd, uid) {
		t.Fatal("unregistered tray icon must report false from Shell_NotifyIconGetRect")
	}

	t.Run("LiveExplorerTray", func(t *testing.T) {
		requireLiveWin32UITest(t)

		trayCls, _ := syscall.UTF16PtrFromString("Shell_TrayWnd")
		shellTray, _, _ := testFindWindowW.Call(uintptr(unsafe.Pointer(trayCls)), 0)
		if shellTray == 0 {
			t.Skip("Explorer is unavailable; cannot exercise notification area")
		}

		const (
			nimAdd     = 0
			nimDelete  = 2
			nifMessage = 0x01
			nifIcon    = 0x02
			nifTip     = 0x04
			idiApp     = 32512
		)
		hIcon, _, _ := testLoadIconW.Call(0, idiApp)
		var nid notifyIconDataW
		nid.Size = uint32(unsafe.Sizeof(nid))
		nid.Wnd = hwnd
		nid.ID = uid
		nid.Flags = nifMessage | nifIcon | nifTip
		nid.Msg = 0x8000 + 3
		nid.Icon = hIcon
		copy(nid.Tip[:], syscall.StringToUTF16("AgentDeck Probe"))

		added, _, _ := procTrayShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
		if added == 0 {
			t.Fatal("Explorer rejected NIM_ADD during live tray verification")
		}
		defer procTrayShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))

		if !isWindowsTrayIconRegistered(hwnd, uid) {
			t.Fatal("expected isWindowsTrayIconRegistered == true after NIM_ADD")
		}
		_, _, _ = procTrayShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		if isWindowsTrayIconRegistered(hwnd, uid) {
			t.Fatal("expected isWindowsTrayIconRegistered == false after NIM_DELETE")
		}
	})
}

func TestWin32RaiseAndFocusPreservesMaximizedTopmostAndNeverHangsOnFrozenThread(t *testing.T) {
	requireLiveWin32UITest(t)
	startFrozen := make(chan struct{})
	frozenReady := make(chan uintptr, 1)
	foregroundObserved := false
	activeHWND := windows.NewLazySystemDLL("user32.dll").NewProc("GetForegroundWindow")
	unfreeze := make(chan struct{})
	go func() {
		select {
		case <-startFrozen:
		case <-unfreeze:
			return
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		cls, _ := syscall.UTF16PtrFromString("STATIC")
		title, _ := syscall.UTF16PtrFromString("AgentDeckFrozenForeignWindow")
		h, _, _ := testCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), 0x10CF0000, 20, 20, 240, 180, 0, 0, 0, 0)
		var activated uintptr
		if h != 0 {
			activated, _, _ = procSetForegroundWindow.Call(h)
		}
		if activated != 0 {
			frozenReady <- h
		} else {
			frozenReady <- 0
		}
		<-unfreeze
		if h != 0 {
			_, _, _ = testDestroyWindow.Call(h)
		}
	}()
	defer close(unfreeze)

	const (
		gwlExStyle      = ^uintptr(19) // -20
		wsExTopmost     = 0x00000008
		swShowMaximized = 3
	)

	start := time.Now()
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		cls, _ := syscall.UTF16PtrFromString("STATIC")
		title, _ := syscall.UTF16PtrFromString("AgentDeckOwnUIWindow")
		hwnd, _, callErr := testCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), 0x00CF0000, 100, 100, 500, 360, 0, 0, 0, 0)
		if hwnd == 0 {
			t.Errorf("CreateWindowExW failed: %v", callErr)
			close(done)
			return
		}
		defer testDestroyWindow.Call(hwnd)

		_, _, _ = procShowWindow.Call(hwnd, swShowMaximized)
		close(startFrozen)
		candidate := <-frozenReady
		fg, _, _ := activeHWND.Call()
		foregroundObserved = candidate != 0 && fg == candidate
		RaiseAndFocusWindow(hwnd, true)
		ex1, _, _ := testGetWindowLongPtrW.Call(hwnd, gwlExStyle)
		zoomed1, _, _ := testIsZoomed.Call(hwnd)

		RaiseAndFocusWindow(hwnd, false)
		ex2, _, _ := testGetWindowLongPtrW.Call(hwnd, gwlExStyle)
		zoomed2, _, _ := testIsZoomed.Call(hwnd)

		if (ex1 & wsExTopmost) == 0 {
			t.Errorf("keepAlwaysOnTop=true failed to set WS_EX_TOPMOST: exStyle=0x%x", ex1)
		}
		if (ex2 & wsExTopmost) != 0 {
			t.Errorf("keepAlwaysOnTop=false failed to clear WS_EX_TOPMOST: exStyle=0x%x", ex2)
		}
		if zoomed1 == 0 || zoomed2 == 0 {
			t.Errorf("RaiseAndFocusWindow broke IsZoomed state: zoomed1=%d zoomed2=%d", zoomed1, zoomed2)
		}
		close(done)
	}()

	select {
	case <-done:
		if !foregroundObserved {
			t.Skip("Windows did not foreground the frozen test window")
		}
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Fatalf("RaiseAndFocusWindow took %v, want < 1s", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("RaiseAndFocusWindow timed out (>= 1s) against frozen foreground window")
	}
}

func TestTrayFilterRollsBackPartialGrant(t *testing.T) {
	const callback, taskbar = 0x8003, 0xc123
	for _, fail := range []uintptr{callback, taskbar} {
		var granted bool
		if enableTrayMessages(123, taskbar, func(hwnd, msg, action uintptr) bool {
			if hwnd != 123 {
				t.Fatal("wrong target")
			}
			if msg == fail && action == 1 {
				return false
			}
			if msg == callback {
				granted = action == 1
			}
			return true
		}) || granted {
			t.Fatal("partial filter must not allow hiding the window")
		}
	}
	if enableTrayMessages(123, 0, func(uintptr, uintptr, uintptr) bool { t.Fatal("invalid taskbar registration"); return true }) {
		t.Fatal("missing restart notification")
	}
}
