package sessions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
)

const (
	geminiAgentID   = "gemini"
	geminiAgentName = "Gemini CLI"
)

// scanGemini 扫描 ~/.gemini/tmp/<project>/chats/session-*.json(l) 会话
func scanGemini(env envscan.Environment) []SessionMeta {
	return scanGeminiCached(env, nil)
}

func scanGeminiCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	tmpDir := env.JoinHome(".gemini", "tmp")
	if tmpDir == "" {
		return nil
	}
	projects, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil
	}

	var results []SessionMeta
	for _, projEntry := range projects {
		if !projEntry.IsDir() {
			continue
		}
		projPath := filepath.Join(tmpDir, projEntry.Name())
		chatsDir := filepath.Join(projPath, "chats")
		chatEntries, err := os.ReadDir(chatsDir)
		if err != nil {
			continue
		}

		projectDir := ""
		if rawRoot, err := os.ReadFile(filepath.Join(projPath, ".project_root")); err == nil {
			projectDir = strings.TrimSpace(string(rawRoot))
		}

		for _, fileEntry := range chatEntries {
			if fileEntry.IsDir() {
				continue
			}
			fullPath := filepath.Join(chatsDir, fileEntry.Name())
			if !isGeminiSessionFile(fullPath) {
				continue
			}
			if info, ierr := fileEntry.Info(); ierr == nil {
				if cached, ok := cache.hit(env, fullPath, info.Size(), info.ModTime().UnixMilli()); ok {
					results = append(results, cached)
					continue
				}
			}
			if meta, ok := parseGeminiMeta(env, fullPath, projectDir); ok {
				results = append(results, meta)
			}
		}
	}
	return results
}

func isGeminiSessionFile(path string) bool {
	base := filepath.Base(path)
	if !strings.HasPrefix(base, "session-") {
		return false
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".jsonl":
		return true
	case ".json":
		// 若同路径存在新版 .jsonl，则跳过迁移残留的 .json 避免重复
		jsonlPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".jsonl"
		if _, err := os.Stat(jsonlPath); err == nil {
			return false
		}
		return true
	default:
		return false
	}
}

type geminiMessageLog struct {
	messages []map[string]any
	index    map[string]int
}

func newGeminiMessageLog() *geminiMessageLog {
	return &geminiMessageLog{index: make(map[string]int)}
}

func (l *geminiMessageLog) upsert(msg map[string]any) {
	id := asString(msg["id"])
	if id == "" {
		return
	}
	if idx, ok := l.index[id]; ok {
		l.messages[idx] = msg
		return
	}
	l.index[id] = len(l.messages)
	l.messages = append(l.messages, msg)
}

func (l *geminiMessageLog) rewindTo(id string) {
	cutLen, ok := l.index[id]
	if !ok {
		cutLen = 0
	}
	l.messages = l.messages[:cutLen]
	for k, idx := range l.index {
		if idx >= cutLen {
			delete(l.index, k)
		}
	}
}

func (l *geminiMessageLog) reset(items []any) {
	l.messages = l.messages[:0]
	l.index = make(map[string]int)
	for _, raw := range items {
		if m := asMap(raw); m != nil {
			l.upsert(m)
		}
	}
}

