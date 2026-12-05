package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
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
	"agent_deck/internal/modules/quickstart/relay_dir"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type mockQuickstartAgentsPort struct {
	agents       []registry.DiscoveredAgent
	versions     map[string]registry.AgentVersionInfo
	refreshCount int
}

func (p *mockQuickstartAgentsPort) Agents() []registry.DiscoveredAgent               { return p.agents }
func (p *mockQuickstartAgentsPort) AgentVersions() map[string]registry.AgentVersionInfo { return p.versions }
func (p *mockQuickstartAgentsPort) ConfigProfiles() []registry.ConfigProfile         { return nil }
func (p *mockQuickstartAgentsPort) SavedAccounts() []registry.SavedOAuthAccount      { return nil }
func (p *mockQuickstartAgentsPort) MCPServers() []appcfg.MCPServerConfig             { return nil }
func (p *mockQuickstartAgentsPort) RuleFiles() []model.RuleFile                      { return nil }
func (p *mockQuickstartAgentsPort) Skills() []model.SkillEntry                       { return nil }
func (p *mockQuickstartAgentsPort) RefreshAgents()                                   { p.refreshCount++ }
func (p *mockQuickstartAgentsPort) RefreshProfiles()                                 {}
func (p *mockQuickstartAgentsPort) RefreshAccounts()                                 {}
func (p *mockQuickstartAgentsPort) OpenCustomConfigModal(_ int)                      {}

type mockQuickstartGatewayPort struct {
	running bool
	addr    string
}

func (p *mockQuickstartGatewayPort) Running() bool                                          { return p.running }
func (p *mockQuickstartGatewayPort) Addr() string                                           { return p.addr }
func (p *mockQuickstartGatewayPort) Start() error                                           { p.running = true; return nil }
func (p *mockQuickstartGatewayPort) Stop() error                                            { p.running = false; return nil }
func (p *mockQuickstartGatewayPort) Reload()                                                {}
func (p *mockQuickstartGatewayPort) RecentLogs() []model.GatewayLogRow                      { return nil }
func (p *mockQuickstartGatewayPort) Stats() model.GatewayStatsSummary                       { return model.GatewayStatsSummary{} }
func (p *mockQuickstartGatewayPort) HourlyBuckets(_ int) ([]storage.HourlyBucket, error)    { return nil, nil }

type mockQuickstartEnvDoctorPort struct {
	openedAgents   []string
	openedRuntimes []string
}

func (p *mockQuickstartEnvDoctorPort) OpenAgentDoctor(agentID string) {
	p.openedAgents = append(p.openedAgents, agentID)
}
func (p *mockQuickstartEnvDoctorPort) OpenVersionsForRuntime(runtimeID string) {
	p.openedRuntimes = append(p.openedRuntimes, runtimeID)
}

type mockQuickstartHost struct {
	mu           sync.Mutex
	activeModule host.ModuleID
	cfg          appcfg.Config
	dataDir      string
	snapDir      string
	demo         bool
	locale       string
	query        string
	envs         []envscan.Environment
	services     *host.ServiceStore
	events       *uistore.EventBus
	overlays     *host.OverlayStack
	saveCoord    *host.SaveCoordinator

	agentsPort  *mockQuickstartAgentsPort
	gatewayPort *mockQuickstartGatewayPort
	envDocPort  *mockQuickstartEnvDoctorPort

	toasts      []host.ToastSpec
	confirms    []host.ConfirmSpec
	clipboard   []string
	changes     []appcfg.ChangeRecord
	navCalls    []host.ModuleID
	termOpens   []host.TerminalLaunchRequest
	saveConfigs int
}

