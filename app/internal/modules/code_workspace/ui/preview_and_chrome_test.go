package ui

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"golang.org/x/image/font/gofont/goregular"
)

func buildSmallICOBytes(t *testing.T) []byte {
	t.Helper()
	mkPNG := func(sz int, c color.NRGBA) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
		for y := 0; y < sz; y++ {
			for x := 0; x < sz; x++ {
				img.SetNRGBA(x, y, c)
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	p32 := mkPNG(32, color.NRGBA{R: 50, G: 130, B: 240, A: 255})
	p16 := mkPNG(16, color.NRGBA{R: 240, G: 120, B: 40, A: 255})

	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))
	_ = binary.Write(&out, binary.LittleEndian, uint16(2))
	off0 := uint32(6 + 32)
	off1 := off0 + uint32(len(p32))
	for _, e := range []struct {
		w, h byte
		sz   uint32
		off  uint32
	}{
		{32, 32, uint32(len(p32)), off0},
		{16, 16, uint32(len(p16)), off1},
	} {
		out.Write([]byte{e.w, e.h, 0, 0})
		_ = binary.Write(&out, binary.LittleEndian, uint16(1))
		_ = binary.Write(&out, binary.LittleEndian, uint16(32))
		_ = binary.Write(&out, binary.LittleEndian, e.sz)
		_ = binary.Write(&out, binary.LittleEndian, e.off)
	}
	out.Write(p32)
	out.Write(p16)
	return out.Bytes()
}

func TestPersistentOpenFileTabBarAndSimplifiedWorkspaceTopBar(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()
	f1 := filepath.Join(dir, "main.go")
	f2 := filepath.Join(dir, "README.md")
	_ = os.WriteFile(f1, []byte("package main\nfunc main() {}\n"), 0644)
	_ = os.WriteFile(f2, []byte("# Hello\n"), 0644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f-demo", Name: "demo_proj", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f-demo"
	mod.codeWS.Data.LayoutMode = codews.LayoutDock
	mod.codeWS.Data.Dock.TopMode = "code"
	mod.codeWS.Data.Dock.BottomCollapsed = true
	mod.openWorkspaceFile(f1)
	mod.openWorkspaceFile(f2)

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(240), s.Height(s.Fill), s.NoShrink(true)).Children(func() {
				mod.RenderSidebar(pal)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
			})
		})
	}, 1280, 760, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Workspace sidebar replaces AGENTDECK Logo with Workspace Switcher directly.
	if tt.HasText("AGENTDECK") {
		t.Fatal("workspace sidebar should not render AGENTDECK logo block anymore")
	}

	// 2. TopBar shows crisp Code | Terminals segmented toggle, hides terminal-only Launch & Scope in code mode.
	if !tt.HasText(i18n.T("t_codews_dock_top_code_short")) {
		t.Fatal("expected clean short Code toggle label in workspace top bar")
	}
	if tt.HasText(i18n.T("t_codews_dock_scope_proj_short")) {
		t.Fatal("did not expect terminal project-scope button while in code mode")
	}
	if tt.HasText(i18n.T("t_codews_tabs_vertical_btn")) || tt.HasText(i18n.Tf("t_codews_tabs_open_count", i18n.Args{"count": 2})) {
		t.Fatal("did not expect redundant Vertical or Open(N) buttons on simplified horizontal tab bar")
	}

	// 3. Switch Dock top area to Terminal Stack -> persistent tab bar MUST stay visible with both open files!
	if err := tt.Click(i18n.Tf("t_codews_dock_top_count_fmt", i18n.Args{"count": 0})); err != nil {
		t.Fatalf("click Terminals toggle failed: %v", err)
	}
	tt.Frame()
	if mod.codeWS.Data.Dock.TopMode != "stack" {
		t.Fatalf("expected TopMode=stack, got %q", mod.codeWS.Data.Dock.TopMode)
	}
	if !tt.HasText("main.go") || !tt.HasText("README.md") {
		t.Fatal("expected persistent open-file tab bar to remain visible in Dock terminal stack mode")
	}

	// 4. Clicking main.go on the persistent tab bar switches directly back to Code view and activates main.go!
	if err := tt.Click("main.go"); err != nil {
		t.Fatalf("click main.go on persistent tab bar failed: %v", err)
	}
	tt.Frame()
	if mod.codeWS.Data.Dock.TopMode != "code" || !equalPath(mod.codeWS.ActiveTabPath, f1) {
		t.Fatalf("expected clicking tab to switch back to code mode and activate main.go, got mode=%q active=%q", mod.codeWS.Data.Dock.TopMode, mod.codeWS.ActiveTabPath)
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", untracked)
	}
}

