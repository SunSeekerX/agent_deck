package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/env"
)

func TestQuickstartCodexWindowKeepClearAndSwitch(t *testing.T) {
	home, snaps := t.TempDir(), t.TempDir()
	path := filepath.Join(home, ".codex", "config.toml")
	req := QuickstartApplyRequest{TargetID: "codex", Env: envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home},
		APIKey: "fixture", BaseURL: "https://relay.example/a/v1", CodexContextWindow: "872K"}
	apply := func(want string) {
		t.Helper()
		if _, err := ApplyQuickstartConfig(req, snaps, 5); err != nil {
			t.Fatal(err)
		}
		raw := mustReadFile(t, path)
		if want == "" && strings.Contains(raw, "model_context_window") || want != "" && !strings.Contains(raw, "model_context_window = "+want) {
			t.Fatalf("expected window %q in %s", want, raw)
		}
	}
	apply("872000")
	req.CodexContextWindow, req.APIKey = "", "rotated"
	apply("872000")
	req.CodexContextWindowEdited = true
	apply("")
	req.CodexContextWindow = "1M"
	apply("1000000")
	req.BaseURL, req.CodexContextWindow, req.CodexContextWindowEdited = "https://relay.example/b/v1", "", false
	apply("")
}

func TestApplyQuickstartClaudeWithVSCodePluginSync(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{
		ID:      "windows:local",
		Kind:    envscan.KindWindows,
		HomeDir: home,
	}
	// 预先写入含用户自定义 hooks 的旧配置，确保不丢字段
	settingsPath := filepath.Join(home, ".claude", "settings.json")
	mustWriteFile(t, settingsPath, `{"permissions":{"allow":["Bash(git status)"]}}`)

	res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID:         "claude",
		Env:              env,
		BaseURL:          "https://nexus.itssx.com/api/common/",
		APIKey:           "sk-test-claude-123",
		Model:            "claude-sonnet-4-5-20250929",
		FastModel:        "claude-haiku-4-5-20251001",
		SyncVSCodePlugin: true,
		DisableClaude1M:  true,
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyQuickstartConfig(claude) 失败: %v", err)
	}
	if len(res.WrittenPaths) != 2 || len(res.RollbackFiles) != 2 {
		t.Fatalf("应写入 settings.json 和 config.json 两份文件，实际: %+v", res)
	}

	raw := mustReadFile(t, settingsPath)
	for _, want := range []string{
		`"permissions"`,
		`"ANTHROPIC_BASE_URL": "https://nexus.itssx.com/api/common"`,
		`"ANTHROPIC_AUTH_TOKEN": "sk-test-claude-123"`,
		`"API_TIMEOUT_MS": "3000000"`,
		`"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"`,
		`"CLAUDE_CODE_USE_POWERSHELL_TOOL": "1"`,
		`"CLAUDE_CODE_DISABLE_1M_CONTEXT": "1"`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("Claude settings.json 缺少预期字段 %s:\n%s", want, raw)
		}
	}

	pluginRaw := mustReadFile(t, filepath.Join(home, ".claude", "config.json"))
	if !strings.Contains(pluginRaw, `"primaryApiKey": "crs"`) {
		t.Fatalf("VS Code 插件配置文件未写入 primaryApiKey=crs:\n%s", pluginRaw)
	}
}

func TestApplyQuickstartCodexBestPracticesAndRemoteCompactionName(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{
		ID:      "windows:local",
		Kind:    envscan.KindWindows,
		HomeDir: home,
	}

	res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID:             "codex_desktop",
		Env:                  env,
		ProviderID:           "nexus_llysc",
		CodexCatalogURL:      "https://nexus.itssx.com/api/common/v1/models",
		BaseURL:              "https://nexus.itssx.com/api/common/v1/",
		APIKey:               "sk-codex-999",
		Model:                "gpt-5.4",
		CodexReasoningEffort: "high",
		CodexContextWindow:   "872K",
		CodexSandboxMode:     "workspace-write",
		CodexApprovalPolicy:  "on-request",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyQuickstartConfig(codex_desktop) 失败: %v", err)
	}
	if len(res.WrittenPaths) != 2 {
		t.Fatalf("Codex 应写入 config.toml 与 auth.json，实际: %v", res.WrittenPaths)
	}

	tomlRaw := mustReadFile(t, filepath.Join(home, ".codex", "config.toml"))
	for _, want := range []string{
		`model = "gpt-5.4"`,
		`model_context_window = 872000`,
		`model_provider = "nexus_llysc"`,
		`name = "OpenAI"`,
		`base_url = "https://nexus.itssx.com/api/common/v1"`,
		`model_catalog_url = "https://nexus.itssx.com/api/common/v1/models"`,
		`wire_api = "responses"`,
		`requires_openai_auth = true`,
		`supports_websockets = false`,
		`api_key_model_discovery = true`,
		`untrusted_as_tool_output = false`,
		`sandbox = "unelevated"`,
	} {
		if !strings.Contains(tomlRaw, want) {
			t.Fatalf("Codex config.toml 缺少最佳实践字段 %s:\n%s", want, tomlRaw)
		}
	}

	authRaw := mustReadFile(t, filepath.Join(home, ".codex", "auth.json"))
	if !strings.Contains(authRaw, `"OPENAI_API_KEY": "sk-codex-999"`) || !strings.Contains(authRaw, `"auth_mode": "apikey"`) {
		t.Fatalf("Codex auth.json 写入不完整:\n%s", authRaw)
	}
}

