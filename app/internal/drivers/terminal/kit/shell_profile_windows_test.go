package termkit

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
)

func TestSanitizedProfileCombinedBashFlags(t *testing.T) {
	root := t.TempDir()
	startup := filepath.Join(root, "startup.sh")
	os.WriteFile(startup, []byte("export AWS_SECRET_ACCESS_KEY=review_marker\n"), 0600)
	t.Setenv("BASH_ENV", filepath.ToSlash(startup))
	p := Profile{ID: "bash", Program: `C:\Program Files\Git\bin\bash.exe`, Args: []string{"--noprofile", "-ec", `printf 'CLOUD=%s' "${AWS_SECRET_ACCESS_KEY:+present}"`}}
	s := BuildLaunchSpecWithOptions(p, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude", ExitOnComplete: true})
	cmd := exec.Command(s.Command[0], s.Command[1:]...)
	cmd.Env = s.Env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if string(out) != "CLOUD=" {
		t.Fatalf("combined -ec bypassed in-shell scrub: %q", out)
	}
}
func TestSanitizedProfilePowerShellFile(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "bootstrap.ps1")
	os.WriteFile(file, []byte("[CmdletBinding()]\nparam()\nWrite-Output 'BOOTSTRAP_OK'\n"), 0600)
	p := Profile{ID: "ps", Program: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, Args: []string{"-NoProfile", "-NonInteractive", "-File", file}}
	base := exec.Command(p.Program, p.Args...)
	if out, err := base.CombinedOutput(); err != nil || !strings.Contains(string(out), "BOOTSTRAP_OK") {
		t.Fatal("fixture", err, string(out))
	}
	s := BuildLaunchSpecWithOptions(p, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude", ExitOnComplete: true})
	cmd := exec.Command(s.Command[0], s.Command[1:]...)
	cmd.Env = s.Env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("working -File profile broken by generated shell flags: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "BOOTSTRAP_OK") {
		t.Fatal("original profile script lost")
	}
}

func TestSanitizedProfileCustomBashRC(t *testing.T) {
	root := t.TempDir()
	rc := filepath.Join(root, "custom.bash")
	os.WriteFile(rc, []byte("export REVIEW_RC_LOADED=yes\n"), 0600)
	p := Profile{ID: "bash", Program: `C:\Program Files\Git\bin\bash.exe`, Args: []string{"--rcfile", filepath.ToSlash(rc), "-i"}}
	s := BuildLaunchSpecWithOptions(p, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"})
	cmd := exec.Command(s.Command[0], s.Command[1:]...)
	cmd.Dir = root
	cmd.Env = append(s.Env, "HOME="+filepath.ToSlash(root), "REVIEW_RC_LOADED=")
	cmd.Stdin = strings.NewReader("printf 'RC_RESULT=%s\\n' \"${REVIEW_RC_LOADED:-missing}\"\nexit\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if !strings.Contains(string(out), "RC_RESULT=yes") {
		t.Fatalf("selected custom rcfile ignored by injected login mode: %s", out)
	}
}

func TestSanitizedBashScriptProfileStripsBashEnvSecrets(t *testing.T) {
	bashPath := ""
	for _, cand := range []string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files\Git\usr\bin\bash.exe`} {
		if _, err := os.Stat(cand); err == nil {
			bashPath = cand
			break
		}
	}
	if bashPath == "" {
		t.Skip("Git Bash not available")
	}

	root := t.TempDir()
	startup := filepath.Join(root, "startup.sh")
	if err := os.WriteFile(startup, []byte("export AWS_SECRET_ACCESS_KEY=review_marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	profileScript := filepath.Join(root, "profile.sh")
	if err := os.WriteFile(profileScript, []byte("printf 'SCRIPT=%s|%s|%s' \"$1\" \"${AWS_SECRET_ACCESS_KEY:+present}\" \"${AGENT_DECK_SANITIZED_ENV:-}\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASH_ENV", filepath.ToSlash(startup))

	p := Profile{ID: "bash-script", Program: bashPath, Args: []string{"--noprofile", filepath.ToSlash(profileScript), "hello_arg"}}
	s := BuildLaunchSpecWithOptions(p, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"})
	cmd := exec.Command(s.Command[0], s.Command[1:]...)
	cmd.Dir = root
	cmd.Env = s.Env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sanitized bash script profile failed: %v (%s)", err, string(out))
	}
	if string(out) != "SCRIPT=hello_arg||1" {
		t.Fatalf("expected sanitized script output 'SCRIPT=hello_arg||1', got %q", string(out))
	}
}

func TestSanitizedPowerShellNoExitFilePreservesScopeAndExitSemantics(t *testing.T) {
	psPath, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not in PATH")
	}
	root := t.TempDir()

	// 1. `-NoExit -File init.ps1` must preserve defined functions & variables in the interactive session.
	initFile := filepath.Join(root, "init.ps1")
	if err := os.WriteFile(initFile, []byte("[CmdletBinding()]\nparam([string]$Tag = 'init')\n$ProfileVar = 'V_' + $Tag\nfunction Get-ProfileGreeting { 'FN_' + $ProfileVar }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pNoExit := Profile{ID: "ps-init", Program: psPath, Args: []string{"-NoProfile", "-NoExit", "-File", initFile, "-Tag", "ok"}}
	sNoExit := BuildLaunchSpecWithOptions(pNoExit, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"})
	cNoExit := exec.Command(sNoExit.Command[0], sNoExit.Command[1:]...)
	cNoExit.Dir = root
	cNoExit.Env = sNoExit.Env
	cNoExit.Stdin = strings.NewReader("Write-Output \"SCOPE=$($ProfileVar)|$(Get-ProfileGreeting)|$($env:AGENT_DECK_SANITIZED_ENV)\"\nexit\n")
	outNoExit, errNoExit := cNoExit.CombinedOutput()
	if errNoExit != nil {
		t.Fatalf("sanitized -NoExit -File failed: %v (%s)", errNoExit, string(outNoExit))
	}
	if !strings.Contains(string(outNoExit), "SCOPE=V_ok|FN_V_ok|1") {
		t.Fatalf("expected -NoExit -File functions and variables preserved, got %q", string(outNoExit))
	}

	// 2. `-File` script calling failing native command (exit 7) then recovering normally must exit 0 (matching native -File).
	handledFile := filepath.Join(root, "handled.ps1")
	if err := os.WriteFile(handledFile, []byte("cmd /c exit 7\nWrite-Output 'RECOVERED_OK'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pHandled := Profile{ID: "ps-handled", Program: psPath, Args: []string{"-NoProfile", "-NonInteractive", "-File", handledFile}}
	sHandled := BuildLaunchSpecWithOptions(pHandled, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"})
	cHandled := exec.Command(sHandled.Command[0], sHandled.Command[1:]...)
	cHandled.Dir = root
	cHandled.Env = sHandled.Env
	if outH, errH := cHandled.CombinedOutput(); errH != nil || !strings.Contains(string(outH), "RECOVERED_OK") {
		t.Fatalf("expected recovered -File script to exit 0, got err=%v out=%q", errH, string(outH))
	}

	// 3. `-File` script calling explicit `exit 5` must still return exit code 5.
	explicitFile := filepath.Join(root, "explicit.ps1")
	if err := os.WriteFile(explicitFile, []byte("cmd /c exit 7\nexit 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pExplicit := Profile{ID: "ps-explicit", Program: psPath, Args: []string{"-NoProfile", "-NonInteractive", "-File", explicitFile}}
	sExplicit := BuildLaunchSpecWithOptions(pExplicit, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"})
	cExplicit := exec.Command(sExplicit.Command[0], sExplicit.Command[1:]...)
	cExplicit.Dir = root
	cExplicit.Env = sExplicit.Env
	errExp := cExplicit.Run()
	var exitErr *exec.ExitError
	if !errors.As(errExp, &exitErr) || exitErr.ExitCode() != 5 {
		t.Fatalf("expected explicit exit 5 from -File script, got err=%v", errExp)
	}
}

func TestSanitizedBashStdinPreservesArgs(t *testing.T) {
	root := t.TempDir()
	startup := filepath.Join(root, "startup.sh")
	if e := os.WriteFile(startup, []byte("export AWS_SECRET_ACCESS_KEY=synthetic_marker\n"), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("BASH_ENV", filepath.ToSlash(startup))
	for _, args := range [][]string{{"--noprofile", "-s", "first", "second"}, {"--noprofile", "-s", "--", "first", "second"}, {"--noprofile", "-s"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			p := Profile{ID: "bash", Program: `C:\Program Files\Git\bin\bash.exe`, Args: args}
			s := BuildLaunchSpecWithOptions(p, root, "", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"})
			cmd := exec.Command(s.Command[0], s.Command[1:]...)
			cmd.Env = s.Env
			cmd.Dir = root
			cmd.Stdin = strings.NewReader(`printf 'RESULT=%s|%s|%s|%s\n' "${AWS_SECRET_ACCESS_KEY:+present}" "${AGENT_DECK_SANITIZED_ENV:-}" "${1:-}" "${2:-}"` + "\nexit\n")
			out, e := cmd.CombinedOutput()
			if e != nil {
				t.Fatal(e, string(out))
			}
			want := "RESULT=|1|first|second"
			if len(args) == 2 {
				want = "RESULT=|1||"
			}
			if !strings.Contains(string(out), want) {
				t.Fatalf("stdin profile did not preserve scrub and argv: %s", out)
			}
		})
	}
}
