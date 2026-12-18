package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
)

func makeTestEnvWithID(t *testing.T, id string, kind envscan.Kind, label string) envscan.Environment {
	t.Helper()
	root := t.TempDir()
	return envscan.Environment{
		ID:              id,
		Kind:            kind,
		Label:           label,
		HomeDir:         root,
		AppDataDir:      filepath.Join(root, "AppData", "Roaming"),
		LocalAppDataDir: filepath.Join(root, "AppData", "Local"),
		XDGConfigDir:    filepath.Join(root, ".config"),
		XDGDataDir:      filepath.Join(root, ".local", "share"),
		IsPrimary:       kind == envscan.KindWindows,
		Available:       true,
	}
}

func TestCopyAccountToEnvLeavesTargetDiskUntouchedAndDeduplicates(t *testing.T) {
	t.Parallel()
	winEnv := makeTestEnvWithID(t, "windows", envscan.KindWindows, "Windows 11")
	wslEnv := makeTestEnvWithID(t, "wsl:ubuntu-24.04:demo", envscan.KindWSL, "WSL · Ubuntu 24.04")
	dataDir := filepath.Join(t.TempDir(), "data")

	// Source account on Windows: alice@anthropic.test
	writeTestFile(t, winEnv.JoinHome(".claude.json"), []byte(`{
		"mcpServers": {"win_mcp": {"command": "npx"}},
		"oauthAccount": {"emailAddress": "alice@anthropic.test", "organizationRateLimitTier": "default_claude_max_20x"}
	}`))
	writeTestFile(t, winEnv.JoinHome(".claude", ".credentials.json"), []byte(`{
		"claudeAiOauth": {"accessToken": "tok-win-alice", "refreshToken": "ref-win-alice", "subscriptionType": "max"}
	}`))

	// Target environment on WSL already signed in as bob@anthropic.test (UNSAVED)
	wslClaudeJSON := wslEnv.JoinHome(".claude.json")
	wslCredsJSON := wslEnv.JoinHome(".claude", ".credentials.json")
	wslOrigClaude := `{"mcpServers":{"wsl_only":{"command":"node"}},"oauthAccount":{"emailAddress":"bob@anthropic.test","organizationRateLimitTier":"claude_pro"}}`
	wslOrigCreds := `{"claudeAiOauth":{"accessToken":"tok-wsl-bob","refreshToken":"ref-wsl-bob","subscriptionType":"pro"}}`
	writeTestFile(t, wslClaudeJSON, []byte(wslOrigClaude))
	writeTestFile(t, wslCredsJSON, []byte(wslOrigCreds))

	past := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	for _, p := range []string{wslClaudeJSON, wslCredsJSON} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	claudeSpec, _ := FindSpec("claude")
	winAg := DiscoveredAgent{Spec: claudeSpec, Env: winEnv, Installed: true, OAuth: DetectOAuthAccount(winEnv, "claude")}
	savedWin, err := CaptureCurrentAccount(dataDir, winAg, "Primary Work")
	if err != nil {
		t.Fatalf("CaptureCurrentAccount win failed: %v", err)
	}

	// Copy to WSL vault only (must NOT touch WSL login files on disk)
	copied, err := CopyAccountToEnv(dataDir, savedWin.ID, wslEnv)
	if err != nil {
		t.Fatalf("CopyAccountToEnv failed: %v", err)
	}
	if copied.EnvID != wslEnv.ID || copied.EnvLabel != wslEnv.Label || copied.Account != "alice@anthropic.test" {
		t.Fatalf("unexpected copied record: %+v", copied)
	}
	if copied.ID == savedWin.ID {
		t.Fatalf("expected distinct vault record ID for target env copy, got same %q", copied.ID)
	}
	if !copied.LastUsedAt.IsZero() {
		t.Fatalf("expected LastUsedAt zero for vault-only copy, got %v", copied.LastUsedAt)
	}
	if len(copied.Files) != len(savedWin.Files) || len(copied.Files) == 0 {
		t.Fatalf("expected credential files cloned, got %d vs %d", len(copied.Files), len(savedWin.Files))
	}

	// Verify WSL disk files and active login are completely untouched
	if got, _ := os.ReadFile(wslClaudeJSON); string(got) != wslOrigClaude {
		t.Fatalf("CopyAccountToEnv modified target .claude.json: %s", string(got))
	}
	if got, _ := os.ReadFile(wslCredsJSON); string(got) != wslOrigCreds {
		t.Fatalf("CopyAccountToEnv modified target .credentials.json: %s", string(got))
	}
	for _, p := range []string{wslClaudeJSON, wslCredsJSON} {
		info, statErr := os.Stat(p)
		if statErr != nil || !info.ModTime().Equal(past) {
			t.Fatalf("expected %s mtime untouched after CopyAccountToEnv: err=%v mtime=%v want=%v", p, statErr, info.ModTime(), past)
		}
	}
	if activeWSL := DetectOAuthAccount(wslEnv, "claude"); activeWSL == nil || activeWSL.Account != "bob@anthropic.test" {
		t.Fatalf("expected WSL active login to remain bob@anthropic.test, got %+v", activeWSL)
	}

	// Verify vault contains 2 records (Windows + WSL)
	allAfterFirst, err := ListSavedAccounts(dataDir)
	if err != nil {
		t.Fatalf("ListSavedAccounts failed: %v", err)
	}
	if len(allAfterFirst) != 2 {
		t.Fatalf("expected 2 saved accounts after first copy, got %d: %+v", len(allAfterFirst), allAfterFirst)
	}

	// Second CopyAccountToEnv must deduplicate in place without creating a 3rd record
	copiedAgain, err := CopyAccountToEnv(dataDir, savedWin.ID, wslEnv)
	if err != nil {
		t.Fatalf("second CopyAccountToEnv failed: %v", err)
	}
	if copiedAgain.ID != copied.ID {
		t.Fatalf("expected deduplicated copy to keep ID %q, got %q", copied.ID, copiedAgain.ID)
	}
	allAfterSecond, err := ListSavedAccounts(dataDir)
	if err != nil {
		t.Fatalf("ListSavedAccounts second failed: %v", err)
	}
	if len(allAfterSecond) != 2 {
		t.Fatalf("expected 2 deduplicated saved accounts, got %d", len(allAfterSecond))
	}

	// Validation errors
	if _, err := CopyAccountToEnv(dataDir, "nonexistent", wslEnv); err == nil {
		t.Fatal("expected error for nonexistent account ID")
	}
	if _, err := CopyAccountToEnv(dataDir, savedWin.ID, envscan.Environment{ID: "wsl:empty"}); err == nil {
		t.Fatal("expected error for target env missing HomeDir")
	}
}

