package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func makeWorkspaceTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 40, G: 180, B: 90, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestSplitTreeTopologyKeyDetectsPaneReplacementOnMaterialize(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	dir := t.TempDir()
	f := codews.WorkspaceFolder{ID: "wsf-mat", Name: "proj", Path: dir}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID
	m.codeWS.Data.LayoutMode = codews.LayoutDock

	rec := codews.PersistedWorkspaceTerm{
		FolderID:   f.ID,
		FolderPath: dir,
		WorkDir:    dir,
		Title:      "BottomLazy",
		AgentID:    "shell",
		Target:     "win",
		DockZone:   "bottom",
		WasActive:  true,
	}
	sess := m.createLazyWorkspaceSession(&f, dir, rec, "bottom")
	if sess == nil || !sess.isLazyStandby() {
		t.Fatal("expected lazy bottom session")
	}
	beforePane := sess.activePane()
	beforeKey := splitTreeTopologyKey(sess, sess.Root)

	if !m.materializeLazySession(sess) {
		t.Fatal("materializeLazySession returned false")
	}
	afterPane := sess.activePane()
	afterKey := splitTreeTopologyKey(sess, sess.Root)

	if afterPane == beforePane {
		t.Fatal("expected materializeLazySession to replace pane pointer")
	}
	if afterPane.ID != beforePane.ID {
		t.Fatalf("expected pane ID preserved: %q vs %q", beforePane.ID, afterPane.ID)
	}
	if afterKey == beforeKey {
		t.Fatalf("splitTreeTopologyKey must change when pane pointer is replaced under same ID: %q", afterKey)
	}
	if !afterPane.PendingFocus {
		t.Fatal("expected materialized unmounted pane to set PendingFocus=true via requestFocus")
	}
}

func TestBottomDockRightZonesSplitDraggableAndWiderLimits(t *testing.T) {
	st := codews.DefaultState()
	st.Dock.MenuWidth = 480
	st.Normalize()
	if st.Dock.MenuWidth != 480 {
		t.Fatalf("Normalize should allow wider MenuWidth up to %v, got %v", codews.DockMenuWidthMax, st.Dock.MenuWidth)
	}
	st.Dock.MenuWidth = 999
	st.Normalize()
	if st.Dock.MenuWidth != codews.DockMenuWidthMax {
		t.Fatalf("Normalize should clamp MenuWidth to %v, got %v", codews.DockMenuWidthMax, st.Dock.MenuWidth)
	}

	m, _ := newTestCodeWSModule(t, true)
	defer func() { _ = m.Shutdown(context.Background()) }()
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.BottomCollapsed = false
	m.codeWS.Data.Dock.BottomSidebarCollapsed = false
	m.codeWS.Data.Dock.MenuWidth = codews.DockMenuWidthDefault

	dir := t.TempDir()
	f := codews.WorkspaceFolder{ID: "wsf-wide", Name: "very_long_enterprise_project_name_workspace", Path: dir}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID
	m.launchDockPresetTerminal("bottom")

	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderDockBottomArea(p)
		})
	}, 1200, 420, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	zonesTitle := i18n.T("t_codews_dock_zones_list_title")
	beforeTitleRect, ok := tt.Find(zonesTitle)
	if !ok {
		t.Fatalf("expected %q to be mounted in cws-dock-right-zones, texts=%v", zonesTitle, tt.Texts())
	}
	beforeZonesLeft := beforeTitleRect.X - 8
	beforeZonesW := float32(1200) - beforeZonesLeft
	if beforeZonesW < 200 || beforeZonesW > 290 {
		t.Fatalf("expected initial zones width near %v, got %v (titleRect=%+v)", codews.DockMenuWidthDefault, beforeZonesW, beforeTitleRect)
	}

	// Drag the vertical divider at the left edge of cws-dock-right-zones leftward by 160px to widen the list.
	divX := beforeZonesLeft - 1
	divY := float32(200)
	tt.Drag(ui.Point{X: divX, Y: divY}, ui.Point{X: divX - 160, Y: divY})
	tt.Frame()

	afterTitleRect, ok := tt.Find(zonesTitle)
	if !ok {
		t.Fatalf("expected %q to stay mounted after divider drag", zonesTitle)
	}
	afterZonesW := float32(1200) - (afterTitleRect.X - 8)
	if m.codeWS.Data.Dock.MenuWidth <= 320 || afterZonesW <= 320 {
		t.Fatalf("expected dragging divider left to widen zones list beyond 320px: MenuWidth=%v zonesW=%v (before=%v)", m.codeWS.Data.Dock.MenuWidth, afterZonesW, beforeZonesW)
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in bottom dock split, got %v", tt.Untracked())
	}
}

