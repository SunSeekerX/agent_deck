package agentrpc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	envscan "agent_deck/internal/core/env"
	"github.com/BurntSushi/toml"
)

func TestDefaultModelOptions(t *testing.T) {
	t.Parallel()

	agyModels := DefaultModelOptions(HarnessAGY)
	wantAGYIDs := []string{
		"gemini-4-neon",
		"gemini-4-carbon",
		"gemini-helium",
		"gemini-4-hydrogen",
		"gemini-pro-orchestrator-neon",
		"claude-opus-5-5",
		"claude-sonnet-5-5",
	}
	wantAGYEfforts := []string{"low", "medium", "high", "xhigh"}
	if len(agyModels) != len(wantAGYIDs) {
		t.Fatalf("AGY model count = %d, want %d", len(agyModels), len(wantAGYIDs))
	}
	for i, wantID := range wantAGYIDs {
		got := agyModels[i]
		if got.ID != wantID {
			t.Errorf("AGY model[%d].ID = %q, want %q", i, got.ID, wantID)
		}
		if strings.TrimSpace(got.Name) == "" {
			t.Errorf("AGY model[%d].Name is empty", i)
		}
		if !reflect.DeepEqual(got.Efforts, wantAGYEfforts) {
			t.Errorf("AGY model[%d].Efforts = %v, want %v", i, got.Efforts, wantAGYEfforts)
		}
	}

	codexModels := DefaultModelOptions(HarnessCodex)
	wantCodexIDs := []string{
		"gpt-5.6-sol",
		"gpt-6-sol",
		"gpt-6.2-sol",
		"gpt-5.5",
	}
	wantCodexEfforts := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	if len(codexModels) != len(wantCodexIDs) {
		t.Fatalf("Codex model count = %d, want %d", len(codexModels), len(wantCodexIDs))
	}
	for i, wantID := range wantCodexIDs {
		got := codexModels[i]
		if got.ID != wantID {
			t.Errorf("Codex model[%d].ID = %q, want %q", i, got.ID, wantID)
		}
		if strings.TrimSpace(got.Name) == "" {
			t.Errorf("Codex model[%d].Name is empty", i)
		}
		if !reflect.DeepEqual(got.Efforts, wantCodexEfforts) {
			t.Errorf("Codex model[%d].Efforts = %v, want %v", i, got.Efforts, wantCodexEfforts)
		}
	}

	// Mutating returned slices must not affect subsequent calls.
	agyModels[0].Efforts[0] = "corrupted"
	agyModels[0].ID = "corrupted"
	freshAGY := DefaultModelOptions(HarnessAGY)
	if freshAGY[0].ID != "gemini-4-neon" || freshAGY[0].Efforts[0] != "low" {
		t.Fatalf("DefaultModelOptions leaked mutable backing slice: %+v", freshAGY[0])
	}

	if got := DefaultModelOptions(HarnessKind("unknown")); got != nil {
		t.Fatalf("unknown harness = %v, want nil", got)
	}
}

