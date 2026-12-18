package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func clickSidebarItem(t *testing.T, tt *ui.Tester, name string, mods ui.Modifiers) {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("missing tree item %q in %v", name, tt.Texts())
	}
	tt.Press(r.Center(), mods)
	tt.HoldModifiers(0)
	tt.Release(r.Center())
	tt.Frame()
}

func TestSidebarSelectionAcrossVirtualRows(t *testing.T) {
	m, tt := sidebarWithFiles(t, 1000)
	files := m.codeWS.DirCache[m.codeWS.Data.Folders[0].Path]
	start := files[2]
	if err := os.WriteFile(start.Path, []byte("package p"), 0600); err != nil {
		t.Fatal(err)
	}
	clickSidebarItem(t, tt, start.Name, 0)
	if m.codeWS.ActiveTabPath != start.Path || !m.isSidebarTreeFocused() {
		t.Fatal("single click did not open a preview while keeping focus in tree")
	}
	st := m.codeWS.TreeScroll
	st.ScrollTo(0, ui.Untrack(st.MaxY))
	tt.Frame()
	tt.Frame()
	clickSidebarItem(t, tt, files[999].Name, ui.Shift)
	check := func(want int, last string) {
		t.Helper()
		if got := len(m.codeWS.treeSelection.keys); got != want || m.codeWS.TreeSelectedPath != last {
			t.Fatalf("selected %d rows, current %q, want %d rows ending at %q", got, m.codeWS.TreeSelectedPath, want, last)
		}
		if m.codeWS.ActiveTabPath != start.Path || !m.isSidebarTreeFocused() || len(m.codeWS.Tabs) != 1 {
			t.Fatalf("modifier click activated another file or lost focus: %q", m.codeWS.ActiveTabPath)
		}
	}
	check(998, files[999].Path)
	if _, ok := tt.Find(i18n.Tf("t_common_selected_count", i18n.Args{"count": 998})); !ok {
		t.Fatal("missing selection count")
	}
	clickSidebarItem(t, tt, files[991].Name, ui.Shift)
	check(990, files[991].Path)
	tt.Key(ui.Shift, ui.KeyUp)
	check(989, files[990].Path)
	tt.Key(ui.Shift, ui.KeyDown)
	check(990, files[991].Path)
	clickSidebarItem(t, tt, files[994].Name, ui.Ctrl)
	check(991, files[994].Path)
	clickSidebarItem(t, tt, files[997].Name, ui.Shift|ui.Ctrl)
	check(994, files[997].Path)
	clickSidebarItem(t, tt, files[996].Name, ui.Ctrl)
	check(993, files[997].Path)
	tt.Key(ui.Ctrl, ui.KeyA)
	check(1000, files[997].Path)
	tt.Key(0, ui.KeyEscape)
	check(0, files[997].Path)
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("untracked reads: %v", got)
	}
}

