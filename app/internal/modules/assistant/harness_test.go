package assistant

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func awaitLive(t *testing.T, b *Chats, threadID string, pred func(LiveTurnState) bool) LiveTurnState {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		if st, ok := b.LiveState(threadID); ok && pred(st) {
			return st
		}
		select {
		case <-b.LiveChanges():
		case <-b.Changes():
		case <-deadline:
			st, ok := b.LiveState(threadID)
			t.Fatalf("timed out waiting for live state (ok=%v state=%+v)", ok, st)
		}
	}
}

func TestHarnessStreamingReActLoopAndToolExecution(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, "main.go"), "package main\n\nfunc main() {\n\tprintln(\"hello harness\")\n}\n")
	createFile(t, filepath.Join(work, "config.yaml"), "mode: fast\n")
	createFile(t, filepath.Join(work, ".env.example"), "API_KEY=replace_me\n")

	var turnCalls atomic.Int32
	var liveSawDelta atomic.Bool
	deltaGate := make(chan struct{})
	deltaSeen := make(chan struct{})

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "native-1",
		Label: "Claude · Sonnet",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			call := turnCalls.Add(1)
			switch call {
			case 1:
				if len(req.Tools) < 10 {
					t.Errorf("expected built-in harness tools, got %d", len(req.Tools))
				}
				cb.OnThinkingDelta("Inspecting workspace files first.")
				cb.OnToolCallStart("call_list", "list_dir")
				cb.OnUsage(ir.Usage{InputTokens: 100, OutputTokens: 25, CacheReadTokens: 40, ReasoningTokens: 15})
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockThinking, Thinking: "Inspecting workspace files first."},
						{Kind: ir.BlockToolUse, ToolCallID: "call_list", ToolName: "list_dir", ToolInput: map[string]any{}},
						{Kind: ir.BlockToolUse, ToolCallID: "call_search", ToolName: "search_files", ToolInput: map[string]any{"query": "hello harness"}},
					},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 100, OutputTokens: 25, CacheReadTokens: 40, ReasoningTokens: 15},
				}, nil
			case 2:
				// Verify tool results arrived in canonical user turn.
				lastMsg := req.Messages[len(req.Messages)-1]
				if lastMsg.Role != "user" || len(lastMsg.Blocks) != 2 {
					t.Fatalf("expected 2 tool results, got %+v", lastMsg)
				}
				if !strings.Contains(lastMsg.Blocks[0].ToolOutput, "main.go") || !strings.Contains(lastMsg.Blocks[1].ToolOutput, "main.go:4:") {
					t.Fatalf("unexpected tool outputs: %+v", lastMsg.Blocks)
				}
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "call_read", ToolName: "read_file", ToolInput: map[string]any{"path": "main.go", "start_line": 1, "end_line": 5}},
					},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 150, OutputTokens: 20},
				}, nil
			default:
				cb.OnTextDelta("Found ")
				close(deltaSeen)
				<-deltaGate
				cb.OnTextDelta("hello harness in main.go!")
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockText, Text: "Found hello harness in main.go!"},
					},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 200, OutputTokens: 30},
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:      "native-1",
		Instruction: "Find where hello harness is printed",
		WorkDir:     work,
		Reasoning:   ReasoningMedium,
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	<-deltaSeen
	if live, ok := b.LiveState(id); ok && strings.Contains(live.Text, "Found ") && strings.Contains(live.Thinking, "Inspecting") && len(live.Steps) == 3 {
		liveSawDelta.Store(true)
	}
	close(deltaGate)

	c := awaitChat(t, b, id, 1, Done)
	if !liveSawDelta.Load() {
		t.Fatal("LiveState did not expose in-flight streaming deltas and steps")
	}
	r := c.Last().Reply
	if r.Result != "Found hello harness in main.go!" {
		t.Fatalf("unexpected result %q", r.Result)
	}
	if !strings.Contains(r.Thinking, "Inspecting workspace files first.") {
		t.Fatalf("missing thinking: %q", r.Thinking)
	}
	if len(r.Steps) != 3 || r.Steps[0].Status != StepDone || r.Steps[2].ToolName != "read_file" {
		t.Fatalf("unexpected steps: %+v", r.Steps)
	}
	if r.Calls != 3 || r.InputTokens != 450 || r.OutputTokens != 75 || r.CacheReadTokens != 40 || r.ReasoningTokens != 15 || r.ModelLabel != "Claude · Sonnet" {
		t.Fatalf("unexpected telemetry: %+v", r)
	}
}

func TestHarnessApprovalAllowOnceSessionAndDeny(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	target := filepath.Join(work, "note.txt")
	createFile(t, target, "v0\n")

	var callNum atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			switch n {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "note.txt", "content": "v1\n"}},
					},
					StopReason: "tool_use",
				}, nil
			case 2:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w2", ToolName: "write_file", ToolInput: map[string]any{"path": "note.txt", "content": "v2\n"}},
					},
					StopReason: "tool_use",
				}, nil
			case 3:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "e1", ToolName: "edit_file", ToolInput: map[string]any{"path": "note.txt", "target": "v2", "replacement": "v3"}},
					},
					StopReason: "tool_use",
				}, nil
			case 4:
				last := req.Messages[len(req.Messages)-1]
				if len(last.Blocks) != 1 || !last.Blocks[0].IsError || !strings.Contains(last.Blocks[0].ToolOutput, "denied") {
					t.Fatalf("expected denial tool_result, got %+v", last.Blocks)
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Understood, edit skipped."}},
					StopReason: "end_turn",
				}, nil
			case 5:
				// Follow-up turn: write_file was granted ApproveSession so it must auto-run without pausing!
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w3", ToolName: "write_file", ToolInput: map[string]any{"path": "note.txt", "content": "v4\n"}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Auto-wrote v4."}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "update note", WorkDir: work, PermissionMode: PermSafe}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: write_file -> ApproveOnce
	st := awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingApproval && len(s.Steps) == 1 })
	if !strings.Contains(st.Steps[0].Diff, "-v0") || !strings.Contains(st.Steps[0].Diff, "+v1") {
		t.Fatalf("missing unified diff preview: %q", st.Steps[0].Diff)
	}
	if err := b.ResolveApproval(id, st.TurnID, st.PendingStepID, ApproveOnce); err != nil {
		t.Fatal(err)
	}

	// Step 2: second write_file MUST pause again -> ApproveSession
	st = awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingApproval && len(s.Steps) == 2 })
	if err := b.ResolveApproval(id, st.TurnID, st.PendingStepID, ApproveSession); err != nil {
		t.Fatal(err)
	}

	// Step 3: edit_file -> DenyAction
	st = awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingApproval && len(s.Steps) == 3 })
	if err := b.ResolveApproval(id, st.TurnID, st.PendingStepID, DenyAction); err != nil {
		t.Fatal(err)
	}

	c := awaitChat(t, b, id, 1, Done)
	if c.Last().Reply.Result != "Understood, edit skipped." {
		t.Fatalf("unexpected reply: %q", c.Last().Reply.Result)
	}
	if c.Last().Reply.Steps[2].Status != StepDenied {
		t.Fatalf("expected step 2 denied, got %+v", c.Last().Reply.Steps[2])
	}
	if raw, _ := os.ReadFile(target); string(raw) != "v2\n" {
		t.Fatalf("unexpected file content after deny: %q", string(raw))
	}

	// Turn 2: write_file should auto-run because ApproveSession was granted in Turn 1!
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "m", Instruction: "write v4", WorkDir: work, PermissionMode: PermSafe}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	if raw, _ := os.ReadFile(target); string(raw) != "v4\n" {
		t.Fatalf("session-approved write_file did not auto-run: %q", string(raw))
	}
}

func TestHarnessUndoWriteEditAndOrganizeFolder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	existing := filepath.Join(work, "doc.txt")
	pic := filepath.Join(work, "photo.jpg")
	createFile(t, existing, "hello world\n")
	createFile(t, pic, "imgdata")

	var callNum atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch callNum.Add(1) {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "c1", ToolName: "write_file", ToolInput: map[string]any{"path": "brand_new.txt", "content": "created"}},
						{Kind: ir.BlockToolUse, ToolCallID: "c2", ToolName: "edit_file", ToolInput: map[string]any{"path": "doc.txt", "target": "world", "replacement": "agentdeck"}},
						{Kind: ir.BlockToolUse, ToolCallID: "c3", ToolName: "organize_folder", ToolInput: map[string]any{
							"path": work,
							"plan": []map[string]any{
								{"name": "photo.jpg", "folder": "Media"},
							},
						}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "All file actions done."}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "modify and organize", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turnID := c.Last().Reply.ID
	steps := c.Last().Reply.Steps
	if len(steps) != 3 {
		t.Fatalf("expected 3 steps, got %d", len(steps))
	}
	for i, s := range steps {
		if !s.Undoable || s.Status != StepDone {
			t.Fatalf("step %d not undoable/done: %+v", i, s)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "Media", "photo.jpg")); err != nil {
		t.Fatalf("organized file missing: %v", err)
	}

	// Undo 1: newly created file -> removed
	if err := b.UndoStep(id, turnID, steps[0].ID); err != nil {
		t.Fatalf("undo write_file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "brand_new.txt")); !os.IsNotExist(err) {
		t.Fatalf("brand_new.txt should have been removed on undo, err=%v", err)
	}

	// Undo 2: edited file -> restored to "hello world\n"
	if err := b.UndoStep(id, turnID, steps[1].ID); err != nil {
		t.Fatalf("undo edit_file: %v", err)
	}
	if raw, _ := os.ReadFile(existing); string(raw) != "hello world\n" {
		t.Fatalf("edit undo failed, got %q", string(raw))
	}

	// Undo 3: organize_folder -> photo.jpg restored to root
	if err := b.UndoStep(id, turnID, steps[2].ID); err != nil {
		t.Fatalf("undo organize_folder: %v", err)
	}
	if raw, err := os.ReadFile(pic); err != nil || string(raw) != "imgdata" {
		t.Fatalf("organize undo failed: err=%v raw=%q", err, string(raw))
	}

	// Double undo must be rejected.
	if err := b.UndoStep(id, turnID, steps[1].ID); err == nil {
		t.Fatal("duplicate undo accepted")
	}
	snap := b.Snapshot().ByID[id]
	for i, s := range snap.Last().Reply.Steps {
		if !s.Undone {
			t.Fatalf("step %d not marked undone", i)
		}
	}
}

