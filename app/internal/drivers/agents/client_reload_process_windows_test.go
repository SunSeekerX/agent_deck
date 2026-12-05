//go:build windows

package registry

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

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
		if name != "wsl.exe" || !strings.Contains(joined, "-d Ubuntu-24.04 -u demo") || timeout > 8*time.Second || !strings.Contains(input, "timeout -k 1 5") {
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
	env.HomeDir = home
	record, err := readCodexDaemonWindows(env, processes)
	if err != nil || record == nil || record.BootID != "boot-example" || record.StartTicks != 1234 {
		t.Fatalf("official identity not retained: %+v %v", record, err)
	}
	// 原实例已被替换时不能重启新的同 PID 实例，且不能调用真实 Codex。
	client := AffectedRunningClient{PIDs: []int{100}, IsWSLDaemon: true, DaemonBootID: "old-boot", DaemonStartTicks: 1234}
	env.ID = "wsl:Ubuntu-24.04:demo"
	result := restartCodexDaemonWindows(client, env)
	if !result.NotRunning || !result.Success {
		t.Fatalf("replaced daemon should not be restarted: %+v", result)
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
