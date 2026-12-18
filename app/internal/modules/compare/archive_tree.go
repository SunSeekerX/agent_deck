package compare

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
)

// An expanded tree is a comparison view. Mutations must explicitly address the archive itself.
type expandedTree struct {
	VFS
	mounts map[string]*ArchiveVFS
}

func expandTree(v VFS) *expandedTree { return &expandedTree{VFS: v, mounts: map[string]*ArchiveVFS{}} }

func (v *expandedTree) Close() error {
	var err error
	for _, a := range v.mounts {
		err = errors.Join(err, a.Close())
	}
	return err
}

func (v *expandedTree) Walk(ctx context.Context, cf *CompiledFilter, follow bool, visit func(VFSEntry) error) error {
	var archives []VFSEntry
	var excluded = map[string]bool{}
	err := v.VFS.Walk(ctx, nil, follow, func(e VFSEntry) error {
		if err := checkRelative(e.RelPath); err != nil {
			return err
		}
		if hasExcludedAncestor(e.RelPath, excluded) {
			return nil
		}
		packed := !e.IsDir && !e.IsSymlink && IsArchivePath(e.Name) && !IsSnapshotPath(e.Name)
		if e.IsDir || packed {
			if !cf.MatchDir(e.RelPath, e.Hidden, e.System) {
				excluded[e.RelPath] = true
				return nil
			}
		} else if !cf.MatchFile(e.RelPath, e.Size, e.ModTime, e.Hidden, e.System) {
			return nil
		}
		if packed {
			archives = append(archives, e)
			e.IsDir = true
			e.Container = e.RelPath
			e.Size = 0
		}
		return visit(e)
	})
	if err != nil {
		return err
	}
	for _, entry := range archives {
		a, err := openContainedArchive(ctx, v.VFS, entry.RelPath)
		if err != nil {
			return err
		}
		prefix := entry.RelPath + "/"
		v.mounts[prefix] = a
		if err = a.Walk(ctx, nil, false, func(e VFSEntry) error {
			e.RelPath = prefix + e.RelPath
			if hasExcludedAncestor(e.RelPath, excluded) {
				return nil
			}
			if e.IsDir {
				if !cf.MatchDir(e.RelPath, e.Hidden, e.System) {
					excluded[e.RelPath] = true
					return nil
				}
			} else if !cf.MatchFile(e.RelPath, e.Size, e.ModTime, e.Hidden, e.System) {
				return nil
			}
			e.Container = entry.RelPath
			return visit(e)
		}); err != nil {
			return err
		}
	}
	return nil
}

func openContainedArchive(ctx context.Context, src VFS, rel string) (*ArchiveVFS, error) {
	if err := checkRelative(rel); err != nil {
		return nil, err
	}
	rc, err := src.Open(ctx, rel)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	f, err := os.CreateTemp("", "adcmp_nested_*_"+path.Base(rel))
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(f, io.LimitReader(contextReader{ctx, rc}, (16<<30)+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if n > 16<<30 {
		err = errors.New("nested archive exceeds safety limit")
	}
	var a *ArchiveVFS
	if err == nil {
		a, err = openArchive(ctx, f.Name())
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return nil, err
	}
	a.temp = true
	a.display = JoinEndpoint(src.RootLabel(), rel)
	return a, nil
}

func (v *expandedTree) Open(ctx context.Context, rel string) (io.ReadCloser, error) {
	for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if a := v.mounts[dir+"/"]; a != nil {
			return a.Open(ctx, strings.TrimPrefix(rel, dir+"/"))
		}
	}
	return v.VFS.Open(ctx, rel)
}
func (v *expandedTree) ReadAll(ctx context.Context, rel string, limit int64) ([]byte, error) {
	r, err := v.Open(ctx, rel)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return readComplete(ctx, r, limit)
}
