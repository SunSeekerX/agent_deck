package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	quickOpenIndexCacheTTL  = 15 * time.Second
	editorAutoReloadHintTTL = 4 * time.Second
	maxEditorFindHighlights = 500
	maxSavedScenePresets    = 30
	maxRestoredSceneTerms   = 8
)

// workspaceContentSearchModalState holds state for the workspace content search (Ctrl+Shift+F) modal.
type workspaceContentSearchModalState struct {
	Open          bool
	Query         string
	LastSearched  string
	ExtFilter     string
	CaseSensitive bool
	UseRegex      bool
	Searching     bool
	ErrMsg        string
	Hits          []codews.ContentSearchHit
	FilesScanned  int
	Truncated     bool
	ElapsedMs     int64
	SelectedIdx   int
	SearchGen     uint64
	QueryInput    ui.Handle
	cancel        context.CancelFunc
}

// codeEditorFindBarState holds state for the inline editor find & replace bar (Ctrl+F).
type codeEditorFindBarState struct {
	Open          bool
	ShowReplace   bool
	Query         string
	ReplaceText   string
	CaseSensitive bool
	TabPath       string
	QueryInput    ui.Handle
	ReplaceInput  ui.Handle

	// Match cache recomputed only on file/buffer-version/query changes.
	cachedPath   string
	cachedBufVer uint64
	cachedQuery  string
	cachedCase   bool
	matches      [][2]int
	currentIdx   int
}

// codeExternalDiffModalState holds state for the external/agent vs local-draft diff modal.
type codeExternalDiffModalState struct {
	Open    bool
	TabPath string
	TabName string
	Split   bool
	OldBuf  *editor.Buffer
	NewBuf  *editor.Buffer
	Diff    *editor.DiffState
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
	Input      ui.Handle
}

// scenePresetsModalState holds state for workspace layout/canvas/dock scene snapshots.
type scenePresetsModalState struct {
	Open      bool
	DraftName string
	NameInput ui.Handle
}

// codeWorkspacePowerState aggregates search, find-bar, external diff, index cache, tree CRUD, and scene preset state.
type codeWorkspacePowerState struct {
	SearchModal    workspaceContentSearchModalState
	FindBar        codeEditorFindBarState
	ExtDiffModal   codeExternalDiffModalState
	FileIndexCache quickOpenFileIndexCache
	TreeModal      treeEntryInputModalState
	SceneModal     scenePresetsModalState
	diskPollBusy   atomic.Bool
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
	return pw.SearchModal.Open || pw.ExtDiffModal.Open || pw.TreeModal.Open || pw.SceneModal.Open
}

// =============================================================================
// 1. Workspace Content Search (Ctrl+Shift+F) and Line/Col Jump
// =============================================================================

// OpenWorkspaceSearchModal opens the workspace-wide full-text search modal (Ctrl+Shift+F).
func (m *Module) OpenWorkspaceSearchModal() {
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	sm.Open = true
	sm.ErrMsg = ""
	sm.QueryInput.SelectAll()
	if strings.TrimSpace(sm.Query) != "" && sm.LastSearched != sm.Query {
		m.runWorkspaceContentSearchAsync()
	}
	m.trackFeature(telemetry.CategoryShortcut, "workspace.search.open", "workspace", nil)
}

func (m *Module) closeWorkspaceSearchModal() {
	pw := m.ensureCWSPower()
	sm := &pw.SearchModal
	if sm.cancel != nil {
		sm.cancel()
		sm.cancel = nil
	}
	sm.Searching = false
	sm.Open = false
}

func (m *Module) runWorkspaceContentSearchAsync() {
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
		return
	}

	opts := codews.ContentSearchOptions{
		Query:         query,
		UseRegex:      sm.UseRegex,
		CaseSensitive: sm.CaseSensitive,
		ExtFilter:     sm.ExtFilter,
		MaxResults:    codews.DefaultContentSearchMaxResults,
	}

	if m.isDemo() {
		res, err := m.searchDemoWorkspaceContent(opts)
		sm.Searching = false
		if err != nil {
			sm.ErrMsg = i18n.Tf("t_codews_search_err_regex", i18n.Args{"err": err.Error()})
			sm.Hits = nil
			return
		}
		sm.Hits = res.Hits
		sm.FilesScanned = res.FilesScanned
		sm.Truncated = res.Truncated
		sm.ElapsedMs = res.ElapsedMs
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
			return
		}
		sm.Hits = res.Hits
		sm.FilesScanned = res.FilesScanned
		sm.Truncated = res.Truncated
		sm.ElapsedMs = res.ElapsedMs
		return
	}

	sm.Searching = true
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
					return
				}
				sm.ErrMsg = i18n.Tf("t_codews_search_err_regex", i18n.Args{"err": err.Error()})
				sm.Hits = nil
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
	m.openWorkspaceFile(absPath)
	clean := filepath.Clean(strings.TrimSpace(absPath))
	for _, tab := range m.codeWS.Tabs {
		if equalPath(tab.Path, clean) {
			if tab.State != nil && !tab.Loading {
				jumpCodeTabToLineCol(tab, line, col)
			} else {
				tab.PendingJumpLine = line
				tab.PendingJumpCol = col
			}
			break
		}
	}
}

