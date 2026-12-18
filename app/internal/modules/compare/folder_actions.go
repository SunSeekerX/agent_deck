package compare

import (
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
)

func sidePath(e *VFSEntry, fallback string) string {
	if e != nil && e.RelPath != "" {
		return e.RelPath
	}
	return fallback
}
func (n *FolderNode) SidePath(left bool) string {
	if left {
		return sidePath(n.Left, n.RelPath)
	}
	return sidePath(n.Right, n.RelPath)
}

func disjointRoots(src, dst VFS) error {
	if src == nil || dst == nil {
		return errors.New("both endpoints are required")
	}
	if src == dst {
		return errors.New("identical source and destination")
	}
	a, b := src.RootLabel(), dst.RootLabel()
	if a == "" || b == "" {
		return errors.New("empty source or destination")
	}
	if isDiskVFS(src) && isDiskVFS(dst) {
		resolve := func(s string) (string, error) {
			abs, err := filepath.Abs(s)
			if err != nil {
				return "", err
			}
			real, err := filepath.EvalSymlinks(abs)
			if errors.Is(err, fs.ErrNotExist) {
				return abs, nil
			}
			return real, err
		}
		first, err := resolve(a)
		if err != nil {
			return err
		}
		second, err := resolve(b)
		if err != nil {
			return err
		}
		a, b = filepath.ToSlash(first), filepath.ToSlash(second)
		ai, ae := os.Stat(first)
		bi, be := os.Stat(second)
		if ae == nil && be == nil && os.SameFile(ai, bi) {
			return errors.New("identical endpoints")
		}
	} else if src.Kind() != dst.Kind() {
		return nil
	}
	if src.Kind() == EndpointMemory {
		return nil
	}
	if sv, ok := src.(*SFTPVFS); ok {
		if dv, ok := dst.(*SFTPVFS); ok && sv.cli == dv.cli {
			a, b = sv.root, dv.root
		}
	}
	a, b = strings.ToLower(strings.TrimRight(a, "/"))+"/", strings.ToLower(strings.TrimRight(b, "/"))+"/"
	if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
		return errors.New("source and destination overlap")
	}
	return nil
}
func isDiskVFS(v VFS) bool {
	return v.Kind() == EndpointLocal || v.Kind() == EndpointArchive || v.Kind() == EndpointSnapshot
}

func validateEntry(ctx context.Context, v VFS, rel string, expected *VFSEntry) error {
	if err := checkRelative(rel); err != nil {
		return err
	}
	item, err := v.Stat(ctx, rel)
	if expected == nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("unexpected target %s, compare again", rel)
	}
	if err != nil {
		return err
	}
	if item.IsSymlink || expected.IsSymlink || item.IsDir != expected.IsDir ||
		(!item.IsDir && (item.Size != expected.Size || !item.ModTime.Equal(expected.ModTime))) {
		return fmt.Errorf("entry changed or is a link: %s", rel)
	}
	if !item.IsDir && ((expected.SHA256 != "" && item.SHA256 != "" && !strings.EqualFold(expected.SHA256, item.SHA256)) ||
		(expected.HasCRC && item.HasCRC && expected.CRC32 != item.CRC32)) {
		return fmt.Errorf("content changed: %s", rel)
	}
	if !item.IsDir && expected.SHA256 != "" && item.SHA256 == "" {
		sum, err := streamSHA256(ctx, v, rel)
		if err != nil {
			return err
		}
		if !strings.EqualFold(sum, expected.SHA256) {
			return fmt.Errorf("content changed: %s", rel)
		}
	}
	if !item.IsDir && expected.HasCRC && !item.HasCRC {
		sum, err := streamCRC32(ctx, v, rel)
		if err != nil {
			return err
		}
		if sum != expected.CRC32 {
			return fmt.Errorf("content changed: %s", rel)
		}
	}
	return ctx.Err()
}

type checkedReader struct {
	r         io.Reader
	remaining int64
}

