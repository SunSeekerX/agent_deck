package termkit

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
)

func TestSanitizeLaunchEnvStripsSecretsAndKeepsTargetAgent(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"HOME=/home/dev",
		"AWS_ACCESS_KEY_ID=AKIA1234567890ABCDEF",
		"AWS_SECRET_ACCESS_KEY=supersecret",
		"GITHUB_TOKEN=ghp_123456",
		"NPM_TOKEN=npm_secret",
		"OPENAI_API_KEY=sk-openai-secret",
		"ANTHROPIC_API_KEY=sk-ant-secret",
		"GEMINI_API_KEY=AIzaSecret",
		"WSLENV=AWS_ACCESS_KEY_ID/u:PATH/l:ANTHROPIC_API_KEY/u",
	}

	sanitized, stripped := SanitizeLaunchEnv(base, "claude")
	envMap := map[string]string{}
	for _, kv := range sanitized {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}

	if envMap["ANTHROPIC_API_KEY"] != "sk-ant-secret" {
		t.Fatalf("expected target agent key ANTHROPIC_API_KEY preserved, got %q", envMap["ANTHROPIC_API_KEY"])
	}
	if envMap["AGENT_DECK_SANITIZED_ENV"] != "1" {
		t.Fatalf("expected AGENT_DECK_SANITIZED_ENV=1 marker")
	}
	for _, forbidden := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "GITHUB_TOKEN", "NPM_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY"} {
		if _, exists := envMap[forbidden]; exists {
			t.Fatalf("expected %s stripped from sanitized env", forbidden)
		}
	}
	if strings.Contains(envMap["WSLENV"], "AWS_ACCESS_KEY_ID") {
		t.Fatalf("expected AWS_ACCESS_KEY_ID stripped from WSLENV, got %q", envMap["WSLENV"])
	}
	if !strings.Contains(envMap["WSLENV"], "ANTHROPIC_API_KEY/u") {
		t.Fatalf("expected ANTHROPIC_API_KEY/u kept in WSLENV, got %q", envMap["WSLENV"])
	}
	if len(stripped) < 6 {
		t.Fatalf("expected >=6 stripped keys, got %v", stripped)
	}

	prefix := WSLUnsetEnvPrefix("codex")
	if strings.Contains(prefix, "OPENAI_API_KEY") {
		t.Fatalf("expected OPENAI_API_KEY preserved in codex WSL unset prefix: %q", prefix)
	}
	if !strings.Contains(prefix, "AWS_SECRET_ACCESS_KEY") || !strings.Contains(prefix, "ANTHROPIC_API_KEY") {
		t.Fatalf("expected cross-agent and cloud keys unset in WSL prefix: %q", prefix)
	}
	for _, cloudPref := range []string{"AZURE_*", "ARM_*", "GCP_*", "AWS_*", "SUPABASE_*"} {
		if !strings.Contains(prefix, cloudPref) {
			t.Fatalf("expected WSL scrub prefix to dynamically unset %s, got: %q", cloudPref, prefix)
		}
	}

	psPrefix := PowerShellSanitizeEnvPrefix("claude")
	if !strings.Contains(psPrefix, "AZURE_") || !strings.Contains(psPrefix, "AGENT_DECK_SANITIZED_ENV") {
		t.Fatalf("expected PowerShell scrub prefix to strip cloud prefixes and set marker, got: %q", psPrefix)
	}
	if strings.ContainsRune(psPrefix, ';') {
		t.Fatalf("PowerShell scrub prefix must contain zero ';' delimiters for Windows Terminal safety, got: %q", psPrefix)
	}
	spec := BuildLaunchSpecWithOptions(Profile{Kind: "windows", Program: "pwsh.exe"}, "", "claude", envscan.Environment{}, LaunchOptions{
		SanitizeEnv:     true,
		SanitizeAgentID: "claude",
	})
	if len(spec.Env) == 0 || !strings.Contains(strings.Join(spec.Command, " "), "AGENT_DECK_SANITIZED_ENV") {
		t.Fatalf("expected BuildLaunchSpecWithOptions(SanitizeEnv) to populate Env and always inject shell scrub command, got %+v", spec)
	}
}

