//go:build windows

package windrv

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	setupapiDLL                   = windows.NewLazySystemDLL("setupapi.dll")
	newdevDLL                     = windows.NewLazySystemDLL("newdev.dll")
	kernel32DrvDLL                = windows.NewLazySystemDLL("kernel32.dll")
	procSetupDiCreateDeviceInfo   = setupapiDLL.NewProc("SetupDiCreateDeviceInfoList")
	procSetupDiOpenDeviceInfoW    = setupapiDLL.NewProc("SetupDiOpenDeviceInfoW")
	procSetupDiDestroyDevInfoList = setupapiDLL.NewProc("SetupDiDestroyDeviceInfoList")
	procDiRollbackDriver          = newdevDLL.NewProc("DiRollbackDriver")
	procGetSystemPowerStatus      = kernel32DrvDLL.NewProc("GetSystemPowerStatus")
)

const (
	rollbackFlagNoUI = 0x00000001
	errNoMoreItems   = 259
)

type spDevInfoData struct {
	cbSize    uint32
	classGUID windows.GUID
	devInst   uint32
	reserved  uintptr
}

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// QueryPowerStatus 零子进程查询 Windows 电源与电池电量状态（用于重型驱动安装前笔记本低电量保护）。
func QueryPowerStatus() PowerStatus {
	var st systemPowerStatus
	r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return PowerStatus{OnAC: true, BatteryPercent: -1}
	}
	hasBat := (st.BatteryFlag & 128) == 0 && st.BatteryFlag != 255
	pct := -1
	if st.BatteryLifePercent <= 100 {
		pct = int(st.BatteryLifePercent)
	}
	onAC := st.ACLineStatus == 1 || !hasBat
	return PowerStatus{
		OnAC:           onAC,
		HasBattery:     hasBat,
		BatteryPercent: pct,
	}
}

// CheckDisplayFallbackSafe 显卡驱动高危卸载前校验 BasicDisplay / BasicRender 服务未被禁用，防范彻底黑屏。
func CheckDisplayFallbackSafe() DisplayFallbackStatus {
	res := DisplayFallbackStatus{Safe: true}
	checkSvc := func(svcName string) bool {
		k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+svcName, winreg.QUERY_VALUE)
		if err != nil {
			return false
		}
		defer k.Close()
		startVal, _, err := k.GetIntegerValue("Start")
		return err == nil && startVal == 4 // SERVICE_DISABLED
	}
	res.BasicDisplayDisabled = checkSvc("BasicDisplay")
	res.BasicRenderDisabled = checkSvc("BasicRender")
	if res.BasicDisplayDisabled || res.BasicRenderDisabled {
		res.Safe = false
		res.Reason = "BasicDisplay or BasicRender fallback service is disabled in Windows registry"
	}
	return res
}

func rollbackDeviceDriverLocal(instanceID string) (bool, error) {
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return false, errors.New("empty device instance ID")
	}
	if err := procDiRollbackDriver.Find(); err != nil {
		return false, fmt.Errorf("newdev.dll!DiRollbackDriver unavailable: %w", err)
	}
	hDevInfo, _, err := procSetupDiCreateDeviceInfo.Call(0, 0)
	if hDevInfo == uintptr(windows.InvalidHandle) || hDevInfo == 0 {
		return false, fmt.Errorf("SetupDiCreateDeviceInfoList failed: %w", err)
	}
	defer procSetupDiDestroyDevInfoList.Call(hDevInfo)

	idPtr, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return false, err
	}
	devData := spDevInfoData{cbSize: uint32(unsafe.Sizeof(spDevInfoData{}))}
	ok, _, openErr := procSetupDiOpenDeviceInfoW.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(idPtr)),
		0,
		0,
		uintptr(unsafe.Pointer(&devData)),
	)
	if ok == 0 {
		return false, fmt.Errorf("SetupDiOpenDeviceInfoW(%s) failed: %w", id, openErr)
	}

	var needReboot int32
	r, _, rbErr := procDiRollbackDriver.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(&devData)),
		0,
		rollbackFlagNoUI,
		uintptr(unsafe.Pointer(&needReboot)),
	)
	if r == 0 {
		if errors.Is(rbErr, windows.Errno(errNoMoreItems)) {
			return false, errors.New("no previous driver version available for rollback")
		}
		return false, fmt.Errorf("DiRollbackDriver failed: %w", rbErr)
	}
	return needReboot != 0, nil
}
