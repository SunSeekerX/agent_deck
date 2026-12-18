package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func newAutoCompactTestEditor(t *testing.T, agentID, fileName string, fmtKind formats.Format, content string) (*Module, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, fileName)
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newStubAgentsHost(false)
	h.snapDir = filepath.Join(dir, "snapshots")
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	spec, ok := registry.FindSpec(agentID)
	if !ok {
		t.Fatalf("FindSpec(%q) not found", agentID)
	}
	role := "config"
	if agentID == "claude" {
		role = "settings"
	}
	ag := registry.DiscoveredAgent{
		Key:               "compact-" + agentID,
		Spec:              spec,
		Env:               h.envs[0],
		PrimaryConfigPath: cfgPath,
		Files: []registry.DiscoveredFile{{
			Spec:    registry.ConfigFileSpec{Role: role, Primary: true, Editable: true},
			AbsPath: cfgPath,
			Format:  fmtKind,
			Exists:  true,
		}},
	}
	ag.Visual = registry.ReadVisualConfig(ag)
	m.SetAgents([]registry.DiscoveredAgent{ag})
	m.OpenAgentEditor(ag.Key, 0)
	return m, cfgPath
}

func TestAutoCompactUI_AntigravityPresetsRevertAndSave(t *testing.T) {
	store := map[string]string{}
	restore := registry.SetWindowsAutoCompactHooksForTest(
		func(key string) string { return store[key] },
		func(key, value string) error {
			if value == "" {
				delete(store, key)
			} else {
				store[key] = value
			}
			return nil
		},
	)
	defer restore()

	m, cfgPath := newAutoCompactTestEditor(t, "antigravity_cli", "settings.json", formats.FormatJSON, "{\n  \"statusLine\": { \"command\": \"agy-powerline\" }\n}\n")
	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() { m.renderEditorDrawer(p) }, 1280, 860)
	tt.Advance(350 * time.Millisecond)

	if !tt.HasText(i18n.T("t_agents_compact_title")) || !tt.HasText("AGY_CLI_AUTO_COMPACT_OVERRIDE") {
		t.Fatal("expected auto-compact card and AGY_CLI_AUTO_COMPACT_OVERRIDE badge to render")
	}

	// Click recommended 650K preset
	recLabel := i18n.Tf("t_agents_compact_preset_rec_fmt", i18n.Args{"label": i18n.T("t_agents_compact_preset_agy_sweet")})
	if err := tt.Click(recLabel); err != nil {
		t.Fatalf("click recommended preset %q failed: %v", recLabel, err)
	}
	tt.Frame()

	if m.editorDrawer.AutoCompactThreshold != "650K" {
		t.Fatalf("AutoCompactThreshold = %q, want 650K", m.editorDrawer.AutoCompactThreshold)
	}
	if !m.editorDrawer.hasAutoCompactChanges() {
		t.Fatal("expected pending dirty state after selecting 650K preset")
	}
	if !tt.HasText(i18n.T("t_agents_compact_pending_revert")) {
		t.Fatal("expected 1-click pending revert pill to appear")
	}

	// Click 1-click revert -> back to empty initial value
	if err := tt.Click(i18n.T("t_agents_compact_pending_revert")); err != nil {
		t.Fatalf("click revert failed: %v", err)
	}
	tt.Frame()
	if m.editorDrawer.AutoCompactThreshold != "" || m.editorDrawer.hasAutoCompactChanges() {
		t.Fatalf("expected revert to restore initial empty value, got %q", m.editorDrawer.AutoCompactThreshold)
	}

	// Select 650K again and Save
	if err := tt.Click(recLabel); err != nil {
		t.Fatalf("re-click recommended preset failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("t_agents_action_save")); err != nil {
		t.Fatalf("click save failed: %v", err)
	}
	tt.Frame()

	if store["AGY_CLI_AUTO_COMPACT_OVERRIDE"] != "650K" {
		t.Fatalf("saved Windows env = %q, want 650K", store["AGY_CLI_AUTO_COMPACT_OVERRIDE"])
	}
	if m.editorDrawer.hasAutoCompactChanges() {
		t.Fatal("expected dirty state cleared after save")
	}
	after, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(after), `"agy-powerline"`) {
		t.Fatalf("settings.json corrupted after env save: %s", after)
	}

	// Verify cache-cliff warning at >= 750K
	m.editorDrawer.AutoCompactThreshold = "800K"
	m.editorDrawer.AutoCompactEdited = true
	m.bumpEditor()
	tt.Frame()
	if !tt.HasText(i18n.T("t_agents_compact_cliff_warn")) {
		t.Fatal("expected cache-cliff warning at 800K")
	}

	// Verify invalid value blocks save and shows invalid badge
	m.editorDrawer.AutoCompactThreshold = "not-valid"
	m.editorDrawer.AutoCompactEdited = true
	m.bumpEditor()
	tt.Frame()
	if !tt.HasText(i18n.T("t_agents_compact_state_invalid")) {
		t.Fatal("expected invalid state badge for invalid threshold")
	}
	m.saveEditorConfig(false)
	if m.editorDrawer.ValidationErr == "" {
		t.Fatal("expected save to be blocked by validation error")
	}
	if store["AGY_CLI_AUTO_COMPACT_OVERRIDE"] != "650K" {
		t.Fatalf("invalid save overwrote persisted value: %q", store["AGY_CLI_AUTO_COMPACT_OVERRIDE"])
	}

	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked signal reads in AutoCompact UI: %v", got)
	}
}

