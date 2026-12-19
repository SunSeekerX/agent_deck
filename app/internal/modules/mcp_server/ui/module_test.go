package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	mcpserver "agent_deck/internal/modules/mcp_server"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type fakeEditorPort struct {
	mu      sync.Mutex
	opened  []host.EditorOpenRequest
	configs []string
}

func (e *fakeEditorPort) OpenFile(req host.EditorOpenRequest) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.opened = append(e.opened, req)
	return nil
}

func (e *fakeEditorPort) OpenAgentConfig(agentKey string, _ int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.configs = append(e.configs, agentKey)
	return nil
}

type fakeMCPHost struct {
	mu             sync.Mutex
	cfg            appcfg.Config
	dataDir        string
	cfgPath        string
	demo           bool
	sidebarModes   []string
	toasts         []host.ToastSpec
	notifications  []host.NotificationSpec
	clipboard      []string
	saveConfigCnt  int
	showFocusCount int
	overlays       *host.OverlayStack
	events         *uistore.EventBus
	services       *host.ServiceStore
	saveQueues     *host.SaveCoordinator
	editor         *fakeEditorPort
	hub            *storage.Hub
}

func newFakeMCPHost(t *testing.T, demo bool) *fakeMCPHost {
	t.Helper()
	base := t.TempDir()
	cfg := appcfg.DefaultConfig()
	cfg.MCPServerEnabled = false
	cfg.MCPServerListenAddr = "127.0.0.1:0"
	return &fakeMCPHost{
		cfg:        cfg,
		dataDir:    base,
		cfgPath:    filepath.Join(base, "config", "config.toml"),
		demo:       demo,
		overlays:   &host.OverlayStack{},
		events:     uistore.NewEventBus(),
		services:   host.NewServiceStore(),
		saveQueues: host.NewSaveCoordinator(),
		editor:     &fakeEditorPort{},
	}
}

func (f *fakeMCPHost) ActiveModule() host.ModuleID { return host.ModuleSettings }
func (f *fakeMCPHost) Navigate(host.ModuleID, any) {}
func (f *fakeMCPHost) SetSidebarMode(mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sidebarModes = append(f.sidebarModes, mode)
}
func (f *fakeMCPHost) Confirm(host.ConfirmSpec)       {}
func (f *fakeMCPHost) OpenFileLock(host.FileLockSpec) {}
func (f *fakeMCPHost) Toast(spec host.ToastSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toasts = append(f.toasts, spec)
}
func (f *fakeMCPHost) Notify(spec host.NotificationSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifications = append(f.notifications, spec)
}
func (f *fakeMCPHost) TrackFeature(string, string, string, map[string]any) {}
func (f *fakeMCPHost) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (f *fakeMCPHost) Config() appcfg.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}
func (f *fakeMCPHost) UpdateConfig(fn func(*appcfg.Config)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fn != nil {
		fn(&f.cfg)
	}
}
func (f *fakeMCPHost) SaveConfigAsync() {
	f.mu.Lock()
	f.saveConfigCnt++
	f.mu.Unlock()
}
func (f *fakeMCPHost) Layout() appcfg.DataLayout    { return appcfg.DataLayout{} }
func (f *fakeMCPHost) DataDir() string              { return f.dataDir }
func (f *fakeMCPHost) SnapDir() string              { return filepath.Join(f.dataDir, "snapshots") }
func (f *fakeMCPHost) ConfigPath() string           { return f.cfgPath }
func (f *fakeMCPHost) Hub() *storage.Hub            { return f.hub }
func (f *fakeMCPHost) Writable() bool               { return true }
func (f *fakeMCPHost) IsDemo() bool                 { return f.demo }
func (f *fakeMCPHost) IsDev() bool                  { return false }
func (f *fakeMCPHost) DisableDesktop() bool         { return true }
func (f *fakeMCPHost) IsRTL() bool                  { return false }
func (f *fakeMCPHost) IsCJK() bool                  { return false }
func (f *fakeMCPHost) EffectiveLocale() string      { return "en" }
func (f *fakeMCPHost) StartedAt() time.Time         { return time.Now() }
func (f *fakeMCPHost) Query() string                { return "" }
func (f *fakeMCPHost) SetQuery(string)              {}
func (f *fakeMCPHost) Window() *mygo.Window         { return nil }
func (f *fakeMCPHost) Overlays() *host.OverlayStack { return f.overlays }
func (f *fakeMCPHost) Events() *uistore.EventBus    { return f.events }
func (f *fakeMCPHost) Services() *host.ServiceStore { return f.services }
func (f *fakeMCPHost) SaveQueues() *host.SaveCoordinator {
	return f.saveQueues
}
func (f *fakeMCPHost) Terminal() host.TerminalPort { return nil }
func (f *fakeMCPHost) Editor() host.EditorPort     { return f.editor }
func (f *fakeMCPHost) CopyToClipboard(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clipboard = append(f.clipboard, text)
}
func (f *fakeMCPHost) Environments() []envscan.Environment { return nil }
func (f *fakeMCPHost) RefreshAll()                         {}
func (f *fakeMCPHost) RecordChange(appcfg.ChangeRecord)    {}
func (f *fakeMCPHost) RefreshChangeLogs()                  {}
func (f *fakeMCPHost) ShowAndFocus() {
	f.mu.Lock()
	f.showFocusCount++
	f.mu.Unlock()
}
func (f *fakeMCPHost) RequestQuitForRelaunch() {}

