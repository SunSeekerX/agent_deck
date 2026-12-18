package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

const (
	// DefaultSpillThresholdBytes is the inline size threshold above which large
	// tool outputs are spilled to disk and replaced with a head+tail preview.
	DefaultSpillThresholdBytes = 24 << 10

	// DefaultKeepRecentToolBlocks is the number of most recent BlockToolResult
	// blocks preserved verbatim during deterministic micro-compaction.
	DefaultKeepRecentToolBlocks = 6

	// DefaultMaxCharsPerOldToolBlock is the size ceiling above which older
	// BlockToolResult blocks are pruned during deterministic micro-compaction.
	DefaultMaxCharsPerOldToolBlock = 4096

	spillHeadBytes        = 10 << 10
	spillTailBytes        = 6 << 10
	pruneHeadBytes        = 1800
	pruneTailBytes        = 800
	prunedToolMarker      = "\n[... earlier tool result pruned to preserve context ...]\n"
	minAutoCompactTokens  = 32_000
	repeatGuardWindowSize = 8
	repeatGuardMaxHistory = 32
)

// SpillToolOutput spills oversized tool output to
// <dataDir>/assistant/spill/<safeTurn>_<safeStep>_<safeTool>.txt (0600) and
// returns a compact UTF-8 head+tail preview referencing the saved file.
// Outputs within threshold are returned verbatim with an empty spilledPath.
func SpillToolOutput(dataDir, turnID, stepID, toolName, output string, threshold int) (inline string, spilledPath string) {
	if threshold <= 0 {
		threshold = DefaultSpillThresholdBytes
	}
	if len(output) <= threshold {
		return output, ""
	}

	cleanOut := strings.ToValidUTF8(output, "\ufffd")
	if len(cleanOut) <= threshold {
		return cleanOut, ""
	}

	if dir := strings.TrimSpace(dataDir); dir != "" {
		spillDir := filepath.Join(dir, "assistant", "spill")
		if err := os.MkdirAll(spillDir, 0700); err == nil {
			fileName := fmt.Sprintf("%s_%s_%s.txt",
				sanitizeSpillToken(turnID, "turn"),
				sanitizeSpillToken(stepID, "step"),
				sanitizeSpillToken(toolName, "tool"),
			)
			target := filepath.Join(spillDir, fileName)
			if err := appcfg.AtomicWriteFile(target, []byte(cleanOut), 0600); err == nil {
				spilledPath = target
			}
		}
	}

	headBudget := spillHeadBytes
	tailBudget := spillTailBytes
	if len(cleanOut) <= headBudget+tailBudget {
		budget := min(threshold, len(cleanOut)*3/4)
		if budget < 2 {
			budget = min(len(cleanOut)-1, 2)
		}
		headBudget = max(1, budget*5/8)
		tailBudget = max(1, budget-headBudget)
		if headBudget+tailBudget >= len(cleanOut) {
			headBudget = max(1, len(cleanOut)/2)
			tailBudget = max(0, len(cleanOut)-headBudget-1)
		}
	}

	head := capUTF8Bytes(cleanOut, headBudget)
	tail := tailUTF8Bytes(cleanOut, tailBudget)
	omitted := len(cleanOut) - len(head) - len(tail)
	if omitted < 0 {
		omitted = 0
	}

	var notice string
	if spilledPath != "" {
		notice = fmt.Sprintf(
			"\n... [omitted %d bytes — full output saved to %s; use read_file(path, start_line, end_line) or search_files to inspect] ...\n",
			omitted, spilledPath,
		)
	} else {
		notice = fmt.Sprintf(
			"\n... [omitted %d bytes — full output could not be spilled to disk] ...\n",
			omitted,
		)
	}
	return head + notice + tail, spilledPath
}

