package sessions

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
	codexdriver "agent_deck/internal/drivers/agents/codex"
)

const (
	codexAgentID   = "codex"
	codexAgentName = "Codex CLI"
)

var codexUUIDRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// scanCodex 扫描 ~/.codex/sessions 与 archived_sessions 下的全部 Codex CLI 会话
func scanCodex(env envscan.Environment) []SessionMeta {
	return scanCodexCached(env, nil)
}

func scanCodexCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	codexDir := env.JoinHome(".codex")
	if codexDir == "" {
		return nil
	}
	if _, err := os.Stat(codexDir); err != nil {
		return nil
	}

	roots := []string{
		filepath.Join(codexDir, "sessions"),
		filepath.Join(codexDir, "archived_sessions"),
	}

	type codexCand struct {
		path    string
		size    int64
		mtimeMs int64
	}
	var (
		results []SessionMeta
		misses  []codexCand
		seen    = make(map[string]bool)
	)
	for _, root := range roots {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.EqualFold(filepath.Ext(path), ".jsonl") {
				return nil
			}
			var size, mtimeMs int64
			if info, ierr := d.Info(); ierr == nil {
				size = info.Size()
				mtimeMs = info.ModTime().UnixMilli()
				if cached, ok := cache.hit(env, path, size, mtimeMs); ok {
					if !seen[cached.SessionID] {
						seen[cached.SessionID] = true
						results = append(results, cached)
					}
					return nil
				}
			}
			misses = append(misses, codexCand{path: path, size: size, mtimeMs: mtimeMs})
			return nil
		})
	}

	if len(misses) == 0 {
		return results
	}
	// 仅存在未命中缓存的会话文件时才惰性读取 session_index.jsonl，全部命中缓存时零额外读盘
	titles := loadCodexSessionIndexTitles(filepath.Join(codexDir, "session_index.jsonl"))

	workers := runtime.NumCPU() / 2
	if workers < 2 {
		workers = 2
	} else if workers > 4 {
		workers = 4
	}
	if len(misses) < workers {
		workers = len(misses)
	}
	jobs := make(chan codexCand, len(misses))
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for cand := range jobs {
				meta, ok := parseCodexMetaWithStat(env, cand.path, titles, cand.size, cand.mtimeMs)
				if !ok {
					continue
				}
				mu.Lock()
				if !seen[meta.SessionID] {
					seen[meta.SessionID] = true
					results = append(results, meta)
				}
				mu.Unlock()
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

func loadCodexSessionIndexTitles(indexPath string) map[string]string {
	titles := make(map[string]string)
	_ = readJSONLLines(indexPath, func(line []byte) error {
		var entry struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal(line, &entry) != nil {
			return nil
		}
		id := strings.TrimSpace(entry.ID)
		name := strings.TrimSpace(entry.ThreadName)
		if id != "" && name != "" {
			titles[id] = name
		}
		return nil
	})
	return titles
}

func parseCodexMeta(env envscan.Environment, path string, titles map[string]string) (SessionMeta, bool) {
	return parseCodexMetaWithStat(env, path, titles, 0, 0)
}

func parseCodexMetaWithStat(env envscan.Environment, path string, titles map[string]string, size, mtimeMs int64) (SessionMeta, bool) {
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
		if createdAt == 0 {
			createdAt = parseTimestampMs(rec["timestamp"])
		}
		recType := asString(rec["type"])
		payload := asMap(rec["payload"])
		switch recType {
		case "session_meta":
			if payload == nil {
				continue
			}
			if src := asMap(payload["source"]); src != nil {
				if _, isSubagent := src["subagent"]; isSubagent {
					return SessionMeta{}, false
				}
			}
			if sessionID == "" {
				sessionID = asString(payload["id"])
			}
			if projectDir == "" {
				projectDir = asString(payload["cwd"])
			}
			if createdAt == 0 {
				createdAt = parseTimestampMs(payload["timestamp"])
			}
		case "turn_context":
			if payload != nil && model == "" {
				model = asString(payload["model"])
			}
		case "response_item":
			if firstPrompt == "" && payload != nil &&
				asString(payload["type"]) == "message" &&
				asString(payload["role"]) == "user" {
				text := strings.TrimSpace(extractAnyText(payload["content"]))
				if candidate := codexdriver.SessionPromptText(text); candidate != "" {
					firstPrompt = candidate
				}
			}
		case "event_msg":
			if firstPrompt == "" && payload != nil && asString(payload["type"]) == "user_message" {
				if candidate := codexdriver.SessionPromptText(asString(payload["message"])); candidate != "" {
					firstPrompt = candidate
				}
			}
		}
	}

	for i := len(tail) - 1; i >= 0; i-- {
		var rec map[string]any
		if json.Unmarshal([]byte(tail[i]), &rec) != nil {
			continue
		}
		if lastActiveAt == 0 {
			lastActiveAt = parseTimestampMs(rec["timestamp"])
		}
		recType := asString(rec["type"])
		payload := asMap(rec["payload"])
		if payload == nil {
			continue
		}
		switch recType {
		case "turn_context":
			if model == "" {
				model = asString(payload["model"])
			}
		case "event_msg":
			switch asString(payload["type"]) {
			case "turn_aborted":
				reason := firstNonEmpty(asString(payload["reason"]), "interrupted")
				if !decidedEnd {
					endStatus = SessionStatusInterrupted
					decidedEnd = true
				}
				if lastMsg == "" {
					lastMsg = "Turn aborted: " + reason
					lastRole = "system"
				}
			case "task_complete":
				if !decidedEnd {
					endStatus = SessionStatusCompleted
					decidedEnd = true
				}
				if lastMsg == "" {
					if msg := strings.TrimSpace(asString(payload["last_agent_message"])); msg != "" {
						lastMsg = msg
						lastRole = "assistant"
					}
				}
			case "agent_message":
				if msg := strings.TrimSpace(asString(payload["message"])); msg != "" {
					if !decidedEnd {
						endStatus = SessionStatusCompleted
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = msg
						lastRole = "assistant"
					}
				}
			case "user_message":
				if msg := codexdriver.SessionPromptText(asString(payload["message"])); msg != "" {
					if !decidedEnd {
						endStatus = SessionStatusWaitingReply
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = msg
						lastRole = "user"
					}
				}
			}
		case "response_item":
			subType := asString(payload["type"])
			switch subType {
			case "message":
				role := asString(payload["role"])
				text := strings.TrimSpace(extractAnyText(payload["content"]))
				if text == "" {
					continue
				}
				if role == "user" {
					if strings.HasPrefix(text, "<turn_aborted>") {
						if !decidedEnd {
							endStatus = SessionStatusInterrupted
							decidedEnd = true
						}
						continue
					}
					if codexdriver.IsInjectedSessionPrompt(text) {
						continue
					}
					candidate := codexdriver.SessionPromptText(text)
					if candidate == "" {
						continue
					}
					if !decidedEnd {
						endStatus = SessionStatusWaitingReply
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = candidate
						lastRole = "user"
					}
					if summary == "" {
						summary = candidate
					}
				} else if role == "assistant" {
					phase := asString(payload["phase"])
					if !decidedEnd {
						if st := normalizeEndStatus(phase); st != SessionStatusUnknown {
							endStatus = st
						} else {
							endStatus = SessionStatusCompleted
						}
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = text
						lastRole = "assistant"
					}
					if summary == "" {
						summary = text
					}
				}
			case "function_call_output", "custom_tool_call_output":
				outText := strings.TrimSpace(extractAnyText(payload["output"]))
				isErr := strings.HasPrefix(outText, "apply_patch verification failed") ||
					strings.HasPrefix(outText, "patch rejected") ||
					(strings.Contains(outText, "Process exited with code ") && !strings.Contains(outText, "Process exited with code 0"))
				if !decidedEnd {
					if isErr {
						endStatus = SessionStatusError
					} else {
						endStatus = SessionStatusToolPending
					}
					decidedEnd = true
				}
				if lastMsg == "" && outText != "" {
					lastMsg = outText
					lastRole = "tool"
				}
			case "function_call", "custom_tool_call", "local_shell_call":
				if !decidedEnd {
					endStatus = SessionStatusToolPending
					decidedEnd = true
				}
				if lastMsg == "" {
					name := firstNonEmpty(asString(payload["name"]), subType)
					lastMsg = "[" + name + "]"
					lastRole = "tool"
				}
			}
		}
	}

	if sessionID == "" {
		if m := codexUUIDRe.FindString(filepath.Base(path)); m != "" {
			sessionID = m
		} else {
			sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
	}
	if sessionID == "" {
		return SessionMeta{}, false
	}

	meta := initSessionMeta(env, codexAgentID, codexAgentName, sessionID, "codex-jsonl")
	meta.ProjectDir = projectDir
	meta.Model = model
	meta.CreatedAt = createdAt
	meta.LastActiveAt = lastActiveAt
	meta.Title = firstNonEmpty(titles[sessionID], firstPrompt)
	meta.Summary = firstNonEmpty(summary, firstPrompt)
	meta.FirstMessage = firstPrompt
	meta.LastMessage = firstNonEmpty(lastMsg, summary)
	meta.LastMessageRole = lastRole
	meta.EndStatus = endStatus
	meta.ResumeCommand = "codex resume " + QuoteShellArg(env, sessionID)
	if size > 0 || mtimeMs > 0 {
		fillFileMetaKnownStat(&meta, path, size, mtimeMs)
	} else {
		fillFileMeta(&meta, path)
	}
	return meta, true
}

type codexTokenUsage struct {
	inputTokens     int64
	cachedInput     int64
	cacheWriteInput int64
	outputTokens    int64
	reasoningOutput int64
}

func (u *codexTokenUsage) add(other codexTokenUsage) {
	u.inputTokens += other.inputTokens
	u.cachedInput += other.cachedInput
	u.cacheWriteInput += other.cacheWriteInput
	u.outputTokens += other.outputTokens
	u.reasoningOutput += other.reasoningOutput
}

func parseCodexTokenUsage(m map[string]any) codexTokenUsage {
	if m == nil {
		return codexTokenUsage{}
	}
	return codexTokenUsage{
		inputTokens:     asInt64(m["input_tokens"]),
		cachedInput:     asInt64(m["cached_input_tokens"]),
		cacheWriteInput: asInt64(m["cache_write_input_tokens"]),
		outputTokens:    asInt64(m["output_tokens"]),
		reasoningOutput: asInt64(m["reasoning_output_tokens"]),
	}
}

type codexCallSlot struct {
	msgIdx   int
	blockIdx int
	name     string
}

// loadCodex 完整解析 Codex CLI rollout JSONL 的对话、推理、工具调用与用量事件
func loadCodex(meta SessionMeta) (SessionDetail, error) {
	f, err := os.Open(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}
	defer f.Close()
	return loadCodexReader(meta, f)
}

func loadCodexReader(meta SessionMeta, source io.Reader) (SessionDetail, error) {
	var (
		messages         []SessionMessage
		currentTurnID    string
		lastModel        string
		turnModels       = make(map[string]string)
		turnUsage        = make(map[string]codexTokenUsage)
		usageFromRecords bool
		responseUsage    []model.ResponseUsage
		seenResponses    = map[string]bool{}
		calls            = make(map[string]codexCallSlot)
	)

	pushMsg := func(role string, ts int64, id string, injected bool, blocks []SessionBlock) int {
		messages = append(messages, SessionMessage{
			ID:        id,
			TurnID:    currentTurnID,
			Role:      role,
			Timestamp: ts,
			Injected:  injected,
			Blocks:    blocks,
		})
		return len(messages) - 1
	}

	// 将相邻的仅含思考块的 assistant 消息合并到后续回答或工具调用中
	pushAssistant := func(ts int64, id string, blocks []SessionBlock) (int, int) {
		if n := len(messages); n > 0 {
			last := &messages[n-1]
			if last.Role == "assistant" && last.TurnID == currentTurnID && len(last.Blocks) > 0 {
				thinkingOnly := true
				for _, b := range last.Blocks {
					if b.Type != BlockThinking {
						thinkingOnly = false
						break
					}
				}
				if thinkingOnly {
					startIdx := len(last.Blocks)
					last.Blocks = append(last.Blocks, blocks...)
					if ts > 0 {
						last.Timestamp = ts
					}
					if id != "" {
						last.ID = id
					}
					return n - 1, startIdx
				}
			}
		}
		idx := pushMsg("assistant", ts, id, false, blocks)
		return idx, 0
	}

	err := readJSONLReader(source, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		ts := parseTimestampMs(rec["timestamp"])
		topType := asString(rec["type"])
		payload := asMap(rec["payload"])
		if payload == nil {
			return nil
		}

		switch topType {
		case "turn_context":
			if tid := asString(payload["turn_id"]); tid != "" {
				currentTurnID = tid
			}
			if m := asString(payload["model"]); m != "" {
				lastModel = m
				if currentTurnID != "" {
					turnModels[currentTurnID] = m
				}
			}

		case "token_usage_record":
			usageFromRecords = true
			responseID := asString(payload["response_id"])
			if rawUsage := asMap(payload["usage"]); responseID != "" && rawUsage != nil && !seenResponses[responseID] {
				seenResponses[responseID] = true
				u := parseCodexTokenUsage(rawUsage)
				responseUsage = append(responseUsage, model.ResponseUsage{
					ResponseID: responseID, Timestamp: ts, Model: firstNonEmpty(asString(payload["model"]), lastModel),
					InputTokens: u.inputTokens, OutputTokens: u.outputTokens,
					CacheReadTokens: u.cachedInput, CacheWriteTokens: u.cacheWriteInput, ReasoningTokens: u.reasoningOutput,
				})
			}
			tid := firstNonEmpty(asString(payload["turn_id"]), currentTurnID)
			if tid != "" {
				if u := asMap(payload["turn_token_usage"]); u != nil {
					turnUsage[tid] = parseCodexTokenUsage(u)
				}
			}

		case "compacted":
			text := firstNonEmpty(asString(payload["message"]), "Conversation compacted")
			pushMsg("system", ts, "", false, []SessionBlock{{Type: BlockEvent, Text: truncateRunes(text, 400)}})

		case "response_item":
			subType := asString(payload["type"])
			itemID := asString(payload["id"])
			switch subType {
			case "message":
				role := asString(payload["role"])
				text := strings.TrimSpace(extractAnyText(payload["content"]))
				if text == "" {
					return nil
				}
				switch role {
				case "user":
					if strings.HasPrefix(text, "<turn_aborted>") {
						pushMsg("system", ts, itemID, false, []SessionBlock{{Type: BlockEvent, Status: "interrupted", Text: "Turn aborted"}})
					} else if codexdriver.IsInjectedSessionPrompt(text) {
						pushMsg("user", ts, itemID, true, []SessionBlock{{Type: BlockText, Text: text}})
					} else if prompt := codexdriver.SessionPromptText(text); prompt != "" {
						pushMsg("user", ts, itemID, false, []SessionBlock{{Type: BlockText, Text: prompt}})
					} else {
						pushMsg("user", ts, itemID, true, []SessionBlock{{Type: BlockText, Text: text}})
					}
				case "assistant":
					idx, _ := pushAssistant(ts, itemID, []SessionBlock{{Type: BlockText, Text: text}})
					if phase := asString(payload["phase"]); phase != "" {
						if messages[idx].Meta == nil {
							messages[idx].Meta = &MessageMeta{}
						}
						messages[idx].Meta.StopReason = phase
					}
				default:
					pushMsg("system", ts, itemID, true, []SessionBlock{{Type: BlockText, Text: text}})
				}

			case "reasoning":
				summaryText := strings.TrimSpace(extractCodexTextItems(payload["summary"]))
				contentText := strings.TrimSpace(extractCodexTextItems(payload["content"]))
				redacted := summaryText == "" && contentText == ""
				block := SessionBlock{
					Type:     BlockThinking,
					Text:     contentText,
					Summary:  summaryText,
					Redacted: redacted,
				}
				pushAssistant(ts, itemID, []SessionBlock{block})

			case "function_call":
				name := firstNonEmpty(asString(payload["name"]), "unknown")
				namespace := asString(payload["namespace"])
				callID := firstNonEmpty(asString(payload["call_id"]), itemID)
				rawArgs := asString(payload["arguments"])
				block := buildToolCallBlock(codexAgentID, callID, name, namespace, rawArgs)
				msgIdx, blkIdx := pushAssistant(ts, itemID, []SessionBlock{block})
				if callID != "" {
					calls[callID] = codexCallSlot{msgIdx: msgIdx, blockIdx: blkIdx, name: name}
				}

			case "custom_tool_call":
				name := firstNonEmpty(asString(payload["name"]), "unknown")
				callID := firstNonEmpty(asString(payload["call_id"]), itemID)
				rawInput := asString(payload["input"])
				block := buildToolCallBlock(codexAgentID, callID, name, "", rawInput)
				if name == "apply_patch" {
					if diff := parseApplyPatchDiff(rawInput); diff != nil {
						block.Diff = diff
						if diff.FilePath != "" {
							block.Title = diff.FilePath
						}
						if diff.Removed == 0 && diff.Added > 0 && !strings.Contains(rawInput, "*** Update File:") {
							block.ToolKind = ToolWrite
						} else {
							block.ToolKind = ToolEdit
						}
					}
				}
				msgIdx, blkIdx := pushAssistant(ts, itemID, []SessionBlock{block})
				if callID != "" {
					calls[callID] = codexCallSlot{msgIdx: msgIdx, blockIdx: blkIdx, name: name}
				}

			case "function_call_output", "custom_tool_call_output":
				callID := firstNonEmpty(asString(payload["call_id"]), itemID)
				outText := extractAnyText(payload["output"])
				status := "ok"
				if strings.HasPrefix(outText, "apply_patch verification failed") ||
					strings.HasPrefix(outText, "patch rejected") ||
					strings.Contains(outText, "Process exited with code ") && !strings.Contains(outText, "Process exited with code 0") {
					status = "error"
				} else if calls[callID].name == "apply_patch" {
					firstLine, _, _ := strings.Cut(outText, "\n")
					switch {
					case strings.HasPrefix(firstLine, "aborted by user"):
						status = "interrupted"
					case strings.HasPrefix(firstLine, "Exit code: ") && strings.TrimSpace(firstLine) != "Exit code: 0":
						status = "error"
					case strings.TrimSpace(firstLine) != "Exit code: 0" && !strings.HasPrefix(firstLine, "Success. Updated "):
						status = "unknown"
					}
				}
				result := buildToolResultBlock(callID, status, outText, 0)
				if status == "interrupted" {
					result.Status = status
				}
				pushMsg("tool", ts, itemID, false, []SessionBlock{result})

			case "local_shell_call":
				callID := firstNonEmpty(asString(payload["call_id"]), itemID)
				block := buildToolCallBlock(codexAgentID, callID, "local_shell", "", payload["action"])
				msgIdx, blkIdx := pushAssistant(ts, itemID, []SessionBlock{block})
				if callID != "" {
					calls[callID] = codexCallSlot{msgIdx: msgIdx, blockIdx: blkIdx, name: "local_shell"}
				}

			case "web_search_call":
				callID := firstNonEmpty(asString(payload["call_id"]), itemID)
				block := buildToolCallBlock(codexAgentID, callID, "web_search", "", payload["action"])
				status := normalizeToolStatus(asString(payload["status"]))
				if status == "unknown" {
					status = "ok"
				}
				pushAssistant(ts, itemID, []SessionBlock{block, buildToolResultBlock(callID, status, "", 0)})

			case "compaction":
				pushMsg("system", ts, itemID, false, []SessionBlock{{Type: BlockEvent, Text: "Context compacted"}})

			case "agent_message":
				author := asString(payload["author"])
				text := strings.TrimSpace(extractAnyText(payload["content"]))
				if text != "" {
					label := text
					if author != "" {
						label = author + ": " + text
					}
					pushMsg("system", ts, itemID, false, []SessionBlock{{Type: BlockEvent, Text: oneLineSummary(label, 200)}})
				}
			}

		case "event_msg":
			subType := asString(payload["type"])
			switch subType {
			case "task_started":
				if tid := asString(payload["turn_id"]); tid != "" {
					currentTurnID = tid
					if lastModel != "" && turnModels[tid] == "" {
						turnModels[tid] = lastModel
					}
				}
			case "turn_aborted":
				reason := firstNonEmpty(asString(payload["reason"]), "interrupted")
				pushMsg("system", ts, "", false, []SessionBlock{{Type: BlockEvent, Status: "interrupted", Text: "Turn aborted: " + reason}})
			case "thread_settings_applied":
				if settings := asMap(payload["thread_settings"]); settings != nil {
					if m := asString(settings["model"]); m != "" {
						if lastModel != "" && lastModel != m {
							pushMsg("system", ts, "", false, []SessionBlock{{Type: BlockEvent, Text: "Model changed to " + m}})
						}
						lastModel = m
					}
				}
			case "token_count":
				if usageFromRecords {
					return nil
				}
				if info := asMap(payload["info"]); info != nil {
					if last := asMap(info["last_token_usage"]); last != nil {
						tid := firstNonEmpty(currentTurnID, "t0")
						cur := turnUsage[tid]
						cur.add(parseCodexTokenUsage(last))
						turnUsage[tid] = cur
					}
				}
			case "item_completed":
				item := asMap(payload["item"])
				if item == nil {
					return nil
				}
				handleCodexItemCompleted(item, ts, &messages, calls)
			}
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}

	// 将每轮统计的模型与 Token 用量回填到该轮最后一条 assistant 消息
	lastAssistantByTurn := make(map[string]int)
	for i := range messages {
		if messages[i].Role == "assistant" {
			tid := firstNonEmpty(messages[i].TurnID, "t0")
			lastAssistantByTurn[tid] = i
		}
	}
	for tid, idx := range lastAssistantByTurn {
		u := turnUsage[tid]
		model := firstNonEmpty(turnModels[tid], lastModel)
		msgMeta := &MessageMeta{
			Model:            model,
			InputTokens:      u.inputTokens,
			OutputTokens:     u.outputTokens,
			CacheReadTokens:  u.cachedInput,
			CacheWriteTokens: u.cacheWriteInput,
			ReasoningTokens:  u.reasoningOutput,
		}
		if isNonEmptyMessageMeta(msgMeta) {
			messages[idx].Meta = mergeMessageMeta(messages[idx].Meta, msgMeta)
		}
	}

	detail := finalizeSessionDetail(meta, messages)
	detail.UsageRecords = responseUsage
	return detail, nil
}

func extractCodexTextItems(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if m := asMap(item); m != nil {
				if t := strings.TrimSpace(asString(m["text"])); t != "" {
					parts = append(parts, t)
				}
			} else if s := strings.TrimSpace(asString(item)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n\n")
	default:
		return ""
	}
}

func handleCodexItemCompleted(item map[string]any, ts int64, messages *[]SessionMessage, calls map[string]codexCallSlot) {
	itemType := asString(item["type"])
	itemID := asString(item["id"])
	switch itemType {
	case "FileChange":
		changes := asMap(item["changes"])
		if len(changes) == 0 {
			return
		}
		paths := make([]string, 0, len(changes))
		for fp := range changes {
			paths = append(paths, fp)
		}
		sort.Strings(paths)
		totalAdd, totalDel := 0, 0
		var previewParts []string
		for _, fp := range paths {
			ch := asMap(changes[fp])
			if ch == nil {
				continue
			}
			if diffText := asString(ch["unified_diff"]); diffText != "" {
				a, r := countUnifiedDiff(diffText)
				totalAdd += a
				totalDel += r
				previewParts = append(previewParts, diffText)
			}
		}
		uniqueFiles := dedupeDiffFileList(paths)
		firstFile := ""
		if len(uniqueFiles) == 1 {
			firstFile = uniqueFiles[0]
		} else if len(uniqueFiles) > 1 {
			firstFile = fmt.Sprintf("%s (+%d files)", uniqueFiles[0], len(uniqueFiles)-1)
		}
		diff := &DiffSummary{
			FilePath: firstFile,
			Files:    uniqueFiles,
			Added:    totalAdd,
			Removed:  totalDel,
			Preview:  truncateRunes(strings.Join(previewParts, "\n"), diffPreviewMaxRunes),
		}
		if slot, ok := calls[itemID]; ok && slot.msgIdx < len(*messages) && slot.blockIdx < len((*messages)[slot.msgIdx].Blocks) {
			call := &(*messages)[slot.msgIdx].Blocks[slot.blockIdx]
			call.Diff = diff
			switch asString(item["status"]) {
			case "completed":
				call.Status = "ok"
			case "failed", "declined":
				call.Status = "error"
			}
		}
	case "CommandExecution":
		if slot, ok := calls[itemID]; ok && slot.msgIdx < len(*messages) && slot.blockIdx < len((*messages)[slot.msgIdx].Blocks) {
			if dur := asMap(item["duration"]); dur != nil {
				ms := asInt64(dur["secs"])*1000 + asInt64(dur["nanos"])/1_000_000
				(*messages)[slot.msgIdx].Blocks[slot.blockIdx].DurationMs = ms
			}
		}
	case "ContextCompaction":
		*messages = append(*messages, SessionMessage{
			Role:      "system",
			Timestamp: ts,
			Blocks:    []SessionBlock{{Type: BlockEvent, Text: "Context compacted"}},
		})
	}
}
