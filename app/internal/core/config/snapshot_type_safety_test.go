package appcfg

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestUnregisteredSerializedSnapshotCannotOverwriteSQLite(t *testing.T) {
	for _, route := range []string{"baseline", "snapshot", "single_change", "multi_file"} {
		t.Run(route, func(t *testing.T) {
			dataDir := t.TempDir()
			snapDir := filepath.Join(dataDir, "snapshots")
			target := filepath.Join(dataDir, "data.sqlite3")
			original := []byte("SQLite format 3\x00synthetic database bytes")
			if err := os.WriteFile(target, original, 0o600); err != nil {
				t.Fatal(err)
			}
			snap, err := CreateRawSnapshotBytes(snapDir, "unregistered", target, ".unknown_state.json", []byte(`{"state":{}}`), 5)
			if err != nil {
				t.Fatal(err)
			}
			switch route {
			case "baseline":
				_, err = RestoreBaseline(snapDir, dataDir, "unregistered", "Test", "test", "Test", target, 5)
			case "snapshot":
				err = RestoreSnapshot(snapDir, "unregistered", snap.SnapPath, target, 5)
			default:
				rec := ChangeRecord{AgentID: "unregistered", TargetPath: target, SnapshotPath: snap.SnapPath}
				if route == "multi_file" {
					rec.Files = []RollbackFileEntry{{TargetPath: target, SnapshotPath: snap.SnapPath, ExistedBefore: true, Kind: "file"}}
				}
				_, err = RollbackChange(snapDir, dataDir, rec, 5)
			}
			if err == nil {
				t.Fatal("serialized snapshot was accepted as raw SQLite")
			}
			got, readErr := os.ReadFile(target)
			if readErr != nil || !bytes.Equal(got, original) {
				t.Fatalf("database changed: %v %q", readErr, got)
			}
		})
	}
}
