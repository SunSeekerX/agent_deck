package ui

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	"agent_deck/internal/kit/netproxy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/quickstart/model_fetch"
	"agent_deck/internal/modules/quickstart/relay_dir"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mockQuickstartAgentsPort struct {
	agents       []registry.DiscoveredAgent
	versions     map[string]registry.AgentVersionInfo
	refreshCount int
}

func (p *mockQuickstartAgentsPort) Agents() []registry.DiscoveredAgent { return p.agents }
func (p *mockQuickstartAgentsPort) AgentVersions() map[string]registry.AgentVersionInfo {
	return p.versions
}
func (p *mockQuickstartAgentsPort) ConfigProfiles() []registry.ConfigProfile    { return nil }
func (p *mockQuickstartAgentsPort) SavedAccounts() []registry.SavedOAuthAccount { return nil }
func (p *mockQuickstartAgentsPort) MCPServers() []appcfg.MCPServerConfig        { return nil }
func (p *mockQuickstartAgentsPort) RuleFiles() []model.RuleFile                 { return nil }
func (p *mockQuickstartAgentsPort) Skills() []model.SkillEntry                  { return nil }
func (p *mockQuickstartAgentsPort) RefreshAgents()                              { p.refreshCount++ }
func (p *mockQuickstartAgentsPort) RefreshProfiles()                            {}
func (p *mockQuickstartAgentsPort) RefreshAccounts()                            {}
func (p *mockQuickstartAgentsPort) OpenCustomConfigModal(_ int)                 {}

type mockQuickstartGatewayPort struct {
	running bool
	addr    string
}

func (p *mockQuickstartGatewayPort) Running() bool                     { return p.running }
func (p *mockQuickstartGatewayPort) Addr() string                      { return p.addr }
func (p *mockQuickstartGatewayPort) Start() error                      { p.running = true; return nil }
func (p *mockQuickstartGatewayPort) Stop() error                       { p.running = false; return nil }
func (p *mockQuickstartGatewayPort) Reload()                           {}
func (p *mockQuickstartGatewayPort) RecentLogs() []model.GatewayLogRow { return nil }
func (p *mockQuickstartGatewayPort) Stats() model.GatewayStatsSummary {
	return model.GatewayStatsSummary{}
}
func (p *mockQuickstartGatewayPort) HourlyBuckets(_ int) ([]storage.HourlyBucket, error) {
	return nil, nil
}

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
	allowDesktop bool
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
	uiQueue     chan func()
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
					Key:       "windows:claude",
					Env:       winEnv,
					Spec:      registry.AgentSpec{ID: "claude", Name: "Claude Code"},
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
	if fn == nil {
		return
	}
	if h.uiQueue != nil {
		h.uiQueue <- fn
		return
	}
	fn()
}

func (h *mockQuickstartHost) waitUIUntil(t *testing.T, timeout time.Duration, pred func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	for !pred() {
		select {
		case fn := <-h.uiQueue:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for queued UI update")
		}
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
func (h *mockQuickstartHost) DisableDesktop() bool      { return !h.allowDesktop }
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
	envCmd.Execute()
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
			tt := ui.NewTesterWith(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					mod.Render(pal)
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
		ttSync := ui.NewTesterWith(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
				h.Overlays().RenderAll(pal)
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
		ttImp := ui.NewTesterWith(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
				h.Overlays().RenderAll(pal)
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

func TestQuickstartFullHeightLayoutAndBottomEnvDock(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	wslEnv := envscan.Environment{
		ID:       "wsl:ubuntu",
		Kind:     envscan.KindWSL,
		Distro:   "Ubuntu",
		Label:    "WSL Ubuntu",
		HomeDir:  "/home/dev",
		OSFamily: "ubuntu",
	}
	h.envs = append(h.envs, wslEnv)

	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	pal := uikit.PaletteFor(true)

	// 1. 全 5 步底部停靠坞均常驻「目标运行环境」且贴底，非 Step 1 也能直接点击切换
	const viewW, viewH = 1280, 960
	for step := 1; step <= 5; step++ {
		mod.state.Step = step
		tt := ui.NewTesterWith(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
			})
		}, viewW, viewH, ui.TesterOptions{
			Dark: true,
			Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		})
		tt.Frame()

		winRect, okWin := tt.Find("Windows")
		wslRect, okWSL := tt.Find("WSL Ubuntu")
		if !okWin || !okWSL {
			t.Fatalf("step %d: expected bottom env dock chips for Windows and WSL Ubuntu, okWin=%v okWSL=%v", step, okWin, okWSL)
		}
		if winRect.Y < viewH-110 || wslRect.Y < viewH-110 {
			t.Fatalf("step %d: expected env dock pinned near bottom of %dpx viewport, got winY=%.1f wslY=%.1f", step, viewH, winRect.Y, wslRect.Y)
		}
		if step == 3 {
			tt.ClickAt(ui.Point{X: wslRect.X + wslRect.W/2, Y: wslRect.Y + wslRect.H/2})
			tt.Frame()
			if mod.state.EnvID != "wsl:ubuntu" {
				t.Fatalf("step 3: expected clicking bottom env dock chip to switch EnvID to wsl:ubuntu, got %q", mod.state.EnvID)
			}
			tt.ClickAt(ui.Point{X: winRect.X + winRect.W/2, Y: winRect.Y + winRect.H/2})
			tt.Frame()
			if mod.state.EnvID != "windows" {
				t.Fatalf("step 3: expected clicking Windows chip to switch back to windows, got %q", mod.state.EnvID)
			}
		}
	}

	// 2. Step 1 列表取消 284px 硬高度上限：高视口下客户端网格纵向跨度显著大于旧版 284px 且位于底部停靠坞之上
	mod.state.Step = 1
	mod.state.TargetCategory = "all"
	mod.state.TargetSearch = ""
	tt1 := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1280, 960, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	})
	tt1.Frame()

	firstRect, okFirst := tt1.Find(i18n.T(quickstartTargets[0].TitleKey))
	// 选第 20 款客户端检查其在高视口下直接可见且处于旧 284px 限制之外
	midRect, okMid := tt1.Find(i18n.T(quickstartTargets[19].TitleKey))
	dockEnvRect, okDock := tt1.Find("Windows")
	if !okFirst || !okMid || !okDock {
		t.Fatalf("step 1 full-height grid lookup failed: first=%v mid=%v dock=%v", okFirst, okMid, okDock)
	}
	if midRect.Y+midRect.H-firstRect.Y <= 300 {
		t.Fatalf("step 1 grid vertical span too small (%.1fpx), expected >300px without 284px cap", midRect.Y+midRect.H-firstRect.Y)
	}
	if midRect.Y >= dockEnvRect.Y {
		t.Fatalf("step 1 grid item (Y=%.1f) should render above bottom env dock (Y=%.1f)", midRect.Y, dockEnvRect.Y)
	}

	// 3. Step 4 极矮窗口回退单滚与阿拉伯语 RTL 渲染回归
	mod.state.Step = 4
	ttCompact := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
		})
	}, 1080, 500, ui.TesterOptions{
		Dark: false,
		Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	})
	ttCompact.Frame()
	if _, ok := ttCompact.Find("Windows"); !ok {
		t.Fatal("step 4 compact viewport: expected bottom env dock visible")
	}

	i18n.SetActive("ar")
	h.locale = "ar"
	for step := 1; step <= 5; step++ {
		mod.state.Step = step
		ttRTL := ui.NewTesterWith(func() {
			c := ui.Current()
			c.Root().Lang("ar").Direction(ui.RightToLeft)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.Render(pal)
			})
		}, 1280, 820, ui.TesterOptions{
			Dark: true,
			Now:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		})
		ttRTL.Frame()
		if len(ttRTL.Texts()) == 0 {
			t.Fatalf("step %d RTL: expected non-empty rendered text", step)
		}
	}
}

