package ui

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubGatewayHost struct {
	mu            sync.Mutex
	cfg           appcfg.Config
	hub           *storage.Hub
	activeMod     host.ModuleID
	query         string
	demo          bool
	envs          []envscan.Environment
	overlays      *host.OverlayStack
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveCoord     *host.SaveCoordinator
	toasts        []host.ToastSpec
	changes       []appcfg.ChangeRecord
	copiedTexts   []string
	saveCfgCalled int
	desktopMode   bool
	onUpdateUI    func(func())
}

func newStubGatewayHost(demo bool, hub *storage.Hub) *stubGatewayHost {
	cfg := appcfg.DefaultConfig()
	cfg.Gateway.ListenAddr = "127.0.0.1:0"
	cfg.Gateway.Enabled = false
	return &stubGatewayHost{
		cfg:       cfg,
		hub:       hub,
		activeMod: host.ModuleGateway,
		demo:      demo,
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11 (24H2)", OSFamily: "windows11", HomeDir: `C:\Users\demo`, IsPrimary: true},
		},
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

var _ host.HostContext = (*stubGatewayHost)(nil)

func (h *stubGatewayHost) ActiveModule() host.ModuleID      { return h.activeMod }
func (h *stubGatewayHost) Navigate(id host.ModuleID, _ any) { h.activeMod = id }
func (h *stubGatewayHost) SetSidebarMode(_ string)          {}
func (h *stubGatewayHost) Confirm(_ host.ConfirmSpec)       {}
func (h *stubGatewayHost) OpenFileLock(_ host.FileLockSpec) {}
func (h *stubGatewayHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *stubGatewayHost) Notify(_ host.NotificationSpec)                {}
func (h *stubGatewayHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubGatewayHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	if h.onUpdateUI != nil {
		h.onUpdateUI(fn)
		return
	}
	fn()
}
func (h *stubGatewayHost) Config() appcfg.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}
func (h *stubGatewayHost) UpdateConfig(fn func(*appcfg.Config)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubGatewayHost) SaveConfigAsync() {
	h.mu.Lock()
	h.saveCfgCalled++
	h.mu.Unlock()
}
func (h *stubGatewayHost) Layout() appcfg.DataLayout         { return appcfg.DataLayout{} }
func (h *stubGatewayHost) DataDir() string                   { return "" }
func (h *stubGatewayHost) SnapDir() string                   { return "" }
func (h *stubGatewayHost) ConfigPath() string                { return "" }
func (h *stubGatewayHost) Hub() *storage.Hub                 { return h.hub }
func (h *stubGatewayHost) Writable() bool                    { return true }
func (h *stubGatewayHost) IsDemo() bool                      { return h.demo }
func (h *stubGatewayHost) IsDev() bool                       { return false }
func (h *stubGatewayHost) DisableDesktop() bool              { return !h.desktopMode }
func (h *stubGatewayHost) IsRTL() bool                       { return false }
func (h *stubGatewayHost) IsCJK() bool                       { return false }
func (h *stubGatewayHost) EffectiveLocale() string           { return "en" }
func (h *stubGatewayHost) StartedAt() time.Time              { return time.Now() }
func (h *stubGatewayHost) Query() string                     { return h.query }
func (h *stubGatewayHost) SetQuery(q string)                 { h.query = q }
func (h *stubGatewayHost) Window() *mygo.Window              { return nil }
func (h *stubGatewayHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubGatewayHost) Events() *uistore.EventBus         { return h.events }
func (h *stubGatewayHost) Services() *host.ServiceStore      { return h.services }
func (h *stubGatewayHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubGatewayHost) Terminal() host.TerminalPort       { return nil }
func (h *stubGatewayHost) Editor() host.EditorPort           { return nil }
func (h *stubGatewayHost) CopyToClipboard(text string) {
	h.mu.Lock()
	h.copiedTexts = append(h.copiedTexts, text)
	h.mu.Unlock()
}
func (h *stubGatewayHost) Environments() []envscan.Environment { return h.envs }
func (h *stubGatewayHost) RefreshAll()                         {}
func (h *stubGatewayHost) RecordChange(rec appcfg.ChangeRecord) {
	h.mu.Lock()
	h.changes = append(h.changes, rec)
	h.mu.Unlock()
}
func (h *stubGatewayHost) RefreshChangeLogs()      {}
func (h *stubGatewayHost) ShowAndFocus()           {}
func (h *stubGatewayHost) RequestQuitForRelaunch() {}

