package assistant

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
	"golang.org/x/net/html"
)

const (
	maxTeamTasks         = 128
	maxTeamTextBytes     = 8192
	defaultJobTimeoutSec = 60
	maxJobTimeoutSec     = 300
	maxConcurrentJobs    = 16
	maxStoredJobs        = 64
	maxGlobResults       = 200
	maxMultiEditHunks    = 50
	maxImageFileBytes    = 10 << 20 // 10 MiB
	maxWebSearchBytes    = 2 << 20
	maxWebSearchQueryLen = 512
	defaultWebSearchMax  = 8
	maxWebSearchResults  = 20
	duckDuckGoHTMLURL    = "https://html.duckduckgo.com/html/"
	maxHooksConfigBytes  = 512 << 10
	maxHooksPerEvent     = 32
	defaultHookTimeout   = 10 * time.Second
	maxHookTimeout       = 30 * time.Second
	maxHookPayloadEnv    = 16 << 10
)

// ============================================================================
// 1. Agent Team Shared DAG Task Board
// ============================================================================

// TeamTaskStatus tracks the lifecycle of a shared team board task.
type TeamTaskStatus string

const (
	TeamTaskPending    TeamTaskStatus = "pending"
	TeamTaskInProgress TeamTaskStatus = "in_progress"
	TeamTaskDone       TeamTaskStatus = "done"
	TeamTaskFailed     TeamTaskStatus = "failed"
)

// Valid reports whether s is a recognized TeamTaskStatus value.
func (s TeamTaskStatus) Valid() bool {
	switch s {
	case TeamTaskPending, TeamTaskInProgress, TeamTaskDone, TeamTaskFailed:
		return true
	}
	return false
}

// TeamTask represents one node in the conversation's shared agent task DAG.
type TeamTask struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Assignee    string         `json:"assignee,omitempty"`
	Status      TeamTaskStatus `json:"status"`
	DependsOn   []string       `json:"depends_on,omitempty"`
	WriteScopes []string       `json:"write_scopes,omitempty"`
	Result      string         `json:"result,omitempty"`
	Revision    int            `json:"revision"`
	UpdatedAt   time.Time      `json:"updated_at,omitempty"`
}

// Clone returns a deep copy of TeamTask.
func (t TeamTask) Clone() TeamTask {
	t.DependsOn = slices.Clone(t.DependsOn)
	t.WriteScopes = slices.Clone(t.WriteScopes)
	return t
}

// TeamBoard manages a thread-safe per-conversation DAG task board with write-scope conflict checks and CAS locking.
type TeamBoard struct {
	mu     sync.Mutex
	order  []string
	tasks  map[string]*TeamTask
	nextID int
}

// NewTeamBoard creates an empty TeamBoard.
func NewTeamBoard() *TeamBoard {
	return &TeamBoard{
		tasks: make(map[string]*TeamTask),
	}
}

// NewTeamBoardFromSnapshot restores a TeamBoard from a persisted task snapshot.
func NewTeamBoardFromSnapshot(tasks []TeamTask) *TeamBoard {
	b := NewTeamBoard()
	for _, t := range tasks {
		id := strings.TrimSpace(t.ID)
		if id == "" {
			continue
		}
		if _, exists := b.tasks[id]; exists {
			continue
		}
		cp := t.Clone()
		cp.ID = id
		if !cp.Status.Valid() {
			cp.Status = TeamTaskPending
		}
		if cp.Revision < 1 {
			cp.Revision = 1
		}
		b.order = append(b.order, id)
		b.tasks[id] = &cp
		if strings.HasPrefix(id, "task_") {
			if n, err := strconv.Atoi(strings.TrimPrefix(id, "task_")); err == nil && n > b.nextID {
				b.nextID = n
			}
		}
	}
	if len(b.order) > b.nextID {
		b.nextID = len(b.order)
	}
	return b
}

// CreateTask adds a new task to the DAG board and returns overlap warnings against non-done tasks.
func (b *TeamBoard) CreateTask(title, desc string, dependsOn, writeScopes []string) (TeamTask, []string, error) {
	if b == nil {
		return TeamTask{}, nil, errors.New("team board is nil")
	}
	title = strings.TrimSpace(title)
	desc = strings.TrimSpace(desc)
	if title == "" {
		return TeamTask{}, nil, errors.New("task title is required")
	}
	if !utf8.ValidString(title) || strings.IndexByte(title, 0) >= 0 || len(title) > 512 {
		return TeamTask{}, nil, ErrInput
	}
	if !utf8.ValidString(desc) || strings.IndexByte(desc, 0) >= 0 || len(desc) > maxTeamTextBytes {
		return TeamTask{}, nil, ErrInput
	}

	deps := normalizeUniqueStrings(dependsOn)
	scopes := normalizeWriteScopes(writeScopes)

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.tasks == nil {
		b.tasks = make(map[string]*TeamTask)
	}
	if len(b.order) >= maxTeamTasks {
		return TeamTask{}, nil, fmt.Errorf("team board reached limit of %d tasks: %w", maxTeamTasks, ErrLimit)
	}

	for _, depID := range deps {
		if _, ok := b.tasks[depID]; !ok {
			return TeamTask{}, nil, fmt.Errorf("unknown dependency task %q", depID)
		}
	}

	var warnings []string
	if len(scopes) > 0 {
		for _, existingID := range b.order {
			other := b.tasks[existingID]
			if other == nil || other.Status == TeamTaskDone || len(other.WriteScopes) == 0 {
				continue
			}
			for _, sc := range scopes {
				for _, osc := range other.WriteScopes {
					if writeScopesOverlap(sc, osc) {
						warnings = append(warnings, fmt.Sprintf("write scope %q overlaps with active task %s (%s) scope %q", sc, other.ID, other.Title, osc))
					}
				}
			}
		}
	}

	var id string
	for {
		b.nextID++
		candidate := fmt.Sprintf("task_%d", b.nextID)
		if _, exists := b.tasks[candidate]; !exists {
			id = candidate
			break
		}
	}

	task := &TeamTask{
		ID:          id,
		Title:       title,
		Description: desc,
		Status:      TeamTaskPending,
		DependsOn:   deps,
		WriteScopes: scopes,
		Revision:    1,
		UpdatedAt:   time.Now(),
	}
	b.order = append(b.order, id)
	b.tasks[id] = task
	return task.Clone(), warnings, nil
}