func jumpCodeTabToLineCol(tab *codeEditorTab, line, col int) {
	if tab == nil || tab.State == nil || tab.EditBuf == nil {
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
	tab.State.GoTo(editor.Pos{Line: line0, Col: byteCol})
}

func (m *Module) renderWorkspaceSearchModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-search-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(40).Children(func() {
			pw := m.ensureCWSPower()
			sm := &pw.SearchModal
			if !sm.Open {
				return
			}
			back := ui.Box(c.Key("cws-search-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.closeWorkspaceSearchModal()
			}

			_, winH := c.Size()
			modalW := m.coreModalWidth(c, 760, 60)
			maxH := float32(620)
			if winH > 0 && winH-64 < maxH {
				maxH = max(float32(340), winH-64)
			}

			ui.Column(c).Absolute().Left(0).Top(44).Right(0).AlignItems(ui.Center).ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-search-panel")).Selectable().Width(modalW).MaxHeight(maxH).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_search_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header bar
					ui.Row(c).Unselectable().Padding(11, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconSearch).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_codews_search_modal_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "cws-search-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							m.closeWorkspaceSearchModal()
						}
					})

					// 2. Search input & filter toolbar
					prevQ := sm.Query
					prevExt := sm.ExtFilter
					ui.Column(c).Padding(10, 14).Gap(8).Background(p.SurfaceSub).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							box := ui.Row(c).Grow(1).MinWidth(0).Height(32).Padding(0, 10).Gap(6).Radius(7).
								Background(p.Input).Border(1, p.Border).AlignItems(ui.Center)
							box.Children(func() {
								ui.Icon(c, uikit.IconSearch).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
								inp := ui.TextInputBase(c.Key("cws-search-q"), &sm.Query).
									Bind(&sm.QueryInput).Grow(1).MinWidth(0).FontSize(p.FS(12.5)).TextColor(p.Text).
									Placeholder(i18n.T("t_codews_search_placeholder")).Label(i18n.T("t_codews_search_modal_title"))
								inp.OnTextKey(func(k ui.TextKey) bool {
									switch k.Key {
									case ui.KeyEscape:
										m.closeWorkspaceSearchModal()
										return true
									case ui.KeyDown:
										if len(sm.Hits) > 0 {
											sm.SelectedIdx = (sm.SelectedIdx + 1) % len(sm.Hits)
										}
										return true
									case ui.KeyUp:
										if len(sm.Hits) > 0 {
											sm.SelectedIdx = (sm.SelectedIdx - 1 + len(sm.Hits)) % len(sm.Hits)
										}
										return true
									case ui.KeyEnter:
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
										return true
									}
									return false
								})
								if sm.Query != "" {
									clr := ui.ButtonBase(c.Key("cws-search-q-clr")).Size(18, 18).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_clear"))
									clr.Children(func() {
										ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
									})
									if clr.Clicked() {
										sm.Query = ""
										m.runWorkspaceContentSearchAsync()
									}
								}
							})
							if uikit.RenderPrimaryAction(c, p, "cws-search-go", uikit.IconSearch, i18n.T("t_common_search")) {
								m.runWorkspaceContentSearchAsync()
							}
						})

						ui.Row(c).Unselectable().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							if uikit.RenderToggleChip(c, p, "cws-search-case", i18n.T("t_codews_search_case"), sm.CaseSensitive) {
								sm.CaseSensitive = !sm.CaseSensitive
								if strings.TrimSpace(sm.Query) != "" {
									m.runWorkspaceContentSearchAsync()
								}
							}
							if uikit.RenderToggleChip(c, p, "cws-search-regex", i18n.T("t_codews_search_regex"), sm.UseRegex) {
								sm.UseRegex = !sm.UseRegex
								if strings.TrimSpace(sm.Query) != "" {
									m.runWorkspaceContentSearchAsync()
								}
							}
							ui.Row(c).Width(200).Height(26).Padding(0, 8).Radius(6).
								Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
								extInp := ui.TextInputBase(c.Key("cws-search-ext"), &sm.ExtFilter).
									Grow(1).MinWidth(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
									Direction(ui.LeftToRight).
									Placeholder(i18n.T("t_codews_search_ext_placeholder")).Label(i18n.T("t_codews_search_ext_aria"))
								extInp.OnTextKey(func(k ui.TextKey) bool {
									if k.Key == ui.KeyEnter {
										sm.ExtFilter = k.Text()
										m.runWorkspaceContentSearchAsync()
										return true
									}
									if k.Key == ui.KeyEscape {
										m.closeWorkspaceSearchModal()
										return true
									}
									return false
								})
							})

							ui.Spacer(c)

							if sm.Searching {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_codews_search_scanning"))
							} else if sm.LastSearched != "" && sm.ErrMsg == "" {
								ui.Text(c, i18n.Tf("t_codews_search_summary", i18n.Args{
									"hits":  len(sm.Hits),
									"files": sm.FilesScanned,
									"ms":    sm.ElapsedMs,
								})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
								if sm.Truncated {
									uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_codews_search_truncated", i18n.Args{
										"max": codews.DefaultContentSearchMaxResults,
									}))
								}
							}
						})

						if sm.ErrMsg != "" {
							ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Radius(6).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
								ui.Text(c, sm.ErrMsg).FontSize(p.FS(11)).TextColor(p.Danger).Grow(1)
							})
						}
					})

					if (sm.Query != prevQ && len(strings.TrimSpace(sm.Query)) >= 2) || (sm.ExtFilter != prevExt && strings.TrimSpace(sm.Query) != "") {
						m.runWorkspaceContentSearchAsync()
					} else if sm.Query != prevQ && strings.TrimSpace(sm.Query) == "" {
						m.runWorkspaceContentSearchAsync()
					}

					// 3. Result hit list
					ui.Scroll(c).Grow(1).MinHeight(180).MaxHeight(maxH - 155).Children(func() {
						ui.Column(c).Padding(6, 10).Gap(3).Children(func() {
							if strings.TrimSpace(sm.Query) == "" {
								ui.Text(c, i18n.T("t_codews_search_empty_hint")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(18, 12)
								return
							}
							if len(sm.Hits) == 0 && !sm.Searching && sm.ErrMsg == "" {
								ui.Text(c, i18n.T("t_codews_search_no_hits")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(18, 12)
								return
							}
							if sm.SelectedIdx < 0 || sm.SelectedIdx >= len(sm.Hits) {
								sm.SelectedIdx = 0
							}
							for idx, hit := range sm.Hits {
								hCopy := hit
								isSel := idx == sm.SelectedIdx
								row := ui.ButtonBase(c.Key(fmt.Sprintf("ws-search-hit-%d-%s-%d-%d", idx, hCopy.AbsPath, hCopy.Line, hCopy.Col))).
									FillWidth().Padding(7, 10).Radius(7).Justify(ui.Start).AlignItems(ui.Center).Gap(8).
									Cursor(ui.CursorPointer).Label(hCopy.RelPath)
								if isSel {
									row.Background(p.AccentSoft).Border(1, p.AccentBorder)
								} else if row.Hovered() {
									row.Background(p.CardHover)
								}
								row.Children(func() {
									m.renderFileIcon(c, p, filepath.Base(hCopy.AbsPath), 14)
									ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
											locPath := hCopy.RelPath
											if hCopy.FolderName != "" {
												locPath = hCopy.FolderName + "/" + hCopy.RelPath
											}
											ui.Text(c, locPath).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("L%d:%d", hCopy.Line, hCopy.Col))
										})
										ui.Text(c, hCopy.LineText).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).
											TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
									})
								})
								if row.Clicked() {
									m.closeWorkspaceSearchModal()
									m.openWorkspaceFileAtLine(hCopy.AbsPath, hCopy.Line, hCopy.Col)
								}
							}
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
	Path        string
	LoadGen     uint64
	ModTime     time.Time
	Size        int64
	DiskContent string
	DiskLoaded  bool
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
		if t == nil || t.Path == "" || t.Loading || t.Saving || t.TooLarge || t.IsBinary || t.LoadErr != "" {
			continue
		}
		snaps = append(snaps, codeTabDiskSnap{
			Path:        t.Path,
			LoadGen:     t.LoadGen,
			ModTime:     t.ModTime,
			Size:        t.Size,
			DiskContent: t.DiskContent,
			DiskLoaded:  t.DiskLoaded,
		})
	}
	if len(snaps) == 0 {
		pw.diskPollBusy.Store(false)
		return
	}

	runScan := func() []codeTabDiskDelta {
		var deltas []codeTabDiskDelta
		for _, s := range snaps {
			info, err := os.Stat(s.Path)
			if err != nil || info.IsDir() {
				continue
			}
			if !s.ModTime.IsZero() && info.ModTime().Equal(s.ModTime) && info.Size() == s.Size {
				continue
			}
			res, rerr := codews.ReadEditableTextFile(s.Path, codews.DefaultMaxEditableFileBytes)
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
			tab.AutoReloadedAt = time.Now()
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
	tab.AutoReloadedAt = time.Now()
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
	tab.ExternalChanged = false
	tab.ExternalDiskContent = ""
	tab.ExternalModTime = time.Time{}
	tab.ExternalSize = 0
	m.toast(i18n.T("t_codews_ext_toast_kept_draft"), tab.Name, "info")
}

func (m *Module) openExternalDiffModalForTab(tab *codeEditorTab) {
	if tab == nil || !tab.ExternalChanged || tab.EditBuf == nil {
		return
	}
	pw := m.ensureCWSPower()
	oldBuf := editor.NewBuffer(tab.ExternalDiskContent)
	newBuf := editor.NewBuffer(tab.EditBuf.String())
	lang := editor.LanguageForText(tab.Name, tab.ExternalDiskContent)
	oldBuf.SetLanguage(lang)
	newBuf.SetLanguage(lang)
	layout := editor.DiffUnified
	if pw.ExtDiffModal.Split {
		layout = editor.DiffSplit
	}
	pw.ExtDiffModal = codeExternalDiffModalState{
		Open:    true,
		TabPath: tab.Path,
		TabName: tab.Name,
		Split:   pw.ExtDiffModal.Split,
		OldBuf:  oldBuf,
		NewBuf:  newBuf,
		Diff: &editor.DiffState{
			Old:      oldBuf,
			New:      newBuf,
			Layout:   layout,
			Editable: false,
			Wrap:     tab.SoftWrap,
		},
	}
}

func (m *Module) renderCodeTabExternalConflictBanner(c *ui.Context, p uikit.Palette, tab *codeEditorTab) {
	if tab == nil || !tab.ExternalChanged {
		return
	}
	ui.Row(c.Key("cws-ext-conflict-"+tab.Path)).Unselectable().Padding(6, 10).Gap(7).AlignItems(ui.Center).Wrap().
		Background(p.WarningSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.45)).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Warning).Shrink(0)
		ui.Text(c, i18n.T("t_codews_ext_conflict_banner")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).MinWidth(160)
		if uikit.RenderPrimaryAction(c, p, "cws-ext-use-disk", uikit.IconRefresh, i18n.T("t_codews_ext_btn_use_disk")) {
			m.applyExternalDiskLatestToTab(tab)
		}
		if uikit.RenderPillButton(c, p, "cws-ext-keep-draft", uikit.IconCheck, i18n.T("t_codews_ext_btn_keep_draft"), false) {
			m.keepLocalDraftAgainstExternalTab(tab)
		}
		if uikit.RenderPillButton(c, p, "cws-ext-compare", uikit.IconDiff, i18n.T("t_codews_ext_btn_compare"), false) {
			m.openExternalDiffModalForTab(tab)
		}
	})
}

