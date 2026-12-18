//go:build windows

package winfs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func checkDeletePath(p string) (string, error) {
	clean := NormalizeDOSPath(p)
	if !filepath.IsAbs(clean) || IsProtectedSystemPath(clean, false) {
		return "", ErrProtectedPath
	}
	if link, err := HasLinkAncestor(clean); err != nil {
		return "", err
	} else if link {
		return "", ErrReparsePointRejected
	}
	return clean, nil
}

func identityFromHandle(h windows.Handle) (PathIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return PathIdentity{}, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return PathIdentity{}, ErrReparsePointRejected
	}
	final, err := FinalPathFromHandle(h)
	if err != nil {
		return PathIdentity{}, err
	}
	if !filepath.IsAbs(final) || IsProtectedSystemPath(final, false) {
		return PathIdentity{}, ErrProtectedPath
	}
	if info.FileIndexHigh == 0 && info.FileIndexLow == 0 {
		return PathIdentity{}, ErrTargetIdentityChanged
	}
	return PathIdentity{Valid: true, IsDir: info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
		VolumeSerial: info.VolumeSerialNumber, FileIndexHi: info.FileIndexHigh, FileIndexLo: info.FileIndexLow, FinalPath: final}, nil
}

func openPathForIdentity(clean string, share uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(toExtendedWinPath(clean))
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

func CapturePathIdentity(path string) (PathIdentity, error) {
	clean, err := checkDeletePath(path)
	if err != nil {
		return PathIdentity{}, err
	}
	h, err := openPathForIdentity(clean, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return PathIdentity{}, err
	}
	defer windows.CloseHandle(h)
	return identityFromHandle(h)
}

func VerifyPathIdentity(path string, expected PathIdentity) error {
	cur, err := CapturePathIdentity(path)
	if err != nil {
		return err
	}
	if !expected.Matches(cur) {
		return ErrTargetIdentityChanged
	}
	return nil
}

// PendingDelete 固定父目录和目标对象。整批准备、隔离完成且复检通过后，才允许逐项清理。
type PendingDelete struct {
	parent, target    windows.Handle
	original, current string
	dir               bool
	purging           bool
}

func (p *PendingDelete) Path() string { return p.current }

func (p *PendingDelete) Close() {
	if p.target != 0 {
		windows.CloseHandle(p.target)
		p.target = 0
	}
	if p.parent != 0 {
		windows.CloseHandle(p.parent)
		p.parent = 0
	}
}

func fileOpError(op, path string, err error) error {
	if err == nil {
		return nil
	}
	if st, ok := err.(windows.NTStatus); ok {
		err = st.Errno()
	}
	return &os.PathError{Op: op, Path: path, Err: err}
}

// 只解析父句柄下的一个名称，保持已打开目录不可被替换。重解析子项只操作链接本身。
func openDeleteChild(parent windows.Handle, name string, dir bool) (windows.Handle, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "\\/:\x00") {
		return 0, ErrPathOutsideRoot
	}
	us, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	attr := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: us}
	attr.Length = uint32(unsafe.Sizeof(attr))
	access := uint32(windows.SYNCHRONIZE | windows.DELETE | windows.FILE_READ_ATTRIBUTES)
	if dir {
		access |= windows.FILE_LIST_DIRECTORY
	}
	var h windows.Handle
	err = windows.NtCreateFile(&h, access, &attr, &windows.IO_STATUS_BLOCK{}, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return h, err
}

func PreparePermanentDelete(ctx context.Context, targetPath string, expected PathIdentity) (*PendingDelete, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	clean, err := checkDeletePath(targetPath)
	if err != nil {
		return nil, err
	}
	if !expected.Valid {
		return nil, ErrTargetIdentityChanged
	}
	parent, err := openPathForIdentity(filepath.Dir(clean), windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		return nil, fileOpError("open", filepath.Dir(clean), err)
	}
	p := &PendingDelete{parent: parent, original: clean, current: clean, dir: expected.IsDir}
	var inf windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(parent, &inf); err == nil && inf.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		err = ErrReparsePointRejected
	}
	if err == nil {
		p.target, err = openDeleteChild(parent, filepath.Base(clean), expected.IsDir)
	}
	if err != nil {
		p.Close()
		return nil, fileOpError("delete_probe", clean, err)
	}
	actual, err := identityFromHandle(p.target)
	if err == nil && (!expected.Matches(actual) || !strings.EqualFold(actual.FinalPath, expected.FinalPath)) {
		err = ErrTargetIdentityChanged
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	if err = p.Check(ctx); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// 不允许覆盖并发创建的同名项，回滚也遵守同一规则。
func (p *PendingDelete) rename(name string) error {
	var info struct {
		Replace uint32
		Parent  windows.Handle
		Length  uint32
		Name    [260]uint16
	}
	dst, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	if len(dst) > len(info.Name) {
		return windows.ERROR_FILENAME_EXCED_RANGE
	}
	info.Parent = p.parent
	info.Length = uint32(2 * (len(dst) - 1))
	copy(info.Name[:], dst)
	err = windows.NtSetInformationFile(p.target, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), windows.FileRenameInformation)
	if err != nil {
		return fileOpError("rename", p.current, err)
	}
	p.current = filepath.Join(filepath.Dir(p.original), name)
	return nil
}

