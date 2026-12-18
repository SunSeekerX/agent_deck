//go:build windows

package uikit

import (
	"encoding/json"
	"hash/fnv"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"syscall"
	"unsafe"

	appcfg "agent_deck/internal/core/config"

	"golang.org/x/sys/windows"
)

type trayHandleRecord struct {
	PID              uint32 `json:"pid"`
	ProcessStartTime uint64 `json:"processStartTime,omitempty"`
	HWND             uint64 `json:"hwnd"`
	UID              uint32 `json:"uid"`
	TrayID           string `json:"trayId"`
}

type notifyIconDataW struct {
	Size           uint32
	Wnd            uintptr
	ID, Flags, Msg uint32
	Icon           uintptr
	Tip            [128]uint16
	State, Mask    uint32
	Info           [256]uint16
	Version        uint32
	InfoTitle      [64]uint16
	InfoFlags      uint32
	GUIDItem       [16]byte
	BalloonIcon    uintptr
}

type notifyIconIdentifier struct {
	Size     uint32
	Wnd      uintptr
	ID       uint32
	GUIDItem [16]byte
}

type trayIconRect struct {
	Left, Top, Right, Bottom int32
}

var (
	trayUser32                     = windows.NewLazySystemDLL("user32.dll")
	trayShell32                    = windows.NewLazySystemDLL("shell32.dll")
	procTrayShellNotifyIcon        = trayShell32.NewProc("Shell_NotifyIconW")
	procTrayShellNotifyIconGetRect = trayShell32.NewProc("Shell_NotifyIconGetRect")
	procTrayFindWindowExW          = trayUser32.NewProc("FindWindowExW")
	procTrayGetWindowPID           = trayUser32.NewProc("GetWindowThreadProcessId")
	procTrayIsWindow               = trayUser32.NewProc("IsWindow")
	procTrayGetClientRect          = trayUser32.NewProc("GetClientRect")
	procTrayPostMessageW           = trayUser32.NewProc("PostMessageW")
	procTrayMessageFilter          = trayUser32.NewProc("ChangeWindowMessageFilterEx")
	procTrayRegisterWindowMsgW     = trayUser32.NewProc("RegisterWindowMessageW")
	trayStateMu                    sync.Mutex
	trayFilterMu                   sync.Mutex
	trayCallbackWindow             uintptr
)

func isVerifiedMyGoTrayVersion(ver string) bool {
	switch ver {
	case "v1.0.0-beta.11", "v1.0.0-beta.12", "v1.0.0-beta.13":
		return true
	default:
		return false
	}
}

func isVerifiedMyGoTrayBuildInfo(info *debug.BuildInfo) bool {
	if info == nil {
		return false
	}
	for _, dep := range info.Deps {
		if dep == nil || dep.Path != "github.com/egoist/mygo" {
			continue
		}
		return dep.Replace == nil && isVerifiedMyGoTrayVersion(dep.Version)
	}
	return false
}

func isVerifiedMyGoTrayABI() bool {
	info, ok := debug.ReadBuildInfo()
	return ok && isVerifiedMyGoTrayBuildInfo(info)
}

func registerTaskbarCreatedMsg() uintptr {
	name, err := syscall.UTF16PtrFromString("TaskbarCreated")
	if err != nil {
		return 0
	}
	msg, _, _ := procTrayRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(name)))
	return msg
}

// 只为本进程的 MyGoApp 接收 Explorer 托盘回调与 TaskbarCreated 重建通知。依赖升级后需重新核对私有消息编号。
func setTrayMessage(hwnd, msg, action uintptr) bool {
	ok, _, _ := procTrayMessageFilter.Call(hwnd, msg, action, 0)
	return ok != 0
}

// Explorer must be able to deliver both clicks and the taskbar restart notification.
func enableTrayMessages(hwnd, taskbar uintptr, set func(uintptr, uintptr, uintptr) bool) bool {
	const callback, reset, allow = 0x8000 + 3, 0, 1
	if taskbar == 0 || !set(hwnd, callback, allow) {
		return false
	}
	if !set(hwnd, taskbar, allow) {
		set(hwnd, callback, reset)
		return false
	}
	return true
}

