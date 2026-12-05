//go:build windows

package disklens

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
	procSHFileOperationW          = shell32DiskDLL.NewProc("SHFileOperationW")
	procSHCreateItemFromParsingNm = shell32DiskDLL.NewProc("SHCreateItemFromParsingName")
	procCoCreateInstance          = ole32MenuDLL.NewProc("CoCreateInstance")
	procCoUninitializeAct         = ole32MenuDLL.NewProc("CoUninitialize")
)

var (
	clsidFileOperation = windows.GUID{Data1: 0x3AD05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xB8, 0x5B, 0xDB, 0x8E, 0x09}}
	iidIFileOperation  = windows.GUID{Data1: 0x947AAB5F, Data2: 0x0A5C, Data3: 0x4C13, Data4: [8]byte{0xB4, 0xD6, 0x4B, 0xF7, 0x83, 0x6F, 0xC9, 0xF8}}
	iidIShellItem      = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

const (
	foDelete           = 0x0003
	fofSilent          = 0x0004
	fofNoConfirmation  = 0x0010
	fofAllowUndo       = 0x0040
	fofNoErrorUI       = 0x0400
	fofWantNukeWarning = 0x4000
	fofxRecycleOnDel   = 0x00080000 // Win8+：强制移入回收站，若不支持回收站直接报错绝不静默永久删除
	clsctxAll          = 0x17
)

type shFileOpStructW struct {
	Hwnd                  uintptr
	WFunc                 uint32
	PFrom                 *uint16
	PTo                   *uint16
	FFlags                uint16
	FAnyOperationsAborted int32
	HNameMappings         uintptr
	LpszProgressTitle     *uint16
}

