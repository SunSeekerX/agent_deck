package codews

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSearchWorkspaceContent_WholeWordExcludeAndScopeDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "src", "app.go"), []byte("package src\n\nfunc run() {}\nfunc runner() {}\n"))
	writeTestFile(t, filepath.Join(dir, "src", "generated.min.js"), []byte("function run(){}\n"))
	writeTestFile(t, filepath.Join(dir, "vendor_custom", "lib.go"), []byte("package v\nfunc run() {}\n"))
	writeTestFile(t, filepath.Join(dir, "other", "other.go"), []byte("package other\nfunc run() {}\n"))

	folders := []WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}

	// 1. WholeWord matches "run" but NOT "runner"
	resWW, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:     "run",
		WholeWord: true,
	})
	if err != nil {
		t.Fatalf("WholeWord search failed: %v", err)
	}
	for _, h := range resWW.Hits {
		if strings.Contains(h.LineText, "runner") {
			t.Fatalf("WholeWord matched substring inside 'runner': %+v", h)
		}
	}
	if len(resWW.Hits) != 4 {
		t.Fatalf("expected 4 whole-word hits across all files, got %d: %+v", len(resWW.Hits), resWW.Hits)
	}

	// 2. ExcludeFilter filters glob (*.min.js) and directory (vendor_custom)
	resEx, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:         "run",
		WholeWord:     true,
		ExcludeFilter: "*.min.js, vendor_custom",
	})
	if err != nil {
		t.Fatalf("ExcludeFilter search failed: %v", err)
	}
	if len(resEx.Hits) != 2 {
		t.Fatalf("expected 2 hits after exclude filter, got %d: %+v", len(resEx.Hits), resEx.Hits)
	}

	// 3. ScopeDir restricts search to src/ only
	resScope, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:         "run",
		WholeWord:     true,
		ExcludeFilter: "*.min.js",
		ScopeDir:      filepath.Join(dir, "src"),
	})
	if err != nil {
		t.Fatalf("ScopeDir search failed: %v", err)
	}
	if len(resScope.Hits) != 1 || filepath.Base(resScope.Hits[0].AbsPath) != "app.go" {
		t.Fatalf("expected 1 hit inside src/app.go, got %+v", resScope.Hits)
	}
}

func TestReplaceInText_LiteralWholeWordRegexAndCRLF(t *testing.T) {
	t.Parallel()

	// Whole-word case-insensitive replacement preserving CRLF
	src := "foo FooBar FOO\r\nfoo_baz foo\r\n"
	out, cnt, err := ReplaceInText(src, ContentSearchOptions{
		Query:     "foo",
		WholeWord: true,
	}, "qux")
	if err != nil {
		t.Fatalf("ReplaceInText whole-word failed: %v", err)
	}
	if cnt != 3 {
		t.Fatalf("expected 3 whole-word replacements, got %d (out=%q)", cnt, out)
	}
	want := "qux FooBar qux\r\nfoo_baz qux\r\n"
	if out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}

	// Regex capture group replacement ($1)
	rxSrc := "id=101\nid=202\n"
	rxOut, rxCnt, err := ReplaceInText(rxSrc, ContentSearchOptions{
		Query:    `id=(\d+)`,
		UseRegex: true,
	}, "user_$1")
	if err != nil {
		t.Fatalf("ReplaceInText regex failed: %v", err)
	}
	if rxCnt != 2 || rxOut != "user_101\nuser_202\n" {
		t.Fatalf("regex replace got cnt=%d out=%q", rxCnt, rxOut)
	}
}

func TestReplaceWorkspaceFiles_AtomicAndSkipDirty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cleanFile := filepath.Join(dir, "clean.txt")
	dirtyFile := filepath.Join(dir, "dirty.txt")
	writeTestFile(t, cleanFile, []byte("alpha beta\nalpha\n"))
	writeTestFile(t, dirtyFile, []byte("alpha untouched\n"))

	skip := map[string]bool{
		strings.ToLower(filepath.Clean(dirtyFile)): true,
	}
	res, err := ReplaceWorkspaceFiles(context.Background(), []string{cleanFile, dirtyFile}, ContentSearchOptions{
		Query:     "alpha",
		WholeWord: true,
	}, "omega", skip)
	if err != nil {
		t.Fatalf("ReplaceWorkspaceFiles error: %v", err)
	}
	if res.FilesModified != 1 || res.TotalReplacements != 2 {
		t.Fatalf("unexpected replace result: %+v", res)
	}
	gotClean, _ := os.ReadFile(cleanFile)
	if string(gotClean) != "omega beta\nomega\n" {
		t.Fatalf("cleanFile content = %q", string(gotClean))
	}
	gotDirty, _ := os.ReadFile(dirtyFile)
	if string(gotDirty) != "alpha untouched\n" {
		t.Fatalf("dirtyFile should not be overwritten on disk, got %q", string(gotDirty))
	}
}