func TestHarnessParallelSubagents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, "alpha.txt"), "alpha secret fact 42")
	createFile(t, filepath.Join(work, "beta.txt"), "beta secret fact 99")

	var mainCalls atomic.Int32
	var started atomic.Int32
	allStarted := make(chan struct{})
	var closeOnce sync.Once
	var reviewerUsed atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{
		{
			ID:    "primary",
			Label: "Primary Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if strings.Contains(req.System, "You are a focused read-only subagent") {
					if started.Add(1) == 3 {
						closeOnce.Do(func() { close(allStarted) })
					}
					select {
					case <-allStarted:
					case <-time.After(3 * time.Second):
						t.Error("subagents did not run concurrently")
					}
					// First subagent turn reads a file; verify write_file is NOT in tools!
					for _, td := range req.Tools {
						if td.Name == "write_file" || td.Name == "run_command" || td.Name == "spawn_subagent" {
							t.Errorf("subagent leaked non-readonly tool %q", td.Name)
						}
					}
					if len(req.Messages) == 1 {
						fname := "alpha.txt"
						if strings.Contains(req.Messages[0].Blocks[0].Text, "beta") {
							fname = "beta.txt"
						}
						return inference.TurnResponse{
							Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "sr1", ToolName: "read_file", ToolInput: map[string]any{"path": fname}}},
							StopReason: "tool_use",
						}, nil
					}
					return inference.TurnResponse{
						Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Extracted: " + req.Messages[len(req.Messages)-1].Blocks[0].ToolOutput}},
						StopReason: "end_turn",
					}, nil
				}

				if mainCalls.Add(1) == 1 {
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "sub1",
							ToolName:   "spawn_subagent",
							ToolInput: map[string]any{
								"tasks": []map[string]any{
									{"role": "alpha_reader", "prompt": "Read alpha.txt"},
									{"role": "beta_reader", "prompt": "Read beta.txt"},
									{"role": "reviewer", "prompt": "Review synthesis"},
								},
							},
						}},
						StopReason: "tool_use",
					}, nil
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Combined subagent findings."}},
					StopReason: "end_turn",
				}, nil
			},
		},
		{
			ID:    "rev",
			Label: "Reviewer Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				reviewerUsed.Store(true)
				if started.Add(1) == 3 {
					closeOnce.Do(func() { close(allStarted) })
				}
				select {
				case <-allStarted:
				case <-time.After(3 * time.Second):
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Reviewed OK."}},
					StopReason: "end_turn",
				}, nil
			},
		},
	})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "primary", Reviewer: "rev", Instruction: "investigate in parallel", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if !reviewerUsed.Load() {
		t.Fatal("reviewer source was not routed to reviewer subagent")
	}
	steps := c.Last().Reply.Steps
	if len(steps) != 1 || steps[0].Kind != "subagent" || len(steps[0].Subagents) != 3 {
		t.Fatalf("unexpected subagent step: %+v", steps)
	}
	for i, sub := range steps[0].Subagents {
		if sub.Status != StepDone || sub.Output == "" {
			t.Fatalf("subagent %d failed: %+v", i, sub)
		}
	}
}

func TestHarnessProposeAndConfirmScheduleAndListSchedules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		Generate: func(context.Context, string, string) (Answer, error) {
			return Answer{Text: "scheduled run ok"}, nil
		},
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls.Add(1) {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "p1",
							ToolName:   "propose_schedule",
							ToolInput: map[string]any{
								"title":       "Morning Brief",
								"instruction": "Summarize daily updates",
								"repeat":      "weekdays",
								"hour":        9,
								"minute":      30,
							},
						},
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "p2",
							ToolName:   "propose_schedule",
							ToolInput: map[string]any{
								"title":       "Optional Weekly",
								"instruction": "Weekly recap",
								"repeat":      "weekly",
								"hour":        18,
								"minute":      0,
								"day":         5,
							},
						},
					},
					StopReason: "tool_use",
				}, nil
			case 2:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Proposed two schedules."}},
					StopReason: "end_turn",
				}, nil
			case 3:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "ls1", ToolName: "list_schedules", ToolInput: map[string]any{}}},
					StopReason: "tool_use",
				}, nil
			default:
				out := req.Messages[len(req.Messages)-1].Blocks[0].ToolOutput
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Schedules: " + out}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	svc := testOpen(t, dir, rt)
	rt.SetTaskLister(func() []Task { return svc.Snapshot().Tasks })
	b := newChats(t, dir, rt)

	id, err := b.Send("", "", Request{Engine: "m", Instruction: "Set up a weekday morning brief"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if len(svc.Snapshot().Tasks) != 0 {
		t.Fatal("propose_schedule mutated Service before user confirmation")
	}
	steps := c.Last().Reply.Steps
	if len(steps) != 2 || steps[0].ScheduleProposal == nil || steps[1].ScheduleProposal == nil {
		t.Fatalf("missing schedule proposals: %+v", steps)
	}

	// Confirm first proposal with override hour=8
	override := Schedule{Repeat: "weekdays", Hour: 8, Minute: 15}
	taskID, err := b.ConfirmScheduleProposal(id, c.Last().Reply.ID, steps[0].ID, svc, &override)
	if err != nil || taskID == "" {
		t.Fatalf("confirm proposal failed: id=%q err=%v", taskID, err)
	}
	// Dismiss second proposal
	if err := b.DismissScheduleProposal(id, c.Last().Reply.ID, steps[1].ID); err != nil {
		t.Fatalf("dismiss proposal failed: %v", err)
	}

	tasks := svc.Snapshot().Tasks
	if len(tasks) != 1 || tasks[0].ID != taskID || tasks[0].Schedule.Hour != 8 || tasks[0].Schedule.Minute != 15 {
		t.Fatalf("unexpected scheduled task: %+v", tasks)
	}

	// Follow-up turn calls list_schedules and sees the confirmed task!
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "m", Instruction: "What schedules do I have?"}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	if !strings.Contains(c.Last().Reply.Result, taskID) || !strings.Contains(c.Last().Reply.Result, "Summarize daily updates") {
		t.Fatalf("list_schedules did not report task: %q", c.Last().Reply.Result)
	}
}

func TestHarnessStopPreservesPartialStreamedOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, "a.txt"), "hi")

	streamReady := make(chan struct{})
	var call atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if call.Add(1) == 1 {
				cb.OnThinkingDelta("First listing files...")
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "l1", ToolName: "list_dir", ToolInput: map[string]any{}}},
					StopReason: "tool_use",
				}, nil
			}
			cb.OnTextDelta("Partial answer so far")
			close(streamReady)
			<-ctx.Done()
			return inference.TurnResponse{Partial: true}, ctx.Err()
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "inspect and write", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-streamReady
	turnID := b.ActiveTurnID(id)
	if err := b.Stop(id, turnID); err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Canceled)
	r := c.Last().Reply
	if !r.Partial || r.Result != "Partial answer so far" || !strings.Contains(r.Thinking, "First listing files") || len(r.Steps) != 1 || r.Steps[0].Status != StepDone {
		t.Fatalf("partial streamed output not preserved on Stop: %+v", r)
	}
}

func TestHarnessRegenerateAndEditAndResend(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			last := req.Messages[len(req.Messages)-1].Blocks[0].Text
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: last + " #" + string(rune('0'+n))}},
				StopReason: "end_turn",
			}, nil
		},
	}})
	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "first"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turn1ID := c.Last().Reply.ID
	if c.Last().Reply.Result != "first #1" {
		t.Fatalf("unexpected turn 1: %q", c.Last().Reply.Result)
	}
	if _, err := b.Send(id, turn1ID, Request{Engine: "m", Instruction: "second"}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	if c.Last().Reply.Result != "second #2" {
		t.Fatalf("unexpected turn 2: %q", c.Last().Reply.Result)
	}

	// Regenerate turn 2
	if err := b.Regenerate(id); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	if c.Last().Reply.Result != "second #3" {
		t.Fatalf("regenerate failed: %q", c.Last().Reply.Result)
	}

	// Edit turn 1 and resend -> truncates turn 2!
	if err := b.EditAndResend(id, turn1ID, Request{Engine: "m", Instruction: "edited first"}); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 1, Done)
	if len(c.Turns) != 1 || c.Last().Reply.Result != "edited first #4" || c.Title != "edited first" {
		t.Fatalf("edit and resend failed: title=%q turns=%+v", c.Title, c.Turns)
	}
}

func TestHarnessBoundedExecCommand(t *testing.T) {
	t.Parallel()
	work := t.TempDir()

	// Normal command
	res, err := execBoundedCommand(context.Background(), ExecRequest{
		Command: "echo harness_ok",
		WorkDir: work,
		Timeout: 10 * time.Second,
	})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Stdout, "harness_ok") {
		t.Fatalf("exec failed: err=%v res=%+v", err, res)
	}

	// Bounded timeout kills child cleanly
	sleepCmd := "sleep 10"
	if runtime.GOOS == "windows" {
		sleepCmd = "ping -n 15 127.0.0.1 >nul"
	}
	start := time.Now()
	res, err = execBoundedCommand(context.Background(), ExecRequest{
		Command: sleepCmd,
		WorkDir: work,
		Timeout: 800 * time.Millisecond,
	})
	var execErr *ExecError
	if !errors.As(err, &execErr) || !execErr.TimedOut || !res.TimedOut || time.Since(start) > 6*time.Second {
		t.Fatalf("timeout did not terminate child cleanly with *ExecError: err=%v elapsed=%v res=%+v", err, time.Since(start), res)
	}

	// Risk classifiers
	if !isDangerousCommand("rm -rf /tmp/foo") || !isDangerousCommand("git push --force origin main") {
		t.Fatal("failed to flag dangerous command")
	}
	if !isSafeReadOnlyCommand("git status") || isSafeReadOnlyCommand("git status && del foo") || isSafeReadOnlyCommand("git branch -D main") {
		t.Fatal("incorrect read-only command classification")
	}
}

