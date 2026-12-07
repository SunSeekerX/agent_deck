//go:build windows

package windrv

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32WuaDLL               = windows.NewLazySystemDLL("ole32.dll")
	oleaut32WuaDLL            = windows.NewLazySystemDLL("oleaut32.dll")
	user32WuaDLL              = windows.NewLazySystemDLL("user32.dll")
	procWuaCoInitEx           = ole32WuaDLL.NewProc("CoInitializeEx")
	procWuaCoUninit           = ole32WuaDLL.NewProc("CoUninitialize")
	procWuaCoCreateInst       = ole32WuaDLL.NewProc("CoCreateInstance")
	procSysAllocString        = oleaut32WuaDLL.NewProc("SysAllocString")
	procSysFreeString         = oleaut32WuaDLL.NewProc("SysFreeString")
	procVariantClear          = oleaut32WuaDLL.NewProc("VariantClear")
	procMsgWaitForMultipleObj = user32WuaDLL.NewProc("MsgWaitForMultipleObjects")
	procPeekMessageW          = user32WuaDLL.NewProc("PeekMessageW")
	procTranslateMessage      = user32WuaDLL.NewProc("TranslateMessage")
	procDispatchMessageW      = user32WuaDLL.NewProc("DispatchMessageW")
)

var (
	// CLSID_UpdateSession {4CB43D7F-7EEE-4906-8698-60DA1C38F2FE}
	clsidUpdateSession = windows.GUID{Data1: 0x4CB43D7F, Data2: 0x7EEE, Data3: 0x4906, Data4: [8]byte{0x86, 0x98, 0x60, 0xDA, 0x1C, 0x38, 0xF2, 0xFE}}
	// IID_IUnknown {00000000-0000-0000-C000-000000000046}
	iidIUnknownWua = windows.GUID{Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	// IID_IDispatch {00020400-0000-0000-C000-000000000046}
	iidIDispatch = windows.GUID{Data1: 0x00020400, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	// IID_ISearchCompletedCallback {88AEE058-D4B0-4725-A2F1-814A67AE964C}
	iidISearchCompletedCallback = windows.GUID{Data1: 0x88AEE058, Data2: 0xD4B0, Data3: 0x4725, Data4: [8]byte{0xA2, 0xF1, 0x81, 0x4A, 0x67, 0xAE, 0x96, 0x4C}}
	iidNull                     = windows.GUID{}
)

const (
	wuaCoinitSTA        = 0x2
	wuaClsctxInprocLocal = 0x5
	dispatchMethod      = 0x1
	dispatchPropertyGet = 0x2
	localeUserDefault   = 0x0400
	qsAllInput          = 0x04FF
	pmRemove            = 0x0001
	hrENoInterfaceWua   = 0x80004002

	vtEmpty    = 0
	vtI4       = 3
	vtR8       = 5
	vtDate     = 7
	vtBSTR     = 8
	vtDispatch = 9
	vtBool     = 11
	vtUnknown  = 13
	vtDecimal  = 14
	vtI8       = 20
)

type comDispVTable struct {
	queryInterface   uintptr
	addRef           uintptr
	release          uintptr
	getTypeInfoCount uintptr
	getTypeInfo      uintptr
	getIDsOfNames    uintptr
	invoke           uintptr
}

type comDispatch struct {
	vtbl *comDispVTable
}

type comVariant struct {
	vt   uint16
	res1 uint16
	res2 uint16
	res3 uint16
	val  [16]byte
}

type comDispParams struct {
	rgvarg            uintptr
	rgdispidNamedArgs uintptr
	cArgs             uint32
	cNamedArgs        uint32
}

type comExcepInfo struct {
	wCode             uint16
	wReserved         uint16
	bstrSource        uintptr
	bstrDescription   uintptr
	bstrHelpFile      uintptr
	dwHelpContext     uint32
	pvReserved        uintptr
	pfnDeferredFillIn uintptr
	scode             int32
}

func (d *comDispatch) release() {
	if d == nil || d.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(d.vtbl.release, uintptr(unsafe.Pointer(d)))
}

func (d *comDispatch) dispID(name string) (int32, error) {
	u16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	namePtr := u16
	var id int32
	hr, _, _ := syscall.SyscallN(
		d.vtbl.getIDsOfNames,
		uintptr(unsafe.Pointer(d)),
		uintptr(unsafe.Pointer(&iidNull)),
		uintptr(unsafe.Pointer(&namePtr)),
		1,
		localeUserDefault,
		uintptr(unsafe.Pointer(&id)),
	)
	if int32(hr) < 0 {
		return 0, fmt.Errorf("GetIDsOfNames(%s): 0x%08X", name, uint32(hr))
	}
	return id, nil
}

func (d *comDispatch) call(name string, flags uint16, args ...comVariant) (comVariant, error) {
	id, err := d.dispID(name)
	if err != nil {
		return comVariant{}, err
	}
	var params comDispParams
	var rev []comVariant
	if len(args) > 0 {
		// IDispatch::Invoke 要求参数逆序传入
		rev = make([]comVariant, len(args))
		for i := range args {
			rev[len(args)-1-i] = args[i]
		}
		params.rgvarg = uintptr(unsafe.Pointer(&rev[0]))
		params.cArgs = uint32(len(rev))
	}
	var result comVariant
	var excep comExcepInfo
	var argErr uint32
	hr, _, _ := syscall.SyscallN(
		d.vtbl.invoke,
		uintptr(unsafe.Pointer(d)),
		uintptr(id),
		uintptr(unsafe.Pointer(&iidNull)),
		localeUserDefault,
		uintptr(flags),
		uintptr(unsafe.Pointer(&params)),
		uintptr(unsafe.Pointer(&result)),
		uintptr(unsafe.Pointer(&excep)),
		uintptr(unsafe.Pointer(&argErr)),
	)
	if excep.bstrSource != 0 {
		_, _, _ = procSysFreeString.Call(excep.bstrSource)
	}
	if excep.bstrDescription != 0 {
		_, _, _ = procSysFreeString.Call(excep.bstrDescription)
	}
	if excep.bstrHelpFile != 0 {
		_, _, _ = procSysFreeString.Call(excep.bstrHelpFile)
	}
	if int32(hr) < 0 {
		return comVariant{}, fmt.Errorf("IDispatch::Invoke(%s): 0x%08X", name, uint32(hr))
	}
	return result, nil
}

func (v *comVariant) clear() {
	if v == nil {
		return
	}
	_, _, _ = procVariantClear.Call(uintptr(unsafe.Pointer(v)))
}

func (v *comVariant) asString() string {
	if v.vt != vtBSTR {
		return ""
	}
	ptr := *(*(*uint16))(unsafe.Pointer(&v.val[0]))
	if ptr == nil {
		return ""
	}
	return strings.TrimSpace(windows.UTF16PtrToString(ptr))
}

func (v *comVariant) asInt64() int64 {
	switch v.vt {
	case vtI4:
		return int64(int32(binary.LittleEndian.Uint32(v.val[0:4])))
	case vtI8:
		return int64(binary.LittleEndian.Uint64(v.val[0:8]))
	case vtR8:
		f := math.Float64frombits(binary.LittleEndian.Uint64(v.val[0:8]))
		return int64(f)
	case vtDecimal:
		// DECIMAL 在 VARIANT 中从偏移 0 重叠，Lo64 位于 val[0..7]
		return int64(binary.LittleEndian.Uint64(v.val[0:8]))
	default:
		return 0
	}
}

func (v *comVariant) asBool() bool {
	if v.vt != vtBool {
		return false
	}
	return binary.LittleEndian.Uint16(v.val[0:2]) != 0
}

func (v *comVariant) asTime() time.Time {
	if v.vt != vtDate {
		return time.Time{}
	}
	days := math.Float64frombits(binary.LittleEndian.Uint64(v.val[0:8]))
	if days <= 0 {
		return time.Time{}
	}
	base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	return base.Add(time.Duration(days * float64(24*time.Hour)))
}

func (v *comVariant) asDispatch() *comDispatch {
	if v.vt != vtDispatch {
		return nil
	}
	return *(*(*comDispatch))(unsafe.Pointer(&v.val[0]))
}

func makeBSTRVariant(s string) (comVariant, func(), error) {
	u16, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return comVariant{}, func() {}, err
	}
	bstr, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(u16)))
	if bstr == 0 {
		return comVariant{}, func() {}, fmt.Errorf("SysAllocString failed")
	}
	var v comVariant
	v.vt = vtBSTR
	binary.LittleEndian.PutUint64(v.val[0:8], uint64(bstr))
	return v, func() { _, _, _ = procSysFreeString.Call(bstr) }, nil
}

