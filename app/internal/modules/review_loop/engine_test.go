package reviewloop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/drivers/agentrpc"
	gitops "agent_deck/internal/drivers/git"
)

type mockSessionClient struct {
	opts     agentrpc.LaunchOptions
	nativeID string
	events   chan agentrpc.Event
	onPrompt func(mc *mockSessionClient, opts agentrpc.PromptOptions)

	mu        sync.Mutex
	prompts   []agentrpc.PromptOptions
	replies   map[string]agentrpc.InteractionReply
	replyCh   chan string
	sendErr   error
	closed    bool
	closeOnce sync.Once
}

func newMockSessionClient(
	opts agentrpc.LaunchOptions,
	nativeID string,
	onPrompt func(mc *mockSessionClient, opts agentrpc.PromptOptions),
) *mockSessionClient {
	return &mockSessionClient{
		opts:     opts,
		nativeID: nativeID,
		events:   make(chan agentrpc.Event, 64),
		onPrompt: onPrompt,
		replies:  make(map[string]agentrpc.InteractionReply),
		replyCh:  make(chan string, 16),
	}
}

func (m *mockSessionClient) Start(_ context.Context) (string, error) {
	m.emit(agentrpc.Event{
		Kind:      agentrpc.EventSessionReady,
		SessionID: m.nativeID,
		At:        time.Now().UTC(),
	})
	return m.nativeID, nil
}

func (m *mockSessionClient) SendPrompt(_ context.Context, opts agentrpc.PromptOptions) (string, error) {
	m.mu.Lock()
	if m.sendErr != nil {
		err := m.sendErr
		m.mu.Unlock()
		return "", err
	}
	m.prompts = append(m.prompts, opts)
	turnID := fmt.Sprintf("turn-%d", len(m.prompts))
	fn := m.onPrompt
	m.mu.Unlock()

	if fn != nil {
		go fn(m, opts)
	}
	return turnID, nil
}

func (m *mockSessionClient) CancelTurn(_ context.Context) error {
	m.emit(agentrpc.Event{
		Kind:       agentrpc.EventTurnDone,
		StopReason: "cancelled",
		At:         time.Now().UTC(),
	})
	return nil
}

func (m *mockSessionClient) ReplyInteraction(_ context.Context, reqID string, reply agentrpc.InteractionReply) error {
	m.mu.Lock()
	m.replies[reqID] = reply
	m.mu.Unlock()
	select {
	case m.replyCh <- reqID:
	default:
	}
	return nil
}

func (m *mockSessionClient) Events() <-chan agentrpc.Event {
	return m.events
}

func (m *mockSessionClient) NativeSessionID() string {
	return m.nativeID
}

func (m *mockSessionClient) Env() envscan.Environment {
	return m.opts.Env
}

func (m *mockSessionClient) Harness() agentrpc.HarnessKind {
	return m.opts.Harness
}

func (m *mockSessionClient) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		close(m.events)
	})
	return nil
}

func (m *mockSessionClient) Closed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

func (m *mockSessionClient) Prompts() []agentrpc.PromptOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]agentrpc.PromptOptions, len(m.prompts))
	copy(out, m.prompts)
	return out
}

func (m *mockSessionClient) emit(ev agentrpc.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.events <- ev
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	// Place repo inside a subdirectory of t.TempDir() so sibling <repo>_worktrees stay inside t.TempDir().
	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGitCmd(t, repoDir, "init")
	runGitCmd(t, repoDir, "checkout", "-b", "main")
	runGitCmd(t, repoDir, "config", "user.name", "Test User")
	runGitCmd(t, repoDir, "config", "user.email", "test@example.com")
	runGitCmd(t, repoDir, "config", "commit.gpgsign", "false")

	writeTestFile(t, filepath.Join(repoDir, "main.go"), "package main\n\nfunc main() {}\n")
	runGitCmd(t, repoDir, "add", "main.go")
	runGitCmd(t, repoDir, "commit", "-m", "initial commit")
	return repoDir
}

func runGitCmdErr(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v in %s failed: %w\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out)), nil
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runGitCmdErr(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeTestFileErr(filePath, content string) error {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return fmt.Errorf("mkdir parent for %s: %w", filePath, err)
	}
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", filePath, err)
	}
	return nil
}

func writeTestFile(t *testing.T, filePath, content string) {
	t.Helper()
	if err := writeTestFileErr(filePath, content); err != nil {
		t.Fatal(err)
	}
}

func waitForSnapshot(t *testing.T, eng *Engine, notifyCh <-chan string, taskID string, pred func(TaskSnapshot) bool) TaskSnapshot {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()

	for {
		if snap, ok := eng.Snapshot(taskID); ok && pred(snap) {
			return snap
		}
		select {
		case <-notifyCh:
		case <-time.After(15 * time.Millisecond):
		case <-deadline.C:
			snap, _ := eng.Snapshot(taskID)
			t.Fatalf("timed out waiting for task %s condition; last status=%q round=%d unread=%v err=%q",
				taskID, snap.Task.Status, snap.Task.CurrentRound, snap.Task.UnreadAttention, snap.Task.LastError)
		}
	}
}

