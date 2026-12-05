//go:build windows

package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	cwsShell32DLL                 = windows.NewLazySystemDLL("shell32.dll")
	cwsOle32DLL                   = windows.NewLazySystemDLL("ole32.dll")
	cwsKernel32DLL                = windows.NewLazySystemDLL("kernel32.dll")
	procCWSSHFileOperationW       = cwsShell32DLL.NewProc("SHFileOperationW")
	procCWSSHCreateItemParsingNm  = cwsShell32DLL.NewProc("SHCreateItemFromParsingName")
	procCWSCoInitializeEx         = cwsOle32DLL.NewProc("CoInitializeEx")
	procCWSCoCreateInstance       = cwsOle32DLL.NewProc("CoCreateInstance")
	procCWSCoUninitialize         = cwsOle32DLL.NewProc("CoUninitialize")
	procCWSGetDriveTypeW          = cwsKernel32DLL.NewProc("GetDriveTypeW")
)

var (
	cwsClsidFileOperation = windows.GUID{Data1: 0x3AD05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xB8, 0x5B, 0xDB, 0x8E, 0x09}}
	cwsIidIFileOperation  = windows.GUID{Data1: 0x947AAB5F, Data2: 0x0A5C, Data3: 0x4C13, Data4: [8]byte{0xB4, 0xD6, 0x4B, 0xF7, 0x83, 0x6F, 0xC9, 0xF8}}
	cwsIidIShellItem      = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

const (
	cwsFoDelete                = 0x0003
	cwsFofSilent               = 0x0004
	cwsFofNoConfirmation       = 0x0010
	cwsFofAllowUndo            = 0x0040
	cwsFofNoErrorUI            = 0x0400
	cwsFofWantNukeWarning      = 0x4000
	cwsFofxRecycleOnDel        = 0x00080000
	cwsClsctxAll               = 0x17
	cwsCoinitApartmentThreaded = 0x2
	cwsDriveRemote             = 4
	cwsFileAttrReadOnly        = 0x1
)

type cwsShFileOpStructW struct {
	Hwnd                  uintptr
	WFunc                 uint32
	PFrom                 *uint16
	PTo                   *uint16
	FFlags                uint16
	FAnyOperationsAborted int32
	HNameMappings         uintptr
	LpszProgressTitle     *uint16
}

type cwsCOMObj struct {
	vtbl *[32]uintptr
}

func (o *cwsCOMObj) ptr() uintptr {
	return uintptr(unsafe.Pointer(o))
}

func (o *cwsCOMObj) release() {
	if o != nil && o.vtbl != nil {
		_, _, _ = syscall.SyscallN(o.vtbl[2], o.ptr())
	}
}