// GetTask returns a snapshot of a single task by ID.
func (b *TeamBoard) GetTask(id string) (TeamTask, bool) {
	if b == nil {
		return TeamTask{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.tasks[strings.TrimSpace(id)]
	if !ok || t == nil {
		return TeamTask{}, false
	}
	return t.Clone(), true
}

// ListTasks returns a cloned slice of all board tasks in creation order.
func (b *TeamBoard) ListTasks() []TeamTask {
	return b.Snapshot()
}

// Snapshot returns a cloned slice of all board tasks in creation order.
func (b *TeamBoard) Snapshot() []TeamTask {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.order) == 0 {
		return nil
	}
	out := make([]TeamTask, 0, len(b.order))
	for _, id := range b.order {
		if t := b.tasks[id]; t != nil {
			out = append(out, t.Clone())
		}
	}
	return out
}

// UpdateTask updates a task while enforcing CAS optimistic locking and DAG dependency completion.
func (b *TeamBoard) UpdateTask(id string, expectedRevision int, status TeamTaskStatus, assignee, result string) (TeamTask, error) {
	if b == nil {
		return TeamTask{}, errors.New("team board is nil")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return TeamTask{}, errors.New("task id is required")
	}
	status = TeamTaskStatus(strings.ToLower(strings.TrimSpace(string(status))))
	if status != "" && !status.Valid() {
		return TeamTask{}, fmt.Errorf("invalid task status %q", status)
	}
	assignee = strings.TrimSpace(assignee)
	result = strings.TrimSpace(result)
	if !utf8.ValidString(assignee) || strings.IndexByte(assignee, 0) >= 0 || len(assignee) > 256 {
		return TeamTask{}, ErrInput
	}
	if !utf8.ValidString(result) || strings.IndexByte(result, 0) >= 0 || len(result) > maxTeamTextBytes {
		return TeamTask{}, ErrInput
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	task, ok := b.tasks[id]
	if !ok || task == nil {
		return TeamTask{}, fmt.Errorf("team task %q not found", id)
	}
	if expectedRevision > 0 && task.Revision != expectedRevision {
		return TeamTask{}, fmt.Errorf("TEAM_TASK_CONFLICT: task %s is at revision %d, expected %d", task.ID, task.Revision, expectedRevision)
	}

	targetStatus := task.Status
	if status != "" {
		targetStatus = status
	}
	if targetStatus == TeamTaskInProgress || targetStatus == TeamTaskDone {
		var blockers []string
		for _, depID := range task.DependsOn {
			dep, exists := b.tasks[depID]
			if !exists || dep == nil {
				blockers = append(blockers, depID+"(missing)")
				continue
			}
			if dep.Status != TeamTaskDone {
				blockers = append(blockers, fmt.Sprintf("%s(%s)", depID, dep.Status))
			}
		}
		if len(blockers) > 0 {
			return TeamTask{}, fmt.Errorf("TEAM_TASK_BLOCKED: task %s cannot move to %s before dependencies complete: %s", task.ID, targetStatus, strings.Join(blockers, ", "))
		}
	}

	task.Status = targetStatus
	if assignee != "" {
		task.Assignee = assignee
	}
	if result != "" {
		task.Result = result
	}
	task.Revision++
	task.UpdatedAt = time.Now()
	return task.Clone(), nil
}

// TeamToolDefs returns tool declarations for team_task_create, team_task_list, and team_task_update.
func TeamToolDefs() []ir.ToolDef {
	return []ir.ToolDef{
		{
			Kind:        "function",
			Name:        "team_task_create",
			Description: "Create a task node on the shared Agent Team DAG board with optional dependencies and write-scope ownership paths.",
			InputSchema: toolSchemaObj(map[string]any{
				"title":       map[string]any{"type": "string", "description": "Short task title."},
				"description": map[string]any{"type": "string", "description": "Detailed task specification and acceptance criteria."},
				"depends_on": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Task IDs that must reach 'done' before this task can start or complete.",
				},
				"write_scopes": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "File or directory paths/globs this task plans to modify (checked for overlaps with active tasks).",
				},
			}, "title"),
		},
		{
			Kind:        "function",
			Name:        "team_task_list",
			Description: "List tasks on the shared Agent Team DAG board with their statuses, dependencies, revisions, and write scopes.",
			InputSchema: toolSchemaObj(map[string]any{
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{string(TeamTaskPending), string(TeamTaskInProgress), string(TeamTaskDone), string(TeamTaskFailed)},
					"description": "Optional status filter.",
				},
			}),
		},
		{
			Kind:        "function",
			Name:        "team_task_update",
			Description: "Update a team board task's status, assignee, or result. Enforces DAG dependency checks and optional CAS expected_revision.",
			InputSchema: toolSchemaObj(map[string]any{
				"id":                map[string]any{"type": "string", "description": "Task ID to update."},
				"expected_revision": map[string]any{"type": "integer", "description": "Optional optimistic-lock revision number; update fails if task changed concurrently."},
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{string(TeamTaskPending), string(TeamTaskInProgress), string(TeamTaskDone), string(TeamTaskFailed)},
					"description": "Target task status.",
				},
				"assignee": map[string]any{"type": "string", "description": "Optional worker/role claiming this task."},
				"result":   map[string]any{"type": "string", "description": "Optional summary of output or failure reason."},
			}, "id"),
		},
	}
}