func TestAGYHooksInstallAndUninstallPreservesUserBundles(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	env := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows",
		HomeDir: homeDir,
	}

	agyPath := env.JoinHome(".gemini", "config", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(agyPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	originalJSON := `{
  "user-lint": {
    "PostToolUse": [
      {
        "matcher": "run_command",
        "hooks": [
          {
            "type": "command",
            "command": "./scripts/lint.sh",
            "timeout": 15
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(agyPath, []byte(originalJSON), 0o600); err != nil {
		t.Fatalf("seed hooks.json: %v", err)
	}

	exePath := `C:\Program Files\agent_deck\agent_deck.exe`
	if err := InstallHooks(env, exePath); err != nil {
		t.Fatalf("InstallHooks failed: %v", err)
	}

	// First-write backup must capture the exact pre-existing user file.
	bakBytes, err := os.ReadFile(agyPath + hookBackupSuffix)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(bakBytes) != originalJSON {
		t.Fatalf("backup mismatch:\ngot:  %q\nwant: %q", string(bakBytes), originalJSON)
	}

	raw, err := os.ReadFile(agyPath)
	if err != nil {
		t.Fatalf("read hooks.json: %v", err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("unmarshal hooks.json: %v", err)
	}
	if _, ok := root["user-lint"]; !ok {
		t.Fatalf("existing user bundle was dropped")
	}
	bundleRaw, ok := root[agyHookBundleKey]
	if !ok {
		t.Fatalf("missing %q bundle", agyHookBundleKey)
	}

	var bundle map[string]json.RawMessage
	if err := json.Unmarshal(bundleRaw, &bundle); err != nil {
		t.Fatalf("unmarshal bundle: %v", err)
	}
	if len(bundle) != 5 {
		t.Fatalf("bundle event count = %d, want 5", len(bundle))
	}

	wantPrefix := `"C:\Program Files\agent_deck\agent_deck.exe" hook antigravity `
	for _, directEv := range []string{"PreInvocation", "PostInvocation", "Stop"} {
		var handlers []agyHookHandler
		if err := json.Unmarshal(bundle[directEv], &handlers); err != nil {
			t.Fatalf("unmarshal direct event %s: %v", directEv, err)
		}
		if len(handlers) != 1 || handlers[0].Type != "command" || handlers[0].Command != wantPrefix+directEv {
			t.Fatalf("direct event %s = %+v", directEv, handlers)
		}
	}
	for _, toolEv := range []string{"PreToolUse", "PostToolUse"} {
		var groups []agyToolMatcherGroup
		if err := json.Unmarshal(bundle[toolEv], &groups); err != nil {
			t.Fatalf("unmarshal tool event %s: %v", toolEv, err)
		}
		if len(groups) != 1 || groups[0].Matcher != "*" || len(groups[0].Hooks) != 1 {
			t.Fatalf("tool event %s groups = %+v", toolEv, groups)
		}
		if groups[0].Hooks[0].Command != wantPrefix+toolEv {
			t.Fatalf("tool event %s command = %q, want %q", toolEv, groups[0].Hooks[0].Command, wantPrefix+toolEv)
		}
	}

	// Second install with a new path updates bundle without clobbering .pre_agent_deck backup.
	if err := InstallHooks(env, `D:\agent_deck\agent_deck.exe`); err != nil {
		t.Fatalf("re-install failed: %v", err)
	}
	bakAfter, err := os.ReadFile(agyPath + hookBackupSuffix)
	if err != nil {
		t.Fatalf("re-read backup: %v", err)
	}
	if string(bakAfter) != originalJSON {
		t.Fatalf("first-write backup was overwritten on second install")
	}

	// Uninstall removes ONLY agent_deck_status and preserves user-lint.
	if err := UninstallHooks(env); err != nil {
		t.Fatalf("UninstallHooks failed: %v", err)
	}
	afterUninstall, err := os.ReadFile(agyPath)
	if err != nil {
		t.Fatalf("read after uninstall: %v", err)
	}
	var rootAfter map[string]json.RawMessage
	if err := json.Unmarshal(afterUninstall, &rootAfter); err != nil {
		t.Fatalf("unmarshal after uninstall: %v", err)
	}
	if _, exists := rootAfter[agyHookBundleKey]; exists {
		t.Fatalf("%q bundle still present after uninstall", agyHookBundleKey)
	}
	if _, exists := rootAfter["user-lint"]; !exists {
		t.Fatalf("user-lint bundle missing after uninstall")
	}
}

func TestCodexHooksInstallUninstallAndConfigTOMLTrust(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	env := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows",
		HomeDir: homeDir,
	}

	codexHooksPath := env.JoinHome(".codex", "hooks.json")
	codexConfigPath := env.JoinHome(".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexHooksPath), 0o755); err != nil {
		t.Fatalf("mkdir .codex: %v", err)
	}

	initialHooks := `{
  "description": "My personal codex hooks",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "echo user-pre-tool",
            "timeout": 12
          }
        ]
      }
    ],
    "PreCompact": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "echo user-compact",
            "timeout": 5
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(codexHooksPath, []byte(initialHooks), 0o600); err != nil {
		t.Fatalf("seed codex hooks.json: %v", err)
	}

	sourcePath := resolveCodexSourcePathForEnv(codexHooksPath, env)
	userTrustKey := sourcePath + ":pre_tool_use:0:0"
	initialTOML := `# User Codex configuration comment
model = "gpt-5.6-sol"
notes = """
[hooks.state.'not-a-real-table:stop:0:0']
enabled = false
"""

[features]
# keep feature comment
memories = true

[hooks.state.` + formatTOMLTableKey(userTrustKey) + `]
enabled = true
trusted_hash = "sha256:userhash0000"

[projects.'D:\code\existing']
trust_level = "trusted"
`
	if err := os.WriteFile(codexConfigPath, []byte(initialTOML), 0o600); err != nil {
		t.Fatalf("seed codex config.toml: %v", err)
	}

	exePath := `D:\tools\agent_deck.exe`
	if err := InstallHooks(env, exePath); err != nil {
		t.Fatalf("InstallHooks failed: %v", err)
	}

	// Verify codex hooks.json has ONLY valid top-level keys ("description", "hooks").
	rawHooks, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatalf("read codex hooks.json: %v", err)
	}
	var topObj map[string]json.RawMessage
	if err := json.Unmarshal(rawHooks, &topObj); err != nil {
		t.Fatalf("unmarshal codex hooks.json: %v", err)
	}
	for k := range topObj {
		if k != "hooks" && k != "description" {
			t.Fatalf("unexpected top-level key %q in codex hooks.json", k)
		}
	}

	var hooksMap map[string][]struct {
		Matcher string                `json:"matcher,omitempty"`
		Hooks   []codexCommandHandler `json:"hooks"`
	}
	if err := json.Unmarshal(topObj["hooks"], &hooksMap); err != nil {
		t.Fatalf("unmarshal hooks map: %v", err)
	}
	if len(hooksMap["PreCompact"]) != 1 || hooksMap["PreCompact"][0].Hooks[0].Command != "echo user-compact" {
		t.Fatalf("unrelated user event PreCompact was modified: %+v", hooksMap["PreCompact"])
	}
	if len(hooksMap["PreToolUse"]) != 2 {
		t.Fatalf("PreToolUse group count = %d, want 2 (1 user + 1 agent_deck)", len(hooksMap["PreToolUse"]))
	}
	if hooksMap["PreToolUse"][0].Matcher != "Bash" || hooksMap["PreToolUse"][0].Hooks[0].Command != "echo user-pre-tool" {
		t.Fatalf("existing user PreToolUse hook was modified: %+v", hooksMap["PreToolUse"][0])
	}
	if hooksMap["PreToolUse"][1].Hooks[0].Command != `D:\tools\agent_deck.exe hook codex PreToolUse` {
		t.Fatalf("agent_deck PreToolUse hook = %+v", hooksMap["PreToolUse"][1])
	}

	// Check all 7 Codex events and Interrupt timeout <= 3.
	for _, ev := range codexHookEvents {
		groups := hooksMap[ev.Name]
		if len(groups) == 0 {
			t.Fatalf("missing codex event %s", ev.Name)
		}
		last := groups[len(groups)-1]
		if len(last.Hooks) != 1 || last.Hooks[0].Command != `D:\tools\agent_deck.exe hook codex `+ev.Name {
			t.Fatalf("codex event %s managed hook = %+v", ev.Name, last)
		}
		if ev.Name == "Interrupt" && (last.Hooks[0].Timeout <= 0 || last.Hooks[0].Timeout > 3) {
			t.Fatalf("Interrupt timeout = %d, want in [1,3]", last.Hooks[0].Timeout)
		}
	}

	// Verify config.toml is valid TOML, preserves comments & user sections, and records SHA-256 trust hashes.
	rawTOML, err := os.ReadFile(codexConfigPath)
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}
	tomlStr := string(rawTOML)
	for _, keep := range []string{
		"# User Codex configuration comment",
		"# keep feature comment",
		`[projects.'D:\code\existing']`,
		`trusted_hash = "sha256:userhash0000"`,
	} {
		if !strings.Contains(tomlStr, keep) {
			t.Fatalf("config.toml lost expected original content %q:\n%s", keep, tomlStr)
		}
	}

	var parsed struct {
		Hooks struct {
			State map[string]struct {
				Enabled     bool   `toml:"enabled"`
				TrustedHash string `toml:"trusted_hash"`
			} `toml:"state"`
		} `toml:"hooks"`
	}
	if _, err := toml.Decode(tomlStr, &parsed); err != nil {
		t.Fatalf("config.toml failed TOML parse: %v\n%s", err, tomlStr)
	}
	if parsed.Hooks.State[userTrustKey].TrustedHash != "sha256:userhash0000" {
		t.Fatalf("user hook trust state altered: %+v", parsed.Hooks.State[userTrustKey])
	}
	for _, ev := range codexHookEvents {
		groupIdx := 0
		if ev.Name == "PreToolUse" {
			groupIdx = 1 // group 0 belongs to user hook
		}
		key := fmt.Sprintf("%s:%s:%d:0", sourcePath, ev.SnakeName, groupIdx)
		st, ok := parsed.Hooks.State[key]
		if !ok {
			t.Fatalf("missing hooks.state entry %q in parsed config.toml", key)
		}
		if !st.Enabled {
			t.Errorf("hooks.state[%q].enabled = false, want true", key)
		}
		if !strings.HasPrefix(st.TrustedHash, "sha256:") || len(st.TrustedHash) != len("sha256:")+64 {
			t.Errorf("hooks.state[%q].trusted_hash = %q, want sha256:<64 hex>", key, st.TrustedHash)
		}
	}

	// Uninstall removes ONLY AgentDeck hooks and trust entries while keeping user hooks and comments.
	if err := UninstallHooks(env); err != nil {
		t.Fatalf("UninstallHooks failed: %v", err)
	}
	afterHooksBytes, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatalf("read codex hooks.json after uninstall: %v", err)
	}
	var afterTop map[string]json.RawMessage
	if err := json.Unmarshal(afterHooksBytes, &afterTop); err != nil {
		t.Fatalf("unmarshal hooks.json after uninstall: %v", err)
	}
	for k := range afterTop {
		if k != "hooks" && k != "description" {
			t.Fatalf("unexpected top-level key %q after uninstall", k)
		}
	}
	var afterHooksMap map[string][]json.RawMessage
	if err := json.Unmarshal(afterTop["hooks"], &afterHooksMap); err != nil {
		t.Fatalf("unmarshal hooks after uninstall: %v", err)
	}
	if len(afterHooksMap) != 2 || len(afterHooksMap["PreToolUse"]) != 1 || len(afterHooksMap["PreCompact"]) != 1 {
		t.Fatalf("expected only user PreToolUse and PreCompact after uninstall, got %v", afterHooksMap)
	}

	afterTOMLBytes, err := os.ReadFile(codexConfigPath)
	if err != nil {
		t.Fatalf("read config.toml after uninstall: %v", err)
	}
	var parsedAfter struct {
		Hooks struct {
			State map[string]struct {
				Enabled     bool   `toml:"enabled"`
				TrustedHash string `toml:"trusted_hash"`
			} `toml:"state"`
		} `toml:"hooks"`
	}
	if _, err := toml.Decode(string(afterTOMLBytes), &parsedAfter); err != nil {
		t.Fatalf("config.toml invalid after uninstall: %v\n%s", err, string(afterTOMLBytes))
	}
	if len(parsedAfter.Hooks.State) != 1 || parsedAfter.Hooks.State[userTrustKey].TrustedHash != "sha256:userhash0000" {
		t.Fatalf("expected only user trust entry after uninstall, got %+v", parsedAfter.Hooks.State)
	}
	if !strings.Contains(string(afterTOMLBytes), "# User Codex configuration comment") {
		t.Fatalf("comments lost after uninstall")
	}
}

