package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

func TestCatalogAndPresetsIntegrity(t *testing.T) {
	t.Parallel()
	specs := Catalog()
	if len(specs) != 90 {
		t.Fatalf("期望内置 90 个 Agent，实际 %d", len(specs))
	}

	coreCount := 0
	extCount := 0
	seen := map[string]bool{}
	for _, s := range specs {
		if seen[s.ID] {
			t.Fatalf("存在重复的 Agent ID: %s", s.ID)
		}
		seen[s.ID] = true
		if len(s.ConfigFiles) == 0 {
			t.Fatalf("Agent %s 缺少配置文件规格", s.ID)
		}
		switch s.Tier {
		case TierCore:
			coreCount++
		case TierExtended:
			extCount++
		default:
			t.Fatalf("Agent %s 梯队值异常: %d", s.ID, s.Tier)
		}
	}
	if coreCount != 11 || extCount != 79 {
		t.Fatalf("期望 11 个核心 + 79 个扩展（含独立桌面端与 IDE 插件），实际 core=%d ext=%d", coreCount, extCount)
	}

	if piSpec, ok := FindSpec("pi"); !ok || piSpec.RepoURL != "https://github.com/earendil-works/pi" {
		t.Fatalf("pi RepoURL 应为 https://github.com/earendil-works/pi，实际 ok=%v repo=%q", ok, piSpec.RepoURL)
	}
	if aqSpec, ok := FindSpec("amazon_q"); !ok || len(aqSpec.ConfigFiles) < 3 {
		t.Fatalf("amazon_q 应包含 mcp/agent/settings 三项配置，实际 ok=%v files=%+v", ok, aqSpec.ConfigFiles)
	} else {
		if aqSpec.ConfigFiles[1].RelPath != ".aws/amazonq/cli-agents/default.json" || len(aqSpec.ConfigFiles[1].AltRelPaths) == 0 || aqSpec.ConfigFiles[1].AltRelPaths[0] != ".aws/amazonq/agents/default.json" {
			t.Fatalf("amazon_q agent 路径配置不符: %+v", aqSpec.ConfigFiles[1])
		}
		if aqSpec.ConfigFiles[2].RelPath != "amazon-q/settings.json" || aqSpec.ConfigFiles[2].BaseDir != "local_appdata" {
			t.Fatalf("amazon_q settings local_appdata 路径配置不符: %+v", aqSpec.ConfigFiles[2])
		}
	}

	if claude, ok := FindSpec("CLAUDE"); !ok || claude.ID != "claude" {
		t.Fatalf("FindSpec 应支持忽略大小写查找 claude，实际 ok=%v id=%q", ok, claude.ID)
	}
	if _, ok := FindSpec("nonexistent_agent"); ok {
		t.Fatalf("不存在的 Agent 不应命中 FindSpec")
	}

	presets := BuiltInPresets()
	if len(presets) < 20 {
		t.Fatalf("期望至少 20 个内置供应商预设，实际 %d", len(presets))
	}

	anthropicPresets := PresetsForProtocol(appcfg.ProtocolAnthropicMessages)
	if len(anthropicPresets) == 0 {
		t.Fatalf("Anthropic Messages 协议应匹配多个内置预设")
	}
	for _, p := range anthropicPresets {
		found := false
		for _, proto := range p.Protocols {
			if proto == appcfg.ProtocolAnthropicMessages {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("预设 %s 不支持 anthropic_messages 却被返回", p.ID)
		}
	}
}

func TestClaudeVisualRoundTripPreservesUnrelatedFields(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	settingsPath := filepath.Join(home, ".claude", "settings.json")
	mustWriteFile(t, settingsPath, `{
  "model": "claude-sonnet-4-5",
  "enabledPlugins": {
    "superpowers@local": true
  },
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": []}]
  },
  "env": {
    "ANTHROPIC_BASE_URL": "https://old-relay.example",
    "ANTHROPIC_AUTH_TOKEN": "sk-old-token",
    "ANTHROPIC_SMALL_FAST_MODEL": "claude-haiku-4-5",
    "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"
  }
}
`)

	agent := makeTestAgent(t, "claude", home)
	v := ReadVisualConfig(agent)
	if v.BaseURL != "https://old-relay.example" || v.APIKey != "sk-old-token" || v.Model != "claude-sonnet-4-5" || v.FastModel != "claude-haiku-4-5" {
		t.Fatalf("Claude 读取 Visual 异常: %+v", v)
	}
	if v.ExtraEnv["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] != "1" {
		t.Fatalf("Claude ExtraEnv 未保留无关变量: %+v", v.ExtraEnv)
	}

	err := ApplyVisualConfig(agent, VisualConfig{
		BaseURL:   "https://new-relay.example",
		APIKey:    "sk-new-token",
		Model:     "claude-opus-4-6",
		FastModel: "claude-haiku-4-5",
		AuthMode:  "auth_token",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyVisualConfig(claude) 失败: %v", err)
	}

	updated := ReadVisualConfig(agent)
	if updated.BaseURL != "https://new-relay.example" || updated.APIKey != "sk-new-token" || updated.Model != "claude-opus-4-6" {
		t.Fatalf("Claude 回读 Visual 不一致: %+v", updated)
	}

	raw := mustReadFile(t, settingsPath)
	if !strings.Contains(raw, `"enabledPlugins"`) || !strings.Contains(raw, `"PreToolUse"`) || !strings.Contains(raw, `"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"`) {
		t.Fatalf("Claude 写回丢失了无关插件/hooks/env 字段:\n%s", raw)
	}

	// 验证 ApplyProviderProfile
	err = ApplyProviderProfile(agent, appcfg.ProviderProfile{
		ID:        "p1",
		AgentID:   "claude",
		Name:      "DeepSeek",
		Protocol:  appcfg.ProtocolAnthropicMessages,
		BaseURL:   "https://api.deepseek.com/anthropic",
		APIKey:    "sk-ds-key",
		Model:     "deepseek-chat",
		FastModel: "deepseek-chat",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyProviderProfile(claude) 失败: %v", err)
	}
	afterProfile := ReadVisualConfig(agent)
	if afterProfile.BaseURL != "https://api.deepseek.com/anthropic" || afterProfile.APIKey != "sk-ds-key" || afterProfile.Model != "deepseek-chat" {
		t.Fatalf("ApplyProviderProfile 回读不符: %+v", afterProfile)
	}
}

func TestCodexVisualRoundTripPreservesCommentsAndAuthTokens(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	configPath := filepath.Join(home, ".codex", "config.toml")
	authPath := filepath.Join(home, ".codex", "auth.json")

	mustWriteFile(t, configPath, `# Codex 用户顶层注释
model = "gpt-5" # 默认模型行尾注释
model_provider = "custom"

[model_providers.custom]
name = "Custom"
base_url = "https://old.codex.example/v1"
wire_api = "responses"
requires_openai_auth = true

# MCP 节必须原样保留
[mcp_servers.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem"]
`)
	mustWriteFile(t, authPath, `{
  "auth_mode": "apikey",
  "OPENAI_API_KEY": "sk-codex-old",
  "last_refresh": "2026-01-01T00:00:00Z"
}
`)

	agent := makeTestAgent(t, "codex", home)
	v := ReadVisualConfig(agent)
	if v.Model != "gpt-5" || v.BaseURL != "https://old.codex.example/v1" || v.WireAPI != "responses" || v.APIKey != "sk-codex-old" {
		t.Fatalf("Codex 读取 Visual 异常: %+v", v)
	}

	err := ApplyVisualConfig(agent, VisualConfig{
		BaseURL: "https://new.codex.example/v1",
		APIKey:  "sk-codex-new",
		Model:   "gpt-5.4",
		WireAPI: "responses",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyVisualConfig(codex) 失败: %v", err)
	}

	updated := ReadVisualConfig(agent)
	if updated.Model != "gpt-5.4" || updated.BaseURL != "https://new.codex.example/v1" || updated.APIKey != "sk-codex-new" || updated.WireAPI != "responses" {
		t.Fatalf("Codex 回读 Visual 不一致: %+v", updated)
	}

	tomlRaw := mustReadFile(t, configPath)
	if !strings.Contains(tomlRaw, "# Codex 用户顶层注释") || !strings.Contains(tomlRaw, "# 默认模型行尾注释") || !strings.Contains(tomlRaw, "[mcp_servers.filesystem]") {
		t.Fatalf("Codex 写回丢失注释或无关节:\n%s", tomlRaw)
	}

	authRaw := mustReadFile(t, authPath)
	if !strings.Contains(authRaw, `"last_refresh"`) || !strings.Contains(authRaw, `"sk-codex-new"`) {
		t.Fatalf("Codex auth.json 未保留无关字段或未更新密钥:\n%s", authRaw)
	}
}

func TestGeminiVisualRoundTripPreservesCommentsAndSettings(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	envPath := filepath.Join(home, ".gemini", ".env")
	settingsPath := filepath.Join(home, ".gemini", "settings.json")

	mustWriteFile(t, envPath, `# Gemini CLI 环境变量注释
export GEMINI_API_KEY=old-gemini-key
GOOGLE_GEMINI_BASE_URL=https://old.gemini.example
GEMINI_MODEL=gemini-2.5-flash
CUSTOM_KEEP_VAR=stay-here
`)
	mustWriteFile(t, settingsPath, `{
  "theme": "GitHub",
  "mcpServers": {
    "docs": {"command": "npx"}
  },
  "security": {
    "auth": {
      "selectedType": "gemini-api-key"
    }
  }
}
`)

	agent := makeTestAgent(t, "gemini", home)
	v := ReadVisualConfig(agent)
	if v.APIKey != "old-gemini-key" || v.BaseURL != "https://old.gemini.example" || v.Model != "gemini-2.5-flash" || v.AuthMode != "gemini-api-key" {
		t.Fatalf("Gemini 读取 Visual 异常: %+v", v)
	}

	err := ApplyVisualConfig(agent, VisualConfig{
		BaseURL: "https://new.gemini.example",
		APIKey:  "new-gemini-key",
		Model:   "gemini-2.5-pro",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyVisualConfig(gemini) 失败: %v", err)
	}

	updated := ReadVisualConfig(agent)
	if updated.APIKey != "new-gemini-key" || updated.BaseURL != "https://new.gemini.example" || updated.Model != "gemini-2.5-pro" {
		t.Fatalf("Gemini 回读 Visual 不一致: %+v", updated)
	}

	envRaw := mustReadFile(t, envPath)
	if !strings.Contains(envRaw, "# Gemini CLI 环境变量注释") || !strings.Contains(envRaw, "export GEMINI_API_KEY=new-gemini-key") || !strings.Contains(envRaw, "CUSTOM_KEEP_VAR=stay-here") {
		t.Fatalf("Gemini .env 未保留注释、export 风格或无关变量:\n%s", envRaw)
	}

	settingsRaw := mustReadFile(t, settingsPath)
	if !strings.Contains(settingsRaw, `"theme": "GitHub"`) || !strings.Contains(settingsRaw, `"mcpServers"`) {
		t.Fatalf("Gemini settings.json 丢失无关字段:\n%s", settingsRaw)
	}
}

func TestGrokVisualRoundTripPreservesCommentsAndMCP(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	configPath := filepath.Join(home, ".grok", "config.toml")

	mustWriteFile(t, configPath, `# Grok Build 配置文件
[models]
default = "grok-4.7"

[model."grok-4.7"]
model = "grok-4.7"
base_url = "https://api.x.ai/v1"
name = "xAI"
api_key = "xai-old-key"
api_backend = "responses"
context_window = 500000

[mcp_servers.echo]
command = "echo"
`)

	agent := makeTestAgent(t, "grokbuild", home)
	v := ReadVisualConfig(agent)
	if v.Model != "grok-4.7" || v.BaseURL != "https://api.x.ai/v1" || v.APIKey != "xai-old-key" || v.WireAPI != "responses" {
		t.Fatalf("Grok 读取 Visual 异常: %+v", v)
	}

	err := ApplyVisualConfig(agent, VisualConfig{
		BaseURL: "https://relay.grok.example/v1",
		APIKey:  "xai-new-key",
		Model:   "grok-4.7-code",
		WireAPI: "responses",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyVisualConfig(grokbuild) 失败: %v", err)
	}

	updated := ReadVisualConfig(agent)
	if updated.BaseURL != "https://relay.grok.example/v1" || updated.APIKey != "xai-new-key" || updated.Model != "grok-4.7-code" {
		t.Fatalf("Grok 回读 Visual 不一致: %+v", updated)
	}

	raw := mustReadFile(t, configPath)
	if !strings.Contains(raw, "# Grok Build 配置文件") || !strings.Contains(raw, "[mcp_servers.echo]") {
		t.Fatalf("Grok 写回丢失注释或 mcp_servers 节:\n%s", raw)
	}
}

func TestOpenCodeVisualRoundTripPreservesJSONCCommentsAndPlugins(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	configPath := filepath.Join(home, ".config", "opencode", "opencode.jsonc")

	mustWriteFile(t, configPath, `{
  // 用户保留的顶层注释
  "$schema": "https://opencode.ai/config.json",
  "model": "custom/old-model",
  /* 供应商配置块注释 */
  "provider": {
    "custom": {
      // 保留中转地址说明
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "baseURL": "https://old.opencode.example/v1",
        "apiKey": "sk-oc-old",
      },
    },
  },
  // 保留插件列表
  "plugin": ["oh-my-openagent"],
}
`)

	agent := makeTestAgent(t, "opencode", home)
	v := ReadVisualConfig(agent)
	if v.Model != "custom/old-model" || v.BaseURL != "https://old.opencode.example/v1" || v.APIKey != "sk-oc-old" {
		t.Fatalf("OpenCode 读取 Visual 异常: %+v", v)
	}

	err := ApplyVisualConfig(agent, VisualConfig{
		BaseURL:   "https://new.opencode.example/v1",
		APIKey:    "sk-oc-new",
		Model:     "custom/claude-sonnet-4-5",
		FastModel: "custom/claude-haiku-4-5",
	}, snapDir, 10)
	if err != nil {
		t.Fatalf("ApplyVisualConfig(opencode) 失败: %v", err)
	}

	updated := ReadVisualConfig(agent)
	if updated.Model != "custom/claude-sonnet-4-5" || updated.FastModel != "custom/claude-haiku-4-5" || updated.BaseURL != "https://new.opencode.example/v1" || updated.APIKey != "sk-oc-new" {
		t.Fatalf("OpenCode 回读 Visual 不一致: %+v", updated)
	}

	raw := mustReadFile(t, configPath)
	for _, mustKeep := range []string{
		"// 用户保留的顶层注释",
		"/* 供应商配置块注释 */",
		"// 保留中转地址说明",
		"// 保留插件列表",
		`"oh-my-openagent"`,
		`"@ai-sdk/openai-compatible"`,
	} {
		if !strings.Contains(raw, mustKeep) {
			t.Fatalf("OpenCode 写回丢失内容 %q:\n%s", mustKeep, raw)
		}
	}
	if err := formats.Validate(formats.FormatJSONC, raw); err != nil {
		t.Fatalf("OpenCode 补丁后 JSONC 非法: %v\n%s", err, raw)
	}
}

func TestSaveRawConfigValidationAndSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	snapDir := filepath.Join(dir, "snaps")
	target := filepath.Join(dir, "settings.json")
	original := "{\n  \"model\": \"claude-sonnet-4-5\"\n}\n"
	mustWriteFile(t, target, original)

	// 非法 JSON 必须拦截，不得落盘也不得生成快照
	if err := SaveRawConfig("claude", target, formats.FormatJSON, "{invalid json", snapDir, 10); err == nil {
		t.Fatalf("非法 JSON 应被 SaveRawConfig 拦截")
	}
	if got := mustReadFile(t, target); got != original {
		t.Fatalf("语法拦截后原文件不应被修改，实际: %q", got)
	}
	snaps, err := appcfg.ListSnapshots(snapDir, "claude", target)
	if err != nil {
		t.Fatalf("ListSnapshots 失败: %v", err)
	}
	if len(snaps) != 0 {
		t.Fatalf("语法校验失败不应产生快照，实际 %d 个", len(snaps))
	}

	// 合法 JSON 写入应自动生成快照并原子更新目标文件
	nextContent := "{\n  \"model\": \"claude-opus-4-6\"\n}\n"
	if err := SaveRawConfig("claude", target, formats.FormatJSON, nextContent, snapDir, 10); err != nil {
		t.Fatalf("合法 JSON 保存失败: %v", err)
	}
	if got := mustReadFile(t, target); got != nextContent {
		t.Fatalf("保存后文件内容不匹配: %q", got)
	}
	snaps, err = appcfg.ListSnapshots(snapDir, "claude", target)
	if err != nil || len(snaps) != 2 || !snaps[0].IsBaseline {
		t.Fatalf("期望首次修改生成 1 份初始默认备份 + 1 份时间戳快照，实际 len=%d err=%v", len(snaps), err)
	}
	if snapRaw := mustReadFile(t, snaps[0].SnapPath); snapRaw != original {
		t.Fatalf("初始默认备份内容应等于写入前原内容，实际: %q", snapRaw)
	}
}

func TestConfigureGatewayRouteSwitchAndRevert(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")

	// 测试 Claude Code 切网关与回退直连
	claudePath := filepath.Join(home, ".claude", "settings.json")
	mustWriteFile(t, claudePath, `{
  "model": "claude-sonnet-4-5",
  "permissions": {"allow": ["Read"]},
  "env": {
    "ANTHROPIC_BASE_URL": "https://api.anthropic.com",
    "ANTHROPIC_AUTH_TOKEN": "sk-ant-real"
  }
}
`)
	claudeAgent := makeTestAgent(t, "claude", home)

	if err := ConfigureGatewayRoute(claudeAgent, appcfg.RouteRouting, "http://127.0.0.1:18787", "", "", snapDir, 10); err != nil {
		t.Fatalf("Claude 切入本地网关失败: %v", err)
	}
	gwVisual := ReadVisualConfig(claudeAgent)
	if !gwVisual.GatewayActive || gwVisual.BaseURL != "http://127.0.0.1:18787" || gwVisual.Model != "claude-sonnet-4-5" {
		t.Fatalf("Claude 切入网关后状态不符: %+v", gwVisual)
	}

	if err := ConfigureGatewayRoute(claudeAgent, appcfg.RouteDirect, "", "https://api.anthropic.com", "sk-ant-real", snapDir, 10); err != nil {
		t.Fatalf("Claude 回退直连失败: %v", err)
	}
	directVisual := ReadVisualConfig(claudeAgent)
	if directVisual.GatewayActive || directVisual.BaseURL != "https://api.anthropic.com" || directVisual.APIKey != "sk-ant-real" || directVisual.Model != "claude-sonnet-4-5" {
		t.Fatalf("Claude 回退直连后状态不符: %+v", directVisual)
	}
	if !strings.Contains(mustReadFile(t, claudePath), `"permissions"`) {
		t.Fatalf("Claude 切换网关后丢失 permissions 字段")
	}

	// 测试 Codex 切入聚合网关与回退直连
	codexConfig := filepath.Join(home, ".codex", "config.toml")
	codexAuth := filepath.Join(home, ".codex", "auth.json")
	mustWriteFile(t, codexConfig, "# codex keep comment\nmodel = \"gpt-5.4\"\n")
	mustWriteFile(t, codexAuth, "{\"OPENAI_API_KEY\": \"sk-openai-real\"}\n")
	codexAgent := makeTestAgent(t, "codex", home)

	if err := ConfigureGatewayRoute(codexAgent, appcfg.RouteAggregation, "http://127.0.0.1:18787/v1", "", "", snapDir, 10); err != nil {
		t.Fatalf("Codex 切入聚合网关失败: %v", err)
	}
	codexGW := ReadVisualConfig(codexAgent)
	if !codexGW.GatewayActive || codexGW.BaseURL != "http://127.0.0.1:18787/v1" || codexGW.Model != "gpt-5.4" {
		t.Fatalf("Codex 切入网关后状态不符: %+v", codexGW)
	}

	if err := ConfigureGatewayRoute(codexAgent, appcfg.RouteDirect, "", "https://api.openai.com/v1", "sk-openai-real", snapDir, 10); err != nil {
		t.Fatalf("Codex 回退直连失败: %v", err)
	}
	codexDirect := ReadVisualConfig(codexAgent)
	if codexDirect.GatewayActive || codexDirect.BaseURL != "https://api.openai.com/v1" || codexDirect.APIKey != "sk-openai-real" {
		t.Fatalf("Codex 回退直连后状态不符: %+v", codexDirect)
	}
	if !strings.Contains(mustReadFile(t, codexConfig), "# codex keep comment") {
		t.Fatalf("Codex 切网关丢失注释")
	}
}

func TestDiscoverAllTempDirAndCustomEntries(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(home, "AppData", "Roaming")
	xdgCfg := filepath.Join(home, ".config")
	xdgData := filepath.Join(home, ".local", "share")

	mustWriteFile(t, filepath.Join(home, ".claude", "settings.json"), `{
  "model": "claude-sonnet-4-5",
  "env": {
    "ANTHROPIC_BASE_URL": "https://relay.example",
    "ANTHROPIC_AUTH_TOKEN": "sk-test"
  }
}
`)
	// OpenCode 使用备选文件名 opencode.json 验证 AltRelPaths 探测
	mustWriteFile(t, filepath.Join(xdgCfg, "opencode", "opencode.json"), `{
  "model": "openai/gpt-5.4",
  "provider": {
    "openai": {
      "options": {
        "baseURL": "https://api.openai.com/v1",
        "apiKey": "sk-oc"
      }
    }
  }
}
`)

	customPath := filepath.Join(home, "my_agent", "config.yaml")
	mustWriteFile(t, customPath, "base_url: https://custom.example/v1\napi_key: sk-custom\nmodel: custom-model\n")

	overrideCodexDir := filepath.Join(home, "custom_codex_dir")
	mustWriteFile(t, filepath.Join(overrideCodexDir, "config.toml"), "model = \"gpt-5.4\"\n")

	envs := []envscan.Environment{
		{
			ID:           "test-win",
			Kind:         envscan.KindWindows,
			Label:        "测试环境",
			HomeDir:      home,
			AppDataDir:   appData,
			XDGConfigDir: xdgCfg,
			XDGDataDir:   xdgData,
			IsPrimary:    true,
			Available:    true,
		},
	}
	customEntries := []appcfg.CustomConfigEntry{
		{
			ID:            "my-yaml-agent",
			Name:          "自定义 YAML 代理",
			Group:         "内部工具",
			Path:          customPath,
			Format:        "yaml",
			ReloadCommand: "my-agent reload",
			EnvironmentID: "test-win",
		},
	}
	overrides := map[string]string{
		"codex": overrideCodexDir,
	}

	discovered := DiscoverAll(envs, customEntries, overrides)
	if len(discovered) != 91 {
		t.Fatalf("期望扫描出 90 个内置 + 1 个自定义共 91 项，实际 %d", len(discovered))
	}

	byID := map[string]DiscoveredAgent{}
	for _, a := range discovered {
		byID[a.Spec.ID] = a
	}

	claude := byID["claude"]
	if !claude.Installed || claude.Visual.Model != "claude-sonnet-4-5" || claude.Visual.BaseURL != "https://relay.example" {
		t.Fatalf("Claude 扫描结果异常: installed=%v visual=%+v", claude.Installed, claude.Visual)
	}

	// OpenCode 的 opencode.json 为 CLI/Desktop 共享配置：无 CLI 可执行文件与显式覆写时不误判已安装，但仍正常识别 AltRelPaths 与可视化配置
	opencode := byID["opencode"]
	if opencode.Installed || !strings.HasSuffix(opencode.PrimaryConfigPath, "opencode.json") || opencode.Visual.Model != "openai/gpt-5.4" {
		t.Fatalf("OpenCode 备选文件探测异常: installed=%v primary=%s visual=%+v", opencode.Installed, opencode.PrimaryConfigPath, opencode.Visual)
	}

	codex := byID["codex"]
	if !codex.Installed || filepath.Dir(codex.PrimaryConfigPath) != overrideCodexDir || codex.Visual.Model != "gpt-5.4" {
		t.Fatalf("Codex 路径覆盖探测异常: installed=%v primary=%s visual=%+v", codex.Installed, codex.PrimaryConfigPath, codex.Visual)
	}

	custom := byID["custom:my-yaml-agent"]
	if custom.Spec.Tier != TierCustom || !custom.Installed || custom.CustomEntry == nil || custom.Visual.Model != "custom-model" {
		t.Fatalf("自定义条目扫描异常: %+v", custom)
	}
}

func TestEvaluateReloadAndProcessDetection(t *testing.T) {
	t.Parallel()
	codexSpec, _ := FindSpec("codex")
	resIdle := EvaluateReload(DiscoveredAgent{Spec: codexSpec, Running: false})
	if resIdle.Kind != ReloadCLIRestart || resIdle.NeedsConfirm || resIdle.Command != "codex" {
		t.Fatalf("Codex 空闲重载建议异常: %+v", resIdle)
	}
	resRunning := EvaluateReload(DiscoveredAgent{Spec: codexSpec, Running: true})
	if resRunning.ActionLabel != "打开新终端会话" || resRunning.NeedsConfirm {
		t.Fatalf("Codex 运行态重载建议异常: %+v", resRunning)
	}

	desktopSpec, _ := FindSpec("claude_desktop")
	resDesktopRunning := EvaluateReload(DiscoveredAgent{Spec: desktopSpec, Running: true})
	if resDesktopRunning.Kind != ReloadAppRestart || !resDesktopRunning.NeedsConfirm {
		t.Fatalf("Claude Desktop 运行态应要求确认重启: %+v", resDesktopRunning)
	}

	claudeSpec, _ := FindSpec("claude")
	resHot := EvaluateReload(DiscoveredAgent{Spec: claudeSpec, Running: true})
	if resHot.Kind != ReloadHot || resHot.NeedsConfirm {
		t.Fatalf("Claude Code 应返回热加载结果: %+v", resHot)
	}

	// 验证纯 Go 进程枚举能检测到当前测试二进制自身且无异常阻塞
	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("获取当前测试可执行文件路径失败: %v", err)
	}
	pids := DetectRunningProcesses([]string{filepath.Base(exePath)})
	myPID := os.Getpid()
	foundSelf := false
	for _, pid := range pids {
		if pid == myPID {
			foundSelf = true
			break
		}
	}
	if !foundSelf {
		t.Fatalf("DetectRunningProcesses 未检测到当前测试进程 pid=%d (exe=%s, got=%v)", myPID, filepath.Base(exePath), pids)
	}
}

func makeTestAgent(t *testing.T, id, home string) DiscoveredAgent {
	t.Helper()
	spec, ok := FindSpec(id)
	if !ok {
		t.Fatalf("未找到测试 Agent 规格: %s", id)
	}
	env := envscan.Environment{
		ID:           "test",
		Kind:         envscan.KindWindows,
		Label:        "测试环境",
		HomeDir:      home,
		AppDataDir:   filepath.Join(home, "AppData", "Roaming"),
		XDGConfigDir: filepath.Join(home, ".config"),
		XDGDataDir:   filepath.Join(home, ".local", "share"),
		IsPrimary:    true,
		Available:    true,
	}
	return discoverSingleAgent(env, spec, nil, nil, nil, "")
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败 %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入测试文件失败 %s: %v", path, err)
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取文件失败 %s: %v", path, err)
	}
	return string(raw)
}
