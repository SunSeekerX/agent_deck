package disklens

import (
	"context"
	"errors"
)

// Scan 按目标类型与选项统一调度最优扫描引擎（Windows NTFS $MFT / Win32 并发遍历 / WSL 静态 Helper）
func Scan(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	if target.Kind == TargetWSL {
		return ScanWSL(ctx, target, opts)
	}

	if opts.PreferMFT && target.SupportsMFT {
		if IsProcessElevated() {
			tree, err := ScanNTFSMFT(ctx, target, opts)
			if err == nil {
				return tree, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// MFT 异常时平滑降级为 Win32 并发扫描
			fb, fberr := ScanWindowsWalk(ctx, target, opts)
			if fberr != nil {
				return nil, err
			}
			fb.Warnings = append(fb.Warnings, "MFT fallback: "+err.Error())
			return fb, nil
		}
		if opts.AllowElevate {
			tree, err := ScanNTFSMFTElevated(ctx, target, opts)
			if err == nil {
				return tree, nil
			}
			if errors.Is(err, ErrUACCancelled) || ctx.Err() != nil {
				return nil, err
			}
			fb, fberr := ScanWindowsWalk(ctx, target, opts)
			if fberr != nil {
				return nil, err
			}
			fb.Warnings = append(fb.Warnings, "Elevated MFT fallback: "+err.Error())
			return fb, nil
		}
	}

	return ScanWindowsWalk(ctx, target, opts)
}

// ScanSubfolder 对单个目录执行快速局部重扫（用于删除或外部改动后原地刷新子树）
func ScanSubfolder(ctx context.Context, baseTarget ScanTarget, fullPath string, excludeWSLMnt bool) (*ScanTree, error) {
	return ScanSubfolderWithOptions(ctx, baseTarget, fullPath, ScanOptions{ExcludeWSLMnt: excludeWSLMnt})
}

func ScanSubfolderWithOptions(ctx context.Context, baseTarget ScanTarget, fullPath string, opts ScanOptions) (*ScanTree, error) {
	if baseTarget.Kind == TargetWSL {
		subTarget := baseTarget
		subTarget.Path = fullPath
		return ScanWSL(ctx, subTarget, opts)
	}
	subTarget := TargetForFolder(fullPath)
	return ScanWindowsWalk(ctx, subTarget, opts)
}
