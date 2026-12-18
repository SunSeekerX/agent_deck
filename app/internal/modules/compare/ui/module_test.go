package ui

import (
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type stubCompareHost struct {
	demo     bool
	dataDir  string
	services *host.ServiceStore
	events   *uistore.EventBus
	overlays *host.OverlayStack
	toasts   []host.ToastSpec
	navs     []host.ModuleID
}

func newStubCompareHost(t *testing.T, demo bool) *stubCompareHost {
	return &stubCompareHost{
		demo:     demo,
		dataDir:  t.TempDir(),
		services: host.NewServiceStore(),
		events:   uistore.NewEventBus(),
		overlays: &host.OverlayStack{},
	}
}

func (h *stubCompareHost) ActiveModule() host.ModuleID      { return host.ModuleCompare }
func (h *stubCompareHost) Navigate(id host.ModuleID, _ any) { h.navs = append(h.navs, id) }
func (h *stubCompareHost) SetSidebarMode(string)            {}
func (h *stubCompareHost) Confirm(spec host.ConfirmSpec) {
	if spec.OnConfirm != nil {
		spec.OnConfirm()
	}
}
func (h *stubCompareHost) OpenFileLock(host.FileLockSpec)                      {}
func (h *stubCompareHost) Toast(spec host.ToastSpec)                           { h.toasts = append(h.toasts, spec) }
func (h *stubCompareHost) Notify(host.NotificationSpec)                        {}
func (h *stubCompareHost) TrackFeature(string, string, string, map[string]any) {}
func (h *stubCompareHost) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *stubCompareHost) Config() appcfg.Config               { return appcfg.DefaultConfig() }
func (h *stubCompareHost) UpdateConfig(func(*appcfg.Config))   {}
func (h *stubCompareHost) SaveConfigAsync()                    {}
func (h *stubCompareHost) Layout() appcfg.DataLayout           { return appcfg.DataLayout{Root: h.dataDir} }
func (h *stubCompareHost) DataDir() string                     { return h.dataDir }
func (h *stubCompareHost) SnapDir() string                     { return h.dataDir }
func (h *stubCompareHost) ConfigPath() string                  { return "" }
func (h *stubCompareHost) Hub() *storage.Hub                   { return nil }
func (h *stubCompareHost) Writable() bool                      { return true }
func (h *stubCompareHost) IsDemo() bool                        { return h.demo }
func (h *stubCompareHost) IsDev() bool                         { return false }
func (h *stubCompareHost) DisableDesktop() bool                { return true }
func (h *stubCompareHost) IsRTL() bool                         { return false }
func (h *stubCompareHost) IsCJK() bool                         { return i18n.IsCJK(i18n.Active()) }
func (h *stubCompareHost) EffectiveLocale() string             { return i18n.Active() }
func (h *stubCompareHost) StartedAt() time.Time                { return time.Now() }
func (h *stubCompareHost) Query() string                       { return "" }
func (h *stubCompareHost) SetQuery(string)                     {}
func (h *stubCompareHost) Window() *mygo.Window                { return nil }
func (h *stubCompareHost) Overlays() *host.OverlayStack        { return h.overlays }
func (h *stubCompareHost) Events() *uistore.EventBus           { return h.events }
func (h *stubCompareHost) Services() *host.ServiceStore        { return h.services }
func (h *stubCompareHost) SaveQueues() *host.SaveCoordinator   { return nil }
func (h *stubCompareHost) Terminal() host.TerminalPort         { return nil }
func (h *stubCompareHost) Editor() host.EditorPort             { return nil }
func (h *stubCompareHost) CopyToClipboard(string)              {}
func (h *stubCompareHost) Environments() []envscan.Environment { return nil }
func (h *stubCompareHost) RefreshAll()                         {}
func (h *stubCompareHost) RecordChange(appcfg.ChangeRecord)    {}
func (h *stubCompareHost) RefreshChangeLogs()                  {}
func (h *stubCompareHost) ShowAndFocus()                       {}
func (h *stubCompareHost) RequestQuitForRelaunch()             {}