// ExecuteTeamTool executes team_task_create, team_task_list, or team_task_update against board.
func ExecuteTeamTool(board *TeamBoard, name string, args map[string]any) (string, error) {
	if board == nil {
		return "", errors.New("team board is not initialized")
	}
	switch name {
	case "team_task_create":
		title := argString(args, "title")
		desc := argString(args, "description")
		deps := extractStringListArg(args, "depends_on")
		scopes := extractStringListArg(args, "write_scopes")
		task, warnings, err := board.CreateTask(title, desc, deps, scopes)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Created team task %s (rev %d, status=%s): %s", task.ID, task.Revision, task.Status, task.Title)
		if len(task.DependsOn) > 0 {
			fmt.Fprintf(&b, "\nDepends on: %s", strings.Join(task.DependsOn, ", "))
		}
		if len(task.WriteScopes) > 0 {
			fmt.Fprintf(&b, "\nWrite scopes: %s", strings.Join(task.WriteScopes, ", "))
		}
		if len(warnings) > 0 {
			b.WriteString("\nWarnings:")
			for _, w := range warnings {
				b.WriteString("\n- ")
				b.WriteString(w)
			}
		}
		return b.String(), nil

	case "team_task_list":
		filter := TeamTaskStatus(strings.ToLower(strings.TrimSpace(argString(args, "status"))))
		if filter != "" && !filter.Valid() {
			return "", fmt.Errorf("invalid status filter %q", filter)
		}
		tasks := board.ListTasks()
		var filtered []TeamTask
		for _, t := range tasks {
			if filter == "" || t.Status == filter {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) == 0 {
			return "No team tasks on board.", nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Team tasks (%d):", len(filtered))
		for _, t := range filtered {
			fmt.Fprintf(&b, "\n- %s [rev=%d] [%s] %s", t.ID, t.Revision, t.Status, t.Title)
			if t.Assignee != "" {
				fmt.Fprintf(&b, " (assignee=%s)", t.Assignee)
			}
			if len(t.DependsOn) > 0 {
				fmt.Fprintf(&b, " depends_on=[%s]", strings.Join(t.DependsOn, ","))
			}
			if len(t.WriteScopes) > 0 {
				fmt.Fprintf(&b, " scopes=[%s]", strings.Join(t.WriteScopes, ","))
			}
			if t.Result != "" {
				fmt.Fprintf(&b, " result=%q", truncateRunes(t.Result, 160))
			}
		}
		return b.String(), nil

	case "team_task_update":
		id := argString(args, "id")
		expectedRev := argInt(args, "expected_revision", 0)
		status := TeamTaskStatus(argString(args, "status"))
		assignee := argString(args, "assignee")
		result := argString(args, "result")
		task, err := board.UpdateTask(id, expectedRev, status, assignee, result)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Updated team task %s (rev %d, status=%s): %s", task.ID, task.Revision, task.Status, task.Title)
		if task.Assignee != "" {
			fmt.Fprintf(&b, "\nAssignee: %s", task.Assignee)
		}
		if task.Result != "" {
			fmt.Fprintf(&b, "\nResult: %s", task.Result)
		}
		return b.String(), nil

	default:
		return "", fmt.Errorf("unknown team tool %q", name)
	}
}

func normalizeWriteScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		s := canonicalWriteScope(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func canonicalWriteScope(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.TrimLeft(s, "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "."
	}
	return s
}

func scopeBasePrefix(s string) string {
	norm := strings.ToLower(canonicalWriteScope(s))
	for strings.HasSuffix(norm, "/**") || strings.HasSuffix(norm, "/*") {
		if strings.HasSuffix(norm, "/**") {
			norm = strings.TrimSuffix(norm, "/**")
		} else {
			norm = strings.TrimSuffix(norm, "/*")
		}
	}
	return strings.TrimRight(norm, "/")
}

func writeScopesOverlap(a, b string) bool {
	na := strings.ToLower(canonicalWriteScope(a))
	nb := strings.ToLower(canonicalWriteScope(b))
	if na == "" || nb == "" {
		return false
	}
	if na == nb || na == "." || nb == "." || na == "*" || nb == "*" || na == "**" || nb == "**" {
		return true
	}
	if strings.HasPrefix(na, nb+"/") || strings.HasPrefix(nb, na+"/") {
		return true
	}
	if ok, err := globMatch(na, nb); err == nil && ok {
		return true
	}
	if ok, err := globMatch(nb, na); err == nil && ok {
		return true
	}
	pa := scopeBasePrefix(na)
	pb := scopeBasePrefix(nb)
	if pa != "" && pb != "" && (strings.ContainsAny(na, "*?[") || strings.ContainsAny(nb, "*?[")) {
		if !strings.ContainsAny(pa, "*?[") && !strings.ContainsAny(pb, "*?[") {
			if pa == pb || strings.HasPrefix(pa, pb+"/") || strings.HasPrefix(pb, pa+"/") {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// 2. Background Long-Running Jobs (JobManager)
// ============================================================================

const (
	JobStatusRunning   = "running"
	JobStatusCompleted = "completed"
	JobStatusFailed    = "failed"
	JobStatusTimedOut  = "timed_out"
	JobStatusKilled    = "killed"
)

// BackgroundJob captures metadata and bounded output for an asynchronous shell command.
type BackgroundJob struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id,omitempty"`
	Command        string    `json:"command"`
	WorkDir        string    `json:"work_dir"`
	Status         string    `json:"status"`
	ExitCode       int       `json:"exit_code"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at,omitempty"`
	Output         string    `json:"output,omitempty"`
}

type managedJob struct {
	job    BackgroundJob
	cancel context.CancelFunc
	done   chan struct{}
	killed bool
}

// JobManager supervises bounded background commands with guaranteed process-tree cleanup.
type JobManager struct {
	mu         sync.Mutex
	closed     bool
	baseCtx    context.Context
	baseCancel context.CancelFunc
	nextID     int
	order      []string
	jobs       map[string]*managedJob
	wg         sync.WaitGroup
}

// NewJobManager creates a new JobManager instance with its own lifecycle context
// independent of individual conversation turn contexts.
func NewJobManager() *JobManager {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &JobManager{
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		jobs:       make(map[string]*managedJob),
	}
}

func (m *JobManager) ensureBaseCtxLocked() context.Context {
	if m.baseCtx == nil {
		m.baseCtx, m.baseCancel = context.WithCancel(context.Background())
	}
	return m.baseCtx
}

// Start launches a command asynchronously in a background goroutine with bounded max 300s timeout.
// The caller's ctx is checked as a preflight guard only; the background job runs under the
// JobManager's own lifecycle context so it survives across conversation turns.
func (m *JobManager) Start(ctx context.Context, command, workDir string, timeoutSec int) (BackgroundJob, error) {
	return m.StartForConversation(ctx, "", command, workDir, timeoutSec)
}

// StartForConversation launches a background command tagged with convID under the JobManager's
// runtime lifecycle context so it survives past the originating turn's ctx cancellation.
func (m *JobManager) StartForConversation(ctx context.Context, convID, command, workDir string, timeoutSec int) (BackgroundJob, error) {
	if m == nil {
		return BackgroundJob{}, errors.New("job manager is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return BackgroundJob{}, err
	}
	if timeoutSec <= 0 {
		timeoutSec = defaultJobTimeoutSec
	}
	if timeoutSec > maxJobTimeoutSec {
		timeoutSec = maxJobTimeoutSec
	}

	req := ExecRequest{
		Command: command,
		WorkDir: strings.TrimSpace(workDir),
		Shell:   "auto",
		Timeout: defaultExecTimeout,
		MaxOut:  defaultExecMaxOut,
	}
	norm, err := normalizeExecRequest(req)
	if err != nil {
		return BackgroundJob{}, fmt.Errorf("invalid background job request: %w", err)
	}
	norm.Timeout = time.Duration(timeoutSec) * time.Second

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return BackgroundJob{}, errors.New("job manager is closed")
	}
	if m.jobs == nil {
		m.jobs = make(map[string]*managedJob)
	}
	running := 0
	for _, entry := range m.jobs {
		if entry.job.Status == JobStatusRunning {
			running++
		}
	}
	if running >= maxConcurrentJobs {
		m.mu.Unlock()
		return BackgroundJob{}, fmt.Errorf("maximum of %d concurrent background jobs reached", maxConcurrentJobs)
	}

	jobCtx, cancel := context.WithCancel(m.ensureBaseCtxLocked())

	m.nextID++
	id := fmt.Sprintf("job_%d", m.nextID)
	entry := &managedJob{
		job: BackgroundJob{
			ID:             id,
			ConversationID: strings.TrimSpace(convID),
			Command:        norm.Command,
			WorkDir:        norm.WorkDir,
			Status:         JobStatusRunning,
			StartedAt:      time.Now(),
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	m.order = append(m.order, id)
	m.jobs[id] = entry
	m.evictOldLocked()
	initial := entry.job
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		defer close(entry.done)
		defer cancel()

		var (
			res     ExecResult
			execErr error
		)
		if norm.Timeout <= maxExecTimeout {
			res, execErr = execBoundedCommand(jobCtx, norm)
		} else {
			res, execErr = runPlatformCommand(jobCtx, norm)
		}

		out := formatJobOutput(res)
		finished := time.Now()

		var cmdExecErr *ExecError
		isExecErr := errors.As(execErr, &cmdExecErr)

		m.mu.Lock()
		entry.job.FinishedAt = finished
		entry.job.Output = out
		switch {
		case entry.killed:
			entry.job.Status = JobStatusKilled
			entry.job.ExitCode = -1
		case res.TimedOut || (isExecErr && cmdExecErr.TimedOut):
			entry.job.Status = JobStatusTimedOut
			entry.job.ExitCode = -1
		case execErr != nil && !isExecErr:
			if errors.Is(execErr, context.Canceled) {
				entry.job.Status = JobStatusKilled
			} else {
				entry.job.Status = JobStatusFailed
				if entry.job.Output == "" {
					entry.job.Output = execErr.Error()
				}
			}
			entry.job.ExitCode = -1
		case isExecErr:
			entry.job.Status = JobStatusFailed
			entry.job.ExitCode = res.ExitCode
			if entry.job.ExitCode == 0 {
				entry.job.ExitCode = cmdExecErr.ExitCode
			}
			if entry.job.Output == "" {
				entry.job.Output = cmdExecErr.Error()
			}
		case res.ExitCode == 0:
			entry.job.Status = JobStatusCompleted
			entry.job.ExitCode = 0
		default:
			entry.job.Status = JobStatusFailed
			entry.job.ExitCode = res.ExitCode
		}
		m.mu.Unlock()
	}()

	return initial, nil
}

// List returns snapshots of all tracked background jobs in creation order.
func (m *JobManager) List() []BackgroundJob {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.order) == 0 {
		return nil
	}
	out := make([]BackgroundJob, 0, len(m.order))
	for _, id := range m.order {
		if entry := m.jobs[id]; entry != nil {
			out = append(out, entry.job)
		}
	}
	return out
}

// Output returns the current snapshot and captured output of background job id.
func (m *JobManager) Output(id string) (BackgroundJob, error) {
	if m == nil {
		return BackgroundJob{}, errors.New("job manager is nil")
	}
	id = strings.TrimSpace(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.jobs[id]
	if !ok || entry == nil {
		return BackgroundJob{}, fmt.Errorf("background job %q not found", id)
	}
	return entry.job, nil
}

// Wait blocks until background job id finishes or ctx is canceled.
func (m *JobManager) Wait(ctx context.Context, id string) (BackgroundJob, error) {
	if m == nil {
		return BackgroundJob{}, errors.New("job manager is nil")
	}
	id = strings.TrimSpace(id)
	m.mu.Lock()
	entry, ok := m.jobs[id]
	if !ok || entry == nil {
		m.mu.Unlock()
		return BackgroundJob{}, fmt.Errorf("background job %q not found", id)
	}
	done := entry.done
	m.mu.Unlock()

	select {
	case <-done:
		return m.Output(id)
	case <-ctx.Done():
		return BackgroundJob{}, ctx.Err()
	}
}

// Kill cancels job id and waits for its Windows Job Object / process group to terminate cleanly.
func (m *JobManager) Kill(id string) error {
	if m == nil {
		return errors.New("job manager is nil")
	}
	id = strings.TrimSpace(id)
	m.mu.Lock()
	entry, ok := m.jobs[id]
	if !ok || entry == nil {
		m.mu.Unlock()
		return fmt.Errorf("background job %q not found", id)
	}
	if entry.job.Status != JobStatusRunning {
		m.mu.Unlock()
		return nil
	}
	entry.killed = true
	cancel := entry.cancel
	done := entry.done
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	return nil
}

// StopByConversation terminates all running background jobs belonging to convID
// and waits (bounded) for their process trees to exit. Returns the number of jobs stopped.
func (m *JobManager) StopByConversation(convID string) int {
	if m == nil {
		return 0
	}
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return 0
	}

	type target struct {
		cancel context.CancelFunc
		done   chan struct{}
	}
	var targets []target

	m.mu.Lock()
	for _, entry := range m.jobs {
		if entry != nil && entry.job.ConversationID == convID && entry.job.Status == JobStatusRunning {
			entry.killed = true
			targets = append(targets, target{cancel: entry.cancel, done: entry.done})
		}
	}
	m.mu.Unlock()

	for _, t := range targets {
		if t.cancel != nil {
			t.cancel()
		}
	}
	if len(targets) > 0 {
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for _, t := range targets {
			select {
			case <-t.done:
			case <-deadline.C:
				return len(targets)
			}
		}
	}
	return len(targets)
}

// CloseAll cancels the manager's lifecycle context and every running background job,
// waiting for all worker goroutines to exit cleanly.
func (m *JobManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	baseCancel := m.baseCancel
	var cancels []context.CancelFunc
	for _, entry := range m.jobs {
		if entry != nil && entry.job.Status == JobStatusRunning {
			entry.killed = true
			if entry.cancel != nil {
				cancels = append(cancels, entry.cancel)
			}
		}
	}
	m.mu.Unlock()

	if baseCancel != nil {
		baseCancel()
	}
	for _, c := range cancels {
		c()
	}
	m.wg.Wait()
}

// Close cancels all running background jobs and shuts down the JobManager lifecycle context.
func (m *JobManager) Close() error {
	m.CloseAll()
	return nil
}

func (m *JobManager) evictOldLocked() {
	if len(m.order) <= maxStoredJobs {
		return
	}
	for i := 0; i < len(m.order) && len(m.order) > maxStoredJobs; {
		id := m.order[i]
		entry := m.jobs[id]
		if entry == nil || entry.job.Status != JobStatusRunning {
			delete(m.jobs, id)
			m.order = append(m.order[:i], m.order[i+1:]...)
			continue
		}
		i++
	}
}

func formatJobOutput(res ExecResult) string {
	var b strings.Builder
	stdout := strings.ToValidUTF8(strings.TrimRight(res.Stdout, "\r\n"), "\ufffd")
	stderr := strings.ToValidUTF8(strings.TrimRight(res.Stderr, "\r\n"), "\ufffd")
	if stdout != "" {
		b.WriteString(stdout)
	}
	if stderr != "" {
		if b.Len() > 0 {
			b.WriteString("\n--- stderr ---\n")
		}
		b.WriteString(stderr)
	}
	if res.Truncated {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("... [output truncated]")
	}
	return b.String()
}

// JobToolDefs returns tool declarations for job_start, job_list, job_output, and job_kill.
func JobToolDefs() []ir.ToolDef {
	return []ir.ToolDef{
		{
			Kind:        "function",
			Name:        "job_start",
			Description: "Start a bounded background shell command (up to 300s timeout) with isolated process-tree management.",
			InputSchema: toolSchemaObj(map[string]any{
				"command":         map[string]any{"type": "string", "description": "Shell command line to run in the background."},
				"cwd":             map[string]any{"type": "string", "description": "Optional working directory (defaults to workspace working directory)."},
				"timeout_seconds": map[string]any{"type": "integer", "description": "Timeout in seconds (1 to 300, default 60)."},
			}, "command"),
		},
		{
			Kind:        "function",
			Name:        "job_list",
			Description: "List background jobs started in this session with their statuses and exit codes.",
			InputSchema: toolSchemaObj(map[string]any{}),
		},
		{
			Kind:        "function",
			Name:        "job_output",
			Description: "Inspect status and captured stdout/stderr output for a background job.",
			InputSchema: toolSchemaObj(map[string]any{
				"id": map[string]any{"type": "string", "description": "Background job ID."},
			}, "id"),
		},
		{
			Kind:        "function",
			Name:        "job_kill",
			Description: "Terminate a running background job and its entire child process tree.",
			InputSchema: toolSchemaObj(map[string]any{
				"id": map[string]any{"type": "string", "description": "Background job ID to kill."},
			}, "id"),
		},
	}
}

// ExecuteJobTool dispatches job_start, job_list, job_output, and job_kill against jm.
func ExecuteJobTool(jm *JobManager, ctx context.Context, defaultWorkDir, name string, args map[string]any) (string, error) {
	if jm == nil {
		return "", errors.New("job manager is not initialized")
	}
	switch name {
	case "job_start":
		cmdText := argString(args, "command")
		cwd := strings.TrimSpace(argString(args, "cwd"))
		if cwd == "" {
			cwd = defaultWorkDir
		} else if !filepath.IsAbs(cwd) && defaultWorkDir != "" {
			cwd = filepath.Join(defaultWorkDir, cwd)
		}
		timeoutSec := argInt(args, "timeout_seconds", defaultJobTimeoutSec)
		convID := strings.TrimSpace(argString(args, "conversation_id"))
		var (
			job BackgroundJob
			err error
		)
		if convID != "" {
			job, err = jm.StartForConversation(ctx, convID, cmdText, cwd, timeoutSec)
		} else {
			job, err = jm.Start(ctx, cmdText, cwd, timeoutSec)
		}
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Started background job %s (status=%s, cwd=%s): %s", job.ID, job.Status, job.WorkDir, job.Command), nil

	case "job_list":
		jobs := jm.List()
		if len(jobs) == 0 {
			return "No background jobs.", nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Background jobs (%d):", len(jobs))
		for _, j := range jobs {
			fmt.Fprintf(&b, "\n- %s [%s] exit=%d cmd=%s", j.ID, j.Status, j.ExitCode, truncateRunes(j.Command, 100))
		}
		return b.String(), nil

	case "job_output":
		id := argString(args, "id")
		job, err := jm.Output(id)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Job %s\nstatus: %s\nexit_code: %d\ncwd: %s\ncommand: %s", job.ID, job.Status, job.ExitCode, job.WorkDir, job.Command)
		if job.Output != "" {
			b.WriteString("\n--- output ---\n")
			b.WriteString(truncateBytes(job.Output, toolMaxOutputBytes))
		}
		return b.String(), nil

	case "job_kill":
		id := argString(args, "id")
		if err := jm.Kill(id); err != nil {
			return "", err
		}
		job, err := jm.Output(id)
		if err != nil {
			return fmt.Sprintf("Killed background job %s.", id), nil
		}
		return fmt.Sprintf("Background job %s terminated (status=%s).", job.ID, job.Status), nil

	default:
		return "", fmt.Errorf("unknown job tool %q", name)
	}
}

// ============================================================================
// 3. Additional Built-in Tools: Glob, MultiEdit, ReadImage, WebSearch
// ============================================================================

// GlobFiles recursively matches files under rootDir supporting '**', '*', '?', and '[...]',
// skipping VCS/dependency directories (.git, node_modules, etc.) and bounding output to maxResults (<= 200).
func GlobFiles(ctx context.Context, rootDir, pattern string, maxResults int) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return nil, errors.New("root directory is required")
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, ErrScope
	}
	absRoot = filepath.Clean(absRoot)
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("cannot access directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", absRoot)
	}

	normPat, err := normalizeGlobPattern(pattern)
	if err != nil {
		return nil, err
	}
	if err := validateGlobPattern(normPat); err != nil {
		return nil, err
	}

	if maxResults <= 0 || maxResults > maxGlobResults {
		maxResults = maxGlobResults
	}

	var matches []string
	stopErr := errors.New("glob limit reached")
	walkErr := filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if p != absRoot && skipSearchDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(absRoot, p)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		ok, merr := globMatch(normPat, relSlash)
		if merr != nil {
			return merr
		}
		if ok {
			matches = append(matches, relSlash)
			if len(matches) >= maxResults {
				return stopErr
			}
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, stopErr) {
		return nil, walkErr
	}
	slices.Sort(matches)
	return matches, nil
}

func normalizeGlobPattern(pattern string) (string, error) {
	p := strings.TrimSpace(pattern)
	if p == "" || len(p) > 1024 || !utf8.ValidString(p) || strings.IndexByte(p, 0) >= 0 {
		return "", errors.New("glob pattern must be a non-empty valid UTF-8 string")
	}
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return "", errors.New("glob pattern must not be empty")
	}
	return p, nil
}

func validateGlobPattern(pattern string) error {
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "" || seg == "**" {
			continue
		}
		collapsed := collapseDoubleStarSegment(seg)
		if _, err := path.Match(collapsed, ""); err != nil {
			return fmt.Errorf("invalid glob pattern %q: %w", pattern, err)
		}
	}
	return nil
}

func collapseDoubleStarSegment(seg string) string {
	for strings.Contains(seg, "**") {
		seg = strings.ReplaceAll(seg, "**", "*")
	}
	return seg
}

func globMatch(pattern, relPath string) (bool, error) {
	patSegs := splitNonEmptySlash(pattern)
	pathSegs := splitNonEmptySlash(relPath)
	pLen := len(patSegs)
	sLen := len(pathSegs)

	// DP table: 0=unvisited, 1=false, 2=true
	stride := sLen + 1
	memo := make([]int8, (pLen+1)*stride)

	var match func(pi, si int) (bool, error)
	match = func(pi, si int) (bool, error) {
		idx := pi*stride + si
		if v := memo[idx]; v != 0 {
			return v == 2, nil
		}
		var res bool
		var err error
		switch {
		case pi == pLen && si == sLen:
			res = true
		case pi == pLen:
			res = false
		case patSegs[pi] == "**":
			// Match zero segments or consume one path segment and stay on "**".
			res, err = match(pi+1, si)
			if err == nil && !res && si < sLen {
				res, err = match(pi, si+1)
			}
		case si == sLen:
			res = false
		default:
			segOk, perr := path.Match(collapseDoubleStarSegment(patSegs[pi]), pathSegs[si])
			if perr != nil {
				return false, perr
			}
			if segOk {
				res, err = match(pi+1, si+1)
			}
		}
		if err != nil {
			return false, err
		}
		if res {
			memo[idx] = 2
		} else {
			memo[idx] = 1
		}
		return res, nil
	}
	return match(0, 0)
}

func splitNonEmptySlash(s string) []string {
	parts := strings.Split(s, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

// EditHunk describes one exact text replacement inside a multi_edit operation.
type EditHunk struct {
	Target      string `json:"target"`
	Replacement string `json:"replacement"`
	ReplaceAll  bool   `json:"replace_all,omitempty"`
}

// MultiEditResult captures the unified diff, replacement count, and undo backup metadata for multi_edit.
type MultiEditResult struct {
	Path         string `json:"path"`
	Diff         string `json:"diff"`
	AppliedHunks int    `json:"applied_hunks"`
	Replacements int    `json:"replacements"`
	BackupPath   string `json:"backup_path,omitempty"`
	Applied      bool   `json:"applied"`
}

// ParseEditHunksArg parses an array of {target, replacement, replace_all?} objects from tool arguments.
func ParseEditHunksArg(raw any) ([]EditHunk, error) {
	if raw == nil {
		return nil, errors.New("edits array is required")
	}
	switch v := raw.(type) {
	case []EditHunk:
		if len(v) == 0 {
			return nil, errors.New("edits array must not be empty")
		}
		return slices.Clone(v), nil
	case []map[string]any:
		if len(v) == 0 {
			return nil, errors.New("edits array must not be empty")
		}
		out := make([]EditHunk, 0, len(v))
		for _, m := range v {
			out = append(out, EditHunk{
				Target:      argString(m, "target"),
				Replacement: argString(m, "replacement"),
				ReplaceAll:  argBool(m, "replace_all"),
			})
		}
		return out, nil
	case []any:
		if len(v) == 0 {
			return nil, errors.New("edits array must not be empty")
		}
		out := make([]EditHunk, 0, len(v))
		for i, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("edit #%d must be an object", i+1)
			}
			out = append(out, EditHunk{
				Target:      argString(m, "target"),
				Replacement: argString(m, "replacement"),
				ReplaceAll:  argBool(m, "replace_all"),
			})
		}
		return out, nil
	default:
		return nil, errors.New("edits must be an array of {target, replacement} objects")
	}
}

// MultiEditPreview validates all hunks in memory against filePath and returns the unified diff without writing to disk.
func MultiEditPreview(filePath string, hunks []EditHunk) (MultiEditResult, error) {
	return MultiEditPreviewAndApply("", filePath, hunks, true)
}

// MultiEditPreviewAndApply validates all hunks cleanly in memory BEFORE mutating the file,
// produces one unified diff, and (when dryRun is false) creates an atomic undo backup and writes atomically.
func MultiEditPreviewAndApply(dataDir, filePath string, hunks []EditHunk, dryRun bool) (MultiEditResult, error) {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" || !utf8.ValidString(filePath) || strings.IndexByte(filePath, 0) >= 0 {
		return MultiEditResult{}, ErrInput
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return MultiEditResult{}, ErrScope
	}
	abs = filepath.Clean(abs)
	if isHardBlockedWritePath(abs, dataDir) {
		return MultiEditResult{}, fmt.Errorf("editing protected path %q is not allowed", abs)
	}
	if len(hunks) == 0 {
		return MultiEditResult{}, errors.New("at least one edit hunk is required")
	}
	if len(hunks) > maxMultiEditHunks {
		return MultiEditResult{}, fmt.Errorf("too many edit hunks (%d, max %d): %w", len(hunks), maxMultiEditHunks, ErrLimit)
	}

	raw, err := os.ReadFile(abs)
	if err != nil {
		return MultiEditResult{}, fmt.Errorf("read file for multi_edit: %w", err)
	}
	if len(raw) > toolMaxWriteBytes || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return MultiEditResult{}, errors.New("file is binary or exceeds editable size limit")
	}

	oldText := string(raw)
	updated := oldText
	totalReplacements := 0

	// Validate and stage EVERY hunk against in-memory text before touching disk.
	for i, h := range hunks {
		if h.Target == "" {
			return MultiEditResult{}, fmt.Errorf("hunk #%d target must not be empty", i+1)
		}
		if !utf8.ValidString(h.Target) || !utf8.ValidString(h.Replacement) || strings.IndexByte(h.Replacement, 0) >= 0 {
			return MultiEditResult{}, fmt.Errorf("hunk #%d contains invalid UTF-8 or NUL byte: %w", i+1, ErrInput)
		}
		count := strings.Count(updated, h.Target)
		if count == 0 {
			return MultiEditResult{}, fmt.Errorf("hunk #%d target not found in file; no edits were applied", i+1)
		}
		if !h.ReplaceAll && count > 1 {
			return MultiEditResult{}, fmt.Errorf("hunk #%d target matched %d occurrences; provide more surrounding context or set replace_all=true", i+1, count)
		}
		if h.ReplaceAll {
			updated = strings.ReplaceAll(updated, h.Target, h.Replacement)
			totalReplacements += count
		} else {
			updated = strings.Replace(updated, h.Target, h.Replacement, 1)
			totalReplacements++
		}
		if len(updated) > toolMaxWriteBytes {
			return MultiEditResult{}, fmt.Errorf("result after hunk #%d exceeds max editable size: %w", i+1, ErrLimit)
		}
	}

	diff := unifiedDiff(filepath.Base(abs), oldText, updated)
	res := MultiEditResult{
		Path:         abs,
		Diff:         diff,
		AppliedHunks: len(hunks),
		Replacements: totalReplacements,
		Applied:      false,
	}
	if dryRun {
		return res, nil
	}

	bakPath, _, err := createUndoBackup(dataDir, abs)
	if err != nil {
		return MultiEditResult{}, fmt.Errorf("create undo backup: %w", err)
	}
	if err := appcfg.AtomicWriteFile(abs, []byte(updated), 0600); err != nil {
		return MultiEditResult{}, fmt.Errorf("write edited file: %w", err)
	}
	res.BackupPath = bakPath
	res.Applied = true
	return res, nil
}

