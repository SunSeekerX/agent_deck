package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
)

func TestBuiltinCatalogZeroHybridSplitInvariants(t *testing.T) {
	t.Parallel()
	pairs := []struct {
		desktopID   string
		desktopCat  string
		desktopKind InstallKind
		cliID       string
	}{
		{"kiro", "IDE", InstallKindIDE, "kiro_cli"},
		{"cursor", "IDE", InstallKindIDE, "cursor_cli"},
		{"antigravity", "IDE", InstallKindIDE, "antigravity_cli"},
		{"codex_desktop", "Desktop", InstallKindDesktop, "codex"},
		{"opencode_desktop", "Desktop", InstallKindDesktop, "opencode"},
		{"goose_desktop", "Desktop", InstallKindDesktop, "goose"},
		{"zcode", "Desktop", InstallKindDesktop, "zcode_cli"},
		{"openclaw_desktop", "Desktop", InstallKindDesktop, "openclaw"},
		{"trae", "IDE", InstallKindIDE, "trae_cli"},
		{"qoder", "IDE", InstallKindIDE, "qoder_cli"},
		{"warp", "Desktop", InstallKindDesktop, "warp_cli"},
		{"mimo_desktop", "Desktop", InstallKindDesktop, "mimo_code"},
		{"zeroclaw_desktop", "Desktop", InstallKindDesktop, "zeroclaw"},
		{"lobehub", "Desktop", InstallKindDesktop, "lobehub_cli"},
	}

	for _, pair := range pairs {
		desk, ok := FindSpec(pair.desktopID)
		if !ok {
			t.Fatalf("missing split desktop/IDE spec %q", pair.desktopID)
		}
		if desk.Category != pair.desktopCat {
			t.Fatalf("%s category = %q, want %q", pair.desktopID, desk.Category, pair.desktopCat)
		}
		if desk.CLICommand != "" {
			t.Fatalf("%s must have empty CLICommand after split, got %q", pair.desktopID, desk.CLICommand)
		}
		if got := classifyInstallKind(desk, true, true); got != pair.desktopKind {
			t.Fatalf("%s classifyInstallKind = %q, want %q (must never emit hybrid)", pair.desktopID, got, pair.desktopKind)
		}
		if _, ok := contract.DefaultRegistry.Get(pair.desktopID); !ok {
			t.Fatalf("missing registered driver for %q", pair.desktopID)
		}

		cli, ok := FindSpec(pair.cliID)
		if !ok {
			t.Fatalf("missing split CLI spec %q", pair.cliID)
		}
		if cli.Category != "CLI" {
			t.Fatalf("%s category = %q, want CLI", pair.cliID, cli.Category)
		}
		if cli.CLICommand == "" {
			t.Fatalf("%s must define CLICommand", pair.cliID)
		}
		if got := classifyInstallKind(cli, true, true); got != InstallKindCLI {
			t.Fatalf("%s classifyInstallKind = %q, want cli (must never emit hybrid)", pair.cliID, got)
		}
		if _, ok := contract.DefaultRegistry.Get(pair.cliID); !ok {
			t.Fatalf("missing registered driver for %q", pair.cliID)
		}
	}

	extPairs := []struct {
		extID string
		cliID string
	}{
		{"cline", "cline_cli"},
		{"kilocode", "kilo_cli"},
		{"amp_ext", "amp"},
		{"augment", "auggie"},
	}
	for _, pair := range extPairs {
		ext, ok := FindSpec(pair.extID)
		if !ok {
			t.Fatalf("missing split extension spec %q", pair.extID)
		}
		if ext.Category != "Extension" || ext.CLICommand != "" {
			t.Fatalf("%s must be pure Extension with empty CLICommand, got cat=%q cli=%q", pair.extID, ext.Category, ext.CLICommand)
		}
		if got := classifyInstallKind(ext, true, true); got != InstallKindExtension {
			t.Fatalf("%s classifyInstallKind = %q, want extension", pair.extID, got)
		}
		cli, ok := FindSpec(pair.cliID)
		if !ok {
			t.Fatalf("missing split CLI spec %q", pair.cliID)
		}
		if cli.Category != "CLI" || cli.CLICommand == "" {
			t.Fatalf("%s must be CLI with non-empty CLICommand, got cat=%q cli=%q", pair.cliID, cli.Category, cli.CLICommand)
		}
		if got := classifyInstallKind(cli, true, true); got != InstallKindCLI {
			t.Fatalf("%s classifyInstallKind = %q, want cli", pair.cliID, got)
		}
	}

	for _, spec := range Catalog() {
		if got := classifyInstallKind(spec, true, true); got == InstallKindHybrid {
			t.Fatalf("builtin spec %q still classifies as InstallKindHybrid", spec.ID)
		}
	}
}

