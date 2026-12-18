package ui

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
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
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubAgentsHost struct {
	dataDir       string
	snapDir       string
	mu            sync.Mutex
	cfg           appcfg.Config
	activeMod     host.ModuleID
	lastNavID     host.ModuleID
	lastNavArg    any
	query         string
	demo          bool
	envs          []envscan.Environment
	overlays      *host.OverlayStack
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveCoord     *host.SaveCoordinator
	term          *stubTerminalPort
	toasts        []host.ToastSpec
	confirms      []host.ConfirmSpec
	fileLocks     []host.FileLockSpec
	changes       []appcfg.ChangeRecord
	copiedTexts   []string
	saveCfgCalled int
	refreshCalled int
	uiMu          sync.Mutex
	uiCond        *sync.Cond
	uiRunning     bool
	uiQueue       []func()
	onUpdateUI    func()
}

type stubTerminalPort struct {
	mu   sync.Mutex
	reqs []host.TerminalLaunchRequest
}

func (s *stubTerminalPort) Open(req host.TerminalLaunchRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	return nil
}

type stubGatewayPort struct {
	running bool
	addr    string
	reloads int
}

func (g *stubGatewayPort) Running() bool                                       { return g.running }
func (g *stubGatewayPort) Addr() string                                        { return g.addr }
func (g *stubGatewayPort) Start() error                                        { g.running = true; return nil }
func (g *stubGatewayPort) Stop() error                                         { g.running = false; return nil }
func (g *stubGatewayPort) Reload()                                             { g.reloads++ }
func (g *stubGatewayPort) RecentLogs() []model.GatewayLogRow                   { return nil }
func (g *stubGatewayPort) Stats() model.GatewayStatsSummary                    { return model.GatewayStatsSummary{} }
func (g *stubGatewayPort) HourlyBuckets(_ int) ([]storage.HourlyBucket, error) { return nil, nil }

type stubNetworkProbePort struct {
	results map[string]host.NetProbeInfo
	checked int
}

func (n *stubNetworkProbePort) AgentProbeResults() map[string]host.NetProbeInfo { return n.results }
func (n *stubNetworkProbePort) Summary() (int, int, int)                        { return len(n.results), 0, 0 }
func (n *stubNetworkProbePort) EnsureChecked()                                  { n.checked++ }

type stubCmdGuidePort struct {
	openedAgent string
	drawerOpen  bool
}

func (c *stubCmdGuidePort) OpenDrawer(agentID string)     { c.openedAgent = agentID; c.drawerOpen = true }
func (c *stubCmdGuidePort) ToggleDrawer()                 { c.drawerOpen = !c.drawerOpen }
func (c *stubCmdGuidePort) IsDrawerOpen() bool            { return c.drawerOpen }
func (c *stubCmdGuidePort) OpenAgentGuide(agentID string) { c.openedAgent = agentID }

type stubEnvDoctorPort struct {
	doctorAgent string
	runtimeID   string
}

func (e *stubEnvDoctorPort) OpenAgentDoctor(agentID string)          { e.doctorAgent = agentID }
func (e *stubEnvDoctorPort) OpenVersionsForRuntime(runtimeID string) { e.runtimeID = runtimeID }

func newStubAgentsHost(demo bool) *stubAgentsHost {
	return &stubAgentsHost{
		cfg:       appcfg.DefaultConfig(),
		activeMod: host.ModuleAgents,
		demo:      demo,
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11 (24H2)", OSFamily: "windows11", HomeDir: `C:\Users\demo`},
			{ID: "wsl:ubuntu-24.04:demo", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL · Ubuntu 24.04", OSFamily: "ubuntu", HomeDir: "/home/demo"},
		},
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
		term:      &stubTerminalPort{},
	}
}

var _ host.HostContext = (*stubAgentsHost)(nil)

func (h *stubAgentsHost) ActiveModule() host.ModuleID { return h.activeMod }
func (h *stubAgentsHost) Navigate(id host.ModuleID, payload any) {
	h.activeMod = id
	h.lastNavID = id
	h.lastNavArg = payload
}
func (h *stubAgentsHost) SetSidebarMode(_ string) {}
func (h *stubAgentsHost) Confirm(spec host.ConfirmSpec) {
	h.mu.Lock()
	h.confirms = append(h.confirms, spec)
	h.mu.Unlock()
}
func (h *stubAgentsHost) OpenFileLock(spec host.FileLockSpec) {
	h.mu.Lock()
	h.fileLocks = append(h.fileLocks, spec)
	h.mu.Unlock()
}
func (h *stubAgentsHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *stubAgentsHost) Notify(_ host.NotificationSpec)                {}
func (h *stubAgentsHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubAgentsHost) drainUILocked() {
	for len(h.uiQueue) > 0 {
		next := h.uiQueue[0]
		h.uiQueue = h.uiQueue[1:]
		onUI := h.onUpdateUI
		h.uiMu.Unlock()
		next()
		if onUI != nil {
			onUI()
		}
		h.uiMu.Lock()
	}
}

func (h *stubAgentsHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	h.uiMu.Lock()
	h.uiQueue = append(h.uiQueue, fn)
	if h.uiRunning {
		h.uiMu.Unlock()
		return
	}
	h.uiRunning = true
	defer func() {
		h.uiRunning = false
		if h.uiCond != nil {
			h.uiCond.Broadcast()
		}
		h.uiMu.Unlock()
	}()
	h.drainUILocked()
}