func TestEngineFullClosedLoop(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var (
		devTurnNum    atomic.Int32
		codexTurnNum  atomic.Int32
		devClientsMu  sync.Mutex
		devClient     *mockSessionClient
		codexClient   *mockSessionClient
		codexOptsSeen agentrpc.LaunchOptions
	)

	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		if opts.Harness == agentrpc.HarnessAGY {
			mc := newMockSessionClient(opts, "agy-session-1", func(c *mockSessionClient, p agentrpc.PromptOptions) {
				turn := devTurnNum.Add(1)
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnStarted, At: time.Now().UTC()})
				if turn == 1 {
					c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "Planning implementation. ", At: time.Now().UTC()})
					c.emit(agentrpc.Event{
						Kind: agentrpc.EventInteractionRequest,
						Interaction: &agentrpc.InteractionRequest{
							ID:    "q-1",
							Kind:  agentrpc.InteractionQuestion,
							Title: "Choose error handling mode",
							Options: []agentrpc.InteractionOption{
								{ID: "opt_strict", Label: "Strict error return (Recommended)", Kind: "choice"},
								{ID: "opt_log", Label: "Log only", Kind: "choice"},
							},
						},
						At: time.Now().UTC(),
					})
					<-c.replyCh
					if err := writeTestFileErr(filepath.Join(opts.WorkDir, "feature.go"), "package main\n\nfunc Feature() int { return 1 }\n"); err != nil {
						c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorMsg: err.Error(), At: time.Now().UTC()})
						return
					}
					if _, err := runGitCmdErr(opts.WorkDir, "add", "feature.go"); err != nil {
						c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorMsg: err.Error(), At: time.Now().UTC()})
						return
					}
					if _, err := runGitCmdErr(opts.WorkDir, "commit", "-m", "feat: add feature v1"); err != nil {
						c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorMsg: err.Error(), At: time.Now().UTC()})
						return
					}
					c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "Implemented v1.", At: time.Now().UTC()})
					c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
					return
				}
				// Round 2 fix turn
				if err := writeTestFileErr(filepath.Join(opts.WorkDir, "feature.go"), "package main\n\nfunc Feature() (int, error) { return 42, nil }\n"); err != nil {
					c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorMsg: err.Error(), At: time.Now().UTC()})
					return
				}
				if _, err := runGitCmdErr(opts.WorkDir, "add", "feature.go"); err != nil {
					c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorMsg: err.Error(), At: time.Now().UTC()})
					return
				}
				if _, err := runGitCmdErr(opts.WorkDir, "commit", "-m", "fix: address R1-1 and diff note"); err != nil {
					c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorMsg: err.Error(), At: time.Now().UTC()})
					return
				}
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "Fixed R1-1 and applied diff note.", At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
			})
			devClientsMu.Lock()
			devClient = mc
			devClientsMu.Unlock()
			return mc, nil
		}

		// Codex independent read-only review client
		mc := newMockSessionClient(opts, "codex-thread-1", func(c *mockSessionClient, p agentrpc.PromptOptions) {
			round := codexTurnNum.Add(1)
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnStarted, At: time.Now().UTC()})
			if round == 1 {
				payload := `{
					"verdict": "changes_requested",
					"summary": "Found 1 P0 and 1 P1 issue in feature.go",
					"scope_checked": ["feature.go"],
					"resolved_from_prev_round": [],
					"findings": [
						{
							"code": "R1-1",
							"prev_code": "",
							"severity": "P0",
							"category": "correctness",
							"file": "feature.go",
							"line_start": 3,
							"line_end": 3,
							"title": "Feature must return error",
							"trigger_path": "Caller invokes Feature()",
							"evidence": "func Feature() int lacks error return",
							"suggested_fix": "Return (int, error) with explicit check"
						},
						{
							"code": "R1-2",
							"prev_code": "",
							"severity": "P1",
							"category": "docs",
							"file": "feature.go",
							"line_start": 1,
							"line_end": 3,
							"title": "Optional doc comment",
							"trigger_path": "Reading exported API",
							"evidence": "Missing comment",
							"suggested_fix": "Add comment"
						}
					]
				}`
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: payload, At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
				return
			}
			// Round 2: approved & verified R1-1
			payload := `{
				"verdict": "approved",
				"summary": "R1-1 resolved cleanly; ready to merge.",
				"scope_checked": ["feature.go"],
				"resolved_from_prev_round": ["R1-1"],
				"findings": []
			}`
			c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: payload, At: time.Now().UTC()})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		})
		devClientsMu.Lock()
		codexClient = mc
		codexOptsSeen = opts
		devClientsMu.Unlock()
		return mc, nil
	})

	// 1. Create task with isolated worktree
	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:          "Add strict feature",
		ProjectRoot:    repoDir,
		UseWorktree:    true,
		AutoReviewLoop: false,
		MaxRounds:      3,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if !task.UseWorktree || task.WorktreePath == "" || task.WorktreePath == task.ProjectRoot {
		t.Fatalf("expected isolated worktree, got worktree=%q root=%q", task.WorktreePath, task.ProjectRoot)
	}
	if task.Branch == "" || task.BaseRef != "main" {
		t.Fatalf("unexpected branch=%q baseRef=%q", task.Branch, task.BaseRef)
	}

	// 2. SendToDev -> InteractionQuestion -> ReplyInteraction -> TurnDone
	if err := eng.SendToDev(ctx, task.ID, "Implement strict Feature helper", false); err != nil {
		t.Fatalf("SendToDev failed: %v", err)
	}
	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingInput && s.PendingInteraction != nil
	})
	if snap.PendingInteraction.Request.ID != "q-1" || snap.PendingInteraction.Request.Kind != agentrpc.InteractionQuestion || snap.PendingQueueCount != 1 {
		t.Fatalf("unexpected pending interaction: %+v queue=%d", snap.PendingInteraction, snap.PendingQueueCount)
	}
	if got := eng.AttentionCount(); got != 1 {
		t.Fatalf("AttentionCount = %d, want 1", got)
	}

	if err := eng.ReplyInteraction(ctx, task.ID, "q-1", agentrpc.InteractionReply{
		OptionID: "opt_strict",
		Approved: true,
	}); err != nil {
		t.Fatalf("ReplyInteraction failed: %v", err)
	}

	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview
	})
	if snap.Task.LastCheckpointRef == "" {
		t.Fatalf("expected hidden git turn checkpoint ref after dev turn")
	}

	// 3. TriggerCodexReview Round 1 -> changes_requested
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview round 1 failed: %v", err)
	}
	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusTriage && s.Task.CurrentRound == 1
	})
	devClientsMu.Lock()
	seenReadOnly := codexOptsSeen.ReadOnly
	cc := codexClient
	devClientsMu.Unlock()
	if !seenReadOnly {
		t.Fatalf("Codex review client must be launched with ReadOnly=true")
	}
	if len(snap.Findings) != 2 {
		t.Fatalf("expected 2 findings in round 1, got %d", len(snap.Findings))
	}
	if len(cc.Prompts()) != 1 || len(cc.Prompts()[0].OutputSchema) == 0 {
		t.Fatalf("expected Codex round 1 prompt to pass OutputSchema")
	}

	// 4. Triage: select R1-1, ignore R1-2, add human DiffNote containing slash command
	var f1, f2 Finding
	for _, f := range snap.Findings {
		if f.Code == "R1-1" {
			f1 = f
		} else if f.Code == "R1-2" {
			f2 = f
		}
	}
	if err := eng.ToggleFindingSelection(task.ID, f1.ID); err != nil {
		t.Fatalf("ToggleFindingSelection failed: %v", err)
	}
	if err := eng.IgnoreFinding(task.ID, f2.ID); err != nil {
		t.Fatalf("IgnoreFinding failed: %v", err)
	}
	if _, err := eng.AddDiffNote(task.ID, "feature.go", 3, 3, "Return 42 and avoid /compact slash trigger"); err != nil {
		t.Fatalf("AddDiffNote failed: %v", err)
	}

	// 5. SendSelectedFixesToDev -> AGY fixes R1-1
	if err := eng.SendSelectedFixesToDev(ctx, task.ID); err != nil {
		t.Fatalf("SendSelectedFixesToDev failed: %v", err)
	}
	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview && devTurnNum.Load() == 2
	})
	devClientsMu.Lock()
	dc := devClient
	devClientsMu.Unlock()
	devPrompts := dc.Prompts()
	if len(devPrompts) != 2 {
		t.Fatalf("expected 2 dev prompts, got %d", len(devPrompts))
	}
	fixPrompt := devPrompts[1].Text
	if !strings.Contains(fixPrompt, "R1-1") || strings.Contains(fixPrompt, "R1-2") {
		t.Fatalf("fix prompt should contain selected R1-1 and exclude ignored R1-2:\n%s", fixPrompt)
	}
	if !strings.Contains(fixPrompt, "/\u2060compact") {
		t.Fatalf("expected quoted /compact in diff note to be disarmed with U+2060:\n%s", fixPrompt)
	}

	// 6. TriggerCodexReview Round 2 -> approved
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview round 2 failed: %v", err)
	}
	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusReadyToMerge && s.Task.CurrentRound == 2
	})
	if !strings.HasPrefix(snap.Task.ApprovedFingerprint, "tree:") {
		t.Fatalf("expected tree-content ApprovedFingerprint (tree:<sha>) on approval, got %q", snap.Task.ApprovedFingerprint)
	}
	// Verify R1-1 transitioned to verified
	verifiedR1 := false
	for _, f := range snap.Findings {
		if f.Code == "R1-1" && f.Disposition == DispositionVerified {
			verifiedR1 = true
		}
	}
	if !verifiedR1 {
		t.Fatalf("expected R1-1 to be marked verified after round 2 resolved_from_prev_round")
	}
	// Verify Round 2 Codex prompt includes anti-pollution guidance
	codexPrompts := cc.Prompts()
	if len(codexPrompts) != 2 || !strings.Contains(codexPrompts[1].Text, "Anti-Pollution") {
		t.Fatalf("expected Round 2 Codex prompt to include anti-pollution policy")
	}

	// 7. SafeMergeTask -> merges branch cleanly into main
	mergeRes, err := eng.SafeMergeTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("SafeMergeTask failed: %v", err)
	}
	if !mergeRes.Merged {
		t.Fatalf("expected mergeRes.Merged=true, got %+v", mergeRes)
	}
	finalSnap, ok := eng.Snapshot(task.ID)
	if !ok || finalSnap.Task.Status != StatusMerged {
		t.Fatalf("expected final task status merged, got %q", finalSnap.Task.Status)
	}
	mergedContent, err := os.ReadFile(filepath.Join(repoDir, "feature.go"))
	if err != nil {
		t.Fatalf("expected merged feature.go in main repo: %v", err)
	}
	if !strings.Contains(string(mergedContent), "return 42, nil") {
		t.Fatalf("unexpected merged feature.go content: %s", string(mergedContent))
	}
}

func TestEngineAutoReviewLoopHardStopAtMaxRounds(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 256)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var (
		devCalls   atomic.Int32
		codexCalls atomic.Int32
	)
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		if opts.Harness == agentrpc.HarnessAGY {
			return newMockSessionClient(opts, "agy-auto-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
				n := devCalls.Add(1)
				if err := writeTestFileErr(filepath.Join(opts.WorkDir, "iter.txt"), fmt.Sprintf("attempt-%d\n", n)); err != nil {
					c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorMsg: err.Error(), At: time.Now().UTC()})
					return
				}
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: fmt.Sprintf("Dev attempt %d done.", n), At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
			}), nil
		}
		return newMockSessionClient(opts, "codex-auto-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			r := codexCalls.Add(1)
			resp := fmt.Sprintf(`{
				"verdict": "changes_requested",
				"summary": "Round %d still has a P0 defect",
				"scope_checked": ["iter.txt"],
				"resolved_from_prev_round": [],
				"findings": [{
					"code": "R%d-1",
					"prev_code": "",
					"severity": "P0",
					"category": "bug",
					"file": "iter.txt",
					"line_start": 1,
					"line_end": 1,
					"title": "Still broken in round %d",
					"trigger_path": "Always",
					"evidence": "attempt-%d",
					"suggested_fix": "Fix properly"
				}]
			}`, r, r, r, r)
			c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: resp, At: time.Now().UTC()})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:          "Auto loop cap test",
		ProjectRoot:    repoDir,
		UseWorktree:    true,
		AutoReviewLoop: true,
		MaxRounds:      3,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if err := eng.SendToDev(ctx, task.ID, "Implement iter.txt", false); err != nil {
		t.Fatalf("SendToDev failed: %v", err)
	}

	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusTriage && s.Task.CurrentRound == 3 && s.Task.UnreadAttention
	})
	// Give a brief grace window to verify no 4th round is ever launched.
	time.Sleep(80 * time.Millisecond)

	if got := codexCalls.Load(); got != 3 {
		t.Fatalf("codex review calls = %d, want hard stop at 3", got)
	}
	if got := devCalls.Load(); got != 3 {
		t.Fatalf("dev calls = %d, want 3 (initial + 2 auto-fixes)", got)
	}
	if len(snap.Rounds) != 3 {
		t.Fatalf("persisted rounds = %d, want 3", len(snap.Rounds))
	}
}

func TestEngineCompaction429AndHandoffFreshDevSession(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var (
		mu         sync.Mutex
		devOpens   []*mockSessionClient
		openOpts   []agentrpc.LaunchOptions
	)
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		mu.Lock()
		idx := len(devOpens) + 1
		openOpts = append(openOpts, opts)
		mu.Unlock()

		mc := newMockSessionClient(opts, fmt.Sprintf("agy-sess-%d", idx), func(c *mockSessionClient, p agentrpc.PromptOptions) {
			if idx == 1 {
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "Working on task before /compact error...", At: time.Now().UTC()})
				c.emit(agentrpc.Event{
					Kind:      agentrpc.EventError,
					ErrorCode: "compaction_429",
					ErrorMsg:  "429 RESOURCE_EXHAUSTED during context compaction",
					At:        time.Now().UTC(),
				})
				return
			}
			c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "Fresh session resumed cleanly.", At: time.Now().UTC()})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		})
		mu.Lock()
		devOpens = append(devOpens, mc)
		mu.Unlock()
		return mc, nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Handoff test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if err := eng.SendToDev(ctx, task.ID, "Refactor subsystem and watch /status carefully", false); err != nil {
		t.Fatalf("SendToDev failed: %v", err)
	}

	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusBlocked429 && s.Task.UnreadAttention
	})

	if err := eng.HandoffFreshDevSession(ctx, task.ID); err != nil {
		t.Fatalf("HandoffFreshDevSession failed: %v", err)
	}

	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview && s.Task.DevSessionID == "agy-sess-2"
	})

	mu.Lock()
	defer mu.Unlock()
	if len(devOpens) != 2 {
		t.Fatalf("expected 2 dev sessions (original + fresh handoff), got %d", len(devOpens))
	}
	if !devOpens[0].Closed() {
		t.Fatalf("expected locked AGY session to be closed on handoff")
	}
	if openOpts[1].ResumeSessionID != "" {
		t.Fatalf("expected fresh handoff session to have empty ResumeSessionID, got %q", openOpts[1].ResumeSessionID)
	}
	if openOpts[1].WorkDir != openOpts[0].WorkDir {
		t.Fatalf("expected fresh handoff session in same worktree %q, got %q", openOpts[0].WorkDir, openOpts[1].WorkDir)
	}
	freshPrompts := devOpens[1].Prompts()
	if len(freshPrompts) != 1 {
		t.Fatalf("expected 1 handoff prompt, got %d", len(freshPrompts))
	}
	brief := freshPrompts[0].Text
	if len(brief) > DefaultHandoffMaxBytes {
		t.Fatalf("handoff brief exceeded budget: %d > %d", len(brief), DefaultHandoffMaxBytes)
	}
	if !strings.Contains(brief, "Refactor subsystem") {
		t.Fatalf("expected handoff brief to retain original goal:\n%s", brief)
	}
	if !strings.Contains(brief, "/\u2060status") {
		t.Fatalf("expected handoff brief to disarm /status slash command:\n%s", brief)
	}
	foundHandoffTurn := false
	for _, tr := range snap.Turns {
		if tr.Kind == TurnKindHandoff {
			foundHandoffTurn = true
			break
		}
	}
	if !foundHandoffTurn {
		t.Fatalf("expected TurnKindHandoff entry in task timeline")
	}
}

