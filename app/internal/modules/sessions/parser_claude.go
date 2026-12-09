package sessions

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
)

const (
	claudeAgentID        = "claude"
	claudeAgentName      = "Claude Code"
	claudeTailWindowSize = 64 * 1024
)

// scanClaude 扫描目标环境 ~/.claude/projects 下全部 Claude Code 会话
func scanClaude(env envscan.Environment) []SessionMeta {
	return scanClaudeCached(env, nil)
}

func scanClaudeCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	root := env.JoinHome(".claude", "projects")
	if root == "" {
		return nil
	}
	if _, err := os.Stat(root); err != nil {
		return nil
	}

	type claudeCand struct {
		path    string
		size    int64
		mtimeMs int64
	}
	var (
		results []SessionMeta
		misses  []claudeCand
	)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".jsonl") {
			return nil
		}
		if isClaudeIgnoredFile(d.Name()) {
			return nil
		}
		var size, mtimeMs int64
		if info, ierr := d.Info(); ierr == nil {
			size = info.Size()
			mtimeMs = info.ModTime().UnixMilli()
			if cached, ok := cache.hit(env, path, size, mtimeMs); ok {
				results = append(results, cached)
				return nil
			}
		}
		misses = append(misses, claudeCand{path: path, size: size, mtimeMs: mtimeMs})
		return nil
	})
	if len(misses) == 0 {
		return results
	}

	workers := 8
	if len(misses) < workers {
		workers = len(misses)
	}
	jobs := make(chan claudeCand, len(misses))
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for cand := range jobs {
				if meta, ok := parseClaudeMetaWithStat(env, cand.path, cand.size, cand.mtimeMs); ok {
					mu.Lock()
					results = append(results, meta)
					mu.Unlock()
				}
			}
		}()
	}
	for _, cand := range misses {
		jobs <- cand
	}
	close(jobs)
	wg.Wait()
	return results
}

func isClaudeIgnoredFile(name string) bool {
	return strings.HasPrefix(name, "agent-") || name == "journal.jsonl"
}

func parseClaudeMeta(env envscan.Environment, path string) (SessionMeta, bool) {
	return parseClaudeMetaWithStat(env, path, 0, 0)
}

