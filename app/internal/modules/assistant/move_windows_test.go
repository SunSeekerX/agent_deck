//go:build windows

package assistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestMoveHandlesHoldThroughRollback(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir, err := openSelectedFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	target, err := openGroup(dir, "TXT", true)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	var pending []pendingMove
	for _, name := range []string{"one.txt", "two.txt"} {
		source := filepath.Join(root, name)
		createFile(t, source, name)
		f, err := openSource(dir, name, true)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := os.Rename(source, source+".new"); err == nil {
			t.Fatal("opened source could be moved by another actor")
		}
		if err := os.WriteFile(source, []byte("changed"), 0600); err == nil {
			t.Fatal("opened source could be overwritten")
		}
		pending = append(pending, pendingMove{f, dir, target, name})
	}
	if err := os.Rename(target.Name(), filepath.Join(root, "swapped")); err == nil {
		t.Fatal("opened directory could be replaced")
	}
	conflict := filepath.Join(target.Name(), "two.txt")
	createFile(t, conflict, "concurrent")
	if err := commitMoves(context.Background(), pending); !errors.Is(err, ErrFile) || !confirmedNoDelivery(err) {
		t.Fatalf("late conflict: %v", err)
	}
	for _, m := range pending {
		m.file.Close()
		if b, err := os.ReadFile(filepath.Join(root, m.name)); err != nil || string(b) != m.name {
			t.Fatalf("rollback %q %s %v", m.name, b, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(target.Name(), "one.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("prior move not rolled back")
	}
	if b, err := os.ReadFile(conflict); err != nil || string(b) != "concurrent" {
		t.Fatal("late collision overwritten")
	}
}

func TestMoveApprovalPinsIdentityAndDestination(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ctx := context.Background()
	source := filepath.Join(root, "会议记录.txt")
	createFile(t, source, "same")
	plan, err := planMoves(ctx, root)
	if err != nil || len(plan) != 1 {
		t.Fatal(err, plan)
	}
	original := filepath.Join(root, "retained")
	if err := os.Rename(source, original); err != nil {
		t.Fatal(err)
	}
	createFile(t, source, "same")
	if err := applyMoves(ctx, root, plan, false); !confirmedNoDelivery(err) {
		t.Fatal("approval reused after source replacement")
	}
	if _, err := os.Stat(filepath.Join(root, "TXT")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight created target folder")
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, source); err != nil {
		t.Fatal(err)
	}
	fake := plan[0]
	fake.Destination = filepath.Join("OTHER", fake.Name)
	if err := applyMoves(ctx, root, []Move{fake}, false); !errors.Is(err, ErrScope) {
		t.Fatal("forged target", err)
	}
	if err := applyMoves(ctx, root, plan, false); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(root, plan[0].Destination)
	if err := os.Rename(moved, original); err != nil {
		t.Fatal(err)
	}
	createFile(t, moved, "same")
	if applyMoves(ctx, root, plan, true) == nil {
		t.Fatal("undo reused after same-content replacement")
	}
	if b, e := os.ReadFile(moved); e != nil || string(b) != "same" {
		t.Fatal("replacement altered")
	}
}

func TestMoveAndCollectIgnoreHiddenLinksAndStreams(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	hidden := filepath.Join(dir, "hidden.txt")
	createFile(t, hidden, "do not send")
	p, err := windows.UTF16PtrFromString(hidden)
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(t.TempDir(), "original.txt")
	createFile(t, external, "do not send")
	link := filepath.Join(dir, "linked.txt")
	if err = os.Link(external, link); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(dir, "public.txt")
	createFile(t, public, "ok")
	for _, path := range []string{hidden, link, public + ":private.txt", "\\\\host\\share\\x.txt", "\\\\?\\C:\\x.txt"} {
		if _, err := collect(ctx, []string{path}); err == nil {
			t.Fatalf("read %q", path)
		}
	}
	docs, err := collect(ctx, []string{dir + string(filepath.Separator)})
	if err != nil || len(docs) != 1 || docs[0].text != "ok" {
		t.Fatal(err, docs)
	}
	moves, err := planMoves(ctx, dir)
	if err != nil || len(moves) != 1 || moves[0].Name != "public.txt" {
		t.Fatal(err, moves)
	}
}

func TestMoveRejectsReparseParents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, other := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, "ok.txt")
	createFile(t, path, "approved")
	plan, err := planMoves(ctx, dir)
	if err != nil || len(plan) != 1 {
		t.Fatal(err, plan)
	}
	link := filepath.Join(dir, "TXT")
	if err := os.Symlink(other, link); err != nil {
		t.Skipf("directory symlink unavailable: %v", err)
	}
	if applyMoves(ctx, dir, plan, false) == nil {
		t.Fatal("moved out through symlink")
	}
	if _, err := os.Lstat(filepath.Join(other, "ok.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("outside target changed", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	}
	subdir := filepath.Join(other, "sub")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	createFile(t, filepath.Join(subdir, "private.txt"), "private")
	if _, err := collect(ctx, []string{filepath.Join(link, "sub", "private.txt")}); err == nil {
		t.Fatal("followed ancestor symlink")
	}
	if _, err := planMoves(ctx, filepath.Join(link, "sub")); err == nil {
		t.Fatal("planned through ancestor symlink")
	}
}

// Model a different application saving a new file at the original name
// between two renames. The new file must survive an interrupted rollback.
type cancelMove struct {
	context.Context
	afterFirst func()
	n          int
}

func (c *cancelMove) Err() error {
	c.n++
	if c.n > 1 {
		if c.n == 2 {
			c.afterFirst()
		}
		return context.Canceled
	}
	return nil
}

func TestMoveInterruptedRollbackPreservesNewSource(t *testing.T) {
	t.Parallel()
	root, err := openSelectedFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	out, err := openGroup(root, "TXT", true)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	var pending []pendingMove
	for _, name := range []string{"one.txt", "two.txt"} {
		createFile(t, filepath.Join(root.Name(), name), name)
		file, err := openSource(root, name, true)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		pending = append(pending, pendingMove{file, root, out, name})
	}
	source := filepath.Join(root.Name(), "one.txt")
	ctx := &cancelMove{Context: context.Background(), afterFirst: func() {
		if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("first rename failed")
		}
		createFile(t, source, "new")
	}}
	if err := commitMoves(ctx, pending); !errors.Is(err, ErrFile) || confirmedNoDelivery(err) {
		t.Fatal("partial move reported as fully rolled back", err)
	}
	for _, m := range pending {
		m.file.Close()
	}
	for path, want := range map[string]string{source: "new", filepath.Join(out.Name(), "one.txt"): "one.txt", filepath.Join(root.Name(), "two.txt"): "two.txt"} {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatalf("wrong file %s %s %v", path, b, err)
		}
	}
}

func TestMoveConcurrentApprovals(t *testing.T) {
	t.Parallel()
	root := t.TempDir() + string(filepath.Separator)
	createFile(t, filepath.Join(root, "report.md"), "notes")
	ctx := context.Background()
	plan, err := planMoves(ctx, root)
	if err != nil || len(plan) != 1 {
		t.Fatal(err, plan)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			results <- applyMoves(ctx, root, plan, false)
		}()
	}
	close(start)
	one, two := <-results, <-results
	if (one == nil) == (two == nil) {
		t.Fatalf("expected exactly one successful move: %v %v", one, two)
	}
	if err := applyMoves(ctx, root, plan, true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "report.md")); err != nil || string(b) != "notes" {
		t.Fatal("original lost", err)
	}
}
