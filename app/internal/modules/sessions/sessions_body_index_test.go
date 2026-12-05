package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/storage"
)

func fix16Session(key string) SessionMeta {
	return SessionMeta{Key: key, AgentID: "codex", EnvID: "windows", EnvLabel: "Windows", SessionID: key,
		Title: "original title", SourcePath: "D:/isolated/" + key + ".jsonl", SourceMtime: 100, SourceSize: 32}
}

func TestFix16MetadataSyncKeepsCompleteBody(t *testing.T) {
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := fix16Session("metadata")
	if err := s.UpsertSessions([]SessionMeta{m}); err != nil {
		t.Fatal(err)
	}
	if err := s.IndexSessionContent(m, "BodyNeedle998811"); err != nil {
		t.Fatal(err)
	}
	m.EnvLabel = "renamed environment"
	m.Title = "renamed title"
	m.Summary = "renamed summary"
	if _, _, err := s.SyncSessionsIncrementalScoped([]SessionMeta{m}, map[string]bool{"windows": true}, nil); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(SearchQuery{Text: "BodyNeedle998811"})
	if err != nil || len(hits) != 1 || hits[0].Title != m.Title {
		t.Fatalf("body lost after metadata update: hits=%+v err=%v", hits, err)
	}
	pending, err := s.SessionsNeedingBodyIndex(10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("unchanged source unnecessarily invalidated: %+v %v", pending, err)
	}
}

func TestFix16BodyCommitRejectsChangedSourceGeneration(t *testing.T) {
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cases := []struct {
		name   string
		change func(*SessionMeta)
	}{
		{"same_millisecond_size", func(m *SessionMeta) { m.SourceSize++ }},
		{"timestamp_rollback", func(m *SessionMeta) { m.SourceMtime-- }},
		{"new_timestamp", func(m *SessionMeta) { m.SourceMtime++ }},
		{"moved_path", func(m *SessionMeta) { m.SourcePath += ".moved" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old := fix16Session(tc.name)
			if err := s.UpsertSessions([]SessionMeta{old}); err != nil {
				t.Fatal(err)
			}
			current := old
			tc.change(&current)
			if err := s.UpsertSessions([]SessionMeta{current}); err != nil {
				t.Fatal(err)
			}
			if ok, err := s.IndexSessionBodyIfExists(old, "StalePayload99881"); err != nil || ok {
				t.Fatalf("stale source accepted: ok=%v err=%v", ok, err)
			}
			var marked int64
			if err := s.DB().QueryRow(`SELECT body_indexed_mtime FROM sessions_meta WHERE session_key=?`, current.Key).Scan(&marked); err != nil || marked != 0 {
				t.Fatalf("new source marked complete: %d %v", marked, err)
			}
			if ok, err := s.IndexSessionBodyIfExists(current, "FreshPayload77662"); err != nil || !ok {
				t.Fatalf("current source rejected: ok=%v err=%v", ok, err)
			}
			if err := s.DeleteIndexedSession(current.Key); err != nil {
				t.Fatal(err)
			}
			if err := s.IndexSessionContent(current, "DeletedPayload55331"); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := s.DB().QueryRow(`SELECT COUNT(*) FROM sessions_meta WHERE session_key=?`, current.Key).Scan(&count); err != nil || count != 0 {
				t.Fatalf("deleted source resurrected: %d %v", count, err)
			}
		})
	}
}

func TestFix16SearchFailureKeepsBodyPendingAndRetryable(t *testing.T) {
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := fix16Session("retry")
	if err := s.UpsertSessions([]SessionMeta{m}); err != nil {
		t.Fatal(err)
	}
	if err := s.hub.Search.Close(); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.IndexSessionBodyIfExists(m, "RetryPayload99441"); err == nil || ok {
		t.Fatalf("closed search incorrectly succeeded: %v %v", ok, err)
	}
	pending, err := s.SessionsNeedingBodyIndex(10)
	if err != nil || len(pending) != 1 || pending[0].Key != m.Key {
		t.Fatalf("failed search removed pending work: %+v %v", pending, err)
	}
	s.hub.Search, err = storage.OpenSearchEngine("", ":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.IndexSessionBodyIfExists(m, "RetryPayload99441"); err != nil || !ok {
		t.Fatalf("retry failed: %v %v", ok, err)
	}
	hits, err := s.Search(SearchQuery{Text: "RetryPayload99441"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("successful retry not searchable: %+v %v", hits, err)
	}
}

func TestFix16TransientJSONFailurePreservesCacheButDeletionDoesNot(t *testing.T) {
	home := t.TempDir()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home, Available: true}
	path := filepath.Join(home, ".kiro", "sessions", "cli", "conversation.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	valid := `{"id":"session42","title":"complete","messages":[{"role":"user","content":"hi"}]}`
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	cached := ScanAll([]envscan.Environment{env})
	if len(cached) != 1 {
		t.Fatalf("fixture not discovered: %+v", cached)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	report := ScanAllWithCacheReport([]envscan.Environment{env}, cached)
	if len(report.Sessions) != 1 || report.Sessions[0].Key != cached[0].Key || report.Sessions[0].SourceSize != cached[0].SourceSize {
		t.Fatalf("partial JSON lost successful snapshot: %+v", report)
	}
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.UpsertSessions(cached); err != nil {
		t.Fatal(err)
	}
	if _, n, err := s.SyncSessionsIncrementalScoped(report.Sessions, report.ScannedEnvIDs, report.PreserveEnvIDs); err != nil || n != 0 {
		t.Fatalf("transient failure deleted index: n=%d err=%v", n, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	report = ScanAllWithCacheReport([]envscan.Environment{env}, cached)
	if len(report.Sessions) != 0 {
		t.Fatalf("deleted file retained: %+v", report.Sessions)
	}
	if _, n, err := s.SyncSessionsIncrementalScoped(report.Sessions, report.ScannedEnvIDs, report.PreserveEnvIDs); err != nil || n != 1 {
		t.Fatalf("real deletion not pruned: n=%d err=%v", n, err)
	}
}

func TestFix16ExtractFullTextKeepsOverEightMiBMiddle(t *testing.T) {
	body := strings.Repeat("a", 3*1024*1024) + " MIDDLE_ONLY_NEEDLE_88771 " + strings.Repeat("b", 7*1024*1024)
	got := ExtractDetailPlainText(SessionDetail{Messages: []SessionMessage{{PlainText: body}}})
	if got != body {
		t.Fatalf("full conversation changed or truncated: got=%d want=%d", len(got), len(body))
	}
}

func TestFix16TruncatedJSONLPreservesOriginalID(t *testing.T) {
	home := t.TempDir()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home, Available: true}
	path := filepath.Join(home, ".codex", "sessions", "rollout.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"original-real-id\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cached := ScanAll([]envscan.Environment{env})
	if len(cached) != 1 {
		t.Fatalf("fixture not discovered: %+v", cached)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	report := ScanAllWithCacheReport([]envscan.Environment{env}, cached)
	if len(report.Sessions) != 1 || report.Sessions[0].SessionID != "original-real-id" {
		t.Fatalf("partial JSONL replaced ID with filename fallback: %+v", report.Sessions)
	}
	if _, err := LoadDetail(report.Sessions[0]); err == nil {
		t.Fatal("partial JSONL was accepted as an empty successful detail")
	}
}
