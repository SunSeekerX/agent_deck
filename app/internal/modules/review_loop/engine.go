package reviewloop

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agentrpc"
	gitops "agent_deck/internal/drivers/git"
)

const (
	defaultReviewPatchBytes  = 256 * 1024
	defaultUIDiffPatchBytes  = 512 * 1024
	defaultHandoffPatchBytes = 32 * 1024
)

type clientHandle struct {
	client   agentrpc.SessionClient
	stopCh   chan struct{}
	stopOnce sync.Once
}

func (h *clientHandle) stop() {
	if h == nil {
		return
	}
	h.stopOnce.Do(func() {
		close(h.stopCh)
	})
}

type taskLiveState struct {
	devText        strings.Builder
	devThinking    strings.Builder
	reviewText     strings.Builder
	reviewThinking strings.Builder

	streamingText     string
	streamingThinking string
	streamingTool     string

	preInteractionStatus TaskStatus

	devHadError bool
	devErrMsg   string
	devHad429   bool

	reviewHadError  bool
	reviewErrMsg    string
	reviewRoundNo   int
	reviewBeforeRef string
	reviewAfterRef  string
	reviewedTreeFP  string
	reviewStartedAt time.Time
}

// Engine orchestrates AGY (Plan/Dev) × Codex CLI (Independent Read-Only Review) closed-loop tasks
// across Windows and multiple WSL distros.
type Engine struct {
	store        *Store
	initErr      error
	engineCtx    context.Context
	engineCancel context.CancelFunc
	wg           sync.WaitGroup
	structRev    atomic.Uint64
	liveRev      atomic.Uint64
	branchSeq    atomic.Int64

	taskOpMuMapMu sync.Mutex
	taskOpMus     map[string]*sync.Mutex

	mu                  sync.RWMutex
	closed              bool
	envs                []envscan.Environment
	runtimes            []agentrpc.DiscoveredRuntime
	devClients          map[string]*clientHandle
	reviewClients       map[string]*clientHandle
	live                map[string]*taskLiveState
	inFlightDev         map[string]bool
	inFlightReview      map[string]bool
	pendingInteractions map[string][]*ActiveInteraction
	cachedTasks         map[string]Task
	cachedCounts        map[string][3]int
	onChange            func(taskID string)
	sessionFactory      func(agentrpc.LaunchOptions) (agentrpc.SessionClient, error)
	diagnoseAGY         func(env envscan.Environment, conversationID string) (agentrpc.AGYTrajectoryDiag, error)

	gatewayURL    string
	gatewayWire   string
	gatewayModels string
}

// NewEngine creates an orchestrator backed by db (or in-memory when db == nil),
// reconciles any stale transient runtime states left over from a prior process exit,
// and warms the RAM task/finding summary cache.
func NewEngine(db *sql.DB, onChange func(taskID string)) *Engine {
	store, err := NewStore(db)
	if err != nil {
		// Fall back to in-memory store so Engine remains usable while preserving initErr for diagnostics.
		memStore, _ := NewStore(nil)
		store = memStore
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		store:               store,
		initErr:             err,
		engineCtx:           ctx,
		engineCancel:        cancel,
		taskOpMus:           make(map[string]*sync.Mutex),
		devClients:          make(map[string]*clientHandle),
		reviewClients:       make(map[string]*clientHandle),
		live:                make(map[string]*taskLiveState),
		inFlightDev:         make(map[string]bool),
		inFlightReview:      make(map[string]bool),
		pendingInteractions: make(map[string][]*ActiveInteraction),
		cachedTasks:         make(map[string]Task),
		cachedCounts:        make(map[string][3]int),
		onChange:            onChange,
		sessionFactory:      agentrpc.OpenSession,
		diagnoseAGY:         agentrpc.DiagnoseAGYTrajectory,
	}
	e.reconcileStaleTasksAndWarmCache()
	return e
}

func (e *Engine) reconcileStaleTasksAndWarmCache() {
	tasks, err := e.store.ListTasks()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for i := range tasks {
		t := tasks[i]
		prevStatus := t.Status
		var nextStatus TaskStatus
		switch prevStatus {
		case StatusDeveloping, StatusFixing, StatusAwaitingInput:
			nextStatus = StatusPlanning
		case StatusReviewing:
			nextStatus = StatusAwaitingReview
		}
		if nextStatus != "" {
			t.Status = nextStatus
			t.UnreadAttention = false
			t.UpdatedAt = now
			if serr := e.store.SaveTask(t); serr == nil {
				_, _ = e.store.AppendTurn(TurnEntry{
					TaskID:  t.ID,
					Role:    RoleSystem,
					Kind:    TurnKindMessage,
					Title:   "Recovered After Restart",
					Content: fmt.Sprintf("Previous active state (%s) did not survive restart; task moved to %s.", prevStatus, nextStatus),
				})
			}
		}
		var counts [3]int
		if findings, ferr := e.store.ListFindings(t.ID); ferr == nil {
			counts = countOpenFindings(findings)
		}
		e.mu.Lock()
		e.cachedTasks[t.ID] = t
		e.cachedCounts[t.ID] = counts
		e.mu.Unlock()
	}
}

func (e *Engine) lockTaskOp(taskID string) func() {
	e.taskOpMuMapMu.Lock()
	m := e.taskOpMus[taskID]
	if m == nil {
		m = &sync.Mutex{}
		e.taskOpMus[taskID] = m
	}
	e.taskOpMuMapMu.Unlock()
	m.Lock()
	return m.Unlock
}

// SetSessionFactory overrides the SessionClient constructor (used in deterministic tests).
func (e *Engine) SetSessionFactory(fn func(agentrpc.LaunchOptions) (agentrpc.SessionClient, error)) {
	e.mu.Lock()
	if fn == nil {
		e.sessionFactory = agentrpc.OpenSession
	} else {
		e.sessionFactory = fn
	}
	e.mu.Unlock()
}

// SetAGYDiagnoser overrides AGY trajectory 429 diagnosis (used in deterministic tests).
func (e *Engine) SetAGYDiagnoser(fn func(envscan.Environment, string) (agentrpc.AGYTrajectoryDiag, error)) {
	e.mu.Lock()
	if fn == nil {
		e.diagnoseAGY = agentrpc.DiagnoseAGYTrajectory
	} else {
		e.diagnoseAGY = fn
	}
	e.mu.Unlock()
}

// SetGatewayConfig configures optional AgentDeck local LLM gateway passthrough for AGY sessions.
func (e *Engine) SetGatewayConfig(url, wire, models string) {
	e.mu.Lock()
	e.gatewayURL = strings.TrimSpace(url)
	e.gatewayWire = strings.TrimSpace(wire)
	e.gatewayModels = strings.TrimSpace(models)
	e.mu.Unlock()
}

// SetEnvironments updates the known Windows/WSL environments and refreshes discovered AGY/Codex runtimes.
func (e *Engine) SetEnvironments(envs []envscan.Environment) {
	copied := make([]envscan.Environment, len(envs))
	copy(copied, envs)
	runtimes := agentrpc.DiscoverRuntimes(copied)
	e.SetEnvironmentsWithRuntimes(copied, runtimes)
}

// SetEnvironmentsWithRuntimes sets environments and pre-probed runtimes without invoking live filesystem discovery.
func (e *Engine) SetEnvironmentsWithRuntimes(envs []envscan.Environment, runtimes []agentrpc.DiscoveredRuntime) {
	envCopy := make([]envscan.Environment, len(envs))
	copy(envCopy, envs)
	rtCopy := make([]agentrpc.DiscoveredRuntime, len(runtimes))
	copy(rtCopy, runtimes)

	e.mu.Lock()
	e.envs = envCopy
	e.runtimes = rtCopy
	e.mu.Unlock()
	e.notifyStructural("")
}

// Environments returns a copy of currently registered environments.
func (e *Engine) Environments() []envscan.Environment {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]envscan.Environment, len(e.envs))
	copy(out, e.envs)
	return out
}

// Runtimes returns a copy of discovered AGY/Codex runtimes across registered environments.
func (e *Engine) Runtimes() []agentrpc.DiscoveredRuntime {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]agentrpc.DiscoveredRuntime, len(e.runtimes))
	copy(out, e.runtimes)
	return out
}

// StructRevision returns a monotonic version bumped ONLY on structural task/turn/round/finding/note changes.
func (e *Engine) StructRevision() uint64 {
	return e.structRev.Load()
}

// LiveRevision returns a monotonic version bumped ONLY on live streaming deltas.
func (e *Engine) LiveRevision() uint64 {
	return e.liveRev.Load()
}

// Revision returns the combined structural + live monotonic revision counter.
func (e *Engine) Revision() uint64 {
	return e.structRev.Load() + e.liveRev.Load()
}

// Tasks returns all tasks purely from RAM sorted by inbox priority (highest urgency first), then UpdatedAt descending.
func (e *Engine) Tasks() []Task {
	e.mu.RLock()
	tasks := make([]Task, 0, len(e.cachedTasks))
	for _, task := range e.cachedTasks {
		tasks = append(tasks, task)
	}
	e.mu.RUnlock()

	sort.Slice(tasks, func(i, j int) bool {
		ri, rj := PriorityRank(tasks[i].Status), PriorityRank(tasks[j].Status)
		if ri != rj {
			return ri > rj
		}
		if !tasks[i].UpdatedAt.Equal(tasks[j].UpdatedAt) {
			return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
		}
		return tasks[i].ID < tasks[j].ID
	})
	return tasks
}

// AttentionCount returns the count of non-merged tasks currently requiring user attention purely from RAM.
func (e *Engine) AttentionCount() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	count := 0
	for _, task := range e.cachedTasks {
		if task.Status == StatusMerged {
			continue
		}
		if NeedsAttention(task.Status) || task.UnreadAttention {
			count++
		}
	}
	return count
}

// SummaryCounts returns cached open finding counts (P0, P1, P2) for taskID purely from RAM.
func (e *Engine) SummaryCounts(taskID string) (int, int, int) {
	e.mu.RLock()
	c := e.cachedCounts[taskID]
	e.mu.RUnlock()
	return c[0], c[1], c[2]
}

// LiveState returns the active streaming text, thinking, and tool label for taskID purely from RAM.
func (e *Engine) LiveState(taskID string) (text, thinking, tool string) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if st := e.live[taskID]; st != nil {
		return st.streamingText, st.streamingThinking, st.streamingTool
	}
	return "", "", ""
}

// MarkTaskRead clears the unread attention indicator on taskID.
func (e *Engine) MarkTaskRead(taskID string) {
	e.mu.RLock()
	cached, ok := e.cachedTasks[taskID]
	e.mu.RUnlock()
	if ok && !cached.UnreadAttention {
		return
	}
	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok || !task.UnreadAttention {
		return
	}
	task.UnreadAttention = false
	if err := e.saveTask(task); err == nil {
		e.notifyStructural(taskID)
	}
}

// Snapshot returns an immutable view snapshot of a task, its timeline, reviews, findings, notes, and live buffers.
func (e *Engine) Snapshot(taskID string) (TaskSnapshot, bool) {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok {
		return TaskSnapshot{}, false
	}
	turns, _ := e.store.ListTurns(taskID)
	rounds, _ := e.store.ListRounds(taskID)
	findings, _ := e.store.ListFindings(taskID)
	notes, _ := e.store.ListNotes(taskID)

	snap := TaskSnapshot{
		Task:     task,
		Turns:    turns,
		Rounds:   rounds,
		Findings: findings,
		Notes:    notes,
	}

	e.mu.RLock()
	if st := e.live[taskID]; st != nil {
		snap.StreamingText = st.streamingText
		snap.StreamingThinking = st.streamingThinking
		snap.StreamingTool = st.streamingTool
	}
	if q := e.pendingInteractions[taskID]; len(q) > 0 {
		snap.PendingInteraction = cloneActiveInteraction(q[0])
		snap.PendingQueueCount = len(q)
	}
	e.mu.RUnlock()

	return snap, true
}

