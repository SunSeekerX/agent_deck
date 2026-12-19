package reviewloop

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"agent_deck/internal/drivers/agentrpc"
	gitops "agent_deck/internal/drivers/git"
)

const reviewOutputSchemaLiteral = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["verdict", "summary", "scope_checked", "findings", "resolved_from_prev_round"],
  "properties": {
    "verdict": {
      "type": "string",
      "enum": ["approved", "changes_requested", "disputed"]
    },
    "summary": {
      "type": "string"
    },
    "scope_checked": {
      "type": "array",
      "items": { "type": "string" }
    },
    "resolved_from_prev_round": {
      "type": "array",
      "items": { "type": "string" }
    },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "code",
          "prev_code",
          "severity",
          "category",
          "file",
          "line_start",
          "line_end",
          "title",
          "trigger_path",
          "evidence",
          "suggested_fix"
        ],
        "properties": {
          "code": { "type": "string" },
          "prev_code": { "type": "string" },
          "severity": {
            "type": "string",
            "enum": ["P0", "P1", "P2"]
          },
          "category": { "type": "string" },
          "file": { "type": "string" },
          "line_start": { "type": "integer" },
          "line_end": { "type": "integer" },
          "title": { "type": "string" },
          "trigger_path": { "type": "string" },
          "evidence": { "type": "string" },
          "suggested_fix": { "type": "string" }
        }
      }
    }
  }
}`

// ReviewOutputJSONSchema returns the strict JSON Schema passed to Codex turn/start outputSchema.
func ReviewOutputJSONSchema() json.RawMessage {
	return json.RawMessage(reviewOutputSchemaLiteral)
}

type rawReviewOutput struct {
	Verdict               string             `json:"verdict"`
	Summary               string             `json:"summary"`
	ScopeChecked          []string           `json:"scope_checked"`
	Findings              []rawReviewFinding `json:"findings"`
	ResolvedFromPrevRound []string           `json:"resolved_from_prev_round"`
}

type rawReviewFinding struct {
	Code         string `json:"code"`
	PrevCode     string `json:"prev_code"`
	Severity     string `json:"severity"`
	Category     string `json:"category"`
	File         string `json:"file"`
	LineStart    int    `json:"line_start"`
	LineEnd      int    `json:"line_end"`
	Title        string `json:"title"`
	TriggerPath  string `json:"trigger_path"`
	Evidence     string `json:"evidence"`
	SuggestedFix string `json:"suggested_fix"`
}

var (
	fencedJSONRe = regexp.MustCompile("(?s)```(?:json|JSON)?\\s*\\n(\\{.*?\\})\\s*```")
	mdFindingRe  = regexp.MustCompile(`(?i)^\s*(?:[-*+]\s+|#{1,6}\s+|\d+\.\s+)?(?:\*\*)?\[?(P[012])\]?(?:\*\*)?[:\s-]*(.+)$`)
	fileLineRe   = regexp.MustCompile(`([A-Za-z0-9_./\\-]+\.[A-Za-z0-9_]+):(\d+)(?:-(\d+))?`)
	codeTokenRe  = regexp.MustCompile(`\b(R\d+-\d+)\b`)
)

// ParseReviewOutput parses Codex's review response using three fail-closed tiers:
//  1. Strict JSON unmarshal (requiring an explicit valid verdict)
//  2. Fenced ```json``` (or embedded review JSON object) extraction with strict verdict check
//  3. Markdown fallback parsing [P0]/[P1]/[P2] findings, or explicit clean approval sentinel only
func ParseReviewOutput(raw string, roundNo int) (ReviewRound, []Finding, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ReviewRound{}, nil, fmt.Errorf("empty review output")
	}
	if roundNo <= 0 {
		roundNo = 1
	}

	// Tier 1: strict top-level JSON object (fail-closed if verdict is missing/empty/invalid).
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		var payload rawReviewOutput
		if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
			verdict, verr := parseStrictVerdict(payload.Verdict)
			if verr != nil {
				return ReviewRound{}, nil, verr
			}
			findings := convertFindings(payload.Findings, roundNo)
			return buildReviewFromPayload(payload, verdict, findings, trimmed, roundNo), findings, nil
		}
	}

	// Tier 2a: fenced ```json ... ``` block (fail-closed if valid JSON lacks a valid verdict).
	if m := fencedJSONRe.FindStringSubmatch(trimmed); len(m) >= 2 {
		extracted := strings.TrimSpace(m[1])
		var payload rawReviewOutput
		if err := json.Unmarshal([]byte(extracted), &payload); err == nil {
			verdict, verr := parseStrictVerdict(payload.Verdict)
			if verr != nil {
				return ReviewRound{}, nil, verr
			}
			findings := convertFindings(payload.Findings, roundNo)
			return buildReviewFromPayload(payload, verdict, findings, extracted, roundNo), findings, nil
		}
	}

	// Tier 2b: outermost balanced JSON object when it carries review payload keys.
	if extracted := extractOuterJSONObject(trimmed); extracted != "" {
		if payload, isReviewObj := tryParseEmbeddedReviewJSON(extracted); isReviewObj {
			verdict, verr := parseStrictVerdict(payload.Verdict)
			if verr != nil {
				return ReviewRound{}, nil, verr
			}
			findings := convertFindings(payload.Findings, roundNo)
			return buildReviewFromPayload(payload, verdict, findings, extracted, roundNo), findings, nil
		}
	}

	// Tier 3: fail-closed markdown fallback.
	return parseMarkdownReviewFallback(trimmed, roundNo)
}

