package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditorDropOpenMixedSplitBatchAndReadOnlyWorkspace(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	projDir := t.TempDir()
	extDir := t.TempDir()

	fileA := filepath.Join(extDir, "alpha.go")
	fileB := filepath.Join(extDir, "beta.ts")
	pkgJSON := filepath.Join(extDir, "package.json")
	_ = os.WriteFile(fileA, []byte("package main\nfunc Alpha() {}\n"), 0o644)
	_ = os.WriteFile(fileB, []byte("export const beta = 1;\n"), 0o644)
	_ = os.WriteFile(pkgJSON, []byte(`{"name":"demo","workspaces":["packages/*"]}`), 0o644)

	// 1. Mixed drop of folder + regular files + workspace-like package.json onto editor:
	//    folder is added to workspace AND all regular files (including package.json!) open directly in tabs.
	m.HandleEditorDroppedPaths([]string{projDir, fileA, pkgJSON}, false)
	if len(m.codeWS.Data.Folders) != 1 || !equalPath(m.codeWS.Data.Folders[0].Path, projDir) {
		t.Fatalf("expected dropped folder to be added, got %+v", m.codeWS.Data.Folders)
	}
	if m.codeWS.ImportModal.Open {
		t.Fatalf("dropping package.json onto editor must open it as source, not hijack into ImportModal")
	}
	if len(m.codeWS.Tabs) != 2 {
		t.Fatalf("expected 2 opened tabs (alpha.go + package.json), got %d", len(m.codeWS.Tabs))
	}
	for _, tab := range m.codeWS.Tabs {
		if tab.Preview {
			t.Fatalf("dropped tab %q should be promoted (Preview=false)", tab.Name)
		}
	}

	// 2. Right-side split drop opens beta.ts directly in secondary split pane.
	m.HandleEditorDroppedPaths([]string{fileB}, true)
	if !m.isSplitEditorActive() || !equalPath(m.codeWS.Data.SecondaryFilePath, fileB) {
		t.Fatalf("expected right split drop to open %q in secondary split (mode=%q sec=%q)", fileB, m.codeWS.Data.SplitEditorMode, m.codeWS.Data.SecondaryFilePath)
	}

	// 3. Even when workspace is marked corrupt/read-only, dropping regular files MUST still open them!
	m.codeWS.ActiveFileCorrupt = true
	fileC := filepath.Join(extDir, "gamma.md")
	_ = os.WriteFile(fileC, []byte("# Gamma\n"), 0o644)
	m.HandleDroppedPaths([]string{fileC})
	if !equalPath(m.codeWS.ActiveTabPath, fileC) {
		t.Fatalf("expected read-only workspace to still open dropped regular file %q, active=%q", fileC, m.codeWS.ActiveTabPath)
	}
	m.codeWS.ActiveFileCorrupt = false

	// 4. Sidebar mixed drop opens both folder and regular file without dropping the file.
	subDir := filepath.Join(extDir, "subproj")
	_ = os.MkdirAll(subDir, 0o755)
	fileD := filepath.Join(extDir, "delta.txt")
	_ = os.WriteFile(fileD, []byte("delta"), 0o644)
	m.HandleWorkspaceSidebarDroppedPaths([]string{subDir, fileD})
	if !equalPath(m.codeWS.ActiveTabPath, fileD) {
		t.Fatalf("expected sidebar mixed drop to also open regular file %q, active=%q", fileD, m.codeWS.ActiveTabPath)
	}

	// 5. Batch drop cap (>24 files opens 24 and doesn't overwhelm UI).
	m2, _ := newTestCodeWSModule(t, false)
	batchDir := t.TempDir()
	var many []string
	for i := 0; i < 28; i++ {
		fp := filepath.Join(batchDir, fmt.Sprintf("f_%02d.txt", i))
		_ = os.WriteFile(fp, []byte("hi"), 0o644)
		many = append(many, fp)
	}
	m2.HandleEditorDroppedPaths(many, false)
	if len(m2.codeWS.Tabs) != maxBatchDroppedFiles {
		t.Fatalf("expected batch drop capped at %d tabs, got %d", maxBatchDroppedFiles, len(m2.codeWS.Tabs))
	}

	// 6. Compare Diff modal drop: 2 files compares side-by-side, 1 file compares with left.
	m.HandleCompareModalDroppedPaths([]string{fileA, fileB})
	if m.cwsPower == nil || !m.cwsPower.CompareModal.Open || !equalPath(m.cwsPower.CompareModal.LeftPath, fileA) || !equalPath(m.cwsPower.CompareModal.RightPath, fileB) {
		t.Fatalf("expected 2-file compare modal drop to open diff between %q and %q", fileA, fileB)
	}
	m.HandleCompareModalDroppedPaths([]string{fileC})
	if !equalPath(m.cwsPower.CompareModal.LeftPath, fileA) || !equalPath(m.cwsPower.CompareModal.RightPath, fileC) {
		t.Fatalf("expected 1-file compare drop to compare against LeftPath %q, got left=%q right=%q", fileA, m.cwsPower.CompareModal.LeftPath, m.cwsPower.CompareModal.RightPath)
	}
}

