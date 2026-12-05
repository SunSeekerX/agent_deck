package mcpserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/drivers/sysnet"
)

func TestValidateLoopbackAddr(t *testing.T) {
	allowed := []string{
		"127.0.0.1:18788",
		"127.0.0.1:0",
		"localhost:18788",
		"LOCALHOST:19000",
		"[::1]:18788",
	}
	for _, addr := range allowed {
		if _, err := ValidateLoopbackAddr(addr); err != nil {
			t.Fatalf("expected loopback address %q to be allowed, got error: %v", addr, err)
		}
	}

	rejected := []string{
		"",
		"0.0.0.0:18788",
		"[::]:18788",
		":18788",
		"192.168.1.20:18788",
		"10.0.0.5:18788",
		"example.com:18788",
		"127.0.0.1:70000",
		"127.0.0.1",
	}
	for _, addr := range rejected {
		if got, err := ValidateLoopbackAddr(addr); err == nil {
			t.Fatalf("expected non-loopback/invalid address %q to be rejected, got %q", addr, got)
		}
	}
}

func TestStartHTTPRejectsNonLoopback(t *testing.T) {
	srv := New(Dependencies{ServerVersion: "v1"})
	if err := srv.StartHTTP("0.0.0.0:18788"); err == nil {
		_ = srv.Stop(context.Background())
		t.Fatal("expected StartHTTP(0.0.0.0:18788) to fail with loopback security error")
	}
	if srv.Running() {
		t.Fatal("server should not report Running() after rejected StartHTTP")
	}
}

type testSessionStore struct {
	hub *storage.Hub
}

func (s *testSessionStore) DB() *sql.DB {
	if s == nil || s.hub == nil || s.hub.Core == nil {
		return nil
	}
	return s.hub.Core.DB()
}

func (s *testSessionStore) Search(q model.SearchQuery) ([]model.SessionMeta, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	return queryRecentSessionsFromDB(s.DB(), strings.TrimSpace(q.AgentID), limit)
}

func (s *testSessionStore) LoadDetailCached(meta model.SessionMeta) (model.SessionDetail, error) {
	return model.SessionDetail{
		Meta: meta,
		Messages: []model.SessionMessage{
			{Role: "user", PlainText: "Implement local MCP server and bind to 127.0.0.1 only."},
			{Role: "assistant", PlainText: "Decided to enforce loopback validation in server.go."},
		},
	}, nil
}

