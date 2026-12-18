//go:build windows

package registry

import (
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeAuthSafetyAgent(t *testing.T, id string, contents map[string]string) DiscoveredAgent {
	t.Helper()
	home := t.TempDir()
	spec, _ := FindSpec(id)
	ag := DiscoveredAgent{Key: "review:" + id, Spec: spec, Env: envscan.Environment{ID: "review", Kind: envscan.KindWindows, HomeDir: home}, Installed: true}
	paths := map[string]string{"settings": ".claude/settings.json", "config": ".codex/config.toml", "auth": ".codex/auth.json", "env": ".gemini/.env"}
	if id == "gemini" {
		paths["settings"] = ".gemini/settings.json"
	}
	for role, content := range contents {
		rel := paths[role]
		p := filepath.Join(home, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0700)
		os.WriteFile(p, []byte(content), 0600)
		f := formats.Detect(p)
		primary := (id == "claude" && role == "settings") || (id == "codex" && role == "config") || (id == "gemini" && role == "env")
		ag.Files = append(ag.Files, DiscoveredFile{Spec: ConfigFileSpec{Role: role, RelPath: rel, Format: f, Editable: true, Primary: primary}, AbsPath: p, Format: f, Exists: true})
		if primary {
			ag.PrimaryConfigPath = p
		}
	}
	ag.Visual = ReadVisualConfig(ag)
	return ag
}
func TestAuthSafetyCodexModelOnlyEditPreservesSelectedAuth(t *testing.T) {
	ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "model = \"old-model\"\nmodel_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = \"https://relay.example/v1\"\nenv_key = \"TEAM_KEY\"\nrequires_openai_auth = false\n", "auth": `{"auth_mode":"chatgpt","tokens":{"access_token":"personal-token"}}`})
	visual := ReadVisualConfig(ag)
	visual.Model = "new-model"
	if err := ApplyVisualConfig(ag, visual, t.TempDir(), 5); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(ag.PrimaryConfigPath)
	if !strings.Contains(string(raw), "TEAM_KEY") {
		t.Errorf("changing only model removed TEAM_KEY and selected personal auth.json: %s", raw)
	}
}
func TestAuthSafetyCodexNewRelayDropsPreviousBearer(t *testing.T) {
	ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "model_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = \"https://old.example/v1\"\nexperimental_bearer_token = \"old-provider-private-token\"\nrequires_openai_auth = false\n", "auth": "{}"})
	p, err := CreateUpstreamConfigProfile(t.TempDir(), ag, UpstreamProfileInput{Name: "new", BaseURL: "https://new.example/v1", APIKey: "new-key"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range p.Files {
		if f.Role == "config" && strings.Contains(f.Content, "old-provider-private-token") {
			t.Errorf("new endpoint retained previous provider bearer: %s", f.Content)
		}
	}
}
func TestAuthSafetyClaudeInheritedCloudFlag(t *testing.T) {
	ag := makeAuthSafetyAgent(t, "claude", map[string]string{"settings": "{}"})
	data := t.TempDir()
	p, err := CreateUpstreamConfigProfile(data, ag, UpstreamProfileInput{Name: "relay", BaseURL: "https://relay.example", APIKey: "fixture-key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SwitchToConfigProfile(data, t.TempDir(), 5, p, ag); err != nil {
		t.Fatal(err)
	}
	ag.Visual = ReadVisualConfig(ag)
	info := detectEndpointAuthWithEnv(ag, func(k string) string {
		if k == "CLAUDE_CODE_USE_BEDROCK" {
			return "1"
		}
		return ""
	})
	if info.Kind != AuthKindRelay {
		t.Errorf("new relay still selects inherited cloud mode: %s", info.Kind)
	}
}
func TestAuthSafetyWSLEnvInactiveFunction(t *testing.T) {
	env := envscan.Environment{ID: "wsl:fixture:user", Kind: envscan.KindWSL, HomeDir: t.TempDir()}
	InvalidateWSLEnvCache()
	defer InvalidateWSLEnvCache()
	os.WriteFile(filepath.Join(env.HomeDir, ".bashrc"), []byte("use_old_relay() {\n export ANTHROPIC_BASE_URL=https://inactive.example\n export ANTHROPIC_API_KEY=inactive-key\n}\n"), 0600)
	got := DetectEndpointAuth(DiscoveredAgent{Spec: AgentSpec{ID: "claude"}, Env: env})
	if got.KeyPresent {
		t.Errorf("unexecuted shell function classified as active credentials: kind=%s endpoint=%s", got.Kind, got.EffectiveEndpoint)
	}
}
func TestAuthSafetyWSLDiscoveryHonorsDefaultNode(t *testing.T) {
	home := t.TempDir()
	env := envscan.Environment{Kind: envscan.KindWSL, HomeDir: home, Distro: "fixture"}
	for _, v := range []string{"v20.0.0", "v22.0.0"} {
		p := filepath.Join(home, ".nvm", "versions", "node", v, "bin", "codex")
		os.MkdirAll(filepath.Dir(p), 0700)
		os.WriteFile(p, []byte("fixture"), 0600)
	}
	alias := filepath.Join(home, ".nvm", "alias", "default")
	os.MkdirAll(filepath.Dir(alias), 0700)
	os.WriteFile(alias, []byte("v20.0.0\n"), 0600)
	got := probeWSLCLIPath(env, "codex")
	if !strings.Contains(got, "v20.0.0") {
		t.Errorf("default v20.0.0 resolved to %s; batch explicitly pins this wrong path", got)
	}
}
func TestAuthSafetyVersionExitFailureNotSuccess(t *testing.T) {
	p := filepath.Join(t.TempDir(), "failed_version.cmd")
	os.WriteFile(p, []byte("@echo off\r\necho Node.js 18.0.0 is unsupported\r\nexit /b 1\r\n"), 0600)
	ag := DiscoveredAgent{Key: "fixture", Spec: AgentSpec{ID: "gemini"}, Env: envscan.Environment{Kind: envscan.KindWindows}, Installed: true, HasCLI: true, CLIPath: p}
	got := CheckAgentVersions(context.Background(), []DiscoveredAgent{ag}, VersionCheckOptions{LocalOnly: true})[ag.Key]
	if got.Error == "" {
		t.Errorf("failed process treated as success, installed=%q error=%q", got.InstalledVersion, got.Error)
	}
}
func TestAuthSafetyOutputChild(t *testing.T) {
	if os.Args[len(os.Args)-1] != "capture_child" {
		return
	}
	os.Stdout.Write([]byte("v1.2.3\n" + strings.Repeat("x", 128<<10)))
	os.Exit(0)
}
func TestAuthSafetyJobDrainsSuccessfulOutput(t *testing.T) {
	exe, _ := os.Executable()
	want := len("v1.2.3\n") + (128 << 10)
	for i := 0; i < 20; i++ {
		out, err := runHiddenCmdInJob(context.Background(), 3*time.Second, "", exe, "-test.run=^TestAuthSafetyOutputChild$", "capture_child")
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != want {
			t.Errorf("run %d: successful output truncated: got %d want %d", i, len(out), want)
			return
		}
	}
}
func TestAuthSafetyCodexCustomAuthDefaultFalse(t *testing.T) {
	ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "model_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = \"https://relay.example/v1\"\n", "auth": `{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-token"}}`})
	got := detectEndpointAuthWithEnv(ag, nil)
	if got.MethodCode == "chatgpt_oauth" {
		t.Errorf("provider with default requires_openai_auth=false incorrectly reported using OAuth: %+v", got)
	}
}

