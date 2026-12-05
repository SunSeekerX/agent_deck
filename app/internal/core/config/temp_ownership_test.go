package appcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanupPreservesUnregisteredTempDirectories(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "update_stage_personal")
	os.Mkdir(p, 0700)
	os.WriteFile(filepath.Join(p, "user_notes.txt"), []byte("unrelated user data"), 0600)
	old := time.Now().Add(-30 * 24 * time.Hour)
	os.Chtimes(p, old, old)
	n := CleanupStaleTempFiles(dir, 7*24*time.Hour)
	if n != 0 {
		t.Errorf("deleted unknown directory based solely on prefix: %s", p)
	}
}
func TestDevelopmentRootRequiresProjectIdentity(t *testing.T) {
	t.Setenv("AGENT_DECK_HOME", "")
	t.Setenv("AGENT_DECK_USE_REAL_DATA", "")
	dir := t.TempDir()
	unrelated := filepath.Join(dir, "unrelated")
	actual := filepath.Join(dir, "agent_deck")
	for _, d := range []string{unrelated, actual} {
		os.MkdirAll(filepath.Join(d, "app"), 0700)
	}
	os.WriteFile(filepath.Join(unrelated, "package.json"), []byte(`{"name":"unrelated"}`), 0600)
	os.WriteFile(filepath.Join(unrelated, "app", "go.mod"), []byte("module unrelated\n"), 0600)
	os.WriteFile(filepath.Join(actual, "package.json"), []byte(`{"name":"agent_deck"}`), 0600)
	os.WriteFile(filepath.Join(actual, "app", "go.mod"), []byte("module agent_deck\n"), 0600)
	got, err := ResolveLayout(LayoutOptions{DevMode: true, WorkDir: unrelated, ExeDir: filepath.Join(actual, "app")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Root != filepath.Join(actual, "dev_data") {
		t.Errorf("developer binary stores data under unrelated working project: %s", got.Root)
	}
}

func TestTemporaryCleanupRetainsModifiedAndUnregisteredSiblings(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "agent_deck_env_uac_example")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, name := range []string{"registered.ps1", "changed.ps1", "personal.txt"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("owned"), 0600); err != nil {
			t.Fatal(err)
		}
		if name != "personal.txt" {
			if err := RecordTemporaryFiles(path); err != nil {
				t.Fatal(err)
			}
			var record tempOwnerRecord
			raw, _ := os.ReadFile(path + tempOwnerSuffix)
			if err := json.Unmarshal(raw, &record); err != nil {
				t.Fatal(err)
			}
			record.RecordedAt = old
			raw, _ = json.Marshal(record)
			if err := os.WriteFile(path+tempOwnerSuffix, raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if name == "changed.ps1" {
			if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if n := CleanupStaleTempFiles(root, 24*time.Hour); n != 1 {
		t.Fatalf("removed=%d want 1", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "registered.ps1")); !os.IsNotExist(err) {
		t.Fatal("registered unchanged file survived")
	}
	for _, name := range []string{"changed.ps1", "personal.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("unknown/modified file lost: %s", name)
		}
	}
}