func extractOuterJSONObject(raw string) string {
	start := strings.IndexByte(raw, '{')
	end := strings.LastIndexByte(raw, '}')
	if start >= 0 && end > start {
		return strings.TrimSpace(raw[start : end+1])
	}
	return ""
}

func tryParseEmbeddedReviewJSON(s string) (rawReviewOutput, bool) {
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return rawReviewOutput{}, false
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &keys); err != nil {
		return rawReviewOutput{}, false
	}
	hasReviewKey := false
	for _, k := range []string{"verdict", "summary", "findings", "scope_checked", "resolved_from_prev_round"} {
		if _, ok := keys[k]; ok {
			hasReviewKey = true
			break
		}
	}
	if !hasReviewKey {
		return rawReviewOutput{}, false
	}
	var payload rawReviewOutput
	if err := json.Unmarshal([]byte(s), &payload); err != nil {
		return rawReviewOutput{}, false
	}
	return payload, true
}

func parseStrictVerdict(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case VerdictApproved, VerdictChangesRequested, VerdictDisputed:
		return v, nil
	default:
		return "", fmt.Errorf("invalid or missing review verdict %q (expected %q, %q, or %q)",
			strings.TrimSpace(raw), VerdictApproved, VerdictChangesRequested, VerdictDisputed)
	}
}

func hasExplicitApprovalSentinel(raw string) bool {
	low := strings.ToLower(raw)
	if strings.Contains(low, "final_review_status: no_remaining_findings") ||
		strings.Contains(low, "final_review_status:no_remaining_findings") {
		return true
	}
	return strings.Contains(raw, "未发现阻塞缺陷") ||
		strings.Contains(raw, "无剩余阻塞缺陷")
}

func normalizeSeverity(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case SeverityP0, "CRITICAL", "BLOCKER":
		return SeverityP0
	case SeverityP1, "HIGH", "MAJOR":
		return SeverityP1
	case SeverityP2, "MEDIUM", "LOW", "MINOR":
		return SeverityP2
	default:
		return SeverityP1
	}
}

func buildReviewFromPayload(payload rawReviewOutput, verdict string, findings []Finding, rawJSON string, roundNo int) ReviewRound {
	summary := strings.TrimSpace(payload.Summary)
	if summary == "" {
		if verdict == VerdictApproved {
			summary = "No blocking issues found."
		} else {
			summary = fmt.Sprintf("Reported %d finding(s).", len(findings))
		}
	}
	return ReviewRound{
		ID:           newID("rnd"),
		RoundNo:      roundNo,
		Verdict:      verdict,
		Summary:      summary,
		ScopeFiles:   cleanStringSlice(payload.ScopeChecked),
		ResolvedPrev: cleanStringSlice(payload.ResolvedFromPrevRound),
		RawJSON:      rawJSON,
	}
}

