package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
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
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubEnvHost struct {
	cfg           appcfg.Config
	activeMod     host.ModuleID
	navHistory    []host.ModuleID
	query         string
	demo          bool
	envs          []envscan.Environment
	overlays      *host.OverlayStack
	events        *uistore.EventBus
	services      *host.ServiceStore
	saveCoord     *host.SaveCoordinator
	toasts        []host.ToastSpec
	confirms      []host.ConfirmSpec
	changes       []appcfg.ChangeRecord
	launchedCmds  []host.TerminalLaunchRequest
	copiedTexts   []string
	saveCfgCalled int
	dataDir       string
	snapDir       string
	onUpdateUI    func(func())
}

func newStubEnvHost(demo bool) *stubEnvHost {
	return &stubEnvHost{
		cfg:       appcfg.DefaultConfig(),
		activeMod: host.ModuleEnv,
		demo:      demo,
		envs: []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11 (24H2)", OSFamily: "windows11", HomeDir: `C:\Users\demo`},
			{ID: "wsl:ubuntu-24.04:demo", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "WSL · Ubuntu 24.04", OSFamily: "ubuntu", HomeDir: "/home/demo"},
		},
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
	}
}

var _ host.HostContext = (*stubEnvHost)(nil)

func (h *stubEnvHost) ActiveModule() host.ModuleID { return h.activeMod }
func (h *stubEnvHost) Navigate(id host.ModuleID, _ any) {
	h.activeMod = id
	h.navHistory = append(h.navHistory, id)
}
func (h *stubEnvHost) SetSidebarMode(_ string)          {}
func (h *stubEnvHost) Confirm(spec host.ConfirmSpec)    { h.confirms = append(h.confirms, spec) }
func (h *stubEnvHost) OpenFileLock(_ host.FileLockSpec) {}
func (h *stubEnvHost) Toast(spec host.ToastSpec)        { h.toasts = append(h.toasts, spec) }
func (h *stubEnvHost) Notify(_ host.NotificationSpec)   {}
func (h *stubEnvHost) TrackFeature(_, _, _ string, _ map[string]any) {
}
func (h *stubEnvHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	if h.onUpdateUI != nil {
		h.onUpdateUI(fn)
		return
	}
	fn()
}
func (h *stubEnvHost) Config() appcfg.Config { return h.cfg }
func (h *stubEnvHost) UpdateConfig(fn func(*appcfg.Config)) {
	if fn != nil {
		fn(&h.cfg)
	}
}
func (h *stubEnvHost) SaveConfigAsync()          { h.saveCfgCalled++ }
func (h *stubEnvHost) Layout() appcfg.DataLayout { return appcfg.DataLayout{} }
func (h *stubEnvHost) DataDir() string           { return h.dataDir }
func (h *stubEnvHost) SnapDir() string           { return h.snapDir }
func (h *stubEnvHost) ConfigPath() string        { return "" }
func (h *stubEnvHost) Hub() *storage.Hub         { return nil }
func (h *stubEnvHost) Writable() bool            { return true }
func (h *stubEnvHost) IsDemo() bool              { return h.demo }
func (h *stubEnvHost) IsDev() bool               { return false }
func (h *stubEnvHost) DisableDesktop() bool      { return true }
func (h *stubEnvHost) IsRTL() bool               { return false }
func (h *stubEnvHost) IsCJK() bool               { return false }
func (h *stubEnvHost) EffectiveLocale() string   { return "en" }
func (h *stubEnvHost) StartedAt() time.Time      { return time.Now() }
func (h *stubEnvHost) Query() string             { return h.query }
func (h *stubEnvHost) SetQuery(q string)         { h.query = q }
func (h *stubEnvHost) Window() *mygo.Window      { return nil }
func (h *stubEnvHost) Overlays() *host.OverlayStack {
	return h.overlays
}
func (h *stubEnvHost) Events() *uistore.EventBus         { return h.events }
func (h *stubEnvHost) Services() *host.ServiceStore      { return h.services }
func (h *stubEnvHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubEnvHost) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		h.launchedCmds = append(h.launchedCmds, req)
		return nil
	})
}
func (h *stubEnvHost) Editor() host.EditorPort { return nil }
func (h *stubEnvHost) CopyToClipboard(text string) {
	h.copiedTexts = append(h.copiedTexts, text)
}
func (h *stubEnvHost) Environments() []envscan.Environment { return h.envs }
func (h *stubEnvHost) RefreshAll()                         {}
func (h *stubEnvHost) RecordChange(rec appcfg.ChangeRecord) {
	h.changes = append(h.changes, rec)
}
func (h *stubEnvHost) RefreshChangeLogs()      {}
func (h *stubEnvHost) ShowAndFocus()           {}
func (h *stubEnvHost) RequestQuitForRelaunch() {}

type stubNetProbePort struct {
	results map[string]host.NetProbeInfo
	total   int
	pending int
	failed  int
}

func (s *stubNetProbePort) AgentProbeResults() map[string]host.NetProbeInfo { return s.results }
func (s *stubNetProbePort) Summary() (int, int, int)                        { return s.total, s.pending, s.failed }
func (s *stubNetProbePort) EnsureChecked()                                  {}

type stubAgentPort struct {
	agents []registry.DiscoveredAgent
}