type stubAgentsPort struct {
	agents        []registry.DiscoveredAgent
	savedAccounts []registry.SavedOAuthAccount
	refreshed     int
}

func (s *stubAgentsPort) Agents() []registry.DiscoveredAgent                  { return s.agents }
func (s *stubAgentsPort) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (s *stubAgentsPort) ConfigProfiles() []registry.ConfigProfile            { return nil }
func (s *stubAgentsPort) SavedAccounts() []registry.SavedOAuthAccount         { return s.savedAccounts }
func (s *stubAgentsPort) MCPServers() []appcfg.MCPServerConfig                { return nil }
func (s *stubAgentsPort) RuleFiles() []model.RuleFile                         { return nil }
func (s *stubAgentsPort) Skills() []model.SkillEntry                          { return nil }
func (s *stubAgentsPort) RefreshAgents()                                      { s.refreshed++ }
func (s *stubAgentsPort) RefreshProfiles()                                    {}
func (s *stubAgentsPort) RefreshAccounts()                                    {}
func (s *stubAgentsPort) OpenCustomConfigModal(_ int)                         {}

func sampleGatewayAgentsFixture(envs []envscan.Environment) *stubAgentsPort {
	now := time.Now().UTC()
	return &stubAgentsPort{
		agents: []registry.DiscoveredAgent{
			{
				Key:               "windows:claude",
				Installed:         true,
				Env:               envs[0],
				Spec:              registry.AgentSpec{ID: "claude", Name: "Claude Code", Protocol: appcfg.ProtocolAnthropicMessages},
				PrimaryConfigPath: `C:\Users\demo\.claude\settings.json`,
			},
			{
				Key:               "windows:codex",
				Installed:         true,
				Env:               envs[0],
				Spec:              registry.AgentSpec{ID: "codex", Name: "Codex CLI", Protocol: appcfg.ProtocolOpenAIResponses},
				PrimaryConfigPath: `C:\Users\demo\.codex\config.toml`,
			},
		},
		savedAccounts: []registry.SavedOAuthAccount{
			{
				ID:        "acc-claude-1",
				AgentID:   "claude",
				AgentName: "Claude Code",
				Account:   "pool1@example.com",
				Note:      "Pool Primary",
				ExpiresAt: now.Add(12 * time.Hour),
				Files: []registry.SavedOAuthFile{
					{RelKey: "claude_credentials", Content: `{"claudeAiOauth":{"accessToken":"tok-claude-pool-1"}}`},
				},
			},
			{
				ID:        "acc-codex-1",
				AgentID:   "codex",
				AgentName: "Codex CLI",
				Account:   "pool2@example.com",
				Note:      "Codex Backup",
				ExpiresAt: now.Add(-1 * time.Hour),
				Files: []registry.SavedOAuthFile{
					{RelKey: "codex_auth", Content: `{"OPENAI_API_KEY":"sk-codex-pool-1"}`},
				},
			},
		},
	}
}

