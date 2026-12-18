package termkit

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOSC633ExactCommandSupersedesNoisyEcho(t *testing.T) {
	t.Parallel()

	ring := NewCommandHistoryRing(DefaultCommandHistoryLimit)
	var recorded []CommandMark
	sniffer := NewTerminalStreamSniffer(StreamCallbacks{
		OnCommandRecorded: func(m CommandMark) {
			recorded = append(recorded, m)
		},
	})
	sniffer.SetCommandHistory(ring)

	// 1. PowerShell / Zsh 时序：133;B -> [被灰字预测和左右光标污染的回显] -> 633;E -> 133;C -> output -> 133;D;0
	streamPS := "\x1b]133;A\x07PS> \x1b]133;B\x07git s\x1b[90mtatus --short\x1b[0m" +
		"\x1b]633;E;git status\\x3b echo \\\\中文\\x0aline2\x07" +
		"\x1b]133;C\x07On branch main\r\n\x1b]133;D;0\x07"
	sniffer.Feed([]byte(streamPS))

	// 2. Bash 时序：133;B -> 633;E (PS0) -> 133;C -> output -> 133;D;2
	streamBash := "\x1b]133;A\x07$ \x1b]133;B\x07go tes\x1b[D\x1b[Ct ./..." +
		"\x1b]633;E;go test ./... -count=1\x07" +
		"\x1b]133;C\x07FAIL pkg\r\n" +
		"\x1b]133;D;2\x07"
	sniffer.Feed([]byte(streamBash))

	got := ring.RecentCommands()
	if len(got) != 2 {
		t.Fatalf("RecentCommands len = %d, want 2 (%+v)", len(got), got)
	}
	wantFirst := "git status; echo \\中文\nline2"
	if got[0].Command != wantFirst {
		t.Fatalf("got[0].Command = %q, want %q", got[0].Command, wantFirst)
	}
	if got[0].ExitCode == nil || *got[0].ExitCode != 0 {
		t.Fatalf("got[0].ExitCode = %v, want 0", got[0].ExitCode)
	}
	wantSecond := "go test ./... -count=1"
	if got[1].Command != wantSecond {
		t.Fatalf("got[1].Command = %q, want %q", got[1].Command, wantSecond)
	}
	if got[1].ExitCode == nil || *got[1].ExitCode != 2 {
		t.Fatalf("got[1].ExitCode = %v, want 2", got[1].ExitCode)
	}
	if len(recorded) != 2 || recorded[1].Command != wantSecond {
		t.Fatalf("OnCommandRecorded = %+v, want 2 marks", recorded)
	}
}

func TestIsSensitiveCommandAndSanitizeWindowCommands(t *testing.T) {
	t.Parallel()

	sensitive := []string{
		"",
		"   ",
		" git status",
		"\techo private",
		"export OPENAI_API_KEY=sk-proj-1234567890abcdef",
		`$env:GITHUB_TOKEN="ghp_1234567890abcdefghij"`,
		"curl -H 'Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig' https://api.example.com",
		"mysql -u root --password=supersecret",
		"mysql -u root --password supersecret",
		"git clone https://alice:my_secret_pw@github.com/org/repo.git",
		"echo AKIAIOSFODNN7EXAMPLE123",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"DB_PASSWORD=topsecret go run ./cmd/app",
	}
	for _, cmd := range sensitive {
		if !IsSensitiveCommand(cmd) {
			t.Errorf("expected sensitive command to be filtered: %q", cmd)
		}
	}

	safe := []string{
		"git status",
		"go test ./... -run TestToken",
		"cd /mnt/d/asia/project",
		"docker run -p 8080:80 nginx",
		"grep -rn token internal/",
		"export OPENAI_API_KEY=$MY_EXISTING_KEY",
		"kubectl get pods -n prod",
		"pnpm run build",
	}
	for _, cmd := range safe {
		if IsSensitiveCommand(cmd) {
			t.Errorf("unexpected false positive for safe command: %q", cmd)
		}
	}

	raw := []string{
		"git status",
		" secret cmd",
		"go test ./...",
		"export API_KEY=sk-1234567890abcdef",
		"git status",
		"pnpm dev",
	}
	got := SanitizeWindowCommands(raw, 200)
	want := []string{"go test ./...", "git status", "pnpm dev"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SanitizeWindowCommands = %#v, want %#v", got, want)
	}

	// 验证 200 条上限与保尾截断
	many := make([]string, 250)
	for i := range many {
		many[i] = "echo cmd-" + string(rune('a'+(i%26))) + "-" + filepath.Base(t.Name()) + "-" + string(rune('0'+(i%10))) + "-" + string(rune('0'+((i/10)%10))) + "-" + string(rune('0'+((i/100)%10)))
	}
	capped := SanitizeWindowCommands(many, MaxWindowCommandHistory)
	if len(capped) != MaxWindowCommandHistory {
		t.Fatalf("capped len = %d, want %d", len(capped), MaxWindowCommandHistory)
	}
	if capped[len(capped)-1] != many[len(many)-1] {
		t.Fatalf("latest command not preserved: got %q, want %q", capped[len(capped)-1], many[len(many)-1])
	}
}