// RunUI runs fn on the caller goroutine serialized against all UpdateUI callbacks (safe for t.Fatalf and -race).
func (h *stubAgentsHost) RunUI(fn func()) {
	if fn == nil {
		return
	}
	h.uiMu.Lock()
	if h.uiCond == nil {
		h.uiCond = sync.NewCond(&h.uiMu)
	}
	for h.uiRunning {
		h.uiCond.Wait()
	}
	h.uiRunning = true
	h.uiMu.Unlock()

	defer func() {
		h.uiMu.Lock()
		h.drainUILocked()
		h.uiRunning = false
		h.uiCond.Broadcast()
		h.uiMu.Unlock()
	}()
	fn()
}
func (h *stubAgentsHost) Config() appcfg.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}
func (h *stubAgentsHost) UpdateConfig(fn func(*appcfg.Config)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubAgentsHost) SaveConfigAsync() {
	h.mu.Lock()
	h.saveCfgCalled++
	h.mu.Unlock()
}
func (h *stubAgentsHost) Layout() appcfg.DataLayout         { return appcfg.DataLayout{} }
func (h *stubAgentsHost) DataDir() string                   { return h.dataDir }
func (h *stubAgentsHost) SnapDir() string                   { return h.snapDir }
func (h *stubAgentsHost) ConfigPath() string                { return "" }
func (h *stubAgentsHost) Hub() *storage.Hub                 { return nil }
func (h *stubAgentsHost) Writable() bool                    { return true }
func (h *stubAgentsHost) IsDemo() bool                      { return h.demo }
func (h *stubAgentsHost) IsDev() bool                       { return false }
func (h *stubAgentsHost) DisableDesktop() bool              { return true }
func (h *stubAgentsHost) IsRTL() bool                       { return false }
func (h *stubAgentsHost) IsCJK() bool                       { return false }
func (h *stubAgentsHost) EffectiveLocale() string           { return "en" }
func (h *stubAgentsHost) StartedAt() time.Time              { return time.Now() }
func (h *stubAgentsHost) Query() string                     { return h.query }
func (h *stubAgentsHost) SetQuery(q string)                 { h.query = q }
func (h *stubAgentsHost) Window() *mygo.Window              { return nil }
func (h *stubAgentsHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubAgentsHost) Events() *uistore.EventBus         { return h.events }
func (h *stubAgentsHost) Services() *host.ServiceStore      { return h.services }
func (h *stubAgentsHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubAgentsHost) Terminal() host.TerminalPort       { return h.term }
func (h *stubAgentsHost) Editor() host.EditorPort           { return nil }
func (h *stubAgentsHost) CopyToClipboard(text string) {
	h.mu.Lock()
	h.copiedTexts = append(h.copiedTexts, text)
	h.mu.Unlock()
}
func (h *stubAgentsHost) Environments() []envscan.Environment { return h.envs }
func (h *stubAgentsHost) RefreshAll()                         { h.refreshCalled++ }
func (h *stubAgentsHost) RecordChange(rec appcfg.ChangeRecord) {
	h.mu.Lock()
	h.changes = append(h.changes, rec)
	h.mu.Unlock()
}
func (h *stubAgentsHost) RefreshChangeLogs()      {}
func (h *stubAgentsHost) ShowAndFocus()           {}
func (h *stubAgentsHost) RequestQuitForRelaunch() {}

