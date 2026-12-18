package ui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestFloatingSearchAutoFocusSelectAllAndPaste(t *testing.T) {
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	querySig := ui.NewSignal("old_query")
	openSig := ui.NewSignal(true)
	var inpRef *ui.TextInputElement

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(openSig.Get, func() {
				uikit.RenderFloatingFindOverlay(pal, uikit.FloatingFindBarProps{
					Key:         "test-float-find",
					Query:       querySig,
					InputRef:    &inpRef,
					Placeholder: "Search...",
					AriaLabel:   "Find",
					StatusText:  func() string { return "1 / 3" },
					PrevLabel:   "Prev",
					NextLabel:   "Next",
					CloseTip:    "Close",
					OnNext:      func() {},
					OnPrev:      func() {},
					OnClose:     func() { openSig.Set(false) },
				})
			})
		})
	}, 720, 320, ui.TesterOptions{Dark: true})

	tt.Frame()
	if inpRef == nil || !inpRef.Valid() {
		t.Fatal("expected floating search input ref to be mounted")
	}
	if !inpRef.Focused() {
		t.Fatal("expected floating search input to be auto-focused on mount")
	}
	// ReplaceAndSelectAllInput updates text and selects all so immediate paste/typing replaces it cleanly.
	uikit.ReplaceAndSelectAllInput(inpRef, "seeded_term")
	tt.Frame()
	if got := querySig.Peek(); got != "seeded_term" {
		t.Fatalf("expected seeded_term in signal, got %q", got)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads, got %v", got)
	}
}

func TestEditorFindBarRegexWholeWordInSelectionAndFocus(t *testing.T) {
	pal := uikit.PaletteFor(true)
	mod, _ := newTestCodeWSModule(t, true)
	tab := mod.activeCodeTab()
	if tab == nil || tab.EditBuf == nil || tab.State == nil {
		t.Fatal("expected active demo editor tab")
	}
	content := "foo bar fooBar\nfoo_1 foo\nitem=12\nitem=34\n"
	tab.EditBuf = editor.NewBuffer(content)
	tab.State = &editor.State{Buffer: tab.EditBuf}

	// Open Find Bar with single-line selection -> auto-seeds query
	tab.State.Select(0, 3) // "foo"
	mod.OpenCodeEditorFindBar()
	fb := &mod.ensureCWSPower().FindBar
	if !fb.Open || fb.Query != "foo" {
		t.Fatalf("expected FindBar open and seeded with 'foo', got open=%v query=%q", fb.Open, fb.Query)
	}

	// WholeWord mode matches 2 standalone "foo" (not "fooBar", not "foo_1")
	fb.WholeWord = true
	mod.syncCodeTabFindMatches(pal, tab, false)
	if len(fb.matches) != 2 {
		t.Fatalf("expected 2 whole-word matches for 'foo', got %d: %+v", len(fb.matches), fb.matches)
	}

	// Regex capture replacement ($1)
	fb.WholeWord = false
	fb.UseRegex = true
	fb.Query = `item=(\d+)`
	fb.ReplaceText = `num_$1`
	mod.syncCodeTabFindMatches(pal, tab, false)
	if len(fb.matches) != 2 || fb.RegexErr != "" {
		t.Fatalf("expected 2 regex matches without error, got len=%d err=%q", len(fb.matches), fb.RegexErr)
	}
	mod.replaceAllCodeTabMatches(pal, tab)
	after := tab.EditBuf.String()
	if !strings.Contains(after, "num_12") || !strings.Contains(after, "num_34") {
		t.Fatalf("expected regex $1 replacement, got:\n%s", after)
	}

	// Invalid regex records RegexErr without panicking
	fb.Query = `[unclosed`
	mod.syncCodeTabFindMatches(pal, tab, false)
	if fb.RegexErr == "" || len(fb.matches) != 0 {
		t.Fatalf("expected RegexErr for invalid regex, got err=%q matches=%d", fb.RegexErr, len(fb.matches))
	}

	// InSelection scopes matches strictly to [ScopeStart, ScopeEnd]
	fb.UseRegex = false
	fb.RegexErr = ""
	fb.Query = "foo"
	fb.InSelection = true
	fb.ScopeStart = 0
	fb.ScopeEnd = 14 // first line only: "foo bar fooBar"
	mod.syncCodeTabFindMatches(pal, tab, false)
	if len(fb.matches) != 2 {
		t.Fatalf("expected 2 matches inside first line selection, got %d: %+v", len(fb.matches), fb.matches)
	}

	mod.closeCodeEditorFindBar()
	if fb.Open {
		t.Fatal("expected closeCodeEditorFindBar to close bar")
	}
}

func TestNavigationHistoryAndQuickOpenModes(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	if len(mod.codeWS.Tabs) < 2 {
		t.Fatalf("expected at least 2 demo tabs, got %d", len(mod.codeWS.Tabs))
	}
	t0 := mod.codeWS.Tabs[0].Path
	t1 := mod.codeWS.Tabs[1].Path

	mod.openWorkspaceFileAtLine(t0, 1, 1)
	mod.recordNavLocation(t0, 20, 5)
	mod.openWorkspaceFileAtLine(t1, 8, 2)

	if !mod.CanNavigateBack() {
		t.Fatal("expected CanNavigateBack=true after recording navigation jumps")
	}
	mod.NavigateHistoryBack()
	if !equalPath(mod.codeWS.ActiveTabPath, t0) {
		t.Fatalf("expected back navigation to return to %s, got %s", t0, mod.codeWS.ActiveTabPath)
	}
	if !mod.CanNavigateForward() {
		t.Fatal("expected CanNavigateForward=true after going back")
	}
	mod.NavigateHistoryForward()
	if !equalPath(mod.codeWS.ActiveTabPath, t1) {
		t.Fatalf("expected forward navigation to return to %s, got %s", t1, mod.codeWS.ActiveTabPath)
	}

	// Outline modal opens and extracts symbols from active buffer
	tab := mod.activeCodeTab()
	tab.EditBuf = editor.NewBuffer("package p\n\nfunc Alpha() {}\nfunc Beta() {}\n")
	tab.State = &editor.State{Buffer: tab.EditBuf}
	tab.Name = "sample.go"
	mod.OpenOutlineModal("bet")
	om := &mod.ensureCWSPower().OutlineModal
	if !om.Open || om.Query != "bet" {
		t.Fatalf("expected OutlineModal open with query 'bet', got %+v", om)
	}
	syms := mod.ensureTabSymbols(tab)
	filtered := codews.FilterDocumentSymbols(syms, om.Query, 20)
	if len(filtered) != 1 || filtered[0].Name != "Beta" {
		t.Fatalf("expected filtered outline [Beta], got %+v", filtered)
	}
	mod.closeOutlineModal(false)
}