func TestWriteShellHistorySeedFilePowerShellAndPOSIX(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()

	// 1. PowerShell: Base64-UTF8 per line, preserves multiline and CJK
	psSeed, psEnv, err := WriteShellHistorySeedFile(tmp, "pwsh", false, "tp-1", []string{
		"echo 中文",
		"git commit -m 'line1\nline2'",
		" leading space skipped",
	})
	if err != nil {
		t.Fatalf("WriteShellHistorySeedFile(pwsh): %v", err)
	}
	if psSeed == "" || psEnv["AGENT_DECK_HIST_SEED"] != psSeed {
		t.Fatalf("unexpected pwsh seed=%q env=%v", psSeed, psEnv)
	}
	if _, hasWSL := psEnv["WSLENV"]; hasWSL {
		t.Fatalf("local pwsh should not set WSLENV: %v", psEnv)
	}
	rawPS, err := os.ReadFile(psSeed)
	if err != nil {
		t.Fatalf("read ps seed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawPS)), "\n")
	if len(lines) != 2 {
		t.Fatalf("pwsh seed line count = %d, want 2", len(lines))
	}
	dec0, _ := base64.StdEncoding.DecodeString(lines[0])
	dec1, _ := base64.StdEncoding.DecodeString(lines[1])
	if string(dec0) != "echo 中文" || string(dec1) != "git commit -m 'line1\nline2'" {
		t.Fatalf("decoded pwsh seeds = %q, %q", string(dec0), string(dec1))
	}

	// 2. WSL: plain single-line UTF-8 + WSLENV=AGENT_DECK_HIST_SEED/p
	wslSeed, wslEnv, err := WriteShellHistorySeedFile(tmp, "wsl", true, "tp-2", []string{
		"go test ./...",
		"multi\nline\nskipped",
		"git status",
	})
	if err != nil {
		t.Fatalf("WriteShellHistorySeedFile(wsl): %v", err)
	}
	if wslEnv["WSLENV"] != "AGENT_DECK_HIST_SEED/p" || wslEnv["AGENT_DECK_HIST_SEED"] != wslSeed {
		t.Fatalf("unexpected wsl env: %v", wslEnv)
	}
	rawWSL, err := os.ReadFile(wslSeed)
	if err != nil {
		t.Fatalf("read wsl seed: %v", err)
	}
	if string(rawWSL) != "go test ./...\ngit status\n" {
		t.Fatalf("wsl seed content = %q", string(rawWSL))
	}

	// 3. CMD: unsupported natively, must not create seed file
	cmdSeed, cmdEnv, err := WriteShellHistorySeedFile(tmp, "cmd", false, "tp-3", []string{"dir"})
	if err != nil || cmdSeed != "" || len(cmdEnv) != 0 {
		t.Fatalf("cmd should not produce seed file: seed=%q env=%v err=%v", cmdSeed, cmdEnv, err)
	}
}

func TestCommandHistoryStoreNormalizeDirAndPersistence(t *testing.T) {
	t.Parallel()

	kWin := NormalizeHistoryDirKey(`D:\Code\ssx\agent_deck\`)
	kWSL := NormalizeHistoryDirKey(`/mnt/d/code/ssx/agent_deck/`)
	kUNC := NormalizeHistoryDirKey(`\\wsl.localhost\Ubuntu-24.04\mnt\d\code\ssx\agent_deck`)
	if kWin != "d:/code/ssx/agent_deck" || kWSL != kWin || kUNC != kWin {
		t.Fatalf("dir key mismatch: win=%q wsl=%q unc=%q", kWin, kWSL, kUNC)
	}

	stateDir := t.TempDir()
	store := NewCommandHistoryStore(stateDir)
	if store.Record(`D:\code\ssx\agent_deck`, "pwsh", CommandMark{Command: "secret_admin_cmd"}, true) {
		t.Fatalf("elevated command must not be recorded")
	}
	if store.Record(`D:\code\ssx\agent_deck`, "pwsh", CommandMark{Command: "export API_KEY=sk-1234567890abcdef"}, false) {
		t.Fatalf("sensitive command must not be recorded")
	}
	if !store.Record(`D:\code\ssx\agent_deck`, "pwsh", CommandMark{Command: "go test ./..."}, false) {
		t.Fatalf("expected safe command recorded")
	}
	if !store.Record(`/mnt/d/code/ssx/agent_deck`, "bash", CommandMark{Command: "git status"}, false) {
		t.Fatalf("expected wsl safe command recorded")
	}
	if err := store.SaveIfDirty(); err != nil {
		t.Fatalf("SaveIfDirty: %v", err)
	}

	reloaded := NewCommandHistoryStore(stateDir)
	entries := reloaded.DirEntries(`D:\code\ssx\agent_deck`)
	if len(entries) != 2 || entries[0].Command != "git status" || entries[1].Command != "go test ./..." {
		t.Fatalf("reloaded DirEntries = %+v", entries)
	}
}

func TestReadNativeShellHistoryPSReadLineBashZsh(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// PSReadLine history with backtick multiline + sensitive entry
	psDir := filepath.Join(root, "appdata", "Microsoft", "Windows", "PowerShell", "PSReadLine")
	if err := os.MkdirAll(psDir, 0o755); err != nil {
		t.Fatal(err)
	}
	psContent := "git status\nexport TOKEN=ghp_1234567890abcdefghij\necho line1`\nline2\n"
	if err := os.WriteFile(filepath.Join(psDir, "ConsoleHost_history.txt"), []byte(psContent), 0o600); err != nil {
		t.Fatal(err)
	}
	psEntries := ReadNativeShellHistory(NativeShellHistoryOptions{
		ShellFamily: "pwsh",
		AppDataDir:  filepath.Join(root, "appdata"),
		UserHomeDir: filepath.Join(root, "home"),
	})
	if len(psEntries) != 2 || psEntries[0].Command != "echo line1\nline2" || psEntries[1].Command != "git status" {
		t.Fatalf("psEntries = %+v", psEntries)
	}

	// WSL Zsh + Bash history
	wslHome := filepath.Join(root, "wslhome")
	if err := os.MkdirAll(wslHome, 0o755); err != nil {
		t.Fatal(err)
	}
	zshContent := ": 1700000100:0;git log -n 5\n: 1700000200:0;echo multi\\\nnext\n: 1700000300:0; secret_space\n"
	if err := os.WriteFile(filepath.Join(wslHome, ".zsh_history"), []byte(zshContent), 0o600); err != nil {
		t.Fatal(err)
	}
	bashContent := "#1700000050\npnpm build\n"
	if err := os.WriteFile(filepath.Join(wslHome, ".bash_history"), []byte(bashContent), 0o600); err != nil {
		t.Fatal(err)
	}
	wslEntries := ReadNativeShellHistory(NativeShellHistoryOptions{
		ShellFamily: "zsh",
		IsWSL:       true,
		WSLHomeDir:  wslHome,
	})
	if len(wslEntries) != 3 {
		t.Fatalf("wslEntries = %+v, want 3", wslEntries)
	}
	if wslEntries[0].Command != "echo multi\nnext" || wslEntries[1].Command != "git log -n 5" || wslEntries[2].Command != "pnpm build" {
		t.Fatalf("unexpected wslEntries order/content: %+v", wslEntries)
	}
}

func TestRankTerminalCommandHistoryThreeTierPriority(t *testing.T) {
	t.Parallel()

	res := RankTerminalCommandHistory(CommandHistoryQuery{
		Query:       "go",
		ScopeFilter: HistoryScopeAll,
		WindowMarks: []CommandMark{
			{Command: "pnpm dev"},
			{Command: "go test ./internal/kit/..."},
		},
		DirEntries: []CommandHistoryEntry{
			{Command: "go test ./internal/kit/..."}, // duplicate of window, must stay in window tier
			{Command: "go build ./..."},
		},
		GlobalEntries: []CommandHistoryEntry{
			{Command: "go"}, // exact match in global, STILL must rank below window & dir!
			{Command: "go version"},
		},
	})
	if res.WindowCount != 2 || res.DirCount != 1 || res.GlobalCount != 2 {
		t.Fatalf("counts = (win:%d dir:%d glob:%d), want (2,1,2)", res.WindowCount, res.DirCount, res.GlobalCount)
	}
	if len(res.Items) != 4 {
		t.Fatalf("matched items = %d, want 4 (%+v)", len(res.Items), res.Items)
	}
	if res.Items[0].Scope != HistoryScopeWindow || res.Items[0].Entry.Command != "go test ./internal/kit/..." {
		t.Fatalf("first item must be window tier, got %+v", res.Items[0])
	}
	if res.Items[1].Scope != HistoryScopeDir || res.Items[1].Entry.Command != "go build ./..." {
		t.Fatalf("second item must be dir tier, got %+v", res.Items[1])
	}
	if res.Items[2].Scope != HistoryScopeGlobal || res.Items[3].Scope != HistoryScopeGlobal {
		t.Fatalf("third/fourth items must be global tier, got %+v %+v", res.Items[2], res.Items[3])
	}
}

func TestCmdLineInputTrackerSafeCapture(t *testing.T) {
	t.Parallel()

	var tr CmdLineInputTracker
	tr.NoteOutput([]byte("C:\\work>"))
	// Normal edit with backspace + ESC arrow ignored + Enter
	cmds := tr.Feed([]byte("dirr\x08 /b\x1b[D\r"))
	if !reflect.DeepEqual(cmds, []string{"dir /b"}) {
		t.Fatalf("cmds = %#v, want [dir /b]", cmds)
	}
	tr.NoteOutput([]byte("\r\nC:\\work>"))
	// Ctrl+C cancels line
	if out := tr.Feed([]byte("rm -rf /\x03echo ok\r")); !reflect.DeepEqual(out, []string{"echo ok"}) {
		t.Fatalf("after Ctrl+C got %#v", out)
	}
	// Leading space & sensitive commands skipped
	if out := tr.Feed([]byte(" private\rset API_KEY=sk-1234567890abcdef\r")); len(out) != 0 {
		t.Fatalf("expected sensitive/leading-space skipped, got %#v", out)
	}
}

func TestSessionStateStorePersistsAndRedactsElevatedHistory(t *testing.T) {
	t.Parallel()
	store := NewSessionStateStore(t.TempDir())
	layout := PersistedTerminalLayout{
		Version: CurrentTerminalLayoutVersion,
		Sessions: []PersistedSessionSpec{
			{
				ID:           "ts-1",
				ActivePaneID: "tp-1",
				Root:         NewLeaf("tp-1"),
				Panes: []PersistedPaneSpec{
					{
						PaneID:         "tp-1",
						WorkDir:        `D:\code\ssx\agent_deck`,
						RecentCommands: []string{"go test ./...", " leading", "export API_KEY=sk-1234567890abcdef", "git status"},
					},
					{
						PaneID:         "tp-elev",
						Elevated:       true,
						RecentCommands: []string{"net user admin"},
					},
				},
			},
		},
	}
	if err := store.SaveLayoutAndBuffers(layout, nil, 0); err != nil {
		t.Fatalf("SaveLayoutAndBuffers: %v", err)
	}
	loaded, err := store.LoadLayout()
	if err != nil {
		t.Fatalf("LoadLayout: %v", err)
	}
	p0 := loaded.Sessions[0].Panes[0]
	p1 := loaded.Sessions[0].Panes[1]
	if !reflect.DeepEqual(p0.RecentCommands, []string{"go test ./...", "git status"}) {
		t.Fatalf("p0.RecentCommands = %#v", p0.RecentCommands)
	}
	if len(p1.RecentCommands) != 0 {
		t.Fatalf("elevated pane must persist zero commands, got %#v", p1.RecentCommands)
	}
}

func TestPowerShellHistorySeedAndOSC633RoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell runtime test")
	}

	tmp := t.TempDir()
	plan := PrepareShellIntegration("pwsh", false, "pwsh.exe", []string{"-NoLogo"}, tmp, true)
	if len(plan.TempFiles) != 1 {
		t.Fatalf("expected 1 shell init script, got %v", plan.TempFiles)
	}
	scriptPath := plan.TempFiles[0]

	sampleCmds := []string{
		`git status; echo "中文测试\路径"`,
		"go test ./internal/drivers/terminal/kit\necho second-line",
	}

	var shells []string
	for _, cand := range []string{"pwsh.exe", "powershell.exe"} {
		if exe, err := exec.LookPath(cand); err == nil {
			shells = append(shells, exe)
		}
	}
	if len(shells) == 0 {
		t.Skip("neither pwsh.exe nor powershell.exe found in PATH")
	}

	for _, shellExe := range shells {
		shellName := filepath.Base(shellExe)
		t.Run(shellName, func(t *testing.T) {
			seedPath, extraEnv, err := WriteShellHistorySeedFile(tmp, "pwsh", false, "tp-"+shellName, sampleCmds)
			if err != nil || seedPath == "" {
				t.Fatalf("WriteShellHistorySeedFile: path=%q err=%v", seedPath, err)
			}

			// 校验：1) PowerShell 官方 AST 解析零错误；2) dot-source 初始化脚本后精确解码种子并自动销毁文件与环境变量；
			// 3) __AgentDeckEscapeOsc633 编码输出可被 Go UnescapeOSC633Value 100% 无损还原。
			driverScript := filepath.Join(tmp, "verify_"+shellName+".ps1")
			psBody := strings.Join([]string{
				"$ErrorActionPreference = 'Stop'",
				"[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)",
				"$errs = $null",
				"[void][System.Management.Automation.Language.Parser]::ParseFile('" + strings.ReplaceAll(scriptPath, "'", "''") + "', [ref]$null, [ref]$errs)",
				"if ($errs.Count -gt 0) { throw ('AST error: ' + ($errs[0].Message)) }",
				". '" + strings.ReplaceAll(scriptPath, "'", "''") + "'",
				"if (-not [string]::IsNullOrEmpty($env:AGENT_DECK_HIST_SEED)) { throw 'seed env var not cleared' }",
				"if ($null -eq $global:__AgentDeckHistSeedCmds -or $global:__AgentDeckHistSeedCmds.Count -ne 2) { throw ('unexpected seed count: ' + ($global:__AgentDeckHistSeedCmds.Count)) }",
				"foreach ($c in $global:__AgentDeckHistSeedCmds) {",
				"    $esc = __AgentDeckEscapeOsc633 $c",
				"    Write-Output ('ESC=' + $esc)",
				"}",
			}, "\r\n")
			if err := os.WriteFile(driverScript, []byte(psBody), 0o600); err != nil {
				t.Fatalf("write driver script: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, shellExe, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", driverScript)
			env := os.Environ()
			for k, v := range extraEnv {
				env = append(env, k+"="+v)
			}
			cmd.Env = env
			outBytes, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("%s failed: %v\n%s", shellName, runErr, string(outBytes))
			}

			// 种子文件必须已被一次性销毁
			if _, statErr := os.Stat(seedPath); !os.IsNotExist(statErr) {
				t.Fatalf("seed file %q was not removed after shell init (statErr=%v)", seedPath, statErr)
			}

			var decoded []string
			for _, line := range strings.Split(strings.ReplaceAll(string(outBytes), "\r\n", "\n"), "\n") {
				if strings.HasPrefix(line, "ESC=") {
					decoded = append(decoded, UnescapeOSC633Value([]byte(strings.TrimPrefix(line, "ESC="))))
				}
			}
			if !reflect.DeepEqual(decoded, sampleCmds) {
				t.Fatalf("%s OSC 633;E round-trip = %#v, want %#v\nraw output:\n%s", shellName, decoded, sampleCmds, string(outBytes))
			}
		})
	}
}

func TestSensitiveCommandCoversQuotedAndGenericTokenPatterns(t *testing.T) {
	t.Parallel()
	mustFilter := []string{
		`$Password = 'sample'`, `$token='sample'`, `$env:API_KEY='$literal'`, `tool -Password 'sample'`, `TOKEN=placeholder`,
		`export API_KEY='placeholder'`,
		`tool --password="placeholder"`,
		`$env:MY_TOKEN='placeholder'`,
		`tool --token 'abc123'`,
		`curl -u admin:secretpass https://api.example.com`,
		`export SECRET="my_secret_value"`,
	}
	for _, cmd := range mustFilter {
		if !IsSensitiveCommand(cmd) {
			t.Fatalf("expected sensitive command to be filtered: %q", cmd)
		}
	}
	mustAllow := []string{
		`export API_KEY=$MY_API_KEY`,
		`tool --password="$ENV_PASS"`,
		`TOKEN_TTL=3600`,
		`git status -sb`,
		`go test ./internal/drivers/terminal/kit`,
	}
	for _, cmd := range mustAllow {
		if IsSensitiveCommand(cmd) {
			t.Fatalf("safe command unexpectedly filtered: %q", cmd)
		}
	}
}

func TestOSC633PrivacySuppressionRingLeakAndLengthBounds(t *testing.T) {
	t.Parallel()
	ring := NewCommandHistoryRing(DefaultCommandHistoryLimit)
	var recorded []CommandMark
	sniffer := NewTerminalStreamSniffer(StreamCallbacks{
		OnCommandRecorded: func(m CommandMark) {
			recorded = append(recorded, m)
		},
	})
	sniffer.SetCommandHistory(ring)

	// 声明精准显式命令模式
	sniffer.Feed([]byte("\x1b]633;P;HasExplicitCmd=1\x07\x1b]133;D\x07"))

	// 1. 前导空格命令（发空 633;E; 抑制）+ 含灰字预测噪声回显 -> 严禁回退记录
	sniffer.Feed([]byte("\x1b]133;A\x07PS> \x1b]133;B\x07 secret_cmd\x1b[90m predicted\x1b[0m\x1b]633;E;\x07\x1b]133;C\x07out\r\n\x1b]133;D;0\x07"))
	// 2. Ctrl+C 取消（发空 633;E; 抑制，无 133;C）-> 严禁记录 ^C
	sniffer.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07echo abort^C\x1b]633;E;\x07\x1b]133;D;130\x07"))
	// 3. 敏感凭据命令经 633;E 上报 -> 源头拦截，LatestCommand 与 RecentCommands 均不可见
	sniffer.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07\x1b]633;E;export API_KEY='super_secret_123'\x07\x1b]133;C\x07"))
	if latest, running := ring.LatestCommand(); latest != "" || running {
		t.Fatalf("sensitive command leaked into LatestCommand: %q running=%v", latest, running)
	}
	sniffer.Feed([]byte("\x1b]133;D;0\x07"))

	if ring.Len() != 0 || len(recorded) != 0 {
		t.Fatalf("expected 0 recorded commands after suppressed/sensitive inputs, ring=%d recorded=%d", ring.Len(), len(recorded))
	}

	// 4. 4091 字节含特殊字符合法命令（转义后 >4096 字节，测试 16KiB OSC 缓冲）必须无损捕获；4125 字节超长命令必须拒绝而非截断
	longOK := "echo " + strings.Repeat("a;", 2043) // 5 + 4086 = 4091 bytes; escaped len ~ 10220 bytes
	if len(longOK) != 4091 {
		t.Fatalf("longOK len = %d, want 4091", len(longOK))
	}
	escapedOK := strings.ReplaceAll(longOK, ";", `\x3b`)
	sniffer.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07\x1b]633;E;" + escapedOK + "\x07\x1b]133;C\x07"))
	// 首条运行中命令在尚未收到 133;D 时必须能被 ExportSafeCommands 导出（P2-18）
	if exportedRunning := ring.ExportSafeCommands(10); len(exportedRunning) != 1 || exportedRunning[0] != longOK {
		t.Fatalf("first running command not exported: len=%d", len(exportedRunning))
	}
	// 运行态收到嵌套子 Shell 的 633;E 不得覆盖当前父命令（P2-19）
	sniffer.Feed([]byte("\x1b]633;E;nested_child_cmd\x07"))
	sniffer.Feed([]byte("\x1b]133;D;0\x07"))

	tooLong := "echo " + strings.Repeat("x", 4120) // 4125 bytes
	sniffer.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07\x1b]633;E;" + tooLong + "\x07\x1b]133;C\x07\x1b]133;D;0\x07"))

	got := ring.ExportSafeCommands(10)
	if !reflect.DeepEqual(got, []string{longOK}) {
		t.Fatalf("ring exported commands mismatch: got len=%d (first len=%d)", len(got), func() int {
			if len(got) > 0 {
				return len(got[0])
			}
			return 0
		}())
	}

	// 5. StripOSC633Sequences 必须彻底剥离 BEL 与 ST 终止的 633;E 原文（P1-8）
	vtRaw := []byte("hello\x1b]633;E;TOKEN=secret123\x07world\x1b]633;E;export API_KEY='abc'\x1b\\done")
	stripped := string(StripOSC633Sequences(vtRaw))
	if stripped != "helloworlddone" {
		t.Fatalf("StripOSC633Sequences = %q, want %q", stripped, "helloworlddone")
	}
}

