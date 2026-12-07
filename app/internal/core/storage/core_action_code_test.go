package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"agent_deck/internal/core/config"
)

func TestCoreDBChangeLogsActionCodePersistenceAndV2Migration(t *testing.T) {
	t.Parallel()
	// 1. 全新数据库：验证 remote_rule_save 与 sftp_save 动作码完整写入并原样读回
	dbPath := filepath.Join(t.TempDir(), "core.db")
	core, err := OpenCoreDB(dbPath)
	if err != nil {
		t.Fatalf("OpenCoreDB failed: %v", err)
	}
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	recs := []appcfg.ChangeRecord{
		{
			ID:         "chg_remote_rule_1",
			Timestamp:  now,
			Category:   "rule",
			Action:     "Remote Rule Save",
			ActionCode: "remote_rule_save",
			AgentID:    "claude",
			AgentName:  "Claude Code",
			Summary:    "remote rule",
		},
		{
			ID:         "chg_sftp_1",
			Timestamp:  now.Add(time.Second),
			Category:   "remote",
			Action:     "SFTP Remote Save",
			ActionCode: "sftp_save",
			AgentID:    "ssh:prod",
			AgentName:  "SSH · prod",
			Summary:    "sftp save",
		},
	}
	for _, r := range recs {
		if err := core.InsertChangeRecord(r, 100); err != nil {
			t.Fatalf("InsertChangeRecord(%s) failed: %v", r.ID, err)
		}
	}
	got, err := core.ListChangeRecords(20)
	if err != nil {
		t.Fatalf("ListChangeRecords failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 records, got %d", len(got))
	}
	if got[0].ID != "chg_sftp_1" || got[0].ActionCode != "sftp_save" {
		t.Fatalf("expected newest record sftp_save, got %+v", got[0])
	}
	if got[1].ID != "chg_remote_rule_1" || got[1].ActionCode != "remote_rule_save" {
		t.Fatalf("expected second record remote_rule_save, got %+v", got[1])
	}
	_ = core.Close()

	// 重新打开后再次读回，确保落盘持久化不丢失 ActionCode
	core2, err := OpenCoreDB(dbPath)
	if err != nil {
		t.Fatalf("reopen CoreDB failed: %v", err)
	}
	defer core2.Close()
	got2, err := core2.ListChangeRecords(20)
	if err != nil || len(got2) != 2 || got2[1].ActionCode != "remote_rule_save" || got2[0].ActionCode != "sftp_save" {
		t.Fatalf("ActionCode lost after reopen: err=%v got=%+v", err, got2)
	}

	// 2. 模拟旧版 v2 数据库（change_logs 无 action_code 列）：验证平滑升级并支持新写入与旧行兜底
	v2Path := filepath.Join(t.TempDir(), "core_v2.db")
	rawDB, err := sql.Open("turso", v2Path)
	if err != nil {
		t.Fatalf("open raw v2 db: %v", err)
	}
	legacyStmts := []string{
		`CREATE TABLE sessions_meta (session_key TEXT PRIMARY KEY, agent_id TEXT NOT NULL, agent_name TEXT NOT NULL, env_id TEXT NOT NULL, env_label TEXT NOT NULL, session_id TEXT NOT NULL, last_active_at INTEGER NOT NULL DEFAULT 0, body_indexed_mtime INTEGER NOT NULL DEFAULT 0, body_index_kind TEXT NOT NULL DEFAULT '', source_size INTEGER NOT NULL DEFAULT 0, source_path TEXT NOT NULL DEFAULT '');`,
		`CREATE TABLE change_logs (
			id TEXT PRIMARY KEY,
			timestamp_ms INTEGER NOT NULL,
			category TEXT NOT NULL,
			action TEXT NOT NULL,
			agent_id TEXT NOT NULL DEFAULT '',
			agent_name TEXT NOT NULL DEFAULT '',
			env_id TEXT NOT NULL DEFAULT '',
			env_label TEXT NOT NULL DEFAULT '',
			target_path TEXT NOT NULL DEFAULT '',
			snapshot_path TEXT NOT NULL DEFAULT '',
			files_json TEXT NOT NULL DEFAULT '[]',
			summary TEXT NOT NULL DEFAULT '',
			added_lines INTEGER NOT NULL DEFAULT 0,
			removed_lines INTEGER NOT NULL DEFAULT 0,
			diff_preview TEXT NOT NULL DEFAULT ''
		);`,
		`INSERT INTO change_logs (id, timestamp_ms, category, action) VALUES ('legacy_sftp', 1700000000000, 'remote', 'SFTP Remote Save');`,
		`INSERT INTO change_logs (id, timestamp_ms, category, action) VALUES ('legacy_en_remote_rule', 1700000001000, 'rule', 'Remote Rule Save');`,
		`INSERT INTO change_logs (id, timestamp_ms, category, action) VALUES ('legacy_de_remote_rule', 1700000002000, 'rule', 'Remote-Regel-Speicherung');`,
		`PRAGMA user_version = 2;`,
	}
	for _, s := range legacyStmts {
		if _, err := rawDB.Exec(s); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v2 db failed (%s): %v", s, err)
		}
	}
	_ = rawDB.Close()

	migrated, err := OpenCoreDB(v2Path)
	if err != nil {
		t.Fatalf("OpenCoreDB v2->v3 migration failed: %v", err)
	}
	defer migrated.Close()

	if err := migrated.InsertChangeRecord(appcfg.ChangeRecord{
		ID:         "post_mig_remote_rule",
		Timestamp:  now,
		Category:   "rule",
		Action:     "Remote Rule Save",
		ActionCode: "remote_rule_save",
	}, 100); err != nil {
		t.Fatalf("InsertChangeRecord after v2->v3 migration failed: %v", err)
	}
	migList, err := migrated.ListChangeRecords(20)
	if err != nil || len(migList) != 4 {
		t.Fatalf("ListChangeRecords after migration: err=%v list=%+v", err, migList)
	}
	byID := map[string]appcfg.ChangeRecord{}
	for _, r := range migList {
		byID[r.ID] = r
	}
	if byID["post_mig_remote_rule"].ActionCode != "remote_rule_save" {
		t.Fatalf("expected post-migration ActionCode=remote_rule_save, got %+v", byID["post_mig_remote_rule"])
	}
	if byID["legacy_de_remote_rule"].ActionCode != "remote_rule_save" {
		t.Fatalf("expected legacy German Remote-Regel-Speicherung normalized to remote_rule_save, got %+v", byID["legacy_de_remote_rule"])
	}
	if byID["legacy_en_remote_rule"].ActionCode != "remote_rule_save" {
		t.Fatalf("expected legacy English Remote Rule Save normalized to remote_rule_save, got %+v", byID["legacy_en_remote_rule"])
	}
	if byID["legacy_sftp"].ActionCode != "sftp_save" {
		t.Fatalf("expected legacy SFTP Remote Save normalized to sftp_save, got %+v", byID["legacy_sftp"])
	}
}
