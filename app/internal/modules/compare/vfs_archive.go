package compare

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// ArchiveVFS exposes .zip/.jar/.vsix/.tar/.tar.gz/.tar.zst/.tar.xz/.tar.bz2/.gz/.zst archives as virtual folders.
// ZIP archives additionally support atomic mutation (Write / Remove / Rename / MkdirAll) by rebuilding the archive safely.
type ArchiveVFS struct {
	temp     bool
	display  string
	mu       sync.RWMutex
	filePath string
	format   string // zip | tar | tar.gz | tar.zst | tar.xz | tar.bz2 | gz | zst
	entries  map[string]*archiveEntry
	zipRC    *zip.ReadCloser
	zipInfo  os.FileInfo
	ctx      context.Context
	spool    *os.File
	size     int64
	extra    io.Closer
}

type archiveEntry struct {
	meta   VFSEntry
	offset int64
	open   func() (io.ReadCloser, error)
}

// OpenArchiveVFS opens an archive file and indexes its entries into memory for instant virtual-folder comparison.
func OpenArchiveVFS(filePath string) (*ArchiveVFS, error) {
	return openArchive(context.Background(), filePath)
}
func openArchive(ctx context.Context, filePath string) (*ArchiveVFS, error) {
	cleaned := filepath.Clean(strings.TrimSpace(filePath))
	if cleaned == "" {
		return nil, errors.New("empty archive path")
	}
	low := strings.ToLower(cleaned)
	a := &ArchiveVFS{
		ctx: ctx, filePath: cleaned,
		entries: map[string]*archiveEntry{},
	}
	ok := false
	defer func() {
		if !ok {
			_ = a.Close()
		}
	}()
	switch {
	case strings.HasSuffix(low, ".7z"), strings.HasSuffix(low, ".rar"):
		if err := a.loadPacked(low); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".zip"), strings.HasSuffix(low, ".jar"), strings.HasSuffix(low, ".war"),
		strings.HasSuffix(low, ".ear"), strings.HasSuffix(low, ".whl"), strings.HasSuffix(low, ".nupkg"),
		strings.HasSuffix(low, ".vsix"), strings.HasSuffix(low, ".apk"):
		a.format = "zip"
		if err := a.loadZip(); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"):
		a.format = "tar.gz"
		if err := a.loadTarCompressed("gz"); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".tar.zst"), strings.HasSuffix(low, ".tzst"):
		a.format = "tar.zst"
		if err := a.loadTarCompressed("zst"); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".tar.xz"), strings.HasSuffix(low, ".txz"):
		a.format = "tar.xz"
		if err := a.loadTarCompressed("xz"); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".tar.bz2"), strings.HasSuffix(low, ".tbz2"):
		a.format = "tar.bz2"
		if err := a.loadTarCompressed("bz2"); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".tar"):
		a.format = "tar"
		if err := a.loadTarCompressed(""); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".gz"):
		a.format = "gz"
		if err := a.loadSingleCompressed("gz"); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".zst"):
		a.format = "zst"
		if err := a.loadSingleCompressed("zst"); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported archive format: %s", filepath.Base(cleaned))
	}
	ok = true
	return a, nil
}

