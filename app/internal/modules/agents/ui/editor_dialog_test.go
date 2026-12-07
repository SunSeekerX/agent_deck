package ui

import (
	"context"
	"fmt"
	"math"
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

const sampleCodexConfigTOML = `# Codex CLI main configuration
model = "gpt-5.4" # primary model
model_provider = "custom"
approval_policy = "on-request"
sandbox_mode = "workspace-write"
model_reasoning_effort = "high"
disable_response_storage = false

[features]
web_search_request = false # toggle search
unified_exec = true
shell_snapshot = false

[model_providers.custom]
name = "Custom Relay"
base_url = "https://api.relay.example/v1"
wire_api = "responses"
requires_openai_auth = false
request_max_retries = 4

[mcp_servers.github]
command = "npx"
startup_timeout_sec = 30
enabled = true

[mcp_servers.filesystem]
command = "npx"
enabled = false

[profiles.fast]
model = "gpt-5.4-mini"
model_reasoning_effort = "low"

[[projects]]
path = "/workspace/demo"
trust_level = "trusted"
`

const sampleClaudeSettingsJSONC = `{
  // Primary Claude Code settings
  "model": "claude-sonnet-4-6",
  "alwaysThinkingEnabled": true,
  "env": {
    "ANTHROPIC_BASE_URL": "https://api.anthropic.com",
    "ANTHROPIC_AUTH_TOKEN": "sk-ant-demo-1234",
    "ANTHROPIC_MODEL": "claude-sonnet-4-6"
  },
  "permissions": {
    "defaultMode": "default",
    "allow": ["Bash(git status)"]
  },
  "mcpServers": {
    "context7": {
      "command": "npx"
    }
  },
  "hooks": {
    "PreToolUse": []
  }
}
`

func TestDialogGeometrySizing(t *testing.T) {
	// Standard desktop 1440x900 -> clamped max 1080 x 756
	if w := dialogWidthForWindow(1440); w != 1080 {
		t.Fatalf("dialogWidthForWindow(1440) = %v, want 1080", w)
	}
	if h := dialogHeightForWindow(900); math.Abs(float64(h-756)) > 0.5 {
		t.Fatalf("dialogHeightForWindow(900) = %v, want ~756", h)
	}

	// Medium desktop 1080x680 -> ~885.6 x 571.2
	if w := dialogWidthForWindow(1080); w < 720 || w > 1080 {
		t.Fatalf("dialogWidthForWindow(1080) = %v, out of [720, 1080]", w)
	}
	if h := dialogHeightForWindow(680); h < 520 || h > 780 {
		t.Fatalf("dialogHeightForWindow(680) = %v, out of [520, 780]", h)
	}

	// Narrow window 700x480 -> safe 24px margin on each side (652 x 432)
	if w := dialogWidthForWindow(700); w != 652 {
		t.Fatalf("dialogWidthForWindow(700) = %v, want 652 (24px margin each side)", w)
	}
	if h := dialogHeightForWindow(480); h != 432 {
		t.Fatalf("dialogHeightForWindow(480) = %v, want 432 (24px margin each side)", h)
	}
}

func TestConfigOutlineParsingAllFormats(t *testing.T) {
	t.Run("CodexTOML", func(t *testing.T) {
		entries := parseConfigOutline(formats.FormatTOML, sampleCodexConfigTOML)
		if len(entries) < 8 {
			t.Fatalf("expected >=8 outline entries for Codex TOML, got %d: %+v", len(entries), entries)
		}
		find := func(label string) (configTOCEntry, bool) {
			for _, e := range entries {
				if e.Label == label {
					return e, true
				}
			}
			return configTOCEntry{}, false
		}
		lines := strings.Split(sampleCodexConfigTOML, "\n")
		lineOf := func(needle string) int {
			for i, l := range lines {
				if strings.TrimSpace(l) == needle {
					return i + 1
				}
			}
			return -1
		}

		eModel, ok := find("model")
		if !ok || eModel.Line != 2 || eModel.Depth != 0 {
			t.Fatalf("unexpected top-level key entry: %+v (ok=%v)", eModel, ok)
		}
		eFeatures, ok := find("features")
		if !ok || eFeatures.Line != lineOf("[features]") || eFeatures.Depth != 0 || eFeatures.Badge != "[ ]" {
			t.Fatalf("unexpected [features] entry: %+v (ok=%v)", eFeatures, ok)
		}
		eProvider, ok := find("model_providers.custom")
		if !ok || eProvider.Line != lineOf("[model_providers.custom]") || eProvider.Depth != 1 {
			t.Fatalf("unexpected [model_providers.custom] entry: %+v (ok=%v)", eProvider, ok)
		}
		eMCP, ok := find("mcp_servers.github")
		if !ok || eMCP.Line != lineOf("[mcp_servers.github]") || eMCP.Depth != 1 {
			t.Fatalf("unexpected [mcp_servers.github] entry: %+v (ok=%v)", eMCP, ok)
		}
		eProf, ok := find("profiles.fast")
		if !ok || eProf.Line != lineOf("[profiles.fast]") || eProf.Depth != 1 {
			t.Fatalf("unexpected [profiles.fast] entry: %+v (ok=%v)", eProf, ok)
		}
		eArr, ok := find("projects")
		if !ok || eArr.Line != lineOf("[[projects]]") || eArr.Badge != "[[ ]]" {
			t.Fatalf("unexpected [[projects]] entry: %+v (ok=%v)", eArr, ok)
		}
	})

	t.Run("ClaudeJSONC", func(t *testing.T) {
		entries := parseConfigOutline(formats.FormatJSON, sampleClaudeSettingsJSONC)
		byLabel := map[string]configTOCEntry{}
		for _, e := range entries {
			byLabel[e.Label] = e
		}
		for _, want := range []string{"model", "env", "permissions", "mcpServers", "hooks"} {
			e, ok := byLabel[want]
			if !ok {
				t.Fatalf("missing JSONC outline entry %q in %+v", want, entries)
			}
			if e.Depth != 0 || e.Line <= 0 {
				t.Fatalf("unexpected JSONC top-level entry %q: %+v", want, e)
			}
		}
		if e, ok := byLabel["ANTHROPIC_BASE_URL"]; !ok || e.Depth != 1 {
			t.Fatalf("expected nested env.ANTHROPIC_BASE_URL at depth 1, got %+v (ok=%v)", e, ok)
		}
		if e, ok := byLabel["context7"]; !ok || e.Depth != 1 {
			t.Fatalf("expected nested mcpServers.context7 at depth 1, got %+v (ok=%v)", e, ok)
		}
	})

	t.Run("YAMLAndENV", func(t *testing.T) {
		yamlText := "provider: openai\nmodel: gpt-5.4\nfeatures:\n  streaming: true\n  timeout: 30\n"
		yEntries := parseConfigOutline(formats.FormatYAML, yamlText)
		if len(yEntries) < 4 {
			t.Fatalf("expected >=4 YAML entries, got %+v", yEntries)
		}
		envText := "# comment\nOPENAI_BASE_URL=https://api.openai.com/v1\nOPENAI_API_KEY=sk-test\n"
		eEntries := parseConfigOutline(formats.FormatEnv, envText)
		if len(eEntries) != 2 || eEntries[0].Label != "OPENAI_BASE_URL" || eEntries[0].Line != 2 {
			t.Fatalf("unexpected ENV outline entries: %+v", eEntries)
		}
	})
}

func TestVisualParamsParseAndPatchCommentPreserving(t *testing.T) {
	sections := parseVisualParams(formats.FormatTOML, sampleCodexConfigTOML)
	if len(sections) < 4 {
		t.Fatalf("expected >=4 TOML visual param sections, got %d", len(sections))
	}
	if sections[0].Name != "" {
		t.Fatalf("expected first section to be root \"\", got %q", sections[0].Name)
	}

	var webSearchField, modelField, retriesField visualParamItem
	for _, sec := range sections {
		for _, f := range sec.Items {
			switch {
			case f.Section == "features" && f.Key == "web_search_request":
				webSearchField = f
			case f.Section == "" && f.Key == "model":
				modelField = f
			case f.Section == "model_providers.custom" && f.Key == "request_max_retries":
				retriesField = f
			}
		}
	}
	if webSearchField.Kind != "bool" || webSearchField.BoolVal {
		t.Fatalf("expected features.web_search_request to be bool=false, got %+v", webSearchField)
	}
	if modelField.Kind != "string" || modelField.StrVal != "gpt-5.4" {
		t.Fatalf("expected root model to be string \"gpt-5.4\", got %+v", modelField)
	}
	if retriesField.Kind != "int" || retriesField.StrVal != "4" {
		t.Fatalf("expected request_max_retries to be int 4, got %+v", retriesField)
	}

	patched, err := patchVisualParamValue(formats.FormatTOML, sampleCodexConfigTOML, webSearchField, true)
	if err != nil {
		t.Fatalf("patchVisualParamValue failed for TOML bool: %v", err)
	}
	if !strings.Contains(patched, "web_search_request = true # toggle search") {
		t.Fatalf("expected inline comment preserved after TOML bool patch, got:\n%s", patched)
	}

	patched2, err := patchVisualParamValue(formats.FormatTOML, patched, modelField, "gpt-5.5")
	if err != nil {
		t.Fatalf("patchVisualParamValue failed for TOML string: %v", err)
	}
	if !strings.Contains(patched2, `model = "gpt-5.5" # primary model`) {
		t.Fatalf("expected inline comment preserved after TOML string patch, got:\n%s", patched2)
	}
	if err := formats.Validate(formats.FormatTOML, patched2); err != nil {
		t.Fatalf("patched TOML failed validation: %v", err)
	}

	// JSON parse + patch
	jsonText := "{\n  \"model\": \"claude-sonnet-4-6\",\n  \"alwaysThinkingEnabled\": false,\n  \"maxTokens\": 8192\n}\n"
	jSections := parseVisualParams(formats.FormatJSON, jsonText)
	if len(jSections) != 1 || len(jSections[0].Items) != 3 {
		t.Fatalf("unexpected JSON visual param sections: %+v", jSections)
	}
	jPatched, err := patchVisualParamValue(formats.FormatJSON, jsonText, jSections[0].Items[1], true)
	if err != nil {
		t.Fatalf("patchVisualParamValue failed for JSON bool: %v", err)
	}
	if err := formats.Validate(formats.FormatJSON, jPatched); err != nil {
		t.Fatalf("patched JSON failed validation: %v\n%s", err, jPatched)
	}
	if !strings.Contains(jPatched, `"alwaysThinkingEnabled": true`) {
		t.Fatalf("expected patched JSON bool true, got:\n%s", jPatched)
	}
}

func buildTallCodexConfigTOML() string {
	var b strings.Builder
	b.WriteString(sampleCodexConfigTOML)
	b.WriteString("\n[analytics]\n")
	for i := 1; i <= 24; i++ {
		fmt.Fprintf(&b, "custom_flag_%02d = false\n", i)
	}
	b.WriteString("\n[profiles.deep_target]\nmodel = \"gpt-5.4-pro\"\nmodel_reasoning_effort = \"xhigh\"\n")
	return b.String()
}

func TestEditorDialogVisualBasicParamsAndRawTOCJump(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	// Find Codex demo agent and populate its demo TOML file with rich multi-section config
	var codexKey string
	var codexPath string
	var codexName string
	for _, ag := range m.agents {
		if ag.Spec.ID == "codex" {
			codexKey = ag.Key
			codexName = ag.Spec.Name
			codexPath = ag.PrimaryConfigPath
			break
		}
	}
	if codexKey == "" || codexPath == "" {
		t.Fatal("expected Codex demo agent with config file")
	}
	tallTOML := buildTallCodexConfigTOML()
	m.demoFiles[codexPath] = tallTOML

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 800)
	tt.Frame()

	// Open centered Config Dialog on Visual tab (SubTab == 0)
	m.OpenAgentEditor(codexKey, 0)
	tt.Advance(350 * time.Millisecond)
	tt.Frame()

	// 1. Verify centered dialog geometry
	if m.editorDrawer.VisualSection != 0 {
		t.Fatalf("expected dialog to open at VisualSection 0 (Basic Connection), got %d", m.editorDrawer.VisualSection)
	}
	dialogLabel := i18n.Tf("t_agents_drawer_aria_label", i18n.Args{"title": i18n.Tf("t_agents_drawer_title", i18n.Args{"name": codexName})})
	dlgRect, ok := tt.Find(dialogLabel)
	if !ok {
		t.Fatalf("expected centered Config Dialog with label %q", dialogLabel)
	}
	wantW := dialogWidthForWindow(1280)
	wantH := dialogHeightForWindow(800)
	if math.Abs(float64(dlgRect.W-wantW)) > 4 || math.Abs(float64(dlgRect.H-wantH)) > 4 {
		t.Fatalf("dialog size = %.1fx%.1f, want ~%.1fx%.1f", dlgRect.W, dlgRect.H, wantW, wantH)
	}
	centerX := dlgRect.X + dlgRect.W/2
	centerY := dlgRect.Y + dlgRect.H/2
	if math.Abs(float64(centerX-640)) > 6 || math.Abs(float64(centerY-400)) > 6 {
		t.Fatalf("dialog not centered: rect=%+v (center %.1f, %.1f)", dlgRect, centerX, centerY)
	}

	// 2. Verify Basic Connection first screen shows URL / API Key / Model / Wire API / Auth Mode + beginner guides and NO 12-line raw preview card
	for _, want := range []string{
		i18n.T("t_agents_cfg_sec_basic"),
		i18n.T("t_agents_cfg_sec_params"),
		i18n.T("t_agents_cfg_sec_profiles"),
		i18n.T("t_agents_cfg_sec_gateway"),
		i18n.T("t_agents_form_base_url"),
		i18n.T("t_agents_form_api_key"),
		i18n.T("t_agents_form_model"),
		i18n.T("t_agents_form_wire_api"),
		i18n.T("t_agents_form_auth_mode"),
		i18n.T("t_agents_param_wire_api_guide"),
		i18n.T("t_agents_param_auth_mode_guide"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected Basic Connection screen to show %q", want)
		}
	}
	if tt.HasText(i18n.T("t_agents_raw_preview")) {
		t.Fatal("redundant 12-line raw preview card must be removed from Visual tab")
	}

	// 3. Switch to Visual Parameters via left TOC click and verify friendly titles, descriptions, enum option explanation & toggle
	if err := tt.Click(i18n.T("t_agents_cfg_sec_params")); err != nil {
		t.Fatalf("Click Visual Parameters TOC item failed: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if m.editorDrawer.VisualSection != 1 {
		t.Fatalf("VisualSection = %d, want 1", m.editorDrawer.VisualSection)
	}
	for _, want := range []string{
		"web_search_request",
		"[features]",
		i18n.T("t_agents_param_approval_policy_title"),
		i18n.T("t_agents_param_approval_policy_desc"),
		i18n.T("t_agents_param_sandbox_mode_title"),
		i18n.Tf("t_agents_param_current_option", i18n.Args{"desc": i18n.T("t_agents_param_opt_approval_on_request")}),
		i18n.T("t_agents_param_sec_features_desc"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected Visual Parameters view to show %q", want)
		}
	}

	// Apply visual param edit via module method and verify comment-preserving write-back
	var wsField visualParamItem
	for _, sec := range m.editorDrawer.cachedVisualParamSections() {
		for _, f := range sec.Items {
			if f.Section == "features" && f.Key == "web_search_request" {
				wsField = f
			}
		}
	}
	if wsField.Key == "" {
		t.Fatal("expected web_search_request field in cachedVisualParamSections")
	}
	m.applyVisualParamEdit(wsField, true, true)
	tt.Frame()
	if m.editorDrawer.ValidationErr != "" {
		t.Fatalf("unexpected ValidationErr after visual param edit: %s", m.editorDrawer.ValidationErr)
	}
	if !m.editorDrawer.ParamsDirty {
		t.Fatal("expected ParamsDirty=true after visual param edit")
	}
	if !strings.Contains(m.editorDrawer.EditBuf.String(), "web_search_request = true # toggle search") {
		t.Fatalf("expected EditBuf updated with preserved comment, got:\n%s", m.editorDrawer.EditBuf.String())
	}

	// 4. Switch to Raw tab (SubTab == 1), verify real Codex TOML TOC and click-to-jump
	m.editorDrawer.SubTab = 1
	m.bumpEditor()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()

	outline := m.editorDrawer.cachedOutlineEntries()
	var featuresEntry, targetEntry configTOCEntry
	for _, e := range outline {
		switch e.Label {
		case "features":
			featuresEntry = e
		case "profiles.deep_target":
			targetEntry = e
		}
	}
	if featuresEntry.Line <= 1 {
		t.Fatalf("expected [features] outline entry, got %+v", featuresEntry)
	}
	// Click visible Raw TOC button directly to test interactive click-to-jump
	if err := tt.Click(fmt.Sprintf("%s L%d", featuresEntry.Label, featuresEntry.Line)); err != nil {
		t.Fatalf("Click Raw TOC button for [features] failed: %v", err)
	}
	tt.Frame()
	if got := m.editorDrawer.CodeEditor.CursorPos().Line; got != featuresEntry.Line-1 {
		t.Fatalf("after clicking [features] TOC button, CursorPos().Line = %d, want %d", got, featuresEntry.Line-1)
	}

	if targetEntry.Line <= 30 {
		t.Fatalf("expected [profiles.deep_target] near bottom (line > 30), got %+v", targetEntry)
	}
	tocBtnLabel := fmt.Sprintf("%s L%d", targetEntry.Label, targetEntry.Line)
	if _, found := tt.Find(tocBtnLabel); !found {
		t.Fatalf("expected Raw TOC button %q to be mounted", tocBtnLabel)
	}
	m.jumpEditorToLine(targetEntry.Line, targetEntry.ID, p.AccentSoft)
	tt.Frame()

	if got := m.editorDrawer.CodeEditor.CursorPos().Line; got != targetEntry.Line-1 {
		t.Fatalf("CodeEditor.CursorPos().Line = %d, want %d (1-based line %d)", got, targetEntry.Line-1, targetEntry.Line)
	}
	if len(m.editorDrawer.CodeEditor.LineBackgrounds) == 0 || m.editorDrawer.CodeEditor.LineBackgrounds[0].First != targetEntry.Line-1 {
		t.Fatalf("expected LineBackgrounds highlight at line %d, got %+v", targetEntry.Line-1, m.editorDrawer.CodeEditor.LineBackgrounds)
	}
	if m.editorDrawer.ActiveTOCLine != targetEntry.Line {
		t.Fatalf("ActiveTOCLine = %d, want %d", m.editorDrawer.ActiveTOCLine, targetEntry.Line)
	}

	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in Config Dialog: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites in Config Dialog: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects in Config Dialog: %v", got)
	}
}