func TestQuickstartStep4ExpandedRelayPaneAndModelPickerCombobox(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())
	pal := uikit.PaletteFor(true)

	// 1. 常规与大屏下「选择站点」默认自适应比例大幅提升至 ~70%-76%
	mod.state.Step = 4
	mod.state.TargetID = "claude"
	tt1080 := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
			h.Overlays().RenderAll(pal)
		})
	}, 1600, 1040, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 12, 35, 0, 0, time.UTC),
	})
	tt1080.Frame()
	if mod.state.Step4SplitRatio < 70 {
		t.Fatalf("expected expanded Step4SplitRatio >= 70 on 1040px viewport, got %.1f", mod.state.Step4SplitRatio)
	}

	// 手动拖曳标志开启后保持用户比例不被自动覆盖
	mod.state.Step4SplitTouched = true
	mod.state.Step4SplitRatio = 62
	tt1080.Frame()
	if mod.state.Step4SplitRatio != 62 {
		t.Fatalf("expected user-dragged Step4SplitRatio preserved at 62, got %.1f", mod.state.Step4SplitRatio)
	}

	// 2. 未拉取实时模型时，各字段均可打开预设列表并支持搜索与自定义模型
	mod.state.TargetID = "universal"
	mod.state.FetchResult = nil
	presetMain, isLive := mod.quickstartModelOptionsForField("model", "")
	if isLive || len(presetMain) == 0 {
		t.Fatalf("expected non-empty preset models before fetch, isLive=%v len=%d", isLive, len(presetMain))
	}
	presetCodex, _ := mod.quickstartModelOptionsForField("codex", "gpt")
	if len(presetCodex) == 0 || !strings.Contains(strings.ToLower(presetCodex[0].ID), "gpt") {
		t.Fatalf("expected gpt preset models for codex field, got %+v", presetCodex)
	}

	// 3. 拉取实时模型后，按字段智能排序并支持浮层内点击回写与 Escape 关闭
	mod.state.FetchResult = &modelfetch.FetchResult{
		Models: []modelfetch.ModelInfo{
			{ID: "claude-opus-4-6", OwnedBy: "anthropic"},
			{ID: "claude-haiku-4-5-20251001", OwnedBy: "anthropic"},
			{ID: "gpt-5.4", OwnedBy: "openai"},
			{ID: "gemini-2.5-pro", OwnedBy: "google"},
		},
	}
	liveFast, isLive := mod.quickstartModelOptionsForField("fast", "")
	if !isLive || len(liveFast) != 4 || !strings.Contains(strings.ToLower(liveFast[0].ID), "haiku") {
		t.Fatalf("expected haiku prioritized for fast field, isLive=%v opts=%+v", isLive, liveFast)
	}
	liveGemini, _ := mod.quickstartModelOptionsForField("gemini", "")
	if len(liveGemini) != 4 || !strings.Contains(strings.ToLower(liveGemini[0].ID), "gemini") {
		t.Fatalf("expected gemini prioritized for gemini field, opts=%+v", liveGemini)
	}

	// 打开快速模型下拉选择器并经 OverlayStack 渲染点击回写
	mod.openQuickstartModelPicker("fast")
	if !h.Overlays().HasBlockingModal() || h.Overlays().TopOpenID() != "quickstart-model-picker" {
		t.Fatalf("expected quickstart-model-picker active on overlay stack, got %q", h.Overlays().TopOpenID())
	}
	ttPicker := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
			h.Overlays().RenderAll(pal)
		})
	}, 1440, 900, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 12, 35, 0, 0, time.UTC),
	})
	ttPicker.Frame()
	optRect, okOpt := ttPicker.Find("claude-haiku-4-5-20251001")
	if !okOpt {
		t.Fatal("expected claude-haiku-4-5-20251001 option rendered in model picker overlay")
	}
	ttPicker.ClickAt(ui.Point{X: optRect.X + optRect.W/2, Y: optRect.Y + optRect.H/2})
	ttPicker.Frame()
	if mod.state.FastModel != "claude-haiku-4-5-20251001" || mod.state.ModelPicker.Open {
		t.Fatalf("expected clicking option to set FastModel and close picker, got fast=%q open=%v", mod.state.FastModel, mod.state.ModelPicker.Open)
	}

	// 搜索未命中时渲染自定义模型按钮并支持 Escape 关闭
	mod.openQuickstartModelPicker("codex")
	mod.state.ModelPicker.Search = "my-custom-codex-v2"
	uikit.BumpUI()
	ttPicker.Frame()
	if !ttPicker.HasText("my-custom-codex-v2") {
		t.Fatal("expected custom model action rendered for unmatched search term")
	}
	if !h.Overlays().HandleEscape() || mod.state.ModelPicker.Open {
		t.Fatal("expected Escape to close model picker overlay")
	}
}

func TestQuickstartStep4DevDockAndTallDividerDrag(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	h.envs = append(h.envs, envscan.Environment{
		ID:       "wsl:ubuntu",
		Kind:     envscan.KindWSL,
		Distro:   "Ubuntu",
		Label:    "WSL Ubuntu",
		HomeDir:  "/home/dev",
		OSFamily: "ubuntu",
	})
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	pal := uikit.PaletteFor(true)
	mod.state.Step = 4
	mod.state.TargetID = "claude"

	// 1. 复现 1080×680 窗口 + 默认 62/38 底部调试分栏：应自动切入单层紧凑滚动且表单不被底部环境坞遮挡
	devSplit := ui.NewSignal[float32](62)
	ttDev := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
				ui.Box().Style(s.Width(204), s.Height(s.Fill), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
					ui.Box().Style(s.Height(46), s.Width(s.Fill), s.NoShrink(true))
					ui.SplitVerticalPercent(devSplit,
						func() {
							ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
								mod.Render(pal)
							})
						},
						func() {
							ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
						},
					).Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 170}).Key("test-dev-dock").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				})
			})
			ui.Box().Style(s.Height(26), s.Width(s.Fill), s.NoShrink(true))
		})
	}, 1080, 680, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC),
	})
	ttDev.Frame()
	if !mod.state.Step4RenderedCompact {
		t.Fatalf("expected compact single-scroll layout under 1080x680 dev dock, got bodyH=%.1f compact=%v", mod.state.Step4RenderedBodyH, mod.state.Step4RenderedCompact)
	}

	dockRect, okDock := ttDev.Find("Windows")
	if !okDock || dockRect.W <= 0 || dockRect.H <= 0 {
		t.Fatalf("expected visible bottom env dock chip under dev dock, ok=%v rect=%+v", okDock, dockRect)
	}

	// 紧凑模式下默认收起站点卡片列表，使表单在 1080×680 调试分栏下首屏直接可见，向下滚轮也能无遮挡操作主力模型输入框
	baseURLField, okURL := ttDev.Find(i18n.T("t_quickstart_field_base_url"))
	if !okURL || baseURLField.Y+baseURLField.H > dockRect.Y {
		t.Fatalf("expected Base URL field directly visible above bottom env dock, ok=%v field=%+v dock=%+v", okURL, baseURLField, dockRect)
	}
	for i := 0; i < 4; i++ {
		ttDev.Scroll(ui.Point{X: baseURLField.X + 100, Y: baseURLField.Y + 5}, 0, 120)
		ttDev.Frame()
	}
	modelInp, okModel := ttDev.AccessByRole(ui.RoleTextField, i18n.T("t_quickstart_field_model"))
	if !okModel || modelInp.Bounds.W <= 0 || modelInp.Bounds.H <= 0 || modelInp.Offscreen {
		t.Fatalf("expected primary model text field visible under dev dock, ok=%v info=%+v dock=%+v", okModel, modelInp, dockRect)
	}
	if modelInp.Bounds.Y+modelInp.Bounds.H > dockRect.Y-4 {
		t.Fatalf("primary model input (bottom=%.1f) overlapped by bottom env dock (top=%.1f)", modelInp.Bounds.Y+modelInp.Bounds.H, dockRect.Y)
	}

	// 2. 多环境（8 个环境）下底部环境停靠坞不侵占全部主高度，表单仍可操作
	hMany := newMockQuickstartHost(t, true)
	for i := 1; i <= 7; i++ {
		hMany.envs = append(hMany.envs, envscan.Environment{
			ID:       fmt.Sprintf("wsl:distro%d", i),
			Kind:     envscan.KindWSL,
			Distro:   fmt.Sprintf("Distro%d", i),
			Label:    fmt.Sprintf("WSL Distro %d", i),
			HomeDir:  fmt.Sprintf("/home/dev%d", i),
			OSFamily: "ubuntu",
		})
	}
	modMany := New()
	if err := modMany.Init(hMany); err != nil {
		t.Fatalf("Init many envs failed: %v", err)
	}
	modMany.state.Step = 4
	ttMany := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			modMany.Render(pal)
		})
	}, 1080, 680, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC),
	})
	ttMany.Frame()
	if !ttMany.HasText(i18n.T("t_quickstart_key_section_title")) {
		t.Fatal("expected Step 4 form section rendered cleanly with many environments")
	}

	// 3. 1440×2000 高窗口下将分隔条拖向底部边界（>84%）与顶部边界（<20%），比例绝不跳回默认 76%
	modTall := New()
	if err := modTall.Init(h); err != nil {
		t.Fatalf("Init tall failed: %v", err)
	}
	modTall.state.Step = 4
	ttTall := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			modTall.Render(pal)
		})
	}, 1440, 2000, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC),
	})
	ttTall.Frame()
	formHdrRect, okHdr := ttTall.Find(i18n.T("t_quickstart_key_section_title"))
	if !okHdr {
		t.Fatal("expected Step 4 form header in tall viewport")
	}
	findDividerY := func(tt *ui.Tester, aroundY float32) float32 {
		for y := aroundY - 36; y <= aroundY; y += 2 {
			tt.MoveTo(ui.Point{X: 720, Y: y})
			if cur := tt.Cursor(); cur != s.CursorDefault && cur != s.CursorText && cur != s.CursorPointer {
				return y
			}
		}
		return aroundY - 18
	}

	// 精确定位分隔条中心，拖向底部边界（>84%）验证比例不跳回默认 76%
	dragX := float32(720)
	dividerY := findDividerY(ttTall, formHdrRect.Y)
	ttTall.Press(ui.Point{X: dragX, Y: dividerY}, 0)
	ttTall.MoveTo(ui.Point{X: dragX, Y: 1740})
	ttTall.Release(ui.Point{X: dragX, Y: 1740})
	ttTall.Frame()
	ttTall.Frame()
	if !modTall.state.Step4SplitTouched {
		t.Fatalf("expected Step4SplitTouched true after dragging tall divider at y=%.1f", dividerY)
	}
	if modTall.state.Step4SplitRatio <= 84 {
		t.Fatalf("expected tall divider drag near bottom to persist >84%% without resetting to 76%%, got %.2f%%", modTall.state.Step4SplitRatio)
	}

	// 再拖向顶部边界（<20%）也应稳定保持
	formHdrRect2, okHdr2 := ttTall.Find(i18n.T("t_quickstart_key_section_title"))
	if !okHdr2 {
		t.Fatal("expected Step 4 form header after bottom drag")
	}
	dividerY2 := findDividerY(ttTall, formHdrRect2.Y)
	ttTall.Press(ui.Point{X: dragX, Y: dividerY2}, 0)
	ttTall.MoveTo(ui.Point{X: dragX, Y: 340})
	ttTall.Release(ui.Point{X: dragX, Y: 340})
	ttTall.Frame()
	ttTall.Frame()
	if modTall.state.Step4SplitRatio >= 20 {
		t.Fatalf("expected tall divider drag near top to persist <20%% without resetting, got %.2f%%", modTall.state.Step4SplitRatio)
	}
}

