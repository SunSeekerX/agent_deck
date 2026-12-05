//go:build windows

package sessions

import (
	"os"
	"path/filepath"
	"testing"

	"agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

func TestFix16ExclusiveFileLockPreservesSession(t *testing.T) {
	home := t.TempDir()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home, Available: true}
	path := filepath.Join(home, ".kiro", "sessions", "cli", "locked.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"id":"locked","messages":[{"role":"user","content":"hi"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cached := ScanAll([]envscan.Environment{env})
	if len(cached) != 1 {
		t.Fatalf("fixture not discovered: %+v", cached)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	report := ScanAllWithCacheReport([]envscan.Environment{env}, cached)
	if len(report.Sessions) != 1 || report.Sessions[0].Key != cached[0].Key {
		t.Fatalf("locked source lost cached session: %+v", report.Sessions)
	}
}
