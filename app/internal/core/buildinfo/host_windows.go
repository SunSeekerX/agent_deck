//go:build windows

package buildinfo

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	kernel32MemDLL            = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx  = kernel32MemDLL.NewProc("GlobalMemoryStatusEx")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func probeStaticHostInfo() HostInfo {
	info := HostInfo{
		OSName:   "Windows",
		CPUCores: runtime.NumCPU(),
		IsAdmin:  windows.GetCurrentProcessToken().IsElevated(),
	}

	// 纯 Go 零子进程读取 Windows 版本与构建号
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, winreg.QUERY_VALUE); err == nil {
		prod, _, _ := k.GetStringValue("ProductName")
		disp, _, _ := k.GetStringValue("DisplayVersion")
		buildStr, _, _ := k.GetStringValue("CurrentBuildNumber")
		ubr, _, _ := k.GetIntegerValue("UBR")
		_ = k.Close()

		buildNum, _ := strconv.Atoi(strings.TrimSpace(buildStr))
		if buildNum >= 22000 && strings.Contains(prod, "Windows 10") {
			prod = strings.Replace(prod, "Windows 10", "Windows 11", 1)
		}
		prod = strings.TrimSpace(prod)
		disp = strings.TrimSpace(disp)
		if prod == "" {
			if buildNum >= 22000 {
				prod = "Windows 11"
			} else if buildNum > 0 {
				prod = "Windows 10"
			} else {
				prod = "Windows"
			}
		}
		if disp != "" {
			info.OSName = prod + " " + disp
		} else {
			info.OSName = prod
		}
		if buildNum > 0 {
			info.OSBuild = fmt.Sprintf("%d.%d", buildNum, ubr)
		}
	}

	// 纯 Go 读取 CPU 型号
	if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, winreg.QUERY_VALUE); err == nil {
		if cpu, _, err := k.GetStringValue("ProcessorNameString"); err == nil {
			info.CPUModel = strings.TrimSpace(cpu)
		}
		_ = k.Close()
	}

	return info
}

// probeHostMemory 通过 Win32 GlobalMemoryStatusEx 实时读取系统总物理内存与当前可用物理内存
func probeHostMemory() (uint64, uint64) {
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		return ms.TotalPhys, ms.AvailPhys
	}
	return 0, 0
}
