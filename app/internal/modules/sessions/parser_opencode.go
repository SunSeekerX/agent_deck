package sessions

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agent_deck/internal/core/env"
)

const (
	opencodeAgentID   = "opencode"
	opencodeAgentName = "OpenCode"
)

// scanOpenCode 扫描 OpenCode SQLite（V1/V2）与传统 JSON 存储目录并按 ID 去重
func scanOpenCode(env envscan.Environment) []SessionMeta {
	return scanOpenCodeCached(env, nil)
}

func scanOpenCodeCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	baseDirs := opencodeBaseDirs(env)
	var (
		sqliteSessions []SessionMeta
		jsonSessions   []SessionMeta
		seenDB         = make(map[string]bool)
	)

	for _, baseDir := range baseDirs {
		dbPath := filepath.Join(baseDir, "opencode.db")
		if !seenDB[dbPath] {
			seenDB[dbPath] = true
			sqliteSessions = append(sqliteSessions, scanOpenCodeSQLite(env, dbPath, cache)...)
		}
		jsonSessions = append(jsonSessions, scanOpenCodeJSON(env, filepath.Join(baseDir, "storage"), cache)...)
	}

	if len(sqliteSessions) == 0 {
		return jsonSessions
	}
	if len(jsonSessions) == 0 {
		return sqliteSessions
	}

	seenIDs := make(map[string]bool, len(sqliteSessions))
	merged := make([]SessionMeta, 0, len(sqliteSessions)+len(jsonSessions))
	for _, s := range sqliteSessions {
		if !seenIDs[s.SessionID] {
			seenIDs[s.SessionID] = true
			merged = append(merged, s)
		}
	}
	for _, s := range jsonSessions {
		if !seenIDs[s.SessionID] {
			seenIDs[s.SessionID] = true
			merged = append(merged, s)
		}
	}
	return merged
}

func opencodeBaseDirs(env envscan.Environment) []string {
	var dirs []string
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		for _, exist := range dirs {
			if strings.EqualFold(exist, clean) {
				return
			}
		}
		dirs = append(dirs, clean)
	}
	add(env.JoinXDGData("opencode"))
	add(env.JoinHome(".local", "share", "opencode"))
	return dirs
}

func formatOpenCodeSQLiteSource(dbPath, sessionID string) string {
	return "sqlite:" + dbPath + ":" + sessionID
}

func parseOpenCodeSQLiteSource(source, expectedSessionID string) (string, string, bool) {
	if !strings.HasPrefix(source, "sqlite:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(source, "sqlite:")
	if expectedSessionID != "" {
		suffix := ":" + expectedSessionID
		if strings.HasSuffix(rest, suffix) {
			return strings.TrimSuffix(rest, suffix), expectedSessionID, true
		}
	}
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 || idx+1 >= len(rest) {
		return "", "", false
	}
	return rest[:idx], rest[idx+1:], true
}

type openCodeSQLiteSpec struct {
	AgentID       string
	AgentName     string
	FormatPrefix  string
	ResumePrefix  string
	FilterDeleted bool
	OrderSequence bool
}

var openCodeDefaultSQLiteSpec = openCodeSQLiteSpec{
	AgentID:      opencodeAgentID,
	AgentName:    opencodeAgentName,
	FormatPrefix: "opencode-sqlite",
	ResumePrefix: "opencode -s ",
}

func scanOpenCodeSQLite(env envscan.Environment, dbPath string, cache *scanCache) []SessionMeta {
	return scanOpenCodeSQLiteWithSpec(env, dbPath, openCodeDefaultSQLiteSpec, cache)
}

func scanOpenCodeSQLiteWithSpec(env envscan.Environment, dbPath string, spec openCodeSQLiteSpec, cache *scanCache) []SessionMeta {
	fileSize, fileMtime, ok := effectiveSQLiteStat(dbPath)
	if !ok {
		return nil
	}
	if cached, hit := cache.hitMulti(env, spec.AgentID, dbPath, fileSize, fileMtime); hit {
		return cached
	}

	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return cache.fallbackMulti(env, spec.AgentID, dbPath)
	}
	defer db.Close()

	isV2 := sqliteTableExists(db, "session_v2") && sqliteTableExists(db, "session_message")
	if isV2 {
		return scanOpenCodeSQLiteV2WithSpec(env, db, dbPath, spec, fileSize, fileMtime)
	}
	if sqliteTableExists(db, "session") {
		return scanOpenCodeSQLiteV1WithSpec(env, db, dbPath, spec, fileSize, fileMtime)
	}
	return nil
}

func scanOpenCodeSQLiteV1WithSpec(env envscan.Environment, db *sql.DB, dbPath string, spec openCodeSQLiteSpec, fileSize, fileMtime int64) []SessionMeta {
	cols := sqliteTableColumns(db, "session")
	titleExpr := "''"
	if cols["title"] {
		titleExpr = "COALESCE(title, '')"
	}
	dirExpr := "''"
	if cols["directory"] {
		dirExpr = "COALESCE(directory, '')"
	}
	createdExpr := "0"
	if cols["time_created"] {
		createdExpr = "COALESCE(time_created, 0)"
	}
	updatedExpr := "0"
	if cols["time_updated"] {
		updatedExpr = "COALESCE(time_updated, 0)"
	}
	whereClause := ""
	if spec.FilterDeleted && cols["time_deleted"] {
		whereClause = " WHERE time_deleted IS NULL"
	}
	query := fmt.Sprintf(
		"SELECT id, %s, %s, %s, %s FROM session%s ORDER BY %s DESC",
		titleExpr, dirExpr, createdExpr, updatedExpr, whereClause, updatedExpr,
	)
	rows, err := db.Query(query)
	if err != nil {
		return nil
	}
	list := collectOpenCodeSQLiteRowsWithSpec(env, rows, dbPath, spec, spec.FormatPrefix+"-v1", fileSize, fileMtime)
	_ = rows.Close()
	enrichOpenCodeSQLiteV1PreviewsWithSpec(db, list, spec)
	return list
}

