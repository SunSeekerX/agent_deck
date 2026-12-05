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

// RevealInExplorer 非 Windows 平台占位
func RevealInExplorer(target ScanTarget, fullPath string, isDir bool) error {
	return nil
}