func newMockQuickstartHost(t *testing.T, demo bool) *mockQuickstartHost {
	t.Helper()
	dir := t.TempDir()
	winEnv := envscan.Environment{
		ID:       "windows",
		Kind:     envscan.KindWindows,
		Label:    "Windows",
		HomeDir:  dir,
		OSFamily: "windows11",
	}
	cfg := appcfg.DefaultConfig()
	cfg.Gateway.AuthToken = "gw-secret-token"
	h := &mockQuickstartHost{
		activeModule: host.ModuleAgents,
		cfg:          cfg,
		dataDir:      dir,
		snapDir:      dir,
		demo:         demo,
		locale:       "en",
		envs:         []envscan.Environment{winEnv},
		services:     host.NewServiceStore(),
		events:       uistore.NewEventBus(),
		overlays:     &host.OverlayStack{},
		saveCoord:    host.NewSaveCoordinator(),
		agentsPort: &mockQuickstartAgentsPort{
			agents: []registry.DiscoveredAgent{
				{
					Key:        "windows:claude",
					Env:        winEnv,
					Spec:       registry.AgentSpec{ID: "claude", Name: "Claude Code"},
					Installed: true,
					HasCLI:    true,
					CLIPath:   `C:\Tools\claude.cmd`,
				},
			},
			versions: map[string]registry.AgentVersionInfo{
				"windows:claude": {InstalledVersion: "2.1.0"},
			},
		},
		gatewayPort: &mockQuickstartGatewayPort{
			running: true,
			addr:    "127.0.0.1:8787",
		},
		envDocPort: &mockQuickstartEnvDoctorPort{},
	}
	host.ProvideService[registry.AgentRuntimePort](h, h.agentsPort)
	host.ProvideService[host.GatewayRuntimePort](h, h.gatewayPort)
	host.ProvideService[host.EnvDoctorPort](h, h.envDocPort)
	return h
}

var _ host.HostContext = (*mockQuickstartHost)(nil)

func (h *mockQuickstartHost) ActiveModule() host.ModuleID { return h.activeModule }
func (h *mockQuickstartHost) Navigate(id host.ModuleID, _ any) {
	h.mu.Lock()
	h.activeModule = id
	h.navCalls = append(h.navCalls, id)
	h.mu.Unlock()
}
func (h *mockQuickstartHost) SetSidebarMode(_ string) {}
func (h *mockQuickstartHost) Confirm(spec host.ConfirmSpec) {
	h.mu.Lock()
	h.confirms = append(h.confirms, spec)
	h.mu.Unlock()
}
func (h *mockQuickstartHost) OpenFileLock(_ host.FileLockSpec) {}
func (h *mockQuickstartHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *mockQuickstartHost) Notify(_ host.NotificationSpec)                {}
func (h *mockQuickstartHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *mockQuickstartHost) UpdateUI(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *mockQuickstartHost) Config() appcfg.Config { return h.cfg }
func (h *mockQuickstartHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *mockQuickstartHost) SaveConfigAsync()          { h.mu.Lock(); h.saveConfigs++; h.mu.Unlock() }
func (h *mockQuickstartHost) Layout() appcfg.DataLayout { return appcfg.DataLayout{} }
func (h *mockQuickstartHost) DataDir() string           { return h.dataDir }
func (h *mockQuickstartHost) SnapDir() string           { return h.snapDir }
func (h *mockQuickstartHost) ConfigPath() string        { return "" }
func (h *mockQuickstartHost) Hub() *storage.Hub         { return nil }
func (h *mockQuickstartHost) Writable() bool            { return !h.demo }
func (h *mockQuickstartHost) IsDemo() bool              { return h.demo }
func (h *mockQuickstartHost) IsDev() bool               { return false }
func (h *mockQuickstartHost) DisableDesktop() bool      { return true }
func (h *mockQuickstartHost) IsRTL() bool               { return i18n.IsRTL(h.locale) }
func (h *mockQuickstartHost) IsCJK() bool               { return i18n.IsCJK(h.locale) }
func (h *mockQuickstartHost) EffectiveLocale() string   { return h.locale }
func (h *mockQuickstartHost) StartedAt() time.Time      { return time.Now() }
func (h *mockQuickstartHost) Query() string             { return h.query }
func (h *mockQuickstartHost) SetQuery(q string)         { h.query = q }
func (h *mockQuickstartHost) Window() *mygo.Window      { return nil }
func (h *mockQuickstartHost) Overlays() *host.OverlayStack {
	return h.overlays
}
func (h *mockQuickstartHost) Events() *uistore.EventBus    { return h.events }
func (h *mockQuickstartHost) Services() *host.ServiceStore { return h.services }
func (h *mockQuickstartHost) SaveQueues() *host.SaveCoordinator {
	return h.saveCoord
}
func (h *mockQuickstartHost) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		h.mu.Lock()
		h.termOpens = append(h.termOpens, req)
		h.mu.Unlock()
		return nil
	})
}
func (h *mockQuickstartHost) Editor() host.EditorPort { return nil }
func (h *mockQuickstartHost) CopyToClipboard(text string) {
	h.mu.Lock()
	h.clipboard = append(h.clipboard, text)
	h.mu.Unlock()
}
func (h *mockQuickstartHost) Environments() []envscan.Environment { return h.envs }
func (h *mockQuickstartHost) RefreshAll()                         {}
func (h *mockQuickstartHost) RecordChange(rec appcfg.ChangeRecord) {
	h.mu.Lock()
	h.changes = append(h.changes, rec)
	h.mu.Unlock()
}
func (h *mockQuickstartHost) RefreshChangeLogs()      {}
func (h *mockQuickstartHost) ShowAndFocus()           {}
func (h *mockQuickstartHost) RequestQuitForRelaunch() {}