func TestQuickstartUniversalProtocolScopedModelsAndEmptyCatalog(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	// 1. 模拟支持 modelsByType 的多协议中转站，验证全套模式下各字段严格读取自身协议模型目录
	srvScoped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1beta/models" {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data": [
					{"id": "claude-model", "owned_by": "anthropic"},
					{"id": "codex-model", "owned_by": "openai"},
					{"id": "gemini-model", "owned_by": "google"}
				],
				"modelsByType": {
					"claude_code": ["claude-model"],
					"codex": ["codex-model"],
					"gemini": ["gemini-model"]
				}
			}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srvScoped.Close()

	h := newMockQuickstartHost(t, false)
	h.uiQueue = make(chan func(), 16)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.setQuickstartTarget("universal")
	mod.syncQuickstartDerivedBaseURLs(srvScoped.URL)
	mod.state.APIKey = "sk-test-universal"
	mod.state.LastAPIKey = "sk-test-universal"
	mod.fetchQuickstartModelsAndInspectAsync()

	h.waitUIUntil(t, 5*time.Second, func() bool {
		return !mod.state.FetchingModels && len(mod.state.FetchResultsByProto) == 3
	})

	claudeOpts, claudeLive := mod.quickstartModelOptionsForField("model", "")
	codexOpts, codexLive := mod.quickstartModelOptionsForField("codex", "")
	geminiOpts, geminiLive := mod.quickstartModelOptionsForField("gemini", "")
	if !claudeLive || len(claudeOpts) != 1 || claudeOpts[0].ID != "claude-model" {
		t.Fatalf("unexpected universal claude options: live=%v opts=%+v", claudeLive, claudeOpts)
	}
	if !codexLive || len(codexOpts) != 1 || codexOpts[0].ID != "codex-model" {
		t.Fatalf("unexpected universal codex options: live=%v opts=%+v", codexLive, codexOpts)
	}
	if !geminiLive || len(geminiOpts) != 1 || geminiOpts[0].ID != "gemini-model" {
		t.Fatalf("unexpected universal gemini options: live=%v opts=%+v", geminiLive, geminiOpts)
	}

	// 若主 FetchResult 被替换为成功的空协议目录（即使分槽残留旧引用），主字段仍应严格返回空实时目录而非预设
	mod.state.FetchResult = &modelfetch.FetchResult{ProtocolScoped: true}
	mod.state.FetchErr = ""
	emptyMain, emptyLive := mod.quickstartModelOptionsForField("model", "")
	if !emptyLive || len(emptyMain) != 0 {
		t.Fatalf("expected replaced empty FetchResult to yield empty live catalog, got live=%v opts=%+v", emptyLive, emptyMain)
	}

	// 2. 模拟接口成功返回空模型集合（或协议桶为空），绝不能回退展示内置预设模型
	srvEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1beta/models" {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data": [], "modelsByType": {"claude_code": [], "codex": [], "gemini": []}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srvEmpty.Close()

	mod.syncQuickstartDerivedBaseURLs(srvEmpty.URL)
	mod.invalidateQuickstartModelAndInspectState(false)
	mod.fetchQuickstartModelsAndInspectAsync()

	h.waitUIUntil(t, 5*time.Second, func() bool {
		return !mod.state.FetchingModels && len(mod.state.FetchResultsByProto) == 3
	})
	for _, field := range []string{"model", "fast", "codex", "gemini"} {
		opts, live := mod.quickstartModelOptionsForField(field, "")
		if !live || len(opts) != 0 {
			t.Fatalf("field %q: expected live empty catalog (live=true len=0), got live=%v len=%d opts=%+v", field, live, len(opts), opts)
		}
	}

	// 打开下拉框渲染时应展示实时空目录提示，而非预设提示
	mod.RegisterOverlays(h.Overlays())
	mod.openQuickstartModelPicker("codex")
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(uikit.PaletteFor(true))
			h.Overlays().RenderAll(uikit.PaletteFor(true))
		})
	}, 1280, 820, ui.TesterOptions{Dark: true})
	tt.Frame()
	if !tt.HasText(i18n.T("t_quickstart_model_picker_live_empty")) {
		t.Fatal("expected live empty catalog notice in model picker overlay")
	}
	if tt.HasText(i18n.T("t_quickstart_model_picker_preset_hint")) {
		t.Fatal("did not expect preset hint when live empty catalog succeeded")
	}
}

