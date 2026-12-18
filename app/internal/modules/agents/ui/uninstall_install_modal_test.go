package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestUninstallModalMultiInstallConflictLocksSameAgentCleanup(t *testing.T) {
	// Finding #5 + 多副本冲突：存在 2 份安装副本时严禁预选，且必须硬锁所有共享配置清理项防止误删剩余副本
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	codexSpec, _ := registry.FindSpec("codex")
	winEnv := h.Environments()[0]
	ag := registry.DiscoveredAgent{
		Key:               "windows::codex",
		Spec:              codexSpec,
		Env:               winEnv,
		Installed:         true,
		HasCLI:            true,
		PrimaryConfigPath: `C:\Users\demo\.codex\config.toml`,
	}
	m.agents = []registry.DiscoveredAgent{ag}
	m.SetDiscoverFunc(func(_ []envscan.Environment, _ []appcfg.CustomConfigEntry, _ map[string]string) []registry.DiscoveredAgent {
		return nil
	})

	codexDir := `C:\Users\demo\.codex`
	m.inspectUninstallFn = func(_ context.Context, target registry.DiscoveredAgent, _ []registry.DiscoveredAgent) registry.AgentUninstallInspection {
		return registry.AgentUninstallInspection{
			AgentKey:            target.Key,
			AgentID:             target.Spec.ID,
			AgentName:           target.Spec.Name,
			Env:                 target.Env,
			HasMultipleInstalls: true,
			Installations: []registry.AgentInstallLocation{
				{
					ID:          "loc-npm",
					Kind:        "cli",
					Channel:     "npm",
					SourceLabel: "npm (@openai/codex)",
					Path:        `C:\Users\demo\AppData\Roaming\npm\codex.cmd`,
					Version:     "0.175.0",
					IsDefault:   true,
					Plan: &registry.AgentUninstallPlan{
						AgentID:          target.Spec.ID,
						EnvID:            target.Env.ID,
						EnvKind:          target.Env.Kind,
						Kind:             "cli",
						Channel:          "npm",
						Path:             `C:\Users\demo\AppData\Roaming\npm\codex.cmd`,
						Command:          "npm uninstall -g @openai/codex",
						Steps:            []registry.UninstallCommandStep{{Executable: `C:\Program Files\nodejs\npm.cmd`, Args: []string{"uninstall", "-g", "@openai/codex"}}},
						CanRunSilent:     true,
						CanRunInTerminal: true,
					},
				},
				{
					ID:             "loc-native",
					Kind:           "cli",
					Channel:        "native",
					SourceLabel:    "Native Binary",
					Path:           `C:\Users\demo\.codex\packages\standalone\releases\0.174.0\bin\codex.exe`,
					ShadowedByPath: `C:\Users\demo\AppData\Roaming\npm\codex.cmd`,
					Plan: &registry.AgentUninstallPlan{
						AgentID:            target.Spec.ID,
						EnvID:              target.Env.ID,
						EnvKind:            target.Env.Kind,
						Kind:               "cli",
						Channel:            "native",
						Path:               `C:\Users\demo\.codex\packages\standalone\releases\0.174.0\bin\codex.exe`,
						Command:            "Remove native binary",
						Native:             true,
						NativeRemovalPaths: []string{`C:\Users\demo\.codex\packages\standalone\releases\0.174.0\bin\codex.exe`},
						CanRunSilent:       true,
					},
				},
			},
			ManualCommands: registry.BuildManualUninstallCommands(target.Spec, false),
			CleanupTargets: []registry.CleanupTarget{
				{
					ID:        "cln-codex-dir",
					Label:     "~/.codex",
					Path:      codexDir,
					Kind:      "config_dir",
					SizeBytes: 4096,
					Exists:    true,
				},
			},
		}
	}

	var executedCleanups []string
	m.executeUninstallFn = func(_ context.Context, _ registry.DiscoveredAgent, _ registry.AgentUninstallPlan, opts registry.UninstallExecOptions) registry.AgentUninstallResult {
		executedCleanups = append([]string(nil), opts.CleanupPaths...)
		return registry.AgentUninstallResult{Success: true, VerifiedRemoved: true}
	}

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 860)
	tt.Frame()

	moreAria := ag.Spec.Name + " · " + i18n.T("t_agents_table_col_actions") + ": " + i18n.T("t_agents_table_more_actions")
	if err := tt.Click(moreAria); err != nil {
		t.Fatalf("click card more menu failed: %v", err)
	}
	tt.Frame()
	items := agentsTestMenuItems(tt)
	if !slices.Contains(items, i18n.T("t_agents_uninst_menu_item")) || !slices.Contains(items, i18n.T("t_agents_inst_menu_reinstall")) {
		t.Fatalf("expected card more menu to contain uninstall & reinstall items, got %v", items)
	}
	if err := agentsTestChooseMenuItem(tt, i18n.T("t_agents_uninst_menu_item")); err != nil {
		t.Fatalf("choose uninstall menu item failed: %v", err)
	}
	tt.Frame()

	if !m.uninstallModal.Open || m.uninstallModal.SelectedLocID != "" {
		t.Fatalf("multi-install must NOT pre-select any installation, open=%v sel=%q", m.uninstallModal.Open, m.uninstallModal.SelectedLocID)
	}
	if err := tt.Click(`npm (@openai/codex) C:\Users\demo\AppData\Roaming\npm\codex.cmd`); err != nil {
		t.Fatalf("select npm location failed: %v", err)
	}
	tt.Frame()

	// 即使 CleanupTarget 自身未标记 SharedWithSibling，存在同 Agent 剩余副本时也必须硬锁不可勾选
	if err := tt.Click(i18n.T("t_agents_uninst_cleanup_toggle")); err != nil {
		t.Fatalf("expand cleanup section failed: %v", err)
	}
	tt.Frame()
	_ = tt.Click("~/.codex")
	tt.Frame()
	if m.selectedCleanupCount() != 0 {
		t.Fatalf("multi-install same-agent remaining copy MUST lock all cleanup targets")
	}

	if err := tt.Click(i18n.T("t_agents_uninst_btn_confirm")); err != nil {
		t.Fatalf("click confirm uninstall failed: %v", err)
	}
	tt.Frame()
	if len(executedCleanups) != 0 {
		t.Fatalf("expected 0 cleanup paths when remaining copy exists, got %v", executedCleanups)
	}

	// 运行中阻止 Escape 与退出，空闲后正常关闭
	m.uninstallModal.Running = true
	if blk := m.BeforeQuit(false); blk == nil || !blk.WaitOnly {
		t.Fatalf("expected WaitOnly QuitBlocker while uninstall is running, got %+v", blk)
	}
	if !h.Overlays().HandleEscape() || !m.uninstallModal.Open {
		t.Fatalf("Escape must be blocked while uninstall is running")
	}
	m.uninstallModal.Running = false
	if !h.Overlays().HandleEscape() || m.uninstallModal.Open {
		t.Fatalf("expected Escape to close idle uninstall modal")
	}
	tt.Frame()

	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads, got %v", u)
	}
}

