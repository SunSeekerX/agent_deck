//go:build windows

package shellcmd

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

func bootstrapPowerShell() (string, error) {
	directory, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, "WindowsPowerShell", "v1.0", "powershell.exe"), nil
}

func runScript(p payload, input string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	if p.Shell.Family == "cmd" {
		script, err := wrapCMD(p.Script, p.Prefix)
		if err != nil {
			return err
		}
		cmd = cmdCommand(p.Shell.Program, script, false)
	} else {
		cmd = exec.Command(p.Shell.Program, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(powerShellEntry(exe, input)))
	}
	cmd.Env = append(os.Environ(), "AD_COMMAND_RUNNER="+exe, "AD_COMMAND_INPUT="+input)
	return attach(cmd)
}

func cmdCommand(program, script string, delayed bool) *exec.Cmd {
	cmd := exec.Command(program)
	mode := "off"
	if delayed {
		mode = "on"
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: syscall.EscapeArg(program) + ` /d /q /s /v:` + mode + ` /c "` + script + `"`}
	return cmd
}

func runBound(_, bound []string, p payload, _ string) error {
	if len(bound) == 0 {
		return fmt.Errorf("empty command")
	}
	if p.Shell.Family == "cmd" && isCMDBuiltin(bound[0]) {
		return runCMDArgs(p.Shell.Program, bound)
	}
	if p.Shell.Family == "cmd" {
		if path, err := exec.LookPath(bound[0]); errors.Is(err, exec.ErrDot) {
			if absolute, err := filepath.Abs(path); err == nil {
				bound[0] = absolute
			}
		}
	}
	return runNative(bound)
}

func isCMDBuiltin(name string) bool {
	switch strings.ToLower(name) {
	case "echo", "cd", "chdir", "dir", "set", "copy", "move", "del", "erase", "mkdir", "md", "rmdir", "rd", "ren", "rename", "type", "pushd", "popd", "ver", "vol", "title", "exit":
		return true
	}
	return false
}

func runCMDArgs(program string, argv []string) error {
	// Delayed expansion is performed after command syntax is parsed. Expanded
	// data is not reparsed for percent variables, quotes or command separators.
	var script strings.Builder
	env := os.Environ()
	for i, arg := range argv {
		name := fmt.Sprintf("AD_BOUND_ARG_%d", i)
		if i > 0 {
			script.WriteByte(' ')
		}
		script.WriteString("!" + name + "!")
		env = append(env, name+"="+syscall.EscapeArg(arg))
	}
	cmd := cmdCommand(program, script.String(), true)
	cmd.Env = env
	return attach(cmd)
}

var npmScript = regexp.MustCompile(`(?mi)(?:"%_prog%"|node(?:\.exe)?)\s+([^\r\n]*?)"%dp0%[\\/]([^"\r\n]+\.(?:js|cjs|mjs))"\s+%\*`)
var npmNodeSetter = regexp.MustCompile(`(?mi)\bset\s+"?_prog=node(?:\.exe)?"?\s*$`)

func runNative(argv []string) error {
	if len(argv) == 0 || strings.ContainsRune(strings.Join(argv, ""), 0) {
		return fmt.Errorf("invalid command arguments")
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	args := append([]string(nil), argv[1:]...)
	if ext := strings.ToLower(filepath.Ext(path)); ext == ".cmd" || ext == ".bat" {
		// npm CLI shims forward to Node; bypass the second CMD parse of %%*.
		if data, err := os.ReadFile(path); err == nil {
			if executable, fixed, ok := batchForwarder(path, string(data)); ok {
				return runNative(append([]string{executable}, append(fixed, args...)...))
			}
			if match := npmScript.FindStringSubmatch(string(data)); len(match) == 3 && (npmNodeSetter.Match(data) || strings.HasPrefix(strings.ToLower(match[0]), "node")) && !strings.ContainsAny(match[1], "%&|<>^") {
				node := filepath.Join(filepath.Dir(path), "node.exe")
				if _, err := os.Stat(node); err != nil {
					node, err = exec.LookPath("node.exe")
					if err != nil {
						return err
					}
				}
				fixed, err := windows.DecomposeCommandLine("node " + strings.TrimSpace(match[1]))
				if err != nil {
					return err
				}
				forwarded := append(fixed[1:], filepath.Join(filepath.Dir(path), match[2]))
				return attach(exec.Command(node, append(forwarded, args...)...))
			}
		}
		for _, arg := range args {
			if strings.ContainsAny(arg, "\r\n") {
				return fmt.Errorf("batch script %s cannot receive multiline arguments; use its native executable entry point", filepath.Base(path))
			}
		}
		var words []string
		words = append(words, escapeBatchWord(path, false))
		for _, arg := range args {
			words = append(words, escapeBatchWord(arg, true))
		}
		return attach(cmdCommand(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), strings.Join(words, " "), false))
	}
	return attach(exec.Command(path, args...))
}

func batchForwarder(path, source string) (string, []string, bool) {
	var command string
	for _, line := range strings.Split(source, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "@"))
		if line == "" || strings.EqualFold(line, "echo off") || strings.EqualFold(line, "exit /b %errorlevel%") {
			continue
		}
		if command != "" || !strings.HasSuffix(line, "%*") {
			return "", nil, false
		}
		command = strings.TrimSpace(strings.TrimSuffix(line, "%*"))
	}
	if command == "" {
		return "", nil, false
	}
	command = strings.ReplaceAll(command, "%~dp0", filepath.Dir(path)+string(filepath.Separator))
	if strings.ContainsAny(command, "%&|<>^\r\n") {
		return "", nil, false
	}
	argv, err := windows.DecomposeCommandLine(command)
	if err != nil || len(argv) == 0 || !strings.EqualFold(filepath.Ext(argv[0]), ".exe") {
		return "", nil, false
	}
	return argv[0], argv[1:], true
}

func windowsArg(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range value {
		if r == '\\' {
			slashes++
			continue
		}
		if r == '"' {
			b.WriteString(strings.Repeat("\\", slashes*2+1))
			b.WriteRune(r)
		} else {
			b.WriteString(strings.Repeat("\\", slashes))
			b.WriteRune(r)
		}
		slashes = 0
	}
	b.WriteString(strings.Repeat("\\", slashes*2))
	b.WriteByte('"')
	return b.String()
}

func escapeBatchWord(value string, twice bool) string {
	// A batch forwarder adds another command parser pass before the native argv parser.
	escape := func(s string) string {
		var out strings.Builder
		for _, r := range s {
			if strings.ContainsRune("()[]%!^\"`<>&|;, *?", r) {
				out.WriteByte('^')
			}
			out.WriteRune(r)
		}
		return out.String()
	}
	s := escape(windowsArg(value))
	if twice {
		s = escape(s)
	}
	return s
}
