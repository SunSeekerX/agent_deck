//go:build windows

package sysnet

import (
	"os/exec"
	"syscall"
)

func hideNetToolWindow(cmd *exec.Cmd) {
	if cmd != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	}
}
