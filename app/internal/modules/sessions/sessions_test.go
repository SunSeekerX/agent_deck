package sessions

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/env"

	_ "github.com/mattn/go-sqlite3"
)

func makeTestEnv(t *testing.T) envscan.Environment {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	appData := filepath.Join(root, "appdata")
	xdgData := filepath.Join(home, ".local", "share")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	if err := os.MkdirAll(appData, 0o755); err != nil {
		t.Fatalf("mkdir appdata: %v", err)
	}
	return envscan.Environment{
		ID:         "win-local",
		Kind:       envscan.KindWindows,
		Label:      "Windows 本机",
		HomeDir:    home,
		AppDataDir: appData,
		XDGDataDir: xdgData,
		IsPrimary:  true,
		Available:  true,
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestClaudeScanAndLoad(t *testing.T) {
	env := makeTestEnv(t)
	projDir := env.JoinHome(".claude", "projects", "D--code-demo")

	// 子代理文件必须被跳过
	mustWriteFile(t, filepath.Join(projDir, "agent-sub123.jsonl"),
		`{"sessionId":"agent-sub123","type":"user","timestamp":"2026-05-01T10:00:00Z","message":{"role":"user","content":"subagent task"}}`+"\n")

	// 构造含超长行（>100KB）、thinking、tool_use/tool_result、structuredPatch、relocated 与 custom-title 的真实会话
	bigPayload := strings.Repeat("log-line-data-", 8000)
	lines := []string{
		`{"sessionId":"cc-sess-001","cwd":"D:/code/old-dir","type":"user","uuid":"u1","timestamp":"2026-05-01T10:00:00Z","message":{"role":"user","content":"请帮我修复数据库连接池泄漏问题"}}`,
		`{"sessionId":"cc-sess-001","type":"assistant","uuid":"a1","thinkingDurationMs":420,"timestamp":"2026-05-01T10:00:02Z","message":{"id":"msg_01","role":"assistant","model":"claude-sonnet-4-6","stop_reason":"tool_use","usage":{"input_tokens":1200,"output_tokens":350,"cache_read_input_tokens":800},"content":[{"type":"thinking","thinking":"先检查 pool.go 的连接释放路径"},{"type":"text","text":"我先查看并修改 pool.go。"},{"type":"tool_use","id":"toolu_1","name":"Edit","input":{"file_path":"pool.go","old_string":"rows.Next()","new_string":"defer rows.Close()\nrows.Next()"}}]}}`,
		`{"sessionId":"cc-sess-001","type":"user","uuid":"u2","timestamp":"2026-05-01T10:00:04Z","toolUseResult":{"type":"update","filePath":"pool.go","structuredPatch":[{"lines":["-rows.Next()","+defer rows.Close()","+rows.Next()"]}]},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"edit ok: ` + bigPayload + `"}]}}`,
		`{"sessionId":"cc-sess-001","type":"relocated","relocatedCwd":"D:/code/new-dir","timestamp":"2026-05-01T10:01:00Z"}`,
		`{"sessionId":"cc-sess-001","type":"custom-title","customTitle":"修复连接池泄漏","timestamp":"2026-05-01T10:01:05Z"}`,
		`{"sessionId":"cc-sess-001","type":"last-prompt","lastPrompt":"确认单测已全部通过","timestamp":"2026-05-01T10:01:10Z"}`,
	}
	sessPath := filepath.Join(projDir, "cc-sess-001.jsonl")
	mustWriteFile(t, sessPath, strings.Join(lines, "\n")+"\n")

	metas := scanClaude(env)
	if len(metas) != 1 {
		t.Fatalf("期望扫描到 1 条 Claude 会话，实际 %d", len(metas))
	}
	meta := metas[0]
	if meta.SessionID != "cc-sess-001" {
		t.Fatalf("SessionID 不匹配: %s", meta.SessionID)
	}
	if meta.Title != "修复连接池泄漏" {
		t.Fatalf("custom-title 未生效，实际标题: %q", meta.Title)
	}
	if meta.ProjectDir != "D:/code/new-dir" {
		t.Fatalf("relocatedCwd 未生效，实际 ProjectDir: %q", meta.ProjectDir)
	}
	if meta.ResumeCommand != "claude --resume cc-sess-001" {
		t.Fatalf("ResumeCommand 错误: %q", meta.ResumeCommand)
	}

	detail, err := LoadDetail(meta)
	if err != nil {
		t.Fatalf("LoadDetail 失败: %v", err)
	}
	if len(detail.Messages) != 3 {
		t.Fatalf("期望 3 条消息，实际 %d", len(detail.Messages))
	}
	if detail.Meta.TotalInputTokens != 1200 || detail.Meta.TotalOutputTokens != 350 {
		t.Fatalf("Token 聚合错误: in=%d out=%d", detail.Meta.TotalInputTokens, detail.Meta.TotalOutputTokens)
	}
	if len(detail.Turns) != 1 || detail.Turns[0].TurnID != "t1" {
		t.Fatalf("Turn 大纲错误: %+v", detail.Turns)
	}

	// 验证 assistant 中的 thinking 与 structuredPatch 回填后的 Diff
	assistantMsg := detail.Messages[1]
	if len(assistantMsg.Blocks) != 3 {
		t.Fatalf("期望 assistant 有 3 个块，实际 %d", len(assistantMsg.Blocks))
	}
	if assistantMsg.Blocks[0].Type != BlockThinking || assistantMsg.Blocks[0].DurationMs != 420 {
		t.Fatalf("Thinking 块异常: %+v", assistantMsg.Blocks[0])
	}
	toolCall := assistantMsg.Blocks[2]
	if toolCall.Type != BlockToolCall || toolCall.ToolKind != ToolEdit || toolCall.Diff == nil || toolCall.Diff.Added != 2 || toolCall.Diff.Removed != 1 {
		t.Fatalf("ToolCall Diff 回填异常: %+v", toolCall)
	}
	if detail.Messages[2].Role != "tool" || detail.Messages[2].Blocks[0].Status != "ok" {
		t.Fatalf("ToolResult 消息异常: %+v", detail.Messages[2])
	}
}

func TestCodexScanAndLoad(t *testing.T) {
	env := makeTestEnv(t)
	codexDir := env.JoinHome(".codex")

	// session_index.jsonl 提供自定义线程标题
	mustWriteFile(t, filepath.Join(codexDir, "session_index.jsonl"),
		`{"id":"019cc369-bd7c-7891-b371-7b20b4fe0b18","thread_name":"重构网关路由"}`+"\n")

	// 子代理 rollout 应被过滤
	mustWriteFile(t, filepath.Join(codexDir, "sessions", "2026", "05", "sub.jsonl"),
		`{"timestamp":"2026-05-02T08:00:00Z","type":"session_meta","payload":{"id":"sub-id","cwd":"/proj","source":{"subagent":{"depth":1}}}}`+"\n")

	patchText := "*** Begin Patch\n*** Update File: router.go\n@@\n-oldRoute()\n+newRoute()\n+logRoute()\n*** End Patch"
	patchJSON, _ := json.Marshal(patchText)
	rolloutLines := []string{
		`{"timestamp":"2026-05-02T09:00:00Z","type":"session_meta","payload":{"id":"019cc369-bd7c-7891-b371-7b20b4fe0b18","cwd":"D:/code/gw"}}`,
		`{"timestamp":"2026-05-02T09:00:01Z","type":"turn_context","payload":{"turn_id":"turn-1","model":"gpt-5.3-codex"}}`,
		`{"timestamp":"2026-05-02T09:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"把旧路由切换到新实现"}]}}`,
		`{"timestamp":"2026-05-02T09:00:03Z","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"分析 router.go 改动点"}]}}`,
		`{"timestamp":"2026-05-02T09:00:04Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"call_patch_1","name":"apply_patch","input":` + string(patchJSON) + `}}`,
		`{"timestamp":"2026-05-02T09:00:05Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_patch_1","output":"Success. Updated router.go"}}`,
		`{"timestamp":"2026-05-02T09:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":500,"output_tokens":180,"reasoning_output_tokens":60}}}}`,
		`{"timestamp":"2026-05-02T09:00:07Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"已完成 router.go 的切换。"}]}}`,
	}
	mustWriteFile(t, filepath.Join(codexDir, "archived_sessions", "rollout-2026-05-02.jsonl"), strings.Join(rolloutLines, "\n")+"\n")

	metas := scanCodex(env)
	if len(metas) != 1 {
		t.Fatalf("期望扫描到 1 条 Codex 会话，实际 %d", len(metas))
	}
	meta := metas[0]
	if meta.Title != "重构网关路由" {
		t.Fatalf("session_index 标题未生效: %q", meta.Title)
	}
	if meta.ResumeCommand != "codex resume 019cc369-bd7c-7891-b371-7b20b4fe0b18" {
		t.Fatalf("ResumeCommand 错误: %q", meta.ResumeCommand)
	}

	detail, err := LoadDetail(meta)
	if err != nil {
		t.Fatalf("LoadDetail 失败: %v", err)
	}
	if detail.Meta.TotalInputTokens != 500 || detail.Meta.TotalOutputTokens != 180 {
		t.Fatalf("Codex token_count 未回填: in=%d out=%d", detail.Meta.TotalInputTokens, detail.Meta.TotalOutputTokens)
	}
	if detail.Meta.Model != "gpt-5.3-codex" {
		t.Fatalf("模型识别错误: %q", detail.Meta.Model)
	}

	foundPatchDiff := false
	for _, msg := range detail.Messages {
		for _, blk := range msg.Blocks {
			if blk.Type == BlockToolCall && blk.ToolName == "apply_patch" && blk.Diff != nil {
				if blk.Diff.FilePath == "router.go" && blk.Diff.Added == 2 && blk.Diff.Removed == 1 {
					foundPatchDiff = true
				}
			}
		}
	}
	if !foundPatchDiff {
		t.Fatalf("未正确解析 Codex apply_patch Diff: %+v", detail.Messages)
	}
}

func TestGeminiRewindAndThoughts(t *testing.T) {
	env := makeTestEnv(t)
	projDir := env.JoinHome(".gemini", "tmp", "proj-hash-1")
	mustWriteFile(t, filepath.Join(projDir, ".project_root"), "D:/code/gemini-app\n")

	// 同名旧 .json 应被新版 .jsonl 抑制不重复列出
	mustWriteFile(t, filepath.Join(projDir, "chats", "session-2026-05-03.json"),
		`{"sessionId":"gem-sess-1","startTime":"2026-05-03T08:00:00Z","messages":[]}`)

	jsonl := strings.Join([]string{
		`{"sessionId":"gem-sess-1","startTime":"2026-05-03T08:00:00Z","lastUpdated":"2026-05-03T08:00:05Z"}`,
		`{"id":"u1","timestamp":"2026-05-03T08:00:01Z","type":"user","content":[{"text":"分析性能瓶颈"}]}`,
		`{"id":"g1","timestamp":"2026-05-03T08:00:02Z","type":"gemini","model":"gemini-2.5-pro","content":"草稿回答"}`,
		`{"id":"g1","timestamp":"2026-05-03T08:00:03Z","type":"gemini","model":"gemini-2.5-pro","thoughts":[{"subject":"定位热路径","description":"检查缓存命中率"}],"content":"最终结论：命中率偏低","tokens":{"input":300,"output":120,"cached":50,"thoughts":40},"toolCalls":[{"id":"tc1","name":"read_file","args":{"path":"cache.go"},"status":"success","resultDisplay":"package cache"}]}`,
		`{"id":"u2","timestamp":"2026-05-03T08:00:04Z","type":"user","content":"要被回退的提问"}`,
		`{"id":"g2","timestamp":"2026-05-03T08:00:05Z","type":"gemini","content":"要被回退的回答"}`,
		`{"$rewindTo":"u2"}`,
		`{"id":"u3","timestamp":"2026-05-03T08:01:00Z","type":"user","content":"改用 LRU 实现"}`,
		`{"$set":{"lastUpdated":"2026-05-03T09:00:00Z"}}`,
	}, "\n") + "\n"
	mustWriteFile(t, filepath.Join(projDir, "chats", "session-2026-05-03.jsonl"), jsonl)

	metas := scanGemini(env)
	if len(metas) != 1 {
		t.Fatalf("期望 1 条 Gemini 会话（旧 json 应去重），实际 %d", len(metas))
	}
	meta := metas[0]
	if meta.ProjectDir != "D:/code/gemini-app" {
		t.Fatalf(".project_root 未读取: %q", meta.ProjectDir)
	}
	if meta.ResumeCommand != "gemini --resume gem-sess-1" {
		t.Fatalf("ResumeCommand 错误: %q", meta.ResumeCommand)
	}

	detail, err := LoadDetail(meta)
	if err != nil {
		t.Fatalf("LoadDetail 失败: %v", err)
	}
	if len(detail.Messages) != 3 {
		t.Fatalf("$rewindTo 回放后期望 3 条消息，实际 %d: %+v", len(detail.Messages), detail.Messages)
	}
	if !strings.Contains(detail.Messages[1].PlainText, "最终结论") {
		t.Fatalf("同 id 原位覆写未生效: %q", detail.Messages[1].PlainText)
	}
	if detail.Messages[1].Blocks[0].Type != BlockThinking || detail.Messages[1].Blocks[0].Summary != "定位热路径" {
		t.Fatalf("Gemini thoughts 未正确解析: %+v", detail.Messages[1].Blocks[0])
	}
	if detail.Messages[2].PlainText != "改用 LRU 实现" {
		t.Fatalf("回退后的新消息异常: %q", detail.Messages[2].PlainText)
	}
	if detail.Meta.TotalInputTokens != 300 || detail.Meta.TotalOutputTokens != 120 {
		t.Fatalf("Gemini tokens 统计错误: in=%d out=%d", detail.Meta.TotalInputTokens, detail.Meta.TotalOutputTokens)
	}
}

func TestGrokScanAndLoad(t *testing.T) {
	env := makeTestEnv(t)
	sessDir := env.JoinHome(".grok", "archived_sessions", "proj-a", "grok-sess-99")
	mustWriteFile(t, filepath.Join(sessDir, "summary.json"), `{
		"info":{"id":"grok-sess-99","cwd":"D:/code/grok-app"},
		"generated_title":"清理系统日志",
		"session_summary":"释放了磁盘空间",
		"created_at":"2026-05-04T10:00:00Z",
		"last_active_at":"2026-05-04T10:05:00Z"
	}`)
	mustWriteFile(t, filepath.Join(sessDir, "chat_history.jsonl"), strings.Join([]string{
		`{"type":"system","content":"You are Grok."}`,
		`{"type":"user","content":"请清理临时日志"}`,
		`{"type":"reasoning","summary":[{"type":"summary_text","text":"internal"}]}`,
		`{"type":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"run_terminal_cmd","arguments":"{\"command\":\"rm -rf /tmp/demo\"}"}}]}`,
		`{"type":"tool","tool_call_id":"call_1","content":"done"}`,
		`{"type":"assistant","content":"已清理完成。"}`,
	}, "\n")+"\n")

	metas := scanGrok(env)
	if len(metas) != 1 {
		t.Fatalf("期望 1 条 Grok 会话，实际 %d", len(metas))
	}
	if metas[0].ResumeCommand != "grok --resume grok-sess-99" {
		t.Fatalf("ResumeCommand 错误: %q", metas[0].ResumeCommand)
	}

	detail, err := LoadDetail(metas[0])
	if err != nil {
		t.Fatalf("LoadDetail 失败: %v", err)
	}
	if len(detail.Messages) != 5 {
		t.Fatalf("期望 5 条消息（跳过 reasoning），实际 %d", len(detail.Messages))
	}
	if !detail.Messages[0].Injected {
		t.Fatalf("system 消息应标记为 Injected")
	}
	if detail.Messages[2].Blocks[0].Type != BlockToolCall || detail.Messages[2].Blocks[0].ToolKind != ToolShell {
		t.Fatalf("Grok tool_calls 解析异常: %+v", detail.Messages[2].Blocks[0])
	}
}

func TestOpenCodeSQLiteV1AndV2(t *testing.T) {
	// 1. 测试 V1 schema
	t.Run("V1", func(t *testing.T) {
		env := makeTestEnv(t)
		dbPath := env.JoinXDGData("opencode", "opencode.db")
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		db, err := sql.Open("sqlite3", dbPath)
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		stmts := []string{
			`CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_created INTEGER, time_updated INTEGER);`,
			`CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT);`,
			`CREATE TABLE part (id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, time_created INTEGER, data TEXT);`,
			`INSERT INTO session VALUES ('ses_v1_001', 'V1 排查构建失败', 'D:/code/oc1', 1715000000000, 1715000060000);`,
			`INSERT INTO message VALUES ('m1', 'ses_v1_001', 1715000001000, '{"role":"user"}');`,
			`INSERT INTO part VALUES ('p1', 'ses_v1_001', 'm1', 1715000001000, '{"type":"text","text":"为什么编译失败？"}');`,
			`INSERT INTO message VALUES ('m2', 'ses_v1_001', 1715000002000, '{"role":"assistant","providerID":"anthropic","modelID":"claude-sonnet-4-6","tokens":{"input":210,"output":95},"cost":0.012}');`,
			`INSERT INTO part VALUES ('p2', 'ses_v1_001', 'm2', 1715000002000, '{"type":"reasoning","text":"检查 go.mod"}');`,
			`INSERT INTO part VALUES ('p3', 'ses_v1_001', 'm2', 1715000003000, '{"type":"tool","callID":"c1","tool":"bash","state":{"status":"completed","input":{"command":"go test ./..."},"output":"PASS"}}');`,
			`INSERT INTO part VALUES ('p4', 'ses_v1_001', 'm2', 1715000004000, '{"type":"text","text":"缺少依赖已补齐。"}');`,
		}
		for _, st := range stmts {
			if _, err := db.Exec(st); err != nil {
				t.Fatalf("exec V1 sql: %v", err)
			}
		}
		_ = db.Close()

		metas := scanOpenCode(env)
		if len(metas) != 1 || metas[0].Format != "opencode-sqlite-v1" {
			t.Fatalf("OpenCode V1 扫描异常: %+v", metas)
		}
		if metas[0].ResumeCommand != "opencode -s ses_v1_001" {
			t.Fatalf("ResumeCommand 错误: %q", metas[0].ResumeCommand)
		}

		detail, err := LoadDetail(metas[0])
		if err != nil {
			t.Fatalf("LoadDetail V1 失败: %v", err)
		}
		if len(detail.Messages) != 2 {
			t.Fatalf("V1 期望 2 条消息，实际 %d", len(detail.Messages))
		}
		if detail.Meta.TotalInputTokens != 210 || detail.Meta.TotalOutputTokens != 95 {
			t.Fatalf("V1 Token 统计错误: %+v", detail.Meta)
		}
	})

	// 2. 测试 V2 schema（含 session_part）
	t.Run("V2", func(t *testing.T) {
		env := makeTestEnv(t)
		dbPath := env.JoinXDGData("opencode", "opencode.db")
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		db, err := sql.Open("sqlite3", dbPath)
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		stmts := []string{
			`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_created INTEGER, time_updated INTEGER);`,
			`CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, seq INTEGER, type TEXT, time_created INTEGER, time_updated INTEGER, data TEXT);`,
			`CREATE TABLE session_part (session_id TEXT, message_id TEXT, ordinal INTEGER, type TEXT, data TEXT);`,
			`INSERT INTO session_v2 VALUES ('ses_v2_002', 'V2 新版会话', 'D:/code/oc2', 1716000000000, 1716000010000);`,
			`INSERT INTO session_message VALUES ('sm1', 'ses_v2_002', 1, 'user', 1716000001000, 1716000001000, '{"text":"帮我写一个 HTTP 中间件"}');`,
			`INSERT INTO session_message VALUES ('sm2', 'ses_v2_002', 2, 'assistant', 1716000002000, 1716000050000, '{"modelId":"gpt-5.3","tokens":{"input":400,"output":220},"content":[]}');`,
			`INSERT INTO session_part VALUES ('ses_v2_002', 'sm2', 0, 'text', '{"text":"这是带超时控制的中间件实现。"}');`,
		}
		for _, st := range stmts {
			if _, err := db.Exec(st); err != nil {
				t.Fatalf("exec V2 sql: %v", err)
			}
		}
		_ = db.Close()

		metas := scanOpenCode(env)
		if len(metas) != 1 || metas[0].Format != "opencode-sqlite-v2" {
			t.Fatalf("OpenCode V2 扫描异常: %+v", metas)
		}
		if metas[0].LastActiveAt != 1716000050000 {
			t.Fatalf("V2 last_active_at 应取消息最新时间，实际 %d", metas[0].LastActiveAt)
		}

		detail, err := LoadDetail(metas[0])
		if err != nil {
			t.Fatalf("LoadDetail V2 失败: %v", err)
		}
		if len(detail.Messages) != 2 || !strings.Contains(detail.Messages[1].PlainText, "超时控制") {
			t.Fatalf("V2 session_part 解析失败: %+v", detail.Messages)
		}
	})
}

func TestKiroAndAntigravityScanAndLoad(t *testing.T) {
	env := makeTestEnv(t)

	// Kiro CLI JSON 会话
	mustWriteFile(t, env.JoinHome(".kiro", "sessions", "cli", "kiro-cli-1.json"), `{
		"sessionId":"kiro-cli-1",
		"title":"Kiro 架构梳理",
		"cwd":"D:/code/kiro-proj",
		"createdAt":"2026-05-05T10:00:00Z",
		"updatedAt":"2026-05-05T10:10:00Z",
		"messages":[
			{"role":"user","content":"梳理项目模块依赖"},
			{"role":"assistant","model":"claude-sonnet-4","content":[{"type":"text","text":"核心分为三层：配置、会话与网关。"}]}
		]
	}`)

	// Kiro IDE globalStorage 会话
	mustWriteFile(t, env.JoinAppData("Kiro", "User", "globalStorage", "kiro.kiroagent", "workspace-sessions", "ws1", "exec-9.chat"), `{
		"executionId":"kiro-ide-9",
		"workspaceDirectory":"D:/code/kiro-ide",
		"chat":[
			{"role":"human","content":"生成单元测试"},
			{"role":"bot","content":"已补充覆盖边界条件。"}
		]
	}`)

	kiroMetas := scanKiro(env)
	if len(kiroMetas) != 2 {
		t.Fatalf("期望 2 条 Kiro 会话（CLI + IDE），实际 %d", len(kiroMetas))
	}
	for _, m := range kiroMetas {
		d, err := LoadDetail(m)
		if err != nil || len(d.Messages) != 2 {
			t.Fatalf("加载 Kiro 会话 %s 失败: err=%v count=%d", m.SessionID, err, len(d.Messages))
		}
	}

	// Antigravity CLI transcript.jsonl（含 step_index 覆盖写与工具结果配对）
	agyLog := env.JoinHome(".gemini", "antigravity-cli", "brain", "agy-conv-42", ".system_generated", "logs", "transcript.jsonl")
	mustWriteFile(t, agyLog, strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","timestamp":"2026-05-06T08:00:00Z","content":"<USER_REQUEST>检查构建脚本</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","timestamp":"2026-05-06T08:00:02Z","model":"gemini-2.5-pro","thinking":"读取 build.ps1","content":"先查看脚本内容","tool_calls":[{"id":"tc_a1","name":"read_file","args":{"Path":"scripts/build.ps1"}}],"input_tokens":180,"output_tokens":75}`,
		`{"step_index":2,"type":"GENERIC","status":"RUNNING","timestamp":"2026-05-06T08:00:03Z","content":"reading..."}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","timestamp":"2026-05-06T08:00:04Z","content":"go build ./app"}`,
	}, "\n")+"\n")

	agyMetas := scanAntigravity(env)
	if len(agyMetas) != 1 {
		t.Fatalf("期望 1 条 Antigravity 会话，实际 %d", len(agyMetas))
	}
	if agyMetas[0].Title != "检查构建脚本" || agyMetas[0].ResumeCommand != "agy --conversation=agy-conv-42" {
		t.Fatalf("Antigravity 元数据异常: %+v", agyMetas[0])
	}
	agyDetail, err := LoadDetail(agyMetas[0])
	if err != nil {
		t.Fatalf("LoadDetail Antigravity 失败: %v", err)
	}
	if len(agyDetail.Messages) != 3 {
		t.Fatalf("Antigravity 期望 3 条消息（step_index=2 去重覆盖），实际 %d", len(agyDetail.Messages))
	}
	if agyDetail.Messages[2].Role != "tool" || agyDetail.Messages[2].Blocks[0].CallID != "tc_a1" || agyDetail.Messages[2].Blocks[0].Status != "ok" {
		t.Fatalf("Antigravity 工具配对异常: %+v", agyDetail.Messages[2])
	}
}