func TestQuickstartManualSelectionNotOverwrittenByPendingFetch(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	reqStarted := make(chan struct{}, 1)
	releaseResp := make(chan struct{})
	srvSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			select {
			case reqStarted <- struct{}{}:
			default:
			}
			<-releaseResp
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data": [
					{"id": "claude-sonnet-4-5-20250929", "owned_by": "anthropic"},
					{"id": "claude-haiku-4-5-20251001", "owned_by": "anthropic"}
				]
			}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srvSlow.Close()

	h := newMockQuickstartHost(t, false)
	h.uiQueue = make(chan func(), 16)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.setQuickstartTarget("claude")
	mod.syncQuickstartDerivedBaseURLs(srvSlow.URL)
	mod.state.APIKey = "sk-test-pending"
	mod.state.LastAPIKey = "sk-test-pending"
	mod.state.Model = "initial-model"
	mod.state.FastModel = "initial-fast"
	mod.syncQuickstartModelEditTrackers()

	mod.fetchQuickstartModelsAndInspectAsync()
	select {
	case <-reqStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow models request to start")
	}

	// 在途刷新尚未返回时，用户通过模型选择器明确确认自定义模型与快速模型
	mod.applyQuickstartModelSelection("model", "my-confirmed-custom-model")
	mod.applyQuickstartModelSelection("fast", "my-confirmed-fast-model")

	close(releaseResp)
	h.waitUIUntil(t, 5*time.Second, func() bool {
		return !mod.state.FetchingModels && mod.state.FetchResult != nil
	})

	if mod.state.FetchingModels || mod.state.FetchResult == nil || len(mod.state.FetchResult.Models) != 2 {
		t.Fatalf("expected pending fetch to complete and populate live catalog, fetching=%v res=%+v", mod.state.FetchingModels, mod.state.FetchResult)
	}
	if mod.state.Model != "my-confirmed-custom-model" {
		t.Fatalf("user-confirmed Model was overwritten by pending fetch: got %q", mod.state.Model)
	}
	if mod.state.FastModel != "my-confirmed-fast-model" {
		t.Fatalf("user-confirmed FastModel was overwritten by pending fetch: got %q", mod.state.FastModel)
	}
}

func TestQuickstartPerformanceCachesAndVirtualizedModelPicker(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())

	// 1. F5C: quickstartFilteredRelays caches across repeated calls and busts on query/revision change.
	r1 := mod.quickstartFilteredRelays()
	r2 := mod.quickstartFilteredRelays()
	if len(r1) == 0 || &r1[0] != &r2[0] {
		t.Fatal("expected quickstartFilteredRelays to return memoized slice on unchanged inputs")
	}
	prevRev := mod.relayDir.Revision()
	if err := mod.relayDir.AddUserEntry(relaydir.RelayEntry{
		Name:      "Cache Bust Relay",
		Tier:      relaydir.TierCommunity,
		Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolAnthropicMessages: "https://cache-bust.example.com"},
		Protocols: []appcfg.Protocol{appcfg.ProtocolAnthropicMessages},
	}); err != nil {
		t.Fatalf("AddUserEntry failed: %v", err)
	}
	if mod.relayDir.Revision() <= prevRev {
		t.Fatal("expected relayDir.Revision() to increment after AddUserEntry")
	}
	r3 := mod.quickstartFilteredRelays()
	if len(r3) == len(r1) && &r3[0] == &r1[0] {
		t.Fatal("expected quickstartFilteredRelays cache to invalidate on relayDir revision change")
	}

	// 2. F9: quickstartModelOptionsForField caches 500+ model catalog and virtualized ui.List renders cleanly.
	many := make([]modelfetch.ModelInfo, 500)
	for i := range many {
		many[i] = modelfetch.ModelInfo{
			ID:      fmt.Sprintf("claude-bench-model-%03d", i),
			OwnedBy: "anthropic",
		}
	}
	mod.state.FetchSeq++
	mod.state.FetchResult = &modelfetch.FetchResult{Models: many}
	o1, live1 := mod.quickstartModelOptionsForField("model", "")
	o2, live2 := mod.quickstartModelOptionsForField("model", "")
	if !live1 || !live2 || len(o1) != 500 || &o1[0] != &o2[0] {
		t.Fatalf("expected memoized 500-model option slice, live=(%v,%v) len=%d", live1, live2, len(o1))
	}
	o3, _ := mod.quickstartModelOptionsForField("model", "499")
	if len(o3) != 1 || o3[0].ID != "claude-bench-model-499" {
		t.Fatalf("expected search filter to bust model options cache, got %+v", o3)
	}

	mod.openQuickstartModelPicker("model")
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(uikit.PaletteFor(true))
			h.Overlays().RenderAll(uikit.PaletteFor(true))
		})
	}, 1280, 820, ui.TesterOptions{Dark: true})
	tt.Frame()
	if !tt.HasText("claude-bench-model-000") {
		t.Fatal("expected virtualized model picker list to render top visible model")
	}

	// 3. F5B: quickstartTargetInstallStatus reads cached LookPath result without synchronous exec.LookPath.
	mod.state.TargetID = "codex"
	mod.state.lookPathCacheKey = quickstartLookPathCacheKey{
		targetID:  "codex",
		envID:     mod.quickstartActiveEnv().ID,
		cmd:       "codex",
		checkedAt: mod.state.InstallCheckedAt.UnixNano(),
	}
	mod.state.lookPathCacheValid = true
	mod.state.lookPathCacheFound = true
	mod.state.lookPathCachePath = `C:\Tools\codex.cmd`
	inst, _, loc := mod.quickstartTargetInstallStatus()
	if !inst || loc != `C:\Tools\codex.cmd` {
		t.Fatalf("expected cached LookPath install status, got inst=%v loc=%q", inst, loc)
	}
}

