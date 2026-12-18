package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	quickOpenIndexCacheTTL   = 15 * time.Second
	editorAutoReloadHintTTL  = 4 * time.Second
	workspaceSearchDebounce  = 150 * time.Millisecond
	maxEditorFindHighlights  = 500
	maxEditorFindMatches     = 20000
	editorFindAsyncThreshold = 64 * 1024
	editorFindDebounce       = 55 * time.Millisecond
	maxSavedScenePresets     = 30
	maxRestoredSceneTerms    = 8
)

// workspaceContentSearchModalState holds state for the workspace content search (Ctrl+Shift+F) and replace (Ctrl+Shift+H) modal.
type workspaceContentSearchModalState struct {
	Open          bool
	ShowReplace   bool
	Query         string
	ReplaceText   string
	LastSearched  string
	ExtFilter     string
	ExcludeFilter string
	ScopeDir      string
	CaseSensitive bool
	WholeWord     bool
	UseRegex      bool
	Searching     bool
	Replacing     bool
	ErrMsg        string
	Hits          []codews.ContentSearchHit
	FilesScanned  int
	Truncated     bool
	ElapsedMs     int64
	SelectedIdx   int
	SearchGen     uint64
	QueryInput    *ui.TextInputElement
	ReplaceInput  *ui.TextInputElement
	cancel        context.CancelFunc
	debounceTimer *time.Timer
	debounceGen   uint64
}

// codeEditorFindBarState holds state for the inline editor find & replace bar (Ctrl+F / Ctrl+H).
type codeEditorFindBarState struct {
	Open            bool
	ShowReplace     bool
	Query           string
	ReplaceText     string
	CaseSensitive   bool
	WholeWord       bool
	UseRegex        bool
	InSelection     bool
	ScopeStart      int
	ScopeEnd        int
	RegexErr        string
	TabPath         string
	TargetSecondary bool
	QueryInput      *ui.TextInputElement
	ReplaceInput    *ui.TextInputElement

	// Match cache recomputed only on file/buffer-version/query/option changes.
	cachedPath       string
	cachedBufVer     uint64
	cachedQuery      string
	cachedCase       bool
	cachedWholeWord  bool
	cachedUseRegex   bool
	cachedInSel      bool
	cachedScopeStart int
	cachedScopeEnd   int
	compiledRe       *regexp.Regexp
	matches          [][2]int
	MatchesTruncated bool
	Searching        bool
	currentIdx       int
}

// codeExternalDiffModalState holds state for the external/agent vs local-draft diff modal.
type codeExternalDiffModalState struct {
	Open      bool
	TabPath   string
	TabName   string
	Split     bool
	LayoutSet bool
	OldBuf    *editor.Buffer
	NewBuf    *editor.Buffer
	Diff      *editor.DiffState
}

// quickOpenFileIndexCache caches workspace files for Ctrl+P, invalidated by DirCacheGen and TTL.
type quickOpenFileIndexCache struct {
	Fingerprint string
	DirCacheGen uint64
	BuiltAt     time.Time
	Items       []codews.FileSearchHit
	Building    bool
	BuildGen    uint64
}

type treeEntryModalMode string

const (
	treeEntryModeNewFile   treeEntryModalMode = "new_file"
	treeEntryModeNewFolder treeEntryModalMode = "new_folder"
	treeEntryModeRename    treeEntryModalMode = "rename"
)

// treeEntryInputModalState holds state for file tree create/rename modals.
type treeEntryInputModalState struct {
	Open       bool
	Mode       treeEntryModalMode
	ParentDir  string
	TargetPath string
	IsDir      bool
	Value      string
	ErrMsg     string
	Busy       bool
	Input      *ui.TextInputElement
}

// scenePresetsModalState holds state for workspace layout/canvas/dock scene snapshots.
type scenePresetsModalState struct {
	Open      bool
	DraftName string
	NameInput *ui.TextInputElement
}

// codeWorkspacePowerState aggregates search, find-bar, external diff, index cache, tree CRUD, outline, compare, and scene preset state.
type codeWorkspacePowerState struct {
	SearchModal       workspaceContentSearchModalState
	FindBar           codeEditorFindBarState
	ExtDiffModal      codeExternalDiffModalState
	CompareModal      compareDiffModalState
	FileIndexCache    quickOpenFileIndexCache
	TreeModal         treeEntryInputModalState
	SceneModal        scenePresetsModalState
	OutlineModal      outlineModalState
	ProblemsModal     problemsModalState
	DefPickerModal    definitionPickerModalState
	LocalHistoryModal localHistoryModalState
	MountSSHModal     mountRemoteSSHModalState
	LSPExtModal       lspExtensionsModalState
	LSPRenameModal    lspRenameModalState
	LSPActionsModal   lspCodeActionsModalState
	WSSymbolHits      []codews.WorkspaceSymbolHit
	WSSymbolSearching bool
	WSSymbolGen       uint64
	diskPollBusy      atomic.Bool
	findSearchGen     atomic.Uint64
	findDebounceMu    sync.Mutex
	findDebounceTimer *time.Timer
}

func (m *Module) ensureCWSPower() *codeWorkspacePowerState {
	if m.cwsPower == nil {
		m.cwsPower = &codeWorkspacePowerState{}
	}
	return m.cwsPower
}

func (m *Module) hasCodeWorkspacePowerModalOpen() bool {
	if m.cwsPower == nil {
		return false
	}
	pw := m.cwsPower
	return pw.SearchModal.Open || pw.ExtDiffModal.Open || pw.CompareModal.Open || pw.TreeModal.Open || pw.SceneModal.Open || pw.OutlineModal.Open || pw.ProblemsModal.Open || pw.DefPickerModal.Open || pw.LocalHistoryModal.Open || pw.MountSSHModal.Open || pw.LSPExtModal.Open || pw.LSPRenameModal.Open || pw.LSPActionsModal.Open
}

// =============================================================================
// 1. Workspace Content Search (Ctrl+Shift+F) and Line/Col Jump
// =============================================================================

func (m *Module) seedQueryFromActiveEditorSelection() string {
	tab := m.activeCodeTab()
	if tab == nil || tab.State == nil {
		return ""
	}
	sel := ui.Untrack(func() string { return tab.State.SelectedText() })
	if sel == "" || len(sel) > 120 || strings.ContainsAny(sel, "\r\n") {
		return ""
	}
	return sel
}

// OpenWorkspaceSearchModal opens the workspace-wide full-text search modal (Ctrl+Shift+F).
func (m *Module) OpenWorkspaceSearchModal() {
	m.openWorkspaceSearchModalWith(false, "")
}

// OpenWorkspaceReplaceModal opens the workspace-wide find & replace modal (Ctrl+Shift+H).
func (m *Module) OpenWorkspaceReplaceModal() {
	m.openWorkspaceSearchModalWith(true, "")
}

// OpenWorkspaceSearchInDir opens workspace search scoped to a specific folder/subdirectory.
func (m *Module) OpenWorkspaceSearchInDir(dirPath string) {
	m.openWorkspaceSearchModalWith(false, strings.TrimSpace(dirPath))
}

func (m *Module) openWorkspaceSearchModalWith(showReplace bool, scopeDir string) {
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	wasOpen := sm.Open
	sm.Open = true
	if showReplace {
		sm.ShowReplace = true
	}
	scopeChanged := false
	if scopeDir != "" && sm.ScopeDir != scopeDir {
		sm.ScopeDir = scopeDir
		scopeChanged = true
	}
	sm.ErrMsg = ""
	seeded := false
	if sel := m.seedQueryFromActiveEditorSelection(); sel != "" {
		if sm.Query != sel {
			sm.Query = sel
			seeded = true
		}
	}
	if wasOpen && sm.QueryInput != nil && sm.QueryInput.Valid() {
		if seeded {
			uikit.ReplaceAndSelectAllInput(sm.QueryInput, sm.Query)
		} else {
			uikit.FocusAndSelectAllInput(sm.QueryInput)
		}
	}
	if strings.TrimSpace(sm.Query) != "" && (seeded || scopeChanged || sm.LastSearched != sm.Query) {
		m.runWorkspaceContentSearchAsync()
	}
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.search.open", "workspace", nil)
}

func (m *Module) cancelWorkspaceSearchDebounce() {
	if m.cwsPower == nil {
		return
	}
	sm := &m.cwsPower.SearchModal
	sm.debounceGen++
	if sm.debounceTimer != nil {
		sm.debounceTimer.Stop()
		sm.debounceTimer = nil
	}
}

func (m *Module) scheduleWorkspaceContentSearchDebounced() {
	if !m.shouldRunWorkspaceIOAsync() {
		m.runWorkspaceContentSearchAsync()
		return
	}
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	sm.debounceGen++
	gen := sm.debounceGen
	if sm.debounceTimer != nil {
		sm.debounceTimer.Stop()
	}
	sm.debounceTimer = time.AfterFunc(workspaceSearchDebounce, func() {
		m.updateUI(func() {
			if m.quitting || m.cwsPower == nil {
				return
			}
			cur := &m.cwsPower.SearchModal
			if !cur.Open || cur.debounceGen != gen {
				return
			}
			cur.debounceTimer = nil
			m.runWorkspaceContentSearchAsync()
		})
	})
}

func (m *Module) closeWorkspaceSearchModal() {
	m.cancelWorkspaceSearchDebounce()
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	sm.SearchGen++
	if sm.cancel != nil {
		sm.cancel()
		sm.cancel = nil
	}
	sm.Searching = false
	wasOpen := sm.Open
	sm.Open = false
	if wasOpen {
		m.bumpOverlayVisibility()
	}
}

