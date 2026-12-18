//go:build windows

package winfs

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	shell32DLL  = windows.NewLazySystemDLL("shell32.dll")
	ole32DLL    = windows.NewLazySystemDLL("ole32.dll")
	kernel32DLL = windows.NewLazySystemDLL("kernel32.dll")

	procSHQueryRecycleBinW        = shell32DLL.NewProc("SHQueryRecycleBinW")
	procSHEmptyRecycleBinW        = shell32DLL.NewProc("SHEmptyRecycleBinW")
	procSHCreateItemFromParsingNm = shell32DLL.NewProc("SHCreateItemFromParsingName")
	procSHUpdateRecycleBinIcon    = shell32DLL.NewProc("SHUpdateRecycleBinIcon")
	procCoInitializeEx            = ole32DLL.NewProc("CoInitializeEx")
	procCoUninitialize            = ole32DLL.NewProc("CoUninitialize")
	procCoCreateInstance          = ole32DLL.NewProc("CoCreateInstance")
	procGetVolumePathNameW        = kernel32DLL.NewProc("GetVolumePathNameW")
	procGetVolumeNameForVolumeMPW = kernel32DLL.NewProc("GetVolumeNameForVolumeMountPointW")
	procGetDriveTypeW             = kernel32DLL.NewProc("GetDriveTypeW")
)

const (
	sherbNoConfirmation = 0x00000001
	sherbNoProgressUI   = 0x00000002
	sherbNoSound        = 0x00000004

	coinitApartmentThreaded = 0x2
	clsctxAll               = 0x17
	driveFixed              = 3
	driveRemote             = 4

	fofSilent         = 0x0004
	fofNoConfirmation = 0x0010
	fofAllowUndo      = 0x0040
	fofNoErrorUI      = 0x0400
	fofxRecycleOnDel  = 0x00080000 // Win8+ 强制移入回收站，不支持回收站时拒绝静默永久删除
)

var (
	clsidFileOperation = windows.GUID{Data1: 0x3AD05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xB8, 0x5B, 0xDB, 0x8E, 0x09}}
	iidIFileOperation  = windows.GUID{Data1: 0x947AAB5F, Data2: 0x0A5C, Data3: 0x4C13, Data4: [8]byte{0xB4, 0xD6, 0x4B, 0xF7, 0x83, 0x6F, 0xC9, 0xF8}}
	iidIShellItem      = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

type shQueryRBInfo struct {
	cbSize      uint32
	_pad        uint32
	i64Size     int64
	i64NumItems int64
}

type comVTable struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
}

type comObject struct {
	vtbl *comVTable
}

func (o *comObject) release() {
	if o == nil || o.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(o.vtbl.release, uintptr(unsafe.Pointer(o)))
}

func (o *comObject) vtblProc(index int) uintptr {
	return *(*uintptr)(unsafe.Add(unsafe.Pointer(o.vtbl), uintptr(index)*unsafe.Sizeof(uintptr(0))))
}

// QueryRecycleBin 零子进程查询指定盘符或全系统（rootPath=""）的回收站文件数与占用空间。
func QueryRecycleBin(rootPath string) (RecycleBinInfo, error) {
	var rootPtr uintptr
	if strings.TrimSpace(rootPath) != "" {
		u16, err := windows.UTF16PtrFromString(rootPath)
		if err != nil {
			return RecycleBinInfo{}, err
		}
		rootPtr = uintptr(unsafe.Pointer(u16))
	}
	info := shQueryRBInfo{cbSize: uint32(unsafe.Sizeof(shQueryRBInfo{}))}
	hr, _, _ := procSHQueryRecycleBinW.Call(rootPtr, uintptr(unsafe.Pointer(&info)))
	if int32(hr) < 0 {
		return RecycleBinInfo{}, fmt.Errorf("SHQueryRecycleBinW failed: 0x%08X", uint32(hr))
	}
	return RecycleBinInfo{
		Items: info.i64NumItems,
		Bytes: info.i64Size,
	}, nil
}