func TestCodexAuthIntentAndMetadataPreservation(t *testing.T) {
	t.Run("metadata_preserves_builtin_endpoint", func(t *testing.T) {
		ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "# retain\nmodel = \"old\"\nopenai_base_url = \"https://relay.example/v1\"\n", "auth": `{"auth_mode":"chatgpt","tokens":{"access_token":"personal"}}`})
		before, _ := os.ReadFile(resolveCodexAuthPath(ag, ag.PrimaryConfigPath))
		v := ReadVisualConfig(ag)
		v.Model = "new"
		if err := ApplyVisualConfig(ag, v, t.TempDir(), 5); err != nil {
			t.Fatal(err)
		}
		cfg, _ := os.ReadFile(ag.PrimaryConfigPath)
		after, _ := os.ReadFile(resolveCodexAuthPath(ag, ag.PrimaryConfigPath))
		if string(before) != string(after) || !strings.Contains(string(cfg), "openai_base_url") || strings.Contains(string(cfg), "model_provider") {
			t.Fatal("metadata edit changed endpoint or credentials")
		}
	})
	t.Run("new_endpoint_without_explicit_credentials", func(t *testing.T) {
		ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "model_provider = \"relay\"\n[model_providers.relay]\nbase_url = \"https://old.example/v1\"\nrequires_openai_auth = true\n", "auth": `{"auth_mode":"chatgpt","tokens":{"access_token":"personal"}}`})
		v := ReadVisualConfig(ag)
		v.BaseURL = "https://new.example/v1"
		if err := ApplyVisualConfig(ag, v, t.TempDir(), 5); err != nil {
			t.Fatal(err)
		}
		cfg, _ := os.ReadFile(ag.PrimaryConfigPath)
		if !strings.Contains(string(cfg), "requires_openai_auth = false") {
			t.Fatalf("new address reused authentication: %s", cfg)
		}
	})
	t.Run("explicit_key_overrides_inherited_oauth_mode", func(t *testing.T) {
		ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "model_provider = \"relay\"\n[model_providers.relay]\nbase_url = \"https://old.example/v1\"\nrequires_openai_auth = true\n", "auth": `{"auth_mode":"chatgpt","tokens":{"access_token":"personal"}}`})
		v := ReadVisualConfig(ag)
		v.APIKey = "new-key"
		if err := ApplyVisualConfig(ag, v, t.TempDir(), 5); err != nil {
			t.Fatal(err)
		}
		next := ReadVisualConfig(ag)
		if next.APIKey != "new-key" || normalizeCodexAuthMode(next.AuthMode) != "api_key" {
			t.Fatal("new key ignored")
		}
	})
	t.Run("same_host_path_edit_preserves_env_key_and_updates_catalog", func(t *testing.T) {
		ag := makeAuthSafetyAgent(t, "codex", map[string]string{
			"config": "model = \"gpt-5.4\"\nmodel_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = \"https://relay.example/v1\"\nmodel_catalog_url = \"https://relay.example/v1/models\"\nenv_key = \"TEAM_KEY\"\nrequires_openai_auth = false\n",
			"auth":   `{"auth_mode":"chatgpt","tokens":{"access_token":"personal"}}`,
		})
		v := ReadVisualConfig(ag)
		v.BaseURL = "https://relay.example/codex/v1"
		v.CodexCatalogURL = "https://relay.example/codex/v1/models"
		if err := ApplyVisualConfig(ag, v, t.TempDir(), 5); err != nil {
			t.Fatal(err)
		}
		cfg, _ := os.ReadFile(ag.PrimaryConfigPath)
		text := string(cfg)
		if !strings.Contains(text, `base_url = "https://relay.example/codex/v1"`) {
			t.Fatalf("base_url not updated: %s", text)
		}
		if !strings.Contains(text, `model_catalog_url = "https://relay.example/codex/v1/models"`) {
			t.Fatalf("model_catalog_url not updated: %s", text)
		}
		if !strings.Contains(text, `env_key = "TEAM_KEY"`) {
			t.Fatalf("same-host path edit deleted env_key: %s", text)
		}

		// Profile update path must also preserve env_key on same-host path change and clear it on host change.
		data := t.TempDir()
		saved, err := CaptureCurrentConfigProfile(data, ag, "Relay", "")
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateUpstreamConfigProfile(data, saved.ID, ag, UpstreamProfileInput{
			Name:    "Relay",
			BaseURL: "https://relay.example/v2/codex",
			Model:   "gpt-5.4",
		})
		if err != nil {
			t.Fatal(err)
		}
		var cfgContent string
		for _, f := range updated.Files {
			if f.Role == "config" {
				cfgContent = f.Content
			}
		}
		if !strings.Contains(cfgContent, `base_url = "https://relay.example/v2/codex"`) || !strings.Contains(cfgContent, `env_key = "TEAM_KEY"`) {
			t.Fatalf("UpdateUpstreamConfigProfile same-host path edit dropped env_key or url: %s", cfgContent)
		}

		switchedHost, err := UpdateUpstreamConfigProfile(data, saved.ID, ag, UpstreamProfileInput{
			Name:    "Relay",
			BaseURL: "https://other.example/v1",
			Model:   "gpt-5.4",
		})
		if err != nil {
			t.Fatal(err)
		}
		cfgContent = ""
		for _, f := range switchedHost.Files {
			if f.Role == "config" {
				cfgContent = f.Content
			}
		}
		if strings.Contains(cfgContent, "TEAM_KEY") {
			t.Fatalf("cross-host edit must clear old env_key: %s", cfgContent)
		}
	})
	t.Run("new_profile_removes_nested_credentials", func(t *testing.T) {
		ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "model_provider = \"relay\"\n[model_providers.relay]\nbase_url = \"https://old.example/v1\"\n[model_providers.relay.auth]\ncommand = \"old-command\"\nargs = [\n \"old-secret\",\n]\n[model_providers.relay.auth.env]\nSECRET = \"old-env-secret\"\n[model_providers.relay.http_headers]\nAuthorization = \"Bearer old-header-secret\"\n[mcp_servers.keep]\ncommand = \"keep-mcp\"\n", "auth": "{}"})
		profile, err := CreateUpstreamConfigProfile(t.TempDir(), ag, UpstreamProfileInput{Name: "new", BaseURL: "https://new.example/v1", APIKey: "new-key"})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range profile.Files {
			if f.Role == "config" {
				if strings.Contains(f.Content, "old-") || !strings.Contains(f.Content, "keep-mcp") {
					t.Fatalf("credential cleanup or MCP preservation failed: %s", f.Content)
				}
			}
		}
	})
}

func TestCodexOfficialProfileRequiresExplicitOAuth(t *testing.T) {
	for _, mode := range []string{"", "none", "chatgpt"} {
		t.Run("mode_"+mode, func(t *testing.T) {
			ag := makeAuthSafetyAgent(t, "codex", map[string]string{"config": "model_provider = \"relay\"\n[model_providers.relay]\nbase_url = \"https://old.example/v1\"\nrequires_openai_auth = true\n", "auth": `{"auth_mode":"chatgpt","tokens":{"access_token":"personal"}}`})
			data := t.TempDir()
			profile, err := CreateUpstreamConfigProfile(data, ag, UpstreamProfileInput{Name: "official", OfficialDefault: true, AuthMode: mode})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := SwitchToConfigProfile(data, t.TempDir(), 5, profile, ag); err != nil {
				t.Fatal(err)
			}
			next := ReadVisualConfig(ag)
			if mode == "chatgpt" {
				if normalizeCodexAuthMode(next.AuthMode) != "chatgpt" {
					t.Fatal("explicit OAuth was not selected")
				}
			} else if normalizeCodexAuthMode(next.AuthMode) != "none" {
				t.Fatalf("implicit credential reuse: %s", next.AuthMode)
			}
		})
	}
}
