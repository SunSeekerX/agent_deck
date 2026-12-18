package assistant

import (
	"context"
	"encoding/json"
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

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"github.com/google/uuid"
)

// minimalValidPNG is a valid 1x1 transparent PNG payload (passes magic-byte check).
var minimalValidPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
	0x89, 0x00, 0x00, 0x00, 0x0A, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
	0x42, 0x60, 0x82,
}

func TestDSHUnlimitedContextSpillRepeatGuardAndOverflowRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	// Create a >30 KiB text file so read_file exceeds DefaultSpillThresholdBytes (24 KiB).
	var bigBuf strings.Builder
	for i := 1; i <= 600; i++ {
		fmt.Fprintf(&bigBuf, "line_%04d: %s\n", i, strings.Repeat("A", 50))
	}
	bigFile := filepath.Join(work, "large_log.txt")
	if err := os.WriteFile(bigFile, []byte(bigBuf.String()), 0600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var sawSpillNotice bool
	var sawLoopGuardReminder bool
	var overflowTriggered atomic.Bool
	var overflowRetrySucceeded atomic.Bool
	var callNum atomic.Int32
	var lastMsgCount atomic.Int32

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Anthropic · claude-sonnet-4-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			lastMsgCount.Store(int32(len(req.Messages)))
			// Only run the spill + repeat + overflow sequence on the final test turn.
			lastUserText := ""
			for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
				if blk.Kind == ir.BlockText {
					lastUserText += blk.Text
				}
			}
			if strings.HasPrefix(lastUserText, "warmup_") {
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "ack_" + lastUserText}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 200, OutputTokens: 20},
				}, nil
			}

			n := callNum.Add(1)
			switch n {
			case 1:
				// Call read_file on large_log.txt (triggers SpillToolOutput > 24 KiB).
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "spill_1",
						ToolName:   "read_file",
						ToolInput:  map[string]any{"path": "large_log.txt"},
					}},
					StopReason: "tool_use",
				}, nil
			case 2:
				// Verify spill notice was returned inline, then start repeating identical list_dir calls (1/3).
				for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
					if blk.Kind == ir.BlockToolResult && strings.Contains(blk.ToolOutput, "full output saved to") {
						mu.Lock()
						sawSpillNotice = true
						mu.Unlock()
					}
				}
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "rep_1",
						ToolName:   "list_dir",
						ToolInput:  map[string]any{"path": work},
					}},
					StopReason: "tool_use",
				}, nil
			case 3:
				// Repeat identical list_dir (2/3).
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "rep_2",
						ToolName:   "list_dir",
						ToolInput:  map[string]any{"path": work},
					}},
					StopReason: "tool_use",
				}, nil
			case 4:
				// Repeat identical list_dir (3/3 -> must trigger RepeatToolGuard reminder!).
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "rep_3",
						ToolName:   "list_dir",
						ToolInput:  map[string]any{"path": work},
					}},
					StopReason: "tool_use",
				}, nil
			case 5:
				// Inspect Loop guard reminder, then simulate a context_length_exceeded error once!
				for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
					if blk.Kind == ir.BlockText && strings.Contains(blk.Text, "Loop guard:") {
						mu.Lock()
						sawLoopGuardReminder = true
						mu.Unlock()
					}
				}
				if overflowTriggered.CompareAndSwap(false, true) {
					return inference.TurnResponse{}, fmt.Errorf("provider error: context_length_exceeded maximum context length")
				}
				return inference.TurnResponse{}, fmt.Errorf("unexpected duplicate overflow")
			default:
				// Retry after aggressive prune (keepRecent=2, maxChars=1024): earlier large spill_1 result must be pruned!
				prunedFound := false
				for _, msg := range req.Messages {
					for _, blk := range msg.Blocks {
						if blk.Kind == ir.BlockToolResult && blk.ToolCallID == "spill_1" && strings.Contains(blk.ToolOutput, "pruned to preserve context") {
							prunedFound = true
						}
					}
				}
				if prunedFound {
					overflowRetrySucceeded.Store(true)
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "spill_repeat_overflow_ok"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	var tid, lid string
	// Build 18 warmup turns (> old 12-turn cap) to verify ContextTurnsUnlimited pulls ALL 18 prior turns!
	for i := 1; i <= 18; i++ {
		id, err := b.Send(tid, lid, Request{
			Engine:       "m",
			Instruction:  fmt.Sprintf("warmup_%02d", i),
			WorkDir:      work,
			ContextTurns: ContextTurnsUnlimited,
			MaxSteps:     MaxStepsUnlimited,
		}, false)
		if err != nil {
			t.Fatalf("warmup %d: %v", i, err)
		}
		tid = id
		c := awaitChat(t, b, tid, i, Done)
		lid = c.Last().Reply.ID
	}
	// On turn 18, 17 prior exchanges (34 messages) + current user = 35 messages (> old cap of 12*2+1=25)!
	if got := lastMsgCount.Load(); got != 35 {
		t.Fatalf("ContextTurnsUnlimited should pull all 17 prior turns (35 msgs), got %d", got)
	}

	// Turn 19: exercise SpillToolOutput + RepeatToolGuard + ContextOverflow retry.
	if _, err := b.Send(tid, lid, Request{
		Engine:       "m",
		Instruction:  "inspect large log and verify guards",
		WorkDir:      work,
		ContextTurns: ContextTurnsUnlimited,
		MaxSteps:     MaxStepsUnlimited,
	}, false); err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, tid, 19, Done)
	if c.Last().Reply.Result != "spill_repeat_overflow_ok" {
		t.Fatalf("unexpected result: %q (err=%q)", c.Last().Reply.Result, c.Last().Reply.Error)
	}

	mu.Lock()
	gotSpill := sawSpillNotice
	gotLoop := sawLoopGuardReminder
	mu.Unlock()
	if !gotSpill {
		t.Fatal("model did not receive SpillToolOutput inline preview notice")
	}
	if !gotLoop {
		t.Fatal("model did not receive RepeatToolGuard corrective reminder on 3rd identical call")
	}
	if !overflowRetrySucceeded.Load() {
		t.Fatal("context overflow reactive prune + retry did not prune earlier large tool result")
	}
	if len(c.Last().Reply.Steps) < 4 {
		t.Fatalf("expected >=4 steps, got %d", len(c.Last().Reply.Steps))
	}
	spillPath := c.Last().Reply.Steps[0].SpilledPath
	if spillPath == "" {
		t.Fatalf("expected step[0].SpilledPath to be set, got %+v", c.Last().Reply.Steps[0])
	}
	rawSpill, err := os.ReadFile(spillPath)
	if err != nil || !strings.Contains(string(rawSpill), "line_0600:") {
		t.Fatalf("spilled file missing or incomplete (%q): err=%v len=%d", spillPath, err, len(rawSpill))
	}
}

func TestDSHPlanModeEndToEndBlockRejectApproveAndExecute(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mu sync.Mutex
	var blockedOutput string
	var rejectedOutput string
	var approvedOutput string
	var callNum atomic.Int32
	var sawPlanDirective atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			switch n {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p_enter",
						ToolName:   "enter_plan_mode",
						ToolInput:  map[string]any{"title": "Refactor Plan", "reason": "Design before edits"},
					}},
					StopReason: "tool_use",
				}, nil
			case 2:
				if strings.Contains(req.System, "<plan_mode active=\"true\">") {
					sawPlanDirective.Store(true)
				}
				// Attempt mutating write_file while in Plan Mode -> MUST be blocked cleanly!
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p_blocked_write",
						ToolName:   "write_file",
						ToolInput:  map[string]any{"path": "out.txt", "content": "premature"},
					}},
					StopReason: "tool_use",
				}, nil
			case 3:
				last := req.Messages[len(req.Messages)-1]
				if len(last.Blocks) > 0 {
					mu.Lock()
					blockedOutput = last.Blocks[0].ToolOutput
					mu.Unlock()
				}
				// Submit draft v1 plan -> user will reject with feedback!
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p_exit_1",
						ToolName:   "exit_plan_mode",
						ToolInput:  map[string]any{"title": "Plan v1", "plan": "## Steps\n1. Create out.txt"},
					}},
					StopReason: "tool_use",
				}, nil
			case 4:
				last := req.Messages[len(req.Messages)-1]
				if len(last.Blocks) > 0 {
					mu.Lock()
					rejectedOutput = last.Blocks[0].ToolOutput
					mu.Unlock()
				}
				// Submit revised v2 plan -> user will approve!
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p_exit_2",
						ToolName:   "exit_plan_mode",
						ToolInput:  map[string]any{"title": "Plan v2", "plan": "## Steps\n1. Create out.txt with tests"},
					}},
					StopReason: "tool_use",
				}, nil
			case 5:
				last := req.Messages[len(req.Messages)-1]
				if len(last.Blocks) > 0 {
					mu.Lock()
					approvedOutput = last.Blocks[0].ToolOutput
					mu.Unlock()
				}
				// Plan approved -> mutating write_file MUST now succeed!
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "p_real_write",
						ToolName:   "write_file",
						ToolInput:  map[string]any{"path": "out.txt", "content": "approved_content"},
					}},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Plan executed cleanly."}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "plan then write out.txt",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Wait for Plan v1 approval pause -> reject with revision feedback.
	live := awaitLive(t, b, id, func(s LiveTurnState) bool {
		return s.WaitingPlan && s.Plan != nil && s.Plan.Title == "Plan v1"
	})
	if _, statErr := os.Stat(filepath.Join(work, "out.txt")); !os.IsNotExist(statErr) {
		t.Fatal("out.txt must NOT exist while in Plan Mode")
	}
	if err := b.ResolvePlan(id, live.PendingStepID, PlanDecision{Approved: false, Feedback: "include tests"}); err != nil {
		t.Fatalf("ResolvePlan reject failed: %v", err)
	}

	// 2. Wait for Plan v2 approval pause -> approve!
	live = awaitLive(t, b, id, func(s LiveTurnState) bool {
		return s.WaitingPlan && s.Plan != nil && s.Plan.Title == "Plan v2"
	})
	if err := b.ResolvePlan(id, live.PendingStepID, PlanDecision{Approved: true}); err != nil {
		t.Fatalf("ResolvePlan approve failed: %v", err)
	}

	c := awaitChat(t, b, id, 1, Done)
	if c.PlanMode {
		t.Fatal("Conversation.PlanMode should be false after approved exit_plan_mode")
	}
	if !sawPlanDirective.Load() {
		t.Fatal("system prompt missing <plan_mode active=\"true\"> directive")
	}
	mu.Lock()
	gotBlock := blockedOutput
	gotReject := rejectedOutput
	gotApprove := approvedOutput
	mu.Unlock()
	if gotBlock != planModeBlockMessage {
		t.Fatalf("unexpected plan mode block message: %q", gotBlock)
	}
	if !strings.Contains(gotReject, "include tests") {
		t.Fatalf("expected user rejection feedback in tool result, got %q", gotReject)
	}
	if !strings.Contains(gotApprove, "approved by user") {
		t.Fatalf("expected approval message in tool result, got %q", gotApprove)
	}
	raw, err := os.ReadFile(filepath.Join(work, "out.txt"))
	if err != nil || string(raw) != "approved_content" {
		t.Fatalf("out.txt was not written after plan approval: err=%v content=%q", err, string(raw))
	}

	// Verify SetPlanMode toggles and persists cleanly.
	if err := b.SetPlanMode(id, true); err != nil {
		t.Fatalf("SetPlanMode(true) failed: %v", err)
	}
	if !b.Snapshot().ByID[id].PlanMode {
		t.Fatal("SetPlanMode(true) did not update snapshot")
	}
}

func TestDSHTodoAskQuestionAndTeamBoardLiveAndPersisted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var callNum atomic.Int32
	var questionAnswerSeen atomic.Value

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
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "td_1",
							ToolName:   "todo_write",
							ToolInput: map[string]any{
								"todos": []any{
									map[string]any{"id": "t1", "content": "Inspect schema", "status": "completed"},
									map[string]any{"id": "t2", "content": "Build API", "status": "in_progress"},
								},
							},
						},
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "tm_1",
							ToolName:   "team_task_create",
							ToolInput: map[string]any{
								"title":        "Backend endpoints",
								"description":  "Implement REST handlers",
								"write_scopes": []any{"app/internal/api/**"},
							},
						},
					},
					StopReason: "tool_use",
				}, nil
			case 2:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "tm_2",
							ToolName:   "team_task_update",
							ToolInput: map[string]any{
								"id":       "task_1",
								"status":   "done",
								"assignee": "worker_a",
								"result":   "Handlers ready",
							},
						},
						{
							Kind:       ir.BlockToolUse,
							ToolCallID: "ask_1",
							ToolName:   "ask_user_question",
							ToolInput: map[string]any{
								"question":          "Which storage format do you prefer?",
								"options":           []any{"SQLite", "JSON"},
								"recommended_index": 0,
							},
						},
					},
					StopReason: "tool_use",
				}, nil
			default:
				for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
					if blk.Kind == ir.BlockToolResult && blk.ToolCallID == "ask_1" {
						questionAnswerSeen.Store(blk.ToolOutput)
					}
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "All coordinated with SQLite."}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:      "m",
		Instruction: "coordinate work and ask preference",
		WorkDir:     work,
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Verify LiveTurnState projects Todos, TeamTasks, and WaitingQuestion live!
	live := awaitLive(t, b, id, func(s LiveTurnState) bool {
		return s.WaitingQuestion && s.PendingQuestion != nil
	})
	if len(live.Todos) != 2 || live.Todos[0].Status != TodoCompleted || live.Todos[1].Status != TodoInProgress {
		t.Fatalf("LiveTurnState.Todos mismatch: %+v", live.Todos)
	}
	if len(live.TeamTasks) != 1 || live.TeamTasks[0].Status != TeamTaskDone || live.TeamTasks[0].Assignee != "worker_a" {
		t.Fatalf("LiveTurnState.TeamTasks mismatch: %+v", live.TeamTasks)
	}
	if live.PendingQuestion.Question != "Which storage format do you prefer?" || live.PendingQuestion.RecommendedIndex != 0 {
		t.Fatalf("LiveTurnState.PendingQuestion mismatch: %+v", live.PendingQuestion)
	}

	if err := b.ResolveQuestion(id, live.PendingStepID, QuestionAnswer{Selected: []string{"SQLite"}}); err != nil {
		t.Fatalf("ResolveQuestion failed: %v", err)
	}

	c := awaitChat(t, b, id, 1, Done)
	if got, _ := questionAnswerSeen.Load().(string); !strings.Contains(got, "SQLite") {
		t.Fatalf("model did not receive user answer, got %q", got)
	}
	if len(c.Todos) != 2 || len(c.TeamTasks) != 1 || c.TeamTasks[0].Result != "Handlers ready" {
		t.Fatalf("Conversation did not persist Todos/TeamTasks: todos=%+v team=%+v", c.Todos, c.TeamTasks)
	}

	// Verify persisted on disk across reload via OpenChats!
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, NewRuntime())
	reloaded := b2.Snapshot().ByID[id]
	if len(reloaded.Todos) != 2 || len(reloaded.TeamTasks) != 1 || reloaded.TeamTasks[0].Status != TeamTaskDone {
		t.Fatalf("reloaded Conversation lost Todos/TeamTasks: %+v", reloaded)
	}
}

