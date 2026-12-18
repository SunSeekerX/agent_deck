package assistant

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/ir"
)

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestPlanBrokerApproveRejectCancelAndConcurrent(t *testing.T) {
	t.Parallel()

	broker := NewPlanBroker()

	// 1. Approve flow
	t.Run("approve", func(t *testing.T) {
		t.Parallel()
		b := NewPlanBroker()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		type waitRes struct {
			dec PlanDecision
			err error
		}
		done := make(chan waitRes, 1)
		go func() {
			dec, err := b.Wait(ctx, "thread_1", "step_1", "Refactor parser", "## Steps\n1. Add parser")
			done <- waitRes{dec: dec, err: err}
		}()

		waitUntil(t, 2*time.Second, func() bool {
			return b.HasPending("thread_1", "step_1")
		}, "plan waiter registration")

		stepID, title, md, ok := b.PendingForThread("thread_1")
		if !ok || stepID != "step_1" || title != "Refactor parser" || !strings.Contains(md, "Add parser") {
			t.Fatalf("unexpected PendingForThread: ok=%v step=%q title=%q md=%q", ok, stepID, title, md)
		}

		if !b.Resolve("thread_1", "step_1", PlanDecision{Approved: true, Feedback: "Looks good"}) {
			t.Fatalf("expected Resolve to return true")
		}
		res := <-done
		if res.err != nil {
			t.Fatalf("Wait error: %v", res.err)
		}
		if !res.dec.Approved || res.dec.Feedback != "Looks good" {
			t.Fatalf("unexpected decision: %+v", res.dec)
		}
		if b.PendingCount() != 0 {
			t.Fatalf("expected 0 pending after resolve, got %d", b.PendingCount())
		}
		msg := FormatPlanDecisionResult(title, res.dec)
		if !strings.Contains(msg, "approved") || !strings.Contains(msg, "Looks good") {
			t.Fatalf("unexpected formatted plan decision: %q", msg)
		}
	})

	// 2. Reject with feedback flow
	t.Run("reject_with_feedback", func(t *testing.T) {
		t.Parallel()
		b := NewPlanBroker()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		done := make(chan PlanDecision, 1)
		go func() {
			dec, err := b.Wait(ctx, "thread_2", "step_2", "API redesign", "## Draft")
			if err != nil {
				t.Errorf("unexpected Wait err: %v", err)
			}
			done <- dec
		}()

		waitUntil(t, 2*time.Second, func() bool {
			return b.HasPending("thread_2", "step_2")
		}, "reject waiter registration")

		if !b.Resolve("thread_2", "step_2", PlanDecision{Approved: false, Feedback: "Please add rollback strategy"}) {
			t.Fatalf("expected Resolve to succeed")
		}
		dec := <-done
		if dec.Approved || dec.Feedback != "Please add rollback strategy" {
			t.Fatalf("unexpected reject decision: %+v", dec)
		}
		msg := FormatPlanDecisionResult("API redesign", dec)
		if !strings.Contains(msg, "not approved") || !strings.Contains(msg, "rollback strategy") {
			t.Fatalf("unexpected reject message: %q", msg)
		}
	})

	// 3. Context cancellation unblocks cleanly
	t.Run("ctx_cancel", func(t *testing.T) {
		t.Parallel()
		b := NewPlanBroker()
		ctx, cancel := context.WithCancel(context.Background())

		errCh := make(chan error, 1)
		go func() {
			_, err := b.Wait(ctx, "thread_3", "step_3", "Cancelable", "## Draft")
			errCh <- err
		}()

		waitUntil(t, 2*time.Second, func() bool {
			return b.HasPending("thread_3", "step_3")
		}, "cancel waiter registration")

		cancel()
		err := <-errCh
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if b.PendingCount() != 0 {
			t.Fatalf("expected pending map cleaned on cancel, got %d", b.PendingCount())
		}
		if b.Resolve("thread_3", "step_3", PlanDecision{Approved: true}) {
			t.Fatalf("expected Resolve to return false after cancel")
		}
	})

	// 4. Concurrent multi-thread resolve safety + tool defs
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		tid := "thread_conc_" + string(rune('a'+i))
		sid := "step_conc_" + string(rune('a'+i))
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			go func() {
				for !broker.HasPending(tid, sid) {
					time.Sleep(time.Millisecond)
				}
				broker.Resolve(tid, sid, PlanDecision{Approved: true})
			}()
			dec, err := broker.Wait(ctx, tid, sid, "Plan", "# MD")
			if err != nil || !dec.Approved {
				t.Errorf("concurrent wait failed: dec=%+v err=%v", dec, err)
			}
		}()
	}
	wg.Wait()

	defs := PlanToolDefs()
	if len(defs) != 2 || defs[0].Name != "enter_plan_mode" || defs[1].Name != "exit_plan_mode" {
		t.Fatalf("unexpected PlanToolDefs: %+v", defs)
	}
	title, md, err := ParseExitPlanArgs(map[string]any{"title": "Plan X", "plan": "# Plan X\n- Step 1"})
	if err != nil || title != "Plan X" || !strings.Contains(md, "Step 1") {
		t.Fatalf("ParseExitPlanArgs failed: title=%q md=%q err=%v", title, md, err)
	}
	if _, _, err := ParseExitPlanArgs(map[string]any{"title": "Only title"}); err == nil {
		t.Fatalf("expected error for missing plan content")
	}
}

