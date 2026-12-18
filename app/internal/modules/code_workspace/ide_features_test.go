package codews

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResolveEditorConfigHierarchyGlobAndUnset(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	sub := filepath.Join(root, "pkg", "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	rootEC := `
root = true

[*]
indent_style = space
indent_size = 4
end_of_line = lf
charset = utf-8
trim_trailing_whitespace = true
insert_final_newline = true
max_line_length = 120

[*.{ts,tsx}]
indent_size = 2

[*.go]
indent_style = tab
tab_width = 4
indent_size = tab
`
	if err := os.WriteFile(filepath.Join(root, ".editorconfig"), []byte(rootEC), 0o644); err != nil {
		t.Fatal(err)
	}

	subEC := `
[*.tsx]
end_of_line = crlf
max_line_length = unset
`
	if err := os.WriteFile(filepath.Join(sub, ".editorconfig"), []byte(subEC), 0o644); err != nil {
		t.Fatal(err)
	}

	goProps := ResolveEditorConfig(filepath.Join(root, "main.go"))
	if !goProps.Matched || goProps.IndentStyle != "tab" || goProps.TabWidth != 4 || goProps.IndentSize != 4 || goProps.EndOfLine != "LF" {
		t.Fatalf("unexpected go props: %+v", goProps)
	}
	if !goProps.HasTrimTrailing || !goProps.TrimTrailingWhitespace || !goProps.HasInsertFinalNewline || !goProps.InsertFinalNewline || goProps.MaxLineLength != 120 {
		t.Fatalf("unexpected go flags: %+v", goProps)
	}

	tsxProps := ResolveEditorConfig(filepath.Join(sub, "App.tsx"))
	if !tsxProps.Matched || tsxProps.IndentStyle != "space" || tsxProps.IndentSize != 2 || tsxProps.EndOfLine != "CRLF" {
		t.Fatalf("unexpected tsx props: %+v", tsxProps)
	}
	if tsxProps.MaxLineLength != 0 {
		t.Fatalf("expected max_line_length unset -> 0, got %d", tsxProps.MaxLineLength)
	}
	if len(tsxProps.SourceFiles) != 2 {
		t.Fatalf("expected 2 merged .editorconfig sources, got %v", tsxProps.SourceFiles)
	}

	// Remote SSH URI must short-circuit cleanly with zero fs access
	if p := ResolveEditorConfig("ssh://prod/etc/nginx.conf"); p.Matched {
		t.Fatalf("expected ssh URI not to match local editorconfig")
	}
}

func TestLocalHistoryVerifiesDuplicateSnapshotData(t *testing.T) {
	t.Parallel()
	for _, corrupt := range []bool{false, true} {
		dir := t.TempDir()
		store := NewLocalHistoryStore(filepath.Join(dir, "history"), 30, 50)
		file := filepath.Join(dir, "source.go")
		entry, created, err := store.RecordSnapshotWithMeta(file, "dirty", "before_save", EncodingUTF8, "LF")
		if !created || err != nil {
			t.Fatalf("seed: %v", err)
		}
		blob := filepath.Join(store.bucketDirForPath(file), entry.ID+".gz")
		if corrupt {
			other, _, err := store.RecordSnapshotWithMeta(file+"2", "different body", "manual", EncodingUTF8, "LF")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(store.bucketDirForPath(file+"2"), other.ID+".gz"))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(blob, raw, 0600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(blob); err != nil {
			t.Fatal(err)
		}
		if _, err = store.ReadSnapshot(file, entry.ID); err == nil {
			t.Fatal("expected unreadable history")
		}
		if _, _, err = store.RecordSnapshotWithMeta(file, "dirty", "before_save", EncodingUTF8, "LF"); err == nil {
			t.Fatal("invalid blob acknowledged as a valid backup")
		}
	}
}

func TestSnippetsBuiltinAndVSCodeJSONC(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	raw := `{
		// User custom JSONC snippet
		"HTTP Handler": {
			"prefix": ["httph", "hfunc"],
			"scope": "go",
			"body": [
				"func ${1:handle}(w http.ResponseWriter, r *http.Request) {",
				"\t$0",
				"}"
			],
			"description": "Custom HTTP handler"
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "custom.code-snippets"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	matches := CollectMatchingSnippets("server.go", "iferr", []string{dir}, 10)
	if len(matches) == 0 || matches[0].Prefix != "iferr" {
		t.Fatalf("expected builtin go iferr snippet first, got %+v", matches)
	}

	custom := CollectMatchingSnippets("server.go", "httph", []string{dir}, 10)
	if len(custom) == 0 || custom[0].Prefix != "httph" || !strings.Contains(custom[0].Body, "http.ResponseWriter") {
		t.Fatalf("expected custom JSONC snippet, got %+v", custom)
	}

	// Scoped to Go should not match Python
	pyCustom := CollectMatchingSnippets("script.py", "httph", []string{dir}, 10)
	for _, s := range pyCustom {
		if s.Prefix == "httph" {
			t.Fatalf("go-scoped snippet should not leak into python files")
		}
	}
}

func TestEmmetHTMLJSXAndCSSExpansion(t *testing.T) {
	t.Parallel()
	exp, ok := ExpandEmmet("index.html", "div.card>ul>li.item$*3{Row $}")
	if !ok {
		t.Fatalf("expected HTML emmet expansion")
	}
	if !strings.Contains(exp.Preview, `<div class="card">`) ||
		!strings.Contains(exp.Preview, `<li class="item1">Row 1</li>`) ||
		!strings.Contains(exp.Preview, `<li class="item3">Row 3</li>`) {
		t.Fatalf("unexpected HTML emmet output:\n%s", exp.Preview)
	}

	jsxExp, ok := ExpandEmmet("App.tsx", "section#hero.flex.gap>input")
	if !ok {
		t.Fatalf("expected JSX emmet expansion")
	}
	if !strings.Contains(jsxExp.Preview, `className="flex gap"`) || !strings.Contains(jsxExp.Preview, `<input type="text" />`) {
		t.Fatalf("unexpected JSX emmet output:\n%s", jsxExp.Preview)
	}

	css1, ok := ExpandEmmet("styles.css", "df")
	if !ok || css1.Preview != "display: flex;" {
		t.Fatalf("unexpected df expansion: %+v %v", css1, ok)
	}
	css2, ok := ExpandEmmet("styles.scss", "m10-20")
	if !ok || css2.Preview != "margin: 10px 20px;" {
		t.Fatalf("unexpected m10-20 expansion: %+v %v", css2, ok)
	}
	css3, ok := ExpandEmmet("styles.css", "w100p")
	if !ok || css3.Preview != "width: 100%;" {
		t.Fatalf("unexpected w100p expansion: %+v %v", css3, ok)
	}

	tok, s, e := ExtractEmmetTokenAtOffset("index.html", "  ul>li*2", len("  ul>li*2"))
	if tok != "ul>li*2" || s != 2 || e != 9 {
		t.Fatalf("unexpected extracted emmet token: %q [%d,%d]", tok, s, e)
	}
}

func applyVimEditsForTest(text string, edits []VimEdit) string {
	out := text
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		out = out[:e.Start] + e.Text + out[e.End:]
	}
	return out
}

func TestVimEngineMotionsOperatorsTextObjectsAndExCommands(t *testing.T) {
	t.Parallel()
	v := NewVimState()
	doc := "hello \"world\" foo\nsecond line\nthird line\n"
	anchor, head := 0, 0

	// 1. f" then di" deletes inside quotes
	res := v.HandleKey(doc, anchor, head, "", "f", false)
	if !res.Consumed {
		t.Fatalf("f should be consumed")
	}
	res = v.HandleKey(doc, anchor, head, "", `"`, false)
	if !res.SetCursor || doc[res.CursorHead] != '"' {
		t.Fatalf("f\" should jump to opening quote, got %d (%q)", res.CursorHead, doc[res.CursorHead])
	}
	anchor, head = res.CursorAnchor, res.CursorHead
	// Move inside quotes with l
	res = v.HandleKey(doc, anchor, head, "", "l", false)
	anchor, head = res.CursorAnchor, res.CursorHead
	// di"
	v.HandleKey(doc, anchor, head, "", "d", false)
	v.HandleKey(doc, anchor, head, "", "i", false)
	res = v.HandleKey(doc, anchor, head, "", `"`, false)
	doc = applyVimEditsForTest(doc, res.Edits)
	if !strings.HasPrefix(doc, "hello \"\" foo\n") {
		t.Fatalf("di\" failed, got %q", doc)
	}
	if v.RegisterText != "world" {
		t.Fatalf("expected yanked deleted register 'world', got %q", v.RegisterText)
	}

	// 2. dd deletes line and p pastes below
	anchor, head = 0, 0
	v.HandleKey(doc, anchor, head, "", "d", false)
	res = v.HandleKey(doc, anchor, head, "", "d", false)
	doc = applyVimEditsForTest(doc, res.Edits)
	if !strings.HasPrefix(doc, "second line\n") {
		t.Fatalf("dd failed, got %q", doc)
	}
	res = v.HandleKey(doc, 0, 0, "", "p", false)
	doc = applyVimEditsForTest(doc, res.Edits)
	if !strings.Contains(doc, "second line\nhello \"\" foo\n") {
		t.Fatalf("p after dd failed, got %q", doc)
	}

	// 3. Insert mode and Escape back to Normal
	v.HandleKey(doc, 0, 0, "", "i", false)
	if v.Mode != VimInsert {
		t.Fatalf("expected VimInsert mode")
	}
	if r := v.HandleKey(doc, 0, 0, "", "a", false); r.Consumed {
		t.Fatalf("Insert mode should pass character keys through to editor")
	}
	v.HandleKey(doc, 2, 2, "esc", "", false)
	if v.Mode != VimNormal {
		t.Fatalf("expected Esc to return to VimNormal")
	}

	// 4. Ex command :wq and :42
	v.HandleKey(doc, 0, 0, "", ":", false)
	v.HandleKey(doc, 0, 0, "", "w", false)
	v.HandleKey(doc, 0, 0, "", "q", false)
	res = v.HandleKey(doc, 0, 0, "enter", "", false)
	if res.ExCommand == nil || res.ExCommand.Kind != "save_quit" {
		t.Fatalf("expected save_quit ex command, got %+v", res.ExCommand)
	}
	if ex := ParseVimExCommand("42"); ex.Kind != "goto_line" || ex.Line != 42 {
		t.Fatalf("expected goto_line 42, got %+v", ex)
	}
}

func TestLocalHistoryStoreRecordDedupeReadPruneAndDelete(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewLocalHistoryStore(root, 30, 3)
	filePath := filepath.Join(root, "demo.go")

	e1, ok1, err := store.RecordSnapshot(filePath, "package main\n// v1\n", "save")
	if err != nil || !ok1 {
		t.Fatalf("record v1 failed: ok=%v err=%v", ok1, err)
	}
	// Identical content must be deduplicated
	_, okDup, err := store.RecordSnapshot(filePath, "package main\n// v1\n", "save")
	if err != nil || okDup {
		t.Fatalf("expected duplicate content to be skipped: ok=%v err=%v", okDup, err)
	}

	time.Sleep(2 * time.Millisecond)
	e2, ok2, err := store.RecordSnapshot(filePath, "package main\n// v2\n", "save")
	if err != nil || !ok2 {
		t.Fatalf("record v2 failed: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	_, _, err = store.RecordSnapshot(filePath, "package main\n// v3\n", "before_save")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	e4, _, err := store.RecordSnapshot(filePath, "package main\n// v4\n", "restore")
	if err != nil {
		t.Fatal(err)
	}

	entries, err := store.ListEntries(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected MaxPerFile=3 entries after pruning, got %d", len(entries))
	}
	if entries[0].ID != e4.ID {
		t.Fatalf("expected newest entry first (%s), got %s", e4.ID, entries[0].ID)
	}
	// e1 should have been pruned
	for _, ent := range entries {
		if ent.ID == e1.ID {
			t.Fatalf("oldest entry e1 should have been pruned")
		}
	}

	gotV2, err := store.ReadSnapshot(filePath, e2.ID)
	if err != nil || gotV2 != "package main\n// v2\n" {
		t.Fatalf("read v2 mismatch: %q err=%v", gotV2, err)
	}

	if err := store.DeleteEntry(filePath, e2.ID); err != nil {
		t.Fatal(err)
	}
	entries, _ = store.ListEntries(filePath)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries after delete, got %d", len(entries))
	}
	if err := store.ClearFile(filePath); err != nil {
		t.Fatal(err)
	}
	entries, _ = store.ListEntries(filePath)
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries after clear, got %d", len(entries))
	}
}

func TestMergeConflictsTwoWayAndDiff3Resolve(t *testing.T) {
	t.Parallel()
	src := "top()\n<<<<<<< HEAD\ncurrentLine()\n||||||| base\nbaseLine()\n=======\nincomingLine()\n>>>>>>> feature/x\nbottom()\n"
	conflicts := ParseMergeConflicts(src)
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %d", len(conflicts))
	}
	c := conflicts[0]
	if c.StartLine != 1 || c.BaseLine != 3 || c.SepLine != 5 || c.EndLine != 7 {
		t.Fatalf("unexpected conflict lines: %+v", c)
	}
	if c.CurrentLabel != "HEAD" || c.IncomingLabel != "feature/x" {
		t.Fatalf("unexpected labels: %+v", c)
	}
	if c.CurrentText != "currentLine()\n" || c.BaseText != "baseLine()\n" || c.IncomingText != "incomingLine()\n" {
		t.Fatalf("unexpected texts: %+v", c)
	}

	if got := ResolveMergeConflict(src, c, MergeAcceptCurrent); got != "top()\ncurrentLine()\nbottom()\n" {
		t.Fatalf("AcceptCurrent mismatch: %q", got)
	}
	if got := ResolveMergeConflict(src, c, MergeAcceptIncoming); got != "top()\nincomingLine()\nbottom()\n" {
		t.Fatalf("AcceptIncoming mismatch: %q", got)
	}
	if got := ResolveMergeConflict(src, c, MergeAcceptBoth); got != "top()\ncurrentLine()\nincomingLine()\nbottom()\n" {
		t.Fatalf("AcceptBoth mismatch: %q", got)
	}
}

func TestRemoteSSHURIHelpers(t *testing.T) {
	t.Parallel()
	uri := BuildRemoteSSHURI("prod-1", "/srv/app//src/")
	if uri != "ssh://prod-1/srv/app/src" {
		t.Fatalf("unexpected uri: %q", uri)
	}
	hid, rp, ok := ParseRemoteSSHURI(uri)
	if !ok || hid != "prod-1" || rp != "/srv/app/src" {
		t.Fatalf("unexpected parse: %q %q %v", hid, rp, ok)
	}
	child := JoinRemoteSSHURI(uri, "main.go")
	if child != "ssh://prod-1/srv/app/src/main.go" {
		t.Fatalf("unexpected child uri: %q", child)
	}
	if !IsRemotePathWithinRoot(child, uri) {
		t.Fatalf("expected child within root")
	}
	if RemoteSSHParentURI(child) != uri || RemoteSSHBaseName(child) != "main.go" {
		t.Fatalf("unexpected parent/base: %q / %q", RemoteSSHParentURI(child), RemoteSSHBaseName(child))
	}
}

func TestEncodingShiftJISISO88591AndLargeFileSliceBoundaries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Shift-JIS Japanese text must auto-detect as Shift-JIS, while pure Chinese GB18030
	//    (whose bytes fall in 0xA1..0xDF) must NOT be misdetected as Shift-JIS half-width katakana!
	jpText := "日本語のテキストファイルです。カタカナテスト。\n"
	sjisBytes, err := EncodeTextWithEncoding(jpText, EncodingShiftJIS)
	if err != nil {
		t.Fatalf("Encode Shift-JIS failed: %v", err)
	}
	decodedJP, encJP, isBinJP := DetectAndDecodeText(sjisBytes)
	if isBinJP || encJP != EncodingShiftJIS || decodedJP != jpText {
		t.Fatalf("Shift-JIS auto-detect failed: enc=%q isBin=%v text=%q", encJP, isBinJP, decodedJP)
	}
	zhText := "中文原文\n"
	gbBytes, err := EncodeTextWithEncoding(zhText, EncodingGB18030)
	if err != nil {
		t.Fatalf("Encode GB18030 failed: %v", err)
	}
	decodedZH, encZH, isBinZH := DetectAndDecodeText(gbBytes)
	if isBinZH || encZH != EncodingGB18030 || decodedZH != zhText {
		t.Fatalf("GB18030 Chinese misdetected: enc=%q isBin=%v text=%q", encZH, isBinZH, decodedZH)
	}

	// 2. ISO-8859-1 (latin1) vs Windows-1252: 0x80..0x9F differs (in Win1252 0x80 is €, in ISO-8859-1 it is U+0080).
	isoBytes, err := EncodeTextWithEncoding("café\u0085", EncodingISO88591)
	if err != nil {
		t.Fatalf("Encode ISO-8859-1 failed: %v", err)
	}
	isoDecoded, err := DecodeBytesWithEncoding(isoBytes, EncodingISO88591)
	if err != nil || isoDecoded != "café\u0085" {
		t.Fatalf("ISO-8859-1 roundtrip mismatch: %q err=%v", isoDecoded, err)
	}

	// 3. Large-file UTF-8 head slice with continuous CJK must preserve valid runes (trim only 0..3 trailing incomplete bytes).
	cjkLine := strings.Repeat("汉字测试数据", 100) + "\n"
	cjkFile := filepath.Join(dir, "cjk_big.txt")
	if err := os.WriteFile(cjkFile, []byte(strings.Repeat(cjkLine, 20)), 0o644); err != nil {
		t.Fatal(err)
	}
	// Limit to 101 bytes (cuts right inside a 3-byte UTF-8 CJK rune)
	headRes, err := ReadLargeFilePreviewSlice(cjkFile, 101, false, "")
	if err != nil {
		t.Fatalf("ReadLargeFilePreviewSlice CJK head failed: %v", err)
	}
	if len(headRes.Content) < 96 || !strings.HasPrefix(headRes.Content, "汉字测试数据") {
		t.Fatalf("CJK head slice over-trimmed valid content: len=%d text=%q", len(headRes.Content), headRes.Content)
	}

	// 4. UTF-16 LE tail slice must maintain 2-byte alignment and never corrupt trailing text.
	utf16Lines := "HEAD_0\n" + strings.Repeat("row 0123456789\n", 80) + "TAIL_OK_中文\n"
	utf16Raw, err := EncodeTextWithEncoding(utf16Lines, EncodingUTF16LE)
	if err != nil {
		t.Fatal(err)
	}
	utf16File := filepath.Join(dir, "u16.txt")
	if err := os.WriteFile(utf16File, utf16Raw, 0o644); err != nil {
		t.Fatal(err)
	}
	// Choose an odd limit (121 bytes) to force alignment handling!
	tailRes, err := ReadLargeFilePreviewSlice(utf16File, 121, true, "")
	if err != nil {
		t.Fatalf("ReadLargeFilePreviewSlice UTF-16 tail failed: %v", err)
	}
	if tailRes.Encoding != EncodingUTF16LE || !strings.Contains(tailRes.Content, "TAIL_OK_中文") {
		t.Fatalf("UTF-16 LE tail slice garbled: enc=%q text=%q", tailRes.Encoding, tailRes.Content)
	}

	// 5. SaveTextFileAtomicWithEncodingInfo reports exact written disk byte length.
	gbFile := filepath.Join(dir, "exact_gb.txt")
	_, writtenBytes, err := SaveTextFileAtomicWithEncodingInfo(gbFile, "中文", EncodingGB18030)
	if err != nil {
		t.Fatal(err)
	}
	rawDisk, _ := os.ReadFile(gbFile)
	if int64(len(rawDisk)) != writtenBytes || writtenBytes != 4 {
		t.Fatalf("expected exact GB18030 byte count 4, got written=%d disk=%d", writtenBytes, len(rawDisk))
	}
}