func TestQuickstartFeatureContractAndPorts(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, false)
	mod := New()

	if mod.ID() != host.ModuleQuickstart {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleQuickstart)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleQuickstart || meta.Group != host.GroupAgents || meta.Icon == nil || meta.LabelKey == "" {
		t.Fatalf("unexpected Meta(): %+v", meta)
	}
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if !mod.state.Initialized || mod.state.Step != 1 || mod.state.TargetID != "claude" {
		t.Fatalf("unexpected initial state: %+v", mod.state)
	}
	if mod.relayDir == nil || len(mod.relayDir.List(relaydir.FilterOptions{IncludeDown: true})) == 0 {
		t.Fatalf("expected relayDir initialized with embedded catalog entries")
	}
	if len(quickstartTargets) < 40 {
		t.Fatalf("expected full quickstart target list, got %d", len(quickstartTargets))
	}

	// AgentRuntimePort 检测安装态
	installed, ver, loc := mod.quickstartTargetInstallStatus()
	if !installed || ver != "2.1.0" || loc != `C:\Tools\claude.cmd` {
		t.Fatalf("unexpected install status from AgentRuntimePort: installed=%v ver=%q loc=%q", installed, ver, loc)
	}

	// GatewayRuntimePort 一键填入本地聚合网关端点与令牌
	mod.useLocalGatewayEndpoint()
	if mod.state.BaseURL != "http://127.0.0.1:8787" {
		t.Fatalf("expected gateway BaseURL http://127.0.0.1:8787, got %q", mod.state.BaseURL)
	}
	if mod.state.APIKey != "gw-secret-token" {
		t.Fatalf("expected gateway auth token applied, got %q", mod.state.APIKey)
	}

	// TerminalPort 启动目标客户端
	mod.launchQuickstartTarget()
	if len(h.termOpens) != 1 || !strings.Contains(h.termOpens[0].Command, "claude") {
		t.Fatalf("expected TerminalPort.Open invoked with claude command, got %+v", h.termOpens)
	}

	// Commands 与 EnvDoctorPort 跨模块跳转
	cmds := mod.Commands()
	if len(cmds) < 4 {
		t.Fatalf("expected >=4 quickstart commands including env doctor, got %d", len(cmds))
	}
	var envCmd *host.CommandAction
	for i := range cmds {
		if cmds[i].ID == "quickstart.open_env_doctor" {
			envCmd = &cmds[i]
			break
		}
	}
	if envCmd == nil || envCmd.Execute == nil {
		t.Fatal("expected quickstart.open_env_doctor command when EnvDoctorPort is provided")
	}
	envCmd.Execute(nil)
	if len(h.envDocPort.openedAgents) != 1 || h.envDocPort.openedAgents[0] != "claude" {
		t.Fatalf("expected EnvDoctorPort.OpenAgentDoctor(claude), got %+v", h.envDocPort.openedAgents)
	}

	if mod.BeforeQuit(false) != nil {
		t.Fatal("expected BeforeQuit to return nil")
	}
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown err: %v", err)
	}
}

