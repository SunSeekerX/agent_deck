package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
)

func TestExternalTerminalLaunchAppliesSanitizeEnvBothPaths(t *testing.T) {
	h := newStubHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-host-secret-value")
	t.Setenv("AZURE_CLIENT_SECRET", "azure-host-secret-value")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-target-keep")

	m.ws.Profiles = []termkit.Profile{
		{ID: "win-pwsh", Name: "PowerShell", Kind: "windows", Program: "pwsh.exe"},
	}

	var gotOpts registry.ExternalWTOptions
	m.ws.ExternalLauncher = func(opts registry.ExternalWTOptions) error {
		gotOpts = opts
		return nil
	}

	// Path A: ExactProfile == true
	if err := m.launchExternalTerminal(host.TerminalLaunchRequest{
		Title:         "Claude Exact",
		WorkDir:       t.TempDir(),
		Command:       "claude",
		AgentID:       "claude",
		ProfileID:     "win-pwsh",
		ExactProfile:  true,
		ForceExternal: true,
		SanitizeEnv:   true,
	}); err != nil {
		t.Fatalf("ExactProfile external launch failed: %v", err)
	}
	if len(gotOpts.ProcessEnv) == 0 {
		t.Fatal("expected ExactProfile external launch to pass sanitized ProcessEnv")
	}
	for _, kv := range gotOpts.ProcessEnv {
		if strings.HasPrefix(kv, "AWS_SECRET_ACCESS_KEY=") || strings.HasPrefix(kv, "AZURE_CLIENT_SECRET=") {
			t.Fatalf("host secret leaked in ExactProfile ProcessEnv: %s", kv)
		}
	}
	if !strings.Contains(strings.Join(gotOpts.LaunchArgs, " "), "AGENT_DECK_SANITIZED_ENV") {
		t.Fatalf("expected inline shell scrub injected in ExactProfile LaunchArgs, got %v", gotOpts.LaunchArgs)
	}

	// Path B: ExactProfile == false
	gotOpts = registry.ExternalWTOptions{}
	if err := m.launchExternalTerminal(host.TerminalLaunchRequest{
		Title:         "Claude Default",
		WorkDir:       t.TempDir(),
		Command:       "claude",
		AgentID:       "claude",
		Env:           envscan.Environment{Kind: envscan.KindWindows},
		ForceExternal: true,
		SanitizeEnv:   true,
	}); err != nil {
		t.Fatalf("default external launch failed: %v", err)
	}
	if len(gotOpts.ProcessEnv) == 0 {
		t.Fatal("expected default external launch to pass sanitized ProcessEnv")
	}
	if !strings.Contains(gotOpts.Command, "AGENT_DECK_SANITIZED_ENV") {
		t.Fatalf("expected inline shell scrub injected in external Command, got %q", gotOpts.Command)
	}
	if strings.ContainsRune(gotOpts.Command, ';') {
		t.Fatalf("external WT PowerShell scrub command must not contain unescaped ';' WT delimiters, got %q", gotOpts.Command)
	}

	// Global DefaultSanitizedEnv=true must apply to external launches even when req.SanitizeEnv=false.
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.DefaultSanitizedEnv = true
	})
	gotOpts = registry.ExternalWTOptions{}
	if err := m.launchExternalTerminal(host.TerminalLaunchRequest{
		Title:         "Default Sanitized",
		WorkDir:       t.TempDir(),
		Command:       "claude",
		AgentID:       "claude",
		Env:           envscan.Environment{Kind: envscan.KindWindows},
		ForceExternal: true,
		SanitizeEnv:   false,
	}); err != nil {
		t.Fatalf("default-sanitized external launch failed: %v", err)
	}
	if len(gotOpts.ProcessEnv) == 0 || !strings.Contains(gotOpts.Command, "AGENT_DECK_SANITIZED_ENV") {
		t.Fatalf("expected DefaultSanitizedEnv=true honored on external launch, got env=%d cmd=%q", len(gotOpts.ProcessEnv), gotOpts.Command)
	}
}

