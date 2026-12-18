//go:build windows

package registry

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

func readCodexDaemonWindows(env envscan.Environment, processes []ProcessRecord) (*DaemonPIDRecord, error) {
	return readCodexDaemonWindowsCtx(context.Background(), env, resolveCodexHomeDir(env), processes)
}

func TestClientReloadUnknownIdentityNeverReportsExited(t *testing.T) {
	cmd := startReloadTestProcess(t)
	client := AffectedRunningClient{DisplayName: "owned helper", PIDs: []int{cmd.Process.Pid}, LaunchPath: "must-not-launch.exe"}
	for _, result := range []ClientReloadActionResult{killVerifiedPIDsWindows(client, false), restartVerifiedClientAppWindows(client)} {
		if result.Success || result.NotRunning || !strings.Contains(result.Error, "identity") {
			t.Fatalf("unknown identity misreported: %+v", result)
		}
	}
	if _, alive := queryWinProcessFiletimeAndAlive(cmd.Process.Pid); !alive {
		t.Fatal("unverified helper was terminated")
	}
}

func TestClientReloadCodexTargetSelection(t *testing.T) {
	original := lookupWSLCodexEnv
	t.Cleanup(func() { lookupWSLCodexEnv = original })
	calls := 0
	lookupWSLCodexEnv = func(context.Context, envscan.Environment) map[string]string {
		calls++
		return map[string]string{"CODEX_HOME": "/home/demo/work"}
	}
	env := testWSLEnv()
	req := ClientReloadRequest{AgentID: "codex", Env: env, WrittenPaths: []string{env.JoinHome(".codex", "config.toml"), "/home/demo/.codex/auth.json"}}
	home, err := codexReloadHome(t.Context(), req)
	if err != nil || home != env.JoinHome(".codex") || calls != 0 {
		t.Fatalf("written path not preferred: %q %v", home, err)
	}
	for _, other := range []string{"/home/demo/work/config.toml", `\\wsl.localhost\Other\home\demo\.codex\auth.json`} {
		mixed := req
		mixed.WrittenPaths = append(req.WrittenPaths, other)
		if _, err := codexReloadHome(t.Context(), mixed); err == nil {
			t.Fatal("conflicting home accepted")
		}
	}
	req.WrittenPaths = nil
	home, err = codexReloadHome(t.Context(), req)
	if err != nil || home != env.JoinHome("work") || calls != 1 {
		t.Fatalf("login home missed: %q %v", home, err)
	}
	plan := func(home string) ClientReloadPlan {
		return EvaluateClientReloadWithEnv(req, ClientReloadEnv{ReadCodexDaemon: func(ClientReloadRequest, []ProcessRecord) (*DaemonPIDRecord, error) {
			return &DaemonPIDRecord{IsWSL: true, Alive: true, PID: 100, HomeDir: home}, nil
		}})
	}
	merged := MergeClientReloadPlans("codex", env, ChangeKindAccount, time.Now(), plan(home), plan(env.JoinHome(".codex")))
	if len(merged.ProbeErrors) != 1 || len(merged.Clients) != 0 {
		t.Fatal("merged conflicts must not offer restart")
	}
	if _, err := codexReloadHome(t.Context(), merged.SourceRequests[0]); err == nil {
		t.Fatal("recheck lost conflict")
	}
}

func TestClientReloadCodexFreshEnvironmentRequired(t *testing.T) {
	orig := lookupWSLCodexEnv
	t.Cleanup(func() { lookupWSLCodexEnv = orig })
	calls := 0
	lookupWSLCodexEnv = func(ctx context.Context, _ envscan.Environment) map[string]string {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("login probe outside total budget")
		}
		calls++
		return nil
	}
	client := AffectedRunningClient{IsWSLDaemon: true, PIDs: []int{100}, DaemonBootID: "boot", DaemonStartTicks: 10, DaemonHomeDir: t.TempDir()}
	for range 2 {
		if r := restartCodexDaemonWindows(client, testWSLEnv()); r.Success || !strings.Contains(r.Error, "login environment") {
			t.Fatal("failed login must halt restart", r)
		}
	}
	if calls != 2 {
		t.Fatal("restart must resample login environment")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readFileWithContext(ctx, "unused"); err != context.Canceled {
		t.Fatal("cancelled read was not stopped")
	}
}

