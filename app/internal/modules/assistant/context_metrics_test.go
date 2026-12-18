package assistant

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestModelContextBudget(t *testing.T) {
	t.Parallel()
	cases := []struct {
		model string
		want  int64
	}{
		{"", 128_000},
		{"gpt-4o", 128_000},
		{"deepseek-chat", 128_000},
		{"claude-sonnet-4-5", 200_000},
		{"Anthropic · claude-3-7-sonnet", 200_000},
		{"anthropic/claude-opus-4", 200_000},
		{"gemini-2.5-pro", 1_000_000},
		{"Local Gateway · gemini-2.5-flash", 1_000_000},
		{"google/gemini-3-pro", 1_000_000},
		{"gpt-5", 200_000},
		{"OpenAI · gpt-5-codex", 200_000},
		{"o1", 200_000},
		{"o1-preview", 200_000},
		{"o3", 200_000},
		{"OpenAI · o3-mini", 200_000},
		{"o4-mini", 200_000},
		{"openai/o4-mini-high", 200_000},
		{"grok-3", 131_072},
		{"xAI · grok-4", 131_072},
		// Guard against false positives on o1/o3/o4 substrings or provider labels.
		{"foo1-small", 128_000},
		{"pro3-local", 128_000},
		{"demo4", 128_000},
		{"Claude Proxy · gpt-4o", 128_000},
	}
	for _, tc := range cases {
		if got := ModelContextBudget(tc.model); got != tc.want {
			t.Errorf("ModelContextBudget(%q) = %d, want %d", tc.model, got, tc.want)
		}
	}
}

func TestEstimateTokens(t *testing.T) {
	t.Parallel()
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("empty EstimateTokens = %d, want 0", got)
	}
	if got := EstimateTokens("a"); got != 1 {
		t.Fatalf("single char EstimateTokens = %d, want 1", got)
	}
	if got := EstimateTokens(strings.Repeat("a", 100)); got != 25 {
		t.Fatalf("100 ASCII bytes EstimateTokens = %d, want 25", got)
	}
	if got := EstimateTokens("你好世界"); got != 6 {
		t.Fatalf("4 CJK runes EstimateTokens = %d, want 6", got)
	}
	if got := EstimateTokens(strings.Repeat("中", 100)); got != 150 {
		t.Fatalf("100 CJK runes EstimateTokens = %d, want 150", got)
	}
	// Mixed: 6 ASCII bytes (1.5 tok) + 2 CJK runes (3 tok) = 4.5 -> ceil 5
	if got := EstimateTokens("hello 你好"); got != 5 {
		t.Fatalf("mixed EstimateTokens = %d, want 5", got)
	}
}

