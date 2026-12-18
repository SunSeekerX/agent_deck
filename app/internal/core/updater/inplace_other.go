//go:build !windows

package updater

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// UpdateLock 在非 Windows 平台为轻量占位实现。
type UpdateLock struct{}

// Release 释放更新锁。
func (l *UpdateLock) Release() {}

// AcquireUpdateLock 在非 Windows 平台直接返回空锁。
func AcquireUpdateLock(ctx context.Context, appDir string) (*UpdateLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &UpdateLock{}, nil
}

// TryAcquireUpdateLock 在非 Windows 平台直接返回空锁。
func TryAcquireUpdateLock(appDir string) (*UpdateLock, bool, error) {
	return &UpdateLock{}, true, nil
}

// SnapshotExeIdentity 在非 Windows 平台返回空标识。
func SnapshotExeIdentity(string) string { return "" }

// WaitIfUpdatingAndForward 在非 Windows 平台为无操作。
func WaitIfUpdatingAndForward(ctx context.Context, initialExePath string, launchArgs []string) (bool, error) {
	return false, nil
}

// CheckPostPrimaryUpdateRace 在非 Windows 平台直接放行。
func CheckPostPrimaryUpdateRace(ctx context.Context, initialExePath, startupExeID string, launchArgs []string, releasePrimary func()) (PostPrimaryAction, error) {
	return PostPrimaryProceed, nil
}

func scheduleDeleteOnReboot(string) {}
func cleanupStaleAdminExecDirs()    {}

func tryAcquireExclusiveFileLock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}

func configureDetachedRelaunch(cmd *exec.Cmd)    {}
func configureHiddenHelperProcess(cmd *exec.Cmd) {}
func isCrossDeviceErr(err error) bool            { return errors.Is(err, syscall.EXDEV) }
func isWindowsReparsePoint(string) bool          { return false }

var atomicMoveReplaceFn = tryAtomicMoveReplace

func tryAtomicMoveReplace(srcPath, dstPath string) error { return os.Rename(srcPath, dstPath) }
func isFileInUseErr(error) bool                          { return false }

func sameDirectoryPath(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	fiA, errA := os.Stat(ca)
	fiB, errB := os.Stat(cb)
	return errA == nil && errB == nil && os.SameFile(fiA, fiB)
}
func createAdminOnlyTempDir(prefix string) (string, error) { return os.MkdirTemp("", prefix+"*") }
func resetFileACLToInheritParent(string) error             { return nil }
func isCurrentProcessElevated() bool                       { return false }
func pollProcessExit(int, time.Duration) (bool, uint32)    { return true, 0 }
func waitProcessExit(int, time.Duration) bool              { return true }

// RefreshUninstallVersion 在非 Windows 平台为无操作。
func RefreshUninstallVersion(appDir, newVersion string) error { return nil }

// LaunchElevatedInPlaceApply 在非 Windows 平台不支持。
func LaunchElevatedInPlaceApply(currentExe string, opts ElevatedApplyOptions) error {
	return errors.New("elevated in-place update is only supported on Windows")
}

// LaunchElevatedInstallerWithRelaunch 在非 Windows 平台不支持。
func LaunchElevatedInstallerWithRelaunch(currentExe string, opts ElevatedInstallerOptions) error {
	return errors.New("elevated installer update is only supported on Windows")
}

// BuildNSISSilentDirCommandLine 在非 Windows 平台仅作格式化返回。
func BuildNSISSilentDirCommandLine(installerPath, targetAppDir string) string {
	return `"` + installerPath + `" /S /D=` + targetAppDir
}

func runSilentNSISInstallerToDir(installerPath, targetAppDir string) error {
	return errors.New("NSIS installer is only supported on Windows")
}

// ErrDeElevationFailed 在非 Windows 平台为占位错误常量。
var ErrDeElevationFailed = errors.New("refusing to launch GUI under elevated administrator privileges because de-elevation failed")

func testCreateCurrentUserEnvBlock() (*uint16, func(), error) {
	return nil, func() {}, errors.New("unsupported on non-windows")
}

func relaunchGUIPID(exePath, workDir string, launchArgs []string, mustDeElevate bool) (int, error) {
	return relaunchWithExactArgsPID(exePath, workDir, launchArgs)
}

func launchElevatedRollback(string, []string) error {
	return errors.New("elevated rollback is only supported on Windows")
}