func TestStoreFTS5GatewayAndExport(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent_deck.db")
	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore 失败: %v", err)
	}
	defer store.Close()

	m1 := SessionMeta{
		Key:          "win:claude:s1",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "win",
		EnvLabel:     "Windows",
		SessionID:    "s1",
		Title:        "修复 SQLite WAL 锁超时",
		Summary:      "增加了 busy_timeout",
		ProjectDir:   "D:/code/agent_deck",
		Model:        "claude-sonnet-4-6",
		CreatedAt:    1715000000000,
		LastActiveAt: 1715000100000,
	}
	m2 := SessionMeta{
		Key:          "wsl:codex:s2",
		AgentID:      "codex",
		AgentName:    "Codex CLI",
		EnvID:        "wsl",
		EnvLabel:     "WSL Ubuntu",
		SessionID:    "s2",
		Title:        "Implement OAuth PKCE flow",
		Summary:      "Added refresh token rotation",
		ProjectDir:   "/home/ssx/oauth-service",
		Model:        "gpt-5.3-codex",
		CreatedAt:    1715000000000,
		LastActiveAt: 1715000200000,
	}

	if err := store.UpsertSessions([]SessionMeta{m1, m2}); err != nil {
		t.Fatalf("UpsertSessions 失败: %v", err)
	}
	if err := store.IndexSessionContent(m1, "配置 PRAGMA busy_timeout(3000) 彻底解决并发写入数据库锁问题"); err != nil {
		t.Fatalf("IndexSessionContent 失败: %v", err)
	}
	if err := store.IndexSessionContent(m2, "OAuth2 PKCE challenge verification and refresh token exchange"); err != nil {
		t.Fatalf("IndexSessionContent 失败: %v", err)
	}

	// 英文 FTS5 检索
	hits, err := store.Search(SearchQuery{Text: "PKCE refresh"})
	if err != nil || len(hits) != 1 || hits[0].Key != m2.Key {
		t.Fatalf("英文 FTS5 检索异常: err=%v hits=%+v", err, hits)
	}

	// 中文子串检索（含连字符特殊符号，确保 FTS5 不报语法错）
	cnHits, err := store.Search(SearchQuery{Text: "并发写入", AgentID: "claude"})
	if err != nil || len(cnHits) != 1 || cnHits[0].Key != m1.Key {
		t.Fatalf("中文检索异常: err=%v hits=%+v", err, cnHits)
	}

	// 特殊字符不崩溃
	if _, err := store.Search(SearchQuery{Text: `foo-bar:baz "unclosed (`}); err != nil {
		t.Fatalf("特殊字符检索不应报错: %v", err)
	}

	// 删除索引
	if err := store.DeleteIndexedSession(m2.Key); err != nil {
		t.Fatalf("DeleteIndexedSession 失败: %v", err)
	}
	afterDel, err := store.Search(SearchQuery{Limit: 10})
	if err != nil || len(afterDel) != 1 || afterDel[0].Key != m1.Key {
		t.Fatalf("删除索引后结果异常: err=%v res=%+v", err, afterDel)
	}

	// 网关日志存取与汇总
	logs := []GatewayLogRow{
		{
			Timestamp: 1715000001000, AgentID: "claude", RouteMode: "direct",
			SourceProtocol: "anthropic", TargetProtocol: "anthropic", UpstreamName: "main-cc",
			RequestModel: "claude-sonnet-4-6", UpstreamModel: "claude-sonnet-4-6",
			StatusCode: 200, LatencyMs: 420, InputTokens: 1000, OutputTokens: 300,
		},
		{
			Timestamp: 1715000002000, AgentID: "codex", RouteMode: "routing",
			SourceProtocol: "openai-responses", TargetProtocol: "openai-responses", UpstreamName: "backup-oa",
			RequestModel: "gpt-5.3", UpstreamModel: "gpt-5.3",
			StatusCode: 502, LatencyMs: 180, InputTokens: 200, OutputTokens: 0, ErrorMsg: "upstream timeout",
		},
	}
	for _, row := range logs {
		if err := store.AppendGatewayLog(row); err != nil {
			t.Fatalf("AppendGatewayLog 失败: %v", err)
		}
	}

	listed, err := store.ListGatewayLogs(10)
	if err != nil || len(listed) != 2 || listed[0].StatusCode != 502 {
		t.Fatalf("ListGatewayLogs 异常: err=%v list=%+v", err, listed)
	}

	stats, err := store.GatewayStats()
	if err != nil {
		t.Fatalf("GatewayStats 失败: %v", err)
	}
	if stats.TotalRequests != 2 || stats.SuccessRequests != 1 || stats.FailedRequests != 1 || stats.TotalInputTokens != 1200 || stats.AvgLatencyMs != 300 {
		t.Fatalf("GatewayStats 数值异常: %+v", stats)
	}

	// Markdown & JSON 导出测试
	detail := SessionDetail{
		Meta: m1,
		Turns: []TurnAnchor{
			{TurnID: "t1", MessageIndex: 0, Title: "排查锁超时", Timestamp: 1715000000000},
		},
		Messages: []SessionMessage{
			{
				ID: "1", TurnID: "t1", Role: "user", Timestamp: 1715000000000,
				Blocks: []SessionBlock{{Type: BlockText, Text: "排查锁超时"}},
			},
			{
				ID: "2", TurnID: "t1", Role: "assistant", Timestamp: 1715000005000,
				Blocks: []SessionBlock{
					{Type: BlockThinking, Summary: "分析 PRAGMA 配置", Text: "检查 WAL 和 busy_timeout"},
					{Type: BlockToolCall, CallID: "c1", ToolName: "Edit", ToolKind: ToolEdit, Title: "index.go", InputPreview: `{"file_path":"index.go"}`, Diff: &DiffSummary{FilePath: "index.go", Added: 3, Removed: 1}},
					{Type: BlockToolResult, CallID: "c1", Status: "ok", OutputPreview: "updated"},
					{Type: BlockText, Text: "已启用 WAL 和 3000ms busy_timeout。"},
				},
				Meta: &MessageMeta{Model: "claude-sonnet-4-6", InputTokens: 500, OutputTokens: 120},
			},
		},
	}

	md := ExportMarkdown(detail)
	for _, want := range []string{"# 修复 SQLite WAL 锁超时", "<details>", "思考过程: 分析 PRAGMA 配置", "**[ToolCall · edit]** `Edit`", "+3 / -1", "```json", "已启用 WAL"} {
		if !strings.Contains(md, want) {
			t.Fatalf("ExportMarkdown 缺少关键片段 %q:\n%s", want, md)
		}
	}

	jsonBytes, err := ExportJSON(detail)
	if err != nil {
		t.Fatalf("ExportJSON 失败: %v", err)
	}
	var roundTrip SessionDetail
	if err := json.Unmarshal(jsonBytes, &roundTrip); err != nil || roundTrip.Meta.Key != m1.Key || len(roundTrip.Messages) != 2 {
		t.Fatalf("ExportJSON 往返校验失败: err=%v rt=%+v", err, roundTrip)
	}
}

