package assistant

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestSpillToolOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Within threshold -> verbatim, no file written.
	small := "short tool output"
	inline, path := SpillToolOutput(dir, "turn-1", "step-1", "run_command", small, 0)
	if inline != small || path != "" {
		t.Fatalf("below-threshold output should not spill: inline=%q path=%q", inline, path)
	}
	if _, err := os.Stat(filepath.Join(dir, "assistant", "spill")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spill directory should not exist for small output, err=%v", err)
	}

	// 2. Oversized UTF-8 output (with multi-byte CJK near boundaries) spills cleanly.
	headPart := strings.Repeat("头部日志A", 3000) // ~39 KiB UTF-8
	midPart := strings.Repeat("MIDDLE_LINE_CONTENT\n", 1500)
	tailPart := strings.Repeat("尾部摘要Z", 2000)
	large := headPart + midPart + tailPart

	inline, path = SpillToolOutput(dir, "../bad turn/id", "step:2", "run_command", large, DefaultSpillThresholdBytes)
	if path == "" {
		t.Fatal("expected spilled file path for oversized output")
	}
	if !isPathWithin(path, filepath.Join(dir, "assistant", "spill")) {
		t.Fatalf("spilled path escaped spill directory: %q", path)
	}
	if !utf8.ValidString(inline) {
		t.Fatal("spilled inline preview is not valid UTF-8")
	}
	if !strings.Contains(inline, "full output saved to "+path) || !strings.Contains(inline, "read_file(path, start_line, end_line)") {
		t.Fatalf("inline preview missing spill instructions: %q", inline)
	}
	if len(inline) >= len(large) {
		t.Fatalf("expected inline preview (%d) to be much shorter than original (%d)", len(inline), len(large))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read spilled file: %v", err)
	}
	if string(raw) != large {
		t.Fatalf("spilled file content mismatch: got %d bytes, want %d bytes", len(raw), len(large))
	}

	// 3. Small custom threshold scales head/tail without overlap.
	medium := "HEAD_" + strings.Repeat("0123456789", 400) + "_TAIL"
	inline2, path2 := SpillToolOutput(dir, "t2", "s2", "search_files", medium, 1024)
	if path2 == "" || !strings.HasPrefix(inline2, "HEAD_") || !strings.HasSuffix(inline2, "_TAIL") {
		t.Fatalf("custom-threshold spill preview malformed: path=%q len=%d", path2, len(inline2))
	}
	if len(inline2) >= len(medium) {
		t.Fatalf("expected custom-threshold preview (%d) < original (%d)", len(inline2), len(medium))
	}

	// 4. Empty dataDir falls back gracefully without panicking.
	inline3, path3 := SpillToolOutput("", "t3", "s3", "read_file", large, DefaultSpillThresholdBytes)
	if path3 != "" || len(inline3) >= len(large) || !strings.Contains(inline3, "omitted") {
		t.Fatalf("empty dataDir fallback failed: path=%q len=%d", path3, len(inline3))
	}
}

func TestPruneOldToolResults(t *testing.T) {
	t.Parallel()

	// Build 10 tool result messages (each 8 KiB) plus text/tool_use blocks.
	msgs := make([]ir.CanonicalMessage, 0, 20)
	origOutputs := make([]string, 10)
	for i := 0; i < 10; i++ {
		out := fmt.Sprintf("START_%02d_", i) + strings.Repeat("中文行内容abc\n", 600) + fmt.Sprintf("_END_%02d", i)
		origOutputs[i] = out
		msgs = append(msgs,
			ir.CanonicalMessage{
				Role: "assistant",
				Blocks: []ir.ContentBlock{
					{Kind: ir.BlockToolUse, ToolCallID: fmt.Sprintf("c%d", i), ToolName: "read_file"},
				},
			},
			ir.CanonicalMessage{
				Role: "user",
				Blocks: []ir.ContentBlock{
					{Kind: ir.BlockText, Text: fmt.Sprintf("context note %d", i)},
					{Kind: ir.BlockToolResult, ToolCallID: fmt.Sprintf("c%d", i), ToolName: "read_file", ToolOutput: out},
				},
			},
		)
	}

	pruned, saved := PruneOldToolResults(msgs, 6, 4096)
	if saved <= 0 {
		t.Fatalf("expected positive bytesSaved, got %d", saved)
	}

	// Verify caller slice and blocks were NEVER mutated.
	for i := 0; i < 10; i++ {
		gotOrig := msgs[i*2+1].Blocks[1].ToolOutput
		if gotOrig != origOutputs[i] {
			t.Fatalf("caller message %d was mutated", i)
		}
	}

	// Older 4 tool results (indices 0..3) must be pruned; recent 6 (indices 4..9) verbatim.
	expectedSaved := 0
	for i := 0; i < 10; i++ {
		got := pruned[i*2+1].Blocks[1].ToolOutput
		if i < 4 {
			if !strings.Contains(got, "[... earlier tool result pruned to preserve context ...]") {
				t.Fatalf("old tool result %d was not pruned", i)
			}
			if !strings.HasPrefix(got, fmt.Sprintf("START_%02d_", i)) || !strings.HasSuffix(got, fmt.Sprintf("_END_%02d", i)) {
				t.Fatalf("pruned tool result %d lost head/tail anchors", i)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("pruned tool result %d is invalid UTF-8", i)
			}
			expectedSaved += len(origOutputs[i]) - len(got)
		} else {
			if got != origOutputs[i] {
				t.Fatalf("recent tool result %d should stay verbatim", i)
			}
		}
		if pruned[i*2+1].Blocks[0].Text != fmt.Sprintf("context note %d", i) {
			t.Fatalf("non-tool block %d was altered", i)
		}
	}
	if saved != expectedSaved {
		t.Fatalf("bytesSaved = %d, want %d", saved, expectedSaved)
	}

	// When <= keepRecentToolBlocks exist, returns zero bytes saved.
	same, zeroSaved := PruneOldToolResults(msgs[:8], 6, 4096)
	if zeroSaved != 0 || len(same) != 8 {
		t.Fatalf("expected no pruning for <=6 tool results, saved=%d len=%d", zeroSaved, len(same))
	}
}