func (s *stubAgentPort) Agents() []registry.DiscoveredAgent                  { return s.agents }
func (s *stubAgentPort) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (s *stubAgentPort) ConfigProfiles() []registry.ConfigProfile            { return nil }
func (s *stubAgentPort) SavedAccounts() []registry.SavedOAuthAccount         { return nil }
func (s *stubAgentPort) MCPServers() []appcfg.MCPServerConfig                { return nil }
func (s *stubAgentPort) RuleFiles() []model.RuleFile                         { return nil }
func (s *stubAgentPort) Skills() []model.SkillEntry                          { return nil }
func (s *stubAgentPort) RefreshAgents()                                      {}
func (s *stubAgentPort) RefreshProfiles()                                    {}
func (s *stubAgentPort) RefreshAccounts()                                    {}
func (s *stubAgentPort) OpenCustomConfigModal(_ int)                         {}

func TestFeatureContractAndEnvDoctorPort(t *testing.T) {
	h := newStubEnvHost(true)
	h.activeMod = host.ModuleAgents

	m := New()
	if m.ID() != host.ModuleEnv {
		t.Fatalf("ID() = %q, want %q", m.ID(), host.ModuleEnv)
	}
	meta := m.Meta()
	if meta.ID != host.ModuleEnv || meta.Group != host.GroupTools || meta.Icon == nil || meta.LabelKey == "" {
		t.Fatalf("unexpected Meta: %+v", meta)
	}
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if m.ActiveTab() != 3 {
		t.Fatalf("default ActiveTab() = %d, want 3", m.ActiveTab())
	}

	// 验证 EnvDoctorPort 已注册到宿主 ServiceStore 并可跨域调用
	docPort, ok := host.UseService[host.EnvDoctorPort](h)
	if !ok || docPort == nil {
		t.Fatal("expected EnvDoctorPort to be registered in ServiceStore")
	}
	docPort.OpenAgentDoctor("codex")
	if m.ActiveTab() != 0 || m.SelectedAgentID() != "codex" || h.ActiveModule() != host.ModuleEnv {
		t.Fatalf("OpenAgentDoctor state mismatch: tab=%d agent=%q activeMod=%q", m.ActiveTab(), m.SelectedAgentID(), h.ActiveModule())
	}

	h.activeMod = host.ModuleAgents
	docPort.OpenVersionsForRuntime("python")
	if m.ActiveTab() != 3 || m.SelectedRuntimeID() != "python" || h.ActiveModule() != host.ModuleEnv {
		t.Fatalf("OpenVersionsForRuntime state mismatch: tab=%d rt=%q activeMod=%q", m.ActiveTab(), m.SelectedRuntimeID(), h.ActiveModule())
	}

	// 验证 RouteReceiver 与 CommandProvider
	m.OnNavigate("wsl")
	if m.ActiveTab() != 5 || m.ws.CacheProjectSubTab != 2 {
		t.Fatalf("OnNavigate(wsl) mismatch: tab=%d sub=%d", m.ActiveTab(), m.ws.CacheProjectSubTab)
	}
	m.OnNavigate(RoutePayload{Tab: 4, SubTab: 1})
	if m.ActiveTab() != 4 || m.ws.VarSubTab != 1 {
		t.Fatalf("OnNavigate(RoutePayload) mismatch: tab=%d varSub=%d", m.ActiveTab(), m.ws.VarSubTab)
	}
	if cmds := m.Commands(); len(cmds) < 5 {
		t.Fatalf("expected >=5 command palette actions, got %d", len(cmds))
	}

	// 验证 LifecycleHook
	m.OnEnter()
	m.OnLeave()
	if blk := m.BeforeQuit(false); blk != nil {
		t.Fatalf("expected nil QuitBlocker, got %+v", blk)
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestOverlayRegistrationAndDemoMutations(t *testing.T) {
	h := newStubEnvHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	if h.Overlays().Len() != 1 {
		t.Fatalf("expected 1 registered overlay, got %d", h.Overlays().Len())
	}
	if h.Overlays().HasBlockingModal() {
		t.Fatal("expected modal closed initially")
	}

	m.OpenNewEnvVarModal(envmgr.ScopeUser)
	if !h.Overlays().HasBlockingModal() || h.Overlays().TopOpenID() != "env_var_modal" {
		t.Fatalf("expected env_var_modal open, top=%q", h.Overlays().TopOpenID())
	}
	if !h.Overlays().HandleEscape() || h.Overlays().HasBlockingModal() {
		t.Fatal("expected Escape to close env_var_modal")
	}

	// 验证环境变量新增写入（演示模式）
	m.OpenNewEnvVarModal(envmgr.ScopeUser)
	m.ws.VarModal.Name = "DEMO_CUSTOM_KEY"
	m.ws.VarModal.Value = "demo-value"
	m.commitEnvVarModal()
	if m.ws.VarModal.Open {
		t.Fatal("expected env_var_modal to close after valid commit")
	}
	rep, ok := m.currentEnvReport()
	if !ok {
		t.Fatal("expected demo env report")
	}
	foundVar := false
	for _, v := range rep.WinEnv.Vars {
		if v.Name == "DEMO_CUSTOM_KEY" && v.Value == "demo-value" {
			foundVar = true
		}
	}
	if !foundVar {
		t.Fatal("expected DEMO_CUSTOM_KEY persisted in demo env report")
	}

	// 验证 WSL2 治理保存确认链
	m.RefreshWSL2GovernorAsync(false)
	m.wsl.MemoryDraft = "12GB"
	m.RequestSaveWSLConfig()
	if len(h.confirms) == 0 || h.confirms[len(h.confirms)-1].OnConfirm == nil {
		t.Fatal("expected confirm dialog for WSL config save")
	}
	h.confirms[len(h.confirms)-1].OnConfirm()
	if m.wsl.Config.Memory != "12GB" {
		t.Fatalf("expected demo WSL config Memory=12GB, got %q", m.wsl.Config.Memory)
	}
}

func TestHeadlessRenderAllTabsAndOverlayWithNetworkPort(t *testing.T) {
	h := newStubEnvHost(true)
	host.ProvideService[host.NetworkProbePort](h, &stubNetProbePort{
		total:   12,
		pending: 0,
		failed:  1,
		results: map[string]host.NetProbeInfo{
			"claude": {TargetID: "site-claude", OK: true, LatencyMs: 92, Status: 200, CheckedAt: time.Now()},
			"codex":  {TargetID: "site-codex", OK: false, LatencyMs: 5000, ErrorCode: "timeout", CheckedAt: time.Now()},
		},
	})
	host.ProvideService[registry.AgentRuntimePort](h, &stubAgentPort{
		agents: []registry.DiscoveredAgent{
			{
				Key:       "windows:claude",
				Installed: true,
				Env:       h.envs[0],
				Spec:      registry.AgentSpec{ID: "claude", Name: "Claude Code"},
			},
		},
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	for _, dark := range []bool{false, true} {
		p := uikit.PaletteFor(dark)
		for _, tab := range []int{0, 1, 2, 3, 4, 5, 6} {
			m.SetActiveTab(tab)
			if tab == 3 {
				for _, sub := range []int{0, 1, 2, 3} {
					m.ws.VersionsSubTab = sub
					tt := ui.NewTester(func() {
						ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
							m.Render(p)
						})
					}, 1200, 760)
					tt.Frame()
				}
				continue
			}
			if tab == 4 {
				for _, sub := range []int{0, 1, 2, 3} {
					m.ws.VarSubTab = sub
					m.OpenNewEnvVarModal(envmgr.ScopeUser)
					tt := ui.NewTester(func() {
						ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
							m.Render(p)
						})
						h.Overlays().RenderAll(p)
					}, 1200, 760)
					tt.Frame()
				}
				m.ws.VarModal.Open = false
				continue
			}
			if tab == 5 {
				for _, sub := range []int{0, 1, 2} {
					m.ws.CacheProjectSubTab = sub
					tt := ui.NewTester(func() {
						ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
							m.Render(p)
						})
					}, 1200, 760)
					tt.Frame()
				}
				continue
			}
			tt := ui.NewTester(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					m.Render(p)
				})
			}, 1200, 760)
			tt.Frame()
		}
	}
}

