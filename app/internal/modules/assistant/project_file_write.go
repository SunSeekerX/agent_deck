package assistant

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type projectPathLockEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	projectFileLocksMu sync.Mutex
	projectFileLocks   = make(map[string]*projectPathLockEntry)
)

// acquireProjectFileLock serializes concurrent in-process writers/removers on
// the same cleaned file path and releases map entries once unreferenced.
func acquireProjectFileLock(path string) func() {
	key := normalizedFilePathKey(path)
	if key == "" {
		key = filepath.Clean(path)
	}
	projectFileLocksMu.Lock()
	entry := projectFileLocks[key]
	if entry == nil {
		entry = &projectPathLockEntry{}
		projectFileLocks[key] = entry
	}
	entry.refs++
	projectFileLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		projectFileLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(projectFileLocks, key)
		}
		projectFileLocksMu.Unlock()
	}
}

// Existing files stay locked until verification, commit and possible rollback finish.
func writeProjectFileChecked(path string, data []byte, perm os.FileMode, expectExisted bool, expectBeforeSHA256 string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ErrInput
	}
	clean := filepath.Clean(trimmed)
	if perm == 0 {
		perm = 0600
	}

	unlock := acquireProjectFileLock(clean)
	defer unlock()

	// Refuse symlinks and non-regular files before opening.
	info, err := os.Lstat(clean)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: refusing to write symlink %s", ErrScope, filepath.Base(clean))
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: %s is not a regular file", ErrScope, filepath.Base(clean))
		}
		if !expectExisted {
			return fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if expectExisted {
			return fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(clean))
		}
	} else {
		return fmt.Errorf("stat target file: %w", err)
	}

	return writeProjectFileCheckedOS(clean, data, perm, expectExisted, expectBeforeSHA256)
}

// removeProjectFileChecked removes a newly-created project file only after
// verifying under an OS-level exclusive lock that its current SHA-256 matches
// expectAfterSHA256 (when non-empty), preventing any race between verification
// and deletion.
func removeProjectFileChecked(path string, expectAfterSHA256 string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ErrInput
	}
	clean := filepath.Clean(trimmed)

	unlock := acquireProjectFileLock(clean)
	defer unlock()

	info, err := os.Lstat(clean)
	if errors.Is(err, os.ErrNotExist) {
		if expectAfterSHA256 != "" {
			return fmt.Errorf("%w: file %s missing on disk; refusing removal", ErrConflict, filepath.Base(clean))
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat target file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: refusing to remove symlink %s", ErrScope, filepath.Base(clean))
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrScope, filepath.Base(clean))
	}

	return removeProjectFileCheckedOS(clean, expectAfterSHA256)
}

// A failed commit with an unconfirmed rollback must keep the durable undo copy.
type fileRecoveryError struct {
	cause error
	after string
}

func (e *fileRecoveryError) Error() string { return "file update needs recovery: " + e.cause.Error() }
func (e *fileRecoveryError) Unwrap() error { return e.cause }

type lockedProjectFile interface {
	io.ReadWriteSeeker
	Truncate(int64) error
	Sync() error
}

func readLockedProjectFile(f lockedProjectFile) ([]byte, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, toolMaxUndoBytes+1))
	if len(b) > toolMaxUndoBytes {
		return nil, ErrLimit
	}
	return b, err
}

func replaceLockedContents(f lockedProjectFile, data []byte) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	n, err := f.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	if err = f.Truncate(int64(n)); err != nil {
		return err
	}
	return f.Sync()
}

func commitLockedProjectFile(f lockedProjectFile, data []byte, expected string) error {
	original, err := readLockedProjectFile(f)
	if err != nil {
		return err
	}
	before := sha256Bytes(original)
	if expected != "" && before != expected {
		return fmt.Errorf("%w: contents changed since approval", ErrConflict)
	}
	if err = replaceLockedContents(f, data); err == nil {
		return nil
	}
	// Roll back on the same handle so no intervening edits can be overwritten.
	restoreErr := replaceLockedContents(f, original)
	current, readErr := readLockedProjectFile(f)
	after := ""
	if readErr == nil {
		after = sha256Bytes(current)
		if restoreErr == nil && after == before {
			return fmt.Errorf("write failed, original restored: %w", err)
		}
	}
	return &fileRecoveryError{cause: errors.Join(err, restoreErr, readErr), after: after}
}

func recordWriteFailure(step *AgentStep, path, backup, before string, err error) error {
	if backup == "" {
		return err
	}
	var recovery *fileRecoveryError
	if !errors.As(err, &recovery) {
		_ = os.Remove(backup)
		return err
	}
	step.Undoable = recovery.after != ""
	step.UndoExisted = true
	step.UndoTargetPath = path
	step.UndoBackupPath = backup
	step.UndoBeforeSHA256 = before
	step.UndoAfterSHA256 = recovery.after
	return fmt.Errorf("%w (original retained at %s)", err, backup)
}
