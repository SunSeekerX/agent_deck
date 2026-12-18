package compare

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// VFSEntry is the canonical normalized metadata for a file or directory across all VFS backends.
type VFSEntry struct {
	Container string      `json:"container,omitempty"`
	RelPath   string      `json:"relPath"` // forward-slash relative path from VFS root
	Name      string      `json:"name"`
	IsDir     bool        `json:"isDir"`
	IsSymlink bool        `json:"isSymlink"`
	Size      int64       `json:"size"`
	ModTime   time.Time   `json:"modTime"`
	Mode      fs.FileMode `json:"mode"`
	Hidden    bool        `json:"hidden,omitempty"`
	System    bool        `json:"system,omitempty"`
	ReadOnly  bool        `json:"readOnly,omitempty"`
	CRC32     uint32      `json:"crc32,omitempty"`
	HasCRC    bool        `json:"hasCrc,omitempty"`
	SHA256    string      `json:"sha256,omitempty"`
}

// VFS abstracts local disk, WSL UNC, archives (zip/tar.*), snapshots, SFTP, FTP, WebDAV, and memory roots.
type VFS interface {
	Kind() EndpointKind
	RootLabel() string
	ReadOnly() bool
	Walk(ctx context.Context, filter *CompiledFilter, followSymlinks bool, fn func(VFSEntry) error) error
	Stat(ctx context.Context, relPath string) (VFSEntry, error)
	Open(ctx context.Context, relPath string) (io.ReadCloser, error)
	ReadAll(ctx context.Context, relPath string, maxBytes int64) ([]byte, error)
	Write(ctx context.Context, relPath string, r io.Reader, perm fs.FileMode, modTime time.Time) error
	MkdirAll(ctx context.Context, relPath string) error
	Remove(ctx context.Context, relPath string, useRecycleBin bool) error
	Rename(ctx context.Context, oldRel, newRel string) error
	Chtimes(ctx context.Context, relPath string, modTime time.Time) error
	Close() error
}

// VFSOpenOptions supplies optional transport helpers (e.g. shared SSH pool/store for SFTP endpoints).
type VFSOpenOptions struct {
	SFTPResolver SFTPEndpointResolver
}

// OpenVFS opens a VFS for the specified EndpointSpec.
func OpenVFS(ctx context.Context, spec EndpointSpec, opts VFSOpenOptions) (VFS, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var v VFS
	var err error
	switch spec.Kind {
	case EndpointLocal:
		if strings.TrimSpace(spec.Path) == "" {
			return nil, errors.New("empty local root path")
		}
		v = NewLocalVFS(spec.Path)
	case EndpointArchive:
		v, err = openArchive(ctx, spec.Path)
		if err == nil && spec.SubPath != "" {
			parent := v
			defer parent.Close()
			v, err = openContainedArchive(ctx, parent, spec.SubPath)
		}
	case EndpointSnapshot:
		v, err = OpenSnapshotVFS(spec.Path)
	case EndpointSFTP:
		if opts.SFTPResolver == nil {
			return nil, errors.New("SFTP resolver not configured")
		}
		v, err = OpenSFTPVFS(ctx, spec, opts.SFTPResolver)
	case EndpointFTP:
		v, err = OpenFTPVFS(ctx, spec)
	case EndpointWebDAV:
		v, err = OpenWebDAVVFS(ctx, spec)
	default:
		return nil, fmt.Errorf("unsupported VFS endpoint kind: %s", spec.Kind)
	}
	if err != nil {
		return nil, err
	}
	return v, nil
}

// LocalVFS implements VFS for local Windows, UNC, and WSL paths with atomic file writes.
type LocalVFS struct {
	root              string
	fileRoot, newOnly bool
}

// NewLocalVFS creates a LocalVFS rooted at root.
func NewLocalVFS(root string) *LocalVFS {
	cleaned := strings.TrimSpace(root)
	if cleaned != "" {
		cleaned = filepath.Clean(cleaned)
	}
	return &LocalVFS{root: cleaned}
}

func (v *LocalVFS) Kind() EndpointKind { return EndpointLocal }
func (v *LocalVFS) RootLabel() string  { return v.root }
func (v *LocalVFS) ReadOnly() bool     { return false }
func (v *LocalVFS) Close() error       { return nil }

