package ui

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type stubCodeWSHost struct {
	mu           sync.Mutex
	cfg          appcfg.Config
	layout       appcfg.DataLayout
	dataDir      string
	cfgPath      string
	demo         bool
	allowDesktop bool
	writable     bool
	sidebarMode  string
	activeMod    host.ModuleID
	query        string
	overlays     *host.OverlayStack
	events       *uistore.EventBus
	services     *host.ServiceStore
	saveCoord    *host.SaveCoordinator
	toasts       []host.ToastSpec
	notifs       []host.NotificationSpec
	confirms     []host.ConfirmSpec
	lockSpecs    []host.FileLockSpec
	termReqs     []host.TerminalLaunchRequest
	copiedTexts  []string
	navHistory   []host.ModuleID
	saveCalls    int
	updateHook   func(func())
	envs         []envscan.Environment
}

func newStubCodeWSHost(dataDir string, demo bool) *stubCodeWSHost {
	cfg := appcfg.DefaultConfig()
	cfg.SidebarMode = "workspace"
	cfgPath := ""
	if dataDir != "" {
		cfgPath = filepath.Join(dataDir, "config", "config.json")
	}
	return &stubCodeWSHost{
		cfg:         cfg,
		dataDir:     dataDir,
		cfgPath:     cfgPath,
		demo:        demo,
		writable:    true,
		sidebarMode: "workspace",
		activeMod:   host.ModuleCodeWorkspace,
		overlays:    &host.OverlayStack{},
		events:      uistore.NewEventBus(),
		services:    host.NewServiceStore(),
		saveCoord:   host.NewSaveCoordinator(),
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"},
		},
	}
}

func (h *stubCodeWSHost) ActiveModule() host.ModuleID {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activeMod
}
func (h *stubCodeWSHost) Navigate(id host.ModuleID, _ any) {
	h.mu.Lock()
	h.activeMod = id
	h.navHistory = append(h.navHistory, id)
	h.mu.Unlock()
}
func (h *stubCodeWSHost) SetSidebarMode(mode string) {
	h.mu.Lock()
	h.sidebarMode = mode
	h.cfg.SidebarMode = mode
	if mode == "workspace" {
		h.activeMod = host.ModuleCodeWorkspace
	}
	h.mu.Unlock()
}
func (h *stubCodeWSHost) Confirm(spec host.ConfirmSpec) {
	h.mu.Lock()
	h.confirms = append(h.confirms, spec)
	h.mu.Unlock()
}
func (h *stubCodeWSHost) OpenFileLock(spec host.FileLockSpec) {
	h.mu.Lock()
	h.lockSpecs = append(h.lockSpecs, spec)
	h.mu.Unlock()
}
func (h *stubCodeWSHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *stubCodeWSHost) Notify(spec host.NotificationSpec) {
	h.mu.Lock()
	h.notifs = append(h.notifs, spec)
	h.mu.Unlock()
}
func (h *stubCodeWSHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubCodeWSHost) UpdateUI(fn func()) {
	if h.updateHook != nil {
		h.updateHook(fn)
		return
	}
	fn()
}
func (h *stubCodeWSHost) Config() appcfg.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}
func (h *stubCodeWSHost) UpdateConfig(fn func(*appcfg.Config)) {
	h.mu.Lock()
	if fn != nil {
		fn(&h.cfg)
	}
	h.mu.Unlock()
}
func (h *stubCodeWSHost) SaveConfigAsync() {
	h.mu.Lock()
	h.saveCalls++
	h.mu.Unlock()
}
func (h *stubCodeWSHost) Layout() appcfg.DataLayout         { return h.layout }
func (h *stubCodeWSHost) DataDir() string                   { return h.dataDir }
func (h *stubCodeWSHost) SnapDir() string                   { return "" }
func (h *stubCodeWSHost) ConfigPath() string                { return h.cfgPath }
func (h *stubCodeWSHost) Hub() *storage.Hub                 { return nil }
func (h *stubCodeWSHost) Writable() bool                    { return h.writable }
func (h *stubCodeWSHost) IsDemo() bool                      { return h.demo }
func (h *stubCodeWSHost) IsDev() bool                       { return false }
func (h *stubCodeWSHost) DisableDesktop() bool              { return !h.allowDesktop }
func (h *stubCodeWSHost) IsRTL() bool                       { return false }
func (h *stubCodeWSHost) IsCJK() bool                       { return i18n.IsCJK(i18n.Active()) }
func (h *stubCodeWSHost) EffectiveLocale() string           { return i18n.Active() }
func (h *stubCodeWSHost) StartedAt() time.Time              { return time.Now() }
func (h *stubCodeWSHost) Query() string                     { return h.query }
func (h *stubCodeWSHost) SetQuery(q string)                 { h.query = q }
func (h *stubCodeWSHost) Window() *mygo.Window              { return nil }
func (h *stubCodeWSHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubCodeWSHost) Events() *uistore.EventBus         { return h.events }
func (h *stubCodeWSHost) Services() *host.ServiceStore      { return h.services }
func (h *stubCodeWSHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubCodeWSHost) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		h.mu.Lock()
		h.termReqs = append(h.termReqs, req)
		h.mu.Unlock()
		return nil
	})
}
func (h *stubCodeWSHost) Editor() host.EditorPort { return nil }
func (h *stubCodeWSHost) CopyToClipboard(text string) {
	h.mu.Lock()
	h.copiedTexts = append(h.copiedTexts, text)
	h.mu.Unlock()
}
func (h *stubCodeWSHost) Environments() []envscan.Environment { return h.envs }
func (h *stubCodeWSHost) RefreshAll()                         {}
func (h *stubCodeWSHost) RecordChange(appcfg.ChangeRecord)    {}
func (h *stubCodeWSHost) RefreshChangeLogs()                  {}
func (h *stubCodeWSHost) ShowAndFocus()                       {}
func (h *stubCodeWSHost) RequestQuitForRelaunch()             {}

func newTestCodeWSModule(t testing.TB, demo bool) (*Module, *stubCodeWSHost) {
	t.Helper()
	h := newStubCodeWSHost(t.TempDir(), demo)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init(demo=%v) failed: %v", demo, err)
	}
	mod.RegisterOverlays(h.Overlays())
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	return mod, h
}

func TestCodeWorkspaceModuleContractsAndServices(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	mod, h := newTestCodeWSModule(t, true)

	if mod.ID() != host.ModuleCodeWorkspace {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleCodeWorkspace)
	}
	meta := mod.Meta()
	if !meta.Hidden || meta.ID != host.ModuleCodeWorkspace || meta.Icon == nil {
		t.Fatalf("unexpected Meta(): %+v", meta)
	}

	port, ok := host.UseService[host.CodeWorkspacePort](h)
	if !ok || port == nil {
		t.Fatal("expected host.CodeWorkspacePort to be provided during Init")
	}
	if !port.IsWorkspaceMode() {
		t.Fatal("expected IsWorkspaceMode() == true")
	}
	port.SetSidebarWidth(120)
	if port.SidebarWidth() != 200 {
		t.Fatalf("expected SidebarWidth clamped to 200, got %v", port.SidebarWidth())
	}
	port.SetSidebarWidth(900)
	if port.SidebarWidth() != 440 {
		t.Fatalf("expected SidebarWidth clamped to 440, got %v", port.SidebarWidth())
	}
	port.SetSidebarWidth(280)
	if port.SidebarWidth() != 280 {
		t.Fatalf("expected SidebarWidth == 280, got %v", port.SidebarWidth())
	}

	mod.setWorkspaceLayoutMode(codews.LayoutTermOnly)
	if !port.IsTerminalOnlyLayout() {
		t.Fatal("expected IsTerminalOnlyLayout() == true for LayoutTermOnly")
	}
	mod.setWorkspaceLayoutMode(codews.LayoutBento)
	if port.IsTerminalOnlyLayout() {
		t.Fatal("expected IsTerminalOnlyLayout() == false for LayoutBento")
	}

	if h.SaveQueues().Len() != 2 {
		t.Fatalf("expected 2 SaveCoordinator participants, got %d", h.SaveQueues().Len())
	}
	if _, exists := h.SaveQueues().Get("code_workspace_state"); !exists {
		t.Fatal("missing code_workspace_state participant")
	}
	if _, exists := h.SaveQueues().Get("code_workspace_file"); !exists {
		t.Fatal("missing code_workspace_file participant")
	}

	cmds := mod.Commands()
	if len(cmds) < 7 {
		t.Fatalf("expected >= 7 commands, got %d", len(cmds))
	}
	cmds[0].Execute()
	if !mod.codeWS.QuickOpen.Open {
		t.Fatal("expected executing quick_open command to open QuickOpen modal")
	}
	mod.codeWS.QuickOpen.Open = false

	// RouteReceiver test
	mod.OnNavigate(RoutePayload{
		Layout:    codews.LayoutCanvas,
		GitReview: mod.codeWS.Data.Folders[0].Path,
	})
	if mod.codeWS.Data.LayoutMode != codews.LayoutCanvas {
		t.Fatalf("expected LayoutCanvas after RoutePayload, got %s", mod.codeWS.Data.LayoutMode)
	}
	if mod.gitUI == nil || !mod.gitUI.Review.Open {
		t.Fatal("expected GitReview modal open after RoutePayload")
	}
	mod.gitUI.Review.Open = false

	// DemoLoader & BackgroundTicker
	mod.OnTick(time.Now(), 3)
	i18n.SetActive("en")
	mod.RefreshDemoLocalizedData()
	i18n.SetActive("zh-Hans")
	mod.RefreshDemoLocalizedData()
}

