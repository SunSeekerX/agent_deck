package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAgentsHomeAndEditorPrivacyModeMaskAndToggle(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "settings.json")
	rawContent := `{
  "api_key": "sk-ant-super-secret-9876543210",
  "base_url": "https://relay.itssx.com/v1",
  "account": "ssx@itssx.com",
  "home_dir": "C:\\Users\\ssx\\.claude\\settings.json"
}
`
	if err := os.WriteFile(cfgPath, []byte(rawContent), 0o600); err != nil {
		t.Fatalf("write temp config failed: %v", err)
	}

	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	if !m.privacyMask() {
		t.Fatalf("expected default privacy mask enabled")
	}

	spec, ok := registry.FindSpec("claude")
	if !ok {
		t.Fatalf("claude spec missing")
	}
	ag := registry.DiscoveredAgent{
		Key:       "windows::claude",
		Spec:      spec,
		Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11", HomeDir: `C:\Users\ssx`},
		Installed: true,
		AuthInfo: registry.EndpointAuthInfo{
			Kind:              registry.AuthKindOfficialOAuth,
			EffectiveEndpoint: "https://relay.itssx.com/v1",
			AccountLabel:      "ssx@itssx.com",
		},
		OAuth: &registry.OAuthAccount{
			Provider: "Google",
			Account:  "ssx@itssx.com",
			Active:   true,
		},
		PrimaryConfigPath: cfgPath,
		Files: []registry.DiscoveredFile{
			{
				Spec:    registry.ConfigFileSpec{Label: "settings.json"},
				AbsPath: cfgPath,
				Format:  formats.FormatJSON,
				Exists:  true,
			},
		},
	}
	m.agents = []registry.DiscoveredAgent{ag}
	m.bumpList()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1440, 920)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Agent Home masks OAuth email/domain and private custom endpoint by default.
	homeTexts := strings.Join(tt.Texts(), "\n")
	if strings.Contains(homeTexts, "ssx@itssx.com") {
		t.Fatalf("Agent Home leaked raw OAuth email under default privacy mode: %q", homeTexts)
	}
	if strings.Contains(homeTexts, "relay.itssx.com") {
		t.Fatalf("Agent Home leaked raw private endpoint under default privacy mode: %q", homeTexts)
	}
	wantMaskedAccount := privacy.MaskAccount("ssx@itssx.com")
	if !strings.Contains(homeTexts, wantMaskedAccount) {
		t.Fatalf("expected masked OAuth account %q in Agent Home, got: %q", wantMaskedAccount, homeTexts)
	}
	if !tt.HasText(i18n.T("t_privacy_pill_on")) {
		t.Fatalf("expected agents-privacy pill showing ON state")
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads on Agent Home, got %v", got)
	}

	// 2. Open Config Editor and switch to Raw tab: preview is redacted read-only while EditBuf stays untouched.
	m.OpenAgentEditor(ag.Key, 1)
	m.editorDrawer.ShowAPIKey = true
	m.bumpEditor()
	tt.Frame()

	if m.editorDrawer.EditBuf == nil || m.editorDrawer.EditBuf.String() != rawContent {
		t.Fatalf("underlying EditBuf must stay untouched in privacy mode")
	}
	if m.editorDrawer.redactedRawEditor == nil || !m.editorDrawer.redactedRawEditor.ReadOnly {
		t.Fatalf("expected cached read-only redactedRawEditor in Raw tab")
	}
	redactedText := m.editorDrawer.redactedRawEditor.Buffer.String()
	if strings.Contains(redactedText, "sk-ant-super-secret") || strings.Contains(redactedText, "ssx@itssx.com") || strings.Contains(redactedText, "relay.itssx.com") {
		t.Fatalf("redacted raw preview leaked secret/account/endpoint: %q", redactedText)
	}
	if !tt.HasText(i18n.T("t_privacy_action_reveal_edit")) {
		t.Fatalf("expected reveal-to-edit action button on redacted Raw tab")
	}

	// 3. Diff tab with ONLY an API key change (#14): must NOT falsely show "no changes", and must stay masked.
	updatedContent := strings.ReplaceAll(rawContent, "sk-ant-super-secret-9876543210", "sk-ant-rotated-key-01234567890")
	m.editorDrawer.EditBuf.Set(updatedContent)
	m.editorDrawer.SubTab = 2
	m.bumpEditor()
	tt.Frame()
	if m.editorDrawer.redactedDiffViewer == nil || m.editorDrawer.redactedDiffViewer.Editable {
		t.Fatalf("expected cached read-only redactedDiffViewer in Diff tab")
	}
	if tt.HasText(i18n.T("t_agents_diff_no_changes")) {
		t.Fatalf("#14 Diff tab falsely reported no changes when only API key changed")
	}
	if len(m.editorDrawer.redactedDiffViewer.Hunks()) == 0 {
		t.Fatalf("#14 expected redacted diff viewer to contain a marked hunk for changed secret")
	}
	if diffOld := m.editorDrawer.redactedDiffViewer.Old.String(); strings.Contains(diffOld, "sk-ant-super-secret") || strings.Contains(diffOld, "ssx@itssx.com") {
		t.Fatalf("redacted diff leaked secret or account: %q", diffOld)
	}
	if diffNew := m.editorDrawer.redactedDiffViewer.New.String(); strings.Contains(diffNew, "sk-ant-rotated-key") {
		t.Fatalf("redacted diff leaked new secret: %q", diffNew)
	}

	// Equal-length save invalidates redacted cache (#14) so Diff cleanly reflects no changes afterward.
	m.editorDrawer.OriginalText = updatedContent
	if m.editorDrawer.OriginalBuf != nil {
		m.editorDrawer.OriginalBuf.Set(updatedContent)
	}
	if m.editorDrawer.DiffViewer != nil {
		m.editorDrawer.DiffViewer.Refresh()
	}
	m.editorDrawer.invalidateRedactedCache()
	m.bumpEditor()
	tt.Frame()
	if !tt.HasText(i18n.T("t_agents_diff_no_changes")) {
		t.Fatalf("#14 expected Diff tab to show no changes after equal-length save invalidated cache")
	}

	// 4. Single-field Show Key (#5) & Raw reveal-to-edit (#5) unlock ONLY locally without disabling global PrivacyMask.
	m.editorDrawer.SubTab = 0
	m.editorDrawer.ShowAPIKey = false
	m.bumpEditor()
	tt.Frame()
	if err := tt.Click(i18n.T("t_agents_form_show_key")); err != nil {
		t.Fatalf("click toggle-key show failed: %v", err)
	}
	tt.Frame()
	if !m.privacyMask() {
		t.Fatalf("#5 clicking single-field Show Key must NOT disable global PrivacyMask")
	}
	if !m.editorDrawer.ShowAPIKey {
		t.Fatalf("#5 expected local ShowAPIKey=true")
	}
	if err := tt.Click(i18n.T("t_agents_form_hide_key")); err != nil {
		t.Fatalf("click toggle-key hide failed: %v", err)
	}
	tt.Frame()
	if m.editorDrawer.ShowAPIKey || !m.privacyMask() {
		t.Fatalf("#5 expected local ShowAPIKey=false and global PrivacyMask still true")
	}

	m.editorDrawer.SubTab = 1
	m.bumpEditor()
	tt.Frame()
	if err := tt.Click(i18n.T("t_privacy_action_reveal_edit")); err != nil {
		t.Fatalf("click reveal-to-edit failed: %v", err)
	}
	tt.Frame()
	if !m.privacyMask() {
		t.Fatalf("#5 clicking reveal-to-edit must keep global PrivacyMask=true")
	}
	if !m.editorDrawer.RevealRawForEdit {
		t.Fatalf("#5 expected local RevealRawForEdit=true")
	}
	if tt.HasText(i18n.T("t_privacy_action_reveal_edit")) {
		t.Fatalf("did not expect redacted read-only button while locally unlocked")
	}

	// 5. Toggle global privacy OFF and back ON via dialog header button -> re-masks and resets local reveals.
	m.editorDrawer.ShowAPIKey = true
	if err := tt.Click(i18n.T("t_privacy_pill_on")); err != nil {
		t.Fatalf("click ed-privacy OFF failed: %v", err)
	}
	tt.Frame()
	if m.privacyMask() {
		t.Fatalf("expected global PrivacyMask=false after clicking ed-privacy")
	}
	if err := tt.Click(i18n.T("t_privacy_pill_off")); err != nil {
		t.Fatalf("click ed-privacy ON failed: %v", err)
	}
	tt.Frame()
	if !m.privacyMask() {
		t.Fatalf("expected global PrivacyMask=true after toggling back ON")
	}
	if m.editorDrawer.ShowAPIKey || m.editorDrawer.RevealRawForEdit {
		t.Fatalf("expected local ShowAPIKey and RevealRawForEdit reset to false when global privacy re-enabled")
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads after full privacy toggle cycle, got %v", got)
	}
}