func convertFindings(items []rawReviewFinding, roundNo int) []Finding {
	if len(items) == 0 {
		return nil
	}
	out := make([]Finding, 0, len(items))
	for i, it := range items {
		code := strings.TrimSpace(it.Code)
		if code == "" {
			code = fmt.Sprintf("R%d-%d", roundNo, i+1)
		}
		lineStart := it.LineStart
		lineEnd := it.LineEnd
		if lineStart < 0 {
			lineStart = 0
		}
		if lineEnd < lineStart {
			lineEnd = lineStart
		}
		out = append(out, Finding{
			ID:           newID("fnd"),
			RoundNo:      roundNo,
			Code:         code,
			PrevCode:     strings.TrimSpace(it.PrevCode),
			Severity:     normalizeSeverity(it.Severity),
			Category:     strings.TrimSpace(it.Category),
			File:         strings.TrimSpace(it.File),
			LineStart:    lineStart,
			LineEnd:      lineEnd,
			Title:        strings.TrimSpace(it.Title),
			TriggerPath:  strings.TrimSpace(it.TriggerPath),
			Evidence:     strings.TrimSpace(it.Evidence),
			SuggestedFix: strings.TrimSpace(it.SuggestedFix),
			Disposition:  DispositionPending,
		})
	}
	return out
}

func parseMarkdownReviewFallback(raw string, roundNo int) (ReviewRound, []Finding, error) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var (
		findings     []Finding
		summaryLines []string
		cur          *Finding
	)
	flush := func() {
		if cur == nil {
			return
		}
		cur.Title = strings.TrimSpace(cur.Title)
		cur.Evidence = strings.TrimSpace(cur.Evidence)
		cur.TriggerPath = strings.TrimSpace(cur.TriggerPath)
		cur.SuggestedFix = strings.TrimSpace(cur.SuggestedFix)
		findings = append(findings, *cur)
		cur = nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if m := mdFindingRe.FindStringSubmatch(trimmed); len(m) == 3 {
			flush()
			sev := normalizeSeverity(m[1])
			rest := strings.TrimSpace(m[2])
			code := fmt.Sprintf("R%d-%d", roundNo, len(findings)+1)
			if cm := codeTokenRe.FindStringSubmatch(rest); len(cm) == 2 {
				code = cm[1]
			}
			var file string
			var lineStart, lineEnd int
			if fm := fileLineRe.FindStringSubmatch(rest); len(fm) >= 3 {
				file = fm[1]
				lineStart, _ = strconv.Atoi(fm[2])
				if len(fm) >= 4 && fm[3] != "" {
					lineEnd, _ = strconv.Atoi(fm[3])
				} else {
					lineEnd = lineStart
				}
			}
			cur = &Finding{
				ID:          newID("fnd"),
				RoundNo:     roundNo,
				Code:        code,
				Severity:    sev,
				File:        file,
				LineStart:   lineStart,
				LineEnd:     lineEnd,
				Title:       rest,
				Disposition: DispositionPending,
			}
			continue
		}
		if cur != nil {
			low := strings.ToLower(trimmed)
			switch {
			case strings.HasPrefix(low, "trigger"):
				_, val, _ := strings.Cut(trimmed, ":")
				cur.TriggerPath = strings.TrimSpace(val)
			case strings.HasPrefix(low, "evidence"):
				_, val, _ := strings.Cut(trimmed, ":")
				cur.Evidence = strings.TrimSpace(val)
			case strings.HasPrefix(low, "fix") || strings.HasPrefix(low, "suggested"):
				_, val, _ := strings.Cut(trimmed, ":")
				cur.SuggestedFix = strings.TrimSpace(val)
			default:
				if cur.File == "" {
					if fm := fileLineRe.FindStringSubmatch(trimmed); len(fm) >= 3 {
						cur.File = fm[1]
						cur.LineStart, _ = strconv.Atoi(fm[2])
						if len(fm) >= 4 && fm[3] != "" {
							cur.LineEnd, _ = strconv.Atoi(fm[3])
						} else {
							cur.LineEnd = cur.LineStart
						}
					}
				}
				if cur.Evidence == "" {
					cur.Evidence = trimmed
				} else {
					cur.Evidence += "\n" + trimmed
				}
			}
			continue
		}
		summaryLines = append(summaryLines, trimmed)
	}
	flush()

	var verdict string
	if len(findings) > 0 {
		verdict = VerdictChangesRequested
	} else if hasExplicitApprovalSentinel(raw) {
		verdict = VerdictApproved
	} else {
		return ReviewRound{}, nil, fmt.Errorf("review output lacked valid JSON verdict, structured [P0]/[P1]/[P2] findings, or explicit clean approval sentinel")
	}

	summary := strings.TrimSpace(strings.Join(summaryLines, "\n"))
	if summary == "" {
		if len(findings) > 0 {
			summary = fmt.Sprintf("Parsed %d finding(s) from markdown review output.", len(findings))
		} else {
			summary = raw
		}
	}
	if len(summary) > 1200 {
		summary = truncateUTF8(summary, 1200)
	}

	round := ReviewRound{
		ID:      newID("rnd"),
		RoundNo: roundNo,
		Verdict: verdict,
		Summary: summary,
		RawJSON: raw,
	}
	return round, findings, nil
}

func cleanStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// BuildDevPrompt constructs the prompt sent to AGY (Plan/Dev).
// On the first turn, injects ContextPack workflow prefix, reference paths, and task metadata.
func BuildDevPrompt(task Task, pack *ContextPack, userPrompt string, isFirstTurn bool) string {
	cleanPrompt := strings.TrimSpace(userPrompt)
	if !isFirstTurn {
		return cleanPrompt
	}
	var b strings.Builder
	b.WriteString("# Task Context\n")
	if task.Title != "" {
		fmt.Fprintf(&b, "- Title: %s\n", task.Title)
	}
	if task.WorkDir() != "" {
		fmt.Fprintf(&b, "- WorkDir: %s\n", task.WorkDir())
	}
	if task.Branch != "" {
		fmt.Fprintf(&b, "- Branch: %s", task.Branch)
		if task.BaseRef != "" {
			fmt.Fprintf(&b, " (base: %s)", task.BaseRef)
		}
		b.WriteByte('\n')
	}
	if pack != nil {
		if refs := ParseReferencePaths(pack.ReferencePaths); len(refs) > 0 {
			fmt.Fprintf(&b, "- Reference files to check first: %s\n", strings.Join(refs, ", "))
		}
		if prefix := strings.TrimSpace(pack.GoalPrefix); prefix != "" {
			b.WriteString("\n# Engineering Guidelines\n")
			b.WriteString(prefix)
			b.WriteByte('\n')
		}
	}
	b.WriteString("\n# User Goal\n")
	b.WriteString(cleanPrompt)
	return strings.TrimSpace(b.String())
}

