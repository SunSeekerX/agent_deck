package registry

import (
	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fix14Write(t *testing.T, p, s string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestFix14VSCodeProfileDoesNotSwitchCopilotCLI(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	config := filepath.Join(home, "mcp.json")
	hosts := filepath.Join(home, ".copilot", "hosts.json")
	fix14Write(t, config, `{"servers":{}}`)
	fix14Write(t, hosts, `{"github.com":{"user":"A","oauth_token":"A"}}`)
	spec := AgentSpec{ID: "vscode_copilot", Name: "VS Code Copilot"}
	f := ConfigFileSpec{Role: "mcp", RelPath: "mcp.json", Editable: true, Primary: true, Format: formats.FormatJSON}
	ag := DiscoveredAgent{Spec: spec, Env: envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}, Files: []DiscoveredFile{{Spec: f, AbsPath: config, Format: formats.FormatJSON}}, PrimaryConfigPath: config}
	prof, e := CaptureCurrentConfigProfile(filepath.Join(root, "data"), ag, "VS Code", "")
	if e != nil {
		t.Fatal(e)
	}
	fix14Write(t, hosts, `{"github.com":{"user":"B","oauth_token":"B"}}`)
	_, e = SwitchToConfigProfile(filepath.Join(root, "data"), filepath.Join(root, "snap"), 10, prof, ag)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(hosts)
	if !strings.Contains(string(b), `"B"`) {
		t.Fatalf("VS Code profile overwrote separate Copilot CLI auth: %s", b)
	}
}
func TestFix14ProfileAndAccountSwitchCannotInterleave(t *testing.T) {
	root := t.TempDir()
	ag := makeTempGeminiAgent(t, filepath.Join(root, "home"))
	creds := ag.Env.JoinHome(".gemini", "oauth_creds.json")
	accounts := ag.Env.JoinHome(".gemini", "google_accounts.json")
	fix14Write(t, ag.Files[1].AbsPath, `{}`)
	fix14Write(t, creds, `{"access_token":"A","refresh_token":"A"}`)
	fix14Write(t, accounts, `{"active":"A"}`)
	prof, e := CaptureCurrentConfigProfile(filepath.Join(root, "data"), ag, "A", "")
	if e != nil {
		t.Fatal(e)
	}
	old := profileWriteFileFn
	defer func() { profileWriteFileFn = old }()
	entered, release := make(chan struct{}), make(chan struct{})
	profileWriteFileFn = func(p string, b []byte, mode os.FileMode) error {
		e := appcfg.AtomicWriteFile(p, b, mode)
		if p == creds && e == nil {
			close(entered)
			<-release
		}
		return e
	}
	done := make(chan error, 1)
	go func() {
		_, e := SwitchToConfigProfile(filepath.Join(root, "data"), filepath.Join(root, "snap"), 10, prof, ag)
		done <- e
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("profile did not reach credential write")
	}
	target := SavedOAuthAccount{ID: "B", AgentID: "gemini", Files: []SavedOAuthFile{{RelKey: "gemini_oauth_creds", Content: `{"access_token":"B","refresh_token":"B"}`}, {RelKey: "gemini_accounts", Content: `{"active":"B"}`}}}
	accountDone := make(chan error, 1)
	go func() {
		_, err := SwitchToSavedAccount(filepath.Join(root, "data"), filepath.Join(root, "snap"), 10, target, ag.Env)
		accountDone <- err
	}()
	select {
	case <-accountDone:
		close(release)
		<-done
		t.Fatal("account switch escaped profile transaction")
	case <-time.After(40 * time.Millisecond):
	}
	close(release)
	e = <-accountDone
	pe := <-done
	if e != nil || pe != nil {
		t.Fatalf("unexpected write errors: %v %v", e, pe)
	}
	c, _ := os.ReadFile(creds)
	a, _ := os.ReadFile(accounts)
	if strings.Contains(string(c), `"B"`) && strings.Contains(string(a), `"A"`) {
		t.Fatalf("both switches succeeded but identity is mixed: creds=%s accounts=%s", c, a)
	}
}
func TestFix14KiroProfileIncludesClientRegistration(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	token := filepath.Join(home, ".aws", "sso", "cache", "kiro-auth-token.json")
	reg := filepath.Join(filepath.Dir(token), "hashA.json")
	fix14Write(t, token, `{"accessToken":"A","refreshToken":"A","clientIdHash":"hashA","authMethod":"idc"}`)
	fix14Write(t, reg, `{"clientId":"clientA","clientSecret":"secretA"}`)
	ag := DiscoveredAgent{Spec: AgentSpec{ID: "kiro", Name: "Kiro"}, Env: envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}}
	prof, e := CaptureCurrentConfigProfile(filepath.Join(root, "data"), ag, "A", "")
	if e != nil {
		t.Fatal(e)
	}
	os.Remove(reg)
	fix14Write(t, token, `{"accessToken":"B","clientIdHash":"hashB"}`)
	_, e = SwitchToConfigProfile(filepath.Join(root, "data"), filepath.Join(root, "snap"), 10, prof, ag)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(reg); e != nil {
		t.Fatal("profile restored token referring to hashA, but its client registration was never saved/restored")
	}
}

