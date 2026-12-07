//go:build windows

package sshcore

import (
	"sync"

	"golang.org/x/sys/windows"
)

var (
	sysACPEncOnce sync.Once
	sysACPEncName string
)

// systemANSIEncoding 返回当前 Windows 系统的默认 ANSI 代码页对应的标准编码名称，
// 用于在 GB18030 / Big5 / EUC-KR 等双字节编码存在数学重叠时精准对齐本机导出工具（MobaXterm/Xshell 等）的默认代码页。
func systemANSIEncoding() string {
	sysACPEncOnce.Do(func() {
		kernel32 := windows.NewLazySystemDLL("kernel32.dll")
		proc := kernel32.NewProc("GetACP")
		r1, _, _ := proc.Call()
		switch uint32(r1) {
		case 936, 54936:
			sysACPEncName = "GB18030"
		case 950:
			sysACPEncName = "Big5"
		case 932:
			sysACPEncName = "Shift_JIS"
		case 949:
			sysACPEncName = "EUC-KR"
		case 1252:
			sysACPEncName = "Windows-1252"
		}
	})
	return sysACPEncName
}
