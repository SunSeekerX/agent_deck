//go:build !windows

package disklens

import (
	"context"
	"os"
)

// DeleteTarget 非 Windows 平台安全删除实现（供单测使用）
func DeleteTarget(ctx context.Context, target ScanTarget, fullPath string, permanent bool) error {
	if IsProtectedPath(fullPath, target.Kind == TargetWSL) {
		return ErrProtectedSystemPath
	}
	return os.RemoveAll(fullPath)
}

// DeleteTargetsBatch 非 Windows 平台批量安全删除实现
func DeleteTargetsBatch(ctx context.Context, target ScanTarget, fullPaths []string, permanent bool) []error {
	if len(fullPaths) == 0 {
		return nil
	}
	errs := make([]error, len(fullPaths))
	for i, p := range fullPaths {
		if ctx != nil && ctx.Err() != nil {
			for j := i; j < len(fullPaths); j++ {
				errs[j] = ctx.Err()
			}
			break
		}
		errs[i] = DeleteTarget(ctx, target, p, permanent)
	}
	return errs
}

// RevealInExplorer 非 Windows 平台占位
func RevealInExplorer(target ScanTarget, fullPath string, isDir bool) error {
	return nil
}