func TestClientReloadCodexOnlySelectedCredentials(t *testing.T) {
	config := []byte(`profile="office"
[profiles.office]
model_provider="work"
[model_providers.work]
env_key="WORK_TOKEN"
env_http_headers={ X-Client="WORK_HEADER" }
[model_providers.personal]
env_key="PRIVATE_TOKEN"`)
	login := map[string]string{"WORK_TOKEN": "test", "WORK_HEADER": "fixture", "PRIVATE_TOKEN": "no", "AWS_SECRET_ACCESS_KEY": "no", "LD_PRELOAD": "no", "HTTPS_PROXY": "testproxy"}
	got, err := codexDaemonEnv(config, login)
	if err != nil || len(got) != 3 || got["WORK_TOKEN"] != "test" || got["WORK_HEADER"] != "fixture" || got["HTTPS_PROXY"] != "testproxy" {
		t.Fatal("provider credentials not isolated", err)
	}
	delete(login, "WORK_TOKEN")
	if _, err := codexDaemonEnv(config, login); err == nil {
		t.Fatal("missing env_key accepted")
	}
	if _, err := codexDaemonEnv([]byte("broken = ["), login); err == nil {
		t.Fatal("broken config accepted")
	}
}

func TestClientReloadReplacementRejectsCoexistingDaemon(t *testing.T) {
	orig := runWSLReloadProbe
	t.Cleanup(func() { runWSLReloadProbe = orig })
	old := reloadTestWSLFrame("codex app-server --managed-daemon", "")
	newFrame := strings.Replace(old, "P\x00100\x00", "P\x00202\x00", 1)
	newFrame = strings.ReplaceAll(newFrame, reloadTestLinuxStat(100, 10, 1234, "S"), reloadTestLinuxStat(202, 10, 5678, "S"))
	runWSLReloadProbe = func(context.Context, time.Duration, string, string, ...string) (string, error) {
		return strings.TrimSuffix(old, "AGENT_DECK_RELOAD_END\x00") + newFrame[strings.Index(newFrame, "P\x00202\x00"):], nil
	}
	dir := t.TempDir()
	pid := filepath.Join(dir, "daemon.pid")
	if err := os.WriteFile(pid, []byte(`{"pid":202,"processIdentity":{"bootId":"boot-example","startTicks":5678}}`), 0600); err != nil {
		t.Fatal(err)
	}
	ok, stillOld, err := checkCodexDaemonReplacementOnce(t.Context(), testWSLEnv(), pid, DaemonPIDRecord{PID: 100, BootID: "boot-example", StartTicks: 1234}, nil)
	if err != nil || ok || !stillOld {
		t.Fatalf("coexistence accepted: %v %v %v", ok, stillOld, err)
	}
}

func TestClientReloadPowerShellManualIsolation(t *testing.T) {
	env := testWinEnv()
	target := `D:\O’Neil's & $home\codex`
	manual := formatCodexDaemonManualCommand(env, target, false)
	script := `$ErrorActionPreference='Stop'
$env:CODEX_HOME='previous'
function codex { if ($env:CODEX_HOME -cne $env:EXPECTED_TEST_HOME) { throw 'wrong home' }; if ($args -join ' ' -ne 'app-server daemon restart') { throw 'wrong args' } }
` + manual + `
if ($env:CODEX_HOME -cne 'previous') {throw 'leaked home'}
function codex {throw 'fixture'}
try { ` + manual + ` } catch {if ($_.Exception.Message -ne 'fixture') {throw}}
if ($env:CODEX_HOME -cne 'previous') {throw 'leaked home on failure'}
Write-Output 'restored'`
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "EXPECTED_TEST_HOME="+target)
	if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "restored" {
		t.Fatalf("manual command: %v %s", err, out)
	}
}