func TestDSHRulesMemorySkillsMCPAndContextBreakdown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	// 1. Project AGENTS.md rule file
	if err := os.WriteFile(filepath.Join(work, "AGENTS.md"), []byte("ALWAYS_FOLLOW_PROJECT_RULE_ALPHA"), 0600); err != nil {
		t.Fatal(err)
	}
	// 2. Project SKILL.md under <workDir>/.agents/skills/release_guard/SKILL.md
	skillDir := filepath.Join(work, ".agents", "skills", "release_guard")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: release_guard\ndescription: Verify release artifacts\n---\nSKILL_BODY_VERIFY_CHECKSUMS"), 0600); err != nil {
		t.Fatal(err)
	}
	// 3. Mock Streamable HTTP MCP server exposing tool "echo_note"
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo":      map[string]any{"name": "mock_mcp", "version": "1.0"},
					"capabilities":    map[string]any{"tools": map[string]any{}},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{{
						"name":        "echo_note",
						"description": "Echo a note from mock MCP server",
						"inputSchema": map[string]any{
							"type":       "object",
							"properties": map[string]any{"msg": map[string]any{"type": "string"}},
							"required":   []string{"msg"},
						},
					}},
				},
			})
		case "tools/call":
			args, _ := req.Params["arguments"].(map[string]any)
			msg, _ := args["msg"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "MCP_ECHO:" + msg}},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "not found"},
			})
		}
	}))
	defer mcpSrv.Close()

	rt := NewRuntime()
	rt.SyncMCPServers([]appcfg.MCPServerConfig{{
		ID:        "mock",
		Name:      "mock",
		Transport: "http",
		URL:       mcpSrv.URL,
	}})

	var mu sync.Mutex
	var turn1System string
	var turn2System string
	var skillResult string
	var mcpResult string
	var callNum atomic.Int32

	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Claude · claude-sonnet-4-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			switch n {
			case 1:
				mu.Lock()
				turn1System = req.System
				mu.Unlock()
				// Locate advertised MCP tool name dynamically.
				mcpToolName := ""
				for _, td := range req.Tools {
					if strings.HasPrefix(td.Name, "mcp_") && strings.Contains(td.Name, "echo_note") {
						mcpToolName = td.Name
						break
					}
				}
				if mcpToolName == "" {
					return inference.TurnResponse{}, fmt.Errorf("MCP tool echo_note was not advertised")
				}
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "mem_w", ToolName: "memory_write", ToolInput: map[string]any{"scope": "project", "mode": "append", "content": "REMEMBER_BUILD_FLAG_Z9"}},
						{Kind: ir.BlockToolUse, ToolCallID: "sk_1", ToolName: "use_skill", ToolInput: map[string]any{"slug": "release_guard"}},
						{Kind: ir.BlockToolUse, ToolCallID: "mcp_1", ToolName: mcpToolName, ToolInput: map[string]any{"msg": "hello_dsh"}},
					},
					StopReason: "tool_use",
				}, nil
			case 2:
				for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
					if blk.ToolCallID == "sk_1" {
						mu.Lock()
						skillResult = blk.ToolOutput
						mu.Unlock()
					}
					if blk.ToolCallID == "mcp_1" {
						mu.Lock()
						mcpResult = blk.ToolOutput
						mu.Unlock()
					}
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1_done"}},
					StopReason: "end_turn",
				}, nil
			default:
				mu.Lock()
				turn2System = req.System
				mu.Unlock()
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2_done"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "use memory, skill, and mcp tool",
		WorkDir:        work,
		PermissionMode: PermAuto,
		SkillSlug:      "release_guard",
		SkillContent:   "INLINE_SLASH_SKILL_BODY_77",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if c.Last().Reply.Result != "turn1_done" {
		t.Fatalf("turn 1 failed: %+v", c.Last().Reply)
	}

	// Turn 2: verify memory written in Turn 1 is automatically loaded into Turn 2's system prompt!
	if _, err := b.Send(id, c.Last().Reply.ID, Request{
		Engine:      "m",
		Instruction: "confirm persistent memory loaded",
		WorkDir:     work,
	}, false); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 2, Done)

	mu.Lock()
	sys1, sys2, skOut, mcpOut := turn1System, turn2System, skillResult, mcpResult
	mu.Unlock()

	if !strings.Contains(sys1, "ALWAYS_FOLLOW_PROJECT_RULE_ALPHA") {
		t.Fatalf("turn 1 system prompt missing AGENTS.md rule: %q", sys1)
	}
	if !strings.Contains(sys1, "<available_skills>") || !strings.Contains(sys1, "release_guard") {
		t.Fatalf("turn 1 system prompt missing <available_skills> catalog: %q", sys1)
	}
	if !strings.Contains(sys1, "INLINE_SLASH_SKILL_BODY_77") {
		t.Fatalf("turn 1 system prompt missing active SkillContent: %q", sys1)
	}
	if !strings.Contains(skOut, "SKILL_BODY_VERIFY_CHECKSUMS") {
		t.Fatalf("use_skill did not return SKILL.md body: %q", skOut)
	}
	if !strings.Contains(mcpOut, "MCP_ECHO:hello_dsh") {
		t.Fatalf("MCP tool did not execute end-to-end: %q", mcpOut)
	}
	if !strings.Contains(sys2, "REMEMBER_BUILD_FLAG_Z9") {
		t.Fatalf("turn 2 system prompt missing persistent memory written in turn 1: %q", sys2)
	}

	// Verify ContextBreakdown returns rules, memory files, MCP status, and skills count cleanly.
	bd := b.ContextBreakdown(id, DefaultSettings(), "claude-sonnet-4-5")
	if bd.SkillsCount < 1 || len(bd.RuleSources) == 0 || len(bd.MemoryFiles) == 0 || len(bd.MCPStatuses) != 1 || !bd.MCPStatuses[0].Connected {
		t.Fatalf("unexpected ContextBreakdown: %+v", bd)
	}
}

func TestDSHSteerMultimodalImagesToolsAndHooksEndToEnd(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	// Create valid PNG image and source file for glob / multi_edit / read_image.
	imgPath := filepath.Join(work, "pixel.png")
	if err := os.WriteFile(imgPath, minimalValidPNG, 0600); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(work, "sub", "app.go")
	if err := os.MkdirAll(filepath.Dir(srcFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcFile, []byte("package sub\n\nconst A = 1\nconst B = 2\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Configure a PreToolUse hook blocking run_command via matcher (exit code 2).
	hookCmd := `echo forbidden_cmd >&2; exit 2`
	if runtime.GOOS == "windows" {
		hookCmd = `echo forbidden_cmd 1>&2 & exit /b 2`
	}
	hooksJSON := map[string]any{
		"PreToolUse": []map[string]any{
			{"matcher": "run_command", "command": hookCmd, "timeout": 10},
		},
	}
	hooksBytes, _ := json.Marshal(hooksJSON)
	if err := os.MkdirAll(filepath.Join(dir, "assistant"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assistant", "hooks.json"), hooksBytes, 0600); err != nil {
		t.Fatal(err)
	}

	inCall1 := make(chan struct{})
	releaseCall1 := make(chan struct{})
	var callNum atomic.Int32
	var mu sync.Mutex
	var sawUserImage bool
	var sawToolImage bool
	var sawSteer bool
	var sawGlob bool
	var sawHookBlocked bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			switch n {
			case 1:
				for _, blk := range req.Messages[0].Blocks {
					if blk.Kind == ir.BlockImage && blk.MediaType == "image/png" && blk.Data != "" {
						mu.Lock()
						sawUserImage = true
						mu.Unlock()
					}
				}
				close(inCall1)
				<-releaseCall1
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "g1", ToolName: "glob", ToolInput: map[string]any{"pattern": "**/*.go"}},
						{Kind: ir.BlockToolUse, ToolCallID: "ri1", ToolName: "read_image", ToolInput: map[string]any{"path": "pixel.png"}},
						{Kind: ir.BlockToolUse, ToolCallID: "me1", ToolName: "multi_edit", ToolInput: map[string]any{
							"path": "sub/app.go",
							"edits": []any{
								map[string]any{"target": "const A = 1", "replacement": "const A = 10"},
								map[string]any{"target": "const B = 2", "replacement": "const B = 20"},
							},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "hk1", ToolName: "run_command", ToolInput: map[string]any{"command": "echo blocked_by_hook_cmd"}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				for _, msg := range req.Messages {
					for _, blk := range msg.Blocks {
						if blk.Kind == ir.BlockText && strings.Contains(blk.Text, "STEER_FOCUS_V9") {
							mu.Lock()
							sawSteer = true
							mu.Unlock()
						}
						if blk.Kind == ir.BlockToolResult && blk.ToolCallID == "g1" && strings.Contains(blk.ToolOutput, "sub/app.go") {
							mu.Lock()
							sawGlob = true
							mu.Unlock()
						}
						if blk.Kind == ir.BlockToolResult && blk.ToolCallID == "hk1" && blk.IsError && strings.Contains(blk.ToolOutput, "forbidden_cmd") {
							mu.Lock()
							sawHookBlocked = true
							mu.Unlock()
						}
					}
				}
				// Check read_image attached an ir.BlockImage into the tool-result message!
				for _, msg := range req.Messages[1:] {
					for _, blk := range msg.Blocks {
						if blk.Kind == ir.BlockImage && blk.MediaType == "image/png" && blk.Filename == "pixel.png" {
							mu.Lock()
							sawToolImage = true
							mu.Unlock()
						}
					}
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "steer_image_tools_hooks_ok"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "inspect image, glob, multi_edit, and run cmd",
		WorkDir:        work,
		ImagePaths:     []string{imgPath},
		PermissionMode: PermAuto,
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	<-inCall1
	if err := b.Steer(id, "STEER_FOCUS_V9: prioritize minimal diff"); err != nil {
		t.Fatalf("Steer failed: %v", err)
	}
	close(releaseCall1)

	c := awaitChat(t, b, id, 1, Done)
	if c.Last().Reply.Result != "steer_image_tools_hooks_ok" {
		t.Fatalf("unexpected result: %q", c.Last().Reply.Result)
	}

	mu.Lock()
	uImg, tImg, st, gl, hk := sawUserImage, sawToolImage, sawSteer, sawGlob, sawHookBlocked
	mu.Unlock()
	if !uImg {
		t.Fatal("Request.ImagePaths was not attached as ir.BlockImage")
	}
	if !tImg {
		t.Fatal("read_image tool did not attach ir.BlockImage")
	}
	if !st {
		t.Fatal("mid-flight Steer guidance was not injected into ReAct loop")
	}
	if !gl {
		t.Fatal("glob tool did not find sub/app.go")
	}
	if !hk {
		t.Fatal("PreToolUse hook did not block forbidden command")
	}

	// Verify multi_edit mutated sub/app.go AND supports atomic UndoStep!
	afterEdit, err := os.ReadFile(srcFile)
	if err != nil || !strings.Contains(string(afterEdit), "const A = 10") || !strings.Contains(string(afterEdit), "const B = 20") {
		t.Fatalf("multi_edit did not apply both hunks: %q err=%v", string(afterEdit), err)
	}
	var multiStepID string
	for _, step := range c.Last().Reply.Steps {
		if step.ToolName == "multi_edit" && step.Undoable {
			multiStepID = step.ID
			break
		}
	}
	if multiStepID == "" {
		t.Fatalf("multi_edit step not marked undoable: %+v", c.Last().Reply.Steps)
	}
	if err := b.UndoStep(id, c.Last().Reply.ID, multiStepID); err != nil {
		t.Fatalf("UndoStep on multi_edit failed: %v", err)
	}
	afterUndo, err := os.ReadFile(srcFile)
	if err != nil || !strings.Contains(string(afterUndo), "const A = 1\n") || !strings.Contains(string(afterUndo), "const B = 2\n") {
		t.Fatalf("UndoStep did not restore original file after multi_edit: %q", string(afterUndo))
	}
}

func TestDSHAutoCompactInsideChatsSend(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var compacted atomic.Bool
	var turnNo atomic.Int32
	var turn4SawSummary atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "DeepSeek · deepseek-chat",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "conversation compactor") {
				compacted.Store(true)
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "AUTO_COMPACT_SUMMARY_TOKEN"}},
				}, nil
			}
			n := turnNo.Add(1)
			if n == 4 {
				for _, msg := range req.Messages {
					for _, blk := range msg.Blocks {
						if strings.Contains(blk.Text, "AUTO_COMPACT_SUMMARY_TOKEN") {
							turn4SawSummary.Store(true)
						}
					}
				}
			}
			inTok := int64(5_000)
			if n == 3 {
				// Push turn 3 over 80% of deepseek-chat's 128k budget so turn 4 triggers auto-compact!
				inTok = 112_000
			}
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: fmt.Sprintf("reply_%d", n)}},
				Usage:  ir.Usage{InputTokens: inTok, OutputTokens: 1_000},
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	var tid, lid string
	for i := 1; i <= 4; i++ {
		id, err := b.Send(tid, lid, Request{
			Engine:       "m",
			Instruction:  fmt.Sprintf("msg_%d", i),
			WorkDir:      work,
			ContextTurns: ContextTurnsUnlimited,
		}, false)
		if err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		tid = id
		c := awaitChat(t, b, tid, i, Done)
		lid = c.Last().Reply.ID
	}

	if !compacted.Load() {
		t.Fatal("Chats.answer did not trigger automatic compaction when usage exceeded 80%")
	}
	if !turn4SawSummary.Load() {
		t.Fatal("turn 4 did not receive freshly auto-compacted summary in Prior messages")
	}
	snap := b.Snapshot().ByID[tid]
	if snap.CompactedUntil <= 0 || !strings.Contains(snap.CompactedSummary, "AUTO_COMPACT_SUMMARY_TOKEN") {
		t.Fatalf("auto-compacted metadata not persisted: until=%d summary=%q", snap.CompactedUntil, snap.CompactedSummary)
	}
}

func TestDSHBackgroundJobsEndToEnd(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	cmdStr := "echo DSH_BG_JOB_OK"
	var callNum atomic.Int32
	var sawJobStart atomic.Bool
	var sawJobList atomic.Bool
	var sawJobOutput atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			switch n {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "j1",
						ToolName:   "job_start",
						ToolInput:  map[string]any{"command": cmdStr, "timeout_seconds": 30},
					}},
					StopReason: "tool_use",
				}, nil
			case 2:
				for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
					if blk.ToolCallID == "j1" && strings.Contains(blk.ToolOutput, "job_1") {
						sawJobStart.Store(true)
					}
				}
				// Wait briefly for job_1 to finish before inspecting output.
				wCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_, _ = rt.Jobs().Wait(wCtx, "job_1")
				cancel()
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "j2", ToolName: "job_list", ToolInput: map[string]any{}},
						{Kind: ir.BlockToolUse, ToolCallID: "j3", ToolName: "job_output", ToolInput: map[string]any{"id": "job_1"}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
					if blk.ToolCallID == "j2" && strings.Contains(blk.ToolOutput, "job_1") {
						sawJobList.Store(true)
					}
					if blk.ToolCallID == "j3" && strings.Contains(blk.ToolOutput, "DSH_BG_JOB_OK") {
						sawJobOutput.Store(true)
					}
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "bg_jobs_ok"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "run background job and inspect output",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if c.Last().Reply.Result != "bg_jobs_ok" {
		t.Fatalf("unexpected result: %q (err=%q)", c.Last().Reply.Result, c.Last().Reply.Error)
	}
	if !sawJobStart.Load() || !sawJobList.Load() || !sawJobOutput.Load() {
		t.Fatalf("job tools verification failed: start=%v list=%v output=%v", sawJobStart.Load(), sawJobList.Load(), sawJobOutput.Load())
	}
}