func TestCommandHistoryStoreSerialSaveAndEnvIsolation(t *testing.T) {
	t.Parallel()

	// 1. WSL 发行版隔离 & PowerShell 引号路径归一化（P2-21）
	if a, b := NormalizeHistoryDirKeyWithEnv("/home/ssx/proj", true, "Ubuntu-24.04"),
		NormalizeHistoryDirKeyWithEnv("/home/ssx/proj", true, "Debian"); a == b {
		t.Fatalf("different WSL distros must not share dir key: %q == %q", a, b)
	}
	if a, b := NormalizeHistoryDirKey(`"D:\Code\AgentDeck"`), NormalizeHistoryDirKey(`/mnt/d/code/agentdeck`); a != b {
		t.Fatalf("quoted PowerShell path must match WSL /mnt path: %q vs %q", a, b)
	}
	if a, b := NormalizeHistoryDirKey(`\\wsl.localhost\Ubuntu-24.04\home\ssx\proj`),
		NormalizeHistoryDirKeyWithEnv(`/home/ssx/proj`, true, "Ubuntu-24.04"); a != b {
		t.Fatalf("WSL UNC and native path must match for same distro: %q vs %q", a, b)
	}

	// 2. Bash lithist 多行合并（P2-19）
	bashRaw := []byte("#1700000001\nfor f in a b; do\n  echo $f\ndone\n#1700000002\ngit status\n")
	parsedBash := parseBashHistory(bashRaw, "bash")
	if len(parsedBash) != 2 || parsedBash[0].Command != "git status" || parsedBash[1].Command != "for f in a b; do\n  echo $f\ndone" {
		t.Fatalf("parseBashHistory lithist = %+v", parsedBash)
	}

	// 3. 并发写入 + 异步与同步 SaveIfDirty 严格串行、无旧覆盖新且落盘完整（P2-17）
	dir := t.TempDir()
	st := NewCommandHistoryStore(dir)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			st.Record(`D:\code\proj`, "pwsh", CommandMark{Command: fmt.Sprintf("cmd-%02d", idx)}, false)
			_ = st.SaveIfDirty()
		}(i)
	}
	wg.Wait()
	if err := st.SaveIfDirty(); err != nil {
		t.Fatalf("final SaveIfDirty: %v", err)
	}
	reloaded := NewCommandHistoryStore(dir)
	entries := reloaded.DirEntries(`D:\code\proj`)
	if len(entries) != 12 {
		t.Fatalf("expected all 12 concurrent commands persisted without loss, got %d", len(entries))
	}
}

