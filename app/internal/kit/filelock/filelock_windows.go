//go:build windows

package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

const (
	errSharingViolation syscall.Errno = 32
	errLockViolation    syscall.Errno = 33
	errDirNotEmpty      syscall.Errno = 145
	errMoreData         uint32        = 234

	rmAppUnknown     uint32 = 0
	rmAppMainWindow  uint32 = 1
	rmAppOtherWindow uint32 = 2
	rmAppService     uint32 = 3
	rmAppExplorer    uint32 = 4
	rmAppConsole     uint32 = 5
	rmAppCritical    uint32 = 1000
	rmCchMaxAppName         = 255
	rmCchMaxSvcName         = 63
	rmCchSessionKey         = 33

	wmClose = 0x0010
)

type rmUniqueProcess struct {
	ProcessID        uint32
	ProcessStartTime windows.Filetime
}

type rmProcessInfo struct {
	Process          rmUniqueProcess
	AppName          [rmCchMaxAppName + 1]uint16
	ServiceShortName [rmCchMaxSvcName + 1]uint16
	ApplicationType  uint32
	AppStatus        uint32
	TSSessionId      uint32
	Restartable      int32
}

var (
	modRstrtmgr            = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession     = modRstrtmgr.NewProc("RmStartSession")
	procRmRegisterResource = modRstrtmgr.NewProc("RmRegisterResources")
	procRmGetList          = modRstrtmgr.NewProc("RmGetList")
	procRmEndSession       = modRstrtmgr.NewProc("RmEndSession")

	modUser32            = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows      = modUser32.NewProc("EnumWindows")
	procGetWindowPID     = modUser32.NewProc("GetWindowThreadProcessId")
	procPostMessageW     = modUser32.NewProc("PostMessageW")
	procIsWindow         = modUser32.NewProc("IsWindow")
	procIsWindowVisible  = modUser32.NewProc("IsWindowVisible")
	procGetWindowTextW   = modUser32.NewProc("GetWindowTextW")
	procGetWindowTextLen = modUser32.NewProc("GetWindowTextLengthW")
	rmEnumWindowsCbCache = syscall.NewCallback(rmEnumWindowsCallback)
)

type rmEnumState struct {
	targetPID uint32
	posted    int
}

var (
	rmEnumMu  sync.Mutex
	rmEnumCur rmEnumState
)

func rmEnumWindowsCallback(hwnd uintptr, _ uintptr) uintptr {
	var pid uint32
	_, _, _ = procGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == rmEnumCur.targetPID {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
		rmEnumCur.posted++
	}
	return 1
}

func isSharingOrLockErrorOS(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == errSharingViolation || errno == errLockViolation || errno == errDirNotEmpty
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "being used by another process") ||
		strings.Contains(msg, "sharing violation") ||
		strings.Contains(msg, "lock violation") ||
		strings.Contains(msg, "0x80070020") ||
		strings.Contains(msg, "0x80070021") ||
		strings.Contains(msg, "0x80070091") ||
		strings.Contains(msg, "0x80270027") ||
		strings.Contains(msg, "directory is not empty") ||
		strings.Contains(msg, "另一个程序正在使用此文件")
}

func isValidWindow(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindow.Call(hwnd)
	return r != 0
}

// inspectFileLocksDetailedOS 调用 Windows Restart Manager API 精确查询文件占用进程（目录自动走抽样+进程模块/工作目录/句柄表联合检测）
func inspectFileLocksDetailedOS(path string) (InspectReport, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	if info, serr := os.Stat(absPath); serr == nil && info.IsDir() {
		return inspectDirLocksWindows(absPath)
	}
	lockers, err := inspectSingleFileLocksRM(absPath)
	return InspectReport{
		Lockers:    lockers,
		Incomplete: err != nil,
	}, err
}