func TestRichFilePreviewsHeadlessUI(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()
	icoPath := filepath.Join(dir, "favicon.ico")
	_ = os.WriteFile(icoPath, buildSmallICOBytes(t), 0644)

	svgPath := filepath.Join(dir, "logo.svg")
	_ = os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10" fill="#3B82F6"/></svg>`), 0644)

	csvPath := filepath.Join(dir, "users.csv")
	_ = os.WriteFile(csvPath, []byte("id,name,role\n1,alice,admin\n2,bob,dev\n"), 0644)

	zipPath := filepath.Join(dir, "pack.zip")
	zf, _ := os.Create(zipPath)
	zw := zip.NewWriter(zf)
	fw, _ := zw.Create("notes.txt")
	_, _ = fw.Write([]byte("zip inline preview ok"))
	_ = zw.Close()
	_ = zf.Close()

	dbPath := filepath.Join(dir, "store.sqlite")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT); INSERT INTO notes VALUES (1, 'hello_db');`)
	_ = db.Close()

	binPath := filepath.Join(dir, "tool.exe")
	_ = os.WriteFile(binPath, []byte{'M', 'Z', 0x90, 0x00, 0x03, 0x00, 0x00, 0x00, 0x04, 0x00, 0xFF, 0xFF, 0x00, 0x00, 0xB8, 0x00}, 0644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f-prev", Name: "prev_proj", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f-prev"
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1180, 720, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)

	// 1. Multi-frame ICO preview opens cleanly with frame buttons and checkerboard switcher
	mod.openWorkspaceFile(icoPath)
	tt.Frame()
	if !tt.HasText("ICO") || !tt.HasText("32×32 PNG") || !tt.HasText("16×16 PNG") {
		t.Fatalf("expected ICO preview with multi-frame selector, texts=%v", tt.Texts())
	}

	// 2. SVG opens in Split mode (both editor + live SVG preview visible!) and switches to Preview/Source
	mod.openWorkspaceFile(svgPath)
	tt.Frame()
	if !tt.HasText("SVG") || !tt.HasText("24 × 24 px") {
		t.Fatalf("expected SVG split preview with parsed viewBox dimensions, texts=%v", tt.Texts())
	}
	if err := tt.Click(i18n.T("t_codews_btn_md_preview")); err != nil {
		t.Fatalf("click SVG preview mode failed: %v", err)
	}
	tt.Frame()
	if mod.activeCodeTab().effectiveSVGMode() != "preview" {
		t.Fatalf("expected SVG mode preview, got %q", mod.activeCodeTab().effectiveSVGMode())
	}

	// 3. CSV opens in structured Table preview and can toggle to Source
	mod.openWorkspaceFile(csvPath)
	tt.Frame()
	if !tt.HasText("CSV") || !tt.HasText("alice") || !tt.HasText("bob") {
		t.Fatalf("expected CSV table preview with cell values, texts=%v", tt.Texts())
	}

	// 4. ZIP archive opens entry list and clicking an entry renders inline preview without extraction
	mod.openWorkspaceFile(zipPath)
	tt.Frame()
	if !tt.HasText("ZIP") || !tt.HasText("notes.txt") {
		t.Fatalf("expected ZIP archive entry list, texts=%v", tt.Texts())
	}
	if err := tt.Click("notes.txt"); err != nil {
		t.Fatalf("click zip entry failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("zip inline preview ok") {
		t.Fatalf("expected inline ZIP entry text preview, texts=%v", tt.Texts())
	}

	// 5. SQLite opens read-only with table list and row data
	mod.openWorkspaceFile(dbPath)
	tt.Frame()
	if !tt.HasText("SQLite 3") || !tt.HasText("notes") || !tt.HasText("hello_db") {
		t.Fatalf("expected SQLite read-only viewer with table and row data, texts=%v", tt.Texts())
	}

	// 6. Binary .exe opens Hex Inspector with magic identification and on-demand SHA-256
	mod.openWorkspaceFile(binPath)
	tt.Frame()
	if !tt.HasText("Windows PE Executable (MZ)") || !tt.HasText("00000000") {
		t.Fatalf("expected Binary Hex Inspector with PE magic and offset, texts=%v", tt.Texts())
	}
	if err := tt.Click(i18n.T("t_codews_preview_hex_sha256")); err != nil {
		t.Fatalf("click Compute SHA-256 failed: %v", err)
	}
	tt.Frame()
	if mod.activeCodeTab().HexSHA256 == "" {
		t.Fatal("expected on-demand SHA-256 digest computed after click")
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads across file previews: %v", untracked)
	}
}

func TestSplitSaveTargetSecondaryPreviewStripReturnAndImageAspectRatio(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	// 1. Review #19: Uniform aspect-ratio preservation for wide 8000x2000 images at 100%, 200%, and viewport-aware Fit.
	w100, h100, sc100 := computeImageDisplayDims(8000, 2000, 1200, 800, 1.0, false, false)
	if w100 != 8000 || h100 != 2000 || sc100 != 1.0 {
		t.Fatalf("expected 8000x2000 @ 100%% to stay 8000x2000 (4:1), got %.1fx%.1f (scale=%.3f)", w100, h100, sc100)
	}
	w200, h200, sc200 := computeImageDisplayDims(8000, 2000, 1200, 800, 2.0, false, false)
	if math.Abs(float64(w200/h200)-4.0) > 1e-3 || math.Abs(float64(w200/8000-sc200)) > 1e-4 {
		t.Fatalf("expected 8000x2000 @ 200%% uniform clamp to preserve 4:1 ratio and truthful scale, got %.1fx%.1f scale=%.4f", w200, h200, sc200)
	}
	wFit, hFit, _ := computeImageDisplayDims(8000, 2000, 1200, 800, 1.0, true, false)
	if wFit <= 460 || math.Abs(float64(wFit/hFit)-4.0) > 1e-3 {
		t.Fatalf("expected viewport-aware Fit on 1200x800 to exceed old 460px cap and keep 4:1 ratio, got %.1fx%.1f", wFit, hFit)
	}

	dir := t.TempDir()
	fileA := filepath.Join(dir, "alpha.go")
	fileB := filepath.Join(dir, "beta.go")
	_ = os.WriteFile(fileA, []byte("package a\n"), 0644)
	_ = os.WriteFile(fileB, []byte("package b\n"), 0644)

	icoPath := filepath.Join(dir, "multi.ico")
	_ = os.WriteFile(icoPath, buildSmallICOBytes(t), 0644)

	ttfPath := filepath.Join(dir, "GoRegular.ttf")
	_ = os.WriteFile(ttfPath, goregular.TTF, 0644)

	bigBinPath := filepath.Join(dir, "giant.wasm")
	bigBin := make([]byte, (4<<20)+2048)
	copy(bigBin, []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00})
	_ = os.WriteFile(bigBinPath, bigBin, 0644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f-reg", Name: "reg_proj", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f-reg"
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly

	// Review #3 UI guard: oversized PNG header must NOT slip into ui.DecodeImage fallback.
	var bomb bytes.Buffer
	bomb.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var ihdr bytes.Buffer
	_ = binary.Write(&ihdr, binary.BigEndian, uint32(18000))
	_ = binary.Write(&ihdr, binary.BigEndian, uint32(18000))
	ihdr.Write([]byte{8, 6, 0, 0, 0})
	_ = binary.Write(&bomb, binary.BigEndian, uint32(ihdr.Len()))
	chunk := append([]byte("IHDR"), ihdr.Bytes()...)
	bomb.Write(chunk)
	_ = binary.Write(&bomb, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	bombTab := &codeEditorTab{Path: filepath.Join(dir, "bomb.png"), Name: "bomb.png"}
	applyRasterImageBytes(bombTab, bomb.Bytes(), int64(bomb.Len()), time.Now())
	if bombTab.ImageSource != nil || !strings.Contains(bombTab.LoadErr, "exceed") {
		t.Fatalf("expected oversized image rejected before ui.DecodeImage, got src=%v err=%q", bombTab.ImageSource, bombTab.LoadErr)
	}

	mod.openWorkspaceFile(fileA)
	mod.OpenFileInSecondarySplit(fileB)

	tabA := mod.findWorkspaceCodeTab(fileA)
	tabB := mod.findWorkspaceCodeTab(fileB)
	if tabA == nil || tabB == nil {
		t.Fatal("expected both alpha.go and beta.go tabs open")
	}
	// Modify A, also modify B in memory, then focus secondary pane B (FocusedSplitPane = 1).
	tabA.EditBuf.Edit(editor.Edit{Start: 0, End: len(tabA.EditBuf.String()), Text: "package a // modified A\n"})
	tabB.EditBuf.Edit(editor.Edit{Start: 0, End: len(tabB.EditBuf.String()), Text: "package b // unsaved B\n"})
	// Keep B clean on disk by resetting B's buffer back, or leave B modified too to detect wrong-file overwrite!
	mod.codeWS.FocusedSplitPane = 1
	mod.editorRev.Bump()

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 780, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	// 2. Review #2: Clicking A's breadcrumb Save button (left half of split) MUST save A, NOT B!
	var leftSaveBtn *ui.Rect
	saveLabel := i18n.T("t_codews_btn_save_file")
	for _, acc := range tt.AccessAll() {
		if acc.Name == saveLabel && acc.Bounds.X < 600 {
			r := acc.Bounds
			leftSaveBtn = &r
			break
		}
	}
	if leftSaveBtn == nil {
		t.Fatalf("missing primary breadcrumb save button in split mode, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: leftSaveBtn.X + leftSaveBtn.W/2, Y: leftSaveBtn.Y + leftSaveBtn.H/2})
	tt.Frame()

	diskA, _ := os.ReadFile(fileA)
	diskB, _ := os.ReadFile(fileB)
	if string(diskA) != "package a // modified A\n" {
		t.Fatalf("expected clicking A's breadcrumb Save to write A, got diskA=%q", string(diskA))
	}
	if string(diskB) != "package b\n" {
		t.Fatalf("clicking A's breadcrumb Save wrongly overwrote secondary file B: diskB=%q", string(diskB))
	}

	// 3. Review #12: Secondary split pane preview reactivity (open multi.ico in secondary split, switch frame & zoom).
	mod.OpenFileInSecondarySplit(icoPath)
	tt.Frame()
	if !tt.HasText("16×16 PNG") {
		t.Fatalf("expected multi.ico rendered in secondary split pane, texts=%v", tt.Texts())
	}
	icoTab := mod.findWorkspaceCodeTab(icoPath)
	if err := tt.Click("16×16 PNG"); err != nil {
		t.Fatalf("click 16x16 frame in secondary split failed: %v", err)
	}
	tt.Frame()
	if icoTab.ImageSelectedFrame != 1 || !tt.HasText("16 × 16 px") {
		t.Fatalf("expected secondary split pane to refresh to 16x16 frame, selected=%d texts=%v", icoTab.ImageSelectedFrame, tt.Texts())
	}

	// 4. Review #11 UI & #20 UI: >4 MiB .wasm opens in Hex Inspector; .ttf renders per-tab font specimens and frees cache on close.
	mod.SetSplitEditorMode("")
	mod.openWorkspaceFile(bigBinPath)
	tt.Frame()
	if !tt.HasText("WebAssembly Module (WASM)") || tt.HasText(i18n.T("t_codews_btn_preview_head")) {
		t.Fatalf("expected >4MiB .wasm to open in Hex Inspector instead of TooLarge screen, texts=%v", tt.Texts())
	}

	mod.openWorkspaceFile(ttfPath)
	tt.Frame()
	ttfTab := mod.findWorkspaceCodeTab(ttfPath)
	if ttfTab == nil || len(ttfTab.FontSpecimenCache) == 0 {
		t.Fatal("expected TTF preview to populate per-tab rasterized FontSpecimenCache")
	}
	mod.closeCodeTabForce(ttfPath)
	if len(ttfTab.FontSpecimenCache) != 0 {
		t.Fatal("expected closing TTF tab to release FontSpecimenCache immediately")
	}

	// 5. Review #21: LayoutDock BottomMaximized cleared on Code click; LayoutStrip sets StripScrollIntoKey="code" on persistent tab click.
	mod.codeWS.Data.LayoutMode = codews.LayoutDock
	mod.codeWS.Data.Dock.BottomCollapsed = false
	mod.codeWS.Data.Dock.BottomMaximized = true
	mod.codeWS.Data.Dock.TopMode = "code"
	mod.dockRev.Bump()
	tt.Frame()
	if err := tt.Click(i18n.T("t_codews_dock_top_code_short")); err != nil {
		t.Fatalf("click top Code toggle while BottomMaximized failed: %v", err)
	}
	tt.Frame()
	if mod.codeWS.Data.Dock.BottomMaximized {
		t.Fatal("expected clicking Code toggle to clear BottomMaximized")
	}

	makeStripSess := func(id string) *embeddedTermSession {
		p := &embeddedTermPane{ID: id + "_p", Running: true}
		return &embeddedTermSession{
			ID: id, CustomTitle: id, OriginFolderID: "f-reg", OriginFolderPath: dir,
			Root: termkit.NewLeaf(p.ID), Panes: map[string]*embeddedTermPane{p.ID: p}, ActivePaneID: p.ID,
		}
	}
	mod.codeWS.Data.ShowAllTerminals = true
	mod.term.Sessions = []*embeddedTermSession{makeStripSess("win-t1"), makeStripSess("win-t2"), makeStripSess("win-t3")}
	mod.codeWS.Data.LayoutMode = codews.LayoutStrip
	mod.dockRev.Bump()
	tt.Frame()

	// Scroll horizontal strip far right so the code column is scrolled offscreen (X < 0),
	// then click alpha.go on the persistent tab bar and verify it scrolls back into view!
	// Click win-t3 chip to scroll code card offscreen, then click alpha.go on persistent tab bar!
	if err := tt.Click("win-t3"); err != nil {
		t.Fatalf("click strip-nav-win-t3 failed: %v", err)
	}
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if mod.codeWS.StripFocusKey != "win-t3" {
		t.Fatalf("expected StripFocusKey=win-t3, got %q", mod.codeWS.StripFocusKey)
	}
	if err := tt.Click("alpha.go"); err != nil {
		t.Fatalf("click alpha.go on persistent tab bar in LayoutStrip failed: %v", err)
	}
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if mod.codeWS.StripFocusKey != "code" || mod.codeWS.StripScrollIntoKey != "" {
		t.Fatalf("expected clicking persistent tab in LayoutStrip to focus & scroll code column into view, focus=%q scroll=%q",
			mod.codeWS.StripFocusKey, mod.codeWS.StripScrollIntoKey)
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", untracked)
	}
}

func TestSQLiteErrorArchiveDuplicateEntryAndAsyncSVGCSVUI(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()

	// 1. SQLite DB whose initial view fails at query time (Review #15 UI).
	dbPath := filepath.Join(dir, "broken.sqlite")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`CREATE VIEW a_broken AS SELECT * FROM missing_tbl;`)
	_ = db.Close()

	// 2. ZIP archive with duplicate normalized paths (./dup.txt vs dup.txt) (Review #17 UI).
	zipPath := filepath.Join(dir, "dups_ui.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w0, _ := zw.CreateHeader(&zip.FileHeader{Name: "./dup.txt", Method: zip.Store})
	_, _ = w0.Write([]byte("FIRST_PAYLOAD"))
	w1, _ := zw.CreateHeader(&zip.FileHeader{Name: "dup.txt", Method: zip.Store})
	_, _ = w1.Write([]byte("SECOND_PAYLOAD"))
	_ = zw.Close()
	_ = zf.Close()

	// 3. SVG & CSV for async desktop mode test (Review #18 UI).
	svgPath := filepath.Join(dir, "async.svg")
	_ = os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" fill="#2563EB"/></svg>`), 0644)
	csvPath := filepath.Join(dir, "async.csv")
	_ = os.WriteFile(csvPath, []byte("id,label\n1,needle_alpha\n2,other_beta\n"), 0644)

	mod, h := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f-async", Name: "async_proj", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f-async"
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1200, 760, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)

	// Verify #15: broken initial SQLite view renders explicit error text instead of empty table.
	mod.openWorkspaceFile(dbPath)
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "missing_tbl") {
		t.Fatalf("expected SQLite query error mentioning missing_tbl, texts=%v", tt.Texts())
	}

	// Verify #17: truncated archive badge + clicking 2nd duplicate entry displays SECOND_PAYLOAD.
	mod.openWorkspaceFile(zipPath)
	zipTab := mod.findWorkspaceCodeTab(zipPath)
	zipTab.ArchiveData.Truncated = true
	mod.editorRev.Bump()
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), i18n.T("t_codews_preview_archive_truncated")) {
		t.Fatalf("expected archive Truncated warning badge, texts=%v", tt.Texts())
	}
	var dupRects []ui.Rect
	for _, acc := range tt.AccessAll() {
		if acc.Name == "dup.txt" && (len(dupRects) == 0 || acc.Bounds.Y > dupRects[len(dupRects)-1].Y+12) {
			dupRects = append(dupRects, acc.Bounds)
		}
	}
	if len(dupRects) < 2 {
		t.Fatalf("expected 2 distinct list rows for duplicate archive paths, got %d", len(dupRects))
	}
	secondRow := dupRects[1]
	tt.ClickAt(ui.Point{X: secondRow.X + secondRow.W/2, Y: secondRow.Y + secondRow.H/2})
	tt.Frame()
	if !tt.HasText("SECOND_PAYLOAD") || tt.HasText("FIRST_PAYLOAD") {
		t.Fatalf("clicking 2nd duplicate archive row previewed wrong content: texts=%v", tt.Texts())
	}

	// Verify #18: async desktop SVG live edit & CSV filter run off-thread via uiUpdateHook without blocking Render.
	uiCh := make(chan func(), 64)
	h.allowDesktop = true
	mod.uiUpdateHook = func(fn func()) { uiCh <- fn }
	drainAsync := func(wait time.Duration) {
		deadline := time.Now().Add(wait)
		for time.Now().Before(deadline) {
			select {
			case fn := <-uiCh:
				fn()
				tt.Frame()
			case <-time.After(15 * time.Millisecond):
			}
		}
	}

	mod.openWorkspaceFile(svgPath)
	drainAsync(250 * time.Millisecond)
	if !tt.HasText("32 × 32 px") {
		t.Fatalf("expected async pre-parsed SVG 32x32 on open, texts=%v", tt.Texts())
	}
	svgTab := mod.findWorkspaceCodeTab(svgPath)
	svgTab.EditBuf.Edit(editor.Edit{
		Start: 0,
		End:   len(svgTab.EditBuf.String()),
		Text:  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 48"><circle cx="24" cy="24" r="12" fill="#10B981"/></svg>`,
	})
	mod.scheduleSVGPreviewParse(svgTab)
	drainAsync(260 * time.Millisecond)
	if !tt.HasText("64 × 48 px") {
		t.Fatalf("expected debounced async SVG re-parse to update dimensions to 64x48, texts=%v", tt.Texts())
	}

	mod.openWorkspaceFile(csvPath)
	drainAsync(250 * time.Millisecond)
	if !tt.HasText("needle_alpha") || !tt.HasText("other_beta") {
		t.Fatalf("expected async pre-parsed CSV rows on open, texts=%v", tt.Texts())
	}
	csvTab := mod.findWorkspaceCodeTab(csvPath)
	csvTab.TableFilter = "needle"
	mod.ensureOrScheduleCSVPreview(csvTab, true)
	drainAsync(260 * time.Millisecond)
	if !tt.HasText("needle_alpha") || tt.HasText("other_beta") {
		t.Fatalf("expected debounced async CSV filter to keep only needle_alpha, texts=%v", tt.Texts())
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", untracked)
	}
}

