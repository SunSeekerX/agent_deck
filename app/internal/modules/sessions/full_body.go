package sessions

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// completeBodyWriter 逐条提取源正文，不经过 UI 的工具输出或思考块预览。
type completeBodyWriter struct{ strings.Builder }

func (w *completeBodyWriter) text(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if w.Len() > 0 {
		w.WriteByte('\n')
	}
	w.WriteString(text)
}

func (w *completeBodyWriter) value(value any, binaryContext bool) {
	switch v := value.(type) {
	case string:
		w.text(v)
	case []any:
		for _, item := range v {
			w.value(item, binaryContext)
		}
	case map[string]any:
		typeName := strings.ToLower(asString(v["type"]))
		switch typeName {
		case "base64", "image", "input_image", "image_url", "audio", "input_audio", "video", "input_video":
			binaryContext = true
		}
		for _, key := range []string{"media_type", "mediaType", "mimeType", "mime_type"} {
			mediaType := strings.ToLower(asString(v[key]))
			if strings.HasPrefix(mediaType, "image/") || strings.HasPrefix(mediaType, "audio/") || strings.HasPrefix(mediaType, "video/") {
				binaryContext = true
			}
		}
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			lower := strings.ToLower(key)
			switch lower {
			case "signature", "encrypted_content", "b64_json", "image_base64", "audio_base64", "audio_data":
				continue
			}
			if binaryContext && (lower == "data" || lower == "url" || lower == "image_url") {
				continue
			}
			if lower == "url" || lower == "image_url" {
				url := strings.ToLower(asString(v[key]))
				if strings.HasPrefix(url, "data:image/") || strings.HasPrefix(url, "data:audio/") || strings.HasPrefix(url, "data:video/") {
					continue
				}
			}
			w.value(v[key], binaryContext)
		}
	}
}

func (w *completeBodyWriter) jsonBytes(raw []byte) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	w.value(value, false)
	return nil
}

func (w *completeBodyWriter) jsonFile(path string, multiple bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	decoder.UseNumber()
	count := 0
	for {
		var value any
		err := decoder.Decode(&value)
		if errors.Is(err, io.EOF) {
			if count == 0 {
				return fmt.Errorf("empty JSON session source: %s", path)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("parse complete session source %s: %w", path, err)
		}
		if !multiple && count > 0 {
			return fmt.Errorf("multiple JSON documents in %s", path)
		}
		w.value(value, false)
		count++
	}
}

func extractCompleteBodyText(meta SessionMeta) (string, error) {
	var out completeBodyWriter
	if dbPath, id, ok := parseCursorVSCDBSource(meta.SourcePath, meta.SessionID); ok {
		err := out.cursorSQLite(dbPath, id)
		return out.String(), err
	}
	if dbPath, id, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID); ok {
		var err error
		switch meta.AgentID {
		case opencodeAgentID:
			err = out.openCodeSQLite(dbPath, id)
		case "hermes":
			err = out.hermesSQLite(dbPath, id)
		default:
			err = fmt.Errorf("unsupported complete SQLite session source: %s", meta.AgentID)
		}
		return out.String(), err
	}
	if meta.Format == "cursor-storedb" || (meta.AgentID == cursorAgentID && filepath.Base(meta.SourcePath) == "store.db") {
		err := out.cursorStoreSQLite(meta.SourcePath)
		return out.String(), err
	}
	if meta.AgentID == opencodeAgentID {
		err := out.openCodeFiles(meta)
		return out.String(), err
	}
	path := meta.SourcePath
	if meta.AgentID == grokAgentID || meta.AgentID == "grokbuild" {
		path = filepath.Join(filepath.Dir(path), "chat_history.jsonl")
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jsonl":
		err := out.jsonFile(path, true)
		return out.String(), err
	case ".json", ".chat":
		err := out.jsonFile(path, false)
		return out.String(), err
	}
	// Aider 的共享 Markdown 按会话分段；纯文本解析器的正文没有工具预览裁剪。
	detail, err := LoadDetail(meta)
	if err != nil {
		return "", err
	}
	return ExtractDetailPlainText(detail), nil
}

func (w *completeBodyWriter) jsonRows(db *sql.DB, query string, args ...any) error {
	rows, err := db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := w.jsonBytes(raw); err != nil {
			return fmt.Errorf("parse SQLite session body: %w", err)
		}
	}
	return rows.Err()
}

