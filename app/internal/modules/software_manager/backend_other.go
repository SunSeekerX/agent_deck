//go:build !windows

package softwaremgr

import (
	"context"
	"errors"
	"time"
)

type unsupportedBackend struct{}

func HandleInternal([]string) (bool, int) { return false, 0 }

// ResolveAppXLogo 非 Windows 平台占位实现。
func ResolveAppXLogo(_, _ string) string { return "" }

// NewPlatformBackend 在非 Windows 平台返回安全空实现后端。
func NewPlatformBackend() Backend {
	return &unsupportedBackend{}
}

func (*unsupportedBackend) IsElevated() bool { return false }
func (*unsupportedBackend) ScanWin32Registry(_ context.Context) ([]SoftwareEntry, error) {
	return nil, nil
}
func (*unsupportedBackend) ScanAppXPackages(_ context.Context) ([]SoftwareEntry, error) {
	return nil, nil
}
func (*unsupportedBackend) ScanWinGetMatches(_ context.Context) ([]WinGetMatch, error) {
	return nil, nil
}
func (*unsupportedBackend) MeasureDirSize(_ context.Context, _ string) (int64, bool, error) {
	return 0, false, nil
}
func (*unsupportedBackend) IsEntryStillRegistered(context.Context, SoftwareEntry) (bool, error) {
	return false, errors.New("software registration is only supported on Windows")
}
func (*unsupportedBackend) ExecuteUninstall(_ context.Context, entry SoftwareEntry, plan UninstallPlan) UninstallResult {
	return UninstallResult{
		AppID:   entry.ID,
		AppName: entry.DisplayName,
		Mode:    plan.Mode,
		Error:   "software manager is only supported on Windows",
	}
}
func (*unsupportedBackend) ScanLeftovers(_ context.Context, target SoftwareEntry, _ []SoftwareEntry) LeftoverScanResult {
	return LeftoverScanResult{AppID: target.ID, AppName: target.DisplayName, ScannedAt: time.Now()}
}
func (*unsupportedBackend) CleanLeftovers(_ context.Context, _ []LeftoverItem, _ string) CleanupResult {
	return CleanupResult{}
}
func (*unsupportedBackend) RemoveOrphanKey(_ context.Context, _ SoftwareEntry, _ string) (string, error) {
	return "", errors.New("not supported on this platform")
}
func (*unsupportedBackend) OpenInstallLocation(_ string) error {
	return errors.New("not supported on this platform")
}
func (*unsupportedBackend) OpenRegistryKey(_, _ string) error {
	return errors.New("not supported on this platform")
}
func (*unsupportedBackend) OpenExternalURL(_ string) error {
	return errors.New("not supported on this platform")
}
