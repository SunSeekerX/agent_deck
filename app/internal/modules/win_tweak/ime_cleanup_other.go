//go:build !windows

package wintweak

import (
	"context"

	"agent_deck/internal/kit/i18n"
)

// ProbeExtraTraditionalIME 在非 Windows 平台返回不支持状态。
func ProbeExtraTraditionalIME() IMECleanupState {
	return IMECleanupState{
		Supported:         false,
		UnsupportedReason: "non_windows",
	}
}

func LatestIMECleanupSnapshot(_ string) (string, error) { return "", nil }

// CleanExtraTraditionalIME 在非 Windows 平台返回平台限制错误。
func CleanExtraTraditionalIME(_ context.Context, _ string, _ IMECleanupState) (IMECleanupResult, error) {
	return IMECleanupResult{}, i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}

// RestoreExtraTraditionalIMEFromSnapshot 在非 Windows 平台返回平台限制错误。
func RestoreExtraTraditionalIMEFromSnapshot(_ context.Context, _, _ string) (IMECleanupResult, error) {
	return IMECleanupResult{}, i18n.NewError("t_wintweak_err_windows_only", "仅支持 Windows 平台", nil, nil)
}
