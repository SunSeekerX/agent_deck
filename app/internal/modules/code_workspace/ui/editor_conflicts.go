package ui

import (
	"fmt"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// refreshTabMergeConflicts parses Git 2-way / diff3 3-way conflict blocks in tab.EditBuf
// and applies inline interactive action bars (editor.Block) + section line backgrounds cleanly.
func (m *Module) refreshTabMergeConflicts(tab *codeEditorTab) {
	if tab == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.TruncatedPreview {
		return
	}
	prevCount := len(tab.MergeConflicts)
	conflicts := codews.ParseMergeConflicts(tab.EditBuf.String())
	tab.MergeConflicts = conflicts

	if len(conflicts) == 0 && prevCount == 0 {
		return
	}
	if tab.State != nil {
		m.applyTabMergeConflictDecorations(tab, tab.State)
	}
	if tab.SecondaryState != nil {
		m.applyTabMergeConflictDecorations(tab, tab.SecondaryState)
	}
	if entry := m.codeWS.EditorTearOuts[canonicalTabPathKey(tab.Path)]; entry != nil && entry.State != nil {
		m.applyTabMergeConflictDecorations(tab, entry.State)
	}
	if len(conflicts) != prevCount {
		m.editorRev.Bump()
	}
}

func (m *Module) applyTabMergeConflictDecorations(tab *codeEditorTab, st *editor.State) {
	if tab == nil || st == nil {
		return
	}
	conflicts := tab.MergeConflicts
	if len(conflicts) == 0 {
		if len(st.Blocks()) > 0 {
			st.SetBlocks(nil)
		}
		if len(st.LineBackgrounds) > 0 {
			st.LineBackgrounds = nil
			st.Refresh()
		}
		return
	}

	curMarkerBg := style.RGBA(16, 185, 129, 0.22)
	curBodyBg := style.RGBA(16, 185, 129, 0.11)
	baseBodyBg := style.RGBA(148, 163, 184, 0.14)
	incMarkerBg := style.RGBA(59, 130, 246, 0.22)
	incBodyBg := style.RGBA(59, 130, 246, 0.11)

	bgs := make([]editor.LineBackground, 0, len(conflicts)*5)
	blocks := make([]editor.Block, 0, len(conflicts))

	for idx, c := range conflicts {
		cIdx := idx
		cCopy := c
		bgs = append(bgs, editor.LineBackground{First: c.StartLine, Last: c.StartLine, Color: curMarkerBg})
		curEnd := c.SepLine - 1
		if c.BaseLine >= 0 {
			curEnd = c.BaseLine - 1
		}
		if curEnd >= c.StartLine+1 {
			bgs = append(bgs, editor.LineBackground{First: c.StartLine + 1, Last: curEnd, Color: curBodyBg})
		}
		if c.BaseLine >= 0 && c.SepLine-1 >= c.BaseLine {
			bgs = append(bgs, editor.LineBackground{First: c.BaseLine, Last: c.SepLine - 1, Color: baseBodyBg})
		}
		if c.EndLine-1 >= c.SepLine+1 {
			bgs = append(bgs, editor.LineBackground{First: c.SepLine + 1, Last: c.EndLine - 1, Color: incBodyBg})
		}
		bgs = append(bgs, editor.LineBackground{First: c.EndLine, Last: c.EndLine, Color: incMarkerBg})

		blocks = append(blocks, editor.Block{
			Line:        c.StartLine,
			Above:       true,
			Interactive: true,
			Height:      24,
			Label:       i18n.T("t_codews_merge_conflict_bar"),
			Content: func(e ui.Element, _ editor.Block) {
				p := m.gitPalette()
				e.Unselectable().Style(style.Width(style.Fill)).Children(func() {
					ui.Row().Unselectable().Style(
						style.Width(style.Fill), style.Height(24), style.Padding(0, 6), style.Gap(6),
						style.Align(style.Center), style.Background(p.SurfaceSub),
						style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						mkBtn := func(key, label string, fg style.Color, onClick func()) {
							b := ui.ButtonBase().Key(key).KeepFocus().Style(
								style.Height(19), style.Padding(0, 6), style.Radius(4),
								style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
								style.Hover(style.Background(p.CardHover)),
							).Label(label)
							b.Children(func() {
								ui.Text(label).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true))
							})
							b.OnClick(uikit.Action(onClick))
						}
						mkBtn(fmt.Sprintf("cws-mc-cur-%d", cIdx), i18n.T("t_codews_merge_accept_current"), p.Success, func() {
							m.ResolveTabMergeConflict(tab, cIdx, codews.MergeAcceptCurrent)
						})
						mkBtn(fmt.Sprintf("cws-mc-inc-%d", cIdx), i18n.T("t_codews_merge_accept_incoming"), p.Accent, func() {
							m.ResolveTabMergeConflict(tab, cIdx, codews.MergeAcceptIncoming)
						})
						mkBtn(fmt.Sprintf("cws-mc-both-%d", cIdx), i18n.T("t_codews_merge_accept_both"), p.Text, func() {
							m.ResolveTabMergeConflict(tab, cIdx, codews.MergeAcceptBoth)
						})
						mkBtn(fmt.Sprintf("cws-mc-cmp-%d", cIdx), i18n.T("t_codews_merge_compare"), p.TextSecondary, func() {
							m.CompareMergeConflictBlock(tab, cCopy)
						})
					})
				})
			},
		})
	}

	st.LineBackgrounds = bgs
	st.SetBlocks(blocks)
	st.Refresh()
}