func TestContextStatsAccuracy(t *testing.T) {
	t.Parallel()

	// 1. Empty conversation
	empty := (Conversation{}).ContextStats(0, "")
	if empty.Turns != 0 || empty.WindowTurns != 0 || empty.MaxTurns != DefaultContextTurns ||
		empty.ContextBytes != 0 || empty.MaxContextBytes != MaxContextBytes ||
		empty.EstimatedTokens != 0 || empty.BudgetTokens != 128_000 || empty.UsagePercent != 0 ||
		empty.Compacted || empty.CompactedTurns != 0 {
		t.Fatalf("unexpected empty stats: %+v", empty)
	}

	// 2. Multi-turn with real token usage
	c := Conversation{
		Title: "Design discussion",
		Turns: []Turn{
			{
				Request: Request{Instruction: "Outline architecture"},
				Reply: Receipt{
					Phase:           Done,
					Result:          "Four-layer architecture.",
					InputTokens:     10_000,
					OutputTokens:    2_000,
					CacheReadTokens: 4_000,
					ReasoningTokens: 500,
					ModelLabel:      "Anthropic · claude-sonnet-4-5",
				},
			},
			{
				Request: Request{Instruction: "Add compaction"},
				Reply: Receipt{
					Phase:           Done,
					Result:          "Compaction summarizes older turns into a concise brief.",
					InputTokens:     52_000,
					OutputTokens:    8_000,
					CacheReadTokens: 30_000,
					ReasoningTokens: 1_500,
					ModelLabel:      "Anthropic · claude-sonnet-4-5",
				},
			},
			{
				Request: Request{Instruction: "Interrupted attempt"},
				Reply: Receipt{
					Phase:       Failed,
					Error:       "model",
					InputTokens: 1_000,
				},
			},
		},
	}
	st := c.ContextStats(24, "claude-sonnet-4-5")
	if st.Turns != 2 || st.WindowTurns != 2 || st.MaxTurns != 24 {
		t.Fatalf("turn counts wrong: %+v", st)
	}
	if st.BudgetTokens != 200_000 {
		t.Fatalf("BudgetTokens = %d, want 200000", st.BudgetTokens)
	}
	if st.EstimatedTokens != 60_000 {
		t.Fatalf("EstimatedTokens = %d, want 60000 (latest done turn input+output)", st.EstimatedTokens)
	}
	if st.UsagePercent != 30 {
		t.Fatalf("UsagePercent = %d, want 30", st.UsagePercent)
	}
	if st.TotalInputTokens != 63_000 || st.TotalOutputTokens != 10_000 || st.TotalCacheTokens != 34_000 || st.TotalReasonTokens != 2_000 {
		t.Fatalf("cumulative token totals wrong: %+v", st)
	}
	if st.TotalChars <= 0 {
		t.Fatalf("expected positive TotalChars, got %d", st.TotalChars)
	}

	// 3. Post-compaction drop: latest turn is before CompactedUntil, so stats estimate from compact summary.
	c.CompactedSummary = "Goal: 4-layer design + /compact."
	c.CompactedUntil = len(c.Turns)
	afterCompact := c.ContextStats(24, "claude-sonnet-4-5")
	if !afterCompact.Compacted || afterCompact.CompactedTurns != 2 || afterCompact.WindowTurns != 0 {
		t.Fatalf("post-compaction state wrong: %+v", afterCompact)
	}
	if afterCompact.EstimatedTokens >= st.EstimatedTokens || afterCompact.EstimatedTokens <= 0 {
		t.Fatalf("expected EstimatedTokens to drop post-compaction: before=%d after=%d", st.EstimatedTokens, afterCompact.EstimatedTokens)
	}
	if afterCompact.UsagePercent >= st.UsagePercent {
		t.Fatalf("expected UsagePercent to drop post-compaction: before=%d after=%d", st.UsagePercent, afterCompact.UsagePercent)
	}

	// 4. New turn after compaction uses real post-compaction usage again.
	c.Turns = append(c.Turns, Turn{
		Request: Request{Instruction: "Next step?"},
		Reply: Receipt{
			Phase:        Done,
			Result:       "Write tests.",
			InputTokens:  4_000,
			OutputTokens: 1_000,
		},
	})
	postTurn := c.ContextStats(24, "claude-sonnet-4-5")
	if postTurn.Turns != 3 || postTurn.WindowTurns != 1 || postTurn.EstimatedTokens != 5_000 {
		t.Fatalf("post-compaction follow-up stats wrong: %+v", postTurn)
	}

	// 5. Heuristic fallback when real token counts are zero.
	heur := Conversation{
		Turns: []Turn{{
			Request: Request{Instruction: strings.Repeat("a", 400)},
			Reply:   Receipt{Phase: Done, Result: strings.Repeat("中", 200)},
		}},
	}
	hst := heur.ContextStats(12, "")
	// 400 ASCII -> 100 tok; 200 CJK -> 300 tok; total = 400 tok
	if hst.EstimatedTokens != 400 {
		t.Fatalf("heuristic EstimatedTokens = %d, want 400", hst.EstimatedTokens)
	}

	// 6. Byte-budget ratio dominates on 1M-token Gemini model.
	bigTurn := Conversation{
		Turns: []Turn{{
			Request: Request{Instruction: strings.Repeat("x", 32<<10)},
			Reply:   Receipt{Phase: Done, Result: strings.Repeat("y", 64<<10)},
		}},
	}
	bst := bigTurn.ContextStats(12, "gemini-2.5-pro")
	if bst.BudgetTokens != 1_000_000 {
		t.Fatalf("expected 1M gemini budget, got %d", bst.BudgetTokens)
	}
	if bst.ContextBytes != 96<<10 {
		t.Fatalf("ContextBytes = %d, want %d", bst.ContextBytes, 96<<10)
	}
	if bst.UsagePercent != 75 {
		t.Fatalf("UsagePercent = %d, want 75 (byte budget ratio)", bst.UsagePercent)
	}

	// 7. Clamping above 100%
	over := Conversation{
		Turns: []Turn{{
			Request: Request{Instruction: "huge"},
			Reply:   Receipt{Phase: Done, Result: "ok", InputTokens: 250_000, OutputTokens: 50_000},
		}},
	}
	if ost := over.ContextStats(12, "gpt-4o"); ost.UsagePercent != 100 {
		t.Fatalf("UsagePercent = %d, want 100 clamped", ost.UsagePercent)
	}
}

func TestExportMarkdown(t *testing.T) {
	t.Parallel()
	if got := (Conversation{}).ExportMarkdown(); !strings.HasPrefix(got, "# Conversation\n") {
		t.Fatalf("unexpected empty markdown: %q", got)
	}

	ts := time.Date(2026, 12, 12, 14, 30, 0, 0, time.UTC)
	c := Conversation{
		Title:            "Release Checklist",
		Updated:          ts,
		CompactedSummary: "- Decided to ship v20.\n- File: `app/main.go`",
		CompactedUntil:   1,
		Turns: []Turn{
			{
				Request: Request{
					Instruction: "Check build script",
					Paths:       []string{`D:\code\ssx\agent_deck\app\scripts\build.ps1`},
					Web:         Web{URL: "https://example.com/docs"},
				},
				Reply: Receipt{
					Started:      ts,
					Phase:        Done,
					ModelLabel:   "Anthropic · claude-sonnet-4-5",
					Thinking:     "Inspecting build pipeline steps.",
					Result:       "Build script looks clean.",
					InputTokens:  1200,
					OutputTokens: 300,
					Steps: []AgentStep{
						{ToolName: "read_file", Status: StepDone, Summary: "build.ps1"},
					},
				},
			},
			{
				Request: Request{Instruction: "Deploy now"},
				Reply: Receipt{
					Started: ts.Add(time.Minute),
					Phase:   Failed,
					Error:   "timeout",
				},
			},
		},
	}

	md := c.ExportMarkdown()
	for _, want := range []string{
		"# Release Checklist",
		"Updated: 2026-12-12 14:30:00",
		"Turns: 2",
		"Compacted: 1 earlier turns",
		"Tokens: 1200 in / 300 out",
		"## Compacted Summary",
		"Decided to ship v20.",
		"## Turn 1",
		"### User",
		"Check build script",
		"Attachments:",
		"build.ps1",
		"Web: https://example.com/docs",
		"### Assistant (Anthropic · claude-sonnet-4-5)",
		"<summary>Thinking</summary>",
		"Inspecting build pipeline steps.",
		"`read_file` (done): build.ps1",
		"Build script looks clean.",
		"## Turn 2",
		"[failed]",
		"> Error: timeout",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("ExportMarkdown missing %q\n--- full output ---\n%s", want, md)
		}
	}
}

