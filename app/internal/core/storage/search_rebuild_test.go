package storage

import (
	"database/sql"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
)

func TestRebuildSearchIndexPreservesSSHLog(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16, EnableZvec: false})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	sshDoc := SearchDoc{
		Key:        "ssh_log|prod-gpu-01|1700000000000|abcd",
		DocType:    "ssh_log",
		AgentID:    "ssh",
		EnvID:      "ssh:prod-gpu-01",
		Title:      "GPU Production Deploy",
		Summary:    "Completed release rollout",
		ProjectDir: "prod-gpu-01",
		Body:       "deploy started\nUniqueSSHIncidentToken88412 occurred on worker node\nrecovered cleanly",
	}
	if err := hub.Search.UpsertDoc(sshDoc); err != nil {
		t.Fatalf("UpsertDoc ssh_log failed: %v", err)
	}

	beforeHits, err := hub.Search.Search(HybridQuery{Text: "UniqueSSHIncidentToken88412", DocType: "ssh_log", Limit: 5})
	if err != nil || len(beforeHits) != 1 || beforeHits[0].Key != sshDoc.Key {
		t.Fatalf("before rebuild expected 1 ssh_log hit, got hits=%+v err=%v", beforeHits, err)
	}

	// 1. 标准路径（有 search_preserved_bodies）：瘦身重建后 ssh_log 正文与元数据仍可检索
	if _, _, err := hub.RebuildSearchIndex(); err != nil {
		t.Fatalf("RebuildSearchIndex failed: %v", err)
	}
	afterHits, err := hub.Search.Search(HybridQuery{Text: "UniqueSSHIncidentToken88412", DocType: "ssh_log", Limit: 5})
	if err != nil || len(afterHits) != 1 || afterHits[0].Key != sshDoc.Key {
		t.Fatalf("after rebuild lost ssh_log body hit: hits=%+v err=%v", afterHits, err)
	}

	// 2. 兼容旧库路径（清空 search_preserved_bodies 模拟升级前既有索引）：通过 fts5vocab 仍能完整恢复 ssh_log 正文词项
	if _, err := hub.Search.ftsDB.Exec(`DELETE FROM search_preserved_bodies`); err != nil {
		t.Fatalf("clear preserved bodies failed: %v", err)
	}
	if _, _, err := hub.RebuildSearchIndex(); err != nil {
		t.Fatalf("second RebuildSearchIndex failed: %v", err)
	}
	vocabHits, err := hub.Search.Search(HybridQuery{Text: "UniqueSSHIncidentToken88412", DocType: "ssh_log", Limit: 5})
	if err != nil || len(vocabHits) != 1 || vocabHits[0].Key != sshDoc.Key {
		t.Fatalf("after vocab fallback rebuild lost ssh_log hit: hits=%+v err=%v", vocabHits, err)
	}
}

