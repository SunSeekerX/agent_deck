package ui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/uistore"
)

func TestProgramStatusEventAndHookFusionWithSettlementGrace(t *testing.T) {
	if agentTurnSettlementGrace != 3*time.Second {
		t.Fatalf("agentTurnSettlementGrace = %v, want 3s", agentTurnSettlementGrace)
	}

	m, h, sess, pane := newRadarFixture(t)
	defer m.Shutdown(context.Background())
	m.settlementGraceOverride = 40 * time.Millisecond
	h.active = host.ModuleAgents // unfocused
	pane.WorkDir = `D:\code\ssx\agent_deck`
	sess.AgentID = "agy"
	sess.Activity = "idle"
	sess.WorkCyclePending = false

	// 1. onTerminalPaneProgramStatus publishes host.TerminalProgramStatusEvent on EventBus.
	var (
		progMu   sync.Mutex
		progEvts []host.TerminalProgramStatusEvent
	)
	unsubProg := uistore.Subscribe(h.Events(), func(ev host.TerminalProgramStatusEvent) {
		progMu.Lock()
		progEvts = append(progEvts, ev)
		progMu.Unlock()
	})
	defer unsubProg()

	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusWorking,
		App:      "agy",
		Title:    "Editing",
	})
	progMu.Lock()
	if len(progEvts) != 1 || progEvts[0].SessionID != sess.ID || progEvts[0].State != "working" || progEvts[0].AgentID != "antigravity" || progEvts[0].WorkDir != `D:\code\ssx\agent_deck` {
		progMu.Unlock()
		t.Fatalf("unexpected TerminalProgramStatusEvent: %+v", progEvts)
	}
	progMu.Unlock()

	// 2. Hook event matched by active session WorkDir (WSL <-> Windows path normalization).
	sess.Activity = "idle"
	sess.WorkCyclePending = false
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "antigravity",
		EventName: "PreToolUse",
		State:     "working",
		WorkDir:   "/mnt/d/code/ssx/agent_deck",
	})
	if sess.Activity != "working" || sess.HookState != "working" {
		t.Fatalf("expected WorkDir-matched hook to set working, got act=%q hook=%q", sess.Activity, sess.HookState)
	}

	// 3. cmux 3s settlement grace: OSC 7501 idle while Hook still says working stays working initially,
	// then settles to idle after grace if no Stop hook arrives.
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusIdle,
	})
	if sess.Activity != "working" {
		t.Fatalf("expected session to stay working during settlement grace, got %q", sess.Activity)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		h.uiMu.Lock()
		act := sess.Activity
		hState := sess.HookState
		h.uiMu.Unlock()
		if act == "idle" && hState == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.uiMu.Lock()
	if sess.Activity != "idle" || sess.HookState != "idle" {
		act, hState := sess.Activity, sess.HookState
		h.uiMu.Unlock()
		t.Fatalf("expected settlement timer to settle to idle, got act=%q hook=%q", act, hState)
	}
	h.uiMu.Unlock()

	// 4. Hook Stop cancels pending settlement timer and transitions cleanly to attention/ready.
	h.notifs = nil
	sess.LastAlertSoundAt = time.Time{}
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "antigravity",
		SessionID: sess.ID,
		EventName: "PreToolUse",
		State:     "working",
	})
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusDone,
	})
	if sess.Activity != "working" {
		t.Fatalf("expected OSC done during Hook working to enter settlement grace, got %q", sess.Activity)
	}
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "antigravity",
		SessionID: sess.ID,
		EventName: "Stop",
		State:     "done",
		FullyIdle: true,
	})
	if !sess.NeedsAttention || sess.AttentionKind != "ready" {
		t.Fatalf("expected Stop hook to complete turn into attention/ready, got needs=%v kind=%q act=%q", sess.NeedsAttention, sess.AttentionKind, sess.Activity)
	}

	// 5. AGY Hook says working + OSC 7501 reports waiting -> OSC 7501 immediately elevates to attention.
	m.MarkSessionSeen(sess)
	sess.LastAlertSoundAt = time.Time{}
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "antigravity",
		SessionID: sess.ID,
		EventName: "PreToolUse",
		State:     "working",
	})
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusWaiting,
		Kind:     "permission",
		Title:    "Approve command",
	})
	if !sess.NeedsAttention || sess.AttentionKind != "action_required" || sess.Activity != "attention" {
		t.Fatalf("expected OSC 7501 waiting to elevate over AGY Hook working, got act=%q needs=%v kind=%q", sess.Activity, sess.NeedsAttention, sess.AttentionKind)
	}

	// 6. Hook waiting and error states apply cleanly via SessionID.
	m.MarkSessionSeen(sess)
	sess.LastAlertSoundAt = time.Time{}
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "codex",
		SessionID: sess.ID,
		EventName: "PermissionRequest",
		State:     "waiting",
		ToolName:  "shell",
		Message:   "Approve rm",
	})
	if !sess.NeedsAttention || sess.AttentionKind != "action_required" || sess.AttentionReason != "Approve rm" {
		t.Fatalf("expected Hook waiting to raise attention, got needs=%v kind=%q reason=%q", sess.NeedsAttention, sess.AttentionKind, sess.AttentionReason)
	}
	m.MarkSessionSeen(sess)
	sess.LastAlertSoundAt = time.Time{}
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "codex",
		SessionID: sess.ID,
		EventName: "Error",
		State:     "error",
		Message:   "Subprocess crashed",
	})
	if !sess.NeedsAttention || sess.AttentionKind != "exit_error" || sess.AttentionReason != "Subprocess crashed" {
		t.Fatalf("expected Hook error to raise exit_error, got needs=%v kind=%q reason=%q", sess.NeedsAttention, sess.AttentionKind, sess.AttentionReason)
	}

	// 7. Shutdown cancels pending settlement timers cleanly.
	m.MarkSessionSeen(sess)
	uistore.Publish(h.Events(), host.AgentProgramHookEvent{
		AgentID:   "antigravity",
		SessionID: sess.ID,
		EventName: "PreToolUse",
		State:     "working",
	})
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusIdle,
	})
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown error: %v", err)
	}
	m.settlementMu.Lock()
	remaining := len(m.settlementTimers)
	m.settlementMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected all settlement timers cancelled on Shutdown, got %d remaining", remaining)
	}
}

