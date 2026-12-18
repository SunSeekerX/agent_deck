//go:build !windows

package assistant

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func flockExclusive(fd int) error {
	for {
		err := unix.Flock(fd, unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

func flockUnlock(fd int) {
	_ = unix.Flock(fd, unix.LOCK_UN)
}

func sha256OpenFile(f *os.File) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeAllFile(f *os.File, data []byte) error {
	for len(data) > 0 {
		n, err := f.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func writeProjectFileCheckedOS(clean string, data []byte, perm os.FileMode, expectExisted bool, expectBeforeSHA256 string) error {
	if !expectExisted {
		f, err := os.OpenFile(clean, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, perm)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
			}
			if errors.Is(err, unix.ELOOP) {
				return fmt.Errorf("%w: refusing to write symlink %s", ErrScope, filepath.Base(clean))
			}
			return fmt.Errorf("create file: %w", err)
		}
		committed := false
		defer func() {
			if f != nil {
				_ = f.Close()
			}
			if !committed {
				_ = os.Remove(clean)
			}
		}()
		if err := writeAllFile(f, data); err != nil {
			return fmt.Errorf("write file: %w", err)
		}
		if err := f.Sync(); err != nil {
			return fmt.Errorf("sync file: %w", err)
		}
		if err := f.Close(); err != nil {
			f = nil
			return fmt.Errorf("close file: %w", err)
		}
		f = nil
		committed = true
		return nil
	}

	f, err := os.OpenFile(clean, os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
		}
		if errors.Is(err, unix.ELOOP) {
			return fmt.Errorf("%w: refusing to write symlink %s", ErrScope, filepath.Base(clean))
		}
		return fmt.Errorf("open file for exclusive write: %w", err)
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()

	fd := int(f.Fd())
	if err := flockExclusive(fd); err != nil {
		return fmt.Errorf("lock file: %w", err)
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Nlink != 1 {
		return ErrScope
	}
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat opened file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrScope, filepath.Base(clean))
	}
	pathInfo, err := os.Lstat(clean)
	if err != nil || !os.SameFile(fi, pathInfo) {
		return fmt.Errorf("%w: file %s replaced on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
	}

	err = commitLockedProjectFile(f, data, expectBeforeSHA256)
	closeErr := f.Close()
	f = nil
	if err != nil {
		return err
	}
	if closeErr != nil {
		return &fileRecoveryError{cause: closeErr, after: sha256Bytes(data)}
	}
	return nil
}

func removeProjectFileCheckedOS(clean string, expectAfterSHA256 string) error {
	f, err := os.OpenFile(clean, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if expectAfterSHA256 != "" {
				return fmt.Errorf("%w: file %s missing on disk; refusing removal", ErrConflict, filepath.Base(clean))
			}
			return nil
		}
		if errors.Is(err, unix.ELOOP) {
			return fmt.Errorf("%w: refusing to remove symlink %s", ErrScope, filepath.Base(clean))
		}
		return fmt.Errorf("open file for checked removal: %w", err)
	}
	defer f.Close()

	fd := int(f.Fd())
	if err := flockExclusive(fd); err != nil {
		return fmt.Errorf("lock file: %w", err)
	}
	defer flockUnlock(fd)

	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat opened file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrScope, filepath.Base(clean))
	}
	pathInfo, err := os.Lstat(clean)
	if err != nil || !os.SameFile(fi, pathInfo) {
		return fmt.Errorf("%w: file %s replaced on disk; refusing removal", ErrConflict, filepath.Base(clean))
	}

	if expectAfterSHA256 != "" {
		curSHA, err := sha256OpenFile(f)
		if err != nil {
			return fmt.Errorf("verify file hash before removal: %w", err)
		}
		if curSHA != expectAfterSHA256 {
			return fmt.Errorf("%w: file %s modified since step; refusing removal", ErrConflict, filepath.Base(clean))
		}
	}

	if err := os.Remove(clean); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove file: %w", err)
	}
	return nil
}