func TestTabPinPreviewReorderReopenMRUAndSplitEditor(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.go")
	f2 := filepath.Join(dir, "b.go")
	f3 := filepath.Join(dir, "c.go")
	for _, f := range []string{f1, f2, f3} {
		if err := os.WriteFile(f, []byte("package demo\n// "+filepath.Base(f)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Tabs = nil
	mod.codeWS.ActiveTabPath = ""

	// 1. Preview tabs: single-click preview replaces previous preview tab
	mod.openWorkspaceFilePreview(f1)
	if len(mod.codeWS.Tabs) != 1 || !mod.codeWS.Tabs[0].Preview {
		t.Fatalf("expected 1 preview tab for f1, got %+v", mod.codeWS.Tabs)
	}
	mod.openWorkspaceFilePreview(f2)
	if len(mod.codeWS.Tabs) != 1 || !equalPath(mod.codeWS.Tabs[0].Path, f2) || !mod.codeWS.Tabs[0].Preview {
		t.Fatalf("expected second single-click to reuse preview tab with f2, got %+v", mod.codeWS.Tabs)
	}
	// Promote preview tab -> subsequent preview opens a second tab
	mod.PromotePreviewCodeTab(f2)
	if mod.codeWS.Tabs[0].Preview {
		t.Fatal("expected PromotePreviewCodeTab to clear Preview")
	}
	mod.openWorkspaceFile(f1)
	mod.openWorkspaceFile(f3)
	if len(mod.codeWS.Tabs) != 3 {
		t.Fatalf("expected 3 tabs open, got %d", len(mod.codeWS.Tabs))
	}

	// 2. Pin tab moves it to front and protects it from Close Saved / Close Others
	mod.TogglePinCodeTab(f3)
	if !equalPath(mod.codeWS.Tabs[0].Path, f3) || !mod.codeWS.Tabs[0].Pinned {
		t.Fatalf("expected pinned f3 at index 0, got %s pinned=%v", mod.codeWS.Tabs[0].Path, mod.codeWS.Tabs[0].Pinned)
	}

	// 3. Reorder non-pinned tabs
	mod.ReorderCodeTab(f1, f2, false)
	if !equalPath(mod.codeWS.Tabs[1].Path, f1) {
		t.Fatalf("expected f1 reordered before f2 (index 1), got %s", mod.codeWS.Tabs[1].Path)
	}

	// 4. Close tab + Ctrl+Shift+T Reopen
	mod.activateCodeTab(f1)
	mod.CloseActiveCodeTab()
	if len(mod.codeWS.Tabs) != 2 {
		t.Fatalf("expected 2 tabs after closing f1, got %d", len(mod.codeWS.Tabs))
	}
	if !mod.ReopenLastClosedCodeTab() || len(mod.codeWS.Tabs) != 3 || !equalPath(mod.codeWS.ActiveTabPath, f1) {
		t.Fatalf("ReopenLastClosedCodeTab failed: len=%d active=%s", len(mod.codeWS.Tabs), mod.codeWS.ActiveTabPath)
	}

	// 5. MRU cycling (Ctrl+Tab)
	mod.activateCodeTab(f2)
	mod.activateCodeTab(f1)
	mod.CycleCodeTabMRU(1)
	if !equalPath(mod.codeWS.ActiveTabPath, f2) {
		t.Fatalf("expected MRU cycle to switch to previous tab f2, got %s", mod.codeWS.ActiveTabPath)
	}

	// 6. Split Editor (Ctrl+\) shares live EditBuf via SecondaryState
	mod.ToggleSplitEditor()
	if !mod.isSplitEditorActive() {
		t.Fatal("expected split editor active after ToggleSplitEditor")
	}
	secTab := mod.secondarySplitTab()
	if secTab == nil {
		t.Fatal("expected non-nil secondarySplitTab")
	}
	secState := mod.ensureTabSecondaryState(secTab)
	if secState == nil || secState.Buffer != secTab.EditBuf {
		t.Fatal("expected SecondaryState to share the same live EditBuf")
	}
	mod.SetSplitEditorMode("")
	if mod.isSplitEditorActive() {
		t.Fatal("expected split editor closed")
	}

	// 7. Close Saved keeps pinned f3 and removes unpinned clean f1, f2
	mod.closeSavedCodeTabs()
	if len(mod.codeWS.Tabs) != 1 || !equalPath(mod.codeWS.Tabs[0].Path, f3) {
		t.Fatalf("expected closeSavedCodeTabs to keep only pinned f3, got %d tabs", len(mod.codeWS.Tabs))
	}

	// 8. Compare Files modal
	mod.SelectFileForCompare(f1)
	mod.CompareFiles(f1, f2)
	if !mod.ensureCWSPower().CompareModal.Open || mod.ensureCWSPower().CompareModal.Diff == nil {
		t.Fatal("expected CompareFiles to open Diff modal")
	}
	mod.ensureCWSPower().CompareModal.Open = false
}

func TestExplorerCompactFoldersRevealCopyCutMoveAndRebind(t *testing.T) {
	dir := t.TempDir()
	deepDir := filepath.Join(dir, "src", "internal", "pkg")
	if err := os.MkdirAll(deepDir, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(deepDir, "hello.go")
	if err := os.WriteFile(filePath, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(dir, "target")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.DirCache = map[string][]codews.DirEntry{
		filepath.Join(dir, "src"):             {{Name: "internal", Path: filepath.Join(dir, "src", "internal"), IsDir: true}},
		filepath.Join(dir, "src", "internal"): {{Name: "pkg", Path: deepDir, IsDir: true}},
		deepDir:                               {{Name: "hello.go", Path: filePath, IsDir: false}},
	}

	// 1. Reveal in sidebar expands ancestor directories and sets PendingRevealPath
	if !mod.revealPathInSidebarTree(filePath) {
		t.Fatal("expected revealPathInSidebarTree to succeed")
	}
	if !equalPath(mod.codeWS.PendingRevealPath, filePath) {
		t.Fatalf("expected PendingRevealPath=%s, got %s", filePath, mod.codeWS.PendingRevealPath)
	}

	// 2. Compact Folders collapses expanded single-subdir chain "src/internal/pkg"
	dispName, leaf, _ := mod.resolveCompactDirChain("f1", dir, codews.DirEntry{
		Name: "src", Path: filepath.Join(dir, "src"), IsDir: true,
	})
	if dispName != "src/internal/pkg" || !equalPath(leaf.Path, deepDir) {
		t.Fatalf("expected compact chain 'src/internal/pkg' -> %s, got %q -> %s", deepDir, dispName, leaf.Path)
	}

	// 3. Duplicate creates copy sibling
	if !mod.DuplicateTreeEntry(filePath) {
		t.Fatal("expected DuplicateTreeEntry to succeed")
	}
	dupPath := filepath.Join(deepDir, "hello copy.go")
	if _, err := os.Stat(dupPath); err != nil {
		t.Fatalf("expected duplicate file %s to exist: %v", dupPath, err)
	}

	// 4. Internal Copy + Paste into dstDir
	mod.CopyTreeEntryToInternalClipboard(filePath)
	if !mod.HasInternalTreeClipboard() {
		t.Fatal("expected HasInternalTreeClipboard=true")
	}
	if !mod.PasteInternalTreeClipboardToDir(dstDir) {
		t.Fatal("expected PasteInternalTreeClipboardToDir to succeed")
	}
	if _, err := os.Stat(filepath.Join(dstDir, "hello.go")); err != nil {
		t.Fatalf("expected pasted copy in dstDir: %v", err)
	}

	// 5. Move entry into dstDir rebinds open tab path cleanly
	mod.openWorkspaceFile(dupPath)
	if !mod.MoveTreeEntryToDir(dupPath, dstDir) {
		t.Fatal("expected MoveTreeEntryToDir to succeed")
	}
	movedPath := filepath.Join(dstDir, "hello copy.go")
	if _, err := os.Stat(movedPath); err != nil {
		t.Fatalf("expected moved file %s: %v", movedPath, err)
	}
	if !equalPath(mod.codeWS.ActiveTabPath, movedPath) {
		t.Fatalf("expected open tab path rebound to %s, got %s", movedPath, mod.codeWS.ActiveTabPath)
	}
}

func TestTerminalCommandBlockJumpAndLinkFallback(t *testing.T) {
	dir := t.TempDir()
	subFile := filepath.Join(dir, "pkg", "worker.go")
	if err := os.MkdirAll(filepath.Dir(subFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subFile, []byte("package pkg\n\nfunc Work() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Data.LayoutMode = codews.LayoutTermOnly // hidden editor initially

	term := newCommandNavigationTerminal(t, 2)
	pane := &embeddedTermPane{ID: "p1", Term: term}
	for _, step := range []struct {
		up     bool
		offset int
	}{{true, 26}, {true, 0}, {false, 26}} {
		if !mod.jumpEmbeddedPaneCommandBlock(pane, step.up) || term.ScrollPosition().Offset != step.offset {
			t.Fatalf("command jump offset: %+v, want %d", term.ScrollPosition(), step.offset)
		}
	}
	if !mod.jumpEmbeddedPaneCommandBlock(pane, false) || !term.ScrollPosition().AtBottom {
		t.Fatal("did not return to live prompt")
	}
	term.Feed([]byte("\x1b[?1049h"))
	if mod.jumpEmbeddedPaneCommandBlock(pane, true) {
		t.Fatal("alternate-screen shortcut was consumed")
	}

	// 2. Multi-root workspace fallback link resolution + auto-reveal editor from LayoutTerminal
	done := make(chan struct{}, 1)
	mod.term.StatPath = os.Stat
	// In headless test (no window), updateUI runs synchronously inside goroutine; poll briefly.
	if !mod.openValidatedLocalTerminalPath(&embeddedTermPane{Spec: termkit.LaunchSpec{Dir: t.TempDir()}}, "pkg/worker.go:3:1") {
		t.Fatal("expected openValidatedLocalTerminalPath to accept relative path")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if equalPath(mod.codeWS.ActiveTabPath, subFile) {
			done <- struct{}{}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	select {
	case <-done:
	default:
		t.Fatalf("expected terminal link jump to open %s, activeTab=%q", subFile, mod.codeWS.ActiveTabPath)
	}
	if mod.codeWS.Data.LayoutMode == codews.LayoutTermOnly {
		t.Fatal("expected JumpToLocation to switch out of terminal-only mode so editor becomes visible")
	}
}

func TestSplitHAndEditorExtrasReactivityZeroUntracked(t *testing.T) {
	m, h := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutSplitH
	m.ToggleSplitEditor()
	m.OpenOutlineModal()

	// Ensure clipboard compare path compiles & runs cleanly with synthetic transfer data.
	_ = transfer.Text

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(264), s.Height(s.Fill)).Children(func() {
				m.RenderSidebar(pal)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				m.Render(pal)
			})
		})
		h.Overlays().RenderAll(pal)
	}, 1400, 860, ui.TesterOptions{Dark: true})

	tt.Frame()
	tt.Frame()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads with Breadcrumbs/StickyScroll/StatusBar/SplitEditor/Outline mounted, got %v", got)
	}
}

func TestCopyDirRecursiveDeepTreeAndMoveSafety(t *testing.T) {
	dir := t.TempDir()
	srcRoot := filepath.Join(dir, "src")
	cur := srcRoot
	// Create 36 nested directories (exceeds legacy 32-level silent drop cap).
	for i := 0; i < 36; i++ {
		cur = filepath.Join(cur, "d")
	}
	if err := os.MkdirAll(cur, 0o755); err != nil {
		t.Fatal(err)
	}
	deepFile := filepath.Join(cur, "leaf.txt")
	if err := os.WriteFile(deepFile, []byte("deep payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstRoot := filepath.Join(dir, "dst")
	if err := copyDirRecursive(srcRoot, dstRoot, 0); err != nil {
		t.Fatalf("copyDirRecursive failed on 36-level tree: %v", err)
	}
	copiedLeaf := strings.Replace(deepFile, srcRoot, dstRoot, 1)
	got, err := os.ReadFile(copiedLeaf)
	if err != nil || string(got) != "deep payload" {
		t.Fatalf("deep leaf file missing after copyDirRecursive: got=%q err=%v", string(got), err)
	}
	// Exceeding maxCopyDirDepth must return an explicit error (NEVER nil!).
	if err := copyDirRecursive(srcRoot, filepath.Join(dir, "overflow"), maxCopyDirDepth+1); err == nil {
		t.Fatal("expected copyDirRecursive to return explicit error when depth exceeds maxCopyDirDepth")
	}
}

func TestSecondarySplitRebindsReloadAndRoutesFocusedShortcuts(t *testing.T) {
	dir := t.TempDir()
	fMain := filepath.Join(dir, "main.go")
	fVue := filepath.Join(dir, "App.vue")
	if err := os.WriteFile(fMain, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fVue, []byte("<template>v1</template>\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fMain)
	mod.openWorkspaceFile(fVue)
	mod.activateCodeTab(fMain)
	mod.OpenFileInSecondarySplit(fVue)

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.renderSecondarySplitEditorPane(pal)
	}, 640, 480, ui.TesterOptions{Dark: true})
	tt.Frame()

	secTab := mod.secondarySplitTab()
	if secTab == nil || !equalPath(secTab.Path, fVue) {
		t.Fatalf("expected secondary tab App.vue, got %+v", secTab)
	}
	oldBuf := secTab.EditBuf

	// 1. Reload replaces EditBuf with a new instance; secondary pane must rebind cleanly.
	if err := os.WriteFile(fVue, []byte("<template>v2</template>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mod.reloadCodeTab(secTab)
	tt.Frame()
	if secTab.EditBuf == oldBuf {
		t.Fatal("expected reloadCodeTab to allocate replacement EditBuf")
	}
	if secTab.SecondaryState == nil || secTab.SecondaryState.Buffer != secTab.EditBuf {
		t.Fatal("secondary pane stayed bound to orphaned buffer after reload")
	}

	// 2. Focus secondary pane -> edits & Ctrl+S / Ctrl+F / Format target App.vue (NOT main.go).
	mod.codeWS.FocusedSplitPane = 1
	mainTab := mod.activeCodeTab()
	mainTab.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "// unsaved primary\n"})
	secTab.EditBuf.Edit(editor.Edit{Start: 0, End: len(secTab.EditBuf.String()), Text: "<template>saved-right</template>\n"})

	mod.saveActiveCodeTab()
	if secTab.modified() {
		t.Fatal("expected focused secondary App.vue to be saved cleanly")
	}
	if !mainTab.modified() {
		t.Fatal("primary main.go should remain untouched when saving focused secondary pane")
	}
	diskVue, _ := os.ReadFile(fVue)
	if string(diskVue) != "<template>saved-right</template>\n" {
		t.Fatalf("App.vue on disk = %q, want saved-right", string(diskVue))
	}

	// Ctrl+F targets secondary pane
	mod.OpenCodeEditorFindBar()
	fb := &mod.ensureCWSPower().FindBar
	if !fb.TargetSecondary || !equalPath(fb.TabPath, fVue) {
		t.Fatalf("expected FindBar to target secondary App.vue, got secondary=%v path=%q", fb.TargetSecondary, fb.TabPath)
	}
	mod.closeCodeEditorFindBar()
}

func TestMRUCycleThreeTabs(t *testing.T) {
	dir := t.TempDir()
	fA := filepath.Join(dir, "a.go")
	fB := filepath.Join(dir, "b.go")
	fC := filepath.Join(dir, "c.go")
	for _, f := range []string{fA, fB, fC} {
		if err := os.WriteFile(f, []byte("package p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fC)
	mod.openWorkspaceFile(fB)
	mod.openWorkspaceFile(fA) // MRU order: [A, B, C], active = A

	mod.CycleCodeTabMRU(1)
	if !equalPath(mod.codeWS.ActiveTabPath, fB) {
		t.Fatalf("1st Ctrl+Tab want B, got %s", mod.codeWS.ActiveTabPath)
	}
	mod.CycleCodeTabMRU(1)
	if !equalPath(mod.codeWS.ActiveTabPath, fC) {
		t.Fatalf("2nd Ctrl+Tab want C (3rd MRU tab), got %s", mod.codeWS.ActiveTabPath)
	}
	mod.CycleCodeTabMRU(1)
	if !equalPath(mod.codeWS.ActiveTabPath, fA) {
		t.Fatalf("3rd Ctrl+Tab should wrap to A, got %s", mod.codeWS.ActiveTabPath)
	}
}

func TestFindInSelectionClearedAcrossTabsAndClose(t *testing.T) {
	pal := uikit.PaletteFor(true)
	mod, _ := newTestCodeWSModule(t, true)
	if len(mod.codeWS.Tabs) < 2 {
		t.Fatal("expected >= 2 demo tabs")
	}
	tabA := mod.codeWS.Tabs[0]
	tabB := mod.codeWS.Tabs[1]
	tabA.EditBuf = editor.NewBuffer("alpha\nbeta\ngamma\n")
	tabA.State = &editor.State{Buffer: tabA.EditBuf}
	tabB.EditBuf = editor.NewBuffer("0123456789\nneedle_at_bottom\n")
	tabB.State = &editor.State{Buffer: tabB.EditBuf}

	mod.activateCodeTab(tabA.Path)
	tabA.State.Select(0, 10) // multi-line selection in A -> activates InSelection
	mod.OpenCodeEditorFindBar()
	fb := &mod.ensureCWSPower().FindBar
	if !fb.InSelection || fb.ScopeEnd != 10 {
		t.Fatalf("expected InSelection [0,10] in tab A, got inSel=%v [%d,%d]", fb.InSelection, fb.ScopeStart, fb.ScopeEnd)
	}

	// Switch to tab B and search for text past byte 10 -> must NOT retain A's [0,10] scope!
	mod.activateCodeTab(tabB.Path)
	fb.Query = "needle_at_bottom"
	mod.syncCodeTabFindMatches(pal, tabB, false)
	if fb.InSelection || len(fb.matches) != 1 {
		t.Fatalf("tab B leaked A's selection scope: inSel=%v matches=%+v", fb.InSelection, fb.matches)
	}

	// Closing FindBar also clears InSelection
	fb.InSelection = true
	fb.ScopeStart, fb.ScopeEnd = 0, 5
	mod.closeCodeEditorFindBar()
	if fb.InSelection || fb.ScopeEnd != 0 {
		t.Fatalf("closeCodeEditorFindBar left stale InSelection state: %+v", fb)
	}
}

func TestWorkspaceReplaceDebounceConsistencyAndBeyondPreviewCap(t *testing.T) {
	dir := t.TempDir()
	const totalFiles = 305
	for i := 0; i < totalFiles; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f_%03d.txt", i))
		if err := os.WriteFile(p, []byte("alpha_token beta_token\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.host = nil // auto-confirm in headless test
	pw := mod.ensureCWSPower()
	sm := &pw.SearchModal

	// 1. Run preview search for alpha_token -> capped at 300 preview hits (Truncated=true).
	sm.Query = "alpha_token"
	mod.runWorkspaceContentSearchAsync()
	if len(sm.Hits) != codews.DefaultContentSearchMaxResults || !sm.Truncated {
		t.Fatalf("expected truncated 300-hit preview, got len=%d truncated=%v", len(sm.Hits), sm.Truncated)
	}

	// 2. Immediately change query to beta_token (simulating mid-150ms debounce while sm.Hits still holds alpha_token!)
	//    and trigger Replace All -> must replace beta_token across ALL 305 files and leave alpha_token untouched!
	sm.Query = "beta_token"
	sm.ReplaceText = "GAMMA"
	mod.requestWorkspaceReplaceAll()

	for i := 0; i < totalFiles; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f_%03d.txt", i))
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != "alpha_token GAMMA\n" {
			t.Fatalf("file %d = %q, want %q", i, string(b), "alpha_token GAMMA\n")
		}
	}
}

func TestCRLFSelectionPersistsOnSaveWithoutCleanup(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "crlf_test.txt")
	if err := os.WriteFile(fp, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Data.TrimTrailingOnSave = false
	mod.codeWS.Data.InsertNewlineOnSave = false
	mod.openWorkspaceFile(fp)
	tab := mod.activeCodeTab()
	if tab == nil || tab.LineEnding != "LF" {
		t.Fatalf("expected LF tab loaded, got %+v", tab)
	}

	mod.convertTabLineEnding(tab, "CRLF")
	if !tab.modified() {
		t.Fatal("expected switching LF -> CRLF to mark tab modified")
	}
	mod.saveCodeTab(tab, false)
	raw, err := os.ReadFile(fp)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "a\r\nb\r\n" {
		t.Fatalf("saved bytes = %q, want \"a\\r\\nb\\r\\n\"", string(raw))
	}
	if tab.modified() {
		t.Fatal("expected tab to be clean right after CRLF save")
	}
}

func TestAutoSavePerTabTimersAndOffCancellation(t *testing.T) {
	dir := t.TempDir()
	fA := filepath.Join(dir, "a.txt")
	fB := filepath.Join(dir, "b.txt")
	_ = os.WriteFile(fA, []byte("initA\n"), 0o644)
	_ = os.WriteFile(fB, []byte("initB\n"), 0o644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.SetAutoSaveMode("afterDelay")
	mod.openWorkspaceFile(fA)
	mod.openWorkspaceFile(fB)

	tabA := mod.codeWS.Tabs[0]
	tabB := mod.codeWS.Tabs[1]

	// Scheduling timers for A and B creates two independent generation slots (editing B does not bump A's gen).
	mod.scheduleAutoSaveAfterDelay(tabA)
	genA := mod.codeWS.autoSaveGens[canonicalTabPathKey(fA)]
	mod.scheduleAutoSaveAfterDelay(tabB)
	if mod.codeWS.autoSaveGens[canonicalTabPathKey(fA)] != genA {
		t.Fatal("scheduling auto-save for tab B invalidated tab A's generation")
	}

	// Switching Auto Save to Off bumps all gens and clears pending timer map.
	mod.SetAutoSaveMode("off")
	if len(mod.codeWS.autoSaveTimers) != 0 {
		t.Fatalf("expected 0 pending timers after SetAutoSaveMode(off), got %d", len(mod.codeWS.autoSaveTimers))
	}
	if mod.codeWS.autoSaveGens[canonicalTabPathKey(fA)] <= genA {
		t.Fatal("expected SetAutoSaveMode(off) to invalidate prior timer generations")
	}
}

func TestCompareFileRejectsOversizeBeforeRead(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "huge.bin")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxCompareFileBytes + 4096); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	if _, err := readFileContentForCompareFS(bigPath); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected file too large error from stat guard, got err=%v", err)
	}
}

func TestInternalTreeClipboardInvalidatedByExternalClipboard(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "first.txt")
	_ = os.WriteFile(f1, []byte("one"), 0o644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.CopyTreeEntryToInternalClipboard(f1)
	if !mod.isInternalTreeClipboardCurrent(nil) {
		t.Fatal("expected internal tree clipboard current right after copy")
	}
	// Simulate an external OS clipboard sequence advance (e.g. screenshot or Explorer Ctrl+C).
	mod.codeWS.TreeClipboardSeq = osClipboardSequenceNumber() + 1
	if osClipboardSequenceNumber() != 0 {
		if mod.isInternalTreeClipboardCurrent(nil) {
			t.Fatal("expected internal tree clipboard to invalidate when OS clipboard sequence changes")
		}
		if mod.HasInternalTreeClipboard() {
			t.Fatal("expected stale internal tree clipboard to be cleared after invalidation")
		}
	}
}

func TestEmbeddedPaneFragmentedKittyPasteMode(t *testing.T) {
	pane := &embeddedTermPane{}
	pane.updateBracketedPasteMode([]byte("prefix \x1b[?55"))
	if pane.kittyPasteMode.Load() {
		t.Fatal("partial sequence must not enable kittyPasteMode")
	}
	pane.updateBracketedPasteMode([]byte("22h suffix"))
	if !pane.kittyPasteMode.Load() {
		t.Fatal("expected fragmented DECSET 5522 (ESC[?55 + 22h) to enable kittyPasteMode")
	}
	pane.updateBracketedPasteMode([]byte("\x1b[?552"))
	pane.updateBracketedPasteMode([]byte("2l"))
	if pane.kittyPasteMode.Load() {
		t.Fatal("expected fragmented DECRST 5522 to disable kittyPasteMode")
	}
	pane.updateBracketedPasteMode([]byte("\x1b[?5522h\x1b[!"))
	pane.updateBracketedPasteMode([]byte("p"))
	if pane.kittyPasteMode.Load() {
		t.Fatal("expected fragmented DECSTR to reset kittyPasteMode")
	}
}

func TestTerminalCommandJumpDuplicateCommandsAndBottomReset(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	term := newCommandNavigationTerminal(t, 3)
	pane := &embeddedTermPane{ID: "p-dup", Term: term}
	for _, step := range []struct {
		up     bool
		offset int
	}{{true, 52}, {true, 26}, {true, 0}, {false, 26}, {false, 52}} {
		if !mod.jumpEmbeddedPaneCommandBlock(pane, step.up) || term.ScrollPosition().Offset != step.offset {
			t.Fatalf("duplicate command jump: %+v want offset=%d", term.ScrollPosition(), step.offset)
		}
	}
	if !mod.jumpEmbeddedPaneCommandBlock(pane, false) || !term.ScrollPosition().AtBottom {
		t.Fatal("did not return to live prompt")
	}
}

func TestGitStashRefreshHunkGuardAndGutterHeadReload(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "core.autocrlf", "false")
	fA := filepath.Join(repo, "a.txt")
	_ = os.WriteFile(fA, []byte("v1\n"), 0o644)
	runGit("add", "a.txt")
	runGit("commit", "-m", "v1")

	// 1. Git Gutter DiffBase updates when HEAD changes
	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: repo}}
	mod.openWorkspaceFile(fA)
	tab := mod.activeCodeTab()
	if tab == nil || tab.State == nil {
		t.Fatal("expected opened git file tab")
	}
	mod.loadTabGitHeadDiffBaseAsync(tab)
	if tab.GitHeadBuf == nil || tab.GitHeadBuf.String() != "v1\n" {
		t.Fatalf("initial GitHeadBuf = %v, want v1", tab.GitHeadBuf)
	}
	_ = os.WriteFile(fA, []byte("v2\n"), 0o644)
	runGit("add", "a.txt")
	runGit("commit", "-m", "v2")
	mod.refreshOpenTabsGitHeadDiffBase(repo)
	if tab.State.DiffBase == nil || tab.State.DiffBase.String() != "v2\n" {
		t.Fatalf("expected refreshed DiffBase to equal new HEAD v2, got %q", tab.State.DiffBase.String())
	}

	// 2. Switching selected file clears stale DiffHunks immediately and rejects stale hunk ops
	g := mod.ensureGitUI()
	rm := &g.Review
	rm.RepoRoot = repo
	rm.FolderPath = repo
	rm.SelectedRelPath = "a.txt"
	rm.DiffHunksPath = "a.txt"
	rm.DiffHunks = []gitops.DiffHunk{{Index: 0, Patch: "--- a/a.txt\n+++ b/a.txt\n"}}
	mod.selectGitReviewFile("b.txt", false)
	if len(rm.DiffHunks) != 0 || rm.DiffHunksPath != "" {
		t.Fatalf("selectGitReviewFile did not clear stale DiffHunks: len=%d path=%q", len(rm.DiffHunks), rm.DiffHunksPath)
	}
	// Stale hunk op for a.txt while b.txt is selected must be ignored (ActionBusy stays false)
	rm.DiffLoading = false
	mod.runGitHunkOpAsync("revert", "a.txt", false, gitops.DiffHunk{Patch: "--- a/a.txt\n+++ b/a.txt\n"})
	if rm.ActionBusy {
		t.Fatal("stale hunk operation for a.txt should have been rejected while b.txt is selected")
	}

	// 3. Stash Pop refreshes rm.Stashes immediately (2 -> 1)
	_ = os.WriteFile(fA, []byte("stash1\n"), 0o644)
	runGit("stash", "push", "-m", "s1")
	_ = os.WriteFile(fA, []byte("stash2\n"), 0o644)
	runGit("stash", "push", "-m", "s2")
	rm.Stashes = []gitops.StashEntry{{Ref: "stash@{0}", Message: "s2"}, {Ref: "stash@{1}", Message: "s1"}}
	rm.ActionBusy = false
	mod.runGitStashOpAsync("pop", "stash@{0}", "", false)
	dl := time.Now().Add(4 * time.Second)
	for time.Now().Before(dl) && (rm.ActionBusy || len(rm.Stashes) != 1) {
		time.Sleep(20 * time.Millisecond)
	}
	if len(rm.Stashes) != 1 {
		t.Fatalf("expected Stashes refreshed from 2 -> 1 after pop, got %d: %+v", len(rm.Stashes), rm.Stashes)
	}
}

func TestStickyScrollNotificationMatchesPostScrollY(t *testing.T) {
	var lines []string
	for i := 1; i <= 120; i++ {
		lines = append(lines, fmt.Sprintf("line %03d", i))
	}
	buf := editor.NewBuffer(strings.Join(lines, "\n") + "\n")
	st := &editor.State{Buffer: buf}
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

	lastNotified := -1.0
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			uikit.RenderEditorWithMinimap(st, pal, uikit.EditorMinimapOptions{
				Key:         "sticky-scroll-test",
				HideMinimap: true,
				OnScrollChange: func(sy float64) {
					lastNotified = sy
				},
			})
		})
	}, 720, 320, ui.TesterOptions{Dark: true})

	tt.Frame()
	st.SetScrollY(180.0)
	tt.Frame()
	if lastNotified != 180.0 {
		t.Fatalf("OnScrollChange notified %.1f after scrolling viewport to 180.0, want 180.0", lastNotified)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads during scroll sync, got %v", got)
	}
}

func TestConcurrentFileCopiesNeverOverwrite(t *testing.T) {
	base := t.TempDir()
	outDir := filepath.Join(base, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const workers = 10
	srcPaths := make([]string, workers)
	for i := 0; i < workers; i++ {
		sub := filepath.Join(base, fmt.Sprintf("src_%d", i))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(sub, "same.txt")
		if err := os.WriteFile(p, []byte(fmt.Sprintf("payload-%02d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		srcPaths[i] = p
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	dsts := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			dsts[idx], _, errs[idx] = copyEntryIntoDirUnique(srcPaths[idx], outDir, false)
		}(i)
	}
	close(start)
	wg.Wait()

	seenDst := map[string]bool{}
	seenPayload := map[string]bool{}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if seenDst[dsts[i]] {
			t.Fatalf("duplicate destination claimed by concurrent copies: %s", dsts[i])
		}
		seenDst[dsts[i]] = true
		raw, err := os.ReadFile(dsts[i])
		if err != nil {
			t.Fatalf("read copied file %s: %v", dsts[i], err)
		}
		seenPayload[string(raw)] = true
	}
	if len(seenPayload) != workers {
		t.Fatalf("expected %d distinct payloads preserved, got %d", workers, len(seenPayload))
	}
}

func TestGitStashCallbackIgnoresSwitchedRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	initRepoWithStash := func(stashMsg string) string {
		repo := t.TempDir()
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
				"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, string(out))
			}
		}
		runGit("init", "-b", "main")
		runGit("config", "core.autocrlf", "false")
		f := filepath.Join(repo, "f.txt")
		_ = os.WriteFile(f, []byte("base\n"), 0o644)
		runGit("add", "f.txt")
		runGit("commit", "-m", "init")
		_ = os.WriteFile(f, []byte("s1-"+stashMsg+"\n"), 0o644)
		runGit("stash", "push", "-m", stashMsg+"-old")
		_ = os.WriteFile(f, []byte("s2-"+stashMsg+"\n"), 0o644)
		runGit("stash", "push", "-m", stashMsg+"-top")
		return repo
	}

	repoA := initRepoWithStash("A")
	repoB := initRepoWithStash("B")

	mod, _ := newTestCodeWSModule(t, false)
	var cbMu sync.Mutex
	var queued []func()
	doneCh := make(chan struct{}, 1)
	mod.uiUpdateHook = func(fn func()) {
		cbMu.Lock()
		queued = append(queued, fn)
		cbMu.Unlock()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}

	g := mod.ensureGitUI()
	rm := &g.Review
	rm.RepoRoot = repoA
	rm.FolderPath = repoA
	rm.Stashes = []gitops.StashEntry{{Ref: "stash@{0}", Message: "A-top"}, {Ref: "stash@{1}", Message: "A-old"}}

	// Launch stash drop on repoA, then switch the review panel to repoB before repoA's callback runs.
	mod.runGitStashOpAsync("drop", "stash@{0}", "", false)
	rm.RepoRoot = repoB
	rm.FolderPath = repoB
	rm.ReviewRepoGen++
	rm.ActionBusy = false
	rm.Stashes = []gitops.StashEntry{{Ref: "stash@{0}", Message: "B-keep"}}

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for repoA stash op completion")
	}
	cbMu.Lock()
	cbs := append([]func(){}, queued...)
	cbMu.Unlock()
	for _, fn := range cbs {
		fn()
	}

	if len(rm.Stashes) != 1 || rm.Stashes[0].Message != "B-keep" {
		t.Fatalf("repoA stash callback overwrote repoB stash list: %+v", rm.Stashes)
	}
}

