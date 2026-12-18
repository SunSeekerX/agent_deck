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
	"strings"

	"github.com/klauspost/compress/zstd"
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

func isBinaryTypeName(s string) bool {
	switch strings.ToLower(s) {
	case "base64", "image", "input_image", "image_url", "audio", "input_audio", "video", "input_video":
		return true
	default:
		return false
	}
}

func isBinaryMediaType(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "image/") || strings.HasPrefix(lower, "audio/") || strings.HasPrefix(lower, "video/")
}

func isBinaryDataURI(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "data:image/") || strings.HasPrefix(lower, "data:audio/") || strings.HasPrefix(lower, "data:video/")
}

func isAlwaysSkippedKey(lower string) bool {
	switch lower {
	case "signature", "encrypted_content", "b64_json", "image_base64", "audio_base64", "audio_data":
		return true
	default:
		return false
	}
}

func isBinaryContextSkippedKey(lower string) bool {
	return lower == "data" || lower == "url" || lower == "image_url"
}

func skipJSONValue(dec *json.Decoder, firstTok json.Token) error {
	delim, ok := firstTok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			if _, ok := keyTok.(string); !ok {
				return fmt.Errorf("expected JSON object key string")
			}
			valTok, err := dec.Token()
			if err != nil {
				return err
			}
			if err := skipJSONValue(dec, valTok); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return err
		}
		if endTok != json.Delim('}') {
			return fmt.Errorf("expected closing '}' in JSON object")
		}
		return nil
	case '[':
		for dec.More() {
			elemTok, err := dec.Token()
			if err != nil {
				return err
			}
			if err := skipJSONValue(dec, elemTok); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return err
		}
		if endTok != json.Delim(']') {
			return fmt.Errorf("expected closing ']' in JSON array")
		}
		return nil
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

// streamJSONValue 严格按 RFC 8259 流式遍历 JSON Token，零 map[string]any/[]any DOM 分配与零排序，
// 同时跟踪二进制上下文（含对象内 data/url 先于 type/media_type 出现的延迟丢弃）以跳过 base64/媒体载荷。
func streamJSONValue(dec *json.Decoder, firstTok json.Token, out, deferred *completeBodyWriter, binaryContext bool) error {
	switch tok := firstTok.(type) {
	case string:
		out.text(tok)
		return nil
	case json.Delim:
		switch tok {
		case '[':
			for dec.More() {
				elemTok, err := dec.Token()
				if err != nil {
					return err
				}
				if err := streamJSONValue(dec, elemTok, out, deferred, binaryContext); err != nil {
					return err
				}
			}
			endTok, err := dec.Token()
			if err != nil {
				return err
			}
			if endTok != json.Delim(']') {
				return fmt.Errorf("expected closing ']' in JSON array")
			}
			return nil
		case '{':
			objBinary := binaryContext
			var objDeferred completeBodyWriter
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return err
				}
				key, ok := keyTok.(string)
				if !ok {
					return fmt.Errorf("expected JSON object key string")
				}
				valTok, err := dec.Token()
				if err != nil {
					return err
				}
				lower := strings.ToLower(key)
				if isAlwaysSkippedKey(lower) {
					if err := skipJSONValue(dec, valTok); err != nil {
						return err
					}
					continue
				}
				if key == "type" {
					if s, ok := valTok.(string); ok {
						if isBinaryTypeName(s) {
							objBinary = true
							objDeferred.Reset()
						}
						out.text(s)
						continue
					}
				} else if key == "media_type" || key == "mediaType" || key == "mimeType" || key == "mime_type" {
					if s, ok := valTok.(string); ok {
						if isBinaryMediaType(s) {
							objBinary = true
							objDeferred.Reset()
						}
						out.text(s)
						continue
					}
				}
				if isBinaryContextSkippedKey(lower) {
					if objBinary {
						if err := skipJSONValue(dec, valTok); err != nil {
							return err
						}
						continue
					}
					if lower == "url" || lower == "image_url" {
						if s, ok := valTok.(string); ok {
							if isBinaryDataURI(s) {
								continue
							}
							objDeferred.text(s)
							continue
						}
					}
					if err := streamJSONValue(dec, valTok, &objDeferred, &objDeferred, false); err != nil {
						return err
					}
					continue
				}
				childDeferred := deferred
				if !objBinary {
					childDeferred = &objDeferred
				}
				if err := streamJSONValue(dec, valTok, out, childDeferred, objBinary); err != nil {
					return err
				}
			}
			endTok, err := dec.Token()
			if err != nil {
				return err
			}
			if endTok != json.Delim('}') {
				return fmt.Errorf("expected closing '}' in JSON object")
			}
			if !objBinary && objDeferred.Len() > 0 {
				if deferred != nil {
					deferred.text(objDeferred.String())
				} else {
					out.text(objDeferred.String())
				}
			}
			return nil
		default:
			return fmt.Errorf("unexpected JSON delimiter %q", tok)
		}
	default:
		return nil
	}
}