func (m *Module) renderExternalDiffModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-extdiff-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(41).Children(func() {
			pw := m.ensureCWSPower()
			dm := &pw.ExtDiffModal
			if !dm.Open || dm.Diff == nil {
				return
			}
			back := ui.Box(c.Key("cws-extdiff-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				dm.Open = false
			}

			winW, winH := c.Size()
			modalW := m.coreModalWidth(c, 880, 60)
			if winW > 0 && winW-48 < modalW {
				modalW = max(float32(420), winW-48)
			}
			modalH := float32(640)
			if winH > 0 && winH-64 < modalH {
				modalH = max(float32(360), winH-64)
			}

			var targetTab *codeEditorTab
			for _, t := range m.codeWS.Tabs {
				if t != nil && equalPath(t.Path, dm.TabPath) {
					targetTab = t
					break
				}
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-extdiff-panel")).Selectable().Width(modalW).Height(modalH).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_ext_diff_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(11, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconDiff).Size(15, 15).TextColor(p.Warning).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, i18n.T("t_codews_ext_diff_title")+" · "+dm.TabName).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
							ui.Text(c, i18n.T("t_codews_ext_diff_subtitle")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
						})
						if uikit.RenderToggleChip(c, p, "cws-extdiff-uni", i18n.T("t_codews_ext_diff_unified"), !dm.Split) {
							dm.Split = false
							dm.Diff.Layout = editor.DiffUnified
						}
						if uikit.RenderToggleChip(c, p, "cws-extdiff-spl", i18n.T("t_codews_ext_diff_split"), dm.Split) {
							dm.Split = true
							dm.Diff.Layout = editor.DiffSplit
						}
						if uikit.RenderIconButton(c, p, "cws-extdiff-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							dm.Open = false
						}
					})

					dm.Diff.Font = ui.Font{Family: p.Mono(), Size: p.FS(12.5), Weight: p.MonoWeight()}
					ui.Column(c).Grow(1).MinHeight(0).FillWidth().Direction(ui.LeftToRight).Children(func() {
						editor.DiffView(c.Key("cws-extdiff-view-"+dm.TabPath), dm.Diff).Grow(1).FillWidth()
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Shrink(0).Children(func() {
						ui.Spacer(c)
						if targetTab != nil && targetTab.ExternalChanged {
							if uikit.RenderPrimaryAction(c, p, "cws-extdiff-use", uikit.IconRefresh, i18n.T("t_codews_ext_btn_use_disk")) {
								m.applyExternalDiskLatestToTab(targetTab)
								dm.Open = false
							}
							if uikit.RenderPillButton(c, p, "cws-extdiff-keep", uikit.IconCheck, i18n.T("t_codews_ext_btn_keep_draft"), false) {
								m.keepLocalDraftAgainstExternalTab(targetTab)
								dm.Open = false
							}
						}
						if uikit.RenderPillButton(c, p, "cws-extdiff-cancel", nil, i18n.T("t_common_close"), false) {
							dm.Open = false
						}
					})
				})
			})
		})
	})
}