func TestParseReviewOutputTiers(t *testing.T) {
	t.Parallel()

	t.Run("strict_raw_json", func(t *testing.T) {
		t.Parallel()
		raw := `{
			"verdict": "changes_requested",
			"summary": "Race condition in cache",
			"scope_checked": ["cache.go"],
			"resolved_from_prev_round": ["R1-1"],
			"findings": [{
				"code": "R2-1",
				"prev_code": "",
				"severity": "P0",
				"category": "concurrency",
				"file": "cache.go",
				"line_start": 42,
				"line_end": 55,
				"title": "Unsynchronized map write",
				"trigger_path": "Concurrent Set() calls",
				"evidence": "c.m[k] = v outside mutex",
				"suggested_fix": "Acquire c.mu.Lock()"
			}]
		}`
		round, findings, err := ParseReviewOutput(raw, 2)
		if err != nil {
			t.Fatalf("ParseReviewOutput failed: %v", err)
		}
		if round.Verdict != VerdictChangesRequested || round.RoundNo != 2 {
			t.Fatalf("unexpected round: %+v", round)
		}
		if len(round.ResolvedPrev) != 1 || round.ResolvedPrev[0] != "R1-1" {
			t.Fatalf("unexpected resolved_from_prev_round: %v", round.ResolvedPrev)
		}
		if len(findings) != 1 || findings[0].Severity != SeverityP0 || findings[0].LineStart != 42 || findings[0].LineEnd != 55 {
			t.Fatalf("unexpected findings: %+v", findings)
		}
		// Verify ReviewOutputJSONSchema itself is valid JSON.
		var schemaCheck map[string]any
		if err := json.Unmarshal(ReviewOutputJSONSchema(), &schemaCheck); err != nil {
			t.Fatalf("ReviewOutputJSONSchema invalid JSON: %v", err)
		}
	})

	t.Run("fenced_json_block", func(t *testing.T) {
		t.Parallel()
		raw := "Here is my independent review:\n```json\n{\"verdict\":\"approved\",\"summary\":\"All checks pass\",\"scope_checked\":[\"a.go\"],\"resolved_from_prev_round\":[],\"findings\":[]}\n```\nDone."
		round, findings, err := ParseReviewOutput(raw, 1)
		if err != nil {
			t.Fatalf("ParseReviewOutput fenced failed: %v", err)
		}
		if round.Verdict != VerdictApproved || len(findings) != 0 {
			t.Fatalf("unexpected fenced result: round=%+v findings=%+v", round, findings)
		}
	})

	t.Run("markdown_fallback", func(t *testing.T) {
		t.Parallel()
		raw := strings.TrimSpace(`
Review summary: two issues detected.
- [P0] internal/engine.go:108-120 Nil pointer dereference on closed client
  Trigger: Call SendToDev after CloseAll
  Evidence: handle.client dereferenced without nil guard
  Fix: Check handle != nil before SendPrompt
- [P2] internal/types.go:15 Minor redundant copy
`)
		round, findings, err := ParseReviewOutput(raw, 1)
		if err != nil {
			t.Fatalf("ParseReviewOutput markdown fallback failed: %v", err)
		}
		if round.Verdict != VerdictChangesRequested {
			t.Fatalf("expected changes_requested, got %q", round.Verdict)
		}
		if len(findings) != 2 {
			t.Fatalf("expected 2 parsed markdown findings, got %d", len(findings))
		}
		if findings[0].Severity != SeverityP0 || findings[0].File != "internal/engine.go" || findings[0].LineStart != 108 || findings[0].LineEnd != 120 {
			t.Fatalf("unexpected finding[0]: %+v", findings[0])
		}
		if findings[1].Severity != SeverityP2 || findings[1].File != "internal/types.go" || findings[1].LineStart != 15 {
			t.Fatalf("unexpected finding[1]: %+v", findings[1])
		}
	})

	t.Run("empty_fails", func(t *testing.T) {
		t.Parallel()
		if _, _, err := ParseReviewOutput("   \n\t ", 1); err == nil {
			t.Fatalf("expected error on empty review output")
		}
	})
}

func TestCrossOSAndMultiWSLPathValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := NewEngine(nil, nil)
	t.Cleanup(eng.CloseAll)

	eng.SetEnvironmentsWithRuntimes([]envscan.Environment{
		{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", IsPrimary: true, Available: true},
		{ID: "wsl:Ubuntu-22.04", Kind: envscan.KindWSL, Distro: "Ubuntu-22.04", Label: "WSL Ubuntu 22.04", Available: true},
		{ID: "wsl:Ubuntu-24.04", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL Ubuntu 24.04", Available: true},
	}, nil)

	// Cross-distro WSL UNC path must fail loudly upfront when ReviewEnv is a different WSL distro.
	if _, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Incompatible WSL distros",
		ProjectRoot: `\\wsl.localhost\Ubuntu-22.04\home\ssx\proj`,
		UseWorktree: false,
		DevEnvID:    "wsl:Ubuntu-22.04",
		ReviewEnvID: "wsl:Ubuntu-24.04",
	}); err == nil {
		t.Fatalf("expected CreateTask to reject cross-WSL-distro path mismatch")
	}

	// #17: Bare Linux path on Ubuntu-22.04 MUST be canonicalized and rejected when targeting Ubuntu-24.04.
	if _, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Cross-distro bare linux path",
		ProjectRoot: "/home/ssx/proj",
		UseWorktree: false,
		DevEnvID:    "wsl:Ubuntu-22.04",
		ReviewEnvID: "wsl:Ubuntu-24.04",
	}); err == nil {
		t.Fatalf("expected CreateTask to reject bare Linux path across different WSL distros")
	}

	// #17: Bare Linux path on Ubuntu-22.04 targeting same distro canonicalizes to \\wsl.localhost\Ubuntu-22.04\...
	wslSameTask, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Same WSL distro bare linux path",
		ProjectRoot: "/home/ssx/proj",
		UseWorktree: false,
		DevEnvID:    "wsl:Ubuntu-22.04",
		ReviewEnvID: "wsl:Ubuntu-22.04",
	})
	if err != nil {
		t.Fatalf("expected same-distro bare Linux path to succeed, got: %v", err)
	}
	if wslSameTask.ProjectRoot != `\\wsl.localhost\Ubuntu-22.04\home\ssx\proj` {
		t.Fatalf("expected canonicalized UNC ProjectRoot, got %q", wslSameTask.ProjectRoot)
	}

	// Bare Unix-only path with Windows env must fail loudly.
	if _, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Unix-only path on Windows",
		ProjectRoot: "/home/ssx/proj",
		UseWorktree: false,
		DevEnvID:    "windows",
		ReviewEnvID: "windows",
	}); err == nil {
		t.Fatalf("expected CreateTask to reject bare unix-only path on Windows")
	}

	// Shared Windows drive path succeeds across Windows + WSL distros.
	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Cross-OS shared repo",
		ProjectRoot: `D:\code\ssx\demo`,
		UseWorktree: false,
		DevEnvID:    "wsl:Ubuntu-24.04",
		ReviewEnvID: "windows",
	})
	if err != nil {
		t.Fatalf("expected shared drive path to succeed across WSL + Windows, got: %v", err)
	}
	if task.DevEnvID != "wsl:Ubuntu-24.04" || task.ReviewEnvID != "windows" {
		t.Fatalf("unexpected envs: dev=%q review=%q", task.DevEnvID, task.ReviewEnvID)
	}
}

func TestPriorityRankAndAttention(t *testing.T) {
	t.Parallel()
	ordered := []TaskStatus{
		StatusAwaitingInput,
		StatusBlocked429,
		StatusAwaitingReview,
		StatusReadyToMerge,
		StatusDeveloping,
		StatusPaused,
		StatusPlanning,
		StatusMerged,
	}
	for i := 0; i < len(ordered)-1; i++ {
		if PriorityRank(ordered[i]) <= PriorityRank(ordered[i+1]) {
			t.Fatalf("expected PriorityRank(%s) > PriorityRank(%s)", ordered[i], ordered[i+1])
		}
	}
	if PriorityRank(StatusPaused) != 25 {
		t.Fatalf("PriorityRank(StatusPaused) = %d, want 25", PriorityRank(StatusPaused))
	}
	if NeedsAttention(StatusPaused) || IsQuietWorking(StatusPaused) {
		t.Fatalf("StatusPaused should be non-attention and non-working")
	}
	if PriorityRank(StatusBlocked429) != PriorityRank(StatusError) {
		t.Fatalf("expected blocked_429 and error to share priority rank")
	}
	if PriorityRank(StatusAwaitingReview) != PriorityRank(StatusTriage) {
		t.Fatalf("expected awaiting_review and triage to share priority rank")
	}
	if !NeedsAttention(StatusAwaitingInput) || !NeedsAttention(StatusTriage) || NeedsAttention(StatusDeveloping) || NeedsAttention(StatusMerged) {
		t.Fatalf("NeedsAttention classification mismatch")
	}
	if !IsQuietWorking(StatusDeveloping) || !IsQuietWorking(StatusReviewing) || !IsQuietWorking(StatusFixing) || IsQuietWorking(StatusTriage) {
		t.Fatalf("IsQuietWorking classification mismatch")
	}
	if ClampMaxRounds(0) != 3 || ClampMaxRounds(1) != 1 || ClampMaxRounds(9) != 5 {
		t.Fatalf("ClampMaxRounds bounds mismatch")
	}
}

