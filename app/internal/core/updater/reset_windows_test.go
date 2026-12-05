//go:build windows

package updater

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/kit/secret_vault"
)

func runResetFixture(t *testing.T, plan ResetDataPlan) {
	t.Helper()
	script, err := prepareResetDataScriptWithPID(plan, filepath.Join(t.TempDir(), "missing.exe"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(filepath.Dir(script))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script).CombinedOutput()
	if err != nil {
		log, _ := os.ReadFile(filepath.Join(filepath.Dir(script), "reset_error.log"))
		t.Fatalf("reset failed: %v\n%s\n%s", err, out, log)
	}
}

func TestResetDataAllowlistPreservesNonAgentDeckFilesAndClearsExternalConfig(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "shared_project")
	cfg := filepath.Join(base, "external_config", "agentdeck.toml")
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root, ConfigPath: cfg})
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	keep := []string{filepath.Join(root, "main.go"), filepath.Join(root, "config", "config.toml"), filepath.Join(root, "sessions.db"), filepath.Join(root, "backups", "project_backup", "manifest.json"), filepath.Join(root, "backups", "project_backup", "source.bin"), filepath.Join(filepath.Dir(cfg), "unrelated.toml")}
	for _, p := range keep {
		write(p, "not AgentDeck")
	}
	emptyUnowned := filepath.Join(filepath.Dir(cfg), "terminal_workspaces.json")
	write(emptyUnowned, "[]")
	keep = append(keep, emptyUnowned)
	if err := appcfg.SaveAtomic(cfg, appcfg.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	changed := appcfg.DefaultConfig()
	changed.ThemeBrightness = 90
	if err := appcfg.SaveAtomic(cfg, changed); err != nil {
		t.Fatal(err)
	}
	hub, err := storage.OpenHub(layout, storage.HubOptions{AppVersion: "1", HotCacheMB: 16, EnableZvec: false})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	vault := filepath.Join(root, "profiles", "config_profiles.vault")
	for _, payload := range []string{`{"version":1,"profiles":[]}`, `{"version":1,"profiles":[{"id":"fixture"}]}`} {
		encrypted, err := secretvault.ProtectWithDomain(payload, "agent_deck.config_profiles.v1")
		if err != nil {
			t.Fatal(err)
		}
		if err := appcfg.AtomicWriteFile(vault, []byte(encrypted), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(base, "external_agent", "settings.json")
	write(source, `{"secret":"fixture"}`)
	snap, err := appcfg.CreateSnapshot(layout.SnapshotsDir, "claude", source, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appcfg.AppendChangeLog(root, appcfg.ChangeRecord{AgentID: "claude", Category: "config", ActionCode: "visual_save", TargetPath: source, SnapshotPath: snap.SnapPath, CanRollback: true}); err != nil {
		t.Fatal(err)
	}
	archives := filepath.Join(filepath.Dir(cfg), "terminal_archives.json")
	archiveJSON := `[{"id":"fixture","createdAt":"` + time.Now().Format(time.RFC3339) + `","archivedAt":"` + time.Now().Format(time.RFC3339) + `","exitCode":0}]`
	if err := appcfg.AtomicWriteFile(archives, []byte(archiveJSON), 0600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(filepath.Dir(cfg), "code_workspace.json")
	stateJSON := `{"version":1,"canvas":{},"dock":{}}`
	if err := appcfg.AtomicWriteFile(state, []byte(stateJSON), 0600); err != nil {
		t.Fatal(err)
	}
	backup, err := hub.CreateBackup("reset_fixture")
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(backup.DirPath, "user_note.txt"), "keep")
	keep = append(keep, filepath.Join(backup.DirPath, "user_note.txt"), source)
	plan, err := PlanResetData(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Preserved) == 0 {
		t.Fatal("shared project files must be explicitly listed as retained")
	}
	if err := hub.Close(); err != nil {
		t.Fatal(err)
	}
	runResetFixture(t, plan)
	for _, path := range keep {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("unrelated file deleted: %s: %v", path, err)
		}
	}
	for _, path := range []string{cfg, cfg + ".bak", vault, vault + ".bak", layout.MetaFile, layout.CoreDBPath, snap.SnapPath, filepath.Join(filepath.Dir(snap.SnapPath), "baseline.json"), archives, state, filepath.Join(backup.DirPath, "backup_manifest.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("owned data not cleared: %s (%v)", path, err)
		}
	}
}

func TestResetPlanRejectsJunctionAndPreservesAmbiguousNames(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	os.MkdirAll(root, 0700)
	cfg := filepath.Join(root, "agentdeck.toml")
	os.WriteFile(cfg, []byte("theme='dark'"), 0600)
	victim := t.TempDir()
	os.WriteFile(filepath.Join(victim, "config.toml"), []byte("keep"), 0600)
	junction := filepath.Join(root, "config")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "mklink", "/J", junction, victim).CombinedOutput(); err != nil {
		t.Fatalf("create owned junction fixture: %v %s", err, out)
	}
	defer os.Remove(junction)
	plan, err := PlanResetData(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan.Preserved, "\n"), junction) {
		t.Fatal("junction must be listed as retained")
	}
	runResetFixture(t, plan)
	if _, err := os.Stat(filepath.Join(victim, "config.toml")); err != nil {
		t.Fatal("junction target changed", err)
	}
}

func TestResetPreservesTemporaryFileChangedAfterPlanning(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	path := filepath.Join(root, "tmp", "agent_deck_script.ps1")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("original owned content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := appcfg.RecordTemporaryFiles(path); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanResetData(root, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, target := range plan.Targets {
		if target.Path == path {
			found = target.ExpectedSHA256 != ""
		}
	}
	if !found {
		t.Fatal("temporary reset target lacks content identity")
	}
	if err := os.WriteFile(path, []byte("new user content"), 0600); err != nil {
		t.Fatal(err)
	}
	runResetFixture(t, plan)
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "new user content" {
		t.Fatalf("changed file deleted or corrupted: %q %v", got, err)
	}
}
