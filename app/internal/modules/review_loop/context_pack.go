package reviewloop

import (
	"path"
	"path/filepath"
	"strings"
	"time"
)

const DefaultContextPackID = "builtin_default"

// DefaultContextPack returns the built-in context pack aligned with AgentDeck's AGY Plan/Dev × Codex Read-Only Review workflow.
func DefaultContextPack() ContextPack {
	return ContextPack{
		ID:             DefaultContextPackID,
		Name:           "Default AGY × Codex Review Pack",
		ProjectPattern: "*",
		GoalPrefix: strings.TrimSpace(`
- Follow project instructions in AGENTS.md, CLAUDE.md, and DEC.md before editing code.
- Plan cleanly before large edits; when a key architectural, UX, or naming decision is ambiguous, present concise options with a (Recommended) best-practice choice instead of guessing silently.
- Prefer minimal, direct implementations without speculative abstractions, redundant defensive branches, or silent fallbacks.
- Keep changes tightly scoped to the task goal and verify edge cases and tests before reporting completion.`),
		ReferencePaths: "AGENTS.md\nCLAUDE.md\nDEC.md",
		ReviewRules: strings.TrimSpace(`
- Operate strictly READ-ONLY: inspect git diffs, files, and tests without editing repository files or creating commits.
- High signal-to-noise ratio only: report concrete defects with clear trigger paths and file:line evidence; skip style nits and speculative opinions.
- Severity rubric:
  - P0: build/compile break, crash/panic, data loss/corruption, security/injection/path-traversal flaw, race/deadlock, or broken core contract.
  - P1: functional bug, edge-case regression, resource leak, error-handling bug, or cross-OS/WSL path defect.
  - P2: focused performance or maintainability defect with clear impact.
- Every finding must include file, line_start, line_end, title, trigger_path, evidence, and concrete suggested_fix.
- Return ONLY valid JSON matching the required review output schema.`),
		Enabled:   true,
		UpdatedAt: time.Unix(0, 0).UTC(),
	}
}

// ParseReferencePaths splits a newline-, comma-, or semicolon-delimited reference path list into unique trimmed entries.
func ParseReferencePaths(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';'
	})
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// MatchContextPack selects the highest-specificity enabled ContextPack matching projectRoot.
// Non-wildcard substring/glob patterns take precedence over "*" / empty wildcard fallbacks.
func MatchContextPack(packs []ContextPack, projectRoot string) *ContextPack {
	normRoot := normalizeMatchPath(projectRoot)
	rootBase := path.Base(normRoot)

	var (
		bestSpecific *ContextPack
		bestScore    int
		wildcard     *ContextPack
	)
	for i := range packs {
		p := packs[i]
		if !p.Enabled {
			continue
		}
		pat := strings.TrimSpace(p.ProjectPattern)
		if pat == "" || pat == "*" {
			if wildcard == nil {
				cp := p
				wildcard = &cp
			}
			continue
		}
		if normRoot == "" {
			continue
		}
		score := matchPatternScore(normalizeMatchPath(pat), normRoot, rootBase)
		if score > bestScore {
			bestScore = score
			cp := p
			bestSpecific = &cp
		}
	}
	if bestSpecific != nil {
		return bestSpecific
	}
	return wildcard
}

func normalizeMatchPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	s = strings.TrimRight(s, "/")
	// Normalize case for reliable Windows/WSL matching.
	return strings.ToLower(s)
}

func matchPatternScore(normPat, normRoot, rootBase string) int {
	if normPat == "" || normRoot == "" {
		return 0
	}
	if normPat == normRoot {
		return 10000 + len(normPat)
	}
	hasGlob := strings.ContainsAny(normPat, "*?[")
	if hasGlob {
		if ok, err := path.Match(normPat, normRoot); err == nil && ok {
			return 5000 + len(normPat)
		}
		if ok, err := path.Match(normPat, rootBase); err == nil && ok {
			return 4000 + len(normPat)
		}
		if ok, err := filepath.Match(normPat, normRoot); err == nil && ok {
			return 3500 + len(normPat)
		}
		// Prefix glob like "/mnt/d/code/ssx/*" or "d:/code/*"
		trimmed := strings.TrimSuffix(normPat, "/*")
		trimmed = strings.TrimSuffix(trimmed, "*")
		if trimmed != "" && strings.HasPrefix(normRoot, trimmed) {
			return 3000 + len(trimmed)
		}
		return 0
	}
	if strings.Contains(normRoot, normPat) {
		return 2000 + len(normPat)
	}
	return 0
}