func newTestMemoryHubAndStore(t *testing.T) (*storage.Hub, SessionStore, string) {
	t.Helper()
	layout := appcfg.DataLayout{Root: ":memory:", Mode: appcfg.DataModeCustom}
	hub, err := storage.OpenHub(layout, storage.HubOptions{
		AppVersion: "v1",
		HotCacheMB: 16,
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub in-memory failed: %v", err)
	}
	t.Cleanup(func() { _ = hub.Close() })

	store := &testSessionStore{hub: hub}

	tmpDir := t.TempDir()
	sessFile := filepath.Join(tmpDir, "session_mcp.jsonl")
	jsonl := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-04T10:00:00Z","message":{"role":"user","content":"Implement local MCP server and bind to 127.0.0.1 only."}}`,
		`{"type":"assistant","timestamp":"2026-12-04T10:01:00Z","message":{"role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Decided to enforce loopback validation in app/internal/mcpserver/server.go and add stdio support.\nTODO: Add unit tests for non-loopback rejection."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sessFile, []byte(jsonl), 0o600); err != nil {
		t.Fatalf("write temp session file: %v", err)
	}
	info, _ := os.Stat(sessFile)

	sessKey := "windows:claude:sess_mcp_01"
	meta := model.SessionMeta{
		Key:          sessKey,
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "windows",
		EnvLabel:     "Win 11",
		SessionID:    "sess_mcp_01",
		Title:        "Local MCP Server Loopback Design",
		Summary:      "Implement JSON-RPC 2.0 MCP server with loopback security boundary",
		ProjectDir:   `D:\code\ssx\agent_deck`,
		Model:        "claude-sonnet-4-5",
		CreatedAt:    time.Now().Add(-10 * time.Minute).UnixMilli(),
		LastActiveAt: time.Now().Add(-1 * time.Minute).UnixMilli(),
		MessageCount: 2,
		SourcePath:   sessFile,
		SourceSize:   info.Size(),
		SourceMtime:  info.ModTime().UnixMilli(),
		Format:       "claude_jsonl",
	}
	if _, err := hub.Core.DB().Exec(`
		INSERT INTO sessions_meta (
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		meta.Key, meta.AgentID, meta.AgentName, meta.EnvID, meta.EnvLabel, meta.SessionID,
		meta.Title, meta.Summary, meta.ProjectDir, meta.Model, meta.CreatedAt, meta.LastActiveAt,
		meta.MessageCount, meta.TotalInputTokens, meta.TotalOutputTokens,
		meta.SourcePath, meta.SourceSize, meta.SourceMtime, meta.ResumeCommand, meta.Format,
	); err != nil {
		t.Fatalf("insert test session meta failed: %v", err)
	}
	if err := hub.Search.UpsertDocsBatch([]storage.SearchDoc{
		{
			Key:        "rule:windows:claude:claude_md",
			DocType:    "rule",
			AgentID:    "claude",
			EnvID:      "windows",
			Title:      "CLAUDE.md Loopback Security Policy",
			Summary:    "Global rule for AgentDeck security boundaries",
			ProjectDir: `D:\code\ssx\agent_deck`,
			Body:       "Always bind local MCP HTTP endpoints strictly to loopback 127.0.0.1.",
		},
		{
			Key:        "skill:windows:codex:har_debug",
			DocType:    "skill",
			AgentID:    "codex",
			EnvID:      "windows",
			Title:      "HAR Network Replay Skill",
			Summary:    "Export DevNet traces as HAR 1.2 and replay modified HTTP requests",
			ProjectDir: `D:\code\ssx\agent_deck`,
			Body:       "Use ExportHAR with includeSensitive=false before sharing diagnostics.",
		},
	}); err != nil {
		t.Fatalf("UpsertDocsBatch rule/skill failed: %v", err)
	}
	return hub, store, sessKey
}

func TestServeStdioRoundTripAllTools(t *testing.T) {
	hub, store, sessKey := newTestMemoryHubAndStore(t)

	var (
		mu         sync.Mutex
		notified   []NotifyInput
		openedFile []OpenFileInput
	)
	srv := New(Dependencies{
		Hub:   hub,
		Store: store,
		BuildHandoff: func(detail *model.SessionDetail, _, _ string) (any, error) {
			return map[string]any{
				"title":         detail.Meta.Title,
				"sourceAgentId": detail.Meta.AgentID,
				"envId":         detail.Meta.EnvID,
				"projectDir":    detail.Meta.ProjectDir,
				"model":         detail.Meta.Model,
				"goalSummary":   detail.Meta.Summary,
				"markdown":      "# Cross-Agent Session Handoff\n\n- **Title**: " + detail.Meta.Title + "\n",
			}, nil
		},
		ServerVersion: "v9",
		NotifyDesktop: func(_ context.Context, in NotifyInput) error {
			mu.Lock()
			notified = append(notified, in)
			mu.Unlock()
			return nil
		},
		OpenWorkspaceFile: func(_ context.Context, in OpenFileInput) error {
			mu.Lock()
			openedFile = append(openedFile, in)
			mu.Unlock()
			return nil
		},
		ScanPorts: func(_ context.Context, includeWSL bool) ([]sysnet.ListeningPort, error) {
			ports := []sysnet.ListeningPort{
				{Protocol: "tcp", Address: "127.0.0.1", Port: 18788, PID: 1024, ProcessName: "agent_deck.exe", Env: "windows", State: "LISTENING"},
			}
			if includeWSL {
				ports = append(ports, sysnet.ListeningPort{
					Protocol: "tcp", Address: "127.0.0.1", Port: 5173, PID: 2048, ProcessName: "node", Env: "wsl", Distro: "Ubuntu", State: "LISTEN",
				})
			}
			return ports, nil
		},
	})

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_agent_memory","arguments":{"query":"loopback","doc_type":"rule","limit":5}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_recent_sessions","arguments":{"agent_id":"claude","limit":5}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_session_summary","arguments":{"session_key":"` + sessKey + `"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"notify_desktop","arguments":{"title":"Hook Done","body":"Build finished","level":"success"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"open_workspace_file","arguments":{"path":"D:\\code\\ssx\\agent_deck\\app\\main.go","line":42,"col":5}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"list_listening_ports","arguments":{"include_wsl":true}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"unknown/method"}`,
	}

	inBuf := bytes.NewBufferString(strings.Join(requests, "\n") + "\n")
	var outBuf bytes.Buffer
	if err := srv.ServeStdio(context.Background(), inBuf, &outBuf); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	// 11 条输入中有 1 条 notification，期望精确返回 10 行响应
	if len(lines) != 10 {
		t.Fatalf("expected 10 JSON-RPC response lines, got %d:\n%s", len(lines), outBuf.String())
	}

	decodeLine := func(idx int) RPCResponse {
		t.Helper()
		var r RPCResponse
		if err := json.Unmarshal([]byte(lines[idx]), &r); err != nil {
			t.Fatalf("invalid JSON response at line %d: %v (%s)", idx, err, lines[idx])
		}
		return r
	}

	// 1. initialize
	initResp := decodeLine(0)
	if initResp.Error != nil {
		t.Fatalf("initialize returned error: %+v", initResp.Error)
	}
	// 2. ping
	if pingResp := decodeLine(1); pingResp.Error != nil {
		t.Fatalf("ping returned error: %+v", pingResp.Error)
	}
	// 3. tools/list -> 6 tools
	listResp := decodeLine(2)
	listRaw, _ := json.Marshal(listResp.Result)
	var listParsed struct {
		Tools []ToolSpec `json:"tools"`
	}
	if err := json.Unmarshal(listRaw, &listParsed); err != nil || len(listParsed.Tools) != 6 {
		t.Fatalf("expected 6 tools in tools/list, got len=%d err=%v", len(listParsed.Tools), err)
	}

	extractToolText := func(lineIdx int) string {
		t.Helper()
		resp := decodeLine(lineIdx)
		if resp.Error != nil {
			t.Fatalf("tool call line %d returned RPC error: %+v", lineIdx, resp.Error)
		}
		raw, _ := json.Marshal(resp.Result)
		var res CallToolResult
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("unmarshal CallToolResult line %d: %v", lineIdx, err)
		}
		if res.IsError {
			t.Fatalf("tool call line %d returned isError=true: %+v", lineIdx, res.Content)
		}
		if len(res.Content) == 0 {
			t.Fatalf("tool call line %d returned empty content", lineIdx)
		}
		return res.Content[0].Text
	}

	// 4. search_agent_memory (doc_type=rule)
	if txt := extractToolText(3); !strings.Contains(txt, "rule:windows:claude:claude_md") {
		t.Fatalf("expected rule search hit, got: %s", txt)
	}
	// 5. list_recent_sessions
	if txt := extractToolText(4); !strings.Contains(txt, sessKey) {
		t.Fatalf("expected recent session %q, got: %s", sessKey, txt)
	}
	// 6. get_session_summary
	if txt := extractToolText(5); !strings.Contains(txt, "Local MCP Server Loopback Design") || !strings.Contains(txt, "Cross-Agent Session Handoff") {
		t.Fatalf("expected structured handoff markdown, got: %s", txt)
	}
	// 7. notify_desktop
	_ = extractToolText(6)
	mu.Lock()
	if len(notified) != 1 || notified[0].Title != "Hook Done" || notified[0].Level != "success" {
		mu.Unlock()
		t.Fatalf("unexpected notify_desktop callback args: %+v", notified)
	}
	mu.Unlock()

	// 8. open_workspace_file
	_ = extractToolText(7)
	mu.Lock()
	if len(openedFile) != 1 || openedFile[0].Line != 42 || openedFile[0].Col != 5 {
		mu.Unlock()
		t.Fatalf("unexpected open_workspace_file callback args: %+v", openedFile)
	}
	mu.Unlock()

	// 9. list_listening_ports (include_wsl=true -> 2 ports)
	if txt := extractToolText(8); !strings.Contains(txt, `"total": 2`) || !strings.Contains(txt, `"port": 5173`) {
		t.Fatalf("expected 2 listening ports including WSL, got: %s", txt)
	}

	// 10. unknown method -> -32601
	unkResp := decodeLine(9)
	if unkResp.Error == nil || unkResp.Error.Code != rpcErrMethodNotFound {
		t.Fatalf("expected method not found (-32601), got: %+v", unkResp)
	}
}