func scanOpenCodeSQLiteV2WithSpec(env envscan.Environment, db *sql.DB, dbPath string, spec openCodeSQLiteSpec, fileSize, fileMtime int64) []SessionMeta {
	rows, err := db.Query(
		`SELECT s.id,
		        COALESCE(s.title, ''),
		        COALESCE(s.directory, ''),
		        COALESCE(s.time_created, 0),
		        MAX(COALESCE(s.time_updated, 0), COALESCE(MAX(m.time_updated), COALESCE(s.time_updated, 0))) AS last_active_at
		 FROM session_v2 s
		 LEFT JOIN session_message m ON m.session_id = s.id
		 GROUP BY s.id
		 ORDER BY last_active_at DESC`,
	)
	if err != nil {
		return nil
	}
	sessions := collectOpenCodeSQLiteRowsWithSpec(env, rows, dbPath, spec, spec.FormatPrefix+"-v2", fileSize, fileMtime)
	_ = rows.Close()
	enrichOpenCodeSQLiteV2PreviewsWithSpec(db, sessions, spec)

	// 兼容 V1/V2 混合库：将迁移截止之后仍在 V1 更新的会话合并进来
	if sqliteTableExists(db, "session") {
		cutoff := getOpenCodeV2Cutoff(db)
		v1Rows, err := db.Query(
			`SELECT id, COALESCE(title, ''), COALESCE(directory, ''), COALESCE(time_created, 0), COALESCE(time_updated, 0)
			 FROM session WHERE COALESCE(time_updated, 0) > ? ORDER BY time_updated DESC`,
			cutoff,
		)
		if err == nil {
			v1List := collectOpenCodeSQLiteRowsWithSpec(env, v1Rows, dbPath, spec, spec.FormatPrefix+"-v1", fileSize, fileMtime)
			_ = v1Rows.Close()
			enrichOpenCodeSQLiteV1PreviewsWithSpec(db, v1List, spec)

			byID := make(map[string]int, len(sessions))
			for i, s := range sessions {
				byID[s.SessionID] = i
			}
			for _, v1 := range v1List {
				if idx, ok := byID[v1.SessionID]; ok {
					if v1.LastActiveAt > sessions[idx].LastActiveAt {
						if v1.Title == "" && sessions[idx].Title != "" {
							v1.Title = sessions[idx].Title
						}
						sessions[idx] = v1
					}
				} else {
					byID[v1.SessionID] = len(sessions)
					sessions = append(sessions, v1)
				}
			}
		}
	}
	return sessions
}