func TestGatewayFeatureLifecycleAndRuntimePort(t *testing.T) {
	h := newStubGatewayHost(false, nil)
	m := New()
	if m.ID() != host.ModuleGateway {
		t.Fatalf("ID() = %q, want %q", m.ID(), host.ModuleGateway)
	}
	meta := m.Meta()
	if meta.ID != host.ModuleGateway || meta.Group != host.GroupAgents || meta.Icon == nil || meta.ShortcutKey != ui.Key5 {
		t.Fatalf("unexpected Meta: %+v", meta)
	}

	var events []host.GatewayStateChangedEvent
	unsub := uistore.Subscribe(h.Events(), func(ev host.GatewayStateChangedEvent) {
		events = append(events, ev)
	})
	defer unsub()

	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	port, ok := host.UseService[host.GatewayRuntimePort](h)
	if !ok || port == nil {
		t.Fatal("expected host.GatewayRuntimePort registered in ServiceStore")
	}

	// 启动、重载、停止生命周期与 GatewayStateChangedEvent 验证
	if err := port.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if !port.Running() || port.Addr() == "" {
		t.Fatalf("expected gateway running with non-empty addr, running=%v addr=%q", port.Running(), port.Addr())
	}
	if !meta.AccentDot() || meta.Badge() == "" {
		t.Fatal("expected AccentDot=true and non-empty Badge while running")
	}
	port.Reload()
	if err := port.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if port.Running() {
		t.Fatal("expected gateway stopped after Stop()")
	}
	if len(events) < 3 || !events[0].Running || events[len(events)-1].Running {
		t.Fatalf("unexpected GatewayStateChangedEvent sequence: %+v", events)
	}

	// 命令面板与路由接收
	if cmds := m.Commands(); len(cmds) < 4 {
		t.Fatalf("expected >=4 gateway commands, got %d", len(cmds))
	}
	m.OnNavigate(RoutePayload{Tab: 2})
	if m.gatewayTab != 2 {
		t.Fatalf("expected gatewayTab=2, got %d", m.gatewayTab)
	}
	m.OnNavigate("matrix")
	if m.gatewayTab != 1 {
		t.Fatalf("expected gatewayTab=1, got %d", m.gatewayTab)
	}
}

