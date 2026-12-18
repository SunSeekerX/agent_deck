package ui

import (
	"bytes"
	"encoding/json"
	"go/format"
	"path/filepath"
	"slices"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui/editor"
)

// editorCfg returns the active normalized global EditorConfig.
func (m *Module) editorCfg() appcfg.EditorConfig {
	if m != nil && m.host != nil {
		cfg := m.host.Config().Editor
		cfg.Normalize()
		return cfg
	}
	return uikit.CurrentEditorPrefs()
}

// updateGlobalEditorConfig mutates the global Config.Editor and broadcasts ConfigChangedEvent
// so the Settings -> Editor section and every editor across the app stay strictly in sync.
func (m *Module) updateGlobalEditorConfig(mutate func(*appcfg.EditorConfig)) {
	if m == nil || m.host == nil || mutate == nil {
		return
	}
	m.host.UpdateConfig(func(c *appcfg.Config) {
		mutate(&c.Editor)
		c.Editor.Normalize()
	})
	uikit.SetEditorPrefs(m.host.Config().Editor)
	m.host.SaveConfigAsync()
	if bus := m.host.Events(); bus != nil {
		uistore.Publish(bus, host.ConfigChangedEvent{Reason: "editor_prefs"})
	}
}

// openGlobalEditorSettings navigates directly to Settings -> Editor.
func (m *Module) openGlobalEditorSettings() {
	if m != nil && m.host != nil {
		m.host.Navigate(host.ModuleSettings, "editor")
	}
}

// migrateLegacyWorkspaceEditorPrefs seeds global Config.Editor from any non-default
// legacy code_workspace.json preferences on first upgrade so editing one global option
// (such as TabSize) never resets unrelated existing workspace preferences.
func migrateLegacyWorkspaceEditorPrefs(dst *appcfg.EditorConfig, d codews.CodeWorkspaceState) bool {
	if dst == nil {
		return false
	}
	changed := false
	if v := strings.ToLower(strings.TrimSpace(d.EditorLineNumbers)); v != "" && v != "on" {
		dst.LineNumbers = v
		changed = true
	}
	if v := strings.ToLower(strings.TrimSpace(d.EditorWhitespace)); v != "" && v != "selection" {
		dst.Whitespace = v
		changed = true
	}
	if rulers := appcfg.NormalizeEditorRulers(d.EditorRulers); len(rulers) > 0 {
		dst.Rulers = rulers
		changed = true
	}
	if d.EditorHideIndentGuides {
		dst.HideIndentGuides = true
		changed = true
	}
	if d.DisableStickyScroll {
		dst.DisableStickyScroll = true
		changed = true
	}
	if v := strings.ToLower(strings.TrimSpace(d.MultiCursorModifier)); v != "" && v != "alt" {
		dst.MultiCursorModifier = v
		changed = true
	}
	if d.VimModeEnabled {
		dst.VimMode = true
		changed = true
	}
	if d.DisableEditorConfig {
		dst.DisableEditorConfig = true
		changed = true
	}
	if d.DisableEmmet {
		dst.DisableEmmet = true
		changed = true
	}
	if d.DisableSnippets {
		dst.DisableSnippets = true
		changed = true
	}
	if d.DisableLSP {
		dst.DisableLSP = true
		changed = true
	}
	if d.DisableInlayHints {
		dst.DisableInlayHints = true
		changed = true
	}
	if v := strings.TrimSpace(d.AutoSaveMode); v != "" && !strings.EqualFold(v, "off") {
		dst.AutoSaveMode = v
		changed = true
	}
	if d.TrimTrailingOnSave {
		dst.TrimTrailingOnSave = true
		changed = true
	}
	if d.InsertNewlineOnSave {
		dst.InsertNewlineOnSave = true
		changed = true
	}
	if d.LocalHistoryRetentionDays > 0 && d.LocalHistoryRetentionDays != 30 {
		dst.LocalHistoryRetentionDays = d.LocalHistoryRetentionDays
		changed = true
	}
	if d.LocalHistoryMaxEntries > 0 && d.LocalHistoryMaxEntries != 50 {
		dst.LocalHistoryMaxEntries = d.LocalHistoryMaxEntries
		changed = true
	}
	if d.EditorTabMode == codews.EditorTabVertical {
		dst.TabMode = "vertical"
		changed = true
	}
	if d.DisablePreviewTabs {
		dst.DisablePreviewTabs = true
		changed = true
	}
	if changed {
		dst.Normalize()
	}
	return changed
}

