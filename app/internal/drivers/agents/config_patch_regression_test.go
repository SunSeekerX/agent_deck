package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
)

// TestRecheck29ConcurrentAccountSwitchCoherence 回归测试 #1：
// 多协程并发切号必须串行化，绝不能留下账号文件与令牌文件分属不同账号的混合身份。
func TestRecheck29ConcurrentAccountSwitchCoherence(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}

	accA := SavedOAuthAccount{
		ID:      "gem-a",
		AgentID: "gemini",
		Account: "alice@example.com",
		Files: []SavedOAuthFile{
			{RelKey: "gemini_accounts", Name: "google_accounts.json", Content: `{"active":"alice@example.com"}`},
			{RelKey: "gemini_oauth_creds", Name: "oauth_creds.json", Content: `{"access_token":"tok-alice","refresh_token":"ref-alice"}`},
		},
	}
	accB := SavedOAuthAccount{
		ID:      "gem-b",
		AgentID: "gemini",
		Account: "bob@example.com",
		Files: []SavedOAuthFile{
			{RelKey: "gemini_accounts", Name: "google_accounts.json", Content: `{"active":"bob@example.com"}`},
			{RelKey: "gemini_oauth_creds", Name: "oauth_creds.json", Content: `{"access_token":"tok-bob","refresh_token":"ref-bob"}`},
		},
	}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		target := accA
		if i%2 == 1 {
			target = accB
		}
		wg.Add(1)
		go func(acc SavedOAuthAccount) {
			defer wg.Done()
			if _, err := SwitchToSavedAccount(dataDir, snapDir, 10, acc, env); err != nil {
				errs <- err
			}
		}(target)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SwitchToSavedAccount failed: %v", err)
	}

	gotAcc := mustReadFile(t, filepath.Join(home, ".gemini", "google_accounts.json"))
	gotCred := mustReadFile(t, filepath.Join(home, ".gemini", "oauth_creds.json"))
	isAlice := strings.Contains(gotAcc, "alice@example.com") && strings.Contains(gotCred, "tok-alice")
	isBob := strings.Contains(gotAcc, "bob@example.com") && strings.Contains(gotCred, "tok-bob")
	if !isAlice && !isBob {
		t.Fatalf("mixed identity left on disk!\naccounts=%s\ncreds=%s", gotAcc, gotCred)
	}
}

// TestRecheck29RejectCorruptCredentialBundle 回归测试 #2：
// 收藏包中的普通 JSON 凭证载荷若已损坏（如 {broken），预校验必须直接拒绝写入，保留磁盘健康凭证。
func TestRecheck29RejectCorruptCredentialBundle(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}

	accPath := filepath.Join(home, ".gemini", "google_accounts.json")
	credPath := filepath.Join(home, ".gemini", "oauth_creds.json")
	mustWriteFile(t, accPath, `{"active":"healthy@example.com"}`)
	mustWriteFile(t, credPath, `{"access_token":"healthy-tok"}`)

	corrupt := SavedOAuthAccount{
		ID:      "gem-corrupt",
		AgentID: "gemini",
		Account: "broken@example.com",
		Files: []SavedOAuthFile{
			{RelKey: "gemini_accounts", Name: "google_accounts.json", Content: `{"active":"broken@example.com"}`},
			{RelKey: "gemini_oauth_creds", Name: "oauth_creds.json", Content: `{broken`},
		},
	}

	if _, err := SwitchToSavedAccount(dataDir, snapDir, 10, corrupt, env); err == nil {
		t.Fatal("expected corrupt JSON credential bundle to be rejected before writing disk")
	}
	if got := mustReadFile(t, accPath); !strings.Contains(got, "healthy@example.com") {
		t.Fatalf("healthy google_accounts.json was overwritten: %s", got)
	}
	if got := mustReadFile(t, credPath); !strings.Contains(got, "healthy-tok") {
		t.Fatalf("healthy oauth_creds.json was overwritten: %s", got)
	}
}