func enrichOpenCodeSQLiteV2PreviewsWithSpec(db *sql.DB, list []SessionMeta, spec openCodeSQLiteSpec) {
	if db == nil || len(list) == 0 || !sqliteTableExists(db, "session_message") {
		return
	}
	idxByID := make(map[string]int, len(list))
	for i := range list {
		idxByID[list[i].SessionID] = i
	}

	type rawMsg struct {
		sessID  string
		msgID   string
		msgType string
		data    string
		isFirst bool
		isLast  bool
	}
	rows, err := db.Query(`
		WITH ranked AS (
			SELECT session_id, id, type, COALESCE(data, '') AS data,
			       ROW_NUMBER() OVER (PARTITION BY session_id, CASE WHEN type = 'user' THEN 1 ELSE 0 END ORDER BY seq ASC, rowid ASC) AS rn_user,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY seq DESC, rowid DESC) AS rn_last
			FROM session_message
			WHERE type IN ('user', 'assistant')
		)
		SELECT session_id, id, type, data,
		       CASE WHEN type = 'user' AND rn_user = 1 THEN 1 ELSE 0 END AS is_first,
		       CASE WHEN rn_last = 1 THEN 1 ELSE 0 END AS is_last
		FROM ranked
		WHERE (type = 'user' AND rn_user = 1) OR rn_last = 1
	`)
	if err != nil {
		return
	}
	var picked []rawMsg
	var partMsgIDs []string
	seenPartID := make(map[string]bool)
	for rows.Next() {
		var r rawMsg
		var fInt, lInt int
		if rows.Scan(&r.sessID, &r.msgID, &r.msgType, &r.data, &fInt, &lInt) != nil {
			continue
		}
		if _, ok := idxByID[r.sessID]; !ok {
			continue
		}
		r.isFirst = fInt == 1
		r.isLast = lInt == 1
		picked = append(picked, r)
		if r.msgType == "assistant" && r.msgID != "" && !seenPartID[r.msgID] {
			seenPartID[r.msgID] = true
			partMsgIDs = append(partMsgIDs, r.msgID)
		}
	}
	_ = rows.Close()
	if len(picked) == 0 {
		return
	}

	splitParts := make(map[string][]map[string]any)
	if len(partMsgIDs) > 0 && sqliteTableExists(db, "session_part") {
		for start := 0; start < len(partMsgIDs); start += 400 {
			end := start + 400
			if end > len(partMsgIDs) {
				end = len(partMsgIDs)
			}
			chunk := partMsgIDs[start:end]
			args := make([]any, len(chunk))
			for i, id := range chunk {
				args[i] = id
			}
			ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			pRows, perr := db.Query(
				`SELECT message_id, type, COALESCE(data, '') FROM session_part WHERE message_id IN (`+ph+`) ORDER BY message_id ASC, ordinal ASC`,
				args...,
			)
			if perr != nil {
				continue
			}
			for pRows.Next() {
				var msgID, pType, rawData string
				if pRows.Scan(&msgID, &pType, &rawData) != nil {
					continue
				}
				var part map[string]any
				if json.Unmarshal([]byte(rawData), &part) == nil {
					part["type"] = pType
					splitParts[msgID] = append(splitParts[msgID], part)
				}
			}
			_ = pRows.Close()
		}
	}

	buildV2Msg := func(r rawMsg) (SessionMessage, bool) {
		var info map[string]any
		if json.Unmarshal([]byte(r.data), &info) != nil {
			return SessionMessage{}, false
		}
		var parts []map[string]any
		if r.msgType == "user" && asString(info["text"]) != "" {
			parts = append(parts, map[string]any{"type": "text", "text": asString(info["text"])})
		} else if items := asSlice(info["content"]); len(items) > 0 {
			for _, rawItem := range items {
				if p := asMap(rawItem); p != nil {
					parts = append(parts, p)
				}
			}
		} else if r.msgType == "user" && asString(info["content"]) != "" {
			parts = append(parts, map[string]any{"type": "text", "text": asString(info["content"])})
		} else if asString(info["text"]) != "" {
			parts = append(parts, map[string]any{"type": "text", "text": asString(info["text"])})
		}
		if r.msgType == "assistant" && len(splitParts[r.msgID]) > 0 {
			combined := make([]map[string]any, 0, len(splitParts[r.msgID])+len(parts))
			combined = append(combined, splitParts[r.msgID]...)
			combined = append(combined, parts...)
			parts = combined
		}
		msg := buildOpenCodeMessageForAgent(spec.AgentID, r.msgType, r.msgID, 0, info, parts)
		return msg, len(msg.Blocks) > 0
	}

	msgsBySess := make(map[string][]SessionMessage, len(list))
	// Ensure first-user messages precede last messages per session.
	for _, r := range picked {
		if !r.isFirst {
			continue
		}
		if msg, ok := buildV2Msg(r); ok {
			msgsBySess[r.sessID] = append(msgsBySess[r.sessID], msg)
		}
	}
	for _, r := range picked {
		if !r.isLast || r.isFirst {
			continue
		}
		if msg, ok := buildV2Msg(r); ok {
			msgsBySess[r.sessID] = append(msgsBySess[r.sessID], msg)
		}
	}
	for sessID, msgs := range msgsBySess {
		if idx, ok := idxByID[sessID]; ok && len(msgs) > 0 {
			enrichMetaPreviewFromMessages(&list[idx], msgs)
		}
	}
}

