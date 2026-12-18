package sessions

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
	"github.com/klauspost/compress/zstd"
	_ "github.com/mattn/go-sqlite3"
)

func makeEcosystemTestEnv(t *testing.T) envscan.Environment {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	appData := filepath.Join(root, "appdata", "Roaming")
	localAppData := filepath.Join(root, "appdata", "Local")
	xdgData := filepath.Join(home, ".local", "share")
	for _, dir := range []string{home, appData, localAppData, xdgData} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	return envscan.Environment{
		ID:              "win-eco",
		Kind:            envscan.KindWindows,
		Label:           "Windows",
		HomeDir:         home,
		AppDataDir:      appData,
		LocalAppDataDir: localAppData,
		XDGDataDir:      xdgData,
		IsPrimary:       true,
		Available:       true,
	}
}

func mustEncodeZstdFrame(t *testing.T, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	defer enc.Close()
	return enc.EncodeAll(data, nil)
}

func mustExecSQLite(t *testing.T, dbPath string, stmts ...string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(dbPath), err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open %s: %v", dbPath, err)
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	return db
}

func TestKimiNewWireAndLegacyParsers(t *testing.T) {
	t.Parallel()
	env := makeEcosystemTestEnv(t)

	// 1. 新版 ~/.kimi-code/sessions/<workDirKey>/<sessionId>/agents/main/wire.jsonl
	newDir := env.JoinHome(".kimi-code", "sessions", "work_demo", "kimi-new-001")
	mustWriteFile(t, filepath.Join(newDir, "state.json"), `{"title":"Kimi Wire Session","cwd":"D:/repo/kimi","createdAt":1740000000000,"updatedAt":1740000060000}`)
	newWireLines := []string{
		`{"type":"turn.prompt","timestamp":1740000001000,"input":[{"type":"text","text":"Fix race condition in worker"}]}`,
		`{"type":"context.append_message","timestamp":1740000001100,"message":{"role":"user","content":[{"type":"text","text":"Fix race condition in worker"}]}}`,
		`{"type":"context.append_message","timestamp":1740000002000,"message":{"role":"assistant","model":"kimi-k2","content":[{"type":"think","think":"Inspect mutex locking path"},{"type":"text","text":"Let me inspect worker.go."}],"toolCalls":[{"id":"kc1","name":"read_file","arguments":"{\"path\":\"worker.go\"}"}],"usage":{"inputTokens":420,"outputTokens":115}}}`,
		`{"type":"context.append_message","timestamp":1740000003000,"message":{"role":"tool","toolCallId":"kc1","isError":true,"content":"permission denied"}}`,
		`{"type":"turn.ended","timestamp":1740000004000,"reason":"cancelled"}`,
	}
	newWirePath := filepath.Join(newDir, "agents", "main", "wire.jsonl")
	mustWriteFile(t, newWirePath, strings.Join(newWireLines, "\n")+"\n")

	// 2. 旧版 ~/.kimi/sessions/<hash>/<sessionId>/context.jsonl
	legacyCtxDir := env.JoinHome(".kimi", "sessions", "hash_a", "kimi-legacy-ctx")
	legacyCtxLines := []string{
		`{"role":"_checkpoint","id":0}`,
		`{"role":"user","content":"Explain Go channels"}`,
		`{"role":"assistant","content":[{"type":"think","think":"Draft concise answer"},{"type":"text","text":"Channels synchronize goroutines."}]}`,
	}
	legacyCtxPath := filepath.Join(legacyCtxDir, "context.jsonl")
	mustWriteFile(t, legacyCtxPath, strings.Join(legacyCtxLines, "\n")+"\n")

	// 3. 旧版 ~/.kimi/sessions/<hash>/<sessionId>/wire.jsonl
	legacyWireDir := env.JoinHome(".kimi", "sessions", "hash_b", "kimi-legacy-wire")
	legacyWireLines := []string{
		`{"timestamp":1740001000.5,"message":{"type":"TurnBegin","payload":{"user_input":[{"type":"text","text":"Check build status"}]}}}`,
		`{"timestamp":1740001001.1,"message":{"type":"ContentPart","payload":{"type":"think","think":"Running "}}}`,
		`{"timestamp":1740001001.2,"message":{"type":"ContentPart","payload":{"type":"think","think":"check"}}}`,
		`{"timestamp":1740001001.3,"message":{"type":"ContentPart","payload":{"type":"text","text":"Build "}}}`,
		`{"timestamp":1740001001.4,"message":{"type":"ContentPart","payload":{"type":"text","text":"succeeded."}}}`,
		`{"timestamp":1740001002.0,"message":{"type":"TurnEnd","payload":{}}}`,
	}
	legacyWirePath := filepath.Join(legacyWireDir, "wire.jsonl")
	mustWriteFile(t, legacyWirePath, strings.Join(legacyWireLines, "\n")+"\n")

	metas := scanKimi(env, nil)
	if len(metas) != 3 {
		t.Fatalf("expected 3 kimi sessions, got %d: %+v", len(metas), metas)
	}
	byID := make(map[string]SessionMeta, len(metas))
	for _, m := range metas {
		byID[m.SessionID] = m
	}

	// 验证新版 wire.jsonl
	newMeta := byID["kimi-new-001"]
	if newMeta.EndStatus != SessionStatusInterrupted {
		t.Fatalf("expected interrupted from turn.ended cancelled, got %q", newMeta.EndStatus)
	}
	if newMeta.FirstMessage != "Fix race condition in worker" {
		t.Fatalf("unexpected FirstMessage: %q", newMeta.FirstMessage)
	}
	detNew, err := LoadDetail(newMeta)
	if err != nil {
		t.Fatalf("LoadDetail new kimi: %v", err)
	}
	// 确认 turn.prompt 与 context.append_message 没有重复生成 user 消息
	userCount := 0
	hasThink, hasToolCall, hasToolErr := false, false, false
	for _, msg := range detNew.Messages {
		if msg.Role == "user" {
			userCount++
		}
		for _, blk := range msg.Blocks {
			if blk.Type == BlockThinking && strings.Contains(blk.Text, "Inspect mutex") {
				hasThink = true
			}
			if blk.Type == BlockToolCall && blk.ToolName == "read_file" && blk.CallID == "kc1" {
				hasToolCall = true
			}
			if blk.Type == BlockToolResult && blk.CallID == "kc1" && blk.Status == "error" {
				hasToolErr = true
			}
		}
	}
	if userCount != 1 || !hasThink || !hasToolCall || !hasToolErr {
		t.Fatalf("unexpected new kimi detail: userCount=%d think=%v call=%v err=%v msgs=%+v", userCount, hasThink, hasToolCall, hasToolErr, detNew.Messages)
	}
	if detNew.Meta.TotalInputTokens != 420 || detNew.Meta.TotalOutputTokens != 115 {
		t.Fatalf("unexpected kimi token totals: in=%d out=%d", detNew.Meta.TotalInputTokens, detNew.Meta.TotalOutputTokens)
	}
	if detNew.Meta.EndStatus != SessionStatusInterrupted {
		t.Fatalf("expected interrupted end status on detail, got %q", detNew.Meta.EndStatus)
	}

	// 验证旧版 context.jsonl
	ctxMeta := byID["kimi-legacy-ctx"]
	detCtx, err := LoadDetail(ctxMeta)
	if err != nil {
		t.Fatalf("LoadDetail legacy context.jsonl: %v", err)
	}
	if len(detCtx.Messages) != 2 || detCtx.Messages[0].Role != "user" || detCtx.Messages[1].Blocks[0].Type != BlockThinking {
		t.Fatalf("unexpected legacy context.jsonl messages: %+v", detCtx.Messages)
	}

	// 验证旧版 wire.jsonl 流式块合并
	wireMeta := byID["kimi-legacy-wire"]
	detWire, err := LoadDetail(wireMeta)
	if err != nil {
		t.Fatalf("LoadDetail legacy wire.jsonl: %v", err)
	}
	if len(detWire.Messages) != 2 {
		t.Fatalf("expected 2 messages from legacy wire.jsonl, got %d: %+v", len(detWire.Messages), detWire.Messages)
	}
	if len(detWire.Messages[1].Blocks) != 2 || detWire.Messages[1].Blocks[0].Text != "Running check" || detWire.Messages[1].Blocks[1].Text != "Build succeeded." {
		t.Fatalf("expected coalesced think+text blocks, got %+v", detWire.Messages[1].Blocks)
	}

	// 删除安全路径校验
	if !isAllowedSessionDeletePath("kimi", newWirePath) || !isAllowedSessionDeletePath("kimi", legacyCtxPath) || !isAllowedSessionDeletePath("kimi", legacyWirePath) {
		t.Fatalf("expected kimi wire.jsonl and context.jsonl delete paths allowed")
	}
}