func (m *Module) runWorkspaceContentSearchAsync() {
	m.cancelWorkspaceSearchDebounce()
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	if sm.cancel != nil {
		sm.cancel()
		sm.cancel = nil
	}
	query := sm.Query
	sm.LastSearched = query
	sm.ErrMsg = ""
	sm.SelectedIdx = 0

	if strings.TrimSpace(query) == "" {
		sm.Hits = nil
		sm.FilesScanned = 0
		sm.Truncated = false
		sm.ElapsedMs = 0
		sm.Searching = false
		m.modalRev.Bump()
		return
	}

	opts := codews.ContentSearchOptions{
		Query:         query,
		UseRegex:      sm.UseRegex,
		CaseSensitive: sm.CaseSensitive,
		WholeWord:     sm.WholeWord,
		ExtFilter:     sm.ExtFilter,
		ExcludeFilter: sm.ExcludeFilter,
		ScopeDir:      sm.ScopeDir,
		MaxResults:    codews.DefaultContentSearchMaxResults,
	}

	if m.isDemo() {
		res, err := m.searchDemoWorkspaceContent(opts)
		sm.Searching = false
		if err != nil {
			sm.ErrMsg = i18n.Tf("t_codews_search_err_regex", i18n.Args{"err": err.Error()})
			sm.Hits = nil
			m.modalRev.Bump()
			return
		}
		sm.Hits = res.Hits
		sm.FilesScanned = res.FilesScanned
		sm.Truncated = res.Truncated
		sm.ElapsedMs = res.ElapsedMs
		m.modalRev.Bump()
		return
	}

	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	sm.SearchGen++
	gen := sm.SearchGen
	ctx, cancel := context.WithCancel(context.Background())
	sm.cancel = cancel

	if !m.shouldRunWorkspaceIOAsync() {
		res, err := codews.SearchWorkspaceContent(ctx, folders, opts)
		cancel()
		sm.cancel = nil
		sm.Searching = false
		if err != nil && err != context.Canceled {
			sm.ErrMsg = i18n.Tf("t_codews_search_err_regex", i18n.Args{"err": err.Error()})
			sm.Hits = nil
			m.modalRev.Bump()
			return
		}
		sm.Hits = res.Hits
		sm.FilesScanned = res.FilesScanned
		sm.Truncated = res.Truncated
		sm.ElapsedMs = res.ElapsedMs
		m.modalRev.Bump()
		return
	}

	sm.Searching = true
	m.modalRev.Bump()
	go func() {
		res, err := codews.SearchWorkspaceContent(ctx, folders, opts)
		m.updateUI(func() {
			if sm.SearchGen != gen {
				return
			}
			sm.Searching = false
			if sm.cancel != nil {
				sm.cancel = nil
			}
			if err != nil {
				if err == context.Canceled {
					m.modalRev.Bump()
					return
				}
				sm.ErrMsg = i18n.Tf("t_codews_search_err_regex", i18n.Args{"err": err.Error()})
				sm.Hits = nil
				m.modalRev.Bump()
				return
			}
			sm.ErrMsg = ""
			sm.Hits = res.Hits
			sm.FilesScanned = res.FilesScanned
			sm.Truncated = res.Truncated
			sm.ElapsedMs = res.ElapsedMs
			if sm.SelectedIdx >= len(sm.Hits) {
				sm.SelectedIdx = 0
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) searchDemoWorkspaceContent(opts codews.ContentSearchOptions) (codews.ContentSearchResult, error) {
	started := time.Now()
	var re *regexp.Regexp
	if opts.UseRegex {
		expr := opts.Query
		if !opts.CaseSensitive {
			expr = "(?i)" + expr
		}
		var err error
		re, err = regexp.Compile(expr)
		if err != nil {
			return codews.ContentSearchResult{}, err
		}
	}
	extSet := map[string]bool{}
	if trimmed := strings.TrimSpace(opts.ExtFilter); trimmed != "" {
		for _, part := range strings.FieldsFunc(trimmed, func(r rune) bool {
			return r == ',' || r == ';' || r == ' '
		}) {
			p := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(part), "*"))
			if p != "" && !strings.HasPrefix(p, ".") {
				p = "." + p
			}
			if p != "" {
				extSet[p] = true
			}
		}
	}
	paths := make([]string, 0, len(m.codeWS.DemoVirtualFile))
	for p := range m.codeWS.DemoVirtualFile {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var hits []codews.ContentSearchHit
	scanned := 0
	for _, absPath := range paths {
		if len(extSet) > 0 && !extSet[strings.ToLower(filepath.Ext(absPath))] {
			continue
		}
		scanned++
		raw := m.codeWS.DemoVirtualFile[absPath]
		folderID, folderName, relPath := "", "agent_deck", filepath.Base(absPath)
		for _, f := range m.codeWS.Data.Folders {
			if rel, err := filepath.Rel(f.Path, absPath); err == nil && !strings.HasPrefix(rel, "..") {
				folderID = f.ID
				folderName = f.Name
				relPath = filepath.ToSlash(rel)
				break
			}
		}
		lines := strings.Split(raw, "\n")
		for idx, line := range lines {
			col := -1
			if re != nil {
				if loc := re.FindStringIndex(line); len(loc) == 2 {
					col = loc[0]
				}
			} else if opts.CaseSensitive {
				col = strings.Index(line, opts.Query)
			} else {
				col = strings.Index(strings.ToLower(line), strings.ToLower(opts.Query))
			}
			if col >= 0 {
				hits = append(hits, codews.ContentSearchHit{
					FolderID:   folderID,
					FolderName: folderName,
					AbsPath:    absPath,
					RelPath:    relPath,
					Line:       idx + 1,
					Col:        col + 1,
					LineText:   strings.TrimSpace(line),
				})
				if len(hits) >= opts.MaxResults && opts.MaxResults > 0 {
					return codews.ContentSearchResult{
						Hits:         hits,
						FilesScanned: scanned,
						Truncated:    true,
						ElapsedMs:    time.Since(started).Milliseconds(),
					}, nil
				}
			}
		}
	}
	return codews.ContentSearchResult{
		Hits:         hits,
		FilesScanned: scanned,
		ElapsedMs:    time.Since(started).Milliseconds(),
	}, nil
}

// openWorkspaceFileAtLine opens absPath and moves cursor to the 1-based line and column.
func (m *Module) openWorkspaceFileAtLine(absPath string, line, col int) {
	m.recordCurrentCursorForNav()
	m.openWorkspaceFile(absPath)
	clean := cleanWorkspacePath(absPath)
	for _, tab := range m.codeWS.Tabs {
		if equalPath(tab.Path, clean) {
			if tab.State != nil && !tab.Loading {
				jumpCodeTabToLineCol(tab, line, col)
			} else {
				tab.PendingJumpLine = line
				tab.PendingJumpCol = col
			}
			m.recordNavLocation(tab.Path, line, col)
			break
		}
	}
}

func jumpCodeTabToLineCol(tab *codeEditorTab, line, col int) {
	jumpCodeTabPaneToLineCol(tab, false, line, col)
}

func jumpCodeTabPaneToLineCol(tab *codeEditorTab, isSecondary bool, line, col int) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := tab.State
	if isSecondary && tab.SecondaryState != nil {
		st = tab.SecondaryState
	}
	if st == nil {
		return
	}
	tab.MarkdownPrev = false
	text := tab.EditBuf.String()
	lines := strings.Split(text, "\n")
	if len(lines) == 0 {
		return
	}
	line0 := line - 1
	if line0 < 0 {
		line0 = 0
	}
	if line0 >= len(lines) {
		line0 = len(lines) - 1
	}
	byteCol := 0
	if col > 1 {
		lineStr := strings.TrimSuffix(lines[line0], "\r")
		runeIdx := 0
		matched := false
		for i := range lineStr {
			if runeIdx >= col-1 {
				byteCol = i
				matched = true
				break
			}
			runeIdx++
		}
		if !matched {
			byteCol = len(lineStr)
		}
	}
	st.GoTo(editor.Pos{Line: line0, Col: byteCol})
}

func (m *Module) renderWorkspaceSearchModal(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.SearchModal.Open
	}, func() {
		ui.Overlay(func() {
			pw := m.ensureCWSPower()
			sm := &pw.SearchModal

			mask := uikit.NewDialogMaskLock("cws-search", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return sm.Replacing
				},
				OnClose: uikit.Action(func() {
					m.closeWorkspaceSearchModal()
				}),
			})
			back := ui.Box().Key("cws-search-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(40), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 40)

			modalW := m.coreModalWidth(760, 60)
			maxHFn := uikit.OverlayMaxHeightLockedFunc(c, 620, 24)

			ui.Column().Key("cws-search-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Padding(8, 14, 0, 14), style.Align(style.Center), style.ZIndex(41), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-search-panel").Selectable().Style(style.Width(modalW), style.MaxHeight(maxHFn), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_search_modal_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header bar

					ui.Row().Unselectable().Style(style.Padding(11, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(i18n.T("t_codews_search_modal_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "cws-search-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							m.closeWorkspaceSearchModal()
						})

					})

					// 2. Search input & filter toolbar
					ui.Column().Style(style.Padding(10, 14), style.Gap(8), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {

							box := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(32), style.Padding(0, 10), style.Gap(6), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center))
							box.Children(func() {

								ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(13, 13), style.TextColor(p.TextMuted), style.NoShrink(true))
								qSig := uikit.BindString(&sm.Query, func(v string) {
									if strings.TrimSpace(v) != "" {
										m.scheduleWorkspaceContentSearchDebounced()
									} else {
										m.runWorkspaceContentSearchAsync()
									}
								})
								var inp *ui.TextInputElement
								inp = ui.TextInputBase(qSig).
									Placeholder(i18n.T("t_codews_search_placeholder")).
									OnTextKey(func(k ui.TextKey) bool {
										if (k.Mods == (ui.Ctrl|ui.Shift) || k.Mods == (ui.Cmd|ui.Shift)) && k.Key == ui.KeyF {
											uikit.FocusAndSelectAllInput(inp)
											return true
										}
										if (k.Mods == (ui.Ctrl|ui.Shift) || k.Mods == (ui.Cmd|ui.Shift)) && k.Key == ui.KeyH {
											sm.ShowReplace = !sm.ShowReplace
											m.modalRev.Bump()
											return true
										}
										switch k.Key {
										case ui.KeyEscape:
											if sm.Replacing {
												uikit.TriggerDialogMaskShake("cws-search")
												return true
											}
											uikit.Action(func() { m.closeWorkspaceSearchModal() })()
											return true
										case ui.KeyDown:
											if len(sm.Hits) > 0 {
												sm.SelectedIdx = (sm.SelectedIdx + 1) % len(sm.Hits)
												m.modalRev.Bump()
											}
											return true
										case ui.KeyUp:
											if len(sm.Hits) > 0 {
												sm.SelectedIdx = (sm.SelectedIdx - 1 + len(sm.Hits)) % len(sm.Hits)
												m.modalRev.Bump()
											}
											return true
										case ui.KeyEnter:
											uikit.Action(func() {
												cur := k.Text()
												if cur != sm.LastSearched {
													sm.Query = cur
													m.runWorkspaceContentSearchAsync()
												} else if len(sm.Hits) > 0 {
													idx := sm.SelectedIdx
													if idx < 0 || idx >= len(sm.Hits) {
														idx = 0
													}
													hit := sm.Hits[idx]
													m.closeWorkspaceSearchModal()
													m.openWorkspaceFileAtLine(hit.AbsPath, hit.Line, hit.Col)
												} else {
													m.runWorkspaceContentSearchAsync()
												}
											})()
											return true
										}
										return false
									})
								inp.Key("cws-search-q").
									Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text)).
									Label(i18n.T("t_codews_search_modal_title"))
								uikit.AutoFocusAndSelectAll(inp)
								sm.QueryInput = inp

								ui.Show(func() bool { return qSig.Get() != "" }, func() {
									clr := ui.ButtonBase().Key("cws-search-q-clr").Style(uikit.SizeAttr(18, 18), style.Radius(99), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer)).Label(i18n.T("t_common_clear"))
									clr.Children(func() {

										ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), style.TextColor(p.TextMuted))
									})
									clr.OnClick(uikit.Action(func() {
										qSig.Set("")
										sm.Query = ""
										m.runWorkspaceContentSearchAsync()
									}))
								})
							})
							uikit.RenderPrimaryAction(p, "cws-search-go", uikit.IconSearch, i18n.T("t_common_search"), func() {
								m.runWorkspaceContentSearchAsync()
							})

						})

						// Replace row (Ctrl+Shift+H)
						ui.Show(func() bool {
							m.modalRev.Track()
							return sm.ShowReplace
						}, func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								repBox := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(30), style.Padding(0, 10), style.Gap(6), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center))
								repBox.Children(func() {
									ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.TextMuted), style.NoShrink(true))
									rSig := uikit.BindString(&sm.ReplaceText)
									rInp := ui.TextInputBase(rSig).
										Placeholder(i18n.T("t_codews_replace_placeholder")).
										OnTextKey(func(k ui.TextKey) bool {
											if k.Key == ui.KeyEscape {
												if sm.Replacing {
													uikit.TriggerDialogMaskShake("cws-search")
													return true
												}
												uikit.Action(func() { m.closeWorkspaceSearchModal() })()
												return true
											}
											if k.Key == ui.KeyEnter && (k.Mods == ui.Ctrl || k.Mods == ui.Cmd) {
												uikit.Action(func() { m.requestWorkspaceReplaceAll() })()
												return true
											}
											return false
										})
									rInp.Key("cws-search-rep").
										Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text)).
										Label(i18n.T("t_codews_replace_aria"))
									sm.ReplaceInput = rInp
								})
								uikit.RenderPrimaryAction(p, "cws-search-rep-all", uikit.IconRefresh, i18n.T("t_codews_find_btn_replace_all"), func() {
									m.requestWorkspaceReplaceAll()
								})
							})
						})

						ui.Row().Unselectable().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
							type searchOptsKey struct {
								caseSens    bool
								wholeWord   bool
								useRegex    bool
								showReplace bool
								scopeDir    string
								locale      string
							}
							ui.DynamicOn(func() searchOptsKey {
								m.modalRev.Track()
								return searchOptsKey{
									caseSens:    sm.CaseSensitive,
									wholeWord:   sm.WholeWord,
									useRegex:    sm.UseRegex,
									showReplace: sm.ShowReplace,
									scopeDir:    sm.ScopeDir,
									locale:      i18n.Active(),
								}
							}, func(ok searchOptsKey) {
								uikit.RenderToggleChip(p, "cws-search-case", i18n.T("t_codews_search_case"), ok.caseSens, func() {
									sm.CaseSensitive = !sm.CaseSensitive
									m.modalRev.Bump()
									if strings.TrimSpace(sm.Query) != "" {
										m.runWorkspaceContentSearchAsync()
									}
								})

								uikit.RenderToggleChip(p, "cws-search-word", i18n.T("t_codews_search_whole_word"), ok.wholeWord, func() {
									sm.WholeWord = !sm.WholeWord
									m.modalRev.Bump()
									if strings.TrimSpace(sm.Query) != "" {
										m.runWorkspaceContentSearchAsync()
									}
								})

								uikit.RenderToggleChip(p, "cws-search-regex", i18n.T("t_codews_search_regex"), ok.useRegex, func() {
									sm.UseRegex = !sm.UseRegex
									m.modalRev.Bump()
									if strings.TrimSpace(sm.Query) != "" {
										m.runWorkspaceContentSearchAsync()
									}
								})

								uikit.RenderToggleChip(p, "cws-search-rep-tgl", i18n.T("t_codews_find_replace_toggle"), ok.showReplace, func() {
									sm.ShowReplace = !sm.ShowReplace
									m.modalRev.Bump()
								})

								if ok.scopeDir != "" {
									scopeLbl := i18n.Tf("t_codews_search_scope_chip", i18n.Args{"dir": filepath.Base(ok.scopeDir)})
									uikit.RenderPillButton(p, "cws-search-scope-clr", uikit.IconClose, scopeLbl, true, func() {
										sm.ScopeDir = ""
										m.modalRev.Bump()
										if strings.TrimSpace(sm.Query) != "" {
											m.runWorkspaceContentSearchAsync()
										}
									})
								}
							})

							ui.Row().Style(style.Width(160), style.Height(26), style.Padding(0, 8), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
								extSig := uikit.BindString(&sm.ExtFilter, func(string) {
									if strings.TrimSpace(sm.Query) != "" {
										m.scheduleWorkspaceContentSearchDebounced()
									}
								})
								extInp := ui.TextInputBase(extSig).
									Placeholder(i18n.T("t_codews_search_ext_placeholder")).
									OnTextKey(func(k ui.TextKey) bool {
										if k.Key == ui.KeyEnter {
											uikit.Action(func() {
												sm.ExtFilter = k.Text()
												m.runWorkspaceContentSearchAsync()
											})()
											return true
										}
										if k.Key == ui.KeyEscape {
											if sm.Replacing {
												uikit.TriggerDialogMaskShake("cws-search")
												return true
											}
											uikit.Action(func() { m.closeWorkspaceSearchModal() })()
											return true
										}
										return false
									})
								extInp.Key("cws-search-ext").
									Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
									Direction(ui.LeftToRight).
									Label(i18n.T("t_codews_search_ext_aria"))
							})

							ui.Row().Style(style.Width(176), style.Height(26), style.Padding(0, 8), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
								excSig := uikit.BindString(&sm.ExcludeFilter, func(string) {
									if strings.TrimSpace(sm.Query) != "" {
										m.scheduleWorkspaceContentSearchDebounced()
									}
								})
								excInp := ui.TextInputBase(excSig).
									Placeholder(i18n.T("t_codews_search_exclude_placeholder")).
									OnTextKey(func(k ui.TextKey) bool {
										if k.Key == ui.KeyEnter {
											uikit.Action(func() {
												sm.ExcludeFilter = k.Text()
												m.runWorkspaceContentSearchAsync()
											})()
											return true
										}
										if k.Key == ui.KeyEscape {
											if sm.Replacing {
												uikit.TriggerDialogMaskShake("cws-search")
												return true
											}
											uikit.Action(func() { m.closeWorkspaceSearchModal() })()
											return true
										}
										return false
									})
								excInp.Key("cws-search-exclude").
									Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
									Direction(ui.LeftToRight).
									Label(i18n.T("t_codews_search_exclude_aria"))
							})

							ui.Spacer()

							type searchSummaryKey struct {
								searching    bool
								lastSearched string
								errMsg       string
								hitCount     int
								filesScanned int
								elapsedMs    int64
								truncated    bool
								locale       string
							}
							ui.DynamicOn(func() searchSummaryKey {
								m.modalRev.Track()
								return searchSummaryKey{
									searching:    sm.Searching,
									lastSearched: sm.LastSearched,
									errMsg:       sm.ErrMsg,
									hitCount:     len(sm.Hits),
									filesScanned: sm.FilesScanned,
									elapsedMs:    sm.ElapsedMs,
									truncated:    sm.Truncated,
									locale:       i18n.Active(),
								}
							}, func(sk searchSummaryKey) {
								if sk.searching {
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_codews_search_scanning"))
								} else if sk.lastSearched != "" && sk.errMsg == "" {

									ui.Text(i18n.Tf("t_codews_search_summary", i18n.Args{
										"hits":  sk.hitCount,
										"files": sk.filesScanned,
										"ms":    sk.elapsedMs,
									})).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
									if sk.truncated {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_codews_search_truncated", i18n.Args{
											"max": codews.DefaultContentSearchMaxResults,
										}))
									}
								}
							})
						})

						ui.Show(func() bool {
							m.modalRev.Track()
							return sm.ErrMsg != ""
						}, func() {
							ui.Row().Style(style.Width(style.Fill), style.Padding(6, 10), style.Gap(6), style.Radius(6), style.Background(p.DangerSoft), style.Align(style.Center)).Children(func() {

								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Danger), style.NoShrink(true))

								ui.Text(func() string {
									m.modalRev.Track()
									return sm.ErrMsg
								}).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger), style.Grow(1))
							})
						})
					})

					// 3. Result hit list (ScrollView mounted outside DynamicOn to preserve scrollY)
					ui.ScrollView().Key("cws-search-hits-scr").Style(style.Grow(1), style.MinHeight(180), style.MaxHeight(func() float32 { return max(float32(180), maxHFn()-155) })).Children(func() {
						ui.Column().Style(style.Padding(6, 10), style.Gap(3)).Children(func() {
							type searchHitsKey struct {
								emptyQuery bool
								searching  bool
								errMsg     string
								hitCount   int
								hitHash    uint64
								locale     string
							}
							ui.DynamicOn(func() searchHitsKey {
								m.modalRev.Track()
								var h uint64 = 14695981039346656037
								for _, hit := range sm.Hits {
									for i := 0; i < len(hit.AbsPath); i++ {
										h ^= uint64(hit.AbsPath[i])
										h *= 1099511628211
									}
									h ^= uint64(hit.Line)*31 ^ uint64(hit.Col)
									h *= 1099511628211
								}
								return searchHitsKey{
									emptyQuery: strings.TrimSpace(sm.Query) == "",
									searching:  sm.Searching,
									errMsg:     sm.ErrMsg,
									hitCount:   len(sm.Hits),
									hitHash:    h,
									locale:     i18n.Active(),
								}
							}, func(hk searchHitsKey) {
								if hk.emptyQuery {

									ui.Text(i18n.T("t_codews_search_empty_hint")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted), style.Padding(18, 12))
									return
								}

								if hk.hitCount == 0 && !hk.searching && hk.errMsg == "" {

									ui.Text(i18n.T("t_codews_search_no_hits")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted), style.Padding(18, 12))
									return
								}
								if sm.SelectedIdx < 0 || sm.SelectedIdx >= len(sm.Hits) {
									sm.SelectedIdx = 0
								}

								for idx, hit := range sm.Hits {
									idxCopy := idx
									hCopy := hit
									row := ui.ButtonBase().Key(fmt.Sprintf("ws-search-hit-%d-%s-%d-%d", idxCopy, hCopy.AbsPath, hCopy.Line, hCopy.Col)).
										Style(
											style.Width(style.Fill), style.Padding(7, 10), style.Radius(7),
											style.Justify(style.Start), style.Align(style.Center), style.Gap(8), style.Cursor(style.CursorPointer),
											style.BorderWidth(1),
											style.Background(func() style.Color {
												m.modalRev.Track()
												if idxCopy == sm.SelectedIdx {
													return p.AccentSoft
												}
												return style.Transparent
											}),
											style.BorderColor(func() style.Color {
												m.modalRev.Track()
												if idxCopy == sm.SelectedIdx {
													return p.AccentBorder
												}
												return style.Transparent
											}),
											style.Hover(style.Background(p.CardHover)),
										).Label(hCopy.RelPath)
									row.Children(func() {
										m.renderFileIcon(p, filepath.Base(hCopy.AbsPath), 14)
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
											ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
												locPath := hCopy.RelPath
												if hCopy.FolderName != "" {
													locPath = hCopy.FolderName + "/" + hCopy.RelPath
												}

												ui.Text(locPath).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("L%d:%d", hCopy.Line, hCopy.Col))
											})

											ui.Text(hCopy.LineText).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
										})
									})
									row.OnClick(uikit.Action(func() {
										m.closeWorkspaceSearchModal()
										m.openWorkspaceFileAtLine(hCopy.AbsPath, hCopy.Line, hCopy.Col)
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

// =============================================================================
// 2. Editor External File Polling (Hot Reload & Conflict Banner / Diff)
// =============================================================================

type codeTabDiskSnap struct {
	Path         string
	LoadGen      uint64
	ModTime      time.Time
	Size         int64
	DiskContent  string
	DiskEncoding string
	DiskLoaded   bool
}

type codeTabDiskDelta struct {
	Path        string
	LoadGen     uint64
	Content     string
	ModTime     time.Time
	Size        int64
	ContentSame bool
}

// pollCodeWorkspaceOpenTabsDiskChanges checks open source tabs for external/agent disk edits.
// Invoked from BackgroundTicker.OnTick on the UI thread; skip immediately when no tabs are open.
func (m *Module) pollCodeWorkspaceOpenTabsDiskChanges() {
	if m.isDemo() || m.quitting || len(m.codeWS.Tabs) == 0 {
		return
	}
	pw := m.ensureCWSPower()
	if !pw.diskPollBusy.CompareAndSwap(false, true) {
		return
	}

	snaps := make([]codeTabDiskSnap, 0, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		if t == nil || t.Path == "" || t.Untitled || t.TruncatedPreview || t.Loading || t.Saving || t.TooLarge || t.IsBinary || t.LoadErr != "" {
			continue
		}
		snaps = append(snaps, codeTabDiskSnap{
			Path:         t.Path,
			LoadGen:      t.LoadGen,
			ModTime:      t.ModTime,
			Size:         t.Size,
			DiskContent:  t.DiskContent,
			DiskEncoding: t.DiskEncoding,
			DiskLoaded:   t.DiskLoaded,
		})
	}
	if len(snaps) == 0 {
		pw.diskPollBusy.Store(false)
		return
	}

	runScan := func() []codeTabDiskDelta {
		var deltas []codeTabDiskDelta
		for _, s := range snaps {
			if codews.IsRemoteSSHURI(s.Path) {
				continue
			}
			info, err := os.Stat(s.Path)
			if err != nil || info.IsDir() {
				continue
			}
			if !s.ModTime.IsZero() && info.ModTime().Equal(s.ModTime) && info.Size() == s.Size {
				continue
			}
			res, rerr := codews.ReadEditableTextFileWithEncoding(s.Path, codews.DefaultMaxEditableFileBytes, s.DiskEncoding)
			if rerr != nil || res.TooLarge || res.IsBinary {
				continue
			}
			same := s.DiskLoaded && res.Content == s.DiskContent
			deltas = append(deltas, codeTabDiskDelta{
				Path:        s.Path,
				LoadGen:     s.LoadGen,
				Content:     res.Content,
				ModTime:     res.ModTime,
				Size:        res.Size,
				ContentSame: same,
			})
		}
		return deltas
	}

	if !m.shouldRunWorkspaceIOAsync() {
		defer pw.diskPollBusy.Store(false)
		deltas := runScan()
		if len(deltas) > 0 {
			m.applyCodeTabDiskDeltas(deltas)
		}
		return
	}

	go func() {
		defer pw.diskPollBusy.Store(false)
		deltas := runScan()
		if len(deltas) == 0 {
			return
		}
		m.updateUI(func() {
			m.applyCodeTabDiskDeltas(deltas)
		})
	}()
}

func (m *Module) applyCodeTabDiskDeltas(deltas []codeTabDiskDelta) {
	for _, d := range deltas {
		var tab *codeEditorTab
		for _, t := range m.codeWS.Tabs {
			if t != nil && equalPath(t.Path, d.Path) {
				tab = t
				break
			}
		}
		if tab == nil || tab.LoadGen != d.LoadGen || tab.Loading || tab.Saving {
			continue
		}
		if d.ContentSame {
			tab.ModTime = d.ModTime
			tab.Size = d.Size
			continue
		}
		if !tab.modified() {
			tab.DiskContent = d.Content
			tab.DiskLoaded = true
			tab.ModTime = d.ModTime
			tab.Size = d.Size
			tab.ExternalChanged = false
			tab.ExternalDiskContent = ""
			tab.ExternalModTime = time.Time{}
			tab.ExternalSize = 0
			if tab.OrigBuf != nil {
				tab.OrigBuf.Reset(d.Content)
			}
			if tab.EditBuf != nil {
				tab.EditBuf.Reset(d.Content)
			}
			tab.invalidateCachedText()
			tab.AutoReloadedAt = time.Now()
			m.syncTearOutWindowForTab(tab)
			continue
		}
		if tab.ExternalChanged && tab.ExternalDiskContent == d.Content && tab.ExternalModTime.Equal(d.ModTime) {
			continue
		}
		tab.ExternalChanged = true
		tab.ExternalDiskContent = d.Content
		tab.ExternalModTime = d.ModTime
		tab.ExternalSize = d.Size
	}
}

func (m *Module) applyExternalDiskLatestToTab(tab *codeEditorTab) {
	if tab == nil || !tab.ExternalChanged {
		return
	}
	content := tab.ExternalDiskContent
	tab.DiskContent = content
	tab.DiskLoaded = true
	if !tab.ExternalModTime.IsZero() {
		tab.ModTime = tab.ExternalModTime
	}
	if tab.ExternalSize > 0 || content == "" {
		tab.Size = tab.ExternalSize
	}
	tab.ExternalChanged = false
	tab.ExternalDiskContent = ""
	tab.ExternalModTime = time.Time{}
	tab.ExternalSize = 0
	if tab.OrigBuf != nil {
		tab.OrigBuf.Reset(content)
	}
	if tab.EditBuf != nil {
		tab.EditBuf.Reset(content)
	}
	tab.invalidateCachedText()
	tab.AutoReloadedAt = time.Now()
	m.editorRev.Bump()
	m.modalRev.Bump()
	m.toast(i18n.T("t_codews_ext_toast_applied_disk"), tab.Name, "info")
}

func (m *Module) keepLocalDraftAgainstExternalTab(tab *codeEditorTab) {
	if tab == nil || !tab.ExternalChanged {
		return
	}
	content := tab.ExternalDiskContent
	tab.DiskContent = content
	tab.DiskLoaded = true
	if !tab.ExternalModTime.IsZero() {
		tab.ModTime = tab.ExternalModTime
	}
	tab.Size = tab.ExternalSize
	if tab.OrigBuf != nil {
		tab.OrigBuf.Reset(content)
	}
	tab.invalidateCachedText()
	tab.ExternalChanged = false
	tab.ExternalDiskContent = ""
	tab.ExternalModTime = time.Time{}
	tab.ExternalSize = 0
	m.editorRev.Bump()
	m.modalRev.Bump()
	m.toast(i18n.T("t_codews_ext_toast_kept_draft"), tab.Name, "info")
}

func (m *Module) openExternalDiffModalForTab(tab *codeEditorTab) {
	if tab == nil || !tab.ExternalChanged || tab.EditBuf == nil {
		return
	}
	pw := m.ensureCWSPower()
	oldBuf := editor.NewBuffer(tab.ExternalDiskContent)
	newBuf := editor.NewBuffer(tab.EditBuf.String())
	lang := resolveEditorLanguage(tab.Name, tab.ExternalDiskContent)
	oldBuf.SetLanguage(lang)
	newBuf.SetLanguage(lang)
	split := pw.ExtDiffModal.Split
	if !pw.ExtDiffModal.LayoutSet {
		split = true
	}
	layout := editor.DiffSplit
	if !split {
		layout = editor.DiffUnified
	}
	pw.ExtDiffModal = codeExternalDiffModalState{
		Open:      true,
		TabPath:   tab.Path,
		TabName:   tab.Name,
		Split:     split,
		LayoutSet: pw.ExtDiffModal.LayoutSet,
		OldBuf:    oldBuf,
		NewBuf:    newBuf,
		Diff: &editor.DiffState{
			Old:      oldBuf,
			New:      newBuf,
			Layout:   layout,
			Editable: false,
			Wrap:     tab.SoftWrap,
		},
	}
	m.bumpOverlayVisibility(&m.editorRev)
}

func (m *Module) renderCodeTabExternalConflictBanner(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil || !tab.ExternalChanged {
		return
	}

	ui.Row().Key("cws-ext-conflict-"+tab.Path).Unselectable().Style(style.Padding(6, 10), style.Gap(7), style.Align(style.Center), style.Wrap(true), style.Background(p.WarningSoft), style.BorderColor(p.Warning.Alpha(0.45)), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {

		ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Warning), style.NoShrink(true))

		ui.Text(i18n.T("t_codews_ext_conflict_banner")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.MinWidth(160))
		uikit.RenderPrimaryAction(p, "cws-ext-use-disk", uikit.IconRefresh, i18n.T("t_codews_ext_btn_use_disk"), func() {
			m.applyExternalDiskLatestToTab(tab)
		})

		uikit.RenderPillButton(p, "cws-ext-keep-draft", uikit.IconCheck, i18n.T("t_codews_ext_btn_keep_draft"), false, func() {
			m.keepLocalDraftAgainstExternalTab(tab)
		})

		uikit.RenderPillButton(p, "cws-ext-compare", uikit.IconDiff, i18n.T("t_codews_ext_btn_compare"), false, func() {
			m.openExternalDiffModalForTab(tab)
		})

	})
}

func (m *Module) renderExternalDiffModal(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.ExtDiffModal.Open && m.cwsPower.ExtDiffModal.Diff != nil
	}, func() {
		ui.Overlay(func() {
			pw := m.ensureCWSPower()
			dm := &pw.ExtDiffModal

			back := ui.Box().Key("cws-extdiff-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(41), uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				dm.Open = false
				m.bumpOverlayVisibility(&m.editorRev)
			}))

			safeTop := uikit.OverlaySafeTop(c)
			winSz := c.Size().Peek()
			winW, winH := winSz.Width, winSz.Height
			modalW := m.coreModalWidth(880, 60)
			if winW > 0 && winW-48 < modalW {
				modalW = max(float32(420), winW-48)
			}
			modalH := float32(640)
			if winH > 0 && winH-safeTop-24 < modalH {
				modalH = max(float32(340), winH-safeTop-24)
			}

			ui.Column().Key("cws-extdiff-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(safeTop), style.Right(0), style.Bottom(0), style.Padding(10, 16, 14, 16), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(42), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-extdiff-panel").Selectable().Style(style.Width(modalW), style.MaxWidth(style.Percent(100)), style.Height(modalH), style.MaxHeight(style.Percent(100)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_ext_diff_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					type extDiffHdrKey struct {
						tabName string
						split   bool
						locale  string
					}
					ui.DynamicOn(func() extDiffHdrKey {
						m.modalRev.Track()
						return extDiffHdrKey{tabName: dm.TabName, split: dm.Split, locale: i18n.Active()}
					}, func(hk extDiffHdrKey) {
						ui.Row().Unselectable().Style(style.Padding(10, 16), style.Gap(6), style.Wrap(true), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {

							ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Warning), style.NoShrink(true))
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {

								ui.Text(i18n.T("t_codews_ext_diff_title")+" · "+hk.tabName).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

								ui.Text(i18n.T("t_codews_ext_diff_subtitle")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
							})
							if dm.Diff != nil {
								uikit.RenderDiffHunkNav(dm.Diff, p, "cws-extdiff")
							}
							uikit.RenderToggleChip(p, "cws-extdiff-uni", i18n.T("t_codews_ext_diff_unified"), !hk.split, func() {
								dm.Split = false
								dm.LayoutSet = true
								dm.Diff.Layout = editor.DiffUnified
								m.modalRev.Bump()
							})

							uikit.RenderToggleChip(p, "cws-extdiff-spl", i18n.T("t_codews_ext_diff_split"), hk.split, func() {
								dm.Split = true
								dm.LayoutSet = true
								dm.Diff.Layout = editor.DiffSplit
								m.modalRev.Bump()
							})

							uikit.RenderIconButton(p, "cws-extdiff-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								dm.Open = false
								m.bumpOverlayVisibility(&m.editorRev)
							})

						})
					})

					type extDiffKey struct {
						diff  *editor.DiffState
						split bool
						path  string
					}
					ui.DynamicOn(func() extDiffKey {
						m.modalRev.Track()
						return extDiffKey{diff: dm.Diff, split: dm.Split, path: dm.TabPath}
					}, func(k extDiffKey) {
						if k.diff == nil {
							return
						}
						uikit.RenderDiffWithMinimap(k.diff, p, uikit.DiffMinimapOptions{
							Key:        "cws-extdiff-view-" + k.path,
							FontOffset: -0.5,
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					type extDiffFooterKey struct {
						tabPath    string
						extChanged bool
						locale     string
					}
					ui.DynamicOn(func() extDiffFooterKey {
						m.modalRev.Track()
						_ = m.editorRev.Get()
						extChanged := false
						for _, t := range m.codeWS.Tabs {
							if t != nil && equalPath(t.Path, dm.TabPath) {
								extChanged = t.ExternalChanged
								break
							}
						}
						return extDiffFooterKey{tabPath: dm.TabPath, extChanged: extChanged, locale: i18n.Active()}
					}, func(fk extDiffFooterKey) {
						var targetTab *codeEditorTab
						for _, t := range m.codeWS.Tabs {
							if t != nil && equalPath(t.Path, fk.tabPath) {
								targetTab = t
								break
							}
						}
						ui.Row().Unselectable().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.NoShrink(true)).Children(func() {
							ui.Spacer()
							if targetTab != nil && fk.extChanged {
								uikit.RenderPrimaryAction(p, "cws-extdiff-use", uikit.IconRefresh, i18n.T("t_codews_ext_btn_use_disk"), func() {
									m.applyExternalDiskLatestToTab(targetTab)
									dm.Open = false
									m.bumpOverlayVisibility(&m.editorRev)
								})

								uikit.RenderPillButton(p, "cws-extdiff-keep", uikit.IconCheck, i18n.T("t_codews_ext_btn_keep_draft"), false, func() {
									m.keepLocalDraftAgainstExternalTab(targetTab)
									dm.Open = false
									m.bumpOverlayVisibility(&m.editorRev)
								})

							}
							uikit.RenderPillButton(p, "cws-extdiff-cancel", nil, i18n.T("t_common_close"), false, func() {
								dm.Open = false
								m.bumpOverlayVisibility(&m.editorRev)
							})

						})
					})
				})
			})
		})
	})
}

