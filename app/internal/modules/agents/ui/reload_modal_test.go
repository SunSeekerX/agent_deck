package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func sampleCodexMixedReloadPlan(changedAt time.Time) registry.ClientReloadPlan {
	before := changedAt.Add(-10 * time.Minute)
	return registry.ClientReloadPlan{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11"},
		ChangeKind: registry.ChangeKindConfig,
		ChangedAt:  changedAt,
		Clients: []registry.AffectedRunningClient{
			{
				ID:            "codex_desktop",
				AgentID:       "codex",
				Kind:          registry.ClientKindDesktopApp,
				DisplayName:   "ChatGPT / Codex Desktop",
				ProcessName:   "ChatGPT.exe",
				PIDs:          []int{1001, 1002},
				StartedAt:     before,
				Stale:         true,
				Required:      true,
				ActionMode:    registry.ActionRestartApp,
				CanRestartApp: true,
				CanKillOnly:   true,
				ReasonKey:     "t_client_reload_reason_codex_desktop_config",
				GuideHintKey:  "t_client_reload_guide_electron_quit",
			},
			{
				ID:           "codex_daemon",
				AgentID:      "codex",
				Kind:         registry.ClientKindDaemon,
				DisplayName:  "Codex Managed Daemon",
				ProcessName:  "codex.exe",
				PIDs:         []int{2001},
				StartedAt:    before,
				Stale:        true,
				Required:     true,
				ActionMode:   registry.ActionRestartDaemon,
				CanKillOnly:  true,
				CLICommand:   "codex app-server daemon restart",
				ReasonKey:    "t_client_reload_reason_codex_daemon",
				GuideHintKey: "t_client_reload_guide_codex_daemon",
			},
			{
				ID:            "codex_ext_host_vscode",
				AgentID:       "codex",
				Kind:          registry.ClientKindIDEHost,
				DisplayName:   "VS Code (Codex Extension)",
				ProcessName:   "Code.exe",
				HostIDEName:   "VS Code",
				PIDs:          []int{3001},
				StartedAt:     before,
				Stale:         true,
				Required:      true,
				ActionMode:    registry.ActionReloadIDEGuide,
				CanRestartApp: true,
				ReasonKey:     "t_client_reload_reason_codex_ext_host",
				ReasonArgs:    i18n.Args{"ide": "VS Code"},
				GuideHintKey:  "t_client_reload_guide_vscode_reload",
				GuideHintArgs: i18n.Args{"ide": "VS Code"},
			},
			{
				ID:          "codex_cli",
				AgentID:     "codex",
				Kind:        registry.ClientKindCLISession,
				DisplayName: "Codex CLI",
				ProcessName: "codex.exe",
				PIDs:        []int{4001},
				StartedAt:   before,
				Stale:       true,
				Required:    false,
				ActionMode:  registry.ActionNewCLISession,
				CLICommand:  "codex",
				ReasonKey:   "t_client_reload_reason_cli_session",
				ReasonArgs:  i18n.Args{"count": 1, "name": "Codex CLI"},
			},
		},
	}
}