func TestStoreCoreDBMigrationAndRoundTrip(t *testing.T) {
	t.Parallel()
	coreDB, err := storage.OpenCoreDB(":memory:")
	if err != nil {
		t.Fatalf("OpenCoreDB(:memory:) failed: %v", err)
	}
	t.Cleanup(func() { _ = coreDB.Close() })

	eng := NewEngine(coreDB.DB(), nil)
	t.Cleanup(eng.CloseAll)

	if packs := eng.ListContextPacks(); len(packs) == 0 {
		t.Fatalf("expected built-in default ContextPack seeded")
	}
	customPack := ContextPack{
		ID:             "pack_agent_deck",
		Name:           "AgentDeck",
		ProjectPattern: "agent_deck",
		GoalPrefix:     "Follow AGENTS.md",
		ReferencePaths: "AGENTS.md\nDEC.md",
		ReviewRules:    "Read-only strict",
		Enabled:        true,
	}
	if err := eng.SaveContextPack(customPack); err != nil {
		t.Fatalf("SaveContextPack failed: %v", err)
	}
	matched := MatchContextPack(eng.ListContextPacks(), `D:\code\ssx\agent_deck`)
	if matched == nil || matched.ID != "pack_agent_deck" {
		t.Fatalf("expected specific ContextPack match, got %+v", matched)
	}

	task := Task{
		ID:               "task_persist_1",
		Title:            "Persistence check",
		ProjectRoot:      `D:\code\ssx\agent_deck`,
		UseWorktree:      true,
		MaterializeDeps:  false,
		PausedBranch:     "agent/paused-check",
		IsExistingBranch: true,
		DevEnvID:         "windows",
		ReviewEnvID:      "windows",
		Status:           StatusTriage,
		MaxRounds:        3,
		CheckpointSeq:    7,
	}
	if err := eng.store.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}
	// Re-run v2 and v3 migrations to verify PRAGMA table_info idempotency.
	if err := migrateReviewLoopV2(coreDB.DB()); err != nil {
		t.Fatalf("idempotent migrateReviewLoopV2 failed: %v", err)
	}
	if err := migrateReviewLoopV3(coreDB.DB()); err != nil {
		t.Fatalf("idempotent migrateReviewLoopV3 failed: %v", err)
	}
	reloaded, ok, err := eng.store.GetTask(task.ID)
	if err != nil || !ok {
		t.Fatalf("GetTask after v2/v3 migration failed: ok=%v err=%v", ok, err)
	}
	if reloaded.MaterializeDeps != false || reloaded.PausedBranch != "agent/paused-check" || !reloaded.IsExistingBranch || reloaded.CheckpointSeq != 7 {
		t.Fatalf("v2/v3 fields did not round-trip: %+v", reloaded)
	}
	if _, err := eng.store.AppendTurn(TurnEntry{TaskID: task.ID, Role: RoleUser, Kind: TurnKindMessage, Content: "hello"}); err != nil {
		t.Fatalf("AppendTurn failed: %v", err)
	}
	if err := eng.store.SaveRound(ReviewRound{
		ID:           "rnd_1",
		TaskID:       task.ID,
		RoundNo:      1,
		Verdict:      VerdictChangesRequested,
		Summary:      "Fix bug",
		ScopeFiles:   []string{"a.go"},
		ResolvedPrev: []string{},
	}); err != nil {
		t.Fatalf("SaveRound failed: %v", err)
	}
	if err := eng.store.SaveFindings(task.ID, 1, []Finding{{
		ID:       "fnd_1",
		Code:     "R1-1",
		Severity: SeverityP0,
		File:     "a.go",
		Title:    "Bug",
	}}); err != nil {
		t.Fatalf("SaveFindings failed: %v", err)
	}
	if _, err := eng.AddDiffNote(task.ID, "a.go", 10, 12, "Check boundary"); err != nil {
		t.Fatalf("AddDiffNote failed: %v", err)
	}

	// Verify BuildBudgetedHandoffBrief strictly obeys tight byte budget even with long turns & slash commands.
	snap, ok := eng.Snapshot(task.ID)
	if !ok || len(snap.Turns) != 1 || len(snap.Rounds) != 1 || len(snap.Findings) != 1 || len(snap.Notes) != 1 {
		t.Fatalf("unexpected persisted snapshot: ok=%v turns=%d rounds=%d findings=%d notes=%d",
			ok, len(snap.Turns), len(snap.Rounds), len(snap.Findings), len(snap.Notes))
	}
	brief := BuildBudgetedHandoffBrief(
		snap.Task,
		gitops.BaseDiffSummary{Files: []gitops.DiffFileStat{{Path: "a.go", Status: "M", Additions: 10, Deletions: 2}}},
		snap.Findings,
		snap.Turns,
		320,
	)
	if len(brief) > 320 {
		t.Fatalf("handoff brief exceeded explicit maxBytes=320: len=%d", len(brief))
	}
}

func TestEngineModelsCheckpointsSnippetDecisionAndPauseResume(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	eng := NewEngine(nil, nil)
	t.Cleanup(eng.CloseAll)

	// Default MaterializeDeps should be true when UseWorktree == true and req.MaterializeDeps == nil.
	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Wave3 Domain Test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if !task.MaterializeDeps {
		t.Fatalf("expected MaterializeDeps default true when UseWorktree is true")
	}

	// UpdateTaskModels updates model & effort cleanly.
	if err := eng.UpdateTaskModels(task.ID, "claude-sonnet-4-6", "high", "gpt-5.3-codex", "medium"); err != nil {
		t.Fatalf("UpdateTaskModels failed: %v", err)
	}
	snap, ok := eng.Snapshot(task.ID)
	if !ok {
		t.Fatalf("Snapshot missing")
	}
	if snap.Task.DevModel != "claude-sonnet-4-6" || snap.Task.DevEffort != "high" ||
		snap.Task.ReviewModel != "gpt-5.3-codex" || snap.Task.ReviewEffort != "medium" {
		t.Fatalf("unexpected models after UpdateTaskModels: %+v", snap.Task)
	}

	// RecordDecision appends a TurnKindPlan / RoleSystem entry.
	if err := eng.RecordDecision(task.ID, "Use single-flight cache for runtime probes"); err != nil {
		t.Fatalf("RecordDecision failed: %v", err)
	}

	// InjectWorkspaceSnippet attaches an unsent DiffNote with relativized path.
	absFile := filepath.Join(task.WorktreePath, "main.go")
	if err := eng.InjectWorkspaceSnippet(task.ID, absFile, 1, 3, "func main() {}"); err != nil {
		t.Fatalf("InjectWorkspaceSnippet failed: %v", err)
	}

	// ListTaskCheckpoints aggregates ordered unique checkpoint refs from rounds + LastCheckpointRef.
	_ = eng.store.SaveRound(ReviewRound{
		ID:        "rnd_c1",
		TaskID:    task.ID,
		RoundNo:   1,
		BeforeRef: task.BaseSHA,
		AfterRef:  "refs/agent_deck/checkpoints/t/r1",
		Verdict:   VerdictChangesRequested,
	})
	_ = eng.store.SaveRound(ReviewRound{
		ID:        "rnd_c2",
		TaskID:    task.ID,
		RoundNo:   2,
		BeforeRef: "refs/agent_deck/checkpoints/t/r1",
		AfterRef:  "refs/agent_deck/checkpoints/t/r2",
		Verdict:   VerdictApproved,
	})
	snap, _ = eng.Snapshot(task.ID)
	snap.Task.LastCheckpointRef = "refs/agent_deck/checkpoints/t/r3"
	_ = eng.saveTask(snap.Task)

	ckpts := eng.ListTaskCheckpoints(task.ID)
	if len(ckpts) != 3 || ckpts[0] != "refs/agent_deck/checkpoints/t/r1" || ckpts[1] != "refs/agent_deck/checkpoints/t/r2" || ckpts[2] != "refs/agent_deck/checkpoints/t/r3" {
		t.Fatalf("unexpected checkpoints: %v", ckpts)
	}

	// HandleExternalStatusEvent matches workdir and marks unread attention on waiting/done/error.
	if mid, matched := eng.HandleExternalStatusEvent(task.WorktreePath, "waiting", "approval needed"); !matched || mid != task.ID {
		t.Fatalf("expected workdir match for external event, got matched=%v id=%q", matched, mid)
	}
	snap, _ = eng.Snapshot(task.ID)
	if !snap.Task.UnreadAttention {
		t.Fatalf("expected UnreadAttention=true after external waiting event")
	}
	if len(snap.Notes) != 1 || snap.Notes[0].File != "main.go" {
		t.Fatalf("expected 1 relativized DiffNote for main.go, got %+v", snap.Notes)
	}
	foundDecision := false
	for _, tr := range snap.Turns {
		if tr.Role == RoleSystem && tr.Kind == TurnKindPlan && strings.Contains(tr.Content, "single-flight") {
			foundDecision = true
		}
	}
	if !foundDecision {
		t.Fatalf("expected RecordDecision turn in timeline")
	}

	// PauseTaskWorktree & ResumeTaskWorktree round-trip on real git repo.
	writeTestFile(t, filepath.Join(task.WorktreePath, "wip.txt"), "work in progress\n")
	pausedInfo, err := eng.PauseTaskWorktree(ctx, task.ID)
	if err != nil {
		t.Fatalf("PauseTaskWorktree failed: %v", err)
	}
	snap, _ = eng.Snapshot(task.ID)
	if snap.Task.Status != StatusPaused || snap.Task.WorktreePath != "" || snap.Task.PausedBranch == "" {
		t.Fatalf("unexpected paused state: %+v (info=%+v)", snap.Task, pausedInfo)
	}
	if err := eng.SendToDev(ctx, task.ID, "should fail while paused", false); err == nil {
		t.Fatalf("expected SendToDev to fail while task is paused")
	}

	resumed, err := eng.ResumeTaskWorktree(ctx, task.ID)
	if err != nil {
		t.Fatalf("ResumeTaskWorktree failed: %v", err)
	}
	if resumed.Status != StatusPlanning || resumed.WorktreePath == "" || resumed.PausedBranch != "" {
		t.Fatalf("unexpected resumed state: %+v", resumed)
	}
	if err := eng.DeleteTask(ctx, task.ID, true); err != nil {
		t.Fatalf("DeleteTask after resume failed: %v", err)
	}
}