// ReadImageFile reads a local PNG, JPEG, WebP, or GIF image (capped at 10 MiB, verified by magic bytes)
// and returns its canonical MIME media type, standard base64 payload, and raw byte size.
func ReadImageFile(filePath string) (mediaType string, base64Data string, byteSize int, err error) {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" || !utf8.ValidString(filePath) || strings.IndexByte(filePath, 0) >= 0 {
		return "", "", 0, ErrInput
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", "", 0, fmt.Errorf("open image file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", "", 0, fmt.Errorf("stat image file: %w", err)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return "", "", 0, fmt.Errorf("%s is not a regular image file", filePath)
	}
	if info.Size() == 0 {
		return "", "", 0, errors.New("image file is empty")
	}
	if info.Size() > maxImageFileBytes {
		return "", "", 0, fmt.Errorf("image file exceeds 10 MiB limit (%d bytes): %w", info.Size(), ErrLimit)
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxImageFileBytes+1))
	if err != nil {
		return "", "", 0, fmt.Errorf("read image file: %w", err)
	}
	if len(raw) == 0 {
		return "", "", 0, errors.New("image file is empty")
	}
	if len(raw) > maxImageFileBytes {
		return "", "", 0, fmt.Errorf("image file exceeds 10 MiB limit: %w", ErrLimit)
	}

	mt := detectImageMagic(raw)
	if mt == "" {
		return "", "", 0, errors.New("unsupported or invalid image file (magic bytes must be PNG, JPEG, WebP, or GIF)")
	}
	return mt, base64.StdEncoding.EncodeToString(raw), len(raw), nil
}

