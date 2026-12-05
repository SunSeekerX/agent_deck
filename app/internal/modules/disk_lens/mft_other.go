//go:build !windows

package disklens

import (
	"context"
	"errors"
)

// ErrMFTAccessDenied 非 Windows 平台占位错误
var ErrMFTAccessDenied = errors.New("ntfs mft direct read is only supported on windows")

// ScanNTFSMFT 非 Windows 平台占位实现
func ScanNTFSMFT(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	return nil, ErrMFTAccessDenied
}