func TestScanAllAndDeleteSafety(t *testing.T) {
	env := makeTestEnv(t)
	claudeFile := env.JoinHome(".claude", "projects", "proj", "s-del.jsonl")
	mustWriteFile(t, claudeFile, `{"sessionId":"s-del","type":"user","timestamp":"2026-05-01T12:00:00Z","message":{"role":"user","content":"hello claude"}}`+"\n")
	mustWriteFile(t, env.JoinHome(".codex", "sessions", "2026", "s-codex.jsonl"), `{"timestamp":"2026-05-02T12:00:00Z","type":"session_meta","payload":{"id":"s-codex","cwd":"/demo"}}`+"\n")

	all := ScanAll([]envscan.Environment{env})
	if len(all) != 2 {
		t.Fatalf("ScanAll 期望 2 条，实际 %d", len(all))
	}
	// 按 LastActiveAt 降序：Codex (May 2) 应排在 Claude (May 1) 前面
	if all[0].AgentID != "codex" || all[1].AgentID != "claude" {
		t.Fatalf("ScanAll 排序错误: %+v", all)
	}

	// 拒绝删除越界路径
	outside := filepath.Join(t.TempDir(), "secret.txt")
	mustWriteFile(t, outside, "do not delete")
	if err := DeleteSession(SessionMeta{AgentID: "claude", SessionID: "x", SourcePath: outside}); err == nil {
		t.Fatalf("越界路径本应被拒绝删除")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("越界文件不应被删除: %v", err)
	}

	// 允许删除合法目录内的会话文件
	if err := DeleteSession(all[1]); err != nil {
		t.Fatalf("合法 Claude 会话删除失败: %v", err)
	}
	if _, err := os.Stat(claudeFile); !os.IsNotExist(err) {
		t.Fatalf("合法会话文件删除后仍存在")
	}
}