func TestRebuildSearchIndexDoesNotEraseConcurrentBody(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16, EnableZvec: false})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	nowMs := time.Now().UTC().UnixMilli()
	const sessKey = "win:claude:concurrent_body_1"
	if _, err := hub.Core.DB().Exec(`
		INSERT INTO sessions_meta (
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, body_indexed_mtime, body_index_kind, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessKey, "claude", "Claude Code", "windows", "Windows", "concurrent_body_1",
		"ConcurrentBodyTitle", "Verify rebuild backfill keeps concurrent body", `D:\repo\demo`,
		"claude-sonnet", nowMs-1000, nowMs, 2, 100, 50, `D:\repo\demo\s.jsonl`, 128, nowMs, nowMs, "complete", "", "claude_jsonl",
	); err != nil {
		t.Fatal(err)
	}

	// 受控交错：在 RebuildSearchIndex 执行元数据回填之前，模拟后台正文索引恰好完成并写入该会话正文 + 标记 complete
	hub.beforeBackfillHookFn = func() {
		if uErr := hub.Search.UpsertDoc(SearchDoc{
			Key:        sessKey,
			DocType:    "session",
			AgentID:    "claude",
			EnvID:      "windows",
			Title:      "ConcurrentBodyTitle",
			Summary:    "Verify rebuild backfill keeps concurrent body",
			ProjectDir: `D:\repo\demo`,
			Body:       "ConcurrentBodySignal77192 must survive metadata backfill",
		}); uErr != nil {
			t.Errorf("simulated concurrent body upsert failed: %v", uErr)
		}
		_, _ = hub.Core.DB().Exec(`UPDATE sessions_meta SET body_indexed_mtime = ?, body_index_kind = 'complete' WHERE session_key = ?`, nowMs, sessKey)
	}
	defer func() { hub.beforeBackfillHookFn = nil }()

	if _, _, err := hub.RebuildSearchIndex(); err != nil {
		t.Fatalf("RebuildSearchIndex failed: %v", err)
	}

	var kind string
	if err := hub.Core.DB().QueryRow(`SELECT body_index_kind FROM sessions_meta WHERE session_key = ?`, sessKey).Scan(&kind); err != nil || kind != "complete" {
		t.Fatalf("expected body_index_kind='complete', got %q err=%v", kind, err)
	}
	hits, err := hub.Search.Search(HybridQuery{Text: "ConcurrentBodySignal77192", Limit: 5})
	if err != nil || len(hits) != 1 || hits[0].Key != sessKey {
		t.Fatalf("metadata backfill erased concurrently indexed body: hits=%+v err=%v", hits, err)
	}
}

func TestRebuildSearchIndexFailsWhenLockedByReadOnlyReader(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows file sharing lock semantics test")
	}
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16, EnableZvec: false})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	// 写入文档并模拟历史遗留的旧版 search_fts_body 表
	if err := hub.Search.UpsertDoc(SearchDoc{
		Key:   "win:claude:locktest",
		Title: "LockTestDoc",
		Body:  "LegacyBloatMarker5510",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Search.ftsDB.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS search_fts_body USING fts5(body, tokenize='trigram')`); err != nil {
		t.Fatal(err)
	}

	// 打开 MCP 同类只读连接占用 fallback_fts.db
	ro, err := OpenSearchEngineReadOnly(hub.Search.ftsPath)
	if err != nil {
		t.Fatalf("OpenSearchEngineReadOnly failed: %v", err)
	}

	// 持有只读连接时，瘦身重建必须明确返回错误，绝不能假报成功
	_, _, rebuildErr := hub.RebuildSearchIndex()
	if rebuildErr == nil {
		_ = ro.Close()
		t.Fatalf("expected RebuildSearchIndex to fail while read-only reader holds database, got nil")
	}

	// 失败后主搜索引擎仍应保持可用（连接已恢复，不处于 nil 损坏状态）
	if hits, serr := hub.Search.Search(HybridQuery{Text: "LockTestDoc", Limit: 5}); serr != nil || len(hits) == 0 {
		_ = ro.Close()
		t.Fatalf("expected search engine to remain usable after locked rebuild error, got hits=%+v err=%v", hits, serr)
	}

	// 关闭只读连接后，重建应成功并彻底清除遗留 search_fts_body 表
	if err := ro.Close(); err != nil {
		t.Fatalf("close ro reader: %v", err)
	}
	if _, _, err := hub.RebuildSearchIndex(); err != nil {
		t.Fatalf("RebuildSearchIndex after releasing reader failed: %v", err)
	}
	var legacyName string
	if err := hub.Search.ftsDB.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='search_fts_body'`).Scan(&legacyName); err == nil && legacyName != "" {
		t.Fatalf("legacy search_fts_body table still exists after successful rebuild")
	}
}

func seedLegacyV3SearchDB(t *testing.T, dbPath, docKey, bodyToken string) {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open legacy v3 db: %v", err)
	}
	defer db.Close()
	stmts := []string{
		`CREATE TABLE search_meta (key TEXT PRIMARY KEY, val TEXT NOT NULL);`,
		`INSERT INTO search_meta(key, val) VALUES('schema_version', 'v3_legacy_body_trigram');`,
		`CREATE TABLE search_docs (
			doc_id INTEGER PRIMARY KEY AUTOINCREMENT,
			doc_key TEXT NOT NULL UNIQUE,
			doc_type TEXT NOT NULL DEFAULT 'session',
			agent_id TEXT NOT NULL DEFAULT '',
			env_id TEXT NOT NULL DEFAULT '',
			project_dir TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			embedding BLOB
		);`,
		`CREATE VIRTUAL TABLE search_fts_body USING fts5(body, tokenize='trigram', content='', contentless_delete=1);`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("seed legacy schema (%s): %v", s, err)
		}
	}
	res, err := db.Exec(`INSERT INTO search_docs(doc_key,doc_type,agent_id,env_id,project_dir,title,summary) VALUES(?,?,?,?,?,?,?)`,
		docKey, "ssh_log", "ssh", "ssh:gpu-01", "gpu-01", "Legacy SSH Incident", "Legacy summary")
	if err != nil {
		t.Fatalf("insert legacy search_docs: %v", err)
	}
	docID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("LastInsertId: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO search_fts_body(rowid, body) VALUES(?, ?)`, docID, "prefix "+bodyToken+" suffix"); err != nil {
		t.Fatalf("insert legacy search_fts_body: %v", err)
	}
}