// CreateTask creates a new review-loop task, canonicalizes bare WSL Linux paths, validates cross-OS/multi-WSL
// path translation for BOTH DevEnv and ReviewEnv upfront, and creates an isolated sibling Git worktree when req.UseWorktree is true.
func (e *Engine) CreateTask(ctx context.Context, req CreateTaskRequest) (Task, error) {
	rawProjectRoot := strings.TrimSpace(req.ProjectRoot)
	if rawProjectRoot == "" {
		return Task{}, fmt.Errorf("project root cannot be empty")
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = filepath.Base(strings.TrimRight(rawProjectRoot, `/\`))
		if title == "" || title == "." || title == string(filepath.Separator) {
			title = "Review Task"
		}
	}

	packs, _ := e.store.ListContextPacks()
	var pack *ContextPack
	if strings.TrimSpace(req.ContextPackID) != "" {
		if p, ok, _ := e.store.GetContextPack(req.ContextPackID); ok {
			pack = &p
		}
	}
	if pack == nil {
		pack = MatchContextPack(packs, rawProjectRoot)
	}

	devEnvID := strings.TrimSpace(req.DevEnvID)
	reviewEnvID := strings.TrimSpace(req.ReviewEnvID)
	if devEnvID == "" && pack != nil {
		devEnvID = strings.TrimSpace(pack.DefaultDevEnvID)
	}
	if reviewEnvID == "" && pack != nil {
		reviewEnvID = strings.TrimSpace(pack.DefaultReviewEnvID)
	}

	devEnv, ok := e.resolveEnv(devEnvID)
	if !ok {
		return Task{}, fmt.Errorf("dev environment not found: %q", devEnvID)
	}
	reviewEnv, ok := e.resolveEnv(reviewEnvID)
	if !ok {
		return Task{}, fmt.Errorf("review environment not found: %q", reviewEnvID)
	}

	// #17: Canonicalize bare Linux path to devEnv's WSL UNC path and validate BOTH envs.
	projectRoot := envscan.CanonicalizeProjectPath(rawProjectRoot, devEnv)
	if _, err := envscan.TranslatePathBetweenEnvs(projectRoot, devEnv, devEnv); err != nil {
		return Task{}, fmt.Errorf("project path incompatible with dev environment %q (%s): %w", envDisplayLabel(devEnv), devEnv.ID, err)
	}
	if _, err := envscan.TranslatePathBetweenEnvs(projectRoot, devEnv, reviewEnv); err != nil {
		return Task{}, fmt.Errorf("project path incompatible with review environment %q (%s): %w", envDisplayLabel(reviewEnv), reviewEnv.ID, err)
	}

	repoStatus, repoErr := gitops.DetectRepoStatus(ctx, projectRoot)
	reqBaseRef := strings.TrimSpace(req.BaseRef)
	baseRef := reqBaseRef
	if baseRef == "" && repoErr == nil && repoStatus.IsRepo {
		if repoStatus.Branch != "" && repoStatus.Branch != "(detached)" {
			baseRef = repoStatus.Branch
		} else {
			baseRef = "HEAD"
		}
	}

	var (
		worktreePath     string
		branch           string
		baseSHA          string
		resolvedRoot     = projectRoot
		isExistingBranch bool
		matLinked        []string
	)
	if repoErr == nil && repoStatus.IsRepo && repoStatus.RepoRoot != "" {
		resolvedRoot = repoStatus.RepoRoot
	}

	materializeDeps := req.UseWorktree
	if req.MaterializeDeps != nil {
		materializeDeps = req.UseWorktree && *req.MaterializeDeps
	}

	if req.UseWorktree {
		if repoErr != nil || !repoStatus.IsRepo {
			return Task{}, fmt.Errorf("cannot create isolated worktree: %s is not a git repository", projectRoot)
		}
		branch = gitops.SanitizeBranchName(req.Branch)
		if branch != "" {
			if branches, berr := gitops.ListBranches(ctx, resolvedRoot); berr == nil {
				for _, br := range branches {
					if br.Name == branch {
						isExistingBranch = true
						break
					}
				}
			}
		} else {
			seq := int(e.branchSeq.Add(1))
			e.mu.RLock()
			taskCount := len(e.cachedTasks)
			e.mu.RUnlock()
			if taskCount+1 > seq {
				seq = taskCount + 1
			}
			branch = gitops.BranchNameFromTask(title, seq)
		}
		wtRes, err := gitops.CreateWorktree(ctx, gitops.CreateWorktreeOptions{
			RepoDir: resolvedRoot,
			Branch:  branch,
			BaseRef: baseRef,
			CopyEnv: true,
		})
		if err != nil {
			return Task{}, fmt.Errorf("create worktree: %w", err)
		}
		// Re-validate translated paths for the sibling worktree across both environments.
		if _, err := envscan.TranslatePathBetweenEnvs(wtRes.WorktreePath, devEnv, devEnv); err != nil {
			_ = gitops.RemoveWorktreeSafely(ctx, wtRes.RepoRoot, wtRes.WorktreePath, wtRes.Branch, true, isExistingBranch)
			return Task{}, fmt.Errorf("worktree path incompatible with dev environment %q: %w", envDisplayLabel(devEnv), err)
		}
		if _, err := envscan.TranslatePathBetweenEnvs(wtRes.WorktreePath, devEnv, reviewEnv); err != nil {
			_ = gitops.RemoveWorktreeSafely(ctx, wtRes.RepoRoot, wtRes.WorktreePath, wtRes.Branch, true, isExistingBranch)
			return Task{}, fmt.Errorf("worktree path incompatible with review environment %q: %w", envDisplayLabel(reviewEnv), err)
		}
		if materializeDeps {
			if matRes, matErr := gitops.MaterializeWorktreeDeps(ctx, wtRes.RepoRoot, wtRes.WorktreePath, nil); matErr == nil && len(matRes.Linked) > 0 {
				matLinked = matRes.Linked
			}
		}
		resolvedRoot = wtRes.RepoRoot
		worktreePath = wtRes.WorktreePath
		branch = wtRes.Branch
		if sha, mErr := gitops.MergeBase(ctx, worktreePath, baseRef); mErr == nil && sha != "" {
			baseSHA = sha
		} else if sha, hErr := gitops.MergeBase(ctx, worktreePath, "HEAD"); hErr == nil && sha != "" {
			baseSHA = sha
		} else {
			baseSHA = repoStatus.HeadSHA
		}
	} else if repoErr == nil && repoStatus.IsRepo {
		// #15: Always capture immutable BaseSHA at creation time for non-isolated mode.
		branch = repoStatus.Branch
		if reqBaseRef != "" {
			if sha, mErr := gitops.MergeBase(ctx, resolvedRoot, reqBaseRef); mErr == nil && sha != "" {
				baseSHA = sha
			}
		}
		if baseSHA == "" {
			if sha, mErr := gitops.MergeBase(ctx, resolvedRoot, "HEAD"); mErr == nil && sha != "" {
				baseSHA = sha
			} else if repoStatus.HeadSHA != "" && repoStatus.HeadSHA != "(initial)" {
				baseSHA = repoStatus.HeadSHA
			}
		}
	}

	devAgent := strings.TrimSpace(req.DevAgent)
	if devAgent == "" {
		devAgent = DefaultDevAgent
	}
	reviewAgent := strings.TrimSpace(req.ReviewAgent)
	if reviewAgent == "" {
		reviewAgent = DefaultReviewAgent
	}
	packID := ""
	if pack != nil {
		packID = pack.ID
	}
	now := time.Now().UTC()
	task := Task{
		ID:               newID("task"),
		Title:            title,
		ProjectRoot:      resolvedRoot,
		WorktreePath:     worktreePath,
		Branch:           branch,
		BaseRef:          baseRef,
		BaseSHA:          baseSHA,
		UseWorktree:      req.UseWorktree,
		MaterializeDeps:  materializeDeps,
		IsExistingBranch: isExistingBranch,
		DevEnvID:         devEnv.ID,
		DevEnvLabel:      envDisplayLabel(devEnv),
		DevAgent:         devAgent,
		DevModel:         strings.TrimSpace(req.DevModel),
		DevEffort:        strings.TrimSpace(req.DevEffort),
		ReviewEnvID:      reviewEnv.ID,
		ReviewEnvLabel:   envDisplayLabel(reviewEnv),
		ReviewAgent:      reviewAgent,
		ReviewModel:      strings.TrimSpace(req.ReviewModel),
		ReviewEffort:     strings.TrimSpace(req.ReviewEffort),
		ContextPackID:    packID,
		AutoReviewLoop:   req.AutoReviewLoop,
		MaxRounds:        ClampMaxRounds(req.MaxRounds),
		CurrentRound:     0,
		Status:           StatusPlanning,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := e.saveTask(task); err != nil {
		if req.UseWorktree && worktreePath != "" {
			_ = gitops.RemoveWorktreeSafely(ctx, resolvedRoot, worktreePath, branch, true, isExistingBranch)
		}
		return Task{}, err
	}
	if len(matLinked) > 0 {
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  task.ID,
			Role:    RoleSystem,
			Kind:    TurnKindCheckpoint,
			Title:   "Linked shared dependencies",
			Content: strings.Join(matLinked, ", "),
		})
	}
	e.notifyStructural(task.ID)
	return task, nil
}

// DeleteTask closes any active clients for taskID, optionally removes its isolated worktree, and deletes stored records.
func (e *Engine) DeleteTask(ctx context.Context, taskID string, removeWorktree bool) error {
	unlock := e.lockTaskOp(taskID)
	defer unlock()

	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}

	e.closeTaskClient(taskID, RoleAGY)
	e.closeTaskClient(taskID, RoleCodex)

	e.mu.Lock()
	delete(e.live, taskID)
	delete(e.inFlightDev, taskID)
	delete(e.inFlightReview, taskID)
	delete(e.pendingInteractions, taskID)
	e.mu.Unlock()

	if ok && removeWorktree && task.UseWorktree && task.WorktreePath != "" {
		if rerr := gitops.RemoveWorktreeSafely(ctx, task.ProjectRoot, task.WorktreePath, task.Branch, removeWorktree, task.IsExistingBranch); rerr != nil {
			return fmt.Errorf("remove worktree: %w", rerr)
		}
	}
	if err := e.store.DeleteTask(taskID); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.cachedTasks, taskID)
	delete(e.cachedCounts, taskID)
	e.mu.Unlock()

	e.taskOpMuMapMu.Lock()
	delete(e.taskOpMus, taskID)
	e.taskOpMuMapMu.Unlock()

	e.notifyStructural(taskID)
	return nil
}

// PauseTaskWorktree closes active agent sessions, saves any dirty worktree changes to a WIP commit
// on its branch, removes the worktree directory so main can check out the branch, and marks the task paused.
func (e *Engine) PauseTaskWorktree(ctx context.Context, taskID string) (gitops.PausedWorktreeInfo, error) {
	unlock := e.lockTaskOp(taskID)
	defer unlock()

	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return gitops.PausedWorktreeInfo{}, err
	}
	if !ok {
		return gitops.PausedWorktreeInfo{}, fmt.Errorf("task not found: %s", taskID)
	}
	if !task.UseWorktree || task.WorktreePath == "" {
		return gitops.PausedWorktreeInfo{}, fmt.Errorf("task %s does not have an active isolated worktree", taskID)
	}
	if task.Status == StatusMerged {
		return gitops.PausedWorktreeInfo{}, fmt.Errorf("cannot pause merged task %s", taskID)
	}
	if task.Status == StatusPaused {
		return gitops.PausedWorktreeInfo{}, fmt.Errorf("task %s is already paused", taskID)
	}

	// #11: Immediately clear & persist ApprovedFingerprint before mutating the worktree.
	if task.ApprovedFingerprint != "" {
		task.ApprovedFingerprint = ""
		task.UpdatedAt = time.Now().UTC()
		if err := e.saveTask(task); err != nil {
			return gitops.PausedWorktreeInfo{}, err
		}
		e.notifyStructural(taskID)
	}

	e.closeTaskClient(taskID, RoleAGY)
	e.closeTaskClient(taskID, RoleCodex)
	e.mu.Lock()
	delete(e.inFlightDev, taskID)
	delete(e.inFlightReview, taskID)
	delete(e.pendingInteractions, taskID)
	if st := e.live[taskID]; st != nil {
		st.devText.Reset()
		st.devThinking.Reset()
		st.reviewText.Reset()
		st.reviewThinking.Reset()
		st.streamingText = ""
		st.streamingThinking = ""
		st.streamingTool = ""
		st.preInteractionStatus = ""
		st.devHadError = false
		st.devErrMsg = ""
		st.devHad429 = false
		st.reviewHadError = false
		st.reviewErrMsg = ""
		st.reviewedTreeFP = ""
	}
	e.mu.Unlock()

	info, err := gitops.PauseWorktreeToBranch(ctx, task.ProjectRoot, task.WorktreePath, task.Branch)
	if err != nil {
		return info, fmt.Errorf("pause worktree: %w", err)
	}

	branch := firstNonEmpty(info.Branch, task.Branch)
	task.WorktreePath = ""
	task.PausedBranch = branch
	if task.Branch == "" {
		task.Branch = branch
	}
	task.Status = StatusPaused
	task.ApprovedFingerprint = ""
	task.UnreadAttention = false
	task.LastError = ""
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return info, err
	}

	detail := branch
	if info.WIPCommitSHA != "" {
		detail = fmt.Sprintf("%s (WIP %s)", branch, shortSHA(info.WIPCommitSHA))
	}
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    RoleSystem,
		Kind:    TurnKindCheckpoint,
		Title:   "Worktree Paused",
		Content: detail,
	})
	e.notifyStructural(taskID)
	return info, nil
}

// ResumeTaskWorktree recreates an isolated worktree from the task's paused branch (optionally
// rematerializing shared dependency folders) and transitions the task back to planning.
func (e *Engine) ResumeTaskWorktree(ctx context.Context, taskID string) (Task, error) {
	unlock := e.lockTaskOp(taskID)
	defer unlock()

	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return Task{}, err
	}
	if !ok {
		return Task{}, fmt.Errorf("task not found: %s", taskID)
	}
	branch := firstNonEmpty(task.PausedBranch, task.Branch)
	if task.Status != StatusPaused || branch == "" {
		return Task{}, fmt.Errorf("task %s is not paused on a recoverable branch", taskID)
	}

	wtInfo, err := gitops.ResumeWorktreeFromBranch(ctx, task.ProjectRoot, branch, task.MaterializeDeps)
	if err != nil {
		return Task{}, fmt.Errorf("resume worktree: %w", err)
	}
	if strings.TrimSpace(wtInfo.Path) == "" {
		return Task{}, fmt.Errorf("resume worktree returned empty path for branch %s", branch)
	}

	task.WorktreePath = wtInfo.Path
	if wtInfo.Branch != "" {
		task.Branch = wtInfo.Branch
	}
	task.PausedBranch = ""
	task.Status = StatusPlanning
	task.UnreadAttention = false
	task.LastError = ""
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return Task{}, err
	}
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    RoleSystem,
		Kind:    TurnKindCheckpoint,
		Title:   "Worktree Resumed",
		Content: fmt.Sprintf("%s (%s)", task.Branch, task.WorktreePath),
	})
	e.notifyStructural(taskID)
	return task, nil
}

// UpdateTaskModels updates the AGY and Codex model / reasoning effort selections for a task
// and recycles idle/live handles whose model changed so the next turn launches with the new selection.
func (e *Engine) UpdateTaskModels(taskID, devModel, devEffort, reviewModel, reviewEffort string) error {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	newDevModel := strings.TrimSpace(devModel)
	newDevEffort := strings.TrimSpace(devEffort)
	newRevModel := strings.TrimSpace(reviewModel)
	newRevEffort := strings.TrimSpace(reviewEffort)

	devChanged := task.DevModel != newDevModel || task.DevEffort != newDevEffort
	revChanged := task.ReviewModel != newRevModel || task.ReviewEffort != newRevEffort

	task.DevModel = newDevModel
	task.DevEffort = newDevEffort
	task.ReviewModel = newRevModel
	task.ReviewEffort = newRevEffort
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return err
	}
	if devChanged {
		e.closeTaskClient(taskID, RoleAGY)
	}
	if revChanged {
		e.closeTaskClient(taskID, RoleCodex)
	}
	e.notifyStructural(taskID)
	return nil
}

// ListTaskCheckpoints returns ordered, deduplicated checkpoint refs recorded across review rounds,
// checkpoint turns, and LastCheckpointRef for taskID.
func (e *Engine) ListTaskCheckpoints(taskID string) []string {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok {
		return nil
	}
	const ckptPrefix = "refs/agent_deck/checkpoints/"
	seen := make(map[string]struct{})
	var refs []string
	addRef := func(ref string) {
		r := strings.TrimSpace(ref)
		if r == "" {
			return
		}
		if _, dup := seen[r]; dup {
			return
		}
		seen[r] = struct{}{}
		refs = append(refs, r)
	}

	if rounds, rerr := e.store.ListRounds(taskID); rerr == nil {
		for _, rd := range rounds {
			if strings.HasPrefix(strings.TrimSpace(rd.BeforeRef), ckptPrefix) {
				addRef(rd.BeforeRef)
			}
			if strings.TrimSpace(rd.AfterRef) != "" {
				addRef(rd.AfterRef)
			}
		}
	}
	if turns, terr := e.store.ListTurns(taskID); terr == nil {
		for _, tr := range turns {
			if tr.Kind == TurnKindCheckpoint && strings.HasPrefix(strings.TrimSpace(tr.Title), ckptPrefix) {
				addRef(tr.Title)
			}
		}
	}
	if strings.TrimSpace(task.LastCheckpointRef) != "" {
		addRef(task.LastCheckpointRef)
	}
	return refs
}

// InjectWorkspaceSnippet attaches a code snippet from Code Workspace as an unsent DiffNote on taskID,
// ready to be inspected or dispatched to AGY in the next turn.
func (e *Engine) InjectWorkspaceSnippet(taskID, file string, lineStart, lineEnd int, snippet string) error {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	cleanFile := strings.TrimSpace(file)
	cleanSnippet := strings.TrimSpace(snippet)
	if cleanFile == "" && cleanSnippet == "" {
		return fmt.Errorf("workspace snippet file and content cannot both be empty")
	}
	if cleanFile == "" {
		cleanFile = "(workspace)"
	} else {
		cleanFile = relativizeToTask(task, cleanFile)
	}
	body := cleanSnippet
	if body == "" {
		body = formatLocation(cleanFile, lineStart, lineEnd)
	} else if len(body) > 8192 {
		body = truncateUTF8(body, 8192)
	}
	_, err = e.AddDiffNote(taskID, cleanFile, lineStart, lineEnd, body)
	return err
}

// RecordDecision appends a durable system decision entry (TurnKindPlan / RoleSystem) to the task timeline.
func (e *Engine) RecordDecision(taskID, decision string) error {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	clean := strings.TrimSpace(decision)
	if clean == "" {
		return fmt.Errorf("decision cannot be empty")
	}
	if _, err := e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    RoleSystem,
		Kind:    TurnKindPlan,
		Title:   "Decision",
		Content: clean,
	}); err != nil {
		return err
	}
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return err
	}
	e.notifyStructural(taskID)
	return nil
}

// HandleExternalStatusEvent matches an external CLI hook or terminal OSC status event by working directory,
// marks unread attention when the external program finishes, blocks, or errors, and triggers UI refresh.
func (e *Engine) HandleExternalStatusEvent(workDir, state, _ string) (string, bool) {
	normEv := normalizeWorkDirForMatch(workDir)
	if normEv == "" {
		return "", false
	}
	tasks := e.Tasks()
	if len(tasks) == 0 {
		return "", false
	}
	var matched *Task
	for i := range tasks {
		t := &tasks[i]
		if t.Status == StatusMerged {
			continue
		}
		if normDir := normalizeWorkDirForMatch(t.WorkDir()); normDir != "" && normDir == normEv {
			matched = t
			break
		}
	}
	if matched == nil {
		for i := range tasks {
			t := &tasks[i]
			if t.Status == StatusMerged || t.WorktreePath == "" {
				continue
			}
			if normWT := normalizeWorkDirForMatch(t.WorktreePath); normWT != "" && strings.HasPrefix(normEv, normWT+"/") {
				matched = t
				break
			}
		}
	}
	if matched == nil {
		return "", false
	}

	st := strings.ToLower(strings.TrimSpace(state))
	if st == "waiting" || st == "error" || st == "done" {
		if !matched.UnreadAttention {
			matched.UnreadAttention = true
			matched.UpdatedAt = time.Now().UTC()
			_ = e.saveTask(*matched)
		}
	}
	e.notifyStructural(matched.ID)
	return matched.ID, true
}

// SendToDev starts or resumes the task's AGY session in DevEnv and sends the user prompt (or mid-turn steer).
func (e *Engine) SendToDev(ctx context.Context, taskID, text string, steer bool) error {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return fmt.Errorf("prompt text cannot be empty")
	}
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	if task.Status == StatusMerged {
		return fmt.Errorf("cannot send prompt to merged task %s", taskID)
	}
	if task.Status == StatusPaused {
		return fmt.Errorf("task %s worktree is paused; resume worktree first", taskID)
	}
	if e.isReviewInFlight(taskID) {
		return fmt.Errorf("cannot send to dev while Codex review is in progress for task %s", taskID)
	}

	isFirstTurn := true
	if turns, terr := e.store.ListTurns(taskID); terr == nil {
		for _, tr := range turns {
			if tr.Role == RoleUser && tr.Kind == TurnKindMessage {
				isFirstTurn = false
				break
			}
		}
	}
	pack := e.resolveTaskContextPack(task)
	promptText := clean
	if !steer {
		promptText = BuildDevPrompt(task, pack, clean, isFirstTurn)
	}
	return e.sendToDevInternal(ctx, task, clean, promptText, steer, StatusDeveloping)
}

func (e *Engine) sendToDevInternal(
	ctx context.Context,
	task Task,
	displayText string,
	promptText string,
	steer bool,
	targetStatus TaskStatus,
) error {
	// #10: Enforce strict dev/review mutual exclusion under lock.
	e.mu.Lock()
	if e.inFlightReview[task.ID] {
		e.mu.Unlock()
		return fmt.Errorf("cannot send to dev while Codex review is in progress for task %s", task.ID)
	}
	wasInFlightDev := e.inFlightDev[task.ID]
	if !steer {
		e.inFlightDev[task.ID] = true
	}
	e.mu.Unlock()

	clearInFlight := !steer
	defer func() {
		if clearInFlight && !wasInFlightDev {
			e.mu.Lock()
			delete(e.inFlightDev, task.ID)
			e.mu.Unlock()
		}
	}()

	// #11: Immediately clear & persist stale ApprovedFingerprint when dev work starts.
	if task.ApprovedFingerprint != "" {
		task.ApprovedFingerprint = ""
		task.UpdatedAt = time.Now().UTC()
		if err := e.saveTask(task); err != nil {
			return err
		}
		e.notifyStructural(task.ID)
	}

	devEnv, ok := e.resolveEnv(task.DevEnvID)
	if !ok {
		return fmt.Errorf("dev environment not found: %q", task.DevEnvID)
	}
	devWorkDir, err := envscan.TranslatePathBetweenEnvs(task.WorkDir(), devEnv, devEnv)
	if err != nil {
		return fmt.Errorf("translate workdir for dev environment %q: %w", envDisplayLabel(devEnv), err)
	}

	if displayText != "" {
		if _, err := e.store.AppendTurn(TurnEntry{
			TaskID:  task.ID,
			Role:    RoleUser,
			Kind:    TurnKindMessage,
			Content: displayText,
		}); err != nil {
			return err
		}
	}

	handle, err := e.ensureClient(ctx, &task, RoleAGY, devEnv, devWorkDir, false)
	if err != nil {
		task.Status = StatusError
		task.LastError = err.Error()
		task.ApprovedFingerprint = ""
		task.UnreadAttention = true
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  task.ID,
			Role:    RoleSystem,
			Kind:    TurnKindError,
			Title:   "Dev session start failed",
			Content: err.Error(),
		})
		e.notifyStructural(task.ID)
		return err
	}

	// Prepare turn live state and status BEFORE SendPrompt to eliminate races with instant events.
	e.mu.Lock()
	st := e.liveLocked(task.ID)
	if !steer {
		st.devText.Reset()
		st.devThinking.Reset()
		st.streamingText = ""
		st.streamingThinking = ""
		st.streamingTool = ""
		st.devHadError = false
		st.devErrMsg = ""
		st.devHad429 = false
		e.clearPendingInteractionsForRoleLocked(task.ID, RoleAGY)
	}
	e.mu.Unlock()

	task.Status = targetStatus
	task.LastError = ""
	task.ApprovedFingerprint = ""
	task.UnreadAttention = false
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return err
	}
	e.notifyStructural(task.ID)

	clearInFlight = false
	if _, err := handle.client.SendPrompt(ctx, agentrpc.PromptOptions{
		Text:  promptText,
		Steer: steer,
	}); err != nil {
		// #25: Clean up dead client, in-flight flag, and stale interactions so retry works cleanly.
		e.mu.Lock()
		delete(e.inFlightDev, task.ID)
		e.clearPendingInteractionsForRoleLocked(task.ID, RoleAGY)
		e.mu.Unlock()
		e.closeTaskClient(task.ID, RoleAGY)
		e.handleSendError(task.ID, RoleAGY, devEnv, err)
		return err
	}
	return nil
}

// ReplyInteraction answers a specific queued approval/question request identified by reqID.
func (e *Engine) ReplyInteraction(ctx context.Context, taskID, reqID string, reply agentrpc.InteractionReply) error {
	cleanReqID := strings.TrimSpace(reqID)
	if cleanReqID == "" {
		return fmt.Errorf("interaction request id cannot be empty")
	}
	if strings.TrimSpace(reply.RequestID) != "" && strings.TrimSpace(reply.RequestID) != cleanReqID {
		return fmt.Errorf("interaction reply request id %q does not match %q", reply.RequestID, cleanReqID)
	}
	reply.RequestID = cleanReqID

	e.mu.Lock()
	q := e.pendingInteractions[taskID]
	matchIdx := -1
	for i, item := range q {
		if item != nil && item.Request.ID == cleanReqID {
			matchIdx = i
			break
		}
	}
	if matchIdx < 0 {
		e.mu.Unlock()
		return fmt.Errorf("pending interaction %q not found for task %s", cleanReqID, taskID)
	}
	pending := cloneActiveInteraction(q[matchIdx])
	var handle *clientHandle
	if pending.Role == RoleCodex {
		handle = e.reviewClients[taskID]
	} else {
		handle = e.devClients[taskID]
	}
	if handle == nil {
		e.mu.Unlock()
		return fmt.Errorf("no active %s client for task %s", pending.Role, taskID)
	}

	remaining := make([]*ActiveInteraction, 0, len(q)-1)
	remaining = append(remaining, q[:matchIdx]...)
	remaining = append(remaining, q[matchIdx+1:]...)
	if len(remaining) == 0 {
		delete(e.pendingInteractions, taskID)
	} else {
		e.pendingInteractions[taskID] = remaining
	}
	moreRemaining := len(remaining) > 0

	var restoreStatus TaskStatus
	if !moreRemaining {
		if st := e.live[taskID]; st != nil {
			restoreStatus = st.preInteractionStatus
			st.preInteractionStatus = ""
		}
		if restoreStatus == "" {
			if pending.Role == RoleCodex {
				restoreStatus = StatusReviewing
			} else {
				restoreStatus = StatusDeveloping
			}
		}
	}
	e.mu.Unlock()

	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}

	if moreRemaining {
		task.Status = StatusAwaitingInput
		task.UnreadAttention = true
	} else {
		task.Status = restoreStatus
		task.UnreadAttention = false
	}
	task.UpdatedAt = time.Now().UTC()
	_ = e.saveTask(task)
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    RoleUser,
		Kind:    TurnKindInteraction,
		Title:   pending.Request.Title,
		Content: formatInteractionReply(pending.Request, reply),
	})
	e.notifyStructural(taskID)

	if err := handle.client.ReplyInteraction(ctx, cleanReqID, reply); err != nil {
		e.mu.Lock()
		cur := e.pendingInteractions[taskID]
		insertAt := matchIdx
		if insertAt > len(cur) {
			insertAt = len(cur)
		}
		restored := make([]*ActiveInteraction, 0, len(cur)+1)
		restored = append(restored, cur[:insertAt]...)
		restored = append(restored, pending)
		restored = append(restored, cur[insertAt:]...)
		e.pendingInteractions[taskID] = restored
		if !moreRemaining {
			st := e.liveLocked(taskID)
			st.preInteractionStatus = restoreStatus
		}
		e.mu.Unlock()

		task.Status = StatusAwaitingInput
		task.LastError = err.Error()
		task.UnreadAttention = true
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
		return err
	}
	return nil
}

// CancelActive cancels any active dev or review turn for taskID and settles the task cleanly.
func (e *Engine) CancelActive(ctx context.Context, taskID string) error {
	e.mu.Lock()
	devH := e.devClients[taskID]
	revH := e.reviewClients[taskID]
	delete(e.inFlightDev, taskID)
	delete(e.inFlightReview, taskID)
	delete(e.pendingInteractions, taskID)
	if st := e.live[taskID]; st != nil {
		st.preInteractionStatus = ""
		st.streamingTool = ""
	}
	e.mu.Unlock()

	var firstErr error
	if devH != nil {
		if err := devH.client.CancelTurn(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if revH != nil {
		if err := revH.client.CancelTurn(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if task, ok, err := e.store.GetTask(taskID); err == nil && ok && task.Status != StatusMerged {
		switch {
		case task.CurrentRound > 0:
			task.Status = StatusTriage
		case task.LastCheckpointRef != "":
			task.Status = StatusAwaitingReview
		default:
			task.Status = StatusPlanning
		}
		task.UnreadAttention = false
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
	}
	return firstErr
}

// TriggerCodexReview captures a monotonic turn checkpoint and pre-review tree fingerprint, computes the diff
// fail-closed, opens/resumes Codex in strict read-only mode on ReviewEnv, and requests a schema-constrained review report.
func (e *Engine) TriggerCodexReview(ctx context.Context, taskID string) error {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	if task.Status == StatusMerged {
		return fmt.Errorf("cannot review merged task %s", taskID)
	}
	if task.Status == StatusPaused {
		return fmt.Errorf("task %s worktree is paused; resume worktree first", taskID)
	}

	// #10: Enforce strict dev/review mutual exclusion and pending-interaction guard.
	e.mu.Lock()
	if e.inFlightReview[taskID] {
		e.mu.Unlock()
		return fmt.Errorf("review already in progress for task %s", taskID)
	}
	if e.inFlightDev[taskID] {
		e.mu.Unlock()
		return fmt.Errorf("dev turn is in progress for task %s; wait or cancel before starting review", taskID)
	}
	if len(e.pendingInteractions[taskID]) > 0 {
		e.mu.Unlock()
		return fmt.Errorf("task %s has pending interaction(s); resolve before starting review", taskID)
	}
	e.inFlightReview[taskID] = true
	e.mu.Unlock()

	clearInFlight := true
	defer func() {
		if clearInFlight {
			e.mu.Lock()
			delete(e.inFlightReview, taskID)
			e.mu.Unlock()
		}
	}()

	// #11: Immediately clear & persist stale ApprovedFingerprint when a new review starts.
	if task.ApprovedFingerprint != "" {
		task.ApprovedFingerprint = ""
		task.UpdatedAt = time.Now().UTC()
		if err := e.saveTask(task); err != nil {
			return err
		}
		e.notifyStructural(task.ID)
	}

	abortReview := func(title string, abortErr error) error {
		task.Status = StatusError
		task.LastError = abortErr.Error()
		task.ApprovedFingerprint = ""
		task.UnreadAttention = true
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  task.ID,
			Role:    RoleSystem,
			Kind:    TurnKindError,
			Title:   title,
			Content: abortErr.Error(),
		})
		e.notifyStructural(task.ID)
		return abortErr
	}

	reviewEnv, ok := e.resolveEnv(task.ReviewEnvID)
	if !ok {
		return abortReview("Review environment missing", fmt.Errorf("review environment not found: %q", task.ReviewEnvID))
	}
	var reviewWorkDir string
	if devEnv, hasDev := e.resolveEnv(task.DevEnvID); hasDev {
		reviewWorkDir, err = envscan.TranslatePathBetweenEnvs(task.WorkDir(), devEnv, reviewEnv)
	} else {
		reviewWorkDir, err = envscan.TranslatePathForEnv(task.WorkDir(), reviewEnv)
	}
	if err != nil {
		return abortReview("Review path translation failed", fmt.Errorf("translate workdir for review environment %q: %w", envDisplayLabel(reviewEnv), err))
	}

	roundNo := task.CurrentRound + 1
	rounds, _ := e.store.ListRounds(taskID)
	beforeRef := task.BaseSHA
	if beforeRef == "" {
		beforeRef = task.BaseRef
	}
	if roundNo >= 2 && len(rounds) > 0 {
		if prevAfter := strings.TrimSpace(rounds[len(rounds)-1].AfterRef); prevAfter != "" {
			beforeRef = prevAfter
		}
	}

	// #13 & #14: Monotonic checkpoint sequence + fail-closed abort on checkpoint failure.
	nextSeq := task.CheckpointSeq + 1
	cp, cpErr := gitops.CreateTurnCheckpointWithSeq(ctx, task.WorkDir(), task.ID, roundNo, nextSeq)
	if cpErr != nil || strings.TrimSpace(cp.Ref) == "" {
		if cpErr == nil {
			cpErr = fmt.Errorf("checkpoint returned empty ref")
		}
		return abortReview("Review checkpoint failed", fmt.Errorf("create review checkpoint: %w", cpErr))
	}
	task.CheckpointSeq = nextSeq
	afterRef := cp.Ref
	task.LastCheckpointRef = cp.Ref

	// #5, #12, #14: Capture pre-review tree-content fingerprint BEFORE Codex starts.
	var reviewedTreeFP string
	if strings.TrimSpace(cp.TreeSHA) != "" {
		reviewedTreeFP = "tree:" + strings.TrimSpace(cp.TreeSHA)
	} else {
		fp, fpErr := gitops.ComputeTreeContentFingerprint(ctx, task.WorkDir())
		if fpErr != nil || strings.TrimSpace(fp) == "" {
			if fpErr == nil {
				fpErr = fmt.Errorf("empty tree content fingerprint")
			}
			return abortReview("Review fingerprint failed", fmt.Errorf("compute tree content fingerprint: %w", fpErr))
		}
		reviewedTreeFP = strings.TrimSpace(fp)
	}

	// #14 & #15: Fail-closed diff computation (pinning BaseSHA in non-isolated mode).
	diff, diffErr := e.computeReviewDiff(ctx, task, roundNo, beforeRef, afterRef)
	if diffErr != nil {
		return abortReview("Review diff failed", diffErr)
	}

	prevOpen := e.collectOpenFindings(taskID)
	pack := e.resolveTaskContextPack(task)
	reviewPrompt := BuildCodexReviewPrompt(task, roundNo, diff, prevOpen, pack)

	handle, err := e.ensureClient(ctx, &task, RoleCodex, reviewEnv, reviewWorkDir, true)
	if err != nil {
		return abortReview("Review session start failed", err)
	}

	e.mu.Lock()
	st := e.liveLocked(taskID)
	st.reviewText.Reset()
	st.reviewThinking.Reset()
	st.streamingText = ""
	st.streamingThinking = ""
	st.streamingTool = ""
	st.reviewHadError = false
	st.reviewErrMsg = ""
	st.reviewRoundNo = roundNo
	st.reviewBeforeRef = beforeRef
	st.reviewAfterRef = afterRef
	st.reviewedTreeFP = reviewedTreeFP
	st.reviewStartedAt = time.Now().UTC()
	e.clearPendingInteractionsForRoleLocked(taskID, RoleCodex)
	e.mu.Unlock()

	task.Status = StatusReviewing
	task.LastError = ""
	task.ApprovedFingerprint = ""
	task.UnreadAttention = false
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return err
	}
	e.notifyStructural(task.ID)

	clearInFlight = false
	if _, err := handle.client.SendPrompt(ctx, agentrpc.PromptOptions{
		Text:         reviewPrompt,
		OutputSchema: ReviewOutputJSONSchema(),
	}); err != nil {
		// #25: Close & remove dead client, clear in-flight flag and stale interactions so retry works cleanly.
		e.mu.Lock()
		delete(e.inFlightReview, taskID)
		e.clearPendingInteractionsForRoleLocked(taskID, RoleCodex)
		e.mu.Unlock()
		e.closeTaskClient(taskID, RoleCodex)
		e.handleSendError(task.ID, RoleCodex, reviewEnv, err)
		return err
	}
	return nil
}

func (e *Engine) computeReviewDiff(ctx context.Context, task Task, roundNo int, beforeRef, afterRef string) (gitops.BaseDiffSummary, error) {
	if roundNo >= 2 && beforeRef != "" && afterRef != "" && beforeRef != afterRef {
		d, err := gitops.DiffCheckpoints(ctx, task.WorkDir(), beforeRef, afterRef, defaultReviewPatchBytes)
		if err != nil {
			return gitops.BaseDiffSummary{}, fmt.Errorf("diff checkpoints %s..%s: %w", beforeRef, afterRef, err)
		}
		if len(d.Files) > 0 || strings.TrimSpace(d.Patch) != "" {
			return d, nil
		}
	}
	baseRef := effectiveDiffBaseRef(task)
	d, err := gitops.DiffAgainstBase(ctx, task.WorkDir(), baseRef, true, defaultReviewPatchBytes)
	if err != nil {
		return gitops.BaseDiffSummary{}, fmt.Errorf("diff against base %s: %w", baseRef, err)
	}
	return d, nil
}

func (e *Engine) collectOpenFindings(taskID string) []Finding {
	all, err := e.store.ListFindings(taskID)
	if err != nil || len(all) == 0 {
		return nil
	}
	var open []Finding
	for _, f := range all {
		switch f.Disposition {
		case DispositionIgnored, DispositionVerified:
			continue
		default:
			open = append(open, f)
		}
	}
	return open
}

// ToggleFindingSelection toggles a finding between selected and pending (selecting it if currently ignored).
func (e *Engine) ToggleFindingSelection(taskID, findingID string) error {
	findings, err := e.store.ListFindings(taskID)
	if err != nil {
		return err
	}
	for _, f := range findings {
		if f.ID == findingID {
			next := DispositionSelected
			if f.Disposition == DispositionSelected {
				next = DispositionPending
			}
			if err := e.store.UpdateFindingDisposition(taskID, findingID, next, ""); err != nil {
				return err
			}
			e.refreshCachedCounts(taskID)
			e.notifyStructural(taskID)
			return nil
		}
	}
	return fmt.Errorf("finding not found: %s", findingID)
}

// IgnoreFinding marks a finding as ignored so it is excluded from fix prompts and open finding checks.
func (e *Engine) IgnoreFinding(taskID, findingID string) error {
	if err := e.store.UpdateFindingDisposition(taskID, findingID, DispositionIgnored, ""); err != nil {
		return err
	}
	e.refreshCachedCounts(taskID)
	e.notifyStructural(taskID)
	return nil
}

// AddDiffNote attaches a human line-anchored note to taskID for inclusion in the next fix turn.
func (e *Engine) AddDiffNote(taskID, file string, lineStart, lineEnd int, body string) (DiffNote, error) {
	if _, ok, err := e.store.GetTask(taskID); err != nil {
		return DiffNote{}, err
	} else if !ok {
		return DiffNote{}, fmt.Errorf("task not found: %s", taskID)
	}
	cleanFile := strings.TrimSpace(file)
	cleanBody := strings.TrimSpace(body)
	if cleanFile == "" {
		return DiffNote{}, fmt.Errorf("diff note file cannot be empty")
	}
	if cleanBody == "" {
		return DiffNote{}, fmt.Errorf("diff note body cannot be empty")
	}
	if lineStart < 0 {
		lineStart = 0
	}
	if lineEnd < lineStart {
		lineEnd = lineStart
	}
	note := DiffNote{
		ID:        newID("note"),
		TaskID:    taskID,
		File:      cleanFile,
		LineStart: lineStart,
		LineEnd:   lineEnd,
		Body:      cleanBody,
		CreatedAt: time.Now().UTC(),
	}
	if err := e.store.SaveNote(note); err != nil {
		return DiffNote{}, err
	}
	e.notifyStructural(taskID)
	return note, nil
}

// DeleteDiffNote removes a human diff note from taskID.
func (e *Engine) DeleteDiffNote(taskID, noteID string) error {
	if err := e.store.DeleteNote(taskID, noteID); err != nil {
		return err
	}
	e.notifyStructural(taskID)
	return nil
}

// SendSelectedFixesToDev sends all selected Codex findings and unsent human DiffNotes back to AGY.
func (e *Engine) SendSelectedFixesToDev(ctx context.Context, taskID string) error {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	if task.Status == StatusMerged {
		return fmt.Errorf("cannot send fixes to merged task %s", taskID)
	}
	if task.Status == StatusPaused {
		return fmt.Errorf("task %s worktree is paused; resume worktree first", taskID)
	}
	if e.isReviewInFlight(taskID) {
		return fmt.Errorf("cannot send fixes to dev while Codex review is in progress for task %s", taskID)
	}

	allFindings, err := e.store.ListFindings(taskID)
	if err != nil {
		return err
	}
	var (
		selected    []Finding
		selectedIDs []string
	)
	for _, f := range allFindings {
		if f.Disposition == DispositionSelected {
			selected = append(selected, f)
			selectedIDs = append(selectedIDs, f.ID)
		}
	}

	allNotes, err := e.store.ListNotes(taskID)
	if err != nil {
		return err
	}
	var (
		unsentNotes []DiffNote
		unsentIDs   []string
	)
	for _, n := range allNotes {
		if n.SentAt.IsZero() {
			unsentNotes = append(unsentNotes, n)
			unsentIDs = append(unsentIDs, n.ID)
		}
	}

	if len(selected) == 0 && len(unsentNotes) == 0 {
		return fmt.Errorf("no selected findings or unsent diff notes for task %s", taskID)
	}

	prompt := BuildFixFeedbackPrompt(task, selected, unsentNotes)
	summary := fmt.Sprintf("Fix %d selected finding(s) and %d diff note(s)", len(selected), len(unsentNotes))

	// Mark fixed/sent before SendPrompt so fast synchronous completions cannot race and be clobbered.
	if err := e.store.BatchUpdateFindingDispositions(taskID, selectedIDs, DispositionFixed); err != nil {
		return err
	}
	if err := e.store.MarkNotesSent(taskID, unsentIDs, time.Now().UTC()); err != nil {
		return err
	}
	e.refreshCachedCounts(taskID)

	if err := e.sendToDevInternal(ctx, task, summary, prompt, false, StatusFixing); err != nil {
		// Roll back selection/sent marks on dispatch failure so user can retry cleanly.
		_ = e.store.BatchUpdateFindingDispositions(taskID, selectedIDs, DispositionSelected)
		for _, n := range unsentNotes {
			n.SentAt = time.Time{}
			_ = e.store.SaveNote(n)
		}
		e.refreshCachedCounts(taskID)
		e.notifyStructural(taskID)
		return err
	}
	return nil
}

// SafeMergeTask runs fingerprint-verified safe merge of an approved isolated worktree branch into BaseRef.
func (e *Engine) SafeMergeTask(ctx context.Context, taskID string) (gitops.SafeMergeResult, error) {
	unlock := e.lockTaskOp(taskID)
	defer unlock()

	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return gitops.SafeMergeResult{}, err
	}
	if !ok {
		return gitops.SafeMergeResult{}, fmt.Errorf("task not found: %s", taskID)
	}
	if task.Status == StatusPaused {
		return gitops.SafeMergeResult{}, fmt.Errorf("task %s worktree is paused; resume worktree first", taskID)
	}
	if !task.UseWorktree || task.WorktreePath == "" || task.Branch == "" {
		return gitops.SafeMergeResult{}, fmt.Errorf("task %s does not use an isolated worktree branch", taskID)
	}
	if strings.TrimSpace(task.ApprovedFingerprint) == "" {
		return gitops.SafeMergeResult{}, fmt.Errorf("task %s has not been approved by Codex review yet", taskID)
	}
	e.mu.RLock()
	busy := e.inFlightDev[taskID] || e.inFlightReview[taskID]
	e.mu.RUnlock()
	if busy {
		return gitops.SafeMergeResult{}, fmt.Errorf("cannot merge task %s while an agent turn is in progress", taskID)
	}

	res, err := gitops.SafeMergeWorktree(ctx, task.ProjectRoot, task.WorktreePath, task.Branch, task.BaseRef, task.ApprovedFingerprint)
	if err != nil {
		task.LastError = err.Error()
		task.UnreadAttention = true
		if strings.Contains(strings.ToLower(err.Error()), "fingerprint") {
			task.ApprovedFingerprint = ""
			task.Status = StatusAwaitingReview
		}
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
		return res, err
	}
	if !res.Merged {
		task.LastError = res.Message
		task.UnreadAttention = true
		if strings.Contains(strings.ToLower(res.Message), "fingerprint") {
			task.ApprovedFingerprint = ""
			task.Status = StatusAwaitingReview
		}
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
		return res, nil
	}

	e.closeTaskClient(taskID, RoleAGY)
	e.closeTaskClient(taskID, RoleCodex)

	task.Status = StatusMerged
	task.UnreadAttention = false
	task.LastError = ""
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return res, err
	}
	msg := strings.TrimSpace(res.Message)
	if msg == "" {
		msg = fmt.Sprintf("Merged branch %s into %s (%s)", task.Branch, task.BaseRef, shortSHA(res.MergedSHA))
	}
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    RoleSystem,
		Kind:    TurnKindCheckpoint,
		Title:   "Merged",
		Content: msg,
	})
	e.notifyStructural(taskID)
	return res, nil
}

// HandoffFreshDevSession terminates a stuck/429 AGY session, builds a 64KB budgeted handoff brief,
// and launches a fresh AGY session in the exact same worktree.
func (e *Engine) HandoffFreshDevSession(ctx context.Context, taskID string) error {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	if task.Status == StatusMerged {
		return fmt.Errorf("cannot handoff merged task %s", taskID)
	}
	if task.Status == StatusPaused {
		return fmt.Errorf("task %s worktree is paused; resume worktree first", taskID)
	}
	if e.isReviewInFlight(taskID) {
		return fmt.Errorf("cannot handoff dev session while Codex review is in progress for task %s", taskID)
	}

	e.closeTaskClient(taskID, RoleAGY)
	e.mu.Lock()
	delete(e.inFlightDev, taskID)
	e.clearPendingInteractionsForRoleLocked(taskID, RoleAGY)
	e.mu.Unlock()

	turns, _ := e.store.ListTurns(taskID)
	openFindings := e.collectOpenFindings(taskID)
	baseRef := effectiveDiffBaseRef(task)
	diff, diffErr := gitops.DiffAgainstBase(ctx, task.WorkDir(), baseRef, true, defaultHandoffPatchBytes)
	if diffErr != nil {
		diff = gitops.BaseDiffSummary{BaseRef: baseRef, BaseSHA: task.BaseSHA}
	}

	brief := BuildBudgetedHandoffBrief(task, diff, openFindings, turns, DefaultHandoffMaxBytes)

	task.DevSessionID = ""
	task.LastError = ""
	task.ApprovedFingerprint = ""
	task.UnreadAttention = false
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return err
	}

	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    RoleSystem,
		Kind:    TurnKindHandoff,
		Title:   "Fresh AGY Session Handoff",
		Content: brief,
	})

	return e.sendToDevInternal(ctx, task, "", brief, false, StatusDeveloping)
}

// SetAutoReviewLoop toggles automatic Dev -> Review -> Fix ping-pong (capped at task.MaxRounds) for taskID.
func (e *Engine) SetAutoReviewLoop(taskID string, enabled bool) error {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	task.AutoReviewLoop = enabled
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return err
	}
	e.notifyStructural(taskID)
	return nil
}

// LoadTaskDiff returns either checkpoint-to-checkpoint diff (when both refs are set) or diff against BaseRef/BaseSHA.
func (e *Engine) LoadTaskDiff(ctx context.Context, taskID string, fromRef, toRef string) (gitops.BaseDiffSummary, error) {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return gitops.BaseDiffSummary{}, err
	}
	if !ok {
		return gitops.BaseDiffSummary{}, fmt.Errorf("task not found: %s", taskID)
	}
	if strings.TrimSpace(fromRef) != "" && strings.TrimSpace(toRef) != "" {
		return gitops.DiffCheckpoints(ctx, task.WorkDir(), fromRef, toRef, defaultUIDiffPatchBytes)
	}
	baseRef := effectiveDiffBaseRef(task)
	return gitops.DiffAgainstBase(ctx, task.WorkDir(), baseRef, true, defaultUIDiffPatchBytes)
}

// RollbackTaskToCheckpoint restores an active isolated worktree to a saved hidden checkpoint ref.
// Strictly serialized per task and refuses immediately on paused tasks, non-worktree tasks, or main repo paths.
func (e *Engine) RollbackTaskToCheckpoint(ctx context.Context, taskID, ref string) error {
	unlock := e.lockTaskOp(taskID)
	defer unlock()

	task, ok, err := e.store.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	wtPath := strings.TrimSpace(task.WorktreePath)
	projRoot := strings.TrimSpace(task.ProjectRoot)
	if !task.UseWorktree ||
		task.Status == StatusPaused ||
		task.Status == StatusMerged ||
		wtPath == "" ||
		filepath.Clean(wtPath) == filepath.Clean(projRoot) ||
		normalizeWorkDirForMatch(wtPath) == normalizeWorkDirForMatch(projRoot) {
		return fmt.Errorf("checkpoint rollback refused: task %s has no active isolated worktree (status=%s)", taskID, task.Status)
	}

	// #11: Immediately clear & persist ApprovedFingerprint before rolling back the worktree.
	if task.ApprovedFingerprint != "" {
		task.ApprovedFingerprint = ""
		task.UpdatedAt = time.Now().UTC()
		if err := e.saveTask(task); err != nil {
			return err
		}
		e.notifyStructural(taskID)
	}

	if err := gitops.RollbackToCheckpoint(ctx, wtPath, ref, true); err != nil {
		return err
	}
	task.LastCheckpointRef = ref
	task.ApprovedFingerprint = ""
	task.Status = StatusAwaitingReview
	task.LastError = ""
	task.UpdatedAt = time.Now().UTC()
	if err := e.saveTask(task); err != nil {
		return err
	}
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    RoleSystem,
		Kind:    TurnKindCheckpoint,
		Title:   "Rolled back to checkpoint",
		Content: ref,
	})
	e.notifyStructural(taskID)
	return nil
}

// ListContextPacks returns all saved ContextPacks.
func (e *Engine) ListContextPacks() []ContextPack {
	packs, err := e.store.ListContextPacks()
	if err != nil {
		return nil
	}
	return packs
}

// SaveContextPack inserts or updates a ContextPack.
func (e *Engine) SaveContextPack(pack ContextPack) error {
	pack.UpdatedAt = time.Now().UTC()
	if err := e.store.SaveContextPack(pack); err != nil {
		return err
	}
	e.notifyStructural("")
	return nil
}

// DeleteContextPack deletes a ContextPack by ID.
func (e *Engine) DeleteContextPack(id string) error {
	if err := e.store.DeleteContextPack(id); err != nil {
		return err
	}
	e.notifyStructural("")
	return nil
}

// CloseAll cleanly terminates every live SessionClient and waits for all background event pumps to exit.
func (e *Engine) CloseAll() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		e.wg.Wait()
		return
	}
	e.closed = true
	handles := make([]*clientHandle, 0, len(e.devClients)+len(e.reviewClients))
	for k, h := range e.devClients {
		handles = append(handles, h)
		delete(e.devClients, k)
	}
	for k, h := range e.reviewClients {
		handles = append(handles, h)
		delete(e.reviewClients, k)
	}
	e.mu.Unlock()

	e.engineCancel()
	for _, h := range handles {
		h.stop()
		_ = h.client.Close()
	}
	e.wg.Wait()
}

// --- Internal client lifecycle & event pumping ---

func (e *Engine) ensureClient(
	ctx context.Context,
	task *Task,
	role string,
	env envscan.Environment,
	workDir string,
	readOnly bool,
) (*clientHandle, error) {
	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return nil, context.Canceled
	}
	var existing *clientHandle
	if role == RoleCodex {
		existing = e.reviewClients[task.ID]
	} else {
		existing = e.devClients[task.ID]
	}
	factory := e.sessionFactory
	gwURL, gwWire, gwModels := e.gatewayURL, e.gatewayWire, e.gatewayModels
	e.mu.RUnlock()

	if existing != nil {
		return existing, nil
	}

	var opts agentrpc.LaunchOptions
	if role == RoleCodex {
		harness := harnessFromAgent(task.ReviewAgent, agentrpc.HarnessCodex)
		opts = agentrpc.LaunchOptions{
			Harness:         harness,
			Env:             env,
			BinaryPath:      e.binaryPathFor(harness, env.ID),
			WorkDir:         workDir,
			ResumeSessionID: task.ReviewThreadID,
			Model:           task.ReviewModel,
			Effort:          task.ReviewEffort,
			ReadOnly:        true,
		}
	} else {
		harness := harnessFromAgent(task.DevAgent, agentrpc.HarnessAGY)
		opts = agentrpc.LaunchOptions{
			Harness:         harness,
			Env:             env,
			BinaryPath:      e.binaryPathFor(harness, env.ID),
			WorkDir:         workDir,
			ResumeSessionID: task.DevSessionID,
			Model:           task.DevModel,
			Effort:          task.DevEffort,
			ReadOnly:        readOnly,
			GatewayURL:      gwURL,
			GatewayWire:     gwWire,
			GatewayModels:   gwModels,
		}
	}

	client, err := factory(opts)
	if err != nil {
		return nil, err
	}
	nativeID, err := client.Start(ctx)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	if nativeID == "" {
		nativeID = client.NativeSessionID()
	}

	handle := &clientHandle{
		client: client,
		stopCh: make(chan struct{}),
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		handle.stop()
		_ = client.Close()
		return nil, context.Canceled
	}
	if role == RoleCodex {
		if prev := e.reviewClients[task.ID]; prev != nil {
			e.mu.Unlock()
			handle.stop()
			_ = client.Close()
			return prev, nil
		}
		e.reviewClients[task.ID] = handle
	} else {
		if prev := e.devClients[task.ID]; prev != nil {
			e.mu.Unlock()
			handle.stop()
			_ = client.Close()
			return prev, nil
		}
		e.devClients[task.ID] = handle
	}
	e.wg.Add(1)
	e.mu.Unlock()

	if nativeID != "" {
		changed := false
		if role == RoleCodex && task.ReviewThreadID != nativeID {
			task.ReviewThreadID = nativeID
			changed = true
		} else if role == RoleAGY && task.DevSessionID != nativeID {
			task.DevSessionID = nativeID
			changed = true
		}
		if changed {
			_ = e.saveTask(*task)
		}
	}

	go func() {
		defer e.wg.Done()
		e.pumpClientEvents(task.ID, role, handle)
	}()
	return handle, nil
}

func (e *Engine) closeTaskClient(taskID, role string) {
	e.mu.Lock()
	var h *clientHandle
	if role == RoleCodex {
		h = e.reviewClients[taskID]
		delete(e.reviewClients, taskID)
	} else {
		h = e.devClients[taskID]
		delete(e.devClients, taskID)
	}
	e.mu.Unlock()

	if h != nil {
		h.stop()
		_ = h.client.Close()
	}
}

func (e *Engine) pumpClientEvents(taskID, role string, handle *clientHandle) {
	ch := handle.client.Events()
	if ch == nil {
		return
	}
	for {
		select {
		case <-e.engineCtx.Done():
			return
		case <-handle.stopCh:
			return
		case ev, ok := <-ch:
			if !ok {
				e.handleClientChannelClosed(taskID, role, handle)
				return
			}
			e.handleClientEvent(taskID, role, handle.client, ev)
		}
	}
}

func (e *Engine) handleClientChannelClosed(taskID, role string, handle *clientHandle) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	wasRegistered := false
	wasInFlight := false
	if role == RoleCodex {
		if e.reviewClients[taskID] == handle {
			delete(e.reviewClients, taskID)
			wasRegistered = true
		}
		wasInFlight = e.inFlightReview[taskID]
		if wasRegistered && wasInFlight {
			delete(e.inFlightReview, taskID)
			e.clearPendingInteractionsForRoleLocked(taskID, RoleCodex)
		}
	} else {
		if e.devClients[taskID] == handle {
			delete(e.devClients, taskID)
			wasRegistered = true
		}
		wasInFlight = e.inFlightDev[taskID]
		if wasRegistered && wasInFlight {
			delete(e.inFlightDev, taskID)
			e.clearPendingInteractionsForRoleLocked(taskID, RoleAGY)
		}
	}
	e.mu.Unlock()

	if wasRegistered && wasInFlight {
		e.markTaskError(taskID, role, "agent subprocess exited unexpectedly")
	}
}

func (e *Engine) handleClientEvent(taskID, role string, client agentrpc.SessionClient, ev agentrpc.Event) {
	switch ev.Kind {
	case agentrpc.EventSessionReady:
		if sid := strings.TrimSpace(ev.SessionID); sid != "" {
			if err := e.updateTaskSessionID(taskID, role, sid); err == nil {
				e.notifyStructural(taskID)
			}
		}

	case agentrpc.EventTurnStarted:
		e.notifyStructural(taskID)

	case agentrpc.EventTextDelta:
		e.mu.Lock()
		st := e.liveLocked(taskID)
		if role == RoleCodex {
			st.reviewText.WriteString(ev.Text)
			st.streamingText = st.reviewText.String()
		} else {
			st.devText.WriteString(ev.Text)
			st.streamingText = st.devText.String()
		}
		e.mu.Unlock()
		e.notifyLive(taskID)

	case agentrpc.EventThinkingDelta:
		e.mu.Lock()
		st := e.liveLocked(taskID)
		if role == RoleCodex {
			st.reviewThinking.WriteString(ev.Text)
			st.streamingThinking = st.reviewThinking.String()
		} else {
			st.devThinking.WriteString(ev.Text)
			st.streamingThinking = st.devThinking.String()
		}
		e.mu.Unlock()
		e.notifyLive(taskID)

	case agentrpc.EventToolStart, agentrpc.EventToolUpdate:
		label := strings.TrimSpace(ev.ToolName)
		if label == "" {
			label = "tool"
		}
		if ev.ToolStatus != "" {
			label += " (" + ev.ToolStatus + ")"
		}
		e.mu.Lock()
		st := e.liveLocked(taskID)
		st.streamingTool = label
		e.mu.Unlock()
		e.notifyLive(taskID)

	case agentrpc.EventToolDone:
		e.mu.Lock()
		if st := e.live[taskID]; st != nil {
			st.streamingTool = ""
		}
		e.mu.Unlock()
		content := strings.TrimSpace(ev.ToolOutput)
		if content == "" {
			content = strings.TrimSpace(ev.ToolInput)
		}
		if len(content) > 4000 {
			content = truncateUTF8(content, 4000)
		}
		metaBytes, _ := json.Marshal(map[string]string{
			"toolId": ev.ToolID,
			"status": ev.ToolStatus,
		})
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:   taskID,
			Role:     role,
			Kind:     TurnKindTool,
			Title:    ev.ToolName,
			Content:  content,
			MetaJSON: string(metaBytes),
		})
		e.notifyStructural(taskID)

	case agentrpc.EventPlanUpdate:
		if text := strings.TrimSpace(ev.Text); text != "" {
			_, _ = e.store.AppendTurn(TurnEntry{
				TaskID:  taskID,
				Role:    role,
				Kind:    TurnKindPlan,
				Title:   "Plan Update",
				Content: text,
			})
			e.notifyStructural(taskID)
		}

	case agentrpc.EventInteractionRequest:
		if ev.Interaction == nil {
			return
		}
		task, ok, err := e.store.GetTask(taskID)
		if err != nil || !ok {
			return
		}
		prevStatus := task.Status
		if prevStatus == StatusAwaitingInput || prevStatus == "" {
			if role == RoleCodex {
				prevStatus = StatusReviewing
			} else {
				prevStatus = StatusDeveloping
			}
		}
		now := time.Now().UTC()
		reqCopy := cloneInteractionRequest(*ev.Interaction)

		e.mu.Lock()
		st := e.liveLocked(taskID)
		if len(e.pendingInteractions[taskID]) == 0 {
			st.preInteractionStatus = prevStatus
		}
		e.pendingInteractions[taskID] = append(e.pendingInteractions[taskID], &ActiveInteraction{
			TaskID:    taskID,
			Role:      role,
			Request:   reqCopy,
			CreatedAt: now,
		})
		e.mu.Unlock()

		task.Status = StatusAwaitingInput
		task.UnreadAttention = true
		task.UpdatedAt = now
		_ = e.saveTask(task)
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  taskID,
			Role:    role,
			Kind:    TurnKindInteraction,
			Title:   reqCopy.Title,
			Content: reqCopy.Description,
		})
		e.notifyStructural(taskID)

	case agentrpc.EventRateLimit:
		// #8: Ignore healthy rate-limit telemetry; only react to explicit rate_limited / compaction_429.
		code := strings.ToLower(strings.TrimSpace(ev.ErrorCode))
		if code != "rate_limited" && code != "compaction_429" {
			return
		}
		detail := firstNonEmpty(ev.ErrorMsg, ev.ErrorCode, "Rate limit / compaction 429 encountered")
		if role == RoleCodex {
			e.mu.Lock()
			st := e.liveLocked(taskID)
			st.reviewHadError = true
			st.reviewErrMsg = detail
			e.mu.Unlock()
			e.markTaskError(taskID, RoleCodex, detail)
			return
		}
		e.mu.Lock()
		st := e.liveLocked(taskID)
		st.devHad429 = true
		st.devHadError = true
		st.devErrMsg = detail
		e.mu.Unlock()
		e.markTaskBlocked429(taskID, RoleAGY, detail)

	case agentrpc.EventError:
		detail := firstNonEmpty(ev.ErrorMsg, ev.ErrorCode, "Agent runtime error")
		codeLow := strings.ToLower(strings.TrimSpace(ev.ErrorCode))

		// #25: Crashed subprocess — close & remove dead client, clear in-flight and stale interactions.
		if codeLow == "process_exited" {
			e.mu.Lock()
			st := e.liveLocked(taskID)
			if role == RoleCodex {
				st.reviewHadError = true
				st.reviewErrMsg = detail
				delete(e.inFlightReview, taskID)
			} else {
				st.devHadError = true
				st.devErrMsg = detail
				delete(e.inFlightDev, taskID)
			}
			e.clearPendingInteractionsForRoleLocked(taskID, role)
			e.mu.Unlock()
			e.closeTaskClient(taskID, role)
			e.markTaskError(taskID, role, detail)
			return
		}

		if role == RoleCodex {
			e.mu.Lock()
			st := e.liveLocked(taskID)
			st.reviewHadError = true
			st.reviewErrMsg = detail
			e.mu.Unlock()
			e.markTaskError(taskID, RoleCodex, detail)
			return
		}

		if isCompaction429Signal(ev.ErrorCode, ev.ErrorMsg, ev.StopReason) {
			e.mu.Lock()
			st := e.liveLocked(taskID)
			st.devHad429 = true
			st.devHadError = true
			st.devErrMsg = detail
			e.mu.Unlock()
			e.markTaskBlocked429(taskID, RoleAGY, detail)
			return
		}
		if e.checkAGYTrajectory429(taskID, client) {
			return
		}
		e.mu.Lock()
		st := e.liveLocked(taskID)
		st.devHadError = true
		st.devErrMsg = detail
		e.mu.Unlock()
		e.markTaskError(taskID, RoleAGY, detail)

	case agentrpc.EventTurnDone:
		if role == RoleCodex {
			e.onReviewTurnDone(taskID, ev)
		} else {
			e.onDevTurnDone(taskID, client, ev)
		}
	}
}

func (e *Engine) onDevTurnDone(taskID string, client agentrpc.SessionClient, ev agentrpc.Event) {
	e.mu.Lock()
	st := e.liveLocked(taskID)
	text := strings.TrimSpace(st.devText.String())
	thinking := strings.TrimSpace(st.devThinking.String())
	devHadError := st.devHadError
	devErrMsg := st.devErrMsg
	devHad429 := st.devHad429
	st.devText.Reset()
	st.devThinking.Reset()
	st.streamingText = ""
	st.streamingThinking = ""
	st.streamingTool = ""
	st.devHadError = false
	st.devErrMsg = ""
	st.devHad429 = false
	delete(e.inFlightDev, taskID)
	e.clearPendingInteractionsForRoleLocked(taskID, RoleAGY)
	e.mu.Unlock()

	if text == "" && strings.TrimSpace(ev.Text) != "" {
		text = strings.TrimSpace(ev.Text)
	}

	if thinking != "" {
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  taskID,
			Role:    RoleAGY,
			Kind:    TurnKindThinking,
			Content: thinking,
		})
	}
	if text != "" {
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  taskID,
			Role:    RoleAGY,
			Kind:    TurnKindMessage,
			Content: text,
		})
	}

	if devHad429 || isCompaction429Signal(ev.ErrorCode, ev.ErrorMsg, ev.StopReason) {
		if !devHad429 {
			detail := firstNonEmpty(ev.ErrorMsg, devErrMsg, ev.ErrorCode, ev.StopReason, "AGY compaction 429")
			e.markTaskBlocked429(taskID, RoleAGY, detail)
		}
		return
	}

	// #9: Never overwrite AGY turn failure with checkpoint / awaiting_review / auto-Codex.
	if devHadError || strings.TrimSpace(ev.ErrorMsg) != "" || strings.TrimSpace(ev.ErrorCode) != "" || isFailedStop(ev.StopReason) {
		detail := firstNonEmpty(ev.ErrorMsg, devErrMsg, ev.ErrorCode, "Dev turn failed")
		if !devHadError {
			e.markTaskError(taskID, RoleAGY, detail)
			return
		}
		if task, ok, err := e.store.GetTask(taskID); err == nil && ok && task.Status != StatusMerged {
			task.Status = StatusError
			task.LastError = firstNonEmpty(task.LastError, detail)
			task.UnreadAttention = true
			task.UpdatedAt = time.Now().UTC()
			_ = e.saveTask(task)
			e.notifyStructural(taskID)
		}
		return
	}

	if text == "" && isSuspiciousSilentStop(ev.StopReason) {
		if e.checkAGYTrajectory429(taskID, client) {
			return
		}
	}

	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok || task.Status == StatusMerged {
		return
	}

	if isInterruptedOrFailedStop(ev.StopReason) {
		if task.CurrentRound > 0 {
			task.Status = StatusTriage
		} else {
			task.Status = StatusAwaitingReview
		}
		task.UnreadAttention = false
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
		return
	}

	// #13: Capture monotonic hidden turn checkpoint in Git worktree (best-effort for non-git paths).
	nextCheckpointRound := task.CurrentRound + 1
	nextSeq := task.CheckpointSeq + 1
	if cp, cpErr := gitops.CreateTurnCheckpointWithSeq(e.engineCtx, task.WorkDir(), task.ID, nextCheckpointRound, nextSeq); cpErr == nil && cp.Ref != "" {
		task.CheckpointSeq = nextSeq
		task.LastCheckpointRef = cp.Ref
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  taskID,
			Role:    RoleSystem,
			Kind:    TurnKindCheckpoint,
			Title:   cp.Ref,
			Content: fmt.Sprintf("Checkpoint %s (tree %s)", cp.Ref, shortSHA(cp.TreeSHA)),
		})
	}

	shouldAutoReview := task.AutoReviewLoop && task.CurrentRound < ClampMaxRounds(task.MaxRounds)
	task.Status = StatusAwaitingReview
	task.UnreadAttention = !shouldAutoReview
	task.LastError = ""
	task.UpdatedAt = time.Now().UTC()
	_ = e.saveTask(task)
	e.notifyStructural(taskID)

	if shouldAutoReview {
		e.spawn(func() {
			if e.engineCtx.Err() != nil {
				return
			}
			_ = e.TriggerCodexReview(e.engineCtx, taskID)
		})
	}
}

func (e *Engine) onReviewTurnDone(taskID string, ev agentrpc.Event) {
	e.mu.Lock()
	st := e.liveLocked(taskID)
	raw := strings.TrimSpace(st.reviewText.String())
	thinking := strings.TrimSpace(st.reviewThinking.String())
	reviewHadError := st.reviewHadError
	reviewErrMsg := st.reviewErrMsg
	roundNo := st.reviewRoundNo
	beforeRef := st.reviewBeforeRef
	afterRef := st.reviewAfterRef
	reviewedTreeFP := st.reviewedTreeFP
	startedAt := st.reviewStartedAt
	st.reviewText.Reset()
	st.reviewThinking.Reset()
	st.streamingText = ""
	st.streamingThinking = ""
	st.streamingTool = ""
	st.reviewHadError = false
	st.reviewErrMsg = ""
	st.reviewedTreeFP = ""
	delete(e.inFlightReview, taskID)
	e.clearPendingInteractionsForRoleLocked(taskID, RoleCodex)
	e.mu.Unlock()

	if raw == "" && strings.TrimSpace(ev.Text) != "" {
		raw = strings.TrimSpace(ev.Text)
	}
	if thinking != "" {
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  taskID,
			Role:    RoleCodex,
			Kind:    TurnKindThinking,
			Content: thinking,
		})
	}

	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok || task.Status == StatusMerged {
		return
	}
	if roundNo <= 0 {
		roundNo = task.CurrentRound + 1
	}

	// #4 & #8: Never parse a failed, errored, rate-limited, or interrupted review run as a verdict!
	hasErr := reviewHadError || strings.TrimSpace(ev.ErrorMsg) != "" || strings.TrimSpace(ev.ErrorCode) != ""
	if hasErr || isFailedStop(ev.StopReason) || isCompaction429Signal(ev.ErrorCode, ev.ErrorMsg, ev.StopReason) {
		detail := firstNonEmpty(ev.ErrorMsg, reviewErrMsg, ev.ErrorCode, "Review failed ("+strings.TrimSpace(ev.StopReason)+")")
		if !reviewHadError {
			e.markTaskError(taskID, RoleCodex, detail)
			return
		}
		task.Status = StatusError
		task.LastError = firstNonEmpty(task.LastError, detail)
		task.UnreadAttention = true
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
		return
	}
	if isInterruptedOrFailedStop(ev.StopReason) {
		task.Status = StatusAwaitingReview
		task.UpdatedAt = time.Now().UTC()
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
		return
	}

	round, findings, parseErr := ParseReviewOutput(raw, roundNo)
	if parseErr != nil {
		e.markTaskError(taskID, RoleCodex, fmt.Sprintf("parse review round %d output: %v", roundNo, parseErr))
		return
	}

	now := time.Now().UTC()
	round.TaskID = taskID
	round.BeforeRef = beforeRef
	round.AfterRef = afterRef
	if !startedAt.IsZero() {
		round.DurationMs = now.Sub(startedAt).Milliseconds()
	}
	round.CreatedAt = now

	if err := e.store.SaveRound(round); err != nil {
		e.markTaskError(taskID, RoleCodex, fmt.Sprintf("save review round: %v", err))
		return
	}
	if err := e.store.SaveFindings(taskID, roundNo, findings); err != nil {
		e.markTaskError(taskID, RoleCodex, fmt.Sprintf("save review findings: %v", err))
		return
	}
	if len(round.ResolvedPrev) > 0 {
		_ = e.store.MarkFindingsVerifiedByCode(taskID, round.ResolvedPrev)
	}
	e.refreshCachedCounts(taskID)

	metaBytes, _ := json.Marshal(map[string]any{
		"roundNo":      roundNo,
		"verdict":      round.Verdict,
		"findingCount": len(findings),
	})
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:   taskID,
		Role:     RoleCodex,
		Kind:     TurnKindReviewSummary,
		Title:    fmt.Sprintf("Codex Review Round %d — %s", roundNo, round.Verdict),
		Content:  round.Summary,
		MetaJSON: string(metaBytes),
	})

	task.CurrentRound = roundNo
	task.LastError = ""
	task.UpdatedAt = now
	maxRounds := ClampMaxRounds(task.MaxRounds)

	switch round.Verdict {
	case VerdictApproved:
		// #5 & #12: Verify current tree-content fingerprint matches the pre-review tree snapshot.
		curTreeFP, fpErr := gitops.ComputeTreeContentFingerprint(e.engineCtx, task.WorkDir())
		if reviewedTreeFP == "" || fpErr != nil || curTreeFP != reviewedTreeFP {
			reason := "Worktree changed while Codex was reviewing; re-run review before merging."
			if fpErr != nil {
				reason = fmt.Sprintf("Failed to verify post-review tree fingerprint: %v", fpErr)
			} else if reviewedTreeFP == "" {
				reason = "Missing pre-review tree fingerprint; re-run review before merging."
			}
			task.ApprovedFingerprint = ""
			task.Status = StatusAwaitingReview
			task.LastError = reason
			task.UnreadAttention = true
			_ = e.saveTask(task)
			_, _ = e.store.AppendTurn(TurnEntry{
				TaskID:  taskID,
				Role:    RoleSystem,
				Kind:    TurnKindError,
				Title:   "Approval Invalidated (Worktree Drift)",
				Content: reason,
			})
			e.notifyStructural(taskID)
			return
		}
		task.ApprovedFingerprint = reviewedTreeFP
		task.Status = StatusReadyToMerge
		task.UnreadAttention = true
		_ = e.saveTask(task)
		e.notifyStructural(taskID)

	case VerdictDisputed:
		task.ApprovedFingerprint = ""
		task.Status = StatusTriage
		task.UnreadAttention = true
		_ = e.saveTask(task)
		e.notifyStructural(taskID)

	default: // changes_requested
		task.ApprovedFingerprint = ""
		if task.AutoReviewLoop && roundNo < maxRounds {
			var p0p1IDs []string
			for _, f := range findings {
				if f.Severity == SeverityP0 || f.Severity == SeverityP1 {
					p0p1IDs = append(p0p1IDs, f.ID)
				}
			}
			if len(p0p1IDs) > 0 {
				_ = e.store.BatchUpdateFindingDispositions(taskID, p0p1IDs, DispositionSelected)
				e.refreshCachedCounts(taskID)
				task.Status = StatusTriage
				task.UnreadAttention = false
				_ = e.saveTask(task)
				e.notifyStructural(taskID)

				e.spawn(func() {
					if e.engineCtx.Err() != nil {
						return
					}
					_ = e.SendSelectedFixesToDev(e.engineCtx, taskID)
				})
				return
			}
		}
		// Hard stop on round >= maxRounds, manual mode, or P2-only findings.
		task.Status = StatusTriage
		task.UnreadAttention = true
		_ = e.saveTask(task)
		e.notifyStructural(taskID)
	}
}

func (e *Engine) handleSendError(taskID, role string, env envscan.Environment, err error) {
	msg := err.Error()
	if role == RoleAGY {
		if isCompaction429Signal("", msg, "") {
			e.markTaskBlocked429(taskID, role, msg)
			return
		}
		if task, ok, gerr := e.store.GetTask(taskID); gerr == nil && ok && task.DevSessionID != "" {
			e.mu.RLock()
			diagFn := e.diagnoseAGY
			e.mu.RUnlock()
			if diagFn != nil {
				if diag, derr := diagFn(env, task.DevSessionID); derr == nil && (diag.Is429Locked || diag.QuotaExhausted) {
					e.markTaskBlocked429(taskID, role, firstNonEmpty(diag.LastError, msg))
					return
				}
			}
		}
	}
	e.markTaskError(taskID, role, msg)
}

func (e *Engine) checkAGYTrajectory429(taskID string, client agentrpc.SessionClient) bool {
	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok {
		return false
	}
	sid := task.DevSessionID
	if sid == "" && client != nil {
		sid = client.NativeSessionID()
	}
	if sid == "" {
		return false
	}
	e.mu.RLock()
	diagFn := e.diagnoseAGY
	e.mu.RUnlock()
	if diagFn == nil {
		return false
	}
	env := client.Env()
	diag, err := diagFn(env, sid)
	if err != nil || (!diag.Is429Locked && !diag.QuotaExhausted) {
		return false
	}
	detail := firstNonEmpty(diag.LastError, "AGY trajectory locked by 429 compaction/quota error; handoff to fresh session recommended")
	e.mu.Lock()
	st := e.liveLocked(taskID)
	st.devHad429 = true
	st.devHadError = true
	st.devErrMsg = detail
	e.mu.Unlock()
	e.markTaskBlocked429(taskID, RoleAGY, detail)
	return true
}

func (e *Engine) markTaskBlocked429(taskID, role, detail string) {
	var partialText string
	e.mu.Lock()
	if role == RoleCodex {
		delete(e.inFlightReview, taskID)
	} else {
		delete(e.inFlightDev, taskID)
	}
	e.clearPendingInteractionsForRoleLocked(taskID, role)
	if st := e.live[taskID]; st != nil {
		if role == RoleAGY {
			partialText = strings.TrimSpace(st.devText.String())
			st.devText.Reset()
			st.devThinking.Reset()
		} else {
			partialText = strings.TrimSpace(st.reviewText.String())
			st.reviewText.Reset()
			st.reviewThinking.Reset()
		}
		st.streamingText = ""
		st.streamingThinking = ""
		st.streamingTool = ""
	}
	e.mu.Unlock()

	if partialText != "" {
		_, _ = e.store.AppendTurn(TurnEntry{
			TaskID:  taskID,
			Role:    role,
			Kind:    TurnKindMessage,
			Content: partialText,
		})
	}

	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok || task.Status == StatusMerged {
		return
	}
	task.Status = StatusBlocked429
	task.LastError = detail
	task.UnreadAttention = true
	task.UpdatedAt = time.Now().UTC()
	_ = e.saveTask(task)
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    role,
		Kind:    TurnKindError,
		Title:   "Blocked by 429 / Compaction Limit",
		Content: detail,
	})
	e.notifyStructural(taskID)
}

func (e *Engine) markTaskError(taskID, role, detail string) {
	e.mu.Lock()
	if role == RoleCodex {
		delete(e.inFlightReview, taskID)
	} else if role == RoleAGY {
		delete(e.inFlightDev, taskID)
	}
	e.clearPendingInteractionsForRoleLocked(taskID, role)
	if st := e.live[taskID]; st != nil {
		st.streamingTool = ""
	}
	e.mu.Unlock()

	task, ok, err := e.store.GetTask(taskID)
	if err != nil || !ok || task.Status == StatusMerged {
		return
	}
	task.Status = StatusError
	task.LastError = detail
	task.UnreadAttention = true
	task.UpdatedAt = time.Now().UTC()
	_ = e.saveTask(task)
	_, _ = e.store.AppendTurn(TurnEntry{
		TaskID:  taskID,
		Role:    role,
		Kind:    TurnKindError,
		Title:   "Error",
		Content: detail,
	})
	e.notifyStructural(taskID)
}

// --- Helpers ---

func (e *Engine) saveTask(task Task) error {
	task.MaxRounds = ClampMaxRounds(task.MaxRounds)
	if task.DevAgent == "" {
		task.DevAgent = DefaultDevAgent
	}
	if task.ReviewAgent == "" {
		task.ReviewAgent = DefaultReviewAgent
	}
	if task.Status == "" {
		task.Status = StatusPlanning
	}
	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	if task.UpdatedAt.IsZero() {
		task.UpdatedAt = now
	}
	if err := e.store.SaveTask(task); err != nil {
		return err
	}
	e.mu.Lock()
	e.cachedTasks[task.ID] = task
	e.mu.Unlock()
	return nil
}

func (e *Engine) updateTaskSessionID(taskID, role, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if strings.TrimSpace(taskID) == "" || sid == "" {
		return nil
	}
	if err := e.store.UpdateTaskSessionID(taskID, role, sid); err != nil {
		return err
	}
	e.mu.Lock()
	if t, ok := e.cachedTasks[taskID]; ok {
		if role == RoleCodex {
			t.ReviewThreadID = sid
		} else {
			t.DevSessionID = sid
		}
		e.cachedTasks[taskID] = t
	}
	e.mu.Unlock()
	return nil
}

func (e *Engine) refreshCachedCounts(taskID string) {
	findings, err := e.store.ListFindings(taskID)
	if err != nil {
		return
	}
	counts := countOpenFindings(findings)
	e.mu.Lock()
	e.cachedCounts[taskID] = counts
	e.mu.Unlock()
}

func countOpenFindings(items []Finding) [3]int {
	var counts [3]int
	for _, f := range items {
		switch f.Disposition {
		case DispositionIgnored, DispositionVerified:
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(f.Severity)) {
		case SeverityP0:
			counts[0]++
		case SeverityP1:
			counts[1]++
		case SeverityP2:
			counts[2]++
		}
	}
	return counts
}

func (e *Engine) isReviewInFlight(taskID string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.inFlightReview[taskID]
}

func (e *Engine) clearPendingInteractionsForRoleLocked(taskID, role string) {
	q := e.pendingInteractions[taskID]
	if len(q) == 0 {
		return
	}
	if role == "" {
		delete(e.pendingInteractions, taskID)
		if st := e.live[taskID]; st != nil {
			st.preInteractionStatus = ""
		}
		return
	}
	kept := q[:0]
	for _, item := range q {
		if item != nil && item.Role != role {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		delete(e.pendingInteractions, taskID)
		if st := e.live[taskID]; st != nil {
			st.preInteractionStatus = ""
		}
		return
	}
	e.pendingInteractions[taskID] = append([]*ActiveInteraction(nil), kept...)
}

func effectiveDiffBaseRef(task Task) string {
	// #15: In non-isolated mode, pin immutable BaseSHA so commits on the current branch are never missed.
	if !task.UseWorktree && strings.TrimSpace(task.BaseSHA) != "" {
		return strings.TrimSpace(task.BaseSHA)
	}
	if strings.TrimSpace(task.BaseRef) != "" {
		return strings.TrimSpace(task.BaseRef)
	}
	if strings.TrimSpace(task.BaseSHA) != "" {
		return strings.TrimSpace(task.BaseSHA)
	}
	return "HEAD"
}

func (e *Engine) spawn(fn func()) {
	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return
	}
	e.wg.Add(1)
	e.mu.RUnlock()
	go func() {
		defer e.wg.Done()
		fn()
	}()
}

func (e *Engine) liveLocked(taskID string) *taskLiveState {
	st := e.live[taskID]
	if st == nil {
		st = &taskLiveState{}
		e.live[taskID] = st
	}
	return st
}

func (e *Engine) notifyStructural(taskID string) {
	e.structRev.Add(1)
	e.mu.RLock()
	cb := e.onChange
	e.mu.RUnlock()
	if cb != nil {
		cb(taskID)
	}
}

func (e *Engine) notifyLive(taskID string) {
	e.liveRev.Add(1)
	e.mu.RLock()
	cb := e.onChange
	e.mu.RUnlock()
	if cb != nil {
		cb(taskID)
	}
}

func (e *Engine) resolveEnv(envID string) (envscan.Environment, bool) {
	e.mu.RLock()
	envs := e.envs
	e.mu.RUnlock()

	id := strings.TrimSpace(envID)
	if len(envs) == 0 {
		if id == "" || strings.EqualFold(id, "local") || strings.EqualFold(id, "windows") || strings.EqualFold(id, "linux") || strings.EqualFold(id, "darwin") {
			return defaultLocalEnv(id), true
		}
		return envscan.Environment{}, false
	}
	if id == "" {
		for _, env := range envs {
			if env.IsPrimary && env.Available {
				return env, true
			}
		}
		for _, env := range envs {
			if env.Available {
				return env, true
			}
		}
		return envs[0], true
	}
	for _, env := range envs {
		if env.ID == id {
			return env, true
		}
	}
	for _, env := range envs {
		if strings.EqualFold(env.ID, id) {
			return env, true
		}
	}
	return envscan.Environment{}, false
}

func defaultLocalEnv(id string) envscan.Environment {
	kind := envscan.KindLinux
	label := "Linux"
	switch runtime.GOOS {
	case "windows":
		kind = envscan.KindWindows
		label = "Windows"
	case "darwin":
		kind = envscan.KindDarwin
		label = "macOS"
	}
	if id == "" {
		id = string(kind)
	}
	return envscan.Environment{
		ID:        id,
		Kind:      kind,
		Label:     label,
		IsPrimary: true,
		Available: true,
	}
}

func (e *Engine) binaryPathFor(harness agentrpc.HarnessKind, envID string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, rt := range e.runtimes {
		if rt.Harness == harness && strings.EqualFold(rt.Env.ID, envID) && rt.Available {
			return rt.BinaryPath
		}
	}
	return ""
}

func (e *Engine) resolveTaskContextPack(task Task) *ContextPack {
	if task.ContextPackID != "" {
		if p, ok, err := e.store.GetContextPack(task.ContextPackID); err == nil && ok {
			return &p
		}
	}
	packs, err := e.store.ListContextPacks()
	if err != nil {
		return nil
	}
	return MatchContextPack(packs, task.ProjectRoot)
}

func envDisplayLabel(env envscan.Environment) string {
	if strings.TrimSpace(env.Label) != "" {
		return env.Label
	}
	if env.Kind == envscan.KindWSL && env.Distro != "" {
		return "WSL (" + env.Distro + ")"
	}
	return env.ID
}

func harnessFromAgent(agent string, fallback agentrpc.HarnessKind) agentrpc.HarnessKind {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "antigravity_cli", "agy", "antigravity":
		return agentrpc.HarnessAGY
	case "codex", "codex_cli":
		return agentrpc.HarnessCodex
	default:
		return fallback
	}
}

func isCompaction429Signal(code, msg, stopReason string) bool {
	combined := strings.ToLower(code + " " + msg + " " + stopReason)
	return strings.Contains(combined, "compaction_429") ||
		strings.Contains(combined, "429") ||
		strings.Contains(combined, "resource_exhausted") ||
		strings.Contains(combined, "rate_limit")
}

func isInterruptedOrFailedStop(stopReason string) bool {
	switch strings.ToLower(strings.TrimSpace(stopReason)) {
	case "interrupted", "cancelled", "canceled", "failed", "error", "aborted":
		return true
	default:
		return false
	}
}

func isFailedStop(stopReason string) bool {
	switch strings.ToLower(strings.TrimSpace(stopReason)) {
	case "failed", "error":
		return true
	default:
		return false
	}
}

func isSuspiciousSilentStop(stopReason string) bool {
	low := strings.ToLower(strings.TrimSpace(stopReason))
	if low == "" {
		return false
	}
	switch low {
	case "end_turn", "stop", "completed", "cancelled", "canceled", "interrupted", "aborted":
		return false
	default:
		return true
	}
}

func formatInteractionReply(req agentrpc.InteractionRequest, reply agentrpc.InteractionReply) string {
	optionLabel := func(opts []agentrpc.InteractionOption, id string) string {
		for _, opt := range opts {
			if opt.ID == id {
				if opt.Label != "" {
					return opt.Label
				}
				return opt.ID
			}
		}
		return id
	}
	var parts []string
	if reply.OptionID != "" {
		parts = append(parts, optionLabel(req.Options, reply.OptionID))
	}
	for _, id := range reply.OptionIDs {
		parts = append(parts, optionLabel(req.Options, id))
	}
	if len(reply.Answers) > 0 {
		qOpts := make(map[string][]agentrpc.InteractionOption, len(req.Questions))
		for _, q := range req.Questions {
			qOpts[q.ID] = q.Options
		}
		qIDs := make([]string, 0, len(reply.Answers))
		for qid := range reply.Answers {
			qIDs = append(qIDs, qid)
		}
		sort.Strings(qIDs)
		for _, qid := range qIDs {
			ans := reply.Answers[qid]
			opts := qOpts[qid]
			var aParts []string
			if ans.OptionID != "" {
				aParts = append(aParts, optionLabel(opts, ans.OptionID))
			}
			for _, id := range ans.OptionIDs {
				aParts = append(aParts, optionLabel(opts, id))
			}
			if strings.TrimSpace(ans.Text) != "" {
				aParts = append(aParts, strings.TrimSpace(ans.Text))
			}
			if len(aParts) > 0 {
				parts = append(parts, qid+": "+strings.Join(aParts, ", "))
			}
		}
	}
	if strings.TrimSpace(reply.Text) != "" {
		parts = append(parts, strings.TrimSpace(reply.Text))
	}
	if len(parts) == 0 {
		if reply.Approved {
			return "Approved"
		}
		return "Rejected"
	}
	return strings.Join(parts, " | ")
}

func cloneInteractionRequest(req agentrpc.InteractionRequest) agentrpc.InteractionRequest {
	cp := req
	if len(req.Options) > 0 {
		cp.Options = append(req.Options[:0:0], req.Options...)
	}
	if len(req.Questions) > 0 {
		cp.Questions = append(req.Questions[:0:0], req.Questions...)
		for i := range cp.Questions {
			if len(cp.Questions[i].Options) > 0 {
				cp.Questions[i].Options = append(cp.Questions[i].Options[:0:0], cp.Questions[i].Options...)
			}
		}
	}
	return cp
}

func cloneActiveInteraction(in *ActiveInteraction) *ActiveInteraction {
	if in == nil {
		return nil
	}
	cp := *in
	cp.Request = cloneInteractionRequest(in.Request)
	return &cp
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func relativizeToTask(task Task, rawPath string) string {
	trimmed := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(rawPath), `\`, "/"), "/")
	normRaw := normalizeWorkDirForMatch(trimmed)
	for _, root := range []string{task.WorktreePath, task.ProjectRoot} {
		normRoot := normalizeWorkDirForMatch(root)
		if normRoot == "" {
			continue
		}
		if strings.HasPrefix(normRaw, normRoot+"/") {
			relNorm := normRaw[len(normRoot)+1:]
			if len(trimmed) >= len(relNorm) && strings.EqualFold(trimmed[len(trimmed)-len(relNorm):], relNorm) {
				return trimmed[len(trimmed)-len(relNorm):]
			}
			return relNorm
		}
	}
	return trimmed
}

func normalizeWorkDirForMatch(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	for len(s) > 1 && strings.HasSuffix(s, "/") && !(len(s) == 3 && s[1] == ':') {
		s = strings.TrimSuffix(s, "/")
	}
	if len(s) >= 7 && strings.EqualFold(s[:5], "/mnt/") && s[6] == '/' {
		drive := strings.ToLower(string(s[5]))
		if drive[0] >= 'a' && drive[0] <= 'z' {
			s = drive + ":" + s[6:]
		}
	} else if len(s) == 6 && strings.EqualFold(s[:5], "/mnt/") {
		drive := strings.ToLower(string(s[5]))
		if drive[0] >= 'a' && drive[0] <= 'z' {
			s = drive + ":/"
		}
	}
	if (len(s) >= 2 && s[1] == ':') || strings.HasPrefix(strings.ToLower(s), "//wsl.localhost/") || strings.HasPrefix(strings.ToLower(s), "//wsl$/") {
		s = strings.ToLower(s)
	}
	return s
}