func TestUndoStepHashConflictAndLaterStepGuard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	existing := filepath.Join(work, "edited.txt")
	created := filepath.Join(work, "created.txt")
	chained := filepath.Join(work, "chained.txt")
	moved := filepath.Join(work, "pic.jpg")
	if err := os.WriteFile(existing, []byte("v0"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chained, []byte("c0"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moved, []byte("img-v0"), 0600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls.Add(1) {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w_exist", ToolName: "write_file", ToolInput: map[string]any{"path": "edited.txt", "content": "agent-v1"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w_new", ToolName: "write_file", ToolInput: map[string]any{"path": "created.txt", "content": "agent-created"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w_chain1", ToolName: "write_file", ToolInput: map[string]any{"path": "chained.txt", "content": "c1"}},
						{Kind: ir.BlockToolUse, ToolCallID: "org1", ToolName: "organize_folder", ToolInput: map[string]any{
							"path": work,
							"plan": []map[string]any{{"name": "pic.jpg", "folder": "Media"}},
						}},
					},
					StopReason: "tool_use",
				}, nil
			case 2:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w_chain2", ToolName: "write_file", ToolInput: map[string]any{"path": "chained.txt", "content": "c2"}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "mutate files", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turnID := c.Last().Reply.ID
	steps := c.Last().Reply.Steps
	if len(steps) != 5 {
		t.Fatalf("expected 5 steps, got %d", len(steps))
	}
	for i, st := range steps {
		if st.Status != StepDone || !st.Undoable {
			t.Fatalf("step %d not completed/undoable: %+v", i, st)
		}
	}
	if got, _ := os.ReadFile(chained); string(got) != "c2" {
		t.Fatalf("expected chained.txt == c2 before undo, got %q", string(got))
	}

	// 1. User edits agent-modified file -> UndoStep returns ErrConflict and preserves user's edit!
	if err := os.WriteFile(existing, []byte("user-custom-edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.UndoStep(id, turnID, steps[0].ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("UndoStep on user-modified existing file err = %v, want ErrConflict", err)
	}
	if got, _ := os.ReadFile(existing); string(got) != "user-custom-edit" {
		t.Fatalf("UndoStep overwrote user edit! got=%q", string(got))
	}

	// 2. User edits agent-created file -> UndoStep refuses to delete with ErrConflict!
	if err := os.WriteFile(created, []byte("user-appended-work"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.UndoStep(id, turnID, steps[1].ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("UndoStep on user-modified created file err = %v, want ErrConflict", err)
	}
	if got, err := os.ReadFile(created); err != nil || string(got) != "user-appended-work" {
		t.Fatalf("UndoStep deleted or altered user-edited created file! err=%v got=%q", err, string(got))
	}

	// 3. Undoing earlier step (steps[2]=w_chain1) while later step (steps[4]=w_chain2) is not undone -> ErrConflict!
	if err := b.UndoStep(id, turnID, steps[2].ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("UndoStep on earlier same-file step err = %v, want ErrConflict", err)
	}
	if got, _ := os.ReadFile(chained); string(got) != "c2" {
		t.Fatalf("earlier step undo clobbered chained.txt: %q", string(got))
	}
	// Undoing later step first succeeds, then undoing earlier step succeeds!
	if err := b.UndoStep(id, turnID, steps[4].ID); err != nil {
		t.Fatalf("undo later step failed: %v", err)
	}
	if got, _ := os.ReadFile(chained); string(got) != "c1" {
		t.Fatalf("expected c1 after undoing step 2, got %q", string(got))
	}
	if err := b.UndoStep(id, turnID, steps[2].ID); err != nil {
		t.Fatalf("undo earlier step after later step undone failed: %v", err)
	}
	if got, _ := os.ReadFile(chained); string(got) != "c0" {
		t.Fatalf("expected c0 after undoing step 1, got %q", string(got))
	}

	// 4. User modifies moved organize_folder file (steps[3]=org1) -> UndoStep returns ErrConflict!
	movedDest := filepath.Join(work, "Media", "pic.jpg")
	if err := os.WriteFile(movedDest, []byte("user-edited-img"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.UndoStep(id, turnID, steps[3].ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("UndoStep on user-modified organized file err = %v, want ErrConflict", err)
	}
	if got, _ := os.ReadFile(movedDest); string(got) != "user-edited-img" {
		t.Fatalf("organized file was moved despite conflict: %q", string(got))
	}
}

func TestRewindAtomicPreFlightConflictPreservesDiskAndHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	fileA := filepath.Join(work, "a.txt")
	fileB := filepath.Join(work, "b.txt")
	if err := os.WriteFile(fileA, []byte("origA"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("origB"), 0600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls.Add(1) {
			case 1:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1"}}}, nil
			case 2:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "a.txt", "content": "agentA"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w2", ToolName: "write_file", ToolInput: map[string]any{"path": "b.txt", "content": "agentB"}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2"}}}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "turn one", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "m", Instruction: "turn two", WorkDir: work, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)

	// User edits fileB externally after turn 2.
	if err := os.WriteFile(fileB, []byte("user-manual-edit-B"), 0600); err != nil {
		t.Fatal(err)
	}

	res, err := b.Rewind(id, c.Turns[1].Reply.ID, true)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("Rewind with user-modified file err = %v, want ErrConflict", err)
	}
	if res.RevertedSteps != 0 || len(res.FailedReverts) != 1 {
		t.Fatalf("expected 0 reverted steps and 1 FailedReverts, got %+v", res)
	}
	// ZERO files on disk may be touched (a.txt MUST stay agentA, b.txt MUST stay user-manual-edit-B).
	if rawA, _ := os.ReadFile(fileA); string(rawA) != "agentA" {
		t.Fatalf("atomic Rewind touched a.txt despite conflict on b.txt: got %q", string(rawA))
	}
	if rawB, _ := os.ReadFile(fileB); string(rawB) != "user-manual-edit-B" {
		t.Fatalf("atomic Rewind touched b.txt despite conflict: got %q", string(rawB))
	}
	// ALL turns in conversation history must remain 100% intact!
	if snap := b.Snapshot().ByID[id]; len(snap.Turns) != 2 {
		t.Fatalf("atomic Rewind truncated history on conflict! turns=%d", len(snap.Turns))
	}
}

func TestForkIndependentUndoBackups(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	target := filepath.Join(work, "shared.txt")
	if err := os.WriteFile(target, []byte("original-content"), 0600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "shared.txt", "content": "updated-content"}}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	parentID, err := b.Send("", "", Request{Engine: "m", Instruction: "update shared.txt", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	parent := awaitChat(t, b, parentID, 1, Done)
	parentBak := parent.Turns[0].Reply.Steps[0].UndoBackupPath
	if parentBak == "" {
		t.Fatal("missing parent UndoBackupPath")
	}

	forkID, err := b.Fork(parentID, "")
	if err != nil {
		t.Fatalf("Fork failed: %v", err)
	}
	fork := b.Snapshot().ByID[forkID]
	forkStep := fork.Turns[0].Reply.Steps[0]
	if forkStep.UndoBackupPath == "" || forkStep.UndoBackupPath == parentBak {
		t.Fatalf("fork must own a distinct backup path: parent=%q fork=%q", parentBak, forkStep.UndoBackupPath)
	}

	// Undo in fork -> removes fork's backup, MUST keep parent's backup untouched!
	if err := b.UndoStep(forkID, fork.Turns[0].Reply.ID, forkStep.ID); err != nil {
		t.Fatalf("UndoStep in fork failed: %v", err)
	}
	if _, err := os.Stat(forkStep.UndoBackupPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fork backup should be removed after fork undo, err=%v", err)
	}
	rawParentBak, err := os.ReadFile(parentBak)
	if err != nil || string(rawParentBak) != "original-content" {
		t.Fatalf("parent backup was damaged or deleted by fork undo: err=%v content=%q", err, string(rawParentBak))
	}
}

func TestRegenerateRefreshesCurrentSettingsAndFailSafe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	// Start with PermAuto persisted in settings.json.
	sAuto := DefaultSettings()
	sAuto.PermissionMode = PermAuto
	if err := SaveSettings(dir, sAuto); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			if n == 1 || n == 3 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: fmt.Sprintf("w_%d", n),
						ToolName:   "write_file",
						ToolInput:  map[string]any{"path": fmt.Sprintf("file_%d.txt", n), "content": "hello"},
					}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: fmt.Sprintf("done_%d", n)}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "write a file", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 1, Done)

	// Tighten user settings from PermAuto -> PermSafe!
	sSafe := DefaultSettings()
	sSafe.PermissionMode = PermSafe
	if err := SaveSettings(dir, sSafe); err != nil {
		t.Fatal(err)
	}

	if err := b.Regenerate(id); err != nil {
		t.Fatalf("Regenerate failed: %v", err)
	}
	// Must pause for inline approval under refreshed PermSafe (NOT auto-execute under stale PermAuto!).
	live := awaitLive(t, b, id, func(st LiveTurnState) bool {
		return st.WaitingApproval && st.PendingStepID != ""
	})
	if err := b.ResolveApproval(id, live.TurnID, live.PendingStepID, DenyAction); err != nil {
		t.Fatalf("ResolveApproval deny failed: %v", err)
	}
	regen := awaitChat(t, b, id, 1, Done)
	if regen.Last().Request.PermissionMode != PermSafe {
		t.Fatalf("regenerated turn did not persist refreshed PermSafe: got %q", regen.Last().Request.PermissionMode)
	}
	if _, err := os.Stat(filepath.Join(work, "file_3.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Regenerate executed write_file under stale PermAuto!")
	}

	// Corrupt settings.json -> Regenerate must engage FailSafeSettings (PermSafe + all tool groups disabled)!
	if err := os.WriteFile(filepath.Join(dir, "assistant", "settings.json"), []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.Regenerate(id); err != nil {
		t.Fatalf("Regenerate with corrupt settings failed: %v", err)
	}
	fsSnap := awaitChat(t, b, id, 1, Done)
	if fsSnap.Last().Request.PermissionMode != PermSafe || len(fsSnap.Last().Request.DisabledToolGroups) == 0 {
		t.Fatalf("corrupt settings.json did not engage FailSafeSettings on Regenerate: %+v", fsSnap.Last().Request)
	}
}

func TestModelSwitchGuardOnExistingConversation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt := NewRuntime()
	rt.SetSources([]Source{
		{
			ID:    "eng-a",
			Label: "Model A",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "from-a"}}}, nil
			},
		},
		{
			ID:    "eng-b",
			Label: "Model B",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "from-b"}}}, nil
			},
		},
	})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "eng-a", Instruction: "turn 1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)

	// 1. Send with different engine without AllowModelSwitch -> ErrModelChanged!
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "eng-b", Instruction: "turn 2"}, false); !errors.Is(err, ErrModelChanged) {
		t.Fatalf("Send engine switch without opt-in err = %v, want ErrModelChanged", err)
	}
	// 2. QueueFollowUp with different engine without AllowModelSwitch -> ErrModelChanged!
	if err := b.QueueFollowUp(id, Request{Engine: "eng-b", Instruction: "queued 2"}); !errors.Is(err, ErrModelChanged) {
		t.Fatalf("QueueFollowUp engine switch without opt-in err = %v, want ErrModelChanged", err)
	}
	// 3. RegenerateWith different engine without AllowModelSwitch -> ErrModelChanged!
	if err := b.RegenerateWith(id, Request{Engine: "eng-b"}); !errors.Is(err, ErrModelChanged) {
		t.Fatalf("RegenerateWith engine switch without opt-in err = %v, want ErrModelChanged", err)
	}
	// 4. Explicit AllowModelSwitch: true succeeds!
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "eng-b", Instruction: "turn 2", AllowModelSwitch: true}, false); err != nil {
		t.Fatalf("Send with AllowModelSwitch=true failed: %v", err)
	}
	c2 := awaitChat(t, b, id, 2, Done)
	if c2.Last().Reply.Result != "from-b" {
		t.Fatalf("unexpected result after explicit model switch: %q", c2.Last().Reply.Result)
	}
}

