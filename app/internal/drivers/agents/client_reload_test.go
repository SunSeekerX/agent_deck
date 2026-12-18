package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

func testWinEnv() envscan.Environment {
	return envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows 11",
		HomeDir: `C:\Users\demo`,
	}
}

func testWSLEnv() envscan.Environment {
	return envscan.Environment{
		ID:      "wsl:ubuntu-24.04",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu-24.04",
		Label:   "WSL · Ubuntu 24.04",
		HomeDir: `\\wsl.localhost\Ubuntu-24.04\home\demo`,
	}
}

func findClientByID(plan ClientReloadPlan, id string) (AffectedRunningClient, bool) {
	for _, cl := range plan.Clients {
		if cl.ID == id {
			return cl, true
		}
	}
	return AffectedRunningClient{}, false
}

func TestEvaluateClientReloadCodexDesktopMSIXAndBundledChildren(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	startedBefore := changedAt.Add(-15 * time.Minute)

	env := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{
					PID:               1001,
					ParentPID:         400,
					Name:              "chatgpt.exe",
					ExePath:           `C:\Program Files\WindowsApps\OpenAI.Codex_26.1120.6357.0_x64__2p2nqsd0c76g0\app\ChatGPT.exe`,
					StartedAt:         startedBefore,
					IsGUI:             true,
					GUIKnown:          true,
					PackageFamilyName: "OpenAI.Codex_2p2nqsd0c76g0",
				},
				{
					PID:        1002,
					ParentPID:  1001,
					Name:       "codex.exe",
					ExePath:    `C:\Program Files\WindowsApps\OpenAI.Codex_26.1120.6357.0_x64__2p2nqsd0c76g0\app\resources\codex.exe`,
					StdoutPipe: true, CmdLine: `"codex.exe" app-server --analytics-default-enabled`,
					StartedAt: startedBefore.Add(2 * time.Second),
				},
				{
					PID:       1003,
					ParentPID: 1002,
					Name:      "codex-code-mode-host.exe",
					ExePath:   `C:\Program Files\WindowsApps\OpenAI.Codex_26.1120.6357.0_x64__2p2nqsd0c76g0\app\resources\codex-code-mode-host.exe`,
					StartedAt: startedBefore.Add(3 * time.Second),
				},
			}
		}),
		FindAppAlias: func(aliasName string) string {
			if strings.EqualFold(aliasName, "chatgpt-desktop.exe") {
				return `C:\Users\demo\AppData\Local\Microsoft\WindowsApps\chatgpt-desktop.exe`
			}
			return ""
		},
		Now: func() time.Time { return changedAt },
	}

	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:      "codex",
		AgentName:    "Codex CLI",
		Env:          testWinEnv(),
		ChangeKind:   ChangeKindConfig,
		ChangedAt:    changedAt,
		WrittenPaths: []string{`C:\Users\demo\.codex\config.toml`, `C:\Users\demo\.codex\auth.json`},
	}, env)

	if !plan.ShouldPromptModal() {
		t.Fatalf("expected ShouldPromptModal()=true for stale ChatGPT/Codex Desktop")
	}
	if got := plan.RequiredBlockingCount(); got != 1 {
		t.Fatalf("RequiredBlockingCount() = %d, want 1", got)
	}
	cl, ok := findClientByID(plan, "codex_chatgpt_desktop")
	if !ok {
		t.Fatalf("expected codex_chatgpt_desktop client, got %+v", plan.Clients)
	}
	if cl.Kind != ClientKindDesktopApp || !cl.Required || !cl.Stale || cl.ActionMode != ActionRestartApp || !cl.CanRestartApp {
		t.Fatalf("unexpected codex_desktop fields: %+v", cl)
	}
	if cl.PackageFamilyName != "OpenAI.Codex_2p2nqsd0c76g0" {
		t.Fatalf("PackageFamilyName = %q, want OpenAI.Codex_2p2nqsd0c76g0", cl.PackageFamilyName)
	}
	if cl.AppExecutionAlias == "" {
		t.Fatalf("expected AppExecutionAlias to be populated")
	}
	if len(cl.PIDs) != 3 {
		t.Fatalf("expected ChatGPT.exe + bundled codex.exe + code-mode-host grouped into 3 PIDs, got %v", cl.PIDs)
	}
	if reason := cl.LocalizedReason(); reason == "" || strings.HasPrefix(reason, "t_client_reload_") {
		t.Fatalf("LocalizedReason() not resolved: %q", reason)
	}
	if guide := cl.LocalizedGuideHint(); guide == "" || strings.HasPrefix(guide, "t_client_reload_") {
		t.Fatalf("LocalizedGuideHint() not resolved: %q", guide)
	}

	// 启动时间晚于配置修改时间时不再视为陈旧进程，也不弹出打扰弹窗
	freshEnv := env
	freshEnv.ListProcesses = reloadTestProcesses(func() []ProcessRecord {
		return []ProcessRecord{
			{
				PID:               2001,
				Name:              "chatgpt.exe",
				ExePath:           `C:\Program Files\WindowsApps\OpenAI.Codex_26.1120.6357.0_x64__2p2nqsd0c76g0\app\ChatGPT.exe`,
				StartedAt:         changedAt.Add(10 * time.Second),
				IsGUI:             true,
				GUIKnown:          true,
				PackageFamilyName: "OpenAI.Codex_2p2nqsd0c76g0",
			},
		}
	})
	freshPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, freshEnv)
	if freshPlan.ShouldPromptModal() {
		t.Fatalf("fresh ChatGPT Desktop started after change should not prompt modal: %+v", freshPlan.Clients)
	}
}

