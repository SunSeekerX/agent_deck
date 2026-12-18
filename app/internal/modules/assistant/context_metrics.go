package assistant

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxContextBytes             = 128 << 10
	ContextTurnsUnlimited       = -1
	MinFullContextBytes         = 256 << 10
	MaxFullContextBytes         = 16 << 20
	maxCompactedSummaryBytes    = 32 << 10
	defaultCompactionChunkBytes = 48 << 10
	maxLocalCompactBytes        = 8 << 10
	maxCompactTranscriptBytes   = 96 << 10
	compactedSummaryQuestion    = "[Earlier conversation summary]"
)

// ContextStats summarizes conversation length, active context window budget,
// cumulative token accounting, cost, and compaction state for a Conversation.
type ContextStats struct {
	Turns                int     // completed turns in conversation
	WindowTurns          int     // active turns included in context window (post-compaction, capped by MaxTurns)
	MaxTurns             int     // effective context turn limit (12/24/40, or ContextTurnsUnlimited=-1)
	Unlimited            bool    // true when full-pull unlimited context is active (maxTurns < 0)
	ContextBytes         int     // UTF-8 bytes currently in active context window
	MaxContextBytes      int     // 128 KiB in bounded mode, or DynamicContextByteLimit(model) up to 16 MiB in unlimited mode
	EstimatedTokens      int64   // latest turn's real single-window occupancy (LastPromptTokens+LastOutputTokens) if >0 and post-compaction, else accurate CJK/ASCII token estimate of active window
	LastPromptTokens     int64   // latest post-compaction turn's single-call prompt size (never summed across ReAct steps)
	BudgetTokens         int64   // model context window estimate
	SystemTokens         int64   // estimated system prompt tokens for the active conversation
	ToolsTokens          int64   // estimated active tool schema tokens for the active conversation
	MessageTokens        int64   // estimated message tokens in the active prior context window
	ModelLabel           string  // resolved display model label
	WorkDir              string  // resolved working directory
	EstimatedCostUSD     float64 // approximate cumulative USD cost across conversation turns (parent + subagents)
	UsagePercent         int     // 0..100 clamped context utilization percentage
	TotalInputTokens     int64
	TotalOutputTokens    int64
	TotalCacheTokens     int64
	TotalReasonTokens    int64
	SubagentInputTokens  int64
	SubagentOutputTokens int64
	TotalChars           int
	Compacted            bool
	CompactedTurns       int
}

func normalizeModelIdentifier(modelName string) string {
	s := strings.ToLower(strings.TrimSpace(modelName))
	if idx := strings.LastIndex(s, "·"); idx >= 0 {
		if after := strings.TrimSpace(s[idx+len("·"):]); after != "" {
			s = after
		}
	}
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		if after := strings.TrimSpace(s[idx+1:]); after != "" {
			s = after
		}
	}
	return s
}

func hasModelToken(s, token string) bool {
	if s == "" || token == "" {
		return false
	}
	for _, field := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ':' || r == '/' || r == ',' ||
			r == '(' || r == ')' || r == '[' || r == ']' || r == '-' || r == '_'
	}) {
		if field == token {
			return true
		}
	}
	return false
}

// ModelContextBudget returns the estimated context token budget for modelName.
func ModelContextBudget(modelName string) int64 {
	s := normalizeModelIdentifier(modelName)
	switch {
	case strings.Contains(s, "gemini"):
		return 1_000_000
	case strings.Contains(s, "claude"):
		if hasModelToken(s, "1m") {
			return 1_000_000
		}
		return 200_000
	case strings.Contains(s, "gpt-4.1") || strings.Contains(s, "gpt4.1"):
		return 1_000_000
	case strings.Contains(s, "gpt-5.4") || strings.Contains(s, "gpt5.4") ||
		strings.Contains(s, "gpt-5.3-codex") || strings.Contains(s, "gpt-5.2-codex") || strings.Contains(s, "gpt-5.1-codex"):
		return 400_000
	case strings.Contains(s, "gpt-5") || strings.Contains(s, "gpt5") ||
		strings.Contains(s, "gpt-6") || strings.Contains(s, "gpt6") ||
		matchesReasoningSeriesModel(s):
		return 200_000
	case strings.Contains(s, "grok"):
		if strings.Contains(s, "grok-4-fast") || strings.Contains(s, "grok-4.1") ||
			strings.Contains(s, "grok-4-1") || strings.Contains(s, "grok-code") || strings.Contains(s, "grok-5") {
			return 256_000
		}
		return 131_072
	case strings.Contains(s, "deepseek"):
		return 128_000
	default:
		return 128_000
	}
}

func contextBytesBudgetForTokens(budgetTokens int64) int {
	if budgetTokens <= 0 {
		budgetTokens = 128_000
	}
	limit := budgetTokens * 4
	if limit < MinFullContextBytes {
		limit = MinFullContextBytes
	}
	if limit > MaxFullContextBytes {
		limit = MaxFullContextBytes
	}
	return int(limit)
}

// ModelContextBytesBudget returns the dynamic UTF-8 byte cap for full-pull context
// scaled to the model's context token budget: clamp(budgetTokens * 4, 256 KiB, 16 MiB).
func ModelContextBytesBudget(modelName string) int {
	return contextBytesBudgetForTokens(ModelContextBudget(modelName))
}

// DynamicContextByteLimit returns the dynamic UTF-8 byte cap for modelName's
// full-pull context window (alias of ModelContextBytesBudget).
func DynamicContextByteLimit(modelName string) int {
	return ModelContextBytesBudget(modelName)
}

