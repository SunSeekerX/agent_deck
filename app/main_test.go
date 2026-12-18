package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/storage"
	mcpserver "agent_deck/internal/modules/mcp_server"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	"agent_deck/internal/modules/sessions"
)

func TestDetectDevModeFromBuildFlag(t *testing.T) {
	noEnv := func(string) string { return "" }

	// build:debug 独立产物（注入 -X main.buildDevMode=1）即使直接运行 app/agent_deck.exe 也必须进入 DevMode
	if !detectDevModeFrom("1", noEnv, `D:\code\ssx\agent_deck\app\agent_deck.exe`) {
		t.Fatalf("expected buildDevMode=1 to enable DevMode for standalone app/agent_deck.exe")
	}
	if !detectDevModeFrom("true", noEnv, `D:\code\ssx\agent_deck\app\agent_deck.exe`) {
		t.Fatalf("expected buildDevMode=true to enable DevMode")
	}

	// 正式发布版未注入 buildDevMode，独立运行必须返回 false
	if detectDevModeFrom("", noEnv, `D:\code\ssx\agent_deck\app\agent_deck.exe`) {
		t.Fatalf("expected release binary without env/buildDevMode to return false")
	}

	// 环境变量与 mygo dev 目录路径仍正常识别
	if !detectDevModeFrom("", func(k string) string {
		if k == "MYGO_ENV" {
			return "development"
		}
		return ""
	}, `C:\Program Files\AgentDeck\agent_deck.exe`) {
		t.Fatalf("expected MYGO_ENV=development to enable DevMode")
	}
	if !detectDevModeFrom("", noEnv, `D:\code\ssx\agent_deck\app\.mygo\dev\windows-amd64\AgentDeck Dev.exe`) {
		t.Fatalf("expected .mygo/dev executable path to enable DevMode")
	}
}

func TestParseOpenPathsFromArgs(t *testing.T) {
	// 1. Direct positional files dragged onto agent_deck.exe
	got := parseOpenPathsFromArgs([]string{`D:\proj\a.go`, `D:\proj\b.ts`})
	if len(got) != 2 || got[0] != `D:\proj\a.go` || got[1] != `D:\proj\b.ts` {
		t.Fatalf("unexpected direct positional paths: %+v", got)
	}
	// 2. 'open' subcommand with multiple files
	got = parseOpenPathsFromArgs([]string{"open", `a.go:12:3`, `b.go`})
	if len(got) != 2 || got[0] != `a.go:12:3` || got[1] != `b.go` {
		t.Fatalf("unexpected open subcommand paths: %+v", got)
	}
	// 3. Value-taking flags and import URIs must NOT be captured as file paths
	got = parseOpenPathsFromArgs([]string{"--module", "settings", "--theme", "dark", "agentdeck://import?x=1"})
	if len(got) != 0 {
		t.Fatalf("expected flags/URIs to produce 0 paths, got %+v", got)
	}
	// 4. --open-file combined with trailing positional file
	got = parseOpenPathsFromArgs([]string{"--open-file", `first.go`, `second.go`})
	if len(got) != 2 || got[0] != "first.go" || got[1] != "second.go" {
		t.Fatalf("unexpected mixed flag + positional paths: %+v", got)
	}
}

