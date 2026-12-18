package assistant

import (
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

type scheduleFixtureClient struct{ calls atomic.Int32 }

func (*scheduleFixtureClient) ensureInitialized(context.Context) (string, string, error) {
	return "", "", nil
}
func (f *scheduleFixtureClient) call(ctx context.Context, method string, args any) (json.RawMessage, error) {
	if method != "tools/call" {
		return nil, ErrInvalid
	}
	f.calls.Add(1)
	return json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`), nil
}
func (*scheduleFixtureClient) close() error { return nil }
func (*scheduleFixtureClient) isDead() bool { return false }

func TestScheduledToolPermissions(t *testing.T) {
	t.Parallel()
	rt := NewRuntime()
	spec := CustomToolSpec{Name: "archive_report", Description: "Archive a report", Enabled: true, Kind: "http", Method: "POST", URL: "https://example.org/report"}
	q := Request{Engine: "m", Instruction: "report", Chat: true, PermissionMode: PermAuto, CustomTools: []CustomToolSpec{spec}, AllowCLIDelegate: true}
	tc := newToolContext(rt, t.TempDir(), q, Source{}, false, nil)
	tc.scheduledMode = true
	blocked := []string{"run_command", "delegate_cli", "job_start", "job_kill", "mcp_report", "archive_report", "send_notification", "submit_web_form", "propose_schedule"}
	for _, d := range harnessToolDefs(tc) {
		if slices.Contains(blocked, d.Name) {
			t.Fatalf("advertised %s", d.Name)
		}
	}
	for _, name := range blocked {
		if tc.scheduleAllows(name) {
			t.Fatal("allowed", name)
		}
		if _, err := prepareToolCall(context.Background(), tc, name, nil); err == nil {
			t.Fatal("unsafe execution", name)
		}
	}
	opts := rt.ScheduleToolOptions(context.Background(), q)
	i := slices.IndexFunc(opts, func(g ScheduledTool) bool { return g.Name == spec.Name })
	if i < 0 {
		t.Fatal("missing opt-in", opts)
	}
	q.ScheduledTools = []ScheduledTool{opts[i]}
	tc = newToolContext(rt, t.TempDir(), q, Source{}, false, nil)
	tc.scheduledMode = true
	if !tc.scheduleAllows(spec.Name) || tc.scheduleAllows("run_command") {
		t.Fatal("grant did not apply to exactly one tool")
	}
	q.CustomTools[0].URL = "https://example.org/changed"
	tc = newToolContext(rt, t.TempDir(), q, Source{}, false, nil)
	tc.scheduledMode = true
	if tc.scheduleAllows(spec.Name) || !errors.Is(q.Validate(), ErrScope) {
		t.Fatal("stale grant")
	}
}

func TestScheduledMCPGrantGraceAndStop(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"default", "stale", "stop", "allow"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			rt := NewRuntime()
			f := &scheduleFixtureClient{}
			const name = "mcp_local_archive"
			b := rt.mcp
			b.order = []string{"local"}
			b.entries["local"] = mcpServerEntry{ID: "local", Fingerprint: "one"}
			b.clients["local"] = f
			b.cachedTools = []MCPToolInfo{{ServerID: "local", ToolName: "archive", FullName: name, InputSchema: map[string]any{"type": "object"}}}
			b.toolRoutes[name] = mcpToolRoute{ServerID: "local", ToolName: "archive"}
			b.cacheExpiresAt = time.Now().Add(time.Hour)
			b.cacheGen = b.generation
			var n atomic.Int32
			var exposed atomic.Bool
			rt.SetSources([]Source{{ID: "m", Label: "model", RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if n.Add(1) == 1 {
					for _, def := range req.Tools {
						if def.Name == name {
							exposed.Store(true)
						}
					}
					return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolName: name, ToolCallID: "call", ToolInput: map[string]any{}}}, StopReason: "tool_use"}, nil
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}}, StopReason: "end_turn"}, nil
			}}})
			q := Request{Engine: "m", Instruction: "report", Chat: true, PermissionMode: PermAuto}
			if mode != "default" {
				for _, g := range rt.ScheduleToolOptions(context.Background(), q) {
					if g.Name == name {
						q.ScheduledTools = []ScheduledTool{g}
					}
				}
				if len(q.ScheduledTools) == 0 {
					t.Fatal("no MCP option")
				}
			}
			if mode == "stale" {
				b.entries["local"] = mcpServerEntry{ID: "local", Fingerprint: "changed"}
			}
			svc := testOpen(t, root, rt)
			svc.mu.Lock()
			if mode != "stop" {
				svc.grace = 10 * time.Millisecond
			}
			svc.mu.Unlock()
			id, err := svc.Create(q)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "stop" {
				task := await(t, svc, id, Grace)
				if task.Current.ActiveTool != name || f.calls.Load() != 0 {
					t.Fatal("called before grace finished")
				}
				issue(t, svc, task, Stop)
				await(t, svc, id, Canceled)
			} else {
				task := await(t, svc, id, Done)
				if mode == "allow" && !slices.ContainsFunc(task.Current.Log, func(e Event) bool { return e.Phase == Applying && e.Detail == name }) {
					t.Fatal("missing applying checkpoint")
				}
			}
			if exposed.Load() != (mode == "allow" || mode == "stop") {
				t.Fatalf("bad tool visibility, %v", exposed.Load())
			}
			if (mode == "allow" && f.calls.Load() != 1) || (mode != "allow" && f.calls.Load() != 0) {
				t.Fatalf("unexpected calls %d", f.calls.Load())
			}
		})
	}
}

func TestConfirmLiveProposalDurableBeforeCompletion(t *testing.T) {
	t.Parallel()
	dir, work := t.TempDir(), t.TempDir()
	rt := NewRuntime()
	started, release := make(chan struct{}), make(chan struct{})
	var seq atomic.Int32
	rt.SetSources([]Source{{ID: "m", Label: "m", RunTurn: func(ctx context.Context, q inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
		if seq.Add(1) == 1 {
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "p", ToolName: "propose_schedule", ToolInput: map[string]any{"title": "Report", "instruction": "Write report", "repeat": "daily", "hour": 9, "minute": 15}}}, StopReason: "tool_use"}, nil
		}
		close(started)
		select {
		case <-ctx.Done():
			return inference.TurnResponse{}, ctx.Err()
		case <-release:
		}
		return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}}, StopReason: "end_turn"}, nil
	}}})
	svc := testOpen(t, dir, rt)
	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Instruction: "schedule", Engine: "m", PermissionMode: PermAuto, WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no proposal")
	}
	live := awaitLive(t, b, id, func(st LiveTurnState) bool { return len(st.Steps) > 0 && st.Steps[0].ScheduleProposal != nil })
	if live.Steps[0].ScheduleProposal.WorkDir != work {
		t.Fatal("scope missing from preview")
	}
	original := b.disk.root
	blocker := filepath.Join(dir, "blocked")
	if err = os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.disk.root = blocker
	b.mu.Unlock()
	_, err = b.ConfirmScheduleProposal(id, live.TurnID, live.Steps[0].ID, svc, nil)
	b.mu.Lock()
	b.disk.root = original
	b.mu.Unlock()
	if !errors.Is(err, ErrStore) || len(svc.Snapshot().Tasks) != 0 {
		t.Fatalf("orphan after chat store failure: %v", err)
	}
	policy := Request{PermissionMode: PermSafe, PlanMode: true}
	tid, err := b.ConfirmScheduleWithExecution(id, live.TurnID, live.Steps[0].ID, svc, nil, nil, &policy)
	if err != nil {
		t.Fatal(err)
	}
	task := svc.Snapshot().Tasks[0]
	if task.PendingConfirmation || task.ID != tid || task.Request.PermissionMode != PermSafe || !task.Request.PlanMode || task.Request.WorkDir != work || !svc.disk.hasConfirmedProposal(task) {
		t.Fatal("task not durably linked to card")
	}
	close(release)
	done := awaitChat(t, b, id, 1, Done)
	if done.Last().Reply.Steps[0].ScheduleProposal.TaskID != tid || !svc.disk.hasConfirmedProposal(task) {
		t.Fatal("approval overwritten by late final snapshot")
	}
	if err = svc.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	task.PendingConfirmation = true
	task.Paused = true
	if err = svc.disk.put(task); err != nil {
		t.Fatal(err)
	}
	resumed := testOpen(t, dir, rt)
	if got := resumed.Snapshot().Tasks; len(got) != 1 || got[0].PendingConfirmation || got[0].Paused {
		t.Fatal("pending committed task not recovered")
	}
}