func TestCompareStudioHeadlessRenderAllSessionsAndModals(t *testing.T) {
	ui.TakeTurn(t)
	i18n.SetActive("zh-Hans")
	h := newStubCompareHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	mod.RegisterOverlays(h.overlays)
	defer func() { _ = mod.Shutdown(nil) }()

	// Verify ComparePort service registration
	port, ok := host.LookupService[host.ComparePort](h.services)
	if !ok || port == nil {
		t.Fatalf("expected ComparePort registered in host services")
	}
	port.SetPendingLeft(`D:\tmp\a.txt`, "")
	lp, _ := port.PendingLeft()
	if lp != `D:\tmp\a.txt` {
		t.Fatalf("expected pending left D:\\tmp\\a.txt, got %q", lp)
	}

	p := uikit.PaletteForOptions("obsidian", true, 100)
	tt := ui.NewTester(func() {
		mod.Render(p)
		mod.renderCompareModal(p)
	}, 1280, 800)
	t.Cleanup(tt.Close)
	tt.Frame()

	// Exercise Home view + every concrete session type + modals without panics or untracked signal reads.
	st := mod.ensureState()
	st.ShowHome = true
	mod.shellRev.Bump()
	tt.Frame()

	for _, kind := range compare.AllSessionKinds() {
		tab := mod.openNewTab(kind, "", "", "", "")
		switch kind {
		case compare.SessionText:
			tab.LeftText = "a\nb\n"
			tab.RightText = "a\nc\n"
			tab.recomputeTextDiff()
		case compare.SessionTextMerge:
			tab.BaseText = "x\n"
			tab.LeftText = "x1\n"
			tab.RightText = "x2\n"
			tab.TextMerge = compare.MergeText3Way(tab.LeftText, tab.BaseText, tab.RightText, tab.TextRules)
			tab.OutputText = tab.TextMerge.BuildOutput()
		case compare.SessionTable:
			dsL, _ := compare.LoadTableDataset("l.csv", []byte("ID,Val\n1,10\n"), tab.TableRules, "")
			dsR, _ := compare.LoadTableDataset("r.csv", []byte("ID,Val\n1,12\n"), tab.TableRules, "")
			tab.LeftTable, tab.RightTable = dsL, dsR
			tab.TableResult = compare.CompareTables(dsL, dsR, tab.TableRules)
		case compare.SessionHex:
			tab.LeftBytes = []byte{0x01, 0x02, 0x03, 0x04}
			tab.RightBytes = []byte{0x01, 0xFF, 0x03, 0x04}
			tab.HexResult = compare.CompareHex(tab.LeftBytes, tab.RightBytes, tab.HexRules)
		case compare.SessionPicture:
			imgL, imgR := buildDemoPictures()
			tab.LeftImgRaw, tab.RightImgRaw = imgL, imgR
			tab.recomputePictureDiff()
		case compare.SessionMP3:
			tab.StructuredResult = compare.CompareAudioMeta("a.mp3", "b.mp3", compare.AudioMeta{Title: "A"}, compare.AudioMeta{Title: "B"})
		case compare.SessionVersion:
			tab.StructuredResult = compare.CompareBinaryVersions("a.exe", "b.exe", compare.BinaryVersionInfo{FileVersion: "1.0"}, compare.BinaryVersionInfo{FileVersion: "2.0"})
		case compare.SessionRegistry:
			tab.StructuredResult = compare.CompareRegistry(
				compare.ParseRegFileBytes("l.reg", []byte("[HKCU\\Demo]\n\"k\"=\"1\"\n")),
				compare.ParseRegFileBytes("r.reg", []byte("[HKCU\\Demo]\n\"k\"=\"2\"\n")),
			)
		case compare.SessionPatch:
			tab.PatchFiles = compare.ParseUnifiedPatch("--- a/f.go\n+++ b/f.go\n@@ -1,1 +1,1 @@\n-old\n+new\n")
		}
		mod.contentRev.Bump()
		tt.Frame()
	}

	// Exercise Dual-Pane Folder Compare: empty drop canvas, loading progress card + strip, populated dual-pane rows, sorting, summary pills, and two-way drag-drop path signals.
	folderTab := mod.openNewTab(compare.SessionFolder, "", "", "", "")
	mod.contentRev.Bump()
	tt.Frame() // empty dual-pane drop canvas

	// Side-targeted drop updates both struct field AND live TextInput signal!
	leftSig := folderTab.leftSig()
	rightSig := folderTab.rightSig()
	mod.handleSideFileDrop(folderTab, "left", []string{`D:\drop\left_dir`})
	if leftSig.Peek() != `D:\drop\left_dir` {
		t.Fatalf("expected two-way left signal updated on drop, got %q", leftSig.Peek())
	}
	// Immediately calling window-level HandleDroppedPaths within dedup window must be ignored
	mod.HandleDroppedPaths([]string{`D:\drop\left_dir`})
	if folderTab.RightPath != "" {
		t.Fatalf("expected dedup to prevent double-applying left drop into right, got %q", folderTab.RightPath)
	}
	folderTab.setRightPath(`D:\drop\right_dir`)
	if rightSig.Peek() != `D:\drop\right_dir` {
		t.Fatalf("expected two-way right signal updated, got %q", rightSig.Peek())
	}

	// Render Loading state (busy button + live progress strip + centered loading card)
	folderTab.Loading = true
	folderTab.LoadingStage = "scanning"
	folderTab.LoadingLeft = 42
	folderTab.LoadingRight = 38
	folderTab.LoadingDetail = "Scanning 42 / 38"
	mod.shellRev.Bump()
	mod.contentRev.Bump()
	tt.Frame()

	// Cancel loading and render populated dual-pane folder table with orphans & sorting
	mod.cancelTabCompare(folderTab)
	folderTab.FolderResult = &compare.FolderCompareResult{
		Roots: []*compare.FolderNode{
			{Key: "f:a.go", Name: "a.go", RelPath: "a.go", Status: compare.StatusDiff, Left: &compare.VFSEntry{Name: "a.go", Size: 120}, Right: &compare.VFSEntry{Name: "a.go", Size: 150}},
			{Key: "f:only_l.go", Name: "only_l.go", RelPath: "only_l.go", Status: compare.StatusLeftOnly, Left: &compare.VFSEntry{Name: "only_l.go", Size: 80}},
			{Key: "f:only_r.go", Name: "only_r.go", RelPath: "only_r.go", Status: compare.StatusRightOnly, Right: &compare.VFSEntry{Name: "only_r.go", Size: 90}},
		},
		Flat: []*compare.FolderNode{
			{Key: "f:a.go", Name: "a.go", RelPath: "a.go", Status: compare.StatusDiff, Left: &compare.VFSEntry{Name: "a.go", Size: 120}, Right: &compare.VFSEntry{Name: "a.go", Size: 150}},
			{Key: "f:only_l.go", Name: "only_l.go", RelPath: "only_l.go", Status: compare.StatusLeftOnly, Left: &compare.VFSEntry{Name: "only_l.go", Size: 80}},
			{Key: "f:only_r.go", Name: "only_r.go", RelPath: "only_r.go", Status: compare.StatusRightOnly, Right: &compare.VFSEntry{Name: "only_r.go", Size: 90}},
		},
		Stats: compare.FolderCompareStats{TotalFiles: 3, DiffFiles: 1, LeftOnlyFiles: 1, RightOnlyFiles: 1},
	}
	folderTab.FolderSortCol = "size"
	folderTab.FolderSortDesc = true
	folderTab.FolderShowPreview = true
	folderTab.FolderActive = "a.go"
	folderTab.FolderPreview = "--- a.go\n+++ a.go\n-old\n+new"
	mod.selectFolderNodes(folderTab, "diffs")
	mod.setFolderExpandAll(folderTab, true)
	mod.jumpDiff(folderTab, +1)
	mod.contentRev.Bump()
	tt.Frame()

	textTab := mod.openNewTab(compare.SessionText, "", "", "", "")
	textTab.LeftText = "line1\nline2\n"
	textTab.RightText = "line1\nline3\n"
	textTab.recomputeTextDiff()
	textTab.TextEditorMode = true
	textTab.syncDiffViewBuffers()
	mod.contentRev.Bump()
	tt.Frame()
	mod.syncLiveEditorBack(textTab)
	mod.copyTextDiffForAI(textTab)
	textTab.TextEditorMode = false
	mod.contentRev.Bump()
	tt.Frame()

	// Exercise Rules modal with replacements, custom unimportant regex, and alignment overrides
	textTab.TextRules.Replacements = []compare.TextReplacement{{Find: "foo", Replace: "bar", Unimportant: true, Enabled: true}}
	textTab.TextRules.CustomUnimportantRe = []string{`\d+`}
	textTab.FilterConfig.AlignmentOverride = []compare.AlignmentOverride{{Pattern: "*.bak", Replacement: "*.txt", Enabled: true}}

	// Open and render Rules, Report, Script, Formats, SaveSession, Snapshot, SFTP Picker modals.
	mod.openRulesModal()
	tt.Frame()
	mod.openReportModal()
	tt.Frame()
	mod.openScriptModal()
	tt.Frame()
	mod.openFormatsModal()
	tt.Frame()
	mod.openSaveSessionModal()
	tt.Frame()
	mod.openSnapshotModal(mod.activeTab())
	tt.Frame()
	mod.openSFTPPickerModal("left")
	tt.Frame()

	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in Compare Studio UI, got %d: %v", len(reads), reads)
	}
}
