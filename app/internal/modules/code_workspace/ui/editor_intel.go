package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	lsp "agent_deck/internal/drivers/lsp"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const diagAnalyzeDebounce = 250 * time.Millisecond

type problemsModalState struct {
	Open        bool
	Tab         string // "current" | "all" | "bookmarks"
	Severity    string // "all" | "error" | "warning" | "info"
	SelectedIdx int
}

type definitionPickerModalState struct {
	Open        bool
	Word        string
	Items       []codews.DefinitionCandidate
	SelectedIdx int
}

type problemEntry struct {
	Path    string
	Name    string
	RelPath string
	Item    codews.DiagnosticItem
}

type bookmarkEntry struct {
	Path    string
	Name    string
	RelPath string
	Line    int
	Preview string
}

func (m *Module) workspaceFilesForIndex(ctx context.Context, folders []codews.WorkspaceFolder) []codews.FileSearchHit {
	if m.cwsPower != nil && len(m.cwsPower.FileIndexCache.Items) > 0 && time.Since(m.cwsPower.FileIndexCache.BuiltAt) < quickOpenIndexCacheTTL {
		return append([]codews.FileSearchHit(nil), m.cwsPower.FileIndexCache.Items...)
	}
	if len(folders) == 0 {
		return nil
	}
	return codews.CollectWorkspaceFiles(ctx, folders, 1500)
}

// onCodeTabLoaded hooks IntelliSense/bookmarks/view-options and schedules initial diagnostics after a tab loads.
func (m *Module) onCodeTabLoaded(tab *codeEditorTab) {
	if tab == nil {
		return
	}
	if tab.EditBuf != nil {
		tab.lastWatchedEditVer = tab.EditBuf.Version()
	}
	if tab.State != nil {
		m.configureCodeEditorState(tab, tab.State, false)
	}
	if tab.SecondaryState != nil {
		m.configureCodeEditorState(tab, tab.SecondaryState, true)
	}
	m.applyTabEditorConfig(tab)
	if m.shouldRunWorkspaceIOAsync() && !m.codeWS.Data.DisableSnippets {
		if dirs := m.snippetSearchDirs(tab); len(dirs) > 0 {
			go codews.WarmSnippetDirsCache(dirs)
		}
	}
	m.refreshTabMergeConflicts(tab)
	m.scheduleTabDiagnostics(tab)
	m.syncTabLSPOpen(tab)
	m.syncTearOutWindowForTab(tab)
}

// configureCodeEditorState binds MyGo 1.0 native GPU editor capabilities:
// completions, go-to-definition, hover info, gutter bookmark toggle, view preferences, and rich context menu.
func (m *Module) configureCodeEditorState(tab *codeEditorTab, st *editor.State, isSecondary bool) {
	if tab == nil || st == nil {
		return
	}
	m.applyEditorViewOptionsToState(tab, st)
	m.syncTabBookmarkMarks(tab, st)

	st.OnGutterClick = func(line int) {
		uikit.Action(func() {
			m.ToggleBookmarkAtLine(tab.Path, line+1)
		})()
	}

	st.RenderCompletions = func(panel ui.Element, menu *editor.CompletionMenu) { tab.renderCompletions(st, panel, menu) }
	st.OnCompletion = func(req editor.CompletionRequest) {
		m.requestEditorCompletions(tab, st, req)
	}

	st.OnDefinition = func(offset int) {
		uikit.Action(func() {
			m.GoToDefinitionAtOffset(tab, st, offset)
		})()
	}

	st.OnHover = func(req editor.HoverRequest) {
		m.requestHoverAtOffset(tab, st, req)
	}

	st.ContextMenu = func(menu *ui.Menu) {
		m.buildEditorContextMenu(menu, tab, st, isSecondary)
	}

	if len(tab.Diagnostics) > 0 && tab.EditBuf != nil {
		st.SetDiagnostics(tab.DiagVer, convertEditorDiagnostics(tab.Diagnostics))
	}
}

func mapCompletionKind(kind string) editor.CompletionKind {
	switch kind {
	case "keyword":
		return editor.CompletionKeyword
	case "func":
		return editor.CompletionFunction
	case "method":
		return editor.CompletionMethod
	case "type":
		return editor.CompletionType
	case "const":
		return editor.CompletionConstant
	case "var":
		return editor.CompletionVariable
	default:
		return editor.CompletionText
	}
}

func convertEditorDiagnostics(items []codews.DiagnosticItem) []editor.Diagnostic {
	if len(items) == 0 {
		return nil
	}
	out := make([]editor.Diagnostic, 0, len(items))
	for _, it := range items {
		sev := editor.SeverityError
		switch it.Severity {
		case codews.DiagnosticWarning:
			sev = editor.SeverityWarning
		case codews.DiagnosticInfo:
			sev = editor.SeverityInfo
		case codews.DiagnosticHint:
			sev = editor.SeverityHint
		}
		out = append(out, editor.Diagnostic{
			Start:    it.Start,
			End:      it.End,
			Severity: sev,
			Message:  it.Message,
			Source:   it.Source,
		})
	}
	return out
}

func countDiagnosticSeverities(items []codews.DiagnosticItem) (errs, warns int) {
	for _, it := range items {
		switch it.Severity {
		case codews.DiagnosticError:
			errs++
		case codews.DiagnosticWarning:
			warns++
		}
	}
	return errs, warns
}

// =============================================================================
// 1. Live Diagnostics Engine (Zero-Subprocess Pure Go)
// =============================================================================

func (m *Module) cancelAllDiagTimers() {
	for k, t := range m.codeWS.diagTimers {
		if t != nil {
			t.Stop()
		}
		delete(m.codeWS.diagTimers, k)
	}
}