func TestSingleInstallSiblingCleanupAndTerminalGuardsAndReverify(t *testing.T) {
	// Findings #9, #10, #11: 单副本下兄弟锁保护、勾选清理禁止静默终端跳过、终端卸载执行前重算防漂移、PowerShell 安全格式化
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	codexSpec, _ := registry.FindSpec("codex")
	winEnv := h.Environments()[0]
	ag := registry.DiscoveredAgent{
		Key:               "windows::codex",
		Spec:              codexSpec,
		Env:               winEnv,
		Installed:         true,
		HasCLI:            true,
		PrimaryConfigPath: `C:\Users\demo\.codex\config.toml`,
	}
	m.agents = []registry.DiscoveredAgent{ag}
	m.SetDiscoverFunc(func(_ []envscan.Environment, _ []appcfg.CustomConfigEntry, _ map[string]string) []registry.DiscoveredAgent {
		return nil
	})

	lockedPath := `C:\Users\demo\.codex`
	unlockedPath := `C:\Users\demo\.codex-extra-cache`
	planV1 := registry.AgentUninstallPlan{
		AgentID:          "codex",
		EnvID:            winEnv.ID,
		EnvKind:          winEnv.Kind,
		Kind:             "cli",
		Channel:          "npm",
		Path:             `C:\Users\demo\AppData\Roaming\npm\codex.cmd`,
		Command:          `& 'C:\Program Files\nodejs\npm.cmd' uninstall -g @openai/codex`,
		Steps:            []registry.UninstallCommandStep{{Executable: `C:\Program Files\nodejs\npm.cmd`, Args: []string{"uninstall", "-g", "--prefix", `C:\Users\demo\AppData\Roaming\npm`, "@openai/codex"}}},
		CanRunSilent:     true,
		CanRunInTerminal: true,
	}

	drifted := false
	m.inspectUninstallFn = func(_ context.Context, target registry.DiscoveredAgent, _ []registry.DiscoveredAgent) registry.AgentUninstallInspection {
		p := planV1
		if drifted {
			p.Command = "npm uninstall -g different-package"
			p.Steps = []registry.UninstallCommandStep{{Executable: `C:\Program Files\nodejs\npm.cmd`, Args: []string{"uninstall", "-g", "different-package"}}}
		}
		return registry.AgentUninstallInspection{
			AgentKey:  target.Key,
			AgentID:   target.Spec.ID,
			AgentName: target.Spec.Name,
			Env:       target.Env,
			Installations: []registry.AgentInstallLocation{
				{
					ID:          "loc-npm",
					Kind:        "cli",
					Channel:     "npm",
					SourceLabel: "npm (@openai/codex)",
					Path:        p.Path,
					IsDefault:   true,
					Plan:        &p,
				},
			},
			CleanupTargets: []registry.CleanupTarget{
				{ID: "cln-locked", Label: "~/.codex", Path: lockedPath, Kind: "config_dir", Exists: true, SharedWithSibling: true, LockedBySiblingName: "Codex Desktop"},
				{ID: "cln-unlocked", Label: "~/.codex-extra-cache", Path: unlockedPath, Kind: "config_dir", Exists: true},
			},
		}
	}

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 860)
	tt.Frame()

	m.OpenAgentUninstallModal(ag)
	tt.Frame()
	if m.uninstallModal.SelectedLocID != "loc-npm" {
		t.Fatalf("expected single installation auto-selected")
	}

	// 展开清理：兄弟锁项不可勾，未锁项可勾；一旦勾选清理项，终端卸载必须被拦下（绝不静默丢弃清理项）
	if err := tt.Click(i18n.T("t_agents_uninst_cleanup_toggle")); err != nil {
		t.Fatalf("expand cleanup failed: %v", err)
	}
	tt.Frame()
	_ = tt.Click("~/.codex")
	tt.Frame()
	if m.uninstallModal.SelectedCleanups[lockedPath] {
		t.Fatalf("sibling-locked path must NEVER be toggleable")
	}
	if err := tt.Click("~/.codex-extra-cache"); err != nil {
		t.Fatalf("toggle unlocked cleanup failed: %v", err)
	}
	tt.Frame()
	if m.selectedCleanupCount() != 1 {
		t.Fatalf("expected 1 cleanup selected")
	}

	// Finding #11 & #6: 勾选清理项时，自动计划终端卸载与手动命令终端卸载均必须拒绝静默丢弃清理项
	m.executeUninstallInTerminal(ag, planV1, false)
	if len(h.term.reqs) != 0 || !m.uninstallModal.Open {
		t.Fatalf("terminal uninstall must refuse to silently drop selected cleanup targets; reqs=%d open=%v", len(h.term.reqs), m.uninstallModal.Open)
	}
	m.executeManualUninstallInTerminal(ag, registry.ManualUninstallItem{
		Channel: "npm",
		Label:   "npm",
		Command: "npm uninstall -g @openai/codex",
	})
	if len(h.term.reqs) != 0 {
		t.Fatalf("manual terminal uninstall must ALSO refuse when cleanup targets are selected; reqs=%d", len(h.term.reqs))
	}

	// 取消勾选清理项后测试 Finding #9: 预览后计划发生漂移时，终端卸载必须重新核验并拒绝执行旧计划
	if err := tt.Click("~/.codex-extra-cache"); err != nil {
		t.Fatalf("uncheck cleanup failed: %v", err)
	}
	tt.Frame()
	drifted = true
	if err := tt.Click(i18n.T("t_agents_uninst_btn_term")); err != nil {
		t.Fatalf("click terminal uninstall failed: %v", err)
	}
	tt.Frame()
	if len(h.term.reqs) != 0 || !m.uninstallModal.Open {
		t.Fatalf("terminal uninstall must reject drifted plan after re-verification; reqs=%d open=%v", len(h.term.reqs), m.uninstallModal.Open)
	}

	// 计划一致时：重新核验通过，并向 PowerShell 发送带 & '...' 调用运算符的安全命令（Finding #10）
	drifted = false
	m.OpenAgentUninstallModal(ag)
	tt.Frame()
	if err := tt.Click(i18n.T("t_agents_uninst_btn_term")); err != nil {
		t.Fatalf("click terminal uninstall with verified plan failed: %v", err)
	}
	tt.Frame()
	if len(h.term.reqs) != 1 {
		t.Fatalf("expected 1 terminal launch after successful re-verification, got %d", len(h.term.reqs))
	}
	launchedCmd := h.term.reqs[0].Command
	if !strings.HasPrefix(launchedCmd, "& 'C:\\Program Files\\nodejs\\npm.cmd'") {
		t.Fatalf("expected PowerShell call-operator formatted command, got %q", launchedCmd)
	}
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads, got %v", u)
	}
}

