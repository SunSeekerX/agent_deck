package ui

import (
	"context"
	"database/sql"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agentrpc"
	gitops "agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	reviewloop "agent_deck/internal/modules/review_loop"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

var (
	_ host.Feature               = (*Module)(nil)
	_ host.OrchestrationPanePort = (*Module)(nil)
	_ host.ReviewLoopMCPPort     = (*Module)(nil)
	_ host.OverlayProvider       = (*Module)(nil)
	_ host.LifecycleHook         = (*Module)(nil)
	_ host.StorageLifecycleHook  = (*Module)(nil)
	_ host.CommandProvider       = (*Module)(nil)
	_ host.AwakeActivityProvider = (*Module)(nil)
)

const streamCoalesceInterval = 35 * time.Millisecond

type markdownOptionsCacheKey struct {
	dark          bool
	presetID      string
	locale        string
	monoFont      string
	fontScale     float32
	fontWeight    int
	monoWeight    int
	controlRadius float32
}

type noteDraft struct {
	file string
	line string
	body string
}

type createTaskModalState struct {
	open            bool
	submitting      bool
	errMsg          string
	title           string
	projectRoot     string
	useWorktree     bool
	materializeDeps bool
	baseRef         string
	devEnvID        string
	devModel        string
	devEffort       string
	reviewEnvID     string
	reviewModel     string
	reviewEffort    string
	contextPackID   string
	autoReviewLoop  bool
	initialPrompt   string
	formSerial      uint64
}

type hooksModalState struct {
	open      bool
	loading   bool
	busyEnvID string
	errMsg    string
	statuses  []agentrpc.HookInstallStatus
	serial    uint64
}

type contextPacksModalState struct {
	open               bool
	errMsg             string
	selectedID         string
	creatingNew        bool
	name               string
	projectPattern     string
	goalPrefix         string
	referencePaths     string
	reviewRules        string
	defaultDevEnvID    string
	defaultReviewEnvID string
	enabled            bool
	formSerial         uint64
}

// Module implements the AGY (Plan/Dev) x Codex (Independent Read-Only Review) orchestration UI
// embedded inside the top-level Chat mode via host.OrchestrationPanePort.
type Module struct {
	h host.HostContext

	engineMu sync.RWMutex
	engine   *reviewloop.Engine

	// Scoped reactive revisions (zero global UIRev crosstalk).
	railRev  uikit.Rev
	mainRev  uikit.Rev
	liveRev  uikit.Rev
	diffRev  uikit.Rev
	modalRev uikit.Rev

	// Engine change coalescing (throttles streaming deltas to <= ~30Hz on the UI thread).
	notifyMu          sync.Mutex
	notifyTimer       *time.Timer
	notifyLastFlush   time.Time
	notifyPendingTask string
	notifyHasPending  bool
	closed            atomic.Bool

	// Concurrency-safe cached counters synced lazily per StructRevision (100% RAM, zero Snapshot/SQLite).
	countersMu      sync.Mutex
	countersRev     uint64
	countersLoaded  bool
	attnCount       atomic.Int32
	anyBusy         atomic.Bool
	taskSeverityCnt map[string][3]int // taskID -> [P0, P1, P2] open counts
	cachedTasks     []reviewloop.Task
	lastPubAttn     atomic.Int32
	lastPubStruct   atomic.Uint64

	// Lifecycle & async task coordination.
	ctx            context.Context
	cancel         context.CancelFunc
	unsubs         []func()
	envRunner      uistore.LatestRunner
	diffRunner     uistore.LatestRunner
	fileDiffRunner uistore.LatestRunner
	hooksRunner    uistore.LatestRunner

	// UI thread view state.
	selectedTaskID     string
	lastStructRev      uint64
	lastLiveRev        uint64
	cachedSnap         reviewloop.TaskSnapshot
	cachedSnapTaskID   string
	cachedSnapRev      uint64
	cachedSnapValid    bool
	composerDrafts     map[string]string
	composerText       string
	composerSyncSerial uint64
	timelineScroll     *ui.ScrollState
	expandedTurns      map[string]bool
	collapseSerial     uint64

	// Pending interaction form state.
	interactionReqID    string
	interactionSelected map[string]bool
	interactionFreeText string
	interactionAnswers  map[string]agentrpc.InteractionAnswer
	interactionRev      uint64

	// Right collapsible Findings & Diff drawer state.
	drawerOpen          bool
	drawerTab           int // 0 = Findings, 1 = Diff
	selectedRound       int // 0 = latest round
	noteDrafts          map[string]noteDraft
	noteFile            string
	noteLine            string
	noteBody            string
	noteFormSerial      uint64
	diffLoading         bool
	diffErr             string
	diffTaskID          string
	diffFromRef         string
	diffToRef           string
	diffSummary         gitops.BaseDiffSummary
	diffLoaded          bool
	diffLoadedStructRev uint64
	diffSelectedFile    string
	diffFileLoading     bool
	diffFileErr         string
	diffViewer          *editor.DiffState
	diffLayout          editor.DiffLayout
	diffSoftWrap        bool

	// Modals state.
	createModal createTaskModalState
	packsModal  contextPacksModalState
	hooksModal  hooksModalState

	// Memoized Markdown rendering options.
	mdOptsKey   markdownOptionsCacheKey
	mdOptsCache *markdown.Options
}

// New constructs a ReviewLoop UI module with an in-memory engine ready for immediate inspection.
func New() *Module {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Module{
		ctx:                 ctx,
		cancel:              cancel,
		composerDrafts:      make(map[string]string),
		expandedTurns:       make(map[string]bool),
		interactionSelected: make(map[string]bool),
		interactionAnswers:  make(map[string]agentrpc.InteractionAnswer),
		noteDrafts:          make(map[string]noteDraft),
		taskSeverityCnt:     make(map[string][3]int),
		timelineScroll:      ui.NewScrollState(),
		diffLayout:          editor.DiffSplit,
		diffSoftWrap:        true,
		createModal: createTaskModalState{
			useWorktree:     true,
			materializeDeps: true,
		},
	}
	m.lastPubAttn.Store(-1)
	m.engine = reviewloop.NewEngine(nil, m.onEngineChange)
	return m
}

func (*Module) ID() host.ModuleID { return host.ModuleReviewLoop }

func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:       host.ModuleReviewLoop,
		Group:    host.GroupAgents,
		Hidden:   true,
		LabelKey: "t_rl_module_name",
		DescKey:  "t_rl_module_desc",
		Icon:     uikit.IconGitBranch,
		Loading:  m.isAnyBusy,
		AccentDot: func() bool {
			return m.AttentionBadgeCount() > 0
		},
	}
}