// =============================================================================
// 3. Inline Editor Find & Replace Bar (Ctrl+F)
// =============================================================================

// OpenCodeEditorFindBar opens the inline find/replace bar for the active code tab.
func (m *Module) OpenCodeEditorFindBar() {
	tab := m.activeCodeTab()
	if tab == nil || tab.State == nil || tab.EditBuf == nil {
		return
	}
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	fb.Open = true
	fb.TabPath = tab.Path
	if sel := tab.State.SelectedText(); sel != "" && len(sel) <= 120 && !strings.ContainsAny(sel, "\r\n") {
		fb.Query = sel
	}
	fb.QueryInput.SelectAll()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.editor.find", "workspace", nil)
}

func (m *Module) closeCodeEditorFindBar() {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	if !fb.Open {
		return
	}
	fb.Open = false
	for _, t := range m.codeWS.Tabs {
		if t != nil && t.State != nil && len(t.State.TextBackgrounds) > 0 {
			t.State.TextBackgrounds = nil
		}
	}
	fb.cachedPath = ""
	fb.matches = nil
}

func findAllBufferByteMatches(text, query string, caseSensitive bool) [][2]int {
	if text == "" || query == "" {
		return nil
	}
	var out [][2]int
	if caseSensitive {
		qLen := len(query)
		for pos := 0; pos <= len(text)-qLen; {
			rel := strings.Index(text[pos:], query)
			if rel < 0 {
				break
			}
			idx := pos + rel
			out = append(out, [2]int{idx, idx + qLen})
			pos = idx + qLen
		}
		return out
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return nil
	}
	raw := re.FindAllStringIndex(text, -1)
	if len(raw) == 0 {
		return nil
	}
	out = make([][2]int, 0, len(raw))
	for _, pair := range raw {
		if len(pair) == 2 && pair[1] > pair[0] {
			out = append(out, [2]int{pair[0], pair[1]})
		}
	}
	return out
}

func (m *Module) syncCodeTabFindMatches(p uikit.Palette, tab *codeEditorTab, forceHighlights bool) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	if tab == nil || tab.EditBuf == nil || tab.State == nil {
		return
	}
	ver := tab.EditBuf.Version()
	changed := fb.cachedPath != tab.Path || fb.cachedBufVer != ver || fb.cachedQuery != fb.Query || fb.cachedCase != fb.CaseSensitive
	if changed {
		fb.cachedPath = tab.Path
		fb.cachedBufVer = ver
		fb.cachedQuery = fb.Query
		fb.cachedCase = fb.CaseSensitive
		if fb.Query == "" {
			fb.matches = nil
			fb.currentIdx = 0
		} else {
			fb.matches = findAllBufferByteMatches(tab.EditBuf.String(), fb.Query, fb.CaseSensitive)
			if len(fb.matches) == 0 {
				fb.currentIdx = 0
			} else if fb.currentIdx < 0 || fb.currentIdx >= len(fb.matches) {
				curOff := tab.State.Cursor()
				fb.currentIdx = 0
				for i, match := range fb.matches {
					if match[0] >= curOff {
						fb.currentIdx = i
						break
					}
				}
			}
		}
		forceHighlights = true
	}
	if forceHighlights {
		m.applyCodeTabFindHighlights(p, tab)
	}
}

func (m *Module) applyCodeTabFindHighlights(p uikit.Palette, tab *codeEditorTab) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	if tab == nil || tab.State == nil {
		return
	}
	if len(fb.matches) == 0 {
		tab.State.TextBackgrounds = nil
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
		col := p.Accent.Alpha(0.22)
		if i == fb.currentIdx {
			col = p.Warning.Alpha(0.45)
			activeAdded = true
		}
		bgs = append(bgs, editor.TextBackground{Start: match[0], End: match[1], Color: col})
	}
	if !activeAdded && fb.currentIdx >= 0 && fb.currentIdx < len(fb.matches) {
		match := fb.matches[fb.currentIdx]
		bgs = append(bgs, editor.TextBackground{Start: match[0], End: match[1], Color: p.Warning.Alpha(0.45)})
	}
	tab.State.TextBackgrounds = bgs
}

func (m *Module) stepCodeTabFindMatch(p uikit.Palette, tab *codeEditorTab, delta int) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	m.syncCodeTabFindMatches(p, tab, false)
	if len(fb.matches) == 0 || tab == nil || tab.State == nil || tab.EditBuf == nil {
		return
	}
	n := len(fb.matches)
	fb.currentIdx = (fb.currentIdx + delta%n + n) % n
	match := fb.matches[fb.currentIdx]
	tab.State.GoTo(tab.EditBuf.Pos(match[0]))
	tab.State.Select(match[0], match[1])
	m.applyCodeTabFindHighlights(p, tab)
}

func (m *Module) replaceCurrentCodeTabMatch(p uikit.Palette, tab *codeEditorTab) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	m.syncCodeTabFindMatches(p, tab, false)
	if len(fb.matches) == 0 || tab == nil || tab.EditBuf == nil || tab.State == nil {
		return
	}
	if fb.currentIdx < 0 || fb.currentIdx >= len(fb.matches) {
		fb.currentIdx = 0
	}
	match := fb.matches[fb.currentIdx]
	tab.EditBuf.Edit(editor.Edit{Start: match[0], End: match[1], Text: fb.ReplaceText})
	m.syncCodeTabFindMatches(p, tab, true)
	if len(fb.matches) > 0 {
		if fb.currentIdx >= len(fb.matches) {
			fb.currentIdx = 0
		}
		nextM := fb.matches[fb.currentIdx]
		tab.State.GoTo(tab.EditBuf.Pos(nextM[0]))
		tab.State.Select(nextM[0], nextM[1])
		m.applyCodeTabFindHighlights(p, tab)
	}
}