func TestPendingLifecycleTrackingReinstallAndConfigPreservingUninstall(t *testing.T) {
	// Finding #12:
	// 1) 重装已有 Agent 时，首次 pollPendingLifecycleAsync 不得在刷新前被旧 Installed=true 直接清除，必须真实刷新；
	// 2) 卸载保留配置时（刷新后发现逻辑仍判定 Installed=true），只要目标程序文件真实消失，必须立刻结束轮询而不是空转 10 分钟。
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "claude.exe")
	if err := os.WriteFile(fakeBin, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}

	claudeSpec, _ := registry.FindSpec("claude")
	winEnv := h.Environments()[0]
	ag := registry.DiscoveredAgent{
		Key:       "windows::claude",
		Spec:      claudeSpec,
		Env:       winEnv,
		Installed: true,
		HasCLI:    true,
		CLIPath:   fakeBin,
	}
	m.agents = []registry.DiscoveredAgent{ag}

	discoverCalls := 0
	m.SetDiscoverFunc(func(_ []envscan.Environment, _ []appcfg.CustomConfigEntry, _ map[string]string) []registry.DiscoveredAgent {
		discoverCalls++
		// 模拟保留配置导致 Installed 仍为 true
		return []registry.DiscoveredAgent{ag}
	})

	// 1. 重装已有 Agent：首次轮询必须触发刷新，不得提前清零
	m.markPendingInstall(winEnv.ID, "claude")
	m.pollPendingLifecycleAsync()
	if discoverCalls != 1 {
		t.Fatalf("expected reinstall poll to run discovery refresh, got %d calls", discoverCalls)
	}
	if m.pendingLifecycleCount.Load() != 1 {
		t.Fatalf("reinstall of already-installed agent must not clear before completion, got %d", m.pendingLifecycleCount.Load())
	}

	// 2. 终端卸载（保留配置）：目标程序尚未删时继续保留跟踪；目标程序删掉后，即便 Installed 仍为 true，刷新后立刻收敛为 0
	m.pendingAgentLifecycle = map[string]pendingLifecycleEntry{}
	m.pendingLifecycleCount.Store(0)
	plan := registry.AgentUninstallPlan{
		AgentID: "claude",
		EnvID:   winEnv.ID,
		EnvKind: winEnv.Kind,
		Kind:    "cli",
		Channel: "native",
		Path:    fakeBin,
	}
	m.markPendingUninstall(ag, &plan)
	m.pollPendingLifecycleAsync()
	if m.pendingLifecycleCount.Load() != 1 {
		t.Fatalf("expected pending uninstall kept while binary still exists")
	}

	_ = os.Remove(fakeBin)
	m.pollPendingLifecycleAsync()
	if m.pendingLifecycleCount.Load() != 0 {
		t.Fatalf("expected pending uninstall cleared immediately once target binary is removed (even though config keeps Installed=true), got %d", m.pendingLifecycleCount.Load())
	}

	// 3. Finding #5: 仅保留配置（Installed=true 但 HasCLI=false && HasDesktopApp=false）时发起安装/重装：
	// 程序尚未装好前（HasCLI 仍为 false）绝不能被旧 Installed=true 提前结束跟踪；真实装好后（HasCLI=true）再收敛清零。
	configOnlyAg := ag
	configOnlyAg.Installed = true
	configOnlyAg.HasCLI = false
	configOnlyAg.HasDesktopApp = false
	configOnlyAg.CLIPath = ""
	m.agents = []registry.DiscoveredAgent{configOnlyAg}

	cliInstalled := false
	m.SetDiscoverFunc(func(_ []envscan.Environment, _ []appcfg.CustomConfigEntry, _ map[string]string) []registry.DiscoveredAgent {
		cur := configOnlyAg
		if cliInstalled {
			cur.HasCLI = true
			cur.CLIPath = fakeBin
		}
		return []registry.DiscoveredAgent{cur}
	})

	m.markPendingInstall(winEnv.ID, "claude")
	m.pollPendingLifecycleAsync()
	if m.pendingLifecycleCount.Load() != 1 {
		t.Fatalf("config-only agent reinstall must NOT end early while HasCLI/HasDesktopApp are still false, got %d", m.pendingLifecycleCount.Load())
	}

	cliInstalled = true
	m.pollPendingLifecycleAsync()
	if m.pendingLifecycleCount.Load() != 0 {
		t.Fatalf("expected config-only agent reinstall tracking to finish once HasCLI becomes true, got %d", m.pendingLifecycleCount.Load())
	}
}