func TestChatsCompactWithModelAndPersistence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var mu sync.Mutex
	var capturedHistory [][]Exchange
	var compactPrompt string
	compactStarted := make(chan struct{})
	releaseCompact := make(chan struct{})

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "primary",
		Label: "Anthropic · claude-sonnet-4-5",
		Generate: func(ctx context.Context, system, user string) (Answer, error) {
			if strings.Contains(system, "conversation compactor") {
				mu.Lock()
				compactPrompt = user
				mu.Unlock()
				select {
				case <-compactStarted:
				default:
					close(compactStarted)
				}
				select {
				case <-releaseCompact:
				case <-ctx.Done():
					return Answer{}, ctx.Err()
				}
				return Answer{Text: "- Goal: Ship AgentDeck v20\n- Key file: `app/main.go`\n- Next: Run tests"}, nil
			}
			return Answer{Text: "reply-1-" + strings.Repeat("detail ", 120)}, nil
		},
		Converse: func(ctx context.Context, system string, history []Exchange, user string) (Answer, error) {
			mu.Lock()
			cp := make([]Exchange, len(history))
			copy(cp, history)
			capturedHistory = append(capturedHistory, cp)
			mu.Unlock()
			return Answer{Text: "reply-for-" + user}, nil
		},
	}})

	b := newChats(t, dir, rt)

	// Invalid thread IDs must be rejected.
	if err := b.Compact(context.Background(), "", "primary"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty thread compact err = %v, want ErrInvalid", err)
	}
	if err := b.Compact(context.Background(), "missing-thread", "primary"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing thread compact err = %v, want ErrInvalid", err)
	}

	// Turn 1
	id, err := b.Send("", "", Request{Engine: "primary", Instruction: "First big question about app/main.go"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)

	// Turn 2
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "primary", Instruction: "Second question about v20 release"}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	beforeStats := c.ContextStats(12, "claude-sonnet-4-5")

	// Start Compact asynchronously to verify IsCompacting and concurrent Send rejection.
	compactErrCh := make(chan error, 1)
	go func() {
		compactErrCh <- b.Compact(context.Background(), id, "primary")
	}()

	select {
	case <-compactStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("compact did not invoke model")
	}

	if !b.IsCompacting(id) || !b.IsBusy(id) {
		t.Fatalf("expected IsCompacting=true and IsBusy=true while compacting")
	}
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "primary", Instruction: "blocked"}, false); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent Send while compacting err = %v, want ErrBusy", err)
	}
	if err := b.Compact(context.Background(), id, "primary"); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent Compact err = %v, want ErrBusy", err)
	}
	if err := b.Delete(id, c.Last().Reply.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("Delete while compacting err = %v, want ErrBusy", err)
	}

	close(releaseCompact)
	if err := <-compactErrCh; err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	if b.IsCompacting(id) || b.IsBusy(id) {
		t.Fatalf("expected IsCompacting=false and IsBusy=false after compact")
	}

	mu.Lock()
	gotPrompt := compactPrompt
	mu.Unlock()
	if !strings.Contains(gotPrompt, "First big question") || !strings.Contains(gotPrompt, "Second question") {
		t.Fatalf("compact prompt missing turns: %q", gotPrompt)
	}

	compacted := b.Snapshot().ByID[id]
	if compacted.CompactedUntil != 2 || !strings.Contains(compacted.CompactedSummary, "Ship AgentDeck v20") {
		t.Fatalf("unexpected compacted state: until=%d summary=%q", compacted.CompactedUntil, compacted.CompactedSummary)
	}
	afterStats := compacted.ContextStats(12, "claude-sonnet-4-5")
	if !afterStats.Compacted || afterStats.CompactedTurns != 2 || afterStats.WindowTurns != 0 {
		t.Fatalf("unexpected post-compact stats: %+v", afterStats)
	}
	if afterStats.ContextBytes >= beforeStats.ContextBytes {
		t.Fatalf("expected ContextBytes to shrink: before=%d after=%d", beforeStats.ContextBytes, afterStats.ContextBytes)
	}

	// Turn 3 after compaction should receive ONLY the compacted summary exchange.
	if _, err := b.Send(id, compacted.Last().Reply.ID, Request{Engine: "primary", Instruction: "Third question"}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 3, Done)

	// Turn 4 should receive [summary, turn3].
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "primary", Instruction: "Fourth question"}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 4, Done)

	mu.Lock()
	h3 := capturedHistory[len(capturedHistory)-2]
	h4 := capturedHistory[len(capturedHistory)-1]
	mu.Unlock()

	if len(h3) != 1 || h3[0].Question != "[Earlier conversation summary]" || !strings.Contains(h3[0].Reply, "Ship AgentDeck v20") {
		t.Fatalf("turn 3 history should contain only compacted summary, got %#v", h3)
	}
	if len(h4) != 2 || h4[0].Question != "[Earlier conversation summary]" || h4[1].Question != "Third question" {
		t.Fatalf("turn 4 history should contain [summary, turn3], got %#v", h4)
	}

	// Verify persistence across OpenChats reload.
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, rt)
	reloaded := b2.Snapshot().ByID[id]
	if reloaded.CompactedUntil != 2 || reloaded.CompactedSummary != compacted.CompactedSummary {
		t.Fatalf("compaction did not persist across reload: until=%d summary=%q", reloaded.CompactedUntil, reloaded.CompactedSummary)
	}

	// Verify OpenChats rejects corrupted CompactedUntil > len(Turns).
	if err := b2.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	corrupt := reloaded.clone()
	corrupt.CompactedUntil = len(corrupt.Turns) + 5
	if err := taskStore(dir).write(corrupt.ID+".chat", corrupt); err != nil {
		t.Fatal(err)
	}
	b3 := newChats(t, dir, rt)
	snap3 := b3.Snapshot()
	if snap3.Damaged != 1 || len(snap3.Threads) != 0 {
		t.Fatalf("expected invalid CompactedUntil to be rejected as damaged, got damaged=%d threads=%d", snap3.Damaged, len(snap3.Threads))
	}
}