func TestSidebarSelectionClipboardAndTransfers(t *testing.T) {
	m, tt := sidebarWithFiles(t, 0)
	root := m.codeWS.Data.Folders[0]
	source, dest := filepath.Join(root.Path, "source"), filepath.Join(root.Path, "dest")
	for _, dir := range []string{source, dest} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	paths := []string{filepath.Join(source, "a.go"), filepath.Join(source, "b.go"), filepath.Join(root.Path, "c.go")}
	for _, path := range paths {
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m.invalidateTreeDirAndReload(root.Path)
	tt.Frame()
	clickSidebarItem(t, tt, "source", 0)
	clickSidebarItem(t, tt, "a.go", 0)
	clickSidebarItem(t, tt, "c.go", ui.Shift)
	clip := m.focusContext.Clipboard()
	tt.Key(ui.Cmd|ui.Shift|ui.Alt, ui.KeyC)
	if got := clip.Text(); got != "source/a.go\nsource/b.go\nc.go" {
		t.Fatalf("relative paths: %q", got)
	}
	tt.Key(ui.Shift|ui.Alt, ui.KeyC)
	if got := clip.Text(); got != strings.Join(paths, "\n") {
		t.Fatalf("absolute paths: %q", got)
	}
	tt.Key(ui.Cmd, ui.KeyC)
	if files, err := clip.Data(transfer.FileList).Files(); err != nil || !slices.Equal(files, paths) || !slices.Equal(m.codeWS.TreeClipboardPaths, paths) {
		t.Fatalf("tree and system clipboard disagree: %q %q %v", files, m.codeWS.TreeClipboardPaths, err)
	}
	clickSidebarItem(t, tt, "source", ui.Ctrl)
	if !m.isWorkspaceDirExpanded(root.ID, root.Path, source) || len(m.codeWS.treeSelection.keys) != 4 {
		t.Fatal("Ctrl-click toggled the directory instead of extending the selection")
	}
	if err := tt.RightClick("b.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(i18n.T("t_codews_tree_menu_copy")); err != nil {
		t.Fatalf("multi-selection menu copy: %v", err)
	}
	if got := m.codeWS.TreeClipboardPaths; !slices.Equal(got, []string{source, paths[2]}) {
		t.Fatalf("parent and descendants would be copied twice: %v", got)
	}
	clickSidebarItem(t, tt, "dest", 0)
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	for _, rel := range []string{"source/a.go", "source/b.go", "c.go"} {
		path := filepath.Join(dest, rel)
		if b, err := os.ReadFile(path); err != nil || string(b) != filepath.Base(path) {
			t.Fatalf("paste %s: %s %v", path, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "a.go")); !os.IsNotExist(err) {
		t.Fatal("copied nested file outside its selected parent")
	}
	clickSidebarItem(t, tt, "dest", 0)
	clickSidebarItem(t, tt, "a.go", 0)
	clickSidebarItem(t, tt, "b.go", ui.Shift)
	tt.Key(ui.Cmd, ui.KeyX)
	if !m.codeWS.TreeClipboardCut || !slices.Equal(m.codeWS.TreeClipboardPaths, paths[:2]) {
		t.Fatalf("cut %v", m.codeWS.TreeClipboardPaths)
	}
	clickSidebarItem(t, tt, "dest", 0)
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	for _, path := range paths[:2] {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("source still present after move: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dest, filepath.Base(path))); err != nil {
			t.Fatal(err)
		}
	}
	if m.HasInternalTreeClipboard() || len(m.codeWS.DirCache[source]) > 0 || len(m.codeWS.DirCache[dest]) != 4 {
		t.Fatal("move left stale clipboard or folder listings")
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("untracked reads: %v", got)
	}
}

func sidebarWithFiles(t *testing.T, count int) (*Module, *ui.Tester) {
	t.Helper()
	m, _ := newTestCodeWSModule(t, false)
	root := codews.WorkspaceFolder{ID: "project", Name: "workspace", Path: t.TempDir()}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{root}
	m.codeWS.Data.ActiveFolderID = root.ID
	m.codeWS.Data.ExpandedDirs[root.Path] = true
	files := make([]codews.DirEntry, count)
	for i := range files {
		name := fmt.Sprintf("file%05d.go", i)
		files[i] = codews.DirEntry{Name: name, Path: filepath.Join(root.Path, name)}
	}
	m.codeWS.DirCache[root.Path] = files
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		m.focusContext = ui.Current()
		m.registerWorkspaceShortcuts()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.renderCodeWorkspaceSidebar(p)
		})
	}, 320, 600)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()
	return m, tt
}

func TestSidebarLargeDirectoryContinuousScroll(t *testing.T) {
	const count = 10000
	m, tt := sidebarWithFiles(t, count)
	rows := m.currentSidebarTreeRows()
	if len(rows) != count+1 || rows[len(rows)-1].Entry.Name != "file09999.go" {
		t.Fatalf("expected all %d files in one list, got %d rows", count, len(rows))
	}
	st := m.codeWS.TreeScroll
	maxY := ui.Untrack(st.MaxY)
	st.ScrollTo(0, maxY)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("file09999.go"); !ok {
		t.Fatalf("cannot reach last file at %v / %v", ui.Untrack(st.Y), maxY)
	}
	if _, ok := tt.Find("file00000.go"); ok || len(tt.Texts()) > 100 {
		t.Fatalf("tree did not virtualize rows: %d texts", len(tt.Texts()))
	}
}

