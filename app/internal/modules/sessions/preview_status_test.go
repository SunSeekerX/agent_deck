package sessions

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/storage"
)

func testWinEnv(home string) envscan.Environment {
	return envscan.Environment{
		ID:        "windows",
		Kind:      envscan.KindWindows,
		Label:     "Windows 11",
		OSFamily:  "windows11",
		HomeDir:   home,
		Available: true,
	}
}

func TestClaudePreviewAndAllEndStatuses(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := testWinEnv(tmp)

	cases := []struct {
		name       string
		lines      []string
		wantFirst  string
		wantLast   string
		wantRole   string
		wantStatus string
	}{
		{
			name: "completed_end_turn",
			lines: []string{
				`{"type":"user","uuid":"u1","sessionId":"c1","cwd":"D:/code/ssx/agent_deck","timestamp":"2026-12-09T01:00:00Z","message":{"role":"user","content":"Check timezone conversion in sessions"}}`,
				`{"type":"assistant","uuid":"a1","sessionId":"c1","timestamp":"2026-12-09T01:00:12Z","message":{"role":"assistant","model":"claude-sonnet-4-5","stop_reason":"end_turn","content":[{"type":"text","text":"Updated sessions to format timestamps with Beijing UTC+8 and compact relative time."}]}}`,
			},
			wantFirst:  "Check timezone conversion in sessions",
			wantLast:   "Updated sessions to format timestamps with Beijing UTC+8 and compact relative time.",
			wantRole:   "assistant",
			wantStatus: SessionStatusCompleted,
		},
		{
			name: "waiting_reply",
			lines: []string{
				`{"type":"user","uuid":"u1","sessionId":"c2","cwd":"D:/code/ssx/agent_deck","timestamp":"2026-12-09T01:01:00Z","message":{"role":"user","content":"First question"}}`,
				`{"type":"assistant","uuid":"a1","sessionId":"c2","timestamp":"2026-12-09T01:01:05Z","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"First answer"}]}}`,
				`{"type":"user","uuid":"u2","sessionId":"c2","timestamp":"2026-12-09T01:01:10Z","message":{"role":"user","content":"Can you also add relative time?"}}`,
			},
			wantFirst:  "First question",
			wantLast:   "Can you also add relative time?",
			wantRole:   "user",
			wantStatus: SessionStatusWaitingReply,
		},
		{
			name: "tool_pending",
			lines: []string{
				`{"type":"user","uuid":"u1","sessionId":"c3","cwd":"D:/code/ssx/agent_deck","timestamp":"2026-12-09T01:02:00Z","message":{"role":"user","content":"Run database migration"}}`,
				`{"type":"assistant","uuid":"a1","sessionId":"c3","timestamp":"2026-12-09T01:02:08Z","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"go test ./..."}}]}}`,
			},
			wantFirst:  "Run database migration",
			wantLast:   "Bash",
			wantRole:   "tool",
			wantStatus: SessionStatusToolPending,
		},
		{
			name: "interrupted",
			lines: []string{
				`{"type":"user","uuid":"u1","sessionId":"c4","cwd":"D:/code/ssx/agent_deck","timestamp":"2026-12-09T01:03:00Z","message":{"role":"user","content":"Refactor the entire gateway"}}`,
				`{"type":"assistant","uuid":"a1","sessionId":"c4","timestamp":"2026-12-09T01:03:05Z","message":{"role":"assistant","content":[{"type":"text","text":"Starting refactor..."}]}}`,
				`{"type":"user","uuid":"u2","sessionId":"c4","timestamp":"2026-12-09T01:03:09Z","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
			},
			wantFirst:  "Refactor the entire gateway",
			wantLast:   "[Request interrupted by user]",
			wantRole:   "system",
			wantStatus: SessionStatusInterrupted,
		},
		{
			name: "tool_error",
			lines: []string{
				`{"type":"user","uuid":"u1","sessionId":"c5","cwd":"D:/code/ssx/agent_deck","timestamp":"2026-12-09T01:04:00Z","message":{"role":"user","content":"Compile project"}}`,
				`{"type":"assistant","uuid":"a1","sessionId":"c5","timestamp":"2026-12-09T01:04:05Z","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"go build"}}]}}`,
				`{"type":"user","uuid":"u2","sessionId":"c5","timestamp":"2026-12-09T01:04:07Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","is_error":true,"content":"undefined: missingSymbol"}]}}`,
			},
			wantFirst:  "Compile project",
			wantLast:   "undefined: missingSymbol",
			wantRole:   "tool",
			wantStatus: SessionStatusError,
		},
		{
			name: "max_tokens",
			lines: []string{
				`{"type":"user","uuid":"u1","sessionId":"c6","cwd":"D:/code/ssx/agent_deck","timestamp":"2026-12-09T01:05:00Z","message":{"role":"user","content":"Write full specification"}}`,
				`{"type":"assistant","uuid":"a1","sessionId":"c6","timestamp":"2026-12-09T01:05:25Z","message":{"role":"assistant","stop_reason":"max_tokens","content":[{"type":"text","text":"Section 14.3 continues with..."}]}}`,
			},
			wantFirst:  "Write full specification",
			wantLast:   "Section 14.3 continues with...",
			wantRole:   "assistant",
			wantStatus: SessionStatusMaxTokens,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tmp, tc.name+".jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o644); err != nil {
				t.Fatalf("write %s: %v", tc.name, err)
			}
			meta, ok := parseClaudeMeta(env, path)
			if !ok {
				t.Fatalf("parseClaudeMeta(%s) returned false", tc.name)
			}
			if meta.MetaVersion != CurrentSessionMetaVersion {
				t.Errorf("MetaVersion = %d, want %d", meta.MetaVersion, CurrentSessionMetaVersion)
			}
			if meta.FirstMessage != tc.wantFirst {
				t.Errorf("meta FirstMessage = %q, want %q", meta.FirstMessage, tc.wantFirst)
			}
			if !strings.Contains(meta.LastMessage, tc.wantLast) {
				t.Errorf("meta LastMessage = %q, want substring %q", meta.LastMessage, tc.wantLast)
			}
			if meta.LastMessageRole != tc.wantRole {
				t.Errorf("meta LastMessageRole = %q, want %q", meta.LastMessageRole, tc.wantRole)
			}
			if meta.EndStatus != tc.wantStatus {
				t.Errorf("meta EndStatus = %q, want %q", meta.EndStatus, tc.wantStatus)
			}

			// Full load detail should agree on FirstMessage and EndStatus.
			det, err := LoadDetail(meta)
			if err != nil {
				t.Fatalf("LoadDetail(%s): %v", tc.name, err)
			}
			if det.Meta.FirstMessage != tc.wantFirst {
				t.Errorf("detail FirstMessage = %q, want %q", det.Meta.FirstMessage, tc.wantFirst)
			}
			if det.Meta.EndStatus != tc.wantStatus {
				t.Errorf("detail EndStatus = %q, want %q", det.Meta.EndStatus, tc.wantStatus)
			}
		})
	}
}

