package termkit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPrepareShellIntegrationDisabledAndNonInteractiveUntouched(t *testing.T) {
	tmp := t.TempDir()

	cases := []struct {
		name        string
		shellFamily string
		isWSL       bool
		program     string
		args        []string
		enabled     bool
	}{
		{"disabled_pwsh", "pwsh", false, "pwsh.exe", []string{"-NoLogo"}, false},
		{"pwsh_command", "pwsh", false, "pwsh.exe", []string{"-NoLogo", "-Command", "echo hi"}, true},
		{"pwsh_short_c", "powershell", false, "powershell.exe", []string{"-c", "Get-Date"}, true},
		{"pwsh_file", "pwsh", false, "pwsh.exe", []string{"-NoLogo", "-File", "run.ps1"}, true},
		{"pwsh_encoded", "powershell", false, "powershell.exe", []string{"-EncodedCommand", "ZQBjAGgAbwA="}, true},
		{"pwsh_noninteractive", "pwsh", false, "pwsh.exe", []string{"-NonInteractive"}, true},
		{"pwsh_positional_script", "pwsh", false, "pwsh.exe", []string{"script.ps1"}, true},
		{"wsl_double_dash_cmd", "wsl", true, "wsl.exe", []string{"-d", "Ubuntu-24.04", "--cd", "/home/ssx", "--", "bash", "-lc", "claude"}, true},
		{"wsl_exec_flag", "wsl", true, "wsl.exe", []string{"-d", "Ubuntu-24.04", "-e", "htop"}, true},
		{"wsl_shutdown", "wsl", true, "wsl.exe", []string{"--shutdown"}, true},
		{"bash_dash_c", "bash", false, "bash.exe", []string{"-lc", "echo ok"}, true},
		{"bash_dash_lic", "bash", false, "bash.exe", []string{"-lic", "codex; exec bash -i"}, true},
		{"bash_script_arg", "bash", false, "bash.exe", []string{"./build.sh"}, true},
		{"cmd_shell", "cmd", false, "cmd.exe", []string{"/Q"}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := PrepareShellIntegration(tc.shellFamily, tc.isWSL, tc.program, tc.args, tmp, tc.enabled)
			if plan.Program != tc.program {
				t.Fatalf("Program = %q, want %q", plan.Program, tc.program)
			}
			if !reflect.DeepEqual(plan.Args, tc.args) {
				t.Fatalf("Args mutated: got %#v, want %#v", plan.Args, tc.args)
			}
			if len(plan.ExtraEnv) != 0 || len(plan.TempFiles) != 0 {
				t.Fatalf("expected zero injection for %s, got env=%v files=%v", tc.name, plan.ExtraEnv, plan.TempFiles)
			}
		})
	}

	// 确认临时目录完全没有写入任何初始化文件
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 files created in tempDir, got %d", len(entries))
	}
}