func TestSplitAgentsSharedConfigIsolationAndWSL(t *testing.T) {
	home := t.TempDir()
	xdgCfg := filepath.Join(home, ".config")
	xdgData := filepath.Join(home, ".local", "share")

	// 写入跨形态共享配置文件（模拟仅有共享文件但未安装对应桌面软件或 CLI）
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(".codex/config.toml", "model = \"gpt-5.4\"\n")
	writeFile(".config/opencode/opencode.jsonc", `{"model":"openai/gpt-5.4"}`)
	writeFile(".kiro/settings/mcp.json", `{"mcpServers":{}}`)
	writeFile(".cursor/mcp.json", `{"mcpServers":{}}`)
	writeFile(".gemini/config/config.json", `{"gateway":{"enabled":false}}`)
	writeFile(".openclaw/openclaw.json", `{"model":"claude-sonnet-4-5"}`)
	writeFile(".zcode/v2/provider_config.json", `{"providers":{}}`)
	writeFile(".config/goose/config.yaml", "GOOSE_PROVIDER: openai\n")
	writeFile(".trae/mcp.json", `{"mcpServers":{}}`)
	writeFile(".qoder/settings.json", `{"model":"gpt-5.4"}`)
	writeFile(".warp/.mcp.json", `{"mcpServers":{}}`)
	writeFile(".config/mimocode/mimocode.jsonc", `{"model":"relay/claude-sonnet-4-5"}`)
	writeFile(".zeroclaw/config.toml", "default_model = \"gpt-5.4\"\n")
	writeFile(".config/kilo/kilo.json", `{"model":"relay/claude-sonnet-4-5"}`)
	writeFile(".config/amp/settings.json", `{"amp.mcpServers":{}}`)
	writeFile(".augment/settings.json", `{"mcpServers":{}}`)
	writeFile(".cline/data/settings/providers.json", `{"version":1}`)

	// 同时在 WSL ~/.local/bin 放入真实 kiro-cli、agy、agent（cursor-agent 别名）
	writeFile(".local/bin/kiro-cli", "#!/bin/sh\necho kiro-cli 3.3.0\n")
	writeFile(".local/bin/agy", "#!/bin/sh\necho 1.5.25\n")
	writeFile(".local/bin/agent", "#!/bin/sh\necho 2026.08.11-e8db854\n")

	wslEnv := envscan.Environment{
		ID:           "wsl:ubuntu-24.04:tester",
		Kind:         envscan.KindWSL,
		Distro:       "Ubuntu-24.04",
		Label:        "WSL Test",
		HomeDir:      home,
		XDGConfigDir: xdgCfg,
		XDGDataDir:   xdgData,
		Available:    true,
	}
	invalidateWSLCLIIndexCache()
	InvalidateWSLEnvCache()
	defer func() {
		invalidateWSLCLIIndexCache()
		InvalidateWSLEnvCache()
	}()
	wslEnvCacheMu.Lock()
	wslEnvCache[wslEnv.ID+"|"+filepath.Clean(wslEnv.HomeDir)] = cachedWSLEnv{vars: map[string]string{}, fetchedAt: time.Now()}
	wslEnvCacheMu.Unlock()

	discovered := DiscoverAll([]envscan.Environment{wslEnv}, nil, nil)
	byID := make(map[string]DiscoveredAgent, len(discovered))
	for _, ag := range discovered {
		byID[ag.Spec.ID] = ag
	}

	// WSL 环境下所有 IDE/Desktop 绝不可因为共享配置文件被误判已安装
	for _, deskID := range []string{
		"kiro", "cursor", "antigravity", "codex_desktop", "opencode_desktop", "goose_desktop", "zcode", "openclaw_desktop",
		"trae", "qoder", "warp", "mimo_desktop", "zeroclaw_desktop", "lobehub",
	} {
		if byID[deskID].Installed {
			t.Fatalf("desktop/IDE %q must NOT be marked installed in WSL from shared dotfiles", deskID)
		}
	}

	// WSL 环境下共享 CLI 配置绝不可把纯 VS Code 扩展误判已安装
	for _, extID := range []string{"cline", "kilocode", "amp_ext", "augment"} {
		if byID[extID].Installed {
			t.Fatalf("extension %q must NOT be marked installed in WSL from CLI/shared dotfiles", extID)
		}
	}

	// 仅有共享配置且无对应 CLI 可执行文件时，CLI 兄弟绝不可被误判已安装
	for _, cliID := range []string{
		"codex", "opencode", "openclaw", "goose", "zcode_cli",
		"trae_cli", "qoder_cli", "mimo_code", "zeroclaw", "kilo_cli", "amp", "auggie",
	} {
		if byID[cliID].Installed {
			t.Fatalf("CLI %q must NOT be marked installed solely from shared dotfiles without CLI binary", cliID)
		}
	}

	// kiro_cli / antigravity_cli / cursor_cli（经由 alias "agent"）应准确检出为纯 CLI
	for _, cliID := range []string{"kiro_cli", "antigravity_cli", "cursor_cli"} {
		ag := byID[cliID]
		if !ag.Installed || !ag.HasCLI || ag.HasDesktopApp || ag.InstallKind != InstallKindCLI {
			t.Fatalf("expected %q installed as pure CLI in WSL, got installed=%v hasCLI=%v hasDesktop=%v kind=%q cliPath=%q",
				cliID, ag.Installed, ag.HasCLI, ag.HasDesktopApp, ag.InstallKind, ag.CLIPath)
		}
	}

	// 单独验证：仅存在 Antigravity IDE 目录 ~/.gemini/antigravity（无 antigravity-cli 目录与 agy 可执行文件）时，绝不可误判 antigravity_cli 已安装
	ideOnlyHome := t.TempDir()
	ideDir := filepath.Join(ideOnlyHome, ".gemini", "antigravity")
	if err := os.MkdirAll(ideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ideDir, "state.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ideOnlyEnv := envscan.Environment{
		ID:           "wsl:ubuntu-24.04:ideonly",
		Kind:         envscan.KindWSL,
		Distro:       "Ubuntu-24.04",
		Label:        "WSL IDE Only",
		HomeDir:      ideOnlyHome,
		XDGConfigDir: filepath.Join(ideOnlyHome, ".config"),
		XDGDataDir:   filepath.Join(ideOnlyHome, ".local", "share"),
		Available:    true,
	}
	wslEnvCacheMu.Lock()
	wslEnvCache[ideOnlyEnv.ID+"|"+filepath.Clean(ideOnlyEnv.HomeDir)] = cachedWSLEnv{vars: map[string]string{}, fetchedAt: time.Now()}
	wslEnvCacheMu.Unlock()
	ideOnlyDiscovered := DiscoverAll([]envscan.Environment{ideOnlyEnv}, nil, nil)
	for _, ag := range ideOnlyDiscovered {
		if ag.Spec.ID == "antigravity_cli" && ag.Installed {
			t.Fatalf("antigravity_cli must NOT be marked installed solely from IDE directory ~/.gemini/antigravity")
		}
	}
}