func TestTodoParseAndFormat(t *testing.T) {
	t.Parallel()

	items, err := ParseTodoWriteArgs(map[string]any{
		"todos": []any{
			map[string]any{"id": "a1", "content": "Inspect codebase", "status": "completed"},
			map[string]any{"content": "Implement PlanBroker", "status": "in_progress"},
			map[string]any{"content": "Run race tests", "status": "pending"},
		},
	})
	if err != nil {
		t.Fatalf("ParseTodoWriteArgs failed: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	if items[0].ID != "a1" || items[0].Status != TodoCompleted {
		t.Fatalf("unexpected item 0: %+v", items[0])
	}
	if items[1].ID == "" || items[1].Status != TodoInProgress {
		t.Fatalf("unexpected item 1: %+v", items[1])
	}
	if items[2].ID == "" || items[2].ID == items[1].ID || items[2].Status != TodoPending {
		t.Fatalf("unexpected item 2: %+v", items[2])
	}

	summary := FormatTodoSummary(items)
	for _, want := range []string{"1/3 completed", "1 in progress", "1 pending", "[x] Inspect codebase", "[~] Implement PlanBroker", "[ ] Run race tests"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}

	// Empty checklist clears cleanly
	emptyItems, err := ParseTodoWriteArgs(map[string]any{"todos": []any{}})
	if err != nil || len(emptyItems) != 0 {
		t.Fatalf("expected empty list, got %v err=%v", emptyItems, err)
	}
	if got := FormatTodoSummary(nil); !strings.Contains(got, "empty") {
		t.Fatalf("unexpected empty summary: %q", got)
	}

	// Error cases
	if _, err := ParseTodoWriteArgs(map[string]any{}); err == nil {
		t.Fatalf("expected error for missing todos")
	}
	if _, err := ParseTodoWriteArgs(map[string]any{
		"todos": []any{map[string]any{"content": "Bad status", "status": "unknown"}},
	}); err == nil {
		t.Fatalf("expected error for invalid todo status")
	}
	if _, err := ParseTodoWriteArgs(map[string]any{
		"todos": []any{
			map[string]any{"id": "dup", "content": "One", "status": "pending"},
			map[string]any{"id": "dup", "content": "Two", "status": "pending"},
		},
	}); err == nil {
		t.Fatalf("expected error for duplicate todo id")
	}

	def := TodoToolDef()
	if def.Name != "todo_write" || def.Kind != "function" {
		t.Fatalf("unexpected TodoToolDef: %+v", def)
	}
}

func TestQuestionBrokerSingleMultiSelectAndCancel(t *testing.T) {
	t.Parallel()

	t.Run("single_select", func(t *testing.T) {
		t.Parallel()
		b := NewQuestionBroker()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		q, err := ParseAskUserQuestionArgs(map[string]any{
			"question":          "Which storage engine should we use?",
			"options":           []any{"SQLite", "DuckDB", "Pebble"},
			"multi_select":      false,
			"recommended_index": 0,
		})
		if err != nil {
			t.Fatalf("ParseAskUserQuestionArgs failed: %v", err)
		}
		if q.RecommendedIndex != 0 {
			t.Fatalf("expected RecommendedIndex=0, got %d", q.RecommendedIndex)
		}

		resCh := make(chan UserQuestion, 1)
		go func() {
			got, werr := b.Wait(ctx, "th_q1", "st_q1", q)
			if werr != nil {
				t.Errorf("Wait error: %v", werr)
			}
			resCh <- got
		}()

		waitUntil(t, 2*time.Second, func() bool {
			return b.HasPending("th_q1", "st_q1")
		}, "single select question pending")

		// Single-select enforces at most 1 selected option.
		if !b.Answer("th_q1", "st_q1", "", []string{"SQLite", "DuckDB"}) {
			t.Fatalf("expected Answer to return true")
		}
		got := <-resCh
		if !got.Answered || len(got.Selected) != 1 || got.Selected[0] != "SQLite" || got.Answer != "SQLite" {
			t.Fatalf("unexpected single-select result: %+v", got)
		}
	})

	t.Run("multi_select_and_custom_text", func(t *testing.T) {
		t.Parallel()
		b := NewQuestionBroker()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		q := UserQuestion{
			ID:               "q_multi",
			Question:         "Which targets should be built?",
			Options:          []string{"Windows", "macOS", "Linux"},
			MultiSelect:      true,
			RecommendedIndex: -1,
		}

		resCh := make(chan UserQuestion, 1)
		go func() {
			got, werr := b.Wait(ctx, "th_q2", "st_q2", q)
			if werr != nil {
				t.Errorf("Wait error: %v", werr)
			}
			resCh <- got
		}()

		waitUntil(t, 2*time.Second, func() bool {
			return b.HasPending("th_q2", "st_q2")
		}, "multi select question pending")

		if !b.Answer("th_q2", "st_q2", "Prioritize Windows first", []string{"Windows", "Linux"}) {
			t.Fatalf("expected Answer to return true")
		}
		got := <-resCh
		if !got.Answered || len(got.Selected) != 2 || got.Answer != "Prioritize Windows first" {
			t.Fatalf("unexpected multi-select result: %+v", got)
		}
		formatted := FormatUserQuestionResult(got)
		if !strings.Contains(formatted, "Windows, Linux") || !strings.Contains(formatted, "Prioritize Windows first") {
			t.Fatalf("unexpected formatted question result: %q", formatted)
		}
	})

	t.Run("ctx_cancel", func(t *testing.T) {
		t.Parallel()
		b := NewQuestionBroker()
		ctx, cancel := context.WithCancel(context.Background())

		errCh := make(chan error, 1)
		go func() {
			_, err := b.Wait(ctx, "th_q3", "st_q3", UserQuestion{Question: "Proceed?"})
			errCh <- err
		}()

		waitUntil(t, 2*time.Second, func() bool {
			return b.HasPending("th_q3", "st_q3")
		}, "cancelable question pending")

		cancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if b.PendingCount() != 0 {
			t.Fatalf("expected 0 pending questions after cancel, got %d", b.PendingCount())
		}
	})

	def := AskUserToolDef()
	if def.Name != "ask_user_question" || def.Kind != "function" {
		t.Fatalf("unexpected AskUserToolDef: %+v", def)
	}
}

func TestTeamBoardDAGCASAndWriteScopes(t *testing.T) {
	t.Parallel()

	board := NewTeamBoard()

	// 1. Create root task with write scopes
	t1, warn1, err := board.CreateTask("Implement core broker", "Add PlanBroker and QuestionBroker", nil, []string{"app/internal/modules/assistant/harness_plan_todo.go"})
	if err != nil {
		t.Fatalf("CreateTask t1 failed: %v", err)
	}
	if len(warn1) != 0 || t1.Revision != 1 || t1.Status != TeamTaskPending {
		t.Fatalf("unexpected t1: %+v warns=%v", t1, warn1)
	}

	// 2. Overlapping write scope against active non-done task emits warning
	t2, warn2, err := board.CreateTask("Wire assistant UI", "Connect brokers to UI", []string{t1.ID}, []string{"app/internal/modules/assistant/**"})
	if err != nil {
		t.Fatalf("CreateTask t2 failed: %v", err)
	}
	if len(warn2) == 0 {
		t.Fatalf("expected write_scopes overlap warning against active task %s", t1.ID)
	}

	// Non-overlapping scope emits zero warnings
	_, warn3, err := board.CreateTask("Update website docs", "Document plan mode", nil, []string{"website/src/App.tsx"})
	if err != nil {
		t.Fatalf("CreateTask t3 failed: %v", err)
	}
	if len(warn3) != 0 {
		t.Fatalf("expected 0 overlap warnings for disjoint scope, got %v", warn3)
	}

	// 3. DAG enforcement: t2 cannot move to in_progress or done while t1 is not done
	if _, err := board.UpdateTask(t2.ID, t2.Revision, TeamTaskInProgress, "ui_engineer", ""); err == nil || !strings.Contains(err.Error(), "TEAM_TASK_BLOCKED") {
		t.Fatalf("expected TEAM_TASK_BLOCKED error moving t2 to in_progress, got %v", err)
	}
	if _, err := board.UpdateTask(t2.ID, t2.Revision, TeamTaskDone, "ui_engineer", "done"); err == nil || !strings.Contains(err.Error(), "TEAM_TASK_BLOCKED") {
		t.Fatalf("expected TEAM_TASK_BLOCKED error moving t2 to done, got %v", err)
	}

	// 4. Happy path for t1 + CAS optimistic locking
	t1Prog, err := board.UpdateTask(t1.ID, 1, TeamTaskInProgress, "backend_engineer", "")
	if err != nil || t1Prog.Revision != 2 || t1Prog.Status != TeamTaskInProgress {
		t.Fatalf("unexpected t1 in_progress update: %+v err=%v", t1Prog, err)
	}

	// Stale revision must fail CAS check
	if _, err := board.UpdateTask(t1.ID, 1, TeamTaskDone, "", "finished"); err == nil || !strings.Contains(err.Error(), "TEAM_TASK_CONFLICT") {
		t.Fatalf("expected TEAM_TASK_CONFLICT for stale revision 1, got %v", err)
	}

	t1Done, err := board.UpdateTask(t1.ID, 2, TeamTaskDone, "", "Implemented cleanly")
	if err != nil || t1Done.Revision != 3 || t1Done.Status != TeamTaskDone {
		t.Fatalf("unexpected t1 done update: %+v err=%v", t1Done, err)
	}

	// Once t1 is done, overlapping scope with t1 no longer warns (only t2 is still active)
	t2Prog, err := board.UpdateTask(t2.ID, 1, TeamTaskInProgress, "ui_engineer", "")
	if err != nil || t2Prog.Status != TeamTaskInProgress || t2Prog.Revision != 2 {
		t.Fatalf("expected t2 unblocked after t1 done, got %+v err=%v", t2Prog, err)
	}
	t2Done, err := board.UpdateTask(t2.ID, 2, TeamTaskDone, "", "Wired UI")
	if err != nil || t2Done.Status != TeamTaskDone {
		t.Fatalf("expected t2 done, got %+v err=%v", t2Done, err)
	}

	// Now both t1 and t2 are done, so creating a task in assistant/** should have 0 warnings
	_, warnAfterDone, err := board.CreateTask("Follow-up polish", "", nil, []string{"app/internal/modules/assistant/harness_plan_todo.go"})
	if err != nil {
		t.Fatalf("CreateTask follow-up failed: %v", err)
	}
	if len(warnAfterDone) != 0 {
		t.Fatalf("expected 0 warnings after prior tasks completed, got %v", warnAfterDone)
	}

	// 5. ExecuteTeamTool + Snapshot restoration
	out, err := ExecuteTeamTool(board, "team_task_list", map[string]any{"status": "done"})
	if err != nil || !strings.Contains(out, t1.ID) || !strings.Contains(out, t2.ID) {
		t.Fatalf("ExecuteTeamTool list failed: out=%q err=%v", out, err)
	}
	restored := NewTeamBoardFromSnapshot(board.Snapshot())
	if len(restored.ListTasks()) != len(board.ListTasks()) {
		t.Fatalf("snapshot restore mismatch: got %d want %d", len(restored.ListTasks()), len(board.ListTasks()))
	}
	if defs := TeamToolDefs(); len(defs) != 3 {
		t.Fatalf("expected 3 TeamToolDefs, got %d", len(defs))
	}
}

func TestJobManagerStartOutputKillAndCloseAll(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	jm := NewJobManager()
	defer jm.CloseAll()

	// 1. Short command start + output capture
	job1, err := jm.Start(context.Background(), "echo hello_dsh_job", tmpDir, 15)
	if err != nil {
		t.Fatalf("Start echo job failed: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer waitCancel()
	done1, err := jm.Wait(waitCtx, job1.ID)
	if err != nil {
		t.Fatalf("Wait job1 failed: %v", err)
	}
	if done1.Status != JobStatusCompleted || done1.ExitCode != 0 || !strings.Contains(done1.Output, "hello_dsh_job") {
		t.Fatalf("unexpected job1 result: %+v", done1)
	}

	out1, err := jm.Output(job1.ID)
	if err != nil || out1.Output != done1.Output {
		t.Fatalf("Output mismatch: %+v err=%v", out1, err)
	}

	// 2. Long-running child-tree command + Kill (verifies Windows Job Object kills child tree fast)
	sleepCmd := "sleep 30"
	if runtime.GOOS == "windows" {
		sleepCmd = "ping -n 30 127.0.0.1 >nul"
	}
	job2, err := jm.Start(context.Background(), sleepCmd, tmpDir, 30)
	if err != nil {
		t.Fatalf("Start sleep job failed: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	killStart := time.Now()
	if err := jm.Kill(job2.ID); err != nil {
		t.Fatalf("Kill job2 failed: %v", err)
	}
	if elapsed := time.Since(killStart); elapsed > 5*time.Second {
		t.Fatalf("Kill took too long (%v); child process tree may not have been terminated promptly", elapsed)
	}
	killed2, err := jm.Output(job2.ID)
	if err != nil {
		t.Fatalf("Output job2 after kill failed: %v", err)
	}
	if killed2.Status != JobStatusKilled {
		t.Fatalf("expected status %q, got %+v", JobStatusKilled, killed2)
	}

	// 3. ExecuteJobTool list & CloseAll with running jobs
	listOut, err := ExecuteJobTool(jm, context.Background(), tmpDir, "job_list", nil)
	if err != nil || !strings.Contains(listOut, job1.ID) || !strings.Contains(listOut, job2.ID) {
		t.Fatalf("ExecuteJobTool job_list unexpected: out=%q err=%v", listOut, err)
	}

	job3, err := jm.Start(context.Background(), sleepCmd, tmpDir, 30)
	if err != nil {
		t.Fatalf("Start job3 failed: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	closeStart := time.Now()
	jm.CloseAll()
	if elapsed := time.Since(closeStart); elapsed > 5*time.Second {
		t.Fatalf("CloseAll took too long (%v)", elapsed)
	}
	closed3, err := jm.Output(job3.ID)
	if err != nil || closed3.Status != JobStatusKilled {
		t.Fatalf("expected job3 killed by CloseAll, got %+v err=%v", closed3, err)
	}
	if _, err := jm.Start(context.Background(), "echo after_close", tmpDir, 5); err == nil {
		t.Fatalf("expected error starting job after CloseAll")
	}
	if defs := JobToolDefs(); len(defs) != 4 {
		t.Fatalf("expected 4 JobToolDefs, got %d", len(defs))
	}
}

func TestGlobFilesRecursiveAndSkipDirs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	files := []string{
		"main.go",
		"a1.txt",
		"a2.txt",
		"a10.txt",
		"sub/a.go",
		"sub/deep/b.go",
		"sub/deep/note.md",
		".git/objects/hidden.go",
		"node_modules/pkg/index.go",
	}
	for _, rel := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte("package test\n"), 0600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	// Recursive **/*.go must include root and nested .go while skipping .git and node_modules.
	gotGo, err := GlobFiles(context.Background(), root, "**/*.go", 200)
	if err != nil {
		t.Fatalf("GlobFiles **/*.go failed: %v", err)
	}
	wantGo := []string{"main.go", "sub/a.go", "sub/deep/b.go"}
	if strings.Join(gotGo, ",") != strings.Join(wantGo, ",") {
		t.Fatalf("GlobFiles **/*.go mismatch: got %v, want %v", gotGo, wantGo)
	}

	// Top-level *.go only
	gotTop, err := GlobFiles(context.Background(), root, "*.go", 200)
	if err != nil {
		t.Fatalf("GlobFiles *.go failed: %v", err)
	}
	if len(gotTop) != 1 || gotTop[0] != "main.go" {
		t.Fatalf("GlobFiles *.go mismatch: got %v", gotTop)
	}

	// Single-char ? wildcard
	gotQ, err := GlobFiles(context.Background(), root, "a?.txt", 200)
	if err != nil {
		t.Fatalf("GlobFiles a?.txt failed: %v", err)
	}
	if strings.Join(gotQ, ",") != "a1.txt,a2.txt" {
		t.Fatalf("GlobFiles a?.txt mismatch: got %v", gotQ)
	}

	// Bounded maxResults
	gotCap, err := GlobFiles(context.Background(), root, "**/*.go", 2)
	if err != nil || len(gotCap) != 2 {
		t.Fatalf("expected 2 bounded matches, got %v err=%v", gotCap, err)
	}

	// Invalid glob syntax rejected
	if _, err := GlobFiles(context.Background(), root, "[unclosed", 200); err == nil {
		t.Fatalf("expected error for invalid glob pattern")
	}
}

func TestMultiEditPreviewAtomicApplyAndRollback(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "appdata")
	targetFile := filepath.Join(tmpDir, "sample.go")
	original := "package sample\n\nconst version = 1\nconst title = \"old\"\n"
	if err := os.WriteFile(targetFile, []byte(original), 0600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	hunks := []EditHunk{
		{Target: "const version = 1", Replacement: "const version = 2"},
		{Target: `const title = "old"`, Replacement: `const title = "new"`},
	}

	// 1. Dry-run preview must compute unified diff without modifying disk
	preview, err := MultiEditPreview(targetFile, hunks)
	if err != nil {
		t.Fatalf("MultiEditPreview failed: %v", err)
	}
	if preview.Applied || preview.AppliedHunks != 2 || preview.Replacements != 2 {
		t.Fatalf("unexpected preview metadata: %+v", preview)
	}
	if !strings.Contains(preview.Diff, "-const version = 1") || !strings.Contains(preview.Diff, "+const version = 2") || !strings.Contains(preview.Diff, `+const title = "new"`) {
		t.Fatalf("unexpected unified diff:\n%s", preview.Diff)
	}
	afterPreview, err := os.ReadFile(targetFile)
	if err != nil || string(afterPreview) != original {
		t.Fatalf("preview mutated disk file: got %q", string(afterPreview))
	}

	// 2. Bad second hunk must abort BEFORE mutating disk (zero partial edits)
	badHunks := []EditHunk{
		{Target: "const version = 1", Replacement: "const version = 999"},
		{Target: "nonexistent line", Replacement: "should fail"},
	}
	if _, err := MultiEditPreviewAndApply(dataDir, targetFile, badHunks, false); err == nil {
		t.Fatalf("expected error when second hunk is missing")
	}
	afterBad, err := os.ReadFile(targetFile)
	if err != nil || string(afterBad) != original {
		t.Fatalf("failed multi_edit mutated file on disk: got %q", string(afterBad))
	}

	// 3. Atomic apply writes file AND creates undo backup matching original content
	applied, err := MultiEditPreviewAndApply(dataDir, targetFile, hunks, false)
	if err != nil {
		t.Fatalf("MultiEditPreviewAndApply failed: %v", err)
	}
	if !applied.Applied || applied.BackupPath == "" || applied.Replacements != 2 {
		t.Fatalf("unexpected applied result: %+v", applied)
	}
	diskNow, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("read edited file: %v", err)
	}
	wantUpdated := "package sample\n\nconst version = 2\nconst title = \"new\"\n"
	if string(diskNow) != wantUpdated {
		t.Fatalf("file content mismatch:\ngot:  %q\nwant: %q", string(diskNow), wantUpdated)
	}
	backupRaw, err := os.ReadFile(applied.BackupPath)
	if err != nil || string(backupRaw) != original {
		t.Fatalf("undo backup mismatch: got %q err=%v", string(backupRaw), err)
	}

	parsedHunks, err := ParseEditHunksArg([]any{
		map[string]any{"target": "a", "replacement": "b", "replace_all": true},
	})
	if err != nil || len(parsedHunks) != 1 || !parsedHunks[0].ReplaceAll {
		t.Fatalf("ParseEditHunksArg failed: %+v err=%v", parsedHunks, err)
	}
}

func TestReadImageMagicBytesAndLimits(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// 1. Valid minimal PNG magic header + IHDR + IEND bytes
	pngBytes := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xDE,
	}
	pngPath := filepath.Join(tmpDir, "tiny.png")
	if err := os.WriteFile(pngPath, pngBytes, 0600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	mt, b64, sz, err := ReadImageFile(pngPath)
	if err != nil {
		t.Fatalf("ReadImageFile png failed: %v", err)
	}
	if mt != "image/png" || sz != len(pngBytes) {
		t.Fatalf("unexpected png metadata: mt=%q sz=%d", mt, sz)
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || !bytes.Equal(decoded, pngBytes) {
		t.Fatalf("base64 roundtrip mismatch: err=%v", err)
	}

	blk, blkSize, err := BuildImageContentBlock(pngPath)
	if err != nil || blk.Kind != ir.BlockImage || blk.SourceType != "base64" || blk.MediaType != "image/png" || blkSize != len(pngBytes) {
		t.Fatalf("unexpected BuildImageContentBlock: %+v size=%d err=%v", blk, blkSize, err)
	}

	// 2. JPEG, GIF, WebP magic-byte verification
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"sample.jpg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}, "image/jpeg"},
		{"sample.gif", []byte("GIF89a\x01\x00\x01\x00"), "image/gif"},
		{"sample.webp", []byte("RIFF\x12\x00\x00\x00WEBPVP8 "), "image/webp"},
	}
	for _, tc := range cases {
		p := filepath.Join(tmpDir, tc.name)
		if err := os.WriteFile(p, tc.data, 0600); err != nil {
			t.Fatalf("write %s: %v", tc.name, err)
		}
		gotMT, _, _, err := ReadImageFile(p)
		if err != nil || gotMT != tc.want {
			t.Fatalf("ReadImageFile(%s) = (%q, %v), want %q", tc.name, gotMT, err, tc.want)
		}
	}

	// 3. Spoofed extension with non-image content must be rejected
	fakePNG := filepath.Join(tmpDir, "spoof.png")
	if err := os.WriteFile(fakePNG, []byte("plain text pretending to be png"), 0600); err != nil {
		t.Fatalf("write fake png: %v", err)
	}
	if _, _, _, err := ReadImageFile(fakePNG); err == nil {
		t.Fatalf("expected error for spoofed PNG magic bytes")
	}

	// 4. Exceeding 10 MiB limit must fail with ErrLimit
	bigPath := filepath.Join(tmpDir, "huge.png")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create huge file: %v", err)
	}
	if _, err := f.Write(pngBytes); err != nil {
		f.Close()
		t.Fatalf("write header: %v", err)
	}
	if err := f.Truncate(maxImageFileBytes + 1); err != nil {
		f.Close()
		t.Fatalf("truncate huge file: %v", err)
	}
	_ = f.Close()
	if _, _, _, err := ReadImageFile(bigPath); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ErrLimit for >10 MiB image, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestWebSearchPublicHTMLFixture(t *testing.T) {
	t.Parallel()

	const ddgFixture = `<!DOCTYPE html>
<html><body>
  <div class="result result--ad">
    <a class="result__a" href="https://ads.example.com/promo">Sponsored Ad</a>
    <a class="result__snippet">Buy stuff</a>
  </div>
  <div class="result results_links web-result">
    <h2 class="result__title">
      <a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F&amp;rut=123">Go Documentation</a>
    </h2>
    <a class="result__snippet">Official Go language documentation and tutorials.</a>
  </div>
  <div class="result results_links web-result">
    <h2 class="result__title">
      <a class="result__a" href="https://pkg.go.dev/net/http">net/http package - Go Packages</a>
    </h2>
    <div class="result__snippet">Package http provides HTTP client and server implementations.</div>
  </div>
  <div class="result results_links web-result">
    <h2 class="result__title">
      <a class="result__a" href="https://go.dev/doc/">Duplicate Go Documentation</a>
    </h2>
    <div class="result__snippet">Should be deduplicated.</div>
  </div>
  <div class="result results_links web-result">
    <h2 class="result__title">
      <a class="result__a" href="http://127.0.0.1:8080/internal">Internal Loopback</a>
    </h2>
    <div class="result__snippet">Should be rejected by publicURL SSRF filter.</div>
  </div>
</body></html>`

	var seenURL string
	mockClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			seenURL = req.URL.String()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader(ddgFixture)),
				Request:    req,
			}, nil
		}),
	}

	out, err := WebSearchPublic(context.Background(), mockClient, "golang docs", 5)
	if err != nil {
		t.Fatalf("WebSearchPublic failed: %v", err)
	}
	if !strings.HasPrefix(seenURL, duckDuckGoHTMLURL+"?q=golang+docs") {
		t.Fatalf("unexpected search request URL: %q", seenURL)
	}
	for _, want := range []string{
		"Go Documentation",
		"https://go.dev/doc/",
		"Official Go language documentation",
		"net/http package - Go Packages",
		"https://pkg.go.dev/net/http",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("search output missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"Sponsored Ad", "Duplicate Go Documentation", "127.0.0.1"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("search output must not contain %q:\n%s", forbidden, out)
		}
	}

	if _, err := WebSearchPublic(context.Background(), mockClient, "   ", 5); err == nil {
		t.Fatalf("expected error for empty search query")
	}

	defs := ExtraHarnessToolDefs()
	if len(defs) != 4 {
		t.Fatalf("expected 4 ExtraHarnessToolDefs, got %d", len(defs))
	}
	gotNames := []string{defs[0].Name, defs[1].Name, defs[2].Name, defs[3].Name}
	if strings.Join(gotNames, ",") != "glob,multi_edit,read_image,web_search" {
		t.Fatalf("unexpected ExtraHarnessToolDefs names: %v", gotNames)
	}
}

