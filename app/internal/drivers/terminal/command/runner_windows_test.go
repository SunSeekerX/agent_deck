//go:build windows

package shellcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/charmbracelet/x/conpty"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if strings.EqualFold(filepath.Base(os.Args[0]), "node.exe") {
		_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		os.Exit(0)
	}
	if handled, code := HandleInternal(os.Args[1:]); handled {
		os.Exit(code)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--probe-signal":
			ch := make(chan os.Signal, 1)
			signal.Notify(ch, os.Interrupt)
			fmt.Println("AD_SIGNAL_READY")
			select {
			case <-ch:
			case <-time.After(10 * time.Second):
				os.Exit(4)
			}
			time.Sleep(100 * time.Millisecond)
			h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(os.Getppid()))
			alive := false
			if err == nil {
				var code uint32
				_ = windows.GetExitCodeProcess(h, &code)
				alive = code == 259
				_ = windows.CloseHandle(h)
			}
			fmt.Printf("AD_PARENT_ALIVE=%t\n", alive)
			os.Exit(0)
		case "--probe-console":
			var input, output uint32
			inErr := windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &input)
			outErr := windows.GetConsoleMode(windows.Handle(os.Stdout.Fd()), &output)
			fmt.Printf("AD_TTY_RESULT input=%t output=%t arg=%s\n", inErr == nil, outErr == nil, os.Args[2])
			os.Exit(0)
		case "--probe-stdin":
			data, _ := io.ReadAll(os.Stdin)
			_ = json.NewEncoder(os.Stdout).Encode([]string{strings.TrimRight(string(data), "\r\n")})
			os.Exit(0)
		case "--probe-argv":
			_ = json.NewEncoder(os.Stdout).Encode(os.Args[2:])
			os.Exit(0)
		case "--probe-env":
			_ = json.NewEncoder(os.Stdout).Encode([]string{os.Getenv(os.Args[2])})
			os.Exit(0)
		case "--probe-fail":
			os.Exit(7)
		}
	}
	os.Exit(m.Run())
}

func probeCommand(t *testing.T, shell Shell, template string, values map[string]string) ([]string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	line, err := Prepare(Input{Template: template, Values: values, Shell: shell}, exe, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var c *exec.Cmd
	if shell.Family == "cmd" {
		original := cmdCommand(shell.Program, line, false)
		c = exec.CommandContext(ctx, shell.Program)
		c.SysProcAttr = original.SysProcAttr
	} else if shell.Family == "bash" {
		c = exec.CommandContext(ctx, shell.Program, "--noprofile", "--norc", "-c", line)
	} else {
		c = exec.CommandContext(ctx, shell.Program, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(line))
	}
	c.Dir = t.TempDir()
	c.WaitDelay = 2 * time.Second
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", shell.Family, err, out)
	}
	var got []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &got); err != nil {
		t.Fatalf("unexpected command output: %q (%v)", out, err)
	}
	return got, line
}

