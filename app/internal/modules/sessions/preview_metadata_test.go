package sessions

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSessionPreviewRevisionRefreshesExistingCache(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".cursor", "chats", "hash", "chat1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "store.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY,value TEXT); CREATE TABLE blobs(id TEXT PRIMARY KEY,data BLOB);
 INSERT INTO meta VALUES('0','{"agentId":"chat1","name":"Custom title"}');
 INSERT INTO blobs VALUES('u1','{"role":"user","content":"Actual first question"}');
 INSERT INTO blobs VALUES('a1','{"role":"assistant","content":"Actual final answer"}');`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	env := testWinEnv(home)
	fresh := scanCursorCached(env, nil)
	if len(fresh) != 1 || fresh[0].FirstMessage == "" {
		t.Fatalf("fresh fixture invalid: %+v", fresh)
	}
	legacy := fresh[0]
	legacy.MetaVersion = 2
	legacy.FirstMessage = ""
	legacy.LastMessage = ""
	legacy.EndStatus = ""
	legacy.LastMessageRole = ""
	got := scanCursorCached(env, newScanCache([]SessionMeta{legacy}))
	if len(got) != 1 || got[0].FirstMessage != "Actual first question" {
		t.Fatalf("existing v2 row bypasses repaired parser: %+v", got)
	}
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertSessions([]SessionMeta{legacy}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`UPDATE sessions_meta SET body_indexed_mtime = ?, body_index_kind = 'complete' WHERE session_key = ?`, legacy.SourceMtime, legacy.Key); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSessions(got); err != nil {
		t.Fatal(err)
	}
	var version int
	var indexedMtime int64
	if err := store.DB().QueryRow(`SELECT meta_ver, body_indexed_mtime FROM sessions_meta WHERE session_key = ?`, legacy.Key).Scan(&version, &indexedMtime); err != nil {
		t.Fatal(err)
	}
	if version != CurrentSessionMetaVersion || indexedMtime != legacy.SourceMtime {
		t.Fatalf("metadata upgrade lost body index: version=%d indexed=%d", version, indexedMtime)
	}
}

func TestSessionDetailCacheRevisionReparsesPersistedMessages(t *testing.T) {
	path := writeSessionPreviewFixture(t, "cx.jsonl", `{"type":"session_meta","payload":{"id":"cached1","cwd":"D:/repo"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Original request"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Actual final answer"}]}}
{"type":"compacted","payload":{"message":"Preserve the decisions from this completed task."}}
`)
	meta, ok := parseCodexMeta(testWinEnv(t.TempDir()), path, nil)
	if !ok {
		t.Fatal("scan failed")
	}
	fresh, err := LoadDetail(meta)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(filepath.Join(t.TempDir(), "isolated.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.UpsertSessions([]SessionMeta{meta}); err != nil {
		t.Fatal(err)
	}
	legacy := fresh
	legacy.Meta.LastMessage = "Preserve the decisions from this completed task."
	legacy.Meta.LastMessageRole = "system"
	legacy.Meta.EndStatus = SessionStatusError
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	oldKey := fmt.Sprintf("%s@%d:%d:usage_v2", meta.Key, meta.SourceMtime, meta.SourceSize)
	if err := s.hub.KV.PutCompressed(detailKVNamespace, oldKey, raw); err != nil {
		t.Fatal(err)
	}
	s.hub.Cache.TrackGroupKey("sdet:"+meta.Key, "sdet:"+oldKey)
	s.hub.Cache.SetObject("sdet:"+oldKey, legacy)
	s.hub.Cache.SetBytes("sdet:"+oldKey, raw)
	if s.hub.KV == nil {
		t.Fatal("fixture requires persistent KV")
	}
	if _, ok, err := s.hub.KV.GetCompressed(detailKVNamespace, oldKey); err != nil || !ok {
		t.Fatalf("old cache was not seeded: %v %v", ok, err)
	}
	got, err := s.LoadDetailCached(meta)
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta.EndStatus != fresh.Meta.EndStatus || got.Meta.LastMessage != fresh.Meta.LastMessage {
		t.Fatalf("repaired disk result=%q/%q; persisted old cache=%q/%q", fresh.Meta.EndStatus, fresh.Meta.LastMessage, got.Meta.EndStatus, got.Meta.LastMessage)
	}
	if _, ok, err := s.hub.KV.GetCompressed(detailKVNamespace, oldKey); err != nil || ok {
		t.Fatalf("old detail cache not evicted: exists=%v err=%v", ok, err)
	}
}

func TestSessionCompactionMentionsDoNotChangeEndStatus(t *testing.T) {
	path := writeSessionPreviewFixture(t, "cx.jsonl", `{"type":"session_meta","payload":{"id":"cx1","cwd":"D:/repo"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Finish the task"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Task finished"}]}}
{"type":"compacted","payload":{"message":"An earlier turn was interrupted by user. The final requested task is complete."}}
`)
	meta, ok := parseCodexMeta(testWinEnv(t.TempDir()), path, nil)
	if !ok {
		t.Fatal("scan failed")
	}
	det, err := LoadDetail(meta)
	if err != nil {
		t.Fatal(err)
	}
	if det.Meta.EndStatus != SessionStatusCompleted || det.Meta.LastMessage != "Task finished" {
		t.Fatalf("nonterminal compaction misclassified: status=%q last=%q", det.Meta.EndStatus, det.Meta.LastMessage)
	}
}

func TestSessionNewUserMessageSupersedesPreviousEndStatus(t *testing.T) {
	raw := `{"type":"user","uuid":"u1","sessionId":"c1","message":{"role":"user","content":"Original question"}}
{"type":"assistant","uuid":"a1","sessionId":"c1","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tool1","name":"Bash","input":{"command":"build"}}]}}
{"type":"user","uuid":"u2","sessionId":"c1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool1","is_error":true,"content":"Build failed"}]}}
`
	path := writeSessionPreviewFixture(t, "claude.jsonl", raw)
	meta, ok := parseClaudeMeta(testWinEnv(t.TempDir()), path)
	if !ok || meta.EndStatus != SessionStatusError {
		t.Fatalf("fixture: %+v", meta)
	}
	raw += `{"type":"user","uuid":"u3","sessionId":"c1","message":{"role":"user","content":"Please retry with corrected settings"}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	det, err := LoadDetail(meta)
	if err != nil {
		t.Fatal(err)
	}
	if det.Meta.EndStatus != SessionStatusWaitingReply {
		t.Fatalf("new last message=%q but old terminal status remains=%q", det.Meta.LastMessage, det.Meta.EndStatus)
	}
}

