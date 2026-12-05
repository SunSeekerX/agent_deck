package codews

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestSearchWorkspaceContent_BasicAndCaseSensitivity(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "main.go"), []byte("package main\n\nfunc HelloWorld() {\n\tprintln(\"hello world\")\n}\n"))
	writeTestFile(t, filepath.Join(dir, "notes.md"), []byte("# Guide\nHELLO from markdown\n"))

	folders := []WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}

	res, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:         "hello",
		CaseSensitive: false,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Hits) != 3 {
		t.Fatalf("expected 3 hits (case-insensitive), got %d: %+v", len(res.Hits), res.Hits)
	}
	if res.Hits[0].RelPath != "main.go" || res.Hits[0].Line != 3 || res.Hits[0].Col != 6 {
		t.Fatalf("unexpected first hit: %+v", res.Hits[0])
	}
	if res.Hits[1].RelPath != "main.go" || res.Hits[1].Line != 4 || res.Hits[1].Col != 11 {
		t.Fatalf("unexpected second hit: %+v", res.Hits[1])
	}
	if res.Hits[2].RelPath != "notes.md" || res.Hits[2].Line != 2 || res.Hits[2].Col != 1 {
		t.Fatalf("unexpected third hit: %+v", res.Hits[2])
	}

	// Case-sensitive search
	resCS, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:         "Hello",
		CaseSensitive: true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resCS.Hits) != 1 || resCS.Hits[0].Line != 3 {
		t.Fatalf("expected 1 case-sensitive hit on line 3, got %+v", resCS.Hits)
	}
}

func TestSearchWorkspaceContent_RegexAndInvalidRegex(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "api.ts"), []byte("const port = 8080;\nconst timeout = 3000;\nconst label = 'abc';\n"))

	folders := []WorkspaceFolder{{ID: "f1", Name: "web", Path: dir}}

	res, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:    `\b\d{4}\b`,
		UseRegex: true,
	})
	if err != nil {
		t.Fatalf("unexpected regex error: %v", err)
	}
	if len(res.Hits) != 2 {
		t.Fatalf("expected 2 regex hits, got %d: %+v", len(res.Hits), res.Hits)
	}
	if res.Hits[0].Line != 1 || res.Hits[1].Line != 2 {
		t.Fatalf("unexpected hit lines: %+v", res.Hits)
	}

	_, err = SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:    `[unclosed`,
		UseRegex: true,
	})
	if err == nil {
		t.Fatalf("expected invalid regex error, got nil")
	}
}

func TestSearchWorkspaceContent_ExtFilterAndSkipDirsAndBinaryAndLargeFiles(t *testing.T) {
	dir := t.TempDir()
	// Normal text files
	writeTestFile(t, filepath.Join(dir, "src", "app.go"), []byte("const token = \"needle_match\"\n"))
	writeTestFile(t, filepath.Join(dir, "src", "app.ts"), []byte("export const x = 'needle_match'\n"))
	writeTestFile(t, filepath.Join(dir, "src", "readme.txt"), []byte("needle_match in txt\n"))

	// Skipped directories
	for _, skip := range []string{".git", "node_modules", "vendor", "dist", "target"} {
		writeTestFile(t, filepath.Join(dir, skip, "ignored.go"), []byte("needle_match\n"))
	}

	// Binary file with NUL bytes even with .txt extension
	binData := append([]byte("needle_match"), 0x00, 0x01, 0x02)
	writeTestFile(t, filepath.Join(dir, "src", "binary.txt"), binData)

	// Large file (> 2MB default limit)
	largeBuf := bytes.Repeat([]byte("a"), DefaultContentSearchMaxFileBytes+128)
	largeBuf = append(largeBuf, []byte("\nneedle_match\n")...)
	writeTestFile(t, filepath.Join(dir, "src", "huge.go"), largeBuf)

	folders := []WorkspaceFolder{{ID: "f1", Name: "proj", Path: dir}}

	// Without ext filter: only app.go, app.ts, readme.txt should match (skipping dirs, binary, >2MB)
	resAll, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query: "needle_match",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resAll.Hits) != 3 {
		t.Fatalf("expected 3 hits (skipping .git/node_modules/vendor/dist/target/binary/>2MB), got %d: %+v", len(resAll.Hits), resAll.Hits)
	}

	// With ext filter ".go,.ts"
	resExt, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:     "needle_match",
		ExtFilter: ".go, ts",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resExt.Hits) != 2 {
		t.Fatalf("expected 2 filtered hits (.go/.ts), got %d: %+v", len(resExt.Hits), resExt.Hits)
	}
	for _, h := range resExt.Hits {
		ext := strings.ToLower(filepath.Ext(h.RelPath))
		if ext != ".go" && ext != ".ts" {
			t.Fatalf("unexpected extension in filtered results: %s", h.RelPath)
		}
	}
}

func TestSearchWorkspaceContent_MaxResultsTruncationAndMultiFolder(t *testing.T) {
	d1 := t.TempDir()
	d2 := t.TempDir()

	var sb strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "line %d target_word here\n", i+1)
	}
	writeTestFile(t, filepath.Join(d1, "a.go"), []byte(sb.String()))
	writeTestFile(t, filepath.Join(d2, "b.go"), []byte(sb.String()))

	folders := []WorkspaceFolder{
		{ID: "f1", Name: "alpha", Path: d1},
		{ID: "f2", Name: "beta", Path: d2},
	}

	res, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:      "target_word",
		MaxResults: 15,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Hits) != 15 {
		t.Fatalf("expected 15 capped hits, got %d", len(res.Hits))
	}
	if !res.Truncated {
		t.Fatalf("expected Truncated=true when capping results")
	}
}

func TestSearchWorkspaceContent_ContextCancel(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.go"), []byte("hello\n"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := SearchWorkspaceContent(ctx, []WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}, ContentSearchOptions{
		Query: "hello",
	})
	if err == nil {
		t.Fatalf("expected context canceled error, got nil")
	}
}

func TestCollectAndFilterCachedWorkspaceFiles(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "app", "main.go"), []byte("package main\n"))
	writeTestFile(t, filepath.Join(dir, "app", "server_handler.go"), []byte("package main\n"))
	writeTestFile(t, filepath.Join(dir, "node_modules", "pkg", "index.js"), []byte("module.exports = {}\n"))

	folders := []WorkspaceFolder{{ID: "f1", Name: "deck", Path: dir}}
	idx := CollectWorkspaceFiles(context.Background(), folders, 500)
	if len(idx) != 2 {
		t.Fatalf("expected 2 indexed files (skipping node_modules), got %d: %+v", len(idx), idx)
	}

	hits := FilterCachedWorkspaceFiles(idx, "shandler", 10)
	if len(hits) != 1 || hits[0].FileName != "server_handler.go" {
		t.Fatalf("expected fuzzy match server_handler.go, got %+v", hits)
	}

	allHits := FilterCachedWorkspaceFiles(idx, "", 10)
	if len(allHits) != 2 {
		t.Fatalf("expected 2 hits for empty query, got %d", len(allHits))
	}
}
