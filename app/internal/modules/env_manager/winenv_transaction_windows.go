//go:build windows

package envmgr

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	envKTM                 = windows.NewLazySystemDLL("ktmw32.dll")
	envCreateTransaction   = envKTM.NewProc("CreateTransaction")
	envCommitTransaction   = envKTM.NewProc("CommitTransaction")
	envRollbackTransaction = envKTM.NewProc("RollbackTransaction")
	envCreateKeyTransacted = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyTransactedW")
)

func withEnvRegistryTransaction(root winreg.Key, path string, apply func(winreg.Key) error) error {
	for _, proc := range []*windows.LazyProc{envCreateTransaction, envCommitTransaction, envRollbackTransaction, envCreateKeyTransacted} {
		if err := proc.Find(); err != nil {
			return err
		}
	}
	handle, _, callErr := envCreateTransaction.Call(0, 0, 0, 0, 0, 10000, 0)
	if handle == 0 || handle == ^uintptr(0) {
		return fmt.Errorf("create registry transaction: %w", callErr)
	}
	defer windows.CloseHandle(windows.Handle(handle))
	defer envRollbackTransaction.Call(handle)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var key winreg.Key
	code, _, _ := envCreateKeyTransacted.Call(uintptr(root), uintptr(unsafe.Pointer(name)), 0, 0, 0,
		winreg.QUERY_VALUE|winreg.SET_VALUE, 0, uintptr(unsafe.Pointer(&key)), 0, handle, 0)
	if code != 0 {
		return envRegistryError(windows.Errno(code))
	}
	defer key.Close()
	if err := apply(key); err != nil {
		return envRegistryError(err)
	}
	ok, _, callErr := envCommitTransaction.Call(handle)
	if ok == 0 {
		return envRegistryError(fmt.Errorf("commit registry transaction: %w", callErr))
	}
	return nil
}

func envRegistryError(err error) error {
	if errors.Is(err, windows.ERROR_TRANSACTIONAL_CONFLICT) {
		return envChangedError("Environment")
	}
	return err
}

func checkEnvRegistryExpected(key winreg.Key, change EnvVarChange) error {
	if change.Expected == nil {
		return envChangedError(change.Name)
	}
	value, kind, err := key.GetStringValue(change.Name)
	current := EnvSnapshotVarState{Existed: err == nil, Value: value, RegType: regTypeName(kind)}
	if err != nil && !errors.Is(err, winreg.ErrNotExist) {
		return err
	}
	if !sameEnvState(current, *change.Expected) {
		return envChangedError(change.Name)
	}
	return nil
}