func TestEvaluateClientReloadCodexManagedDaemonWindowsAndWSL(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	startedBefore := changedAt.Add(-30 * time.Minute)

	// 1. Windows daemon.pid 命中
	winPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindAccount,
		ChangedAt:  changedAt,
	}, ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord { return nil }),
		ReadCodexDaemon: reloadTestDaemon(func(_ envscan.Environment) *DaemonPIDRecord {
			return &DaemonPIDRecord{
				PID:         4242,
				StartedAt:   startedBefore,
				RawFiletime: 134146722000000000,
				Alive:       true,
				IsWSL:       false,
			}
		}),
		Now: func() time.Time { return changedAt },
	})
	cl, ok := findClientByID(winPlan, "codex_managed_daemon")
	if !ok {
		t.Fatalf("expected codex_managed_daemon in Windows plan, got %+v", winPlan.Clients)
	}
	if cl.Kind != ClientKindDaemon || cl.ActionMode != ActionRestartDaemon || !cl.Stale || cl.IsWSLDaemon {
		t.Fatalf("unexpected Windows codex_daemon: %+v", cl)
	}
	if !winPlan.ShouldPromptModal() {
		t.Fatalf("expected ShouldPromptModal()=true for stale daemon")
	}

	// 2. WSL daemon.pid 命中
	wslPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        testWSLEnv(),
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord { return nil }),
		ReadCodexDaemon: reloadTestDaemon(func(_ envscan.Environment) *DaemonPIDRecord {
			return &DaemonPIDRecord{
				PID:       7777,
				StartedAt: startedBefore,
				Alive:     true,
				IsWSL:     true,
			}
		}),
		Now: func() time.Time { return changedAt },
	})
	wslCl, ok := findClientByID(wslPlan, "codex_managed_daemon")
	if !ok || !wslCl.IsWSLDaemon || wslCl.ActionMode != ActionRestartDaemon {
		t.Fatalf("expected WSL codex_managed_daemon, got %+v", wslPlan.Clients)
	}
}

func TestEvaluateClientReloadCodexVSCodeExtensionWorkerAndRemoteHost(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	startedBefore := changedAt.Add(-5 * time.Minute)

	// VS Code 内运行的 openai.chatgpt 扩展 worker + Cursor 安装了扩展但尚未拉起本地 worker（如 Remote-WSL）
	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{
					PID:       500,
					Name:      "code.exe",
					ExePath:   `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`,
					StartedAt: startedBefore,
					IsGUI:     true,
					GUIKnown:  true,
				},
				{
					PID:        501,
					ParentPID:  500,
					Name:       "codex.exe",
					ExePath:    `C:\Users\demo\.vscode\extensions\openai.chatgpt-26.1123.91003-win32-x64\bin\windows-x86_64\codex.exe`,
					StdoutPipe: true, CmdLine: `"codex.exe" app-server`,
					StartedAt: startedBefore.Add(5 * time.Second),
				},
				{
					PID:       600,
					Name:      "cursor.exe",
					ExePath:   `C:\Users\demo\AppData\Local\Programs\cursor\Cursor.exe`,
					StartedAt: startedBefore,
					IsGUI:     true,
					GUIKnown:  true,
				},
			}
		}),
		DetectIDEExtension: reloadTestExtension(func(ideID, extPrefix string) bool {
			return (ideID == "vscode" || ideID == "cursor") && extPrefix == "openai.chatgpt-"
		}),
		Now: func() time.Time { return changedAt },
	})

	worker, ok := findClientByID(plan, "codex_ext_vscode")
	if !ok {
		t.Fatalf("expected codex_ext_vscode, got %+v", plan.Clients)
	}
	if worker.Kind != ClientKindIDEExtension || worker.ActionMode != ActionKillWorker || !worker.CanKillOnly {
		t.Fatalf("unexpected extension worker fields: %+v", worker)
	}
	// worker 仅包含插件子进程 PID 501，绝不包含 VS Code 主进程 PID 500
	if len(worker.PIDs) != 1 || worker.PIDs[0] != 501 {
		t.Fatalf("extension worker PIDs = %v, want [501]", worker.PIDs)
	}

	// Cursor 宿主因未命中本地 worker 且已安装扩展，回退为安全重载指引
	cursorHost, ok := findClientByID(plan, "codex_ext_host_cursor")
	if !ok {
		t.Fatalf("expected codex_ext_host_cursor, got %+v", plan.Clients)
	}
	if cursorHost.Kind != ClientKindIDEHost || cursorHost.ActionMode != ActionReloadIDEGuide || !cursorHost.CanRestartApp {
		t.Fatalf("unexpected cursor host fields: %+v", cursorHost)
	}
}

