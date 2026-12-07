package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
)

func TestCreateBackupPreservingKeepsSelectedTargetAtMaxBackupsLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	if err := layout.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	cfg := appcfg.DefaultConfig()
	cfg.Storage.MaxBackups = 2
	if err := appcfg.SaveAtomic(layout.ConfigFile, cfg); err != nil {
		t.Fatalf("SaveAtomic config: %v", err)
	}
	hub, err := OpenHub(layout, HubOptions{AppVersion: "1", HotCacheMB: 16, MaxBackups: 2})
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hub.Close() }()

	if err := hub.Core.InsertChangeRecord(appcfg.ChangeRecord{ID: "chg-b1", Timestamp: time.Now().UTC(), Category: "agent_config", Action: "save", Summary: "v1"}, 100); err != nil {
		t.Fatalf("InsertChangeRecord b1: %v", err)
	}
	b1, err := hub.CreateBackup("snap_b1")
	if err != nil {
		t.Fatalf("CreateBackup B1: %v", err)
	}
	time.Sleep(25 * time.Millisecond)

	if err := hub.Core.InsertChangeRecord(appcfg.ChangeRecord{ID: "chg-b2", Timestamp: time.Now().UTC(), Category: "agent_config", Action: "save", Summary: "v2"}, 100); err != nil {
		t.Fatalf("InsertChangeRecord b2: %v", err)
	}
	b2, err := hub.CreateBackup("snap_b2")
	if err != nil {
		t.Fatalf("CreateBackup B2: %v", err)
	}
	time.Sleep(25 * time.Millisecond)

	pre, err := hub.CreateBackupPreserving("pre_restore_"+b1.ID, b1.DirPath)
	if err != nil {
		t.Fatalf("CreateBackupPreserving: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b1.DirPath, "backup_manifest.json")); err != nil {
		t.Fatalf("protected target backup B1 manifest missing: %v", err)
	}
	if _, err := VerifyBackup(b1.DirPath); err != nil {
		t.Fatalf("protected target backup B1 failed VerifyBackup: %v", err)
	}
	if _, err := VerifyBackup(pre.DirPath); err != nil {
		t.Fatalf("new pre_restore backup failed VerifyBackup: %v", err)
	}

	time.Sleep(25 * time.Millisecond)
	pre2, err := hub.CreateBackupPreserving("pre_restore_second", b1.DirPath)
	if err != nil {
		t.Fatalf("second CreateBackupPreserving: %v", err)
	}
	if _, err := VerifyBackup(b1.DirPath); err != nil {
		t.Fatalf("protected target backup B1 failed VerifyBackup after second prune: %v", err)
	}
	if _, err := VerifyBackup(pre2.DirPath); err != nil {
		t.Fatalf("second pre_restore backup failed VerifyBackup: %v", err)
	}
	if _, err := os.Stat(b2.DirPath); !os.IsNotExist(err) {
		t.Fatalf("expected unprotected overflow backup B2 (%s) to be pruned, stat err=%v", b2.DirPath, err)
	}
	listed, err := ListBackups(layout.BackupsDir)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	var foundB1, foundPre2 bool
	for _, bk := range listed {
		if bk.ID == b1.ID {
			foundB1 = true
		}
		if bk.ID == pre2.ID && strings.HasPrefix(bk.Reason, "pre_restore_") {
			foundPre2 = true
		}
	}
	if !foundB1 || !foundPre2 {
		t.Fatalf("expected both protected B1 and latest pre_restore in ListBackups, got %+v", listed)
	}
}