func TestQuickstartReactivityStepperAndLiveSearch(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.RegisterOverlays(h.Overlays())
	pal := uikit.PaletteFor(true)

	mod.state.Step = 1
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.Render(pal)
			h.Overlays().RenderAll(pal)
		})
	}, 1280, 860, ui.TesterOptions{
		Dark: true,
		Now:  time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
	})
	tt.Frame()

	// Typing in Step 1 target search filters live without losing focus
	searchField, ok := tt.AccessByRole(ui.RoleTextField, i18n.T("t_quickstart_target_search_ph"))
	if !ok {
		t.Fatal("expected Step 1 target search field")
	}
	tt.ClickAt(searchField.Bounds.Center())
	tt.Type("codex")
	tt.Frame()
	if mod.state.TargetSearch != "codex" {
		t.Fatalf("expected TargetSearch='codex', got %q", mod.state.TargetSearch)
	}
	if !tt.HasText(i18n.T("t_quickstart_target_codex")) {
		t.Fatal("expected Codex CLI to remain visible after live target search")
	}

	// Clicking Step 4 in stepper navigates interactively
	if err := tt.Click(i18n.T("t_quickstart_step4_short")); err != nil {
		t.Fatalf("click Step 4 stepper button: %v", err)
	}
	if tt.FrameRequested() {
		tt.Frame()
	}
	if mod.state.Step != 4 {
		t.Fatalf("expected Step=4 after clicking stepper, got %d", mod.state.Step)
	}

	// Opening model picker and typing live shows custom model action without dropping focus
	mod.openQuickstartModelPicker("model")
	tt.Frame()
	mpSearch, ok := tt.AccessByRole(ui.RoleTextField, i18n.T("t_quickstart_model_filter_placeholder"))
	if !ok {
		t.Fatal("expected model picker search input")
	}
	tt.ClickAt(mpSearch.Bounds.Center())
	tt.Type("custom-live-model")
	tt.Frame()
	if mod.state.ModelPicker.Search != "custom-live-model" {
		t.Fatalf("expected ModelPicker.Search='custom-live-model', got %q", mod.state.ModelPicker.Search)
	}
	if !tt.HasText(i18n.Tf("t_quickstart_model_picker_use_custom", i18n.Args{"model": "custom-live-model"})) {
		t.Fatal("expected live custom model action button after typing in model picker search")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("Quickstart untracked signal reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("Quickstart owned writes: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("Quickstart static effects: %v", se)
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

func TestQuickstartDefaultPreservesExistingWindowsCodexSandbox(t *testing.T) {
	h := newMockQuickstartHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.initQuickstartWorkspace()
	m.state.TargetID = "codex"
	m.state.BaseURL = "https://nexus.itssx.com/api/common/v1"
	m.state.APIKey = "sk-quickstart-preserve"
	m.state.Model = "gpt-5.4"

	req := m.buildQuickstartApplyRequest()
	if req.CodexWindowsSandbox != "" {
		t.Fatalf("expected default CodexWindowsSandbox empty to preserve user config, got %q", req.CodexWindowsSandbox)
	}

	// 1. 已有 elevated / mxc 配置时，默认 Quickstart 不静默覆盖
	for _, existing := range []string{"elevated", "mxc"} {
		home := t.TempDir()
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, []byte("[windows]\nsandbox = \""+existing+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		caseReq := req
		caseReq.Env = envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home}
		if _, err := registry.ApplyQuickstartConfig(caseReq, filepath.Join(t.TempDir(), "snaps"), 5); err != nil {
			t.Fatalf("ApplyQuickstartConfig(%s) failed: %v", existing, err)
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `sandbox = "`+existing+`"`) {
			t.Fatalf("Quickstart default silently overwrote existing [windows].sandbox=%s:\n%s", existing, string(raw))
		}
	}

	// 2. 全新配置（无 [windows].sandbox）仍默认写入安全的 unelevated
	freshHome := t.TempDir()
	freshReq := req
	freshReq.Env = envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: freshHome}
	if _, err := registry.ApplyQuickstartConfig(freshReq, filepath.Join(t.TempDir(), "snaps"), 5); err != nil {
		t.Fatalf("ApplyQuickstartConfig(fresh) failed: %v", err)
	}
	freshRaw, err := os.ReadFile(filepath.Join(freshHome, ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(freshRaw), `sandbox = "unelevated"`) {
		t.Fatalf("expected fresh config to default to unelevated, got:\n%s", string(freshRaw))
	}
}

func TestQuickstartSplitTargetsNavigationAndSelection(t *testing.T) {
	t.Parallel()
	h := newMockQuickstartHost(t, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	for _, id := range []string{"antigravity_cli", "opencode_desktop", "goose_desktop", "openclaw_desktop", "zcode_cli"} {
		if !mod.hasQuickstartTarget(id) {
			t.Fatalf("expected quickstartTargets to include split target %q", id)
		}
		mod.OnNavigate(id)
		if mod.state.TargetID != id {
			t.Fatalf("OnNavigate(%q) -> TargetID=%q, want %q", id, mod.state.TargetID, id)
		}
	}
	// 旧入口参数 "antigravity" 应平滑归一到 "antigravity_cli"
	mod.OnNavigate("antigravity")
	if mod.state.TargetID != "antigravity_cli" {
		t.Fatalf("OnNavigate(antigravity) -> TargetID=%q, want antigravity_cli", mod.state.TargetID)
	}
}

func TestQuickstartCodexDesktopUsesIndependentInstallation(t *testing.T) {
	h := newMockQuickstartHost(t, false)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	mod.state.TargetID = "codex_desktop"
	env := mod.quickstartActiveEnv()
	cli := registry.DiscoveredAgent{
		Key: "windows:codex", Env: env,
		Spec:      registry.AgentSpec{ID: "codex", Category: "CLI"},
		Installed: true, HasCLI: true, CLIPath: `C:\Tools\codex.exe`,
	}
	desktop := registry.DiscoveredAgent{
		Key: "windows:codex_desktop", Env: env,
		Spec:      registry.AgentSpec{ID: "codex_desktop", Category: "Desktop"},
		Installed: true, HasDesktopApp: true,
		AppExePath: `C:\Apps\Codex\Codex.exe`, AppVersion: "1.2.3",
	}
	otherEnvDesktop := desktop
	otherEnvDesktop.Env.ID = "other-environment"
	otherEnvDesktop.AppExePath = `C:\Other\Codex.exe`
	h.agentsPort.versions = map[string]registry.AgentVersionInfo{cli.Key: {InstalledVersion: "0.175.0"}}
	for _, tc := range []struct {
		name   string
		agents []registry.DiscoveredAgent
		want   bool
	}{
		{"CLI only", []registry.DiscoveredAgent{cli}, false},
		{"desktop only", []registry.DiscoveredAgent{desktop}, true},
		{"both and another environment", []registry.DiscoveredAgent{otherEnvDesktop, cli, desktop}, true},
	} {
		h.agentsPort.agents = tc.agents
		installed, version, location := mod.quickstartTargetInstallStatus()
		if installed != tc.want {
			t.Fatalf("%s installed = %v, want %v", tc.name, installed, tc.want)
		}
		if tc.want && (version != desktop.AppVersion || location != desktop.AppExePath) {
			t.Fatalf("%s selected CLI/wrong environment: version=%q location=%q", tc.name, version, location)
		}
		launch, found := findQuickstartAgent(h.agentsPort.Agents(), env.ID, mod.state.TargetID)
		if found != tc.want || found && (!launch.CanLaunchApp() || launch.AppExePath != desktop.AppExePath) {
			t.Fatalf("%s selected wrong desktop launch target: %+v, found=%v", tc.name, launch, found)
		}
	}
}

func TestQuickstartZCodeCLIUsesOfficialBuildGuide(t *testing.T) {
	t.Parallel()
	for _, kind := range []envscan.Kind{envscan.KindWindows, envscan.KindWSL} {
		for _, mirror := range []bool{false, true} {
			plan := buildRecommendedInstallPlan("zcode_cli", envscan.Environment{Kind: kind}, mirror)
			if plan.InstallCmd != "" || plan.UpgradeCmd != "" || plan.UsesMirror || plan.IsDesktop {
				t.Fatalf("ZCode CLI must not offer an unverified package installer: %+v", plan)
			}
			if plan.DownloadURL != registry.ZCodeCLIQuickstartURL || plan.VerifyCmd != "zcode --version" {
				t.Fatalf("missing official CLI guide or verification command: %+v", plan)
			}
		}
	}
	if got := doctorRequiredNodeVersion("zcode_cli"); got != "" {
		t.Fatalf("standalone SEA executable must not require a system Node installation: %q", got)
	}
	spec, ok := registry.FindSpec("zcode_cli")
	if !ok || spec.DocsURL != registry.ZCodeCLIQuickstartURL || spec.Install == nil {
		t.Fatalf("agent installation metadata must point to the CLI guide: %+v", spec)
	}
	for _, method := range spec.Install.Methods {
		if method.Command != "" || method.UpgradeCmd != "" || method.DownloadURL != registry.ZCodeCLIQuickstartURL {
			t.Fatalf("unexpected ZCode CLI installation method: %+v", method)
		}
	}
}

func TestQuickstartRelayIconNeverProbesProxyOnRenderThread(t *testing.T) {
	h := newMockQuickstartHost(t, false)
	h.allowDesktop = true
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	probeStarted := make(chan struct{}, 4)
	releaseProbe := make(chan struct{})
	var probeCalls atomic.Int32
	mod.detectProxyFn = func() netproxy.ProxyConfig {
		probeCalls.Add(1)
		select {
		case probeStarted <- struct{}{}:
		default:
		}
		<-releaseProbe
		return netproxy.ProxyConfig{EffectiveProxy: "http://127.0.0.1:7890"}
	}

	// 冷缓存下，渲染线程调用 lookupOrQueueRuntimeRelayIcon 必须立即返回且不阻塞在代理探测上
	start := time.Now()
	_, _ = mod.lookupOrQueueRuntimeRelayIcon("cold-proxy-probe-check.invalid")
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("lookupOrQueueRuntimeRelayIcon blocked render thread on cold proxy cache for %v", elapsed)
	}
	select {
	case <-probeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("expected background proxy probe goroutine to start")
	}
	close(releaseProbe)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mod.proxyMu.Lock()
		ready := !mod.proxyCacheAt.IsZero() && mod.proxyCacheCfg.EffectiveProxy == "http://127.0.0.1:7890"
		mod.proxyMu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mod.proxyMu.Lock()
	gotProxy := mod.proxyCacheCfg.EffectiveProxy
	// 强制过期缓存，验证过期后渲染线程仍然不发生同步探测
	mod.proxyCacheAt = time.Now().Add(-60 * time.Second)
	mod.proxyMu.Unlock()
	if gotProxy != "http://127.0.0.1:7890" {
		t.Fatalf("expected background probe to populate proxy cache, got %q", gotProxy)
	}

	releaseExpired := make(chan struct{})
	mod.detectProxyFn = func() netproxy.ProxyConfig {
		probeCalls.Add(1)
		<-releaseExpired
		return netproxy.ProxyConfig{EffectiveProxy: "http://127.0.0.1:7891"}
	}
	start = time.Now()
	_, _ = mod.lookupOrQueueRuntimeRelayIcon("expired-proxy-probe-check.invalid")
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("lookupOrQueueRuntimeRelayIcon blocked render thread on expired proxy cache for %v", elapsed)
	}
	close(releaseExpired)
	if probeCalls.Load() < 1 {
		t.Fatalf("expected async proxy probe calls >= 1, got %d", probeCalls.Load())
	}
}

func TestQuickstartSaveResultResetOnVSCodeSyncAndDraftOptionChange(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockQuickstartHost(t, false)
	h.uiQueue = make(chan func(), 32)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	m.state.TargetID = "claude"
	m.state.SyncVSCodePlugin = true
	m.state.BaseURL = "https://relay.example.com"
	m.state.APIKey = "sk-test-save-reset"
	m.state.Model = "claude-sonnet-4-5-20250929"
	m.reconcileQuickstartEndpointEdits()

	m.applyConfigFn = func(req registry.QuickstartApplyRequest, _ string, _ int) (registry.QuickstartApplyResult, error) {
		paths := []string{filepath.Join(req.Env.HomeDir, ".claude", "settings.json")}
		if req.SyncVSCodePlugin {
			paths = append(paths, filepath.Join(req.Env.HomeDir, ".vscode", "settings.json"))
		}
		return registry.QuickstartApplyResult{
			TargetID:     req.TargetID,
			WrittenPaths: paths,
			ReloadHint:   "reloaded",
		}, nil
	}

	m.applyQuickstartConfigAsync()
	h.waitUIUntil(t, 2*time.Second, func() bool { return !m.state.Saving && m.state.SaveResult != nil })
	if !m.state.SavedDraftValid || len(m.state.SaveResult.WrittenPaths) != 2 {
		t.Fatalf("expected valid saved result with 2 paths, got valid=%v res=%+v", m.state.SavedDraftValid, m.state.SaveResult)
	}

	// 在无头 UI 中先在 Step 5 确认展示保存成功态，切回 Step 1 点击 VS Code 插件同步开关后立即重置旧结果
	pal := uikit.PaletteFor(false)
	m.state.Step = 5
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pal)
		})
	}, 1280, 800)
	defer tt.Close()
	tt.Frame()
	wantSavedBanner := i18n.Tf("t_quickstart_save_ok_desc", i18n.Args{"count": 2})
	if !tt.HasText(wantSavedBanner) {
		t.Fatalf("expected Step 5 to render saved banner %q", wantSavedBanner)
	}

	draftRevBefore := m.state.DraftRev
	saveGenBefore := m.state.SaveGen
	m.state.Step = 1
	m.bumpStep()
	tt.Frame()
	if err := tt.Click(i18n.T("t_quickstart_sync_vscode_plugin")); err != nil {
		t.Fatalf("click VS Code sync toggle failed: %v", err)
	}
	if m.state.SyncVSCodePlugin {
		t.Fatal("expected SyncVSCodePlugin toggled to false")
	}
	if m.state.DraftRev <= draftRevBefore || m.state.SaveGen <= saveGenBefore {
		t.Fatalf("expected DraftRev and SaveGen to increment on VS Code sync toggle: rev %d->%d, gen %d->%d",
			draftRevBefore, m.state.DraftRev, saveGenBefore, m.state.SaveGen)
	}
	if m.state.SaveResult != nil || m.state.ReloadPlan != nil || m.state.SavedDraftValid {
		t.Fatalf("expected stale SaveResult cleared after toggling SyncVSCodePlugin, got res=%+v valid=%v", m.state.SaveResult, m.state.SavedDraftValid)
	}

	m.state.Step = 5
	m.bumpStep()
	tt.Frame()
	if tt.HasText(wantSavedBanner) {
		t.Fatalf("stale saved banner %q must not render after toggling SyncVSCodePlugin", wantSavedBanner)
	}

	// 验证全部高级配置选项切换与直接字段修改（指纹兜底）均使旧 SaveResult 失效
	resave := func() {
		t.Helper()
		m.applyQuickstartConfigAsync()
		h.waitUIUntil(t, 2*time.Second, func() bool { return !m.state.Saving && m.state.SaveResult != nil })
		m.state.ReloadPlan = &registry.ClientReloadPlan{}
	}

	resave()
	m.setQuickstartClaudeAuthMode("api_key")
	if m.state.SaveResult != nil || m.state.ReloadPlan != nil {
		t.Fatal("setQuickstartClaudeAuthMode did not clear stale SaveResult")
	}

	resave()
	m.setQuickstartDisableClaude1M(true)
	if m.state.SaveResult != nil || m.state.ReloadPlan != nil {
		t.Fatal("setQuickstartDisableClaude1M did not clear stale SaveResult")
	}

	resave()
	m.setQuickstartCodexReasoning("low")
	if m.state.SaveResult != nil || m.state.ReloadPlan != nil {
		t.Fatal("setQuickstartCodexReasoning did not clear stale SaveResult")
	}

	resave()
	m.setQuickstartCodexWindowsSandbox("unelevated")
	if m.state.SaveResult != nil || m.state.ReloadPlan != nil {
		t.Fatal("setQuickstartCodexWindowsSandbox did not clear stale SaveResult")
	}

	// 即使外部直接改字段未走 setter，指纹校验在视图判定与 reconcile 时仍拦截过期成功态
	resave()
	m.state.SyncVSCodePlugin = !m.state.SyncVSCodePlugin
	if m.hasCurrentQuickstartSaveResult(m.buildQuickstartApplyRequest()) {
		t.Fatal("hasCurrentQuickstartSaveResult must reject mismatched draft fingerprint")
	}
	m.reconcileQuickstartEndpointEdits()
	if m.state.SaveResult != nil || m.state.SavedDraftValid {
		t.Fatal("reconcileQuickstartEndpointEdits must clear SaveResult when draft fingerprint drifts")
	}
}