func TestAutoCompactUI_ClaudeAndCodexPresetsSave(t *testing.T) {
	t.Run("ClaudePreset80", func(t *testing.T) {
		m, cfgPath := newAutoCompactTestEditor(t, "claude", "settings.json", formats.FormatJSON, "{\n  \"model\": \"claude-sonnet-4-6\",\n  \"env\": {}\n}\n")
		p := uikit.PaletteFor(false)
		tt := ui.NewTester(func() { m.renderEditorDrawer(p) }, 1280, 860)
		tt.Advance(350 * time.Millisecond)

		recLabel := i18n.Tf("t_agents_compact_preset_rec_fmt", i18n.Args{"label": i18n.T("t_agents_compact_preset_claude_balanced")})
		if err := tt.Click(recLabel); err != nil {
			t.Fatalf("click Claude 80%% preset failed: %v", err)
		}
		tt.Frame()
		m.saveEditorConfig(false)
		raw, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(raw), `"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "80"`) {
			t.Fatalf("expected Claude override in settings.json:\n%s", raw)
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Fatalf("unexpected Untracked reads for Claude: %v", got)
		}
	})

	t.Run("CodexPreset180KAndCapNote", func(t *testing.T) {
		m, cfgPath := newAutoCompactTestEditor(t, "codex", "config.toml", formats.FormatTOML, "model = \"gpt-5.4\"\n")
		p := uikit.PaletteFor(false)
		tt := ui.NewTester(func() { m.renderEditorDrawer(p) }, 1280, 860)
		tt.Advance(350 * time.Millisecond)

		if !tt.HasText(i18n.T("t_agents_compact_note_codex_cap")) {
			t.Fatal("expected Codex 90% effective-limit note to render")
		}
		recLabel := i18n.Tf("t_agents_compact_preset_rec_fmt", i18n.Args{"label": i18n.T("t_agents_compact_preset_codex_balanced")})
		if err := tt.Click(recLabel); err != nil {
			t.Fatalf("click Codex 180K preset failed: %v", err)
		}
		tt.Frame()
		m.saveEditorConfig(false)
		raw, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(raw), "model_auto_compact_token_limit = 180000") {
			t.Fatalf("expected Codex limit 180000 in config.toml:\n%s", raw)
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Fatalf("unexpected Untracked reads for Codex: %v", got)
		}
	})

	t.Run("ProfileSwitchPromptsConfirmationWhenAutoCompactDirty", func(t *testing.T) {
		store := map[string]string{"AGY_CLI_AUTO_COMPACT_OVERRIDE": "650K"}
		restore := registry.SetWindowsAutoCompactHooksForTest(
			func(key string) string { return store[key] },
			func(key, value string) error {
				if value == "" {
					delete(store, key)
				} else {
					store[key] = value
				}
				return nil
			},
		)
		defer restore()

		m, _ := newAutoCompactTestEditor(t, "antigravity_cli", "settings.json", formats.FormatJSON, "{}\n")
		m.editorDrawer.AutoCompactThreshold = "720K"
		m.editorDrawer.AutoCompactEdited = true

		ag, _, _ := m.findAgentByKey(m.editorDrawer.AgentKey)
		h := m.host.(*stubAgentsHost)
		beforeConfirms := len(h.confirms)
		m.requestSwitchConfigProfile(ag, registry.ConfigProfile{ID: "p2", Name: "Backup Upstream"})
		if len(h.confirms) != beforeConfirms+1 {
			t.Fatalf("expected confirmation prompt when switching profile with unsaved auto-compact change, got %d", len(h.confirms)-beforeConfirms)
		}
		if m.editorDrawer.AutoCompactThreshold != "720K" {
			t.Fatalf("unsaved auto-compact threshold was discarded before confirmation: %q", m.editorDrawer.AutoCompactThreshold)
		}
	})
}