func TestClientReloadWorkerRequiresVerifiedPipeTransport(t *testing.T) {
	consoleLike := startReloadTestProcess(t)
	if _, pipe, _ := queryWinProcessCmdLine(consoleLike.Process.Pid); pipe {
		t.Fatal("NUL/console output must not be treated as an SDK pipe")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "-test.run=^TestClientReloadProcessHelper$")
	child.Env = append(os.Environ(), "AGENT_DECK_RELOAD_HELPER=1")
	child.Stdout = &bytes.Buffer{}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	if _, pipe, _ := queryWinProcessCmdLine(child.Process.Pid); !pipe {
		t.Fatal("real SDK-style stdout pipe not recognized")
	}
	process := ProcessRecord{PID: 12, ParentPID: 10, Name: "claude.exe", CmdLine: "claude --output-format stream-json", StdoutPipe: false}
	parents := map[int]ProcessRecord{10: {PID: 10, Name: "code.exe"}, 12: process}
	if _, worker := matchClaudeExtensionWorker(process, parents); worker {
		t.Fatal("stream output flags alone cannot prove a noninteractive worker")
	}
}

func TestClientReloadTerminationUsesTheVerifiedHandle(t *testing.T) {
	selected, other := startReloadTestProcess(t), startReloadTestProcess(t)
	ft, _ := queryWinProcessFiletimeAndAlive(selected.Process.Pid)
	client := AffectedRunningClient{DisplayName: "selected helper", PIDs: []int{selected.Process.Pid}, PIDFiletimes: map[int]uint64{selected.Process.Pid: ft}}
	processes, err := openVerifiedReloadProcesses(client, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReloadProcesses(processes)
	if len(processes) != 1 {
		t.Fatal("selected process handle missing")
	}
	// 后续 PID 数据改变不影响已核验的内核对象；实际终止只能使用持有的句柄。
	client.PIDs = []int{other.Process.Pid}
	if err := stopReloadProcesses(client, processes, 0); err != nil {
		t.Fatal(err)
	}
	if exited, err := reloadProcessExited(processes[0]); err != nil || !exited {
		t.Fatal("verified process did not exit")
	}
	if _, alive := queryWinProcessFiletimeAndAlive(other.Process.Pid); !alive {
		t.Fatal("unrelated helper was terminated")
	}
}

func TestClientReloadWSLProbeTargetsExactUserAndDistribution(t *testing.T) {
	previous := runWSLReloadProbe
	t.Cleanup(func() { runWSLReloadProbe = previous })
	called := false
	runWSLReloadProbe = func(_ context.Context, timeout time.Duration, input, name string, args ...string) (string, error) {
		called = true
		joined := strings.Join(args, " ")
		if !filepath.IsAbs(name) || !strings.EqualFold(filepath.Base(name), "wsl.exe") || !strings.Contains(joined, "-d Ubuntu-24.04 -u demo") || timeout > 8*time.Second || !strings.Contains(input, "timeout -k 1 5") {
			t.Fatalf("incorrect bounded WSL invocation: %s %v", name, args)
		}
		return reloadTestWSLFrame("codex app-server --managed-daemon", ""), nil
	}
	processes, err := listWSLReloadProcesses(testWSLEnv())
	if err != nil || !called || len(processes) != 1 {
		t.Fatalf("probe failed: %v", err)
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".codex", "app-server-daemon")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "daemon.pid"), []byte(`{"pid":100,"processStartTime":"","processIdentity":{"bootId":"boot-example","startTicks":1234}}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := testWSLEnv()
	env.ID = "wsl:Ubuntu-24.04:demo"
	env.HomeDir = home
	record, err := readCodexDaemonWindows(env, processes)
	if err != nil || record == nil || record.BootID != "boot-example" || record.StartTicks != 1234 {
		t.Fatalf("official identity not retained: %+v %v", record, err)
	}
	// 原实例已被替换时不能重启新的同 PID 实例，且不能调用真实 Codex。
	origEnv := lookupWSLCodexEnv
	t.Cleanup(func() { lookupWSLCodexEnv = origEnv })
	lookupWSLCodexEnv = func(context.Context, envscan.Environment) map[string]string { return map[string]string{} }
	client := AffectedRunningClient{DaemonHomeDir: dir, PIDs: []int{100}, IsWSLDaemon: true, DaemonBootID: "old-boot", DaemonStartTicks: 1234}
	env.ID = "wsl:Ubuntu-24.04:demo"
	result := restartCodexDaemonWindows(client, env)
	if !result.NotRunning || !result.Success {
		t.Fatalf("replaced daemon should not be restarted: %+v", result)
	}
}

// 仅显式选择发行版时跑隔离脚本。所有文件来自 t.TempDir，绝不搜索真实 CLI。
func TestClientReloadWSLRestartSandbox(t *testing.T) {
	distro := os.Getenv("AGENT_DECK_TEST_WSL_DISTRO")
	if distro == "" {
		t.Skip("explicit WSL integration fixture not selected")
	}
	root := t.TempDir()
	unixRoot := fixtureWSLPath(t, root)
	for _, dir := range []string{"app-server-daemon", "broken", "node = v24", "other"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for file, body := range map[string]string{
		"app-server-daemon/daemon.pid": "fixture",
		"broken/codex":                 "#!/bin/sh\nexit 1\n",
		"node = v24/codex": `#!/bin/sh
case "$*" in
  "app-server daemon --help") echo restart; exit 0 ;;
  "app-server daemon restart") printf 'restart once\n'; exit 19 ;;