func (m *Module) scheduleTabDiagnostics(tab *codeEditorTab) {
	if tab == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.TruncatedPreview || tab.isRasterImageFile() {
		return
	}
	tab.DiagGen++
	gen := tab.DiagGen
	key := canonicalTabPathKey(tab.Path)
	if m.codeWS.diagTimers == nil {
		m.codeWS.diagTimers = map[string]*time.Timer{}
	}
	if prev := m.codeWS.diagTimers[key]; prev != nil {
		prev.Stop()
		delete(m.codeWS.diagTimers, key)
	}
	if !m.shouldRunWorkspaceIOAsync() {
		m.runTabDiagnosticsNow(tab)
		return
	}
	tabPath := tab.Path
	m.codeWS.diagTimers[key] = time.AfterFunc(diagAnalyzeDebounce, func() {
		m.updateUI(func() {
			if m.quitting {
				return
			}
			delete(m.codeWS.diagTimers, key)
			for _, cur := range m.codeWS.Tabs {
				if cur != nil && equalPath(cur.Path, tabPath) && cur.DiagGen == gen {
					m.runTabDiagnosticsAsync(cur, gen)
					break
				}
			}
		})
	})
}

func (m *Module) effectiveDiagnosticFilename(tab *codeEditorTab) string {
	if tab == nil {
		return ""
	}
	if custom := strings.ToLower(strings.TrimSpace(tab.CustomLangName)); custom != "" {
		switch custom {
		case "go":
			return "untitled.go"
		case "json":
			return "untitled.json"
		case "toml":
			return "untitled.toml"
		case "yaml":
			return "untitled.yaml"
		case "xml", "html", "svg":
			return "untitled.xml"
		case "typescript":
			return "untitled.ts"
		case "javascript":
			return "untitled.js"
		case "python":
			return "untitled.py"
		case "rust":
			return "untitled.rs"
		}
	}
	return tab.Name
}

func (m *Module) applyTabDiagnostics(tab *codeEditorTab, ver uint64, items []codews.DiagnosticItem) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	prevErr, prevWarn, prevCnt := tab.DiagErrCount, tab.DiagWarnCount, len(tab.Diagnostics)
	tab.Diagnostics = items
	tab.DiagVer = ver
	tab.DiagErrCount, tab.DiagWarnCount = countDiagnosticSeverities(items)
	edDiags := convertEditorDiagnostics(items)
	if tab.State != nil {
		tab.State.SetDiagnostics(ver, edDiags)
	}
	if tab.SecondaryState != nil {
		tab.SecondaryState.SetDiagnostics(ver, edDiags)
	}
	if entry := m.codeWS.EditorTearOuts[canonicalTabPathKey(tab.Path)]; entry != nil && entry.State != nil {
		entry.State.SetDiagnostics(ver, edDiags)
	}
	if prevErr != tab.DiagErrCount || prevWarn != tab.DiagWarnCount || prevCnt != len(items) {
		m.editorRev.Bump()
		if m.cwsPower != nil && m.cwsPower.ProblemsModal.Open {
			m.modalRev.Bump()
		}
	}
}

func (m *Module) runTabDiagnosticsNow(tab *codeEditorTab) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	if m.canUseLSPForTab(tab) && tab.ActiveLSPID != "" && tab.LSPDiagActive {
		return
	}
	ver := tab.EditBuf.Version()
	content := tab.EditBuf.String()
	fname := m.effectiveDiagnosticFilename(tab)
	items := codews.AnalyzeDocumentDiagnostics(fname, content)
	m.applyTabDiagnostics(tab, ver, items)
}

func (m *Module) runTabDiagnosticsAsync(tab *codeEditorTab, gen uint64) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	if m.canUseLSPForTab(tab) && tab.ActiveLSPID != "" && tab.LSPDiagActive {
		return
	}
	ver := tab.EditBuf.Version()
	content := tab.EditBuf.String()
	fname := m.effectiveDiagnosticFilename(tab)
	go func() {
		items := codews.AnalyzeDocumentDiagnostics(fname, content)
		m.updateUI(func() {
			if m.quitting || tab.DiagGen != gen || tab.EditBuf == nil {
				return
			}
			if m.canUseLSPForTab(tab) && tab.ActiveLSPID != "" && tab.LSPDiagActive {
				return
			}
			m.applyTabDiagnostics(tab, ver, items)
		})
	}()
}