func TestExtractDocumentSymbolsAndStickyScroll(t *testing.T) {
	t.Parallel()

	goSrc := strings.Join([]string{
		"package demo",
		"",
		"type Service struct {",
		"\tname string",
		"}",
		"",
		"func (s *Service) Handle(x int) error {",
		"\tif x > 0 {",
		"\t\treturn nil",
		"\t}",
		"\treturn nil",
		"}",
		"",
		"func Helper() {}",
	}, "\n")
	syms := ExtractDocumentSymbols("service.go", goSrc)
	if len(syms) < 3 {
		t.Fatalf("expected >= 3 Go symbols, got %+v", syms)
	}
	if syms[0].Name != "Service" || syms[0].Line != 3 || syms[0].EndLine != 5 {
		t.Fatalf("unexpected first Go symbol: %+v", syms[0])
	}
	if syms[1].Name != "Handle" || syms[1].Line != 7 || syms[1].EndLine != 12 {
		t.Fatalf("unexpected second Go symbol: %+v", syms[1])
	}

	// Sticky scroll at line 9 should pin Handle (lines 7..12)
	sticky := ComputeStickyScrollContext(syms, 9, 4)
	if len(sticky) != 1 || sticky[0].Name != "Handle" {
		t.Fatalf("expected sticky scroll [Handle] at line 9, got %+v", sticky)
	}

	// FilterDocumentSymbols matches subsequence / case-insensitive
	filtered := FilterDocumentSymbols(syms, "hdl", 10)
	if len(filtered) != 1 || filtered[0].Name != "Handle" {
		t.Fatalf("expected FilterDocumentSymbols('hdl') -> [Handle], got %+v", filtered)
	}

	// Markdown headings hierarchy & sticky scroll
	mdSrc := "# Top\nintro\n## Section A\nline1\nline2\n### Sub A1\ndetail1\ndetail2\n## Section B\nend\n"
	mdSyms := ExtractDocumentSymbols("README.md", mdSrc)
	if len(mdSyms) != 4 {
		t.Fatalf("expected 4 Markdown headings, got %+v", mdSyms)
	}
	mdSticky := ComputeStickyScrollContext(mdSyms, 7, 4)
	if len(mdSticky) != 3 || mdSticky[0].Name != "Top" || mdSticky[1].Name != "Section A" || mdSticky[2].Name != "Sub A1" {
		t.Fatalf("unexpected Markdown sticky stack at line 7: %+v", mdSticky)
	}

	// Python & TypeScript
	pySyms := ExtractDocumentSymbols("worker.py", "class Worker:\n    def run(self):\n        return 1\n\ndef main():\n    pass\n")
	if len(pySyms) < 3 {
		t.Fatalf("expected >=3 Python symbols, got %+v", pySyms)
	}
	tsSyms := ExtractDocumentSymbols("app.ts", "export interface Config {\n  host: string\n}\nexport async function boot() {\n  return 1\n}\n")
	if len(tsSyms) < 2 {
		t.Fatalf("expected >=2 TS symbols, got %+v", tsSyms)
	}
	jsonSyms := ExtractDocumentSymbols("pkg.json", "{\n  \"name\": \"demo\",\n  \"scripts\": {\n    \"build\": \"go build\"\n  },\n  \"dependencies\": {\n    \"mygo\": \"1.0\"\n  }\n}\n")
	if len(jsonSyms) < 2 {
		t.Fatalf("expected >=2 JSON symbols, got %+v", jsonSyms)
	}
}