func TestEditorDialogScrollStability(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	var codexKey, codexPath string
	for _, ag := range m.agents {
		if ag.Spec.ID == "codex" && ag.PrimaryConfigPath != "" {
			codexKey = ag.Key
			codexPath = ag.PrimaryConfigPath
			break
		}
	}
	m.demoFiles[codexPath] = buildTallCodexConfigTOML()

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 720)
	tt.Frame()

	m.OpenAgentEditor(codexKey, 0)
	m.editorDrawer.VisualSection = 1 // Visual Parameters with 30+ fields
	m.bumpEditor()
	tt.Advance(350 * time.Millisecond)
	tt.Frame()

	// Find a top item in the right-hand Visual Parameters pane and scroll down inside it
	topAnchor, ok := tt.Find(i18n.T("t_agents_cfg_params_title"))
	if !ok {
		t.Fatal("expected Visual Parameters title in right pane")
	}
	scrollPt := ui.Point{X: topAnchor.X + 120, Y: topAnchor.Y + 180}
	tt.Scroll(scrollPt, 0, 480)
	tt.Frame()

	afterScroll, ok := tt.Find(i18n.T("t_agents_cfg_params_title"))
	if !ok {
		t.Fatal("expected Visual Parameters title after scroll")
	}
	if afterScroll.Y >= topAnchor.Y-20 {
		t.Fatalf("expected right-hand ScrollView to scroll down: before Y=%.1f, after Y=%.1f", topAnchor.Y, afterScroll.Y)
	}

	// Trigger an unrelated global BumpUI() AND a local visual param edit — ScrollView must NOT snap back to top!
	uikit.BumpUI()
	tt.Frame()
	afterBump, _ := tt.Find(i18n.T("t_agents_cfg_params_title"))
	if math.Abs(float64(afterBump.Y-afterScroll.Y)) > 2 {
		t.Fatalf("ScrollView snapped after uikit.BumpUI(): scrolled Y=%.1f, afterBump Y=%.1f", afterScroll.Y, afterBump.Y)
	}

	var flagField visualParamItem
	for _, sec := range m.editorDrawer.cachedVisualParamSections() {
		for _, f := range sec.Items {
			if f.Key == "custom_flag_10" {
				flagField = f
			}
		}
	}
	if flagField.Key == "" {
		t.Fatal("expected custom_flag_10 in parsed params")
	}
	m.applyVisualParamEdit(flagField, true, true)
	tt.Frame()
	afterEdit, _ := tt.Find(i18n.T("t_agents_cfg_params_title"))
	if math.Abs(float64(afterEdit.Y-afterScroll.Y)) > 40 {
		t.Fatalf("ScrollView snapped back to top after local param toggle: scrolled Y=%.1f, afterEdit Y=%.1f (initial Y=%.1f)", afterScroll.Y, afterEdit.Y, topAnchor.Y)
	}
}