// =============================================================================
// 3. Inline Editor Find & Replace Bar (Ctrl+F / Ctrl+H)
// =============================================================================

func (m *Module) requestWorkspaceReplaceAll() {
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	if sm.Replacing || strings.TrimSpace(sm.Query) == "" {
		return
	}
	// Cancel any pending debounce timer so stale Hits from prior query/filter can NEVER be used.
	sm.debounceGen++
	if sm.debounceTimer != nil {
		sm.debounceTimer.Stop()
		sm.debounceTimer = nil
	}

	opts := codews.ContentSearchOptions{
		Query:         sm.Query,
		UseRegex:      sm.UseRegex,
		CaseSensitive: sm.CaseSensitive,
		WholeWord:     sm.WholeWord,
		ExtFilter:     sm.ExtFilter,
		ExcludeFilter: sm.ExcludeFilter,
		ScopeDir:      sm.ScopeDir,
	}
	replaceText := sm.ReplaceText
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)

	dirtyOverrides := make(map[string]string)
	for _, t := range m.codeWS.Tabs {
		if t != nil && t.EditBuf != nil && t.modified() {
			dirtyOverrides[codews.PathKey(t.Path)] = t.EditBuf.String()
		}
	}

	wasOpen := sm.Open
	presentConfirm := func(uniquePaths []string, hitCount int, err error) {
		sm.Searching = false
		if wasOpen && !sm.Open {
			return
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			sm.ErrMsg = i18n.Tf("t_codews_search_err_regex", i18n.Args{"err": err.Error()})
			m.modalRev.Bump()
			return
		}
		fileCount := len(uniquePaths)
		if fileCount == 0 || hitCount == 0 {
			sm.Hits = nil
			sm.Truncated = false
			m.modalRev.Bump()
			return
		}
		execReplace := func() {
			m.executeWorkspaceReplaceAllAsync(uniquePaths, opts, replaceText)
		}
		if m.host == nil {
			execReplace()
			return
		}
		m.host.Confirm(host.ConfirmSpec{
			Title: i18n.T("t_codews_search_replace_confirm_title"),
			Message: i18n.Tf("t_codews_search_replace_confirm_msg", i18n.Args{
				"hits":    hitCount,
				"files":   fileCount,
				"query":   opts.Query,
				"replace": replaceText,
			}),
			ConfirmLabel: i18n.T("t_codews_find_btn_replace_all"),
			Danger:       true,
			OnConfirm:    execReplace,
		})
	}

	if !m.shouldRunWorkspaceIOAsync() {
		paths, totalHits, err := codews.CollectWorkspaceReplaceTargets(context.Background(), folders, opts, dirtyOverrides)
		presentConfirm(paths, totalHits, err)
		return
	}

	if sm.cancel != nil {
		sm.cancel()
		sm.cancel = nil
	}
	sm.SearchGen++
	gen := sm.SearchGen
	ctx, cancel := context.WithCancel(context.Background())
	sm.cancel = cancel
	sm.Searching = true
	m.modalRev.Bump()
	go func() {
		paths, totalHits, err := codews.CollectWorkspaceReplaceTargets(ctx, folders, opts, dirtyOverrides)
		m.updateUI(func() {
			if sm.SearchGen != gen || (wasOpen && !sm.Open) || errors.Is(err, context.Canceled) {
				return
			}
			sm.cancel = nil
			presentConfirm(paths, totalHits, err)
		})
	}()
}

func (m *Module) executeWorkspaceReplaceAllAsync(filePaths []string, opts codews.ContentSearchOptions, replaceText string) {
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	if sm.Replacing || strings.TrimSpace(opts.Query) == "" || len(filePaths) == 0 {
		return
	}

	// Open tabs with unsaved in-memory edits are replaced in-memory instead of overwriting disk drafts.
	dirtyTabByKey := make(map[string]*codeEditorTab)
	skipDisk := make(map[string]bool)
	for _, t := range m.codeWS.Tabs {
		if t != nil && t.EditBuf != nil && t.modified() {
			k := codews.PathKey(t.Path)
			dirtyTabByKey[k] = t
			skipDisk[k] = true
		}
	}

	applyInMemoryAndRefresh := func(diskRes codews.WorkspaceReplaceResult, err error) {
		sm.Replacing = false
		if err != nil {
			sm.ErrMsg = i18n.Tf("t_codews_search_err_regex", i18n.Args{"err": err.Error()})
			m.modalRev.Bump()
			return
		}
		memFiles := 0
		memCount := 0
		for _, p := range filePaths {
			if tab, ok := dirtyTabByKey[codews.PathKey(p)]; ok && tab != nil && tab.EditBuf != nil {
				cur := tab.EditBuf.String()
				updated, n, rerr := codews.ReplaceInText(cur, opts, replaceText)
				if rerr == nil && n > 0 && updated != cur {
					tab.EditBuf.Edit(editor.Edit{Start: 0, End: len(cur), Text: updated})
					tab.invalidateCachedText()
					memFiles++
					memCount += n
				}
			}
		}
		// Hot-sync clean open tabs whose disk files were modified.
		modSet := make(map[string]bool, len(diskRes.ModifiedPaths))
		for _, mp := range diskRes.ModifiedPaths {
			modSet[codews.PathKey(mp)] = true
		}
		for _, t := range m.codeWS.Tabs {
			if t == nil || t.modified() {
				continue
			}
			if modSet[codews.PathKey(t.Path)] {
				m.reloadCodeTab(t)
			}
		}
		totalFiles := diskRes.FilesModified + memFiles
		totalReps := diskRes.TotalReplacements + memCount
		if len(diskRes.Errors) > 0 {
			sm.ErrMsg = strings.Join(diskRes.Errors[:min(3, len(diskRes.Errors))], "; ")
		} else {
			sm.ErrMsg = ""
		}
		m.toast(
			i18n.Tf("t_codews_search_replaced_toast", i18n.Args{"count": totalReps, "files": totalFiles}),
			opts.Query,
			"success",
		)
		m.editorRev.Bump()
		m.runWorkspaceContentSearchAsync()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		res, err := codews.ReplaceWorkspaceFiles(context.Background(), filePaths, opts, replaceText, skipDisk)
		applyInMemoryAndRefresh(res, err)
		return
	}

	sm.Replacing = true
	m.modalRev.Bump()
	go func() {
		res, err := codews.ReplaceWorkspaceFiles(context.Background(), filePaths, opts, replaceText, skipDisk)
		m.updateUI(func() {
			applyInMemoryAndRefresh(res, err)
		})
	}()
}

// OpenCodeEditorFindBar opens the inline find/replace bar for the active code tab (Ctrl+F).
func (m *Module) OpenCodeEditorFindBar() {
	m.openCodeEditorFindBarWith(false)
}

// OpenCodeEditorReplaceBar opens the inline find/replace bar with the replace row expanded (Ctrl+H).
func (m *Module) OpenCodeEditorReplaceBar() {
	m.openCodeEditorFindBarWith(true)
}

func (m *Module) findBarEditorState(tab *codeEditorTab) *editor.State {
	if tab == nil {
		return nil
	}
	if m.cwsPower != nil && m.cwsPower.FindBar.TargetSecondary {
		if st := m.ensureTabSecondaryState(tab); st != nil {
			return st
		}
	}
	return tab.State
}

func (m *Module) openCodeEditorFindBarWith(showReplace bool) {
	tab, isSecondary := m.focusedCodeTabWithPane()
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := tab.State
	if isSecondary {
		st = m.ensureTabSecondaryState(tab)
	}
	if st == nil {
		return
	}
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	sameTarget := fb.Open && equalPath(fb.TabPath, tab.Path) && fb.TargetSecondary == isSecondary
	if !sameTarget {
		// Never leak previous tab's InSelection byte range across files or panes.
		fb.InSelection = false
		fb.ScopeStart = 0
		fb.ScopeEnd = 0
	}
	fb.Open = true
	if showReplace {
		fb.ShowReplace = true
	}
	fb.TabPath = tab.Path
	fb.TargetSecondary = isSecondary
	seeded := false
	selSnap := ui.Untrack(func() struct {
		txt string
		sel editor.Selection
	} {
		return struct {
			txt string
			sel editor.Selection
		}{txt: st.SelectedText(), sel: st.Selection()}
	})
	selText, selRange := selSnap.txt, selSnap.sel
	s0, s1 := min(selRange.Anchor, selRange.Head), max(selRange.Anchor, selRange.Head)
	if selText != "" && len(selText) <= 120 && !strings.ContainsAny(selText, "\r\n") {
		if fb.Query != selText {
			fb.Query = selText
			seeded = true
		}
	} else if s1 > s0 && strings.ContainsAny(selText, "\r\n") {
		fb.ScopeStart, fb.ScopeEnd = s0, s1
		fb.InSelection = true
	}
	if sameTarget && fb.QueryInput != nil && fb.QueryInput.Valid() {
		if showReplace && fb.ReplaceInput != nil && fb.ReplaceInput.Valid() && !seeded && fb.Query != "" {
			uikit.FocusAndSelectAllInput(fb.ReplaceInput)
		} else if seeded {
			uikit.ReplaceAndSelectAllInput(fb.QueryInput, fb.Query)
		} else {
			uikit.FocusAndSelectAllInput(fb.QueryInput)
		}
	}
	m.editorRev.Bump()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.editor.find", "workspace", nil)
}

