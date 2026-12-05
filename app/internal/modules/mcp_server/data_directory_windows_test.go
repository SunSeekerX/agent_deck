//go:build windows

package mcpserver

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestDataDirectoryIdentityOnCaseSensitiveWindowsDirectory(t *testing.T) {
	parent := t.TempDir()
	name, err := windows.UTF16PtrFromString(parent)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	flags := uint32(1)
	set := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetFileInformationByHandle")
	ok, _, callErr := set.Call(uintptr(h), 23, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags))
	windows.CloseHandle(h)
	if ok == 0 {
		t.Skipf("case sensitive directories unavailable: %v", callErr)
	}
	a, b := filepath.Join(parent, "Data"), filepath.Join(parent, "data")
	if err := os.Mkdir(a, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(b, 0o700); err != nil {
		t.Fatal(err)
	}
	if sameDataDirectory(a, b) {
		t.Fatal("distinct case-sensitive directories matched")
	}
	if !sameDataDirectory(a, filepath.Join(a, ".")) {
		t.Fatal("same directory alias rejected")
	}
}