func TestPrivacyFileAndSourceChangeRelocksLocalReveal(t *testing.T) {
	m, config, auth := newConfigDraftEditor(t)
	d := &m.editorDrawer
	d.RevealRawForEdit, d.ShowAPIKey = true, true
	edited := strings.Replace(d.EditBuf.String(), "old", "changed", 1)
	d.EditBuf.Set(edited)
	m.switchEditorFileAt(1)
	if d.LoadedPath != auth || d.RevealRawForEdit || d.ShowAPIKey || strings.Contains(d.ensureRedactedCodeEditor().Buffer.String(), "fixture-key") {
		t.Fatalf("file switch inherited local reveal for %q", d.LoadedPath)
	}
	m.switchEditorFileAt(0)
	if d.LoadedPath != config || d.EditBuf.String() != edited {
		t.Fatal("relocking destroyed the unsaved configuration")
	}
	d.ShowAPIKey, d.RevealRawForEdit, m.profileModal.ShowAPIKey = true, true, true
	uistore.Publish(m.host.Events(), host.PrivacyRelockEvent{})
	if d.ShowAPIKey || d.RevealRawForEdit || m.profileModal.ShowAPIKey || !m.privacyMask() || d.EditBuf.String() != edited {
		t.Fatal("deactivation must hide local reveals while retaining the draft")
	}
}