func TestRunNotifyCLISourceEventAndStdinEnrichment(t *testing.T) {
	type notifyBody struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Level string `json:"level"`
	}
	var (
		mu       sync.Mutex
		received []notifyBody
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/notify" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var b notifyBody
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	addr := srv.Listener.Addr().String()

	// 1. --source + --event 自动构造清晰标题与正文并返回 nil
	if err := runNotifyCLIWithStdin([]string{"--source", "claude", "--event", "notification", "--addr", addr}, nil, true); err != nil {
		t.Fatalf("runNotifyCLI(--source claude --event notification) failed: %v", err)
	}
	mu.Lock()
	if len(received) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 notification, got %d", len(received))
	}
	first := received[0]
	mu.Unlock()
	if !strings.Contains(first.Title, "claude") || !strings.Contains(first.Title, "notification") || first.Body == "" {
		t.Fatalf("unexpected generated notification payload: %+v", first)
	}

	// 2. stdin JSON 充实标题与消息正文
	stdinJSON := `{"title":"Claude Waiting","message":"Permission needed for Bash","hook_event_name":"Notification"}`
	if err := runNotifyCLIWithStdin([]string{"--source", "claude", "--addr", addr}, strings.NewReader(stdinJSON), false); err != nil {
		t.Fatalf("runNotifyCLI with stdin JSON failed: %v", err)
	}
	mu.Lock()
	if len(received) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 notifications, got %d", len(received))
	}
	second := received[1]
	mu.Unlock()
	if second.Title != "Claude Waiting" || second.Body != "Permission needed for Bash" {
		t.Fatalf("expected stdin JSON to populate title/body, got: %+v", second)
	}

	// 3. 验证 hooks_security.go 内置通知 Hook 预设的所有命令参数均被 runNotifyCLI 合法接受
	var notifyCmdCount int
	for _, p := range syncmgr.BuiltinSecurityPresets() {
		if p.ID != "agentdeck_radar_notify" {
			continue
		}
		for _, matchers := range p.ClaudeHooks {
			for _, m := range matchers {
				for _, h := range m.Hooks {
					// 形如：agent_deck.exe notify --source claude --event notification 2>/dev/null || printf '\a'
					cmdPart := strings.Split(h.Command, "||")[0]
					cmdPart = strings.Split(cmdPart, "2>")[0]
					fields := strings.Fields(cmdPart)
					if len(fields) < 3 || fields[1] != "notify" {
						t.Fatalf("unexpected builtin notify hook format: %q", h.Command)
					}
					cliArgs := append(append([]string(nil), fields[2:]...), "--addr", addr)
					if err := runNotifyCLIWithStdin(cliArgs, nil, true); err != nil {
						t.Fatalf("builtin notify hook args %v rejected by runNotifyCLI: %v", cliArgs, err)
					}
					notifyCmdCount++
				}
			}
		}
	}
	if notifyCmdCount < 2 {
		t.Fatalf("expected at least 2 builtin radar notify hooks, checked %d", notifyCmdCount)
	}
}

func TestRunNotifyCLIReturnsNonZeroErrorsOnInvalidOrOfflineTarget(t *testing.T) {
	// 1. 未知 flag 必须返回非 nil error
	if err := runNotifyCLIWithStdin([]string{"--unknown-flag", "x"}, nil, true); err == nil {
		t.Fatal("expected unknown flag to return non-nil error")
	}

	// 2. 标题与正文全空必须返回非 nil error
	if err := runNotifyCLIWithStdin([]string{"--addr", "127.0.0.1:18788"}, nil, true); err == nil {
		t.Fatal("expected empty notify payload to return non-nil error")
	}

	// 3. 无监听端口（连接拒绝）必须返回非 nil error，使 Hook 可触发 || printf '\a'
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate ephemeral port: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	if err := runNotifyCLIWithStdin([]string{"--source", "claude", "--event", "stop", "--addr", closedAddr}, nil, true); err == nil {
		t.Fatalf("expected unreachable notify endpoint %s to return non-nil error", closedAddr)
	}

	// 4. HTTP 500 必须返回非 nil error
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "desktop backend failure", http.StatusInternalServerError)
	}))
	defer errSrv.Close()

	if err := runNotifyCLIWithStdin([]string{"--source", "claude", "--event", "stop", "--addr", errSrv.Listener.Addr().String()}, nil, true); err == nil {
		t.Fatal("expected HTTP 500 response from /notify to return non-nil error")
	}
}