func TestHarnessProtectionGuardsExportAndCLIDelegate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, ".env"), "SECRET=123")
	createFile(t, filepath.Join(work, ".env.example"), "SECRET=example")
	createFile(t, filepath.Join(work, "app.ts"), "export const x = 1;\n")

	// Expanded document types work with collect while .env stays blocked.
	docs, err := collect(context.Background(), []string{filepath.Join(work, "app.ts"), filepath.Join(work, ".env.example")})
	if err != nil || len(docs) != 2 {
		t.Fatalf("expanded source/config collect failed: err=%v docs=%+v", err, docs)
	}

	rt := NewRuntime()
	var cliCalled atomic.Bool
	rt.SetSources([]Source{
		{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				hasCLI := false
				for _, td := range req.Tools {
					if td.Name == "delegate_cli" {
						hasCLI = true
					}
				}
				if strings.Contains(req.Messages[0].Blocks[0].Text, "no_cli") && hasCLI {
					t.Error("delegate_cli must NOT be exposed when AllowCLIDelegate is false")
				}
				if strings.Contains(req.Messages[0].Blocks[0].Text, "use_cli") && !hasCLI {
					t.Error("delegate_cli must be exposed when AllowCLIDelegate is true")
				}
				if len(req.Messages) == 1 && strings.Contains(req.Messages[0].Blocks[0].Text, "use_cli") {
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{
							{Kind: ir.BlockToolUse, ToolCallID: "t1", ToolName: "read_file", ToolInput: map[string]any{"path": ".env"}},
							{Kind: ir.BlockToolUse, ToolCallID: "t2", ToolName: "write_file", ToolInput: map[string]any{"path": filepath.Join(work, ".git", "objects", "bad"), "content": "x"}},
							{Kind: ir.BlockToolUse, ToolCallID: "t3", ToolName: "export_artifact", ToolInput: map[string]any{"kind": "markdown", "title": "Report", "content": "# Hello"}},
							{Kind: ir.BlockToolUse, ToolCallID: "t4", ToolName: "delegate_cli", ToolInput: map[string]any{"prompt": "hello cli"}},
						},
						StopReason: "tool_use",
					}, nil
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}},
					StopReason: "end_turn",
				}, nil
			},
		},
		{
			ID:     "cli-codex",
			Label:  "Codex CLI",
			Target: "codex.exe",
			CLI:    true,
			Generate: func(ctx context.Context, system, prompt string) (Answer, error) {
				cliCalled.Store(true)
				return Answer{Text: "cli response"}, nil
			},
		},
	})

	b := newChats(t, dir, rt)
	id1, err := b.Send("", "", Request{Engine: "m", Instruction: "no_cli check", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id1, 1, Done)

	id2, err := b.Send("", "", Request{Engine: "m", Instruction: "use_cli check", WorkDir: work, PermissionMode: PermAuto, AllowCLIDelegate: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	c2 := awaitChat(t, b, id2, 1, Done)
	steps := c2.Last().Reply.Steps
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(steps))
	}
	if steps[0].Status != StepError || steps[1].Status != StepError {
		t.Fatalf("protection guards failed: env=%+v git=%+v", steps[0], steps[1])
	}
	if steps[2].Status != StepDone || !steps[2].Undoable || !strings.HasSuffix(steps[2].UndoTargetPath, ".md") {
		t.Fatalf("export_artifact failed: %+v", steps[2])
	}
	if !cliCalled.Load() || steps[3].Status != StepDone {
		t.Fatalf("delegate_cli failed: called=%v step=%+v", cliCalled.Load(), steps[3])
	}
	if err := b.UndoStep(id2, c2.Last().Reply.ID, steps[2].ID); err != nil {
		t.Fatalf("undo export failed: %v", err)
	}
	if _, err := os.Stat(steps[2].UndoTargetPath); !os.IsNotExist(err) {
		t.Fatal("exported markdown was not removed on undo")
	}
}

func TestHarnessZeroPerTokenDiskWrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	deltasDone := make(chan struct{})
	release := make(chan struct{})

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			for i := 0; i < 150; i++ {
				cb.OnThinkingDelta("t")
				cb.OnTextDelta("x")
			}
			close(deltasDone)
			<-release
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: strings.Repeat("x", 150)}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "stream many tokens"}, false)
	if err != nil {
		t.Fatal(err)
	}
	chatFile := filepath.Join(dir, "assistant", id+".chat")
	beforeInfo, err := os.Stat(chatFile)
	if err != nil {
		t.Fatal(err)
	}
	<-deltasDone
	live, ok := b.LiveState(id)
	if !ok || len(live.Text) != 150 || len(live.Thinking) != 150 {
		t.Fatalf("live deltas missing: ok=%v lenText=%d lenThink=%d", ok, len(live.Text), len(live.Thinking))
	}
	midInfo, err := os.Stat(chatFile)
	if err != nil {
		t.Fatal(err)
	}
	if midInfo.Size() != beforeInfo.Size() || !midInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("chat file was written during streaming deltas! before=(%d,%v) mid=(%d,%v)", beforeInfo.Size(), beforeInfo.ModTime(), midInfo.Size(), midInfo.ModTime())
	}
	close(release)
	awaitChat(t, b, id, 1, Done)
}

func TestHarnessEmptyPermissionModeDefaultsToYOLOAuto(t *testing.T) {
	t.Parallel()
	if got := PermissionMode("").Effective(); got != PermAuto {
		t.Fatalf("empty PermissionMode.Effective() = %q, want %q", got, PermAuto)
	}
	for _, tc := range []struct {
		mode PermissionMode
		want PermissionMode
	}{
		{"", PermAuto},
		{PermSafe, PermSafe},
		{PermWriteConfirm, PermWriteConfirm},
		{PermAuto, PermAuto},
	} {
		if !tc.mode.Valid() {
			t.Fatalf("PermissionMode(%q).Valid() = false, want true", tc.mode)
		}
		if got := tc.mode.Effective(); got != tc.want {
			t.Fatalf("PermissionMode(%q).Effective() = %q, want %q", tc.mode, got, tc.want)
		}
	}

	dir := t.TempDir()
	work := t.TempDir()
	target := filepath.Join(work, "yolo.txt")
	createFile(t, target, "original\n")

	sysBlockedPath := "/etc/agentdeck_yolo_blocked.txt"
	if runtime.GOOS == "windows" {
		sysBlockedPath = `C:\Windows\agentdeck_yolo_blocked.txt`
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "yolo.txt", "content": "yolo_updated\n"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w_sys", ToolName: "write_file", ToolInput: map[string]any{"path": sysBlockedPath, "content": "blocked"}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "YOLO run complete."}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	// Intentionally omit PermissionMode so empty "" defaults to PermAuto (YOLO mode).
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "update yolo.txt and test guard", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	steps := c.Last().Reply.Steps
	if len(steps) != 2 {
		t.Fatalf("expected 2 steps, got %d: %+v", len(steps), steps)
	}
	if steps[0].Status != StepDone || !steps[0].Undoable {
		t.Fatalf("expected write_file to auto-execute and remain undoable in YOLO default mode: %+v", steps[0])
	}
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "yolo_updated\n" {
		t.Fatalf("expected yolo.txt updated without approval prompt, err=%v raw=%q", err, string(raw))
	}
	if steps[1].Status != StepError || !strings.Contains(steps[1].Error, "protected path") {
		t.Fatalf("hard system-path write must stay blocked in YOLO mode: %+v", steps[1])
	}

	// 1-click Undo must still restore the auto-executed write.
	if err := b.UndoStep(id, c.Last().Reply.ID, steps[0].ID); err != nil {
		t.Fatalf("undo after YOLO auto-write failed: %v", err)
	}
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "original\n" {
		t.Fatalf("undo did not restore original content: err=%v raw=%q", err, string(raw))
	}
}

func TestHarnessUndoHashMetadataOnFileMutations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	existing := filepath.Join(work, "doc.txt")
	multi := filepath.Join(work, "multi.txt")
	pic := filepath.Join(work, "pic.jpg")
	createFile(t, existing, "hello world\n")
	createFile(t, multi, "a=1\nb=2\n")
	createFile(t, pic, "jpegbytes")

	var callNum atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if callNum.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "c1", ToolName: "write_file", ToolInput: map[string]any{"path": "new.txt", "content": "fresh"}},
						{Kind: ir.BlockToolUse, ToolCallID: "c2", ToolName: "edit_file", ToolInput: map[string]any{"path": "doc.txt", "target": "world", "replacement": "deck"}},
						{Kind: ir.BlockToolUse, ToolCallID: "c3", ToolName: "multi_edit", ToolInput: map[string]any{
							"path": "multi.txt",
							"edits": []any{
								map[string]any{"target": "a=1", "replacement": "a=10"},
								map[string]any{"target": "b=2", "replacement": "b=20"},
							},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "c4", ToolName: "organize_folder", ToolInput: map[string]any{
							"path": work,
							"plan": []map[string]any{{"name": "pic.jpg", "folder": "Photos"}},
						}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "mutate files", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	steps := c.Last().Reply.Steps
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(steps))
	}

	// write_file (create): empty before hash, exact after hash
	if steps[0].UndoBeforeSHA256 != "" || steps[0].UndoAfterSHA256 != sha256Bytes([]byte("fresh")) {
		t.Fatalf("write_file hashes mismatch: %+v", steps[0])
	}
	// edit_file: exact before & after hashes
	if steps[1].UndoBeforeSHA256 != sha256Bytes([]byte("hello world\n")) || steps[1].UndoAfterSHA256 != sha256Bytes([]byte("hello deck\n")) {
		t.Fatalf("edit_file hashes mismatch: %+v", steps[1])
	}
	// multi_edit: exact before & after hashes
	if steps[2].UndoBeforeSHA256 != sha256Bytes([]byte("a=1\nb=2\n")) || steps[2].UndoAfterSHA256 != sha256Bytes([]byte("a=10\nb=20\n")) {
		t.Fatalf("multi_edit hashes mismatch: %+v", steps[2])
	}
	// organize_folder: destination -> SHA-256 map populated and deep-cloned
	movedDest := filepath.Clean(filepath.Join(work, "Photos", "pic.jpg"))
	if got := steps[3].UndoMoveAfterHashes[movedDest]; got != sha256Bytes([]byte("jpegbytes")) {
		t.Fatalf("organize_folder UndoMoveAfterHashes[%q] = %q, want %q (map=%+v)", movedDest, got, sha256Bytes([]byte("jpegbytes")), steps[3].UndoMoveAfterHashes)
	}
	cloned := steps[3].clone()
	cloned.UndoMoveAfterHashes[movedDest] = "mutated"
	if steps[3].UndoMoveAfterHashes[movedDest] != sha256Bytes([]byte("jpegbytes")) {
		t.Fatal("AgentStep.clone() did not deep-clone UndoMoveAfterHashes")
	}
}