func (m *Module) Init(h host.HostContext) error {
	m.h = h
	m.closed.Store(false)

	if db := coreDBFromHost(h); db != nil {
		m.replaceEngine(reviewloop.NewEngine(db, m.onEngineChange))
	}

	host.ProvideService[host.OrchestrationPanePort](h, m)
	host.ProvideService[host.ReviewLoopMCPPort](h, m)

	if h != nil {
		if envs := h.Environments(); len(envs) > 0 {
			m.refreshEnvironmentsAsync(envs)
		}
		if bus := h.Events(); bus != nil {
			m.unsubs = append(m.unsubs,
				uistore.Subscribe(bus, func(ev host.RefreshRequestedEvent) {
					m.refreshEnvironmentsAsync(ev.Environments)
				}),
				uistore.Subscribe(bus, func(host.LocaleChangedEvent) {
					m.updateUI(func() {
						m.bumpAll()
					})
				}),
				uistore.Subscribe(bus, func(ev host.AgentProgramHookEvent) {
					m.handleExternalWorkDirEvent(ev.WorkDir, ev.State, ev.Message)
				}),
				uistore.Subscribe(bus, func(ev host.TerminalProgramStatusEvent) {
					m.handleExternalWorkDirEvent(ev.WorkDir, ev.State, ev.Message)
				}),
			)
		}
	}
	m.rebuildRailCache()
	if eng := m.eng(); eng != nil {
		m.lastPubStruct.Store(eng.StructRevision())
	}
	return nil
}

// Render renders a standalone two-pane orchestration layout if navigated directly.
func (m *Module) Render(p uikit.Palette) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Background(p.Canvas),
	).Children(func() {
		ui.Column().Style(
			s.Width(p.FS(230)),
			s.Height(s.Fill),
			s.NoShrink(true),
			s.Background(p.SurfaceSub),
			s.BorderColor(p.Divider),
			s.BorderWidth(0, 1, 0, 0),
			s.Padding(8),
		).Children(func() {
			m.RenderRail(p)
		})
		m.RenderMain(p)
	})
}

func (m *Module) AttentionBadgeCount() int {
	m.rebuildRailCache()
	return int(m.attnCount.Load())
}

func (m *Module) Revision() uint64 {
	if eng := m.eng(); eng != nil {
		return eng.StructRevision()
	}
	return 0
}

// TaskSummaries projects all tasks for cross-module consumers (Code Workspace, Canvas, MCP).
func (m *Module) TaskSummaries() []host.ReviewLoopTaskSummary {
	tasks := m.cachedRailTasks()
	if len(tasks) == 0 {
		return nil
	}
	out := make([]host.ReviewLoopTaskSummary, 0, len(tasks))
	for _, t := range tasks {
		sev := m.taskSeverityCounts(t.ID)
		out = append(out, host.ReviewLoopTaskSummary{
			ID:             t.ID,
			Title:          t.Title,
			ProjectRoot:    t.ProjectRoot,
			WorktreePath:   t.WorktreePath,
			Branch:         t.Branch,
			Status:         string(t.Status),
			Round:          t.CurrentRound,
			MaxRounds:      reviewloop.ClampMaxRounds(t.MaxRounds),
			FindingP0:      sev[0],
			FindingP1:      sev[1],
			FindingP2:      sev[2],
			DevEnvLabel:    firstNonEmptyStr(t.DevEnvLabel, t.DevEnvID),
			ReviewEnvLabel: firstNonEmptyStr(t.ReviewEnvLabel, t.ReviewEnvID),
			NeedsAttention: t.Status != reviewloop.StatusMerged && (reviewloop.NeedsAttention(t.Status) || t.UnreadAttention),
			PausedBranch:   t.PausedBranch,
		})
	}
	return out
}

// OpenTask selects taskID and switches to the top-level Chat -> Orchestrate workspace.
func (m *Module) OpenTask(taskID string) {
	if strings.TrimSpace(taskID) != "" {
		m.selectTask(taskID)
	}
	if m.h != nil {
		m.h.Navigate(host.ModuleAssistant, "orchestrate")
	}
}

