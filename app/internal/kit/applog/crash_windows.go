//go:build windows

package applog

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winStillActive uint32 = 259
	crtOWrOnly            = 0x0001
	crtOAppend            = 0x0008
	crtIONBF              = 0x0004
)

var (
	user32DLL      = windows.NewLazySystemDLL("user32.dll")
	procMessageBox = user32DLL.NewProc("MessageBoxW")
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// 权限拒绝通常说明目标进程仍以更高权限存活
		return err == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == winStillActive
}

// processStartTime 读取指定 Windows 进程的精确创建时间，用于识破 PID 复用避免漏报上次异常退出
func processStartTime(pid int) (time.Time, bool) {
	if pid <= 0 {
		return time.Time{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return time.Time{}, false
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, creation.Nanoseconds()).UTC(), true
}

// isAttachedStderr 判断当前进程 STD_ERROR_HANDLE 是否已连接到真实控制台、管道或磁盘文件；
// 若无句柄（-H=windowsgui 双击启动）或指向 NUL（FILE_TYPE_CHAR 且非控制台），返回 false。
func isAttachedStderr(h windows.Handle) bool {
	if h == 0 || h == windows.InvalidHandle {
		return false
	}
	ft, err := windows.GetFileType(h)
	if err != nil {
		return false
	}
	switch ft {
	case windows.FILE_TYPE_PIPE, windows.FILE_TYPE_DISK:
		return true
	case windows.FILE_TYPE_CHAR:
		var mode uint32
		return windows.GetConsoleMode(h, &mode) == nil
	default:
		return false
	}
}

type crtStderrRedirect struct {
	dll          *windows.LazyDLL
	pDup2        *windows.LazyProc
	pClose       *windows.LazyProc
	pFFlush      *windows.LazyProc
	savedFD      int32
	pendingNewFD int32
	reopenedFile bool
	redirect     bool
}

// redirectAllCRTs 使用两阶段重定向同步接管 ucrtbase.dll 与 msvcrt.dll 的 fd 2 与 stderr FILE*：
// 阶段 1 先为所有 CRT 保存各自的独立 savedFD 与新日志 newFD（避免某 CRT 先 _dup2 关闭共享原句柄后引发 Windows 句柄号 LIFO 复用串扰）；
// 阶段 2 再统一释放旧 fd 2 并绑定各自独立复制的目标日志句柄。
func redirectAllCRTs(stderrPath string, targetHandle windows.Handle) []*crtStderrRedirect {
	dllNames := []string{"ucrtbase.dll", "msvcrt.dll"}
	currProc := windows.CurrentProcess()

	// 阶段 0：预加载两个系统 CRT，保证二者均基于原始 STD_ERROR_HANDLE 完成初始化
	var loaded []*windows.LazyDLL
	for _, name := range dllNames {
		dll := windows.NewLazySystemDLL(name)
		if dll.Load() == nil {
			loaded = append(loaded, dll)
		}
	}

	// 阶段 1：在任何 _close / _dup2 发生前，为每个 CRT 保存独立 savedFD 并分配指向日志文件的 newFD
	var staged []*crtStderrRedirect
	for _, dll := range loaded {
		pOpenOSF := dll.NewProc("_open_osfhandle")
		pDup := dll.NewProc("_dup")
		pDup2 := dll.NewProc("_dup2")
		pClose := dll.NewProc("_close")
		pFFlush := dll.NewProc("fflush")
		if pOpenOSF.Find() != nil || pDup.Find() != nil || pDup2.Find() != nil || pClose.Find() != nil {
			continue
		}

		rSaved, _, _ := pDup.Call(2)
		savedFD := int32(rSaved)

		var dupHandle windows.Handle
		if err := windows.DuplicateHandle(currProc, targetHandle, currProc, &dupHandle, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
			if savedFD >= 0 {
				_, _, _ = pClose.Call(uintptr(savedFD))
			}
			continue
		}
		rFD, _, _ := pOpenOSF.Call(uintptr(dupHandle), uintptr(crtOWrOnly|crtOAppend))
		newFD := int32(rFD)
		if newFD < 0 {
			_ = windows.CloseHandle(dupHandle)
			if savedFD >= 0 {
				_, _, _ = pClose.Call(uintptr(savedFD))
			}
			continue
		}

		staged = append(staged, &crtStderrRedirect{
			dll:          dll,
			pDup2:        pDup2,
			pClose:       pClose,
			pFFlush:      pFFlush,
			savedFD:      savedFD,
			pendingNewFD: newFD,
		})
	}

	// 阶段 2a：先刷新并清空各 CRT 原 fd 2（仅当 newFD != 2 时关闭旧 fd 2，且中间不发生句柄分配，防止互相误关复用句柄）
	for _, rd := range staged {
		if rd.pFFlush.Find() == nil {
			_, _, _ = rd.pFFlush.Call(0)
		}
		if rd.pendingNewFD != 2 && rd.savedFD >= 0 {
			_, _, _ = rd.pClose.Call(2)
		}
	}

	// 阶段 2b：将各 CRT 的 newFD 绑定至 fd 2，并兼容 -H=windowsgui 无控制台下 UCRT stderr->_file == -2 的场景
	var active []*crtStderrRedirect
	for _, rd := range staged {
		if rd.pendingNewFD != 2 {
			rDup2, _, _ := rd.pDup2.Call(uintptr(rd.pendingNewFD), 2)
			_, _, _ = rd.pClose.Call(uintptr(rd.pendingNewFD))
			rd.pendingNewFD = -1
			if int32(rDup2) != 0 {
				if rd.savedFD >= 0 {
					_, _, _ = rd.pClose.Call(uintptr(rd.savedFD))
					rd.savedFD = -1
				}
				continue
			}
		} else {
			rd.pendingNewFD = -1
		}
		rd.redirect = true

		pAcrtIob := rd.dll.NewProc("__acrt_iob_func")
		pSetVBuf := rd.dll.NewProc("setvbuf")
		if pAcrtIob.Find() == nil {
			if stderrStream, _, _ := pAcrtIob.Call(2); stderrStream != 0 {
				pFileno := rd.dll.NewProc("_fileno")
				pWFreopen := rd.dll.NewProc("_wfreopen")
				if pFileno.Find() == nil && pWFreopen.Find() == nil {
					rNo, _, _ := pFileno.Call(stderrStream)
					if int32(rNo) < 0 {
						pathPtr, err1 := windows.UTF16PtrFromString(stderrPath)
						modePtr, err2 := windows.UTF16PtrFromString("a")
						if err1 == nil && err2 == nil {
							if reopened, _, _ := pWFreopen.Call(uintptr(unsafe.Pointer(pathPtr)), uintptr(unsafe.Pointer(modePtr)), stderrStream); reopened != 0 {
								rd.reopenedFile = true
								// Bind FILE* to the same append-only handle as Win32 and fd 2.
								// freopen otherwise introduces an independent writable file position.
								if streamFD, _, _ := pFileno.Call(stderrStream); int32(streamFD) >= 0 && int32(streamFD) != 2 {
									_, _, _ = rd.pDup2.Call(2, uintptr(int32(streamFD)))
								}
							}
						}
					}
				}
				if pSetVBuf.Find() == nil {
					_, _, _ = pSetVBuf.Call(stderrStream, 0, uintptr(crtIONBF), 0)
				}
			}
		}
		active = append(active, rd)
	}
	return active
}

func (r *crtStderrRedirect) restore() {
	if r == nil || !r.redirect {
		return
	}
	r.redirect = false
	if r.pFFlush.Find() == nil {
		_, _, _ = r.pFFlush.Call(0)
	}
	if r.reopenedFile {
		pAcrtIob := r.dll.NewProc("__acrt_iob_func")
		pWFreopen := r.dll.NewProc("_wfreopen")
		if pAcrtIob.Find() == nil && pWFreopen.Find() == nil {
			if stderrStream, _, _ := pAcrtIob.Call(2); stderrStream != 0 {
				nulPtr, err1 := windows.UTF16PtrFromString("NUL")
				modePtr, err2 := windows.UTF16PtrFromString("a")
				if err1 == nil && err2 == nil {
					_, _, _ = pWFreopen.Call(uintptr(unsafe.Pointer(nulPtr)), uintptr(unsafe.Pointer(modePtr)), stderrStream)
				}
			}
		}
		r.reopenedFile = false
	}
	if r.savedFD >= 0 {
		if r.pDup2.Find() == nil {
			_, _, _ = r.pDup2.Call(uintptr(r.savedFD), 2)
		}
		if r.pClose.Find() == nil {
			_, _, _ = r.pClose.Call(uintptr(r.savedFD))
		}
		r.savedFD = -1
		return
	}
	// 原进程脱离控制台时 fd 2 无有效底层句柄：关闭 fd 2 以释放对 native_stderr_*.log 的复制句柄
	if r.pClose.Find() == nil {
		_, _, _ = r.pClose.Call(2)
	}
}

// captureNativeStderrIfDetached 在无控制台/管道的 Windows GUI 进程（-H=windowsgui）中，
// 同步接管 Win32 STD_ERROR_HANDLE 与 UCRT/MSVCRT CRT stderr（fd 2），完整捕获 Rust/C/C++/DLL 原生错误输出；
// 若已挂接真实控制台、管道或文件（终端、mygo dev、单元测试），保持原样不接管。
func captureNativeStderrIfDetached(crashesDir, stamp string, pid int) (string, func(), error) {
	origHandle, err := windows.GetStdHandle(windows.STD_ERROR_HANDLE)
	if err == nil && isAttachedStderr(origHandle) {
		return "", func() {}, nil
	}

	// 保存一份独立的原始 STD_ERROR_HANDLE 副本用于恢复，防止 CRT 关闭共享原句柄后失效
	var savedOrigHandle windows.Handle
	if origHandle != 0 && origHandle != windows.InvalidHandle {
		currProc := windows.CurrentProcess()
		_ = windows.DuplicateHandle(currProc, origHandle, currProc, &savedOrigHandle, 0, false, windows.DUPLICATE_SAME_ACCESS)
	}

	if err := os.MkdirAll(crashesDir, 0o755); err != nil {
		if savedOrigHandle != 0 {
			_ = windows.CloseHandle(savedOrigHandle)
		}
		return "", func() {}, err
	}
	stderrPath := filepath.Join(crashesDir, fmt.Sprintf("native_stderr_%s_pid%d.log", stamp, pid))
	f, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		if savedOrigHandle != 0 {
			_ = windows.CloseHandle(savedOrigHandle)
		}
		return "", func() {}, err
	}
	targetHandle := windows.Handle(f.Fd())

	crtRedirects := redirectAllCRTs(stderrPath, targetHandle)
	if err := windows.SetStdHandle(windows.STD_ERROR_HANDLE, targetHandle); err != nil {
		for _, rd := range crtRedirects {
			rd.restore()
		}
		if savedOrigHandle != 0 {
			_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, savedOrigHandle)
		}
		_ = f.Close()
		_ = os.Remove(stderrPath)
		return "", func() {}, err
	}

	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		for _, rd := range crtRedirects {
			rd.restore()
		}
		if savedOrigHandle != 0 {
			_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, savedOrigHandle)
		} else {
			_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, origHandle)
		}
		_ = f.Sync()
		_ = f.Close()
		if st, serr := os.Stat(stderrPath); serr == nil && st.Size() == 0 {
			_ = os.Remove(stderrPath)
		}
	}
	return stderrPath, restore, nil
}

// ShowFatalErrorDialog 在无控制台的 Windows GUI 致命启动失败时弹出原生错误提示框，指引用户定位日志文件
func ShowFatalErrorDialog(title, body string) {
	if title == "" {
		title = "AgentDeck Error"
	}
	tPtr, err1 := windows.UTF16PtrFromString(title)
	bPtr, err2 := windows.UTF16PtrFromString(body)
	if err1 != nil || err2 != nil {
		return
	}
	const (
		mbOK        = 0x00000000
		mbIconError = 0x00000010
		mbTopMost   = 0x00040000
	)
	_, _, _ = procMessageBox.Call(
		0,
		uintptr(unsafe.Pointer(bPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		mbOK|mbIconError|mbTopMost,
	)
}