func parseClaudeMetaWithStat(env envscan.Environment, path string, size, mtimeMs int64) (SessionMeta, bool) {
	head, tail, err := readHeadTailLines(path, 30, 50)
	if err != nil {
		return SessionMeta{}, false
	}

	var (
		sessionID    string
		projectDir   string
		model        string
		createdAt    int64
		lastActiveAt int64
		firstPrompt  string
		customTitle  string
		lastPrompt   string
		relocatedCwd string
		summary      string
		lastMsg      string
		lastRole     string
		endStatus    string
		decidedEnd   bool
	)

	for _, line := range head {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if sessionID == "" {
			sessionID = asString(rec["sessionId"])
		}
		if projectDir == "" {
			projectDir = asString(rec["cwd"])
		}
		if createdAt == 0 {
			createdAt = parseTimestampMs(rec["timestamp"])
		}
		if asBool(rec["isSidechain"]) || asBool(rec["isMeta"]) {
			continue
		}
		if msg := asMap(rec["message"]); msg != nil {
			if model == "" {
				if m := asString(msg["model"]); m != "" && m != "<synthetic>" {
					model = m
				}
			}
			if firstPrompt == "" && isClaudeUserRecord(rec, msg) {
				text := strings.TrimSpace(stripClaudeSystemReminders(extractAnyText(msg["content"])))
				if isClaudeTitleCandidate(text) {
					firstPrompt = text
				}
			}
		}
	}

	// 复用 readHeadTailLines 已读取的尾部行提取 relocated / custom-title / last-prompt / 最后一句与结束状态
	for i := len(tail) - 1; i >= 0; i-- {
		line := strings.TrimSpace(tail[i])
		if line == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if lastActiveAt == 0 {
			lastActiveAt = parseTimestampMs(rec["timestamp"])
		}
		recType := asString(rec["type"])
		switch recType {
		case "relocated":
			if relocatedCwd == "" {
				relocatedCwd = strings.TrimSpace(asString(rec["relocatedCwd"]))
			}
			continue
		case "custom-title":
			if customTitle == "" {
				customTitle = strings.TrimSpace(asString(rec["customTitle"]))
			}
			continue
		case "last-prompt":
			if lastPrompt == "" {
				lastPrompt = strings.TrimSpace(firstNonEmpty(asString(rec["lastPrompt"]), asString(rec["prompt"])))
			}
			continue
		case "file-history-snapshot", "progress", "queue-operation", "pr-link":
			continue
		case "system":
			if !asBool(rec["isSidechain"]) && asString(rec["subtype"]) == "stop_hook_summary" {
				if errs := asSlice(rec["hookErrors"]); len(errs) > 0 {
					var parts []string
					for _, item := range errs {
						if s := strings.TrimSpace(asString(item)); s != "" {
							parts = append(parts, s)
						}
					}
					if len(parts) > 0 {
						if !decidedEnd {
							endStatus = SessionStatusError
							decidedEnd = true
						}
						if lastMsg == "" {
							lastMsg = strings.Join(parts, " ")
							lastRole = "system"
						}
					}
				}
			}
			continue
		}
		if asBool(rec["isSidechain"]) || asBool(rec["isMeta"]) || asBool(rec["isCompactSummary"]) {
			continue
		}
		if msg := asMap(rec["message"]); msg != nil {
			if model == "" {
				if m := asString(msg["model"]); m != "" && m != "<synthetic>" {
					model = m
				}
			}
			role := firstNonEmpty(asString(msg["role"]), recType)
			if role == "assistant" {
				text := strings.TrimSpace(extractAnyText(msg["content"]))
				stopReason := asString(msg["stop_reason"])
				toolLabel := extractClaudeLastToolLabel(msg["content"])
				if !decidedEnd {
					if st := normalizeEndStatus(stopReason); st != SessionStatusUnknown {
						endStatus = st
						decidedEnd = true
					} else if text != "" {
						endStatus = SessionStatusCompleted
						decidedEnd = true
					} else if toolLabel != "" {
						endStatus = SessionStatusToolPending
						decidedEnd = true
					}
				}
				if lastMsg == "" {
					if text != "" {
						lastMsg = text
						lastRole = "assistant"
					} else if toolLabel != "" {
						lastMsg = toolLabel
						lastRole = "tool"
					}
				}
				if summary == "" && isClaudeTitleCandidate(text) {
					summary = text
				}
			} else if role == "user" {
				toolUseRes := asMap(rec["toolUseResult"])
				text := strings.TrimSpace(stripClaudeSystemReminders(extractAnyText(msg["content"])))
				hasToolRes, toolErr, toolOut := inspectClaudeToolResults(msg["content"], toolUseRes)
				interrupted := (toolUseRes != nil && asBool(toolUseRes["interrupted"])) || strings.HasPrefix(text, "[Request interrupted by user")
				if interrupted {
					if !decidedEnd {
						endStatus = SessionStatusInterrupted
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = firstNonEmpty(text, toolOut, "[Request interrupted by user]")
						lastRole = "system"
					}
				} else if text != "" && isClaudeTitleCandidate(text) {
					if !decidedEnd {
						endStatus = SessionStatusWaitingReply
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = text
						lastRole = "user"
					}
					if summary == "" {
						summary = text
					}
				} else if hasToolRes {
					if !decidedEnd {
						if toolErr {
							endStatus = SessionStatusError
						} else {
							endStatus = SessionStatusToolPending
						}
						decidedEnd = true
					}
					if lastMsg == "" && toolOut != "" {
						lastMsg = toolOut
						lastRole = "tool"
					}
				}
			}
		}
	}

	if relocatedCwd != "" {
		projectDir = relocatedCwd
	}
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if sessionID == "" {
		return SessionMeta{}, false
	}

	meta := initSessionMeta(env, claudeAgentID, claudeAgentName, sessionID, "claude-jsonl")
	meta.ProjectDir = projectDir
	meta.Model = model
	meta.CreatedAt = createdAt
	meta.LastActiveAt = lastActiveAt
	meta.Title = firstNonEmpty(customTitle, firstPrompt, lastPrompt)
	meta.Summary = firstNonEmpty(summary, lastPrompt, firstPrompt)
	meta.FirstMessage = firstPrompt
	meta.LastMessage = firstNonEmpty(lastMsg, lastPrompt, summary)
	if meta.LastMessage != "" && lastRole == "" {
		if lastPrompt != "" && meta.LastMessage == lastPrompt {
			lastRole = "user"
		}
	}
	meta.LastMessageRole = lastRole
	meta.EndStatus = endStatus
	meta.ResumeCommand = "claude --resume " + QuoteShellArg(env, sessionID)
	if size > 0 || mtimeMs > 0 {
		fillFileMetaKnownStat(&meta, path, size, mtimeMs)
	} else {
		fillFileMeta(&meta, path)
	}
	return meta, true
}