func TestSessionStartupSearchRebuildIncludesPreviews(t *testing.T) {
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	meta := mirrorMeta("startup", 1)
	meta.FirstMessage = "uniqueneedlemarker"
	if err := s.UpsertSessions([]SessionMeta{meta}); err != nil {
		t.Fatal(err)
	}
	before, err := s.Search(SearchQuery{Text: "uniqueneedlemarker"})
	if err != nil || len(before) != 1 {
		t.Fatalf("fixture search=%+v err=%v", before, err)
	}
	if err := s.hub.Search.DeleteDocsBatch([]string{meta.Key}); err != nil {
		t.Fatal(err)
	}
	s.syncRebuiltSearchState(false)
	after, err := s.Search(SearchQuery{Text: "uniqueneedlemarker"})
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 1 {
		t.Fatalf("startup rebuild dropped first-message index: before=%d after=%d", len(before), len(after))
	}
}

func TestGrokHistoryAppendUpdatesActiveTime(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".grok", "sessions", "g1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "summary.json"), []byte(`{"info":{"id":"g1"},"generated_title":"Test","last_active_at":"2026-12-08T01:00:00Z"}`), 0600); err != nil {
		t.Fatal(err)
	}
	hp := filepath.Join(dir, "chat_history.jsonl")
	first := "{\"role\":\"user\",\"content\":\"hello\",\"timestamp\":\"2026-12-08T01:00:00Z\"}\n"
	if err := os.WriteFile(hp, []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	env := testWinEnv(home)
	old := scanGrokCached(env, nil)
	if len(old) != 1 {
		t.Fatal(old)
	}
	if err := os.WriteFile(hp, []byte(first+"{\"role\":\"assistant\",\"content\":\"new answer\",\"timestamp\":\"2026-12-09T01:00:00Z\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got := scanGrokCached(env, newScanCache(old))
	if len(got) != 1 {
		t.Fatal(got)
	}
	if got[0].LastActiveAt != parseTimestampMs("2026-12-09T01:00:00Z") {
		t.Fatalf("last message updated to %q but lastActiveAt stayed %d", got[0].LastMessage, got[0].LastActiveAt)
	}
}

func TestSessionTerminalRecordsWithoutText(t *testing.T) {
	for _, tc := range []struct{ agent, raw, want string }{
		{"claude", `{"type":"user","message":{"role":"user","content":"Request"}}
{"type":"assistant","message":{"role":"assistant","stop_reason":"max_tokens","content":[]}}
`, SessionStatusMaxTokens},
		{"pi", `{"type":"message","message":{"role":"user","content":"Request"}}
{"type":"message","message":{"role":"assistant","stopReason":"aborted","content":[]}}
`, SessionStatusInterrupted},
		{"antigravity", `{"type":"USER_INPUT","content":"Request"}
{"type":"PLANNER_RESPONSE","source":"MODEL","status":"CANCELLED","content":""}
`, SessionStatusInterrupted},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			p := writeSessionPreviewFixture(t, "session.jsonl", tc.raw)
			meta := SessionMeta{AgentID: tc.agent, SessionID: "terminal", SourcePath: p}
			var detail SessionDetail
			var err error
			switch tc.agent {
			case "claude":
				detail, err = loadClaude(meta)
			case "pi":
				detail, err = loadPiStyleJSONL(meta)
			case "antigravity":
				detail, err = loadAntigravity(meta)
			}
			if err != nil {
				t.Fatal(err)
			}
			if detail.Meta.EndStatus != tc.want {
				t.Fatalf("empty terminal record lost: got %q want %q", detail.Meta.EndStatus, tc.want)
			}
			if len(detail.Messages) != 1 {
				t.Fatalf("empty status-only record rendered as a message: %+v", detail.Messages)
			}
		})
	}
}