// ResolveTabMergeConflict resolves the conflictIdx-th merge conflict block inside tab's buffer cleanly (undoable).
func (m *Module) ResolveTabMergeConflict(tab *codeEditorTab, conflictIdx int, choice codews.MergeConflictChoice) bool {
	if tab == nil || tab.EditBuf == nil || tab.ReadOnly || tab.TruncatedPreview {
		return false
	}
	content := tab.EditBuf.String()
	conflicts := codews.ParseMergeConflicts(content)
	if conflictIdx < 0 || conflictIdx >= len(conflicts) {
		return false
	}
	m.recordLocalHistorySnapshot(tab.Path, content, "conflict")
	c := conflicts[conflictIdx]
	rep := codews.ReplacementForMergeConflict(c, choice)
	tab.EditBuf.Edit(editor.Edit{Start: c.StartByte, End: c.EndByte, Text: rep})
	tab.Preview = false
	tab.invalidateCachedText()
	m.refreshTabMergeConflicts(tab)
	m.scheduleTabDiagnostics(tab)
	m.editorRev.Bump()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.merge_conflict.resolve", "workspace", nil)
	return true
}

// ResolveAllTabMergeConflicts resolves every merge conflict block inside tab using choice.
func (m *Module) ResolveAllTabMergeConflicts(tab *codeEditorTab, choice codews.MergeConflictChoice) int {
	if tab == nil || tab.EditBuf == nil || tab.ReadOnly || tab.TruncatedPreview {
		return 0
	}
	content := tab.EditBuf.String()
	conflicts := codews.ParseMergeConflicts(content)
	if len(conflicts) == 0 {
		return 0
	}
	m.recordLocalHistorySnapshot(tab.Path, content, "conflict")
	resolved := codews.ResolveAllMergeConflicts(content, choice)
	tab.EditBuf.Edit(editor.Edit{Start: 0, End: len(content), Text: resolved})
	tab.Preview = false
	tab.invalidateCachedText()
	m.refreshTabMergeConflicts(tab)
	m.scheduleTabDiagnostics(tab)
	m.editorRev.Bump()
	m.toast(i18n.T("t_codews_merge_conflict_bar"), i18n.Tf("t_codews_merge_resolved_all_toast", i18n.Args{"count": len(conflicts)}), "success")
	return len(conflicts)
}

