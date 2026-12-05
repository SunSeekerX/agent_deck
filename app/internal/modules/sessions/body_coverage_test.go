package sessions

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualBodyIndexCompletesSampledLargeToolOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large-tool.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(`{"type":"response_item","payload":{"type":"function_call_output","output":"`); err != nil {
		t.Fatal(err)
	}
	chunk := strings.Repeat("A", 1024*1024)
	for i := 0; i < 10; i++ {
		if _, err := f.WriteString(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString(" MIDDLE_TOOL_RESULT_927461 "); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 11; i++ {
		if _, err := f.WriteString(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString("\"}}\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	m := fix16Session("large-tool")
	m.SourcePath, m.SourceSize, m.SourceMtime = path, info.Size(), info.ModTime().UnixMilli()
	outMeta, sampledText, sampled, err := ExtractSessionBodyForIndex(m)
	if err != nil || !sampled || strings.Contains(sampledText, "MIDDLE_TOOL_RESULT_927461") {
		t.Fatalf("automatic sampling was not bounded: sampled=%v err=%v", sampled, err)
	}
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.UpsertSessions([]SessionMeta{m}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.IndexSessionBodiesBatch([]BodyIndexItem{{Meta: outMeta, PlainText: sampledText, Sampled: true}}); err != nil || n != 1 {
		t.Fatalf("sample commit: n=%d err=%v", n, err)
	}
	auto, err := s.SessionsNeedingBodyIndexForMode(10, 0, nil, false)
	if err != nil || len(auto) != 0 {
		t.Fatalf("same version sampled repeatedly: %+v %v", auto, err)
	}
	full, err := s.SessionsNeedingBodyIndexForMode(10, 0, nil, true)
	if err != nil || len(full) != 1 {
		t.Fatalf("sample blocked complete queue: %+v %v", full, err)
	}
	progress, err := s.BodyIndexStats()
	if err != nil || progress.Indexed != 0 || progress.Sampled != 1 || progress.Pending != 1 {
		t.Fatalf("sample incorrectly reported complete: %+v %v", progress, err)
	}
	outMeta, text, sampled, err := ExtractCompleteSessionBodyForIndex(full[0])
	if err != nil || sampled || !strings.Contains(text, "MIDDLE_TOOL_RESULT_927461") {
		t.Fatalf("complete extraction lost a >16MiB tool result: len=%d sampled=%v err=%v", len(text), sampled, err)
	}
	if n, err := s.IndexSessionBodiesBatch([]BodyIndexItem{{Meta: outMeta, PlainText: text}}); err != nil || n != 1 {
		t.Fatalf("complete commit: n=%d err=%v", n, err)
	}
	text = ""
	if n, err := s.IndexSessionBodiesBatch([]BodyIndexItem{{Meta: m, PlainText: sampledText, Sampled: true}}); err != nil || n != 0 {
		t.Fatalf("late sample degraded complete body: n=%d err=%v", n, err)
	}
	hits, err := s.Search(SearchQuery{Text: "MIDDLE_TOOL_RESULT_927461"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("complete tool middle not searchable: %+v %v", hits, err)
	}
	progress, err = s.BodyIndexStats()
	if err != nil || progress.Indexed != 1 || progress.Sampled != 0 || progress.Pending != 0 {
		t.Fatalf("complete progress incorrect: %+v %v", progress, err)
	}
	full, err = s.SessionsNeedingBodyIndex(10)
	if err != nil || len(full) != 0 {
		t.Fatalf("complete body repeatedly queued: %+v %v", full, err)
	}
}

func TestCompleteBodyRejectsMalformedJSONAndKeepsLongText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.jsonl")
	legitimate := strings.Repeat("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/", 80)
	content, err := json.Marshal(map[string]any{"text": legitimate, "image": map[string]any{"type": "base64", "data": "BINARY_ONLY_7722"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(content, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	m := fix16Session("plain-long")
	m.SourcePath = path
	_, text, sampled, err := ExtractCompleteSessionBodyForIndex(m)
	if err != nil || sampled || !strings.Contains(text, legitimate) || strings.Contains(text, "BINARY_ONLY_7722") {
		t.Fatalf("legitimate long text removed or binary retained: len=%d err=%v", len(text), err)
	}
	if err := os.WriteFile(path, append(content, []byte("\n{")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ExtractCompleteSessionBodyForIndex(m); err == nil {
		t.Fatal("partial trailing JSON was marked complete")
	}
}

func TestCompleteSQLiteBodyIncludesToolOutputOnlyFromTargetSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE message(id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT)`,
		`CREATE TABLE part(id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, time_created INTEGER, data TEXT)`,
		`INSERT INTO message VALUES('m1','s1',1,'{"role":"assistant"}')`,
		`INSERT INTO message VALUES('m2','other',2,'{"content":"OTHER_SESSION_5511"}')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	part, err := json.Marshal(map[string]any{"type": "tool", "state": map[string]any{"output": strings.Repeat("noise ", 1000) + " SQLITE_TOOL_MIDDLE_8844 " + strings.Repeat("noise ", 1000)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part VALUES('p1','s1','m1',1,?)`, string(part)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	m := SessionMeta{AgentID: "opencode", SessionID: "s1", SourcePath: formatOpenCodeSQLiteSource(path, "s1")}
	_, text, sampled, err := ExtractCompleteSessionBodyForIndex(m)
	if err != nil || sampled || !strings.Contains(text, "SQLITE_TOOL_MIDDLE_8844") || strings.Contains(text, "OTHER_SESSION_5511") {
		t.Fatalf("SQLite body incomplete or cross-session: len=%d err=%v", len(text), err)
	}
	db, err = sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE part SET data='{' WHERE id='p1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ExtractCompleteSessionBodyForIndex(m); err == nil {
		t.Fatal("malformed SQLite body was silently accepted as complete")
	}
}