func TestFindInSelectionCollapseNeverEscapesScope(t *testing.T) {
	pal := uikit.PaletteFor(true)
	mod, _ := newTestCodeWSModule(t, true)
	tab := mod.codeWS.Tabs[0]
	tab.EditBuf = editor.NewBuffer("foo\nfoo\n")
	tab.State = &editor.State{Buffer: tab.EditBuf}
	mod.activateCodeTab(tab.Path)

	tab.State.Select(0, 4) // selects first "foo\n"
	mod.OpenCodeEditorReplaceBar()
	fb := &mod.ensureCWSPower().FindBar
	fb.InSelection = true
	fb.ScopeStart = 0
	fb.ScopeEnd = 4
	fb.Query = "foo"
	fb.ReplaceText = ""

	// Replace inside [0,4) -> "foo" deleted, leaving "\n" (Scope [0,1)); delete "\n" too so Scope collapses [0,0).
	mod.replaceCurrentCodeTabMatch(pal, tab)
	tab.EditBuf.Edit(editor.Edit{Start: 0, End: 1, Text: ""})
	fb.ScopeEnd = fb.ScopeStart // 0 == 0
	mod.syncCodeTabFindMatches(pal, tab, true)

	if !fb.InSelection {
		t.Fatal("expected InSelection to stay active when selection scope collapses to empty")
	}
	if len(fb.matches) != 0 {
		t.Fatalf("collapsed selection scope escaped to full document: matches=%v", fb.matches)
	}
	// Clicking Replace All must NOT touch out-of-scope second "foo".
	mod.replaceAllCodeTabMatches(pal, tab)
	if got := tab.EditBuf.String(); got != "foo\n" {
		t.Fatalf("out-of-scope text modified after collapsed selection replace: got %q, want \"foo\\n\"", got)
	}
}

