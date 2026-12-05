//go:build windows

package appcfg

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/kit/filelock"
	"golang.org/x/sys/windows"
)

func TestAtomicWriteAbortsWhenExistingFileCannotBeRead(t *testing.T) {
	for name, shareMode := range map[string]uint32{
		"exclusive_handle":            0,
		"deny_read_allow_replacement": windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "config.json")
			original := []byte(`{"keep":"original data"}`)
			previousBackup := []byte("previous backup must remain untouched")
			if err := os.WriteFile(target, original, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target+".bak", previousBackup, 0o600); err != nil {
				t.Fatal(err)
			}
			func() {
				path, err := windows.UTF16PtrFromString(target)
				if err != nil {
					t.Fatal(err)
				}
				h, err := windows.CreateFile(path, windows.GENERIC_WRITE, shareMode, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer windows.CloseHandle(h)
				if _, err := os.ReadFile(target); err == nil {
					t.Fatal("test handle did not prevent reading the existing target")
				}
				err = AtomicWriteFile(target, []byte(`{"replacement":true}`), 0o600)
				lockErr, ok := filelock.AsFileLockError(err)
				if !ok || lockErr.Path != target {
					t.Fatalf("expected a file lock error before replacement: %v", err)
				}
			}()
			for path, expected := range map[string][]byte{target: original, target + ".bak": previousBackup} {
				got, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(got, expected) {
					t.Fatalf("changed unreadable target or backup %s: %v %q", path, err, got)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".agent_deck_tmp_") {
					t.Fatalf("temporary file leaked: %s", entry.Name())
				}
			}
		})
	}
}
