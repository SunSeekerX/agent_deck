package registry

import (
	"errors"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

func TestClientReloadBundledInteractiveProcessesRemainProtected(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			prefix, command := "anthropic.claude-code-2", "claude --ide"
			if agent == "codex" {
				prefix, command = "openai.chatgpt-2", "codex app-server"
			}
			now := time.Now()
			probe := ClientReloadEnv{ListProcesses: reloadTestProcesses(func() []ProcessRecord {
				return []ProcessRecord{
					{PID: 10, Name: "code.exe"}, {PID: 11, ParentPID: 10, Name: "pwsh.exe"},
					{PID: 12, ParentPID: 11, Name: agent + ".exe", ExePath: `C:\Users\demo\.vscode\extensions\` + prefix + `\bin\` + agent + ".exe", StdoutPipe: true, CmdLine: command, GUIKnown: true, StartedAt: now.Add(-time.Hour)},
				}
			})}
			plan := EvaluateClientReloadWithEnv(ClientReloadRequest{AgentID: agent, Env: testWinEnv(), ChangeKind: ChangeKindAccount, ChangedAt: now}, probe)
			if len(plan.Clients) != 1 || plan.Clients[0].Kind != ClientKindCLISession || plan.ShouldPromptModal() {
				t.Fatalf("interactive process must not become a kill target: %+v", plan.Clients)
			}
			if result := ExecuteClientReloadAction(plan.Clients[0], ActionKillOnly, testWinEnv()); result.Success {
				t.Fatal("executor accepted an interactive CLI kill")
			}
		})
	}
}

func TestClientReloadDirectoryDoesNotProveWorkerRole(t *testing.T) {
	for _, test := range []struct{ agent, command string }{
		{"claude", `claude --ide`},
		{"claude", `claude "explain --output-format stream-json"`},
		{"codex", `codex`},
		{"codex", `codex "explain app-server"`},
	} {
		prefix := "anthropic.claude-code-2"
		if test.agent == "codex" {
			prefix = "openai.chatgpt-2"
		}
		process := ProcessRecord{PID: 12, ParentPID: 10, Name: test.agent + ".exe",
			ExePath: `C:\Users\demo\.vscode\extensions\` + prefix + `\bin\` + test.agent + ".exe", StdoutPipe: true, CmdLine: test.command}
		parents := map[int]ProcessRecord{10: {PID: 10, Name: "code.exe"}, 12: process}
		var worker bool
		if test.agent == "claude" {
			_, worker = matchClaudeExtensionWorker(process, parents)
		} else {
			_, worker = matchCodexExtensionWorker(process, parents)
		}
		if worker {
			t.Fatalf("direct terminal launch was classified as a worker: %s", test.command)
		}
	}
	args := []string{"codex", "-c", "features.code_mode_host=true", "app-server", "--analytics-default-enabled"}
	if codexReloadSubcommand(args) != "app-server" {
		t.Fatal("official extension app-server arguments not recognized")
	}
	if codexReloadSubcommand([]string{"codex", "app-server", "daemon", "restart"}) != "" {
		t.Fatal("daemon control command must not be a plugin worker")
	}
	if reloadHasOptionValue([]string{"claude", "--", "--output-format", "stream-json"}, "--output-format", "stream-json") {
		t.Fatal("literal prompt arguments were treated as SDK flags")
	}
}

func TestClientReloadPackagedCodexCLIIsNotADesktopChild(t *testing.T) {
	now := time.Now()
	cli := ProcessRecord{PID: 20, ParentPID: 10, Name: "codex.exe", ExePath: `C:\Program Files\WindowsApps\OpenAI.Codex_1_x64__publisher\app\resources\codex.exe`,
		PackageFamilyName: "OpenAI.Codex_publisher", CmdLine: "codex --resume", GUIKnown: true, StartedAt: now.Add(-time.Hour)}
	probe := ClientReloadEnv{ListProcesses: reloadTestProcesses(func() []ProcessRecord {
		return []ProcessRecord{
			{PID: 10, Name: "pwsh.exe"}, cli,
		}
	})}
	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{AgentID: "codex", Env: testWinEnv(), ChangedAt: now}, probe)
	if len(plan.Clients) != 1 || plan.Clients[0].Kind != ClientKindCLISession || plan.ShouldPromptModal() {
		t.Fatalf("standalone packaged CLI was selected for a desktop restart: %+v", plan.Clients)
	}
}

func TestClientReloadRejectsReusedIDEParentPID(t *testing.T) {
	now := time.Now()
	worker := ProcessRecord{PID: 20, ParentPID: 10, Name: "claude.exe", CmdLine: "claude --output-format stream-json", StdoutPipe: true, StartedAt: now.Add(-time.Hour)}
	parents := map[int]ProcessRecord{10: {PID: 10, Name: "code.exe", StartedAt: now}, 20: worker}
	if _, matched := matchClaudeExtensionWorker(worker, parents); matched {
		t.Fatal("a later-created process cannot be the original IDE parent")
	}
}

func TestClientReloadProcessIdentityIncludesEnvironment(t *testing.T) {
	now := time.Now()
	ubuntu := testWSLEnv()
	debian := ubuntu
	debian.ID, debian.Distro, debian.HomeDir = "wsl:Debian:demo", "Debian", `\\wsl.localhost\Debian\home\demo`
	probe := ClientReloadEnv{ReadCodexDaemon: func(req ClientReloadRequest, _ []ProcessRecord) (*DaemonPIDRecord, error) {
		return &DaemonPIDRecord{PID: 100, StartedAt: now.Add(-time.Hour), Alive: true, IsWSL: req.Env.Kind == envscan.KindWSL}, nil
	}}
	var plans []ClientReloadPlan
	for _, env := range []envscan.Environment{testWinEnv(), ubuntu, debian} {
		plans = append(plans, EvaluateClientReloadWithEnv(ClientReloadRequest{AgentID: "codex", Env: env, ChangedAt: now}, probe))
	}
	merged := MergeClientReloadPlans("Codex", debian, ChangeKindConfig, now, plans...)
	if len(merged.Clients) != 3 || len(merged.SourceRequests) != 3 {
		t.Fatalf("different process namespaces collapsed: clients=%d requests=%d", len(merged.Clients), len(merged.SourceRequests))
	}
	keys := map[string]bool{}
	for _, client := range merged.Clients {
		if keys[client.Key()] {
			t.Fatal("duplicate client key across environments")
		}
		keys[client.Key()] = true
		if len(client.PIDs) != 1 {
			t.Fatal("PIDs crossed environment boundaries")
		}
	}
	rechecked := EvaluateClientReloadWithEnv(merged.Request(), probe)
	if len(rechecked.Clients) != 3 {
		t.Fatal("recheck lost an environment")
	}
}

func TestClientReloadNewerDaemonSnapshotReplacesOldIdentity(t *testing.T) {
	now := time.Now()
	env := testWSLEnv()
	request := ClientReloadRequest{AgentID: "codex", Env: env, ChangedAt: now}
	makePlan := func(pid int, observed time.Time) ClientReloadPlan {
		return EvaluateClientReloadWithEnv(request, ClientReloadEnv{
			Now: func() time.Time { return observed },
			ReadCodexDaemon: func(ClientReloadRequest, []ProcessRecord) (*DaemonPIDRecord, error) {
				return &DaemonPIDRecord{PID: pid, Alive: true, IsWSL: true, StartedAt: now.Add(-time.Hour), BootID: "boot", StartTicks: uint64(pid)}, nil
			},
		})
	}
	old, current := makePlan(100, now), makePlan(200, now.Add(time.Minute))
	for _, plans := range [][]ClientReloadPlan{{old, current}, {current, old}} {
		merged := MergeClientReloadPlans("Codex", env, ChangeKindConfig, now, plans...)
		if len(merged.Clients) != 1 || len(merged.Clients[0].PIDs) != 1 || merged.Clients[0].PIDs[0] != 200 || merged.Clients[0].DaemonStartTicks != 200 {
			t.Fatalf("obsolete daemon identity survived snapshot merge: %+v", merged.Clients)
		}
	}
}

func TestClientReloadIDERequiresEveryWindowToReload(t *testing.T) {
	now := time.Now()
	main := ProcessRecord{PID: 10, Name: "code.exe", StartedAt: now.Add(-time.Hour)}
	oldWindow := ProcessRecord{PID: 11, ParentPID: 10, Name: "code.exe", StdoutPipe: true, CmdLine: "Code.exe --type=renderer", StartedAt: now.Add(-time.Hour)}
	for _, kind := range []string{"utility", "renderer"} {
		newChild := ProcessRecord{PID: 12, ParentPID: 10, Name: "code.exe", StdoutPipe: true, CmdLine: "Code.exe --type=" + kind, StartedAt: now.Add(time.Second)}
		if !isIDEWindowReloadStale([]ProcessRecord{main, oldWindow, newChild}, now) {
			t.Fatalf("a new %s incorrectly resolved the still-running old window", kind)
		}
	}
	newWindow := oldWindow
	newWindow.StartedAt = now.Add(time.Second)
	if isIDEWindowReloadStale([]ProcessRecord{main, newWindow}, now) {
		t.Fatal("verified replacement window remained stale")
	}
	opaqueHost := ProcessRecord{PID: 13, ParentPID: 10, Name: "code.exe", StdoutPipe: true, CmdLine: "Code.exe --type=utility --utility-sub-type=node.mojom.NodeService", StartedAt: now.Add(-time.Hour)}
	if !isIDEWindowReloadStale([]ProcessRecord{main, newWindow, opaqueHost}, now) {
		t.Fatal("an unverified old Node utility may still own the extension host")
	}
	newWindow.CmdLine = ""
	newWindow.StartedAt = now.Add(-time.Minute)
	if !isIDEWindowReloadStale([]ProcessRecord{main, newWindow}, now) {
		t.Fatal("uninspectable old child must remain unresolved")
	}
}

func TestClientReloadWSLExtensionsKeepReloadGuidance(t *testing.T) {
	now := time.Now()
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			prefix, command := "openai.chatgpt-2", "codex app-server"
			if agent == "claude" {
				prefix, command = "anthropic.claude-code-2", "claude --output-format stream-json"
			}
			probe := ClientReloadEnv{ListProcesses: func(env envscan.Environment) ([]ProcessRecord, error) {
				return []ProcessRecord{
					{PID: 10, Name: "node", StdoutPipe: true, CmdLine: "/home/demo/.vscode-server/node --type=extensionHost", IsWSL: true, StartedAt: now.Add(-time.Hour)},
					{PID: 11, ParentPID: 10, Name: agent, ExePath: "/home/demo/.vscode-server/extensions/" + prefix + "/bin/" + agent, StdoutPipe: true, CmdLine: command, IsWSL: true, StartedAt: now.Add(-time.Hour)},
					{PID: 20, Name: "codex.exe", ExePath: `C:\Users\demo\.vscode\extensions\openai.chatgpt-2\codex.exe`, StartedAt: now.Add(-time.Hour)},
				}, nil
			}}
			plan := EvaluateClientReloadWithEnv(ClientReloadRequest{AgentID: agent, Env: testWSLEnv(), ChangeKind: ChangeKindAccount, ChangedAt: now}, probe)
			if !plan.ShouldPromptModal() || len(plan.Clients) != 1 {
				t.Fatalf("missing target WSL worker: %+v", plan.Clients)
			}
			cl := plan.Clients[0]
			if cl.ActionMode != ActionReloadIDEGuide || cl.CanKillOnly || cl.CanRestartApp || cl.PIDs[0] != 11 || cl.Env.Distro != testWSLEnv().Distro {
				t.Fatalf("WSL guidance targeted the wrong process or action: %+v", cl)
			}
		})
	}
}

func TestClientReloadWSLTitleChangesDoNotHideSDKWorkers(t *testing.T) {
	now := time.Now()
	processes := []ProcessRecord{
		{PID: 10, Name: "node", ExePath: "/home/demo/.vscode-server/bin/version/node", CmdLine: "extension-host", Args: []string{"extension-host"}, IsWSL: true, StdoutPipe: true, StartedAt: now.Add(-time.Hour)},
		{PID: 11, ParentPID: 10, Name: "claude", ExePath: "/home/demo/.vscode-server/extensions/anthropic.claude-code-2/claude", CmdLine: "claude", Args: []string{"claude"}, IsWSL: true, StdoutPipe: true, ExtensionOrigin: "claude-vscode", StartedAt: now.Add(-time.Minute)},
	}
	probe := ClientReloadEnv{ListProcesses: func(envscan.Environment) ([]ProcessRecord, error) { return processes, nil }}
	req := ClientReloadRequest{AgentID: "claude", Env: testWSLEnv(), ChangeKind: ChangeKindAccount, ChangedAt: now}
	plan := EvaluateClientReloadWithEnv(req, probe)
	if len(plan.Clients) != 1 || plan.Clients[0].ActionMode != ActionReloadIDEGuide || !plan.ShouldPromptModal() {
		t.Fatalf("official SDK origin lost after process title change: %+v", plan.Clients)
	}
	processes[1].StdoutPipe = false
	plan = EvaluateClientReloadWithEnv(req, probe)
	if plan.ShouldPromptModal() {
		t.Fatal("terminal output must remain a CLI session even with an inherited extension marker")
	}
}

func TestClientReloadProbeFailureRemainsUnknown(t *testing.T) {
	request := ClientReloadRequest{AgentID: "codex", Env: testWSLEnv(), ChangedAt: time.Now()}
	plan := EvaluateClientReloadWithEnv(request, ClientReloadEnv{ListProcesses: func(envscan.Environment) ([]ProcessRecord, error) {
		return nil, errors.New("inspection timed out")
	}})
	if !plan.HasActionableClients() || !plan.ShouldPromptModal() || len(plan.ProbeErrors) != 1 {
		t.Fatal("inspection failure was confused with a verified empty snapshot")
	}
	plan.ConfirmedRequests = []ClientReloadRequest{request}
	plan.ApplyConfirmations()
	if len(plan.ProbeErrors) != 0 {
		t.Fatal("explicit confirmation did not handle the old request")
	}
	request.ChangedAt = request.ChangedAt.Add(time.Minute)
	plan.ProbeErrors = []ClientReloadProbeError{{Request: request, Message: "inspection timed out"}}
	plan.ApplyConfirmations()
	if len(plan.ProbeErrors) != 1 {
		t.Fatal("old confirmation hid a newer configuration change")
	}
}

func TestClientReloadUnreadableWorkerTransportIsNotAnExit(t *testing.T) {
	now := time.Now()
	plan := EvaluateClientReloadWithEnv(ClientReloadRequest{AgentID: "claude", Env: testWinEnv(), ChangeKind: ChangeKindAccount, ChangedAt: now}, ClientReloadEnv{
		ListProcesses: reloadTestProcesses(func() []ProcessRecord {
			return []ProcessRecord{
				{PID: 10, Name: "code.exe"},
				{PID: 11, ParentPID: 10, Name: "claude.exe", ExePath: `C:\Users\demo\.vscode\extensions\anthropic.claude-code-2\claude.exe`, CmdLine: "claude --output-format stream-json", InspectionUnknown: true, StartedAt: now.Add(-time.Hour), GUIKnown: true},
			}
		}),
	})
	if len(plan.ProbeErrors) != 1 || !plan.ShouldPromptModal() {
		t.Fatal("unreadable worker transport was treated as an absent plugin")
	}
	for _, client := range plan.Clients {
		if client.ActionMode == ActionKillWorker {
			t.Fatal("unverified transport can be terminated")
		}
	}
}
