package codews

import (
	"os"

	"golang.org/x/sys/windows"
)

// Allow an external rename while a sidebar refresh is enumerating this directory.
func openWorkspaceDirectory(dir string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		// Keep Go's extended-length path handling for long paths and shares.
		return os.Open(dir)
	}
	return os.NewFile(uintptr(h), dir), nil
}