// BuildImageContentBlock reads filePath via ReadImageFile and wraps it in a canonical ir.BlockImage.
func BuildImageContentBlock(filePath string) (ir.ContentBlock, int, error) {
	mediaType, b64, size, err := ReadImageFile(filePath)
	if err != nil {
		return ir.ContentBlock{}, 0, err
	}
	return ir.ContentBlock{
		Kind:       ir.BlockImage,
		SourceType: "base64",
		MediaType:  mediaType,
		Data:       b64,
		Filename:   filepath.Base(filePath),
	}, size, nil
}

func detectImageMagic(raw []byte) string {
	// PNG: 89 50 4E 47 0D 0A 1A 0A
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "image/png"
	}
	// JPEG: FF D8 FF
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		return "image/jpeg"
	}
	// GIF: GIF87a / GIF89a
	if len(raw) >= 6 && (bytes.Equal(raw[:6], []byte("GIF87a")) || bytes.Equal(raw[:6], []byte("GIF89a"))) {
		return "image/gif"
	}
	// WebP: RIFF....WEBP
	if len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return ""
}

// WebSearchResult represents one organic result parsed from a public web search response.
type WebSearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

// WebSearchPublic performs an SSRF-safe public web search via DuckDuckGo's HTML endpoint.
func WebSearchPublic(ctx context.Context, client *http.Client, query string, maxResults int) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("search query is required")
	}
	if len(query) > maxWebSearchQueryLen || !utf8.ValidString(query) || strings.ContainsAny(query, "\x00\r\n") {
		return "", ErrInput
	}
	if maxResults <= 0 {
		maxResults = defaultWebSearchMax
	}
	if maxResults > maxWebSearchResults {
		maxResults = maxWebSearchResults
	}

	searchURL := duckDuckGoHTMLURL + "?q=" + url.QueryEscape(query)
	if _, err := publicURL(searchURL); err != nil {
		return "", err
	}

	ownClient := false
	if client == nil {
		client = publicClient()
		ownClient = true
	}
	if ownClient {
		defer client.CloseIdleConnections()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return "", fmt.Errorf("build web search request: %w", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AgentDeck/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("web search request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("web search returned HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxWebSearchBytes+1))
	if err != nil {
		return "", fmt.Errorf("read web search body: %w", err)
	}
	if len(raw) > maxWebSearchBytes {
		raw = raw[:maxWebSearchBytes]
	}

	results := ParseDuckDuckGoHTML(string(raw), maxResults)
	return FormatWebSearchResults(query, results), nil
}