func enrichOpenCodeSQLiteV1PreviewsWithSpec(db *sql.DB, list []SessionMeta, spec openCodeSQLiteSpec) {
	if db == nil || len(list) == 0 || !sqliteTableExists(db, "message") {
		return
	}
	idxByID := make(map[string]int, len(list))
	for i := range list {
		idxByID[list[i].SessionID] = i
	}
	type rawV1 struct {
		sessID string
		msgID  string
		data   string
		rnAsc  int
		rnDesc int
	}
	orderAsc := "COALESCE(time_created, 0) ASC, id ASC"
	orderDesc := "COALESCE(time_created, 0) DESC, id DESC"
	if spec.OrderSequence && sqliteColumnExists(db, "message", "sequence") {
		orderAsc = "CASE WHEN sequence IS NULL THEN 1 ELSE 0 END ASC, sequence ASC, COALESCE(time_created, 0) ASC, rowid ASC"
		orderDesc = "CASE WHEN sequence IS NULL THEN 1 ELSE 0 END DESC, sequence DESC, COALESCE(time_created, 0) DESC, rowid DESC"
	}
	rows, err := db.Query(`
		WITH ranked AS (
			SELECT session_id, id, COALESCE(data, '') AS data,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY ` + orderAsc + `) AS rn_asc,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY ` + orderDesc + `) AS rn_desc
			FROM message
		)
		SELECT session_id, id, data, rn_asc, rn_desc
		FROM ranked
		WHERE rn_asc <= 4 OR rn_desc <= 2
		ORDER BY session_id ASC, rn_asc ASC
	`)
	if err != nil {
		return
	}
	var picked []rawV1
	var msgIDs []string
	seenID := make(map[string]bool)
	for rows.Next() {
		var r rawV1
		if rows.Scan(&r.sessID, &r.msgID, &r.data, &r.rnAsc, &r.rnDesc) != nil {
			continue
		}
		if _, ok := idxByID[r.sessID]; !ok {
			continue
		}
		picked = append(picked, r)
		if r.msgID != "" && !seenID[r.msgID] {
			seenID[r.msgID] = true
			msgIDs = append(msgIDs, r.msgID)
		}
	}
	_ = rows.Close()
	if len(picked) == 0 {
		return
	}
	partsMap := make(map[string][]map[string]any)
	if len(msgIDs) > 0 && sqliteTableExists(db, "part") {
		partOrder := "COALESCE(time_created, 0) ASC, id ASC"
		if spec.OrderSequence && sqliteColumnExists(db, "part", "sequence") {
			partOrder = "sequence IS NULL, sequence ASC, COALESCE(time_created, 0) ASC, id ASC"
		}
		for start := 0; start < len(msgIDs); start += 400 {
			end := start + 400
			if end > len(msgIDs) {
				end = len(msgIDs)
			}
			chunk := msgIDs[start:end]
			args := make([]any, len(chunk))
			for i, id := range chunk {
				args[i] = id
			}
			ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			pRows, perr := db.Query(
				`SELECT message_id, COALESCE(data, '') FROM part WHERE message_id IN (`+ph+`) ORDER BY `+partOrder,
				args...,
			)
			if perr != nil {
				continue
			}
			for pRows.Next() {
				var msgID, rawData string
				if pRows.Scan(&msgID, &rawData) != nil {
					continue
				}
				var part map[string]any
				if json.Unmarshal([]byte(rawData), &part) == nil {
					partsMap[msgID] = append(partsMap[msgID], part)
				}
			}
			_ = pRows.Close()
		}
	}
	msgsBySess := make(map[string][]SessionMessage, len(list))
	for _, r := range picked {
		var info map[string]any
		if json.Unmarshal([]byte(r.data), &info) != nil {
			continue
		}
		role := firstNonEmpty(asString(info["role"]), "assistant")
		msg := buildOpenCodeMessageForAgent(spec.AgentID, role, r.msgID, 0, info, partsMap[r.msgID])
		if len(msg.Blocks) > 0 {
			msgsBySess[r.sessID] = append(msgsBySess[r.sessID], msg)
		}
	}
	for sessID, msgs := range msgsBySess {
		if idx, ok := idxByID[sessID]; ok && len(msgs) > 0 {
			enrichMetaPreviewFromMessages(&list[idx], msgs)
		}
	}
}

func getOpenCodeV2Cutoff(db *sql.DB) int64 {
	if !sqliteTableExists(db, "kv") {
		return 0
	}
	var rawVal string
	var ts int64
	err := db.QueryRow(
		`SELECT COALESCE(value, ''), MAX(COALESCE(time_created, 0), COALESCE(time_updated, 0))
		 FROM kv WHERE key = 'migration.v1-v2'`,
	).Scan(&rawVal, &ts)
	if err != nil {
		return 0
	}
	var payload map[string]any
	if json.Unmarshal([]byte(rawVal), &payload) == nil && asString(payload["phase"]) == "completed" {
		return ts
	}
	return 0
}

func collectOpenCodeSQLiteRowsWithSpec(env envscan.Environment, rows *sql.Rows, dbPath string, spec openCodeSQLiteSpec, format string, fileSize, fileMtime int64) []SessionMeta {
	var list []SessionMeta
	for rows.Next() {
		var (
			id      string
			title   string
			dir     string
			created int64
			updated int64
		)
		if err := rows.Scan(&id, &title, &dir, &created, &updated); err != nil {
			continue
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		meta := initSessionMeta(env, spec.AgentID, spec.AgentName, id, format)
		meta.Title = strings.TrimSpace(title)
		meta.Summary = meta.Title
		meta.ProjectDir = strings.TrimSpace(dir)
		meta.CreatedAt = normalizeUnixMs(created)
		meta.LastActiveAt = normalizeUnixMs(updated)
		meta.SourcePath = formatOpenCodeSQLiteSource(dbPath, id)
		meta.SourceSize = fileSize
		meta.SourceMtime = fileMtime
		if spec.ResumePrefix != "" {
			meta.ResumeCommand = spec.ResumePrefix + QuoteShellArg(env, id)
		}
		fillFileMeta(&meta, "")
		list = append(list, meta)
	}
	return list
}

func scanOpenCodeJSON(env envscan.Environment, storageDir string, cache *scanCache) []SessionMeta {
	sessionDir := filepath.Join(storageDir, "session")
	if _, err := os.Stat(sessionDir); err != nil {
		return nil
	}

	var results []SessionMeta
	_ = filepath.WalkDir(sessionDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".json") {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			if cached, hit := cache.hit(env, path, info.Size(), info.ModTime().UnixMilli()); hit {
				results = append(results, cached)
				return nil
			}
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			return nil
		}
		id := strings.TrimSpace(asString(doc["id"]))
		if id == "" {
			return nil
		}
		timeObj := asMap(doc["time"])
		created := parseTimestampMs(doc["time_created"])
		updated := parseTimestampMs(doc["time_updated"])
		if timeObj != nil {
			if created == 0 {
				created = parseTimestampMs(timeObj["created"])
			}
			if updated == 0 {
				updated = parseTimestampMs(timeObj["updated"])
			}
		}

		meta := initSessionMeta(env, opencodeAgentID, opencodeAgentName, id, "opencode-json")
		meta.Title = strings.TrimSpace(asString(doc["title"]))
		meta.Summary = meta.Title
		meta.ProjectDir = strings.TrimSpace(asString(doc["directory"]))
		meta.CreatedAt = created
		meta.LastActiveAt = updated
		// SourcePath 指向会话 JSON 文件本身，加载时通过父级 storage/message/<id> 读取正文
		meta.SourcePath = path
		meta.ResumeCommand = "opencode -s " + QuoteShellArg(env, id)
		enrichOpenCodeJSONPreview(storageDir, id, &meta)
		fillFileMeta(&meta, path)
		results = append(results, meta)
		return nil
	})
	return results
}