func TestHooksRunnerPassBlockAndClaudeSettings(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	workDir := filepath.Join(tmpDir, "repo")
	if err := os.MkdirAll(filepath.Join(dataDir, "assistant"), 0755); err != nil {
		t.Fatalf("mkdir assistant: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, ".claude"), 0755); err != nil {
		t.Fatalf("mkdir .claude: %v", err)
	}

	// Empty config silently yields non-nil empty runner
	emptyRunner := LoadHooksConfig(filepath.Join(tmpDir, "missing_data"), filepath.Join(tmpDir, "missing_work"))
	if emptyRunner == nil || !emptyRunner.Empty() {
		t.Fatalf("expected empty non-nil HooksRunner for missing config files")
	}
	if res := emptyRunner.Run(context.Background(), HookPreToolUse, "read_file", "{}", workDir); res.Blocked {
		t.Fatalf("empty runner must not block: %+v", res)
	}

	passCmd := `echo hook_ok:$AGENT_HOOK_EVENT:$AGENT_HOOK_TOOL`
	blockCmd := `echo blocked_by_policy >&2; exit 2`
	warnCmd := `echo non_fatal_warn >&2; exit 1`
	if runtime.GOOS == "windows" {
		passCmd = `echo hook_ok:%AGENT_HOOK_EVENT%:%AGENT_HOOK_TOOL%`
		blockCmd = `echo blocked_by_policy 1>&2 & exit /b 2`
		warnCmd = `echo non_fatal_warn 1>&2 & exit /b 1`
	}

	// Global hooks.json (flat rule syntax)
	globalHooks := map[string]any{
		"PreToolUse": []map[string]any{
			{
				"matcher": "read_file",
				"type":    "command",
				"command": passCmd,
			},
		},
		"Stop": []map[string]any{
			{
				"matcher": "*",
				"type":    "command",
				"command": passCmd,
			},
		},
	}
	rawGlobal, err := json.Marshal(globalHooks)
	if err != nil {
		t.Fatalf("marshal global hooks: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "assistant", "hooks.json"), rawGlobal, 0600); err != nil {
		t.Fatalf("write hooks.json: %v", err)
	}

	// Project .claude/settings.json (Claude Code nested hooks format)
	claudeSettings := map[string]any{
		"hooks": map[string]any{
			"PreToolUse": []map[string]any{
				{
					"matcher": "write_file|edit_file",
					"hooks": []map[string]any{
						{"type": "command", "command": blockCmd, "timeout": 5},
					},
				},
				{
					"matcher": "run_command",
					"hooks": []map[string]any{
						{"type": "command", "command": warnCmd, "timeout": 5},
					},
				},
			},
		},
	}
	rawClaude, err := json.Marshal(claudeSettings)
	if err != nil {
		t.Fatalf("marshal claude settings: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".claude", "settings.json"), rawClaude, 0600); err != nil {
		t.Fatalf("write .claude/settings.json: %v", err)
	}

	hr := LoadHooksConfig(dataDir, workDir)
	if hr.Count(HookPreToolUse) != 3 || hr.Count(HookStop) != 1 {
		t.Fatalf("unexpected hook counts: pre=%d stop=%d", hr.Count(HookPreToolUse), hr.Count(HookStop))
	}

	// 1. Exit 0 passes and captures feedback with env vars
	passRes := hr.Run(context.Background(), HookPreToolUse, "read_file", `{"path":"a.go"}`, workDir)
	if passRes.Blocked {
		t.Fatalf("expected read_file hook to pass, got blocked: %+v", passRes)
	}
	if !strings.Contains(passRes.Feedback, "hook_ok:PreToolUse:read_file") {
		t.Fatalf("expected hook feedback with env vars, got %q", passRes.Feedback)
	}

	// 2. Exit 2 blocks matching tool with stderr reason
	blockRes := hr.Run(context.Background(), HookPreToolUse, "write_file", `{"path":"secret.go"}`, workDir)
	if !blockRes.Blocked {
		t.Fatalf("expected write_file hook exit 2 to block, got %+v", blockRes)
	}
	if !strings.Contains(blockRes.Reason, "blocked_by_policy") {
		t.Fatalf("expected block reason from stderr, got %q", blockRes.Reason)
	}

	// 3. Unmatched tool is unaffected
	otherRes := hr.Run(context.Background(), HookPreToolUse, "glob", `{"pattern":"*.go"}`, workDir)
	if otherRes.Blocked {
		t.Fatalf("expected unmatched tool glob not to block, got %+v", otherRes)
	}

	// 4. Exit 1 (non-2 non-zero) must not block or crash
	warnRes := hr.Run(context.Background(), HookPreToolUse, "run_command", `{"command":"echo hi"}`, workDir)
	if warnRes.Blocked {
		t.Fatalf("expected exit code 1 not to block, got %+v", warnRes)
	}

	// 5. Stop hook runs with wildcard matcher
	stopRes := hr.Run(context.Background(), HookStop, "", `{}`, workDir)
	if stopRes.Blocked || !strings.Contains(stopRes.Feedback, "hook_ok:Stop:") {
		t.Fatalf("unexpected Stop hook result: %+v", stopRes)
	}
}