func TestSidebarTreePasteClipboardImageAndFiles(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	root := t.TempDir()
	sub := filepath.Join(root, "assets")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-paste", Name: "proj", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-paste"
	m.codeWS.LastTreeDir = sub

	pngBytes := makeWorkspaceTestPNG(t)
	imgData := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes)))
	if !m.PasteClipboardToDir(sub, imgData) {
		t.Fatal("expected PasteClipboardToDir to handle PNG image")
	}
	firstImg := filepath.Join(sub, "image.png")
	got0, err := os.ReadFile(firstImg)
	if err != nil || !bytes.Equal(got0, pngBytes) {
		t.Fatalf("expected image.png to be saved cleanly, err=%v", err)
	}
	// Second paste must not clobber image.png.
	if !m.PasteClipboardToDir(sub, imgData) {
		t.Fatal("expected second PasteClipboardToDir to succeed")
	}
	secondImg := filepath.Join(sub, "image_1.png")
	if got1, err := os.ReadFile(secondImg); err != nil || !bytes.Equal(got1, pngBytes) {
		t.Fatalf("expected image_1.png to be saved cleanly, err=%v", err)
	}

	// File list paste should copy without overwriting existing files.
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "notes.txt")
	if err := os.WriteFile(srcFile, []byte("hello-copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileData, err := transfer.FileData(srcFile)
	if err != nil {
		t.Fatalf("FileData failed: %v", err)
	}
	if !m.PasteClipboardToDir(sub, fileData) {
		t.Fatal("expected PasteClipboardToDir to handle FileData")
	}
	if got, err := os.ReadFile(filepath.Join(sub, "notes.txt")); err != nil || string(got) != "hello-copy" {
		t.Fatalf("pasted file content mismatch: %q err=%v", string(got), err)
	}
	if !m.PasteClipboardToDir(sub, fileData) {
		t.Fatal("expected duplicate file paste to succeed with _copy suffix")
	}
	if got, err := os.ReadFile(filepath.Join(sub, "notes_copy.txt")); err != nil || string(got) != "hello-copy" {
		t.Fatalf("duplicate pasted file content mismatch: %q err=%v", string(got), err)
	}
}

func TestEmbeddedTerminalSaveAndPasteClipboardImagePath(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	root := t.TempDir()
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-timg", Name: "proj", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-timg"

	pngBytes := makeWorkspaceTestPNG(t)
	dst := filepath.Join(root, "shots", "bug_report.png")
	wslPane := &embeddedTermPane{
		ID:      "tp-wsl-1",
		Running: true,
		Spec: termkit.LaunchSpec{
			IsWSL:  true,
			Distro: "Ubuntu",
		},
	}
	if err := m.saveAndPasteClipboardImageToPane(wslPane, dst, pngBytes); err != nil {
		t.Fatalf("saveAndPasteClipboardImageToPane failed: %v", err)
	}
	saved, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(saved, pngBytes) {
		t.Fatalf("expected PNG written to %q, err=%v", dst, err)
	}
	if len(wslPane.DemoLines) != 1 || !strings.HasSuffix(wslPane.DemoLines[0], "shots/bug_report.png") {
		t.Fatalf("expected formatted WSL path pasted into demo pane, got %v", wslPane.DemoLines)
	}

	// Verify Kitty paste-events mode tracking (DECSET/DECRST 5522 + DECSTR soft reset order).
	wslPane.updateBracketedPasteMode([]byte("\x1b[?5522h"))
	if !wslPane.kittyPasteMode.Load() {
		t.Fatal("expected kittyPasteMode=true after DECSET 5522")
	}
	wslPane.updateBracketedPasteMode([]byte("\x1b[?5522h\x1b[!p"))
	if wslPane.kittyPasteMode.Load() {
		t.Fatal("expected DECSTR after DECSET 5522 to reset kittyPasteMode=false")
	}
}

func TestEmbeddedTerminalFloatingSearchInputKeepsCtrlFFocusInTerminal(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	defer func() { _ = m.Shutdown(context.Background()) }()

	sess := m.workspaceActiveTerminalSession()
	if sess == nil {
		t.Fatal("expected active demo terminal session")
	}
	sess.ensureSearchSignals()
	sess.SearchOpen.Set(false)
	sess.SearchQuery.Set("needle")

	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		m.HandleShortcut()
		ui.Box().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderTerminalSplitNode(p, sess, sess.Root)
		})
	}, 960, 480, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	m.openEmbeddedTerminalSearch(sess)
	tt.Frame()
	if sess.SearchInput == nil || !sess.SearchInput.Focused() {
		t.Fatal("expected terminal search input to be focused after openEmbeddedTerminalSearch")
	}
	if !m.hasFocusedEmbeddedTerminal() {
		t.Fatal("expected hasFocusedEmbeddedTerminal() == true while terminal floating search input is focused")
	}
	// Pressing Ctrl+F while terminal search input is focused must keep terminal search focused and NOT open editor find bar.
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Frame()
	if m.cwsPower != nil && m.cwsPower.FindBar.Open {
		t.Fatal("Ctrl+F inside terminal floating search must not open code editor find bar")
	}
}