func TestDetectClaudeRemovedEnv(t *testing.T) {
	before := `{"env":{"ANTHROPIC_BASE_URL":"https://relay.example/v1","ANTHROPIC_AUTH_TOKEN":"sk-relay","FOO":"bar"}}`
	// 增量修改/覆盖：热重载可直接覆盖，无需重启
	afterUpdate := `{"env":{"ANTHROPIC_BASE_URL":"https://relay2.example/v1","ANTHROPIC_AUTH_TOKEN":"sk-relay-2","FOO":"baz"}}`
	if DetectClaudeRemovedEnv(before, afterUpdate) {
		t.Fatalf("updating existing ANTHROPIC_* env should return false")
	}
	// 删除无关环境变量：无需强制重启
	afterDropOther := `{"env":{"ANTHROPIC_BASE_URL":"https://relay.example/v1","ANTHROPIC_AUTH_TOKEN":"sk-relay"}}`
	if DetectClaudeRemovedEnv(before, afterDropOther) {
		t.Fatalf("removing non-auth env var should return false")
	}
	// 切回官方模式清空 ANTHROPIC_BASE_URL：必须返回 true（Claude Code settings.env 仅追加不删除）
	afterOfficial := `{"env":{"FOO":"bar"}}`
	if !DetectClaudeRemovedEnv(before, afterOfficial) {
		t.Fatalf("removing ANTHROPIC_BASE_URL/ANTHROPIC_AUTH_TOKEN must return true")
	}
	// 将 ANTHROPIC_BASE_URL 置空字符串同样视为移除
	afterBlank := `{"env":{"ANTHROPIC_BASE_URL":"   ","ANTHROPIC_AUTH_TOKEN":"sk-relay"}}`
	if !DetectClaudeRemovedEnv(before, afterBlank) {
		t.Fatalf("blanking ANTHROPIC_BASE_URL must return true")
	}
}