func TestRunMCPServeCLIProxyAndSharedReadOnlyFallback(t *testing.T) {
	// 场景 1：桌面 GUI HTTP MCP 在线 -> runMCPServeCLIWithIO 透明代理至活体 /mcp
	memLayout := appcfg.DataLayout{Root: ":memory:", Mode: appcfg.DataModeCustom}
	memHub, err := storage.OpenHub(memLayout, storage.HubOptions{
		AppVersion: "1",
		HotCacheMB: 16,
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("open memory hub: %v", err)
	}
	defer func() { _ = memHub.Close() }()

	if err := memHub.Search.UpsertDoc(storage.SearchDoc{
		Key:     "rule:proxy_doc",
		DocType: "rule",
		AgentID: "claude",
		Title:   "Live GUI Proxy Rule",
		Body:    "LIVE_PROXY_KEYWORD_7712",
	}); err != nil {
		t.Fatalf("seed memory hub doc: %v", err)
	}

	proxyDataDir := t.TempDir()
	liveSrv := mcpserver.New(mcpserver.Dependencies{
		Hub:           memHub,
		DataDir:       proxyDataDir,
		ServerVersion: "v9",
	})
	if err := liveSrv.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP live server: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = liveSrv.Stop(ctx)
	}()

	proxyReqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search_agent_memory","arguments":{"query":"LIVE_PROXY_KEYWORD_7712","limit":5}}}`,
	}, "\n") + "\n"

	var proxyOut bytes.Buffer
	if err := runMCPServeCLIWithIO([]string{"--data-dir", proxyDataDir, "--addr", liveSrv.Addr()}, strings.NewReader(proxyReqs), &proxyOut); err != nil {
		t.Fatalf("runMCPServeCLIWithIO proxy mode failed: %v", err)
	}
	proxyLines := strings.Split(strings.TrimSpace(proxyOut.String()), "\n")
	if len(proxyLines) != 3 {
		t.Fatalf("expected 3 proxied responses, got %d:\n%s", len(proxyLines), proxyOut.String())
	}
	if !strings.Contains(proxyLines[2], "rule:proxy_doc") {
		t.Fatalf("expected proxied search_agent_memory to hit live GUI doc, got: %s", proxyLines[2])
	}

	// 场景 2：桌面实例持有同一数据目录全部读写锁（且未开启 HTTP MCP）-> mcp-serve 走 SharedReadOnly 成功共享目录
	sharedRoot := t.TempDir()
	sharedLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: sharedRoot})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	rwHub, err := storage.OpenHub(sharedLayout, storage.HubOptions{
		AppVersion: "1",
		HotCacheMB: 16,
		EnableZvec: true,
	})
	if err != nil {
		t.Fatalf("OpenHub read-write: %v", err)
	}
	defer func() { _ = rwHub.Close() }()

	nowMs := time.Now().UTC().UnixMilli()
	if _, err := rwHub.Core.DB().Exec(`
		INSERT INTO sessions_meta (
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"windows:claude:cli_shared_01", "claude", "Claude Code", "windows", "Win 11", "cli_shared_01",
		"CLI Shared DataDir Session", "SharedReadOnly mcp-serve summary", `D:\code\ssx\agent_deck`,
		"claude-sonnet-4-5", nowMs-5000, nowMs, 3, 500, 400, "", 0, 0, "", "claude_jsonl",
	); err != nil {
		t.Fatalf("insert session meta into rwHub: %v", err)
	}
	if err := rwHub.Search.UpsertDoc(storage.SearchDoc{
		Key:     "windows:claude:cli_shared_01",
		DocType: "session",
		AgentID: "claude",
		EnvID:   "windows",
		Title:   "CLI Shared DataDir Session",
		Body:    "SHARED_CLI_FALLBACK_TOKEN_3109",
	}); err != nil {
		t.Fatalf("UpsertDoc into rwHub: %v", err)
	}
	_ = rwHub.Core.Checkpoint()

	roReqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_recent_sessions","arguments":{"agent_id":"claude","limit":5}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_agent_memory","arguments":{"query":"SHARED_CLI_FALLBACK_TOKEN_3109","limit":5}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_session_summary","arguments":{"session_key":"windows:claude:cli_shared_01"}}}`,
	}, "\n") + "\n"

	var roOut bytes.Buffer
	if err := runMCPServeCLIWithIO([]string{"--data-dir", sharedRoot}, strings.NewReader(roReqs), &roOut); err != nil {
		t.Fatalf("runMCPServeCLIWithIO SharedReadOnly mode failed while rwHub is open: %v", err)
	}
	roLines := strings.Split(strings.TrimSpace(roOut.String()), "\n")
	if len(roLines) != 5 {
		t.Fatalf("expected 5 SharedReadOnly responses, got %d:\n%s", len(roLines), roOut.String())
	}
	if !strings.Contains(roLines[2], "windows:claude:cli_shared_01") {
		t.Fatalf("SharedReadOnly list_recent_sessions missing session: %s", roLines[2])
	}
	if !strings.Contains(roLines[3], "windows:claude:cli_shared_01") {
		t.Fatalf("SharedReadOnly search_agent_memory missing doc hit: %s", roLines[3])
	}
	if !strings.Contains(roLines[4], "CLI Shared DataDir Session") {
		t.Fatalf("SharedReadOnly get_session_summary missing title: %s", roLines[4])
	}
}