func (w *completeBodyWriter) jsonBytes(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if err := streamJSONValue(dec, tok, w, nil, false); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return fmt.Errorf("unexpected trailing JSON token")
	}
	return nil
}

func (w *completeBodyWriter) jsonReader(r io.Reader, path string, multiple bool) error {
	br := acquireBufioReader(r)
	defer releaseBufioReader(br)
	decoder := json.NewDecoder(br)
	decoder.UseNumber()
	count := 0
	for {
		tok, err := decoder.Token()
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
		if err := streamJSONValue(decoder, tok, w, nil, false); err != nil {
			return fmt.Errorf("parse complete session source %s: %w", path, err)
		}
		count++
	}
}

func (w *completeBodyWriter) jsonFile(path string, multiple bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return w.jsonReader(f, path, multiple)
}

func (w *completeBodyWriter) zstdJSONFile(path string, multiple bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec, err := zstd.NewReader(f)
	if err != nil {
		return fmt.Errorf("open zstd session source %s: %w", path, err)
	}
	defer dec.Close()
	return w.jsonReader(dec, path, multiple)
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
		case opencodeAgentID, "kilo_cli", "mimo_code", "zcode":
			err = out.openCodeSQLite(dbPath, id)
		case "hermes":
			err = out.hermesSQLite(dbPath, id)
		case "goose":
			err = out.gooseSQLite(dbPath, id)
		case "crush":
			err = out.crushSQLite(dbPath, id)
		case "mcode":
			err = out.mcodeSQLite(dbPath, id)
		case "zed":
			err = out.zedSQLite(dbPath, id)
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
	if meta.AgentID == "mistral_vibe" && strings.EqualFold(filepath.Base(path), "meta.json") {
		err := out.mistralVibeFiles(path)
		return out.String(), err
	}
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
	case ".zstd":
		err := out.zstdJSONFile(path, true)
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
		if !v2 && !sqliteColumnExists(db, partTable, "session_id") {
			return w.jsonRows(db, "SELECT data FROM "+partTable+" WHERE message_id IN (SELECT id FROM "+messageTable+" WHERE session_id=?) ORDER BY rowid", sessionID)
		}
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

func (w *completeBodyWriter) jsonOrTextRows(db *sql.DB, query string, args ...any) (int, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return count, err
		}
		count++
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		if trimmed[0] == '{' || trimmed[0] == '[' {
			if err := w.jsonBytes(trimmed); err != nil {
				return count, fmt.Errorf("parse SQLite session body: %w", err)
			}
		} else {
			w.text(string(trimmed))
		}
	}
	return count, rows.Err()
}

func (w *completeBodyWriter) gooseSQLite(path, sessionID string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	hasMessages, err := completeBodyTableExists(db, "messages")
	if err != nil || !hasMessages {
		return err
	}
	_, err = w.jsonOrTextRows(db, `SELECT COALESCE(content_json,'') FROM messages WHERE session_id=? ORDER BY rowid`, sessionID)
	return err
}

func (w *completeBodyWriter) crushSQLite(path, sessionID string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	hasMessages, err := completeBodyTableExists(db, "messages")
	if err != nil || !hasMessages {
		return err
	}
	_, err = w.jsonOrTextRows(db, `SELECT COALESCE(parts,'') FROM messages WHERE session_id=? ORDER BY rowid`, sessionID)
	return err
}

