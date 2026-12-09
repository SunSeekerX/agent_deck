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
	grokAgentID   = "grok"
	grokAgentName = "Grok Build"
)

// scanGrok 扫描 ~/.grok/sessions 与 archived_sessions 下的 summary.json 会话
func scanGrok(env envscan.Environment) []SessionMeta {
	return scanGrokCached(env, nil)
}

func scanGrokCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	grokDir := env.JoinHome(".grok")
	if grokDir == "" {
		return nil
	}
	roots := []string{
		filepath.Join(grokDir, "sessions"),
		filepath.Join(grokDir, "archived_sessions"),
	}

	var results []SessionMeta
	seen := make(map[string]bool)
	for _, root := range roots {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if d.Name() != "summary.json" {
				return nil
			}
			if effSize, effMtime, ok := grokEffectiveStat(path); ok {
				if cached, hit := cache.hit(env, path, effSize, effMtime); hit && !seen[cached.SessionID] {
					seen[cached.SessionID] = true
					results = append(results, cached)
					return nil
				}
			}
			meta, ok := parseGrokMeta(env, path)
			if !ok || seen[meta.SessionID] {
				return nil
			}
			seen[meta.SessionID] = true
			results = append(results, meta)
			return nil
		})
	}
	return results
}

func parseGrokMeta(env envscan.Environment, summaryPath string) (SessionMeta, bool) {
	raw, err := os.ReadFile(summaryPath)
	if err != nil {
		return SessionMeta{}, false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return SessionMeta{}, false
	}
	info := asMap(doc["info"])
	if info == nil {
		return SessionMeta{}, false
	}
	sessionID := strings.TrimSpace(asString(info["id"]))
	if sessionID == "" {
		return SessionMeta{}, false
	}

	title := firstNonEmpty(asString(doc["generated_title"]), asString(doc["session_summary"]))
	summary := asString(doc["session_summary"])
	createdAt := parseTimestampMs(doc["created_at"])
	lastActiveAt := parseTimestampMs(doc["last_active_at"])
	if lastActiveAt == 0 {
		lastActiveAt = parseTimestampMs(doc["updated_at"])
	}

	meta := initSessionMeta(env, grokAgentID, grokAgentName, sessionID, "grok-jsonl")
	meta.Title = title
	meta.Summary = summary
	meta.ProjectDir = asString(info["cwd"])
	meta.Model = firstNonEmpty(asString(info["model"]), asString(doc["model"]))
	meta.CreatedAt = createdAt
	meta.LastActiveAt = lastActiveAt
	meta.ResumeCommand = "grok --resume " + QuoteShellArg(env, sessionID)

	// 轻量读取同目录 chat_history.jsonl 首尾提取第一句、最后一句与结束状态
	chatPath := filepath.Join(filepath.Dir(summaryPath), "chat_history.jsonl")
	var historyLastActive int64
	if head, tail, cerr := readHeadTailLines(chatPath, 16, 16); cerr == nil {
		var firstUser, lastMsg, lastRole, endStatus string
		var decidedEnd bool
		for _, line := range head {
			var rec map[string]any
			if json.Unmarshal([]byte(line), &rec) != nil {
				continue
			}
			role := firstNonEmpty(asString(rec["type"]), asString(rec["role"]))
			if role == "user" {
				if t := strings.TrimSpace(extractAnyText(rec["content"])); t != "" {
					firstUser = t
					break
				}
			}
		}
		for i := len(tail) - 1; i >= 0; i-- {
			var rec map[string]any
			if json.Unmarshal([]byte(tail[i]), &rec) != nil {
				continue
			}
			if ts := parseTimestampMs(rec["timestamp"]); ts > historyLastActive {
				historyLastActive = ts
			}
			role := firstNonEmpty(asString(rec["type"]), asString(rec["role"]))
			if role != "user" && role != "assistant" && role != "tool" {
				continue
			}
			text := strings.TrimSpace(extractAnyText(rec["content"]))
			switch role {
			case "user":
				if text != "" {
					if !decidedEnd {
						endStatus = SessionStatusWaitingReply
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = text
						lastRole = "user"
					}
				}
			case "assistant":
				calls := asSlice(rec["tool_calls"])
				if text != "" {
					if !decidedEnd {
						endStatus = SessionStatusCompleted
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = text
						lastRole = "assistant"
					}
				} else if len(calls) > 0 {
					if !decidedEnd {
						endStatus = SessionStatusToolPending
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = "[Tool]"
						lastRole = "tool"
					}
				}
			case "tool":
				if !decidedEnd {
					endStatus = SessionStatusToolPending
					decidedEnd = true
				}
				if lastMsg == "" && text != "" {
					lastMsg = text
					lastRole = "tool"
				}
			}
		}
		meta.FirstMessage = firstUser
		meta.LastMessage = firstNonEmpty(lastMsg, summary)
		meta.LastMessageRole = lastRole
		meta.EndStatus = endStatus
	}

	if effSize, effMtime, ok := grokEffectiveStat(summaryPath); ok {
		if historyLastActive == 0 {
			historyLastActive = effMtime
		}
		meta.LastActiveAt = max(meta.LastActiveAt, historyLastActive)
		fillFileMetaKnownStat(&meta, summaryPath, effSize, effMtime)
	} else {
		fillFileMeta(&meta, summaryPath)
	}
	return meta, true
}

