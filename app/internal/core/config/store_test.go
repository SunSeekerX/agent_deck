package appcfg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSaveAndCorruptProtection(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	res, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("missing config should return defaults: %v", err)
	}
	if res.Found {
		t.Fatal("expected Found=false for nonexistent file")
	}

	cfg := res.Config
	cfg.Theme = string(AppearanceDark)
	cfg.Gateway.ListenAddr = "127.0.0.1:19999"
	cfg.Profiles = append(cfg.Profiles, ProviderProfile{
		ID:       "p1",
		AgentID:  "claude",
		Name:     "Anthropic Official",
		Protocol: ProtocolAnthropicMessages,
		BaseURL:  "https://api.anthropic.com",
		Model:    "claude-sonnet-4-5",
	})
	if err := SaveAtomic(cfgPath, cfg); err != nil {
		t.Fatalf("SaveAtomic failed: %v", err)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after save failed: %v", err)
	}
	if !loaded.Found || loaded.Config.Theme != "dark" || len(loaded.Config.Profiles) != 1 {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}

	// Corrupt config must return error without overwriting file
	if err := os.WriteFile(cfgPath, []byte("[[broken toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(cfgPath); err == nil {
		t.Fatal("expected error for corrupt config")
	}
}

func TestSnapshotsCreateListRestoreAndPrune(t *testing.T) {
	dir := t.TempDir()
	snapDir := filepath.Join(dir, "snapshots")
	target := filepath.Join(dir, "settings.json")

	if err := os.WriteFile(target, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	snap1, err := CreateSnapshot(snapDir, "claude", target, 2)
	if err != nil || snap1.SnapPath == "" {
		t.Fatalf("CreateSnapshot 1 failed: %v", err)
	}
	if err := os.WriteFile(target, []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSnapshot(snapDir, "claude", target, 2); err != nil {
		t.Fatalf("CreateSnapshot 2 failed: %v", err)
	}
	if err := os.WriteFile(target, []byte(`{"v":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSnapshot(snapDir, "claude", target, 2); err != nil {
		t.Fatalf("CreateSnapshot 3 failed: %v", err)
	}

	snaps, err := ListSnapshots(snapDir, "claude", target)
	if err != nil {
		t.Fatalf("ListSnapshots failed: %v", err)
	}
	// 1 份永不清理的初始默认备份 (v1) + 2 份滚动快照 (v3, v2)
	if len(snaps) != 3 || !snaps[0].IsBaseline {
		t.Fatalf("expected 1 baseline + 2 rolling snapshots, got %d (%+v)", len(snaps), snaps)
	}

	// Restore older remaining rolling snapshot (v2)
	oldest := snaps[len(snaps)-1]
	if err := RestoreSnapshot(snapDir, "claude", oldest.SnapPath, target, 5); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"v":2}` {
		t.Fatalf("expected restored v2, got %s", string(got))
	}
}