func TestOpenCodeJSONPreviewUsesMessageTime(t *testing.T) {
	root := filepath.Join(t.TempDir(), "storage")
	fixtures := map[string]string{
		"session/project/s1.json": `{"id":"s1","title":"Conversation"}`,
		"message/s1/001.json":     `{"id":"m1","role":"assistant","time":{"created":1700000020000}}`,
		"message/s1/002.json":     `{"id":"m2","role":"user","time":{"created":1700000010000}}`,
		"part/m1/p.json":          `{"type":"text","text":"Actual final answer"}`,
		"part/m2/p.json":          `{"type":"text","text":"Actual first request"}`,
	}
	for name, data := range fixtures {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	list := scanOpenCodeJSON(testWinEnv(t.TempDir()), root, nil)
	if len(list) != 1 {
		t.Fatal(list)
	}
	det, err := LoadDetail(list[0])
	if err != nil {
		t.Fatal(err)
	}
	if list[0].LastMessage != det.Meta.LastMessage {
		t.Fatalf("scan sorted filename: %q/%q; detail sorted timestamps: %q/%q", list[0].LastMessage, list[0].EndStatus, det.Meta.LastMessage, det.Meta.EndStatus)
	}
}

func writeSessionPreviewFixture(t *testing.T, name, raw string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSessionExplicitStatusSurvivesDetailNormalization(t *testing.T) {
	for _, tc := range []struct{ agent, raw, want string }{
		{"codex", `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Earlier response"}]}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<turn_aborted>The user interrupted this turn.</turn_aborted>"}]}}
`, SessionStatusInterrupted},
		{"pi", `{"type":"message","message":{"role":"toolResult","isError":true,"content":"Build failed"}}
`, SessionStatusError},
		{"antigravity", `{"type":"USER_INPUT","content":"Request"}
{"type":"GENERIC","status":"CANCELLED","error":"The command was cancelled"}
`, SessionStatusInterrupted},
		{"claude", `{"type":"user","toolUseResult":{"interrupted":true},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"Stopped"}]}}
`, SessionStatusInterrupted},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			p := writeSessionPreviewFixture(t, "status.jsonl", tc.raw)
			detail, err := LoadDetail(SessionMeta{AgentID: tc.agent, SessionID: "status", SourcePath: p})
			if err != nil {
				t.Fatal(err)
			}
			if detail.Meta.EndStatus != tc.want {
				t.Fatalf("status lost: got %q want %q", detail.Meta.EndStatus, tc.want)
			}
		})
	}
}