func (m *Module) replaceAllCodeTabMatches(p uikit.Palette, tab *codeEditorTab) {
	pw := m.ensureCWSPower()
	fb := &pw.FindBar
	m.syncCodeTabFindMatches(p, tab, false)
	if len(fb.matches) == 0 || tab == nil || tab.EditBuf == nil {
		return
	}
	count := len(fb.matches)
	edits := make([]editor.Edit, count)
	for i, match := range fb.matches {
		edits[i] = editor.Edit{Start: match[0], End: match[1], Text: fb.ReplaceText}
	}
	tab.EditBuf.Edit(edits...)
	m.syncCodeTabFindMatches(p, tab, true)
	m.toast(i18n.Tf("t_codews_find_toast_replaced_all", i18n.Args{"count": count}), tab.Name, "success")
}

func (m *Module) renderCodeTabFindReplaceBar(c *ui.Context, p uikit.Palette, tab *codeEditorTab) {
	if m.cwsPower == nil || !m.cwsPower.FindBar.Open || tab == nil || tab.State == nil || tab.EditBuf == nil {
		return
	}
	fb := &m.cwsPower.FindBar
	if fb.TabPath != tab.Path {
		fb.TabPath = tab.Path
	}
	m.syncCodeTabFindMatches(p, tab, false)

	ui.Column(c.Key("cws-findbar")).Unselectable().Padding(6, 10).Gap(5).
		Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		// Row 1: find input + count + prev/next + case + replace toggle + close
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Row(c).Grow(1).MinWidth(170).Height(28).Padding(0, 8).Gap(6).Radius(6).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
				qInp := ui.TextInputBase(c.Key("cws-find-q"), &fb.Query).
					Bind(&fb.QueryInput).Grow(1).MinWidth(0).FontSize(p.FS(12)).TextColor(p.Text).
					Placeholder(i18n.T("t_codews_find_placeholder")).Label(i18n.T("t_codews_find_aria"))
				qInp.OnTextKey(func(k ui.TextKey) bool {
					switch k.Key {
					case ui.KeyEscape:
						m.closeCodeEditorFindBar()
						return true
					case ui.KeyEnter:
						fb.Query = k.Text()
						if k.Mods&ui.Shift != 0 {
							m.stepCodeTabFindMatch(p, tab, -1)
						} else {
							m.stepCodeTabFindMatch(p, tab, 1)
						}
						return true
					}
					return false
				})
				if fb.Query != "" {
					var cntLbl string
					cntCol := p.TextMuted
					if len(fb.matches) == 0 {
						cntLbl = i18n.T("t_codews_find_no_match")
						cntCol = p.Warning
					} else {
						cntLbl = i18n.Tf("t_codews_find_count", i18n.Args{
							"cur":   fb.currentIdx + 1,
							"total": len(fb.matches),
						})
					}
					ui.Text(c, cntLbl).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(cntCol).Shrink(0).SingleLine()
				}
			})

			if uikit.RenderPillButton(c, p, "cws-find-prev", uikit.IconChevronLeft, i18n.T("t_codews_find_prev"), false) {
				m.stepCodeTabFindMatch(p, tab, -1)
			}
			if uikit.RenderPillButton(c, p, "cws-find-next", uikit.IconChevronRight, i18n.T("t_codews_find_next"), false) {
				m.stepCodeTabFindMatch(p, tab, 1)
			}
			if uikit.RenderToggleChip(c, p, "cws-find-case", i18n.T("t_codews_search_case"), fb.CaseSensitive) {
				fb.CaseSensitive = !fb.CaseSensitive
				m.syncCodeTabFindMatches(p, tab, true)
			}
			if uikit.RenderToggleChip(c, p, "cws-find-rep-tgl", i18n.T("t_codews_find_replace_toggle"), fb.ShowReplace) {
				fb.ShowReplace = !fb.ShowReplace
			}
			if uikit.RenderIconButton(c, p, "cws-find-close", uikit.IconClose, i18n.T("t_common_close"), false) {
				m.closeCodeEditorFindBar()
			}
		})

		// Row 2: replace input + replace one + replace all
		if fb.ShowReplace {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Row(c).Grow(1).MinWidth(170).Height(28).Padding(0, 8).Gap(6).Radius(6).
					Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconEdit).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
					rInp := ui.TextInputBase(c.Key("cws-find-rep"), &fb.ReplaceText).
						Bind(&fb.ReplaceInput).Grow(1).MinWidth(0).FontSize(p.FS(12)).TextColor(p.Text).
						Placeholder(i18n.T("t_codews_replace_placeholder")).Label(i18n.T("t_codews_replace_aria"))
					rInp.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							m.closeCodeEditorFindBar()
							return true
						}
						if k.Key == ui.KeyEnter {
							fb.ReplaceText = k.Text()
							m.replaceCurrentCodeTabMatch(p, tab)
							return true
						}
						return false
					})
				})
				if uikit.RenderPillButton(c, p, "cws-find-rep-one", uikit.IconCheck, i18n.T("t_codews_find_btn_replace_one"), false) {
					m.replaceCurrentCodeTabMatch(p, tab)
				}
				if uikit.RenderPrimaryAction(c, p, "cws-find-rep-all", uikit.IconRefresh, i18n.T("t_codews_find_btn_replace_all")) {
					m.replaceAllCodeTabMatches(p, tab)
				}
			})
		}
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

	fresh := cache.Fingerprint == fp &&
		cache.DirCacheGen == gen &&
		!cache.BuiltAt.IsZero() &&
		time.Since(cache.BuiltAt) < quickOpenIndexCacheTTL

	if fresh {
		m.codeWS.QuickOpen.Hits = codews.FilterCachedWorkspaceFiles(cache.Items, query, 45)
		m.codeWS.QuickOpen.Searching = false
		return
	}

	if cache.Fingerprint == fp && len(cache.Items) > 0 {
		m.codeWS.QuickOpen.Hits = codews.FilterCachedWorkspaceFiles(cache.Items, query, 45)
	}

	if !m.shouldRunWorkspaceIOAsync() {
		items := codews.CollectWorkspaceFiles(context.Background(), folders, 1500)
		cache.Fingerprint = fp
		cache.DirCacheGen = gen
		cache.BuiltAt = time.Now()
		cache.Items = items
		cache.Building = false
		m.codeWS.QuickOpen.Hits = codews.FilterCachedWorkspaceFiles(items, query, 45)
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
				m.codeWS.QuickOpen.Hits = codews.FilterCachedWorkspaceFiles(items, m.codeWS.QuickOpen.Query, 45)
				m.codeWS.QuickOpen.Searching = false
				if m.codeWS.QuickOpen.SelectedIdx >= len(m.codeWS.QuickOpen.Hits) {
					m.codeWS.QuickOpen.SelectedIdx = 0
				}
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
	pw.TreeModal.Input.SelectAll()
}

