package sessions

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agent_deck/internal/core/env"
)

const (
	cursorAgentID   = "cursor"
	cursorAgentName = "Cursor"
)

// scanCursor 扫描 Cursor CLI store.db、agent-transcripts 与 IDE state.vscdb 三类会话来源
func scanCursor(env envscan.Environment) []SessionMeta {
	return scanCursorCached(env, nil)
}

func scanCursorCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	var results []SessionMeta
	seen := make(map[string]bool)

	addUnique := func(list []SessionMeta) {
		for _, m := range list {
			if m.SessionID != "" && !seen[m.SessionID] {
				seen[m.SessionID] = true
				results = append(results, m)
			}
		}
	}

	// 1. ~/.cursor/chats/<hash>/<uuid>/store.db
	chatsDir := env.JoinHome(".cursor", "chats")
	if chatsDir != "" {
		addUnique(scanCursorStoreDBs(env, chatsDir, cache))
	}

	// 2. ~/.cursor/projects/<slug>/agent-transcripts/*
	projectsDir := env.JoinHome(".cursor", "projects")
	if projectsDir != "" {
		addUnique(scanCursorTranscripts(env, projectsDir, cache))
	}

	// 3. appdata/Cursor/User/globalStorage/state.vscdb
	vscdbPath := env.JoinAppData("Cursor", "User", "globalStorage", "state.vscdb")
	if vscdbPath != "" {
		addUnique(scanCursorVSCDB(env, vscdbPath, cache))
	}

	return results
}

func scanCursorStoreDBs(env envscan.Environment, chatsDir string, cache *scanCache) []SessionMeta {
	if _, err := os.Stat(chatsDir); err != nil {
		return nil
	}
	var results []SessionMeta
	_ = filepath.WalkDir(chatsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() != "store.db" {
			return nil
		}
		if sz, mt, ok := effectiveSQLiteStat(path); ok {
			if cached, hit := cache.hit(env, path, sz, mt); hit {
				results = append(results, cached)
				return nil
			}
		}
		if meta, ok := parseCursorStoreDBMeta(env, path); ok {
			results = append(results, meta)
		} else if fb, ok := cache.fallbackPath(env, path); ok {
			results = append(results, fb)
		}
		return nil
	})
	return results
}

func parseCursorStoreDBMeta(env envscan.Environment, dbPath string) (SessionMeta, bool) {
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return SessionMeta{}, false
	}
	defer db.Close()

	sessionID := filepath.Base(filepath.Dir(dbPath))
	title := ""
	model := ""
	var createdAt int64

	if sqliteTableExists(db, "meta") {
		var rawVal string
		if err := db.QueryRow("SELECT value FROM meta WHERE key = '0' LIMIT 1").Scan(&rawVal); err == nil {
			if doc := decodeCursorMetaPayload(rawVal); doc != nil {
				if id := strFromMap(doc, "agentId", "sessionId", "id"); id != "" {
					sessionID = id
				}
				title = strFromMap(doc, "name", "title")
				model = strFromMap(doc, "lastUsedModel", "model")
				createdAt = parseTimestampMs(doc["createdAt"])
			}
		}
	}

	if sessionID == "" {
		return SessionMeta{}, false
	}
	meta := initSessionMeta(env, cursorAgentID, cursorAgentName, sessionID, "cursor-storedb")
	meta.Title = title
	meta.Summary = title
	meta.Model = model
	meta.CreatedAt = createdAt
	meta.SourcePath = dbPath
	if sqliteTableExists(db, "blobs") {
		enrichCursorStoreDBPreview(db, &meta)
	}
	if sz, mt, ok := effectiveSQLiteStat(dbPath); ok {
		fillFileMetaKnownStat(&meta, dbPath, sz, mt)
	} else {
		fillFileMeta(&meta, dbPath)
	}
	return meta, true
}

