//go:build windows

package registry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	envscan "agent_deck/internal/core/env"
	winreg "golang.org/x/sys/windows/registry"
)

const (
	winUserEnvPath      = `Environment`
	hwndBroadcast       = 0xffff
	wmSettingChange     = 0x001A
	smtoAbortIfHung     = 0x0002
	broadcastEnvTimeout = 1000
)

var (
	user32EnvDLL        = syscall.NewLazyDLL("user32.dll")
	procSendMsgTimeoutW = user32EnvDLL.NewProc("SendMessageTimeoutW")
)

func readWindowsUserAutoCompactEnvState(key string) (existed bool, value string, regType uint32, err error) {
	k, err := winreg.OpenKey(winreg.CURRENT_USER, winUserEnvPath, winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return false, "", winreg.SZ, nil
		}
		return false, "", 0, err
	}
	defer k.Close()
	val, vt, err := k.GetStringValue(key)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return false, "", winreg.SZ, nil
		}
		return false, "", 0, err
	}
	if vt == 0 {
		vt = winreg.SZ
	}
	return true, val, vt, nil
}

func writeWindowsUserAutoCompactEnvState(key string, existed bool, value string, regType uint32) error {
	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, winUserEnvPath, winreg.SET_VALUE|winreg.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	if !existed {
		if err := k.DeleteValue(key); err != nil && !errors.Is(err, winreg.ErrNotExist) {
			return err
		}
		_ = os.Unsetenv(key)
	} else {
		if regType == winreg.EXPAND_SZ {
			if err := k.SetExpandStringValue(key, value); err != nil {
				return err
			}
		} else {
			if err := k.SetStringValue(key, value); err != nil {
				return err
			}
		}
		_ = os.Setenv(key, value)
	}
	broadcastWindowsEnvChange()
	return nil
}

func broadcastWindowsEnvChange() {
	envPtr, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var res uintptr
	_, _, _ = procSendMsgTimeoutW.Call(
		uintptr(hwndBroadcast),
		uintptr(wmSettingChange),
		0,
		uintptr(unsafe.Pointer(envPtr)),
		uintptr(smtoAbortIfHung),
		uintptr(broadcastEnvTimeout),
		uintptr(unsafe.Pointer(&res)),
	)
}

func validateWSLShellSyntaxPlatform(env envscan.Environment, rcPath, originalContent, patchedContent string) error {
	if env.Kind != envscan.KindWSL {
		return nil
	}
	user := extractWSLUser(env)
	if user == "" || strings.TrimSpace(env.Distro) == "" || wslUNCRootFromHome(env.HomeDir) == "" {
		return fmt.Errorf("cannot identify WSL user or distribution")
	}
	exe, err := resolveSystemWSLExecutable()
	if err != nil {
		return err
	}
	interp := shellInterpreterForRC(rcPath)
	_, err = runHiddenCmdInJob(context.Background(), 5*time.Second, patchedContent, exe, "-d", env.Distro, "-u", user, "--cd", "/", "-e", "/bin/"+interp, "-n")
	if err != nil {
		return fmt.Errorf("%s syntax check (%s -n) failed: %w", filepath.Base(rcPath), interp, err)
	}
	return nil
}