func TestAgentsAndSupportedFeatureAndPortRegistration(t *testing.T) {
	h := newStubAgentsHost(true)
	gwStub := &stubGatewayPort{running: true, addr: "127.0.0.1:18765"}
	netStub := &stubNetworkProbePort{
		results: map[string]host.NetProbeInfo{
			"claude": {TargetID: "claude", OK: true, LatencyMs: 42, Status: 200},
			"codex":  {TargetID: "codex", OK: false, Status: 503, ErrorCode: "timeout"},
		},
	}
	host.ProvideService[host.GatewayRuntimePort](h, gwStub)
	host.ProvideService[host.NetworkProbePort](h, netStub)
	host.ProvideService[host.CommandGuidePort](h, &stubCmdGuidePort{})
	host.ProvideService[host.EnvDoctorPort](h, &stubEnvDoctorPort{})

	m := New()
	if m.ID() != host.ModuleAgents {
		t.Fatalf("ID() = %q, want %q", m.ID(), host.ModuleAgents)
	}
	meta := m.Meta()
	if meta.ID != host.ModuleAgents || meta.Group != host.GroupAgents || meta.Icon == nil || meta.ShortcutKey != ui.Key1 {
		t.Fatalf("unexpected Meta: %+v", meta)
	}

	var refreshedEvents []host.AgentsRefreshedEvent
	unsub := uistore.Subscribe(h.Events(), func(ev host.AgentsRefreshedEvent) {
		refreshedEvents = append(refreshedEvents, ev)
	})
	defer unsub()

	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 验证 AgentRuntimePort 注册到 Host ServiceStore
	port, ok := host.UseService[registry.AgentRuntimePort](h)
	if !ok || port == nil {
		t.Fatal("expected registry.AgentRuntimePort to be registered in Host ServiceStore")
	}

	// 验证 Supported Agents 轻量特性复用同一 Module
	sf := NewSupportedFeature(m)
	if sf.ID() != host.ModuleSupported {
		t.Fatalf("SupportedFeature ID() = %q, want %q", sf.ID(), host.ModuleSupported)
	}
	sMeta := sf.Meta()
	if sMeta.ID != host.ModuleSupported || sMeta.Group != host.GroupAgents || sMeta.Icon == nil {
		t.Fatalf("unexpected SupportedFeature Meta: %+v", sMeta)
	}
	if err := sf.Init(h); err != nil {
		t.Fatalf("SupportedFeature Init failed: %v", err)
	}
	sf.OnEnter()
	if netStub.checked == 0 {
		t.Fatal("expected SupportedFeature.OnEnter to trigger NetworkProbePort.EnsureChecked")
	}
	if sMeta.Badge() == "" {
		t.Fatal("expected non-empty SupportedFeature catalog count badge")
	}

	// 载入演示数据并验证 AgentsRefreshedEvent 广播 + AgentRuntimePort 读取
	m.LoadDemoData()
	if len(port.Agents()) == 0 {
		t.Fatal("expected demo agents populated via AgentRuntimePort")
	}
	if len(refreshedEvents) == 0 || refreshedEvents[len(refreshedEvents)-1].Count != len(port.Agents()) {
		t.Fatalf("expected AgentsRefreshedEvent published with count %d, got %+v", len(port.Agents()), refreshedEvents)
	}
	if meta.Badge() == "" {
		t.Fatal("expected non-empty installed agent count badge after LoadDemoData")
	}

	// 路由参数接收与全局命令面板动作
	m.OnNavigate(RoutePayload{EnvFilter: "wsl", FormFilter: "cli"})
	if m.agentEnvFilter != "wsl" || m.agentFormFilter != "cli" {
		t.Fatalf("OnNavigate RoutePayload not applied: env=%q form=%q", m.agentEnvFilter, m.agentFormFilter)
	}
	m.OnNavigate("windows:claude")
	if !m.editorDrawer.Open || m.editorDrawer.AgentKey != "windows:claude" {
		t.Fatalf("OnNavigate string did not open agent editor: %+v", m.editorDrawer)
	}
	m.editorDrawer.Open = false
	m.syncEditorWatchSnapshot()

	if cmds := m.Commands(); len(cmds) < 3 {
		t.Fatalf("expected >=3 command palette actions, got %d", len(cmds))
	}

	// 校验 Shutdown 取消版本检查上下文
	ctx, cancel := context.WithCancel(context.Background())
	m.versionCancelMu.Lock()
	m.versionCancel = cancel
	m.versionCancelMu.Unlock()
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("expected Shutdown to cancel active version check context")
	}
}

func TestAgentsOverlaysAndCustomConfigModal(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	if h.Overlays().Len() != 8 {
		t.Fatalf("expected 8 overlays registered, got %d", h.Overlays().Len())
	}
	m.LoadDemoData()

	ag := m.agents[0]

	// 1. Agent Editor Drawer
	if err := m.OpenAgentConfig(ag.Key, 0); err != nil {
		t.Fatalf("OpenAgentConfig failed: %v", err)
	}
	if h.Overlays().TopOpenID() != "agents_editor_drawer" {
		t.Fatalf("expected agents_editor_drawer top, got %q", h.Overlays().TopOpenID())
	}
	// 演示态可视保存
	m.editorDrawer.Model = "claude-sonnet-4-6"
	m.saveEditorConfig(false)
	if m.editorDrawer.ValidationErr != "" {
		t.Fatalf("unexpected demo visual save error: %q", m.editorDrawer.ValidationErr)
	}
	if !h.Overlays().HandleEscape() || h.Overlays().TopOpenID() != "" {
		t.Fatal("expected Escape to close agents_editor_drawer")
	}

	// 2. Config Profile Modal (保存当前配置 & 新增上游)
	m.OpenSaveConfigProfileModal(ag)
	if h.Overlays().TopOpenID() != "agents_profile_modal" {
		t.Fatalf("expected agents_profile_modal top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close agents_profile_modal (save)")
	}
	m.OpenAddUpstreamProfileModal(ag)
	if !m.profileModal.Open || m.profileModal.Mode != 1 {
		t.Fatalf("expected profile modal in add upstream mode, got %+v", m.profileModal)
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close agents_profile_modal (add)")
	}

	// 3. Agent Update Modal
	m.OpenAgentUpdateModal(ag)
	if h.Overlays().TopOpenID() != "agents_update_modal" {
		t.Fatalf("expected agents_update_modal top, got %q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close agents_update_modal")
	}

	// 4. Custom Config Modal (新增 -> 编辑 -> 删除)
	m.OpenCustomConfigModal(-1)
	if h.Overlays().TopOpenID() != "agents_custom_cfg_modal" {
		t.Fatalf("expected agents_custom_cfg_modal top, got %q", h.Overlays().TopOpenID())
	}
	m.customCfgModal.Name = "My Custom Agent"
	m.customCfgModal.Path = `C:\Users\demo\.myagent\config.json`
	m.customCfgModal.Format = "json"
	m.customCfgModal.Notes = "Team config"
	m.commitCustomConfigEntry()
	if m.customCfgModal.ErrMsg != "" {
		t.Fatalf("unexpected customCfgModal error: %q", m.customCfgModal.ErrMsg)
	}
	if len(h.Config().CustomConfigs) != 1 || h.Config().CustomConfigs[0].Name != "My Custom Agent" {
		t.Fatalf("expected 1 custom config persisted, got %+v", h.Config().CustomConfigs)
	}

	m.OpenCustomConfigModal(0)
	if m.customCfgModal.EditIndex != 0 || m.customCfgModal.Name != "My Custom Agent" {
		t.Fatalf("expected edit mode populated, got %+v", m.customCfgModal)
	}
	m.customCfgModal.Name = "My Custom Agent v2"
	m.commitCustomConfigEntry()
	if h.Config().CustomConfigs[0].Name != "My Custom Agent v2" {
		t.Fatalf("expected updated name, got %q", h.Config().CustomConfigs[0].Name)
	}

	m.deleteCustomConfigEntry(0)
	if len(h.Config().CustomConfigs) != 0 {
		t.Fatalf("expected custom config deleted, got %d", len(h.Config().CustomConfigs))
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close agents_custom_cfg_modal")
	}
}