func (m *Module) cancelCodeTabFindDebounce() {
	if m.cwsPower == nil {
		return
	}
	pw := m.cwsPower
	pw.findSearchGen.Add(1)
	pw.findDebounceMu.Lock()
	if pw.findDebounceTimer != nil {
		pw.findDebounceTimer.Stop()
		pw.findDebounceTimer = nil
	}
	pw.findDebounceMu.Unlock()
}

func (m *Module) closeCodeEditorFindBar() {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	if !fb.Open {
		return
	}
	m.cancelCodeTabFindDebounce()
	wasSecondary := fb.TargetSecondary
	fb.Open = false
	fb.InSelection = false
	fb.ScopeStart = 0
	fb.ScopeEnd = 0
	fb.TargetSecondary = false
	for _, t := range m.codeWS.Tabs {
		if t == nil {
			continue
		}
		if t.State != nil && len(t.State.TextBackgrounds) > 0 {
			t.State.TextBackgrounds = nil
		}
		if t.SecondaryState != nil && len(t.SecondaryState.TextBackgrounds) > 0 {
			t.SecondaryState.TextBackgrounds = nil
		}
	}
	fb.cachedPath = ""
	fb.matches = nil
	fb.MatchesTruncated = false
	fb.Searching = false
	fb.RegexErr = ""
	if wasSecondary {
		if sec := m.secondarySplitTab(); sec != nil && sec.SecondaryEditorHandle.Valid() {
			sec.SecondaryEditorHandle.Focus()
		}
	} else if tab := m.activeCodeTab(); tab != nil && tab.EditorHandle.Valid() {
		tab.EditorHandle.Focus()
	}
	m.editorRev.Bump()
}

func isPureASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func asciiEqualFoldLowerNeedle(segment string, lowerNeedle []byte) bool {
	if len(segment) != len(lowerNeedle) {
		return false
	}
	for i := 0; i < len(lowerNeedle); i++ {
		c := segment[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerNeedle[i] {
			return false
		}
	}
	return true
}

func canonicalFoldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if r >= 'a' && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	minR := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		if next < minR {
			minR = next
		}
	}
	return minR
}

func findAllASCIIFoldKMP(
	text, sub string,
	lowerNeedle []byte,
	scopeStart, startPos int,
	wholeWord bool,
	maxMatches int,
	isCanceled func() bool,
	out [][2]int,
) ([][2]int, bool, bool) {
	m := len(lowerNeedle)
	lps := make([]int, m)
	for i, l := 1, 0; i < m; {
		if lowerNeedle[i] == lowerNeedle[l] {
			l++
			lps[i] = l
			i++
		} else if l > 0 {
			l = lps[l-1]
		} else {
			i++
		}
	}
	n := len(sub)
	for i, j := startPos, 0; i < n; i++ {
		if (i&0x3ff) == 0 && isCanceled != nil && isCanceled() {
			return nil, false, true
		}
		b := asciiLowerByte(sub[i])
		for j > 0 && b != lowerNeedle[j] {
			j = lps[j-1]
		}
		if b == lowerNeedle[j] {
			j++
			if j == m {
				s := scopeStart + i - m + 1
				e := scopeStart + i + 1
				if !wholeWord || isEditorWholeWordRange(text, s, e) {
					if maxMatches > 0 && len(out) >= maxMatches {
						return out, true, false
					}
					out = append(out, [2]int{s, e})
					j = 0
				} else {
					j = lps[j-1]
				}
			}
		}
	}
	return out, false, false
}

// findAllASCIIFoldMatches performs a strictly O(N) single-pass case-insensitive ASCII search.
// Both lowercase and uppercase first-byte cursors advance monotonically without ever rescanning
// previously searched text, and degenerate multi-byte inputs automatically switch to linear KMP.
func findAllASCIIFoldMatches(
	text, query string,
	scopeStart, scopeEnd int,
	wholeWord bool,
	maxMatches int,
	isCanceled func() bool,
) ([][2]int, bool, bool) {
	sub := text[scopeStart:scopeEnd]
	n := len(sub)
	qLen := len(query)
	if qLen == 0 || qLen > n {
		return nil, false, false
	}

	var stackNeedle [64]byte
	var lowerNeedle []byte
	if qLen <= len(stackNeedle) {
		lowerNeedle = stackNeedle[:qLen]
	} else {
		lowerNeedle = make([]byte, qLen)
	}
	for i := 0; i < qLen; i++ {
		lowerNeedle[i] = asciiLowerByte(query[i])
	}

	lowerFirst := lowerNeedle[0]
	upperFirst := lowerFirst
	if lowerFirst >= 'a' && lowerFirst <= 'z' {
		upperFirst = lowerFirst - ('a' - 'A')
	}

	var out [][2]int
	maxStart := n - qLen
	steps := 0

	// Lightweight prefix sampling to pre-size result slice and eliminate growslice copies
	// on dense matches while keeping 0 allocations for zero-match queries.
	estimateSingleCap := func() int {
		sampleLen := min(n, 256)
		hits := 0
		if lowerFirst == upperFirst {
			for i := 0; i < sampleLen; i++ {
				if sub[i] == lowerFirst {
					hits++
				}
			}
		} else {
			for i := 0; i < sampleLen; i++ {
				if b := sub[i]; b == lowerFirst || b == upperFirst {
					hits++
				}
			}
		}
		if hits == 0 {
			return 0
		}
		est := (hits*n)/sampleLen + 64
		if est > n {
			est = n
		}
		if maxMatches > 0 && est > maxMatches {
			est = maxMatches
		}
		return est
	}

	if qLen == 1 {
		if capHint := estimateSingleCap(); capHint > 0 {
			out = make([][2]int, 0, capHint)
		}
		if lowerFirst == upperFirst {
			for pos := 0; pos <= maxStart; {
				steps++
				if (steps&0x3ff) == 0 && isCanceled != nil && isCanceled() {
					return nil, false, true
				}
				var idx int
				if sub[pos] == lowerFirst {
					idx = pos
				} else {
					rel := strings.IndexByte(sub[pos:], lowerFirst)
					if rel < 0 {
						break
					}
					idx = pos + rel
				}
				s, e := scopeStart+idx, scopeStart+idx+1
				if !wholeWord || isEditorWholeWordRange(text, s, e) {
					if maxMatches > 0 && len(out) >= maxMatches {
						return out, true, false
					}
					out = append(out, [2]int{s, e})
				}
				pos = idx + 1
			}
			return out, false, false
		}
		if !wholeWord && isCanceled == nil && maxMatches == 0 {
			nextLo, nextHi := -2, -2
			for pos := 0; pos <= maxStart; {
				if b := sub[pos]; b == lowerFirst || b == upperFirst {
					out = append(out, [2]int{scopeStart + pos, scopeStart + pos + 1})
					pos++
					continue
				}
				if nextLo != -1 && nextLo < pos {
					rel := strings.IndexByte(sub[pos:], lowerFirst)
					if rel < 0 {
						nextLo = -1
					} else {
						nextLo = pos + rel
					}
				}
				if nextHi != -1 && nextHi < pos {
					rel := strings.IndexByte(sub[pos:], upperFirst)
					if rel < 0 {
						nextHi = -1
					} else {
						nextHi = pos + rel
					}
				}
				var idx int
				switch {
				case nextLo < 0 && nextHi < 0:
					return out, false, false
				case nextLo < 0:
					idx = nextHi
				case nextHi < 0:
					idx = nextLo
				case nextLo < nextHi:
					idx = nextLo
				default:
					idx = nextHi
				}
				out = append(out, [2]int{scopeStart + idx, scopeStart + idx + 1})
				pos = idx + 1
			}
			return out, false, false
		}
		nextLo, nextHi := -2, -2
		for pos := 0; pos <= maxStart; {
			steps++
			if (steps&0x3ff) == 0 && isCanceled != nil && isCanceled() {
				return nil, false, true
			}
			var idx int
			if b := sub[pos]; b == lowerFirst || b == upperFirst {
				idx = pos
			} else {
				if nextLo != -1 && nextLo < pos {
					rel := strings.IndexByte(sub[pos:], lowerFirst)
					if rel < 0 {
						nextLo = -1
					} else {
						nextLo = pos + rel
					}
				}
				if nextHi != -1 && nextHi < pos {
					rel := strings.IndexByte(sub[pos:], upperFirst)
					if rel < 0 {
						nextHi = -1
					} else {
						nextHi = pos + rel
					}
				}
				switch {
				case nextLo < 0 && nextHi < 0:
					return out, false, false
				case nextLo < 0:
					idx = nextHi
				case nextHi < 0:
					idx = nextLo
				case nextLo < nextHi:
					idx = nextLo
				default:
					idx = nextHi
				}
			}
			s, e := scopeStart+idx, scopeStart+idx+1
			if !wholeWord || isEditorWholeWordRange(text, s, e) {
				if maxMatches > 0 && len(out) >= maxMatches {
					return out, true, false
				}
				out = append(out, [2]int{s, e})
			}
			pos = idx + 1
		}
		return out, false, false
	}

	// Multi-byte ASCII query: persistent non-backtracking first-byte cursors + O(1) tail/mid probes,
	// with automatic fallback to linear KMP if comparison budget indicates adversarial periodic input.
	lastIdx := qLen - 1
	lastByte := lowerNeedle[lastIdx]
	midIdx := qLen / 2
	for k := 1; k < lastIdx; k++ {
		if lowerNeedle[k] != lowerFirst && lowerNeedle[k] != lastByte {
			midIdx = k
			break
		}
	}
	midByte := lowerNeedle[midIdx]
	compBudget := n * 4
	compWork := 0

	nextLo, nextHi := -2, -2
	for pos := 0; pos <= maxStart; {
		steps++
		if (steps&0x3ff) == 0 && isCanceled != nil && isCanceled() {
			return nil, false, true
		}
		var idx int
		if lowerFirst == upperFirst {
			if sub[pos] == lowerFirst {
				idx = pos
			} else {
				rel := strings.IndexByte(sub[pos:maxStart+1], lowerFirst)
				if rel < 0 {
					break
				}
				idx = pos + rel
			}
		} else {
			if b := sub[pos]; b == lowerFirst || b == upperFirst {
				idx = pos
			} else {
				if nextLo != -1 && nextLo < pos {
					rel := strings.IndexByte(sub[pos:maxStart+1], lowerFirst)
					if rel < 0 {
						nextLo = -1
					} else {
						nextLo = pos + rel
					}
				}
				if nextHi != -1 && nextHi < pos {
					rel := strings.IndexByte(sub[pos:maxStart+1], upperFirst)
					if rel < 0 {
						nextHi = -1
					} else {
						nextHi = pos + rel
					}
				}
				switch {
				case nextLo < 0 && nextHi < 0:
					return out, false, false
				case nextLo < 0:
					idx = nextHi
				case nextHi < 0:
					idx = nextLo
				case nextLo < nextHi:
					idx = nextLo
				default:
					idx = nextHi
				}
			}
		}

		matched := false
		if asciiLowerByte(sub[idx+lastIdx]) == lastByte &&
			(qLen <= 2 || asciiLowerByte(sub[idx+midIdx]) == midByte) {
			compWork += qLen
			if qLen <= 2 || asciiEqualFoldLowerNeedle(sub[idx+1:idx+lastIdx], lowerNeedle[1:lastIdx]) {
				matched = true
			} else if compWork > compBudget {
				return findAllASCIIFoldKMP(text, sub, lowerNeedle, scopeStart, idx+1, wholeWord, maxMatches, isCanceled, out)
			}
		}
		if matched {
			s, e := scopeStart+idx, scopeStart+idx+qLen
			if !wholeWord || isEditorWholeWordRange(text, s, e) {
				if maxMatches > 0 && len(out) >= maxMatches {
					return out, true, false
				}
				out = append(out, [2]int{s, e})
				pos = idx + qLen
				continue
			}
		}
		pos = idx + 1
	}
	return out, false, false
}

// findAllUnicodeFoldMatches performs a strictly O(N+M) streaming KMP search over canonical
// Unicode simple-case-folded runes while tracking exact original UTF-8 byte boundaries.
func findAllUnicodeFoldMatches(
	text, query string,
	scopeStart, scopeEnd int,
	wholeWord bool,
	maxMatches int,
	isCanceled func() bool,
) ([][2]int, bool, bool) {
	qRunes := make([]rune, 0, len(query))
	for _, r := range query {
		qRunes = append(qRunes, canonicalFoldRune(r))
	}
	m := len(qRunes)
	if m == 0 {
		return nil, false, false
	}

	lps := make([]int, m)
	for i, l := 1, 0; i < m; {
		if qRunes[i] == qRunes[l] {
			l++
			lps[i] = l
			i++
		} else if l > 0 {
			l = lps[l-1]
		} else {
			i++
		}
	}

	sub := text[scopeStart:scopeEnd]
	recentStarts := make([]int, m)
	var out [][2]int
	runeCount := 0
	j := 0

	for bytePos := 0; bytePos < len(sub); {
		if (runeCount&0x3ff) == 0 && isCanceled != nil && isCanceled() {
			return nil, false, true
		}
		var r rune
		var w int
		if b := sub[bytePos]; b < utf8.RuneSelf {
			r = rune(b)
			w = 1
		} else {
			r, w = utf8.DecodeRuneInString(sub[bytePos:])
		}
		recentStarts[runeCount%m] = bytePos
		runeCount++

		fr := canonicalFoldRune(r)
		for j > 0 && fr != qRunes[j] {
			j = lps[j-1]
		}
		if fr == qRunes[j] {
			j++
			if j == m {
				startOff := scopeStart + recentStarts[(runeCount-m)%m]
				endOff := scopeStart + bytePos + w
				if !wholeWord || isEditorWholeWordRange(text, startOff, endOff) {
					if maxMatches > 0 && len(out) >= maxMatches {
						return out, true, false
					}
					out = append(out, [2]int{startOff, endOff})
					j = 0
				} else {
					j = lps[j-1]
				}
			}
		}
		bytePos += w
	}
	return out, false, false
}

func isEditorWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isEditorWholeWordRange(text string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		if isEditorWordRune(r) {
			return false
		}
	}
	if end < len(text) {
		r, _ := utf8.DecodeRuneInString(text[end:])
		if isEditorWordRune(r) {
			return false
		}
	}
	return true
}

func findAllBufferByteMatches(text, query string, caseSensitive bool) [][2]int {
	matches, _, _ := findAllBufferByteMatchesAdvanced(text, query, caseSensitive, false, false, 0, len(text))
	return matches
}

func findAllBufferByteMatchesAdvanced(
	text, query string,
	caseSensitive, wholeWord, useRegex bool,
	scopeStart, scopeEnd int,
) ([][2]int, *regexp.Regexp, error) {
	matches, _, re, _, err := findAllBufferByteMatchesBounded(text, query, caseSensitive, wholeWord, useRegex, scopeStart, scopeEnd, 0, nil)
	return matches, re, err
}

func findAllBufferByteMatchesBounded(
	text, query string,
	caseSensitive, wholeWord, useRegex bool,
	scopeStart, scopeEnd int,
	maxMatches int,
	isCanceled func() bool,
) ([][2]int, bool, *regexp.Regexp, bool, error) {
	if text == "" || query == "" {
		return nil, false, nil, false, nil
	}
	if scopeStart < 0 {
		scopeStart = 0
	}
	if scopeEnd < 0 || scopeEnd > len(text) {
		scopeEnd = len(text)
	}
	if scopeStart >= scopeEnd {
		return nil, false, nil, false, nil
	}
	if isCanceled != nil && isCanceled() {
		return nil, false, nil, true, nil
	}
	if useRegex {
		expr := query
		if !caseSensitive {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile("(?m)" + expr)
		if err != nil {
			return nil, false, nil, false, err
		}
		regexLimit := -1
		if maxMatches > 0 && !wholeWord {
			regexLimit = maxMatches + 1
		}
		raw := re.FindAllStringIndex(text[scopeStart:scopeEnd], regexLimit)
		if isCanceled != nil && isCanceled() {
			return nil, false, re, true, nil
		}
		if len(raw) == 0 {
			return nil, false, re, false, nil
		}
		capHint := len(raw)
		if maxMatches > 0 && capHint > maxMatches {
			capHint = maxMatches
		}
		out := make([][2]int, 0, capHint)
		truncated := false
		for i, pair := range raw {
			if (i&0x3ff) == 0 && isCanceled != nil && isCanceled() {
				return nil, false, re, true, nil
			}
			if len(pair) == 2 && pair[1] >= pair[0] {
				s, e := scopeStart+pair[0], scopeStart+pair[1]
				if wholeWord && e > s && !isEditorWholeWordRange(text, s, e) {
					continue
				}
				if maxMatches > 0 && len(out) >= maxMatches {
					truncated = true
					break
				}
				out = append(out, [2]int{s, e})
			}
		}
		return out, truncated, re, false, nil
	}

	sub := text[scopeStart:scopeEnd]
	if caseSensitive {
		qLen := len(query)
		if qLen > len(sub) {
			return nil, false, nil, false, nil
		}
		var out [][2]int
		steps := 0
		for pos := 0; pos <= len(sub)-qLen; {
			steps++
			if (steps&0x3ff) == 0 && isCanceled != nil && isCanceled() {
				return nil, false, nil, true, nil
			}
			rel := strings.Index(sub[pos:], query)
			if rel < 0 {
				break
			}
			idx := pos + rel
			s, e := scopeStart+idx, scopeStart+idx+qLen
			if !wholeWord || isEditorWholeWordRange(text, s, e) {
				if maxMatches > 0 && len(out) >= maxMatches {
					return out, true, nil, false, nil
				}
				out = append(out, [2]int{s, e})
			}
			pos = idx + qLen
		}
		return out, false, nil, false, nil
	}
	if isPureASCIIString(query) {
		if len(query) > len(sub) {
			return nil, false, nil, false, nil
		}
		out, truncated, canceled := findAllASCIIFoldMatches(text, query, scopeStart, scopeEnd, wholeWord, maxMatches, isCanceled)
		return out, truncated, nil, canceled, nil
	}
	out, truncated, canceled := findAllUnicodeFoldMatches(text, query, scopeStart, scopeEnd, wholeWord, maxMatches, isCanceled)
	return out, truncated, nil, canceled, nil
}

func (m *Module) applyCodeTabFindResult(
	p uikit.Palette,
	tab *codeEditorTab,
	matches [][2]int,
	truncated bool,
	re *regexp.Regexp,
	err error,
) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	st := m.findBarEditorState(tab)
	fb.Searching = false
	if err != nil {
		fb.RegexErr = err.Error()
		fb.compiledRe = nil
		fb.matches = nil
		fb.MatchesTruncated = false
		fb.currentIdx = 0
	} else {
		fb.RegexErr = ""
		fb.compiledRe = re
		fb.matches = matches
		fb.MatchesTruncated = truncated
		if len(fb.matches) == 0 {
			fb.currentIdx = 0
		} else if fb.currentIdx < 0 || fb.currentIdx >= len(fb.matches) {
			curOff := 0
			if st != nil {
				curOff = ui.Untrack(func() int { return st.Cursor() })
			}
			fb.currentIdx = 0
			for i, match := range fb.matches {
				if match[0] >= curOff {
					fb.currentIdx = i
					break
				}
			}
		}
	}
	m.applyCodeTabFindHighlights(p, tab)
}