func TestPrivacyProfileEditingAndGatewayPreset(t *testing.T) {
	ui.TakeTurn(t)
	m, _, _ := newConfigDraftEditor(t)
	ag := m.agents[0]
	const note = "contact hidden.person@relay.example.com"
	m.openEditConfigProfileModal(ag, registry.ConfigProfile{ID: "profile", AgentID: ag.Spec.ID, EnvID: ag.Env.ID, Name: "private", Note: note})
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() { m.renderConfigProfileModal(p) }, 1550, 1050)
	defer tt.Close()
	tt.Frame()
	maskedNote := false
	for _, input := range tt.AccessAll() {
		if input.Name == i18n.T("t_profiles_modal_note_aria") && input.Password && !strings.Contains(input.Value, "hidden.person") {
			maskedNote = true
		}
	}
	if !maskedNote || strings.Contains(strings.Join(tt.Texts(), "\n"), "hidden.person") || m.profileModal.Note != note {
		t.Fatal("profile edit exposed or modified the note")
	}
	if err := tt.Click(i18n.T("t_agents_form_show_key")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.profileModal.ShowAPIKey {
		t.Fatal("local reveal unavailable")
	}
	if err := tt.Click(i18n.T("t_profiles_modal_preset_gateway")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.profileModal.ShowAPIKey || !m.privacyMask() || m.profileModal.APIKey != m.gatewayClientKey() {
		t.Fatal("gateway preset inherited reveal")
	}
}
