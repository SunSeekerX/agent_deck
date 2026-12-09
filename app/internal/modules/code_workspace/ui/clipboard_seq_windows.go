//go:build windows

package ui

import "syscall"

var (
	user32ClipboardDLL         = syscall.NewLazyDLL("user32.dll")
	procGetClipboardSeqNumber  = user32ClipboardDLL.NewProc("GetClipboardSequenceNumber")
)

func osClipboardSequenceNumber() uint32 {
	r, _, _ := procGetClipboardSeqNumber.Call()
	return uint32(r)
}
