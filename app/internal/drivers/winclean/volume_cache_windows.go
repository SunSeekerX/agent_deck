//go:build windows

package winclean

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32CleanDLL         = windows.NewLazySystemDLL("ole32.dll")
	procCleanCoInitEx     = ole32CleanDLL.NewProc("CoInitializeEx")
	procCleanCoUninit     = ole32CleanDLL.NewProc("CoUninitialize")
	procCleanCoCreateInst = ole32CleanDLL.NewProc("CoCreateInstance")
	procCleanCoTaskFree   = ole32CleanDLL.NewProc("CoTaskMemFree")
	procCLSIDFromString   = ole32CleanDLL.NewProc("CLSIDFromString")
)

var (
	iidIUnknownClean            = windows.GUID{Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIEmptyVolumeCache        = windows.GUID{Data1: 0x8FCE5227, Data2: 0x04DA, Data3: 0x11D1, Data4: [8]byte{0xA0, 0x04, 0x00, 0x80, 0x5F, 0x8A, 0xBE, 0x06}}
	iidIEmptyVolumeCache2       = windows.GUID{Data1: 0x02B7E3BA, Data2: 0x4DB3, Data3: 0x11D2, Data4: [8]byte{0xB2, 0xD9, 0x00, 0xC0, 0x4F, 0x8E, 0xEC, 0x8C}}
	iidIEmptyVolumeCacheCallBk  = windows.GUID{Data1: 0x6E793361, Data2: 0x73C6, Data3: 0x11D0, Data4: [8]byte{0x84, 0x69, 0x00, 0xAA, 0x00, 0x44, 0x29, 0x01}}
)

const (
	cleanCoinitSTA       = 0x2
	cleanClsctxInprocLoc = 0x5
	evcfOutOfDiskSpace   = 0x00000002
	hrSFalse             = 1
	hrENoInterface       = 0x80004002
	hrEAbort             = 0x80004004
	hrStgENoMoreFiles    = 0x80030012
)

// SafeVolumeCacheHandlers 白名单：严格屏蔽 DownloadsFolder、Content Indexer Cleaner 与 User file versions！
var SafeVolumeCacheHandlers = map[string]bool{
	"Delivery Optimization Files":   true,
	"Update Cleanup":                true,
	"Previous Installations":        true,
	"D3D Shader Cache":              true,
	"Temporary Setup Files":         true,
	"Windows Upgrade Log Files":     true,
	"Windows Error Reporting Files": true,
}

type vcComObj struct {
	vtbl unsafe.Pointer
}

func (o *vcComObj) vtblProc(idx int) uintptr {
	return *(*uintptr)(unsafe.Add(o.vtbl, uintptr(idx)*unsafe.Sizeof(uintptr(0))))
}

func (o *vcComObj) release() {
	if o == nil || o.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(o.vtblProc(2), uintptr(unsafe.Pointer(o)))
}

type vcCallbackVTable struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
	scanProgress   uintptr
	purgeProgress  uintptr
}

type vcCallbackObj struct {
	vtbl      *vcCallbackVTable
	cancelled atomic.Bool
}

var (
	vcCBVTableOnce sync.Once
	vcCBVTable     vcCallbackVTable
)

func getVCCallbackVTable() *vcCallbackVTable {
	vcCBVTableOnce.Do(func() {
		vcCBVTable = vcCallbackVTable{
			queryInterface: syscall.NewCallback(func(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
				if riid == nil || ppv == nil {
					return hrENoInterface
				}
				g := *riid
				if g == iidIUnknownClean || g == iidIEmptyVolumeCacheCallBk {
					*ppv = this
					return 0
				}
				*ppv = 0
				return hrENoInterface
			}),
			addRef:  syscall.NewCallback(func(_ uintptr) uintptr { return 1 }),
			release: syscall.NewCallback(func(_ uintptr) uintptr { return 1 }),
			scanProgress: syscall.NewCallback(func(obj *vcCallbackObj, _ uintptr, _ uintptr, _ uintptr) uintptr {
				if obj != nil && obj.cancelled.Load() {
					return hrEAbort
				}
				return 0
			}),
			purgeProgress: syscall.NewCallback(func(obj *vcCallbackObj, _ uintptr, _ uintptr, _ uintptr, _ uintptr) uintptr {
				if obj != nil && obj.cancelled.Load() {
					return hrEAbort
				}
				return 0
			}),
		}
	})
	return &vcCBVTable
}