// --- Regression tests for ReviewLoop domain/engine findings ---

func TestRollbackRefusedOnPausedAndMainRepo(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	eng := NewEngine(nil, nil)
	t.Cleanup(eng.CloseAll)

	// Create an isolated worktree task and capture a real checkpoint ref.
	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Pause vs Rollback guard",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	writeTestFile(t, filepath.Join(task.WorktreePath, "wt.txt"), "v1\n")
	ckpt, err := gitops.CreateTurnCheckpointWithSeq(ctx, task.WorktreePath, task.ID, 1, 1)
	if err != nil {
		t.Fatalf("CreateTurnCheckpointWithSeq failed: %v", err)
	}

	// Write an uncommitted sentinel in the main repo that must NEVER be touched by rollback.
	mainSentinel := filepath.Join(repoDir, "main_uncommitted.txt")
	writeTestFile(t, mainSentinel, "precious-main-file\n")

	// Pause the worktree so WorktreePath is cleared and Status == StatusPaused.
	if _, err := eng.PauseTaskWorktree(ctx, task.ID); err != nil {
		t.Fatalf("PauseTaskWorktree failed: %v", err)
	}

	// Rollback on paused task MUST be refused immediately and leave main repo untouched.
	if err := eng.RollbackTaskToCheckpoint(ctx, task.ID, ckpt.Ref); err == nil {
		t.Fatalf("expected RollbackTaskToCheckpoint to refuse paused task")
	}
	raw, err := os.ReadFile(mainSentinel)
	if err != nil || string(raw) != "precious-main-file\n" {
		t.Fatalf("main repo file was disturbed after refused rollback: err=%v content=%q", err, string(raw))
	}

	// Non-worktree task must also refuse rollback.
	nonWT, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Non-worktree rollback guard",
		ProjectRoot: repoDir,
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask non-worktree failed: %v", err)
	}
	if err := eng.RollbackTaskToCheckpoint(ctx, nonWT.ID, ckpt.Ref); err == nil {
		t.Fatalf("expected RollbackTaskToCheckpoint to refuse non-worktree task")
	}

	// Corrupted task where WorktreePath == ProjectRoot must also refuse rollback.
	corrupt := task
	corrupt.ID = "task_corrupt_main_wt"
	corrupt.Status = StatusAwaitingReview
	corrupt.UseWorktree = true
	corrupt.WorktreePath = repoDir
	if err := eng.saveTask(corrupt); err != nil {
		t.Fatalf("saveTask corrupt failed: %v", err)
	}
	if err := eng.RollbackTaskToCheckpoint(ctx, corrupt.ID, ckpt.Ref); err == nil {
		t.Fatalf("expected RollbackTaskToCheckpoint to refuse task whose WorktreePath equals ProjectRoot")
	}

	// Concurrent PauseTaskWorktree + RollbackTaskToCheckpoint MUST serialize via taskOpMu without racing or touching main repo.
	task2, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Concurrent pause rollback",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask task2 failed: %v", err)
	}
	writeTestFile(t, filepath.Join(task2.WorktreePath, "c.txt"), "v1\n")
	ckpt2, err := gitops.CreateTurnCheckpointWithSeq(ctx, task2.WorktreePath, task2.ID, 1, 1)
	if err != nil {
		t.Fatalf("CreateTurnCheckpointWithSeq task2 failed: %v", err)
	}
	writeTestFile(t, filepath.Join(task2.WorktreePath, "c.txt"), "v2\n")
	var (
		wg        sync.WaitGroup
		pauseErr  error
		rollErr   error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, pauseErr = eng.PauseTaskWorktree(ctx, task2.ID)
	}()
	go func() {
		defer wg.Done()
		rollErr = eng.RollbackTaskToCheckpoint(ctx, task2.ID, ckpt2.Ref)
	}()
	wg.Wait()
	if pauseErr != nil {
		t.Fatalf("expected PauseTaskWorktree to succeed under serialization, got: %v (rollErr=%v)", pauseErr, rollErr)
	}
	snap2, _ := eng.Snapshot(task2.ID)
	if snap2.Task.Status != StatusPaused || snap2.Task.WorktreePath != "" {
		t.Fatalf("expected task2 paused cleanly after serialized pause+rollback, got status=%q wt=%q", snap2.Task.Status, snap2.Task.WorktreePath)
	}
	raw, err = os.ReadFile(mainSentinel)
	if err != nil || string(raw) != "precious-main-file\n" {
		t.Fatalf("main repo file disturbed after concurrent pause+rollback: err=%v content=%q", err, string(raw))
	}
}

func TestParseReviewOutputFailClosed(t *testing.T) {
	t.Parallel()

	badCases := []struct {
		name string
		raw  string
	}{
		{"json_missing_verdict", `{"summary":"looks fine","findings":[]}`},
		{"json_empty_verdict", `{"verdict":"","summary":"looks fine","findings":[]}`},
		{"json_invalid_verdict", `{"verdict":"lgtm","summary":"looks fine","findings":[]}`},
		{"fenced_json_missing_verdict", "Review:\n```json\n{\"summary\":\"oops\",\"findings\":[]}\n```"},
		{"fenced_json_invalid_verdict", "Review:\n```json\n{\"verdict\":\"unknown\",\"findings\":[]}\n```"},
		{"plain_error_prose", "Unable to complete the review due to tool error."},
		{"plain_lgtm_without_sentinel", "LGTM, looks good to me, no issues found."},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if rd, _, err := ParseReviewOutput(tc.raw, 1); err == nil {
				t.Fatalf("expected ParseReviewOutput to fail closed for %s, got verdict=%q", tc.name, rd.Verdict)
			}
		})
	}

	goodSentinels := []struct {
		name string
		raw  string
	}{
		{"en_sentinel", "All checks verified.\nFINAL_REVIEW_STATUS: no_remaining_findings"},
		{"zh_sentinel", "复核完成，未发现阻塞缺陷。"},
	}
	for _, tc := range goodSentinels {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rd, findings, err := ParseReviewOutput(tc.raw, 1)
			if err != nil {
				t.Fatalf("expected explicit clean sentinel %s to succeed, got err=%v", tc.name, err)
			}
			if rd.Verdict != VerdictApproved || len(findings) != 0 {
				t.Fatalf("expected approved with 0 findings, got verdict=%q findings=%d", rd.Verdict, len(findings))
			}
		})
	}
}

func TestCodexReviewFailureAndInterruptNeverApproved(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var mode atomic.Int32 // 1=EventError+TurnDone, 2=interrupted TurnDone, 3=failed TurnDone
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		return newMockSessionClient(opts, "codex-fail-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			switch mode.Load() {
			case 1:
				// Emits partial text + EventError + EventTurnDone (mimicking codex_rpc failure sequence).
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: `{"verdict":"approved","summary":"partial","findings":[]}`, At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorCode: "turn_failed", ErrorMsg: "codex internal failure", At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "failed", ErrorCode: "turn_failed", ErrorMsg: "codex internal failure", At: time.Now().UTC()})
			case 2:
				// Interrupted stop with valid-looking partial JSON must NEVER be parsed or approved.
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: `{"verdict":"approved","summary":"interrupted","findings":[]}`, At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "interrupted", At: time.Now().UTC()})
			case 3:
				// StopReason=="failed" even without prior EventError must transition to StatusError.
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "Unable to complete review", At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "failed", At: time.Now().UTC()})
			}
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Codex fail-closed test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	writeTestFile(t, filepath.Join(task.WorktreePath, "a.go"), "package main\n")

	// Case 1: EventError + EventTurnDone -> StatusError, never approved, LastError preserved.
	mode.Store(1)
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview case 1 failed: %v", err)
	}
	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusError && strings.Contains(s.Task.LastError, "codex internal failure")
	})
	time.Sleep(40 * time.Millisecond)
	snap, _ = eng.Snapshot(task.ID)
	if snap.Task.Status != StatusError || snap.Task.ApprovedFingerprint != "" || len(snap.Rounds) != 0 {
		t.Fatalf("expected StatusError with 0 rounds and no approval, got status=%q fp=%q rounds=%d",
			snap.Task.Status, snap.Task.ApprovedFingerprint, len(snap.Rounds))
	}

	// Case 2: Interrupted stop -> StatusAwaitingReview, never approved, 0 rounds persisted.
	mode.Store(2)
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview case 2 failed: %v", err)
	}
	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview
	})
	if snap.Task.ApprovedFingerprint != "" || len(snap.Rounds) != 0 {
		t.Fatalf("interrupted review must not approve or persist round: fp=%q rounds=%d",
			snap.Task.ApprovedFingerprint, len(snap.Rounds))
	}

	// Case 3: Failed stop -> StatusError, never approved.
	mode.Store(3)
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview case 3 failed: %v", err)
	}
	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusError
	})
	if snap.Task.ApprovedFingerprint != "" || len(snap.Rounds) != 0 {
		t.Fatalf("failed review must not approve or persist round: fp=%q rounds=%d",
			snap.Task.ApprovedFingerprint, len(snap.Rounds))
	}
}