func TestRemoteSSHURISpecialCharsCaseSensitivePathKeyAndWorkspaceRoundtrip(t *testing.T) {
	t.Parallel()
	// 1. Preserve legal POSIX spaces & backslashes in remote paths.
	special := `/srv/app/my file\v1 `
	uri := BuildRemoteSSHURI("prod", special)
	hid, rp, ok := ParseRemoteSSHURI(uri)
	if !ok || hid != "prod" || rp != special {
		t.Fatalf("remote URI mangled special chars: uri=%q -> (%q, %q, %v)", uri, hid, rp, ok)
	}

	// 2. SSH PathKey must remain case-sensitive (A.go != a.go).
	kUpper := PathKey("ssh://prod/srv/app/A.go")
	kLower := PathKey("ssh://prod/srv/app/a.go")
	if kUpper == kLower {
		t.Fatalf("SSH PathKey must preserve case sensitivity: %q == %q", kUpper, kLower)
	}

	// 3. Workspace document save/load roundtrip preserves ssh:// URI and SSH folder metadata.
	wsPath := filepath.Join(t.TempDir(), "remote.deck_ws.json")
	if err := SaveWorkspaceFileAtomic(wsPath, "Remote Mix", []WorkspaceFolder{
		{ID: "ssh1", Name: "Prod App", Path: "ssh://prod/srv/app", Source: "ssh", HostID: "prod", RemotePath: "/srv/app"},
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(wsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"ssh://prod/srv/app"`)) {
		t.Fatalf("saved workspace file corrupted ssh:// URI: %s", string(raw))
	}
	_, parsedFolders, err := ParseWorkspaceDocumentContent(wsPath, filepath.Dir(wsPath), string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsedFolders) != 1 || parsedFolders[0].Path != "ssh://prod/srv/app" || parsedFolders[0].Source != "ssh" || parsedFolders[0].HostID != "prod" || parsedFolders[0].RemotePath != "/srv/app" {
		t.Fatalf("workspace roundtrip lost SSH folder metadata: %+v", parsedFolders)
	}
}

func TestLocalHistoryCorruptionGuardMigrationSizeLimitAndConcurrency(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := NewLocalHistoryStore(filepath.Join(dir, "history"), 30, 50)

	// 1. Oversized (>5 MiB) content must return ErrLocalHistoryTooLarge (not silent nil).
	huge := strings.Repeat("x", MaxLocalHistoryFileBytes+16)
	_, _, err := store.RecordSnapshot(filepath.Join(dir, "huge.txt"), huge, "manual")
	if !errors.Is(err, ErrLocalHistoryTooLarge) {
		t.Fatalf("expected ErrLocalHistoryTooLarge, got %v", err)
	}

	// 2. Encoding/EOL metadata preserved + MigrateFile moves timeline cleanly on rename.
	oldPath := filepath.Join(dir, "old.txt")
	newPath := filepath.Join(dir, "new.txt")
	ent, added, err := store.RecordSnapshotWithMeta(oldPath, "中文内容", "before_save", EncodingGB18030, "CRLF")
	if err != nil || !added || ent.Encoding != EncodingGB18030 || ent.LineEnding != "CRLF" {
		t.Fatalf("RecordSnapshotWithMeta failed: ent=%+v added=%v err=%v", ent, added, err)
	}
	if err := store.MigrateFile(oldPath, newPath); err != nil {
		t.Fatalf("MigrateFile failed: %v", err)
	}
	migrated, err := store.ListEntries(newPath)
	if err != nil || len(migrated) != 1 || migrated[0].Encoding != EncodingGB18030 {
		t.Fatalf("migrated entries mismatch: %+v err=%v", migrated, err)
	}

	// 3. Corrupt index.json must return an error and NOT be silently overwritten.
	corruptPath := filepath.Join(dir, "corrupt.go")
	if _, _, err := store.RecordSnapshot(corruptPath, "v1", "save"); err != nil {
		t.Fatal(err)
	}
	idxPath := filepath.Join(store.bucketDirForPath(corruptPath), "index.json")
	if err := os.WriteFile(idxPath, []byte("{corrupt json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RecordSnapshot(corruptPath, "v2", "save"); err == nil {
		t.Fatalf("expected corrupt index.json to return error instead of silently overwriting")
	}
	if raw, _ := os.ReadFile(idxPath); string(raw) != "{corrupt json" {
		t.Fatalf("corrupt index.json was unexpectedly overwritten: %q", raw)
	}

	// 4. Concurrent SetLimits and RecordSnapshot must not race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			store.SetLimits(10+i, 7)
		}
	}()
	go func() {
		defer wg.Done()
		fp := filepath.Join(dir, "race.go")
		for i := 0; i < 20; i++ {
			_, _, _ = store.RecordSnapshot(fp, strings.Repeat("a", i+1), "save")
		}
	}()
	wg.Wait()
}

func TestVimOperatorCountLinewiseVisualInclusiveAndUnicodeBackwardSearch(t *testing.T) {
	t.Parallel()
	runSeq := func(st *VimState, text string, anchor, head int, keys []string) (string, int, int) {
		for _, k := range keys {
			res := st.HandleKey(text, anchor, head, "", k, false)
			if len(res.Edits) > 0 {
				text = applyVimEditsForTest(text, res.Edits)
			}
			if res.SetCursor {
				anchor, head = res.CursorAnchor, res.CursorHead
			}
		}
		return text, anchor, head
	}

	// 1. 2d3w deletes 6 words (2 * 3), NOT 23.
	st := NewVimState()
	got1, _, _ := runSeq(st, "w1 w2 w3 w4 w5 w6 w7 w8", 0, 0, []string{"2", "d", "3", "w"})
	if got1 != "w7 w8" {
		t.Fatalf("2d3w expected %q, got %q", "w7 w8", got1)
	}

	// 2. dj deletes two full lines linewise.
	st2 := NewVimState()
	got2, _, _ := runSeq(st2, "line1\nline2\nline3\n", 2, 2, []string{"d", "j"})
	if got2 != "line3\n" {
		t.Fatalf("dj expected %q, got %q", "line3\n", got2)
	}

	// 3. Counted paste 3p repeats register 3 times.
	st2.RegisterText = "ab"
	st2.RegisterLine = false
	got3, _, _ := runSeq(st2, "X", 0, 0, []string{"3", "p"})
	if got3 != "Xababab" {
		t.Fatalf("3p expected %q, got %q", "Xababab", got3)
	}

	// 4. Visual characterwise vld on "abc" deletes "ab" inclusively, leaving "c".
	st3 := NewVimState()
	got4, _, _ := runSeq(st3, "abc", 0, 0, []string{"v", "l", "d"})
	if got4 != "c" {
		t.Fatalf("vld on 'abc' expected %q, got %q", "c", got4)
	}

	// 5. Backward search with Unicode character whose lowercase expands in UTF-8 bytes ('İ' = 2 bytes -> "i\u0307" = 3 bytes) must NOT panic or land off-by-one.
	st4 := NewVimState()
	st4.SearchPattern = "foo"
	uText := "foo " + strings.Repeat("İ", 12) + " tail"
	res := st4.HandleKey(uText, len(uText)-1, len(uText)-1, "", "N", false)
	if !res.Consumed || !res.SetCursor || res.CursorHead != 0 {
		t.Fatalf("backward Unicode search N failed: %+v", res)
	}
}

func TestEditorConfigUnicodeGlobLatin1AndInlineHashValues(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ec := "root = true\n\n[测?.txt]\ncharset = latin1\nend_of_line = crlf\nindent_style = space\nindent_size = 2\n"
	if err := os.WriteFile(filepath.Join(root, ".editorconfig"), []byte(ec), 0o644); err != nil {
		t.Fatal(err)
	}
	props := ResolveEditorConfig(filepath.Join(root, "测试.txt"))
	if !props.Matched || props.Charset != EncodingISO88591 || props.EndOfLine != "CRLF" || props.IndentSize != 2 {
		t.Fatalf("Unicode ? glob or latin1 mapping failed: %+v", props)
	}
	if ecGlobMatch("测?.txt", "测试长.txt") {
		t.Fatalf("Unicode ? glob must match exactly 1 rune")
	}
	// Verify parseEditorConfigContent keeps inline '#' / ';' inside property values.
	parsed := parseEditorConfigContent("[*.txt]\ncustom_val = foo #not-comment ;keep\n")
	if len(parsed.sections) != 1 || parsed.sections[0].props["custom_val"] != "foo #not-comment ;keep" {
		t.Fatalf("inline #/; value was erroneously truncated: %+v", parsed.sections)
	}
}

func TestLocalHistoryMigrateFailureSafetyEncodingDedupeAndIDTraversalGuard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := NewLocalHistoryStore(filepath.Join(dir, "lh"), 30, 50)

	// 1. Same text with different encoding or line ending MUST NOT be deduplicated away (#17).
	encFile := filepath.Join(dir, "enc.txt")
	if _, added1, err := store.RecordSnapshotWithMeta(encFile, "hello\n", "save", EncodingUTF8, "LF"); err != nil || !added1 {
		t.Fatalf("first snapshot failed: added=%v err=%v", added1, err)
	}
	if _, added2, err := store.RecordSnapshotWithMeta(encFile, "hello\n", "save", EncodingGB18030, "CRLF"); err != nil || !added2 {
		t.Fatalf("encoding/EOL change snapshot was erroneously deduplicated: added=%v err=%v", added2, err)
	}
	ents, _ := store.ListEntries(encFile)
	if len(ents) != 2 || ents[0].Encoding != EncodingGB18030 || ents[0].LineEnding != "CRLF" {
		t.Fatalf("expected 2 distinct metadata entries, got %+v", ents)
	}

	// 2. MigrateFile MUST abort and preserve old bucket when ANY blob fails to read (#10).
	srcPath := filepath.Join(dir, "src_mig.go")
	dstPath := filepath.Join(dir, "dst_mig.go")
	e1, _, _ := store.RecordSnapshot(srcPath, "v1", "save")
	e2, _, _ := store.RecordSnapshot(srcPath, "v2", "save")
	oldBucket := store.bucketDirForPath(srcPath)
	// Remove one blob to simulate unreadable/missing snapshot during migration.
	_ = os.Remove(filepath.Join(oldBucket, e1.ID+".gz"))
	if err := store.MigrateFile(srcPath, dstPath); err == nil {
		t.Fatalf("expected MigrateFile to fail when a snapshot blob cannot be read")
	}
	// Old bucket and remaining intact snapshot e2 MUST still exist untouched!
	if gotV2, err := store.ReadSnapshot(srcPath, e2.ID); err != nil || gotV2 != "v2" {
		t.Fatalf("failed MigrateFile destroyed surviving snapshot e2: %q err=%v", gotV2, err)
	}

	// 3. Unsafe snapshot ID with path traversal is rejected by ReadSnapshot, DeleteEntry, and MigrateFile (#20).
	victim := filepath.Join(dir, "victim.gz")
	_ = os.WriteFile(victim, []byte("keep"), 0o644)
	if err := store.DeleteEntry(srcPath, "../../victim"); err == nil {
		t.Fatalf("DeleteEntry must reject path-traversal snapshot ID")
	}
	if raw, _ := os.ReadFile(victim); string(raw) != "keep" {
		t.Fatalf("unsafe DeleteEntry touched file outside bucket")
	}
}

func TestVimVisualTextObjectExactRangeAndRemoteRecentSearchPreservation(t *testing.T) {
	t.Parallel()
	runSeq := func(st *VimState, text string, anchor, head int, keys []string) string {
		for _, k := range keys {
			res := st.HandleKey(text, anchor, head, "", k, false)
			if len(res.Edits) > 0 {
				text = applyVimEditsForTest(text, res.Edits)
			}
			if res.SetCursor {
				anchor, head = res.CursorAnchor, res.CursorHead
			}
		}
		return text
	}

	// 1. viwd on "foo bar" must delete ONLY "foo" without eating the trailing space (#41).
	st := NewVimState()
	if got := runSeq(st, "foo bar", 0, 0, []string{"v", "i", "w", "d"}); got != " bar" {
		t.Fatalf("viwd on 'foo bar' expected %q, got %q", " bar", got)
	}
	st2 := NewVimState()
	if got := runSeq(st2, "你好 世界", 0, 0, []string{"v", "i", "w", "d"}); got != " 世界" {
		t.Fatalf("viwd on Chinese text expected %q, got %q", " 世界", got)
	}

	// 2. Ctrl+P FilterQuickOpenWithRecent preserves ssh:// URIs in recentPaths without filepath.Clean corruption (#22).
	remoteURI := "ssh://prod/srv/app/main.go"
	hits := FilterQuickOpenWithRecent(nil, []string{remoteURI}, []WorkspaceFolder{
		{ID: "ssh1", Name: "Prod", Path: "ssh://prod/srv/app", Source: "ssh", HostID: "prod", RemotePath: "/srv/app"},
	}, "", 10)
	if len(hits) != 1 || hits[0].AbsPath != remoteURI || hits[0].FileName != "main.go" {
		t.Fatalf("Ctrl+P recent files corrupted ssh:// URI: %+v", hits)
	}

	// 3. ParseWorkspaceDocumentContent preserves trailing space in ssh:// folder path (#21).
	wsPath := filepath.Join(t.TempDir(), "trail.deck_ws.json")
	rawJSON := `{"version":1,"name":"Trail","folders":[{"path":"ssh://prod/srv/app/dir ","name":"Trail"}]}`
	_, folders, err := ParseWorkspaceDocumentContent(wsPath, filepath.Dir(wsPath), rawJSON)
	if err != nil || len(folders) != 1 || folders[0].Path != "ssh://prod/srv/app/dir " {
		t.Fatalf("workspace parse stripped legal trailing space in ssh:// URI: %+v err=%v", folders, err)
	}
}
