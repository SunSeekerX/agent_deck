package sessions

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	envscan "agent_deck/internal/core/env"
	"github.com/klauspost/compress/zstd"
)

const (
	maxEcosystemJSONScanBytes int64 = 16 * 1024 * 1024
	maxEcosystemMetaJSONBytes int64 = 2 * 1024 * 1024
	maxEcosystemZstdBytes     int64 = 64 * 1024 * 1024
	maxDSHDecompressedScanCap int64 = 32 * 1024 * 1024
)

func hasZstdMagic(raw []byte) bool {
	return len(raw) >= 4 && raw[0] == 0x28 && raw[1] == 0xB5 && raw[2] == 0x2F && raw[3] == 0xFD
}

func decompressZstdBytes(raw []byte) ([]byte, error) {
	dec, err := zstd.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	out, err := io.ReadAll(io.LimitReader(dec, maxEcosystemZstdBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > maxEcosystemZstdBytes {
		return nil, fmt.Errorf("zstd payload exceeds %d byte safety limit", maxEcosystemZstdBytes)
	}
	return out, nil
}

func resolveEnvLocalPath(env envscan.Environment, rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return ""
	}
	if _, err := os.Stat(p); err == nil {
		return filepath.Clean(p)
	}
	if env.Kind == envscan.KindWSL && strings.HasPrefix(p, "/") {
		normHome := strings.ReplaceAll(env.HomeDir, "/", `\`)
		lowerHome := strings.ToLower(normHome)
		for _, prefix := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
			if strings.HasPrefix(lowerHome, prefix) {
				rest := normHome[len(prefix):]
				if idx := strings.IndexByte(rest, '\\'); idx > 0 {
					uncRoot := normHome[:len(prefix)+idx]
					rel := strings.TrimLeft(strings.ReplaceAll(p, "/", `\`), `\`)
					return filepath.Join(uncRoot, rel)
				}
			}
		}
	}
	return filepath.Clean(p)
}

func isUUIDLike(s string) bool {
	if len(s) == 36 {
		for i := 0; i < 36; i++ {
			c := s[i]
			if i == 8 || i == 13 || i == 18 || i == 23 {
				if c != '-' {
					return false
				}
				continue
			}
			if !isHexByte(c) {
				return false
			}
		}
		return true
	}
	if len(s) == 32 {
		for i := 0; i < 32; i++ {
			if !isHexByte(s[i]) {
				return false
			}
		}
		return true
	}
	return false
}

func isHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func jsonTextFallback(v any) string {
	if v == nil {
		return ""
	}
	if s := strings.TrimSpace(extractAnyText(v)); s != "" {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" || s == "{}" || s == "[]" || s == `""` {
		return ""
	}
	return s
}

// ─── 1. Goose ─────────────────────────────────────────────────────────────

func scanGoose(env envscan.Environment, cache *scanCache) []SessionMeta {
	dbPaths := dedupeCleanPaths(
		env.JoinAppData("Block", "goose", "data", "sessions", "sessions.db"),
		env.JoinXDGData("goose", "sessions", "sessions.db"),
	)
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, dbPath := range dbPaths {
		dbSz, dbMt, ok := effectiveSQLiteStat(dbPath)
		if !ok {
			continue
		}
		if cached, hit := cache.hitMulti(env, "goose", dbPath, dbSz, dbMt); hit {
			for _, m := range cached {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}
		db, err := openSQLiteReadOnly(dbPath)
		if err != nil {
			for _, m := range cache.fallbackMulti(env, "goose", dbPath) {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}

		if sqliteTableExists(db, "sessions") {
			cols := sqliteTableColumns(db, "sessions")
			selText := func(name string) string {
				if cols[name] {
					return "COALESCE(" + name + ", '')"
				}
				return "''"
			}
			selInt := func(name string) string {
				if cols[name] {
					return "COALESCE(" + name + ", 0)"
				}
				return "0"
			}
			selAny := func(name string) string {
				if cols[name] {
					return name
				}
				return "''"
			}
			orderCol := "rowid"
			if cols["updated_at"] {
				orderCol = "updated_at"
			}
			query := fmt.Sprintf(
				`SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s
				 FROM sessions ORDER BY %s DESC`,
				selText("id"),
				selText("name"),
				selText("description"),
				selText("session_type"),
				selText("working_dir"),
				selAny("created_at"),
				selAny("updated_at"),
				selInt("input_tokens"),
				selInt("output_tokens"),
				selInt("accumulated_input_tokens"),
				selInt("accumulated_output_tokens"),
				selText("provider_name"),
				selText("model_config_json"),
				orderCol,
			)
			rows, qerr := db.Query(query)
			if qerr == nil {
				var dbMetas []SessionMeta
				for rows.Next() {
					var (
						id, name, desc, sessType, workDir string
						createdRaw, updatedRaw            any
						inTok, outTok, accIn, accOut      int64
						providerName, modelCfgJSON        string
					)
					if rows.Scan(
						&id, &name, &desc, &sessType, &workDir,
						&createdRaw, &updatedRaw,
						&inTok, &outTok, &accIn, &accOut,
						&providerName, &modelCfgJSON,
					) != nil {
						continue
					}
					id = strings.TrimSpace(id)
					if id == "" || seen[id] {
						continue
					}
					stLower := strings.ToLower(strings.TrimSpace(sessType))
					if stLower == "hidden" || stLower == "sub_agent" {
						continue
					}
					seen[id] = true
					meta := initSessionMeta(env, "goose", "Goose", id, "goose-sqlite")
					meta.Title = firstNonEmpty(name, desc)
					meta.Summary = firstNonEmpty(desc, name)
					meta.ProjectDir = strings.TrimSpace(workDir)
					meta.CreatedAt = parseTimestampMs(createdRaw)
					meta.LastActiveAt = parseTimestampMs(updatedRaw)
					if accIn > 0 {
						meta.TotalInputTokens = accIn
					} else if inTok > 0 {
						meta.TotalInputTokens = inTok
					}
					if accOut > 0 {
						meta.TotalOutputTokens = accOut
					} else if outTok > 0 {
						meta.TotalOutputTokens = outTok
					}
					meta.Model = parseGooseModelName(providerName, modelCfgJSON)
					meta.SourcePath = formatOpenCodeSQLiteSource(dbPath, id)
					meta.SourceSize = dbSz
					meta.SourceMtime = dbMt
					meta.ResumeCommand = "goose session --resume --session-id " + QuoteShellArg(env, id)
					dbMetas = append(dbMetas, meta)
				}
				_ = rows.Close()
				enrichGooseSQLitePreviews(db, dbMetas)
				for i := range dbMetas {
					fillFileMeta(&dbMetas[i], "")
				}
				results = append(results, dbMetas...)
			} else {
				for _, m := range cache.fallbackMulti(env, "goose", dbPath) {
					if !seen[m.SessionID] {
						seen[m.SessionID] = true
						results = append(results, m)
					}
				}
			}
		}
		_ = db.Close()
	}
	return results
}

func parseGooseModelName(providerName, modelCfgJSON string) string {
	provider := strings.TrimSpace(providerName)
	model := ""
	if strings.TrimSpace(modelCfgJSON) != "" {
		var cfg map[string]any
		if json.Unmarshal([]byte(modelCfgJSON), &cfg) == nil {
			model = strFromMap(cfg, "model_name", "model", "name")
		}
	}
	if model == "" {
		return provider
	}
	if provider != "" && !strings.Contains(model, "/") {
		return provider + "/" + model
	}
	return model
}

func enrichGooseSQLitePreviews(db *sql.DB, list []SessionMeta) {
	if db == nil || len(list) == 0 || !sqliteTableExists(db, "messages") {
		return
	}
	idxByID := make(map[string]int, len(list))
	for i := range list {
		idxByID[list[i].SessionID] = i
	}
	if cRows, err := db.Query(`SELECT session_id, COUNT(*) FROM messages GROUP BY session_id`); err == nil {
		for cRows.Next() {
			var sid string
			var cnt int
			if cRows.Scan(&sid, &cnt) == nil {
				if idx, ok := idxByID[sid]; ok {
					list[idx].MessageCount = cnt
				}
			}
		}
		_ = cRows.Close()
	}

	rows, err := db.Query(`
		WITH ranked AS (
			SELECT session_id, LOWER(COALESCE(role, '')) AS role, COALESCE(content_json, '') AS content_json,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY rowid ASC) AS rn_asc,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY rowid DESC) AS rn_desc
			FROM messages
		)
		SELECT session_id, role, content_json
		FROM ranked
		WHERE rn_asc <= 4 OR rn_desc <= 2
		ORDER BY session_id ASC, rn_asc ASC
	`)
	if err != nil {
		return
	}
	defer rows.Close()

	msgsBySess := make(map[string][]SessionMessage, len(list))
	for rows.Next() {
		var sid, role, contentJSON string
		if rows.Scan(&sid, &role, &contentJSON) != nil {
			continue
		}
		if _, ok := idxByID[sid]; !ok {
			continue
		}
		if msg, ok := parseGooseRowMessage("", role, contentJSON, 0); ok {
			msgsBySess[sid] = append(msgsBySess[sid], msg)
		}
	}
	for sid, msgs := range msgsBySess {
		if idx, ok := idxByID[sid]; ok && len(msgs) > 0 {
			enrichMetaPreviewFromMessages(&list[idx], msgs)
		}
	}
}

func parseGooseRowMessage(id, rawRole, contentJSON string, ts int64) (SessionMessage, bool) {
	role := firstNonEmpty(strings.ToLower(strings.TrimSpace(rawRole)), "assistant")
	trimmed := strings.TrimSpace(contentJSON)
	if trimmed == "" {
		return SessionMessage{}, false
	}

	var blocks []SessionBlock
	var items []any
	if err := json.Unmarshal([]byte(trimmed), &items); err == nil {
		for _, rawItem := range items {
			item := asMap(rawItem)
			if item == nil {
				if s, ok := rawItem.(string); ok && strings.TrimSpace(s) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
				}
				continue
			}
			switch asString(item["type"]) {
			case "text":
				if t := asString(item["text"]); strings.TrimSpace(t) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			case "thinking":
				if t := firstNonEmpty(asString(item["thinking"]), asString(item["text"])); t != "" {
					blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
				}
			case "redactedThinking", "redacted_thinking":
				blocks = append(blocks, SessionBlock{
					Type:     BlockThinking,
					Redacted: true,
					Text:     firstNonEmpty(asString(item["data"]), "[redacted]"),
				})
			case "toolRequest", "tool_request":
				callID := asString(item["id"])
				tc := asMap(firstNonNil(item["toolCall"], item["tool_call"]))
				if tc == nil {
					continue
				}
				if strings.EqualFold(asString(tc["status"]), "error") {
					errText := firstNonEmpty(asString(tc["error"]), jsonTextFallback(tc))
					if errText != "" {
						blocks = append(blocks, SessionBlock{Type: BlockEvent, Status: "error", Text: errText})
					}
					continue
				}
				val := asMap(tc["value"])
				if val == nil {
					val = tc
				}
				name := firstNonEmpty(asString(val["name"]), "tool")
				blocks = append(blocks, buildToolCallBlock("goose", callID, name, "", val["arguments"]))
			case "toolResponse", "tool_response":
				callID := asString(item["id"])
				tr := asMap(firstNonNil(item["toolResult"], item["tool_result"]))
				if tr == nil {
					continue
				}
				status := "ok"
				if strings.EqualFold(asString(tr["status"]), "error") || asBool(tr["isError"]) {
					status = "error"
				}
				val := asMap(tr["value"])
				if val != nil && asBool(val["isError"]) {
					status = "error"
				}
				var out string
				if val != nil {
					out = firstNonEmpty(
						extractAnyText(val["content"]),
						asString(val["text"]),
						jsonTextFallback(val["structuredContent"]),
					)
				}
				if out == "" {
					out = firstNonEmpty(asString(tr["error"]), extractAnyText(tr["content"]), jsonTextFallback(tr["value"]))
				}
				blocks = append(blocks, buildToolResultBlock(callID, status, out, 0))
			case "error":
				if errText := firstNonEmpty(asString(item["error"]), asString(item["message"]), asString(item["text"])); errText != "" {
					blocks = append(blocks, SessionBlock{Type: BlockEvent, Status: "error", Text: errText})
				}
			case "systemNotification", "system_notification":
				if msg := firstNonEmpty(asString(item["msg"]), asString(item["message"]), asString(item["text"])); msg != "" {
					blocks = append(blocks, SessionBlock{Type: BlockEvent, Text: msg})
				}
			default:
				if t := asString(item["text"]); strings.TrimSpace(t) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
		}
	} else {
		blocks = append(blocks, SessionBlock{Type: BlockText, Text: trimmed})
	}

	if len(blocks) == 0 {
		return SessionMessage{}, false
	}
	if role == "user" {
		onlyToolResult := true
		for _, b := range blocks {
			if b.Type != BlockToolResult {
				onlyToolResult = false
				break
			}
		}
		if onlyToolResult {
			role = "tool"
		}
	}
	return SessionMessage{
		ID:        id,
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
	}, true
}

func loadGoose(meta SessionMeta) (SessionDetail, error) {
	dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID)
	if !ok {
		return SessionDetail{}, fmt.Errorf("无效的 Goose SQLite 会话源路径: %s", meta.SourcePath)
	}
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return SessionDetail{}, fmt.Errorf("打开 Goose 数据库失败: %w", err)
	}
	defer db.Close()

	if !sqliteTableExists(db, "messages") {
		return finalizeSessionDetail(meta, nil), nil
	}
	cols := sqliteTableColumns(db, "messages")
	idExpr := "''"
	if cols["id"] {
		idExpr = "CAST(id AS TEXT)"
	}
	createdExpr := "NULL"
	if cols["created_timestamp"] {
		createdExpr = "created_timestamp"
	}
	tsExpr := "NULL"
	if cols["timestamp"] {
		tsExpr = "timestamp"
	}
	orderExpr := "rowid ASC"
	if cols["created_timestamp"] {
		orderExpr = "COALESCE(created_timestamp, 0) ASC, rowid ASC"
	}
	query := fmt.Sprintf(
		"SELECT %s, COALESCE(role, ''), COALESCE(content_json, ''), %s, %s FROM messages WHERE session_id = ? ORDER BY %s",
		idExpr, createdExpr, tsExpr, orderExpr,
	)
	rows, err := db.Query(query, sessID)
	if err != nil {
		return SessionDetail{}, err
	}
	defer rows.Close()

	var messages []SessionMessage
	for rows.Next() {
		var (
			msgID, role, contentJSON string
			createdTS, tsRaw         any
		)
		if rows.Scan(&msgID, &role, &contentJSON, &createdTS, &tsRaw) != nil {
			continue
		}
		ts := parseTimestampMs(firstNonNil(createdTS, tsRaw))
		if msg, ok := parseGooseRowMessage(msgID, role, contentJSON, ts); ok {
			messages = append(messages, msg)
		}
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── 2. Kilo CLI & 3. MiMo Code & 4. ZCode (OpenCode SQLite Family) ───────

var kiloCLISQLiteSpec = openCodeSQLiteSpec{
	AgentID:      "kilo_cli",
	AgentName:    "Kilo CLI",
	FormatPrefix: "kilo-sqlite",
	ResumePrefix: "kilo -s ",
}

var mimoCodeSQLiteSpec = openCodeSQLiteSpec{
	AgentID:      "mimo_code",
	AgentName:    "MiMo Code",
	FormatPrefix: "mimocode-sqlite",
	ResumePrefix: "mimo -s ",
}

var zcodeSQLiteSpec = openCodeSQLiteSpec{
	AgentID:       "zcode",
	AgentName:     "ZCode",
	FormatPrefix:  "zcode-sqlite",
	ResumePrefix:  "zcode --resume ",
	FilterDeleted: true,
	OrderSequence: true,
}

func scanOpenCodeFamilyDBPaths(env envscan.Environment, dbPaths []string, spec openCodeSQLiteSpec, cache *scanCache) []SessionMeta {
	var results []SessionMeta
	seen := make(map[string]bool)
	for _, dbPath := range dedupeCleanPaths(dbPaths...) {
		for _, m := range scanOpenCodeSQLiteWithSpec(env, dbPath, spec, cache) {
			if !seen[m.SessionID] {
				seen[m.SessionID] = true
				results = append(results, m)
			}
		}
	}
	return results
}

func scanKiloCLI(env envscan.Environment, cache *scanCache) []SessionMeta {
	return scanOpenCodeFamilyDBPaths(env, []string{
		env.JoinXDGData("kilo", "kilo.db"),
		env.JoinLocalAppData("kilo", "kilo.db"),
	}, kiloCLISQLiteSpec, cache)
}

func loadKiloCLI(meta SessionMeta) (SessionDetail, error) {
	dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID)
	if !ok {
		return SessionDetail{}, fmt.Errorf("无效的 Kilo CLI SQLite 会话源路径: %s", meta.SourcePath)
	}
	return loadOpenCodeSQLiteWithSpec(meta, dbPath, sessID, kiloCLISQLiteSpec)
}

func scanMimoCode(env envscan.Environment, cache *scanCache) []SessionMeta {
	return scanOpenCodeFamilyDBPaths(env, []string{
		env.JoinXDGData("mimocode", "mimocode.db"),
		env.JoinLocalAppData("mimocode", "mimocode.db"),
	}, mimoCodeSQLiteSpec, cache)
}

func loadMimoCode(meta SessionMeta) (SessionDetail, error) {
	dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID)
	if !ok {
		return SessionDetail{}, fmt.Errorf("无效的 MiMo Code SQLite 会话源路径: %s", meta.SourcePath)
	}
	return loadOpenCodeSQLiteWithSpec(meta, dbPath, sessID, mimoCodeSQLiteSpec)
}

func scanZCode(env envscan.Environment, cache *scanCache) []SessionMeta {
	dbPath := env.JoinHome(".zcode", "cli", "db", "db.sqlite")
	if dbPath == "" {
		return nil
	}
	return scanOpenCodeSQLiteWithSpec(env, dbPath, zcodeSQLiteSpec, cache)
}

func loadZCode(meta SessionMeta) (SessionDetail, error) {
	dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID)
	if !ok {
		return SessionDetail{}, fmt.Errorf("无效的 ZCode SQLite 会话源路径: %s", meta.SourcePath)
	}
	return loadOpenCodeSQLiteWithSpec(meta, dbPath, sessID, zcodeSQLiteSpec)
}

// ─── 5. Continue ──────────────────────────────────────────────────────────

func scanContinue(env envscan.Environment, cache *scanCache) []SessionMeta {
	root := env.JoinHome(".continue", "sessions")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".json") {
			continue
		}
		if strings.EqualFold(e.Name(), "sessions.json") {
			continue
		}
		path := filepath.Join(root, e.Name())
		info, ierr := e.Info()
		if ierr != nil || info.Size() == 0 {
			continue
		}
		size, mtime := info.Size(), info.ModTime().UnixMilli()
		if cached, hit := cache.hit(env, path, size, mtime); hit && !seen[cached.SessionID] {
			seen[cached.SessionID] = true
			results = append(results, cached)
			continue
		}

		raw, truncated, rerr := readFilePreview(path, maxEcosystemJSONScanBytes)
		if rerr != nil || truncated {
			if fb, ok := cache.fallbackPath(env, path); ok && !seen[fb.SessionID] {
				seen[fb.SessionID] = true
				results = append(results, fb)
			}
			continue
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil || doc == nil {
			continue
		}

		sessID := firstNonEmpty(asString(doc["sessionId"]), strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())))
		if sessID == "" || seen[sessID] {
			continue
		}
		seen[sessID] = true

		meta := initSessionMeta(env, "continue", "Continue", sessID, "continue-json")
		meta.Title = strings.TrimSpace(asString(doc["title"]))
		meta.ProjectDir = strings.TrimSpace(asString(doc["workspaceDirectory"]))
		meta.Model = strings.TrimSpace(asString(doc["chatModelTitle"]))
		meta.CreatedAt = parseTimestampMs(firstNonNil(doc["dateCreated"], doc["createdAt"]))
		if usage := asMap(doc["usage"]); usage != nil {
			meta.TotalInputTokens = asInt64(firstNonNil(usage["promptTokens"], usage["inputTokens"], usage["prompt_tokens"], usage["input_tokens"]))
			meta.TotalOutputTokens = asInt64(firstNonNil(usage["completionTokens"], usage["outputTokens"], usage["completion_tokens"], usage["output_tokens"]))
		}
		msgs := parseContinueHistory(doc["history"], meta.Model)
		meta.MessageCount = len(msgs)
		enrichMetaPreviewFromMessages(&meta, msgs)
		meta.Title = firstNonEmpty(meta.Title, meta.FirstMessage)
		meta.Summary = firstNonEmpty(meta.Summary, meta.LastMessage, meta.FirstMessage)
		fillFileMetaKnownStat(&meta, path, size, mtime)
		results = append(results, meta)
	}
	return results
}

func parseContinueHistory(rawHistory any, defaultModel string) []SessionMessage {
	items := asSlice(rawHistory)
	if len(items) == 0 {
		return nil
	}
	messages := make([]SessionMessage, 0, len(items))
	for _, rawEntry := range items {
		entry := asMap(rawEntry)
		if entry == nil {
			continue
		}
		msgObj := asMap(entry["message"])
		if msgObj == nil {
			continue
		}
		role := firstNonEmpty(strings.ToLower(strings.TrimSpace(asString(msgObj["role"]))), "assistant")
		var blocks []SessionBlock

		// reasoning 字段（Continue 支持对象 {text} 或字符串）
		switch r := entry["reasoning"].(type) {
		case string:
			if strings.TrimSpace(r) != "" {
				blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: r})
			}
		case map[string]any:
			if t := firstNonEmpty(asString(r["text"]), asString(r["content"])); t != "" {
				blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
			}
		}

		// content 字段
		if role == "tool" {
			callID := firstNonEmpty(asString(msgObj["toolCallId"]), asString(msgObj["tool_call_id"]))
			out := strings.TrimSpace(extractAnyText(msgObj["content"]))
			status := "ok"
			if asBool(msgObj["isError"]) {
				status = "error"
			}
			if out != "" || callID != "" {
				blocks = append(blocks, buildToolResultBlock(callID, status, out, 0))
			}
		} else {
			switch content := msgObj["content"].(type) {
			case string:
				if strings.TrimSpace(content) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
				}
			case []any:
				for _, rawPart := range content {
					part := asMap(rawPart)
					if part == nil {
						if s, ok := rawPart.(string); ok && strings.TrimSpace(s) != "" {
							blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
						}
						continue
					}
					switch strings.ToLower(asString(part["type"])) {
					case "text":
						if t := asString(part["text"]); strings.TrimSpace(t) != "" {
							blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
						}
					case "thinking", "reasoning":
						if t := firstNonEmpty(asString(part["thinking"]), asString(part["text"])); t != "" {
							blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
						}
					default:
						if t := asString(part["text"]); strings.TrimSpace(t) != "" {
							blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
						}
					}
				}
			}
		}

		emittedCallIDs := make(map[string]bool)
		if rawCalls := firstNonNil(msgObj["toolCalls"], msgObj["tool_calls"]); rawCalls != nil {
			for _, blk := range parseOpenAIToolCalls("continue", rawCalls) {
				if blk.CallID != "" {
					emittedCallIDs[blk.CallID] = true
				}
				blocks = append(blocks, blk)
			}
		}

		for _, rawState := range asSlice(entry["toolCallStates"]) {
			st := asMap(rawState)
			if st == nil {
				continue
			}
			tcObj := asMap(st["toolCall"])
			tcID := firstNonEmpty(asString(st["toolCallId"]), asString(tcObj["id"]))
			if tcObj != nil && (tcID == "" || !emittedCallIDs[tcID]) {
				fn := asMap(tcObj["function"])
				name := ""
				var args any
				if fn != nil {
					name = asString(fn["name"])
					args = firstNonNil(st["parsedArgs"], fn["arguments"])
				} else {
					name = asString(tcObj["name"])
					args = firstNonNil(st["parsedArgs"], tcObj["arguments"])
				}
				if name != "" {
					if tcID != "" {
						emittedCallIDs[tcID] = true
					}
					blocks = append(blocks, buildToolCallBlock("continue", tcID, name, "", args))
				}
			}

			rawStatus := strings.ToLower(strings.TrimSpace(asString(st["status"])))
			outText := extractContinueToolOutput(st["output"])
			if outText != "" || rawStatus == "done" || rawStatus == "errored" || rawStatus == "canceled" || rawStatus == "cancelled" {
				resStatus := "ok"
				if rawStatus == "errored" || rawStatus == "error" || rawStatus == "canceled" || rawStatus == "cancelled" {
					resStatus = "error"
				}
				blocks = append(blocks, buildToolResultBlock(tcID, resStatus, outText, 0))
			}
		}

		var msgMeta *MessageMeta
		if role == "assistant" {
			mm := &MessageMeta{
				Model: firstNonEmpty(asString(msgObj["model"]), defaultModel),
			}
			if usage := asMap(firstNonNil(msgObj["usage"], entry["usage"])); usage != nil {
				mm.InputTokens = asInt64(firstNonNil(usage["promptTokens"], usage["inputTokens"], usage["prompt_tokens"], usage["input_tokens"]))
				mm.OutputTokens = asInt64(firstNonNil(usage["completionTokens"], usage["outputTokens"], usage["completion_tokens"], usage["output_tokens"]))
			}
			if isNonEmptyMessageMeta(mm) {
				msgMeta = mm
			}
		}

		if len(blocks) > 0 {
			messages = append(messages, SessionMessage{
				ID:        asString(msgObj["id"]),
				Role:      role,
				Timestamp: parseTimestampMs(firstNonNil(entry["timestamp"], msgObj["timestamp"])),
				Injected:  role == "system",
				Blocks:    blocks,
				Meta:      msgMeta,
			})
		}
	}
	return messages
}

func extractContinueToolOutput(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(val)
	case []any:
		var parts []string
		for _, item := range val {
			if m := asMap(item); m != nil {
				if c := firstNonEmpty(asString(m["content"]), asString(m["description"]), asString(m["text"])); c != "" {
					parts = append(parts, c)
				}
			} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		return strings.Join(parts, "\n")
	default:
		return jsonTextFallback(v)
	}
}

func loadContinue(meta SessionMeta) (SessionDetail, error) {
	raw, err := os.ReadFile(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return SessionDetail{}, err
	}
	model := firstNonEmpty(asString(doc["chatModelTitle"]), meta.Model)
	messages := parseContinueHistory(doc["history"], model)
	detail := finalizeSessionDetail(meta, messages)
	if usage := asMap(doc["usage"]); usage != nil {
		if detail.Meta.TotalInputTokens == 0 {
			detail.Meta.TotalInputTokens = asInt64(firstNonNil(usage["promptTokens"], usage["inputTokens"], usage["prompt_tokens"], usage["input_tokens"]))
		}
		if detail.Meta.TotalOutputTokens == 0 {
			detail.Meta.TotalOutputTokens = asInt64(firstNonNil(usage["completionTokens"], usage["outputTokens"], usage["completion_tokens"], usage["output_tokens"]))
		}
	}
	return detail, nil
}

// ─── 6. Qwen Code ─────────────────────────────────────────────────────────

func scanQwenCode(env envscan.Environment, cache *scanCache) []SessionMeta {
	projectsRoot := env.JoinHome(".qwen", "projects")
	projEntries, err := os.ReadDir(projectsRoot)
	if err != nil {
		return nil
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		chatsDir := filepath.Join(projectsRoot, pe.Name(), "chats")
		chatEntries, err := os.ReadDir(chatsDir)
		if err != nil {
			continue
		}
		for _, ce := range chatEntries {
			if ce.IsDir() || !strings.EqualFold(filepath.Ext(ce.Name()), ".jsonl") {
				continue
			}
			stem := strings.TrimSuffix(ce.Name(), filepath.Ext(ce.Name()))
			if !isUUIDLike(stem) {
				continue
			}
			path := filepath.Join(chatsDir, ce.Name())
			info, ierr := ce.Info()
			if ierr != nil || info.Size() == 0 {
				continue
			}
			size, mtime := info.Size(), info.ModTime().UnixMilli()
			if cached, hit := cache.hit(env, path, size, mtime); hit && !seen[cached.SessionID] {
				seen[cached.SessionID] = true
				results = append(results, cached)
				continue
			}

			head, tail, herr := readHeadTailLines(path, 32, 32)
			if herr != nil || len(head) == 0 {
				continue
			}
			var (
				sessionID    string
				projectDir   string
				model        string
				customTitle  string
				firstUser    string
				lastMsg      string
				lastRole     string
				endStatus    string
				decidedEnd   bool
				createdAt    int64
				lastActiveAt int64
			)
			for _, line := range head {
				var rec map[string]any
				if json.Unmarshal([]byte(line), &rec) != nil || asBool(rec["isSidechain"]) {
					continue
				}
				if sessionID == "" {
					sessionID = strFromMap(rec, "sessionId", "session_id")
				}
				if projectDir == "" {
					projectDir = strFromMap(rec, "cwd", "projectDir")
				}
				if model == "" {
					model = strFromMap(rec, "model")
				}
				if createdAt == 0 {
					createdAt = parseTimestampMs(rec["timestamp"])
				}
				if strings.EqualFold(asString(rec["subtype"]), "custom_title") {
					if t := extractQwenCustomTitle(rec); t != "" {
						customTitle = t
					}
					continue
				}
				if strings.EqualFold(asString(rec["type"]), "user") && firstUser == "" {
					if msg, ok := parseQwenRecordMessage(rec); ok && msg.Role == "user" {
						firstUser = strings.TrimSpace(extractMessagePrimaryText(msg))
					}
				}
			}

			for i := len(tail) - 1; i >= 0; i-- {
				var rec map[string]any
				if json.Unmarshal([]byte(tail[i]), &rec) != nil || asBool(rec["isSidechain"]) {
					continue
				}
				if ts := parseTimestampMs(rec["timestamp"]); ts > lastActiveAt {
					lastActiveAt = ts
				}
				if model == "" {
					model = strFromMap(rec, "model")
				}
				if projectDir == "" {
					projectDir = strFromMap(rec, "cwd", "projectDir")
				}
				if strings.EqualFold(asString(rec["subtype"]), "custom_title") {
					if customTitle == "" {
						customTitle = extractQwenCustomTitle(rec)
					}
					continue
				}
				msg, ok := parseQwenRecordMessage(rec)
				if !ok || msg.Injected {
					continue
				}
				if !decidedEnd {
					if st := inferMessageEndStatus(msg); st != SessionStatusUnknown {
						endStatus = st
						decidedEnd = true
					}
				}
				if lastMsg == "" {
					if txt := strings.TrimSpace(extractMessagePrimaryText(msg)); txt != "" {
						lastMsg = txt
						lastRole = msg.Role
					}
				}
			}

			if sessionID == "" {
				sessionID = stem
			}
			if seen[sessionID] {
				continue
			}
			seen[sessionID] = true

			meta := initSessionMeta(env, "qwen_code", "Qwen Code", sessionID, "qwen-jsonl")
			meta.Title = firstNonEmpty(customTitle, firstUser)
			meta.Summary = firstNonEmpty(lastMsg, firstUser, customTitle)
			meta.FirstMessage = firstUser
			meta.LastMessage = lastMsg
			meta.LastMessageRole = lastRole
			meta.EndStatus = endStatus
			meta.ProjectDir = projectDir
			meta.Model = model
			meta.CreatedAt = createdAt
			meta.LastActiveAt = lastActiveAt
			meta.ResumeCommand = "qwen --resume " + QuoteShellArg(env, sessionID)
			fillFileMetaKnownStat(&meta, path, size, mtime)
			results = append(results, meta)
		}
	}
	return results
}

func extractQwenCustomTitle(rec map[string]any) string {
	if t := strFromMap(rec, "customTitle", "custom_title", "title"); t != "" {
		return t
	}
	if s := strings.TrimSpace(extractAnyText(rec["content"])); s != "" {
		return s
	}
	if msg := asMap(rec["message"]); msg != nil {
		if t := strings.TrimSpace(extractQwenPartsText(msg["parts"])); t != "" {
			return t
		}
		if t := strings.TrimSpace(extractAnyText(msg["content"])); t != "" {
			return t
		}
	}
	return ""
}

func extractQwenPartsText(rawParts any) string {
	var out []string
	for _, raw := range asSlice(rawParts) {
		p := asMap(raw)
		if p == nil || asBool(p["thought"]) {
			continue
		}
		if t := strings.TrimSpace(asString(p["text"])); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

func extractQwenResponseText(v any) string {
	if m := asMap(v); m != nil {
		if t := firstNonEmpty(asString(m["output"]), asString(m["result"]), asString(m["error"]), extractAnyText(m["content"])); t != "" {
			return t
		}
	}
	return jsonTextFallback(v)
}

func parseQwenRecordMessage(rec map[string]any) (SessionMessage, bool) {
	if rec == nil || asBool(rec["isSidechain"]) {
		return SessionMessage{}, false
	}
	if strings.EqualFold(asString(rec["subtype"]), "custom_title") {
		return SessionMessage{}, false
	}
	recType := strings.ToLower(strings.TrimSpace(asString(rec["type"])))
	ts := parseTimestampMs(rec["timestamp"])

	var blocks []SessionBlock
	role := recType
	if role == "model" {
		role = "assistant"
	}

	if recType == "tool_result" {
		role = "tool"
		if tcr := asMap(rec["toolCallResult"]); tcr != nil {
			callID := firstNonEmpty(asString(tcr["callId"]), asString(tcr["call_id"]), asString(tcr["id"]))
			status := "ok"
			if asBool(tcr["isError"]) || asBool(tcr["is_error"]) || asString(tcr["error"]) != "" || normalizeToolStatus(asString(tcr["status"])) == "error" {
				status = "error"
			}
			out := firstNonEmpty(
				asString(tcr["error"]),
				extractAnyText(tcr["llmContent"]),
				extractAnyText(tcr["returnDisplay"]),
				extractAnyText(tcr["output"]),
				extractAnyText(tcr["result"]),
				jsonTextFallback(tcr["llmContent"]),
			)
			blocks = append(blocks, buildToolResultBlock(callID, status, out, asInt64(tcr["durationMs"])))
		}
	}

	if msgObj := asMap(rec["message"]); msgObj != nil {
		if role == "" {
			r := strings.ToLower(strings.TrimSpace(asString(msgObj["role"])))
			if r == "model" {
				r = "assistant"
			}
			role = r
		}
		if parts := asSlice(msgObj["parts"]); len(parts) > 0 {
			for _, rawPart := range parts {
				p := asMap(rawPart)
				if p == nil {
					continue
				}
				if asBool(p["thought"]) {
					if t := asString(p["text"]); strings.TrimSpace(t) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
					}
					continue
				}
				if fc := asMap(p["functionCall"]); fc != nil {
					callID := firstNonEmpty(asString(fc["id"]), asString(p["id"]))
					name := firstNonEmpty(asString(fc["name"]), "tool")
					blocks = append(blocks, buildToolCallBlock("qwen_code", callID, name, "", fc["args"]))
					continue
				}
				if fr := asMap(p["functionResponse"]); fr != nil {
					if recType == "tool_result" && len(blocks) > 0 {
						continue
					}
					callID := firstNonEmpty(asString(fr["id"]), asString(fr["name"]))
					status := "ok"
					if resp := asMap(fr["response"]); resp != nil && (asBool(resp["isError"]) || asString(resp["error"]) != "") {
						status = "error"
					}
					blocks = append(blocks, buildToolResultBlock(callID, status, extractQwenResponseText(fr["response"]), 0))
					continue
				}
				if t := asString(p["text"]); strings.TrimSpace(t) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
		} else if t := strings.TrimSpace(extractAnyText(msgObj["content"])); t != "" {
			if role == "tool" {
				blocks = append(blocks, buildToolResultBlock("", "ok", t, 0))
			} else {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
			}
		}
	}

	if role == "system" && len(blocks) == 0 {
		if t := strings.TrimSpace(extractAnyText(firstNonNil(rec["content"], rec["text"]))); t != "" {
			blocks = append(blocks, SessionBlock{Type: BlockEvent, Text: t})
		}
	}
	if len(blocks) == 0 {
		return SessionMessage{}, false
	}

	if role == "user" {
		onlyToolResult := true
		for _, b := range blocks {
			if b.Type != BlockToolResult {
				onlyToolResult = false
				break
			}
		}
		if onlyToolResult {
			role = "tool"
		}
	}
	if role != "user" && role != "assistant" && role != "tool" && role != "system" {
		return SessionMessage{}, false
	}

	var msgMeta *MessageMeta
	if role == "assistant" {
		mm := &MessageMeta{
			Model: strFromMap(rec, "model"),
		}
		if um := asMap(rec["usageMetadata"]); um != nil {
			mm.InputTokens = asInt64(firstNonNil(um["promptTokenCount"], um["inputTokenCount"]))
			mm.OutputTokens = asInt64(firstNonNil(um["candidatesTokenCount"], um["outputTokenCount"]))
			mm.CacheReadTokens = asInt64(um["cachedContentTokenCount"])
			mm.ReasoningTokens = asInt64(um["thoughtsTokenCount"])
		}
		if isNonEmptyMessageMeta(mm) {
			msgMeta = mm
		}
	}

	return SessionMessage{
		ID:        strFromMap(rec, "uuid", "id"),
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
		Meta:      msgMeta,
	}, true
}

func loadQwenCode(meta SessionMeta) (SessionDetail, error) {
	var messages []SessionMessage
	err := readJSONLLines(meta.SourcePath, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil || asBool(rec["isSidechain"]) {
			return nil
		}
		if strings.EqualFold(asString(rec["subtype"]), "custom_title") {
			if t := extractQwenCustomTitle(rec); t != "" {
				meta.Title = t
			}
			return nil
		}
		if msg, ok := parseQwenRecordMessage(rec); ok {
			messages = append(messages, msg)
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── 7. Crush ─────────────────────────────────────────────────────────────

type crushDBTarget struct {
	projectPath string
	dbPath      string
}

func collectCrushDBTargets(env envscan.Environment) []crushDBTarget {
	var targets []crushDBTarget
	seenDB := make(map[string]bool)
	addTarget := func(projectPath, dbPath string) {
		cleanDB := filepath.Clean(strings.TrimSpace(dbPath))
		if cleanDB == "" || cleanDB == "." {
			return
		}
		key := strings.ToLower(cleanDB)
		if seenDB[key] {
			return
		}
		seenDB[key] = true
		targets = append(targets, crushDBTarget{
			projectPath: strings.TrimSpace(projectPath),
			dbPath:      cleanDB,
		})
	}

	projectFiles := dedupeCleanPaths(
		env.JoinLocalAppData("crush", "projects.json"),
		env.JoinXDGData("crush", "projects.json"),
	)
	type crushProjectEntry struct {
		Path    string `json:"path"`
		DataDir string `json:"data_dir"`
	}
	for _, pf := range projectFiles {
		raw, truncated, err := readFilePreview(pf, maxEcosystemMetaJSONBytes)
		if err != nil || truncated {
			continue
		}
		var wrapped struct {
			Projects []crushProjectEntry `json:"projects"`
		}
		var entries []crushProjectEntry
		if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Projects) > 0 {
			entries = wrapped.Projects
		} else {
			_ = json.Unmarshal(raw, &entries)
		}
		for _, proj := range entries {
			dataDir := resolveEnvLocalPath(env, proj.DataDir)
			if dataDir == "" {
				continue
			}
			addTarget(proj.Path, filepath.Join(dataDir, "crush.db"))
		}
	}

	for _, direct := range dedupeCleanPaths(
		env.JoinLocalAppData("crush", "crush.db"),
		env.JoinXDGData("crush", "crush.db"),
	) {
		addTarget("", direct)
	}
	return targets
}

func scanCrush(env envscan.Environment, cache *scanCache) []SessionMeta {
	targets := collectCrushDBTargets(env)
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, target := range targets {
		dbSz, dbMt, ok := effectiveSQLiteStat(target.dbPath)
		if !ok {
			continue
		}
		if cached, hit := cache.hitMulti(env, "crush", target.dbPath, dbSz, dbMt); hit {
			for _, m := range cached {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}
		db, err := openSQLiteReadOnly(target.dbPath)
		if err != nil {
			for _, m := range cache.fallbackMulti(env, "crush", target.dbPath) {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}
		if sqliteTableExists(db, "sessions") {
			cols := sqliteTableColumns(db, "sessions")
			selInt := func(name string) string {
				if cols[name] {
					return "COALESCE(" + name + ", 0)"
				}
				return "0"
			}
			titleExpr := "''"
			if cols["title"] {
				titleExpr = "COALESCE(title, '')"
			}
			orderCol := "rowid"
			if cols["updated_at"] {
				orderCol = "updated_at"
			}
			query := fmt.Sprintf(
				`SELECT id, %s, %s, %s, %s, %s, %s FROM sessions ORDER BY %s DESC`,
				titleExpr,
				selInt("message_count"),
				selInt("prompt_tokens"),
				selInt("completion_tokens"),
				selInt("created_at"),
				selInt("updated_at"),
				orderCol,
			)
			rows, qerr := db.Query(query)
			if qerr == nil {
				var dbMetas []SessionMeta
				for rows.Next() {
					var (
						id, title                                        string
						msgCount                                         int
						promptTokens, completionTokens, created, updated int64
					)
					if rows.Scan(&id, &title, &msgCount, &promptTokens, &completionTokens, &created, &updated) != nil {
						continue
					}
					id = strings.TrimSpace(id)
					if id == "" || seen[id] {
						continue
					}
					seen[id] = true
					meta := initSessionMeta(env, "crush", "Crush", id, "crush-sqlite")
					meta.Title = strings.TrimSpace(title)
					meta.Summary = meta.Title
					meta.ProjectDir = target.projectPath
					meta.MessageCount = msgCount
					meta.TotalInputTokens = promptTokens
					meta.TotalOutputTokens = completionTokens
					meta.CreatedAt = normalizeUnixMs(created)
					meta.LastActiveAt = normalizeUnixMs(updated)
					meta.SourcePath = formatOpenCodeSQLiteSource(target.dbPath, id)
					meta.SourceSize = dbSz
					meta.SourceMtime = dbMt
					meta.ResumeCommand = "crush --session " + QuoteShellArg(env, id)
					dbMetas = append(dbMetas, meta)
				}
				_ = rows.Close()
				enrichCrushSQLitePreviews(db, dbMetas)
				for i := range dbMetas {
					fillFileMeta(&dbMetas[i], "")
				}
				results = append(results, dbMetas...)
			} else {
				for _, m := range cache.fallbackMulti(env, "crush", target.dbPath) {
					if !seen[m.SessionID] {
						seen[m.SessionID] = true
						results = append(results, m)
					}
				}
			}
		}
		_ = db.Close()
	}
	return results
}

func enrichCrushSQLitePreviews(db *sql.DB, list []SessionMeta) {
	if db == nil || len(list) == 0 || !sqliteTableExists(db, "messages") {
		return
	}
	idxByID := make(map[string]int, len(list))
	for i := range list {
		idxByID[list[i].SessionID] = i
	}
	rows, err := db.Query(`
		WITH ranked AS (
			SELECT session_id, id, LOWER(COALESCE(role, '')) AS role, COALESCE(parts, '[]') AS parts, COALESCE(model, '') AS model,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY COALESCE(created_at, 0) ASC, rowid ASC) AS rn_asc,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY COALESCE(created_at, 0) DESC, rowid DESC) AS rn_desc
			FROM messages
		)
		SELECT session_id, id, role, parts, model
		FROM ranked
		WHERE rn_asc <= 4 OR rn_desc <= 2
		ORDER BY session_id ASC, rn_asc ASC
	`)
	if err != nil {
		return
	}
	defer rows.Close()

	msgsBySess := make(map[string][]SessionMessage, len(list))
	for rows.Next() {
		var sid, msgID, role, partsJSON, model string
		if rows.Scan(&sid, &msgID, &role, &partsJSON, &model) != nil {
			continue
		}
		idx, ok := idxByID[sid]
		if !ok {
			continue
		}
		if model != "" && list[idx].Model == "" {
			list[idx].Model = strings.TrimSpace(model)
		}
		if msg, ok := parseCrushRowMessage(msgID, role, partsJSON, model, 0); ok {
			msgsBySess[sid] = append(msgsBySess[sid], msg)
		}
	}
	for sid, msgs := range msgsBySess {
		if idx, ok := idxByID[sid]; ok && len(msgs) > 0 {
			enrichMetaPreviewFromMessages(&list[idx], msgs)
		}
	}
}

func parseCrushRowMessage(id, rawRole, partsJSON, model string, ts int64) (SessionMessage, bool) {
	role := firstNonEmpty(strings.ToLower(strings.TrimSpace(rawRole)), "assistant")
	trimmed := strings.TrimSpace(partsJSON)
	if trimmed == "" {
		return SessionMessage{}, false
	}

	var blocks []SessionBlock
	stopReason := ""
	var items []any
	if err := json.Unmarshal([]byte(trimmed), &items); err == nil {
		for _, rawItem := range items {
			item := asMap(rawItem)
			if item == nil {
				continue
			}
			pType := strings.ToLower(asString(item["type"]))
			data := asMap(item["data"])
			if data == nil {
				data = item
			}
			switch pType {
			case "text":
				if t := asString(data["text"]); strings.TrimSpace(t) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			case "reasoning":
				if t := firstNonEmpty(asString(data["thinking"]), asString(data["text"])); t != "" {
					blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
				}
			case "tool_call":
				callID := asString(data["id"])
				name := firstNonEmpty(asString(data["name"]), "tool")
				blocks = append(blocks, buildToolCallBlock("crush", callID, name, "", firstNonNil(data["input"], data["arguments"])))
			case "tool_result":
				callID := firstNonEmpty(asString(data["tool_call_id"]), asString(data["id"]))
				status := "ok"
				if asBool(data["is_error"]) {
					status = "error"
				}
				out := firstNonEmpty(asString(data["content"]), extractAnyText(data["content"]), jsonTextFallback(data["data"]))
				blocks = append(blocks, buildToolResultBlock(callID, status, out, 0))
			case "finish":
				stopReason = firstNonEmpty(asString(data["reason"]), asString(data["finish_reason"]), stopReason)
			}
		}
	} else {
		blocks = append(blocks, SessionBlock{Type: BlockText, Text: trimmed})
	}

	if role == "user" && len(blocks) > 0 {
		onlyToolResult := true
		for _, b := range blocks {
			if b.Type != BlockToolResult {
				onlyToolResult = false
				break
			}
		}
		if onlyToolResult {
			role = "tool"
		}
	}

	var msgMeta *MessageMeta
	if role == "assistant" {
		mm := &MessageMeta{
			Model:      strings.TrimSpace(model),
			StopReason: stopReason,
		}
		if isNonEmptyMessageMeta(mm) {
			msgMeta = mm
		}
	}
	if len(blocks) == 0 && (msgMeta == nil || normalizeEndStatus(msgMeta.StopReason) == SessionStatusUnknown) {
		return SessionMessage{}, false
	}
	return SessionMessage{
		ID:        id,
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
		Meta:      msgMeta,
	}, true
}

func loadCrush(meta SessionMeta) (SessionDetail, error) {
	dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID)
	if !ok {
		return SessionDetail{}, fmt.Errorf("无效的 Crush SQLite 会话源路径: %s", meta.SourcePath)
	}
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return SessionDetail{}, fmt.Errorf("打开 Crush 数据库失败: %w", err)
	}
	defer db.Close()

	if !sqliteTableExists(db, "messages") {
		return finalizeSessionDetail(meta, nil), nil
	}
	rows, err := db.Query(
		`SELECT COALESCE(id, ''), COALESCE(role, ''), COALESCE(parts, '[]'), COALESCE(model, ''), COALESCE(created_at, 0)
		 FROM messages WHERE session_id = ? ORDER BY COALESCE(created_at, 0) ASC, rowid ASC`,
		sessID,
	)
	if err != nil {
		return SessionDetail{}, err
	}
	defer rows.Close()

	var messages []SessionMessage
	for rows.Next() {
		var (
			msgID, role, partsJSON, model string
			created                       int64
		)
		if rows.Scan(&msgID, &role, &partsJSON, &model, &created) != nil {
			continue
		}
		if msg, ok := parseCrushRowMessage(msgID, role, partsJSON, model, normalizeUnixMs(created)); ok {
			messages = append(messages, msg)
		}
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── 8. MCode (MiniMax) ───────────────────────────────────────────────────

func scanMCode(env envscan.Environment, cache *scanCache) []SessionMeta {
	dbPaths := dedupeCleanPaths(
		env.JoinHome(".minimax", "v2", "sqlite", "runtime-state.sqlite"),
		env.JoinHome(".minimax", "v2", "chats", "local-runtime.sqlite"),
	)
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, dbPath := range dbPaths {
		dbSz, dbMt, ok := effectiveSQLiteStat(dbPath)
		if !ok {
			continue
		}
		if cached, hit := cache.hitMulti(env, "mcode", dbPath, dbSz, dbMt); hit {
			for _, m := range cached {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}
		db, err := openSQLiteReadOnly(dbPath)
		if err != nil {
			for _, m := range cache.fallbackMulti(env, "mcode", dbPath) {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}

		if sqliteTableExists(db, "local_runtime_sessions") {
			rows, qerr := db.Query(`SELECT session_id, COALESCE(record_json, ''), COALESCE(updated_at_ms, 0) FROM local_runtime_sessions ORDER BY updated_at_ms DESC`)
			if qerr == nil {
				var dbMetas []SessionMeta
				for rows.Next() {
					var (
						sessID, recordJSON string
						updatedMs          int64
					)
					if rows.Scan(&sessID, &recordJSON, &updatedMs) != nil {
						continue
					}
					sessID = strings.TrimSpace(sessID)
					if sessID == "" || seen[sessID] {
						continue
					}
					seen[sessID] = true

					var rec map[string]any
					if strings.TrimSpace(recordJSON) != "" {
						_ = json.Unmarshal([]byte(recordJSON), &rec)
					}

					meta := initSessionMeta(env, "mcode", "MCode", sessID, "mcode-sqlite")
					meta.Title = strFromMap(rec, "title", "name", "summary")
					meta.Summary = strFromMap(rec, "summary", "title")
					meta.ProjectDir = strFromMap(rec, "workspaceDir", "workspace_dir", "cwd", "projectDir", "project_dir", "working_dir")
					meta.Model = strFromMap(rec, "model", "modelName", "model_name")
					meta.CreatedAt = parseTimestampMs(firstNonNil(rec["createdAtMs"], rec["created_at_ms"], rec["createdAt"], rec["created_at"]))
					if updatedMs > 0 {
						meta.LastActiveAt = normalizeUnixMs(updatedMs)
					} else {
						meta.LastActiveAt = parseTimestampMs(firstNonNil(rec["updatedAtMs"], rec["updated_at_ms"], rec["updatedAt"], rec["updated_at"]))
					}
					meta.MessageCount = int(asInt64(firstNonNil(rec["messageCount"], rec["message_count"])))
					meta.SourcePath = formatOpenCodeSQLiteSource(dbPath, sessID)
					meta.SourceSize = dbSz
					meta.SourceMtime = dbMt
					dbMetas = append(dbMetas, meta)
				}
				_ = rows.Close()
				enrichMCodeSQLitePreviews(db, dbMetas)
				for i := range dbMetas {
					fillFileMeta(&dbMetas[i], "")
				}
				results = append(results, dbMetas...)
			} else {
				for _, m := range cache.fallbackMulti(env, "mcode", dbPath) {
					if !seen[m.SessionID] {
						seen[m.SessionID] = true
						results = append(results, m)
					}
				}
			}
		}
		_ = db.Close()
	}
	return results
}

func enrichMCodeSQLitePreviews(db *sql.DB, list []SessionMeta) {
	if db == nil || len(list) == 0 {
		return
	}
	idxByID := make(map[string]int, len(list))
	for i := range list {
		idxByID[list[i].SessionID] = i
	}
	enriched := make(map[string]bool, len(list))

	if sqliteTableExists(db, "local_runtime_message_rows") {
		if cRows, err := db.Query(`SELECT session_id, COUNT(*) FROM local_runtime_message_rows GROUP BY session_id`); err == nil {
			for cRows.Next() {
				var sid string
				var cnt int
				if cRows.Scan(&sid, &cnt) == nil {
					if idx, ok := idxByID[sid]; ok && cnt > 0 {
						list[idx].MessageCount = cnt
					}
				}
			}
			_ = cRows.Close()
		}
		rows, err := db.Query(`
			WITH ranked AS (
				SELECT session_id, COALESCE(msg_id, '') AS msg_id, COALESCE(role, '') AS role,
				       COALESCE(created_at_ms, 0) AS created_at_ms, COALESCE(data_json, '') AS data_json,
				       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY COALESCE(created_at_ms, 0) ASC, id ASC) AS rn_asc,
				       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY COALESCE(created_at_ms, 0) DESC, id DESC) AS rn_desc
				FROM local_runtime_message_rows
			)
			SELECT session_id, msg_id, role, created_at_ms, data_json
			FROM ranked
			WHERE rn_asc <= 4 OR rn_desc <= 2
			ORDER BY session_id ASC, rn_asc ASC
		`)
		if err == nil {
			msgsBySess := make(map[string][]SessionMessage, len(list))
			for rows.Next() {
				var sid, msgID, role, dataJSON string
				var createdMs int64
				if rows.Scan(&sid, &msgID, &role, &createdMs, &dataJSON) != nil {
					continue
				}
				if _, ok := idxByID[sid]; !ok {
					continue
				}
				var obj map[string]any
				if json.Unmarshal([]byte(dataJSON), &obj) != nil {
					continue
				}
				if msg, ok := parseMCodeAgentMessage(msgID, role, normalizeUnixMs(createdMs), obj); ok {
					msgsBySess[sid] = append(msgsBySess[sid], msg)
				}
			}
			_ = rows.Close()
			for sid, msgs := range msgsBySess {
				if idx, ok := idxByID[sid]; ok && len(msgs) > 0 {
					enrichMetaPreviewFromMessages(&list[idx], msgs)
					enriched[sid] = true
				}
			}
		}
	}

	if sqliteTableExists(db, "local_runtime_messages") {
		rows, err := db.Query(`SELECT session_id, COALESCE(display_messages_json, '') FROM local_runtime_messages`)
		if err == nil {
			for rows.Next() {
				var sid, rawJSON string
				if rows.Scan(&sid, &rawJSON) != nil || enriched[sid] {
					continue
				}
				idx, ok := idxByID[sid]
				if !ok || strings.TrimSpace(rawJSON) == "" {
					continue
				}
				msgs := parseMCodeDisplayMessages(rawJSON)
				if len(msgs) > 0 {
					if list[idx].MessageCount == 0 {
						list[idx].MessageCount = len(msgs)
					}
					enrichMetaPreviewFromMessages(&list[idx], msgs)
				}
			}
			_ = rows.Close()
		}
	}
}

func parseMCodeDisplayMessages(rawJSON string) []SessionMessage {
	var rawList []any
	if json.Unmarshal([]byte(rawJSON), &rawList) != nil {
		return nil
	}
	msgs := make([]SessionMessage, 0, len(rawList))
	for _, item := range rawList {
		obj := asMap(item)
		if obj == nil {
			continue
		}
		msgID := strFromMap(obj, "msg_id", "msgId", "id")
		role := strFromMap(obj, "role")
		ts := parseTimestampMs(firstNonNil(obj["created_at_ms"], obj["createdAtMs"], obj["timestamp"]))
		if msg, ok := parseMCodeAgentMessage(msgID, role, ts, obj); ok {
			msgs = append(msgs, msg)
		}
	}
	return msgs
}

func parseMCodeAgentMessage(rowMsgID, rowRole string, ts int64, obj map[string]any) (SessionMessage, bool) {
	if obj == nil {
		return SessionMessage{}, false
	}
	role := firstNonEmpty(strings.ToLower(strings.TrimSpace(asString(obj["role"]))), strings.ToLower(strings.TrimSpace(rowRole)), "assistant")
	msgID := firstNonEmpty(asString(obj["msg_id"]), asString(obj["id"]), rowMsgID)
	if ts == 0 {
		ts = parseTimestampMs(firstNonNil(obj["created_at_ms"], obj["createdAtMs"], obj["timestamp"]))
	}

	var blocks []SessionBlock
	if think := firstNonEmpty(asString(obj["thinking_content"]), asString(obj["thinkingContent"]), asString(obj["reasoning_content"])); think != "" {
		blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: think})
	}

	contentVal := firstNonNil(obj["msg_content"], obj["msgContent"], obj["content"])
	if text := strings.TrimSpace(extractAnyText(contentVal)); text != "" {
		if role == "tool" {
			blocks = append(blocks, buildToolResultBlock(asString(obj["tool_call_id"]), "ok", text, 0))
		} else {
			blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
		}
	}

	rawToolCalls := firstNonNil(obj["tool_calls"], obj["toolCalls"])
	for _, rawTC := range asSlice(rawToolCalls) {
		tc := asMap(rawTC)
		if tc == nil {
			continue
		}
		tcID := firstNonEmpty(asString(tc["tool_call_id"]), asString(tc["toolCallId"]), asString(tc["id"]))
		tcName := firstNonEmpty(asString(tc["tool_name"]), asString(tc["toolName"]), asString(tc["name"]), "tool")
		tcArgs := firstNonNil(tc["tool_call_args"], tc["toolCallArgs"], tc["arguments"], tc["args"], tc["input"])
		blocks = append(blocks, buildToolCallBlock("mcode", tcID, tcName, "", tcArgs))

		resData := firstNonNil(tc["tool_call_result_data"], tc["toolCallResultData"], tc["result"], tc["output"])
		resStatus := firstNonEmpty(asString(tc["tool_call_status"]), asString(tc["toolCallStatus"]), asString(tc["status"]))
		resText := jsonTextFallback(resData)
		if resText != "" || resStatus != "" {
			blocks = append(blocks, buildToolResultBlock(tcID, firstNonEmpty(resStatus, "ok"), resText, 0))
		}
	}

	var msgMeta *MessageMeta
	if role == "assistant" {
		mm := &MessageMeta{
			Model:      strFromMap(obj, "model", "model_name"),
			StopReason: strFromMap(obj, "stop_reason", "finish_reason"),
		}
		if usage := asMap(obj["usage"]); usage != nil {
			mm.InputTokens = asInt64(firstNonNil(usage["input_tokens"], usage["prompt_tokens"], usage["inputTokens"], usage["promptTokens"]))
			mm.OutputTokens = asInt64(firstNonNil(usage["output_tokens"], usage["completion_tokens"], usage["outputTokens"], usage["completionTokens"]))
			mm.CacheReadTokens = asInt64(firstNonNil(usage["cache_read_tokens"], usage["cache_read_input_tokens"], usage["cacheReadTokens"]))
			mm.ReasoningTokens = asInt64(firstNonNil(usage["reasoning_tokens"], usage["reasoningTokens"]))
		}
		if isNonEmptyMessageMeta(mm) {
			msgMeta = mm
		}
	}

	if len(blocks) == 0 {
		return SessionMessage{}, false
	}
	return SessionMessage{
		ID:        msgID,
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
		Meta:      msgMeta,
	}, true
}

func loadMCode(meta SessionMeta) (SessionDetail, error) {
	dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID)
	if !ok {
		return SessionDetail{}, fmt.Errorf("无效的 MCode SQLite 会话源路径: %s", meta.SourcePath)
	}
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return SessionDetail{}, fmt.Errorf("打开 MCode 数据库失败: %w", err)
	}
	defer db.Close()

	var messages []SessionMessage
	if sqliteTableExists(db, "local_runtime_message_rows") {
		rows, qerr := db.Query(
			`SELECT COALESCE(msg_id, ''), COALESCE(role, ''), COALESCE(created_at_ms, 0), COALESCE(data_json, '')
			 FROM local_runtime_message_rows WHERE session_id = ? ORDER BY COALESCE(created_at_ms, 0) ASC, id ASC`,
			sessID,
		)
		if qerr == nil {
			for rows.Next() {
				var msgID, role, dataJSON string
				var createdMs int64
				if rows.Scan(&msgID, &role, &createdMs, &dataJSON) != nil {
					continue
				}
				var obj map[string]any
				if json.Unmarshal([]byte(dataJSON), &obj) != nil {
					continue
				}
				if msg, ok := parseMCodeAgentMessage(msgID, role, normalizeUnixMs(createdMs), obj); ok {
					messages = append(messages, msg)
				}
			}
			_ = rows.Close()
		}
	}

	if len(messages) == 0 && sqliteTableExists(db, "local_runtime_messages") {
		var rawDisplay string
		if err := db.QueryRow(`SELECT COALESCE(display_messages_json, '') FROM local_runtime_messages WHERE session_id = ?`, sessID).Scan(&rawDisplay); err == nil && strings.TrimSpace(rawDisplay) != "" {
			messages = parseMCodeDisplayMessages(rawDisplay)
		}
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── 9. Mistral Vibe ──────────────────────────────────────────────────────

func scanMistralVibe(env envscan.Environment, cache *scanCache) []SessionMeta {
	root := env.JoinHome(".vibe", "logs", "session")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	scanSessionDir := func(dir, fallbackID string, unified bool) {
		metaPath := filepath.Join(dir, "meta.json")
		msgPath := filepath.Join(dir, "messages.jsonl")

		var sourcePath string
		var statSize, statMtime int64
		var logFiles []string

		if mInfo, merr := os.Stat(msgPath); merr == nil && !mInfo.IsDir() {
			sourcePath = msgPath
			statSize = mInfo.Size()
			statMtime = mInfo.ModTime().UnixMilli()
			logFiles = []string{msgPath}
		} else if unified {
			logFiles = listMistralVibeLogFiles(dir)
			if len(logFiles) == 1 {
				if lInfo, lerr := os.Stat(logFiles[0]); lerr == nil && !lInfo.IsDir() {
					sourcePath = logFiles[0]
					statSize = lInfo.Size()
					statMtime = lInfo.ModTime().UnixMilli()
				}
			}
			if sourcePath == "" {
				metaInfo, merr := os.Stat(metaPath)
				if merr != nil || metaInfo.IsDir() {
					return
				}
				sourcePath = metaPath
				statSize = metaInfo.Size()
				statMtime = metaInfo.ModTime().UnixMilli()
				for _, lf := range logFiles {
					if lInfo, lerr := os.Stat(lf); lerr == nil && !lInfo.IsDir() {
						statSize += lInfo.Size()
						if lm := lInfo.ModTime().UnixMilli(); lm > statMtime {
							statMtime = lm
						}
					}
				}
			}
		} else {
			return
		}

		if cached, hit := cache.hit(env, sourcePath, statSize, statMtime); hit && !seen[cached.SessionID] {
			seen[cached.SessionID] = true
			results = append(results, cached)
			return
		}

		var metaDoc map[string]any
		if raw, truncated, rerr := readFilePreview(metaPath, maxEcosystemMetaJSONBytes); rerr == nil && !truncated {
			_ = json.Unmarshal(raw, &metaDoc)
		}

		sessID := firstNonEmpty(strFromMap(metaDoc, "session_id", "sessionId", "id"), fallbackID)
		if sessID == "" || seen[sessID] {
			return
		}
		seen[sessID] = true

		meta := initSessionMeta(env, "mistral_vibe", "Mistral Vibe", sessID, "mistral-vibe-jsonl")
		if metaDoc != nil {
			meta.Title = strFromMap(metaDoc, "title")
			meta.ProjectDir = strFromMap(metaDoc, "origin_directory", "working_directory", "cwd")
			if meta.ProjectDir == "" {
				if envObj := asMap(metaDoc["environment"]); envObj != nil {
					meta.ProjectDir = strFromMap(envObj, "working_directory", "cwd")
				}
			}
			meta.Model = strFromMap(metaDoc, "model", "active_model")
			if meta.Model == "" {
				if cfgObj := asMap(metaDoc["config"]); cfgObj != nil {
					meta.Model = strFromMap(cfgObj, "active_model", "model")
				}
			}
			meta.CreatedAt = parseTimestampMs(firstNonNil(metaDoc["start_time"], metaDoc["created_at"]))
			meta.LastActiveAt = parseTimestampMs(firstNonNil(metaDoc["end_time"], metaDoc["updated_at"]))
			if tu := asMap(firstNonNil(metaDoc["token_usage"], metaDoc["stats"])); tu != nil {
				meta.TotalInputTokens = asInt64(firstNonNil(tu["input_tokens"], tu["prompt_tokens"], tu["session_prompt_tokens"]))
				meta.TotalOutputTokens = asInt64(firstNonNil(tu["output_tokens"], tu["completion_tokens"], tu["session_completion_tokens"]))
			}
		}

		if len(logFiles) > 0 {
			firstLog := logFiles[0]
			lastLog := logFiles[len(logFiles)-1]
			if head, _, herr := readHeadTailLines(firstLog, 20, 0); herr == nil {
				for _, line := range head {
					var rec map[string]any
					if json.Unmarshal([]byte(line), &rec) != nil {
						continue
					}
					if msg, ok := parseMistralVibeRecord(rec); ok && msg.Role == "user" {
						if txt := strings.TrimSpace(extractMessagePrimaryText(msg)); txt != "" {
							meta.FirstMessage = txt
							break
						}
					}
				}
			}
			if _, tail, terr := readHeadTailLines(lastLog, 0, 24); terr == nil {
				decidedEnd := false
				for i := len(tail) - 1; i >= 0; i-- {
					var rec map[string]any
					if json.Unmarshal([]byte(tail[i]), &rec) != nil {
						continue
					}
					if ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["ts"])); ts > meta.LastActiveAt {
						meta.LastActiveAt = ts
					}
					msg, ok := parseMistralVibeRecord(rec)
					if !ok || msg.Injected {
						continue
					}
					if !decidedEnd {
						if st := inferMessageEndStatus(msg); st != SessionStatusUnknown {
							meta.EndStatus = st
							decidedEnd = true
						}
					}
					if meta.LastMessage == "" {
						if txt := strings.TrimSpace(extractMessagePrimaryText(msg)); txt != "" {
							meta.LastMessage = txt
							meta.LastMessageRole = msg.Role
						}
					}
				}
			}
		}

		meta.Title = firstNonEmpty(meta.Title, meta.FirstMessage)
		meta.Summary = firstNonEmpty(meta.Summary, meta.LastMessage, meta.FirstMessage)
		meta.ResumeCommand = "vibe --resume " + QuoteShellArg(env, sessID)
		fillFileMetaKnownStat(&meta, sourcePath, statSize, statMtime)
		results = append(results, meta)
	}

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if strings.EqualFold(e.Name(), "unified") {
			unifiedDir := filepath.Join(root, e.Name())
			uEntries, uerr := os.ReadDir(unifiedDir)
			if uerr != nil {
				continue
			}
			for _, ue := range uEntries {
				if ue.IsDir() {
					scanSessionDir(filepath.Join(unifiedDir, ue.Name()), ue.Name(), true)
				}
			}
			continue
		}
		scanSessionDir(filepath.Join(root, e.Name()), e.Name(), false)
	}
	return results
}

func listMistralVibeLogFiles(sessionDir string) []string {
	logsDir := filepath.Join(sessionDir, "logs")
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && vibeLogName.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = filepath.Join(logsDir, n)
	}
	return paths
}

func parseMistralVibeRecord(rec map[string]any) (SessionMessage, bool) {
	if rec == nil {
		return SessionMessage{}, false
	}
	obj := rec
	if nested := asMap(rec["message"]); nested != nil && asString(obj["role"]) == "" {
		obj = nested
	}
	role := strings.ToLower(strings.TrimSpace(asString(obj["role"])))
	if role != "user" && role != "assistant" && role != "tool" && role != "system" {
		return SessionMessage{}, false
	}
	ts := parseTimestampMs(firstNonNil(rec["timestamp"], obj["timestamp"], rec["ts"]))

	var blocks []SessionBlock
	if rc := strings.TrimSpace(asString(obj["reasoning_content"])); rc != "" {
		blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: rc})
	}

	if role == "tool" {
		callID := firstNonEmpty(asString(obj["tool_call_id"]), asString(obj["toolCallId"]), asString(obj["name"]))
		status := "ok"
		if asBool(obj["is_error"]) || asString(obj["error"]) != "" {
			status = "error"
		}
		out := firstNonEmpty(asString(obj["error"]), strings.TrimSpace(extractAnyText(obj["content"])))
		if out != "" || callID != "" {
			blocks = append(blocks, buildToolResultBlock(callID, status, out, 0))
		}
	} else {
		switch content := obj["content"].(type) {
		case string:
			if strings.TrimSpace(content) != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
			}
		case []any:
			for _, rawPart := range content {
				p := asMap(rawPart)
				if p == nil {
					if s, ok := rawPart.(string); ok && strings.TrimSpace(s) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
					}
					continue
				}
				switch strings.ToLower(asString(p["type"])) {
				case "text":
					if t := asString(p["text"]); strings.TrimSpace(t) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
				case "thinking", "reasoning":
					if t := firstNonEmpty(asString(p["thinking"]), asString(p["text"])); t != "" {
						blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
					}
				default:
					if t := asString(p["text"]); strings.TrimSpace(t) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
				}
			}
		}
	}

	if rawCalls := firstNonNil(obj["tool_calls"], obj["toolCalls"]); rawCalls != nil {
		blocks = append(blocks, parseOpenAIToolCalls("mistral_vibe", rawCalls)...)
	}

	var msgMeta *MessageMeta
	if role == "assistant" {
		mm := &MessageMeta{
			Model:      strFromMap(obj, "model"),
			StopReason: strFromMap(obj, "finish_reason", "stop_reason"),
		}
		if usage := asMap(firstNonNil(obj["usage"], rec["usage"])); usage != nil {
			mm.InputTokens = asInt64(firstNonNil(usage["input_tokens"], usage["prompt_tokens"]))
			mm.OutputTokens = asInt64(firstNonNil(usage["output_tokens"], usage["completion_tokens"]))
		}
		if isNonEmptyMessageMeta(mm) {
			msgMeta = mm
		}
	}

	if len(blocks) == 0 {
		return SessionMessage{}, false
	}
	return SessionMessage{
		ID:        strFromMap(obj, "id"),
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
		Meta:      msgMeta,
	}, true
}

func loadMistralVibe(meta SessionMeta) (SessionDetail, error) {
	var files []string
	if strings.EqualFold(filepath.Base(meta.SourcePath), "meta.json") {
		dir := filepath.Dir(meta.SourcePath)
		msgPath := filepath.Join(dir, "messages.jsonl")
		if info, err := os.Stat(msgPath); err == nil && !info.IsDir() {
			files = append(files, msgPath)
		}
		files = append(files, listMistralVibeLogFiles(dir)...)
	} else {
		files = []string{meta.SourcePath}
	}

	var messages []SessionMessage
	for _, fpath := range files {
		err := readJSONLLines(fpath, func(line []byte) error {
			var rec map[string]any
			if json.Unmarshal(line, &rec) != nil {
				return nil
			}
			if msg, ok := parseMistralVibeRecord(rec); ok {
				messages = append(messages, msg)
			}
			return nil
		})
		if err != nil {
			return SessionDetail{}, err
		}
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── 10. Zed AI ───────────────────────────────────────────────────────────

func scanZed(env envscan.Environment, cache *scanCache) []SessionMeta {
	dbPaths := dedupeCleanPaths(
		env.JoinLocalAppData("Zed", "threads", "threads.db"),
		env.JoinXDGData("zed", "threads", "threads.db"),
	)
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, dbPath := range dbPaths {
		dbSz, dbMt, ok := effectiveSQLiteStat(dbPath)
		if !ok {
			continue
		}
		if cached, hit := cache.hitMulti(env, "zed", dbPath, dbSz, dbMt); hit {
			for _, m := range cached {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}
		db, err := openSQLiteReadOnly(dbPath)
		if err != nil {
			for _, m := range cache.fallbackMulti(env, "zed", dbPath) {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					results = append(results, m)
				}
			}
			continue
		}

		if sqliteTableExists(db, "threads") {
			cols := sqliteTableColumns(db, "threads")
			selText := func(name string) string {
				if cols[name] {
					return "COALESCE(" + name + ", '')"
				}
				return "''"
			}
			selAny := func(name string) string {
				if cols[name] {
					return name
				}
				return "''"
			}
			orderCol := "rowid"
			if cols["updated_at"] {
				orderCol = "updated_at"
			}
			// 轻量索引查询：严禁在列表扫描阶段读取 data BLOB
			query := fmt.Sprintf(
				`SELECT %s, %s, %s, %s, %s FROM threads ORDER BY %s DESC`,
				selText("id"),
				selText("folder_paths"),
				selText("summary"),
				selAny("updated_at"),
				selAny("created_at"),
				orderCol,
			)
			rows, qerr := db.Query(query)
			if qerr == nil {
				for rows.Next() {
					var (
						id, folderPaths, summary string
						updatedRaw, createdRaw   any
					)
					if rows.Scan(&id, &folderPaths, &summary, &updatedRaw, &createdRaw) != nil {
						continue
					}
					id = strings.TrimSpace(id)
					if id == "" || seen[id] {
						continue
					}
					seen[id] = true

					meta := initSessionMeta(env, "zed", "Zed AI", id, "zed-sqlite")
					meta.Title = strings.TrimSpace(summary)
					meta.Summary = meta.Title
					meta.ProjectDir = extractZedProjectDir(folderPaths)
					meta.CreatedAt = parseTimestampMs(createdRaw)
					meta.LastActiveAt = parseTimestampMs(updatedRaw)
					meta.SourcePath = formatOpenCodeSQLiteSource(dbPath, id)
					meta.SourceSize = dbSz
					meta.SourceMtime = dbMt
					fillFileMeta(&meta, "")
					results = append(results, meta)
				}
				_ = rows.Close()
			} else {
				for _, m := range cache.fallbackMulti(env, "zed", dbPath) {
					if !seen[m.SessionID] {
						seen[m.SessionID] = true
						results = append(results, m)
					}
				}
			}
		}
		_ = db.Close()
	}
	return results
}

func extractZedProjectDir(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "[") {
		var arr []string
		if json.Unmarshal([]byte(s), &arr) == nil {
			for _, p := range arr {
				if t := strings.TrimSpace(p); t != "" {
					return t
				}
			}
		}
	}
	if strings.HasPrefix(s, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(s), &obj) == nil {
			for _, key := range []string{"paths", "folders", "worktrees"} {
				for _, item := range asSlice(obj[key]) {
					if t := strings.TrimSpace(asString(item)); t != "" {
						return t
					}
				}
			}
		}
	}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == 0 }) {
		if t := strings.TrimSpace(part); t != "" {
			return t
		}
	}
	return ""
}

func extractZedToolResultContent(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case map[string]any:
		if t := asString(val["Text"]); strings.TrimSpace(t) != "" {
			return t
		}
		if t := asString(val["text"]); strings.TrimSpace(t) != "" {
			return t
		}
		if val["Image"] != nil {
			return "[image]"
		}
		return jsonTextFallback(val)
	case []any:
		var parts []string
		for _, item := range val {
			if s := strings.TrimSpace(extractZedToolResultContent(item)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return jsonTextFallback(v)
	}
}

func parseZedThreadJSON(raw []byte, meta *SessionMeta) ([]SessionMessage, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, nil
	}
	if meta != nil {
		if title := strFromMap(doc, "title", "summary"); title != "" && meta.Title == "" {
			meta.Title = title
		}
		if m := asMap(doc["model"]); m != nil {
			provider := strFromMap(m, "provider")
			modelName := strFromMap(m, "model", "name")
			if provider != "" && modelName != "" && !strings.Contains(modelName, "/") {
				meta.Model = provider + "/" + modelName
			} else if modelName != "" {
				meta.Model = modelName
			}
		} else if s := strFromMap(doc, "model"); s != "" {
			meta.Model = s
		}
		if cu := asMap(firstNonNil(doc["cumulative_token_usage"], doc["token_usage"])); cu != nil {
			if meta.TotalInputTokens == 0 {
				meta.TotalInputTokens = asInt64(firstNonNil(cu["input_tokens"], cu["prompt_tokens"]))
			}
			if meta.TotalOutputTokens == 0 {
				meta.TotalOutputTokens = asInt64(firstNonNil(cu["output_tokens"], cu["completion_tokens"]))
			}
		}
	}

	var messages []SessionMessage
	for _, rawMsg := range asSlice(doc["messages"]) {
		m := asMap(rawMsg)
		if m == nil {
			continue
		}

		// Zed 0.3.0+ externally-tagged Rust enum: {"User": {...}} / {"Agent": {...}}
		if userObj := asMap(m["User"]); userObj != nil {
			var blocks []SessionBlock
			for _, rawPart := range asSlice(userObj["content"]) {
				if s, ok := rawPart.(string); ok {
					if strings.TrimSpace(s) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
					}
					continue
				}
				part := asMap(rawPart)
				if part == nil {
					continue
				}
				if t, ok := part["Text"].(string); ok {
					if strings.TrimSpace(t) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
					continue
				}
				if mention := asMap(part["Mention"]); mention != nil {
					if t := firstNonEmpty(asString(mention["content"]), asString(mention["uri"])); t != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
					continue
				}
				if t := asString(part["text"]); strings.TrimSpace(t) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
			if len(blocks) > 0 {
				messages = append(messages, SessionMessage{
					ID:     asString(userObj["id"]),
					Role:   "user",
					Blocks: blocks,
				})
			}
			continue
		}

		if agentObj := asMap(m["Agent"]); agentObj != nil {
			var blocks []SessionBlock
			toolResults := asMap(agentObj["tool_results"])
			consumedResults := make(map[string]bool)

			emitToolResult := func(id string, rawRes any) {
				res := asMap(rawRes)
				if res == nil {
					return
				}
				resID := firstNonEmpty(asString(res["tool_use_id"]), id)
				status := "ok"
				if asBool(res["is_error"]) {
					status = "error"
				}
				out := firstNonEmpty(
					extractZedToolResultContent(res["content"]),
					extractZedToolResultContent(res["output"]),
				)
				blocks = append(blocks, buildToolResultBlock(resID, status, out, 0))
			}

			for _, rawPart := range asSlice(agentObj["content"]) {
				if s, ok := rawPart.(string); ok {
					if strings.TrimSpace(s) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
					}
					continue
				}
				part := asMap(rawPart)
				if part == nil {
					continue
				}
				if t, ok := part["Text"].(string); ok {
					if strings.TrimSpace(t) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
					continue
				}
				if thObj := asMap(part["Thinking"]); thObj != nil {
					if t := firstNonEmpty(asString(thObj["text"]), asString(thObj["thinking"])); t != "" {
						blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
					}
					continue
				}
				if thStr, ok := part["Thinking"].(string); ok && strings.TrimSpace(thStr) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: thStr})
					continue
				}
				if part["RedactedThinking"] != nil {
					blocks = append(blocks, SessionBlock{Type: BlockThinking, Redacted: true, Text: "[redacted]"})
					continue
				}
				if tu := asMap(part["ToolUse"]); tu != nil {
					callID := asString(tu["id"])
					name := firstNonEmpty(asString(tu["name"]), "tool")
					input := firstNonNil(tu["input"], tu["raw_input"])
					blocks = append(blocks, buildToolCallBlock("zed", callID, name, "", input))
					if toolResults != nil && callID != "" {
						if rawRes, ok := toolResults[callID]; ok {
							consumedResults[callID] = true
							emitToolResult(callID, rawRes)
						}
					}
					continue
				}
			}

			if len(toolResults) > 0 {
				var remainKeys []string
				for k := range toolResults {
					if !consumedResults[k] {
						remainKeys = append(remainKeys, k)
					}
				}
				sort.Strings(remainKeys)
				for _, k := range remainKeys {
					emitToolResult(k, toolResults[k])
				}
			}

			if len(blocks) > 0 {
				messages = append(messages, SessionMessage{
					Role:   "assistant",
					Blocks: blocks,
				})
			}
			continue
		}

		// Legacy Zed DbThread 格式：messages[].{role, segments}
		role := strings.ToLower(strings.TrimSpace(asString(m["role"])))
		if role == "" {
			continue
		}
		var blocks []SessionBlock
		if segs := asSlice(m["segments"]); len(segs) > 0 {
			for _, rawSeg := range segs {
				seg := asMap(rawSeg)
				if seg == nil {
					if s, ok := rawSeg.(string); ok && strings.TrimSpace(s) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
					}
					continue
				}
				segType := strings.ToLower(asString(seg["type"]))
				if segType == "thinking" || seg["Thinking"] != nil {
					if t := firstNonEmpty(asString(seg["text"]), asString(seg["Thinking"])); t != "" {
						blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
					}
					continue
				}
				if t := firstNonEmpty(asString(seg["text"]), asString(seg["Text"])); t != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
		} else if t := strings.TrimSpace(extractAnyText(firstNonNil(m["content"], m["text"]))); t != "" {
			blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
		}

		if len(blocks) > 0 {
			messages = append(messages, SessionMessage{
				ID:        asString(m["id"]),
				Role:      role,
				Timestamp: parseTimestampMs(m["timestamp"]),
				Injected:  role == "system",
				Blocks:    blocks,
			})
		}
	}
	return messages, nil
}

func loadZed(meta SessionMeta) (SessionDetail, error) {
	dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID)
	if !ok {
		return SessionDetail{}, fmt.Errorf("无效的 Zed SQLite 会话源路径: %s", meta.SourcePath)
	}
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return SessionDetail{}, fmt.Errorf("打开 Zed 数据库失败: %w", err)
	}
	defer db.Close()

	query := `SELECT COALESCE(data_type, ''), data FROM threads WHERE id = ?`
	if !sqliteColumnExists(db, "threads", "data_type") {
		query = `SELECT '', data FROM threads WHERE id = ?`
	}
	var (
		dataType string
		rawData  []byte
	)
	if err := db.QueryRow(query, sessID).Scan(&dataType, &rawData); err != nil {
		return SessionDetail{}, err
	}
	payload := rawData
	if strings.EqualFold(strings.TrimSpace(dataType), "zstd") || hasZstdMagic(rawData) {
		decompressed, derr := decompressZstdBytes(rawData)
		if derr != nil {
			return SessionDetail{}, fmt.Errorf("解压 Zed zstd 会话数据失败: %w", derr)
		}
		payload = decompressed
	}
	messages, err := parseZedThreadJSON(payload, &meta)
	if err != nil {
		return SessionDetail{}, err
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── 11. DSH (DeepSeek Harness) ───────────────────────────────────────────

func parseDSHSessionFilename(name string) (version int, compressed bool, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if !strings.HasPrefix(lower, "session.") {
		return 0, false, false
	}
	rest := strings.TrimPrefix(lower, "session.")
	if strings.HasSuffix(rest, ".zstd") {
		compressed = true
		rest = strings.TrimSuffix(rest, ".zstd")
	}
	if rest == "jsonl" {
		return 0, compressed, true
	}
	if strings.HasPrefix(rest, "v") && strings.HasSuffix(rest, ".jsonl") {
		numStr := strings.TrimSuffix(strings.TrimPrefix(rest, "v"), ".jsonl")
		if v, err := strconv.Atoi(numStr); err == nil && v >= 0 {
			return v, compressed, true
		}
	}
	return 0, false, false
}

func pickBestDSHSessionFile(dir string) (string, os.FileInfo, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, false
	}
	var (
		bestPath       string
		bestInfo       os.FileInfo
		bestVersion    = -1
		bestCompressed bool
		bestMtime      int64
	)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ver, comp, ok := parseDSHSessionFilename(e.Name())
		if !ok {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.Size() == 0 {
			continue
		}
		mtime := info.ModTime().UnixMilli()
		better := false
		if bestInfo == nil || ver > bestVersion {
			better = true
		} else if ver == bestVersion {
			if mtime > bestMtime || (mtime == bestMtime && comp && !bestCompressed) {
				better = true
			}
		}
		if better {
			bestPath = filepath.Join(dir, e.Name())
			bestInfo = info
			bestVersion = ver
			bestCompressed = comp
			bestMtime = mtime
		}
	}
	if bestInfo == nil {
		return "", nil, false
	}
	return bestPath, bestInfo, true
}

func readDSHJSONLLines(path string, maxDecompressed int64, fn func(line []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var reader io.Reader = f
	if strings.HasSuffix(strings.ToLower(path), ".zstd") {
		dec, derr := zstd.NewReader(f)
		if derr != nil {
			return derr
		}
		defer dec.Close()
		reader = dec
	}
	if maxDecompressed > 0 {
		reader = io.LimitReader(reader, maxDecompressed)
	}
	return readJSONLReader(reader, fn)
}

func scanDSH(env envscan.Environment, cache *scanCache) []SessionMeta {
	root := env.JoinHome(".dsh", "sessions")
	buckets, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	scanDir := func(sessionDir, fallbackID string) {
		filePath, info, ok := pickBestDSHSessionFile(sessionDir)
		if !ok {
			return
		}
		size, mtime := info.Size(), info.ModTime().UnixMilli()
		if cached, hit := cache.hit(env, filePath, size, mtime); hit && !seen[cached.SessionID] {
			seen[cached.SessionID] = true
			results = append(results, cached)
			return
		}

		var (
			sessionID    string
			projectDir   string
			title        string
			model        string
			firstUser    string
			lastMsg      string
			lastRole     string
			endStatus    string
			createdAt    int64
			lastActiveAt int64
			msgCount     int
		)

		consumeRecord := func(line []byte) error {
			var rec map[string]any
			if json.Unmarshal(line, &rec) != nil {
				return nil
			}
			ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["ts"], rec["createdAt"], rec["created_at"]))
			if ts > 0 {
				if createdAt == 0 {
					createdAt = ts
				}
				if ts > lastActiveAt {
					lastActiveAt = ts
				}
			}
			data := dshEventPayload(rec)
			switch strings.ToLower(strings.TrimSpace(asString(rec["type"]))) {
			case "session":
				sessionID = firstNonEmpty(sessionID, strFromMap(rec, "id", "sessionId"), strFromMap(data, "id", "sessionId"))
				projectDir = firstNonEmpty(projectDir, strFromMap(rec, "cwd", "workingDir"), strFromMap(data, "cwd", "workingDir"))
				title = firstNonEmpty(title, strFromMap(rec, "title"), strFromMap(data, "title"))
				model = firstNonEmpty(model, strFromMap(rec, "model"), strFromMap(data, "model"))
				if ct := parseTimestampMs(firstNonNil(rec["createdAt"], rec["created_at"], data["createdAt"])); ct > 0 {
					createdAt = ct
				}
			case "session/title":
				if t := firstNonEmpty(strFromMap(rec, "title"), strFromMap(data, "title")); t != "" {
					title = t
				}
			case "user/message":
				if msg, ok := parseDSHRecordMessage(rec); ok {
					msgCount++
					txt := strings.TrimSpace(extractMessagePrimaryText(msg))
					if firstUser == "" && txt != "" {
						firstUser = txt
					}
					if txt != "" {
						lastMsg = txt
						lastRole = "user"
					}
					endStatus = SessionStatusWaitingReply
				}
			case "assistant/message":
				if msg, ok := parseDSHRecordMessage(rec); ok {
					msgCount++
					if msg.Meta != nil && msg.Meta.Model != "" {
						model = msg.Meta.Model
					}
					if txt := strings.TrimSpace(extractMessagePrimaryText(msg)); txt != "" {
						lastMsg = txt
						lastRole = "assistant"
					}
					if st := inferMessageEndStatus(msg); st != SessionStatusUnknown {
						endStatus = st
					}
				}
			case "tool/call":
				if msg, ok := parseDSHRecordMessage(rec); ok {
					msgCount++
					if txt := strings.TrimSpace(extractMessagePrimaryText(msg)); txt != "" {
						lastMsg = txt
						lastRole = "tool"
					}
					endStatus = SessionStatusToolPending
				}
			case "tool/result":
				if msg, ok := parseDSHRecordMessage(rec); ok {
					msgCount++
					if txt := strings.TrimSpace(extractMessagePrimaryText(msg)); txt != "" {
						lastMsg = txt
						lastRole = "tool"
					}
					if st := inferMessageEndStatus(msg); st != SessionStatusUnknown {
						endStatus = st
					}
				}
			case "turn/end":
				reason := firstNonEmpty(strFromMap(rec, "reason", "status", "stopReason"), strFromMap(data, "reason", "status", "stopReason"))
				if st := normalizeEndStatus(reason); st != SessionStatusUnknown {
					endStatus = st
				}
			}
			return nil
		}

		if err := readDSHJSONLLines(filePath, maxDSHDecompressedScanCap, consumeRecord); err != nil {
			if fb, ok := cache.fallbackPath(env, filePath); ok && !seen[fb.SessionID] {
				seen[fb.SessionID] = true
				results = append(results, fb)
			}
			return
		}

		if sessionID == "" {
			sessionID = fallbackID
		}
		if sessionID == "" || seen[sessionID] {
			return
		}
		seen[sessionID] = true

		format := "dsh-jsonl"
		if strings.HasSuffix(strings.ToLower(filePath), ".zstd") {
			format = "dsh-zstd"
		}
		meta := initSessionMeta(env, "dsh", "DeepSeek Harness", sessionID, format)
		meta.Title = firstNonEmpty(title, firstUser)
		meta.Summary = firstNonEmpty(lastMsg, firstUser, title)
		meta.FirstMessage = firstUser
		meta.LastMessage = lastMsg
		meta.LastMessageRole = lastRole
		meta.EndStatus = endStatus
		meta.ProjectDir = projectDir
		meta.Model = model
		meta.MessageCount = msgCount
		meta.CreatedAt = createdAt
		meta.LastActiveAt = lastActiveAt
		meta.ResumeCommand = "dsh tui --resume " + QuoteShellArg(env, sessionID)
		fillFileMetaKnownStat(&meta, filePath, size, mtime)
		results = append(results, meta)
	}

	for _, bucket := range buckets {
		if !bucket.IsDir() {
			continue
		}
		bucketDir := filepath.Join(root, bucket.Name())
		// 若 cwdBucket 目录直接包含 session*.jsonl* 则兼容直扫，否则遍历 <cwdBucket>/<sessionDir>/
		if _, _, direct := pickBestDSHSessionFile(bucketDir); direct {
			scanDir(bucketDir, bucket.Name())
			continue
		}
		sessDirs, serr := os.ReadDir(bucketDir)
		if serr != nil {
			continue
		}
		for _, sd := range sessDirs {
			if sd.IsDir() {
				scanDir(filepath.Join(bucketDir, sd.Name()), sd.Name())
			}
		}
	}
	return results
}

func dshEventPayload(rec map[string]any) map[string]any {
	if d := asMap(rec["data"]); d != nil {
		return d
	}
	if p := asMap(rec["payload"]); p != nil {
		return p
	}
	return rec
}

func parseDSHRecordMessage(rec map[string]any) (SessionMessage, bool) {
	if rec == nil {
		return SessionMessage{}, false
	}
	data := dshEventPayload(rec)
	ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["ts"], data["timestamp"]))
	evType := strings.ToLower(strings.TrimSpace(asString(rec["type"])))

	switch evType {
	case "user/message":
		text := strings.TrimSpace(firstNonEmpty(
			extractAnyText(rec["content"]),
			extractAnyText(rec["text"]),
			extractAnyText(data["content"]),
			extractAnyText(data["text"]),
			extractAnyText(rec["message"]),
		))
		if text == "" {
			return SessionMessage{}, false
		}
		return SessionMessage{
			ID:        firstNonEmpty(asString(rec["id"]), asString(data["id"])),
			Role:      "user",
			Timestamp: ts,
			Blocks:    []SessionBlock{{Type: BlockText, Text: text}},
		}, true

	case "assistant/message":
		var blocks []SessionBlock
		if think := firstNonEmpty(
			asString(rec["thinking"]), asString(rec["reasoning"]), asString(rec["reasoning_content"]),
			asString(data["thinking"]), asString(data["reasoning"]), asString(data["reasoning_content"]),
		); think != "" {
			blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: think})
		}

		contentVal := firstNonNil(rec["content"], data["content"], rec["text"], data["text"])
		switch c := contentVal.(type) {
		case string:
			if strings.TrimSpace(c) != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: c})
			}
		case []any:
			for _, rawPart := range c {
				p := asMap(rawPart)
				if p == nil {
					if s, ok := rawPart.(string); ok && strings.TrimSpace(s) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
					}
					continue
				}
				switch strings.ToLower(asString(p["type"])) {
				case "text":
					if t := asString(p["text"]); strings.TrimSpace(t) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
				case "thinking", "reasoning", "think":
					if t := firstNonEmpty(asString(p["thinking"]), asString(p["think"]), asString(p["text"])); t != "" {
						blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
					}
				case "tool_use", "tool_call":
					blocks = append(blocks, buildToolCallBlock("dsh", asString(p["id"]), firstNonEmpty(asString(p["name"]), "tool"), "", firstNonNil(p["input"], p["arguments"])))
				default:
					if t := asString(p["text"]); strings.TrimSpace(t) != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
				}
			}
		}

		if rawCalls := firstNonNil(rec["tool_calls"], rec["toolCalls"], data["tool_calls"], data["toolCalls"]); rawCalls != nil {
			blocks = append(blocks, parseOpenAIToolCalls("dsh", rawCalls)...)
		}

		mm := &MessageMeta{
			Model:      firstNonEmpty(strFromMap(rec, "model"), strFromMap(data, "model")),
			StopReason: firstNonEmpty(strFromMap(rec, "stop_reason", "finish_reason"), strFromMap(data, "stop_reason", "finish_reason")),
		}
		if usage := asMap(firstNonNil(rec["usage"], data["usage"])); usage != nil {
			mm.InputTokens = asInt64(firstNonNil(usage["input_tokens"], usage["prompt_tokens"], usage["inputTokens"]))
			mm.OutputTokens = asInt64(firstNonNil(usage["output_tokens"], usage["completion_tokens"], usage["outputTokens"]))
			mm.CacheReadTokens = asInt64(firstNonNil(usage["cache_read_tokens"], usage["cacheReadTokens"]))
			mm.ReasoningTokens = asInt64(firstNonNil(usage["reasoning_tokens"], usage["reasoningTokens"]))
		}
		var msgMeta *MessageMeta
		if isNonEmptyMessageMeta(mm) {
			msgMeta = mm
		}
		if len(blocks) == 0 {
			return SessionMessage{}, false
		}
		return SessionMessage{
			ID:        firstNonEmpty(asString(rec["id"]), asString(data["id"])),
			Role:      "assistant",
			Timestamp: ts,
			Blocks:    blocks,
			Meta:      msgMeta,
		}, true

	case "tool/call":
		callID := firstNonEmpty(strFromMap(rec, "callId", "call_id", "toolCallId", "id"), strFromMap(data, "callId", "call_id", "toolCallId", "id"))
		name := firstNonEmpty(strFromMap(rec, "name", "tool", "toolName", "tool_name"), strFromMap(data, "name", "tool", "toolName", "tool_name"), "tool")
		args := firstNonNil(rec["arguments"], rec["args"], rec["input"], data["arguments"], data["args"], data["input"])
		return SessionMessage{
			ID:        firstNonEmpty(asString(rec["id"]), callID),
			Role:      "assistant",
			Timestamp: ts,
			Blocks:    []SessionBlock{buildToolCallBlock("dsh", callID, name, "", args)},
		}, true

	case "tool/result":
		callID := firstNonEmpty(strFromMap(rec, "callId", "call_id", "toolCallId", "id"), strFromMap(data, "callId", "call_id", "toolCallId", "id"))
		isErr := asBool(rec["isError"]) || asBool(rec["is_error"]) || asBool(data["isError"]) || asBool(data["is_error"])
		errStr := firstNonEmpty(asString(rec["error"]), asString(data["error"]))
		rawStatus := firstNonEmpty(asString(rec["status"]), asString(data["status"]))
		status := "ok"
		if isErr || errStr != "" || normalizeToolStatus(rawStatus) == "error" {
			status = "error"
		}
		out := firstNonEmpty(
			errStr,
			jsonTextFallback(firstNonNil(rec["output"], rec["result"], rec["content"], data["output"], data["result"], data["content"])),
		)
		dur := asInt64(firstNonNil(rec["durationMs"], rec["duration_ms"], data["durationMs"], data["duration_ms"]))
		return SessionMessage{
			ID:        firstNonEmpty(asString(rec["id"]), callID),
			Role:      "tool",
			Timestamp: ts,
			Blocks:    []SessionBlock{buildToolResultBlock(callID, status, out, dur)},
		}, true
	}

	return SessionMessage{}, false
}

func loadDSH(meta SessionMeta) (SessionDetail, error) {
	var (
		messages      []SessionMessage
		lastTurnState string
	)
	err := readDSHJSONLLines(meta.SourcePath, 0, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		data := dshEventPayload(rec)
		evType := strings.ToLower(strings.TrimSpace(asString(rec["type"])))
		ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["ts"], data["timestamp"]))

		switch evType {
		case "session":
			if meta.ProjectDir == "" {
				meta.ProjectDir = firstNonEmpty(strFromMap(rec, "cwd", "workingDir"), strFromMap(data, "cwd", "workingDir"))
			}
			if meta.Model == "" {
				meta.Model = firstNonEmpty(strFromMap(rec, "model"), strFromMap(data, "model"))
			}
		case "session/title":
			if t := firstNonEmpty(strFromMap(rec, "title"), strFromMap(data, "title")); t != "" {
				meta.Title = t
			}
		case "turn/end":
			reason := firstNonEmpty(strFromMap(rec, "reason", "status", "stopReason"), strFromMap(data, "reason", "status", "stopReason"))
			st := normalizeEndStatus(reason)
			if st != SessionStatusUnknown {
				lastTurnState = st
			}
			if usage := asMap(firstNonNil(rec["usage"], data["usage"])); usage != nil {
				for i := len(messages) - 1; i >= 0; i-- {
					if messages[i].Role == "assistant" {
						if messages[i].Meta == nil {
							messages[i].Meta = &MessageMeta{}
						}
						if messages[i].Meta.InputTokens == 0 {
							messages[i].Meta.InputTokens = asInt64(firstNonNil(usage["input_tokens"], usage["prompt_tokens"], usage["inputTokens"]))
						}
						if messages[i].Meta.OutputTokens == 0 {
							messages[i].Meta.OutputTokens = asInt64(firstNonNil(usage["output_tokens"], usage["completion_tokens"], usage["outputTokens"]))
						}
						break
					}
				}
			}
			switch st {
			case SessionStatusInterrupted:
				messages = append(messages, SessionMessage{
					Role:      "system",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockEvent, Status: "interrupted", Text: "Turn " + firstNonEmpty(reason, "interrupted")}},
				})
			case SessionStatusError:
				errText := firstNonEmpty(asString(rec["error"]), asString(data["error"]), "Turn "+firstNonEmpty(reason, "error"))
				messages = append(messages, SessionMessage{
					Role:      "system",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockEvent, Status: "error", Text: errText}},
				})
			}
		default:
			if msg, ok := parseDSHRecordMessage(rec); ok {
				messages = append(messages, msg)
			}
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}
	detail := finalizeSessionDetail(meta, messages)
	if lastTurnState != SessionStatusUnknown {
		if detail.Meta.EndStatus == SessionStatusUnknown || (lastTurnState == SessionStatusCompleted && !isExplicitTerminalStatus(detail.Meta.EndStatus)) {
			detail.Meta.EndStatus = lastTurnState
		}
	}
	return detail, nil
}
