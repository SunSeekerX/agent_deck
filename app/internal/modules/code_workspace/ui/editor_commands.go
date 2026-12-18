package ui

import (
	"fmt"
	"slices"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// =============================================================================
// 1. Editor View Preferences (Line Numbers, Whitespace, Rulers, Indent Guides, Read-Only)
// =============================================================================

func parseEditorLineNumbersMode(raw string) editor.LineNumbers {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "relative":
		return editor.LineNumbersRelative
	case "off":
		return editor.LineNumbersOff
	default:
		return editor.LineNumbersOn
	}
}

func parseEditorWhitespaceMode(raw string) editor.Whitespace {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "all":
		return editor.WhitespaceAll
	case "trailing":
		return editor.WhitespaceTrailing
	case "none":
		return editor.WhitespaceNone
	case "boundary":
		return editor.WhitespaceBoundary
	default:
		return editor.WhitespaceSelection
	}
}

func (m *Module) applyEditorViewOptionsToState(tab *codeEditorTab, st *editor.State) {
	if tab == nil || st == nil {
		return
	}
	ec := m.editorCfg()
	hasECStyle, hasECSize := m.tabEditorConfigIndentMasks(tab)
	uikit.ApplyEditorPrefsToState(st, ec, uikit.EditorPrefsApplyOptions{
		SkipIndent:      true,
		SkipSoftWrap:    true,
		SkipRulers:      true,
		SkipCursorShape: true,
	})
	if !tab.UserOverrodeIndent {
		if !hasECStyle {
			st.Indent = uikit.ParseEditorIndentStyle(ec.NormalizedIndentStyle())
			tab.DefaultIndent = st.Indent
		}
		if !hasECSize {
			st.TabSize = ec.EffectiveTabSize()
			tab.DefaultTabSize = st.TabSize
		}
		if !hasECStyle || !hasECSize {
			tab.HasDefaultIndent = true
		}
	}
	st.SoftWrap = tab.SoftWrap
	st.LineNumbers = parseEditorLineNumbersMode(m.codeWS.Data.EditorLineNumbers)
	st.Whitespace = parseEditorWhitespaceMode(m.codeWS.Data.EditorWhitespace)
	st.WrapGuides = m.effectiveWrapGuidesForTab(tab)
	st.NoIndentGuides = m.codeWS.Data.EditorHideIndentGuides
	st.MultiCursorModifier = m.effectiveMultiCursorModifier()
	st.ReadOnly = tab.ReadOnly || tab.TruncatedPreview
	m.syncTabVimAppearance(tab, st)
}

func (m *Module) syncAllEditorViewOptions() {
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		for _, st := range m.allStatesForTab(tab) {
			m.applyEditorViewOptionsToState(tab, st)
			st.Refresh()
		}
	}
}

func (m *Module) SetEditorLineNumbers(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "relative":
		m.codeWS.Data.EditorLineNumbers = "relative"
	case "off":
		m.codeWS.Data.EditorLineNumbers = "off"
	default:
		m.codeWS.Data.EditorLineNumbers = "on"
	}
	val := m.codeWS.Data.EditorLineNumbers
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.LineNumbers = val })
	m.syncAllEditorViewOptions()
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) SetEditorWhitespace(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "all":
		m.codeWS.Data.EditorWhitespace = "all"
	case "trailing":
		m.codeWS.Data.EditorWhitespace = "trailing"
	case "none":
		m.codeWS.Data.EditorWhitespace = "none"
	case "boundary":
		m.codeWS.Data.EditorWhitespace = "boundary"
	default:
		m.codeWS.Data.EditorWhitespace = "selection"
	}
	val := m.codeWS.Data.EditorWhitespace
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.Whitespace = val })
	m.syncAllEditorViewOptions()
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) SetEditorRulers(cols []int) {
	m.codeWS.Data.EditorRulers = slices.Clone(cols)
	m.codeWS.Data.Normalize()
	norm := slices.Clone(m.codeWS.Data.EditorRulers)
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.Rulers = norm })
	m.syncAllEditorViewOptions()
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) ToggleEditorIndentGuides() {
	m.codeWS.Data.EditorHideIndentGuides = !m.codeWS.Data.EditorHideIndentGuides
	hide := m.codeWS.Data.EditorHideIndentGuides
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.HideIndentGuides = hide })
	m.syncAllEditorViewOptions()
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) ToggleActiveTabReadOnly() {
	tab := m.focusedCodeTab()
	if tab == nil || tab.TruncatedPreview {
		return
	}
	tab.ReadOnly = !tab.ReadOnly
	if tab.State != nil {
		tab.State.ReadOnly = tab.ReadOnly
		tab.State.Refresh()
	}
	if tab.SecondaryState != nil {
		tab.SecondaryState.ReadOnly = tab.ReadOnly
		tab.SecondaryState.Refresh()
	}
	m.syncTearOutWindowForTab(tab)
	m.editorRev.Bump()
}