func TestCmdLineInputTrackerCursorEditAndPromptGuard(t *testing.T) {
	t.Parallel()
	tr := &CmdLineInputTracker{}
	// 1. 光标左移插入：在 ac 中间插入 b -> abc
	tr.NoteOutput([]byte("D:\\code\\agent_deck>"))
	got := tr.Feed([]byte("ac\x1b[Db\r"))
	if !reflect.DeepEqual(got, []string{"abc"}) {
		t.Fatalf("cursor middle insert = %#v, want [abc]", got)
	}
	// 2. set /p 交互回答必须被拦截（末行不是标准 CMD 提示符）
	tr.NoteOutput([]byte("Enter secret value: "))
	if gotPrompt := tr.Feed([]byte("my_private_answer\r")); len(gotPrompt) != 0 {
		t.Fatalf("set /p interactive answer must not be captured, got %#v", gotPrompt)
	}
	// 3. 按 ↑ 调出 CMD doskey 历史后失步，不记录残缺片段
	tr.NoteOutput([]byte("\r\nD:\\code\\agent_deck>"))
	if gotUp := tr.Feed([]byte("\x1b[A\r")); len(gotUp) != 0 {
		t.Fatalf("UpArrow desynced line must not emit bogus text, got %#v", gotUp)
	}
}