func (w *completeBodyWriter) mcodeSQLite(path, sessionID string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	hasRows, err := completeBodyTableExists(db, "local_runtime_message_rows")
	if err != nil {
		return err
	}
	if hasRows {
		n, qerr := w.jsonOrTextRows(db, `SELECT COALESCE(data_json,'') FROM local_runtime_message_rows WHERE session_id=? ORDER BY id`, sessionID)
		if qerr != nil {
			return qerr
		}
		if n > 0 {
			return nil
		}
	}
	hasDisplay, err := completeBodyTableExists(db, "local_runtime_messages")
	if err != nil || !hasDisplay {
		return err
	}
	_, err = w.jsonOrTextRows(db, `SELECT COALESCE(display_messages_json,'') FROM local_runtime_messages WHERE session_id=?`, sessionID)
	return err
}

func (w *completeBodyWriter) zedSQLite(path, sessionID string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	query := `SELECT COALESCE(data_type,''), data FROM threads WHERE id=?`
	if !sqliteColumnExists(db, "threads", "data_type") {
		query = `SELECT '', data FROM threads WHERE id=?`
	}
	var (
		dataType string
		raw      []byte
	)
	if err := db.QueryRow(query, sessionID).Scan(&dataType, &raw); err != nil {
		return err
	}
	payload := raw
	if strings.EqualFold(strings.TrimSpace(dataType), "zstd") || hasZstdMagic(raw) {
		decompressed, derr := decompressZstdBytes(raw)
		if derr != nil {
			return fmt.Errorf("decompress Zed SQLite body: %w", derr)
		}
		payload = decompressed
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil
	}
	return w.jsonBytes(trimmed)
}

func (w *completeBodyWriter) mistralVibeFiles(metaPath string) error {
	if err := w.jsonFile(metaPath, false); err != nil {
		return err
	}
	dir := filepath.Dir(metaPath)
	msgPath := filepath.Join(dir, "messages.jsonl")
	if info, err := os.Stat(msgPath); err == nil && !info.IsDir() {
		if err := w.jsonFile(msgPath, true); err != nil {
			return err
		}
	}
	for _, lf := range listMistralVibeLogFiles(dir) {
		if err := w.jsonFile(lf, true); err != nil {
			return err
		}
	}
	return nil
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
		var roleCheck struct {
			Role string `json:"role"`
		}
		if err := json.Unmarshal(trimmed, &roleCheck); err != nil {
			return err
		}
		switch roleCheck.Role {
		case "user", "assistant", "tool", "system":
			if err := w.jsonBytes(trimmed); err != nil {
				return err
			}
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
	var composer struct {
		Headers      json.RawMessage `json:"fullConversationHeadersOnly"`
		Conversation json.RawMessage `json:"conversation"`
	}
	if err := json.Unmarshal(raw, &composer); err != nil {
		return err
	}
	var headers []json.RawMessage
	if len(composer.Headers) > 0 && json.Unmarshal(composer.Headers, &headers) == nil && len(headers) > 0 {
		keys := make([]string, 0, len(headers))
		for _, item := range headers {
			var hdr struct {
				BubbleID string `json:"bubbleId"`
			}
			_ = json.Unmarshal(item, &hdr)
			if hdr.BubbleID == "" {
				return fmt.Errorf("Cursor conversation header has no bubbleId")
			}
			keys = append(keys, "bubbleId:"+sessionID+":"+hdr.BubbleID)
		}
		byKey, err := loadCursorKVBatch(db, keys)
		if err != nil {
			return err
		}
		for _, key := range keys {
			rawBubble, ok := byKey[key]
			if !ok {
				return sql.ErrNoRows
			}
			if err := w.jsonBytes(rawBubble); err != nil {
				return err
			}
		}
		return nil
	}
	var conversation []json.RawMessage
	if len(composer.Conversation) > 0 && json.Unmarshal(composer.Conversation, &conversation) == nil && len(conversation) > 0 {
		return w.jsonBytes(composer.Conversation)
	}
	prefix := "bubbleId:" + sessionID + ":"
	upperBound := prefix[:len(prefix)-1] + ";"
	return w.jsonRows(db, `SELECT value FROM cursorDiskKV WHERE key >= ? AND key < ? ORDER BY key`, prefix, upperBound)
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
		var message struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			return err
		}
		id := message.ID
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
			return fmt.Errorf("invalid OpenCode message id")
		}
		if err := w.jsonBytes(raw); err != nil {
			return err
		}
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
