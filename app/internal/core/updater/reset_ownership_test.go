package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResetPreservesUnregisteredCacheAndTemp(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "shared")
	os.MkdirAll(root, 0700)
	meta := `{"layoutVersion":1,"appVersion":"1","coreEngine":"Turso Rust","analyticsEngine":"DuckDB","kvEngine":"CockroachDB Pebble v2"}`
	os.WriteFile(filepath.Join(root, "meta.json"), []byte(meta), 0600)
	for _, rel := range []string{"cache/user_notes.txt", "tmp/agent_deck_personal/user_notes.txt"} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0700)
		os.WriteFile(p, []byte("unknown user content"), 0600)
	}
	plan, err := PlanResetData(root, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range plan.Targets {
		if tg.Path == filepath.Join(root, "cache") || tg.Path == filepath.Join(root, "tmp", "agent_deck_personal") {
			t.Errorf("unknown user files scheduled for recursive deletion: %s", tg.Path)
		}
	}
}
