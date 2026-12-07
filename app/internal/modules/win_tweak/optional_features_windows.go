//go:build windows

package wintweak

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	featureOLE             = windows.NewLazySystemDLL("ole32.dll")
	featureOLEAuto         = windows.NewLazySystemDLL("oleaut32.dll")
	featureCoInit          = featureOLE.NewProc("CoInitializeEx")
	featureCoUninit        = featureOLE.NewProc("CoUninitialize")
	featureCoCreate        = featureOLE.NewProc("CoCreateInstance")
	featureCoProxy         = featureOLE.NewProc("CoSetProxyBlanket")
	featureCoEnableCancel  = featureOLE.NewProc("CoEnableCallCancellation")
	featureCoDisableCancel = featureOLE.NewProc("CoDisableCallCancellation")
	featureCoCancel        = featureOLE.NewProc("CoCancelCall")
	featureAllocString     = featureOLEAuto.NewProc("SysAllocString")
	featureFreeString      = featureOLEAuto.NewProc("SysFreeString")
	featureClearVariant    = featureOLEAuto.NewProc("VariantClear")
)

type featureVariant struct {
	Kind     uint16
	Reserved [3]uint16
	Data     [16]byte
}

type featureCOMObject struct {
	vtable *[32]uintptr
}

//go:uintptrescapes
func featureCOMCall(object *featureCOMObject, method int, args ...uintptr) uintptr {
	fn := object.vtable[method]
	call := append([]uintptr{uintptr(unsafe.Pointer(object))}, args...)
	hr, _, _ := syscall.SyscallN(fn, call...)
	runtime.KeepAlive(object)
	return hr
}

func featureHRESULT(hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("Windows optional feature query failed (HRESULT 0x%08x)", uint32(hr))
	}
	return nil
}

func featureBSTR(value string) (uintptr, error) {
	ptr, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return 0, err
	}
	bstr, _, _ := featureAllocString.Call(uintptr(unsafe.Pointer(ptr)))
	if bstr == 0 {
		return 0, fmt.Errorf("cannot allocate optional feature query")
	}
	return bstr, nil
}

// queryOptionalFeatureStates reads the actual optional components through one native WMI query.
func queryOptionalFeatureStates(parent context.Context, names ...string) (map[string]uint32, error) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := featureCoInit.Call(0, 0)
	if err := featureHRESULT(hr); err != nil {
		return nil, err
	}
	defer featureCoUninit.Call()
	hr, _, _ = featureCoEnableCancel.Call(0)
	if err := featureHRESULT(hr); err != nil {
		return nil, err
	}
	defer featureCoDisableCancel.Call(0)
	threadID := windows.GetCurrentThreadId()
	finished, canceled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(canceled)
		select {
		case <-ctx.Done():
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				featureCoCancel.Call(uintptr(threadID), 0)
				select {
				case <-finished:
					return
				case <-ticker.C:
				}
			}
		case <-finished:
		}
	}()
	defer func() { close(finished); <-canceled }()

	clsid := windows.GUID{Data1: 0x4590f811, Data2: 0x1d3a, Data3: 0x11d0, Data4: [8]byte{0x89, 0x1f, 0x00, 0xaa, 0x00, 0x4b, 0x2e, 0x24}}
	iid := windows.GUID{Data1: 0xdc12a687, Data2: 0x737f, Data3: 0x11cf, Data4: [8]byte{0x88, 0x4d, 0x00, 0xaa, 0x00, 0x4b, 0x2e, 0x24}}
	var locator, service, enumerator *featureCOMObject
	hr, _, _ = featureCoCreate.Call(uintptr(unsafe.Pointer(&clsid)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&locator)))
	if err := featureHRESULT(hr); err != nil {
		return nil, err
	}
	defer featureCOMCall(locator, 2)
	namespace, err := featureBSTR(`ROOT\CIMV2`)
	if err != nil {
		return nil, err
	}
	defer featureFreeString.Call(namespace)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hr = featureCOMCall(locator, 3, namespace, 0, 0, 0, 0x80, 0, 0, uintptr(unsafe.Pointer(&service)))
	if err := featureHRESULT(hr); err != nil {
		return nil, err
	}
	defer featureCOMCall(service, 2)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hr, _, _ = featureCoProxy.Call(uintptr(unsafe.Pointer(service)), 10, 0, 0, 3, 3, 0, 0)
	if err := featureHRESULT(hr); err != nil {
		return nil, err
	}
	filters := make([]string, 0, len(names))
	for _, name := range names {
		if strings.ContainsAny(name, "'\\\x00") {
			return nil, fmt.Errorf("invalid optional feature name")
		}
		filters = append(filters, "Name='"+name+"'")
	}
	query, err := featureBSTR("SELECT Name, InstallState FROM Win32_OptionalFeature WHERE " + strings.Join(filters, " OR "))
	if err != nil {
		return nil, err
	}
	defer featureFreeString.Call(query)
	language, err := featureBSTR("WQL")
	if err != nil {
		return nil, err
	}
	defer featureFreeString.Call(language)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hr = featureCOMCall(service, 20, language, query, 0x30, 0, uintptr(unsafe.Pointer(&enumerator)))
	if err := featureHRESULT(hr); err != nil {
		return nil, err
	}
	defer featureCOMCall(enumerator, 2)
	result := make(map[string]uint32, len(names))
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var object *featureCOMObject
		var count uint32
		hr = featureCOMCall(enumerator, 4, 500, 1, uintptr(unsafe.Pointer(&object)), uintptr(unsafe.Pointer(&count)))
		if err := featureHRESULT(hr); err != nil {
			return nil, err
		}
		if count == 0 {
			if hr == 1 {
				break
			}
			if hr == 0x40004 {
				continue
			}
			return nil, fmt.Errorf("optional feature enumeration returned no result")
		}
		name, state, err := readOptionalFeatureObject(object)
		featureCOMCall(object, 2)
		if err != nil {
			return nil, err
		}
		result[name] = state
	}
	return result, nil
}

func readOptionalFeatureObject(object *featureCOMObject) (string, uint32, error) {
	get := func(name string) (featureVariant, error) {
		var value featureVariant
		ptr, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return value, err
		}
		hr := featureCOMCall(object, 4, uintptr(unsafe.Pointer(ptr)), 0, uintptr(unsafe.Pointer(&value)), 0, 0)
		return value, featureHRESULT(hr)
	}
	name, err := get("Name")
	defer featureClearVariant.Call(uintptr(unsafe.Pointer(&name)))
	if err != nil {
		return "", 0, err
	}
	state, err := get("InstallState")
	defer featureClearVariant.Call(uintptr(unsafe.Pointer(&state)))
	if err != nil {
		return "", 0, err
	}
	if name.Kind != 8 || (state.Kind != 3 && state.Kind != 19) {
		return "", 0, fmt.Errorf("invalid optional feature result types")
	}
	ptr := *(**uint16)(unsafe.Pointer(&name.Data[0]))
	return windows.UTF16PtrToString(ptr), *(*uint32)(unsafe.Pointer(&state.Data[0])), nil
}
