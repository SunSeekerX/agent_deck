package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
)

// TestAuditKiroSwitchPreservesOtherAWSSSOFiles 回归测试 #1：
// Kiro 切号只能清理旧 Kiro 凭证对应的 clientIdHash OIDC 注册文件，绝不得误删同目录其他 AWS SSO 缓存。
func TestAuditKiroSwitchPreservesOtherAWSSSOFiles(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cacheDir := filepath.Join(home, ".aws", "sso", "cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 写入当前 Kiro token + 对应的旧 Kiro OIDC 客户端注册文件 + 一个无关 AWS CLI SSO 会话文件
	oldHash := "old_kiro_client_hash_111"
	newHash := "new_kiro_client_hash_222"
	unrelatedAWSFile := filepath.Join(cacheDir, "aws_prod_sso_session.json")
	oldKiroRegFile := filepath.Join(cacheDir, oldHash+".json")
	tokenFile := filepath.Join(cacheDir, "kiro-auth-token.json")

	mustWriteFile(t, tokenFile, fmt.Sprintf(`{"accessToken":"old-tok","refreshToken":"old-ref","clientIdHash":"%s","authMethod":"IdC","provider":"BuilderId"}`, oldHash))
	mustWriteFile(t, oldKiroRegFile, `{"clientId":"cid-old","clientSecret":"csec-old","expiresAt":"2026-12-31T00:00:00Z"}`)
	mustWriteFile(t, unrelatedAWSFile, `{"startUrl":"https://corp.awsapps.com/start","accessToken":"aws-cli-prod-token","region":"us-east-1"}`)

	target := SavedOAuthAccount{
		ID:      "kiro-new",
		AgentID: "kiro",
		Account: "new-builder@example.com",
		Files: []SavedOAuthFile{
			{
				RelKey:  "kiro_token",
				Name:    "kiro-auth-token.json",
				Content: fmt.Sprintf(`{"accessToken":"new-tok","refreshToken":"new-ref","clientIdHash":"%s","authMethod":"IdC","provider":"BuilderId"}`, newHash),
			},
			{
				RelKey:  "kiro_client_reg",
				Name:    newHash + ".json",
				Content: `{"clientId":"cid-new","clientSecret":"csec-new","expiresAt":"2026-12-31T00:00:00Z"}`,
			},
		},
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	if _, err := SwitchToSavedAccount(dataDir, snapDir, 10, target, env); err != nil {
		t.Fatalf("SwitchToSavedAccount(kiro) failed: %v", err)
	}

	// 无关 AWS SSO 缓存必须原封不动
	gotAWS := mustReadFile(t, unrelatedAWSFile)
	if !strings.Contains(gotAWS, "aws-cli-prod-token") {
		t.Fatalf("unrelated AWS SSO cache file was altered or removed: %s", gotAWS)
	}
	// 旧 Kiro clientIdHash 注册文件应被精确清理
	if _, err := os.Stat(oldKiroRegFile); !os.IsNotExist(err) {
		t.Fatalf("expected old Kiro OIDC registration %s removed, stat err=%v", oldKiroRegFile, err)
	}
	// 新 Kiro 注册文件与 token 已写入
	if !strings.Contains(mustReadFile(t, filepath.Join(cacheDir, newHash+".json")), "cid-new") {
		t.Fatal("expected new Kiro OIDC registration written")
	}
}

// TestAuditClaudeDesktopBlockedFromClaudeCodeVault 回归测试 #4
func TestAuditClaudeDesktopBlockedFromClaudeCodeVault(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	credPath := filepath.Join(home, ".claude", ".credentials.json")
	mustWriteFile(t, credPath, `{"claudeAiOauth":{"accessToken":"cc-orig"}}`)

	ag := makeTestAgent(t, "claude_desktop", home)
	if _, err := CaptureCurrentAccount(dataDir, ag, ""); err == nil {
		t.Fatal("expected CaptureCurrentAccount to reject claude_desktop")
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	_, err := SwitchToSavedAccount(dataDir, snapDir, 10, SavedOAuthAccount{
		AgentID: "claude_desktop",
		Account: "victim@example.com",
		Files:   []SavedOAuthFile{{RelKey: "claude_credentials", Content: `{"claudeAiOauth":{"accessToken":"hijacked"}}`}},
	}, env)
	if err == nil {
		t.Fatal("expected SwitchToSavedAccount to reject claude_desktop")
	}
	if !strings.Contains(mustReadFile(t, credPath), "cc-orig") {
		t.Fatal("expected Claude Code credentials completely untouched")
	}
}

// TestAuditMultiFileSwitchRollbackOnMidFlightFailure 回归测试 #5：
// 多文件切号中途失败时必须逆序回滚之前已写入文件，不能留下混合身份。
func TestAuditMultiFileSwitchRollbackOnMidFlightFailure(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	credPath := filepath.Join(home, ".claude", ".credentials.json")
	statePath := filepath.Join(home, ".claude.json")
	mustWriteFile(t, credPath, `{"claudeAiOauth":{"accessToken":"orig-token"}}`)
	// 故意让 .claude.json 为损坏 JSON，迫使第二步 patch 阶段失败
	mustWriteFile(t, statePath, `{invalid-json-not-closed`)

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	_, err := SwitchToSavedAccount(dataDir, snapDir, 10, SavedOAuthAccount{
		AgentID: "claude",
		Account: "new@example.com",
		Files: []SavedOAuthFile{
			{RelKey: "claude_credentials", Content: `{"claudeAiOauth":{"accessToken":"new-token"}}`},
			{RelKey: "claude_oauth_patch", Content: `{"emailAddress":"new@example.com"}`},
		},
	}, env)
	if err == nil {
		t.Fatal("expected switch to fail when .claude.json is malformed")
	}
	// 第一步写入的 .credentials.json 必须保持原值（规划阶段拦截或逆序回滚）
	if got := mustReadFile(t, credPath); !strings.Contains(got, "orig-token") {
		t.Fatalf("expected original Claude credentials preserved on mid-flight error, got: %s", got)
	}
}

// TestAuditConcurrentCaptureAndLiveRedetectAndOpenCodeDedup 回归测试 #8, #9, #10
func TestAuditConcurrentCaptureAndLiveRedetectAndOpenCodeDedup(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "data")

	// #8: 10 路并发收藏不同环境/账号不能静默丢失记录
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			home := t.TempDir()
			authPath := filepath.Join(home, ".codex", "auth.json")
			email := fmt.Sprintf("user%d@example.com", idx)
			// 构造最小合法 JWT（无验签，只含 email payload）
			payloadJSON := fmt.Sprintf(`{"email":%q}`, email)
			fakeJWT := "eyJhbGciOiJub25lIn0." + base64URLEncode([]byte(payloadJSON)) + ".sig"
			mustWriteFile(t, authPath, fmt.Sprintf(`{"auth_mode":"chatgpt","tokens":{"id_token":%q,"access_token":"tok-%d","refresh_token":"ref-%d"}}`, fakeJWT, idx, idx))

			spec, _ := FindSpec("codex")
			env := envscan.Environment{ID: fmt.Sprintf("win-%d", idx), Kind: envscan.KindWindows, Label: fmt.Sprintf("Env %d", idx), HomeDir: home}
			ag := DiscoveredAgent{Key: env.ID + ":codex", Spec: spec, Env: env, Installed: true}
			if _, err := CaptureCurrentAccount(dataDir, ag, ""); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent CaptureCurrentAccount failed: %v", err)
	}
	list, err := ListSavedAccounts(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 10 {
		t.Fatalf("expected all 10 concurrent captures saved without loss, got %d", len(list))
	}

	// #9: 磁盘凭证已被外部 CLI 切换后，即使传入陈旧的 ag.OAuth，收藏也必须按磁盘最新身份记录
	home9 := t.TempDir()
	auth9 := filepath.Join(home9, ".codex", "auth.json")
	freshJWT := "eyJhbGciOiJub25lIn0." + base64URLEncode([]byte(`{"email":"fresh-disk@example.com"}`)) + ".sig"
	mustWriteFile(t, auth9, fmt.Sprintf(`{"auth_mode":"chatgpt","tokens":{"id_token":%q,"access_token":"fresh-tok","refresh_token":"fresh-ref"}}`, freshJWT))
	specCodex, _ := FindSpec("codex")
	env9 := envscan.Environment{ID: "win-live", Kind: envscan.KindWindows, Label: "Win", HomeDir: home9}
	staleAg := DiscoveredAgent{
		Key:       "win-live:codex",
		Spec:      specCodex,
		Env:       env9,
		Installed: true,
		OAuth:     &OAuthAccount{Account: "stale-old@example.com", Active: true, CanSwitch: true},
	}
	rec9, err := CaptureCurrentAccount(filepath.Join(t.TempDir(), "d9"), staleAg, "")
	if err != nil {
		t.Fatalf("live redetect capture failed: %v", err)
	}
	if rec9.Account != "fresh-disk@example.com" {
		t.Fatalf("expected live disk identity fresh-disk@example.com, got stale %q", rec9.Account)
	}

	// #10: OpenCode 收藏两个同名供应商（openai）但不同 token 时不得互相覆盖
	ocDataDir := filepath.Join(t.TempDir(), "oc-data")
	ocHome := t.TempDir()
	ocEnv := envscan.Environment{
		ID:              "windows",
		Kind:            envscan.KindWindows,
		HomeDir:         ocHome,
		LocalAppDataDir: filepath.Join(ocHome, "Local"),
		XDGDataDir:      filepath.Join(ocHome, ".local", "share"),
	}
	ocAuthPath := filepath.Join(ocEnv.XDGDataDir, "opencode", "auth.json")
	specOC, _ := FindSpec("opencode")
	ocAg := DiscoveredAgent{Key: "windows:opencode", Spec: specOC, Env: ocEnv, Installed: true}

	mustWriteFile(t, ocAuthPath, `{"openai":{"type":"oauth","access":"oc-acc-11111111","refresh":"oc-ref-1"}}`)
	if _, err := CaptureCurrentAccount(ocDataDir, ocAg, "号1"); err != nil {
		t.Fatalf("capture opencode #1 failed: %v", err)
	}
	mustWriteFile(t, ocAuthPath, `{"openai":{"type":"oauth","access":"oc-acc-22222222","refresh":"oc-ref-2"}}`)
	if _, err := CaptureCurrentAccount(ocDataDir, ocAg, "号2"); err != nil {
		t.Fatalf("capture opencode #2 failed: %v", err)
	}
	ocList, err := ListSavedAccounts(ocDataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ocList) != 2 {
		t.Fatalf("expected 2 distinct OpenCode accounts preserved (dedup by fingerprint), got %d: %+v", len(ocList), ocList)
	}
}

// TestAuditCodexAuthModeAndDirectPreservation 回归测试 #11 & #12
func TestAuditCodexAuthModeAndDirectPreservation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	authPath := filepath.Join(home, ".codex", "auth.json")

	mustWriteFile(t, cfgPath, "model = \"gpt-5.4\"\n")
	mustWriteFile(t, authPath, `{"auth_mode":"chatgpt","tokens":{"access_token":"oauth-tok","refresh_token":"oauth-ref"}}`)

	ag := makeTestAgent(t, "codex", home)

	// #11: 原先是 chatgpt 模式，设置第三方 API Key 后必须把 auth_mode 切换为 apikey
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL: "https://relay.example.com/v1",
		APIKey:  "sk-third-party-123",
		Model:   "gpt-5.4",
		WireAPI: "responses",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex apikey) failed: %v", err)
	}
	var authObj map[string]any
	if err := json.Unmarshal([]byte(mustReadFile(t, authPath)), &authObj); err != nil {
		t.Fatal(err)
	}
	if authObj["auth_mode"] != "apikey" {
		t.Fatalf("expected auth_mode updated to apikey, got %+v", authObj)
	}

	// #12: 已经是第三方自定义上游（非本地网关），传入空直连参数切 Direct 时绝不能清空有效第三方配置
	if err := ConfigureGatewayRouteWithAuth(ag, appcfg.RouteDirect, "http://127.0.0.1:18787/proxy/windows:codex", "", "", "", snapDir, 10); err != nil {
		t.Fatalf("ConfigureGatewayRouteWithAuth(direct) failed: %v", err)
	}
	afterDirect := ReadVisualConfig(ag)
	if afterDirect.BaseURL != "https://relay.example.com/v1" || afterDirect.APIKey != "sk-third-party-123" {
		t.Fatalf("expected third-party endpoint preserved on Direct switch, got %+v", afterDirect)
	}

	// #11 反向：只有明确选择 OAuth 才启用已有登录账号。
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL:             "",
		APIKey:              "",
		Model:               "gpt-5.4",
		WireAPI:             "responses",
		AuthMode:            "chatgpt",
		ReplaceProviderAuth: true,
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex back to oauth) failed: %v", err)
	}
	authObj = nil
	if err := json.Unmarshal([]byte(mustReadFile(t, authPath)), &authObj); err != nil {
		t.Fatal(err)
	}
	if authObj["auth_mode"] != "chatgpt" {
		t.Fatalf("expected auth_mode set to chatgpt after explicit OAuth selection, got %+v", authObj)
	}
}