func makeI4Variant(n int32) comVariant {
	var v comVariant
	v.vt = vtI4
	binary.LittleEndian.PutUint32(v.val[0:4], uint32(n))
	return v
}

func getPropString(d *comDispatch, name string) string {
	v, err := d.call(name, dispatchPropertyGet)
	if err != nil {
		return ""
	}
	defer v.clear()
	return v.asString()
}

func getPropInt64(d *comDispatch, name string) int64 {
	v, err := d.call(name, dispatchPropertyGet)
	if err != nil {
		return 0
	}
	defer v.clear()
	return v.asInt64()
}

func getPropBool(d *comDispatch, name string) bool {
	v, err := d.call(name, dispatchPropertyGet)
	if err != nil {
		return false
	}
	defer v.clear()
	return v.asBool()
}

func getPropTime(d *comDispatch, name string) time.Time {
	v, err := d.call(name, dispatchPropertyGet)
	if err != nil {
		return time.Time{}
	}
	defer v.clear()
	return v.asTime()
}

type wuaSearchCBVTable struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
	invoke         uintptr
}

type wuaSearchCBObj struct {
	vtbl        *wuaSearchCBVTable
	completedEv windows.Handle
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

var (
	wuaCBOnce   sync.Once
	wuaCBVTable wuaSearchCBVTable
)

func getWUASearchCBVTable() *wuaSearchCBVTable {
	wuaCBOnce.Do(func() {
		wuaCBVTable = wuaSearchCBVTable{
			queryInterface: syscall.NewCallback(func(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
				if riid == nil || ppv == nil {
					return hrENoInterfaceWua
				}
				g := *riid
				if g == iidIUnknownWua || g == iidISearchCompletedCallback {
					*ppv = this
					return 0
				}
				*ppv = 0
				return hrENoInterfaceWua
			}),
			addRef:  syscall.NewCallback(func(_ uintptr) uintptr { return 1 }),
			release: syscall.NewCallback(func(_ uintptr) uintptr { return 1 }),
			invoke: syscall.NewCallback(func(obj *wuaSearchCBObj, _ uintptr, _ uintptr) uintptr {
				if obj != nil && obj.completedEv != 0 {
					_ = windows.SetEvent(obj.completedEv)
				}
				return 0
			}),
		}
	})
	return &wuaCBVTable
}

func makeUnknownVariant(ptr unsafe.Pointer) comVariant {
	var v comVariant
	v.vt = vtUnknown
	*(*unsafe.Pointer)(unsafe.Pointer(&v.val[0])) = ptr
	return v
}

func pumpSTAMessages() {
	var msg winMsg
	for {
		r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove)
		if r == 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// SearchWindowsUpdateDrivers 通过纯 Go 原生异步 COM (BeginSearch + ISearchCompletedCallback + RequestAbort)
// 检索微软官方签名驱动更新；上下文取消或超时会真正向 WUA 发送 RequestAbort 并释放后台 STA 线程。
func SearchWindowsUpdateDrivers(ctx context.Context) ([]UpdateCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type wuaResult struct {
		items []UpdateCandidate
		err   error
	}
	ch := make(chan wuaResult, 1)
	go func() {
		items, err := searchWUADriversSTA(ctx)
		ch <- wuaResult{items: items, err: err}
	}()
	res := <-ch
	return res.items, res.err
}

func searchWUADriversSTA(ctx context.Context) ([]UpdateCandidate, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hrInit, _, _ := procWuaCoInitEx.Call(0, wuaCoinitSTA)
	if int32(hrInit) >= 0 {
		defer procWuaCoUninit.Call()
	}

	var session *comDispatch
	hr, _, _ := procWuaCoCreateInst.Call(
		uintptr(unsafe.Pointer(&clsidUpdateSession)),
		0,
		wuaClsctxInprocLocal,
		uintptr(unsafe.Pointer(&iidIDispatch)),
		uintptr(unsafe.Pointer(&session)),
	)
	if int32(hr) < 0 || session == nil {
		return nil, fmt.Errorf("CoCreateInstance(Microsoft.Update.Session) failed: 0x%08X", uint32(hr))
	}
	defer session.release()

	searcherVar, err := session.call("CreateUpdateSearcher", dispatchMethod)
	if err != nil {
		return nil, err
	}
	defer searcherVar.clear()
	searcher := searcherVar.asDispatch()
	if searcher == nil {
		return nil, fmt.Errorf("CreateUpdateSearcher returned nil")
	}

	critVar, freeCrit, err := makeBSTRVariant("IsInstalled=0 and Type='Driver' and IsHidden=0")
	if err != nil {
		return nil, err
	}
	defer freeCrit()

	completedEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(completedEv)

	cancelEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(cancelEv)

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = windows.SetEvent(cancelEv)
		case <-stopWatch:
		}
	}()

	cbObj := &wuaSearchCBObj{
		vtbl:        getWUASearchCBVTable(),
		completedEv: completedEv,
	}
	defer runtime.KeepAlive(cbObj)
	jobVar, err := searcher.call(
		"BeginSearch",
		dispatchMethod,
		critVar,
		makeUnknownVariant(unsafe.Pointer(cbObj)),
		comVariant{vt: vtEmpty},
	)
	if err != nil {
		return nil, err
	}
	defer jobVar.clear()
	job := jobVar.asDispatch()
	if job == nil {
		return nil, fmt.Errorf("BeginSearch returned nil ISearchJob")
	}

	// 纯事件驱动 MsgWaitForMultipleObjects(INFINITE) 同时监听 WUA 完成回调、ctx 取消事件与 STA COM 消息泵
	handles := [2]windows.Handle{completedEv, cancelEv}
	for {
		if getPropBool(job, "IsCompleted") {
			break
		}
		if ctx.Err() != nil {
			_, _ = job.call("RequestAbort", dispatchMethod)
			_, _ = job.call("CleanUp", dispatchMethod)
			return nil, ctx.Err()
		}
		waitStatus, _, _ := procMsgWaitForMultipleObj.Call(
			2,
			uintptr(unsafe.Pointer(&handles[0])),
			0,
			uintptr(windows.INFINITE),
			qsAllInput,
		)
		switch waitStatus {
		case 0: // completedEv
			break
		case 1: // cancelEv
			_, _ = job.call("RequestAbort", dispatchMethod)
			_, _ = job.call("CleanUp", dispatchMethod)
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
			return nil, context.Canceled
		case 2: // STA window/COM message arrived
			pumpSTAMessages()
			continue
		default:
			_, _ = job.call("RequestAbort", dispatchMethod)
			_, _ = job.call("CleanUp", dispatchMethod)
			return nil, fmt.Errorf("MsgWaitForMultipleObjects unexpected status: 0x%X", waitStatus)
		}
		break
	}
	runtime.KeepAlive(cbObj)

	searchResVar, err := searcher.call("EndSearch", dispatchMethod, jobVar)
	_, _ = job.call("CleanUp", dispatchMethod)
	if err != nil {
		return nil, err
	}
	defer searchResVar.clear()
	searchRes := searchResVar.asDispatch()
	if searchRes == nil {
		return nil, nil
	}

	updatesVar, err := searchRes.call("Updates", dispatchPropertyGet)
	if err != nil {
		return nil, err
	}
	defer updatesVar.clear()
	updates := updatesVar.asDispatch()
	if updates == nil {
		return nil, nil
	}

	count := getPropInt64(updates, "Count")
	if count <= 0 {
		return nil, nil
	}
	out := make([]UpdateCandidate, 0, count)
	for i := int64(0); i < count; i++ {
		itemVar, ierr := updates.call("Item", dispatchPropertyGet, makeI4Variant(int32(i)))
		if ierr != nil {
			continue
		}
		item := itemVar.asDispatch()
		if item != nil {
			title := getPropString(item, "Title")
			cls := getPropString(item, "DriverClass")
			mfg := getPropString(item, "DriverManufacturer")
			if mfg == "" {
				mfg = getPropString(item, "DriverProvider")
			}
			model := getPropString(item, "DriverModel")
			verDate := getPropTime(item, "DriverVerDate")
			sz := getPropInt64(item, "MaxDownloadSize")
			downloaded := getPropBool(item, "IsDownloaded")
			hwid := getPropString(item, "DriverHardwareID")

			uid := ""
			if idVar, idErr := item.call("Identity", dispatchPropertyGet); idErr == nil {
				if idDisp := idVar.asDispatch(); idDisp != nil {
					uid = getPropString(idDisp, "UpdateID")
				}
				idVar.clear()
			}
			if uid == "" {
				uid = fmt.Sprintf("wua-%d", i)
			}
			ver := ""
			if m := reCatalogVersionTail.FindStringSubmatch(title); len(m) == 2 {
				ver = m[1]
			}
			out = append(out, UpdateCandidate{
				Source:       "wua",
				ID:           "wua:" + uid,
				Title:        title,
				Version:      ver,
				Date:         verDate,
				SizeBytes:    sz,
				Class:        cls,
				Manufacturer: mfg,
				DeviceName:   model,
				MatchedHWID:  hwid,
				TrustLevel:   "official_wua",
				IsDownloaded: downloaded,
			})
		}
		itemVar.clear()
	}
	return out, nil
}
