package ui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui/editor"
)

func TestGlobalEditorConfigSyncsToWorkspaceSplitAndTearOut(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	fp := filepath.Join(dir, "main.go")
	src := "package main\n\nfunc main(){println(1)}\n"
	if err := os.WriteFile(fp, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	m.openWorkspaceFile(fp)
	tab := m.activeCodeTab()
	if tab == nil || tab.State == nil {
		t.Fatal("expected active code tab")
	}
	// Create secondary split and tear-out state to verify all three views stay in sync.
	m.ensureTabSecondaryState(tab)
	if err := m.TearOutEditorTab(tab.Path, false, false); err != nil {
		t.Fatalf("tear out tab: %v", err)
	}
	tearOut := m.codeWS.EditorTearOuts[canonicalTabPathKey(tab.Path)]
	if tearOut == nil || tearOut.State == nil {
		t.Fatal("expected tear-out editor state")
	}

	// Update global Config.Editor and broadcast ConfigChangedEvent("editor_prefs").
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Editor.TabSize = 2
		c.Editor.IndentStyle = "spaces"
		c.Editor.Rulers = []int{80, 120}
		c.Editor.LineHeight = 1.65
		c.Editor.CursorShape = "block"
		c.Editor.SetSoftWrapEnabled(false)
		c.Editor.FormatOnSave = true
		c.Editor.Normalize()
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "editor_prefs"})

	for name, st := range map[string]*editor.State{
		"primary":   tab.State,
		"secondary": tab.SecondaryState,
		"tearout":   tearOut.State,
	} {
		if st.TabSize != 2 || st.Indent != editor.IndentSpaces {
			t.Fatalf("%s state did not sync global indent: tabSize=%d indent=%v", name, st.TabSize, st.Indent)
		}
		if !slices.Equal(st.WrapGuides, []int{80, 120}) {
			t.Fatalf("%s state did not sync global rulers: %v", name, st.WrapGuides)
		}
		if st.LineHeight != 1.65 {
			t.Fatalf("%s state did not sync line height: %v", name, st.LineHeight)
		}
		if st.CursorShape != editor.CursorBlock {
			t.Fatalf("%s state did not sync cursor shape: %v", name, st.CursorShape)
		}
		if st.SoftWrap {
			t.Fatalf("%s state did not sync global SoftWrap=false", name)
		}
	}

	// Verify FormatOnSave runs in-process Go formatting cleanly on save.
	m.saveCodeTab(tab, false)
	savedBytes, err := os.ReadFile(fp)
	if err != nil {
		t.Fatalf("read saved go file: %v", err)
	}
	wantFormatted := "package main\n\nfunc main() { println(1) }\n"
	if string(savedBytes) != wantFormatted {
		t.Fatalf("expected FormatOnSave to format Go file:\n got=%q\nwant=%q", string(savedBytes), wantFormatted)
	}

	// Verify Save As (including untitled first save) runs FormatOnSave and JSON supports 10-space indent (#14, #16).
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Editor.TabSize = 10
		c.Editor.IndentStyle = "spaces"
		c.Editor.FormatOnSave = true
		c.Editor.Normalize()
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "editor_prefs"})
	untitled := m.NewUntitledCodeTab()
	if untitled == nil || untitled.EditBuf == nil {
		t.Fatal("expected untitled tab")
	}
	untitled.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: `{"a":1}`})
	dstJSON := filepath.Join(dir, "config.json")
	if err := m.SaveCodeTabAsToPath(untitled, dstJSON); err != nil {
		t.Fatal(err)
	}
	wantJSON := "{\n          \"a\": 1\n}\n"
	if untitled.EditBuf.String() != wantJSON {
		t.Fatalf("expected Save As to format JSON with 10 spaces:\n got=%q\nwant=%q", untitled.EditBuf.String(), wantJSON)
	}
}