func TestCodeWorkspaceOverlayProviderAndEscapeGuards(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	stack := h.Overlays()

	if stack.Len() != 24 {
		t.Fatalf("expected 24 overlays registered, got %d", stack.Len())
	}
	if stack.HasBlockingModal() {
		t.Fatal("expected no blocking modal initially")
	}

	// Delete Project Folder modal overlay (blocks Escape while Deleting is in progress)
	mod.codeWS.DeleteFolderModal = workspaceDeleteFolderModalState{Open: true, Deleting: true}
	if !stack.HasBlockingModal() || !stack.HandleEscape() || !mod.codeWS.DeleteFolderModal.Open {
		t.Fatal("DeleteFolderModal must swallow Escape without closing while Deleting is in progress")
	}
	mod.codeWS.DeleteFolderModal.Deleting = false
	if !stack.HandleEscape() || mod.codeWS.DeleteFolderModal.Open {
		t.Fatal("DeleteFolderModal overlay escape close failed")
	}

	// Command History modal overlay
	mod.term.CommandHistoryModal.Open = true
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.term.CommandHistoryModal.Open {
		t.Fatal("CommandHistoryModal overlay open/escape mismatch")
	}

	// Local History, Mount Remote SSH, LSP Extensions, Rename & Code Actions overlays
	pwNew := mod.ensureCWSPower()
	pwNew.LocalHistoryModal.Open = true
	if !stack.HasBlockingModal() || !stack.HandleEscape() || pwNew.LocalHistoryModal.Open {
		t.Fatal("LocalHistoryModal overlay open/escape mismatch")
	}
	pwNew.MountSSHModal.Open = true
	if !stack.HasBlockingModal() || !stack.HandleEscape() || pwNew.MountSSHModal.Open {
		t.Fatal("MountSSHModal overlay open/escape mismatch")
	}
	pwNew.LSPExtModal.Open = true
	if !stack.HasBlockingModal() || !stack.HandleEscape() || pwNew.LSPExtModal.Open {
		t.Fatal("LSPExtModal overlay open/escape mismatch")
	}
	pwNew.LSPRenameModal.Open = true
	if !stack.HasBlockingModal() || !stack.HandleEscape() || pwNew.LSPRenameModal.Open {
		t.Fatal("LSPRenameModal overlay open/escape mismatch")
	}
	pwNew.LSPActionsModal.Open = true
	if !stack.HasBlockingModal() || !stack.HandleEscape() || pwNew.LSPActionsModal.Open {
		t.Fatal("LSPActionsModal overlay open/escape mismatch")
	}

	// Problems & Definition Picker overlays
	mod.OpenProblemsModal("current")
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.cwsPower.ProblemsModal.Open {
		t.Fatal("ProblemsModal overlay open/escape mismatch")
	}
	pw := mod.ensureCWSPower()
	pw.DefPickerModal.Open = true
	if !stack.HasBlockingModal() || !stack.HandleEscape() || pw.DefPickerModal.Open {
		t.Fatal("DefPickerModal overlay open/escape mismatch")
	}

	// 1. QuickOpen
	mod.OpenQuickOpen()
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.codeWS.QuickOpen.Open {
		t.Fatal("QuickOpen overlay open/escape mismatch")
	}

	// 2. Import modal with Committing guard
	mod.OpenWorkspaceImportModal()
	mod.codeWS.ImportModal.Committing = true
	if !stack.HandleEscape() || !mod.codeWS.ImportModal.Open {
		t.Fatal("expected Committing import modal to consume Escape without closing")
	}
	mod.codeWS.ImportModal.Committing = false
	if !stack.HandleEscape() || mod.codeWS.ImportModal.Open {
		t.Fatal("expected idle import modal to close on Escape")
	}

	// 3. Create workspace modal with Busy guard
	mod.OpenCreateWorkspaceModal()
	mod.codeWS.CreateModal.Busy = true
	if !stack.HandleEscape() || !mod.codeWS.CreateModal.Open {
		t.Fatal("expected Busy create modal to stay open on Escape")
	}
	mod.codeWS.CreateModal.Busy = false
	if !stack.HandleEscape() || mod.codeWS.CreateModal.Open {
		t.Fatal("expected idle create modal to close on Escape")
	}

	// 4. Rename folder modal
	mod.OpenRenameWorkspaceFolderModal(mod.codeWS.Data.Folders[0].ID)
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.codeWS.RenameModal.Open {
		t.Fatal("RenameFolder modal open/escape mismatch")
	}

	// 5. Workspace global search modal
	mod.OpenWorkspaceSearchModal()
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.cwsPower.SearchModal.Open {
		t.Fatal("WorkspaceSearch modal open/escape mismatch")
	}

	// 6. External diff modal
	mod.ensureCWSPower().ExtDiffModal = codeExternalDiffModalState{
		Open:    true,
		TabPath: "demo.go",
		TabName: "demo.go",
		Diff: &editor.DiffState{
			Old: editor.NewBuffer("old"),
			New: editor.NewBuffer("new"),
		},
	}
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.cwsPower.ExtDiffModal.Open {
		t.Fatal("ExternalDiff modal open/escape mismatch")
	}

	// 7. Tree entry CRUD modal with Busy guard
	mod.OpenTreeNewFileModal(mod.codeWS.Data.Folders[0].Path)
	mod.cwsPower.TreeModal.Busy = true
	if !stack.HandleEscape() || !mod.cwsPower.TreeModal.Open {
		t.Fatal("expected Busy tree entry modal to stay open on Escape")
	}
	mod.cwsPower.TreeModal.Busy = false
	if !stack.HandleEscape() || mod.cwsPower.TreeModal.Open {
		t.Fatal("expected idle tree entry modal to close on Escape")
	}

	// 8. Scene presets modal
	mod.OpenScenePresetsModal()
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.cwsPower.SceneModal.Open {
		t.Fatal("ScenePresets modal open/escape mismatch")
	}

	// 9. Git Review modal with Committing guard
	mod.OpenGitReviewModal(mod.codeWS.Data.Folders[0].Path)
	mod.gitUI.Review.Committing = true
	if !stack.HandleEscape() || !mod.gitUI.Review.Open {
		t.Fatal("expected Committing GitReview modal to stay open on Escape")
	}
	mod.gitUI.Review.Committing = false
	if !stack.HandleEscape() || mod.gitUI.Review.Open {
		t.Fatal("expected idle GitReview modal to close on Escape")
	}

	// 10. Git Worktree modal with Busy guard
	mod.OpenWorktreeManagerModal(mod.codeWS.Data.Folders[0].Path)
	mod.gitUI.Worktree.Busy = true
	if !stack.HandleEscape() || !mod.gitUI.Worktree.Open {
		t.Fatal("expected Busy GitWorktree modal to stay open on Escape")
	}
	mod.gitUI.Worktree.Busy = false
	if !stack.HandleEscape() || mod.gitUI.Worktree.Open {
		t.Fatal("expected idle GitWorktree modal to close on Escape")
	}

	// 11. Terminal Paste Confirm modal (must clear sensitive preview memory on Escape)
	mod.openPasteConfirmModal("ts-1", "tp-1", termkit.EvaluatePasteSafety("secret-line-1\nsecret-line-2", false, termkit.DefaultPastePolicy()))
	if !stack.HasBlockingModal() || !mod.term.PasteConfirm.Open || mod.term.PasteConfirm.PendingText == "" {
		t.Fatal("PasteConfirm modal did not open with pending content")
	}
	if !stack.HandleEscape() || mod.term.PasteConfirm.Open || mod.term.PasteConfirm.PendingText != "" || mod.term.PasteConfirm.Preview != "" {
		t.Fatal("PasteConfirm modal did not close and clear preview memory on Escape")
	}

	// 12. Terminal Link Confirm modal
	mod.openLinkConfirmModal(nil, termkit.ValidateTerminalLink(`C:\tools\setup.exe`, nil, ""))
	if !stack.HasBlockingModal() || !mod.term.LinkConfirm.Open {
		t.Fatal("LinkConfirm modal did not open")
	}
	if !stack.HandleEscape() || mod.term.LinkConfirm.Open || mod.term.LinkConfirm.Normalized != "" {
		t.Fatal("LinkConfirm modal did not close and clear state on Escape")
	}

	// 13. Document Outline modal (Ctrl+Shift+O)
	mod.OpenOutlineModal()
	if !stack.HasBlockingModal() || !mod.ensureCWSPower().OutlineModal.Open {
		t.Fatal("Outline modal did not open")
	}
	if !stack.HandleEscape() || mod.ensureCWSPower().OutlineModal.Open {
		t.Fatal("Outline modal did not close on Escape")
	}

	// 14. Arbitrary File / Clipboard Compare Diff modal
	mod.openCompareDiffModal("A.go", "B.go", "", "", "old", "new")
	if !stack.HasBlockingModal() || !mod.ensureCWSPower().CompareModal.Open {
		t.Fatal("CompareDiff modal did not open")
	}
	if !stack.HandleEscape() || mod.ensureCWSPower().CompareModal.Open {
		t.Fatal("CompareDiff modal did not close on Escape")
	}

	// 15. Git File History / Blame modal
	mod.gitUI.FileHistory.Open = true
	mod.bumpOverlayVisibility(&mod.gitRev)
	if !stack.HasBlockingModal() || !stack.HandleEscape() || mod.gitUI.FileHistory.Open {
		t.Fatal("Git FileHistory modal open/escape mismatch")
	}
}