func TestChatsCompactFallbackAndCancel(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	var failCompact bool
	var blockCompact chan struct{}
	var mu sync.Mutex

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID: "flaky",
		Generate: func(ctx context.Context, system, user string) (Answer, error) {
			if strings.Contains(system, "conversation compactor") {
				mu.Lock()
				fail := failCompact
				blk := blockCompact
				mu.Unlock()
				if blk != nil {
					select {
					case <-blk:
					case <-ctx.Done():
						return Answer{}, ctx.Err()
					}
				}
				if fail {
					return Answer{}, ErrModel
				}
			}
			return Answer{Text: "Long answer " + strings.Repeat("word ", 200)}, nil
		},
	}})

	b := newChats(t, dir, rt)

	id, err := b.Send("", "", Request{Engine: "flaky", Instruction: "Explain storage layers in detail"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)

	// 1. Model fails during Compact -> returns error and MUST NOT advance CompactedUntil via lossy fallback (#21).
	mu.Lock()
	failCompact = true
	mu.Unlock()

	if err := b.Compact(context.Background(), id, "flaky"); err == nil {
		t.Fatal("expected error when compaction model fails, got nil")
	}
	compacted := b.Snapshot().ByID[id]
	if compacted.CompactedUntil != 0 || compacted.CompactedSummary != "" {
		t.Fatalf("failed compaction must not advance CompactedUntil: until=%d summary=%q", compacted.CompactedUntil, compacted.CompactedSummary)
	}

	// 2. Engine switch without consent returns ErrModelChanged (#8); missing engine with consent returns ErrSource without advancing (#21).
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "flaky", Instruction: "Follow-up question"}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	if err := b.Compact(context.Background(), id, "nonexistent-engine"); !errors.Is(err, ErrModelChanged) {
		t.Fatalf("expected ErrModelChanged on unconfirmed engine switch, got %v", err)
	}
	if err := b.CompactWithOptions(context.Background(), id, "nonexistent-engine", true); !errors.Is(err, ErrSource) {
		t.Fatalf("expected ErrSource when engine missing, got %v", err)
	}
	if cur := b.Snapshot().ByID[id]; cur.CompactedUntil != 0 {
		t.Fatalf("failed missing-engine compaction must not advance CompactedUntil: %d", cur.CompactedUntil)
	}

	// 2b. Model succeeds -> advances CompactedUntil cleanly so cancel & EditAndResend invariants can be tested.
	mu.Lock()
	failCompact = false
	mu.Unlock()
	if err := b.Compact(context.Background(), id, "flaky"); err != nil {
		t.Fatalf("expected successful compaction when model recovers, got %v", err)
	}
	compacted = b.Snapshot().ByID[id]
	if compacted.CompactedUntil != 2 || compacted.CompactedSummary == "" {
		t.Fatalf("expected valid compacted summary after recovery: until=%d summary=%q", compacted.CompactedUntil, compacted.CompactedSummary)
	}

	// 3. Caller cancels ctx mid-compaction -> returns context.Canceled without corrupting state.
	mu.Lock()
	blockCompact = make(chan struct{})
	mu.Unlock()
	prevSummary := compacted.CompactedSummary

	cancelCtx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- b.Compact(cancelCtx, id, "flaky")
	}()
	deadline := time.After(3 * time.Second)
	for !b.IsCompacting(id) {
		select {
		case <-deadline:
			t.Fatal("compaction never entered active state")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Compact err = %v, want context.Canceled", err)
	}
	if b.IsCompacting(id) || b.IsBusy(id) {
		t.Fatal("thread still marked busy/compacting after cancellation")
	}
	if got := b.Snapshot().ByID[id].CompactedSummary; got != prevSummary {
		t.Fatalf("canceled compact mutated summary")
	}

	// 4. EditAndResend before CompactedUntil clears stale compaction marker.
	mu.Lock()
	blockCompact = nil
	mu.Unlock()
	if err := b.EditAndResend(id, c.Turns[0].Reply.ID, Request{Engine: "flaky", Instruction: "Edited first question"}); err != nil {
		t.Fatal(err)
	}
	edited := awaitChat(t, b, id, 1, Done)
	if edited.CompactedUntil != 0 || edited.CompactedSummary != "" {
		t.Fatalf("EditAndResend before CompactedUntil should reset compaction, got until=%d summary=%q", edited.CompactedUntil, edited.CompactedSummary)
	}
}