func TestFix14OldProfilesRemainRecognizableAfterUpgrade(t *testing.T) {
	root := t.TempDir()
	ag := makeTempGeminiAgent(t, filepath.Join(root, "home"))
	fix14Write(t, ag.Files[0].AbsPath, "GEMINI_API_KEY=old_profile\n")
	fix14Write(t, ag.Files[1].AbsPath, `{}`)
	files := []ConfigProfileFile{{Role: ag.Files[0].Spec.Role, RelPath: ag.Files[0].Spec.RelPath, Format: formats.FormatEnv, Exists: true, Content: "GEMINI_API_KEY=old_profile\n"}, {Role: ag.Files[1].Spec.Role, RelPath: ag.Files[1].Spec.RelPath, Format: formats.FormatJSON, Exists: true, Content: `{}`}}
	prof := ConfigProfile{ID: "old_v1", AgentID: ag.Spec.ID, EnvID: ag.Env.ID, Name: "pre-upgrade", Files: files, Fingerprint: ComputeConfigFilesFingerprint(files)}
	if _, e := SwitchToConfigProfile(filepath.Join(root, "data"), filepath.Join(root, "snap"), 10, prof, ag); e != nil {
		t.Fatal(e)
	}
	RefreshAgentConfigFingerprint(&ag)
	if MatchActiveConfigProfile(ag, []ConfigProfile{prof}) == nil {
		t.Fatalf("successful old profile can never match current state: old=%s now=%s", prof.Fingerprint, ag.ConfigFingerprint)
	}
}

func TestFix14KiroCLILogicalSnapshotAndRollback(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	dbPath := filepath.Join(home, "AppData", "Local", "kiro-cli", "data.sqlite3")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE auth_kv(key TEXT PRIMARY KEY,value TEXT); CREATE TABLE state(key TEXT PRIMARY KEY,value TEXT); INSERT INTO state VALUES('unrelated','keep')`); err != nil {
		t.Fatal(err)
	}
	if err = writeKiroCLISnapshot(dbPath, kiroCLISnapshot{AuthKV: map[string]string{kiroCLITokenKeys[0]: "A"}, State: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, "settings.json")
	fix14Write(t, cfg, `{}`)
	ag := DiscoveredAgent{Spec: AgentSpec{ID: "kiro_cli"}, Env: envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}, Files: []DiscoveredFile{{Spec: ConfigFileSpec{Role: "settings", RelPath: "settings.json", Editable: true, Primary: true, Format: formats.FormatJSON}, AbsPath: cfg, Format: formats.FormatJSON}}}
	prof, err := CaptureCurrentConfigProfile(filepath.Join(root, "data"), ag, "A", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = writeKiroCLISnapshot(dbPath, kiroCLISnapshot{AuthKV: map[string]string{kiroCLITokenKeys[0]: "B"}, State: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	res, err := SwitchToConfigProfile(filepath.Join(root, "data"), filepath.Join(root, "snaps"), 5, prof, ag)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readKiroCLISnapshot(dbPath)
	if err != nil || got.AuthKV[kiroCLITokenKeys[0]] != "A" {
		t.Fatalf("CLI identity not restored: %+v %v", got, err)
	}
	var unrelated string
	if err = db.QueryRow(`SELECT value FROM state WHERE key='unrelated'`).Scan(&unrelated); err != nil || unrelated != "keep" {
		t.Fatalf("unrelated CLI state changed: %q %v", unrelated, err)
	}
	found := false
	for _, entry := range res.RollbackFiles {
		if entry.Kind == "kiro_cli_sqlite" {
			found = true
			if _, err = rollbackKiroCLISQLite(filepath.Join(root, "snaps"), "kiro", entry, 5); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found {
		t.Fatal("no logical CLI rollback entry")
	}
	got, err = readKiroCLISnapshot(dbPath)
	if err != nil || got.AuthKV[kiroCLITokenKeys[0]] != "B" {
		t.Fatal("CLI rollback did not restore B")
	}
	// Force a later file write to fail after the database changed; the transaction must restore B.
	for i, f := range prof.Files {
		if f.Role == "kiro_cli_sqlite" {
			prof.Files[0], prof.Files[i] = prof.Files[i], prof.Files[0]
			break
		}
	}
	old := profileWriteFileFn
	defer func() { profileWriteFileFn = old }()
	profileWriteFileFn = func(path string, b []byte, mode os.FileMode) error {
		if path == cfg {
			return errors.New("injected write failure")
		}
		return appcfg.AtomicWriteFile(path, b, mode)
	}
	if _, err = SwitchToConfigProfile(filepath.Join(root, "data"), filepath.Join(root, "snaps"), 5, prof, ag); err == nil {
		t.Fatal("missing injected failure")
	}
	got, err = readKiroCLISnapshot(dbPath)
	if err != nil || got.AuthKV[kiroCLITokenKeys[0]] != "B" {
		t.Fatal("failed profile switch left changed CLI identity")
	}
}
