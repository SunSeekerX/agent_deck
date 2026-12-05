package sessions

import (
	"errors"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/storage"
)

func mirrorMeta(key string, version int64) SessionMeta {
	return SessionMeta{Key: key, AgentID: "claude", EnvID: "windows", SessionID: key, Title: key, SourcePath: key + ".jsonl", SourceMtime: version, SourceSize: version, MessageCount: 2, TotalInputTokens: version}
}

func assertMirrorVersion(t *testing.T, s *Store, key string, want int64) {
	t.Helper()
	reader := &storage.Hub{Search: s.hub.Search}
	err := reader.ReadSessions(func(db storage.SQLReader) error {
		var version int64
		if err := db.QueryRow(`SELECT COALESCE(MAX(source_mtime),0) FROM sessions_meta WHERE session_key=?`, key).Scan(&version); err != nil {
			return err
		}
		if version != want {
			t.Fatalf("mirror %s version %d, want %d", key, version, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSessionMirrorDeleteAndRejectedBodyVersions(t *testing.T) {
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, b, c := mirrorMeta("a", 1), mirrorMeta("b", 2), mirrorMeta("c", 1)
	if err := s.UpsertSessions([]SessionMeta{a, b, c}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteIndexedSession(c.Key); err != nil {
		t.Fatal(err)
	}
	assertMirrorVersion(t, s, c.Key, 0)
	oldB := mirrorMeta("b", 1)
	n, err := s.IndexSessionBodiesBatch([]BodyIndexItem{{Meta: a, PlainText: "current a"}, {Meta: oldB, PlainText: "stale b"}, {Meta: c, PlainText: "deleted c"}})
	if err != nil || n != 1 {
		t.Fatalf("accepted=%d err=%v", n, err)
	}
	assertMirrorVersion(t, s, b.Key, 2)
	assertMirrorVersion(t, s, c.Key, 0)
}

func TestSessionMirrorFailureRefusesReadsAndRetriesUnchangedMeta(t *testing.T) {
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := mirrorMeta("retry", 1)
	if err := s.UpsertSessions([]SessionMeta{m}); err != nil {
		t.Fatal(err)
	}
	mirror := s.hub.Search.SessionsMirrorDB()
	if _, err := mirror.Exec(`CREATE TRIGGER deny_mirror BEFORE INSERT ON sessions_meta BEGIN SELECT RAISE(FAIL,'injected mirror failure'); END`); err != nil {
		t.Fatal(err)
	}
	m.SourceMtime = 2
	m.SourceSize = 2
	m.TotalInputTokens = 7
	if err := s.UpsertSessions([]SessionMeta{m}); err == nil {
		t.Fatal("mirror failure must be returned")
	}
	reader := &storage.Hub{Search: s.hub.Search}
	if err := reader.ReadSessions(func(storage.SQLReader) error { t.Error("stale read callback invoked"); return nil }); !errors.Is(err, storage.ErrSessionsMirrorUnavailable) {
		t.Fatalf("expected unavailable, got %v", err)
	}
	if _, err := mirror.Exec(`DROP TRIGGER deny_mirror`); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSessions([]SessionMeta{m}); err != nil {
		t.Fatal(err)
	}
	assertMirrorVersion(t, s, m.Key, 2)
}

func TestSessionMirrorReconcilesAfterBackupRestore(t *testing.T) {
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	h, err := storage.OpenHub(layout, storage.HubOptions{AppVersion: "1", HotCacheMB: 16, MaxBackups: 3})
	if err != nil {
		t.Fatal(err)
	}
	s := OpenStoreWithHub(h)
	if err := s.UpsertSessions([]SessionMeta{mirrorMeta("before", 1)}); err != nil {
		t.Fatal(err)
	}
	b, err := h.CreateBackup("mirror_restore")
	if err != nil {
		h.Close()
		t.Fatal(err)
	}
	if err := s.UpsertSessions([]SessionMeta{mirrorMeta("after", 2)}); err != nil {
		h.Close()
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if err := storage.RestoreBackupToLayout(layout, b.DirPath); err != nil {
		t.Fatal(err)
	}
	h, err = storage.OpenHub(layout, storage.HubOptions{AppVersion: "1", HotCacheMB: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	s = OpenStoreWithHub(h)
	assertMirrorVersion(t, s, "before", 1)
	assertMirrorVersion(t, s, "after", 0)
}