func TestEnvManagerUIBoundaryAndNoHardcodedCJK(t *testing.T) {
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
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/env_manager" &&
				!strings.HasPrefix(pathVal, "agent_deck/internal/modules/env_manager/") {
				t.Errorf("%s imports forbidden sibling module %q", name, pathVal)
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

func TestBatchDeletePathEnvVarsAndGlobalPackages(t *testing.T) {
	h := newStubEnvHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	rep, ok := m.currentEnvReport()
	if !ok {
		t.Fatal("expected demo env report")
	}

	// 1. 跨 User + Machine 多选批量移除 PATH 条目
	var pickedUser, pickedMachine envmgr.PathItem
	foundU, foundM := false, false
	for _, it := range rep.WinEnv.PathItems {
		if it.Scope == envmgr.ScopeUser && !foundU {
			pickedUser = it
			foundU = true
		}
		if it.Scope == envmgr.ScopeMachine && !foundM {
			pickedMachine = it
			foundM = true
		}
	}
	if !foundU || !foundM {
		t.Fatalf("expected both user and machine PATH items in demo report, got %d items", len(rep.WinEnv.PathItems))
	}
	origPathCount := len(rep.WinEnv.PathItems)
	m.SelectPathItems([]envmgr.PathItem{pickedUser, pickedMachine}, false)
	if got := len(m.SelectedPathItems(rep.WinEnv)); got != 2 {
		t.Fatalf("selected PATH count = %d, want 2", got)
	}

	// 选中状态下无头渲染 PATH 子页签，确保批量工具条与勾选框渲染正常
	p := uikit.PaletteFor(false)
	m.SetActiveTab(4)
	m.ws.VarSubTab = 0
	ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.Render(p) })
	}, 1200, 760).Frame()

	confirmsBefore := len(h.confirms)
	m.RequestDeleteSelectedPathItems()
	if len(h.confirms) != confirmsBefore+1 {
		t.Fatalf("expected confirm dialog for batch PATH delete")
	}
	spec := h.confirms[len(h.confirms)-1]
	if !spec.Danger || !strings.Contains(spec.Details, pickedUser.Raw) || !strings.Contains(spec.Details, pickedMachine.Raw) {
		t.Fatalf("unexpected batch PATH confirm spec: %+v", spec)
	}
	spec.OnConfirm()

	repAfter, _ := m.currentEnvReport()
	if len(repAfter.WinEnv.PathItems) != origPathCount-2 {
		t.Fatalf("PATH item count after batch delete = %d, want %d", len(repAfter.WinEnv.PathItems), origPathCount-2)
	}
	if len(m.ws.PathSelected) != 0 {
		t.Fatalf("expected PathSelected cleared after batch delete, got %d", len(m.ws.PathSelected))
	}

	// 安全防护：勾选全部 Machine PATH 必须被拦截、拒绝清空系统 PATH
	var allMachine []envmgr.PathItem
	for _, it := range repAfter.WinEnv.PathItems {
		if it.Scope == envmgr.ScopeMachine {
			allMachine = append(allMachine, it)
		}
	}
	if len(allMachine) > 0 {
		m.SelectPathItems(allMachine, false)
		cBefore := len(h.confirms)
		m.RequestDeleteSelectedPathItems()
		if len(h.confirms) != cBefore {
			t.Fatal("expected clearing all Machine PATH entries to be rejected before confirm")
		}
		m.ClearPathSelection()
	}

	// 2. 多选批量删除环境变量（验证密钥值脱敏与清除选中态）
	m.OpenNewEnvVarModal(envmgr.ScopeUser)
	m.ws.VarModal.Name = "DEMO_BATCH_ONE"
	m.ws.VarModal.Value = "val-1"
	m.commitEnvVarModal()

	m.OpenNewEnvVarModal(envmgr.ScopeUser)
	m.ws.VarModal.Name = "DEMO_BATCH_API_KEY"
	m.ws.VarModal.Value = "sk-super-secret-value-999"
	m.commitEnvVarModal()

	repVars, _ := m.currentEnvReport()
	var targets []envmgr.EnvVarEntry
	for _, v := range repVars.WinEnv.Vars {
		if v.Name == "DEMO_BATCH_ONE" || v.Name == "DEMO_BATCH_API_KEY" {
			targets = append(targets, v)
		}
	}
	if len(targets) != 2 {
		t.Fatalf("expected 2 added demo env vars, got %d", len(targets))
	}
	origVarCount := len(repVars.WinEnv.Vars)
	m.SelectEnvVars(targets)
	m.ws.VarSubTab = 1
	ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.Render(p) })
	}, 1200, 760).Frame()

	cBefore := len(h.confirms)
	m.RequestDeleteSelectedEnvVars()
	if len(h.confirms) != cBefore+1 {
		t.Fatal("expected confirm dialog for batch env var delete")
	}
	varSpec := h.confirms[len(h.confirms)-1]
	if !varSpec.Danger || strings.Contains(varSpec.Details, "sk-super-secret-value-999") {
		t.Fatalf("expected danger confirm with masked secret in details, got: %+v", varSpec)
	}
	varSpec.OnConfirm()

	repVarsAfter, _ := m.currentEnvReport()
	if len(repVarsAfter.WinEnv.Vars) != origVarCount-2 {
		t.Fatalf("env var count after batch delete = %d, want %d", len(repVarsAfter.WinEnv.Vars), origVarCount-2)
	}
	if len(m.ws.VarSelected) != 0 {
		t.Fatalf("expected VarSelected cleared after batch delete, got %d", len(m.ws.VarSelected))
	}

	// 3. 全局包多选批量卸载确认与命令拼装
	curEnv := h.envs[0]
	rk := globalPkgReportKey(curEnv.ID, "npm")
	m.ws.GlobalPkgReports[rk] = envmgr.GlobalPackagesReport{
		ManagerID: "npm",
		Packages: []envmgr.GlobalPackage{
			{Name: "@anthropic-ai/claude-code", Version: "1.0.0", ManagerID: "npm"},
			{Name: "typescript", Version: "5.8.0", ManagerID: "npm"},
		},
	}
	m.SelectAllGlobalPackages(curEnv, "npm", false)
	m.SetActiveTab(3)
	m.ws.VersionsSubTab = 3
	m.ws.GlobalPkgMgrByRT[m.ws.SelectedRuntimeID] = "npm"
	ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.Render(p) })
	}, 1200, 760).Frame()

	cBefore = len(h.confirms)
	m.RequestUninstallSelectedGlobalPackages(curEnv, "npm")
	if len(h.confirms) != cBefore+1 {
		t.Fatal("expected confirm dialog for batch global package uninstall")
	}
	pkgSpec := h.confirms[len(h.confirms)-1]
	if !pkgSpec.Danger || !strings.Contains(pkgSpec.Details, "npm uninstall -g '@anthropic-ai/claude-code' typescript") {
		t.Fatalf("unexpected batch global pkg uninstall confirm spec: %+v", pkgSpec)
	}
	pkgSpec.OnConfirm()
	if m.ws.GlobalPkgSelected[globalPkgItemKey(curEnv.ID, "npm", "typescript")] {
		t.Fatal("expected global package selection cleared after confirming batch uninstall")
	}
}

