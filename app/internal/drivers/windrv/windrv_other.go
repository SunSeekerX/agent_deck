//go:build !windows

package windrv

import (
	"context"
	"errors"
)

var errWindowsOnly = errors.New("windows driver engine is only supported on Windows")

func EnumDriverStorePackages(_ context.Context) ([]DriverPackage, bool, string, error) {
	return nil, false, errWindowsOnly.Error(), errWindowsOnly
}

func EnumPackageFiles(_ string) ([]string, error) {
	return nil, errWindowsOnly
}

func EnumPnPDevices(_ context.Context) ([]DeviceInfo, error) {
	return nil, errWindowsOnly
}

func ScanSnapshot(_ context.Context, _ map[string]bool) (Snapshot, error) {
	return Snapshot{}, errWindowsOnly
}

func ReenumerateHardware() error {
	return errWindowsOnly
}

func ReenumerateHardwareElevated(_ context.Context) error {
	return errWindowsOnly
}

func OpenNativeDeviceProperties(_ string) error {
	return errWindowsOnly
}

func VerifyFileSignatureStrict(_ string) (string, bool, error) {
	return "", false, errWindowsOnly
}

func VerifyFileSignatureCached(_ string) (string, bool, error) {
	return "", false, errWindowsOnly
}

func VerifyCatalogMemberStrict(_, _ string) (string, bool, error) {
	return "", false, errWindowsOnly
}

func VerifyCatalogMemberCached(_, _ string) (string, bool, error) {
	return "", false, errWindowsOnly
}

func expandCabArchive(_ context.Context, _, _ string) error {
	return errWindowsOnly
}

func DeletePackagesElevated(_ context.Context, _ []string, _, _ bool, _ string) ([]DeleteResult, bool, error) {
	return nil, false, errWindowsOnly
}

func AddInstallInfsElevated(_ context.Context, _ []string, _, _ bool, _ string) ([]DeleteResult, bool, error) {
	return nil, false, errWindowsOnly
}

func RemoveGhostDeviceElevated(_ context.Context, _ string) (bool, error) {
	return false, errWindowsOnly
}

func RollbackDeviceElevated(_ context.Context, _ string, _ bool, _ string) (bool, error) {
	return false, errWindowsOnly
}

func ToggleDeviceElevated(_ context.Context, _ string, _ bool) (bool, error) {
	return false, errWindowsOnly
}

func QueryPowerStatus() PowerStatus {
	return PowerStatus{OnAC: true, BatteryPercent: -1}
}

func CheckDisplayFallbackSafe() DisplayFallbackStatus {
	return DisplayFallbackStatus{Safe: true}
}

func SearchWindowsUpdateDrivers(_ context.Context) ([]UpdateCandidate, error) {
	return nil, errWindowsOnly
}