func enrichOpenCodeJSONPreview(storageRoot, sessionID string, meta *SessionMeta) {
	if storageRoot == "" || sessionID == "" || meta == nil {
		return
	}
	msgDir := filepath.Join(storageRoot, "message", sessionID)
	entries, err := os.ReadDir(msgDir)
	if err != nil || len(entries) == 0 {
		return
	}
	type previewEntry struct {
		id      string
		role    string
		created int64
		file    string
	}
	items := make([]previewEntry, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(msgDir, e.Name()))
		if err != nil {
			continue
		}
		var info struct {
			ID   string `json:"id"`
			Role string `json:"role"`
			Time struct {
				Created json.RawMessage `json:"created"`
			} `json:"time"`
		}
		if json.Unmarshal(raw, &info) != nil {
			continue
		}
		id := info.ID
		if id == "" {
			continue
		}
		var rawCreated any
		_ = json.Unmarshal(info.Time.Created, &rawCreated)
		items = append(items, previewEntry{
			id: id, role: firstNonEmpty(info.Role, "assistant"), created: parseTimestampMs(rawCreated), file: e.Name(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].created != items[j].created {
			return items[i].created < items[j].created
		}
		return items[i].id < items[j].id
	})
	loaded := make(map[string]SessionMessage)
	loadMessage := func(item previewEntry) SessionMessage {
		if msg, ok := loaded[item.id]; ok {
			return msg
		}
		raw, err := os.ReadFile(filepath.Join(msgDir, item.file))
		if err != nil {
			return SessionMessage{}
		}
		var info map[string]any
		if json.Unmarshal(raw, &info) != nil {
			return SessionMessage{}
		}
		var parts []map[string]any
		partDir := filepath.Join(storageRoot, "part", item.id)
		if partEntries, err := os.ReadDir(partDir); err == nil {
			for _, entry := range partEntries {
				if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
					continue
				}
				if raw, err := os.ReadFile(filepath.Join(partDir, entry.Name())); err == nil {
					var part map[string]any
					if json.Unmarshal(raw, &part) == nil {
						parts = append(parts, part)
					}
				}
			}
		}
		msg := buildOpenCodeMessage(item.role, item.id, item.created, info, parts)
		loaded[item.id] = msg
		return msg
	}
	var messages []SessionMessage
	for _, item := range items {
		if item.role != "user" {
			continue
		}
		msg := loadMessage(item)
		if strings.TrimSpace(extractMessagePrimaryText(msg)) != "" {
			messages = append(messages, msg)
			break
		}
	}
	var tail []SessionMessage
	hasText, hasStatus := false, false
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].role == "system" {
			continue
		}
		msg := loadMessage(items[i])
		if len(msg.Blocks) == 0 && msg.Meta == nil {
			continue
		}
		tail = append(tail, msg)
		hasText = hasText || strings.TrimSpace(extractMessagePrimaryText(msg)) != ""
		hasStatus = hasStatus || inferMessageEndStatus(msg) != SessionStatusUnknown
		if hasText && hasStatus {
			break
		}
	}
	for i := len(tail) - 1; i >= 0; i-- {
		messages = append(messages, tail[i])
	}
	enrichMetaPreviewFromMessages(meta, messages)
}

// loadOpenCode 从 SQLite（V1/V2 自动识别）或传统 JSON 存储加载完整会话消息
func loadOpenCode(meta SessionMeta) (SessionDetail, error) {
	if dbPath, sessionID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID); ok {
		return loadOpenCodeSQLite(meta, dbPath, sessionID)
	}
	return loadOpenCodeJSON(meta)
}

func loadOpenCodeSQLite(meta SessionMeta, dbPath, sessionID string) (SessionDetail, error) {
	return loadOpenCodeSQLiteWithSpec(meta, dbPath, sessionID, openCodeDefaultSQLiteSpec)
}

