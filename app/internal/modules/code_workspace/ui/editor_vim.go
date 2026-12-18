package ui

import (
	"fmt"
	"os"
	"path/filepath"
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
// 1. Native Vim Mode (Normal / Insert / Visual / V-Line / Replace / :Ex / /Search)
// =============================================================================

func ensureTabVimState(tab *codeEditorTab) *codews.VimState {
	if tab == nil {
		return nil
	}
	if tab.Vim == nil {
		tab.Vim = codews.NewVimState()
	}
	return tab.Vim
}

// ToggleVimMode enables or disables built-in Vim modal editing across all editor tabs (persisted).
func (m *Module) ToggleVimMode() {
	m.codeWS.Data.VimModeEnabled = !m.codeWS.Data.VimModeEnabled
	vimOn := m.codeWS.Data.VimModeEnabled
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.VimMode = vimOn })
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		if m.codeWS.Data.VimModeEnabled {
			v := ensureTabVimState(tab)
			v.ResetToNormal()
		}
		for _, st := range m.allStatesForTab(tab) {
			m.syncTabVimAppearance(tab, st)
			st.Refresh()
		}
	}
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
	if m.codeWS.Data.VimModeEnabled {
		m.toast(i18n.T("t_codews_vim_mode"), i18n.T("t_codews_vim_enabled_toast"), "info")
	} else {
		m.toast(i18n.T("t_codews_vim_mode"), i18n.T("t_codews_vim_disabled_toast"), "info")
	}
	m.trackFeature(telemetry.CategorySwitch, "workspace.editor.vim_mode", "workspace", map[string]string{
		"enabled": fmt.Sprintf("%t", m.codeWS.Data.VimModeEnabled),
	})
}

func (m *Module) syncTabVimAppearance(tab *codeEditorTab, st *editor.State) {
	if tab == nil || st == nil {
		return
	}
	if !m.codeWS.Data.VimModeEnabled {
		st.CursorShape = uikit.ParseEditorCursorShape(m.editorCfg().NormalizedCursorShape())
		st.NoInputMethod = false
		return
	}
	v := ensureTabVimState(tab)
	switch v.Mode {
	case codews.VimInsert:
		st.CursorShape = editor.CursorBar
		st.NoInputMethod = false
	case codews.VimReplace:
		st.CursorShape = editor.CursorUnderline
		st.NoInputMethod = true
	default:
		st.CursorShape = editor.CursorBlock
		st.NoInputMethod = true
	}
}

func (m *Module) vimStatusLabel(tab *codeEditorTab) string {
	if !m.codeWS.Data.VimModeEnabled || tab == nil {
		return ""
	}
	return ensureTabVimState(tab).StatusSummary()
}

// handleCodeEditorCustomInput routes editor input events cleanly through:
// mouse Back/Forward, Markdown image paste, Vim modal engine, and Emmet Tab expansion.
func (m *Module) handleCodeEditorCustomInput(tab *codeEditorTab, st *editor.State, ev editor.InputEvent) bool {
	if tab == nil || st == nil {
		return false
	}
	if ev.Kind == editor.InputPointerDown {
		switch ev.Button {
		case 3:
			uikit.Action(func() { m.NavigateHistoryBack() })()
			return true
		case 4:
			uikit.Action(func() { m.NavigateHistoryForward() })()
			return true
		}
		return false
	}
	if isEditorPasteInputEvent(ev) {
		handled := false
		curCtx := ui.Current()
		uikit.Action(func() {
			handled = m.tryPasteClipboardImageIntoMarkdownTab(tab, st, curCtx)
		})()
		return handled
	}

	// 1. Native Vim modal key routing
	if m.codeWS.Data.VimModeEnabled {
		if m.handleVimEditorInput(tab, st, ev) {
			return true
		}
	}

	if ev.Kind == editor.InputKeyDown && ev.Mods == 0 && (ev.Key == ui.KeyTab || ev.Key == ui.KeyEnter) && !ui.Untrack(st.Composing) {
		if ps := tab.completions[st]; ps != nil && ps.menu != nil {
			return ps.choose(tab, st, ps.menu.Selected().Peek())
		}
	}

	// 2. Emmet Tab expansion (only in regular editing / Vim Insert mode, with no selection and no modifiers)
	if ev.Kind == editor.InputKeyDown && ev.Key == ui.KeyTab && ev.Mods == 0 && !m.codeWS.Data.DisableEmmet && !tab.ReadOnly && !tab.TruncatedPreview {
		if m.tryExpandEmmetAtCaret(tab, st) {
			return true
		}
	}

	return false
}