func TestCursorScanAndLoad(t *testing.T) {
	env := makeTestEnv(t)

	// 1. Cursor CLI store.db
	storeDBPath := env.JoinHome(".cursor", "chats", "hash1", "cur-cli-1", "store.db")
	if err := os.MkdirAll(filepath.Dir(storeDBPath), 0o755); err != nil {
		t.Fatalf("mkdir store.db dir: %v", err)
	}
	db, err := sql.Open("sqlite3", storeDBPath)
	if err != nil {
		t.Fatalf("open cursor store.db: %v", err)
	}
	for _, st := range []string{
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT);`,
		`CREATE TABLE blobs (id TEXT PRIMARY KEY, data BLOB);`,
		`INSERT INTO meta VALUES ('0', '{"agentId":"cur-cli-1","name":"Cursor CLI 会话","createdAt":1717000000000}');`,
		`INSERT INTO blobs VALUES ('b1', '{"role":"user","content":"解释一下竞态检测"}');`,
		`INSERT INTO blobs VALUES ('b2', '{"role":"assistant","content":"使用 go test -race 检测数据竞争。"}');`,
	} {
		if _, err := db.Exec(st); err != nil {
			t.Fatalf("exec store.db sql: %v", err)
		}
	}
	_ = db.Close()

	// 2. Cursor IDE state.vscdb (cursorDiskKV)
	vscdbPath := env.JoinAppData("Cursor", "User", "globalStorage", "state.vscdb")
	if err := os.MkdirAll(filepath.Dir(vscdbPath), 0o755); err != nil {
		t.Fatalf("mkdir vscdb dir: %v", err)
	}
	vdb, err := sql.Open("sqlite3", vscdbPath)
	if err != nil {
		t.Fatalf("open state.vscdb: %v", err)
	}
	for _, st := range []string{
		`CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB);`,
		`INSERT INTO cursorDiskKV VALUES ('composerData:comp-1', '{"composerId":"comp-1","name":"Cursor IDE 讨论","createdAt":1717000001000,"lastUpdatedAt":1717000020000,"fullConversationHeadersOnly":[{"bubbleId":"bb1"},{"bubbleId":"bb2"}]}');`,
		`INSERT INTO cursorDiskKV VALUES ('bubbleId:comp-1:bb1', '{"type":1,"text":"帮我优化 SQL 索引"}');`,
		`INSERT INTO cursorDiskKV VALUES ('bubbleId:comp-1:bb2', '{"type":2,"text":"建议在 last_active_at 上建联合索引。"}');`,
	} {
		if _, err := vdb.Exec(st); err != nil {
			t.Fatalf("exec state.vscdb sql: %v", err)
		}
	}
	_ = vdb.Close()

	// 3. agent-transcripts
	mustWriteFile(t, env.JoinHome(".cursor", "projects", "demo-slug", "agent-transcripts", "tr-1.jsonl"),
		`{"role":"user","message":{"content":[{"type":"text","text":"查看 transcript"}]}}`+"\n"+
			`{"role":"assistant","message":{"content":[{"type":"text","text":"transcript 已解析"}]}}`+"\n")

	metas := scanCursor(env)
	if len(metas) != 3 {
		t.Fatalf("期望 3 条 Cursor 会话（store.db + state.vscdb + transcript），实际 %d", len(metas))
	}
	for _, m := range metas {
		detail, err := LoadDetail(m)
		if err != nil || len(detail.Messages) != 2 {
			t.Fatalf("加载 Cursor 会话 %s 失败: err=%v count=%d", m.SessionID, err, len(detail.Messages))
		}
	}
}

func TestIncrementalScanCacheAndSQLiteSync(t *testing.T) {
	env := makeTestEnv(t)
	cFile := env.JoinHome(".claude", "projects", "proj", "inc-1.jsonl")
	xFile := env.JoinHome(".codex", "sessions", "2026", "inc-2.jsonl")
	mustWriteFile(t, cFile, `{"sessionId":"inc-1","type":"user","timestamp":"2026-05-01T12:00:00Z","message":{"role":"user","content":"initial claude"}}`+"\n")
	mustWriteFile(t, xFile, `{"timestamp":"2026-05-02T12:00:00Z","type":"session_meta","payload":{"id":"inc-2","cwd":"/demo"}}`+"\n")

	store, err := OpenStore(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 1. 首次冷扫描并入库
	first := ScanAllWithCache([]envscan.Environment{env}, nil)
	if len(first) != 2 {
		t.Fatalf("expected 2 sessions on cold scan, got %d", len(first))
	}
	up, del, err := store.SyncSessionsIncremental(first)
	if err != nil || up != 2 || del != 0 {
		t.Fatalf("expected initial sync up=2 del=0, got up=%d del=%d err=%v", up, del, err)
	}

	// 2. 热启动从 SQLite 载入并增量扫描：零变更应 0 次写入，且命中缓存
	loaded, err := store.LoadAllSessions()
	if err != nil || len(loaded) != 2 {
		t.Fatalf("expected 2 loaded cached sessions, got %d err=%v", len(loaded), err)
	}
	// 故意修改内存缓存标题作为哨兵，验证未变文件直接命中缓存而未重读磁盘
	for i := range loaded {
		if loaded[i].SessionID == "inc-1" {
			loaded[i].Title = "CACHED_SENTINEL_TITLE"
		}
	}
	second := ScanAllWithCache([]envscan.Environment{env}, loaded)
	hitSentinel := false
	for _, m := range second {
		if m.SessionID == "inc-1" && m.Title == "CACHED_SENTINEL_TITLE" {
			hitSentinel = true
		}
	}
	if !hitSentinel {
		t.Fatalf("expected unchanged file to hit mtime+size scan cache without re-reading disk")
	}

	// 3. 删除其中一个会话，验证 SyncSessionsIncremental 自动清理已删除记录
	if err := os.Remove(xFile); err != nil {
		t.Fatal(err)
	}
	third := ScanAllWithCache([]envscan.Environment{env}, first)
	if len(third) != 1 {
		t.Fatalf("expected 1 session after delete, got %d", len(third))
	}
	up2, del2, err := store.SyncSessionsIncremental(third)
	if err != nil || up2 != 0 || del2 != 1 {
		t.Fatalf("expected incremental delete up=0 del=1, got up=%d del=%d err=%v", up2, del2, err)
	}
}