func TestApplyVisualConfigCodexSyncsModelCatalogURL(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	authPath := filepath.Join(home, ".codex", "auth.json")

	mustWriteFile(t, cfgPath, strings.Join([]string{
		`model = "gpt-5.4"`,
		`model_provider = "nexus_llysc"`,
		``,
		`[model_providers.nexus_llysc]`,
		`name = "OpenAI"`,
		`base_url = "https://nexus.itssx.com/api/common/v1"`,
		`model_catalog_url = "https://nexus.itssx.com/api/common/v1/models"`,
		`wire_api = "responses"`,
		`requires_openai_auth = true`,
		``,
	}, "\n"))
	mustWriteFile(t, authPath, `{"OPENAI_API_KEY":"sk-old","auth_mode":"apikey"}`)

	ag := makeTestAgent(t, "codex", home)

	// 切换分组 base_url 时，已有的 model_catalog_url 必须同步到新地址的 /models
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL:         "https://nexus.itssx.com/api/claude_max_lite/",
		CodexCatalogURL: "https://nexus.itssx.com/api/claude_max_lite/models",
		APIKey:          "sk-new",
		Model:           "gpt-5.4",
		WireAPI:         "responses",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex switch group) failed: %v", err)
	}
	gotTOML := mustReadFile(t, cfgPath)
	if !strings.Contains(gotTOML, `model_catalog_url = "https://nexus.itssx.com/api/claude_max_lite/models"`) {
		t.Fatalf("expected model_catalog_url synced to new base_url/models, got:\n%s", gotTOML)
	}

	// 若未变更 base_url（仅改 model），应保留手动定制的 model_catalog_url
	customTOML := strings.Replace(gotTOML,
		`model_catalog_url = "https://nexus.itssx.com/api/claude_max_lite/models"`,
		`model_catalog_url = "https://catalog.example.com/custom/models"`,
		1,
	)
	mustWriteFile(t, cfgPath, customTOML)
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL: "https://nexus.itssx.com/api/claude_max_lite",
		APIKey:  "sk-new",
		Model:   "gpt-5.6-sol",
		WireAPI: "responses",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex model-only) failed: %v", err)
	}
	gotTOML = mustReadFile(t, cfgPath)
	if !strings.Contains(gotTOML, `model_catalog_url = "https://catalog.example.com/custom/models"`) {
		t.Fatalf("expected custom model_catalog_url preserved when base_url unchanged, got:\n%s", gotTOML)
	}
}