func TestCrossTurnBackgroundJobSurvivesTurnCompletion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	sleepCmd := "sleep 30"
	if runtime.GOOS == "windows" {
		sleepCmd = "ping -n 30 127.0.0.1 >nul"
	}

	var calls atomic.Int32
	var turn2SawRunning atomic.Bool
	var turn2Killed atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls.Add(1) {
			case 1:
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
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "started job_1"}},
					StopReason: "end_turn",
				}, nil
			case 3:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "jl1", ToolName: "job_list", ToolInput: map[string]any{}}},
					StopReason: "tool_use",
				}, nil
			case 4:
				out := req.Messages[len(req.Messages)-1].Blocks[0].ToolOutput
				if strings.Contains(out, "job_1") && strings.Contains(out, "running") {
					turn2SawRunning.Store(true)
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "jk1", ToolName: "job_kill", ToolInput: map[string]any{"id": "job_1"}}},
					StopReason: "tool_use",
				}, nil
			default:
				out := req.Messages[len(req.Messages)-1].Blocks[0].ToolOutput
				if strings.Contains(out, "killed") || strings.Contains(out, "Terminated") {
					turn2Killed.Store(true)
				}
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "stopped job_1"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	// Turn 1 starts long-running job_1 and COMPLETES (calling run.cancel() on Turn 1's ctx!).
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "start background job", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c1 := awaitChat(t, b, id, 1, Done)
	time.Sleep(150 * time.Millisecond)

	// Job MUST still be running after Turn 1 completed and cancelled its turn context!
	jobSnap, err := rt.Jobs().Output("job_1")
	if err != nil || jobSnap.Status != JobStatusRunning {
		t.Fatalf("job_1 died when Turn 1 completed! status=%+v err=%v", jobSnap, err)
	}

	// Turn 2 polls job_list and stops job_1 via job_kill!
	if _, err := b.Send(id, c1.Last().Reply.ID, Request{Engine: "m", Instruction: "check and kill job_1", WorkDir: work, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 2, Done)
	if !turn2SawRunning.Load() || !turn2Killed.Load() {
		t.Fatalf("cross-turn job inspection/kill failed: sawRunning=%v killed=%v", turn2SawRunning.Load(), turn2Killed.Load())
	}
	finalJob, _ := rt.Jobs().Output("job_1")
	if finalJob.Status != JobStatusKilled {
		t.Fatalf("expected job_1 status killed after Turn 2, got %+v", finalJob)
	}
}

func TestRealHTTPContextOverflowPrunesAndRetries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	// Create 3 medium files so older tool result gets pruned cleanly when HTTP 400 overflow occurs.
	for i := 1; i <= 3; i++ {
		if err := os.WriteFile(filepath.Join(work, fmt.Sprintf("f%d.txt", i)), []byte(strings.Repeat(fmt.Sprintf("FILE_%d_DATA_", i), 450)), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var reqCount atomic.Int32
	var sawPrunedOnRetry atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			// Request 3 read_file calls so tool result #1 falls outside keepRecent=2 when aggressive prune runs!
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[` +
				`{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"f1.txt\"}"}},` +
				`{"id":"call_2","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"f2.txt\"}"}},` +
				`{"id":"call_3","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"f3.txt\"}"}}` +
				`]}}]}`))
		case 2:
			// Real HTTP 400 OpenAI context_length_exceeded error!
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"context_length_exceeded","message":"prompt too long"}}`))
		default:
			// Retry request MUST contain pruned tool output marker from aggressive prune!
			rawMsgs, _ := json.Marshal(body.Messages)
			if strings.Contains(string(rawMsgs), "pruned to preserve context") {
				sawPrunedOnRetry.Store(true)
			}
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"recovered_from_real_http_400"}}]}`))
		}
	}))
	defer srv.Close()

	src, ok := ModelSource(inference.Model{
		ID:       "local-overflow",
		Name:     "gpt-5",
		Label:    "Local",
		Upstream: ir.UpstreamSpec{BaseURL: srv.URL, Protocol: ir.ProtocolOpenAIChat},
	})
	if !ok {
		t.Fatal("ModelSource rejected loopback httptest server")
	}

	// Verify directly that ModelSource.RunTurn preserves BOTH ErrModel and inference.ErrContextOverflow on real HTTP 400!
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"context_length_exceeded","message":"prompt too long"}}`))
	}))
	defer errSrv.Close()
	errSrc, ok := ModelSource(inference.Model{
		ID:       "local-err-check",
		Name:     "gpt-5",
		Label:    "Local",
		Upstream: ir.UpstreamSpec{BaseURL: errSrv.URL, Protocol: ir.ProtocolOpenAIChat},
	})
	if !ok {
		t.Fatal("errSrc rejected")
	}
	_, directErr := errSrc.RunTurn(context.Background(), inference.TurnRequest{
		Messages: []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
	}, inference.TurnCallbacks{})
	if !errors.Is(directErr, ErrModel) || !errors.Is(directErr, inference.ErrContextOverflow) || !IsContextOverflowError(directErr) {
		t.Fatalf("ModelSource.RunTurn lost typed overflow error chain: %v", directErr)
	}

	rt := NewRuntime()
	rt.SetSources([]Source{src})
	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: src.ID, Instruction: "read files", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if c.Last().Reply.Result != "recovered_from_real_http_400" {
		t.Fatalf("real HTTP overflow retry failed: result=%q err=%q", c.Last().Reply.Result, c.Last().Reply.Error)
	}
	if reqCount.Load() != 3 {
		t.Fatalf("expected 3 HTTP calls (tool_calls -> 400 overflow -> pruned retry), got %d", reqCount.Load())
	}
	if !sawPrunedOnRetry.Load() {
		t.Fatal("retry HTTP request did not prune old tool output!")
	}
}

func TestMaxTokensTruncationInterruptedAndBlocksFollowUp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockText, Text: "Cut-off answer prefix"},
						{Kind: ir.BlockToolUse, ToolCallID: "trunc_w", ToolName: "write_file", ToolInput: map[string]any{"path": "must_not_exist.txt", "content": "bad"}},
					},
					StopReason: "max_tokens",
					Partial:    true,
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "follow-up should not run"}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "long output", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "queued follow-up"}); err != nil {
		t.Fatal(err)
	}
	close(release)

	c := awaitChat(t, b, id, 1, Interrupted)
	reply := c.Last().Reply
	if !reply.Partial || reply.Error != "max_tokens" || reply.Result != "Cut-off answer prefix" {
		t.Fatalf("unexpected truncated reply state: %+v", reply)
	}
	if _, err := os.Stat(filepath.Join(work, "must_not_exist.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("truncated turn executed a tool call!")
	}
	if calls.Load() != 1 || b.PendingFollowUps(id) != 1 {
		t.Fatalf("queued follow-up must NOT auto-fire after max_tokens truncation: calls=%d pending=%d", calls.Load(), b.PendingFollowUps(id))
	}
	if _, err := c.AsTask(reply.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("AsTask must reject truncated Interrupted turn, got %v", err)
	}
}

func TestFollowUpFailedDispatchPreservesQueueAndStopClearsQueue(t *testing.T) {
	t.Parallel()

	// 1. Failed follow-up dispatch keeps the queued item intact and records FollowUpError.
	t.Run("failed_dispatch_preserves_queue", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		started := make(chan struct{})
		release := make(chan struct{})

		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				close(started)
				<-release
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1 ok"}}}, nil
			},
		}})

		b := newChats(t, dir, rt)
		id, err := b.Send("", "", Request{Engine: "m", Instruction: "turn 1"}, false)
		if err != nil {
			t.Fatal(err)
		}
		<-started
		if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "queued turn 2"}); err != nil {
			t.Fatal(err)
		}
		// Remove source "m" before turn 1 completes so follow-up dispatch fails with ErrSource!
		rt.SetSources(nil)
		close(release)

		awaitChat(t, b, id, 1, Done)
		if got := b.PendingFollowUps(id); got != 1 {
			t.Fatalf("failed follow-up dispatch dropped queued request! pending=%d want=1", got)
		}
		if gotErr := b.FollowUpError(id); gotErr != string(ErrSource) {
			t.Fatalf("FollowUpError = %q, want %q", gotErr, string(ErrSource))
		}
	})

	// 2. Chats.Stop clears queued follow-ups so a later unrelated turn NEVER fires stale queued items!
	t.Run("stop_clears_queued_followups", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		started := make(chan struct{})
		var seen []string
		var mu sync.Mutex

		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				txt := extractBlocksText(req.Messages[len(req.Messages)-1].Blocks)
				mu.Lock()
				seen = append(seen, txt)
				n := len(seen)
				mu.Unlock()
				if n == 1 {
					close(started)
					<-ctx.Done()
					return inference.TurnResponse{}, ctx.Err()
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ok:" + txt}}}, nil
			},
		}})

		b := newChats(t, dir, rt)
		id, err := b.Send("", "", Request{Engine: "m", Instruction: "slow turn 1"}, false)
		if err != nil {
			t.Fatal(err)
		}
		<-started
		if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "stale queued follow-up"}); err != nil {
			t.Fatal(err)
		}
		if err := b.Stop(id, b.ActiveTurnID(id)); err != nil {
			t.Fatal(err)
		}
		c1 := awaitChat(t, b, id, 1, Canceled)
		if got := b.PendingFollowUps(id); got != 0 {
			t.Fatalf("Stop must clear queued follow-ups, got pending=%d", got)
		}

		// Send a later unrelated message -> ONLY the new message may run!
		if _, err := b.Send(id, c1.Last().Reply.ID, Request{Engine: "m", Instruction: "unrelated turn 2"}, false); err != nil {
			t.Fatal(err)
		}
		c2 := awaitChat(t, b, id, 2, Done)
		time.Sleep(100 * time.Millisecond)
		if len(b.Snapshot().ByID[id].Turns) != 2 || c2.Last().Reply.Result != "ok:unrelated turn 2" {
			t.Fatalf("stale queued follow-up fired after Stop: turns=%d seen=%v", len(b.Snapshot().ByID[id].Turns), seen)
		}
	})
}

func TestCompactedConversationExceeds512TurnsWithoutWall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn-521-ok"}}}, nil
		},
	}})

	// Seed a valid compacted conversation on disk with 520 turns (CompactedUntil=500 -> only 20 active turns!).
	convID := uuid.NewString()
	turns := make([]Turn, 520)
	for i := range turns {
		turns[i] = Turn{
			Request: Request{Chat: true, Engine: "m", Instruction: fmt.Sprintf("q%d", i)},
			Reply:   Receipt{ID: uuid.NewString(), Phase: Done, Result: "ok"},
		}
	}
	seed := Conversation{
		ID:               convID,
		Title:            "Long compacted thread",
		Updated:          time.Now(),
		Turns:            turns,
		CompactedSummary: "Summary of first 500 turns.",
		CompactedUntil:   500,
	}
	if err := taskStore(dir).write(convID+".chat", seed); err != nil {
		t.Fatal(err)
	}

	b := newChats(t, dir, rt)
	lastID := b.Snapshot().ByID[convID].Last().Reply.ID
	if _, err := b.Send(convID, lastID, Request{Engine: "m", Instruction: "turn 521", DisableAutoCompact: true}, false); err != nil {
		t.Fatalf("compacted conversation with 520 total turns hit wall: %v", err)
	}
	c := awaitChat(t, b, convID, 521, Done)
	if c.Last().Reply.Result != "turn-521-ok" {
		t.Fatalf("unexpected reply: %q", c.Last().Reply.Result)
	}

	// Verify trimCompactedArchive bounds >maxStoredTurns while keeping CompactedSummary & CompactedUntil >= 1 intact.
	huge := Conversation{
		CompactedSummary: "Rolling summary",
		CompactedUntil:   1900,
		Turns:            make([]Turn, maxStoredTurns+20),
	}
	trimCompactedArchive(&huge)
	if len(huge.Turns) >= maxStoredTurns || huge.CompactedUntil < 1 || huge.CompactedSummary != "Rolling summary" {
		t.Fatalf("trimCompactedArchive failed: len=%d until=%d summary=%q", len(huge.Turns), huge.CompactedUntil, huge.CompactedSummary)
	}
}

func TestMultiStepReActAndSubagentPromptWindowVsCost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "note.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}

	var mainCalls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Anthropic · claude-sonnet-4-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "You are a focused read-only subagent") {
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "sub finding"}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 30_000, OutputTokens: 3_000},
				}, nil
			}
			switch mainCalls.Add(1) {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "sp1",
						ToolName:   "spawn_subagent",
						ToolInput:  map[string]any{"tasks": []map[string]any{{"role": "scanner", "prompt": "scan"}}},
					}},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 12_000, OutputTokens: 400},
				}, nil
			case 2:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "rf1", ToolName: "read_file", ToolInput: map[string]any{"path": "note.txt"}}},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 16_000, OutputTokens: 500},
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "all done"}},
					StopReason: "end_turn",
					Usage:      ir.Usage{InputTokens: 20_000, OutputTokens: 600},
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "investigate", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	r := c.Last().Reply
	if r.LastPromptTokens != 20_000 || r.LastOutputTokens != 600 {
		t.Fatalf("persisted LastPromptTokens/LastOutputTokens mismatch: %+v", r)
	}
	if r.SubagentInputTokens != 30_000 || r.SubagentOutputTokens != 3_000 {
		t.Fatalf("persisted Subagent token totals mismatch: %+v", r)
	}
	// Cumulative billing = (12k+16k+20k parent + 30k sub) = 78k in; (400+500+600 + 3000) = 4500 out!
	if r.InputTokens != 78_000 || r.OutputTokens != 4_500 {
		t.Fatalf("cumulative usage mismatch: in=%d out=%d", r.InputTokens, r.OutputTokens)
	}

	stats := c.ContextStats(ContextTurnsUnlimited, "claude-sonnet-4-5")
	if stats.LastPromptTokens != 20_000 || stats.EstimatedTokens != 20_600 {
		t.Fatalf("ContextStats must use single-window LastPromptTokens+LastOutputTokens (20600), not cumulative 82500: %+v", stats)
	}
	if stats.UsagePercent != 10 {
		t.Fatalf("UsagePercent = %d, want 10 (20600/200000)", stats.UsagePercent)
	}
	wantCost := EstimateTurnCostUSD("claude-sonnet-4-5", 78_000, 4_500, 0)
	if stats.EstimatedCostUSD != wantCost {
		t.Fatalf("EstimatedCostUSD = %.6f, want %.6f (must include subagents)", stats.EstimatedCostUSD, wantCost)
	}
}

