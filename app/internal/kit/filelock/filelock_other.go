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

func inspectFileLocksDetailedOS(path string) (InspectReport, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	absClean := filepath.Clean(absPath)
	isDir := false
	if info, serr := os.Stat(absClean); serr == nil && info.IsDir() {
		isDir = true
	}
	matchTarget := func(target string) bool {
		clean := filepath.Clean(target)
		if clean == absClean {
			return true
		}
		if isDir {
			return strings.HasPrefix(clean, absClean+string(filepath.Separator))
		}
		return false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return InspectReport{Incomplete: true}, err
	}
	selfPID := uint32(os.Getpid())
	incomplete := false
	var out []LockerProcess
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidNum, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil || pidNum == 0 {
			continue
		}
		matched := false
		appType := i18n.T("t_err_filelock_type_process")
		if isDir {
			if cwd, cerr := os.Readlink(filepath.Join("/proc", entry.Name(), "cwd")); cerr == nil && matchTarget(cwd) {
				matched = true
				appType = i18n.T("t_filelock_dir_match_cwd")
			} else if cerr != nil && os.IsPermission(cerr) {
				incomplete = true
			}
		}
		if !matched {
			fdDir := filepath.Join("/proc", entry.Name(), "fd")
			fds, ferr := os.ReadDir(fdDir)
			if ferr != nil {
				if os.IsPermission(ferr) {
					incomplete = true
				}
				continue
			}
			for _, fd := range fds {
				target, rerr := os.Readlink(filepath.Join(fdDir, fd.Name()))
				if rerr == nil && matchTarget(target) {
					matched = true
					break
				}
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
			AppType:  appType,
			Critical: isProtectedSystemProcess(name),
			IsSelf:   pid == selfPID,
		})
	}
	return InspectReport{Lockers: out, Incomplete: incomplete}, nil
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