func TestUntitledDraftLifecycleEncodingAndLargeFilePreview(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	dir := t.TempDir()

	// 1. Untitled tab creation, edit, draft snapshot/restore, and Save As conversion.
	uTab := m.NewUntitledCodeTab()
	if !uTab.Untitled || !strings.HasPrefix(uTab.Name, "Untitled-") {
		t.Fatalf("expected untitled tab, got %+v", uTab)
	}
	uTab.EditBuf.Set("package scratch\nfunc Hello() {}\n")
	uTab.invalidateCachedText()
	m.setTabLanguageOverride(uTab, "Go")

	drafts := m.snapshotSourceDrafts()
	if len(drafts) != 1 || !drafts[0].Untitled || drafts[0].CustomLang != "Go" {
		t.Fatalf("expected untitled draft with CustomLang=Go, got %+v", drafts)
	}

	// Restore draft into a fresh module
	mRestore, _ := newTestCodeWSModule(t, false)
	mRestore.restoreSourceDrafts(drafts)
	if len(mRestore.codeWS.Tabs) != 1 || !mRestore.codeWS.Tabs[0].Untitled || mRestore.codeWS.Tabs[0].EditBuf.String() != "package scratch\nfunc Hello() {}\n" {
		t.Fatalf("untitled draft restore failed: %+v", mRestore.codeWS.Tabs)
	}

	// Save As converts untitled tab to real disk file and records in RecentFiles
	dstPath := filepath.Join(dir, "saved.go")
	if err := m.SaveCodeTabAsToPath(uTab, dstPath); err != nil {
		t.Fatalf("SaveCodeTabAsToPath failed: %v", err)
	}
	if uTab.Untitled || !equalPath(uTab.Path, dstPath) || uTab.modified() {
		t.Fatalf("expected converted saved tab, got untitled=%v path=%q modified=%v", uTab.Untitled, uTab.Path, uTab.modified())
	}
	if len(m.codeWS.Data.RecentFiles) == 0 || !equalPath(m.codeWS.Data.RecentFiles[0], dstPath) {
		t.Fatalf("expected RecentFiles to record %q, got %+v", dstPath, m.codeWS.Data.RecentFiles)
	}

	// 2. Encoding Save & Reopen roundtrip (GB18030)
	gbPath := filepath.Join(dir, "gb_note.txt")
	if _, err := codews.SaveTextFileAtomicWithEncoding(gbPath, "中文编码转换测试\n", codews.EncodingGB18030); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(gbPath)
	gbTab := m.activeCodeTab()
	if gbTab == nil || gbTab.Encoding != codews.EncodingGB18030 || !strings.Contains(gbTab.EditBuf.String(), "中文编码转换测试") {
		t.Fatalf("expected GB18030 auto-open, got enc=%q text=%q", gbTab.Encoding, gbTab.EditBuf.String())
	}
	m.SaveTabWithEncoding(gbTab, codews.EncodingUTF8BOM)
	raw, _ := os.ReadFile(gbPath)
	if len(raw) < 3 || raw[0] != 0xEF || raw[1] != 0xBB || raw[2] != 0xBF {
		t.Fatalf("expected UTF-8 BOM after SaveTabWithEncoding, got prefix %x", raw[:min(len(raw), 4)])
	}

	// 3. Large file (>2 MiB) head/tail read-only preview slice
	bigPath := filepath.Join(dir, "big.log")
	bigContent := "HEAD_MARKER\n" + strings.Repeat("line payload 0123456789abcdefgh\n", 70000) + "TAIL_MARKER\n"
	_ = os.WriteFile(bigPath, []byte(bigContent), 0o644)
	m.openWorkspaceFile(bigPath)
	bigTab := m.activeCodeTab()
	m.OpenLargeFilePreviewSlice(bigTab, true)
	if !bigTab.TruncatedPreview || !bigTab.ReadOnly || bigTab.PreviewMode != "tail" || !strings.Contains(bigTab.EditBuf.String(), "TAIL_MARKER") {
		t.Fatalf("expected tail read-only preview slice, got trunc=%v ro=%v mode=%q", bigTab.TruncatedPreview, bigTab.ReadOnly, bigTab.PreviewMode)
	}
	// Saving a read-only truncated preview slice must never overwrite the original large file.
	origStat, _ := os.Stat(bigPath)
	m.saveCodeTab(bigTab, false)
	afterStat, _ := os.Stat(bigPath)
	if origStat.Size() != afterStat.Size() {
		t.Fatalf("read-only preview slice unexpectedly overwrote original file (%d -> %d)", origStat.Size(), afterStat.Size())
	}
}