func syncTrayCallbackFilter(hwnd uintptr, forceForTest bool) bool {
	trayFilterMu.Lock()
	defer trayFilterMu.Unlock()
	if hwnd == trayCallbackWindow && hwnd != 0 {
		return true
	}
	if old := trayCallbackWindow; old != 0 {
		setTrayMessage(old, 0x8000+3, 0)
		if msg := registerTaskbarCreatedMsg(); msg != 0 {
			setTrayMessage(old, msg, 0)
		}
		trayCallbackWindow = 0
	}
	if hwnd == 0 {
		return false
	}
	if !forceForTest {
		if !windows.GetCurrentProcessToken().IsElevated() {
			return true
		}
		if !isVerifiedMyGoTrayABI() {
			return false
		}
	}
	if !enableTrayMessages(hwnd, registerTaskbarCreatedMsg(), setTrayMessage) {
		return false
	}
	trayCallbackWindow = hwnd
	return true
}

func syncTrayCallbackWindow(hwnd uintptr) {
	_ = syncTrayCallbackFilter(hwnd, false)
}

func findCurrentProcessMyGoAppHWND() uintptr {
	curPID := uint32(os.Getpid())
	cls, err := syscall.UTF16PtrFromString("MyGoApp")
	if err != nil {
		return 0
	}
	for _, parent := range []uintptr{0, ^uintptr(2)} {
		var prev uintptr
		for {
			next, _, _ := procTrayFindWindowExW.Call(parent, prev, uintptr(unsafe.Pointer(cls)), 0)
			if next == 0 {
				break
			}
			var pid uint32
			_, _, _ = procTrayGetWindowPID.Call(next, uintptr(unsafe.Pointer(&pid)))
			if pid == curPID {
				return next
			}
			prev = next
		}
	}
	return 0
}

// isWindowsTrayIconRegistered 使用 Shell_NotifyIconGetRect 核验 Explorer 通知区是否真实持有该 (hwnd, trayUID) 图标。
// S_OK (0) 表示在任务栏可见，S_FALSE (1) 表示在通知区溢出面板内（均 >= 0）；负数 HRESULT 表示未注册或已被拒绝。
func isWindowsTrayIconRegistered(hwnd uintptr, trayUID uint32) bool {
	if hwnd == 0 || trayUID == 0 {
		return false
	}
	if live, _, _ := procTrayIsWindow.Call(hwnd); live == 0 {
		return false
	}
	ident := notifyIconIdentifier{
		Size: uint32(unsafe.Sizeof(notifyIconIdentifier{})),
		Wnd:  hwnd,
		ID:   trayUID,
	}
	var rc trayIconRect
	hr, _, _ := procTrayShellNotifyIconGetRect.Call(
		uintptr(unsafe.Pointer(&ident)),
		uintptr(unsafe.Pointer(&rc)),
	)
	return int32(hr) >= 0
}

func VerifyCurrentProcessTrayIcon(trayID string) bool {
	hwnd := findCurrentProcessMyGoAppHWND()
	if hwnd == 0 {
		return false
	}
	return syncTrayCallbackFilter(hwnd, false) && isWindowsTrayIconRegistered(hwnd, mygoTrayUID(trayID))
}

func mygoTrayUID(id string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return h.Sum32() | (1 << 31)
}