func TestQuickstartInFlightSaveIgnoredOnEnvSwitchAndDraftChange(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: t.TempDir(), IsPrimary: true, Available: true}
	wslEnv := envscan.Environment{ID: "wsl:ubuntu", Kind: envscan.KindWSL, Distro: "Ubuntu", Label: "WSL Ubuntu", HomeDir: "/home/dev", Available: true}

	for _, tc := range []struct {
		name   string
		mutate func(m *Module)
	}{
		{
			name: "switch_environment_while_saving",
			mutate: func(m *Module) {
				m.setQuickstartEnv(wslEnv)
			},
		},
		{
			name: "toggle_vscode_sync_while_saving",
			mutate: func(m *Module) {
				m.setQuickstartSyncVSCodePlugin(!m.state.SyncVSCodePlugin)
			},
		},
		{
			name: "edit_api_key_while_saving",
			mutate: func(m *Module) {
				m.state.APIKey = "sk-updated-while-saving"
				m.reconcileQuickstartEndpointEdits()
			},
		},
		{
			name: "switch_target_agent_while_saving",
			mutate: func(m *Module) {
				m.setQuickstartTarget("codex")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMockQuickstartHost(t, false)
			h.envs = []envscan.Environment{winEnv, wslEnv}
			h.uiQueue = make(chan func(), 32)

			m := New()
			if err := m.Init(h); err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			defer func() { _ = m.Shutdown(context.Background()) }()

			m.state.EnvID = winEnv.ID
			m.state.TargetID = "claude"
			m.state.SyncVSCodePlugin = true
			m.state.BaseURL = "https://relay.example.com"
			m.state.APIKey = "sk-initial-key"
			m.state.Model = "claude-sonnet-4-5-20250929"
			m.reconcileQuickstartEndpointEdits()

			startedCh := make(chan struct{})
			releaseCh := make(chan struct{})
			doneCh := make(chan struct{})
			m.applyConfigFn = func(req registry.QuickstartApplyRequest, _ string, _ int) (registry.QuickstartApplyResult, error) {
				close(startedCh)
				<-releaseCh
				defer close(doneCh)
				return registry.QuickstartApplyResult{
					TargetID:     req.TargetID,
					WrittenPaths: []string{filepath.Join(req.Env.HomeDir, ".claude", "settings.json")},
					ReloadHint:   "stale hint",
				}, nil
			}

			m.applyQuickstartConfigAsync()
			if !m.state.Saving {
				t.Fatal("expected Saving=true after starting async save")
			}
			select {
			case <-startedCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for async save goroutine to enter applyConfigFn")
			}

			// 异步保存进行中切换环境或修改草稿选项
			toastsBefore := len(h.toasts)
			tc.mutate(m)
			if m.state.Saving {
				t.Fatal("expected Saving state cleared for the new draft after mutation")
			}

			close(releaseCh)
			select {
			case <-doneCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for stale save goroutine to finish")
			}
			// 等待回调投递至 uiQueue 后排空队列
			time.Sleep(40 * time.Millisecond)
			for {
				select {
				case fn := <-h.uiQueue:
					fn()
				default:
					goto drained
				}
			}
		drained:
			if m.state.SaveResult != nil || m.state.ReloadPlan != nil || m.state.SaveErr != "" || m.state.SavedDraftValid {
				t.Fatalf("stale save callback overwrote current draft state: res=%+v plan=%+v err=%q valid=%v",
					m.state.SaveResult, m.state.ReloadPlan, m.state.SaveErr, m.state.SavedDraftValid)
			}
			if len(h.toasts) != toastsBefore {
				t.Fatalf("stale save callback emitted unexpected toast(s): %+v", h.toasts[toastsBefore:])
			}
		})
	}
}