func (m *Module) handleVimEditorInput(tab *codeEditorTab, st *editor.State, ev editor.InputEvent) bool {
	if tab == nil || st == nil || tab.EditBuf == nil {
		return false
	}
	v := ensureTabVimState(tab)

	var keyName string
	var charText string

	switch ev.Kind {
	case editor.InputKeyDown:
		// Let system/workspace Cmd/Ctrl/Alt shortcuts pass through unless explicitly Vim Ctrl+R/D/U/C.
		if ev.Mods&ui.Alt != 0 || (ev.Mods&ui.Cmd != 0 && ev.Mods&ui.Ctrl == 0) {
			return false
		}
		if ev.Mods&ui.Ctrl != 0 {
			switch ev.Key {
			case ui.KeyR:
				keyName = "ctrl+r"
			case ui.KeyD:
				keyName = "ctrl+d"
			case ui.KeyU:
				keyName = "ctrl+u"
			case ui.KeyC:
				keyName = "ctrl+c"
			default:
				return false
			}
		} else {
			switch ev.Key {
			case ui.KeyEscape:
				keyName = "esc"
			case ui.KeyEnter:
				keyName = "enter"
			case ui.KeyBackspace:
				keyName = "backspace"
			case ui.KeyLeft:
				keyName = "left"
			case ui.KeyRight:
				keyName = "right"
			case ui.KeyUp:
				keyName = "up"
			case ui.KeyDown:
				keyName = "down"
			default:
				// In non-Insert Vim modes, swallow plain non-shortcut keydowns that don't emit InputText
				// (except Tab/F-keys which workspace/editor shortcuts may handle).
				if v.Mode == codews.VimInsert {
					return false
				}
				return false
			}
		}
	case editor.InputText:
		if v.Mode == codews.VimInsert {
			return false
		}
		charText = ev.Text
	default:
		return false
	}

	sel := ui.Untrack(func() editor.Selection { return st.Selection() })
	text := tab.EditBuf.String()
	prevSummary := v.StatusSummary()
	prevMode := v.Mode

	res := v.HandleKey(text, sel.Anchor, sel.Head, keyName, charText, tab.ReadOnly || tab.TruncatedPreview)
	if !res.Consumed {
		return false
	}

	uikit.Action(func() {
		if len(res.Edits) > 0 && !tab.ReadOnly && !tab.TruncatedPreview {
			edits := make([]editor.Edit, len(res.Edits))
			for i, e := range res.Edits {
				edits[i] = editor.Edit{Start: e.Start, End: e.End, Text: e.Text}
			}
			tab.EditBuf.Edit(edits...)
			tab.invalidateCachedText()
		}
		if res.SetCursor {
			st.Select(res.CursorAnchor, res.CursorHead)
		}
		if res.EditorCmd != "" {
			switch res.EditorCmd {
			case "undo":
				st.Run(editor.Undo)
			case "redo":
				st.Run(editor.Redo)
			case "indent":
				st.Run(editor.Indent)
			case "outdent":
				st.Run(editor.Outdent)
			case "moveToBracket":
				st.Run(editor.MoveToBracket)
			case "joinLines":
				st.Run(editor.JoinLines)
			case "pageDown":
				st.Run(editor.MovePageDown)
			case "pageUp":
				st.Run(editor.MovePageUp)
			}
		}
		if res.ExCommand != nil {
			m.executeVimExCommand(tab, st, *res.ExCommand)
		}
		if res.StatusMsg != "" {
			m.toast("Vim", res.StatusMsg, "info")
		}
		if v.Mode != prevMode {
			m.syncTabVimAppearance(tab, st)
			st.Refresh()
		}
		if v.StatusSummary() != prevSummary || v.Mode != prevMode {
			m.editorRev.Bump()
		}
	})()
	return true
}

func (m *Module) executeVimExCommand(tab *codeEditorTab, st *editor.State, cmd codews.VimExCommand) {
	switch cmd.Kind {
	case "save":
		m.saveCodeTab(tab, false)
	case "save_all":
		m.saveAllDirtyCodeTabs()
	case "quit":
		m.closeCodeTab(tab.Path)
	case "quit_force":
		m.forceCloseCodeTab(tab.Path)
	case "save_quit":
		if !tab.modified() {
			m.closeCodeTab(tab.Path)
			return
		}
		tab.closeAfterSave = true
		m.saveCodeTab(tab, false)
	case "goto_line":
		if cmd.Line > 0 {
			jumpCodeTabPaneToLineCol(tab, st != nil && st == tab.SecondaryState, cmd.Line, 1)
		}
	case "split_v":
		m.EnsureSplitEditor("horizontal")
	case "split_h":
		m.EnsureSplitEditor("vertical")
	case "noh":
		if m.cwsPower != nil && m.cwsPower.FindBar.Open {
			m.closeCodeEditorFindBar()
		}
	case "unknown":
		m.toast("Vim", i18n.Tf("t_codews_vim_unknown_cmd", i18n.Args{"cmd": cmd.Raw}), "warning")
	}
}