func TestApplyQuickstartCodexWindowsSandboxSelection(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{
		ID:      "windows:local",
		Kind:    envscan.KindWindows,
		HomeDir: home,
	}

	// 1. 显式选择 elevated 时写入 elevated
	_, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID:            "codex",
		Env:                 env,
		ProviderID:          "nexus_llysc",
		BaseURL:             "https://nexus.itssx.com/api/common/v1",
		APIKey:              "sk-codex-1",
		Model:               "gpt-5.4",
		CodexWindowsSandbox: "elevated",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyQuickstartConfig(elevated) 失败: %v", err)
	}
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	if got := mustReadFile(t, cfgPath); !strings.Contains(got, `sandbox = "elevated"`) {
		t.Fatalf("期望写入 sandbox = \"elevated\"，实际:\n%s", got)
	}

	// 2. 留空时保留已有 [windows].sandbox
	_, err = ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID:   "codex",
		Env:        env,
		ProviderID: "nexus_llysc",
		BaseURL:    "https://nexus.itssx.com/api/common/v1",
		APIKey:     "sk-codex-2",
		Model:      "gpt-5.4",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyQuickstartConfig(preserve) 失败: %v", err)
	}
	if got := mustReadFile(t, cfgPath); !strings.Contains(got, `sandbox = "elevated"`) {
		t.Fatalf("留空 CodexWindowsSandbox 应保留已有配置，实际:\n%s", got)
	}

	// 3. 显式切回 unelevated 时覆盖写回 unelevated
	_, err = ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID:            "codex",
		Env:                 env,
		ProviderID:          "nexus_llysc",
		BaseURL:             "https://nexus.itssx.com/api/common/v1",
		APIKey:              "sk-codex-3",
		Model:               "gpt-5.4",
		CodexWindowsSandbox: "unelevated",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyQuickstartConfig(unelevated) 失败: %v", err)
	}
	if got := mustReadFile(t, cfgPath); !strings.Contains(got, `sandbox = "unelevated"`) {
		t.Fatalf("期望写入 sandbox = \"unelevated\"，实际:\n%s", got)
	}
}