// SendSnippetToActiveTask attaches a code snippet from Code Workspace as a DiffNote on the
// project-matching orchestration task and opens the Findings & Notes drawer.
// For rooted file paths, it never leaks snippets across unrelated project directories.
func (m *Module) SendSnippetToActiveTask(file string, lineStart, lineEnd int, snippet string) bool {
	eng := m.eng()
	if eng == nil {
		return false
	}
	cleanFile := strings.TrimSpace(file)
	tasks := eng.Tasks()
	targetID := ""

	if isRootedFilePath(cleanFile) {
		// 1. Prefer currently selected non-merged task if it owns file.
		if selID := strings.TrimSpace(m.selectedTaskID); selID != "" {
			for _, t := range tasks {
				if t.ID == selID {
					if t.Status != reviewloop.StatusMerged && taskMatchesFile(t, cleanFile) {
						targetID = t.ID
					}
					break
				}
			}
		}
		// 2. Otherwise match non-merged tasks by WorkDir first, then ProjectRoot.
		if targetID == "" {
			for _, t := range tasks {
				if t.Status == reviewloop.StatusMerged {
					continue
				}
				if wd := strings.TrimSpace(t.WorkDir()); wd != "" && pathWithinRoot(cleanFile, wd) {
					targetID = t.ID
					break
				}
			}
		}
		if targetID == "" {
			for _, t := range tasks {
				if t.Status == reviewloop.StatusMerged {
					continue
				}
				if pr := strings.TrimSpace(t.ProjectRoot); pr != "" && pathWithinRoot(cleanFile, pr) {
					targetID = t.ID
					break
				}
			}
		}
		if targetID == "" {
			return false
		}
	} else {
		// Relative or untitled path: reject traversal segments, then bind to selected or top non-merged task.
		for _, seg := range strings.Split(strings.ReplaceAll(cleanFile, `\`, "/"), "/") {
			if seg == ".." {
				return false
			}
		}
		if selID := strings.TrimSpace(m.selectedTaskID); selID != "" {
			for _, t := range tasks {
				if t.ID == selID && t.Status != reviewloop.StatusMerged {
					targetID = t.ID
					break
				}
			}
		}
		if targetID == "" {
			for _, t := range tasks {
				if t.Status != reviewloop.StatusMerged {
					targetID = t.ID
					break
				}
			}
		}
		if targetID == "" {
			return false
		}
	}

	if err := eng.InjectWorkspaceSnippet(targetID, file, lineStart, lineEnd, snippet); err != nil {
		return false
	}
	m.selectTask(targetID)
	m.openDrawerTab(targetID, 0)
	return true
}

// --- host.ReviewLoopMCPPort implementation ---

func (m *Module) MCPListTasks(_ context.Context) (any, error) {
	summaries := m.TaskSummaries()
	return map[string]any{
		"tasks":          summaries,
		"count":          len(summaries),
		"attentionCount": m.AttentionBadgeCount(),
	}, nil
}

func (m *Module) MCPGetTask(_ context.Context, taskID string) (any, error) {
	eng := m.eng()
	if eng == nil {
		return nil, fmt.Errorf("review loop engine unavailable")
	}
	id := strings.TrimSpace(taskID)
	if id == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	snap, ok := eng.Snapshot(id)
	if !ok {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	return snap, nil
}

func (m *Module) MCPSubmitForReview(ctx context.Context, taskID string) (any, error) {
	eng := m.eng()
	if eng == nil {
		return nil, fmt.Errorf("review loop engine unavailable")
	}
	id := strings.TrimSpace(taskID)
	if id == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	if err := eng.TriggerCodexReview(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{
		"taskId":    id,
		"status":    string(reviewloop.StatusReviewing),
		"submitted": true,
	}, nil
}

func (m *Module) MCPListFindings(_ context.Context, taskID string, round int) (any, error) {
	eng := m.eng()
	if eng == nil {
		return nil, fmt.Errorf("review loop engine unavailable")
	}
	id := strings.TrimSpace(taskID)
	if id == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	snap, ok := eng.Snapshot(id)
	if !ok {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	filtered := make([]reviewloop.Finding, 0, len(snap.Findings))
	for _, f := range snap.Findings {
		if round > 0 && f.RoundNo != round {
			continue
		}
		filtered = append(filtered, f)
	}
	return map[string]any{
		"taskId":   id,
		"round":    round,
		"findings": filtered,
		"count":    len(filtered),
	}, nil
}

func (m *Module) MCPRecordDecision(_ context.Context, taskID, decision string) (any, error) {
	eng := m.eng()
	if eng == nil {
		return nil, fmt.Errorf("review loop engine unavailable")
	}
	id := strings.TrimSpace(taskID)
	if id == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	if err := eng.RecordDecision(id, decision); err != nil {
		return nil, err
	}
	return map[string]any{
		"taskId":   id,
		"recorded": true,
	}, nil
}

func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "review_loop.open",
			Title:    i18n.T("t_rl_cmd_open_orchestrate"),
			Subtitle: i18n.T("t_rl_module_desc"),
			Icon:     uikit.IconGitBranch,
			Category: "action",
			Keywords: "agy codex orchestrate review loop worktree",
			Execute: func() {
				if m.h != nil {
					m.h.Navigate(host.ModuleAssistant, "orchestrate")
				}
			},
		},
		{
			ID:       "review_loop.new_task",
			Title:    i18n.T("t_rl_cmd_new_task"),
			Subtitle: i18n.T("t_rl_module_name"),
			Icon:     uikit.IconPlus,
			Category: "action",
			Keywords: "agy codex new task review loop orchestrate",
			Execute: func() {
				if m.h != nil {
					m.h.Navigate(host.ModuleAssistant, "orchestrate")
				}
				m.openCreateTaskModal()
			},
		},
	}
}

func (m *Module) RegisterOverlays(stack *uistore.OverlayStack[uikit.Palette]) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:     "review_loop.create_task",
		Kind:   uistore.OverlayModal,
		Order:  40,
		IsOpen: func() bool { return m.createModal.open },
		OnEscape: func() bool {
			if !m.createModal.open {
				return false
			}
			if m.createModal.submitting {
				uikit.TriggerDialogMaskShake("rl-create-task")
				return true
			}
			m.closeCreateTaskModal()
			return true
		},
		Render: m.renderCreateTaskModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "review_loop.context_packs",
		Kind:   uistore.OverlayModal,
		Order:  41,
		IsOpen: func() bool { return m.packsModal.open },
		OnEscape: func() bool {
			if !m.packsModal.open {
				return false
			}
			m.closeContextPacksModal()
			return true
		},
		Render: m.renderContextPacksModal,
	})
	stack.Register(host.OverlaySpec{
		ID:     "review_loop.hooks",
		Kind:   uistore.OverlayModal,
		Order:  42,
		IsOpen: func() bool { return m.hooksModal.open },
		OnEscape: func() bool {
			if !m.hooksModal.open {
				return false
			}
			if m.hooksModal.busyEnvID != "" {
				uikit.TriggerDialogMaskShake("rl-hooks-modal")
				return true
			}
			m.closeHooksModal()
			return true
		},
		Render: m.renderHooksModal,
	})
}

// RenderOverlay renders all module modal overlays (helper for direct invocation/tests).
func (m *Module) RenderOverlay(p uikit.Palette) {
	m.renderCreateTaskModal(p)
	m.renderContextPacksModal(p)
	m.renderHooksModal(p)
}

func (m *Module) OnEnter() {
	if m.h != nil {
		if eng := m.eng(); eng != nil && len(eng.Environments()) == 0 {
			if envs := m.h.Environments(); len(envs) > 0 {
				m.refreshEnvironmentsAsync(envs)
			}
		}
	}
}

func (*Module) OnLeave() {}

func (m *Module) BeforeQuit(sessionEnding bool) *host.QuitBlocker {
	if sessionEnding {
		m.closeEngineOnly()
	}
	return nil
}

func (m *Module) Shutdown(_ context.Context) error {
	m.closed.Store(true)
	for _, off := range m.unsubs {
		if off != nil {
			off()
		}
	}
	m.unsubs = nil
	m.stopNotifyTimer()
	m.envRunner.Cancel()
	m.diffRunner.Cancel()
	m.fileDiffRunner.Cancel()
	m.hooksRunner.Cancel()
	if m.cancel != nil {
		m.cancel()
	}
	m.closeEngineOnly()
	return nil
}

func (m *Module) BeforeStorageRestore(_ context.Context) error {
	m.stopNotifyTimer()
	m.diffRunner.Cancel()
	m.fileDiffRunner.Cancel()
	m.hooksRunner.Cancel()
	m.closeEngineOnly()
	return nil
}

func (m *Module) AfterStorageRestore(hub *storage.Hub) {
	var envs []envscan.Environment
	if m.h != nil {
		envs = m.h.Environments()
	}
	m.replaceEngine(reviewloop.NewEngine(coreDBFromHub(hub), m.onEngineChange))
	if len(envs) > 0 {
		m.refreshEnvironmentsAsync(envs)
	}
	m.updateUI(func() {
		uikit.BatchUI(func() {
			m.selectedTaskID = ""
			m.lastStructRev = 0
			m.lastLiveRev = 0
			m.invalidateSelectedSnapshot()
			m.composerText = ""
			m.composerDrafts = make(map[string]string)
			m.composerSyncSerial++
			m.interactionReqID = ""
			m.interactionSelected = make(map[string]bool)
			m.interactionFreeText = ""
			m.interactionAnswers = make(map[string]agentrpc.InteractionAnswer)
			m.interactionRev++
			m.drawerOpen = false
			m.noteDrafts = make(map[string]noteDraft)
			m.noteFile = ""
			m.noteLine = ""
			m.noteBody = ""
			m.noteFormSerial++
			m.diffLoading = false
			m.diffLoaded = false
			m.diffLoadedStructRev = 0
			m.diffFromRef = ""
			m.diffToRef = ""
			m.diffErr = ""
			m.diffViewer = nil
			m.diffSelectedFile = ""
			m.createModal.open = false
			m.createModal.submitting = false
			m.packsModal.open = false
			m.hooksModal.open = false
			m.hooksModal.busyEnvID = ""
			m.bumpAll()
		})
	})
}

func (m *Module) AwakeActivityReason() (bool, string) {
	if m.isAnyBusy() {
		return true, "t_rl_module_name"
	}
	return false, ""
}

func (m *Module) isAnyBusy() bool {
	m.rebuildRailCache()
	return m.anyBusy.Load()
}

func (m *Module) eng() *reviewloop.Engine {
	m.engineMu.RLock()
	e := m.engine
	m.engineMu.RUnlock()
	return e
}

func (m *Module) replaceEngine(next *reviewloop.Engine) {
	m.engineMu.Lock()
	prev := m.engine
	m.engine = next
	m.engineMu.Unlock()
	if prev != nil {
		prev.CloseAll()
	}
	m.countersMu.Lock()
	m.countersRev = 0
	m.countersLoaded = false
	m.taskSeverityCnt = make(map[string][3]int)
	m.cachedTasks = nil
	m.countersMu.Unlock()
	if next != nil {
		m.lastPubStruct.Store(next.StructRevision())
	} else {
		m.lastPubStruct.Store(0)
	}
	m.invalidateSelectedSnapshot()
	m.rebuildRailCache()
}

func (m *Module) closeEngineOnly() {
	m.engineMu.RLock()
	e := m.engine
	m.engineMu.RUnlock()
	if e != nil {
		e.CloseAll()
	}
}

func coreDBFromHost(h host.HostContext) *sql.DB {
	if h == nil || h.IsDemo() || !h.Writable() {
		return nil
	}
	return coreDBFromHub(h.Hub())
}

func coreDBFromHub(hub *storage.Hub) *sql.DB {
	if hub == nil || hub.Core == nil || hub.ReadOnly() {
		return nil
	}
	return hub.Core.DB()
}

func (m *Module) stopNotifyTimer() {
	m.notifyMu.Lock()
	if m.notifyTimer != nil {
		m.notifyTimer.Stop()
		m.notifyTimer = nil
	}
	m.notifyMu.Unlock()
}

func (m *Module) onEngineChange(taskID string) {
	if m.closed.Load() {
		return
	}
	m.notifyMu.Lock()
	if !m.notifyHasPending {
		m.notifyPendingTask = taskID
		m.notifyHasPending = true
	} else if m.notifyPendingTask != taskID {
		m.notifyPendingTask = ""
	}
	elapsed := time.Since(m.notifyLastFlush)
	if elapsed >= streamCoalesceInterval {
		m.notifyLastFlush = time.Now()
		pending := m.notifyPendingTask
		m.notifyPendingTask = ""
		m.notifyHasPending = false
		if m.notifyTimer != nil {
			m.notifyTimer.Stop()
			m.notifyTimer = nil
		}
		m.notifyMu.Unlock()
		m.dispatchEngineFlush(pending)
		return
	}
	if m.notifyTimer == nil {
		delay := streamCoalesceInterval - elapsed
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		m.notifyTimer = time.AfterFunc(delay, func() {
			if m.closed.Load() {
				return
			}
			m.notifyMu.Lock()
			m.notifyTimer = nil
			m.notifyLastFlush = time.Now()
			pending := m.notifyPendingTask
			m.notifyPendingTask = ""
			m.notifyHasPending = false
			m.notifyMu.Unlock()
			m.dispatchEngineFlush(pending)
		})
	}
	m.notifyMu.Unlock()
}

func (m *Module) dispatchEngineFlush(taskID string) {
	eng := m.eng()
	if eng == nil {
		return
	}
	structRev := eng.StructRevision()
	prevPubStruct := m.lastPubStruct.Swap(structRev)
	if structRev != prevPubStruct {
		m.rebuildRailCache()
		attn := int(m.attnCount.Load())
		m.lastPubAttn.Store(int32(attn))
		if m.h != nil && m.h.Events() != nil {
			uistore.Publish(m.h.Events(), host.ReviewLoopChangedEvent{
				TaskID:         taskID,
				AttentionCount: attn,
			})
		}
	}
	m.updateUI(func() {
		m.applyEngineUpdateOnUI(taskID)
	})
}

func (m *Module) applyEngineUpdateOnUI(taskID string) {
	eng := m.eng()
	if eng == nil {
		return
	}
	structRev := eng.StructRevision()
	liveRev := eng.LiveRevision()

	// Streaming-only delta path: zero Snapshot/SQLite queries, zero rail/main rebuilds.
	if structRev == m.lastStructRev {
		if liveRev != m.lastLiveRev {
			m.lastLiveRev = liveRev
			m.liveRev.Bump()
		}
		return
	}

	m.lastStructRev = structRev
	m.lastLiveRev = liveRev
	m.rebuildRailCache()

	if m.selectedTaskID != "" {
		if _, ok := m.refreshSelectedSnapshot(m.selectedTaskID, structRev); !ok {
			m.selectedTaskID = ""
			m.invalidateSelectedSnapshot()
			m.diffLoaded = false
			m.diffLoadedStructRev = 0
			m.diffViewer = nil
			uikit.BatchUI(func() {
				m.railRev.Bump()
				m.mainRev.Bump()
				m.liveRev.Bump()
				m.diffRev.Bump()
			})
			return
		}
		if taskID == "" || taskID == m.selectedTaskID {
			if m.diffLoadedStructRev != structRev {
				m.diffLoaded = false
				if m.drawerOpen && m.drawerTab == 1 {
					m.loadTaskDiffAsync(m.selectedTaskID, true)
				}
			}
		}
		uikit.BatchUI(func() {
			m.railRev.Bump()
			m.mainRev.Bump()
			m.liveRev.Bump()
			m.diffRev.Bump()
		})
		return
	}

	uikit.BatchUI(func() {
		m.railRev.Bump()
		m.mainRev.Bump()
		m.liveRev.Bump()
		m.modalRev.Bump()
	})
}

// rebuildRailCache refreshes the priority-sorted task list, attention badge, busy flag,
// and P0/P1/P2 finding counters purely from RAM (eng.Tasks + eng.SummaryCounts, zero Snapshot/SQLite).
func (m *Module) rebuildRailCache() {
	eng := m.eng()
	if eng == nil {
		return
	}
	rev := eng.StructRevision()
	m.countersMu.Lock()
	if m.countersLoaded && m.countersRev == rev {
		m.countersMu.Unlock()
		return
	}
	tasks := eng.Tasks()
	attn := 0
	busy := false
	sevMap := make(map[string][3]int, len(tasks))
	for _, t := range tasks {
		if t.Status != reviewloop.StatusMerged && (reviewloop.NeedsAttention(t.Status) || t.UnreadAttention) {
			attn++
		}
		if reviewloop.IsQuietWorking(t.Status) {
			busy = true
		}
		p0, p1, p2 := eng.SummaryCounts(t.ID)
		if p0 > 0 || p1 > 0 || p2 > 0 {
			sevMap[t.ID] = [3]int{p0, p1, p2}
		}
	}
	m.attnCount.Store(int32(attn))
	m.anyBusy.Store(busy)
	m.taskSeverityCnt = sevMap
	m.cachedTasks = tasks
	m.countersRev = rev
	m.countersLoaded = true
	m.countersMu.Unlock()
}

func (m *Module) cachedRailTasks() []reviewloop.Task {
	m.rebuildRailCache()
	m.countersMu.Lock()
	tasks := m.cachedTasks
	m.countersMu.Unlock()
	return tasks
}

func (m *Module) taskSeverityCounts(taskID string) [3]int {
	m.rebuildRailCache()
	m.countersMu.Lock()
	c := m.taskSeverityCnt[taskID]
	m.countersMu.Unlock()
	return c
}

func (m *Module) selectedSnapshot(taskID string) (reviewloop.TaskSnapshot, bool) {
	if taskID == "" {
		return reviewloop.TaskSnapshot{}, false
	}
	eng := m.eng()
	if eng == nil {
		return reviewloop.TaskSnapshot{}, false
	}
	curRev := eng.StructRevision()
	if m.cachedSnapValid && m.cachedSnapTaskID == taskID && m.cachedSnapRev == curRev {
		return m.cachedSnap, true
	}
	return m.refreshSelectedSnapshot(taskID, curRev)
}

func (m *Module) refreshSelectedSnapshot(taskID string, structRev uint64) (reviewloop.TaskSnapshot, bool) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		m.invalidateSelectedSnapshot()
		return reviewloop.TaskSnapshot{}, false
	}
	snap, ok := eng.Snapshot(taskID)
	if !ok {
		if m.cachedSnapTaskID == taskID {
			m.invalidateSelectedSnapshot()
		}
		return reviewloop.TaskSnapshot{}, false
	}
	if taskID == m.selectedTaskID || m.selectedTaskID == "" {
		m.cachedSnap = snap
		m.cachedSnapTaskID = taskID
		m.cachedSnapRev = structRev
		m.cachedSnapValid = true
	}
	return snap, true
}

func (m *Module) invalidateSelectedSnapshot() {
	m.cachedSnap = reviewloop.TaskSnapshot{}
	m.cachedSnapTaskID = ""
	m.cachedSnapRev = 0
	m.cachedSnapValid = false
}

func (m *Module) refreshEnvironmentsAsync(envs []envscan.Environment) {
	if len(envs) == 0 {
		return
	}
	copied := make([]envscan.Environment, len(envs))
	copy(copied, envs)
	uistore.RunLatest(
		&m.envRunner,
		m.ctx,
		m.updateUI,
		func(_ context.Context) []agentrpc.DiscoveredRuntime {
			return agentrpc.DiscoverRuntimes(copied)
		},
		func(runtimes []agentrpc.DiscoveredRuntime) {
			if eng := m.eng(); eng != nil {
				eng.SetEnvironmentsWithRuntimes(copied, runtimes)
			}
			uikit.BatchUI(func() {
				m.railRev.Bump()
				m.mainRev.Bump()
				m.modalRev.Bump()
			})
		},
	)
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.h != nil {
		m.h.UpdateUI(fn)
		return
	}
	fn()
}

func (m *Module) bumpAll() {
	uikit.BatchUI(func() {
		m.railRev.Bump()
		m.mainRev.Bump()
		m.liveRev.Bump()
		m.diffRev.Bump()
		m.modalRev.Bump()
	})
}

func (m *Module) toast(id, title, desc, kind string) {
	if m.h == nil {
		return
	}
	m.h.Toast(host.ToastSpec{
		ID:          id,
		Title:       title,
		Description: desc,
		Kind:        kind,
	})
}

func (m *Module) selectTask(taskID string) {
	if m.selectedTaskID == taskID {
		return
	}
	if m.selectedTaskID != "" {
		m.composerDrafts[m.selectedTaskID] = m.composerText
		if m.noteFile != "" || m.noteLine != "" || m.noteBody != "" {
			m.noteDrafts[m.selectedTaskID] = noteDraft{
				file: m.noteFile,
				line: m.noteLine,
				body: m.noteBody,
			}
		} else {
			delete(m.noteDrafts, m.selectedTaskID)
		}
	}
	m.selectedTaskID = taskID
	m.composerText = m.composerDrafts[taskID]
	m.composerSyncSerial++

	draft := m.noteDrafts[taskID]
	m.noteFile = draft.file
	m.noteLine = draft.line
	m.noteBody = draft.body
	m.noteFormSerial++

	m.interactionReqID = ""
	m.interactionSelected = make(map[string]bool)
	m.interactionFreeText = ""
	m.interactionAnswers = make(map[string]agentrpc.InteractionAnswer)
	m.interactionRev++

	m.selectedRound = 0
	m.diffLoaded = false
	m.diffLoadedStructRev = 0
	m.diffFromRef = ""
	m.diffToRef = ""
	m.diffErr = ""
	m.diffSelectedFile = ""
	m.diffViewer = nil
	m.invalidateSelectedSnapshot()

	if eng := m.eng(); eng != nil && taskID != "" {
		eng.MarkTaskRead(taskID)
		m.refreshSelectedSnapshot(taskID, eng.StructRevision())
	}

	uikit.BatchUI(func() {
		m.railRev.Bump()
		m.mainRev.Bump()
		m.liveRev.Bump()
		m.diffRev.Bump()
	})

	if m.drawerOpen && m.drawerTab == 1 && taskID != "" {
		m.loadTaskDiffAsync(taskID, true)
	}
}

func (m *Module) toggleDrawer(taskID string) {
	m.drawerOpen = !m.drawerOpen
	uikit.BatchUI(func() {
		m.mainRev.Bump()
		m.diffRev.Bump()
	})
	if m.drawerOpen && m.drawerTab == 1 && taskID != "" && m.diffNeedsReload(taskID) {
		m.loadTaskDiffAsync(taskID, false)
	}
}

func (m *Module) openDrawerTab(taskID string, tab int) {
	m.drawerOpen = true
	m.drawerTab = tab
	uikit.BatchUI(func() {
		m.mainRev.Bump()
		m.diffRev.Bump()
	})
	if tab == 1 && taskID != "" && m.diffNeedsReload(taskID) {
		m.loadTaskDiffAsync(taskID, false)
	}
}

func (m *Module) diffNeedsReload(taskID string) bool {
	if !m.diffLoaded || m.diffTaskID != taskID {
		return true
	}
	if eng := m.eng(); eng != nil && m.diffLoadedStructRev != eng.StructRevision() {
		return true
	}
	return false
}

func (m *Module) sendComposerAsync(taskID string, steer bool) {
	text := strings.TrimSpace(m.composerText)
	if text == "" || taskID == "" {
		return
	}
	m.composerText = ""
	delete(m.composerDrafts, taskID)
	m.composerSyncSerial++
	m.mainRev.Bump()

	eng := m.eng()
	if eng == nil {
		return
	}
	go func() {
		err := eng.SendToDev(m.ctx, taskID, text, steer)
		if err != nil {
			m.updateUI(func() {
				m.toast("rl-send-err", i18n.T("t_rl_status_error"), err.Error(), "error")
			})
		}
	}()
}

func (m *Module) cancelActiveAsync(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	go func() {
		if err := eng.CancelActive(m.ctx, taskID); err != nil {
			m.updateUI(func() {
				m.toast("rl-cancel-err", i18n.T("t_rl_status_error"), err.Error(), "warning")
			})
		}
	}()
}

func (m *Module) triggerCodexReviewAsync(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	nextRound := 1
	if snap, ok := m.selectedSnapshot(taskID); ok {
		nextRound = snap.Task.CurrentRound + 1
	} else {
		for _, t := range m.cachedRailTasks() {
			if t.ID == taskID {
				nextRound = t.CurrentRound + 1
				break
			}
		}
	}
	go func() {
		err := eng.TriggerCodexReview(m.ctx, taskID)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-review-err", i18n.T("t_rl_status_error"), err.Error(), "error")
				return
			}
			m.toast(
				"rl-review-start",
				i18n.T("t_rl_btn_codex_review"),
				i18n.Tf("t_rl_toast_review_started", i18n.Args{"round": nextRound}),
				"info",
			)
		})
	}()
}

func (m *Module) safeMergeTaskAsync(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	go func() {
		res, err := eng.SafeMergeTask(m.ctx, taskID)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-merge-err", i18n.T("t_rl_btn_merge"), err.Error(), "error")
				return
			}
			if !res.Merged {
				if len(res.ConflictFiles) > 0 {
					m.toast(
						"rl-merge-conflict",
						i18n.T("t_rl_btn_merge"),
						i18n.Tf("t_rl_toast_merge_conflict", i18n.Args{"count": len(res.ConflictFiles)}),
						"warning",
					)
				} else {
					m.toast("rl-merge-fail", i18n.T("t_rl_btn_merge"), res.Message, "warning")
				}
				return
			}
			m.toast(
				"rl-merge-ok",
				i18n.T("t_rl_btn_merge"),
				i18n.Tf("t_rl_toast_merge_ok", i18n.Args{"sha": shortRefSHA(res.MergedSHA)}),
				"success",
			)
		})
	}()
}

func (m *Module) handleExternalWorkDirEvent(workDir, state, message string) {
	if strings.TrimSpace(workDir) == "" {
		return
	}
	eng := m.eng()
	if eng == nil {
		return
	}
	eng.HandleExternalStatusEvent(workDir, state, message)
}

func (m *Module) pauseTaskWorktreeConfirm(task reviewloop.Task) {
	if m.h != nil {
		m.h.Confirm(host.ConfirmSpec{
			Title:        i18n.T("t_rl_confirm_pause_title"),
			Message:      i18n.Tf("t_rl_confirm_pause_msg", i18n.Args{"branch": firstNonEmptyStr(task.Branch, task.PausedBranch)}),
			ConfirmLabel: i18n.T("t_rl_btn_pause_wt"),
			OnConfirm: func() {
				m.pauseTaskWorktreeAsync(task.ID)
			},
		})
		return
	}
	m.pauseTaskWorktreeAsync(task.ID)
}

func (m *Module) pauseTaskWorktreeAsync(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	go func() {
		info, err := eng.PauseTaskWorktree(m.ctx, taskID)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-pause-err", i18n.T("t_rl_btn_pause_wt"), err.Error(), "error")
				return
			}
			if m.selectedTaskID == taskID {
				m.diffLoaded = false
				m.diffLoadedStructRev = 0
				m.diffFromRef = ""
				m.diffToRef = ""
				m.diffViewer = nil
			}
			m.toast(
				"rl-pause-ok",
				i18n.T("t_rl_btn_pause_wt"),
				i18n.Tf("t_rl_toast_wt_paused", i18n.Args{"branch": info.Branch}),
				"success",
			)
		})
	}()
}

func (m *Module) resumeTaskWorktreeAsync(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	go func() {
		task, err := eng.ResumeTaskWorktree(m.ctx, taskID)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-resume-err", i18n.T("t_rl_btn_resume_wt"), err.Error(), "error")
				return
			}
			if m.selectedTaskID == taskID {
				m.diffLoaded = false
				m.diffLoadedStructRev = 0
				m.diffFromRef = ""
				m.diffToRef = ""
				m.diffViewer = nil
			}
			m.toast(
				"rl-resume-ok",
				i18n.T("t_rl_btn_resume_wt"),
				i18n.Tf("t_rl_toast_wt_resumed", i18n.Args{"branch": task.Branch}),
				"success",
			)
		})
	}()
}

func (m *Module) rollbackCheckpointConfirm(task reviewloop.Task, ref string) {
	if strings.TrimSpace(ref) == "" {
		return
	}
	if m.h != nil {
		m.h.Confirm(host.ConfirmSpec{
			Title:        i18n.T("t_rl_btn_rollback_ckpt"),
			Message:      shortCheckpointLabel(ref),
			Details:      task.WorkDir(),
			ConfirmLabel: i18n.T("t_rl_btn_rollback_ckpt"),
			Danger:       true,
			OnConfirm: func() {
				m.rollbackCheckpointAsync(task.ID, ref)
			},
		})
		return
	}
	m.rollbackCheckpointAsync(task.ID, ref)
}

func (m *Module) rollbackCheckpointAsync(taskID, ref string) {
	eng := m.eng()
	if eng == nil || taskID == "" || strings.TrimSpace(ref) == "" {
		return
	}
	go func() {
		err := eng.RollbackTaskToCheckpoint(m.ctx, taskID, ref)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-rollback-err", i18n.T("t_rl_btn_rollback_ckpt"), err.Error(), "error")
				return
			}
			if m.selectedTaskID == taskID {
				m.diffFromRef = ""
				m.diffToRef = ""
				m.diffLoaded = false
				m.diffLoadedStructRev = 0
				m.diffViewer = nil
				if m.drawerOpen && m.drawerTab == 1 {
					m.loadTaskDiffAsync(taskID, true)
				}
			}
			m.toast(
				"rl-rollback-ok",
				i18n.T("t_rl_btn_rollback_ckpt"),
				i18n.Tf("t_rl_toast_ckpt_rollback", i18n.Args{"ref": shortCheckpointLabel(ref)}),
				"success",
			)
		})
	}()
}

func (m *Module) handoffFreshDevAsync(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	go func() {
		err := eng.HandoffFreshDevSession(m.ctx, taskID)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-handoff-err", i18n.T("t_rl_btn_handoff_429"), err.Error(), "error")
				return
			}
			m.toast("rl-handoff-ok", i18n.T("t_rl_btn_handoff_429"), i18n.T("t_rl_toast_handoff_ok"), "success")
		})
	}()
}

func (m *Module) toggleAutoReviewLoop(taskID string, enabled bool) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	if err := eng.SetAutoReviewLoop(taskID, enabled); err != nil {
		m.toast("rl-auto-err", i18n.T("t_rl_status_error"), err.Error(), "error")
	}
}

func (m *Module) deleteTaskConfirm(task reviewloop.Task) {
	if m.h != nil {
		m.h.Confirm(host.ConfirmSpec{
			Title:        i18n.T("t_rl_btn_delete_task"),
			Message:      task.Title,
			Details:      task.WorkDir(),
			ConfirmLabel: i18n.T("t_rl_btn_delete_task"),
			Danger:       true,
			OnConfirm: func() {
				m.deleteTaskAsync(task.ID, task.UseWorktree)
			},
		})
		return
	}
	m.deleteTaskAsync(task.ID, task.UseWorktree)
}

func (m *Module) deleteTaskAsync(taskID string, removeWorktree bool) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	go func() {
		err := eng.DeleteTask(m.ctx, taskID, removeWorktree)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-del-err", i18n.T("t_rl_status_error"), err.Error(), "error")
				return
			}
			if m.selectedTaskID == taskID {
				m.selectedTaskID = ""
				m.invalidateSelectedSnapshot()
				m.drawerOpen = false
				m.diffLoaded = false
				m.diffLoadedStructRev = 0
				m.diffViewer = nil
				m.noteFile = ""
				m.noteLine = ""
				m.noteBody = ""
				m.noteFormSerial++
			}
			delete(m.composerDrafts, taskID)
			delete(m.noteDrafts, taskID)
			uikit.BatchUI(func() {
				m.railRev.Bump()
				m.mainRev.Bump()
				m.diffRev.Bump()
			})
		})
	}()
}

func (m *Module) replyInteractionAsync(taskID, reqID string, reply agentrpc.InteractionReply) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	reply.RequestID = reqID
	m.interactionSelected = make(map[string]bool)
	m.interactionFreeText = ""
	m.interactionAnswers = make(map[string]agentrpc.InteractionAnswer)
	m.interactionRev++
	m.mainRev.Bump()

	go func() {
		if err := eng.ReplyInteraction(m.ctx, taskID, reqID, reply); err != nil {
			m.updateUI(func() {
				m.toast("rl-reply-err", i18n.T("t_rl_status_error"), err.Error(), "error")
			})
		}
	}()
}

func (m *Module) openTaskInTerminal(task reviewloop.Task) {
	if m.h == nil {
		return
	}
	var devEnv envscan.Environment
	if eng := m.eng(); eng != nil {
		for _, env := range eng.Environments() {
			if env.ID == task.DevEnvID {
				devEnv = env
				break
			}
		}
	}
	if devEnv.ID == "" {
		for _, env := range m.h.Environments() {
			if env.ID == task.DevEnvID {
				devEnv = env
				break
			}
		}
	}
	workDir := task.WorkDir()
	extraEnv := map[string]string{
		"AGENT_DECK_SESSION_ID": "rl-" + task.ID,
		"AGENT_DECK_WORK_DIR":   workDir,
	}
	if hr, ok := host.LookupService[host.HookReceiverPort](m.h.Services()); ok && hr != nil {
		if coordPath := strings.TrimSpace(hr.HookCoordFilePath()); coordPath != "" {
			if devEnv.Kind != "" {
				if translated, err := envscan.TranslatePathForEnv(coordPath, devEnv); err == nil && translated != "" {
					extraEnv["AGENT_DECK_HOOK_COORD_FILE"] = translated
				} else {
					extraEnv["AGENT_DECK_HOOK_COORD_FILE"] = coordPath
				}
			} else {
				extraEnv["AGENT_DECK_HOOK_COORD_FILE"] = coordPath
			}
		}
	}
	req := host.TerminalLaunchRequest{
		Title:         task.Title,
		WorkDir:       workDir,
		Env:           devEnv,
		ExtraEnv:      extraEnv,
		AgentID:       task.DevAgent,
		StrictWorkDir: true,
	}
	if tp, ok := host.LookupService[host.TerminalPort](m.h.Services()); ok && tp != nil {
		if err := tp.Open(req); err == nil {
			return
		}
	}
	if tc, ok := host.LookupService[host.TerminalControlPort](m.h.Services()); ok && tc != nil {
		if err := tc.Open(req); err == nil {
			return
		}
	}
	if tp := m.h.Terminal(); tp != nil {
		if err := tp.Open(req); err != nil {
			m.toast("rl-term-err", i18n.T("t_rl_btn_open_terminal"), err.Error(), "error")
		}
	}
}

func (m *Module) jumpToTaskFile(task reviewloop.Task, relPath string, line int) {
	if m.h == nil || strings.TrimSpace(relPath) == "" {
		return
	}
	absPath := relPath
	if !filepath.IsAbs(absPath) && !strings.HasPrefix(absPath, `\\`) {
		absPath = filepath.Join(task.WorkDir(), filepath.FromSlash(relPath))
	}
	if cw, ok := host.LookupService[host.CodeWorkspacePort](m.h.Services()); ok && cw != nil {
		cw.JumpToLocation(absPath, line, 1)
		return
	}
	if ed := m.h.Editor(); ed != nil {
		_ = ed.OpenFile(host.EditorOpenRequest{
			Path:  absPath,
			Title: filepath.Base(absPath),
			Line:  line,
		})
	}
}

func (m *Module) toggleFindingSelection(taskID, findingID string) {
	eng := m.eng()
	if eng == nil {
		return
	}
	if err := eng.ToggleFindingSelection(taskID, findingID); err != nil {
		m.toast("rl-finding-err", i18n.T("t_rl_status_error"), err.Error(), "error")
	}
}

func (m *Module) ignoreFinding(taskID, findingID string) {
	eng := m.eng()
	if eng == nil {
		return
	}
	if err := eng.IgnoreFinding(taskID, findingID); err != nil {
		m.toast("rl-finding-err", i18n.T("t_rl_status_error"), err.Error(), "error")
	}
}

func (m *Module) addDiffNote(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	file := strings.TrimSpace(m.noteFile)
	body := strings.TrimSpace(m.noteBody)
	if file == "" || body == "" {
		return
	}
	lineNo, _ := strconv.Atoi(strings.TrimSpace(m.noteLine))
	if _, err := eng.AddDiffNote(taskID, file, lineNo, lineNo, body); err != nil {
		m.toast("rl-note-err", i18n.T("t_rl_status_error"), err.Error(), "error")
		return
	}
	m.noteBody = ""
	m.noteLine = ""
	if m.noteFile != "" {
		m.noteDrafts[taskID] = noteDraft{file: m.noteFile}
	} else {
		delete(m.noteDrafts, taskID)
	}
	m.noteFormSerial++
	m.diffRev.Bump()
}

func (m *Module) deleteDiffNote(taskID, noteID string) {
	eng := m.eng()
	if eng == nil {
		return
	}
	if err := eng.DeleteDiffNote(taskID, noteID); err != nil {
		m.toast("rl-note-err", i18n.T("t_rl_status_error"), err.Error(), "error")
	}
}

func (m *Module) sendSelectedFixesAsync(taskID string) {
	eng := m.eng()
	if eng == nil || taskID == "" {
		return
	}
	go func() {
		err := eng.SendSelectedFixesToDev(m.ctx, taskID)
		m.updateUI(func() {
			if err != nil {
				m.toast("rl-fixes-err", i18n.T("t_rl_status_error"), err.Error(), "error")
				return
			}
			m.toast("rl-fixes-ok", i18n.T("t_rl_drawer_findings"), i18n.T("t_rl_toast_fixes_sent"), "success")
		})
	}()
}

func (m *Module) markdownOptions(p uikit.Palette) *markdown.Options {
	key := markdownOptionsCacheKey{
		dark:          p.Dark,
		presetID:      p.PresetID,
		locale:        i18n.Active(),
		monoFont:      p.MonoFont,
		fontScale:     p.FontScale,
		fontWeight:    p.FontWeight,
		monoWeight:    p.MonoFontWeight,
		controlRadius: p.ControlRadius,
	}
	if m.mdOptsCache != nil && m.mdOptsKey == key {
		return m.mdOptsCache
	}
	opts := uikit.MarkdownOptions(p, uikit.MarkdownCodeLabels{
		Copy:            i18n.T("t_common_copy"),
		Copied:          i18n.T("t_common_copied"),
		PasteToTerminal: i18n.T("t_assistant_code_paste"),
		RunInTerminal:   i18n.T("t_assistant_code_run"),
	}, uikit.MarkdownCodeCallbacks{
		OnPaste: m.pasteCodeToTerminal,
		OnRun:   m.runCodeInTerminal,
	})
	m.mdOptsKey = key
	m.mdOptsCache = opts
	return opts
}

func (m *Module) pasteCodeToTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.h == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.h.Services()); ok && dp != nil {
		if dp.PasteIntoActiveTerminal(clean) {
			return
		}
	}
	if tc, ok := host.LookupService[host.TerminalControlPort](m.h.Services()); ok && tc != nil {
		if err := tc.PasteToActive(clean); err == nil {
			return
		}
	}
	if bus := m.h.Events(); bus != nil {
		uistore.Publish(bus, host.TerminalPasteRequestEvent{Text: clean})
	}
}

func (m *Module) runCodeInTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.h == nil {
		return
	}
	var workDir string
	if m.selectedTaskID != "" {
		if snap, ok := m.selectedSnapshot(m.selectedTaskID); ok {
			workDir = snap.Task.WorkDir()
		}
	}
	req := host.TerminalLaunchRequest{
		Title:   uikit.TruncateText(strings.Join(strings.Fields(clean), " "), 36),
		WorkDir: workDir,
		Command: clean,
	}
	if tp, ok := host.LookupService[host.TerminalPort](m.h.Services()); ok && tp != nil {
		if err := tp.Open(req); err == nil {
			return
		}
	}
	if tp := m.h.Terminal(); tp != nil {
		_ = tp.Open(req)
	}
}

func (m *Module) envHasRuntime(harness agentrpc.HarnessKind, envID string) bool {
	eng := m.eng()
	if eng == nil {
		return false
	}
	for _, rt := range eng.Runtimes() {
		if rt.Harness == harness && strings.EqualFold(rt.Env.ID, envID) && rt.Available {
			return true
		}
	}
	return false
}

func statusLabel(st reviewloop.TaskStatus) string {
	switch st {
	case reviewloop.StatusPlanning:
		return i18n.T("t_rl_status_planning")
	case reviewloop.StatusDeveloping:
		return i18n.T("t_rl_status_developing")
	case reviewloop.StatusAwaitingInput:
		return i18n.T("t_rl_status_awaiting_input")
	case reviewloop.StatusAwaitingReview:
		return i18n.T("t_rl_status_awaiting_review")
	case reviewloop.StatusReviewing:
		return i18n.T("t_rl_status_reviewing")
	case reviewloop.StatusTriage:
		return i18n.T("t_rl_status_triage")
	case reviewloop.StatusFixing:
		return i18n.T("t_rl_status_fixing")
	case reviewloop.StatusReadyToMerge:
		return i18n.T("t_rl_status_ready_to_merge")
	case reviewloop.StatusMerged:
		return i18n.T("t_rl_status_merged")
	case reviewloop.StatusPaused:
		return i18n.T("t_rl_status_paused")
	case reviewloop.StatusBlocked429:
		return i18n.T("t_rl_status_blocked_429")
	case reviewloop.StatusError:
		return i18n.T("t_rl_status_error")
	default:
		return string(st)
	}
}

func statusColors(p uikit.Palette, st reviewloop.TaskStatus) (bg, fg s.Color) {
	switch st {
	case reviewloop.StatusAwaitingInput:
		return p.AccentSoft, p.Accent
	case reviewloop.StatusBlocked429, reviewloop.StatusError:
		return p.DangerSoft, p.Danger
	case reviewloop.StatusAwaitingReview, reviewloop.StatusTriage:
		return p.WarningSoft, p.Warning
	case reviewloop.StatusReadyToMerge, reviewloop.StatusMerged:
		return p.SuccessSoft, p.Success
	case reviewloop.StatusDeveloping, reviewloop.StatusReviewing, reviewloop.StatusFixing:
		return p.CyanSoft, p.Cyan
	case reviewloop.StatusPaused:
		return p.PurpleSoft, p.Purple
	default:
		return p.SurfaceSub, p.TextMuted
	}
}

func verdictBadge(p uikit.Palette, verdict string) (label string, bg, fg s.Color) {
	switch verdict {
	case reviewloop.VerdictApproved:
		return i18n.T("t_rl_verdict_approved"), p.SuccessSoft, p.Success
	case reviewloop.VerdictDisputed:
		return i18n.T("t_rl_verdict_disputed"), p.PurpleSoft, p.Purple
	default:
		return i18n.T("t_rl_verdict_changes_requested"), p.WarningSoft, p.Warning
	}
}

func severityColors(p uikit.Palette, sev string) (bg, fg s.Color) {
	switch sev {
	case reviewloop.SeverityP0:
		return p.DangerSoft, p.Danger
	case reviewloop.SeverityP1:
		return p.WarningSoft, p.Warning
	default:
		return p.AccentSoft, p.Accent
	}
}

func displayEnvLabel(env envscan.Environment) string {
	if strings.TrimSpace(env.Label) != "" {
		return env.Label
	}
	if env.Kind == envscan.KindWSL && env.Distro != "" {
		return "WSL (" + env.Distro + ")"
	}
	return env.ID
}

func shortRefSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func shortCheckpointLabel(ref string) string {
	clean := strings.TrimSpace(ref)
	if idx := strings.LastIndex(clean, "/"); idx >= 0 && idx+1 < len(clean) {
		seg := clean[idx+1:]
		if strings.HasPrefix(seg, "r") || strings.HasPrefix(seg, "R") {
			return strings.ToUpper(seg)
		}
		return seg
	}
	return shortRefSHA(clean)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func formatFindingLocation(file string, start, end int) string {
	file = strings.TrimSpace(file)
	if file == "" {
		return ""
	}
	if start <= 0 {
		return file
	}
	if end > start {
		return fmt.Sprintf("%s:%d-%d", file, start, end)
	}
	return fmt.Sprintf("%s:%d", file, start)
}

func isRootedFilePath(raw string) bool {
	p := strings.TrimSpace(raw)
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

func canonicalPathForMatch(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if distro, unixPath, ok := envscan.ToWSLUnixPath(p); ok {
		if winPath, okMount := envscan.WSLMountToWindowsPath(unixPath); okMount {
			p = winPath
		} else {
			cleanUnix := strings.TrimRight(path.Clean(strings.ReplaceAll(unixPath, `\`, "/")), "/")
			return "//wsl.localhost/" + strings.ToLower(distro) + cleanUnix
		}
	}
	if winPath, ok := envscan.WSLMountToWindowsPath(p); ok {
		p = winPath
	}
	norm := strings.ReplaceAll(p, `\`, "/")
	if len(norm) >= 2 && norm[1] == ':' && ((norm[0] >= 'a' && norm[0] <= 'z') || (norm[0] >= 'A' && norm[0] <= 'Z')) {
		rest := path.Clean("/" + norm[2:])
		drive := strings.ToLower(norm[:1])
		if rest == "/" {
			return drive + ":/"
		}
		return strings.ToLower(drive + ":" + rest)
	}
	return path.Clean(norm)
}

func pathWithinRoot(filePath, rootDir string) bool {
	nf := canonicalPathForMatch(filePath)
	nr := canonicalPathForMatch(rootDir)
	if nf == "" || nr == "" {
		return false
	}
	if nf == nr {
		return true
	}
	if strings.HasSuffix(nr, "/") {
		return strings.HasPrefix(nf, nr)
	}
	return strings.HasPrefix(nf, nr+"/")
}

func taskMatchesFile(t reviewloop.Task, file string) bool {
	if wd := strings.TrimSpace(t.WorkDir()); wd != "" && pathWithinRoot(file, wd) {
		return true
	}
	if pr := strings.TrimSpace(t.ProjectRoot); pr != "" && pathWithinRoot(file, pr) {
		return true
	}
	return false
}
