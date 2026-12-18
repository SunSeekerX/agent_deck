package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func newConfigDraftEditor(t *testing.T) (*Module, string, string) {
	t.Helper()
	dir := t.TempDir()
	configPath, authPath := filepath.Join(dir, "config.toml"), filepath.Join(dir, "auth.json")
	if err := os.WriteFile(configPath, []byte("model = \"old\"\nmodel_provider = \"custom\"\n[model_providers.custom]\nbase_url = \"https://relay.example/v1\"\nwire_api = \"responses\"\nrequires_openai_auth = true\n[mcp_servers.demo]\nstartup_timeout_sec = 30\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authPath, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"fixture-key","other":"old"}`), 0600); err != nil {
		t.Fatal(err)
	}
	h := newStubAgentsHost(false)
	h.snapDir = filepath.Join(dir, "snapshots")
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	spec, _ := registry.FindSpec("codex")
	ag := registry.DiscoveredAgent{Key: "draft-codex", Spec: spec, Env: h.envs[0], PrimaryConfigPath: configPath, Files: []registry.DiscoveredFile{
		{Spec: registry.ConfigFileSpec{Role: "config", Primary: true, Editable: true}, AbsPath: configPath, Format: formats.FormatTOML},
		{Spec: registry.ConfigFileSpec{Role: "auth", Editable: true}, AbsPath: authPath, Format: formats.FormatJSON},
	}}
	ag.Visual = registry.ReadVisualConfig(ag)
	m.SetAgents([]registry.DiscoveredAgent{ag})
	m.OpenAgentEditor(ag.Key, 0)
	return m, configPath, authPath
}

func TestEditorDraftLatestFieldEditWinsAcrossModesAndFiles(t *testing.T) {
	m, configPath, authPath := newConfigDraftEditor(t)
	m.editorDrawer.Model = "basic-first"
	m.bumpEditor()
	if !strings.Contains(m.editorDrawer.EditBuf.String(), `model = "basic-first"`) {
		t.Fatal("basic edit was not projected into source draft")
	}
	var model visualParamItem
	for _, sec := range m.editorDrawer.cachedVisualParamSections() {
		for _, it := range sec.Items {
			if it.Key == "model" && it.Section == "" {
				model = it
			}
		}
	}
	m.applyVisualParamEdit(model, "params-second", false)
	if m.editorDrawer.Model != "params-second" {
		t.Fatal("parameter edit did not update basic field")
	}
	m.editorDrawer.EditBuf.Set(strings.ReplaceAll(m.editorDrawer.EditBuf.String(), "params-second", "source-third"))
	if !m.syncEditorRawDraft() || m.editorDrawer.Model != "source-third" {
		t.Fatal("source edit did not update basic field")
	}
	m.switchEditorFileAt(1)
	m.editorDrawer.EditBuf.Set(strings.ReplaceAll(m.editorDrawer.EditBuf.String(), `"old"`, `"auth-draft"`))
	m.syncEditorRawDraft()
	m.switchEditorFileAt(0)
	if !strings.Contains(m.editorDrawer.EditBuf.String(), "source-third") {
		t.Fatal("switching config files lost the first draft")
	}
	m.editorDrawer.Model = "basic-last"
	m.bumpEditor()
	m.editorDrawer.SubTab = 1
	m.saveEditorConfig(false)
	if m.editorDrawer.ValidationErr != "" {
		t.Fatal(m.editorDrawer.ValidationErr)
	}
	config, _ := os.ReadFile(configPath)
	auth, _ := os.ReadFile(authPath)
	if !strings.Contains(string(config), `model = "basic-last"`) || !strings.Contains(string(auth), "auth-draft") {
		t.Fatalf("unified save lost edits: %s %s", config, auth)
	}
	if m.editorDrawer.EditBuf.Modified() {
		t.Fatal("saved source buffer is still marked modified")
	}
}

func TestEditorDraftSaveConflictRetainsUnsavedContent(t *testing.T) {
	m, configPath, _ := newConfigDraftEditor(t)
	m.editorDrawer.Model = "unsaved"
	m.bumpEditor()
	if err := os.WriteFile(configPath, []byte("model = \"external\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m.saveEditorConfig(true)
	if m.editorDrawer.ValidationErr == "" || !m.editorDrawer.Open {
		t.Fatal("conflict must preserve dialog and report failure")
	}
	if !strings.Contains(m.editorDrawer.EditBuf.String(), "unsaved") {
		t.Fatal("conflict discarded draft")
	}
	raw, _ := os.ReadFile(configPath)
	if string(raw) != "model = \"external\"\n" {
		t.Fatal("conflict overwrote externally modified config")
	}
}

func TestEditorDraftMountedSourceSynchronizesBasicFields(t *testing.T) {
	m, configPath, _ := newConfigDraftEditor(t)
	m.editorDrawer.SubTab = 1
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() { m.renderEditorDrawer(p) }, 1280, 850)
	tt.Advance(350 * time.Millisecond)
	if m.privacyMask() {
		if err := tt.Click(i18n.T("t_privacy_action_reveal_edit")); err != nil {
			t.Fatalf("click reveal-edit failed: %v", err)
		}
		tt.Frame()
	}
	m.editorDrawer.EditBuf.Set(strings.Replace(m.editorDrawer.EditBuf.String(), `model = "old"`, `model = "source-latest"`, 1))
	tt.Frame()
	if m.editorDrawer.Model != "source-latest" {
		t.Fatalf("mounted source watcher did not synchronize fields: %q", m.editorDrawer.Model)
	}
	if err := tt.Click(i18n.T("t_agents_action_save")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	raw, _ := os.ReadFile(configPath)
	if !strings.Contains(string(raw), `model = "source-latest"`) {
		t.Fatalf("raw-tab save lost latest edit: %s", raw)
	}
}

func TestEditorDraftInvalidParameterBlocksSaveFromAnotherFile(t *testing.T) {
	m, configPath, authPath := newConfigDraftEditor(t)
	before, _ := os.ReadFile(configPath)
	for _, sec := range m.editorDrawer.cachedVisualParamSections() {
		for _, item := range sec.Items {
			if item.Key == "startup_timeout_sec" {
				m.applyVisualParamEdit(item, "30s", false)
			}
		}
	}
	m.switchEditorFileAt(1)
	m.editorDrawer.EditBuf.Set(strings.ReplaceAll(m.editorDrawer.EditBuf.String(), `"old"`, `"changed"`))
	m.syncEditorRawDraft()
	m.saveEditorConfig(false)
	if m.editorDrawer.ValidationErr == "" {
		t.Fatal("invalid parameter in inactive file did not block save")
	}
	after, _ := os.ReadFile(configPath)
	auth, _ := os.ReadFile(authPath)
	if string(after) != string(before) || strings.Contains(string(auth), "changed") {
		t.Fatal("invalid draft partially saved")
	}
	m.switchEditorFileAt(0)
	if len(m.editorDrawer.ParamDraftValues) != 1 {
		t.Fatal("invalid numeric input was discarded across file switches")
	}
}

func TestEditorDraftVisualInputKeepsFocusAndSourceSync(t *testing.T) {
	m, _, _ := newConfigDraftEditor(t)
	p := uikit.PaletteFor(false)
	ag, _, _ := m.findAgentByKey(m.editorDrawer.AgentKey)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.renderEditorVisualBasicSection(p, ag) })
	}, 1100, 850)
	tt.Frame()
	if err := tt.Click(i18n.T("t_agents_form_model_aria")); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("changed")
	tt.Type("-again")
	if m.editorDrawer.Model != "changed-again" || !strings.Contains(m.editorDrawer.EditBuf.String(), `model = "changed-again"`) {
		t.Fatalf("input synchronization lost focus or draft: model=%q source=%s", m.editorDrawer.Model, m.editorDrawer.EditBuf.String())
	}
	if m.editorDrawer.AuthEdited {
		t.Fatal("programmatic field synchronization marked authentication edited")
	}
}