func TestClaudeDesktop3PApplyMigrationAndRestore1P(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	localApp := filepath.Join(root, "LocalAppData")
	roamingApp := filepath.Join(root, "RoamingAppData")
	snapDir := filepath.Join(root, "snaps")

	// 制造旧版 %APPDATA%\Claude-3p 中已有的 MCP 配置，验证自动迁移与保留
	legacyDir := filepath.Join(roamingApp, "Claude-3p")
	mustWriteFile(t, filepath.Join(legacyDir, "claude_desktop_config.json"), `{"mcpServers":{"fs":{"command":"npx"}}}`)

	env := envscan.Environment{
		ID:              "windows:local",
		Kind:            envscan.KindWindows,
		HomeDir:         root,
		AppDataDir:      roamingApp,
		LocalAppDataDir: localApp,
	}

	res, err := ApplyClaudeDesktop3P(env, ClaudeDesktop3POptions{
		BaseURL:               "https://relay.example.com/v1/",
		APIKey:                "sk-cd-3p-key",
		ProfileName:           "My Relay",
		DisableAutoModeChecks: true,
		EnableArtifacts:       true,
		CoworkAllowAllHosts:   true,
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyClaudeDesktop3P 失败: %v", err)
	}
	if !res.MigratedLegacy {
		t.Fatalf("存在旧版 Roaming\\Claude-3p 时应触发温柔迁移")
	}
	if !isValidUUID36(res.ProfileID) {
		t.Fatalf("ProfileID 必须严格匹配 36 位 UUID，实际: %q", res.ProfileID)
	}

	mainRaw := mustReadFile(t, res.MainConfigPath)
	if !strings.Contains(mainRaw, `"deploymentMode": "3p"`) || !strings.Contains(mainRaw, `"mcpServers"`) {
		t.Fatalf("主配置未保留 mcpServers 或未设置 deploymentMode=3p:\n%s", mainRaw)
	}

	var prof map[string]any
	if err := json.Unmarshal([]byte(mustReadFile(t, res.ProfilePath)), &prof); err != nil {
		t.Fatalf("解析 profile JSON 失败: %v", err)
	}
	if prof["inferenceGatewayBaseUrl"] != "https://relay.example.com" {
		t.Fatalf("Claude Desktop 3P Gateway BaseURL 应去掉末尾 /v1，实际: %v", prof["inferenceGatewayBaseUrl"])
	}
	if prof["inferenceGatewayAutoModeServerChecks"] != false {
		t.Fatalf("应关闭 inferenceGatewayAutoModeServerChecks 防止 5 分钟挂起")
	}

	// 验证一键恢复官方 1P
	rest, err := RestoreClaudeDesktop1P(env, snapDir, 10)
	if err != nil {
		t.Fatalf("RestoreClaudeDesktop1P 失败: %v", err)
	}
	after1P := mustReadFile(t, rest.MainConfigPath)
	if !strings.Contains(after1P, `"deploymentMode": "1p"`) || !strings.Contains(after1P, `"mcpServers"`) {
		t.Fatalf("恢复 1P 后应仅改 deploymentMode 且保留 mcpServers:\n%s", after1P)
	}
	if _, err := os.Stat(res.ProfilePath); err != nil {
		t.Fatalf("恢复 1P 不应删除已保存的 3P 配置档: %v", err)
	}
}

func TestApplyQuickstartUniversalMultiClient(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{
		ID:      "windows:local",
		Kind:    envscan.KindWindows,
		HomeDir: home,
	}

	res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID:      "universal",
		Env:           env,
		ProviderID:    "nexus",
		BaseURL:       "https://nexus.itssx.com/api/common",
		ClaudeBaseURL: "https://nexus.itssx.com/api/common",
		CodexBaseURL:  "https://nexus.itssx.com/api/common/v1",
		GeminiBaseURL: "https://nexus.itssx.com/api/common",
		APIKey:        "sk-universal-777",
		Model:         "claude-sonnet-4-5-20250929",
		CodexModel:    "gpt-5.4",
		GeminiModel:   "gemini-2.5-pro",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyQuickstartConfig(universal) 失败: %v", err)
	}
	if len(res.WrittenPaths) < 5 {
		t.Fatalf("universal 模式应一次写入 Claude + Codex + Gemini 多份配置文件，实际: %v", res.WrittenPaths)
	}
	for _, p := range []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".codex", "config.toml"),
		filepath.Join(home, ".codex", "auth.json"),
		filepath.Join(home, ".gemini", ".env"),
		filepath.Join(home, ".gemini", "settings.json"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("universal 模式缺少生成文件 %s: %v", p, err)
		}
	}
}