type stubSessionReader struct {
	metas []model.SessionMeta
}

func (s *stubSessionReader) LoadAllSessions() ([]model.SessionMeta, error) {
	return s.metas, nil
}
func (s *stubSessionReader) Search(q model.SearchQuery) ([]model.SearchResult, error) {
	out := make([]model.SearchResult, 0, len(s.metas))
	for _, m := range s.metas {
		if q.AgentID != "" && !strings.EqualFold(m.AgentID, q.AgentID) {
			continue
		}
		out = append(out, model.SearchResult{Meta: m})
	}
	return out, nil
}
func (s *stubSessionReader) LoadDetail(meta model.SessionMeta) (*model.SessionDetail, error) {
	return &model.SessionDetail{Meta: meta}, nil
}

type stubSessionPort struct {
	metas  []model.SessionMeta
	reader model.SessionReader
}

func (p *stubSessionPort) AllSessions() []model.SessionMeta    { return p.metas }
func (p *stubSessionPort) CurrentDetail() *model.SessionDetail { return nil }
func (p *stubSessionPort) Reader() model.SessionReader         { return p.reader }
func (p *stubSessionPort) ReloadSessions()                     {}
func (p *stubSessionPort) OpenSession(string)                  {}

type stubAgentPort struct {
	rules  []model.RuleFile
	skills []model.SkillEntry
}

func (p *stubAgentPort) Agents() []registry.DiscoveredAgent                  { return nil }
func (p *stubAgentPort) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (p *stubAgentPort) ConfigProfiles() []registry.ConfigProfile            { return nil }
func (p *stubAgentPort) SavedAccounts() []registry.SavedOAuthAccount         { return nil }
func (p *stubAgentPort) MCPServers() []appcfg.MCPServerConfig                { return nil }
func (p *stubAgentPort) RuleFiles() []model.RuleFile                         { return p.rules }
func (p *stubAgentPort) Skills() []model.SkillEntry                          { return p.skills }
func (p *stubAgentPort) RefreshAgents()                                      {}
func (p *stubAgentPort) RefreshProfiles()                                    {}
func (p *stubAgentPort) RefreshAccounts()                                    {}
func (p *stubAgentPort) OpenCustomConfigModal(int)                           {}

func postMCPJSON(t *testing.T, url string, payload map[string]any) map[string]any {
	t.Helper()
	return postMCPJSONWithAuth(t, url, "", payload)
}

func postMCPJSONWithAuth(t *testing.T, url, bearerToken string, payload map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new request %s failed: %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s status=%d body=%s", url, resp.StatusCode, string(body))
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode response JSON: %v (raw=%s)", err, string(body))
	}
	return decoded
}