func TestCodexPreviewAndEndStatuses(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := testWinEnv(tmp)

	cases := []struct {
		name       string
		lines      []string
		wantFirst  string
		wantLast   string
		wantRole   string
		wantStatus string
	}{
		{
			name: "task_complete",
			lines: []string{
				`{"timestamp":"2026-12-09T02:00:00Z","type":"session_meta","payload":{"id":"cx1","cwd":"D:/code/ssx/agent_deck"}}`,
				`{"timestamp":"2026-12-09T02:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"Inspect storage migration"}}`,
				`{"timestamp":"2026-12-09T02:00:15Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":"Migration v5 verified successfully."}}`,
			},
			wantFirst:  "Inspect storage migration",
			wantLast:   "Migration v5 verified successfully.",
			wantRole:   "assistant",
			wantStatus: SessionStatusCompleted,
		},
		{
			name: "turn_aborted",
			lines: []string{
				`{"timestamp":"2026-12-09T02:01:00Z","type":"session_meta","payload":{"id":"cx2","cwd":"D:/code/ssx/agent_deck"}}`,
				`{"timestamp":"2026-12-09T02:01:01Z","type":"event_msg","payload":{"type":"user_message","message":"Run slow benchmark"}}`,
				`{"timestamp":"2026-12-09T02:01:10Z","type":"event_msg","payload":{"type":"turn_aborted","reason":"user_cancelled"}}`,
			},
			wantFirst:  "Run slow benchmark",
			wantLast:   "user_cancelled",
			wantRole:   "system",
			wantStatus: SessionStatusInterrupted,
		},
		{
			name: "tool_pending",
			lines: []string{
				`{"timestamp":"2026-12-09T02:02:00Z","type":"session_meta","payload":{"id":"cx3","cwd":"D:/code/ssx/agent_deck"}}`,
				`{"timestamp":"2026-12-09T02:02:01Z","type":"event_msg","payload":{"type":"user_message","message":"Check git status"}}`,
				`{"timestamp":"2026-12-09T02:02:04Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"call_1","arguments":"{\"cmd\":\"git status\"}"}}`,
			},
			wantFirst:  "Check git status",
			wantLast:   "exec_command",
			wantRole:   "tool",
			wantStatus: SessionStatusToolPending,
		},
		{
			name: "tool_error",
			lines: []string{
				`{"timestamp":"2026-12-09T02:03:00Z","type":"session_meta","payload":{"id":"cx4","cwd":"D:/code/ssx/agent_deck"}}`,
				`{"timestamp":"2026-12-09T02:03:01Z","type":"event_msg","payload":{"type":"user_message","message":"Build release"}}`,
				`{"timestamp":"2026-12-09T02:03:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_2","output":"Process exited with code 1\nFAIL app/internal/modules/sessions"}}`,
			},
			wantFirst:  "Build release",
			wantLast:   "Process exited with code 1",
			wantRole:   "tool",
			wantStatus: SessionStatusError,
		},
		{
			name: "waiting_reply",
			lines: []string{
				`{"timestamp":"2026-12-09T02:04:00Z","type":"session_meta","payload":{"id":"cx5","cwd":"D:/code/ssx/agent_deck"}}`,
				`{"timestamp":"2026-12-09T02:04:01Z","type":"event_msg","payload":{"type":"user_message","message":"Waiting for Codex reply"}}`,
			},
			wantFirst:  "Waiting for Codex reply",
			wantLast:   "Waiting for Codex reply",
			wantRole:   "user",
			wantStatus: SessionStatusWaitingReply,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tmp, "rollout-"+tc.name+".jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o644); err != nil {
				t.Fatalf("write %s: %v", tc.name, err)
			}
			meta, ok := parseCodexMeta(env, path, nil)
			if !ok {
				t.Fatalf("parseCodexMeta(%s) returned false", tc.name)
			}
			if meta.FirstMessage != tc.wantFirst {
				t.Errorf("FirstMessage = %q, want %q", meta.FirstMessage, tc.wantFirst)
			}
			if !strings.Contains(meta.LastMessage, tc.wantLast) {
				t.Errorf("LastMessage = %q, want substring %q", meta.LastMessage, tc.wantLast)
			}
			if meta.LastMessageRole != tc.wantRole {
				t.Errorf("LastMessageRole = %q, want %q", meta.LastMessageRole, tc.wantRole)
			}
			if meta.EndStatus != tc.wantStatus {
				t.Errorf("EndStatus = %q, want %q", meta.EndStatus, tc.wantStatus)
			}
		})
	}
}