// SubagentTokenTotals sums input and output tokens recorded across all subagent runs in r.
func SubagentTokenTotals(r Receipt) (inTok, outTok int64) {
	if r.SubagentInputTokens > 0 || r.SubagentOutputTokens > 0 {
		return r.SubagentInputTokens, r.SubagentOutputTokens
	}
	for _, st := range r.Steps {
		for _, sub := range st.Subagents {
			inTok += sub.InputTokens
			outTok += sub.OutputTokens
		}
	}
	return inTok, outTok
}

// TurnContextOccupancyTokens returns the real single-window context occupancy
// for a completed turn, preferring explicit lastPromptTokens/lastOutputTokens
// (or persisted Receipt.LastPromptTokens/LastOutputTokens) and falling back
// cleanly without multi-step ReAct or subagent inflation.
func TurnContextOccupancyTokens(r Receipt, lastPromptTokens, lastOutputTokens int64) (promptTok, totalOcc int64) {
	if lastPromptTokens <= 0 && r.LastPromptTokens > 0 {
		lastPromptTokens = r.LastPromptTokens
		lastOutputTokens = r.LastOutputTokens
	}
	if lastPromptTokens > 0 {
		out := lastOutputTokens
		if out < 0 {
			out = 0
		}
		return lastPromptTokens, lastPromptTokens + out
	}
	subIn, subOut := SubagentTokenTotals(r)
	parentIn := r.InputTokens - subIn
	if parentIn < 0 {
		parentIn = 0
	}
	parentOut := r.OutputTokens - subOut
	if parentOut < 0 {
		parentOut = 0
	}
	if r.Calls > 1 {
		calls := int64(r.Calls)
		if parentIn > 0 {
			parentIn = (parentIn + calls - 1) / calls
		}
		if parentOut > 0 {
			parentOut = (parentOut + calls - 1) / calls
		}
	}
	return parentIn, parentIn + parentOut
}

// EstimateTurnCostUSD returns an approximate USD cost for a turn given the model
// name and input, output, and cache-read token counts.
func EstimateTurnCostUSD(modelName string, in, out, cacheRead int64) float64 {
	if in < 0 {
		in = 0
	}
	if out < 0 {
		out = 0
	}
	if cacheRead < 0 {
		cacheRead = 0
	}
	if in == 0 && out == 0 && cacheRead == 0 {
		return 0
	}

	s := normalizeModelIdentifier(modelName)
	var inPerM, outPerM, cachePerM float64
	switch {
	case strings.Contains(s, "claude"):
		switch {
		case strings.Contains(s, "opus-4-5") || strings.Contains(s, "opus-4.5") ||
			strings.Contains(s, "opus-4-6") || strings.Contains(s, "opus-4.6"):
			inPerM, outPerM, cachePerM = 5.00, 25.00, 0.50
		case strings.Contains(s, "opus"):
			inPerM, outPerM, cachePerM = 15.00, 75.00, 1.50
		case strings.Contains(s, "haiku"):
			inPerM, outPerM, cachePerM = 0.80, 4.00, 0.08
		default: // sonnet & general claude
			inPerM, outPerM, cachePerM = 3.00, 15.00, 0.30
		}
	case strings.Contains(s, "gemini"):
		switch {
		case strings.Contains(s, "flash-lite"):
			inPerM, outPerM, cachePerM = 0.075, 0.30, 0.01875
		case strings.Contains(s, "flash"):
			inPerM, outPerM, cachePerM = 0.15, 0.60, 0.0375
		default: // pro
			inPerM, outPerM, cachePerM = 1.25, 10.00, 0.3125
		}
	case strings.Contains(s, "deepseek"):
		if strings.Contains(s, "reasoner") || hasModelToken(s, "r1") {
			inPerM, outPerM, cachePerM = 0.55, 2.19, 0.14
		} else {
			inPerM, outPerM, cachePerM = 0.27, 1.10, 0.07
		}
	case strings.Contains(s, "grok"):
		if strings.Contains(s, "fast") || strings.Contains(s, "mini") {
			inPerM, outPerM, cachePerM = 0.30, 0.50, 0.075
		} else {
			inPerM, outPerM, cachePerM = 3.00, 15.00, 0.75
		}
	case strings.Contains(s, "gpt-5") || strings.Contains(s, "gpt5") ||
		strings.Contains(s, "gpt-6") || strings.Contains(s, "gpt6"):
		switch {
		case strings.Contains(s, "nano"):
			inPerM, outPerM, cachePerM = 0.10, 0.40, 0.025
		case strings.Contains(s, "mini"):
			inPerM, outPerM, cachePerM = 0.40, 1.60, 0.10
		default:
			inPerM, outPerM, cachePerM = 1.25, 10.00, 0.125
		}
	case strings.Contains(s, "gpt-4.1") || strings.Contains(s, "gpt4.1"):
		switch {
		case strings.Contains(s, "nano"):
			inPerM, outPerM, cachePerM = 0.10, 0.40, 0.025
		case strings.Contains(s, "mini"):
			inPerM, outPerM, cachePerM = 0.40, 1.60, 0.10
		default:
			inPerM, outPerM, cachePerM = 2.00, 8.00, 0.50
		}
	case strings.Contains(s, "gpt-4o"):
		if strings.Contains(s, "mini") {
			inPerM, outPerM, cachePerM = 0.15, 0.60, 0.075
		} else {
			inPerM, outPerM, cachePerM = 2.50, 10.00, 1.25
		}
	case matchesReasoningSeriesModel(s):
		if strings.Contains(s, "mini") {
			inPerM, outPerM, cachePerM = 1.10, 4.40, 0.275
		} else {
			inPerM, outPerM, cachePerM = 2.00, 8.00, 0.50
		}
	default:
		inPerM, outPerM, cachePerM = 1.00, 4.00, 0.25
	}

	uncachedIn := in - cacheRead
	if uncachedIn < 0 {
		uncachedIn = 0
	}
	const perMillion = 1_000_000.0
	return (float64(uncachedIn)*inPerM + float64(cacheRead)*cachePerM + float64(out)*outPerM) / perMillion
}