func TestClientReloadPortRegistrationAndModalLifecycle(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	port, ok := host.UseService[registry.ClientReloadPort](h)
	if !ok || port == nil {
		t.Fatalf("expected agents module to register registry.ClientReloadPort")
	}

	now := time.Now()
	// 1. 仅含 CLI 会话（非阻塞）时不应自动弹出弹窗
	cliOnly := registry.ClientReloadPlan{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		ChangeKind: registry.ChangeKindConfig,
		ChangedAt:  now,
		Clients: []registry.AffectedRunningClient{
			{ID: "codex_cli", Kind: registry.ClientKindCLISession, Required: false, Stale: true, ActionMode: registry.ActionNewCLISession},
		},
	}
	port.PromptClientReload(cliOnly)
	if m.clientReloadModal.Open || m.pendingReloadPlan != nil {
		t.Fatalf("CLI-only plan should not open modal or pending banner")
	}

	// 2. 含陈旧桌面客户端时应自动打开弹窗并记录待处理横幅
	plan := sampleCodexMixedReloadPlan(now)
	port.PromptClientReload(plan)
	if !m.clientReloadModal.Open {
		t.Fatalf("expected clientReloadModal.Open=true")
	}
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 3 {
		t.Fatalf("expected pendingReloadPlan with 3 required blocking clients")
	}
	// OverlayStack 响应 Escape 关闭弹窗，但保留顶部待处理横幅
	if !h.Overlays().HandleEscape() {
		t.Fatalf("expected OverlayStack HandleEscape() to close agents_client_reload_modal")
	}
	if m.clientReloadModal.Open {
		t.Fatalf("modal should be closed after Escape")
	}
	if m.pendingReloadPlan == nil {
		t.Fatalf("pendingReloadPlan should persist while required clients remain unresolved")
	}
}

func TestClientReloadBatchStrictlyExcludesIDEHostAndSingleActionResolves(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	now := time.Now()
	plan := sampleCodexMixedReloadPlan(now)

	var executed []string
	m.clientReloadExecFn = func(cl registry.AffectedRunningClient, mode registry.ClientActionMode, _ envscan.Environment) registry.ClientReloadActionResult {
		executed = append(executed, cl.ID+":"+string(mode))
		return registry.ClientReloadActionResult{Success: true, Message: "ok"}
	}
	recheckCount := 0
	m.clientReloadEvalFn = func(req registry.ClientReloadRequest) registry.ClientReloadPlan {
		recheckCount++
		// 模拟重启后桌面端与守护进程变为新启动（Stale=false），仅剩 IDE Host 仍待手动重载
		updated := sampleCodexMixedReloadPlan(now)
		updated.Clients[0].Stale = false
		updated.Clients[0].StartedAt = now.Add(5 * time.Second)
		updated.Clients[1].Stale = false
		updated.Clients[1].StartedAt = now.Add(5 * time.Second)
		return updated
	}

	m.PromptClientReload(plan)
	// 验证批量可重启目标严格排除 ClientKindIDEHost 与 ClientKindCLISession
	batchTargets := m.batchRestartableClientsInModal()
	if len(batchTargets) != 2 {
		t.Fatalf("batchRestartableClientsInModal() = %d, want 2 (desktop + daemon only)", len(batchTargets))
	}
	for _, cl := range batchTargets {
		if cl.Kind == registry.ClientKindIDEHost || cl.Kind == registry.ClientKindCLISession {
			t.Fatalf("batch restart must NEVER include %s (%s)", cl.ID, cl.Kind)
		}
	}

	m.runBatchClientReloadAsync()
	if len(executed) != 2 || executed[0] != "codex_desktop:restart_app" || executed[1] != "codex_daemon:restart_daemon" {
		t.Fatalf("unexpected batch executed actions: %v", executed)
	}
	if recheckCount != 1 {
		t.Fatalf("expected 1 recheck after batch reload, got %d", recheckCount)
	}
	if !m.clientReloadModal.Resolved["codex_desktop"] || !m.clientReloadModal.Resolved["codex_daemon"] {
		t.Fatalf("expected desktop and daemon to be marked resolved")
	}
	if m.clientReloadModal.Resolved["codex_ext_host_vscode"] {
		t.Fatalf("VS Code IDE host should still be unresolved until user reloads/restarts it")
	}

	// 复制重载命令应准确写入 "Developer: Reload Window"
	m.copyVSCodeReloadCommand("VS Code")
	if len(h.copiedTexts) == 0 || h.copiedTexts[len(h.copiedTexts)-1] != vscodeReloadWindowCommand {
		t.Fatalf("copiedTexts = %v, want %q", h.copiedTexts, vscodeReloadWindowCommand)
	}

	// 复制守护进程重启命令应准确写入 CLICommand
	daemonCl := plan.Clients[1]
	daemonCl.Env = envscan.Environment{ID: "wsl:Ubuntu-22.04:ssx", Kind: envscan.KindWSL, Distro: "Ubuntu-22.04", Label: "WSL · Ubuntu-22.04 (ssx)"}
	m.copyDaemonRestartCommand(daemonCl, daemonCl.CLICommand)
	if h.copiedTexts[len(h.copiedTexts)-1] != "codex app-server daemon restart" {
		t.Fatalf("copied daemon command = %q, want %q", h.copiedTexts[len(h.copiedTexts)-1], "codex app-server daemon restart")
	}

	// 手动重载后再次检测全部清零时，自动清除待处理横幅
	m.clientReloadEvalFn = func(req registry.ClientReloadRequest) registry.ClientReloadPlan {
		return registry.ClientReloadPlan{AgentID: req.AgentID, Env: req.Env, ChangeKind: req.ChangeKind, ChangedAt: req.ChangedAt}
	}
	m.recheckClientReloadModalAsync()
	if m.pendingReloadPlan != nil {
		t.Fatalf("expected pendingReloadPlan to clear once all required clients are resolved")
	}
}