// PruneOldToolResults performs deterministic zero-LLM micro-compaction on a
// message sequence. It keeps the most recent keepRecentToolBlocks
// BlockToolResult blocks verbatim and prunes older BlockToolResult blocks
// larger than maxCharsPerOldBlock down to a head+tail preview.
// Caller slices and inner block slices are never mutated.
func PruneOldToolResults(messages []ir.CanonicalMessage, keepRecentToolBlocks int, maxCharsPerOldBlock int) ([]ir.CanonicalMessage, int) {
	if len(messages) == 0 {
		return messages, 0
	}
	if keepRecentToolBlocks <= 0 {
		keepRecentToolBlocks = DefaultKeepRecentToolBlocks
	}
	if maxCharsPerOldBlock <= 0 {
		maxCharsPerOldBlock = DefaultMaxCharsPerOldToolBlock
	}

	type pruneTarget struct {
		msgIdx int
		blkIdx int
		pruned string
		saved  int
	}

	seenToolResults := 0
	var targets []pruneTarget
	for i := len(messages) - 1; i >= 0; i-- {
		blocks := messages[i].Blocks
		for j := len(blocks) - 1; j >= 0; j-- {
			blk := blocks[j]
			if blk.Kind != ir.BlockToolResult {
				continue
			}
			seenToolResults++
			if seenToolResults <= keepRecentToolBlocks {
				continue
			}
			orig := blk.ToolOutput
			if len(orig) <= maxCharsPerOldBlock {
				continue
			}
			pruned := buildPrunedToolOutput(orig, maxCharsPerOldBlock)
			if len(pruned) >= len(orig) {
				continue
			}
			targets = append(targets, pruneTarget{
				msgIdx: i,
				blkIdx: j,
				pruned: pruned,
				saved:  len(orig) - len(pruned),
			})
		}
	}

	if len(targets) == 0 {
		return messages, 0
	}

	out := slices.Clone(messages)
	clonedMsg := make(map[int]bool, len(targets))
	bytesSaved := 0
	for _, tgt := range targets {
		if !clonedMsg[tgt.msgIdx] {
			out[tgt.msgIdx].Blocks = slices.Clone(messages[tgt.msgIdx].Blocks)
			clonedMsg[tgt.msgIdx] = true
		}
		out[tgt.msgIdx].Blocks[tgt.blkIdx].ToolOutput = tgt.pruned
		bytesSaved += tgt.saved
	}
	return out, bytesSaved
}

func buildPrunedToolOutput(orig string, maxCharsPerOldBlock int) string {
	clean := strings.ToValidUTF8(orig, "\ufffd")
	headLen := pruneHeadBytes
	tailLen := pruneTailBytes
	if headLen+tailLen+len(prunedToolMarker) >= maxCharsPerOldBlock {
		avail := maxCharsPerOldBlock - len(prunedToolMarker)
		if avail <= 2 {
			return capUTF8Bytes(clean, max(0, maxCharsPerOldBlock))
		}
		headLen = max(1, avail*2/3)
		tailLen = max(1, avail-headLen)
	}
	if headLen+tailLen >= len(clean) {
		return clean
	}
	return capUTF8Bytes(clean, headLen) + prunedToolMarker + tailUTF8Bytes(clean, tailLen)
}

// RepeatToolGuard detects repetitive identical tool invocations within a turn
// and generates a corrective reminder so the model changes strategy instead of looping.
// A zero-value RepeatToolGuard is ready for use.
type RepeatToolGuard struct {
	mu         sync.Mutex
	recent     []string
	turnCounts map[string]int
}

// NewRepeatToolGuard constructs a new RepeatToolGuard.
func NewRepeatToolGuard() *RepeatToolGuard {
	return &RepeatToolGuard{}
}

// Reset clears recorded tool invocations.
func (g *RepeatToolGuard) Reset() {
	g.mu.Lock()
	g.recent = nil
	g.turnCounts = nil
	g.mu.Unlock()
}

// CheckAndRecord registers a tool invocation BEFORE execution and reports
// whether it must be hard-blocked as a repetitive loop, along with the repeat
// count and corrective loop-break message.
// It blocks once the exact same (toolName, args) reaches >= 3 consecutive calls
// or >= 4 calls within the same turn.
func (g *RepeatToolGuard) CheckAndRecord(toolName, argsJSON string) (blocked bool, repeatCount int, reason string) {
	return g.CheckAndRecordDigest(toolName, canonicalArgsDigest(argsJSON))
}

// CheckAndRecordDigest registers a tool invocation BEFORE execution using a
// precomputed canonical SHA-256 digest of the FULL untruncated arguments.
func (g *RepeatToolGuard) CheckAndRecordDigest(toolName, argsDigest string) (blocked bool, repeatCount int, reason string) {
	normName := strings.ToLower(strings.TrimSpace(toolName))
	key := normName + "\x00" + strings.TrimSpace(argsDigest)

	g.mu.Lock()
	g.recent = append(g.recent, key)
	if len(g.recent) > repeatGuardMaxHistory {
		g.recent = slices.Clone(g.recent[len(g.recent)-repeatGuardMaxHistory:])
	}
	if g.turnCounts == nil {
		g.turnCounts = make(map[string]int)
	}
	g.turnCounts[key]++
	turnCount := g.turnCounts[key]

	consecutive := 0
	for i := len(g.recent) - 1; i >= 0; i-- {
		if g.recent[i] == key {
			consecutive++
		} else {
			break
		}
	}

	winStart := len(g.recent) - repeatGuardWindowSize
	if winStart < 0 {
		winStart = 0
	}
	windowCount := 0
	for i := winStart; i < len(g.recent); i++ {
		if g.recent[i] == key {
			windowCount++
		}
	}
	g.mu.Unlock()

	repeatCount = max(consecutive, max(windowCount, turnCount))
	if consecutive >= 3 || turnCount >= 4 {
		displayTool := strings.TrimSpace(toolName)
		if displayTool == "" {
			displayTool = "tool"
		}
		reason = fmt.Sprintf(
			"Loop guard: %s was called with identical arguments %d times recently and has been blocked before execution. Stop repeating the same call; review the earlier output, change your parameters or approach, or explain the blocker to the user.",
			displayTool, repeatCount,
		)
		return true, repeatCount, reason
	}
	return false, repeatCount, ""
}

