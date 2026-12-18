package storage

import (
	"database/sql"
	"fmt"
	"os"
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

func TestCoreDBDeleteAndClearChangeRecords(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "core.db")
	core, err := OpenCoreDB(dbPath)
	if err != nil {
		t.Fatalf("OpenCoreDB failed: %v", err)
	}
	defer core.Close()

	base := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	const total = 450
	for i := 0; i < total; i++ {
		if err := core.InsertChangeRecord(appcfg.ChangeRecord{
			ID:        fmt.Sprintf("chg-batch-%04d", i),
			Timestamp: base.Add(time.Duration(i) * time.Second),
			Category:  "config",
			Action:    "visual_save",
			Summary:   fmt.Sprintf("item %d", i),
		}, 500); err != nil {
			t.Fatalf("InsertChangeRecord(%d): %v", i, err)
		}
	}

	all, err := core.ListChangeRecords(0)
	if err != nil || len(all) != total {
		t.Fatalf("ListChangeRecords(0) = (%d, %v), want %d", len(all), err, total)
	}

	// Delete >400 records (exercises multi-batch chunking) plus duplicates and missing IDs.
	delIDs := make([]string, 0, 425)
	for i := 0; i < 420; i++ {
		delIDs = append(delIDs, fmt.Sprintf("chg-batch-%04d", i))
	}
	delIDs = append(delIDs, "chg-batch-0001", "nonexistent-id", " ")
	n, err := core.DeleteChangeRecords(delIDs)
	if err != nil || n != 420 {
		t.Fatalf("DeleteChangeRecords = (%d, %v), want 420", n, err)
	}

	rem, err := core.ListChangeRecords(0)
	if err != nil || len(rem) != 30 {
		t.Fatalf("remaining records = (%d, %v), want 30", len(rem), err)
	}

	// Read-only handle must reject delete and clear.
	ro, err := OpenCoreDBReadOnly(dbPath)
	if err != nil {
		t.Fatalf("OpenCoreDBReadOnly: %v", err)
	}
	if _, err := ro.DeleteChangeRecords([]string{rem[0].ID}); err == nil {
		_ = ro.Close()
		t.Fatal("expected read-only CoreDB to reject DeleteChangeRecords")
	}
	if _, err := ro.ClearChangeRecords(); err == nil {
		_ = ro.Close()
		t.Fatal("expected read-only CoreDB to reject ClearChangeRecords")
	}
	_ = ro.Close()

	cleared, err := core.ClearChangeRecords()
	if err != nil || cleared != 30 {
		t.Fatalf("ClearChangeRecords = (%d, %v), want 30", cleared, err)
	}
	empty, err := core.ListChangeRecords(0)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected 0 records after clear, got (%d, %v)", len(empty), err)
	}
}

func TestCoreDBAtomicPredecessorUpdateAndClearSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "core.db")
	core, err := OpenCoreDB(dbPath)
	if err != nil {
		t.Fatalf("OpenCoreDB failed: %v", err)
	}
	defer core.Close()

	appcfg.RegisterChangeLogBackend(dir, core)
	t.Cleanup(func() { appcfg.RegisterChangeLogBackend(dir, nil) })

	snapDir := filepath.Join(dir, "snapshots")
	target := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(target, []byte("v0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapA, err := appcfg.CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapB, err := appcfg.CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapC, err := appcfg.CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	for _, rec := range []appcfg.ChangeRecord{
		{ID: "db-a", Timestamp: base, Category: "config", Action: "visual_save", AgentID: "claude", TargetPath: target, SnapshotPath: snapA.SnapPath},
		{ID: "db-b", Timestamp: base.Add(time.Minute), Category: "config", Action: "visual_save", AgentID: "claude", TargetPath: target, SnapshotPath: snapB.SnapPath},
		{ID: "db-c", Timestamp: base.Add(2 * time.Minute), Category: "config", Action: "visual_save", AgentID: "claude", TargetPath: target, SnapshotPath: snapC.SnapPath},
	} {
		if _, err := appcfg.AppendChangeLog(dir, rec); err != nil {
			t.Fatalf("AppendChangeLog(%s): %v", rec.ID, err)
		}
	}

	// Delete middle record db-b through registered CoreDB backend with orphan cleanup enabled.
	res, err := appcfg.DeleteChangeLogsWithOptions(dir, []string{"db-b"}, appcfg.ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || res.RecordsDeleted != 1 || res.SnapshotsDeleted != 0 {
		t.Fatalf("unexpected DeleteChangeLogsWithOptions result: err=%v res=%+v", err, res)
	}
	if _, err := os.Stat(snapB.SnapPath); err != nil {
		t.Fatalf("snapB must survive while db-a references it in CoreDB: %v", err)
	}

	list, err := appcfg.ListChangeLogs(dir, 10)
	if err != nil || len(list) != 2 || list[1].ID != "db-a" {
		t.Fatalf("unexpected CoreDB records after deleting db-b: err=%v list=%+v", err, list)
	}
	if len(list[1].Files) != 1 ||
		list[1].Files[0].AfterState != appcfg.ChangeAfterStateSnapshot ||
		list[1].Files[0].AfterSnapshotPath != snapB.SnapPath {
		t.Fatalf("CoreDB did not persist predecessor after-state handoff: %+v", list[1])
	}

	// Read-only CoreDB rejects atomic update/clear snapshot methods.
	ro, err := OpenCoreDBReadOnly(dbPath)
	if err != nil {
		t.Fatalf("OpenCoreDBReadOnly: %v", err)
	}
	if _, err := ro.DeleteAndUpdateChangeRecords([]string{"db-c"}, list[1:2]); err == nil {
		_ = ro.Close()
		t.Fatal("expected read-only CoreDB to reject DeleteAndUpdateChangeRecords")
	}
	if _, err := ro.ClearChangeRecordsSnapshot(); err == nil {
		_ = ro.Close()
		t.Fatal("expected read-only CoreDB to reject ClearChangeRecordsSnapshot")
	}
	_ = ro.Close()

	// ClearChangeLogsWithOptions atomically returns exact deleted IDs and cleans all 3 snapshots.
	clearRes, err := appcfg.ClearChangeLogsWithOptions(dir, appcfg.ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || clearRes.RecordsDeleted != 2 || len(clearRes.DeletedIDs) != 2 || clearRes.SnapshotsDeleted != 3 {
		t.Fatalf("unexpected ClearChangeLogsWithOptions result: err=%v res=%+v", err, clearRes)
	}
}