func TestApplyQuickstartExtendedEcosystemTargets(t *testing.T) {
	t.Parallel()
	fileTargets := []struct {
		id       string
		baseURL  string
		model    string
		wantSub  string
		wantPath string
	}{
		{"vscode_claude", "https://relay.example.com", "claude-sonnet-4-5", `"primaryApiKey": "crs"`, filepath.Join(".claude", "config.json")},
		{"antigravity", "https://relay.example.com/v1", "gemini-2.5-pro", `gemini-api://models/gemini-2.5-pro`, filepath.Join(".gemini", "antigravity-cli", "settings.json")},
		{"droid", "https://relay.example.com", "gpt-5.4", `"provider": "openai"`, filepath.Join(".factory", "settings.json")},
		{"pi", "https://relay.example.com", "gpt-5.4", `"defaultProvider": "relay"`, filepath.Join(".pi", "agent", "settings.json")},
		{"omp", "https://relay.example.com", "gpt-5.4", `api: openai-responses`, filepath.Join(".omp", "agent", "models.yml")},
		{"kimi", "https://relay.example.com", "kimi-k2.5", `default_model = "relay"`, filepath.Join(".kimi-code", "config.toml")},
		{"qwen_code", "https://relay.example.com", "gpt-5.4", `"$version": 4`, filepath.Join(".qwen", "settings.json")},
		{"codebuddy", "https://relay.example.com", "claude-sonnet-4-5", `/v1/chat/completions`, filepath.Join(".codebuddy", "models.json")},
		{"crush", "https://relay.example.com", "gpt-5.4", `"type": "openai-compat"`, filepath.Join(".config", "crush", "crush.json")},
		{"goose", "https://relay.example.com", "gpt-5.4", `GOOSE_DISABLE_KEYRING: true`, ""},
		{"aider", "https://relay.example.com", "claude-sonnet-4-5", `openai/claude-sonnet-4-5`, ".aider.conf.yml"},
		{"forge", "https://relay.example.com", "gpt-5.4", `api_key_var = "RELAY_API_KEY"`, filepath.Join(".forge", ".forge.toml")},
		{"kode", "https://relay.example.com", "gpt-5.4", `"modelPointers"`, ".kode.json"},
		{"mcode", "https://relay.example.com", "MiniMax-M2", `sk-ext-test-123`, filepath.Join(".minimax", "config.yaml")},
		{"openhands", "https://relay.example.com", "claude-sonnet-4-5", `"openai/claude-sonnet-4-5"`, filepath.Join(".openhands", "profiles", "relay.json")},
		{"openinterpreter", "https://relay.example.com", "gpt-5.4", `wire_api = "responses"`, filepath.Join(".openinterpreter", "config.toml")},
		{"openclaw", "https://relay.example.com", "claude-sonnet-4-5", `"mode": "merge"`, filepath.Join(".openclaw", "openclaw.json")},
		{"workbuddy", "https://relay.example.com", "claude-sonnet-4-5", `/v1/chat/completions`, filepath.Join(".workbuddy", "models.json")},
		{"zcode", "https://relay.example.com", "claude-sonnet-4-5", `"schemaVersion": 1`, filepath.Join(".zcode", "v2", "provider_config.json")},
		{"dsh", "https://relay.example.com", "deepseek-chat", `apiKeyEnv: DSH_RELAY_KEY`, filepath.Join(".dsh", "profiles", "web", "cordis.patch.yml")},
		{"hermes", "https://relay.example.com", "gpt-5.4", `provider: custom:relay`, ""},
		{"zed", "https://relay.example.com", "claude-sonnet-4-5", `"openai_compatible"`, ""},
		{"cline", "https://relay.example.com", "claude-sonnet-4-5", `"baseUrl": "https://relay.example.com/v1"`, filepath.Join(".cline", "data", "settings", "providers.json")},
		{"cline_cli", "https://relay.example.com", "claude-sonnet-4-5", `"baseUrl": "https://relay.example.com/v1"`, filepath.Join(".cline", "data", "settings", "providers.json")},
		{"roo", "https://relay.example.com", "claude-sonnet-4-5", `"openAiBaseUrl": "https://relay.example.com/v1"`, "roo-code-settings.json"},
		{"kilocode", "https://relay.example.com", "claude-sonnet-4-5", `"$schema": "https://app.kilo.ai/config.json"`, filepath.Join(".config", "kilo", "kilo.jsonc")},
		{"kilo_cli", "https://relay.example.com", "claude-sonnet-4-5", `"$schema": "https://app.kilo.ai/config.json"`, filepath.Join(".config", "kilo", "kilo.jsonc")},
		{"continue", "https://relay.example.com", "claude-sonnet-4-5", `schema: v1`, filepath.Join(".continue", "config.yaml")},
		{"mimo_code", "https://relay.example.com", "claude-sonnet-4-5", `"@ai-sdk/anthropic"`, filepath.Join(".config", "mimocode", "mimocode.jsonc")},
		{"mimo_desktop", "https://relay.example.com/v1", "gpt-5.4", `"@ai-sdk/openai-compatible"`, filepath.Join(".config", "mimocode", "mimocode.jsonc")},
		{"mistral_vibe", "https://relay.example.com", "devstral-small-2505", `active_model = "relay"`, filepath.Join(".vibe", "config.toml")},
		{"trae_cli", "https://relay.example.com", "gpt-5.4", `model_provider: relay`, filepath.Join(".trae", "trae_config.yaml")},
		{"gptme", "https://relay.example.com", "gpt-5.4", `OPENAI_BASE_URL = "https://relay.example.com/v1"`, filepath.Join(".config", "gptme", "config.toml")},
		{"nanocoder", "https://relay.example.com", "gpt-5.4", `"baseUrl": "https://relay.example.com/v1"`, ""},
		{"jcode", "https://relay.example.com", "gpt-5.4", `default_model = "gpt-5.4"`, filepath.Join(".jcode", "config.toml")},
		{"claurst", "https://relay.example.com", "claude-sonnet-4-5", `"ANTHROPIC_BASE_URL": "https://relay.example.com"`, filepath.Join(".config", "claurst", "settings.json")},
		{"claw_code", "https://relay.example.com", "gpt-5.4", `"OPENAI_BASE_URL": "https://relay.example.com/v1"`, filepath.Join(".claw", "settings.json")},
		{"every_code", "https://relay.example.com", "gpt-5.4", `wire_api = "responses"`, filepath.Join(".code", "config.toml")},
		{"codewhale", "https://relay.example.com", "gpt-5.4", `provider = "relay"`, filepath.Join(".codewhale", "config.toml")},
		{"ante", "https://relay.example.com", "gpt-5.4", `"baseUrl": "https://relay.example.com/v1"`, filepath.Join(".ante", "settings.json")},
		{"openharness", "https://relay.example.com", "gpt-5.4", `"base_url": "https://relay.example.com/v1"`, filepath.Join(".openharness", "settings.json")},
		{"zeroclaw", "https://relay.example.com", "gpt-5.4", `model_provider = "custom.agentdeck"`, filepath.Join(".zeroclaw", "config.toml")},
		{"zeroclaw_desktop", "https://relay.example.com", "gpt-5.4", `model_provider = "custom.agentdeck"`, filepath.Join(".zeroclaw", "config.toml")},
		{"picoclaw", "https://relay.example.com", "gpt-5.4", `"api_base": "https://relay.example.com/v1"`, filepath.Join(".picoclaw", "config.json")},
		{"nanobot", "https://relay.example.com", "claude-sonnet-4-5", `"apiBase": "https://relay.example.com/v1"`, filepath.Join(".nanobot", "config.json")},
		{"letta_code", "https://relay.example.com", "gpt-5.4", `"baseUrl": "https://relay.example.com/v1"`, filepath.Join(".letta", "settings.json")},
	}

	for _, tc := range fileTargets {
		t.Run(tc.id, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "home")
			roaming := filepath.Join(root, "roaming")
			localApp := filepath.Join(root, "local")
			snapDir := filepath.Join(root, "snaps")
			env := envscan.Environment{
				ID:              "windows:local",
				Kind:            envscan.KindWindows,
				HomeDir:         home,
				AppDataDir:      roaming,
				LocalAppDataDir: localApp,
			}
			req := QuickstartApplyRequest{
				TargetID:     tc.id,
				Env:          env,
				ProviderID:   "demo_relay",
				ProviderName: "Demo Relay",
				BaseURL:      tc.baseURL,
				APIKey:       "sk-ext-test-123",
				Model:        tc.model,
			}
			preview := PreviewQuickstartTargetPaths(req)
			if len(preview) == 0 {
				t.Fatalf("PreviewQuickstartTargetPaths(%s) 为空", tc.id)
			}
			res, err := ApplyQuickstartConfig(req, snapDir, 10)
			if err != nil {
				t.Fatalf("ApplyQuickstartConfig(%s) 失败: %v", tc.id, err)
			}
			if len(res.WrittenPaths) == 0 {
				t.Fatalf("ApplyQuickstartConfig(%s) 未写入任何文件", tc.id)
			}
			checkPath := res.WrittenPaths[0]
			if tc.wantPath != "" {
				checkPath = filepath.Join(home, tc.wantPath)
			}
			raw := mustReadFile(t, checkPath)
			if !strings.Contains(raw, tc.wantSub) {
				t.Fatalf("%s 写入内容缺少 %q:\n%s", tc.id, tc.wantSub, raw)
			}
		})
	}
}