func TestSidebarTreeClickFolderAndCtrlVPasteImage(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.SidebarMode = "workspace"
	h.cfg.SidebarCollapsed = false

	root := t.TempDir()
	sub := filepath.Join(root, "assets")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	noteFile := filepath.Join(sub, "notes.txt")
	if err := os.WriteFile(noteFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-ui-paste", Name: "my_proj", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-ui-paste"
	m.setWorkspaceDirExpanded("wsf-ui-paste", root, root, true)
	m.setWorkspaceDirExpanded("wsf-ui-paste", root, sub, true)
	m.ensureDirLoaded(root)
	m.ensureDirLoaded(sub)

	pngBytes := makeWorkspaceTestPNG(t)
	var activeCtx *ui.Context

	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		m.registerWorkspaceShortcuts()
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceSidebar(p)
		})
	}, 360, 640, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	// Set clipboard to PNG screenshot (in-memory tester clipboard, never touches host OS clipboard).
	activeCtx.Clipboard().SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))

	// 1. Click root folder row -> focus must stay inside sidebar tree even after DynamicOn rebuilds the row.
	rootRect, ok := tt.Find("my_proj")
	if !ok {
		t.Fatalf("expected root folder 'my_proj' in sidebar tree, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rootRect.X + rootRect.W/2, Y: rootRect.Y + rootRect.H/2})
	tt.Frame()
	tt.Frame()

	if !equalPath(m.codeWS.TreeSelectedPath, root) || !m.codeWS.TreeSelectedIsDir {
		t.Fatalf("expected root selected after click: path=%q isDir=%v want=%q", m.codeWS.TreeSelectedPath, m.codeWS.TreeSelectedIsDir, root)
	}
	if !m.isSidebarTreeFocused() {
		t.Fatal("expected sidebar tree container to retain keyboard focus after clicking root folder")
	}

	// Pressing Delete on root folder must NEVER delete the workspace root folder.
	tt.Key(0, ui.KeyDelete)
	tt.Frame()
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("root folder must not be deleted on Delete key: %v", err)
	}

	// Pressing Ctrl+V on selected (even collapsed!) root folder must save image.png and auto-expand root.
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	tt.Frame()

	gotRootImg, err := os.ReadFile(filepath.Join(root, "image.png"))
	if err != nil || !bytes.Equal(gotRootImg, pngBytes) {
		t.Fatalf("expected Ctrl+V on root folder to create %s, err=%v", filepath.Join(root, "image.png"), err)
	}
	if !m.isWorkspaceDirExpanded("wsf-ui-paste", root, root) {
		t.Fatal("expected root folder to auto-expand after pasting image")
	}

	// Pressing Ctrl+V a second time must paste image_1.png into the same root folder without re-clicking.
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if gotRootImg1, err := os.ReadFile(filepath.Join(root, "image_1.png")); err != nil || !bytes.Equal(gotRootImg1, pngBytes) {
		t.Fatalf("expected second Ctrl+V to create image_1.png in root, err=%v", err)
	}

	// 2. Click subfolder "assets" -> focus must stay inside tree and Ctrl+V must paste into assets/.
	subRect, ok := tt.Find("assets")
	if !ok {
		t.Fatalf("expected subfolder 'assets' visible after root expanded, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: subRect.X + subRect.W/2, Y: subRect.Y + subRect.H/2})
	tt.Frame()
	tt.Frame()
	if !equalPath(m.codeWS.TreeSelectedPath, sub) || !m.codeWS.TreeSelectedIsDir {
		t.Fatalf("expected subfolder selected: path=%q isDir=%v want=%q", m.codeWS.TreeSelectedPath, m.codeWS.TreeSelectedIsDir, sub)
	}
	if !m.isSidebarTreeFocused() {
		t.Fatal("expected sidebar tree container to retain focus after clicking subfolder")
	}

	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	tt.Frame()
	if gotSubImg, err := os.ReadFile(filepath.Join(sub, "image.png")); err != nil || !bytes.Equal(gotSubImg, pngBytes) {
		t.Fatalf("expected Ctrl+V on subfolder to create assets/image.png, err=%v", err)
	}

	// 3. Click file "notes.txt" inside assets/ -> Ctrl+V must paste into its parent folder (assets/).
	noteRect, ok := tt.Find("notes.txt")
	if !ok {
		t.Fatalf("expected notes.txt visible inside assets, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: noteRect.X + noteRect.W/2, Y: noteRect.Y + noteRect.H/2})
	tt.Frame()
	tt.Frame()
	if !equalPath(m.codeWS.TreeSelectedPath, noteFile) || m.codeWS.TreeSelectedIsDir {
		t.Fatalf("expected file selected: path=%q isDir=%v", m.codeWS.TreeSelectedPath, m.codeWS.TreeSelectedIsDir)
	}
	if !m.isSidebarTreeFocused() {
		t.Fatal("expected single-clicking file to keep focus in sidebar tree like VS Code")
	}

	// 4. Simulate browser "Copy Image" (both https:// URIList + PNG): must classify as image only and save image_1.png.
	activeCtx.Clipboard().SetData(transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.URIList, []byte("https://example.com/banner.png")),
		transfer.Bytes(transfer.PNG, pngBytes),
	)))
	hasImg, hasFiles := m.clipboardPasteCapabilities(activeCtx)
	if !hasImg || hasFiles {
		t.Fatalf("browser image with https URIList must report hasImg=true hasFiles=false, got (%v, %v)", hasImg, hasFiles)
	}

	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if gotSubImg1, err := os.ReadFile(filepath.Join(sub, "image_1.png")); err != nil || !bytes.Equal(gotSubImg1, pngBytes) {
		t.Fatalf("expected Ctrl+V on selected file with browser image clipboard to create assets/image_1.png, err=%v", err)
	}

	// 5. Arrow navigation keeps focus and moves selection cleanly.
	prevSel := m.codeWS.TreeSelectedPath
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if equalPath(m.codeWS.TreeSelectedPath, prevSel) {
		t.Fatalf("expected KeyUp to move selection away from %q", prevSel)
	}
	if !m.isSidebarTreeFocused() {
		t.Fatal("expected sidebar tree focus retained after arrow navigation")
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in sidebar tree paste flow, got %v", tt.Untracked())
	}
}

func TestSidebarTreeFolderDropCopiesExternalFiles(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	root := t.TempDir()
	sub := filepath.Join(root, "images")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-drop", Name: "proj", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-drop"

	extDir := t.TempDir()
	extImg := filepath.Join(extDir, "shot.png")
	pngBytes := makeWorkspaceTestPNG(t)
	if err := os.WriteFile(extImg, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// Dropping onto subfolder copies directly into subfolder.
	m.handleTreeFolderRowFileDrop(sub, false, []string{extImg})
	if got, err := os.ReadFile(filepath.Join(sub, "shot.png")); err != nil || !bytes.Equal(got, pngBytes) {
		t.Fatalf("expected subfolder drop to copy shot.png into images/, err=%v", err)
	}

	// Dropping a regular file onto root folder copies into root folder.
	m.handleTreeFolderRowFileDrop(root, true, []string{extImg})
	if got, err := os.ReadFile(filepath.Join(root, "shot.png")); err != nil || !bytes.Equal(got, pngBytes) {
		t.Fatalf("expected root folder file drop to copy shot.png into root, err=%v", err)
	}

	// Dropping an external directory onto root folder still adds it to the workspace.
	extraRepo := t.TempDir()
	m.handleTreeFolderRowFileDrop(root, true, []string{extraRepo})
	if len(m.codeWS.Data.Folders) != 2 {
		t.Fatalf("expected dropping directory on root row to add workspace folder, got %d folders", len(m.codeWS.Data.Folders))
	}
}

func TestMarkdownEditorCtrlVPasteImageSavesAndInsertsLink(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.SidebarMode = "workspace"

	root := t.TempDir()
	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(docsDir, "guide.md")
	if err := os.WriteFile(mdPath, []byte("# Guide\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-md", Name: "proj", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-md"
	m.codeWS.Data.LayoutMode = codews.LayoutCodeOnly
	m.openWorkspaceFile(mdPath)

	tab := m.activeCodeTab()
	if tab == nil || tab.EditBuf == nil || tab.State == nil {
		t.Fatalf("expected markdown tab loaded with editor state: %+v", tab)
	}
	tab.MarkdownPrev = false

	pngBytes := makeWorkspaceTestPNG(t)
	var activeCtx *ui.Context
	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		m.registerWorkspaceShortcuts()
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceEditorPane(p)
		})
	}, 960, 560, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	if !tab.EditorHandle.Valid() {
		t.Fatal("expected markdown editor handle mounted")
	}
	tab.EditorHandle.Focus()
	tt.Frame()

	// Image-only clipboard inserts the final unique link and saves its image.
	activeCtx.Clipboard().SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	imageName := firstMarkdownImageTarget(t, tab.EditBuf.String())
	if gotImg, err := os.ReadFile(filepath.Join(docsDir, imageName)); err != nil || !bytes.Equal(gotImg, pngBytes) {
		t.Fatalf("expected pasted image %s, err=%v", imageName, err)
	}

	// Plain text uses normal paste and does not create another image.
	activeCtx.Clipboard().SetText("plain_snippet")
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if images, _ := filepath.Glob(filepath.Join(docsDir, "image_*.png")); len(images) != 1 {
		t.Fatalf("plain text paste unexpectedly saved another image: %v", images)
	}
	if !strings.Contains(tab.EditBuf.String(), "plain_snippet") {
		t.Fatalf("expected plain text pasted into Markdown buffer, got %q", tab.EditBuf.String())
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in Markdown editor image paste, got %v", tt.Untracked())
	}
}

func TestSidebarTreeRightClickPasteAndFocusIsolation(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.SidebarMode = "workspace"
	h.cfg.SidebarCollapsed = false

	root := t.TempDir()
	sub := filepath.Join(root, "shots")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-ctx", Name: "repo_ctx", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-ctx"
	m.setWorkspaceDirExpanded("wsf-ctx", root, root, true)
	m.ensureDirLoaded(root)
	m.ensureDirLoaded(sub)

	pngBytes := makeWorkspaceTestPNG(t)
	var activeCtx *ui.Context
	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		m.registerWorkspaceShortcuts()
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceSidebar(p)
		})
	}, 420, 640, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	// 1. Right-click subfolder "shots" with PNG on clipboard -> click "Paste Clipboard Image" menu item.
	activeCtx.Clipboard().SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	subRect, ok := tt.Find("shots")
	if !ok {
		t.Fatalf("expected subfolder 'shots' in sidebar, texts=%v", tt.Texts())
	}
	tt.RightClickAt(ui.Point{X: subRect.X + subRect.W/2, Y: subRect.Y + subRect.H/2})
	tt.Frame()
	pasteImgLbl := i18n.T("t_codews_menu_paste_image")
	if err := tt.Click(pasteImgLbl); err != nil {
		t.Fatalf("expected context menu item %q on subfolder right-click: %v (texts=%v)", pasteImgLbl, err, tt.Texts())
	}
	tt.Frame()
	if got, err := os.ReadFile(filepath.Join(sub, "image.png")); err != nil || !bytes.Equal(got, pngBytes) {
		t.Fatalf("expected right-click paste image to create shots/image.png, err=%v", err)
	}

	// 2. Focus the sidebar filter TextInput -> Ctrl+V must NOT paste an image into the folder.
	filterAria := i18n.T("t_codews_filter_aria")
	if err := tt.Click(filterAria); err != nil {
		t.Fatalf("click filter input %q failed: %v", filterAria, err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if _, err := os.Stat(filepath.Join(sub, "image_1.png")); !os.IsNotExist(err) {
		t.Fatalf("Ctrl+V while filter TextInput is focused must not paste image into folder, err=%v", err)
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in right-click paste & focus isolation test, got %v", tt.Untracked())
	}
}

func TestSidebarTreeCtrlCCopiesFilesAndPathAndPathShortcuts(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.SidebarMode = "workspace"
	h.cfg.SidebarCollapsed = false

	root := t.TempDir()
	sub := filepath.Join(root, "assets")
	dst := filepath.Join(root, "dest")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	sampleFile := filepath.Join(sub, "logo.txt")
	if err := os.WriteFile(sampleFile, []byte("brand"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-copy", Name: "repo_copy", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-copy"
	m.setWorkspaceDirExpanded("wsf-copy", root, root, true)
	m.setWorkspaceDirExpanded("wsf-copy", root, sub, true)
	m.ensureDirLoaded(root)
	m.ensureDirLoaded(sub)
	m.ensureDirLoaded(dst)

	var activeCtx *ui.Context
	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		m.registerWorkspaceShortcuts()
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceSidebar(p)
		})
	}, 360, 640, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	// 1. Click subfolder "assets" and press Ctrl+C -> must write BOTH FileList (CF_HDROP) AND plain text absolute path.
	subRect, ok := tt.Find("assets")
	if !ok {
		t.Fatalf("expected 'assets' in tree, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: subRect.X + subRect.W/2, Y: subRect.Y + subRect.H/2})
	tt.Frame()
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()

	if gotText := activeCtx.Clipboard().Text(); !equalPath(gotText, sub) {
		t.Fatalf("expected Ctrl+C on folder to copy absolute path text %q, got %q", sub, gotText)
	}
	gotFiles, err := activeCtx.Clipboard().Data(transfer.FileList).Files()
	if err != nil || len(gotFiles) != 1 || !equalPath(gotFiles[0], sub) {
		t.Fatalf("expected Ctrl+C on folder to copy FileList [%q], got %v err=%v", sub, gotFiles, err)
	}
	if !m.isInternalTreeClipboardCurrent(activeCtx) {
		t.Fatal("expected internal tree clipboard to stay current right after writing dual-format system clipboard")
	}

	// 2. Click "dest" and press Ctrl+V -> copies the assets folder into dest/assets.
	dstRect, ok := tt.Find("dest")
	if !ok {
		t.Fatalf("expected 'dest' in tree, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: dstRect.X + dstRect.W/2, Y: dstRect.Y + dstRect.H/2})
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if got, err := os.ReadFile(filepath.Join(dst, "assets", "logo.txt")); err != nil || string(got) != "brand" {
		t.Fatalf("expected Ctrl+V into dest/ to copy assets/logo.txt, err=%v got=%q", err, string(got))
	}

	// 3. Click root folder "repo_copy" and press Ctrl+C -> copies root folder path + FileList.
	rootRect, ok := tt.Find("repo_copy")
	if !ok {
		t.Fatalf("expected 'repo_copy' in tree, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rootRect.X + rootRect.W/2, Y: rootRect.Y + rootRect.H/2})
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if gotText := activeCtx.Clipboard().Text(); !equalPath(gotText, root) {
		t.Fatalf("expected Ctrl+C on root folder to copy %q, got %q", root, gotText)
	}

	// 4. Select file "logo.txt" and test Shift+Alt+C (absolute path) & Ctrl+Shift+Alt+C (relative path).
	m.codeWS.TreeSelectedPath = sampleFile
	m.codeWS.TreeSelectedIsDir = false
	m.codeWS.LastTreeDir = sub
	m.focusSidebarTree()
	tt.Frame()

	tt.Key(ui.Shift|ui.Alt, ui.KeyC)
	tt.Frame()
	if gotText := activeCtx.Clipboard().Text(); !equalPath(gotText, sampleFile) {
		t.Fatalf("expected Shift+Alt+C to copy absolute path %q, got %q", sampleFile, gotText)
	}

	tt.Key(ui.Cmd|ui.Shift|ui.Alt, ui.KeyC)
	tt.Frame()
	if gotText := activeCtx.Clipboard().Text(); gotText != "assets/logo.txt" {
		t.Fatalf("expected Ctrl+Shift+Alt+C to copy relative path 'assets/logo.txt', got %q", gotText)
	}

	// 5. Verify WSL UNC path round-trips cleanly in buildTreeCopyTransferData.
	wslPath := `\\wsl.localhost\Ubuntu\home\ssx\demo_repo`
	wslData := buildTreeCopyTransferData([]string{wslPath})
	if txt, err := wslData.Read(transfer.Text); err != nil || string(txt) != wslPath {
		t.Fatalf("expected WSL text %q, got %q err=%v", wslPath, string(txt), err)
	}
	if wslFiles, err := wslData.Files(); err != nil || len(wslFiles) != 1 || !strings.EqualFold(wslFiles[0], wslPath) {
		t.Fatalf("expected WSL FileList [%q], got %v err=%v", wslPath, wslFiles, err)
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in Ctrl+C dual-format copy test, got %v", tt.Untracked())
	}
}

func TestMarkdownAsyncPasteImageDoesNotOverwriteLaterSelection(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.SidebarMode = "workspace"
	h.cfg.SidebarCollapsed = false

	root := t.TempDir()
	mdPath := filepath.Join(root, "doc.md")
	if err := os.WriteFile(mdPath, []byte("alpha\nbeta"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-md-async", Name: "md_async", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-md-async"
	m.openWorkspaceFile(mdPath)
	tab := m.activeCodeTab()
	if tab == nil || tab.EditBuf == nil || tab.State == nil {
		t.Fatal("expected active markdown tab with buffer and state")
	}
	tab.MarkdownPrev = false

	uiQueue := make(chan func(), 32)
	m.uiUpdateHook = func(fn func()) { uiQueue <- fn }
	drainUntil := func(label string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case cb := <-uiQueue:
				cb()
			case <-deadline:
				t.Fatalf("timed out waiting for %s", label)
			}
		}
	}

	var activeCtx *ui.Context
	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceEditorPane(p)
		})
	}, 640, 480, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	pngBytes := makeWorkspaceTestPNG(t)
	activeCtx.Clipboard().SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))

	// 1. Place caret at 0 (before "alpha"), trigger async Markdown image paste.
	tab.State.Select(0, 0)
	wantToasts := clipboardToastCount(h) + 1
	if !m.tryPasteClipboardImageIntoMarkdownTab(tab, tab.State, activeCtx) {
		t.Fatal("expected tryPasteClipboardImageIntoMarkdownTab to accept PNG clipboard")
	}
	// The link exists before file I/O finishes; selecting beta must remain independent.
	firstName := firstMarkdownImageTarget(t, tab.EditBuf.String())
	beta := strings.Index(tab.EditBuf.String(), "beta")
	tab.State.Select(beta, beta+4)
	if got := tab.State.SelectedText(); got != "beta" {
		t.Fatalf("expected selection 'beta', got %q", got)
	}

	drainUntil("first async markdown paste", func() bool {
		return clipboardToastCount(h) >= wantToasts
	})
	tt.Frame()

	wantText := "![image](" + firstName + ")alpha\nbeta"
	if got := tab.EditBuf.String(); got != wantText {
		t.Fatalf("async markdown paste corrupted buffer: got %q, want %q", got, wantText)
	}
	if gotSel := tab.State.SelectedText(); gotSel != "beta" {
		t.Fatalf("expected later selection 'beta' to remain intact, got %q", gotSel)
	}

	// 2. Concurrent edit during async paste: caret at 0, paste starts, user appends "!" at end before callback runs.
	tab.State.Select(0, 0)
	wantToasts = clipboardToastCount(h) + 1
	if !m.tryPasteClipboardImageIntoMarkdownTab(tab, tab.State, activeCtx) {
		t.Fatal("expected second async markdown paste to start")
	}
	secondName := firstMarkdownImageTarget(t, tab.EditBuf.String())
	endOff := tab.EditBuf.Len()
	tab.EditBuf.Edit(editor.Edit{Start: endOff, End: endOff, Text: "!"})
	drainUntil("second async markdown paste", func() bool {
		return clipboardToastCount(h) >= wantToasts
	})
	tt.Frame()

	wantAfterEdit := "![image](" + secondName + ")" + wantText + "!"
	if got := tab.EditBuf.String(); got != wantAfterEdit {
		t.Fatalf("concurrent edit + async markdown paste mismatch: got %q, want %q", got, wantAfterEdit)
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in async markdown paste test, got %v", tt.Untracked())
	}
}

func TestAsyncTreePasteDoesNotStealFolderSelection(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	root := t.TempDir()
	dirA := filepath.Join(root, "dir_a")
	dirB := filepath.Join(root, "dir_b")
	extDir := t.TempDir()
	extFile := filepath.Join(extDir, "hello.txt")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-sel", Name: "sel_repo", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-sel"
	m.setWorkspaceDirExpanded("wsf-sel", root, root, true)
	m.ensureDirLoaded(root)
	m.ensureDirLoaded(dirA)
	m.ensureDirLoaded(dirB)

	toastCount := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.toasts)
	}
	uiQueue := make(chan func(), 64)
	m.uiUpdateHook = func(fn func()) { uiQueue <- fn }
	drainUntilToast := func(label string, targetToasts int, expectFile string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			if toastCount() >= targetToasts {
				if _, err := os.Stat(expectFile); err == nil {
					return
				}
			}
			select {
			case cb := <-uiQueue:
				cb()
			case <-deadline:
				t.Fatalf("timed out waiting for %s (toasts=%d want>=%d file=%q)", label, toastCount(), targetToasts, expectFile)
			}
		}
	}

	// 1. Async clipboard image paste into dirA while user switches selection to dirB.
	m.codeWS.TreeSelectedPath = dirA
	m.codeWS.TreeSelectedIsDir = true
	m.codeWS.LastTreeDir = dirA
	wantToast1 := toastCount() + 1
	m.PasteClipboardImagePayloadToDir(dirA, termkit.ClipboardImagePayload{
		Bytes: makeWorkspaceTestPNG(t),
		Ext:   ".png",
	})
	m.codeWS.TreeSelectedPath = dirB
	m.codeWS.TreeSelectedIsDir = true
	m.codeWS.LastTreeDir = dirB

	drainUntilToast("image paste", wantToast1, filepath.Join(dirA, "image.png"))
	if !equalPath(m.codeWS.TreeSelectedPath, dirB) || !equalPath(m.codeWS.LastTreeDir, dirB) {
		t.Fatalf("image paste stole selection from dirB: sel=%q lastDir=%q", m.codeWS.TreeSelectedPath, m.codeWS.LastTreeDir)
	}
	if got := m.selectedTreePasteTargetDir(); !equalPath(got, dirB) {
		t.Fatalf("next paste target should stay dirB, got %q", got)
	}

	// 2. Async external file copy paste into dirA while user switches selection to dirB.
	m.codeWS.TreeSelectedPath = dirA
	m.codeWS.TreeSelectedIsDir = true
	m.codeWS.LastTreeDir = dirA
	wantToast2 := toastCount() + 1
	m.PasteClipboardFilesToDir(dirA, []string{extFile})
	m.codeWS.TreeSelectedPath = dirB
	m.codeWS.TreeSelectedIsDir = true
	m.codeWS.LastTreeDir = dirB

	drainUntilToast("external file paste", wantToast2, filepath.Join(dirA, "hello.txt"))
	if !equalPath(m.codeWS.TreeSelectedPath, dirB) || !equalPath(m.codeWS.LastTreeDir, dirB) {
		t.Fatalf("file paste stole selection from dirB: sel=%q lastDir=%q", m.codeWS.TreeSelectedPath, m.codeWS.LastTreeDir)
	}

	// 3. Async internal tree clipboard paste into dirA while user switches selection to dirB.
	m.codeWS.TreeClipboardPaths = []string{extFile}
	m.codeWS.TreeClipboardCut = false
	m.codeWS.TreeSelectedPath = dirA
	m.codeWS.TreeSelectedIsDir = true
	m.codeWS.LastTreeDir = dirA
	wantToast3 := toastCount() + 1
	if !m.PasteInternalTreeClipboardToDir(dirA) {
		t.Fatal("expected PasteInternalTreeClipboardToDir to start")
	}
	m.codeWS.TreeSelectedPath = dirB
	m.codeWS.TreeSelectedIsDir = true
	m.codeWS.LastTreeDir = dirB

	drainUntilToast("internal tree paste", wantToast3, filepath.Join(dirA, "hello copy.txt"))
	if !equalPath(m.codeWS.TreeSelectedPath, dirB) || !equalPath(m.codeWS.LastTreeDir, dirB) {
		t.Fatalf("internal tree paste stole selection from dirB: sel=%q lastDir=%q", m.codeWS.TreeSelectedPath, m.codeWS.LastTreeDir)
	}
}