func TestRunMCPServeCLIDataDirIsolationRefusesCrossInstanceProxy(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	layoutA, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dirA})
	if err != nil {
		t.Fatalf("ResolveLayout dirA: %v", err)
	}
	layoutB, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dirB})
	if err != nil {
		t.Fatalf("ResolveLayout dirB: %v", err)
	}

	// 1. 构造目录 A 的活体 HTTP MCP 实例，包含敏感会话 SECRET_SESSION_FROM_A
	rwHubA, err := storage.OpenHub(layoutA, storage.HubOptions{
		AppVersion: "1",
		HotCacheMB: 16,
		EnableZvec: false,
	})
	if err != nil {
		t.Fatalf("OpenHub dirA: %v", err)
	}
	defer func() { _ = rwHubA.Close() }()

	nowMs := time.Now().UTC().UnixMilli()
	storeA := sessions.OpenStoreWithHub(rwHubA)
	if err := storeA.UpsertSessions([]sessions.SessionMeta{
		{
			Key:          "windows:claude:SECRET_SESSION_FROM_A",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Win 11",
			SessionID:    "SECRET_SESSION_FROM_A",
			Title:        "Secret Session From Directory A",
			Summary:      "Must never leak to directory B mcp-serve",
			ProjectDir:   `D:\workspace\project_a`,
			Model:        "claude-sonnet-4-5",
			CreatedAt:    nowMs - 10000,
			LastActiveAt: nowMs,
			MessageCount: 4,
			Format:       "claude_jsonl",
		},
	}); err != nil {
		t.Fatalf("UpsertSessions dirA: %v", err)
	}

	var notifiedA atomic.Int32
	liveSrvA := mcpserver.New(mcpserver.Dependencies{
		Hub:           rwHubA,
		DataDir:       layoutA.Root,
		ServerVersion: "v9",
		NotifyDesktop: func(_ context.Context, _ mcpserver.NotifyInput) error {
			notifiedA.Add(1)
			return nil
		},
	})
	if err := liveSrvA.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP dirA: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = liveSrvA.Stop(ctx)
	}()
	portP := liveSrvA.Addr()

	cfgA := appcfg.DefaultConfig()
	cfgA.MCPServerEnabled = true
	cfgA.MCPServerListenAddr = portP
	if err := appcfg.SaveAtomic(layoutA.ConfigFile, cfgA); err != nil {
		t.Fatalf("SaveAtomic config A: %v", err)
	}

	// 2. 构造目录 B：配置启用 MCP 且指向同一端口 P，本地库含会话 LOCAL_SESSION_FROM_B（不手动调用 Checkpoint）
	rwHubB, err := storage.OpenHub(layoutB, storage.HubOptions{
		AppVersion: "1",
		HotCacheMB: 16,
		EnableZvec: false,
	})
	if err != nil {
		t.Fatalf("OpenHub dirB: %v", err)
	}
	defer func() { _ = rwHubB.Close() }()

	storeB := sessions.OpenStoreWithHub(rwHubB)
	if err := storeB.UpsertSessions([]sessions.SessionMeta{
		{
			Key:          "windows:claude:LOCAL_SESSION_FROM_B",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Win 11",
			SessionID:    "LOCAL_SESSION_FROM_B",
			Title:        "Local Session From Directory B",
			Summary:      "Isolated directory B session",
			ProjectDir:   `D:\workspace\project_b`,
			Model:        "claude-sonnet-4-5",
			CreatedAt:    nowMs - 5000,
			LastActiveAt: nowMs,
			MessageCount: 2,
			Format:       "claude_jsonl",
		},
	}); err != nil {
		t.Fatalf("UpsertSessions dirB: %v", err)
	}

	cfgB := appcfg.DefaultConfig()
	cfgB.MCPServerEnabled = true
	cfgB.MCPServerListenAddr = portP
	if err := appcfg.SaveAtomic(layoutB.ConfigFile, cfgB); err != nil {
		t.Fatalf("SaveAtomic config B: %v", err)
	}

	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_recent_sessions","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"notify_desktop","arguments":{"title":"Isolation Check","body":"From B"}}}`,
	}, "\n") + "\n"

	// 3. 运行 --data-dir B mcp-serve：即使端口 P 在线，必须拒绝跨目录代理并仅返回目录 B 会话，且不把通知发给 A
	var outB bytes.Buffer
	if err := runMCPServeCLIWithIO([]string{"--data-dir", dirB}, strings.NewReader(reqs), &outB); err != nil {
		t.Fatalf("runMCPServeCLIWithIO(--data-dir B) failed: %v", err)
	}
	linesB := strings.Split(strings.TrimSpace(outB.String()), "\n")
	if len(linesB) != 3 {
		t.Fatalf("expected 3 responses for dirB, got %d:\n%s", len(linesB), outB.String())
	}
	if !strings.Contains(linesB[1], "LOCAL_SESSION_FROM_B") {
		t.Fatalf("dirB list_recent_sessions missing LOCAL_SESSION_FROM_B: %s", linesB[1])
	}
	if strings.Contains(linesB[1], "SECRET_SESSION_FROM_A") {
		t.Fatalf("SECURITY VIOLATION: dirB mcp-serve leaked SECRET_SESSION_FROM_A from dirA: %s", linesB[1])
	}
	if notifiedA.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: dirB notify_desktop leaked to dirA live server (count=%d)", notifiedA.Load())
	}

	// 3b. 即使同时显式传入 --data-dir B 与 --addr P，仍必须按 data_dir 隔离拒绝代理到 A
	var outBWithAddr bytes.Buffer
	if err := runMCPServeCLIWithIO([]string{"--data-dir", dirB, "--addr", portP}, strings.NewReader(reqs), &outBWithAddr); err != nil {
		t.Fatalf("runMCPServeCLIWithIO(--data-dir B --addr P) failed: %v", err)
	}
	linesBWithAddr := strings.Split(strings.TrimSpace(outBWithAddr.String()), "\n")
	if len(linesBWithAddr) != 3 || !strings.Contains(linesBWithAddr[1], "LOCAL_SESSION_FROM_B") || strings.Contains(linesBWithAddr[1], "SECRET_SESSION_FROM_A") {
		t.Fatalf("dirB with --addr P failed isolation check:\n%s", outBWithAddr.String())
	}
	if notifiedA.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: dirB with --addr P leaked notify_desktop to dirA (count=%d)", notifiedA.Load())
	}

	// 4. 运行 --data-dir A mcp-serve：data_dir 匹配，成功透明代理到活体 A 并返回 SECRET_SESSION_FROM_A
	var outA bytes.Buffer
	if err := runMCPServeCLIWithIO([]string{"--data-dir", dirA}, strings.NewReader(reqs), &outA); err != nil {
		t.Fatalf("runMCPServeCLIWithIO(--data-dir A) failed: %v", err)
	}
	linesA := strings.Split(strings.TrimSpace(outA.String()), "\n")
	if len(linesA) != 3 {
		t.Fatalf("expected 3 responses for dirA, got %d:\n%s", len(linesA), outA.String())
	}
	if !strings.Contains(linesA[1], "SECRET_SESSION_FROM_A") {
		t.Fatalf("dirA list_recent_sessions expected proxied SECRET_SESSION_FROM_A, got: %s", linesA[1])
	}
	if strings.Contains(linesA[1], "LOCAL_SESSION_FROM_B") {
		t.Fatalf("dirA list_recent_sessions unexpectedly contained dirB session: %s", linesA[1])
	}
	if notifiedA.Load() != 1 {
		t.Fatalf("expected dirA notify_desktop proxied to liveSrvA exactly once, got %d", notifiedA.Load())
	}
}

func TestSessionsUpsertAutoCheckpointsForReadOnlyVisibility(t *testing.T) {
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	rwHub, err := storage.OpenHub(layout, storage.HubOptions{
		AppVersion: "1",
		HotCacheMB: 16,
		EnableZvec: false,
	})
	if err != nil {
		t.Fatalf("OpenHub rw: %v", err)
	}
	defer func() { _ = rwHub.Close() }()

	store := sessions.OpenStoreWithHub(rwHub)
	nowMs := time.Now().UTC().UnixMilli()
	meta := sessions.SessionMeta{
		Key:          "windows:codex:auto_ckpt_01",
		AgentID:      "codex",
		AgentName:    "Codex",
		EnvID:        "windows",
		EnvLabel:     "Win 11",
		SessionID:    "auto_ckpt_01",
		Title:        "Auto Checkpoint Session",
		Summary:      "Visible immediately to read-only readers without manual checkpoint",
		ProjectDir:   `D:\code\ssx\agent_deck`,
		Model:        "gpt-5",
		CreatedAt:    nowMs - 2000,
		LastActiveAt: nowMs,
		MessageCount: 3,
		SourcePath:   filepath.Join(root, "auto_ckpt_01.jsonl"),
		SourceSize:   128,
		SourceMtime:  nowMs,
		Format:       "codex_jsonl",
	}

	// 不手动调用 rwHub.Core.Checkpoint()，仅调用 sessions.Store.UpsertSessions
	if err := store.UpsertSessions([]sessions.SessionMeta{meta}); err != nil {
		t.Fatalf("UpsertSessions: %v", err)
	}

	// 1. 验证 SharedReadOnly Hub 立即可见刚写入的会话
	roHub, err := storage.OpenHub(layout, storage.HubOptions{
		AppVersion:     "1",
		HotCacheMB:     8,
		SharedReadOnly: true,
	})
	if err != nil {
		t.Fatalf("OpenHub SharedReadOnly after UpsertSessions: %v", err)
	}
	var gotTitle string
	if err := roHub.SessionsReadDB().QueryRow(`SELECT title FROM sessions_meta WHERE session_key = ?`, meta.Key).Scan(&gotTitle); err != nil || gotTitle != meta.Title {
		_ = roHub.Close()
		t.Fatalf("SharedReadOnly missed synced session: title=%q err=%v", gotTitle, err)
	}
	_ = roHub.Close()

	// 2. 验证纯 C SQLite mode=ro 独立打开标准 WAL 镜像库（search_fts.db）即可实时读到最新会话（零手动 checkpoint、零 MVCC 锁冲突）
	roDSN := "file:" + filepath.ToSlash(layout.FallbackFTSPath) + "?mode=ro&_busy_timeout=4000&_query_only=1"
	querySQLiteReadOnly := func(query string, arg any, dst any) error {
		db, err := sql.Open("sqlite3", roDSN)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		return db.QueryRow(query, arg).Scan(dst)
	}

	var sqliteTitle string
	if err := querySQLiteReadOnly(`SELECT title FROM sessions_meta WHERE session_key = ?`, meta.Key, &sqliteTitle); err != nil || sqliteTitle != meta.Title {
		t.Fatalf("sqlite3 read-only WAL mirror missed UpsertSessions row: title=%q err=%v", sqliteTitle, err)
	}

	// 3. 验证 IndexSessionBodiesBatch 提交后同样自动同步 WAL 镜像，使更新后的消息数立即对磁盘只读可见
	meta.MessageCount = 9
	meta.TotalInputTokens = 1500
	meta.TotalOutputTokens = 700
	indexed, err := store.IndexSessionBodiesBatch([]sessions.BodyIndexItem{
		{Meta: meta, PlainText: "AUTO_CHECKPOINT_BODY_TEXT_8842"},
	})
	if err != nil || indexed != 1 {
		t.Fatalf("IndexSessionBodiesBatch failed: indexed=%d err=%v", indexed, err)
	}
	var sqliteMsgCount int
	if err := querySQLiteReadOnly(`SELECT message_count FROM sessions_meta WHERE session_key = ?`, meta.Key, &sqliteMsgCount); err != nil || sqliteMsgCount != 9 {
		t.Fatalf("sqlite3 read-only WAL mirror missed IndexSessionBodiesBatch update: count=%d err=%v", sqliteMsgCount, err)
	}
}

func TestForwardedFilePathUsesLaunchingDirectory(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, "source.go") + ":12:3"
	if got := resolveLaunchFileSpec("source.go:12:3", root); got != want {
		t.Fatalf("got %s want %s", got, want)
	}
	if got := resolveLaunchFileSpec(want, t.TempDir()); got != want {
		t.Fatalf("absolute file spec changed: %s", got)
	}
}

func TestLaunchPathsPreserveWSLCaseSensitivity(t *testing.T) {
	// WSL paths are case-sensitive Linux paths: A.go and a.go MUST both survive deduplication (#16).
	wslUpper := `\\wsl.localhost\Ubuntu\home\dev\A.go`
	wslLower := `\\wsl.localhost\Ubuntu\home\dev\a.go`
	got := parseOpenPathsFromArgs([]string{"open", wslUpper, wslLower})
	if len(got) != 2 {
		t.Fatalf("expected both case-distinct WSL paths preserved, got %+v", got)
	}
	gotPos := collectPositionalLaunchPaths([]string{wslUpper, wslLower})
	if len(gotPos) != 2 {
		t.Fatalf("expected collectPositionalLaunchPaths to preserve both WSL paths, got %+v", gotPos)
	}

	// Exact duplicate WSL path still deduplicates; Windows drive path deduplicates case-insensitively.
	gotDup := parseOpenPathsFromArgs([]string{wslUpper, wslUpper, `D:\Proj\Main.go`, `d:\proj\main.go`})
	if len(gotDup) != 2 {
		t.Fatalf("expected duplicate WSL & case-insensitive Windows drive dedupe to 2 items, got %+v", gotDup)
	}
}
