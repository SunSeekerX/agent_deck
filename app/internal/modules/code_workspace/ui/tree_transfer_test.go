package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestConcurrentMovesPreserveEverySource(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dst := filepath.Join(root, "out")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	const count = 32
	sources := make([]string, count)
	for i := range sources {
		dir := filepath.Join(root, fmt.Sprintf("source_%d", i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sources[i] = filepath.Join(dir, "same.txt")
		if err := os.WriteFile(sources[i], []byte(fmt.Sprint(i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		path string
		err  error
	}
	start := make(chan struct{})
	done := make(chan result, count)
	for _, src := range sources {
		go func() {
			<-start
			path, _, err := moveEntryIntoDirFS(src, dst)
			done <- result{path, err}
		}()
	}
	close(start)
	paths, contents := map[string]bool{}, map[string]bool{}
	for range count {
		res := <-done
		if res.err != nil {
			t.Errorf("move: %v", res.err)
			continue
		}
		paths[res.path] = true
		content, err := os.ReadFile(res.path)
		if err != nil {
			t.Error(err)
		}
		contents[string(content)] = true
	}
	if len(paths) != count || len(contents) != count {
		t.Fatalf("moves lost source data: paths=%d contents=%d want=%d", len(paths), len(contents), count)
	}
	for _, src := range sources {
		if _, err := os.Lstat(src); !os.IsNotExist(err) {
			t.Errorf("source remains after successful move: %s (%v)", src, err)
		}
	}
}

func TestMovePreservesExistingDestinationDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := filepath.Join(root, "source", "folder")
	dst := filepath.Join(root, "target")
	for _, dir := range []string{src, filepath.Join(dst, "folder")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldFile := filepath.Join(dst, "folder", "existing.txt")
	if err := os.WriteFile(oldFile, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "moved.txt"), []byte("moved"), 0o644); err != nil {
		t.Fatal(err)
	}
	moved, isDir, err := moveEntryIntoDirFS(src, dst)
	if err != nil || !isDir || moved == filepath.Join(dst, "folder") {
		t.Fatalf("move returned %q, dir=%v, err=%v", moved, isDir, err)
	}
	if got, err := os.ReadFile(oldFile); err != nil || string(got) != "existing" {
		t.Fatalf("existing destination changed: %q %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(moved, "moved.txt")); err != nil || string(got) != "moved" {
		t.Fatalf("source content missing: %q %v", got, err)
	}
}