esac
exit 1
`,
		"other/codex": "#!/bin/sh\necho unexpected\nexit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	prefix := "exec 7<" + shSingleQuote(unixRoot) + "\n" + `target_pid=$$
boot=$(/bin/cat /proc/sys/kernel/random/boot_id)
ticks=$(/usr/bin/awk '{print $22}' /proc/$$/stat)
`
	opts := wslCodexDaemonRestartOptions{Home: unixRoot, CodexHome: unixRoot, EnvVars: map[string]string{"PATH": "/proc/self/fd/7/broken:/proc/self/fd/7/node = v24:/proc/self/fd/7/other"}, Expected: DaemonPIDRecord{PID: 1, BootID: "fixture", StartTicks: 1, pidRecord: "fixture"}}
	run := func(script string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		return runWSLCodexDaemonRestartNoJob(ctx, script, "-d", distro, "--cd", "/", "-e", "/usr/bin/env", "-i", "PATH=/usr/bin:/bin", "/usr/bin/timeout", "-k", "1", "8", "/bin/sh", "-s")
	}
	script, _, ok := strings.Cut(buildWSLCodexDaemonRestartScript(opts), "for d in ")
	if !ok {
		t.Fatal("sandbox boundary missing")
	}
	script = strings.Replace(script, "check_target() (", prefix+"check_target() (", 1) + "exit 78\n"
	if out, err := run(script); err == nil || out != "restart once" {
		t.Fatalf("broken CLI fallback or retry failed: %q %v", out, err)
	}
	if out, err := run(strings.Replace(script, "pid_record='fixture'", "pid_record='different'", 1)); err == nil || !strings.Contains(out, "identity changed") {
		t.Fatalf("identity mismatch: %q %v", out, err)
	}
	opts.EnvVars["PROVIDER_TOKEN"] = "fake='test$"
	secretScript, _, ok := strings.Cut(buildWSLCodexDaemonRestartScript(opts), `exec "/proc/`)
	if !ok || strings.Contains(secretScript, "try_candidate") {
		t.Fatal("credential sandbox boundary missing")
	}
	secretScript = strings.Replace(secretScript, "check_target() (", prefix+"check_target() (", 1) + `printf '%s' "$PROVIDER_TOKEN"` + "\n"
	if out, err := run(secretScript); err != nil || out != opts.EnvVars["PROVIDER_TOKEN"] {
		t.Fatalf("credential isolation failed: %v", err)
	}
}