func extractClaudeLastToolLabel(content any) string {
	items, ok := content.([]any)
	if !ok {
		return ""
	}
	for i := len(items) - 1; i >= 0; i-- {
		m := asMap(items[i])
		if m == nil {
			continue
		}
		typ := asString(m["type"])
		if typ == "tool_use" || typ == "server_tool_use" {
			name := firstNonEmpty(asString(m["name"]), "Tool")
			if inMap := asMap(m["input"]); inMap != nil {
				if detail := firstNonEmpty(extractCommandString(inMap), strFromMap(inMap, "file_path", "path", "pattern", "query", "description")); detail != "" {
					return "[" + name + "] " + oneLineSummary(detail, 100)
				}
			}
			return "[" + name + "]"
		}
	}
	return ""
}

func inspectClaudeToolResults(content any, singleResultMeta map[string]any) (hasResult, isErr bool, outPreview string) {
	items, ok := content.([]any)
	if !ok {
		return false, false, ""
	}
	for i := len(items) - 1; i >= 0; i-- {
		m := asMap(items[i])
		if m == nil || asString(m["type"]) != "tool_result" {
			continue
		}
		hasResult = true
		if asBool(m["is_error"]) || (singleResultMeta != nil && asBool(singleResultMeta["interrupted"])) {
			isErr = true
		}
		if outPreview == "" {
			outPreview = strings.TrimSpace(stripClaudeSystemReminders(extractAnyText(m["content"])))
		}
	}
	return hasResult, isErr, outPreview
}

func isClaudeUserRecord(rec, msg map[string]any) bool {
	return asString(rec["type"]) == "user" || asString(msg["role"]) == "user"
}

func isClaudeTitleCandidate(text string) bool {
	if text == "" {
		return false
	}
	if strings.HasPrefix(text, "<command-name>") || isClaudeInjectedText(text) {
		return false
	}
	return true
}

func isClaudeInjectedText(text string) bool {
	trimmed := strings.TrimSpace(text)
	prefixes := []string{
		"<local-command-caveat>",
		"<command-message>",
		"<local-command-stdout>",
		"<system-reminder>",
		"<task-notification>",
		"This session is being continued from a previous conversation",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(trimmed, p) {
			return true
		}
	}
	return false
}

func stripClaudeSystemReminders(text string) string {
	const openTag = "<system-reminder>"
	const closeTag = "</system-reminder>"
	if !strings.Contains(text, openTag) {
		return text
	}
	var out strings.Builder
	rest := text
	for {
		start := strings.Index(rest, openTag)
		if start < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:start])
		afterOpen := rest[start+len(openTag):]
		end := strings.Index(afterOpen, closeTag)
		if end < 0 {
			break
		}
		rest = afterOpen[end+len(closeTag):]
	}
	return strings.TrimSpace(out.String())
}