// =============================================================================
// 2. Native Editor Commands (Transforms, Sorting, Folding, Multi-Cursor)
// =============================================================================

func (m *Module) RunActiveEditorCommand(cmd editor.Command) bool {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil {
		return false
	}
	st := tab.State
	handle := tab.EditorHandle
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
		handle = tab.SecondaryEditorHandle
	}
	if st == nil {
		return false
	}
	if handle.Valid() {
		handle.Focus()
	}
	ok := st.Run(cmd)
	m.editorRev.Bump()
	return ok
}

func (m *Module) buildEditorContextMenu(menu *ui.Menu, tab *codeEditorTab, st *editor.State, isSecondary bool) {
	if menu == nil || tab == nil || st == nil {
		return
	}
	menu.Separator()
	menu.Item(i18n.T("t_codews_ctx_goto_def")).Trailing("F12").Icon(uikit.MenuIconForSVG(uikit.IconCode)).OnClick(uikit.Action(func() {
		sel := ui.Untrack(func() editor.Selection { return st.Selection() })
		m.GoToDefinitionAtOffset(tab, st, sel.Head)
	}))
	menu.Item(i18n.T("t_codews_ctx_goto_typedef")).Icon(uikit.MenuIconForSVG(uikit.IconCode)).OnClick(uikit.Action(func() {
		m.GoToLSPLocationForTab(tab, st, "typeDefinition")
	}))
	menu.Item(i18n.T("t_codews_ctx_goto_impl")).Icon(uikit.MenuIconForSVG(uikit.IconCode)).OnClick(uikit.Action(func() {
		m.GoToLSPLocationForTab(tab, st, "implementation")
	}))
	menu.Item(i18n.T("t_codews_ctx_find_refs")).Trailing("Shift+F12").Icon(uikit.MenuIconForSVG(uikit.IconSearch)).OnClick(uikit.Action(func() {
		m.FindAllReferencesForTab(tab, st)
	}))
	if !tab.ReadOnly && !tab.TruncatedPreview {
		menu.Item(i18n.T("t_codews_lsp_rename_title")).Trailing("F2").Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
			m.OpenLSPRenameModalForTab(tab, st)
		}))
		menu.Item(i18n.T("t_codews_lsp_actions_title")).Trailing("Ctrl+.").Icon(uikit.MenuIconForSVG(uikit.IconSparkle)).OnClick(uikit.Action(func() {
			m.OpenLSPCodeActionsModalForTab(tab, st)
		}))
	}
	menu.Item(i18n.T("t_codews_ctx_search_workspace")).Trailing("Ctrl+Shift+F").Icon(uikit.MenuIconForSVG(uikit.IconSearch)).OnClick(uikit.Action(func() {
		m.OpenWorkspaceSearchModal()
	}))
	menu.Item(i18n.T("t_codews_cmd_toggle_bookmark")).Trailing("Ctrl+Alt+K").Icon(uikit.MenuIconForSVG(uikit.IconPin)).OnClick(uikit.Action(func() {
		pos := ui.Untrack(func() editor.Pos { return st.CursorPos() })
		m.ToggleBookmarkAtLine(tab.Path, pos.Line+1)
	}))

	menu.Separator()
	if !tab.ReadOnly && !tab.TruncatedPreview {
		menu.Item(i18n.T("t_codews_cmd_format_doc")).Trailing("Shift+Alt+F").Icon(uikit.MenuIconForSVG(uikit.IconSparkle)).OnClick(uikit.Action(func() {
			m.FormatCodeTab(tab)
		}))
		menu.Submenu(i18n.T("t_codews_ctx_transform_menu"), func(sub *ui.Menu) {
			run := func(cmd editor.Command) {
				st.Run(cmd)
				m.editorRev.Bump()
			}
			sub.Item(i18n.T("t_codews_cmd_uppercase")).OnClick(uikit.Action(func() { run(editor.Uppercase) }))
			sub.Item(i18n.T("t_codews_cmd_lowercase")).OnClick(uikit.Action(func() { run(editor.Lowercase) }))
			sub.Item(i18n.T("t_codews_cmd_titlecase")).OnClick(uikit.Action(func() { run(editor.TitleCase) }))
			sub.Item("camelCase").OnClick(uikit.Action(func() { run(editor.CamelCase) }))
			sub.Item("PascalCase").OnClick(uikit.Action(func() { run(editor.PascalCase) }))
			sub.Item("snake_case").OnClick(uikit.Action(func() { run(editor.SnakeCase) }))
			sub.Item("kebab-case").OnClick(uikit.Action(func() { run(editor.KebabCase) }))
			sub.Separator()
			sub.Item(i18n.T("t_codews_cmd_sort_lines")).OnClick(uikit.Action(func() { run(editor.SortLines) }))
			sub.Item(i18n.T("t_codews_cmd_sort_lines_ci")).OnClick(uikit.Action(func() { run(editor.SortLinesCaseInsensitive) }))
			sub.Item(i18n.T("t_codews_cmd_reverse_lines")).OnClick(uikit.Action(func() { run(editor.ReverseLines) }))
			sub.Item(i18n.T("t_codews_cmd_unique_lines")).OnClick(uikit.Action(func() { run(editor.UniqueLines) }))
			sub.Item(i18n.T("t_codews_cmd_join_lines")).OnClick(uikit.Action(func() { run(editor.JoinLines) }))
			sub.Item(i18n.T("t_codews_cmd_trim_trailing")).OnClick(uikit.Action(func() { run(editor.TrimTrailingWhitespace) }))
		}).Icon(uikit.MenuIconForSVG(uikit.IconEdit))
	}

	menu.Submenu(i18n.T("t_codews_ctx_fold_menu"), func(sub *ui.Menu) {
		run := func(cmd editor.Command) {
			st.Run(cmd)
			m.editorRev.Bump()
		}
		sub.Item(i18n.T("t_codews_cmd_toggle_fold")).OnClick(uikit.Action(func() { run(editor.ToggleFold) }))
		sub.Item(i18n.T("t_codews_cmd_fold_all")).OnClick(uikit.Action(func() { run(editor.FoldAll) }))
		sub.Item(i18n.T("t_codews_cmd_unfold_all")).OnClick(uikit.Action(func() { run(editor.UnfoldAll) }))
		sub.Separator()
		sub.Item(i18n.Tf("t_codews_cmd_fold_level", i18n.Args{"level": 1})).OnClick(uikit.Action(func() { run(editor.FoldLevel1) }))
		sub.Item(i18n.Tf("t_codews_cmd_fold_level", i18n.Args{"level": 2})).OnClick(uikit.Action(func() { run(editor.FoldLevel2) }))
		sub.Item(i18n.Tf("t_codews_cmd_fold_level", i18n.Args{"level": 3})).OnClick(uikit.Action(func() { run(editor.FoldLevel3) }))
	}).Icon(uikit.MenuIconForSVG(uikit.IconLayers))

	menu.Submenu(i18n.T("t_codews_ctx_select_menu"), func(sub *ui.Menu) {
		run := func(cmd editor.Command) {
			st.Run(cmd)
			m.editorRev.Bump()
		}
		sub.Item(i18n.T("t_codews_cmd_add_cursor_above")).OnClick(uikit.Action(func() { run(editor.AddCursorAbove) }))
		sub.Item(i18n.T("t_codews_cmd_add_cursor_below")).OnClick(uikit.Action(func() { run(editor.AddCursorBelow) }))
		sub.Item(i18n.T("t_codews_cmd_select_next_match")).OnClick(uikit.Action(func() { run(editor.SelectNext) }))
		sub.Item(i18n.T("t_codews_cmd_select_all_matches")).OnClick(uikit.Action(func() { run(editor.SelectAllMatches) }))
		sub.Item(i18n.T("t_codews_cmd_split_sel_lines")).OnClick(uikit.Action(func() { run(editor.SplitSelectionIntoLines) }))
		sub.Separator()
		sub.Item(i18n.T("t_codews_cmd_expand_selection")).OnClick(uikit.Action(func() { run(editor.SelectLarger) }))
		sub.Item(i18n.T("t_codews_cmd_shrink_selection")).OnClick(uikit.Action(func() { run(editor.SelectSmaller) }))
		sub.Item(i18n.T("t_codews_cmd_jump_bracket")).OnClick(uikit.Action(func() { run(editor.MoveToBracket) }))
		if !tab.ReadOnly && !tab.TruncatedPreview {
			sub.Item(i18n.T("t_codews_cmd_block_comment")).OnClick(uikit.Action(func() { run(editor.ToggleBlockComment) }))
		}
	}).Icon(uikit.MenuIconForSVG(uikit.IconList))

	if !tab.Untitled {
		menu.Separator()
		menu.Item(i18n.T("t_codews_tearout_open")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.Action(func() {
			_ = m.TearOutEditorTab(tab.Path, false, false)
		}))
		menu.Item(i18n.T("t_codews_lh_title")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).OnClick(uikit.Action(func() {
			m.OpenLocalHistoryModal(tab.Path)
		}))
		menu.Item(i18n.T("t_codews_compare_clipboard")).Icon(uikit.MenuIconForSVG(uikit.IconDiff)).OnClick(uikit.Action(func() {
			m.CompareFileWithClipboard(tab.Path)
		}))
		menu.Item(i18n.T("t_git_blame_open")).Icon(uikit.MenuIconForSVG(uikit.IconUser)).OnClick(uikit.Action(func() {
			m.OpenFileGitHistoryModal(tab.Path, true)
		}))
		menu.Item(i18n.T("t_git_timeline_open")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).OnClick(uikit.Action(func() {
			m.OpenFileGitHistoryModal(tab.Path, false)
		}))
	}
	_ = isSecondary
}