func (m *Module) forceCloseCodeTab(tabPath string) {
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, tabPath) && t.EditBuf != nil {
			if t.OrigBuf != nil {
				t.OrigBuf.Set(t.EditBuf.String())
			}
			t.EditBuf.MarkSaved()
			t.invalidateCachedText()
			break
		}
	}
	m.closeCodeTab(tabPath)
}

// =============================================================================
// 2. Emmet Tab Expansion & VS Code .code-snippets Integration
// =============================================================================

func (m *Module) tryExpandEmmetAtCaret(tab *codeEditorTab, st *editor.State) bool {
	if tab == nil || st == nil || tab.EditBuf == nil || tab.ReadOnly || tab.TruncatedPreview {
		return false
	}
	if _, ok := codews.SupportsEmmetForFile(tab.Name); !ok {
		return false
	}
	if ui.Untrack(func() bool { return st.Composing() || st.PopupShown() }) {
		return false
	}
	sels := ui.Untrack(func() []editor.Selection { return st.Selections() })
	if len(sels) != 1 || sels[0].Anchor != sels[0].Head {
		return false
	}
	caret := sels[0].Head
	text := tab.EditBuf.String()
	expr, start, end := codews.ExtractEmmetTokenAtOffset(tab.Name, text, caret)
	if expr == "" || start >= end {
		return false
	}
	exp, ok := codews.ExpandEmmet(tab.Name, expr)
	if !ok {
		return false
	}
	sn, err := editor.ParseSnippet(exp.Snippet)
	if err != nil {
		return false
	}
	uikit.Action(func() {
		st.Select(start, end)
		st.InsertSnippet(sn)
		tab.invalidateCachedText()
		m.editorRev.Bump()
	})()
	return true
}

func (m *Module) snippetSearchDirs(tab *codeEditorTab) []string {
	var dirs []string
	if dd := m.dataDir(); dd != "" {
		dirs = append(dirs, filepath.Join(dd, "snippets"))
	}
	if tab != nil && !tab.Untitled && !codews.IsRemoteSSHURI(tab.Path) {
		if root := m.workspaceFolderRootForPath(tab.Path); root != "" && !codews.IsRemoteSSHURI(root) {
			dirs = append(dirs, filepath.Join(root, ".vscode"))
		}
	}
	return dirs
}

func safeParseEditorSnippet(body string) *editor.Snippet {
	sn, err := editor.ParseSnippet(body)
	if err != nil {
		return nil
	}
	return sn
}

func (m *Module) buildSnippetAndEmmetCompletions(tab *codeEditorTab, text string, req editor.CompletionRequest) []editor.Completion {
	start := req.Offset - len(req.Prefix)
	if start < 0 {
		start = 0
	}
	items, _ := m.buildSnippetAndEmmetCompletionsWithMeta(tab, text, req, start)
	return items
}

func (m *Module) buildSnippetAndEmmetCompletionsWithMeta(tab *codeEditorTab, text string, req editor.CompletionRequest, wordStart int) ([]editor.Completion, []pendingCompletionEntry) {
	if tab == nil {
		return nil, nil
	}
	var out []editor.Completion
	var pending []pendingCompletionEntry

	// 1. Emmet live preview item (records full expression [emmetStart, emmetEnd) so accepting via menu leaves zero prefix residue)
	if !m.codeWS.Data.DisableEmmet {
		if expr, emmetStart, emmetEnd := codews.ExtractEmmetTokenAtOffset(tab.Name, text, req.Offset); expr != "" {
			if exp, ok := codews.ExpandEmmet(tab.Name, expr); ok {
				comp := editor.Completion{
					Label:         exp.Abbr,
					Detail:        "Emmet",
					Kind:          editor.CompletionSnippet,
					Documentation: exp.Preview,
				}
				if emmetStart < wordStart && wordStart < req.Offset {
					comp.FilterText = text[wordStart:req.Offset]
				}
				if sn := safeParseEditorSnippet(exp.Snippet); sn != nil {
					comp.Snippet = sn
				} else {
					comp.Insert = exp.Preview
				}
				if emmetStart != wordStart || emmetEnd != req.Offset {
					pending = append(pending, pendingCompletionEntry{
						Item:         comp,
						InsertText:   exp.Preview,
						Snippet:      comp.Snippet,
						ReplaceStart: emmetStart,
						ReplaceEnd:   emmetEnd,
					})
				}
				out = append(out, comp)
			}
		}
	}

	// 2. Built-in + User/Project VS Code .code-snippets (zero sync os.ReadDir on UI thread in desktop mode)
	if !m.codeWS.Data.DisableSnippets {
		dirs := m.snippetSearchDirs(tab)
		snips := codews.CollectMatchingSnippetsCached(tab.Name, req.Prefix, dirs, 16, !m.shouldRunWorkspaceIOAsync())
		for _, s := range snips {
			detail := s.Name
			if s.Description != "" {
				detail = s.Description
			}
			comp := editor.Completion{
				Label:         s.Prefix,
				Detail:        detail,
				Kind:          editor.CompletionSnippet,
				Documentation: s.Body,
			}
			if sn := safeParseEditorSnippet(s.Body); sn != nil {
				comp.Snippet = sn
			} else {
				comp.Insert = s.Body
			}
			out = append(out, comp)
		}
	}
	return out, pending
}

