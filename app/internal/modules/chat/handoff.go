package chatarena

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
)

var (
	jsonFilePathRe = regexp.MustCompile(`(?i)"(?:file_path|filepath|path|target_file|filename)"\s*:\s*"([^"]+)"`)
	codePathRe     = regexp.MustCompile(`(?i)([a-z]:\\[^\s"'` + "`" + `<>|]+|(?:[\w.\-]+/)+[\w.\-]+\.(?:go|ts|tsx|js|jsx|py|rs|java|kt|c|cc|cpp|h|hpp|md|json|toml|yaml|yml|sql|sh|ps1|css|html))`)
)

// BuildDeterministicHandoff extracts a structured cross-agent handoff package locally
// in milliseconds without requiring any LLM or network call.
func BuildDeterministicHandoff(detail model.SessionDetail) HandoffPackage {
	meta := detail.Meta
	pkg := HandoffPackage{
		Title:           strings.TrimSpace(meta.Title),
		SourceAgentID:   strings.TrimSpace(meta.AgentID),
		SourceAgentName: firstNonEmptyStr(meta.AgentName, meta.AgentID),
		EnvID:           strings.TrimSpace(meta.EnvID),
		EnvLabel:        firstNonEmptyStr(meta.EnvLabel, meta.EnvID),
		SessionID:       strings.TrimSpace(meta.SessionID),
		ProjectDir:      strings.TrimSpace(meta.ProjectDir),
		Model:           strings.TrimSpace(meta.Model),
		GeneratedAt:     time.Now().UTC(),
	}

	if pkg.Title == "" {
		pkg.Title = firstNonEmptyStr(meta.SessionID, "Untitled Session")
	}

	// 1. Collect turns (non-injected user/assistant), modified files, decisions, errors, and TODOs.
	var (
		firstUserGoal string
		turns         []HandoffTurn
		curTurn       *HandoffTurn
		filesSeen     = map[string]bool{}
		decisionsSeen = map[string]bool{}
		errorsSeen    = map[string]bool{}
		todosSeen     = map[string]bool{}
	)

	addFile := func(raw string) {
		clean := cleanExtractedPath(raw)
		if clean == "" || len(pkg.ModifiedFiles) >= 40 {
			return
		}
		key := strings.ToLower(strings.ReplaceAll(clean, `\`, "/"))
		if filesSeen[key] {
			return
		}
		filesSeen[key] = true
		pkg.ModifiedFiles = append(pkg.ModifiedFiles, clean)
	}

	addDecision := func(raw string) {
		s := compactSingleLine(raw, 220)
		if s == "" || len(pkg.KeyDecisions) >= 10 {
			return
		}
		key := strings.ToLower(s)
		if decisionsSeen[key] {
			return
		}
		decisionsSeen[key] = true
		pkg.KeyDecisions = append(pkg.KeyDecisions, s)
	}

	addError := func(raw string) {
		s := compactSingleLine(raw, 220)
		if s == "" || len(pkg.Errors) >= 8 {
			return
		}
		key := strings.ToLower(s)
		if errorsSeen[key] {
			return
		}
		errorsSeen[key] = true
		pkg.Errors = append(pkg.Errors, s)
	}

	addTodo := func(raw string) {
		s := compactSingleLine(raw, 200)
		if s == "" || len(pkg.TodoItems) >= 10 {
			return
		}
		key := strings.ToLower(s)
		if todosSeen[key] {
			return
		}
		todosSeen[key] = true
		pkg.TodoItems = append(pkg.TodoItems, s)
	}

	flushTurn := func() {
		if curTurn == nil {
			return
		}
		if curTurn.UserText != "" || curTurn.AssistantText != "" {
			curTurn.Index = len(turns) + 1
			turns = append(turns, *curTurn)
		}
		curTurn = nil
	}

	for _, msg := range detail.Messages {
		if msg.Injected {
			continue
		}
		msgText := extractMessageText(msg)

		// Extract structured block signals regardless of role.
		for _, blk := range msg.Blocks {
			if blk.Diff != nil && strings.TrimSpace(blk.Diff.FilePath) != "" {
				addFile(blk.Diff.FilePath)
			}
			if blk.ToolKind == model.ToolEdit || blk.ToolKind == model.ToolWrite || blk.Type == model.BlockDiff {
				extractPathsFromText(blk.Title, addFile)
				extractPathsFromText(blk.Detail, addFile)
				extractPathsFromText(blk.InputPreview, addFile)
			}
			if blk.Status == "error" {
				errTxt := firstNonEmptyStr(blk.OutputPreview, blk.Detail, blk.Title, blk.Text)
				if errTxt != "" {
					prefix := firstNonEmptyStr(blk.ToolName, blk.Title)
					if prefix != "" && !strings.HasPrefix(errTxt, prefix) {
						addError(prefix + ": " + errTxt)
					} else {
						addError(errTxt)
					}
				}
			} else if blk.Type == model.BlockToolResult && looksLikeErrorText(blk.OutputPreview) {
				addError(firstErrorLine(blk.OutputPreview))
			}
		}

		role := strings.ToLower(strings.TrimSpace(msg.Role))
		switch role {
		case "user":
			if firstUserGoal == "" && msgText != "" {
				firstUserGoal = compactMultiline(msgText, 360)
			}
			flushTurn()
			curTurn = &HandoffTurn{
				UserText:  compactMultiline(msgText, 420),
				Timestamp: msg.Timestamp,
			}
		case "assistant":
			if msgText != "" {
				extractDecisionsAndTodos(msgText, addDecision, addTodo, addError)
				if curTurn == nil {
					curTurn = &HandoffTurn{Timestamp: msg.Timestamp}
				}
				if curTurn.AssistantText == "" {
					curTurn.AssistantText = compactMultiline(msgText, 560)
				} else {
					curTurn.AssistantText = compactMultiline(curTurn.AssistantText+"\n"+msgText, 560)
				}
				if curTurn.Timestamp == 0 {
					curTurn.Timestamp = msg.Timestamp
				}
			}
		}
	}
	flushTurn()

	// Keep the most recent 3 turns.
	if len(turns) > 3 {
		pkg.RecentTurns = turns[len(turns)-3:]
	} else {
		pkg.RecentTurns = turns
	}

	// Build concise goal summary.
	var goalParts []string
	if pkg.Title != "" {
		goalParts = append(goalParts, pkg.Title)
	}
	if sum := strings.TrimSpace(meta.Summary); sum != "" && !strings.EqualFold(sum, pkg.Title) {
		goalParts = append(goalParts, compactSingleLine(sum, 240))
	}
	if firstUserGoal != "" && !strings.Contains(strings.ToLower(strings.Join(goalParts, " ")), strings.ToLower(truncateRunes(firstUserGoal, 60))) {
		goalParts = append(goalParts, firstUserGoal)
	}
	if len(goalParts) == 0 {
		pkg.GoalSummary = "Continue work from the previous agent session."
	} else {
		pkg.GoalSummary = strings.Join(goalParts, "\n\n")
	}

	pkg.Markdown = renderHandoffMarkdown(pkg)
	return pkg
}

func renderHandoffMarkdown(pkg HandoffPackage) string {
	var b strings.Builder
	b.WriteString("# Cross-Agent Session Handoff\n\n")
	b.WriteString(fmt.Sprintf("- **Title**: %s\n", pkg.Title))
	if pkg.SourceAgentName != "" {
		b.WriteString(fmt.Sprintf("- **Source Agent**: %s", pkg.SourceAgentName))
		if pkg.Model != "" {
			b.WriteString(fmt.Sprintf(" (`%s`)", pkg.Model))
		}
		b.WriteString("\n")
	}
	if pkg.EnvLabel != "" {
		b.WriteString(fmt.Sprintf("- **Environment**: %s\n", pkg.EnvLabel))
	}
	if pkg.ProjectDir != "" {
		b.WriteString(fmt.Sprintf("- **Project Directory**: `%s`\n", pkg.ProjectDir))
	}
	if pkg.SessionID != "" {
		b.WriteString(fmt.Sprintf("- **Session ID**: `%s`\n", pkg.SessionID))
	}
	b.WriteString("\n## Goal Summary\n\n")
	b.WriteString(pkg.GoalSummary)
	b.WriteString("\n")

	if len(pkg.ModifiedFiles) > 0 {
		b.WriteString("\n## Modified Files\n\n")
		for _, f := range pkg.ModifiedFiles {
			b.WriteString("- `" + f + "`\n")
		}
	}

	if len(pkg.KeyDecisions) > 0 {
		b.WriteString("\n## Key Decisions & Architecture\n\n")
		for _, d := range pkg.KeyDecisions {
			b.WriteString("- " + d + "\n")
		}
	}

	if len(pkg.Errors) > 0 {
		b.WriteString("\n## Errors & Known Risks\n\n")
		for _, e := range pkg.Errors {
			b.WriteString("- " + e + "\n")
		}
	}

	if len(pkg.RecentTurns) > 0 {
		b.WriteString("\n## Recent Context (Last Turns)\n\n")
		for _, t := range pkg.RecentTurns {
			b.WriteString(fmt.Sprintf("### Turn %d\n", t.Index))
			if t.UserText != "" {
				b.WriteString("**User:** " + t.UserText + "\n\n")
			}
			if t.AssistantText != "" {
				b.WriteString("**Assistant:** " + t.AssistantText + "\n\n")
			}
		}
	}

	if len(pkg.TodoItems) > 0 {
		b.WriteString("## Open TODOs & Next Steps\n\n")
		for _, td := range pkg.TodoItems {
			b.WriteString("- [ ] " + td + "\n")
		}
	} else {
		b.WriteString("## Open TODOs & Next Steps\n\n")
		b.WriteString("- [ ] Review modified files and verify the remaining work in the current workspace.\n")
	}

	return strings.TrimSpace(b.String()) + "\n"
}

// RefineHandoffWithGateway uses the local AgentDeck gateway to refine a deterministic
// handoff draft into a tighter, high-signal Markdown brief for the next AI Agent.
func RefineHandoffWithGateway(
	ctx context.Context,
	gatewayBaseURL, authToken, model string,
	draft HandoffPackage,
) (string, error) {
	base := strings.TrimSpace(gatewayBaseURL)
	if base == "" {
		return "", errors.New("gateway base URL is empty")
	}
	useModel := firstNonEmptyStr(model, draft.Model, "gpt-4o-mini")
	sourceMD := strings.TrimSpace(draft.Markdown)
	if sourceMD == "" {
		sourceMD = renderHandoffMarkdown(draft)
	}

	col := ArenaColumn{
		ID:         "handoff-refine",
		Label:      "Gateway Refine",
		SourceKind: SourceGateway,
		Protocol:   appcfg.ProtocolOpenAIChat,
		BaseURL:    base,
		APIKey:     strings.TrimSpace(authToken),
		Model:      useModel,
	}
	msgs := []ArenaMessage{
		{
			Role: "system",
			Content: "You are a senior staff engineer preparing a concise, accurate cross-agent session handoff document in Markdown. " +
				"Preserve every exact file path, error message, architectural decision, and open TODO without inventing facts. " +
				"Respond in the same primary language as the session content.",
		},
		{
			Role:    "user",
			Content: "Please refine and tighten the following session handoff package so another coding agent can immediately continue work:\n\n" + sourceMD,
		},
	}

	resp := RunColumnStream(ctx, col, msgs, nil)
	if resp.Error != "" {
		return "", errors.New(resp.Error)
	}
	refined := strings.TrimSpace(resp.Content)
	if refined == "" {
		return "", errors.New("gateway returned empty refined handoff")
	}
	return refined + "\n", nil
}

// BuildRuleOrSkillDraftFromSession distills a historical Agent session into either:
//   - kind == "rule": an appendable CLAUDE.md / AGENTS.md rule section;
//   - kind == "skill": a complete SKILL.md draft with valid YAML frontmatter.
func BuildRuleOrSkillDraftFromSession(detail model.SessionDetail, kind string) (filename, content string) {
	return BuildRuleOrSkillDraftFromPackage(BuildDeterministicHandoff(detail), detail.Meta.Summary, kind)
}

// BuildRuleOrSkillDraftFromPackage formats a rule or skill draft directly from a pre-built HandoffPackage,
// avoiding redundant session scanning when BuildDeterministicHandoff has already been computed.
func BuildRuleOrSkillDraftFromPackage(pkg HandoffPackage, sessionSummary, kind string) (filename, content string) {
	slug := sanitizeUnderscoreSlug(firstNonEmptyStr(pkg.Title, pkg.SessionID, "session_workflow"))

	if strings.EqualFold(strings.TrimSpace(kind), "skill") {
		filename = slug + "/SKILL.md"
		desc := compactSingleLine(firstNonEmptyStr(sessionSummary, pkg.Title, "Reusable workflow distilled from an Agent session."), 140)
		desc = strings.ReplaceAll(desc, `"`, `'`)

		var b strings.Builder
		b.WriteString("---\n")
		b.WriteString("name: " + slug + "\n")
		b.WriteString("description: \"" + desc + "\"\n")
		b.WriteString("---\n\n")
		b.WriteString("# " + pkg.Title + "\n\n")
		b.WriteString("## When to Use\n\n")
		b.WriteString("- Use when performing tasks similar to: " + compactSingleLine(pkg.GoalSummary, 220) + "\n")
		if pkg.ProjectDir != "" {
			b.WriteString("- Origin project: `" + pkg.ProjectDir + "`\n")
		}
		b.WriteString("\n## Workflow Steps\n\n")
		if len(pkg.KeyDecisions) > 0 {
			for i, d := range pkg.KeyDecisions {
				b.WriteString(fmt.Sprintf("%d. %s\n", i+1, d))
			}
		} else {
			b.WriteString("1. Inspect the relevant target files and verify current repository state.\n")
			b.WriteString("2. Apply the minimal, focused changes following project conventions.\n")
			b.WriteString("3. Run targeted verification tests before finishing.\n")
		}
		if len(pkg.ModifiedFiles) > 0 {
			b.WriteString("\n## Key Files\n\n")
			for _, f := range pkg.ModifiedFiles {
				b.WriteString("- `" + f + "`\n")
			}
		}
		if len(pkg.Errors) > 0 {
			b.WriteString("\n## Guardrails & Pitfalls\n\n")
			for _, e := range pkg.Errors {
				b.WriteString("- Avoid: " + e + "\n")
			}
		}
		b.WriteString("\n## Verification Checklist\n\n")
		if len(pkg.TodoItems) > 0 {
			for _, td := range pkg.TodoItems {
				b.WriteString("- [ ] " + td + "\n")
			}
		} else {
			b.WriteString("- [ ] Confirm all modified files compile cleanly and pass tests.\n")
		}
		return filename, strings.TrimSpace(b.String()) + "\n"
	}

	// Default: "rule" appendable section for CLAUDE.md / AGENTS.md / GEMINI.md
	switch strings.ToLower(strings.TrimSpace(pkg.SourceAgentID)) {
	case "claude":
		filename = "CLAUDE.md"
	case "gemini":
		filename = "GEMINI.md"
	default:
		filename = "AGENTS.md"
	}

	var b strings.Builder
	b.WriteString("## Rules Distilled: " + pkg.Title + "\n\n")
	if pkg.ProjectDir != "" {
		b.WriteString("- **Scope**: `" + filepath.Base(strings.TrimRight(pkg.ProjectDir, `/\`)) + "` (`" + pkg.ProjectDir + "`)\n")
	}
	b.WriteString("- **Context**: " + compactSingleLine(pkg.GoalSummary, 220) + "\n\n")

	b.WriteString("### Conventions & Architecture Decisions\n\n")
	if len(pkg.KeyDecisions) > 0 {
		for _, d := range pkg.KeyDecisions {
			b.WriteString("- " + d + "\n")
		}
	} else {
		b.WriteString("- Follow the established architecture and keep changes minimal and well-tested.\n")
	}

	if len(pkg.Errors) > 0 {
		b.WriteString("\n### Pitfalls to Avoid\n\n")
		for _, e := range pkg.Errors {
			b.WriteString("- Do not repeat: " + e + "\n")
		}
	}

	if len(pkg.ModifiedFiles) > 0 {
		b.WriteString("\n### Key Touched Paths\n\n")
		limit := len(pkg.ModifiedFiles)
		if limit > 12 {
			limit = 12
		}
		for _, f := range pkg.ModifiedFiles[:limit] {
			b.WriteString("- `" + f + "`\n")
		}
	}

	return filename, strings.TrimSpace(b.String()) + "\n"
}

func extractMessageText(msg model.SessionMessage) string {
	var parts []string
	for _, blk := range msg.Blocks {
		if blk.Type == model.BlockText && strings.TrimSpace(blk.Text) != "" {
			parts = append(parts, strings.TrimSpace(blk.Text))
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	return strings.TrimSpace(msg.PlainText)
}

func extractPathsFromText(s string, add func(string)) {
	if strings.TrimSpace(s) == "" {
		return
	}
	for _, m := range jsonFilePathRe.FindAllStringSubmatch(s, 8) {
		if len(m) >= 2 {
			add(m[1])
		}
	}
	for _, m := range codePathRe.FindAllStringSubmatch(s, 8) {
		if len(m) >= 2 {
			add(m[1])
		}
	}
}

func cleanExtractedPath(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`+"`"+`,.;:()[]`)
	if s == "" || len(s) > 260 {
		return ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return ""
	}
	return s
}

func extractDecisionsAndTodos(text string, addDecision, addTodo, addError func(string)) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	inCodeFence := false
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "```") {
			inCodeFence = !inCodeFence
			continue
		}
		if inCodeFence || line == "" {
			continue
		}
		low := strings.ToLower(line)
		// Unchecked TODO items
		if strings.HasPrefix(line, "- [ ] ") || strings.HasPrefix(line, "* [ ] ") {
			addTodo(strings.TrimSpace(line[6:]))
			continue
		}
		if strings.HasPrefix(low, "todo:") || strings.HasPrefix(low, "next:") || strings.HasPrefix(low, "next step:") ||
			strings.HasPrefix(line, "待办：") || strings.HasPrefix(line, "待办:") || strings.HasPrefix(line, "下一步：") || strings.HasPrefix(line, "下一步:") {
			addTodo(stripListPrefix(line))
			continue
		}

		// Decisions / architecture notes
		isBulletOrHeading := strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") ||
			strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### ") ||
			(len(line) > 3 && line[0] >= '1' && line[0] <= '9' && line[1] == '.' && line[2] == ' ')
		if isBulletOrHeading && hasDecisionKeyword(low, line) {
			addDecision(stripListPrefix(line))
			continue
		}

		if looksLikeErrorText(line) && (strings.HasPrefix(low, "error:") || strings.HasPrefix(low, "failed:") || strings.HasPrefix(low, "root cause")) {
			addError(stripListPrefix(line))
		}
	}
}

func hasDecisionKeyword(lower, orig string) bool {
	keywords := []string{
		"decided", "decision", "architecture", "approach", "strategy", "design",
		"switched", "implemented", "fixed", "resolved", "root cause", "created",
		"added", "refactored", "migrated", "keep ", "avoid ", "always ", "never ",
	}
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	cjkKeywords := []string{
		"决定", "架构", "方案", "采用", "改为", "实现", "修复", "根因", "新增", "重构", "约束", "约定", "避免",
	}
	for _, kw := range cjkKeywords {
		if strings.Contains(orig, kw) {
			return true
		}
	}
	return false
}

func looksLikeErrorText(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "error:") ||
		strings.Contains(low, "failed") ||
		strings.Contains(low, "panic:") ||
		strings.Contains(low, "exception") ||
		strings.Contains(low, "exit status") ||
		strings.Contains(low, "traceback") ||
		strings.Contains(s, "报错") ||
		strings.Contains(s, "失败")
}

func firstErrorLine(s string) string {
	for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if looksLikeErrorText(t) {
			return t
		}
	}
	return compactSingleLine(s, 200)
}

func stripListPrefix(s string) string {
	t := strings.TrimSpace(s)
	t = strings.TrimLeft(t, "#")
	t = strings.TrimSpace(t)
	if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
		return strings.TrimSpace(t[2:])
	}
	if len(t) > 3 && t[0] >= '1' && t[0] <= '9' && t[1] == '.' && t[2] == ' ' {
		return strings.TrimSpace(t[3:])
	}
	return t
}

func compactSingleLine(s string, maxRunes int) string {
	fields := strings.Fields(strings.ReplaceAll(s, "\r\n", "\n"))
	joined := strings.Join(fields, " ")
	return truncateRunes(joined, maxRunes)
}

func compactMultiline(s string, maxRunes int) string {
	norm := strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n")
	for strings.Contains(norm, "\n\n\n") {
		norm = strings.ReplaceAll(norm, "\n\n\n", "\n\n")
	}
	return truncateRunes(norm, maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
}

func sanitizeUnderscoreSlug(raw string) string {
	var b strings.Builder
	prevUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevUnderscore = false
		default:
			if b.Len() > 0 && !prevUnderscore {
				b.WriteByte('_')
				prevUnderscore = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "session_workflow"
	}
	return out
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