func TestRepeatToolGuard(t *testing.T) {
	t.Parallel()

	var g RepeatToolGuard
	// 1st and 2nd identical calls (with different JSON key ordering) -> no reminder.
	cnt, rem := g.Record("read_file", `{"path":"main.go","start_line":1}`)
	if cnt != 1 || rem != "" {
		t.Fatalf("call 1: cnt=%d rem=%q", cnt, rem)
	}
	cnt, rem = g.Record("read_file", `{"start_line": 1, "path": "main.go"}`)
	if cnt != 2 || rem != "" {
		t.Fatalf("call 2: cnt=%d rem=%q", cnt, rem)
	}
	// 3rd consecutive identical call -> triggers loop guard reminder!
	cnt, rem = g.Record("read_file", `{"path":"main.go","start_line":1}`)
	if cnt != 3 || rem == "" || !strings.Contains(rem, "read_file") {
		t.Fatalf("call 3 should trigger reminder: cnt=%d rem=%q", cnt, rem)
	}

	// Reset and test 5 occurrences in last 8 calls without 3 consecutive.
	g.Reset()
	seq := []struct {
		tool string
		args string
		want bool
	}{
		{"search_files", `{"query":"foo"}`, false},
		{"list_dir", `{"path":"."}`, false},
		{"search_files", `{"query":"foo"}`, false},
		{"list_dir", `{"path":"."}`, false},
		{"search_files", `{"query":"foo"}`, false},
		{"list_dir", `{"path":"."}`, false},
		{"search_files", `{"query":"foo"}`, false},
		{"search_files", `{"query":"foo"}`, true}, // 5th occurrence in last 8 calls!
	}
	for i, step := range seq {
		cnt, rem := g.Record(step.tool, step.args)
		got := rem != ""
		if got != step.want {
			t.Fatalf("step %d (%s): reminder=%v (cnt=%d), want %v", i, step.tool, got, cnt, step.want)
		}
		if step.want && cnt < 5 {
			t.Fatalf("step %d: expected repeatCount >= 5, got %d", i, cnt)
		}
	}

	// CheckAndRecord pre-execution hard-block threshold (>=3 consecutive or >=4 in turn).
	g.Reset()
	if blocked, cnt, _ := g.CheckAndRecord("edit_file", `{"path":"a.go"}`); blocked || cnt != 1 {
		t.Fatalf("CheckAndRecord call 1: blocked=%v cnt=%d", blocked, cnt)
	}
	if blocked, cnt, _ := g.CheckAndRecord("edit_file", `{"path":"a.go"}`); blocked || cnt != 2 {
		t.Fatalf("CheckAndRecord call 2: blocked=%v cnt=%d", blocked, cnt)
	}
	if blocked, cnt, reason := g.CheckAndRecord("edit_file", `{"path":"a.go"}`); !blocked || cnt != 3 || !strings.Contains(reason, "Loop guard:") {
		t.Fatalf("CheckAndRecord call 3 should block: blocked=%v cnt=%d reason=%q", blocked, cnt, reason)
	}
	g.Reset()
	for i := 1; i <= 3; i++ {
		if blocked, _, _ := g.CheckAndRecord("search_files", `{"query":"x"}`); blocked {
			t.Fatalf("interleaved call %d should not block yet", i)
		}
		if blocked, _, _ := g.CheckAndRecord("list_dir", fmt.Sprintf(`{"path":"dir%d"}`, i)); blocked {
			t.Fatalf("distinct list_dir call %d should not block", i)
		}
	}
	if blocked, cnt, reason := g.CheckAndRecord("search_files", `{"query":"x"}`); !blocked || cnt < 4 || !strings.Contains(reason, "blocked before execution") {
		t.Fatalf("4th same-args call in turn should block: blocked=%v cnt=%d reason=%q", blocked, cnt, reason)
	}

	// Concurrent safety under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = g.Record("read_file", fmt.Sprintf(`{"id":%d}`, id%2))
			}
		}(i)
	}
	wg.Wait()
}

func TestAutoCompactThresholdAndOverflowDetection(t *testing.T) {
	t.Parallel()

	if got := AutoCompactThreshold(0); got != 32_000 {
		t.Fatalf("AutoCompactThreshold(0) = %d, want 32000", got)
	}
	if got := AutoCompactThreshold(20_000); got != 32_000 {
		t.Fatalf("AutoCompactThreshold(20000) = %d, want 32000 floor", got)
	}
	if got := AutoCompactThreshold(128_000); got != 102_400 {
		t.Fatalf("AutoCompactThreshold(128000) = %d, want 102400", got)
	}
	if got := AutoCompactThreshold(200_000); got != 160_000 {
		t.Fatalf("AutoCompactThreshold(200000) = %d, want 160000", got)
	}
	if got := AutoCompactThreshold(1_000_000); got != 800_000 {
		t.Fatalf("AutoCompactThreshold(1000000) = %d, want 800000", got)
	}

	// NeedsAutoCompact
	if NeedsAutoCompact(ContextStats{Turns: 1, UsagePercent: 95, EstimatedTokens: 190_000, BudgetTokens: 200_000}) {
		t.Fatal("NeedsAutoCompact must be false when Turns < 2")
	}
	if NeedsAutoCompact(ContextStats{Turns: 5, UsagePercent: 79, EstimatedTokens: 159_999, BudgetTokens: 200_000}) {
		t.Fatal("NeedsAutoCompact must be false below 80% and below threshold")
	}
	if !NeedsAutoCompact(ContextStats{Turns: 2, UsagePercent: 80, EstimatedTokens: 100, BudgetTokens: 200_000}) {
		t.Fatal("NeedsAutoCompact must be true when UsagePercent >= 80")
	}
	if !NeedsAutoCompact(ContextStats{Turns: 3, UsagePercent: 50, EstimatedTokens: 160_000, BudgetTokens: 200_000}) {
		t.Fatal("NeedsAutoCompact must be true when EstimatedTokens >= AutoCompactThreshold")
	}

	// IsContextOverflowError (typed sentinel, APIError, and provider text signals)
	if IsContextOverflowError(nil) {
		t.Fatal("nil error should not be context overflow")
	}
	if !IsContextOverflowError(inference.ErrContextOverflow) {
		t.Fatal("expected IsContextOverflowError(inference.ErrContextOverflow) == true")
	}
	if !IsContextOverflowError(fmt.Errorf("wrapped: %w", &inference.APIError{StatusCode: 400, Code: "context_length_exceeded", Message: "too long", ContextOverflow: true})) {
		t.Fatal("expected IsContextOverflowError(wrapped *inference.APIError{ContextOverflow: true}) == true")
	}
	if IsContextOverflowError(&inference.APIError{StatusCode: 401, Code: "invalid_api_key", Message: "unauthorized", ContextOverflow: false}) {
		t.Fatal("non-overflow APIError should not match IsContextOverflowError")
	}
	positives := []string{
		"API error 400: context_length_exceeded",
		"This model's maximum context length is 128000 tokens",
		"invalid_request_error: prompt is too long: 215000 tokens > 200000 maximum",
		"request failed: Too Many Tokens in input",
		"ValidationException: Input is too long for requested model",
		"googleapi: Error 429: RESOURCE_EXHAUSTED",
		"exceeds model Context Window limit",
		"HTTP 413 Payload Too Large",
	}
	for _, msg := range positives {
		if !IsContextOverflowError(errors.New(msg)) {
			t.Errorf("expected IsContextOverflowError(%q) == true", msg)
		}
	}
	negatives := []string{
		"context canceled",
		"dial tcp: connection refused",
		"HTTP 401 unauthorized",
		"rate limit exceeded",
		"timeout waiting for upstream",
	}
	for _, msg := range negatives {
		if IsContextOverflowError(errors.New(msg)) {
			t.Errorf("expected IsContextOverflowError(%q) == false", msg)
		}
	}
}