// EmptyRecycleBin 安全清空回收站（前置检查非空，避免空回收站触发 E_UNEXPECTED 错误）。
func EmptyRecycleBin(rootPath string) error {
	info, err := QueryRecycleBin(rootPath)
	if err == nil && info.Items == 0 && info.Bytes == 0 {
		return nil
	}
	var rootPtr uintptr
	if strings.TrimSpace(rootPath) != "" {
		u16, uerr := windows.UTF16PtrFromString(rootPath)
		if uerr != nil {
			return uerr
		}
		rootPtr = uintptr(unsafe.Pointer(u16))
	}
	flags := uintptr(sherbNoConfirmation | sherbNoProgressUI | sherbNoSound)
	hr, _, _ := procSHEmptyRecycleBinW.Call(0, rootPtr, flags)
	if int32(hr) < 0 {
		// 并发情况下回收站刚好被清空时返回 0x8000FFFF，二次核验已空则视为成功
		if after, qerr := QueryRecycleBin(rootPath); qerr == nil && after.Items == 0 {
			return nil
		}
		return fmt.Errorf("SHEmptyRecycleBinW failed: 0x%08X", uint32(hr))
	}
	_, _, _ = procSHUpdateRecycleBinIcon.Call()
	return nil
}

// VolumeRootForPath 解析路径对应的 Windows 挂载卷根目录（如 C:\）。
func VolumeRootForPath(path string) (string, error) {
	clean := filepath.Clean(path)
	if clean == "" {
		return "", fmt.Errorf("empty path")
	}
	src, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_PATH+32)
	r, _, callErr := procGetVolumePathNameW.Call(
		uintptr(unsafe.Pointer(src)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if r == 0 {
		return "", callErr
	}
	return windows.UTF16ToString(buf), nil
}

// CheckRecycleBinPolicy 在移入回收站前核验目标卷的 BitBucket 注册表策略（NukeOnDelete 与 MaxCapacity）。
func CheckRecycleBinPolicy(path string, batchBytesOnVolume int64) (RecyclePolicyCheck, error) {
	return checkRecycleBinPolicy(path, batchBytesOnVolume, false)
}

// CheckProjectRecyclePolicy distinguishes missing preferences from unreadable ones.
func CheckProjectRecyclePolicy(path string) (RecyclePolicyCheck, error) {
	return checkRecycleBinPolicy(path, 0, true)
}

func checkRecycleBinPolicy(path string, batchBytesOnVolume int64, strict bool) (RecyclePolicyCheck, error) {
	clean := filepath.Clean(path)
	if strings.HasPrefix(clean, `\\`) {
		return RecyclePolicyCheck{
			Allowed: false,
			Reason:  ErrUnsupportedRecyclePath.Error(),
		}, ErrUnsupportedRecyclePath
	}
	volRoot, err := VolumeRootForPath(clean)
	if err != nil {
		return RecyclePolicyCheck{Allowed: false, Reason: err.Error()}, err
	}
	res := RecyclePolicyCheck{
		Allowed:    true,
		VolumeRoot: volRoot,
		BatchBytes: batchBytesOnVolume,
	}
	u16Root, err := windows.UTF16PtrFromString(volRoot)
	if err != nil {
		return res, err
	}
	dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(u16Root)))
	if strict && dt <= 1 {
		return res, windows.ERROR_NOT_READY
	}
	if dt == driveRemote {
		res.Allowed = false
		res.Reason = ErrUnsupportedRecyclePath.Error()
		return res, ErrUnsupportedRecyclePath
	}
	if dt != driveFixed {
		// 可移动卷通常无持久化回收站配置
		res.Allowed = false
		res.Reason = ErrUnsupportedRecyclePath.Error()
		return res, ErrUnsupportedRecyclePath
	}

	guidBuf := make([]uint16, 128)
	ok, _, volErr := procGetVolumeNameForVolumeMPW.Call(
		uintptr(unsafe.Pointer(u16Root)),
		uintptr(unsafe.Pointer(&guidBuf[0])),
		uintptr(len(guidBuf)),
	)
	if ok == 0 {
		if strict {
			return res, volErr
		}
		return res, nil
	}
	volName := windows.UTF16ToString(guidBuf)
	start := strings.IndexByte(volName, '{')
	end := strings.LastIndexByte(volName, '}')
	if start < 0 || end <= start {
		if strict {
			return res, windows.ERROR_INVALID_DATA
		}
		return res, nil
	}
	volGUID := volName[start : end+1]
	res.VolumeGUID = volGUID

	regPath := `Software\Microsoft\Windows\CurrentVersion\Explorer\BitBucket\Volume\` + volGUID
	k, kerr := winreg.OpenKey(winreg.CURRENT_USER, regPath, winreg.QUERY_VALUE)
	if kerr != nil {
		if strict && !os.IsNotExist(kerr) {
			return res, kerr
		}
		return res, nil
	}
	defer k.Close()

	nuke, _, nerr := k.GetIntegerValue("NukeOnDelete")
	if strict && nerr != nil && !os.IsNotExist(nerr) {
		return res, nerr
	}
	if nerr == nil && nuke != 0 {
		res.Allowed = false
		res.NukeOnDelete = true
		res.Reason = ErrRecycleNukeEnabled.Error()
		return res, ErrRecycleNukeEnabled
	}
	maxMB, _, merr := k.GetIntegerValue("MaxCapacity")
	if strict && merr != nil && !os.IsNotExist(merr) {
		return res, merr
	}
	if merr == nil && maxMB > 0 {
		res.MaxCapacityBytes = int64(maxMB) * 1024 * 1024
		if batchBytesOnVolume > 0 && batchBytesOnVolume > res.MaxCapacityBytes {
			res.Allowed = false
			res.Reason = ErrRecycleCapacityExceeded.Error()
			return res, ErrRecycleCapacityExceeded
		}
	}
	return res, nil
}

// MoveToRecycleBin 通过 Win8+ COM IFileOperation + FOFX_RECYCLEONDELETE 将文件或目录安全移入回收站。
// 不支持回收站或超限时明确报错，绝不静默永久删除。
func MoveToRecycleBin(path string) error {
	clean := filepath.Clean(path)
	if clean == "" || strings.HasPrefix(clean, `\\`) {
		return ErrUnsupportedRecyclePath
	}
	if _, err := CheckRecycleBinPolicy(clean, 0); err != nil {
		return err
	}
	return movePathsToRecycleBinCOM([]string{clean})
}

// MoveBatchToRecycleBin 在单个 STA COM IFileOperation 事务中批量安全移入回收站。
func MoveBatchToRecycleBin(paths []string) error {
	cleaned := make([]string, 0, len(paths))
	for _, p := range paths {
		c := filepath.Clean(strings.TrimSpace(p))
		if c == "" || strings.HasPrefix(c, `\\`) {
			return ErrUnsupportedRecyclePath
		}
		cleaned = append(cleaned, c)
	}
	if len(cleaned) == 0 {
		return nil
	}
	return movePathsToRecycleBinCOM(cleaned)
}

func movePathsToRecycleBinCOM(paths []string) error {
	return performRecycle(paths, nil)
}

// RecycleVerified 保留原名称和还原位置。Shell 按路径执行，在提交前复核并在返回后验证移走结果。
func RecycleVerified(path string, id PathIdentity) error {
	if !id.Valid {
		return ErrTargetIdentityChanged
	}
	if _, err := CheckProjectRecyclePolicy(path); err != nil {
		return err
	}
	parent, err := openPathForIdentity(filepath.Dir(path), windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	h, err := openPathForIdentity(path, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	current, err := identityFromHandle(h)
	if err != nil {
		return err
	}
	if !id.Matches(current) {
		return ErrTargetIdentityChanged
	}
	if err = performRecycle([]string{path}, func() error {
		if _, e := CheckProjectRecyclePolicy(path); e != nil {
			return e
		}
		return VerifyPathIdentity(path, id)
	}); err != nil {
		return err
	}
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		return ErrTargetIdentityChanged
	}
	return nil
}

func performRecycle(paths []string, before func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hrInit, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hrInit) >= 0 {
		defer procCoUninitialize.Call()
	}

	var fileOp *comObject
	hrCreate, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOperation)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIFileOperation)),
		uintptr(unsafe.Pointer(&fileOp)),
	)
	if int32(hrCreate) < 0 || fileOp == nil {
		return fmt.Errorf("CoCreateInstance(IFileOperation) failed: 0x%08X", uint32(hrCreate))
	}
	defer fileOp.release()

	// IFileOperation::SetOperationFlags (vtable index 5)
	flags := uintptr(fofAllowUndo | fofxRecycleOnDel | fofNoConfirmation | fofSilent | fofNoErrorUI)
	hrFlags, _, _ := syscall.SyscallN(fileOp.vtblProc(5), uintptr(unsafe.Pointer(fileOp)), flags)
	if int32(hrFlags) < 0 {
		return fmt.Errorf("IFileOperation::SetOperationFlags failed: 0x%08X", uint32(hrFlags))
	}

	items := make([]*comObject, 0, len(paths))
	defer func() {
		for _, it := range items {
			it.release()
		}
	}()

	for _, p := range paths {
		u16, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		var item *comObject
		hrItem, _, _ := procSHCreateItemFromParsingNm.Call(
			uintptr(unsafe.Pointer(u16)),
			0,
			uintptr(unsafe.Pointer(&iidIShellItem)),
			uintptr(unsafe.Pointer(&item)),
		)
		if int32(hrItem) < 0 || item == nil {
			return fmt.Errorf("SHCreateItemFromParsingName(%s) failed: 0x%08X", p, uint32(hrItem))
		}
		items = append(items, item)

		// IFileOperation::DeleteItem (vtable index 18)
		hrDel, _, _ := syscall.SyscallN(fileOp.vtblProc(18), uintptr(unsafe.Pointer(fileOp)), uintptr(unsafe.Pointer(item)), 0)
		if int32(hrDel) < 0 {
			return fmt.Errorf("IFileOperation::DeleteItem(%s) failed: 0x%08X", p, uint32(hrDel))
		}
	}

	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	// IFileOperation::PerformOperations (vtable index 21)
	hrPerf, _, _ := syscall.SyscallN(fileOp.vtblProc(21), uintptr(unsafe.Pointer(fileOp)))
	if int32(hrPerf) < 0 {
		return fmt.Errorf("IFileOperation::PerformOperations failed: 0x%08X", uint32(hrPerf))
	}

	// IFileOperation::GetAnyOperationsAborted (vtable index 22)
	var aborted int32
	hrAbort, _, _ := syscall.SyscallN(fileOp.vtblProc(22), uintptr(unsafe.Pointer(fileOp)), uintptr(unsafe.Pointer(&aborted)))
	if int32(hrAbort) < 0 {
		return fmt.Errorf("GetAnyOperationsAborted: 0x%08X", uint32(hrAbort))
	}
	if aborted != 0 {
		return fmt.Errorf("recycle bin operation aborted")
	}
	return nil
}

// CanDeleteFileProbe 在扫描阶段以只请求 DELETE 权限的方式零副作用探测文件是否被硬锁。
func CanDeleteFileProbe(path string) bool {
	u16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(
		u16,
		windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}

// IsReparsePoint 判断路径是否为符号链接、NTFS Junction 或云占位等重解析点。
func IsReparsePoint(path string) (bool, error) {
	u16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(u16)
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}