// grokEffectiveStat 合并 summary.json 与同目录 chat_history.jsonl 的大小与最新修改时间，
// 确保仅追加聊天记录时扫描缓存与增量同步能可靠失效并刷新首尾句和结束状态。
func grokEffectiveStat(summaryPath string) (int64, int64, bool) {
	info, err := os.Stat(summaryPath)
	if err != nil {
		return 0, 0, false
	}
	totalSize := info.Size()
	maxMtime := info.ModTime().UnixMilli()
	chatPath := filepath.Join(filepath.Dir(summaryPath), "chat_history.jsonl")
	if chatInfo, cerr := os.Stat(chatPath); cerr == nil {
		totalSize += chatInfo.Size()
		if mt := chatInfo.ModTime().UnixMilli(); mt > maxMtime {
			maxMtime = mt
		}
	}
	return totalSize, maxMtime, true
}

// loadGrok 读取 summary.json 同目录下的 chat_history.jsonl 构建完整会话详情
func loadGrok(meta SessionMeta) (SessionDetail, error) {
	sessionDir := filepath.Dir(meta.SourcePath)
	chatPath := filepath.Join(sessionDir, "chat_history.jsonl")
	if _, err := os.Stat(chatPath); err != nil {
		return SessionDetail{}, fmt.Errorf("未找到 Grok 会话历史文件: %w", err)
	}

	var messages []SessionMessage
	err := readJSONLLines(chatPath, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		kind := asString(rec["type"])
		if kind == "" {
			kind = asString(rec["role"])
		}
		if kind != "system" && kind != "user" && kind != "assistant" && kind != "tool" {
			return nil
		}

		ts := parseTimestampMs(rec["timestamp"])
		if ts == 0 {
			ts = parseTimestampMs(rec["ts"])
		}
		text := extractAnyText(rec["content"])
		var blocks []SessionBlock

		switch kind {
		case "tool":
			callID := firstNonEmpty(asString(rec["tool_call_id"]), asString(rec["call_id"]))
			blocks = append(blocks, buildToolResultBlock(callID, "unknown", text, 0))
		case "assistant":
			if strings.TrimSpace(text) != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
			}
			blocks = append(blocks, parseOpenAIToolCalls(grokAgentID, rec["tool_calls"])...)
		default:
			if strings.TrimSpace(text) != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
			}
		}
		if len(blocks) == 0 {
			return nil
		}
		messages = append(messages, SessionMessage{
			ID:        asString(rec["id"]),
			Role:      kind,
			Timestamp: ts,
			Injected:  kind == "system",
			Blocks:    blocks,
		})
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}

	return finalizeSessionDetail(meta, messages), nil
}

// parseOpenAIToolCalls 解析 OpenAI 兼容格式的 tool_calls 数组
func parseOpenAIToolCalls(agentID string, rawCalls any) []SessionBlock {
	items := asSlice(rawCalls)
	if len(items) == 0 {
		return nil
	}
	blocks := make([]SessionBlock, 0, len(items))
	for _, raw := range items {
		call := asMap(raw)
		if call == nil {
			continue
		}
		callID := asString(call["id"])
		fn := asMap(call["function"])
		name := ""
		var args any
		if fn != nil {
			name = asString(fn["name"])
			args = fn["arguments"]
		} else {
			name = asString(call["name"])
			args = call["arguments"]
		}
		if name == "" {
			name = "unknown"
		}
		blocks = append(blocks, buildToolCallBlock(agentID, callID, name, "", args))
	}
	return blocks
}