func TestEvaluateClientReloadClaudeAdditiveVsRemovedAndDesktopIsolation(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	startedBefore := changedAt.Add(-10 * time.Minute)

	procs := []ProcessRecord{
		{
			PID:       700,
			Name:      "code.exe",
			ExePath:   `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`,
			StartedAt: startedBefore,
			IsGUI:     true,
			GUIKnown:  true,
		},
		{
			PID:        701,
			ParentPID:  700,
			Name:       "claude.exe",
			ExePath:    `C:\Users\demo\.vscode\extensions\anthropic.claude-code-2.1.318-win32-x64\resources\native-binary\claude.exe`,
			StdoutPipe: true, CmdLine: "claude --output-format stream-json",
			StartedAt: startedBefore,
			IsGUI:     false,
			GUIKnown:  true,
		},
		{
			PID:       801,
			ParentPID: 99,
			Name:      "claude.exe",
			ExePath:   `C:\Users\demo\.local\bin\claude.exe`,
			StartedAt: startedBefore,
			IsGUI:     false,
			GUIKnown:  true,
		},
		{
			PID:       901,
			ParentPID: 100,
			Name:      "claude.exe",
			ExePath:   `C:\Users\demo\AppData\Local\AnthropicClaude\app-0.9.1\Claude.exe`,
			StartedAt: startedBefore,
			IsGUI:     true,
			GUIKnown:  true,
		},
	}

	env := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord { return procs }),
		DetectIDEExtension: reloadTestExtension(func(ideID, extPrefix string) bool {
			return ideID == "vscode" && extPrefix == "anthropic.claude-code-"
		}),
		Now: func() time.Time { return changedAt },
	}

	// 1. Claude Code 仅更新 settings.json（无删除 env）：热重载自动生效，不弹打扰弹窗
	additivePlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:          "claude",
		AgentName:        "Claude Code",
		Env:              testWinEnv(),
		ChangeKind:       ChangeKindConfig,
		ChangedAt:        changedAt,
		WrittenPaths:     []string{`C:\Users\demo\.claude\settings.json`},
		ConfigRemovedEnv: false,
	}, env)
	if additivePlan.ShouldPromptModal() {
		t.Fatalf("Claude additive settings.json change should NOT prompt modal, got %+v", additivePlan.Clients)
	}

	// 2. Claude Code 切回官方删除了 ANTHROPIC_BASE_URL：必须提示插件 worker 重载 + 仅建议 CLI 重开，绝不误伤 Claude Desktop GUI (901)
	removedPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:          "claude",
		AgentName:        "Claude Code",
		Env:              testWinEnv(),
		ChangeKind:       ChangeKindConfig,
		ChangedAt:        changedAt,
		WrittenPaths:     []string{`C:\Users\demo\.claude\settings.json`},
		ConfigRemovedEnv: true,
	}, env)
	if !removedPlan.ShouldPromptModal() {
		t.Fatalf("Claude env-removal should prompt modal for VS Code extension worker")
	}
	if _, ok := findClientByID(removedPlan, "claude_ext_vscode"); !ok {
		t.Fatalf("expected claude_ext_vscode, got %+v", removedPlan.Clients)
	}
	cli, ok := findClientByID(removedPlan, "claude_cli_sessions")
	if !ok {
		t.Fatalf("expected advisory claude_cli_sessions, got %+v", removedPlan.Clients)
	}
	if cli.Required || cli.ActionMode != ActionNewCLISession {
		t.Fatalf("claude_cli must be advisory (Required=false, ActionNewCLISession), got %+v", cli)
	}
	for _, pid := range cli.PIDs {
		if pid == 901 {
			t.Fatalf("Claude Desktop GUI PID 901 must NEVER be classified as Claude CLI!")
		}
	}

	// 3. Claude Desktop 变更：仅匹配 GUI 进程 PID 901，绝不误杀 CLI PID 801 或扩展 worker PID 701
	desktopPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:      "claude_desktop",
		AgentName:    "Claude Desktop",
		Env:          testWinEnv(),
		ChangeKind:   ChangeKindConfig,
		ChangedAt:    changedAt,
		WrittenPaths: []string{`C:\Users\demo\AppData\Roaming\Claude\claude_desktop_config.json`},
	}, env)
	if !desktopPlan.ShouldPromptModal() {
		t.Fatalf("Claude Desktop config change should prompt modal")
	}
	cd, ok := findClientByID(desktopPlan, "claude_desktop_app")
	if !ok {
		t.Fatalf("expected claude_desktop_app client, got %+v", desktopPlan.Clients)
	}
	if len(cd.PIDs) != 1 || cd.PIDs[0] != 901 {
		t.Fatalf("Claude Desktop PIDs = %v, want strictly [901] (must exclude CLI 801 & ext 701)", cd.PIDs)
	}
}

func TestEvaluateClientReloadAntigravityKiroAndIDEExtensions(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	startedBefore := changedAt.Add(-20 * time.Minute)

	env := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 1101, Name: "antigravity ide.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Antigravity IDE\Antigravity IDE.exe`, StartedAt: startedBefore, IsGUI: true, GUIKnown: true},
				{PID: 1103, Name: "antigravity.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Antigravity\Antigravity.exe`, StartedAt: startedBefore, IsGUI: true, GUIKnown: true},
				{PID: 1102, Name: "agy.exe", ExePath: `C:\Users\demo\.local\bin\agy.exe`, StartedAt: startedBefore, IsGUI: false, GUIKnown: true},
				{PID: 1201, Name: "kiro.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Kiro\Kiro.exe`, StartedAt: startedBefore, IsGUI: true, GUIKnown: true},
				{PID: 1301, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StartedAt: startedBefore, IsGUI: true, GUIKnown: true},
			}
		}),
		DetectIDEExtension: reloadTestExtension(func(ideID, extPrefix string) bool {
			return ideID == "vscode" && extPrefix == "saoudrizwan.claude-dev-"
		}),
		Now: func() time.Time { return changedAt },
	}

	// Antigravity: IDE 宿主必须重启且归类为 ClientKindIDEHost（禁止进批量、必须二次确认），agy CLI 仅提示
	agyPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "antigravity",
		AgentName:  "Antigravity",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, env)
	if !agyPlan.ShouldPromptModal() {
		t.Fatalf("expected Antigravity IDE to prompt modal")
	}
	if cl, ok := findClientByID(agyPlan, "antigravity_desktop"); !ok || len(cl.PIDs) != 1 || cl.PIDs[0] != 1101 || cl.Kind != ClientKindIDEHost || cl.HostIDEName != "Antigravity" || !cl.Required || cl.ActionMode != ActionRestartApp {
		t.Fatalf("unexpected antigravity_desktop (must be ClientKindIDEHost): %+v", agyPlan.Clients)
	}
	if cli, ok := findClientByID(agyPlan, "antigravity_cli"); !ok || cli.Required || cli.ActionMode != ActionNewCLISession {
		t.Fatalf("expected advisory antigravity_cli, got %+v", agyPlan.Clients)
	}

	// Kiro: OAuth 账号切换必须重启，MCP 同步热重载无需重启
	kiroAcc := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "kiro",
		AgentName:  "Kiro",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindAccount,
		ChangedAt:  changedAt,
	}, env)
	if !kiroAcc.ShouldPromptModal() {
		t.Fatalf("Kiro OAuth switch must prompt modal for running Kiro.exe")
	}
	kiroMCP := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "kiro",
		AgentName:  "Kiro",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindMCP,
		ChangedAt:  changedAt,
	}, env)
	if kiroMCP.ShouldPromptModal() {
		t.Fatalf("Kiro MCP change hot-reloads and should NOT prompt modal, got %+v", kiroMCP.Clients)
	}

	// Cline (IDE 插件): 配置变更提示 VS Code 重载，MCP 同步静默热重载
	clineCfg := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "cline",
		AgentName:  "Cline",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, env)
	if !clineCfg.ShouldPromptModal() {
		t.Fatalf("Cline config change should prompt VS Code reload")
	}
	if cl, ok := findClientByID(clineCfg, "cline_host_vscode"); !ok || cl.Kind != ClientKindIDEHost || cl.ActionMode != ActionReloadIDEGuide {
		t.Fatalf("unexpected cline host client: %+v", clineCfg.Clients)
	}
	clineMCP := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "cline",
		AgentName:  "Cline",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindMCP,
		ChangedAt:  changedAt,
	}, env)
	if clineMCP.ShouldPromptModal() {
		t.Fatalf("Cline MCP change should NOT prompt modal, got %+v", clineMCP.Clients)
	}
}

