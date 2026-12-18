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

	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

func TestDetectEndpointAuthOfficialMatrix(t *testing.T) {
	tmp := t.TempDir()
	env := envscan.Environment{
		ID:           "windows",
		Kind:         envscan.KindWindows,
		Label:        "Windows Test",
		HomeDir:      tmp,
		AppDataDir:   filepath.Join(tmp, "AppData", "Roaming"),
		XDGConfigDir: filepath.Join(tmp, ".config"),
		XDGDataDir:   filepath.Join(tmp, ".local", "share"),
		IsPrimary:    true,
		Available:    true,
	}

	// 1. Claude Code: Official OAuth (Claude.ai Max 20x)
	claudeDir := filepath.Join(tmp, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"model":"claude-sonnet-4-5"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeSpec, _ := FindSpec("claude")
	claudeAg := DiscoveredAgent{
		Key:       "windows:claude",
		Spec:      claudeSpec,
		Env:       env,
		Installed: true,
		HasCLI:    true,
		Files: []DiscoveredFile{
			{Spec: claudeSpec.ConfigFiles[0], AbsPath: claudeSettings, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: claudeSettings,
		OAuth: &OAuthAccount{
			Provider:   "Anthropic Claude",
			Account:    "dev@example.com",
			Plan:       "Max 20x",
			Active:     true,
			SourcePath: filepath.Join(claudeDir, ".credentials.json"),
		},
	}
	claudeAg.Visual = ReadVisualConfig(claudeAg)
	info := detectEndpointAuthWithEnv(claudeAg, nil)
	if info.Kind != AuthKindOfficialOAuth || info.MethodCode != "claude_oauth" || !info.IsOfficial || info.EffectiveEndpoint != "https://api.anthropic.com" || info.MethodDetail != "Max 20x" {
		t.Fatalf("claude official oauth mismatch: %+v", info)
	}

	// 2. Claude Code: AWS Bedrock via settings.json env
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"CLAUDE_CODE_USE_BEDROCK":"1","AWS_REGION":"us-west-2","AWS_BEARER_TOKEN_BEDROCK":"bedrock-secret-123456"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeAg.Visual = ReadVisualConfig(claudeAg)
	info = detectEndpointAuthWithEnv(claudeAg, nil)
	if info.Kind != AuthKindCloudBedrock || info.MethodCode != "bedrock" || !strings.Contains(info.EffectiveEndpoint, "us-west-2") || info.MethodDetail != "AWS_BEARER_TOKEN_BEDROCK" {
		t.Fatalf("claude bedrock mismatch: %+v", info)
	}

	// 3. Claude Code: Third-party Relay with ANTHROPIC_AUTH_TOKEN
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://relay.example.com/anthropic","ANTHROPIC_AUTH_TOKEN":"sk-relay-abcdef123456"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeAg.Visual = ReadVisualConfig(claudeAg)
	info = detectEndpointAuthWithEnv(claudeAg, nil)
	if info.Kind != AuthKindRelay || info.IsOfficial || info.MethodCode != "auth_token" || info.EffectiveEndpoint != "https://relay.example.com/anthropic" || !info.KeyPresent {
		t.Fatalf("claude relay mismatch: %+v", info)
	}

	// 4. Codex CLI: ChatGPT Plus OAuth (auth_mode=chatgpt -> chatgpt.com/backend-api/codex)
	codexDir := filepath.Join(tmp, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	codexCfg := filepath.Join(codexDir, "config.toml")
	codexAuth := filepath.Join(codexDir, "auth.json")
	if err := os.WriteFile(codexCfg, []byte("model = \"gpt-5.4\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexAuth, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"tok","refresh_token":"ref"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codexSpec, _ := FindSpec("codex")
	codexAg := DiscoveredAgent{
		Key:       "windows:codex",
		Spec:      codexSpec,
		Env:       env,
		Installed: true,
		HasCLI:    true,
		Files: []DiscoveredFile{
			{Spec: codexSpec.ConfigFiles[0], AbsPath: codexCfg, Exists: true, Format: formats.FormatTOML},
			{Spec: codexSpec.ConfigFiles[1], AbsPath: codexAuth, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: codexCfg,
		OAuth: &OAuthAccount{
			Provider: "OpenAI ChatGPT",
			Account:  "user@openai.test",
			Plan:     "ChatGPT Plus",
			Active:   true,
		},
	}
	codexAg.Visual = ReadVisualConfig(codexAg)
	info = detectEndpointAuthWithEnv(codexAg, nil)
	if info.Kind != AuthKindOfficialOAuth || info.MethodCode != "chatgpt_oauth" || info.EffectiveEndpoint != "https://chatgpt.com/backend-api/codex" || info.MethodDetail != "ChatGPT Plus" {
		t.Fatalf("codex chatgpt oauth mismatch: %+v", info)
	}

	// 5. Codex CLI: Official API Key mode (auth_mode=apikey -> api.openai.com/v1)
	if err := os.WriteFile(codexAuth, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-proj-1234567890"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codexAg.Visual = ReadVisualConfig(codexAg)
	info = detectEndpointAuthWithEnv(codexAg, nil)
	if info.Kind != AuthKindOfficialAPIKey || info.MethodCode != "api_key" || info.EffectiveEndpoint != "https://api.openai.com/v1" {
		t.Fatalf("codex official api key mismatch: %+v", info)
	}

	// 6. Grok Build: Host XAI_API_KEY env var
	grokSpec, _ := FindSpec("grokbuild")
	grokAg := DiscoveredAgent{
		Key:       "windows:grokbuild",
		Spec:      grokSpec,
		Env:       env,
		Installed: true,
		HasCLI:    true,
	}
	info = detectEndpointAuthWithEnv(grokAg, func(k string) string {
		if k == "XAI_API_KEY" {
			return "xai-test-key-123456"
		}
		return ""
	})
	if info.Kind != AuthKindOfficialEnvKey || info.MethodCode != "env_key" || info.MethodDetail != "XAI_API_KEY" || info.EffectiveEndpoint != "https://api.x.ai/v1" {
		t.Fatalf("grok env key mismatch: %+v", info)
	}

	// 7. Gemini CLI: Google OAuth vs Vertex AI
	geminiDir := filepath.Join(tmp, ".gemini")
	if err := os.MkdirAll(geminiDir, 0o700); err != nil {
		t.Fatal(err)
	}
	geminiEnv := filepath.Join(geminiDir, ".env")
	geminiSettings := filepath.Join(geminiDir, "settings.json")
	if err := os.WriteFile(geminiSettings, []byte(`{"security":{"auth":{"selectedType":"vertex-ai"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	geminiSpec, _ := FindSpec("gemini")
	geminiAg := DiscoveredAgent{
		Key:       "windows:gemini",
		Spec:      geminiSpec,
		Env:       env,
		Installed: true,
		HasCLI:    true,
		Files: []DiscoveredFile{
			{Spec: geminiSpec.ConfigFiles[0], AbsPath: geminiEnv, Exists: false, Format: formats.FormatEnv},
			{Spec: geminiSpec.ConfigFiles[1], AbsPath: geminiSettings, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: geminiEnv,
	}
	geminiAg.Visual = ReadVisualConfig(geminiAg)
	info = detectEndpointAuthWithEnv(geminiAg, func(k string) string {
		if k == "GOOGLE_CLOUD_PROJECT" {
			return "my-gcp-proj"
		}
		return ""
	})
	if info.Kind != AuthKindCloudVertex || !strings.Contains(info.EffectiveEndpoint, "my-gcp-proj") {
		t.Fatalf("gemini vertex mismatch: %+v", info)
	}
}

func TestCreateUpstreamConfigProfileSynthesizesWithoutMutatingLive(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	snapDir := filepath.Join(tmp, "snaps")
	homeDir := filepath.Join(tmp, "home")
	claudeDir := filepath.Join(homeDir, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}

	settingsPath := filepath.Join(claudeDir, "settings.json")
	origSettings := "{\n  \"permissions\": {\"defaultMode\": \"acceptEdits\"},\n  \"model\": \"claude-sonnet-4-5\"\n}\n"
	if err := os.WriteFile(settingsPath, []byte(origSettings), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows Test",
		HomeDir: homeDir,
	}
	claudeSpec, _ := FindSpec("claude")
	ag := DiscoveredAgent{
		Key:       "windows:claude",
		Spec:      claudeSpec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: claudeSpec.ConfigFiles[0], AbsPath: settingsPath, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: settingsPath,
	}

	// 先保存官方当前方案
	origProf, err := CaptureCurrentConfigProfile(dataDir, ag, "官方默认", "")
	if err != nil {
		t.Fatalf("CaptureCurrentConfigProfile: %v", err)
	}

	// 合成一个新的中转上游方案，绝不修改当前磁盘文件
	relayProf, err := CreateUpstreamConfigProfile(dataDir, ag, UpstreamProfileInput{
		Name:      "中转站 A",
		BaseURL:   "https://api.relay-a.example",
		APIKey:    "sk-relay-a-99999",
		Model:     "claude-opus-4-6",
		FastModel: "claude-haiku-4-5",
		AuthMode:  "auth_token",
	})
	if err != nil {
		t.Fatalf("CreateUpstreamConfigProfile: %v", err)
	}
	if relayProf.BaseURL != "https://api.relay-a.example" || relayProf.Model != "claude-opus-4-6" || relayProf.Kind != "custom" {
		t.Fatalf("unexpected relay profile metadata: %+v", relayProf)
	}

	// 确认真实磁盘文件未被修改
	liveAfterCreate, _ := os.ReadFile(settingsPath)
	if string(liveAfterCreate) != origSettings {
		t.Fatalf("CreateUpstreamConfigProfile unexpectedly mutated live file:\n%s", string(liveAfterCreate))
	}

	// 切换到中转方案：验证权限字段被保留、上游 URL 与密钥生效
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, relayProf, ag); err != nil {
		t.Fatalf("SwitchToConfigProfile(relay): %v", err)
	}
	liveRelay, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(liveRelay), "https://api.relay-a.example") ||
		!strings.Contains(string(liveRelay), "acceptEdits") ||
		!strings.Contains(string(liveRelay), "sk-relay-a-99999") {
		t.Fatalf("switched relay config missing expected fields:\n%s", string(liveRelay))
	}

	// 切回官方默认方案：完全无损还原
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, origProf, ag); err != nil {
		t.Fatalf("SwitchToConfigProfile(orig): %v", err)
	}
	liveRestored, _ := os.ReadFile(settingsPath)
	if string(liveRestored) != origSettings {
		t.Fatalf("restored config mismatch:\ngot:\n%s\nwant:\n%s", string(liveRestored), origSettings)
	}
}

func TestVersionCheckAndChannelAwareUpdateOptions(t *testing.T) {
	ClearLatestVersionCache()
	defer ClearLatestVersionCache()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/claude/latest":
			_, _ = w.Write([]byte("2.1.336\n"))
		case "/codex/releases/latest":
			_, _ = w.Write([]byte(`{"tag_name":"rust-v0.175.0","html_url":"https://github.com/openai/codex/releases/tag/rust-v0.175.0"}`))
		case "/grok/stable":
			_, _ = w.Write([]byte("1.0.100\n"))
		case "/cursor/update":
			_, _ = w.Write([]byte(`{"version":"3.32.25"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11"}
	claudeSpec, _ := FindSpec("claude")
	codexSpec, _ := FindSpec("codex")
	grokSpec, _ := FindSpec("grokbuild")
	cursorSpec, _ := FindSpec("cursor")

	agents := []DiscoveredAgent{
		{
			Key:           "windows:claude",
			Spec:          claudeSpec,
			Env:           winEnv,
			Installed:     true,
			HasCLI:        false,
			HasDesktopApp: true,
			AppVersion:    "2.1.318",
			CLIPath:       `C:\Users\demo\.local\bin\claude.exe`,
		},
		{
			Key:           "windows:codex",
			Spec:          codexSpec,
			Env:           winEnv,
			Installed:     true,
			HasCLI:        false,
			HasDesktopApp: true,
			AppVersion:    "0.175.0",
			CLIPath:       `C:\Users\demo\AppData\Roaming\npm\codex.cmd`,
		},
		{
			Key:           "windows:grokbuild",
			Spec:          grokSpec,
			Env:           winEnv,
			Installed:     true,
			HasCLI:        false,
			HasDesktopApp: true,
			AppVersion:    "1.0.95",
			CLIPath:       `C:\Users\demo\AppData\Local\Microsoft\WinGet\Packages\xAI.GrokBuild_Microsoft.Winget.Source_8wekyb3d8bbwe\grok.exe`,
		},
		{
			Key:           "windows:cursor",
			Spec:          cursorSpec,
			Env:           winEnv,
			Installed:     true,
			HasDesktopApp: true,
			AppVersion:    "3.32.20",
		},
	}

	res := CheckAgentVersions(context.Background(), agents, VersionCheckOptions{
		ForceRemote: true,
		HTTPClient:  srv.Client(),
		TestEndpoints: map[string]string{
			"claude_gcs":   srv.URL + "/claude/latest",
			"codex_github": srv.URL + "/codex/releases/latest",
			"grok_stable":  srv.URL + "/grok/stable",
			"cursor_api":   srv.URL + "/cursor/update",
		},
	})

	if cl := res["windows:claude"]; !cl.HasUpdate || cl.LatestVersion != "2.1.336" || cl.InstalledVersion != "2.1.318" {
		t.Fatalf("expected claude update 2.1.318 -> 2.1.336, got %+v", cl)
	}
	if cx := res["windows:codex"]; cx.HasUpdate || cx.LatestVersion != "" {
		t.Fatalf("Codex Desktop must not compare against CLI releases: %+v", cx)
	}
	if gk := res["windows:grokbuild"]; !gk.HasUpdate || gk.LatestVersion != "1.0.100" {
		t.Fatalf("expected grokbuild update 1.0.95 -> 1.0.100, got %+v", gk)
	}
	if cu := res["windows:cursor"]; !cu.HasUpdate || cu.LatestVersion != "3.32.25" {
		t.Fatalf("expected cursor update 3.32.20 -> 3.32.25, got %+v", cu)
	}

	// 验证安装通道识别与首选官方更新命令匹配
	grokWinGet := agents[2]
	grokWinGet.HasCLI = true
	if ch := DetectInstallChannel(grokWinGet); ch != "winget" {
		t.Fatalf("grok winget channel = %q, want winget", ch)
	}
	grokOpts := BuildAgentUpdateOptions(grokWinGet, "winget")
	if len(grokOpts) == 0 || !grokOpts[0].Recommended || !strings.Contains(grokOpts[0].Command, "winget upgrade --id xAI.GrokBuild") {
		t.Fatalf("unexpected grok winget update options: %+v", grokOpts)
	}

	codexPnpm := agents[1]
	codexPnpm.HasCLI = true
	codexPnpm.CLIPath = `C:\Users\demo\AppData\Local\pnpm\codex.cmd`
	if ch := DetectInstallChannel(codexPnpm); ch != "pnpm" {
		t.Fatalf("codex pnpm channel = %q, want pnpm", ch)
	}
	codexOpts := BuildAgentUpdateOptions(codexPnpm, "pnpm")
	if len(codexOpts) == 0 || !codexOpts[0].Recommended || !strings.Contains(codexOpts[0].Command, "pnpm add -g @openai/codex@latest") {
		t.Fatalf("unexpected codex pnpm update options: %+v", codexOpts)
	}
}

func TestAntigravityCLIOAuthTokenDetection(t *testing.T) {
	home := t.TempDir()
	tokPath := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(tokPath), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := `{
		"token": {
			"access_token": "ya29.test_access_token",
			"token_type": "Bearer",
			"refresh_token": "1//test_refresh_token",
			"expiry": "2099-12-04T17:49:33+08:00",
			"expires_in": 3599
		},
		"auth_method": "consumer",
		"id_token_email": "agy.user@gmail.com"
	}`
	if err := os.WriteFile(tokPath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{
		ID:      "wsl:ubuntu-24.04:root",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu-24.04",
		HomeDir: home,
	}
	InvalidateWSLEnvCache()
	defer InvalidateWSLEnvCache()
	wslEnvCacheMu.Lock()
	wslEnvCache[env.ID+"|"+filepath.Clean(env.HomeDir)] = cachedWSLEnv{vars: map[string]string{}, fetchedAt: time.Now()}
	wslEnvCacheMu.Unlock()
	oa := DetectOAuthAccount(env, "antigravity_cli")
	if oa == nil || !oa.Active {
		t.Fatalf("expected active Antigravity CLI OAuth account, got %+v", oa)
	}
	if oa.Account != "agy.user@gmail.com" || !oa.HasRefreshToken || oa.Expired || oa.Plan != "Consumer" {
		t.Fatalf("unexpected Antigravity CLI OAuth fields: %+v", oa)
	}
	// Antigravity IDE (state.vscdb) must NOT misread CLI's antigravity-oauth-token
	if ideOA := DetectOAuthAccount(env, "antigravity"); ideOA != nil {
		t.Fatalf("antigravity IDE must not pick up agy CLI oauth token, got %+v", ideOA)
	}

	agySpec, ok := FindSpec("antigravity_cli")
	if !ok {
		t.Fatal("antigravity_cli spec not found")
	}
	ag := DiscoveredAgent{
		Key:       env.ID + ":antigravity_cli",
		Spec:      agySpec,
		Env:       env,
		Installed: true,
		OAuth:     oa,
	}
	auth := DetectEndpointAuth(ag)
	if auth.Kind != AuthKindOfficialOAuth || auth.MethodCode != "google_oauth" || auth.CredentialSource != "antigravity-oauth-token" || auth.AccountLabel != "agy.user@gmail.com" {
		t.Fatalf("unexpected Antigravity CLI EndpointAuthInfo: %+v", auth)
	}
}

func TestBuildVersionHTTPClientSafeWithWrappedDefaultTransport(t *testing.T) {
	orig := http.DefaultTransport
	defer func() { http.DefaultTransport = orig }()

	// 模拟 Dev 模式 devnet.InstallDefaultTransport() 将 http.DefaultTransport 替换为自定义 RoundTripper
	http.DefaultTransport = devnet.WrapTransport(devnet.SourceHTTP, orig)
	client := buildVersionHTTPClient(5 * time.Second)
	if client == nil || client.Transport == nil {
		t.Fatal("expected non-nil version HTTP client when DefaultTransport is wrapped")
	}
}

func TestResolveEffectiveProtocolAndVendorRefinement(t *testing.T) {
	tmp := t.TempDir()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: tmp}

	claudeSpec, _ := FindSpec("claude")
	codexSpec, _ := FindSpec("codex")
	grokSpec, _ := FindSpec("grokbuild")
	geminiSpec, _ := FindSpec("gemini")
	kiroSpec, _ := FindSpec("kiro")
	cursorSpec, _ := FindSpec("cursor")
	agySpec, _ := FindSpec("antigravity")
	ocSpec, _ := FindSpec("opencode")

	// 1. Claude official / vendor / Bedrock
	code, lbl, wire := ResolveEffectiveProtocol(DiscoveredAgent{Spec: claudeSpec, Env: env}, EndpointAuthInfo{Kind: AuthKindOfficialOAuth, EffectiveEndpoint: "https://api.anthropic.com"})
	if code != "claude_messages" || lbl != "Claude Messages" || wire != "/v1/messages" {
		t.Fatalf("claude official protocol mismatch: %q %q %q", code, lbl, wire)
	}
	code, lbl, _ = ResolveEffectiveProtocol(DiscoveredAgent{Spec: claudeSpec, Env: env}, EndpointAuthInfo{Kind: AuthKindRelay, EffectiveEndpoint: "https://api.deepseek.com/anthropic"})
	if code != "deepseek_messages" || lbl != "DeepSeek Messages" {
		t.Fatalf("claude deepseek protocol mismatch: %q %q", code, lbl)
	}
	code, lbl, _ = ResolveEffectiveProtocol(DiscoveredAgent{Spec: claudeSpec, Env: env}, EndpointAuthInfo{Kind: AuthKindRelay, EffectiveEndpoint: "https://open.bigmodel.cn/api/anthropic"})
	if code != "glm_messages" || lbl != "GLM Messages" {
		t.Fatalf("claude glm protocol mismatch: %q %q", code, lbl)
	}
	code, lbl, _ = ResolveEffectiveProtocol(DiscoveredAgent{Spec: claudeSpec, Env: env}, EndpointAuthInfo{Kind: AuthKindCloudBedrock})
	if code != "bedrock" || lbl != "AWS Bedrock" {
		t.Fatalf("claude bedrock protocol mismatch: %q %q", code, lbl)
	}

	// 2. Codex locks strictly to OpenAI Responses (even if legacy wire_api=chat is present); Grok Build supports chat_completions / messages fallback
	code, lbl, wire = ResolveEffectiveProtocol(DiscoveredAgent{Spec: codexSpec, Env: env}, EndpointAuthInfo{Kind: AuthKindOfficialAPIKey, EffectiveEndpoint: "https://api.openai.com/v1"})
	if code != "openai_responses" || lbl != "OpenAI Responses" || wire != "/v1/responses" {
		t.Fatalf("codex responses mismatch: %q %q %q", code, lbl, wire)
	}
	code, lbl, wire = ResolveEffectiveProtocol(DiscoveredAgent{Spec: codexSpec, Env: env, Visual: VisualConfig{WireAPI: "chat"}}, EndpointAuthInfo{Kind: AuthKindRelay, EffectiveEndpoint: "https://relay.example.com/v1"})
	if code != "openai_responses" || lbl != "OpenAI Responses" || wire != "/v1/responses" {
		t.Fatalf("codex must lock to responses protocol, got: %q %q %q", code, lbl, wire)
	}
	code, lbl, wire = ResolveEffectiveProtocol(DiscoveredAgent{Spec: grokSpec, Env: env, Visual: VisualConfig{WireAPI: "chat_completions"}}, EndpointAuthInfo{Kind: AuthKindRelay, EffectiveEndpoint: "https://relay.example.com/v1"})
	if code != "openai_chat_completions" || lbl != "OpenAI Chat" || wire != "/v1/chat/completions" {
		t.Fatalf("grok chat_completions override mismatch: %q %q %q", code, lbl, wire)
	}
	code, lbl, wire = ResolveEffectiveProtocol(DiscoveredAgent{Spec: grokSpec, Env: env, Visual: VisualConfig{WireAPI: "messages"}}, EndpointAuthInfo{Kind: AuthKindRelay, EffectiveEndpoint: "https://relay.example.com/v1"})
	if code != "claude_messages" || lbl != "Claude Messages" || wire != "/v1/messages" {
		t.Fatalf("grok messages override mismatch: %q %q %q", code, lbl, wire)
	}

	// 3. Dedicated native clients aligned with llysc catalog
	if c, _, _ := ResolveEffectiveProtocol(DiscoveredAgent{Spec: grokSpec, Env: env}, EndpointAuthInfo{}); c != "grok_responses" {
		t.Fatalf("grok protocol = %q, want grok_responses", c)
	}
	if c, _, _ := ResolveEffectiveProtocol(DiscoveredAgent{Spec: geminiSpec, Env: env}, EndpointAuthInfo{}); c != "gemini_generate" {
		t.Fatalf("gemini protocol = %q, want gemini_generate", c)
	}
	if c, _, w := ResolveEffectiveProtocol(DiscoveredAgent{Spec: kiroSpec, Env: env}, EndpointAuthInfo{}); c != "kiro" || w != "AWS EventStream" {
		t.Fatalf("kiro protocol = %q (%q), want kiro/AWS EventStream", c, w)
	}
	if c, _, w := ResolveEffectiveProtocol(DiscoveredAgent{Spec: cursorSpec, Env: env}, EndpointAuthInfo{}); c != "cursor" || w != "Connect / Protobuf" {
		t.Fatalf("cursor protocol = %q (%q), want cursor/Connect / Protobuf", c, w)
	}
	if c, _, _ := ResolveEffectiveProtocol(DiscoveredAgent{Spec: agySpec, Env: env}, EndpointAuthInfo{Kind: AuthKindOfficialOAuth}); c != "antigravity_ccpa" {
		t.Fatalf("antigravity official protocol = %q, want antigravity_ccpa", c)
	}

	// 4. OpenCode dynamic inspection via @ai-sdk/anthropic
	ocCfg := filepath.Join(tmp, "opencode.json")
	if err := os.WriteFile(ocCfg, []byte(`{"model":"myrelay/claude-sonnet-4-5","provider":{"myrelay":{"npm":"@ai-sdk/anthropic"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ocAg := DiscoveredAgent{
		Spec: ocSpec,
		Env:  env,
		Files: []DiscoveredFile{
			{Spec: ConfigFileSpec{Role: "config", RelPath: "opencode.json"}, AbsPath: ocCfg, Exists: true, Format: formats.FormatJSON},
		},
	}
	if c, l, _ := ResolveEffectiveProtocol(ocAg, EndpointAuthInfo{Kind: AuthKindRelay, EffectiveEndpoint: "https://relay.example.com"}); c != "claude_messages" || l != "Claude Messages" {
		t.Fatalf("opencode anthropic sdk detection mismatch: %q %q", c, l)
	}
}

func TestClaudeModelMappingRoundTripAndProfileOrderStability(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	snapDir := filepath.Join(tmp, "snaps")
	homeDir := filepath.Join(tmp, "home")
	claudeDir := filepath.Join(homeDir, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"env":{"CUSTOM_KEEP":"yes"},"model":"claude-sonnet-4-5"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: homeDir}
	claudeSpec, _ := FindSpec("claude")
	ag := DiscoveredAgent{
		Key:               "windows:claude",
		Spec:              claudeSpec,
		Env:               env,
		Installed:         true,
		Files:             []DiscoveredFile{{Spec: claudeSpec.ConfigFiles[0], AbsPath: settingsPath, Exists: true, Format: formats.FormatJSON}},
		PrimaryConfigPath: settingsPath,
	}

	// 1. Apply 5 Claude Code official model mapping env slots + verify round-trip and unrelated key preservation
	want := VisualConfig{
		BaseURL:        "http://127.0.0.1:8080/anthropic",
		APIKey:         "sk-local-dev",
		Model:          "claude-sonnet-4-5",
		SonnetModel:    "deepseek-chat",
		OpusModel:      "deepseek-reasoner",
		HaikuModel:     "deepseek-chat-mini",
		SubagentModel:  "deepseek-subagent",
		ReasoningModel: "deepseek-r1",
	}
	if err := ApplyVisualConfig(ag, want, snapDir, 5); err != nil {
		t.Fatalf("ApplyVisualConfig: %v", err)
	}
	got := ReadVisualConfig(ag)
	if got.SonnetModel != want.SonnetModel || got.OpusModel != want.OpusModel || got.HaikuModel != want.HaikuModel ||
		got.SubagentModel != want.SubagentModel || got.ReasoningModel != want.ReasoningModel {
		t.Fatalf("claude model mapping round-trip mismatch: got=%+v want=%+v", got, want)
	}
	rawBytes, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(rawBytes), `"CUSTOM_KEEP"`) {
		t.Fatalf("expected unrelated env key CUSTOM_KEEP preserved:\n%s", string(rawBytes))
	}

	// 2. Create 3 profiles and verify switching NEVER changes order, while ReorderConfigProfiles persists new order
	pLocal, err := CaptureCurrentConfigProfile(dataDir, ag, "本地开发测试", "local")
	if err != nil {
		t.Fatalf("capture pLocal: %v", err)
	}
	pCloudA, err := CreateUpstreamConfigProfile(dataDir, ag, UpstreamProfileInput{
		Name:    "云端中转 A",
		BaseURL: "https://cloud-a.example.com",
		APIKey:  "sk-cloud-a",
		Model:   "claude-opus-4-6",
	})
	if err != nil {
		t.Fatalf("create pCloudA: %v", err)
	}
	pCloudB, err := CreateUpstreamConfigProfile(dataDir, ag, UpstreamProfileInput{
		Name:    "云端中转 B",
		BaseURL: "https://cloud-b.example.com",
		APIKey:  "sk-cloud-b",
		Model:   "claude-sonnet-4-5",
	})
	if err != nil {
		t.Fatalf("create pCloudB: %v", err)
	}

	// Switch to pCloudB — order must remain [pLocal, pCloudA, pCloudB]
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, pCloudB, ag); err != nil {
		t.Fatalf("switch pCloudB: %v", err)
	}
	listAfterSwitch, err := ListConfigProfiles(dataDir)
	if err != nil {
		t.Fatalf("ListConfigProfiles: %v", err)
	}
	if len(listAfterSwitch) != 3 || listAfterSwitch[0].ID != pLocal.ID || listAfterSwitch[1].ID != pCloudA.ID || listAfterSwitch[2].ID != pCloudB.ID {
		t.Fatalf("profile order jumped after switch: got [%s, %s, %s]", listAfterSwitch[0].Name, listAfterSwitch[1].Name, listAfterSwitch[2].Name)
	}

	// Reorder to [pCloudA, pLocal, pCloudB] and verify persistence + stability after switching back to pLocal
	reordered, err := ReorderConfigProfiles(dataDir, env.ID, claudeSpec.ID, []string{pCloudA.ID, pLocal.ID, pCloudB.ID})
	if err != nil {
		t.Fatalf("ReorderConfigProfiles: %v", err)
	}
	if len(reordered) != 3 || reordered[0].ID != pCloudA.ID || reordered[1].ID != pLocal.ID || reordered[2].ID != pCloudB.ID {
		t.Fatalf("reordered result mismatch: [%s, %s, %s]", reordered[0].Name, reordered[1].Name, reordered[2].Name)
	}
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, pLocal, ag); err != nil {
		t.Fatalf("switch pLocal: %v", err)
	}
	reloaded, err := ListConfigProfiles(dataDir)
	if err != nil {
		t.Fatalf("ListConfigProfiles reload: %v", err)
	}
	if reloaded[0].ID != pCloudA.ID || reloaded[1].ID != pLocal.ID || reloaded[2].ID != pCloudB.ID {
		t.Fatalf("reordered order not preserved after reload+switch: [%s, %s, %s]", reloaded[0].Name, reloaded[1].Name, reloaded[2].Name)
	}
}

// TestReviewFindingsCodexClaudeSynthesisAndAuthDetection 覆盖审查发现 #2/#3/#4/#11/#12/#13/#14/#15/#16 的精准回归验证
func TestReviewFindingsCodexClaudeSynthesisAndAuthDetection(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	snapDir := filepath.Join(tmp, "snaps")
	homeDir := filepath.Join(tmp, "home")
	env := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows",
		HomeDir: homeDir,
	}

	// #2: Codex 新建上游必须剥离旧 provider 的 env_key 并开启 requires_openai_auth=true，杜绝旧密钥泄漏给新上游
	codexDir := filepath.Join(homeDir, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	codexCfg := filepath.Join(codexDir, "config.toml")
	codexAuth := filepath.Join(codexDir, "auth.json")
	oldCodexToml := `model = "gpt-5.4"
model_provider = "old_relay"
openai_base_url = "https://stale-top.example/v1"

[model_providers.old_relay]
name = "Old Relay"
base_url = "https://old-relay.example/v1"
wire_api = "responses"
env_key = "OLD_RELAY_KEY"
requires_openai_auth = false
`
	if err := os.WriteFile(codexCfg, []byte(oldCodexToml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexAuth, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"old"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codexSpec, _ := FindSpec("codex")
	codexAg := DiscoveredAgent{
		Key:       "windows:codex",
		Spec:      codexSpec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: codexSpec.ConfigFiles[0], AbsPath: codexCfg, Exists: true, Format: formats.FormatTOML},
			{Spec: codexSpec.ConfigFiles[1], AbsPath: codexAuth, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: codexCfg,
	}
	newCodexProf, err := CreateUpstreamConfigProfile(dataDir, codexAg, UpstreamProfileInput{
		Name:    "New Relay",
		BaseURL: "https://new-relay.example/v1",
		APIKey:  "sk-new-secret-9999",
		Model:   "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateUpstreamConfigProfile(codex): %v", err)
	}
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, newCodexProf, codexAg); err != nil {
		t.Fatalf("SwitchToConfigProfile(codex): %v", err)
	}
	gotCodexToml, _ := os.ReadFile(codexCfg)
	if strings.Contains(string(gotCodexToml), "OLD_RELAY_KEY") || strings.Contains(string(gotCodexToml), "env_key") || strings.Contains(string(gotCodexToml), "stale-top.example") {
		t.Fatalf("codex new upstream retained stale env_key or openai_base_url:\n%s", string(gotCodexToml))
	}
	if !strings.Contains(string(gotCodexToml), "requires_openai_auth = true") {
		t.Fatalf("codex new upstream missing requires_openai_auth = true:\n%s", string(gotCodexToml))
	}
	codexAg.Visual = ReadVisualConfig(codexAg)
	codexAuthInfo := detectEndpointAuthWithEnv(codexAg, func(k string) string {
		if k == "OLD_RELAY_KEY" {
			return "sk-old-leaked-secret"
		}
		return ""
	})
	if codexAuthInfo.Kind != AuthKindRelay || codexAuthInfo.MethodCode != "api_key" || codexAuthInfo.CredentialSource != "auth.json" || codexAuthInfo.EffectiveEndpoint != "https://new-relay.example/v1" {
		t.Fatalf("codex new upstream auth detection mismatch (old env_key leaked?): %+v", codexAuthInfo)
	}

	// #13: Codex 顶层 openai_base_url 覆盖应被正确识别与读取
	if err := os.WriteFile(codexCfg, []byte("model = \"gpt-5.4\"\nopenai_base_url = \"https://custom-openai.example/v1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	codexAg.Visual = ReadVisualConfig(codexAg)
	if codexAg.Visual.BaseURL != "https://custom-openai.example/v1" {
		t.Fatalf("readCodexVisual ignored openai_base_url, got %q", codexAg.Visual.BaseURL)
	}
	info13 := detectEndpointAuthWithEnv(codexAg, nil)
	if info13.Kind != AuthKindRelay || info13.EffectiveEndpoint != "https://custom-openai.example/v1" {
		t.Fatalf("codex openai_base_url detection mismatch: %+v", info13)
	}

	// #14: Codex 自定义端点 + requires_openai_auth=true 搭配 auth.json ChatGPT OAuth tokens 必须识别为有效认证
	if err := os.WriteFile(codexCfg, []byte("model_provider = \"relay_oa\"\n[model_providers.relay_oa]\nbase_url = \"https://oauth-relay.example/v1\"\nrequires_openai_auth = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexAuth, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"tok123","refresh_token":"ref123"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codexAg.Visual = ReadVisualConfig(codexAg)
	codexAg.OAuth = &OAuthAccount{Provider: "OpenAI ChatGPT", Account: "dev@openai.test", Plan: "Plus", Active: true}
	info14 := detectEndpointAuthWithEnv(codexAg, nil)
	if info14.Kind != AuthKindRelay || info14.MethodCode != "chatgpt_oauth" || !info14.KeyPresent || info14.AccountLabel != "dev@openai.test" {
		t.Fatalf("codex custom endpoint + ChatGPT OAuth detection mismatch: %+v", info14)
	}

	// #3: Claude 从 Bedrock/Vertex/Foundry 切换至新中转或官方默认时必须清除原云服务轨道开关
	claudeDir := filepath.Join(homeDir, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"CLAUDE_CODE_USE_BEDROCK":"1","AWS_REGION":"us-west-2","AWS_BEARER_TOKEN_BEDROCK":"br-tok","CLAUDE_CODE_USE_VERTEX":"1","CUSTOM_KEEP":"ok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeSpec, _ := FindSpec("claude")
	claudeAg := DiscoveredAgent{
		Key:               "windows:claude",
		Spec:              claudeSpec,
		Env:               env,
		Installed:         true,
		Files:             []DiscoveredFile{{Spec: claudeSpec.ConfigFiles[0], AbsPath: claudeSettings, Exists: true, Format: formats.FormatJSON}},
		PrimaryConfigPath: claudeSettings,
	}
	relayClaudeProf, err := CreateUpstreamConfigProfile(dataDir, claudeAg, UpstreamProfileInput{
		Name:    "Relay After Bedrock",
		BaseURL: "https://relay-claude.example/anthropic",
		APIKey:  "sk-ant-relay-1234",
	})
	if err != nil {
		t.Fatalf("CreateUpstreamConfigProfile(claude): %v", err)
	}
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, relayClaudeProf, claudeAg); err != nil {
		t.Fatalf("SwitchToConfigProfile(claude): %v", err)
	}
	claudeAg.Visual = ReadVisualConfig(claudeAg)
	claudeAuthInfo := detectEndpointAuthWithEnv(claudeAg, nil)
	if claudeAuthInfo.Kind != AuthKindRelay || claudeAuthInfo.EffectiveEndpoint != "https://relay-claude.example/anthropic" {
		t.Fatalf("claude stayed on Bedrock after relay switch: %+v", claudeAuthInfo)
	}
	rawClaude, _ := os.ReadFile(claudeSettings)
	if !strings.Contains(string(rawClaude), `"CLAUDE_CODE_USE_BEDROCK": "0"`) || !strings.Contains(string(rawClaude), `"CLAUDE_CODE_USE_VERTEX": "0"`) || !strings.Contains(string(rawClaude), "CUSTOM_KEEP") {
		t.Fatalf("claude cloud flags not cleaned or unrelated key lost:\n%s", string(rawClaude))
	}

	// #4: Antigravity CLI（antigravity_cli）在 WSL 与 Windows 下的更新命令均须使用官方内置 agy update；Antigravity IDE 则走官方下载页
	agyCLISpec, _ := FindSpec("antigravity_cli")
	wslEnv := envscan.Environment{ID: "wsl:ubuntu:ssx", Kind: envscan.KindWSL, Distro: "Ubuntu", HomeDir: filepath.Join(tmp, "wsl_home")}
	agyOpts := BuildAgentUpdateOptions(DiscoveredAgent{Key: "wsl:ubuntu:ssx:antigravity_cli", Spec: agyCLISpec, Env: wslEnv, HasCLI: true}, "native")
	if len(agyOpts) == 0 || agyOpts[0].Command != "agy update" {
		t.Fatalf("expected antigravity_cli WSL update command to use 'agy update', got %+v", agyOpts)
	}
	agyWinOpts := BuildAgentUpdateOptions(DiscoveredAgent{Key: "windows:antigravity_cli", Spec: agyCLISpec, Env: env, HasCLI: true}, "native")
	if len(agyWinOpts) == 0 || agyWinOpts[0].Command != "agy update" {
		t.Fatalf("expected antigravity_cli Windows update command to use 'agy update', got %+v", agyWinOpts)
	}
	agyIDESpec, _ := FindSpec("antigravity")
	agyIDEOpts := BuildAgentUpdateOptions(DiscoveredAgent{Key: "windows:antigravity", Spec: agyIDESpec, Env: env, HasDesktopApp: true}, "desktop")
	if len(agyIDEOpts) == 0 || agyIDEOpts[0].DownloadURL != "https://antigravity.google" {
		t.Fatalf("expected antigravity IDE update option to use official download URL, got %+v", agyIDEOpts)
	}

	// #11: CLI Agent（kiro_cli）CLI 探测失败时，严禁用残留的桌面 AppVersion 3.3.0 与 CLI 最新版 2.0.0 混比
	ClearLatestVersionCache()
	defer ClearLatestVersionCache()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"2.0.0"}`))
	}))
	defer srv.Close()
	kiroCLISpec, _ := FindSpec("kiro_cli")
	brokenKiroCLI := DiscoveredAgent{
		Key:           "windows:kiro_cli",
		Spec:          kiroCLISpec,
		Env:           env,
		Installed:     true,
		HasCLI:        true,
		CLIPath:       filepath.Join(tmp, "missing_kiro_cli.exe"),
		HasDesktopApp: true,
		AppVersion:    "3.3.0",
	}
	verRes := CheckAgentVersions(context.Background(), []DiscoveredAgent{brokenKiroCLI}, VersionCheckOptions{
		ForceRemote: true,
		HTTPClient:  srv.Client(),
		TestEndpoints: map[string]string{
			"kiro_cli": srv.URL,
		},
	})
	if kv := verRes["windows:kiro_cli"]; kv.InstalledVersion != "" || kv.Error == "" {
		t.Fatalf("kiro_cli probe failure must NOT fall back to desktop AppVersion 3.3.0: got %+v", kv)
	}

	// #12: WSL shell 启动脚本中的环境变量导出（含 Ubuntu .bashrc 非交互早退段之后的 export）必须被正确探测
	InvalidateWSLEnvCache()
	if err := os.MkdirAll(wslEnv.HomeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bashrc := "case $- in\n  *i*) ;;\n  *) return;;\nesac\nexport ANTHROPIC_BASE_URL=\"https://wsl-relay.example/anthropic\"\nexport ANTHROPIC_API_KEY='sk-wsl-secret-8888'\nexport MY_WSL_CODEX_KEY=sk-wsl-codex-7777\n"
	if err := os.WriteFile(filepath.Join(wslEnv.HomeDir, ".bashrc"), []byte(bashrc), 0o600); err != nil {
		t.Fatal(err)
	}
	wslEnvCacheMu.Lock()
	wslEnvCache[wslEnv.ID+"|"+filepath.Clean(wslEnv.HomeDir)] = cachedWSLEnv{vars: map[string]string{"ANTHROPIC_BASE_URL": "https://wsl-relay.example/anthropic", "ANTHROPIC_API_KEY": "sk-wsl-secret-8888", "MY_WSL_CODEX_KEY": "sk-wsl-codex-7777"}, fetchedAt: time.Now()}
	wslEnvCacheMu.Unlock()
	wslClaude := DiscoveredAgent{Key: "wsl:ubuntu:ssx:claude", Spec: claudeSpec, Env: wslEnv, Installed: true}
	wslAuth := DetectEndpointAuth(wslClaude)
	if wslAuth.Kind != AuthKindRelay || wslAuth.EffectiveEndpoint != "https://wsl-relay.example/anthropic" || !wslAuth.KeyPresent || !wslAuth.HasEnvOverride {
		t.Fatalf("WSL shell env detection failed for claude: %+v", wslAuth)
	}
	wslCodexDir := filepath.Join(wslEnv.HomeDir, ".codex")
	_ = os.MkdirAll(wslCodexDir, 0o700)
	wslCodexCfg := filepath.Join(wslCodexDir, "config.toml")
	_ = os.WriteFile(wslCodexCfg, []byte("model_provider = \"p1\"\n[model_providers.p1]\nbase_url = \"https://wsl-codex.example/v1\"\nenv_key = \"MY_WSL_CODEX_KEY\"\n"), 0o600)
	wslCodex := DiscoveredAgent{
		Key:               "wsl:ubuntu:ssx:codex",
		Spec:              codexSpec,
		Env:               wslEnv,
		Installed:         true,
		Files:             []DiscoveredFile{{Spec: codexSpec.ConfigFiles[0], AbsPath: wslCodexCfg, Exists: true, Format: formats.FormatTOML}},
		PrimaryConfigPath: wslCodexCfg,
	}
	wslCodexAuth := DetectEndpointAuth(wslCodex)
	if wslCodexAuth.Kind != AuthKindRelay || wslCodexAuth.MethodCode != "env_key" || !wslCodexAuth.KeyPresent {
		t.Fatalf("WSL shell env_key detection failed for codex: %+v", wslCodexAuth)
	}

	// #15: Gemini 已选择 oauth-personal 且存在有效 OAuth 登录时，不能被 .env 残留的旧 GOOGLE_GEMINI_BASE_URL 覆盖
	gemDir := filepath.Join(homeDir, ".gemini")
	if err := os.MkdirAll(gemDir, 0o700); err != nil {
		t.Fatal(err)
	}
	gemEnvPath := filepath.Join(gemDir, ".env")
	gemSettingsPath := filepath.Join(gemDir, "settings.json")
	_ = os.WriteFile(gemEnvPath, []byte("GOOGLE_GEMINI_BASE_URL=https://stale-gemini-relay.example\nGEMINI_API_KEY=old-key\n"), 0o600)
	_ = os.WriteFile(gemSettingsPath, []byte(`{"security":{"auth":{"selectedType":"oauth-personal"}}}`), 0o600)
	gemSpec, _ := FindSpec("gemini")
	gemAg := DiscoveredAgent{
		Key:       "windows:gemini",
		Spec:      gemSpec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: gemSpec.ConfigFiles[0], AbsPath: gemEnvPath, Exists: true, Format: formats.FormatEnv},
			{Spec: gemSpec.ConfigFiles[1], AbsPath: gemSettingsPath, Exists: true, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: gemEnvPath,
		OAuth:             &OAuthAccount{Provider: "Google", Account: "user@gmail.com", Active: true, SourcePath: filepath.Join(gemDir, "oauth_creds.json")},
	}
	gemAg.Visual = ReadVisualConfig(gemAg)
	info15 := detectEndpointAuthWithEnv(gemAg, nil)
	if info15.Kind != AuthKindOfficialOAuth || info15.MethodCode != "google_oauth" || info15.EffectiveEndpoint != "https://cloudcode-pa.googleapis.com" {
		t.Fatalf("gemini oauth-personal was wrongly overridden by stale .env baseURL: %+v", info15)
	}

	// #16: Copilot 官方端点必须按真实主机名判定，不能被路径中的 githubcopilot.com 欺骗
	copSpec, _ := FindSpec("copilot")
	copAg := DiscoveredAgent{
		Key:       "windows:copilot",
		Spec:      copSpec,
		Env:       env,
		Installed: true,
		Visual:    VisualConfig{BaseURL: "https://relay.example/githubcopilot.com", APIKey: "sk-cop-relay"},
		OAuth:     &OAuthAccount{Provider: "GitHub", Account: "octocat", Active: true},
	}
	info16 := detectEndpointAuthWithEnv(copAg, nil)
	if info16.Kind != AuthKindRelay || info16.IsOfficial || info16.EffectiveEndpoint != "https://relay.example/githubcopilot.com" {
		t.Fatalf("copilot spoofed URL path fooled official host check: %+v", info16)
	}

	// #12 / #19: CODEX_API_KEY must NOT override interactive codex CLI or codex_desktop ChatGPT OAuth;
	// codex_desktop ignores CODEX_API_KEY completely, while exec-only codex CLI without OAuth/OPENAI_API_KEY falls back to CODEX_API_KEY (exec).
	codexSpec2, _ := FindSpec("codex")
	codexDesktopSpec, _ := FindSpec("codex_desktop")
	codexEnvFn := func(k string) string {
		if k == "CODEX_API_KEY" {
			return "sk-codex-exec-123456"
		}
		return ""
	}
	codexInteractiveAg := DiscoveredAgent{
		Key:       "windows:codex",
		Spec:      codexSpec2,
		Env:       env,
		Installed: true,
		OAuth:     &OAuthAccount{Provider: "OpenAI ChatGPT", Account: "user@example.com", Plan: "PLUS", Active: true},
	}
	infoCodexOAuth := detectEndpointAuthWithEnv(codexInteractiveAg, codexEnvFn)
	if infoCodexOAuth.Kind != AuthKindOfficialOAuth || infoCodexOAuth.MethodCode != "chatgpt_oauth" {
		t.Fatalf("CODEX_API_KEY wrongly overrode interactive codex ChatGPT OAuth: %+v", infoCodexOAuth)
	}
	codexExecOnlyAg := DiscoveredAgent{
		Key:       "windows:codex",
		Spec:      codexSpec2,
		Env:       env,
		Installed: true,
	}
	infoCodexExec := detectEndpointAuthWithEnv(codexExecOnlyAg, codexEnvFn)
	if infoCodexExec.Kind != AuthKindOfficialEnvKey || infoCodexExec.MethodCode != "env_key" || !strings.Contains(infoCodexExec.MethodDetail, "CODEX_API_KEY") || !infoCodexExec.KeyPresent {
		t.Fatalf("exec-only CODEX_API_KEY fallback not detected for codex CLI: %+v", infoCodexExec)
	}
	codexDesktopNoOAuth := DiscoveredAgent{
		Key:       "windows:codex_desktop",
		Spec:      codexDesktopSpec,
		Env:       env,
		Installed: true,
	}
	infoDesktop := detectEndpointAuthWithEnv(codexDesktopNoOAuth, codexEnvFn)
	if infoDesktop.Kind != AuthKindUnauthenticated {
		t.Fatalf("codex_desktop must disable CODEX_API_KEY env auth (app-server contract), got %+v", infoDesktop)
	}

	// Grok external auth_mode maps to xai_external rather than xai_oidc or api_key.
	grokSpec2, _ := FindSpec("grokbuild")
	grokExtAg := DiscoveredAgent{
		Key:       "windows:grokbuild",
		Spec:      grokSpec2,
		Env:       env,
		Installed: true,
		OAuth:     &OAuthAccount{Provider: "xAI External", Account: "corp@example.com", Plan: "EXTERNAL", AuthMethod: "external", Active: true},
	}
	infoGrokExt := detectEndpointAuthWithEnv(grokExtAg, nil)
	if infoGrokExt.Kind != AuthKindOfficialOAuth || infoGrokExt.MethodCode != "xai_external" || infoGrokExt.ProviderLabel != "xAI External" {
		t.Fatalf("grok external auth detection mismatch: %+v", infoGrokExt)
	}
}