// JumpToNextDiagnostic jumps to the next (delta > 0) or previous (delta < 0) diagnostic in the focused pane (F8 / Shift+F8).
func (m *Module) JumpToNextDiagnostic(delta int) bool {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil || len(tab.Diagnostics) == 0 {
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
	pos := ui.Untrack(func() editor.Pos { return st.CursorPos() })
	curLine := pos.Line + 1
	curCol := pos.Col + 1
	diags := tab.Diagnostics
	targetIdx := -1
	if delta >= 0 {
		for i, d := range diags {
			if d.Line > curLine || (d.Line == curLine && d.Col > curCol) {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = 0
		}
	} else {
		for i := len(diags) - 1; i >= 0; i-- {
			d := diags[i]
			if d.Line < curLine || (d.Line == curLine && d.Col < curCol) {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = len(diags) - 1
		}
	}
	d := diags[targetIdx]
	m.recordCurrentCursorForNav()
	jumpCodeTabPaneToLineCol(tab, isSec, d.Line, max(1, d.Col))
	if handle.Valid() {
		handle.Focus()
	}
	m.toast(fmt.Sprintf("%s · L%d", d.Source, d.Line), d.Message, pickDiagToastKind(d.Severity))
	return true
}

func pickDiagToastKind(sev codews.DiagnosticSeverity) string {
	switch sev {
	case codews.DiagnosticError:
		return "error"
	case codews.DiagnosticWarning:
		return "warning"
	default:
		return "info"
	}
}

// =============================================================================
// 2. Go to Definition (F12 / Ctrl+Click), Hover, & Find All References (Shift+F12)
// =============================================================================

func (m *Module) GoToDefinitionAtCursor() {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := tab.State
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	if st == nil {
		return
	}
	sel := ui.Untrack(func() editor.Selection { return st.Selection() })
	m.GoToDefinitionAtOffset(tab, st, sel.Head)
}

func (m *Module) GoToDefinitionAtOffset(tab *codeEditorTab, st *editor.State, offset int) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	text := tab.EditBuf.String()
	word, _, _ := codews.ExtractWordAtOffset(text, offset)
	if word == "" {
		return
	}
	tab.DefGen++
	gen := tab.DefGen
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	curPath := tab.Path
	cachedFiles := []codews.FileSearchHit(nil)
	if m.cwsPower != nil && len(m.cwsPower.FileIndexCache.Items) > 0 && time.Since(m.cwsPower.FileIndexCache.BuiltAt) < quickOpenIndexCacheTTL {
		cachedFiles = append([]codews.FileSearchHit(nil), m.cwsPower.FileIndexCache.Items...)
	}

	finish := func(cands []codews.DefinitionCandidate) {
		if len(cands) == 0 {
			m.toast(i18n.T("t_codews_def_title"), i18n.Tf("t_codews_def_not_found", i18n.Args{"word": word}), "info")
			return
		}
		if len(cands) == 1 {
			m.recordCurrentCursorForNav()
			m.openWorkspaceFileAtLine(cands[0].AbsPath, cands[0].Line, max(1, cands[0].Col))
			return
		}
		pw := m.ensureCWSPower()
		pw.DefPickerModal = definitionPickerModalState{
			Open:        true,
			Word:        word,
			Items:       cands,
			SelectedIdx: 0,
		}
		m.bumpOverlayVisibility()
	}

	canUseLSP := m.canUseLSPForTab(tab)
	wsRoot := m.workspaceFolderRootForPath(curPath)
	langID := m.tabLSPLanguageID(tab)
	query := m.captureLSPQuery(tab)
	openTexts := m.snapshotOpenTabTexts()
	folderRoots := m.snapshotFolderRoots()

	resolve := func(ctx context.Context) []codews.DefinitionCandidate {
		if canUseLSP && query.q != nil {
			if client, _ := query.manager.RunningClientForFileCached(curPath, wsRoot); client != nil && client.Capabilities().Definition {
				uri := lsp.PathToURI(curPath)
				if query.sync(ctx, client, langID, text) {
					if locs, err := client.Definition(ctx, uri, lsp.OffsetToLSPPosition(text, offset)); err == nil && len(locs) > 0 {
						return lspLocationsToDefCandidatesFromSnap(locs, openTexts, folderRoots)
					}
				}
			}
		}
		files := cachedFiles
		if len(files) == 0 && len(folders) > 0 {
			files = codews.CollectWorkspaceFiles(ctx, folders, 1500)
		}
		return codews.ResolveDefinitionCandidates(ctx, curPath, text, word, files, 24)
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		cands := resolve(ctx)
		cancel()
		finish(cands)
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cands := resolve(ctx)
		cancel()
		m.updateUI(func() {
			if m.quitting || tab.DefGen != gen || !query.current(m) {
				return
			}
			finish(cands)
		})
	}()
}

func formatHoverInfoText(h codews.HoverInfo) string {
	var b strings.Builder
	if h.Title != "" {
		b.WriteString(h.Title)
	}
	if h.Detail != "" {
		if b.Len() > 0 {
			b.WriteString("  ")
		}
		b.WriteString(h.Detail)
	}
	if h.Location != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(h.Location)
	}
	if h.Preview != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(h.Preview)
	}
	return b.String()
}

func (m *Module) requestHoverAtOffset(tab *codeEditorTab, st *editor.State, req editor.HoverRequest) {
	if tab == nil || tab.EditBuf == nil || st == nil {
		return
	}
	text := tab.EditBuf.String()
	word, _, _ := codews.ExtractWordAtOffset(text, req.Offset)
	if word == "" {
		return
	}
	tab.HoverGen++
	gen := tab.HoverGen
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	curPath := tab.Path
	cachedFiles := []codews.FileSearchHit(nil)
	if m.cwsPower != nil && len(m.cwsPower.FileIndexCache.Items) > 0 && time.Since(m.cwsPower.FileIndexCache.BuiltAt) < quickOpenIndexCacheTTL {
		cachedFiles = append([]codews.FileSearchHit(nil), m.cwsPower.FileIndexCache.Items...)
	}

	finish := func(h codews.HoverInfo, ok bool) {
		if !ok || tab.EditBuf == nil || tab.EditBuf.Version() != req.Version {
			return
		}
		info := formatHoverInfoText(h)
		if info == "" {
			return
		}
		st.ShowHover(h.Start, h.End, info, nil)
	}

	wsRoot := m.workspaceFolderRootForPath(curPath)
	langID := m.tabLSPLanguageID(tab)
	canUseLSP := m.canUseLSPForTab(tab)
	query := m.captureLSPQuery(tab)
	compute := func(ctx context.Context) (codews.HoverInfo, bool) {
		if canUseLSP {
			if hText, s, e, ok := m.tryLSPHoverSnap(ctx, curPath, wsRoot, langID, text, query, req.Offset); ok {
				return codews.HoverInfo{Title: hText, Start: s, End: e}, true
			}
		}
		files := cachedFiles
		if len(files) == 0 && len(folders) > 0 {
			files = codews.CollectWorkspaceFiles(ctx, folders, 1500)
		}
		defs := codews.ResolveDefinitionCandidates(ctx, curPath, text, word, files, 4)
		return codews.BuildHoverInfo(curPath, text, req.Offset, defs)
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		h, ok := compute(ctx)
		cancel()
		finish(h, ok)
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		h, ok := compute(ctx)
		cancel()
		m.updateUI(func() {
			if m.quitting || tab.HoverGen != gen || !query.current(m) {
				return
			}
			finish(h, ok)
		})
	}()
}