func TestAgentsFilteringAndExternalFileWatch(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.LoadDemoData()

	all := m.FilteredAgents()
	if len(all) < 3 {
		t.Fatalf("expected >=3 demo agents, got %d", len(all))
	}

	// 按环境过滤
	m.agentEnvFilter = "wsl"
	wslOnly := m.FilteredAgents()
	if len(wslOnly) == 0 {
		t.Fatal("expected at least 1 WSL demo agent")
	}
	for _, ag := range wslOnly {
		if ag.Env.Kind != envscan.KindWSL {
			t.Fatalf("expected WSL agent, got %+v", ag.Env)
		}
	}

	// 按形态 + 搜索词过滤
	m.agentEnvFilter = "all"
	m.agentFormFilter = "cli"
	h.SetQuery("codex")
	matched := m.FilteredAgents()
	if len(matched) == 0 {
		t.Fatal("expected codex CLI demo agent matched")
	}
	for _, ag := range matched {
		if ag.Spec.ID != "codex" {
			t.Fatalf("unexpected matched agent: %s", ag.Spec.ID)
		}
	}
	h.SetQuery("")
	m.agentFormFilter = "all"

	// 验证真实文件的外部变更监听（非 demo 模式）
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "settings.json")
	if err := os.WriteFile(cfgFile, []byte(`{"model":"v1"}`), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	hReal := newStubAgentsHost(false)
	mReal := New()
	if err := mReal.Init(hReal); err != nil {
		t.Fatalf("Init real failed: %v", err)
	}
	spec, _ := registry.FindSpec("claude")
	mReal.SetAgents([]registry.DiscoveredAgent{
		{
			Key:               "windows:claude",
			Installed:         true,
			Env:               hReal.envs[0],
			Spec:              spec,
			PrimaryConfigPath: cfgFile,
			Files: []registry.DiscoveredFile{
				{
					Spec:    registry.ConfigFileSpec{Role: "settings", Label: "settings.json", Editable: true, Primary: true},
					AbsPath: cfgFile,
					Exists:  true,
				},
			},
		},
	})
	if err := mReal.OpenFile(host.EditorOpenRequest{Path: cfgFile, Title: "settings.json"}); err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	if !mReal.editorDrawer.Open || mReal.editorDrawer.ExternalModified {
		t.Fatalf("unexpected initial editor state: open=%v ext=%v", mReal.editorDrawer.Open, mReal.editorDrawer.ExternalModified)
	}
	// 修改文件并将 mtime 推后 2 秒以确保文件系统精度可见
	if err := os.WriteFile(cfgFile, []byte(`{"model":"v2"}`), 0o600); err != nil {
		t.Fatalf("update temp config: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgFile, future, future)

	mReal.OnTick(time.Now(), 4)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mReal.editorDrawer.ExternalModified {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !mReal.editorDrawer.ExternalModified {
		t.Fatal("expected OnTick external file watch to flag ExternalModified=true")
	}
	_ = mReal.Shutdown(context.Background())
}

func TestHeadlessRenderAgentsSupportedAndOverlays(t *testing.T) {
	h := newStubAgentsHost(true)
	host.ProvideService[host.GatewayRuntimePort](h, &stubGatewayPort{running: true, addr: "127.0.0.1:18765"})
	host.ProvideService[host.NetworkProbePort](h, &stubNetworkProbePort{
		results: map[string]host.NetProbeInfo{
			"claude": {TargetID: "claude", OK: true, LatencyMs: 36, Status: 200},
			"codex":  {TargetID: "codex", OK: false, Status: 502, ErrorCode: "timeout"},
			"gemini": {TargetID: "gemini", OK: true, LatencyMs: 120, Status: 200},
		},
	})
	host.ProvideService[host.CommandGuidePort](h, &stubCmdGuidePort{})
	host.ProvideService[host.EnvDoctorPort](h, &stubEnvDoctorPort{})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	sf := NewSupportedFeature(m)
	if err := sf.Init(h); err != nil {
		t.Fatalf("SupportedFeature Init failed: %v", err)
	}

	// 1. Light & Dark 渲染 Agents (卡片 + 列表) 和 Supported 页面
	for _, dark := range []bool{false, true} {
		p := uikit.PaletteFor(dark)
		for _, mode := range []appcfg.ViewMode{appcfg.ViewGrid, appcfg.ViewList} {
			h.UpdateConfig(func(cfg *appcfg.Config) { cfg.ViewMode = string(mode) })
			tt := ui.NewTester(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					m.Render(p)
				})
				h.Overlays().RenderAll(p)
			}, 1280, 800)
			tt.Frame()
		}
		ttSup := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				sf.Render(p)
			})
		}, 1280, 800)
		ttSup.Frame()
	}

	// 2. 渲染全部 4 个浮层（编辑抽屉的 4 个子标签 + 配置方案弹窗双模式 + 更新弹窗 + 自定义配置弹窗）
	p := uikit.PaletteFor(false)
	ag := m.agents[0]
	m.OpenAgentEditor(ag.Key, 0)
	for tab := 0; tab <= 3; tab++ {
		m.editorDrawer.SubTab = tab
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.Render(p) })
			h.Overlays().RenderAll(p)
		}, 1280, 800)
		tt.Frame()
	}
	m.editorDrawer.Open = false
	m.syncEditorWatchSnapshot()

	m.OpenSaveConfigProfileModal(ag)
	ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800).Frame()
	m.OpenAddUpstreamProfileModal(ag)
	ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800).Frame()
	m.profileModal.Open = false

	m.OpenAgentUpdateModal(ag)
	ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800).Frame()
	m.agentUpdateModal.Open = false

	m.OpenCustomConfigModal(-1)
	ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800).Frame()
	m.customCfgModal.Open = false

	// 3. 空态无头渲染
	hEmpty := newStubAgentsHost(false)
	mEmpty := New()
	_ = mEmpty.Init(hEmpty)
	ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { mEmpty.Render(p) })
	}, 1280, 800).Frame()
}

