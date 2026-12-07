//go:build windows

package termkit

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ProcessHasActiveChild 检查指定 Windows 进程当前是否存在活跃前台业务子进程，
// 自动忽略控制台宿主（conhost/openconsole）与短生命周期提示符主题渲染器（oh-my-posh/starship），
// 避免 PowerShell 提示符刷新期间误判有前台子进程而回退到慢速逐字粘贴。
func ProcessHasActiveChild(pid int) bool {
	if pid <= 0 {
		return true
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil || snap == windows.InvalidHandle {
		return true
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return true
	}
	target := uint32(pid)
	for {
		if entry.ParentProcessID == target && entry.ProcessID != target {
			exe := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
			switch exe {
			case "conhost.exe", "openconsole.exe", "oh-my-posh.exe", "starship.exe", "omp.exe":
			default:
				return true
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return false
}
