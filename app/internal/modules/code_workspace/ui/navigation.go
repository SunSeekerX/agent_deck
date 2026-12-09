package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	maxNavHistoryEntries = 80
	maxStickyScrollLines = 3
)

type navLocation struct {
	AbsPath string
	Line    int // 1-based
	Col     int // 1-based
}

type outlineModalState struct {
	Open            bool
	Query           string
	SelectedIdx     int
	TargetPath      string
	TargetSecondary bool
	Input           *ui.TextInputElement
}

// =============================================================================
// 1. Cursor Navigation History (Alt+Left / Alt+Right & Mouse Back/Forward)
// =============================================================================

func (m *Module) recordCurrentCursorForNav() {
	if m.codeWS.navSuppress {
		return
	}
	tab := m.activeCodeTab()
	if tab == nil || strings.TrimSpace(tab.Path) == "" {
		return
	}
	line, col := 1, 1
	if tab.State != nil {
		pos := ui.Untrack(func() editor.Pos { return tab.State.CursorPos() })
		line, col = pos.Line+1, pos.Col+1
	}
	m.recordNavLocation(tab.Path, line, col)
}

func (m *Module) recordNavLocation(absPath string, line, col int) {
	if m.codeWS.navSuppress {
		return
	}
	p := strings.TrimSpace(absPath)
	if p == "" {
		return
	}
	if line <= 0 {
		line = 1
	}
	if col <= 0 {
		col = 1
	}
	loc := navLocation{AbsPath: p, Line: line, Col: col}
	hist := m.codeWS.navHistory
	idx := m.codeWS.navIdx
	if idx >= 0 && idx < len(hist) {
		cur := hist[idx]
		if equalPath(cur.AbsPath, loc.AbsPath) && absInt(cur.Line-loc.Line) <= 3 {
			hist[idx] = loc
			m.codeWS.navHistory = hist
			return
		}
		hist = hist[:idx+1]
	}
	hist = append(hist, loc)
	if len(hist) > maxNavHistoryEntries {
		hist = hist[len(hist)-maxNavHistoryEntries:]
	}
	m.codeWS.navHistory = hist
	m.codeWS.navIdx = len(hist) - 1
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (m *Module) CanNavigateBack() bool {
	return m.codeWS.navIdx > 0 && len(m.codeWS.navHistory) > 1
}

func (m *Module) CanNavigateForward() bool {
	return m.codeWS.navIdx >= 0 && m.codeWS.navIdx+1 < len(m.codeWS.navHistory)
}

func (m *Module) NavigateHistoryBack() {
	if !m.CanNavigateBack() {
		return
	}
	// Save current position at tip if user navigated away from the last recorded spot.
	if m.codeWS.navIdx == len(m.codeWS.navHistory)-1 {
		if tab := m.activeCodeTab(); tab != nil && tab.State != nil {
			pos := ui.Untrack(func() editor.Pos { return tab.State.CursorPos() })
			cur := m.codeWS.navHistory[m.codeWS.navIdx]
			if !equalPath(cur.AbsPath, tab.Path) || absInt(cur.Line-(pos.Line+1)) > 5 {
				m.recordNavLocation(tab.Path, pos.Line+1, pos.Col+1)
			}
		}
	}
	if m.codeWS.navIdx <= 0 {
		return
	}
	m.codeWS.navIdx--
	loc := m.codeWS.navHistory[m.codeWS.navIdx]
	m.jumpToNavLocation(loc)
}

func (m *Module) NavigateHistoryForward() {
	if !m.CanNavigateForward() {
		return
	}
	m.codeWS.navIdx++
	loc := m.codeWS.navHistory[m.codeWS.navIdx]
	m.jumpToNavLocation(loc)
}

func (m *Module) jumpToNavLocation(loc navLocation) {
	m.codeWS.navSuppress = true
	defer func() { m.codeWS.navSuppress = false }()
	m.openWorkspaceFileAtLine(loc.AbsPath, loc.Line, loc.Col)
}

// =============================================================================
// 2. Document Symbol Cache & Outline Modal (Ctrl+Shift+O / Ctrl+P @)
// =============================================================================

func (m *Module) ensureTabSymbols(tab *codeEditorTab) []codews.DocumentSymbol {
	if tab == nil || tab.EditBuf == nil {
		return nil
	}
	ver := tab.EditBuf.Version()
	if tab.cachedSymValid && tab.cachedSymBuf == tab.EditBuf && tab.cachedSymVer == ver {
		return tab.cachedSymbols
	}
	syms := codews.ExtractDocumentSymbols(tab.Name, tab.EditBuf.String())
	tab.cachedSymValid = true
	tab.cachedSymBuf = tab.EditBuf
	tab.cachedSymVer = ver
	tab.cachedSymbols = syms
	return syms
}

func (m *Module) outlineTargetTab() (*codeEditorTab, bool) {
	if m.cwsPower != nil && strings.TrimSpace(m.cwsPower.OutlineModal.TargetPath) != "" {
		want := m.cwsPower.OutlineModal.TargetPath
		isSec := m.cwsPower.OutlineModal.TargetSecondary
		for _, t := range m.codeWS.Tabs {
			if t != nil && equalPath(t.Path, want) {
				return t, isSec
			}
		}
	}
	return m.focusedCodeTabWithPane()
}

// OpenOutlineModal opens the document symbol outline picker (Ctrl+Shift+O).
func (m *Module) OpenOutlineModal(initialQuery ...string) {
	tab, isSec := m.focusedCodeTabWithPane()
	if tab == nil || tab.EditBuf == nil {
		return
	}
	pw := m.ensureCWSPower()
	om := &pw.OutlineModal
	wasOpen := om.Open
	om.Open = true
	om.TargetPath = tab.Path
	om.TargetSecondary = isSec
	om.SelectedIdx = 0
	if len(initialQuery) > 0 {
		om.Query = initialQuery[0]
	} else if !wasOpen {
		om.Query = ""
	}
	if wasOpen && om.Input != nil && om.Input.Valid() {
		if len(initialQuery) > 0 {
			uikit.ReplaceAndSelectAllInput(om.Input, om.Query)
		} else {
			uikit.FocusAndSelectAllInput(om.Input)
		}
	}
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.outline.open", "workspace", nil)
}

func (m *Module) closeOutlineModal(restoreFocus bool) {
	if m.cwsPower == nil || !m.cwsPower.OutlineModal.Open {
		return
	}
	tab, isSec := m.outlineTargetTab()
	m.cwsPower.OutlineModal.Open = false
	if restoreFocus && tab != nil {
		if isSec {
			if tab.SecondaryEditorHandle.Valid() {
				tab.SecondaryEditorHandle.Focus()
			}
		} else if tab.EditorHandle.Valid() {
			tab.EditorHandle.Focus()
		}
	}
	m.bumpOverlayVisibility()
}

func symbolKindBadge(p uikit.Palette, kind codews.SymbolKind) (label string, bg, fg style.Color) {
	switch kind {
	case codews.SymbolFunction:
		return "fn", p.PurpleSoft, p.Purple
	case codews.SymbolMethod:
		return "m", p.AccentSoft, p.Accent
	case codews.SymbolStruct, codews.SymbolClass:
		return "T", p.CyanSoft, p.Cyan
	case codews.SymbolInterface:
		return "I", p.SuccessSoft, p.Success
	case codews.SymbolType:
		return "t", p.WarningSoft, p.Warning
	case codews.SymbolHeading:
		return "#", p.AccentSoft, p.Accent
	case codews.SymbolSection:
		return "§", p.SurfaceSub, p.TextSecondary
	default:
		return "•", p.SurfaceSub, p.TextMuted
	}
}

func (m *Module) renderOutlineModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.OutlineModal.Open
	}, func() {
		ui.Overlay(func() {
			om := &m.cwsPower.OutlineModal
			c := ui.Current()
			back := ui.Box().Key("cws-out-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(42), uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				m.closeOutlineModal(true)
			}))

			ui.Column().Key("cws-out-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)+10), style.Right(0), style.Align(style.Center), style.ZIndex(43), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-out-panel").Selectable().Style(style.Width(m.coreModalWidth(560, 40)), style.MaxHeight(uikit.OverlayMaxHeightFunc(c, 480, 32)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_outline_title"))
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					filteredSyms := func() []codews.DocumentSymbol {
						tab, _ := m.outlineTargetTab()
						if tab == nil {
							return nil
						}
						return codews.FilterDocumentSymbols(m.ensureTabSymbols(tab), om.Query, 200)
					}
					jumpToSym := func(sym codews.DocumentSymbol) {
						tab, isSec := m.outlineTargetTab()
						if tab == nil {
							return
						}
						m.recordCurrentCursorForNav()
						m.closeOutlineModal(false)
						if isSec {
							m.codeWS.FocusedSplitPane = 1
							if st := m.ensureTabSecondaryState(tab); st != nil {
								st.GoTo(editor.Pos{Line: max(0, sym.Line-1), Col: 0})
							}
							if tab.SecondaryEditorHandle.Valid() {
								tab.SecondaryEditorHandle.Focus()
							}
							m.editorRev.Bump()
							return
						}
						m.openWorkspaceFileAtLine(tab.Path, sym.Line, 1)
						if tab.EditorHandle.Valid() {
							tab.EditorHandle.Focus()
						}
					}

					qSig := uikit.BindString(&om.Query, func(string) {
						om.SelectedIdx = 0
						m.modalRev.Bump()
					})

					ui.Row().Style(style.Padding(10, 14), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconList).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
						var inp *ui.TextInputElement
						inp = ui.TextInputBase(qSig).
							Placeholder(i18n.T("t_codews_outline_placeholder")).
							OnTextKey(func(k ui.TextKey) bool {
								switch k.Key {
								case ui.KeyEscape:
									uikit.Action(func() { m.closeOutlineModal(true) })()
									return true
								case ui.KeyDown:
									m.modalRev.Action(func() {
										if list := filteredSyms(); len(list) > 0 {
											om.SelectedIdx = (om.SelectedIdx + 1) % len(list)
										}
									})()
									return true
								case ui.KeyUp:
									m.modalRev.Action(func() {
										if list := filteredSyms(); len(list) > 0 {
											om.SelectedIdx = (om.SelectedIdx - 1 + len(list)) % len(list)
										}
									})()
									return true
								case ui.KeyEnter:
									uikit.Action(func() {
										list := filteredSyms()
										if len(list) > 0 {
											idx := om.SelectedIdx
											if idx < 0 || idx >= len(list) {
												idx = 0
											}
											jumpToSym(list[idx])
										}
									})()
									return true
								}
								return false
							})
						inp.Key("cws-out-inp").
							Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(13)), style.TextColor(p.Text)).
							Label(i18n.T("t_codews_outline_title"))
						uikit.AutoFocusAndSelectAll(inp)
						om.Input = inp

						uikit.RenderPillButton(p, "cws-out-close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
							m.closeOutlineModal(true)
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					type outlineListKey struct {
						tabPath string
						bufVer  uint64
						query   string
						selIdx  int
						locale  string
					}
					ui.ScrollView().Style(style.MaxHeight(380)).Children(func() {
						ui.DynamicOn(func() outlineListKey {
							m.modalRev.Track()
							m.editorRev.Track()
							var tp string
							var bv uint64
							if cur, _ := m.outlineTargetTab(); cur != nil {
								tp = cur.Path
								if cur.EditBuf != nil {
									bv = cur.EditBuf.Version()
								}
							}
							return outlineListKey{
								tabPath: tp,
								bufVer:  bv,
								query:   om.Query,
								selIdx:  om.SelectedIdx,
								locale:  i18n.Active(),
							}
						}, func(_ outlineListKey) {
							list := filteredSyms()
							ui.Column().Style(style.Padding(6, 8), style.Gap(2)).Children(func() {
								if len(list) == 0 {
									ui.Text(i18n.T("t_codews_outline_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted), style.Padding(14, 10))
									return
								}
								if om.SelectedIdx < 0 || om.SelectedIdx >= len(list) {
									om.SelectedIdx = 0
								}
								for i, sym := range list {
									sCopy := sym
									isSel := i == om.SelectedIdx
									bg := style.Transparent
									bd := style.Transparent
									hov := style.Hover(style.Background(p.CardHover))
									if isSel {
										bg = p.AccentSoft
										bd = p.AccentBorder
										hov = style.Hover(style.Background(p.AccentSoft))
									}
									lbl, bBg, bFg := symbolKindBadge(p, sCopy.Kind)
									leftPad := float32(10 + min(sCopy.Depth, 4)*14)
									row := ui.ButtonBase().Key(fmt.Sprintf("outsym-%d-%s", sCopy.Line, sCopy.Name)).Style(
										style.Width(style.Fill), style.Padding(6, 10, 6, leftPad), style.Radius(7),
										style.Justify(style.Start), style.Align(style.Center), style.Gap(7),
										style.Cursor(style.CursorPointer), style.Background(bg), style.BorderWidth(1), style.BorderColor(bd), hov,
									).Label(sCopy.Name)
									row.Children(func() {
										ui.Box().Style(uikit.SizeAttr(18, 18), style.Radius(4), style.Background(bBg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
											ui.Text(lbl).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(bFg))
										})
										ui.Text(sCopy.Name).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
										if sCopy.Detail != "" {
											ui.Text(sCopy.Detail).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
										} else {
											ui.Spacer()
										}
										ui.Textf(":%d", sCopy.Line).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
									})
									row.OnClick(uikit.Action(func() {
										jumpToSym(sCopy)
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
// 3. Breadcrumbs Path Navigation & Sticky Scroll Context
// =============================================================================

func (m *Module) resolveTabRootAndSegments(tab *codeEditorTab) (rootDir string, segs []string) {
	if tab == nil {
		return "", nil
	}
	norm := normalizeSlashPath(tab.RelPath)
	if norm == "" {
		norm = tab.Name
	}
	for _, f := range m.codeWS.Data.Folders {
		if (tab.FolderID != "" && f.ID == tab.FolderID) || isPathWithinRoot(tab.Path, f.Path) {
			rootDir = f.Path
			if rel, ok := relativeDirWithinRoot(filepath.Dir(tab.Path), f.Path); ok {
				if rel != "" {
					segs = append(segs, strings.Split(rel, "/")...)
				}
				segs = append(segs, tab.Name)
				return rootDir, segs
			}
			break
		}
	}
	raw := strings.Split(norm, "/")
	for _, part := range raw {
		if part != "" {
			segs = append(segs, part)
		}
	}
	return rootDir, segs
}

func (m *Module) listSiblingEntriesForBreadcrumb(dirPath string) []codews.DirEntry {
	if cached, ok := m.codeWS.DirCache[dirPath]; ok && len(cached) > 0 {
		return cached
	}
	raw, err := os.ReadDir(dirPath)
	if err != nil {
		return nil
	}
	out := make([]codews.DirEntry, 0, min(len(raw), 64))
	for _, d := range raw {
		name := d.Name()
		if name == ".git" || name == "node_modules" {
			continue
		}
		out = append(out, codews.DirEntry{
			Name:  name,
			Path:  filepath.Join(dirPath, name),
			IsDir: d.IsDir(),
		})
		if len(out) >= 64 {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// renderEditorBreadcrumbs renders VS Code-style clickable directory & file breadcrumb segments.
func (m *Module) renderEditorBreadcrumbs(p uikit.Palette, tab *codeEditorTab) {
	if tab == nil {
		return
	}
	rootDir, segs := m.resolveTabRootAndSegments(tab)
	if len(segs) == 0 {
		ui.Text(tab.RelPath).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.Grow(1), style.MinWidth(80), style.SingleLine(true)).Direction(ui.LeftToRight)
		return
	}

	ui.Row().Unselectable().Style(style.Grow(1), style.MinWidth(80), style.Gap(2), style.Align(style.Center), style.Overflow(style.Clip)).Direction(ui.LeftToRight).Children(func() {
		// Show at most the last 5 segments so deep paths stay compact.
		startIdx := 0
		if len(segs) > 5 {
			startIdx = len(segs) - 5
			ui.Text("…").Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Icon(uikit.IconChevronRight).Style(uikit.SizeAttr(9, 9), style.TextColor(p.TextMuted), style.NoShrink(true))
		}
		for i := startIdx; i < len(segs); i++ {
			if i > startIdx {
				ui.Icon(uikit.IconChevronRight).Style(uikit.SizeAttr(9, 9), style.TextColor(p.TextMuted), style.NoShrink(true))
			}
			segName := segs[i]
			isLast := i == len(segs)-1
			dirForMenu := filepath.Dir(tab.Path)
			if !isLast && rootDir != "" {
				parts := append([]string{rootDir}, segs[:i+1]...)
				dirForMenu = filepath.Join(parts...)
			}
			fg := p.TextMuted
			fw := 500
			if isLast {
				fg = p.Text
				fw = 600
			}
			crumbBtn := ui.ButtonBase().Key(fmt.Sprintf("cws-bc-%d-%s", i, segName)).Style(
				style.Height(20), style.Padding(0, 5), style.Radius(4),
				style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.Hover(style.Background(p.CardHover)),
			).Label(segName)
			crumbBtn.Children(func() {
				if isLast {
					m.renderFileIcon(p, segName, 12)
				}
				ui.Text(segName).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(fw))), style.TextColor(fg), style.SingleLine(true))
			})
			targetDir := dirForMenu
			curFilePath := tab.Path
			crumbBtn.Menu(func(menu *ui.Menu) {
				menu.MaxWidth(280)
				entries := m.listSiblingEntriesForBreadcrumb(targetDir)
				if len(entries) == 0 {
					menu.Item(i18n.T("t_codews_qo_empty")).Disabled(true)
					return
				}
				for _, ent := range entries {
					eCopy := ent
					if eCopy.IsDir {
						menu.Item(eCopy.Name + "/").Icon(uikit.MenuIconForSVG(uikit.IconFolder)).OnClick(uikit.Action(func() {
							m.revealPathInSidebarTree(eCopy.Path)
						}))
					} else {
						active := equalPath(eCopy.Path, curFilePath)
						menu.Item(eCopy.Name).Icon(uikit.MenuIconForSVG(uikit.IconFile)).Checked(active).OnClick(uikit.Action(func() {
							m.recordCurrentCursorForNav()
							m.openWorkspaceFile(eCopy.Path)
							m.bumpEditorTabChange()
						}))
					}
				}
			})
		}
	})
}

// editorTopLogicalLine maps a vertical scroll offset (DIPs) to the 1-based logical source line
// at the top of the editor viewport, accurately accounting for SoftWrap visual rows and folds via O(log N) LineTop lookup.
func editorTopLogicalLine(st *editor.State, scrollY float64) int {
	if st == nil || st.Buffer == nil {
		return 1
	}
	lineCount := st.Buffer.LineCount()
	if lineCount <= 1 || scrollY <= 0 {
		return 1
	}
	if totalH := st.LineTop(lineCount); totalH > 0 {
		lo, hi := 0, lineCount-1
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			if st.LineTop(mid) <= scrollY+0.5 {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		return lo + 1
	}
	if first, _ := st.VisibleLines(); first > 0 {
		return min(lineCount, first+1)
	}
	lineH := float64(st.LineHeight) * float64(max(float32(10), st.Font.Size))
	if lineH <= 1 {
		lineH = 20
	}
	return max(1, min(lineCount, int(scrollY/lineH)+1))
}

// renderEditorStickyScroll renders VS Code-style sticky enclosing scope headers (functions/classes/headings)
// above the code editor viewport. Zero polling: driven solely by topLineSig updated on scroll.
func (m *Module) renderEditorStickyScroll(p uikit.Palette, tab *codeEditorTab, topLineSig *ui.Signal[int]) {
	if tab == nil || tab.State == nil || tab.EditBuf == nil || topLineSig == nil {
		return
	}
	ui.DynamicOn(func() struct {
		enabled bool
		topLine int
		bufVer  uint64
		locale  string
	} {
		m.editorRev.Track()
		enabled := !m.codeWS.Data.DisableStickyScroll
		var bv uint64
		if tab.EditBuf != nil {
			bv = tab.EditBuf.Version()
		}
		tl := 1
		if enabled {
			tl = topLineSig.Get()
		}
		return struct {
			enabled bool
			topLine int
			bufVer  uint64
			locale  string
		}{
			enabled: enabled,
			topLine: tl,
			bufVer:  bv,
			locale:  i18n.Active(),
		}
	}, func(sk struct {
		enabled bool
		topLine int
		bufVer  uint64
		locale  string
	}) {
		if !sk.enabled || sk.topLine <= 1 {
			return
		}
		syms := m.ensureTabSymbols(tab)
		chain := codews.ComputeStickyScrollContext(syms, sk.topLine, maxStickyScrollLines)
		if len(chain) == 0 {
			return
		}
		ui.Column().Key("cws-sticky-"+tab.Path).Unselectable().Style(
			style.Width(style.Fill), style.NoShrink(true),
			style.Background(p.SurfaceSub.Alpha(0.92)),
			style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
			style.Padding(2, 10), style.Gap(1),
		).Children(func() {
			for i, sym := range chain {
				sCopy := sym
				lbl, bBg, bFg := symbolKindBadge(p, sCopy.Kind)
				indent := float32(i * 12)
				row := ui.ButtonBase().Key(fmt.Sprintf("sticky-%d-%s", sCopy.Line, sCopy.Name)).Style(
					style.Width(style.Fill), style.Height(19), style.Padding(0, 6, 0, 4+indent), style.Radius(4),
					style.Justify(style.Start), style.Align(style.Center), style.Gap(5),
					style.Cursor(style.CursorPointer), style.Hover(style.Background(p.CardHover)),
				).Label(sCopy.Name)
				row.Children(func() {
					ui.Box().Style(uikit.SizeAttr(14, 14), style.Radius(3), style.Background(bBg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
						ui.Text(lbl).Style(style.FontSize(p.FS(8.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(bFg))
					})
					ui.Text(sCopy.Name).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
					if sCopy.Detail != "" {
						ui.Text(sCopy.Detail).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
					}
					ui.Spacer()
					ui.Textf(":%d", sCopy.Line).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
				})
				row.OnClick(uikit.Action(func() {
					m.recordCurrentCursorForNav()
					tab.State.GoTo(editor.Pos{Line: max(0, sCopy.Line-1), Col: 0})
					if tab.EditorHandle.Valid() {
						tab.EditorHandle.Focus()
					}
				}))
			}
		})
	})
}

func (m *Module) openHostCommandPaletteWithQuery(query string) bool {
	if cp, ok := host.UseService[host.CommandPalettePort](m.host); ok && cp != nil {
		cp.OpenCommandPaletteWithQuery(query)
		return true
	}
	return false
}