func TestMixedClipboardFilesAndImageFallbackRunsAsyncOffUIThread(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	root := t.TempDir()
	dirA := filepath.Join(root, "assets")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	realSrc := filepath.Join(t.TempDir(), "real_photo.png")
	pngBytes := makeWorkspaceTestPNG(t)
	if err := os.WriteFile(realSrc, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-mix", Name: "mix_repo", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-mix"
	m.codeWS.TreeSelectedPath = dirA
	m.codeWS.TreeSelectedIsDir = true
	m.codeWS.LastTreeDir = dirA

	toastCount := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.toasts)
	}
	uiQueue := make(chan func(), 32)
	m.uiUpdateHook = func(fn func()) { uiQueue <- fn }
	drainUntilToastAndFile := func(label string, targetToasts int, expectPath string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			if toastCount() >= targetToasts {
				if _, err := os.Stat(expectPath); err == nil {
					return
				}
			}
			select {
			case cb := <-uiQueue:
				cb()
			case <-deadline:
				t.Fatalf("timed out waiting for %s (toasts=%d want>=%d path=%q)", label, toastCount(), targetToasts, expectPath)
			}
		}
	}

	var activeCtx *ui.Context
	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceSidebar(p)
		})
	}, 360, 480, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	makeMixedFileAndPNG := func(filePath string) transfer.Data {
		t.Helper()
		fd, err := transfer.FileData(filePath)
		if err != nil {
			t.Fatalf("transfer.FileData(%q): %v", filePath, err)
		}
		fileBytes, err := fd.Read(transfer.FileList)
		if err != nil {
			t.Fatalf("read FileList bytes: %v", err)
		}
		return transfer.New(transfer.NewItem(
			transfer.Bytes(transfer.FileList, fileBytes),
			transfer.Bytes(transfer.PNG, pngBytes),
		))
	}

	// 1. Stale missing file path + valid PNG on clipboard -> falls back asynchronously to image.png.
	missingPath := filepath.Join(root, "stale_browser_cache.png")
	activeCtx.Clipboard().SetData(makeMixedFileAndPNG(missingPath))
	wantT1 := toastCount() + 1
	if !m.handleSidebarTreePaste(activeCtx, dirA) {
		t.Fatal("expected handleSidebarTreePaste to consume mixed clipboard")
	}
	savedFallback := filepath.Join(dirA, "image.png")
	drainUntilToastAndFile("mixed fallback image", wantT1, savedFallback)
	if got, err := os.ReadFile(savedFallback); err != nil || !termkit.IsValidPNG(got) {
		t.Fatalf("expected valid fallback PNG at %q, err=%v len=%d", savedFallback, err, len(got))
	}

	// 2. Existing file path + PNG on clipboard -> copies the real file asynchronously (preserves real_photo.png).
	activeCtx.Clipboard().SetData(makeMixedFileAndPNG(realSrc))
	wantT2 := toastCount() + 1
	if !m.handleSidebarTreePaste(activeCtx, dirA) {
		t.Fatal("expected handleSidebarTreePaste to consume mixed existing-file clipboard")
	}
	copiedReal := filepath.Join(dirA, "real_photo.png")
	drainUntilToastAndFile("mixed real file copy", wantT2, copiedReal)
	if got, err := os.ReadFile(copiedReal); err != nil || !bytes.Equal(got, pngBytes) {
		t.Fatalf("expected copied real_photo.png bytes to match, err=%v len=%d", err, len(got))
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in mixed clipboard fallback test, got %v", tt.Untracked())
	}
}