func TestApplyVisualConfigCodexEnsuresCatalogURLCleansStaleOverridesAndLocksResponses(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	authPath := filepath.Join(home, ".codex", "auth.json")

	mustWriteFile(t, cfgPath, strings.Join([]string{
		`model = "grok-4.5"`,
		`model_provider = "strata_g8"`,
		`model_context_window = 262144`,
		`model_auto_compact_token_limit = 135000`,
		`model_catalog_json = "C:\\Users\\ssx\\.codex\\strata_models_catalog.json"`,
		``,
		`[model_providers.strata_g8]`,
		`name = "strata_g8"`,
		`base_url = "https://old.example.com/api"`,
		`wire_api = "chat"`,
		``,
	}, "\n"))
	mustWriteFile(t, authPath, `{"OPENAI_API_KEY":"sk-old","auth_mode":"apikey"}`)

	ag := makeTestAgent(t, "codex", home)
	// 1. P1-3: switching to verified Codex native catalog writes model_catalog_url, locks responses, and cleans stale overrides
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL:         "https://nexus.itssx.com/api/grok",
		APIKey:          "sk-new",
		Model:           "grok-4.5",
		WireAPI:         "chat",
		CodexCatalogURL: "https://nexus.itssx.com/api/grok/models",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex) failed: %v", err)
	}
	gotTOML := mustReadFile(t, cfgPath)
	if !strings.Contains(gotTOML, `model_catalog_url = "https://nexus.itssx.com/api/grok/models"`) {
		t.Fatalf("expected verified model_catalog_url written, got:\n%s", gotTOML)
	}
	if !strings.Contains(gotTOML, `wire_api = "responses"`) {
		t.Fatalf("expected Codex wire_api locked to responses, got:\n%s", gotTOML)
	}
	for _, stale := range []string{"model_catalog_json", "model_context_window", "model_auto_compact_token_limit"} {
		if strings.Contains(gotTOML, stale) {
			t.Fatalf("expected stale top-level %q removed on upstream switch, got:\n%s", stale, gotTOML)
		}
	}

	// 2. P1-3: switching to Ollama / ordinary OpenAI list (CodexCatalogUnsupported) MUST NOT write model_catalog_url and removes stale catalog
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL:                 "http://127.0.0.1:11434/v1",
		APIKey:                  "",
		Model:                   "qwen2.5-coder:32b",
		CodexCatalogUnsupported: true,
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex ollama) failed: %v", err)
	}
	gotTOML = mustReadFile(t, cfgPath)
	if strings.Contains(gotTOML, "model_catalog_url") {
		t.Fatalf("ordinary OpenAI/Ollama endpoint must NOT write model_catalog_url, got:\n%s", gotTOML)
	}

	// 3. P1-5: rotating API key on the SAME URL MUST preserve user's custom model_context_window / model_catalog_json
	mustWriteFile(t, cfgPath, strings.Join([]string{
		`model = "local-coder"`,
		`model_provider = "local_srv"`,
		`model_context_window = 262144`,
		`model_auto_compact_token_limit = 200000`,
		`model_catalog_json = "C:\\Users\\ssx\\.codex\\local_catalog.json"`,
		``,
		`[model_providers.local_srv]`,
		`name = "local_srv"`,
		`base_url = "http://127.0.0.1:11434/v1"`,
		`wire_api = "responses"`,
		`requires_openai_auth = true`,
		``,
	}, "\n"))
	mustWriteFile(t, authPath, `{"OPENAI_API_KEY":"sk-v1","auth_mode":"apikey"}`)
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL:             "http://127.0.0.1:11434/v1",
		APIKey:              "sk-v2",
		CodexCatalogURL:     "http://127.0.0.1:11434/v1/models",
		Model:               "local-coder",
		ReplaceProviderAuth: true,
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex key rotation) failed: %v", err)
	}
	gotTOML = mustReadFile(t, cfgPath)
	for _, preserved := range []string{"model_context_window = 262144", "model_auto_compact_token_limit = 200000", "local_catalog.json"} {
		if !strings.Contains(gotTOML, preserved) {
			t.Fatalf("key-only rotation must preserve %q, got:\n%s", preserved, gotTOML)
		}
	}

	// 4. Explicitly selecting the online catalog: existing broken config (already pointing at Grok without model_catalog_url + conflicting static catalog) repaired on model-only edit when live probe verified Codex catalog
	mustWriteFile(t, cfgPath, strings.Join([]string{
		`model = "grok-4.5"`,
		`model_provider = "strata_g8"`,
		`model_context_window = 262144`,
		`model_auto_compact_token_limit = 135000`,
		`model_catalog_json = "C:\\Users\\ssx\\.codex\\strata_models_catalog.json"`,
		``,
		`[model_providers.strata_g8]`,
		`name = "strata_g8"`,
		`base_url = "https://nexus.itssx.com/api/grok"`,
		`wire_api = "responses"`,
		`requires_openai_auth = true`,
		``,
	}, "\n"))
	mustWriteFile(t, authPath, `{"OPENAI_API_KEY":"sk-same","auth_mode":"apikey"}`)
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL:          "https://nexus.itssx.com/api/grok",
		APIKey:           "sk-same",
		UseOnlineCatalog: true,
		Model:            "grok-4.6",
		CodexCatalogURL:  "https://nexus.itssx.com/api/grok/models",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(codex repair on model edit) failed: %v", err)
	}
	gotTOML = mustReadFile(t, cfgPath)
	if !strings.Contains(gotTOML, `model_catalog_url = "https://nexus.itssx.com/api/grok/models"`) {
		t.Fatalf("model-only edit with verified Codex catalog must backfill model_catalog_url, got:\n%s", gotTOML)
	}
	for _, stale := range []string{"model_catalog_json", "model_context_window", "model_auto_compact_token_limit"} {
		if strings.Contains(gotTOML, stale) {
			t.Fatalf("model-only repair with verified Codex catalog must remove conflicting %q, got:\n%s", stale, gotTOML)
		}
	}
}