func TestHarnessApprovalTOCTOUConflictRefusesWrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	fWrite := filepath.Join(work, "w.txt")
	fEdit := filepath.Join(work, "e.txt")
	fMulti := filepath.Join(work, "m.txt")
	createFile(t, fWrite, "v0\n")
	createFile(t, fEdit, "alpha\nbeta\n")
	createFile(t, fMulti, "x=1\ny=2\n")

	var callNum atomic.Int32
	var toolResults []ir.ContentBlock
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if callNum.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "w.txt", "content": "agent_v1\n"}},
						{Kind: ir.BlockToolUse, ToolCallID: "e1", ToolName: "edit_file", ToolInput: map[string]any{"path": "e.txt", "target": "alpha", "replacement": "ALPHA"}},
						{Kind: ir.BlockToolUse, ToolCallID: "m1", ToolName: "multi_edit", ToolInput: map[string]any{
							"path": "m.txt",
							"edits": []any{
								map[string]any{"target": "x=1", "replacement": "x=9"},
							},
						}},
					},
					StopReason: "tool_use",
				}, nil
			}
			toolResults = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "handled conflicts"}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "update three files", WorkDir: work, PermissionMode: PermSafe}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1 (write_file): modify w.txt externally BEFORE clicking ApproveOnce.
	st := awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingApproval && s.PendingStepID == s.Steps[0].ID })
	createFile(t, fWrite, "user_newer_w\n")
	if err := b.ResolveApproval(id, st.TurnID, st.PendingStepID, ApproveOnce); err != nil {
		t.Fatal(err)
	}

	// Step 2 (edit_file): modify e.txt externally (even keeping "alpha" present!) BEFORE approving.
	st = awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingApproval && s.PendingStepID == s.Steps[1].ID })
	createFile(t, fEdit, "alpha\nuser_newer_e\n")
	if err := b.ResolveApproval(id, st.TurnID, st.PendingStepID, ApproveOnce); err != nil {
		t.Fatal(err)
	}

	// Step 3 (multi_edit): modify m.txt externally (keeping "x=1" present!) BEFORE approving.
	st = awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingApproval && s.PendingStepID == s.Steps[2].ID })
	createFile(t, fMulti, "x=1\nuser_newer_m\n")
	if err := b.ResolveApproval(id, st.TurnID, st.PendingStepID, ApproveOnce); err != nil {
		t.Fatal(err)
	}

	c := awaitChat(t, b, id, 1, Done)
	for i, step := range c.Last().Reply.Steps {
		if step.Status != StepError || !strings.Contains(step.Error, "modified on disk since approval preview") {
			t.Fatalf("step %d (%s) did not reject TOCTOU conflict: %+v", i, step.ToolName, step)
		}
	}
	if len(toolResults) != 3 {
		t.Fatalf("expected 3 conflict tool results, got %d", len(toolResults))
	}
	for i, blk := range toolResults {
		if !blk.IsError || !strings.Contains(blk.ToolOutput, "modified on disk since approval preview") {
			t.Fatalf("tool result %d missing conflict error: %+v", i, blk)
		}
	}
	// Disk files must retain the newer external contents untouched!
	if raw, _ := os.ReadFile(fWrite); string(raw) != "user_newer_w\n" {
		t.Fatalf("w.txt overwritten despite TOCTOU conflict: %q", string(raw))
	}
	if raw, _ := os.ReadFile(fEdit); string(raw) != "alpha\nuser_newer_e\n" {
		t.Fatalf("e.txt overwritten despite TOCTOU conflict: %q", string(raw))
	}
	if raw, _ := os.ReadFile(fMulti); string(raw) != "x=1\nuser_newer_m\n" {
		t.Fatalf("m.txt overwritten despite TOCTOU conflict: %q", string(raw))
	}
}

func TestHarnessStrictSchemaValidationBlocksMissingParams(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	target := filepath.Join(work, "precious.txt")
	emptyOK := filepath.Join(work, "explicit_empty.txt")
	createFile(t, target, "keep_me_intact\n")

	var callNum atomic.Int32
	var results []ir.ContentBlock
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if callNum.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						// Missing content -> MUST fail!
						{Kind: ir.BlockToolUse, ToolCallID: "w_missing", ToolName: "write_file", ToolInput: map[string]any{"path": "precious.txt"}},
						// Nil content -> MUST fail!
						{Kind: ir.BlockToolUse, ToolCallID: "w_nil", ToolName: "write_file", ToolInput: map[string]any{"path": "precious.txt", "content": nil}},
						// Missing replacement -> MUST fail (never delete target)!
						{Kind: ir.BlockToolUse, ToolCallID: "e_missing", ToolName: "edit_file", ToolInput: map[string]any{"path": "precious.txt", "target": "keep_me_intact"}},
						// multi_edit missing replacement inside edits[0] -> MUST fail!
						{Kind: ir.BlockToolUse, ToolCallID: "me_missing", ToolName: "multi_edit", ToolInput: map[string]any{
							"path":  "precious.txt",
							"edits": []any{map[string]any{"target": "keep_me_intact"}},
						}},
						// Explicit empty string content -> MUST succeed!
						{Kind: ir.BlockToolUse, ToolCallID: "w_empty_ok", ToolName: "write_file", ToolInput: map[string]any{"path": "explicit_empty.txt", "content": ""}},
					},
					StopReason: "tool_use",
				}, nil
			}
			results = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "schema checks done"}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "validate args", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	steps := c.Last().Reply.Steps
	if len(steps) != 5 || len(results) != 5 {
		t.Fatalf("expected 5 steps & results, got %d / %d", len(steps), len(results))
	}
	for i := 0; i < 4; i++ {
		if steps[i].Status != StepError || !results[i].IsError || !strings.Contains(results[i].ToolOutput, "missing required parameter") {
			t.Fatalf("call %d (%s) should fail schema validation: step=%+v result=%+v", i, steps[i].ToolName, steps[i], results[i])
		}
	}
	if steps[4].Status != StepDone || results[4].IsError {
		t.Fatalf("explicit empty string content should succeed: step=%+v result=%+v", steps[4], results[4])
	}
	if raw, _ := os.ReadFile(target); string(raw) != "keep_me_intact\n" {
		t.Fatalf("precious.txt was mutated despite schema validation errors: %q", string(raw))
	}
	if raw, err := os.ReadFile(emptyOK); err != nil || len(raw) != 0 {
		t.Fatalf("explicit_empty.txt not written cleanly: err=%v len=%d", err, len(raw))
	}
}

func TestHarnessOutboundDuplicateAndDeliveryUncertain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mailCalls atomic.Int32
	var callNum atomic.Int32
	var resultsAfterUncertain []ir.ContentBlock
	var resultsAfterDupUncertain []ir.ContentBlock
	var resultsAfterDupSuccess []ir.ContentBlock

	rt := NewRuntime()
	rt.sendMail = func(ctx context.Context, d Delivery, id, text string) error {
		n := mailCalls.Add(1)
		if strings.Contains(text, "ambiguous_msg") {
			// Plain ErrSend (NOT wrapped in noDelivery) => delivery uncertain!
			return ErrSend
		}
		if n > 2 {
			t.Errorf("unexpected duplicate sendMail call #%d for %q", n, text)
		}
		return nil
	}
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch callNum.Add(1) {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "u1",
						ToolName:   "send_notification",
						ToolInput: map[string]any{
							"channel":  "smtp",
							"address":  "alice@example.com",
							"message":  "ambiguous_msg",
							"server":   "smtp.example.com:587",
							"account":  "bot@example.com",
							"password": "secret",
						},
					}},
					StopReason: "tool_use",
				}, nil
			case 2:
				resultsAfterUncertain = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
				// Attempt to automatically retry the exact same outbound message -> MUST be blocked!
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "u2",
						ToolName:   "send_notification",
						ToolInput: map[string]any{
							"channel":  "smtp",
							"address":  "alice@example.com",
							"message":  "ambiguous_msg",
							"server":   "smtp.example.com:587",
							"account":  "bot@example.com",
							"password": "secret",
						},
					}},
					StopReason: "tool_use",
				}, nil
			case 3:
				resultsAfterDupUncertain = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
				// Send a distinct message that succeeds, then immediately try to duplicate it in same batch.
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "s1",
							ToolName:   "send_notification",
							ToolInput: map[string]any{
								"channel":  "smtp",
								"address":  "alice@example.com",
								"message":  "confirmed_msg",
								"server":   "smtp.example.com:587",
								"account":  "bot@example.com",
								"password": "secret",
							},
						},
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "s2",
							ToolName:   "send_notification",
							ToolInput: map[string]any{
								"channel":  "smtp",
								"address":  "alice@example.com",
								"message":  "confirmed_msg",
								"server":   "smtp.example.com:587",
								"account":  "bot@example.com",
								"password": "secret",
							},
						},
					},
					StopReason: "tool_use",
				}, nil
			default:
				resultsAfterDupSuccess = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "outbound checks complete"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "send mail", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Uncertain)
	steps := c.Last().Reply.Steps
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(steps))
	}
	if mailCalls.Load() != 2 {
		t.Fatalf("expected exactly 2 actual mail dispatches (1 ambiguous + 1 succeeded), got %d", mailCalls.Load())
	}
	if !steps[0].DeliveryUncertain || steps[0].Status != StepError {
		t.Fatalf("step 0 should mark DeliveryUncertain=true and StepError: %+v", steps[0])
	}
	if len(resultsAfterUncertain) != 1 || !resultsAfterUncertain[0].IsError || !strings.Contains(resultsAfterUncertain[0].ToolOutput, "DELIVERY_UNCERTAIN") {
		t.Fatalf("model did not receive DELIVERY_UNCERTAIN warning: %+v", resultsAfterUncertain)
	}
	if !steps[1].DeliveryUncertain || steps[1].Status != StepError || len(resultsAfterDupUncertain) != 1 || !strings.Contains(resultsAfterDupUncertain[0].ToolOutput, "DELIVERY_UNCERTAIN") {
		t.Fatalf("duplicate retry after uncertain delivery was not blocked: step=%+v res=%+v", steps[1], resultsAfterDupUncertain)
	}
	if steps[2].Status != StepDone || steps[3].Status != StepError {
		t.Fatalf("expected step 2 done and duplicate step 3 blocked: s2=%+v s3=%+v", steps[2], steps[3])
	}
	if len(resultsAfterDupSuccess) != 2 || !resultsAfterDupSuccess[1].IsError || !strings.Contains(resultsAfterDupSuccess[1].ToolOutput, "DUPLICATE_OUTBOUND_BLOCKED") {
		t.Fatalf("duplicate send after success was not blocked: %+v", resultsAfterDupSuccess)
	}
}