func TestSidebarDragMovesSelectionAndPreservesDraft(t *testing.T) {
	m, tt := sidebarWithFiles(t, 0)
	root := m.codeWS.Data.Folders[0]
	dest := filepath.Join(root.Path, "out")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.go", "b.go", "keep.go"} {
		if err := os.WriteFile(filepath.Join(root.Path, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m.invalidateTreeDirAndReload(root.Path)
	tt.Frame()
	clickSidebarItem(t, tt, "a.go", 0)
	tab := m.activeCodeTab()
	tab.EditBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "draft "})
	clickSidebarItem(t, tt, "b.go", ui.Shift)
	from, ok := tt.Find("a.go")
	if !ok {
		t.Fatal("missing drag source")
	}
	to, ok := tt.Find("out")
	if !ok {
		t.Fatal("missing drag destination")
	}
	tt.Drag(from.Center(), to.Center())
	tt.Frame()
	for _, name := range []string{"a.go", "b.go"} {
		if content, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(content) != name {
			t.Fatalf("drag %s: %q %v", name, content, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root.Path, "keep.go")); err != nil {
		t.Fatal(err)
	}
	if tab.Path != filepath.Join(dest, "a.go") || !tab.modified() {
		t.Fatal("drag lost draft or left original path on editor tab")
	}
	m.cleanupDeletedTreeItems([]treeSelectionItem{{path: dest, dir: true}})
	if len(m.codeWS.Tabs) != 1 || m.codeWS.Tabs[0] != tab || tab.EditBuf.String() != "draft a.go" {
		t.Fatal("deleted paths discarded unsaved source")
	}
}

func TestSidebarReadWholeDirectoryAndReveal(t *testing.T) {
	m, tt := sidebarWithFiles(t, 0)
	root := m.codeWS.Data.Folders[0].Path
	for i := range 450 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("entry%d.txt", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	m.invalidateTreeDirAndReload(root)
	tt.Frame()
	rows := m.currentSidebarTreeRows()
	if len(rows) != 451 || rows[450].Entry.Name != "entry449.txt" {
		t.Fatalf("expected 450 naturally sorted files, got %d rows ending at %s", len(rows), rows[len(rows)-1].Entry.Name)
	}
	if !m.revealPathInSidebarTree(rows[440].Entry.Path) {
		t.Fatal("could not reveal file past previous display cap")
	}
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("entry439.txt"); !ok {
		t.Fatal("revealed file not visible")
	}
}

func BenchmarkSidebarLargeDirectoryCached(b *testing.B) {
	m := New()
	folder := codews.WorkspaceFolder{ID: "f", Path: `D:\project`, Name: "project"}
	folders := []codews.WorkspaceFolder{folder}
	m.codeWS.Data.ExpandedDirs[folder.Path] = true
	entries := make([]codews.DirEntry, 10000)
	for i := range entries {
		name := fmt.Sprintf("file%d.txt", i)
		entries[i] = codews.DirEntry{Name: name, Path: filepath.Join(folder.Path, name)}
	}
	m.codeWS.DirCache[folder.Path] = entries
	rows, _ := m.ensureSidebarTreeRows(folders, nil, nil)
	if len(rows) != len(entries)+1 {
		b.Fatal("truncated listing")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		m.ensureSidebarTreeRows(folders, nil, nil)
	}
}

func TestSidebarSelectionSkipsPanelsAndProtectsRoots(t *testing.T) {
	m, tt := sidebarWithFiles(t, 4)
	root := m.codeWS.Data.Folders[0]
	files := m.codeWS.DirCache[root.Path]
	host := m.host.(*stubCodeWSHost)
	clickSidebarItem(t, tt, files[1].Name, ui.Ctrl)
	clickSidebarItem(t, tt, files[3].Name, ui.Shift)
	if len(m.codeWS.Tabs) != 0 || len(m.codeWS.treeSelection.keys) != 3 {
		t.Fatal("modifier clicks opened files or skipped a selectable row")
	}
	tt.Key(0, ui.KeyDelete)
	if len(host.confirms) != 1 || !host.confirms[0].Danger || !strings.Contains(host.confirms[0].Details, files[2].Path) || strings.Contains(host.confirms[0].Details, files[0].Path) {
		t.Fatalf("expected one confirmation for selected paths only: %+v", host.confirms)
	}
	clickSidebarItem(t, tt, root.Name, ui.Ctrl)
	tt.Key(ui.Ctrl, ui.KeyX)
	tt.Key(0, ui.KeyDelete)
	if len(host.confirms) != 1 || m.HasInternalTreeClipboard() || !m.codeWS.Data.ExpandedDirs[root.Path] {
		t.Fatal("root was collapsed, cut or queued for deletion")
	}
	clickSidebarItem(t, tt, root.Name, ui.Ctrl)
	tt.Key(ui.Ctrl, ui.KeyC)
	if !slices.Equal(m.codeWS.TreeClipboardPaths, []string{files[1].Path, files[2].Path, files[3].Path}) {
		t.Fatalf("Ctrl-toggle did not remove only the root: %v", m.codeWS.TreeClipboardPaths)
	}
	m.CollapseAllWorkspaceDirs()
	tt.Frame()
	if len(m.codeWS.treeSelection.keys) != 0 || m.codeWS.TreeSelectedPath != "" {
		t.Fatal("collapsed descendants remained selected")
	}
	if _, ok := tt.Find(i18n.Tf("t_common_selected_count", i18n.Args{"count": 3})); ok {
		t.Fatal("toolbar retained collapsed selection")
	}
	m.codeWS.WorkspaceEpoch++
	host.confirms[0].OnConfirm()
}

func TestSidebarRangeIncludesOnlyVisibleEntries(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	folder := codews.WorkspaceFolder{ID: "f", Path: t.TempDir(), Name: "root"}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	m.codeWS.Data.ExpandedDirs[folder.Path] = true
	m.codeWS.Data.ShowHiddenFiles = false
	m.codeWS.DirCache[folder.Path] = []codews.DirEntry{
		{Name: "sub", Path: filepath.Join(folder.Path, "sub"), IsDir: true},
		{Name: ".hidden", Path: filepath.Join(folder.Path, ".hidden"), Hidden: true},
		{Name: "tail", Path: filepath.Join(folder.Path, "tail")},
	}
	m.ensureExpandedFolderTermsMap()[folder.ID] = true
	m.codeWS.Data.ExpandedDirs[filepath.Join(folder.Path, "sub")] = true
	m.codeWS.DirErrors[filepath.Join(folder.Path, "sub")] = "unavailable"
	rows, _ := m.ensureSidebarTreeRows(m.codeWS.Data.Folders, map[string][]*embeddedTermSession{folder.ID: {{ID: "term"}}}, nil)
	if len(rows) != 5 || rows[1].Kind != sidebarRowFolderTerms || rows[3].Kind != sidebarRowStatus {
		t.Fatalf("unexpected mixed rows: %+v", rows)
	}
	m.selectSingleTreePath(rows[4].Key, rows[4].Entry.Path, false)
	m.extendTreeSelection(0, ui.Shift, false)
	if len(m.codeWS.treeSelection.keys) != 3 || !m.treeRowSelected(rows[0]) || !m.treeRowSelected(rows[2]) || !m.treeRowSelected(rows[4]) {
		t.Fatal("reverse range included a panel, status, or hidden item")
	}
}

func TestSidebarDirectoryRefreshPreservesOtherLoads(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	a, b := t.TempDir(), t.TempDir()
	for _, dir := range []string{a, b} {
		if err := os.WriteFile(filepath.Join(dir, "src.txt"), []byte("content"), 0600); err != nil {
			t.Fatal(err)
		}
		m.codeWS.Data.ExpandedDirs[dir] = true
	}
	pending := make(chan func(), 8)
	m.uiUpdateHook = func(f func()) { pending <- f }
	defer func() { m.uiUpdateHook = nil }()
	next := func() func() {
		select {
		case fn := <-pending:
			return fn
		case <-time.After(5 * time.Second):
			t.Fatal("missing async directory completion")
			return nil
		}
	}
	m.ensureDirLoaded(a)
	completeA := next()
	m.ensureDirLoaded(b)
	staleB := next()
	if err := os.WriteFile(filepath.Join(b, "new.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	m.invalidateTreeDirAndReload(b)
	completeB := next()
	completeA()
	completeB()
	staleB()
	if len(m.codeWS.DirCache[a]) != 1 || len(m.codeWS.DirCache[b]) != 2 || len(m.codeWS.DirLoading) != 0 {
		t.Fatalf("one load stalled or was overwritten by old data: %v, pending=%v", m.codeWS.DirCache, m.codeWS.DirLoading)
	}
}

func TestSidebarWheelCancelsDelayedRevealAndReverses(t *testing.T) {
	m, tt := sidebarWithFiles(t, 600)
	st := m.codeWS.TreeScroll
	point := ui.Point{X: 100, Y: 385}
	y := func() float32 { return ui.Untrack(st.Y) }
	m.codeWS.PendingRevealPath = filepath.Join(m.codeWS.Data.Folders[0].Path, "future.txt")
	m.sidebarRev.Bump()
	tt.Wheel(point, 0, 200, false, 0)
	if m.codeWS.PendingRevealPath != "" {
		t.Fatal("pending reveal survived manual scroll")
	}
	for range 8 {
		tt.Wheel(point, 0, 140, false, 0)
	}
	before := y()
	for range 4 {
		tt.Wheel(point, 0, -90, false, 0)
		if y() > before+0.01 {
			t.Fatalf("continued scrolling after reversal: %v -> %v", before, y())
		}
		before = y()
	}
	st.ScrollTo(0, 3200)
	tt.Frame()
	tt.Wheel(point, 0, 75, false, 0)
	tt.Advance(250 * time.Millisecond)
	if y() < 3274 || y() > 3276 {
		t.Fatalf("wheel jumped back after external scroll to 3200: %v", y())
	}
}

func TestSidebarFastWheelAndStickyHeader(t *testing.T) {
	m, tt := sidebarWithFiles(t, 3000)
	st := m.codeWS.TreeScroll
	y := func() float32 { return ui.Untrack(st.Y) }
	end := ui.Untrack(st.MaxY)
	body := ui.Point{X: 128, Y: 410}
	for _, dir := range []float32{1, -1} {
		for i := range 27 {
			prev := y()
			if i < 14 {
				tt.Wheel(body, 0, dir*110, false, 0)
			} else {
				tt.Frame()
			}
			if (y()-prev)*dir < -0.01 {
				t.Fatalf("wheel reversed at frame %d: %v -> %v", i, prev, y())
			}
		}
		if dir == 1 && y() < 1500 || dir == -1 && y() > 0.5 {
			t.Fatalf("wheel fell short in direction %v at %v", dir, y())
		}
	}
	if maxY := ui.Untrack(st.MaxY); maxY != end {
		t.Errorf("scroll range changed as more files came into view: %v -> %v", end, maxY)
	}
	tt.Wheel(body, 0, 500, true, 0)
	tt.Frame()
	r, ok := tt.Find("workspace")
	if !ok || len(m.codeWS.TreeStickyCache) != 1 {
		t.Fatal("missing sticky project header")
	}
	prev := y()
	tt.Wheel(r.Center(), 0, 100, false, 0)
	tt.Advance(250 * time.Millisecond)
	if y() <= prev {
		t.Errorf("wheel over sticky header did not scroll the tree: %v -> %v", prev, y())
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("untracked reads: %v", got)
	}
}
