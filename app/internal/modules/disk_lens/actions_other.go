//go:build !windows

package disklens

import (
	"context"
	"errors"
	"os"
	"time"
)

// CaptureTargetIdentity 非 Windows 平台占位实现。
func CaptureTargetIdentity(target ScanTarget, fullPath string) *DeleteTargetIdentity {
	return &DeleteTargetIdentity{CaptureErr: true}
}

// CaptureTargetIdentitiesBatch 非 Windows 平台占位实现。
func CaptureTargetIdentitiesBatch(target ScanTarget, fullPaths []string) []*DeleteTargetIdentity {
	out := make([]*DeleteTargetIdentity, len(fullPaths))
	for i := range out {
		out[i] = &DeleteTargetIdentity{CaptureErr: true}
	}
	return out
}

func CaptureTargetIdentitiesContext(ctx context.Context, target ScanTarget, paths []string) []*DeleteTargetIdentity {
	return CaptureTargetIdentitiesBatch(target, paths)
}

// DeleteTarget 非 Windows 平台安全删除实现（供单测使用）
func DeleteTarget(ctx context.Context, target ScanTarget, fullPath string, permanent bool) error {
	return DeleteTargetWithOptions(ctx, target, fullPath, permanent, DeleteOptions{})
}

// DeleteTargetWithOptions 非 Windows 平台带进度回调的安全删除实现。
func DeleteTargetWithOptions(ctx context.Context, target ScanTarget, fullPath string, permanent bool, opts DeleteOptions) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if IsProtectedPathForFS(fullPath, target.Kind == TargetWSL, target.FileSystem) {
		return ErrProtectedSystemPath
	}
	if opts.RequireIdentity || len(opts.ExpectedIdentities) != 0 {
		return ErrTargetIdentityMismatch
	}
	if !permanent {
		return errors.New("Recycle Bin is unavailable on this platform")
	}
	started := time.Now()
	if opts.OnProgress != nil {
		opts.OnProgress(DeleteProgress{
			ItemsTotal:  1,
			CurrentPath: fullPath,
			Permanent:   permanent,
		})
	}
	err := os.RemoveAll(fullPath)
	if opts.OnProgress != nil {
		opts.OnProgress(DeleteProgress{
			ItemsTotal:   1,
			ItemsDone:    1,
			FilesDeleted: 1,
			CurrentPath:  fullPath,
			Permanent:    permanent,
			ElapsedMs:    time.Since(started).Milliseconds(),
		})
	}
	return err
}

// DeleteTargetsBatch 非 Windows 平台批量安全删除实现
func DeleteTargetsBatch(ctx context.Context, target ScanTarget, fullPaths []string, permanent bool) []error {
	return DeleteTargetsBatchWithOptions(ctx, target, fullPaths, permanent, DeleteOptions{})
}

// DeleteTargetsBatchWithOptions 非 Windows 平台带进度回调的批量安全删除实现。
func DeleteTargetsBatchWithOptions(ctx context.Context, target ScanTarget, fullPaths []string, permanent bool, opts DeleteOptions) []error {
	results := DeleteTargetsBatchDetailed(ctx, target, fullPaths, permanent, opts)
	errs := make([]error, len(results))
	for i := range results {
		errs[i] = results[i].Err
	}
	return errs
}

// DeleteTargetsBatchDetailed 非 Windows 平台详细结果批量安全删除实现。
func DeleteTargetsBatchDetailed(ctx context.Context, target ScanTarget, fullPaths []string, permanent bool, opts DeleteOptions) []DeleteItemResult {
	if len(fullPaths) == 0 {
		return nil
	}
	started := time.Now()
	results := make([]DeleteItemResult, len(fullPaths))
	for i, p := range fullPaths {
		if ctx != nil && ctx.Err() != nil {
			for j := i; j < len(fullPaths); j++ {
				results[j] = DeleteItemResult{Err: ctx.Err()}
			}
			break
		}
		if opts.OnProgress != nil {
			opts.OnProgress(DeleteProgress{
				ItemsTotal:   len(fullPaths),
				ItemsDone:    i,
				FilesDeleted: uint64(i),
				CurrentPath:  p,
				Permanent:    permanent,
				ElapsedMs:    time.Since(started).Milliseconds(),
			})
		}
		single := DeleteOptions{RequireIdentity: opts.RequireIdentity}
		if i < len(opts.ExpectedIdentities) {
			single.ExpectedIdentities = opts.ExpectedIdentities[i : i+1]
		}
		err := DeleteTargetWithOptions(ctx, target, p, permanent, single)
		results[i] = DeleteItemResult{
			Err:     err,
			Started: true,
			Removed: err == nil,
		}
	}
	if opts.OnProgress != nil {
		opts.OnProgress(DeleteProgress{
			ItemsTotal:   len(fullPaths),
			ItemsDone:    len(fullPaths),
			FilesDeleted: uint64(len(fullPaths)),
			Permanent:    permanent,
			ElapsedMs:    time.Since(started).Milliseconds(),
		})
	}
	return results
}

// ProbeMissingPaths 非 Windows 平台核验哪些路径在磁盘上已不存在。
func ProbeMissingPaths(target ScanTarget, paths []string) map[string]bool {
	return ProbeMissingPathsContext(context.Background(), target, paths)
}
func ProbeMissingPathsContext(ctx context.Context, target ScanTarget, paths []string) map[string]bool {
	out := make(map[string]bool, len(paths))
	for _, p := range paths {
		if ctx.Err() != nil {
			break
		}
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			out[p] = true
		}
	}
	return out
}

// RevealInExplorer 非 Windows 平台占位
func RevealInExplorer(target ScanTarget, fullPath string, isDir bool) error {
	return nil
}
