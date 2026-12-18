package ui

import (
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	registry "agent_deck/internal/drivers/agents"
)

func TestClientReloadSuccessfulActionStillRequiresVerifiedState(t *testing.T) {
	now := time.Now()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	client := registry.AffectedRunningClient{ID: "desktop", AgentID: "codex", Env: env, ChangedAt: now,
		Kind: registry.ClientKindDesktopApp, Required: true, Stale: true, ActionMode: registry.ActionRestartApp}
	plan := registry.ClientReloadPlan{AgentID: "codex", Env: env, ChangedAt: now, Clients: []registry.AffectedRunningClient{client}}
	m := New()
	if err := m.Init(newStubAgentsHost(false)); err != nil {
		t.Fatal(err)
	}
	m.clientReloadExecFn = func(registry.AffectedRunningClient, registry.ClientActionMode, envscan.Environment) registry.ClientReloadActionResult {
		return registry.ClientReloadActionResult{Success: true}
	}
	m.clientReloadEvalFn = func(registry.ClientReloadRequest) registry.ClientReloadPlan { return plan }
	m.PromptClientReload(plan)
	m.runSingleClientReloadActionAsync(client, registry.ActionRestartApp)
	if m.clientReloadModal.Resolved[client.Key()] || m.pendingReloadPlan == nil {
		t.Fatal("a successful command receipt overrode the still-stale process snapshot")
	}
	if res := m.clientReloadModal.Results[client.Key()]; res.Success || res.Error == "" {
		t.Fatalf("stale recheck must revert stale success receipt to an explicit error, got %+v", res)
	}
}

func TestClientReloadUnknownCannotResolveOrCountSuccess(t *testing.T) {
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	now := time.Now()
	req := registry.ClientReloadRequest{AgentID: "codex", Env: env, ChangedAt: now}
	cl := registry.AffectedRunningClient{ID: "codex_managed_daemon", AgentID: "codex", Kind: registry.ClientKindDaemon, Env: env, ChangedAt: now, Required: true, Stale: true, ActionMode: registry.ActionRestartDaemon}
	plan := registry.ClientReloadPlan{AgentID: "codex", Env: env, ChangedAt: now, Clients: []registry.AffectedRunningClient{cl}, SourceRequests: []registry.ClientReloadRequest{req}}
	for _, batch := range []bool{false, true} {
		for _, missing := range []bool{false, true} {
			m := New()
			if err := m.Init(newStubAgentsHost(false)); err != nil {
				t.Fatal(err)
			}
			m.clientReloadExecFn = func(registry.AffectedRunningClient, registry.ClientActionMode, envscan.Environment) registry.ClientReloadActionResult {
				return registry.ClientReloadActionResult{Success: true, NotRunning: missing}
			}
			m.clientReloadEvalFn = func(registry.ClientReloadRequest) registry.ClientReloadPlan {
				if missing {
					return plan
				}
				return registry.ClientReloadPlan{SourceRequests: plan.SourceRequests, ProbeErrors: []registry.ClientReloadProbeError{{Request: req, Message: "probe failed"}}}
			}
			m.PromptClientReload(plan)
			if batch {
				m.runBatchClientReloadAsync()
			} else {
				m.runSingleClientReloadActionAsync(cl, cl.ActionMode)
			}
			rm := m.clientReloadModal
			res := rm.Results[cl.Key()]
			if rm.Fresh[cl.Key()] || rm.Resolved[cl.Key()] || res.Success || res.Error == "" || m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 1 {
				t.Fatalf("batch=%t notRunning=%t unverified action marked successful: %+v", batch, missing, res)
			}
			if !missing && res.Error != "probe failed" {
				t.Fatalf("missing probe error: %+v", res)
			}
		}
	}
}

func TestClientReloadBatchRevertsUnverifiedSuccessCount(t *testing.T) {
	now := time.Now()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	okClient := registry.AffectedRunningClient{ID: "desktop", AgentID: "codex", Env: env, ChangedAt: now,
		Kind: registry.ClientKindDesktopApp, Required: true, Stale: true, ActionMode: registry.ActionRestartApp}
	staleDaemon := registry.AffectedRunningClient{ID: "codex_managed_daemon", AgentID: "codex", Env: env, ChangedAt: now,
		Kind: registry.ClientKindDaemon, Required: true, Stale: true, ActionMode: registry.ActionRestartDaemon}
	plan := registry.ClientReloadPlan{AgentID: "codex", Env: env, ChangedAt: now, Clients: []registry.AffectedRunningClient{okClient, staleDaemon}}
	m := New()
	if err := m.Init(newStubAgentsHost(false)); err != nil {
		t.Fatal(err)
	}
	m.clientReloadExecFn = func(registry.AffectedRunningClient, registry.ClientActionMode, envscan.Environment) registry.ClientReloadActionResult {
		return registry.ClientReloadActionResult{Success: true, Message: "ok"}
	}
	m.clientReloadEvalFn = func(registry.ClientReloadRequest) registry.ClientReloadPlan {
		// 仅桌面端真正重启消失，守护进程仍处于陈旧态
		return registry.ClientReloadPlan{AgentID: "codex", Env: env, ChangedAt: now, Clients: []registry.AffectedRunningClient{staleDaemon}}
	}
	m.PromptClientReload(plan)
	m.runBatchClientReloadAsync()
	if !m.clientReloadModal.Results[okClient.Key()].Success {
		t.Fatalf("verified client should keep success receipt: %+v", m.clientReloadModal.Results[okClient.Key()])
	}
	if res := m.clientReloadModal.Results[staleDaemon.Key()]; res.Success || res.Error == "" {
		t.Fatalf("unverified stale daemon must revert to failure in batch reload, got %+v", res)
	}
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 1 {
		t.Fatalf("expected 1 unresolved blocking client in pendingReloadPlan, got %+v", m.pendingReloadPlan)
	}
}