func TestPrepareShellIntegrationPowerShellScriptAndIdempotency(t *testing.T) {
	tmp := t.TempDir()

	plan := PrepareShellIntegration("pwsh", false, "pwsh.exe", []string{"-NoLogo"}, tmp, true)
	if plan.Program != "pwsh.exe" {
		t.Fatalf("Program = %q", plan.Program)
	}
	if len(plan.TempFiles) != 1 {
		t.Fatalf("expected 1 temp init script, got %v", plan.TempFiles)
	}
	scriptPath := plan.TempFiles[0]
	if filepath.Base(scriptPath) != shellInitPowerShellFilename {
		t.Fatalf("unexpected script filename: %q", scriptPath)
	}

	wantArgs := []string{"-NoLogo", "-NoExit", "-File", scriptPath}
	if !reflect.DeepEqual(plan.Args, wantArgs) {
		t.Fatalf("Args = %#v, want %#v", plan.Args, wantArgs)
	}
	if plan.ExtraEnv["AGENT_DECK_SHELL_INTEGRATION"] != "1" {
		t.Fatalf("missing AGENT_DECK_SHELL_INTEGRATION env: %v", plan.ExtraEnv)
	}

	// 已包含 -NoExit 时不重复追加 -NoExit
	planWithNoExit := PrepareShellIntegration("powershell", false, "powershell.exe", []string{"-NoLogo", "-NoExit"}, tmp, true)
	if !reflect.DeepEqual(planWithNoExit.Args, wantArgs) {
		t.Fatalf("Args with existing -NoExit = %#v, want %#v", planWithNoExit.Args, wantArgs)
	}

	rawBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read generated ps1: %v", err)
	}
	script := string(rawBytes)
	for _, token := range []string{
		"Function:\\prompt",
		"]133;A",
		"]133;B",
		"]133;C",
		"]133;D",
		"]9;9;",
		"function global:PSConsoleHostReadLine",
		"__AgentDeckOrigReadLine",
	} {
		if !strings.Contains(script, token) {
			t.Fatalf("generated ps1 missing required token %q", token)
		}
	}
	// 严禁触碰用户 $PROFILE
	if strings.Contains(script, "$PROFILE") {
		t.Fatalf("generated ps1 must never touch $PROFILE")
	}
	// 校验括号与大括号配平且为纯 ASCII
	if err := checkASCIIAndBalancedBraces(script); err != nil {
		t.Fatalf("generated ps1 basic syntax check failed: %v", err)
	}

	// Windows 环境下进一步使用 PowerShell 官方 AST 解析器校验零语法错误
	if runtime.GOOS == "windows" {
		if psExe, lookErr := exec.LookPath("powershell.exe"); lookErr == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			parseCmd := `$errs = $null; [void][System.Management.Automation.Language.Parser]::ParseFile('` +
				strings.ReplaceAll(scriptPath, `'`, `''`) +
				`', [ref]$null, [ref]$errs); if ($errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_.Message }; exit 1 }`
			if out, perr := exec.CommandContext(ctx, psExe, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", parseCmd).CombinedOutput(); perr != nil {
				t.Fatalf("PowerShell AST parser rejected generated script: %v\n%s", perr, string(out))
			}
		}
	}

	// 重复调用 20 次必须幂等复用同一文件，零新文件堆积且不重复覆写
	infoBefore, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}
	for i := 0; i < 20; i++ {
		again := PrepareShellIntegration("pwsh", false, "pwsh.exe", []string{"-NoLogo"}, tmp, true)
		if len(again.TempFiles) != 1 || again.TempFiles[0] != scriptPath {
			t.Fatalf("iteration %d returned different script path: %v", i, again.TempFiles)
		}
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly 1 reused script file in tempDir, got %d files", len(entries))
	}
	infoAfter, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Fatalf("idempotent call unexpectedly rewrote identical script file")
	}

	// 若磁盘脚本被损坏或过期，再次调用须原子自愈恢复
	if err := os.WriteFile(scriptPath, []byte("# corrupted"), 0o644); err != nil {
		t.Fatalf("corrupt script: %v", err)
	}
	PrepareShellIntegration("pwsh", false, "pwsh.exe", []string{"-NoLogo"}, tmp, true)
	repaired, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read repaired: %v", err)
	}
	if string(repaired) != powershellShellInitScript {
		t.Fatalf("expected stale/corrupted script to be atomically repaired")
	}
}