func TestNormalizeTargetAndMergeClientReloadPlans(t *testing.T) {
	ids := NormalizeTargetToAgentIDs("universal")
	if len(ids) < 3 {
		t.Fatalf("NormalizeTargetToAgentIDs(universal) = %v, expected multi-agent expansion", ids)
	}

	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	p1 := ClientReloadPlan{
		AgentID:      "codex",
		AgentName:    "Codex",
		Env:          testWinEnv(),
		ChangeKind:   ChangeKindMCP,
		ChangedAt:    changedAt,
		WrittenPaths: []string{`C:\Users\demo\.codex\config.toml`},
		Clients: []AffectedRunningClient{
			{ID: "codex_desktop", AgentID: "codex", Kind: ClientKindDesktopApp, DisplayName: "ChatGPT / Codex Desktop", PIDs: []int{100}, Stale: false, Required: true, ActionMode: ActionRestartApp},
		},
	}
	p2 := ClientReloadPlan{
		AgentID:      "codex",
		AgentName:    "Codex",
		Env:          testWinEnv(),
		ChangeKind:   ChangeKindMCP,
		ChangedAt:    changedAt,
		WrittenPaths: []string{`C:\Users\demo\.codex\config.toml`, `C:\Users\demo\.claude.json`},
		Clients: []AffectedRunningClient{
			{ID: "codex_desktop", AgentID: "codex", Kind: ClientKindDesktopApp, DisplayName: "ChatGPT / Codex Desktop", PIDs: []int{100, 101}, Stale: true, Required: true, ActionMode: ActionRestartApp},
		},
	}

	merged := MergeClientReloadPlans("MCP", testWinEnv(), ChangeKindMCP, changedAt, p1, p2)
	if len(merged.Clients) != 1 {
		t.Fatalf("merged clients = %d, want 1 deduplicated client", len(merged.Clients))
	}
	if !merged.Clients[0].Stale || len(merged.Clients[0].PIDs) != 2 {
		t.Fatalf("merged client should keep strictest Stale=true & union PIDs, got %+v", merged.Clients[0])
	}
	if len(merged.WrittenPaths) != 2 {
		t.Fatalf("merged WrittenPaths = %v, want 2 deduplicated paths", merged.WrittenPaths)
	}
}

func TestParseWindowsFiletimeToTimeAndAllLocaleReasonResolution(t *testing.T) {
	// 2026-01-01T00:00:00Z in Windows 100ns FILETIME
	const jan2026 = uint64(134117088000000000)
	tm := parseWindowsFiletimeToTime(jan2026)
	if tm.Year() != 2026 || tm.Month() != time.January || tm.Day() != 1 {
		t.Fatalf("parseWindowsFiletimeToTime = %v, want 2026-01-01 UTC", tm)
	}
	if !parseWindowsFiletimeToTime(0).IsZero() {
		t.Fatalf("parseWindowsFiletimeToTime(0) should be zero")
	}

	// 验证原因与指引文案在默认中文与英文下均能正确解析
	orig := i18n.Active()
	defer i18n.SetActive(orig)
	for _, loc := range []string{"zh-Hans", "en"} {
		i18n.SetActive(loc)
		cl := AffectedRunningClient{
			ReasonKey:     "t_client_reload_reason_codex_desktop_config",
			GuideHintKey:  "t_client_reload_guide_vscode_reload",
			GuideHintArgs: i18n.Args{"ide": "VS Code"},
		}
		if r := cl.LocalizedReason(); r == "" || strings.HasPrefix(r, "t_client_reload_") {
			t.Fatalf("[%s] LocalizedReason unresolved: %q", loc, r)
		}
		if g := cl.LocalizedGuideHint(); !strings.Contains(g, "VS Code") || strings.HasPrefix(g, "t_client_reload_") {
			t.Fatalf("[%s] LocalizedGuideHint unresolved: %q", loc, g)
		}
	}
}

