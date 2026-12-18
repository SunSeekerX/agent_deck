package compare

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const backupFolder = ".agentdeck_compare_backups"

func reservedEntry(name string) bool {
	return strings.EqualFold(name, backupFolder) || strings.HasPrefix(name, ".adcmp_stage_")
}

func checkRelative(rel string) error {
	if rel == "" || strings.ContainsAny(rel, "\x00\r\n\\:") || !fs.ValidPath(rel) || rel == "." || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return fmt.Errorf("unsafe comparison path %q", rel)
	}
	for _, s := range strings.Split(rel, "/") {
		if reservedEntry(s) || strings.TrimRight(s, " .") != s || strings.TrimSpace(s) != s {
			return fmt.Errorf("ambiguous or reserved path %q", rel)
		}
	}
	return nil
}

func backupName() string {
	var b [10]byte
	rand.Read(b[:])
	return time.Now().UTC().Format("20060102_150405.000000000") + "_" + hex.EncodeToString(b[:])
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(buf)
}

func readComplete(ctx context.Context, r io.Reader, maxBytes int64) ([]byte, error) {
	var rd io.Reader = contextReader{ctx, r}
	if maxBytes > 0 {
		rd = io.LimitReader(rd, maxBytes+1)
	}
	data, err := io.ReadAll(rd)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("input exceeds %d bytes", maxBytes)
	}
	return data, ctx.Err()
}

func (v *LocalVFS) localRoot(rel string, create bool) (*os.Root, string, error) {
	if v.root == "" {
		return nil, "", errors.New("empty local root path")
	}
	if err := checkRelative(rel); err != nil {
		return nil, "", err
	}
	if create {
		if err := os.MkdirAll(v.root, 0755); err != nil {
			return nil, "", err
		}
	}
	rt, err := os.OpenRoot(v.root)
	if err != nil {
		return nil, "", err
	}
	name := filepath.FromSlash(rel)
	if err := checkComponents(rt, name); err != nil {
		rt.Close()
		return nil, "", err
	}
	return rt, name, nil
}

func checkComponents(rt *os.Root, name string) error {
	cur := ""
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		cur = filepath.Join(cur, part)
		info, err := rt.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return fmt.Errorf("refusing link or special path: %s", cur)
		}
	}
	return nil
}

func (v *LocalVFS) backupRoot() string {
	if v.fileRoot {
		return v.root
	}
	return filepath.Dir(v.root)
}
func (v *LocalVFS) backupRel(name string) string {
	prefix := filepath.Base(v.root)
	if v.fileRoot || !filepath.IsLocal(prefix) || prefix == "." {
		prefix = "files"
	}
	return filepath.Join(backupFolder, prefix, backupName(), name)
}

// Backups are independent copies. No source is unlinked if staging, syncing or promotion fails.
func (v *LocalVFS) backupExisting(ctx context.Context, rt *os.Root, name string, existing os.FileInfo) error {
	if !existing.Mode().IsRegular() || existing.Mode().Perm()&0222 == 0 {
		return fmt.Errorf("target is not a writable regular file: %s", name)
	}
	src, err := rt.Open(name)
	if err != nil {
		return err
	}
	defer src.Close()
	dstRoot, err := os.OpenRoot(v.backupRoot())
	if err != nil {
		return err
	}
	defer dstRoot.Close()
	backup := v.backupRel(name)
	if err := checkComponents(dstRoot, backup); err != nil {
		return err
	}
	if err := dstRoot.MkdirAll(filepath.Dir(backup), 0700); err != nil {
		return err
	}
	out, err := dstRoot.OpenFile(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, contextReader{ctx, src})
	if err == nil && n != existing.Size() {
		err = fmt.Errorf("file changed during backup: %s", name)
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = dstRoot.Remove(backup)
		return err
	}
	return dstRoot.Chtimes(backup, existing.ModTime(), existing.ModTime())
}

