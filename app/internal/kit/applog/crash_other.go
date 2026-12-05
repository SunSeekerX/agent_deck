//go:build !windows

package applog

import (
	"errors"
	"syscall"
	"time"
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func processStartTime(_ int) (time.Time, bool) {
	return time.Time{}, false
}

func captureNativeStderrIfDetached(_, _ string, _ int) (string, func(), error) {
	return "", func() {}, nil
}

// ShowFatalErrorDialog 在非 Windows 平台为空实现（控制台直接可见错误）
func ShowFatalErrorDialog(_, _ string) {}