type stubHookReceiverPort struct {
	coordPath string
}

func (s *stubHookReceiverPort) EnsureHookReceiver() (string, error) {
	return s.coordPath, nil
}

func (s *stubHookReceiverPort) HookCoordFilePath() string {
	return s.coordPath
}

func envSliceLookupCI(env []string, key string) (string, bool) {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

func TestTerminalLaunchInjectsHookEnvVarsWindowsAndWSL(t *testing.T) {
	t.Setenv("AGENT_DECK_SESSION_ID", "")
	t.Setenv("AGENT_DECK_WORK_DIR", "")
	t.Setenv("AGENT_DECK_HOOK_COORD_FILE", "")

	m, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	m.ws.Profiles = []termkit.Profile{
		{ID: "win-pwsh", Name: "PowerShell", Kind: "windows", Program: "powershell.exe", IsDefault: true},
		{ID: "wsl-u24", Name: "WSL Ubuntu", Kind: "wsl", Distro: "Ubuntu-24.04", Program: "wsl.exe"},
	}

	winDir := t.TempDir()
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
	wslEnv := envscan.Environment{ID: "wsl:Ubuntu-24.04", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", Label: "Ubuntu-24.04"}

	// 1. Without HookReceiverPort: session ID + workDir are still injected, coord file omitted.
	sessNoPort, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:   "Win NoPort",
		WorkDir: winDir,
		Env:     winEnv,
	})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal (no port): %v", err)
	}
	paneNoPort := sessNoPort.activePane()
	if got, _ := envSliceLookupCI(paneNoPort.Spec.Env, "AGENT_DECK_SESSION_ID"); got != sessNoPort.ID {
		t.Fatalf("AGENT_DECK_SESSION_ID = %q, want %q", got, sessNoPort.ID)
	}
	if got, _ := envSliceLookupCI(paneNoPort.Spec.Env, "AGENT_DECK_WORK_DIR"); got != filepath.Clean(winDir) {
		t.Fatalf("AGENT_DECK_WORK_DIR = %q, want %q", got, filepath.Clean(winDir))
	}
	if got, _ := envSliceLookupCI(paneNoPort.Spec.Env, "AGENT_DECK_HOOK_COORD_FILE"); got != "" {
		t.Fatalf("expected empty AGENT_DECK_HOOK_COORD_FILE without HookReceiverPort, got %q", got)
	}

	// 2. Register HookReceiverPort: Windows receives Windows path, WSL receives translated /mnt/... path + WSLENV.
	const winCoordPath = `D:\data\agent_deck\hook_endpoint.json`
	host.ProvideService[host.HookReceiverPort](h, &stubHookReceiverPort{coordPath: winCoordPath})

	sessWin, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:   "Win Hook",
		WorkDir: winDir,
		Env:     winEnv,
	})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal (win): %v", err)
	}
	paneWin := sessWin.activePane()
	if got, _ := envSliceLookupCI(paneWin.Spec.Env, "AGENT_DECK_SESSION_ID"); got != sessWin.ID {
		t.Fatalf("win AGENT_DECK_SESSION_ID = %q, want %q", got, sessWin.ID)
	}
	if got, _ := envSliceLookupCI(paneWin.Spec.Env, "AGENT_DECK_WORK_DIR"); got != filepath.Clean(winDir) {
		t.Fatalf("win AGENT_DECK_WORK_DIR = %q, want %q", got, filepath.Clean(winDir))
	}
	if got, _ := envSliceLookupCI(paneWin.Spec.Env, "AGENT_DECK_HOOK_COORD_FILE"); got != winCoordPath {
		t.Fatalf("win AGENT_DECK_HOOK_COORD_FILE = %q, want %q", got, winCoordPath)
	}

	sessWSL, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:   "WSL Hook",
		WorkDir: `\\wsl.localhost\Ubuntu-24.04\home\ssx\repo`,
		Env:     wslEnv,
	})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal (wsl): %v", err)
	}
	paneWSL := sessWSL.activePane()
	if got, _ := envSliceLookupCI(paneWSL.Spec.Env, "AGENT_DECK_SESSION_ID"); got != sessWSL.ID {
		t.Fatalf("wsl AGENT_DECK_SESSION_ID = %q, want %q", got, sessWSL.ID)
	}
	if got, _ := envSliceLookupCI(paneWSL.Spec.Env, "AGENT_DECK_WORK_DIR"); got != "/home/ssx/repo" {
		t.Fatalf("wsl AGENT_DECK_WORK_DIR = %q, want /home/ssx/repo", got)
	}
	if got, _ := envSliceLookupCI(paneWSL.Spec.Env, "AGENT_DECK_HOOK_COORD_FILE"); got != "/mnt/d/data/agent_deck/hook_endpoint.json" {
		t.Fatalf("wsl AGENT_DECK_HOOK_COORD_FILE = %q, want /mnt/d/data/agent_deck/hook_endpoint.json", got)
	}
	wslEnvVal, _ := envSliceLookupCI(paneWSL.Spec.Env, "WSLENV")
	for _, wantKey := range []string{"AGENT_DECK_SESSION_ID", "AGENT_DECK_WORK_DIR", "AGENT_DECK_HOOK_COORD_FILE"} {
		if !strings.Contains(wslEnvVal, wantKey) {
			t.Fatalf("expected WSLENV %q to include %s", wslEnvVal, wantKey)
		}
	}

	// 3. Explicit ExtraEnv values must not be overwritten.
	sessOverride, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:   "Custom Override",
		WorkDir: winDir,
		Env:     winEnv,
		ExtraEnv: map[string]string{
			"AGENT_DECK_SESSION_ID":      "custom-sess-99",
			"AGENT_DECK_WORK_DIR":        `C:\custom\dir`,
			"AGENT_DECK_HOOK_COORD_FILE": `C:\custom\hook.json`,
		},
	})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal (override): %v", err)
	}
	paneOverride := sessOverride.activePane()
	if got, _ := envSliceLookupCI(paneOverride.Spec.Env, "AGENT_DECK_SESSION_ID"); got != "custom-sess-99" {
		t.Fatalf("override AGENT_DECK_SESSION_ID = %q, want custom-sess-99", got)
	}
	if got, _ := envSliceLookupCI(paneOverride.Spec.Env, "AGENT_DECK_WORK_DIR"); got != `C:\custom\dir` {
		t.Fatalf("override AGENT_DECK_WORK_DIR = %q, want C:\\custom\\dir", got)
	}
	if got, _ := envSliceLookupCI(paneOverride.Spec.Env, "AGENT_DECK_HOOK_COORD_FILE"); got != `C:\custom\hook.json` {
		t.Fatalf("override AGENT_DECK_HOOK_COORD_FILE = %q, want C:\\custom\\hook.json", got)
	}
}