func isProtectedDeletePath(fullPath string, isWSL bool) bool {
	s := strings.TrimSpace(fullPath)
	if s == "" {
		return true
	}
	if isWSL {
		clean := strings.TrimRight(strings.ReplaceAll(s, `\`, "/"), "/")
		if clean == "" || clean == "/" {
			return true
		}
		switch clean {
		case "/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/root", "/run", "/sbin", "/sys", "/usr", "/var", "/mnt", "/home":
			return true
		}
		return false
	}
	clean := strings.TrimRight(filepath.Clean(s), `\`)
	if len(clean) <= 2 && strings.HasSuffix(clean, ":") {
		return true
	}
	low := strings.ToLower(clean)
	if strings.HasSuffix(low, `:\windows`) || strings.HasSuffix(low, `:\windows\system32`) ||
		strings.HasSuffix(low, `:\program files`) || strings.HasSuffix(low, `:\program files (x86)`) ||
		strings.HasSuffix(low, `:\users`) || strings.HasSuffix(low, `:\programdata`) {
		return true
	}
	return false
}

// deleteWorkspaceTreeEntry safely deletes or recycles a workspace file or directory on Windows/WSL.
func deleteWorkspaceTreeEntry(ctx context.Context, cleanPath string, isWSLUNC bool, wslDistro, wslUnixPath string, permanent bool) error {
	if isWSLUNC {
		if isProtectedDeletePath(wslUnixPath, true) {
			return errors.New("protected system path cannot be deleted")
		}
		if strings.TrimSpace(wslDistro) == "" {
			return errors.New("missing WSL distro name")
		}
		if !strings.HasPrefix(wslUnixPath, "/") {
			return fmt.Errorf("invalid WSL path: %s", wslUnixPath)
		}
		cmd := exec.CommandContext(ctx, "wsl.exe", "-d", wslDistro, "-e", "rm", "-rf", "--", wslUnixPath)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return fmt.Errorf("WSL delete failed: %s", msg)
			}
			return fmt.Errorf("WSL delete failed: %w", err)
		}
		return nil
	}

	clean := filepath.Clean(cleanPath)
	if isProtectedDeletePath(clean, false) {
		return errors.New("protected system path cannot be deleted")
	}
	if !permanent {
		if err := moveToWindowsRecycleBin(clean); err != nil {
			return fmt.Errorf("move to Recycle Bin failed: %w", err)
		}
		return nil
	}

	if err := os.RemoveAll(clean); err != nil {
		clearReadOnlyRecursive(clean)
		if err2 := os.RemoveAll(clean); err2 != nil {
			return err2
		}
	}
	return nil
}

func moveToWindowsRecycleBin(cleanPath string) error {
	if strings.HasPrefix(cleanPath, `\\`) {
		return errors.New("network UNC path does not support Windows Recycle Bin; use permanent delete if intended")
	}
	if len(cleanPath) >= 2 && cleanPath[1] == ':' {
		root := strings.ToUpper(cleanPath[:2]) + `\`
		if u16, err := windows.UTF16PtrFromString(root); err == nil {
			dt, _, _ := procCWSGetDriveTypeW.Call(uintptr(unsafe.Pointer(u16)))
			if uint32(dt) == cwsDriveRemote {
				return errors.New("network drive does not support Windows Recycle Bin; use permanent delete if intended")
			}
		}
	}

	if handled, err := moveToRecycleBinViaIFileOperation(cleanPath); handled {
		return err
	}

	u16, err := windows.UTF16FromString(cleanPath)
	if err != nil {
		return err
	}
	u16 = append(u16, 0)
	op := cwsShFileOpStructW{
		WFunc:  cwsFoDelete,
		PFrom:  &u16[0],
		FFlags: cwsFofAllowUndo | cwsFofWantNukeWarning | cwsFofNoConfirmation | cwsFofSilent | cwsFofNoErrorUI,
	}
	ret, _, _ := procCWSSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if ret != 0 {
		return fmt.Errorf("SHFileOperationW error code 0x%X", ret)
	}
	if op.FAnyOperationsAborted != 0 {
		return errors.New("recycle bin operation aborted")
	}
	return nil
}

func moveToRecycleBinViaIFileOperation(cleanPath string) (handled bool, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hrInit, _, _ := procCWSCoInitializeEx.Call(0, cwsCoinitApartmentThreaded)
	if int32(hrInit) >= 0 {
		defer procCWSCoUninitialize.Call()
	}

	var fileOp *cwsCOMObj
	hrCreate, _, _ := procCWSCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&cwsClsidFileOperation)),
		0,
		cwsClsctxAll,
		uintptr(unsafe.Pointer(&cwsIidIFileOperation)),
		uintptr(unsafe.Pointer(&fileOp)),
	)
	if int32(hrCreate) < 0 || fileOp == nil {
		return false, nil
	}
	defer fileOp.release()

	flags := uintptr(cwsFofAllowUndo | cwsFofSilent | cwsFofNoConfirmation | cwsFofNoErrorUI | cwsFofWantNukeWarning | cwsFofxRecycleOnDel)
	hrFlags, _, _ := syscall.SyscallN(fileOp.vtbl[5], fileOp.ptr(), flags)
	if int32(hrFlags) < 0 {
		return true, fmt.Errorf("IFileOperation.SetOperationFlags failed: 0x%08X", uint32(hrFlags))
	}

	u16, uerr := windows.UTF16PtrFromString(cleanPath)
	if uerr != nil {
		return true, uerr
	}
	var shellItem *cwsCOMObj
	hrItem, _, _ := procCWSSHCreateItemParsingNm.Call(
		uintptr(unsafe.Pointer(u16)),
		0,
		uintptr(unsafe.Pointer(&cwsIidIShellItem)),
		uintptr(unsafe.Pointer(&shellItem)),
	)
	if int32(hrItem) < 0 || shellItem == nil {
		return true, fmt.Errorf("SHCreateItemFromParsingName failed: 0x%08X", uint32(hrItem))
	}
	defer shellItem.release()

	hrDel, _, _ := syscall.SyscallN(fileOp.vtbl[18], fileOp.ptr(), shellItem.ptr(), 0)
	if int32(hrDel) < 0 {
		return true, fmt.Errorf("IFileOperation.DeleteItem failed: 0x%08X", uint32(hrDel))
	}

	hrPerf, _, _ := syscall.SyscallN(fileOp.vtbl[21], fileOp.ptr())
	if int32(hrPerf) < 0 {
		return true, fmt.Errorf("cannot move to Recycle Bin (0x%08X; Recycle Bin may be disabled or file too large)", uint32(hrPerf))
	}

	var aborted int32
	_, _, _ = syscall.SyscallN(fileOp.vtbl[22], fileOp.ptr(), uintptr(unsafe.Pointer(&aborted)))
	if aborted != 0 {
		return true, errors.New("recycle bin operation aborted")
	}
	return true, nil
}

func toLongWinPath(p string) string {
	clean := filepath.Clean(p)
	if strings.HasPrefix(clean, `\\?\`) || len(clean) < 240 {
		return clean
	}
	if strings.HasPrefix(clean, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(clean, `\\`)
	}
	return `\\?\` + clean
}

func clearReadOnlyRecursive(root string) {
	_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		ptr, perr := windows.UTF16PtrFromString(toLongWinPath(p))
		if perr != nil {
			return nil
		}
		attrs, aerr := windows.GetFileAttributes(ptr)
		if aerr == nil && attrs&cwsFileAttrReadOnly != 0 {
			_ = windows.SetFileAttributes(ptr, attrs&^cwsFileAttrReadOnly)
		}
		return nil
	})
}