// QueryVolumeCacheSize 通过原生 STA COM (IEmptyVolumeCache2/IEmptyVolumeCache) 查询白名单系统清理项可释放体积。
func QueryVolumeCacheSize(ctx context.Context, handlerName, driveRoot string) VolumeCacheResult {
	if !SafeVolumeCacheHandlers[handlerName] {
		return VolumeCacheResult{HandlerName: handlerName, Error: "handler not in safe allowlist"}
	}
	if strings.TrimSpace(driveRoot) == "" {
		driveRoot = `C:\`
	}
	ch := make(chan VolumeCacheResult, 1)
	cb := &vcCallbackObj{vtbl: getVCCallbackVTable()}
	if ctx != nil {
		go func() {
			<-ctx.Done()
			cb.cancelled.Store(true)
		}()
	}
	go func() {
		sz, avail, err := invokeVolumeCacheSTA(handlerName, driveRoot, false, cb)
		res := VolumeCacheResult{HandlerName: handlerName, SizeBytes: sz, Available: avail}
		if err != nil {
			res.Error = err.Error()
		}
		ch <- res
	}()
	if ctx == nil {
		return <-ch
	}
	select {
	case <-ctx.Done():
		cb.cancelled.Store(true)
		return VolumeCacheResult{HandlerName: handlerName, Error: ctx.Err().Error()}
	case r := <-ch:
		return r
	}
}

// PurgeVolumeCacheLocal 在当前（已提权）进程中通过原生 STA COM 执行白名单 VolumeCaches 清理。
func PurgeVolumeCacheLocal(ctx context.Context, handlerName, driveRoot string) (int64, error) {
	if !SafeVolumeCacheHandlers[handlerName] {
		return 0, fmt.Errorf("volume cache handler %q is blocked by safety allowlist", handlerName)
	}
	if strings.TrimSpace(driveRoot) == "" {
		driveRoot = `C:\`
	}
	cb := &vcCallbackObj{vtbl: getVCCallbackVTable()}
	if ctx != nil {
		go func() {
			<-ctx.Done()
			cb.cancelled.Store(true)
		}()
	}
	type purgeOut struct {
		freed int64
		err   error
	}
	ch := make(chan purgeOut, 1)
	go func() {
		sz, _, err := invokeVolumeCacheSTA(handlerName, driveRoot, true, cb)
		ch <- purgeOut{freed: sz, err: err}
	}()
	if ctx == nil {
		out := <-ch
		return out.freed, out.err
	}
	select {
	case <-ctx.Done():
		cb.cancelled.Store(true)
		return 0, ctx.Err()
	case out := <-ch:
		return out.freed, out.err
	}
}

func invokeVolumeCacheSTA(handlerName, driveRoot string, doPurge bool, cb *vcCallbackObj) (int64, bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	regSubPath := `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\VolumeCaches\` + handlerName
	subU16, err := windows.UTF16PtrFromString(regSubPath)
	if err != nil {
		return 0, false, err
	}
	var hKey windows.Handle
	if err := windows.RegOpenKeyEx(windows.HKEY_LOCAL_MACHINE, subU16, 0, windows.KEY_READ, &hKey); err != nil {
		return 0, false, nil
	}
	defer windows.RegCloseKey(hKey)

	clsidStr, err := regReadDefaultString(hKey)
	if err != nil || strings.TrimSpace(clsidStr) == "" {
		return 0, false, nil
	}
	clsidU16, err := windows.UTF16PtrFromString(clsidStr)
	if err != nil {
		return 0, false, err
	}
	var clsid windows.GUID
	hrCLSID, _, _ := procCLSIDFromString.Call(uintptr(unsafe.Pointer(clsidU16)), uintptr(unsafe.Pointer(&clsid)))
	if int32(hrCLSID) < 0 {
		return 0, false, fmt.Errorf("CLSIDFromString(%s): 0x%08X", clsidStr, uint32(hrCLSID))
	}

	hrInit, _, _ := procCleanCoInitEx.Call(0, cleanCoinitSTA)
	if int32(hrInit) >= 0 {
		defer procCleanCoUninit.Call()
	}

	var obj *vcComObj
	hrCreate, _, _ := procCleanCoCreateInst.Call(
		uintptr(unsafe.Pointer(&clsid)),
		0,
		cleanClsctxInprocLoc,
		uintptr(unsafe.Pointer(&iidIEmptyVolumeCache2)),
		uintptr(unsafe.Pointer(&obj)),
	)
	isV2 := int32(hrCreate) >= 0 && obj != nil
	if !isV2 {
		hrCreate, _, _ = procCleanCoCreateInst.Call(
			uintptr(unsafe.Pointer(&clsid)),
			0,
			cleanClsctxInprocLoc,
			uintptr(unsafe.Pointer(&iidIEmptyVolumeCache)),
			uintptr(unsafe.Pointer(&obj)),
		)
		if int32(hrCreate) < 0 || obj == nil {
			return 0, false, fmt.Errorf("CoCreateInstance(%s): 0x%08X", handlerName, uint32(hrCreate))
		}
	}
	defer func() {
		var deactFlags uint32
		_, _, _ = syscall.SyscallN(obj.vtblProc(7), uintptr(unsafe.Pointer(obj)), uintptr(unsafe.Pointer(&deactFlags)))
		obj.release()
	}()

	volU16, _ := windows.UTF16PtrFromString(driveRoot)
	keyU16, _ := windows.UTF16PtrFromString(handlerName)
	var dispPtr, descPtr, btnPtr uintptr
	var flags uint32 = evcfOutOfDiskSpace

	var hrInitVC uintptr
	if isV2 {
		hrInitVC, _, _ = syscall.SyscallN(
			obj.vtblProc(8), // InitializeEx
			uintptr(unsafe.Pointer(obj)),
			uintptr(hKey),
			uintptr(unsafe.Pointer(volU16)),
			uintptr(unsafe.Pointer(keyU16)),
			uintptr(unsafe.Pointer(&dispPtr)),
			uintptr(unsafe.Pointer(&descPtr)),
			uintptr(unsafe.Pointer(&btnPtr)),
			uintptr(unsafe.Pointer(&flags)),
		)
	} else {
		hrInitVC, _, _ = syscall.SyscallN(
			obj.vtblProc(3), // Initialize
			uintptr(unsafe.Pointer(obj)),
			uintptr(hKey),
			uintptr(unsafe.Pointer(volU16)),
			uintptr(unsafe.Pointer(&dispPtr)),
			uintptr(unsafe.Pointer(&descPtr)),
			uintptr(unsafe.Pointer(&flags)),
		)
	}
	if dispPtr != 0 {
		_, _, _ = procCleanCoTaskFree.Call(dispPtr)
	}
	if descPtr != 0 {
		_, _, _ = procCleanCoTaskFree.Call(descPtr)
	}
	if btnPtr != 0 {
		_, _, _ = procCleanCoTaskFree.Call(btnPtr)
	}
	if uint32(hrInitVC) == hrSFalse {
		return 0, true, nil // S_FALSE 表示无可清理空间，非错误
	}
	if int32(hrInitVC) < 0 {
		return 0, false, fmt.Errorf("Initialize(%s): 0x%08X", handlerName, uint32(hrInitVC))
	}

	var spaceUsed uint64
	hrScan, _, _ := syscall.SyscallN(
		obj.vtblProc(4), // GetSpaceUsed
		uintptr(unsafe.Pointer(obj)),
		uintptr(unsafe.Pointer(&spaceUsed)),
		uintptr(unsafe.Pointer(cb)),
	)
	if int32(hrScan) < 0 {
		return 0, true, fmt.Errorf("GetSpaceUsed(%s): 0x%08X", handlerName, uint32(hrScan))
	}
	if !doPurge || spaceUsed == 0 {
		return int64(spaceUsed), true, nil
	}

	hrPurge, _, _ := syscall.SyscallN(
		obj.vtblProc(5), // Purge
		uintptr(unsafe.Pointer(obj)),
		uintptr(spaceUsed),
		uintptr(unsafe.Pointer(cb)),
	)
	if int32(hrPurge) < 0 && uint32(hrPurge) != hrStgENoMoreFiles {
		return 0, true, fmt.Errorf("Purge(%s): 0x%08X", handlerName, uint32(hrPurge))
	}
	return int64(spaceUsed), true, nil
}

func regReadDefaultString(hKey windows.Handle) (string, error) {
	var typ uint32
	var sz uint32 = 256
	buf := make([]byte, sz)
	err := windows.RegQueryValueEx(hKey, nil, nil, &typ, &buf[0], &sz)
	if errors.Is(err, windows.ERROR_MORE_DATA) && sz > 0 && sz < 8192 {
		buf = make([]byte, sz)
		err = windows.RegQueryValueEx(hKey, nil, nil, &typ, &buf[0], &sz)
	}
	if err != nil {
		return "", err
	}
	if sz < 2 {
		return "", nil
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[0])), sz/2)
	return windows.UTF16ToString(u16), nil
}