func (m *Module) syncCodeTabFindMatches(p uikit.Palette, tab *codeEditorTab, forceHighlights bool) {
	m.syncCodeTabFindMatchesInternal(p, tab, forceHighlights, false)
}

func (m *Module) syncCodeTabFindMatchesInternal(p uikit.Palette, tab *codeEditorTab, forceHighlights, forceResolvePending bool) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	if tab == nil || tab.EditBuf == nil {
		return
	}
	st := m.findBarEditorState(tab)
	if st == nil {
		return
	}
	if fb.TabPath != "" && !equalPath(fb.TabPath, tab.Path) {
		// Tab changed while FindBar remained open: clear previous tab's selection scope.
		fb.InSelection = false
		fb.ScopeStart = 0
		fb.ScopeEnd = 0
		fb.TabPath = tab.Path
	}
	ver := tab.EditBuf.Version()
	changed := fb.cachedPath != tab.Path ||
		fb.cachedBufVer != ver ||
		fb.cachedQuery != fb.Query ||
		fb.cachedCase != fb.CaseSensitive ||
		fb.cachedWholeWord != fb.WholeWord ||
		fb.cachedUseRegex != fb.UseRegex ||
		fb.cachedInSel != fb.InSelection ||
		fb.cachedScopeStart != fb.ScopeStart ||
		fb.cachedScopeEnd != fb.ScopeEnd
	if changed || (forceResolvePending && fb.Searching) {
		m.cancelCodeTabFindDebounce()
		fb.cachedPath = tab.Path
		fb.cachedBufVer = ver
		fb.cachedQuery = fb.Query
		fb.cachedCase = fb.CaseSensitive
		fb.cachedWholeWord = fb.WholeWord
		fb.cachedUseRegex = fb.UseRegex
		fb.cachedInSel = fb.InSelection
		fb.cachedScopeStart = fb.ScopeStart
		fb.cachedScopeEnd = fb.ScopeEnd
		fb.RegexErr = ""
		fb.compiledRe = nil
		fb.MatchesTruncated = false
		fb.Searching = false
		if fb.Query == "" {
			fb.matches = nil
			fb.currentIdx = 0
		} else {
			full := tab.EditBuf.String()
			s0, s1 := 0, len(full)
			if fb.InSelection {
				s0 = max(0, min(fb.ScopeStart, len(full)))
				s1 = max(s0, min(fb.ScopeEnd, len(full)))
			}
			matches, truncated, re, _, err := findAllBufferByteMatchesBounded(
				full, fb.Query, fb.CaseSensitive, fb.WholeWord, fb.UseRegex, s0, s1, maxEditorFindMatches, nil,
			)
			m.applyCodeTabFindResult(p, tab, matches, truncated, re, err)
			return
		}
		forceHighlights = true
	}
	if forceHighlights {
		m.applyCodeTabFindHighlights(p, tab)
	}
}

// scheduleCodeTabFindMatches handles live FindBar input changes: small non-regex buffers run
// immediately in sub-millisecond O(N) time; large buffers (>64 KiB) or regex queries debounce
// and scan off the UI thread with generation-based stale-query cancellation.
func (m *Module) scheduleCodeTabFindMatches(p uikit.Palette, tab *codeEditorTab, findRev *ui.Signal[uint64]) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	if fb.Query == "" || !m.shouldRunWorkspaceIOAsync() || (!fb.UseRegex && tab.EditBuf.Len() <= editorFindAsyncThreshold) {
		m.syncCodeTabFindMatches(p, tab, false)
		if findRev != nil {
			findRev.Set(findRev.Peek() + 1)
		}
		return
	}

	gen := pw.findSearchGen.Add(1)
	ver := tab.EditBuf.Version()
	tabPath := tab.Path
	query := fb.Query
	caseSens := fb.CaseSensitive
	wholeWord := fb.WholeWord
	useRegex := fb.UseRegex
	inSel := fb.InSelection
	scopeStart := fb.ScopeStart
	scopeEnd := fb.ScopeEnd

	fb.cachedPath = tabPath
	fb.cachedBufVer = ver
	fb.cachedQuery = query
	fb.cachedCase = caseSens
	fb.cachedWholeWord = wholeWord
	fb.cachedUseRegex = useRegex
	fb.cachedInSel = inSel
	fb.cachedScopeStart = scopeStart
	fb.cachedScopeEnd = scopeEnd
	fb.Searching = true
	fb.RegexErr = ""
	if findRev != nil {
		findRev.Set(findRev.Peek() + 1)
	}

	pw.findDebounceMu.Lock()
	if pw.findDebounceTimer != nil {
		pw.findDebounceTimer.Stop()
	}
	pw.findDebounceTimer = time.AfterFunc(editorFindDebounce, func() {
		m.updateUI(func() {
			if m.quitting || pw.findSearchGen.Load() != gen {
				return
			}
			if !fb.Open || tab.EditBuf == nil || tab.EditBuf.Version() != ver || !equalPath(tab.Path, tabPath) {
				return
			}
			full := tab.EditBuf.String()
			s0, s1 := 0, len(full)
			if inSel {
				s0 = max(0, min(scopeStart, len(full)))
				s1 = max(s0, min(scopeEnd, len(full)))
			}
			go func() {
				matches, truncated, re, canceled, err := findAllBufferByteMatchesBounded(
					full, query, caseSens, wholeWord, useRegex, s0, s1, maxEditorFindMatches,
					func() bool { return m.quittingAtomic.Load() || pw.findSearchGen.Load() != gen },
				)
				if canceled {
					return
				}
				m.updateUI(func() {
					if m.quitting || pw.findSearchGen.Load() != gen {
						return
					}
					if !fb.Open || tab.EditBuf == nil || tab.EditBuf.Version() != ver || !equalPath(tab.Path, tabPath) {
						return
					}
					m.applyCodeTabFindResult(p, tab, matches, truncated, re, err)
					if findRev != nil {
						findRev.Set(findRev.Peek() + 1)
					}
				})
			}()
		})
	})
	pw.findDebounceMu.Unlock()
}

func (m *Module) applyCodeTabFindHighlights(p uikit.Palette, tab *codeEditorTab) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	st := m.findBarEditorState(tab)
	if st == nil {
		return
	}
	if len(fb.matches) == 0 {
		st.TextBackgrounds = nil
		return
	}
	limit := len(fb.matches)
	if limit > maxEditorFindHighlights {
		limit = maxEditorFindHighlights
	}
	bgs := make([]editor.TextBackground, 0, limit+1)
	activeAdded := false
	for i := 0; i < limit; i++ {
		match := fb.matches[i]
		if match[1] <= match[0] {
			continue
		}
		col := p.Accent.Alpha(0.22)
		if i == fb.currentIdx {
			col = p.Warning.Alpha(0.45)
			activeAdded = true
		}
		bgs = append(bgs, editor.TextBackground{Start: match[0], End: match[1], Color: col})
	}
	if !activeAdded && fb.currentIdx >= 0 && fb.currentIdx < len(fb.matches) {
		match := fb.matches[fb.currentIdx]
		if match[1] > match[0] {
			bgs = append(bgs, editor.TextBackground{Start: match[0], End: match[1], Color: p.Warning.Alpha(0.45)})
		}
	}
	st.TextBackgrounds = bgs
}

func (m *Module) stepCodeTabFindMatch(p uikit.Palette, tab *codeEditorTab, delta int) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	m.syncCodeTabFindMatchesInternal(p, tab, false, true)
	st := m.findBarEditorState(tab)
	if len(fb.matches) == 0 || tab == nil || st == nil || tab.EditBuf == nil {
		return
	}
	n := len(fb.matches)
	fb.currentIdx = (fb.currentIdx + delta%n + n) % n
	match := fb.matches[fb.currentIdx]
	st.GoTo(tab.EditBuf.Pos(match[0]))
	st.Select(match[0], match[1])
	m.applyCodeTabFindHighlights(p, tab)
}

func expandFindBarReplacement(fb *codeEditorFindBarState, fullText string, match [2]int) string {
	if !fb.UseRegex || fb.compiledRe == nil || match[0] < 0 || match[1] > len(fullText) || match[1] < match[0] {
		return fb.ReplaceText
	}
	seg := fullText[match[0]:match[1]]
	sub := fb.compiledRe.FindStringSubmatchIndex(seg)
	if len(sub) < 2 {
		return fb.ReplaceText
	}
	return string(fb.compiledRe.ExpandString(nil, fb.ReplaceText, seg, sub))
}

func (m *Module) replaceCurrentCodeTabMatch(p uikit.Palette, tab *codeEditorTab) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	m.syncCodeTabFindMatchesInternal(p, tab, false, true)
	st := m.findBarEditorState(tab)
	if len(fb.matches) == 0 || tab == nil || tab.EditBuf == nil || st == nil {
		return
	}
	if fb.currentIdx < 0 || fb.currentIdx >= len(fb.matches) {
		fb.currentIdx = 0
	}
	match := fb.matches[fb.currentIdx]
	rep := fb.ReplaceText
	if fb.UseRegex && fb.compiledRe != nil {
		rep = expandFindBarReplacement(fb, tab.EditBuf.String(), match)
	}
	delta := len(rep) - (match[1] - match[0])
	tab.EditBuf.Edit(editor.Edit{Start: match[0], End: match[1], Text: rep})
	if fb.InSelection && fb.ScopeEnd >= match[1] {
		fb.ScopeEnd = max(fb.ScopeStart, fb.ScopeEnd+delta)
	}
	m.syncCodeTabFindMatches(p, tab, true)
	if len(fb.matches) > 0 {
		if fb.currentIdx >= len(fb.matches) {
			fb.currentIdx = 0
		}
		nextM := fb.matches[fb.currentIdx]
		st.GoTo(tab.EditBuf.Pos(nextM[0]))
		st.Select(nextM[0], nextM[1])
		m.applyCodeTabFindHighlights(p, tab)
	}
}

func (m *Module) replaceAllCodeTabMatches(p uikit.Palette, tab *codeEditorTab) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	m.syncCodeTabFindMatchesInternal(p, tab, false, true)
	if len(fb.matches) == 0 || tab == nil || tab.EditBuf == nil {
		return
	}
	matches := fb.matches
	fullText := ""
	if fb.MatchesTruncated {
		fullText = tab.EditBuf.String()
		s0, s1 := 0, len(fullText)
		if fb.InSelection {
			s0 = max(0, min(fb.ScopeStart, len(fullText)))
			s1 = max(s0, min(fb.ScopeEnd, len(fullText)))
		}
		allMatches, re, err := findAllBufferByteMatchesAdvanced(fullText, fb.Query, fb.CaseSensitive, fb.WholeWord, fb.UseRegex, s0, s1)
		if err != nil || len(allMatches) == 0 {
			return
		}
		matches = allMatches
		if re != nil {
			fb.compiledRe = re
		}
	}
	count := len(matches)
	edits := make([]editor.Edit, count)
	if fullText == "" && fb.UseRegex && fb.compiledRe != nil {
		fullText = tab.EditBuf.String()
	}
	totalDelta := 0
	for i, match := range matches {
		rep := fb.ReplaceText
		if fullText != "" {
			rep = expandFindBarReplacement(fb, fullText, match)
		}
		totalDelta += len(rep) - (match[1] - match[0])
		edits[i] = editor.Edit{Start: match[0], End: match[1], Text: rep}
	}
	tab.EditBuf.Edit(edits...)
	if fb.InSelection && fb.ScopeEnd > fb.ScopeStart {
		fb.ScopeEnd = max(fb.ScopeStart, fb.ScopeEnd+totalDelta)
	}
	m.syncCodeTabFindMatches(p, tab, true)
	m.toast(i18n.Tf("t_codews_find_toast_replaced_all", i18n.Args{"count": count}), tab.Name, "success")
}

func (m *Module) renderCodeTabFindReplaceBar(p uikit.Palette, tab *codeEditorTab) {
	m.renderCodeTabFindReplaceBarForPane(p, tab, false)
}

func (m *Module) renderCodeTabFindReplaceBarForPane(p uikit.Palette, tab *codeEditorTab, secondary bool) {
	ui.Show(func() bool {
		m.editorRev.Track()
		if m.cwsPower == nil || !m.cwsPower.FindBar.Open || tab == nil || tab.EditBuf == nil {
			return false
		}
		if m.cwsPower.FindBar.TargetSecondary != secondary {
			return false
		}
		if secondary {
			return m.ensureTabSecondaryState(tab) != nil
		}
		return tab.State != nil
	}, func() {
		fb := &m.cwsPower.FindBar
		if !equalPath(fb.TabPath, tab.Path) {
			fb.InSelection = false
			fb.ScopeStart = 0
			fb.ScopeEnd = 0
			fb.TabPath = tab.Path
		}
		findRev := ui.NewSignal[uint64](0)
		m.syncCodeTabFindMatches(p, tab, false)

		barKey := "cws-findbar"
		if secondary {
			barKey = "cws-findbar-sec"
		}
		ui.Column().Key(barKey).Unselectable().Style(style.Padding(6, 10), style.Gap(5), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			// Row 1: find input + count + prev/next + case + replace toggle + close
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {

				ui.Row().Style(style.Grow(1), style.MinWidth(170), style.Height(28), style.Padding(0, 8), style.Gap(6), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {

					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
					qSig := uikit.BindString(&fb.Query, func(string) {
						m.scheduleCodeTabFindMatches(p, tab, findRev)
					})
					var qInp *ui.TextInputElement
					qInp = ui.TextInputBase(qSig).
						Placeholder(i18n.T("t_codews_find_placeholder")).
						OnTextKey(func(k ui.TextKey) bool {
							if (k.Mods == ui.Ctrl || k.Mods == ui.Cmd) && k.Key == ui.KeyF {
								uikit.FocusAndSelectAllInput(qInp)
								return true
							}
							if (k.Mods == ui.Ctrl || k.Mods == ui.Cmd) && k.Key == ui.KeyH {
								uikit.Action(func() {
									fb.ShowReplace = true
									m.editorRev.Bump()
									uikit.FocusAndSelectAllInput(fb.ReplaceInput)
								})()
								return true
							}
							switch k.Key {
							case ui.KeyEscape:
								uikit.Action(func() { m.closeCodeEditorFindBar() })()
								return true
							case ui.KeyEnter, ui.KeyF3:
								fb.Query = k.Text()
								if k.Mods&ui.Shift != 0 {
									m.stepCodeTabFindMatch(p, tab, -1)
								} else {
									m.stepCodeTabFindMatch(p, tab, 1)
								}
								findRev.Set(findRev.Peek() + 1)
								return true
							}
							return false
						})
					qInp.Key("cws-find-q").
						Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text)).
						Label(i18n.T("t_codews_find_aria"))
					uikit.AutoFocusAndSelectAll(qInp)
					fb.QueryInput = qInp

					type findCountKey struct {
						hasQuery  bool
						searching bool
						truncated bool
						regexErr  string
						cur       int
						total     int
						locale    string
					}
					ui.DynamicOn(func() findCountKey {
						m.editorRev.Track()
						_ = findRev.Get()
						m.syncCodeTabFindMatches(p, tab, false)
						return findCountKey{
							hasQuery:  fb.Query != "",
							searching: fb.Searching,
							truncated: fb.MatchesTruncated,
							regexErr:  fb.RegexErr,
							cur:       fb.currentIdx,
							total:     len(fb.matches),
							locale:    i18n.Active(),
						}
					}, func(ck findCountKey) {
						if ck.regexErr != "" {
							ui.Text(i18n.T("t_codews_find_regex_err")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger), style.NoShrink(true), style.SingleLine(true))
							return
						}
						if ck.searching {
							ui.Text(i18n.T("t_terminal_search_searching")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
							return
						}
						if ck.hasQuery {
							var cntLbl string
							cntCol := p.TextMuted
							if ck.total == 0 {
								cntLbl = i18n.T("t_codews_find_no_match")
								cntCol = p.Warning
							} else {
								var totalVal any = ck.total
								if ck.truncated {
									totalVal = fmt.Sprintf("%d+", ck.total)
								}
								cntLbl = i18n.Tf("t_codews_find_count", i18n.Args{
									"cur":   ck.cur + 1,
									"total": totalVal,
								})
							}

							ui.Text(cntLbl).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(cntCol), style.NoShrink(true), style.SingleLine(true))
						}
					})
				})

				uikit.RenderPillButton(p, "cws-find-prev", uikit.IconChevronLeft, i18n.T("t_codews_find_prev"), false, func() {
					m.stepCodeTabFindMatch(p, tab, -1)
					findRev.Set(findRev.Peek() + 1)
				})

				uikit.RenderPillButton(p, "cws-find-next", uikit.IconChevronRight, i18n.T("t_codews_find_next"), false, func() {
					m.stepCodeTabFindMatch(p, tab, 1)
					findRev.Set(findRev.Peek() + 1)
				})

				type findBarTogglesKey struct {
					caseSens  bool
					wholeWord bool
					useRegex  bool
					inSel     bool
					showRep   bool
					locale    string
				}
				ui.DynamicOn(func() findBarTogglesKey {
					m.editorRev.Track()
					return findBarTogglesKey{
						caseSens:  fb.CaseSensitive,
						wholeWord: fb.WholeWord,
						useRegex:  fb.UseRegex,
						inSel:     fb.InSelection,
						showRep:   fb.ShowReplace,
						locale:    i18n.Active(),
					}
				}, func(tk findBarTogglesKey) {
					uikit.RenderToggleChip(p, "cws-find-case", i18n.T("t_codews_search_case"), tk.caseSens, func() {
						fb.CaseSensitive = !fb.CaseSensitive
						m.syncCodeTabFindMatches(p, tab, true)
						findRev.Set(findRev.Peek() + 1)
						m.editorRev.Bump()
					})

					uikit.RenderToggleChip(p, "cws-find-word", i18n.T("t_codews_search_whole_word"), tk.wholeWord, func() {
						fb.WholeWord = !fb.WholeWord
						m.syncCodeTabFindMatches(p, tab, true)
						findRev.Set(findRev.Peek() + 1)
						m.editorRev.Bump()
					})

					uikit.RenderToggleChip(p, "cws-find-regex", i18n.T("t_codews_search_regex"), tk.useRegex, func() {
						fb.UseRegex = !fb.UseRegex
						m.syncCodeTabFindMatches(p, tab, true)
						findRev.Set(findRev.Peek() + 1)
						m.editorRev.Bump()
					})

					uikit.RenderToggleChip(p, "cws-find-insel", i18n.T("t_codews_find_in_selection"), tk.inSel, func() {
						fb.InSelection = !fb.InSelection
						if st := m.findBarEditorState(tab); fb.InSelection && st != nil {
							sel := ui.Untrack(func() editor.Selection { return st.Selection() })
							s0, s1 := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
							if s1 > s0 {
								fb.ScopeStart, fb.ScopeEnd = s0, s1
							} else if fb.ScopeEnd <= fb.ScopeStart {
								fb.InSelection = false
							}
						}
						m.syncCodeTabFindMatches(p, tab, true)
						findRev.Set(findRev.Peek() + 1)
						m.editorRev.Bump()
					})

					uikit.RenderToggleChip(p, "cws-find-rep-tgl", i18n.T("t_codews_find_replace_toggle"), tk.showRep, func() {
						fb.ShowReplace = !fb.ShowReplace
						m.editorRev.Bump()
					})
				})

				uikit.RenderIconButton(p, "cws-find-close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
					m.closeCodeEditorFindBar()
				})

			})

			// Row 2: replace input + replace one + replace all
			ui.Show(func() bool {
				m.editorRev.Track()
				return fb.ShowReplace
			}, func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {

					ui.Row().Style(style.Grow(1), style.MinWidth(170), style.Height(28), style.Padding(0, 8), style.Gap(6), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
						rInp := ui.TextInputBase(uikit.BindString(&fb.ReplaceText)).
							Placeholder(i18n.T("t_codews_replace_placeholder")).
							OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape {
									uikit.Action(func() { m.closeCodeEditorFindBar() })()
									return true
								}
								if k.Key == ui.KeyEnter {
									fb.ReplaceText = k.Text()
									m.replaceCurrentCodeTabMatch(p, tab)
									findRev.Set(findRev.Peek() + 1)
									return true
								}
								return false
							})
						rInp.Key("cws-find-rep").
							Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text)).
							Label(i18n.T("t_codews_replace_aria"))
						fb.ReplaceInput = rInp
					})
					uikit.RenderPillButton(p, "cws-find-rep-one", uikit.IconCheck, i18n.T("t_codews_find_btn_replace_one"), false, func() {
						m.replaceCurrentCodeTabMatch(p, tab)
						findRev.Set(findRev.Peek() + 1)
					})

					uikit.RenderPrimaryAction(p, "cws-find-rep-all", uikit.IconRefresh, i18n.T("t_codews_find_btn_replace_all"), func() {
						m.replaceAllCodeTabMatches(p, tab)
						findRev.Set(findRev.Peek() + 1)
					})

				})
			})
		})
	})
}

