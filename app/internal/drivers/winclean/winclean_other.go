//go:build !windows

package winclean

import (
	"context"
	"errors"

	"agent_deck/internal/kit/winfs"
)

var errWindowsOnlyClean = errors.New("windows cleaner driver is only supported on Windows")

type ElevatedTreeRequest struct {
	AllowedRoot  string
	TargetPath   string
	Patterns     []string
	Recurse      bool
	OlderHours   int
	KeepRoot     bool
	DeleteMode   string
	ExcludePaths []string
}

func SnapshotRunningProcesses() map[string]bool {
	return map[string]bool{}
}

func QueryVolumeCacheSize(_ context.Context, handlerName, _ string) VolumeCacheResult {
	return VolumeCacheResult{HandlerName: handlerName, Error: errWindowsOnlyClean.Error()}
}

func PurgeVolumeCacheLocal(_ context.Context, _, _ string) (int64, error) {
	return 0, errWindowsOnlyClean
}

func CleanWindowsUpdateDownloadElevated(_ context.Context, _ string, _ []string) (winfs.DeleteStats, error) {
	return winfs.DeleteStats{}, errWindowsOnlyClean
}

func PurgeVolumeCacheElevated(_ context.Context, _, _ string) (int64, error) {
	return 0, errWindowsOnlyClean
}

func DeleteElevatedTreesElevated(_ context.Context, _ []ElevatedTreeRequest) (winfs.DeleteStats, error) {
	return winfs.DeleteStats{}, errWindowsOnlyClean
}

func RunDISMComponentCleanupElevated(_ context.Context, _ bool) error {
	return errWindowsOnlyClean
}

func CheckMSIActivityGate() (bool, string) {
	return true, errWindowsOnlyClean.Error()
}

func ScanMSIOrphans(_ context.Context) MSIOrphanReport {
	return MSIOrphanReport{Blocked: true, BlockReason: errWindowsOnlyClean.Error()}
}

func ScanMSIOrphansElevated(_ context.Context) MSIOrphanReport {
	return MSIOrphanReport{Blocked: true, BlockReason: errWindowsOnlyClean.Error()}
}

func QuarantineMSIOrphansElevated(_ context.Context, _ []string, _ string) ([]MSIQuarantineItem, error) {
	return nil, errWindowsOnlyClean
}

func RestoreMSIQuarantineElevated(_ context.Context, _ string, _ MSIQuarantineItem) error {
	return errWindowsOnlyClean
}

func ListMSIQuarantineItems(_ string) []MSIQuarantineItem {
	return nil
}

func PurgeMSIQuarantineItems(_ string, _ []MSIQuarantineItem) (int, int64, []string) {
	return 0, 0, []string{errWindowsOnlyClean.Error()}
}