func TestGlobalEditorConfigPrioritiesMigrationLSPAndDiffSync(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	// Write a project .editorconfig specifying indent_style=tab and max_line_length=100 (without indent_size).
	ecBody := "[*]\nindent_style = tab\nmax_line_length = 100\n"
	if err := os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte(ecBody), 0o644); err != nil {
		t.Fatal(err)
	}
	fp := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(fp, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Legacy workspace preferences migrate into untouched default global Config.Editor so modifying
	// an unrelated option (TabSize) never resets vertical tabs, Vim, AutoSave, or LSP (#12).
	m.codeWS.Data.EditorTabMode = "vertical"
	m.codeWS.Data.DisablePreviewTabs = true
	m.codeWS.Data.AutoSaveMode = "afterDelay"
	m.syncInitialGlobalEditorPrefs()

	h.UpdateConfig(func(c *appcfg.Config) {
		c.Editor.TabSize = 6
		c.Editor.Rulers = []int{80, 120}
		c.Editor.SetDiffSoftWrapEnabled(false)
		c.Editor.DiffLayout = "unified"
		c.Editor.Normalize()
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "editor_prefs"})

	if m.codeWS.Data.EditorTabMode != "vertical" || !m.codeWS.Data.DisablePreviewTabs || m.codeWS.Data.AutoSaveMode != "afterDelay" {
		t.Fatalf("modifying TabSize reset legacy workspace prefs: tabMode=%q preview=%v autoSave=%q",
			m.codeWS.Data.EditorTabMode, m.codeWS.Data.DisablePreviewTabs, m.codeWS.Data.AutoSaveMode)
	}

	// 2. .editorconfig max_line_length=100 overrides global rulers [80, 120] (#13),
	// and .editorconfig indent_style=tab alone does NOT block global TabSize=6 (#11).
	m.openWorkspaceFile(fp)
	tab := m.activeCodeTab()
	if tab == nil || tab.State == nil {
		t.Fatal("expected active tab")
	}
	if !slices.Equal(tab.State.WrapGuides, []int{100}) {
		t.Fatalf("expected project .editorconfig max_line_length [100] to win over global [80,120], got %v", tab.State.WrapGuides)
	}
	if tab.State.Indent != editor.IndentTabs || tab.State.TabSize != 6 {
		t.Fatalf("expected .editorconfig indent_style=tab with global TabSize=6, got indent=%v tabSize=%d", tab.State.Indent, tab.State.TabSize)
	}

	// 3. Per-tab manual override survives both .editorconfig re-resolution and disabling .editorconfig (#11).
	tab.UserOverrodeIndent = true
	tab.State.Indent = editor.IndentSpaces
	tab.State.TabSize = 2
	m.applyTabEditorConfig(tab)
	if tab.State.Indent != editor.IndentSpaces || tab.State.TabSize != 2 {
		t.Fatalf(".editorconfig overwrote UserOverrodeIndent: indent=%v tabSize=%d", tab.State.Indent, tab.State.TabSize)
	}
	m.ToggleEditorConfigEnabled() // disable .editorconfig
	if tab.State.Indent != editor.IndentSpaces || tab.State.TabSize != 2 {
		t.Fatalf("disabling .editorconfig overwrote UserOverrodeIndent: indent=%v tabSize=%d", tab.State.Indent, tab.State.TabSize)
	}
	if !slices.Equal(tab.State.WrapGuides, []int{80, 120}) {
		t.Fatalf("disabling .editorconfig should fall back to global rulers [80,120], got %v", tab.State.WrapGuides)
	}

	// 4. Disabling global LSP shuts down manager and clears tab LSP diagnostics (#3).
	tab.ActiveLSPID = "gopls"
	tab.LSPDiagActive = true
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Editor.DisableLSP = true
		c.Editor.DisableInlayHints = true
		c.Editor.Normalize()
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "editor_prefs"})
	if tab.ActiveLSPID != "" || tab.LSPDiagActive || !m.ensureLSPManager().IsDisabled() {
		t.Fatalf("disabling global LSP did not clean tab/manager state: id=%q active=%v mgrDisabled=%v",
			tab.ActiveLSPID, tab.LSPDiagActive, m.ensureLSPManager().IsDisabled())
	}

	// 5. CompareModal and Conflict Diff modal keep Split/Wrap toolbar flags synced with DiffState (#15).
	m.openCompareDiffModal("A", "a.go", "", "", "a\n", "b\n")
	cm := &m.cwsPower.CompareModal
	if cm.Split || cm.Wrap || cm.Diff.Layout != editor.DiffUnified || cm.Diff.Wrap {
		t.Fatalf("CompareModal toolbar flags out of sync with global Diff prefs: split=%v wrap=%v diff=%+v", cm.Split, cm.Wrap, cm.Diff)
	}
	m.CompareMergeConflictBlock(tab, codews.MergeConflict{CurrentText: "old\n", IncomingText: "new\n"})
	if cm.Split || cm.Wrap || cm.Diff.Layout != editor.DiffUnified || cm.Diff.Wrap {
		t.Fatalf("CompareMergeConflictBlock toolbar flags out of sync with global Diff prefs: split=%v wrap=%v diff=%+v", cm.Split, cm.Wrap, cm.Diff)
	}
}