func TestSecondarySplitTypingSchedulesAutoSave(t *testing.T) {
	dir := t.TempDir()
	fLeft := filepath.Join(dir, "left.go")
	fRight := filepath.Join(dir, "right.go")
	_ = os.WriteFile(fLeft, []byte("package main\nfunc Left() {}\n"), 0o644)
	_ = os.WriteFile(fRight, []byte("package main\nfunc Right() {}\n"), 0o644)

	mod, _ := newTestCodeWSModule(t, false)
	defer mod.cancelAllAutoSaveTimers()
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.SetAutoSaveMode("afterDelay")
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fLeft)
	mod.openWorkspaceFile(fRight)
	mod.activateCodeTab(fLeft)
	mod.OpenFileInSecondarySplit(fRight)
	mod.uiUpdateHook = func(fn func()) { fn() }

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.renderSecondarySplitEditorPane(pal)
	}, 640, 480, ui.TesterOptions{Dark: true})
	tt.Frame()

	secTab := mod.secondarySplitTab()
	if secTab == nil || secTab.EditBuf == nil {
		t.Fatal("expected secondary split tab")
	}
	secTab.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "// typed right\n"})
	tt.Frame()

	if mod.codeWS.autoSaveTimers[canonicalTabPathKey(fRight)] == nil {
		t.Fatal("typing in secondary split pane did not schedule afterDelay auto-save timer")
	}
}