func TestHTTPMCPEndpointAndNotify(t *testing.T) {
	hub, store, _ := newTestMemoryHubAndStore(t)

	var (
		mu       sync.Mutex
		gotNotif NotifyInput
	)
	srv := New(Dependencies{
		Hub:           hub,
		Store:         store,
		ServerVersion: "v2",
		NotifyDesktop: func(_ context.Context, in NotifyInput) error {
			mu.Lock()
			gotNotif = in
			mu.Unlock()
			return nil
		},
	})
	if err := srv.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP(127.0.0.1:0) failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}()

	if !srv.Running() || srv.Addr() == "" {
		t.Fatalf("expected server running with bound address, running=%v addr=%q", srv.Running(), srv.Addr())
	}
	baseURL := "http://" + srv.Addr()
	client := &http.Client{Timeout: 3 * time.Second}

	// 1. GET /health
	hResp, err := client.Get(baseURL + "/health")
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	_ = hResp.Body.Close()
	if hResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /health status=%d, want 200", hResp.StatusCode)
	}

	// 2. POST /mcp tools/list
	mcpReq := `{"jsonrpc":"2.0","id":"req-1","method":"tools/list"}`
	resp, err := client.Post(baseURL+"/mcp", "application/json", strings.NewReader(mcpReq))
	if err != nil {
		t.Fatalf("POST /mcp failed: %v", err)
	}
	var rpcResp RPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode /mcp response failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || rpcResp.Error != nil {
		t.Fatalf("unexpected /mcp response: status=%d err=%+v", resp.StatusCode, rpcResp.Error)
	}

	// 3. POST /mcp notification -> 202 Accepted
	notifResp, err := client.Post(baseURL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if err != nil {
		t.Fatalf("POST /mcp notification failed: %v", err)
	}
	_ = notifResp.Body.Close()
	if notifResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for notification, got %d", notifResp.StatusCode)
	}

	// 4. POST /notify -> 200 OK & triggers callback
	nResp, err := client.Post(baseURL+"/notify", "application/json", strings.NewReader(`{"title":"Claude Hook","body":"Tests passed","level":"success"}`))
	if err != nil {
		t.Fatalf("POST /notify failed: %v", err)
	}
	_ = nResp.Body.Close()
	if nResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /notify status=%d, want 200", nResp.StatusCode)
	}
	mu.Lock()
	if gotNotif.Title != "Claude Hook" || gotNotif.Body != "Tests passed" || gotNotif.Level != "success" {
		mu.Unlock()
		t.Fatalf("unexpected /notify payload received: %+v", gotNotif)
	}
	mu.Unlock()

	// 5. POST /notify empty -> 400 Bad Request
	badNotify, err := client.Post(baseURL+"/notify", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /notify empty failed: %v", err)
	}
	_ = badNotify.Body.Close()
	if badNotify.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty /notify, got %d", badNotify.StatusCode)
	}

	// 6. DNS Rebinding 防护：非环回 Host header 拒绝
	evilReq, _ := http.NewRequest(http.MethodGet, baseURL+"/health", nil)
	evilReq.Host = "evil.example.com:18788"
	evilResp, err := client.Do(evilReq)
	if err != nil {
		t.Fatalf("evil host request failed: %v", err)
	}
	_ = evilResp.Body.Close()
	if evilResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for non-loopback Host header, got %d", evilResp.StatusCode)
	}

	// 7. Stop 优雅关闭
	client.CloseIdleConnections()
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Stop(stopCtx); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if srv.Running() {
		t.Fatal("expected Running() == false after Stop")
	}
}