func TestParseQuickOpenQuery_AllModes(t *testing.T) {
	t.Parallel()

	pCmd := ParseQuickOpenQuery(">Format Document")
	if pCmd.Mode != QuickOpenModeCommand || pCmd.Query != "Format Document" {
		t.Fatalf("command mode mismatch: %+v", pCmd)
	}
	pSym := ParseQuickOpenQuery("@Handle")
	if pSym.Mode != QuickOpenModeSymbol || pSym.Query != "Handle" {
		t.Fatalf("symbol mode mismatch: %+v", pSym)
	}
	pLine := ParseQuickOpenQuery(":42:9")
	if pLine.Mode != QuickOpenModeLine || !pLine.HasLineCol || pLine.Line != 42 || pLine.Col != 9 {
		t.Fatalf("line mode mismatch: %+v", pLine)
	}
	pFileLine := ParseQuickOpenQuery("internal/view.go:120:4")
	if pFileLine.Mode != QuickOpenModeFile || pFileLine.Query != "internal/view.go" || !pFileLine.HasLineCol || pFileLine.Line != 120 || pFileLine.Col != 4 {
		t.Fatalf("file:line:col mode mismatch: %+v", pFileLine)
	}
	pWinPath := ParseQuickOpenQuery(`D:\code\main.go:15`)
	if pWinPath.Mode != QuickOpenModeFile || pWinPath.Query != `D:\code\main.go` || !pWinPath.HasLineCol || pWinPath.Line != 15 || pWinPath.Col != 1 {
		t.Fatalf("windows drive path with :line mismatch: %+v", pWinPath)
	}
	// Bare Windows drive path without :line must stay untouched
	pWinBare := ParseQuickOpenQuery(`D:\code\main.go`)
	if pWinBare.Mode != QuickOpenModeFile || pWinBare.Query != `D:\code\main.go` || pWinBare.HasLineCol {
		t.Fatalf("bare windows drive path misparsed: %+v", pWinBare)
	}
}

func TestLineEndingsSaveCleanupAndFormat(t *testing.T) {
	t.Parallel()

	if got := DetectLineEnding("a\r\nb\r\n"); got != "CRLF" {
		t.Fatalf("DetectLineEnding CRLF = %q", got)
	}
	if got := DetectLineEnding("a\nb\n"); got != "LF" {
		t.Fatalf("DetectLineEnding LF = %q", got)
	}
	if got := ConvertLineEnding("a\nb\n", "CRLF"); got != "a\r\nb\r\n" {
		t.Fatalf("ConvertLineEnding to CRLF = %q", got)
	}
	if got := ConvertLineEnding("a\r\nb\r\n", "LF"); got != "a\nb\n" {
		t.Fatalf("ConvertLineEnding to LF = %q", got)
	}

	cleaned := ApplySaveCleanup("line1   \nline2\t ", true, true, "LF")
	if cleaned != "line1\nline2\n" {
		t.Fatalf("ApplySaveCleanup = %q", cleaned)
	}

	// Built-in zero-subprocess JSON formatting
	out, tool, changed, err := FormatDocumentContent(context.Background(), "config.json", `{"b":2,"a":1}`)
	if err != nil || tool != "JSON" || !changed {
		t.Fatalf("JSON format unexpected: tool=%q changed=%v err=%v", tool, changed, err)
	}
	if !strings.Contains(out, "\n  \"b\": 2") {
		t.Fatalf("unexpected formatted JSON:\n%s", out)
	}

	// Invalid JSON returns error
	if _, _, _, err := FormatDocumentContent(context.Background(), "broken.json", `{"a":`); err == nil {
		t.Fatal("expected error for malformed JSON")
	}

	// Unknown extension falls back safely to whitespace trim + final newline
	txtOut, txtTool, txtChanged, txtErr := FormatDocumentContent(context.Background(), "notes.unknownext", "hello   \nworld  ")
	if txtErr != nil || txtTool != "trim" || !txtChanged || txtOut != "hello\nworld\n" {
		t.Fatalf("fallback trim unexpected: tool=%q changed=%v err=%v out=%q", txtTool, txtChanged, txtErr, txtOut)
	}
}