func TestMyGo10ReactivityEditorAndSearchFocusRetention(t *testing.T) {
	h := newStubAgentsHost(true)
	host.ProvideService[host.GatewayRuntimePort](h, &stubGatewayPort{running: true, addr: "127.0.0.1:18765"})
	host.ProvideService[host.NetworkProbePort](h, &stubNetworkProbePort{
		results: map[string]host.NetProbeInfo{
			"claude": {TargetID: "claude", OK: true, LatencyMs: 36, Status: 200},
		},
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 800)
	tt.Frame()

	// 1. 校验首页卡片快捷上游切换与列表切换无未追踪读取或非法写信号
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads on home view: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites on home view: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects on home view: %v", got)
	}

	// 响应窗口缩放不应报错或产生未追踪读取
	tt.Resize(700, 800)
	tt.Resize(1280, 800)

	// 2. 打开配置编辑抽屉 -> Raw Tab：默认隐私模式下展示只读脱敏预览，点击「切明文编辑」后进入可编辑 CodeEditor，
	// 确认 editor.View 处于粗粒度 uikit.Dynamic 之外，触发 uikit.BumpUI() 时焦点、内容与软换行切换均稳定保持
	ag := m.agents[0]
	m.OpenAgentEditor(ag.Key, 1)
	uikit.BumpUI()
	tt.Frame()

	if !m.privacyMask() {
		t.Fatal("expected PrivacyMask enabled by default")
	}
	if err := tt.Click(i18n.T("t_privacy_action_reveal_edit")); err != nil {
		t.Fatalf("click reveal-edit in privacy raw tab failed: %v", err)
	}
	tt.Frame()
	if !m.privacyMask() || !m.editorDrawer.RevealRawForEdit {
		t.Fatal("expected reveal-edit button to unlock locally while keeping global PrivacyMask enabled")
	}

	if m.editorDrawer.CodeEditor == nil {
		t.Fatal("expected CodeEditor initialized for Raw tab")
	}
	// 点击编辑器区域以获取焦点
	edRect, ok := tt.Find("Code editor")
	if !ok {
		t.Fatal("expected Code editor element mounted in Raw tab")
	}
	tt.ClickAt(ui.Point{X: edRect.X + edRect.W/2, Y: edRect.Y + edRect.H/2})
	if !m.editorDrawer.CodeEditor.Focused() {
		t.Fatal("expected editor.View to hold focus after click")
	}
	beforeText := m.editorDrawer.EditBuf.String()
	tt.Type(" ")
	if m.editorDrawer.EditBuf.String() == beforeText {
		t.Fatal("expected typing into editor.View to modify buffer")
	}
	// 触发无关 UIRev 刷新（模拟后台刷新或同抽屉其他状态变化），编辑器绝不能失焦或重建
	uikit.BumpUI()
	tt.Frame()
	if !m.editorDrawer.CodeEditor.Focused() {
		t.Fatal("editor.View lost focus after uikit.BumpUI(); it must stay outside coarse uikit.Dynamic")
	}

	// 3. 切回 Visual Tab 并展开供应商搜索框（PickerQuery）与模型搜索框（ModelQuery），
	// 打字实时筛选时输入框绝不能失焦
	m.editorDrawer.SubTab = 0
	m.editorTools.ContextKey = ag.Key
	m.editorTools.PickerOpen = true
	models := make([]fetchedModelItem, 0, 12)
	for i := 0; i < 12; i++ {
		models = append(models, fetchedModelItem{ID: "claude-model-" + strconv.Itoa(i)})
	}
	m.editorTools.FetchResult = &endpointFetchResult{Models: models, LatencyMs: 25}
	uikit.BumpUI()
	tt.Frame()

	searchLabel := i18n.T("t_shared_ep_relay_search_ph")
	if err := tt.Focus(searchLabel); err != nil {
		t.Fatalf("Focus relay search input (%q) failed: %v", searchLabel, err)
	}
	tt.Type("open")
	if m.editorTools.PickerQuery != "open" {
		t.Fatalf("PickerQuery = %q, want %q", m.editorTools.PickerQuery, "open")
	}
	if !tt.Focused(searchLabel) {
		t.Fatal("relay search TextInput lost focus while typing live filter query")
	}

	modelSearchLabel := i18n.T("t_shared_ep_model_filter_ph")
	if err := tt.Focus(modelSearchLabel); err != nil {
		t.Fatalf("Focus model search input (%q) failed: %v", modelSearchLabel, err)
	}
	tt.Type("model-1")
	if m.editorTools.ModelQuery != "model-1" {
		t.Fatalf("ModelQuery = %q, want %q", m.editorTools.ModelQuery, "model-1")
	}
	if !tt.Focused(modelSearchLabel) {
		t.Fatal("model search TextInput lost focus while typing live filter query")
	}

	// 4. 关闭编辑抽屉，等待抽屉离场动效结束后验证首页卡片上的快捷上游配置切换条可点击切换
	m.CloseEditorDrawer()
	uikit.BumpUI()
	tt.Advance(300 * time.Millisecond)
	origProfileID := m.agents[0].ActiveProfileID
	otherProfileLabel := i18n.T("t_profiles_demo_claude_official_name")
	if err := tt.Click(otherProfileLabel); err != nil {
		t.Fatalf("Click quick profile chip (%q) failed: %v", otherProfileLabel, err)
	}
	if m.agents[0].ActiveProfileID == origProfileID {
		t.Fatalf("expected clicking quick profile chip to switch active profile from %q", origProfileID)
	}

	// 5. 逐一打开并关闭全部弹窗，确认零 Untracked / OwnedWrites / StaticEffects
	m.OpenAddUpstreamProfileModal(m.agents[0])
	uikit.BumpUI()
	tt.Frame()
	m.profileModal.Open = false

	m.OpenAgentUpdateModal(m.agents[0])
	uikit.BumpUI()
	tt.Frame()
	m.agentUpdateModal.Open = false

	m.OpenCustomConfigModal(-1)
	uikit.BumpUI()
	tt.Frame()
	m.customCfgModal.Open = false
	uikit.BumpUI()
	tt.Frame()

	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads after full interaction: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites after full interaction: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects after full interaction: %v", got)
	}
}