func TestPowerShellZeroGlobalHistoryPollution(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell runtime test")
	}
	tmp := t.TempDir()
	plan := PrepareShellIntegration("pwsh", false, "pwsh.exe", []string{"-NoLogo"}, tmp, true)
	if !plan.Injected || len(plan.TempFiles) != 1 {
		t.Fatalf("expected injected PowerShell shell integration plan: %+v", plan)
	}
	// 非交互式参数不得设置 Injected=true
	nonInter := PrepareShellIntegration("pwsh", false, "pwsh.exe", []string{"-Command", "echo hi"}, tmp, true)
	if nonInter.Injected {
		t.Fatalf("non-interactive PowerShell must have Injected=false")
	}

	scriptPath := plan.TempFiles[0]
	var shells []string
	for _, cand := range []string{"pwsh.exe", "powershell.exe"} {
		if exe, err := exec.LookPath(cand); err == nil {
			shells = append(shells, exe)
		}
	}
	for _, shellExe := range shells {
		shellName := filepath.Base(shellExe)
		t.Run(shellName, func(t *testing.T) {
			isoHist := filepath.Join(tmp, "global_"+shellName+".txt")
			if err := os.WriteFile(isoHist, []byte("echo existing_global\r\n"), 0o600); err != nil {
				t.Fatalf("write isoHist: %v", err)
			}
			seedCmds := []string{"echo seeded_window_only_1", "echo seeded_window_only_2"}
			seedPath, extraEnv, err := WriteShellHistorySeedFile(tmp, "pwsh", false, "tp-zero-"+shellName, seedCmds)
			if err != nil || seedPath == "" {
				t.Fatalf("WriteShellHistorySeedFile: %v", err)
			}

			driver := filepath.Join(tmp, "zero_pollute_"+shellName+".ps1")
			psBody := strings.Join([]string{
				"$ErrorActionPreference = 'Stop'",
				"Import-Module PSReadLine -ErrorAction Stop",
				"Set-PSReadLineOption -HistorySaveStyle SaveIncrementally -HistorySavePath '" + strings.ReplaceAll(isoHist, "'", "''") + "'",
				". '" + strings.ReplaceAll(scriptPath, "'", "''") + "'",
				"__AgentDeckWrapHistory",
				"& $global:__AgentDeckApplyHistSeed",
				"$st = (Get-PSReadLineOption).HistorySaveStyle.ToString()",
				"if ($st -ne 'SaveIncrementally') { throw ('changed save style to ' + $st) }",
				"if ((Get-PSReadLineOption).HistorySavePath -ne '" + strings.ReplaceAll(isoHist, "'", "''") + "') { throw 'changed history path' }",
			}, "\r\n")
			if err := os.WriteFile(driver, []byte(psBody), 0o600); err != nil {
				t.Fatalf("write driver: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, shellExe, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", driver)
			env := os.Environ()
			for k, v := range extraEnv {
				env = append(env, k+"="+v)
			}
			cmd.Env = env
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("%s failed: %v\n%s", shellName, runErr, string(out))
			}

			rawHist, err := os.ReadFile(isoHist)
			if err != nil {
				t.Fatalf("read isoHist: %v", err)
			}
			histText := string(rawHist)
			if strings.Contains(histText, "seeded_window_only_") {
				t.Fatalf("%s polluted isolated global history with seeded commands:\n%s", shellName, histText)
			}
			if strings.Contains(histText, "leading_space_secret") {
				t.Fatalf("%s leaked leading-space command into global history:\n%s", shellName, histText)
			}
			if !strings.Contains(histText, "echo existing_global") {
				t.Fatalf("%s lost pre-existing global history:\n%s", shellName, histText)
			}
		})
	}
}