func TestMCPServerFeatureContractAndLifecycle(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeMCPHost(t, false)
	metas := []model.SessionMeta{
		{
			Key:          "sess-101",
			SessionID:    "101",
			AgentID:      "claude",
			AgentName:    "Claude",
			Title:        "Investigate MCP Bridge",
			LastActiveAt: time.Now().UnixMilli(),
		},
	}
	host.ProvideService[host.SessionRuntimePort](h, &stubSessionPort{
		metas:  metas,
		reader: &stubSessionReader{metas: metas},
	})

	m := New()
	if m.ID() != ModuleID || m.ID() != "mcp_server" {
		t.Fatalf("ID() = %q, want mcp_server", m.ID())
	}
	meta := m.Meta()
	if !meta.Hidden || meta.Icon == nil {
		t.Fatalf("expected hidden feature with icon, got %+v", meta)
	}
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	// Verify *Module was registered in HostContext ServiceStore for Settings/MCP/Shell lookup.
	lookedUp, ok := host.UseService[*Module](h)
	if !ok || lookedUp != m {
		t.Fatalf("expected *Module discoverable via host.UseService")
	}

	if m.Running() {
		t.Fatalf("expected server stopped initially when MCPServerEnabled=false")
	}

	if err := m.Start(); err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	if !m.Running() {
		t.Fatalf("expected Running() == true after Start()")
	}
	addr := m.Addr()
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("unexpected bound loopback addr: %q", addr)
	}

	// 1. Check /health endpoint and data_dir isolation
	resp, err := http.Get("http://" + addr + "/health")
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /health status = %d, want 200", resp.StatusCode)
	}
	if !mcpserver.ProbeHTTPHealthForDataDir(context.Background(), addr, h.DataDir()) {
		t.Fatalf("expected /health data_dir to match host DataDir %q", h.DataDir())
	}
	if mcpserver.ProbeHTTPHealthForDataDir(context.Background(), addr, t.TempDir()) {
		t.Fatalf("expected /health data_dir probe to reject a different data dir")
	}

	// 2. Call list_recent_sessions via /mcp (verifies SessionRuntimePort -> SessionReader wiring)
	listRes := postMCPJSON(t, "http://"+addr+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_recent_sessions",
			"arguments": map[string]any{"agent_id": "claude", "limit": 5},
		},
	})
	rawRes, _ := json.Marshal(listRes)
	if !strings.Contains(string(rawRes), "Investigate MCP Bridge") {
		t.Fatalf("expected list_recent_sessions to return stub session, got %s", string(rawRes))
	}

	// 3. Call notify_desktop via /mcp (verifies HostContext.Notify + ShowAndFocus)
	_ = postMCPJSON(t, "http://"+addr+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "notify_desktop",
			"arguments": map[string]any{
				"title": "Build Green",
				"body":  "All tests passed",
				"level": "success",
			},
		},
	})
	h.mu.Lock()
	notifCnt := len(h.notifications)
	var clickFn func()
	if notifCnt > 0 {
		clickFn = h.notifications[0].OnClick
	}
	h.mu.Unlock()
	if notifCnt != 1 {
		t.Fatalf("expected 1 desktop notification, got %d", notifCnt)
	}
	if clickFn != nil {
		clickFn()
	}

	// 4. Call open_workspace_file via /mcp (verifies HostContext.Editor().OpenFile + ShowAndFocus)
	targetFile := filepath.Join(h.DataDir(), "sample.go")
	_ = postMCPJSON(t, "http://"+addr+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "open_workspace_file",
			"arguments": map[string]any{
				"path": targetFile,
				"line": 27,
				"col":  4,
			},
		},
	})
	h.editor.mu.Lock()
	opened := append([]host.EditorOpenRequest(nil), h.editor.opened...)
	h.editor.mu.Unlock()
	if len(opened) != 1 || opened[0].Path != filepath.Clean(targetFile) || opened[0].Line != 27 || opened[0].Column != 4 {
		t.Fatalf("unexpected Editor.OpenFile requests: %+v", opened)
	}
	h.mu.Lock()
	focusCnt := h.showFocusCount
	h.mu.Unlock()
	if focusCnt < 2 {
		t.Fatalf("expected ShowAndFocus called on notify click and open_workspace_file, got %d", focusCnt)
	}

	// 5. Shutdown cleanly stops server and is idempotent
	if blocker := m.BeforeQuit(false); blocker != nil {
		t.Fatalf("unexpected BeforeQuit blocker: %+v", blocker)
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
	if m.Running() {
		t.Fatalf("expected Running() == false after Shutdown()")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("idempotent Stop() error: %v", err)
	}
}