func inspectSingleFileLocksRM(absPath string) ([]LockerProcess, error) {
	var session uint32
	var sessionKey [rmCchSessionKey]uint16
	r1, _, _ := procRmStartSession.Call(
		uintptr(unsafe.Pointer(&session)),
		0,
		uintptr(unsafe.Pointer(&sessionKey[0])),
	)
	if r1 != 0 {
		return nil, i18n.NewError("t_err_filelock_rm_start_failed", "Failed to start Restart Manager session (code {code})", i18n.Args{"code": r1}, nil)
	}
	defer procRmEndSession.Call(uintptr(session))

	pathUTF16, err := windows.UTF16PtrFromString(absPath)
	if err != nil {
		return nil, err
	}
	files := []*uint16{pathUTF16}
	r1, _, _ = procRmRegisterResource.Call(
		uintptr(session),
		uintptr(len(files)),
		uintptr(unsafe.Pointer(&files[0])),
		0, 0,
		0, 0,
	)
	if r1 != 0 {
		return nil, i18n.NewError("t_err_filelock_rm_register_failed", "Failed to register resource path for lock inspection (code {code})", i18n.Args{"code": r1}, nil)
	}

	var needed uint32
	var count uint32
	var rebootReasons uint32
	r1, _, _ = procRmGetList.Call(
		uintptr(session),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		0,
		uintptr(unsafe.Pointer(&rebootReasons)),
	)
	if r1 == 0 && needed == 0 {
		return nil, nil
	}
	if r1 != uintptr(errMoreData) && r1 != 0 {
		return nil, i18n.NewError("t_err_filelock_rm_query_failed", "Failed to query locking processes (code {code})", i18n.Args{"code": r1}, nil)
	}

	bufSize := needed + 8
	infos := make([]rmProcessInfo, bufSize)
	count = bufSize
	r1, _, _ = procRmGetList.Call(
		uintptr(session),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&infos[0])),
		uintptr(unsafe.Pointer(&rebootReasons)),
	)
	if r1 != 0 && r1 != uintptr(errMoreData) {
		return nil, i18n.NewError("t_err_filelock_rm_details_failed", "Failed to read locking process details (code {code})", i18n.Args{"code": r1}, nil)
	}

	selfPID := uint32(os.Getpid())
	seen := map[uint32]bool{}
	out := make([]LockerProcess, 0, count)
	for i := uint32(0); i < count; i++ {
		info := infos[i]
		pid := info.Process.ProcessID
		if pid == 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		exePath := queryProcessImagePath(pid)
		name := filepath.Base(exePath)
		if name == "." || name == `\` {
			name = ""
		}
		appName := windows.UTF16ToString(info.AppName[:])
		svcName := windows.UTF16ToString(info.ServiceShortName[:])
		if name == "" && appName != "" {
			name = appName
		}
		startTime := filetimeToUint64(info.Process.ProcessStartTime)
		if startTime == 0 {
			startTime = queryProcessStartTime(pid)
		}
		critical := info.ApplicationType == rmAppCritical || info.ApplicationType == rmAppExplorer || isProtectedSystemProcess(name)
		manualOnly := isIDEWindowHostExe(name)
		out = append(out, LockerProcess{
			PID:             pid,
			StartTime:       startTime,
			Name:            name,
			AppName:         appName,
			ExePath:         exePath,
			ServiceName:     svcName,
			AppType:         rmAppTypeLabel(info.ApplicationType),
			ManualCloseOnly: manualOnly,
			Critical:        critical,
			IsSelf:          pid == selfPID,
		})
	}
	return out, nil
}

func queryProcessImagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

func rmAppTypeLabel(t uint32) string {
	switch t {
	case rmAppMainWindow:
		return i18n.T("t_err_filelock_type_main_window")
	case rmAppOtherWindow:
		return i18n.T("t_err_filelock_type_other_window")
	case rmAppService:
		return i18n.T("t_err_filelock_type_service")
	case rmAppExplorer:
		return i18n.T("t_err_filelock_type_explorer")
	case rmAppConsole:
		return i18n.T("t_err_filelock_type_console")
	case rmAppCritical:
		return i18n.T("t_err_filelock_type_critical")
	default:
		return i18n.T("t_err_filelock_type_background")
	}
}

func filetimeToUint64(ft windows.Filetime) uint64 {
	return (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
}

func queryProcessStartTime(pid uint32) uint64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0
	}
	return filetimeToUint64(creation)
}

func verifyProcessIdentityHandle(h windows.Handle, expectedStart uint64) (same bool, exited bool) {
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err == nil && code != 259 {
		return false, true
	}
	if expectedStart == 0 {
		return false, false
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return false, false
	}
	return filetimeToUint64(creation) == expectedStart, false
}

func queryWindowTitleWin(hwnd uintptr) string {
	tLen, _, _ := procGetWindowTextLen.Call(hwnd)
	if tLen == 0 || tLen > 2048 {
		return ""
	}
	buf := make([]uint16, tLen+1)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf[:n]))
}

func verifyWindowMatchesProcessAndProject(hwnd uintptr, expectedPID uint32, expectedTitle, exeName string) bool {
	if !isValidWindow(hwnd) || strings.TrimSpace(expectedTitle) == "" {
		return false
	}
	var pid uint32
	_, _, _ = procGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid != 0 && pid == expectedPID && queryWindowTitleWin(hwnd) == expectedTitle
}

func currentlyOccupies(proc LockerProcess) (bool, error) {
	if proc.observedPath == "" {
		return false, windows.ERROR_INVALID_PARAMETER
	}
	// 终端通常只持有当前目录。先复核当前工作目录，再回退到文件或模块探测。
	if proc.WindowHandle == 0 && proc.StartTime != 0 && !isIDEWindowHostExe(proc.Name) {
		if cwd, _ := queryProcessPEBPaths64(proc.PID); cwd != "" && isPathInsideDirWin(cwd, normalizeWinDirPrefix(proc.observedPath)) {
			return true, nil
		}
	}
	report, err := InspectFileLocksDetailed(proc.observedPath)
	if err != nil {
		return false, err
	}
	for _, cur := range report.Lockers {
		if cur.PID == proc.PID && cur.StartTime == proc.StartTime && strings.EqualFold(cur.Name, proc.Name) &&
			cur.WindowHandle == proc.WindowHandle && !cur.ManualCloseOnly && !cur.IsSelf && !cur.Critical {
			return true, nil
		}
	}
	if report.Incomplete {
		return false, windows.ERROR_PARTIAL_COPY
	}
	return false, nil
}

func lockerGone(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_FOUND)
}

func terminateProcessByLocker(proc LockerProcess, force bool) error {
	if proc.ManualCloseOnly {
		return i18n.NewError("t_err_filelock_manual_close_ide", "Please close this project window manually in the IDE and recheck", nil, nil)
	}
	pid := proc.PID
	if proc.StartTime == 0 {
		return i18n.NewError("t_err_filelock_open_proc_verify", "Failed to open process PID {pid} (unable to verify process identity safely)", i18n.Args{"pid": pid}, nil)
	}

	// 先打开并全程持有目标进程句柄（Windows 内核在所有句柄关闭前不会复用该 PID），
	// 在同一句柄生命周期内完成身份核验、WM_CLOSE、等待与 TerminateProcess，彻底消除 TOCTOU PID 复用竞态。
	hGuard, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		if lockerGone(err) {
			return nil
		}
		return i18n.NewError("t_err_filelock_open_proc_verify", "Failed to open process PID {pid} (unable to verify process identity safely)", i18n.Args{"pid": pid}, err)
	}
	defer windows.CloseHandle(hGuard)

	same, exited := verifyProcessIdentityHandle(hGuard, proc.StartTime)
	if exited {
		return nil
	}
	if !same {
		return windows.ERROR_INVALID_HANDLE
	}
	actualName := filepath.Base(queryProcessImagePath(pid))
	if actualName == "." || isProtectedSystemProcess(actualName) || !strings.EqualFold(actualName, proc.Name) {
		if _, gone := verifyProcessIdentityHandle(hGuard, proc.StartTime); gone {
			return nil
		}
		return i18n.NewError("t_err_filelock_open_proc_verify", "Unable to verify process PID {pid}", i18n.Args{"pid": pid}, nil)
	}

	// 多窗口 IDE 家族（VS Code / Cursor / JetBrains / Visual Studio）严禁执行 TerminateProcess 强杀共用进程：
	// 仅允许对经过身份与项目标题复核的特定顶层窗口发送温和 WM_CLOSE。
	windowOnly := proc.WindowCloseOnly || isIDEWindowHostExe(proc.Name)
	if windowOnly && proc.WindowHandle == 0 {
		return i18n.NewError("t_err_filelock_manual_close_ide", "Please close this project window manually in the IDE and recheck", nil, nil)
	}

	if occupied, checkErr := currentlyOccupies(proc); checkErr != nil || !occupied {
		if _, gone := verifyProcessIdentityHandle(hGuard, proc.StartTime); gone {
			return nil
		}
		return checkErr
	}
	if proc.WindowHandle != 0 {
		if !verifyWindowMatchesProcessAndProject(proc.WindowHandle, pid, proc.WindowTitle, proc.Name) {
			if !isValidWindow(proc.WindowHandle) {
				return nil
			}
			return i18n.NewError("t_err_filelock_manual_close_ide", "Target window changed; please close the project window manually in the IDE", nil, nil)
		}
		if sent, _, postErr := procPostMessageW.Call(proc.WindowHandle, wmClose, 0, 0); sent == 0 {
			return postErr
		}
		if windowOnly {
			deadline := time.Now().Add(2000 * time.Millisecond)
			for time.Now().Before(deadline) {
				if !isValidWindow(proc.WindowHandle) {
					return nil
				}
				if _, nowExited := verifyProcessIdentityHandle(hGuard, proc.StartTime); nowExited {
					return nil
				}
				time.Sleep(60 * time.Millisecond)
			}
			if !isValidWindow(proc.WindowHandle) {
				return nil
			}
			return i18n.NewError("t_err_filelock_window_close_declined", "Window did not close (unsaved changes may be awaiting confirmation in the IDE)", i18n.Args{"pid": pid}, nil)
		}
		if ev, werr := windows.WaitForSingleObject(hGuard, 1600); werr == nil && ev == windows.WAIT_OBJECT_0 {
			return nil
		}
		if _, nowExited := verifyProcessIdentityHandle(hGuard, proc.StartTime); nowExited {
			return nil
		}
		if !force {
			return i18n.NewError("t_err_filelock_graceful_timeout", "Process PID {pid} did not close within the grace period; retry with force terminate", i18n.Args{"pid": pid}, nil)
		}
	} else {
		// 在持有 hGuard 锁定 PID 身份期间，对非多窗口共享进程的可见窗口尝试温和发送 WM_CLOSE
		rmEnumMu.Lock()
		rmEnumCur = rmEnumState{targetPID: pid}
		_, _, _ = procEnumWindows.Call(rmEnumWindowsCbCache, 0)
		posted := rmEnumCur.posted
		rmEnumMu.Unlock()
		if posted > 0 {
			if ev, werr := windows.WaitForSingleObject(hGuard, 1500); werr == nil && ev == windows.WAIT_OBJECT_0 {
				return nil
			}
			if _, nowExited := verifyProcessIdentityHandle(hGuard, proc.StartTime); nowExited {
				return nil
			}
		}
		if !force {
			return i18n.NewError("t_err_filelock_graceful_timeout", "Process PID {pid} did not close within the grace period; retry with force terminate", i18n.Args{"pid": pid}, nil)
		}
	}

	if windowOnly || !force {
		return windows.ERROR_ACCESS_DENIED
	}
	if occupied, checkErr := currentlyOccupies(proc); checkErr != nil || !occupied {
		if _, gone := verifyProcessIdentityHandle(hGuard, proc.StartTime); gone {
			return nil
		}
		return checkErr
	}
	hTerm, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		if _, nowExited := verifyProcessIdentityHandle(hGuard, proc.StartTime); nowExited {
			return nil
		}
		return i18n.NewError("t_err_filelock_open_proc_admin", "Failed to open process PID {pid} (administrator privileges may be required)", i18n.Args{"pid": pid}, err)
	}
	defer windows.CloseHandle(hTerm)

	// 在 hTerm 上二次核对进程创建时间，保证与 hGuard 指向完全相同的进程实例；
	// 仅终止已确认持有目标占用的本进程自身，绝不盲杀未验证占用的子孙进程（占用目标目录的子进程由探测阶段独立列出并各自核验身份）。
	same, exited = verifyProcessIdentityHandle(hTerm, proc.StartTime)
	if exited || !same {
		return nil
	}
	if err := windows.TerminateProcess(hTerm, 1); err != nil {
		if _, nowExited := verifyProcessIdentityHandle(hGuard, proc.StartTime); !nowExited {
			return i18n.NewError("t_err_filelock_terminate_failed", "Failed to terminate process PID {pid}", i18n.Args{"pid": pid}, err)
		}
	}
	if ev, waitErr := windows.WaitForSingleObject(hTerm, 2500); waitErr != nil {
		return waitErr
	} else if ev != windows.WAIT_OBJECT_0 {
		return windows.ERROR_TIMEOUT
	}
	return nil
}

func waitProcessExitWithIdentity(pid uint32, expectedStart uint64, timeout time.Duration) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return !processExists(pid)
	}
	defer windows.CloseHandle(h)
	same, exited := verifyProcessIdentityHandle(h, expectedStart)
	if exited || !same {
		return true
	}
	ev, err := windows.WaitForSingleObject(h, uint32(timeout.Milliseconds()))
	return err == nil && ev == windows.WAIT_OBJECT_0
}

func processExists(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}