func TestClientReloadWSLNativeProbe(t *testing.T) {
	distro := os.Getenv("AGENT_DECK_TEST_WSL_DISTRO")
	user := os.Getenv("AGENT_DECK_TEST_WSL_USER")
	if distro == "" || user == "" {
		t.Skip("explicit WSL integration fixture not selected")
	}
	home := `\\wsl.localhost\` + distro + `\home\` + user
	if user == "root" {
		home = `\\wsl.localhost\` + distro + `\root`
	}
	processes, err := listWSLReloadProcesses(envscan.Environment{ID: "wsl:" + distro + ":" + user, Kind: envscan.KindWSL, Distro: distro, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	for _, process := range processes {
		if !process.IsWSL || process.BootID == "" || process.StartTicks == 0 {
			t.Fatal("native snapshot lacks a kernel identity")
		}
	}
	t.Logf("validated %d target-user process identities", len(processes))
}

func TestClientReloadWSLDaemonRestartUsesPOSIXScriptWithFallbacksAndTransition(t *testing.T) {
	origProbe := runWSLReloadProbe
	origRestart := runWSLCodexDaemonRestart
	origEnv := lookupWSLCodexEnv
	origVerifyWin := codexDaemonVerifyWindow
	origVerifyInt := codexDaemonVerifyInterval
	t.Cleanup(func() {
		runWSLReloadProbe = origProbe
		runWSLCodexDaemonRestart = origRestart
		lookupWSLCodexEnv = origEnv
		codexDaemonVerifyWindow = origVerifyWin
		codexDaemonVerifyInterval = origVerifyInt
	})
	codexDaemonVerifyWindow = 400 * time.Millisecond
	codexDaemonVerifyInterval = 20 * time.Millisecond

	home := t.TempDir()
	daemonDir := filepath.Join(home, ".codex", "app-server-daemon")
	if err := os.MkdirAll(daemonDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(daemonDir, "daemon.pid")
	if err := os.WriteFile(pidFile, []byte(`{"pid":100,"processStartTime":"","processIdentity":{"bootId":"boot-example","startTicks":1234}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	const daemonExe = "/home/demo/.codex/packages/app-server-daemon/releases/0.174.0-x86_64-unknown-linux-musl/bin/codex"
	var events []string
	restarted := false
	runWSLReloadProbe = func(_ context.Context, _ time.Duration, _ string, _ string, _ ...string) (string, error) {
		events = append(events, "probe")
		frame := reloadTestWSLFrame("codex app-server --managed-daemon", "")
		frame = strings.Replace(frame, "/usr/bin/codex", daemonExe, 1)
		if restarted {
			frame = strings.Replace(frame, "P\x00100\x00", "P\x00202\x00", 1)
			frame = strings.ReplaceAll(frame, reloadTestLinuxStat(100, 10, 1234, "S"), reloadTestLinuxStat(202, 10, 5678, "S"))
		}
		return frame, nil
	}
	lookupWSLCodexEnv = func(context.Context, envscan.Environment) map[string]string {
		events = append(events, "env")
		return map[string]string{
			"PATH":          "/usr/bin:/home/demo/.nvm/versions/node/v24.22.1/bin",
			"NEXUS_OAI_KEY": "sk-test-'value'$1",
			"HTTPS_PROXY":   "http://127.0.0.1:7890",
			"SHLVL":         "3",
			"BASH_VERSION":  "5.1",
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model_provider='demo'\n[model_providers.demo]\nenv_key='NEXUS_OAI_KEY'\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var gotArgs []string
	var gotScript string
	runWSLCodexDaemonRestart = func(ctx context.Context, script string, args ...string) (string, error) {
		events = append(events, "restart")
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			t.Fatalf("expected bounded context deadline on WSL restart executor")
		}
		gotArgs = append([]string(nil), args...)
		gotScript = script
		restarted = true
		if err := os.WriteFile(pidFile, []byte(`{"pid":202,"processStartTime":"","processIdentity":{"bootId":"boot-example","startTicks":5678}}`), 0o600); err != nil {
			t.Fatalf("failed updating pid file: %v", err)
		}
		return `{"status":"restarted","pid":202}`, nil
	}

	env := testWSLEnv()
	env.ID = "wsl:Ubuntu-24.04:demo"
	env.HomeDir = home
	client := AffectedRunningClient{
		ID:               "codex_managed_daemon",
		DisplayName:      "Codex Managed Daemon",
		PIDs:             []int{100},
		DaemonHomeDir:    filepath.Dir(daemonDir),
		IsWSLDaemon:      true,
		DaemonBootID:     "boot-example",
		DaemonStartTicks: 1234,
	}

	res := restartCodexDaemonWindows(client, env)
	if !res.Success || res.Error != "" {
		t.Fatalf("expected verified WSL daemon restart success, got %+v", res)
	}
	// 验证执行顺序：先采样环境与 CLI，再做身份核验，再重启，最后二次核验新进程存活
	wantOrder := "env,probe,restart,probe"
	if got := strings.Join(events, ","); got != wantOrder {
		t.Fatalf("execution order = %q, want %q", got, wantOrder)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.HasPrefix(joined, "-d Ubuntu-24.04 -u demo --cd / -e /usr/bin/env -i PATH=/usr/bin:/bin /usr/bin/timeout -k 1 ") || !strings.HasSuffix(joined, " /bin/sh -s") {
		t.Fatalf("unexpected wsl.exe args: %q", joined)
	}
	for _, want := range []string{
		`export HTTPS_PROXY='http://127.0.0.1:7890'`,
		`export NEXUS_OAI_KEY='sk-test-'\''value'\''$1'`,
		"target_pid=100", "boot='boot-example'", "ticks=1234", "exec \"/proc/100/exe\" app-server daemon restart",
	} {
		if !strings.Contains(gotScript, want) {
			t.Fatalf("restart script missing %q:\n%s", want, gotScript)
		}
	}
	for _, forbid := range []string{"try_candidate", "--help", "setsid -w", "bash -lc", "export SHLVL=", "export BASH_VERSION=", "awk -F=", "$(ls "} {
		if strings.Contains(gotScript, forbid) || strings.Contains(joined, forbid) {
			t.Fatalf("restart invocation must not contain %q", forbid)
		}
	}
}

func TestClientReloadWSLDaemonRestartRejectsUnverifiedFailurePaths(t *testing.T) {
	origProbe := runWSLReloadProbe
	origRestart := runWSLCodexDaemonRestart
	origEnv := lookupWSLCodexEnv
	origVerifyWin := codexDaemonVerifyWindow
	origVerifyInt := codexDaemonVerifyInterval
	t.Cleanup(func() {
		runWSLReloadProbe = origProbe
		runWSLCodexDaemonRestart = origRestart
		lookupWSLCodexEnv = origEnv
		codexDaemonVerifyWindow = origVerifyWin
		codexDaemonVerifyInterval = origVerifyInt
	})
	codexDaemonVerifyWindow = 120 * time.Millisecond
	codexDaemonVerifyInterval = 20 * time.Millisecond
	lookupWSLCodexEnv = func(context.Context, envscan.Environment) map[string]string { return map[string]string{} }

	makeCase := func(t *testing.T) (envscan.Environment, AffectedRunningClient, string) {
		t.Helper()
		home := t.TempDir()
		dir := filepath.Join(home, ".codex", "app-server-daemon")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		pidFile := filepath.Join(dir, "daemon.pid")
		if err := os.WriteFile(pidFile, []byte(`{"pid":100,"processStartTime":"","processIdentity":{"bootId":"boot-example","startTicks":1234}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		env := testWSLEnv()
		env.ID = "wsl:Ubuntu-24.04:demo"
		env.HomeDir = home
		client := AffectedRunningClient{
			ID: "codex_managed_daemon", DisplayName: "Codex Managed Daemon",
			DaemonHomeDir: filepath.Dir(dir), PIDs: []int{100}, IsWSLDaemon: true, DaemonBootID: "boot-example", DaemonStartTicks: 1234,
		}
		return env, client, pidFile
	}

	t.Run("old_pid_unchanged_never_reports_success", func(t *testing.T) {
		env, client, _ := makeCase(t)
		runWSLReloadProbe = func(_ context.Context, _ time.Duration, _ string, _ string, _ ...string) (string, error) {
			return reloadTestWSLFrame("codex app-server --managed-daemon", ""), nil
		}
		runWSLCodexDaemonRestart = func(_ context.Context, _ string, _ ...string) (string, error) {
			return "", nil
		}
		res := restartCodexDaemonWindows(client, env)
		if res.Success || !strings.Contains(res.Error, "did not replace PID 100") {
			t.Fatalf("unchanged old PID must fail verification, got %+v", res)
		}
	})

	t.Run("corrupted_pid_file_never_reports_success", func(t *testing.T) {
		env, client, pidFile := makeCase(t)
		runWSLReloadProbe = func(_ context.Context, _ time.Duration, _ string, _ string, _ ...string) (string, error) {
			return reloadTestWSLFrame("codex app-server --managed-daemon", ""), nil
		}
		runWSLCodexDaemonRestart = func(_ context.Context, _ string, _ ...string) (string, error) {
			_ = os.WriteFile(pidFile, []byte("{corrupted"), 0o600)
			return "", nil
		}
		res := restartCodexDaemonWindows(client, env)
		if res.Success || res.Error == "" {
			t.Fatalf("corrupted daemon.pid must fail verification, got %+v", res)
		}
	})

	t.Run("new_pid_not_alive_in_proc_never_reports_success", func(t *testing.T) {
		env, client, pidFile := makeCase(t)
		afterRestart := false
		runWSLReloadProbe = func(_ context.Context, _ time.Duration, _ string, _ string, _ ...string) (string, error) {
			if afterRestart {
				// 空进程快照（新守护进程启动失败未存活）
				return "AGENT_DECK_RELOAD_V1\x00boot-example\x001700000000\x00100\x00AGENT_DECK_RELOAD_END\x00", nil
			}
			return reloadTestWSLFrame("codex app-server --managed-daemon", ""), nil
		}
		runWSLCodexDaemonRestart = func(_ context.Context, _ string, _ ...string) (string, error) {
			afterRestart = true
			_ = os.WriteFile(pidFile, []byte(`{"pid":202,"processStartTime":"","processIdentity":{"bootId":"boot-example","startTicks":5678}}`), 0o600)
			return "", nil
		}
		res := restartCodexDaemonWindows(client, env)
		if res.Success || !strings.Contains(res.Error, "not running") {
			t.Fatalf("dead restarted PID must fail verification, got %+v", res)
		}
	})

	t.Run("inspection_failure_stays_pending", func(t *testing.T) {
		env, client, _ := makeCase(t)
		runWSLReloadProbe = func(context.Context, time.Duration, string, string, ...string) (string, error) {
			return reloadTestWSLFrame("codex app-server --managed-daemon", ""), nil
		}
		runWSLCodexDaemonRestart = func(context.Context, string, ...string) (string, error) { return "cannot read stat", os.ErrPermission }
		if res := restartCodexDaemonWindows(client, env); res.Success || res.NotRunning {
			t.Fatal(res)
		}
	})
}

func TestClientReloadWindowsDaemonRejectsNonCodexProcessInPIDFile(t *testing.T) {
	helper := startReloadTestProcess(t)
	pid := helper.Process.Pid
	ft, alive := queryWinProcessFiletimeAndAlive(pid)
	if !alive || ft == 0 {
		t.Fatalf("helper pid=%d not queryable", pid)
	}

	home := t.TempDir()
	dir := filepath.Join(home, ".codex", "app-server-daemon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := `{"pid":` + strings.TrimSpace(strconv.Itoa(pid)) + `,"processStartTime":"` + strconv.FormatUint(ft, 10) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "daemon.pid"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	t.Setenv("CODEX_HOME", "")
	rec, err := readCodexDaemonWindows(env, nil)
	if err != nil || rec != nil {
		t.Fatalf("non-Codex process in daemon.pid must be rejected, got rec=%+v err=%v", rec, err)
	}

	// 即便恶意或陈旧的 client.DaemonExePath 指向该辅助进程，也绝不能作为 Codex 启动
	exe, _ := os.Executable()
	res := restartCodexDaemonWindows(AffectedRunningClient{
		ID:             "codex_managed_daemon",
		DisplayName:    "Codex Managed Daemon",
		PIDs:           []int{pid},
		DaemonFiletime: ft,
		DaemonExePath:  exe,
	}, env)
	if !res.NotRunning {
		t.Fatalf("restartCodexDaemonWindows must reject non-Codex process, got %+v", res)
	}
	if _, stillAlive := queryWinProcessFiletimeAndAlive(pid); !stillAlive {
		t.Fatal("unrelated Windows helper process was unexpectedly terminated")
	}
}

func TestResolveSystemWSLExecutableRejectsRelativeDotPath(t *testing.T) {
	exe, err := resolveSystemWSLExecutable()
	if err != nil {
		t.Skipf("wsl.exe unavailable on host: %v", err)
	}
	if !filepath.IsAbs(exe) {
		t.Fatalf("resolveSystemWSLExecutable returned non-absolute path: %q", exe)
	}
}

func TestFormatCodexDaemonManualCommandMatchesCustomCodexHome(t *testing.T) {
	wslEnv := envscan.Environment{ID: "wsl:Ubuntu-Fixture:demo", Kind: envscan.KindWSL, Distro: "Ubuntu-Fixture", HomeDir: `\\wsl.localhost\Ubuntu-Fixture\home\demo`}
	if got := formatCodexDaemonManualCommand(wslEnv, `\\wsl.localhost\Ubuntu-Fixture\home\demo\.codex-work`, true); got != `CODEX_HOME='/home/demo/.codex-work' codex app-server daemon restart` {
		t.Fatalf("custom WSL CODEX_HOME manual command = %q", got)
	}
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: `C:\Users\demo`}
	for _, home := range []string{`D:\custom\codex_home`, `C:\Users\demo\.codex`, `C:\O’Neil's\codex`} {
		cmd := formatCodexDaemonManualCommand(winEnv, home, false)
		if !strings.Contains(cmd, "finally { $env:CODEX_HOME = $old }") || strings.Contains(cmd, "’") {
			t.Fatal(cmd)
		}
	}
}

func TestBuildWSLCodexDaemonRestartScriptAndErrorFormatting(t *testing.T) {
	script := buildWSLCodexDaemonRestartScript(wslCodexDaemonRestartOptions{
		EnvVars: map[string]string{"PATH": "/home/a'b/bin:/usr/bin"}, Home: "/home/a'b", CodexHome: "/home/a'b/.codex", Expected: DaemonPIDRecord{PID: 42, BootID: "boot-1", StartTicks: 99},
	})
	for _, want := range []string{`export CODEX_HOME='/home/a'\''b/.codex'`, `exec "$cand" app-server daemon restart`, `require_target`, `app-server daemon --help`, `bin_path="${cand%/*}:`} {
		if !strings.Contains(script, want) {
			t.Fatal(want)
		}
	}
	if strings.Contains(script, "python3") || strings.Contains(script, "$(ls ") {
		t.Fatal("unsafe candidate scan")
	}
	rawErrOut := "{\"event\":\"shutdown_requested\"}\ncodex executable not found in WSL PATH\n"
	if got := formatCodexDaemonRestartError(rawErrOut, nil); got != "codex executable not found in WSL PATH" {
		t.Fatalf("formatCodexDaemonRestartError = %q", got)
	}
}