func (v *LocalVFS) Write(ctx context.Context, rel string, r io.Reader, perm fs.FileMode, mt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rt, name, err := v.localRoot(rel, true)
	if err != nil {
		return err
	}
	defer rt.Close()
	if err := rt.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return err
	}
	old, err := rt.Lstat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if old != nil && (!old.Mode().IsRegular() || old.Mode().Perm()&0222 == 0) {
		return fmt.Errorf("not a writable file: %s", name)
	}
	if old != nil && v.newOnly {
		return fmt.Errorf("%w: %s", os.ErrExist, name)
	}
	tmp := filepath.Join(filepath.Dir(name), ".adcmp_stage_"+backupName())
	f, err := rt.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = rt.Remove(tmp) }()
	if _, err := io.Copy(f, contextReader{ctx, r}); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0644
	}
	if old != nil {
		perm = old.Mode().Perm()
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if !mt.IsZero() {
		if err = rt.Chtimes(tmp, mt, mt); err != nil {
			return err
		}
	}
	if err = rt.Chmod(tmp, perm.Perm()); err != nil {
		return err
	}
	if old != nil {
		if err = v.backupExisting(ctx, rt, name, old); err != nil {
			return fmt.Errorf("backup %s: %w", name, err)
		}
		current, e := rt.Lstat(name)
		if e != nil || !os.SameFile(old, current) || old.Size() != current.Size() || !old.ModTime().Equal(current.ModTime()) {
			return fmt.Errorf("target changed: %s", name)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if old == nil {
		return renameNew(rt, tmp, name)
	}
	return rt.Rename(tmp, name)
}

// SaveLocalFile protects existing user files including reports, documents and archives.
func SaveLocalFile(ctx context.Context, target string, r io.Reader, newOnly bool) error {
	if strings.TrimSpace(target) == "" || strings.Contains(target, "://") {
		return errors.New("expected a local file path")
	}
	v := NewLocalVFS(filepath.Dir(target))
	v.fileRoot = true
	v.newOnly = newOnly
	return v.Write(ctx, filepath.Base(target), r, 0644, time.Time{})
}

func (v *LocalVFS) Remove(ctx context.Context, rel string, useBin bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rt, name, err := v.localRoot(rel, false)
	if err != nil {
		return err
	}
	defer rt.Close()
	st, err := rt.Lstat(name)
	if err != nil {
		return err
	}
	if st.IsDir() {
		d, e := rt.Open(name)
		if e != nil {
			return e
		}
		entries, e := d.ReadDir(1)
		d.Close()
		if len(entries) > 0 {
			return ErrNotEmpty
		}
		if e != nil && !errors.Is(e, io.EOF) {
			return e
		}
		backup, err := os.OpenRoot(v.backupRoot())
		if err != nil {
			return err
		}
		defer backup.Close()
		key := v.backupRel(name)
		if err := checkComponents(backup, key); err != nil {
			return err
		}
		if err := backup.MkdirAll(key, 0700); err != nil {
			return err
		}
		if err := backup.Chtimes(key, st.ModTime(), st.ModTime()); err != nil {
			return err
		}
		current, err := rt.Lstat(name)
		if err != nil || !os.SameFile(st, current) {
			return fmt.Errorf("directory changed: %s", name)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return rt.Remove(name)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("refusing special file: %s", name)
	}
	if useBin {
		if err := moveLocalToRecycleBin(filepath.Join(v.root, name)); err == nil {
			return nil
		}
	}
	if err := v.backupExisting(ctx, rt, name, st); err != nil {
		return err
	}
	cur, err := rt.Lstat(name)
	if err != nil || !os.SameFile(st, cur) || st.Size() != cur.Size() || !st.ModTime().Equal(cur.ModTime()) {
		return fmt.Errorf("source changed: %s", name)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return rt.Remove(name)
}

func (v *LocalVFS) MkdirAll(ctx context.Context, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rt, name, err := v.localRoot(rel, true)
	if err != nil {
		return err
	}
	defer rt.Close()
	return rt.MkdirAll(name, 0755)
}

func (v *LocalVFS) Rename(ctx context.Context, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rt, src, err := v.localRoot(from, false)
	if err != nil {
		return err
	}
	defer rt.Close()
	if err := checkRelative(to); err != nil {
		return err
	}
	dst := filepath.FromSlash(to)
	if err := checkComponents(rt, dst); err != nil {
		return err
	}
	if err := rt.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	if _, err = rt.Lstat(dst); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return renameNew(rt, src, dst)
}

func (v *LocalVFS) Chtimes(ctx context.Context, rel string, mt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rt, name, err := v.localRoot(rel, false)
	if err != nil {
		return err
	}
	defer rt.Close()
	return rt.Chtimes(name, mt, mt)
}

func safeArchiveName(raw string) (string, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(raw, "./"), "/")
	if name == "" || name == "." {
		return "", nil
	}
	if name != path.Clean(name) {
		return "", fmt.Errorf("invalid archive path: %q", raw)
	}
	return name, checkRelative(name)
}