func TestExpandedModelBudgetsCostAndUnlimitedContextStats(t *testing.T) {
	t.Parallel()

	budgetCases := []struct {
		model string
		want  int64
	}{
		{"claude-sonnet-4-1m", 1_000_000},
		{"Anthropic · claude-opus-4-6[1m]", 1_000_000},
		{"claude-sonnet-4-5", 200_000},
		{"gpt-4.1", 1_000_000},
		{"OpenAI · gpt-4.1-mini", 1_000_000},
		{"gpt-5.4", 400_000},
		{"openai/gpt-5.3-codex", 400_000},
		{"gpt-6-preview", 200_000},
		{"grok-4.1", 256_000},
		{"xAI · grok-code-fast", 256_000},
		{"deepseek-reasoner", 128_000},
	}
	for _, tc := range budgetCases {
		if got := ModelContextBudget(tc.model); got != tc.want {
			t.Errorf("ModelContextBudget(%q) = %d, want %d", tc.model, got, tc.want)
		}
	}

	if MaxFullContextBytes != 16<<20 {
		t.Fatalf("MaxFullContextBytes = %d, want %d", MaxFullContextBytes, 16<<20)
	}
	if got := ModelContextBytesBudget("deepseek-chat"); got != 512_000 {
		t.Fatalf("ModelContextBytesBudget(deepseek-chat) = %d, want 512000", got)
	}
	if got := DynamicContextByteLimit("claude-sonnet-4-5"); got != 800_000 {
		t.Fatalf("DynamicContextByteLimit(claude-sonnet-4-5) = %d, want 800000", got)
	}
	if got := ModelContextBytesBudget("gemini-2.5-pro"); got != 4_000_000 {
		t.Fatalf("ModelContextBytesBudget(gemini-2.5-pro) = %d, want 4000000", got)
	}
	if got := contextBytesBudgetForTokens(32_000); got != MinFullContextBytes {
		t.Fatalf("contextBytesBudgetForTokens(32k) = %d, want MinFullContextBytes=%d", got, MinFullContextBytes)
	}
	if got := contextBytesBudgetForTokens(8_000_000); got != MaxFullContextBytes {
		t.Fatalf("contextBytesBudgetForTokens(8M) = %d, want MaxFullContextBytes=%d", got, MaxFullContextBytes)
	}

	// Pricing estimator sanity & cache discount checks.
	if got := EstimateTurnCostUSD("claude-sonnet-4-5", 0, 0, 0); got != 0 {
		t.Fatalf("zero tokens cost = %f, want 0", got)
	}
	if got := EstimateTurnCostUSD("claude-sonnet-4-5", -100, -50, -10); got != 0 {
		t.Fatalf("negative tokens cost = %f, want 0", got)
	}
	uncached := EstimateTurnCostUSD("claude-sonnet-4-5", 100_000, 10_000, 0)
	cached := EstimateTurnCostUSD("claude-sonnet-4-5", 100_000, 10_000, 80_000)
	// uncached: 0.1*3 + 0.01*15 = 0.45
	if math.Abs(uncached-0.45) > 1e-6 {
		t.Fatalf("claude sonnet uncached cost = %.6f, want 0.45", uncached)
	}
	// cached: 0.02*3 + 0.08*0.30 + 0.01*15 = 0.06 + 0.024 + 0.15 = 0.234
	if math.Abs(cached-0.234) > 1e-6 || cached >= uncached {
		t.Fatalf("claude sonnet cached cost = %.6f, want 0.234 < %.6f", cached, uncached)
	}
	for _, m := range []string{"gpt-5", "gemini-2.5-pro", "grok-4", "deepseek-chat", "unknown-local"} {
		if cost := EstimateTurnCostUSD(m, 50_000, 5_000, 10_000); cost <= 0 {
			t.Errorf("EstimateTurnCostUSD(%q) = %f, want > 0", m, cost)
		}
	}

	// Full-pull PreviousForBudget pulls beyond 12 turns & 128 KiB.
	var bigConv Conversation
	bigConv.ModelLabel = "Anthropic · claude-sonnet-4-5"
	bigConv.WorkDir = filepath.Join(t.TempDir(), "repo")
	for i := 0; i < 30; i++ {
		bigConv.Turns = append(bigConv.Turns, Turn{
			Request: Request{
				Instruction:  fmt.Sprintf("turn-%02d ", i) + strings.Repeat("q", 2000),
				WorkDir:      bigConv.WorkDir,
				SystemPrompt: "Be concise.",
			},
			Reply: Receipt{
				Phase:        Done,
				Result:       strings.Repeat("a", 8000),
				ModelLabel:   bigConv.ModelLabel,
				InputTokens:  10_000,
				OutputTokens: 1_000,
			},
		})
	}
	// Legacy previous caps at 12 turns / 128 KiB.
	legacy := bigConv.previous(len(bigConv.Turns))
	if len(legacy) > 12 {
		t.Fatalf("legacy previous should cap at <=12 turns, got %d", len(legacy))
	}
	// Full-pull with -1 or 0 pulls ALL 30 turns (~300 KiB < 600 KiB Claude budget).
	fullNeg := bigConv.PreviousForBudget(len(bigConv.Turns), ContextTurnsUnlimited, "claude-sonnet-4-5")
	fullZero := bigConv.PreviousForBudget(len(bigConv.Turns), 0, "claude-sonnet-4-5")
	if len(fullNeg) != 30 || len(fullZero) != 30 {
		t.Fatalf("full-pull PreviousForBudget should pull all 30 turns, got neg=%d zero=%d", len(fullNeg), len(fullZero))
	}

	// Unlimited ContextStats on 1M Gemini with 96 KiB text must NOT report 75% (old 128 KiB ceiling).
	gemConv := Conversation{
		ModelLabel: "Google · gemini-2.5-pro",
		WorkDir:    bigConv.WorkDir,
		Turns: []Turn{{
			Request: Request{
				Instruction:        strings.Repeat("x", 32<<10),
				WorkDir:            bigConv.WorkDir,
				SystemPrompt:       "Focus on correctness.",
				DisabledToolGroups: []string{"web", "notify"},
			},
			Reply: Receipt{
				Phase:      Done,
				Result:     strings.Repeat("y", 64<<10),
				ModelLabel: "Google · gemini-2.5-pro",
			},
		}},
	}
	ust := gemConv.ContextStats(ContextTurnsUnlimited, "gemini-2.5-pro")
	if !ust.Unlimited || ust.MaxTurns != ContextTurnsUnlimited || ust.MaxContextBytes != 4_000_000 {
		t.Fatalf("unexpected unlimited stats header: %+v", ust)
	}
	if ust.UsagePercent != 2 { // ~24576 tokens / 1_000_000 = 2%
		t.Fatalf("unlimited 1M gemini UsagePercent = %d, want 2", ust.UsagePercent)
	}
	if ust.SystemTokens <= 0 || ust.ToolsTokens <= 0 || ust.MessageTokens <= 0 {
		t.Fatalf("expected positive breakdown tokens, got sys=%d tools=%d msg=%d", ust.SystemTokens, ust.ToolsTokens, ust.MessageTokens)
	}
	if ust.ModelLabel != "gemini-2.5-pro" || ust.WorkDir != bigConv.WorkDir {
		t.Fatalf("unexpected metadata on ContextStats: model=%q workDir=%q", ust.ModelLabel, ust.WorkDir)
	}

	// Verify 1M Gemini conversation >2 MiB (~2.88 MiB English) is NOT prematurely truncated,
	// and >4.4 MiB caps cleanly at 4,000,000 bytes (budgetTokens * 4).
	var hugeConv Conversation
	for i := 0; i < 90; i++ {
		hugeConv.Turns = append(hugeConv.Turns, Turn{
			Request: Request{Instruction: fmt.Sprintf("q%03d", i)},
			Reply:   Receipt{Phase: Done, Result: strings.Repeat("z", 32<<10)},
		})
	}
	all90 := hugeConv.PreviousForBudget(len(hugeConv.Turns), ContextTurnsUnlimited, "gemini-2.5-pro")
	if len(all90) != 90 {
		t.Fatalf("expected all 90 turns (~2.88 MiB) preserved on 1M gemini, got %d", len(all90))
	}
	for i := 90; i < 140; i++ {
		hugeConv.Turns = append(hugeConv.Turns, Turn{
			Request: Request{Instruction: fmt.Sprintf("q%03d", i)},
			Reply:   Receipt{Phase: Done, Result: strings.Repeat("z", 32<<10)},
		})
	}
	capped := hugeConv.PreviousForBudget(len(hugeConv.Turns), ContextTurnsUnlimited, "gemini-2.5-pro")
	totalBytes := 0
	for _, ex := range capped {
		totalBytes += len(ex.Question) + len(ex.Reply)
	}
	if totalBytes > 4_000_000 || len(capped) < 120 {
		t.Fatalf("expected ~4_000_000 byte dynamic cap (~122 turns), got len=%d bytes=%d", len(capped), totalBytes)
	}
}