func enrichCursorStoreDBPreview(db *sql.DB, meta *SessionMeta) {
	if db == nil || meta == nil {
		return
	}
	if rows, err := db.Query("SELECT data FROM blobs ORDER BY rowid ASC LIMIT 16"); err == nil {
		for rows.Next() {
			var data []byte
			if rows.Scan(&data) != nil || len(data) == 0 {
				continue
			}
			var doc map[string]any
			if json.Unmarshal(data, &doc) != nil {
				continue
			}
			if strings.EqualFold(asString(doc["role"]), "user") {
				if t := strings.TrimSpace(extractAnyText(doc["content"])); t != "" {
					meta.FirstMessage = t
					break
				}
			}
		}
		_ = rows.Close()
	}
	if rows, err := db.Query("SELECT data FROM blobs ORDER BY rowid DESC LIMIT 16"); err == nil {
		for rows.Next() {
			var data []byte
			if rows.Scan(&data) != nil || len(data) == 0 {
				continue
			}
			var doc map[string]any
			if json.Unmarshal(data, &doc) != nil {
				continue
			}
			role := strings.ToLower(asString(doc["role"]))
			if role != "user" && role != "assistant" && role != "tool" {
				continue
			}
			text := strings.TrimSpace(extractAnyText(doc["content"]))
			hasCalls := doc["tool_calls"] != nil && len(asSlice(doc["tool_calls"])) > 0
			switch role {
			case "user":
				if text != "" {
					meta.LastMessage = text
					meta.LastMessageRole = "user"
					meta.EndStatus = SessionStatusWaitingReply
					_ = rows.Close()
					return
				}
			case "assistant":
				if text != "" {
					meta.LastMessage = text
					meta.LastMessageRole = "assistant"
					if hasCalls {
						meta.EndStatus = SessionStatusToolPending
					} else {
						meta.EndStatus = SessionStatusCompleted
					}
					_ = rows.Close()
					return
				}
				if hasCalls {
					meta.LastMessage = "[Tool]"
					meta.LastMessageRole = "tool"
					meta.EndStatus = SessionStatusToolPending
					_ = rows.Close()
					return
				}
			case "tool":
				if text != "" {
					meta.LastMessage = text
					meta.LastMessageRole = "tool"
					meta.EndStatus = SessionStatusToolPending
					_ = rows.Close()
					return
				}
			}
		}
		_ = rows.Close()
	}
}

func decodeCursorMetaPayload(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var doc map[string]any
	if json.Unmarshal([]byte(trimmed), &doc) == nil {
		return doc
	}
	if decoded, err := hex.DecodeString(trimmed); err == nil {
		if json.Unmarshal(decoded, &doc) == nil {
			return doc
		}
	}
	return nil
}

func scanCursorTranscripts(env envscan.Environment, projectsDir string, cache *scanCache) []SessionMeta {
	projects, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	var results []SessionMeta
	for _, proj := range projects {
		if !proj.IsDir() {
			continue
		}
		transDir := filepath.Join(projectsDir, proj.Name(), "agent-transcripts")
		if _, err := os.Stat(transDir); err != nil {
			continue
		}
		_ = filepath.WalkDir(transDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext != ".jsonl" && ext != ".json" && ext != ".txt" && ext != ".md" {
				return nil
			}
			if info, ierr := d.Info(); ierr == nil {
				if cached, hit := cache.hit(env, path, info.Size(), info.ModTime().UnixMilli()); hit {
					results = append(results, cached)
					return nil
				}
			}
			if meta, ok := parseCursorTranscriptMeta(env, path, proj.Name()); ok {
				results = append(results, meta)
			}
			return nil
		})
	}
	return results
}