func TestClientReloadActionsKeepTheirOwnEnvironment(t *testing.T) {
	now := time.Now()
	envs := []envscan.Environment{
		{ID: "windows", Kind: envscan.KindWindows, HomeDir: `C:\Users\demo`},
		{ID: "wsl:Ubuntu:demo", Kind: envscan.KindWSL, Distro: "Ubuntu", HomeDir: `\\wsl.localhost\Ubuntu\home\demo`},
		{ID: "wsl:Debian:demo", Kind: envscan.KindWSL, Distro: "Debian", HomeDir: `\\wsl.localhost\Debian\home\demo`},
	}
	probe := registry.ClientReloadEnv{ReadCodexDaemon: func(req registry.ClientReloadRequest, _ []registry.ProcessRecord) (*registry.DaemonPIDRecord, error) {
		return &registry.DaemonPIDRecord{PID: 100, Alive: true, StartedAt: now.Add(-time.Hour), IsWSL: req.Env.Kind == envscan.KindWSL}, nil
	}}
	var plans []registry.ClientReloadPlan
	for _, env := range envs {
		plans = append(plans, registry.EvaluateClientReloadWithEnv(registry.ClientReloadRequest{AgentID: "codex", Env: env, ChangedAt: now}, probe))
	}
	m := New()
	if err := m.Init(newStubAgentsHost(false)); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	m.clientReloadExecFn = func(cl registry.AffectedRunningClient, _ registry.ClientActionMode, env envscan.Environment) registry.ClientReloadActionResult {
		if env.ID != cl.Env.ID {
			t.Fatal("action changed environment")
		}
		seen[env.ID]++
		return registry.ClientReloadActionResult{Success: true}
	}
	m.clientReloadEvalFn = func(req registry.ClientReloadRequest) registry.ClientReloadPlan {
		return registry.ClientReloadPlan{SourceRequests: req.SubRequests}
	}
	for _, plan := range plans {
		m.PromptClientReload(plan)
		m.closeClientReloadModal()
	}
	m.OpenClientReloadModal(*m.pendingReloadPlan)
	if got := len(m.batchRestartableClientsInModal()); got != 3 {
		t.Fatalf("expected 3 independent targets, got %d", got)
	}
	m.runBatchClientReloadAsync()
	for _, env := range envs {
		if seen[env.ID] != 1 {
			t.Fatalf("environment %s executed %d times", env.ID, seen[env.ID])
		}
	}
	if len(m.clientReloadModal.Results) != 3 {
		t.Fatal("action receipts collided")
	}
}