func TestAutoCompactIfNeededPreservesRecentTail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	var mu sync.Mutex
	var compactPrompts []string
	var turnCounter atomic.Int32

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m1",
		Label: "DeepSeek · deepseek-chat",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "conversation compactor") {
				mu.Lock()
				compactPrompts = append(compactPrompts, extractBlocksText(req.Messages[0].Blocks))
				mu.Unlock()
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "- Summary of early turns 1..8"}},
				}, nil
			}
			n := turnCounter.Add(1)
			// Keep early turns under 80%, then jump to 110K tokens (>80% of 128K) on turn 10.
			inTok := int64(5_000)
			if n >= 10 {
				inTok = 110_000
			}
			reply := fmt.Sprintf("ANSWER_MARKER_%02d", n)
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: reply}},
				Usage:  ir.Usage{InputTokens: inTok, OutputTokens: 1_000},
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	var threadID, lastID string
	for i := 1; i <= 10; i++ {
		id, err := b.Send(threadID, lastID, Request{
			Engine:      "m1",
			Instruction: fmt.Sprintf("QUESTION_MARKER_%02d", i),
			WorkDir:     work,
		}, false)
		if err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		threadID = id
		c := awaitChat(t, b, threadID, i, Done)
		lastID = c.Last().Reply.ID
		if c.ModelLabel != "DeepSeek · deepseek-chat" || c.WorkDir != work {
			t.Fatalf("conversation metadata not updated on turn %d: model=%q workDir=%q", i, c.ModelLabel, c.WorkDir)
		}
		if i == 5 {
			// Below 80% threshold -> AutoCompactIfNeeded must be a no-op.
			ran, err := b.AutoCompactIfNeeded(context.Background(), threadID, "m1", "deepseek-chat", ContextTurnsUnlimited)
			if err != nil || ran {
				t.Fatalf("expected no auto-compact at turn 5, ran=%v err=%v", ran, err)
			}
		}
	}

	// At turn 10, usage is 111K / 128K (~86%) -> must compact [0..8) and keep turns 9 & 10 verbatim!
	ran, err := b.AutoCompactIfNeeded(context.Background(), threadID, "m1", "deepseek-chat", ContextTurnsUnlimited)
	if err != nil || !ran {
		t.Fatalf("expected AutoCompactIfNeeded to run, ran=%v err=%v", ran, err)
	}

	mu.Lock()
	if len(compactPrompts) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 compactor prompt, got %d", len(compactPrompts))
	}
	prompt := compactPrompts[0]
	mu.Unlock()

	if !strings.Contains(prompt, "QUESTION_MARKER_01") || !strings.Contains(prompt, "QUESTION_MARKER_08") {
		t.Fatalf("compactor prompt missing early turns: %q", prompt)
	}
	if strings.Contains(prompt, "QUESTION_MARKER_09") || strings.Contains(prompt, "QUESTION_MARKER_10") {
		t.Fatalf("compactor prompt should NOT include retained tail turns 9-10: %q", prompt)
	}

	snap := b.Snapshot().ByID[threadID]
	if snap.CompactedUntil != 8 {
		t.Fatalf("CompactedUntil = %d, want 8 (retaining 2 recent turns verbatim)", snap.CompactedUntil)
	}
	prior := snap.PreviousForBudget(len(snap.Turns), ContextTurnsUnlimited, "deepseek-chat")
	if len(prior) != 3 || prior[0].Question != compactedSummaryQuestion ||
		prior[1].Question != "QUESTION_MARKER_09" || prior[2].Question != "QUESTION_MARKER_10" {
		t.Fatalf("unexpected post-autocompact prior window: %#v", prior)
	}
}