// Record registers a tool invocation and returns its repeat count along with a
// corrective reminder whenever the exact same (toolName, args) repeats >= 3
// times consecutively or >= 5 times within the last 8 calls.
func (g *RepeatToolGuard) Record(toolName, argsJSON string) (repeatCount int, reminder string) {
	normName := strings.ToLower(strings.TrimSpace(toolName))
	key := normName + "\x00" + canonicalArgsDigest(argsJSON)

	g.mu.Lock()
	g.recent = append(g.recent, key)
	if len(g.recent) > repeatGuardMaxHistory {
		g.recent = slices.Clone(g.recent[len(g.recent)-repeatGuardMaxHistory:])
	}

	consecutive := 0
	for i := len(g.recent) - 1; i >= 0; i-- {
		if g.recent[i] == key {
			consecutive++
		} else {
			break
		}
	}

	winStart := len(g.recent) - repeatGuardWindowSize
	if winStart < 0 {
		winStart = 0
	}
	windowCount := 0
	for i := winStart; i < len(g.recent); i++ {
		if g.recent[i] == key {
			windowCount++
		}
	}
	g.mu.Unlock()

	repeatCount = max(consecutive, windowCount)
	if consecutive >= 3 || windowCount >= 5 {
		displayTool := strings.TrimSpace(toolName)
		if displayTool == "" {
			displayTool = "tool"
		}
		reminder = fmt.Sprintf(
			"Loop guard: %s was called with identical arguments %d times recently. Stop repeating the same call; review the earlier output, change your parameters or approach, or explain the blocker to the user.",
			displayTool, repeatCount,
		)
	}
	return repeatCount, reminder
}

// repeatArgsDigest computes a canonical SHA-256 hex digest over the FULL
// untruncated tool arguments so calls larger than 4 KiB with identical prefixes
// and distinct suffixes never collide in RepeatToolGuard.
func repeatArgsDigest(toolInput map[string]any, rawInput string) string {
	if len(toolInput) > 0 {
		if b, err := json.Marshal(toolInput); err == nil {
			return digest(b)
		}
	}
	if trimmed := strings.TrimSpace(rawInput); trimmed != "" {
		return canonicalArgsDigest(trimmed)
	}
	return digest([]byte("{}"))
}

func canonicalArgsDigest(argsJSON string) string {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" {
		return digest([]byte("{}"))
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		if norm, err := json.Marshal(parsed); err == nil {
			return digest(norm)
		}
	}
	return digest([]byte(trimmed))
}

// AutoCompactThreshold returns the token count at which automatic context
// compaction should trigger (80% of budgetTokens, with a minimum floor of 32,000).
func AutoCompactThreshold(budgetTokens int64) int64 {
	threshold := int64(float64(budgetTokens) * 0.80)
	if threshold < minAutoCompactTokens {
		return minAutoCompactTokens
	}
	return threshold
}

// NeedsAutoCompact reports whether a conversation with the given ContextStats
// has reached the automatic compaction threshold.
func NeedsAutoCompact(stats ContextStats) bool {
	if stats.Turns < 2 {
		return false
	}
	if stats.UsagePercent >= 80 {
		return true
	}
	return stats.EstimatedTokens >= AutoCompactThreshold(stats.BudgetTokens)
}

var contextOverflowSignals = []string{
	"context_length_exceeded",
	"context_overflow",
	"maximum context length",
	"prompt is too long",
	"too many tokens",
	"input is too long",
	"resource_exhausted",
	"context window",
	"context_window_exceeded",
	"exceeds the context",
	"token limit",
	"request too large",
	"payload too large",
	"request entity too large",
	"content too large",
	"http 413",
	"status 413",
	"error 413",
	"413 payload",
	"413 request",
	"max_tokens_exceeded",
}

// IsContextOverflowError reports whether err is a typed inference context
// overflow error or contains a common model provider context-window overflow signal.
func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, inference.ErrContextOverflow) {
		return true
	}
	var apiErr *inference.APIError
	if errors.As(err, &apiErr) && apiErr != nil && apiErr.ContextOverflow {
		return true
	}
	var checker interface{ IsContextOverflow() bool }
	if errors.As(err, &checker) && checker.IsContextOverflow() {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, sig := range contextOverflowSignals {
		if strings.Contains(msg, sig) {
			return true
		}
	}
	return false
}

func sanitizeSpillToken(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	var b strings.Builder
	b.Grow(min(len(raw), 48))
	lastUnderscore := false
	for i := 0; i < len(raw) && b.Len() < 48; i++ {
		ch := raw[i]
		isAlnum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if isAlnum || ch == '-' {
			b.WriteByte(ch)
			lastUnderscore = false
		} else if !lastUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_-")
	if out == "" {
		return fallback
	}
	return out
}

func tailUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