type stubRemoteDiscoveryProv struct {
	snap registry.RemoteDiscoverySnapshot
}

func (s *stubRemoteDiscoveryProv) RemoteSnapshot() registry.RemoteDiscoverySnapshot {
	return s.snap
}

type stubRulesRuntimePort struct {
	rules  []model.RuleFile
	skills []model.SkillEntry
	mcps   []appcfg.MCPServerConfig
}

func (s *stubRulesRuntimePort) RuleFiles() []model.RuleFile          { return s.rules }
func (s *stubRulesRuntimePort) Skills() []model.SkillEntry           { return s.skills }
func (s *stubRulesRuntimePort) MCPServers() []appcfg.MCPServerConfig { return s.mcps }
func (s *stubRulesRuntimePort) ReloadAssets()                        {}

type stubRemoteFilePort struct {
	mu          sync.Mutex
	readCalls   int
	writeCalls  int
	lastHostID  string
	lastPath    string
	lastWritten []byte
	content     []byte
	hostName    string
	readErr     error
	writeErr    error
	readMtime   time.Time
	writeMtime  time.Time
}

func (s *stubRemoteFilePort) ReadRemoteFile(_ context.Context, hostID, remotePath string) ([]byte, string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readCalls++
	s.lastHostID = hostID
	s.lastPath = remotePath
	if s.readErr != nil {
		return nil, s.hostName, time.Time{}, s.readErr
	}
	return append([]byte(nil), s.content...), s.hostName, s.readMtime, nil
}

func (s *stubRemoteFilePort) WriteRemoteFile(_ context.Context, hostID, remotePath string, content []byte) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeCalls++
	s.lastHostID = hostID
	s.lastPath = remotePath
	if s.writeErr != nil {
		return time.Time{}, s.writeErr
	}
	s.lastWritten = append([]byte(nil), content...)
	s.content = append([]byte(nil), content...)
	return s.writeMtime, nil
}

