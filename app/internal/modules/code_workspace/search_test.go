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

func TestSearchWorkspaceContent_LineAnchoredRegexAndNonASCII(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "doc.txt"), []byte("header\nstart_token middle\nend_token\n中文_Hello_测试\n"))

	folders := []WorkspaceFolder{{ID: "f1", Name: "doc", Path: dir}}

	resAnchor, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:    `^start_token`,
		UseRegex: true,
	})
	if err != nil {
		t.Fatalf("anchored regex error: %v", err)
	}
	if len(resAnchor.Hits) != 1 || resAnchor.Hits[0].Line != 2 || resAnchor.Hits[0].Col != 1 {
		t.Fatalf("expected 1 line-2 anchored hit, got %+v", resAnchor.Hits)
	}

	resEnd, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:    `end_token$`,
		UseRegex: true,
	})
	if err != nil {
		t.Fatalf("end-anchored regex error: %v", err)
	}
	if len(resEnd.Hits) != 1 || resEnd.Hits[0].Line != 3 {
		t.Fatalf("expected 1 line-3 end-anchored hit, got %+v", resEnd.Hits)
	}

	resCJK, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:         "中文_hello",
		CaseSensitive: false,
	})
	if err != nil {
		t.Fatalf("non-ASCII case-insensitive search error: %v", err)
	}
	if len(resCJK.Hits) != 1 || resCJK.Hits[0].Line != 4 {
		t.Fatalf("expected 1 non-ASCII hit on line 4, got %+v", resCJK.Hits)
	}
}

func TestParseWSLContentSearchStreamAndFileCollector(t *testing.T) {
	folder := WorkspaceFolder{ID: "f1", Name: "wsl_repo", Path: `\\wsl.localhost\Ubuntu\home\ssx\repo`}
	extFilter := parseContentSearchExtFilter(".go,.ts")

	// rg --vimgrep format: header + path:line:col:text
	rgOut := "__AD_TOOL__:rg\n" +
		"src/app.go:12:5:\tfmt.Println(\"needle\")\n" +
		"node_modules/pkg/a.ts:1:1:needle\n" +
		"src/ignore.md:3:1:needle\n" +
		"src/web.ts:7:10:const x = 'needle'\n"
	hits, filesScanned, truncated, sawHeader := parseWSLContentSearchStream(strings.NewReader(rgOut), 0, folder, nil, extFilter, nil, 10, nil)
	if !sawHeader || truncated || len(hits) != 2 || filesScanned != 2 {
		t.Fatalf("expected 2 filtered rg hits, got sawHeader=%v truncated=%v files=%d hits=%+v", sawHeader, truncated, filesScanned, hits)
	}
	if hits[0].hit.RelPath != "src/app.go" || hits[0].hit.Line != 12 || hits[0].hit.Col != 5 {
		t.Fatalf("unexpected first rg hit: %+v", hits[0])
	}
	if hits[1].hit.RelPath != "src/web.ts" || hits[1].hit.Line != 7 || hits[1].hit.Col != 10 {
		t.Fatalf("unexpected second rg hit: %+v", hits[1])
	}

	// git grep / grep format: header + path:line:text
	matcher, err := compileContentLineMatcher(ContentSearchOptions{Query: "needle", CaseSensitive: false})
	if err != nil {
		t.Fatalf("compileContentLineMatcher: %v", err)
	}
	grepOut := "__AD_TOOL__:git\nsrc/app.go:4:alpha NEEDLE beta\n"
	grepHits, _, truncated, sawHeader := parseWSLContentSearchStream(strings.NewReader(grepOut), 0, folder, matcher, extFilter, nil, 10, nil)
	if !sawHeader || truncated || len(grepHits) != 1 || grepHits[0].hit.Col != 7 {
		t.Fatalf("expected 1 grep hit at col 7, got sawHeader=%v truncated=%v hits=%+v", sawHeader, truncated, grepHits)
	}

	// WSL file list stream parser (newline-delimited)
	filesRaw := "./src/main.go\nnode_modules/a.js\n.git/config\nsrc/app.ts\n"
	collected, hitCap := parseWSLCollectedFilesStream(strings.NewReader(filesRaw), folder, 10, nil)
	if hitCap || len(collected) != 2 || collected[0].RelPath != "src/main.go" || collected[1].RelPath != "src/app.ts" {
		t.Fatalf("unexpected WSL collected files: hitCap=%v items=%+v", hitCap, collected)
	}
}

func TestFilterCachedWorkspaceFiles_TopKBoundedAndUnicode(t *testing.T) {
	items := make([]FileSearchHit, 0, 200)
	for i := 0; i < 190; i++ {
		rel := fmt.Sprintf("pkg/sub_%03d/other_file_%03d.go", i, i)
		items = append(items, FileSearchHit{
			FolderID:   "f1",
			FolderName: "repo",
			RelPath:    rel,
			FileName:   filepath.Base(rel),
		})
	}
	items = append(items,
		FileSearchHit{FolderID: "f1", FolderName: "repo", RelPath: "core/target.go", FileName: "target.go"},
		FileSearchHit{FolderID: "f1", FolderName: "repo", RelPath: "core/target_service.go", FileName: "target_service.go"},
		FileSearchHit{FolderID: "f1", FolderName: "repo", RelPath: "docs/设计_target.md", FileName: "设计_target.md"},
	)

	top := FilterCachedWorkspaceFiles(items, "target", 2)
	if len(top) != 2 {
		t.Fatalf("expected Top-2 results, got %d: %+v", len(top), top)
	}
	if top[0].FileName != "target.go" || top[1].FileName != "target_service.go" {
		t.Fatalf("unexpected Top-2 ordering: %+v", top)
	}

	cjk := FilterCachedWorkspaceFiles(items, "设计", 5)
	if len(cjk) != 1 || cjk[0].FileName != "设计_target.md" {
		t.Fatalf("expected Unicode file match, got %+v", cjk)
	}
}

func TestNaturalLess_EdgeCases(t *testing.T) {
	cases := [][2]string{
		{"file2.go", "file10.go"},
		{"file1.go", "file01.go"},
		{"Alpha", "alpha"},
		{"a", "b"},
		{"v1.2.3", "v1.10.0"},
		{"中文2", "中文10"},
	}
	for _, tc := range cases {
		if !NaturalLess(tc[0], tc[1]) {
			t.Errorf("expected NaturalLess(%q, %q) == true", tc[0], tc[1])
		}
		if NaturalLess(tc[1], tc[0]) {
			t.Errorf("expected NaturalLess(%q, %q) == false", tc[1], tc[0])
		}
	}
	if NaturalLess("same", "same") {
		t.Errorf("expected NaturalLess(same, same) == false")
	}
}
