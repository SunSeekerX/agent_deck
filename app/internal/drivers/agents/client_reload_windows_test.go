//go:build windows

package registry

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

func TestExtractPackageFamilyNameFromWindowsAppsPath(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{
			path: `C:\Program Files\WindowsApps\OpenAI.Codex_26.1120.6357.0_x64__2p2nqsd0c76g0\app\ChatGPT.exe`,
			want: "OpenAI.Codex_2p2nqsd0c76g0",
		},
		{
			path: `C:\Program Files\WindowsApps\Claude_1.2.3.0_x64__pzs8sxrjxfjjc\app\Claude.exe`,
			want: "Claude_pzs8sxrjxfjjc",
		},
		{
			path: `C:\Users\demo\AppData\Local\AnthropicClaude\app-0.9\Claude.exe`,
			want: "",
		},
	}
	for _, tc := range cases {
		if got := extractPackageFamilyNameFromWindowsAppsPath(tc.path); got != tc.want {
			t.Errorf("extractPackageFamilyNameFromWindowsAppsPath(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestVerifiedReloadProcessHandlesRejectUnknownIdentity(t *testing.T) {
	// 仅启动本测试自建的短生命周期子进程并确保 defer 回收等待退出，绝不触碰外部进程
	cmd := startReloadTestProcess(t)

	pid := cmd.Process.Pid
	liveFT, alive := queryWinProcessFiletimeAndAlive(pid)
	if !alive || liveFT == 0 {
		t.Fatalf("helper child pid=%d not queryable (alive=%v ft=%d)", pid, alive, liveFT)
	}
	exactStart := parseWindowsFiletimeToTime(liveFT)

	// 1. 缺少原始启动时间（空 PIDStartTimes/PIDFiletimes）必须严格拒绝
	noIdentity := AffectedRunningClient{PIDs: []int{pid}}
	if got, err := openVerifiedReloadProcesses(noIdentity, false); err == nil || len(got) != 0 {
		closeReloadProcesses(got)
		t.Fatalf("missing identity must be an explicit error: %v", err)
	}

	// 2. 启动时间相差仅 500ms（小于 2s）也必须严格拒绝，杜绝 PID 复用窗口误杀
	nearMismatch := AffectedRunningClient{
		PIDs:          []int{pid},
		PIDStartTimes: map[int]time.Time{pid: exactStart.Add(500 * time.Millisecond)},
	}
	if got, err := openVerifiedReloadProcesses(nearMismatch, false); err != nil || len(got) != 0 {
		closeReloadProcesses(got)
		t.Fatalf("different instance must never be opened for an action: %v", err)
	}

	// 3. 精确匹配的 StartTime 与精确 FILETIME 应通过身份核验
	exactByTime := AffectedRunningClient{
		PIDs:          []int{pid},
		PIDStartTimes: map[int]time.Time{pid: exactStart},
	}
	got, err := openVerifiedReloadProcesses(exactByTime, false)
	if err != nil || len(got) != 1 || got[0].pid != pid {
		closeReloadProcesses(got)
		t.Fatalf("exact process identity should produce a held handle: %v", err)
	}
	closeReloadProcesses(got)
	exactByFT := AffectedRunningClient{
		PIDs:         []int{pid},
		PIDFiletimes: map[int]uint64{pid: liveFT},
	}
	got, err = openVerifiedReloadProcesses(exactByFT, false)
	if err != nil || len(got) != 1 || got[0].pid != pid {
		closeReloadProcesses(got)
		t.Fatalf("exact process identity should produce a held handle: %v", err)
	}
	closeReloadProcesses(got)
}

func TestResolveCodexHomeDirAndWSLDaemonRejectIncompleteEnvAndStalePidFile(t *testing.T) {
	// 1. 缺失 HomeDir 的 WSL 环境绝不能回退读取 Windows 用户目录
	incompleteWSL := envscan.Environment{ID: "wsl:Ubuntu-24.04", Kind: envscan.KindWSL}
	if got := resolveCodexHomeDir(incompleteWSL); got != "" {
		t.Fatalf("incomplete WSL env must NOT fall back to Windows home dir, got %q", got)
	}

	// 2. 缺失 Distro 的 WSL 守护进程重启必须直接报错拒绝，绝不能落到默认发行版
	res := restartCodexDaemonWindows(AffectedRunningClient{
		ID:          "codex_managed_daemon",
		DisplayName: "Codex Managed Daemon",
		PIDs:        []int{12345},
		IsWSLDaemon: true,
	}, incompleteWSL)
	if res.Success || !strings.Contains(strings.ToLower(res.Error), "distro") {
		t.Fatalf("missing WSL distro must fail cleanly, got %+v", res)
	}

	// 3. 残留的 WSL daemon.pid（不存在的 PID 2147483647）必须判定为未存活，返回 nil
	fakeHome := t.TempDir()
	daemonDir := filepath.Join(fakeHome, ".codex", "app-server-daemon")
	if err := os.MkdirAll(daemonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(daemonDir, "daemon.pid"), []byte(`{"pid":2147483647,"processStartTime":"Thu Jan  1 00:00:00 2026"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := readCodexDaemonWindows(envscan.Environment{
		ID: "wsl:Ubuntu-24.04", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04", HomeDir: fakeHome,
	}, nil)
	if err != nil || rec != nil {
		t.Fatalf("stale WSL daemon.pid must not be reported alive: rec=%+v err=%v", rec, err)
	}
}

func TestKillAndRestartFailClosedWhenTerminationFails(t *testing.T) {
	cmd := startReloadTestProcess(t)

	pid := cmd.Process.Pid
	liveFT, alive := queryWinProcessFiletimeAndAlive(pid)
	if !alive || liveFT == 0 {
		t.Fatalf("helper child pid=%d not queryable", pid)
	}

	origTerm := terminateReloadProcess
	defer func() { terminateReloadProcess = origTerm }()
	terminateReloadProcess = func(windows.Handle, uint32) error {
		return windows.ERROR_ACCESS_DENIED
	}

	cl := AffectedRunningClient{
		ID:           "protected_app",
		DisplayName:  "Protected App",
		PIDs:         []int{pid},
		PIDFiletimes: map[int]uint64{pid: liveFT},
		ActionMode:   ActionKillOnly,
		LaunchPath:   `C:\nonexistent\should_not_launch.exe`,
	}

	killRes := killVerifiedPIDsWindows(cl, false)
	if killRes.Success || killRes.Error == "" {
		t.Fatalf("killVerifiedPIDsWindows must return Success=false when process stays alive, got %+v", killRes)
	}
	restartRes := restartVerifiedClientAppWindows(cl)
	if restartRes.Success || !strings.Contains(restartRes.Error, "before relaunch") {
		t.Fatalf("restartVerifiedClientAppWindows must abort before relaunch when termination fails, got %+v", restartRes)
	}
}

func TestClientReloadProcessHelper(t *testing.T) {
	if os.Getenv("AGENT_DECK_RELOAD_HELPER") == "1" {
		time.Sleep(30 * time.Second)
	}
}

func startReloadTestProcess(t *testing.T) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestClientReloadProcessHelper$")
	cmd.Env = append(os.Environ(), "AGENT_DECK_RELOAD_HELPER=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func TestEscapeWTArgPreservesExistingShellEscape(t *testing.T) {
	// Microsoft Windows Terminal AppCommandlineArgs splits on unescaped ';' (^;|[^\\];),
	// and Commandline::AddArg unconditionally replaces every '\;' with ';'.
	orig := `printf '%s' safe\;touch ./unexpected_marker`
	escaped := escapeWTArg(orig)
	for i := 0; i < len(escaped); i++ {
		if escaped[i] == ';' && (i == 0 || escaped[i-1] != '\\') {
			t.Fatalf("escapeWTArg left unescaped WT command delimiter at index %d: %q", i, escaped)
		}
	}
	// Simulate Microsoft's Commandline::AddArg unescape (`\;` -> `;`).
	afterWT := strings.ReplaceAll(escaped, `\;`, `;`)
	if afterWT != orig {
		t.Fatalf("WT round-trip altered command semantics:\n before=%q\n after =%q", orig, afterWT)
	}

	// Verify with live Git Bash when available that the round-tripped string does not execute touch.
	bashPath := ""
	for _, cand := range []string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files\Git\usr\bin\bash.exe`} {
		if _, err := os.Stat(cand); err == nil {
			bashPath = cand
			break
		}
	}
	if bashPath != "" {
		workDir := t.TempDir()
		cmd := exec.Command(bashPath, "--noprofile", "--norc", "-c", afterWT)
		cmd.Dir = workDir
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("bash execution failed: %v (%s)", runErr, string(out))
		}
		if _, statErr := os.Stat(filepath.Join(workDir, "unexpected_marker")); statErr == nil {
			t.Fatalf("escaped shell semicolon became a second command and created unexpected_marker")
		}
		if string(out) != "safe;touch./unexpected_marker" {
			t.Fatalf("expected literal printf output 'safe;touch./unexpected_marker', got %q", string(out))
		}
	}
}

func TestBuildOpenInExplorerCmdLineStripsSurroundingQuotes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe := filepath.Join(dir, "argus.exe")
	if err := os.WriteFile(exe, []byte("stub"), 0o600); err != nil {
		t.Fatalf("write exe stub: %v", err)
	}

	gotDir, err := buildOpenInExplorerCmdLine(`"` + dir + `"`)
	if err != nil {
		t.Fatalf("buildOpenInExplorerCmdLine(quoted dir): %v", err)
	}
	wantDir := `explorer.exe "` + filepath.Clean(dir) + `"`
	if gotDir != wantDir {
		t.Fatalf("quoted dir cmdLine = %q, want %q", gotDir, wantDir)
	}

	gotFile, err := buildOpenInExplorerCmdLine(`"` + exe + `"`)
	if err != nil {
		t.Fatalf("buildOpenInExplorerCmdLine(quoted file): %v", err)
	}
	wantFile := `explorer.exe /select,"` + filepath.Clean(exe) + `"`
	if gotFile != wantFile {
		t.Fatalf("quoted file cmdLine = %q, want %q", gotFile, wantFile)
	}

	if _, err := buildOpenInExplorerCmdLine(`""`); err == nil {
		t.Fatal("expected error for empty quoted path")
	}
}

func TestBuildOpenInExplorerCmdLinePreservesLiteralApostrophes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "Argus'")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "Argus"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "notes'")
	if err := os.WriteFile(file, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{path: dir, want: `explorer.exe "` + dir + `"`},
		{path: `"` + dir + `"`, want: `explorer.exe "` + dir + `"`},
		{path: file, want: `explorer.exe /select,"` + file + `"`},
		{path: `"` + file + `"`, want: `explorer.exe /select,"` + file + `"`},
	} {
		got, err := buildOpenInExplorerCmdLine(tc.path)
		if err != nil || got != tc.want {
			t.Errorf("buildOpenInExplorerCmdLine(%q) = %q, %v; want %q", tc.path, got, err, tc.want)
		}
	}
}