func TestCodeWorkspaceLifecycleDraftsSaveQueueAndCorruptProtection(t *testing.T) {
	dataDir := t.TempDir()
	projDir := t.TempDir()
	filePath := filepath.Join(projDir, "hello.go")
	origDisk := "package main\n\nfunc main() {}\n"
	if err := os.WriteFile(filePath, []byte(origDisk), 0o644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	h1 := newStubCodeWSHost(dataDir, false)
	mod1 := New()
	if err := mod1.Init(h1); err != nil {
		t.Fatalf("Init mod1: %v", err)
	}
	defer func() { _ = mod1.Shutdown(context.Background()) }()

	mod1.AddWorkspaceFolder(projDir)
	mod1.openWorkspaceFile(filePath)
	tab := mod1.activeCodeTab()
	if tab == nil || tab.EditBuf == nil {
		t.Fatalf("expected active code tab for %s", filePath)
	}
	if mod1.HasUnsavedDrafts() {
		t.Fatal("expected no unsaved drafts before editing")
	}

	// Edit buffer without saving to source file
	draftText := "package main\n\nfunc main() { println(\"draft\") }\n"
	tab.EditBuf.Reset(draftText)
	if !mod1.HasUnsavedDrafts() {
		t.Fatal("expected HasUnsavedDrafts() == true after editing buffer")
	}

	// 1. Read-only mode with unsaved drafts MUST block quit
	h1.writable = false
	blocker := mod1.BeforeQuit(false)
	if blocker == nil || !blocker.HasUnsaved || blocker.ModuleID != host.ModuleCodeWorkspace {
		t.Fatalf("expected QuitBlocker in read-only mode with unsaved drafts, got %+v", blocker)
	}
	h1.writable = true

	// 2. Write failure triggers QuitBlocker, RetrySave succeeds once fixed
	failOnce := true
	mod1.codeWS.wsSaveFn = func(path string, st codews.CodeWorkspaceState) error {
		if failOnce {
			failOnce = false
			return errors.New("simulated disk full")
		}
		return codews.SaveStateAtomic(path, st)
	}
	blocker2 := mod1.BeforeQuit(false)
	if blocker2 == nil || blocker2.RetrySave == nil {
		t.Fatal("expected QuitBlocker when wsSaveFn fails")
	}
	if err := blocker2.RetrySave(); err != nil {
		t.Fatalf("expected RetrySave to succeed after clearing failure, got %v", err)
	}
	mod1.codeWS.wsSaveFn = nil

	// Verify disk source file was NOT overwritten while draft was persisted
	rawDisk, err := os.ReadFile(filePath)
	if err != nil || string(rawDisk) != origDisk {
		t.Fatalf("source file must not be overwritten on quit: got %q err=%v", string(rawDisk), err)
	}

	// 3. Re-initialize a fresh Module from the same dataDir and verify draft restoration
	h2 := newStubCodeWSHost(dataDir, false)
	mod2 := New()
	if err := mod2.Init(h2); err != nil {
		t.Fatalf("Init mod2: %v", err)
	}
	defer func() { _ = mod2.Shutdown(context.Background()) }()

	if !mod2.HasUnsavedDrafts() {
		t.Fatal("expected mod2 to restore unsaved source draft from code_workspace.json")
	}
	restoredTab := mod2.findWorkspaceCodeTab(filePath)
	if restoredTab == nil || restoredTab.EditBuf == nil || restoredTab.EditBuf.String() != draftText {
		t.Fatalf("restored draft mismatch: tab=%v", restoredTab)
	}

	// 4. Schema-corrupt .deck_ws.json protection: never overwrite corrupt file on quit
	corruptPath := filepath.Join(t.TempDir(), "broken.deck_ws.json")
	corruptBody := `{"schema": "not_an_int", "folders": "corrupted"}`
	if err := os.WriteFile(corruptPath, []byte(corruptBody), 0o644); err != nil {
		t.Fatalf("write corrupt deck_ws: %v", err)
	}
	mod2.codeWS.Data.ActiveWorkspaceFile = corruptPath
	mod2.codeWS.ActiveFileCorrupt = true
	mod2.codeWS.ActiveCorruptPath = corruptPath
	mod2.codeWS.WorkspaceFileDirty = true
	if b := mod2.BeforeQuit(false); b != nil {
		t.Fatalf("unexpected blocker on corrupt workspace guard: %+v", b)
	}
	afterCorrupt, err := os.ReadFile(corruptPath)
	if err != nil || string(afterCorrupt) != corruptBody {
		t.Fatalf("corrupt .deck_ws.json must NOT be overwritten: got %q", string(afterCorrupt))
	}
	mod2.codeWS.ActiveFileCorrupt = false
	mod2.codeWS.ActiveCorruptPath = ""
	mod2.codeWS.Data.ActiveWorkspaceFile = ""

	// 4b. codeWSSaveQueue serialization check
	var orderMu sync.Mutex
	var order []string
	q := newCodeWSSaveQueue()
	q.SaveWSFileFn = func(_, name string, _ []codews.WorkspaceFolder) error {
		orderMu.Lock()
		order = append(order, name)
		orderMu.Unlock()
		return nil
	}
	q.EnqueueWSFile("a.deck_ws.json", "first", nil, "", nil, nil)
	if err := q.SaveWSFileSync("a.deck_ws.json", "second", nil, "", nil); err != nil {
		t.Fatalf("codeWSSaveQueue.SaveWSFileSync: %v", err)
	}
	if err := q.FlushAll("a.deck_ws.json"); err != nil {
		t.Fatalf("codeWSSaveQueue.FlushAll: %v", err)
	}
	orderMu.Lock()
	lastSaved := ""
	if len(order) > 0 {
		lastSaved = order[len(order)-1]
	}
	orderMu.Unlock()
	if lastSaved != "second" {
		t.Fatalf("expected latest save 'second' serialized last, got %v", order)
	}

	// 5. SaveCoordinator DiscardAll + ReopenAll + Shutdown cleanup
	h2.SaveQueues().DiscardAll()
	h2.SaveQueues().ReopenAll()
	mod2.saveCodeWorkspaceAsync()
	if err := h2.SaveQueues().FlushAll(); err != nil {
		t.Fatalf("SaveCoordinator.FlushAll after ReopenAll failed: %v", err)
	}
	if err := mod2.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if len(mod2.term.Sessions) != 0 {
		t.Fatalf("expected 0 embedded sessions after Shutdown, got %d", len(mod2.term.Sessions))
	}
}

func TestCodeWorkspaceDeckFileLoadingSortingReorderAliasImportAndJump(t *testing.T) {
	dataDir := t.TempDir()
	rootDir := t.TempDir()
	dirNames := []string{"dir_10", "dir_2", "alpha", "zeta"}
	dirs := make([]string, 0, len(dirNames))
	for _, n := range dirNames {
		p := filepath.Join(rootDir, n)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		dirs = append(dirs, p)
	}

	jumpFile := filepath.Join(dirs[2], "target.go")
	jumpContent := "package alpha\n\nfunc lineThree() {\n\t// column check\n}\n"
	if err := os.WriteFile(jumpFile, []byte(jumpContent), 0o644); err != nil {
		t.Fatalf("write target.go: %v", err)
	}

	h := newStubCodeWSHost(dataDir, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// Create managed .deck_ws.json
	initialFolders := make([]codews.WorkspaceFolder, 0, len(dirs))
	for _, d := range dirs {
		initialFolders = append(initialFolders, codews.WorkspaceFolder{
			Name: filepath.Base(d),
			Path: d,
		})
	}
	wsFile, err := mod.CreateWorkspaceFile("Demo Deck", "", initialFolders, true)
	if err != nil {
		t.Fatalf("CreateWorkspaceFile: %v", err)
	}
	if !codews.IsAgentDeckWorkspaceFile(wsFile) {
		t.Fatalf("expected .deck_ws.json path, got %q", wsFile)
	}
	if len(mod.codeWS.Data.Folders) != 4 {
		t.Fatalf("expected 4 folders, got %d", len(mod.codeWS.Data.Folders))
	}

	// Natural sorting check: dir_2 must come before dir_10 in FolderSortNameAsc
	mod.SetWorkspaceFolderSortMode(codews.FolderSortNameAsc)
	sorted := mod.sortedCodeFolders()
	if len(sorted) != 4 || sorted[0].Name != "alpha" || sorted[1].Name != "dir_2" || sorted[2].Name != "dir_10" || sorted[3].Name != "zeta" {
		t.Fatalf("unexpected natural ascending sort: %+v", sorted)
	}

	// Drag reorder + alias rename (from sorted view order: move last item before first item)
	firstID := sorted[0].ID
	lastID := sorted[3].ID
	if !mod.ReorderWorkspaceFolder(lastID, firstID, false) {
		t.Fatal("expected ReorderWorkspaceFolder to return true")
	}
	if mod.codeWS.Data.FolderSortMode != codews.FolderSortManual || mod.codeWS.Data.Folders[0].ID != lastID {
		t.Fatalf("expected manual sort with %s moved to index 0, got mode=%s first=%s", lastID, mod.codeWS.Data.FolderSortMode, mod.codeWS.Data.Folders[0].ID)
	}
	mod.RenameWorkspaceFolder(lastID, "Custom Alias")
	if mod.codeWS.Data.Folders[0].Name != "Custom Alias" {
		t.Fatalf("expected renamed alias, got %q", mod.codeWS.Data.Folders[0].Name)
	}

	// Universal import (.code-workspace) must NOT mutate original file
	vscPath := filepath.Join(rootDir, "sample.code-workspace")
	vscBody := `{"folders":[{"path":"alpha","name":"Alpha From VSCode"}]}`
	if err := os.WriteFile(vscPath, []byte(vscBody), 0o644); err != nil {
		t.Fatalf("write .code-workspace: %v", err)
	}
	mod.OpenWorkspaceImportModal(vscPath)
	mod.SetWorkspaceImportTargetMode("new")
	mod.codeWS.ImportModal.NewWorkspaceName = "Imported From VSC"
	if err := mod.CommitWorkspaceImport(); err != nil {
		t.Fatalf("CommitWorkspaceImport: %v", err)
	}
	if rawVSC, err := os.ReadFile(vscPath); err != nil || string(rawVSC) != vscBody {
		t.Fatalf("original .code-workspace must remain untouched: %q err=%v", string(rawVSC), err)
	}

	// Reload previous .deck_ws.json and verify SwitchWorkspaceFile
	if err := mod.SwitchWorkspaceFile(wsFile); err != nil {
		t.Fatalf("SwitchWorkspaceFile: %v", err)
	}
	if !equalPath(mod.codeWS.Data.ActiveWorkspaceFile, wsFile) {
		t.Fatalf("expected active workspace %s, got %s", wsFile, mod.codeWS.Data.ActiveWorkspaceFile)
	}

	// JumpToLocation (1-based line=4, col=5)
	mod.JumpToLocation(jumpFile, 4, 5)
	jTab := mod.findWorkspaceCodeTab(jumpFile)
	if jTab == nil || jTab.State == nil {
		t.Fatalf("expected jumped tab open for %s", jumpFile)
	}
	if mod.pendingJumpPath != "" {
		t.Fatalf("expected pendingJumpPath cleared after synchronous apply, got %q", mod.pendingJumpPath)
	}
	pos := jTab.EditBuf.Pos(jTab.State.Cursor())
	if pos.Line != 3 {
		t.Fatalf("expected cursor on 0-based line 3 (1-based line 4), got %+v", pos)
	}
}

func TestCodeWorkspaceGitAndPowerFeatures(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	folder := mod.codeWS.Data.Folders[0].Path

	// 1. Git status cache + file badge
	mod.refreshGitStatusAsync(folder, true)
	code, col := mod.workspaceFileGitBadge(folder, "app/internal/modules/code_workspace/ui/canvas.go")
	if code != "M" || col == s.Transparent {
		t.Fatalf("expected git badge M with color, got code=%q col=%v", code, col)
	}

	// 2. Git Review modal stage / unstage / rule-based commit message / commit
	mod.OpenGitReviewModal(folder)
	rm := &mod.gitUI.Review
	if !rm.Open || len(rm.Status.Changes) != 3 {
		t.Fatalf("expected 3 demo git changes, got open=%v count=%d", rm.Open, len(rm.Status.Changes))
	}
	mod.stageGitFilesAsync()
	if rm.Status.StagedCount() != 3 {
		t.Fatalf("expected all 3 files staged, got %d", rm.Status.StagedCount())
	}
	msg := buildRuleBasedCommitMessage(rm.Status.Changes)
	if !strings.Contains(msg, ":") {
		t.Fatalf("expected Conventional Commit message, got %q", msg)
	}
	rm.CommitMessage = msg
	mod.commitGitChangesAsync()
	if len(rm.Status.Changes) != 0 || !rm.Status.Clean {
		t.Fatalf("expected clean demo repo after commit, got changes=%d clean=%v", len(rm.Status.Changes), rm.Status.Clean)
	}
	rm.Open = false

	// 3. Worktree manager create / merge / remove
	mod.OpenWorktreeManagerModal(folder)
	wm := &mod.gitUI.Worktree
	if !wm.Open || len(wm.Worktrees) < 3 {
		t.Fatalf("expected >= 3 demo worktrees, got %d", len(wm.Worktrees))
	}
	wm.NewBranch = "feat/unit_test_wt"
	mod.createWorktreeFromModalAsync(false)
	if len(wm.Worktrees) < 4 {
		t.Fatalf("expected new demo worktree appended, got %d", len(wm.Worktrees))
	}
	lastWT := wm.Worktrees[len(wm.Worktrees)-1]
	mod.mergeWorktreeBranchAsync(lastWT)
	if wm.LastMerge == nil || !wm.LastMerge.Merged {
		t.Fatalf("expected demo merge success, got %+v", wm.LastMerge)
	}
	mod.removeWorktreeAsync(lastWT, true)
	wm.Open = false

	// 4. Content Search + Find & Replace + Scene Presets
	mod.OpenWorkspaceSearchModal()
	mod.cwsPower.SearchModal.Query = "AgentDeck"
	mod.runWorkspaceContentSearchAsync()
	if len(mod.cwsPower.SearchModal.Hits) == 0 {
		t.Fatal("expected demo workspace content search hits for AgentDeck")
	}
	mod.closeWorkspaceSearchModal()

	tab := mod.activeCodeTab()
	if tab == nil || tab.EditBuf == nil {
		t.Fatal("expected active demo tab")
	}
	pal := uikit.PaletteFor(false)
	mod.OpenCodeEditorFindBar()
	mod.cwsPower.FindBar.Query = "main"
	mod.cwsPower.FindBar.ReplaceText = "entry"
	mod.syncCodeTabFindMatches(pal, tab, true)
	if len(mod.cwsPower.FindBar.matches) == 0 {
		t.Fatal("expected matches for 'main' in demo main.go")
	}
	mod.stepCodeTabFindMatch(pal, tab, 1)
	mod.replaceCurrentCodeTabMatch(pal, tab)
	if !strings.Contains(tab.EditBuf.String(), "entry") {
		t.Fatal("expected replaceCurrentCodeTabMatch to update buffer")
	}
	mod.closeCodeEditorFindBar()

	// External conflict flow
	tab.ExternalChanged = true
	tab.ExternalDiskContent = "package main\n// external agent edit\n"
	mod.openExternalDiffModalForTab(tab)
	if !mod.cwsPower.ExtDiffModal.Open || mod.cwsPower.ExtDiffModal.Diff == nil {
		t.Fatal("expected external diff modal open")
	}
	mod.applyExternalDiskLatestToTab(tab)
	if tab.ExternalChanged || !strings.Contains(tab.EditBuf.String(), "external agent edit") {
		t.Fatal("expected applyExternalDiskLatestToTab to adopt disk content")
	}
	mod.cwsPower.ExtDiffModal.Open = false

	// Scene presets
	preset := mod.SaveCurrentWorkspaceScenePreset("Test Scene")
	if len(mod.codeWS.Data.ScenePresets) == 0 || mod.codeWS.Data.ScenePresets[0].ID != preset.ID {
		t.Fatal("expected saved scene preset")
	}
	if !mod.RestoreWorkspaceScenePreset(preset.ID) {
		t.Fatal("expected RestoreWorkspaceScenePreset to succeed")
	}
	mod.DeleteWorkspaceScenePreset(preset.ID)
	if len(mod.codeWS.Data.ScenePresets) != 0 {
		t.Fatal("expected scene preset deleted")
	}
	_ = gitops.RepoStatus{}
}

func TestCodeWorkspaceHeadlessRenderLightAndDarkAllLayoutsAndModals(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			mod, h := newTestCodeWSModule(t, true)
			pal := uikit.PaletteFor(dark)
			theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

			tt := ui.NewTesterWith(func() {
				c := ui.Current()
				c.SetTheme(theme)

				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {

					ui.Box().Style(s.Width(mod.SidebarWidth()), s.Height(s.Fill), s.Background(pal.Rail)).Children(func() {
						mod.RenderSidebar(pal)
					})
					ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
						mod.Render(pal)
					})
				})
				h.Overlays().RenderAll(pal)
			}, 1440, 860, ui.TesterOptions{Dark: dark})

			// Render across every supported layout mode
			layouts := []codews.LayoutMode{
				codews.LayoutBento,
				codews.LayoutCanvas,
				codews.LayoutStrip,
				codews.LayoutStage,
				codews.LayoutMatrix,
				codews.LayoutDock,
				codews.LayoutSplitH,
				codews.LayoutSplitV,
				codews.LayoutCodeOnly,
				codews.LayoutTermOnly,
			}
			for _, lay := range layouts {
				mod.setWorkspaceLayoutMode(lay)
				tt.Frame()
			}

			// Exercise all 3 Dock stack styles + top mode switch
			mod.setWorkspaceLayoutMode(codews.LayoutDock)
			for _, style := range []codews.StackStyle{codews.StackStyleCascade, codews.StackStyleVertical, codews.StackStyleSpine} {
				mod.codeWS.Data.StackStyle = style
				mod.codeWS.Data.Dock.TopMode = "stack"
				tt.Frame()
			}
			mod.codeWS.Data.Dock.TopMode = "code"
			tt.Frame()

			// Exercise Canvas with code panel & minimap visible
			mod.setWorkspaceLayoutMode(codews.LayoutCanvas)
			mod.codeWS.Data.Canvas.CodePanelOpen = true
			mod.codeWS.Data.Canvas.MinimapVisible = true
			tt.Frame()

			// Exercise all overlays rendered through OverlayStack
			mod.setWorkspaceLayoutMode(codews.LayoutBento)
			folder := mod.codeWS.Data.Folders[0].Path

			mod.OpenQuickOpenModal()
			tt.Frame()
			if len(mod.codeWS.QuickOpen.Hits) == 0 || !tt.HasText("main.go") {
				t.Fatalf("[%s] expected QuickOpen modal demo hit rendered", modeName)
			}
			h.Overlays().HandleEscape()

			mod.OpenWorkspaceImportModal()
			tt.Frame()
			if !tt.HasText(i18n.T("t_codews_import_modal_title")) {
				t.Fatalf("[%s] expected Import modal title", modeName)
			}
			h.Overlays().HandleEscape()

			mod.OpenCreateWorkspaceModal()
			tt.Frame()
			if !tt.HasText(i18n.T("t_codews_create_modal_title")) {
				t.Fatalf("[%s] expected Create modal title", modeName)
			}
			h.Overlays().HandleEscape()

			mod.OpenRenameWorkspaceFolderModal(mod.codeWS.Data.Folders[0].ID)
			tt.Frame()
			h.Overlays().HandleEscape()

			mod.OpenWorkspaceSearchModal()
			tt.Frame()
			if !tt.HasText(i18n.T("t_codews_search_modal_title")) {
				t.Fatalf("[%s] expected Search modal title", modeName)
			}
			h.Overlays().HandleEscape()

			mod.OpenTreeNewFileModal(folder)
			tt.Frame()
			if !tt.HasText(i18n.T("t_codews_tree_modal_new_file_title")) {
				t.Fatalf("[%s] expected TreeNewFile modal title", modeName)
			}
			h.Overlays().HandleEscape()

			mod.OpenScenePresetsModal()
			tt.Frame()
			if !tt.HasText(i18n.T("t_codews_scene_modal_title")) {
				t.Fatalf("[%s] expected ScenePresets modal title", modeName)
			}
			h.Overlays().HandleEscape()

			mod.OpenGitReviewModal(folder)
			tt.Frame()
			if !tt.HasText(i18n.T("t_git_review_title")) {
				t.Fatalf("[%s] expected GitReview modal title", modeName)
			}
			h.Overlays().HandleEscape()

			mod.OpenWorktreeManagerModal(folder)
			tt.Frame()
			if !tt.HasText(i18n.T("t_git_wt_title")) {
				t.Fatalf("[%s] expected WorktreeManager modal title", modeName)
			}
			h.Overlays().HandleEscape()
		})
	}
}

func TestCodeWorkspaceUILayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	checkedFiles := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		isTest := strings.HasSuffix(name, "_test.go")
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		checkedFiles++

		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/code_workspace" {
				t.Errorf("%s imports forbidden sibling module package %q", name, pathVal)
			}
		}

		if isTest {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
	if checkedFiles < 20 {
		t.Fatalf("expected >= 20 Go files verified, got %d", checkedFiles)
	}
}

func TestCodeWorkspaceOnNavigateGitActionsAndPayloads(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	folder := mod.codeWS.Data.Folders[0].Path

	// 1. Typed host.WorkspaceRoutePayload -> Git Review
	h.SetSidebarMode("console")
	mod.pendingJumpPath = ""
	mod.OnNavigate(host.WorkspaceRoutePayload{
		GitAction: "review",
		Path:      folder,
		Branch:    "feat/demo",
	})
	if h.sidebarMode != "workspace" {
		t.Fatalf("expected sidebarMode=workspace after review payload, got %q", h.sidebarMode)
	}
	if mod.gitUI == nil || !mod.gitUI.Review.Open || !sameGitPath(mod.gitUI.Review.FolderPath, folder) {
		t.Fatalf("expected GitReview modal open for %q, got open=%v path=%q",
			folder, mod.gitUI != nil && mod.gitUI.Review.Open, mod.gitUI.Review.FolderPath)
	}
	if mod.pendingJumpPath != "" {
		t.Fatalf("GitAction review must NOT trigger file JumpToLocation, got %q", mod.pendingJumpPath)
	}
	mod.gitUI.Review.Open = false

	// 2. Pointer *host.WorkspaceRoutePayload -> Git Merge (Worktree Manager)
	h.SetSidebarMode("console")
	mod.OnNavigate(&host.WorkspaceRoutePayload{
		GitAction: "merge",
		Path:      folder,
		Branch:    "feat/demo",
	})
	if h.sidebarMode != "workspace" {
		t.Fatalf("expected sidebarMode=workspace after merge payload, got %q", h.sidebarMode)
	}
	if mod.gitUI == nil || !mod.gitUI.Worktree.Open || !sameGitPath(mod.gitUI.Worktree.FolderPath, folder) {
		t.Fatalf("expected WorktreeManager modal open for %q, got open=%v path=%q",
			folder, mod.gitUI != nil && mod.gitUI.Worktree.Open, mod.gitUI.Worktree.FolderPath)
	}
	if mod.pendingJumpPath != "" {
		t.Fatalf("GitAction merge must NOT trigger file JumpToLocation, got %q", mod.pendingJumpPath)
	}
	mod.gitUI.Worktree.Open = false

	// 3. Backward-compatible map[string]any -> review
	h.SetSidebarMode("console")
	mod.OnNavigate(map[string]any{
		"gitAction": "review",
		"path":      folder,
	})
	if h.sidebarMode != "workspace" || !mod.gitUI.Review.Open || mod.pendingJumpPath != "" {
		t.Fatalf("expected map review payload to open GitReview modal without file jump: mode=%q open=%v jump=%q",
			h.sidebarMode, mod.gitUI.Review.Open, mod.pendingJumpPath)
	}
	mod.gitUI.Review.Open = false

	// 4. Backward-compatible map[string]any -> merge & worktrees
	for _, act := range []string{"merge", "worktrees", "worktree"} {
		h.SetSidebarMode("console")
		mod.OnNavigate(map[string]any{
			"gitAction": act,
			"path":      folder,
		})
		if h.sidebarMode != "workspace" || !mod.gitUI.Worktree.Open || mod.pendingJumpPath != "" {
			t.Fatalf("expected map %q payload to open WorktreeManager modal without file jump: mode=%q open=%v jump=%q",
				act, h.sidebarMode, mod.gitUI.Worktree.Open, mod.pendingJumpPath)
		}
		mod.gitUI.Worktree.Open = false
	}

	// 5. Layout + FocusSessionID via typed payload & map payload
	if len(mod.term.Sessions) == 0 {
		t.Fatal("expected demo embedded terminal sessions")
	}
	targetSess := mod.term.Sessions[len(mod.term.Sessions)-1]
	mod.OnNavigate(host.WorkspaceRoutePayload{
		Layout:         string(codews.LayoutDock),
		FocusSessionID: targetSess.ID,
	})
	if mod.codeWS.Data.LayoutMode != codews.LayoutDock || mod.term.ActiveSessionID != targetSess.ID {
		t.Fatalf("expected LayoutDock + ActiveSessionID=%q, got layout=%s active=%q",
			targetSess.ID, mod.codeWS.Data.LayoutMode, mod.term.ActiveSessionID)
	}
	if mod.pendingJumpPath != "" {
		t.Fatalf("FocusSessionID must NOT trigger file JumpToLocation, got %q", mod.pendingJumpPath)
	}

	firstSess := mod.term.Sessions[0]
	mod.OnNavigate(map[string]any{
		"sessionId": firstSess.ID,
	})
	if mod.term.ActiveSessionID != firstSess.ID {
		t.Fatalf("expected map sessionId to focus %q, got %q", firstSess.ID, mod.term.ActiveSessionID)
	}
}