func TestChatsCompactWithRunTurnOnlySource(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "harness-only",
		Label: "OpenAI · gpt-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "conversation compactor") {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "Compacted via RunTurn."}},
				}, nil
			}
			if cb.OnTextDelta != nil {
				cb.OnTextDelta("Harness answer.")
			}
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "Harness answer."}},
				Usage:  ir.Usage{InputTokens: 2500, OutputTokens: 500},
			}, nil
		},
	}})
	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "harness-only", Instruction: "Hi harness"}, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = awaitChat(t, b, id, 1, Done)
	if err := b.Compact(context.Background(), id, "harness-only"); err != nil {
		t.Fatalf("RunTurn-only Compact failed: %v", err)
	}
	got := b.Snapshot().ByID[id]
	if got.CompactedUntil != 1 || got.CompactedSummary != "Compacted via RunTurn." {
		t.Fatalf("unexpected RunTurn compact result: until=%d summary=%q", got.CompactedUntil, got.CompactedSummary)
	}
}

func TestSplitCompactionChunksLossless(t *testing.T) {
	t.Parallel()

	// Build a >200 KiB conversation across 40 completed turns plus 1 failed turn.
	var turns []Turn
	for i := 0; i < 40; i++ {
		if i == 20 {
			turns = append(turns, Turn{
				Request: Request{Instruction: "failed attempt"},
				Reply:   Receipt{Phase: Failed, Error: "model"},
			})
		}
		turns = append(turns, Turn{
			Request: Request{Instruction: fmt.Sprintf("EARLY_OR_LATE_Q_%02d %s", i, strings.Repeat("q", 1200))},
			Reply:   Receipt{Phase: Done, Result: fmt.Sprintf("EARLY_OR_LATE_A_%02d %s", i, strings.Repeat("a", 4200))},
		})
	}

	chunks := SplitCompactionChunks(turns, 24<<10)
	if len(chunks) < 5 {
		t.Fatalf("expected >=5 compaction chunks for >200 KiB transcript, got %d", len(chunks))
	}

	// Verify 100% of completed turns (0..39) appear in strict chronological order with 0 drops.
	seenIdx := 0
	rolling := "Prior milestone summary."
	for ci, ch := range chunks {
		if len(ch) == 0 {
			t.Fatalf("chunk %d is empty", ci)
		}
		formatted := FormatCompactionChunk(rolling, ch, 24<<10)
		if !strings.Contains(formatted, "[Previous Summary]") || !strings.Contains(formatted, rolling) {
			t.Fatalf("chunk %d formatted prompt missing rolling summary", ci)
		}
		if len(formatted) > 24<<10 {
			t.Fatalf("chunk %d formatted prompt exceeded 24 KiB: %d", ci, len(formatted))
		}
		for _, turn := range ch {
			wantQ := fmt.Sprintf("EARLY_OR_LATE_Q_%02d", seenIdx)
			wantA := fmt.Sprintf("EARLY_OR_LATE_A_%02d", seenIdx)
			if !strings.Contains(turn.Request.Instruction, wantQ) || !strings.Contains(turn.Reply.Result, wantA) {
				t.Fatalf("chunk %d turn order/coverage mismatch at idx %d: got q=%q", ci, seenIdx, turn.Request.Instruction[:32])
			}
			if !strings.Contains(formatted, wantQ) {
				t.Fatalf("chunk %d formatted text dropped %s", ci, wantQ)
			}
			seenIdx++
		}
		rolling = fmt.Sprintf("Rolling summary after chunk %d", ci)
	}
	if seenIdx != 40 {
		t.Fatalf("SplitCompactionChunks covered %d completed turns, want 40 (zero dropped)", seenIdx)
	}

	// Oversized single turn (> maxChunkBytes) must still form a 1-turn chunk (never dropped).
	single := []Turn{{
		Request: Request{Instruction: "BIG_TURN_HEAD " + strings.Repeat("x", 10_000)},
		Reply:   Receipt{Phase: Done, Result: "BIG_ANSWER " + strings.Repeat("y", 20_000)},
	}}
	singleChunks := SplitCompactionChunks(single, 1024)
	if len(singleChunks) != 1 || len(singleChunks[0]) != 1 {
		t.Fatalf("oversized single turn was dropped: %d chunks", len(singleChunks))
	}
	fmtSingle := FormatCompactionChunk("", singleChunks[0], 1024)
	if !strings.Contains(fmtSingle, "BIG_TURN_HEAD") || len(fmtSingle) > 1024 {
		t.Fatalf("oversized single turn formatting failed: len=%d", len(fmtSingle))
	}
}