// DeleteTarget 根据目标环境与选项安全删除文件或目录（Windows 移入回收站严格拒绝静默永久删除，永久删除前清只读位，WSL 经 wsl.exe 删除）
func DeleteTarget(ctx context.Context, target ScanTarget, fullPath string, permanent bool) error {
	if IsProtectedPath(fullPath, target.Kind == TargetWSL) {
		return ErrProtectedSystemPath
	}

	if target.Kind == TargetWSL {
		if strings.TrimSpace(target.Distro) == "" {
			return errors.New("missing WSL distro name")
		}
		if !strings.HasPrefix(fullPath, "/") {
			return fmt.Errorf("invalid WSL path: %s", fullPath)
		}
		cmd := exec.CommandContext(ctx, "wsl.exe", "-d", target.Distro, "-e", "rm", "-rf", "--", fullPath)
		hideWinConsole(cmd)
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

	clean := filepath.Clean(fullPath)
	if !permanent {
		if err := moveToWindowsRecycleBin(clean); err != nil {
			return fmt.Errorf("move to Recycle Bin failed: %w", err)
		}
		return nil
	}

	// 永久删除：先尝试直接 RemoveAll，若因只读属性失败则清除只读位重试
	if err := os.RemoveAll(clean); err != nil {
		clearReadOnlyRecursive(clean)
		if err2 := os.RemoveAll(clean); err2 != nil {
			return err2
		}
	}
	return nil
}

// moveToWindowsRecycleBin 优先使用 Win8+ COM IFileOperation + FOFX_RECYCLEONDELETE，
// 在网络盘、禁用回收站或超大容量等场景下明确报错拒绝，彻底杜绝静默永久删除；老系统回退时强制带 FOF_WANTNUKEWARNING。
func moveToWindowsRecycleBin(cleanPath string) error {
	if strings.HasPrefix(cleanPath, `\\`) {
		return errors.New("network UNC path does not support Windows Recycle Bin; use permanent delete if intended")
	}
	if len(cleanPath) >= 2 && cleanPath[1] == ':' {
		root := strings.ToUpper(cleanPath[:2]) + `\`
		if dt := getDriveType(root); dt == driveRemote {
			return errors.New("network drive does not support Windows Recycle Bin; use permanent delete if intended")
		}
	}

	if handled, err := moveToRecycleBinViaIFileOperation(cleanPath); handled {
		return err
	}

	// 仅在 COM 不可用时降级到 SHFileOperationW，且强制带 FOF_WANTNUKEWARNING（严禁静默永久抹除）
	u16, err := windows.UTF16FromString(cleanPath)
	if err != nil {
		return err
	}
	u16 = append(u16, 0)
	op := shFileOpStructW{
		WFunc:  foDelete,
		PFrom:  &u16[0],
		FFlags: fofAllowUndo | fofWantNukeWarning | fofNoConfirmation | fofSilent | fofNoErrorUI,
	}
	ret, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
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

	hrInit, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hrInit) >= 0 {
		defer procCoUninitializeAct.Call()
	}

	var fileOp *comObj
	hrCreate, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOperation)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIFileOperation)),
		uintptr(unsafe.Pointer(&fileOp)),
	)
	if int32(hrCreate) < 0 || fileOp == nil {
		return false, nil
	}
	defer fileOp.release()

	// FOFX_RECYCLEONDELETE 明确要求移入回收站，无法回收时直接失败而不是静默永久删除
	flags := uintptr(fofAllowUndo | fofSilent | fofNoConfirmation | fofNoErrorUI | fofWantNukeWarning | fofxRecycleOnDel)
	hrFlags, _, _ := syscall.SyscallN(fileOp.vtbl[5], fileOp.ptr(), flags) // SetOperationFlags
	if int32(hrFlags) < 0 {
		return true, fmt.Errorf("IFileOperation.SetOperationFlags failed: 0x%08X", uint32(hrFlags))
	}

	u16, uerr := windows.UTF16PtrFromString(cleanPath)
	if uerr != nil {
		return true, uerr
	}
	var shellItem *comObj
	hrItem, _, _ := procSHCreateItemFromParsingNm.Call(
		uintptr(unsafe.Pointer(u16)),
		0,
		uintptr(unsafe.Pointer(&iidIShellItem)),
		uintptr(unsafe.Pointer(&shellItem)),
	)
	if int32(hrItem) < 0 || shellItem == nil {
		return true, fmt.Errorf("SHCreateItemFromParsingName failed: 0x%08X", uint32(hrItem))
	}
	defer shellItem.release()

	hrDel, _, _ := syscall.SyscallN(fileOp.vtbl[18], fileOp.ptr(), shellItem.ptr(), 0) // DeleteItem
	if int32(hrDel) < 0 {
		return true, fmt.Errorf("IFileOperation.DeleteItem failed: 0x%08X", uint32(hrDel))
	}

	hrPerf, _, _ := syscall.SyscallN(fileOp.vtbl[21], fileOp.ptr()) // PerformOperations
	if int32(hrPerf) < 0 {
		return true, fmt.Errorf("cannot move to Recycle Bin (0x%08X; Recycle Bin may be disabled or file too large)", uint32(hrPerf))
	}

	var aborted int32
	_, _, _ = syscall.SyscallN(fileOp.vtbl[22], fileOp.ptr(), uintptr(unsafe.Pointer(&aborted))) // GetAnyOperationsAborted
	if aborted != 0 {
		return true, errors.New("recycle bin operation aborted")
	}
	return true, nil
}

func clearReadOnlyRecursive(root string) {
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		ptr, perr := windows.UTF16PtrFromString(toLongWinPath(p))
		if perr != nil {
			return nil
		}
		attrs, aerr := windows.GetFileAttributes(ptr)
		if aerr == nil && attrs&fileAttrReadOnly != 0 {
			_ = windows.SetFileAttributes(ptr, attrs&^fileAttrReadOnly)
		}
		return nil
	})
}

// RevealInExplorer 在 Windows 资源管理器中打开并高亮选中目标路径（自动支持 WSL UNC 映射）
func RevealInExplorer(target ScanTarget, fullPath string, isDir bool) error {
	winPath := fullPath
	if target.Kind == TargetWSL {
		winPath = WSLPathToUNC(target.Distro, fullPath)
		if winPath == "" {
			return ErrWSLWindowsPath
		}
	}
	if strings.TrimSpace(winPath) == "" {
		return errors.New("empty path")
	}
	var cmd *exec.Cmd
	if isDir {
		cmd = exec.Command("explorer.exe", winPath)
	} else {
		cmd = exec.Command("explorer.exe", "/select,"+winPath)
	}
	return cmd.Start()
}
