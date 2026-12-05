package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

// TestAudit25OfficialProfileRestoresOAuthIdentity 验证完整配置方案同时保存并还原 Gemini 与 Claude 官方 OAuth 凭据且保留 MCP 配置（#4）
func TestAudit25OfficialProfileRestoresOAuthIdentity(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	snapDir := filepath.Join(tmp, "snaps")
	homeDir := filepath.Join(tmp, "home")

	env := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows Test",
		HomeDir: homeDir,
	}

	// 1. Gemini: oauth_creds.json + google_accounts.json
	gemDir := filepath.Join(homeDir, ".gemini")
	if err := os.MkdirAll(gemDir, 0o700); err != nil {
		t.Fatal(err)
	}
	gemEnv := filepath.Join(gemDir, ".env")
	gemSettings := filepath.Join(gemDir, "settings.json")
	gemOAuth := filepath.Join(gemDir, "oauth_creds.json")
	gemAccts := filepath.Join(gemDir, "google_accounts.json")
	_ = os.WriteFile(gemSettings, []byte(`{"security":{"auth":{"selectedType":"oauth-personal"}}}`), 0o600)
	_ = os.WriteFile(gemOAuth, []byte(`{"access_token":"tok-account-A","refresh_token":"ref-A"}`), 0o600)
	_ = os.WriteFile(gemAccts, []byte(`{"active":"alice@example.com"}`), 0o600)

	gemSpec, _ := FindSpec("gemini")
	gemAg := DiscoveredAgent{
		Key:       "windows:gemini",
		Spec:      gemSpec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: gemSpec.ConfigFiles[0], AbsPath: gemEnv, Exists: false, Format: formats.FormatEnv},
			{Spec: gemSpec.ConfigFiles[1], AbsPath: gemSettings, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: gemEnv,
	}

	profA, err := CaptureCurrentConfigProfile(dataDir, gemAg, "Gemini Official A", "")
	if err != nil {
		t.Fatalf("CaptureCurrentConfigProfile(gemini A): %v", err)
	}
	// 模拟登录账号 B
	_ = os.WriteFile(gemOAuth, []byte(`{"access_token":"tok-account-B","refresh_token":"ref-B"}`), 0o600)
	_ = os.WriteFile(gemAccts, []byte(`{"active":"bob@example.com"}`), 0o600)

	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, profA, gemAg); err != nil {
		t.Fatalf("SwitchToConfigProfile(gemini A): %v", err)
	}
	gotOAuth, _ := os.ReadFile(gemOAuth)
	gotAccts, _ := os.ReadFile(gemAccts)
	if !strings.Contains(string(gotOAuth), "tok-account-A") || !strings.Contains(string(gotAccts), "alice@example.com") {
		t.Fatalf("gemini OAuth not restored to Account A: oauth=%s accts=%s", string(gotOAuth), string(gotAccts))
	}

	// 2. Claude: .credentials.json + .claude.json#oauthAccount（同时保留 mcpServers 不被覆写）
	claudeDir := filepath.Join(homeDir, ".claude")
	_ = os.MkdirAll(claudeDir, 0o700)
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	claudeCreds := filepath.Join(claudeDir, ".credentials.json")
	claudeState := filepath.Join(homeDir, ".claude.json")
	_ = os.WriteFile(claudeSettings, []byte(`{"model":"claude-sonnet-4-5"}`), 0o600)
	_ = os.WriteFile(claudeCreds, []byte(`{"claudeAiOauth":{"accessToken":"claude-tok-A"}}`), 0o600)
	_ = os.WriteFile(claudeState, []byte(`{"mcpServers":{"my-mcp":{"command":"node"}},"oauthAccount":{"emailAddress":"alice@claude.test"}}`), 0o600)

	claudeSpec, _ := FindSpec("claude")
	claudeAg := DiscoveredAgent{
		Key:       "windows:claude",
		Spec:      claudeSpec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: claudeSpec.ConfigFiles[0], AbsPath: claudeSettings, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: claudeSettings,
	}

	claudeProfA, err := CaptureCurrentConfigProfile(dataDir, claudeAg, "Claude Official A", "")
	if err != nil {
		t.Fatalf("CaptureCurrentConfigProfile(claude A): %v", err)
	}
	// 登录账号 B 并新增另一个 MCP 服务
	_ = os.WriteFile(claudeCreds, []byte(`{"claudeAiOauth":{"accessToken":"claude-tok-B"}}`), 0o600)
	_ = os.WriteFile(claudeState, []byte(`{"mcpServers":{"my-mcp":{"command":"node"},"extra-mcp":{"command":"uvx"}},"oauthAccount":{"emailAddress":"bob@claude.test"}}`), 0o600)

	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, claudeProfA, claudeAg); err != nil {
		t.Fatalf("SwitchToConfigProfile(claude A): %v", err)
	}
	gotClaudeCreds, _ := os.ReadFile(claudeCreds)
	gotClaudeState, _ := os.ReadFile(claudeState)
	if !strings.Contains(string(gotClaudeCreds), "claude-tok-A") {
		t.Fatalf("claude .credentials.json not restored: %s", string(gotClaudeCreds))
	}
	if !strings.Contains(string(gotClaudeState), "alice@claude.test") || !strings.Contains(string(gotClaudeState), "extra-mcp") {
		t.Fatalf("claude .claude.json should restore oauthAccount A while preserving MCP servers, got: %s", string(gotClaudeState))
	}
}

