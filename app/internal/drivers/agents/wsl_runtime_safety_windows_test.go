//go:build windows

package registry

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
)

func fixtureWSLPath(t *testing.T, path string) string {
	t.Helper()
	if len(path) < 3 || path[1] != ':' {
		t.Fatal("WSL fixture needs a mounted drive path")
	}
	return "/mnt/" + strings.ToLower(path[:1]) + strings.ReplaceAll(path[2:], `\`, "/")
}

func TestWSLRuntimeEnvironmentAndConcurrentVersions(t *testing.T) {
	distro := os.Getenv("AGENT_DECK_TEST_WSL_DISTRO")
	if distro == "" {
		t.Skip("set AGENT_DECK_TEST_WSL_DISTRO for isolated WSL integration")
	}
	root := t.TempDir()
	unixRoot := fixtureWSLPath(t, root)
	home := filepath.Join(root, "home")
	os.MkdirAll(home, 0700)
	rc := "case $- in *i*) ;; *) return;; esac\nuse_inactive() { export GEMINI_API_KEY=not-active; }\nexport ANTHROPIC_API_KEY=fixture-active\nexport MULTILINE='line one\nline two'\n"
	os.WriteFile(filepath.Join(home, ".bashrc"), []byte(rc), 0600)
	os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(". \"$HOME/.bashrc\"\n"), 0600)
	os.WriteFile(filepath.Join(home, ".zshrc"), []byte(rc), 0600)
	args := []string{"-d", distro, "-u", "root", "-e", "/bin/sh", "-s"}
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		script := "if [ ! -x " + shSingleQuote(shell) + " ]; then exit 77; fi\n" + "env -i HOME=" + shSingleQuote(unixRoot+"/home") + " PATH=/usr/bin:/bin /bin/sh -s <<'AD_FIXTURE_ENV'\n" + wslEnvironmentScript(shell) + "AD_FIXTURE_ENV\n"
		raw, err := runHiddenCmdInJob(context.Background(), 8*time.Second, script, "wsl.exe", args...)
		if err != nil {
			t.Fatalf("%s fixture environment: %v", shell, err)
		}
		env := parseWSLEnvSnapshot(raw)
		if env == nil || env["ANTHROPIC_API_KEY"] != "fixture-active" || env["GEMINI_API_KEY"] != "" || env["MULTILINE"] != "line one\nline two" {
			t.Fatalf("%s exported environment mismatch (values suppressed)", shell)
		}
	}
	bin := filepath.Join(root, "active")
	old := filepath.Join(root, "old")
	os.MkdirAll(bin, 0700)
	os.MkdirAll(old, 0700)
	var agents []DiscoveredAgent
	target := envscan.Environment{ID: "wsl:fixture:root", Kind: envscan.KindWSL, Distro: distro, HomeDir: home}
	for i := 0; i < 18; i++ {
		name := fmt.Sprintf("fixture_agent_%d", i)
		body := "#!/bin/sh\nsleep 0.2\necho 3.2.1\n"
		if i == 17 {
			body = "#!/bin/sh\necho 'Node.js 18.0.0 is unsupported'\nexit 1\n"
		}
		os.WriteFile(filepath.Join(bin, name), []byte(body), 0700)
		os.WriteFile(filepath.Join(old, name), []byte("#!/bin/sh\necho 1.0.0\n"), 0700)
		agents = append(agents, DiscoveredAgent{Key: name, Spec: AgentSpec{ID: "fixture", CLICommand: name}, Env: target, HasCLI: true, Installed: true, CLIPath: unixRoot + "/old/" + name})
	}
	// Windows-created DrvFS files need an executable bit in the fixture only.
	setup := "chmod +x " + shSingleQuote(unixRoot) + "/active/* " + shSingleQuote(unixRoot) + "/old/*\n"
	if _, err := runHiddenCmdInJob(context.Background(), 5*time.Second, setup, "wsl.exe", args...); err != nil {
		t.Fatal(err)
	}
	InvalidateWSLEnvCache()
	defer InvalidateWSLEnvCache()
	wslEnvCacheMu.Lock()
	wslEnvCache[target.ID+"|"+filepath.Clean(home)] = cachedWSLEnv{vars: map[string]string{"PATH": unixRoot + "/active:/usr/bin:/bin"}, fetchedAt: time.Now()}
	wslEnvCacheMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := probeWSLAgentVersionsBatch(ctx, distro, "root", agents)
	if len(got) != len(agents) {
		t.Fatalf("batch truncated: %d/%d", len(got), len(agents))
	}
	for i, ag := range agents {
		result := got[ag.Key]
		if i == 17 {
			if result.Error == "" || result.Version != "" {
				t.Errorf("failed CLI accepted: %+v", result)
			}
			continue
		}
		if result.Version != "3.2.1" || result.Error != "" {
			t.Errorf("wrong active CLI for %s: %+v", ag.Key, result)
		}
	}
}

func TestWSLNativeCommandTransport(t *testing.T) {
	distro := os.Getenv("AGENT_DECK_TEST_WSL_DISTRO")
	if distro == "" {
		t.Skip("isolated WSL fixture disabled")
	}
	for _, script := range []string{
		"printf 'WSL_FIXTURE_OK\\n'\n",
		"env -i PATH=/usr/bin:/bin /usr/bin/setsid -w /usr/bin/timeout -k 1 3 /bin/bash --noprofile --norc -ic 'printf WSL_FIXTURE_OK' </dev/null\n",
	} {
		raw, err := runHiddenCmdInJob(context.Background(), 6*time.Second, script, "wsl.exe", "-d", distro, "-u", "root", "-e", "/bin/sh", "-s")
		if err != nil || !strings.Contains(raw, "WSL_FIXTURE_OK") {
			t.Errorf("isolated transport: %v output=%q", err, raw)
		}
	}
}
