package reviewloop

import (
	"fmt"
	"sort"
	"strings"

	"agent_deck/internal/drivers/agentrpc"
	gitops "agent_deck/internal/drivers/git"
)

const (
	// DefaultHandoffMaxBytes caps fresh-session handoff briefs at 64 KiB (~16k tokens).
	DefaultHandoffMaxBytes = 64 * 1024
	handoffResponseTailCap = 2000
)

// BuildBudgetedHandoffBrief creates a compact, slash-command-disarmed handoff brief capped at maxBytes
// so a fresh AGY session can cleanly resume work in the same worktree after a 429 compaction lockup.
func BuildBudgetedHandoffBrief(
	task Task,
	diff gitops.BaseDiffSummary,
	openFindings []Finding,
	turns []TurnEntry,
	maxBytes int,
) string {
	if maxBytes <= 0 {
		maxBytes = DefaultHandoffMaxBytes
	}

	var b strings.Builder
	b.WriteString("# Fresh Session Handoff Brief\n")
	b.WriteString("The previous AGY session hit a context/rate-limit lockup (429). Continue directly in the existing worktree without redoing completed edits.\n\n")

	// 1. Original task metadata & initial user goal.
	b.WriteString("## Task & Original Goal\n")
	if task.Title != "" {
		fmt.Fprintf(&b, "- Title: %s\n", task.Title)
	}
	if task.WorkDir() != "" {
		fmt.Fprintf(&b, "- WorkDir: %s\n", task.WorkDir())
	}
	if task.Branch != "" {
		fmt.Fprintf(&b, "- Branch: %s (base: %s)\n", task.Branch, task.BaseRef)
	}
	fmt.Fprintf(&b, "- Review Round: %d / %d (last checkpoint: %s)\n", task.CurrentRound, ClampMaxRounds(task.MaxRounds), task.LastCheckpointRef)

	if goal := findFirstUserGoal(turns); goal != "" {
		b.WriteString("\n### Original Request\n")
		b.WriteString(truncateUTF8(goal, 4000))
		b.WriteByte('\n')
	}

	// 2. Changed files in worktree.
	if len(diff.Files) > 0 || len(diff.Untracked) > 0 {
		b.WriteString("\n## Current Worktree Changes\n")
		for _, f := range diff.Files {
			fmt.Fprintf(&b, "- [%s] %s (+%d / -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
		}
		for _, u := range diff.Untracked {
			fmt.Fprintf(&b, "- [?] %s\n", u)
		}
	}

	// 3. Open findings prioritized P0 -> P1 -> P2.
	if len(openFindings) > 0 {
		sorted := make([]Finding, len(openFindings))
		copy(sorted, openFindings)
		sort.SliceStable(sorted, func(i, j int) bool {
			return severityOrder(sorted[i].Severity) < severityOrder(sorted[j].Severity)
		})
		b.WriteString("\n## Open Review Findings (Prioritized)\n")
		for _, f := range sorted {
			loc := formatLocation(f.File, f.LineStart, f.LineEnd)
			fmt.Fprintf(&b, "- [%s] %s (%s): %s\n", f.Severity, f.Code, loc, f.Title)
			if f.TriggerPath != "" {
				fmt.Fprintf(&b, "  Trigger: %s\n", truncateUTF8(f.TriggerPath, 400))
			}
			if f.SuggestedFix != "" {
				fmt.Fprintf(&b, "  Fix: %s\n", truncateUTF8(f.SuggestedFix, 600))
			}
		}
	}

	// 4. Tail 2000 chars of latest responses.
	if tail := collectLatestResponsesTail(turns, handoffResponseTailCap); tail != "" {
		b.WriteString("\n## Latest Progress Tail\n")
		b.WriteString(tail)
		b.WriteByte('\n')
	}

	b.WriteString("\n## Next Step\n")
	b.WriteString("Inspect current modified files in the worktree, resolve any remaining open findings or incomplete requirements, verify tests, and report readiness for review.\n")

	disarmed := agentrpc.DisarmQuotedSlashCommands(strings.TrimSpace(b.String()))
	if len(disarmed) <= maxBytes {
		return disarmed
	}
	const suffix = "\n...(truncated to handoff budget)"
	if maxBytes <= len(suffix) {
		return truncateUTF8(disarmed, maxBytes)
	}
	return truncateUTF8(disarmed, maxBytes-len(suffix)) + suffix
}

func findFirstUserGoal(turns []TurnEntry) string {
	for _, t := range turns {
		if t.Role == RoleUser && t.Kind == TurnKindMessage && strings.TrimSpace(t.Content) != "" {
			return strings.TrimSpace(t.Content)
		}
	}
	return ""
}

func collectLatestResponsesTail(turns []TurnEntry, maxRunes int) string {
	var snippets []string
	for i := len(turns) - 1; i >= 0 && len(snippets) < 4; i-- {
		t := turns[i]
		if (t.Role != RoleAGY && t.Role != RoleCodex) || strings.TrimSpace(t.Content) == "" {
			continue
		}
		if t.Kind != TurnKindMessage && t.Kind != TurnKindReviewSummary && t.Kind != TurnKindPlan {
			continue
		}
		snippets = append(snippets, fmt.Sprintf("[%s/%s] %s", t.Role, t.Kind, strings.TrimSpace(t.Content)))
	}
	if len(snippets) == 0 {
		return ""
	}
	// Restore chronological order.
	for i, j := 0, len(snippets)-1; i < j; i, j = i+1, j-1 {
		snippets[i], snippets[j] = snippets[j], snippets[i]
	}
	joined := strings.Join(snippets, "\n\n")
	runes := []rune(joined)
	if len(runes) <= maxRunes {
		return joined
	}
	return "..." + string(runes[len(runes)-maxRunes:])
}

func severityOrder(sev string) int {
	switch strings.ToUpper(strings.TrimSpace(sev)) {
	case SeverityP0:
		return 0
	case SeverityP1:
		return 1
	case SeverityP2:
		return 2
	default:
		return 3
	}
}