func matchesReasoningSeriesModel(s string) bool {
	if s == "" {
		return false
	}
	for _, field := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ':' || r == '/' || r == ',' || r == '(' || r == ')'
	}) {
		for _, prefix := range []string{"o1", "o3", "o4"} {
			if field == prefix {
				return true
			}
			if strings.HasPrefix(field, prefix) {
				next := field[len(prefix)]
				if next == '-' || next == '.' || next == '_' {
					return true
				}
			}
		}
	}
	return false
}

// EstimateTokens estimates token count for mixed CJK and ASCII/UTF-8 text
// using ~1.5 tokens per CJK rune and ~1 token per 4 non-CJK bytes.
func EstimateTokens(text string) int64 {
	if text == "" {
		return 0
	}
	var cjkRunes, otherBytes int64
	for _, r := range text {
		if isCJKRune(r) {
			cjkRunes++
		} else {
			n := utf8.RuneLen(r)
			if n < 1 {
				n = 1
			}
			otherBytes += int64(n)
		}
	}
	quarterTokens := cjkRunes*6 + otherBytes
	if quarterTokens <= 0 {
		return 0
	}
	return (quarterTokens + 3) / 4
}

func isCJKRune(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF: // CJK Unified Ideographs
		return true
	case r >= 0x3400 && r <= 0x4DBF: // CJK Extension A
		return true
	case r >= 0xF900 && r <= 0xFAFF: // CJK Compatibility Ideographs
		return true
	case r >= 0x3000 && r <= 0x30FF: // CJK Symbols, Punctuation, Hiragana, Katakana
		return true
	case r >= 0xFF00 && r <= 0xFFEF: // Halfwidth and Fullwidth Forms
		return true
	case r >= 0xAC00 && r <= 0xD7AF: // Hangul Syllables
		return true
	case r >= 0x1100 && r <= 0x11FF || r >= 0x3130 && r <= 0x318F: // Hangul Jamo
		return true
	case r >= 0x20000 && r <= 0x2FA1F: // CJK Extension B..G & Compatibility Supplement
		return true
	default:
		return false
	}
}

var builtinHarnessToolNames = [...]string{
	"list_dir", "read_file", "search_files", "write_file", "edit_file", "organize_folder", "export_artifact",
	"fetch_web", "submit_web_form",
	"run_command",
	"spawn_subagent",
	"propose_schedule", "list_schedules",
	"send_notification",
}

func estimateRequestSystemTokens(req Request) int64 {
	const baseHarnessPromptTokens int64 = 180
	tok := baseHarnessPromptTokens
	if sp := strings.TrimSpace(req.SystemPrompt); sp != "" {
		tok += EstimateTokens(sp)
	}
	if wd := strings.TrimSpace(req.WorkDir); wd != "" {
		tok += EstimateTokens(wd)
	}
	return tok
}

func estimateRequestToolsTokens(req Request) int64 {
	const avgBuiltinToolTokens int64 = 110
	var total int64
	if len(req.DisabledToolGroups) == 0 && len(req.DisabledTools) == 0 {
		total = int64(len(builtinHarnessToolNames)) * avgBuiltinToolTokens
		if req.AllowCLIDelegate {
			total += avgBuiltinToolTokens
		}
	} else {
		disabledGroups := make(map[string]bool, len(req.DisabledToolGroups))
		for _, g := range req.DisabledToolGroups {
			disabledGroups[strings.ToLower(strings.TrimSpace(g))] = true
		}
		disabledTools := make(map[string]bool, len(req.DisabledTools))
		for _, name := range req.DisabledTools {
			disabledTools[strings.ToLower(strings.TrimSpace(name))] = true
		}
		for _, name := range builtinHarnessToolNames {
			if disabledGroups[ToolGroupOf(name)] || disabledTools[name] {
				continue
			}
			total += avgBuiltinToolTokens
		}
		if req.AllowCLIDelegate && !disabledTools["delegate_cli"] {
			total += avgBuiltinToolTokens
		}
	}
	for _, ct := range req.CustomTools {
		if !ct.Enabled {
			continue
		}
		total += 30 + EstimateTokens(ct.Name) + EstimateTokens(ct.Description)
		for _, p := range ct.Params {
			total += 12 + EstimateTokens(p.Name) + EstimateTokens(p.Description)
		}
	}
	return total
}