// =============================================================================
// 4. Ctrl+P QuickOpen File Index Cache
// =============================================================================

func (m *Module) quickOpenSearchFoldersAndFingerprint() ([]codews.WorkspaceFolder, string) {
	var searchFolders []codews.WorkspaceFolder
	if af := m.activeCodeFolder(); af != nil {
		searchFolders = []codews.WorkspaceFolder{*af}
		for _, f := range m.codeWS.Data.Folders {
			if f.ID != af.ID && len(searchFolders) < 8 {
				searchFolders = append(searchFolders, f)
			}
		}
	} else {
		searchFolders = append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	}
	var b strings.Builder
	for _, f := range searchFolders {
		b.WriteString(f.ID)
		b.WriteByte('|')
		b.WriteString(f.Path)
		b.WriteByte(';')
	}
	return searchFolders, b.String()
}

func (m *Module) refreshQuickOpenHitsCached(query string) {
	pw := m.ensureCWSPower()
	cache := &pw.FileIndexCache
	folders, fp := m.quickOpenSearchFoldersAndFingerprint()
	gen := m.codeWS.DirCacheGen

	if len(folders) == 0 {
		m.codeWS.QuickOpen.Hits = codews.FilterQuickOpenWithRecent(nil, m.codeWS.Data.RecentFiles, folders, query, 45)
		m.codeWS.QuickOpen.Searching = false
		return
	}

	fresh := cache.Fingerprint == fp &&
		cache.DirCacheGen == gen &&
		!cache.BuiltAt.IsZero() &&
		time.Since(cache.BuiltAt) < quickOpenIndexCacheTTL

	if fresh {
		m.codeWS.QuickOpen.Hits = codews.FilterQuickOpenWithRecent(cache.Items, m.codeWS.Data.RecentFiles, folders, query, 45)
		m.codeWS.QuickOpen.Searching = false
		return
	}

	if cache.Fingerprint == fp && len(cache.Items) > 0 {
		m.codeWS.QuickOpen.Hits = codews.FilterQuickOpenWithRecent(cache.Items, m.codeWS.Data.RecentFiles, folders, query, 45)
	} else if len(m.codeWS.Data.RecentFiles) > 0 {
		m.codeWS.QuickOpen.Hits = codews.FilterQuickOpenWithRecent(nil, m.codeWS.Data.RecentFiles, folders, query, 45)
	}

	if !m.shouldRunWorkspaceIOAsync() {
		items := codews.CollectWorkspaceFiles(context.Background(), folders, 1500)
		cache.Fingerprint = fp
		cache.DirCacheGen = gen
		cache.BuiltAt = time.Now()
		cache.Items = items
		cache.Building = false
		m.codeWS.QuickOpen.Hits = codews.FilterQuickOpenWithRecent(items, m.codeWS.Data.RecentFiles, folders, query, 45)
		m.codeWS.QuickOpen.Searching = false
		return
	}

	if cache.Building && cache.Fingerprint == fp && cache.DirCacheGen == gen {
		if len(m.codeWS.QuickOpen.Hits) == 0 {
			m.codeWS.QuickOpen.Searching = true
		}
		return
	}

	cache.Building = true
	cache.BuildGen++
	buildGen := cache.BuildGen
	if len(m.codeWS.QuickOpen.Hits) == 0 {
		m.codeWS.QuickOpen.Searching = true
	}

	go func(targetFolders []codews.WorkspaceFolder, targetFP string, targetDirGen uint64, targetBuildGen uint64) {
		items := codews.CollectWorkspaceFiles(context.Background(), targetFolders, 1500)
		m.updateUI(func() {
			if cache.BuildGen != targetBuildGen {
				return
			}
			cache.Building = false
			cache.Fingerprint = targetFP
			cache.DirCacheGen = targetDirGen
			cache.BuiltAt = time.Now()
			cache.Items = items
			if m.codeWS.QuickOpen.Open {
				parsed := codews.ParseQuickOpenQuery(m.codeWS.QuickOpen.Query)
				if parsed.Mode == codews.QuickOpenModeFile {
					m.codeWS.QuickOpen.Hits = codews.FilterQuickOpenWithRecent(items, m.codeWS.Data.RecentFiles, targetFolders, parsed.Query, 45)
				}
				m.codeWS.QuickOpen.Searching = false
				if m.codeWS.QuickOpen.SelectedIdx >= len(m.codeWS.QuickOpen.Hits) {
					m.codeWS.QuickOpen.SelectedIdx = 0
				}
				m.modalRev.Bump()
			}
		})
	}(folders, fp, gen, buildGen)
}

// =============================================================================
// 5. File Tree CRUD (New File / Folder / Rename / Delete+Lock / Copy / Terminal)
// =============================================================================

func (m *Module) OpenTreeNewFileModal(parentDir string) {
	pw := m.ensureCWSPower()
	pw.TreeModal = treeEntryInputModalState{
		Open:      true,
		Mode:      treeEntryModeNewFile,
		ParentDir: filepath.Clean(parentDir),
	}
	m.bumpOverlayVisibility()
}

func (m *Module) OpenTreeNewFolderModal(parentDir string) {
	pw := m.ensureCWSPower()
	pw.TreeModal = treeEntryInputModalState{
		Open:      true,
		Mode:      treeEntryModeNewFolder,
		ParentDir: filepath.Clean(parentDir),
	}
	m.bumpOverlayVisibility()
}

func (m *Module) OpenTreeRenameModal(targetPath string, isDir bool) {
	clean := filepath.Clean(targetPath)
	pw := m.ensureCWSPower()
	pw.TreeModal = treeEntryInputModalState{
		Open:       true,
		Mode:       treeEntryModeRename,
		ParentDir:  filepath.Dir(clean),
		TargetPath: clean,
		IsDir:      isDir,
		Value:      filepath.Base(clean),
	}
	m.bumpOverlayVisibility()
}