func TestPostStartDriftBlocksApprovalAndCommitPreservesTreeFingerprint(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	reviewStarted := make(chan struct{}, 2)
	releaseReview := make(chan struct{}, 2)
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		return newMockSessionClient(opts, "codex-drift-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnStarted, At: time.Now().UTC()})
			reviewStarted <- struct{}{}
			<-releaseReview
			c.emit(agentrpc.Event{
				Kind: agentrpc.EventTextDelta,
				Text: `{"verdict":"approved","summary":"Looks clean","scope_checked":["f.go"],"resolved_from_prev_round":[],"findings":[]}`,
				At:   time.Now().UTC(),
			})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Drift and tree fingerprint test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}

	// Uncommitted file v1 before review starts.
	fPath := filepath.Join(task.WorktreePath, "f.go")
	writeTestFile(t, fPath, "package main\n\nfunc V() int { return 1 }\n")

	// Round 1: edit file WHILE Codex is reviewing -> approval MUST be blocked (#5).
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview round 1 failed: %v", err)
	}
	<-reviewStarted
	writeTestFile(t, fPath, "package main\n\nfunc V() int { return 999 }\n")
	releaseReview <- struct{}{}

	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview && s.Task.CurrentRound == 1
	})
	if snap.Task.ApprovedFingerprint != "" {
		t.Fatalf("post-start drift must clear ApprovedFingerprint, got %q", snap.Task.ApprovedFingerprint)
	}
	if !strings.Contains(strings.ToLower(snap.Task.LastError), "changed") {
		t.Fatalf("expected drift explanation in LastError, got %q", snap.Task.LastError)
	}

	// Round 2: review uncommitted v2 without further edits -> approved with "tree:<sha>".
	// Committing the exact reviewed file preserves the tree-content fingerprint and SafeMergeTask succeeds (#12).
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview round 2 failed: %v", err)
	}
	<-reviewStarted
	releaseReview <- struct{}{}

	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusReadyToMerge && s.Task.CurrentRound == 2
	})
	if !strings.HasPrefix(snap.Task.ApprovedFingerprint, "tree:") {
		t.Fatalf("expected tree:<sha> ApprovedFingerprint, got %q", snap.Task.ApprovedFingerprint)
	}
	// Commit the exact reviewed uncommitted file; fingerprint MUST remain valid for SafeMergeTask.
	runGitCmd(t, task.WorktreePath, "add", "f.go")
	runGitCmd(t, task.WorktreePath, "commit", "-m", "commit exact reviewed file")

	mergeRes, err := eng.SafeMergeTask(ctx, task.ID)
	if err != nil || !mergeRes.Merged {
		t.Fatalf("SafeMergeTask after committing exact reviewed file failed: res=%+v err=%v", mergeRes, err)
	}
}

func TestPendingInteractionFIFOQueueAndStrictReqID(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var (
		clientMu sync.Mutex
		devMC    *mockSessionClient
	)
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		mc := newMockSessionClient(opts, "agy-queue-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnStarted, At: time.Now().UTC()})
			c.emit(agentrpc.Event{
				Kind: agentrpc.EventInteractionRequest,
				Interaction: &agentrpc.InteractionRequest{
					ID:    "req-A",
					Kind:  agentrpc.InteractionApproval,
					Title: "Approve command A",
				},
				At: time.Now().UTC(),
			})
			c.emit(agentrpc.Event{
				Kind: agentrpc.EventInteractionRequest,
				Interaction: &agentrpc.InteractionRequest{
					ID:      "req-B",
					Kind:    agentrpc.InteractionQuestion,
					Title:   "Question B",
					Options: []agentrpc.InteractionOption{{ID: "yes", Label: "Yes"}},
				},
				At: time.Now().UTC(),
			})
		})
		clientMu.Lock()
		devMC = mc
		clientMu.Unlock()
		return mc, nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Interaction queue test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if err := eng.SendToDev(ctx, task.ID, "Run A and B", false); err != nil {
		t.Fatalf("SendToDev failed: %v", err)
	}

	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingInput && s.PendingQueueCount == 2
	})
	if snap.PendingInteraction == nil || snap.PendingInteraction.Request.ID != "req-A" {
		t.Fatalf("expected head of FIFO queue to be req-A, got %+v", snap.PendingInteraction)
	}
	// #10: TriggerCodexReview MUST also be rejected while pending interactions exist.
	if err := eng.TriggerCodexReview(ctx, task.ID); err == nil {
		t.Fatalf("expected TriggerCodexReview to be rejected while interactions are pending")
	}

	// Empty or unknown reqID MUST be rejected without disturbing the queue.
	if err := eng.ReplyInteraction(ctx, task.ID, "", agentrpc.InteractionReply{Approved: true}); err == nil {
		t.Fatalf("expected error on empty reqID")
	}
	if err := eng.ReplyInteraction(ctx, task.ID, "req-UNKNOWN", agentrpc.InteractionReply{Approved: true}); err == nil {
		t.Fatalf("expected error on unknown reqID")
	}

	// Replying specifically to req-B removes ONLY req-B and keeps StatusAwaitingInput with req-A remaining!
	if err := eng.ReplyInteraction(ctx, task.ID, "req-B", agentrpc.InteractionReply{
		Answers: map[string]agentrpc.InteractionAnswer{
			"q1": {OptionID: "yes"},
		},
	}); err != nil {
		t.Fatalf("ReplyInteraction req-B failed: %v", err)
	}
	snap, _ = eng.Snapshot(task.ID)
	if snap.Task.Status != StatusAwaitingInput || snap.PendingQueueCount != 1 || snap.PendingInteraction == nil || snap.PendingInteraction.Request.ID != "req-A" {
		t.Fatalf("after replying req-B, expected StatusAwaitingInput with req-A remaining: status=%q count=%d head=%+v",
			snap.Task.Status, snap.PendingQueueCount, snap.PendingInteraction)
	}

	// Duplicate reply to req-B MUST be rejected!
	if err := eng.ReplyInteraction(ctx, task.ID, "req-B", agentrpc.InteractionReply{Approved: true}); err == nil {
		t.Fatalf("expected duplicate reply to req-B to fail")
	}

	// Reply to req-A empties queue and restores StatusDeveloping.
	if err := eng.ReplyInteraction(ctx, task.ID, "req-A", agentrpc.InteractionReply{Approved: true}); err != nil {
		t.Fatalf("ReplyInteraction req-A failed: %v", err)
	}
	snap, _ = eng.Snapshot(task.ID)
	if snap.Task.Status != StatusDeveloping || snap.PendingQueueCount != 0 || snap.PendingInteraction != nil {
		t.Fatalf("after replying req-A, expected StatusDeveloping with empty queue: status=%q count=%d",
			snap.Task.Status, snap.PendingQueueCount)
	}

	clientMu.Lock()
	mc := devMC
	clientMu.Unlock()
	mc.mu.Lock()
	_, gotA := mc.replies["req-A"]
	repB, gotB := mc.replies["req-B"]
	mc.mu.Unlock()
	if !gotA || !gotB || repB.RequestID != "req-B" {
		t.Fatalf("expected exact replies routed for req-A and req-B, gotA=%v gotB=%v repB=%+v", gotA, gotB, repB)
	}
}

func TestHealthyRateLimitIgnoredAndCodexRateLimitUsesStatusError(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var phase atomic.Int32
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		return newMockSessionClient(opts, "codex-rl-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			if phase.Load() == 1 {
				// Healthy Codex rateLimits telemetry (ErrorCode == "") MUST be ignored!
				c.emit(agentrpc.Event{Kind: agentrpc.EventRateLimit, Text: "primary=12% secondary=4%", At: time.Now().UTC()})
				c.emit(agentrpc.Event{
					Kind: agentrpc.EventTextDelta,
					Text: `{"verdict":"approved","summary":"Clean","scope_checked":["a.go"],"resolved_from_prev_round":[],"findings":[]}`,
					At:   time.Now().UTC(),
				})
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
				return
			}
			// Explicit Codex rate_limited error MUST set StatusError, NOT StatusBlocked429!
			c.emit(agentrpc.Event{Kind: agentrpc.EventRateLimit, ErrorCode: "rate_limited", ErrorMsg: "codex 429 rate limit", At: time.Now().UTC()})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "failed", ErrorCode: "rate_limited", ErrorMsg: "codex 429 rate limit", At: time.Now().UTC()})
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Rate limit handling test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	writeTestFile(t, filepath.Join(task.WorktreePath, "a.go"), "package main\n")

	phase.Store(1)
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview phase 1 failed: %v", err)
	}
	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusReadyToMerge
	})
	if snap.Task.Status != StatusReadyToMerge {
		t.Fatalf("healthy rate limit telemetry should not block approval, got %q", snap.Task.Status)
	}

	phase.Store(2)
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview phase 2 failed: %v", err)
	}
	snap = waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusError
	})
	if snap.Task.Status == StatusBlocked429 {
		t.Fatalf("Codex rate limit must NOT corrupt AGY StatusBlocked429 state")
	}
	if !strings.Contains(snap.Task.LastError, "429") {
		t.Fatalf("expected rate-limit detail in LastError, got %q", snap.Task.LastError)
	}
}

func TestAGYErrorFollowedByTurnDoneNotOverwritten(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var codexStarted atomic.Int32
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		if opts.Harness == agentrpc.HarnessCodex {
			codexStarted.Add(1)
			return newMockSessionClient(opts, "codex-unexpected", nil), nil
		}
		return newMockSessionClient(opts, "agy-err-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnStarted, At: time.Now().UTC()})
			c.emit(agentrpc.Event{Kind: agentrpc.EventError, ErrorCode: "prompt_error", ErrorMsg: "AGY auth token rejected", At: time.Now().UTC()})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "error", ErrorCode: "prompt_error", ErrorMsg: "AGY auth token rejected", At: time.Now().UTC()})
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:          "AGY error preservation test",
		ProjectRoot:    repoDir,
		UseWorktree:    true,
		AutoReviewLoop: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if err := eng.SendToDev(ctx, task.ID, "Do work", false); err != nil {
		t.Fatalf("SendToDev failed: %v", err)
	}

	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusError && strings.Contains(s.Task.LastError, "AGY auth token rejected")
	})
	time.Sleep(60 * time.Millisecond)
	snap, _ = eng.Snapshot(task.ID)
	if snap.Task.Status != StatusError {
		t.Fatalf("expected StatusError preserved after TurnDone, got %q", snap.Task.Status)
	}
	if snap.Task.LastCheckpointRef != "" {
		t.Fatalf("errored AGY turn must NOT create a checkpoint, got %q", snap.Task.LastCheckpointRef)
	}
	if codexStarted.Load() != 0 {
		t.Fatalf("errored AGY turn must NOT auto-start Codex, got %d calls", codexStarted.Load())
	}
}

