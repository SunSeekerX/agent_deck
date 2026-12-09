package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
)

const (
	kiroAgentID   = "kiro"
	kiroAgentName = "Kiro"
)

// scanKiro 扫描 ~/.kiro/sessions/cli/*.json(l) 以及 AppData/Kiro/User/globalStorage/kiro.kiroagent 会话
func scanKiro(env envscan.Environment) []SessionMeta {
	return scanKiroCached(env, nil)
}

func scanKiroCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	var results []SessionMeta
	seen := make(map[string]bool)

	cliDir := env.JoinHome(".kiro", "sessions", "cli")
	if cliDir != "" {
		if entries, err := os.ReadDir(cliDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				ext := strings.ToLower(filepath.Ext(e.Name()))
				if ext != ".json" && ext != ".jsonl" {
					continue
				}
				fullPath := filepath.Join(cliDir, e.Name())
				if info, ierr := e.Info(); ierr == nil {
					if cached, hit := cache.hit(env, fullPath, info.Size(), info.ModTime().UnixMilli()); hit && !seen[cached.SessionID] {
						seen[cached.SessionID] = true
						results = append(results, cached)
						continue
					}
				}
				if meta, ok := parseKiroMeta(env, fullPath, true); ok && !seen[meta.SessionID] {
					seen[meta.SessionID] = true
					results = append(results, meta)
				}
			}
		}
	}

	ideDir := env.JoinAppData("Kiro", "User", "globalStorage", "kiro.kiroagent")
	if ideDir != "" {
		if _, err := os.Stat(ideDir); err == nil {
			_ = filepath.WalkDir(ideDir, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				name := strings.ToLower(d.Name())
				ext := filepath.Ext(name)
				if ext != ".json" && ext != ".jsonl" && ext != ".chat" {
					return nil
				}
				// 跳过非会话类配置文件
				if name == "mcp.json" || name == "settings.json" || name == "state.json" || strings.HasPrefix(name, "index") {
					return nil
				}
				if info, ierr := d.Info(); ierr == nil {
					if cached, hit := cache.hit(env, path, info.Size(), info.ModTime().UnixMilli()); hit && !seen[cached.SessionID] {
						seen[cached.SessionID] = true
						results = append(results, cached)
						return nil
					}
				}
				if meta, ok := parseKiroMeta(env, path, false); ok && !seen[meta.SessionID] {
					seen[meta.SessionID] = true
					results = append(results, meta)
				}
				return nil
			})
		}
	}

	return results
}

func parseKiroMeta(env envscan.Environment, path string, isCLI bool) (SessionMeta, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".jsonl" {
		return parseKiroJSONLMeta(env, path, isCLI)
	}
	return parseKiroJSONMeta(env, path, isCLI)
}

func parseKiroJSONMeta(env envscan.Environment, path string, isCLI bool) (SessionMeta, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return SessionMeta{}, false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return SessionMeta{}, false
	}

	rawMsgs := extractKiroMessageArray(doc)
	sessionID := strFromMap(doc, "sessionId", "session_id", "conversationId", "executionId", "id")
	if len(rawMsgs) == 0 && sessionID == "" {
		return SessionMeta{}, false
	}
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}

	title := strFromMap(doc, "title", "name", "summary")
	firstUser := ""
	lastMsg := ""
	lastRole := ""
	endStatus := ""
	model := strFromMap(doc, "model", "modelId")
	for _, rawMsg := range rawMsgs {
		m := asMap(rawMsg)
		if m == nil {
			continue
		}
		role := normalizeKiroRole(m)
		if firstUser == "" && role == "user" {
			if t := strings.TrimSpace(extractAnyText(firstNonNil(m["content"], m["message"], m["text"]))); t != "" {
				firstUser = t
			}
		}
		if model == "" {
			model = strFromMap(m, "model", "modelId")
		}
	}
	for i := len(rawMsgs) - 1; i >= 0; i-- {
		m := asMap(rawMsgs[i])
		if m == nil {
			continue
		}
		role := normalizeKiroRole(m)
		if role == "" || role == "system" {
			continue
		}
		text := strings.TrimSpace(extractAnyText(firstNonNil(m["content"], m["message"], m["text"])))
		if endStatus == "" {
			switch role {
			case "assistant":
				if text != "" {
					endStatus = SessionStatusCompleted
				} else if m["toolCalls"] != nil || m["tool_calls"] != nil {
					endStatus = SessionStatusToolPending
				}
			case "user":
				if text != "" {
					endStatus = SessionStatusWaitingReply
				}
			case "tool":
				endStatus = SessionStatusToolPending
			}
		}
		if lastMsg == "" && text != "" {
			lastMsg = text
			lastRole = role
		}
		if endStatus != "" && lastMsg != "" {
			break
		}
	}

	format := "kiro-ide-json"
	if isCLI {
		format = "kiro-cli-json"
	}
	meta := initSessionMeta(env, kiroAgentID, kiroAgentName, sessionID, format)
	meta.Title = firstNonEmpty(title, firstUser)
	meta.Summary = firstNonEmpty(strFromMap(doc, "summary"), lastMsg, firstUser, title)
	meta.FirstMessage = firstUser
	meta.LastMessage = lastMsg
	meta.LastMessageRole = lastRole
	meta.EndStatus = endStatus
	meta.ProjectDir = strFromMap(doc, "cwd", "workspaceDirectory", "workspace", "projectDir", "directory")
	meta.Model = model
	meta.CreatedAt = parseTimestampMs(firstNonNil(doc["createdAt"], doc["created_at"], doc["startTime"]))
	meta.LastActiveAt = parseTimestampMs(firstNonNil(doc["updatedAt"], doc["updated_at"], doc["lastActiveAt"], doc["lastUpdated"]))
	meta.MessageCount = len(rawMsgs)
	if isCLI {
		if sid := SanitizeShellToken(sessionID); sid != "" {
			meta.ResumeCommand = "kiro-cli chat --resume-id " + QuoteShellArg(env, sid)
		} else {
			meta.ResumeCommand = "kiro-cli chat --resume"
		}
	}
	fillFileMeta(&meta, path)
	return meta, true
}