func TestGatewayDedicatedStoreLoggingAndShutdownDrain(t *testing.T) {
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{
		AppVersion: "1",
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub(InMemory) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = hub.Close()
	})

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":120,"completion_tokens":45,"total_tokens":165}}`)
	}))
	t.Cleanup(mockUpstream.Close)

	h := newStubGatewayHost(false, hub)
	h.UpdateConfig(func(cfg *appcfg.Config) {
		cfg.Gateway.ListenAddr = "127.0.0.1:0"
		cfg.Gateway.Enabled = false
		cfg.Gateway.Upstreams = []appcfg.GatewayUpstream{
			{
				ID:           "up-mock-openai",
				Name:         "Mock OpenAI",
				Protocol:     appcfg.ProtocolOpenAIChat,
				BaseURL:      mockUpstream.URL,
				APIKey:       "sk-test-mock",
				DefaultModel: "gpt-5.4",
				Priority:     1,
				Weight:       1,
				Enabled:      true,
			},
		}
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if m.Store() == nil {
		t.Fatal("expected dedicated gateway.Store initialized from Hub")
	}
	if err := m.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	reqBody := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"ping"}]}`)
	resp, err := http.Post("http://"+m.Addr()+"/proxy/codex/v1/chat/completions", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatalf("POST through gateway failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gateway HTTP status = %d, want 200", resp.StatusCode)
	}

	// Shutdown 先停网关 HTTP 生产者，再排空异步日志队列写入 gateway.Store
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	logs, err := m.Store().RecentLogs(10)
	if err != nil {
		t.Fatalf("Store.RecentLogs failed: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("expected 1 persisted log in dedicated gateway.Store, got %d", len(logs))
	}
	if logs[0].StatusCode != 200 || logs[0].InputTokens != 120 || logs[0].OutputTokens != 45 {
		t.Fatalf("unexpected persisted gateway log: %+v", logs[0])
	}

	st, err := m.Store().Stats()
	if err != nil {
		t.Fatalf("Store.Stats failed: %v", err)
	}
	if st.TotalRequests != 1 || st.SuccessRequests != 1 {
		t.Fatalf("unexpected Store.Stats: %+v", st)
	}
	buckets, err := m.HourlyBuckets(24)
	if err != nil {
		t.Fatalf("HourlyBuckets failed: %v", err)
	}
	if len(buckets) == 0 {
		t.Fatal("expected at least 1 hourly bucket persisted in gateway.Store")
	}
}

func TestGatewayOverlaysUpstreamModalOAuthPoolAndModelTest(t *testing.T) {
	mockModelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/models") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-5.4"},{"id":"o4-mini"}]}`)
	}))
	t.Cleanup(mockModelsSrv.Close)

	h := newStubGatewayHost(false, nil)
	fx := sampleGatewayAgentsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)

	m := New()
	m.probeHTTPClient = mockModelsSrv.Client()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})
	m.RegisterOverlays(h.Overlays())
	if h.Overlays().Len() != 3 {
		t.Fatalf("expected 3 overlays registered, got %d", h.Overlays().Len())
	}

	// 1. Upstream Modal: 新增含 Weight/AgentScope/ExtraHeaders/ModelMap
	m.OpenUpstreamModal(-1)
	if h.Overlays().TopOpenID() != "gateway_upstream_modal" {
		t.Fatalf("expected gateway_upstream_modal top, got %q", h.Overlays().TopOpenID())
	}
	m.upstreamModal.Name = "Primary Relay"
	m.upstreamModal.Protocol = appcfg.ProtocolOpenAIResponses
	m.upstreamModal.BaseURL = mockModelsSrv.URL
	m.upstreamModal.APIKey = "sk-relay-1234"
	m.upstreamModal.DefaultModel = "gpt-5.4"
	m.upstreamModal.ModelsText = "gpt-5.4, o4-mini"
	m.upstreamModal.PriorityText = "1"
	m.upstreamModal.WeightText = "50"
	m.upstreamModal.AgentScope = "codex"
	m.upstreamModal.ExtraHeadersText = "X-Title=AgentDeck"
	m.upstreamModal.ModelMapText = "gpt-5=gpt-5.4"
	m.commitUpstreamModal()
	if m.upstreamModal.Open {
		t.Fatalf("expected upstreamModal closed after commit, err=%q", m.upstreamModal.ErrMsg)
	}
	ups := h.Config().Gateway.Upstreams
	if len(ups) != 1 || ups[0].Weight != 50 || ups[0].AgentScope != "codex" || ups[0].ExtraHeaders["X-Title"] != "AgentDeck" || ups[0].ModelMap["gpt-5"] != "gpt-5.4" {
		t.Fatalf("unexpected committed upstream: %+v", ups)
	}

	// 验证绕过渲染直接赋值编辑时无损保留原扩展字段
	m.upstreamModal = upstreamModalState{
		Open:         true,
		EditIndex:    0,
		Name:         "Primary Relay Renamed",
		Protocol:     ups[0].Protocol,
		BaseURL:      ups[0].BaseURL,
		APIKey:       ups[0].APIKey,
		DefaultModel: ups[0].DefaultModel,
		PriorityText: "1",
	}
	m.commitUpstreamModal()
	ups = h.Config().Gateway.Upstreams
	if ups[0].Name != "Primary Relay Renamed" || ups[0].Weight != 50 || ups[0].AgentScope != "codex" || ups[0].ExtraHeaders["X-Title"] != "AgentDeck" || ups[0].ModelMap["gpt-5"] != "gpt-5.4" {
		t.Fatalf("expected lossless preservation of extended upstream fields, got %+v", ups[0])
	}

	// 2. OAuth Pool Modal & 凭据提取验证
	m.OpenOAuthPoolModal()
	if h.Overlays().TopOpenID() != "gateway_oauth_pool_modal" {
		t.Fatalf("expected gateway_oauth_pool_modal top, got %q", h.Overlays().TopOpenID())
	}
	creds := extractOAuthPoolCredsFromAccounts(fx.savedAccounts, "claude")
	if len(creds) != 1 || creds[0].Token != "tok-claude-pool-1" {
		t.Fatalf("unexpected extracted claude oauth pool creds: %+v", creds)
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close gateway_oauth_pool_modal")
	}

	// 3. Model Test Modal 真实 HTTP /v1/models 探测
	m.OpenModelTestModal(ups[0].ID)
	if h.Overlays().TopOpenID() != "gateway_model_test_modal" {
		t.Fatalf("expected gateway_model_test_modal top, got %q", h.Overlays().TopOpenID())
	}
	m.runModelTestAsync()
	if !m.modelTestModal.DiagOK || m.modelTestModal.StatusCode != 200 || len(m.modelTestModal.Models) != 2 {
		t.Fatalf("unexpected model test result: %+v", m.modelTestModal)
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close gateway_model_test_modal")
	}
}