func TestAutoSaveRetriesAfterSlowInFlightSave(t *testing.T) {
	dir := t.TempDir()
	fPath := filepath.Join(dir, "slow.txt")
	_ = os.WriteFile(fPath, []byte("v1\n"), 0o644)

	mod, _ := newTestCodeWSModule(t, false)
	defer mod.cancelAllAutoSaveTimers()
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.SetAutoSaveMode("afterDelay")
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fPath)
	tab := mod.activeCodeTab()
	if tab == nil || tab.EditBuf == nil {
		t.Fatal("expected active tab")
	}
	var mu sync.Mutex
	mod.uiUpdateHook = func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		fn()
	}
	// Simulate an in-flight slow save while user edits again.
	tab.Saving = true
	tab.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "v2\n"})
	mod.scheduleAutoSaveAfterDelay(tab)

	// Wait past the 1s debounce so the timer fires while Saving is still true.
	time.Sleep(1150 * time.Millisecond)

	mu.Lock()
	pending := tab.autoSavePending
	retryTimer := mod.codeWS.autoSaveTimers[canonicalTabPathKey(fPath)]
	mu.Unlock()
	if !pending || retryTimer == nil {
		t.Fatalf("expected auto-save retry scheduled while previous save busy: pending=%v retryTimer=%v", pending, retryTimer != nil)
	}
}

