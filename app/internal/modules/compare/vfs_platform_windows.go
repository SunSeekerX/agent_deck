//go:build windows

package compare

import (
	"os"
	"path/filepath"

	"strings"
	"syscall"

	"agent_deck/internal/kit/winfs"
)

func detectLocalHiddenSystem(fullPath, baseName string) (hidden, system bool) {
	if strings.HasPrefix(baseName, ".") && baseName != "." && baseName != ".." {
		hidden = true
	}
	ptr, err := syscall.UTF16PtrFromString(fullPath)
	if err != nil {
		return hidden, false
	}
	attrs, err := syscall.GetFileAttributes(ptr)
	if err != nil {
		return hidden, false
	}
	if attrs&syscall.FILE_ATTRIBUTE_HIDDEN != 0 {
		hidden = true
	}
	if attrs&syscall.FILE_ATTRIBUTE_SYSTEM != 0 {
		system = true
	}
	return hidden, system
}

func moveLocalToRecycleBin(fullPath string) error {
	return winfs.MoveToRecycleBin(fullPath)
}

func renameNew(rt *os.Root, src, dst string) error {
	from, err := syscall.UTF16PtrFromString(filepath.Join(rt.Name(), src))
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(filepath.Join(rt.Name(), dst))
	if err != nil {
		return err
	}
	return syscall.MoveFile(from, to)
}