func TestWireAPIOptionsAndGrokBackendNormalization(t *testing.T) {
	t.Parallel()
	for _, hidden := range []string{"codex", "codex_desktop", "claude", "gemini", "kiro", "cursor"} {
		if opts := WireAPIOptionsForAgent(hidden); len(opts) != 0 {
			t.Fatalf("WireAPIOptionsForAgent(%q) = %+v, want empty", hidden, opts)
		}
	}
	grokOpts := WireAPIOptionsForAgent("grokbuild")
	if len(grokOpts) != 3 || grokOpts[0].Value != "responses" || grokOpts[1].Value != "chat_completions" || grokOpts[2].Value != "messages" {
		t.Fatalf("WireAPIOptionsForAgent(grokbuild) = %+v, want responses/chat_completions/messages", grokOpts)
	}

	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".grok", "config.toml")
	mustWriteFile(t, cfgPath, "[models]\ndefault = \"grok-4.6\"\n")
	ag := makeTestAgent(t, "grokbuild", home)
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL: "https://relay.example.com/v1",
		APIKey:  "sk-grok",
		Model:   "grok-4.6",
		WireAPI: "chat",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(grok chat) failed: %v", err)
	}
	if got := mustReadFile(t, cfgPath); !strings.Contains(got, `api_backend = "chat_completions"`) {
		t.Fatalf("expected api_backend normalized to chat_completions, got:\n%s", got)
	}
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL: "https://relay.example.com/v1",
		APIKey:  "sk-grok",
		Model:   "grok-4.6",
		WireAPI: "anthropic",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(grok anthropic) failed: %v", err)
	}
	if got := mustReadFile(t, cfgPath); !strings.Contains(got, `api_backend = "messages"`) {
		t.Fatalf("expected api_backend normalized to messages, got:\n%s", got)
	}
}

