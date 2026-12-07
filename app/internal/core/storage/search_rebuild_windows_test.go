//go:build windows

package storage

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSearchMigrationRetainsDatabaseWhenSidecarIsLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	seedLegacyV3SearchDB(t, path, "ssh_log|sidecar|1", "sidecarbodyneedle")
	sidecar := path + "-journal"
	if err := os.WriteFile(sidecar, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(sidecar)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != windows.InvalidHandle {
			_ = windows.CloseHandle(h)
		}
	}()
	s, _ := OpenSearchEngine("", path, false)
	if s != nil {
		_ = s.Close()
	}
	_ = windows.CloseHandle(h)
	h = windows.InvalidHandle
	_ = os.Remove(sidecar)
	s, err = OpenSearchEngine("", path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hits, err := s.Search(HybridQuery{Text: "sidecarbodyneedle", DocType: "ssh_log"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("migration lost original data after sidecar lock: hits=%v err=%v", hits, err)
	}
}