func (w *completeBodyWriter) openCodeSQLite(path, sessionID string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	hasSessionV2, err := completeBodyTableExists(db, "session_v2")
	if err != nil {
		return err
	}
	hasMessageV2, err := completeBodyTableExists(db, "session_message")
	if err != nil {
		return err
	}
	hasMessageV1, err := completeBodyTableExists(db, "message")
	if err != nil {
		return err
	}
	v2 := hasSessionV2 && hasMessageV2
	if v2 {
		var exists int
		if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM session_v2 WHERE id=?)`, sessionID).Scan(&exists); err != nil {
			return err
		}
		v2 = exists != 0
		if v2 && hasMessageV1 {
			var v1Last, v2Last sql.NullInt64
			if err := db.QueryRow(`SELECT MAX(time_created) FROM message WHERE session_id=?`, sessionID).Scan(&v1Last); err != nil {
				return err
			}
			if err := db.QueryRow(`SELECT MAX(COALESCE(time_updated,time_created)) FROM session_message WHERE session_id=?`, sessionID).Scan(&v2Last); err != nil {
				return err
			}
			if v1Last.Valid && (!v2Last.Valid || v1Last.Int64 > v2Last.Int64) {
				v2 = false
			}
		}
	}
	messageTable, partTable := "message", "part"
	if v2 {
		messageTable, partTable = "session_message", "session_part"
	}
	if err := w.jsonRows(db, "SELECT data FROM "+messageTable+" WHERE session_id=? ORDER BY rowid", sessionID); err != nil {
		return err
	}
	hasParts, err := completeBodyTableExists(db, partTable)
	if err != nil {
		return err
	}
	if hasParts {
		return w.jsonRows(db, "SELECT data FROM "+partTable+" WHERE session_id=? ORDER BY rowid", sessionID)
	}
	return nil
}

func completeBodyTableExists(db *sql.DB, name string) (bool, error) {
	var exists int
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)`, name).Scan(&exists)
	return exists != 0, err
}

func (w *completeBodyWriter) hermesSQLite(path, sessionID string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT COALESCE(content,'') FROM messages WHERE session_id=? ORDER BY rowid`, sessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return err
		}
		if strings.HasPrefix(content, "\x00json:") {
			if err := w.jsonBytes([]byte(strings.TrimPrefix(content, "\x00json:"))); err != nil {
				return err
			}
		} else {
			w.text(content)
		}
	}
	return rows.Err()
}

func (w *completeBodyWriter) cursorStoreSQLite(path string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT data FROM blobs ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		trimmed := bytes.TrimSpace(raw)
		// Cursor blobs 同时包含非 JSON 二进制节点；仅消息 JSON 是正文来源。
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal(trimmed, &record); err != nil {
			return err
		}
		switch asString(record["role"]) {
		case "user", "assistant", "tool", "system":
			w.value(record, false)
		}
	}
	return rows.Err()
}

func (w *completeBodyWriter) cursorSQLite(path, sessionID string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var raw []byte
	if err := db.QueryRow(`SELECT value FROM cursorDiskKV WHERE key=?`, "composerData:"+sessionID).Scan(&raw); err != nil {
		return err
	}
	var composer map[string]any
	if err := json.Unmarshal(raw, &composer); err != nil {
		return err
	}
	if headers := asSlice(composer["fullConversationHeadersOnly"]); len(headers) > 0 {
		for _, item := range headers {
			id := asString(asMap(item)["bubbleId"])
			if id == "" {
				return fmt.Errorf("Cursor conversation header has no bubbleId")
			}
			if err := db.QueryRow(`SELECT value FROM cursorDiskKV WHERE key=?`, "bubbleId:"+sessionID+":"+id).Scan(&raw); err != nil {
				return err
			}
			if err := w.jsonBytes(raw); err != nil {
				return err
			}
		}
		return nil
	}
	if conversation := asSlice(composer["conversation"]); len(conversation) > 0 {
		w.value(conversation, false)
		return nil
	}
	return w.jsonRows(db, `SELECT value FROM cursorDiskKV WHERE key LIKE ? ESCAPE '\' ORDER BY key`, escapeSQLLike("bubbleId:"+sessionID+":")+"%")
}

func (w *completeBodyWriter) openCodeFiles(meta SessionMeta) error {
	root := findOpenCodeStorageRoot(meta.SourcePath)
	if root == "" {
		return fmt.Errorf("cannot locate OpenCode storage root")
	}
	entries, err := os.ReadDir(filepath.Join(root, "message", meta.SessionID))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, "message", meta.SessionID, entry.Name()))
		if err != nil {
			return err
		}
		var message map[string]any
		if err := json.Unmarshal(raw, &message); err != nil {
			return err
		}
		id := asString(message["id"])
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
			return fmt.Errorf("invalid OpenCode message id")
		}
		w.value(message, false)
		partDir := filepath.Join(root, "part", id)
		parts, err := os.ReadDir(partDir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, part := range parts {
			if !part.IsDir() && strings.EqualFold(filepath.Ext(part.Name()), ".json") {
				if err := w.jsonFile(filepath.Join(partDir, part.Name()), false); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
