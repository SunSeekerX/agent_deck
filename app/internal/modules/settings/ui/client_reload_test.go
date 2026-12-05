package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	registry "agent_deck/internal/drivers/agents"
)

func TestClientReloadMultiFileRollbackIncludesCredentials(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "home", ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	auth := filepath.Join(dir, ".credentials.json")
	snapdir := filepath.Join(root, "snapshots")
	config := `{"model":"fixture-model"}`
	oldAuth := `{"claudeAiOauth":{"accessToken":"fixture_account_a"}}`
	for path, content := range map[string]string{settings: config, auth: oldAuth} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	configSnap, err := appcfg.CreateSnapshot(snapdir, "claude", settings, 10)
	if err != nil {
		t.Fatal(err)
	}
	authSnap, err := appcfg.CreateSnapshot(snapdir, "claude", auth, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte(`{"claudeAiOauth":{"accessToken":"fixture_account_b"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	record := appcfg.ChangeRecord{Category: "config", AgentID: "claude", EnvID: "windows", TargetPath: settings, Files: []appcfg.RollbackFileEntry{
		{TargetPath: settings, SnapshotPath: configSnap.SnapPath, ExistedBefore: true, Kind: "file"},
		{TargetPath: auth, SnapshotPath: authSnap.SnapPath, ExistedBefore: true, Kind: "file"},
	}}
	if _, err := appcfg.RollbackChange(snapdir, filepath.Join(root, "data"), record, 10); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(auth)
	if err != nil || string(restored) != oldAuth {
		t.Fatal("account was not rolled back")
	}
	req := rollbackClientReloadRequest(record, envscan.Environment{ID: "windows", Kind: envscan.KindWindows}, map[string]string{settings: config})
	if len(req.WrittenPaths) != 2 || req.ChangeKind != registry.ChangeKindAccount {
		t.Fatalf("credential rollback missing from request: %+v", req)
	}
	plan := registry.EvaluateClientReloadWithEnv(req, registry.ClientReloadEnv{ListProcesses: func(envscan.Environment) ([]registry.ProcessRecord, error) {
		return []registry.ProcessRecord{
			{PID: 11, Name: "code.exe"},
			{PID: 12, ParentPID: 11, Name: "claude.exe", ExePath: `C:\Users\demo\.vscode\extensions\anthropic.claude-code-2\claude.exe`, StdoutPipe: true, CmdLine: "claude --output-format stream-json", StartedAt: time.Now().Add(-time.Hour), GUIKnown: true},
		}, nil
	}})
	if !plan.ShouldPromptModal() {
		t.Fatal("restored account did not require a running plugin reload")
	}
}
