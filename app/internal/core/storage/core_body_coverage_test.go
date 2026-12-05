package storage

import (
	"database/sql"
	"testing"
)

func TestBodyCoverageMigrationClassifiesLegacySamples(t *testing.T) {
	db, err := sql.Open("turso", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE sessions_meta (
		session_key TEXT PRIMARY KEY, agent_id TEXT, env_id TEXT, last_active_at INTEGER,
		source_path TEXT, source_size INTEGER, body_indexed_mtime INTEGER
	)`); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		key, path     string
		size, indexed int64
		want          string
	}{
		{"small", "C:/small.jsonl", 100, 100, "complete"},
		{"large", "C:/large.jsonl", 21 * 1024 * 1024, 100, "sampled"},
		{"shared", "sqlite:C:/shared.db:id", 50 * 1024 * 1024, 100, "complete"},
		{"pending", "C:/pending.jsonl", 21 * 1024 * 1024, 0, ""},
	}
	for _, row := range rows {
		if _, err := db.Exec(`INSERT INTO sessions_meta VALUES(?, 'codex', 'windows', 100, ?, ?, ?)`, row.key, row.path, row.size, row.indexed); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
	core := &CoreDB{db: db}
	if err := core.migrate(); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		var kind string
		if err := db.QueryRow(`SELECT body_index_kind FROM sessions_meta WHERE session_key=?`, row.key).Scan(&kind); err != nil || kind != row.want {
			t.Fatalf("legacy %s classification=%q want=%q err=%v", row.key, kind, row.want, err)
		}
	}
	if err := core.migrate(); err != nil {
		t.Fatalf("repeat migration failed: %v", err)
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != CoreSchemaVersion {
		t.Fatalf("version=%d err=%v", version, err)
	}
}