func TestEnvBatchPathReviewRegressions(t *testing.T) {
	t.Run("confirmation_conflict_preserves_concurrent_path_changes", func(t *testing.T) {
		h := newStubEnvHost(true)
		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		rep := m.reports[m.selectedEnvID]
		rep.WinEnv.UserPathRaw = `C:\Keep;C:\RemoveMe;C:\RemovedElsewhere`
		rep.WinEnv.MachinePathRaw = `C:\Windows\System32`
		items, inv, dup := envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(string) bool { return true })
		rep.WinEnv.PathItems = items
		rep.WinEnv.InvalidPathCnt = inv
		rep.WinEnv.DupPathCnt = dup
		m.reports[m.selectedEnvID] = rep

		// 仅勾选 C:\RemoveMe 并打开确认框
		var removeItem envmgr.PathItem
		for _, it := range items {
			if it.Scope == envmgr.ScopeUser && it.Raw == `C:\RemoveMe` {
				removeItem = it
				break
			}
		}
		m.SelectPathItems([]envmgr.PathItem{removeItem}, false)
		m.RequestDeleteSelectedPathItems()
		if len(h.confirms) == 0 {
			t.Fatal("expected confirm dialog")
		}
		confirmSpec := h.confirms[len(h.confirms)-1]

		// 确认框打开期间：安装器新增 C:\FreshSDK，且 C:\RemovedElsewhere 已被移除
		repDuring := m.reports[m.selectedEnvID]
		repDuring.WinEnv.UserPathRaw = `C:\Keep;C:\RemoveMe;C:\FreshSDK`
		itemsDuring, _, _ := envmgr.BuildPathItems(repDuring.WinEnv.MachinePathRaw, repDuring.WinEnv.UserPathRaw, nil, func(string) bool { return true })
		repDuring.WinEnv.PathItems = itemsDuring
		m.reports[m.selectedEnvID] = repDuring

		// 严格冲突策略：保留当前全部目录，取消整批并要求重新确认
		confirmSpec.OnConfirm()
		gotRaw := m.reports[m.selectedEnvID].WinEnv.UserPathRaw
		if gotRaw != `C:\Keep;C:\RemoveMe;C:\FreshSDK` {
			t.Fatalf("confirmation conflict changed PATH: %q", gotRaw)
		}
	})

	t.Run("selection_follows_directory_identity_across_refresh", func(t *testing.T) {
		h := newStubEnvHost(true)
		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		rep := m.reports[m.selectedEnvID]
		rep.WinEnv.MachinePathRaw = `C:\Windows\System32`
		rep.WinEnv.UserPathRaw = `C:\A;C:\B;C:\C`
		rep.WinEnv.PathItems, _, _ = envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(string) bool { return true })
		m.reports[m.selectedEnvID] = rep

		// 勾选 B
		var itemB envmgr.PathItem
		for _, it := range rep.WinEnv.PathItems {
			if it.Scope == envmgr.ScopeUser && it.Raw == `C:\B` {
				itemB = it
				break
			}
		}
		m.SelectPathItems([]envmgr.PathItem{itemB}, false)

		// 刷新列表：头部插入 X -> X;A;B;C，B 索引偏移但选中仍必须锚定在 B
		rep.WinEnv.UserPathRaw = `C:\X;C:\A;C:\B;C:\C`
		rep.WinEnv.PathItems, _, _ = envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(string) bool { return true })
		m.reports[m.selectedEnvID] = rep
		m.pruneEnvSelection(rep.WinEnv)

		sel := m.SelectedPathItems(rep.WinEnv)
		if len(sel) != 1 || sel[0].Raw != `C:\B` {
			t.Fatalf("expected selection anchored on C:\\B after refresh shift, got %+v", sel)
		}

		// 若 B 被外部移除，则选中集自动清空
		rep.WinEnv.UserPathRaw = `C:\X;C:\A;C:\C`
		rep.WinEnv.PathItems, _, _ = envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(string) bool { return true })
		m.reports[m.selectedEnvID] = rep
		m.pruneEnvSelection(rep.WinEnv)
		if got := m.SelectedPathItems(rep.WinEnv); len(got) != 0 {
			t.Fatalf("expected selection cleared once C:\\B is removed externally, got %+v", got)
		}
	})

	t.Run("select_issues_only_clears_previously_selected_normal_dirs", func(t *testing.T) {
		h := newStubEnvHost(true)
		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		rep := m.reports[m.selectedEnvID]

		// 先全选（包含正常目录和异常目录）
		m.SelectPathItems(rep.WinEnv.PathItems, false)
		if len(m.SelectedPathItems(rep.WinEnv)) != len(rep.WinEnv.PathItems) {
			t.Fatalf("expected all %d items selected", len(rep.WinEnv.PathItems))
		}

		// 再点「仅选异常项」：必须清除全部正常目录，仅保留失效/重复项
		m.SelectPathItems(rep.WinEnv.PathItems, true)
		sel := m.SelectedPathItems(rep.WinEnv)
		if len(sel) == 0 {
			t.Fatal("expected at least 1 issue item selected in demo report")
		}
		for _, it := range sel {
			if it.Exists && !it.Duplicate {
				t.Fatalf("normal PATH entry %q remained selected after SelectPathItems(..., onlyIssues=true)", it.Raw)
			}
		}
	})

	t.Run("partial_cross_scope_failure_records_changelog_and_refreshes_ui", func(t *testing.T) {
		origRemove := removePathTargetsWithBackupFn
		origDelVars := deleteEnvVarsBatchWithBackupFn
		t.Cleanup(func() {
			removePathTargetsWithBackupFn = origRemove
			deleteEnvVarsBatchWithBackupFn = origDelVars
		})

		uiCh := make(chan func(), 4)
		h := newStubEnvHost(false)
		h.dataDir = t.TempDir()
		h.snapDir = t.TempDir()
		h.onUpdateUI = func(fn func()) {
			uiCh <- fn
		}

		snapPath1, err := envmgr.SaveEnvSnapshot(h.snapDir, envmgr.EnvSnapshotPayload{
			Summary: "partial path snapshot",
			Scope:   "mixed",
			Entries: []envmgr.EnvSnapshotVarState{{Scope: envmgr.ScopeMachine, Name: "Path", Existed: true, Value: `C:\Sys`}},
		})
		if err != nil {
			t.Fatalf("SaveEnvSnapshot failed: %v", err)
		}
		removePathTargetsWithBackupFn = func(_ []envmgr.PathRemovalTarget, summary, _ string) (envmgr.EnvMutationResult, error) {
			return envmgr.EnvMutationResult{
				Summary:    summary + " (partial)",
				TargetPath: `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Environment`,
				BackupPath: snapPath1,
				Changed:    true,
				Detail:     "partial_machine_applied",
			}, os.ErrPermission
		}

		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		m.selectedEnvID = h.envs[0].ID
		m.scanning[h.envs[0].ID] = true // 阻止测试中触发真实系统工具链扫描，同时可检验选中清空/快照刷新/审计记录
		m.ws.PathSelected["user|c:\\foo|#0"] = true

		drainUntilNotBusy := func(op string) {
			t.Helper()
			deadline := time.After(3 * time.Second)
			for m.ws.Busy {
				select {
				case cb := <-uiCh:
					cb()
				case <-deadline:
					t.Fatalf("timed out waiting for %s UI callbacks to finish", op)
				}
			}
			// 排空同批已入队的剩余 UI 回调（如 RecordChange）
			for {
				select {
				case cb := <-uiCh:
					cb()
				default:
					return
				}
			}
		}

		m.deleteSelectedPathItemsAsync([]envmgr.PathRemovalTarget{
			{Scope: envmgr.ScopeMachine, Raw: `C:\SysBad`, Occurrence: 0, Count: 1},
			{Scope: envmgr.ScopeUser, Raw: `C:\Foo`, Occurrence: 0, Count: 1},
		}, "batch remove")

		drainUntilNotBusy("deleteSelectedPathItemsAsync")
		if len(m.ws.PathSelected) != 0 {
			t.Fatalf("expected PathSelected cleared after partial mutation, got %+v", m.ws.PathSelected)
		}
		if len(m.ws.Snapshots) == 0 {
			t.Fatal("expected snapshot list refreshed after partial mutation")
		}
		if len(h.changes) == 0 {
			t.Fatal("expected changelog recorded when partial mutation set Changed=true")
		}
		if len(h.toasts) == 0 || h.toasts[len(h.toasts)-1].Kind != "error" {
			t.Fatalf("expected error toast on partial failure, got %+v", h.toasts)
		}

		// 同样验证批量删除环境变量的部分失败路径
		deleteEnvVarsBatchWithBackupFn = func(_ []envmgr.EnvVarChange, _ string) (envmgr.EnvMutationResult, error) {
			return envmgr.EnvMutationResult{
				Summary:    "batch delete vars (partial)",
				TargetPath: `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Environment`,
				BackupPath: snapPath1,
				Changed:    true,
				Detail:     "partial_machine_applied",
			}, os.ErrPermission
		}
		m.ws.VarSelected["user:FOO"] = true
		changesBefore := len(h.changes)
		m.deleteSelectedEnvVarsAsync([]envmgr.EnvVarChange{
			{Scope: envmgr.ScopeMachine, Name: "SYS_DEL", Delete: true},
			{Scope: envmgr.ScopeUser, Name: "FOO", Delete: true},
		})
		drainUntilNotBusy("deleteSelectedEnvVarsAsync")
		if len(m.ws.VarSelected) != 0 {
			t.Fatalf("expected VarSelected cleared after partial var deletion, got %+v", m.ws.VarSelected)
		}
		if len(h.changes) <= changesBefore {
			t.Fatal("expected changelog recorded for partial var deletion with Changed=true")
		}
	})
}

