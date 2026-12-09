//go:build !windows

package winopt

import (
	"context"
	"errors"
)

// ApplyPlan 在非 Windows 平台上返回不支持提示。
func ApplyPlan(_ context.Context, _ ApplyRequest) (ApplyResult, error) {
	return ApplyResult{}, errors.New("windows health optimizer is only supported on Windows")
}

// RunRollback 在非 Windows 平台上返回不支持提示。
func RunRollback(_ context.Context, _ RollbackRequest) (string, error) {
	return "", errors.New("windows health optimizer rollback is only supported on Windows")
}
