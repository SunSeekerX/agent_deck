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
	"github.com/egoist/mygo/ui"
)

func newProfileInPlaceModuleFixture(t *testing.T, agentID string, files map[string]string) (*Module, *stubAgentsHost, string) {
	t.Helper()
	dir := t.TempDir()
	h := newStubAgentsHost(false)
	h.dataDir = filepath.Join(dir, "data")
	h.snapDir = filepath.Join(dir, "snapshots")
	h.envs[0].HomeDir = filepath.Join(dir, "home")

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.RegisterOverlays(h.Overlays())
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	spec, _ := registry.FindSpec(agentID)
	ag := registry.DiscoveredAgent{
		Key:       "inplace:" + agentID,
		Spec:      spec,
		Env:       h.envs[0],
		Installed: true,
	}
	relPaths := map[string]string{
		"settings": ".claude/settings.json",
		"config":   ".codex/config.toml",
		"auth":     ".codex/auth.json",
	}
	for role, content := range files {
		rel := relPaths[role]
		abs := filepath.Join(h.envs[0].HomeDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		fmtType := formats.Detect(abs)
		primary := (agentID == "claude" && role == "settings") || (agentID == "codex" && role == "config")
		ag.Files = append(ag.Files, registry.DiscoveredFile{
			Spec:    registry.ConfigFileSpec{Role: role, RelPath: rel, Format: fmtType, Editable: true, Primary: primary},
			AbsPath: abs,
			Format:  fmtType,
			Exists:  true,
		})
		if primary {
			ag.PrimaryConfigPath = abs
		}
	}
	ag.Visual = registry.ReadVisualConfig(ag)
	registry.RefreshAgentConfigFingerprint(&ag)
	m.SetAgents([]registry.DiscoveredAgent{ag})
	return m, h, ag.PrimaryConfigPath
}

func TestCodexOfficialProfileModalRequiresCredentials(t *testing.T) {
	for _, id := range []string{"codex", "codex_desktop"} {
		t.Run(id, func(t *testing.T) {
			m, h, _ := newProfileInPlaceModuleFixture(t, id, map[string]string{"config": "model = 'test'\n", "auth": "{}"})
			m.OpenAddUpstreamProfileModal(m.agents[0])
			m.profileModal.BackupCurrent = false
			m.profileModal.ApplyNow = false
			p := uikit.PaletteFor(false)
			tt := ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 920)
			tt.Advance(350 * time.Millisecond)
			if err := tt.Click(i18n.T("t_profiles_modal_preset_official")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			m.submitConfigProfileModal()
			if !m.profileModal.Open || m.profileModal.ErrMsg != i18n.T("t_profiles_codex_auth_required") {
				t.Fatalf("implicit auth accepted: %s", m.profileModal.ErrMsg)
			}
			if err := tt.Click(i18n.T("t_agents_auth_badge_chatgpt_oauth")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			m.submitConfigProfileModal()
			list, err := registry.ListConfigProfiles(m.dataDir())
			if err != nil || len(list) != 1 || registry.ReadConfigProfileVisual(m.agents[0], list[0]).AuthMode != "chatgpt" {
				t.Fatalf("explicit OAuth failed: %v / %s", err, m.profileModal.ErrMsg)
			}
		})
	}
}

func TestCodexProfileRenameWithLegacyContextWindow(t *testing.T) {
	m, _, _ := newProfileInPlaceModuleFixture(t, "codex", map[string]string{
		"config": "model_context_window = 2097152\n",
		"auth":   "{}",
	})
	ag := m.agents[0]
	p, err := registry.CaptureCurrentConfigProfile(m.dataDir(), ag, "Legacy", "")
	if err != nil {
		t.Fatal(err)
	}
	m.SetConfigProfiles([]registry.ConfigProfile{p})
	m.openEditConfigProfileModal(ag, p)
	m.profileModal.Name = "Preserved"
	m.profileModal.ApplyNow = false
	m.submitConfigProfileModal()
	list, err := registry.ListConfigProfiles(m.dataDir())
	if err != nil || len(list) != 1 || list[0].Name != "Preserved" || list[0].Fingerprint != p.Fingerprint {
		t.Fatalf("rename failed or changed snapshot: %v / %s", err, m.profileModal.ErrMsg)
	}
}

func TestEditorSaveUpdatesActiveProfileInPlace(t *testing.T) {
	m, _, configPath := newProfileInPlaceModuleFixture(t, "codex", map[string]string{
		"config": "model = \"gpt-5.3\"\nmodel_provider = \"custom\"\n[model_providers.custom]\nname = \"Custom\"\nbase_url = \"https://relay.example/v1\"\nwire_api = \"responses\"\nrequires_openai_auth = true\n",
		"auth":   `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-relay-1"}`,
	})
	ag := m.agents[0]
	prof, err := registry.CaptureCurrentConfigProfile(m.dataDir(), ag, "Company Relay", "team")
	if err != nil {
		t.Fatal(err)
	}
	m.SetConfigProfiles([]registry.ConfigProfile{prof})
	if m.agents[0].ActiveProfileID != prof.ID {
		t.Fatalf("expected active profile %q before edit, got %q", prof.ID, m.agents[0].ActiveProfileID)
	}

	m.OpenAgentEditor(ag.Key, 0)
	if m.editorDrawer.ActiveProfileID != prof.ID || !m.editorDrawer.SyncActiveProfile || m.editorDrawer.UpstreamChanged {
		t.Fatalf("unexpected editor profile sync init: id=%q sync=%v changed=%v", m.editorDrawer.ActiveProfileID, m.editorDrawer.SyncActiveProfile, m.editorDrawer.UpstreamChanged)
	}

	// First edit: change model only -> should update disk AND update active profile in-place (no new profile).
	m.editorDrawer.Model = "gpt-5.4"
	m.bumpEditor()
	m.saveEditorConfig(false)
	if m.editorDrawer.ValidationErr != "" {
		t.Fatalf("unexpected validation err: %s", m.editorDrawer.ValidationErr)
	}
	list, err := registry.ListConfigProfiles(m.dataDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("expected profile count to remain 1, got %d", len(list))
	}
	if list[0].ID != prof.ID || list[0].Name != "Company Relay" || list[0].Note != "team" || list[0].Model != "gpt-5.4" {
		t.Fatalf("active profile was not updated in-place: %+v", list[0])
	}
	if m.agents[0].ActiveProfileID != prof.ID {
		t.Fatalf("agent detached from active profile after save: got %q, want %q", m.agents[0].ActiveProfileID, prof.ID)
	}
	raw, _ := os.ReadFile(configPath)
	if !strings.Contains(string(raw), `model = "gpt-5.4"`) {
		t.Fatalf("disk config not updated: %s", raw)
	}

	// Second edit on same host path (/v1 -> /codex/v1): still same upstream -> stays auto-synced in-place!
	m.editorDrawer.BaseURL = "https://relay.example/codex/v1"
	m.bumpEditor()
	if m.editorDrawer.UpstreamChanged || !m.editorDrawer.SyncActiveProfile {
		t.Fatalf("same-host path tweak should stay synced: changed=%v sync=%v", m.editorDrawer.UpstreamChanged, m.editorDrawer.SyncActiveProfile)
	}
	m.editorDrawer.APIKey = "sk-relay-2"
	m.editorDrawer.AuthEdited = true
	m.bumpEditor()
	m.saveEditorConfig(true)
	list2, _ := registry.ListConfigProfiles(m.dataDir())
	if len(list2) != 1 || list2[0].ID != prof.ID || list2[0].BaseURL != "https://relay.example/codex/v1" {
		t.Fatalf("second in-place update failed: %+v", list2)
	}
	if m.agents[0].ActiveProfileID != prof.ID {
		t.Fatalf("agent lost active profile after second save: got %q", m.agents[0].ActiveProfileID)
	}
}

func TestEditorSaveUpstreamChangeGuardProtectsActiveProfile(t *testing.T) {
	m, h, _ := newProfileInPlaceModuleFixture(t, "claude", map[string]string{
		"settings": "{\n  \"model\": \"claude-sonnet-4-5\"\n}\n",
	})
	ag := m.agents[0]
	officialProf, err := registry.CaptureCurrentConfigProfile(m.dataDir(), ag, "Official Default", "personal")
	if err != nil {
		t.Fatal(err)
	}
	m.SetConfigProfiles([]registry.ConfigProfile{officialProf})

	m.OpenAgentEditor(ag.Key, 0)
	// Switch from official ("") to a third-party relay host -> auto-pause sync to prevent accidental overwrite.
	m.editorDrawer.BaseURL = "https://third-party.example"
	m.editorDrawer.APIKey = "sk-third-party"
	m.bumpEditor()
	if !m.editorDrawer.UpstreamChanged || m.editorDrawer.SyncActiveProfile {
		t.Fatalf("expected upstream change guard to pause auto-sync: changed=%v sync=%v", m.editorDrawer.UpstreamChanged, m.editorDrawer.SyncActiveProfile)
	}

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 820)
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(i18n.Tf("t_agents_editor_upstream_changed_warn", i18n.Args{"name": "Official Default"})) {
		t.Fatal("expected upstream-changed overwrite guard banner in editor footer")
	}
	if !tt.HasText(i18n.T("t_agents_editor_save_as_new_profile")) {
		t.Fatal("expected Save as new profile button in guard banner")
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads with guard banner: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites with guard banner: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects with guard banner: %v", got)
	}

	// Saving while guard paused sync must preserve "Official Default" untouched!
	m.saveEditorConfig(false)
	list, _ := registry.ListConfigProfiles(m.dataDir())
	if len(list) != 1 || list[0].ID != officialProf.ID || list[0].BaseURL != "" {
		t.Fatalf("Official Default profile was unexpectedly overwritten: %+v", list)
	}
	if m.agents[0].ActiveProfileID != "" {
		t.Fatalf("expected active profile to detach when sync was paused, got %q", m.agents[0].ActiveProfileID)
	}

	// Opening Save Profile modal should remember Official Default as default update target!
	m.OpenSaveConfigProfileModal(m.agents[0])
	if m.profileModal.TargetProfileID != officialProf.ID || m.profileModal.Name != "Official Default" {
		t.Fatalf("expected Save modal to pre-select last active profile %q, got target=%q name=%q", officialProf.ID, m.profileModal.TargetProfileID, m.profileModal.Name)
	}
	// Switching to "Save as new" creates a second profile without touching Official Default.
	m.profileModal.TargetProfileID = ""
	m.profileModal.Name = "Third Party"
	m.submitConfigProfileModal()
	list2, _ := registry.ListConfigProfiles(m.dataDir())
	if len(list2) != 2 {
		t.Fatalf("expected 2 profiles after saving as new, got %d", len(list2))
	}
	if m.agents[0].ActiveProfile != "Third Party" {
		t.Fatalf("expected newly saved profile to be active, got %q", m.agents[0].ActiveProfile)
	}
}

func TestSaveProfileModalDefaultUpdatesExistingProfile(t *testing.T) {
	m, h, _ := newProfileInPlaceModuleFixture(t, "claude", map[string]string{
		"settings": "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://relay.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-v1\"\n  }\n}\n",
	})
	ag := m.agents[0]
	prof, err := registry.CaptureCurrentConfigProfile(m.dataDir(), ag, "Relay Main", "note-1")
	if err != nil {
		t.Fatal(err)
	}
	m.SetConfigProfiles([]registry.ConfigProfile{prof})

	// Externally edit disk file -> active profile detaches, last active remembered.
	if err := os.WriteFile(ag.PrimaryConfigPath, []byte("{\n  \"model\": \"claude-opus-4-6\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://relay.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-v2\"\n  }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.agents[0].Visual = registry.ReadVisualConfig(m.agents[0])
	registry.RefreshAgentConfigFingerprint(&m.agents[0])
	m.syncAgentActiveProfilesLocked()

	m.OpenSaveConfigProfileModal(m.agents[0])
	if m.profileModal.TargetProfileID != prof.ID {
		t.Fatalf("expected TargetProfileID=%q, got %q", prof.ID, m.profileModal.TargetProfileID)
	}
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 800)
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(i18n.T("t_profiles_modal_update")) {
		t.Fatal("expected primary button to show Update profile when targeting existing profile")
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in save modal: %v", got)
	}

	m.submitConfigProfileModal()
	list, _ := registry.ListConfigProfiles(m.dataDir())
	if len(list) != 1 || list[0].ID != prof.ID || list[0].Model != "claude-opus-4-6" {
		t.Fatalf("expected existing profile updated in-place without duplicating: %+v", list)
	}
	if m.agents[0].ActiveProfileID != prof.ID {
		t.Fatalf("expected updated profile to be active again, got %q", m.agents[0].ActiveProfileID)
	}
}

func TestEditProfileModalUpdatesConfigInPlaceAndRespectsApplyNow(t *testing.T) {
	m, h, settingsPath := newProfileInPlaceModuleFixture(t, "claude", map[string]string{
		"settings": "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://relay-a.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-a\"\n  }\n}\n",
	})
	ag := m.agents[0]
	profA, err := registry.CaptureCurrentConfigProfile(m.dataDir(), ag, "Relay A", "main")
	if err != nil {
		t.Fatal(err)
	}
	profB, err := registry.CreateUpstreamConfigProfile(m.dataDir(), ag, registry.UpstreamProfileInput{
		Name:    "Relay B",
		BaseURL: "https://relay-b.example",
		APIKey:  "sk-b",
		Model:   "claude-haiku-4-5",
	})
	if err != nil {
		t.Fatal(err)
	}
	m.SetConfigProfiles([]registry.ConfigProfile{profA, profB})

	// 1. Edit active profile A: pre-fills live visual fields and defaults ApplyNow=true.
	m.openEditConfigProfileModal(m.agents[0], profA)
	if !m.profileModal.EditingActive || !m.profileModal.ApplyNow || m.profileModal.BaseURL != "https://relay-a.example" || m.profileModal.APIKey != "sk-a" {
		t.Fatalf("unexpected edit modal state for active profile: %+v", m.profileModal)
	}
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() { h.Overlays().RenderAll(p) }, 1280, 820)
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(i18n.T("t_profiles_modal_update_and_apply")) {
		t.Fatal("expected Update & apply button when editing active profile with ApplyNow=true")
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in edit profile modal: %v", got)
	}

	m.profileModal.Name = "Relay A Pro"
	m.profileModal.Model = "claude-opus-4-6"
	m.submitConfigProfileModal()

	list, _ := registry.ListConfigProfiles(m.dataDir())
	if len(list) != 2 {
		t.Fatalf("expected profile count to remain 2, got %d", len(list))
	}
	raw, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(raw), `"model": "claude-opus-4-6"`) || !strings.Contains(string(raw), `"sk-a"`) {
		t.Fatalf("editing active profile did not apply updated model while preserving key: %s", raw)
	}
	if m.agents[0].ActiveProfileID != profA.ID || m.agents[0].ActiveProfile != "Relay A Pro" {
		t.Fatalf("active profile link broken after edit: id=%q name=%q", m.agents[0].ActiveProfileID, m.agents[0].ActiveProfile)
	}

	// 2. Edit inactive profile B: ApplyNow defaults to false, must update vault without touching live disk.
	m.openEditConfigProfileModal(m.agents[0], profB)
	if m.profileModal.EditingActive || m.profileModal.ApplyNow {
		t.Fatalf("editing inactive profile should default ApplyNow=false: %+v", m.profileModal)
	}
	m.profileModal.Model = "claude-sonnet-4-6"
	m.submitConfigProfileModal()
	rawAfterB, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(rawAfterB), `"model": "claude-opus-4-6"`) {
		t.Fatalf("editing inactive profile unexpectedly mutated live disk: %s", rawAfterB)
	}
	list2, _ := registry.ListConfigProfiles(m.dataDir())
	var foundB *registry.ConfigProfile
	for i := range list2 {
		if list2[i].ID == profB.ID {
			foundB = &list2[i]
		}
	}
	if foundB == nil || foundB.Model != "claude-sonnet-4-6" {
		t.Fatalf("inactive profile B was not updated in-place: %+v", foundB)
	}
}