func TestChatsForkLineageAndIsolation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Anthropic · claude-sonnet-4-5",
		Generate: func(ctx context.Context, system, user string) (Answer, error) {
			if strings.Contains(system, "conversation compactor") {
				return Answer{Text: "Compact summary of early turns"}, nil
			}
			return Answer{Text: "reply:" + user}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "turn 1", WorkDir: work}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turn1ID := c.Turns[0].Reply.ID

	if _, err := b.Send(id, turn1ID, Request{Engine: "m", Instruction: "turn 2", WorkDir: work}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	turn2ID := c.Turns[1].Reply.ID

	// Compact at turn 2, then add turn 3.
	if err := b.Compact(context.Background(), id, "m"); err != nil {
		t.Fatal(err)
	}
	c = b.Snapshot().ByID[id]
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "m", Instruction: "turn 3", WorkDir: work}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 3, Done)

	// Fork at turn 2 -> preserves compaction (CompactedUntil=2 <= 2).
	fork2ID, err := b.Fork(id, turn2ID)
	if err != nil {
		t.Fatalf("Fork at turn 2: %v", err)
	}
	fork2 := b.Snapshot().ByID[fork2ID]
	if fork2.ParentID != id || fork2.ForkedFromTurnID != turn2ID {
		t.Fatalf("unexpected fork lineage: parent=%q from=%q", fork2.ParentID, fork2.ForkedFromTurnID)
	}
	if !strings.HasSuffix(fork2.Title, " (fork)") {
		t.Fatalf("expected fork suffix on title, got %q", fork2.Title)
	}
	if len(fork2.Turns) != 2 || fork2.CompactedUntil != 2 || fork2.CompactedSummary == "" {
		t.Fatalf("fork at turn 2 should preserve 2 turns and compaction: len=%d until=%d", len(fork2.Turns), fork2.CompactedUntil)
	}
	if fork2.ModelLabel != "Anthropic · claude-sonnet-4-5" || fork2.WorkDir != work {
		t.Fatalf("fork lost metadata: model=%q workDir=%q", fork2.ModelLabel, fork2.WorkDir)
	}

	// Fork at turn 1 -> CompactedUntil (2) > len(cloned) (1), so compaction must be cleared!
	fork1ID, err := b.Fork(id, turn1ID)
	if err != nil {
		t.Fatalf("Fork at turn 1: %v", err)
	}
	fork1 := b.Snapshot().ByID[fork1ID]
	if len(fork1.Turns) != 1 || fork1.CompactedUntil != 0 || fork1.CompactedSummary != "" {
		t.Fatalf("fork before CompactedUntil should clear stale compaction: len=%d until=%d summary=%q", len(fork1.Turns), fork1.CompactedUntil, fork1.CompactedSummary)
	}

	// Fork full conversation (atTurnID == "").
	forkAllID, err := b.Fork(id, "")
	if err != nil {
		t.Fatalf("Fork all: %v", err)
	}
	if got := b.Snapshot().ByID[forkAllID]; len(got.Turns) != 3 || got.ParentID != id {
		t.Fatalf("fork all mismatch: len=%d parent=%q", len(got.Turns), got.ParentID)
	}

	// Send a new turn on fork2 and confirm parent is 100% untouched.
	if _, err := b.Send(fork2ID, fork2.Last().Reply.ID, Request{Engine: "m", Instruction: "diverged branch"}, false); err != nil {
		t.Fatal(err)
	}
	_ = awaitChat(t, b, fork2ID, 3, Done)
	parentAfter := b.Snapshot().ByID[id]
	if len(parentAfter.Turns) != 3 || parentAfter.Turns[2].Request.Instruction != "turn 3" {
		t.Fatalf("parent thread was mutated by fork activity: %+v", parentAfter.Turns)
	}

	// Verify persistence across reload (0 damaged files).
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, rt)
	snap2 := b2.Snapshot()
	if snap2.Damaged != 0 || len(snap2.Threads) != 4 {
		t.Fatalf("reload after forks: damaged=%d threads=%d", snap2.Damaged, len(snap2.Threads))
	}
	if reloaded := snap2.ByID[fork2ID]; reloaded.ParentID != id || reloaded.ForkedFromTurnID != turn2ID {
		t.Fatalf("fork lineage did not persist across reload: %+v", reloaded)
	}
}