func TestQuickstartImportURIAndRouteReceiver(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 1. RouteReceiver 处理 agentdeck:// 导入链接
	importURI := relaydir.BuildAgentDeckImportURI(relaydir.ImportPayload{
		App:       "codex",
		Name:      "Acme Relay",
		Endpoint:  "https://relay.example.com/v1",
		APIKey:    "sk-test-import-1234",
		Model:     "gpt-5.4",
		FastModel: "gpt-5.4-mini",
		Group:     "pro",
	})
	mod.OnNavigate(importURI)
	if mod.state.Step != 4 {
		t.Fatalf("expected Step=4 after import URI, got %d", mod.state.Step)
	}
	if mod.state.TargetID != "codex" {
		t.Fatalf("expected TargetID=codex, got %q", mod.state.TargetID)
	}
	if !strings.Contains(mod.state.BaseURL, "https://relay.example.com/v1") {
		t.Fatalf("expected BaseURL from import URI, got %q", mod.state.BaseURL)
	}
	if mod.state.APIKey != "sk-test-import-1234" || mod.state.Model != "gpt-5.4" || mod.state.SelectedGroup != "pro" {
		t.Fatalf("unexpected imported fields: key=%q model=%q group=%q", mod.state.APIKey, mod.state.Model, mod.state.SelectedGroup)
	}
	if mod.state.SelectedRelayName != "Acme Relay" {
		t.Fatalf("expected SelectedRelayName=Acme Relay, got %q", mod.state.SelectedRelayName)
	}

	// 2. RouteReceiver 处理 *relaydir.ImportPayload
	mod.OnNavigate(&relaydir.ImportPayload{
		App:      "gemini",
		Name:     "Gemini Gateway",
		Endpoint: "https://gemini.example.com",
		APIKey:   "gem-key-999",
		Model:    "gemini-2.5-pro",
	})
	if mod.state.TargetID != "gemini" || mod.state.APIKey != "gem-key-999" || mod.state.Model != "gemini-2.5-pro" {
		t.Fatalf("unexpected state after *ImportPayload route: target=%q key=%q model=%q", mod.state.TargetID, mod.state.APIKey, mod.state.Model)
	}

	// 3. HandleImportURI 自动切回 quickstart 模块
	h.activeModule = host.ModuleAgents
	mod.HandleImportURI(importURI)
	if h.activeModule != host.ModuleQuickstart {
		t.Fatalf("expected HandleImportURI to navigate to ModuleQuickstart, got %q", h.activeModule)
	}

	// 4. 非法 URI 返回错误提示且不崩溃
	if ok := mod.applyImportURIInUI("agentdeck://v1/import?app=claude", false); ok {
		t.Fatal("expected malformed/incomplete import URI to fail")
	}
	if mod.state.ImportModal.ErrMsg == "" {
		t.Fatal("expected ImportModal.ErrMsg populated on invalid URI")
	}

	// 5. RouteReceiver 按目标 ID 切换客户端
	mod.OnNavigate("opencode")
	if mod.state.TargetID != "opencode" {
		t.Fatalf("expected TargetID=opencode after OnNavigate(opencode), got %q", mod.state.TargetID)
	}
}