func (m *Module) OpenTreeNewFolderModal(parentDir string) {
	pw := m.ensureCWSPower()
	pw.TreeModal = treeEntryInputModalState{
		Open:      true,
		Mode:      treeEntryModeNewFolder,
		ParentDir: filepath.Clean(parentDir),
	}
	pw.TreeModal.Input.SelectAll()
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
	pw.TreeModal.Input.SelectAll()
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
		if m.codeWS.Data.ExpandedDirs[clean] {
			m.ensureDirLoaded(clean)
		}
	}
}

func (m *Module) ToggleWorkspaceShowHiddenFiles() {
	m.codeWS.Data.ShowHiddenFiles = !m.codeWS.Data.ShowHiddenFiles
	m.codeWS.DirCacheGen++
	m.codeWS.DirCache = map[string][]codews.DirEntry{}
	m.codeWS.DirLoading = map[string]bool{}
	m.codeWS.DirErrors = map[string]string{}
	for dirPath, exp := range m.codeWS.Data.ExpandedDirs {
		if exp {
			m.ensureDirLoaded(dirPath)
		}
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategorySwitch, "workspace.tree.show_hidden", "workspace", nil)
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
			m.toast(i18n.T("t_codews_tree_toast_created_file"), filepath.Base(newPath), "success")
		}
		if !m.shouldRunWorkspaceIOAsync() {
			finishCreate(runCreate())
			return
		}
		tm.Busy = true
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
				return
			}
			tm.Open = false
			m.codeWS.Data.ExpandedDirs[parentDir] = true
			m.codeWS.Data.ExpandedDirs[newPath] = true
			m.invalidateTreeDirAndReload(parentDir, filepath.Dir(newPath), newPath)
			m.toast(i18n.T("t_codews_tree_toast_created_folder"), filepath.Base(newPath), "success")
		}
		if !m.shouldRunWorkspaceIOAsync() {
			finishMkdir(runMkdir())
			return
		}
		tm.Busy = true
		go func() {
			err := runMkdir()
			m.updateUI(func() { finishMkdir(err) })
		}()

	case treeEntryModeRename:
		if equalPath(oldPath, newPath) && filepath.Base(oldPath) == filepath.Base(newPath) {
			tm.Open = false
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
			m.toast(i18n.T("t_codews_tree_toast_renamed"), filepath.Base(newPath), "success")
		}
		finishRename := func(err error) {
			tm.Busy = false
			if err != nil {
				tm.ErrMsg = err.Error()
				m.handlePossibleFileLockError(err, oldPath, opLabel, func() error {
					rerr := runRename()
					if rerr == nil {
						m.updateUI(func() {
							tm.Open = false
							applyRenameUI()
						})
					}
					return rerr
				})
				return
			}
			tm.Open = false
			applyRenameUI()
		}
		if !m.shouldRunWorkspaceIOAsync() {
			finishRename(runRename())
			return
		}
		tm.Busy = true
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
	for _, tab := range m.codeWS.Tabs {
		if tab == nil {
			continue
		}
		if next, ok := remapOne(tab.Path); ok {
			tab.Path = next
			tab.Name = filepath.Base(next)
			for _, f := range m.codeWS.Data.Folders {
				if rel, err := filepath.Rel(f.Path, next); err == nil && !strings.HasPrefix(rel, "..") {
					tab.RelPath = f.Name + "/" + filepath.ToSlash(rel)
					break
				}
			}
		}
	}
	if next, ok := remapOne(m.codeWS.ActiveTabPath); ok {
		m.codeWS.ActiveTabPath = next
	}
	if len(m.codeWS.Data.ExpandedDirs) > 0 {
		nextExp := make(map[string]bool, len(m.codeWS.Data.ExpandedDirs))
		for k, v := range m.codeWS.Data.ExpandedDirs {
			if !v {
				continue
			}
			if nk, ok := remapOne(k); ok {
				nextExp[nk] = true
			} else {
				nextExp[k] = true
			}
		}
		m.codeWS.Data.ExpandedDirs = nextExp
	}
	m.saveCodeWorkspaceAsync()
}

func (m *Module) cleanupWorkspacePathsAfterDelete(targetPath string, isDir bool) {
	matches := func(p string) bool {
		if equalPath(p, targetPath) {
			return true
		}
		return isDir && pathWithinDir(p, targetPath)
	}
	kept := make([]*codeEditorTab, 0, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		if t != nil && matches(t.Path) {
			continue
		}
		kept = append(kept, t)
	}
	m.codeWS.Tabs = kept
	if matches(m.codeWS.ActiveTabPath) {
		if len(kept) > 0 {
			m.codeWS.ActiveTabPath = kept[0].Path
		} else {
			m.codeWS.ActiveTabPath = ""
		}
	}
	for k := range m.codeWS.Data.ExpandedDirs {
		if matches(k) {
			delete(m.codeWS.Data.ExpandedDirs, k)
		}
	}
	m.invalidateTreeDirAndReload(filepath.Dir(targetPath))
	m.saveCodeWorkspaceAsync()
}

// ConfirmDeleteTreeEntry asks confirmation before recycling (Windows local) or deleting (WSL/UNC) a tree entry.
func (m *Module) ConfirmDeleteTreeEntry(targetPath string, isDir bool) {
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	if clean == "" || clean == "." {
		return
	}
	name := filepath.Base(clean)
	distro, unixPath, isWSLUNC := envscan.ToWSLUnixPath(clean)
	permanent := isWSLUNC || strings.HasPrefix(clean, `\\`)

	titleKey := "t_codews_tree_confirm_recycle_title"
	msgKey := "t_codews_tree_confirm_recycle_msg"
	confirmKey := "t_disk_action_recycle"
	if permanent {
		titleKey = "t_codews_tree_confirm_delete_title"
		msgKey = "t_codews_tree_confirm_delete_msg"
		confirmKey = "t_disk_action_delete_perm"
	}

	m.confirm(host.ConfirmSpec{
		Title:        i18n.T(titleKey),
		Message:      i18n.Tf(msgKey, i18n.Args{"name": name, "path": clean}),
		ConfirmLabel: i18n.T(confirmKey),
		Danger:       true,
		OnConfirm: func() {
			m.executeDeleteTreeEntryAsync(clean, isDir, isWSLUNC, distro, unixPath, permanent)
		},
	})
}