func TestDevReviewMutualExclusionAndClearApprovedFingerprint(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	devStarted := make(chan struct{}, 2)
	releaseDev := make(chan struct{}, 2)
	revStarted := make(chan struct{}, 2)
	releaseRev := make(chan struct{}, 2)

	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		if opts.Harness == agentrpc.HarnessAGY {
			return newMockSessionClient(opts, "agy-mutex-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
				devStarted <- struct{}{}
				<-releaseDev
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
			}), nil
		}
		return newMockSessionClient(opts, "codex-mutex-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			revStarted <- struct{}{}
			<-releaseRev
			c.emit(agentrpc.Event{
				Kind: agentrpc.EventTextDelta,
				Text: `{"verdict":"approved","summary":"ok","scope_checked":[],"resolved_from_prev_round":[],"findings":[]}`,
				At:   time.Now().UTC(),
			})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Mutual exclusion test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	writeTestFile(t, filepath.Join(task.WorktreePath, "m.go"), "package main\n")

	// 1. While Dev is in-flight, TriggerCodexReview MUST be rejected (#10).
	if err := eng.SendToDev(ctx, task.ID, "working", false); err != nil {
		t.Fatalf("SendToDev failed: %v", err)
	}
	<-devStarted
	if err := eng.TriggerCodexReview(ctx, task.ID); err == nil {
		t.Fatalf("expected TriggerCodexReview to be rejected while dev turn is in progress")
	}
	releaseDev <- struct{}{}
	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview
	})

	// 2. While Review is in-flight, SendToDev, SendSelectedFixesToDev, and duplicate TriggerCodexReview MUST be rejected (#10).
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview failed: %v", err)
	}
	<-revStarted
	if err := eng.SendToDev(ctx, task.ID, "conflict", false); err == nil {
		t.Fatalf("expected SendToDev to be rejected while Codex review is in progress")
	}
	if err := eng.SendSelectedFixesToDev(ctx, task.ID); err == nil {
		t.Fatalf("expected SendSelectedFixesToDev to be rejected while Codex review is in progress")
	}
	if err := eng.TriggerCodexReview(ctx, task.ID); err == nil {
		t.Fatalf("expected concurrent TriggerCodexReview to be rejected")
	}
	releaseRev <- struct{}{}
	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusReadyToMerge
	})
	if snap.Task.ApprovedFingerprint == "" {
		t.Fatalf("expected ApprovedFingerprint set after approval")
	}

	// 3. Starting a re-review MUST immediately clear & persist ApprovedFingerprint (#11).
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("re-review TriggerCodexReview failed: %v", err)
	}
	<-revStarted
	snapDuring, _ := eng.Snapshot(task.ID)
	if snapDuring.Task.ApprovedFingerprint != "" {
		t.Fatalf("expected ApprovedFingerprint cleared immediately when re-review starts, got %q", snapDuring.Task.ApprovedFingerprint)
	}
	releaseRev <- struct{}{}
	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusReadyToMerge && s.Task.CurrentRound == 2
	})

	// 4. Starting SendToDev MUST also immediately clear & persist ApprovedFingerprint (#11).
	if err := eng.SendToDev(ctx, task.ID, "follow-up tweak", false); err != nil {
		t.Fatalf("SendToDev after approval failed: %v", err)
	}
	<-devStarted
	snapDev, _ := eng.Snapshot(task.ID)
	if snapDev.Task.ApprovedFingerprint != "" {
		t.Fatalf("expected ApprovedFingerprint cleared immediately when SendToDev starts, got %q", snapDev.Task.ApprovedFingerprint)
	}
	releaseDev <- struct{}{}
	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview
	})
}

func TestMonotonicCheckpointSeqPreventsOverwrite(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var devTurn atomic.Int32
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		return newMockSessionClient(opts, "agy-ckpt-seq", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			n := devTurn.Add(1)
			_ = writeTestFileErr(filepath.Join(opts.WorkDir, "step.txt"), fmt.Sprintf("step-%d\n", n))
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Monotonic checkpoint seq test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}

	// Run 3 dev turns in round 0 without advancing CurrentRound — each MUST get a unique monotonic ref!
	var refs []string
	for i := 1; i <= 3; i++ {
		if err := eng.SendToDev(ctx, task.ID, fmt.Sprintf("step %d", i), false); err != nil {
			t.Fatalf("SendToDev %d failed: %v", i, err)
		}
		snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
			return s.Task.Status == StatusAwaitingReview && s.Task.CheckpointSeq == i
		})
		refs = append(refs, snap.Task.LastCheckpointRef)
	}
	if refs[0] == refs[1] || refs[1] == refs[2] || refs[0] == refs[2] {
		t.Fatalf("expected 3 distinct monotonic checkpoint refs, got %v", refs)
	}
	ckpts := eng.ListTaskCheckpoints(task.ID)
	if len(ckpts) != 3 {
		t.Fatalf("expected 3 distinct checkpoints in ListTaskCheckpoints, got %v", ckpts)
	}
}

func TestTriggerReviewFailClosedOnCheckpointAndDiffError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	eng := NewEngine(nil, nil)
	t.Cleanup(eng.CloseAll)

	var codexCalled atomic.Int32
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		codexCalled.Add(1)
		return newMockSessionClient(opts, "codex-never", nil), nil
	})

	// Case A: Non-git directory -> checkpoint fails -> MUST abort without invoking Codex (#14).
	nonGitDir := t.TempDir()
	taskA, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Non-git review abort",
		ProjectRoot: nonGitDir,
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask non-git failed: %v", err)
	}
	if err := eng.TriggerCodexReview(ctx, taskA.ID); err == nil {
		t.Fatalf("expected TriggerCodexReview to abort on checkpoint failure")
	}
	snapA, _ := eng.Snapshot(taskA.ID)
	if snapA.Task.Status != StatusError || snapA.Task.LastError == "" {
		t.Fatalf("expected StatusError with LastError after checkpoint abort, got status=%q err=%q", snapA.Task.Status, snapA.Task.LastError)
	}
	if codexCalled.Load() != 0 {
		t.Fatalf("Codex must NOT be invoked when checkpoint fails")
	}

	// Case B: Valid git repo with broken BaseRef/BaseSHA -> DiffAgainstBase fails -> MUST abort without invoking Codex (#14).
	repoDir := initTestGitRepo(t)
	taskB, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Broken base diff abort",
		ProjectRoot: repoDir,
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask git failed: %v", err)
	}
	taskB.BaseSHA = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	taskB.BaseRef = "nonexistent-branch-xyz"
	if err := eng.saveTask(taskB); err != nil {
		t.Fatalf("saveTask failed: %v", err)
	}
	if err := eng.TriggerCodexReview(ctx, taskB.ID); err == nil {
		t.Fatalf("expected TriggerCodexReview to abort on diff failure")
	}
	snapB, _ := eng.Snapshot(taskB.ID)
	if snapB.Task.Status != StatusError || snapB.Task.LastError == "" {
		t.Fatalf("expected StatusError with LastError after diff abort, got status=%q err=%q", snapB.Task.Status, snapB.Task.LastError)
	}
	if codexCalled.Load() != 0 {
		t.Fatalf("Codex must NOT be invoked when diff fails")
	}
}

func TestNonIsolatedModePinsImmutableBaseSHA(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	eng := NewEngine(nil, nil)
	t.Cleanup(eng.CloseAll)

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Non-isolated pinned BaseSHA",
		ProjectRoot: repoDir,
		UseWorktree: false,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if task.BaseSHA == "" {
		t.Fatalf("expected BaseSHA captured at creation time in non-isolated mode")
	}

	// Make a commit directly on the current branch ("main").
	writeTestFile(t, filepath.Join(repoDir, "committed_on_main.go"), "package main\n\nfunc DirectCommit() int { return 7 }\n")
	runGitCmd(t, repoDir, "add", "committed_on_main.go")
	runGitCmd(t, repoDir, "commit", "-m", "commit directly on current branch")

	// LoadTaskDiff MUST still include committed_on_main.go because BaseSHA is pinned (#15)!
	diff, err := eng.LoadTaskDiff(ctx, task.ID, "", "")
	if err != nil {
		t.Fatalf("LoadTaskDiff failed: %v", err)
	}
	found := false
	for _, f := range diff.Files {
		if f.Path == "committed_on_main.go" {
			found = true
			break
		}
	}
	if !found || !strings.Contains(diff.Patch, "DirectCommit") {
		t.Fatalf("expected non-isolated diff against pinned BaseSHA %s to include direct commit, got files=%+v", task.BaseSHA, diff.Files)
	}
}

