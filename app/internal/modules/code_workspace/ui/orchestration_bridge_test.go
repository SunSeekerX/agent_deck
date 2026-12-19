package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubOrchestrationBridgePort struct {
	rev           uint64
	tasks         []host.ReviewLoopTaskSummary
	openedTaskIDs []string
	sentFile      string
	sentStart     int
	sentEnd       int
	sentSnippet   string
	sendResult    bool
	sendCount     int
}

func (p *stubOrchestrationBridgePort) RenderRail(uikit.Palette) {}
func (p *stubOrchestrationBridgePort) RenderMain(uikit.Palette) {}
func (p *stubOrchestrationBridgePort) AttentionBadgeCount() int {
	n := 0
	for _, t := range p.tasks {
		if t.NeedsAttention {
			n++
		}
	}
	return n
}
func (p *stubOrchestrationBridgePort) Revision() uint64 { return p.rev }
func (p *stubOrchestrationBridgePort) TaskSummaries() []host.ReviewLoopTaskSummary {
	out := make([]host.ReviewLoopTaskSummary, len(p.tasks))
	copy(out, p.tasks)
	return out
}
func (p *stubOrchestrationBridgePort) OpenTask(taskID string) {
	p.openedTaskIDs = append(p.openedTaskIDs, taskID)
}
func (p *stubOrchestrationBridgePort) SendSnippetToActiveTask(file string, lineStart, lineEnd int, snippet string) bool {
	p.sendCount++
	p.sentFile = file
	p.sentStart = lineStart
	p.sentEnd = lineEnd
	p.sentSnippet = snippet
	return p.sendResult
}

func TestOrchestrationBridgeHiddenWhenServiceAbsent(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	dir := t.TempDir()
	f1 := filepath.Join(dir, "main.go")
	_ = os.WriteFile(f1, []byte("package main\nfunc main() {}\n"), 0644)

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f1"
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly
	mod.openWorkspaceFile(f1)

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(260), s.Height(s.Fill), s.NoShrink(true)).Children(func() {
				mod.RenderSidebar(pal)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
			})
		})
	}, 1280, 760, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	if tt.HasText(i18n.T("t_rl_ws_send_to_task")) {
		t.Fatal("expected Send to Task button hidden when OrchestrationPanePort is absent")
	}
	if tt.HasText(i18n.Tf("t_rl_ws_tasks_title", i18n.Args{"count": 0})) {
		t.Fatal("expected Orchestrate Tasks section hidden when OrchestrationPanePort is absent")
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads, got %v", got)
	}
}

func TestOrchestrationBridgeSidebarTasksAndEventRefresh(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	dir := t.TempDir()
	otherDir := t.TempDir()

	mod, h := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f1"

	orch := &stubOrchestrationBridgePort{
		rev: 1,
		tasks: []host.ReviewLoopTaskSummary{
			{ID: "t-dev", Title: "Dev feature", ProjectRoot: dir, Branch: "feat/dev", Status: "developing", Round: 1, MaxRounds: 3},
			{ID: "t-triage", Title: "Fix auth race", ProjectRoot: dir, Branch: "fix/auth", Status: "triage", Round: 2, MaxRounds: 3, FindingP0: 1, FindingP1: 2, NeedsAttention: true},
			{ID: "t-ready", Title: "Polish cache", ProjectRoot: dir, Branch: "feat/cache", Status: "ready_to_merge", Round: 1, MaxRounds: 3, NeedsAttention: true},
			{ID: "t-err", Title: "Retry 429 limit", ProjectRoot: dir, Branch: "fix/429", Status: "blocked_429", Round: 1, MaxRounds: 3, NeedsAttention: true},
			{ID: "t-fifth", Title: "Low priority fifth", ProjectRoot: dir, Branch: "chore/fifth", Status: "paused", Round: 1, MaxRounds: 3},
			{ID: "t-merged", Title: "Already merged", ProjectRoot: dir, Branch: "feat/done", Status: "merged", Round: 2, MaxRounds: 3},
			{ID: "t-other", Title: "Other repo task", ProjectRoot: otherDir, Branch: "feat/other", Status: "awaiting_input", Round: 1, MaxRounds: 3, NeedsAttention: true},
		},
	}
	host.ProvideService[host.OrchestrationPanePort](h, orch)

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(260), s.Height(s.Fill)).Children(func() {
			mod.RenderSidebar(pal)
		})
	}, 320, 760, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	// 5 active tasks match workspace folder (merged & other-repo excluded), capped at 4 most urgent rows.
	wantHeader := i18n.Tf("t_rl_ws_tasks_title", i18n.Args{"count": 5})
	if !tt.HasText(wantHeader) {
		t.Fatalf("expected header %q in sidebar, texts=%v", wantHeader, tt.Texts())
	}
	for _, mustShow := range []string{"Retry 429 limit", "Fix auth race", "Polish cache", "Dev feature", "R2/3", "fix/auth", "P0:1", "P1:2"} {
		if !tt.HasText(mustShow) {
			t.Fatalf("expected %q in sidebar tasks, texts=%v", mustShow, tt.Texts())
		}
	}
	for _, mustHide := range []string{"Low priority fifth", "Already merged", "Other repo task"} {
		if tt.HasText(mustHide) {
			t.Fatalf("did not expect %q in capped workspace-matched sidebar tasks", mustHide)
		}
	}

	if err := tt.Click("Fix auth race"); err != nil {
		t.Fatalf("click task row failed: %v", err)
	}
	tt.Frame()
	if len(orch.openedTaskIDs) != 1 || orch.openedTaskIDs[0] != "t-triage" {
		t.Fatalf("openedTaskIDs = %v, want [t-triage]", orch.openedTaskIDs)
	}

	// Publishing ReviewLoopChangedEvent dynamically refreshes via orchRev (even if port Revision stays constant).
	orch.tasks = []host.ReviewLoopTaskSummary{
		{ID: "t-other", Title: "Fallback active task", ProjectRoot: otherDir, Branch: "feat/fallback", Status: "awaiting_input", Round: 1, MaxRounds: 3, NeedsAttention: true},
	}
	uistore.Publish(h.Events(), host.ReviewLoopChangedEvent{TaskID: "t-other", AttentionCount: 1})
	tt.Frame()

	if !tt.HasText(i18n.Tf("t_rl_ws_tasks_title", i18n.Args{"count": 1})) {
		t.Fatalf("expected updated count (1) after ReviewLoopChangedEvent, texts=%v", tt.Texts())
	}
	if !tt.HasText("Fallback active task") {
		t.Fatalf("expected fallback active task when no tasks match workspace folders, texts=%v", tt.Texts())
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads, got %v", got)
	}
}