func (m *Module) executeDeleteTreeEntryAsync(cleanPath string, isDir, isWSLUNC bool, wslDistro, wslUnixPath string, permanent bool) {
	name := filepath.Base(cleanPath)
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), name, "info")
		return
	}

	opLabel := i18n.T("t_codews_tree_op_delete")
	runDelete := func() error {
		err := deleteWorkspaceTreeEntry(context.Background(), cleanPath, isWSLUNC, wslDistro, wslUnixPath, permanent)
		if err != nil {
			return filelock.WrapIfLocked(cleanPath, opLabel, err)
		}
		return nil
	}

	handleResult := func(err error) {
		if err == nil {
			m.cleanupWorkspacePathsAfterDelete(cleanPath, isDir)
			m.toast(i18n.T("t_codews_tree_toast_deleted"), name, "success")
			return
		}
		m.toast(i18n.T("t_codews_tree_toast_op_failed"), err.Error(), "error")
		if !isWSLUNC {
			retryLabel := i18n.T("t_disk_action_recycle")
			if permanent {
				retryLabel = i18n.T("t_disk_action_delete_perm")
			}
			m.openFileLock(host.FileLockSpec{
				Path:       cleanPath,
				Operation:  opLabel,
				RetryLabel: retryLabel,
				RetryAction: func() error {
					rerr := deleteWorkspaceTreeEntry(context.Background(), cleanPath, isWSLUNC, wslDistro, wslUnixPath, permanent)
					if rerr == nil {
						m.updateUI(func() {
							m.cleanupWorkspacePathsAfterDelete(cleanPath, isDir)
							m.toast(i18n.T("t_codews_tree_toast_deleted"), name, "success")
						})
					}
					return rerr
				},
			})
		}
	}

	if !m.shouldRunWorkspaceIOAsync() {
		handleResult(runDelete())
		return
	}
	go func() {
		err := runDelete()
		m.updateUI(func() { handleResult(err) })
	}()
}

func (m *Module) CopyTreeEntryPath(folderRoot, targetPath string, relative bool) {
	val := targetPath
	if relative && folderRoot != "" {
		if rel, err := filepath.Rel(folderRoot, targetPath); err == nil && !strings.HasPrefix(rel, "..") {
			val = filepath.ToSlash(rel)
		}
	}
	m.copyToClipboard(val)
	m.toast(i18n.T("t_common_copied"), filepath.Base(targetPath), "info")
}

func (m *Module) RevealTreeEntryInExplorer(targetPath string) {
	if err := registry.OpenInExplorer(targetPath); err != nil {
		m.toast(i18n.T("t_common_open_dir_failed"), err.Error(), "error")
	}
}

func (m *Module) LaunchAgentTerminalInDir(folderID, dirPath, agentID, targetOverride string) {
	cleanDir := filepath.Clean(strings.TrimSpace(dirPath))
	if cleanDir == "" || cleanDir == "." {
		return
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
	}
	if strings.TrimSpace(agentID) == "" {
		agentID = firstNonEmpty(m.cfg().Terminal.DefaultAgentPreset, "claude")
	}
	target := strings.TrimSpace(targetOverride)
	if target == "" {
		if distro, _, ok := envscan.ToWSLUnixPath(cleanDir); ok && distro != "" {
			target = "wsl:" + distro
		}
	}
	_ = m.launchWorkspaceTerminalCustom(folder, cleanDir, agentID, "", "", target, false, "")
}

func (m *Module) renderTreeEntryInputModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-tree-crud-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(42).Children(func() {
			pw := m.ensureCWSPower()
			tm := &pw.TreeModal
			if !tm.Open {
				return
			}
			back := ui.Box(c.Key("cws-tree-crud-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !tm.Busy {
				tm.Open = false
			}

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

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-tree-crud-panel")).Selectable().Width(m.coreModalWidth(c, 440, 30)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T(titleKey)).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, titleIcon).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T(titleKey)).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "cws-tree-crud-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !tm.Busy {
							tm.Open = false
						}
					})

					ui.Column(c).Disabled(tm.Busy).Padding(14, 16).Gap(9).Children(func() {
						ui.Text(c, tm.ParentDir).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
							TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
						uikit.RenderFieldLabel(c, p, i18n.T("t_codews_tree_modal_name_label"), "")
						box := ui.Row(c).FillWidth().Height(32).Padding(0, 10).Radius(7).
							Background(p.Input).Border(1, p.Border).AlignItems(ui.Center)
						box.Children(func() {
							inp := ui.TextInputBase(c.Key("cws-tree-crud-inp"), &tm.Value).
								Bind(&tm.Input).Grow(1).MinWidth(0).FontSize(p.FS(12.5)).TextColor(p.Text).
								Placeholder(i18n.T(phKey)).Label(i18n.T("t_codews_tree_modal_name_label"))
							inp.OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape && !tm.Busy {
									tm.Open = false
									return true
								}
								if k.Key == ui.KeyEnter && !tm.Busy {
									tm.Value = k.Text()
									m.commitTreeEntryInputModal()
									return true
								}
								return false
							})
						})
						if tm.ErrMsg != "" {
							ui.Text(c, tm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Disabled(tm.Busy).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "cws-tree-crud-cancel", nil, i18n.T("t_common_cancel"), false) && !tm.Busy {
							tm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "cws-tree-crud-ok", uikit.IconCheck, i18n.T(submitKey)) && !tm.Busy {
							m.commitTreeEntryInputModal()
						}
					})
				})
			})
		})
	})
}

// =============================================================================
// 6. Project Workspace Sync + Scene Presets
// =============================================================================