func validateTreeEntryName(raw string, allowSubdirs bool) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", i18n.T("t_codews_tree_err_name_empty")
	}
	if !allowSubdirs && strings.ContainsAny(trimmed, `/\`) {
		return "", i18n.T("t_codews_tree_err_name_invalid")
	}
	if strings.ContainsAny(trimmed, `:*?"<>|`) {
		return "", i18n.T("t_codews_tree_err_name_invalid")
	}
	norm := strings.ReplaceAll(trimmed, `\`, "/")
	norm = strings.Trim(norm, "/")
	if norm == "" {
		return "", i18n.T("t_codews_tree_err_name_empty")
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", i18n.T("t_codews_tree_err_name_invalid")
		}
	}
	return filepath.FromSlash(norm), ""
}

func (m *Module) invalidateTreeDirAndReload(dirs ...string) {
	m.codeWS.DirCacheGen++
	m.codeWS.TreeRevision++
	m.invalidateGitIgnoreCache()
	seen := map[string]bool{}
	for _, d := range dirs {
		clean := filepath.Clean(strings.TrimSpace(d))
		if clean == "" || clean == "." || seen[clean] {
			continue
		}
		seen[clean] = true
		delete(m.codeWS.DirCache, clean)
		delete(m.codeWS.DirLoading, clean)
		delete(m.codeWS.DirErrors, clean)
		if key := codews.PathKey(clean); key != "" {
			delete(m.codeWS.DirMetaCache, key)
			delete(m.codeWS.DirMetaFailed, key)
			delete(m.codeWS.DirMetaLoading, key)
		}
		if m.isAnyFolderExpandedDir(clean) {
			m.ensureDirLoaded(clean)
		}
	}
	m.sidebarRev.Bump()
}

func (m *Module) isAnyFolderExpandedDir(dirPath string) bool {
	if m.codeWS.Data.ExpandedDirs[dirPath] {
		return true
	}
	for k, v := range m.codeWS.Data.ExpandedDirs {
		if !v {
			continue
		}
		_, p := splitExpandedDirKey(k)
		if equalPath(p, dirPath) {
			return true
		}
	}
	return false
}

func (m *Module) reloadExpandedWorkspaceDirsAfterVisibilityChange() {
	m.codeWS.DirCacheGen++
	m.codeWS.TreeRevision++
	m.codeWS.DirCache = map[string][]codews.DirEntry{}
	m.codeWS.DirLoading = map[string]uint64{}
	m.codeWS.DirErrors = map[string]string{}
	for rawKey, exp := range m.codeWS.Data.ExpandedDirs {
		if exp {
			_, dirPath := splitExpandedDirKey(rawKey)
			m.ensureDirLoaded(dirPath)
		}
	}
	m.saveCodeWorkspaceAsync()
}

func (m *Module) ToggleWorkspaceShowHiddenFiles() {
	m.codeWS.Data.ShowHiddenInitialized = true
	m.codeWS.Data.ShowHiddenFiles = !m.codeWS.Data.ShowHiddenFiles
	m.reloadExpandedWorkspaceDirsAfterVisibilityChange()
	m.trackFeature(telemetry.CategorySwitch, "workspace.tree.show_hidden", "workspace", nil)
}

func (m *Module) ToggleWorkspaceShowGitDir() {
	m.codeWS.Data.ShowHiddenInitialized = true
	next := !(m.codeWS.Data.ShowHiddenFiles && m.codeWS.Data.ShowGitDir)
	m.codeWS.Data.ShowGitDir = next
	if next {
		m.codeWS.Data.ShowHiddenFiles = true
	}
	m.reloadExpandedWorkspaceDirsAfterVisibilityChange()
	m.trackFeature(telemetry.CategorySwitch, "workspace.tree.show_git_dir", "workspace", nil)
}

func (m *Module) commitTreeEntryInputModal() {
	pw := m.ensureCWSPower()
	tm := &pw.TreeModal
	if tm.Busy {
		return
	}
	allowSub := tm.Mode != treeEntryModeRename
	relClean, errMsg := validateTreeEntryName(tm.Value, allowSub)
	if errMsg != "" {
		tm.ErrMsg = errMsg
		return
	}
	tm.ErrMsg = ""

	if m.isDemo() {
		tm.Open = false
		m.toast(i18n.T("t_demo_mode_title"), relClean, "info")
		return
	}

	parentDir := tm.ParentDir
	mode := tm.Mode
	oldPath := tm.TargetPath
	newPath := filepath.Join(parentDir, relClean)

	switch mode {
	case treeEntryModeNewFile:
		runCreate := func() error {
			if _, serr := os.Stat(newPath); serr == nil {
				return fmt.Errorf("%s", i18n.Tf("t_codews_tree_err_exists", i18n.Args{"name": relClean}))
			}
			if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(newPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			return f.Close()
		}
		finishCreate := func(err error) {
			tm.Busy = false
			if err != nil {
				tm.ErrMsg = err.Error()
				return
			}
			tm.Open = false
			m.codeWS.Data.ExpandedDirs[parentDir] = true
			m.invalidateTreeDirAndReload(parentDir, filepath.Dir(newPath))
			m.openWorkspaceFile(newPath)
			m.bumpOverlayVisibility(&m.sidebarRev, &m.editorRev)
			m.toast(i18n.T("t_codews_tree_toast_created_file"), filepath.Base(newPath), "success")
		}
		if !m.shouldRunWorkspaceIOAsync() {
			finishCreate(runCreate())
			return
		}
		tm.Busy = true
		m.modalRev.Bump()
		go func() {
			err := runCreate()
			m.updateUI(func() { finishCreate(err) })
		}()

	case treeEntryModeNewFolder:
		runMkdir := func() error {
			if _, serr := os.Stat(newPath); serr == nil {
				return fmt.Errorf("%s", i18n.Tf("t_codews_tree_err_exists", i18n.Args{"name": relClean}))
			}
			return os.MkdirAll(newPath, 0o755)
		}
		finishMkdir := func(err error) {
			tm.Busy = false
			if err != nil {
				tm.ErrMsg = err.Error()
				m.modalRev.Bump()
				return
			}
			tm.Open = false
			m.codeWS.Data.ExpandedDirs[parentDir] = true
			m.codeWS.Data.ExpandedDirs[newPath] = true
			m.invalidateTreeDirAndReload(parentDir, filepath.Dir(newPath), newPath)
			m.bumpOverlayVisibility(&m.sidebarRev)
			m.toast(i18n.T("t_codews_tree_toast_created_folder"), filepath.Base(newPath), "success")
		}
		if !m.shouldRunWorkspaceIOAsync() {
			finishMkdir(runMkdir())
			return
		}
		tm.Busy = true
		m.modalRev.Bump()
		go func() {
			err := runMkdir()
			m.updateUI(func() { finishMkdir(err) })
		}()

	case treeEntryModeRename:
		if equalPath(oldPath, newPath) && filepath.Base(oldPath) == filepath.Base(newPath) {
			tm.Open = false
			m.bumpOverlayVisibility()
			return
		}
		isDir := tm.IsDir
		opLabel := i18n.T("t_codews_tree_op_rename")
		runRename := func() error {
			if !equalPath(oldPath, newPath) {
				if _, serr := os.Stat(newPath); serr == nil {
					return fmt.Errorf("%s", i18n.Tf("t_codews_tree_err_exists", i18n.Args{"name": relClean}))
				}
			}
			if err := os.Rename(oldPath, newPath); err != nil {
				return filelock.WrapIfLocked(oldPath, opLabel, err)
			}
			return nil
		}
		applyRenameUI := func() {
			m.remapWorkspacePathsAfterRename(oldPath, newPath, isDir)
			m.invalidateTreeDirAndReload(parentDir)
			m.editorRev.Bump()
			m.toast(i18n.T("t_codews_tree_toast_renamed"), filepath.Base(newPath), "success")
		}
		finishRename := func(err error) {
			tm.Busy = false
			if err != nil {
				tm.ErrMsg = err.Error()
				m.modalRev.Bump()
				m.handlePossibleFileLockError(err, oldPath, opLabel, func() error {
					rerr := runRename()
					if rerr == nil {
						m.updateUI(func() {
							tm.Open = false
							applyRenameUI()
							m.bumpOverlayVisibility(&m.sidebarRev, &m.editorRev)
						})
					}
					return rerr
				})
				return
			}
			tm.Open = false
			applyRenameUI()
			m.bumpOverlayVisibility(&m.sidebarRev, &m.editorRev)
		}
		if !m.shouldRunWorkspaceIOAsync() {
			finishRename(runRename())
			return
		}
		tm.Busy = true
		m.modalRev.Bump()
		go func() {
			err := runRename()
			m.updateUI(func() { finishRename(err) })
		}()
	}
}

func (m *Module) remapWorkspacePathsAfterRename(oldPath, newPath string, isDir bool) {
	remapOne := func(p string) (string, bool) {
		if equalPath(p, oldPath) {
			return newPath, true
		}
		if isDir && pathWithinDir(p, oldPath) {
			if rel, err := filepath.Rel(oldPath, p); err == nil && !strings.HasPrefix(rel, "..") {
				return filepath.Join(newPath, rel), true
			}
		}
		return p, false
	}
	if !isDir {
		m.migrateLocalHistoryFile(oldPath, newPath)
	}
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		if next, ok := remapOne(tab.Path); ok {
			prevTabPath := tab.Path
			m.syncTabLSPClose(prevTabPath)
			tab.Path = next
			tab.Name = filepath.Base(next)
			for _, f := range m.codeWS.Data.Folders {
				if codews.IsRemoteSSHURI(f.Path) {
					continue
				}
				if rel, err := filepath.Rel(f.Path, next); err == nil && !strings.HasPrefix(rel, "..") {
					tab.RelPath = f.Name + "/" + filepath.ToSlash(rel)
					break
				}
			}
			m.rekeyEditorTearOutWindow(prevTabPath, next)
			m.syncTearOutWindowForTab(tab)
			if isDir {
				m.migrateLocalHistoryFile(prevTabPath, next)
			}
			if tab.EditBuf != nil {
				m.recordLocalHistorySnapshotWithMeta(next, tab.EditBuf.String(), "rename", tab.Encoding, tab.LineEnding)
			}
			m.syncTabLSPOpen(tab)
		}
	}
	if !isDir && m.findWorkspaceCodeTab(newPath) == nil {
		if txt, enc, eol, ok := readLocalFileSnapshotForHistory(newPath); ok {
			m.recordLocalHistorySnapshotWithMeta(newPath, txt, "rename", enc, eol)
		}
	}
	if next, ok := remapOne(m.codeWS.ActiveTabPath); ok {
		m.codeWS.ActiveTabPath = next
	}
	if next, ok := remapOne(m.codeWS.Data.SecondaryFilePath); ok {
		m.codeWS.Data.SecondaryFilePath = next
	}
	if next, ok := remapOne(m.codeWS.Data.ActiveSubDir); ok {
		m.codeWS.Data.ActiveSubDir = next
	}
	if isDir {
		oldKey := strings.TrimRight(codews.PathKey(oldPath), "/")
		newKey := strings.TrimRight(codews.PathKey(newPath), "/")
		remapPathKey := func(k string) (string, bool) {
			if oldKey == "" || newKey == "" {
				return k, false
			}
			normK := strings.TrimRight(k, "/")
			if normK == oldKey {
				return newKey, true
			}
			if strings.HasPrefix(normK, oldKey+"/") {
				return newKey + normK[len(oldKey):], true
			}
			return k, false
		}
		if len(m.codeWS.Data.ScopedSubDirs) > 0 {
			nextScoped := make(map[string]bool, len(m.codeWS.Data.ScopedSubDirs))
			for k, v := range m.codeWS.Data.ScopedSubDirs {
				if !v {
					continue
				}
				if nk, ok := remapPathKey(k); ok {
					nextScoped[nk] = true
				} else {
					nextScoped[k] = true
				}
			}
			m.codeWS.Data.ScopedSubDirs = nextScoped
		}
		if len(m.codeWS.Data.ContainerFolders) > 0 {
			nextContainers := make(map[string]bool, len(m.codeWS.Data.ContainerFolders))
			for k, v := range m.codeWS.Data.ContainerFolders {
				if nk, ok := remapPathKey(k); ok {
					nextContainers[nk] = v
				} else {
					nextContainers[k] = v
				}
			}
			m.codeWS.Data.ContainerFolders = nextContainers
		}
		if len(m.codeWS.ExpandedDirTerms) > 0 {
			nextExpTerms := make(map[string]bool, len(m.codeWS.ExpandedDirTerms))
			for k, v := range m.codeWS.ExpandedDirTerms {
				if !v {
					continue
				}
				fid, dk := splitSidebarDirTermKey(k)
				if nk, ok := remapPathKey(dk); ok && fid != "" {
					nextExpTerms[fid+"::"+nk] = true
				} else {
					nextExpTerms[k] = true
				}
			}
			m.codeWS.ExpandedDirTerms = nextExpTerms
		}
	}
	if len(m.codeWS.Data.ExpandedDirs) > 0 {
		nextExp := make(map[string]bool, len(m.codeWS.Data.ExpandedDirs))
		for k, v := range m.codeWS.Data.ExpandedDirs {
			if !v {
				continue
			}
			fid, p := splitExpandedDirKey(k)
			if nk, ok := remapOne(p); ok {
				if fid != "" {
					nextExp[scopedExpandedDirPrefix+fid+"::"+nk] = true
				} else {
					nextExp[nk] = true
				}
			} else {
				nextExp[k] = true
			}
		}
		m.codeWS.Data.ExpandedDirs = nextExp
		m.codeWS.TreeRevision++
	}
	if isDir || strings.EqualFold(filepath.Base(oldPath), ".gitignore") || strings.EqualFold(filepath.Base(newPath), ".gitignore") {
		m.invalidateGitIgnoreCache()
	}
	m.saveCodeWorkspaceAsync()
}

func (m *Module) cleanupWorkspacePathsAfterDelete(targetPath string, isDir bool) {
	m.cleanupDeletedTreeItems([]treeSelectionItem{{path: targetPath, dir: isDir}})
}

func (m *Module) cleanupDeletedTreeItems(items []treeSelectionItem) {
	removed := make(map[string]bool, len(items))
	dirs := make(map[string]bool)
	parents := make(map[string]bool)
	for _, item := range items {
		key := codews.PathKey(item.path)
		removed[key] = true
		if item.dir {
			dirs[key] = true
		}
		parents[filepath.Dir(item.path)] = true
	}
	matchesKey := func(key string) bool {
		return removed[key] || (len(dirs) > 0 && treeHasAncestor(dirs, key))
	}
	matches := func(p string) bool { return p != "" && matchesKey(codews.PathKey(p)) }
	kept := make([]*codeEditorTab, 0, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		if t != nil && matches(t.Path) && !t.modified() {
			m.teardownRemovedCodeTab(t)
			continue
		}
		kept = append(kept, t)
	}
	m.codeWS.Tabs = kept
	if matches(m.codeWS.ActiveTabPath) && m.activeCodeTab() == nil {
		m.codeWS.ActiveTabPath = ""
		if len(kept) > 0 {
			m.codeWS.ActiveTabPath = kept[0].Path
		}
	}
	if matches(m.codeWS.Data.ActiveSubDir) {
		m.codeWS.Data.ActiveSubDir = ""
	}
	if len(dirs) > 0 {
		for k := range m.codeWS.Data.ScopedSubDirs {
			if matchesKey(k) {
				delete(m.codeWS.Data.ScopedSubDirs, k)
			}
		}
		for k := range m.codeWS.Data.ContainerFolders {
			if matchesKey(k) {
				delete(m.codeWS.Data.ContainerFolders, k)
			}
		}
		for k := range m.codeWS.ExpandedDirTerms {
			_, dk := splitSidebarDirTermKey(k)
			if matchesKey(dk) {
				delete(m.codeWS.ExpandedDirTerms, k)
			}
		}
		for k := range m.codeWS.DirCache {
			if matches(k) {
				delete(m.codeWS.DirCache, k)
			}
		}
	}
	for k := range m.codeWS.Data.ExpandedDirs {
		_, p := splitExpandedDirKey(k)
		if matches(p) {
			delete(m.codeWS.Data.ExpandedDirs, k)
		}
	}
	if matches(m.codeWS.TreeSelectedPath) {
		m.selectSingleTreePath("", "", false)
	}
	reload := make([]string, 0, len(parents))
	for dir := range parents {
		reload = append(reload, dir)
	}
	m.invalidateTreeDirAndReload(reload...)
	m.bumpEditorTabChange()
	m.saveCodeWorkspaceAsync()
}

// ConfirmDeleteTreeEntry asks confirmation before recycling (Windows local) or deleting (WSL/UNC) a tree entry.
// Directories open the dedicated preflight occupancy & delete modal (handling terminals, VS Code, and file locks).
func (m *Module) ConfirmDeleteTreeEntry(targetPath string, isDir bool) {
	if strings.TrimSpace(targetPath) != targetPath {
		m.toast(i18n.T("t_codews_tree_toast_op_failed"), i18n.T("t_codews_delproj_err_identity_changed"), "error")
		return
	}
	raw := strings.TrimSpace(targetPath)
	if raw == "" {
		return
	}
	// 先校验远程 SSH URI，避免 Windows 上 filepath.Clean 将 ssh://host/dir 改写为 ssh:\host\dir 导致判断失效（#26）
	if codews.IsRemoteSSHURI(raw) {
		m.toast(i18n.T("t_codews_delproj_subdir_modal_title"), i18n.T("t_codews_delproj_err_ssh_unsupported"), "warning")
		return
	}
	clean := filepath.Clean(raw)
	if clean == "" || clean == "." {
		return
	}
	if isDir {
		m.OpenDeleteSubFolderModal(clean)
		return
	}
	m.confirmFileDeletion([]treeSelectionItem{{path: clean}})
}

func treePathText(folderRoot, targetPath string, relative bool) string {
	val := targetPath
	if relative && folderRoot != "" {
		if rel, err := filepath.Rel(folderRoot, targetPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			val = filepath.ToSlash(rel)
		}
	}
	return val
}

func (m *Module) CopyTreeEntryPath(folderRoot, targetPath string, relative bool) {
	m.copyTreePathText(treePathText(folderRoot, targetPath, relative), filepath.Base(targetPath))
}

func (m *Module) copyTreePathText(val, summary string) {
	m.clearInternalTreeClipboard()
	if m.focusContext != nil && m.disableDesktop() {
		m.focusContext.Clipboard().SetText(val)
	}
	m.copyToClipboard(val)
	m.toast(i18n.T("t_common_copied"), summary, "info")
}

func (m *Module) RevealTreeEntryInExplorer(targetPath string) {
	if err := registry.OpenInExplorer(targetPath); err != nil {
		m.toast(i18n.T("t_common_open_dir_failed"), err.Error(), "error")
	}
}

func (m *Module) LaunchAgentTerminalInDir(folderID, dirPath, agentID, targetOverride string) {
	_ = m.LaunchDockTerminalInDir(folderID, dirPath, "", agentID, targetOverride)
}

// LaunchDockTerminalInDir 在指定项目目录或子目录下启动终端，并可显式指定落入顶部终端坞（"top"）或底部终端坞（"bottom"）。
func (m *Module) LaunchDockTerminalInDir(folderID, dirPath, dockSlot, agentID, targetOverride string) *embeddedTermSession {
	cleanDir := filepath.Clean(strings.TrimSpace(dirPath))
	if cleanDir == "" || cleanDir == "." {
		return nil
	}
	var folder *codews.WorkspaceFolder
	for i := range m.codeWS.Data.Folders {
		if m.codeWS.Data.Folders[i].ID == folderID {
			folder = &m.codeWS.Data.Folders[i]
			break
		}
	}
	if folder != nil {
		m.codeWS.Data.ActiveFolderID = folder.ID
		if equalPath(cleanDir, folder.Path) {
			m.codeWS.Data.ActiveSubDir = ""
		} else {
			m.codeWS.Data.ActiveSubDir = cleanDir
		}
	}

	slot := strings.TrimSpace(dockSlot)
	isTopSlot := slot == "top" || strings.HasPrefix(slot, "top:")
	isBottomSlot := slot == "bottom" || strings.HasPrefix(slot, "bottom:")
	if isTopSlot || isBottomSlot {
		m.ensureDockSynced()
		if m.codeWS.Data.LayoutMode != codews.LayoutDock {
			m.applyWorkspaceLayout(codews.LayoutDock)
		}
		if isTopSlot {
			m.codeWS.Data.Dock.TopMode = "stack"
			m.codeWS.Data.Dock.BottomMaximized = false
		} else {
			m.codeWS.Data.Dock.BottomCollapsed = false
		}
		m.saveCodeWorkspaceAsync()
	}

	agent := strings.TrimSpace(agentID)
	target := strings.TrimSpace(targetOverride)
	if agent == "" && target == "" {
		if isTopSlot {
			agent = firstNonEmpty(m.codeWS.Data.Dock.TopDefault.AgentID, "shell")
			target = strings.TrimSpace(m.codeWS.Data.Dock.TopDefault.Target)
		} else if isBottomSlot {
			agent = firstNonEmpty(m.codeWS.Data.Dock.BottomDefault.AgentID, "shell")
			target = strings.TrimSpace(m.codeWS.Data.Dock.BottomDefault.Target)
		}
	}
	if agent == "" {
		agent = firstNonEmpty(m.cfg().Terminal.DefaultAgentPreset, "claude")
	}
	if target == "" {
		if distro, _, ok := envscan.ToWSLUnixPath(cleanDir); ok && distro != "" {
			target = "wsl:" + distro
		}
	}
	return m.launchWorkspaceTerminalCustom(folder, cleanDir, agent, "", "", target, false, slot)
}

func (m *Module) renderTreeEntryInputModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.TreeModal.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			pw := m.ensureCWSPower()
			tm := &pw.TreeModal

			mask := uikit.NewDialogMaskLock("cws-tree-crud", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return tm.Busy
				},
				OnClose: uikit.Action(func() {
					tm.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-tree-crud-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(42), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 42)

			titleKey := "t_codews_tree_modal_new_file_title"
			phKey := "t_codews_tree_modal_new_file_ph"
			submitKey := "t_codews_tree_modal_btn_create"
			titleIcon := uikit.IconFile
			switch tm.Mode {
			case treeEntryModeNewFolder:
				titleKey = "t_codews_tree_modal_new_folder_title"
				phKey = "t_codews_tree_modal_new_folder_ph"
				titleIcon = uikit.IconFolderPlus
			case treeEntryModeRename:
				titleKey = "t_codews_tree_modal_rename_title"
				phKey = "t_codews_tree_modal_rename_ph"
				submitKey = "t_codews_tree_modal_btn_rename"
				titleIcon = uikit.IconEdit
			}

			ui.Column().Key("cws-tree-crud-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(43), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-tree-crud-panel").Selectable().Style(style.Width(m.coreModalWidth(440, 30)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T(titleKey))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {

					ui.Row().Unselectable().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(titleIcon).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(i18n.T(titleKey)).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "cws-tree-crud-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !tm.Busy {
								tm.Open = false
								m.bumpOverlayVisibility()
							}
						})

					})

					ui.Column().Disabled(func() bool {
						m.modalRev.Track()
						return tm.Busy
					}).Style(style.Padding(14, 16), style.Gap(9)).Children(func() {

						ui.Text(tm.ParentDir).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderFieldLabel(p, i18n.T("t_codews_tree_modal_name_label"), "")

						box := ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Padding(0, 10), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center))
						box.Children(func() {
							inp := ui.TextInputBase(uikit.BindString(&tm.Value)).
								Placeholder(i18n.T(phKey)).
								OnTextKey(func(k ui.TextKey) bool {
									if k.Key == ui.KeyEscape {
										if tm.Busy {
											uikit.TriggerDialogMaskShake("cws-tree-crud")
											return true
										}
										uikit.Action(func() {
											tm.Open = false
											m.bumpOverlayVisibility()
										})()
										return true
									}
									if k.Key == ui.KeyEnter && !tm.Busy {
										uikit.Action(func() {
											tm.Value = k.Text()
											m.commitTreeEntryInputModal()
										})()
										return true
									}
									return false
								})
							inp.Key("cws-tree-crud-inp").
								AutoFocus().
								Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text)).
								Label(i18n.T("t_codews_tree_modal_name_label"))
							tm.Input = inp
							if tm.Value != "" {
								inp.SetTextSelection(0, math.MaxInt)
							}
						})

						ui.Show(func() bool {
							m.modalRev.Track()
							return tm.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return tm.ErrMsg
							}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Row().Disabled(func() bool {
						m.modalRev.Track()
						return tm.Busy
					}).Unselectable().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "cws-tree-crud-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							if !tm.Busy {
								tm.Open = false
								m.bumpOverlayVisibility()
							}
						})

						uikit.RenderPrimaryAction(p, "cws-tree-crud-ok", uikit.IconCheck, i18n.T(submitKey), func() {
							if !tm.Busy {
								m.commitTreeEntryInputModal()
							}
						})

					})
				})
			})
		})
	})
}

// =============================================================================
// 6. Project Workspace Sync + Scene Presets
// =============================================================================

// matchWorkspaceFolderProjectID 仅按精确目录路径匹配项目 ID（不做父目录前缀吞并），
// 严格区分 WSL 发行版身份与原生 Linux 路径大小写，确保同发行版下大小写不同目录与跨发行版同名目录各自拥有独立 ProjectWorkspace ID。
func (m *Module) matchWorkspaceFolderProjectID(folderPath string) string {
	p := strings.TrimSpace(folderPath)
	if p == "" {
		return ""
	}
	pUnix := ""
	pDistro := ""
	pUnixCaseInsensitive := false
	if distro, unixPath, ok := envscan.ToWSLUnixPath(p); ok {
		pDistro = distro
		pUnix = cleanUnixPathExact(unixPath)
		pUnixCaseInsensitive = isWindowsMountUnixPath(pUnix)
	} else if strings.HasPrefix(p, "/") {
		pUnix = cleanUnixPathExact(p)
		pUnixCaseInsensitive = isWindowsMountUnixPath(pUnix)
	} else if wslConv, ok := termkit.WindowsToWSLPath(p); ok {
		pUnix = cleanUnixPathExact(wslConv)
		pUnixCaseInsensitive = true
	}
	for _, w := range m.term.Workspaces {
		if wd := strings.TrimSpace(w.WindowsDir); wd != "" && equalPath(wd, p) {
			return w.ID
		}
		if pUnix != "" {
			if ld := strings.TrimSpace(w.WSLDir); ld != "" {
				lClean := cleanUnixPathExact(ld)
				wDistro := strings.TrimSpace(w.WSLDistro)
				if wDistro == "" && strings.TrimSpace(w.WindowsDir) != "" {
					if d, _, ok := envscan.ToWSLUnixPath(w.WindowsDir); ok {
						wDistro = d
					}
				}
				if pDistro != "" && wDistro != "" && !strings.EqualFold(wDistro, pDistro) {
					continue
				}
				if pUnixCaseInsensitive || isWindowsMountUnixPath(lClean) {
					if strings.EqualFold(pUnix, lClean) {
						return w.ID
					}
				} else if pUnix == lClean {
					return w.ID
				}
			}
		}
	}
	return ""
}

// syncWorkspaceFoldersToTerminalProjects aligns workspace folders with in-memory termkit.ProjectWorkspace entries
// for code_workspace's own Dock/Canvas sessions without mutating native terminal's terminal_workspaces.json.
func (m *Module) syncWorkspaceFoldersToTerminalProjects() {
	if len(m.codeWS.Data.Folders) == 0 {
		return
	}
	folderToProjID := make(map[string]string, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		fp := strings.TrimSpace(f.Path)
		if fp == "" {
			continue
		}
		if existingID := m.matchWorkspaceFolderProjectID(fp); existingID != "" {
			folderToProjID[f.ID] = existingID
			continue
		}
		name := firstNonEmpty(strings.TrimSpace(f.Name), filepath.Base(fp))
		if name == "" || name == "." {
			continue
		}
		var winDir, wslDir, distro string
		if d, u, ok := envscan.ToWSLUnixPath(fp); ok {
			winDir = filepath.Clean(fp)
			wslDir = u
			distro = d
		} else if strings.HasPrefix(fp, "/") {
			wslDir = fp
			if win, ok := termkit.WSLToWindowsPath(fp); ok {
				winDir = win
			}
		} else {
			winDir = filepath.Clean(fp)
			if wsl, ok := termkit.WindowsToWSLPath(winDir); ok {
				wslDir = wsl
			}
		}
		agentProf := m.defaultAgentProfileForProject(termkit.ProjectWorkspace{WSLDistro: distro})
		svcProf := m.defaultServiceProfileForProject(termkit.ProjectWorkspace{})
		if distro == "" && agentProf.Distro != "" {
			distro = agentProf.Distro
		}
		proj := termkit.ProjectWorkspace{
			ID:                      m.nextUniqueProjectID(name),
			Name:                    name,
			WindowsDir:              winDir,
			WSLDir:                  wslDir,
			WSLDistro:               distro,
			DefaultAgentProfileID:   agentProf.ID,
			DefaultServiceProfileID: svcProf.ID,
		}
		m.term.Workspaces = append(m.term.Workspaces, proj)
		folderToProjID[f.ID] = proj.ID
	}

	for _, s := range m.term.Sessions {
		if s == nil || s.ProjectID == "" {
			continue
		}
		if mapped, ok := folderToProjID[s.ProjectID]; ok && mapped != "" && mapped != s.ProjectID {
			if existing, _ := m.findProjectWorkspace(s.ProjectID); existing == nil {
				s.ProjectID = mapped
			}
		}
	}
}

func (m *Module) resolveOrSyncProjectIDForFolder(folder *codews.WorkspaceFolder) string {
	if folder == nil {
		return ""
	}
	if id := m.matchWorkspaceFolderProjectID(folder.Path); id != "" {
		return id
	}
	m.syncWorkspaceFoldersToTerminalProjects()
	if id := m.matchWorkspaceFolderProjectID(folder.Path); id != "" {
		return id
	}
	return folder.ID
}

func (m *Module) sessionTargetString(s *embeddedTermSession) string {
	if s == nil {
		return "win"
	}
	if isSessionWSL(s) {
		if distro := strings.TrimSpace(s.Profile.Distro); distro != "" {
			return "wsl:" + distro
		}
		return "wsl"
	}
	return "win"
}

func (m *Module) sessionFolderPath(s *embeddedTermSession) string {
	if s == nil {
		return ""
	}
	if ap := s.activePane(); ap != nil {
		if d := strings.TrimSpace(ap.currentDir()); d != "" {
			if strings.HasPrefix(d, "/") {
				if win, ok := termkit.WSLToWindowsPath(d); ok {
					return win
				}
			}
			return d
		}
	}
	for _, f := range m.codeWS.Data.Folders {
		if s.ProjectID == f.ID || m.matchWorkspaceFolderProjectID(f.Path) == s.ProjectID {
			return f.Path
		}
	}
	if af := m.activeCodeFolder(); af != nil {
		return af.Path
	}
	return ""
}

// SaveCurrentWorkspaceScenePreset saves the current layout, canvas/dock coordinates, and running terminal specs.
func (m *Module) SaveCurrentWorkspaceScenePreset(name string) codews.ScenePreset {
	m.syncWorkspaceFoldersToTerminalProjects()
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = fmt.Sprintf("%s %s", m.activeWorkspaceDisplayName(), time.Now().Format("15:04"))
	}

	folderIDs := make([]string, 0, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		folderIDs = append(folderIDs, f.ID)
	}

	canvasCopy := m.codeWS.Data.Canvas
	canvasCopy.Zones = append([]codews.CanvasZone(nil), m.codeWS.Data.Canvas.Zones...)
	var noteWins []codews.CanvasWindow
	canvasBySession := map[string]codews.CanvasWindow{}
	for _, w := range m.codeWS.Data.Canvas.Windows {
		if w.Kind == "term" && w.SessionID != "" {
			canvasBySession[w.SessionID] = w
		} else if w.Kind != "term" {
			noteWins = append(noteWins, w)
		}
	}
	canvasCopy.Windows = noteWins

	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		m.ensureDockSynced()
	}
	dockZoneBySession := map[string]string{}
	for stIdx, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		for _, sid := range st.Order {
			dockZoneBySession[sid] = fmt.Sprintf("top:%d", stIdx)
		}
	}
	for zIdx, z := range m.codeWS.DockBottomZones {
		if z == nil {
			continue
		}
		tag := fmt.Sprintf("bottom:%d", zIdx)
		for _, sid := range z.PaneIDs {
			dockZoneBySession[sid] = tag
		}
	}
	for sid, slot := range m.codeWS.DockPlacement {
		if _, exists := dockZoneBySession[sid]; !exists && slot != "" {
			dockZoneBySession[sid] = slot
		}
	}

	var sessions []*embeddedTermSession
	seen := map[string]bool{}
	addSess := func(s *embeddedTermSession) {
		if s == nil || seen[s.ID] || m.isCardSecondaryTab(s.ID) {
			return
		}
		seen[s.ID] = true
		sessions = append(sessions, s)
	}

	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutCanvas:
		for _, w := range m.codeWS.Data.Canvas.Windows {
			if w.Kind == "term" && w.SessionID != "" {
				addSess(m.workspaceFindSessionByID(w.SessionID))
			}
		}
	case codews.LayoutDock:
		for _, st := range m.codeWS.DockTopStacks {
			if st == nil {
				continue
			}
			for _, sid := range st.Order {
				addSess(m.workspaceFindSessionByID(sid))
			}
		}
		for _, z := range m.codeWS.DockBottomZones {
			if z == nil {
				continue
			}
			for _, sid := range z.PaneIDs {
				addSess(m.workspaceFindSessionByID(sid))
			}
		}
		for _, s := range m.term.Sessions {
			if m.codeWS.DockPlacement[s.ID] == "bottom" {
				addSess(s)
			}
		}
	}
	if len(sessions) == 0 {
		for _, s := range m.workspaceFilteredTerminals() {
			addSess(s)
		}
	}

	specs := make([]codews.SceneTermSpec, 0, len(sessions))
	for _, s := range sessions {
		spec := codews.SceneTermSpec{
			FolderPath: m.sessionFolderPath(s),
			Title:      s.displayTitle(),
			AgentID:    firstNonEmpty(s.AgentID, "shell"),
			Target:     m.sessionTargetString(s),
			DockZone:   dockZoneBySession[s.ID],
		}
		if cw, ok := canvasBySession[s.ID]; ok {
			spec.StackGroup = cw.StackGroup
			spec.X = cw.X
			spec.Y = cw.Y
			spec.W = cw.W
			spec.H = cw.H
		}
		specs = append(specs, spec)
	}

	preset := codews.ScenePreset{
		ID:         fmt.Sprintf("scene_%d", time.Now().UnixNano()),
		Name:       trimmed,
		LayoutMode: m.codeWS.Data.LayoutMode,
		StackStyle: m.codeWS.Data.StackStyle,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
		FolderIDs:  folderIDs,
		Canvas:     canvasCopy,
		Dock:       m.codeWS.Data.Dock,
		TermSpecs:  specs,
	}

	next := make([]codews.ScenePreset, 0, min(len(m.codeWS.Data.ScenePresets)+1, maxSavedScenePresets))
	next = append(next, preset)
	for _, old := range m.codeWS.Data.ScenePresets {
		if len(next) >= maxSavedScenePresets {
			break
		}
		next = append(next, old)
	}
	m.codeWS.Data.ScenePresets = next
	m.saveCodeWorkspaceAsync()
	m.modalRev.Bump()
	m.toast(i18n.T("t_codews_scene_toast_saved"), preset.Name, "success")
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.scene.save", "workspace", map[string]string{"layout": string(preset.LayoutMode)})
	return preset
}

// RestoreWorkspaceScenePreset restores layout, canvas/dock placement, and relaunches recorded terminals.
func (m *Module) RestoreWorkspaceScenePreset(id string) bool {
	var preset *codews.ScenePreset
	for i := range m.codeWS.Data.ScenePresets {
		if m.codeWS.Data.ScenePresets[i].ID == id {
			cp := m.codeWS.Data.ScenePresets[i]
			preset = &cp
			break
		}
	}
	if preset == nil {
		return false
	}

	m.applyWorkspaceLayout(preset.LayoutMode)
	if preset.StackStyle != "" {
		m.codeWS.Data.StackStyle = preset.StackStyle
	}
	m.codeWS.Data.Dock = preset.Dock

	cv := &m.codeWS.Data.Canvas
	cv.Initialized = true
	cv.CamX = preset.Canvas.CamX
	cv.CamY = preset.Canvas.CamY
	if preset.Canvas.Zoom >= 0.25 && preset.Canvas.Zoom <= 1.50 {
		cv.Zoom = preset.Canvas.Zoom
	}
	cv.MinimapVisible = preset.Canvas.MinimapVisible
	cv.CodePanelOpen = preset.Canvas.CodePanelOpen
	if preset.Canvas.CodeSplitPercent >= 22 && preset.Canvas.CodeSplitPercent <= 65 {
		cv.CodeSplitPercent = preset.Canvas.CodeSplitPercent
	}
	cv.Zones = append([]codews.CanvasZone(nil), preset.Canvas.Zones...)
	cv.Windows = append([]codews.CanvasWindow(nil), preset.Canvas.Windows...)

	if preset.LayoutMode == codews.LayoutDock {
		m.ensureDockSynced()
		maxStackIdx := 0
		for _, spec := range preset.TermSpecs {
			if strings.HasPrefix(spec.DockZone, "top:") {
				if idx, err := strconv.Atoi(strings.TrimPrefix(spec.DockZone, "top:")); err == nil && idx > maxStackIdx {
					maxStackIdx = idx
				}
			}
		}
		for len(m.codeWS.DockTopStacks) <= maxStackIdx && len(m.codeWS.DockTopStacks) < 4 {
			m.codeWS.DockTopStacks = append(m.codeWS.DockTopStacks, &dockTopStack{ID: m.nextDockStackID()})
		}
	}

	launched := 0
	restoredBottomZones := make(map[int]string)
	for _, spec := range preset.TermSpecs {
		if launched >= maxRestoredSceneTerms {
			break
		}
		var folder *codews.WorkspaceFolder
		for i := range m.codeWS.Data.Folders {
			f := &m.codeWS.Data.Folders[i]
			if spec.FolderPath != "" && (equalPath(f.Path, spec.FolderPath) || pathWithinDir(spec.FolderPath, f.Path)) {
				folder = f
				break
			}
		}
		if folder == nil {
			folder = m.activeCodeFolder()
		}

		dockSlot := ""
		bottomIdx := 0
		hasBottomIdx := false
		if preset.LayoutMode == codews.LayoutDock {
			dockSlot, bottomIdx, hasBottomIdx = m.resolveRestoredDockSlot(spec.DockZone, restoredBottomZones)
		}

		sess := m.launchWorkspaceTerminalCustom(folder, spec.FolderPath, spec.AgentID, "", spec.Title, spec.Target, false, dockSlot)
		if sess != nil {
			m.recordRestoredBottomZone(sess, bottomIdx, hasBottomIdx, restoredBottomZones)
			launched++
			if preset.LayoutMode == codews.LayoutCanvas {
				for i := range m.codeWS.Data.Canvas.Windows {
					w := &m.codeWS.Data.Canvas.Windows[i]
					if w.Kind == "term" && w.SessionID == sess.ID {
						if spec.W > 120 {
							w.W = spec.W
						}
						if spec.H > 120 {
							w.H = spec.H
						}
						if spec.X != 0 || spec.Y != 0 {
							w.X = spec.X
							w.Y = spec.Y
						}
						w.StackGroup = spec.StackGroup
						m.fitZoneBoundsToMembers(w.FolderID)
						break
					}
				}
			}
		}
	}

	m.codeWS.Data.Normalize()
	m.saveCodeWorkspaceAsync()
	m.bumpWorkspaceAll()
	m.toast(i18n.T("t_codews_scene_toast_restored"), preset.Name, "success")
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.scene.restore", "workspace", map[string]string{"layout": string(preset.LayoutMode)})
	return true
}

func (m *Module) DeleteWorkspaceScenePreset(id string) {
	kept := make([]codews.ScenePreset, 0, len(m.codeWS.Data.ScenePresets))
	var removedName string
	for _, sp := range m.codeWS.Data.ScenePresets {
		if sp.ID == id {
			removedName = sp.Name
			continue
		}
		kept = append(kept, sp)
	}
	m.codeWS.Data.ScenePresets = kept
	m.saveCodeWorkspaceAsync()
	m.modalRev.Bump()
	if removedName != "" {
		m.toast(i18n.T("t_codews_scene_toast_deleted"), removedName, "info")
	}
}

func (m *Module) OpenScenePresetsModal() {
	pw := m.ensureCWSPower()
	pw.SceneModal.Open = true
	pw.SceneModal.DraftName = ""
	if pw.SceneModal.NameInput != nil && pw.SceneModal.NameInput.Valid() {
		pw.SceneModal.NameInput.Focus()
		pw.SceneModal.NameInput.SetTextSelection(0, math.MaxInt)
	}
	m.bumpOverlayVisibility()
}

func workspaceLayoutDisplayLabel(mode codews.LayoutMode) string {
	switch mode {
	case codews.LayoutBento:
		return i18n.T("t_codews_layout_bento")
	case codews.LayoutCanvas:
		return i18n.T("t_codews_layout_canvas")
	case codews.LayoutStrip:
		return i18n.T("t_codews_layout_strip")
	case codews.LayoutStage:
		return i18n.T("t_codews_layout_stage")
	case codews.LayoutMatrix:
		return i18n.T("t_codews_layout_matrix")
	case codews.LayoutDock:
		return i18n.T("t_codews_layout_dock")
	case codews.LayoutSplitV:
		return i18n.T("t_codews_layout_split_v")
	case codews.LayoutCodeOnly:
		return i18n.T("t_codews_layout_code_only")
	case codews.LayoutTermOnly:
		return i18n.T("t_codews_layout_term_only")
	default:
		return i18n.T("t_codews_layout_split_h")
	}
}

func (m *Module) renderScenePresetsModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.SceneModal.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			pw := m.ensureCWSPower()
			sm := &pw.SceneModal

			mask := uikit.NewDialogMaskLock("cws-scene", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					sm.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-scene-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(43), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 43)

			ui.Column().Key("cws-scene-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(44), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-scene-panel").Selectable().Style(style.Width(m.coreModalWidth(580, 50)), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 540, 24)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_scene_modal_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header bar

					ui.Row().Unselectable().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(15.5, 15.5), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {

							ui.Text(i18n.T("t_codews_scene_modal_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

							ui.Text(i18n.T("t_codews_scene_modal_subtitle")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
						})
						uikit.RenderIconButton(p, "cws-scene-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							sm.Open = false
							m.bumpOverlayVisibility()
						})

					})

					// 2. New scene preset bar

					ui.Row().Style(style.Padding(10, 16), style.Gap(7), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						draftSig := uikit.BindString(&sm.DraftName)
						ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(32), style.Padding(0, 10), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
							inp := ui.TextInputBase(draftSig).
								Placeholder(i18n.T("t_codews_scene_name_placeholder")).
								OnTextKey(func(k ui.TextKey) bool {
									if k.Key == ui.KeyEscape {
										uikit.Action(func() {
											sm.Open = false
											m.bumpOverlayVisibility()
										})()
										return true
									}
									if k.Key == ui.KeyEnter {
										uikit.Action(func() {
											m.SaveCurrentWorkspaceScenePreset(k.Text())
											sm.DraftName = ""
											k.SetText("")
										})()
										return true
									}
									return false
								})
							inp.Key("cws-scene-name").
								AutoFocus().
								Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text)).
								Label(i18n.T("t_codews_scene_name_aria"))
							sm.NameInput = inp
						})
						uikit.RenderPrimaryAction(p, "cws-scene-save", uikit.IconCheck, i18n.T("t_codews_scene_btn_save"), func() {
							m.SaveCurrentWorkspaceScenePreset(sm.DraftName)
							sm.DraftName = ""
							draftSig.Set("")
						})

					})

					// 3. Saved scene presets list (ScrollView mounted outside DynamicOn)
					ui.ScrollView().Key("cws-scene-list-scr").Style(style.Grow(1), style.MinHeight(140), style.MaxHeight(340)).Children(func() {
						ui.Column().Style(style.Padding(10, 14), style.Gap(6)).Children(func() {
							type sceneListKey struct {
								count  int
								hash   uint64
								locale string
							}
							ui.DynamicOn(func() sceneListKey {
								m.modalRev.Track()
								var h uint64 = 14695981039346656037
								for _, sp := range m.codeWS.Data.ScenePresets {
									for i := 0; i < len(sp.ID); i++ {
										h ^= uint64(sp.ID[i])
										h *= 1099511628211
									}
									for i := 0; i < len(sp.Name); i++ {
										h ^= uint64(sp.Name[i])
										h *= 1099511628211
									}
									h ^= uint64(len(sp.TermSpecs))*31 ^ uint64(len(sp.LayoutMode))
									h *= 1099511628211
								}
								return sceneListKey{count: len(m.codeWS.Data.ScenePresets), hash: h, locale: i18n.Active()}
							}, func(sk sceneListKey) {
								if sk.count == 0 {

									ui.Text(i18n.T("t_codews_scene_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted), style.Padding(14, 6))
									return
								}

								for _, sp := range m.codeWS.Data.ScenePresets {
									spCopy := sp

									ui.Row().Key("cws-scene-item-"+spCopy.ID).Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(8), style.Radius(9), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
											ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {

												ui.Text(spCopy.Name).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, workspaceLayoutDisplayLabel(spCopy.LayoutMode))
												uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_codews_scene_terms_badge", i18n.Args{"count": len(spCopy.TermSpecs)}))
											})
											if spCopy.CreatedAt != "" {
												tsText := spCopy.CreatedAt
												if parsed, err := time.Parse(time.RFC3339, spCopy.CreatedAt); err == nil {
													tsText = parsed.Local().Format("2006-01-02 15:04")
												}

												ui.Text(tsText).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
											}
										})
										uikit.RenderPrimaryAction(p, "cws-scene-rest-"+spCopy.ID, uikit.IconPlay, i18n.T("t_codews_scene_btn_restore"), func() {
											sm.Open = false
											m.bumpOverlayVisibility()
											m.RestoreWorkspaceScenePreset(spCopy.ID)
										})

										uikit.RenderPillButton(p, "cws-scene-del-"+spCopy.ID, uikit.IconTrash, i18n.T("t_common_delete"), false, func() {
											m.DeleteWorkspaceScenePreset(spCopy.ID)
										})

									})
								}
							})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Row().Unselectable().Style(style.Padding(9, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.NoShrink(true)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "cws-scene-dismiss", nil, i18n.T("t_common_close"), false, func() {
							sm.Open = false
							m.bumpOverlayVisibility()
						})

					})
				})
			})
		})
	})
}