func TestContextStatsRealOccupancyVsCumulativeAndSubagentRollup(t *testing.T) {
	t.Parallel()

	c := Conversation{
		Title:      "Multi-step ReAct with subagents",
		ModelLabel: "Anthropic · claude-sonnet-4-5",
		Turns: []Turn{{
			Request: Request{Instruction: "Audit repo"},
			Reply: Receipt{
				Phase:        Done,
				Result:       "Audit complete.",
				ModelLabel:   "Anthropic · claude-sonnet-4-5",
				Calls:        5,
				InputTokens:  190_000, // 5 parent calls (~30k each = 150k) + 40k subagents
				OutputTokens: 9_000,   // 5 parent calls (~1k each = 5k) + 4k subagents
				Steps: []AgentStep{{
					ID:       "s1",
					Kind:     "subagent",
					ToolName: "spawn_subagent",
					Status:   StepDone,
					Subagents: []SubagentRun{
						{ID: "sub1", Role: "researcher", Status: StepDone, InputTokens: 25_000, OutputTokens: 2_500},
						{ID: "sub2", Role: "reviewer", Status: StepDone, InputTokens: 15_000, OutputTokens: 1_500},
					},
				}},
			},
		}},
	}

	// Fallback occupancy subtracts subagents and normalizes multi-step ReAct calls (never 199K/200K = 99%!).
	st := c.ContextStats(ContextTurnsUnlimited, "claude-sonnet-4-5")
	if st.EstimatedTokens != 31_000 {
		t.Fatalf("EstimatedTokens = %d, want 31000 (not inflated cumulative 199000)", st.EstimatedTokens)
	}
	if st.UsagePercent != 15 {
		t.Fatalf("UsagePercent = %d, want 15", st.UsagePercent)
	}
	if st.TotalInputTokens != 190_000 || st.TotalOutputTokens != 9_000 {
		t.Fatalf("cumulative billing totals wrong: in=%d out=%d", st.TotalInputTokens, st.TotalOutputTokens)
	}
	if st.SubagentInputTokens != 40_000 || st.SubagentOutputTokens != 4_000 {
		t.Fatalf("subagent totals wrong: in=%d out=%d", st.SubagentInputTokens, st.SubagentOutputTokens)
	}
	wantCost := EstimateTurnCostUSD("claude-sonnet-4-5", 190_000, 9_000, 0)
	if st.EstimatedCostUSD != wantCost {
		t.Fatalf("EstimatedCostUSD = %.6f, want %.6f (must bill parent + subagents)", st.EstimatedCostUSD, wantCost)
	}

	// Explicit LastPromptTokens override reports exact single-call window occupancy.
	liveSt := c.ContextStatsWithLastPrompt(ContextTurnsUnlimited, "claude-sonnet-4-5", 32_000, 800)
	if liveSt.LastPromptTokens != 32_000 || liveSt.EstimatedTokens != 32_800 || liveSt.UsagePercent != 16 {
		t.Fatalf("ContextStatsWithLastPrompt mismatch: %+v", liveSt)
	}
}

func TestExportLargeMarkdownOver150KiB(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	var conv Conversation
	conv.Title = "Long Architecture Review"
	for i := 0; i < 30; i++ {
		conv.Turns = append(conv.Turns, Turn{
			Request: Request{Instruction: fmt.Sprintf("Question %02d: %s", i, strings.Repeat("details ", 200))},
			Reply:   Receipt{Phase: Done, Result: fmt.Sprintf("Answer %02d: %s", i, strings.Repeat("analysis ", 500))},
		})
	}
	md := conv.ExportMarkdown()
	if len(md) <= 150<<10 {
		t.Fatalf("expected test markdown > 150 KiB, got %d bytes", len(md))
	}

	// 1. DraftFile("markdown", ...) + OpenableResult preserves .md and full >150 KiB body.
	ext, body, err := DraftFile("markdown", conv.Title, md, time.Time{})
	if err != nil || ext != ".md" || body != md {
		t.Fatalf("DraftFile(markdown) failed: ext=%q len=%d err=%v", ext, len(body), err)
	}
	outPath, err := OpenableResult(dir, ext, body)
	if err != nil {
		t.Fatalf("OpenableResult(.md) failed: %v", err)
	}
	if filepath.Ext(outPath) != ".md" {
		t.Fatalf("expected .md extension, got %q", outPath)
	}
	diskRaw, err := os.ReadFile(outPath)
	if err != nil || string(diskRaw) != md {
		t.Fatalf("OpenableResult(.md) content mismatch: err=%v len=%d want=%d", err, len(diskRaw), len(md))
	}

	// 2. ExportMarkdownToFile writes full >150 KiB .md atomically and rejects non-.md extensions.
	directPath := filepath.Join(dir, "exports", "conversation.md")
	if err := ExportMarkdownToFile(directPath, md); err != nil {
		t.Fatalf("ExportMarkdownToFile failed: %v", err)
	}
	directRaw, err := os.ReadFile(directPath)
	if err != nil || string(directRaw) != md {
		t.Fatalf("ExportMarkdownToFile content mismatch: err=%v len=%d want=%d", err, len(directRaw), len(md))
	}
	if err := ExportMarkdownToFile(filepath.Join(dir, "bad.txt"), md); !errors.Is(err, ErrInput) {
		t.Fatalf("expected ErrInput for non-.md target, got %v", err)
	}
}