func TestHarnessRunCommandNonZeroAndTimeoutAreStepError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	failCmd := "echo FAIL_DETAIL_42 && exit 7"
	timeoutCmd := "sleep 5"
	if runtime.GOOS == "windows" {
		failCmd = "echo FAIL_DETAIL_42 & exit /b 7"
		timeoutCmd = "ping -n 10 127.0.0.1 >nul"
	}

	var callNum atomic.Int32
	var toolResults []ir.ContentBlock
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if callNum.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "rc_fail", ToolName: "run_command", ToolInput: map[string]any{"command": failCmd}},
						{Kind: ir.BlockToolUse, ToolCallID: "rc_to", ToolName: "run_command", ToolInput: map[string]any{"command": timeoutCmd, "timeout_seconds": 1}},
					},
					StopReason: "tool_use",
				}, nil
			}
			toolResults = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "handled command failures"}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "run failing commands", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	steps := c.Last().Reply.Steps
	if len(steps) != 2 || len(toolResults) != 2 {
		t.Fatalf("expected 2 steps and 2 tool results, got %d / %d", len(steps), len(toolResults))
	}
	if steps[0].Status != StepError || !toolResults[0].IsError || !strings.Contains(steps[0].Output, "FAIL_DETAIL_42") || !strings.Contains(toolResults[0].ToolOutput, "FAIL_DETAIL_42") {
		t.Fatalf("non-zero command must be StepError+IsError with stdout preserved: step=%+v res=%+v", steps[0], toolResults[0])
	}
	if steps[1].Status != StepError || !toolResults[1].IsError || !strings.Contains(toolResults[1].ToolOutput, "timed_out: true") {
		t.Fatalf("timed-out command must be StepError+IsError with timeout output preserved: step=%+v res=%+v", steps[1], toolResults[1])
	}
}

func TestHarnessMaxTokensTruncationStopsWithoutExecutingTools(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var calls atomic.Int32
	rt := NewRuntime()
	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			calls.Add(1)
			cb.OnTextDelta("Truncated answer prefix...")
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{
					{Kind: ir.BlockText, Text: "Truncated answer prefix..."},
					{Kind: ir.BlockToolUse, ToolCallID: "trunc_w", ToolName: "write_file", ToolInput: map[string]any{"path": "should_not_exist.txt", "content": "corrupt"}},
				},
				StopReason: "max_tokens",
				Partial:    true,
			}, nil
		},
	}
	rt.SetSources([]Source{src})

	sink := newLiveSink("th-trunc", "turn-trunc", src.Label, nil, nil)
	broker := newApprovalBroker(nil, nil)
	outcome, err := runHarness(context.Background(), rt, dir, Request{
		Engine:         "m",
		Instruction:    "write something huge",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, src, broker, sink, harnessRunOpts{threadID: "th-trunc", turnID: "turn-trunc", modelLabel: src.Label})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	if !outcome.Partial || outcome.StopReason != "max_tokens" {
		t.Fatalf("expected Partial=true and StopReason=max_tokens, got %+v", outcome)
	}
	if calls.Load() != 1 {
		t.Fatalf("truncated response must stop loop after 1 call, got %d", calls.Load())
	}
	snap := sink.snapshot()
	if !snap.Partial || snap.StopReason != "max_tokens" || snap.Text != "Truncated answer prefix..." || len(snap.Steps) != 0 {
		t.Fatalf("unexpected live snapshot after max_tokens truncation: %+v", snap)
	}
	if _, statErr := os.Stat(filepath.Join(work, "should_not_exist.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("truncated tool call was executed on disk!")
	}
}

func TestHarnessRepeatToolGuardHardBlocksBeforeExecution(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var httpHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
	}))
	defer srv.Close()

	var callNum atomic.Int32
	var thirdResult ir.ContentBlock
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			if n <= 3 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: fmt.Sprintf("p%d", n),
						ToolName:   "ping_local",
						ToolInput:  map[string]any{"q": "same"},
					}},
					StopReason: "tool_use",
				}, nil
			}
			thirdResult = req.Messages[len(req.Messages)-1].Blocks[0]
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "stopped repeating"}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "ping repeatedly",
		WorkDir:        work,
		PermissionMode: PermAuto,
		CustomTools: []CustomToolSpec{{
			ID:          "ct_ping",
			Name:        "ping_local",
			Description: "Ping test server",
			Kind:        "http",
			Method:      "GET",
			URL:         srv.URL + "/ping?q={{q}}",
			Params:      []CustomToolParam{{Name: "q", Required: true}},
			Enabled:     true,
		}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if got := httpHits.Load(); got != 2 {
		t.Fatalf("3rd identical tool call executed despite RepeatToolGuard! httpHits = %d, want 2", got)
	}
	steps := c.Last().Reply.Steps
	if len(steps) != 3 || steps[2].Status != StepError || steps[2].Error != "repeat tool loop blocked" {
		t.Fatalf("expected 3rd step blocked as StepError: %+v", steps)
	}
	if !thirdResult.IsError || !strings.Contains(thirdResult.ToolOutput, "Loop guard:") {
		t.Fatalf("expected IsError tool result with Loop guard guidance, got %+v", thirdResult)
	}
}

func TestHarnessPlanModeToggledDuringApprovalWaitBlocksWrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var callNum atomic.Int32
	var deniedResult ir.ContentBlock
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if callNum.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "w_plan",
						ToolName:   "write_file",
						ToolInput:  map[string]any{"path": "blocked_by_plan.txt", "content": "should not write"},
					}},
					StopReason: "tool_use",
				}, nil
			}
			deniedResult = req.Messages[len(req.Messages)-1].Blocks[0]
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "respected plan mode"}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "write file", WorkDir: work, PermissionMode: PermSafe}, false)
	if err != nil {
		t.Fatal(err)
	}
	st := awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingApproval && len(s.Steps) == 1 })

	// Toggle Plan Mode ON while the approval card is pending!
	if err := b.SetPlanMode(id, true); err != nil {
		t.Fatalf("SetPlanMode(true): %v", err)
	}
	// Approve the pending card -> post-approval Plan Mode check MUST still block execution!
	if err := b.ResolveApproval(id, st.TurnID, st.PendingStepID, ApproveOnce); err != nil {
		t.Fatalf("ResolveApproval: %v", err)
	}

	c := awaitChat(t, b, id, 1, Done)
	if len(c.Last().Reply.Steps) != 1 || c.Last().Reply.Steps[0].Status != StepDenied {
		t.Fatalf("expected step denied after Plan Mode toggle during approval wait: %+v", c.Last().Reply.Steps)
	}
	if !deniedResult.IsError || deniedResult.ToolOutput != planModeBlockMessage {
		t.Fatalf("unexpected tool result after post-approval plan mode block: %+v", deniedResult)
	}
	if _, statErr := os.Stat(filepath.Join(work, "blocked_by_plan.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("write_file executed even though Plan Mode was toggled ON during approval wait!")
	}
}

func TestHarnessLastPromptTokensAndSubagentTokenRollup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, "a.txt"), "hello")

	var mainCalls atomic.Int32
	src := Source{
		ID:    "m",
		Label: "Anthropic · claude-sonnet-4-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "You are a focused read-only subagent") {
				inTok := int64(20_000)
				outTok := int64(2_000)
				if strings.Contains(req.System, `"beta"`) {
					inTok = 15_000
					outTok = 1_500
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "subagent finding"}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: inTok, OutputTokens: outTok},
				}, nil
			}
			switch mainCalls.Add(1) {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "sub_batch",
						ToolName:   "spawn_subagent",
						ToolInput: map[string]any{
							"tasks": []map[string]any{
								{"role": "alpha", "prompt": "check alpha"},
								{"role": "beta", "prompt": "check beta"},
							},
						},
					}},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 10_000, OutputTokens: 500},
				}, nil
			case 2:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "ls_1",
						ToolName:   "list_dir",
						ToolInput:  map[string]any{},
					}},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 14_000, OutputTokens: 600},
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "complete"}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 18_000, OutputTokens: 700},
				}, nil
			}
		},
	}

	rt := NewRuntime()
	rt.SetSources([]Source{src})
	sink := newLiveSink("th-tok", "turn-tok", src.Label, nil, nil)
	broker := newApprovalBroker(nil, nil)

	outcome, err := runHarness(context.Background(), rt, dir, Request{
		Engine:         "m",
		Instruction:    "investigate with subagents",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, src, broker, sink, harnessRunOpts{threadID: "th-tok", turnID: "turn-tok", modelLabel: src.Label})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	snap := sink.snapshot()

	// LastPromptTokens is ONLY the latest parent call's window (18_000), NEVER cumulative (77_000)!
	if outcome.LastPromptTokens != 18_000 || outcome.LastOutputTokens != 700 {
		t.Fatalf("unexpected LastPromptTokens/LastOutputTokens: %+v", outcome)
	}
	if snap.LastPromptTokens != 18_000 || snap.LastOutputTokens != 700 {
		t.Fatalf("unexpected LiveTurnState LastPromptTokens: %+v", snap)
	}
	// Subagent tokens rolled up into Subagent* and cumulative Usage for billing!
	if outcome.SubagentInputTokens != 35_000 || outcome.SubagentOutputTokens != 3_500 {
		t.Fatalf("unexpected subagent token rollup: %+v", outcome)
	}
	if snap.Usage.InputTokens != 77_000 || snap.Usage.OutputTokens != 5_300 {
		t.Fatalf("cumulative billing Usage mismatch: got in=%d out=%d, want 77000 / 5300", snap.Usage.InputTokens, snap.Usage.OutputTokens)
	}
	if len(snap.Steps) < 1 || len(snap.Steps[0].Subagents) != 2 {
		t.Fatalf("missing subagent step metadata: %+v", snap.Steps)
	}
	var sumSubIn, sumSubOut int64
	for _, sr := range snap.Steps[0].Subagents {
		sumSubIn += sr.InputTokens
		sumSubOut += sr.OutputTokens
	}
	if sumSubIn != 35_000 || sumSubOut != 3_500 {
		t.Fatalf("SubagentRun token metadata mismatch: in=%d out=%d", sumSubIn, sumSubOut)
	}
}

