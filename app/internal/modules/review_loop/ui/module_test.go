package ui

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	reviewloop "agent_deck/internal/modules/review_loop"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubHost struct {
	host.HostContext
	mu              sync.Mutex
	services        *host.ServiceStore
	events          *uistore.EventBus
	overlays        *host.OverlayStack
	envs            []envscan.Environment
	updates         chan func()
	lastNavID       host.ModuleID
	lastNavArg      any
	lastToast       host.ToastSpec
	lastConfirm     host.ConfirmSpec
	confirmCalls    int
	skipAutoConfirm bool
	termPort        host.TerminalPort
}

type stubHookReceiver struct {
	coordPath   string
	ensureCalls int
	ensureErr   error
}

func (s *stubHookReceiver) EnsureHookReceiver() (string, error) {
	s.ensureCalls++
	return s.coordPath, s.ensureErr
}

func (s *stubHookReceiver) HookCoordFilePath() string {
	return s.coordPath
}

func newStubHost() *stubHost {
	return &stubHost{
		services: host.NewServiceStore(),
		events:   uistore.NewEventBus(),
		overlays: &host.OverlayStack{},
	}
}

func (h *stubHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	if h.updates != nil {
		select {
		case h.updates <- fn:
		default:
		}
		return
	}
	fn()
}

func (h *stubHost) drainUpdates() {
	if h.updates == nil {
		return
	}
	for {
		select {
		case fn := <-h.updates:
			fn()
		default:
			return
		}
	}
}
func (h *stubHost) Services() *host.ServiceStore        { return h.services }
func (h *stubHost) Events() *uistore.EventBus           { return h.events }
func (h *stubHost) Overlays() *host.OverlayStack        { return h.overlays }
func (h *stubHost) Hub() *storage.Hub                   { return nil }
func (h *stubHost) Writable() bool                      { return true }
func (h *stubHost) IsDemo() bool                        { return false }
func (h *stubHost) Config() appcfg.Config               { return appcfg.Config{} }
func (h *stubHost) Environments() []envscan.Environment { return h.envs }
func (h *stubHost) Terminal() host.TerminalPort { return h.termPort }
func (h *stubHost) Editor() host.EditorPort     { return nil }
func (h *stubHost) Navigate(id host.ModuleID, payload any) {
	h.mu.Lock()
	h.lastNavID = id
	h.lastNavArg = payload
	h.mu.Unlock()
}
func (h *stubHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.lastToast = spec
	h.mu.Unlock()
}
func (h *stubHost) Confirm(spec host.ConfirmSpec) {
	h.mu.Lock()
	h.lastConfirm = spec
	h.confirmCalls++
	skip := h.skipAutoConfirm
	h.mu.Unlock()
	if !skip && spec.OnConfirm != nil {
		spec.OnConfirm()
	}
}

func TestModuleMetadataAndOrchestrationPort(t *testing.T) {
	ui.TakeTurn(t)

	m := New()
	if m == nil {
		t.Fatal("New() returned nil")
	}
	if got := m.ID(); got != host.ModuleReviewLoop {
		t.Fatalf("ID() = %q, want %q", got, host.ModuleReviewLoop)
	}
	meta := m.Meta()
	if !meta.Hidden {
		t.Fatal("Meta().Hidden = false, want true")
	}
	if meta.LabelKey != "t_rl_module_name" {
		t.Fatalf("Meta().LabelKey = %q, want t_rl_module_name", meta.LabelKey)
	}
	if meta.DescKey != "t_rl_module_desc" {
		t.Fatalf("Meta().DescKey = %q, want t_rl_module_desc", meta.DescKey)
	}

	var port host.OrchestrationPanePort = m
	var mcpPort host.ReviewLoopMCPPort = m
	if port.AttentionBadgeCount() != 0 {
		t.Fatalf("initial AttentionBadgeCount() = %d, want 0", port.AttentionBadgeCount())
	}

	h := newStubHost()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	lookedUp, ok := host.LookupService[host.OrchestrationPanePort](h.Services())
	if !ok || lookedUp == nil {
		t.Fatal("OrchestrationPanePort not registered in host.Services()")
	}
	if lookedUp != port {
		t.Fatal("registered OrchestrationPanePort does not match module instance")
	}

	lookedUpMCP, ok := host.LookupService[host.ReviewLoopMCPPort](h.Services())
	if !ok || lookedUpMCP == nil {
		t.Fatal("ReviewLoopMCPPort not registered in host.Services()")
	}
	if lookedUpMCP != mcpPort {
		t.Fatal("registered ReviewLoopMCPPort does not match module instance")
	}

	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
}

