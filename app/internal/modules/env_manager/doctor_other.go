//go:build !windows

package envmgr

import (
	"context"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
)

// InspectPowerShellExecutionPolicy 在非 Windows 平台返回空状态
func InspectPowerShellExecutionPolicy(_ context.Context) PSExecutionPolicyState {
	return PSExecutionPolicyState{}
}

// GetPowerShellExecutionPolicy 在非 Windows 平台返回空字符串
func GetPowerShellExecutionPolicy(_ context.Context) string {
	return ""
}

// FixPowerShellExecutionPolicy 在非 Windows 平台为无操作
func FixPowerShellExecutionPolicy(_ context.Context) error {
	return nil
}

// FixPowerShellExecutionPolicyWithBackup 在非 Windows 平台为无操作
func FixPowerShellExecutionPolicyWithBackup(_ context.Context, _ string) (appcfg.RollbackFileEntry, error) {
	return appcfg.RollbackFileEntry{}, nil
}

// RestorePSPolicySnapshot 在非 Windows 平台为无操作
func RestorePSPolicySnapshot(_, _ string) (appcfg.RollbackFileEntry, error) {
	return appcfg.RollbackFileEntry{}, nil
}

// LocateGitBash 在非 Windows 平台返回空字符串
func LocateGitBash(_ envscan.Environment) string {
	return ""
}
