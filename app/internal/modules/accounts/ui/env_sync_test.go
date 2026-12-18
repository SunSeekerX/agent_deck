package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func writeEnvSyncTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitAccountUICallback(t *testing.T, ch <-chan func(), label string) {
	t.Helper()
	select {
	case fn := <-ch:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for accounts UI callback: %s", label)
	}
}

func TestAccountsEnvSyncModalDefaultCopyAndProtectedSwitchFlow(t *testing.T) {
	winHome := t.TempDir()
	wslHome := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	winEnv := envscan.Environment{
		ID:        "windows",
		Kind:      envscan.KindWindows,
		Label:     "Windows 11",
		HomeDir:   winHome,
		IsPrimary: true,
		Available: true,
	}
	wslEnv := envscan.Environment{
		ID:        "wsl:ubuntu-24.04:demo",
		Kind:      envscan.KindWSL,
		Distro:    "Ubuntu-24.04",
		Label:     "WSL · Ubuntu 24.04",
		HomeDir:   wslHome,
		Available: true,
	}

	// Windows signed in as alice@anthropic.test and captured to vault
	writeEnvSyncTestFile(t, winEnv.JoinHome(".claude.json"), `{
		"oauthAccount": {"emailAddress": "alice@anthropic.test", "organizationRateLimitTier": "default_claude_max_20x"}
	}`)
	writeEnvSyncTestFile(t, winEnv.JoinHome(".claude", ".credentials.json"), `{
		"claudeAiOauth": {"accessToken": "tok-alice", "refreshToken": "ref-alice", "subscriptionType": "max"}
	}`)

	// WSL signed in as unsaved bob@anthropic.test
	wslClaudePath := wslEnv.JoinHome(".claude.json")
	wslCredsPath := wslEnv.JoinHome(".claude", ".credentials.json")
	wslOrigClaude := `{"mcpServers":{"wsl_srv":{"command":"npx"}},"oauthAccount":{"emailAddress":"bob@anthropic.test","organizationRateLimitTier":"claude_pro"}}`
	wslOrigCreds := `{"claudeAiOauth":{"accessToken":"tok-bob","refreshToken":"ref-bob","subscriptionType":"pro"}}`
	writeEnvSyncTestFile(t, wslClaudePath, wslOrigClaude)
	writeEnvSyncTestFile(t, wslCredsPath, wslOrigCreds)

	claudeSpec, _ := registry.FindSpec("claude")
	winAg := registry.DiscoveredAgent{
		Key:       "windows:claude",
		Spec:      claudeSpec,
		Env:       winEnv,
		Installed: true,
		OAuth:     registry.DetectOAuthAccount(winEnv, "claude"),
	}
	savedWin, err := registry.CaptureCurrentAccount(dataDir, winAg, "Primary")
	if err != nil {
		t.Fatalf("CaptureCurrentAccount failed: %v", err)
	}

	h := newStubAccountsHost(false)
	h.dataDir = dataDir
	h.snapDir = snapDir
	h.envs = []envscan.Environment{winEnv, wslEnv}
	uiQueue := make(chan func(), 16)
	h.updateHook = func(fn func()) { uiQueue <- fn }

	fx := &stubRuntimeAgents{
		agents:        []registry.DiscoveredAgent{winAg},
		savedAccounts: []registry.SavedOAuthAccount{savedWin},
	}
	port := &stubSnapshotSetterAgents{stubRuntimeAgents: fx}
	host.ProvideService[registry.AgentRuntimePort](h, port)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	// 1) Opening cross-env sync modal defaults to Mode 0 (Copy to Vault Only) and probes WSL live login
	m.OpenAccountEnvSyncModal(savedWin, wslEnv)
	if !m.envSync.Open || h.Overlays().TopOpenID() != "accounts_env_sync_modal" {
		t.Fatalf("expected accounts_env_sync_modal open, got open=%v top=%q", m.envSync.Open, h.Overlays().TopOpenID())
	}
	if m.envSync.Mode != 0 {
		t.Fatalf("expected Mode == 0 (copy to vault only) by default, got %d", m.envSync.Mode)
	}
	if !m.envSync.Probing {
		t.Fatal("expected live target probe started")
	}

	// Mode 1 must refuse commit while live target probe is still running
	m.envSync.Mode = 1
	m.commitAccountEnvSyncModal()
	if !m.envSync.Open {
		t.Fatal("expected Mode 1 commit blocked while live target probe is still in progress")
	}
	m.envSync.Mode = 0

	// Wait for live target probe to discover unsaved bob@anthropic.test in WSL
	waitAccountUICallback(t, uiQueue, "live target probe #1")
	if m.envSync.Probing {
		t.Fatal("expected Probing == false after live probe completed")
	}
	if m.envSync.TargetActive == nil || m.envSync.TargetActive.Account != "bob@anthropic.test" {
		t.Fatalf("expected live probe to detect bob@anthropic.test in WSL, got %+v", m.envSync.TargetActive)
	}
	if m.envSync.TargetActiveSaved || !m.envSync.SaveTargetFirst {
		t.Fatalf("expected unsaved target login detected with SaveTargetFirst=true, got saved=%v saveFirst=%v",
			m.envSync.TargetActiveSaved, m.envSync.SaveTargetFirst)
	}

	// Render modal in Mode 0 and Mode 1 headlessly and verify zero reactivity leaks
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 760)
	tt.Frame()
	m.envSync.Mode = 1
	m.bumpModal()
	tt.Frame()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in env sync modal: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites in env sync modal: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects in env sync modal: %v", got)
	}

	// 2) Commit in Mode 0 (default): copies alice to WSL vault ONLY, leaving WSL active login (bob) untouched on disk!
	m.envSync.Mode = 0
	m.commitAccountEnvSyncModal()
	if m.envSync.Open {
		t.Fatal("expected modal closed after Mode 0 commit")
	}
	waitAccountUICallback(t, uiQueue, "copy account to WSL vault")

	if got, _ := os.ReadFile(wslClaudePath); string(got) != wslOrigClaude {
		t.Fatalf("Mode 0 (copy-only) MUST NOT touch WSL .claude.json; got: %s", string(got))
	}
	if got, _ := os.ReadFile(wslCredsPath); string(got) != wslOrigCreds {
		t.Fatalf("Mode 0 (copy-only) MUST NOT touch WSL .credentials.json; got: %s", string(got))
	}
	vaultAfterCopy, err := registry.ListSavedAccounts(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(vaultAfterCopy) != 2 {
		t.Fatalf("expected 2 accounts in vault (win alice + wsl alice), got %d: %+v", len(vaultAfterCopy), vaultAfterCopy)
	}

	// 3) Re-open modal, pick Mode 1 (Copy & Switch) with SaveTargetFirst == true (default guard):
	//    must FIRST capture unsaved bob@anthropic.test into WSL vault, THEN switch WSL to alice@anthropic.test!
	m.OpenAccountEnvSyncModal(savedWin, wslEnv)
	waitAccountUICallback(t, uiQueue, "live target probe #2")
	if !m.envSyncHasUnsavedTarget() || !m.envSync.SaveTargetFirst {
		t.Fatalf("expected unsaved bob still detected with SaveTargetFirst=true")
	}
	m.envSync.Mode = 1
	m.commitAccountEnvSyncModal()

	// Callback 1: CaptureCurrentAccount(bob) completes and kicks off syncAccountToEnvAsync(alice -> wsl)
	waitAccountUICallback(t, uiQueue, "capture unsaved target login before switch")
	// Callback 2: SyncAccountToEnv(alice -> wsl) completes
	waitAccountUICallback(t, uiQueue, "sync account to WSL and switch")

	// Verify WSL active login is now alice@anthropic.test
	activeWSL := registry.DetectOAuthAccount(wslEnv, "claude")
	if activeWSL == nil || activeWSL.Account != "alice@anthropic.test" {
		t.Fatalf("expected WSL active login switched to alice@anthropic.test, got %+v", activeWSL)
	}

	// Verify Bob was safely captured into the WSL vault BEFORE switching (no account loss!)
	vaultAfterSwitch, err := registry.ListSavedAccounts(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	foundWSLBob := false
	foundWSLAlice := false
	for _, acc := range vaultAfterSwitch {
		if acc.EnvID == wslEnv.ID && acc.Account == "bob@anthropic.test" {
			foundWSLBob = true
		}
		if acc.EnvID == wslEnv.ID && acc.Account == "alice@anthropic.test" {
			foundWSLAlice = true
		}
	}
	if !foundWSLBob || !foundWSLAlice {
		t.Fatalf("expected both saved Bob and switched Alice in WSL vault, got: %+v", vaultAfterSwitch)
	}

	// 4) Switch WSL manually to an unsaved third account (carol@anthropic.test), open modal, explicitly
	//    uncheck SaveTargetFirst = false, and verify direct switch proceeds without saving Carol while still backing up!
	writeEnvSyncTestFile(t, wslClaudePath, `{"mcpServers":{"wsl_srv":{"command":"npx"}},"oauthAccount":{"emailAddress":"carol@anthropic.test","organizationRateLimitTier":"claude_pro"}}`)
	writeEnvSyncTestFile(t, wslCredsPath, `{"claudeAiOauth":{"accessToken":"tok-carol","refreshToken":"ref-carol","subscriptionType":"pro"}}`)
	m.OpenAccountEnvSyncModal(savedWin, wslEnv)
	waitAccountUICallback(t, uiQueue, "live target probe #3")
	if m.envSync.TargetActive == nil || m.envSync.TargetActive.Account != "carol@anthropic.test" || !m.envSync.SaveTargetFirst {
		t.Fatalf("expected unsaved carol detected with SaveTargetFirst=true, got active=%+v saveFirst=%v", m.envSync.TargetActive, m.envSync.SaveTargetFirst)
	}
	m.envSync.Mode = 1
	m.envSync.SaveTargetFirst = false
	m.commitAccountEnvSyncModal()
	waitAccountUICallback(t, uiQueue, "direct sync without saving carol")

	if activeAfter := registry.DetectOAuthAccount(wslEnv, "claude"); activeAfter == nil || activeAfter.Account != "alice@anthropic.test" {
		t.Fatalf("expected WSL switched back to alice@anthropic.test, got %+v", activeAfter)
	}
	vaultFinal, err := registry.ListSavedAccounts(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, acc := range vaultFinal {
		if acc.EnvID == wslEnv.ID && acc.Account == "carol@anthropic.test" {
			t.Fatalf("expected carol NOT saved when SaveTargetFirst was explicitly unchecked")
		}
	}
}