// ParseDuckDuckGoHTML extracts organic result titles, target URLs, and snippets from DuckDuckGo HTML markup.
func ParseDuckDuckGoHTML(markup string, maxResults int) []WebSearchResult {
	if maxResults <= 0 {
		maxResults = defaultWebSearchMax
	}
	if maxResults > maxWebSearchResults {
		maxResults = maxWebSearchResults
	}
	root, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return nil
	}

	var results []WebSearchResult
	seenURLs := make(map[string]bool, maxResults)

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if len(results) >= maxResults {
			return
		}
		if n.Type == html.ElementNode && n.Data == "div" && hasHTMLClass(n, "result") {
			if hasHTMLClass(n, "result--ad") || hasHTMLClass(n, "result--more") {
				return
			}
			var title, rawHref, snippet string
			var scan func(*html.Node)
			scan = func(cur *html.Node) {
				if cur.Type == html.ElementNode {
					if cur.Data == "a" && hasHTMLClass(cur, "result__a") && title == "" {
						title = cleanWhitespace(nodeInnerText(cur))
						rawHref = htmlAttr(cur, "href")
					} else if hasHTMLClass(cur, "result__snippet") && snippet == "" {
						snippet = cleanWhitespace(nodeInnerText(cur))
					}
				}
				for c := cur.FirstChild; c != nil; c = c.NextSibling {
					scan(c)
				}
			}
			scan(n)

			resolved := unwrapDuckDuckGoURL(rawHref)
			if title != "" && resolved != "" && !seenURLs[resolved] {
				if _, err := publicURL(resolved); err == nil {
					seenURLs[resolved] = true
					results = append(results, WebSearchResult{
						Title:   truncateRunes(title, 200),
						URL:     resolved,
						Snippet: truncateRunes(snippet, 400),
					})
				}
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return results
}

// FormatWebSearchResults renders structured search results into a clean numbered Markdown/text list.
func FormatWebSearchResults(query string, results []WebSearchResult) string {
	if len(results) == 0 {
		return fmt.Sprintf("No search results found for %q.", query)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Search results for %q (%d):\n", query, len(results))
	for i, r := range results {
		fmt.Fprintf(&b, "\n%d. %s\n   URL: %s", i+1, r.Title, r.URL)
		if r.Snippet != "" {
			fmt.Fprintf(&b, "\n   %s", r.Snippet)
		}
	}
	return b.String()
}

func unwrapDuckDuckGoURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		s = "https:" + s
	} else if strings.HasPrefix(s, "/") {
		s = "https://duckduckgo.com" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	if uddg := strings.TrimSpace(u.Query().Get("uddg")); uddg != "" {
		if decoded, err := url.QueryUnescape(uddg); err == nil && decoded != "" {
			return decoded
		}
		return uddg
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return u.String()
	}
	return ""
}

func hasHTMLClass(n *html.Node, want string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, cls := range strings.Fields(a.Val) {
				if cls == want {
					return true
				}
			}
		}
	}
	return false
}