func TestWholeWordUnicodeRegexZeroWidthAndMiddleDoubleStarGlob(t *testing.T) {
	t.Parallel()

	// 1. Unicode CJK whole-word + regex match & replace
	uOut, uCnt, uErr := ReplaceInText("你好 世界 你好吗\n", ContentSearchOptions{
		Query:     "你好",
		UseRegex:  true,
		WholeWord: true,
	}, "您好")
	if uErr != nil || uCnt != 1 || uOut != "您好 世界 你好吗\n" {
		t.Fatalf("Unicode whole-word regex got cnt=%d err=%v out=%q", uCnt, uErr, uOut)
	}

	// 2. Zero-width regex line anchor replacement (^ and $)
	zOut, zCnt, zErr := ReplaceInText("one\ntwo\n", ContentSearchOptions{
		Query:    "^",
		UseRegex: true,
	}, "> ")
	if zErr != nil || zCnt != 2 || zOut != "> one\n> two\n" {
		t.Fatalf("Zero-width ^ replace got cnt=%d err=%v out=%q", zCnt, zErr, zOut)
	}
	eOut, eCnt, eErr := ReplaceInText("one\ntwo\n", ContentSearchOptions{
		Query:    "$",
		UseRegex: true,
	}, ";")
	if eErr != nil || eCnt != 2 || eOut != "one;\ntwo;\n" {
		t.Fatalf("Zero-width $ replace got cnt=%d err=%v out=%q", eCnt, eErr, eOut)
	}

	// 3. Middle "**" recursive exclude glob (src/**/generated.go matches 0, 1, 2+ nested dirs)
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "src", "generated.go"), []byte("targetToken\n"))
	writeTestFile(t, filepath.Join(dir, "src", "a", "b", "generated.go"), []byte("targetToken\n"))
	writeTestFile(t, filepath.Join(dir, "src", "a", "b", "keep.go"), []byte("targetToken\n"))

	folders := []WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	res, err := SearchWorkspaceContent(context.Background(), folders, ContentSearchOptions{
		Query:         "targetToken",
		ExcludeFilter: "src/**/generated.go",
	})
	if err != nil {
		t.Fatalf("middle ** exclude search error: %v", err)
	}
	if len(res.Hits) != 1 || filepath.Base(res.Hits[0].AbsPath) != "keep.go" {
		t.Fatalf("expected only keep.go after excluding src/**/generated.go, got %+v", res.Hits)
	}
}

func TestJSONFormattingIdempotent(t *testing.T) {
	t.Parallel()

	out1, tool1, changed1, err1 := FormatDocumentContent(context.Background(), "demo.json", "{}\n")
	if err1 != nil || tool1 != "JSON" || changed1 || out1 != "{}\n" {
		t.Fatalf("first format of clean JSON = (%q, %q, %v, %v), want ({}\\n, JSON, false, nil)", out1, tool1, changed1, err1)
	}
	out2, _, changed2, err2 := FormatDocumentContent(context.Background(), "demo.json", out1)
	if err2 != nil || changed2 || out2 != "{}\n" {
		t.Fatalf("second format must be idempotent, got (%q, changed=%v, err=%v)", out2, changed2, err2)
	}
}

func TestFormatterWorkingDirectoryAndFullPath(t *testing.T) {
	binDir := t.TempDir()
	projDir := t.TempDir()
	targetFile := filepath.Join(projDir, "nested", "app.ts")
	writeTestFile(t, targetFile, []byte("const x=1\n"))

	if runtime.GOOS == "windows" {
		shim := filepath.Join(binDir, "prettier.cmd")
		script := "@echo off\r\necho CWD=%CD%\r\necho ARGS=%*\r\n"
		if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		shim := filepath.Join(binDir, "prettier")
		script := "#!/bin/sh\necho \"CWD=$(pwd)\"\necho \"ARGS=$*\"\n"
		if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, tool, _, err := FormatDocumentContent(context.Background(), targetFile, "const x=1\n")
	if err != nil {
		t.Fatalf("FormatDocumentContent with fake prettier failed: %v", err)
	}
	if tool != "prettier" {
		t.Fatalf("expected tool=prettier, got %q", tool)
	}
	wantDir := filepath.Dir(targetFile)
	if !strings.Contains(strings.ToLower(out), strings.ToLower("CWD="+wantDir)) {
		t.Fatalf("formatter ran in wrong cwd: want %q, got output:\n%s", wantDir, out)
	}
	if !strings.Contains(strings.ToLower(out), strings.ToLower(targetFile)) {
		t.Fatalf("formatter did not receive full file path %q, got output:\n%s", targetFile, out)
	}
}
