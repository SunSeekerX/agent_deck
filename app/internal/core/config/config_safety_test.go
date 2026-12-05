package appcfg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuditMultiFileTransactionalRollbackAndDeleteCreated(t *testing.T) {
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snaps")
	dataDir := filepath.Join(tmp, "data")

	existingTarget := filepath.Join(tmp, "target_existing.json")
	createdTarget := filepath.Join(tmp, "target_created.json")

	if err := os.WriteFile(existingTarget, []byte(`{"account":"old@example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := CreateSnapshot(snapDir, "gemini", existingTarget, 10)
	if err != nil {
		t.Fatalf("CreateSnapshot failed: %v", err)
	}

	// 模拟切号写入两个文件：一个覆写已有文件，一个新建原本不存在的文件
	if err := os.WriteFile(existingTarget, []byte(`{"account":"new@example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(createdTarget, []byte(`{"token":"new-tok"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := ChangeRecord{
		Category:   "account",
		Action:     "切换 OAuth 账号",
		AgentID:    "gemini",
		AgentName:  "Gemini CLI",
		TargetPath: existingTarget,
		Files: []RollbackFileEntry{
			{TargetPath: existingTarget, SnapshotPath: snap.SnapPath, ExistedBefore: true},
			{TargetPath: createdTarget, ExistedBefore: false},
		},
	}

	rbRec, err := RollbackChange(snapDir, dataDir, rec, 10)
	if err != nil {
		t.Fatalf("RollbackChange multi-file failed: %v", err)
	}
	if !rbRec.CanRollback || len(rbRec.Files) != 2 {
		t.Fatalf("expected rollback record with 2 undo entries, got %+v", rbRec)
	}

	gotExisting, err := os.ReadFile(existingTarget)
	if err != nil {
		t.Fatalf("read restored existing target failed: %v", err)
	}
	if string(gotExisting) != `{"account":"old@example.com"}` {
		t.Fatalf("expected old content restored, got %s", string(gotExisting))
	}
	if _, err := os.Stat(createdTarget); !os.IsNotExist(err) {
		t.Fatalf("expected newly-created target removed on rollback, got stat err=%v", err)
	}
}

func TestAuditRollbackAbortsWhenPreRollbackBackupFails(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	target := filepath.Join(tmp, "settings.json")
	snapFile := filepath.Join(tmp, "snap.json")

	if err := os.WriteFile(target, []byte(`{"v":"current"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snapFile, []byte(`{"v":"before"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 将 snapDir 指向一个普通文件，迫使回退前备份失败
	badSnapDir := filepath.Join(tmp, "not_a_dir")
	if err := os.WriteFile(badSnapDir, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := RollbackChange(badSnapDir, dataDir, ChangeRecord{
		AgentID:      "claude",
		TargetPath:   target,
		SnapshotPath: snapFile,
	}, 10)
	if err == nil {
		t.Fatal("expected rollback to fail when pre-rollback snapshot cannot be created")
	}

	got, rerr := os.ReadFile(target)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != `{"v":"current"}` {
		t.Fatalf("expected target untouched when pre-rollback backup failed, got %s", string(got))
	}
}

func TestAuditAtomicWritePreservesTargetAndWritesBak(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(cfgPath, []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatalf("AtomicWriteFile failed: %v", err)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"v":2}` {
		t.Fatalf("expected v=2, got %s", string(got))
	}
	bak, err := os.ReadFile(cfgPath + ".bak")
	if err != nil {
		t.Fatalf("expected .bak file created: %v", err)
	}
	if string(bak) != `{"v":1}` {
		t.Fatalf("expected .bak to hold previous version, got %s", string(bak))
	}

	// 将同名 .bak 替换为目录以触发 .bak 写入失败：不得静默忽略或损坏原配置
	_ = os.Remove(cfgPath + ".bak")
	if err := os.MkdirAll(cfgPath+".bak", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(cfgPath, []byte(`{"v":3}`), 0o600); err == nil {
		t.Fatal("expected AtomicWriteFile to fail when .bak cannot be written")
	}
	afterFail, _ := os.ReadFile(cfgPath)
	if string(afterFail) != `{"v":2}` {
		t.Fatalf("expected original file preserved intact after .bak failure, got %s", string(afterFail))
	}
}
