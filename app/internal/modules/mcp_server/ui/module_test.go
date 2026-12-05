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
func (f *fakeMCPHost) Layout() appcfg.DataLayout     { return appcfg.DataLayout{} }
func (f *fakeMCPHost) DataDir() string               { return f.dataDir }
func (f *fakeMCPHost) SnapDir() string               { return filepath.Join(f.dataDir, "snapshots") }
func (f *fakeMCPHost) ConfigPath() string            { return f.cfgPath }
func (f *fakeMCPHost) Hub() *storage.Hub             { return f.hub }
func (f *fakeMCPHost) Writable() bool                { return true }
func (f *fakeMCPHost) IsDemo() bool                  { return f.demo }
func (f *fakeMCPHost) IsDev() bool                   { return false }
func (f *fakeMCPHost) DisableDesktop() bool          { return true }
func (f *fakeMCPHost) IsRTL() bool                   { return false }
func (f *fakeMCPHost) IsCJK() bool                   { return false }
func (f *fakeMCPHost) EffectiveLocale() string       { return "en" }
func (f *fakeMCPHost) StartedAt() time.Time          { return time.Now() }
func (f *fakeMCPHost) Query() string                 { return "" }
func (f *fakeMCPHost) SetQuery(string)               {}
func (f *fakeMCPHost) Window() *mygo.Window          { return nil }
func (f *fakeMCPHost) Overlays() *host.OverlayStack  { return f.overlays }
func (f *fakeMCPHost) Events() *uistore.EventBus     { return f.events }
func (f *fakeMCPHost) Services() *host.ServiceStore  { return f.services }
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
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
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
		testerPanel := ui.NewTester(func(c *ui.Context) {
			m.RenderPanel(c, p)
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
		testerFull := ui.NewTester(func(c *ui.Context) {
			m.Render(c, p)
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