func TestOpenSearchEngineAutoMigrationPreservesLegacySSHBody(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "fallback_fts.db")
	const docKey = "ssh_log|gpu-01|legacy-auto-1"
	const bodyToken = "LegacyAutoMigToken91823"
	seedLegacyV3SearchDB(t, dbPath, docKey, bodyToken)

	se, err := OpenSearchEngine("", dbPath, false)
	if err != nil {
		t.Fatalf("OpenSearchEngine auto-migration failed: %v", err)
	}
	defer se.Close()

	if !se.WasRebuilt() {
		t.Fatal("expected automatic migration to set WasRebuilt()=true")
	}
	var legacyTable string
	if se.ftsDB.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='search_fts_body'`).Scan(&legacyTable) == nil && legacyTable != "" {
		t.Fatalf("legacy search_fts_body still present after automatic migration")
	}
	hits, err := se.Search(HybridQuery{Text: bodyToken, DocType: "ssh_log", Limit: 5})
	if err != nil || len(hits) != 1 || hits[0].Key != docKey {
		t.Fatalf("automatic migration lost legacy SSH body: hits=%+v err=%v", hits, err)
	}
}

func TestOpenSearchEngineBlockedAutoMigrationDoesNotMarkCurrent(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows file sharing lock semantics test")
	}
	dbPath := filepath.Join(t.TempDir(), "fallback_fts.db")
	const docKey = "ssh_log|gpu-01|legacy-locked-1"
	const bodyToken = "LegacyLockedToken44109"
	seedLegacyV3SearchDB(t, dbPath, docKey, bodyToken)

	ro, err := OpenSearchEngineReadOnly(dbPath)
	if err != nil {
		t.Fatalf("OpenSearchEngineReadOnly failed: %v", err)
	}

	se, err := OpenSearchEngine("", dbPath, false)
	if err != nil {
		_ = ro.Close()
		t.Fatalf("OpenSearchEngine while locked failed: %v", err)
	}
	if se.WasRebuilt() {
		_ = se.Close()
		_ = ro.Close()
		t.Fatal("expected WasRebuilt()=false while legacy DB is locked by read-only reader")
	}
	var ver string
	if qErr := se.ftsDB.QueryRow(`SELECT val FROM search_meta WHERE key = 'schema_version'`).Scan(&ver); qErr != nil {
		_ = se.Close()
		_ = ro.Close()
		t.Fatalf("read schema_version failed: %v", qErr)
	}
	if ver == ftsSchemaVersion {
		_ = se.Close()
		_ = ro.Close()
		t.Fatalf("blocked automatic migration falsely marked schema_version=%q", ver)
	}
	var legacyTable string
	if qErr := se.ftsDB.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='search_fts_body'`).Scan(&legacyTable); qErr != nil || legacyTable != "search_fts_body" {
		_ = se.Close()
		_ = ro.Close()
		t.Fatalf("expected legacy search_fts_body preserved while blocked, got %q err=%v", legacyTable, qErr)
	}
	_ = se.Close()
	if err := ro.Close(); err != nil {
		t.Fatalf("close ro reader: %v", err)
	}

	// 释放外部只读占用后再次启动，自动迁移应重新触发并完整保留旧 SSH 正文词项
	se2, err := OpenSearchEngine("", dbPath, false)
	if err != nil {
		t.Fatalf("OpenSearchEngine retry after unlock failed: %v", err)
	}
	defer se2.Close()
	if !se2.WasRebuilt() {
		t.Fatal("expected automatic migration to run on next startup after lock released")
	}
	hits, err := se2.Search(HybridQuery{Text: bodyToken, DocType: "ssh_log", Limit: 5})
	if err != nil || len(hits) != 1 || hits[0].Key != docKey {
		t.Fatalf("retry automatic migration lost legacy SSH body: hits=%+v err=%v", hits, err)
	}
}

func TestSearchRebuildFailureLeavesOriginalDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "index.db")
	seedLegacyV3SearchDB(t, path, "ssh_log|original|1", "originalbodyneedle")
	docs := []preservedSearchDoc{{Key: "duplicate", DocType: "ssh_log"}, {Key: "duplicate", DocType: "ssh_log"}}
	if err := replaceCompactFTSFile(path, docs); err == nil {
		t.Fatal("expected staging failure for duplicate keys")
	}
	s, err := OpenSearchEngine("", path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hits, err := s.Search(HybridQuery{Text: "originalbodyneedle", DocType: "ssh_log"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("staging failure changed original data: hits=%v err=%v", hits, err)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".search_rebuild_*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("staging files were not cleaned: %v %v", matches, err)
	}
}

func TestTrigramBodyRecoveryHandlesUnicodeAndRepeatedTerms(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "index.db")
	seedLegacyV3SearchDB(t, path, "ssh_log|unicode|1", "数据库迁移测试 alpha重复词 alpha重复词 reconnectfailure")
	s, err := OpenSearchEngine("", path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, query := range []string{"数据库迁移", "alpha", "reconnectfailure"} {
		hits, err := s.Search(HybridQuery{Text: query, DocType: "ssh_log"})
		if err != nil || len(hits) != 1 {
			t.Fatalf("recovered body does not match %q: hits=%v err=%v", query, hits, err)
		}
	}
}