// ContextStats computes real conversation length, active context window usage,
// cost estimates, and cumulative token statistics without performing any I/O.
func (c Conversation) ContextStats(maxTurns int, modelName string) ContextStats {
	unlimited := maxTurns < 0
	effMaxTurns := ContextTurnsUnlimited
	if !unlimited {
		effMaxTurns = effectiveContextTurns(maxTurns)
	}
	effModel := strings.TrimSpace(modelName)
	if effModel == "" {
		effModel = strings.TrimSpace(c.ModelLabel)
	}
	if effModel == "" {
		for i := len(c.Turns) - 1; i >= 0; i-- {
			if lbl := strings.TrimSpace(c.Turns[i].Reply.ModelLabel); lbl != "" {
				effModel = lbl
				break
			}
		}
	}
	workDir := strings.TrimSpace(c.WorkDir)
	if workDir == "" {
		for i := len(c.Turns) - 1; i >= 0; i-- {
			if wd := strings.TrimSpace(c.Turns[i].Request.WorkDir); wd != "" {
				workDir = wd
				break
			}
		}
	}

	budget := ModelContextBudget(effModel)
	maxBytes := MaxContextBytes
	if unlimited {
		maxBytes = contextBytesBudgetForTokens(budget)
	}

	compactedUntil := c.CompactedUntil
	if compactedUntil < 0 {
		compactedUntil = 0
	}
	if compactedUntil > len(c.Turns) {
		compactedUntil = len(c.Turns)
	}
	hasSummary := strings.TrimSpace(c.CompactedSummary) != "" && compactedUntil > 0

	stats := ContextStats{
		MaxTurns:        effMaxTurns,
		Unlimited:       unlimited,
		MaxContextBytes: maxBytes,
		BudgetTokens:    budget,
		ModelLabel:      effModel,
		WorkDir:         workDir,
		Compacted:       hasSummary,
	}

	lastTokenTurnIdx := -1
	for i, turn := range c.Turns {
		stats.TotalInputTokens += turn.Reply.InputTokens
		stats.TotalOutputTokens += turn.Reply.OutputTokens
		stats.TotalCacheTokens += turn.Reply.CacheReadTokens
		stats.TotalReasonTokens += turn.Reply.ReasoningTokens
		subIn, subOut := SubagentTokenTotals(turn.Reply)
		stats.SubagentInputTokens += subIn
		stats.SubagentOutputTokens += subOut
		stats.TotalChars += utf8.RuneCountInString(turn.Request.Instruction) + utf8.RuneCountInString(turn.Reply.Result)
		turnModel := strings.TrimSpace(turn.Reply.ModelLabel)
		if turnModel == "" {
			turnModel = effModel
		}
		stats.EstimatedCostUSD += turnEstimatedCostUSD(turn.Reply, turnModel)
		if turn.Reply.Phase == Done {
			stats.Turns++
			if hasSummary && i < compactedUntil {
				stats.CompactedTurns++
			}
			if turn.Reply.Result != "" && i >= compactedUntil {
				if _, occ := TurnContextOccupancyTokens(turn.Reply, turn.Reply.LastPromptTokens, turn.Reply.LastOutputTokens); occ > 0 {
					lastTokenTurnIdx = i
				}
			}
		}
	}

	var prior []Exchange
	if unlimited {
		prior = c.PreviousForTokenBudget(len(c.Turns), ContextTurnsUnlimited, budget)
	} else {
		prior = c.previous(len(c.Turns), effMaxTurns)
	}
	var msgEst int64
	for _, ex := range prior {
		stats.ContextBytes += len(ex.Question) + len(ex.Reply)
		msgEst += EstimateTokens(ex.Question) + EstimateTokens(ex.Reply)
	}
	stats.MessageTokens = msgEst
	if len(c.Turns) > 0 {
		lastReq := c.Turns[len(c.Turns)-1].Request
		stats.SystemTokens = estimateRequestSystemTokens(lastReq)
		stats.ToolsTokens = estimateRequestToolsTokens(lastReq)
	}

	stats.WindowTurns = len(prior)
	if hasSummary && stats.WindowTurns > 0 {
		stats.WindowTurns--
	}

	if lastTokenTurnIdx >= 0 {
		lastReply := c.Turns[lastTokenTurnIdx].Reply
		promptTok, occ := TurnContextOccupancyTokens(lastReply, lastReply.LastPromptTokens, lastReply.LastOutputTokens)
		var newerEst int64
		for i := lastTokenTurnIdx + 1; i < len(c.Turns); i++ {
			t := c.Turns[i]
			if t.Reply.Phase == Done && t.Reply.Result != "" {
				newerEst += EstimateTokens(formatTurnQuestionWithSteers(t)) + EstimateTokens(t.Reply.Result)
			}
		}
		stats.LastPromptTokens = promptTok
		stats.EstimatedTokens = occ + newerEst
	}
	if stats.EstimatedTokens == 0 && len(prior) > 0 {
		stats.EstimatedTokens = msgEst
	}

	stats.UsagePercent = computeContextUsagePercent(stats)
	return stats
}

// ContextStatsWithLastPrompt returns ContextStats overriding real context window
// occupancy with an explicit latest single-call prompt+output measurement when > 0.
func (c Conversation) ContextStatsWithLastPrompt(maxTurns int, modelName string, lastPromptTokens, lastOutputTokens int64) ContextStats {
	stats := c.ContextStats(maxTurns, modelName)
	if lastPromptTokens > 0 {
		out := lastOutputTokens
		if out < 0 {
			out = 0
		}
		stats.LastPromptTokens = lastPromptTokens
		stats.EstimatedTokens = lastPromptTokens + out
		stats.UsagePercent = computeContextUsagePercent(stats)
	}
	return stats
}