func TestAgentEndpointCaseEditsKeepActiveProfile(t *testing.T) {
	for _, mode := range []string{"editor", "profile_modal"} {
		t.Run(mode, func(t *testing.T) {
			ui.TakeTurn(t)
			const beforeURL = "https://relay.example/TeamA/v1?route=Blue"
			const afterURL = "https://relay.example/teama/v1?route=blue"
			const authJSON = "{\"auth_mode\":\"apikey\",\"OPENAI_API_KEY\":\"test-relay-key\"}\n"
			m, _, configPath := newProfileInPlaceModuleFixture(t, "codex", map[string]string{
				"config": "model = \"test-model\"\nmodel_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = \"" + beforeURL + "\"\nwire_api = \"responses\"\nrequires_openai_auth = true\n",
				"auth":   authJSON,
			})
			ag := m.agents[0]
			profile, err := registry.CaptureCurrentConfigProfile(m.dataDir(), ag, "Team Relay", "keep note")
			if err != nil {
				t.Fatal(err)
			}
			m.SetConfigProfiles([]registry.ConfigProfile{profile})
			if mode == "editor" {
				m.OpenAgentEditor(ag.Key, 0)
				m.editorDrawer.BaseURL = afterURL
				m.bumpEditor()
				if m.editorDrawer.UpstreamChanged || !m.editorDrawer.SyncActiveProfile {
					t.Fatal("same-host endpoint edit detached the active profile")
				}
				m.saveEditorConfig(false)
				if m.editorDrawer.ValidationErr != "" {
					t.Fatal(m.editorDrawer.ValidationErr)
				}
			} else {
				m.openEditConfigProfileModal(m.agents[0], profile)
				m.profileModal.BaseURL = afterURL
				m.submitConfigProfileModal()
			}
			profiles, err := registry.ListConfigProfiles(m.dataDir())
			if err != nil || len(profiles) != 1 {
				t.Fatalf("read profiles after edit: count=%d err=%v", len(profiles), err)
			}
			if profiles[0].ID != profile.ID || profiles[0].BaseURL != afterURL || m.agents[0].ActiveProfileID != profile.ID {
				t.Fatalf("endpoint edit did not update the active profile in place: saved URL=%q active ID=%q", profiles[0].BaseURL, m.agents[0].ActiveProfileID)
			}
			raw, err := os.ReadFile(configPath)
			if err != nil || !strings.Contains(string(raw), `base_url = "`+afterURL+`"`) {
				t.Fatalf("endpoint edit not saved to disk: %v", err)
			}
			authFile, _ := ag.FileByRole("auth")
			auth, err := os.ReadFile(authFile.AbsPath)
			if err != nil || string(auth) != authJSON {
				t.Fatalf("same-host endpoint edit changed credentials: %v", err)
			}
		})
	}
}