// OpenUserSnippetsFile creates/opens `<DataDir>/snippets/custom.code-snippets` in the editor for instant editing.
func (m *Module) OpenUserSnippetsFile() {
	dd := m.dataDir()
	if dd == "" {
		return
	}
	dir := filepath.Join(dd, "snippets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.toast(i18n.T("t_codews_snippets_title"), err.Error(), "error")
		return
	}
	target := filepath.Join(dir, "custom.code-snippets")
	if _, err := os.Stat(target); os.IsNotExist(err) {
		sample := "{\n\t// VS Code compatible .code-snippets file\n\t\"Print Debug\": {\n\t\t\"prefix\": \"dbg\",\n\t\t\"scope\": \"go,typescript,javascript,python\",\n\t\t\"body\": [\n\t\t\t\"// DEBUG: ${1:message}$0\"\n\t\t],\n\t\t\"description\": \"Insert debug marker\"\n\t}\n}\n"
		_ = os.WriteFile(target, []byte(sample), 0o644)
	}
	m.openWorkspaceFile(target)
}

// =============================================================================
// 3. .editorconfig Automatic Resolution & Save Integration
// =============================================================================

func (m *Module) applyTabEditorConfig(tab *codeEditorTab) {
	if tab == nil || tab.Untitled || tab.IsBinary || tab.TooLarge || m.codeWS.Data.DisableEditorConfig || codews.IsRemoteSSHURI(tab.Path) {
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		m.applyResolvedEditorConfig(tab, codews.ResolveEditorConfig(tab.Path))
		return
	}
	filePath := tab.Path
	loadGen := tab.LoadGen
	go func() {
		props := codews.ResolveEditorConfig(filePath)
		m.updateUI(func() {
			if m.quitting || tab.LoadGen != loadGen || tab.Path != filePath || m.codeWS.Data.DisableEditorConfig {
				return
			}
			m.applyResolvedEditorConfig(tab, props)
		})
	}()
}

func editorIndentForFile(prefs appcfg.EditorConfig, props codews.EditorConfigProps) (editor.IndentStyle, int) {
	indent := uikit.ParseEditorIndentStyle(prefs.IndentStyle)
	switch props.IndentStyle {
	case "tab":
		indent = editor.IndentTabs
	case "space":
		indent = editor.IndentSpaces
	}
	size := props.IndentSize
	if size == 0 {
		size = props.TabWidth
	}
	if size == 0 {
		size = prefs.TabSize
	}
	return indent, size
}

func (m *Module) applyResolvedEditorConfig(tab *codeEditorTab, props codews.EditorConfigProps) {
	if m.codeWS.Data.DisableEditorConfig {
		props = codews.EditorConfigProps{}
	}
	tab.EditorConfig = props
	indent, size := editorIndentForFile(m.editorCfg(), props)
	for _, st := range m.allStatesForTab(tab) {
		if !tab.UserOverrodeIndent {
			st.Indent, st.TabSize = indent, size
		}
		st.WrapGuides = m.effectiveWrapGuidesForTab(tab)
		st.Refresh()
	}
	if tab.DiskContent == "" {
		tab.LineEnding, tab.Encoding = m.effectiveSaveFormatOverrides(tab, tab.LineEnding, tab.Encoding)
	}
	m.editorRev.Bump()
}