// =============================================================================
// 3. Markdown Live Split Preview & Zen Mode
// =============================================================================

func (m *Module) ToggleActiveMarkdownSplit() {
	tab := m.activeCodeTab()
	if tab == nil || !tab.isMarkdown() {
		return
	}
	tab.MarkdownSplit = !tab.MarkdownSplit
	if tab.MarkdownSplit {
		tab.MarkdownPrev = false
	}
	m.editorRev.Bump()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.editor.markdown_split", "workspace", map[string]string{
		"enabled": fmt.Sprintf("%t", tab.MarkdownSplit),
	})
}

// ToggleZenMode toggles distraction-free code editing (collapses sidebar + switches to Code-Only layout, restoring both on exit, even across restarts).
func (m *Module) ToggleZenMode() {
	if m.codeWS.zenModeActive || m.codeWS.Data.ZenModeActive {
		prevLayout := m.codeWS.zenPrevLayout
		if prevLayout == "" {
			prevLayout = m.codeWS.Data.ZenPrevLayout
		}
		if prevLayout == "" {
			prevLayout = codews.LayoutBento
		}
		prevCollapsed := m.codeWS.zenPrevSidebarCollapsed
		if !m.codeWS.zenModeActive && m.codeWS.Data.ZenModeActive {
			prevCollapsed = m.codeWS.Data.ZenPrevSidebarCollapsed
		}
		m.codeWS.zenModeActive = false
		m.codeWS.zenPrevLayout = ""
		m.codeWS.zenPrevSidebarCollapsed = false
		m.codeWS.Data.ZenModeActive = false
		m.codeWS.Data.ZenPrevLayout = ""
		m.codeWS.Data.ZenPrevSidebarCollapsed = false
		m.setWorkspaceLayoutMode(prevLayout)
		if m.cfg().SidebarCollapsed != prevCollapsed {
			want := prevCollapsed
			m.updateConfig(func(cfg *appcfg.Config) {
				cfg.SidebarCollapsed = want
			})
			m.saveAppConfigAsync()
			uikit.BumpUI()
		}
		m.saveCodeWorkspaceAsync()
		m.toast(i18n.T("t_codews_zen_mode_title"), i18n.T("t_codews_zen_mode_off"), "info")
		m.editorRev.Bump()
		return
	}
	prevLayout := m.codeWS.Data.LayoutMode
	prevCollapsed := m.cfg().SidebarCollapsed
	m.codeWS.zenModeActive = true
	m.codeWS.zenPrevLayout = prevLayout
	m.codeWS.zenPrevSidebarCollapsed = prevCollapsed
	m.codeWS.Data.ZenModeActive = true
	m.codeWS.Data.ZenPrevLayout = prevLayout
	m.codeWS.Data.ZenPrevSidebarCollapsed = prevCollapsed
	m.setWorkspaceLayoutMode(codews.LayoutCodeOnly)
	if !m.cfg().SidebarCollapsed {
		m.updateConfig(func(cfg *appcfg.Config) {
			cfg.SidebarCollapsed = true
		})
		m.saveAppConfigAsync()
		uikit.BumpUI()
	}
	m.saveCodeWorkspaceAsync()
	m.toast(i18n.T("t_codews_zen_mode_title"), i18n.T("t_codews_zen_mode_on"), "info")
	m.editorRev.Bump()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.zen_mode", "workspace", nil)
}

func rulerPresetEquals(cur, target []int) bool {
	return slices.Equal(cur, target)
}