func TestMCPServerConfigToggleAndValidation(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeMCPHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Stop()
	})

	// 1. Reject non-loopback listen address on enable
	m.state.listenAddrDraft = "0.0.0.0:18788"
	m.SetEnabled(true)
	if m.Running() || h.Config().MCPServerEnabled || m.state.lastErr == "" {
		t.Fatalf("expected non-loopback address rejected: running=%v enabled=%v err=%q",
			m.Running(), h.Config().MCPServerEnabled, m.state.lastErr)
	}

	// 2. Accept valid loopback address, persist config, start server, then disable cleanly
	m.state.listenAddrDraft = "127.0.0.1:0"
	m.SetEnabled(true)
	if !m.Running() || !h.Config().MCPServerEnabled || m.state.lastErr != "" {
		t.Fatalf("expected server started on loopback: running=%v enabled=%v err=%q",
			m.Running(), h.Config().MCPServerEnabled, m.state.lastErr)
	}

	m.SetEnabled(false)
	if m.Running() || h.Config().MCPServerEnabled {
		t.Fatalf("expected server stopped after SetEnabled(false)")
	}
	h.mu.Lock()
	saves := h.saveConfigCnt
	h.mu.Unlock()
	if saves < 2 {
		t.Fatalf("expected SaveConfigAsync called on enable and disable, got %d", saves)
	}

	// 3. ApplyListenAddr saves normalized address while stopped
	m.state.listenAddrDraft = "localhost:19191"
	m.ApplyListenAddr()
	if h.Config().MCPServerListenAddr != "localhost:19191" || m.state.lastErr != "" {
		t.Fatalf("ApplyListenAddr failed: addr=%q err=%q", h.Config().MCPServerListenAddr, m.state.lastErr)
	}

	// 4. Verify client JSON snippets (stdio and http)
	stdioJSON := m.BuildClientJSON("stdio")
	if !strings.Contains(stdioJSON, `"mcp-serve"`) {
		t.Fatalf("unexpected stdio snippet: %s", stdioJSON)
	}
	httpJSON := m.BuildClientJSON("http")
	if !strings.Contains(httpJSON, `http://localhost:19191/mcp`) {
		t.Fatalf("unexpected http snippet: %s", httpJSON)
	}

	// 5. Demo mode toggle + memory index count
	hDemo := newFakeMCPHost(t, true)
	host.ProvideService[registry.AgentRuntimePort](hDemo, &stubAgentPort{
		rules:  []model.RuleFile{{ID: "r1", Title: "CLAUDE.md", Exists: true}},
		skills: []model.SkillEntry{{ID: "s1", Name: "go_tdd"}},
	})
	mDemo := New()
	_ = mDemo.Init(hDemo)
	mDemo.SetEnabled(true)
	if !mDemo.Running() {
		t.Fatalf("expected demo MCP server running")
	}
	mDemo.IndexRulesAndSkillsToSearchAsync()
	if mDemo.state.lastIndexCount != 2 {
		t.Fatalf("expected demo index count 2, got %d", mDemo.state.lastIndexCount)
	}
}

func TestMCPServerOpenFileSpecParsing(t *testing.T) {
	cases := []struct {
		raw      string
		wantPath string
		wantLine int
		wantCol  int
	}{
		{raw: `D:\repo\main.go:42:5`, wantPath: `D:\repo\main.go`, wantLine: 42, wantCol: 5},
		{raw: `D:\repo\main.go:42`, wantPath: `D:\repo\main.go`, wantLine: 42, wantCol: 1},
		{raw: `"C:\my dir\app.go:10"`, wantPath: `C:\my dir\app.go`, wantLine: 10, wantCol: 1},
		{raw: `\\wsl$\Ubuntu\home\a.go:7:3`, wantPath: `\\wsl$\Ubuntu\home\a.go`, wantLine: 7, wantCol: 3},
		{raw: `D:\repo\plain.go`, wantPath: `D:\repo\plain.go`, wantLine: 0, wantCol: 0},
	}
	for _, tc := range cases {
		p, ln, col := parseOpenFileSpec(tc.raw)
		if p != tc.wantPath || ln != tc.wantLine || col != tc.wantCol {
			t.Errorf("parseOpenFileSpec(%q) = (%q, %d, %d), want (%q, %d, %d)",
				tc.raw, p, ln, col, tc.wantPath, tc.wantLine, tc.wantCol)
		}
	}
}