func TestRefreshRequestedEventRemoteSyncAndRulesDelegation(t *testing.T) {
	h := newStubAgentsHost(false)
	claudeSpec, _ := registry.FindSpec("claude")
	codexSpec, _ := registry.FindSpec("codex")

	remoteEnv := envscan.Environment{ID: "ssh:prod-01", Kind: envscan.KindSSH, Label: "SSH · prod-01", SSHHost: "10.0.0.10"}
	remoteProv := &stubRemoteDiscoveryProv{
		snap: registry.RemoteDiscoverySnapshot{
			Envs: []envscan.Environment{remoteEnv},
			Agents: []registry.DiscoveredAgent{
				{
					Key:               "ssh:prod-01:claude",
					Spec:              claudeSpec,
					Env:               remoteEnv,
					Installed:         true,
					PrimaryConfigPath: "ssh://prod-01/home/ops/.claude/settings.json",
				},
			},
		},
	}
	host.ProvideService[registry.RemoteDiscoveryProvider](h, remoteProv)

	rulesStub := &stubRulesRuntimePort{
		rules:  []model.RuleFile{{ID: "r1", Path: `C:\Users\demo\.claude\CLAUDE.md`, Exists: true}},
		skills: []model.SkillEntry{{ID: "s1", Name: "audit"}},
		mcps:   []appcfg.MCPServerConfig{{ID: "m1", Name: "github", Transport: "stdio", Command: "npx"}},
	}
	host.ProvideService[host.RulesRuntimePort](h, rulesStub)

	m := New()
	var discoverCalls int
	var discoveredEnvs []envscan.Environment
	m.SetDiscoverFunc(func(envs []envscan.Environment, _ []appcfg.CustomConfigEntry, _ map[string]string) []registry.DiscoveredAgent {
		discoverCalls++
		discoveredEnvs = append([]envscan.Environment(nil), envs...)
		return []registry.DiscoveredAgent{
			{
				Key:       "windows:claude",
				Spec:      claudeSpec,
				Env:       h.envs[0],
				Installed: true,
			},
		}
	})
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	var refreshedEvents []host.AgentsRefreshedEvent
	unsub := uistore.Subscribe(h.Events(), func(ev host.AgentsRefreshedEvent) {
		refreshedEvents = append(refreshedEvents, ev)
	})
	defer unsub()

	// 1. RefreshRequestedEvent triggers discovery and merges synced remote SSH agents
	uistore.Publish(h.Events(), host.RefreshRequestedEvent{
		At:           time.Now(),
		Environments: h.envs,
		Initial:      true,
	})
	if discoverCalls != 1 || len(discoveredEnvs) != 2 {
		t.Fatalf("expected discoverFn called once with 2 local envs, got calls=%d envs=%d", discoverCalls, len(discoveredEnvs))
	}
	if len(m.Agents()) != 2 {
		t.Fatalf("expected 1 local + 1 remote agent after RefreshRequestedEvent, got %d", len(m.Agents()))
	}
	if len(refreshedEvents) == 0 {
		t.Fatal("expected AgentsRefreshedEvent published after RefreshRequestedEvent")
	}

	// 2. RemoteHostSyncEvent updates remote agents for that host without wiping local agents
	remoteProv.snap.Agents = []registry.DiscoveredAgent{
		{
			Key:               "ssh:prod-01:claude",
			Spec:              claudeSpec,
			Env:               remoteEnv,
			Installed:         true,
			PrimaryConfigPath: "ssh://prod-01/home/ops/.claude/settings.json",
		},
		{
			Key:               "ssh:prod-01:codex",
			Spec:              codexSpec,
			Env:               remoteEnv,
			Installed:         true,
			PrimaryConfigPath: "ssh://prod-01/home/ops/.codex/config.toml",
		},
	}
	beforeEv := len(refreshedEvents)
	uistore.Publish(h.Events(), host.RemoteHostSyncEvent{Env: remoteEnv})
	if len(m.Agents()) != 3 {
		t.Fatalf("expected 1 local + 2 remote agents after RemoteHostSyncEvent, got %d", len(m.Agents()))
	}
	if len(refreshedEvents) <= beforeEv {
		t.Fatal("expected AgentsRefreshedEvent published after RemoteHostSyncEvent")
	}
	hasLocal, hasRemCodex := false, false
	for _, ag := range m.Agents() {
		if ag.Key == "windows:claude" {
			hasLocal = true
		}
		if ag.Key == "ssh:prod-01:codex" {
			hasRemCodex = true
		}
	}
	if !hasLocal || !hasRemCodex {
		t.Fatalf("expected local and remote codex agents present, hasLocal=%v hasRemCodex=%v", hasLocal, hasRemCodex)
	}

	// 3. RuleFiles/Skills/MCPServers delegate cleanly to host.RulesRuntimePort when local slices are empty
	if len(m.RuleFiles()) != 1 || m.RuleFiles()[0].ID != "r1" {
		t.Fatalf("expected RuleFiles delegated to RulesRuntimePort, got %+v", m.RuleFiles())
	}
	if len(m.Skills()) != 1 || m.Skills()[0].ID != "s1" {
		t.Fatalf("expected Skills delegated to RulesRuntimePort, got %+v", m.Skills())
	}
	if len(m.MCPServers()) != 1 || m.MCPServers()[0].ID != "m1" {
		t.Fatalf("expected MCPServers delegated to RulesRuntimePort, got %+v", m.MCPServers())
	}

	// 4. Shutdown unsubscribes cleanly
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	unsub()
	if h.Events().SubscriberCount() != 0 {
		t.Fatalf("expected 0 event subscribers after Shutdown, got %d", h.Events().SubscriberCount())
	}
}