func TestHeadlessRenderGatewayTabsAndModals(t *testing.T) {
	h := newStubGatewayHost(true, nil)
	fx := sampleGatewayAgentsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	// 1. Light & Dark 无头渲染全部 3 个子页签（Upstreams / Agent Matrix / Logs）
	for _, dark := range []bool{false, true} {
		p := uikit.PaletteFor(dark)
		for tab := 0; tab <= 2; tab++ {
			m.gatewayTab = tab
			tt := ui.NewTester(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					m.Render(p)
				})
				h.Overlays().RenderAll(p)
			}, 1280, 800)
			tt.Frame()
		}
	}

	// 2. 渲染全部 3 个模态弹窗
	p := uikit.PaletteFor(false)
	m.OpenUpstreamModal(0)
	ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800).Frame()
	m.upstreamModal.Open = false

	m.OpenOAuthPoolModal()
	ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800).Frame()
	m.oauthPoolModal.Open = false

	m.OpenModelTestModal("")
	m.runModelTestAsync()
	ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800).Frame()
	m.modelTestModal.Open = false

	// 3. 空态无头渲染
	hEmpty := newStubGatewayHost(false, nil)
	mEmpty := New()
	_ = mEmpty.Init(hEmpty)
	t.Cleanup(func() { _ = mEmpty.Shutdown(context.Background()) })
	for tab := 0; tab <= 2; tab++ {
		mEmpty.gatewayTab = tab
		ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				mEmpty.Render(p)
			})
		}, 1280, 800).Frame()
	}
}

func TestGatewayUIBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") && pathVal != "agent_deck/internal/modules/gateway" {
				t.Errorf("%s imports forbidden sibling module %q (must only import modules/gateway)", name, pathVal)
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

func TestGatewayStatusSnapshotAsyncDoesNotOverwriteReloadedHealth(t *testing.T) {
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{
		AppVersion: "1",
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub(InMemory) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = hub.Close()
	})

	uiQueue := make(chan func(), 32)
	h := newStubGatewayHost(false, hub)
	h.desktopMode = true
	h.onUpdateUI = func(fn func()) {
		uiQueue <- fn
	}
	h.UpdateConfig(func(cfg *appcfg.Config) {
		cfg.Gateway.ListenAddr = "127.0.0.1:0"
		cfg.Gateway.Enabled = false
		cfg.Gateway.Upstreams = []appcfg.GatewayUpstream{
			{
				ID:           "up-toggle",
				Name:         "Toggle Upstream",
				Protocol:     appcfg.ProtocolOpenAIChat,
				BaseURL:      "https://api.example.com/v1",
				APIKey:       "sk-test",
				DefaultModel: "gpt-5.4",
				Priority:     1,
				Weight:       100,
				Enabled:      false,
			},
		}
	})

	// 在 Init 之前预写入一条历史日志，使 StatsCached 与 Breakdown 均反映持久化的 1 条请求。
	if err := hub.Analytics.AppendGatewayLog(storage.GatewayLogRecord{
		Timestamp:      time.Now().UnixMilli(),
		AgentID:        "codex",
		RouteMode:      "routing",
		SourceProtocol: "openai_chat",
		TargetProtocol: "openai_chat",
		UpstreamName:   "Toggle Upstream",
		RequestModel:   "gpt-5.4",
		StatusCode:     200,
		LatencyMs:      120,
	}); err != nil {
		t.Fatalf("AppendGatewayLog failed: %v", err)
	}

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	// 初始化路由配置（上游处于禁用/不健康态），清零内存统计后发起异步快照同步。
	m.Reload()
	if len(m.gwHealth) != 1 || m.gwHealth[0].Healthy {
		t.Fatalf("expected initial disabled upstream unhealthy, got %+v", m.gwHealth)
	}
	m.gatewayStats = model.GatewayStatsSummary{}
	m.gwByAgent = nil

	m.syncGatewayStatusSnapshot()

	// 等待异步 DuckDB 查询将 UI 回调入队（暂不执行回调）。
	var queuedCB func()
	select {
	case queuedCB = <-uiQueue:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async syncGatewayStatusSnapshot UI callback")
	}

	// 场景 1：在旧查询 UI 回调执行前启用上游并热重载，健康状态应立即更新为健康。
	h.UpdateConfig(func(cfg *appcfg.Config) {
		cfg.Gateway.Upstreams[0].Enabled = true
	})
	m.Reload()
	if len(m.gwHealth) != 1 || !m.gwHealth[0].Healthy {
		t.Fatalf("expected upstream healthy immediately after Reload, got %+v", m.gwHealth)
	}

	// 旧的异步 DuckDB 查询回调到达 UI 线程：不得将健康状态覆写回 false，且应正常回写统计。
	queuedCB()
	if len(m.gwHealth) != 1 || !m.gwHealth[0].Healthy {
		t.Fatalf("stale async snapshot callback overwrote reloaded healthy status: %+v", m.gwHealth)
	}
	if m.gatewayStats.TotalRequests != 1 {
		t.Fatalf("expected persisted TotalRequests=1 from async stats callback, got %d", m.gatewayStats.TotalRequests)
	}

	// 场景 2：手动复位熔断器后，早先排队的异步统计回调同样不得覆盖最新健康状态。
	m.gwHealth[0].Healthy = false
	m.syncGatewayStatusSnapshot()
	select {
	case queuedCB = <-uiQueue:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second async syncGatewayStatusSnapshot UI callback")
	}
	m.resetUpstreamCircuitBreaker("up-toggle", "Toggle Upstream")
	if len(m.gwHealth) != 1 || !m.gwHealth[0].Healthy {
		t.Fatalf("expected upstream healthy after resetUpstreamCircuitBreaker, got %+v", m.gwHealth)
	}
	queuedCB()
	if len(m.gwHealth) != 1 || !m.gwHealth[0].Healthy {
		t.Fatalf("stale async snapshot callback overwrote circuit-breaker reset healthy status: %+v", m.gwHealth)
	}
}