func extractClaudeSlashCommand(text string) string {
	const openTag = "<command-name>"
	const closeTag = "</command-name>"
	start := strings.Index(text, openTag)
	if start < 0 {
		return ""
	}
	rest := text[start+len(openTag):]
	end := strings.Index(rest, closeTag)
	if end < 0 {
		return ""
	}
	cmd := strings.TrimSpace(rest[:end])
	if cmd == "" {
		return ""
	}
	if argsStart := strings.Index(text, "<command-args>"); argsStart >= 0 {
		argsRest := text[argsStart+len("<command-args>"):]
		if argsEnd := strings.Index(argsRest, "</command-args>"); argsEnd >= 0 {
			if args := strings.TrimSpace(argsRest[:argsEnd]); args != "" {
				return cmd + " " + args
			}
		}
	}
	return cmd
}

type claudeDraft struct {
	msg   SessionMessage
	apiID string
}

type claudeCallSlot struct {
	draftIdx int
	blockIdx int
	ts       int64
	name     string
}

// loadClaude 完整解析 Claude Code 会话记录与结构化块
func loadClaude(meta SessionMeta) (SessionDetail, error) {
	f, err := os.Open(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}
	defer f.Close()
	return loadClaudeReader(meta, f)
}

func loadClaudeReader(meta SessionMeta, source io.Reader) (SessionDetail, error) {
	var (
		drafts []claudeDraft
		calls  = make(map[string]claudeCallSlot)
		prURLs = make(map[string]bool)
	)

	err := readJSONLReader(source, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		if asBool(rec["isSidechain"]) || asBool(rec["isMeta"]) {
			return nil
		}

		ts := parseTimestampMs(rec["timestamp"])
		recType := asString(rec["type"])
		uuid := asString(rec["uuid"])

		switch recType {
		case "system":
			subtype := asString(rec["subtype"])
			switch subtype {
			case "compact_boundary":
				text := firstNonEmpty(asString(rec["content"]), "Conversation compacted")
				drafts = append(drafts, claudeDraft{
					msg: SessionMessage{
						Role:      "system",
						Timestamp: ts,
						Blocks:    []SessionBlock{{Type: BlockEvent, Text: text}},
					},
				})
			case "stop_hook_summary":
				if errs := asSlice(rec["hookErrors"]); len(errs) > 0 {
					var parts []string
					for _, item := range errs {
						if s := strings.TrimSpace(asString(item)); s != "" {
							parts = append(parts, s)
						}
					}
					if len(parts) > 0 {
						drafts = append(drafts, claudeDraft{
							msg: SessionMessage{
								Role:      "system",
								Timestamp: ts,
								Blocks:    []SessionBlock{{Type: BlockEvent, Status: "error", Text: strings.Join(parts, "\n")}},
							},
						})
					}
				}
			case "local_command":
				if content := strings.TrimSpace(asString(rec["content"])); content != "" {
					if cmd := extractClaudeSlashCommand(content); cmd != "" {
						drafts = append(drafts, claudeDraft{
							msg: SessionMessage{
								ID:        uuid,
								Role:      "user",
								Timestamp: ts,
								Blocks:    []SessionBlock{{Type: BlockEvent, Text: cmd}},
							},
						})
					}
				}
			}
		case "pr-link":
			url := strings.TrimSpace(asString(rec["prUrl"]))
			if url != "" && !prURLs[url] {
				prURLs[url] = true
				label := "PR"
				if num := asString(rec["prNumber"]); num != "" {
					label = "PR #" + num
				} else if n := asInt64(rec["prNumber"]); n > 0 {
					label = "PR #" + strconv.FormatInt(n, 10)
				}
				drafts = append(drafts, claudeDraft{
					msg: SessionMessage{
						Role:      "system",
						Timestamp: ts,
						Blocks:    []SessionBlock{{Type: BlockEvent, Text: label + ": " + url}},
					},
				})
			}
		case "user", "assistant", "":
			msgObj := asMap(rec["message"])
			if msgObj == nil {
				return nil
			}
			role := firstNonEmpty(asString(msgObj["role"]), recType)
			if asBool(rec["isCompactSummary"]) {
				summaryText := strings.TrimSpace(extractAnyText(msgObj["content"]))
				if summaryText != "" {
					block := SessionBlock{Type: BlockEvent, Text: truncateRunes(summaryText, 400)}
					if len(drafts) > 0 && len(drafts[len(drafts)-1].msg.Blocks) == 1 && drafts[len(drafts)-1].msg.Blocks[0].Type == BlockEvent {
						drafts[len(drafts)-1].msg.Blocks[0] = block
					} else {
						drafts = append(drafts, claudeDraft{
							msg: SessionMessage{Role: "system", Timestamp: ts, Blocks: []SessionBlock{block}},
						})
					}
				}
				return nil
			}
			if role == "user" {
				draft := parseClaudeUserDraft(msgObj, asMap(rec["toolUseResult"]), uuid, ts, drafts, calls)
				if len(draft.msg.Blocks) > 0 {
					drafts = append(drafts, draft)
				}
			} else if role == "assistant" {
				parseClaudeAssistantDraft(msgObj, uuid, ts, asInt64(rec["thinkingDurationMs"]), &drafts, calls)
			}
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}

	messages := make([]SessionMessage, 0, len(drafts))
	for _, d := range drafts {
		messages = append(messages, d.msg)
	}
	detail := finalizeSessionDetail(meta, messages)
	for _, msg := range messages {
		if msg.Meta == nil {
			continue
		}
		u := msg.Meta
		detail.UsageRecords = append(detail.UsageRecords, model.ResponseUsage{
			ResponseID: u.ResponseID, Timestamp: msg.Timestamp, Model: u.Model,
			InputTokens:  u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens,
			OutputTokens: u.OutputTokens, CacheReadTokens: u.CacheReadTokens,
			CacheWriteTokens: u.CacheWriteTokens, ReasoningTokens: u.ReasoningTokens,
		})
	}
	return detail, nil
}

func parseClaudeAssistantDraft(
	msgObj map[string]any,
	uuid string,
	ts int64,
	thinkingMs int64,
	drafts *[]claudeDraft,
	calls map[string]claudeCallSlot,
) {
	var blocks []SessionBlock
	type pendingCall struct {
		blockIdx int
		id       string
		name     string
	}
	var newCalls []pendingCall

	switch content := msgObj["content"].(type) {
	case string:
		if strings.TrimSpace(content) != "" {
			blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
		}
	case []any:
		for _, rawItem := range content {
			item := asMap(rawItem)
			if item == nil {
				continue
			}
			switch asString(item["type"]) {
			case "text":
				if text := asString(item["text"]); strings.TrimSpace(text) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
				}
			case "thinking", "redacted_thinking":
				text := asString(item["thinking"])
				sig := asString(item["signature"])
				redacted := asString(item["type"]) == "redacted_thinking" || (strings.TrimSpace(text) == "" && sig != "")
				if strings.TrimSpace(text) == "" && !redacted {
					continue
				}
				blocks = append(blocks, SessionBlock{
					Type:       BlockThinking,
					Text:       text,
					Redacted:   redacted,
					DurationMs: thinkingMs,
				})
			case "tool_use", "server_tool_use":
				callID := asString(item["id"])
				rawName := firstNonEmpty(asString(item["name"]), "unknown")
				block := buildToolCallBlock(claudeAgentID, callID, rawName, "", item["input"])
				if callID != "" {
					newCalls = append(newCalls, pendingCall{
						blockIdx: len(blocks),
						id:       callID,
						name:     rawName,
					})
				}
				blocks = append(blocks, block)
			}
		}
	}

	msgMeta := extractClaudeMessageMeta(msgObj)
	if len(blocks) == 0 && (msgMeta == nil || normalizeEndStatus(msgMeta.StopReason) == SessionStatusUnknown) {
		return
	}

	apiID := asString(msgObj["id"])

	var draftIdx, baseBlockIdx int
	if n := len(*drafts); n > 0 && apiID != "" && (*drafts)[n-1].msg.Role == "assistant" && (*drafts)[n-1].apiID == apiID {
		draftIdx = n - 1
		baseBlockIdx = len((*drafts)[draftIdx].msg.Blocks)
		(*drafts)[draftIdx].msg.Blocks = append((*drafts)[draftIdx].msg.Blocks, blocks...)
		(*drafts)[draftIdx].msg.Meta = mergeMessageMeta((*drafts)[draftIdx].msg.Meta, msgMeta)
	} else {
		*drafts = append(*drafts, claudeDraft{
			msg: SessionMessage{
				ID:        uuid,
				Role:      "assistant",
				Timestamp: ts,
				Blocks:    blocks,
				Meta:      msgMeta,
			},
			apiID: apiID,
		})
		draftIdx = len(*drafts) - 1
		baseBlockIdx = 0
	}

	for _, c := range newCalls {
		calls[c.id] = claudeCallSlot{
			draftIdx: draftIdx,
			blockIdx: baseBlockIdx + c.blockIdx,
			ts:       ts,
			name:     c.name,
		}
	}
}