func parseKiroJSONLMeta(env envscan.Environment, path string, isCLI bool) (SessionMeta, bool) {
	head, tail, err := readHeadTailLines(path, 20, 20)
	if err != nil || len(head) == 0 {
		return SessionMeta{}, false
	}
	var (
		sessionID    string
		projectDir   string
		title        string
		firstUser    string
		lastMsg      string
		lastRole     string
		endStatus    string
		model        string
		createdAt    int64
		lastActiveAt int64
	)

	for _, line := range head {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if sessionID == "" {
			sessionID = strFromMap(rec, "sessionId", "session_id", "conversationId")
		}
		if projectDir == "" {
			projectDir = strFromMap(rec, "cwd", "workspaceDirectory", "workspace")
		}
		if title == "" {
			title = strFromMap(rec, "title", "name")
		}
		if model == "" {
			model = strFromMap(rec, "model", "modelId")
		}
		if createdAt == 0 {
			createdAt = parseTimestampMs(firstNonNil(rec["timestamp"], rec["createdAt"], rec["created_at"]))
		}
		if firstUser == "" && normalizeKiroRole(rec) == "user" {
			if t := strings.TrimSpace(extractAnyText(firstNonNil(rec["content"], rec["message"], rec["text"]))); t != "" {
				firstUser = t
			}
		}
	}

	for i := len(tail) - 1; i >= 0; i-- {
		var rec map[string]any
		if json.Unmarshal([]byte(tail[i]), &rec) != nil {
			continue
		}
		if lastActiveAt == 0 {
			lastActiveAt = parseTimestampMs(firstNonNil(rec["timestamp"], rec["updatedAt"], rec["createdAt"]))
		}
		if model == "" {
			model = strFromMap(rec, "model", "modelId")
		}
		role := normalizeKiroRole(rec)
		if role != "" && role != "system" {
			text := strings.TrimSpace(extractAnyText(firstNonNil(rec["content"], rec["message"], rec["text"])))
			if endStatus == "" {
				switch role {
				case "assistant":
					if text != "" {
						endStatus = SessionStatusCompleted
					} else if rec["toolCalls"] != nil || rec["tool_calls"] != nil {
						endStatus = SessionStatusToolPending
					}
				case "user":
					if text != "" {
						endStatus = SessionStatusWaitingReply
					}
				case "tool":
					endStatus = SessionStatusToolPending
				}
			}
			if lastMsg == "" && text != "" {
				lastMsg = text
				lastRole = role
			}
		}
	}

	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	format := "kiro-ide-jsonl"
	if isCLI {
		format = "kiro-cli-jsonl"
	}
	meta := initSessionMeta(env, kiroAgentID, kiroAgentName, sessionID, format)
	meta.Title = firstNonEmpty(title, firstUser)
	meta.Summary = firstNonEmpty(lastMsg, firstUser, title)
	meta.FirstMessage = firstUser
	meta.LastMessage = lastMsg
	meta.LastMessageRole = lastRole
	meta.EndStatus = endStatus
	meta.ProjectDir = projectDir
	meta.Model = model
	meta.CreatedAt = createdAt
	meta.LastActiveAt = lastActiveAt
	if isCLI {
		if sid := SanitizeShellToken(sessionID); sid != "" {
			meta.ResumeCommand = "kiro-cli chat --resume-id " + QuoteShellArg(env, sid)
		} else {
			meta.ResumeCommand = "kiro-cli chat --resume"
		}
	}
	fillFileMeta(&meta, path)
	return meta, true
}