// parseGeminiSessionDocument 解析旧版 .json 或回放新版 .jsonl（含同 id 覆盖、$set 与 $rewindTo）
func parseGeminiSessionDocument(path string) (map[string]any, []map[string]any, error) {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, nil, err
		}
		return doc, extractGeminiMessagesSlice(doc["messages"]), nil
	}

	// 新版 .jsonl 逐行流式回放，兼容 16MB 大行
	metadata := make(map[string]any)
	log := newGeminiMessageLog()
	seen := false

	err := readJSONLLines(path, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		seen = true

		if rewindID := asString(rec["$rewindTo"]); rewindID != "" {
			log.rewindTo(rewindID)
			return nil
		}
		if asString(rec["id"]) != "" {
			log.upsert(rec)
			return nil
		}
		if setMap := asMap(rec["$set"]); setMap != nil {
			if rawMsgs, hasMsgs := setMap["messages"]; hasMsgs {
				if list := asSlice(rawMsgs); list != nil {
					log.reset(list)
				}
			}
			for k, v := range setMap {
				if k != "messages" {
					metadata[k] = v
				}
			}
			return nil
		}
		if asString(rec["sessionId"]) != "" {
			if list := asSlice(rec["messages"]); list != nil {
				for _, raw := range list {
					if m := asMap(raw); m != nil {
						log.upsert(m)
					}
				}
			}
			for k, v := range rec {
				if k != "messages" {
					metadata[k] = v
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if !seen {
		return nil, nil, fmt.Errorf("空的 Gemini 会话文件: %s", path)
	}
	return metadata, log.messages, nil
}

func extractGeminiMessagesSlice(v any) []map[string]any {
	items := asSlice(v)
	out := make([]map[string]any, 0, len(items))
	for _, raw := range items {
		if m := asMap(raw); m != nil {
			out = append(out, m)
		}
	}
	return out
}

func parseGeminiMeta(env envscan.Environment, path, projectDir string) (SessionMeta, bool) {
	doc, msgs, err := parseGeminiSessionDocument(path)
	if err != nil {
		return SessionMeta{}, false
	}
	sessionID := asString(doc["sessionId"])
	if sessionID == "" {
		return SessionMeta{}, false
	}

	title := ""
	model := ""
	for _, m := range msgs {
		msgType := asString(m["type"])
		if title == "" && msgType == "user" {
			text := strings.TrimSpace(extractGeminiContentText(m["content"]))
			if !isGeminiIgnoredUserText(text) {
				title = text
			}
		}
		if msgType == "gemini" {
			if mdl := asString(m["model"]); mdl != "" {
				model = mdl
			}
		}
	}

	format := "gemini-json"
	if strings.EqualFold(filepath.Ext(path), ".jsonl") {
		format = "gemini-jsonl"
	}
	meta := initSessionMeta(env, geminiAgentID, geminiAgentName, sessionID, format)
	meta.ProjectDir = projectDir
	meta.Model = model
	meta.CreatedAt = parseTimestampMs(doc["startTime"])
	meta.LastActiveAt = parseTimestampMs(doc["lastUpdated"])
	meta.Title = title
	meta.Summary = title
	meta.MessageCount = len(msgs)
	meta.ResumeCommand = "gemini --resume " + QuoteShellArg(env, sessionID)
	fillFileMeta(&meta, path)
	return meta, true
}

func isGeminiInjectedUserText(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "<session_context>") || strings.HasPrefix(trimmed, "<hook_context>")
}

func isGeminiIgnoredUserText(text string) bool {
	trimmed := strings.TrimSpace(text)
	return trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "?") || isGeminiInjectedUserText(trimmed)
}

func extractGeminiContentText(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []any:
		parts := make([]string, 0, len(val))
		for _, raw := range val {
			if m := asMap(raw); m != nil {
				if t := asString(m["text"]); t != "" {
					parts = append(parts, t)
				}
			} else if s := asString(raw); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

// loadGemini 完整加载 Gemini CLI 会话消息、思考块、工具调用及 Token 用量
func loadGemini(meta SessionMeta) (SessionDetail, error) {
	_, rawMsgs, err := parseGeminiSessionDocument(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}

	messages := make([]SessionMessage, 0, len(rawMsgs))
	for _, m := range rawMsgs {
		ts := parseTimestampMs(m["timestamp"])
		msgID := asString(m["id"])
		switch asString(m["type"]) {
		case "user":
			text := extractGeminiContentText(m["content"])
			if strings.TrimSpace(text) == "" {
				continue
			}
			messages = append(messages, SessionMessage{
				ID:        msgID,
				Role:      "user",
				Timestamp: ts,
				Injected:  isGeminiInjectedUserText(text),
				Blocks:    []SessionBlock{{Type: BlockText, Text: text}},
			})

		case "gemini":
			blocks := buildGeminiAssistantBlocks(m)
			if len(blocks) == 0 {
				continue
			}
			messages = append(messages, SessionMessage{
				ID:        msgID,
				Role:      "assistant",
				Timestamp: ts,
				Blocks:    blocks,
				Meta:      extractGeminiMessageMeta(m),
			})

		case "info", "error":
			text := strings.TrimSpace(extractGeminiContentText(m["content"]))
			if text == "" {
				continue
			}
			messages = append(messages, SessionMessage{
				ID:        msgID,
				Role:      "system",
				Timestamp: ts,
				Injected:  asString(m["type"]) == "info",
				Blocks:    []SessionBlock{{Type: BlockEvent, Text: text}},
			})
		}
	}

	return finalizeSessionDetail(meta, messages), nil
}

func buildGeminiAssistantBlocks(m map[string]any) []SessionBlock {
	var blocks []SessionBlock

	if thoughtBlock, ok := buildGeminiThoughtsBlock(m["thoughts"]); ok {
		blocks = append(blocks, thoughtBlock)
	}

	if text := extractGeminiContentText(m["content"]); strings.TrimSpace(text) != "" {
		blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
	}

	for j, rawCall := range asSlice(m["toolCalls"]) {
		call := asMap(rawCall)
		if call == nil {
			continue
		}
		name := asString(call["name"])
		if name == "" {
			continue
		}
		callID := firstNonEmpty(asString(call["id"]), fmt.Sprintf("%s-%d", name, j))
		callBlock := buildToolCallBlock(geminiAgentID, callID, name, "", call["args"])

		output := extractGeminiToolOutput(call)
		if display := asMap(call["resultDisplay"]); display != nil {
			if diffText := asString(display["fileDiff"]); diffText != "" {
				added, removed := countUnifiedDiff(diffText)
				filePath := firstNonEmpty(asString(display["filePath"]), asString(display["fileName"]), callBlock.Title)
				callBlock.Diff = &DiffSummary{
					FilePath: filePath,
					Added:    added,
					Removed:  removed,
					Preview:  truncateRunes(diffText, diffPreviewMaxRunes),
				}
			}
		}
		blocks = append(blocks, callBlock)
		blocks = append(blocks, buildToolResultBlock(callID, asString(call["status"]), output, 0))
	}

	return blocks
}

func buildGeminiThoughtsBlock(v any) (SessionBlock, bool) {
	items := asSlice(v)
	if len(items) == 0 {
		return SessionBlock{}, false
	}
	var subjects []string
	var parts []string
	for _, raw := range items {
		obj := asMap(raw)
		if obj == nil {
			continue
		}
		subj := strings.TrimSpace(asString(obj["subject"]))
		desc := strings.TrimSpace(asString(obj["description"]))
		if subj == "" && desc == "" {
			continue
		}
		if subj != "" {
			subjects = append(subjects, subj)
		}
		switch {
		case subj != "" && desc != "":
			parts = append(parts, "**"+subj+"**\n\n"+desc)
		case subj != "":
			parts = append(parts, "**"+subj+"**")
		default:
			parts = append(parts, desc)
		}
	}
	if len(parts) == 0 {
		return SessionBlock{}, false
	}
	return SessionBlock{
		Type:    BlockThinking,
		Summary: strings.Join(subjects, " · "),
		Text:    strings.Join(parts, "\n\n"),
	}, true
}

func extractGeminiToolOutput(call map[string]any) string {
	switch display := call["resultDisplay"].(type) {
	case string:
		if display != "" {
			return display
		}
	case map[string]any:
		if diff := asString(display["fileDiff"]); diff != "" {
			return diff
		}
		if b, err := json.Marshal(display); err == nil {
			return string(b)
		}
	}
	if results := asSlice(call["result"]); len(results) > 0 {
		for _, raw := range results {
			item := asMap(raw)
			if item == nil {
				continue
			}
			if fnResp := asMap(item["functionResponse"]); fnResp != nil {
				if resp := asMap(fnResp["response"]); resp != nil {
					if out := firstNonEmpty(asString(resp["output"]), asString(resp["error"])); out != "" {
						return out
					}
				}
			}
		}
	}
	if s := asString(call["result"]); s != "" {
		return s
	}
	return ""
}

func extractGeminiMessageMeta(m map[string]any) *MessageMeta {
	tokens := asMap(m["tokens"])
	meta := &MessageMeta{
		Model: asString(m["model"]),
	}
	if tokens != nil {
		meta.InputTokens = asInt64(tokens["input"])
		meta.OutputTokens = asInt64(tokens["output"])
		meta.CacheReadTokens = asInt64(tokens["cached"])
		meta.ReasoningTokens = asInt64(tokens["thoughts"])
	}
	if !isNonEmptyMessageMeta(meta) {
		return nil
	}
	return meta
}