func TestHistoryRefusesPartialAndUnverifiedLines(t *testing.T) {
	t.Parallel()
	tr := &CmdLineInputTracker{}
	if got := tr.Feed([]byte("early\r")); len(got) > 0 {
		t.Fatal(got)
	}
	long := "echo " + strings.Repeat("x", 4096)
	for _, line := range []string{long, "echo word\x1b[1;5D!\r", "echo control\x03"} {
		tr.NoteOutput([]byte("\r\nC:\\project>"))
		if got := tr.Feed([]byte(line + "\r")); len(got) > 0 {
			t.Fatal("partial CMD command")
		}
	}
	tr.NoteOutput([]byte("\r\nC:\\project>"))
	tr.Feed([]byte("set /p ANSWER=C:\\input^>\r"))
	tr.NoteOutput([]byte("\r\nC:\\input>"))
	if tr.PromptID() != 0 || len(tr.Feed([]byte("synthetic_answer\r"))) != 0 {
		t.Fatal("set /p answer captured")
	}
	tr.NoteOutput([]byte("\r\nC:\\project>"))
	tr.Feed([]byte("echo stale"))
	tr.Feed([]byte("\x1b"))
	if got := tr.Feed([]byte("echo after\r")); !reflect.DeepEqual(got, []string{"echo after"}) {
		t.Fatal(got)
	}
	tr.Reset()
	if tr.PromptID() != 0 {
		t.Fatal("stale prompt")
	}
	r := NewCommandHistoryRing(200)
	s := NewTerminalStreamSniffer(StreamCallbacks{})
	s.SetCommandHistory(r)
	s.Feed([]byte("\x1b]133;A\a\x1b]133;B\a" + long + "\r\n\x1b]133;C\a\x1b]133;D;0\a"))
	s.Feed([]byte("\x1b]633;P;HasExplicitCmd=1\a\x1b]133;A\a\x1b]133;B\a\x1b]133;C\a\x1b]633;E;echo child\a\x1b]133;D;0\a"))
	if got := r.ExportSafeCommands(2); len(got) != 0 {
		t.Fatal("partial command or nested shell accepted")
	}
	items := parseBashHistory([]byte("echo first\necho second\n#1797342923\necho third\nfourth\n"), "bash")
	if len(items) != 3 || items[0].Command != "echo third\nfourth" || items[1].Command != "echo second" {
		t.Fatalf("mixed Bash history %+v", items)
	}
}

