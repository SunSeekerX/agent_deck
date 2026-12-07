//go:build windows

package termkit

import "golang.org/x/sys/windows"

var (
	kernel32CtrlDLL           = windows.NewLazySystemDLL("kernel32.dll")
	procSetConsoleCtrlHandler = kernel32CtrlDLL.NewProc("SetConsoleCtrlHandler")
)

// EnsureConsoleCtrlCEnabled 清除当前进程可能从父进程（如 mygo dev / CREATE_NEW_PROCESS_GROUP）
// 继承的 CONSOLE_IGNORE_CTRL_C 标记，确保随后在 ConPTY 中派生的子进程能够正常接收 Ctrl+C (0x03) 中断信号。
func EnsureConsoleCtrlCEnabled() {
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 0)
}