func TestComputeCodexTrustedHashMatchesOfficialCodexVectors(t *testing.T) {
	t.Parallel()

	// Official frozen codex-cli 0.159.3 / 0.162.1 / 0.170.0 hooks/list trust hash vectors.
	orcaCmd := `: orca-agent-hook-form=1; if [ -n "${ORCA_PANE_KEY-}" ] && [ -n "${ORCA_AGENT_HOOK_ROOT-}" ] && [ -f "${ORCA_AGENT_HOOK_ROOT-}/agent-hooks/codex-hook.sh" ]; then /bin/sh "${ORCA_AGENT_HOOK_ROOT-}/agent-hooks/codex-hook.sh" || :; elif [ -z "${ORCA_AGENT_HOOK_ROOT-}" ] && [ -n "${ORCA_PANE_KEY-}" ] && [ -n "${ORCA_AGENT_HOOK_PORT-}" ] && [ -f "${HOME-}/.orca/agent-hooks/codex-hook.sh" ]; then /bin/sh "${HOME-}/.orca/agent-hooks/codex-hook.sh" || :; else { command -p cat 2>/dev/null || cat; } >/dev/null 2>&1 || :; fi`
	if got := computeCodexTrustedHash("interrupt", "", orcaCmd, 10, false); got != "sha256:78b430d1d7794c49e6d83a36964d4082d05ec72023ccc38244e97b8e08d054d2" {
		t.Fatalf("interrupt hash = %s, want official codex vector", got)
	}

	probeCmd := `node -e "process.exit(0)"`
	if got := computeCodexTrustedHash("session_end", "", probeCmd, 0, false); got != "sha256:9a8e5508f1534981f66caf8ad29fe27d669188ee71e2d6e3ef56d8e65390f578" {
		t.Fatalf("session_end default hash = %s", got)
	}
	if got := computeCodexTrustedHash("session_end", "other", probeCmd, 9, false); got != "sha256:b4f5513d145df2d6d400f79b73a8f6e1a4eaa96484fbe4b793e802d7906e9e02" {
		t.Fatalf("session_end matched hash = %s", got)
	}
}