func TestQuickstartOverlaysCustomRelaysAndDoctor(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())

	// 验证两个弹窗注册、阻断态与 Escape 语义
	if h.Overlays().HasBlockingModal() {
		t.Fatal("expected no blocking modal initially")
	}
	mod.state.ImportModal.Open = true
	if !h.Overlays().HasBlockingModal() || h.Overlays().TopOpenID() != "quickstart-import-modal" {
		t.Fatalf("expected quickstart-import-modal open on top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || mod.state.ImportModal.Open {
		t.Fatal("expected Escape to close quickstart-import-modal")
	}

	mod.state.SyncModal.Open = true
	mod.state.SyncModal.Busy = true
	if !h.Overlays().HandleEscape() || !mod.state.SyncModal.Open {
		t.Fatal("expected Escape to be swallowed while SyncModal is Busy")
	}
	mod.state.SyncModal.Busy = false
	if !h.Overlays().HandleEscape() || mod.state.SyncModal.Open {
		t.Fatal("expected Escape to close idle SyncModal")
	}

	// 自定义中转增改删
	mod.state.SyncModal.AddName = "My Custom Relay"
	mod.state.SyncModal.AddBaseURL = "https://custom.relay.test"
	mod.state.SyncModal.AddHomepage = "https://custom.relay.test"
	mod.state.SyncModal.AddProtocol = "anthropic"
	mod.addCustomUserRelayEntry()
	customs := mod.userCustomRelayEntries()
	if len(customs) != 1 || customs[0].Name != "My Custom Relay" {
		t.Fatalf("expected 1 custom relay added, got %+v", customs)
	}
	mod.startEditCustomUserRelay(customs[0])
	mod.state.SyncModal.AddName = "My Custom Relay v2"
	mod.addCustomUserRelayEntry()
	customs = mod.userCustomRelayEntries()
	if len(customs) != 1 || customs[0].Name != "My Custom Relay v2" {
		t.Fatalf("expected updated custom relay name, got %+v", customs)
	}
	mod.deleteCustomUserRelayEntry(customs[0])
	if len(mod.userCustomRelayEntries()) != 0 {
		t.Fatalf("expected custom relay deleted")
	}

	// 演示体检 + 环境变量冲突选择/忽略/恢复
	mod.seedDemoDoctor()
	if !mod.state.DoctorScanned || len(mod.state.Doctor.Checks) != 3 {
		t.Fatalf("expected 3 demo doctor checks, got scanned=%v checks=%d", mod.state.DoctorScanned, len(mod.state.Doctor.Checks))
	}
	mod.state.Doctor.Conflicts = []envConflictItem{
		{Name: "ANTHROPIC_BASE_URL", MaskedValue: "https://old.relay.test", Scope: doctorScopeUser, IsPreference: false},
		{Name: "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", MaskedValue: "1", Scope: doctorScopeUser, IsPreference: true},
	}
	mod.syncSelectedConflictsFromDoctor()
	sel := mod.selectedQuickstartConflicts()
	if len(sel) != 1 || sel[0].Name != "ANTHROPIC_BASE_URL" {
		t.Fatalf("expected only non-preference conflict selected by default, got %+v", sel)
	}
	mod.ignoreQuickstartEnvVar("ANTHROPIC_BASE_URL")
	if len(mod.state.Doctor.IgnoredConflicts) != 1 || len(mod.state.Doctor.Conflicts) != 1 {
		t.Fatalf("expected ANTHROPIC_BASE_URL moved to IgnoredConflicts, got active=%d ignored=%d", len(mod.state.Doctor.Conflicts), len(mod.state.Doctor.IgnoredConflicts))
	}
	mod.unignoreQuickstartEnvVar("ANTHROPIC_BASE_URL")
	if len(mod.state.Doctor.IgnoredConflicts) != 0 || len(mod.state.Doctor.Conflicts) != 2 {
		t.Fatalf("expected ANTHROPIC_BASE_URL restored from IgnoredConflicts, got active=%d ignored=%d", len(mod.state.Doctor.Conflicts), len(mod.state.Doctor.IgnoredConflicts))
	}

	// 安装方案覆盖代表性目标
	winEnv := h.Environments()[0]
	for _, tid := range []string{"claude", "codex", "gemini", "opencode", "grokbuild", "codex_desktop", "vscode_claude", "cursor"} {
		plan := buildRecommendedInstallPlan(tid, winEnv, true)
		if plan.InstallCmd == "" && plan.DownloadURL == "" && plan.StoreURL == "" {
			t.Fatalf("expected non-empty install command or URL for %s: %+v", tid, plan)
		}
	}
}

func TestQuickstartHeadlessRenderAllStepsAndModals(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())

	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		for step := 1; step <= 5; step++ {
			mod.state.Step = step
			mod.state.SyncModal.Open = false
			mod.state.ImportModal.Open = false
			tt := ui.NewTesterWith(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					mod.Render(c, pal)
				})
			}, 1280, 820, ui.TesterOptions{
				Dark: dark,
				Now:  time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			})
			tt.Frame()
			if len(tt.Texts()) == 0 {
				t.Fatalf("expected non-empty rendered text for step %d (dark=%v)", step, dark)
			}
		}

		// 渲染两个弹窗覆盖层
		mod.state.Step = 4
		mod.state.SyncModal.Open = true
		mod.state.ImportModal.Open = false
		ttSync := ui.NewTesterWith(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				mod.Render(c, pal)
				h.Overlays().RenderAll(c, pal)
			})
		}, 1280, 820, ui.TesterOptions{
			Dark: dark,
			Now:  time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
		})
		ttSync.Frame()
		if len(ttSync.Texts()) == 0 {
			t.Fatalf("expected non-empty render with SyncModal open (dark=%v)", dark)
		}

		mod.state.SyncModal.Open = false
		mod.state.ImportModal.Open = true
		ttImp := ui.NewTesterWith(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				mod.Render(c, pal)
				h.Overlays().RenderAll(c, pal)
			})
		}, 1280, 820, ui.TesterOptions{
			Dark: dark,
			Now:  time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
		})
		ttImp.Frame()
		if len(ttImp.Texts()) == 0 {
			t.Fatalf("expected non-empty render with ImportModal open (dark=%v)", dark)
		}
	}
}

func TestQuickstartUILayerBoundaryAndNoHardcodedCJK(t *testing.T) {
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
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") || strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/quickstart" &&
				!strings.HasPrefix(pathVal, "agent_deck/internal/modules/quickstart/") {
				t.Errorf("%s imports sibling module %q", name, pathVal)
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
