package compare

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type deniedWriteVFS struct{ VFS }

func (deniedWriteVFS) Write(context.Context, string, io.Reader, fs.FileMode, time.Time) error {
	return fs.ErrPermission
}

func TestMirrorProtectsSharedAndExcludedContent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l, r := NewMemoryVFS("left"), NewMemoryVFS("right")
	now := time.Now()
	for _, v := range []*MemoryVFS{l, r} {
		v.PutFile("common/same", []byte("same"), now)
	}
	for _, p := range []string{"common/extra", "orphan/skip", "orphan/protected.tmp", "orphan/delete", "removed/old"} {
		r.PutFile(p, []byte("x"), now)
	}
	cmp, err := CompareFolders(ctx, l, r, DefaultFolderCriteria(), FilterConfig{NameFilter: "-*.tmp"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultSyncConfig(SyncMirrorRight)
	plan := BuildSyncPlan(cmp, cfg)
	for _, it := range plan.Items {
		if it.RelPath == "common" && it.Action != SyncNone {
			t.Fatal("shared directory marked for deletion")
		}
		if it.RelPath == "orphan/skip" {
			it.Action = SyncNone
		}
	}
	plan.RecomputeSummary()
	frozen := plan.Clone()
	plan.Items[0].Action = SyncDeleteLeft
	r.PutFile("removed/new", []byte("new"), now)
	result := ExecuteSyncPlan(ctx, frozen, l, r, cfg, nil)
	if len(result.Errors) > 0 {
		t.Fatal(result.Errors)
	}
	for _, p := range []string{"common/same", "orphan/skip", "orphan/protected.tmp", "removed/new"} {
		if _, err := r.Stat(ctx, p); err != nil {
			t.Fatal("lost " + p)
		}
	}
	for _, p := range []string{"common/extra", "orphan/delete", "removed/old"} {
		if _, err := r.Stat(ctx, p); err == nil {
			t.Fatal("not deleted " + p)
		}
	}
}

func TestSyncAbortOnErrorOrStaleInput(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l, r := NewMemoryVFS("left"), NewMemoryVFS("right")
	l.PutFile("new", []byte("new"), time.Now())
	r.PutFile("existing", []byte("valuable"), time.Now())
	c, err := CompareFolders(ctx, l, r, DefaultFolderCriteria(), FilterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultSyncConfig(SyncMirrorRight)
	p := BuildSyncPlan(c, cfg)
	if res := ExecuteSyncPlan(ctx, p, l, deniedWriteVFS{r}, cfg, nil); len(res.Errors) == 0 {
		t.Fatal("expected write error")
	}
	if _, err := r.Stat(ctx, "existing"); err != nil {
		t.Fatal(err)
	}
	r.PutFile("existing", []byte("edited later"), time.Now())
	if res := ExecuteSyncPlan(ctx, p, l, r, cfg, nil); len(res.Errors) == 0 {
		t.Fatal("stale plan accepted")
	}
	if res := ExecuteSyncPlan(ctx, p, l, NewMemoryVFS("different"), cfg, nil); len(res.Errors) == 0 {
		t.Fatal("wrong destination")
	}
	if err := MoveVFSItem(ctx, l, l, "new", false); err == nil {
		t.Fatal("self move")
	}
}

func TestLocalProtectedOperations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	v := NewLocalVFS(filepath.Join(dir, "dst"))
	write := func(v *LocalVFS, name, body string) error {
		return v.Write(ctx, name, strings.NewReader(body), 0644, time.Time{})
	}
	if err := write(v, "inner/doc", "first"); err != nil {
		t.Fatal(err)
	}
	if err := write(v, "inner/doc", "second"); err != nil {
		t.Fatal(err)
	}
	if err := v.Remove(ctx, "inner/doc", false); err != nil {
		t.Fatal(err)
	}
	var found []string
	err := filepath.WalkDir(filepath.Join(dir, backupFolder), func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			found = append(found, string(b))
		}
		return nil
	})
	if err != nil || len(found) != 2 || !strings.Contains(strings.Join(found, ","), "first") || !strings.Contains(strings.Join(found, ","), "second") {
		t.Fatal(found, err)
	}
	for _, p := range []string{"", ".", "../x", "sub/../x", "/x", "c:/x", "a:b", "a\\b", backupFolder + "/file"} {
		if err := write(v, p, "bad"); err == nil {
			t.Errorf("invalid path accepted: %q", p)
		}
	}
	if err := write(NewLocalVFS(""), "x", "bad"); err == nil {
		t.Fatal("empty root")
	}
	if err := write(v, "inner/doc", "unchanged"); err != nil {
		t.Fatal(err)
	}
	if err := CopyVFSItem(ctx, v, NewLocalVFS(filepath.Join(v.root, "inner")), "inner"); err == nil {
		t.Fatal("nested roots")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if err := v.Write(c, "inner/doc", strings.NewReader("cancelled"), 0644, time.Time{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if b, _ := v.ReadAll(ctx, "inner/doc", 0); !bytes.Equal(b, []byte("unchanged")) {
		t.Fatal(string(b))
	}
	if err := v.Remove(ctx, "inner", false); !errors.Is(err, ErrNotEmpty) {
		t.Fatal(err)
	}
}

func TestFolderAlignmentAndRenameConflicts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l, r := NewMemoryVFS("left"), NewMemoryVFS("right")
	now := time.Now()
	l.PutFile("a/foo", []byte("foo"), now)
	l.PutFile("b/foo", []byte("bar"), now)
	crit := DefaultFolderCriteria()
	crit.FlattenFolders = true
	res, err := CompareFolders(ctx, l, r, crit, FilterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Flat) != 2 || res.Flat[0].Status != StatusConflict || res.Flat[1].Status != StatusConflict {
		t.Fatal("hidden collisions")
	}
	r.PutFile("a", []byte("a"), now)
	res, err = CompareFolders(ctx, l, r, DefaultFolderCriteria(), FilterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Roots[0].Status != StatusConflict {
		t.Fatal("file/directory collision")
	}
	l.PutFile("file.bak", []byte("actual"), now)
	r.PutFile("file.txt", []byte("x"), now)
	res, err = CompareFolders(ctx, l, r, DefaultFolderCriteria(), FilterConfig{AlignmentOverride: []AlignmentOverride{{Pattern: "*.bak", Replacement: "*.txt", Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := SelectedEntries(res, []string{"file.bak"})
	if err != nil {
		t.Fatal(err)
	}
	if err = ApplyFolderSelection(ctx, l, r, nodes, true, "copy", true, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.ReadAll(ctx, "file.txt", 0); string(b) != "actual" {
		t.Fatal(string(b))
	}
	l.PutFile("aa", []byte("one"), now)
	l.PutFile("ab", []byte("two"), now)
	items, err := PreviewBatchRename([]string{"aa", "ab"}, BatchRenameRule{Regex: true, Find: "a.", Replace: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := ApplyBatchRename(ctx, l, items); err == nil || n != 0 {
		t.Fatal("collision")
	}
}

func TestBackupFailureNeverUnlinksOriginal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := t.TempDir()
	v := NewLocalVFS(filepath.Join(d, "dst"))
	if err := v.Write(ctx, "file", strings.NewReader("preserve me"), 0644, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, backupFolder), []byte("reserved name collision"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := v.Write(ctx, "file", strings.NewReader("bad"), 0644, time.Time{}); err == nil {
		t.Fatal("overwrite without backup")
	}
	if err := v.Remove(ctx, "file", false); err == nil {
		t.Fatal("delete without backup")
	}
	b, err := v.ReadAll(ctx, "file", 0)
	if err != nil || string(b) != "preserve me" {
		t.Fatal(err, string(b))
	}
	if err := SaveLocalFile(ctx, filepath.Join(d, "dst", "file"), strings.NewReader("copy"), true); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
}

func TestMirrorPlanNoDeletionAfterBadReads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l, r := NewMemoryVFS("left"), NewMemoryVFS("right")
	now := time.Now()
	l.PutFile("left", []byte("source"), now)
	r.PutFile("right", []byte("keep"), now)
	broken := faultyReadVFS{l}
	res, err := CompareFolders(ctx, broken, r, DefaultFolderCriteria(), FilterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultSyncConfig(SyncMirrorRight)
	result := ExecuteSyncPlan(ctx, BuildSyncPlan(res, cfg), broken, r, cfg, nil)
	if len(result.Errors) == 0 || result.DeletedRight != 0 {
		t.Fatal(result)
	}
	if _, err = r.Stat(ctx, "right"); err != nil {
		t.Fatal(err)
	}
	r.PutFile("left", []byte("normal"), now)
	if _, err := AnalyzeFolderMerge(ctx, broken, nil, r, DefaultFolderCriteria(), FilterConfig{}); err == nil {
		t.Fatal("read failure fell back to timestamps")
	}
}

type faultyReadVFS struct{ VFS }

func (v faultyReadVFS) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, fs.ErrPermission
}

func TestFolderSelectionAndMappedSync(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Now()
	l, r := NewMemoryVFS("left"), NewMemoryVFS("right")
	l.PutFile("dir/private.tmp", []byte("private"), now)
	l.PutFile("dir/keep.bak", []byte("correct"), now)
	r.PutFile("dir/keep.txt", []byte("old"), now.Add(-time.Hour))
	filter := FilterConfig{NameFilter: "-*.tmp", AlignmentOverride: []AlignmentOverride{{Pattern: "*.bak", Replacement: "*.txt", Enabled: true}}}
	res, err := CompareFolders(ctx, l, r, DefaultFolderCriteria(), filter)
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := SelectedEntries(res, []string{"dir"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyFolderSelection(ctx, l, r, nodes, true, "copy", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Stat(ctx, "dir/private.tmp"); err == nil {
		t.Fatal("excluded file copied")
	}
	if b, _ := r.ReadAll(ctx, "dir/keep.txt", 0); string(b) != "correct" {
		t.Fatal(string(b))
	}
	r.PutFile("dir/keep.txt", []byte("newest"), now.Add(time.Hour))
	res, err = CompareFolders(ctx, l, r, DefaultFolderCriteria(), filter)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultSyncConfig(SyncUpdateLeft)
	if result := ExecuteSyncPlan(ctx, BuildSyncPlan(res, cfg), l, r, cfg, nil); len(result.Errors) != 0 {
		t.Fatal(result)
	}
	if b, _ := l.ReadAll(ctx, "dir/keep.bak", 0); string(b) != "newest" {
		t.Fatal(string(b))
	}
}

func TestDirectoryLinkBoundary(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	root := filepath.Join(d, "source")
	target := filepath.Join(d, "elsewhere")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Skipf("directory links unavailable: %v", err)
	}
	v := NewLocalVFS(root)
	if err := v.Write(t.Context(), "link/file", strings.NewReader("no"), 0644, time.Time{}); err == nil {
		t.Fatal("link write permitted")
	}
	if _, err := os.Stat(filepath.Join(target, "file")); !os.IsNotExist(err) {
		t.Fatal("file created through link")
	}
}