func (p *PendingDelete) Stage() error {
	if p.current != p.original || p.target == 0 {
		return ErrTargetIdentityChanged
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	return p.rename(".agentdeck_del_" + hex.EncodeToString(nonce[:]))
}

func (p *PendingDelete) Rollback() error {
	if p.current == p.original {
		return nil
	}
	if p.purging {
		return ErrTargetIdentityChanged
	}
	return p.rename(filepath.Base(p.original))
}

func (p *PendingDelete) Check(ctx context.Context) error {
	if p.target == 0 {
		return ErrTargetIdentityChanged
	}
	if !p.dir {
		return ctx.Err()
	}
	return visitDeletionTree(ctx, p.target, p.current, false)
}

func (p *PendingDelete) Purge(ctx context.Context) error {
	if p.current == p.original || p.target == 0 || p.purging {
		return ErrTargetIdentityChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.purging = true
	if p.dir {
		if err := visitDeletionTree(ctx, p.target, p.current, true); err != nil {
			return err
		}
	}
	return disposeEntry(p.target, p.current)
}

func disposeEntry(h windows.Handle, name string) error {
	flags := uint32(fileDispDelete | fileDispPosixSemantics | fileDispIgnoreReadonlyAttribute)
	err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), 4)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		del := byte(1)
		err = windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &del, 1)
	}
	return fileOpError("remove", name, err)
}

func visitDeletionTree(ctx context.Context, parent windows.Handle, dir string, purge bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var dup windows.Handle
	proc := windows.CurrentProcess()
	if err := windows.DuplicateHandle(proc, parent, proc, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return err
	}
	f := os.NewFile(uintptr(dup), dir)
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := ent.Name()
		child := filepath.Join(dir, name)
		h, err := openDeleteChild(parent, name, ent.IsDir())
		if err != nil {
			return fileOpError("delete_probe", child, err)
		}
		var info windows.ByHandleFileInformation
		err = windows.GetFileInformationByHandle(h, &info)
		if err == nil && info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 &&
			info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
			if !ent.IsDir() {
				err = ErrTargetIdentityChanged
			} else {
				err = visitDeletionTree(ctx, h, child, purge)
			}
		}
		if err == nil && purge {
			err = disposeEntry(h, child)
		}
		windows.CloseHandle(h)
		if err != nil {
			return err
		}
	}
	return nil
}

func DeleteDirectoryAtomicPermanent(ctx context.Context, path string, expected PathIdentity, guard ProtectedPathChecker) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !expected.Valid {
		return ErrTargetIdentityChanged
	}
	if guard != nil && (guard(path) || guard(expected.FinalPath)) {
		return ErrProtectedPath
	}
	p, err := PreparePermanentDelete(ctx, path, expected)
	if err != nil {
		return err
	}
	defer p.Close()
	if err = p.Stage(); err != nil {
		return err
	}
	if err = p.Check(ctx); err != nil {
		if restore := p.Rollback(); restore != nil {
			return fmt.Errorf("%s: %w", p.Path(), errors.Join(err, restore))
		}
		return err
	}
	if err = p.Purge(ctx); err != nil {
		return fmt.Errorf("%s: %w", p.Path(), err)
	}
	return nil
}

func toExtendedWinPath(clean string) string {
	if strings.HasPrefix(clean, "\\\\?\\") || len(clean) < 240 {
		return clean
	}
	if strings.HasPrefix(clean, "\\\\") {
		return "\\\\?\\UNC\\" + strings.TrimPrefix(clean, "\\\\")
	}
	return "\\\\?\\" + clean
}