func TestClientReloadModalAndBannerRenderSmokeAcrossLocales(t *testing.T) {
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)

	for _, loc := range []string{"zh-Hans", "en", "ar"} {
		i18n.SetActive(loc)
		h := newStubAgentsHost(false)
		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("[%s] Init() failed: %v", loc, err)
		}
		m.RegisterOverlays(h.Overlays())
		m.PromptClientReload(sampleCodexMixedReloadPlan(time.Now()))

		for _, dark := range []bool{false, true} {
			p := uikit.PaletteFor(dark)
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					m.renderPendingReloadBanner(p)
				})
				h.Overlays().RenderAll(p)
			}, 1280, 800)
			tt.Frame()
		}
	}
}

func TestClientReloadUnknownAndConfirmedViewsAcrossAllLocales(t *testing.T) {
	previous := i18n.Active()
	defer i18n.SetActive(previous)
	for _, locale := range []string{"en", "zh-Hans", "zh-Hant", "ja", "ko", "de", "fr", "es", "it", "pt-BR", "ru", "pl", "tr", "vi", "id", "ar"} {
		i18n.SetActive(locale)
		h := newStubAgentsHost(false)
		m := New()
		if err := m.Init(h); err != nil {
			t.Fatal(err)
		}
		m.RegisterOverlays(h.Overlays())
		request := registry.ClientReloadRequest{AgentID: "codex", AgentName: "Codex", Env: envscan.Environment{ID: "wsl:Ubuntu:demo", Kind: envscan.KindWSL, Distro: "Ubuntu"}, ChangedAt: time.Now()}
		issue := registry.ClientReloadProbeError{Request: request, Message: "inspection timed out"}
		m.PromptClientReload(registry.ClientReloadPlan{AgentID: request.AgentID, Env: request.Env, ChangedAt: request.ChangedAt, SourceRequests: []registry.ClientReloadRequest{request}, ProbeErrors: []registry.ClientReloadProbeError{issue}})
		for _, dark := range []bool{false, true} {
			palette := uikit.PaletteFor(dark)
			ui.NewTester(func() { h.Overlays().RenderAll(palette) }, 1080, 680).Frame()
		}
		m.acknowledgeReloadProbe(issue)
		ui.NewTester(func() { h.Overlays().RenderAll(uikit.PaletteFor(false)) }, 1080, 680).Frame()
		if !m.allRequiredClientsResolvedInModal() || m.pendingReloadPlan != nil {
			t.Fatalf("[%s] explicit confirmation not reflected in UI state", locale)
		}
	}
}