func TestSearchEngineEmbeddingProviderAndHTTP(t *testing.T) {
	se, err := storage.OpenSearchEngine("", ":memory:", false)
	if err != nil {
		t.Fatalf("OpenSearchEngine failed: %v", err)
	}
	defer se.Close()

	// 1. 模拟 OpenAI /v1/embeddings 返回 768 维向量，验证协议请求头与自动降维投影
	var gotAuth, gotPath string
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		vec := make([]float32, 768)
		for i := range vec {
			vec[i] = float32(i%11+1) * 0.1
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"embedding": vec}},
		})
	}))
	defer openAISrv.Close()

	oaProv := storage.NewHTTPEmbeddingProvider(openAISrv.URL, "sk-test-embed", "text-embedding-3-small")
	if oaProv == nil {
		t.Fatal("expected non-nil OpenAI embedding provider")
	}
	se.SetEmbeddingProvider(oaProv)
	if !se.HasEmbeddingProvider() {
		t.Fatal("expected HasEmbeddingProvider() == true")
	}
	if err := se.UpsertDoc(storage.SearchDoc{
		Key:     "skill:embed_test",
		DocType: "skill",
		Title:   "Semantic Vector Indexing",
		Body:    "Verify 768-dim OpenAI embeddings project cleanly into 128-dim slots.",
	}); err != nil {
		t.Fatalf("UpsertDoc with OpenAI provider failed: %v", err)
	}
	if gotAuth != "Bearer sk-test-embed" || gotPath != "/v1/embeddings" {
		t.Fatalf("unexpected OpenAI embedding request: auth=%q path=%q", gotAuth, gotPath)
	}

	// 2. 模拟 Ollama /api/embeddings 返回 384 维向量，验证 prompt 字段解析
	var gotPrompt string
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotPrompt = body.Prompt
		vec := make([]float32, 384)
		vec[0] = 0.75
		vec[1] = 0.25
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"embedding": vec})
	}))
	defer ollamaSrv.Close()

	olProv := storage.NewHTTPEmbeddingProvider(ollamaSrv.URL+"/api/embeddings", "", "nomic-embed-text")
	vec, err := olProv(context.Background(), "hello ollama")
	if err != nil || len(vec) != 384 || gotPrompt != "hello ollama" {
		t.Fatalf("unexpected Ollama provider result: len=%d prompt=%q err=%v", len(vec), gotPrompt, err)
	}

	// 3. 外部 Provider 报错时优雅回退内置 EmbedText128，不阻断写入与检索
	se.SetEmbeddingProvider(func(context.Context, string) ([]float32, error) {
		return nil, context.DeadlineExceeded
	})
	if err := se.UpsertDoc(storage.SearchDoc{
		Key:     "rule:fallback_test",
		DocType: "rule",
		Title:   "Graceful Fallback Check",
		Body:    "Offline hash vectorization continues working seamlessly.",
	}); err != nil {
		t.Fatalf("UpsertDoc should gracefully fallback on provider error, got: %v", err)
	}
	hits, err := se.Search(storage.HybridQuery{Text: "Fallback", DocType: "rule", Limit: 5})
	if err != nil || len(hits) == 0 || hits[0].Key != "rule:fallback_test" {
		t.Fatalf("expected fallback doc searchable, got hits=%+v err=%v", hits, err)
	}
}

