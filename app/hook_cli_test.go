package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadBoundedHookStdinReturnsImmediatelyOnCompleteJSONWithoutEOF(t *testing.T) {
	t.Parallel()
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	go func() {
		_, _ = io.WriteString(pw, `{"event":"PreToolUse","tool_name":"read_file"}`)
		// Deliberately keep pw open (simulating Windows AGY leaving hook stdin open).
	}()

	start := time.Now()
	got := readBoundedHookStdin(pr, 2*time.Second, 500*time.Millisecond, 3*time.Second, 64<<10)
	elapsed := time.Since(start)
	if !strings.Contains(string(got), `"PreToolUse"`) {
		t.Fatalf("unexpected hook stdin payload: %q", string(got))
	}
	if elapsed > time.Second {
		t.Fatalf("expected immediate return on valid JSON without waiting for EOF, took %v", elapsed)
	}
}

func TestHandleEarlyHookAndSkillsCLI(t *testing.T) {
	handled, code := handleEarlyHookAndSkillsCLI([]string{"skills", "get", "review_loop"})
	if !handled || code != 0 {
		t.Fatalf("expected skills get review_loop handled=true code=0, got (%v, %d)", handled, code)
	}
	handled, code = handleEarlyHookAndSkillsCLI([]string{"skills", "get", "nonexistent_topic"})
	if !handled || code == 0 {
		t.Fatalf("expected unknown skill topic non-zero exit, got (%v, %d)", handled, code)
	}
	// Ungated hook call (no AGENT_DECK_SESSION_ID) must exit 0 immediately without network I/O.
	t.Setenv("AGENT_DECK_SESSION_ID", "")
	handled, code = handleEarlyHookAndSkillsCLI([]string{"hook", "antigravity", "PreToolUse"})
	if !handled || code != 0 {
		t.Fatalf("expected ungated AGY PreToolUse hook no-op exit 0, got (%v, %d)", handled, code)
	}
}

func TestResolveHookEndpointPriority(t *testing.T) {
	root := t.TempDir()

	writeCoord := func(path, ep, tok string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		payload := `{"endpoint":"` + ep + `","token":"` + tok + `"}`
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	explicitCoord := filepath.Join(root, "explicit", "hook_endpoint.json")
	writeCoord(explicitCoord, "http://127.0.0.1:19002", "tok_coord")

	portableExeDir := filepath.Join(root, "portable_app")
	portableExe := filepath.Join(portableExeDir, "agent_deck.exe")
	portableCoord := filepath.Join(portableExeDir, "data", "hook_endpoint.json")
	writeCoord(portableCoord, "http://127.0.0.1:19003", "tok_portable")

	userCfgDir := filepath.Join(root, "user_cfg")
	defaultCoord := filepath.Join(userCfgDir, "agent_deck", "hook_endpoint.json")
	writeCoord(defaultCoord, "http://127.0.0.1:19004", "tok_default")

	mapEnv := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	exeFn := func() (string, error) { return portableExe, nil }
	cfgFn := func() (string, error) { return userCfgDir, nil }

	// 1. AGENT_DECK_HOOK_ENDPOINT (+ AGENT_DECK_HOOK_TOKEN) has highest priority.
	ep, tok := resolveHookEndpointWith(mapEnv(map[string]string{
		"AGENT_DECK_HOOK_ENDPOINT":   "http://127.0.0.1:19001",
		"AGENT_DECK_HOOK_TOKEN":      "tok_env",
		"AGENT_DECK_HOOK_COORD_FILE": explicitCoord,
	}), exeFn, cfgFn)
	if ep != "http://127.0.0.1:19001" || tok != "tok_env" {
		t.Fatalf("priority 1 (env endpoint) got (%q, %q)", ep, tok)
	}

	// 2. AGENT_DECK_HOOK_COORD_FILE wins over portable sibling and default user config dir.
	ep, tok = resolveHookEndpointWith(mapEnv(map[string]string{
		"AGENT_DECK_HOOK_COORD_FILE": explicitCoord,
	}), exeFn, cfgFn)
	if ep != "http://127.0.0.1:19002" || tok != "tok_coord" {
		t.Fatalf("priority 2 (coord file) got (%q, %q)", ep, tok)
	}

	// Also verify process-level resolveHookEndpoint() honors AGENT_DECK_HOOK_COORD_FILE.
	t.Setenv("AGENT_DECK_HOOK_ENDPOINT", "")
	t.Setenv("AGENT_DECK_HOOK_TOKEN", "")
	t.Setenv("AGENT_DECK_HOOK_COORD_FILE", explicitCoord)
	ep, tok = resolveHookEndpoint()
	if ep != "http://127.0.0.1:19002" || tok != "tok_coord" {
		t.Fatalf("resolveHookEndpoint() with AGENT_DECK_HOOK_COORD_FILE got (%q, %q)", ep, tok)
	}

	// 3. Portable sibling <exeDir>/data/hook_endpoint.json wins over default user config dir.
	ep, tok = resolveHookEndpointWith(mapEnv(nil), exeFn, cfgFn)
	if ep != "http://127.0.0.1:19003" || tok != "tok_portable" {
		t.Fatalf("priority 3 (portable sibling) got (%q, %q)", ep, tok)
	}

	// 4. Default <os.UserConfigDir()>/agent_deck/hook_endpoint.json is used when portable sibling is absent.
	nonPortableExe := func() (string, error) { return filepath.Join(root, "installed_app", "agent_deck.exe"), nil }
	ep, tok = resolveHookEndpointWith(mapEnv(nil), nonPortableExe, cfgFn)
	if ep != "http://127.0.0.1:19004" || tok != "tok_default" {
		t.Fatalf("priority 4 (default config dir) got (%q, %q)", ep, tok)
	}

	// 5. Explicit AGENT_DECK_HOOK_COORD_FILE pointing to a missing file fails closed without cross-instance fallback.
	ep, tok = resolveHookEndpointWith(mapEnv(map[string]string{
		"AGENT_DECK_HOOK_COORD_FILE": filepath.Join(root, "missing", "hook_endpoint.json"),
	}), exeFn, cfgFn)
	if ep != "" || tok != "" {
		t.Fatalf("missing explicit coord file should return empty, got (%q, %q)", ep, tok)
	}
}