func TestHarnessIsCustomPropagationAndTypedOverflowRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, "ok.txt"), "hi")

	var callNum atomic.Int32
	var toolResults []ir.ContentBlock
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch callNum.Add(1) {
			case 1:
				// Return typed *inference.APIError matching inference.ErrContextOverflow -> must retry cleanly!
				return inference.TurnResponse{}, &inference.APIError{
					StatusCode:      400,
					Code:            "context_length_exceeded",
					Message:         "too long",
					ContextOverflow: true,
				}
			case 2:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "cust_ok", ToolName: "read_file", ToolInput: map[string]any{"path": "ok.txt"}, IsCustom: true},
						{Kind: ir.BlockToolUse, ToolCallID: "cust_err", ToolName: "write_file", ToolInput: map[string]any{"path": "ok.txt"}, IsCustom: true}, // missing content -> error
					},
					StopReason: "tool_use",
				}, nil
			default:
				toolResults = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "custom_ok"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "test custom tool and overflow", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if c.Last().Reply.Result != "custom_ok" {
		t.Fatalf("unexpected result: %q (err=%q)", c.Last().Reply.Result, c.Last().Reply.Error)
	}
	if len(toolResults) != 2 || !toolResults[0].IsCustom || !toolResults[1].IsCustom || !toolResults[1].IsError {
		t.Fatalf("IsCustom was not propagated on both success and error BlockToolResult: %+v", toolResults)
	}
}

func TestHarnessSubagentReadImageMultimodalPassthrough(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	imgPath := filepath.Join(work, "sub.png")
	if err := os.WriteFile(imgPath, minimalValidPNG, 0600); err != nil {
		t.Fatal(err)
	}

	var mainCalls atomic.Int32
	var subCalls atomic.Int32
	var sawSubagentImage atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "You are a focused read-only subagent") {
				if subCalls.Add(1) == 1 {
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "sub_img_1",
							ToolName:   "read_image",
							ToolInput:  map[string]any{"path": "sub.png"},
						}},
						StopReason: "tool_use",
					}, nil
				}
				lastMsg := req.Messages[len(req.Messages)-1]
				for _, blk := range lastMsg.Blocks {
					if blk.Kind == ir.BlockImage && blk.MediaType == "image/png" && blk.Filename == "sub.png" && blk.Data != "" {
						sawSubagentImage.Store(true)
					}
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Inspected sub.png"}},
					StopReason: "end_turn",
				}, nil
			}
			if mainCalls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "sp1",
						ToolName:   "spawn_subagent",
						ToolInput: map[string]any{
							"tasks": []map[string]any{
								{"role": "vision_inspector", "prompt": "Read sub.png and describe it"},
							},
						},
					}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Subagent inspected image."}},
				StopReason: "end_turn",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "inspect image via subagent", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 1, Done)
	if !sawSubagentImage.Load() {
		t.Fatal("subagent did not receive ir.BlockImage in its next model request after calling read_image")
	}
}

func TestHarnessSteerRecordedAndJobStartConversationTagged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	sleepCmd := "sleep 30"
	if runtime.GOOS == "windows" {
		sleepCmd = "ping -n 30 127.0.0.1 >nul"
	}

	var calls atomic.Int32
	var mu sync.Mutex
	var steerQueue = []string{"focus on safety first"}
	var appliedSteers []string

	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls.Add(1) {
			case 1:
				// Enqueue a second steer during text generation and start a background job tagged to conv-16.
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "js1",
						ToolName:   "job_start",
						ToolInput:  map[string]any{"command": sleepCmd, "timeout_seconds": 30},
					}},
					StopReason: "tool_use",
				}, nil
			case 2:
				mu.Lock()
				steerQueue = append(steerQueue, "also check edge cases")
				mu.Unlock()
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "initial draft"}},
					StopReason: "end_turn",
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "final with steers"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}

	rt := NewRuntime()
	defer rt.Close()
	rt.SetSources([]Source{src})
	sink := newLiveSink("conv-job-16", "turn-1", src.Label, nil, nil)
	broker := newApprovalBroker(nil, nil)

	outcome, err := runHarness(context.Background(), rt, dir, Request{
		Engine:         "m",
		Instruction:    "start job and listen for steers",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, src, broker, sink, harnessRunOpts{
		threadID:   "conv-job-16",
		turnID:     "turn-1",
		modelLabel: src.Label,
		steerFn: func() []string {
			mu.Lock()
			defer mu.Unlock()
			out := slices.Clone(steerQueue)
			steerQueue = nil
			return out
		},
		onSteerApplied: func(msg string) {
			appliedSteers = append(appliedSteers, msg)
		},
	})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	wantSteers := []string{"focus on safety first", "also check edge cases"}
	if !slices.Equal(outcome.SteeredMessages, wantSteers) {
		t.Fatalf("outcome.SteeredMessages = %v, want %v", outcome.SteeredMessages, wantSteers)
	}
	if !slices.Equal(appliedSteers, wantSteers) {
		t.Fatalf("onSteerApplied = %v, want %v", appliedSteers, wantSteers)
	}
	if !slices.Equal(sink.snapshot().SteeredMessages, wantSteers) {
		t.Fatalf("LiveTurnState.SteeredMessages = %v, want %v", sink.snapshot().SteeredMessages, wantSteers)
	}

	// Verify job_start tagged the job with conv-job-16 so StopByConversation stops it cleanly!
	if stopped := rt.Jobs().StopByConversation("conv-job-16"); stopped != 1 {
		t.Fatalf("StopByConversation(conv-job-16) = %d, want 1", stopped)
	}
}

func TestHarnessScheduledModeBlocksExternalDeliveryTools(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var advertised []string
	var mailCalls atomic.Int32
	var browserCalls atomic.Int32
	var toolResults []ir.ContentBlock
	var callNum atomic.Int32

	rt := NewRuntime()
	rt.sendMail = func(ctx context.Context, d Delivery, id, text string) error {
		mailCalls.Add(1)
		return nil
	}
	rt.browser = func(ctx context.Context, w Web, body string, submit bool, expected ...string) (page, error) {
		browserCalls.Add(1)
		return page{Origin: w.URL, Text: "ok", Action: w.URL, FormHash: "h"}, nil
	}
	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if callNum.Add(1) == 1 {
				for _, td := range req.Tools {
					advertised = append(advertised, td.Name)
				}
				// Hallucinate calls to all 3 blocked scheduled-mode tools.
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "sn1",
							ToolName:   "send_notification",
							ToolInput: map[string]any{
								"channel":  "smtp",
								"address":  "alice@example.com",
								"message":  "bypass",
								"server":   "smtp.example.com:587",
								"account":  "bot@example.com",
								"password": "secret",
							},
						},
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "sf1",
							ToolName:   "submit_web_form",
							ToolInput: map[string]any{
								"url":    "https://example.com/form",
								"fields": map[string]any{"name": "alice"},
							},
						},
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "ps1",
							ToolName:   "propose_schedule",
							ToolInput: map[string]any{
								"title":       "Loop",
								"instruction": "Loop forever",
								"repeat":      "daily",
								"hour":        9,
							},
						},
					},
					StopReason: "tool_use",
				}, nil
			}
			toolResults = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Deliverable text for scheduler pipeline."}},
				StopReason: "end_turn",
			}, nil
		},
	}
	rt.SetSources([]Source{src})

	sink := newLiveSink("sched-1", "turn-1", src.Label, nil, nil)
	broker := newApprovalBroker(nil, nil)
	_, err := runHarness(context.Background(), rt, dir, Request{
		Engine:         "m",
		Instruction:    "generate morning brief",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, src, broker, sink, harnessRunOpts{
		threadID:      "sched-1",
		turnID:        "turn-1",
		modelLabel:    src.Label,
		scheduledMode: true,
	})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	for _, blocked := range []string{"send_notification", "submit_web_form", "propose_schedule"} {
		if slices.Contains(advertised, blocked) {
			t.Fatalf("scheduledMode must not advertise %q in req.Tools: %v", blocked, advertised)
		}
	}
	if !slices.Contains(advertised, "read_file") || !slices.Contains(advertised, "list_dir") {
		t.Fatalf("scheduledMode dropped normal read tools: %v", advertised)
	}
	if mailCalls.Load() != 0 || browserCalls.Load() != 0 {
		t.Fatalf("scheduledMode executed blocked external side effects: mail=%d browser=%d", mailCalls.Load(), browserCalls.Load())
	}
	if len(toolResults) != 3 {
		t.Fatalf("expected 3 rejected tool results, got %d", len(toolResults))
	}
	for i, blk := range toolResults {
		if !blk.IsError || !strings.Contains(blk.ToolOutput, "scheduled task execution") {
			t.Fatalf("hallucinated scheduled tool %d not rejected with pipeline guidance: %+v", i, blk)
		}
	}
	for i, st := range sink.snapshot().Steps {
		if st.Status != StepError {
			t.Fatalf("step %d should be StepError: %+v", i, st)
		}
	}
}