func TestSecondaryOutlineRendersAndJumpsFocusedPane(t *testing.T) {
	dir := t.TempDir()
	fPrimary := filepath.Join(dir, "left.go")
	fSecondary := filepath.Join(dir, "right.go")
	_ = os.WriteFile(fPrimary, []byte("package main\nfunc PrimaryOnly() {}\n"), 0o644)
	_ = os.WriteFile(fSecondary, []byte("package main\n\nfunc SecondaryFirst() {}\nfunc SecondaryOnly() {}\n"), 0o644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fPrimary)
	mod.openWorkspaceFile(fSecondary)
	mod.activateCodeTab(fPrimary)
	mod.OpenFileInSecondarySplit(fSecondary)
	mod.codeWS.FocusedSplitPane = 1

	mod.OpenOutlineModal()
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.renderOutlineModal(pal)
	}, 720, 540, ui.TesterOptions{Dark: true})
	tt.Frame()

	if !tt.HasText("SecondaryOnly") {
		t.Fatalf("expected secondary outline to render SecondaryOnly, texts=%v", tt.Texts())
	}
	if tt.HasText("PrimaryOnly") {
		t.Fatalf("secondary outline leaked PrimaryOnly symbol: texts=%v", tt.Texts())
	}
	if err := tt.Click("SecondaryOnly"); err != nil {
		t.Fatalf("click SecondaryOnly: %v", err)
	}
	tt.Frame()
	secTab := mod.secondarySplitTab()
	if secTab == nil || secTab.SecondaryState == nil {
		t.Fatal("expected secondary state")
	}
	if gotLine := secTab.SecondaryState.CursorPos().Line + 1; gotLine != 4 {
		t.Fatalf("secondary cursor line after outline jump = %d, want 4", gotLine)
	}
	if !equalPath(mod.codeWS.ActiveTabPath, fPrimary) {
		t.Fatalf("jumping in secondary outline should not hijack primary tab; got %s", mod.codeWS.ActiveTabPath)
	}
}

func TestMRUCycleResetsOnCtrlRelease(t *testing.T) {
	dir := t.TempDir()
	fA := filepath.Join(dir, "a.go")
	fB := filepath.Join(dir, "b.go")
	fC := filepath.Join(dir, "c.go")
	for _, f := range []string{fA, fB, fC} {
		_ = os.WriteFile(f, []byte("package p\n"), 0o644)
	}
	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fC)
	mod.openWorkspaceFile(fB)
	mod.openWorkspaceFile(fA) // MRU: [A, B, C], active=A

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.focusContext = c
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.registerWorkspaceShortcuts()
		})
	}, 640, 480, ui.TesterOptions{Dark: true})
	tt.Frame()

	// Two independent Ctrl+Tab presses (Ctrl released between them) must toggle A -> B -> A.
	tt.HoldModifiers(ui.Ctrl)
	tt.Key(ui.Ctrl, ui.KeyTab)
	if !equalPath(mod.codeWS.ActiveTabPath, fB) {
		t.Fatalf("1st Ctrl+Tab want B, got %s", mod.codeWS.ActiveTabPath)
	}
	tt.HoldModifiers(0) // release Ctrl -> commits B as head of MRU [B, A, C]
	tt.HoldModifiers(ui.Ctrl)
	tt.Key(ui.Ctrl, ui.KeyTab)
	if !equalPath(mod.codeWS.ActiveTabPath, fA) {
		t.Fatalf("2nd independent Ctrl+Tab after releasing Ctrl should toggle back to A, got %s", mod.codeWS.ActiveTabPath)
	}

	// Keeping Ctrl held across consecutive Tabs must traverse all 3 tabs: A -> B -> C.
	tt.Key(ui.Ctrl, ui.KeyTab)
	if !equalPath(mod.codeWS.ActiveTabPath, fC) {
		t.Fatalf("continuous Ctrl+Tab while holding Ctrl should reach C, got %s", mod.codeWS.ActiveTabPath)
	}
	tt.HoldModifiers(0)
}