func TestMultiAgentPreviewExtraction(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := testWinEnv(tmp)

	// 1. Gemini JSON
	geminiPath := filepath.Join(tmp, "gemini_session.json")
	geminiJSON := `{
		"sessionId": "gem-1",
		"startTime": "2026-12-09T02:10:00Z",
		"lastUpdated": "2026-12-09T02:11:00Z",
		"messages": [
			{"id":"m1","type":"user","timestamp":"2026-12-09T02:10:00Z","content":"Summarize API changes"},
			{"id":"m2","type":"gemini","timestamp":"2026-12-09T02:11:00Z","model":"gemini-2.5-pro","content":"Added 3 endpoints and updated docs."}
		]
	}`
	if err := os.WriteFile(geminiPath, []byte(geminiJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	gm, ok := parseGeminiMeta(env, geminiPath, `D:\proj\api`)
	if !ok || gm.FirstMessage != "Summarize API changes" || gm.LastMessage != "Added 3 endpoints and updated docs." || gm.LastMessageRole != "assistant" || gm.EndStatus != SessionStatusCompleted {
		t.Fatalf("unexpected gemini meta: ok=%v first=%q last=%q role=%q status=%q", ok, gm.FirstMessage, gm.LastMessage, gm.LastMessageRole, gm.EndStatus)
	}

	// 2. Antigravity JSONL (real transcript_full.jsonl schema)
	agPath := filepath.Join(tmp, "ag_steps.jsonl")
	agJSONL := strings.Join([]string{
		`{"type":"USER_INPUT","timestamp":"2026-12-09T02:20:00Z","content":"Audit layout spacing"}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","timestamp":"2026-12-09T02:20:40Z","model":"gemini-2.5-pro","content":"Aligned card vertical rhythm to 6px."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(agPath, []byte(agJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(agPath)
	agm, ok := parseAntigravityMetaFast(env, "ag-1", agPath, agPath, true, fi.Size(), fi.ModTime().UnixMilli())
	if !ok || agm.FirstMessage != "Audit layout spacing" || agm.LastMessage != "Aligned card vertical rhythm to 6px." || agm.LastMessageRole != "assistant" || agm.EndStatus != SessionStatusCompleted {
		t.Fatalf("unexpected antigravity meta: ok=%v first=%q last=%q role=%q status=%q", ok, agm.FirstMessage, agm.LastMessage, agm.LastMessageRole, agm.EndStatus)
	}

	agErrPath := filepath.Join(tmp, "ag_err.jsonl")
	agErrJSONL := strings.Join([]string{
		`{"type":"USER_INPUT","timestamp":"2026-12-09T02:21:00Z","content":"Deploy release"}`,
		`{"type":"ERROR_MESSAGE","timestamp":"2026-12-09T02:21:10Z","error":"upstream 503 unavailable"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(agErrPath, []byte(agErrJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	fiErr, _ := os.Stat(agErrPath)
	agErr, ok := parseAntigravityMetaFast(env, "ag-2", agErrPath, agErrPath, true, fiErr.Size(), fiErr.ModTime().UnixMilli())
	if !ok || agErr.FirstMessage != "Deploy release" || agErr.LastMessage != "upstream 503 unavailable" || agErr.LastMessageRole != "system" || agErr.EndStatus != SessionStatusError {
		t.Fatalf("unexpected antigravity error meta: ok=%v first=%q last=%q role=%q status=%q", ok, agErr.FirstMessage, agErr.LastMessage, agErr.LastMessageRole, agErr.EndStatus)
	}

	// 3. Grok metadata + sibling chat_history.jsonl
	grokDir := filepath.Join(tmp, "grok_sess")
	if err := os.MkdirAll(grokDir, 0o755); err != nil {
		t.Fatal(err)
	}
	grokSummary := filepath.Join(grokDir, "summary.json")
	if err := os.WriteFile(grokSummary, []byte(`{"info":{"id":"gk-1","cwd":"D:/code/grok","model":"grok-4"},"generated_title":"Grok CLI Debug","updated_at":"2026-12-09T02:30:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	grokHist := filepath.Join(grokDir, "chat_history.jsonl")
	if err := os.WriteFile(grokHist, []byte(
		`{"role":"user","content":"Trace SSE chunk leak"}`+"\n"+
			`{"role":"assistant","content":"Fixed scanner buffer release on EOF."}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	gkm, ok := parseGrokMeta(env, grokSummary)
	if !ok || gkm.FirstMessage != "Trace SSE chunk leak" || gkm.LastMessage != "Fixed scanner buffer release on EOF." || gkm.EndStatus != SessionStatusCompleted {
		t.Fatalf("unexpected grok meta: ok=%v first=%q last=%q status=%q", ok, gkm.FirstMessage, gkm.LastMessage, gkm.EndStatus)
	}

	// 4. Kiro JSON
	kiroPath := filepath.Join(tmp, "kiro.json")
	kiroJSON := `{
		"sessionId": "kiro-1",
		"workspaceDirectory": "D:/work/kiro",
		"history": [
			{"role":"user","content":"Generate unit tests"},
			{"role":"assistant","content":"Created 4 table-driven tests."}
		]
	}`
	if err := os.WriteFile(kiroPath, []byte(kiroJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	km, ok := parseKiroJSONMeta(env, kiroPath, false)
	if !ok || km.FirstMessage != "Generate unit tests" || km.LastMessage != "Created 4 table-driven tests." || km.EndStatus != SessionStatusCompleted {
		t.Fatalf("unexpected kiro meta: ok=%v first=%q last=%q status=%q", ok, km.FirstMessage, km.LastMessage, km.EndStatus)
	}
}

func TestLegacyMetaVerOneCacheInvalidationAndBackfillPreservesBodyIndex(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	projDir := filepath.Join(tmp, ".claude", "projects", "demo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(projDir, "sess-backfill.jsonl")
	raw := strings.Join([]string{
		`{"type":"user","uuid":"u1","sessionId":"sess-backfill","cwd":"D:/code/ssx/agent_deck","timestamp":"2026-12-09T02:00:00Z","message":{"role":"user","content":"Investigate cache upgrade"}}`,
		`{"type":"assistant","uuid":"a1","sessionId":"sess-backfill","timestamp":"2026-12-09T02:00:10Z","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"Cache upgraded cleanly without re-indexing body."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(srcPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(srcPath)
	if err != nil {
		t.Fatal(err)
	}

	st, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	// Seed a legacy v4->v5 row with meta_ver=1 and body_indexed_mtime already matching file mtime.
	env := testWinEnv(tmp)
	legacy := SessionMeta{
		Key:          makeSessionKey(env.ID, "claude", "sess-backfill"),
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        env.ID,
		EnvLabel:     env.Label,
		SessionID:    "sess-backfill",
		Title:        "Investigate cache upgrade",
		ProjectDir:   `D:\code\ssx\agent_deck`,
		LastActiveAt: fi.ModTime().UnixMilli(),
		SourcePath:   srcPath,
		SourceSize:   fi.Size(),
		SourceMtime:  fi.ModTime().UnixMilli(),
		Format:       "jsonl",
		MetaVersion:  1,
	}
	if err := st.UpsertSessions([]SessionMeta{legacy}); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE sessions_meta SET meta_ver = 1, body_indexed_mtime = ?, body_index_kind = 'complete' WHERE session_key = ?`,
		fi.ModTime().UnixMilli(), legacy.Key); err != nil {
		t.Fatalf("seed legacy meta_ver=1: %v", err)
	}

	cached, err := st.LoadAllSessions()
	if err != nil || len(cached) != 1 || cached[0].MetaVersion != 1 {
		t.Fatalf("expected 1 legacy cached row with MetaVersion=1, got %+v err=%v", cached, err)
	}

	// ScanAllWithCache must invalidate the meta_ver=1 cache entry once and parse FirstMessage/LastMessage/EndStatus.
	scanned := ScanAllWithCache([]envscan.Environment{env}, cached)
	if len(scanned) != 1 {
		t.Fatalf("ScanAllWithCache len = %d, want 1", len(scanned))
	}
	got := scanned[0]
	if got.MetaVersion != CurrentSessionMetaVersion || got.FirstMessage != "Investigate cache upgrade" || got.EndStatus != SessionStatusCompleted || !strings.Contains(got.LastMessage, "Cache upgraded cleanly") {
		t.Fatalf("expected backfilled v2 meta, got %+v", got)
	}

	// SyncSessionsIncremental persists v2 preview fields while preserving body_indexed_mtime.
	if _, _, err := st.SyncSessionsIncremental(scanned); err != nil {
		t.Fatalf("SyncSessionsIncremental: %v", err)
	}
	var persistedVer int
	var bodyMtime int64
	if err := st.DB().QueryRow(`SELECT meta_ver, body_indexed_mtime FROM sessions_meta WHERE session_key = ?`, got.Key).Scan(&persistedVer, &bodyMtime); err != nil {
		t.Fatalf("query synced row: %v", err)
	}
	if persistedVer != CurrentSessionMetaVersion || bodyMtime != fi.ModTime().UnixMilli() {
		t.Fatalf("after sync: meta_ver=%d body_indexed_mtime=%d, want ver=%d mtime=%d", persistedVer, bodyMtime, CurrentSessionMetaVersion, fi.ModTime().UnixMilli())
	}

	// Subsequent scan hits cache cleanly (returns identical cached v2 item).
	reloaded, err := st.LoadAllSessions()
	if err != nil || len(reloaded) != 1 {
		t.Fatalf("LoadAllSessions: %+v err=%v", reloaded, err)
	}
	cache := newScanCache(reloaded)
	if hitMeta, ok := cache.hit(env, srcPath, fi.Size(), fi.ModTime().UnixMilli()); !ok || hitMeta.MetaVersion != CurrentSessionMetaVersion {
		t.Fatalf("expected v2 cache hit on second scan, ok=%v meta=%+v", ok, hitMeta)
	}

	// UpdateSessionPreviewMeta updates persisted fields cleanly.
	updated := reloaded[0]
	updated.LastMessage = "Backfilled from detail open"
	updated.EndStatus = SessionStatusInterrupted
	if err := st.UpdateSessionPreviewMeta(updated); err != nil {
		t.Fatalf("UpdateSessionPreviewMeta: %v", err)
	}
	afterUpd, err := st.LoadAllSessions()
	if err != nil || len(afterUpd) != 1 || afterUpd[0].LastMessage != "Backfilled from detail open" || afterUpd[0].EndStatus != SessionStatusInterrupted {
		t.Fatalf("after UpdateSessionPreviewMeta got %+v err=%v", afterUpd, err)
	}
}

func TestExportMarkdownInBusinessTimeZone(t *testing.T) {
	t.Parallel()
	utcSample := time.Date(2026, 12, 9, 2, 25, 9, 0, time.UTC)
	detail := SessionDetail{
		Meta: SessionMeta{
			Key:          "windows:claude:exp-1",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    "exp-1",
			Title:        "Timezone Export",
			ProjectDir:   `D:\code\ssx\agent_deck`,
			Model:        "claude-sonnet-4-5",
			CreatedAt:    utcSample.UnixMilli(),
			LastActiveAt: utcSample.Add(2 * time.Minute).UnixMilli(),
		},
		Messages: []SessionMessage{
			{
				ID:        "m1",
				Role:      "user",
				Timestamp: utcSample.UnixMilli(),
				Blocks:    []SessionBlock{{Type: BlockText, Text: "Hello Beijing time"}},
			},
		},
	}

	bjLoc := time.FixedZone("CST", 8*3600)
	mdBJ := ExportMarkdownInLocation(detail, bjLoc, "UTC+8")
	if !strings.Contains(mdBJ, "2026-12-09 10:25:09 (UTC+8)") || !strings.Contains(mdBJ, "2026-12-09 10:27:09 (UTC+8)") {
		t.Fatalf("Beijing export missing formatted timestamps:\n%s", mdBJ)
	}

	mdUTC := ExportMarkdownInLocation(detail, time.UTC, "UTC")
	if !strings.Contains(mdUTC, "2026-12-09 02:25:09 (UTC)") || !strings.Contains(mdUTC, "2026-12-09 02:27:09 (UTC)") {
		t.Fatalf("UTC export missing formatted timestamps:\n%s", mdUTC)
	}

	// DST test: America/New_York summer timestamp must render (EDT), winter timestamp (EST),
	// even if caller supplies a stale winter "EST" hint or "local".
	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation(America/New_York): %v", err)
	}
	summerUTC := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)  // 2026-07-01 08:00:00 EDT
	winterUTC := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC) // 2026-01-15 07:00:00 EST
	dstDetail := SessionDetail{
		Meta: SessionMeta{
			Key:          "windows:claude:dst-1",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows 11",
			SessionID:    "dst-1",
			Title:        "DST Session",
			CreatedAt:    winterUTC.UnixMilli(),
			LastActiveAt: summerUTC.UnixMilli(),
		},
		Messages: []SessionMessage{
			{ID: "w1", Role: "user", Timestamp: winterUTC.UnixMilli(), Blocks: []SessionBlock{{Type: BlockText, Text: "Winter"}}},
			{ID: "s1", Role: "assistant", Timestamp: summerUTC.UnixMilli(), Blocks: []SessionBlock{{Type: BlockText, Text: "Summer"}}},
		},
	}
	for _, hint := range []string{"local", "", "EST"} {
		mdNY := ExportMarkdownInLocation(dstDetail, nyLoc, hint)
		if !strings.Contains(mdNY, "2026-07-01 08:00:00 (EDT)") {
			t.Fatalf("hint=%q: expected summer timestamp with (EDT), got:\n%s", hint, mdNY)
		}
		if !strings.Contains(mdNY, "2026-01-15 07:00:00 (EST)") {
			t.Fatalf("hint=%q: expected winter timestamp with (EST), got:\n%s", hint, mdNY)
		}
	}
}

func TestExplicitInterruptStatusCompactionAndGeminiToolError(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := testWinEnv(tmp)

	// 1. Pi stopReason=aborted must remain interrupted after LoadDetail.
	piPath := filepath.Join(tmp, "pi_aborted.jsonl")
	piRaw := strings.Join([]string{
		`{"type":"session","id":"pi-1","cwd":"D:/work/pi","timestamp":"2026-12-09T01:00:00Z"}`,
		`{"type":"message","id":"m1","timestamp":"2026-12-09T01:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Refactor parser"}]}}`,
		`{"type":"message","id":"m2","timestamp":"2026-12-09T01:00:05Z","message":{"role":"assistant","model":"claude-sonnet","stopReason":"aborted","content":[{"type":"text","text":"Partial answer before cancel"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(piPath, []byte(piRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	piMeta, ok := parsePiStyleMeta(env, "pi", "Pi", piPath, nil)
	if !ok || piMeta.EndStatus != SessionStatusInterrupted {
		t.Fatalf("Pi scan expected interrupted, ok=%v status=%q", ok, piMeta.EndStatus)
	}
	piDet, err := LoadDetail(piMeta)
	if err != nil {
		t.Fatalf("LoadDetail(pi): %v", err)
	}
	if piDet.Meta.EndStatus != SessionStatusInterrupted {
		t.Fatalf("Pi detail downgraded status to %q, want interrupted", piDet.Meta.EndStatus)
	}

	// 2. Antigravity PLANNER_RESPONSE status=CANCELLED must remain interrupted after LoadDetail.
	agPath := filepath.Join(tmp, "ag_cancelled.jsonl")
	agRaw := strings.Join([]string{
		`{"type":"USER_INPUT","timestamp":"2026-12-09T01:00:00Z","content":"Run full refactor"}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"CANCELLED","timestamp":"2026-12-09T01:00:04Z","content":"Starting refactor..."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(agPath, []byte(agRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(agPath)
	agMeta, ok := parseAntigravityMetaFast(env, "ag-cancel", agPath, agPath, true, fi.Size(), fi.ModTime().UnixMilli())
	if !ok || agMeta.EndStatus != SessionStatusInterrupted {
		t.Fatalf("Antigravity scan expected interrupted, ok=%v status=%q", ok, agMeta.EndStatus)
	}
	agDet, err := LoadDetail(agMeta)
	if err != nil {
		t.Fatalf("LoadDetail(antigravity): %v", err)
	}
	if agDet.Meta.EndStatus != SessionStatusInterrupted {
		t.Fatalf("Antigravity detail downgraded status to %q, want interrupted", agDet.Meta.EndStatus)
	}

	// 3. Codex compacted summary prose after completed answer must NOT become error or replace LastMessage.
	cxPath := filepath.Join(tmp, "rollout-compacted.jsonl")
	cxRaw := strings.Join([]string{
		`{"timestamp":"2026-12-09T01:00:00Z","type":"session_meta","payload":{"id":"cx-comp","cwd":"D:/project"}}`,
		`{"timestamp":"2026-12-09T01:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"Implement fix"}}`,
		`{"timestamp":"2026-12-09T01:00:05Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"All fixes are applied and verified."}]}}`,
		`{"timestamp":"2026-12-09T01:00:06Z","type":"compacted","payload":{"message":"The user requested work in D:/project. Work completed; preserve these decisions."}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(cxPath, []byte(cxRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	cxMeta, ok := parseCodexMeta(env, cxPath, nil)
	if !ok || cxMeta.EndStatus != SessionStatusCompleted {
		t.Fatalf("Codex scan expected completed, ok=%v status=%q", ok, cxMeta.EndStatus)
	}
	cxDet, err := LoadDetail(cxMeta)
	if err != nil {
		t.Fatalf("LoadDetail(codex compacted): %v", err)
	}
	if cxDet.Meta.EndStatus != SessionStatusCompleted || !strings.Contains(cxDet.Meta.LastMessage, "All fixes are applied") {
		t.Fatalf("Codex compaction corrupted preview: status=%q last=%q", cxDet.Meta.EndStatus, cxDet.Meta.LastMessage)
	}

	// 4. Gemini message with non-empty text AND failed tool call reports error in both scan and detail.
	gemPath := filepath.Join(tmp, "gemini_tool_err.json")
	gemJSON := `{
		"sessionId": "gem-err",
		"startTime": "2026-12-09T01:00:00Z",
		"lastUpdated": "2026-12-09T01:00:08Z",
		"messages": [
			{"id":"m1","type":"user","timestamp":"2026-12-09T01:00:00Z","content":"Build the app"},
			{"id":"m2","type":"gemini","timestamp":"2026-12-09T01:00:08Z","content":"Running the build","toolCalls":[{"id":"tc1","name":"run_shell_command","status":"error","result":"exit status 1"}]}
		]
	}`
	if err := os.WriteFile(gemPath, []byte(gemJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	gemMeta, ok := parseGeminiMeta(env, gemPath, `D:\project`)
	if !ok || gemMeta.EndStatus != SessionStatusError {
		t.Fatalf("Gemini scan expected error, ok=%v status=%q", ok, gemMeta.EndStatus)
	}
	gemDet, err := LoadDetail(gemMeta)
	if err != nil {
		t.Fatalf("LoadDetail(gemini): %v", err)
	}
	if gemDet.Meta.EndStatus != SessionStatusError {
		t.Fatalf("Gemini detail expected error, got %q", gemDet.Meta.EndStatus)
	}
}

func TestGrokHistoryAppendInvalidatesScanCache(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := testWinEnv(tmp)
	sessDir := filepath.Join(tmp, ".grok", "sessions", "g1")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	summaryPath := filepath.Join(sessDir, "summary.json")
	chatPath := filepath.Join(sessDir, "chat_history.jsonl")
	if err := os.WriteFile(summaryPath, []byte(`{"info":{"id":"g1"},"generated_title":"Build"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chatPath, []byte(`{"role":"user","content":"Build it"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	first := scanGrokCached(env, nil)
	if len(first) != 1 || first[0].EndStatus != SessionStatusWaitingReply || first[0].LastMessage != "Build it" {
		t.Fatalf("initial Grok scan unexpected: %+v", first)
	}

	// Append assistant reply to chat_history.jsonl WITHOUT touching summary.json.
	f, err := os.OpenFile(chatPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"role":"assistant","content":"Build succeeded cleanly."}` + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	second := scanGrokCached(env, newScanCache(first))
	if len(second) != 1 || second[0].EndStatus != SessionStatusCompleted || second[0].LastMessage != "Build succeeded cleanly." {
		t.Fatalf("Grok cache did not invalidate on chat_history.jsonl append: %+v", second)
	}
}

func TestSQLiteSourcesProvideScanTimePreviews(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := testWinEnv(tmp)

	// 1. OpenCode SQLite V2
	ocDir := filepath.Join(tmp, ".local", "share", "opencode")
	if err := os.MkdirAll(ocDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ocDBPath := filepath.Join(ocDir, "opencode.db")
	ocDB, err := sql.Open("sqlite3", ocDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ocDB.Exec(`
		CREATE TABLE session_v2 (id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_created INTEGER, time_updated INTEGER);
		CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, time_updated INTEGER, data TEXT);
		CREATE TABLE session_part (id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, type TEXT, ordinal INTEGER, data TEXT);
		INSERT INTO session_v2 VALUES ('oc-1', 'OpenCode V2 Session', 'D:/repo/oc', 1700000000000, 1700000010000);
		INSERT INTO session_message VALUES ('u1', 'oc-1', 'user', 1, 1700000000000, 1700000000000, '{"text":"First question"}');
		INSERT INTO session_message VALUES ('a1', 'oc-1', 'assistant', 2, 1700000005000, 1700000010000, '{"finish":"stop"}');
		INSERT INTO session_part VALUES ('p1', 'oc-1', 'a1', 'text', 1, '{"text":"Final answer"}');
	`); err != nil {
		ocDB.Close()
		t.Fatal(err)
	}
	_ = ocDB.Close()

	ocRes := scanOpenCodeSQLite(env, ocDBPath, nil)
	if len(ocRes) != 1 || ocRes[0].FirstMessage != "First question" || ocRes[0].LastMessage != "Final answer" || ocRes[0].EndStatus != SessionStatusCompleted {
		t.Fatalf("OpenCode V2 scan preview mismatch: %+v", ocRes)
	}

	// 2. Cursor store.db
	curDir := filepath.Join(tmp, "cursor_chat_1")
	if err := os.MkdirAll(curDir, 0o755); err != nil {
		t.Fatal(err)
	}
	curDBPath := filepath.Join(curDir, "store.db")
	curDB, err := sql.Open("sqlite3", curDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := curDB.Exec(`
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT);
		CREATE TABLE blobs (id TEXT PRIMARY KEY, data BLOB);
		INSERT INTO meta VALUES ('0', '{"agentId":"cur-1","name":"Cursor Store Chat","createdAt":1700000000000}');
		INSERT INTO blobs VALUES ('b1', '{"role":"user","content":"Fix cursor preview"}');
		INSERT INTO blobs VALUES ('b2', '{"role":"assistant","content":"Cursor store.db preview works."}');
	`); err != nil {
		curDB.Close()
		t.Fatal(err)
	}
	_ = curDB.Close()

	curMeta, ok := parseCursorStoreDBMeta(env, curDBPath)
	if !ok || curMeta.FirstMessage != "Fix cursor preview" || curMeta.LastMessage != "Cursor store.db preview works." || curMeta.EndStatus != SessionStatusCompleted {
		t.Fatalf("Cursor store.db scan preview mismatch: ok=%v meta=%+v", ok, curMeta)
	}

	// 3. Hermes SQLite state.db
	hermesDir := filepath.Join(tmp, ".hermes")
	if err := os.MkdirAll(hermesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hermesDBPath := filepath.Join(hermesDir, "state.db")
	hDB, err := sql.Open("sqlite3", hermesDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hDB.Exec(`
		CREATE TABLE sessions (id TEXT PRIMARY KEY, title TEXT, model TEXT, created_at INTEGER, updated_at INTEGER);
		CREATE TABLE messages (session_id TEXT, role TEXT, content TEXT, created_at INTEGER);
		INSERT INTO sessions VALUES ('hm-1', 'Hermes Chat', 'gpt-5', 1700000000000, 1700000009000);
		INSERT INTO messages VALUES ('hm-1', 'user', 'Check hermes SQLite', 1700000000000);
		INSERT INTO messages VALUES ('hm-1', 'assistant', 'Hermes preview ready.', 1700000009000);
	`); err != nil {
		hDB.Close()
		t.Fatal(err)
	}
	_ = hDB.Close()

	hmRes := scanHermes(env, nil)
	if len(hmRes) != 1 || hmRes[0].FirstMessage != "Check hermes SQLite" || hmRes[0].LastMessage != "Hermes preview ready." || hmRes[0].EndStatus != SessionStatusCompleted {
		t.Fatalf("Hermes SQLite scan preview mismatch: %+v", hmRes)
	}
}

func TestUpdateSessionPreviewMetaPropagatesMirrorFailureAndDetectsDrift(t *testing.T) {
	t.Parallel()
	s, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	m := SessionMeta{
		Key:          "windows:claude:bf-mirror",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "windows",
		EnvLabel:     "Windows 11",
		SessionID:    "bf-mirror",
		Title:        "Mirror Check",
		FirstMessage: "hello",
		LastMessage:  "before",
		EndStatus:    SessionStatusWaitingReply,
		MetaVersion:  CurrentSessionMetaVersion,
		SourcePath:   `D:\bf.jsonl`,
		SourceSize:   100,
		SourceMtime:  1000,
		Format:       "jsonl",
	}
	if err := s.UpsertSessions([]SessionMeta{m}); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}

	mirror := s.hub.Search.SessionsMirrorDB()
	if _, err := mirror.Exec(`CREATE TRIGGER deny_preview_mirror BEFORE INSERT ON sessions_meta BEGIN SELECT RAISE(FAIL, 'injected mirror write error'); END`); err != nil {
		t.Fatal(err)
	}

	upd := m
	upd.LastMessage = "after"
	upd.EndStatus = SessionStatusCompleted
	if err := s.UpdateSessionPreviewMeta(upd); err == nil {
		t.Fatal("expected UpdateSessionPreviewMeta to return mirror failure error")
	}

	// Mirror must refuse stale reads while unavailable.
	reader := &storage.Hub{Search: s.hub.Search}
	if rerr := reader.ReadSessions(func(storage.SQLReader) error {
		t.Error("stale mirror read should not run")
		return nil
	}); !errors.Is(rerr, storage.ErrSessionsMirrorUnavailable) {
		t.Fatalf("expected ErrSessionsMirrorUnavailable, got %v", rerr)
	}

	// Startup signature check must also detect preview drift between CoreDB ("after") and stale mirror ("before").
	if s.sessionMirrorMatchesCoreLocked(s.DB()) {
		t.Fatal("expected sessionMirrorMatchesCoreLocked to return false when preview text diverges")
	}

	// Dropping trigger and rebuilding/retrying recovers mirror cleanly.
	if _, err := mirror.Exec(`DROP TRIGGER deny_preview_mirror`); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSessionPreviewMeta(upd); err != nil {
		t.Fatalf("retry UpdateSessionPreviewMeta failed: %v", err)
	}
	if !s.sessionMirrorMatchesCoreLocked(s.DB()) {
		t.Fatal("expected sessionMirrorMatchesCoreLocked to match after recovery")
	}
}