func TestEnsureCodexProjectTrustedIdempotentAndPreservesComments(t *testing.T) {
	t.Parallel()

	t.Run("windows", func(t *testing.T) {
		t.Parallel()
		env := envscan.Environment{
			ID:      "windows",
			Kind:    envscan.KindWindows,
			Label:   "Windows",
			HomeDir: t.TempDir(),
		}
		cfgPath := env.JoinHome(".codex", "config.toml")
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		seed := "# Top comment\nmodel = \"gpt-5.6-sol\"\n\n# Existing double-quoted project\n[projects.\"C:\\\\code\\\\preexisting\"]\ntrust_level = \"trusted\"\n"
		if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
			t.Fatalf("write seed: %v", err)
		}

		// Already present via double-quoted header: must be a no-op.
		if err := EnsureCodexProjectTrusted(env, `c:/code/preexisting/`); err != nil {
			t.Fatalf("EnsureCodexProjectTrusted existing: %v", err)
		}
		afterExisting, _ := os.ReadFile(cfgPath)
		if string(afterExisting) != seed {
			t.Fatalf("existing double-quoted project entry caused unnecessary rewrite")
		}

		// Append new project trust entry.
		if err := EnsureCodexProjectTrusted(env, `D:\code\ssx\agent_deck`); err != nil {
			t.Fatalf("EnsureCodexProjectTrusted new: %v", err)
		}
		firstBytes, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read after first append: %v", err)
		}
		firstStr := string(firstBytes)
		if !strings.Contains(firstStr, "# Top comment") || !strings.Contains(firstStr, "# Existing double-quoted project") {
			t.Fatalf("TOML comments were not preserved:\n%s", firstStr)
		}
		if !strings.Contains(firstStr, "[projects.'D:\\code\\ssx\\agent_deck']\ntrust_level = \"trusted\"\n") {
			t.Fatalf("missing expected project trust block:\n%s", firstStr)
		}

		var doc struct {
			Projects map[string]struct {
				TrustLevel string `toml:"trust_level"`
			} `toml:"projects"`
		}
		if _, err := toml.Decode(firstStr, &doc); err != nil {
			t.Fatalf("parse updated config.toml: %v", err)
		}
		if doc.Projects[`D:\code\ssx\agent_deck`].TrustLevel != "trusted" {
			t.Fatalf("parsed trust_level = %q, want trusted", doc.Projects[`D:\code\ssx\agent_deck`].TrustLevel)
		}

		// Idempotent re-call must leave bytes identical.
		if err := EnsureCodexProjectTrusted(env, `D:\code\ssx\agent_deck\`); err != nil {
			t.Fatalf("EnsureCodexProjectTrusted second call: %v", err)
		}
		secondBytes, _ := os.ReadFile(cfgPath)
		if string(secondBytes) != firstStr {
			t.Fatalf("EnsureCodexProjectTrusted was not idempotent")
		}
	})

	t.Run("wsl_path_translation", func(t *testing.T) {
		t.Parallel()
		wslEnv := envscan.Environment{
			ID:      "wsl:Ubuntu:ssx",
			Kind:    envscan.KindWSL,
			Label:   "WSL Ubuntu",
			Distro:  "Ubuntu",
			HomeDir: t.TempDir(),
		}
		if err := EnsureCodexProjectTrusted(wslEnv, `D:\code\ssx\agent_deck`); err != nil {
			t.Fatalf("EnsureCodexProjectTrusted WSL: %v", err)
		}
		cfgPath := wslEnv.JoinHome(".codex", "config.toml")
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read wsl config.toml: %v", err)
		}
		if !strings.Contains(string(raw), "[projects.'/mnt/d/code/ssx/agent_deck']\ntrust_level = \"trusted\"\n") {
			t.Fatalf("WSL config.toml missing translated project path:\n%s", string(raw))
		}
		// Calling again with already-translated WSL path must be idempotent.
		if err := EnsureCodexProjectTrusted(wslEnv, "/mnt/d/code/ssx/agent_deck/"); err != nil {
			t.Fatalf("second WSL call: %v", err)
		}
		raw2, _ := os.ReadFile(cfgPath)
		if string(raw2) != string(raw) {
			t.Fatalf("WSL EnsureCodexProjectTrusted was not idempotent")
		}
	})
}

func TestWSLHookInstallTranslatesExePathAndInspectHookStatus(t *testing.T) {
	t.Parallel()

	winEnv := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows 11",
		HomeDir: t.TempDir(),
	}
	wslUbuntu := envscan.Environment{
		ID:      "wsl:Ubuntu:ssx",
		Kind:    envscan.KindWSL,
		Label:   "Ubuntu 24.04",
		Distro:  "Ubuntu",
		HomeDir: t.TempDir(),
	}
	wslDebian := envscan.Environment{
		ID:      "wsl:Debian:ssx",
		Kind:    envscan.KindWSL,
		Label:   "Debian 12",
		Distro:  "Debian",
		HomeDir: t.TempDir(),
	}
	envs := []envscan.Environment{winEnv, wslUbuntu, wslDebian}

	// Initially nothing is installed.
	before := InspectHookStatus(envs)
	if len(before) != 3 {
		t.Fatalf("InspectHookStatus len = %d, want 3", len(before))
	}
	for _, st := range before {
		if st.AGYInstalled || st.CodexInstalled {
			t.Fatalf("expected uninstalled initially, got %+v", st)
		}
		if st.AGYPath == "" || st.CodexPath == "" {
			t.Fatalf("expected non-empty hook paths, got %+v", st)
		}
	}

	// Install into WSL Ubuntu using a Windows executable path -> must translate to /mnt/d/...
	if err := InstallHooks(wslUbuntu, `D:\apps\agent_deck\agent_deck.exe`); err != nil {
		t.Fatalf("InstallHooks WSL Ubuntu: %v", err)
	}
	agyWSLBytes, err := os.ReadFile(wslUbuntu.JoinHome(".gemini", "config", "hooks.json"))
	if err != nil {
		t.Fatalf("read WSL AGY hooks.json: %v", err)
	}
	if !strings.Contains(string(agyWSLBytes), "/mnt/d/apps/agent_deck/agent_deck.exe hook antigravity PreInvocation") {
		t.Fatalf("WSL AGY hooks.json did not translate exe path:\n%s", string(agyWSLBytes))
	}
	codexWSLBytes, err := os.ReadFile(wslUbuntu.JoinHome(".codex", "hooks.json"))
	if err != nil {
		t.Fatalf("read WSL Codex hooks.json: %v", err)
	}
	if !strings.Contains(string(codexWSLBytes), "/mnt/d/apps/agent_deck/agent_deck.exe hook codex Interrupt") {
		t.Fatalf("WSL Codex hooks.json did not translate exe path:\n%s", string(codexWSLBytes))
	}

	mid := InspectHookStatus(envs)
	if mid[0].AGYInstalled || mid[0].CodexInstalled {
		t.Fatalf("windows should still be uninstalled: %+v", mid[0])
	}
	if !mid[1].AGYInstalled || !mid[1].CodexInstalled {
		t.Fatalf("wslUbuntu should be installed: %+v", mid[1])
	}
	if mid[2].AGYInstalled || mid[2].CodexInstalled {
		t.Fatalf("wslDebian should still be uninstalled: %+v", mid[2])
	}

	// Install into Windows too, then uninstall from WSL Ubuntu.
	if err := InstallHooks(winEnv, `D:\apps\agent_deck\agent_deck.exe`); err != nil {
		t.Fatalf("InstallHooks Windows: %v", err)
	}
	if err := UninstallHooks(wslUbuntu); err != nil {
		t.Fatalf("UninstallHooks WSL Ubuntu: %v", err)
	}

	after := InspectHookStatus(envs)
	if !after[0].AGYInstalled || !after[0].CodexInstalled {
		t.Fatalf("windows should remain installed: %+v", after[0])
	}
	if after[1].AGYInstalled || after[1].CodexInstalled {
		t.Fatalf("wslUbuntu should be uninstalled: %+v", after[1])
	}
	if after[2].AGYInstalled || after[2].CodexInstalled {
		t.Fatalf("wslDebian should remain uninstalled: %+v", after[2])
	}
}

func TestCodexHooksStrictOwnershipAndUnknownTopLevelKeys(t *testing.T) {
	t.Parallel()

	// Unit-check strict command ownership directly across quoting & edge cases.
	for _, wantMatch := range []string{
		`D:\tools\agent_deck.exe hook codex Stop`,
		`"C:\Program Files\agent_deck\agent_deck.exe" hook codex Stop`,
		`/mnt/d/apps/agent_deck/agent_deck.exe hook codex Stop`,
		`'/mnt/c/bob'\''s dir/agent_deck' hook codex Stop`,
		`agent_deck hook codex Stop`,
		`AGENT_DECK.EXE hook codex Stop`,
	} {
		if !isAgentDeckCodexHookCommand(wantMatch, "Stop") {
			t.Errorf("expected AgentDeck ownership match for %q", wantMatch)
		}
	}
	for _, wantReject := range []string{
		`mytool hook codex Stop`,
		`/usr/local/bin/mytool hook codex Stop`,
		`/opt/agent_deck/mytool hook codex Stop`,
		`/usr/bin/my_agent_deck hook codex Stop`,
		`agent_deck_other hook codex Stop`,
		`echo agent_deck hook codex Stop`,
		`agent_deck --flag hook codex Stop`,
		`agent_deck hook codex Stop --extra`,
		`agent_deck hook codex PreToolUse`,
	} {
		if isAgentDeckCodexHookCommand(wantReject, "Stop") {
			t.Errorf("unexpected AgentDeck ownership match for third-party command %q", wantReject)
		}
	}

	homeDir := t.TempDir()
	env := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows",
		HomeDir: homeDir,
	}

	codexHooksPath := env.JoinHome(".codex", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(codexHooksPath), 0o755); err != nil {
		t.Fatalf("mkdir .codex: %v", err)
	}

	// Seed third-party "mytool hook codex Stop" AND unknown top-level "custom_meta" key.
	seedHooks := `{
  "description": "Custom team hooks",
  "custom_meta": {
    "owner": "platform-team",
    "version": 7
  },
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "mytool hook codex Stop",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(codexHooksPath, []byte(seedHooks), 0o600); err != nil {
		t.Fatalf("seed codex hooks.json: %v", err)
	}

	// Third-party hooks must NOT be misidentified as AgentDeck installed.
	stBefore := InspectHookStatus([]envscan.Environment{env})
	if len(stBefore) != 1 || stBefore[0].CodexInstalled {
		t.Fatalf("third-party hooks falsely marked as installed: %+v", stBefore)
	}

	if err := InstallHooks(env, `D:\tools\agent_deck.exe`); err != nil {
		t.Fatalf("InstallHooks failed: %v", err)
	}

	// Verify both .pre_agent_deck AND timestamped .bak.<YYYYMMDD_HHMMSS> backup were created.
	if _, err := os.Stat(codexHooksPath + hookBackupSuffix); err != nil {
		t.Fatalf("missing first backup %s: %v", hookBackupSuffix, err)
	}
	entries, err := os.ReadDir(filepath.Dir(codexHooksPath))
	if err != nil {
		t.Fatalf("readdir .codex: %v", err)
	}
	foundTsBak := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "hooks.json.bak.") {
			foundTsBak = true
			bakBytes, rerr := os.ReadFile(filepath.Join(filepath.Dir(codexHooksPath), e.Name()))
			if rerr != nil || string(bakBytes) != seedHooks {
				t.Fatalf("timestamped backup %s mismatch: err=%v content=%q", e.Name(), rerr, string(bakBytes))
			}
		}
	}
	if !foundTsBak {
		t.Fatalf("expected timestamped backup hooks.json.bak.<YYYYMMDD_HHMMSS> in %s", filepath.Dir(codexHooksPath))
	}

	// Verify unknown top-level "custom_meta" AND third-party "mytool hook codex Stop" survived install.
	afterInstall, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatalf("read hooks.json after install: %v", err)
	}
	var topAfter map[string]json.RawMessage
	if err := json.Unmarshal(afterInstall, &topAfter); err != nil {
		t.Fatalf("unmarshal hooks.json after install: %v", err)
	}
	if _, ok := topAfter["custom_meta"]; !ok {
		t.Fatalf("unknown top-level key custom_meta was dropped on install: %s", string(afterInstall))
	}
	var customMeta map[string]any
	if err := json.Unmarshal(topAfter["custom_meta"], &customMeta); err != nil || customMeta["owner"] != "platform-team" || customMeta["version"] != float64(7) {
		t.Fatalf("custom_meta altered on install: %s", string(topAfter["custom_meta"]))
	}
	var hooksAfter map[string][]struct {
		Hooks []codexCommandHandler `json:"hooks"`
	}
	if err := json.Unmarshal(topAfter["hooks"], &hooksAfter); err != nil {
		t.Fatalf("unmarshal hooks after install: %v", err)
	}
	if len(hooksAfter["Stop"]) != 2 {
		t.Fatalf("Stop group count = %d, want 2 (third-party + agent_deck): %+v", len(hooksAfter["Stop"]), hooksAfter["Stop"])
	}
	if hooksAfter["Stop"][0].Hooks[0].Command != "mytool hook codex Stop" {
		t.Fatalf("third-party Stop hook altered: %+v", hooksAfter["Stop"][0])
	}
	if hooksAfter["Stop"][1].Hooks[0].Command != `D:\tools\agent_deck.exe hook codex Stop` {
		t.Fatalf("agent_deck Stop hook = %+v", hooksAfter["Stop"][1])
	}

	// Uninstall must remove ONLY agent_deck hooks while preserving "mytool hook codex Stop" and "custom_meta".
	if err := UninstallHooks(env); err != nil {
		t.Fatalf("UninstallHooks failed: %v", err)
	}
	afterUninstall, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatalf("read hooks.json after uninstall: %v", err)
	}
	var topUn map[string]json.RawMessage
	if err := json.Unmarshal(afterUninstall, &topUn); err != nil {
		t.Fatalf("unmarshal after uninstall: %v", err)
	}
	if _, ok := topUn["custom_meta"]; !ok {
		t.Fatalf("custom_meta dropped on uninstall: %s", string(afterUninstall))
	}
	var hooksUn map[string][]struct {
		Hooks []codexCommandHandler `json:"hooks"`
	}
	if err := json.Unmarshal(topUn["hooks"], &hooksUn); err != nil {
		t.Fatalf("unmarshal hooks after uninstall: %v", err)
	}
	if len(hooksUn["Stop"]) != 1 || hooksUn["Stop"][0].Hooks[0].Command != "mytool hook codex Stop" {
		t.Fatalf("third-party Stop hook not preserved on uninstall: %+v", hooksUn["Stop"])
	}
}

func TestInstallHooksCorruptedConfigTOMLRollback(t *testing.T) {
	t.Parallel()

	t.Run("preexisting_hooks_unchanged_on_corrupted_toml", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		env := envscan.Environment{
			ID:      "windows",
			Kind:    envscan.KindWindows,
			Label:   "Windows",
			HomeDir: homeDir,
		}

		agyPath := env.JoinHome(".gemini", "config", "hooks.json")
		codexHooksPath := env.JoinHome(".codex", "hooks.json")
		codexConfigPath := env.JoinHome(".codex", "config.toml")
		for _, p := range []string{agyPath, codexHooksPath, codexConfigPath} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", p, err)
			}
		}

		origAGY := `{"user-agy":{"Stop":[{"type":"command","command":"echo hi","timeout":5}]}}`
		origCodex := `{"custom_meta":{"keep":true},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"mytool hook codex Stop","timeout":5}]}]}}`
		badTOML := "[broken_table\nnot = = valid toml\n"

		if err := os.WriteFile(agyPath, []byte(origAGY), 0o600); err != nil {
			t.Fatalf("write agy: %v", err)
		}
		if err := os.WriteFile(codexHooksPath, []byte(origCodex), 0o600); err != nil {
			t.Fatalf("write codex hooks: %v", err)
		}
		if err := os.WriteFile(codexConfigPath, []byte(badTOML), 0o600); err != nil {
			t.Fatalf("write bad config.toml: %v", err)
		}

		if err := InstallHooks(env, `D:\tools\agent_deck.exe`); err == nil {
			t.Fatal("expected InstallHooks to fail on corrupted config.toml")
		}

		gotAGY, err := os.ReadFile(agyPath)
		if err != nil || string(gotAGY) != origAGY {
			t.Fatalf("AGY hooks.json was not rolled back: err=%v got=%q want=%q", err, string(gotAGY), origAGY)
		}
		gotCodex, err := os.ReadFile(codexHooksPath)
		if err != nil || string(gotCodex) != origCodex {
			t.Fatalf("Codex hooks.json was not rolled back: err=%v got=%q want=%q", err, string(gotCodex), origCodex)
		}
		gotTOML, err := os.ReadFile(codexConfigPath)
		if err != nil || string(gotTOML) != badTOML {
			t.Fatalf("config.toml altered on failed install: err=%v got=%q", err, string(gotTOML))
		}
	})

	t.Run("new_files_not_left_behind_on_corrupted_toml", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		env := envscan.Environment{
			ID:      "windows",
			Kind:    envscan.KindWindows,
			Label:   "Windows",
			HomeDir: homeDir,
		}

		codexConfigPath := env.JoinHome(".codex", "config.toml")
		if err := os.MkdirAll(filepath.Dir(codexConfigPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(codexConfigPath, []byte("[invalid = toml"), 0o600); err != nil {
			t.Fatalf("write bad toml: %v", err)
		}

		if err := InstallHooks(env, `D:\tools\agent_deck.exe`); err == nil {
			t.Fatal("expected InstallHooks to fail on corrupted config.toml")
		}
		if _, err := os.Stat(env.JoinHome(".gemini", "config", "hooks.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("AGY hooks.json must not exist after failed install, stat err=%v", err)
		}
		if _, err := os.Stat(env.JoinHome(".codex", "hooks.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Codex hooks.json must not exist after failed install, stat err=%v", err)
		}
	})

	t.Run("commit_step3_write_failure_rolls_back_step1_and_step2", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		file1 := filepath.Join(dir, "agy_hooks.json")
		file2 := filepath.Join(dir, "codex_hooks.json")
		file3 := filepath.Join(dir, "config.toml")

		orig1 := []byte(`{"orig":true}`)
		if err := os.WriteFile(file1, orig1, 0o600); err != nil {
			t.Fatalf("seed file1: %v", err)
		}
		snap1, err := captureHookFileSnapshot(file1)
		if err != nil {
			t.Fatalf("snap1: %v", err)
		}
		snap2, err := captureHookFileSnapshot(file2) // does not exist yet
		if err != nil {
			t.Fatalf("snap2: %v", err)
		}
		snap3, err := captureHookFileSnapshot(file3)
		if err != nil {
			t.Fatalf("snap3: %v", err)
		}

		ops := []hookWriteOp{
			{snap: snap1, data: []byte(`{"updated":1}`), perm: 0o600, changed: true},
			{snap: snap2, data: []byte(`{"created":2}`), perm: 0o600, changed: true},
			{snap: snap3, data: []byte(`toml = 3`), perm: 0o600, changed: true},
		}

		writeCount := 0
		err = commitHookWritesWith(ops, func(path string, data []byte, perm os.FileMode) error {
			writeCount++
			if writeCount == 3 {
				return errors.New("simulated step 3 write failure")
			}
			return atomicWriteWithBackup(path, data, perm)
		})
		if err == nil {
			t.Fatal("expected commitHookWritesWith to return step 3 error")
		}

		// File 1 (pre-existing) must be restored to exact original bytes.
		got1, rerr := os.ReadFile(file1)
		if rerr != nil || string(got1) != string(orig1) {
			t.Fatalf("file1 not rolled back: err=%v got=%q want=%q", rerr, string(got1), string(orig1))
		}
		// File 2 (newly created in step 2) must be removed on rollback.
		if _, serr := os.Stat(file2); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("file2 was not removed on rollback, stat err=%v", serr)
		}
	})
}

func TestHookFileConcurrentAccessSerialized(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	env := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows",
		HomeDir: homeDir,
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := 0; i < 6; i++ {
		i := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := InstallHooks(env, `D:\tools\agent_deck.exe`); err != nil {
				errCh <- fmt.Errorf("InstallHooks[%d]: %w", i, err)
			}
		}()
		go func() {
			defer wg.Done()
			proj := fmt.Sprintf(`D:\code\repo_%d`, i)
			if err := EnsureCodexProjectTrusted(env, proj); err != nil {
				errCh <- fmt.Errorf("EnsureCodexProjectTrusted[%d]: %w", i, err)
			}
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent hook operation failed: %v", err)
	}

	// Verify final config.toml is valid TOML and contains ALL 6 project entries + all 7 hook trust states.
	rawTOML, err := os.ReadFile(env.JoinHome(".codex", "config.toml"))
	if err != nil {
		t.Fatalf("read final config.toml: %v", err)
	}
	var doc struct {
		Projects map[string]struct {
			TrustLevel string `toml:"trust_level"`
		} `toml:"projects"`
		Hooks struct {
			State map[string]struct {
				Enabled     bool   `toml:"enabled"`
				TrustedHash string `toml:"trusted_hash"`
			} `toml:"state"`
		} `toml:"hooks"`
	}
	if _, err := toml.Decode(string(rawTOML), &doc); err != nil {
		t.Fatalf("final config.toml invalid TOML: %v\n%s", err, string(rawTOML))
	}
	for i := 0; i < 6; i++ {
		proj := fmt.Sprintf(`D:\code\repo_%d`, i)
		if doc.Projects[proj].TrustLevel != "trusted" {
			t.Errorf("lost concurrent project trust entry %q in final config.toml", proj)
		}
	}
	if len(doc.Hooks.State) != len(codexHookEvents) {
		t.Errorf("hooks.state count = %d, want %d", len(doc.Hooks.State), len(codexHookEvents))
	}
}