func TestSaveAsTargetPreferencesAndReadOnlyBuffer(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Editor.FormatOnSave = true
		c.Editor.TabSize = 6
	})
	const config = "root = true\n[*.json]\nindent_style = space\nindent_size = 2\nend_of_line = crlf\n[*.txt]\ntrim_trailing_whitespace = true\ninsert_final_newline = true\n"
	if err := os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, src, out string
		manual         bool
	}{
		{"first.json", `{"a":1}`, "{\r\n  \"a\": 1\r\n}\r\n", false},
		{"manual.json", `{"a":1}`, "{\n    \"a\": 1\n}\n", true},
		{"clean.txt", "text   ", "text\n", false},
	} {
		tab := m.NewUntitledCodeTab()
		tab.EditBuf.Set(tc.src)
		if tc.manual {
			tab.UserOverrodeIndent, tab.UserOverrodeEOL = true, true
			tab.State.Indent, tab.State.TabSize = editor.IndentSpaces, 4
			tab.LineEnding = "LF"
		}
		dst := filepath.Join(dir, tc.name)
		if err := m.SaveCodeTabAsToPath(tab, dst); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(dst); err != nil || string(got) != tc.out || tab.modified() {
			t.Fatalf("%s: %q, dirty=%t, err=%v", tc.name, got, tab.modified(), err)
		}
	}
	src := filepath.Join(t.TempDir(), "input.json")
	if err := os.WriteFile(src, []byte(`{"a":1}`), 0644); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(src)
	tab := m.activeCodeTab()
	m.ToggleActiveTabReadOnly()
	if !tab.ReadOnly {
		t.Fatal("read-only expected")
	}
	if err := m.SaveCodeTabAsToPath(tab, filepath.Join(dir, "copy.json")); err != nil {
		t.Fatal(err)
	}
	if tab.modified() || tab.EditBuf.String() != "{\n  \"a\": 1\n}\n" || tab.State.TabSize != 2 {
		t.Fatalf("read-only copy differs: %q, dirty=%t", tab.EditBuf.String(), tab.modified())
	}
}

func TestInlayHintsShareRequestAndInvalidateOnDisable(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	fp := editorTestFile(t, dir, "main.go", "package main\nvar count = 1\n")
	m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, codews.WorkspaceFolder{ID: "go", Name: "go", Path: dir})
	client, closeClient := startMockLSPForUITest(t, dir, fp)
	defer closeClient()
	m.ensureLSPManager().InjectClientForTest("gopls", dir, client)
	m.openWorkspaceFile(fp)
	tab := m.activeCodeTab()
	m.ensureTabSecondaryState(tab)
	if err := m.TearOutEditorTab(tab.Path, false, false); err != nil {
		t.Fatal(err)
	}
	m.applyGlobalInlayHintsDisabled(true)
	gen := tab.LSPInlaysGen
	m.applyGlobalInlayHintsDisabled(false)
	if tab.LSPInlaysGen != gen+1 || len(m.allStatesForTab(tab)) != 3 {
		t.Fatal("expected one inlay request for three views")
	}
	tab.LSPInlaysVer = 0
	queue := editorTestUI(t, m)
	m.refreshTabLSPInlayHints(tab)
	pending := editorNextUpdate(t, queue)
	m.applyGlobalInlayHintsDisabled(true)
	pending()
	if tab.LSPInlaysVer != 0 {
		t.Fatal("stale inlay response applied after disable")
	}
}

func TestSaveAsKeepsEditsMadeDuringWrite(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Editor.FormatOnSave = true
		c.Editor.IndentStyle = "spaces"
		c.Editor.TabSize = 3
	})
	tab := m.NewUntitledCodeTab()
	tab.EditBuf.Set(`{"a":1}`)
	dst := filepath.Join(t.TempDir(), "copy.json")
	queue := editorTestUI(t, m)
	if err := m.saveCodeTabAsAsync(tab, dst, false); err != nil {
		t.Fatal(err)
	}
	editorNextUpdate(t, queue)()
	commit := editorNextUpdate(t, queue)
	tab.EditBuf.Set(`{"a":2}`)
	commit()
	expectEditorFile(t, dst, "{\n   \"a\": 1\n}\n")
	if !tab.modified() || tab.EditBuf.String() != `{"a":2}` {
		t.Fatal("save completion lost concurrent edits")
	}
}