// FindAllReferencesAtCursor opens workspace content search for the identifier at the cursor with Whole Word enabled (Shift+F12).
func (m *Module) FindAllReferencesAtCursor() {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := tab.State
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	m.FindAllReferencesForTab(tab, st)
}

// FindAllReferencesForTab runs LSP references (with workspace search fallback) explicitly targeting (tab, st).
func (m *Module) FindAllReferencesForTab(tab *codeEditorTab, st *editor.State) {
	if tab == nil || tab.EditBuf == nil || st == nil {
		return
	}
	word := ui.Untrack(func() string {
		if sel := strings.TrimSpace(st.SelectedText()); sel != "" && !strings.ContainsAny(sel, "\r\n") && len(sel) <= 96 {
			return sel
		}
		s := st.Selection()
		w, _, _ := codews.ExtractWordAtOffset(tab.EditBuf.String(), s.Head)
		return w
	})
	if word == "" {
		return
	}
	// Prefer LSP semantic references when a language server is running for this file.
	if m.canUseLSPForTab(tab) && m.codeWS.LSP != nil {
		if client, _ := m.codeWS.LSP.RunningClientForFileCached(tab.Path, m.workspaceFolderRootForPath(tab.Path)); client != nil && client.Capabilities().References {
			sel := ui.Untrack(func() editor.Selection { return st.Selection() })
			text := tab.EditBuf.String()
			query := m.captureLSPQuery(tab)
			tabPath := tab.Path
			uri := lsp.PathToURI(tabPath)
			pos := lsp.OffsetToLSPPosition(text, sel.Head)
			langID := m.tabLSPLanguageID(tab)
			openTexts := m.snapshotOpenTabTexts()
			folderRoots := m.snapshotFolderRoots()
			showRefs := func(cands []codews.DefinitionCandidate) {
				if len(cands) == 0 {
					m.toast(i18n.T("t_codews_ctx_find_refs"), i18n.Tf("t_codews_def_not_found", i18n.Args{"word": word}), "info")
					return
				}
				if len(cands) == 1 {
					m.recordCurrentCursorForNav()
					m.openWorkspaceFileAtLine(cands[0].AbsPath, cands[0].Line, max(1, cands[0].Col))
					return
				}
				pw := m.ensureCWSPower()
				pw.DefPickerModal = definitionPickerModalState{
					Open:        true,
					Word:        word,
					Items:       cands,
					SelectedIdx: 0,
				}
				m.bumpOverlayVisibility()
			}
			if !m.shouldRunWorkspaceIOAsync() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				if !query.sync(ctx, client, langID, text) {
					cancel()
					return
				}
				locs, err := client.References(ctx, uri, pos, true)
				cancel()
				if err == nil && len(locs) > 0 {
					showRefs(lspLocationsToDefCandidatesFromSnap(locs, openTexts, folderRoots))
					m.trackFeature(telemetry.CategoryShortcut, "workspace.find_references", "workspace", nil)
					return
				}
			} else {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					if !query.sync(ctx, client, langID, text) {
						cancel()
						return
					}
					locs, err := client.References(ctx, uri, pos, true)
					var cands []codews.DefinitionCandidate
					if err == nil && len(locs) > 0 {
						cands = lspLocationsToDefCandidatesFromSnap(locs, openTexts, folderRoots)
					}
					cancel()
					m.updateUI(func() {
						if m.quitting {
							return
						}
						if err == nil && len(cands) > 0 {
							showRefs(cands)
							return
						}
						pw := m.ensureCWSPower()
						sm := &pw.SearchModal
						sm.Open = true
						sm.ShowReplace = false
						sm.Query = word
						sm.WholeWord = true
						sm.UseRegex = false
						sm.ErrMsg = ""
						m.runWorkspaceContentSearchAsync()
						m.bumpOverlayVisibility()
					})
				}()
				m.trackFeature(telemetry.CategoryShortcut, "workspace.find_references", "workspace", nil)
				return
			}
		}
	}
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	sm.Open = true
	sm.ShowReplace = false
	sm.Query = word
	sm.WholeWord = true
	sm.UseRegex = false
	sm.ErrMsg = ""
	m.runWorkspaceContentSearchAsync()
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.find_references", "workspace", nil)
}

// =============================================================================
// 3. Workspace Symbols (# in Quick Open / Ctrl+T)
// =============================================================================

// OpenWorkspaceSymbolsModal opens Quick Open prefilled with '#' for workspace-wide symbol navigation (Ctrl+T).
func (m *Module) OpenWorkspaceSymbolsModal() {
	m.codeWS.QuickOpen.Open = true
	m.codeWS.QuickOpen.Query = "#"
	m.codeWS.QuickOpen.LastQuery = "__init__"
	m.codeWS.QuickOpen.SelectedIdx = 0
	m.refreshQuickOpenHits("#")
	if m.codeWS.QuickOpen.Input != nil && m.codeWS.QuickOpen.Input.Valid() {
		m.codeWS.QuickOpen.Input.Focus()
		m.codeWS.QuickOpen.Input.SetTextSelection(1, 1)
	}
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.symbols", "workspace", nil)
}

