package registry

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
)

func TestKiroTypedSnapshotsRestoreWithoutReplacingDatabase(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"baseline", "snapshot", "single_change", "multi_unspecified", "multi_file"} {
		t.Run(route, func(t *testing.T) {
			dataDir := t.TempDir()
			snapDir := filepath.Join(dataDir, "snapshots")
			dbPath := filepath.Join(dataDir, "data.sqlite3")
			db, err := sql.Open("sqlite3", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(`CREATE TABLE auth_kv(key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE state(key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE conversations(id TEXT PRIMARY KEY, body TEXT);
INSERT INTO conversations VALUES ('keep', 'conversation stays');
INSERT INTO auth_kv VALUES ('unrelated', 'preserved');`)
			_ = db.Close()
			if err != nil {
				t.Fatal(err)
			}
			before := kiroCLISnapshot{AuthKV: map[string]string{kiroCLITokenKeys[0]: "before"}, State: map[string]string{}}
			after := kiroCLISnapshot{AuthKV: map[string]string{kiroCLITokenKeys[0]: "after"}, State: map[string]string{}}
			if err := writeKiroCLISnapshot(dbPath, before); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(before)
			snap, err := appcfg.CreateRawSnapshotBytes(snapDir, "kiro", dbPath, ".kiro_cli_snap.json", raw, 1)
			if err != nil {
				t.Fatal(err)
			}
			base, ok := appcfg.GetBaselineSnapshot(snapDir, "kiro", dbPath)
			if !ok || base.Kind != "kiro_cli_sqlite" || snap.Kind != "kiro_cli_sqlite" {
				t.Fatalf("typed snapshot metadata missing: %+v %+v", base, snap)
			}
			if err := writeKiroCLISnapshot(dbPath, after); err != nil {
				t.Fatal(err)
			}
			var undo appcfg.ChangeRecord
			switch route {
			case "baseline":
				undo, err = appcfg.RestoreBaseline(snapDir, dataDir, "kiro", "Kiro", "test", "Test", dbPath, 1)
			case "snapshot":
				err = appcfg.RestoreSnapshot(snapDir, "kiro", snap.SnapPath, dbPath, 1)
			default:
				rec := appcfg.ChangeRecord{AgentID: "kiro", TargetPath: dbPath, SnapshotPath: snap.SnapPath}
				if route != "single_change" {
					kind := ""
					if route == "multi_file" {
						kind = "file"
					}
					rec.Files = []appcfg.RollbackFileEntry{{TargetPath: dbPath, SnapshotPath: snap.SnapPath, ExistedBefore: true, Kind: kind}}
				}
				undo, err = appcfg.RollbackChange(snapDir, dataDir, rec, 1)
			}
			if err != nil {
				t.Fatal(err)
			}
			assertKiroDBState(t, dbPath, "before")
			if route != "snapshot" {
				if len(undo.Files) != 1 || undo.Files[0].Kind != "kiro_cli_sqlite" {
					t.Fatalf("rollback lost snapshot type: %+v", undo)
				}
				if _, err := appcfg.RollbackChange(snapDir, dataDir, undo, 1); err != nil {
					t.Fatal(err)
				}
				assertKiroDBState(t, dbPath, "after")
			}
		})
	}
}

func assertKiroDBState(t *testing.T, dbPath, want string) {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for query, expected := range map[string]string{
		`SELECT value FROM auth_kv WHERE key='kirocli:social:token'`: want,
		`SELECT value FROM auth_kv WHERE key='unrelated'`:            "preserved",
		`SELECT body FROM conversations WHERE id='keep'`:             "conversation stays",
		`PRAGMA integrity_check`:                                     "ok",
	} {
		var got string
		if err := db.QueryRow(query).Scan(&got); err != nil || got != expected {
			t.Fatalf("%s: got=%q want=%q err=%v", query, got, expected, err)
		}
	}
}

func TestCopilotJSONCCaptureAndSwitch(t *testing.T) {
	t.Parallel()
	env := makeTestEnv(t)
	dataDir, snapDir := t.TempDir(), t.TempDir()
	configPath := env.JoinHome(".copilot", "config.json")
	jsonc := "{\n// retain account settings\n\"last_logged_in_user\":{\"login\":\"alice\",\"host\":\"https://github.com\"},\n}\n"
	writeTestFile(t, env.JoinHome(".copilot", "hosts.json"), []byte(`{"github.com":{"user":"alice","oauth_token":"test-only-token"}}`))
	writeTestFile(t, configPath, []byte(jsonc))
	spec, _ := FindSpec("copilot")
	saved, err := CaptureCurrentAccount(dataDir, DiscoveredAgent{Spec: spec, Env: env, Installed: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, configPath, []byte(`{"user":"bob"}`))
	if _, err := SwitchToSavedAccount(dataDir, snapDir, 10, saved, env); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(configPath)
	if string(got) != jsonc {
		t.Fatalf("JSONC not preserved: %s", got)
	}
	for _, bad := range []string{`{"user":`, `{} /* unclosed`, `{"user":nu/*split*/ll}`} {
		broken := saved
		broken.Files = append([]SavedOAuthFile(nil), saved.Files...)
		for i := range broken.Files {
			if broken.Files[i].RelKey == "copilot_config" {
				broken.Files[i].Content = bad
			}
		}
		if _, err := SwitchToSavedAccount(dataDir, snapDir, 10, broken, env); err == nil {
			t.Fatalf("accepted invalid JSONC: %s", bad)
		}
		got, _ = os.ReadFile(configPath)
		if string(got) != jsonc {
			t.Fatal("failed validation modified existing config")
		}
	}
	writeTestFile(t, configPath, []byte(`{} /* unclosed`))
	if _, err := CaptureCurrentAccount(dataDir, DiscoveredAgent{Spec: spec, Env: env, Installed: true}, ""); err == nil {
		t.Fatal("captured malformed credential bundle")
	}
}

func TestOpenCodeDirectPreservesJSONCComments(t *testing.T) {
	t.Parallel()
	home, snapDir := t.TempDir(), t.TempDir()
	configPath := filepath.Join(home, ".config", "opencode", "opencode.jsonc")
	src := "{\n// top comment\n\"model\":\"openai/gpt-test\",\n\"provider\":{\"openai\":{\"options\":{/* keep options note */}}},\n/* MCP note */\"mcp\":{}\n}\n"
	mustWriteFile(t, configPath, src)
	ag := makeTestAgent(t, "opencode", home)
	gwURL := "http://127.0.0.1:18787/proxy/windows:opencode"
	for _, mode := range []appcfg.RouteMode{appcfg.RouteRouting, appcfg.RouteDirect} {
		if err := ConfigureGatewayRouteWithAuth(ag, mode, gwURL, "agentdeck-gateway", "", "", snapDir, 10); err != nil {
			t.Fatal(err)
		}
	}
	got := mustReadFile(t, configPath)
	for _, comment := range []string{"// top comment", "/* keep options note */", "/* MCP note */"} {
		if !strings.Contains(got, comment) {
			t.Fatalf("lost comment %q: %s", comment, got)
		}
	}
	if vis := ReadVisualConfig(ag); vis.BaseURL != "" || vis.APIKey != "" {
		t.Fatalf("gateway overrides remain: %+v", vis)
	}
}