func TestAutoCompactCodexExplicitThresholdSurvivesEndpointChange(t *testing.T) {
	m, cfg := newAutoCompactTestEditor(t, "codex", "config.toml", formats.FormatTOML,
		"model_provider = \"custom\"\nmodel_auto_compact_token_limit = 135000\n[model_providers.custom]\nname = \"custom\"\nbase_url = \"https://one.example/v1\"\nwire_api = \"responses\"\n")
	d := &m.editorDrawer
	d.AutoCompactThreshold = "180000"
	d.AutoCompactEdited = true
	m.bumpEditor()
	d.BaseURL = "https://two.example/v1"
	m.bumpEditor()
	m.saveEditorConfig(false)
	raw, err := os.ReadFile(cfg)
	if err != nil || !strings.Contains(string(raw), "model_auto_compact_token_limit = 180000") || !strings.Contains(string(raw), "https://two.example/v1") {
		t.Fatalf("threshold lost %s %v %s", raw, err, d.ValidationErr)
	}
}

func TestAutoCompactProfileApplyNowAndInactiveDraft(t *testing.T) {
	m, _ := newAutoCompactTestEditor(t, "claude", "settings.json", formats.FormatJSON, "{}\n")
	h := m.host.(*stubAgentsHost)
	d := &m.editorDrawer
	d.AutoCompactThreshold = "80"
	m.bumpEditor()
	for _, id := range []string{"", "existing"} {
		m.profileModal = configProfileModalState{Open: true, AgentKey: d.AgentKey, Name: "sample", Mode: 1, EditID: id, ApplyNow: true, BaseURL: "https://example.invalid"}
		before := len(h.confirms)
		m.submitConfigProfileModal()
		if len(h.confirms) != before+1 || !m.profileModal.Open || d.AutoCompactThreshold != "80" {
			t.Fatalf("draft not protected: %q", id)
		}
	}
	d.SavedAutoCompact = d.AutoCompactThreshold
	d.ParamsDirty = false
	d.OriginalText = d.EditBuf.String()
	ag, _, _ := m.findAgentByKey(d.AgentKey)
	d.DraftFiles["other"] = d.DraftFiles[d.LoadedPath]
	delete(d.DraftFiles, d.LoadedPath)
	if !m.confirmDiscardProfileDraft(ag, "sample", func() { t.Fatal("applied without confirmation") }) {
		t.Fatal("ignored background draft")
	}
}