func TestOrchestrationBridgeSendSnippetToTask(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	dir := t.TempDir()
	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf("line_%02d := %d", i, i))
	}
	src := strings.Join(lines, "\n") + "\n"
	fPath := filepath.Join(dir, "sample.go")
	_ = os.WriteFile(fPath, []byte(src), 0644)

	mod, h := newTestCodeWSModule(t, false)
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "f1", Name: "repo", Path: dir}}
	mod.codeWS.Data.ActiveFolderID = "f1"
	mod.codeWS.Data.LayoutMode = codews.LayoutCodeOnly
	mod.openWorkspaceFile(fPath)

	orch := &stubOrchestrationBridgePort{rev: 1, sendResult: true}
	host.ProvideService[host.OrchestrationPanePort](h, orch)

	tab := mod.activeCodeTab()
	if tab == nil || tab.State == nil || tab.EditBuf == nil {
		t.Fatal("expected active code tab with state and buffer")
	}

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1024, 680, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	tt.Frame()

	sendLbl := i18n.T("t_rl_ws_send_to_task")
	if !tt.HasText(sendLbl) {
		t.Fatalf("expected %q button in active editor toolbar, texts=%v", sendLbl, tt.Texts())
	}

	// 1. Selected text mode: select lines 2..3.
	startOff := strings.Index(src, "line_02")
	endOff := strings.Index(src, "line_04")
	tab.State.Select(startOff, endOff)

	if err := tt.Click(sendLbl); err != nil {
		t.Fatalf("click Send to Task failed: %v", err)
	}
	tt.Frame()

	if orch.sendCount != 1 {
		t.Fatalf("sendCount = %d, want 1", orch.sendCount)
	}
	if orch.sentFile != fPath {
		t.Fatalf("sentFile = %q, want %q", orch.sentFile, fPath)
	}
	if orch.sentStart != 2 || orch.sentEnd != 3 {
		t.Fatalf("sent lines = %d..%d, want 2..3", orch.sentStart, orch.sentEnd)
	}
	if orch.sentSnippet != "line_02 := 2\nline_03 := 3" {
		t.Fatalf("sentSnippet = %q", orch.sentSnippet)
	}
	h.mu.Lock()
	if len(h.toasts) != 1 || h.toasts[0].Description != i18n.T("t_rl_ws_sent_to_task") || h.toasts[0].Kind != "success" {
		t.Fatalf("unexpected success toast: %+v", h.toasts)
	}
	h.mu.Unlock()

	// 2. Cursor +/- 5 lines fallback mode (no selection): cursor at line 10 -> lines 5..15.
	line10Off := strings.Index(src, "line_10")
	tab.State.Select(line10Off, line10Off)
	orch.sendResult = false

	if err := tt.Click(sendLbl); err != nil {
		t.Fatalf("second click Send to Task failed: %v", err)
	}
	tt.Frame()

	if orch.sentStart != 5 || orch.sentEnd != 15 {
		t.Fatalf("cursor fallback lines = %d..%d, want 5..15", orch.sentStart, orch.sentEnd)
	}
	if !strings.HasPrefix(orch.sentSnippet, "line_05 := 5\n") || !strings.HasSuffix(orch.sentSnippet, "\nline_15 := 15") {
		t.Fatalf("unexpected cursor fallback snippet: %q", orch.sentSnippet)
	}
	h.mu.Lock()
	if len(h.toasts) != 2 || h.toasts[1].Description != i18n.T("t_rl_ws_no_active_task") || h.toasts[1].Kind != "warning" {
		t.Fatalf("unexpected no-active-task toast: %+v", h.toasts)
	}
	h.mu.Unlock()

	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads, got %v", got)
	}
}