func TestCodeWorkspaceFocusTerminalSessionPort(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	port, ok := host.UseService[host.CodeWorkspacePort](h)
	if !ok || port == nil {
		t.Fatal("expected CodeWorkspacePort registered")
	}

	// 1. Unknown session ID returns false cleanly and NEVER calls JumpToLocation
	origTabs := len(mod.codeWS.Tabs)
	mod.pendingJumpPath = ""
	if port.FocusTerminalSession("standalone-term-999") {
		t.Fatal("expected FocusTerminalSession to return false for unknown session ID")
	}
	if mod.pendingJumpPath != "" || len(mod.codeWS.Tabs) != origTabs {
		t.Fatalf("unknown session ID must NOT trigger file jump: pendingJump=%q tabs=%d->%d",
			mod.pendingJumpPath, origTabs, len(mod.codeWS.Tabs))
	}

	if len(mod.term.Sessions) < 2 {
		t.Fatalf("expected >= 2 demo embedded sessions, got %d", len(mod.term.Sessions))
	}
	target := mod.term.Sessions[1]

	// 2. From LayoutCodeOnly + console mode -> switches to workspace & visible layout
	h.SetSidebarMode("console")
	mod.setWorkspaceLayoutMode(codews.LayoutCodeOnly)
	target.NeedsAttention = true
	target.AttentionKind = "bell"
	if !port.FocusTerminalSession(target.ID) {
		t.Fatalf("expected FocusTerminalSession(%q) to return true", target.ID)
	}
	if h.sidebarMode != "workspace" {
		t.Fatalf("expected sidebarMode=workspace, got %q", h.sidebarMode)
	}
	if mod.codeWS.Data.LayoutMode == codews.LayoutCodeOnly {
		t.Fatal("expected LayoutMode switched away from LayoutCodeOnly so terminal is visible")
	}
	if mod.term.ActiveSessionID != target.ID || mod.codeWS.ActiveTermID != target.ID {
		t.Fatalf("expected active session %q, got term=%q codeWS=%q",
			target.ID, mod.term.ActiveSessionID, mod.codeWS.ActiveTermID)
	}
	if target.NeedsAttention {
		t.Fatal("expected NeedsAttention cleared on focused embedded session")
	}

	// 3. Canvas layout -> raises target canvas window to top Z
	mod.setWorkspaceLayoutMode(codews.LayoutCanvas)
	mod.ensureCanvasSynced()
	if !port.FocusTerminalSession(target.ID) {
		t.Fatalf("expected FocusTerminalSession(%q) in Canvas layout to return true", target.ID)
	}
	if mod.term.ActiveSessionID != target.ID {
		t.Fatalf("expected ActiveSessionID=%q in Canvas, got %q", target.ID, mod.term.ActiveSessionID)
	}
	foundWin := false
	for _, w := range mod.codeWS.Data.Canvas.Windows {
		if w.Kind == "term" && w.SessionID == target.ID {
			foundWin = true
			if mod.codeWS.CanvasFocusedWinID != w.ID {
				t.Fatalf("expected CanvasFocusedWinID=%q, got %q", w.ID, mod.codeWS.CanvasFocusedWinID)
			}
			break
		}
	}
	if !foundWin {
		t.Fatalf("expected canvas window for session %q", target.ID)
	}

	// 4. Dock layout with TopMode="code" -> switches top session to TopMode="stack"
	mod.setWorkspaceLayoutMode(codews.LayoutDock)
	mod.ensureDockSynced()
	mod.assignDockSessionPlacement(target.ID, "top")
	mod.codeWS.Data.Dock.TopMode = "code"
	if !port.FocusTerminalSession(target.ID) {
		t.Fatalf("expected FocusTerminalSession(%q) in Dock layout to return true", target.ID)
	}
	if mod.codeWS.Data.Dock.TopMode != "stack" {
		t.Fatalf("expected Dock TopMode switched to stack, got %q", mod.codeWS.Data.Dock.TopMode)
	}
	if mod.term.ActiveSessionID != target.ID {
		t.Fatalf("expected ActiveSessionID=%q in Dock, got %q", target.ID, mod.term.ActiveSessionID)
	}
}