// TestAuditExtensionNotInstalledByVSCodeProcessAlone 回归测试 #31
func TestAuditExtensionNotInstalledByVSCodeProcessAlone(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := envscan.Environment{
		ID:         "windows",
		Kind:       envscan.KindWindows,
		HomeDir:    home,
		AppDataDir: filepath.Join(home, "AppData", "Roaming"),
		IsPrimary:  true,
	}
	spec, ok := FindSpec("cline")
	if !ok {
		t.Fatal("missing cline spec")
	}
	// 仅传入 Code.exe 正在运行，不创建任何 Cline 配置文件/目录
	procSnap := map[string][]int{"code.exe": {4242}}
	ag := discoverSingleAgent(env, spec, nil, procSnap, nil, filepath.Clean(home))
	if ag.Installed || ag.Running {
		t.Fatalf("expected unconfigured Extension agent NOT detected as Installed/Running solely from Code.exe, got Installed=%v Running=%v", ag.Installed, ag.Running)
	}
}

// TestAuditContinueAndAiderYAMLVisualRoundTrip 回归测试 #33
func TestAuditContinueAndAiderYAMLVisualRoundTrip(t *testing.T) {
	t.Parallel()
	snapDir := filepath.Join(t.TempDir(), "snaps")

	// Continue YAML
	homeC := t.TempDir()
	contYAML := filepath.Join(homeC, ".continue", "config.yaml")
	mustWriteFile(t, contYAML, "name: Local\nmodels:\n  - name: Claude\n    provider: anthropic\n    model: claude-3-5-sonnet\n    apiBase: https://old.cont.dev/v1\n    apiKey: sk-cont-old\n")
	agCont := makeTestAgent(t, "continue", homeC)
	vc := ReadVisualConfig(agCont)
	if vc.Model != "claude-3-5-sonnet" || vc.BaseURL != "https://old.cont.dev/v1" || vc.APIKey != "sk-cont-old" {
		t.Fatalf("Continue YAML read mismatch: %+v", vc)
	}
	if err := ApplyVisualConfig(agCont, VisualConfig{
		Model:   "claude-sonnet-4-6",
		BaseURL: "https://new.cont.dev/v1",
		APIKey:  "sk-cont-new",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(continue yaml) failed: %v", err)
	}
	vc2 := ReadVisualConfig(agCont)
	if vc2.Model != "claude-sonnet-4-6" || vc2.BaseURL != "https://new.cont.dev/v1" || vc2.APIKey != "sk-cont-new" {
		t.Fatalf("Continue YAML write/read round-trip mismatch: %+v", vc2)
	}

	// Aider YAML
	homeA := t.TempDir()
	aiderYAML := filepath.Join(homeA, ".aider.conf.yml")
	mustWriteFile(t, aiderYAML, "model: gpt-4o\nopenai-api-base: https://old.aider.dev/v1\nopenai-api-key: sk-aider-old\nauto-commits: false\n")
	agAider := makeTestAgent(t, "aider", homeA)
	va := ReadVisualConfig(agAider)
	if va.Model != "gpt-4o" || va.BaseURL != "https://old.aider.dev/v1" || va.APIKey != "sk-aider-old" {
		t.Fatalf("Aider YAML read mismatch: %+v", va)
	}
	if err := ApplyVisualConfig(agAider, VisualConfig{
		Model:   "gpt-5.4",
		BaseURL: "https://new.aider.dev/v1",
		APIKey:  "sk-aider-new",
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(aider yaml) failed: %v", err)
	}
	va2 := ReadVisualConfig(agAider)
	if va2.Model != "gpt-5.4" || va2.BaseURL != "https://new.aider.dev/v1" || va2.APIKey != "sk-aider-new" {
		t.Fatalf("Aider YAML write/read round-trip mismatch: %+v", va2)
	}
	if !strings.Contains(mustReadFile(t, aiderYAML), "auto-commits: false") {
		t.Fatalf("expected unrelated aider YAML field preserved:\n%s", mustReadFile(t, aiderYAML))
	}
}

func base64URLEncode(b []byte) string {
	const enc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	var out strings.Builder
	for i := 0; i < len(b); i += 3 {
		var v uint32
		rem := len(b) - i
		v |= uint32(b[i]) << 16
		if rem > 1 {
			v |= uint32(b[i+1]) << 8
		}
		if rem > 2 {
			v |= uint32(b[i+2])
		}
		out.WriteByte(enc[(v>>18)&0x3f])
		out.WriteByte(enc[(v>>12)&0x3f])
		if rem > 1 {
			out.WriteByte(enc[(v>>6)&0x3f])
		}
		if rem > 2 {
			out.WriteByte(enc[v&0x3f])
		}
	}
	return out.String()
}

func TestCodexCatalogSwitchWithoutVerifiedResult(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cfg := filepath.Join(home, ".codex", "config.toml")
	mustWriteFile(t, cfg, `model_provider="relay"
model_context_window=262144
model_auto_compact_token_limit=150000
[model_providers.relay]
name="Relay"
base_url="https://example.com/old"
model_catalog_url="https://example.com/old/models"
wire_api="responses"
`)
	ag := makeTestAgent(t, "codex", home)
	v := ReadVisualConfig(ag)
	v.BaseURL = "https://example.com/new"
	if err := ApplyVisualConfig(ag, v, t.TempDir(), 3); err != nil {
		t.Fatal(err)
	}
	text := mustReadFile(t, cfg)
	for _, k := range []string{"model_catalog_url", "model_context_window", "model_auto_compact_token_limit"} {
		if strings.Contains(text, k) {
			t.Fatal(k)
		}
	}
}

func TestGrokUpstreamDoesNotRecoverClearedKey(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cfg := filepath.Join(home, ".grok", "config.toml")
	mustWriteFile(t, cfg, `[models]
default="work"
[model.work]
model="grok-4.5"
base_url="https://old.example/v1"
api_key="previous-key"
`)
	ag := makeTestAgent(t, "grokbuild", home)
	v := ReadVisualConfig(ag)
	v.APIKey = ""
	v.BaseURL = "https://new.example/v1"
	if err := ApplyVisualConfig(ag, v, t.TempDir(), 3); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mustReadFile(t, cfg), "previous-key") {
		t.Fatal("old upstream credential retained")
	}
}

func TestCodexCatalogDualWindowAndContextWindowNormalization(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"models":[{
		"slug":"gpt-5.6-sol",
		"display_name":"GPT-5.6-Sol",
		"visibility":"list",
		"supported_in_api":true,
		"priority":1,
		"shell_type":"unified_exec",
		"support_verbosity":true,
		"experimental_supported_tools":[],
		"truncation_policy":{"mode":"tokens","limit":10000},
		"supported_reasoning_levels":[{"effort":"high","description":"High"}],
		"base_instructions":"inst",
		"context_window":272000,
		"max_context_window":872000
	},{
		"slug":"amazon-ergo",
		"display_name":"Amazon Ergo",
		"visibility":"list",
		"supported_in_api":true,
		"priority":2,
		"shell_type":"unified_exec",
		"support_verbosity":false,
		"experimental_supported_tools":[],
		"truncation_policy":{"mode":"tokens","limit":10000},
		"supported_reasoning_levels":[{"effort":"high","description":"High"}],
		"base_instructions":"inst",
		"context_window":1000000,
		"max_context_window":1000000,
		"effective_context_window_percent":95
	}]}`)
	models, ok := ParseCodexCatalog(raw)
	if !ok || len(models) != 2 {
		t.Fatalf("ParseCodexCatalog failed: ok=%v len=%d", ok, len(models))
	}
	if models[0].ContextWindow != 272000 || models[0].MaxContextWindow != 872000 || models[0].DefaultUsableWindow() != 258400 || models[0].MaxUsableWindow() != 828400 {
		t.Fatalf("unexpected gpt-5.6-sol windows: %+v def=%d max=%d", models[0], models[0].DefaultUsableWindow(), models[0].MaxUsableWindow())
	}
	if models[1].DefaultUsableWindow() != 950000 || models[1].MaxUsableWindow() != 950000 {
		t.Fatalf("unexpected amazon-ergo windows: def=%d max=%d", models[1].DefaultUsableWindow(), models[1].MaxUsableWindow())
	}
	if got, err := NormalizeCodexContextWindow("872K"); err != nil || got != "872000" {
		t.Fatalf("NormalizeCodexContextWindow(872K) = %q, %v", got, err)
	}
	if got, err := NormalizeCodexContextWindow("1M"); err != nil || got != "1000000" {
		t.Fatalf("NormalizeCodexContextWindow(1M) = %q, %v", got, err)
	}
	if _, err := NormalizeCodexContextWindow("100"); err == nil {
		t.Fatal("expected error for below-min context window")
	}
	if !models[0].CompactConflict("872000", "180000") {
		t.Fatal("expected compact conflict for 180K compact under 872K window")
	}
	if models[0].CompactConflict("872000", "700000") || models[0].CompactConflict("872000", "") {
		t.Fatal("unexpected compact conflict for safe or empty compact limit")
	}
}

func TestCodexResolvedWindowAndCompactLimit(t *testing.T) {
	limit := int64(200000)
	w := CodexWindow{ContextWindow: 272000, MaxContextWindow: 872000, AutoCompactTokenLimit: &limit}
	if w.Usable("1M") != 828400 || w.CompactConflict("1M", "450000") || w.DefaultCompactLimit("1M") != limit || !w.CompactConflict("1M", "") {
		t.Fatal("window, headroom or catalog compression ignored")
	}
	if w.DefaultCompactLimit("128K") != 115200 {
		t.Fatal("missing 90% cap on a smaller override")
	}
	if got := w.Presets(); len(got) != 2 || got[1].Value != "872000" {
		t.Fatalf("wrong unlock choice: %v", got)
	}
	w.MaxContextWindow = w.ContextWindow
	if got := w.Presets(); len(got) != 1 || got[0].Value != "" || w.ExceedsStandardTier("1M") {
		t.Fatalf("fixed model advertised unlock or tier: %v", got)
	}
	w.MaxContextWindow = 0
	if got := w.Presets(); len(got) != 3 || got[1].ID == "unlock" || w.Usable("1M") != 950000 {
		t.Fatalf("unknown maximum advertised as known: %v", got)
	}
}

func TestApplyVisualConfigCodexContextWindowAndDiscoveryRepair(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	authPath := filepath.Join(home, ".codex", "auth.json")

	mustWriteFile(t, cfgPath, strings.Join([]string{
		`model = "gpt-5.6-sol"`,
		`model_provider = "relay"`,
		`model_context_window = 262144`,
		``,
		`[features]`,
		`api_key_model_discovery = false`,
		``,
		`[model_providers.relay]`,
		`name = "OpenAI"`,
		`base_url = "https://nexus.itssx.com/api/codex_canary_v01"`,
		`model_catalog_url = "https://nexus.itssx.com/api/codex_canary_v01/models"`,
		`wire_api = "responses"`,
		`requires_openai_auth = true`,
		``,
	}, "\n"))
	mustWriteFile(t, authPath, `{"OPENAI_API_KEY":"sk-1","auth_mode":"apikey"}`)

	ag := makeTestAgent(t, "codex", home)
	initial := ReadVisualConfig(ag)
	if initial.ModelContextWindow != "262144" {
		t.Fatalf("readCodexVisual ModelContextWindow = %q, want 262144", initial.ModelContextWindow)
	}

	// 1. Switch endpoint WITH explicit ModelContextWindow + verified catalog: writes new window & repairs api_key_model_discovery = true
	if err := ApplyVisualConfig(ag, VisualConfig{
		BaseURL:             "https://nexus.itssx.com/api/claude_max_lite",
		APIKey:              "sk-1",
		Model:               "gpt-5.6-sol",
		WireAPI:             "responses",
		CodexCatalogURL:     "https://nexus.itssx.com/api/claude_max_lite/models",
		ModelContextWindow:  "872K",
		ContextWindowEdited: true,
	}, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(explicit window on switch) failed: %v", err)
	}
	got := mustReadFile(t, cfgPath)
	for _, want := range []string{
		`model_context_window = 872000`,
		`model_catalog_url = "https://nexus.itssx.com/api/claude_max_lite/models"`,
		`api_key_model_discovery = true`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in config.toml:\n%s", want, got)
		}
	}

	// 2. Explicit clear deletes model_context_window to follow catalog default
	vClear := ReadVisualConfig(ag)
	vClear.ModelContextWindow = ""
	vClear.ContextWindowEdited = true
	if err := ApplyVisualConfig(ag, vClear, snapDir, 10); err != nil {
		t.Fatalf("ApplyVisualConfig(clear window) failed: %v", err)
	}
	if strings.Contains(mustReadFile(t, cfgPath), "model_context_window") {
		t.Fatalf("expected model_context_window removed on explicit clear:\n%s", mustReadFile(t, cfgPath))
	}
}
