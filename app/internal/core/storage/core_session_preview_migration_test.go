package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestSessionPreviewMigrationV4ToV5AndMirrorUpgrade(t *testing.T) {
	t.Parallel()

	// 1. Legacy v4 CoreDB upgrades cleanly to v5, sets meta_ver=1, preserves body_indexed_mtime, and is idempotent.
	db, err := sql.Open("turso", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`CREATE TABLE sessions_meta (
		session_key TEXT PRIMARY KEY,
		agent_id TEXT NOT NULL,
		agent_name TEXT NOT NULL,
		env_id TEXT NOT NULL,
		env_label TEXT NOT NULL,
		session_id TEXT NOT NULL,
		title TEXT NOT NULL,
		summary TEXT NOT NULL,
		project_dir TEXT NOT NULL,
		model TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		last_active_at INTEGER NOT NULL,
		message_count INTEGER NOT NULL,
		total_input_tokens INTEGER NOT NULL,
		total_output_tokens INTEGER NOT NULL,
		source_path TEXT NOT NULL,
		source_size INTEGER NOT NULL,
		source_mtime INTEGER NOT NULL,
		resume_command TEXT NOT NULL,
		format TEXT NOT NULL,
		body_indexed_mtime INTEGER NOT NULL DEFAULT 0,
		body_index_kind TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sessions_meta (
		session_key, agent_id, agent_name, env_id, env_label, session_id,
		title, summary, project_dir, model, created_at, last_active_at,
		message_count, total_input_tokens, total_output_tokens,
		source_path, source_size, source_mtime, resume_command, format,
		body_indexed_mtime, body_index_kind
	) VALUES (
		'windows:claude:legacy-1', 'claude', 'Claude Code', 'windows', 'Windows 11', 'legacy-1',
		'Legacy Title', 'Legacy Summary', 'D:/repo/app', 'claude-sonnet', 1000, 2000,
		6, 100, 200,
		'C:/legacy.jsonl', 512, 9999, 'claude --resume legacy-1', 'jsonl',
		9999, 'complete'
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}

	core := &CoreDB{db: db}
	if err := core.migrate(); err != nil {
		t.Fatalf("v4->v5 migrate failed: %v", err)
	}
	var ver int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != CoreSchemaVersion {
		t.Fatalf("PRAGMA user_version = %d, want %d (err=%v)", ver, CoreSchemaVersion, err)
	}

	var firstMsg, lastMsg, lastRole, endStatus, bodyKind string
	var metaVer int
	var bodyMtime int64
	if err := db.QueryRow(`
		SELECT first_message, last_message, last_message_role, end_status, meta_ver, body_indexed_mtime, body_index_kind
		FROM sessions_meta WHERE session_key = 'windows:claude:legacy-1'
	`).Scan(&firstMsg, &lastMsg, &lastRole, &endStatus, &metaVer, &bodyMtime, &bodyKind); err != nil {
		t.Fatalf("query migrated row failed: %v", err)
	}
	if metaVer != 1 {
		t.Fatalf("legacy row meta_ver = %d, want 1", metaVer)
	}
	if bodyMtime != 9999 || bodyKind != "complete" {
		t.Fatalf("body index state lost on v5 migration: mtime=%d kind=%q", bodyMtime, bodyKind)
	}
	if firstMsg != "" || lastMsg != "" || lastRole != "" || endStatus != "" {
		t.Fatalf("unexpected default preview columns: %q/%q/%q/%q", firstMsg, lastMsg, lastRole, endStatus)
	}
	// Repeat migration must be a no-op.
	if err := core.migrate(); err != nil {
		t.Fatalf("repeat migrate failed: %v", err)
	}

	// 2. SearchEngine mirror upgrades an existing mirror table lacking preview columns without destructive rebuild.
	tmp := t.TempDir()
	ftsPath := filepath.Join(tmp, "search_fts.db")
	rawMirror, err := sql.Open("sqlite3", ftsPath)
	if err != nil {
		t.Fatalf("open raw mirror sqlite3: %v", err)
	}
	if _, err := rawMirror.Exec(`
		CREATE TABLE search_meta (key TEXT PRIMARY KEY, val TEXT NOT NULL);
		INSERT INTO search_meta(key, val) VALUES ('schema_version', '` + ftsSchemaVersion + `');
		CREATE TABLE sessions_meta (
			session_key TEXT PRIMARY KEY,
			agent_id TEXT NOT NULL,
			agent_name TEXT NOT NULL,
			env_id TEXT NOT NULL,
			env_label TEXT NOT NULL,
			session_id TEXT NOT NULL,
			title TEXT NOT NULL,
			summary TEXT NOT NULL,
			project_dir TEXT NOT NULL,
			model TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			last_active_at INTEGER NOT NULL,
			message_count INTEGER NOT NULL,
			total_input_tokens INTEGER NOT NULL,
			total_output_tokens INTEGER NOT NULL,
			source_path TEXT NOT NULL,
			source_size INTEGER NOT NULL,
			source_mtime INTEGER NOT NULL,
			resume_command TEXT NOT NULL,
			format TEXT NOT NULL
		);
		INSERT INTO sessions_meta VALUES (
			'windows:codex:old-1', 'codex', 'Codex CLI', 'windows', 'Windows 11', 'old-1',
			'Old Mirror Title', '', 'D:/old', 'gpt-5', 100, 200, 2, 10, 20, 'C:/old.jsonl', 100, 200, '', 'jsonl'
		);
	`); err != nil {
		rawMirror.Close()
		t.Fatalf("seed legacy mirror: %v", err)
	}
	_ = rawMirror.Close()

	se, err := OpenSearchEngine("", ftsPath, false)
	if err != nil {
		t.Fatalf("OpenSearchEngine on legacy mirror failed: %v", err)
	}
	defer se.Close()

	// Publish a v2 row with preview fields and verify persistence in mirror DB.
	row := SessionMirrorRow{
		Key:             "windows:claude:new-1",
		AgentID:         "claude",
		AgentName:       "Claude Code",
		EnvID:           "windows",
		EnvLabel:        "Windows 11",
		SessionID:       "new-1",
		Title:           "Preview Mirror Test",
		Summary:         "Preview Mirror Test",
		FirstMessage:    "Check timezone formatting",
		LastMessage:     "All tests pass.",
		LastMessageRole: "assistant",
		EndStatus:       "completed",
		MetaVersion:     2,
		ProjectDir:      `D:\code\ssx\agent_deck`,
		Model:           "claude-sonnet-4-5",
		CreatedAt:       1000,
		LastActiveAt:    2000,
		MessageCount:    4,
		SourcePath:      `C:\new.jsonl`,
		SourceSize:      1024,
		SourceMtime:     2000,
		Format:          "jsonl",
	}
	if err := se.PublishSessionsMirror([]SessionMirrorRow{row}, nil, false); err != nil {
		t.Fatalf("PublishSessionsMirror failed: %v", err)
	}
	var gotFirst, gotLast, gotRole, gotStatus string
	var gotVer int
	if err := se.SessionsMirrorDB().QueryRow(`
		SELECT first_message, last_message, last_message_role, end_status, meta_ver
		FROM sessions_meta WHERE session_key = ?
	`, row.Key).Scan(&gotFirst, &gotLast, &gotRole, &gotStatus, &gotVer); err != nil {
		t.Fatalf("query upgraded mirror failed: %v", err)
	}
	if gotFirst != row.FirstMessage || gotLast != row.LastMessage || gotRole != row.LastMessageRole || gotStatus != row.EndStatus || gotVer != 2 {
		t.Fatalf("mirror preview mismatch: got (%q, %q, %q, %q, %d)", gotFirst, gotLast, gotRole, gotStatus, gotVer)
	}
	// Existing mirror row should still be present (non-destructive migration).
	var oldVer int
	if err := se.SessionsMirrorDB().QueryRow(`SELECT meta_ver FROM sessions_meta WHERE session_key = 'windows:codex:old-1'`).Scan(&oldVer); err != nil {
		t.Fatalf("expected legacy mirror row preserved, err=%v", err)
	}
}
