//go:build !windows

package filelock

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"agent_deck/internal/kit/i18n"
)

func isSharingOrLockErrorOS(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "text file busy") || strings.Contains(msg, "resource temporarily unavailable")
}

func inspectFileLocksOS(path string) ([]LockerProcess, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, nil
	}
	selfPID := uint32(os.Getpid())
	var out []LockerProcess
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidNum, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil || pidNum == 0 {
			continue
		}
		fdDir := filepath.Join("/proc", entry.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		matched := false
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err == nil && filepath.Clean(target) == absPath {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		comm, _ := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
		exePath, _ := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		name := strings.TrimSpace(string(comm))
		if name == "" && exePath != "" {
			name = filepath.Base(exePath)
		}
		pid := uint32(pidNum)
		out = append(out, LockerProcess{
			PID:      pid,
			Name:     name,
			AppName:  name,
			ExePath:  exePath,
			AppType:  i18n.T("t_err_filelock_type_process"),
			Critical: isProtectedSystemProcess(name),
			IsSelf:   pid == selfPID,
		})
	}
	return out, nil
}

func terminateProcessByLocker(proc LockerProcess, force bool) error {
	pid := proc.PID
	p, err := os.FindProcess(int(pid))
	if err != nil {
		return err
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	if err := p.Signal(sig); err != nil {
		return i18n.NewError("t_err_filelock_signal_failed", "Failed to send signal to process PID {pid}", i18n.Args{"pid": pid}, err)
	}
	return nil
}