func TestGooseScanLoadAndFullBody(t *testing.T) {
	t.Parallel()
	env := makeEcosystemTestEnv(t)
	dbPath := env.JoinAppData("Block", "goose", "data", "sessions", "sessions.db")

	db := mustExecSQLite(t, dbPath,
		`CREATE TABLE sessions (
			id TEXT PRIMARY KEY, name TEXT, description TEXT, session_type TEXT, working_dir TEXT,
			created_at TEXT, updated_at TEXT, input_tokens INTEGER, output_tokens INTEGER,
			accumulated_input_tokens INTEGER, accumulated_output_tokens INTEGER,
			provider_name TEXT, model_config_json TEXT, archived_at TEXT
		)`,
		`CREATE TABLE messages (
			id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, content_json TEXT, created_timestamp INTEGER, timestamp TEXT
		)`,
		`INSERT INTO sessions VALUES('g-main','Refactor API','Cleanup endpoints','user','D:/repo/api','2026-05-01T10:00:00Z','2026-05-01T10:05:00Z',100,50,800,320,'anthropic','{"model_name":"claude-sonnet-4-6"}',NULL)`,
		`INSERT INTO sessions VALUES('g-hidden','Hidden','skip','hidden','D:/repo/api','2026-05-01T10:00:00Z','2026-05-01T10:05:00Z',0,0,0,0,'','',NULL)`,
		`INSERT INTO sessions VALUES('g-sub','SubAgent','skip','sub_agent','D:/repo/api','2026-05-01T10:00:00Z','2026-05-01T10:05:00Z',0,0,0,0,'','',NULL)`,
	)
	longToolOut := strings.Repeat("x ", 800) + " GOOSE_FULLBODY_TOKEN_4411 " + strings.Repeat("y ", 800)
	msgRows := []struct {
		id      int
		role    string
		content string
		ts      int64
	}{
		{1, "user", `[{"type":"text","text":"Audit all handlers"}]`, 1746093600},
		{2, "assistant", `[{"type":"thinking","thinking":"Checking routes"},{"type":"redactedThinking","data":"sig"},{"type":"text","text":"Running shell check."},{"type":"toolRequest","id":"gt1","toolCall":{"status":"success","value":{"name":"shell","arguments":{"command":"go vet ./..."}}}}]`, 1746093605},
		{3, "user", `[{"type":"toolResponse","id":"gt1","toolResult":{"status":"success","value":{"content":[{"type":"text","text":` + mustJSONString(t, longToolOut) + `}]}}}]`, 1746093610},
		{4, "assistant", `[{"type":"error","error":"rate limited"}]`, 1746093615},
	}
	for _, r := range msgRows {
		if _, err := db.Exec(`INSERT INTO messages VALUES(?,?,?,?,?,?)`, r.id, "g-main", r.role, r.content, r.ts, "2026-05-01T10:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	metas := scanGoose(env, nil)
	if len(metas) != 1 || metas[0].SessionID != "g-main" {
		t.Fatalf("expected only g-main session (hidden/sub_agent skipped), got %+v", metas)
	}
	m := metas[0]
	if m.Model != "anthropic/claude-sonnet-4-6" || m.TotalInputTokens != 800 || m.TotalOutputTokens != 320 {
		t.Fatalf("unexpected goose meta: %+v", m)
	}
	if m.ResumeCommand != "goose session --resume --session-id g-main" {
		t.Fatalf("unexpected goose resume: %q", m.ResumeCommand)
	}

	detail, err := LoadDetail(m)
	if err != nil {
		t.Fatalf("LoadDetail goose: %v", err)
	}
	if len(detail.Messages) != 4 || detail.Messages[2].Role != "tool" {
		t.Fatalf("expected 4 messages with toolResponse normalized to tool role, got %+v", detail.Messages)
	}
	if detail.Messages[1].Blocks[0].Type != BlockThinking || !detail.Messages[1].Blocks[1].Redacted || detail.Messages[1].Blocks[3].Type != BlockToolCall {
		t.Fatalf("unexpected goose assistant blocks: %+v", detail.Messages[1].Blocks)
	}

	_, body, sampled, err := ExtractCompleteSessionBodyForIndex(m)
	if err != nil || sampled || !strings.Contains(body, "GOOSE_FULLBODY_TOKEN_4411") {
		t.Fatalf("goose complete body failed: err=%v sampled=%v len=%d", err, sampled, len(body))
	}
	if err := DeleteSession(m); err == nil {
		t.Fatal("expected DeleteSession to reject shared SQLite goose DB")
	}
}

func TestKiloCLIKiloCodeMimoCodeAndZCode(t *testing.T) {
	t.Parallel()
	env := makeEcosystemTestEnv(t)

	// 1. Kilo CLI SQLite (kilo.db)
	kiloDBPath := env.JoinLocalAppData("kilo", "kilo.db")
	kdb := mustExecSQLite(t, kiloDBPath,
		`CREATE TABLE session(id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_created INTEGER, time_updated INTEGER)`,
		`CREATE TABLE message(id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT)`,
		`CREATE TABLE part(id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, time_created INTEGER, data TEXT)`,
		`INSERT INTO session VALUES('kilo-s1','Kilo Task','D:/repo/kilo',1746000000000,1746000005000)`,
		`INSERT INTO message VALUES('km1','kilo-s1',1746000001000,'{"role":"user"}')`,
		`INSERT INTO part VALUES('kp1','kilo-s1','km1',1746000001000,'{"type":"text","text":"Run kilo unit tests KILO_FULL_881"}')`,
	)
	_ = kdb.Close()

	// 2. Legacy Kilo Code VS Code tasks
	kiloLegacyPath := env.JoinAppData("Code", "User", "globalStorage", "kilocode.kilo-code", "tasks", "1746000010000", "api_conversation_history.json")
	mustWriteFile(t, kiloLegacyPath, `[{"role":"user","content":"Legacy VS Code task"},{"role":"assistant","content":[{"type":"text","text":"Completed legacy task."}]}]`)

	// 3. MiMo Code SQLite (mimocode.db)
	mimoDBPath := env.JoinLocalAppData("mimocode", "mimocode.db")
	mdb := mustExecSQLite(t, mimoDBPath,
		`CREATE TABLE session(id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_created INTEGER, time_updated INTEGER)`,
		`CREATE TABLE message(id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT)`,
		`CREATE TABLE part(id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, time_created INTEGER, data TEXT)`,
		`INSERT INTO session VALUES('mimo-s1','MiMo Session','D:/repo/mimo',1746000000000,1746000006000)`,
		`INSERT INTO message VALUES('mm1','mimo-s1',1746000001000,'{"role":"user"}')`,
		`INSERT INTO part VALUES('mp1','mimo-s1','mm1',1746000001000,'{"type":"text","text":"Optimize MIMO_FULL_992"}')`,
	)
	_ = mdb.Close()

	// 4. ZCode SQLite (~/.zcode/cli/db/db.sqlite) 含 time_deleted + sequence 排序 + timeline part
	zcodeDBPath := env.JoinHome(".zcode", "cli", "db", "db.sqlite")
	zdb := mustExecSQLite(t, zcodeDBPath,
		`CREATE TABLE session(id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_created INTEGER, time_updated INTEGER, time_deleted INTEGER)`,
		`CREATE TABLE message(id TEXT PRIMARY KEY, session_id TEXT, sequence INTEGER, time_created INTEGER, data TEXT)`,
		`CREATE TABLE part(id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, sequence INTEGER, time_created INTEGER, data TEXT)`,
		`INSERT INTO session VALUES('z-active','ZCode Active','D:/repo/z',1746000000000,1746000009000,NULL)`,
		`INSERT INTO session VALUES('z-deleted','ZCode Deleted','D:/repo/z',1746000000000,1746000009000,1746000010000)`,
		// 故意让 sequence=1 的 time_created 比 sequence=2 更大，验证严格按 sequence 排序
		`INSERT INTO message VALUES('zm2','z-active',2,1746000001000,'{"role":"assistant"}')`,
		`INSERT INTO message VALUES('zm1','z-active',1,1746000005000,'{"role":"user"}')`,
		`INSERT INTO part VALUES('zp1','z-active','zm1',1,1746000005000,'{"type":"text","text":"First by sequence ZCODE_FULL_773"}')`,
		`INSERT INTO part VALUES('zp2','z-active','zm2',1,1746000001000,'{"type":"timeline","title":"Checkpoint","summary":"Applied migration","status":"ok"}')`,
		`INSERT INTO part VALUES('zp3','z-active','zm2',2,1746000001100,'{"type":"text","text":"Second by sequence"}')`,
	)
	_ = zdb.Close()

	kiloCLIMetas := scanKiloCLI(env, nil)
	if len(kiloCLIMetas) != 1 || kiloCLIMetas[0].AgentID != "kilo_cli" || kiloCLIMetas[0].ResumeCommand != "kilo -s kilo-s1" {
		t.Fatalf("unexpected kilo_cli scan: %+v", kiloCLIMetas)
	}
	if _, body, _, err := ExtractCompleteSessionBodyForIndex(kiloCLIMetas[0]); err != nil || !strings.Contains(body, "KILO_FULL_881") {
		t.Fatalf("kilo_cli full body failed: err=%v body=%q", err, body)
	}

	kiloLegacyMetas := scanClineFamily(env, "kilocode", "Kilo Code", "kilocode.kilo-code", nil)
	if len(kiloLegacyMetas) != 1 || kiloLegacyMetas[0].AgentID != "kilocode" {
		t.Fatalf("unexpected kilocode legacy scan: %+v", kiloLegacyMetas)
	}
	if det, err := LoadDetail(kiloLegacyMetas[0]); err != nil || len(det.Messages) != 2 {
		t.Fatalf("kilocode legacy LoadDetail failed: err=%v msgs=%+v", err, det.Messages)
	}

	mimoMetas := scanMimoCode(env, nil)
	if len(mimoMetas) != 1 || mimoMetas[0].AgentID != "mimo_code" || mimoMetas[0].ResumeCommand != "mimo -s mimo-s1" {
		t.Fatalf("unexpected mimo_code scan: %+v", mimoMetas)
	}
	if _, body, _, err := ExtractCompleteSessionBodyForIndex(mimoMetas[0]); err != nil || !strings.Contains(body, "MIMO_FULL_992") {
		t.Fatalf("mimo_code full body failed: err=%v body=%q", err, body)
	}

	zcodeMetas := scanZCode(env, nil)
	if len(zcodeMetas) != 1 || zcodeMetas[0].SessionID != "z-active" || zcodeMetas[0].ResumeCommand != "zcode --resume z-active" {
		t.Fatalf("expected only z-active (deleted skipped), got %+v", zcodeMetas)
	}
	zDet, err := LoadDetail(zcodeMetas[0])
	if err != nil {
		t.Fatalf("LoadDetail zcode: %v", err)
	}
	if len(zDet.Messages) != 2 || zDet.Messages[0].ID != "zm1" || zDet.Messages[1].ID != "zm2" {
		t.Fatalf("expected zcode messages ordered by sequence (zm1 -> zm2), got %+v", zDet.Messages)
	}
	if zDet.Messages[1].Blocks[0].Type != BlockEvent || !strings.Contains(zDet.Messages[1].Blocks[0].Text, "Checkpoint: Applied migration") {
		t.Fatalf("expected zcode timeline block mapped to BlockEvent, got %+v", zDet.Messages[1].Blocks)
	}
	if _, body, _, err := ExtractCompleteSessionBodyForIndex(zcodeMetas[0]); err != nil || !strings.Contains(body, "ZCODE_FULL_773") {
		t.Fatalf("zcode full body failed: err=%v body=%q", err, body)
	}
}

func TestContinueQwenCrushMCodeMistralVibe(t *testing.T) {
	t.Parallel()
	env := makeEcosystemTestEnv(t)

	// 1. Continue (~/.continue/sessions/*.json, skip sessions.json)
	contDir := env.JoinHome(".continue", "sessions")
	mustWriteFile(t, filepath.Join(contDir, "sessions.json"), `[{"sessionId":"cont-1"}]`)
	contPath := filepath.Join(contDir, "cont-1.json")
	mustWriteFile(t, contPath, `{
		"sessionId": "cont-1",
		"title": "Continue Refactor",
		"workspaceDirectory": "D:/repo/cont",
		"chatModelTitle": "Claude 4 Sonnet",
		"usage": {"promptTokens": 300, "completionTokens": 120},
		"history": [
			{"message": {"role": "user", "content": "Refactor parser"}},
			{
				"message": {
					"role": "assistant",
					"content": "Checking files.",
					"toolCalls": [{"id": "tc1", "function": {"name": "read_file", "arguments": "{\"path\":\"main.go\"}"}}]
				},
				"reasoning": {"text": "Locate entry point"},
				"toolCallStates": [
					{"toolCallId": "tc1", "toolCall": {"id": "tc1", "function": {"name": "read_file", "arguments": "{\"path\":\"main.go\"}"}}, "status": "done", "output": [{"content": "package main"}]}
				]
			}
		]
	}`)

	// 2. Qwen Code (~/.qwen/projects/*/chats/<uuid>.jsonl)
	qwenChats := env.JoinHome(".qwen", "projects", "demo-proj", "chats")
	qwenID := "550e8400-e29b-41d4-a716-446655440000"
	qwenPath := filepath.Join(qwenChats, qwenID+".jsonl")
	mustWriteFile(t, filepath.Join(qwenChats, qwenID+".runtime.json"), `{"pid":123}`)
	mustWriteFile(t, filepath.Join(qwenChats, "not-a-uuid.jsonl"), `{"type":"user","message":{"parts":[{"text":"skip"}]}}`+"\n")
	qwenLines := []string{
		`{"sessionId":"` + qwenID + `","cwd":"D:/repo/qwen","timestamp":"2026-05-01T12:00:00Z","type":"user","message":{"parts":[{"text":"Optimize SQL query"}]}}`,
		`{"sessionId":"` + qwenID + `","timestamp":"2026-05-01T12:00:01Z","type":"assistant","isSidechain":true,"message":{"parts":[{"text":"SIDECHAIN_IGNORE"}]}}`,
		`{"sessionId":"` + qwenID + `","model":"qwen3-coder","timestamp":"2026-05-01T12:00:02Z","type":"assistant","usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":180,"thoughtsTokenCount":40},"message":{"parts":[{"thought":true,"text":"Check index selectivity"},{"text":"Inspecting schema."},{"functionCall":{"id":"qf1","name":"read_file","args":{"path":"schema.sql"}}}]}}`,
		`{"sessionId":"` + qwenID + `","timestamp":"2026-05-01T12:00:03Z","type":"tool_result","toolCallResult":{"callId":"qf1","llmContent":"CREATE INDEX idx_ts ON logs(ts);"}}`,
		`{"sessionId":"` + qwenID + `","timestamp":"2026-05-01T12:00:05Z","type":"system","subtype":"custom_title","customTitle":"SQL Index Tuning"}`,
	}
	mustWriteFile(t, qwenPath, strings.Join(qwenLines, "\n")+"\n")

	// 3. Crush (projects.json -> <data_dir>/crush.db)
	crushDataDir := filepath.Join(t.TempDir(), "crush_proj_data")
	crushDBPath := filepath.Join(crushDataDir, "crush.db")
	cdb := mustExecSQLite(t, crushDBPath,
		`CREATE TABLE sessions(id TEXT PRIMARY KEY, title TEXT, message_count INTEGER, prompt_tokens INTEGER, completion_tokens INTEGER, created_at INTEGER, updated_at INTEGER)`,
		`CREATE TABLE messages(id TEXT PRIMARY KEY, session_id TEXT, role TEXT, parts TEXT, model TEXT, created_at INTEGER)`,
		`INSERT INTO sessions VALUES('cr-1','Crush Build',2,610,240,1746000100,1746000200)`,
		`INSERT INTO messages VALUES('cm1','cr-1','user','[{"type":"text","data":{"text":"Fix Makefile"}}]','',1746000100)`,
		`INSERT INTO messages VALUES('cm2','cr-1','assistant','[{"type":"reasoning","data":{"thinking":"Review targets"}},{"type":"text","data":{"text":"Updated target CRUSH_FULL_331"}},{"type":"tool_call","data":{"id":"ct1","name":"edit","input":{"path":"Makefile"}}},{"type":"tool_result","data":{"tool_call_id":"ct1","content":"ok","is_error":false}},{"type":"finish","data":{"reason":"stop"}}]','claude-4-sonnet',1746000150)`,
	)
	_ = cdb.Close()
	projectsJSON, _ := json.Marshal(map[string]any{
		"projects": []map[string]string{{"path": "D:/repo/crush-app", "data_dir": crushDataDir}},
	})
	mustWriteFile(t, env.JoinLocalAppData("crush", "projects.json"), string(projectsJSON))

	// 4. MCode (~/.minimax/v2/sqlite/runtime-state.sqlite)
	mcodeDBPath := env.JoinHome(".minimax", "v2", "sqlite", "runtime-state.sqlite")
	mcdb := mustExecSQLite(t, mcodeDBPath,
		`CREATE TABLE local_runtime_sessions(session_id TEXT PRIMARY KEY, record_json TEXT, updated_at_ms INTEGER)`,
		`CREATE TABLE local_runtime_message_rows(id INTEGER PRIMARY KEY, session_id TEXT, msg_id TEXT, role TEXT, created_at_ms INTEGER, data_json TEXT)`,
		`CREATE TABLE local_runtime_messages(session_id TEXT PRIMARY KEY, display_messages_json TEXT)`,
		`INSERT INTO local_runtime_sessions VALUES('mc-rows','{"title":"MCode Rows","workspaceDir":"D:/repo/mc","model":"MiniMax-M1"}',1746000300000)`,
		`INSERT INTO local_runtime_sessions VALUES('mc-fallback','{"title":"MCode Fallback","workspaceDir":"D:/repo/mc2"}',1746000250000)`,
		`INSERT INTO local_runtime_message_rows VALUES(1,'mc-rows','mm1','user',1746000290000,'{"role":"user","msg_content":"Analyze memory leak"}')`,
		`INSERT INTO local_runtime_message_rows VALUES(2,'mc-rows','mm2','assistant',1746000295000,'{"role":"assistant","thinking_content":"Inspect heap profile","msg_content":"Found goroutine leak MCODE_FULL_554","tool_calls":[{"tool_call_id":"mt1","tool_name":"bash","tool_call_args":{"command":"go tool pprof"},"tool_call_result_data":"top10 ok","tool_call_status":"success"}],"usage":{"input_tokens":700,"output_tokens":210}}')`,
		`INSERT INTO local_runtime_messages VALUES('mc-fallback','[{"role":"user","msg_content":"Fallback display query MCODE_FB_665"}]')`,
	)
	_ = mcdb.Close()

	// 5. Mistral Vibe (Classic + Unified)
	vibeClassicDir := env.JoinHome(".vibe", "logs", "session", "session_20260501_abc")
	mustWriteFile(t, filepath.Join(vibeClassicDir, "meta.json"), `{
		"session_id": "vibe-classic-1",
		"title": "Vibe Classic",
		"start_time": "2026-05-01T08:00:00Z",
		"end_time": "2026-05-01T08:10:00Z",
		"environment": {"working_directory": "D:/repo/vibe1"},
		"config": {"active_model": "devstral-2"},
		"token_usage": {"input_tokens": 310, "output_tokens": 95}
	}`)
	mustWriteFile(t, filepath.Join(vibeClassicDir, "messages.jsonl"), strings.Join([]string{
		`{"role":"user","content":"Add retry logic"}`,
		`{"role":"assistant","reasoning_content":"Use exponential backoff","content":"Editing client.go","tool_calls":[{"id":"vt1","function":{"name":"edit_file","arguments":"{\"path\":\"client.go\"}"}}]}`,
		`{"role":"tool","tool_call_id":"vt1","name":"edit_file","content":"updated client.go"}`,
	}, "\n")+"\n")

	vibeUnifiedDir := env.JoinHome(".vibe", "logs", "session", "unified", "vibe-unified-2")
	mustWriteFile(t, filepath.Join(vibeUnifiedDir, "meta.json"), `{"session_id":"vibe-unified-2","title":"Vibe Unified","origin_directory":"D:/repo/vibe2"}`)
	mustWriteFile(t, filepath.Join(vibeUnifiedDir, "logs", "001.jsonl"), `{"role":"user","content":"Part one VIBE_UNIFIED_P1"}`+"\n")
	mustWriteFile(t, filepath.Join(vibeUnifiedDir, "logs", "002.jsonl"), `{"role":"assistant","content":"Part two VIBE_UNIFIED_P2"}`+"\n")

	// Assert Continue
	contMetas := scanContinue(env, nil)
	if len(contMetas) != 1 || contMetas[0].SessionID != "cont-1" || contMetas[0].ProjectDir != "D:/repo/cont" {
		t.Fatalf("unexpected continue metas: %+v", contMetas)
	}
	contDet, err := LoadDetail(contMetas[0])
	if err != nil || len(contDet.Messages) != 2 {
		t.Fatalf("continue LoadDetail failed: err=%v msgs=%+v", err, contDet.Messages)
	}
	// 确认 toolCallStates 未重复生成第二个 BlockToolCall
	toolCalls, toolResults := 0, 0
	for _, b := range contDet.Messages[1].Blocks {
		if b.Type == BlockToolCall {
			toolCalls++
		}
		if b.Type == BlockToolResult {
			toolResults++
		}
	}
	if toolCalls != 1 || toolResults != 1 {
		t.Fatalf("expected 1 tool call + 1 tool result in continue assistant msg, got calls=%d results=%d", toolCalls, toolResults)
	}

	// Assert Qwen Code
	qwenMetas := scanQwenCode(env, nil)
	if len(qwenMetas) != 1 || qwenMetas[0].Title != "SQL Index Tuning" || qwenMetas[0].ResumeCommand != "qwen --resume "+qwenID {
		t.Fatalf("unexpected qwen_code metas: %+v", qwenMetas)
	}
	qwenDet, err := LoadDetail(qwenMetas[0])
	if err != nil || len(qwenDet.Messages) != 3 {
		t.Fatalf("qwen_code LoadDetail failed: err=%v msgs=%+v", err, qwenDet.Messages)
	}
	if qwenDet.Meta.TotalInputTokens != 500 || qwenDet.Meta.TotalOutputTokens != 180 {
		t.Fatalf("qwen_code token mismatch: %+v", qwenDet.Meta)
	}
	for _, m := range qwenDet.Messages {
		if strings.Contains(m.PlainText, "SIDECHAIN_IGNORE") {
			t.Fatal("sidechain message was not skipped")
		}
	}

	// Assert Crush
	crushMetas := scanCrush(env, nil)
	if len(crushMetas) != 1 || crushMetas[0].ProjectDir != "D:/repo/crush-app" || crushMetas[0].CreatedAt != 1746000100000 {
		t.Fatalf("unexpected crush metas: %+v", crushMetas)
	}
	if crushMetas[0].ResumeCommand != "crush --session cr-1" {
		t.Fatalf("unexpected crush resume: %q", crushMetas[0].ResumeCommand)
	}
	crushDet, err := LoadDetail(crushMetas[0])
	if err != nil || len(crushDet.Messages) != 2 || crushDet.Meta.EndStatus != SessionStatusCompleted {
		t.Fatalf("crush LoadDetail failed: err=%v det=%+v", err, crushDet)
	}
	if _, body, _, err := ExtractCompleteSessionBodyForIndex(crushMetas[0]); err != nil || !strings.Contains(body, "CRUSH_FULL_331") {
		t.Fatalf("crush full body failed: err=%v body=%q", err, body)
	}

	// Assert MCode
	mcodeMetas := scanMCode(env, nil)
	if len(mcodeMetas) != 2 {
		t.Fatalf("expected 2 mcode sessions, got %d: %+v", len(mcodeMetas), mcodeMetas)
	}
	mcByID := map[string]SessionMeta{}
	for _, m := range mcodeMetas {
		mcByID[m.SessionID] = m
	}
	mcDet, err := LoadDetail(mcByID["mc-rows"])
	if err != nil || len(mcDet.Messages) != 2 || mcDet.Meta.TotalInputTokens != 700 {
		t.Fatalf("mcode rows LoadDetail failed: err=%v det=%+v", err, mcDet)
	}
	if _, body, _, err := ExtractCompleteSessionBodyForIndex(mcByID["mc-rows"]); err != nil || !strings.Contains(body, "MCODE_FULL_554") {
		t.Fatalf("mcode rows full body failed: err=%v", err)
	}
	mcFbDet, err := LoadDetail(mcByID["mc-fallback"])
	if err != nil || len(mcFbDet.Messages) != 1 {
		t.Fatalf("mcode fallback LoadDetail failed: err=%v det=%+v", err, mcFbDet)
	}
	if _, body, _, err := ExtractCompleteSessionBodyForIndex(mcByID["mc-fallback"]); err != nil || !strings.Contains(body, "MCODE_FB_665") {
		t.Fatalf("mcode fallback full body failed: err=%v", err)
	}

	// Assert Mistral Vibe
	vibeMetas := scanMistralVibe(env, nil)
	if len(vibeMetas) != 2 {
		t.Fatalf("expected 2 mistral_vibe sessions (classic+unified), got %d: %+v", len(vibeMetas), vibeMetas)
	}
	vByID := map[string]SessionMeta{}
	for _, m := range vibeMetas {
		vByID[m.SessionID] = m
	}
	if vByID["vibe-classic-1"].Model != "devstral-2" || vByID["vibe-classic-1"].ProjectDir != "D:/repo/vibe1" || vByID["vibe-classic-1"].ResumeCommand != "vibe --resume vibe-classic-1" {
		t.Fatalf("unexpected mistral_vibe classic meta: %+v", vByID["vibe-classic-1"])
	}
	vClassicDet, err := LoadDetail(vByID["vibe-classic-1"])
	if err != nil || len(vClassicDet.Messages) != 3 || vClassicDet.Messages[1].Blocks[0].Type != BlockThinking {
		t.Fatalf("mistral_vibe classic LoadDetail failed: err=%v msgs=%+v", err, vClassicDet.Messages)
	}
	vUnifiedDet, err := LoadDetail(vByID["vibe-unified-2"])
	if err != nil || len(vUnifiedDet.Messages) != 2 {
		t.Fatalf("mistral_vibe unified LoadDetail failed: err=%v msgs=%+v", err, vUnifiedDet.Messages)
	}
	if _, body, _, err := ExtractCompleteSessionBodyForIndex(vByID["vibe-unified-2"]); err != nil || !strings.Contains(body, "VIBE_UNIFIED_P1") || !strings.Contains(body, "VIBE_UNIFIED_P2") {
		t.Fatalf("mistral_vibe unified full body failed: err=%v body=%q", err, body)
	}
}

func TestZedZstdAndDSHMultiFrameZstd(t *testing.T) {
	t.Parallel()
	env := makeEcosystemTestEnv(t)

	// 1. Zed AI SQLite (真实 zstd 压缩的 0.3.0 DbThread + 旧版 JSON 回退)
	zedDBPath := env.JoinLocalAppData("Zed", "threads", "threads.db")
	zdb := mustExecSQLite(t, zedDBPath,
		`CREATE TABLE threads(id TEXT PRIMARY KEY, summary TEXT, folder_paths TEXT, updated_at TEXT, created_at TEXT, data_type TEXT, data BLOB)`,
	)
	longZedOut := strings.Repeat("line ", 600) + " ZED_ZSTD_MIDDLE_9182 " + strings.Repeat("end ", 600)
	v3Thread, err := json.Marshal(map[string]any{
		"version": "0.3.0",
		"title":   "Zed Rust Thread",
		"model":   map[string]any{"provider": "anthropic", "model": "claude-sonnet-4-6"},
		"messages": []any{
			map[string]any{"User": map[string]any{
				"id":      "u1",
				"content": []any{map[string]any{"Text": "Inspect Cargo.toml"}},
			}},
			map[string]any{"Agent": map[string]any{
				"content": []any{
					map[string]any{"Thinking": map[string]any{"text": "Checking workspace members"}},
					map[string]any{"Text": "Let me read Cargo.toml."},
					map[string]any{"ToolUse": map[string]any{"id": "zt1", "name": "read_file", "input": map[string]any{"path": "Cargo.toml"}}},
				},
				"tool_results": map[string]any{
					"zt1": map[string]any{
						"tool_use_id": "zt1",
						"tool_name":   "read_file",
						"is_error":    false,
						"content":     map[string]any{"Text": longZedOut},
					},
				},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	zstdBlob := mustEncodeZstdFrame(t, v3Thread)
	legacyThread := `{"version":"0.1.0","messages":[{"role":"user","segments":[{"type":"text","text":"Legacy Zed prompt"}]},{"role":"assistant","segments":[{"type":"thinking","text":"Legacy thought"},{"type":"text","text":"Legacy reply"}]}]}`

	if _, err := zdb.Exec(`INSERT INTO threads VALUES(?,?,?,?,?,?,?)`, "zed-v3", "Zed Rust Thread", "D:/repo/zed-app\nD:/repo/other", "2026-05-01T14:00:00Z", "2026-05-01T13:55:00Z", "zstd", zstdBlob); err != nil {
		t.Fatal(err)
	}
	if _, err := zdb.Exec(`INSERT INTO threads VALUES(?,?,?,?,?,?,?)`, "zed-legacy", "Zed Legacy", `["D:/repo/zed-legacy"]`, "2026-05-01T13:00:00Z", "2026-05-01T12:55:00Z", "json", []byte(legacyThread)); err != nil {
		t.Fatal(err)
	}
	_ = zdb.Close()

	zedMetas := scanZed(env, nil)
	if len(zedMetas) != 2 {
		t.Fatalf("expected 2 zed threads, got %d: %+v", len(zedMetas), zedMetas)
	}
	zedByID := map[string]SessionMeta{}
	for _, m := range zedMetas {
		zedByID[m.SessionID] = m
	}
	if zedByID["zed-v3"].ProjectDir != "D:/repo/zed-app" || zedByID["zed-legacy"].ProjectDir != "D:/repo/zed-legacy" {
		t.Fatalf("unexpected zed project dirs: v3=%q legacy=%q", zedByID["zed-v3"].ProjectDir, zedByID["zed-legacy"].ProjectDir)
	}

	zedDet, err := LoadDetail(zedByID["zed-v3"])
	if err != nil {
		t.Fatalf("LoadDetail zed zstd: %v", err)
	}
	if len(zedDet.Messages) != 2 || zedDet.Meta.Model != "anthropic/claude-sonnet-4-6" {
		t.Fatalf("unexpected zed v3 detail: %+v", zedDet)
	}
	if len(zedDet.Messages[1].Blocks) != 4 || zedDet.Messages[1].Blocks[0].Type != BlockThinking || zedDet.Messages[1].Blocks[2].Type != BlockToolCall || zedDet.Messages[1].Blocks[3].Type != BlockToolResult {
		t.Fatalf("unexpected zed agent blocks: %+v", zedDet.Messages[1].Blocks)
	}
	if _, body, sampled, err := ExtractCompleteSessionBodyForIndex(zedByID["zed-v3"]); err != nil || sampled || !strings.Contains(body, "ZED_ZSTD_MIDDLE_9182") {
		t.Fatalf("zed complete body failed: err=%v sampled=%v len=%d", err, sampled, len(body))
	}

	zedLegDet, err := LoadDetail(zedByID["zed-legacy"])
	if err != nil || len(zedLegDet.Messages) != 2 || zedLegDet.Messages[1].Blocks[0].Type != BlockThinking {
		t.Fatalf("zed legacy detail failed: err=%v det=%+v", err, zedLegDet)
	}

	// 2. DSH 多帧拼接 zstd JSONL (session.v2.jsonl.zstd 优先于 session.v1.jsonl)
	dshSessDir := env.JoinHome(".dsh", "sessions", "cwd_bucket_1", "sess_01")
	mustWriteFile(t, filepath.Join(dshSessDir, "session.v1.jsonl"), `{"type":"session","id":"dsh-old","cwd":"D:/old"}`+"\n")

	longDSHOut := strings.Repeat("out ", 600) + " DSH_MULTIFRAME_TOKEN_7361 " + strings.Repeat("tail ", 600)
	frame1 := strings.Join([]string{
		`{"type":"session","id":"dsh-001","createdAt":"2026-05-01T15:00:00Z","cwd":"D:/repo/dsh"}`,
		`{"type":"user/message","timestamp":"2026-05-01T15:00:01Z","content":"Run benchmark suite"}`,
	}, "\n") + "\n"
	frame2 := strings.Join([]string{
		`{"type":"assistant/message","timestamp":"2026-05-01T15:00:02Z","model":"deepseek-r1","thinking":"Plan benchmark flags","content":"Running bench now."}`,
		`{"type":"tool/call","timestamp":"2026-05-01T15:00:03Z","callId":"dc1","name":"bash","arguments":{"command":"go test -bench=."}}`,
		`{"type":"tool/result","timestamp":"2026-05-01T15:00:05Z","callId":"dc1","output":` + mustJSONString(t, longDSHOut) + `}`,
		`{"type":"session/title","timestamp":"2026-05-01T15:00:06Z","title":"DeepSeek Bench Run"}`,
		`{"type":"turn/end","timestamp":"2026-05-01T15:00:07Z","reason":"completed","usage":{"input_tokens":900,"output_tokens":310}}`,
	}, "\n") + "\n"

	multiFrame := append(mustEncodeZstdFrame(t, []byte(frame1)), mustEncodeZstdFrame(t, []byte(frame2))...)
	dshV2Path := filepath.Join(dshSessDir, "session.v2.jsonl.zstd")
	if err := os.WriteFile(dshV2Path, multiFrame, 0o644); err != nil {
		t.Fatal(err)
	}

	dshMetas := scanDSH(env, nil)
	if len(dshMetas) != 1 || dshMetas[0].SessionID != "dsh-001" || dshMetas[0].Format != "dsh-zstd" {
		t.Fatalf("expected v2 zstd dsh session picked over v1, got %+v", dshMetas)
	}
	if dshMetas[0].Title != "DeepSeek Bench Run" || dshMetas[0].ResumeCommand != "dsh tui --resume dsh-001" {
		t.Fatalf("unexpected dsh meta: %+v", dshMetas[0])
	}

	dshDet, err := LoadDetail(dshMetas[0])
	if err != nil {
		t.Fatalf("LoadDetail dsh multi-frame zstd: %v", err)
	}
	if len(dshDet.Messages) != 4 || dshDet.Meta.TotalInputTokens != 900 || dshDet.Meta.TotalOutputTokens != 310 || dshDet.Meta.EndStatus != SessionStatusCompleted {
		t.Fatalf("unexpected dsh detail: %+v", dshDet)
	}
	_, dshBody, dshSampled, err := ExtractCompleteSessionBodyForIndex(dshMetas[0])
	if err != nil || dshSampled || !strings.Contains(dshBody, "Run benchmark suite") || !strings.Contains(dshBody, "DSH_MULTIFRAME_TOKEN_7361") {
		t.Fatalf("dsh complete body failed across zstd frames: err=%v sampled=%v len=%d", err, dshSampled, len(dshBody))
	}
}

func TestEcosystemResumeCommandsAndDeleteSafety(t *testing.T) {
	t.Parallel()
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	wslEnv := envscan.Environment{ID: "wsl:ubuntu:dev", Kind: envscan.KindWSL}

	cases := []struct {
		agentID string
		sid     string
		wantWin string
		wantWSL string
	}{
		{"goose", "sess-1", "goose session --resume --session-id sess-1", "goose session --resume --session-id sess-1"},
		{"kilo_cli", "kilo;pwn", "kilo -s 'kilo;pwn'", "kilo -s 'kilo;pwn'"},
		{"mimo_code", "mimo-1", "mimo -s mimo-1", "mimo -s mimo-1"},
		{"zcode", "zc-1", "zcode --resume zc-1", "zcode --resume zc-1"},
		{"zcode_cli", "zc-2", "zcode --resume zc-2", "zcode --resume zc-2"},
		{"qwen_code", "550e8400-e29b-41d4-a716-446655440000", "qwen --resume 550e8400-e29b-41d4-a716-446655440000", "qwen --resume 550e8400-e29b-41d4-a716-446655440000"},
		{"crush", "cr'1", "crush --session 'cr''1'", `crush --session 'cr'\''1'`},
		{"mistral_vibe", "vibe-1", "vibe --resume vibe-1", "vibe --resume vibe-1"},
		{"dsh", "dsh-1", "dsh tui --resume dsh-1", "dsh tui --resume dsh-1"},
		{"kilocode", "task-1", "", ""},
		{"continue", "cont-1", "", ""},
		{"mcode", "mc-1", "", ""},
		{"zed", "zed-1", "", ""},
	}
	for _, tc := range cases {
		meta := SessionMeta{AgentID: tc.agentID, SessionID: tc.sid}
		if got := BuildSafeResumeCommand(winEnv, meta); got != tc.wantWin {
			t.Errorf("BuildSafeResumeCommand(win, %s) = %q, want %q", tc.agentID, got, tc.wantWin)
		}
		if got := BuildSafeResumeCommand(wslEnv, meta); got != tc.wantWSL {
			t.Errorf("BuildSafeResumeCommand(wsl, %s) = %q, want %q", tc.agentID, got, tc.wantWSL)
		}
	}

	// 单文件安全删除允许列表校验
	allowed := []struct {
		agent string
		path  string
	}{
		{"continue", "/home/u/.continue/sessions/s1.json"},
		{"qwen_code", "/home/u/.qwen/projects/p/chats/550e8400-e29b-41d4-a716-446655440000.jsonl"},
		{"mistral_vibe", "/home/u/.vibe/logs/session/s1/messages.jsonl"},
		{"mistral_vibe", "/home/u/.vibe/logs/session/unified/s2/meta.json"},
		{"dsh", "/home/u/.dsh/sessions/b1/s1/session.v2.jsonl.zstd"},
		{"kilocode", "/home/u/AppData/Roaming/Code/User/globalStorage/kilocode.kilo-code/tasks/123/api_conversation_history.json"},
	}
	for _, tc := range allowed {
		if !isAllowedSessionDeletePath(tc.agent, tc.path) {
			t.Errorf("expected delete allowed for %s %s", tc.agent, tc.path)
		}
	}

	// 共享索引/多会话 SQLite DB 严禁删除
	denied := []struct {
		agent string
		path  string
	}{
		{"continue", "/home/u/.continue/sessions/sessions.json"},
		{"goose", "/home/u/.local/share/goose/sessions/sessions.db"},
		{"kilo_cli", "/home/u/.local/share/kilo/kilo.db"},
		{"mimo_code", "/home/u/.local/share/mimocode/mimocode.db"},
		{"zcode", "/home/u/.zcode/cli/db/db.sqlite"},
		{"crush", "/home/u/.local/share/crush/crush.db"},
		{"mcode", "/home/u/.minimax/v2/sqlite/runtime-state.sqlite"},
		{"zed", "/home/u/.local/share/zed/threads/threads.db"},
	}
	for _, tc := range denied {
		if isAllowedSessionDeletePath(tc.agent, tc.path) {
			t.Errorf("expected delete DENIED for %s %s", tc.agent, tc.path)
		}
	}
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