func (m *Module) matchWorkspaceFolderProjectID(folderPath string) string {
	p := strings.TrimSpace(folderPath)
	if p == "" {
		return ""
	}
	if id := m.matchProjectIDByDir(p); id != "" {
		return id
	}
	if distro, unixPath, ok := envscan.ToWSLUnixPath(p); ok {
		cleanUnix := strings.ToLower(strings.TrimRight(unixPath, "/"))
		for _, w := range m.term.Workspaces {
			if wd := strings.TrimSpace(w.WindowsDir); wd != "" && equalPath(wd, p) {
				return w.ID
			}
			if ld := strings.TrimSpace(w.WSLDir); ld != "" {
				lLow := strings.ToLower(strings.TrimRight(ld, "/"))
				if (w.WSLDistro == "" || strings.EqualFold(w.WSLDistro, distro)) &&
					(cleanUnix == lLow || strings.HasPrefix(cleanUnix, lLow+"/")) {
					return w.ID
				}
			}
		}
	}
	return ""
}

// syncWorkspaceFoldersToTerminalProjects aligns workspace folders with termkit.ProjectWorkspace entries.
func (m *Module) syncWorkspaceFoldersToTerminalProjects() {
	if len(m.codeWS.Data.Folders) == 0 {
		return
	}
	changed := false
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
		changed = true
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

	if changed && !m.isDemo() && m.writable() {
		m.saveTerminalWorkspacesAsync()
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

	dockZoneBySession := map[string]string{}
	for stIdx, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		for _, sid := range st.Order {
			dockZoneBySession[sid] = fmt.Sprintf("top:%d", stIdx)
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

	m.codeWS.Data.LayoutMode = preset.LayoutMode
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
		if preset.LayoutMode == codews.LayoutDock {
			if strings.HasPrefix(spec.DockZone, "top:") {
				if idx, err := strconv.Atoi(strings.TrimPrefix(spec.DockZone, "top:")); err == nil && idx >= 0 && idx < len(m.codeWS.DockTopStacks) && m.codeWS.DockTopStacks[idx] != nil {
					dockSlot = "top:" + m.codeWS.DockTopStacks[idx].ID
				} else {
					dockSlot = "top"
				}
			} else if spec.DockZone == "bottom" || spec.DockZone == "top" {
				dockSlot = spec.DockZone
			}
		}

		sess := m.launchWorkspaceTerminalCustom(folder, spec.FolderPath, spec.AgentID, "", spec.Title, spec.Target, false, dockSlot)
		if sess != nil {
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
	if removedName != "" {
		m.toast(i18n.T("t_codews_scene_toast_deleted"), removedName, "info")
	}
}

func (m *Module) OpenScenePresetsModal() {
	pw := m.ensureCWSPower()
	pw.SceneModal.Open = true
	pw.SceneModal.DraftName = ""
	pw.SceneModal.NameInput.SelectAll()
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

func (m *Module) renderScenePresetsModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-scene-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(43).Children(func() {
			pw := m.ensureCWSPower()
			sm := &pw.SceneModal
			if !sm.Open {
				return
			}
			back := ui.Box(c.Key("cws-scene-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				sm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-scene-panel")).Selectable().Width(m.coreModalWidth(c, 580, 50)).MaxHeight(540).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_scene_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header bar
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconArchive).Size(15.5, 15.5).TextColor(p.Accent).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, i18n.T("t_codews_scene_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
							ui.Text(c, i18n.T("t_codews_scene_modal_subtitle")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
						})
						if uikit.RenderIconButton(c, p, "cws-scene-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							sm.Open = false
						}
					})

					// 2. New scene preset bar
					ui.Row(c).Padding(10, 16).Gap(7).AlignItems(ui.Center).Background(p.SurfaceSub).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Row(c).Grow(1).MinWidth(0).Height(32).Padding(0, 10).Radius(7).
							Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
							inp := ui.TextInputBase(c.Key("cws-scene-name"), &sm.DraftName).
								Bind(&sm.NameInput).Grow(1).MinWidth(0).FontSize(p.FS(12)).TextColor(p.Text).
								Placeholder(i18n.T("t_codews_scene_name_placeholder")).Label(i18n.T("t_codews_scene_name_aria"))
							inp.OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape {
									sm.Open = false
									return true
								}
								if k.Key == ui.KeyEnter {
									m.SaveCurrentWorkspaceScenePreset(k.Text())
									sm.DraftName = ""
									k.SetText("")
									return true
								}
								return false
							})
						})
						if uikit.RenderPrimaryAction(c, p, "cws-scene-save", uikit.IconCheck, i18n.T("t_codews_scene_btn_save")) {
							m.SaveCurrentWorkspaceScenePreset(sm.DraftName)
							sm.DraftName = ""
						}
					})

					// 3. Saved scene presets list
					ui.Scroll(c).Grow(1).MinHeight(140).MaxHeight(340).Children(func() {
						ui.Column(c).Padding(10, 14).Gap(6).Children(func() {
							if len(m.codeWS.Data.ScenePresets) == 0 {
								ui.Text(c, i18n.T("t_codews_scene_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(14, 6)
								return
							}
							var restoreID, deleteID string
							for _, sp := range m.codeWS.Data.ScenePresets {
								spCopy := sp
								ui.Row(c.Key("cws-scene-item-"+spCopy.ID)).FillWidth().Padding(9, 12).Gap(8).Radius(9).
									Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
										ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
											ui.Text(c, spCopy.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, workspaceLayoutDisplayLabel(spCopy.LayoutMode))
											uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_codews_scene_terms_badge", i18n.Args{"count": len(spCopy.TermSpecs)}))
										})
										if spCopy.CreatedAt != "" {
											tsText := spCopy.CreatedAt
											if parsed, err := time.Parse(time.RFC3339, spCopy.CreatedAt); err == nil {
												tsText = parsed.Local().Format("2006-01-02 15:04")
											}
											ui.Text(c, tsText).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
										}
									})
									if uikit.RenderPrimaryAction(c, p, "cws-scene-rest-"+spCopy.ID, uikit.IconPlay, i18n.T("t_codews_scene_btn_restore")) {
										restoreID = spCopy.ID
									}
									if uikit.RenderPillButton(c, p, "cws-scene-del-"+spCopy.ID, uikit.IconTrash, i18n.T("t_common_delete"), false) {
										deleteID = spCopy.ID
									}
								})
							}
							if restoreID != "" {
								sm.Open = false
								m.RestoreWorkspaceScenePreset(restoreID)
							} else if deleteID != "" {
								m.DeleteWorkspaceScenePreset(deleteID)
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Unselectable().Padding(9, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "cws-scene-dismiss", nil, i18n.T("t_common_close"), false) {
							sm.Open = false
						}
					})
				})
			})
		})
	})
}
