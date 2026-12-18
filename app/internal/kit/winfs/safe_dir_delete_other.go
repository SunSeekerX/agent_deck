//go:build !windows

package winfs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func CapturePathIdentity(path string) (PathIdentity, error) {
	clean := filepath.Clean(path)
	if IsProtectedSystemPath(clean, true) {
		return PathIdentity{}, ErrProtectedPath
	}
	fi, err := os.Lstat(clean)
	if err != nil {
		return PathIdentity{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return PathIdentity{}, ErrReparsePointRejected
	}
	id := PathIdentity{
		Valid:     true,
		IsDir:     fi.IsDir(),
		FinalPath: clean,
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		id.UnixDevIno = fmt.Sprintf("%d:%d", uint64(st.Dev), uint64(st.Ino))
	}
	return id, nil
}

func VerifyPathIdentity(path string, expected PathIdentity) error {
	cur, err := CapturePathIdentity(path)
	if err != nil {
		return err
	}
	if !expected.Valid {
		return nil
	}
	if cur.IsDir != expected.IsDir {
		return ErrTargetIdentityChanged
	}
	if expected.UnixDevIno != "" && cur.UnixDevIno != "" && expected.UnixDevIno != cur.UnixDevIno {
		return ErrTargetIdentityChanged
	}
	return nil
}

func DeleteDirectoryAtomicPermanent(
	ctx context.Context,
	targetPath string,
	expected PathIdentity,
	isProtected ProtectedPathChecker,
) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	clean := filepath.Clean(targetPath)
	if IsProtectedSystemPath(clean, true) || (isProtected != nil && isProtected(clean)) {
		return ErrProtectedPath
	}
	if expected.Valid {
		if err := VerifyPathIdentity(clean, expected); err != nil {
			return err
		}
	}
	return os.RemoveAll(clean)
}