func TestClientReloadOpeningDrawerPlanPreservesPendingClients(t *testing.T) {
	m := New()
	if err := m.Init(newStubAgentsHost(false)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	first := sampleCodexMixedReloadPlan(now)
	m.PromptClientReload(first)
	m.closeClientReloadModal()
	second := registry.ClientReloadPlan{AgentID: "claude_desktop", Env: first.Env, ChangedAt: now,
		Clients: []registry.AffectedRunningClient{{ID: "claude_desktop_app", AgentID: "claude_desktop", Kind: registry.ClientKindDesktopApp, Required: true, Stale: true}},
	}
	m.OpenClientReloadModal(second)
	m.closeClientReloadModal()
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != first.RequiredBlockingCount()+1 {
		t.Fatal("opening a drawer-specific plan discarded another agent's pending clients")
	}
}

func TestClientReloadAliasRequestsRemainAfterClosingMergedModal(t *testing.T) {
	now := time.Now()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	probe := registry.ClientReloadEnv{ListProcesses: func(envscan.Environment) ([]registry.ProcessRecord, error) {
		return []registry.ProcessRecord{
			{PID: 5, Name: "code.exe"},
			{PID: 10, ParentPID: 5, Name: "claude.exe", ExePath: `C:\Users\demo\.vscode\extensions\anthropic.claude-code-2\claude.exe`, StdoutPipe: true, CmdLine: "claude --output-format stream-json", StartedAt: now.Add(-time.Hour), GUIKnown: true},
			{PID: 20, Name: "chatgpt.exe", ExePath: `C:\Apps\ChatGPT.exe`, StartedAt: now.Add(-time.Hour), GUIKnown: true, IsGUI: true},
		}, nil
	}}
	m := New()
	if err := m.Init(newStubAgentsHost(false)); err != nil {
		t.Fatal(err)
	}
	m.clientReloadEvalFn = func(req registry.ClientReloadRequest) registry.ClientReloadPlan {
		return registry.EvaluateClientReloadWithEnv(req, probe)
	}
	for _, id := range []string{"vscode_claude", "codex"} {
		m.PromptClientReload(registry.EvaluateClientReloadWithEnv(registry.ClientReloadRequest{AgentID: id, Env: env, ChangedAt: now}, probe))
		m.closeClientReloadModal()
	}
	if m.pendingReloadPlan == nil || len(m.pendingReloadPlan.SourceRequests) != 2 {
		t.Fatal("alias source was pruned")
	}
	m.OpenClientReloadModal(*m.pendingReloadPlan)
	m.recheckClientReloadModalAsync()
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 2 {
		t.Fatal("still-running alias client disappeared during recheck")
	}
}

func TestClientReloadManualConfirmationSurvivesRecheckUntilNextChange(t *testing.T) {
	now := time.Now()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	req := registry.ClientReloadRequest{AgentID: "codex", Env: env, ChangedAt: now, ChangeKind: registry.ChangeKindConfig}
	plan := registry.ClientReloadPlan{AgentID: "codex", Env: env, ChangedAt: now, SourceRequests: []registry.ClientReloadRequest{req}, Clients: []registry.AffectedRunningClient{
		{ID: "ide", AgentID: "codex", Env: env, ChangedAt: now, Kind: registry.ClientKindIDEHost, Required: true, Stale: true, ActionMode: registry.ActionReloadIDEGuide},
		{ID: "desktop", AgentID: "codex", Env: env, ChangedAt: now, Kind: registry.ClientKindDesktopApp, Required: true, Stale: true, ActionMode: registry.ActionRestartApp},
	}}
	m := New()
	if err := m.Init(newStubAgentsHost(false)); err != nil {
		t.Fatal(err)
	}
	m.clientReloadEvalFn = func(registry.ClientReloadRequest) registry.ClientReloadPlan { return cloneClientReloadPlan(plan) }
	m.PromptClientReload(plan)
	m.acknowledgeClientReload(plan.Clients[0])
	m.closeClientReloadModal()
	m.OpenClientReloadModal(*m.pendingReloadPlan)
	m.recheckClientReloadModalAsync()
	if !m.clientReloadModal.Resolved[plan.Clients[0].Key()] || m.clientReloadModal.Fresh[plan.Clients[0].Key()] {
		t.Fatal("manual acknowledgement was lost or falsely reported as automatic verification")
	}
	if m.pendingReloadPlan == nil || m.pendingReloadPlan.RequiredBlockingCount() != 1 {
		t.Fatal("unhandled desktop was incorrectly resolved")
	}
	newPlan := cloneClientReloadPlan(plan)
	newPlan.ChangedAt = now.Add(time.Minute)
	newPlan.SourceRequests[0].ChangedAt = newPlan.ChangedAt
	for i := range newPlan.Clients {
		newPlan.Clients[i].ChangedAt = newPlan.ChangedAt
	}
	m.PromptClientReload(newPlan)
	if m.clientReloadModal.Resolved[plan.Clients[0].Key()] || m.pendingReloadPlan.RequiredBlockingCount() != 2 {
		t.Fatal("old confirmation hid a new config change")
	}
}

func TestClientReloadProbeErrorDoesNotResolveRunningClient(t *testing.T) {
	now := time.Now()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	req := registry.ClientReloadRequest{AgentID: "codex", Env: env, ChangedAt: now}
	cl := registry.AffectedRunningClient{ID: "desktop", AgentID: "codex", Env: env, ChangedAt: now, Kind: registry.ClientKindDesktopApp, Required: true, Stale: true}
	plan := registry.ClientReloadPlan{AgentID: "codex", Env: env, ChangedAt: now, SourceRequests: []registry.ClientReloadRequest{req}, Clients: []registry.AffectedRunningClient{cl}}
	issue := registry.ClientReloadProbeError{Request: req, Message: "inspection failed"}
	m := New()
	if err := m.Init(newStubAgentsHost(false)); err != nil {
		t.Fatal(err)
	}
	m.clientReloadEvalFn = func(registry.ClientReloadRequest) registry.ClientReloadPlan {
		return registry.ClientReloadPlan{ProbeErrors: []registry.ClientReloadProbeError{issue}}
	}
	m.PromptClientReload(plan)
	m.recheckClientReloadModalAsync()
	if m.clientReloadModal.Resolved[cl.Key()] || m.pendingReloadPlan == nil || m.allRequiredClientsResolvedInModal() {
		t.Fatal("failed inspection was treated as a verified exit")
	}
	m.acknowledgeReloadProbe(issue)
	if m.pendingReloadPlan != nil || !m.clientReloadModal.Plan.Clients[0].ManuallyConfirmed {
		t.Fatal("explicit confirmation did not resolve the unknown request")
	}
	m.recheckClientReloadModalAsync()
	if len(m.clientReloadModal.Plan.ProbeErrors) != 0 {
		t.Fatal("same inspection error revived after explicit confirmation")
	}
}