func TestQuickstartConcurrentSaveSerializedNoStaleOverwrite(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	t.Run("serialized_second_submit_overwrites_stale_first", func(t *testing.T) {
		base := t.TempDir()
		dest := filepath.Join(base, "mock.txt")
		h := newMockQuickstartHost(t, false)
		h.envs = []envscan.Environment{{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: base, IsPrimary: true, Available: true}}
		h.uiQueue = make(chan func(), 32)

		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		defer func() { _ = m.Shutdown(context.Background()) }()

		m.state.EnvID = "windows"
		m.state.TargetID = "claude"
		m.state.BaseURL = "https://example.test"
		m.state.APIKey = "fixture"
		m.state.SyncVSCodePlugin = true
		m.reconcileQuickstartEndpointEdits()

		enteredFirst := make(chan struct{})
		releaseFirst := make(chan struct{})
		var activeWriters atomic.Int32
		var maxConcurrent atomic.Int32
		var callsMu sync.Mutex
		var writeOrder []string

		m.applyConfigFn = func(req registry.QuickstartApplyRequest, _ string, _ int) (registry.QuickstartApplyResult, error) {
			cur := activeWriters.Add(1)
			defer activeWriters.Add(-1)
			for {
				prevMax := maxConcurrent.Load()
				if cur <= prevMax || maxConcurrent.CompareAndSwap(prevMax, cur) {
					break
				}
			}

			val := "new"
			if req.SyncVSCodePlugin {
				val = "old"
				close(enteredFirst)
				<-releaseFirst
			}
			if err := os.WriteFile(dest, []byte(val), 0o600); err != nil {
				return registry.QuickstartApplyResult{}, err
			}
			callsMu.Lock()
			writeOrder = append(writeOrder, val)
			callsMu.Unlock()
			return registry.QuickstartApplyResult{
				TargetID:     req.TargetID,
				WrittenPaths: []string{dest},
				ReloadHint:   val,
			}, nil
		}

		// 1) Start save #1 ("old") and wait until it enters disk write.
		m.applyQuickstartConfigAsync()
		select {
		case <-enteredFirst:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first save to enter applyConfigFn")
		}

		// 2) Mutate SyncVSCodePlugin=false and immediately submit save #2 ("new") while #1 is blocked.
		m.setQuickstartSyncVSCodePlugin(false)
		m.applyQuickstartConfigAsync()

		// While #1 has not been released, #2 must wait serially (no concurrent write, no premature completion).
		if blocker := m.BeforeQuit(false); blocker == nil || !blocker.WaitOnly {
			close(releaseFirst)
			t.Fatal("quit must wait for both accepted writes")
		}
		time.Sleep(50 * time.Millisecond)
		if got := activeWriters.Load(); got != 1 {
			t.Fatalf("expected exactly 1 active disk writer while #1 is blocked, got %d", got)
		}
		if !m.state.Saving || m.state.SaveResult != nil {
			t.Fatalf("expected Saving=true and SaveResult=nil before #1 finishes, got saving=%v res=%+v",
				m.state.Saving, m.state.SaveResult)
		}

		// 3) Release #1; worker must drain #1 and automatically run queued #2 serially.
		close(releaseFirst)
		h.waitUIUntil(t, 2*time.Second, func() bool {
			return !m.state.Saving && m.state.SaveResult != nil && m.BeforeQuit(false) == nil
		})

		if got := maxConcurrent.Load(); got != 1 {
			t.Fatalf("expected strictly serialized applyConfigFn (max concurrency 1), got %d", got)
		}
		callsMu.Lock()
		gotOrder := append([]string(nil), writeOrder...)
		callsMu.Unlock()
		if len(gotOrder) != 2 || gotOrder[0] != "old" || gotOrder[1] != "new" {
			t.Fatalf("expected strict write order [old new], got %v", gotOrder)
		}
		data, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("read simulated disk file: %v", err)
		}
		if string(data) != "new" || m.state.SaveResult.ReloadHint != "new" {
			t.Fatalf("expected both disk and UI SaveResult to converge on %q, got disk=%q ui=%q",
				"new", string(data), m.state.SaveResult.ReloadHint)
		}
	})

	t.Run("coalesces_superseded_pending_submits_before_disk_write", func(t *testing.T) {
		base := t.TempDir()
		dest := filepath.Join(base, "mock.txt")
		h := newMockQuickstartHost(t, false)
		h.envs = []envscan.Environment{{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: base, IsPrimary: true, Available: true}}
		h.uiQueue = make(chan func(), 32)

		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		defer func() { _ = m.Shutdown(context.Background()) }()

		m.state.EnvID = "windows"
		m.state.TargetID = "claude"
		m.state.BaseURL = "https://example.test"
		m.state.APIKey = "sk-v1"
		m.reconcileQuickstartEndpointEdits()

		enteredFirst := make(chan struct{})
		releaseFirst := make(chan struct{})
		var callsMu sync.Mutex
		var writtenKeys []string

		m.applyConfigFn = func(req registry.QuickstartApplyRequest, _ string, _ int) (registry.QuickstartApplyResult, error) {
			if req.APIKey == "sk-v1" {
				close(enteredFirst)
				<-releaseFirst
			}
			if err := os.WriteFile(dest, []byte(req.APIKey), 0o600); err != nil {
				return registry.QuickstartApplyResult{}, err
			}
			callsMu.Lock()
			writtenKeys = append(writtenKeys, req.APIKey)
			callsMu.Unlock()
			return registry.QuickstartApplyResult{
				TargetID:     req.TargetID,
				WrittenPaths: []string{dest},
				ReloadHint:   req.APIKey,
			}, nil
		}

		// Submit #1 ("sk-v1") and hold it in disk write.
		m.applyQuickstartConfigAsync()
		select {
		case <-enteredFirst:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sk-v1 to enter applyConfigFn")
		}

		// Queue #2 ("sk-v2"), then supersede it with #3 ("sk-v3") before #1 finishes.
		m.state.APIKey = "sk-v2"
		m.reconcileQuickstartEndpointEdits()
		m.applyQuickstartConfigAsync()

		m.state.APIKey = "sk-v3"
		m.reconcileQuickstartEndpointEdits()
		m.applyQuickstartConfigAsync()

		close(releaseFirst)
		h.waitUIUntil(t, 2*time.Second, func() bool {
			return !m.state.Saving && m.state.SaveResult != nil
		})

		callsMu.Lock()
		gotKeys := append([]string(nil), writtenKeys...)
		callsMu.Unlock()
		if len(gotKeys) != 2 || gotKeys[0] != "sk-v1" || gotKeys[1] != "sk-v3" {
			t.Fatalf("expected superseded sk-v2 skipped and strict order [sk-v1 sk-v3], got %v", gotKeys)
		}
		data, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("read simulated disk file: %v", err)
		}
		if string(data) != "sk-v3" || m.state.SaveResult.ReloadHint != "sk-v3" {
			t.Fatalf("expected disk and UI SaveResult to equal sk-v3, got disk=%q ui=%q",
				string(data), m.state.SaveResult.ReloadHint)
		}
	})
}