func (m *Module) refreshWorkspaceSymbolHits(query string) {
	pw := m.ensureCWSPower()
	pw.WSSymbolGen++
	gen := pw.WSSymbolGen
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	cachedFiles := []codews.FileSearchHit(nil)
	if len(pw.FileIndexCache.Items) > 0 && time.Since(pw.FileIndexCache.BuiltAt) < quickOpenIndexCacheTTL {
		cachedFiles = append([]codews.FileSearchHit(nil), pw.FileIndexCache.Items...)
	}
	// Snapshot active LSP clients on the UI thread before dispatching background goroutine (0 data race on Tabs).
	var activeLSPClients []*lsp.Client
	if m.codeWS.LSP != nil && !m.codeWS.Data.DisableLSP {
		activeLSPClients = m.codeWS.LSP.ActiveClients()
	}

	const maxWorkspaceSymbolResults = 60
	mergeWSSymbols := func(ctx context.Context, files []codews.FileSearchHit) []codews.WorkspaceSymbolHit {
		lspHits := m.collectLSPWorkspaceSymbolsFromClients(ctx, activeLSPClients, query, maxWorkspaceSymbolResults)
		staticHits := codews.CollectWorkspaceSymbols(ctx, files, query, maxWorkspaceSymbolResults)
		if len(lspHits) == 0 {
			if len(staticHits) > maxWorkspaceSymbolResults {
				return staticHits[:maxWorkspaceSymbolResults]
			}
			return staticHits
		}
		out := make([]codews.WorkspaceSymbolHit, 0, min(len(lspHits)+len(staticHits), maxWorkspaceSymbolResults))
		seen := make(map[string]bool, maxWorkspaceSymbolResults)
		for _, h := range lspHits {
			k := fmt.Sprintf("%s:%d:%s", canonicalTabPathKey(h.AbsPath), h.Symbol.Line, h.Symbol.Name)
			if !seen[k] {
				seen[k] = true
				out = append(out, h)
				if len(out) >= maxWorkspaceSymbolResults {
					return out
				}
			}
		}
		for _, h := range staticHits {
			k := fmt.Sprintf("%s:%d:%s", canonicalTabPathKey(h.AbsPath), h.Symbol.Line, h.Symbol.Name)
			if !seen[k] {
				seen[k] = true
				out = append(out, h)
				if len(out) >= maxWorkspaceSymbolResults {
					break
				}
			}
		}
		return out
	}

	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		files := cachedFiles
		if len(files) == 0 && len(folders) > 0 {
			files = codews.CollectWorkspaceFiles(ctx, folders, 1500)
		}
		pw.WSSymbolHits = mergeWSSymbols(ctx, files)
		cancel()
		pw.WSSymbolSearching = false
		return
	}

	pw.WSSymbolSearching = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		files := cachedFiles
		if len(files) == 0 && len(folders) > 0 {
			files = codews.CollectWorkspaceFiles(ctx, folders, 1500)
		}
		hits := mergeWSSymbols(ctx, files)
		cancel()
		m.updateUI(func() {
			if pw.WSSymbolGen != gen {
				return
			}
			pw.WSSymbolHits = hits
			pw.WSSymbolSearching = false
			if m.codeWS.QuickOpen.SelectedIdx >= len(hits) {
				m.codeWS.QuickOpen.SelectedIdx = 0
			}
			m.modalRev.Bump()
		})
	}()
}

// =============================================================================
// 4. Bookmarks (Gutter Click / Ctrl+Alt+K / Alt+F2)
// =============================================================================

func (m *Module) bookmarkKeyForPath(filePath string) string {
	return codews.PathKey(strings.TrimSpace(filePath))
}

func (m *Module) bookmarksForPath(filePath string) []int {
	if len(m.codeWS.Data.Bookmarks) == 0 {
		return nil
	}
	k := m.bookmarkKeyForPath(filePath)
	if k == "" {
		return nil
	}
	return m.codeWS.Data.Bookmarks[k]
}

func (m *Module) syncTabBookmarkMarks(tab *codeEditorTab, st *editor.State) {
	if tab == nil || st == nil {
		return
	}
	lines := m.bookmarksForPath(tab.Path)
	if len(lines) == 0 {
		st.GutterMarks = nil
		st.Refresh()
		return
	}
	accent := style.Hex("#3B82F6")
	marks := make([]editor.GutterMark, 0, len(lines))
	for _, ln := range lines {
		if ln > 0 {
			marks = append(marks, editor.GutterMark{Line: ln - 1, Color: accent})
		}
	}
	st.GutterMarks = marks
	st.Refresh()
}

func (m *Module) syncAllTabBookmarkMarks() {
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		if tab.State != nil {
			m.syncTabBookmarkMarks(tab, tab.State)
		}
		if tab.SecondaryState != nil {
			m.syncTabBookmarkMarks(tab, tab.SecondaryState)
		}
	}
}

// ToggleBookmarkAtLine adds or removes a 1-based line bookmark on filePath.
func (m *Module) ToggleBookmarkAtLine(filePath string, line int) bool {
	k := m.bookmarkKeyForPath(filePath)
	if k == "" || line <= 0 {
		return false
	}
	if m.codeWS.Data.Bookmarks == nil {
		m.codeWS.Data.Bookmarks = map[string][]int{}
	}
	cur := m.codeWS.Data.Bookmarks[k]
	added := true
	idx := slices.Index(cur, line)
	if idx >= 0 {
		cur = append(cur[:idx], cur[idx+1:]...)
		added = false
	} else {
		cur = append(cur, line)
		sort.Ints(cur)
	}
	if len(cur) == 0 {
		delete(m.codeWS.Data.Bookmarks, k)
	} else {
		m.codeWS.Data.Bookmarks[k] = cur
	}
	for _, tab := range m.codeWS.Tabs {
		if tab != nil && equalPath(tab.Path, filePath) {
			if tab.State != nil {
				m.syncTabBookmarkMarks(tab, tab.State)
			}
			if tab.SecondaryState != nil {
				m.syncTabBookmarkMarks(tab, tab.SecondaryState)
			}
		}
	}
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
	if m.cwsPower != nil && m.cwsPower.ProblemsModal.Open {
		m.modalRev.Bump()
	}
	return added
}

// ToggleBookmarkAtCursor toggles a bookmark on the focused editor's current cursor line (Ctrl+Alt+K).
func (m *Module) ToggleBookmarkAtCursor() bool {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil {
		return false
	}
	st := tab.State
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	if st == nil {
		return false
	}
	pos := ui.Untrack(func() editor.Pos { return st.CursorPos() })
	added := m.ToggleBookmarkAtLine(tab.Path, pos.Line+1)
	if added {
		m.toast(i18n.T("t_codews_bookmark_added"), fmt.Sprintf("%s :%d", tab.Name, pos.Line+1), "info")
	} else {
		m.toast(i18n.T("t_codews_bookmark_removed"), fmt.Sprintf("%s :%d", tab.Name, pos.Line+1), "info")
	}
	return added
}