func TestChatsRewindPromptAndFileRollback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()
	existingFile := filepath.Join(work, "app.txt")
	newFile := filepath.Join(work, "created.txt")
	if err := os.WriteFile(existingFile, []byte("v0\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var callNum atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Anthropic · claude-sonnet-4-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := callNum.Add(1)
			switch n {
			case 1: // Turn 1: no file changes
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "initial analysis"}}}, nil
			case 2: // Turn 2 step: write existingFile v0 -> v1
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "app.txt", "content": "v1\n"}}},
					StopReason: "tool_use",
				}, nil
			case 3:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "updated to v1"}}}, nil
			case 4: // Turn 3 steps: write existingFile v1 -> v2 AND create newFile
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w2", ToolName: "write_file", ToolInput: map[string]any{"path": "app.txt", "content": "v2\n"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w3", ToolName: "write_file", ToolInput: map[string]any{"path": "created.txt", "content": "hello new\n"}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "updated to v2 and created file"}}}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "prompt one", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	turn0ID := c.Turns[0].Reply.ID

	if _, err := b.Send(id, turn0ID, Request{Engine: "m", Instruction: "prompt two", WorkDir: work, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 2, Done)
	turn1ID := c.Turns[1].Reply.ID

	if _, err := b.Send(id, turn1ID, Request{Engine: "m", Instruction: "prompt three", WorkDir: work, PermissionMode: PermAuto}, false); err != nil {
		t.Fatal(err)
	}
	c = awaitChat(t, b, id, 3, Done)

	if raw, _ := os.ReadFile(existingFile); string(raw) != "v2\n" {
		t.Fatalf("expected v2 before rewind, got %q", string(raw))
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("expected created.txt before rewind: %v", err)
	}

	// Fork a copy to verify revertFiles=false keeps files untouched while truncating conversation.
	noRevertForkID, err := b.Fork(id, "")
	if err != nil {
		t.Fatal(err)
	}
	resNoRevert, err := b.Rewind(noRevertForkID, turn1ID, false)
	if err != nil {
		t.Fatalf("Rewind(revertFiles=false): %v", err)
	}
	if resNoRevert.RestoredPrompt != "prompt two" || resNoRevert.RevertedSteps != 0 || len(resNoRevert.FailedReverts) != 0 {
		t.Fatalf("unexpected no-revert rewind result: %+v", resNoRevert)
	}
	if got := b.Snapshot().ByID[noRevertForkID]; len(got.Turns) != 1 {
		t.Fatalf("expected 1 remaining turn after rewind, got %d", len(got.Turns))
	}
	if raw, _ := os.ReadFile(existingFile); string(raw) != "v2\n" {
		t.Fatalf("revertFiles=false should not touch disk, got %q", string(raw))
	}

	// Now Rewind original thread to turn1 with revertFiles=true -> restores app.txt to v0 AND deletes created.txt!
	res, err := b.Rewind(id, turn1ID, true)
	if err != nil {
		t.Fatalf("Rewind(revertFiles=true): %v", err)
	}
	if res.RestoredPrompt != "prompt two" || res.RevertedSteps != 3 || len(res.FailedReverts) != 0 {
		t.Fatalf("unexpected file-revert rewind result: %+v", res)
	}
	if raw, err := os.ReadFile(existingFile); err != nil || string(raw) != "v0\n" {
		t.Fatalf("expected app.txt rolled back to v0, err=%v got=%q", err, string(raw))
	}
	if _, err := os.Stat(newFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected created.txt removed on rewind, err=%v", err)
	}

	// Rewind to turn 0 (idx == 0) deletes the .chat file cleanly so OpenChats sees 0 damaged.
	res0, err := b.Rewind(id, turn0ID, false)
	if err != nil {
		t.Fatalf("Rewind to turn 0: %v", err)
	}
	if res0.RestoredPrompt != "prompt one" {
		t.Fatalf("expected RestoredPrompt='prompt one', got %q", res0.RestoredPrompt)
	}
	if _, exists := b.Snapshot().ByID[id]; exists {
		t.Fatal("thread rewound to turn 0 should be removed from snapshot")
	}
	if _, err := os.Stat(filepath.Join(dir, "assistant", id+".chat")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rewound-to-0 .chat file should be removed, err=%v", err)
	}
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b2 := newChats(t, dir, rt)
	if snap2 := b2.Snapshot(); snap2.Damaged != 0 || len(snap2.Threads) != 1 {
		t.Fatalf("reload after rewind-to-0: damaged=%d threads=%d (want 0 damaged, 1 fork)", snap2.Damaged, len(snap2.Threads))
	}
}

func TestChatsSteerAndQueueFollowUp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	turn1Started := make(chan struct{})
	releaseTurn1 := make(chan struct{})
	var mu sync.Mutex
	var instructions []string

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "OpenAI · gpt-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			lastUser := extractBlocksText(req.Messages[len(req.Messages)-1].Blocks)
			mu.Lock()
			instructions = append(instructions, lastUser)
			callNo := len(instructions)
			mu.Unlock()
			if callNo == 1 {
				close(turn1Started)
				select {
				case <-releaseTurn1:
				case <-ctx.Done():
					return inference.TurnResponse{}, ctx.Err()
				}
			}
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "done:" + lastUser}},
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "first task"}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-turn1Started

	// Steer while active: FIFO drain + capacity limit 8.
	if err := b.Steer(id, "   "); !errors.Is(err, ErrInput) {
		t.Fatalf("empty steer err = %v, want ErrInput", err)
	}
	for i := 1; i <= 3; i++ {
		if err := b.Steer(id, fmt.Sprintf("steer-%d", i)); err != nil {
			t.Fatalf("Steer %d: %v", i, err)
		}
	}
	drained := b.DrainSteer(id)
	if len(drained) != 3 || drained[0] != "steer-1" || drained[2] != "steer-3" {
		t.Fatalf("unexpected drained steers: %#v", drained)
	}
	if again := b.DrainSteer(id); len(again) != 0 {
		t.Fatalf("second DrainSteer should be empty, got %#v", again)
	}
	for i := 0; i < 8; i++ {
		if err := b.Steer(id, fmt.Sprintf("fill-%d", i)); err != nil {
			t.Fatalf("Steer fill %d: %v", i, err)
		}
	}
	if err := b.Steer(id, "overflow"); !errors.Is(err, ErrLimit) {
		t.Fatalf("9th steer err = %v, want ErrLimit", err)
	}
	_ = b.DrainSteer(id)

	// QueueFollowUp while busy: test cap of 8, ClearFollowUps, then queue 2 real follow-ups.
	for i := 0; i < 8; i++ {
		if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: fmt.Sprintf("temp-%d", i)}); err != nil {
			t.Fatalf("QueueFollowUp %d: %v", i, err)
		}
	}
	if got := b.PendingFollowUps(id); got != 8 {
		t.Fatalf("PendingFollowUps = %d, want 8", got)
	}
	if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "9th"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("9th QueueFollowUp err = %v, want ErrLimit", err)
	}
	b.ClearFollowUps(id)
	if got := b.PendingFollowUps(id); got != 0 {
		t.Fatalf("PendingFollowUps after ClearFollowUps = %d, want 0", got)
	}

	if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "follow-up 1"}); err != nil {
		t.Fatal(err)
	}
	if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "follow-up 2"}); err != nil {
		t.Fatal(err)
	}
	if got := b.PendingFollowUps(id); got != 2 {
		t.Fatalf("PendingFollowUps = %d, want 2", got)
	}

	// Unblock turn 1 -> follow-up 1 and follow-up 2 must auto-dispatch cleanly!
	close(releaseTurn1)
	final := awaitChat(t, b, id, 3, Done)
	if got := b.PendingFollowUps(id); got != 0 {
		t.Fatalf("PendingFollowUps after completion = %d, want 0", got)
	}
	if final.Turns[0].Reply.Result != "done:first task" ||
		final.Turns[1].Reply.Result != "done:follow-up 1" ||
		final.Turns[2].Reply.Result != "done:follow-up 2" {
		t.Fatalf("unexpected follow-up results: %+v", final.Turns)
	}
	// Steering an idle thread must fail with ErrInvalid.
	if err := b.Steer(id, "too late"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Steer on idle thread err = %v, want ErrInvalid", err)
	}

	// QueueFollowUp on an idle thread dispatches immediately (no TOCTOU drop).
	if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "idle immediate"}); err != nil {
		t.Fatalf("QueueFollowUp on idle thread: %v", err)
	}
	final2 := awaitChat(t, b, id, 4, Done)
	if final2.Turns[3].Reply.Result != "done:idle immediate" {
		t.Fatalf("unexpected immediate follow-up result: %q", final2.Turns[3].Reply.Result)
	}
}