func TestEvaluateClientReloadInteractiveClaudeIDEInVSCodeTerminalNotKilled(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	before := changedAt.Add(-5 * time.Minute)

	// VS Code 集成终端中运行的 `claude --ide` 必须保持为非阻塞 CLI 会话，绝不能归类为可杀插件 worker
	env := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 100, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StartedAt: before, IsGUI: true, GUIKnown: true},
				{PID: 101, ParentPID: 100, Name: "pwsh.exe", ExePath: `C:\Program Files\PowerShell\7\pwsh.exe`, StartedAt: before},
				{PID: 102, ParentPID: 101, Name: "claude.exe", ExePath: `C:\Users\demo\.local\bin\claude.exe`, StdoutPipe: true, CmdLine: `claude --ide`, StartedAt: before, IsGUI: false, GUIKnown: true},
			}
		}),
		Now: func() time.Time { return changedAt },
	}
	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "claude",
		AgentName:  "Claude Code",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindAccount,
		ChangedAt:  changedAt,
	}, env)
	if _, hasWorker := findClientByID(plan, "claude_ext_vscode"); hasWorker {
		t.Fatalf("interactive `claude --ide` inside VS Code terminal MUST NOT be classified as killable extension worker: %+v", plan.Clients)
	}
	cli, ok := findClientByID(plan, "claude_cli_sessions")
	if !ok || cli.Kind != ClientKindCLISession || cli.Required || cli.ActionMode != ActionNewCLISession {
		t.Fatalf("expected interactive `claude --ide` to be advisory CLI session, got %+v", plan.Clients)
	}

	// 真正的非交互式 SDK 流通道 worker（无终端 Shell 祖先且带 stream-json）仍能正确识别
	sdkEnv := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 200, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StartedAt: before, IsGUI: true, GUIKnown: true},
				{PID: 201, ParentPID: 200, Name: "claude.exe", ExePath: `C:\Users\demo\.local\bin\claude.exe`, StdoutPipe: true, CmdLine: `claude --output-format stream-json --input-format stream-json`, StartedAt: before, IsGUI: false, GUIKnown: true},
			}
		}),
		Now: func() time.Time { return changedAt },
	}
	sdkPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "claude",
		AgentName:  "Claude Code",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindAccount,
		ChangedAt:  changedAt,
	}, sdkEnv)
	if _, ok := findClientByID(sdkPlan, "claude_ext_vscode"); !ok {
		t.Fatalf("expected true non-interactive SDK stream worker to be detected, got %+v", sdkPlan.Clients)
	}
}

func TestEvaluateClientReloadWSLDoesNotTargetWindowsWorkersOrDesktop(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	before := changedAt.Add(-10 * time.Minute)

	winProcs := []ProcessRecord{
		{PID: 100, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StartedAt: before, IsGUI: true, GUIKnown: true},
		{PID: 101, ParentPID: 100, Name: "codex.exe", ExePath: `C:\Users\demo\.vscode\extensions\openai.chatgpt-26.1123.91003\bin\windows-x86_64\codex.exe`, StdoutPipe: true, CmdLine: `"codex.exe" app-server`, StartedAt: before},
		{PID: 102, ParentPID: 100, Name: "claude.exe", ExePath: `C:\Users\demo\.vscode\extensions\anthropic.claude-code-2.1.318\resources\native-binary\claude.exe`, StdoutPipe: true, CmdLine: "claude --output-format stream-json", StartedAt: before},
		{PID: 103, Name: "chatgpt.exe", ExePath: `C:\Program Files\WindowsApps\OpenAI.Codex_26.1120.6357.0_x64__2p2nqsd0c76g0\app\ChatGPT.exe`, StartedAt: before, IsGUI: true, GUIKnown: true},
	}
	env := ClientReloadEnv{
		ListProcesses:      reloadTestProcesses(func() []ProcessRecord { return winProcs }),
		DetectIDEExtension: reloadTestExtension(func(_, _ string) bool { return true }),
		Now:                func() time.Time { return changedAt },
	}

	wslCodex := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "codex",
		AgentName:  "Codex CLI",
		Env:        testWSLEnv(),
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, env)
	if len(wslCodex.Clients) != 0 {
		t.Fatalf("WSL codex change must NOT select Windows extension workers or ChatGPT Desktop, got %+v", wslCodex.Clients)
	}

	wslClaude := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:          "claude",
		AgentName:        "Claude Code",
		Env:              testWSLEnv(),
		ChangeKind:       ChangeKindAccount,
		ChangedAt:        changedAt,
		ConfigRemovedEnv: true,
	}, env)
	if len(wslClaude.Clients) != 0 {
		t.Fatalf("WSL claude change must NOT select Windows extension workers or CLI, got %+v", wslClaude.Clients)
	}
}