func TestCloseWorkspaceSearchCancelsReplaceScanConfirmation(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 40; i++ {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("f_%02d.txt", i)), []byte("needle_x\n"), 0o644)
	}
	mod, h := newTestCodeWSModule(t, false)
	var cbMu sync.Mutex
	var cbs []func()
	doneCh := make(chan struct{}, 1)
	mod.uiUpdateHook = func(fn func()) {
		cbMu.Lock()
		cbs = append(cbs, fn)
		cbMu.Unlock()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	pw := mod.ensureCWSPower()
	sm := &pw.SearchModal
	sm.Open = true
	sm.ShowReplace = true
	sm.Query = "needle_x"
	sm.ReplaceText = "replaced_x"

	mod.requestWorkspaceReplaceAll()
	mod.closeWorkspaceSearchModal()

	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
	}
	cbMu.Lock()
	pending := append([]func(){}, cbs...)
	cbMu.Unlock()
	for _, fn := range pending {
		fn()
	}

	h.mu.Lock()
	confirmCount := len(h.confirms)
	h.mu.Unlock()
	if confirmCount != 0 {
		t.Fatalf("cancelled/closed search still triggered %d destructive Replace All confirmations", confirmCount)
	}
}

func TestDraftSnapshotRestoresUnsavedLineEnding(t *testing.T) {
	dir := t.TempDir()
	fPath := filepath.Join(dir, "eol.txt")
	_ = os.WriteFile(fPath, []byte("line1\nline2\n"), 0o644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fPath)
	tab := mod.activeCodeTab()
	if tab == nil || tab.LineEnding != "LF" {
		t.Fatalf("expected initial LF tab, got %+v", tab)
	}

	mod.convertTabLineEnding(tab, "CRLF")
	if !tab.modified() {
		t.Fatal("expected CRLF conversion to mark tab modified")
	}
	drafts := mod.snapshotSourceDrafts()
	if len(drafts) != 1 || drafts[0].LineEnding != "CRLF" || drafts[0].DiskLineEnding != "LF" {
		t.Fatalf("unexpected draft snapshot: %+v", drafts)
	}

	mod2, _ := newTestCodeWSModule(t, false)
	mod2.codeWS.Tabs = nil
	mod2.restoreSourceDrafts(drafts)
	if len(mod2.codeWS.Tabs) != 1 {
		t.Fatalf("expected 1 restored draft tab, got %d", len(mod2.codeWS.Tabs))
	}
	restored := mod2.codeWS.Tabs[0]
	if restored.LineEnding != "CRLF" || restored.DiskLineEnding != "LF" || !restored.modified() {
		t.Fatalf("restored draft lost CRLF change: eol=%q diskEol=%q modified=%v", restored.LineEnding, restored.DiskLineEnding, restored.modified())
	}
}

type uiTestPipeConn struct {
	ch     chan []byte
	closed chan struct{}
}

func (p *uiTestPipeConn) Read(b []byte) (int, error) {
	select {
	case data := <-p.ch:
		return copy(b, data), nil
	case <-p.closed:
		return 0, io.EOF
	}
}
func (p *uiTestPipeConn) Write(b []byte) (int, error) { return len(b), nil }
func (p *uiTestPipeConn) Resize(cols, rows int) error { return nil }
func (p *uiTestPipeConn) Close() error {
	select {
	case <-p.closed:
	default:
		close(p.closed)
	}
	return nil
}

func TestCommandJumpRealMatchOrderAndViewportReturnToBottom(t *testing.T) {
	pipe := &uiTestPipeConn{ch: make(chan []byte, 16), closed: make(chan struct{})}
	defer pipe.Close()

	term, err := terminal.New(terminal.Options{Conn: pipe, ShellIntegration: false, Scrollback: 2 << 20})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	ring := termkit.NewCommandHistoryRing(16)
	sniffer := termkit.NewTerminalStreamSniffer(termkit.StreamCallbacks{})
	sniffer.SetCommandHistory(ring)

	var stream strings.Builder
	for run := 1; run <= 3; run++ {
		fmt.Fprintf(&stream, "\x1b]133;A\x07$ \x1b]133;B\x07npm run dev\r\n\x1b]133;C\x07")
		for k := 1; k <= 25; k++ {
			fmt.Fprintf(&stream, "RUN_%d_FILL_%02d\r\n", run, k)
		}
		stream.WriteString("\x1b]133;D;0\x07")
	}
	stream.WriteString("LIVE_PROMPT_BOTTOM$ ")
	raw := []byte(stream.String())
	sniffer.Feed(raw)
	pipe.ch <- raw

	tt := ui.NewTesterWith(func() {
		terminal.View(term).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 640, 220, ui.TesterOptions{Dark: true})
	defer tt.Close()

	dl := time.Now().Add(3 * time.Second)
	for time.Now().Before(dl) && !strings.Contains(term.Text(), "LIVE_PROMPT_BOTTOM") {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	bottomPix := append([]byte(nil), tt.Image().Pix...)

	mod, _ := newTestCodeWSModule(t, true)
	pane := &embeddedTermPane{
		ID:               "p-real",
		Term:             term,
		CommandHistory:   ring,
		ScrollbarTracker: termkit.NewScrollbarTracker(),
	}

	for _, offset := range []int{52, 26, 0} {
		if !mod.jumpEmbeddedPaneCommandBlock(pane, true) || term.ScrollPosition().Offset != offset {
			t.Fatalf("wrong prompt: %+v want %d", term.ScrollPosition(), offset)
		}
		tt.Frame()
	}
	tt.Frame()
	scrolledUpPix := append([]byte(nil), tt.Image().Pix...)
	if bytes.Equal(scrolledUpPix, bottomPix) {
		t.Fatal("expected jumping to oldest occurrence to scroll viewport away from bottom")
	}

	for _, offset := range []int{26, 52} {
		if !mod.jumpEmbeddedPaneCommandBlock(pane, false) || term.ScrollPosition().Offset != offset {
			t.Fatalf("wrong prompt: %+v want %d", term.ScrollPosition(), offset)
		}
	}
	mod.jumpEmbeddedPaneCommandBlock(pane, false)
	tt.Frame()
	tt.Frame()
	if st := term.SearchStatus(); st.Text != "" || st.Selected != 0 {
		t.Fatalf("expected search cleared past newest command, got %+v", st)
	}
	afterReturnPix := tt.Image().Pix
	if !bytes.Equal(afterReturnPix, bottomPix) {
		t.Fatal("Ctrl+Down past newest command left real terminal viewport scrolled away from bottom prompt")
	}
}

func TestStickyScrollSoftWrapUsesLogicalLine(t *testing.T) {
	dir := t.TempDir()
	fPath := filepath.Join(dir, "wrap.go")
	longBody := "\t_ = \"" + strings.Repeat("abcdefghij ", 220) + "\""
	src := "package main\n\nfunc ScopeFn() {\n" + longBody + "\n\treturn\n}\n"
	_ = os.WriteFile(fPath, []byte(src), 0o644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Tabs = nil
	mod.openWorkspaceFile(fPath)
	tab := mod.activeCodeTab()
	if tab == nil || tab.State == nil {
		t.Fatal("expected opened wrap.go tab")
	}
	tab.SoftWrap = true
	tab.State.SoftWrap = true

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	topLineSig := ui.NewSignal(1)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.renderEditorStickyScroll(pal, tab, topLineSig)
			uikit.RenderEditorWithMinimap(tab.State, pal, uikit.EditorMinimapOptions{
				Key:         "sticky-wrap-test",
				HideMinimap: true,
				OnScrollChange: func(sy float64) {
					approxTop := ui.Untrack(func() int { return editorTopLogicalLine(tab.State, sy) })
					if topLineSig.Peek() != approxTop {
						topLineSig.Set(approxTop)
					}
				},
			})
		})
	}, 260, 200, ui.TesterOptions{Dark: true})

	tt.Frame()
	tab.State.SetScrollY(400.0)
	tt.Frame()
	tt.Frame()

	if topLineSig.Peek() != 4 {
		t.Fatalf("expected logical top line 4 inside wrapped ScopeFn body at scrollY=400, got %d", topLineSig.Peek())
	}
	if !tt.HasText("ScopeFn") {
		t.Fatalf("expected Sticky Scroll to display ScopeFn while scrolled inside wrapped body, texts=%v", tt.Texts())
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads in soft-wrap sticky scroll, got %v", got)
	}
}

