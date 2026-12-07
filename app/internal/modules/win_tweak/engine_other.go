//go:build !windows

package wintweak

import (
	"context"
	"runtime"
	"time"

	"agent_deck/internal/kit/i18n"
)

type otherBackend struct{}

// NewPlatformBackend 返回非 Windows 平台的只读降级后端
func NewPlatformBackend() Backend {
	return &otherBackend{}
}

// IsProcessElevated 在非 Windows 平台返回 false
func IsProcessElevated() bool {
	return false
}

func (o *otherBackend) ProbeSystem(_ context.Context) (SystemOverview, []AppXApp, []CuratedSoftware, error) {
	winOnlyLabel := i18n.Lookup("t_wintweak_status_windows_only", "仅 Windows 10/11 可用")
	return SystemOverview{
		OSName:              runtime.GOOS,
		Arch:                runtime.GOARCH,
		UCPDStatusLabel:     winOnlyLabel,
		DefenderStatusLabel: winOnlyLabel,
		ScannedAt:           time.Now(),
	}, AppXCatalog(), CuratedSoftwareCatalog(), i18n.NewError("t_wintweak_err_non_windows_host", "当前运行于 {os}，Windows 11 调优功能仅支持 Windows 宿主环境", i18n.Args{"os": runtime.GOOS}, nil)
}

func (o *otherBackend) ReadRegValue(root, path, name string) (RegSnapshotValue, error) {
	return RegSnapshotValue{Root: root, Path: path, Name: name}, nil
}

func (o *otherBackend) ReadRegTree(root, path string) (RegTreeSnapshot, error) {
	return RegTreeSnapshot{Root: root, Path: path}, nil
}

func (o *otherBackend) RegKeyExists(_, _ string) (bool, error) { return false, nil }
func (o *otherBackend) ApplyRegOps(_ []RegOp) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) RestoreRegSnapshots(_ []RegSnapshotValue) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) ReadSpecial(_ context.Context, _ string, _ SystemOverview) (string, bool, error) {
	return "", false, nil
}
func (o *otherBackend) ApplySpecial(_ context.Context, _, _ string, _ SystemOverview) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) ApplyElevatedBatch(_ context.Context, _ []RegOp, _ []RegSnapshotValue, _ []SpecialApplyItem, _ SystemOverview) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) NotifyShellChanged() {}
func (o *otherBackend) RestartExplorer(_ context.Context) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) FlushDNSCache(_ context.Context) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) RefreshIconCache(_ context.Context) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) LaunchQuickTool(_ QuickTool) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) OpenHostsFile() error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) RelaunchAsAdmin() error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
func (o *otherBackend) CreateRestorePoint(_ context.Context, _ string) error {
	return i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
