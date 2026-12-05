package syncmgr

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
)

func TestMCPFirstBatchCreationCanBeRolledBackAndRedone(t *testing.T) {
	for _, oldSnapshot := range []bool{false, true} {
		t.Run(map[bool]string{false: "new_path", true: "previously_deleted_path"}[oldSnapshot], func(t *testing.T) {
			home, dataDir := t.TempDir(), t.TempDir()
			snapDir := filepath.Join(dataDir, "snapshots")
			target := filepath.Join(home, ".claude.json")
			if oldSnapshot {
				if err := os.WriteFile(target, []byte(`{"old":"unrelated historical operation"}`), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := appcfg.CreateSnapshot(snapDir, "claude", target, 1); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
			}
			servers := []appcfg.MCPServerConfig{
				{ID: "first", Command: "node", Transport: "stdio", EnabledAgents: map[string]bool{"claude": true}},
				{ID: "second", Command: "node", Transport: "stdio", EnabledAgents: map[string]bool{"claude": true}},
			}
			reports := SyncAllMCP(servers, envscan.Environment{ID: "test", Kind: envscan.KindWindows, HomeDir: home}, snapDir, 1)
			if len(reports) != 2 {
				t.Fatalf("unexpected reports: %+v", reports)
			}
			for _, report := range reports {
				if !report.Success || report.ExistedBefore || report.SnapshotPath != "" {
					t.Fatalf("missing file was not recorded as absent before batch: %+v", report)
				}
			}
			created, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			rec, err := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				AgentID: "claude", Category: "mcp", TargetPath: target,
				Files: []appcfg.RollbackFileEntry{reports[0].RollbackEntry()},
			})
			if err != nil || !rec.CanRollback {
				t.Fatalf("creation must be reversible: %+v %v", rec, err)
			}
			undo, err := appcfg.RollbackChange(snapDir, dataDir, rec, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("rollback did not restore absence: %v", err)
			}
			if _, err := appcfg.RollbackChange(snapDir, dataDir, undo, 1); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(got, created) {
				t.Fatalf("redo did not restore the whole batch: %v %s", err, got)
			}
		})
	}
}