func loadOpenCodeSQLiteWithSpec(meta SessionMeta, dbPath, sessionID string, spec openCodeSQLiteSpec) (SessionDetail, error) {
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return SessionDetail{}, fmt.Errorf("打开 %s 数据库失败: %w", firstNonEmpty(spec.AgentName, opencodeAgentName), err)
	}
	defer db.Close()

	hasV2 := sqliteTableExists(db, "session_v2") && sqliteTableExists(db, "session_message")
	if !hasV2 {
		msgs, err := loadOpenCodeSQLiteV1MessagesWithSpec(db, sessionID, spec)
		if err != nil {
			return SessionDetail{}, err
		}
		return finalizeSessionDetail(meta, msgs), nil
	}

	var inV2 int
	_ = db.QueryRow("SELECT EXISTS(SELECT 1 FROM session_v2 WHERE id = ?)", sessionID).Scan(&inV2)
	if inV2 == 1 {
		// 混合库比较 V1/V2 消息最新更新时间
		preferV1 := false
		if sqliteTableExists(db, "message") {
			var v1Max, v2Max sql.NullInt64
			_ = db.QueryRow("SELECT MAX(time_created) FROM message WHERE session_id = ?", sessionID).Scan(&v1Max)
			_ = db.QueryRow("SELECT MAX(COALESCE(time_updated, time_created)) FROM session_message WHERE session_id = ?", sessionID).Scan(&v2Max)
			if v1Max.Valid && (!v2Max.Valid || v1Max.Int64 > v2Max.Int64) {
				preferV1 = true
			}
		}
		if preferV1 {
			msgs, err := loadOpenCodeSQLiteV1MessagesWithSpec(db, sessionID, spec)
			if err != nil {
				return SessionDetail{}, err
			}
			return finalizeSessionDetail(meta, msgs), nil
		}
		msgs, err := loadOpenCodeSQLiteV2MessagesWithSpec(db, sessionID, spec)
		if err != nil {
			return SessionDetail{}, err
		}
		return finalizeSessionDetail(meta, msgs), nil
	}

	if sqliteTableExists(db, "message") {
		msgs, err := loadOpenCodeSQLiteV1MessagesWithSpec(db, sessionID, spec)
		if err != nil {
			return SessionDetail{}, err
		}
		return finalizeSessionDetail(meta, msgs), nil
	}
	msgs, err := loadOpenCodeSQLiteV2MessagesWithSpec(db, sessionID, spec)
	if err != nil {
		return SessionDetail{}, err
	}
	return finalizeSessionDetail(meta, msgs), nil
}

func loadOpenCodeSQLiteV1MessagesWithSpec(db *sql.DB, sessionID string, spec openCodeSQLiteSpec) ([]SessionMessage, error) {
	partsMap := make(map[string][]map[string]any)
	if sqliteTableExists(db, "part") {
		partCols := sqliteTableColumns(db, "part")
		partOrder := "COALESCE(time_created, 0) ASC, id ASC"
		if spec.OrderSequence && partCols["sequence"] {
			partOrder = "sequence IS NULL, sequence ASC, COALESCE(time_created, 0) ASC, id ASC"
		}
		partQuery := `SELECT message_id, COALESCE(data, '') FROM part WHERE session_id = ? ORDER BY ` + partOrder
		if !partCols["session_id"] {
			partQuery = `SELECT message_id, COALESCE(data, '') FROM part WHERE message_id IN (SELECT id FROM message WHERE session_id = ?) ORDER BY ` + partOrder
		}
		pRows, err := db.Query(partQuery, sessionID)
		if err == nil {
			for pRows.Next() {
				var msgID, rawData string
				if pRows.Scan(&msgID, &rawData) != nil {
					continue
				}
				var part map[string]any
				if json.Unmarshal([]byte(rawData), &part) == nil {
					partsMap[msgID] = append(partsMap[msgID], part)
				}
			}
			_ = pRows.Close()
		}
	}

	msgOrder := "COALESCE(time_created, 0) ASC, id ASC"
	if spec.OrderSequence && sqliteColumnExists(db, "message", "sequence") {
		msgOrder = "sequence IS NULL, sequence ASC, COALESCE(time_created, 0) ASC, rowid ASC"
	}
	mRows, err := db.Query(
		`SELECT id, COALESCE(time_created, 0), COALESCE(data, '') FROM message WHERE session_id = ? ORDER BY `+msgOrder,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer mRows.Close()

	var messages []SessionMessage
	for mRows.Next() {
		var (
			msgID   string
			ts      int64
			rawData string
		)
		if mRows.Scan(&msgID, &ts, &rawData) != nil {
			continue
		}
		var info map[string]any
		if json.Unmarshal([]byte(rawData), &info) != nil {
			continue
		}
		role := firstNonEmpty(asString(info["role"]), "assistant")
		msg := buildOpenCodeMessageForAgent(spec.AgentID, role, msgID, normalizeUnixMs(ts), info, partsMap[msgID])
		if len(msg.Blocks) > 0 {
			messages = append(messages, msg)
		}
	}
	return messages, nil
}

func loadOpenCodeSQLiteV2MessagesWithSpec(db *sql.DB, sessionID string, spec openCodeSQLiteSpec) ([]SessionMessage, error) {
	splitParts := make(map[string][]map[string]any)
	if sqliteTableExists(db, "session_part") {
		pRows, err := db.Query(
			`SELECT message_id, type, data FROM session_part WHERE session_id = ? ORDER BY message_id ASC, ordinal ASC`,
			sessionID,
		)
		if err == nil {
			for pRows.Next() {
				var msgID, partType, rawData string
				if pRows.Scan(&msgID, &partType, &rawData) != nil {
					continue
				}
				var part map[string]any
				if json.Unmarshal([]byte(rawData), &part) == nil {
					part["type"] = partType
					splitParts[msgID] = append(splitParts[msgID], part)
				}
			}
			_ = pRows.Close()
		}
	}

	mRows, err := db.Query(
		`SELECT id, type, COALESCE(time_created, 0), data
		 FROM session_message WHERE session_id = ? ORDER BY seq ASC, rowid ASC`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer mRows.Close()

	var messages []SessionMessage
	for mRows.Next() {
		var (
			rowID   string
			msgType string
			ts      int64
			rawData string
		)
		if mRows.Scan(&rowID, &msgType, &ts, &rawData) != nil {
			continue
		}
		if msgType != "user" && msgType != "assistant" && msgType != "system" {
			continue
		}
		var info map[string]any
		if json.Unmarshal([]byte(rawData), &info) != nil {
			continue
		}

		var parts []map[string]any
		if (msgType == "user" || msgType == "system") && asString(info["text"]) != "" {
			parts = append(parts, map[string]any{"type": "text", "text": asString(info["text"])})
		} else if items := asSlice(info["content"]); len(items) > 0 && msgType != "system" {
			for _, rawItem := range items {
				if p := asMap(rawItem); p != nil {
					parts = append(parts, p)
				}
			}
		} else if msgType == "user" && asString(info["content"]) != "" {
			parts = append(parts, map[string]any{"type": "text", "text": asString(info["content"])})
		} else if asString(info["text"]) != "" {
			parts = append(parts, map[string]any{"type": "text", "text": asString(info["text"])})
		}

		if msgType == "assistant" && len(splitParts[rowID]) > 0 {
			combined := make([]map[string]any, 0, len(splitParts[rowID])+len(parts))
			combined = append(combined, splitParts[rowID]...)
			combined = append(combined, parts...)
			parts = combined
		}

		msg := buildOpenCodeMessageForAgent(spec.AgentID, msgType, rowID, normalizeUnixMs(ts), info, parts)
		if len(msg.Blocks) > 0 {
			messages = append(messages, msg)
		}
	}
	return messages, nil
}

func loadOpenCodeJSON(meta SessionMeta) (SessionDetail, error) {
	storageRoot := findOpenCodeStorageRoot(meta.SourcePath)
	if storageRoot == "" {
		return SessionDetail{}, fmt.Errorf("无法定位 OpenCode storage 根目录: %s", meta.SourcePath)
	}
	msgDir := filepath.Join(storageRoot, "message", meta.SessionID)
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		return SessionDetail{}, err
	}

	type msgEntry struct {
		created int64
		id      string
		msg     SessionMessage
	}
	var items []msgEntry

	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(msgDir, e.Name()))
		if err != nil {
			continue
		}
		var info map[string]any
		if json.Unmarshal(raw, &info) != nil {
			continue
		}
		msgID := asString(info["id"])
		if msgID == "" {
			continue
		}
		role := firstNonEmpty(asString(info["role"]), "assistant")
		var created int64
		if timeObj := asMap(info["time"]); timeObj != nil {
			created = parseTimestampMs(timeObj["created"])
		}

		// 读取 storage/part/<msgID> 下的 part JSON 并按文件名排序
		var parts []map[string]any
		partDir := filepath.Join(storageRoot, "part", msgID)
		if pEntries, perr := os.ReadDir(partDir); perr == nil {
			var names []string
			for _, pe := range pEntries {
				if !pe.IsDir() && strings.EqualFold(filepath.Ext(pe.Name()), ".json") {
					names = append(names, pe.Name())
				}
			}
			sort.Strings(names)
			for _, name := range names {
				if pRaw, rerr := os.ReadFile(filepath.Join(partDir, name)); rerr == nil {
					var part map[string]any
					if json.Unmarshal(pRaw, &part) == nil {
						parts = append(parts, part)
					}
				}
			}
		}

		msg := buildOpenCodeMessage(role, msgID, created, info, parts)
		if len(msg.Blocks) > 0 {
			items = append(items, msgEntry{created: created, id: msgID, msg: msg})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].created != items[j].created {
			return items[i].created < items[j].created
		}
		return items[i].id < items[j].id
	})

	messages := make([]SessionMessage, 0, len(items))
	for _, it := range items {
		messages = append(messages, it.msg)
	}
	return finalizeSessionDetail(meta, messages), nil
}