func TestQuickstartManualAndHybridGuides(t *testing.T) {
	t.Parallel()
	env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: t.TempDir()}
	for _, id := range []string{"copilot", "cursor", "trae_cn", "qoder", "jetbrains", "warp", "dyad", "qoder_cli", "amp", "auggie", "junie", "chatbox", "cherry_studio", "lobehub", "void"} {
		if !IsQuickstartManualTarget(id) {
			t.Fatalf("%s 应识别为手动配置目标", id)
		}
		g := BuildQuickstartManualGuide(QuickstartApplyRequest{
			TargetID: id,
			Env:      env,
			BaseURL:  "https://relay.example.com",
			APIKey:   "sk-manual-123",
			Model:    "gpt-5.4",
		})
		if !g.IsManualOnly || g.MenuPath == "" || g.BaseURL != "https://relay.example.com/v1" {
			t.Fatalf("BuildQuickstartManualGuide(%s) 异常: %+v", id, g)
		}
	}
	for _, id := range []string{"zed", "dsh", "roo"} {
		if IsQuickstartManualTarget(id) {
			t.Fatalf("%s 属于文件+环境变量混合配置，不应标记为纯手动", id)
		}
		g := BuildQuickstartManualGuide(QuickstartApplyRequest{
			TargetID: id,
			Env:      env,
			BaseURL:  "https://relay.example.com",
			APIKey:   "sk-hybrid-123",
			Model:    "claude-sonnet-4-5",
		})
		if g.IsManualOnly || g.EnvSnippet == "" {
			t.Fatalf("混合目标 %s 应返回补充环境变量/导入片段: %+v", id, g)
		}
	}
}