func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func cleanWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// ExtraHarnessToolDefs returns tool declarations for glob, multi_edit, read_image, and web_search.
func ExtraHarnessToolDefs() []ir.ToolDef {
	return []ir.ToolDef{
		{
			Kind:        "function",
			Name:        "glob",
			Description: "Find files matching a glob pattern (supports '**', '*', '?', '[...]') recursively. Skips .git and node_modules; bounded to 200 matches.",
			InputSchema: toolSchemaObj(map[string]any{
				"pattern":     map[string]any{"type": "string", "description": "Glob pattern such as '**/*.go' or 'src/**/*.ts'."},
				"path":        map[string]any{"type": "string", "description": "Optional root directory (defaults to working directory)."},
				"max_results": map[string]any{"type": "integer", "description": "Maximum matches to return (1 to 200, default 200)."},
			}, "pattern"),
		},
		{
			Kind:        "function",
			Name:        "multi_edit",
			Description: "Apply multiple exact text replacements to a single file atomically. Validates all hunks before mutating, produces one unified diff, and creates an undo backup.",
			InputSchema: toolSchemaObj(map[string]any{
				"path": map[string]any{"type": "string", "description": "Target file path."},
				"edits": map[string]any{
					"type":        "array",
					"description": "Ordered list of exact replacements to apply atomically.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"target":      map[string]any{"type": "string", "description": "Exact existing text to replace."},
							"replacement": map[string]any{"type": "string", "description": "Replacement text."},
							"replace_all": map[string]any{"type": "boolean", "description": "Replace every occurrence instead of requiring a single match."},
						},
						"required": []string{"target", "replacement"},
					},
				},
			}, "path", "edits"),
		},
		{
			Kind:        "function",
			Name:        "read_image",
			Description: "Read a local PNG, JPEG, WebP, or GIF image (max 10 MiB, magic-byte verified) for visual inspection.",
			InputSchema: toolSchemaObj(map[string]any{
				"path": map[string]any{"type": "string", "description": "Image file path (absolute or relative to working directory)."},
			}, "path"),
		},
		{
			Kind:        "function",
			Name:        "web_search",
			Description: "Search the public web safely via DuckDuckGo and return organic titles, URLs, and snippets.",
			InputSchema: toolSchemaObj(map[string]any{
				"query":       map[string]any{"type": "string", "description": "Search query string."},
				"max_results": map[string]any{"type": "integer", "description": "Maximum number of results (1 to 20, default 8)."},
			}, "query"),
		},
	}
}

// ============================================================================
// 4. Lifecycle Hooks Runner (Claude Code compatible command hooks)
// ============================================================================

// HookEvent identifies a Harness lifecycle hook point.
type HookEvent string

const (
	HookPreToolUse  HookEvent = "PreToolUse"
	HookPostToolUse HookEvent = "PostToolUse"
	HookStop        HookEvent = "Stop"
)