func TestQuickstartEcosystemTargetsNormalizationAndDoctorPlans(t *testing.T) {
	t.Parallel()
	h := newMockQuickstartHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	// Preserve existing target indices relied on by layout tests.
	if quickstartTargets[0].ID != "claude" || quickstartTargets[19].ID != "zcode_cli" {
		t.Fatalf("existing target order shifted: [0]=%q [19]=%q", quickstartTargets[0].ID, quickstartTargets[19].ID)
	}

	// "trae" alias normalizes cleanly to "trae_cn".
	mod.OnNavigate("trae")
	if mod.state.TargetID != "trae_cn" {
		t.Fatalf("OnNavigate(trae) -> TargetID=%q, want trae_cn", mod.state.TargetID)
	}

	newTargets := []string{
		"cline_cli", "kilo_cli", "mimo_code", "mistral_vibe", "trae_cli",
		"qoder_cli", "amp", "auggie", "junie", "every_code",
		"gptme", "nanocoder", "jcode", "claurst", "claw_code",
		"codewhale", "ante", "openharness", "zeroclaw", "picoclaw",
		"nanobot", "letta_code", "mimo_desktop", "zeroclaw_desktop",
		"chatbox", "cherry_studio", "lobehub", "void",
	}
	seen := make(map[string]bool, len(quickstartTargets))
	for _, tgt := range quickstartTargets {
		if seen[tgt.ID] {
			t.Fatalf("duplicate quickstart target ID: %q", tgt.ID)
		}
		seen[tgt.ID] = true
	}

	winEnv := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows}
	wslEnv := envscan.Environment{ID: "wsl:ubuntu", Kind: envscan.KindWSL}
	for _, id := range newTargets {
		if !mod.hasQuickstartTarget(id) {
			t.Fatalf("missing new quickstart target %q", id)
		}
		meta := mod.quickstartTargetMetaByID(id)
		if meta.TitleKey != "t_quickstart_target_"+id || meta.DescKey != "t_quickstart_target_"+id+"_desc" {
			t.Fatalf("unexpected i18n keys for %q: title=%q desc=%q", id, meta.TitleKey, meta.DescKey)
		}
		winPlan := buildRecommendedInstallPlan(id, winEnv, false)
		if winPlan.TargetID != id {
			t.Fatalf("buildRecommendedInstallPlan(%q, windows) fell back to %q", id, winPlan.TargetID)
		}
		wslPlan := buildRecommendedInstallPlan(id, wslEnv, false)
		if wslPlan.TargetID != id {
			t.Fatalf("buildRecommendedInstallPlan(%q, wsl) fell back to %q", id, wslPlan.TargetID)
		}
		if winPlan.InstallCmd == "" && winPlan.DownloadURL == "" {
			t.Fatalf("buildRecommendedInstallPlan(%q) has neither InstallCmd nor DownloadURL", id)
		}
	}

	// Protocol, URL normalization, and default model routing.
	if got := quickstartTargetProtocol("every_code"); got != appcfg.ProtocolOpenAIResponses {
		t.Fatalf("quickstartTargetProtocol(every_code) = %q, want %q", got, appcfg.ProtocolOpenAIResponses)
	}
	if got := formatBaseURLForQuickstartTarget("every_code", "https://relay.example.com"); got != "https://relay.example.com/v1" {
		t.Fatalf("formatBaseURLForQuickstartTarget(every_code) = %q, want /v1 suffix", got)
	}
	mod.setQuickstartTarget("every_code")
	if mod.state.Model != "gpt-5.4" {
		t.Fatalf("every_code default model = %q, want gpt-5.4", mod.state.Model)
	}
	mod.setQuickstartTarget("mimo_code")
	if mod.state.Model != "mimo-v2.6-pro" {
		t.Fatalf("mimo_code default model = %q, want mimo-v2.6-pro", mod.state.Model)
	}
	mod.setQuickstartTarget("mistral_vibe")
	if mod.state.Model != "devstral-2" {
		t.Fatalf("mistral_vibe default model = %q, want devstral-2", mod.state.Model)
	}
	mod.setQuickstartTarget("cline_cli")
	if strings.TrimSpace(mod.state.Model) == "" {
		t.Fatal("cline_cli should keep a non-empty default model")
	}

	// Doctor runtime dependency checks for new Python/Node CLIs.
	for _, id := range []string{"mistral_vibe", "trae_cli", "gptme", "openharness", "nanobot"} {
		if !doctorRequiredUV(id) {
			t.Fatalf("doctorRequiredUV(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"cline_cli", "kilo_cli", "qoder_cli", "amp", "auggie", "junie", "nanocoder", "letta_code", "every_code"} {
		if got := doctorRequiredNodeVersion(id); got == "" {
			t.Fatalf("doctorRequiredNodeVersion(%q) = empty, want semver", id)
		}
	}
}

func TestQuickstartTraeAliasAndInteractiveLaunch(t *testing.T) {
	h := newMockQuickstartHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	env := m.quickstartActiveEnv()
	m.state.TargetID = "trae_cn"
	h.agentsPort.agents = []registry.DiscoveredAgent{{Key: "windows:trae", Spec: registry.AgentSpec{ID: "trae", Category: "IDE"}, Env: env, HasDesktopApp: true, Installed: true, AppExePath: "trae.exe"}}
	if installed, _, path := m.quickstartTargetInstallStatus(); !installed || path != "trae.exe" {
		t.Fatal("alias not found", installed, path)
	}
	m.state.TargetID = "trae_cli"
	m.launchQuickstartTarget()
	if len(h.termOpens) != 1 || h.termOpens[0].Command != "trae-cli interactive" || h.termOpens[0].ExtraEnv["TRAE_CONFIG_FILE"] != env.JoinHome(".trae", "trae_config.yaml") {
		t.Fatalf("unexpected launch %+v", h.termOpens)
	}
}

func TestQuickstartSelectsOnlyConfirmedZeroClawAgent(t *testing.T) {
	h := newMockQuickstartHost(t, false)
	h.uiQueue = make(chan func(), 32)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	m.state.Step = 5
	m.state.TargetID = "zeroclaw"
	m.state.BaseURL = "https://example.test"
	m.state.APIKey = "new-key"
	env := m.quickstartActiveEnv()
	if err := os.MkdirAll(env.JoinHome(".zeroclaw"), 0700); err != nil {
		t.Fatal(err)
	}
	path := env.JoinHome(".zeroclaw", "config.toml")
	if err := os.WriteFile(path, []byte("schema_version=4\n[agents.alpha]\n[agents.beta]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { m.Render(uikit.PaletteFor(false)) })
	}, 1280, 800)
	defer tt.Close()
	tt.Frame()
	h.waitUIUntil(t, 2*time.Second, func() bool { return m.state.previewReady })
	tt.Frame()
	if !tt.HasText("alpha") || !tt.HasText("beta") || tt.HasText(i18n.T("t_quickstart_btn_save_config")) {
		t.Fatal("ambiguous targets must block save")
	}
	if err := tt.Click("beta"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	req := m.buildQuickstartApplyRequest()
	if req.ZeroClawAgent != "beta" || req.PreviewPath != path || !tt.HasText(i18n.T("t_quickstart_btn_save_config")) {
		t.Fatal("selected agent did not enable save")
	}
	m.state.TargetID = "kimi"
	if req = m.buildQuickstartApplyRequest(); req.ZeroClawAgent != "" || req.PreviewPath != "" {
		t.Fatal("selection leaked to another target")
	}
}