func TestChatsQueueFollowUpDoesNotDispatchOnFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "OpenAI · gpt-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return inference.TurnResponse{}, ErrModel
			}
			return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "should not run"}}}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "will fail"}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := b.QueueFollowUp(id, Request{Engine: "m", Instruction: "queued after failure"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	failed := awaitChat(t, b, id, 1, Failed)
	if len(failed.Turns) != 1 || calls.Load() != 1 {
		t.Fatalf("queued follow-up should not run after failed turn: turns=%d calls=%d", len(failed.Turns), calls.Load())
	}
	if got := b.PendingFollowUps(id); got != 1 {
		t.Fatalf("expected queued follow-up to remain pending after failed turn, got %d", got)
	}
}

func TestChatsRewindRecordsFailedRevertsAndAutoCompact15Turns(t *testing.T) {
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

	var callNo atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "DeepSeek · deepseek-chat",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "conversation compactor") {
				return inference.TurnResponse{Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "summary-12"}}}, nil
			}
			n := callNo.Add(1)
			if n == 1 {
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w1", ToolName: "write_file", ToolInput: map[string]any{"path": "a.txt", "content": "modA"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w2", ToolName: "write_file", ToolInput: map[string]any{"path": "b.txt", "content": "modB"}},
					},
					StopReason: "tool_use",
				}, nil
			}
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: fmt.Sprintf("ok-%d", n)}},
				Usage:  ir.Usage{InputTokens: 115_000, OutputTokens: 1_000},
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	// First turn edits both a.txt and b.txt; delete b.txt's backup so one revert fails while a.txt still reverts!
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "edit both", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	if len(c.Turns[0].Reply.Steps) != 2 {
		t.Fatalf("expected 2 write steps, got %d", len(c.Turns[0].Reply.Steps))
	}
	// Delete second step's backup file -> Phase 1 pre-flight must abort with ErrConflict,
	// populate FailedReverts, touch ZERO files on disk, and keep conversation history intact!
	_ = os.Remove(c.Turns[0].Reply.Steps[1].UndoBackupPath)

	res, err := b.Rewind(id, c.Turns[0].Reply.ID, true)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("Rewind with missing backup err = %v, want ErrConflict", err)
	}
	if res.RevertedSteps != 0 || len(res.FailedReverts) != 1 {
		t.Fatalf("expected 0 reverted steps + 1 failed revert on pre-flight conflict, got %+v", res)
	}
	if rawA, _ := os.ReadFile(fileA); string(rawA) != "modA" {
		t.Fatalf("pre-flight conflict must touch zero files, got a.txt=%q", string(rawA))
	}
	if preserved, ok := b.Snapshot().ByID[id]; !ok || len(preserved.Turns) != 1 {
		t.Fatalf("pre-flight conflict must preserve full conversation history, got ok=%v turns=%d", ok, len(preserved.Turns))
	}

	// 15-turn conversation auto-compact keeps 20% tail (15/5 = 3 turns verbatim -> CompactedUntil = 12).
	// Disable per-turn auto-compact during setup so we explicitly test the 15-turn batch calculation below.
	var tid, lid string
	for i := 1; i <= 15; i++ {
		nextID, err := b.Send(tid, lid, Request{Engine: "m", Instruction: fmt.Sprintf("q-%02d", i), DisableAutoCompact: true}, false)
		if err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		tid = nextID
		snap := awaitChat(t, b, tid, i, Done)
		lid = snap.Last().Reply.ID
	}
	ran, err := b.AutoCompactIfNeeded(context.Background(), tid, "m", "deepseek-chat", ContextTurnsUnlimited)
	if err != nil || !ran {
		t.Fatalf("15-turn AutoCompactIfNeeded ran=%v err=%v", ran, err)
	}
	if got := b.Snapshot().ByID[tid].CompactedUntil; got != 12 {
		t.Fatalf("15-turn auto-compact CompactedUntil = %d, want 12 (retaining 3 recent turns)", got)
	}
}

