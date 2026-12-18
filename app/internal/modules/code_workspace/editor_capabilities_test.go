package codews

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncodingDetectDecodeAndSaveRoundtrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	sampleCJK := "你好，AgentDeck 编辑器！\n第二行 UTF/GB 编码测试。\n"
	cases := []struct {
		name     string
		enc      string
		wantEnc  string
		content  string
		checkBOM []byte
	}{
		{name: "utf8.txt", enc: EncodingUTF8, wantEnc: EncodingUTF8, content: sampleCJK},
		{name: "utf8bom.txt", enc: EncodingUTF8BOM, wantEnc: EncodingUTF8BOM, content: sampleCJK, checkBOM: []byte{0xEF, 0xBB, 0xBF}},
		{name: "utf16le.txt", enc: EncodingUTF16LE, wantEnc: EncodingUTF16LE, content: sampleCJK, checkBOM: []byte{0xFF, 0xFE}},
		{name: "utf16be.txt", enc: EncodingUTF16BE, wantEnc: EncodingUTF16BE, content: sampleCJK, checkBOM: []byte{0xFE, 0xFF}},
		{name: "gb18030.txt", enc: EncodingGB18030, wantEnc: EncodingGB18030, content: sampleCJK},
		{name: "gbk.txt", enc: EncodingGBK, wantEnc: EncodingGB18030, content: sampleCJK}, // GBK auto-detects as compatible GB18030
	}

	for _, tc := range cases {
		p := filepath.Join(dir, tc.name)
		if _, err := SaveTextFileAtomicWithEncoding(p, tc.content, tc.enc); err != nil {
			t.Fatalf("save %s (%s): %v", tc.name, tc.enc, err)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read raw %s: %v", tc.name, err)
		}
		if len(tc.checkBOM) > 0 && !bytes.HasPrefix(raw, tc.checkBOM) {
			t.Fatalf("%s missing expected BOM %x (got %x)", tc.name, tc.checkBOM, raw[:min(len(raw), 4)])
		}
		res, err := ReadEditableTextFileWithEncoding(p, DefaultMaxEditableFileBytes, "")
		if err != nil {
			t.Fatalf("read %s: %v", tc.name, err)
		}
		if res.IsBinary || res.TooLarge {
			t.Fatalf("%s falsely marked binary=%v tooLarge=%v", tc.name, res.IsBinary, res.TooLarge)
		}
		if res.Encoding != tc.wantEnc {
			t.Fatalf("%s detected encoding=%q, want %q", tc.name, res.Encoding, tc.wantEnc)
		}
		if res.Content != tc.content {
			t.Fatalf("%s roundtrip content mismatch:\ngot:  %q\nwant: %q", tc.name, res.Content, tc.content)
		}
	}

	// Genuine binary payload with random NULs must still be classified as binary.
	binPath := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 0x50, 0x4E, 0x47, 0x00, 0x00, 0x00, 0x0D, 0xFF, 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	binRes, err := ReadEditableTextFileWithEncoding(binPath, DefaultMaxEditableFileBytes, "")
	if err != nil {
		t.Fatalf("read binary: %v", err)
	}
	if !binRes.IsBinary {
		t.Fatalf("expected binary file to be flagged IsBinary=true")
	}

	// Explicit Shift-JIS roundtrip.
	jpPath := filepath.Join(dir, "sjis.txt")
	jpText := "日本語シフトJISテスト\n"
	if _, err := SaveTextFileAtomicWithEncoding(jpPath, jpText, EncodingShiftJIS); err != nil {
		t.Fatalf("save sjis: %v", err)
	}
	jpRes, err := ReadEditableTextFileWithEncoding(jpPath, DefaultMaxEditableFileBytes, EncodingShiftJIS)
	if err != nil || jpRes.Content != jpText {
		t.Fatalf("reopen sjis mismatch: err=%v got=%q", err, jpRes.Content)
	}
}

func TestReadLargeFilePreviewSliceHeadAndTail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "huge.log")
	var b strings.Builder
	b.WriteString("HEADER_LINE_0001\n")
	chunk := strings.Repeat("日志记录-alpha-beta-0123456789\n", 100)
	for i := 0; i < 40; i++ {
		b.WriteString(chunk)
	}
	b.WriteString("FOOTER_LINE_9999\n")
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	headRes, err := ReadLargeFilePreviewSlice(p, 4096, false, "")
	if err != nil {
		t.Fatalf("head slice: %v", err)
	}
	if !headRes.TruncatedPreview || headRes.PreviewMode != "head" {
		t.Fatalf("expected head truncated preview, got %+v", headRes)
	}
	if !strings.HasPrefix(headRes.Content, "HEADER_LINE_0001\n") {
		t.Fatalf("head slice missing header: %q", headRes.Content[:min(len(headRes.Content), 40)])
	}

	tailRes, err := ReadLargeFilePreviewSlice(p, 4096, true, "")
	if err != nil {
		t.Fatalf("tail slice: %v", err)
	}
	if !tailRes.TruncatedPreview || tailRes.PreviewMode != "tail" {
		t.Fatalf("expected tail truncated preview, got %+v", tailRes)
	}
	if !strings.HasSuffix(tailRes.Content, "FOOTER_LINE_9999\n") {
		t.Fatalf("tail slice missing footer")
	}
}