func TestWorkspaceSwitchClearsStaleTreeSelectionForPathShortcuts(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.SidebarMode = "workspace"
	h.cfg.SidebarCollapsed = false

	wsA := t.TempDir()
	wsB := t.TempDir()
	fileA := filepath.Join(wsA, "a.go")
	fileB := filepath.Join(wsB, "b.go")
	if err := os.WriteFile(fileA, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-a", Name: "ws_a", Path: wsA}}
	m.codeWS.Data.ActiveFolderID = "wsf-a"
	m.codeWS.TreeSelectedPath = fileA
	m.codeWS.TreeSelectedIsDir = false
	m.codeWS.LastTreeDir = wsA

	// 1. Even if Folders changes without clearing TreeSelectedPath, selectedTreeEntryForCopy must reject stale paths outside current workspace.
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-b", Name: "ws_b", Path: wsB}}
	m.codeWS.Data.ActiveFolderID = "wsf-b"
	root, sel, ok := m.selectedTreeEntryForCopy()
	if !ok || !equalPath(sel, wsB) || !equalPath(root, wsB) {
		t.Fatalf("expected selectedTreeEntryForCopy to ignore stale wsA selection and return wsB (%q), got root=%q sel=%q ok=%v", wsB, root, sel, ok)
	}

	// 2. Switching workspace via applyLoadedWorkspaceToState clears stale selection & Shift+Alt+C copies wsB path (not wsA/a.go).
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-a", Name: "ws_a", Path: wsA}}
	m.codeWS.Data.ActiveFolderID = "wsf-a"
	m.codeWS.TreeSelectedPath = fileA
	m.codeWS.LastTreeDir = wsA

	wsBFile := filepath.Join(t.TempDir(), "ws_b.deck_ws.json")
	m.applyLoadedWorkspaceToState(wsBFile, codews.WorkspaceDocument{Name: "ws_b"}, []codews.WorkspaceFolder{{ID: "wsf-b", Name: "ws_b", Path: wsB}}, nil)
	if m.codeWS.TreeSelectedPath != "" || m.codeWS.LastTreeDir != "" {
		t.Fatalf("expected applyLoadedWorkspaceToState to clear stale selection, got sel=%q lastDir=%q", m.codeWS.TreeSelectedPath, m.codeWS.LastTreeDir)
	}

	var activeCtx *ui.Context
	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		m.registerWorkspaceShortcuts()
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceSidebar(p)
		})
	}, 360, 480, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	tt.Key(ui.Shift|ui.Alt, ui.KeyC)
	tt.Frame()
	if got := activeCtx.Clipboard().Text(); !equalPath(got, wsB) {
		t.Fatalf("expected Shift+Alt+C after switching to wsB to copy %q, got %q", wsB, got)
	}

	// 3. Removing a folder clears stale selection belonging to the removed folder.
	m.codeWS.TreeSelectedPath = fileB
	m.codeWS.LastTreeDir = wsB
	m.RemoveWorkspaceFolder("wsf-b")
	if m.codeWS.TreeSelectedPath != "" || m.codeWS.LastTreeDir != "" {
		t.Fatalf("expected RemoveWorkspaceFolder to clear removed folder selection, got sel=%q lastDir=%q", m.codeWS.TreeSelectedPath, m.codeWS.LastTreeDir)
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in workspace switch path shortcut test, got %v", tt.Untracked())
	}
}