// syncInitialGlobalEditorPrefs merges global Config.Editor on startup without clobbering
// legacy code_workspace.json preferences when global [editor] has not been customized yet.
func (m *Module) syncInitialGlobalEditorPrefs() {
	if m == nil || m.host == nil {
		return
	}
	ec := m.editorCfg()
	if !ec.Equal(appcfg.DefaultEditorConfig()) {
		m.syncEditorPrefsFromGlobalConfig()
		return
	}
	// Preserve existing workspace preferences by seeding global [editor] once when global config is still untouched.
	seeded := ec
	if migrateLegacyWorkspaceEditorPrefs(&seeded, m.codeWS.Data) {
		m.host.UpdateConfig(func(c *appcfg.Config) {
			c.Editor = seeded
			c.Editor.Normalize()
		})
		uikit.SetEditorPrefs(m.host.Config().Editor)
		m.host.SaveConfigAsync()
		ec = m.editorCfg()
	}
	// Apply new global defaults (TabSize, Indent, LineHeight, etc.) to any already-restored tabs.
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		m.applyGlobalIndentIfNotOverridden(tab, ec)
	}
	m.syncAllEditorViewOptions()
}

// syncEditorPrefsFromGlobalConfig applies global Config.Editor onto CodeWorkspaceData and all open editor states
// (primary, secondary split, and torn-out floating windows) while respecting per-tab manual overrides and .editorconfig.
func (m *Module) syncEditorPrefsFromGlobalConfig() {
	if m == nil {
		return
	}
	ec := m.editorCfg()
	prevDisableEC := m.codeWS.Data.DisableEditorConfig
	prevVim := m.codeWS.Data.VimModeEnabled
	prevDisableLSP := m.codeWS.Data.DisableLSP
	prevDisableInlay := m.codeWS.Data.DisableInlayHints

	m.codeWS.Data.EditorLineNumbers = ec.NormalizedLineNumbers()
	m.codeWS.Data.EditorWhitespace = ec.NormalizedWhitespace()
	m.codeWS.Data.EditorRulers = slices.Clone(appcfg.NormalizeEditorRulers(ec.Rulers))
	m.codeWS.Data.EditorHideIndentGuides = ec.HideIndentGuides
	m.codeWS.Data.DisableStickyScroll = ec.DisableStickyScroll
	m.codeWS.Data.MultiCursorModifier = ec.NormalizedMultiCursorModifier()
	m.codeWS.Data.VimModeEnabled = ec.VimMode
	m.codeWS.Data.DisableEditorConfig = ec.DisableEditorConfig
	m.codeWS.Data.DisableEmmet = ec.DisableEmmet
	m.codeWS.Data.DisableSnippets = ec.DisableSnippets
	m.codeWS.Data.DisableLSP = ec.DisableLSP
	m.codeWS.Data.DisableInlayHints = ec.DisableInlayHints
	m.codeWS.Data.AutoSaveMode = ec.NormalizedAutoSaveMode()
	m.codeWS.Data.TrimTrailingOnSave = ec.TrimTrailingOnSave
	m.codeWS.Data.InsertNewlineOnSave = ec.InsertNewlineOnSave
	m.codeWS.Data.LocalHistoryRetentionDays = ec.EffectiveLocalHistoryRetentionDays()
	m.codeWS.Data.LocalHistoryMaxEntries = ec.EffectiveLocalHistoryMaxEntries()
	if ec.NormalizedTabMode() == "vertical" {
		m.codeWS.Data.EditorTabMode = codews.EditorTabVertical
	} else {
		m.codeWS.Data.EditorTabMode = codews.EditorTabHorizontal
	}
	m.codeWS.Data.DisablePreviewTabs = ec.DisablePreviewTabs

	if m.codeWS.LocalHistory != nil {
		m.codeWS.LocalHistory.SetLimits(
			ec.EffectiveLocalHistoryRetentionDays(),
			ec.EffectiveLocalHistoryMaxEntries(),
		)
	}

	if prevDisableLSP != ec.DisableLSP {
		m.applyGlobalLSPDisabled(ec.DisableLSP)
	}
	if prevDisableInlay != ec.DisableInlayHints {
		m.applyGlobalInlayHintsDisabled(ec.DisableInlayHints)
	}

	if prevDisableEC != ec.DisableEditorConfig {
		for _, tab := range m.codeWS.Tabs {
			if tab == nil {
				continue
			}
			if ec.DisableEditorConfig {
				tab.EditorConfig = codews.EditorConfigProps{}
			} else {
				m.applyTabEditorConfig(tab)
			}
		}
	}

	defaultWrap := ec.SoftWrapEnabled()
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		if ec.VimMode && !prevVim {
			ensureTabVimState(tab).ResetToNormal()
		}
		if !tab.UserOverrodeWrap {
			tab.SoftWrap = defaultWrap
		}
		m.applyGlobalIndentIfNotOverridden(tab, ec)
	}

	m.syncAllEditorViewOptions()
	m.editorRev.Bump()
}