// JumpToNextBookmark jumps to the next (delta > 0) or previous (delta < 0) bookmark in the focused file (Alt+F2 / Shift+Alt+F2).
func (m *Module) JumpToNextBookmark(delta int) bool {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil {
		return false
	}
	lines := m.bookmarksForPath(tab.Path)
	if len(lines) == 0 {
		return false
	}
	st := tab.State
	if isSec && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	curLine := 1
	if st != nil {
		curLine = ui.Untrack(func() int { return st.CursorPos().Line + 1 })
	}
	target := lines[0]
	if delta >= 0 {
		found := false
		for _, ln := range lines {
			if ln > curLine {
				target = ln
				found = true
				break
			}
		}
		if !found {
			target = lines[0]
		}
	} else {
		found := false
		for i := len(lines) - 1; i >= 0; i-- {
			if lines[i] < curLine {
				target = lines[i]
				found = true
				break
			}
		}
		if !found {
			target = lines[len(lines)-1]
		}
	}
	m.recordCurrentCursorForNav()
	jumpCodeTabPaneToLineCol(tab, isSec, target, 1)
	return true
}

func (m *Module) ClearAllBookmarks() {
	if len(m.codeWS.Data.Bookmarks) == 0 {
		return
	}
	m.codeWS.Data.Bookmarks = map[string][]int{}
	m.syncAllTabBookmarkMarks()
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
	m.modalRev.Bump()
}

func (m *Module) totalBookmarkCount() int {
	n := 0
	for _, lines := range m.codeWS.Data.Bookmarks {
		n += len(lines)
	}
	return n
}

func (m *Module) collectAllBookmarkEntries() []bookmarkEntry {
	var out []bookmarkEntry
	tabByKey := make(map[string]*codeEditorTab, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		if t != nil {
			tabByKey[m.bookmarkKeyForPath(t.Path)] = t
		}
	}
	keys := make([]string, 0, len(m.codeWS.Data.Bookmarks))
	for k, lines := range m.codeWS.Data.Bookmarks {
		if len(lines) > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		lines := m.codeWS.Data.Bookmarks[k]
		pathStr := k
		name := filepath.Base(k)
		rel := k
		var tabLines []string
		if tab, ok := tabByKey[k]; ok {
			pathStr = tab.Path
			name = tab.Name
			rel = tab.RelPath
			if tab.EditBuf != nil {
				tabLines = strings.Split(tab.EditBuf.String(), "\n")
			}
		}
		for _, ln := range lines {
			preview := ""
			if ln >= 1 && ln <= len(tabLines) {
				preview = strings.TrimSpace(tabLines[ln-1])
				if len(preview) > 90 {
					preview = preview[:90] + "…"
				}
			}
			out = append(out, bookmarkEntry{
				Path:    pathStr,
				Name:    name,
				RelPath: rel,
				Line:    ln,
				Preview: preview,
			})
		}
	}
	return out
}

// =============================================================================
// 5. Problems & Bookmarks Modal (Ctrl+Shift+M) + Definition Picker Modal
// =============================================================================

// OpenProblemsModal opens the Problems & Bookmarks modal ("current", "all", or "bookmarks").
func (m *Module) OpenProblemsModal(initialTab string) {
	pw := m.ensureCWSPower()
	if initialTab != "all" && initialTab != "bookmarks" {
		initialTab = "current"
	}
	if pw.ProblemsModal.Severity == "" {
		pw.ProblemsModal.Severity = "all"
	}
	pw.ProblemsModal.Tab = initialTab
	pw.ProblemsModal.Open = true
	pw.ProblemsModal.SelectedIdx = 0
	// Ensure open tabs have up-to-date diagnostics if not yet analyzed.
	for _, tab := range m.codeWS.Tabs {
		if tab != nil && tab.EditBuf != nil && tab.DiagVer != tab.EditBuf.Version() && !tab.TruncatedPreview && !tab.IsBinary && !tab.TooLarge {
			m.scheduleTabDiagnostics(tab)
		}
	}
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.problems.open", "workspace", map[string]string{"tab": initialTab})
}

func (m *Module) collectProblemsEntries(scope, severity string) []problemEntry {
	var tabs []*codeEditorTab
	if scope == "current" {
		if active := m.focusedCodeTab(); active != nil {
			tabs = []*codeEditorTab{active}
		}
	} else {
		tabs = m.codeWS.Tabs
	}
	var out []problemEntry
	for _, tab := range tabs {
		if tab == nil || len(tab.Diagnostics) == 0 {
			continue
		}
		for _, d := range tab.Diagnostics {
			switch severity {
			case "error":
				if d.Severity != codews.DiagnosticError {
					continue
				}
			case "warning":
				if d.Severity != codews.DiagnosticWarning {
					continue
				}
			case "info":
				if d.Severity != codews.DiagnosticInfo && d.Severity != codews.DiagnosticHint {
					continue
				}
			}
			out = append(out, problemEntry{
				Path:    tab.Path,
				Name:    tab.Name,
				RelPath: tab.RelPath,
				Item:    d,
			})
		}
	}
	return out
}

func (m *Module) totalOpenProblemsCounts() (errs, warns int) {
	for _, t := range m.codeWS.Tabs {
		if t != nil {
			errs += t.DiagErrCount
			warns += t.DiagWarnCount
		}
	}
	return errs, warns
}