func TestMarkdownSecondarySplitMultiEditAndMovedFileAsyncPaste(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.SidebarMode = "workspace"
	h.cfg.SidebarCollapsed = false

	root := t.TempDir()
	oldDir := filepath.Join(root, "old")
	newDir := filepath.Join(root, "new")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(oldDir, "doc.md")
	if err := os.WriteFile(mdPath, []byte("first\nsecond"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "wsf-md-edge", Name: "md_edge", Path: root}}
	m.codeWS.Data.ActiveFolderID = "wsf-md-edge"
	m.openWorkspaceFile(mdPath)
	tab := m.activeCodeTab()
	if tab == nil || tab.EditBuf == nil || tab.State == nil {
		t.Fatal("expected active markdown tab")
	}
	tab.MarkdownPrev = false

	secState := m.ensureTabSecondaryState(tab)
	if secState == nil || secState == tab.State || secState != tab.SecondaryState {
		t.Fatalf("expected distinct SecondaryState on tab")
	}

	uiQueue := make(chan func(), 32)
	m.uiUpdateHook = func(fn func()) { uiQueue <- fn }
	toastCount := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.toasts)
	}
	drainUntilToast := func(label string, target int) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for toastCount() < target {
			select {
			case cb := <-uiQueue:
				cb()
			case <-deadline:
				t.Fatalf("timed out waiting for %s (toasts=%d want>=%d)", label, toastCount(), target)
			}
		}
	}

	var activeCtx *ui.Context
	p := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(p, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		activeCtx = c
		m.focusContext = c
		c.SetTheme(theme)
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill)).Children(func() {
			m.renderCodeWorkspaceEditorPane(p)
		})
	}, 640, 480, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	pngBytes := makeWorkspaceTestPNG(t)
	activeCtx.Clipboard().SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))

	// 1. Secondary split pane paste must insert into the shared buffer at SecondaryState's caret.
	tab.State.Select(0, 0)
	secState.Select(6, 6) // right before "second"
	wantT1 := toastCount() + 1
	if !m.tryPasteClipboardImageIntoMarkdownTab(tab, secState, activeCtx) {
		t.Fatal("expected secondary split markdown paste to start")
	}
	firstName := firstMarkdownImageTarget(t, tab.EditBuf.String())
	drainUntilToast("secondary split paste", wantT1)
	if got := tab.EditBuf.String(); got != "first\n![image]("+firstName+")second" {
		t.Fatalf("secondary split paste mismatch: got %q, want %q", got, "first\n![image]("+firstName+")second")
	}

	// 2. Multiple concurrent edits at BOTH start and end during async save must preserve the middle anchor.
	tab.EditBuf.Set("HEADER\nmiddle anchor\nFOOTER")
	midEnd := len("HEADER\nmiddle anchor")
	tab.State.Select(midEnd, midEnd)
	wantT2 := toastCount() + 1
	if !m.tryPasteClipboardImageIntoMarkdownTab(tab, tab.State, activeCtx) {
		t.Fatal("expected middle-anchor async paste to start")
	}
	secondName := firstMarkdownImageTarget(t, tab.EditBuf.String())
	// Edit start ("HEADER" -> "UPDATED HEADER") AND edit end (append " EXTENDED").
	tab.EditBuf.Edit(editor.Edit{Start: 0, End: len("HEADER"), Text: "UPDATED HEADER"})
	endPos := tab.EditBuf.Len()
	tab.EditBuf.Edit(editor.Edit{Start: endPos, End: endPos, Text: " EXTENDED"})

	drainUntilToast("multi-edit middle anchor paste", wantT2)
	wantMid := "UPDATED HEADER\nmiddle anchor![image](" + secondName + ")\nFOOTER EXTENDED"
	if got := tab.EditBuf.String(); got != wantMid {
		t.Fatalf("multi-edit middle anchor mismatch:\ngot:  %q\nwant: %q", got, wantMid)
	}

	// Moving the document during image saving must update the generated relative link.
	tab.EditBuf.Set("note: ")
	tab.State.Select(6, 6)
	wantT3 := toastCount() + 1
	if !m.tryPasteClipboardImageIntoMarkdownTab(tab, tab.State, activeCtx) {
		t.Fatal("expected moved-file async paste to start")
	}
	thirdName := firstMarkdownImageTarget(t, tab.EditBuf.String())
	movedPath := filepath.Join(newDir, "doc.md")
	if err := os.Rename(mdPath, movedPath); err != nil {
		t.Fatalf("rename md file: %v", err)
	}
	m.rebindOpenTabsAfterMove(mdPath, movedPath, false)

	drainUntilToast("moved-file paste", wantT3)
	wantMovedText := "note: ![image](../old/" + thirdName + ")"
	if got := tab.EditBuf.String(); got != wantMovedText {
		t.Fatalf("moved-file markdown link mismatch: got %q, want %q", got, wantMovedText)
	}
	resolvedImg := filepath.Clean(filepath.Join(filepath.Dir(tab.Path), filepath.FromSlash("../old/"+thirdName)))
	if _, err := os.Stat(resolvedImg); err != nil {
		t.Fatalf("resolved relative link target %q does not exist: %v", resolvedImg, err)
	}

	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads in markdown edge cases test, got %v", tt.Untracked())
	}
}