func computeContextUsagePercent(stats ContextStats) int {
	var tokPct int64
	if stats.BudgetTokens > 0 && stats.EstimatedTokens > 0 {
		if stats.EstimatedTokens >= stats.BudgetTokens {
			tokPct = 100
		} else {
			tokPct = stats.EstimatedTokens * 100 / stats.BudgetTokens
		}
	}
	var bytePct int64
	if stats.MaxContextBytes > 0 && stats.ContextBytes > 0 {
		if stats.ContextBytes >= stats.MaxContextBytes {
			bytePct = 100
		} else {
			bytePct = int64(stats.ContextBytes) * 100 / int64(stats.MaxContextBytes)
		}
	}
	var pct int64
	if stats.Unlimited {
		if stats.BudgetTokens > 0 && stats.EstimatedTokens > 0 {
			pct = tokPct
		} else {
			pct = bytePct
		}
	} else {
		pct = max(tokPct, bytePct)
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return int(pct)
}

// ExportMarkdown renders the full conversation as clean, self-contained Markdown.
func (c Conversation) ExportMarkdown() string {
	var b strings.Builder
	title := strings.TrimSpace(c.Title)
	if title == "" {
		title = "Conversation"
	}
	b.WriteString("# ")
	b.WriteString(title)
	b.WriteString("\n")

	stats := c.ContextStats(0, "")
	var meta []string
	if !c.Updated.IsZero() {
		meta = append(meta, "Updated: "+c.Updated.Format("2006-01-02 15:04:05"))
	}
	meta = append(meta, fmt.Sprintf("Turns: %d", len(c.Turns)))
	if stats.Compacted {
		meta = append(meta, fmt.Sprintf("Compacted: %d earlier turns", stats.CompactedTurns))
	}
	if stats.TotalInputTokens > 0 || stats.TotalOutputTokens > 0 {
		meta = append(meta, fmt.Sprintf("Tokens: %d in / %d out", stats.TotalInputTokens, stats.TotalOutputTokens))
	}
	if len(meta) > 0 {
		b.WriteString("\n> ")
		b.WriteString(strings.Join(meta, " · "))
		b.WriteString("\n")
	}

	if summary := strings.TrimSpace(c.CompactedSummary); summary != "" {
		b.WriteString("\n## Compacted Summary\n\n")
		b.WriteString(summary)
		b.WriteString("\n")
	}

	for i, turn := range c.Turns {
		b.WriteString("\n---\n\n")
		fmt.Fprintf(&b, "## Turn %d\n\n", i+1)

		b.WriteString("### User")
		if !turn.Reply.Started.IsZero() {
			b.WriteString(" · ")
			b.WriteString(turn.Reply.Started.Format("2006-01-02 15:04:05"))
		}
		b.WriteString("\n\n")
		if q := strings.TrimSpace(turn.Request.Instruction); q != "" {
			b.WriteString(q)
			b.WriteString("\n")
		}
		if len(turn.Reply.SteeredMessages) > 0 {
			b.WriteString("\n[User Steering]\n")
			for _, sm := range turn.Reply.SteeredMessages {
				if trimmed := strings.TrimSpace(sm); trimmed != "" {
					b.WriteString("- ")
					b.WriteString(trimmed)
					b.WriteString("\n")
				}
			}
		}
		if len(turn.Request.Paths) > 0 {
			b.WriteString("\nAttachments: ")
			names := make([]string, 0, len(turn.Request.Paths))
			for _, p := range turn.Request.Paths {
				base := filepath.Base(p)
				if base == "" || base == "." {
					base = p
				}
				names = append(names, "`"+base+"`")
			}
			b.WriteString(strings.Join(names, ", "))
			b.WriteString("\n")
		}
		if u := strings.TrimSpace(turn.Request.Web.URL); u != "" {
			b.WriteString("\nWeb: ")
			b.WriteString(u)
			b.WriteString("\n")
		}

		b.WriteString("\n### Assistant")
		if lbl := strings.TrimSpace(turn.Reply.ModelLabel); lbl != "" {
			b.WriteString(" (")
			b.WriteString(lbl)
			b.WriteString(")")
		}
		if turn.Reply.Phase != "" && turn.Reply.Phase != Done {
			b.WriteString(" [")
			b.WriteString(string(turn.Reply.Phase))
			b.WriteString("]")
		} else if turn.Reply.Partial {
			b.WriteString(" [partial]")
		}
		b.WriteString("\n\n")

		if think := strings.TrimSpace(turn.Reply.Thinking); think != "" {
			b.WriteString("<details>\n<summary>Thinking</summary>\n\n")
			b.WriteString(think)
			b.WriteString("\n\n</details>\n\n")
		}

		if len(turn.Reply.Steps) > 0 {
			for _, step := range turn.Reply.Steps {
				name := strings.TrimSpace(step.ToolName)
				if name == "" {
					name = strings.TrimSpace(step.Title)
				}
				if name == "" {
					name = step.Kind
				}
				line := fmt.Sprintf("- `%s` (%s)", name, step.Status)
				if sum := strings.TrimSpace(step.Summary); sum != "" {
					line += ": " + sum
				}
				b.WriteString(line)
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}

		if ans := strings.TrimSpace(turn.Reply.Result); ans != "" {
			b.WriteString(ans)
			b.WriteString("\n")
		}
		if turn.Reply.Error != "" && turn.Reply.Phase == Failed {
			b.WriteString("\n> Error: ")
			b.WriteString(turn.Reply.Error)
			b.WriteString("\n")
		}
	}

	return b.String()
}

// turnEstimatedCostUSD computes accurate mixed-model cost for a turn by billing
// parent-only tokens at turnModel's rate plus each subagent's own model rate
// (from SubagentRun.EstimatedCostUSD or SubagentRun.ModelLabel). Legacy turns
// or same-model subagents bill in a single division for zero floating-point drift.
func turnEstimatedCostUSD(r Receipt, turnModel string) float64 {
	normParent := normalizeModelIdentifier(turnModel)
	var pricedSubIn, pricedSubOut, pricedSubCache int64
	var pricedSubCost float64
	hasDistinctSubagentPricing := false
	var detailedCache int64

	for _, st := range r.Steps {
		for _, sub := range st.Subagents {
			if sub.InputTokens == 0 && sub.OutputTokens == 0 && sub.CacheReadTokens == 0 && sub.EstimatedCostUSD == 0 {
				continue
			}
			detailedCache += sub.CacheReadTokens
			subModel := strings.TrimSpace(sub.ModelLabel)
			normSub := normalizeModelIdentifier(subModel)
			var subCost float64
			hasPricing := false
			switch {
			case sub.EstimatedCostUSD > 0:
				subCost = sub.EstimatedCostUSD
				hasPricing = true
			case subModel != "":
				subCost = EstimateTurnCostUSD(subModel, sub.InputTokens, sub.OutputTokens, sub.CacheReadTokens)
				hasPricing = true
			}
			if !hasPricing {
				continue
			}
			// Keep bit-identical single-division pricing when subagent uses the exact
			// same normalized model and its stored cost matches that model's formula.
			if normSub != "" && normSub == normParent {
				expectedSame := EstimateTurnCostUSD(turnModel, sub.InputTokens, sub.OutputTokens, sub.CacheReadTokens)
				if subCost == expectedSame {
					continue
				}
			}
			hasDistinctSubagentPricing = true
			pricedSubIn += sub.InputTokens
			pricedSubOut += sub.OutputTokens
			pricedSubCache += sub.CacheReadTokens
			pricedSubCost += subCost
		}
	}

	if !hasDistinctSubagentPricing {
		if r.SubagentCostUSD > 0 {
			subIn, subOut := SubagentTokenTotals(r)
			subCache := max(detailedCache, r.SubagentCacheReadTokens)
			expectedSame := EstimateTurnCostUSD(turnModel, subIn, subOut, subCache)
			if r.SubagentCostUSD != expectedSame {
				parentIn := r.InputTokens - subIn
				if parentIn < 0 {
					parentIn = 0
				}
				parentOut := r.OutputTokens - subOut
				if parentOut < 0 {
					parentOut = 0
				}
				return EstimateTurnCostUSD(turnModel, parentIn, parentOut, max(0, r.CacheReadTokens-subCache)) + r.SubagentCostUSD
			}
		}
		return EstimateTurnCostUSD(turnModel, r.InputTokens, r.OutputTokens, r.CacheReadTokens)
	}

	parentIn := r.InputTokens - pricedSubIn
	if parentIn < 0 {
		parentIn = 0
	}
	parentOut := r.OutputTokens - pricedSubOut
	if parentOut < 0 {
		parentOut = 0
	}
	parentCache := r.CacheReadTokens - pricedSubCache
	if parentCache < 0 {
		parentCache = 0
	}
	return EstimateTurnCostUSD(turnModel, parentIn, parentOut, parentCache) + pricedSubCost
}

// CompactionSegment represents one complete or cleanly split UTF-8 slice of a
// completed conversation turn for zero-truncation hierarchical compaction.
type CompactionSegment struct {
	TurnIndex  int    // 0-based turn index in Conversation.Turns
	PartIndex  int    // 1-based part number when split
	TotalParts int    // >= 1
	Header     string // e.g. "[Turn 1]" or "[Turn 1 Part 2/3]"
	Content    string // full untruncated UTF-8 slice for this part
}

func sanitizeFullCompactionText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", ""))
}

// splitUTF8CleanChunks splits s into sequential UTF-8-valid chunks each <= maxBytes
// (preferring newline boundaries near the end of each window) with ZERO bytes dropped.
func splitUTF8CleanChunks(s string, maxBytes int) []string {
	if s == "" {
		return []string{""}
	}
	if maxBytes <= 0 || len(s) <= maxBytes {
		return []string{s}
	}
	var parts []string
	rem := s
	for len(rem) > 0 {
		if len(rem) <= maxBytes {
			parts = append(parts, rem)
			break
		}
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(rem[cut]) {
			cut--
		}
		if cut == 0 {
			_, sz := utf8.DecodeRuneInString(rem)
			if sz <= 0 {
				sz = 1
			}
			cut = sz
		} else {
			minNL := cut * 3 / 4
			if nl := strings.LastIndexByte(rem[:cut], '\n'); nl >= minNL {
				cut = nl + 1
			}
		}
		parts = append(parts, rem[:cut])
		rem = rem[cut:]
	}
	return parts
}

func buildTurnCompactionSegments(turnIdx int, t Turn, maxChunkBytes int) []CompactionSegment {
	q := sanitizeFullCompactionText(formatTurnQuestionWithSteers(t))
	a := sanitizeFullCompactionText(t.Reply.Result)
	fullBody := "User: " + q + "\nAssistant: " + a

	singleHeader := fmt.Sprintf("[Turn %d]", turnIdx+1)
	if len(singleHeader)+1+len(fullBody)+2 <= maxChunkBytes {
		return []CompactionSegment{{
			TurnIndex:  turnIdx,
			PartIndex:  1,
			TotalParts: 1,
			Header:     singleHeader,
			Content:    fullBody,
		}}
	}

	headerReserve := len(fmt.Sprintf("[Turn %d Part 9999/9999]\n\n\n", turnIdx+1))
	partBudget := maxChunkBytes - headerReserve
	if partBudget < 64 {
		partBudget = max(16, maxChunkBytes/2)
	}
	parts := splitUTF8CleanChunks(fullBody, partBudget)
	total := len(parts)
	out := make([]CompactionSegment, total)
	for i, part := range parts {
		header := singleHeader
		if total > 1 {
			header = fmt.Sprintf("[Turn %d Part %d/%d]", turnIdx+1, i+1, total)
		}
		out[i] = CompactionSegment{
			TurnIndex:  turnIdx,
			PartIndex:  i + 1,
			TotalParts: total,
			Header:     header,
			Content:    part,
		}
	}
	return out
}

// BuildCompactionSegmentChunks partitions every completed post-compaction turn
// of c into sequential chunks of CompactionSegment with ZERO truncation.
// Oversized single turns exceeding maxChunkBytes (default 48 KiB) are split
// cleanly on UTF-8 rune/line boundaries into sequential parts across chunks so
// 100% of every byte of every turn (including SteeredMessages) is preserved.
func BuildCompactionSegmentChunks(c Conversation, maxChunkBytes int) [][]CompactionSegment {
	if maxChunkBytes <= 0 {
		maxChunkBytes = defaultCompactionChunkBytes
	}
	start := c.CompactedUntil
	if start < 0 {
		start = 0
	}
	if start > len(c.Turns) {
		start = len(c.Turns)
	}

	var chunks [][]CompactionSegment
	var cur []CompactionSegment
	curBytes := 0
	for i := start; i < len(c.Turns); i++ {
		t := c.Turns[i]
		if t.Reply.Phase != Done || strings.TrimSpace(t.Reply.Result) == "" {
			continue
		}
		segs := buildTurnCompactionSegments(i, t, maxChunkBytes)
		for _, seg := range segs {
			segBytes := len(seg.Header) + 1 + len(seg.Content) + 2
			if len(cur) > 0 && curBytes+segBytes > maxChunkBytes {
				chunks = append(chunks, cur)
				cur = nil
				curBytes = 0
			}
			cur = append(cur, seg)
			curBytes += segBytes
		}
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

// FormatCompactionSegmentChunk renders an optional prior rolling summary
// (capped at maxCompactedSummaryBytes = 32 KiB) followed by every segment in
// chunk completely verbatim without truncating segment content.
func FormatCompactionSegmentChunk(prevSummary string, chunk []CompactionSegment) string {
	var b strings.Builder
	if prev := strings.TrimSpace(prevSummary); prev != "" {
		b.WriteString("[Previous Summary]\n")
		b.WriteString(capUTF8Bytes(prev, maxCompactedSummaryBytes))
		b.WriteString("\n\n")
	}
	for i, seg := range chunk {
		if i > 0 {
			b.WriteString("\n\n")
		}
		if h := strings.TrimSpace(seg.Header); h != "" {
			b.WriteString(h)
			b.WriteByte('\n')
		}
		b.WriteString(seg.Content)
	}
	return strings.TrimSpace(b.String())
}

// SplitCompactionChunks partitions all completed turns in chronological order
// into contiguous chunks where each chunk's formatted text stays within
// maxChunkBytes (default maxCompactTranscriptBytes), ensuring ZERO early turns
// are ever dropped during hierarchical compaction.
func SplitCompactionChunks(turns []Turn, maxChunkBytes int) [][]Turn {
	if maxChunkBytes <= 0 {
		maxChunkBytes = maxCompactTranscriptBytes
	}
	const defaultEntryCap = 12 << 10
	entryCap := min(defaultEntryCap, max(256, maxChunkBytes))

	var chunks [][]Turn
	var cur []Turn
	curBytes := 0
	for _, t := range turns {
		if t.Reply.Phase != Done || strings.TrimSpace(t.Reply.Result) == "" {
			continue
		}
		blockLen := len(formatCompactionTurnBlock(t, entryCap))
		if len(cur) > 0 && curBytes+blockLen > maxChunkBytes {
			chunks = append(chunks, cur)
			cur = nil
			curBytes = 0
		}
		cur = append(cur, t)
		curBytes += blockLen
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

// BuildCompactionChunksForConversation extracts the active post-compaction
// summary and partitions every remaining completed turn into lossless chunks.
func BuildCompactionChunksForConversation(c Conversation, maxChunkBytes int) (initialSummary string, chunks [][]Turn) {
	start := c.CompactedUntil
	if start < 0 {
		start = 0
	}
	if start > len(c.Turns) {
		start = len(c.Turns)
	}
	if prev := strings.TrimSpace(c.CompactedSummary); prev != "" && start > 0 {
		initialSummary = prev
	}
	if maxChunkBytes <= 0 {
		maxChunkBytes = maxCompactTranscriptBytes
	}
	// Reserve headroom for the rolling [Previous Summary] prefix in each chunk.
	summaryReserve := min(maxCompactedSummaryBytes+64, maxChunkBytes/3)
	chunkBudget := max(256, maxChunkBytes-summaryReserve)
	return initialSummary, SplitCompactionChunks(c.Turns[start:], chunkBudget)
}

// FormatCompactionChunk formats an optional prior rolling summary plus all
// completed turns in chunk for one step of hierarchical compaction.
func FormatCompactionChunk(prevSummary string, chunk []Turn, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = maxCompactTranscriptBytes
	}
	var prefix string
	if prev := strings.TrimSpace(prevSummary); prev != "" {
		prefixCap := min(maxCompactedSummaryBytes, max(128, maxBytes/3))
		prefix = "[Previous Summary]\n" + capUTF8Bytes(prev, prefixCap) + "\n\n"
	}
	remaining := maxBytes - len(prefix)
	if remaining <= 0 {
		return strings.TrimSpace(capUTF8Bytes(prefix, maxBytes))
	}

	var completed []Turn
	for _, t := range chunk {
		if t.Reply.Phase == Done && strings.TrimSpace(t.Reply.Result) != "" {
			completed = append(completed, t)
		}
	}
	if len(completed) == 0 {
		return strings.TrimSpace(prefix)
	}

	const defaultEntryCap = 12 << 10
	entryCap := min(defaultEntryCap, max(256, remaining))
	blocks := make([]string, len(completed))
	total := 0
	for i, t := range completed {
		blk := formatCompactionTurnBlock(t, entryCap)
		blocks[i] = blk
		total += len(blk)
	}
	// If the chunk still exceeds remaining bytes (e.g. caller passed a tight maxBytes),
	// proportionally cap every turn so ZERO turns in the chunk are dropped.
	if total > remaining {
		perTurn := max(64, remaining/len(completed))
		for i, t := range completed {
			blocks[i] = formatCompactionTurnBlock(t, perTurn)
		}
	}

	var b strings.Builder
	b.Grow(min(maxBytes, len(prefix)+total))
	b.WriteString(prefix)
	for _, blk := range blocks {
		b.WriteString(blk)
	}
	return strings.TrimSpace(capUTF8Bytes(b.String(), maxBytes))
}

func formatCompactionTurnBlock(t Turn, maxEntryBytes int) string {
	const framing = len("User: \nAssistant: \n\n")
	payloadBudget := maxEntryBytes - framing
	if payloadBudget < 16 {
		payloadBudget = 16
	}
	qCap := max(8, payloadBudget/3)
	aCap := max(8, payloadBudget-qCap)
	q := capCompactExcerpt(strings.TrimSpace(formatTurnQuestionWithSteers(t)), qCap)
	a := capCompactExcerpt(strings.TrimSpace(t.Reply.Result), aCap)
	return "User: " + q + "\nAssistant: " + a + "\n\n"
}

// buildCompactTranscript serializes any prior compacted summary plus completed
// post-compaction turns into a bounded UTF-8 transcript for model summarization.
func buildCompactTranscript(c Conversation, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = maxCompactTranscriptBytes
	}
	start := c.CompactedUntil
	if start < 0 {
		start = 0
	}
	if start > len(c.Turns) {
		start = len(c.Turns)
	}

	var prefix string
	if prev := strings.TrimSpace(c.CompactedSummary); prev != "" && start > 0 {
		prefix = "[Previous Summary]\n" + capUTF8Bytes(prev, maxCompactedSummaryBytes) + "\n\n"
	}

	remaining := maxBytes - len(prefix)
	if remaining <= 0 {
		return capUTF8Bytes(prefix, maxBytes)
	}

	const maxEntryBytes = 12 << 10
	var blocks []string
	used := 0
	for i := len(c.Turns) - 1; i >= start; i-- {
		t := c.Turns[i]
		if t.Reply.Phase != Done || strings.TrimSpace(t.Reply.Result) == "" {
			continue
		}
		q := capCompactExcerpt(strings.TrimSpace(t.Request.Instruction), maxEntryBytes/3)
		a := capCompactExcerpt(strings.TrimSpace(t.Reply.Result), maxEntryBytes*2/3)
		block := "User: " + q + "\nAssistant: " + a + "\n\n"
		if used+len(block) > remaining {
			if len(blocks) == 0 {
				block = capUTF8Bytes(block, remaining)
				if block != "" {
					blocks = append(blocks, block)
				}
			}
			break
		}
		blocks = append(blocks, block)
		used += len(block)
	}
	slices.Reverse(blocks)

	var b strings.Builder
	b.Grow(len(prefix) + used)
	b.WriteString(prefix)
	for _, blk := range blocks {
		b.WriteString(blk)
	}
	return strings.TrimSpace(b.String())
}

// buildLocalCompactSummary produces a deterministic extractive summary used when
// no model is configured or the model call fails during /compact.
func buildLocalCompactSummary(c Conversation) string {
	start := c.CompactedUntil
	if start < 0 {
		start = 0
	}
	if start > len(c.Turns) {
		start = len(c.Turns)
	}

	var b strings.Builder
	if prev := strings.TrimSpace(c.CompactedSummary); prev != "" && start > 0 {
		b.WriteString(capCompactExcerpt(prev, maxLocalCompactBytes/2))
	}

	type entry struct {
		q string
		a string
	}
	var items []entry
	for i := start; i < len(c.Turns); i++ {
		t := c.Turns[i]
		if t.Reply.Phase != Done || strings.TrimSpace(t.Reply.Result) == "" {
			continue
		}
		q := collapseLineExcerpt(t.Request.Instruction, 200)
		a := collapseLineExcerpt(t.Reply.Result, 360)
		items = append(items, entry{q: q, a: a})
	}

	if len(items) == 0 {
		out := strings.TrimSpace(b.String())
		if out == "" {
			return "Compacted conversation."
		}
		return capUTF8Bytes(out, maxCompactedSummaryBytes)
	}

	budget := maxLocalCompactBytes - b.Len() - 128
	if budget < 1024 {
		budget = 1024
	}
	var kept []string
	used := 0
	for i := len(items) - 1; i >= 0; i-- {
		line := fmt.Sprintf("- **User**: %s\n  **Assistant**: %s", items[i].q, items[i].a)
		if used+len(line)+1 > budget && len(kept) > 0 {
			break
		}
		kept = append(kept, line)
		used += len(line) + 1
	}
	slices.Reverse(kept)
	omitted := len(items) - len(kept)

	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "_(%d earlier turns condensed)_\n", omitted)
	}
	b.WriteString(strings.Join(kept, "\n"))
	return capUTF8Bytes(strings.TrimSpace(b.String()), maxCompactedSummaryBytes)
}

func capCompactExcerpt(s string, maxBytes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", ""))
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 4 {
		return capUTF8Bytes(s, maxBytes)
	}
	return strings.TrimSpace(capUTF8Bytes(s, maxBytes-3)) + "…"
}

func collapseLineExcerpt(s string, maxBytes int) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")), " ")
	return capCompactExcerpt(s, maxBytes)
}