func TestIDEHostRestartAndKillAlwaysRequireConfirmationAndExcludedFromBatch(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	now := time.Now()
	before := now.Add(-10 * time.Minute)
	plan := registry.ClientReloadPlan{
		AgentID:    "multi",
		AgentName:  "Kiro · Antigravity",
		Env:        envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
		ChangeKind: registry.ChangeKindAccount,
		ChangedAt:  now,
		Clients: []registry.AffectedRunningClient{
			{
				ID:            "kiro_ide",
				AgentID:       "kiro",
				Kind:          registry.ClientKindIDEHost,
				DisplayName:   "Kiro IDE",
				HostIDEName:   "Kiro",
				PIDs:          []int{9101},
				StartedAt:     before,
				Stale:         true,
				Required:      true,
				ActionMode:    registry.ActionRestartApp,
				CanRestartApp: true,
				CanKillOnly:   true,
			},
			{
				ID:            "antigravity_desktop",
				AgentID:       "antigravity",
				Kind:          registry.ClientKindIDEHost,
				DisplayName:   "Antigravity IDE",
				HostIDEName:   "Antigravity",
				PIDs:          []int{9201},
				StartedAt:     before,
				Stale:         true,
				Required:      true,
				ActionMode:    registry.ActionRestartApp,
				CanRestartApp: true,
				CanKillOnly:   true,
			},
		},
	}

	execCount := 0
	m.clientReloadExecFn = func(cl registry.AffectedRunningClient, mode registry.ClientActionMode, _ envscan.Environment) registry.ClientReloadActionResult {
		execCount++
		return registry.ClientReloadActionResult{Success: true, Message: "restarted"}
	}
	m.clientReloadEvalFn = func(req registry.ClientReloadRequest) registry.ClientReloadPlan {
		return registry.ClientReloadPlan{AgentID: req.AgentID, ChangedAt: req.ChangedAt}
	}

	m.PromptClientReload(plan)
	// Kiro 与 Antigravity 均为 IDEHost，必须严格排除出批量重启
	if targets := m.batchRestartableClientsInModal(); len(targets) != 0 {
		t.Fatalf("batchRestartableClientsInModal() MUST exclude Kiro and Antigravity IDE hosts, got %+v", targets)
	}

	// 点击 Kiro 重启必须触发二次确认弹窗而非直接终止进程
	m.requestClientReloadAction(plan.Clients[0], registry.ActionRestartApp)
	if execCount != 0 || len(h.confirms) != 1 {
		t.Fatalf("Kiro IDE restart must open Confirm dialog first (execCount=%d confirms=%d)", execCount, len(h.confirms))
	}
	// 点击 Antigravity 仅结束同样必须触发二次确认
	m.requestClientReloadAction(plan.Clients[1], registry.ActionKillOnly)
	if execCount != 0 || len(h.confirms) != 2 {
		t.Fatalf("Antigravity IDE kill must open Confirm dialog first (execCount=%d confirms=%d)", execCount, len(h.confirms))
	}
	if h.confirms[1].ConfirmLabel != i18n.T("t_client_reload_btn_kill_only") {
		t.Fatal("stop-only confirmation must not promise to restart the IDE")
	}
	// 仅在用户明确点击确认后才执行底层重启
	h.confirms[0].OnConfirm()
	if execCount != 1 {
		t.Fatalf("expected execCount=1 after confirming Kiro IDE restart, got %d", execCount)
	}
}