func TestPrepareShellIntegrationWSLAndGitBashInteractive(t *testing.T) {
	tmp := t.TempDir()

	// WSL 默认交互式会话（仅含 -d / -u / --cd）
	wslArgs := []string{"-d", "Ubuntu-24.04", "-u", "ssx", "--cd", "/home/ssx/proj"}
	wslPlan := PrepareShellIntegration("wsl", true, "wsl.exe", wslArgs, tmp, true)
	if wslPlan.Program != "wsl.exe" {
		t.Fatalf("wsl Program = %q", wslPlan.Program)
	}
	if wslPlan.ExtraEnv["AGENT_DECK_SHELL_INTEGRATION"] != "1" {
		t.Fatalf("missing AGENT_DECK_SHELL_INTEGRATION for WSL: %v", wslPlan.ExtraEnv)
	}
	if len(wslPlan.Args) != len(wslArgs)+4 {
		t.Fatalf("unexpected WSL args len: %#v", wslPlan.Args)
	}
	if !reflect.DeepEqual(wslPlan.Args[:len(wslArgs)], wslArgs) {
		t.Fatalf("WSL prefix args mutated: %#v", wslPlan.Args[:len(wslArgs)])
	}
	if wslPlan.Args[len(wslArgs)] != "-e" || wslPlan.Args[len(wslArgs)+1] != "/bin/sh" || wslPlan.Args[len(wslArgs)+2] != "-c" {
		t.Fatalf("unexpected WSL bootstrap invocation (must use -e to avoid outer shell expansion): %#v", wslPlan.Args[len(wslArgs):len(wslArgs)+3])
	}
	bootstrap := wslPlan.Args[len(wslArgs)+3]
	for _, tok := range []string{"133;A", "133;B", "133;C", "133;D", "7;file://", `exec "$ad_sh" -l`, `mv -f "$ad_zd/.zshrc.$$" "$ad_zd/.zshrc"`, `$'\e]133;A\a'`} {
		if !strings.Contains(bootstrap, tok) {
			t.Fatalf("WSL bootstrap missing required token %q", tok)
		}
	}
	if strings.Contains(bootstrap, `%{\033]133;A\007%}`) {
		t.Fatalf("WSL zsh bootstrap must not emit literal \\033 inside PROMPT")
	}

	// Git Bash 交互式会话（--login -i）
	bashPlan := PrepareShellIntegration("bash", false, `C:\Program Files\Git\bin\bash.exe`, []string{"--login", "-i"}, tmp, true)
	if len(bashPlan.TempFiles) != 1 || filepath.Base(bashPlan.TempFiles[0]) != shellInitBashFilename {
		t.Fatalf("unexpected bash temp files: %v", bashPlan.TempFiles)
	}
	if len(bashPlan.Args) != 3 || bashPlan.Args[0] != "--rcfile" || bashPlan.Args[2] != "-i" {
		t.Fatalf("unexpected bash args: %#v", bashPlan.Args)
	}
	if bashPlan.ExtraEnv["AGENT_DECK_SHELL_INTEGRATION"] != "1" {
		t.Fatalf("missing AGENT_DECK_SHELL_INTEGRATION for bash")
	}

	// Windows 实机回归：通过真实 wsl.exe -e /bin/sh -c 执行引导脚本（将最终 exec 替换为无阻塞探针），
	// 验证不会因 wsl.exe 二次展开变量导致 "$ad_sh" 变空触发 exit 126 Permission denied。
	if runtime.GOOS == "windows" {
		if wslExe, lookErr := exec.LookPath("wsl.exe"); lookErr == nil {
			realPlan := PrepareShellIntegration("wsl", true, wslExe, []string{"--cd", "/tmp"}, tmp, true)
			if len(realPlan.Args) < 5 {
				t.Fatalf("unexpected realPlan.Args: %#v", realPlan.Args)
			}
			probeArgs := append([]string(nil), realPlan.Args...)
			probeArgs[len(probeArgs)-1] = strings.ReplaceAll(
				probeArgs[len(probeArgs)-1],
				`exec "$ad_sh"`,
				`printf "PROBE_OK=%s\n" "$ad_sh"; exit 0; :`,
			)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			out, rerr := exec.CommandContext(ctx, wslExe, probeArgs...).CombinedOutput()
			if rerr != nil {
				t.Fatalf("real wsl.exe shell integration bootstrap failed: %v\n%s", rerr, string(out))
			}
			if !strings.Contains(string(out), "PROBE_OK=/") {
				t.Fatalf("expected resolved shell path in PROBE_OK, got: %q", string(out))
			}
		}
	}
}

func checkASCIIAndBalancedBraces(s string) error {
	braces := 0
	parens := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c > 0x7f {
			return os.ErrInvalid
		}
		switch c {
		case '{':
			braces++
		case '}':
			braces--
			if braces < 0 {
				return os.ErrInvalid
			}
		case '(':
			parens++
		case ')':
			parens--
			if parens < 0 {
				return os.ErrInvalid
			}
		}
	}
	if braces != 0 || parens != 0 {
		return os.ErrInvalid
	}
	return nil
}