func parseCursorTranscriptMeta(env envscan.Environment, path, projSlug string) (SessionMeta, bool) {
	head, tail, err := readHeadTailLines(path, 15, 20)
	if err != nil || len(head) == 0 {
		return SessionMeta{}, false
	}
	sessionID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	title := ""
	lastMsg := ""
	lastRole := ""
	endStatus := ""
	ext := strings.ToLower(filepath.Ext(path))

	if ext == ".jsonl" {
		for _, line := range head {
			var rec map[string]any
			if json.Unmarshal([]byte(line), &rec) != nil {
				continue
			}
			if asString(rec["role"]) == "user" {
				msg := asMap(rec["message"])
				var t string
				if msg != nil {
					t = strings.TrimSpace(extractAnyText(msg["content"]))
				} else {
					t = strings.TrimSpace(extractAnyText(rec["content"]))
				}
				if t != "" {
					title = t
					break
				}
			}
		}
		for i := len(tail) - 1; i >= 0; i-- {
			var rec map[string]any
			if json.Unmarshal([]byte(tail[i]), &rec) != nil {
				continue
			}
			role := strings.ToLower(asString(rec["role"]))
			if role != "user" && role != "assistant" {
				continue
			}
			msg := asMap(rec["message"])
			var t string
			if msg != nil {
				t = strings.TrimSpace(extractAnyText(msg["content"]))
			} else {
				t = strings.TrimSpace(extractAnyText(rec["content"]))
			}
			if t != "" {
				lastMsg = t
				lastRole = role
				if role == "assistant" {
					endStatus = SessionStatusCompleted
				} else {
					endStatus = SessionStatusWaitingReply
				}
				break
			}
		}
	} else {
		for _, line := range head {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") && trimmed != "user:" && trimmed != "assistant:" {
				title = trimmed
				break
			}
		}
		for i := len(tail) - 1; i >= 0; i-- {
			trimmed := strings.TrimSpace(tail[i])
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") && trimmed != "user:" && trimmed != "assistant:" {
				lastMsg = trimmed
				break
			}
		}
	}

	meta := initSessionMeta(env, cursorAgentID, cursorAgentName, sessionID, "cursor-transcript")
	meta.Title = firstNonEmpty(title, projSlug)
	meta.Summary = firstNonEmpty(lastMsg, title)
	meta.FirstMessage = title
	meta.LastMessage = lastMsg
	meta.LastMessageRole = lastRole
	meta.EndStatus = endStatus
	meta.SourcePath = path
	fillFileMeta(&meta, path)
	return meta, true
}

func formatCursorVSCDBSource(dbPath, composerID string) string {
	return "cursor-vscdb:" + dbPath + ":" + composerID
}