func TestRemoteFileEditingInEditorDrawer(t *testing.T) {
	h := newStubAgentsHost(false)
	h.snapDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	// 1. Missing RemoteFilePort returns clear error
	if err := m.OpenFile(host.EditorOpenRequest{RemoteHost: "prod-01", RemotePath: "/home/ops/.claude/settings.json"}); err == nil {
		t.Fatal("expected error when sshcore.RemoteFilePort is not registered")
	}

	// 2. Register stub RemoteFilePort and open remote file via OpenFile
	readAt := time.Now().Add(-time.Minute)
	writeAt := time.Now()
	rfStub := &stubRemoteFilePort{
		content:    []byte("{\"model\":\"claude-sonnet-4-5\"}\n"),
		hostName:   "prod-gpu-01",
		readMtime:  readAt,
		writeMtime: writeAt,
	}
	host.ProvideService[sshcore.RemoteFilePort](h, rfStub)

	if err := m.OpenFile(host.EditorOpenRequest{
		RemoteHost: "prod-01",
		RemotePath: "/home/ops/.claude/settings.json",
		Title:      "prod-01:settings.json",
		SubTab:     1,
	}); err != nil {
		t.Fatalf("OpenFile remote failed: %v", err)
	}
	if rfStub.readCalls != 1 || rfStub.lastHostID != "prod-01" || rfStub.lastPath != "/home/ops/.claude/settings.json" {
		t.Fatalf("unexpected ReadRemoteFile invocation: calls=%d host=%q path=%q", rfStub.readCalls, rfStub.lastHostID, rfStub.lastPath)
	}
	if !m.editorDrawer.Open || !m.editorDrawer.RemoteMode || m.editorDrawer.SubTab != 1 {
		t.Fatalf("expected drawer open in RemoteMode Raw tab, got %+v", m.editorDrawer)
	}
	if m.editorDrawer.LoadedPath != "sftp://prod-01/home/ops/.claude/settings.json" || m.editorDrawer.RemoteHostName != "prod-gpu-01" {
		t.Fatalf("unexpected remote drawer metadata: loaded=%q hostName=%q", m.editorDrawer.LoadedPath, m.editorDrawer.RemoteHostName)
	}
	if m.editorDrawer.OriginalText != string(rfStub.content) || m.editorDrawer.EditBuf == nil || m.editorDrawer.CodeEditor == nil || m.editorDrawer.DiffViewer == nil {
		t.Fatal("expected OriginalText, EditBuf, CodeEditor, and DiffViewer populated from ReadRemoteFile")
	}

	// Render drawer headlessly in RemoteMode without any local DiscoveredAgent (Raw + Diff tabs)
	p := uikit.PaletteFor(false)
	for _, tab := range []int{1, 2} {
		m.editorDrawer.SubTab = tab
		ui.NewTester(func() {
			h.Overlays().RenderAll(p)
		}, 1280, 800).Frame()
	}
	m.editorDrawer.SubTab = 1

	// 3. Invalid JSON blocks remote write
	m.editorDrawer.EditBuf.Reset("{invalid-json")
	m.saveEditorConfig(false)
	if m.editorDrawer.ValidationErr == "" || rfStub.writeCalls != 0 {
		t.Fatalf("expected syntax validation error to block remote write: err=%q writes=%d", m.editorDrawer.ValidationErr, rfStub.writeCalls)
	}

	// 4. Valid JSON saves via WriteRemoteFile and closes drawer when requested
	updatedJSON := "{\n  \"model\": \"claude-opus-4-6\"\n}\n"
	m.editorDrawer.EditBuf.Reset(updatedJSON)
	m.saveEditorConfig(true)
	if rfStub.writeCalls != 1 || string(rfStub.lastWritten) != updatedJSON {
		t.Fatalf("expected WriteRemoteFile called with updated content, calls=%d written=%q", rfStub.writeCalls, string(rfStub.lastWritten))
	}
	if m.editorDrawer.OriginalText != updatedJSON || m.editorDrawer.Open {
		t.Fatalf("expected OriginalText updated and drawer closed after saveClose, open=%v", m.editorDrawer.Open)
	}

	// 5. OpenAgentEditor on remote SSH DiscoveredAgent opens inline drawer in RemoteMode
	claudeSpec, _ := registry.FindSpec("claude")
	remoteEnv := envscan.Environment{ID: "ssh:prod-01", Kind: envscan.KindSSH, Label: "SSH · prod-gpu-01"}
	m.SetAgents([]registry.DiscoveredAgent{
		{
			Key:               "ssh:prod-01:claude",
			Spec:              claudeSpec,
			Env:               remoteEnv,
			Installed:         true,
			PrimaryConfigPath: "ssh://prod-01/home/ops/.claude/settings.json",
		},
	})
	m.OpenAgentEditor("ssh:prod-01:claude", 0)
	if !m.editorDrawer.Open || !m.editorDrawer.RemoteMode || m.editorDrawer.AgentKey != "ssh:prod-01:claude" {
		t.Fatalf("expected OpenAgentEditor on remote SSH agent to open inline drawer in RemoteMode, got open=%v rem=%v key=%q",
			m.editorDrawer.Open, m.editorDrawer.RemoteMode, m.editorDrawer.AgentKey)
	}

	// 6. ReadRemoteFile error surfaces in ValidationErr and toast
	rfStub.readErr = errors.New("sftp permission denied")
	beforeToasts := len(h.toasts)
	if err := m.OpenRemoteFileInEditor("prod-01", "prod-gpu-01", "/root/secret.json", 1); err != nil {
		t.Fatalf("OpenRemoteFileInEditor returned unexpected sync error: %v", err)
	}
	if m.editorDrawer.ValidationErr == "" || len(h.toasts) <= beforeToasts {
		t.Fatalf("expected read error surfaced in ValidationErr and toast: err=%q toasts=%d", m.editorDrawer.ValidationErr, len(h.toasts))
	}
}

func TestAgentsUIBoundaryAndNoHardcodedCJK(t *testing.T) {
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
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/modules/") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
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