// TestRecheck29NullClaudeStateDoesNotPanic 回归测试 #3：
// .claude.json 内容为 null 时切号不得 panic（assignment to entry in nil map），应安全转为合法 JSON 对象写入 oauthAccount。
func TestRecheck29NullClaudeStateDoesNotPanic(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}

	statePath := filepath.Join(home, ".claude.json")
	credPath := filepath.Join(home, ".claude", ".credentials.json")
	mustWriteFile(t, statePath, "null\n")
	mustWriteFile(t, credPath, `{"claudeAiOauth":{"accessToken":"old-tok"}}`)

	target := SavedOAuthAccount{
		ID:      "cc-null-safe",
		AgentID: "claude",
		Account: "safe@example.com",
		Files: []SavedOAuthFile{
			{RelKey: "claude_credentials", Name: ".credentials.json", Content: `{"claudeAiOauth":{"accessToken":"new-tok"}}`},
			{RelKey: "claude_oauth_patch", Name: ".claude.json", Content: `{"emailAddress":"safe@example.com"}`},
		},
	}

	if _, err := SwitchToSavedAccount(dataDir, snapDir, 10, target, env); err != nil {
		t.Fatalf("SwitchToSavedAccount failed on null .claude.json: %v", err)
	}
	var top map[string]any
	if err := json.Unmarshal([]byte(mustReadFile(t, statePath)), &top); err != nil {
		t.Fatalf("resulting .claude.json invalid: %v", err)
	}
	oauthObj, _ := top["oauthAccount"].(map[string]any)
	if oauthObj["emailAddress"] != "safe@example.com" {
		t.Fatalf("expected oauthAccount.emailAddress=safe@example.com, got %+v", top)
	}
}

// TestRecheck29OpenCodeDirectRoundTrip 回归测试 #13：
// OpenCode 官方默认配置经 Routing -> Direct 切回后，必须彻底清除本地网关 baseURL 与 apiKey 覆写。
func TestRecheck29OpenCodeDirectRoundTrip(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".config", "opencode", "opencode.json")
	mustWriteFile(t, cfgPath, "{\n  \"model\": \"openai/gpt-5\"\n}\n")

	ag := makeTestAgent(t, "opencode", home)
	gwURL := "http://127.0.0.1:18787/proxy/windows:opencode"
	gwKey := "agentdeck-gateway"

	if err := ConfigureGatewayRouteWithAuth(ag, appcfg.RouteRouting, gwURL, gwKey, "", "", snapDir, 10); err != nil {
		t.Fatalf("switch OpenCode to routing failed: %v", err)
	}
	visRoute := ReadVisualConfig(ag)
	if visRoute.BaseURL != gwURL {
		t.Fatalf("expected gateway URL after routing, got %q", visRoute.BaseURL)
	}

	if err := ConfigureGatewayRouteWithAuth(ag, appcfg.RouteDirect, gwURL, gwKey, "", "", snapDir, 10); err != nil {
		t.Fatalf("switch OpenCode back to direct failed: %v", err)
	}
	visDirect := ReadVisualConfig(ag)
	if visDirect.BaseURL != "" || visDirect.APIKey != "" {
		t.Fatalf("expected OpenCode official Direct to clear gateway endpoint/key, got url=%q key=%q", visDirect.BaseURL, visDirect.APIKey)
	}
	rawAfter := mustReadFile(t, cfgPath)
	if strings.Contains(rawAfter, "127.0.0.1:18787") || strings.Contains(rawAfter, gwKey) {
		t.Fatalf("gateway URL/key leaked in opencode.json after Direct:\n%s", rawAfter)
	}
	// 原有 model 字段必须保持完好
	var doc map[string]any
	if err := json.Unmarshal([]byte(rawAfter), &doc); err != nil || doc["model"] != "openai/gpt-5" {
		t.Fatalf("expected model preserved in opencode.json, got err=%v raw=%s", err, rawAfter)
	}
	_ = os.RemoveAll(snapDir)
}
