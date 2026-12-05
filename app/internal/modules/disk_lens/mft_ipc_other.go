//go:build !windows

package disklens

import (
	"context"
	"errors"
)

// ErrUACCancelled 非 Windows 平台占位错误
var ErrUACCancelled = errors.New("uac elevation is only supported on windows")

// ScanNTFSMFTElevated 非 Windows 平台占位实现
func ScanNTFSMFTElevated(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	return nil, ErrMFTAccessDenied
}

// RunInternalMFTScan 非 Windows 平台占位实现
func RunInternalMFTScan(targetPath, pipeName string) error {
	return ErrMFTAccessDenied
}