func TestPendingReloadPlanMergesAcrossDifferentAgents(t *testing.T) {
	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	t1 := time.Now().Add(-2 * time.Minute)
	t2 := time.Now()
	before := t1.Add(-15 * time.Minute)

	codexPlan := registry.ClientReloadPlan{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
		ChangeKind: registry.ChangeKindConfig,
		ChangedAt:  t1,
		Clients: []registry.AffectedRunningClient{
			{ID: "codex_chatgpt_desktop", AgentID: "codex", Kind: registry.ClientKindDesktopApp, DisplayName: "ChatGPT Desktop (Codex)", PIDs: []int{101}, StartedAt: before, Stale: true, Required: true, ActionMode: registry.ActionRestartApp, CanRestartApp: true},
		},
	}
	claudeDesktopPlan := registry.ClientReloadPlan{
		AgentID:    "claude_desktop",
		AgentName:  "Claude Desktop",
		Env:        envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
		ChangeKind: registry.ChangeKindConfig,
		ChangedAt:  t2,
		Clients: []registry.AffectedRunningClient{
			{ID: "claude_desktop_app", AgentID: "claude_desktop", Kind: registry.ClientKindDesktopApp, DisplayName: "Claude Desktop", PIDs: []int{202}, StartedAt: before, Stale: true, Required: true, ActionMode: registry.ActionRestartApp, CanRestartApp: true},
		},
	}

	// 1. Codex 切换后点击“稍后”关闭弹窗，保留待处理横幅
	m.PromptClientReload(codexPlan)
	m.closeClientReloadModal()
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 1 {
		t.Fatalf("expected Codex pendingReloadPlan to persist after closing modal")
	}

	// 2. 再修改 Claude Desktop 时，必须合并而非覆盖 Codex 的未处理客户端
	m.PromptClientReload(claudeDesktopPlan)
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 2 {
		t.Fatalf("expected merged pendingReloadPlan to keep BOTH Codex and Claude Desktop, got %+v", m.pendingReloadPlan)
	}
	ids := map[string]bool{}
	for _, cl := range m.clientReloadModal.Plan.Clients {
		ids[cl.ID] = true
	}
	if !ids["codex_chatgpt_desktop"] || !ids["claude_desktop_app"] {
		t.Fatalf("expected both codex_chatgpt_desktop and claude_desktop_app in modal plan, got %v", ids)
	}
	if len(m.clientReloadModal.Plan.SourceRequests) != 2 {
		t.Fatalf("expected 2 SourceRequests preserved for merged recheck, got %d", len(m.clientReloadModal.Plan.SourceRequests))
	}
}

func TestStaleAsyncRecheckDoesNotClearNewerReloadPlan(t *testing.T) {
	h := newStubAgentsHost(false)
	// 使用自定义异步队列模拟 UI 线程回调延迟到达
	var queuedUI []func()
	asyncHost := &deferredUIStubHost{stubAgentsHost: h, queue: &queuedUI}

	m := New()
	if err := m.Init(asyncHost); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	now := time.Now()
	before := now.Add(-10 * time.Minute)
	plan1 := registry.ClientReloadPlan{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
		ChangeKind: registry.ChangeKindConfig,
		ChangedAt:  now,
		Clients: []registry.AffectedRunningClient{
			{ID: "codex_chatgpt_desktop", AgentID: "codex", Kind: registry.ClientKindDesktopApp, DisplayName: "ChatGPT Desktop", PIDs: []int{111}, StartedAt: before, Stale: true, Required: true, ActionMode: registry.ActionRestartApp},
		},
	}
	plan2 := registry.ClientReloadPlan{
		AgentID:    "claude_desktop",
		AgentName:  "Claude Desktop",
		Env:        envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
		ChangeKind: registry.ChangeKindConfig,
		ChangedAt:  now.Add(5 * time.Second),
		Clients: []registry.AffectedRunningClient{
			{ID: "claude_desktop_app", AgentID: "claude_desktop", Kind: registry.ClientKindDesktopApp, DisplayName: "Claude Desktop", PIDs: []int{222}, StartedAt: before, Stale: true, Required: true, ActionMode: registry.ActionRestartApp},
		},
	}

	// 1. 打开 plan1 并发起复检（返回空结果），其 UI 回调暂缓执行
	m.clientReloadEvalFn = func(req registry.ClientReloadRequest) registry.ClientReloadPlan {
		return registry.ClientReloadPlan{AgentID: req.AgentID, ChangedAt: req.ChangedAt}
	}
	m.PromptClientReload(plan1)
	m.recheckClientReloadModalAsync()
	if len(queuedUI) != 1 {
		t.Fatalf("expected 1 deferred UI callback from recheck, got %d", len(queuedUI))
	}

	// 2. 在旧复检回调抵达前关闭弹窗并触发新配置 plan2
	m.closeClientReloadModal()
	m.PromptClientReload(plan2)
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 2 {
		t.Fatalf("expected merged plan with 2 required clients before stale callback arrives")
	}

	// 3. 此时旧复检回调迟到执行：必须因 PlanSeq 过期被忽略，绝不能清除新计划与横幅
	queuedUI[0]()
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 2 {
		t.Fatalf("stale async recheck callback corrupted newer pendingReloadPlan: %+v", m.pendingReloadPlan)
	}
	if m.clientReloadModal.Resolved["claude_desktop_app"] {
		t.Fatalf("stale async recheck callback must NOT resolve newer client claude_desktop_app")
	}
}

