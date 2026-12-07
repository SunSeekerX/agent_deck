package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

func codexDraftFixture(t *testing.T) (*ConfigDraft, string, string) {
	t.Helper()
	dir := t.TempDir()
	configPath, authPath := filepath.Join(dir, "config.toml"), filepath.Join(dir, "auth.json")
	config := "model = \"old\"\nmodel_provider = \"custom\"\n[model_providers.custom]\nbase_url = \"https://relay.example/v1\"\nwire_api = \"responses\"\nrequires_openai_auth = true\n[mcp_servers.demo]\nstartup_timeout_sec = 30\n"
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authPath, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"old-key","other":"keep"}`), 0600); err != nil {
		t.Fatal(err)
	}
	spec, _ := FindSpec("codex")
	ag := DiscoveredAgent{Spec: spec, Env: envscan.Environment{ID: "test", HomeDir: dir}, PrimaryConfigPath: configPath,
		Files: []DiscoveredFile{{Spec: ConfigFileSpec{Role: "config", Editable: true, Primary: true}, AbsPath: configPath, Format: formats.FormatTOML}}}
	draft, err := LoadConfigDraft(ag)
	if err != nil {
		t.Fatal(err)
	}
	return draft, configPath, authPath
}

func TestConfigDraftSharesVisualAndRawChanges(t *testing.T) {
	d, configPath, authPath := codexDraftFixture(t)
	v, err := d.Visual()
	if err != nil {
		t.Fatal(err)
	}
	v.Model = "visual-first"
	if err := d.ApplyVisual(v); err != nil {
		t.Fatal(err)
	}
	f, _ := d.File(configPath)
	raw := strings.Replace(f.Content, `model = "visual-first"`, `model = "raw-last"`, 1)
	raw = strings.Replace(raw, "startup_timeout_sec = 30", "startup_timeout_sec = 45", 1)
	if err := d.SetText(configPath, raw); err != nil {
		t.Fatal(err)
	}
	v, err = d.Visual()
	if err != nil || v.Model != "raw-last" {
		t.Fatalf("raw -> visual: %+v %v", v, err)
	}
	v.APIKey, v.ReplaceProviderAuth = "new-key", true
	if err := d.ApplyVisual(v); err != nil {
		t.Fatal(err)
	}
	onDisk, _ := os.ReadFile(authPath)
	if strings.Contains(string(onDisk), "new-key") {
		t.Fatal("draft wrote credentials before save")
	}
	if _, err := d.Save(filepath.Join(t.TempDir(), "snaps"), 10); err != nil {
		t.Fatal(err)
	}
	final, _ := os.ReadFile(configPath)
	auth, _ := os.ReadFile(authPath)
	if !strings.Contains(string(final), `model = "raw-last"`) || !strings.Contains(string(final), "startup_timeout_sec = 45") || !strings.Contains(string(auth), "new-key") || !strings.Contains(string(auth), "keep") {
		t.Fatalf("combined draft lost content: config=%s auth=%s", final, auth)
	}
}

func TestConfigDraftSaveRollbackAndExternalChange(t *testing.T) {
	d, configPath, authPath := codexDraftFixture(t)
	beforeConfig, _ := os.ReadFile(configPath)
	beforeAuth, _ := os.ReadFile(authPath)
	v, _ := d.Visual()
	v.Model, v.APIKey, v.ReplaceProviderAuth = "next", "next-key", true
	if err := d.ApplyVisual(v); err != nil {
		t.Fatal(err)
	}
	oldWrite := profileWriteFileFn
	t.Cleanup(func() { profileWriteFileFn = oldWrite })
	profileWriteFileFn = func(path string, content []byte, mode os.FileMode) error {
		if path == authPath {
			return errors.New("injected auth write failure")
		}
		return oldWrite(path, content, mode)
	}
	if _, err := d.Save(t.TempDir(), 10); err == nil {
		t.Fatal("expected save failure")
	}
	afterConfig, _ := os.ReadFile(configPath)
	afterAuth, _ := os.ReadFile(authPath)
	if string(afterConfig) != string(beforeConfig) || string(afterAuth) != string(beforeAuth) {
		t.Fatal("partial configuration survived failed save")
	}
	profileWriteFileFn = oldWrite
	if err := os.WriteFile(configPath, []byte("model = \"external\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Save(t.TempDir(), 10); err == nil {
		t.Fatal("expected external-change conflict")
	}
	afterAuth, _ = os.ReadFile(authPath)
	if string(afterAuth) != string(beforeAuth) {
		t.Fatal("conflicted save changed credentials")
	}
}

func TestConfigDraftRejectsInvalidCompanionWithoutPartialEdits(t *testing.T) {
	d, configPath, authPath := codexDraftFixture(t)
	f, _ := d.File(configPath)
	if err := d.SetText(authPath, "{broken"); err != nil {
		t.Fatal(err)
	}
	v := VisualConfig{BaseURL: "https://relay.example/v1", Model: "next", APIKey: "new-key", AuthMode: "api_key", ReplaceProviderAuth: true}
	if err := d.ApplyVisual(v); err == nil {
		t.Fatal("expected invalid auth to reject visual edit")
	}
	after, _ := d.File(configPath)
	if after.Content != f.Content {
		t.Fatal("failed visual edit changed the other draft file")
	}
}