func TestBoundWindowsParametersRemainLiteral(t *testing.T) {
	exe, _ := os.Executable()
	t.Setenv("AD_TEST_VALUE", `x" & echo INJECTION & rem "`)
	shells := []Shell{
		{Family: "cmd", Program: filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")},
		{Family: "powershell", Program: filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")},
		{Family: "pwsh", Program: `C:\Program Files\PowerShell\7\pwsh.exe`},
	}
	values := []string{`hello "world"`, `a" & echo INJECTION & "b`, `%AD_TEST_VALUE%`, `$(Write-Output INJECTION) $env:AD_TEST_VALUE`, "line1\nline2\r\nline3", `C:\path with space\`, "", "文字 ‘quoted’ \"payload\"", `!AD_TEST_VALUE! ^ & | < >`}
	for _, s := range shells {
		t.Run(s.Family, func(t *testing.T) {
			for i, v := range values {
				t.Run(fmt.Sprint(i), func(t *testing.T) {
					prefix := `"` + exe + `"`
					if s.Family != "cmd" {
						prefix = "& " + psLiteral(exe)
					}
					got, line := probeCommand(t, s, prefix+` --probe-argv "{{value}}"`, map[string]string{"value": v})
					if len(got) != 1 || got[0] != v {
						t.Fatalf("argument changed: got=%q want=%q", got, v)
					}
					if v != "" && strings.Contains(line, v) {
						t.Fatalf("parameter data leaked into shell source")
					}
				})
			}
		})
	}
}

func TestBoundPowerShellPathAndEmbeddedParameters(t *testing.T) {
	exe, _ := os.Executable()
	for _, family := range []string{"powershell", "pwsh"} {
		program := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if family == "pwsh" {
			program = `C:\Program Files\PowerShell\7\pwsh.exe`
		}
		value := `$(Write-Output INJECTION) "quoted"`
		got, _ := probeCommand(t, Shell{family, program}, "& "+psLiteral(exe)+` --probe-argv "C:\repo\" "prefix {{value}} suffix" key={{value}}`, map[string]string{"value": value})
		want := []string{`C:\repo\`, "prefix " + value + " suffix", "key=" + value}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: got=%q want=%q", family, got, want)
		}
	}
}

func TestPOSIXAssignmentAndQuotedParameters(t *testing.T) {
	exe, _ := os.Executable()
	exe = filepath.ToSlash(exe)
	s := Shell{Family: "bash", Program: `C:\Program Files\Git\bin\bash.exe`}
	value := "line1\n$(echo INJECTION) it's \"quoted\""
	for _, part := range []string{`"{{value}}"`, `'{{value}}'`, `{{value}}`} {
		got, _ := probeCommand(t, s, "'"+exe+"' --probe-argv "+part, map[string]string{"value": value})
		if len(got) != 1 || got[0] != value {
			t.Fatalf("%s: %q", part, got)
		}
	}
	got, _ := probeCommand(t, s, "AD_BOUND_ENV={{value}} '"+exe+"' --probe-env AD_BOUND_ENV", map[string]string{"value": value})
	if len(got) != 1 || got[0] != value {
		t.Fatalf("assignment changed: %q", got)
	}
}

func TestBoundWindowsConditionalCommands(t *testing.T) {
	exe, _ := os.Executable()
	for _, s := range []Shell{{"cmd", filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")}, {"pwsh", `C:\Program Files\PowerShell\7\pwsh.exe`}} {
		prefix := `"` + exe + `"`
		if s.Family == "pwsh" {
			prefix = "& " + psLiteral(exe)
		}
		line, err := Prepare(Input{Template: prefix + ` --probe-fail "{{v}}" && ` + prefix + ` --probe-argv SHOULD_NOT_RUN`, Values: map[string]string{"v": "test"}, Shell: s}, exe, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var cmd *exec.Cmd
		if s.Family == "cmd" {
			cmd = cmdCommand(s.Program, line, false)
		} else {
			cmd = exec.Command(s.Program, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(line))
		}
		out, err := cmd.CombinedOutput()
		if err == nil || strings.Contains(string(out), "SHOULD_NOT_RUN") {
			t.Fatalf("%s lost failure semantics: %v %s", s.Family, err, out)
		}
	}
}

func TestBoundBatchForwarding(t *testing.T) {
	exe, _ := os.Executable()
	file := filepath.Join(t.TempDir(), "forward.cmd")
	if err := os.WriteFile(file, []byte("@echo off\r\n\""+exe+"\" --probe-argv %*\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AD_TEST_VALUE", "EXPANDED")
	for _, value := range []string{`a" & echo INJECTION & "b %AD_TEST_VALUE%`, "line1\nline2", "", `C:\quoted path\`} {
		got, _ := probeCommand(t, Shell{"cmd", filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")}, `"`+file+`" "{{v}}"`, map[string]string{"v": value})
		if len(got) != 1 || got[0] != value {
			t.Fatalf("batch forwarding changed argument: %q", got)
		}
	}
}

func TestBoundCMDControlFlow(t *testing.T) {
	exe, _ := os.Executable()
	shell := Shell{"cmd", filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")}
	command := `"` + exe + `" --probe-argv "prefix {{v}} suffix"`
	value := `$(ignored) %AD_TEST_VALUE% " & echo INJECTION & " !unused!`
	t.Setenv("AD_TEST_VALUE", "EXPANDED")
	for _, script := range []string{"if 1==1 " + command, "for %x in (once) do " + command, "(" + command + ")", "call " + command} {
		got, _ := probeCommand(t, shell, script, map[string]string{"v": value})
		if len(got) != 1 || got[0] != "prefix "+value+" suffix" {
			t.Fatalf("control flow changed data: %q", got)
		}
	}
}

func TestPowerShellNamedArgumentsAndPipeline(t *testing.T) {
	exe, _ := os.Executable()
	for _, s := range []Shell{{"powershell", filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")}, {"pwsh", `C:\Program Files\PowerShell\7\pwsh.exe`}} {
		value := `-NoEnumerate "quoted" $(Write-Output INJECTION)`
		got, _ := probeCommand(t, s, `Write-Output -InputObject "{{v}}" | & `+psLiteral(exe)+` --probe-stdin`, map[string]string{"v": value})
		if len(got) != 1 || got[0] != value {
			t.Fatalf("named parameter or pipeline changed: %q", got)
		}
	}
}

func TestPowerShellKeepsCallerFunctionAndTerminal(t *testing.T) {
	exe, _ := os.Executable()
	shell := Shell{"powershell", filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")}
	value := `keep "quotes" $(not-code)`
	line, err := Prepare(Input{Template: `LocalEcho -Value "{{v}}"`, Values: map[string]string{"v": value}, Shell: shell}, exe, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := `$ProgressPreference='SilentlyContinue'; function LocalEcho { param($Value) ConvertTo-Json -InputObject @($Value) -Compress }; ` + line + `; [Console]::Error.WriteLine('PARENT_ALIVE')`
	cmd := exec.Command(shell.Program, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(script))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if !strings.Contains(string(out), "PARENT_ALIVE") {
		t.Fatalf("parent shell exited: %s", out)
	}
	var got []string
	data := strings.TrimSpace(strings.ReplaceAll(string(out), "PARENT_ALIVE", ""))
	if err := json.Unmarshal([]byte(data), &got); err != nil || len(got) != 1 || got[0] != value {
		t.Fatalf("caller function changed: %q %v", out, err)
	}
}

func TestCMDInputPathIsData(t *testing.T) {
	exe, _ := os.Executable()
	shell := Shell{"cmd", filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")}
	dir := filepath.Join(t.TempDir(), "quoted’s & input")
	line, err := Prepare(Input{Template: `"` + exe + `" --probe-argv "{{v}}"`, Values: map[string]string{"v": "literal"}, Shell: shell}, exe, dir)
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmdCommand(shell.Program, line, false).CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	var args []string
	if err := json.Unmarshal(out, &args); err != nil || len(args) != 1 || args[0] != "literal" {
		t.Fatalf("path was parsed as code: %q %v", out, err)
	}
}

func TestConsoleWorkerPreservesConPTY(t *testing.T) {
	worker := os.Getenv("AD_REAL_COMMAND_RUNNER")
	if worker == "" {
		t.Skip("requires built console worker")
	}
	exe, _ := os.Executable()
	for _, family := range []string{"cmd", "powershell", "pwsh"} {
		t.Run(family, func(t *testing.T) {
			program := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
			prefix := `"` + exe + `"`
			if family != "cmd" {
				prefix = "& " + psLiteral(exe)
				program = filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
				if family == "pwsh" {
					program = `C:\Program Files\PowerShell\7\pwsh.exe`
				}
			}
			line, err := Prepare(Input{Template: prefix + ` --probe-console "{{v}}"`, Values: map[string]string{"v": "TTY_LITERAL"}, Shell: Shell{family, program}}, worker, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			args := []string{program, "/d", "/q", "/k", line}
			if family != "cmd" {
				args = []string{program, "-NoProfile", "-NoLogo", "-NoExit", "-EncodedCommand", encodePS(line)}
			}
			cp, err := conpty.New(160, 40, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, handle, err := cp.Spawn(program, args, &syscall.ProcAttr{Dir: t.TempDir(), Env: os.Environ()})
			if err != nil {
				_ = cp.Close()
				t.Fatal(err)
			}
			defer windows.CloseHandle(windows.Handle(handle))
			defer func() { _ = windows.TerminateProcess(windows.Handle(handle), 0); _ = cp.Close() }()
			done := make(chan string, 1)
			go func() {
				var b strings.Builder
				buf := make([]byte, 4096)
				for {
					n, err := cp.Read(buf)
					b.Write(buf[:n])
					if strings.Contains(b.String(), "arg=TTY_LITERAL") || err != nil {
						done <- b.String()
						return
					}
				}
			}()
			select {
			case text := <-done:
				if !strings.Contains(text, "input=true output=true arg=TTY_LITERAL") {
					t.Fatalf("terminal handles lost: %q", text)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("no terminal result")
			}
		})
	}
}

func TestConsoleWorkerWaitsForInterruptedApplication(t *testing.T) {
	worker := os.Getenv("AD_REAL_COMMAND_RUNNER")
	if worker == "" {
		t.Skip("requires built console worker")
	}
	exe, _ := os.Executable()
	program := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	line, err := Prepare(Input{Template: `"` + exe + `" --probe-signal "{{v}}"`, Values: map[string]string{"v": "signal"}, Shell: Shell{"cmd", program}}, worker, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cp, err := conpty.New(160, 40, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, handle, err := cp.Spawn(program, []string{program, "/d", "/q", "/k", line}, &syscall.ProcAttr{Dir: t.TempDir(), Env: os.Environ()})
	if err != nil {
		_ = cp.Close()
		t.Fatal(err)
	}
	defer windows.CloseHandle(windows.Handle(handle))
	defer func() { _ = windows.TerminateProcess(windows.Handle(handle), 0); _ = cp.Close() }()
	ready := make(chan struct{})
	done := make(chan string, 1)
	go func() {
		var b strings.Builder
		sent := false
		buf := make([]byte, 4096)
		for {
			n, e := cp.Read(buf)
			b.Write(buf[:n])
			s := b.String()
			if !sent && strings.Contains(s, "AD_SIGNAL_READY") {
				sent = true
				close(ready)
			}
			if strings.Contains(s, "AD_PARENT_ALIVE=") || e != nil {
				done <- s
				return
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(15 * time.Second):
		t.Fatal("signal probe did not start")
	}
	_, _ = cp.Write([]byte{3})
	select {
	case s := <-done:
		if !strings.Contains(s, "AD_PARENT_ALIVE=true") {
			t.Fatalf("worker exited before application: %q", s)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("signal probe timed out")
	}
}

func TestNPMShimKeepsInterpreterFlagsAndLiteralArguments(t *testing.T) {
	exe, _ := os.Executable()
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "node.exe"), data, 0700); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "agent.cmd")
	body := "@echo off\r\nset \"_prog=node\"\r\n\"%_prog%\" --enable-source-maps \"%dp0%\\cli.js\" %*\r\n"
	if err := os.WriteFile(shim, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	value := "first\nsecond \"quoted\" %AD_TEST_VALUE%"
	got, _ := probeCommand(t, Shell{"cmd", filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")}, `"`+shim+`" "{{v}}"`, map[string]string{"v": value})
	if len(got) != 3 || got[0] != "--enable-source-maps" || got[1] != filepath.Join(dir, "cli.js") || got[2] != value {
		t.Fatalf("shim changed flags or values: %q", got)
	}
}
