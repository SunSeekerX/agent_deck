//go:build windows

package assistant

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ioReparseTagSymlink    uint32 = 0xA000000C
	ioReparseTagMountPoint uint32 = 0xA0000003
)

type winFileAttributeTagInfo struct {
	FileAttributes uint32
	ReparseTag     uint32
}

type winFileDispositionInfo struct {
	DeleteFile uint8
}

func isWindowsConflictErr(err error) bool {
	return errors.Is(err, windows.ERROR_FILE_EXISTS) ||
		errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
		errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func isWindowsSymlinkReparsePoint(h windows.Handle) bool {
	var tag winFileAttributeTagInfo
	if err := windows.GetFileInformationByHandleEx(
		h,
		windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&tag)),
		uint32(unsafe.Sizeof(tag)),
	); err != nil {
		// Fail closed if we cannot inspect a reparse point's tag.
		return true
	}
	return tag.ReparseTag == ioReparseTagSymlink || tag.ReparseTag == ioReparseTagMountPoint
}

func markHandleDeleteOnClose(h windows.Handle) error {
	disp := winFileDispositionInfo{DeleteFile: 1}
	return windows.SetFileInformationByHandle(
		h,
		windows.FileDispositionInfo,
		(*byte)(unsafe.Pointer(&disp)),
		uint32(unsafe.Sizeof(disp)),
	)
}

func rewindWindowsHandle(h windows.Handle) error {
	var high int32
	_, err := windows.SetFilePointer(h, 0, &high, windows.FILE_BEGIN)
	return err
}

func sha256WindowsHandle(h windows.Handle) (string, error) {
	if err := rewindWindowsHandle(h); err != nil {
		return "", err
	}
	hasher := sha256.New()
	buf := make([]byte, 32<<10)
	for {
		var n uint32
		err := windows.ReadFile(h, buf, &n, nil)
		if n > 0 {
			_, _ = hasher.Write(buf[:n])
		}
		if err != nil {
			if errors.Is(err, windows.ERROR_HANDLE_EOF) {
				break
			}
			return "", err
		}
		if n == 0 {
			break
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func writeAllWindowsHandle(h windows.Handle, data []byte) error {
	for len(data) > 0 {
		chunk := data
		if len(chunk) > 1<<20 {
			chunk = chunk[:1<<20]
		}
		var written uint32
		if err := windows.WriteFile(h, chunk, &written, nil); err != nil {
			return err
		}
		if written == 0 {
			return fmt.Errorf("short write: 0 bytes written")
		}
		data = data[written:]
	}
	return nil
}

func writeProjectFileCheckedOS(clean string, data []byte, _ os.FileMode, expectExisted bool, expectBeforeSHA256 string) error {
	pathPtr, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return fmt.Errorf("encode path: %w", err)
	}

	if !expectExisted {
		// Atomic exclusive creation: kernel rejects if another process already created the file.
		h, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_WRITE|windows.DELETE,
			windows.FILE_SHARE_READ,
			nil,
			windows.CREATE_NEW,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			if isWindowsConflictErr(err) {
				return fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
			}
			return fmt.Errorf("create file: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = markHandleDeleteOnClose(h)
			}
			_ = windows.CloseHandle(h)
		}()
		if err := writeAllWindowsHandle(h, data); err != nil {
			return fmt.Errorf("write file: %w", err)
		}
		if err := windows.FlushFileBuffers(h); err != nil {
			return fmt.Errorf("flush file: %w", err)
		}
		committed = true
		return nil
	}

	// Open existing file with FILE_SHARE_READ ONLY (NO FILE_SHARE_WRITE, NO FILE_SHARE_DELETE)
	// so Windows enforces an OS-kernel exclusive write/rename/delete lock across all processes.
	h, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if isWindowsConflictErr(err) {
			return fmt.Errorf("%w: file %s modified or locked on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
		}
		return fmt.Errorf("open file for exclusive write: %w", err)
	}

	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		_ = windows.CloseHandle(h)
		return fmt.Errorf("inspect file handle: %w", err)
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return fmt.Errorf("%w: %s is a directory", ErrScope, filepath.Base(clean))
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		isLink := isWindowsSymlinkReparsePoint(h)
		_ = windows.CloseHandle(h)
		if isLink {
			return fmt.Errorf("%w: refusing to write symlink %s", ErrScope, filepath.Base(clean))
		}
		// Non-symlink reparse point (e.g. cloud placeholder): reopen without OPEN_REPARSE_POINT.
		h, err = windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			if isWindowsConflictErr(err) {
				return fmt.Errorf("%w: file %s modified or locked on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
			}
			return fmt.Errorf("open file for exclusive write: %w", err)
		}
	}
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil || fi.NumberOfLinks != 1 || fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return fmt.Errorf("%w: expected a single-link file", ErrScope)
	}
	f := os.NewFile(uintptr(h), clean)
	if f == nil {
		_ = windows.CloseHandle(h)
		return ErrFile
	}
	err = commitLockedProjectFile(f, data, expectBeforeSHA256)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return &fileRecoveryError{cause: closeErr, after: sha256Bytes(data)}
	}
	return nil
}

func removeProjectFileCheckedOS(clean string, expectAfterSHA256 string) error {
	pathPtr, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return fmt.Errorf("encode path: %w", err)
	}
	// Open with GENERIC_READ|DELETE and FILE_SHARE_READ ONLY (NO write/delete sharing)
	// so no other process can modify or rename the file between hash check and delete.
	h, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.DELETE,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			if expectAfterSHA256 != "" {
				return fmt.Errorf("%w: file %s missing on disk; refusing removal", ErrConflict, filepath.Base(clean))
			}
			return nil
		}
		if isWindowsConflictErr(err) {
			return fmt.Errorf("%w: file %s locked by another process; refusing removal", ErrConflict, filepath.Base(clean))
		}
		return fmt.Errorf("open file for checked removal: %w", err)
	}

	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		_ = windows.CloseHandle(h)
		return fmt.Errorf("inspect file handle: %w", err)
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return fmt.Errorf("%w: %s is a directory", ErrScope, filepath.Base(clean))
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		isLink := isWindowsSymlinkReparsePoint(h)
		_ = windows.CloseHandle(h)
		if isLink {
			return fmt.Errorf("%w: refusing to remove symlink %s", ErrScope, filepath.Base(clean))
		}
		h, err = windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.DELETE,
			windows.FILE_SHARE_READ,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			if isWindowsConflictErr(err) {
				return fmt.Errorf("%w: file %s locked by another process; refusing removal", ErrConflict, filepath.Base(clean))
			}
			return fmt.Errorf("open file for checked removal: %w", err)
		}
	}
	defer func() {
		if h != windows.InvalidHandle {
			_ = windows.CloseHandle(h)
		}
	}()

	if expectAfterSHA256 != "" {
		curSHA, err := sha256WindowsHandle(h)
		if err != nil {
			return fmt.Errorf("verify file hash before removal: %w", err)
		}
		if curSHA != expectAfterSHA256 {
			return fmt.Errorf("%w: file %s modified since step; refusing removal", ErrConflict, filepath.Base(clean))
		}
	}

	if err := markHandleDeleteOnClose(h); err != nil {
		return fmt.Errorf("mark file for deletion: %w", err)
	}
	closeErr := windows.CloseHandle(h)
	h = windows.InvalidHandle
	if closeErr != nil {
		return fmt.Errorf("close deleted file: %w", closeErr)
	}
	return nil
}