func TestDiagnosticsBookmarksDefinitionViewOptsZenAndHeadlessRender(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	goPath := filepath.Join(dir, "broken.go")
	mdPath := filepath.Join(dir, "readme.md")
	_ = os.WriteFile(goPath, []byte("package demo\n// TODO: polish\nfunc Helper() {}\nfunc Bad( {\n\tHelper()\n}\n"), 0o644)
	_ = os.WriteFile(mdPath, []byte("# Title\n\nLive **markdown** split.\n"), 0o644)

	m.AddWorkspaceFoldersBatch([]string{dir})
	m.openWorkspaceFile(goPath)
	tab := m.activeCodeTab()
	if tab == nil || tab.State == nil {
		t.Fatal("expected broken.go tab to load")
	}

	// Diagnostics automatically populated
	if len(tab.Diagnostics) == 0 || tab.DiagErrCount == 0 {
		t.Fatalf("expected Go syntax error diagnostics, got count=%d errs=%d", len(tab.Diagnostics), tab.DiagErrCount)
	}
	if !m.JumpToNextDiagnostic(1) {
		t.Fatalf("expected JumpToNextDiagnostic to succeed")
	}

	// Bookmarks toggle + cycle + clear
	if !m.ToggleBookmarkAtLine(goPath, 3) {
		t.Fatalf("expected bookmark added on line 3")
	}
	if len(tab.State.GutterMarks) != 1 || tab.State.GutterMarks[0].Line != 2 {
		t.Fatalf("expected gutter mark synced at 0-based line 2, got %+v", tab.State.GutterMarks)
	}
	if !m.JumpToNextBookmark(1) {
		t.Fatalf("expected JumpToNextBookmark to succeed")
	}

	// Workspace symbols (#)
	m.OpenWorkspaceSymbolsModal()
	m.codeWS.QuickOpen.Query = "#Helper"
	m.refreshQuickOpenHits("#Helper")
	if m.cwsPower == nil || len(m.cwsPower.WSSymbolHits) == 0 || m.cwsPower.WSSymbolHits[0].Symbol.Name != "Helper" {
		t.Fatalf("expected Helper in workspace symbol hits, got %+v", m.cwsPower.WSSymbolHits)
	}
	m.codeWS.QuickOpen.Open = false

	// Editor View options propagate to editor.State
	m.SetEditorLineNumbers("relative")
	m.SetEditorWhitespace("all")
	m.SetEditorRulers([]int{80, 120})
	m.ToggleEditorIndentGuides()
	if tab.State.LineNumbers != editor.LineNumbersRelative || tab.State.Whitespace != editor.WhitespaceAll || len(tab.State.WrapGuides) != 2 || !tab.State.NoIndentGuides {
		t.Fatalf("view options did not apply to editor.State: ln=%v ws=%v rulers=%v noGuides=%v",
			tab.State.LineNumbers, tab.State.Whitespace, tab.State.WrapGuides, tab.State.NoIndentGuides)
	}

	// Zen mode enter & exit restores layout and sidebar collapsed state
	m.codeWS.Data.LayoutMode = codews.LayoutSplitH
	h.cfg.SidebarCollapsed = false
	m.ToggleZenMode()
	if !m.codeWS.zenModeActive || m.codeWS.Data.LayoutMode != codews.LayoutCodeOnly || !h.cfg.SidebarCollapsed {
		t.Fatalf("Zen mode enter failed: active=%v layout=%v collapsed=%v", m.codeWS.zenModeActive, m.codeWS.Data.LayoutMode, h.cfg.SidebarCollapsed)
	}
	m.ToggleZenMode()
	if m.codeWS.zenModeActive || m.codeWS.Data.LayoutMode != codews.LayoutSplitH || h.cfg.SidebarCollapsed {
		t.Fatalf("Zen mode exit failed to restore state: active=%v layout=%v collapsed=%v", m.codeWS.zenModeActive, m.codeWS.Data.LayoutMode, h.cfg.SidebarCollapsed)
	}

	// Headless GPU render across Problems modal, Bookmarks tab, and Markdown Split Preview with ZERO untracked reads!
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				m.Render(pal)
			})
		})
		h.Overlays().RenderAll(pal)
	}, 1280, 800, ui.TesterOptions{Dark: true})

	tt.Frame()
	m.OpenProblemsModal("current")
	tt.Frame()
	m.OpenProblemsModal("bookmarks")
	tt.Frame()
	m.cwsPower.ProblemsModal.Open = false
	m.bumpOverlayVisibility()
	tt.Frame()

	// Markdown Split Preview render
	m.openWorkspaceFile(mdPath)
	m.ToggleActiveMarkdownSplit()
	tt.Frame()

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("expected 0 untracked reactive reads across new editor views & modals, got %d: %v", len(untracked), untracked)
	}
}