func TestCodeWorkspaceAwakeActivityProvider(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, false)
	var provider host.AwakeActivityProvider = mod

	// No embedded sessions -> idle
	if active, reason := provider.AwakeActivityReason(); active || reason != "" {
		t.Fatalf("expected idle AwakeActivityReason=(false, \"\"), got (%v, %q)", active, reason)
	}

	// Embedded session with running pane -> active ("terminal")
	pane := &embeddedTermPane{ID: "ep1", Running: true, Exited: false}
	mod.term.Sessions = []*embeddedTermSession{
		{
			ID:           "es1",
			ActivePaneID: "ep1",
			Panes:        map[string]*embeddedTermPane{"ep1": pane},
		},
	}
	if active, reason := provider.AwakeActivityReason(); !active || reason != "terminal" {
		t.Fatalf("expected running embedded session AwakeActivityReason=(true, \"terminal\"), got (%v, %q)", active, reason)
	}

	// Exited pane -> idle
	pane.Running = false
	pane.Exited = true
	if active, reason := provider.AwakeActivityReason(); active || reason != "" {
		t.Fatalf("expected exited embedded session AwakeActivityReason=(false, \"\"), got (%v, %q)", active, reason)
	}
}

func TestCodeWorkspaceEmbeddedTerminalGentleAlertRegressions(t *testing.T) {
	makeBackgroundSession := func(t *testing.T) (*Module, *stubCodeWSHost, *embeddedTermSession) {
		t.Helper()
		mod, h := newTestCodeWSModule(t, false)
		mod.setWorkspaceLayoutMode(codews.LayoutDock)
		mod.codeWS.Data.Dock.TopMode = "code" // Stacked terminals sit behind code editor
		p1 := &embeddedTermPane{ID: "ep-1", Running: true}
		s1 := &embeddedTermSession{
			ID:           "es-active",
			AutoTitle:    "Active",
			ActivePaneID: p1.ID,
			Panes:        map[string]*embeddedTermPane{p1.ID: p1},
			Activity:     "idle",
		}
		p2 := &embeddedTermPane{ID: "ep-2", Running: true}
		s2 := &embeddedTermSession{
			ID:           "es-bg",
			AutoTitle:    "Codex Agent",
			ActivePaneID: p2.ID,
			Panes:        map[string]*embeddedTermPane{p2.ID: p2},
			Activity:     "idle",
		}
		mod.term.Sessions = []*embeddedTermSession{s1, s2}
		mod.term.ActiveSessionID = s1.ID
		mod.codeWS.ActiveTermID = s1.ID
		mod.ensureDockSynced()
		mod.assignDockSessionPlacement(s2.ID, "top")
		mod.codeWS.Data.Dock.TopMode = "code"
		return mod, h, s2
	}

	t.Run("bel_and_osc_emit_gentle_reminder_with_click_focus", func(t *testing.T) {
		for _, mode := range []string{"bell", "notify"} {
			t.Run(mode, func(t *testing.T) {
				mod, h, bg := makeBackgroundSession(t)
				if mode == "bell" {
					mod.onTerminalPaneBell(bg.ID, "bell ring")
				} else {
					mod.onTerminalPaneNotify(bg.ID, "Codex", "Build finished")
				}
				if !bg.NeedsAttention || bg.AttentionKind != mode {
					t.Fatalf("expected NeedsAttention=true kind=%q, got attn=%v kind=%q", mode, bg.NeedsAttention, bg.AttentionKind)
				}
				if len(h.notifs) != 1 {
					t.Fatalf("expected 1 gentle reminder via host.Notify for %s, got %d", mode, len(h.notifs))
				}
				if len(h.toasts) != 0 {
					t.Fatalf("expected 0 duplicate direct host.Toast calls, got %d", len(h.toasts))
				}
				nf := h.notifs[0]
				if nf.ID != "term-alert-code_workspace-"+bg.ID || nf.ToastKind != "bell" || !nf.Silent || nf.OnClick == nil {
					t.Fatalf("unexpected notification spec for %s: %+v", mode, nf)
				}
				// Clicking notification focuses the stacked terminal and clears unread alert
				nf.OnClick()
				if mod.term.ActiveSessionID != bg.ID || bg.NeedsAttention || mod.codeWS.Data.Dock.TopMode != "stack" {
					t.Fatalf("OnClick did not focus stacked session: active=%q attn=%v topMode=%q",
						mod.term.ActiveSessionID, bg.NeedsAttention, mod.codeWS.Data.Dock.TopMode)
				}
			})
		}
	})

	t.Run("initial_ready_suppressed_and_acknowledged_ready_no_revival", func(t *testing.T) {
		mod, h, bg := makeBackgroundSession(t)

		// Brand-new session receiving initial Ready must NOT alert
		mod.onTerminalPaneTitle(bg.ID, "Codex | Ready")
		if bg.NeedsAttention || len(h.notifs) != 0 || bg.Activity != "idle" {
			t.Fatalf("initial Ready falsely alerted: attn=%v act=%q notifs=%d", bg.NeedsAttention, bg.Activity, len(h.notifs))
		}

		// Working -> Ready alerts once
		mod.onTerminalPaneTitle(bg.ID, "Codex | Working")
		mod.onTerminalPaneTitle(bg.ID, "Codex | Ready")
		if !bg.NeedsAttention || bg.AttentionKind != "ready" || len(h.notifs) != 1 {
			t.Fatalf("Working->Ready did not alert: attn=%v kind=%q notifs=%d", bg.NeedsAttention, bg.AttentionKind, len(h.notifs))
		}

		// Acknowledged Ready must NOT revive on repeated Ready title updates
		mod.markSessionSeen(bg)
		h.notifs = nil
		bg.LastAlertSoundAt = time.Time{}
		mod.onTerminalPaneTitle(bg.ID, "Codex (2) | Ready")
		if bg.NeedsAttention || len(h.notifs) != 0 || bg.Activity != "idle" {
			t.Fatalf("acknowledged Ready revived: attn=%v act=%q notifs=%d", bg.NeedsAttention, bg.Activity, len(h.notifs))
		}
	})

	t.Run("cjk_word_boundary_and_initial_approval_with_valid_i18n", func(t *testing.T) {
		mod, h, bg := makeBackgroundSession(t)

		for _, badTitle := range []string{"项目 | already", "项目 | abandoned", "✓ already"} {
			mod.onTerminalPaneTitle(bg.ID, badTitle)
			if bg.NeedsAttention || len(h.notifs) != 0 {
				t.Fatalf("title %q falsely alerted: attn=%v notifs=%d", badTitle, bg.NeedsAttention, len(h.notifs))
			}
		}

		mod.onTerminalPaneTitle(bg.ID, "项目 | 待确认")
		if !bg.NeedsAttention || bg.AttentionKind != "action_required" || len(h.notifs) != 1 {
			t.Fatalf("initial Chinese approval dropped: attn=%v kind=%q notifs=%d", bg.NeedsAttention, bg.AttentionKind, len(h.notifs))
		}
		if bg.AttentionReason == "" || strings.HasPrefix(bg.AttentionReason, "t_") {
			t.Fatalf("invalid i18n AttentionReason: %q", bg.AttentionReason)
		}
	})

	t.Run("idle_fallback_and_focused_typing_bell_filter", func(t *testing.T) {
		mod, h, bg := makeBackgroundSession(t)

		bg.NeedsAttention = true
		bg.AttentionKind = "idle"
		h.UpdateConfig(func(c *appcfg.Config) { c.Terminal.IdleAttentionFallback = false })
		if mod.hasVisibleTerminalAlert(bg) || mod.cardHasExplicitAlert(bg) {
			t.Fatal("idle alert should be hidden when IdleAttentionFallback=false")
		}
		h.UpdateConfig(func(c *appcfg.Config) { c.Terminal.IdleAttentionFallback = true })
		if !mod.hasVisibleTerminalAlert(bg) || !mod.cardHasExplicitAlert(bg) {
			t.Fatal("idle alert should be visible when IdleAttentionFallback=true")
		}

		// Focused session typing BEL within 1.2s is ignored
		mod.FocusTerminalSession(bg.ID)
		tt, _ := terminalFocusFixture(mod, bg)
		bg.activePane().ViewHandle.Focus()
		tt.Frame()
		h.notifs = nil
		bg.LastAlertSoundAt = time.Time{}
		bg.LastUserInputAt = time.Now()
		mod.onTerminalPaneBell(bg.ID, "typing bell")
		if bg.NeedsAttention || len(h.notifs) != 0 {
			t.Fatalf("focused typing BEL was not filtered: attn=%v notifs=%d", bg.NeedsAttention, len(h.notifs))
		}
	})
}