func findOpenCodeStorageRoot(sourcePath string) string {
	dir := filepath.Dir(sourcePath)
	for i := 0; i < 6; i++ {
		if strings.EqualFold(filepath.Base(dir), "storage") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func buildOpenCodeMessage(role, id string, ts int64, info map[string]any, parts []map[string]any) SessionMessage {
	return buildOpenCodeMessageForAgent(opencodeAgentID, role, id, ts, info, parts)
}

func buildOpenCodeMessageForAgent(agentID, role, id string, ts int64, info map[string]any, parts []map[string]any) SessionMessage {
	var blocks []SessionBlock
	for _, part := range parts {
		switch asString(part["type"]) {
		case "text":
			if asBool(part["synthetic"]) || asBool(part["ignored"]) {
				continue
			}
			if text := asString(part["text"]); strings.TrimSpace(text) != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
			}
		case "reasoning":
			text := asString(part["text"])
			if strings.TrimSpace(text) != "" {
				blocks = append(blocks, SessionBlock{
					Type:       BlockThinking,
					Text:       text,
					DurationMs: openCodeTimeSpan(part),
				})
			}
		case "tool":
			blocks = append(blocks, buildOpenCodeToolBlocksForAgent(agentID, part)...)
		case "patch":
			files := asSlice(part["files"])
			if len(files) > 0 {
				var names []string
				for _, f := range files {
					if s := asString(f); s != "" {
						names = append(names, s)
					}
				}
				if unique := dedupeDiffFileList(names); len(unique) > 0 {
					filePath := unique[0]
					if len(unique) > 1 {
						filePath = fmt.Sprintf("%s (+%d files)", unique[0], len(unique)-1)
					}
					blocks = append(blocks, SessionBlock{
						Type: BlockDiff,
						Diff: &DiffSummary{
							FilePath: filePath,
							Files:    unique,
							Preview:  strings.Join(unique, "\n"),
						},
					})
				}
			}
		case "agent":
			if name := asString(part["name"]); name != "" {
				blocks = append(blocks, SessionBlock{Type: BlockEvent, Text: "@" + name})
			}
		case "timeline":
			title := firstNonEmpty(asString(part["title"]), asString(part["label"]), asString(part["kind"]), asString(part["event"]))
			detail := firstNonEmpty(asString(part["text"]), asString(part["summary"]), extractAnyText(part["content"]), extractAnyText(part["items"]))
			text := title
			if text != "" && detail != "" && detail != text {
				text = text + ": " + detail
			} else if text == "" {
				text = detail
			}
			if strings.TrimSpace(text) != "" {
				blocks = append(blocks, SessionBlock{
					Type:   BlockEvent,
					Status: asString(part["status"]),
					Text:   text,
				})
			}
		}
	}

	if len(blocks) == 0 && len(parts) == 0 {
		if text := strings.TrimSpace(extractAnyText(firstNonNil(info["content"], info["text"]))); text != "" {
			blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
		}
	}

	if errObj := asMap(info["error"]); errObj != nil {
		errText := firstNonEmpty(asString(errObj["message"]), asString(errObj["name"]))
		if errText != "" {
			blocks = append(blocks, SessionBlock{Type: BlockEvent, Status: "error", Text: errText})
		}
	}

	msg := SessionMessage{
		ID:        id,
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
	}
	if role == "assistant" {
		msg.Meta = extractOpenCodeMessageMeta(info)
	}
	return msg
}

func buildOpenCodeToolBlocksForAgent(agentID string, part map[string]any) []SessionBlock {
	name := firstNonEmpty(asString(part["tool"]), asString(part["name"]), "unknown")
	callID := firstNonEmpty(asString(part["callID"]), asString(part["id"]))
	state := asMap(part["state"])
	var input any = part["input"]
	if state != nil && state["input"] != nil {
		input = state["input"]
	}

	callBlock := buildToolCallBlock(firstNonEmpty(agentID, opencodeAgentID), callID, name, "", input)
	if state != nil {
		if title := strings.TrimSpace(asString(state["title"])); title != "" {
			if callBlock.ToolKind == ToolEdit || callBlock.ToolKind == ToolWrite || callBlock.Title == name {
				callBlock.Title = oneLineSummary(title, 200)
			}
		}
		if meta := asMap(state["metadata"]); meta != nil {
			if fdiff := asMap(meta["filediff"]); fdiff != nil {
				add := int(asInt64(fdiff["additions"]))
				del := int(asInt64(fdiff["deletions"]))
				callBlock.Diff = &DiffSummary{
					FilePath: callBlock.Title,
					Added:    add,
					Removed:  del,
					Preview:  truncateRunes(asString(meta["diff"]), diffPreviewMaxRunes),
				}
			} else if diffText := asString(meta["diff"]); diffText != "" {
				add, del := countUnifiedDiff(diffText)
				callBlock.Diff = &DiffSummary{
					FilePath: callBlock.Title,
					Added:    add,
					Removed:  del,
					Preview:  truncateRunes(diffText, diffPreviewMaxRunes),
				}
			}
		}
	}

	statusRaw := ""
	output := ""
	var durMs int64
	if state != nil {
		statusRaw = asString(state["status"])
		errStr := asString(state["error"])
		outStr := asString(state["output"])
		if outStr != "" && (statusRaw != "error" || errStr == "") {
			output = outStr
		} else if errStr != "" {
			output = errStr
		}
		durMs = openCodeTimeSpan(state)
	}

	return []SessionBlock{
		callBlock,
		buildToolResultBlock(callID, statusRaw, output, durMs),
	}
}

func openCodeTimeSpan(m map[string]any) int64 {
	timeObj := asMap(m["time"])
	if timeObj == nil {
		return 0
	}
	start := asInt64(timeObj["start"])
	end := asInt64(timeObj["end"])
	if end > start && start > 0 {
		return end - start
	}
	return 0
}

func extractOpenCodeMessageMeta(info map[string]any) *MessageMeta {
	modelID := firstNonEmpty(asString(info["modelID"]), asString(info["modelId"]))
	providerID := firstNonEmpty(asString(info["providerID"]), asString(info["providerId"]))
	model := modelID
	if providerID != "" && modelID != "" {
		model = providerID + "/" + modelID
	}

	m := &MessageMeta{
		Model:      model,
		CostUSD:    asFloat64(info["cost"]),
		StopReason: asString(info["finish"]),
	}
	if tokens := asMap(info["tokens"]); tokens != nil {
		m.InputTokens = asInt64(tokens["input"])
		m.OutputTokens = asInt64(tokens["output"])
		m.ReasoningTokens = asInt64(tokens["reasoning"])
		if cache := asMap(tokens["cache"]); cache != nil {
			m.CacheReadTokens = asInt64(cache["read"])
			m.CacheWriteTokens = asInt64(cache["write"])
		}
	}
	if !isNonEmptyMessageMeta(m) {
		return nil
	}
	return m
}