func TestServeStdioProxyToLiveHTTPServer(t *testing.T) {
	hub, store, sessKey := newTestMemoryHubAndStore(t)

	srv := New(Dependencies{
		Hub:           hub,
		Store:         store,
		ServerVersion: "v7",
	})
	if err := srv.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}()

	probeCtx, probeCancel := context.WithTimeout(context.Background(), time.Second)
	defer probeCancel()
	if !ProbeHTTPHealth(probeCtx, srv.Addr()) {
		t.Fatalf("expected ProbeHTTPHealth(%q) == true", srv.Addr())
	}
	if ProbeHTTPHealth(probeCtx, "0.0.0.0:18788") {
		t.Fatal("expected ProbeHTTPHealth to reject non-loopback address")
	}

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"proxy-test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_recent_sessions","arguments":{"agent_id":"claude","limit":5}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_agent_memory","arguments":{"query":"loopback","doc_type":"rule","limit":5}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_session_summary","arguments":{"session_key":"` + sessKey + `"}}}`,
	}

	inBuf := bytes.NewBufferString(strings.Join(requests, "\n") + "\n")
	var outBuf bytes.Buffer
	if err := ServeStdioProxy(context.Background(), inBuf, &outBuf, srv.Addr()); err != nil {
		t.Fatalf("ServeStdioProxy failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	// 6 条输入含 1 条 notification，期望返回 5 行单行 JSON-RPC 响应
	if len(lines) != 5 {
		t.Fatalf("expected 5 proxied JSON-RPC responses, got %d:\n%s", len(lines), outBuf.String())
	}

	var initResp RPCResponse
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil || initResp.Error != nil {
		t.Fatalf("proxied initialize mismatch: err=%v resp=%+v", err, initResp)
	}
	var listResp RPCResponse
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil || listResp.Error != nil {
		t.Fatalf("proxied tools/list mismatch: err=%v resp=%+v", err, listResp)
	}
	if !strings.Contains(lines[2], sessKey) {
		t.Fatalf("proxied list_recent_sessions missing %q: %s", sessKey, lines[2])
	}
	if !strings.Contains(lines[3], "rule:windows:claude:claude_md") {
		t.Fatalf("proxied search_agent_memory missing rule hit: %s", lines[3])
	}
	if !strings.Contains(lines[4], "Local MCP Server Loopback Design") {
		t.Fatalf("proxied get_session_summary missing title: %s", lines[4])
	}

	// 拒绝非环回代理目标
	if err := ServeStdioProxy(context.Background(), strings.NewReader("{}\n"), &bytes.Buffer{}, "http://example.com:18788/mcp"); err == nil {
		t.Fatal("expected ServeStdioProxy to reject non-loopback HTTP endpoint")
	}
}

func TestProbeHTTPHealthForDataDirIsolation(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	// 1. 显式绑定 DataDir = dirA 的 HTTP MCP 服务
	srvA := New(Dependencies{
		DataDir:       dirA,
		ServerVersion: "v9",
	})
	if err := srvA.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP srvA failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srvA.Stop(ctx)
	}()

	// 验证 /health 响应包含规范化后的 data_dir
	resp, err := http.Get("http://" + srvA.Addr() + "/health")
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	var healthPayload struct {
		Status  string `json:"status"`
		Name    string `json:"name"`
		DataDir string `json:"data_dir"`
	}
	if derr := json.NewDecoder(resp.Body).Decode(&healthPayload); derr != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode /health failed: %v", derr)
	}
	_ = resp.Body.Close()
	if healthPayload.Status != "ok" || healthPayload.Name != "agent_deck" {
		t.Fatalf("unexpected /health payload: %+v", healthPayload)
	}
	if healthPayload.DataDir != canonicalDataDirPath(dirA) {
		t.Fatalf("expected /health data_dir=%q, got %q", canonicalDataDirPath(dirA), healthPayload.DataDir)
	}

	probeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// 匹配 dirA（含尾部路径分隔符与 Windows 大小写变体），拒绝 dirB
	if !ProbeHTTPHealthForDataDir(probeCtx, srvA.Addr(), dirA) {
		t.Fatalf("expected ProbeHTTPHealthForDataDir(%q) == true", dirA)
	}
	if !ProbeHTTPHealthForDataDir(probeCtx, srvA.Addr(), dirA+string(filepath.Separator)+".") {
		t.Fatalf("expected ProbeHTTPHealthForDataDir with uncleaned path to match dirA")
	}
	if runtime.GOOS == "windows" {
		if !ProbeHTTPHealthForDataDir(probeCtx, srvA.Addr(), strings.ToUpper(dirA)) {
			t.Fatalf("expected case-insensitive match on Windows for %q", dirA)
		}
	}
	if ProbeHTTPHealthForDataDir(probeCtx, srvA.Addr(), dirB) {
		t.Fatalf("expected ProbeHTTPHealthForDataDir(%q) == false for server bound to %q", dirB, dirA)
	}
	if !ProbeHTTPHealth(probeCtx, srvA.Addr()) {
		t.Fatalf("expected ProbeHTTPHealth (no expectedDataDir) == true")
	}

	// 2. 未携带 DataDir 且无 Hub 的服务端：带 expectedDataDir 的探测必须严格拒绝
	srvNoDir := New(Dependencies{ServerVersion: "v9"})
	if err := srvNoDir.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP srvNoDir failed: %v", err)
	}
	defer func() {
		ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		_ = srvNoDir.Stop(ctx)
	}()
	if ProbeHTTPHealthForDataDir(probeCtx, srvNoDir.Addr(), dirA) {
		t.Fatalf("expected ProbeHTTPHealthForDataDir to reject server with empty data_dir")
	}
	if !ProbeHTTPHealth(probeCtx, srvNoDir.Addr()) {
		t.Fatalf("expected ProbeHTTPHealth to accept healthy server when expectedDataDir is empty")
	}

	// 3. 未显式传 DataDir 但注入了带磁盘路径的 Hub：自动回退使用 Hub.Layout.Root
	hubRoot := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: hubRoot})
	if err != nil {
		t.Fatalf("ResolveLayout failed: %v", err)
	}
	hub, err := storage.OpenHub(layout, storage.HubOptions{
		AppVersion: "1",
		HotCacheMB: 16,
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub failed: %v", err)
	}
	defer func() { _ = hub.Close() }()

	srvFromHub := New(Dependencies{Hub: hub, ServerVersion: "v9"})
	if err := srvFromHub.StartHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("StartHTTP srvFromHub failed: %v", err)
	}
	defer func() {
		ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		_ = srvFromHub.Stop(ctx)
	}()
	if !ProbeHTTPHealthForDataDir(probeCtx, srvFromHub.Addr(), hubRoot) {
		t.Fatalf("expected ProbeHTTPHealthForDataDir to match Hub.Layout.Root %q", hubRoot)
	}
	if ProbeHTTPHealthForDataDir(probeCtx, srvFromHub.Addr(), dirB) {
		t.Fatalf("expected ProbeHTTPHealthForDataDir to reject mismatched dir %q against Hub.Layout.Root %q", dirB, hubRoot)
	}
}