func TestHierarchicalCompactionCoversEarliestTurnAndAbortsOnChunkFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var mu sync.Mutex
	var compactPrompts []string
	var failOnCall int32

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		Generate: func(ctx context.Context, system, user string) (Answer, error) {
			mu.Lock()
			compactPrompts = append(compactPrompts, user)
			callNo := int32(len(compactPrompts))
			failAt := failOnCall
			mu.Unlock()
			if failAt > 0 && callNo == failAt {
				return Answer{}, ErrModel
			}
			return Answer{Text: fmt.Sprintf("ROLLING_SUMMARY_CHUNK_%d", callNo)}, nil
		},
	}})

	// Seed a >150 KiB multi-turn conversation (30 turns * ~6 KiB = ~180 KiB).
	convID := uuid.NewString()
	turns := make([]Turn, 30)
	for i := 0; i < 30; i++ {
		qPrefix := fmt.Sprintf("TURN_%02d_QUESTION", i+1)
		if i == 0 {
			qPrefix = "EARLIEST_TURN_01_SENTINEL"
		}
		turns[i] = Turn{
			Request: Request{Chat: true, Engine: "m", Instruction: qPrefix + " " + strings.Repeat("q", 1200)},
			Reply:   Receipt{ID: uuid.NewString(), Phase: Done, Result: fmt.Sprintf("TURN_%02d_ANSWER ", i+1) + strings.Repeat("a", 4800)},
		}
	}
	if err := taskStore(dir).write(convID+".chat", Conversation{
		ID:      convID,
		Title:   "Huge multi-turn thread",
		Updated: time.Now(),
		Turns:   turns,
	}); err != nil {
		t.Fatal(err)
	}

	b := newChats(t, dir, rt)

	// 1. If chunk #2 fails in multi-chunk compaction, Compact MUST abort without advancing CompactedUntil!
	mu.Lock()
	failOnCall = 2
	mu.Unlock()
	if err := b.Compact(context.Background(), convID, "m"); err == nil {
		t.Fatal("expected multi-chunk compaction error when chunk #2 fails")
	}
	if got := b.Snapshot().ByID[convID]; got.CompactedUntil != 0 || got.CompactedSummary != "" {
		t.Fatalf("failed multi-chunk compaction advanced CompactedUntil! until=%d summary=%q", got.CompactedUntil, got.CompactedSummary)
	}

	// 2. Successful hierarchical compaction covers ALL chunks chronologically starting at Turn #1!
	mu.Lock()
	compactPrompts = nil
	failOnCall = 0
	mu.Unlock()
	if err := b.Compact(context.Background(), convID, "m"); err != nil {
		t.Fatalf("hierarchical Compact failed: %v", err)
	}

	mu.Lock()
	prompts := slices.Clone(compactPrompts)
	mu.Unlock()
	if len(prompts) < 3 {
		t.Fatalf("expected >=3 chronological compaction chunks for >150 KiB conversation, got %d", len(prompts))
	}
	if !strings.Contains(prompts[0], "EARLIEST_TURN_01_SENTINEL") {
		t.Fatal("first compaction chunk dropped earliest Turn #1!")
	}
	if !strings.Contains(prompts[1], "ROLLING_SUMMARY_CHUNK_1") {
		t.Fatal("second compaction chunk did not carry rolling summary from chunk 1!")
	}
	if !strings.Contains(prompts[len(prompts)-1], "TURN_30_QUESTION") {
		t.Fatal("last compaction chunk missing latest Turn #30!")
	}
	compacted := b.Snapshot().ByID[convID]
	wantFinal := fmt.Sprintf("ROLLING_SUMMARY_CHUNK_%d", len(prompts))
	if compacted.CompactedUntil != 30 || compacted.CompactedSummary != wantFinal {
		t.Fatalf("unexpected persisted hierarchical summary: until=%d summary=%q want=%q", compacted.CompactedUntil, compacted.CompactedSummary, wantFinal)
	}
}

func TestForkAndRewindRestoreTodosTeamTasksAndPlanMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls.Add(1) {
			case 1:
				// Turn 1: set Todo1, TeamTask1, and enter PlanMode=true.
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "td1", ToolName: "todo_write", ToolInput: map[string]any{
							"todos": []any{map[string]any{"id": "t1", "content": "Turn 1 todo", "status": "in_progress"}},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "tm1", ToolName: "team_task_create", ToolInput: map[string]any{
							"title": "Turn 1 task", "description": "Initial scope",
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "pm1", ToolName: "enter_plan_mode", ToolInput: map[string]any{
							"title": "Turn 1 plan",
						}},
					},
					StopReason: "tool_use",
				}, nil
			case 2:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn 1 done"}}}, nil
			case 3:
				// Turn 2: add Turn 2 todo & Turn 2 team task.
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "td2", ToolName: "todo_write", ToolInput: map[string]any{
							"todos": []any{
								map[string]any{"id": "t1", "content": "Turn 1 todo", "status": "completed"},
								map[string]any{"id": "t2", "content": "Turn 2 future todo", "status": "pending"},
							},
						}},
						{Kind: ir.BlockToolUse, ToolCallID: "tm2", ToolName: "team_task_create", ToolInput: map[string]any{
							"title": "Turn 2 future task", "description": "Future scope",
						}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn 2 done"}}}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "turn 1", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	c1 := awaitChat(t, b, id, 1, Done)
	turn1ID := c1.Turns[0].Reply.ID
	if !c1.PlanMode || len(c1.Todos) != 1 || len(c1.TeamTasks) != 1 {
		t.Fatalf("turn 1 state mismatch: plan=%v todos=%+v team=%+v", c1.PlanMode, c1.Todos, c1.TeamTasks)
	}

	// Turn 2 runs after disabling PlanMode on thread.
	if err := b.SetPlanMode(id, false); err != nil {
		t.Fatal(err)
	}
	// Restore Turn 1's snapshot to PlanMode=true before Turn 2 by checking SetPlanMode -> wait:
	// SetPlanMode updated Turn 1's snapshot! Instead, toggle PlanMode=true back on Turn 1, then run Turn 2 and exit plan mode via SetPlanMode after Turn 2!
	if err := b.SetPlanMode(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Send(id, turn1ID, Request{Engine: "m", Instruction: "turn 2", WorkDir: work}, false); err != nil {
		t.Fatal(err)
	}
	c2 := awaitChat(t, b, id, 2, Done)
	turn2ID := c2.Turns[1].Reply.ID
	if err := b.SetPlanMode(id, false); err != nil {
		t.Fatal(err)
	}
	c2 = b.Snapshot().ByID[id]
	if c2.PlanMode || len(c2.Todos) != 2 || len(c2.TeamTasks) != 2 {
		t.Fatalf("turn 2 state mismatch: plan=%v todos=%+v team=%+v", c2.PlanMode, c2.Todos, c2.TeamTasks)
	}

	// 1. Fork at Turn 1 -> MUST restore Turn 1's exact Todos/TeamTasks/PlanMode=true (discarding Turn 2's future tasks!).
	forkID, err := b.Fork(id, turn1ID)
	if err != nil {
		t.Fatal(err)
	}
	fork := b.Snapshot().ByID[forkID]
	if !fork.PlanMode || len(fork.Todos) != 1 || fork.Todos[0].ID != "t1" || len(fork.TeamTasks) != 1 || fork.TeamTasks[0].Title != "Turn 1 task" {
		t.Fatalf("Fork at Turn 1 did not restore Turn 1 state: plan=%v todos=%+v team=%+v", fork.PlanMode, fork.Todos, fork.TeamTasks)
	}

	// 2. Rewind original thread to Turn 2 (removing Turn 2) -> MUST restore Turn 1's exact Todos/TeamTasks/PlanMode=true!
	if _, err := b.Rewind(id, turn2ID, false); err != nil {
		t.Fatal(err)
	}
	rewound := b.Snapshot().ByID[id]
	if !rewound.PlanMode || len(rewound.Todos) != 1 || rewound.Todos[0].ID != "t1" || len(rewound.TeamTasks) != 1 || rewound.TeamTasks[0].Title != "Turn 1 task" {
		t.Fatalf("Rewind to Turn 2 did not restore Turn 1 state: plan=%v todos=%+v team=%+v", rewound.PlanMode, rewound.Todos, rewound.TeamTasks)
	}
}

func TestDeleteAndFullRewindCleanUpOwnedArtifactsAndJobs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	// Create existing file to edit (produces undo backup), large file to read (produces spill file),
	// managed pasted image inside dataDir/assistant/attachments/, and external user image in work/.
	editTarget := filepath.Join(work, "target.txt")
	if err := os.WriteFile(editTarget, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(work, "huge.txt")
	if err := os.WriteFile(bigFile, []byte(strings.Repeat("SPILL_DATA_LINE\n", 2200)), 0600); err != nil {
		t.Fatal(err)
	}
	attDir := filepath.Join(dir, "assistant", "attachments")
	if err := os.MkdirAll(attDir, 0700); err != nil {
		t.Fatal(err)
	}
	managedImg := filepath.Join(attDir, "clip_test.png")
	if err := os.WriteFile(managedImg, minimalValidPNG, 0600); err != nil {
		t.Fatal(err)
	}
	userImg := filepath.Join(work, "user_keep.png")
	if err := os.WriteFile(userImg, minimalValidPNG, 0600); err != nil {
		t.Fatal(err)
	}

	sleepCmd := "sleep 30"
	if runtime.GOOS == "windows" {
		sleepCmd = "ping -n 30 127.0.0.1 >nul"
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1)%2 == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "target.txt", "content": "after"}},
						{Kind: ir.BlockToolUse, ToolCallID: "r1", ToolName: "read_file", ToolInput: map[string]any{"path": "huge.txt"}},
						{Kind: ir.BlockToolUse, ToolCallID: "j1", ToolName: "job_start", ToolInput: map[string]any{"command": sleepCmd, "timeout_seconds": 30}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "artifacts created"}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "create artifacts and start job",
		WorkDir:        work,
		ImagePaths:     []string{managedImg, userImg},
		PermissionMode: PermAuto,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	bakPath := c.Turns[0].Reply.Steps[0].UndoBackupPath
	spillPath := c.Turns[0].Reply.Steps[1].SpilledPath
	if bakPath == "" || spillPath == "" {
		t.Fatalf("expected backup and spill paths, got steps=%+v", c.Turns[0].Reply.Steps)
	}
	if _, err := os.Stat(bakPath); err != nil {
		t.Fatalf("backup missing before delete: %v", err)
	}
	if _, err := os.Stat(spillPath); err != nil {
		t.Fatalf("spill missing before delete: %v", err)
	}

	if err := b.Delete(id, c.Last().Reply.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	// Managed artifacts & background job MUST be cleaned up!
	if _, err := os.Stat(bakPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Delete left undo backup on disk: %q err=%v", bakPath, err)
	}
	if _, err := os.Stat(spillPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Delete left spill file on disk: %q err=%v", spillPath, err)
	}
	if _, err := os.Stat(managedImg); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Delete left managed attachment on disk: %q err=%v", managedImg, err)
	}
	// External user image outside dataDir/assistant/ MUST NEVER be deleted!
	if _, err := os.Stat(userImg); err != nil {
		t.Fatalf("Delete removed user file outside dataDir/assistant/: %v", err)
	}
	job1, _ := rt.Jobs().Output("job_1")
	if job1.Status != JobStatusKilled {
		t.Fatalf("Delete did not stop conversation background job: %+v", job1)
	}

	// Verify Full Rewind (idx == 0, Scene B) preserves Turn 0's RestoredImagePaths
	// for the composer while cleaning up discarded Turn 1 images, ALL undo backups/spill, and stopping jobs!
	managedImg0 := filepath.Join(attDir, "clip_rewind_turn0.png")
	if err := os.WriteFile(managedImg0, minimalValidPNG, 0600); err != nil {
		t.Fatal(err)
	}
	managedImg1 := filepath.Join(attDir, "clip_rewind_turn1.png")
	if err := os.WriteFile(managedImg1, minimalValidPNG, 0600); err != nil {
		t.Fatal(err)
	}
	id2, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "create artifacts for full rewind turn 0",
		WorkDir:        work,
		ImagePaths:     []string{managedImg0},
		PermissionMode: PermAuto,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c2 := awaitChat(t, b, id2, 1, Done)
	bakPath0 := c2.Turns[0].Reply.Steps[0].UndoBackupPath
	spillPath0 := c2.Turns[0].Reply.Steps[1].SpilledPath

	if _, err := b.Send(id2, c2.Last().Reply.ID, Request{
		Engine:         "m",
		Instruction:    "create artifacts for full rewind turn 1",
		WorkDir:        work,
		ImagePaths:     []string{managedImg1},
		PermissionMode: PermAuto,
	}, false); err != nil {
		t.Fatal(err)
	}
	c2 = awaitChat(t, b, id2, 2, Done)
	bakPath1 := c2.Turns[1].Reply.Steps[0].UndoBackupPath
	spillPath1 := c2.Turns[1].Reply.Steps[1].SpilledPath

	rewindRes, err := b.Rewind(id2, c2.Turns[0].Reply.ID, false)
	if err != nil {
		t.Fatalf("Full Rewind failed: %v", err)
	}
	if !slices.Equal(rewindRes.RestoredImagePaths, []string{managedImg0}) {
		t.Fatalf("Full Rewind RestoredImagePaths = %#v, want [%q]", rewindRes.RestoredImagePaths, managedImg0)
	}
	// Turn 0's restored image MUST stay on disk so the composer can show & resend it!
	if _, err := os.Stat(managedImg0); err != nil {
		t.Fatalf("Full Rewind deleted Turn 0 RestoredImagePaths: %v", err)
	}
	// Discarded Turn 1 image and ALL undo backups + spill files MUST be cleaned up!
	if _, err := os.Stat(managedImg1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Full Rewind left discarded Turn 1 image: %v", err)
	}
	for _, p := range []string{bakPath0, spillPath0, bakPath1, spillPath1} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Full Rewind left artifact %q: %v", p, err)
		}
	}
	job2, _ := rt.Jobs().Output("job_2")
	if job2.Status != JobStatusKilled {
		t.Fatalf("Full Rewind did not stop background job: %+v", job2)
	}
}