// HookResult captures the outcome of running lifecycle hooks for an event.
type HookResult struct {
	Blocked  bool   `json:"blocked,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Feedback string `json:"feedback,omitempty"`
}

type hookEntry struct {
	matcher   string
	matcherRe *regexp.Regexp
	command   string
	timeout   time.Duration
}

// HooksRunner executes configured command hooks for PreToolUse, PostToolUse, and Stop events.
type HooksRunner struct {
	events map[HookEvent][]hookEntry
}

// LoadHooksConfig loads optional command hooks from <dataDir>/assistant/hooks.json and
// <workDir>/.claude/settings.json ("hooks" section). Missing or empty files silently yield an empty runner.
func LoadHooksConfig(dataDir, workDir string) *HooksRunner {
	hr := &HooksRunner{
		events: make(map[HookEvent][]hookEntry),
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		hr.loadFile(filepath.Join(d, "assistant", "hooks.json"), true)
	}
	if w := strings.TrimSpace(workDir); w != "" {
		hr.loadFile(filepath.Join(w, ".claude", "settings.json"), false)
	}
	return hr
}

// Count returns the number of loaded hooks registered for event.
func (hr *HooksRunner) Count(event HookEvent) int {
	if hr == nil {
		return 0
	}
	return len(hr.events[event])
}

// Empty reports whether no hooks are configured for any event.
func (hr *HooksRunner) Empty() bool {
	if hr == nil {
		return true
	}
	for _, list := range hr.events {
		if len(list) > 0 {
			return false
		}
	}
	return true
}

// Run executes all command hooks matching (event, toolName) sequentially.
// Exit code 2 blocks the action with stderr/stdout as Reason; other non-zero exit codes are ignored safely.
func (hr *HooksRunner) Run(ctx context.Context, event HookEvent, toolName, payloadJSON, workDir string) HookResult {
	if hr == nil {
		return HookResult{}
	}
	entries := hr.events[event]
	if len(entries) == 0 {
		return HookResult{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return HookResult{}
	}

	resolvedWorkDir := ""
	if w := strings.TrimSpace(workDir); w != "" {
		if abs, err := filepath.Abs(w); err == nil {
			if fi, serr := os.Stat(abs); serr == nil && fi.IsDir() {
				resolvedWorkDir = abs
			}
		}
	}

	safePayload := sanitizeHookEnvValue(payloadJSON, maxHookPayloadEnv)
	env := []string{
		"AGENT_HOOK_EVENT=" + string(event),
		"AGENT_HOOK_TOOL=" + sanitizeHookEnvValue(toolName, 256),
		"AGENT_HOOK_PAYLOAD=" + safePayload,
	}

	var feedbackParts []string
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if !entry.matches(toolName) {
			continue
		}
		timeout := entry.timeout
		if timeout <= 0 {
			timeout = defaultHookTimeout
		}
		res, err := execBoundedCommand(ctx, ExecRequest{
			Command: entry.command,
			WorkDir: resolvedWorkDir,
			Shell:   "auto",
			Timeout: timeout,
			MaxOut:  16 << 10,
			Env:     env,
		})
		var execErr *ExecError
		if res.TimedOut || (err != nil && (!errors.As(err, &execErr) || execErr.TimedOut)) {
			continue
		}
		stdout := strings.TrimSpace(strings.ToValidUTF8(res.Stdout, "\ufffd"))
		stderr := strings.TrimSpace(strings.ToValidUTF8(res.Stderr, "\ufffd"))
		switch res.ExitCode {
		case 0:
			if stdout != "" {
				feedbackParts = append(feedbackParts, stdout)
			}
		case 2:
			reason := stderr
			if reason == "" {
				reason = stdout
			}
			if reason == "" {
				reason = "blocked by hook"
			}
			return HookResult{
				Blocked:  true,
				Reason:   reason,
				Feedback: strings.Join(feedbackParts, "\n"),
			}
		default:
			// Non-blocking error exit codes are swallowed safely without crashing the Harness.
		}
	}

	return HookResult{
		Feedback: strings.Join(feedbackParts, "\n"),
	}
}

func (e hookEntry) matches(toolName string) bool {
	if e.matcher == "" || e.matcher == "*" {
		return true
	}
	if e.matcherRe != nil {
		return e.matcherRe.MatchString(toolName)
	}
	return strings.EqualFold(e.matcher, toolName)
}

func (hr *HooksRunner) loadFile(filePath string, allowTopLevelEvents bool) {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxHooksConfigBytes {
		return
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return
	}
	var hooksMap map[string]json.RawMessage
	if rawHooks, ok := root["hooks"]; ok {
		_ = json.Unmarshal(rawHooks, &hooksMap)
	} else if allowTopLevelEvents {
		hooksMap = root
	}
	if len(hooksMap) == 0 {
		return
	}

	for rawKey, rawVal := range hooksMap {
		ev, ok := parseHookEventKey(rawKey)
		if !ok {
			continue
		}
		hr.parseEventHooks(ev, rawVal)
	}
}

type rawHookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type rawHookRule struct {
	Matcher string           `json:"matcher"`
	Type    string           `json:"type"`
	Command string           `json:"command"`
	Timeout int              `json:"timeout"`
	Hooks   []rawHookCommand `json:"hooks"`
}

func (hr *HooksRunner) parseEventHooks(ev HookEvent, rawVal json.RawMessage) {
	var rules []rawHookRule
	if err := json.Unmarshal(rawVal, &rules); err != nil {
		return
	}
	for _, rule := range rules {
		if len(hr.events[ev]) >= maxHooksPerEvent {
			return
		}
		matcher := strings.TrimSpace(rule.Matcher)
		if len(rule.Hooks) > 0 {
			for _, h := range rule.Hooks {
				if len(hr.events[ev]) >= maxHooksPerEvent {
					return
				}
				hr.appendHookCommand(ev, matcher, h)
			}
			continue
		}
		if strings.TrimSpace(rule.Command) != "" {
			hr.appendHookCommand(ev, matcher, rawHookCommand{
				Type:    rule.Type,
				Command: rule.Command,
				Timeout: rule.Timeout,
			})
		}
	}
}

func (hr *HooksRunner) appendHookCommand(ev HookEvent, matcher string, h rawHookCommand) {
	typ := strings.ToLower(strings.TrimSpace(h.Type))
	if typ != "" && typ != "command" {
		return
	}
	cmd := strings.TrimSpace(h.Command)
	if cmd == "" || len(cmd) > maxExecCommandLen || !utf8.ValidString(cmd) || strings.IndexByte(cmd, 0) >= 0 {
		return
	}
	timeout := defaultHookTimeout
	if h.Timeout > 0 {
		timeout = time.Duration(h.Timeout) * time.Second
		if timeout > maxHookTimeout {
			timeout = maxHookTimeout
		}
	}
	entry := hookEntry{
		matcher: matcher,
		command: cmd,
		timeout: timeout,
	}
	if matcher != "" && matcher != "*" {
		if re, err := regexp.Compile("^(?:" + matcher + ")$"); err == nil {
			entry.matcherRe = re
		}
	}
	hr.events[ev] = append(hr.events[ev], entry)
}

func parseHookEventKey(key string) (HookEvent, bool) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "pretooluse", "pre_tool_use":
		return HookPreToolUse, true
	case "posttooluse", "post_tool_use":
		return HookPostToolUse, true
	case "stop":
		return HookStop, true
	default:
		return "", false
	}
}

func sanitizeHookEnvValue(s string, maxBytes int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