func TestCompactionSegmentChunksZeroTruncationOversizedTurn(t *testing.T) {
	t.Parallel()

	// Build a single 80 KiB turn with distinct markers at 0 KiB, 40 KiB, and 79 KiB
	// plus CJK characters across chunk boundaries and mid-turn SteeredMessages.
	headChunk := "MARKER_HEAD_0K " + strings.Repeat("alpha数据块", 3000) // ~39 KiB
	midChunk := "MARKER_MID_40K " + strings.Repeat("beta日志行\n", 2600) // ~39 KiB
	tailChunk := strings.Repeat("z", 1500) + " MARKER_TAIL_79K"
	hugeReply := headChunk + midChunk + tailChunk
	if len(hugeReply) < 78<<10 {
		t.Fatalf("expected >= 78 KiB reply, got %d bytes", len(hugeReply))
	}

	conv := Conversation{
		Title: "Oversized Turn Compaction",
		Turns: []Turn{{
			Request: Request{Instruction: "MARKER_USER_Q " + strings.Repeat("q", 2048)},
			Reply: Receipt{
				Phase:           Done,
				Result:          hugeReply,
				SteeredMessages: []string{"MARKER_STEER_MSG keep every detail"},
			},
		}},
	}

	chunks := BuildCompactionSegmentChunks(conv, 32<<10)
	if len(chunks) < 3 {
		t.Fatalf("expected >= 3 sequential chunks for 80 KiB turn at 32 KiB limit, got %d", len(chunks))
	}

	// Verify 24 KiB rolling summary is preserved intact (limit raised from 16 KiB -> 32 KiB).
	rolling24K := "SUMMARY_START " + strings.Repeat("s", 24<<10) + " SUMMARY_END"
	var combined strings.Builder
	totalParts := 0
	for ci, ch := range chunks {
		if len(ch) == 0 {
			t.Fatalf("chunk %d is empty", ci)
		}
		for _, seg := range ch {
			if seg.TurnIndex != 0 || seg.TotalParts < 3 || !strings.Contains(seg.Header, "Part ") {
				t.Fatalf("unexpected segment metadata in chunk %d: %+v", ci, seg)
			}
			totalParts++
			combined.WriteString(seg.Content)
		}
		formatted := FormatCompactionSegmentChunk(rolling24K, ch)
		if !strings.Contains(formatted, "SUMMARY_START") || !strings.Contains(formatted, "SUMMARY_END") {
			t.Fatalf("chunk %d truncated 24 KiB rolling summary (expected 32 KiB cap)", ci)
		}
	}
	if totalParts < 3 {
		t.Fatalf("expected >= 3 parts, got %d", totalParts)
	}

	allText := combined.String()
	for _, marker := range []string{"MARKER_USER_Q", "MARKER_STEER_MSG", "MARKER_HEAD_0K", "MARKER_MID_40K", "MARKER_TAIL_79K"} {
		if !strings.Contains(allText, marker) {
			t.Fatalf("zero-truncation compaction dropped marker %q!", marker)
		}
	}
}