func TestSidebarFileClickDoesNotJumpScrollPosition(t *testing.T) {
	dir := t.TempDir()
	entries := make([]codews.DirEntry, 0, 40)
	for i := range 40 {
		name := fmt.Sprintf("file_%02d.go", i)
		fp := filepath.Join(dir, name)
		if err := os.WriteFile(fp, []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, codews.DirEntry{Name: name, Path: fp, IsDir: false})
	}

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f1"
	mod.setWorkspaceDirExpanded("f1", dir, dir, true)
	mod.codeWS.DirCache = map[string][]codews.DirEntry{
		dir: entries,
	}

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(s.Width(260), s.Height(220)).Children(func() {
			folders := mod.sortedCodeFolders()
			ft, fr, dt, dr := mod.aggregateSidebarDirSessions(folders)
			mod.renderVirtualizedWorkspaceTree(pal, folders, ft, fr, dt, dr)
		})
	}, 260, 220, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	// Scroll down so file_18.go sits near the bottom of the visible viewport (NOT centered).
	mod.codeWS.TreeScroll.ScrollTo(0, 320)
	tt.Frame()
	beforeY := mod.codeWS.TreeScroll.Y()

	rect, ok := tt.Find("file_18.go")
	if !ok {
		t.Fatalf("expected file_18.go visible after scrollY=%.1f", beforeY)
	}
	tt.ClickAt(rect.Center())
	tt.Frame()
	tt.Frame()

	if mod.codeWS.PendingRevealPath != "" {
		t.Fatalf("direct sidebar file click should not queue PendingRevealPath, got %q", mod.codeWS.PendingRevealPath)
	}
	afterY := mod.codeWS.TreeScroll.Y()
	if afterY != beforeY {
		t.Fatalf("clicking visible file row jumped explorer scroll from %.1f to %.1f", beforeY, afterY)
	}
	rectAfter, ok := tt.Find("file_18.go")
	if !ok || rectAfter.Y != rect.Y {
		t.Fatalf("clicked file row moved from Y=%.1f to Y=%.1f (ok=%v)", rect.Y, rectAfter.Y, ok)
	}

	// External auto-reveal for an already-visible file should also leave scroll position untouched.
	mod.maybeAutoRevealInSidebarTree(entries[17].Path)
	tt.Frame()
	tt.Frame()
	if got := mod.codeWS.TreeScroll.Y(); got != beforeY {
		t.Fatalf("auto-reveal of already-visible file jumped scroll from %.1f to %.1f", beforeY, got)
	}

	// Explicit Reveal still sets PendingRevealIfOffscreen=false (centers target).
	mod.revealPathInSidebarTree(entries[0].Path)
	if mod.codeWS.PendingRevealIfOffscreen {
		t.Fatal("explicit revealPathInSidebarTree must not set PendingRevealIfOffscreen")
	}
}

func TestSingleTabStackLayerClosesDirectlyAndMultiTabUsesRetriggerConfirm(t *testing.T) {
	m, h, parent, sub := newWorkspaceCardGroup(t)
	_ = sub

	// 1. Single-tab running layer closes directly with zero confirmation dialogs.
	single := m.LaunchDockTerminalInDir("child", m.codeWS.Data.Folders[1].Path, "bottom", "shell", "win")
	if single == nil {
		t.Fatal("single launch failed")
	}
	single.activePane().Running = true
	h.confirms = nil
	m.requestCloseCardGroupSessionsAt(single.ID, ui.Rect{X: 100, Y: 40, W: 18, H: 18})
	if len(h.confirms) != 0 {
		t.Fatalf("expected 1-tab running layer to close directly without confirm, got %d confirms", len(h.confirms))
	}
	if m.workspaceFindSessionByID(single.ID) != nil {
		t.Fatal("1-tab running layer was not closed")
	}

	// 2. Multi-tab layer (>=2 tabs) asks for confirmation with RetriggerRect and RetriggerKey.
	trig := ui.Rect{X: 320, Y: 60, W: 18, H: 18}
	m.requestCloseCardGroupSessionsAt(parent.ID, trig)
	if len(h.confirms) != 1 {
		t.Fatalf("expected 1 confirmation for 2-tab layer, got %d", len(h.confirms))
	}
	if h.confirms[0].RetriggerRect != trig || h.confirms[0].RetriggerKey == "" {
		t.Fatalf("expected RetriggerRect=%+v and non-empty RetriggerKey, got %+v", trig, h.confirms[0])
	}
	h.confirms[0].OnConfirm()
	if m.workspaceFindSessionByID(parent.ID) != nil {
		t.Fatal("confirmed 2-tab layer was not closed")
	}

	// 3. Single-tab running canvas window also closes directly without confirmation.
	h.confirms = nil
	cvSingle := m.LaunchDockTerminalInDir("child", m.codeWS.Data.Folders[1].Path, "bottom", "shell", "win")
	if cvSingle == nil {
		t.Fatal("canvas single launch failed")
	}
	cvSingle.activePane().Running = true
	m.codeWS.Data.Canvas.Windows = []codews.CanvasWindow{
		{ID: "cv-1", Kind: "term", SessionID: cvSingle.ID, Title: "Single"},
	}
	m.requestRemoveCanvasWindowAt("cv-1", trig)
	if len(h.confirms) != 0 || len(m.codeWS.Data.Canvas.Windows) != 0 {
		t.Fatalf("expected 1-tab canvas window to close directly, confirms=%d remaining=%d", len(h.confirms), len(m.codeWS.Data.Canvas.Windows))
	}
}

func TestWorkspaceAvailableWSLProfilesDeduplicatesByDistro(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	mod.term.Profiles = []termkit.Profile{
		{ID: "wt:pwsh", Name: "PowerShell", Kind: "windows", Program: "pwsh.exe"},
		{ID: "wt:u24-canon", Name: "Ubuntu 24.04.1 LTS", Kind: "wsl", Distro: "Ubuntu-24.04"},
		{ID: "wt-frag:u24-ms", Name: "Ubuntu-24.04", Kind: "wsl", Distro: "ubuntu-24.04"},
		{ID: "wt:u22-canon", Name: "Ubuntu 22.04.5 LTS", Kind: "wsl", Distro: "Ubuntu-22.04"},
		{ID: "wt-frag:u22-ms", Name: "Ubuntu-22.04", Kind: "wsl", Distro: "Ubuntu-22.04"},
		{ID: "wt:wsl-empty", Name: "WSL", Kind: "wsl", Distro: ""},
	}
	got := mod.workspaceAvailableWSLProfiles()
	if len(got) != 2 {
		t.Fatalf("expected 2 unique WSL profiles, got %d: %+v", len(got), got)
	}
	if got[0].Distro != "Ubuntu-24.04" || got[1].Distro != "Ubuntu-22.04" {
		t.Fatalf("unexpected WSL distros: %+v", got)
	}
}