func parseClaudeUserDraft(
	msgObj map[string]any,
	toolUseResult map[string]any,
	uuid string,
	ts int64,
	drafts []claudeDraft,
	calls map[string]claudeCallSlot,
) claudeDraft {
	var (
		results  []SessionBlock
		texts    []string
		injected bool
	)

	switch content := msgObj["content"].(type) {
	case string:
		if strings.TrimSpace(content) != "" {
			texts = append(texts, content)
		}
	case []any:
		resultCount := 0
		for _, rawItem := range content {
			if item := asMap(rawItem); item != nil && asString(item["type"]) == "tool_result" {
				resultCount++
			}
		}
		singleResultMeta := toolUseResult
		if resultCount != 1 {
			singleResultMeta = nil
		}
		for _, rawItem := range content {
			item := asMap(rawItem)
			if item == nil {
				continue
			}
			switch asString(item["type"]) {
			case "tool_result":
				callID := asString(item["tool_use_id"])
				outText := stripClaudeSystemReminders(extractAnyText(item["content"]))
				status := "ok"
				if asBool(item["is_error"]) || (singleResultMeta != nil && asBool(singleResultMeta["interrupted"])) {
					status = "error"
				}
				var durationMs int64
				if slot, ok := calls[callID]; ok {
					if slot.name == "Bash" && slot.ts > 0 && ts >= slot.ts {
						durationMs = ts - slot.ts
					}
					backfillClaudeToolCall(drafts, slot, status, singleResultMeta)
				}
				result := buildToolResultBlock(callID, status, outText, durationMs)
				if singleResultMeta != nil && asBool(singleResultMeta["interrupted"]) {
					result.Status = "interrupted"
				}
				results = append(results, result)
			case "text":
				if t := asString(item["text"]); strings.TrimSpace(t) != "" {
					texts = append(texts, t)
				}
			}
		}
	}

	blocks := make([]SessionBlock, 0, len(results)+len(texts))
	blocks = append(blocks, results...)

	if len(texts) > 0 {
		first := strings.TrimSpace(texts[0])
		switch {
		case strings.HasPrefix(first, "[Request interrupted by user"):
			blocks = append(blocks, SessionBlock{Type: BlockEvent, Status: "interrupted", Text: first})
		case extractClaudeSlashCommand(first) != "":
			blocks = append(blocks, SessionBlock{Type: BlockEvent, Text: extractClaudeSlashCommand(first)})
		case isClaudeInjectedText(first):
			if len(results) == 0 {
				injected = true
				for _, t := range texts {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
		default:
			var kept []string
			for _, t := range texts {
				if stripped := stripClaudeSystemReminders(t); strings.TrimSpace(stripped) != "" {
					kept = append(kept, stripped)
				}
			}
			if len(kept) > 0 {
				for _, t := range kept {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			} else if len(results) == 0 {
				injected = true
				for _, t := range texts {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
		}
	}

	role := "user"
	if len(blocks) > 0 && len(blocks) == len(results) {
		role = "tool"
	}
	return claudeDraft{
		msg: SessionMessage{
			ID:        uuid,
			Role:      role,
			Timestamp: ts,
			Injected:  injected,
			Blocks:    blocks,
		},
	}
}

func backfillClaudeToolCall(drafts []claudeDraft, slot claudeCallSlot, status string, res map[string]any) {
	if slot.draftIdx < 0 || slot.draftIdx >= len(drafts) {
		return
	}
	if slot.blockIdx < 0 || slot.blockIdx >= len(drafts[slot.draftIdx].msg.Blocks) {
		return
	}
	block := &drafts[slot.draftIdx].msg.Blocks[slot.blockIdx]
	if block.ToolName != "Edit" && block.ToolName != "MultiEdit" && block.ToolName != "Write" {
		return
	}
	if status != "ok" {
		block.Diff = nil
		return
	}
	if res == nil {
		return
	}
	patches := asSlice(res["structuredPatch"])
	if len(patches) == 0 {
		return
	}
	added, removed := 0, 0
	for _, rawHunk := range patches {
		hunk := asMap(rawHunk)
		if hunk == nil {
			continue
		}
		for _, rawLine := range asSlice(hunk["lines"]) {
			line := asString(rawLine)
			if strings.HasPrefix(line, "+") {
				added++
			} else if strings.HasPrefix(line, "-") {
				removed++
			}
		}
	}
	if added == 0 && removed == 0 {
		return
	}
	filePath := firstNonEmpty(asString(res["filePath"]), block.Title)
	if block.Diff == nil {
		block.Diff = &DiffSummary{FilePath: filePath}
	}
	if filePath != "" {
		block.Diff.FilePath = filePath
	}
	block.Diff.Added = added
	block.Diff.Removed = removed
}

func extractClaudeMessageMeta(msgObj map[string]any) *MessageMeta {
	usage := asMap(msgObj["usage"])
	model := asString(msgObj["model"])
	if model == "<synthetic>" {
		model = ""
	}
	m := &MessageMeta{
		ResponseID: asString(msgObj["id"]),
		Model:      model,
		StopReason: asString(msgObj["stop_reason"]),
	}
	if usage != nil {
		m.InputTokens = asInt64(usage["input_tokens"])
		m.OutputTokens = asInt64(usage["output_tokens"])
		m.CacheReadTokens = asInt64(usage["cache_read_input_tokens"])
		m.CacheWriteTokens = asInt64(usage["cache_creation_input_tokens"])
	}
	if !isNonEmptyMessageMeta(m) {
		return nil
	}
	return m
}

func mergeMessageMeta(base, next *MessageMeta) *MessageMeta {
	if next == nil {
		return base
	}
	if base == nil {
		return next
	}
	if next.Model != "" {
		base.Model = next.Model
	}
	if next.ResponseID != "" {
		base.ResponseID = next.ResponseID
	}
	if next.InputTokens > 0 {
		base.InputTokens = next.InputTokens
	}
	if next.OutputTokens > 0 {
		base.OutputTokens = next.OutputTokens
	}
	if next.CacheReadTokens > 0 {
		base.CacheReadTokens = next.CacheReadTokens
	}
	if next.CacheWriteTokens > 0 {
		base.CacheWriteTokens = next.CacheWriteTokens
	}
	if next.ReasoningTokens > 0 {
		base.ReasoningTokens = next.ReasoningTokens
	}
	if next.CostUSD > 0 {
		base.CostUSD = next.CostUSD
	}
	if next.StopReason != "" {
		base.StopReason = next.StopReason
	}
	return base
}