// CompareMergeConflictBlock opens the side-by-side GPU Diff modal comparing Current vs Incoming for one conflict block.
func (m *Module) CompareMergeConflictBlock(tab *codeEditorTab, c codews.MergeConflict) {
	pw := m.ensureCWSPower()
	cm := &pw.CompareModal
	curLbl := c.CurrentLabel
	if curLbl == "" {
		curLbl = i18n.T("t_codews_merge_current_label")
	}
	incLbl := c.IncomingLabel
	if incLbl == "" {
		incLbl = i18n.T("t_codews_merge_incoming_label")
	}
	oldBuf := editor.NewBuffer(c.CurrentText)
	newBuf := editor.NewBuffer(c.IncomingText)
	if tab != nil {
		lang := resolveEditorLanguage(tab.Name, c.CurrentText)
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	defLayout := m.defaultDiffLayout()
	defWrap := m.defaultDiffSoftWrap()
	cm.Open = true
	cm.LeftTitle = curLbl
	cm.RightTitle = incLbl
	cm.LeftPath = ""
	cm.RightPath = ""
	cm.Split = defLayout == editor.DiffSplit
	cm.Wrap = defWrap
	cm.ErrMsg = ""
	cm.OldBuf = oldBuf
	cm.NewBuf = newBuf
	cm.Diff = &editor.DiffState{
		Old:    oldBuf,
		New:    newBuf,
		Layout: defLayout,
		Wrap:   defWrap,
	}
	m.bumpOverlayVisibility()
}

// JumpToNextMergeConflict moves the cursor to the next unresolved Git conflict marker in tab.
func (m *Module) JumpToNextMergeConflict(tab *codeEditorTab) bool {
	if tab == nil || tab.State == nil || len(tab.MergeConflicts) == 0 {
		return false
	}
	pos := ui.Untrack(func() editor.Pos { return tab.State.CursorPos() })
	target := tab.MergeConflicts[0].StartLine + 1
	for _, c := range tab.MergeConflicts {
		if c.StartLine > pos.Line {
			target = c.StartLine + 1
			break
		}
	}
	jumpCodeTabToLineCol(tab, target, 1)
	return true
}

func (m *Module) renderTabMergeConflictBanner(p uikit.Palette, tab *codeEditorTab) {
	ui.Show(func() bool {
		m.editorRev.Track()
		return tab != nil && len(tab.MergeConflicts) > 0
	}, func() {
		ui.Row().Unselectable().Style(
			style.MinHeight(30), style.NoShrink(true), style.Padding(4, 10), style.Gap(6),
			style.Align(style.Center), style.Background(p.WarningSoft),
			style.BorderColor(p.Warning.Alpha(0.4)), style.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Warning), style.NoShrink(true))
			ui.Text(func() string {
				m.editorRev.Track()
				return i18n.Tf("t_codews_merge_banner_fmt", i18n.Args{"count": len(tab.MergeConflicts)})
			}).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.SingleLine(true))
			ui.Spacer()
			uikit.RenderPillButton(p, "cws-mc-next", uikit.IconChevronDown, i18n.T("t_codews_merge_next"), false, func() {
				m.JumpToNextMergeConflict(tab)
			})
			uikit.RenderPillButton(p, "cws-mc-all-cur", nil, i18n.T("t_codews_merge_accept_all_current"), false, func() {
				m.ResolveAllTabMergeConflicts(tab, codews.MergeAcceptCurrent)
			})
			uikit.RenderPillButton(p, "cws-mc-all-inc", nil, i18n.T("t_codews_merge_accept_all_incoming"), false, func() {
				m.ResolveAllTabMergeConflicts(tab, codews.MergeAcceptIncoming)
			})
			uikit.RenderPillButton(p, "cws-mc-all-both", nil, i18n.T("t_codews_merge_accept_all_both"), false, func() {
				m.ResolveAllTabMergeConflicts(tab, codews.MergeAcceptBoth)
			})
		})
	})
}
