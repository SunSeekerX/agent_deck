package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
)

func TestLookupAutoCompactSpec(t *testing.T) {
	cases := []struct {
		id         string
		wantOK     bool
		wantKey    string
		wantStore  contract.AutoCompactStorageKind
		wantFormat string
		wantRecVal string
		minPresets int
	}{
		{"antigravity_cli", true, "AGY_CLI_AUTO_COMPACT_OVERRIDE", contract.AutoCompactStorageEnv, "agy_override", "650K", 4},
		{"claude", true, "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", contract.AutoCompactStorageConfigFile, "percent_int", "80", 4},
		{"codex", true, "model_auto_compact_token_limit", contract.AutoCompactStorageConfigFile, "tokens_int", "180000", 4},
		{"codex_desktop", true, "model_auto_compact_token_limit", contract.AutoCompactStorageConfigFile, "tokens_int", "180000", 4},
		{"cursor", false, "", "", "", "", 0},
	}
	for _, tc := range cases {
		spec, ok := LookupAutoCompactSpec(tc.id)
		if ok != tc.wantOK {
			t.Fatalf("LookupAutoCompactSpec(%q) ok=%v, want %v", tc.id, ok, tc.wantOK)
		}
		if !tc.wantOK {
			continue
		}
		if spec.KeyName != tc.wantKey || spec.StorageKind != tc.wantStore || spec.FormatKind != tc.wantFormat {
			t.Fatalf("LookupAutoCompactSpec(%q) = %+v", tc.id, spec)
		}
		if spec.NoteKey == "" {
			t.Fatalf("LookupAutoCompactSpec(%q) missing NoteKey", tc.id)
		}
		if len(spec.Presets) < tc.minPresets {
			t.Fatalf("LookupAutoCompactSpec(%q) presets=%d, want >=%d", tc.id, len(spec.Presets), tc.minPresets)
		}
		recVal := ""
		for _, pre := range spec.Presets {
			if pre.Recommended {
				recVal = pre.Value
			}
			if _, err := NormalizeAutoCompactValue(spec, pre.Value); err != nil {
				t.Fatalf("preset %q (%q) for %s failed validation: %v", pre.ID, pre.Value, tc.id, err)
			}
		}
		if recVal != tc.wantRecVal {
			t.Fatalf("LookupAutoCompactSpec(%q) recommended=%q, want %q", tc.id, recVal, tc.wantRecVal)
		}
	}
}