func TestMCPServerHeadlessRender(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeMCPHost(t, true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}

	palettes := []uikit.Palette{
		uikit.SoftLightPalette(),
		uikit.ObsidianDarkPalette(),
	}

	for _, pal := range palettes {
		p := pal
		testerPanel := ui.NewTester(func() {
			m.RenderPanel(p)
		}, 1000, 820)

		// Stopped + stdio
		m.state.running = false
		m.state.lastErr = ""
		m.state.snippetMode = "stdio"
		testerPanel.Frame()

		// Running + http + indexed count
		m.state.running = true
		m.state.boundAddr = "127.0.0.1:18788"
		m.state.snippetMode = "http"
		m.state.lastIndexCount = 12
		testerPanel.Frame()

		// Error state + standalone Render()
		m.state.running = false
		m.state.lastErr = "bind failed"
		testerFull := ui.NewTester(func() {
			m.Render(p)
		}, 1100, 860)
		testerFull.Frame()
	}
}

func TestMCPServerLayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	allowedPrefixes := []string{
		"agent_deck/internal/kit/",
		"agent_deck/internal/core/",
		"agent_deck/internal/drivers/",
		"agent_deck/internal/modules/mcp_server",
		"github.com/egoist/mygo",
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/") {
				ok := false
				for _, pref := range allowedPrefixes {
					if pathVal == pref || strings.HasPrefix(pathVal, pref+"/") || (strings.HasSuffix(pref, "/") && strings.HasPrefix(pathVal, pref)) {
						ok = true
						break
					}
				}
				if !ok {
					t.Errorf("%s imports forbidden internal package %q", name, pathVal)
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
}

type stubReviewLoopMCPPort struct {
	mu        sync.Mutex
	submitted []string
}

func (s *stubReviewLoopMCPPort) MCPListTasks(_ context.Context) (any, error) {
	return map[string]any{"tasks": []string{"task-dyn-1"}}, nil
}

func (s *stubReviewLoopMCPPort) MCPGetTask(_ context.Context, taskID string) (any, error) {
	return map[string]any{"id": taskID}, nil
}

func (s *stubReviewLoopMCPPort) MCPSubmitForReview(_ context.Context, taskID string) (any, error) {
	s.mu.Lock()
	s.submitted = append(s.submitted, taskID)
	s.mu.Unlock()
	return map[string]any{"id": taskID, "status": "reviewing"}, nil
}

func (s *stubReviewLoopMCPPort) MCPListFindings(_ context.Context, taskID string, round int) (any, error) {
	return map[string]any{"task_id": taskID, "round": round, "findings": []any{}}, nil
}

func (s *stubReviewLoopMCPPort) MCPRecordDecision(_ context.Context, taskID, decision string) (any, error) {
	return map[string]any{"task_id": taskID, "decision": decision}, nil
}

func TestMCPServerDynamicReviewLoopBridgeAndHookEventBus(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeMCPHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})
	if err := m.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	baseURL := "http://" + m.Addr()

	// 0. Without a configured auth token, HTTP workflow_* tools and /hook/* fail closed.
	unauthWorkflow := postMCPJSON(t, baseURL+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      0,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "workflow_list_tasks",
			"arguments": map[string]any{},
		},
	})
	rawUnauthWF, _ := json.Marshal(unauthWorkflow)
	if !strings.Contains(string(rawUnauthWF), "workflow MCP tools require an auth token over HTTP") {
		t.Fatalf("expected unauthenticated HTTP workflow_list_tasks to fail closed, got %s", string(rawUnauthWF))
	}

	unauthHookResp, err := http.Post(baseURL+"/hook/antigravity", "application/json", strings.NewReader(`{
		"sessionId": "term-sess-7",
		"eventName": "PreToolUse"
	}`))
	if err != nil {
		t.Fatalf("POST /hook/antigravity (unauth) failed: %v", err)
	}
	_ = unauthHookResp.Body.Close()
	if unauthHookResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /hook/antigravity without server token status = %d, want 401", unauthHookResp.StatusCode)
	}

	// Configure a Bearer token on the running server.
	const tok = "test_rl_hook_bearer_token"
	m.ApplyAuthToken(tok)

	// 1. Before ReviewLoopMCPPort is registered, authenticated workflow_list_tasks returns unavailable isError cleanly.
	unwired := postMCPJSONWithAuth(t, baseURL+"/mcp", tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "workflow_list_tasks",
			"arguments": map[string]any{},
		},
	})
	rawUnwired, _ := json.Marshal(unwired)
	if !strings.Contains(string(rawUnwired), `"isError":true`) || !strings.Contains(string(rawUnwired), "unavailable") {
		t.Fatalf("expected unavailable isError=true before ReviewLoopMCPPort registration, got %s", string(rawUnwired))
	}

	// 2. Register ReviewLoopMCPPort AFTER Init() and Start(): dynamic lookup works immediately.
	rlStub := &stubReviewLoopMCPPort{}
	host.ProvideService[host.ReviewLoopMCPPort](h, rlStub)

	wired := postMCPJSONWithAuth(t, baseURL+"/mcp", tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "workflow_submit_for_review",
			"arguments": map[string]any{"task_id": "task-dyn-1"},
		},
	})
	rawWired, _ := json.Marshal(wired)
	if !strings.Contains(string(rawWired), "reviewing") {
		t.Fatalf("expected dynamic ReviewLoopMCPPort submit result, got %s", string(rawWired))
	}
	rlStub.mu.Lock()
	if len(rlStub.submitted) != 1 || rlStub.submitted[0] != "task-dyn-1" {
		rlStub.mu.Unlock()
		t.Fatalf("expected dynamic ReviewLoopMCPPort to receive task-dyn-1, got %v", rlStub.submitted)
	}
	rlStub.mu.Unlock()

	// 3. Authenticated POST /hook/antigravity publishes host.AgentProgramHookEvent onto HostContext.Events().
	var (
		evMu sync.Mutex
		evs  []host.AgentProgramHookEvent
	)
	unsub := uistore.Subscribe(h.Events(), func(ev host.AgentProgramHookEvent) {
		evMu.Lock()
		evs = append(evs, ev)
		evMu.Unlock()
	})
	defer unsub()

	hookReq, err := http.NewRequest(http.MethodPost, baseURL+"/hook/antigravity", strings.NewReader(`{
		"sessionId": "term-sess-7",
		"eventName": "PreToolUse",
		"workDir": "/repo/app",
		"payload": {"tool_name": "edit_file"}
	}`))
	if err != nil {
		t.Fatalf("new /hook/antigravity request failed: %v", err)
	}
	hookReq.Header.Set("Content-Type", "application/json")
	hookReq.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(hookReq)
	if err != nil {
		t.Fatalf("POST /hook/antigravity failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /hook/antigravity status = %d, want 200", resp.StatusCode)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(evs) != 1 {
		t.Fatalf("expected 1 AgentProgramHookEvent published, got %d", len(evs))
	}
	if evs[0].AgentID != "antigravity" || evs[0].SessionID != "term-sess-7" || evs[0].State != "working" || evs[0].ToolName != "edit_file" {
		t.Fatalf("unexpected AgentProgramHookEvent: %+v", evs[0])
	}
}