func TestGatewayBeforeStorageRestoreRaceFreeWithQueuedStatusCallback(t *testing.T) {
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{
		AppVersion: "1",
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub(InMemory) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = hub.Close()
	})

	var (
		queueMu sync.Mutex
		queue   []func()
	)
	enqueue := func(fn func()) {
		queueMu.Lock()
		queue = append(queue, fn)
		queueMu.Unlock()
	}
	drainAll := func() {
		for {
			queueMu.Lock()
			if len(queue) == 0 {
				queueMu.Unlock()
				return
			}
			batch := queue
			queue = nil
			queueMu.Unlock()
			for _, fn := range batch {
				fn()
			}
		}
	}

	h := newStubGatewayHost(false, hub)
	h.desktopMode = true
	h.onUpdateUI = enqueue

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
		drainAll()
	})

	if err := m.Store().AppendLog(model.GatewayLogRow{
		Timestamp:  time.Now().UnixMilli(),
		AgentID:    "claude",
		StatusCode: 200,
		LatencyMs:  80,
	}); err != nil {
		t.Fatalf("AppendLog failed: %v", err)
	}

	// 多轮并发：模拟 UI 线程刷新快照/24h趋势并执行已入队 UI 回调，同时后台还原线程调用 BeforeStorageRestore。
	for round := 0; round < 20; round++ {
		m.syncGatewayStatusSnapshot()
		m.ensureGatewayHourlyLoaded(true)

		done := make(chan error, 1)
		go func() {
			done <- m.BeforeStorageRestore(context.Background())
		}()

		// 与 BeforeStorageRestore 的后台 gwStatusSeq.Add / gwHourlySeq.Add / setStore(nil) 并发排空 UI 回调
		for {
			drainAll()
			select {
			case berr := <-done:
				if berr != nil {
					t.Fatalf("round %d BeforeStorageRestore failed: %v", round, berr)
				}
				goto roundRestored
			default:
				time.Sleep(time.Millisecond)
			}
		}
	roundRestored:
		// 在 BeforeStorageRestore 之后把残留的过期回调全部执行，确认原子 seq 检查无竞态且跳过过期回写
		m.gatewayStats.TotalRequests = 999
		drainAll()
		if m.gatewayStats.TotalRequests != 999 {
			t.Fatalf("round %d stale queued callback overwrote stats after BeforeStorageRestore: got %d", round, m.gatewayStats.TotalRequests)
		}

		m.AfterStorageRestore(hub)
		drainAll()
		if m.gatewayStats.TotalRequests != 1 {
			t.Fatalf("round %d expected TotalRequests=1 after AfterStorageRestore, got %d", round, m.gatewayStats.TotalRequests)
		}
	}
}

