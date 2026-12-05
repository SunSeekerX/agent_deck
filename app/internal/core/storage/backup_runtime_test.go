package storage

import (
	appcfg "agent_deck/internal/core/config"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupDoesNotRestoreTemporaryCopies(t *testing.T) {
	root := t.TempDir()
	l, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(l.TempDir, "agentdeck_extedit", "session", "credentials.txt")
	os.MkdirAll(filepath.Dir(p), 0700)
	os.WriteFile(p, []byte("temporary remote-edit credential fixture"), 0600)
	b, err := createBackupFromLayout(l, "1", "review", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(l.TempDir); err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackupToLayout(l, b.DirPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("a deleted temporary remote-edit copy was retained in the backup and recreated during restore")
	}
}

func TestRestoreLegacyBackupSkipsRuntimeDirectories(t *testing.T) {
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	backupDir := t.TempDir()
	info := BackupInfo{Format: "agent_deck.backup.v1", ID: "legacy", AppVersion: "1", CreatedAt: time.Now()}
	for _, rel := range []string{"tmp/agentdeck_extedit/remote.txt", "cache/libturso.dll", "notes/persistent.txt"} {
		body := []byte("fixture for " + rel)
		path := filepath.Join(backupDir, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(path), 0700)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(body)
		info.Files = append(info.Files, BackupFileDigest{RelPath: rel, Size: int64(len(body)), SHA256: hex.EncodeToString(digest[:])})
	}
	raw, _ := json.Marshal(info)
	if err := os.WriteFile(filepath.Join(backupDir, "backup_manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackupToLayout(layout, backupDir); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"tmp/agentdeck_extedit/remote.txt", "cache/libturso.dll"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("runtime file restored: %s", rel)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "notes", "persistent.txt")); err != nil {
		t.Fatalf("persistent data was not restored: %v", err)
	}
}