func TestEvaluateClientReloadMergedPlanRecheckPreservesStillRunningClients(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	before := changedAt.Add(-10 * time.Minute)

	env := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 1001, Name: "chatgpt.exe", ExePath: `C:\Program Files\WindowsApps\OpenAI.Codex_26.1120.6357.0_x64__2p2nqsd0c76g0\app\ChatGPT.exe`, StartedAt: before, IsGUI: true, GUIKnown: true, PackageFamilyName: "OpenAI.Codex_2p2nqsd0c76g0"},
				{PID: 1002, Name: "claude.exe", ExePath: `C:\Users\demo\AppData\Local\AnthropicClaude\app-0.9.1\Claude.exe`, StartedAt: before, IsGUI: true, GUIKnown: true},
			}
		}),
		Now: func() time.Time { return changedAt },
	}

	p1 := EvaluateClientReloadWithEnv(ClientReloadRequest{AgentID: "codex", Env: testWinEnv(), ChangeKind: ChangeKindMCP, ChangedAt: changedAt}, env)
	p2 := EvaluateClientReloadWithEnv(ClientReloadRequest{AgentID: "claude_desktop", Env: testWinEnv(), ChangeKind: ChangeKindMCP, ChangedAt: changedAt}, env)
	merged := MergeClientReloadPlans("MCP", testWinEnv(), ChangeKindMCP, changedAt, p1, p2)
	if len(merged.Clients) != 2 {
		t.Fatalf("initial merged clients = %d, want 2", len(merged.Clients))
	}

	// 复检 merged.Request()（AgentID=="multi"）必须完整重评所有子请求，绝不能返回空列表误标为全部已解决
	rechecked := EvaluateClientReloadWithEnv(merged.Request(), env)
	if len(rechecked.Clients) != 2 || !rechecked.ShouldPromptModal() {
		t.Fatalf("merged plan recheck lost still-running clients: initial=%d rechecked=%d (%+v)", len(merged.Clients), len(rechecked.Clients), rechecked.Clients)
	}
}

func TestInferChangeKindForProfileSwitchAndCredentialFiles(t *testing.T) {
	before := &OAuthAccount{Active: true, Account: "a@example.com", Fingerprint: "fp-1"}
	after := &OAuthAccount{Active: true, Account: "b@example.com", Fingerprint: "fp-2"}
	if got := InferChangeKindForProfileSwitch("claude", []string{`C:\Users\demo\.claude\settings.json`}, before, after); got != ChangeKindAccount {
		t.Fatalf("InferChangeKindForProfileSwitch on OAuth diff = %q, want %q", got, ChangeKindAccount)
	}
	if got := InferChangeKindForProfileSwitch("claude", []string{`C:\Users\demo\.claude\.credentials.json`}, nil, nil); got != ChangeKindAccount {
		t.Fatalf("InferChangeKindForProfileSwitch on .credentials.json = %q, want %q", got, ChangeKindAccount)
	}
	if got := InferChangeKindForProfileSwitch("kiro", []string{`C:\Users\demo\.aws\sso\cache\kiro-auth-token.json`}, nil, nil); got != ChangeKindAccount {
		t.Fatalf("InferChangeKindForProfileSwitch on kiro-auth-token.json = %q, want %q", got, ChangeKindAccount)
	}

	// 即便仅传入 ChangeKindConfig，只要 WrittenPaths 含 .credentials.json 或 kiro-auth-token.json 也必须检出
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	beforeStart := changedAt.Add(-5 * time.Minute)
	env := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 500, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StartedAt: beforeStart, IsGUI: true, GUIKnown: true},
				{PID: 501, ParentPID: 500, Name: "claude.exe", ExePath: `C:\Users\demo\.vscode\extensions\anthropic.claude-code-2.1.318\resources\native-binary\claude.exe`, StdoutPipe: true, CmdLine: "claude --output-format stream-json", StartedAt: beforeStart},
				{PID: 600, Name: "kiro.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Kiro\Kiro.exe`, StartedAt: beforeStart, IsGUI: true, GUIKnown: true},
			}
		}),
		Now: func() time.Time { return changedAt },
	}
	clPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:      "claude",
		Env:          testWinEnv(),
		ChangeKind:   ChangeKindConfig,
		ChangedAt:    changedAt,
		WrittenPaths: []string{`C:\Users\demo\.claude\.credentials.json`},
	}, env)
	if !clPlan.ShouldPromptModal() {
		t.Fatalf("Claude profile restoring .credentials.json must prompt reload even with ConfigRemovedEnv=false")
	}
	kiroPlan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:      "kiro",
		Env:          testWinEnv(),
		ChangeKind:   ChangeKindConfig,
		ChangedAt:    changedAt,
		WrittenPaths: []string{`C:\Users\demo\.aws\sso\cache\kiro-auth-token.json`},
	}, env)
	if !kiroPlan.ShouldPromptModal() {
		t.Fatalf("Kiro profile restoring kiro-auth-token.json must mark kiro_ide required")
	}
}