func TestSubprocessCrashAndDeadClientRecovery(t *testing.T) {
	t.Parallel()
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(nil, func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	var (
		mu      sync.Mutex
		clients []*mockSessionClient
	)
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		mu.Lock()
		idx := len(clients) + 1
		mu.Unlock()
		mc := newMockSessionClient(opts, fmt.Sprintf("codex-crash-%d", idx), func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			if idx == 1 {
				c.emit(agentrpc.Event{
					Kind:      agentrpc.EventError,
					ErrorCode: "process_exited",
					ErrorMsg:  "codex subprocess crashed with exit code 137",
					At:        time.Now().UTC(),
				})
				return
			}
			c.emit(agentrpc.Event{
				Kind: agentrpc.EventTextDelta,
				Text: `{"verdict":"approved","summary":"Recovered cleanly","scope_checked":["a.go"],"resolved_from_prev_round":[],"findings":[]}`,
				At:   time.Now().UTC(),
			})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		})
		mu.Lock()
		clients = append(clients, mc)
		mu.Unlock()
		return mc, nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "Subprocess crash recovery test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	writeTestFile(t, filepath.Join(task.WorktreePath, "a.go"), "package main\n")

	// First review crashes with process_exited -> must close/remove dead client, clear inFlightReview, set StatusError.
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview #1 failed: %v", err)
	}
	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusError && strings.Contains(s.Task.LastError, "137")
	})
	mu.Lock()
	c1 := clients[0]
	mu.Unlock()
	if !c1.Closed() {
		t.Fatalf("expected crashed subprocess client to be closed and removed")
	}

	// Retry MUST spawn a fresh client and succeed cleanly (#25)!
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("retry TriggerCodexReview #2 failed: %v", err)
	}
	snap := waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusReadyToMerge
	})
	mu.Lock()
	totalClients := len(clients)
	mu.Unlock()
	if totalClients != 2 || snap.Task.Status != StatusReadyToMerge {
		t.Fatalf("expected fresh 2nd client and StatusReadyToMerge, got clients=%d status=%q", totalClients, snap.Task.Status)
	}

	// Also test dead client error on SendPrompt: closes dead client and allows next retry.
	mu.Lock()
	c2 := clients[1]
	mu.Unlock()
	c2.mu.Lock()
	c2.sendErr = fmt.Errorf("write stdin: broken pipe")
	c2.mu.Unlock()
	if err := eng.TriggerCodexReview(ctx, task.ID); err == nil {
		t.Fatalf("expected SendPrompt broken pipe error")
	}
	if !c2.Closed() {
		t.Fatalf("expected dead client on SendPrompt failure to be closed")
	}
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("retry after dead SendPrompt client should spawn fresh client, got: %v", err)
	}
	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusReadyToMerge && s.Task.CurrentRound == 2
	})
}

func TestStartupReconcilesStalePersistedRunStates(t *testing.T) {
	t.Parallel()
	coreDB, err := storage.OpenCoreDB(":memory:")
	if err != nil {
		t.Fatalf("OpenCoreDB(:memory:) failed: %v", err)
	}
	t.Cleanup(func() { _ = coreDB.Close() })

	// Seed a store directly with stale in-flight statuses simulating an abrupt app crash.
	seedStore, err := NewStore(coreDB.DB())
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	seeds := []Task{
		{ID: "t_dev", Title: "Dev", ProjectRoot: `D:\p`, DevEnvID: "windows", ReviewEnvID: "windows", Status: StatusDeveloping},
		{ID: "t_fix", Title: "Fix", ProjectRoot: `D:\p`, DevEnvID: "windows", ReviewEnvID: "windows", Status: StatusFixing},
		{ID: "t_inp", Title: "Inp", ProjectRoot: `D:\p`, DevEnvID: "windows", ReviewEnvID: "windows", Status: StatusAwaitingInput},
		{ID: "t_rev", Title: "Rev", ProjectRoot: `D:\p`, DevEnvID: "windows", ReviewEnvID: "windows", Status: StatusReviewing},
		{ID: "t_tri", Title: "Tri", ProjectRoot: `D:\p`, DevEnvID: "windows", ReviewEnvID: "windows", Status: StatusTriage},
	}
	for _, s := range seeds {
		if err := seedStore.SaveTask(s); err != nil {
			t.Fatalf("seed SaveTask %s failed: %v", s.ID, err)
		}
	}

	// Creating NewEngine MUST reconcile stale states and record recovery turns (#26).
	eng := NewEngine(coreDB.DB(), nil)
	t.Cleanup(eng.CloseAll)

	wantStatus := map[string]TaskStatus{
		"t_dev": StatusPlanning,
		"t_fix": StatusPlanning,
		"t_inp": StatusPlanning,
		"t_rev": StatusAwaitingReview,
		"t_tri": StatusTriage,
	}
	for id, want := range wantStatus {
		snap, ok := eng.Snapshot(id)
		if !ok {
			t.Fatalf("task %s missing after restart", id)
		}
		if snap.Task.Status != want {
			t.Fatalf("task %s status = %q, want %q", id, snap.Task.Status, want)
		}
		if id != "t_tri" && len(snap.Turns) == 0 {
			t.Fatalf("expected system recovery turn note for reconciled task %s", id)
		}
		if id == "t_tri" && len(snap.Turns) != 0 {
			t.Fatalf("non-transient task %s should not receive recovery turn", id)
		}
	}
}

func TestRAMSummaryCacheAndSplitRevisions(t *testing.T) {
	t.Parallel()
	coreDB, err := storage.OpenCoreDB(filepath.Join(t.TempDir(), "core.db"))
	if err != nil {
		t.Fatalf("OpenCoreDB failed: %v", err)
	}
	t.Cleanup(func() { _ = coreDB.Close() })
	repoDir := initTestGitRepo(t)
	ctx := context.Background()

	notifyCh := make(chan string, 128)
	eng := NewEngine(coreDB.DB(), func(taskID string) {
		select {
		case notifyCh <- taskID:
		default:
		}
	})
	t.Cleanup(eng.CloseAll)

	streamSent := make(chan struct{}, 1)
	releaseDev := make(chan struct{}, 1)
	eng.SetSessionFactory(func(opts agentrpc.LaunchOptions) (agentrpc.SessionClient, error) {
		if opts.Harness == agentrpc.HarnessAGY {
			return newMockSessionClient(opts, "agy-stream-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
				c.emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "chunk-1 ", At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventThinkingDelta, Text: "thought-1", At: time.Now().UTC()})
				c.emit(agentrpc.Event{Kind: agentrpc.EventToolStart, ToolName: "read_file", ToolStatus: "running", At: time.Now().UTC()})
				streamSent <- struct{}{}
				<-releaseDev
				c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
			}), nil
		}
		return newMockSessionClient(opts, "codex-counts-1", func(c *mockSessionClient, _ agentrpc.PromptOptions) {
			c.emit(agentrpc.Event{
				Kind: agentrpc.EventTextDelta,
				Text: `{"verdict":"changes_requested","summary":"3 findings","scope_checked":["main.go"],"resolved_from_prev_round":[],"findings":[` +
					`{"code":"R1-1","prev_code":"","severity":"P0","category":"bug","file":"main.go","line_start":1,"line_end":1,"title":"p0","trigger_path":"","evidence":"","suggested_fix":""},` +
					`{"code":"R1-2","prev_code":"","severity":"P1","category":"bug","file":"main.go","line_start":1,"line_end":1,"title":"p1","trigger_path":"","evidence":"","suggested_fix":""},` +
					`{"code":"R1-3","prev_code":"","severity":"P2","category":"perf","file":"main.go","line_start":1,"line_end":1,"title":"p2","trigger_path":"","evidence":"","suggested_fix":""}` +
					`]}`,
				At: time.Now().UTC(),
			})
			c.emit(agentrpc.Event{Kind: agentrpc.EventTurnDone, StopReason: "end_turn", At: time.Now().UTC()})
		}), nil
	})

	task, err := eng.CreateTask(ctx, CreateTaskRequest{
		Title:       "RAM cache & split rev test",
		ProjectRoot: repoDir,
		UseWorktree: true,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if err := eng.SendToDev(ctx, task.ID, "Stream chunks", false); err != nil {
		t.Fatalf("SendToDev failed: %v", err)
	}
	<-streamSent

	// Wait until all 3 live deltas are observed in LiveState AND LiveRevision reflects them.
	deadline := time.Now().Add(5 * time.Second)
	for {
		txt, thk, tool := eng.LiveState(task.ID)
		if txt == "chunk-1 " && thk == "thought-1" && strings.Contains(tool, "read_file") && eng.LiveRevision() >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for LiveState: txt=%q thk=%q tool=%q liveRev=%d", txt, thk, tool, eng.LiveRevision())
		}
		time.Sleep(5 * time.Millisecond)
	}
	structBefore := eng.StructRevision()
	liveBefore := eng.LiveRevision()

	// Emit one more pure text delta and verify LiveRevision bumps while StructRevision stays constant!
	eng.mu.RLock()
	h := eng.devClients[task.ID]
	eng.mu.RUnlock()
	h.client.(*mockSessionClient).emit(agentrpc.Event{Kind: agentrpc.EventTextDelta, Text: "chunk-2", At: time.Now().UTC()})
	deadline = time.Now().Add(5 * time.Second)
	for {
		txt, _, _ := eng.LiveState(task.ID)
		if txt == "chunk-1 chunk-2" && eng.LiveRevision() > liveBefore {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("LiveRevision did not bump on streaming delta: txt=%q liveBefore=%d liveNow=%d", txt, liveBefore, eng.LiveRevision())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if eng.StructRevision() != structBefore {
		t.Fatalf("StructRevision must NOT bump on streaming deltas: before=%d after=%d", structBefore, eng.StructRevision())
	}

	releaseDev <- struct{}{}
	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusAwaitingReview
	})

	// Trigger Codex review producing 1 P0, 1 P1, 1 P2 finding and verify RAM SummaryCounts.
	if err := eng.TriggerCodexReview(ctx, task.ID); err != nil {
		t.Fatalf("TriggerCodexReview failed: %v", err)
	}
	waitForSnapshot(t, eng, notifyCh, task.ID, func(s TaskSnapshot) bool {
		return s.Task.Status == StatusTriage && s.Task.CurrentRound == 1
	})
	p0, p1, p2 := eng.SummaryCounts(task.ID)
	if p0 != 1 || p1 != 1 || p2 != 1 {
		t.Fatalf("SummaryCounts = (%d,%d,%d), want (1,1,1)", p0, p1, p2)
	}

	// Close underlying SQLite DB completely: RAM read methods MUST still succeed with ZERO SQLite queries (#32)!
	_ = coreDB.Close()
	tasks := eng.Tasks()
	if len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("Tasks() must serve from RAM without SQLite, got %+v", tasks)
	}
	if got := eng.AttentionCount(); got != 1 {
		t.Fatalf("AttentionCount() must serve from RAM without SQLite, got %d", got)
	}
	p0, p1, p2 = eng.SummaryCounts(task.ID)
	if p0 != 1 || p1 != 1 || p2 != 1 {
		t.Fatalf("SummaryCounts() after DB close = (%d,%d,%d), want (1,1,1)", p0, p1, p2)
	}
}