// tabEditorConfigIndentMasks reports separately whether active .editorconfig controls
// indent style vs indent size/tab width, so setting only one does not block the other global default.
func (m *Module) tabEditorConfigIndentMasks(tab *codeEditorTab) (hasStyle, hasSize bool) {
	if tab == nil || m.codeWS.Data.DisableEditorConfig || !tab.EditorConfig.Matched {
		return false, false
	}
	hasStyle = tab.EditorConfig.IndentStyle == "tab" || tab.EditorConfig.IndentStyle == "space"
	hasSize = tab.EditorConfig.IndentSize > 0 || tab.EditorConfig.TabWidth > 0
	return hasStyle, hasSize
}

func (m *Module) applyGlobalIndentIfNotOverridden(tab *codeEditorTab, ec appcfg.EditorConfig) {
	if tab == nil || tab.UserOverrodeIndent {
		return
	}
	hasECStyle, hasECSize := m.tabEditorConfigIndentMasks(tab)
	if hasECStyle && hasECSize {
		return
	}
	indent := uikit.ParseEditorIndentStyle(ec.NormalizedIndentStyle())
	tabSize := ec.EffectiveTabSize()
	if !hasECStyle {
		tab.DefaultIndent = indent
	}
	if !hasECSize {
		tab.DefaultTabSize = tabSize
	}
	tab.HasDefaultIndent = true
	for _, st := range m.allStatesForTab(tab) {
		if !hasECStyle {
			st.Indent = indent
		}
		if !hasECSize {
			st.TabSize = tabSize
		}
	}
}

// allStatesForTab returns all live editor.State instances bound to tab (primary, secondary split, tear-out window).
func (m *Module) allStatesForTab(tab *codeEditorTab) []*editor.State {
	if tab == nil {
		return nil
	}
	var out []*editor.State
	if tab.State != nil {
		out = append(out, tab.State)
	}
	if tab.SecondaryState != nil {
		out = append(out, tab.SecondaryState)
	}
	if m != nil && m.codeWS.EditorTearOuts != nil {
		if entry := m.codeWS.EditorTearOuts[canonicalTabPathKey(tab.Path)]; entry != nil && entry.State != nil {
			out = append(out, entry.State)
		}
	}
	return out
}

// defaultDiffLayout returns the global preferred Diff layout (split by default).
func (m *Module) defaultDiffLayout() editor.DiffLayout {
	if m.editorCfg().NormalizedDiffLayout() == "unified" {
		return editor.DiffUnified
	}
	return editor.DiffSplit
}

// defaultDiffSoftWrap returns the global preferred Diff soft-wrap flag (true by default).
func (m *Module) defaultDiffSoftWrap() bool {
	return m.editorCfg().DiffSoftWrapEnabled()
}

// applyFormatOnSaveIfEnabled formats bufContent for targetPath using tab's effective indent settings
// when EditorConfig.FormatOnSave is enabled. Shared across regular Save, Untitled first save, and Save As.
func (m *Module) applyFormatOnSaveIfEnabled(tab *codeEditorTab, targetPath, bufContent string) (string, bool) {
	ec := m.editorCfg()
	if !ec.FormatOnSave {
		return bufContent, false
	}
	ts := ec.EffectiveTabSize()
	useTabs := ec.NormalizedIndentStyle() == "tabs"
	if tab != nil && tab.State != nil {
		if tab.State.TabSize > 0 {
			ts = tab.State.TabSize
		}
		if tab.State.Indent == editor.IndentTabs {
			useTabs = true
		} else if tab.State.Indent == editor.IndentSpaces {
			useTabs = false
		}
	}
	return formatFastInProcessForSave(targetPath, bufContent, ts, useTabs)
}

// formatFastInProcessForSave runs zero-subprocess built-in formatting (Go / JSON) before saving
// when EditorConfig.FormatOnSave is enabled. Never mutates invalid source code.
func formatFastInProcessForSave(filePath, content string, tabSize int, useTabs bool) (string, bool) {
	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".go":
		formatted, err := format.Source([]byte(content))
		if err != nil {
			return content, false
		}
		out := string(formatted)
		return out, out != content
	case ".json":
		indent := "  "
		if useTabs {
			indent = "\t"
		} else if tabSize >= 1 && tabSize <= 16 {
			indent = strings.Repeat(" ", tabSize)
		}
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(content), "", indent); err != nil {
			return content, false
		}
		out := strings.TrimRight(buf.String(), " \t\r\n") + "\n"
		return out, out != content
	default:
		return content, false
	}
}
