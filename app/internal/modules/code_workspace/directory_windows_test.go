package codews

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceDirectoryCanMoveDuringRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := openWorkspaceDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(dir, filepath.Join(root, "destination")); err != nil {
		t.Fatal(err)
	}
	entries, err := f.ReadDir(-1)
	if err != nil || len(entries) != 1 || entries[0].Name() != "sample.go" {
		t.Fatalf("read after move: %v %v", entries, err)
	}
}