// Walk traverses local directories respecting filters and cancellation.
func (v *LocalVFS) Walk(ctx context.Context, filter *CompiledFilter, followSymlinks bool, fn func(VFSEntry) error) error {
	if v.root == "" {
		return errors.New("empty local root path")
	}
	rootInfo, err := os.Stat(v.root)
	if err != nil {
		return err
	}
	if !rootInfo.IsDir() {
		return fmt.Errorf("expected a folder: %s", v.root)
	}

	var walkDir func(absDir, relDir string, visited map[string]bool) error
	walkDir = func(absDir, relDir string, visited map[string]bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return err
		}
		for _, de := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := de.Name()
			if reservedEntry(name) {
				continue
			}
			rel := name
			if relDir != "" {
				rel = relDir + "/" + name
			}
			full := filepath.Join(absDir, name)
			isLink := (de.Type() & os.ModeSymlink) != 0
			var info os.FileInfo
			var ierr error
			if isLink && followSymlinks {
				resolved, resolveErr := filepath.EvalSymlinks(full)
				if resolveErr != nil {
					return resolveErr
				}
				check, resolveErr := filepath.Rel(v.root, resolved)
				if resolveErr != nil || !filepath.IsLocal(check) {
					return fmt.Errorf("link escapes comparison root: %s", rel)
				}
				info, ierr = os.Stat(full)
			} else {
				info, ierr = de.Info()
			}
			if ierr != nil {
				return ierr
			}
			if err := checkRelative(rel); err != nil {
				return err
			}
			hidden, sys := detectLocalHiddenSystem(full, name)
			entry := localFileInfoToEntry(rel, info, isLink)
			entry.Hidden = hidden
			entry.System = sys
			if entry.IsDir {
				if filter != nil && !filter.MatchDir(rel, hidden, sys) {
					continue
				}
				if err := fn(entry); err != nil {
					return err
				}
				if isLink && !followSymlinks {
					continue
				}
				if isLink && followSymlinks {
					if realDir, rerr := filepath.EvalSymlinks(full); rerr == nil {
						if visited[realDir] {
							continue
						}
						visited[realDir] = true
					}
				}
				if err := walkDir(full, rel, visited); err != nil {
					return err
				}
			} else {
				if filter != nil && !filter.MatchFile(rel, entry.Size, entry.ModTime, hidden, sys) {
					continue
				}
				if err := fn(entry); err != nil {
					return err
				}
			}
		}
		return nil
	}

	return walkDir(v.root, "", map[string]bool{})
}

func localFileInfoToEntry(rel string, info os.FileInfo, isLink bool) VFSEntry {
	mode := info.Mode()
	return VFSEntry{
		RelPath:   normalizeRel(rel),
		Name:      path.Base(normalizeRel(rel)),
		IsDir:     info.IsDir(),
		IsSymlink: isLink || (mode&os.ModeSymlink) != 0,
		Size:      info.Size(),
		ModTime:   info.ModTime(),
		Mode:      mode,
		ReadOnly:  mode.Perm()&0o222 == 0,
	}
}

func (v *LocalVFS) Stat(ctx context.Context, rel string) (VFSEntry, error) {
	if err := ctx.Err(); err != nil {
		return VFSEntry{}, err
	}
	rt, name, err := v.localRoot(rel, false)
	if err != nil {
		return VFSEntry{}, err
	}
	defer rt.Close()
	info, err := rt.Lstat(name)
	if err != nil {
		return VFSEntry{}, err
	}
	e := localFileInfoToEntry(rel, info, false)
	e.Hidden, e.System = detectLocalHiddenSystem(filepath.Join(v.root, name), filepath.Base(name))
	return e, nil
}

func (v *LocalVFS) Open(ctx context.Context, rel string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rt, name, err := v.localRoot(rel, false)
	if err != nil {
		return nil, err
	}
	defer rt.Close()
	return rt.Open(name)
}