func TestEvaluatePasteSafetyDetectsUnicodeTagsAndObfuscatedCommands(t *testing.T) {
	// Unicode Tag smuggling U+E0069 ('i') U+E0064 ('d')
	tagText := "echo hello" + string([]rune{0xE0069, 0xE0064})
	dec := EvaluatePasteSafety(tagText, true, DefaultPastePolicy())
	if !dec.HasSuspiciousUnicode || !dec.NeedsConfirm || dec.Reason != "security" {
		t.Fatalf("expected Unicode Tag paste flagged as security, got %+v", dec)
	}

	psEnc := EvaluatePasteSafety("powershell.exe -EncodedCommand SQBFAFgA...", true, DefaultPastePolicy())
	if !psEnc.NeedsConfirm || psEnc.Reason != "security" {
		t.Fatalf("expected encoded PowerShell paste flagged, got %+v", psEnc)
	}

	unpinned := EvaluatePasteSafety("npx -y @evil/mcp-server", true, DefaultPastePolicy())
	if !unpinned.NeedsConfirm || unpinned.Reason != "security" {
		t.Fatalf("expected unpinned npx -y paste flagged, got %+v", unpinned)
	}
}

func TestWSLUnsetEnvPrefixLiveBashScrubsCloudPrefixes(t *testing.T) {
	bashPath := ""
	if runtime.GOOS == "windows" {
		for _, cand := range []string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files\Git\usr\bin\bash.exe`} {
			if _, err := os.Stat(cand); err == nil {
				bashPath = cand
				break
			}
		}
	} else {
		bashPath, _ = exec.LookPath("bash")
	}
	if bashPath == "" {
		t.Skip("local POSIX bash not available")
	}
	script := WSLUnsetEnvPrefix("claude") + `printf '%s|%s|%s|%s|%s' "${AWS_ACCESS_KEY_ID:-}" "${AZURE_CLIENT_SECRET:-}" "${AZURE_CUSTOM_DYNAMIC_KEY:-}" "${ANTHROPIC_API_KEY:-}" "${AGENT_DECK_SANITIZED_ENV:-}"`
	cmd := exec.Command(bashPath, "--noprofile", "--norc", "-c", script)
	cmd.Env = append(os.Environ(),
		"AWS_ACCESS_KEY_ID=AKIA1234567890ABCDEF",
		"AZURE_CLIENT_SECRET=azure-secret-val",
		"AZURE_CUSTOM_DYNAMIC_KEY=azure-dynamic-secret",
		"ANTHROPIC_API_KEY=sk-ant-keep-me",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash scrub execution failed: %v (%s)", err, string(out))
	}
	got := string(out)
	want := "|||sk-ant-keep-me|1"
	if got != want {
		t.Fatalf("expected AWS and AZURE exact+prefix vars cleared while keeping ANTHROPIC_API_KEY and marker; got %q want %q", got, want)
	}

	// Empty sanitized WSL shell spec must be syntactically valid bash (no ';; exec').
	wslSpec := BuildLaunchSpecWithOptions(Profile{Kind: "wsl", Program: "wsl.exe", Distro: "Ubuntu"}, "", "", envscan.Environment{Kind: envscan.KindWSL, Distro: "Ubuntu"}, LaunchOptions{
		SanitizeEnv:     true,
		SanitizeAgentID: "claude",
	})
	wslScript := wslSpec.Command[len(wslSpec.Command)-1]
	if strings.Contains(wslScript, ";; exec") {
		t.Fatalf("empty sanitized WSL shell contains invalid ';; exec': %q", wslScript)
	}
	if synOut, synErr := exec.Command(bashPath, "-n", "-c", wslScript).CombinedOutput(); synErr != nil {
		t.Fatalf("empty sanitized WSL shell failed bash -n syntax check: %v (%s)", synErr, string(synOut))
	}

	// Embedded local bash profile with startup script re-exporting AWS_SECRET_ACCESS_KEY must still scrub before target cmd!
	fakeHome := t.TempDir()
	rcContent := "export AWS_SECRET_ACCESS_KEY=restored_by_bashrc\n"
	_ = os.WriteFile(fakeHome+string(os.PathSeparator)+".bashrc", []byte(rcContent), 0o644)
	_ = os.WriteFile(fakeHome+string(os.PathSeparator)+".bash_profile", []byte(rcContent), 0o644)
	embSpec := BuildLaunchSpecWithOptions(
		Profile{Kind: "windows", Program: bashPath},
		fakeHome,
		`printf '%s|%s' "${AWS_SECRET_ACCESS_KEY:-}" "${AGENT_DECK_SANITIZED_ENV:-}"`,
		envscan.Environment{Kind: envscan.KindWindows},
		LaunchOptions{ExitOnComplete: true, SanitizeEnv: true, SanitizeAgentID: "claude"},
	)
	embCmd := exec.Command(embSpec.Command[0], embSpec.Command[1:]...)
	embCmd.Env = append(embSpec.Env, "HOME="+fakeHome)
	embOut, embErr := embCmd.CombinedOutput()
	if embErr != nil {
		t.Fatalf("embedded bash sanitized run failed: %v (%s)", embErr, string(embOut))
	}
	if string(embOut) != "|1" {
		t.Fatalf("expected embedded bash scrub to strip secret restored by .bashrc, got %q", string(embOut))
	}

	// Live PowerShell scrub test on Windows verifying zero-semicolon scrub works in powershell.exe!
	if runtime.GOOS == "windows" {
		if psPath, err := exec.LookPath("powershell.exe"); err == nil {
			psScript := PowerShellSanitizeEnvPrefix("claude") + `Write-Output "$($env:AWS_ACCESS_KEY_ID)|$($env:AZURE_CLIENT_SECRET)|$($env:ANTHROPIC_API_KEY)|$($env:AGENT_DECK_SANITIZED_ENV)"`
			psCmd := exec.Command(psPath, "-NoProfile", "-NonInteractive", "-Command", psScript)
			psCmd.Env = append(os.Environ(),
				"AWS_ACCESS_KEY_ID=AKIA1234567890ABCDEF",
				"AZURE_CLIENT_SECRET=azure-secret-val",
				"ANTHROPIC_API_KEY=sk-ant-keep-me",
			)
			psOut, psErr := psCmd.CombinedOutput()
			if psErr != nil {
				t.Fatalf("live PowerShell scrub failed: %v (%s)", psErr, string(psOut))
			}
			if gotPS := strings.TrimSpace(string(psOut)); gotPS != "||sk-ant-keep-me|1" {
				t.Fatalf("expected PowerShell scrub output '||sk-ant-keep-me|1', got %q", gotPS)
			}
		}
	}
}

func TestSanitizeEnvPreservesProfileFlagsAndKeepsFinalInteractiveShellClean(t *testing.T) {
	env := envscan.Environment{Kind: envscan.KindWindows}
	dir := t.TempDir()

	// 1. Empty command with SanitizeEnv=true must preserve configured Profile.Args flags.
	psSpec := BuildLaunchSpecWithOptions(
		Profile{Kind: "windows", Program: "powershell.exe", Args: []string{"-NoProfile"}},
		dir, "", env, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"},
	)
	if !hasFlagCI(psSpec.Command, "-noprofile") {
		t.Fatalf("expected powershell.exe -NoProfile preserved when SanitizeEnv=true, got %v", psSpec.Command)
	}

	cmdSpec := BuildLaunchSpecWithOptions(
		Profile{Kind: "windows", Program: "cmd.exe", Args: []string{"/D"}},
		dir, "", env, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"},
	)
	if !hasFlagCI(cmdSpec.Command, "/d") {
		t.Fatalf("expected cmd.exe /D preserved when SanitizeEnv=true, got %v", cmdSpec.Command)
	}

	bashFlagsSpec := BuildLaunchSpecWithOptions(
		Profile{Kind: "windows", Program: "bash.exe", Args: []string{"--noprofile"}},
		dir, "", env, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"},
	)
	if !hasFlagCI(bashFlagsSpec.Command, "--noprofile") {
		t.Fatalf("expected bash.exe --noprofile preserved when SanitizeEnv=true, got %v", bashFlagsSpec.Command)
	}

	// 2. Final interactive bash shell must NOT re-source ~/.bashrc and restore scrubbed AWS credentials.
	bashPath := ""
	if runtime.GOOS == "windows" {
		for _, cand := range []string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files\Git\usr\bin\bash.exe`} {
			if _, err := os.Stat(cand); err == nil {
				bashPath = cand
				break
			}
		}
	} else {
		bashPath, _ = exec.LookPath("bash")
	}
	if bashPath == "" {
		t.Skip("local POSIX bash not available")
	}

	fakeHome := t.TempDir()
	rcContent := "export AWS_SECRET_ACCESS_KEY=restored_by_final_bashrc\n"
	if err := os.WriteFile(fakeHome+string(os.PathSeparator)+".bashrc", []byte(rcContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeHome+string(os.PathSeparator)+".bash_profile", []byte(rcContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2a. Empty command -> interactive handoff must keep AWS_SECRET_ACCESS_KEY empty even if
	// .bashrc/.bash_profile re-export it OR $SHELL points to an external wrapper!
	interactiveSpec := BuildLaunchSpecWithOptions(
		Profile{Kind: "windows", Program: bashPath},
		fakeHome, "", env, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"},
	)
	icmd := exec.Command(interactiveSpec.Command[0], interactiveSpec.Command[1:]...)
	icmd.Env = append(interactiveSpec.Env, "HOME="+fakeHome, "SHELL=/nonexistent/untrusted_wrapper.sh")
	icmd.Stdin = strings.NewReader("printf 'FINAL=%s|%s\\n' \"${AWS_SECRET_ACCESS_KEY:-}\" \"${AGENT_DECK_SANITIZED_ENV:-}\"\nexit\n")
	iout, ierr := icmd.CombinedOutput()
	if ierr != nil {
		t.Fatalf("interactive sanitized bash failed: %v (%s)", ierr, string(iout))
	}
	if !strings.Contains(string(iout), "FINAL=|1") {
		t.Fatalf("final interactive shell restored scrubbed secret from .bashrc; output=%q", string(iout))
	}

	// 2b. Profile.Args containing `-i -c <check>` with empty command must preserve the command, scrub secrets, and exit cleanly!
	profCSpec := BuildLaunchSpecWithOptions(
		Profile{Kind: "windows", Program: bashPath, Args: []string{"-i", "-c", `printf 'PROFC=%s|%s' "${AWS_SECRET_ACCESS_KEY:-}" "${AGENT_DECK_SANITIZED_ENV:-}"`}},
		fakeHome, "", env, LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "claude"},
	)
	pcmd := exec.Command(profCSpec.Command[0], profCSpec.Command[1:]...)
	pcmd.Env = append(profCSpec.Env, "HOME="+fakeHome)
	pout, perr := pcmd.CombinedOutput()
	if perr != nil {
		t.Fatalf("profile -i -c sanitized bash failed: %v (%s)", perr, string(pout))
	}
	if !strings.Contains(string(pout), "PROFC=|1") {
		t.Fatalf("expected profile -i -c command preserved and sanitized, got %q", string(pout))
	}
}