func TestClosedTabRejectsQueuedPreviewTimers(t *testing.T) {
	mod, h := newTestCodeWSModule(t, false)
	h.allowDesktop = true
	updates := make(chan func(), 4)
	mod.uiUpdateHook = func(fn func()) { updates <- fn }
	for _, name := range []string{"draft.csv", "logo.svg"} {
		tab := &codeEditorTab{Path: name, EditBuf: editor.NewBuffer("test")}
		if tab.isSVGFile() {
			mod.scheduleSVGPreviewParse(tab)
		} else {
			mod.ensureOrScheduleCSVPreview(tab, true)
		}
		select {
		case fn := <-updates:
			tab.releasePreviewResources()
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("missing timer callback for %s", name)
		}
		if tab.TableLoading || tab.previewRunners != nil && (tab.previewRunners.csv.Running() || tab.previewRunners.svg.Running()) {
			t.Fatalf("timer started a worker after closing %s", name)
		}
	}
}

func TestSVGSplitPreviewChangesLeaveEditorMounted(t *testing.T) {
	tab := &codeEditorTab{Path: "logo.svg", EditBuf: editor.NewBuffer("<svg/>"), SVGViewMode: "split"}
	before := buildCodeEditorBodyKey(tab)
	tab.svgRenderRev++
	tab.cachedSVGErr = "invalid SVG"
	tab.ImageZoom, tab.ImageFitMode, tab.ImageBgMode = 2, true, "dark"
	if before != buildCodeEditorBodyKey(tab) {
		t.Fatal("preview state remounted the source editor")
	}
	w, h, scale := computeImageDisplayDims(16000, 2, 640, 480, 1, true, false)
	if w > 564.01 || h <= 0 || math.Abs(float64(w/h-8000)) > 0.01 || stepImageZoom(scale, 16000, 2, false) >= scale {
		t.Fatalf("ultra-wide fit/zoom mismatch: %g x %g @ %g", w, h, scale)
	}
}