type deferredUIStubHost struct {
	*stubAgentsHost
	queue *[]func()
}

func (d *deferredUIStubHost) UpdateUI(fn func()) {
	if fn != nil {
		*d.queue = append(*d.queue, fn)
	}
}

func TestFileLockRetryTriggersClientReloadPrompt(t *testing.T) {
	h := newStubAgentsHost(false)
	h.snapDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}

	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("model = \"gpt-5.4\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	spec, _ := registry.FindSpec("codex")
	ag := registry.DiscoveredAgent{
		Key:               "windows:codex",
		Spec:              spec,
		Env:               envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home},
		PrimaryConfigPath: cfgPath,
	}
	m.agents = []registry.DiscoveredAgent{ag}

	evalCalled := 0
	m.clientReloadEvalFn = func(req registry.ClientReloadRequest) registry.ClientReloadPlan {
		evalCalled++
		return registry.ClientReloadPlan{
			AgentID:    req.AgentID,
			AgentName:  req.AgentName,
			Env:        req.Env,
			ChangeKind: req.ChangeKind,
			ChangedAt:  req.ChangedAt,
			Clients: []registry.AffectedRunningClient{
				{ID: "codex_chatgpt_desktop", AgentID: "codex", Kind: registry.ClientKindDesktopApp, DisplayName: "ChatGPT Desktop", PIDs: []int{333}, StartedAt: req.ChangedAt.Add(-time.Minute), Stale: true, Required: true, ActionMode: registry.ActionRestartApp},
			},
		}
	}

	// 模拟文件锁定失败触发 OpenFileLock，再模拟解锁后执行 RetryAction
	lockErr := &filelock.FileLockError{Path: cfgPath, Operation: "save", Err: os.ErrPermission}
	m.handlePossibleFileLockError(lockErr, cfgPath, "save", func() error {
		if err := registry.SaveRawConfig(ag.Spec.ID, cfgPath, "toml", "model = \"gpt-5.5\"\n", h.snapDir, 5); err != nil {
			return err
		}
		pl := m.evalClientReload(registry.ClientReloadRequest{
			AgentID:      ag.Spec.ID,
			AgentName:    ag.Spec.Name,
			Env:          ag.Env,
			ChangeKind:   registry.ChangeKindConfig,
			ChangedAt:    time.Now(),
			WrittenPaths: []string{cfgPath},
		})
		m.updateUI(func() { m.PromptClientReload(pl) })
		return nil
	})
	if len(h.fileLocks) != 1 || h.fileLocks[0].RetryAction == nil {
		t.Fatalf("expected 1 filelock dialog registered")
	}
	if err := h.fileLocks[0].RetryAction(); err != nil {
		t.Fatalf("RetryAction failed: %v", err)
	}
	if evalCalled != 1 || !m.clientReloadModal.Open {
		t.Fatalf("expected filelock RetryAction to trigger reload evaluation & modal (evalCalled=%d open=%v)", evalCalled, m.clientReloadModal.Open)
	}
}