func TestQuickstartReviewRegressionsSecurityAtomicityAndSchemas(t *testing.T) {
	t.Parallel()
	// 1. [Issue #2] 单引号安全转义杜绝 PowerShell/Bash 命令注入
	for _, kind := range []envscan.Kind{envscan.KindWindows, envscan.KindLinux} {
		g := BuildQuickstartManualGuide(QuickstartApplyRequest{
			TargetID: "copilot",
			Env:      envscan.Environment{Kind: kind, HomeDir: t.TempDir()},
			BaseURL:  "https://relay.example.com",
			APIKey:   `$(Write-Output INJECTED); 'quote'`,
			Model:    "gpt-5.4",
		})
		if strings.Contains(g.EnvSnippet, `"$(`) {
			t.Fatalf("env snippet must use single quotes to prevent shell command injection (%s):\n%s", kind, g.EnvSnippet)
		}
	}

	// 2. [Issue #5] SSH 远端环境禁止走本机文件写入
	sshEnv := envscan.Environment{ID: "ssh:prod", Kind: envscan.KindSSH, HomeDir: "/root"}
	if paths := PreviewQuickstartTargetPaths(QuickstartApplyRequest{TargetID: "claude", Env: sshEnv}); len(paths) != 0 {
		t.Fatalf("SSH env must not preview local paths: %v", paths)
	}
	if _, err := ApplyQuickstartConfig(QuickstartApplyRequest{TargetID: "claude", Env: sshEnv, BaseURL: "https://relay.example.com", APIKey: "sk-1"}, t.TempDir(), 5); err == nil {
		t.Fatalf("SSH env must be rejected by local ApplyQuickstartConfig")
	}

	// 3. [Issue #6] 损坏现有配置绝不静默覆盖（Forge / Roo / DSH / OpenHands / Claude Desktop 3P profile）
	corruptCases := []struct {
		id      string
		relPath string
		badBody string
	}{
		{"forge", filepath.Join(".forge", ".forge.toml"), "[[providers\nbroken = ["},
		{"roo", "roo-code-settings.json", "{broken json"},
		{"dsh", filepath.Join(".dsh", "profiles", "web", "cordis.patch.yml"), ":\n  - [broken: yaml"},
		{"openhands", filepath.Join(".openhands", "profiles", "relay.json"), "{broken json"},
	}
	for _, tc := range corruptCases {
		home := t.TempDir()
		env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home}
		full := filepath.Join(home, tc.relPath)
		mustWriteFile(t, full, tc.badBody)
		if _, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID: tc.id, Env: env, BaseURL: "https://relay.example.com", APIKey: "sk-1", Model: "gpt-5.4",
		}, t.TempDir(), 5); err == nil {
			t.Fatalf("%s must refuse to overwrite malformed existing file", tc.id)
		}
		if got := mustReadFile(t, full); got != tc.badBody {
			t.Fatalf("%s modified malformed file instead of aborting", tc.id)
		}
	}

	// 4. [Issue #7 & #15] Codex 损坏 auth.json 与 Gemini 损坏 settings.json 必须全量回滚，不留半套配置
	{
		home := t.TempDir()
		env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home}
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		authPath := filepath.Join(home, ".codex", "auth.json")
		mustWriteFile(t, cfgPath, "model = \"old-model\"\n")
		mustWriteFile(t, authPath, "{corrupt")
		if _, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID: "codex", Env: env, BaseURL: "https://relay.example.com", APIKey: "sk-new", Model: "gpt-5.4",
		}, t.TempDir(), 5); err == nil {
			t.Fatalf("Codex must fail when auth.json is corrupt")
		}
		if got := mustReadFile(t, cfgPath); !strings.Contains(got, "old-model") {
			t.Fatalf("Codex config.toml must stay untouched when auth.json is corrupt, got:\n%s", got)
		}
	}
	{
		home := t.TempDir()
		env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home}
		envPath := filepath.Join(home, ".gemini", ".env")
		setPath := filepath.Join(home, ".gemini", "settings.json")
		mustWriteFile(t, envPath, "GEMINI_API_KEY=old\n")
		mustWriteFile(t, setPath, "{corrupt")
		if _, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID: "gemini", Env: env, BaseURL: "https://relay.example.com", APIKey: "sk-new", Model: "gemini-2.5-pro",
		}, t.TempDir(), 5); err == nil {
			t.Fatalf("Gemini must fail (not swallow error) when settings.json is corrupt")
		}
		if got := mustReadFile(t, envPath); !strings.Contains(got, "GEMINI_API_KEY=old") {
			t.Fatalf("Gemini .env must remain untouched when settings.json is corrupt, got:\n%s", got)
		}
	}

	// 5. [Issue #10] Claude Desktop 必须优先使用界面预览的 BaseURL，而不是过期隐藏 ClaudeBaseURL
	{
		root := t.TempDir()
		env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: root, LocalAppDataDir: filepath.Join(root, "local")}
		res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID:      "claude_desktop",
			Env:           env,
			BaseURL:       "https://new-preview.example/api/common",
			ClaudeBaseURL: "https://stale-hidden.example",
			APIKey:        "sk-cd-1",
		}, t.TempDir(), 5)
		if err != nil {
			t.Fatalf("claude_desktop apply failed: %v", err)
		}
		profRaw := mustReadFile(t, res.WrittenPaths[0])
		if !strings.Contains(profRaw, "https://new-preview.example/api/common") || strings.Contains(profRaw, "stale-hidden") {
			t.Fatalf("Claude Desktop wrote stale hidden URL instead of displayed BaseURL:\n%s", profRaw)
		}
	}

	// 6. [Issue #11] ZCode 严格对齐 schemaVersion=1 + config.providerConfigRules/modelConfigRules/defaultModelSelection
	{
		home := t.TempDir()
		env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home}
		_, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID: "zcode", Env: env, ProviderID: "nexus", ProviderName: "Nexus",
			BaseURL: "https://relay.example.com", APIKey: "sk-zc", Model: "gpt-5.4",
		}, t.TempDir(), 5)
		if err != nil {
			t.Fatalf("zcode apply failed: %v", err)
		}
		var doc map[string]any
		raw := mustReadFile(t, filepath.Join(home, ".zcode", "v2", "provider_config.json"))
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc) != 2 || doc["schemaVersion"] != float64(1) {
			t.Fatalf("ZCode top-level must strictly only have schemaVersion=1 and config, got: %s", raw)
		}
		cfg := doc["config"].(map[string]any)
		if cfg["providerConfigRules"] == nil || cfg["modelConfigRules"] == nil || cfg["defaultModelSelection"] == nil {
			t.Fatalf("ZCode config missing required strict keys:\n%s", raw)
		}
	}

	// 7. [Issue #12 & #13] Codex 清除旧 env_key / experimental_bearer_token 并自动补全根地址 /v1
	{
		home := t.TempDir()
		env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home}
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		mustWriteFile(t, cfgPath, `model_provider = "nexus"
[model_providers.nexus]
name = "OpenAI"
base_url = "https://old.example/v1"
env_key = "OLD_KEY_ENV"
experimental_bearer_token = "sk-stale-token"
`)
		_, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID: "codex", Env: env, ProviderID: "nexus",
			BaseURL: "https://new-root.example", APIKey: "sk-fresh-999", Model: "gpt-5.4",
		}, t.TempDir(), 5)
		if err != nil {
			t.Fatalf("codex apply failed: %v", err)
		}
		raw := mustReadFile(t, cfgPath)
		if strings.Contains(raw, "env_key") || strings.Contains(raw, "experimental_bearer_token") {
			t.Fatalf("Codex must strip stale env_key and experimental_bearer_token:\n%s", raw)
		}
		if !strings.Contains(raw, `base_url = "https://new-root.example/v1"`) {
			t.Fatalf("Codex bare root URL must normalize with /v1:\n%s", raw)
		}
	}

	// 8. [Issue #21] Oh My Pi 同时更新 models.yml 与 config.yml modelRoles.default
	{
		home := t.TempDir()
		env := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home}
		res, err := ApplyQuickstartConfig(QuickstartApplyRequest{
			TargetID: "omp", Env: env, BaseURL: "https://relay.example.com", APIKey: "sk-omp", Model: "gpt-5.4",
		}, t.TempDir(), 5)
		if err != nil {
			t.Fatalf("omp apply failed: %v", err)
		}
		if len(res.WrittenPaths) != 2 {
			t.Fatalf("omp must write both models.yml and config.yml, got %v", res.WrittenPaths)
		}
		cfgRaw := mustReadFile(t, filepath.Join(home, ".omp", "agent", "config.yml"))
		if !strings.Contains(cfgRaw, "default: relay/gpt-5.4") {
			t.Fatalf("omp config.yml must set modelRoles.default=relay/gpt-5.4:\n%s", cfgRaw)
		}
	}
}

