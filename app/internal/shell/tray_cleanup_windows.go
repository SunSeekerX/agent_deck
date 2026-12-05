//go:build windows

package shell

import (
	"encoding/json"
	"hash/fnv"
	"os"
	"path/filepath"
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

var (
	trayUser32              = windows.NewLazySystemDLL("user32.dll")
	procTrayShellNotifyIcon = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	procTrayFindWindowExW   = trayUser32.NewProc("FindWindowExW")
	procTrayGetWindowPID    = trayUser32.NewProc("GetWindowThreadProcessId")
	procTrayIsWindow        = trayUser32.NewProc("IsWindow")
	procTrayGetClientRect   = trayUser32.NewProc("GetClientRect")
	procTrayPostMessageW    = trayUser32.NewProc("PostMessageW")
	trayStateMu             sync.Mutex
)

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
	started := pick(rec.ProcessStartTime != 0 && startFn != nil, func() uint64 { return startFn(owner) }, func() uint64 { return 0 })()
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
	path, curPID := pick(dataDir != "", filepath.Join(dataDir, "tray_handles.json"), ""), uint32(os.Getpid())
	var recs, next []trayHandleRecord
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &recs)
	}
	if mode == -1 && len(recs) == 0 {
		return
	}
	var hwnd uintptr
	if mode == 1 {
		cls, _ := syscall.UTF16PtrFromString("MyGoApp")
		for prev, pid := uintptr(0), uint32(0); cls != nil; {
			if prev, _, _ = procTrayFindWindowExW.Call(0, prev, uintptr(unsafe.Pointer(cls)), 0); prev == 0 {
				return
			}
			if _, _, _ = procTrayGetWindowPID.Call(prev, uintptr(unsafe.Pointer(&pid))); pid == curPID {
				hwnd = prev
				break
			}
		}
	}
	cleaned := mode == 0 && len(recs) == 0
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

func reapStaleTrayIcons(dataDir string)              { syncTrayRecords(dataDir, "", 0) }
func recordCurrentTrayHandle(dataDir, trayID string) { syncTrayRecords(dataDir, trayID, 1) }
func clearCurrentTrayHandle(dataDir string)          { syncTrayRecords(dataDir, "", -1) }