// TestAudit25ProfileRollbackFailureIsReported 验证切换失败且回滚也失败时绝不吞错（#3）
func TestAudit25ProfileRollbackFailureIsReported(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	snapDir := filepath.Join(tmp, "snaps")
	homeDir := filepath.Join(tmp, "home")
	codexDir := filepath.Join(homeDir, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(codexDir, "config.toml")
	authPath := filepath.Join(codexDir, "auth.json")
	_ = os.WriteFile(cfgPath, []byte("model = \"gpt-5.2\"\n"), 0o600)
	_ = os.WriteFile(authPath, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"old"}`), 0o600)

	codexSpec, _ := FindSpec("codex")
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: homeDir}
	ag := DiscoveredAgent{
		Key:  "windows:codex",
		Spec: codexSpec,
		Env:  env,
		Files: []DiscoveredFile{
			{Spec: codexSpec.ConfigFiles[0], AbsPath: cfgPath, Exists: true, Format: formats.FormatTOML},
			{Spec: codexSpec.ConfigFiles[1], AbsPath: authPath, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: cfgPath,
	}

	// 确定性注入第 2 步写盘失败 + 回滚还原第 1 文件也失败，验证绝不吞掉回滚错误
	origWriteFn := profileWriteFileFn
	defer func() { profileWriteFileFn = origWriteFn }()
	writeStep := 0
	profileWriteFileFn = func(path string, data []byte, perm os.FileMode) error {
		writeStep++
		if writeStep == 1 {
			return origWriteFn(path, data, perm)
		}
		if writeStep == 2 {
			return os.ErrPermission
		}
		return os.ErrClosed
	}

	prof := ConfigProfile{
		ID:      "p-fail",
		AgentID: "codex",
		EnvID:   "windows",
		Name:    "Broken Target",
		Files: []ConfigProfileFile{
			{Role: "config", RelPath: ".codex/config.toml", Format: formats.FormatTOML, Exists: true, Content: "model = \"gpt-5.4\"\n"},
			{Role: "auth", RelPath: ".codex/auth.json", Format: formats.FormatJSON, Exists: true, Content: `{"auth_mode":"apikey","OPENAI_API_KEY":"new"}`},
		},
	}

	_, err := SwitchToConfigProfile(dataDir, snapDir, 5, prof, ag)
	if err == nil {
		t.Fatalf("expected SwitchToConfigProfile to fail when both write and rollback fail")
	}
	if !strings.Contains(err.Error(), "restore config.toml") {
		t.Fatalf("expected rollback failure details surfaced in error, got: %v", err)
	}
}