// effectiveSaveFormatOverrides returns the EOL and encoding to apply on save, honoring .editorconfig
// for BOTH new and existing files unless the user explicitly overrode EOL/encoding on this tab.
func (m *Module) effectiveSaveFormatOverrides(tab *codeEditorTab, curEOL, curEnc string) (targetEOL, targetEnc string) {
	targetEOL = curEOL
	targetEnc = curEnc
	if tab != nil && !m.codeWS.Data.DisableEditorConfig && tab.EditorConfig.Matched {
		if tab.EditorConfig.EndOfLine != "" && !tab.UserOverrodeEOL {
			targetEOL = tab.EditorConfig.EndOfLine
		}
		if tab.EditorConfig.Charset != "" && !tab.UserOverrodeEncoding {
			targetEnc = codews.NormalizeEncoding(tab.EditorConfig.Charset)
		}
	}
	return targetEOL, targetEnc
}

// effectiveSaveCleanupFlags merges per-file .editorconfig cleanup rules over global save defaults.
func (m *Module) effectiveSaveCleanupFlags(tab *codeEditorTab) (trimTrailing, insertFinalNewline bool) {
	trimTrailing = m.codeWS.Data.TrimTrailingOnSave
	insertFinalNewline = m.codeWS.Data.InsertNewlineOnSave
	if tab != nil && !m.codeWS.Data.DisableEditorConfig {
		return saveCleanupFlags(tab.EditorConfig, trimTrailing, insertFinalNewline)
	}
	return trimTrailing, insertFinalNewline
}

func saveCleanupFlags(props codews.EditorConfigProps, trim, newline bool) (bool, bool) {
	if props.HasTrimTrailing {
		trim = props.TrimTrailingWhitespace
	}
	if props.HasInsertFinalNewline {
		newline = props.InsertFinalNewline
	}
	return trim, newline
}

// =============================================================================
// 4. Multi-Cursor Modifier & Editing Feature Toggles
// =============================================================================

func (m *Module) effectiveMultiCursorModifier() ui.Modifiers {
	if strings.EqualFold(strings.TrimSpace(m.codeWS.Data.MultiCursorModifier), "cmd") {
		return ui.Cmd
	}
	return ui.Alt
}

func (m *Module) SetMultiCursorModifier(mod string) {
	if strings.EqualFold(strings.TrimSpace(mod), "cmd") {
		m.codeWS.Data.MultiCursorModifier = "cmd"
	} else {
		m.codeWS.Data.MultiCursorModifier = "alt"
	}
	val := m.codeWS.Data.MultiCursorModifier
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.MultiCursorModifier = val })
	m.syncAllEditorViewOptions()
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) effectiveWrapGuidesForTab(tab *codeEditorTab) []int {
	if tab != nil && !m.codeWS.Data.DisableEditorConfig && tab.EditorConfig.Matched && tab.EditorConfig.MaxLineLength > 0 {
		return []int{tab.EditorConfig.MaxLineLength}
	}
	if len(m.codeWS.Data.EditorRulers) > 0 {
		return slices.Clone(m.codeWS.Data.EditorRulers)
	}
	return nil
}

func (m *Module) ToggleEditorConfigEnabled() {
	m.codeWS.Data.DisableEditorConfig = !m.codeWS.Data.DisableEditorConfig
	dis := m.codeWS.Data.DisableEditorConfig
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.DisableEditorConfig = dis })
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		if m.codeWS.Data.DisableEditorConfig {
			tab.EditorConfig = codews.EditorConfigProps{}
			ec := m.editorCfg()
			restoreState := func(st *editor.State) {
				if st == nil {
					return
				}
				// Respect explicit per-tab manual indent overrides when disabling .editorconfig.
				if !tab.UserOverrodeIndent {
					st.Indent = uikit.ParseEditorIndentStyle(ec.NormalizedIndentStyle())
					st.TabSize = ec.EffectiveTabSize()
					tab.DefaultIndent = st.Indent
					tab.DefaultTabSize = st.TabSize
					tab.HasDefaultIndent = true
				}
				m.applyEditorViewOptionsToState(tab, st)
				st.Refresh()
			}
			for _, st := range m.allStatesForTab(tab) {
				restoreState(st)
			}
		} else {
			m.applyTabEditorConfig(tab)
		}
	}
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) ToggleEmmetEnabled() {
	m.codeWS.Data.DisableEmmet = !m.codeWS.Data.DisableEmmet
	dis := m.codeWS.Data.DisableEmmet
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.DisableEmmet = dis })
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) ToggleSnippetsEnabled() {
	m.codeWS.Data.DisableSnippets = !m.codeWS.Data.DisableSnippets
	dis := m.codeWS.Data.DisableSnippets
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.DisableSnippets = dis })
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}