// loadKiro 加载 Kiro CLI 或 IDE 会话的完整消息记录
func loadKiro(meta SessionMeta) (SessionDetail, error) {
	if strings.EqualFold(filepath.Ext(meta.SourcePath), ".jsonl") {
		var messages []SessionMessage
		err := readJSONLLines(meta.SourcePath, func(line []byte) error {
			var rec map[string]any
			if json.Unmarshal(line, &rec) != nil {
				return nil
			}
			if msg, ok := parseKiroMessageRecord(rec); ok {
				messages = append(messages, msg)
			}
			return nil
		})
		if err != nil {
			return SessionDetail{}, err
		}
		return finalizeSessionDetail(meta, messages), nil
	}

	raw, err := os.ReadFile(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return SessionDetail{}, err
	}

	rawMsgs := extractKiroMessageArray(doc)
	messages := make([]SessionMessage, 0, len(rawMsgs))
	for _, rawItem := range rawMsgs {
		if rec := asMap(rawItem); rec != nil {
			if msg, ok := parseKiroMessageRecord(rec); ok {
				messages = append(messages, msg)
			}
		}
	}
	return finalizeSessionDetail(meta, messages), nil
}

func extractKiroMessageArray(doc map[string]any) []any {
	for _, key := range []string{"messages", "history", "chat", "conversation"} {
		if arr := asSlice(doc[key]); len(arr) > 0 {
			return arr
		}
	}
	if ctx := asMap(doc["context"]); ctx != nil {
		if arr := asSlice(ctx["messages"]); len(arr) > 0 {
			return arr
		}
	}
	return nil
}

func normalizeKiroRole(rec map[string]any) string {
	raw := strings.ToLower(strFromMap(rec, "role", "author", "sender", "type"))
	switch raw {
	case "user", "human", "prompt":
		return "user"
	case "assistant", "bot", "kiro", "ai", "model", "response":
		return "assistant"
	case "tool", "tool_result":
		return "tool"
	case "system":
		return "system"
	default:
		return ""
	}
}

func parseKiroMessageRecord(rec map[string]any) (SessionMessage, bool) {
	role := normalizeKiroRole(rec)
	if role == "" {
		return SessionMessage{}, false
	}

	ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["createdAt"], rec["created_at"], rec["time"]))
	var blocks []SessionBlock

	if thinking := strings.TrimSpace(strFromMap(rec, "thinking", "reasoning")); thinking != "" {
		blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: thinking})
	}

	content := firstNonNil(rec["content"], rec["message"], rec["text"])
	switch val := content.(type) {
	case string:
		if strings.TrimSpace(val) != "" {
			if role == "tool" {
				blocks = append(blocks, buildToolResultBlock(strFromMap(rec, "toolCallId", "tool_use_id", "call_id"), "ok", val, 0))
			} else {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: val})
			}
		}
	case []any:
		for _, rawItem := range val {
			item := asMap(rawItem)
			if item == nil {
				if s := strings.TrimSpace(asString(rawItem)); s != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
				}
				continue
			}
			switch asString(item["type"]) {
			case "thinking", "reasoning":
				if t := firstNonEmpty(asString(item["thinking"]), asString(item["text"])); t != "" {
					blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
				}
			case "tool_use", "toolUse":
				name := firstNonEmpty(asString(item["name"]), "unknown")
				callID := firstNonEmpty(asString(item["id"]), asString(item["toolUseId"]))
				blocks = append(blocks, buildToolCallBlock(kiroAgentID, callID, name, "", item["input"]))
			case "tool_result", "toolResult":
				callID := firstNonEmpty(asString(item["tool_use_id"]), asString(item["toolUseId"]))
				out := extractAnyText(item["content"])
				status := "ok"
				if asBool(item["is_error"]) || strings.EqualFold(asString(item["status"]), "error") {
					status = "error"
				}
				blocks = append(blocks, buildToolResultBlock(callID, status, out, 0))
			default:
				if t := strings.TrimSpace(extractAnyText(item)); t != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
		}
	default:
		if t := strings.TrimSpace(extractAnyText(content)); t != "" {
			blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
		}
	}

	if tc := rec["toolCalls"]; tc != nil {
		blocks = append(blocks, parseOpenAIToolCalls(kiroAgentID, tc)...)
	}
	if tc := rec["tool_calls"]; tc != nil {
		blocks = append(blocks, parseOpenAIToolCalls(kiroAgentID, tc)...)
	}

	if len(blocks) == 0 {
		return SessionMessage{}, false
	}

	var msgMeta *MessageMeta
	model := strFromMap(rec, "model", "modelId")
	usage := asMap(rec["usage"])
	if model != "" || usage != nil {
		m := &MessageMeta{Model: model}
		if usage != nil {
			m.InputTokens = asInt64(firstNonNil(usage["input_tokens"], usage["inputTokens"], usage["prompt_tokens"]))
			m.OutputTokens = asInt64(firstNonNil(usage["output_tokens"], usage["outputTokens"], usage["completion_tokens"]))
		}
		if isNonEmptyMessageMeta(m) {
			msgMeta = m
		}
	}

	return SessionMessage{
		ID:        strFromMap(rec, "id", "messageId"),
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
		Meta:      msgMeta,
	}, true
}

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}
