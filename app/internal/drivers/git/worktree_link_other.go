//go:build !windows

package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// createWorktreeDepLink creates a Unix directory symlink from dstLink to srcDir
// and verifies via os.Lstat that the resulting entry is a symbolic link.
func createWorktreeDepLink(_ context.Context, srcDir, dstLink string) (string, error) {
	absSrc, err := filepath.Abs(strings.TrimSpace(srcDir))
	if err != nil {
		return "", fmt.Errorf("resolve dependency source path: %w", err)
	}
	absDst, err := filepath.Abs(strings.TrimSpace(dstLink))
	if err != nil {
		return "", fmt.Errorf("resolve dependency link path: %w", err)
	}
	if err := os.Symlink(absSrc, absDst); err != nil {
		return "", fmt.Errorf("create symlink %s -> %s: %w", absDst, absSrc, err)
	}
	if !isSafeLinkToUnlink(absDst) {
		return "", fmt.Errorf("created symlink %s failed symlink verification", absDst)
	}
	return "symlink", nil
}

// isSafeLinkToUnlink strictly verifies via os.Lstat that linkPath is a symbolic link
// and NEVER a regular directory or regular file.
func isSafeLinkToUnlink(linkPath string) bool {
	clean := filepath.Clean(strings.TrimSpace(linkPath))
	if clean == "" || clean == "." {
		return false
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

func writeFilePreservingHidden(path string, data []byte) error {
	return os.WriteFile(path, data, 0o644)
}