func TestCodeWorkspaceActiveTerminalTargetContract(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	var target host.ActiveTerminalTarget = mod

	ctx := target.ActiveTerminalContext()
	if !ctx.HasActive || ctx.SessionID == "" || ctx.WorkDir == "" {
		t.Fatalf("expected active workspace terminal context, got %+v", ctx)
	}
	sess := mod.workspaceActiveTerminalSession()
	before := len(sess.activePane().DemoLines)
	if err := target.PasteToActiveTerminal("/diff"); err != nil {
		t.Fatalf("PasteToActiveTerminal failed: %v", err)
	}
	if len(sess.activePane().DemoLines) != before+1 {
		t.Fatalf("expected /diff appended to active workspace pane DemoLines")
	}

	// Clearing workspace sessions keeps active folder WorkDir for new terminal launches while reporting HasActive=false
	mod.term.Sessions = nil
	mod.codeWS.ActiveTermID = ""
	emptyCtx := target.ActiveTerminalContext()
	if emptyCtx.HasActive {
		t.Fatalf("expected HasActive=false with no workspace terminals, got %+v", emptyCtx)
	}
	if emptyCtx.WorkDir == "" {
		t.Fatalf("expected fallback WorkDir from active workspace folder, got %+v", emptyCtx)
	}
	if err := target.PasteToActiveTerminal("/diff"); err == nil {
		t.Fatalf("expected PasteToActiveTerminal error when workspace has no active terminal")
	}
}

func TestCodeEditorTabModifiedCacheAndMarkdownText(t *testing.T) {
	tab := &codeEditorTab{
		Path:    "README.md",
		Name:    "README.md",
		OrigBuf: editor.NewBuffer("hello\n"),
		EditBuf: editor.NewBuffer("hello\n"),
	}
	if tab.modified() {
		t.Fatal("expected clean tab to report modified=false")
	}
	if !tab.cachedDirtyValid || tab.cachedDirty {
		t.Fatal("expected cachedDirtyValid=true and cachedDirty=false after first check")
	}
	if tab.markdownText() != "hello\n" || !tab.cachedMarkdownValid {
		t.Fatal("expected markdownText cache populated")
	}

	// Simulate restored draft via Set (EditBuf.Modified() stays false, version bumps).
	tab.EditBuf.Set("hello draft\n")
	if !tab.modified() {
		t.Fatal("expected modified=true after EditBuf.Set differs from OrigBuf")
	}
	if tab.markdownText() != "hello draft\n" {
		t.Fatalf("expected updated markdownText, got %q", tab.markdownText())
	}

	// Simulate Reset back to clean text.
	tab.EditBuf.Reset("hello\n")
	if tab.modified() {
		t.Fatal("expected modified=false after EditBuf.Reset matches OrigBuf")
	}
	// Simulate Reset to dirty text (mirrors draft test flow).
	tab.EditBuf.Reset("changed via reset\n")
	if !tab.modified() {
		t.Fatal("expected modified=true after EditBuf.Reset differs from OrigBuf")
	}
}

