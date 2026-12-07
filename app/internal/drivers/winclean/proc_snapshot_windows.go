//go:build windows

package winclean

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SnapshotRunningProcesses 单次零子进程调用 CreateToolhelp32Snapshot 获取当前全部活跃进程可执行名（小写）。
func SnapshotRunningProcesses() map[string]bool {
	out := make(map[string]bool, 128)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return out
	}
	for {
		name := strings.ToLower(strings.TrimSpace(windows.UTF16ToString(pe.ExeFile[:])))
		if name != "" {
			out[name] = true
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return out
}