func TestHarnessCrossTurnOutboundLedgerAndDeliveryUncertainOutcome(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mailCalls atomic.Int32
	rt := NewRuntime()
	rt.sendMail = func(ctx context.Context, d Delivery, id, text string) error {
		mailCalls.Add(1)
		if strings.Contains(text, "uncertain_payload") {
			return ErrSend
		}
		return nil
	}

	makeMailBlock := func(callID, msg string) ir.ContentBlock {
		return ir.ContentBlock{
			Kind:       ir.BlockToolUse,
			ToolCallID: callID,
			ToolName:   "send_notification",
			ToolInput: map[string]any{
				"channel":  "smtp",
				"address":  "alice@example.com",
				"message":  msg,
				"server":   "smtp.example.com:587",
				"account":  "bot@example.com",
				"password": "secret",
			},
		}
	}

	// Turn 1: one uncertain delivery + one confirmed delivery.
	var t1Calls atomic.Int32
	src1 := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if t1Calls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						makeMailBlock("u1", "uncertain_payload"),
						makeMailBlock("s1", "delivered_payload"),
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn 1 finished"}},
				StopReason: "end_turn",
			}, nil
		},
	}
	rt.SetSources([]Source{src1})

	sink1 := newLiveSink("th-out", "turn-1", src1.Label, nil, nil)
	out1, err := runHarness(context.Background(), rt, dir, Request{
		Engine: "m", Instruction: "send", WorkDir: work, PermissionMode: PermAuto,
	}, src1, newApprovalBroker(nil, nil), sink1, harnessRunOpts{
		threadID: "th-out", turnID: "turn-1", modelLabel: src1.Label,
	})
	if err != nil {
		t.Fatalf("turn 1 error = %v", err)
	}
	if !out1.DeliveryUncertain {
		t.Fatal("expected outcome1.DeliveryUncertain = true")
	}
	if len(out1.OutboundAttempts) != 2 {
		t.Fatalf("expected 2 recorded outbound attempts, got %+v", out1.OutboundAttempts)
	}
	if out1.OutboundAttempts[0].Status != OutboundStatusUncertain || out1.OutboundAttempts[1].Status != OutboundStatusSent {
		t.Fatalf("unexpected attempt statuses: %+v", out1.OutboundAttempts)
	}
	if mailCalls.Load() != 2 {
		t.Fatalf("turn 1 mailCalls = %d, want 2", mailCalls.Load())
	}

	// Turn 2 (e.g. regenerate or follow-up after app restart): seeded with out1.OutboundAttempts.
	// Attempting to resend BOTH payloads MUST be blocked with ZERO actual sendMail calls!
	var t2Calls atomic.Int32
	var t2Results []ir.ContentBlock
	src2 := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if t2Calls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						makeMailBlock("u2", "uncertain_payload"),
						makeMailBlock("s2", "delivered_payload"),
					},
					StopReason: "tool_use",
				}, nil
			}
			t2Results = slices.Clone(req.Messages[len(req.Messages)-1].Blocks)
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn 2 blocked duplicates"}},
				StopReason: "end_turn",
			}, nil
		},
	}
	rt.SetSources([]Source{src2})
	sink2 := newLiveSink("th-out", "turn-2", src2.Label, nil, nil)
	out2, err := runHarness(context.Background(), rt, dir, Request{
		Engine: "m", Instruction: "retry", WorkDir: work, PermissionMode: PermAuto,
	}, src2, newApprovalBroker(nil, nil), sink2, harnessRunOpts{
		threadID:      "th-out",
		turnID:        "turn-2",
		modelLabel:    src2.Label,
		priorOutbound: out1.OutboundAttempts,
	})
	if err != nil {
		t.Fatalf("turn 2 error = %v", err)
	}
	if mailCalls.Load() != 2 {
		t.Fatalf("cross-turn duplicate outbound executed! mailCalls = %d, want 2", mailCalls.Load())
	}
	if !out2.DeliveryUncertain {
		t.Fatal("expected outcome2.DeliveryUncertain = true when uncertain attempt blocked")
	}
	if len(t2Results) != 2 ||
		!t2Results[0].IsError || !strings.Contains(t2Results[0].ToolOutput, "DELIVERY_UNCERTAIN") ||
		!t2Results[1].IsError || !strings.Contains(t2Results[1].ToolOutput, "DUPLICATE_OUTBOUND_BLOCKED") {
		t.Fatalf("unexpected turn 2 duplicate-block tool results: %+v", t2Results)
	}
}

func assertValidToolPairingInvariants(t *testing.T, label string, msgs []ir.CanonicalMessage) {
	t.Helper()
	if len(msgs) == 0 {
		t.Fatalf("%s: retained messages empty", label)
	}
	if msgs[0].Role != "user" {
		t.Fatalf("%s: first message role = %q, want user", label, msgs[0].Role)
	}
	for _, blk := range msgs[0].Blocks {
		if blk.Kind == ir.BlockToolResult {
			t.Fatalf("%s: first message contains orphan BlockToolResult %+v", label, blk)
		}
	}
	for i, m := range msgs {
		for _, blk := range m.Blocks {
			if blk.Kind == ir.BlockToolResult {
				if i == 0 || msgs[i-1].Role != "assistant" {
					t.Fatalf("%s: msg[%d] has orphan BlockToolResult %q without preceding assistant", label, i, blk.ToolCallID)
				}
				foundUse := false
				for _, pb := range msgs[i-1].Blocks {
					if (pb.Kind == ir.BlockToolUse || pb.Kind == ir.BlockCustomTool) && pb.ToolCallID == blk.ToolCallID {
						foundUse = true
						break
					}
				}
				if !foundUse {
					t.Fatalf("%s: msg[%d] BlockToolResult %q has no matching BlockToolUse in msg[%d]", label, i, blk.ToolCallID, i-1)
				}
			}
			if blk.Kind == ir.BlockToolUse || blk.Kind == ir.BlockCustomTool {
				if i+1 >= len(msgs) || msgs[i+1].Role != "user" {
					t.Fatalf("%s: msg[%d] has dangling BlockToolUse %q without following user tool_result", label, i, blk.ToolCallID)
				}
				foundRes := false
				for _, nb := range msgs[i+1].Blocks {
					if nb.Kind == ir.BlockToolResult && nb.ToolCallID == blk.ToolCallID {
						foundRes = true
						break
					}
				}
				if !foundRes {
					t.Fatalf("%s: msg[%d] BlockToolUse %q has no matching BlockToolResult in msg[%d]", label, i, blk.ToolCallID, i+1)
				}
			}
		}
	}
}

func TestHarnessContextOverflowPruningPreservesToolPairs(t *testing.T) {
	t.Parallel()

	// Case 1: Single turn with 6 consecutive tool call/result pairs (the exact shape
	// where mechanical len/2 dropping left an orphan BlockToolResult at index 0!).
	chain := []ir.CanonicalMessage{
		{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ANCHOR_TASK_PROMPT"}}},
	}
	for i := 1; i <= 6; i++ {
		cid := fmt.Sprintf("call_%d", i)
		chain = append(chain,
			ir.CanonicalMessage{
				Role:   "assistant",
				Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: cid, ToolName: "read_file"}},
			},
			ir.CanonicalMessage{
				Role:   "user",
				Blocks: []ir.ContentBlock{{Kind: ir.BlockToolResult, ToolCallID: cid, ToolName: "read_file", ToolOutput: fmt.Sprintf("res_%d", i)}},
			},
		)
	}
	pruned, _, ok := pruneMessagesForOverflow(chain, 0)
	if !ok || len(pruned) >= len(chain) {
		t.Fatalf("expected tool chain to prune cleanly: ok=%v len=%d orig=%d", ok, len(pruned), len(chain))
	}
	assertValidToolPairingInvariants(t, "tool-chain", pruned)
	if pruned[0].Blocks[0].Text != "ANCHOR_TASK_PROMPT" {
		t.Fatalf("anchor prompt lost during pruning: %+v", pruned[0])
	}
	// Latest tool result call_6 must be preserved.
	last := pruned[len(pruned)-1]
	if last.Blocks[0].ToolCallID != "call_6" {
		t.Fatalf("expected latest tool result call_6 preserved, got %+v", last)
	}

	// Case 2: Prior Q&A turns + anchor prompt + multi-tool-call pairs.
	mixed := []ir.CanonicalMessage{
		{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "prior_q1"}}},
		{Role: "assistant", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "prior_a1"}}},
		{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "prior_q2"}}},
		{Role: "assistant", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "prior_a2"}}},
		{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "CURRENT_ANCHOR"}}},
		{Role: "assistant", Blocks: []ir.ContentBlock{
			{Kind: ir.BlockToolUse, ToolCallID: "m1a", ToolName: "list_dir"},
			{Kind: ir.BlockToolUse, ToolCallID: "m1b", ToolName: "read_file"},
		}},
		{Role: "user", Blocks: []ir.ContentBlock{
			{Kind: ir.BlockToolResult, ToolCallID: "m1a", ToolName: "list_dir", ToolOutput: "dir"},
			{Kind: ir.BlockToolResult, ToolCallID: "m1b", ToolName: "read_file", ToolOutput: "file"},
		}},
		{Role: "assistant", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "m2", ToolName: "read_file"}}},
		{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockToolResult, ToolCallID: "m2", ToolName: "read_file", ToolOutput: "file2"}}},
	}
	prunedMixed, _, okMixed := pruneMessagesForOverflow(mixed, 4)
	if !okMixed || len(prunedMixed) >= len(mixed) {
		t.Fatalf("expected mixed messages to prune: ok=%v len=%d orig=%d", okMixed, len(prunedMixed), len(mixed))
	}
	assertValidToolPairingInvariants(t, "mixed", prunedMixed)

	// Case 3: End-to-end runHarness overflow mid-tool-chain -> retried req.Messages has ZERO orphan BlockToolResult!
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, "x.txt"), "short")
	var stepNo atomic.Int32
	var retriedMsgs []ir.CanonicalMessage
	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := stepNo.Add(1)
			switch n {
			case 1, 2:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: fmt.Sprintf("tc_%d", n), ToolName: "read_file", ToolInput: map[string]any{"path": "x.txt"}}},
					StopReason: "tool_use",
				}, nil
			case 3:
				return inference.TurnResponse{}, inference.ErrContextOverflow
			default:
				retriedMsgs = slices.Clone(req.Messages)
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "recovered_ok"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}
	rt := NewRuntime()
	rt.SetSources([]Source{src})
	sink := newLiveSink("th-ov", "turn-ov", src.Label, nil, nil)
	_, err := runHarness(context.Background(), rt, dir, Request{
		Engine: "m", Instruction: "anchor", WorkDir: work, PermissionMode: PermAuto,
	}, src, newApprovalBroker(nil, nil), sink, harnessRunOpts{threadID: "th-ov", turnID: "turn-ov", modelLabel: src.Label})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	assertValidToolPairingInvariants(t, "e2e-overflow-retry", retriedMsgs)
}