func (a *ArchiveVFS) loadZip() error {
	info, err := os.Lstat(a.filePath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("regular ZIP file required")
	}
	rc, err := zip.OpenReader(a.filePath)
	if err != nil {
		return err
	}
	a.zipRC = rc
	a.zipInfo = info
	a.entries = map[string]*archiveEntry{}
	for _, f := range rc.File {
		rel, err := safeArchiveName(f.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		if old, ok := a.entries[rel]; ok && (!old.meta.IsDir || !f.FileInfo().IsDir()) {
			return fmt.Errorf("duplicate archive entry: %s", rel)
		}
		isDir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/")
		a.ensureArchiveParents(rel, f.Modified)
		a.entries[rel] = &archiveEntry{
			meta: VFSEntry{
				RelPath: rel,
				Name:    path.Base(rel),
				IsDir:   isDir,
				Size:    int64(f.UncompressedSize64),
				ModTime: f.Modified,
				Mode:    f.Mode(), IsSymlink: f.Mode()&fs.ModeSymlink != 0,
				CRC32:  f.CRC32,
				HasCRC: !isDir,
			},
		}
	}
	return nil
}

func (a *ArchiveVFS) loadTarCompressed(comp string) error {
	f, err := os.Open(a.filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	var r io.Reader = f
	var closers []io.Closer
	defer func() {
		for i := len(closers) - 1; i >= 0; i-- {
			_ = closers[i].Close()
		}
	}()

	switch comp {
	case "gz":
		gr, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		closers = append(closers, gr)
		r = gr
	case "zst":
		zr, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer zr.Close()
		r = zr
	case "xz":
		xr, err := xz.NewReader(f)
		if err != nil {
			return err
		}
		r = xr
	case "bz2":
		r = bzip2.NewReader(f)
	}

	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		rel, err := safeArchiveName(hdr.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		isDir := hdr.Typeflag == tar.TypeDir
		a.ensureArchiveParents(rel, hdr.ModTime)
		if old, ok := a.entries[rel]; ok && (!old.meta.IsDir || !isDir) {
			return fmt.Errorf("duplicate archive entry: %s", rel)
		}
		offset := a.size
		if !isDir {
			n, err := a.spoolEntry(tr)
			if err != nil {
				return err
			}
			if n != hdr.Size {
				return io.ErrUnexpectedEOF
			}
		}
		a.entries[rel] = &archiveEntry{
			meta: VFSEntry{
				RelPath:   rel,
				Name:      path.Base(rel),
				IsDir:     isDir,
				IsSymlink: hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink,
				Size:      hdr.Size,
				ModTime:   hdr.ModTime,
				Mode:      fs.FileMode(hdr.Mode),
			},
			offset: offset,
		}
	}
	return nil
}

func (a *ArchiveVFS) loadSingleCompressed(comp string) error {
	f, err := os.Open(a.filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	st, _ := f.Stat()
	var data io.Reader
	var modTime time.Time
	if st != nil {
		modTime = st.ModTime()
	}
	innerName := strings.TrimSuffix(filepath.Base(a.filePath), "."+comp)
	if innerName == "" {
		innerName = "content"
	}

	switch comp {
	case "gz":
		gr, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gr.Close()
		if gr.Name != "" {
			innerName = path.Base(strings.ReplaceAll(gr.Name, `\`, "/"))
		}
		if !gr.ModTime.IsZero() {
			modTime = gr.ModTime
		}
		data = gr
		if err != nil {
			return err
		}
	case "zst":
		zr, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer zr.Close()
		data = zr
		if err != nil {
			return err
		}
	}
	if err = checkRelative(innerName); err != nil {
		return err
	}
	n, err := a.spoolEntry(data)
	if err != nil {
		return err
	}
	a.entries[innerName] = &archiveEntry{
		meta: VFSEntry{
			RelPath: innerName,
			Name:    innerName,
			Size:    n,
			ModTime: modTime,
			Mode:    0o644,
		},
		offset: 0,
	}
	return nil
}

func (a *ArchiveVFS) ensureArchiveParents(rel string, modTime time.Time) {
	dir := path.Dir(rel)
	for dir != "" && dir != "." && dir != "/" {
		if _, ok := a.entries[dir]; !ok {
			a.entries[dir] = &archiveEntry{
				meta: VFSEntry{
					RelPath: dir,
					Name:    path.Base(dir),
					IsDir:   true,
					ModTime: modTime,
					Mode:    fs.ModeDir | 0o755,
				},
			}
		}
		dir = path.Dir(dir)
	}
}

func (a *ArchiveVFS) Kind() EndpointKind { return EndpointArchive }
func (a *ArchiveVFS) RootLabel() string  { return firstNonEmptyStr(a.display, a.filePath) }
func (a *ArchiveVFS) ReadOnly() bool     { return a.temp || a.format != "zip" }

func (a *ArchiveVFS) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.temp {
		defer os.Remove(a.filePath)
	}
	if a.extra != nil {
		_ = a.extra.Close()
		a.extra = nil
	}
	if a.spool != nil {
		_ = a.spool.Close()
		_ = os.Remove(a.spool.Name())
		a.spool = nil
	}
	if a.zipRC != nil {
		err := a.zipRC.Close()
		a.zipRC = nil
		return err
	}
	return nil
}

func (a *ArchiveVFS) Walk(ctx context.Context, filter *CompiledFilter, _ bool, fn func(VFSEntry) error) error {
	a.mu.RLock()
	keys := make([]string, 0, len(a.entries))
	for k := range a.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	list := make([]VFSEntry, 0, len(keys))
	for _, k := range keys {
		list = append(list, a.entries[k].meta)
	}
	a.mu.RUnlock()

	excludedDirs := map[string]bool{}
	for _, e := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		if hasExcludedAncestor(e.RelPath, excludedDirs) {
			continue
		}
		if e.IsDir {
			if filter != nil && !filter.MatchDir(e.RelPath, e.Hidden, e.System) {
				excludedDirs[e.RelPath] = true
				continue
			}
		} else {
			if filter != nil && !filter.MatchFile(e.RelPath, e.Size, e.ModTime, e.Hidden, e.System) {
				continue
			}
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

func (a *ArchiveVFS) Stat(_ context.Context, relPath string) (VFSEntry, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	e, ok := a.entries[normalizeRel(relPath)]
	if !ok {
		return VFSEntry{}, os.ErrNotExist
	}
	return e.meta, nil
}

func (a *ArchiveVFS) Open(_ context.Context, relPath string) (io.ReadCloser, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	rel := normalizeRel(relPath)
	e, ok := a.entries[rel]
	if !ok {
		return nil, os.ErrNotExist
	}
	if e.meta.IsDir || e.meta.IsSymlink {
		return nil, errors.New("not a regular archive member")
	}
	if a.format == "zip" && a.zipRC != nil {
		for _, f := range a.zipRC.File {
			if normalizeRel(f.Name) == rel {
				return f.Open()
			}
		}
		return nil, os.ErrNotExist
	}
	if e.open != nil {
		return e.open()
	}
	if a.spool == nil || e.meta.IsDir || e.meta.IsSymlink {
		return nil, errors.New("archive member unavailable")
	}
	return io.NopCloser(io.NewSectionReader(a.spool, e.offset, e.meta.Size)), nil
}

func (a *ArchiveVFS) ReadAll(ctx context.Context, relPath string, maxBytes int64) ([]byte, error) {
	rc, err := a.Open(ctx, relPath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return readComplete(ctx, rc, maxBytes)
}

// Write mutates a ZIP archive atomically by staging into a sibling temp ZIP and replacing the target.
func (a *ArchiveVFS) Write(ctx context.Context, relPath string, r io.Reader, perm fs.FileMode, modTime time.Time) error {
	if err := checkRelative(relPath); err != nil {
		return err
	}
	if a.ReadOnly() {
		return fmt.Errorf("archive format %s is read-only", a.format)
	}
	rel := normalizeRel(relPath)
	return a.rewriteZip(ctx, func(zw *zip.Writer, existing []*zip.File) error {
		for _, f := range existing {
			if normalizeRel(f.Name) == rel {
				continue
			}
			if err := copyZipEntry(zw, f); err != nil {
				return err
			}
		}
		hdr := &zip.FileHeader{
			Name:     rel,
			Method:   zip.Deflate,
			Modified: modTime,
		}
		if hdr.Modified.IsZero() {
			hdr.Modified = time.Now()
		}
		if perm != 0 {
			hdr.SetMode(perm)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, contextReader{ctx, r})
		return err
	})
}

func (a *ArchiveVFS) MkdirAll(ctx context.Context, relPath string) error {
	if err := checkRelative(relPath); err != nil {
		return err
	}
	if a.ReadOnly() {
		return fmt.Errorf("archive format %s is read-only", a.format)
	}
	rel := normalizeRel(relPath)
	if rel == "" {
		return nil
	}
	return a.rewriteZip(ctx, func(zw *zip.Writer, existing []*zip.File) error {
		exists := false
		for _, f := range existing {
			if normalizeRel(f.Name) == rel {
				exists = true
			}
			if err := copyZipEntry(zw, f); err != nil {
				return err
			}
		}
		if !exists {
			hdr := &zip.FileHeader{Name: rel + "/", Modified: time.Now()}
			hdr.SetMode(fs.ModeDir | 0o755)
			_, err := zw.CreateHeader(hdr)
			return err
		}
		return nil
	})
}

func (a *ArchiveVFS) Remove(ctx context.Context, relPath string, _ bool) error {
	if err := checkRelative(relPath); err != nil {
		return err
	}
	if a.ReadOnly() {
		return fmt.Errorf("archive format %s is read-only", a.format)
	}
	rel := normalizeRel(relPath)
	prefix := rel + "/"
	return a.rewriteZip(ctx, func(zw *zip.Writer, existing []*zip.File) error {
		for _, f := range existing {
			n := normalizeRel(f.Name)
			if strings.HasPrefix(n, prefix) {
				return ErrNotEmpty
			}
			if n == rel {
				continue
			}
			if err := copyZipEntry(zw, f); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *ArchiveVFS) Rename(ctx context.Context, oldRel, newRel string) error {
	if err := checkRelative(oldRel); err != nil {
		return err
	}
	if err := checkRelative(newRel); err != nil {
		return err
	}
	if a.ReadOnly() {
		return fmt.Errorf("archive format %s is read-only", a.format)
	}
	oldN := normalizeRel(oldRel)
	newN := normalizeRel(newRel)
	return a.rewriteZip(ctx, func(zw *zip.Writer, existing []*zip.File) error {
		for _, f := range existing {
			n := normalizeRel(f.Name)
			if n == newN {
				return os.ErrExist
			}
			if n == oldN || strings.HasPrefix(n, oldN+"/") {
				hdr := f.FileHeader
				hdr.Name = newN + strings.TrimPrefix(n, oldN)
				if strings.HasSuffix(f.Name, "/") {
					hdr.Name += "/"
				}
				rc, err := f.Open()
				if err != nil {
					return err
				}
				w, err := zw.CreateHeader(&hdr)
				if err != nil {
					_ = rc.Close()
					return err
				}
				_, err = io.Copy(w, rc)
				_ = rc.Close()
				if err != nil {
					return err
				}
				continue
			}
			if err := copyZipEntry(zw, f); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *ArchiveVFS) Chtimes(ctx context.Context, relPath string, modTime time.Time) error {
	if err := checkRelative(relPath); err != nil {
		return err
	}
	if a.ReadOnly() {
		return fmt.Errorf("archive format %s is read-only", a.format)
	}
	rel := normalizeRel(relPath)
	return a.rewriteZip(ctx, func(zw *zip.Writer, existing []*zip.File) error {
		for _, f := range existing {
			if normalizeRel(f.Name) == rel {
				hdr := f.FileHeader
				hdr.Modified = modTime
				rc, err := f.Open()
				if err != nil {
					return err
				}
				w, err := zw.CreateHeader(&hdr)
				if err != nil {
					_ = rc.Close()
					return err
				}
				_, err = io.Copy(w, rc)
				_ = rc.Close()
				if err != nil {
					return err
				}
				continue
			}
			if err := copyZipEntry(zw, f); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *ArchiveVFS) rewriteZip(ctx context.Context, writeFn func(zw *zip.Writer, existing []*zip.File) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.zipRC == nil {
		return errors.New("zip reader closed")
	}
	checkCurrent := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		now, err := os.Lstat(a.filePath)
		if err != nil {
			return err
		}
		if a.zipInfo == nil || !os.SameFile(a.zipInfo, now) || now.Size() != a.zipInfo.Size() || !now.ModTime().Equal(a.zipInfo.ModTime()) {
			return errors.New("archive changed, compare again")
		}
		return nil
	}
	if err := checkCurrent(); err != nil {
		return err
	}
	dir := filepath.Dir(a.filePath)
	tmp, err := os.CreateTemp(dir, ".adcmp_stage_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	zw := zip.NewWriter(tmp)
	if err := zw.SetComment(a.zipRC.Comment); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := writeFn(zw, a.zipRC.File); err != nil {
		_ = zw.Close()
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := zw.Close(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	// Close old handle before replacing on Windows.
	defer os.Remove(tmpPath)
	if err := checkCurrent(); err != nil {
		return err
	}
	_ = a.zipRC.Close()
	a.zipRC = nil
	src, err := os.Open(tmpPath)
	if err == nil {
		err = SaveLocalFile(ctx, a.filePath, src, false)
		_ = src.Close()
	}
	reloadErr := a.loadZip()
	return errors.Join(err, reloadErr)
}

func copyZipEntry(zw *zip.Writer, f *zip.File) error {
	return zw.Copy(f)
}

func (a *ArchiveVFS) spoolEntry(r io.Reader) (int64, error) {
	if a.spool == nil {
		f, err := os.CreateTemp("", "adcmp_archive_*")
		if err != nil {
			return 0, err
		}
		a.spool = f
	}
	const maxSpool int64 = 16 << 30
	n, err := io.Copy(a.spool, io.LimitReader(contextReader{a.ctx, r}, maxSpool-a.size+1))
	a.size += n
	if a.size > maxSpool {
		return 0, errors.New("archive expands beyond safety limit")
	}
	return n, err
}

func (a *ArchiveVFS) loadPacked(low string) error {
	f, err := os.Open(a.filePath)
	if err != nil {
		return err
	}
	a.extra = f
	add := func(name string, dir bool, mt time.Time, mode fs.FileMode, size int64, open func() (io.ReadCloser, error), offset int64) error {
		rel, err := safeArchiveName(name)
		if err != nil || rel == "" {
			return err
		}
		if old, ok := a.entries[rel]; ok && (!dir || !old.meta.IsDir) {
			return fmt.Errorf("duplicate archive entry: %s", rel)
		}
		a.ensureArchiveParents(rel, mt)
		a.entries[rel] = &archiveEntry{meta: VFSEntry{RelPath: rel, Name: path.Base(rel), IsDir: dir, Size: size, Mode: mode, ModTime: mt, IsSymlink: mode&fs.ModeSymlink != 0}, open: open, offset: offset}
		return a.ctx.Err()
	}
	if strings.HasSuffix(low, ".7z") {
		a.format = "7z"
		st, err := f.Stat()
		if err != nil {
			return err
		}
		z, err := sevenzip.NewReader(f, st.Size())
		if err != nil {
			return err
		}
		for _, item := range z.File {
			info := item.FileInfo()
			if err = add(item.Name, info.IsDir(), info.ModTime(), info.Mode(), info.Size(), item.Open, 0); err != nil {
				return err
			}
		}
		return nil
	}
	a.format = "rar"
	rr, err := rardecode.NewReader(f)
	if err != nil {
		return err
	}
	for {
		h, err := rr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		offset := a.size
		if h.LinkType != 0 {
			return fmt.Errorf("unsupported archive link %s", h.Name)
		}
		var n int64
		if !h.IsDir {
			n, err = a.spoolEntry(rr)
			if err != nil {
				return err
			}
			if !h.UnKnownSize && n != h.UnPackedSize {
				return io.ErrUnexpectedEOF
			}
		}
		if err = add(h.Name, h.IsDir, h.ModificationTime, h.Mode(), n, nil, offset); err != nil {
			return err
		}
	}
}