func TestCanceledTurnExpiresPendingPlanAndQuestionCards(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var mode atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if mode.Load() == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "ep1",
						ToolName:   "exit_plan_mode",
						ToolInput:  map[string]any{"title": "Pending Plan", "plan": "## Step 1"},
					}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{{
					Kind:       ir.BlockToolUse,
					ToolCallID: "aq1",
					ToolName:   "ask_user_question",
					ToolInput:  map[string]any{"question": "Pick one", "options": []any{"A", "B"}},
				}},
				StopReason: "tool_use",
			}, nil
		},
	}})

	b := newChats(t, dir, rt)

	// 1. Stop turn while paused on exit_plan_mode -> PlanState must no longer be PlanAwaitingApproval!
	mode.Store(1)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "submit plan"}, false)
	if err != nil {
		t.Fatal(err)
	}
	livePlan := awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingPlan && s.PendingStepID != "" })
	if err := b.Stop(id, livePlan.TurnID); err != nil {
		t.Fatal(err)
	}
	c1 := awaitChat(t, b, id, 1, Canceled)
	planStep := c1.Last().Reply.Steps[0]
	if planStep.PlanState == nil || planStep.PlanState.Status != PlanRejected || planStep.PlanState.Active {
		t.Fatalf("canceled turn left pending PlanState clickable: %+v", planStep.PlanState)
	}

	// 2. Stop turn while paused on ask_user_question -> Question must be marked Answered (non-pending)!
	mode.Store(2)
	if _, err := b.Send(id, c1.Last().Reply.ID, Request{Engine: "m", Instruction: "ask question"}, false); err != nil {
		t.Fatal(err)
	}
	liveQ := awaitLive(t, b, id, func(s LiveTurnState) bool { return s.WaitingQuestion && s.PendingStepID != "" })
	if err := b.Stop(id, liveQ.TurnID); err != nil {
		t.Fatal(err)
	}
	c2 := awaitChat(t, b, id, 2, Canceled)
	qStep := c2.Last().Reply.Steps[0]
	if qStep.Question == nil || !qStep.Question.Answered {
		t.Fatalf("canceled turn left pending UserQuestion clickable: %+v", qStep.Question)
	}
}

func TestMidFlightSteerPersistedIntoSubsequentTurnHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("hi"), 0600); err != nil {
		t.Fatal(err)
	}

	inCall1 := make(chan struct{})
	releaseCall1 := make(chan struct{})
	var calls atomic.Int32
	var turn2SawPersistedSteer atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls.Add(1) {
			case 1:
				close(inCall1)
				<-releaseCall1
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "r1", ToolName: "read_file", ToolInput: map[string]any{"path": "a.txt"}}},
					StopReason: "tool_use",
				}, nil
			case 2:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1 steered reply"}}}, nil
			default:
				for _, msg := range req.Messages {
					for _, blk := range msg.Blocks {
						if blk.Kind == ir.BlockText && strings.Contains(blk.Text, "PERSIST_STEER_RULE_42") {
							turn2SawPersistedSteer.Store(true)
						}
					}
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2 remembered steer"}}}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "analyze a.txt", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-inCall1
	if err := b.Steer(id, "PERSIST_STEER_RULE_42: keep output JSON-only"); err != nil {
		t.Fatal(err)
	}
	close(releaseCall1)

	c1 := awaitChat(t, b, id, 1, Done)
	if !slices.Equal(c1.Last().Reply.SteeredMessages, []string{"PERSIST_STEER_RULE_42: keep output JSON-only"}) {
		t.Fatalf("Receipt.SteeredMessages not persisted: %#v", c1.Last().Reply.SteeredMessages)
	}

	// Simulate app restart via Shutdown + OpenChats and verify persisted steer enters Turn 2 history!
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, rt)
	reloaded := b2.Snapshot().ByID[id]
	prior := reloaded.PreviousForTokenBudget(1, ContextTurnsUnlimited, 128_000)
	if len(prior) != 1 || !strings.Contains(prior[0].Question, "[User Steering]") || !strings.Contains(prior[0].Question, "PERSIST_STEER_RULE_42") {
		t.Fatalf("PreviousForTokenBudget lost persisted steering after restart: %+v", prior)
	}
	if _, err := b2.Send(id, reloaded.Last().Reply.ID, Request{Engine: "m", Instruction: "follow up"}, false); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b2, id, 2, Done)
	if !turn2SawPersistedSteer.Load() {
		t.Fatal("Turn 2 LLM request did not receive persisted mid-flight steer from Turn 1")
	}
}

// Regression #1: Strict undo verification refuses legacy missing hashes & corrupted backups.
func TestUndoAndRewindRefuseLegacyMissingHashAndCorruptedBackup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	target := filepath.Join(work, "doc.txt")
	if err := os.WriteFile(target, []byte("original-content"), 0600); err != nil {
		t.Fatal(err)
	}
	movedSrc := filepath.Join(work, "photo.jpg")
	if err := os.WriteFile(movedSrc, []byte("jpg-bytes"), 0600); err != nil {
		t.Fatal(err)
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
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "doc.txt", "content": "agent-v1"}},
						{Kind: ir.BlockToolUse, ToolCallID: "o1", ToolName: "organize_folder", ToolInput: map[string]any{
							"path": work,
							"plan": []map[string]any{{"name": "photo.jpg", "folder": "Media"}},
						}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "ok"}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "mutate", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turnID := c.Turns[0].Reply.ID
	writeStep := c.Turns[0].Reply.Steps[0]
	orgStep := c.Turns[0].Reply.Steps[1]

	// (a) Legacy step with empty UndoAfterSHA256 -> BOTH UndoStep and Rewind MUST refuse with ErrConflict!
	b.mu.Lock()
	mut := b.threads[id].clone()
	savedAfter := mut.Turns[0].Reply.Steps[0].UndoAfterSHA256
	mut.Turns[0].Reply.Steps[0].UndoAfterSHA256 = ""
	b.threads[id] = mut
	b.mu.Unlock()

	if err := b.UndoStep(id, turnID, writeStep.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("legacy UndoStep missing UndoAfterSHA256 err = %v, want ErrConflict", err)
	}
	if _, err := b.Rewind(id, turnID, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("legacy Rewind missing UndoAfterSHA256 err = %v, want ErrConflict", err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "agent-v1" {
		t.Fatalf("legacy step modified project file despite ErrConflict: %q", string(raw))
	}

	// Legacy UndoMoves step missing UndoMoveAfterHashes -> UndoStep MUST refuse with ErrConflict!
	b.mu.Lock()
	mut = b.threads[id].clone()
	mut.Turns[0].Reply.Steps[0].UndoAfterSHA256 = savedAfter
	savedMoveHashes := mut.Turns[0].Reply.Steps[1].UndoMoveAfterHashes
	mut.Turns[0].Reply.Steps[1].UndoMoveAfterHashes = nil
	b.threads[id] = mut
	b.mu.Unlock()

	if err := b.UndoStep(id, turnID, orgStep.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("legacy UndoMoves missing UndoMoveAfterHashes err = %v, want ErrConflict", err)
	}

	// Restore move hashes and test (b): corrupted backup file (bakSHA != UndoBeforeSHA256).
	b.mu.Lock()
	mut = b.threads[id].clone()
	mut.Turns[0].Reply.Steps[1].UndoMoveAfterHashes = savedMoveHashes
	b.threads[id] = mut
	b.mu.Unlock()

	if err := os.WriteFile(writeStep.UndoBackupPath, []byte("CORRUPTED_GARBAGE_BYTES"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.UndoStep(id, turnID, writeStep.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("UndoStep with corrupted backup err = %v, want ErrConflict", err)
	}
	if _, err := b.Rewind(id, turnID, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("Rewind with corrupted backup err = %v, want ErrConflict", err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "agent-v1" {
		t.Fatalf("corrupted backup overwrote project file: %q", string(raw))
	}
}

// Regression #3: Reverting project files NEVER creates or alters any user .bak file.
func TestUndoRevertNeverCreatesOrAltersProjectBakFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	target := filepath.Join(work, "config.yaml")
	userBak := target + ".bak"
	if err := os.WriteFile(target, []byte("mode: prod\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userBak, []byte("USER_PRECIOUS_BAK_SENTINEL"), 0600); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(work, "plain.txt")
	if err := os.WriteFile(plain, []byte("plain-v0\n"), 0600); err != nil {
		t.Fatal(err)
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
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "config.yaml", "content": "mode: staging\n"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w2", ToolName: "write_file", ToolInput: map[string]any{"path": "plain.txt", "content": "plain-v1\n"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w3", ToolName: "write_file", ToolInput: map[string]any{"path": "created.txt", "content": "new-file\n"}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "edit files", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turnID := c.Turns[0].Reply.ID
	steps := c.Turns[0].Reply.Steps

	for i := len(steps) - 1; i >= 0; i-- {
		if err := b.UndoStep(id, turnID, steps[i].ID); err != nil {
			t.Fatalf("UndoStep[%d] failed: %v", i, err)
		}
	}
	if raw, _ := os.ReadFile(target); string(raw) != "mode: prod\n" {
		t.Fatalf("config.yaml not reverted: %q", string(raw))
	}
	if rawBak, err := os.ReadFile(userBak); err != nil || string(rawBak) != "USER_PRECIOUS_BAK_SENTINEL" {
		t.Fatalf("pre-existing user .bak file was altered or removed: err=%v content=%q", err, string(rawBak))
	}
	if _, err := os.Stat(plain + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revert created unexpected plain.txt.bak: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created.txt was not removed by checked revert: err=%v", err)
	}
}

// Regression #4: UndoStep & Rewind persist in-memory state first, defer backup
// deletion until .chat save succeeds, and RetrySave converges to Undone=true!
func TestUndoStepAndRewindPersistSafeOnDiskWriteFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	fileA := filepath.Join(work, "a.txt")
	if err := os.WriteFile(fileA, []byte("a-orig"), 0600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "a.txt", "content": "a-mod"}}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "modify a.txt", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	step := c.Turns[0].Reply.Steps[0]
	bakPath := step.UndoBackupPath
	if bakPath == "" {
		t.Fatal("missing undo backup path")
	}

	// Simulate .chat disk write failure by pointing b.disk.root at a regular file.
	blocker := filepath.Join(t.TempDir(), "not_a_dir")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	origRoot := b.disk.root
	b.disk.root = blocker
	b.mu.Unlock()

	err = b.UndoStep(id, c.Turns[0].Reply.ID, step.ID)
	if !errors.Is(err, ErrStore) {
		t.Fatalf("UndoStep with failed .chat write err = %v, want ErrStore", err)
	}
	// Target file reverted, in-memory thread ALREADY records Undone=true, SaveFailed=true,
	// AND backup file is NOT prematurely deleted!
	if raw, _ := os.ReadFile(fileA); string(raw) != "a-orig" {
		t.Fatalf("target file not reverted: %q", string(raw))
	}
	snap := b.Snapshot()
	if !snap.SaveFailed {
		t.Fatal("expected SaveFailed=true after failed .chat write")
	}
	if !snap.ByID[id].Turns[0].Reply.Steps[0].Undone {
		t.Fatal("in-memory thread lost Undone=true when .chat write failed!")
	}
	if _, statErr := os.Stat(bakPath); statErr != nil {
		t.Fatalf("backup file was prematurely deleted before .chat save succeeded: %v", statErr)
	}

	// Restore disk root -> RetrySave MUST persist Undone=true AND remove the queued backup!
	b.mu.Lock()
	b.disk.root = origRoot
	b.mu.Unlock()
	if err := b.RetrySave(); err != nil {
		t.Fatalf("RetrySave failed: %v", err)
	}
	if b.Snapshot().SaveFailed {
		t.Fatal("SaveFailed still true after RetrySave")
	}
	if _, statErr := os.Stat(bakPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("queued backup was not cleaned up after RetrySave succeeded: %v", statErr)
	}

	// Reopen from disk -> persisted .chat MUST record Undone=true!
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, rt)
	if !b2.Snapshot().ByID[id].Turns[0].Reply.Steps[0].Undone {
		t.Fatal("reloaded .chat restored Undone=false instead of persisted Undone=true!")
	}

	// Also verify partial Rewind (idx > 0) with failed .chat write persists truncated state in memory
	// and keeps backup intact until RetrySave() succeeds!
	fileB := filepath.Join(work, "b.txt")
	if err := os.WriteFile(fileB, []byte("b-orig"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls2 atomic.Int32
	rt2 := NewRuntime()
	rt2.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch calls2.Add(1) {
			case 1:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1"}}}, nil
			case 2:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "wb", ToolName: "write_file", ToolInput: map[string]any{"path": "b.txt", "content": "b-mod"}}},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2"}}}, nil
			}
		},
	}})
	dir2 := t.TempDir()
	b3 := newChats(t, dir2, rt2)
	idR, err := b3.Send("", "", Request{Engine: "m", Instruction: "t1", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	cR1 := awaitChat(t, b3, idR, 1, Done)
	if _, err := b3.Send(idR, cR1.Last().Reply.ID, Request{Engine: "m", Instruction: "t2", WorkDir: work, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	cR2 := awaitChat(t, b3, idR, 2, Done)
	bakB := cR2.Turns[1].Reply.Steps[0].UndoBackupPath

	b3.mu.Lock()
	origRoot3 := b3.disk.root
	b3.disk.root = blocker
	b3.mu.Unlock()

	if _, err := b3.Rewind(idR, cR2.Turns[1].Reply.ID, true); !errors.Is(err, ErrStore) {
		t.Fatalf("Rewind with failed .chat write err = %v, want ErrStore", err)
	}
	if raw, _ := os.ReadFile(fileB); string(raw) != "b-orig" {
		t.Fatalf("Rewind did not revert b.txt: %q", string(raw))
	}
	if len(b3.Snapshot().ByID[idR].Turns) != 1 || !b3.Snapshot().SaveFailed {
		t.Fatalf("Rewind failed to preserve in-memory truncated state: turns=%d saveFailed=%v", len(b3.Snapshot().ByID[idR].Turns), b3.Snapshot().SaveFailed)
	}
	if _, err := os.Stat(bakB); err != nil {
		t.Fatalf("Rewind prematurely deleted backup before .chat save succeeded: %v", err)
	}

	b3.mu.Lock()
	b3.disk.root = origRoot3
	b3.mu.Unlock()
	if err := b3.RetrySave(); err != nil {
		t.Fatalf("RetrySave after Rewind failed: %v", err)
	}
	if _, err := os.Stat(bakB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RetrySave did not clean up queued Rewind backup: %v", err)
	}
}

// Regression #7: RegenerateWith unconditionally applies cleared WorkDir, cleared Reviewer, and PlanMode.
func TestRegenerateWithAppliesClearedWorkDirReviewerAndPlanMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	blockedTarget := filepath.Join(work, "must_not_write.txt")

	var callNum atomic.Int32
	var sawPlanDirectiveOnRegen atomic.Bool
	rt := NewRuntime()
	rt.SetSources([]Source{
		{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				n := callNum.Add(1)
				switch n {
				case 1:
					return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1 ok"}}}, nil
				case 2:
					return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2 initial"}}}, nil
				case 3:
					if strings.Contains(req.System, `<plan_mode active="true">`) {
						sawPlanDirectiveOnRegen.Store(true)
					}
					return inference.TurnResponse{
						Blocks: []ir.ContentBlock{{
							Kind:       ir.BlockToolUse,
							ToolCallID: "w_plan",
							ToolName:   "write_file",
							ToolInput:  map[string]any{"path": blockedTarget, "content": "should be blocked"},
						}},
						StopReason: "tool_use",
					}, nil
				default:
					return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2 regenerated in plan mode"}}}, nil
				}
			},
		},
		{
			ID:       "rev",
			Label:    "Reviewer",
			Generate: func(ctx context.Context, sys, user string) (Answer, error) { return Answer{Text: "rev"}, nil },
		},
	})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "turn 1", WorkDir: work, Reviewer: "rev", PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c1 := awaitChat(t, b, id, 1, Done)
	if _, err := b.Send(id, c1.Last().Reply.ID, Request{Engine: "m", Instruction: "turn 2", WorkDir: work, Reviewer: "rev", PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 2, Done)

	// Explicitly clear WorkDir & Reviewer AND enable PlanMode=true via RegenerateWith!
	if err := b.RegenerateWith(id, Request{
		Engine:         "m",
		WorkDir:        "",
		Reviewer:       "",
		PlanMode:       true,
		PermissionMode: PermAuto,
	}); err != nil {
		t.Fatalf("RegenerateWith failed: %v", err)
	}
	regen := awaitChat(t, b, id, 2, Done)
	if regen.Last().Request.WorkDir != "" {
		t.Fatalf("RegenerateWith did not clear WorkDir: got %q", regen.Last().Request.WorkDir)
	}
	if regen.WorkDir != "" {
		t.Fatalf("Conversation.WorkDir not cleared on RegenerateWith: got %q", regen.WorkDir)
	}
	if regen.Last().Request.Reviewer != "" {
		t.Fatalf("RegenerateWith did not clear Reviewer: got %q", regen.Last().Request.Reviewer)
	}
	if !regen.Last().Request.PlanMode || !regen.PlanMode {
		t.Fatalf("RegenerateWith did not apply PlanMode=true: req=%v conv=%v", regen.Last().Request.PlanMode, regen.PlanMode)
	}
	if !sawPlanDirectiveOnRegen.Load() {
		t.Fatal("regenerated turn did not receive Plan Mode directive")
	}
	if len(regen.Last().Reply.Steps) != 1 || regen.Last().Reply.Steps[0].Status != StepDenied {
		t.Fatalf("write_file was not blocked by Plan Mode on regenerate: %+v", regen.Last().Reply.Steps)
	}
	if _, err := os.Stat(blockedTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("write_file wrote to disk despite PlanMode=true on RegenerateWith!")
	}
}

// Regression #8: Compact and AskSide (/btw) enforce ErrModelChanged before calling a new model.
func TestCompactAndAskSideEnforceModelSwitchGuard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var engBCalls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{
		{
			ID:    "eng-a",
			Label: "Model A",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "secret alpha context"}}}, nil
			},
		},
		{
			ID:    "eng-b",
			Label: "Model B",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				engBCalls.Add(1)
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "eng-b output"}}}, nil
			},
		},
	})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "eng-a", Instruction: "confidential turn 1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b, id, 1, Done)

	// Without allowModelSwitch, BOTH Compact and AskSide MUST reject eng-b with ErrModelChanged and 0 calls!
	if err := b.Compact(context.Background(), id, "eng-b"); !errors.Is(err, ErrModelChanged) {
		t.Fatalf("Compact engine switch err = %v, want ErrModelChanged", err)
	}
	if _, err := b.AskSide(context.Background(), id, "eng-b", "what did we say?"); !errors.Is(err, ErrModelChanged) {
		t.Fatalf("AskSide engine switch err = %v, want ErrModelChanged", err)
	}
	if engBCalls.Load() != 0 {
		t.Fatalf("eng-b was invoked %d times despite ErrModelChanged!", engBCalls.Load())
	}

	// Explicit allowModelSwitch=true succeeds cleanly for both AskSideWithOptions and CompactWithOptions!
	ans, err := b.AskSideWithOptions(context.Background(), id, "eng-b", "what did we say?", true)
	if err != nil || ans != "eng-b output" {
		t.Fatalf("AskSideWithOptions(allow=true) failed: ans=%q err=%v", ans, err)
	}
	if err := b.CompactWithOptions(context.Background(), id, "eng-b", true); err != nil {
		t.Fatalf("CompactWithOptions(allow=true) failed: %v", err)
	}
	if engBCalls.Load() != 2 || b.Snapshot().ByID[id].CompactedUntil != 1 {
		t.Fatalf("explicit opt-in did not execute as expected: calls=%d until=%d", engBCalls.Load(), b.Snapshot().ByID[id].CompactedUntil)
	}
}