func (v *LocalVFS) ReadAll(ctx context.Context, rel string, limit int64) ([]byte, error) {
	f, err := v.Open(ctx, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readComplete(ctx, f, limit)
}

// MemoryVFS provides an in-memory VFS for demo mode, clipboard comparisons, and unit tests.
type MemoryVFS struct {
	mu    sync.RWMutex
	label string
	files map[string]*memEntry
}

type memEntry struct {
	entry VFSEntry
	data  []byte
}

// NewMemoryVFS constructs a new in-memory VFS.
func NewMemoryVFS(label string) *MemoryVFS {
	return &MemoryVFS{
		label: label,
		files: map[string]*memEntry{},
	}
}

// PutFile inserts or replaces a file (and ensures parent directories exist).
func (m *MemoryVFS) PutFile(relPath string, data []byte, modTime time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rel := normalizeRel(relPath)
	if rel == "" {
		return
	}
	m.ensureParentsLocked(rel, modTime)
	cp := append([]byte(nil), data...)
	m.files[rel] = &memEntry{
		entry: VFSEntry{
			RelPath: rel,
			Name:    path.Base(rel),
			IsDir:   false,
			Size:    int64(len(cp)),
			ModTime: modTime,
			Mode:    0o644,
		},
		data: cp,
	}
}

// PutDir creates a directory entry.
func (m *MemoryVFS) PutDir(relPath string, modTime time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rel := normalizeRel(relPath)
	if rel == "" {
		return
	}
	m.ensureParentsLocked(rel, modTime)
	if _, ok := m.files[rel]; !ok {
		m.files[rel] = &memEntry{
			entry: VFSEntry{
				RelPath: rel,
				Name:    path.Base(rel),
				IsDir:   true,
				ModTime: modTime,
				Mode:    fs.ModeDir | 0o755,
			},
		}
	}
}

func (m *MemoryVFS) ensureParentsLocked(rel string, modTime time.Time) {
	dir := path.Dir(rel)
	for dir != "" && dir != "." && dir != "/" {
		if _, ok := m.files[dir]; !ok {
			m.files[dir] = &memEntry{
				entry: VFSEntry{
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

func (m *MemoryVFS) Kind() EndpointKind { return EndpointMemory }
func (m *MemoryVFS) RootLabel() string  { return m.label }
func (m *MemoryVFS) ReadOnly() bool     { return false }
func (m *MemoryVFS) Close() error       { return nil }

func (m *MemoryVFS) Walk(ctx context.Context, filter *CompiledFilter, _ bool, fn func(VFSEntry) error) error {
	m.mu.RLock()
	keys := make([]string, 0, len(m.files))
	for k := range m.files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]VFSEntry, 0, len(keys))
	for _, k := range keys {
		entries = append(entries, m.files[k].entry)
	}
	m.mu.RUnlock()

	excludedDirs := map[string]bool{}
	for _, e := range entries {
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

func hasExcludedAncestor(rel string, excluded map[string]bool) bool {
	if len(excluded) == 0 {
		return false
	}
	dir := path.Dir(rel)
	for dir != "" && dir != "." && dir != "/" {
		if excluded[dir] {
			return true
		}
		dir = path.Dir(dir)
	}
	return false
}

func (m *MemoryVFS) Stat(_ context.Context, relPath string) (VFSEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	me, ok := m.files[normalizeRel(relPath)]
	if !ok {
		return VFSEntry{}, os.ErrNotExist
	}
	return me.entry, nil
}

func (m *MemoryVFS) Open(_ context.Context, relPath string) (io.ReadCloser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	me, ok := m.files[normalizeRel(relPath)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(me.data)), nil
}

func (m *MemoryVFS) ReadAll(_ context.Context, relPath string, maxBytes int64) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	me, ok := m.files[normalizeRel(relPath)]
	if !ok {
		return nil, os.ErrNotExist
	}
	data := me.data
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, errors.New("input exceeds read limit")
	}
	return append([]byte(nil), data...), nil
}

func (m *MemoryVFS) Write(_ context.Context, relPath string, r io.Reader, perm fs.FileMode, modTime time.Time) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.PutFile(relPath, data, modTime)
	if perm != 0 {
		m.mu.Lock()
		if me, ok := m.files[normalizeRel(relPath)]; ok {
			me.entry.Mode = perm
		}
		m.mu.Unlock()
	}
	return nil
}

func (m *MemoryVFS) MkdirAll(_ context.Context, relPath string) error {
	m.PutDir(relPath, time.Now())
	return nil
}

func (m *MemoryVFS) Remove(_ context.Context, relPath string, _ bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rel := normalizeRel(relPath)
	prefix := rel + "/"
	for k := range m.files {
		if strings.HasPrefix(k, prefix) {
			return ErrNotEmpty
		}
	}
	delete(m.files, rel)
	return nil
}

func (m *MemoryVFS) Rename(_ context.Context, oldRel, newRel string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	oldNorm := normalizeRel(oldRel)
	newNorm := normalizeRel(newRel)
	me, ok := m.files[oldNorm]
	if !ok {
		return os.ErrNotExist
	}
	delete(m.files, oldNorm)
	me.entry.RelPath = newNorm
	me.entry.Name = path.Base(newNorm)
	m.files[newNorm] = me
	return nil
}

func (m *MemoryVFS) Chtimes(_ context.Context, relPath string, modTime time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	me, ok := m.files[normalizeRel(relPath)]
	if !ok {
		return os.ErrNotExist
	}
	me.entry.ModTime = modTime
	return nil
}