func parseCursorVSCDBSource(source, expectedID string) (string, string, bool) {
	if !strings.HasPrefix(source, "cursor-vscdb:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(source, "cursor-vscdb:")
	if expectedID != "" {
		suffix := ":" + expectedID
		if strings.HasSuffix(rest, suffix) {
			return strings.TrimSuffix(rest, suffix), expectedID, true
		}
	}
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 || idx+1 >= len(rest) {
		return "", "", false
	}
	return rest[:idx], rest[idx+1:], true
}

func scanCursorVSCDB(env envscan.Environment, dbPath string, cache *scanCache) []SessionMeta {
	fileSize, fileMtime, ok := effectiveSQLiteStat(dbPath)
	if !ok {
		return nil
	}
	// 库文件及 WAL 均未变化时直接命中 SQLite 缓存，避免每次启动全表读取数百 MB 的 state.vscdb
	if cached, hit := cache.hitMulti(env, cursorAgentID, dbPath, fileSize, fileMtime); hit {
		return cached
	}

	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return cache.fallbackMulti(env, cursorAgentID, dbPath)
	}
	defer db.Close()

	if !sqliteTableExists(db, "cursorDiskKV") {
		return nil
	}

	rows, err := db.Query("SELECT key, value FROM cursorDiskKV WHERE key >= 'composerData:' AND key < 'composerData;' LIMIT 500")
	if err != nil {
		return cache.fallbackMulti(env, cursorAgentID, dbPath)
	}
	defer rows.Close()

	type pendingHeaderRef struct {
		resultIdx  int
		composerID string
		headers    []any
	}
	var results []SessionMeta
	var pendingHeaders []pendingHeaderRef
	for rows.Next() {
		var key string
		var rawVal []byte
		if rows.Scan(&key, &rawVal) != nil || len(rawVal) == 0 {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(rawVal, &doc) != nil {
			continue
		}
		composerID := strings.TrimPrefix(key, "composerData:")
		if id := strFromMap(doc, "composerId", "id"); id != "" {
			composerID = id
		}
		if composerID == "" {
			continue
		}
		title := strFromMap(doc, "name", "title", "subtitle")
		createdAt := parseTimestampMs(doc["createdAt"])
		updatedAt := parseTimestampMs(firstNonNil(doc["lastUpdatedAt"], doc["updatedAt"]))
		headers := asSlice(doc["fullConversationHeadersOnly"])
		conv := asSlice(doc["conversation"])
		msgCount := len(headers)
		if msgCount == 0 {
			msgCount = len(conv)
		}
		if title == "" && msgCount == 0 {
			continue
		}

		meta := initSessionMeta(env, cursorAgentID, cursorAgentName, composerID, "cursor-vscdb")
		meta.Title = title
		meta.Summary = title
		if len(conv) > 0 {
			for _, rawItem := range conv {
				b := asMap(rawItem)
				if b == nil {
					continue
				}
				if asInt64(b["type"]) == 1 || strings.EqualFold(asString(b["role"]), "user") {
					if t := strings.TrimSpace(firstNonEmpty(asString(b["text"]), extractAnyText(b["content"]))); t != "" {
						meta.FirstMessage = t
						break
					}
				}
			}
			for i := len(conv) - 1; i >= 0; i-- {
				b := asMap(conv[i])
				if b == nil {
					continue
				}
				role := "assistant"
				if asInt64(b["type"]) == 1 || strings.EqualFold(asString(b["role"]), "user") {
					role = "user"
				}
				if t := strings.TrimSpace(firstNonEmpty(asString(b["text"]), extractAnyText(b["content"]))); t != "" {
					meta.LastMessage = t
					meta.LastMessageRole = role
					if role == "assistant" {
						meta.EndStatus = SessionStatusCompleted
					} else {
						meta.EndStatus = SessionStatusWaitingReply
					}
					break
				}
			}
		} else if len(headers) > 0 {
			pendingHeaders = append(pendingHeaders, pendingHeaderRef{
				resultIdx:  len(results),
				composerID: composerID,
				headers:    headers,
			})
		}
		meta.CreatedAt = createdAt
		meta.LastActiveAt = updatedAt
		meta.MessageCount = msgCount
		meta.SourcePath = formatCursorVSCDBSource(dbPath, composerID)
		meta.SourceSize = fileSize
		meta.SourceMtime = fileMtime
		fillFileMeta(&meta, "")
		results = append(results, meta)
	}
	_ = rows.Close()

	// Release the outer rows cursor before querying bubbleId entries (openSQLiteReadOnly uses MaxOpenConns=1).
	if len(pendingHeaders) > 0 {
		bubbleKeys := make([]string, 0, len(pendingHeaders)*4)
		seenKey := make(map[string]bool, len(pendingHeaders)*4)
		addBubbleKey := func(k string) {
			if k != "" && !seenKey[k] {
				seenKey[k] = true
				bubbleKeys = append(bubbleKeys, k)
			}
		}
		for _, ref := range pendingHeaders {
			// Pick up to first 3 user headers and last 3 headers per session to avoid scanning huge conversations.
			addedFirst := 0
			for _, rawH := range ref.headers {
				h := asMap(rawH)
				if h == nil || asInt64(h["type"]) != 1 {
					continue
				}
				if bid := asString(h["bubbleId"]); bid != "" {
					addBubbleKey("bubbleId:" + ref.composerID + ":" + bid)
					addedFirst++
					if addedFirst >= 3 {
						break
					}
				}
			}
			addedLast := 0
			for i := len(ref.headers) - 1; i >= 0; i-- {
				h := asMap(ref.headers[i])
				if h == nil {
					continue
				}
				if bid := asString(h["bubbleId"]); bid != "" {
					addBubbleKey("bubbleId:" + ref.composerID + ":" + bid)
					addedLast++
					if addedLast >= 3 {
						break
					}
				}
			}
		}
		bubbles := make(map[string]map[string]any, len(bubbleKeys))
		for start := 0; start < len(bubbleKeys); start += 400 {
			end := start + 400
			if end > len(bubbleKeys) {
				end = len(bubbleKeys)
			}
			chunk := bubbleKeys[start:end]
			args := make([]any, len(chunk))
			for i, k := range chunk {
				args[i] = k
			}
			ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			bRows, berr := db.Query(`SELECT key, value FROM cursorDiskKV WHERE key IN (`+ph+`)`, args...)
			if berr != nil {
				continue
			}
			for bRows.Next() {
				var bk string
				var raw []byte
				if bRows.Scan(&bk, &raw) != nil || len(raw) == 0 {
					continue
				}
				var b map[string]any
				if json.Unmarshal(raw, &b) == nil {
					bubbles[bk] = b
				}
			}
			_ = bRows.Close()
		}
		for _, ref := range pendingHeaders {
			meta := &results[ref.resultIdx]
			for _, rawH := range ref.headers {
				h := asMap(rawH)
				if h == nil || asInt64(h["type"]) != 1 {
					continue
				}
				b := bubbles["bubbleId:"+ref.composerID+":"+asString(h["bubbleId"])]
				if b == nil {
					continue
				}
				if t := strings.TrimSpace(firstNonEmpty(asString(b["text"]), extractAnyText(b["content"]))); t != "" {
					meta.FirstMessage = oneLineSummary(t, summaryMaxRunes)
					break
				}
			}
			for i := len(ref.headers) - 1; i >= 0; i-- {
				h := asMap(ref.headers[i])
				if h == nil {
					continue
				}
				b := bubbles["bubbleId:"+ref.composerID+":"+asString(h["bubbleId"])]
				if b == nil {
					continue
				}
				role := "assistant"
				if asInt64(h["type"]) == 1 || asInt64(b["type"]) == 1 || strings.EqualFold(asString(b["role"]), "user") {
					role = "user"
				}
				if t := strings.TrimSpace(firstNonEmpty(asString(b["text"]), extractAnyText(b["content"]))); t != "" {
					meta.LastMessage = oneLineSummary(t, summaryMaxRunes)
					meta.LastMessageRole = role
					if role == "assistant" {
						meta.EndStatus = SessionStatusCompleted
					} else {
						meta.EndStatus = SessionStatusWaitingReply
					}
					break
				}
			}
		}
	}
	return results
}

// loadCursor 按来源格式分发加载 Cursor 会话详情
func loadCursor(meta SessionMeta) (SessionDetail, error) {
	if dbPath, composerID, ok := parseCursorVSCDBSource(meta.SourcePath, meta.SessionID); ok {
		return loadCursorVSCDB(meta, dbPath, composerID)
	}
	if meta.Format == "cursor-storedb" || strings.EqualFold(filepath.Base(meta.SourcePath), "store.db") {
		return loadCursorStoreDB(meta)
	}
	return loadCursorTranscript(meta)
}

func loadCursorStoreDB(meta SessionMeta) (SessionDetail, error) {
	db, err := openSQLiteReadOnly(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}
	defer db.Close()

	if !sqliteTableExists(db, "blobs") {
		return finalizeSessionDetail(meta, nil), nil
	}

	rows, err := db.Query("SELECT id, data FROM blobs ORDER BY rowid ASC")
	if err != nil {
		return SessionDetail{}, err
	}
	defer rows.Close()

	var messages []SessionMessage
	for rows.Next() {
		var blobID string
		var data []byte
		if rows.Scan(&blobID, &data) != nil || len(data) == 0 {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(data, &doc) != nil {
			continue
		}
		role := strings.ToLower(asString(doc["role"]))
		if role != "user" && role != "assistant" && role != "tool" && role != "system" {
			continue
		}
		text := strings.TrimSpace(extractAnyText(doc["content"]))
		var blocks []SessionBlock
		if text != "" {
			if role == "tool" {
				blocks = append(blocks, buildToolResultBlock(asString(doc["tool_call_id"]), "ok", text, 0))
			} else {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
			}
		}
		if tc := doc["tool_calls"]; tc != nil {
			blocks = append(blocks, parseOpenAIToolCalls(cursorAgentID, tc)...)
		}
		if len(blocks) == 0 {
			continue
		}
		messages = append(messages, SessionMessage{
			ID:        blobID,
			Role:      role,
			Timestamp: parseTimestampMs(doc["timestamp"]),
			Injected:  role == "system",
			Blocks:    blocks,
		})
	}
	return finalizeSessionDetail(meta, messages), nil
}

func loadCursorTranscript(meta SessionMeta) (SessionDetail, error) {
	ext := strings.ToLower(filepath.Ext(meta.SourcePath))
	if ext == ".jsonl" {
		var messages []SessionMessage
		err := readJSONLLines(meta.SourcePath, func(line []byte) error {
			var rec map[string]any
			if json.Unmarshal(line, &rec) != nil {
				return nil
			}
			role := strings.ToLower(asString(rec["role"]))
			if role == "" {
				role = "assistant"
			}
			var content any = rec["content"]
			if msgObj := asMap(rec["message"]); msgObj != nil {
				content = msgObj["content"]
			}
			text := strings.TrimSpace(extractAnyText(content))
			if text == "" {
				return nil
			}
			messages = append(messages, SessionMessage{
				Role:      role,
				Timestamp: parseTimestampMs(rec["timestamp"]),
				Injected:  role == "system",
				Blocks:    []SessionBlock{{Type: BlockText, Text: text}},
			})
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
	if ext == ".json" {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) == nil {
			if arr := asSlice(doc["messages"]); len(arr) > 0 {
				var messages []SessionMessage
				for _, item := range arr {
					m := asMap(item)
					if m == nil {
						continue
					}
					role := firstNonEmpty(strings.ToLower(asString(m["role"])), "assistant")
					if t := strings.TrimSpace(extractAnyText(m["content"])); t != "" {
						messages = append(messages, SessionMessage{
							Role:      role,
							Timestamp: parseTimestampMs(m["timestamp"]),
							Blocks:    []SessionBlock{{Type: BlockText, Text: t}},
						})
					}
				}
				return finalizeSessionDetail(meta, messages), nil
			}
		}
	}

	// 纯文本或 Markdown transcript 解析 user:/assistant: 分段
	var messages []SessionMessage
	lines := strings.Split(string(raw), "\n")
	curRole := "user"
	var curBuf []string
	flush := func() {
		body := strings.TrimSpace(strings.Join(curBuf, "\n"))
		if body != "" {
			messages = append(messages, SessionMessage{
				Role:   curRole,
				Blocks: []SessionBlock{{Type: BlockText, Text: body}},
			})
		}
		curBuf = nil
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.EqualFold(trimmed, "user:") || strings.EqualFold(trimmed, "## user"):
			flush()
			curRole = "user"
		case strings.EqualFold(trimmed, "assistant:") || strings.EqualFold(trimmed, "## assistant"):
			flush()
			curRole = "assistant"
		default:
			curBuf = append(curBuf, line)
		}
	}
	flush()
	return finalizeSessionDetail(meta, messages), nil
}

func loadCursorVSCDB(meta SessionMeta, dbPath, composerID string) (SessionDetail, error) {
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return SessionDetail{}, fmt.Errorf("打开 Cursor state.vscdb 失败: %w", err)
	}
	defer db.Close()

	if !sqliteTableExists(db, "cursorDiskKV") {
		return finalizeSessionDetail(meta, nil), nil
	}

	var rawComposer []byte
	if err := db.QueryRow("SELECT value FROM cursorDiskKV WHERE key = ?", "composerData:"+composerID).Scan(&rawComposer); err != nil {
		return SessionDetail{}, err
	}
	var doc map[string]any
	if err := json.Unmarshal(rawComposer, &doc); err != nil {
		return SessionDetail{}, err
	}

	var messages []SessionMessage
	// 优先按 fullConversationHeadersOnly 的顺序批量读取 bubbleId:<composerId>:<bubbleId>
	if headers := asSlice(doc["fullConversationHeadersOnly"]); len(headers) > 0 {
		type bubbleRef struct {
			id  string
			key string
		}
		refs := make([]bubbleRef, 0, len(headers))
		keys := make([]string, 0, len(headers))
		for _, rawHdr := range headers {
			hdr := asMap(rawHdr)
			if hdr == nil {
				continue
			}
			bubbleID := asString(hdr["bubbleId"])
			if bubbleID == "" {
				continue
			}
			key := "bubbleId:" + composerID + ":" + bubbleID
			refs = append(refs, bubbleRef{id: bubbleID, key: key})
			keys = append(keys, key)
		}
		if byKey, qerr := loadCursorKVBatch(db, keys); qerr == nil {
			for _, ref := range refs {
				rawBubble, ok := byKey[ref.key]
				if !ok {
					continue
				}
				var bubble map[string]any
				if json.Unmarshal(rawBubble, &bubble) != nil {
					continue
				}
				if msg, ok := parseCursorBubble(ref.id, bubble); ok {
					messages = append(messages, msg)
				}
			}
		}
	} else if conv := asSlice(doc["conversation"]); len(conv) > 0 {
		for _, rawItem := range conv {
			if bubble := asMap(rawItem); bubble != nil {
				if msg, ok := parseCursorBubble(asString(bubble["bubbleId"]), bubble); ok {
					messages = append(messages, msg)
				}
			}
		}
	} else {
		// 兜底：利用 B-Tree 前缀范围读取 bubbleId:<composerId>:*
		prefix := "bubbleId:" + composerID + ":"
		upperBound := prefix[:len(prefix)-1] + ";"
		rows, err := db.Query("SELECT key, value FROM cursorDiskKV WHERE key >= ? AND key < ?", prefix, upperBound)
		if err == nil {
			type bItem struct {
				ts  int64
				key string
				msg SessionMessage
			}
			var items []bItem
			for rows.Next() {
				var k string
				var v []byte
				if rows.Scan(&k, &v) != nil {
					continue
				}
				var bubble map[string]any
				if json.Unmarshal(v, &bubble) != nil {
					continue
				}
				bid := strings.TrimPrefix(k, "bubbleId:"+composerID+":")
				if msg, ok := parseCursorBubble(bid, bubble); ok {
					items = append(items, bItem{ts: msg.Timestamp, key: k, msg: msg})
				}
			}
			_ = rows.Close()
			sort.Slice(items, func(i, j int) bool {
				if items[i].ts != items[j].ts {
					return items[i].ts < items[j].ts
				}
				return items[i].key < items[j].key
			})
			for _, it := range items {
				messages = append(messages, it.msg)
			}
		}
	}

	return finalizeSessionDetail(meta, messages), nil
}

func parseCursorBubble(bubbleID string, bubble map[string]any) (SessionMessage, bool) {
	role := "assistant"
	if asInt64(bubble["type"]) == 1 || strings.EqualFold(asString(bubble["role"]), "user") {
		role = "user"
	}

	var blocks []SessionBlock
	if thinkingObj := asMap(bubble["thinking"]); thinkingObj != nil {
		if t := strings.TrimSpace(asString(thinkingObj["text"])); t != "" {
			blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
		}
	} else if t := strings.TrimSpace(asString(bubble["thinking"])); t != "" {
		blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
	}

	if text := strings.TrimSpace(firstNonEmpty(asString(bubble["text"]), extractAnyText(bubble["content"]))); text != "" {
		blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
	}

	if toolData := asMap(bubble["toolFormerData"]); toolData != nil {
		name := firstNonEmpty(asString(toolData["name"]), "tool")
		callID := firstNonEmpty(asString(toolData["toolCallId"]), bubbleID)
		blocks = append(blocks, buildToolCallBlock(cursorAgentID, callID, name, "", toolData["rawArgs"]))
		if res := firstNonEmpty(asString(toolData["result"]), asString(toolData["output"])); res != "" {
			blocks = append(blocks, buildToolResultBlock(callID, asString(toolData["status"]), res, 0))
		}
	}

	if len(blocks) == 0 {
		return SessionMessage{}, false
	}

	ts := parseTimestampMs(firstNonNil(bubble["createdAt"], bubble["timestamp"]))
	return SessionMessage{
		ID:        bubbleID,
		Role:      role,
		Timestamp: ts,
		Blocks:    blocks,
	}, true
}

// loadCursorKVBatch 按每批至多 500 个键通过 IN 查询批量读取 cursorDiskKV，消除 N+1 逐条查询。
func loadCursorKVBatch(db *sql.DB, keys []string) (map[string][]byte, error) {
	result := make(map[string][]byte, len(keys))
	if db == nil || len(keys) == 0 {
		return result, nil
	}
	unique := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		unique = append(unique, k)
	}
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := start + chunkSize
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		args := make([]any, len(chunk))
		for i, k := range chunk {
			args[i] = k
		}
		query := "SELECT key, value FROM cursorDiskKV WHERE key IN (" + strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",") + ")"
		rows, err := db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k string
			var v []byte
			if err := rows.Scan(&k, &v); err != nil {
				_ = rows.Close()
				return nil, err
			}
			result[k] = bytes.Clone(v)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return result, nil
}