func TestGatewayRevisionProviderTickNeedCheckerAndOAuthCacheInvalidation(t *testing.T) {
	h := newStubGatewayHost(false, nil)
	fx := sampleGatewayAgentsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	// 1. Verify GatewayRevisionProvider and TickNeedChecker interface compliance.
	port, ok := host.UseService[host.GatewayRuntimePort](h)
	if !ok || port == nil {
		t.Fatal("expected GatewayRuntimePort registered")
	}
	revProvider, ok := port.(host.GatewayRevisionProvider)
	if !ok {
		t.Fatal("expected GatewayRuntimePort to implement host.GatewayRevisionProvider")
	}
	var ticker host.TickNeedChecker = m

	// Stopped gateway never needs UI tick.
	if ticker.NeedsUITick(time.Now(), 3) {
		t.Fatal("stopped gateway should not request UI tick")
	}

	rev0 := revProvider.GatewayStatsRevision()
	if err := port.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	rev1 := revProvider.GatewayStatsRevision()
	if rev1 <= rev0 {
		t.Fatalf("expected revision to increase after Start: rev0=%d rev1=%d", rev0, rev1)
	}

	// Running idle gateway with 0 new requests and no active cooldown must return false (zero idle GPU repaints).
	if ticker.NeedsUITick(time.Now(), 1) || ticker.NeedsUITick(time.Now(), 3) {
		t.Fatal("idle running gateway must not request UI tick")
	}

	// Active breaker cooldown triggers NeedsUITick only on tick%3==0.
	m.setGatewayHealthUI(m.gw.HealthSnapshot())
	m.gwHasActiveCooldown.Store(true)
	if ticker.NeedsUITick(time.Now(), 1) {
		t.Fatal("NeedsUITick must stay false on non-multiple-of-3 ticks")
	}
	if !ticker.NeedsUITick(time.Now(), 3) {
		t.Fatal("NeedsUITick should return true on tick%3==0 when cooldown is active")
	}
	m.gwHasActiveCooldown.Store(false)

	// 2. OAuth pool cache updates immediately on AgentsRefreshedEvent without per-request disk reads.
	snap1 := m.oauthPoolCache.Load()
	if snap1 == nil || len((*snap1)["claude"]) != 1 || (*snap1)["claude"][0].cred.Token != "tok-claude-pool-1" {
		t.Fatalf("unexpected initial OAuth pool cache: %+v", snap1)
	}
	fx.savedAccounts[0].Files[0].Content = `{"claudeAiOauth":{"accessToken":"tok-claude-rotated-2"}}`
	uistore.Publish(h.Events(), host.AgentsRefreshedEvent{At: time.Now(), Count: len(fx.agents)})
	snap2 := m.oauthPoolCache.Load()
	if snap2 == nil || len((*snap2)["claude"]) != 1 || (*snap2)["claude"][0].cred.Token != "tok-claude-rotated-2" {
		t.Fatalf("expected OAuth pool cache refreshed immediately on AgentsRefreshedEvent, got %+v", snap2)
	}

	if err := port.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if revProvider.GatewayStatsRevision() <= rev1 {
		t.Fatal("expected revision to increase after Stop")
	}
}