func TestCommandHistoryRetriesCorruptStoreWithoutOverwriting(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	f := filepath.Join(d, "terminal_command_history.json")
	const broken = "{\"by_dir\":"
	if err := os.WriteFile(f, []byte(broken), 0600); err != nil {
		t.Fatal(err)
	}
	st := NewCommandHistoryStore(d)
	st.Record("D:\\dir", "cmd", CommandMark{Command: "echo new"}, false)
	if st.SaveIfDirty() == nil {
		t.Fatal("missing load error")
	}
	if raw, err := os.ReadFile(f); err != nil || string(raw) != broken {
		t.Fatal("corrupt store overwritten")
	}
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	other := NewCommandHistoryStore(d)
	other.Record("D:\\dir", "cmd", CommandMark{Command: "echo old"}, false)
	if err := other.SaveIfDirty(); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIfDirty(); err != nil {
		t.Fatal(err)
	}
	if got := NewCommandHistoryStore(d).DirEntries("D:\\dir"); len(got) != 2 || got[0].Command != "echo new" {
		t.Fatal(got)
	}
}

func TestSessionHistorySeedNeverInherited(t *testing.T) {
	env := InjectTerminalSessionEnv([]string{"Agent_Deck_Hist_Seed=C:\\keep.txt", "WSLENV=EXAMPLE:AGENT_DECK_HIST_SEED/u"}, "", "", nil)
	if strings.Contains(strings.ToUpper(strings.Join(env, ";")), "HIST_SEED") {
		t.Fatal("inherited stale history seed")
	}
}
