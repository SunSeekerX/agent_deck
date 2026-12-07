//go:build !windows

package winfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ProtectedPathChecker 用于在递归删除时跳过受保护路径。
type ProtectedPathChecker func(path string) bool

func QueryRecycleBin(_ string) (RecycleBinInfo, error) {
	return RecycleBinInfo{}, errors.New("recycle bin is only supported on Windows")
}

func EmptyRecycleBin(_ string) error {
	return errors.New("recycle bin is only supported on Windows")
}

func CheckRecycleBinPolicy(_ string, _ int64) (RecyclePolicyCheck, error) {
	return RecyclePolicyCheck{Allowed: false, Reason: "unsupported platform"}, ErrUnsupportedRecyclePath
}

func MoveToRecycleBin(_ string) error {
	return ErrUnsupportedRecyclePath
}

func MoveBatchToRecycleBin(_ []string) error {
	return ErrUnsupportedRecyclePath
}

func CanDeleteFileProbe(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func IsReparsePoint(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

func HasLinkAncestor(_ string) (bool, error) {
	return false, nil
}

func ValidatePathForMutation(allowedRoot, targetPath string, isProtected ProtectedPathChecker) (string, error) {
	if !IsPathWithinRoot(allowedRoot, targetPath) {
		return "", ErrPathOutsideRoot
	}
	if isProtected != nil && isProtected(targetPath) {
		return "", ErrProtectedPath
	}
	if rep, err := IsReparsePoint(targetPath); err == nil && rep {
		return "", ErrReparsePointRejected
	}
	return targetPath, nil
}

func DeleteHandleSafe(allowedRoot, targetPath string, expectDir bool) error {
	return DeleteHandleSafeWithGuard(allowedRoot, targetPath, expectDir, nil)
}

func DeleteHandleSafeWithGuard(allowedRoot, targetPath string, _ bool, isProtected ProtectedPathChecker) error {
	if !IsPathWithinRoot(allowedRoot, targetPath) {
		return ErrPathOutsideRoot
	}
	if isProtected != nil && isProtected(targetPath) {
		return ErrProtectedPath
	}
	if rep, err := IsReparsePoint(targetPath); err == nil && rep {
		return ErrReparsePointRejected
	}
	return os.Remove(targetPath)
}

func DeleteTreeFiltered(ctx context.Context, opts DeleteTreeOptions) DeleteStats {
	return DeleteTreeWithinRoot(ctx, opts.AllowedRoot, opts.TargetPath, opts.OlderThan, opts.KeepRoot, opts.IsProtected)
}

func DeleteTreeWithinRoot(
	ctx context.Context,
	allowedRoot string,
	targetPath string,
	olderThan time.Duration,
	keepRoot bool,
	isProtected ProtectedPathChecker,
) DeleteStats {
	var stats DeleteStats
	if !IsPathWithinRoot(allowedRoot, targetPath) {
		stats.Errors = append(stats.Errors, ErrPathOutsideRoot.Error())
		return stats
	}
	cutoff := time.Time{}
	if olderThan > 0 {
		cutoff = time.Now().Add(-olderThan)
	}
	_ = filepath.WalkDir(targetPath, func(p string, d os.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		if p == targetPath && keepRoot {
			return nil
		}
		if isProtected != nil && isProtected(p) {
			stats.SkippedProtected++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			stats.SkippedReparse++
			return nil
		}
		if !d.IsDir() {
			if fi, ierr := d.Info(); ierr == nil {
				if !cutoff.IsZero() && fi.ModTime().After(cutoff) {
					stats.SkippedRecent++
					return nil
				}
				if rerr := os.Remove(p); rerr == nil {
					stats.DeletedFiles++
					stats.FreedBytes += fi.Size()
				}
			}
		}
		return nil
	})
	return stats
}