func TestCustomConfigRemovePreservesFileAndInstallModalWorks(t *testing.T) {
	h := newStubAgentsHost(false)
	tmp := t.TempDir()
	customFile := filepath.Join(tmp, "my_agent.json")
	if err := os.WriteFile(customFile, []byte(`{"api":"ok"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h.UpdateConfig(func(cfg *appcfg.Config) {
		cfg.CustomConfigs = []appcfg.CustomConfigEntry{
			{ID: "my_custom_1", Name: "My Custom Agent", Path: customFile, Format: "json"},
		}
	})

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	winEnv := h.Environments()[0]
	customAg := registry.DiscoveredAgent{
		Key: "windows::custom:my_custom_1",
		Spec: registry.AgentSpec{
			ID:   "custom:my_custom_1",
			Name: "My Custom Agent",
		},
		Env:               winEnv,
		Installed:         true,
		PrimaryConfigPath: customFile,
	}
	m.agents = []registry.DiscoveredAgent{customAg}
	m.SetDiscoverFunc(func(_ []envscan.Environment, _ []appcfg.CustomConfigEntry, _ map[string]string) []registry.DiscoveredAgent {
		return nil
	})

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 860)
	tt.Frame()

	m.OpenAgentUninstallModal(customAg)
	tt.Frame()
	if !m.uninstallModal.Open || m.uninstallModal.SelectedLocID == "" {
		t.Fatalf("expected custom entry auto-selected in uninstall modal")
	}
	if err := tt.Click(i18n.T("t_agents_uninst_btn_remove_custom")); err != nil {
		t.Fatalf("click remove custom entry button failed: %v", err)
	}
	tt.Frame()

	if len(h.Config().CustomConfigs) != 0 {
		t.Fatalf("expected CustomConfigs emptied, got %+v", h.Config().CustomConfigs)
	}
	if _, err := os.Stat(customFile); err != nil {
		t.Fatalf("custom config file on disk must NEVER be deleted: %v", err)
	}

	claudeSpec, _ := registry.FindSpec("claude")
	m.OpenAgentInstallModal(claudeSpec, "windows")
	tt.Frame()
	if !m.installModal.Open {
		t.Fatalf("expected install modal open")
	}
	if err := tt.Click(i18n.T("t_agents_inst_btn_run_emb")); err != nil {
		t.Fatalf("click install in terminal button failed: %v", err)
	}
	tt.Frame()
	if m.installModal.Open {
		t.Fatalf("expected install modal closed after launching terminal")
	}
	if len(h.term.reqs) != 1 || !strings.Contains(h.term.reqs[0].Title, "Install") {
		t.Fatalf("expected terminal launch request for install, got %+v", h.term.reqs)
	}
	if m.pendingLifecycleCount.Load() != 1 {
		t.Fatalf("expected pendingLifecycleCount=1 after install launch, got %d", m.pendingLifecycleCount.Load())
	}

	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads, got %v", u)
	}
}

func TestUpdateModalAndSupportedViewLifecycleTriggers(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	var claudeAg registry.DiscoveredAgent
	for _, ag := range m.agents {
		if ag.Spec.ID == "claude" && ag.Installed {
			claudeAg = ag
			break
		}
	}
	if claudeAg.Key == "" {
		t.Fatalf("expected demo claude agent")
	}

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 860)
	tt.Frame()

	m.OpenAgentUpdateModal(claudeAg)
	tt.Frame()
	if err := tt.Click(i18n.T("t_agents_uninst_btn_short")); err != nil {
		t.Fatalf("click uninstall trigger in update modal failed: %v", err)
	}
	tt.Frame()
	if m.agentUpdateModal.Open || !m.uninstallModal.Open {
		t.Fatalf("expected update modal closed and uninstall modal open (upd=%v uninst=%v)", m.agentUpdateModal.Open, m.uninstallModal.Open)
	}
	m.closeUninstallModal()
	tt.Frame()

	m.OpenAgentUpdateModal(claudeAg)
	tt.Frame()
	if err := tt.Click(i18n.T("t_agents_inst_btn_reinstall")); err != nil {
		t.Fatalf("click reinstall trigger in update modal failed: %v", err)
	}
	tt.Frame()
	if m.agentUpdateModal.Open || !m.installModal.Open {
		t.Fatalf("expected update modal closed and install modal open (upd=%v inst=%v)", m.agentUpdateModal.Open, m.installModal.Open)
	}
	m.closeInstallModal()
	tt.Frame()

	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in agents view, got %v", u)
	}

	ttSup := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.renderSupportedAgentsModule(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 860)
	ttSup.Frame()

	instBtnName := ""
	instSuffix := " · " + i18n.T("t_agents_inst_btn_install")
	reinstSuffix := " · " + i18n.T("t_agents_inst_btn_reinstall")
	for _, a := range ttSup.AccessAll() {
		if !a.Offscreen && a.Role == ui.RoleButton && (strings.HasSuffix(a.Name, instSuffix) || strings.HasSuffix(a.Name, reinstSuffix)) {
			instBtnName = a.Name
			break
		}
	}
	if instBtnName == "" {
		t.Fatalf("expected install/reinstall button on Supported Agents cards")
	}
	if err := ttSup.Click(instBtnName); err != nil {
		t.Fatalf("click install/reinstall button %q on Supported Agents failed: %v", instBtnName, err)
	}
	ttSup.Frame()
	if !m.installModal.Open {
		t.Fatalf("expected clicking %q on Supported Agents to open install modal", instBtnName)
	}
	m.closeInstallModal()
	ttSup.Frame()

	if u := ttSup.Untracked(); len(u) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in supported view, got %v", u)
	}
}

func TestCodexUpdateBlockedWhileSelectedInstallationIsRunning(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	codexSpec, _ := registry.FindSpec("codex")
	ag := registry.DiscoveredAgent{
		Key: "windows:codex", Spec: codexSpec,
		Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
		Installed: true, HasCLI: true, CLIPath: `C:\Users\demo\AppData\Roaming\npm\codex.cmd`,
	}
	m.agentUpdateModal.Open = true
	m.agentUpdatePreflightFn = func(registry.DiscoveredAgent, registry.UpdateOption) (registry.AgentUpdatePreflight, error) {
		return registry.AgentUpdatePreflight{RunningProcessCount: 2}, nil
	}
	m.executeAgentUpdate(ag, registry.UpdateOption{Channel: "npm", Command: "npm install -g @openai/codex@latest"}, false)
	if len(h.term.reqs) != 0 {
		t.Fatalf("blocked update launched a terminal: %+v", h.term.reqs)
	}
	if !m.agentUpdateModal.Open {
		t.Fatal("blocked update must keep the update modal open")
	}
	if len(h.toasts) != 1 || h.toasts[0].Kind != "warning" {
		t.Fatalf("expected one warning toast, got %+v", h.toasts)
	}
}

func TestExtensionProfileTerminalUsesSelectedRegistration(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.RegisterOverlays(h.Overlays())
	spec, _ := registry.FindSpec("continue")
	env := h.Environments()[0]
	ag := registry.DiscoveredAgent{Key: "windows:continue", Spec: spec, Env: env, Installed: true}
	m.agents = []registry.DiscoveredAgent{ag}
	physicalDir := `C:\Users\demo\.vscode\extensions\continue.continue-1.0.0`
	base := registry.AgentUninstallPlan{
		AgentID: spec.ID, EnvID: env.ID, EnvKind: env.Kind,
		Kind: "extension", Channel: "vscode_ext", Path: physicalDir,
		ExtensionID: "Continue.continue", ExtensionDir: physicalDir,
		ExtensionProfileID: "default", ExtensionProfileName: "Default",
		ExtensionManifest: `C:\Users\demo\.vscode\extensions\extensions.json`,
		Steps:             []registry.UninstallCommandStep{{Executable: "code.cmd", Args: []string{"--uninstall-extension", "Continue.continue"}}},
		CanRunSilent:      true, CanRunInTerminal: true,
	}
	named := base
	named.ExtensionProfileID = "profile:work"
	named.ExtensionProfileName = "Work & Research"
	named.ExtensionManifest = `C:\Users\demo\AppData\Roaming\Code\User\profiles\work\extensions.json`
	named.Steps = []registry.UninstallCommandStep{{Executable: "code.cmd", Args: []string{"--uninstall-extension", "Continue.continue", "--profile", "Work & Research"}}}
	m.inspectUninstallFn = func(context.Context, registry.DiscoveredAgent, []registry.DiscoveredAgent) registry.AgentUninstallInspection {
		return registry.AgentUninstallInspection{
			AgentID: spec.ID, AgentName: spec.Name, Env: env, HasMultipleInstalls: true,
			Installations: []registry.AgentInstallLocation{
				{ID: "default", Path: physicalDir, SourceLabel: "VS Code · Default", Plan: &base},
				{ID: "work", Path: physicalDir, SourceLabel: "VS Code · Work & Research", Plan: &named},
			},
		}
	}
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() { m.Render(p); h.Overlays().RenderAll(p) }, 1280, 860)
	t.Cleanup(tt.Close)
	tt.Frame()
	m.OpenAgentUninstallModal(ag)
	tt.Frame()
	if m.uninstallModal.SelectedLocID != "" {
		t.Fatal("multiple profiles must require an explicit selection")
	}
	if err := tt.Click("VS Code · Work & Research " + physicalDir); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("t_agents_uninst_btn_term")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(h.term.reqs) != 1 || !strings.Contains(h.term.reqs[0].Command, "'--profile' 'Work & Research'") {
		t.Fatalf("terminal launch did not retain the selected profile: %+v", h.term.reqs)
	}
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("unexpected untracked reads: %v", reads)
	}
}

func TestExtensionProfileLocationsAreVirtualized(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.RegisterOverlays(h.Overlays())
	spec, _ := registry.FindSpec("continue")
	ag := registry.DiscoveredAgent{Spec: spec, Env: h.Environments()[0], Installed: true}
	locations := make([]registry.AgentInstallLocation, 100)
	for i := range locations {
		id := strconv.Itoa(i)
		locations[i] = registry.AgentInstallLocation{ID: id, SourceLabel: "Test Profile " + id, Path: "test extension path"}
	}
	m.inspectUninstallFn = func(context.Context, registry.DiscoveredAgent, []registry.DiscoveredAgent) registry.AgentUninstallInspection {
		return registry.AgentUninstallInspection{AgentID: spec.ID, Env: ag.Env, Installations: locations, HasMultipleInstalls: true}
	}
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() { m.Render(p); h.Overlays().RenderAll(p) }, 1280, 860)
	t.Cleanup(tt.Close)
	tt.Frame()
	m.OpenAgentUninstallModal(ag)
	for range 3 {
		tt.Frame()
	}
	mounted := 0
	for _, node := range tt.AccessAll() {
		if node.Role == ui.RoleButton && strings.HasPrefix(node.Name, "Test Profile ") {
			mounted++
		}
	}
	if mounted == 0 || mounted >= 60 {
		t.Fatalf("100 profile entries mounted %d cards; expected viewport virtualization", mounted)
	}
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("unexpected untracked reads: %v", reads)
	}
}