func (r *checkedReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.remaining -= int64(n)
	if r.remaining < 0 {
		return n, errors.New("source grew during transfer")
	}
	if err == io.EOF && r.remaining != 0 {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func copyFile(ctx context.Context, src, dst VFS, from, to string, st VFSEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkRelative(from); err != nil {
		return err
	}
	if err := checkRelative(to); err != nil {
		return err
	}
	if st.IsDir || st.IsSymlink {
		return fmt.Errorf("expected regular file: %s", from)
	}
	rc, err := src.Open(ctx, from)
	if err != nil {
		return err
	}
	defer rc.Close()
	var r io.Reader = contextReader{ctx, rc}
	if st.Size >= 0 {
		r = &checkedReader{r, st.Size}
	}
	return dst.Write(ctx, to, r, st.Mode.Perm(), st.ModTime)
}

// Expand a selection before writing. A directory acts only on children admitted by the scan.
func SelectedEntries(res *FolderCompareResult, selected []string) ([]*FolderNode, error) {
	if res == nil {
		return nil, errors.New("compare first")
	}
	byName := map[string]*FolderNode{}
	for _, n := range res.Flat {
		byName[n.RelPath] = n
	}
	var list []*FolderNode
	seen := map[*FolderNode]bool{}
	var add func(*FolderNode) error
	add = func(n *FolderNode) error {
		if n == nil {
			return errors.New("selection no longer valid")
		}
		if seen[n] {
			return nil
		}
		if n.Left != nil && n.Left.Container != "" || n.Right != nil && n.Right.Container != "" {
			return errors.New("open archive directly before changing its members")
		}
		if n.Status == StatusConflict || n.Status == StatusError {
			return fmt.Errorf("unresolved conflict or error: %s", n.RelPath)
		}
		seen[n] = true
		list = append(list, n)
		for _, ch := range n.Children {
			if err := add(ch); err != nil {
				return err
			}
		}
		return nil
	}
	for _, rel := range selected {
		if err := add(byName[rel]); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Depth < list[j].Depth })
	return list, nil
}

func ApplyFolderSelection(ctx context.Context, src, dst VFS, nodes []*FolderNode, fromLeft bool, action string, useBin bool, onProgress func(int, int, string)) error {
	if src == nil {
		return errors.New("source required")
	}
	if action != "delete" {
		if err := disjointRoots(src, dst); err != nil {
			return err
		}
		if dst.ReadOnly() {
			return errors.New("read-only destination")
		}
	}
	if (action == "move" || action == "delete") && src.ReadOnly() {
		return errors.New("read-only source")
	}
	type selectedEntry struct {
		from, to string
		src, dst *VFSEntry
	}
	var items []selectedEntry
	for _, n := range nodes {
		if n == nil || n.Status == StatusConflict || n.Status == StatusError {
			return errors.New("entry cannot be changed")
		}
		a, b := n.Left, n.Right
		if !fromLeft {
			a, b = b, a
		}
		if a == nil {
			continue
		}
		e := selectedEntry{n.SidePath(fromLeft), n.SidePath(!fromLeft), a, b}
		if action == "export" {
			e.to = e.from
		}
		if err := validateEntry(ctx, src, e.from, a); err != nil {
			return err
		}
		if action != "delete" && action != "export" {
			if err := validateEntry(ctx, dst, e.to, b); err != nil {
				return err
			}
		}
		items = append(items, e)
	}
	if len(items) == 0 {
		return errors.New("no source entries selected")
	}
	for i, e := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if onProgress != nil {
			onProgress(i, len(items), e.from)
		}
		if err := validateEntry(ctx, src, e.from, e.src); err != nil {
			return err
		}
		if action != "delete" && action != "export" {
			if err := validateEntry(ctx, dst, e.to, e.dst); err != nil {
				return err
			}
		}
		var err error
		switch action {
		case "touch":
			err = dst.Chtimes(ctx, e.to, e.src.ModTime)
		case "copy", "move", "export":
			if e.src.IsDir {
				err = dst.MkdirAll(ctx, e.to)
			} else {
				err = copyFile(ctx, src, dst, e.from, e.to, *e.src)
			}
		case "delete":
		default:
			return fmt.Errorf("unknown file operation %s", action)
		}
		if err != nil {
			return err
		}
	}
	if action == "move" || action == "delete" {
		for i := len(items) - 1; i >= 0; i-- {
			e := items[i]
			if err := validateEntry(ctx, src, e.from, e.src); err != nil {
				return err
			}
			if err := src.Remove(ctx, e.from, useBin); err != nil {
				return err
			}
		}
	}
	if onProgress != nil {
		onProgress(len(items), len(items), "")
	}
	return nil
}

func transferItem(ctx context.Context, src, dst VFS, rel string, move, useBin bool) error {
	if err := disjointRoots(src, dst); err != nil {
		return err
	}
	if err := checkRelative(rel); err != nil {
		return err
	}
	st, err := src.Stat(ctx, rel)
	if err != nil {
		return err
	}
	var entries []VFSEntry
	entries = append(entries, st)
	if st.IsDir {
		err = src.Walk(ctx, nil, false, func(e VFSEntry) error {
			if strings.HasPrefix(e.RelPath, rel+"/") {
				entries = append(entries, e)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if dst.ReadOnly() || (move && src.ReadOnly()) {
		return errors.New("read-only endpoint")
	}
	for _, e := range entries {
		if err := checkRelative(e.RelPath); err != nil {
			return err
		}
		if e.IsSymlink {
			return fmt.Errorf("link: %s", e.RelPath)
		}
		if e.IsDir {
			err = dst.MkdirAll(ctx, e.RelPath)
		} else {
			err = copyFile(ctx, src, dst, e.RelPath, e.RelPath, e)
		}
		if err != nil {
			return err
		}
	}
	if move {
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if err := validateEntry(ctx, src, e.RelPath, &e); err != nil {
				return err
			}
			if err := src.Remove(ctx, e.RelPath, useBin); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateRenameTargets(ctx context.Context, v VFS, items []BatchRenamePreviewItem) error {
	seen := map[string]bool{}
	for _, it := range items {
		if !it.Changed {
			continue
		}
		if err := checkRelative(it.OldRel); err != nil {
			return err
		}
		if err := checkRelative(it.NewRel); err != nil {
			return err
		}
		if path.Dir(it.OldRel) != path.Dir(it.NewRel) {
			return errors.New("rename must stay in the original folder")
		}
		key := strings.ToLower(it.NewRel)
		if seen[key] {
			return fmt.Errorf("duplicate target %s", it.NewRel)
		}
		seen[key] = true
		st, err := v.Stat(ctx, it.OldRel)
		if err != nil {
			return err
		}
		if st.IsSymlink {
			return fmt.Errorf("refusing link %s", it.OldRel)
		}
		if err = validateEntry(ctx, v, it.NewRel, nil); err != nil {
			return err
		}
	}
	return nil
}