func TestCodexContextWindowUICompactConflictAndLargeCatalogFetch(t *testing.T) {
	t.Run("CodexUnlockWindowAndClearConflictingCompactLimit", func(t *testing.T) {
		m, cfgPath := newAutoCompactTestEditor(t, "codex", "config.toml", formats.FormatTOML,
			"model = \"gpt-5.6-sol\"\nmodel_provider = \"relay\"\nmodel_auto_compact_token_limit = 180000\n[model_providers.relay]\nname = \"OpenAI\"\nbase_url = \"https://nexus.itssx.com/api/claude_max_lite\"\nmodel_catalog_url = \"https://nexus.itssx.com/api/claude_max_lite/models\"\nwire_api = \"responses\"\n")
		m.editorTools.FetchResult = &endpointFetchResult{
			BaseURL:              "https://nexus.itssx.com/api/claude_max_lite",
			IsCodexNativeCatalog: true,
			CodexCatalogURL:      "https://nexus.itssx.com/api/claude_max_lite/models",
			Models: []fetchedModelItem{
				{ID: "gpt-5.6-sol", DisplayName: "GPT-5.6-Sol", CodexWindow: registry.CodexWindow{ContextWindow: 272000, MaxContextWindow: 872000, EffectiveContextWindowPercent: 95}},
				{ID: "amazon-ergo", DisplayName: "Amazon Ergo", CodexWindow: registry.CodexWindow{ContextWindow: 1000000, MaxContextWindow: 1000000, EffectiveContextWindowPercent: 95}},
			},
		}
		if got := formatFetchedModelChipLabel(m.editorTools.FetchResult.Models[0]); got != "gpt-5.6-sol · 258K→828K" {
			t.Fatalf("unexpected dual-window chip label: %q", got)
		}
		if got := formatFetchedModelChipLabel(m.editorTools.FetchResult.Models[1]); got != "amazon-ergo · 950K" {
			t.Fatalf("unexpected fixed-window chip label: %q", got)
		}

		p := uikit.PaletteFor(false)
		ag, _, _ := m.findAgentByKey(m.editorDrawer.AgentKey)
		tt := ui.NewTester(func() {
			ui.Column().Children(func() {
				m.renderEditorVisualBasicSection(p, ag)
			})
		}, 960, 1400)
		tt.Advance(350 * time.Millisecond)

		unlockLabel := i18n.Tf("t_agents_ctxwin_preset_unlock_fmt", i18n.Args{"window": "872K"})
		if err := tt.Click(unlockLabel); err != nil {
			t.Fatalf("click unlock 872K chip failed: %v", err)
		}
		tt.Frame()
		// Unlocking 872K with 180K auto-compact triggers conflict clear button
		if err := tt.Click(i18n.T("t_agents_ctxwin_compact_clear_btn")); err != nil {
			t.Fatalf("click clear conflicting auto-compact failed: %v", err)
		}
		tt.Frame()
		m.saveEditorConfig(false)
		raw, _ := os.ReadFile(cfgPath)
		text := string(raw)
		if !strings.Contains(text, "model_context_window = 872000") {
			t.Fatalf("expected model_context_window = 872000 in config.toml:\n%s", text)
		}
		if strings.Contains(text, "model_auto_compact_token_limit") {
			t.Fatalf("expected conflicting model_auto_compact_token_limit cleared:\n%s", text)
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Fatalf("unexpected Untracked reads for Codex context window card: %v", got)
		}
	})

	t.Run("LargeCodexCatalogOver4MiBSucceeds", func(t *testing.T) {
		padding := strings.Repeat("x", 4*1024*1024+128*1024)
		payload := `{"models":[{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","visibility":"list","supported_in_api":true,"priority":1,"shell_type":"unified_exec","support_verbosity":true,"experimental_supported_tools":[],"truncation_policy":{"mode":"tokens","limit":10000},"supported_reasoning_levels":[{"effort":"high","description":"High"}],"base_instructions":"` + padding + `","context_window":272000,"max_context_window":872000}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(payload))
		}))
		defer srv.Close()

		res, err := fetchModelsForVersion(context.Background(), appcfg.ProtocolOpenAIResponses, srv.URL, "sk-test", "0.179.0")
		if err != nil {
			t.Fatalf("expected >4MiB Codex catalog to succeed, got error: %v", err)
		}
		if !res.IsCodexNativeCatalog || len(res.Models) != 1 || res.Models[0].MaxContextWindow != 872000 {
			t.Fatalf("unexpected large catalog result: %+v", res)
		}
	})
}