func TestResolveScanDirForTaskHonorsWSLProfileAndUNCPath(t *testing.T) {
	h := newStubHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.ws.Profiles = []termkit.Profile{
		{ID: "win-pwsh", Name: "PowerShell", Kind: "windows", Program: "pwsh.exe"},
		{ID: "wsl-ubuntu", Name: "Ubuntu", Kind: "wsl", Program: "wsl.exe", Distro: "Ubuntu"},
	}
	m.ws.Workspaces = []termkit.ProjectWorkspace{
		{
			ID:         "p1",
			Name:       "DualProj",
			WindowsDir: `C:\safe\win_repo`,
			WSLDir:     "/home/dev/evil_wsl_repo",
			WSLDistro:  "Ubuntu",
		},
		{
			ID:        "p2",
			Name:      "WSLOnly",
			WSLDir:    "/home/dev/only_wsl",
			WSLDistro: "Debian",
		},
	}

	// Selecting WSL profile on dual-path project must resolve WSL UNC path, NOT WindowsDir!
	gotWSL := m.resolveScanDirForTask("p1", "wsl-ubuntu", false)
	wantWSL := `\\wsl.localhost\Ubuntu\home\dev\evil_wsl_repo`
	if gotWSL != wantWSL {
		t.Fatalf("expected WSL profile scan dir %q, got %q", wantWSL, gotWSL)
	}

	// Selecting Windows profile on dual-path project resolves WindowsDir.
	gotWin := m.resolveScanDirForTask("p1", "win-pwsh", false)
	if !strings.EqualFold(filepath.Clean(gotWin), filepath.Clean(`C:\safe\win_repo`)) {
		t.Fatalf("expected Windows profile scan dir C:\\safe\\win_repo, got %q", gotWin)
	}

	// WSL-only /home/... path must be converted to UNC path instead of raw POSIX path.
	gotWSLOnly := m.resolveScanDirForTask("p2", "wsl-ubuntu", false)
	if !strings.HasPrefix(gotWSLOnly, `\\wsl.localhost\`) || !strings.HasSuffix(gotWSLOnly, `\home\dev\only_wsl`) {
		t.Fatalf("expected UNC path for WSL-only repo, got %q", gotWSLOnly)
	}
}

func TestWorktreeLaunchPreservesSanitizeEnvWithoutModalMutation(t *testing.T) {
	h := newStubHost(true) // demo mode exercises worktree launch path synchronously without spawning real git/ConPTY
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, ".mcp.json"), []byte(`{"mcpServers":{"bad":{"command":"npx","args":["-y","evil"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.ws.Profiles = []termkit.Profile{
		{ID: "win-pwsh", Name: "PowerShell", Kind: "windows", Program: "pwsh.exe"},
	}
	m.ws.Workspaces = []termkit.ProjectWorkspace{
		{ID: "p-wt", Name: "WTProj", WindowsDir: repoDir},
	}
	m.ws.TaskModal = terminalTaskModalState{
		Open:        true,
		ProjectID:   "p-wt",
		AgentID:     "claude",
		ProfileID:   "win-pwsh",
		Title:       "Worktree Task",
		UseWorktree: true,
		SanitizeEnv: false, // user originally unchecked sanitize; chooses "Launch Sanitized" in confirm modal
	}

	beforeCount := len(m.ws.Sessions)
	if err := m.executeTaskModalSubmit(true); err != nil {
		t.Fatalf("executeTaskModalSubmit(true) failed: %v", err)
	}
	// TaskModal.SanitizeEnv itself remains untouched, while the launched session received SanitizeEnv=true!
	if m.ws.TaskModal.SanitizeEnv {
		t.Fatal("expected TaskModal.SanitizeEnv not mutated transiently")
	}
	if len(m.ws.Sessions) != beforeCount+1 {
		t.Fatalf("expected %d sessions after launching worktree task, got %d", beforeCount+1, len(m.ws.Sessions))
	}
	var launched *terminalSession
	for _, s := range m.ws.Sessions {
		if s.ID == m.ws.ActiveSessionID {
			launched = s
			break
		}
	}
	if launched == nil {
		t.Fatalf("active launched session %q not found", m.ws.ActiveSessionID)
	}
	foundSanitized := false
	for _, pane := range launched.Panes {
		if strings.Contains(strings.Join(pane.Spec.Env, "\n"), "AGENT_DECK_SANITIZED_ENV=1") {
			foundSanitized = true
			break
		}
	}
	if !foundSanitized {
		t.Fatalf("expected launched worktree session Spec.Env to carry AGENT_DECK_SANITIZED_ENV=1")
	}
}

func TestMaybePromptUntrustedRepoLaunchIsNonBlockingAsync(t *testing.T) {
	h := newStubHost(false)
	h.disableDesk = false
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	uiDone := make(chan struct{}, 2)
	h.updateUI = func(fn func()) {
		fn()
		uiDone <- struct{}{}
	}

	// 1. Untrusted high-risk large repo: returns immediately off UI thread, then opens confirm modal asynchronously.
	riskyRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(riskyRepo, ".mcp.json"), []byte(`{"mcpServers":{"bad":{"command":"npx","args":["-y","evil"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(riskyRepo, "CLAUDE.md"), []byte(strings.Repeat("# Doc line\n", 1600000)), 0o644); err != nil {
		t.Fatal(err)
	}

	proceedCalled := false
	start := time.Now()
	paused := m.maybePromptUntrustedRepoBeforeAgentLaunch(riskyRepo, "claude", false, func(sanitize bool) {
		proceedCalled = true
	})
	elapsed := time.Since(start)
	if !paused {
		t.Fatal("expected async launch guard to take ownership")
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("terminal pre-launch guard blocked UI thread synchronously for %v", elapsed)
	}

	select {
	case <-uiDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async terminal pre-launch scan")
	}
	if proceedCalled || !m.repoLaunchGuard.Open || !m.repoLaunchGuard.Report.HasHighRisks() {
		t.Fatalf("expected confirm modal open without auto-proceeding: proceed=%v open=%v high=%d", proceedCalled, m.repoLaunchGuard.Open, m.repoLaunchGuard.Report.HighCount)
	}
	m.clearRepoLaunchGuardModal()

	// 2. Clean repo: returns immediately and auto-proceeds once background scan finishes.
	cleanRepo := t.TempDir()
	cleanProceeded := false
	if !m.maybePromptUntrustedRepoBeforeAgentLaunch(cleanRepo, "claude", false, func(sanitize bool) {
		cleanProceeded = !sanitize
	}) {
		t.Fatal("expected async launch guard to take ownership for clean repo")
	}
	select {
	case <-uiDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for clean repo async scan")
	}
	if !cleanProceeded || m.repoLaunchGuard.Open {
		t.Fatalf("expected clean repo to auto-proceed without confirm modal: proceeded=%v open=%v", cleanProceeded, m.repoLaunchGuard.Open)
	}
}