func TestEnvPathDuplicateSelectionAndConfirmationConflict(t *testing.T) {
	for _, single := range []bool{false, true} {
		t.Run(strconv.FormatBool(single), func(t *testing.T) {
			h := newStubEnvHost(true)
			m := New()
			if err := m.Init(h); err != nil {
				t.Fatal(err)
			}
			rep := m.reports[m.selectedEnvID]
			rep.WinEnv.UserPathRaw = `C:\A;C:\B;C:\A`
			rep.WinEnv.PathItems, _, _ = envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(string) bool { return true })
			m.reports[m.selectedEnvID] = rep
			var item envmgr.PathItem
			for _, it := range rep.WinEnv.PathItems {
				if it.Scope == envmgr.ScopeUser && it.Index == 0 {
					item = it
				}
			}
			m.SelectPathItems([]envmgr.PathItem{item}, false)
			if single {
				m.RequestDeletePathItem(item)
			} else {
				m.RequestDeleteSelectedPathItems()
			}
			if len(h.confirms) == 0 {
				t.Fatal("missing confirmation")
			}
			confirm := h.confirms[len(h.confirms)-1]
			rep.WinEnv.UserPathRaw = `C:\B;C:\A`
			rep.WinEnv.PathItems, _, _ = envmgr.BuildPathItems(rep.WinEnv.MachinePathRaw, rep.WinEnv.UserPathRaw, nil, func(string) bool { return true })
			m.reports[m.selectedEnvID] = rep
			m.pruneEnvSelection(rep.WinEnv)
			if len(m.SelectedPathItems(rep.WinEnv)) != 0 {
				t.Fatal("selection moved to remaining duplicate")
			}
			confirm.OnConfirm()
			if m.reports[m.selectedEnvID].WinEnv.UserPathRaw != `C:\B;C:\A` {
				t.Fatal("ambiguous confirmation removed remaining duplicate")
			}
			if len(h.toasts) == 0 || h.toasts[len(h.toasts)-1].Kind != "error" {
				t.Fatal("missing reconfirmation error")
			}
		})
	}
}