func (m *Module) renderProblemsModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.ProblemsModal.Open
	}, func() {
		ui.Overlay(func() {
			pm := &m.cwsPower.ProblemsModal
			c := ui.Current()
			back := ui.Box().Key("cws-prob-back").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(44), uikit.BackdropMotion,
			)
			back.OnClick(uikit.Action(func() {
				pm.Open = false
				m.bumpOverlayVisibility()
			}))

			winSz := c.Size().Peek()
			modalW := float32(780)
			modalH := float32(540)
			if winSz.Width > 0 {
				modalW = min(max(float32(520), winSz.Width*0.66), float32(940))
			}
			if winSz.Height > 0 {
				safeTop := uikit.OverlaySafeTop(c)
				modalH = min(max(float32(360), (winSz.Height-safeTop-24)*0.72), float32(680))
			}

			ui.Box().Key("cws-prob-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(0),
				style.Padding(10, 14), style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(45), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-prob-panel").Selectable().Style(
					style.Width(modalW), style.MaxWidth(style.Percent(100)),
					style.Height(modalH), style.MaxHeight(style.Percent(100)),
					style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_problems_title"))
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					ui.DynamicOn(func() struct {
						tab    string
						sev    string
						edRev  uint64
						bmCnt  int
						locale string
					} {
						m.modalRev.Track()
						return struct {
							tab    string
							sev    string
							edRev  uint64
							bmCnt  int
							locale string
						}{
							tab:    pm.Tab,
							sev:    pm.Severity,
							edRev:  m.editorRev.Get(),
							bmCnt:  m.totalBookmarkCount(),
							locale: i18n.Active(),
						}
					}, func(pk struct {
						tab    string
						sev    string
						edRev  uint64
						bmCnt  int
						locale string
					}) {
						errs, warns := m.totalOpenProblemsCounts()
						// Header
						ui.Row().Unselectable().Style(
							style.MinHeight(44), style.NoShrink(true), style.Padding(6, 14), style.Gap(8),
							style.Align(style.Center), style.Background(p.Card),
							style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
						).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(i18n.T("t_codews_problems_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true))
							if errs > 0 {
								uikit.RenderBadge(p, p.DangerSoft, p.Danger, fmt.Sprintf("%d", errs))
							}
							if warns > 0 {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, fmt.Sprintf("%d", warns))
							}
							ui.Spacer()
							tabIdx := 0
							if pk.tab == "all" {
								tabIdx = 1
							} else if pk.tab == "bookmarks" {
								tabIdx = 2
							}
							uikit.RenderSegmented(
								p,
								uikit.BindInt(&tabIdx, func(v int) {
									switch v {
									case 1:
										pm.Tab = "all"
									case 2:
										pm.Tab = "bookmarks"
									default:
										pm.Tab = "current"
									}
									m.modalRev.Bump()
								}),
								i18n.T("t_codews_problems_tab_current"),
								i18n.T("t_codews_problems_tab_all"),
								i18n.Tf("t_codews_bookmarks_tab_fmt", i18n.Args{"count": pk.bmCnt}),
							).Key("cws-prob-tabs")
							uikit.RenderIconButton(p, "cws-prob-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								pm.Open = false
								m.bumpOverlayVisibility()
							})
						})

						if pk.tab != "bookmarks" {
							ui.Row().Unselectable().Style(
								style.Padding(6, 14), style.Gap(6), style.Align(style.Center), style.NoShrink(true),
								style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
							).Children(func() {
								uikit.RenderToggleChip(p, "cws-prob-sev-all", i18n.T("t_common_all"), pk.sev == "all", func() {
									pm.Severity = "all"
									m.modalRev.Bump()
								})
								uikit.RenderToggleChip(p, "cws-prob-sev-err", i18n.T("t_codews_problems_sev_error"), pk.sev == "error", func() {
									pm.Severity = "error"
									m.modalRev.Bump()
								})
								uikit.RenderToggleChip(p, "cws-prob-sev-warn", i18n.T("t_codews_problems_sev_warning"), pk.sev == "warning", func() {
									pm.Severity = "warning"
									m.modalRev.Bump()
								})
								uikit.RenderToggleChip(p, "cws-prob-sev-info", i18n.T("t_codews_problems_sev_hint"), pk.sev == "info", func() {
									pm.Severity = "info"
									m.modalRev.Bump()
								})
							})
						} else if pk.bmCnt > 0 {
							ui.Row().Unselectable().Style(
								style.Padding(6, 14), style.Gap(6), style.Align(style.Center), style.NoShrink(true),
								style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
							).Children(func() {
								ui.Text(i18n.T("t_codews_bookmarks_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
								uikit.RenderPillButton(p, "cws-bm-clear-all", uikit.IconTrash, i18n.T("t_codews_bookmarks_clear_all"), false, func() {
									m.ClearAllBookmarks()
								})
							})
						}

						ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
							ui.Column().Style(style.Padding(8, 12), style.Gap(4)).Children(func() {
								if pk.tab == "bookmarks" {
									bms := m.collectAllBookmarkEntries()
									if len(bms) == 0 {
										ui.Column().Style(style.Padding(28, 12), style.Align(style.Center), style.Gap(6)).Children(func() {
											ui.Text(i18n.T("t_codews_bookmarks_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
										})
										return
									}
									for idx, bm := range bms {
										bmCopy := bm
										row := ui.Row().Key(fmt.Sprintf("cws-bm-%d-%s-%d", idx, bmCopy.Path, bmCopy.Line)).Style(
											style.Width(style.Fill), style.Padding(6, 10), style.Radius(7),
											style.Align(style.Center), style.Gap(8),
											style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Divider),
											style.Hover(style.Background(p.CardHover)),
										)
										row.Children(func() {
											jumpBtn := ui.ButtonBase().Key(fmt.Sprintf("cws-bm-go-%d", idx)).Style(
												style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Justify(style.Start),
												style.Gap(8), style.Cursor(style.CursorPointer),
											).Label(fmt.Sprintf("%s:%d", bmCopy.Name, bmCopy.Line))
											jumpBtn.Children(func() {
												uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf("L%d", bmCopy.Line))
												ui.Text(bmCopy.Name).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.NoShrink(true)).Direction(ui.LeftToRight)
												if bmCopy.Preview != "" {
													ui.Text(bmCopy.Preview).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
												} else {
													ui.Text(bmCopy.RelPath).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
												}
											})
											jumpBtn.OnClick(uikit.Action(func() {
												pm.Open = false
												m.recordCurrentCursorForNav()
												m.openWorkspaceFileAtLine(bmCopy.Path, bmCopy.Line, 1)
												m.bumpOverlayVisibility(&m.editorRev)
											}))
											uikit.RenderIconButton(p, fmt.Sprintf("cws-bm-del-%d", idx), uikit.IconClose, i18n.T("t_common_delete"), false, func() {
												m.ToggleBookmarkAtLine(bmCopy.Path, bmCopy.Line)
											})
										})
									}
									return
								}

								entries := m.collectProblemsEntries(pk.tab, pk.sev)
								if len(entries) == 0 {
									ui.Column().Style(style.Padding(28, 12), style.Align(style.Center), style.Gap(6)).Children(func() {
										ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(20, 20), style.TextColor(p.Success))
										ui.Text(i18n.T("t_codews_problems_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
									})
									return
								}
								for idx, ent := range entries {
									eCopy := ent
									tagBg, tagFg, tagLbl := p.AccentSoft, p.Accent, "INFO"
									switch eCopy.Item.Severity {
									case codews.DiagnosticError:
										tagBg, tagFg, tagLbl = p.DangerSoft, p.Danger, "ERR"
									case codews.DiagnosticWarning:
										tagBg, tagFg, tagLbl = p.WarningSoft, p.Warning, "WARN"
									case codews.DiagnosticHint:
										tagBg, tagFg, tagLbl = p.SurfaceSub, p.TextMuted, "HINT"
									}
									row := ui.ButtonBase().Key(fmt.Sprintf("cws-prob-row-%d-%s-%d", idx, eCopy.Path, eCopy.Item.Line)).Style(
										style.Width(style.Fill), style.Padding(7, 10), style.Radius(7),
										style.Justify(style.Start), style.Align(style.Center), style.Gap(8),
										style.Cursor(style.CursorPointer),
										style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Divider),
										style.Hover(style.Background(p.CardHover)),
									).Label(eCopy.Item.Message)
									row.Children(func() {
										uikit.RenderTinyTag(p, tagBg, tagFg, tagLbl)
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
											ui.Text(eCopy.Item.Message).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.SingleLine(true))
											ui.Text(fmt.Sprintf("%s  ·  %s:%d:%d", eCopy.Item.Source, eCopy.Name, eCopy.Item.Line, max(1, eCopy.Item.Col))).Style(
												style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true),
											).Direction(ui.LeftToRight)
										})
									})
									row.OnClick(uikit.Action(func() {
										pm.Open = false
										m.recordCurrentCursorForNav()
										m.openWorkspaceFileAtLine(eCopy.Path, eCopy.Item.Line, max(1, eCopy.Item.Col))
										m.bumpOverlayVisibility(&m.editorRev)
									}))
								}
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderDefinitionPickerModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.DefPickerModal.Open
	}, func() {
		ui.Overlay(func() {
			dm := &m.cwsPower.DefPickerModal
			c := ui.Current()
			back := ui.Box().Key("cws-def-back").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(45), uikit.BackdropMotion,
			)
			back.OnClick(uikit.Action(func() {
				dm.Open = false
				m.bumpOverlayVisibility()
			}))

			ui.Box().Key("cws-def-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(0),
				style.Padding(12, 16), style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(46), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-def-panel").Selectable().Style(
					style.Width(620), style.MaxWidth(style.Percent(96)),
					style.MaxHeight(460), style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_def_title"))
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					ui.Row().Unselectable().Style(
						style.Height(40), style.NoShrink(true), style.Padding(0, 14), style.Gap(8),
						style.Align(style.Center), style.Background(p.Card),
						style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.Tf("t_codews_def_picker_title", i18n.Args{"word": dm.Word, "count": len(dm.Items)})).Style(
							style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true),
						)
						uikit.RenderIconButton(p, "cws-def-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							dm.Open = false
							m.bumpOverlayVisibility()
						})
					})
					ui.ScrollView().Style(style.MaxHeight(380)).Children(func() {
						ui.Column().Style(style.Padding(8, 10), style.Gap(4)).Children(func() {
							for idx, sym := range dm.Items {
								sCopy := sym
								lbl, bBg, bFg := symbolKindBadge(p, sCopy.Kind)
								row := ui.ButtonBase().Key(fmt.Sprintf("cws-def-%d-%s-%d", idx, sCopy.AbsPath, sCopy.Line)).Style(
									style.Width(style.Fill), style.Padding(7, 10), style.Radius(7),
									style.Justify(style.Start), style.Align(style.Center), style.Gap(8),
									style.Cursor(style.CursorPointer),
									style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Divider),
									style.Hover(style.Background(p.CardHover)),
								).Label(sCopy.Name)
								row.Children(func() {
									ui.Box().Style(uikit.SizeAttr(17, 17), style.Radius(4), style.Background(bBg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
										ui.Text(lbl).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(bFg))
									})
									ui.Text(sCopy.Name).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.NoShrink(true)).Direction(ui.LeftToRight)
									ui.Text(fmt.Sprintf("%s:%d", sCopy.RelPath, sCopy.Line)).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
								})
								row.OnClick(uikit.Action(func() {
									dm.Open = false
									m.recordCurrentCursorForNav()
									m.openWorkspaceFileAtLine(sCopy.AbsPath, sCopy.Line, 1)
									m.bumpOverlayVisibility(&m.editorRev)
								}))
							}
						})
					})
				})
			})
		})
	})
}