func TestSyncAccountToEnvSwitchesWithSnapshotAndUpdatesVault(t *testing.T) {
	t.Parallel()
	winEnv := makeTestEnvWithID(t, "windows", envscan.KindWindows, "Windows 11")
	wslEnv := makeTestEnvWithID(t, "wsl:ubuntu-24.04:demo", envscan.KindWSL, "WSL · Ubuntu 24.04")
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	writeTestFile(t, winEnv.JoinHome(".claude.json"), []byte(`{
		"oauthAccount": {"emailAddress": "alice@anthropic.test", "organizationRateLimitTier": "default_claude_max_20x"}
	}`))
	writeTestFile(t, winEnv.JoinHome(".claude", ".credentials.json"), []byte(`{
		"claudeAiOauth": {"accessToken": "tok-win-alice", "refreshToken": "ref-win-alice", "subscriptionType": "max"}
	}`))
	writeTestFile(t, wslEnv.JoinHome(".claude.json"), []byte(`{
		"mcpServers": {"wsl_keep": {"command": "npx"}},
		"oauthAccount": {"emailAddress": "bob@anthropic.test", "organizationRateLimitTier": "claude_pro"}
	}`))
	writeTestFile(t, wslEnv.JoinHome(".claude", ".credentials.json"), []byte(`{
		"claudeAiOauth": {"accessToken": "tok-wsl-bob", "refreshToken": "ref-wsl-bob", "subscriptionType": "pro"}
	}`))

	claudeSpec, _ := FindSpec("claude")
	winAg := DiscoveredAgent{Spec: claudeSpec, Env: winEnv, Installed: true, OAuth: DetectOAuthAccount(winEnv, "claude")}
	savedWin, err := CaptureCurrentAccount(dataDir, winAg, "Primary")
	if err != nil {
		t.Fatalf("CaptureCurrentAccount failed: %v", err)
	}

	res, err := SyncAccountToEnv(dataDir, savedWin.ID, wslEnv, snapDir, 10)
	if err != nil {
		t.Fatalf("SyncAccountToEnv failed: %v", err)
	}
	if res.UpdatedOAuth == nil || res.UpdatedOAuth.Account != "alice@anthropic.test" {
		t.Fatalf("expected WSL active account switched to alice@anthropic.test, got %+v", res.UpdatedOAuth)
	}
	if len(res.BackupPaths) < 2 {
		t.Fatalf("expected pre-switch backup snapshots for WSL files, got %+v", res.BackupPaths)
	}
	if _, hasBase := appcfg.GetBaselineSnapshot(snapDir, "claude", wslEnv.JoinHome(".claude", ".credentials.json")); !hasBase {
		t.Fatal("expected permanent baseline snapshot created for WSL credentials before switch")
	}

	rawWSL, err := os.ReadFile(wslEnv.JoinHome(".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawWSL), "wsl_keep") {
		t.Fatalf("expected SyncAccountToEnv to preserve WSL mcpServers, got: %s", string(rawWSL))
	}

	allSaved, err := ListSavedAccounts(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	foundWSL := false
	for _, acc := range allSaved {
		if acc.EnvID == wslEnv.ID && acc.Account == "alice@anthropic.test" && !acc.LastUsedAt.IsZero() {
			foundWSL = true
		}
	}
	if !foundWSL {
		t.Fatalf("expected deduplicated WSL vault entry created with LastUsedAt set, got %+v", allSaved)
	}
}