func TestEnvVarConfirmationConflictPreservesNewValue(t *testing.T) {
	for _, single := range []bool{false, true} {
		t.Run(strconv.FormatBool(single), func(t *testing.T) {
			h := newStubEnvHost(true)
			m := New()
			if err := m.Init(h); err != nil {
				t.Fatal(err)
			}
			rep := m.reports[m.selectedEnvID]
			v := envmgr.EnvVarEntry{Name: "CONFIRM_TEST", Scope: envmgr.ScopeUser, Value: "original", RegType: "REG_SZ"}
			rep.WinEnv.Vars = append(rep.WinEnv.Vars, v)
			m.reports[m.selectedEnvID] = rep
			if single {
				m.RequestDeleteEnvVar(v)
			} else {
				m.SelectEnvVars([]envmgr.EnvVarEntry{v})
				m.RequestDeleteSelectedEnvVars()
			}
			if len(h.confirms) == 0 {
				t.Fatal("missing confirmation")
			}
			confirm := h.confirms[len(h.confirms)-1]
			rep.WinEnv.Vars[len(rep.WinEnv.Vars)-1].Value = "external"
			m.reports[m.selectedEnvID] = rep
			confirm.OnConfirm()
			got := m.reports[m.selectedEnvID].WinEnv.Vars
			if got[len(got)-1].Name != "CONFIRM_TEST" || got[len(got)-1].Value != "external" {
				t.Fatal("confirmation conflict deleted external value")
			}
			if len(h.toasts) == 0 || h.toasts[len(h.toasts)-1].Kind != "error" {
				t.Fatal("missing conflict notification")
			}
		})
	}
}