func TestApplyQuickstartClaudeAuthModeSwitchSetsClaudeRemovedEnv(t *testing.T) {
	home := t.TempDir()
	snapDir := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initial := `{"env":{"ANTHROPIC_BASE_URL":"https://relay.example/v1","ANTHROPIC_AUTH_TOKEN":"sk-old-token"}}`
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID:         "claude",
		Env:              env,
		BaseURL:          "https://relay.example/v1",
		APIKey:           "sk-new-api-key",
		ClaudeAuthMode:   "api_key",
		SyncVSCodePlugin: false,
	}, snapDir, 5)
	if err != nil {
		t.Fatalf("ApplyQuickstartConfig failed: %v", err)
	}
	if !res.ClaudeRemovedEnv {
		t.Fatalf("expected res.ClaudeRemovedEnv=true when switching auth_token -> api_key (removes ANTHROPIC_AUTH_TOKEN)")
	}

	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	beforeStart := changedAt.Add(-5 * time.Minute)
	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:          "claude",
		Env:              env,
		ChangeKind:       ChangeKindConfig,
		ChangedAt:        changedAt,
		WrittenPaths:     res.WrittenPaths,
		ConfigRemovedEnv: res.ClaudeRemovedEnv,
		SyncVSCodePlugin: false,
	}, ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 700, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StartedAt: beforeStart, IsGUI: true, GUIKnown: true},
				{PID: 701, ParentPID: 700, Name: "claude.exe", ExePath: `C:\Users\demo\.vscode\extensions\anthropic.claude-code-2.1.318\resources\native-binary\claude.exe`, StdoutPipe: true, CmdLine: "claude --output-format stream-json", StartedAt: beforeStart},
			}
		}),
		Now: func() time.Time { return changedAt },
	})
	if !plan.ShouldPromptModal() {
		t.Fatalf("quickstart Claude auth switch removing ANTHROPIC_AUTH_TOKEN must trigger reload prompt even when SyncVSCodePlugin=false")
	}
}

func TestEvaluateClientReloadIDEWindowReloadClearsStaleWhileMainProcessLives(t *testing.T) {
	changedAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	oldMainStart := changedAt.Add(-2 * time.Hour)
	newRendererStart := changedAt.Add(8 * time.Second)

	// VS Code 执行 Developer: Reload Window 后主进程 300 依然长期存活，但子窗口/扩展宿主进程 305 已在变更后重建
	env := ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 300, ParentPID: 1, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StartedAt: oldMainStart, IsGUI: true, GUIKnown: true},
				{PID: 305, ParentPID: 300, Name: "code.exe", ExePath: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`, StdoutPipe: true, CmdLine: `Code.exe --type=renderer`, StartedAt: newRendererStart},
			}
		}),
		DetectIDEExtension: reloadTestExtension(func(ideID, extPrefix string) bool {
			return ideID == "vscode" && extPrefix == "openai.chatgpt-"
		}),
		Now: func() time.Time { return changedAt.Add(10 * time.Second) },
	}
	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "codex",
		Env:        testWinEnv(),
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, env)
	hostCl, ok := findClientByID(plan, "codex_ext_host_vscode")
	if !ok {
		t.Fatalf("expected codex_ext_host_vscode present in snapshot, got %+v", plan.Clients)
	}
	if hostCl.Stale || plan.ShouldPromptModal() {
		t.Fatalf("reloaded VS Code renderer started after change must clear Stale even while main Code.exe lives: %+v", hostCl)
	}
}

func reloadTestProcesses(fn func() []ProcessRecord) func(envscan.Environment) ([]ProcessRecord, error) {
	return func(envscan.Environment) ([]ProcessRecord, error) { return fn(), nil }
}
func reloadTestDaemon(fn func(envscan.Environment) *DaemonPIDRecord) func(ClientReloadRequest, []ProcessRecord) (*DaemonPIDRecord, error) {
	return func(req ClientReloadRequest, _ []ProcessRecord) (*DaemonPIDRecord, error) { return fn(req.Env), nil }
}
func reloadTestExtension(fn func(string, string) bool) func(envscan.Environment, string, string) bool {
	return func(_ envscan.Environment, ide, prefix string) bool { return fn(ide, prefix) }
}