func TestRound2PreviewUIInteractionsAsyncCancelSVGSplitFontAndZoomOut(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	dir := t.TempDir()

	// 1. 3-frame ICO for active-frame-only texture retention (#3 UI).
	icoPath := filepath.Join(dir, "multi.ico")
	if err := os.WriteFile(icoPath, buildSmallICOBytes(t), 0644); err != nil {
		t.Fatal(err)
	}

	// 2. Wide 16000x4000 PNG header/image -> let's write a valid 16000x16 solid PNG (under 64MP, wide enough that Fit in 900px viewport is ~5% or 16000x64 in 640px viewport is ~3.5%) (#15 UI).
	widePNGPath := filepath.Join(dir, "ultrawide.png")
	{
		img := image.NewNRGBA(image.Rect(0, 0, 16000, 32))
		var b bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(widePNGPath, b.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// 3. >4 MiB UTF-16LE log file (#7 UI).
	utf16LogPath := filepath.Join(dir, "huge_utf16.log")
	{
		u16Line, err := codews.EncodeTextWithEncoding("UTF16_HEAD_MARKER_LINE 12345\r\n", codews.EncodingUTF16LE)
		if err != nil {
			t.Fatal(err)
		}
		body := u16Line[2:]
		var buf bytes.Buffer
		buf.Write([]byte{0xFF, 0xFE})
		buf.Write(bytes.Repeat(body, ((4<<20)/len(body))+32))
		if err := os.WriteFile(utf16LogPath, buf.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// 4. Archive rewritten on disk after open (#10 UI).
	swapZipPath := filepath.Join(dir, "swap.zip")
	writeSwapZip := func(firstPath, firstBody, secondPath, secondBody string) {
		f, err := os.Create(swapZipPath)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		w0, _ := zw.Create(firstPath)
		_, _ = w0.Write([]byte(firstBody))
		w1, _ := zw.Create(secondPath)
		_, _ = w1.Write([]byte(secondBody))
		_ = zw.Close()
		_ = f.Close()
	}
	writeSwapZip("a.txt", "CONTENT_A_ORIG", "b.txt", "CONTENT_B_ORIG")

	// 5. SQLite with GENERATED ALWAYS AS columns (#12 UI) & corrupt SQLite with valid 16B magic (#11 UI).
	genDBPath := filepath.Join(dir, "gen.sqlite")
	{
		db, err := sql.Open("sqlite3", genDBPath)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`
			CREATE TABLE orders (
				id INTEGER PRIMARY KEY,
				unit_price INTEGER,
				count INTEGER,
				line_total INTEGER GENERATED ALWAYS AS (unit_price * count) VIRTUAL
			);
			INSERT INTO orders (id, unit_price, count) VALUES (1, 25, 4);
		`)
		_ = db.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	corruptDBPath := filepath.Join(dir, "corrupt.sqlite")
	{
		bad := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0xDE, 0xAD, 0xBE, 0xEF}, 512)...)
		if err := os.WriteFile(corruptDBPath, bad, 0644); err != nil {
			t.Fatal(err)
		}
	}

	// 6. Real GoRegular TTF + corrupt-outline TTF (#14 UI) & SVG split file (#13 UI).
	realTTFPath := filepath.Join(dir, "GoRegular.ttf")
	if err := os.WriteFile(realTTFPath, goregular.TTF, 0644); err != nil {
		t.Fatal(err)
	}
	corruptTTFPath := filepath.Join(dir, "broken_outline.ttf")
	if err := os.WriteFile(corruptTTFPath, append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte{0x7F}, 128)...), 0644); err != nil {
		t.Fatal(err)
	}
	svgSplitPath := filepath.Join(dir, "live_split.svg")
	if err := os.WriteFile(svgSplitPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 20"><rect width="40" height="20" fill="#3B82F6"/></svg>`), 0644); err != nil {
		t.Fatal(err)
	}

	mod, h := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f-r2", Name: "r2_proj", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f-r2"
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly

	uiCh := make(chan func(), 128)
	h.allowDesktop = true
	mod.uiUpdateHook = func(fn func()) { uiCh <- fn }

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 640, 560, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)

	drainAsync := func(wait time.Duration) {
		deadline := time.Now().Add(wait)
		for time.Now().Before(deadline) {
			select {
			case fn := <-uiCh:
				fn()
				tt.Frame()
			case <-time.After(12 * time.Millisecond):
			}
		}
	}

	// Verify #3 UI: switching ICO frame retains only active frame ImageSource.
	mod.openWorkspaceFile(icoPath)
	drainAsync(180 * time.Millisecond)
	icoTab := mod.findWorkspaceCodeTab(icoPath)
	if icoTab == nil || len(icoTab.ImageFrames) < 2 {
		t.Fatalf("expected multi-frame ICO loaded, got %+v", icoTab)
	}
	for _, acc := range tt.AccessAll() {
		if strings.Contains(acc.Name, "16×16") {
			tt.ClickAt(ui.Point{X: acc.Bounds.X + acc.Bounds.W/2, Y: acc.Bounds.Y + acc.Bounds.H/2})
			break
		}
	}
	tt.Frame()
	if icoTab.ImageSelectedFrame != 1 || icoTab.ImageDecodedFrame != 1 || icoTab.ImageSource == nil {
		t.Fatalf("expected active ICO frame=1 decoded exclusively, sel=%d dec=%d", icoTab.ImageSelectedFrame, icoTab.ImageDecodedFrame)
	}

	// Verify #15 UI: clicking "-" (Zoom Out) on ultrawide 16000x32 fitted image (<4% scale) strictly decreases scale (never jumps UP to 5%!)
	// and extreme aspect ratio 16000x2 preserves exact 8000:1 W:H ratio.
	mod.openWorkspaceFile(widePNGPath)
	drainAsync(220 * time.Millisecond)
	wideTab := mod.findWorkspaceCodeTab(widePNGPath)
	if wideTab == nil || !wideTab.ImageFitMode {
		t.Fatalf("expected ultrawide PNG in Fit mode, got %+v", wideTab)
	}
	_, _, fitScale := computeImageDisplayDims(16000, 32, 640, 500, 1.0, true, false)
	if fitScale >= 0.05 {
		t.Fatalf("expected Fit scale < 5%% for 16000px image in 640px viewport, got %v", fitScale)
	}
	if err := tt.Click("-"); err != nil {
		t.Fatalf("click image Zoom Out (-) button failed: %v", err)
	}
	tt.Frame()
	if wideTab.ImageFitMode || wideTab.ImageZoom >= fitScale {
		t.Fatalf("clicking Zoom Out (-) zoomed IN instead of OUT: fitScale=%v newZoom=%v", fitScale, wideTab.ImageZoom)
	}
	ew, eh, _ := computeImageDisplayDims(16000, 2, 640, 500, 0.05, false, false)
	if math.Abs(float64(ew/eh)-8000.0) > 1e-2 {
		t.Fatalf("extreme aspect ratio 16000x2 distorted: got %vx%v (ratio=%v, want 8000)", ew, eh, ew/eh)
	}

	// Verify #7 UI: >4 MiB UTF-16LE log opens TooLarge text screen (NOT Hex) and clicking Preview Head renders decoded UTF-16LE text.
	mod.openWorkspaceFile(utf16LogPath)
	drainAsync(220 * time.Millisecond)
	u16Tab := mod.findWorkspaceCodeTab(utf16LogPath)
	if u16Tab == nil || !u16Tab.TooLarge || u16Tab.IsBinary {
		t.Fatalf("expected >4MiB UTF-16LE log to open TooLarge text screen, got %+v", u16Tab)
	}
	if err := tt.Click(i18n.T("t_codews_btn_preview_head")); err != nil {
		t.Fatalf("click Preview Head on >4MiB UTF-16LE log failed: %v", err)
	}
	drainAsync(250 * time.Millisecond)
	if u16Tab.EditBuf == nil || !strings.Contains(u16Tab.EditBuf.String(), "UTF16_HEAD_MARKER_LINE") {
		t.Fatalf("expected UTF-16LE head slice decoded into editor buffer")
	}

	// Verify #10 UI: archive modified on disk after directory snapshot loaded never shows swapped entry's content.
	mod.openWorkspaceFile(swapZipPath)
	drainAsync(180 * time.Millisecond)
	// Rewrite swap.zip on disk with swapped order + different size so b.txt is now at index 0!
	writeSwapZip("b.txt", "SWAPPED_WRONG_B_PAYLOAD_12345", "a.txt", "NEW_A_PAYLOAD")
	if err := tt.Click("a.txt"); err != nil {
		t.Fatalf("click a.txt in archive list failed: %v", err)
	}
	drainAsync(200 * time.Millisecond)
	if tt.HasText("SWAPPED_WRONG_B_PAYLOAD_12345") {
		t.Fatal("archive preview displayed wrong swapped file content after archive changed on disk")
	}
	swapTab := mod.findWorkspaceCodeTab(swapZipPath)
	if swapTab == nil || !strings.Contains(swapTab.ArchiveEntryErr, "modified on disk") {
		t.Fatalf("expected ErrArchiveModifiedOnDisk surfaced in UI, got %q", swapTab.ArchiveEntryErr)
	}

	// Verify #11 & #12 UI: SQLite generated column visible in UI + corrupt SQLite surfaces explicit error instead of silent Hex dump.
	mod.openWorkspaceFile(genDBPath)
	drainAsync(220 * time.Millisecond)
	joinedGen := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joinedGen, "line_total") || !strings.Contains(joinedGen, "100") {
		t.Fatalf("expected SQLite GENERATED ALWAYS AS column line_total=100 visible in UI, texts=%v", tt.Texts())
	}

	mod.openWorkspaceFile(corruptDBPath)
	drainAsync(220 * time.Millisecond)
	corruptTab := mod.findWorkspaceCodeTab(corruptDBPath)
	if corruptTab == nil || corruptTab.LoadErr == "" || corruptTab.IsBinary {
		t.Fatalf("expected corrupt SQLite file to surface explicit LoadErr (not silent Hex fallback), got %+v", corruptTab)
	}

	// Verify #13 UI: SVG live split edit preserves dragged InnerSplitPct and updates preview off-thread without rebuilding outer split.
	mod.openWorkspaceFile(svgSplitPath)
	drainAsync(200 * time.Millisecond)
	svgTab := mod.findWorkspaceCodeTab(svgSplitPath)
	if svgTab == nil || !svgTab.isSVGSplitActive() {
		t.Fatalf("expected SVG tab in split mode, got %+v", svgTab)
	}
	svgTab.InnerSplitPct = 68
	tt.Frame()
	svgTab.EditBuf.Edit(editor.Edit{
		Start: 0,
		End:   svgTab.EditBuf.Len(),
		Text:  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 88 44"><rect width="88" height="44" fill="#10B981"/></svg>`,
	})
	tt.Frame()
	drainAsync(260 * time.Millisecond)
	if svgTab.InnerSplitPct != 68 {
		t.Fatalf("SVG live split edit reset dragged InnerSplitPct from 68 to %v", svgTab.InnerSplitPct)
	}
	if !tt.HasText("88 × 44 px") {
		t.Fatalf("expected async SVG split preview updated to 88x44, texts=%v", tt.Texts())
	}

	// Verify #14 UI: Real TTF pre-rasterizes specimens off-thread, preset click updates specimens asynchronously,
	// and corrupt TTF surfaces real error (NEVER WOFF2 warning).
	mod.openWorkspaceFile(realTTFPath)
	drainAsync(280 * time.Millisecond)
	fontTab := mod.findWorkspaceCodeTab(realTTFPath)
	if fontTab == nil || !fontTab.IsFont || len(fontTab.FontSpecimenCache) < 8 {
		t.Fatalf("expected background pre-rasterized font specimens (>=8), got %+v", fontTab)
	}
	prevFontRev := fontTab.FontRenderRev
	if err := tt.Click(i18n.T("t_codews_preview_font_preset_code")); err != nil {
		t.Fatalf("click font code preset button failed: %v", err)
	}
	drainAsync(250 * time.Millisecond)
	if fontTab.FontRenderRev <= prevFontRev {
		t.Fatalf("expected async font specimen render on preset click (%d -> %d)", prevFontRev, fontTab.FontRenderRev)
	}

	mod.openWorkspaceFile(corruptTTFPath)
	drainAsync(200 * time.Millisecond)
	badFontTab := mod.findWorkspaceCodeTab(corruptTTFPath)
	if badFontTab == nil || badFontTab.LoadErr == "" || tt.HasText(i18n.T("t_codews_preview_font_woff2_note")) {
		t.Fatalf("expected corrupt TTF to show real font error (not WOFF2 warning), tab=%+v texts=%v", badFontTab, tt.Texts())
	}

	// Verify #9 UI: single-click preview tab replacement, closeCodeTabsToRight, and closeSavedCodeTabs cancel runners & release caches.
	mod.closeAllCodeTabsForce()
	tt.Frame()
	mod.openWorkspaceFilePreview(realTTFPath)
	drainAsync(250 * time.Millisecond)
	previewFontTab := mod.findWorkspaceCodeTab(realTTFPath)
	if previewFontTab == nil || !previewFontTab.Preview || len(previewFontTab.FontSpecimenCache) == 0 {
		t.Fatalf("expected single-click preview tab with cached font specimens, got %+v", previewFontTab)
	}
	// Replace single-click preview tab by single-clicking another file!
	mod.openWorkspaceFilePreview(genDBPath)
	drainAsync(200 * time.Millisecond)
	if previewFontTab.FontSpecimenCache != nil || (previewFontTab.previewRunners != nil && previewFontTab.previewRunners.load.Running()) {
		t.Fatal("replacing single-click preview tab failed to call releasePreviewResources() on evicted tab")
	}

	// Open two more tabs and verify closeCodeTabsToRight & closeSavedCodeTabs also release preview resources.
	mod.PromotePreviewCodeTab(genDBPath)
	mod.openWorkspaceFile(realTTFPath)
	mod.openWorkspaceFile(icoPath)
	drainAsync(250 * time.Millisecond)
	ttfTab2 := mod.findWorkspaceCodeTab(realTTFPath)
	icoTab2 := mod.findWorkspaceCodeTab(icoPath)
	mod.closeCodeTabsToRight(genDBPath)
	if ttfTab2.FontSpecimenCache != nil || icoTab2.ImageSource != nil {
		t.Fatal("closeCodeTabsToRight failed to release preview resources on closed right-hand tabs")
	}
	mod.openWorkspaceFile(realTTFPath)
	drainAsync(250 * time.Millisecond)
	ttfTab3 := mod.findWorkspaceCodeTab(realTTFPath)
	mod.closeSavedCodeTabs()
	if ttfTab3.FontSpecimenCache != nil {
		t.Fatal("closeSavedCodeTabs failed to release preview resources on closed saved tabs")
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", untracked)
	}
}