func TestRetainedReactivityInteractions(t *testing.T) {
	h := newStubEnvHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 820)
	tt.Frame()

	// 1. Runtime cards: click Java (JDK) and verify reactive update in the retained tree
	if err := tt.Click("Java (JDK)"); err != nil {
		t.Fatalf("click Java runtime card: %v", err)
	}
	tt.Frame()
	if m.SelectedRuntimeID() != "java" {
		t.Fatalf("SelectedRuntimeID = %q, want java", m.SelectedRuntimeID())
	}
	if _, ok := tt.Find("JDK 17.0.16 · Oracle"); !ok {
		t.Fatal("expected JDK 17.0.16 row rendered after selecting Java runtime")
	}

	// 2. Store tab: click Store tab and category card
	if err := tt.Click(i18n.T("t_env_tab_store")); err != nil {
		t.Fatalf("click store tab: %v", err)
	}
	tt.Frame()
	if m.ActiveTab() != 6 {
		t.Fatalf("ActiveTab = %d, want 6", m.ActiveTab())
	}
	cats := envmgr.DevStoreCategories()
	if len(cats) > 0 {
		if err := tt.Click(i18n.T(cats[0].LabelKey)); err != nil {
			t.Fatalf("click store category %s: %v", cats[0].ID, err)
		}
		tt.Frame()
		if m.ws.StoreCategory != cats[0].ID {
			t.Fatalf("StoreCategory = %q, want %q", m.ws.StoreCategory, cats[0].ID)
		}
	}

	// 3. Env Vars & PATH tab: toggle PATH checkbox, open EnvVar modal, type, switch scope without losing input, save
	if err := tt.Click(i18n.T("t_env_tab_env_vars")); err != nil {
		t.Fatalf("click env vars tab: %v", err)
	}
	tt.Frame()
	if m.ActiveTab() != 4 {
		t.Fatalf("ActiveTab = %d, want 4", m.ActiveTab())
	}
	rep, _ := m.currentEnvReport()
	if len(rep.WinEnv.PathItems) > 0 {
		firstPathRaw := rep.WinEnv.PathItems[0].Raw
		if err := tt.Click(firstPathRaw); err != nil {
			t.Fatalf("click PATH item checkbox %q: %v", firstPathRaw, err)
		}
		tt.Frame()
		if got := len(m.SelectedPathItems(rep.WinEnv)); got != 1 {
			t.Fatalf("selected PATH items after checkbox click = %d, want 1", got)
		}
	}
	if err := tt.Click(i18n.T("t_env_vars_btn_add_var")); err != nil {
		t.Fatalf("click add env var button: %v", err)
	}
	tt.Frame()
	if !m.ws.VarModal.Open {
		t.Fatal("expected env var modal to open after clicking add button")
	}
	nameLblRect, ok := tt.Find(i18n.T("t_env_modal_name"))
	if !ok {
		t.Fatal("expected modal name field label")
	}
	tt.ClickAt(ui.Point{X: nameLblRect.X + 40, Y: nameLblRect.Y + nameLblRect.H + 18})
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("expected name text input active after clicking input box")
	}
	tt.Type("MYGO_TEST_VAR")
	valLblRect, ok := tt.Find(i18n.T("t_env_modal_value"))
	if !ok {
		t.Fatal("expected modal value field label")
	}
	tt.ClickAt(ui.Point{X: valLblRect.X + 40, Y: valLblRect.Y + valLblRect.H + 18})
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("expected value text input active after clicking input box")
	}
	tt.Type("hello-1.0")
	// Resize window while modal is open to verify reactive coreModalWidth
	tt.Resize(960, 760)
	tt.Frame()
	// Switch RegType inside modal and verify typed inputs remain intact
	if err := tt.Click("REG_EXPAND_SZ"); err != nil {
		t.Fatalf("click REG_EXPAND_SZ chip: %v", err)
	}
	tt.Frame()
	if m.ws.VarModal.Name != "MYGO_TEST_VAR" || m.ws.VarModal.Value != "hello-1.0" {
		t.Fatalf("modal inputs lost after chip click: name=%q val=%q", m.ws.VarModal.Name, m.ws.VarModal.Value)
	}
	if err := tt.Click(i18n.T("t_env_modal_btn_save")); err != nil {
		t.Fatalf("click modal save: %v", err)
	}
	tt.Frame()
	if m.ws.VarModal.Open {
		t.Fatal("expected env var modal closed after save")
	}
	rep, _ = m.currentEnvReport()
	foundSaved := false
	for _, v := range rep.WinEnv.Vars {
		if v.Name == "MYGO_TEST_VAR" && v.Value == "hello-1.0" && v.RegType == "REG_EXPAND_SZ" {
			foundSaved = true
		}
	}
	if !foundSaved {
		t.Fatal("expected MYGO_TEST_VAR saved from modal interaction")
	}

	// 4. Snapshots sub-tab: switch to Snapshots and trigger restore confirmation
	snapSubLbl := i18n.Tf("t_env_vars_sub_snapshots", i18n.Args{"count": len(m.ws.Snapshots)})
	if err := tt.Click(snapSubLbl); err != nil {
		t.Fatalf("click snapshots sub-tab: %v", err)
	}
	tt.Frame()
	if m.ws.VarSubTab != 3 {
		t.Fatalf("VarSubTab = %d, want 3", m.ws.VarSubTab)
	}
	confirmsBefore := len(h.confirms)
	if err := tt.Click(i18n.T("t_env_snapshots_btn_restore")); err != nil {
		t.Fatalf("click snapshot restore: %v", err)
	}
	tt.Frame()
	if len(h.confirms) != confirmsBefore+1 {
		t.Fatalf("expected snapshot restore confirm modal, confirms=%d", len(h.confirms))
	}

	// 5. Project Pins tab: verify typing into map-backed PinVerDrafts updates map reactively
	tt.Resize(1280, 1400)
	tt.Frame()
	if err := tt.Click(i18n.T("t_env_tab_cache_project")); err != nil {
		t.Fatalf("click cache/project tab: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("t_env_proj_sub_tab")); err != nil {
		t.Fatalf("click project pins sub-tab: %v", err)
	}
	tt.Frame()
	if m.ws.CacheProjectSubTab != 1 {
		t.Fatalf("CacheProjectSubTab = %d, want 1", m.ws.CacheProjectSubTab)
	}
	dotnetLbl, ok := tt.Find(".NET SDK")
	if !ok {
		t.Fatal("expected .NET SDK pin draft label")
	}
	tt.ClickAt(ui.Point{X: dotnetLbl.X + 140, Y: dotnetLbl.Y + dotnetLbl.H/2})
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("expected .NET SDK pin draft input active")
	}
	tt.Type("9.0.304")
	if m.ws.PinVerDrafts["dotnet"] != "9.0.304" {
		t.Fatalf("PinVerDrafts[dotnet] = %q, want 9.0.304", m.ws.PinVerDrafts["dotnet"])
	}

	// 6. Mirrors & Proxy tab: verify typing into proxy draft updates live script rows without losing focus
	if err := tt.Click(i18n.T("t_env_tab_mirror_path")); err != nil {
		t.Fatalf("click mirror/path tab: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("t_env_proxy_input_a11y")); err != nil {
		t.Fatalf("click proxy draft input: %v", err)
	}
	prevProxy := m.proxyDraft
	tt.Type("/test")
	if m.proxyDraft != prevProxy+"/test" {
		t.Fatalf("proxyDraft = %q, want %q", m.proxyDraft, prevProxy+"/test")
	}
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("expected proxy draft input to keep focus while live proxy scripts update")
	}

	// 7. Verify zero MyGo 1.0 reactive warnings across entire interactive session
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("unexpected owned signal writes: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("unexpected static effects: %v", got)
	}
}