func TestHarnessContextOverflowRetryRollsBackStreamedPartialOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	createFile(t, filepath.Join(work, "a.txt"), "ok")

	var callNum atomic.Int32
	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch callNum.Add(1) {
			case 1:
				// Iteration 1 succeeds and emits valid initial thinking/text + a tool call.
				cb.OnThinkingDelta("VALID_ITER1_THINK")
				cb.OnTextDelta("VALID_ITER1_TEXT")
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockThinking, Thinking: "VALID_ITER1_THINK"},
						{Kind: ir.BlockText, Text: "VALID_ITER1_TEXT"},
						{Kind: ir.BlockToolUse, ToolCallID: "r1", ToolName: "read_file", ToolInput: map[string]any{"path": "a.txt"}},
					},
					StopReason: "tool_use",
				}, nil
			case 2:
				// Iteration 2 attempt 1 streams partial garbage + ghost tool start, then hits context overflow!
				cb.OnThinkingDelta("GARBAGE_OVERFLOW_THINK")
				cb.OnTextDelta("GARBAGE_OVERFLOW_TEXT")
				cb.OnToolCallStart("ghost_call", "list_dir")
				return inference.TurnResponse{Partial: true}, inference.ErrContextOverflow
			default:
				// Iteration 2 retry succeeds with clean text & thinking!
				cb.OnThinkingDelta("CLEAN_RETRY_THINK")
				cb.OnTextDelta("CLEAN_RETRY_ANSWER")
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockThinking, Thinking: "CLEAN_RETRY_THINK"},
						{Kind: ir.BlockText, Text: "CLEAN_RETRY_ANSWER"},
					},
					StopReason: "end_turn",
				}, nil
			}
		},
	}

	rt := NewRuntime()
	rt.SetSources([]Source{src})
	sink := newLiveSink("th-rb", "turn-rb", src.Label, nil, nil)
	_, err := runHarness(context.Background(), rt, dir, Request{
		Engine: "m", Instruction: "check a.txt", WorkDir: work, PermissionMode: PermAuto,
	}, src, newApprovalBroker(nil, nil), sink, harnessRunOpts{threadID: "th-rb", turnID: "turn-rb", modelLabel: src.Label})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}

	snap := sink.snapshot()
	if strings.Contains(snap.Text, "GARBAGE_OVERFLOW_TEXT") || strings.Contains(snap.Thinking, "GARBAGE_OVERFLOW_THINK") {
		t.Fatalf("leaked partial output from failed overflow attempt survived retry: text=%q thinking=%q", snap.Text, snap.Thinking)
	}
	if !strings.Contains(snap.Text, "VALID_ITER1_TEXT") || !strings.Contains(snap.Text, "CLEAN_RETRY_ANSWER") {
		t.Fatalf("expected valid iter1 + clean retry answer, got %q", snap.Text)
	}
	if !strings.Contains(snap.Thinking, "VALID_ITER1_THINK") || !strings.Contains(snap.Thinking, "CLEAN_RETRY_THINK") {
		t.Fatalf("expected valid iter1 + clean retry thinking, got %q", snap.Thinking)
	}
	if len(snap.Steps) != 1 || snap.Steps[0].CallID != "r1" {
		t.Fatalf("ghost tool step from failed overflow attempt survived rollback: %+v", snap.Steps)
	}
}

func TestHarnessSubagentMaxTokensTruncationIsStepError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mainCalls atomic.Int32
	var parentToolResult ir.ContentBlock
	src := Source{
		ID:    "m",
		Label: "Anthropic · claude-sonnet-4-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "You are a focused read-only subagent") {
				cb.OnTextDelta("partial subagent analysis before cutoff")
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "partial subagent analysis before cutoff"}},
					StopReason: "max_tokens",
					Partial:    true,
					Usage:      ir.Usage{InputTokens: 2000, OutputTokens: 4096},
				}, nil
			}
			if mainCalls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "sub_trunc",
						ToolName:   "spawn_subagent",
						ToolInput: map[string]any{
							"tasks": []map[string]any{{"role": "analyst", "prompt": "write very long report"}},
						},
					}},
					StopReason: "tool_use",
				}, nil
			}
			parentToolResult = req.Messages[len(req.Messages)-1].Blocks[0]
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Handled truncated subagent."}},
				StopReason: "end_turn",
			}, nil
		},
	}

	rt := NewRuntime()
	rt.SetSources([]Source{src})
	sink := newLiveSink("th-subtrunc", "turn-subtrunc", src.Label, nil, nil)
	_, err := runHarness(context.Background(), rt, dir, Request{
		Engine: "m", Instruction: "delegate long analysis", WorkDir: work, PermissionMode: PermAuto,
	}, src, newApprovalBroker(nil, nil), sink, harnessRunOpts{threadID: "th-subtrunc", turnID: "turn-subtrunc", modelLabel: src.Label})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}

	snap := sink.snapshot()
	if len(snap.Steps) != 1 || len(snap.Steps[0].Subagents) != 1 {
		t.Fatalf("unexpected subagent step: %+v", snap.Steps)
	}
	step := snap.Steps[0]
	sub := step.Subagents[0]
	if sub.Status != StepError {
		t.Fatalf("truncated subagent Status = %q, want %q (must NEVER be StepDone)", sub.Status, StepError)
	}
	if sub.Error != "max_tokens: subagent output truncated" {
		t.Fatalf("truncated subagent Error = %q, want %q", sub.Error, "max_tokens: subagent output truncated")
	}
	if !strings.HasPrefix(sub.Output, "[TRUNCATED: max_tokens]") || !strings.Contains(sub.Output, "partial subagent analysis before cutoff") {
		t.Fatalf("truncated subagent Output missing prefix/partial body: %q", sub.Output)
	}
	if step.Status != StepError {
		t.Fatalf("parent spawn_subagent step Status = %q, want %q", step.Status, StepError)
	}
	if !parentToolResult.IsError || !strings.Contains(parentToolResult.ToolOutput, "max_tokens") || !strings.Contains(parentToolResult.ToolOutput, "[TRUNCATED: max_tokens]") {
		t.Fatalf("parent model did not receive IsError truncation report: %+v", parentToolResult)
	}
}

func TestHarnessLateSteerDrainedBeforeNormalExit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var calls atomic.Int32
	var steerCalls atomic.Int32
	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			if n == 1 {
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "initial answer"}},
					StopReason: "end_turn",
				}, nil
			}
			last := extractBlocksText(req.Messages[len(req.Messages)-1].Blocks)
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "revised: " + last}},
				StopReason: "end_turn",
			}, nil
		},
	}
	rt := NewRuntime()
	rt.SetSources([]Source{src})
	sink := newLiveSink("th-steer", "turn-steer", src.Label, nil, nil)
	outcome, err := runHarness(context.Background(), rt, dir, Request{
		Engine: "m", Instruction: "draft", WorkDir: work, PermissionMode: PermAuto, MaxSteps: 4,
	}, src, newApprovalBroker(nil, nil), sink, harnessRunOpts{
		threadID:   "th-steer",
		turnID:     "turn-steer",
		modelLabel: src.Label,
		steerFn: func() []string {
			// Call 1: top of iter 0 -> empty.
			// Call 2: pre-Stop-hook check on iter 0 -> empty.
			// Call 3: final pre-exit steer drain on iter 0 -> late steer arrives!
			if steerCalls.Add(1) == 3 {
				return []string{"add security checklist"}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected late steer before exit to trigger 2nd LLM iteration, got %d calls", calls.Load())
	}
	if !slices.Equal(outcome.SteeredMessages, []string{"add security checklist"}) {
		t.Fatalf("unexpected outcome.SteeredMessages: %v", outcome.SteeredMessages)
	}
	if !strings.Contains(sink.snapshot().Text, "add security checklist") {
		t.Fatalf("final text did not incorporate late steer: %q", sink.snapshot().Text)
	}
}

func TestOverflowRetainsCurrentInstructionAndSteer(t *testing.T) {
	t.Parallel()
	var msgs []ir.CanonicalMessage
	for i, body := range []string{"prior", "prior answer", "original goal", "in progress", "[Mid-turn user guidance]: continue"} {
		role := "user"
		if i%2 != 0 {
			role = "assistant"
		}
		msgs = append(msgs, ir.CanonicalMessage{Role: role, Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: body}}})
	}
	out, idx, ok := pruneMessagesForOverflow(msgs, 2)
	if !ok || idx != 0 || len(out) != 3 || out[idx].Blocks[0].Text != "original goal" || !strings.Contains(out[2].Blocks[0].Text, "continue") {
		t.Fatalf("goal lost: %+v", out)
	}
	again, _, _ := pruneMessagesForOverflow(out, idx)
	if len(again) == 0 || again[0].Blocks[0].Text != "original goal" {
		t.Fatal("repeat overflow lost original")
	}
}
