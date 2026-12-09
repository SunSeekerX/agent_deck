package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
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