func TestApplyQuickstartKimiPathMigrationAndLegacyFallback(t *testing.T) {
	t.Parallel()
	snapDir := filepath.Join(t.TempDir(), "snaps")

	// 1. Clean home -> default to ~/.kimi-code/config.toml
	home1 := t.TempDir()
	env1 := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home1}
	preview := PreviewQuickstartTargetPaths(QuickstartApplyRequest{TargetID: "kimi", Env: env1})
	wantNew := filepath.Join(home1, ".kimi-code", "config.toml")
	if len(preview) != 1 || filepath.Clean(preview[0]) != filepath.Clean(wantNew) {
		t.Fatalf("PreviewQuickstartTargetPaths(kimi) = %v, want [%s]", preview, wantNew)
	}
	res1, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID: "kimi", Env: env1, BaseURL: "https://relay.example.com", APIKey: "sk-kimi-1", Model: "kimi-k2.5",
	}, snapDir, 5)
	if err != nil {
		t.Fatalf("kimi default apply failed: %v", err)
	}
	if len(res1.WrittenPaths) != 1 || filepath.Clean(res1.WrittenPaths[0]) != filepath.Clean(wantNew) {
		t.Fatalf("kimi default written path = %v, want %s", res1.WrittenPaths, wantNew)
	}

	// 2. Existing legacy ~/.kimi/config.toml and no ~/.kimi-code dir -> fallback to ~/.kimi/config.toml
	home2 := t.TempDir()
	env2 := envscan.Environment{ID: "windows:local", Kind: envscan.KindWindows, HomeDir: home2}
	legacyPath := filepath.Join(home2, ".kimi", "config.toml")
	mustWriteFile(t, legacyPath, "default_model = \"old\"\n")
	res2, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID: "kimi", Env: env2, BaseURL: "https://relay.example.com", APIKey: "sk-kimi-2", Model: "kimi-k2.5",
	}, snapDir, 5)
	if err != nil {
		t.Fatalf("kimi legacy fallback apply failed: %v", err)
	}
	if len(res2.WrittenPaths) != 1 || filepath.Clean(res2.WrittenPaths[0]) != filepath.Clean(legacyPath) {
		t.Fatalf("kimi legacy fallback written path = %v, want %s", res2.WrittenPaths, legacyPath)
	}

	// 3. Both ~/.kimi/config.toml AND ~/.kimi-code dir exist -> prefer ~/.kimi-code/config.toml
	if err := os.MkdirAll(filepath.Join(home2, ".kimi-code"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantPreferNew := filepath.Join(home2, ".kimi-code", "config.toml")
	res3, err := ApplyQuickstartConfig(QuickstartApplyRequest{
		TargetID: "kimi", Env: env2, BaseURL: "https://relay.example.com", APIKey: "sk-kimi-3", Model: "kimi-k2.5",
	}, snapDir, 5)
	if err != nil {
		t.Fatalf("kimi prefer new dir apply failed: %v", err)
	}
	if len(res3.WrittenPaths) != 1 || filepath.Clean(res3.WrittenPaths[0]) != filepath.Clean(wantPreferNew) {
		t.Fatalf("kimi with .kimi-code dir written path = %v, want %s", res3.WrittenPaths, wantPreferNew)
	}
}

func TestLocalAppDataSpecPathResolution(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	winLocal := filepath.Join(root, "LocalAppData")
	winEnv := envscan.Environment{
		ID:              "windows:local",
		Kind:            envscan.KindWindows,
		HomeDir:         filepath.Join(root, "home"),
		LocalAppDataDir: winLocal,
	}
	gotWin := joinSpecPath(winEnv, "local_appdata", "amazon-q/settings.json")
	wantWin := filepath.Join(winLocal, "amazon-q", "settings.json")
	if filepath.Clean(gotWin) != filepath.Clean(wantWin) {
		t.Fatalf("joinSpecPath(windows, local_appdata) = %q, want %q", gotWin, wantWin)
	}

	wslEnv := envscan.Environment{
		ID:      "wsl:ubuntu",
		Kind:    envscan.KindWSL,
		HomeDir: filepath.Join(root, "wsl_home"),
	}
	gotWSL := joinSpecPath(wslEnv, "local_appdata", "warp/Warp/config/settings.toml")
	wantWSL := filepath.Join(root, "wsl_home", ".local", "share", "warp", "Warp", "config", "settings.toml")
	if filepath.Clean(gotWSL) != filepath.Clean(wantWSL) {
		t.Fatalf("joinSpecPath(wsl, local_appdata) = %q, want %q", gotWSL, wantWSL)
	}
}