// BuildCodexReviewPrompt constructs the strict read-only review prompt for Codex app-server.
// On Round 2+, enforces anti-pollution re-verification of previous open findings.
func BuildCodexReviewPrompt(task Task, roundNo int, diff gitops.BaseDiffSummary, prevOpen []Finding, pack *ContextPack) string {
	if roundNo <= 0 {
		roundNo = 1
	}
	rules := DefaultContextPack().ReviewRules
	var refs []string
	if pack != nil {
		if custom := strings.TrimSpace(pack.ReviewRules); custom != "" {
			rules = custom
		}
		refs = ParseReferencePaths(pack.ReferencePaths)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Independent Read-Only Code Review (Round %d / %d)\n", roundNo, ClampMaxRounds(task.MaxRounds))
	fmt.Fprintf(&b, "- Task: %s\n", task.Title)
	if task.Branch != "" {
		fmt.Fprintf(&b, "- Branch: %s (base: %s %s -> head: %s)\n", task.Branch, diff.BaseRef, shortSHA(diff.BaseSHA), shortSHA(diff.HeadSHA))
	} else if diff.BaseRef != "" {
		fmt.Fprintf(&b, "- Base: %s (%s -> %s)\n", diff.BaseRef, shortSHA(diff.BaseSHA), shortSHA(diff.HeadSHA))
	}
	if len(refs) > 0 {
		fmt.Fprintf(&b, "- Project reference docs: %s\n", strings.Join(refs, ", "))
	}

	b.WriteString("\n## Mandatory Review Rules (Strict Read-Only, High SNR)\n")
	b.WriteString(rules)
	b.WriteByte('\n')

	if roundNo >= 2 {
		b.WriteString("\n## Round 2+ Re-Verification & Anti-Pollution Policy\n")
		b.WriteString("- Primary objective: verify whether previous open findings were genuinely fixed without introducing regressions.\n")
		b.WriteString("- List every resolved prior finding code in `resolved_from_prev_round`.\n")
		b.WriteString("- Do NOT invent style nits, speculative refactors, or unrelated scope-creep findings on unchanged code.\n")
		b.WriteString("- If all previous P0/P1 findings are fixed and no real regressions remain, return `verdict: \"approved\"`.\n")
		if len(prevOpen) > 0 {
			b.WriteString("\n### Previous Open Findings To Re-Check\n")
			for _, f := range prevOpen {
				loc := formatLocation(f.File, f.LineStart, f.LineEnd)
				fmt.Fprintf(&b, "- [%s] %s (%s): %s\n", f.Severity, f.Code, loc, f.Title)
				if f.TriggerPath != "" {
					fmt.Fprintf(&b, "  Trigger: %s\n", f.TriggerPath)
				}
				if f.SuggestedFix != "" {
					fmt.Fprintf(&b, "  Expected fix: %s\n", f.SuggestedFix)
				}
			}
		}
	}

	b.WriteString("\n## Changed Files Summary\n")
	if len(diff.Files) == 0 && len(diff.Untracked) == 0 {
		b.WriteString("(no tracked file diffs reported; inspect working tree if needed)\n")
	} else {
		for _, f := range diff.Files {
			fmt.Fprintf(&b, "- [%s] %s (+%d / -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
		}
		for _, u := range diff.Untracked {
			fmt.Fprintf(&b, "- [?] %s (untracked)\n", u)
		}
	}

	if strings.TrimSpace(diff.Patch) != "" {
		b.WriteString("\n## Unified Diff Patch\n")
		if diff.Truncated {
			b.WriteString("(Patch truncated to fit budget; inspect specific files read-only as needed.)\n")
		}
		b.WriteString("```diff\n")
		b.WriteString(diff.Patch)
		if !strings.HasSuffix(diff.Patch, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("```\n")
	}

	b.WriteString("\n## Output Contract\n")
	b.WriteString("Respond ONLY with a single JSON object matching the provided outputSchema:\n")
	b.WriteString(`{"verdict":"approved|changes_requested|disputed","summary":"...","scope_checked":["..."],"resolved_from_prev_round":["R1-1"],"findings":[{"code":"R1-1","prev_code":"","severity":"P0|P1|P2","category":"...","file":"...","line_start":1,"line_end":1,"title":"...","trigger_path":"...","evidence":"...","suggested_fix":"..."}]}`)
	return b.String()
}

// BuildFixFeedbackPrompt constructs the targeted AGY fix prompt from selected Codex findings and human DiffNotes.
// All slash commands in quoted evidence/notes are disarmed so AGY never accidentally executes them.
func BuildFixFeedbackPrompt(task Task, selected []Finding, notes []DiffNote) string {
	var b strings.Builder
	b.WriteString("# Targeted Fix Request\n")
	if task.Title != "" {
		fmt.Fprintf(&b, "Task: %s (Round %d)\n", task.Title, task.CurrentRound)
	}
	b.WriteString("Please fix ONLY the selected review findings and human diff notes below. Keep changes minimal, verify affected tests, and briefly summarize each fix by code.\n")

	if len(selected) > 0 {
		b.WriteString("\n## Selected Codex Findings\n")
		for _, f := range selected {
			loc := formatLocation(f.File, f.LineStart, f.LineEnd)
			fmt.Fprintf(&b, "### [%s] %s — %s (%s)\n", f.Severity, f.Code, f.Title, loc)
			if f.TriggerPath != "" {
				fmt.Fprintf(&b, "- Trigger path: %s\n", f.TriggerPath)
			}
			if f.Evidence != "" {
				fmt.Fprintf(&b, "- Evidence: %s\n", f.Evidence)
			}
			if f.SuggestedFix != "" {
				fmt.Fprintf(&b, "- Suggested fix: %s\n", f.SuggestedFix)
			}
			if f.UserNote != "" {
				fmt.Fprintf(&b, "- User note: %s\n", f.UserNote)
			}
		}
	}

	if len(notes) > 0 {
		b.WriteString("\n## Human Diff Notes\n")
		for i, n := range notes {
			loc := formatLocation(n.File, n.LineStart, n.LineEnd)
			fmt.Fprintf(&b, "%d. %s: %s\n", i+1, loc, strings.TrimSpace(n.Body))
		}
	}

	return agentrpc.DisarmQuotedSlashCommands(strings.TrimSpace(b.String()))
}

func formatLocation(file string, lineStart, lineEnd int) string {
	f := strings.TrimSpace(file)
	if f == "" {
		f = "(general)"
	}
	if lineStart <= 0 {
		return f
	}
	if lineEnd > lineStart {
		return fmt.Sprintf("%s:%d-%d", f, lineStart, lineEnd)
	}
	return fmt.Sprintf("%s:%d", f, lineStart)
}

func shortSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut]
}