func TestSplitVersionTracksKiroAndCursorCLI(t *testing.T) {
	ClearLatestVersionCache()
	defer ClearLatestVersionCache()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kiro/ide":
			_, _ = w.Write([]byte(`{"currentRelease":"1.6.8"}`))
		case "/kiro/cli":
			_, _ = w.Write([]byte(`{"version":"3.8.2"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Kiro IDE 仅走 kiro_ide 清单（1.6.8），不会误比 Kiro CLI 3.8.2
	kiroIDESpec, _ := FindSpec("kiro")
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: t.TempDir()}
	kiroIDE := DiscoveredAgent{
		Key:           "windows:kiro",
		Spec:          kiroIDESpec,
		Env:           winEnv,
		Installed:     true,
		InstallKind:   InstallKindIDE,
		HasDesktopApp: true,
		AppVersion:    "1.6.8",
	}
	res := CheckAgentVersions(context.Background(), []DiscoveredAgent{kiroIDE}, VersionCheckOptions{
		ForceRemote: true,
		HTTPClient:  srv.Client(),
		TestEndpoints: map[string]string{
			"kiro_ide": srv.URL + "/kiro/ide",
			"kiro_cli": srv.URL + "/kiro/cli",
		},
	})
	ideVer := res["windows:kiro"]
	if ideVer.InstalledVersion != "1.6.8" || ideVer.LatestVersion != "1.6.8" || ideVer.HasUpdate {
		t.Fatalf("kiro IDE version mismatch (must track 1.6.8 IDE, not 3.8.2 CLI): %+v", ideVer)
	}

	// Kiro CLI 独立查询 kiro_cli 清单（3.8.2）
	rec, err := fetchOfficialLatestVersion(context.Background(), srv.Client(), "kiro_cli", false, false, map[string]string{
		"kiro_ide": srv.URL + "/kiro/ide",
		"kiro_cli": srv.URL + "/kiro/cli",
	})
	if err != nil || rec.Version != "3.8.2" {
		t.Fatalf("expected kiro_cli latest 3.8.2, got %+v err=%v", rec, err)
	}

	// Cursor CLI CalVer 提取与认证探测
	if got := ExtractAgentSemVer("2026.08.11-e8db854"); got != "2026.08.11" {
		t.Fatalf("ExtractAgentSemVer(cursor-agent CalVer) = %q, want 2026.08.11", got)
	}
	cursorCLISpec, _ := FindSpec("cursor_cli")
	cursorCLIAg := DiscoveredAgent{
		Key:         "windows:cursor_cli",
		Spec:        cursorCLISpec,
		Env:         winEnv,
		Installed:   true,
		InstallKind: InstallKindCLI,
		HasCLI:      true,
		CLIPath:     `C:\Users\demo\AppData\Local\cursor-agent\cursor-agent.ps1`,
	}
	if ch := DetectInstallChannel(cursorCLIAg); ch != "native" {
		t.Fatalf("DetectInstallChannel(cursor_cli) = %q, want native", ch)
	}
	opts := BuildAgentUpdateOptions(cursorCLIAg, "native")
	if len(opts) == 0 || !strings.Contains(opts[0].Command, "cursor-agent update") {
		t.Fatalf("expected cursor-agent update recommended option, got %+v", opts)
	}
	auth := detectEndpointAuthWithEnv(cursorCLIAg, func(k string) string {
		switch k {
		case "CURSOR_API_KEY":
			return "key_cursor_test_123456"
		case "CURSOR_API_ENDPOINT":
			return "https://relay.example.com/cursor"
		default:
			return ""
		}
	})
	if auth.Kind != AuthKindRelay || !auth.KeyPresent || auth.EffectiveEndpoint != "https://relay.example.com/cursor" {
		t.Fatalf("unexpected cursor_cli relay auth: %+v", auth)
	}
}

func TestDesktopReloadDoesNotKillSameNameCLISession(t *testing.T) {
	t.Parallel()
	changedAt := time.Now()
	startedBefore := changedAt.Add(-time.Minute)
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: t.TempDir()}

	cases := []struct {
		agentID    string
		exeName    string
		desktopExe string
		cliExe     string
	}{
		{"opencode_desktop", "opencode.exe", `C:\Users\ssx\AppData\Local\Programs\OpenCode\OpenCode.exe`, `C:\Users\ssx\.opencode\bin\opencode.exe`},
		{"goose_desktop", "goose.exe", `C:\Users\ssx\AppData\Local\Programs\Goose\Goose.exe`, `C:\Users\ssx\.local\bin\goose.exe`},
		{"openclaw_desktop", "openclaw.exe", `C:\Users\ssx\AppData\Local\Programs\OpenClaw\OpenClaw.exe`, `C:\Users\ssx\AppData\Roaming\npm\openclaw.exe`},
		{"zcode", "zcode.exe", `C:\Users\ssx\AppData\Local\Programs\ZCode\ZCode.exe`, `C:\Users\ssx\AppData\Roaming\npm\zcode.exe`},
		{"codex_desktop", "codex.exe", `C:\Program Files\WindowsApps\OpenAI.Codex_1.0\Codex.exe`, `C:\Users\ssx\AppData\Roaming\npm\codex.exe`},
		{"claude_desktop", "claude.exe", `C:\Users\ssx\AppData\Local\AnthropicClaude\Claude.exe`, `C:\Users\ssx\.local\bin\claude.exe`},
		{"mimo_desktop", "mimo.exe", `C:\Users\ssx\AppData\Local\Programs\MiMo\MiMo.exe`, `C:\Users\ssx\AppData\Roaming\npm\mimo.exe`},
		{"zeroclaw_desktop", "zeroclaw.exe", `C:\Users\ssx\AppData\Local\Programs\ZeroClaw\ZeroClaw.exe`, `C:\Users\ssx\.local\bin\zeroclaw.exe`},
	}

	for _, tc := range cases {
		// 1) 仅有同名控制台 CLI 与未知子系统进程时，桌面端重载绝不可产出任何可终止重启项
		cliOnlyProcs := []ProcessRecord{
			{PID: 1001, Name: tc.exeName, ExePath: tc.cliExe, GUIKnown: true, IsGUI: false, StartedAt: startedBefore},
			{PID: 1002, Name: tc.exeName, ExePath: "", GUIKnown: false, IsGUI: false, StartedAt: startedBefore},
			{PID: 1003, Name: tc.exeName, ExePath: tc.desktopExe, GUIKnown: false, StartedAt: startedBefore},
			{PID: 1004, Name: tc.exeName, ExePath: tc.desktopExe, GUIKnown: true, IsGUI: false, StartedAt: startedBefore},
		}
		planCLIOnly := EvaluateClientReloadWithEnv(ClientReloadRequest{
			AgentID:    tc.agentID,
			Env:        winEnv,
			ChangeKind: ChangeKindConfig,
			ChangedAt:  changedAt,
		}, ClientReloadEnv{
			ListProcesses: func(envscan.Environment) ([]ProcessRecord, error) { return cliOnlyProcs, nil },
			Now:           func() time.Time { return changedAt },
		})
		for _, cl := range planCLIOnly.Clients {
			if cl.ActionMode == ActionRestartApp || cl.CanRestartApp || cl.CanKillOnly || cl.Kind == ClientKindDesktopApp {
				t.Fatalf("%s must NOT classify console/unknown same-name CLI processes as desktop restart targets: %+v", tc.agentID, cl)
			}
		}
		if tc.agentID != "codex_desktop" && len(planCLIOnly.Clients) != 0 {
			t.Fatalf("%s expected zero reload entries when only console CLI is running, got %+v", tc.agentID, planCLIOnly.Clients)
		}

		// 2) 同时存在桌面 GUI 与同名 CLI 时，仅桌面 GUI PID 被纳入 ActionRestartApp
		mixedProcs := []ProcessRecord{
			{PID: 2001, Name: tc.exeName, ExePath: tc.desktopExe, GUIKnown: true, IsGUI: true, StartedAt: startedBefore},
			{PID: 2002, Name: tc.exeName, ExePath: tc.cliExe, GUIKnown: true, IsGUI: false, StartedAt: startedBefore},
			{PID: 2003, Name: tc.exeName, ExePath: "", GUIKnown: false, IsGUI: false, StartedAt: startedBefore},
			{PID: 2004, Name: tc.exeName, ExePath: tc.desktopExe, GUIKnown: false, StartedAt: startedBefore},
		}
		planMixed := EvaluateClientReloadWithEnv(ClientReloadRequest{
			AgentID:    tc.agentID,
			Env:        winEnv,
			ChangeKind: ChangeKindConfig,
			ChangedAt:  changedAt,
		}, ClientReloadEnv{
			ListProcesses: func(envscan.Environment) ([]ProcessRecord, error) { return mixedProcs, nil },
			Now:           func() time.Time { return changedAt },
		})
		var restartClients []AffectedRunningClient
		for _, cl := range planMixed.Clients {
			if cl.ActionMode == ActionRestartApp || cl.CanKillOnly || cl.Kind == ClientKindDesktopApp {
				restartClients = append(restartClients, cl)
			}
		}
		if len(restartClients) != 1 {
			t.Fatalf("%s expected exactly 1 ActionRestartApp desktop client, got %+v (all=%+v)", tc.agentID, restartClients, planMixed.Clients)
		}
		if len(restartClients[0].PIDs) != 1 || restartClients[0].PIDs[0] != 2001 {
			t.Fatalf("%s desktop restart PIDs = %v, want only GUI PID [2001]", tc.agentID, restartClients[0].PIDs)
		}
		if tc.agentID != "codex_desktop" {
			spec, _ := FindSpec(tc.agentID)
			generic := detectGenericAgentClients(spec, ClientReloadRequest{Env: winEnv}, changedAt, mixedProcs)
			if len(generic) != 1 || len(generic[0].PIDs) != 1 || generic[0].PIDs[0] != 2001 {
				t.Fatalf("%s generic reload must only include the confirmed GUI process: %+v", tc.agentID, generic)
			}
		}
	}
}

func TestCursorCLIRunningNodeProcessDetection(t *testing.T) {
	t.Parallel()
	cursorNode := `C:\Users\ssx\AppData\Local\cursor-agent\versions\2026.08.11-e8db854\node.exe`
	normalNode := `C:\Program Files\nodejs\node.exe`
	if !isCursorCLIExePath(cursorNode) {
		t.Fatalf("expected isCursorCLIExePath(%q) = true", cursorNode)
	}
	if isCursorCLIExePath(normalNode) {
		t.Fatalf("expected isCursorCLIExePath(%q) = false", normalNode)
	}

	changedAt := time.Now()
	startedBefore := changedAt.Add(-time.Minute)
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: t.TempDir()}
	procs := []ProcessRecord{
		{PID: 3001, Name: "node.exe", ExePath: cursorNode, GUIKnown: true, IsGUI: false, StartedAt: startedBefore},
		{PID: 3002, Name: "node.exe", ExePath: normalNode, GUIKnown: true, IsGUI: false, StartedAt: startedBefore},
	}
	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{
		AgentID:    "cursor_cli",
		Env:        winEnv,
		ChangeKind: ChangeKindConfig,
		ChangedAt:  changedAt,
	}, ClientReloadEnv{
		ListProcesses: func(envscan.Environment) ([]ProcessRecord, error) { return procs, nil },
		Now:           func() time.Time { return changedAt },
	})
	if len(plan.Clients) != 1 || plan.Clients[0].Kind != ClientKindCLISession || len(plan.Clients[0].PIDs) != 1 || plan.Clients[0].PIDs[0] != 3001 {
		t.Fatalf("expected cursor_cli reload to detect only cursor-agent node.exe PID [3001], got %+v", plan.Clients)
	}
}

func TestSplitQuickstartTargetsReturnOwnTargetIDAndReloadHint(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := envscan.Environment{
		ID:           "windows",
		Kind:         envscan.KindWindows,
		HomeDir:      home,
		AppDataDir:   filepath.Join(home, "AppData", "Roaming"),
		XDGConfigDir: filepath.Join(home, ".config"),
		XDGDataDir:   filepath.Join(home, ".local", "share"),
	}
	snapDir := filepath.Join(t.TempDir(), "snaps")

	// Antigravity Quickstart 无论入参是旧 ID "antigravity" 还是新 ID "antigravity_cli"，均归属 antigravity_cli 而非 IDE
	for _, inID := range []string{"antigravity", "antigravity_cli"} {
		res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID: inID,
			Env:      env,
			BaseURL:  "https://relay.example.com",
			APIKey:   "sk-agy-test",
			Model:    "gemini-2.5-pro",
		}, snapDir, 5)
		if err != nil {
			t.Fatalf("ApplyQuickstartConfig(%s) failed: %v", inID, err)
		}
		if res.TargetID != "antigravity_cli" {
			t.Fatalf("ApplyQuickstartConfig(%s) TargetID = %q, want antigravity_cli", inID, res.TargetID)
		}
		if sp, ok := FindSpec("antigravity_cli"); ok && res.ReloadHint != localizedReloadHint(sp) {
			t.Fatalf("ApplyQuickstartConfig(%s) ReloadHint = %q, want CLI hint %q", inID, res.ReloadHint, localizedReloadHint(sp))
		}
	}

	// 其他拆分目标保留各自独立 TargetID 与重载提示
	for _, targetID := range []string{"opencode_desktop", "goose_desktop", "openclaw_desktop", "zcode_cli"} {
		res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID:   targetID,
			Env:        env,
			ProviderID: "relay",
			BaseURL:    "https://relay.example.com/v1",
			APIKey:     "sk-split-test",
			Model:      "claude-sonnet-4-5",
		}, snapDir, 5)
		if err != nil {
			t.Fatalf("ApplyQuickstartConfig(%s) failed: %v", targetID, err)
		}
		if res.TargetID != targetID {
			t.Fatalf("ApplyQuickstartConfig(%s) TargetID = %q, want %q", targetID, res.TargetID, targetID)
		}
		if sp, ok := FindSpec(targetID); ok && res.ReloadHint != localizedReloadHint(sp) {
			t.Fatalf("ApplyQuickstartConfig(%s) ReloadHint = %q, want %q", targetID, res.ReloadHint, localizedReloadHint(sp))
		}
	}
}