func TestChatsAskSideReadOnlyZeroTools(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	busyStarted := make(chan struct{})
	releaseBusy := make(chan struct{})
	var mu sync.Mutex
	var sideToolCount int
	var sideMsgCount int

	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Anthropic · claude-sonnet-4-5",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			if strings.Contains(req.System, "/btw") {
				mu.Lock()
				sideToolCount = len(req.Tools)
				sideMsgCount = len(req.Messages)
				mu.Unlock()
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "Quick side answer based on context."}},
				}, nil
			}
			last := extractBlocksText(req.Messages[len(req.Messages)-1].Blocks)
			if last == "long running turn" {
				close(busyStarted)
				<-releaseBusy
			}
			return inference.TurnResponse{
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "main reply to " + last}},
			}, nil
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "secret codename is ORION"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	chatFilePath := filepath.Join(dir, "assistant", id+".chat")
	beforeInfo, err := os.Stat(chatFilePath)
	if err != nil {
		t.Fatal(err)
	}
	beforeUpdated := c.Updated

	// 1. AskSide on idle thread: sees prior turn, passes ZERO tools, zero mutation.
	ans, err := b.AskSide(context.Background(), id, "", "What is the codename?")
	if err != nil {
		t.Fatalf("AskSide failed: %v", err)
	}
	if ans != "Quick side answer based on context." {
		t.Fatalf("unexpected AskSide answer: %q", ans)
	}
	mu.Lock()
	gotTools, gotMsgs := sideToolCount, sideMsgCount
	mu.Unlock()
	if gotTools != 0 {
		t.Fatalf("AskSide must pass 0 tools, got %d", gotTools)
	}
	if gotMsgs != 3 { // turn1 user + turn1 assistant + side question
		t.Fatalf("AskSide expected 3 messages (1 prior turn + side question), got %d", gotMsgs)
	}
	after := b.Snapshot().ByID[id]
	if len(after.Turns) != 1 || !after.Updated.Equal(beforeUpdated) {
		t.Fatalf("AskSide mutated conversation state: turns=%d", len(after.Turns))
	}
	afterInfo, err := os.Stat(chatFilePath)
	if err != nil || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
		t.Fatalf("AskSide touched .chat file on disk")
	}

	// 2. AskSide works even WHILE the main thread is busy streaming another turn!
	if _, err := b.Send(id, c.Last().Reply.ID, Request{Engine: "m", Instruction: "long running turn"}, false); err != nil {
		t.Fatal(err)
	}
	<-busyStarted
	ansBusy, err := b.AskSide(context.Background(), id, "m", "side question during busy run")
	if err != nil || ansBusy == "" {
		t.Fatalf("AskSide while thread busy failed: ans=%q err=%v", ansBusy, err)
	}
	close(releaseBusy)
	_ = awaitChat(t, b, id, 2, Done)

	// 3. Standalone AskSide with empty threadID works cleanly.
	standalone, err := b.AskSide(context.Background(), "", "m", "standalone question")
	if err != nil || standalone == "" {
		t.Fatalf("standalone AskSide failed: ans=%q err=%v", standalone, err)
	}

	// 4. Error validation.
	if _, err := b.AskSide(context.Background(), id, "m", "   "); !errors.Is(err, ErrInput) {
		t.Fatalf("empty question err = %v, want ErrInput", err)
	}
	if _, err := b.AskSide(context.Background(), "nonexistent", "m", "hi"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing thread err = %v, want ErrInvalid", err)
	}
	if _, err := b.AskSide(context.Background(), "", "missing-engine", "hi"); !errors.Is(err, ErrSource) {
		t.Fatalf("missing engine err = %v, want ErrSource", err)
	}

	// 5. Generate-only source also receives prior read-only context cleanly.
	rt2 := NewRuntime()
	var genPrompt string
	rt2.SetSources([]Source{{
		ID:    "gen-only",
		Label: "Local · gen",
		Generate: func(ctx context.Context, system, user string) (Answer, error) {
			genPrompt = user
			return Answer{Text: "gen-side-reply"}, nil
		},
	}})
	b2 := newChats(t, t.TempDir(), rt2)
	id2, err := b2.Send("", "", Request{Engine: "gen-only", Instruction: "alpha token"}, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = awaitChat(t, b2, id2, 1, Done)
	genAns, err := b2.AskSide(context.Background(), id2, "gen-only", "what token?")
	if err != nil || genAns != "gen-side-reply" || !strings.Contains(genPrompt, "alpha token") {
		t.Fatalf("Generate-only AskSide failed: ans=%q prompt=%q err=%v", genAns, genPrompt, err)
	}
}

func TestRepeatToolGuardFullArgsHashOver4KiB(t *testing.T) {
	t.Parallel()

	// 1. Direct guard check: 5 consecutive calls with identical 5 KiB prefix + distinct suffixes
	//    must NEVER be blocked; 3 identical 5 KiB calls MUST be blocked on the 3rd call.
	prefix := strings.Repeat("A", 5<<10)
	g := NewRepeatToolGuard()
	for i := 0; i < 5; i++ {
		d := repeatArgsDigest(map[string]any{"path": "big.txt", "content": prefix + fmt.Sprintf("_distinct_%d", i)}, "")
		if blocked, _, reason := g.CheckAndRecordDigest("write_file", d); blocked {
			t.Fatalf("distinct >4 KiB call #%d falsely blocked: %q", i+1, reason)
		}
	}
	sameDigest := repeatArgsDigest(map[string]any{"path": "big.txt", "content": prefix + "_same"}, "")
	for i := 1; i <= 2; i++ {
		if blocked, _, reason := g.CheckAndRecordDigest("write_file", sameDigest); blocked {
			t.Fatalf("identical >4 KiB call #%d blocked too early: %q", i, reason)
		}
	}
	if blocked, cnt, reason := g.CheckAndRecordDigest("write_file", sameDigest); !blocked || cnt < 3 || !strings.Contains(reason, "Loop guard:") {
		t.Fatalf("3rd identical >4 KiB call should be blocked: blocked=%v cnt=%d reason=%q", blocked, cnt, reason)
	}

	// 2. End-to-end runHarness check: 5 consecutive write_file calls sharing an identical 5 KiB prefix
	//    with distinct suffixes MUST all succeed without triggering RepeatToolGuard,
	//    followed by 3 identical 5 KiB calls where the 3rd IS blocked before execution!
	dir := t.TempDir()
	work := t.TempDir()
	var callNum atomic.Int32
	rt := NewRuntime()
	src := Source{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			n := int(callNum.Add(1))
			switch {
			case n <= 5:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: fmt.Sprintf("distinct_%d", n),
						ToolName:   "write_file",
						ToolInput:  map[string]any{"path": "same_prefix.txt", "content": prefix + fmt.Sprintf("_tail_%d", n)},
					}},
					StopReason: "tool_use",
				}, nil
			case n <= 8:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{{
						Kind:       ir.BlockToolUse,
						ToolCallID: fmt.Sprintf("same_%d", n),
						ToolName:   "write_file",
						ToolInput:  map[string]any{"path": "same.txt", "content": prefix + "_identical_tail"},
					}},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "done_5kb"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}
	rt.SetSources([]Source{src})
	sink := newLiveSink("th-5kb", "turn-5kb", src.Label, nil, nil)
	broker := newApprovalBroker(nil, nil)
	_, err := runHarness(context.Background(), rt, dir, Request{
		Engine:         "m",
		Instruction:    "write large files",
		WorkDir:        work,
		PermissionMode: PermAuto,
	}, src, broker, sink, harnessRunOpts{threadID: "th-5kb", turnID: "turn-5kb", modelLabel: src.Label})
	if err != nil {
		t.Fatalf("runHarness error = %v", err)
	}
	steps := sink.snapshot().Steps
	if len(steps) != 8 {
		t.Fatalf("expected 8 steps, got %d", len(steps))
	}
	for i := 0; i < 5; i++ {
		if steps[i].Status != StepDone {
			t.Fatalf("distinct >4 KiB step %d falsely failed/blocked: %+v", i, steps[i])
		}
	}
	if steps[5].Status != StepDone || steps[6].Status != StepDone {
		t.Fatalf("first two identical >4 KiB steps should succeed: s5=%+v s6=%+v", steps[5], steps[6])
	}
	if steps[7].Status != StepError || steps[7].Error != "repeat tool loop blocked" {
		t.Fatalf("3rd identical >4 KiB step must be hard-blocked: %+v", steps[7])
	}
}
