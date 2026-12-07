package registry

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
)

func makeSyntheticJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	raw, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	pay := base64.RawURLEncoding.EncodeToString(raw)
	return hdr + "." + pay + ".sig"
}

func makeTestEnv(t *testing.T) envscan.Environment {
	t.Helper()
	root := t.TempDir()
	env := envscan.Environment{
		ID:              "windows",
		Kind:            envscan.KindWindows,
		Label:           "Windows Test",
		HomeDir:         root,
		AppDataDir:      filepath.Join(root, "AppData", "Roaming"),
		LocalAppDataDir: filepath.Join(root, "AppData", "Local"),
		XDGConfigDir:    filepath.Join(root, ".config"),
		XDGDataDir:      filepath.Join(root, ".local", "share"),
		IsPrimary:       true,
		Available:       true,
	}
	return env
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDetectOAuthAllProviders(t *testing.T) {
	t.Parallel()
	env := makeTestEnv(t)
	futureMs := time.Now().Add(2 * time.Hour).UnixMilli()
	futureUnix := time.Now().Add(3 * time.Hour).Unix()
	futureISO := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)

	// 1. Claude Code (.claude.json + .claude/.credentials.json)
	writeTestFile(t, env.JoinHome(".claude.json"), []byte(`{
		"mcpServers": {"keep": {"command": "npx"}},
		"oauthAccount": {
			"accountUuid": "uuid-claude-1",
			"emailAddress": "alice@anthropic.test",
			"displayName": "Alice",
			"organizationType": "claude_max",
			"organizationRateLimitTier": "default_claude_max_20x"
		}
	}`))
	writeTestFile(t, env.JoinHome(".claude", ".credentials.json"), []byte(`{
		"claudeAiOauth": {
			"accessToken": "sk-ant-oat-test-1",
			"refreshToken": "sk-ant-ort-test-1",
			"expiresAt": `+jsonInt(futureMs)+`,
			"subscriptionType": "max",
			"rateLimitTier": "default_claude_max_20x"
		}
	}`))
	claudeOA := DetectOAuthAccount(env, "claude")
	if claudeOA == nil || claudeOA.Account != "alice@anthropic.test" || claudeOA.Plan != "Max 20x" || !claudeOA.CanSwitch || claudeOA.Expired {
		t.Fatalf("unexpected claude oauth: %+v", claudeOA)
	}

	// 2. Codex CLI (JWT id_token with chatgpt_plan_type)
	codexJWT := makeSyntheticJWT(t, map[string]any{
		"email": "bob@openai.test",
		"name":  "Bob",
		"exp":   futureUnix,
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_plan_type": "plus",
		},
	})
	writeTestFile(t, env.JoinHome(".codex", "auth.json"), []byte(`{
		"auth_mode": "chatgpt",
		"tokens": {
			"id_token": "`+codexJWT+`",
			"access_token": "`+codexJWT+`",
			"refresh_token": "rt_codex_1",
			"account_id": "acc_123456"
		}
	}`))
	codexOA := DetectOAuthAccount(env, "codex")
	if codexOA == nil || codexOA.Account != "bob@openai.test" || codexOA.Plan != "ChatGPT Plus" || !codexOA.CanSwitch {
		t.Fatalf("unexpected codex oauth: %+v", codexOA)
	}

	// 3. Gemini CLI (inactive historical account vs active)
	writeTestFile(t, env.JoinHome(".gemini", "google_accounts.json"), []byte(`{"active": null, "old": ["old@gmail.test"]}`))
	gemOld := DetectOAuthAccount(env, "gemini")
	if gemOld == nil || gemOld.Active || gemOld.Account != "old@gmail.test" {
		t.Fatalf("expected inactive historical gemini oauth, got %+v", gemOld)
	}
	writeTestFile(t, env.JoinHome(".gemini", "google_accounts.json"), []byte(`{"active": "carol@gmail.test", "old": []}`))
	writeTestFile(t, env.JoinHome(".gemini", "oauth_creds.json"), []byte(`{"access_token": "ya29.test", "refresh_token": "1//test", "expiry_date": `+jsonInt(futureMs)+`}`))
	gemActive := DetectOAuthAccount(env, "gemini")
	if gemActive == nil || !gemActive.Active || gemActive.Account != "carol@gmail.test" || !gemActive.CanSwitch {
		t.Fatalf("expected active gemini oauth, got %+v", gemActive)
	}

	// 4. Grok Build (.grok/auth.json)
	writeTestFile(t, env.JoinHome(".grok", "auth.json"), []byte(`{
		"https://auth.x.ai::client-1": {
			"key": "eyJ.test.sig",
			"auth_mode": "oidc",
			"email": "dave@x.test",
			"first_name": "Dave",
			"last_name": "Li",
			"refresh_token": "rt_grok_1",
			"expires_at": "`+futureISO+`"
		}
	}`))
	grokOA := DetectOAuthAccount(env, "grokbuild")
	if grokOA == nil || grokOA.Account != "dave@x.test" || grokOA.DisplayName != "Dave Li" || !grokOA.CanSwitch {
		t.Fatalf("unexpected grok oauth: %+v", grokOA)
	}

	// 5. Copilot with UTF-8 BOM
	bom := []byte{0xEF, 0xBB, 0xBF}
	writeTestFile(t, env.JoinHome(".copilot", "config.json"), append(bom, []byte(`{"last_logged_in_user":{"login":"octocat","host":"github.com"}}`)...))
	copOA := DetectOAuthAccount(env, "copilot")
	if copOA == nil || copOA.Account != "octocat" || !copOA.Active {
		t.Fatalf("unexpected copilot oauth: %+v", copOA)
	}

	// 6. OpenCode
	writeTestFile(t, env.JoinXDGData("opencode", "auth.json"), []byte(`{
		"anthropic": {"type": "oauth", "access": "a1", "refresh": "r1", "expires": `+jsonInt(futureMs)+`},
		"openai": {"type": "oauth", "access": "a2", "refresh": "r2", "expires": `+jsonInt(futureMs)+`}
	}`))
	ocOA := DetectOAuthAccount(env, "opencode")
	if ocOA == nil || ocOA.Account != "anthropic, openai" || !ocOA.CanSwitch {
		t.Fatalf("unexpected opencode oauth: %+v", ocOA)
	}

	// 7. Cursor SQLite ItemTable
	curDB := env.JoinAppData("Cursor", "User", "globalStorage", "state.vscdb")
	if err := os.MkdirAll(filepath.Dir(curDB), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", curDB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT);
		INSERT INTO ItemTable(key, value) VALUES ('cursorAuth/cachedEmail', 'eve@cursor.test'), ('cursorAuth/stripeMembershipType', 'pro');`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	curOA := DetectOAuthAccount(env, "cursor")
	if curOA == nil || curOA.Account != "eve@cursor.test" || curOA.Plan != "PRO" || curOA.CanSwitch {
		t.Fatalf("unexpected cursor oauth: %+v", curOA)
	}

	// 8. Privacy mask
	if got := MaskAccountPrivacy("demo0001@example.com"); got != "de***01@example.com" {
		t.Fatalf("unexpected masked email: %s", got)
	}
}

func TestAccountVaultCaptureAndSwitchClaudeAndKiro(t *testing.T) {
	t.Parallel()
	env := makeTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")
	futureISO := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)

	// --- Claude Code 外科手术式切号（保留 .claude.json 里的 mcpServers） ---
	writeTestFile(t, env.JoinHome(".claude.json"), []byte(`{
		"mcpServers": {"my_mcp": {"command": "npx"}},
		"oauthAccount": {"emailAddress": "acc1@claude.test", "organizationRateLimitTier": "default_claude_max_20x"}
	}`))
	writeTestFile(t, env.JoinHome(".claude", ".credentials.json"), []byte(`{
		"claudeAiOauth": {"accessToken": "tok-1", "refreshToken": "ref-1", "subscriptionType": "max"}
	}`))
	claudeSpec, _ := FindSpec("claude")
	ag1 := DiscoveredAgent{Spec: claudeSpec, Env: env, Installed: true, OAuth: DetectOAuthAccount(env, "claude")}
	saved1, err := CaptureCurrentAccount(dataDir, ag1, "主力号")
	if err != nil {
		t.Fatalf("capture claude acc1 failed: %v", err)
	}

	// 磁盘切换到账号 2 并收藏
	writeTestFile(t, env.JoinHome(".claude.json"), []byte(`{
		"mcpServers": {"my_mcp": {"command": "npx"}, "extra_mcp": {"url": "http://localhost:8080"}},
		"oauthAccount": {"emailAddress": "acc2@claude.test", "organizationRateLimitTier": "claude_pro"}
	}`))
	writeTestFile(t, env.JoinHome(".claude", ".credentials.json"), []byte(`{
		"claudeAiOauth": {"accessToken": "tok-2", "refreshToken": "ref-2", "subscriptionType": "pro"}
	}`))
	ag2 := DiscoveredAgent{Spec: claudeSpec, Env: env, Installed: true, OAuth: DetectOAuthAccount(env, "claude")}
	if _, err := CaptureCurrentAccount(dataDir, ag2, "备用号"); err != nil {
		t.Fatalf("capture claude acc2 failed: %v", err)
	}

	// 一键切回账号 1，验证 oauthAccount 切换成功且 extra_mcp 被完整保留，且自动创建了 baseline 快照！
	swRes, err := SwitchToSavedAccount(dataDir, snapDir, 10, saved1, env)
	if err != nil {
		t.Fatalf("switch claude back to acc1 failed: %v", err)
	}
	if swRes.UpdatedOAuth == nil || swRes.UpdatedOAuth.Account != "acc1@claude.test" {
		t.Fatalf("expected switched claude acc1, got %+v", swRes.UpdatedOAuth)
	}
	rawClaudeJSON, err := os.ReadFile(env.JoinHome(".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawClaudeJSON), "extra_mcp") {
		t.Fatalf("expected surgical patch to preserve extra_mcp in .claude.json, got: %s", string(rawClaudeJSON))
	}
	if _, hasBase := appcfg.GetBaselineSnapshot(snapDir, "claude", env.JoinHome(".claude", ".credentials.json")); !hasBase {
		t.Fatalf("expected permanent baseline backup created before first account switch")
	}

	// --- Kiro IDE 与 Kiro CLI 各自独立 OAuth 收藏/切号（互不覆盖）---
	ssoDir := env.JoinHome(".aws", "sso", "cache")
	cliDB := filepath.Join(env.LocalAppDataDir, "kiro-cli", "data.sqlite3")
	if err := os.MkdirAll(filepath.Dir(cliDB), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", cliDB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE auth_kv (key TEXT PRIMARY KEY, value TEXT);
		CREATE TABLE state (key TEXT PRIMARY KEY, value TEXT);
		INSERT INTO auth_kv(key, value) VALUES ('kirocli:social:token', '{"access_token":"cli-tok-1","refresh_token":"cli-ref-1","provider":"google","auth_method":"social"}');
		INSERT INTO state(key, value) VALUES ('api.codewhisperer.profile', '{"arn":"arn:1","profile_name":"Social_Default_Profile"}');`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(ssoDir, "kiro-auth-token.json"), []byte(`{
		"accessToken": "ide-tok-1",
		"refreshToken": "ide-ref-1",
		"profileArn": "arn:aws:codewhisperer:us-east-1:699475941385:profile/SOCIAL1",
		"expiresAt": "`+futureISO+`",
		"authMethod": "social",
		"provider": "Google"
	}`))
	// 放一个陈旧的客户端注册文件，稍后 Kiro IDE 切回 social 账号时应被自动清理
	staleReg := filepath.Join(ssoDir, "deadbeef1234.json")
	writeTestFile(t, staleReg, []byte(`{"clientId":"old","clientSecret":"old"}`))

	kiroSpec, _ := FindSpec("kiro")
	kiroAg := DiscoveredAgent{Spec: kiroSpec, Env: env, Installed: true, OAuth: DetectOAuthAccount(env, "kiro")}
	if kiroAg.OAuth == nil || kiroAg.OAuth.Plan != "social · IDE" {
		t.Fatalf("expected Kiro IDE-only OAuth detected, got %+v", kiroAg.OAuth)
	}
	kiroSaved, err := CaptureCurrentAccount(dataDir, kiroAg, "Google IDE 主号")
	if err != nil {
		t.Fatalf("capture kiro IDE failed: %v", err)
	}

	kiroCLISpec, _ := FindSpec("kiro_cli")
	kiroCLIAg := DiscoveredAgent{Spec: kiroCLISpec, Env: env, Installed: true, OAuth: DetectOAuthAccount(env, "kiro_cli")}
	if kiroCLIAg.OAuth == nil || kiroCLIAg.OAuth.Plan != "social · CLI" {
		t.Fatalf("expected Kiro CLI-only OAuth detected, got %+v", kiroCLIAg.OAuth)
	}
	kiroCLISaved, err := CaptureCurrentAccount(dataDir, kiroCLIAg, "Google CLI 主号")
	if err != nil {
		t.Fatalf("capture kiro CLI failed: %v", err)
	}

	// 模拟 Kiro IDE 切到另一个账号，再切回：仅修改 IDE 凭据并清理旧 reg，不触发 CLI SQLite 写入
	writeTestFile(t, filepath.Join(ssoDir, "kiro-auth-token.json"), []byte(`{
		"accessToken": "ide-tok-2",
		"refreshToken": "ide-ref-2",
		"expiresAt": "`+futureISO+`",
		"authMethod": "IdC",
		"provider": "BuilderId",
		"clientIdHash": "deadbeef1234"
	}`))
	kRes, err := SwitchToSavedAccount(dataDir, snapDir, 10, kiroSaved, env)
	if err != nil {
		t.Fatalf("switch kiro IDE failed: %v", err)
	}
	if kRes.CLISynced || kRes.PrunedRegFiles != 1 {
		t.Fatalf("expected kiro IDE switch to prune 1 stale reg without touching CLI sqlite, got %+v", kRes)
	}
	if _, statErr := os.Stat(staleReg); !os.IsNotExist(statErr) {
		t.Fatalf("expected stale client reg %s removed on social switch", staleReg)
	}

	// 模拟 Kiro CLI SQLite 变更后切回：仅写 CLI SQLite，不触碰 IDE token
	if err := writeKiroCLISnapshot(cliDB, kiroCLISnapshot{
		AuthKV: map[string]string{"kirocli:social:token": `{"access_token":"cli-tok-2","refresh_token":"cli-ref-2","provider":"google","auth_method":"social"}`},
		State:  map[string]string{},
	}); err != nil {
		t.Fatal(err)
	}
	kCLIRes, err := SwitchToSavedAccount(dataDir, snapDir, 10, kiroCLISaved, env)
	if err != nil {
		t.Fatalf("switch kiro CLI failed: %v", err)
	}
	if !kCLIRes.CLISynced {
		t.Fatalf("expected kiro_cli switch to sync CLI sqlite, got %+v", kCLIRes)
	}
	if snapAfter, rerr := readKiroCLISnapshot(cliDB); rerr != nil || !strings.Contains(snapAfter.AuthKV["kirocli:social:token"], "cli-tok-1") {
		t.Fatalf("expected kiro_cli sqlite restored to cli-tok-1, got %+v err=%v", snapAfter, rerr)
	}

	logs, err := appcfg.ListChangeLogs(dataDir, 20)
	if err != nil || len(logs) < 2 {
		t.Fatalf("expected account switch audit logs persisted, got %d err=%v", len(logs), err)
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