func TestGatewayLogQueuePreservesAllRowsUnderBackpressure(t *testing.T) {
	// 1. Blocked consumer scenario: enqueue 2,000 rows while gwLogCh is not being drained;
	// verify 0 records are silently dropped or overwritten and strict FIFO order is maintained.
	m := New()
	m.gwLogCh = make(chan model.GatewayLogRow, gwLogQueueSize)
	m.gwLogWake = make(chan struct{}, 1)

	const total = 2000
	for i := 0; i < total; i++ {
		m.enqueueGatewayLog(model.GatewayLogRow{
			ID:           int64(i + 1),
			ResponseID:   "resp-" + strconv.Itoa(i),
			Timestamp:    int64(1733000000000 + i),
			AgentID:      "claude",
			RequestModel: "claude-sonnet-4-6",
			StatusCode:   200,
			InputTokens:  10,
			OutputTokens: 4,
		})
	}

	m.gwLogMu.Lock()
	overflowCount := len(m.gwLogOverflow) - m.gwLogOverflowHead
	chCount := len(m.gwLogCh)
	m.gwLogMu.Unlock()

	if chCount+overflowCount != total {
		t.Fatalf("expected all %d rows retained under backpressure, got ch=%d + overflow=%d = %d", total, chCount, overflowCount, chCount+overflowCount)
	}

	// Verify exact FIFO ordering across ch followed by overflow.
	seen := 0
	for len(m.gwLogCh) > 0 {
		row := <-m.gwLogCh
		want := "resp-" + strconv.Itoa(seen)
		if row.ResponseID != want {
			t.Fatalf("ch row %d out of order: got %q, want %q", seen, row.ResponseID, want)
		}
		seen++
	}
	for i := m.gwLogOverflowHead; i < len(m.gwLogOverflow); i++ {
		want := "resp-" + strconv.Itoa(seen)
		if m.gwLogOverflow[i].ResponseID != want {
			t.Fatalf("overflow row %d out of order: got %q, want %q", seen, m.gwLogOverflow[i].ResponseID, want)
		}
		seen++
	}
	if seen != total {
		t.Fatalf("expected %d rows drained in order, got %d", total, seen)
	}

	// 2. End-to-end drain with real worker + in-memory Hub persists all 2,000 rows on stopAndDrainGatewayLogWorker.
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{InMemory: true})
	if err != nil {
		t.Fatalf("OpenHub(InMemory) failed: %v", err)
	}
	defer hub.Close()

	h := newStubGatewayHost(false, hub)
	m2 := New()
	if err := m2.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	for i := 0; i < total; i++ {
		m2.enqueueGatewayLog(model.GatewayLogRow{
			ResponseID:   "persist-" + strconv.Itoa(i),
			Timestamp:    int64(1733000000000 + i),
			AgentID:      "claude",
			RequestModel: "claude-sonnet-4-6",
			StatusCode:   200,
			InputTokens:  10,
			OutputTokens: 4,
		})
	}
	m2.stopAndDrainGatewayLogWorker()

	stats, serr := m2.Store().Stats()
	if serr != nil {
		t.Fatalf("Store.Stats failed: %v", serr)
	}
	if stats.TotalRequests != total {
		t.Fatalf("expected %d persisted gateway log rows, got %d", total, stats.TotalRequests)
	}
}

func TestGatewayLogFIFOAcrossOverflowFlush(t *testing.T) {
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{InMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := newStubGatewayHost(false, hub)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	mk := func(i int) model.GatewayLogRow {
		return model.GatewayLogRow{Timestamp: 1733000000000, ResponseID: "fifo-" + strconv.Itoa(i), StatusCode: 200}
	}
	m.storeMu.Lock()
	m.gwLogMu.Lock()
	m.gwLogOverflow = append(m.gwLogOverflow, mk(0))
	m.gwLogMu.Unlock()
	m.gwLogWake <- struct{}{}
	took := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		m.gwLogMu.Lock()
		took = len(m.gwLogOverflow)-m.gwLogOverflowHead == 0
		m.gwLogMu.Unlock()
		if took {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !took {
		m.storeMu.Unlock()
		m.stopAndDrainGatewayLogWorker()
		t.Fatal("worker did not take first overflow")
	}
	for i := 1; i <= gwLogQueueSize+1; i++ {
		m.enqueueGatewayLog(mk(i))
	}
	m.storeMu.Unlock()
	m.stopAndDrainGatewayLogWorker()
	rows, err := hub.Analytics.ListGatewayLogs(gwLogQueueSize + 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != gwLogQueueSize+2 {
		t.Fatalf("lost rows %d", len(rows))
	}
	for i := 0; i < len(rows); i++ {
		got := rows[len(rows)-1-i].ResponseID
		want := "fifo-" + strconv.Itoa(i)
		if got != want {
			t.Errorf("persist order at %d: got %s want %s (new overflow overtook buffered main channel)", i, got, want)
			break
		}
	}
}
