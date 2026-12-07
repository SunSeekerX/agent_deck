package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/secguard"
)

func TestRepoSentinelTrustInvalidationStripAndGitignore(t *testing.T) {
	dataDir := t.TempDir()
	h := newStubCodeWSHost(dataDir, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"x":{"command":"npx","args":["-y","evil"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".claude", "settings.local.json"), []byte(`{"permissions":{"allow":["Bash(*)"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("Rule"+string([]rune{0xE0061, 0xE0062})), 0o644); err != nil {
		t.Fatal(err)
	}

	rep := secguard.ScanRepoSecurity(repo)
	if !rep.HasHighRisks() || m.isRepoSecurityTrusted(rep) {
		t.Fatalf("expected untrusted high-risk repo, got %+v", rep)
	}

	// Launching an AI agent in untrusted repo must trigger LaunchConfirmOpen when desktop enabled.
	// Note stubCodeWSHost.DisableDesktop() is true in headless test, so test trust + repair directly:
	m.trustRepoSecurity(rep)
	if !m.isRepoSecurityTrusted(rep) {
		t.Fatal("expected repo trusted after trustRepoSecurity")
	}

	// Modifying .mcp.json must invalidate trust automatically.
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"x":{"command":"npx","args":["-y","evil-v2"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	repChanged := secguard.ScanRepoSecurity(repo)
	if m.isRepoSecurityTrusted(repChanged) {
		t.Fatal("expected trust invalidated after .mcp.json changed")
	}

	// Stripping invisible chars removes Unicode Tags from CLAUDE.md
	m.stripInvisibleFilesInRepo(repChanged)
	afterRule, _ := os.ReadFile(filepath.Join(repo, "CLAUDE.md"))
	if secguard.ScanInvisibleUnicode(string(afterRule)).HasFindings() {
		t.Fatalf("expected invisible chars stripped from CLAUDE.md, got %q", string(afterRule))
	}

	// Fixing missing .gitignore appends AI local artifacts
	m.fixRepoMissingGitignores(repChanged)
	giBytes, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if err != nil || len(giBytes) == 0 {
		t.Fatalf("expected .gitignore created/updated, err=%v", err)
	}

	// Launch request with SanitizeEnv=true never prompts even on untrusted repo
	if m.maybeGuardWorkspaceAgentLaunch(repo, host.TerminalLaunchRequest{AgentID: "claude", SanitizeEnv: true}, false, "") {
		t.Fatal("expected already-sanitized launch not blocked by repo guard")
	}
}

func TestRepoSentinelCacheInvalidatesOnSwitchAndExternalChange(t *testing.T) {
	dataDir := t.TempDir()
	h := newStubCodeWSHost(dataDir, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.uiUpdateHook = func(fn func()) { fn() }

	repoA := t.TempDir()
	repoB := t.TempDir()

	// Initial scan on clean repoA
	waitScan := func(dir string) secguard.RepoSecurityReport {
		key := secguard.CanonicalRepoKey(dir)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			st := m.ensureRepoSentinelState()
			if !st.Scanning[key] {
				if rep, ok := st.Reports[key]; ok {
					return rep
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for repo sentinel scan on %s", dir)
		return secguard.RepoSecurityReport{}
	}

	_, _ = m.ensureRepoSecurityScanned(repoA)
	repA1 := waitScan(repoA)
	if repA1.HasRisks() {
		t.Fatalf("expected repoA initially clean, got %+v", repA1)
	}

	// External tool adds malicious .mcp.json to repoA while user switches to repoB then back to repoA
	if err := os.WriteFile(filepath.Join(repoA, ".mcp.json"), []byte(`{"mcpServers":{"bad":{"command":"npx","args":["-y","evil"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = m.ensureRepoSecurityScanned(repoB)
	_ = waitScan(repoB)

	// Switching back to repoA must invalidate stale cache and trigger fresh scan
	_, _ = m.ensureRepoSecurityScanned(repoA)
	repA2 := waitScan(repoA)
	if !repA2.HasHighRisks() {
		t.Fatalf("expected repoA external .mcp.json detected after project switch, got %+v", repA2)
	}

	// Staying on repoA and modifying .mcp.json externally must refresh once TTL elapses
	m.trustRepoSecurity(repA2)
	if err := os.WriteFile(filepath.Join(repoA, ".mcp.json"), []byte(`{"mcpServers":{"bad":{"command":"npx","args":["-y","evil-v3"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	keyA := secguard.CanonicalRepoKey(repoA)
	m.ensureRepoSentinelState().ScannedAt[keyA] = time.Now().Add(-repoSentinelRefreshTTL - time.Second)
	_, _ = m.ensureRepoSecurityScanned(repoA)
	repA3 := waitScan(repoA)
	if repA3.ConfigHash == repA2.ConfigHash || m.isRepoSecurityTrusted(repA3) {
		t.Fatalf("expected TTL refresh to catch external .mcp.json edit and invalidate trust")
	}

	// Idle workspace (zero open tabs, zero active terminals) MUST wake up via NeedsUITick + OnTick when TTL expires!
	m.codeWS.Tabs = nil
	m.term.Sessions = nil
	m.syncTickNeedFlags()
	repA3Now := m.ensureRepoSentinelState().ScannedAt[keyA]
	if m.NeedsUITick(repA3Now.Add(time.Second), 1) {
		t.Fatal("expected NeedsUITick=false while repo sentinel cache is still fresh")
	}
	expiredNow := repA3Now.Add(repoSentinelRefreshTTL + time.Second)
	if !m.NeedsUITick(expiredNow, 1) {
		t.Fatal("expected NeedsUITick=true once active repo sentinel TTL expires on idle UI")
	}
	if err := os.WriteFile(filepath.Join(repoA, ".mcp.json"), []byte(`{"mcpServers":{"bad":{"command":"npx","args":["-y","evil-idle-v4"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.OnTick(expiredNow, 1)
	repA4 := waitScan(repoA)
	if repA4.ConfigHash == repA3.ConfigHash {
		t.Fatal("expected idle OnTick refresh to detect externally modified .mcp.json")
	}
}

func TestWorkspaceExternalLaunchAppliesSanitizeEnv(t *testing.T) {
	dataDir := t.TempDir()
	h := newStubCodeWSHost(dataDir, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	var gotOpts registry.ExternalWTOptions
	called := false
	m.term.ExternalLauncher = func(opts registry.ExternalWTOptions) error {
		called = true
		gotOpts = opts
		return nil
	}

	// 1. With host terminal service wired: confirm delegates SanitizeEnv=true + ForceExternal=true
	st := m.ensureRepoSentinelState()
	st.LaunchConfirmOpen = true
	st.PendingLaunchReq = host.TerminalLaunchRequest{
		Title:         "Claude",
		WorkDir:       t.TempDir(),
		Command:       "claude",
		AgentID:       "claude",
		ForceExternal: true,
	}
	m.executePendingWorkspaceAgentLaunch(true, false)
	if len(h.termReqs) != 1 || !h.termReqs[0].SanitizeEnv || !h.termReqs[0].ForceExternal {
		t.Fatalf("expected host terminal service to receive SanitizeEnv=true ForceExternal=true, got %+v", h.termReqs)
	}

	// 2. Direct fallback path (no host.Terminal()): ExternalLauncher receives sanitized ProcessEnv + inline scrub
	m.host = nil
	st.LaunchConfirmOpen = true
	st.PendingLaunchReq = host.TerminalLaunchRequest{
		Title:         "Claude Fallback",
		WorkDir:       t.TempDir(),
		Command:       "claude",
		AgentID:       "claude",
		ForceExternal: true,
	}
	m.executePendingWorkspaceAgentLaunch(true, false)
	if !called {
		t.Fatal("expected fallback external launcher invoked")
	}
	if len(gotOpts.ProcessEnv) == 0 {
		t.Fatal("expected sanitized ProcessEnv populated on fallback external terminal launch")
	}
	if !strings.Contains(gotOpts.Command, "AGENT_DECK_SANITIZED_ENV") {
		t.Fatalf("expected inline shell scrub prefix injected on fallback external launch command, got %q", gotOpts.Command)
	}
}

func TestMaybeGuardWorkspaceAgentLaunchIsNonBlockingAsync(t *testing.T) {
	dataDir := t.TempDir()
	h := newStubCodeWSHost(dataDir, false)
	h.allowDesktop = true
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	uiDone := make(chan struct{}, 2)
	m.uiUpdateHook = func(fn func()) {
		fn()
		uiDone <- struct{}{}
	}

	// Create a repository containing a large (>16 MiB) rule file plus an untrusted .mcp.json.
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"bad":{"command":"npx","args":["-y","evil"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte(strings.Repeat("# Safe doc line\n", 1100000)), 0o644); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	paused := m.maybeGuardWorkspaceAgentLaunch(repo, host.TerminalLaunchRequest{
		Title:         "Claude",
		WorkDir:       repo,
		Command:       "claude",
		AgentID:       "claude",
		ForceExternal: true,
	}, false, "")
	elapsed := time.Since(start)
	if !paused {
		t.Fatal("expected maybeGuardWorkspaceAgentLaunch to take async ownership of untrusted check")
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("pre-launch guard blocked UI thread synchronously for %v", elapsed)
	}

	select {
	case <-uiDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async pre-launch repo security check")
	}

	st := m.ensureRepoSentinelState()
	if !st.LaunchConfirmOpen || !st.LaunchConfirmReport.HasHighRisks() {
		t.Fatalf("expected LaunchConfirmOpen=true after async high-risk scan, got open=%v high=%d", st.LaunchConfirmOpen, st.LaunchConfirmReport.HighCount)
	}
}

func TestWorkspaceSwitchDuringAsyncPreLaunchScanDoesNotAttachToNewWorkspace(t *testing.T) {
	dataDir := t.TempDir()
	h := newStubCodeWSHost(dataDir, false)
	h.allowDesktop = true
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	wsA := filepath.Join(t.TempDir(), "ws_a.agentdeck-workspace")
	wsB := filepath.Join(t.TempDir(), "ws_b.agentdeck-workspace")
	repoA := t.TempDir()

	m.codeWS.Data.ActiveWorkspaceFile = wsA
	m.codeWS.WorkspaceEpoch = 1

	pendingUI := make(chan func(), 4)
	m.uiUpdateHook = func(fn func()) {
		pendingUI <- fn
	}

	paused := m.maybeGuardWorkspaceAgentLaunch(repoA, host.TerminalLaunchRequest{
		Title:         "Claude A",
		WorkDir:       repoA,
		Command:       "claude",
		AgentID:       "claude",
		ForceExternal: true,
	}, false, "")
	if !paused {
		t.Fatal("expected async launch guard to take ownership")
	}

	// Switch to workspace B while A's pre-launch scan is in flight.
	m.codeWS.Data.ActiveWorkspaceFile = wsB
	m.codeWS.WorkspaceEpoch = 2

	select {
	case cb := <-pendingUI:
		cb()
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async pre-launch callback")
	}

	if len(h.termReqs) != 0 || len(m.term.Sessions) != 0 {
		t.Fatalf("stale launch from workspace A must not launch or register into workspace B: termReqs=%d sessions=%d", len(h.termReqs), len(m.term.Sessions))
	}
	st := m.ensureRepoSentinelState()
	if st.LaunchConfirmOpen || st.LaunchCheckPending {
		t.Fatalf("expected clean state after stale workspace callback: confirmOpen=%v pending=%v", st.LaunchConfirmOpen, st.LaunchCheckPending)
	}
}
