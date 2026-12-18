//go:build windows

package assistant

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"agent_deck/internal/kit/winfs"
	"golang.org/x/sys/windows"
)

func localSelection(p string) bool {
	if !filepath.IsAbs(p) || len(filepath.VolumeName(p)) != 2 || strings.ContainsAny(p[2:], ":\x00") {
		return false
	}
	volume, err := windows.UTF16PtrFromString(p[:2] + "\\")
	if err != nil || windows.GetDriveType(volume) == windows.DRIVE_REMOTE {
		return false
	}
	return filepath.Clean(p) == strings.TrimRight(filepath.FromSlash(p), "\\") || len(p) == 3
}

func openSelectedFolder(path string) (*os.File, error) {
	if !localSelection(path) {
		return nil, ErrScope
	}
	return openPinned(nil, filepath.Clean(path), true, false, false)
}

func openGroup(parent *os.File, name string, create bool) (*os.File, error) {
	return openPinned(parent, name, true, create, false)
}

func openSource(parent *os.File, name string, move bool) (*os.File, error) {
	return openPinned(parent, name, false, false, move)
}

// Anchor every child by handle. Disallow junctions in the selected path,
// alternate streams, short-name aliases and hidden or multiply linked files.
func openPinned(parent *os.File, name string, directory, create, move bool) (*os.File, error) {
	path, ntName := name, name
	attrs := windows.OBJECT_ATTRIBUTES{
		Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
	}
	if parent == nil {
		// Resolve the DOS drive itself once. All path components below it
		// are relative opens with OBJ_DONT_REPARSE.
		root, err := windows.UTF16PtrFromString(name[:3])
		if err != nil {
			return nil, ErrScope
		}
		drive, err := windows.CreateFile(root, windows.FILE_TRAVERSE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return nil, ErrScope
		}
		defer windows.CloseHandle(drive)
		attrs.RootDirectory, ntName = drive, name[3:]
	} else {
		if !eligible(name) {
			return nil, ErrScope
		}
		path, ntName = filepath.Join(parent.Name(), name), name
		attrs.RootDirectory = windows.Handle(parent.Fd())
	}
	obj, err := windows.NewNTUnicodeString(ntName)
	if err != nil {
		return nil, ErrScope
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	attrs.ObjectName = obj
	access := uint32(windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE | windows.FILE_READ_DATA)
	flags := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	disposition := uint32(windows.FILE_OPEN)
	share := uint32(windows.FILE_SHARE_READ)
	if directory {
		flags |= windows.FILE_DIRECTORY_FILE
		share |= windows.FILE_SHARE_WRITE
		if create {
			disposition = windows.FILE_OPEN_IF
		}
	} else {
		flags |= windows.FILE_NON_DIRECTORY_FILE
		if move {
			access |= windows.DELETE
		}
	}
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &attrs, &status, nil, 0, share, disposition, flags, 0, 0)
	runtime.KeepAlive(parent)
	switch err {
	case nil:
	case windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND:
		return nil, os.ErrNotExist
	case windows.STATUS_NOT_A_DIRECTORY, windows.STATUS_FILE_IS_A_DIRECTORY, windows.STATUS_REPARSE_POINT_ENCOUNTERED:
		return nil, ErrScope
	default:
		return nil, ErrFile
	}
	var st windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &st) != nil || st.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_OFFLINE) != 0 ||
		!directory && (st.NumberOfLinks != 1 || st.FileAttributes&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0) {
		windows.CloseHandle(h)
		return nil, ErrScope
	}
	final, err := winfs.FinalPathFromHandle(h)
	if err != nil || !strings.EqualFold(path, final) {
		windows.CloseHandle(h)
		return nil, ErrScope
	}
	return os.NewFile(uintptr(h), path), nil
}

func vacant(dir *os.File, name string) error {
	f, err := openSource(dir, name, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if f != nil {
		f.Close()
	}
	return ErrFile
}

func fileIdentity(f *os.File) (string, error) {
	defer runtime.KeepAlive(f)
	var st windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &st) != nil {
		return "", ErrFile
	}
	return fmt.Sprintf("%08x%08x%08x%08x%08x", st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow, st.CreationTime.HighDateTime, st.CreationTime.LowDateTime), nil
}

// FILE_RENAME_INFORMATION with ReplaceIfExists=0. Only a single base name is
// passed to the kernel. The destination directory and source retain their
// handles through preflight, commit and any reverse-order rollback.
func moveNoReplace(f, _, dest *os.File, name string) error {
	var info struct {
		ReplaceIfExists uint32
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [256]uint16
	}
	u, err := windows.UTF16FromString(name)
	if err != nil || len(u) > len(info.FileName) || !eligible(name) {
		return ErrScope
	}
	info.RootDirectory = windows.Handle(dest.Fd())
	info.FileNameLength = uint32(2 * (len(u) - 1))
	copy(info.FileName[:], u)
	var status windows.IO_STATUS_BLOCK
	err = windows.NtSetInformationFile(windows.Handle(f.Fd()), &status, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), windows.FileRenameInformation)
	runtime.KeepAlive(f)
	runtime.KeepAlive(dest)
	if err != nil {
		return ErrFile
	}
	return nil
}