func TestAgentsReactivityBudgetZeroRebuildOnUnrelatedBumpUI(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 800)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	// 1. Agents home view: unrelated global BumpUI() must produce Made == 0
	beforeHome := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterHome := tt.Stats()
	if delta := afterHome.Made - beforeHome.Made; delta != 0 {
		t.Fatalf("Agents home rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}

	// 2. Config Dialog open on Visual Basic Connection: unrelated global BumpUI() must produce Made == 0
	m.OpenAgentEditor(m.agents[0].Key, 0)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	beforeDlg := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterDlg := tt.Stats()
	if delta := afterDlg.Made - beforeDlg.Made; delta != 0 {
		t.Fatalf("Agents Config Dialog (Visual) rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}

	// 3. Config Dialog open on Raw tab with TOC: unrelated global BumpUI() must produce Made == 0
	m.editorDrawer.SubTab = 1
	m.bumpEditor()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	beforeRaw := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterRaw := tt.Stats()
	if delta := afterRaw.Made - beforeRaw.Made; delta != 0 {
		t.Fatalf("Agents Config Dialog (Raw+TOC) rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}

	// 4. Config Dialog open on Visual Parameters (with full encyclopedia cards): unrelated BumpUI() must produce Made == 0
	m.editorDrawer.SubTab = 0
	m.editorDrawer.VisualSection = 1
	m.bumpEditor()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	beforeParams := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterParams := tt.Stats()
	if delta := afterParams.Made - beforeParams.Made; delta != 0 {
		t.Fatalf("Agents Config Dialog (Visual Parameters) rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}
}

func TestConfigParamDocsAndMultilingualSearch(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)

	for _, loc := range []string{"zh-Hans", "en"} {
		i18n.SetActive(loc)

		// 1. Known Codex, Claude, Gemini & Universal keys must resolve with non-empty friendly titles & explanations
		knownCases := []struct {
			sec, key, kind string
		}{
			{"", "model", "string"},
			{"", "model_provider", "string"},
			{"", "model_reasoning_effort", "enum"},
			{"", "model_reasoning_summary", "enum"},
			{"", "model_verbosity", "enum"},
			{"", "approval_policy", "enum"},
			{"", "sandbox_mode", "enum"},
			{"model_providers.custom", "wire_api", "enum"},
			{"model_providers.custom", "base_url", "string"},
			{"model_providers.custom", "request_max_retries", "int"},
			{"model_providers.custom", "stream_idle_timeout_ms", "int"},
			{"features", "web_search_request", "bool"},
			{"features", "experimental_use_rmcp_client", "bool"},
			{"history", "persistence", "enum"},
			{"tui", "notifications", "bool"},
			{"env", "ANTHROPIC_BASE_URL", "string"},
			{"env", "ANTHROPIC_AUTH_TOKEN", "string"},
			{"env", "API_TIMEOUT_MS", "string"},
			{"", "alwaysThinkingEnabled", "bool"},
			{"permissions", "defaultMode", "enum"},
			{"", "autoUpdatesChannel", "enum"},
			{"", "selectedAuthType", "enum"},
			{"", "vimMode", "bool"},
			{"", "checkpointing", "bool"},
			{"projects.demo", "trust_level", "enum"},
		}
		for _, tc := range knownCases {
			doc := resolveParamDoc(tc.sec, tc.key, tc.kind)
			if !doc.Known || strings.TrimSpace(doc.Title) == "" || strings.TrimSpace(doc.Description) == "" {
				t.Fatalf("[%s] expected known param doc for (%q, %q), got %+v", loc, tc.sec, tc.key, doc)
			}
		}

		// 2. Enum option explanations
		optCases := []struct {
			sec, key, val string
		}{
			{"", "model_reasoning_effort", "minimal"},
			{"", "model_reasoning_effort", "xhigh"},
			{"", "approval_policy", "on-request"},
			{"", "approval_policy", "never"},
			{"", "sandbox_mode", "read-only"},
			{"", "sandbox_mode", "workspace-write"},
			{"", "sandbox_mode", "danger-full-access"},
			{"", "wire_api", "responses"},
			{"", "wire_api", "chat_completions"},
			{"", "auth_mode", "chatgpt"},
			{"permissions", "defaultMode", "acceptEdits"},
			{"permissions", "defaultMode", "bypassPermissions"},
			{"", "selectedAuthType", "oauth-personal"},
		}
		for _, oc := range optCases {
			if got := resolveParamOptionDoc(oc.sec, oc.key, oc.val); strings.TrimSpace(got) == "" {
				t.Fatalf("[%s] missing option doc for (%q, %q, %q)", loc, oc.sec, oc.key, oc.val)
			}
		}

		// 3. Section docs + custom fallback
		for _, sec := range []string{"", "model_providers.custom", "mcp_servers.github", "profiles.fast", "features", "sandbox_workspace_write", "tui", "history", "env", "permissions", "hooks", "projects.demo"} {
			sd := resolveSectionDoc(sec)
			if !sd.Known || strings.TrimSpace(sd.Description) == "" {
				t.Fatalf("[%s] expected known section doc for %q, got %+v", loc, sec, sd)
			}
		}
		if customSec := resolveSectionDoc("custom_vendor_block"); customSec.Known || !strings.Contains(customSec.Description, "custom_vendor_block") {
			t.Fatalf("[%s] unexpected custom section fallback: %+v", loc, customSec)
		}

		// 4. Unknown parameter fallback must never be blank
		for _, kind := range []string{"bool", "int", "string"} {
			fb := resolveParamDoc("custom_section", "my_custom_toggle", kind)
			if fb.Known || fb.Title != "My Custom Toggle" || strings.TrimSpace(fb.Description) == "" {
				t.Fatalf("[%s] unexpected unknown param fallback (%s): %+v", loc, kind, fb)
			}
		}
	}

	// 5. Keyword search by plain-language Chinese & English descriptions/titles
	sections := parseVisualParams(formats.FormatTOML, sampleCodexConfigTOML)
	claudeSections := parseVisualParams(formats.FormatJSON, sampleClaudeSettingsJSONC)
	allSections := append(append([]visualParamSection(nil), sections...), claudeSections...)

	hasKey := func(filtered []visualParamSection, wantKey string) bool {
		for _, sec := range filtered {
			for _, it := range sec.Items {
				if it.Key == wantKey {
					return true
				}
			}
		}
		return false
	}

	i18n.SetActive("zh-Hans")
	if !hasKey(filterVisualParamSections(allSections, "审批"), "approval_policy") {
		t.Fatal("zh-Hans search '审批' must match approval_policy")
	}
	if !hasKey(filterVisualParamSections(allSections, "沙箱"), "sandbox_mode") {
		t.Fatal("zh-Hans search '沙箱' must match sandbox_mode")
	}
	if !hasKey(filterVisualParamSections(allSections, "思考"), "alwaysThinkingEnabled") {
		t.Fatal("zh-Hans search '思考' must match alwaysThinkingEnabled")
	}
	if !hasKey(filterVisualParamSections(allSections, "超时"), "startup_timeout_sec") {
		t.Fatal("zh-Hans search '超时' must match startup_timeout_sec")
	}

	i18n.SetActive("en")
	if !hasKey(filterVisualParamSections(allSections, "approval"), "approval_policy") {
		t.Fatal("en search 'approval' must match approval_policy")
	}
	if !hasKey(filterVisualParamSections(allSections, "sandbox"), "sandbox_mode") {
		t.Fatal("en search 'sandbox' must match sandbox_mode")
	}
	if !hasKey(filterVisualParamSections(allSections, "thinking"), "alwaysThinkingEnabled") {
		t.Fatal("en search 'thinking' must match alwaysThinkingEnabled")
	}
}

func TestEditorDialogEnterAndExitAnimation(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 800)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	// 1. Opening Config Dialog must trigger native Enter spring animation on direct Overlay children
	m.OpenAgentEditor(m.agents[0].Key, 0)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected tt.Animating() == true on Config Dialog enter frame (back & panel must be direct children of ui.Overlay)")
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if tt.Animating() {
		t.Fatal("expected Config Dialog enter animation to settle after 500ms")
	}

	// 2. Closing Config Dialog must trigger native Exit animation before removal
	m.CloseEditorDrawer()
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("expected tt.Animating() == true on Config Dialog exit frame (leaveLayer only animates direct children of ui.Overlay)")
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if tt.Animating() {
		t.Fatal("expected Config Dialog exit animation to finish after 300ms")
	}
}

func TestEditorSaveAfterSwitchingSectionPreservesParamEdits(t *testing.T) {
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "config.toml")
	initialTOML := `model = "gpt-5.4"
model_provider = "custom"

[model_providers.custom]
name = "Custom"
base_url = "https://api.example.com/v1"
wire_api = "responses"

[mcp_servers.github]
command = "npx"
startup_timeout_sec = 30
`
	if err := os.WriteFile(cfgFile, []byte(initialTOML), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	h := newStubAgentsHost(false)
	h.snapDir = filepath.Join(tmpDir, "snaps")
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	spec, ok := registry.FindSpec("codex")
	if !ok {
		t.Fatal("codex spec missing")
	}
	ag := registry.DiscoveredAgent{
		Key:               "windows:codex",
		Installed:         true,
		Env:               h.envs[0],
		Spec:              spec,
		PrimaryConfigPath: cfgFile,
		Files: []registry.DiscoveredFile{
			{
				Spec:    registry.ConfigFileSpec{Role: "config", Label: "config.toml", Editable: true, Primary: true},
				AbsPath: cfgFile,
				Format:  formats.FormatTOML,
				Exists:  true,
			},
		},
	}
	ag.Visual = registry.ReadVisualConfig(ag)
	m.SetAgents([]registry.DiscoveredAgent{ag})

	m.OpenAgentEditor(ag.Key, 0)
	if m.editorDrawer.EditBuf == nil {
		t.Fatal("expected EditBuf loaded synchronously in headless mode")
	}

	// 1) In Params section (1), modify startup_timeout_sec = 45, then switch back to Basic section (0) and Save.
	m.editorDrawer.VisualSection = 1
	var timeoutItem visualParamItem
	found := false
	for _, sec := range m.editorDrawer.cachedVisualParamSections() {
		for _, it := range sec.Items {
			if it.Key == "startup_timeout_sec" {
				timeoutItem = it
				found = true
			}
		}
	}
	if !found {
		t.Fatal("startup_timeout_sec param not found")
	}
	m.applyVisualParamEdit(timeoutItem, "45", false)
	if !m.editorDrawer.ParamsDirty {
		t.Fatal("expected ParamsDirty == true after param edit")
	}

	// Switch back to Basic Connection section without changing basic fields, then save via unified entrypoint.
	m.editorDrawer.VisualSection = 0
	m.saveEditorConfig(false)
	deadline := time.Now().Add(5 * time.Second)
	for m.editorDrawer.Saving && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.editorDrawer.Saving {
		t.Fatal("timed out waiting for save after section switch")
	}

	rawAfter, err := os.ReadFile(cfgFile)
	if err != nil {
		t.Fatalf("read saved config.toml: %v", err)
	}
	if !strings.Contains(string(rawAfter), "startup_timeout_sec = 45") {
		t.Fatalf("param edit was lost when saving from Basic section:\n%s", string(rawAfter))
	}
	if !strings.Contains(m.editorDrawer.EditBuf.String(), "startup_timeout_sec = 45") {
		t.Fatalf("reloaded EditBuf lost startup_timeout_sec = 45:\n%s", m.editorDrawer.EditBuf.String())
	}

	// 2) Edit BOTH a param (startup_timeout_sec = 60) AND a Basic Connection field (Model = "gpt-5.5"), then save from Basic.
	m.editorDrawer.VisualSection = 1
	m.applyVisualParamEdit(timeoutItem, "60", false)
	m.editorDrawer.VisualSection = 0
	m.editorDrawer.Model = "gpt-5.5"
	m.saveEditorConfig(false)
	deadline = time.Now().Add(5 * time.Second)
	for m.editorDrawer.Saving && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.editorDrawer.Saving {
		t.Fatal("timed out waiting for combined visual+param save")
	}

	rawCombined, err := os.ReadFile(cfgFile)
	if err != nil {
		t.Fatalf("read combined config.toml: %v", err)
	}
	if !strings.Contains(string(rawCombined), "startup_timeout_sec = 60") || !strings.Contains(string(rawCombined), `model = "gpt-5.5"`) {
		t.Fatalf("expected BOTH param and basic edits preserved on disk:\n%s", string(rawCombined))
	}
}

func TestTOMLVisualParamsPreserveQuotedVsNestedDottedPaths(t *testing.T) {
	src := `[model_providers."a.b"]
base_url = "https://quoted.example"

[model_providers.a.b]
base_url = "https://nested.example"
`
	secs := parseTOMLVisualParams(src)
	var quotedItem, nestedItem visualParamItem
	var foundQuoted, foundNested bool
	for _, sec := range secs {
		for _, it := range sec.Items {
			if it.Key != "base_url" {
				continue
			}
			if sec.Name == `model_providers."a.b"` {
				quotedItem = it
				foundQuoted = true
			} else if sec.Name == "model_providers.a.b" {
				nestedItem = it
				foundNested = true
			}
		}
	}
	if !foundQuoted || !foundNested {
		t.Fatalf("expected distinct sections for quoted and nested dotted paths, got sections=%+v", secs)
	}
	if quotedItem.ID == nestedItem.ID {
		t.Fatalf("expected distinct item IDs, both were %q", quotedItem.ID)
	}
	if len(quotedItem.Path) != 3 || quotedItem.Path[1] != "a.b" {
		t.Fatalf("expected quoted path [model_providers a.b base_url], got %v", quotedItem.Path)
	}
	if len(nestedItem.Path) != 4 || nestedItem.Path[1] != "a" || nestedItem.Path[2] != "b" {
		t.Fatalf("expected nested path [model_providers a b base_url], got %v", nestedItem.Path)
	}

	// Edit model_providers.a.b -> must NOT overwrite model_providers."a.b"
	updated, err := patchVisualParamValue(formats.FormatTOML, src, nestedItem, "https://nested-updated.example")
	if err != nil {
		t.Fatalf("patchVisualParamValue(nested) failed: %v", err)
	}
	parsed, err := formats.ParseTOML(updated)
	if err != nil {
		t.Fatalf("ParseTOML failed: %v", err)
	}
	mp := parsed["model_providers"].(map[string]any)
	if got := mp["a.b"].(map[string]any)["base_url"]; got != "https://quoted.example" {
		t.Fatalf("editing nested path corrupted quoted provider: got %v\n%s", got, updated)
	}
	if got := mp["a"].(map[string]any)["b"].(map[string]any)["base_url"]; got != "https://nested-updated.example" {
		t.Fatalf("nested provider was not updated: got %v\n%s", got, updated)
	}
}

func TestNumericParamPreservesIntegralFloatType(t *testing.T) {
	src := "temperature = 1.0\n"
	sections := parseTOMLVisualParams(src)
	item := sections[0].Items[0]
	if item.Kind != "float" {
		t.Fatalf("TOML float 1.0 misclassified as %q", item.Kind)
	}
	for _, input := range []string{"0.7", "1", "2.0"} {
		updated, err := patchVisualParamValue(formats.FormatTOML, src, item, input)
		if err != nil {
			t.Fatal(err)
		}
		obj, err := formats.ParseTOML(updated)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := obj["temperature"].(float64); !ok {
			t.Fatalf("numeric input %s changed the TOML type: %s", input, updated)
		}
	}
}

func TestNumericParamInvalidInputRejectedWithoutStringCoercion(t *testing.T) {
	src := "[mcp_servers.github]\nstartup_timeout_sec = 30\ntemperature = 0.7\n"
	secs := parseTOMLVisualParams(src)
	var intItem, floatItem visualParamItem
	for _, sec := range secs {
		for _, it := range sec.Items {
			if it.Key == "startup_timeout_sec" {
				intItem = it
			} else if it.Key == "temperature" {
				floatItem = it
			}
		}
	}
	if intItem.Kind != "int" || floatItem.Kind != "float" {
		t.Fatalf("expected int and float kinds, got int=%q float=%q", intItem.Kind, floatItem.Kind)
	}

	// Invalid integer "30s" must return an error and NEVER coerce to string `"30s"`.
	if patched, err := patchVisualParamValue(formats.FormatTOML, src, intItem, "30s"); err == nil {
		t.Fatalf("expected error for invalid int '30s', got patched:\n%s", patched)
	}
	// Invalid float "hot" must return an error and NEVER coerce to string `"hot"`.
	if patched, err := patchVisualParamValue(formats.FormatTOML, src, floatItem, "hot"); err == nil {
		t.Fatalf("expected error for invalid float 'hot', got patched:\n%s", patched)
	}

	// End-to-end through applyVisualParamEdit + saveEditorConfig: invalid value blocks save and keeps buffer intact.
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.LoadDemoData()
	for _, ag := range m.agents {
		if ag.Spec.ID == "codex" {
			m.demoFiles[ag.PrimaryConfigPath] = src
			m.OpenAgentEditor(ag.Key, 0)
			break
		}
	}
	if m.editorDrawer.LoadedFormat != formats.FormatTOML {
		t.Fatal("expected a loaded Codex TOML draft")
	}

	m.applyVisualParamEdit(intItem, "30s", false)
	if m.editorDrawer.ValidationErr == "" {
		t.Fatal("expected ValidationErr set on invalid numeric input")
	}
	if strings.Contains(m.editorDrawer.EditBuf.String(), `"30s"`) {
		t.Fatalf("buffer was corrupted with string value:\n%s", m.editorDrawer.EditBuf.String())
	}
	if !strings.Contains(m.editorDrawer.EditBuf.String(), "startup_timeout_sec = 30") {
		t.Fatalf("expected original integer preserved:\n%s", m.editorDrawer.EditBuf.String())
	}

	// Attempting to save while invalid must stay blocked (keeping ValidationErr).
	m.saveEditorConfig(false)
	if m.editorDrawer.ValidationErr == "" {
		t.Fatal("expected saveEditorConfig to remain blocked while numeric validation error is active")
	}

	// Fixing to valid integer "45" clears error and writes integer 45 (not string "45").
	m.applyVisualParamEdit(intItem, "45", false)
	if m.editorDrawer.ValidationErr != "" {
		t.Fatalf("expected ValidationErr cleared after valid integer, got %q", m.editorDrawer.ValidationErr)
	}
	if !strings.Contains(m.editorDrawer.EditBuf.String(), "startup_timeout_sec = 45") {
		t.Fatalf("expected integer 45 written to buffer:\n%s", m.editorDrawer.EditBuf.String())
	}
}