func TestContextStatsMixedModelSubagentCostPricing(t *testing.T) {
	t.Parallel()

	// Parent: Claude Opus 4 ($15/$75 per M) -> 100k in, 10k out = $1.50 + $0.75 = $2.25
	// Subagent 1: GPT-4o-mini ($0.15/$0.60 per M) -> 1,000k in, 100k out = $0.15 + $0.06 = $0.21
	// Subagent 2: Claude 3.5 Haiku ($0.80/$4.00 per M) -> 200k in, 20k out = $0.16 + $0.08 = $0.24
	// Expected total: $2.25 + $0.21 + $0.24 = $2.70 (NOT $24.75+ if billed at Opus rate!)
	sub1Cost := EstimateTurnCostUSD("OpenAI · gpt-4o-mini", 1_000_000, 100_000, 0)
	sub2Cost := EstimateTurnCostUSD("Anthropic · claude-3-5-haiku", 200_000, 20_000, 0)
	parentCost := EstimateTurnCostUSD("Anthropic · claude-opus-4", 100_000, 10_000, 0)
	wantTotal := parentCost + sub1Cost + sub2Cost
	overbilledOpus := EstimateTurnCostUSD("Anthropic · claude-opus-4", 1_300_000, 130_000, 0)

	c := Conversation{
		Title:      "Mixed-Model Subagent Cost",
		ModelLabel: "Anthropic · claude-opus-4",
		Turns: []Turn{{
			Request: Request{Instruction: "Deep audit with cheap workers"},
			Reply: Receipt{
				Phase:                Done,
				Result:               "Done.",
				ModelLabel:           "Anthropic · claude-opus-4",
				InputTokens:          1_300_000,
				OutputTokens:         130_000,
				SubagentInputTokens:  1_200_000,
				SubagentOutputTokens: 120_000,
				Steps: []AgentStep{{
					ID:       "s1",
					Kind:     "subagent",
					ToolName: "spawn_subagent",
					Status:   StepDone,
					Subagents: []SubagentRun{
						{
							ID:               "sub1",
							Role:             "scanner",
							Status:           StepDone,
							ModelLabel:       "OpenAI · gpt-4o-mini",
							InputTokens:      1_000_000,
							OutputTokens:     100_000,
							EstimatedCostUSD: sub1Cost,
						},
						{
							ID:           "sub2",
							Role:         "reviewer",
							Status:       StepDone,
							ModelLabel:   "Anthropic · claude-3-5-haiku",
							InputTokens:  200_000,
							OutputTokens: 20_000,
							// Intentionally omit EstimatedCostUSD to verify fallback to sub.ModelLabel!
						},
					},
				}},
			},
		}},
	}

	st := c.ContextStats(ContextTurnsUnlimited, "Anthropic · claude-opus-4")
	diff := st.EstimatedCostUSD - wantTotal
	if diff < 0 {
		diff = -diff
	}
	if diff > 1e-6 {
		t.Fatalf("EstimatedCostUSD = %.6f, want %.6f (overbilled Opus would be %.6f)", st.EstimatedCostUSD, wantTotal, overbilledOpus)
	}
	if st.EstimatedCostUSD >= overbilledOpus/5 {
		t.Fatalf("mixed-model cost %.6f looks overbilled at Opus rate %.6f", st.EstimatedCostUSD, overbilledOpus)
	}

	// End-to-end runHarness check: Claude Opus primary + GPT-4o-mini reviewer subagent.
	work := t.TempDir()
	dir := t.TempDir()
	var mainCalls int
	primarySrc := Source{
		ID:    "opus",
		Label: "Anthropic · claude-opus-4",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			mainCalls++
			if mainCalls == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: "sp_cost",
						ToolName:   "spawn_subagent",
						ToolInput: map[string]any{
							"tasks": []map[string]any{{"role": "reviewer", "prompt": "review briefly"}},
						},
					}},
					StopReason: "tool_use",
					Usage:      ir.Usage{InputTokens: 50_000, OutputTokens: 5_000},
				}, nil
			}
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "final review"}},
				StopReason: "end_turn",
				Usage:      ir.Usage{InputTokens: 50_000, OutputTokens: 5_000},
			}, nil
		},
	}
	reviewerSrc := Source{
		ID:    "mini",
		Label: "OpenAI · gpt-4o-mini",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			return inference.TurnResponse{
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "looks good"}},
				StopReason: "end_turn",
				Usage:      ir.Usage{InputTokens: 500_000, OutputTokens: 50_000},
			}, nil
		},
	}

	rt := NewRuntime()
	rt.SetSources([]Source{primarySrc, reviewerSrc})
	sink := newLiveSink("th-cost", "turn-cost", primarySrc.Label, nil, nil)
	broker := newApprovalBroker(nil, nil)
	outcome, err := runHarness(context.Background(), rt, dir, Request{
		Engine:         "opus",
		Reviewer:       "mini",
		Instruction:    "run reviewer",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, primarySrc, broker, sink, harnessRunOpts{threadID: "th-cost", turnID: "turn-cost", modelLabel: primarySrc.Label})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	wantSubCost := EstimateTurnCostUSD("OpenAI · gpt-4o-mini", 500_000, 50_000, 0)
	snap := sink.snapshot()
	if snap.SubagentCostUSD != wantSubCost || outcome.SubagentCostUSD != wantSubCost {
		t.Fatalf("SubagentCostUSD mismatch: snap=%.6f outcome=%.6f want=%.6f", snap.SubagentCostUSD, outcome.SubagentCostUSD, wantSubCost)
	}
	if len(snap.Steps) != 1 || len(snap.Steps[0].Subagents) != 1 || snap.Steps[0].Subagents[0].EstimatedCostUSD != wantSubCost {
		t.Fatalf("SubagentRun.EstimatedCostUSD mismatch: %+v", snap.Steps)
	}
}

func TestSubagentCachedInputsChargedOnce(t *testing.T) {
	t.Parallel()
	model := "gpt-4o"
	child := SubagentRun{InputTokens: 1000, CacheReadTokens: 800, ModelLabel: model, EstimatedCostUSD: EstimateTurnCostUSD(model, 1000, 0, 800)}
	r := Receipt{ModelLabel: model, InputTokens: 2000, CacheReadTokens: 800, SubagentInputTokens: 1000, SubagentCostUSD: child.EstimatedCostUSD, Steps: []AgentStep{{Subagents: []SubagentRun{child}}}}
	want := EstimateTurnCostUSD(model, 2000, 0, 800)
	if got := turnEstimatedCostUSD(r, model); got != want {
		t.Fatalf("detailed cache duplicated: got %v, want %v", got, want)
	}
	r.Steps = nil
	r.SubagentCacheReadTokens = 800
	if got := turnEstimatedCostUSD(r, model); got != want {
		t.Fatalf("summary cache duplicated: got %v, want %v", got, want)
	}
}