func TestModuleCommandsOverlaysAndLifecycle(t *testing.T) {
	ui.TakeTurn(t)

	h := newStubHost()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	cmds := m.Commands()
	if len(cmds) < 2 {
		t.Fatalf("expected at least 2 commands, got %d", len(cmds))
	}
	cmds[0].Execute()
	if h.lastNavID != host.ModuleAssistant || h.lastNavArg != "orchestrate" {
		t.Fatalf("open command navigated to (%q, %v), want (%q, %q)", h.lastNavID, h.lastNavArg, host.ModuleAssistant, "orchestrate")
	}

	m.RegisterOverlays(h.Overlays())
	if h.Overlays().Len() != 3 {
		t.Fatalf("expected 3 registered overlays, got %d", h.Overlays().Len())
	}

	m.openCreateTaskModal()
	if !m.createModal.open {
		t.Fatal("expected createModal.open == true")
	}
	if !h.Overlays().HandleEscape() {
		t.Fatal("expected HandleEscape to close createModal")
	}
	if m.createModal.open {
		t.Fatal("expected createModal.open == false after escape")
	}

	m.openContextPacksModal()
	if !m.packsModal.open {
		t.Fatal("expected packsModal.open == true")
	}
	if !h.Overlays().HandleEscape() {
		t.Fatal("expected HandleEscape to close packsModal")
	}
	if m.packsModal.open {
		t.Fatal("expected packsModal.open == false after escape")
	}

	m.openHooksModal()
	if !m.hooksModal.open {
		t.Fatal("expected hooksModal.open == true")
	}
	if !h.Overlays().HandleEscape() {
		t.Fatal("expected HandleEscape to close hooksModal")
	}
	if m.hooksModal.open {
		t.Fatal("expected hooksModal.open == false after escape")
	}

	if err := m.BeforeStorageRestore(context.Background()); err != nil {
		t.Fatalf("BeforeStorageRestore error: %v", err)
	}
	m.AfterStorageRestore(nil)

	if blocker := m.BeforeQuit(false); blocker != nil {
		t.Fatalf("unexpected quit blocker: %+v", blocker)
	}
	if active, _ := m.AwakeActivityReason(); active {
		t.Fatal("expected idle AwakeActivityReason() == false")
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
}

func TestModuleAttentionCountAndChangeEvent(t *testing.T) {
	ui.TakeTurn(t)

	h := newStubHost()
	evCh := make(chan host.ReviewLoopChangedEvent, 8)
	unsub := uistore.Subscribe(h.Events(), func(ev host.ReviewLoopChangedEvent) {
		select {
		case evCh <- ev:
		default:
		}
	})
	defer unsub()

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	dir := t.TempDir()
	revBefore := m.Revision()
	task, err := m.eng().CreateTask(context.Background(), reviewloop.CreateTaskRequest{
		Title:       "Test Review Task",
		ProjectRoot: dir,
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask error: %v", err)
	}
	if m.Revision() <= revBefore {
		t.Fatalf("expected Revision() > %d after CreateTask, got %d", revBefore, m.Revision())
	}
	if got := m.AttentionBadgeCount(); got != 0 {
		t.Fatalf("planning task AttentionBadgeCount() = %d, want 0", got)
	}

	select {
	case ev := <-evCh:
		if ev.TaskID != task.ID {
			t.Fatalf("event TaskID = %q, want %q", ev.TaskID, task.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ReviewLoopChangedEvent")
	}
}

func TestOrchestrationPortSummariesSnippetMCPAndExternalEvents(t *testing.T) {
	ui.TakeTurn(t)

	h := newStubHost()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	dir := t.TempDir()
	task, err := m.eng().CreateTask(context.Background(), reviewloop.CreateTaskRequest{
		Title:        "Bridge & MCP Verification",
		ProjectRoot:  dir,
		UseWorktree:  false,
		DevModel:     "claude-sonnet-4-6",
		DevEffort:    "high",
		ReviewModel:  "gpt-5.3-codex",
		ReviewEffort: "medium",
	})
	if err != nil {
		t.Fatalf("CreateTask error: %v", err)
	}

	summaries := m.TaskSummaries()
	if len(summaries) != 1 || summaries[0].ID != task.ID || summaries[0].Title != task.Title {
		t.Fatalf("unexpected TaskSummaries(): %+v", summaries)
	}

	m.OpenTask(task.ID)
	if m.selectedTaskID != task.ID {
		t.Fatalf("OpenTask did not select task %q, got %q", task.ID, m.selectedTaskID)
	}
	if h.lastNavID != host.ModuleAssistant || h.lastNavArg != "orchestrate" {
		t.Fatalf("OpenTask navigated to (%q, %v), want (%q, %q)", h.lastNavID, h.lastNavArg, host.ModuleAssistant, "orchestrate")
	}

	if ok := m.SendSnippetToActiveTask("app/main.go", 10, 20, "func main() {}"); !ok {
		t.Fatal("SendSnippetToActiveTask returned false, want true")
	}
	if !m.drawerOpen || m.drawerTab != 0 {
		t.Fatalf("expected drawer open on Findings tab after SendSnippetToActiveTask, got open=%v tab=%d", m.drawerOpen, m.drawerTab)
	}
	snap, ok := m.eng().Snapshot(task.ID)
	if !ok || len(snap.Notes) != 1 || snap.Notes[0].File != "app/main.go" {
		t.Fatalf("expected injected DiffNote on active task, got %+v", snap.Notes)
	}

	// Verify ReviewLoopMCPPort operations.
	mcpPort, ok := host.LookupService[host.ReviewLoopMCPPort](h.Services())
	if !ok || mcpPort == nil {
		t.Fatal("ReviewLoopMCPPort missing")
	}
	if listRes, err := mcpPort.MCPListTasks(context.Background()); err != nil || listRes == nil {
		t.Fatalf("MCPListTasks failed: res=%v err=%v", listRes, err)
	}
	if getRes, err := mcpPort.MCPGetTask(context.Background(), task.ID); err != nil || getRes == nil {
		t.Fatalf("MCPGetTask failed: res=%v err=%v", getRes, err)
	}
	if findRes, err := mcpPort.MCPListFindings(context.Background(), task.ID, 0); err != nil || findRes == nil {
		t.Fatalf("MCPListFindings failed: res=%v err=%v", findRes, err)
	}
	if decRes, err := mcpPort.MCPRecordDecision(context.Background(), task.ID, "Keep read-only review strict"); err != nil || decRes == nil {
		t.Fatalf("MCPRecordDecision failed: res=%v err=%v", decRes, err)
	}

	// Verify AgentProgramHookEvent & TerminalProgramStatusEvent mark attention when matching WorkDir.
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "antigravity_cli",
		EventName: "PermissionRequest",
		State:     "waiting",
		WorkDir:   dir,
	})
	if m.AttentionBadgeCount() != 1 {
		t.Fatalf("expected AttentionBadgeCount() == 1 after matching hook waiting event, got %d", m.AttentionBadgeCount())
	}
	m.eng().MarkTaskRead(task.ID)
	uistore.Publish(h.Events(), host.TerminalProgramStatusEvent{
		AgentID: "codex",
		State:   "done",
		WorkDir: dir,
	})
	if m.AttentionBadgeCount() != 1 {
		t.Fatalf("expected AttentionBadgeCount() == 1 after matching terminal done event, got %d", m.AttentionBadgeCount())
	}
}

func TestExtractFileFromUnifiedPatch(t *testing.T) {
	t.Parallel()

	patch := strings.Join([]string{
		"diff --git a/foo.go b/foo.go",
		"index 1111111..2222222 100644",
		"--- a/foo.go",
		"+++ b/foo.go",
		"@@ -1,3 +1,3 @@",
		" package demo",
		"-const v = 1",
		"+const v = 2",
		" func ok() {}",
		"diff --git a/bar.go b/bar.go",
		"--- a/bar.go",
		"+++ b/bar.go",
		"@@ -1 +1,2 @@",
		" package demo",
		"+func added() {}",
	}, "\n")

	oldTxt, newTxt, ok := extractFileFromUnifiedPatch(patch, "foo.go")
	if !ok {
		t.Fatal("expected foo.go patch match")
	}
	if want := "package demo\nconst v = 1\nfunc ok() {}"; oldTxt != want {
		t.Fatalf("oldTxt = %q, want %q", oldTxt, want)
	}
	if want := "package demo\nconst v = 2\nfunc ok() {}"; newTxt != want {
		t.Fatalf("newTxt = %q, want %q", newTxt, want)
	}

	if _, _, ok := extractFileFromUnifiedPatch(patch, "missing.go"); ok {
		t.Fatal("expected missing.go not to match")
	}
}

func TestReviewLoopHeadlessRenderAndModalsZeroUntracked(t *testing.T) {
	ui.TakeTurn(t)
	old := i18n.Active()
	defer i18n.SetActive(old)
	i18n.SetActive("zh-Hans")

	h := newStubHost()
	h.updates = make(chan func(), 64)
	h.envs = []envscan.Environment{
		{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", Available: true, IsPrimary: true},
		{ID: "wsl:Ubuntu-24.04:ssx", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL · Ubuntu-24.04", Available: true},
	}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	h.drainUpdates()
	m.engine.SetEnvironments(h.envs)
	h.drainUpdates()
	m.RegisterOverlays(h.Overlays())
	defer func() { _ = m.Shutdown(context.Background()) }()

	p := uikit.SoftLightPalette()
	mount := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uikit.FontFamilyForLocale(appcfg.FontRounded, "zh-Hans"), p.FS(12)))
		ui.Show(mount.Get, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
				ui.Column().Style(s.Width(220), s.Height(s.Fill), s.Background(p.SurfaceSub)).Children(func() {
					m.RenderRail(p)
				})
				ui.Column().Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0)).Children(func() {
					m.RenderMain(p)
				})
			})
			h.Overlays().RenderAll(p)
		})
	}, 1280, 780, ui.TesterOptions{Dark: p.Dark})
	defer func() { mount.Set(false); tt.Close() }()

	// 1. Empty state renders cleanly.
	h.drainUpdates()
	tt.Frame()
	if txt := strings.Join(tt.Texts(), "\n"); !strings.Contains(txt, i18n.T("t_rl_empty_title")) {
		t.Fatalf("expected empty title in initial frame, got:\n%s", txt)
	}

	// 2. Create a task and select it; verify active workspace + diff drawer tabs.
	task, err := m.engine.CreateTask(context.Background(), reviewloop.CreateTaskRequest{
		Title:       "Headless UI Render Check",
		ProjectRoot: t.TempDir(),
		DevEnvID:    "windows",
		ReviewEnvID: "windows",
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	saveShot := func(name string) {
		shotDir := strings.TrimSpace(os.Getenv("AGENT_DECK_SHOT_DIR"))
		if shotDir == "" {
			return
		}
		for range 24 {
			tt.Frame()
		}
		_ = os.MkdirAll(shotDir, 0o755)
		if img := tt.Image(); img != nil {
			if f, ferr := os.Create(filepath.Join(shotDir, name)); ferr == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}

	h.drainUpdates()
	m.selectTask(task.ID)
	m.drawerOpen = true
	m.drawerTab = 0
	m.bumpAll()
	h.drainUpdates()
	tt.Frame()
	saveShot("orch_main_findings.png")
	m.drawerTab = 1
	m.diffRev.Bump()
	h.drainUpdates()
	tt.Frame()
	saveShot("orch_main_diff.png")

	// 3. Open and render all three modals (Create Task + Context Packs + Terminal Hooks).
	m.openCreateTaskModal()
	if m.createModal.contextPackID != "" {
		t.Fatalf("expected createModal default contextPackID == \"\", got %q", m.createModal.contextPackID)
	}
	h.drainUpdates()
	tt.Frame()
	if txt := strings.Join(tt.Texts(), "\n"); !strings.Contains(txt, i18n.T("t_rl_pack_auto_match")) {
		t.Fatalf("expected auto-match context pack chip in Create Task modal, got:\n%s", txt)
	}
	saveShot("orch_create_modal.png")
	h.Overlays().HandleEscape()
	h.drainUpdates()
	tt.Frame()

	m.openContextPacksModal()
	h.drainUpdates()
	tt.Frame()
	h.Overlays().HandleEscape()
	h.drainUpdates()
	tt.Frame()

	m.openHooksModal()
	h.drainUpdates()
	tt.Frame()
	saveShot("orch_hooks_modal.png")
	h.Overlays().HandleEscape()
	h.drainUpdates()
	tt.Frame()

	if len(tt.Untracked()) != 0 {
		t.Errorf("unexpected untracked reactive reads in review_loop/ui: %v", tt.Untracked())
	}
}

func TestSendSnippetProjectScopedRouting(t *testing.T) {
	ui.TakeTurn(t)

	h := newStubHost()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	dirA := t.TempDir()
	dirB := t.TempDir()
	dirOther := t.TempDir()

	taskA, err := m.eng().CreateTask(context.Background(), reviewloop.CreateTaskRequest{
		Title:       "Project A Task",
		ProjectRoot: dirA,
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask A: %v", err)
	}
	taskB, err := m.eng().CreateTask(context.Background(), reviewloop.CreateTaskRequest{
		Title:       "Project B Task",
		ProjectRoot: dirB,
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask B: %v", err)
	}

	m.selectTask(taskA.ID)

	// Unrelated project directory must be rejected and never leak into Project A or B.
	if ok := m.SendSnippetToActiveTask(filepath.Join(dirOther, "secret.go"), 1, 5, "secret()"); ok {
		t.Fatal("SendSnippetToActiveTask accepted file from unrelated project directory, want false")
	}
	if snapA, ok := m.eng().Snapshot(taskA.ID); !ok || len(snapA.Notes) != 0 {
		t.Fatalf("expected 0 notes on taskA after rejected snippet, got %+v", snapA.Notes)
	}
	if snapB, ok := m.eng().Snapshot(taskB.ID); !ok || len(snapB.Notes) != 0 {
		t.Fatalf("expected 0 notes on taskB after rejected snippet, got %+v", snapB.Notes)
	}

	// File belonging to Project B while Project A is selected must route cleanly to taskB.
	if ok := m.SendSnippetToActiveTask(filepath.Join(dirB, "pkg", "b.go"), 12, 18, "func b() {}"); !ok {
		t.Fatal("SendSnippetToActiveTask returned false for matching project B file, want true")
	}
	if m.selectedTaskID != taskB.ID {
		t.Fatalf("selectedTaskID = %q, want %q", m.selectedTaskID, taskB.ID)
	}
	if snapA, ok := m.eng().Snapshot(taskA.ID); !ok || len(snapA.Notes) != 0 {
		t.Fatalf("expected 0 notes on taskA after routing to taskB, got %+v", snapA.Notes)
	}
	snapB, ok := m.eng().Snapshot(taskB.ID)
	if !ok || len(snapB.Notes) != 1 || snapB.Notes[0].File != "pkg/b.go" {
		t.Fatalf("expected note routed to taskB with relative file pkg/b.go, got %+v", snapB.Notes)
	}

	// Verify Windows <-> WSL /mnt/<drive> path normalization without prefix collisions.
	if !pathWithinRoot("/mnt/d/code/proj_a/src/main.go", `D:\code\proj_a`) {
		t.Fatal("expected /mnt/d/code/proj_a/src/main.go to match D:\\code\\proj_a")
	}
	if pathWithinRoot("/mnt/d/code/proj_a2/src/main.go", `D:\code\proj_a`) {
		t.Fatal("expected sibling directory /mnt/d/code/proj_a2 not to match D:\\code\\proj_a")
	}
	if !pathWithinRoot(`\\wsl.localhost\Ubuntu-24.04\mnt\d\code\proj_a\a.go`, `D:\code\proj_a`) {
		t.Fatal("expected WSL UNC /mnt/d path to match Windows drive root")
	}
}

func TestPerTaskNoteDraftsIsolation(t *testing.T) {
	ui.TakeTurn(t)

	h := newStubHost()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	taskA, err := m.eng().CreateTask(context.Background(), reviewloop.CreateTaskRequest{
		Title:       "Draft Task A",
		ProjectRoot: t.TempDir(),
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask A: %v", err)
	}
	taskB, err := m.eng().CreateTask(context.Background(), reviewloop.CreateTaskRequest{
		Title:       "Draft Task B",
		ProjectRoot: t.TempDir(),
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask B: %v", err)
	}

	m.selectTask(taskA.ID)
	m.noteFile = "internal/a.go"
	m.noteLine = "42"
	m.noteBody = "Check nil pointer"

	// Switching to Task B must clear active note inputs cleanly without leaking Task A's draft.
	m.selectTask(taskB.ID)
	if m.noteFile != "" || m.noteLine != "" || m.noteBody != "" {
		t.Fatalf("expected clean note draft on taskB, got (%q, %q, %q)", m.noteFile, m.noteLine, m.noteBody)
	}

	m.noteFile = "internal/b.go"
	m.noteLine = "18"
	m.noteBody = "Avoid allocation"

	// Switching back to Task A restores Task A's exact note draft.
	m.selectTask(taskA.ID)
	if m.noteFile != "internal/a.go" || m.noteLine != "42" || m.noteBody != "Check nil pointer" {
		t.Fatalf("taskA note draft not restored: got (%q, %q, %q)", m.noteFile, m.noteLine, m.noteBody)
	}

	// Switching back to Task B restores Task B's exact note draft.
	m.selectTask(taskB.ID)
	if m.noteFile != "internal/b.go" || m.noteLine != "18" || m.noteBody != "Avoid allocation" {
		t.Fatalf("taskB note draft not restored: got (%q, %q, %q)", m.noteFile, m.noteLine, m.noteBody)
	}
}

func TestCreateTaskModalDefaultsToAutoMatchPack(t *testing.T) {
	ui.TakeTurn(t)

	h := newStubHost()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	if err := m.eng().SaveContextPack(reviewloop.ContextPack{
		Name:           "Custom Pack",
		ProjectPattern: "*custom*",
		GoalPrefix:     "Follow custom rules",
		Enabled:        true,
	}); err != nil {
		t.Fatalf("SaveContextPack: %v", err)
	}

	m.openCreateTaskModal()
	if !m.createModal.open {
		t.Fatal("expected createModal.open == true")
	}
	if m.createModal.contextPackID != "" {
		t.Fatalf("expected createModal.contextPackID == \"\" (auto-match), got %q", m.createModal.contextPackID)
	}
}

func TestPauseWorktreeConfirmAndTerminalHookEnv(t *testing.T) {
	ui.TakeTurn(t)

	h := newStubHost()
	h.skipAutoConfirm = true
	wslEnv := envscan.Environment{
		ID:        "wsl:Ubuntu-24.04:ssx",
		Kind:      envscan.KindWSL,
		Distro:    "Ubuntu-24.04",
		Label:     "WSL · Ubuntu-24.04",
		Available: true,
	}
	h.envs = []envscan.Environment{wslEnv}

	var gotLaunch host.TerminalLaunchRequest
	h.termPort = host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		gotLaunch = req
		return nil
	})
	hr := &stubHookReceiver{coordPath: `C:\Users\ssx\AppData\Local\AgentDeck\hook_coord.json`}
	host.RegisterService[host.HookReceiverPort](h.Services(), hr)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	task := reviewloop.Task{
		ID:          "task-42",
		Title:       "Pause & Terminal Test",
		ProjectRoot: `D:\code\proj`,
		Branch:      "feat/review-loop",
		DevEnvID:    wslEnv.ID,
		DevAgent:    reviewloop.DefaultDevAgent,
	}

	m.pauseTaskWorktreeConfirm(task)
	if h.confirmCalls != 1 {
		t.Fatalf("expected 1 confirm dialog call, got %d", h.confirmCalls)
	}
	if h.lastConfirm.Title != i18n.T("t_rl_confirm_pause_title") {
		t.Fatalf("confirm title = %q, want %q", h.lastConfirm.Title, i18n.T("t_rl_confirm_pause_title"))
	}
	if !strings.Contains(h.lastConfirm.Message, "feat/review-loop") {
		t.Fatalf("confirm message %q missing branch name", h.lastConfirm.Message)
	}

	m.openTaskInTerminal(task)
	if gotLaunch.ExtraEnv["AGENT_DECK_SESSION_ID"] != "rl-task-42" {
		t.Fatalf("AGENT_DECK_SESSION_ID = %q, want rl-task-42", gotLaunch.ExtraEnv["AGENT_DECK_SESSION_ID"])
	}
	if gotLaunch.ExtraEnv["AGENT_DECK_WORK_DIR"] != `D:\code\proj` {
		t.Fatalf("AGENT_DECK_WORK_DIR = %q, want D:\\code\\proj", gotLaunch.ExtraEnv["AGENT_DECK_WORK_DIR"])
	}
	if gotLaunch.ExtraEnv["AGENT_DECK_HOOK_COORD_FILE"] != "/mnt/c/Users/ssx/AppData/Local/AgentDeck/hook_coord.json" {
		t.Fatalf("AGENT_DECK_HOOK_COORD_FILE = %q, want WSL translated path", gotLaunch.ExtraEnv["AGENT_DECK_HOOK_COORD_FILE"])
	}
}