func trayProcessStartTime(pid uint32) uint64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if pid == 0 || err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) == nil {
		return uint64(c.HighDateTime)<<32 | uint64(c.LowDateTime)
	}
	return 0
}
func trayWindowOwner(hwnd uintptr) (uint32, bool) {
	if r, _, _ := procTrayIsWindow.Call(hwnd); hwnd == 0 || r == 0 {
		return 0, false
	}
	var pid uint32
	_, _, _ = procTrayGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid, true
}
func evaluateTrayReapRecord(rec trayHandleRecord, ownerFn func(uintptr) (uint32, bool), startFn func(uint32) uint64) (keep, del bool) {
	if rec.HWND == 0 || rec.UID == 0 || ownerFn == nil {
		return rec.HWND != 0 && rec.UID != 0, false
	}
	owner, live := ownerFn(uintptr(rec.HWND))
	if !live || owner == 0 {
		return live, !live
	}
	var started uint64
	if rec.ProcessStartTime != 0 && startFn != nil {
		started = startFn(owner)
	}
	return owner == rec.PID && (started == 0 || started == rec.ProcessStartTime), false
}
func findWin(parent uintptr, name string) uintptr {
	cls, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	h, _, _ := procTrayFindWindowExW.Call(parent, 0, uintptr(unsafe.Pointer(cls)), 0)
	return h
}
func refreshExplorerTrayArea() {
	sweep := func(tb uintptr) {
		var r struct{ Left, Top, Right, Bottom int32 }
		if ok, _, _ := procTrayGetClientRect.Call(tb, uintptr(unsafe.Pointer(&r))); tb != 0 && ok != 0 {
			for y := int32(4); y < r.Bottom; y += 16 {
				for x := int32(4); x < r.Right; x += 16 {
					_, _, _ = procTrayPostMessageW.Call(tb, 0x0200, 0, uintptr((uint32(y)<<16)|(uint32(x)&0xFFFF)))
				}
			}
		}
	}
	if n := findWin(findWin(0, "Shell_TrayWnd"), "TrayNotifyWnd"); n != 0 {
		sweep(findWin(findWin(n, "SysPager"), "ToolbarWindow32"))
		sweep(findWin(n, "ToolbarWindow32"))
	}
	sweep(findWin(findWin(0, "NotifyIconOverflowWindow"), "ToolbarWindow32"))
}
func syncTrayRecords(dataDir, trayID string, mode int) {
	trayStateMu.Lock()
	defer trayStateMu.Unlock()
	if dataDir == "" {
		dataDir, _ = appcfg.DefaultDir()
	}
	var path string
	if dataDir != "" {
		path = filepath.Join(dataDir, "tray_handles.json")
	}
	curPID := uint32(os.Getpid())
	var recs, next []trayHandleRecord
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &recs)
	}
	if mode == -1 && len(recs) == 0 {
		syncTrayCallbackWindow(0)
		return
	}
	var hwnd uintptr
	if mode == 1 {
		if hwnd = findCurrentProcessMyGoAppHWND(); hwnd == 0 {
			return
		}
	}
	if mode != 0 {
		syncTrayCallbackWindow(hwnd)
	}
	cleaned := false
	for _, rec := range recs {
		if mode != 0 && rec.PID == curPID {
			continue
		}
		if keep, del := evaluateTrayReapRecord(rec, trayWindowOwner, trayProcessStartTime); keep {
			next = append(next, rec)
		} else if mode == 0 {
			if live, _, _ := procTrayIsWindow.Call(uintptr(rec.HWND)); del && live == 0 {
				nid := notifyIconDataW{Size: uint32(unsafe.Sizeof(notifyIconDataW{})), Wnd: uintptr(rec.HWND), ID: rec.UID}
				_, _, _ = procTrayShellNotifyIcon.Call(2, uintptr(unsafe.Pointer(&nid)))
			}
			cleaned = true
		}
	}
	if mode == 1 {
		next = append(next, trayHandleRecord{PID: curPID, ProcessStartTime: trayProcessStartTime(curPID), HWND: uint64(hwnd), UID: mygoTrayUID(trayID), TrayID: trayID})
	}
	if path != "" {
		if len(next) == 0 {
			_ = os.Remove(path)
		} else if raw, err := json.Marshal(next); err == nil {
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			_ = os.WriteFile(path, raw, 0o600)
		}
	}
	if cleaned {
		refreshExplorerTrayArea()
	}
}

func ReapStaleTrayIcons(dataDir string)              { syncTrayRecords(dataDir, "", 0) }
func RecordCurrentTrayHandle(dataDir, trayID string) { syncTrayRecords(dataDir, trayID, 1) }
func ClearCurrentTrayHandle(dataDir string)          { syncTrayRecords(dataDir, "", -1) }