// Regression #13: Cross-turn persistent outbound ledger survives restarts/forks,
// and DeliveryUncertain transitions the turn to Uncertain while blocking follow-ups.
func TestPersistentOutboundLedgerAcrossTurnsRestartAndUncertainPhase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mailCalls atomic.Int32
	var failUncertain atomic.Bool
	var turn2BlockedMsg atomic.Value

	rt := NewRuntime()
	rt.sendMail = func(ctx context.Context, d Delivery, runID, body string) error {
		mailCalls.Add(1)
		if failUncertain.Load() {
			return ErrSend
		}
		return nil
	}

	var modelCalls atomic.Int32
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch modelCalls.Add(1) {
			case 1, 3:
				// Turn 1 (first run) & Turn 2 (after restart): attempt exact same SMTP notification.
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: fmt.Sprintf("mail_%d", modelCalls.Load()),
						ToolName:   "send_notification",
						ToolInput: map[string]any{
							"channel":  "smtp",
							"address":  "ops@example.org",
							"message":  "Deploy notice #1",
							"server":   "smtp.example.org:587",
							"account":  "bot@example.org",
							"password": "secret",
						},
					}},
					StopReason: "tool_use",
				}, nil
			case 2:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn 1 finished"}}}, nil
			default:
				for _, blk := range req.Messages[len(req.Messages)-1].Blocks {
					if blk.Kind == ir.BlockToolResult {
						turn2BlockedMsg.Store(blk.ToolOutput)
					}
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn 2 respected ledger"}}}, nil
			}
		},
	}})

	// Part A: Sent outbound in Turn 1 persists across restart and blocks duplicate in Turn 2!
	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "send deploy notice", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c1 := awaitChat(t, b, id, 1, Done)
	if len(c1.OutboundAttempts) != 1 || c1.OutboundAttempts[0].Status != OutboundStatusSent {
		t.Fatalf("expected 1 persisted sent OutboundAttempt, got %+v", c1.OutboundAttempts)
	}
	if mailCalls.Load() != 1 {
		t.Fatalf("expected 1 mail call in Turn 1, got %d", mailCalls.Load())
	}

	// Reopen from disk to prove cross-restart persistence!
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, rt)
	reloaded := b2.Snapshot().ByID[id]
	if len(reloaded.OutboundAttempts) != 1 || reloaded.OutboundAttempts[0].Status != OutboundStatusSent {
		t.Fatalf("OutboundAttempts lost across restart: %+v", reloaded.OutboundAttempts)
	}
	if _, err := b2.Send(id, reloaded.Last().Reply.ID, Request{Engine: "m", Instruction: "try sending again", WorkDir: work, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	awaitChat(t, b2, id, 2, Done)
	if mailCalls.Load() != 1 {
		t.Fatalf("Turn 2 resent already-delivered notification after restart! mailCalls=%d", mailCalls.Load())
	}
	if msg, _ := turn2BlockedMsg.Load().(string); !strings.Contains(msg, "DUPLICATE_OUTBOUND_BLOCKED") {
		t.Fatalf("expected DUPLICATE_OUTBOUND_BLOCKED on Turn 2, got %q", msg)
	}

	// Fork MUST also copy OutboundAttempts so forked chats do not silently resend!
	forkID, err := b2.Fork(id, "")
	if err != nil {
		t.Fatalf("Fork failed: %v", err)
	}
	forkConv := b2.Snapshot().ByID[forkID]
	if len(forkConv.OutboundAttempts) != 1 || forkConv.OutboundAttempts[0].Status != OutboundStatusSent {
		t.Fatalf("Fork did not inherit OutboundAttempts: %+v", forkConv.OutboundAttempts)
	}

	// Part B: DeliveryUncertain transitions Turn to Uncertain (NOT Done) and blocks auto follow-ups!
	failUncertain.Store(true)
	modelCalls.Store(0)
	mailCalls.Store(0)
	started := make(chan struct{})
	release := make(chan struct{})
	rt2 := NewRuntime()
	rt2.sendMail = func(ctx context.Context, d Delivery, runID, body string) error {
		mailCalls.Add(1)
		return ErrSend
	}
	var calls2 atomic.Int32
	rt2.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls2.Add(1) == 1 {
				close(started)
				<-release
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "u1",
						ToolName:   "send_notification",
						ToolInput: map[string]any{
							"channel":  "smtp",
							"address":  "ops@example.org",
							"message":  "Uncertain notice",
							"server":   "smtp.example.org:587",
							"account":  "bot@example.org",
							"password": "secret",
						},
					}},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "uncertain summary"}}}, nil
		},
	}})

	b3 := newChats(t, t.TempDir(), rt2)
	idU, err := b3.Send("", "", Request{Engine: "m", Instruction: "send uncertain", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := b3.QueueFollowUp(idU, Request{Engine: "m", Instruction: "queued follow-up"}); err != nil {
		t.Fatal(err)
	}
	close(release)

	cU := awaitChat(t, b3, idU, 1, Uncertain)
	if cU.Last().Reply.Phase != Uncertain || cU.Last().Reply.Error != "delivery_uncertain" {
		t.Fatalf("expected Uncertain phase with delivery_uncertain, got %+v", cU.Last().Reply)
	}
	if len(cU.OutboundAttempts) != 1 || cU.OutboundAttempts[0].Status != OutboundStatusUncertain {
		t.Fatalf("expected persisted uncertain OutboundAttempt, got %+v", cU.OutboundAttempts)
	}
	if b3.PendingFollowUps(idU) != 1 || calls2.Load() != 2 {
		t.Fatalf("follow-up must NOT auto-dequeue on Uncertain turn: pending=%d calls=%d", b3.PendingFollowUps(idU), calls2.Load())
	}
}

// Regression #20: Late Steer() accepted right before turn completion (or at maxSteps)
// is atomically drained and preserved/dispatched as a follow-up — NEVER dropped!
func TestAtomicLateSteerPreservedAtMaxStepsAndOnPartial(t *testing.T) {
	t.Parallel()

	t.Run("late_steer_at_max_steps_dispatched_as_followup", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		inCall1 := make(chan struct{})
		releaseCall1 := make(chan struct{})
		var calls atomic.Int32
		var turn2SawSteer atomic.Bool

		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					close(inCall1)
					<-releaseCall1
					return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn1 at maxSteps"}}}, nil
				}
				lastText := extractBlocksText(req.Messages[len(req.Messages)-1].Blocks)
				if strings.Contains(lastText, "LATE_STEER_AT_MAX_STEPS") {
					turn2SawSteer.Store(true)
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "turn2 handled late steer"}}}, nil
			},
		}})

		b := newChats(t, dir, rt)
		// MaxSteps: 1 means iter==0 is the final step (iter+1 < maxSteps is false),
		// so any Steer() sent during call 1 remains buffered when runHarness returns!
		id, err := b.Send("", "", Request{Engine: "m", Instruction: "initial", MaxSteps: 1}, false)
		if err != nil {
			t.Fatal(err)
		}
		<-inCall1
		if err := b.Steer(id, "LATE_STEER_AT_MAX_STEPS"); err != nil {
			t.Fatalf("Steer failed: %v", err)
		}
		close(releaseCall1)

		c := awaitChat(t, b, id, 2, Done)
		if !turn2SawSteer.Load() {
			t.Fatal("late steer at maxSteps was dropped instead of dispatched as Turn 2!")
		}
		if c.Turns[1].Request.Instruction != "LATE_STEER_AT_MAX_STEPS" || c.Turns[1].Reply.Result != "turn2 handled late steer" {
			t.Fatalf("unexpected Turn 2 from late steer: %+v", c.Turns[1])
		}
	})

	t.Run("late_steer_on_partial_preserved_for_retry", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		inCall1 := make(chan struct{})
		releaseCall1 := make(chan struct{})
		var calls atomic.Int32

		rt := NewRuntime()
		rt.SetSources([]Source{{
			ID:    "m",
			Label: "Model",
			RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
				if calls.Add(1) == 1 {
					close(inCall1)
					<-releaseCall1
					return inference.TurnResponse{
						Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "truncated prefix"}},
						StopReason: "max_tokens",
						Partial:    true,
					}, nil
				}
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "retried steer ok"}}}, nil
			},
		}})

		b := newChats(t, dir, rt)
		id, err := b.Send("", "", Request{Engine: "m", Instruction: "long output", MaxSteps: 1}, false)
		if err != nil {
			t.Fatal(err)
		}
		<-inCall1
		if err := b.Steer(id, "LATE_STEER_ON_PARTIAL"); err != nil {
			t.Fatal(err)
		}
		close(releaseCall1)

		awaitChat(t, b, id, 1, Interrupted)
		if got := b.PendingFollowUps(id); got != 1 {
			t.Fatalf("late steer on Partial turn was dropped! pending=%d want=1", got)
		}
		if err := b.RetryFollowUp(id); err != nil {
			t.Fatalf("RetryFollowUp failed: %v", err)
		}
		c2 := awaitChat(t, b, id, 2, Done)
		if c2.Turns[1].Request.Instruction != "LATE_STEER_ON_PARTIAL" || c2.Turns[1].Reply.Result != "retried steer ok" {
			t.Fatalf("RetryFollowUp unexpected turn 2: %+v", c2.Turns[1])
		}
	})
}