func TestMCPServerHookReceiverPortEnsureAndCoordFile(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)
	i18n.SetActive("en")

	h := newFakeMCPHost(t, false)
	h.cfg.MCPServerListenAddr = ""
	h.cfg.MCPServerAuthToken = ""

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	hr, ok := host.LookupService[host.HookReceiverPort](h.Services())
	if !ok || hr == nil {
		t.Fatalf("expected host.HookReceiverPort registered in Init()")
	}

	wantCoord := filepath.Join(h.DataDir(), "hook_endpoint.json")
	if got := hr.HookCoordFilePath(); got != wantCoord {
		t.Fatalf("HookCoordFilePath() = %q, want %q", got, wantCoord)
	}

	// EnsureHookReceiver starts loopback server with generated 32-byte hex Bearer token and writes hook_endpoint.json.
	coordPath, err := hr.EnsureHookReceiver()
	if err != nil {
		t.Fatalf("EnsureHookReceiver() failed: %v", err)
	}
	if coordPath != wantCoord {
		t.Fatalf("EnsureHookReceiver() path = %q, want %q", coordPath, wantCoord)
	}
	if !m.Running() {
		t.Fatalf("expected MCP/Hook receiver running after EnsureHookReceiver()")
	}
	tok := strings.TrimSpace(h.Config().MCPServerAuthToken)
	if len(tok) != 64 {
		t.Fatalf("expected 32-byte hex (64-char) generated Bearer token, got len=%d (%q)", len(tok), tok)
	}

	rawCoord, err := os.ReadFile(coordPath)
	if err != nil {
		t.Fatalf("read hook_endpoint.json: %v", err)
	}
	var coord struct {
		Endpoint string `json:"endpoint"`
		Token    string `json:"token"`
	}
	if err := json.Unmarshal(rawCoord, &coord); err != nil {
		t.Fatalf("unmarshal hook_endpoint.json: %v (%s)", err, string(rawCoord))
	}
	if coord.Endpoint != "http://"+m.Addr() || coord.Token != tok {
		t.Fatalf("hook_endpoint.json mismatch: got %+v, want endpoint=http://%s token=%q", coord, m.Addr(), tok)
	}

	// Calling EnsureHookReceiver again while running is idempotent.
	firstAddr := m.Addr()
	coordPath2, err := hr.EnsureHookReceiver()
	if err != nil || coordPath2 != wantCoord || m.Addr() != firstAddr || h.Config().MCPServerAuthToken != tok {
		t.Fatalf("second EnsureHookReceiver() changed state: path=%q addr=%q tok=%q err=%v", coordPath2, m.Addr(), h.Config().MCPServerAuthToken, err)
	}

	// Verify /hook/codex accepts the token from hook_endpoint.json and publishes AgentProgramHookEvent.
	var (
		evMu sync.Mutex
		evs  []host.AgentProgramHookEvent
	)
	unsub := uistore.Subscribe(h.Events(), func(ev host.AgentProgramHookEvent) {
		evMu.Lock()
		evs = append(evs, ev)
		evMu.Unlock()
	})
	defer unsub()

	req, err := http.NewRequest(http.MethodPost, coord.Endpoint+"/hook/codex", strings.NewReader(`{
		"sessionId": "ts-ensure-1",
		"eventName": "PermissionRequest",
		"payload": {"tool_name": "shell"}
	}`))
	if err != nil {
		t.Fatalf("new hook request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AgentDeck-Hook-Token", coord.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /hook/codex failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /hook/codex status = %d, want 200", resp.StatusCode)
	}
	evMu.Lock()
	if len(evs) != 1 || evs[0].AgentID != "codex" || evs[0].SessionID != "ts-ensure-1" || evs[0].State != "waiting" {
		evMu.Unlock()
		t.Fatalf("unexpected hook event: %+v", evs)
	}
	evMu.Unlock()

	// Also verify EnsureHookReceiver upgrades an already-running server that had no auth token.
	h2 := newFakeMCPHost(t, false)
	m2 := New()
	if err := m2.Init(h2); err != nil {
		t.Fatalf("Init m2: %v", err)
	}
	t.Cleanup(func() {
		_ = m2.Shutdown(context.Background())
	})
	if err := m2.Start(); err != nil {
		t.Fatalf("Start m2: %v", err)
	}
	coord2, err := m2.EnsureHookReceiver()
	if err != nil {
		t.Fatalf("EnsureHookReceiver on running unauthenticated server failed: %v", err)
	}
	if len(strings.TrimSpace(h2.Config().MCPServerAuthToken)) != 64 {
		t.Fatalf("expected generated 64-char token on running server, got %q", h2.Config().MCPServerAuthToken)
	}
	rawCoord2, err := os.ReadFile(coord2)
	if err != nil || !strings.Contains(string(rawCoord2), h2.Config().MCPServerAuthToken) {
		t.Fatalf("expected refreshed hook_endpoint.json with token, raw=%q err=%v", string(rawCoord2), err)
	}
}