func TestNormalizeAutoCompactValueAndWarnings(t *testing.T) {
	agySpec, _ := LookupAutoCompactSpec("antigravity_cli")
	for _, tc := range []struct {
		in    string
		want  string
		cliff bool
	}{
		{"", "", false},
		{"650k", "650K", false},
		{" 650K ", "650K", false},
		{"720K", "720K", false},
		{"750K", "750K", true},
		{"800000", "800000", true},
		{"65%", "65%", false},
		{"71%", "71%", false}, // 744,489 < 750,000
		{"72%", "72%", true},  // 754,975 >= 750,000
		{"74%", "74%", true},  // 775,946 >= 750,000
		{"75%", "75%", true},
		{"1M", "1M", true},
	} {
		got, err := NormalizeAutoCompactValue(agySpec, tc.in)
		if err != nil {
			t.Fatalf("agy Normalize(%q) unexpected err: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("agy Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if cliff := AutoCompactCacheCliffWarning(agySpec, tc.in); cliff != tc.cliff {
			t.Fatalf("agy CliffWarning(%q) = %v, want %v", tc.in, cliff, tc.cliff)
		}
	}
	for _, bad := range []string{"0", "100", "2M", "0%", "100%", "abc", "-50K"} {
		if _, err := NormalizeAutoCompactValue(agySpec, bad); err == nil {
			t.Fatalf("agy Normalize(%q) expected error", bad)
		}
	}

	claudeSpec, _ := LookupAutoCompactSpec("claude")
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{"80", "80"},
		{"80%", "80"},
		{" 65% ", "65"},
		{"100", "100"},
	} {
		got, err := NormalizeAutoCompactValue(claudeSpec, tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("claude Normalize(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"0", "101", "80K", "abc"} {
		if _, err := NormalizeAutoCompactValue(claudeSpec, bad); err == nil {
			t.Fatalf("claude Normalize(%q) expected error", bad)
		}
	}

	codexSpec, _ := LookupAutoCompactSpec("codex")
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{"180000", "180000"},
		{"180k", "180000"},
		{"0.3M", "300000"},
	} {
		got, err := NormalizeAutoCompactValue(codexSpec, tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("codex Normalize(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"999", "3000000", "80%", "abc"} {
		if _, err := NormalizeAutoCompactValue(codexSpec, bad); err == nil {
			t.Fatalf("codex Normalize(%q) expected error", bad)
		}
	}

	if !AutoCompactPresetMatches(agySpec, "650k", "650K") {
		t.Fatal("expected case-insensitive AGY preset match")
	}
	if !AutoCompactPresetMatches(codexSpec, "180K", "180000") {
		t.Fatal("expected normalized Codex preset match")
	}
	if !AutoCompactPresetMatches(claudeSpec, "80%", "80") {
		t.Fatal("expected normalized Claude preset match")
	}
}

func TestAutoCompactShellSafetyAndLoginShellDetection(t *testing.T) {
	const key = "AGY_CLI_AUTO_COMPACT_OVERRIDE"
	mockShellSyntax(t)

	t.Run("PreservesMultiVarExportConditionalAndHeredoc", func(t *testing.T) {
		src := strings.Join([]string{
			`export PATH="$HOME/bin:$PATH"`,
			`export AGY_CLI_AUTO_COMPACT_OVERRIDE=650K OTHER_VAR=123`,
			`if [ "$ENV" = "dev" ]; then`,
			`    export AGY_CLI_AUTO_COMPACT_OVERRIDE=512K`,
			`fi`,
			`cat <<'EOF'`,
			`export AGY_CLI_AUTO_COMPACT_OVERRIDE=999K`,
			`EOF`,
			`AGY_CLI_AUTO_COMPACT_OVERRIDE=300K`,
			`AGY_CLI_AUTO_COMPACT_OVERRIDE=400K agy --version`,
			`read x <<< "hello"`,
			``,
		}, "\n")

		// Later assignments retain the export attribute.
		got, ok := parseShellExportVar(src, key)
		if !ok || got != "300K" {
			t.Fatalf("parseShellExportVar = (%q, %v), want (300K, true)", got, ok)
		}

		// Setting 720K preserves ALL existing lines untouched and appends a top-level managed block
		patched, err := patchShellExportVarChecked(".zshrc", src, key, "720K")
		if err != nil {
			t.Fatalf("patch set failed: %v", err)
		}
		for _, mustKeep := range []string{
			`export AGY_CLI_AUTO_COMPACT_OVERRIDE=650K OTHER_VAR=123`,
			`    export AGY_CLI_AUTO_COMPACT_OVERRIDE=512K`,
			`export AGY_CLI_AUTO_COMPACT_OVERRIDE=999K`,
			`AGY_CLI_AUTO_COMPACT_OVERRIDE=300K`,
			`AGY_CLI_AUTO_COMPACT_OVERRIDE=400K agy --version`,
			managedBlockBegin(key),
			`export AGY_CLI_AUTO_COMPACT_OVERRIDE="720K"`,
			managedBlockEnd(key),
		} {
			if !strings.Contains(patched, mustKeep) {
				t.Fatalf("patched script missing %q:\n%s", mustKeep, patched)
			}
		}
		// Top-level read now sees the overriding managed block value 720K
		if got2, ok2 := parseShellExportVar(patched, key); !ok2 || got2 != "720K" {
			t.Fatalf("parseShellExportVar(patched) = (%q, %v), want (720K, true)", got2, ok2)
		}

		// Clearing refuses to corrupt multi-var / conditional exports
		if _, err := patchShellExportVarChecked(".zshrc", patched, key, ""); err == nil {
			t.Fatal("expected clear to refuse corrupting multi-var/conditional shell exports")
		}
	})

	t.Run("HeredocAndUnexportedOnlyAllowsCleanClear", func(t *testing.T) {
		src := strings.Join([]string{
			`cat <<EOF`,
			`export AGY_CLI_AUTO_COMPACT_OVERRIDE=999K`,
			`EOF`,
			`AGY_CLI_AUTO_COMPACT_OVERRIDE=300K`,
			managedBlockBegin(key),
			`export AGY_CLI_AUTO_COMPACT_OVERRIDE="650K"`,
			managedBlockEnd(key),
			``,
		}, "\n")
		patched, err := patchShellExportVarChecked(".bashrc", src, key, "")
		if err != nil {
			t.Fatalf("clear failed unexpectedly: %v", err)
		}
		if !strings.Contains(patched, "export AGY_CLI_AUTO_COMPACT_OVERRIDE=999K") || !strings.Contains(patched, "AGY_CLI_AUTO_COMPACT_OVERRIDE=300K") {
			t.Fatalf("clear modified heredoc or unexported line:\n%s", patched)
		}
		if strings.Contains(patched, managedBlockBegin(key)) || strings.Contains(patched, `"650K"`) {
			t.Fatalf("clear did not remove managed block:\n%s", patched)
		}
	})

	t.Run("SyntaxCheckFailureAbortsWrite", func(t *testing.T) {
		home := shellFixture(t, "bash")
		snapDir := filepath.Join(t.TempDir(), "snaps")
		bashrc := filepath.Join(home, ".bashrc")
		orig := "export FOO=1\n"
		if err := os.WriteFile(bashrc, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
		restoreSyntax := setAutoCompactSyntaxCheckHookForTest(func(_ envscan.Environment, _, _, _ string) error {
			return errors.New("simulated syntax error")
		})
		defer restoreSyntax()

		env := envscan.Environment{ID: "wsl:Ubuntu", Kind: envscan.KindWSL, HomeDir: home}
		if _, err := saveTestThreshold(env, "antigravity_cli", key, "650K", snapDir, 5); err == nil {
			t.Fatal("expected syntax check error to abort write")
		}
		after, _ := os.ReadFile(bashrc)
		if string(after) != orig {
			t.Fatalf(".bashrc modified despite syntax check failure: %q", string(after))
		}
	})

	t.Run("RespectsPasswdLoginShellForBashAndZsh", func(t *testing.T) {
		// Bash user with stale .zshrc -> reads .bashrc (650K) instead of stale .zshrc (720K)
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		aliceHome := filepath.Join(root, "home", "alice")
		bobHome := filepath.Join(root, "home", "bob")
		if err := os.MkdirAll(aliceHome, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bobHome, 0o755); err != nil {
			t.Fatal(err)
		}
		passwd := "alice:x:1000:1000::/home/alice:/bin/bash\nbob:x:1001:1001::/home/bob:/usr/bin/zsh\n"
		if err := os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte(passwd), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(aliceHome, ".zshrc"), []byte("export AGY_CLI_AUTO_COMPACT_OVERRIDE=\"720K\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(aliceHome, ".bashrc"), []byte("export AGY_CLI_AUTO_COMPACT_OVERRIDE=\"650K\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		aliceEnv := envscan.Environment{ID: "wsl:Ubuntu", Kind: envscan.KindWSL, HomeDir: aliceHome}
		got, err := ReadAutoCompactEnvChecked(aliceEnv, key)
		if err != nil || got != "650K" {
			t.Fatalf("bash user ReadAutoCompactEnvChecked = (%q, %v), want (650K, nil)", got, err)
		}

		// Zsh user with only .bashrc existing -> setting 650K creates .zshrc AND updates .bashrc
		if err := os.WriteFile(filepath.Join(bobHome, ".bashrc"), []byte("# bob bashrc\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		bobEnv := envscan.Environment{ID: "wsl:Ubuntu", Kind: envscan.KindWSL, HomeDir: bobHome}
		snapDir := filepath.Join(t.TempDir(), "snaps")
		res, err := saveTestThreshold(bobEnv, "antigravity_cli", key, "650K", snapDir, 5)
		if err != nil {
			t.Fatalf("zsh user write failed: %v", err)
		}
		if len(res.WrittenPaths) != 2 || filepath.Base(res.WrittenPaths[0]) != ".zprofile" || filepath.Base(res.WrittenPaths[1]) != ".zshrc" {
			t.Fatalf("expected login and interactive entry points written for zsh user, got %v", res.WrittenPaths)
		}
		if _, err := os.Stat(filepath.Join(bobHome, ".zshrc")); err != nil {
			t.Fatalf("expected .zshrc to be created for zsh user: %v", err)
		}
		if gotBob, err := ReadAutoCompactEnvChecked(bobEnv, key); err != nil || gotBob != "650K" {
			t.Fatalf("zsh user ReadAutoCompactEnvChecked = (%q, %v), want (650K, nil)", gotBob, err)
		}
	})
}

func TestAutoCompactEnvAtomicitySnapshotRollbackAndConflict(t *testing.T) {
	const key = "AGY_CLI_AUTO_COMPACT_OVERRIDE"

	t.Run("WindowsRollbackChangeAndCrossStepAtomicity", func(t *testing.T) {
		store := map[string]string{key: "512K"}
		failWrite := false
		restore := SetWindowsAutoCompactHooksForTest(
			func(k string) string { return store[k] },
			func(k, v string) error {
				if failWrite {
					return errors.New("simulated registry write denied")
				}
				if v == "" {
					delete(store, k)
				} else {
					store[k] = v
				}
				return nil
			},
		)
		defer restore()

		dir := t.TempDir()
		snapDir := filepath.Join(dir, "snaps")
		dataDir := filepath.Join(dir, "data")
		cfgPath := filepath.Join(dir, "config.json")
		origCfg := "{\n  \"gateway\": { \"enabled\": false }\n}\n"
		if err := os.WriteFile(cfgPath, []byte(origCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		spec, _ := FindSpec("antigravity_cli")
		ag := DiscoveredAgent{
			Key:               "test-agy-win",
			Spec:              spec,
			Env:               envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
			PrimaryConfigPath: cfgPath,
			Files: []DiscoveredFile{{
				Spec:    ConfigFileSpec{Role: "gateway", Primary: true, Editable: true},
				AbsPath: cfgPath,
				Format:  formats.FormatJSON,
				Exists:  true,
			}},
		}

		// 1. Cross-step atomicity: regular file + Windows env; env write fails -> config.json rolled back!
		draft1, err := LoadConfigDraft(ag)
		if err != nil {
			t.Fatal(err)
		}
		v1, _ := draft1.Visual()
		v1.BaseURL = "http://127.0.0.1:8787/proxy/antigravity"
		v1.AutoCompactThreshold = "650K"
		v1.AutoCompactEdited = true
		if err := draft1.ApplyVisual(v1); err != nil {
			t.Fatal(err)
		}
		failWrite = true
		if _, err := draft1.Save(snapDir, 10); err == nil {
			t.Fatal("expected Save to fail when Windows env write fails")
		}
		afterFail, _ := os.ReadFile(cfgPath)
		if string(afterFail) != origCfg {
			t.Fatalf("config.json was NOT rolled back after Windows env failure:\n%s", afterFail)
		}
		if err := ApplyVisualConfig(ag, v1, snapDir, 10); err == nil || mustReadFile(t, cfgPath) != origCfg {
			t.Fatal("direct save did not roll back")
		}
		failWrite = false

		// 2. External modification conflict detection on Windows env
		store[key] = "720K"
		if _, err := draft1.Save(snapDir, 10); err == nil {
			t.Fatal("expected external modification conflict on Windows env")
		}
		if store[key] != "720K" {
			t.Fatalf("external env value overwritten on conflict: %q", store[key])
		}
		store[key] = "512K"

		// 3. Snapshot failure hard-aborts before writing config.json or Windows env
		badSnap := filepath.Join(dir, "not_a_dir")
		if err := os.WriteFile(badSnap, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := draft1.Save(badSnap, 10); err == nil {
			t.Fatal("expected Save to abort when snapshot dir fails")
		}
		if store[key] != "512K" {
			t.Fatalf("Windows env mutated despite snapshot failure: %q", store[key])
		}
		afterBadSnap, _ := os.ReadFile(cfgPath)
		if string(afterBadSnap) != origCfg {
			t.Fatalf("config.json mutated despite snapshot failure:\n%s", afterBadSnap)
		}

		// 4. Full Save + ChangeRecord RollbackChange restores BOTH config.json AND Windows env!
		res, err := draft1.Save(snapDir, 10)
		if err != nil {
			t.Fatalf("Save failed: %v", err)
		}
		if store[key] != "650K" {
			t.Fatalf("expected Windows env = 650K, got %q", store[key])
		}
		if len(res.RollbackFiles) != 2 {
			t.Fatalf("expected 2 RollbackFiles (config.json + win env), got %+v", res.RollbackFiles)
		}
		rec := appcfg.ChangeRecord{
			Category:    "config",
			Action:      "save",
			AgentID:     spec.ID,
			TargetPath:  cfgPath,
			Files:       res.RollbackFiles,
			CanRollback: true,
		}
		if _, err := appcfg.RollbackChange(snapDir, dataDir, rec, 10); err != nil {
			t.Fatalf("RollbackChange failed: %v", err)
		}
		if store[key] != "512K" {
			t.Fatalf("RollbackChange did not restore Windows env to 512K, got %q", store[key])
		}
		afterRB, _ := os.ReadFile(cfgPath)
		if string(afterRB) != origCfg {
			t.Fatalf("RollbackChange did not restore config.json:\n%s", afterRB)
		}
	})

	t.Run("WSLAtomicityConflictAndFullRollback", func(t *testing.T) {
		root := t.TempDir()
		mockShellSyntax(t)
		home := shellFixture(t, "zsh")
		snapDir := filepath.Join(root, "snaps")
		dataDir := filepath.Join(root, "data")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		zshrc := filepath.Join(home, ".zshrc")
		bashrc := filepath.Join(home, ".bashrc")
		cfgPath := filepath.Join(home, "config.json")
		origZsh := "export PATH=\"$HOME/bin:$PATH\"\nexport AGY_CLI_AUTO_COMPACT_OVERRIDE=\"512K\"\n"
		origBash := "# bashrc\nexport AGY_CLI_AUTO_COMPACT_OVERRIDE=\"512K\"\n"
		origCfg := "{\n  \"gateway\": { \"enabled\": false }\n}\n"
		for p, c := range map[string]string{zshrc: origZsh, bashrc: origBash, cfgPath: origCfg} {
			if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		spec, _ := FindSpec("antigravity_cli")
		env := envscan.Environment{ID: "wsl:Ubuntu", Kind: envscan.KindWSL, HomeDir: home}
		ag := DiscoveredAgent{
			Key:               "test-agy-wsl",
			Spec:              spec,
			Env:               env,
			PrimaryConfigPath: cfgPath,
			Files: []DiscoveredFile{{
				Spec:    ConfigFileSpec{Role: "gateway", Primary: true, Editable: true},
				AbsPath: cfgPath,
				Format:  formats.FormatJSON,
				Exists:  true,
			}},
		}

		draft, err := LoadConfigDraft(ag)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := draft.Visual()
		v.BaseURL = "http://127.0.0.1:8787/proxy/antigravity"
		v.AutoCompactThreshold = "650K"
		v.AutoCompactEdited = true
		if err := draft.ApplyVisual(v); err != nil {
			t.Fatal(err)
		}

		// 1. Partial write failure on .bashrc rolls back config.json AND .zshrc atomically
		origWriteFn := profileWriteFileFn
		profileWriteFileFn = func(path string, data []byte, perm os.FileMode) error {
			if filepath.Base(path) == ".bashrc" {
				return errors.New("simulated .bashrc disk error")
			}
			return origWriteFn(path, data, perm)
		}
		_, err = draft.Save(snapDir, 10)
		profileWriteFileFn = origWriteFn
		if err == nil {
			t.Fatal("expected Save to fail when .bashrc write fails")
		}
		if _, err := os.Stat(filepath.Join(home, ".zprofile")); !os.IsNotExist(err) {
			t.Fatal("new login file not removed during rollback")
		}
		if gotZsh, _ := os.ReadFile(zshrc); string(gotZsh) != origZsh {
			t.Fatalf(".zshrc was NOT rolled back on .bashrc write failure:\n%s", gotZsh)
		}
		if gotCfg, _ := os.ReadFile(cfgPath); string(gotCfg) != origCfg {
			t.Fatalf("config.json was NOT rolled back on .bashrc write failure:\n%s", gotCfg)
		}

		// 2. External modification to .zshrc triggers conflict error
		if err := os.WriteFile(zshrc, []byte("export AGY_CLI_AUTO_COMPACT_OVERRIDE=\"720K\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := draft.Save(snapDir, 10); err == nil {
			t.Fatal("expected external modification conflict on .zshrc")
		}
		if err := os.WriteFile(zshrc, []byte(origZsh), 0o644); err != nil {
			t.Fatal(err)
		}

		// 3. Full Save + RollbackChange restores config.json, .zshrc, and .bashrc
		res, err := draft.Save(snapDir, 10)
		if err != nil {
			t.Fatalf("WSL Save failed: %v", err)
		}
		if len(res.RollbackFiles) != 4 {
			t.Fatalf("expected 4 RollbackFiles (config.json + .zprofile + .zshrc + .bashrc), got %+v", res.RollbackFiles)
		}
		if got, _ := ReadAutoCompactEnvChecked(env, key); got != "650K" {
			t.Fatalf("WSL ReadAutoCompactEnvChecked = %q, want 650K", got)
		}
		rec := appcfg.ChangeRecord{
			Category:    "config",
			Action:      "save",
			AgentID:     spec.ID,
			TargetPath:  cfgPath,
			Files:       res.RollbackFiles,
			CanRollback: true,
		}
		if _, err := appcfg.RollbackChange(snapDir, dataDir, rec, 10); err != nil {
			t.Fatalf("WSL RollbackChange failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(home, ".zprofile")); !os.IsNotExist(err) {
			t.Fatal("new login file not removed during rollback")
		}
		if gotZsh, _ := os.ReadFile(zshrc); string(gotZsh) != origZsh {
			t.Fatalf(".zshrc not restored by RollbackChange:\n%s", gotZsh)
		}
		if gotBash, _ := os.ReadFile(bashrc); string(gotBash) != origBash {
			t.Fatalf(".bashrc not restored by RollbackChange:\n%s", gotBash)
		}
		if gotCfg, _ := os.ReadFile(cfgPath); string(gotCfg) != origCfg {
			t.Fatalf("config.json not restored by RollbackChange:\n%s", gotCfg)
		}
	})
}

func TestAutoCompactNonDestructiveMappers(t *testing.T) {
	t.Run("ClaudeAutoCompactPreservesCloudTrackAndDualAuth", func(t *testing.T) {
		dir := t.TempDir()
		settingsPath := filepath.Join(dir, "settings.json")
		initial := `{
  "model": "claude-sonnet-4-6",
  "env": {
    "ANTHROPIC_BASE_URL": "https://relay.example",
    "ANTHROPIC_AUTH_TOKEN": "tok-primary",
    "ANTHROPIC_API_KEY": "sk-secondary",
    "CLAUDE_CODE_USE_BEDROCK": "1",
    "AWS_REGION": "us-east-1",
    "FOO": "bar"
  }
}
`
		if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		spec, _ := FindSpec("claude")
		ag := DiscoveredAgent{
			Key:               "test-claude-nondestructive",
			Spec:              spec,
			Env:               envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
			PrimaryConfigPath: settingsPath,
			Files: []DiscoveredFile{{
				Spec:    ConfigFileSpec{Role: "settings", Primary: true, Editable: true},
				AbsPath: settingsPath,
				Format:  formats.FormatJSON,
				Exists:  true,
			}},
		}
		draft, err := LoadConfigDraft(ag)
		if err != nil {
			t.Fatal(err)
		}
		v, err := draft.Visual()
		if err != nil {
			t.Fatal(err)
		}
		// Simulate editor saving ONLY AutoCompactThreshold (without ExtraEnv!)
		v.ExtraEnv = nil
		v.AutoCompactThreshold = "80"
		v.AutoCompactEdited = true
		if err := draft.ApplyVisual(v); err != nil {
			t.Fatal(err)
		}
		if _, err := draft.Save(filepath.Join(dir, "snaps"), 5); err != nil {
			t.Fatal(err)
		}
		saved, _ := os.ReadFile(settingsPath)
		for _, keep := range []string{
			`"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "80"`,
			`"ANTHROPIC_AUTH_TOKEN": "tok-primary"`,
			`"ANTHROPIC_API_KEY": "sk-secondary"`,
			`"CLAUDE_CODE_USE_BEDROCK": "1"`,
			`"AWS_REGION": "us-east-1"`,
			`"FOO": "bar"`,
		} {
			if !strings.Contains(string(saved), keep) {
				t.Fatalf("Claude auto-compact edit stripped %s:\n%s", keep, saved)
			}
		}
	})

	t.Run("ApplyProviderProfileOnAGYPreservesAutoCompact", func(t *testing.T) {
		const key = "AGY_CLI_AUTO_COMPACT_OVERRIDE"
		store := map[string]string{key: "650K"}
		restore := SetWindowsAutoCompactHooksForTest(
			func(k string) string { return store[k] },
			func(k, v string) error {
				if v == "" {
					delete(store, k)
				} else {
					store[k] = v
				}
				return nil
			},
		)
		defer restore()

		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.json")
		if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		spec, _ := FindSpec("antigravity_cli")
		ag := DiscoveredAgent{
			Key:               "test-agy-provider",
			Spec:              spec,
			Env:               envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
			PrimaryConfigPath: cfgPath,
			Files: []DiscoveredFile{{
				Spec:    ConfigFileSpec{Role: "gateway", Primary: true, Editable: true},
				AbsPath: cfgPath,
				Format:  formats.FormatJSON,
				Exists:  true,
			}},
		}
		err := ApplyProviderProfile(ag, appcfg.ProviderProfile{
			Name:    "Relay",
			BaseURL: "https://relay.example/v1",
			APIKey:  "sk-demo",
		}, filepath.Join(dir, "snaps"), 5)
		if err != nil {
			t.Fatalf("ApplyProviderProfile failed: %v", err)
		}
		if store[key] != "650K" {
			t.Fatalf("ApplyProviderProfile cleared AGY auto-compact threshold: got %q, want 650K", store[key])
		}
	})

	t.Run("CodexUpstreamSwitchDoesNotResurrectCleanedLimit", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.toml")
		initial := `model = "gpt-5.4"
model_provider = "custom"
model_context_window = 272000
model_auto_compact_token_limit = 200000

[model_providers.custom]
name = "Custom"
base_url = "https://old.example/v1"
wire_api = "responses"
`
		if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		spec, _ := FindSpec("codex")
		ag := DiscoveredAgent{
			Key:               "test-codex-switch",
			Spec:              spec,
			Env:               envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
			PrimaryConfigPath: cfgPath,
			Files: []DiscoveredFile{{
				Spec:    ConfigFileSpec{Role: "config", Primary: true, Editable: true},
				AbsPath: cfgPath,
				Format:  formats.FormatTOML,
				Exists:  true,
			}},
		}
		// Editor reads existing visual config (including AutoCompactThreshold="200000", AutoCompactEdited=false)
		// and switches to a new upstream endpoint.
		draft, err := LoadConfigDraft(ag)
		if err != nil {
			t.Fatal(err)
		}
		v, err := draft.Visual()
		if err != nil {
			t.Fatal(err)
		}
		if v.AutoCompactThreshold != "200000" {
			t.Fatalf("expected loaded threshold 200000, got %q", v.AutoCompactThreshold)
		}
		v.BaseURL = "https://new.example/v1"
		v.APIKey = "sk-new"
		v.ReplaceProviderAuth = true
		v.AutoCompactEdited = false
		if err := draft.ApplyVisual(v); err != nil {
			t.Fatal(err)
		}
		if _, err := draft.Save(filepath.Join(dir, "snaps"), 5); err != nil {
			t.Fatal(err)
		}
		saved, _ := os.ReadFile(cfgPath)
		if strings.Contains(string(saved), "model_auto_compact_token_limit") {
			t.Fatalf("upstream switch resurrected stale model_auto_compact_token_limit:\n%s", saved)
		}
	})
}

func mockShellSyntax(t *testing.T) {
	t.Helper()
	t.Cleanup(setAutoCompactSyntaxCheckHookForTest(func(_ envscan.Environment, _, _, _ string) error { return nil }))
}

func shellFixture(t *testing.T, shell string) string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home", "ssx")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte("ssx:x:1000:1000::/home/ssx:/bin/"+shell+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return home
}

func saveTestThreshold(env envscan.Environment, agentID, key, value, snapDir string, maxKeep int) (SwitchConfigProfileResult, error) {
	spec, _ := FindSpec(agentID)
	d, err := LoadConfigDraft(DiscoveredAgent{Spec: spec, Env: env})
	if err != nil {
		return SwitchConfigProfileResult{}, err
	}
	if d.autoCompactSpec.KeyName != key {
		return SwitchConfigProfileResult{}, errors.New("unexpected threshold key")
	}
	d.autoCompact = value
	return d.Save(snapDir, maxKeep)
}

func parseShellExportVar(src, key string) (string, bool) {
	st, err := inspectShellRC(".bashrc", src, key)
	return st.value, err == nil && st.exported
}

func patchShellExportVarChecked(path, src, key, value string) (string, error) {
	st, err := inspectShellRC(path, src, key)
	if err != nil {
		return "", err
	}
	return st.patch(path, key, value)
}

func TestAutoCompactManagedShellBoundaries(t *testing.T) {
	const key = "AGY_CLI_AUTO_COMPACT_OVERRIDE"
	export := "export " + key + "=650K\n"
	begin, end := managedBlockBegin(key)+"\n", managedBlockEnd(key)+"\n"
	for _, path := range []string{".bashrc", ".zshrc"} {
		for _, src := range []string{begin + export + "export PATH=/bin\n", end, begin + export + "echo important\n" + end, begin + begin + export + end + end} {
			for _, val := range []string{"", "720K"} {
				if _, err := patchShellExportVarChecked(path, src, key, val); err == nil {
					t.Fatalf("accepted malformed block: %q", src)
				}
			}
		}
		for _, src := range []string{
			"template='\n" + export + "'\n", "template=\"\n" + export + "\"\n",
			"(\n" + export + ")\n", "fn() {\n" + begin + export + end + "}\n",
			"cat <<-'END'\n" + begin + export + end + "END\n",
			"printf '%s' \\\n" + export,
		} {
			patched, err := patchShellExportVarChecked(path, src, key, "720K")
			if err != nil || !strings.HasPrefix(patched, src) {
				t.Fatalf("shell content changed: %q -> %q (%v)", src, patched, err)
			}
			second, err := patchShellExportVarChecked(path, patched, key, "720K")
			if err != nil || second != patched {
				t.Fatalf("repeat edit changed content: %q %v", second, err)
			}
		}
	}
	if _, ok := parseShellExportVar(export+"unset "+key+"\n", key); ok {
		t.Fatal("unset ignored")
	}
}

func TestAutoCompactShellEntrySelection(t *testing.T) {
	mockShellSyntax(t)
	const key = "AGY_CLI_AUTO_COMPACT_OVERRIDE"
	for _, tc := range []struct{ shell, login string }{
		{"bash", ".bash_login"}, {"bash", ".bash_profile"}, {"bash", ".profile"}, {"sh", ".profile"}, {"zsh", ".zshrc"},
	} {
		t.Run(tc.shell+tc.login, func(t *testing.T) {
			home := shellFixture(t, tc.shell)
			env := envscan.Environment{Kind: envscan.KindWSL, HomeDir: home}
			mustWriteFile(t, env.JoinHome(".profile"), "export "+key+"=384K\n")
			mustWriteFile(t, env.JoinHome(".bashrc"), "export "+key+"=512K\n")
			mustWriteFile(t, env.JoinHome(tc.login), "export "+key+"=650K\n")
			mustWriteFile(t, env.JoinHome(".zshenv"), "# untouched\n")
			if got, err := ReadAutoCompactEnvChecked(env, key); err != nil || got != "650K" {
				t.Fatalf("login read %q %v", got, err)
			}
			if _, err := saveTestThreshold(env, "antigravity_cli", key, "720K", t.TempDir(), 5); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{tc.login, ".profile", ".bashrc"} {
				if got, ok := parseShellExportVar(mustReadFile(t, env.JoinHome(name)), key); !ok || got != "720K" {
					t.Fatalf("not synchronized: %s", name)
				}
			}
			if mustReadFile(t, env.JoinHome(".zshenv")) != "# untouched\n" {
				t.Fatal("changed unrelated file")
			}
		})
	}
}

func TestAutoCompactWindowsSnapshotScopeAndIdentity(t *testing.T) {
	const key = "AGY_CLI_AUTO_COMPACT_OVERRIDE"
	dir := t.TempDir()
	var state autoCompactWinEnvSnapshot
	writes := 0
	t.Cleanup(setWinStateHooks(&winAutoCompactHooks{
		read: func(k string) autoCompactWinEnvSnapshot {
			if k != key {
				t.Fatal("foreign key read")
			}
			return state
		},
		write: func(next autoCompactWinEnvSnapshot) error { writes++; state = next; return nil },
	}))
	ag := makeTestAgent(t, "antigravity_cli", t.TempDir())
	for _, original := range []autoCompactWinEnvSnapshot{
		{Key: key, RegType: 1}, {Key: key, Existed: true, RegType: 2}, {Key: key, Existed: true, Value: " 650K ", RegType: 2},
	} {
		state = original
		d, err := LoadConfigDraft(ag)
		if err != nil {
			t.Fatal(err)
		}
		d.autoCompact = "720K"
		state.Existed = !state.Existed
		if _, err := d.Save(dir, 10); err == nil {
			t.Fatal("missed existence conflict")
		}
		state = original
		state.RegType = 3 - original.RegType
		if _, err := d.Save(dir, 10); err == nil {
			t.Fatal("missed type conflict")
		}
		state = original
		res, err := d.Save(dir, 10)
		if err != nil {
			t.Fatal(err)
		}
		entry := res.RollbackFiles[0]
		if _, err = rollbackAutoCompactWinEnv(dir, ag.Spec.ID, entry, 10); err != nil || state != original {
			t.Fatalf("restore: %+v %v", state, err)
		}
		before := writes
		mustWriteFile(t, entry.SnapshotPath, "{\"key\":\"Path\",\"existed\":true,\"value\":\"bogus\",\"regType\":1}")
		if _, err = rollbackAutoCompactWinEnv(dir, ag.Spec.ID, entry, 10); err == nil || writes != before {
			t.Fatal("accepted unrelated key")
		}
		entry.TargetPath = winAutoCompactTargetPath("Path")
		if _, err = rollbackAutoCompactWinEnv(dir, ag.Spec.ID, entry, 10); err == nil || writes != before {
			t.Fatal("accepted unrelated target")
		}
	}
}

func TestAutoCompactProfileSynthesisDoesNotWriteEnvironment(t *testing.T) {
	writes := 0
	t.Cleanup(SetWindowsAutoCompactHooksForTest(func(string) string { return "650K" }, func(string, string) error { writes++; return nil }))
	ag := makeTestAgent(t, "antigravity_cli", t.TempDir())
	dir := t.TempDir()
	input := UpstreamProfileInput{Name: "example", BaseURL: "https://one.example/v1", Model: "one"}
	prof, err := CreateUpstreamConfigProfile(dir, ag, input)
	if err != nil {
		t.Fatal(err)
	}
	input.BaseURL = "https://two.example/v1"
	if _, err = UpdateUpstreamConfigProfile(dir, prof.ID, ag, input); err != nil {
		t.Fatal(err)
	}
	if writes != 0 {
		t.Fatalf("unexpected environment writes: %d", writes)
	}
}