// Regression #21: Zero-truncation compaction of an 80 KiB single turn across multiple
// chunks AND single-chunk model failure MUST error without advancing CompactedUntil!
func TestZeroTruncationCompactionAndSingleChunkFailureNeverAdvances(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var mu sync.Mutex
	var prompts []string
	var failAll atomic.Bool

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		Generate: func(ctx context.Context, system, user string) (Answer, error) {
			if failAll.Load() {
				return Answer{}, ErrModel
			}
			mu.Lock()
			prompts = append(prompts, user)
			n := len(prompts)
			mu.Unlock()
			return Answer{Text: fmt.Sprintf("SEG_SUMMARY_%d", n)}, nil
		},
	}})

	// (a) Single 80 KiB turn with start/mid/end sentinel markers -> split across >=2 chunks with 0 drops!
	hugeConvID := uuid.NewString()
	bigReply := "START_MARKER_80K\n" +
		strings.Repeat("alpha_line_data_1234567890\n", 1500) +
		"\nMIDDLE_MARKER_80K\n" +
		strings.Repeat("omega_line_data_0987654321\n", 1500) +
		"\nEND_MARKER_80K"
	if len(bigReply) < 75<<10 {
		t.Fatalf("expected >75 KiB single turn, got %d bytes", len(bigReply))
	}
	if err := taskStore(dir).write(hugeConvID+".chat", Conversation{
		ID:      hugeConvID,
		Title:   "Oversized single turn",
		Updated: time.Now(),
		Turns: []Turn{{
			Request: Request{Chat: true, Engine: "m", Instruction: "produce 80k report"},
			Reply:   Receipt{ID: uuid.NewString(), Phase: Done, Result: bigReply},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// (b) Small 1-turn conversation for single-chunk model failure test.
	smallConvID := uuid.NewString()
	if err := taskStore(dir).write(smallConvID+".chat", Conversation{
		ID:      smallConvID,
		Title:   "Short thread",
		Updated: time.Now(),
		Turns: []Turn{{
			Request: Request{Chat: true, Engine: "m", Instruction: "short q"},
			Reply:   Receipt{ID: uuid.NewString(), Phase: Done, Result: "short answer"},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	b := newChats(t, dir, rt)

	// Single-chunk model failure MUST return error and MUST NOT advance CompactedUntil!
	failAll.Store(true)
	if err := b.Compact(context.Background(), smallConvID, "m"); !errors.Is(err, ErrModel) {
		t.Fatalf("single-chunk Compact failure err = %v, want ErrModel", err)
	}
	if small := b.Snapshot().ByID[smallConvID]; small.CompactedUntil != 0 || small.CompactedSummary != "" {
		t.Fatalf("single-chunk failure advanced CompactedUntil! until=%d summary=%q", small.CompactedUntil, small.CompactedSummary)
	}

	// Oversized 80 KiB single turn splits cleanly across >=2 chunks seeing ALL 3 markers!
	failAll.Store(false)
	if err := b.Compact(context.Background(), hugeConvID, "m"); err != nil {
		t.Fatalf("80 KiB single-turn Compact failed: %v", err)
	}
	mu.Lock()
	gotPrompts := slices.Clone(prompts)
	mu.Unlock()
	if len(gotPrompts) < 2 {
		t.Fatalf("expected >=2 chunks for 80 KiB single turn, got %d", len(gotPrompts))
	}
	joined := strings.Join(gotPrompts, "\n")
	for _, marker := range []string{"START_MARKER_80K", "MIDDLE_MARKER_80K", "END_MARKER_80K"} {
		if !strings.Contains(joined, marker) {
			t.Fatalf("zero-truncation compaction dropped marker %q!", marker)
		}
	}
	if huge := b.Snapshot().ByID[hugeConvID]; huge.CompactedUntil != 1 || huge.CompactedSummary == "" {
		t.Fatalf("unexpected huge compacted state: until=%d summary=%q", huge.CompactedUntil, huge.CompactedSummary)
	}
}

// Regression #22: Cross-entity artifact ref-counting (scheduled tasks + drafts)
// and partial Rewind / RegenerateWith / EditAndResend artifact cleanup.
func TestCrossEntityArtifactRefCountingAndPartialCleanup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	attDir := filepath.Join(dir, "assistant", "attachments")
	if err := os.MkdirAll(attDir, 0700); err != nil {
		t.Fatal(err)
	}
	imgTask := filepath.Join(attDir, "shared_with_task.png")
	imgDraft := filepath.Join(attDir, "shared_with_draft.png")
	imgOnlyChat := filepath.Join(attDir, "chat_only.png")
	for _, p := range []string{imgTask, imgDraft, imgOnlyChat} {
		if err := os.WriteFile(p, minimalValidPNG, 0600); err != nil {
			t.Fatal(err)
		}
	}

	editFile := filepath.Join(work, "note.txt")
	if err := os.WriteFile(editFile, []byte("v0"), 0600); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(work, "big.txt")
	if err := os.WriteFile(bigFile, []byte(strings.Repeat("BIG_SPILL_LINE\n", 2200)), 0600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := calls.Add(1)
			if n%2 == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: fmt.Sprintf("w_%d", n), ToolName: "write_file", ToolInput: map[string]any{"path": "note.txt", "content": fmt.Sprintf("v%d", n)}},
						{Kind: ir.BlockToolUse, ToolCallID: fmt.Sprintf("r_%d", n), ToolName: "read_file", ToolInput: map[string]any{"path": "big.txt"}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: fmt.Sprintf("reply_%d", n)}}}, nil
		},
	}})

	// Scene A: Delete chat whose image is referenced by a scheduled task AND another image by UI draft!
	svc := testOpen(t, dir, rt)
	b := newChats(t, dir, rt)
	b.SetExternalArtifactRefProvider(func() map[string]bool {
		return map[string]bool{imgDraft: true}
	})

	idA, err := b.Send("", "", Request{
		Engine:         "m",
		Instruction:    "analyze images",
		WorkDir:        work,
		ImagePaths:     []string{imgTask, imgDraft, imgOnlyChat},
		PermissionMode: PermAuto,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	cA := awaitChat(t, b, idA, 1, Done)
	// Promote reply into a scheduled task -> Task.Request.ImagePaths contains imgTask!
	asTask, err := cA.AsTask(cA.Last().Reply.ID)
	if err != nil {
		t.Fatal(err)
	}
	asTask.Request.ImagePaths = []string{imgTask}
	if _, err := svc.ScheduleReply(asTask, Schedule{Repeat: "daily", Hour: 9}); err != nil {
		t.Fatal(err)
	}

	if err := b.Delete(idA, cA.Last().Reply.ID); err != nil {
		t.Fatalf("Delete Scene A failed: %v", err)
	}
	if _, err := os.Stat(imgTask); err != nil {
		t.Fatalf("Delete removed image still referenced by scheduled task: %v", err)
	}
	if _, err := os.Stat(imgDraft); err != nil {
		t.Fatalf("Delete removed image still referenced by external draft provider: %v", err)
	}
	if _, err := os.Stat(imgOnlyChat); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Delete left unreferenced chat-only image: %v", err)
	}

	// Scene C: Partial Rewind (idx > 0) & RegenerateWith clean up unreferenced discarded backups/spill!
	imgT0 := filepath.Join(attDir, "t0.png")
	imgT1 := filepath.Join(attDir, "t1.png")
	imgT2 := filepath.Join(attDir, "t2.png")
	for _, p := range []string{imgT0, imgT1, imgT2} {
		if err := os.WriteFile(p, minimalValidPNG, 0600); err != nil {
			t.Fatal(err)
		}
	}
	idC, err := b.Send("", "", Request{Engine: "m", Instruction: "t0", WorkDir: work, ImagePaths: []string{imgT0}, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	cC := awaitChat(t, b, idC, 1, Done)
	if _, err := b.Send(idC, cC.Last().Reply.ID, Request{Engine: "m", Instruction: "t1", WorkDir: work, ImagePaths: []string{imgT1}, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	cC = awaitChat(t, b, idC, 2, Done)
	if _, err := b.Send(idC, cC.Last().Reply.ID, Request{Engine: "m", Instruction: "t2", WorkDir: work, ImagePaths: []string{imgT2}, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	cC = awaitChat(t, b, idC, 3, Done)

	bak0, spill0 := cC.Turns[0].Reply.Steps[0].UndoBackupPath, cC.Turns[0].Reply.Steps[1].SpilledPath
	bak1, spill1 := cC.Turns[1].Reply.Steps[0].UndoBackupPath, cC.Turns[1].Reply.Steps[1].SpilledPath
	bak2, spill2 := cC.Turns[2].Reply.Steps[0].UndoBackupPath, cC.Turns[2].Reply.Steps[1].SpilledPath

	// Partial Rewind to Turn 1 -> keeps Turn 0's artifacts AND Turn 1's RestoredImagePaths,
	// cleans up Turn 1 & Turn 2's undo backups/spill and Turn 2's unreferenced image!
	resC, err := b.Rewind(idC, cC.Turns[1].Reply.ID, false)
	if err != nil {
		t.Fatalf("Partial Rewind failed: %v", err)
	}
	if !slices.Equal(resC.RestoredImagePaths, []string{imgT1}) {
		t.Fatalf("Partial Rewind RestoredImagePaths = %#v, want [%q]", resC.RestoredImagePaths, imgT1)
	}
	for _, keep := range []string{imgT0, bak0, spill0, imgT1} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("Partial Rewind removed still-needed artifact %q: %v", keep, err)
		}
	}
	for _, gone := range []string{bak1, spill1, bak2, spill2, imgT2} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Partial Rewind leaked discarded artifact %q: %v", gone, err)
		}
	}

	// Regeneration preserves previous undo operations, while discarding old output.
	if err := b.RegenerateWith(idC, Request{Engine: "m", WorkDir: work, PermissionMode: PermAuto}); err != nil {
		t.Fatalf("RegenerateWith failed: %v", err)
	}
	awaitChat(t, b, idC, 1, Done)
	if _, err := os.Stat(imgT0); err != nil {
		t.Fatalf("RegenerateWith deleted preserved Turn 0 image: %v", err)
	}
	if _, err := os.Stat(bak0); err != nil {
		t.Fatalf("lost original undo: %v", err)
	}
	for _, gone := range []string{spill0} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("RegenerateWith leaked replaced turn artifact %q: %v", gone, err)
		}
	}

	// The replacement keeps both pending undo records.
	cAfterRegen := b.Snapshot().ByID[idC]
	steps := cAfterRegen.Turns[0].Reply.Steps
	if len(steps) != 3 || !steps[0].RetainedOperation || steps[0].UndoBackupPath != bak0 {
		t.Fatalf("unexpected retained operations: %+v", steps)
	}
	bakRegen, spillRegen := steps[1].UndoBackupPath, steps[2].SpilledPath
	if err := b.EditAndResend(idC, cAfterRegen.Turns[0].Reply.ID, Request{
		Engine:         "m",
		Instruction:    "edited turn 0 without image",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}); err != nil {
		t.Fatalf("EditAndResend failed: %v", err)
	}
	awaitChat(t, b, idC, 1, Done)
	for _, kept := range []string{bak0, bakRegen} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("lost undo record %q: %v", kept, err)
		}
	}
	for _, gone := range []string{spillRegen, imgT0} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("EditAndResend leaked replaced turn artifact %q: %v", gone, err)
		}
	}
}

// Regression #25: Receipt.SubagentCostUSD persists mixed-model subagent cost
// across disk reload and drives accurate ContextStats cost accounting.
func TestReceiptSubagentCostUSDPersistsMixedModelBilling(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mainCalls atomic.Int32
	primary := Source{
		ID:    "opus",
		Label: "Anthropic · claude-opus-4",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if mainCalls.Add(1) == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "sub_mix",
						ToolName:   "spawn_subagent",
						ToolInput: map[string]any{
							"tasks": []map[string]any{{"role": "reviewer", "prompt": "check"}},
						},
					}},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 50_000, OutputTokens: 5_000},
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "done"}},
				StopReason: "end_turn",
				Usage:      ir.Usage{InputTokens: 50_000, OutputTokens: 5_000},
			}, nil
		},
	}
	reviewer := Source{
		ID:    "mini",
		Label: "OpenAI · gpt-4o-mini",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "ok"}},
				StopReason: "end_turn",
				Usage:      ir.Usage{InputTokens: 500_000, OutputTokens: 50_000},
			}, nil
		},
	}

	rt := NewRuntime()
	rt.SetSources([]Source{primary, reviewer})
	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{
		Engine:         "opus",
		Reviewer:       "mini",
		Instruction:    "run mixed subagent",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	wantSubCost := EstimateTurnCostUSD("OpenAI · gpt-4o-mini", 500_000, 50_000, 0)
	wantTotal := EstimateTurnCostUSD("Anthropic · claude-opus-4", 100_000, 10_000, 0) + wantSubCost

	if c.Last().Reply.SubagentCostUSD != wantSubCost {
		t.Fatalf("Receipt.SubagentCostUSD = %.6f, want %.6f", c.Last().Reply.SubagentCostUSD, wantSubCost)
	}

	// Reload from disk to verify persistence!
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, rt)
	reloaded := b2.Snapshot().ByID[id]
	if reloaded.Last().Reply.SubagentCostUSD != wantSubCost {
		t.Fatalf("reloaded Receipt.SubagentCostUSD = %.6f, want %.6f", reloaded.Last().Reply.SubagentCostUSD, wantSubCost)
	}

	// Even without Steps metadata, turnEstimatedCostUSD MUST use persisted Receipt.SubagentCostUSD!
	stripped := reloaded.clone()
	stripped.Turns[0].Reply.Steps = nil
	stats := stripped.ContextStats(ContextTurnsUnlimited, "Anthropic · claude-opus-4")
	diff := stats.EstimatedCostUSD - wantTotal
	if diff < 0 {
		diff = -diff
	}
	if diff > 1e-6 {
		t.Fatalf("stripped ContextStats EstimatedCostUSD = %.6f, want %.6f", stats.EstimatedCostUSD, wantTotal)
	}
}