func TestAnalyzeDocumentDiagnosticsMultiLanguage(t *testing.T) {
	t.Parallel()

	// 1. Go syntax error + TODO hint
	goDiags := AnalyzeDocumentDiagnostics("main.go", "package main\n// TODO: clean up\nfunc bad( {\n}\n")
	hasErr, hasHint := false, false
	for _, d := range goDiags {
		if d.Severity == DiagnosticError && d.Source == "go/parser" {
			hasErr = true
		}
		if d.Severity == DiagnosticHint && strings.Contains(d.Message, "TODO") {
			hasHint = true
		}
	}
	if !hasErr || !hasHint {
		t.Fatalf("expected Go syntax error + TODO hint, got %+v", goDiags)
	}

	// 2. JSONC comments & trailing comma valid, broken JSONC reports error
	validJSONC := "{\n  // comment\n  \"a\": 1,\n  /* block */\n}\n"
	if ds := AnalyzeDocumentDiagnostics("tsconfig.json", validJSONC); len(ds) != 0 {
		t.Fatalf("expected valid tsconfig.json JSONC to have 0 diagnostics, got %+v", ds)
	}
	if ds := AnalyzeDocumentDiagnostics("broken.json", "{\n  \"a\": \n}\n"); len(ds) == 0 || ds[0].Severity != DiagnosticError {
		t.Fatalf("expected JSON syntax error, got %+v", ds)
	}

	// 3. TOML / YAML / XML syntax errors
	if ds := AnalyzeDocumentDiagnostics("cfg.toml", "key = [1, 2\n"); len(ds) == 0 || ds[0].Severity != DiagnosticError {
		t.Fatalf("expected TOML error, got %+v", ds)
	}
	if ds := AnalyzeDocumentDiagnostics("cfg.yaml", "a: [1, 2\n"); len(ds) == 0 || ds[0].Severity != DiagnosticError {
		t.Fatalf("expected YAML error, got %+v", ds)
	}
	if ds := AnalyzeDocumentDiagnostics("doc.xml", "<root><open></root>"); len(ds) == 0 || ds[0].Severity != DiagnosticError {
		t.Fatalf("expected XML error, got %+v", ds)
	}

	// 4. Generic bracket mismatch in TypeScript
	if ds := AnalyzeDocumentDiagnostics("app.ts", "function ok() {\n  const x = (1 + 2;\n}\n"); len(ds) == 0 || ds[0].Severity != DiagnosticError {
		t.Fatalf("expected TS bracket error, got %+v", ds)
	}
}

func TestWorkspaceSymbolsDefinitionHoverCompletionsAndMRUQuickOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fileA := filepath.Join(dir, "service.go")
	fileB := filepath.Join(dir, "handler.go")
	srcA := "package demo\n\ntype OrderRouter struct{}\n\nfunc DispatchOrder(id string) error {\n\treturn nil\n}\n"
	srcB := "package demo\n\nfunc HandleRequest() {\n\t_ = DispatchOrder(\"42\")\n}\n"
	if err := os.WriteFile(fileA, []byte(srcA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte(srcB), 0o644); err != nil {
		t.Fatal(err)
	}

	// QuickOpen '#' mode parsing
	parsed := ParseQuickOpenQuery("#Dispatch")
	if parsed.Mode != QuickOpenModeWorkspaceSymbol || parsed.Query != "Dispatch" {
		t.Fatalf("unexpected ParseQuickOpenQuery(#Dispatch): %+v", parsed)
	}

	folders := []WorkspaceFolder{{ID: "f1", Name: "demo", Path: dir}}
	files := CollectWorkspaceFiles(context.Background(), folders, 200)

	// Workspace symbols search
	syms := CollectWorkspaceSymbols(context.Background(), files, "Dispatch", 20)
	if len(syms) == 0 || syms[0].Symbol.Name != "DispatchOrder" {
		t.Fatalf("expected DispatchOrder in workspace symbols, got %+v", syms)
	}

	// Extract word + Go to Definition + Hover from handler.go call site
	off := strings.Index(srcB, "DispatchOrder") + 3
	word, s0, s1 := ExtractWordAtOffset(srcB, off)
	if word != "DispatchOrder" || srcB[s0:s1] != "DispatchOrder" {
		t.Fatalf("ExtractWordAtOffset got (%q, %d, %d)", word, s0, s1)
	}
	defs := ResolveDefinitionCandidates(context.Background(), fileB, srcB, word, files, 10)
	if len(defs) != 1 || filepath.Clean(defs[0].AbsPath) != filepath.Clean(fileA) || defs[0].Line != 5 {
		t.Fatalf("unexpected definition candidates: %+v", defs)
	}
	hover, ok := BuildHoverInfo(fileB, srcB, off, defs)
	if !ok || !strings.Contains(hover.Title, "DispatchOrder") || !strings.Contains(hover.Preview, "func DispatchOrder") {
		t.Fatalf("unexpected hover info: ok=%v %+v", ok, hover)
	}

	// Completions
	docSyms := ExtractDocumentSymbols("service.go", srcA)
	cands := CollectEditorCompletions("service.go", srcA, len(srcA), "Dis", docSyms, 20)
	foundDisp := false
	for _, c := range cands {
		if c.Label == "DispatchOrder" {
			foundDisp = true
			break
		}
	}
	if !foundDisp {
		t.Fatalf("expected DispatchOrder in completions, got %+v", cands)
	}

	// MRU Quick Open pinning external recent file at top
	extFile := filepath.Join(t.TempDir(), "notes.md")
	_ = os.WriteFile(extFile, []byte("# notes"), 0o644)
	hits := FilterQuickOpenWithRecent(files, []string{extFile, fileB}, folders, "", 20)
	if len(hits) < 2 || filepath.Clean(hits[0].AbsPath) != filepath.Clean(extFile) || filepath.Clean(hits[1].AbsPath) != filepath.Clean(fileB) {
		t.Fatalf("expected MRU recent files pinned first, got %+v", hits)
	}
}