type embeddedKittyProbeConn struct {
	mu     sync.Mutex
	rx     chan []byte
	tx     bytes.Buffer
	closed chan struct{}
	once   sync.Once
}

func (c *embeddedKittyProbeConn) Read(b []byte) (int, error) {
	select {
	case chunk, ok := <-c.rx:
		if !ok {
			return 0, io.EOF
		}
		return copy(b, chunk), nil
	case <-c.closed:
		return 0, io.EOF
	}
}
func (c *embeddedKittyProbeConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tx.Write(b)
}
func (c *embeddedKittyProbeConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
func (c *embeddedKittyProbeConn) TakeSent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.tx.String()
	c.tx.Reset()
	return s
}

func TestEmbeddedTerminalOnPastePreservesKittyMultiFormatFiles(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	conn := &embeddedKittyProbeConn{
		rx:     make(chan []byte, 4),
		closed: make(chan struct{}),
	}
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	// Enable Kitty paste-events protocol (DECSET 5522) in the VT emulator.
	conn.rx <- []byte("\x1b[?5522hREADY")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(term.Text(), "READY") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	conn.TakeSent()

	pane := &embeddedTermPane{
		ID:   "pane-kitty",
		Term: term,
		Spec: termkit.LaunchSpec{IsWSL: true},
	}
	samplePath := `D:\code\ssx\agent_deck\docs`
	dualData := buildTreeCopyTransferData([]string{samplePath})

	// 1. Kitty 5522 ON: OnPaste must return false so full multi-format transfer.Data (text/uri-list + text/plain) is offered.
	pane.kittyPasteMode.Store(true)
	if m.handleEmbeddedTerminalOnPaste("sess-kitty", pane, dualData) {
		t.Fatal("expected handleEmbeddedTerminalOnPaste to return false in Kitty 5522 mode to preserve multi-format clipboard")
	}
	term.PasteData(dualData)
	deadline = time.Now().Add(time.Second)
	var offer string
	for time.Now().Before(deadline) {
		if s := conn.TakeSent(); s != "" {
			offer += s
			if strings.Contains(offer, "status=DONE") {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	decodedMimes := decodeKitty5522OfferedMimes(t, offer)
	if !strings.Contains(decodedMimes, "text/uri-list") || !strings.Contains(decodedMimes, "text/plain") {
		t.Fatalf("expected Kitty 5522 paste offer to preserve both text/uri-list and text/plain, decoded=%q raw=%q", decodedMimes, offer)
	}

	// 2. Kitty 5522 OFF on WSL pane: OnPaste intercepts and formats D:\... -> /mnt/d/...
	conn.rx <- []byte("\x1b[?5522lDONE")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(term.Text(), "DONE") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	conn.TakeSent()
	pane.kittyPasteMode.Store(false)
	if !m.handleEmbeddedTerminalOnPaste("sess-kitty", pane, dualData) {
		t.Fatal("expected handleEmbeddedTerminalOnPaste to format dual-format file path when Kitty mode is off")
	}
	deadline = time.Now().Add(time.Second)
	var pasted string
	for time.Now().Before(deadline) {
		if s := conn.TakeSent(); s != "" {
			pasted += s
			if strings.Contains(pasted, "/mnt/d/code/ssx/agent_deck/docs") {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(pasted, "/mnt/d/code/ssx/agent_deck/docs") {
		t.Fatalf("expected WSL formatted path '/mnt/d/code/ssx/agent_deck/docs', got %q", pasted)
	}
}

func decodeKitty5522OfferedMimes(t *testing.T, offer string) string {
	t.Helper()
	marker := "mime=Lg==:"
	idx := strings.Index(offer, marker)
	if idx < 0 {
		t.Fatalf("expected Kitty 5522 mime list frame (%q) in %q", marker, offer)
	}
	rest := offer[idx+len(marker):]
	semi := strings.IndexByte(rest, ';')
	if semi < 0 {
		t.Fatalf("malformed Kitty 5522 DATA frame in %q", offer)
	}
	rest = rest[semi+1:]
	st := strings.Index(rest, "\x1b\\")
	if st < 0 {
		t.Fatalf("unterminated Kitty 5522 DATA frame in %q", offer)
	}
	raw, err := base64.StdEncoding.DecodeString(rest[:st])
	if err != nil {
		t.Fatalf("decode Kitty 5522 mime list %q: %v", rest[:st], err)
	}
	return string(raw)
}

func TestEmbeddedKittyPasteConfirmationKeepsClipboardSnapshot(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	h.cfg.Terminal.MultiLinePasteWarn = "always"
	conn := &embeddedKittyProbeConn{rx: make(chan []byte, 4), closed: make(chan struct{})}
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	conn.rx <- []byte("\x1b[?5522hREADY")
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(term.Text(), "READY") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(term.Text(), "READY") {
		t.Fatal("terminal was not ready")
	}
	conn.TakeSent()
	pane := &embeddedTermPane{ID: "confirmed-pane", Term: term}
	pane.kittyPasteMode.Store(true)
	sess := &embeddedTermSession{ID: "confirmed-session", ActivePaneID: pane.ID, Root: termkit.NewLeaf(pane.ID), Panes: map[string]*embeddedTermPane{pane.ID: pane}}
	m.term.Sessions = append(m.term.Sessions, sess)
	data := buildTreeCopyTransferData([]string{`D:\docs\one.txt`, `D:\docs\two.txt`})
	marker := "original"
	items := append(data.Items(), transfer.NewItem(transfer.Lazy("application/x-test-marker", func() ([]byte, error) { return []byte(marker), nil })))
	data = transfer.New(items...)
	if !m.handleEmbeddedTerminalOnPaste(sess.ID, pane, data) || !m.term.PasteConfirm.Open {
		t.Fatal("expected multiline confirmation")
	}
	marker = "changed"
	if raw, err := m.term.PasteConfirm.ClipboardData.Read("application/x-test-marker"); err != nil || string(raw) != "original" {
		t.Fatalf("confirmation did not freeze clipboard providers: %q, %v", raw, err)
	}
	m.confirmPasteModal(false)
	if m.term.PasteConfirm.Open || len(m.term.PasteConfirm.ClipboardData.Formats()) > 0 {
		t.Fatal("confirmation retained its clipboard snapshot")
	}
	var offer string
	deadline = time.Now().Add(2 * time.Second)
	for !strings.Contains(offer, "status=DONE") && time.Now().Before(deadline) {
		offer += conn.TakeSent()
		time.Sleep(5 * time.Millisecond)
	}
	mimes := decodeKitty5522OfferedMimes(t, offer)
	if !strings.Contains(mimes, "text/uri-list") || !strings.Contains(mimes, "text/plain") || !strings.Contains(mimes, "application/x-test-marker") {
		t.Fatalf("confirmation lost formats: %q", mimes)
	}
	if !m.handleEmbeddedTerminalOnPaste(sess.ID, pane, data) {
		t.Fatal("expected another confirmation")
	}
	m.closePasteConfirmModal()
	if len(m.term.PasteConfirm.ClipboardData.Formats()) > 0 {
		t.Fatal("cancellation retained its clipboard snapshot")
	}
	if !m.handleEmbeddedTerminalOnPaste(sess.ID, pane, data) {
		t.Fatal("expected single-line paste confirmation")
	}
	m.confirmPasteModal(true)
	offer = ""
	deadline = time.Now().Add(2 * time.Second)
	for !strings.Contains(offer, "status=DONE") && time.Now().Before(deadline) {
		offer += conn.TakeSent()
		time.Sleep(5 * time.Millisecond)
	}
	if mimes := decodeKitty5522OfferedMimes(t, offer); strings.Contains(mimes, "text/uri-list") || !strings.Contains(mimes, "text/plain") {
		t.Fatalf("explicit single-line paste must send text only: %q", mimes)
	}
}