func TestCodeWorkspaceDebouncedSaveAndQuitFlush(t *testing.T) {
	dataDir := t.TempDir()
	h := newStubCodeWSHost(dataDir, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	var mu sync.Mutex
	saveCount := 0
	var lastSavedWidth float32
	mod.codeWS.wsSaveFn = func(p string, st codews.CodeWorkspaceState) error {
		mu.Lock()
		saveCount++
		lastSavedWidth = st.SidebarWidth
		mu.Unlock()
		return codews.SaveStateAtomic(p, st)
	}

	// Continuous sidebar drag updates should debounce and NOT enqueue immediate saves.
	mod.SetSidebarWidth(280)
	mod.SetSidebarWidth(300)
	mod.SetSidebarWidth(320)
	if mod.wsSaveDueNano.Load() == 0 {
		t.Fatal("expected pending debounced workspace save deadline after SetSidebarWidth")
	}
	mu.Lock()
	beforeFlush := saveCount
	mu.Unlock()
	if beforeFlush != 0 {
		t.Fatalf("expected 0 immediate disk saves during drag debounce, got %d", beforeFlush)
	}

	// BeforeQuit must cancel the pending debounce timer and flush the latest width synchronously.
	if b := mod.BeforeQuit(false); b != nil {
		t.Fatalf("unexpected QuitBlocker: %+v", b)
	}
	if mod.wsSaveDueNano.Load() != 0 {
		t.Fatal("expected debounced workspace save deadline cleared after BeforeQuit flush")
	}
	mu.Lock()
	gotCount := saveCount
	gotWidth := lastSavedWidth
	mu.Unlock()
	if gotCount == 0 || gotWidth != 320 {
		t.Fatalf("expected synced save with SidebarWidth=320, got count=%d width=%v", gotCount, gotWidth)
	}
}

func TestCodeWorkspaceSortedFoldersCacheAndNeedsUITick(t *testing.T) {
	dataDir := t.TempDir()
	h := newStubCodeWSHost(dataDir, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f2", Name: "proj10", Path: filepath.Join(dataDir, "proj10")},
		{ID: "f1", Name: "proj2", Path: filepath.Join(dataDir, "proj2")},
	}
	mod.codeWS.Data.FolderSortMode = codews.FolderSortNameAsc

	first := mod.sortedCodeFolders()
	if len(first) != 2 || first[0].ID != "f1" || first[1].ID != "f2" {
		t.Fatalf("unexpected initial sorted folders: %+v", first)
	}
	// Direct mutation without bumping WorkspaceRevision must still invalidate cache via fingerprint.
	mod.codeWS.Data.Folders[0].Pinned = true
	second := mod.sortedCodeFolders()
	if len(second) != 2 || second[0].ID != "f2" {
		t.Fatalf("expected pinned folder f2 promoted after direct mutation, got %+v", second)
	}

	// TickNeedChecker: idle module without open tabs, radar terminals, or due saves returns false.
	var checker host.TickNeedChecker = mod
	now := time.Now()
	if checker.NeedsUITick(now, 0) || checker.NeedsUITick(now, 3) {
		t.Fatal("expected idle Code Workspace module to report NeedsUITick=false")
	}
	// Debounced workspace save becomes due -> returns true.
	mod.wsSaveDueNano.Store(now.Add(-time.Millisecond).UnixNano())
	if !checker.NeedsUITick(now, 1) {
		t.Fatal("expected NeedsUITick=true when debounced workspace save is due")
	}
	mod.wsSaveDueNano.Store(0)

	// Open tab enables tick%3 == 0 disk poll check only.
	mod.codeWS.Tabs = []*codeEditorTab{{Path: filepath.Join(dataDir, "a.go"), Name: "a.go"}}
	mod.syncTickNeedFlags()
	if checker.NeedsUITick(now, 1) {
		t.Fatal("expected NeedsUITick=false on tick%3!=0 with only open tabs")
	}
	if !checker.NeedsUITick(now, 3) {
		t.Fatal("expected NeedsUITick=true on tick%3==0 with open tabs")
	}
}

func TestFindAllBufferByteMatches_ASCIIFastPathAndUnicode(t *testing.T) {
	got := findAllBufferByteMatches("Hello hello HELLO hElLo", "hello", false)
	if len(got) != 4 {
		t.Fatalf("expected 4 case-insensitive ASCII matches, got %+v", got)
	}
	if got[0] != [2]int{0, 5} || got[1] != [2]int{6, 11} || got[2] != [2]int{12, 17} || got[3] != [2]int{18, 23} {
		t.Fatalf("unexpected byte ranges: %+v", got)
	}

	// Non-overlapping leftmost-first semantics.
	nonOverlap := findAllBufferByteMatches("AAAA", "aa", false)
	if len(nonOverlap) != 2 || nonOverlap[0] != [2]int{0, 2} || nonOverlap[1] != [2]int{2, 4} {
		t.Fatalf("unexpected non-overlapping matches: %+v", nonOverlap)
	}

	// Non-ASCII fallback.
	uni := findAllBufferByteMatches("alpha 咖啡Beta 咖啡beta", "咖啡beta", false)
	if len(uni) != 2 {
		t.Fatalf("expected 2 Unicode case-insensitive matches, got %+v", uni)
	}
}

func TestGitFolderCachePrecomputedAndDerivedReviewLists(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	st := gitops.RepoStatus{
		IsRepo:   true,
		RepoRoot: `D:\code\repo`,
		Changes: []gitops.FileChange{
			{RelPath: "src/app.go", Code: "M", Staged: true, AddedLines: 10, RemovedLines: 2},
			{RelPath: "src/app.go", Code: "M", Staged: false, AddedLines: 3, RemovedLines: 1},
			{RelPath: "README.md", Code: "U", Staged: false, AddedLines: 5, RemovedLines: 0},
		},
	}
	entry := newGitFolderCacheEntry(`D:\code\repo`, st, time.Now())
	if entry.ChangedCount != 2 {
		t.Fatalf("expected ChangedCount=2 unique files, got %d", entry.ChangedCount)
	}
	if code, _ := mod.workspaceFileGitBadgeWithEntry(entry, "src/app.go"); code != "M" {
		t.Fatalf("expected M badge for src/app.go, got %q", code)
	}
	if code, _ := mod.workspaceFileGitBadgeWithEntry(entry, "SRC/APP.GO"); code != "M" {
		t.Fatalf("expected case-insensitive M badge for Windows repo, got %q", code)
	}

	rm := &gitReviewModalState{Status: st}
	rebuildGitReviewDerivedLists(rm)
	if len(rm.CachedStaged) != 1 || len(rm.CachedUnstaged) != 2 || rm.CachedTotalAdd != 18 || rm.CachedTotalDel != 3 {
		t.Fatalf("unexpected derived review lists: staged=%d unstaged=%d +%d -%d",
			len(rm.CachedStaged), len(rm.CachedUnstaged), rm.CachedTotalAdd, rm.CachedTotalDel)
	}
}

func TestSyncWorkspaceFoldersDoesNotWriteTerminalWorkspacesJSON(t *testing.T) {
	mod, h := newTestCodeWSModule(t, false)
	folderDir := t.TempDir()
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "f_proj", Name: "workbench_repo", Path: folderDir},
	}
	mod.syncWorkspaceFoldersToTerminalProjects()

	if id := mod.matchWorkspaceFolderProjectID(folderDir); id == "" {
		t.Fatalf("expected in-memory folder project mapping to stay available for code_workspace")
	}
	termWSPath := filepath.Join(filepath.Dir(h.ConfigPath()), "terminal_workspaces.json")
	if _, err := os.Stat(termWSPath); !os.IsNotExist(err) {
		t.Fatalf("code_workspace must not create or mutate native terminal's %s (err=%v)", termWSPath, err)
	}
}

func TestCodeEditorTypingUpdatesVSCodeTabDirtyIndicatorAndMinimap(t *testing.T) {
	ui.TakeTurn(t)
	prevMM := uikit.EditorMinimapVisible()
	t.Cleanup(func() { uikit.BindEditorMinimap(prevMM, nil) })
	uikit.BindEditorMinimap(true, nil)

	mod, _ := newTestCodeWSModule(t, true)
	orig := "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"
	origBuf := editor.NewBuffer(orig)
	editBuf := editor.NewBuffer(orig)
	tab := &codeEditorTab{
		Path:        `D:\demo\hello.go`,
		Name:        "hello.go",
		RelPath:     "hello.go",
		SoftWrap:    true,
		OrigBuf:     origBuf,
		EditBuf:     editBuf,
		State:       &editor.State{Buffer: editBuf, DiffBase: origBuf, SoftWrap: true},
		DiskContent: orig,
		DiskLoaded:  true,
		Size:        int64(len(orig)),
	}
	mod.codeWS.Tabs = []*codeEditorTab{tab}
	mod.codeWS.ActiveTabPath = tab.Path
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.renderCodeWorkspaceEditorPane(p)
		})
	}, 960, 620)
	t.Cleanup(tt.Close)
	tt.Frame()

	unsavedLabel := i18n.Tf("t_codews_tab_unsaved_a11y", i18n.Args{"file": "hello.go"})
	if _, ok := tt.Find(unsavedLabel); ok {
		t.Fatalf("clean tab must not show unsaved label %q before editing", unsavedLabel)
	}
	if _, ok := tt.Find(i18n.T("t_editor_minimap_label")); !ok {
		t.Fatal("expected file minimap rendered alongside code editor")
	}

	// Focus editor and type a character -> tab unsaved indicator, primary Save button, and status bar must react immediately.
	edRect, ok := tt.Find("Code editor")
	if !ok {
		t.Fatal("expected Code editor rect")
	}
	tt.ClickAt(edRect.Center())
	tt.Type("x")
	tt.Frame()

	if !tab.modified() {
		t.Fatal("expected tab.modified() == true after typing")
	}
	if _, ok := tt.Find(unsavedLabel); !ok {
		t.Fatalf("expected VS Code unsaved tab label %q immediately after typing", unsavedLabel)
	}
	if !tt.HasText(i18n.T("t_codews_btn_save_file")) {
		t.Fatal("expected toolbar Save button highlighted with save-file label after typing")
	}
	if !tt.HasText(i18n.T("t_agents_raw_modified")) {
		t.Fatal("expected status bar modified indicator after typing")
	}

	// Save the file -> unsaved indicator clears immediately.
	mod.saveActiveCodeTab()
	tt.Frame()
	if tab.modified() {
		t.Fatal("expected tab.modified() == false after saveActiveCodeTab")
	}
	if _, ok := tt.Find(unsavedLabel); ok {
		t.Fatalf("expected unsaved tab label %q cleared after save", unsavedLabel)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads in code editor pane: %v", untracked)
	}
}

func TestGitReviewMaximizedRespectsTitleBarSafeTopAndExtDiffDefaultsSplit(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	for _, dims := range [][2]float32{{1280, 800}, {1080, 680}} {
		mod, h := newTestCodeWSModule(t, true)
		pal := uikit.PaletteFor(true)
		theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
		tt := ui.NewTesterWith(func() {
			ui.Current().SetTheme(theme)
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
			})
			h.Overlays().RenderAll(pal)
		}, dims[0], dims[1], ui.TesterOptions{Dark: true})
		t.Cleanup(tt.Close)

		folder := mod.codeWS.Data.Folders[0].Path
		mod.OpenGitReviewModal(folder)
		mod.gitUI.Review.Expanded = true
		mod.gitRev.Bump()
		tt.Advance(300 * time.Millisecond)
		tt.Frame()

		rect, ok := tt.Find(i18n.T("t_git_review_dialog_label"))
		if !ok {
			t.Fatalf("[%.0fx%.0f] expected Git Review dialog", dims[0], dims[1])
		}
		if rect.Y < 46 {
			t.Fatalf("[%.0fx%.0f] maximized Git Review dialog collided with 46px titlebar: rect=%+v", dims[0], dims[1], rect)
		}
		if rect.Y+rect.H > dims[1]+1 || rect.X+rect.W > dims[0]+1 {
			t.Fatalf("[%.0fx%.0f] maximized Git Review dialog overflowed window bounds: rect=%+v", dims[0], dims[1], rect)
		}
	}

	// External conflict diff modal defaults to Split layout so both old (deleted) and new lines are selectable/copyable.
	mod, _ := newTestCodeWSModule(t, true)
	tab := mod.activeCodeTab()
	if tab == nil {
		t.Fatal("expected active demo code tab")
	}
	tab.ExternalChanged = true
	tab.ExternalDiskContent = "package main\n// disk version\n"
	mod.openExternalDiffModalForTab(tab)
	if mod.cwsPower == nil || !mod.cwsPower.ExtDiffModal.Open || mod.cwsPower.ExtDiffModal.Diff == nil {
		t.Fatal("expected external diff modal open")
	}
	if mod.cwsPower.ExtDiffModal.Diff.Layout != editor.DiffSplit {
		t.Fatalf("expected external diff modal to default to editor.DiffSplit, got %v", mod.cwsPower.ExtDiffModal.Diff.Layout)
	}
}
