package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func (m *Module) renderTextSessionView(p uikit.Palette, tab *compareTab) {
	if tab.Kind == compare.SessionPatch {
		m.renderPatchSessionView(p, tab)
		return
	}
	m.renderEndpointInputRow(p, tab, false, false)

	// Text Compare compact toolbar (Display filters + Rule quick toggles + Hunk navigation + Editor mode + Save).
	ui.Row().Style(
		s.Padding(5, 10), s.Gap(5), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.DynamicOn(func() string {
			m.contentRev.Track()
			hunks := 0
			if tab.TextDiff != nil {
				hunks = len(tab.TextDiff.Hunks)
			}
			return fmt.Sprintf("%s|%v|%v|%v|%v|%v|%v|%v|%d|%d|%v|%v",
				tab.DisplayFilter, tab.TextRules.IgnoreUnimportant, tab.TextRules.IgnoreAllWS,
				tab.TextRules.IgnoreCase, tab.TextRules.IgnoreComments, tab.ShowWhitespace,
				tab.TextEditorMode, tab.TextUnifiedMode, tab.ActiveHunkIdx, hunks, tab.DirtyLeft, tab.DirtyRight)
		}, func(_ string) {
			for _, df := range []struct {
				f compare.DisplayFilter
				k string
			}{
				{compare.DisplayAll, "t_compare_flt_all"},
				{compare.DisplayDiffs, "t_compare_flt_diffs"},
				{compare.DisplaySame, "t_compare_flt_same"},
			} {
				item := df
				uikit.RenderToggleChip(p, "tf-"+string(item.f), i18n.T(item.k), tab.DisplayFilter == item.f, func() {
					tab.DisplayFilter = item.f
					m.contentRev.Bump()
				})
			}

			uikit.RenderToggleChip(p, "tr-unimp-"+tab.ID, i18n.T("t_compare_rule_ignore_unimp"), tab.TextRules.IgnoreUnimportant, func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.TextRules.IgnoreUnimportant = !tab.TextRules.IgnoreUnimportant
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "tr-ws-"+tab.ID, i18n.T("t_compare_rule_ignore_ws"), tab.TextRules.IgnoreAllWS, func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.TextRules.IgnoreAllWS = !tab.TextRules.IgnoreAllWS
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "tr-case-"+tab.ID, i18n.T("t_compare_rule_ignore_case"), tab.TextRules.IgnoreCase, func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.TextRules.IgnoreCase = !tab.TextRules.IgnoreCase
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "tr-cmt-"+tab.ID, i18n.T("t_compare_rule_ignore_comments"), tab.TextRules.IgnoreComments, func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.TextRules.IgnoreComments = !tab.TextRules.IgnoreComments
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "tr-visws-"+tab.ID, i18n.T("t_compare_rule_show_ws"), tab.ShowWhitespace, func() {
				tab.ShowWhitespace = !tab.ShowWhitespace
				m.contentRev.Bump()
			})

			// View mode: Side-by-Side Alignment vs Native GPU Editor DiffView
			uikit.RenderToggleChip(p, "tr-edmode-"+tab.ID, i18n.T("t_compare_mode_live_editor"), tab.TextEditorMode, func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.TextEditorMode = !tab.TextEditorMode
				if tab.TextEditorMode {
					tab.syncDiffViewBuffers()
				}
				m.contentRev.Bump()
			})

			if tab.TextEditorMode {
				uikit.RenderToggleChip(p, "cmp-unified-"+tab.ID, i18n.T("t_compare_unified"), tab.TextUnifiedMode, func() { m.syncLiveEditorBack(tab); tab.TextUnifiedMode = !tab.TextUnifiedMode; m.contentRev.Bump() })
			}
			// Hunk Navigation (Prev / Next Diff)
			hunkCnt := 0
			if tab.TextDiff != nil {
				hunkCnt = len(tab.TextDiff.Hunks)
			}
			uikit.RenderPillButton(p, "th-prev-"+tab.ID, uikit.IconMoveUp, i18n.T("t_compare_nav_prev_diff"), false, func() {
				m.jumpDiff(tab, -1)
			})
			uikit.RenderPillButton(p, "th-next-"+tab.ID, uikit.IconMoveDown, i18n.T("t_compare_nav_next_diff"), false, func() {
				m.jumpDiff(tab, +1)
			})
			if hunkCnt > 0 {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("%d/%d", tab.ActiveHunkIdx+1, hunkCnt))
			}

			// Copy clean Markdown diff for AI assistants
			uikit.RenderPillButton(p, "th-ai-"+tab.ID, uikit.IconCopy, i18n.T("t_compare_btn_copy_ai"), false, func() {
				m.copyTextDiffForAI(tab)
			})

			// Manual Alignment (F6)
			if len(tab.ManualAlignments) > 0 {
				uikit.RenderPillButton(p, "th-clralign-"+tab.ID, uikit.IconEraser, i18n.T("t_compare_btn_clear_align"), false, func() {
					tab.ManualAlignments = nil
					tab.PendingAlignLeft = -1
					tab.recomputeTextDiff()
					m.contentRev.Bump()
				})
			}

			// Encoding & EOL badges + Save buttons
			if tab.LeftDetectedEnc != "" {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("L:%s·%s", tab.LeftDetectedEnc, compare.DetectLineEnding(tab.LeftText)))
			}
			if tab.RightDetectedEnc != "" {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("R:%s·%s", tab.RightDetectedEnc, compare.DetectLineEnding(tab.RightText)))
			}
			if tab.DirtyLeft {
				uikit.RenderPrimaryAction(p, "tsave-l-"+tab.ID, uikit.IconSave, i18n.T("t_compare_btn_save_left"), func() {
					if tab.TextEditorMode {
						m.syncLiveEditorBack(tab)
					}
					m.saveTextSide(tab, true)
				})
			}
			if tab.DirtyRight || (tab.TextEditorMode && tab.RightPath != "") {
				uikit.RenderPrimaryAction(p, "tsave-r-"+tab.ID, uikit.IconSave, i18n.T("t_compare_btn_save_right"), func() {
					if tab.TextEditorMode {
						m.syncLiveEditorBack(tab)
					}
					m.saveTextSide(tab, false)
				})
			}
		})

		// Stable outer Encoding / EOL popover menu (never inside ui.DynamicOn).
		encOpenSig := ui.NewSignal(false)
		encBtn := ui.ButtonBase().Key("tr-encmenu-"+tab.ID).Style(
			s.Height(26), s.Padding(0, 8), s.Radius(p.ControlRadius),
			s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
			s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Gap(4),
			s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
		).Label(i18n.T("t_compare_btn_encoding_eol"))
		encBtn.Children(func() {
			ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary))
			ui.Text(i18n.T("t_compare_btn_encoding_eol")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
		encBtn.PopoverMenuButton(func(menu *ui.Menu) {
			menu.Item(i18n.T("t_compare_eol_right_lf")).OnClick(func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.RightText = compare.ConvertLineEndings(tab.RightText, compare.EOLLF)
				tab.DirtyRight = true
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			menu.Item(i18n.T("t_compare_eol_right_crlf")).OnClick(func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.RightText = compare.ConvertLineEndings(tab.RightText, compare.EOLCRLF)
				tab.DirtyRight = true
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			menu.Item(i18n.T("t_compare_eol_left_lf")).OnClick(func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.LeftText = compare.ConvertLineEndings(tab.LeftText, compare.EOLLF)
				tab.DirtyLeft = true
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			menu.Item(i18n.T("t_compare_eol_left_crlf")).OnClick(func() {
				if tab.TextEditorMode {
					m.syncLiveEditorBack(tab)
				}
				tab.LeftText = compare.ConvertLineEndings(tab.LeftText, compare.EOLCRLF)
				tab.DirtyLeft = true
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			})
			menu.Separator()
			for _, enc := range compare.SupportedEncodings() {
				e := enc
				menu.Item("L/R: " + strings.ToUpper(e)).OnClick(func() {
					tab.TextRules.LeftEncoding = e
					tab.TextRules.RightEncoding = e
					if tab.LeftPath != "" || tab.RightPath != "" {
						m.runTabCompare(tab)
					} else {
						tab.LeftDetectedEnc = e
						tab.RightDetectedEnc = e
						m.contentRev.Bump()
					}
				})
			}
		}, ui.PopoverMenuButtonOptions{Open: encOpenSig})
	})

	// Dual-pane file column header
	ui.Row().Unselectable().Style(
		s.Height(24), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
		s.Background(p.SurfaceSub.Alpha(0.65)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.Text(func() string {
			m.contentRev.Track()
			if tab.LeftPath != "" {
				return i18n.T("t_compare_side_left") + ": " + shortEndpointBase(tab.LeftPath)
			}
			return i18n.T("t_compare_pane_left_title")
		}).Style(s.Grow(1), s.Padding(0, 10), s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.SingleLine(true))
		ui.Row().Style(s.Width(52), s.Height(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Card.Alpha(0.75)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1)).Children(func() {
			ui.Text("↔").Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})
		ui.Text(func() string {
			m.contentRev.Track()
			if tab.RightPath != "" {
				return i18n.T("t_compare_side_right") + ": " + shortEndpointBase(tab.RightPath)
			}
			return i18n.T("t_compare_pane_right_title")
		}).Style(s.Grow(1), s.Padding(0, 10), s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.SingleLine(true))
		ui.Box().Style(s.Width(18), s.NoShrink(true))
	})

	// Native GPU Live Editable DiffView + DiffMinimap mode
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		rows := 0
		if tab.TextDiff != nil {
			rows = len(tab.TextDiff.Rows)
		}
		return fmt.Sprintf("%v|%v|%v|%p|%d|%s|%v|%d|%d|%s|%s", tab.TextUnifiedMode, tab.Loading, tab.TextEditorMode, tab.TextDiff, rows, tab.DisplayFilter, tab.ShowWhitespace, tab.ActiveRowIdx, tab.PendingAlignLeft, tab.LeftPath, tab.RightPath)
	}, func(_ string) {
		if tab.TextEditorMode && tab.TextDiff != nil {
			if tab.DiffViewState == nil {
				tab.syncDiffViewBuffers()
			}
			ds := tab.DiffViewState
			if tab.leftEd == nil {
				tab.leftEd = &editor.State{Buffer: ds.Old}
			}
			if tab.rightEd == nil {
				tab.rightEd = &editor.State{Buffer: ds.New}
			}
			ui.Row().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				if tab.TextUnifiedMode {
					ds.Layout = editor.DiffUnified
					uikit.RenderDiffWithMinimap(ds, p, uikit.DiffMinimapOptions{Key: "cmp-dmm-" + tab.ID, OnView: func() {
						if ds.New.Version() != tab.rightVersion && !tab.DirtyRight {
							tab.DirtyRight = true
							m.shellRev.Bump()
							m.contentRev.Bump()
						}
					}})
				} else {
					for _, side := range []string{"left", "right"} {
						ed := tab.leftEd
						if side == "right" {
							ed = tab.rightEd
						}
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
							uikit.RenderEditorWithMinimap(ed, p, uikit.EditorMinimapOptions{Key: "cmp-editor-" + tab.ID + side, SkipWhitespaceSync: true})
							m.watchEditor(tab, ed, side)
						})
					}
				}
			})
			return
		}
		if tab.TextDiff == nil || len(tab.TextDiff.Rows) == 0 {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, false, uikit.IconDiff, func() {
				uikit.RenderPillButton(p, "cmp-text-clip-empty", uikit.IconClipboard, i18n.T("t_compare_clipboard_title"), false, func() {
					m.openClipboardCompare("")
				})
			})
			return
		}

		// Filter rows according to DisplayFilter
		rows := filterTextDiffRows(tab.TextDiff.Rows, tab.DisplayFilter)

		// Main Side-by-Side Diff + Right GPU Overview Minimap Rail
		ui.Row().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			list := ui.List(rows, func(r compare.TextDiffRow) int { return r.RowIndex }, func(r compare.TextDiffRow, _ ui.ListRow) {
				row := r
				bg, fg := statusPaletteColors(p, row.Status)
				isActive := row.RowIndex == tab.ActiveRowIdx
				rowBg := bg.Alpha(0.24)
				if isActive {
					rowBg = p.AccentSoft.Alpha(0.55)
				}
				lineEl := ui.Row().Key(fmt.Sprintf("trow-%d", row.RowIndex)).Style(
					s.MinHeight(22), s.Width(s.Fill), s.Align(s.Center),
					s.Background(rowBg), s.Hover(s.Background(p.CardHover.Alpha(0.7))),
					s.BorderColor(p.Divider.Alpha(0.28)), s.BorderWidth(0, 0, 1, 0),
				)
				lineEl.OnClick(func() {
					if tab.PendingAlignLeft >= 0 && row.RightLineNum > 0 {
						tab.ManualAlignments = append(tab.ManualAlignments, compare.ManualAlignment{
							LeftLine:  tab.PendingAlignLeft,
							RightLine: row.RightLineNum - 1,
						})
						tab.PendingAlignLeft = -1
						tab.recomputeTextDiff()
						m.contentRev.Bump()
						return
					}
					tab.ActiveRowIdx = row.RowIndex
					if row.HunkIndex >= 0 {
						tab.ActiveHunkIdx = row.HunkIndex
					}
					m.contentRev.Bump()
				})
				lineEl.ContextMenu(func(menu *ui.Menu) {
					if row.Status != compare.StatusSame {
						menu.Item(i18n.T("t_compare_act_copy_line_r")).Icon(uikit.MenuIconForSVG(uikit.IconChevronRight)).OnClick(func() {
							tab.RightText = compare.CopySingleRowLeftToRight(tab.LeftText, tab.RightText, row)
							tab.DirtyRight = true
							tab.recomputeTextDiff()
							m.contentRev.Bump()
						})
						menu.Item(i18n.T("t_compare_act_copy_line_l")).Icon(uikit.MenuIconForSVG(uikit.IconChevronLeft)).OnClick(func() {
							tab.LeftText = compare.CopySingleRowRightToLeft(tab.LeftText, tab.RightText, row)
							tab.DirtyLeft = true
							tab.recomputeTextDiff()
							m.contentRev.Bump()
						})
						if row.HunkIndex >= 0 && row.HunkIndex < len(tab.TextDiff.Hunks) {
							hk := tab.TextDiff.Hunks[row.HunkIndex]
							menu.Separator()
							menu.Item(i18n.T("t_compare_act_copy_section_r")).OnClick(func() {
								tab.RightText = compare.CopyHunkLeftToRight(tab.LeftText, tab.RightText, hk)
								tab.DirtyRight = true
								tab.recomputeTextDiff()
								m.contentRev.Bump()
							})
							menu.Item(i18n.T("t_compare_act_copy_section_l")).OnClick(func() {
								tab.LeftText = compare.CopyHunkRightToLeft(tab.LeftText, tab.RightText, hk)
								tab.DirtyLeft = true
								tab.recomputeTextDiff()
								m.contentRev.Bump()
							})
						}
					}
					if row.LeftLineNum > 0 {
						menu.Separator()
						menu.Item(i18n.T("t_compare_act_align_with")).OnClick(func() {
							tab.PendingAlignLeft = row.LeftLineNum - 1
							m.notifyToast(i18n.T("t_compare_align_pick_right"), fmt.Sprintf("L%d", row.LeftLineNum), "info")
							m.contentRev.Bump()
						})
					}
				})
				lineEl.Children(func() {
					// Left gutter + code line
					lNum := ""
					if row.LeftLineNum > 0 {
						lNum = fmt.Sprintf("%d", row.LeftLineNum)
					}
					ui.Text(lNum).Direction(ui.LeftToRight).Style(
						s.Width(42), s.NoShrink(true), s.Padding(0, 6, 0, 4),
						s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true),
					)
					renderInlineHighlightedLine(p, formatVisibleWS(row.LeftText, tab.ShowWhitespace), row.LeftSpans, true, fg)

					// Center gutter with section/line copy arrows (Beyond Compare signature!)
					ui.Row().Style(
						s.Width(52), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center), s.Gap(2),
						s.Background(p.Card.Alpha(0.75)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1),
					).Children(func() {
						if row.Status != compare.StatusSame {
							rBtn := ui.ButtonBase().Key(fmt.Sprintf("cr-%d", row.RowIndex)).Style(
								uikit.SizeAttr(20, 18), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
								s.Cursor(s.CursorPointer), s.Hover(s.Background(p.AccentSoft)),
							).Label(i18n.T("t_compare_act_copy_line_r"))
							rBtn.Children(func() {
								ui.Text("→").Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(700)), s.TextColor(p.Accent))
							})
							rBtn.OnClick(func() {
								tab.RightText = compare.CopySingleRowLeftToRight(tab.LeftText, tab.RightText, row)
								tab.DirtyRight = true
								tab.recomputeTextDiff()
								m.contentRev.Bump()
							})

							lBtn := ui.ButtonBase().Key(fmt.Sprintf("cl-%d", row.RowIndex)).Style(
								uikit.SizeAttr(20, 18), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
								s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SuccessSoft)),
							).Label(i18n.T("t_compare_act_copy_line_l"))
							lBtn.Children(func() {
								ui.Text("←").Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(700)), s.TextColor(p.Success))
							})
							lBtn.OnClick(func() {
								tab.LeftText = compare.CopySingleRowRightToLeft(tab.LeftText, tab.RightText, row)
								tab.DirtyLeft = true
								tab.recomputeTextDiff()
								m.contentRev.Bump()
							})
						}
					})

					// Right gutter + code line
					rNum := ""
					if row.RightLineNum > 0 {
						rNum = fmt.Sprintf("%d", row.RightLineNum)
					}
					ui.Text(rNum).Direction(ui.LeftToRight).Style(
						s.Width(42), s.NoShrink(true), s.Padding(0, 6, 0, 4),
						s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true),
					)
					renderInlineHighlightedLine(p, formatVisibleWS(row.RightText, tab.ShowWhitespace), row.RightSpans, false, fg)
				})
			})
			list.Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0))
			// Right GPU Overview Minimap Rail (Beyond Compare Thumbnail Bar)
			if tab.revealText {
				tab.revealText = false
				for i, r := range rows {
					if r.RowIndex == tab.ActiveRowIdx {
						list.ScrollTo(i, s.Center)
						break
					}
				}
			}
			m.renderTextOverviewRail(p, tab)
		})

		// Bottom Character-Aligned Text Details Pane (Beyond Compare signature!)
		m.renderTextDetailsPane(p, tab)
	})
}

func renderInlineHighlightedLine(p uikit.Palette, text string, spans []compare.InlineSpan, isLeft bool, accent s.Color) {
	if len(spans) == 0 {
		ui.Text(text).Direction(ui.LeftToRight).Selectable().Style(
			s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true),
		)
		return
	}
	hlBg := p.Danger.Alpha(0.28)
	if !isLeft {
		hlBg = p.Success.Alpha(0.28)
	}
	if !spans[0].Important {
		hlBg = p.Accent.Alpha(0.18)
	}
	ui.Row().Selectable().Direction(ui.LeftToRight).Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Align(s.Center)).Children(func() {
		pos := 0
		for _, sp := range spans {
			st := sp.Start
			if st < pos {
				st = pos
			}
			if st > len(text) {
				st = len(text)
			}
			en := sp.End
			if en < st {
				en = st
			}
			if en > len(text) {
				en = len(text)
			}
			if st > pos {
				ui.Text(text[pos:st]).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
			}
			if en > st {
				ui.Box().Style(s.Background(hlBg), s.Radius(2), s.NoShrink(true)).Children(func() {
					ui.Text(text[st:en]).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(600)), s.TextColor(accent), s.SingleLine(true))
				})
			}
			pos = en
		}
		if pos < len(text) {
			ui.Text(text[pos:]).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
		}
	})
}

func (m *Module) renderTextOverviewRail(p uikit.Palette, tab *compareTab) {
	if tab.TextDiff == nil || len(tab.TextDiff.Rows) == 0 {
		return
	}
	total := len(tab.TextDiff.Rows)
	rows := tab.TextDiff.Rows
	activeIdx := tab.ActiveRowIdx
	ui.Box().Key("cmp-ovrail-"+tab.ID).Style(
		s.Width(18), s.NoShrink(true), s.Background(p.Card),
		s.BorderColor(p.Divider), s.BorderWidth(0, 0, 0, 1),
	).Draw(func(pt *ui.Painter, r ui.Rect) {
		if total <= 0 || r.H <= 2 {
			return
		}
		scale := r.H / float32(total)
		for i := 0; i < total; i++ {
			st := rows[i].Status
			if st == compare.StatusSame {
				continue
			}
			col := p.Danger
			switch st {
			case compare.StatusLeftOnly:
				col = p.Success
			case compare.StatusRightOnly:
				col = p.Purple
			case compare.StatusUnimportant:
				col = p.Accent.Alpha(0.5)
			}
			y := r.Y + float32(i)*scale
			h := max(float32(2), scale)
			pt.Fill(ui.Rect{X: r.X + 3, Y: y, W: r.W - 6, H: h}, col, 1)
		}
		if activeIdx >= 0 && activeIdx < total {
			ay := r.Y + float32(activeIdx)*scale
			pt.Fill(ui.Rect{X: r.X + 1, Y: ay, W: r.W - 2, H: 2.5}, p.Accent, 1)
		}
	})
}

func (m *Module) renderTextDetailsPane(p uikit.Palette, tab *compareTab) {
	if tab.TextDiff == nil || len(tab.TextDiff.Rows) == 0 {
		return
	}
	idx := tab.ActiveRowIdx
	if idx < 0 || idx >= len(tab.TextDiff.Rows) {
		idx = 0
	}
	row := tab.TextDiff.Rows[idx]
	ui.Column().Selectable().Key("cmp-tdetails-"+tab.ID).Style(
		s.NoShrink(true), s.Padding(6, 10), s.Gap(3),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(i18n.T("t_compare_text_details_label")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
			uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("L%d ↔ R%d", row.LeftLineNum, row.RightLineNum))
			bg, fg := statusPaletteColors(p, row.Status)
			uikit.RenderBadge(p, bg, fg, statusShortLabel(row.Status))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("L").Style(s.Width(16), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(700)), s.TextColor(p.Danger))
			renderInlineHighlightedLine(p, formatVisibleWS(row.LeftText, tab.ShowWhitespace), row.LeftSpans, true, p.Danger)
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("R").Style(s.Width(16), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(700)), s.TextColor(p.Success))
			renderInlineHighlightedLine(p, formatVisibleWS(row.RightText, tab.ShowWhitespace), row.RightSpans, false, p.Success)
		})
	})
}

func (m *Module) renderPatchSessionView(p uikit.Palette, tab *compareTab) {
	m.renderEndpointInputRow(p, tab, false, false)
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		return fmt.Sprintf("%d|%d|%d|%v|%s|%s", len(tab.PatchFiles), tab.ActivePatchFile, tab.viewVersion, tab.Loading, tab.LeftPath, tab.RightPath)
	}, func(_ string) {
		if len(tab.PatchFiles) == 0 {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
			} else {
				m.renderDualPaneEmptyDropCanvas(p, tab, false, uikit.IconCode, nil)
			}
			return
		}
		ui.Row().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			// File list sidebar
			ui.Column().Style(s.Width(240), s.NoShrink(true), s.Padding(8, 8), s.Gap(4), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 0)).Children(func() {
				for idx, pf := range tab.PatchFiles {
					iCopy := idx
					active := iCopy == tab.ActivePatchFile
					uikit.RenderPillButton(p, fmt.Sprintf("pf-%d", iCopy), uikit.IconFile, fmt.Sprintf("%s (+%d -%d)", shortEndpointBase(firstNonEmptyUI(pf.NewPath, pf.OldPath)), pf.Added, pf.Deleted), active, func() {
						tab.ActivePatchFile = iCopy
						m.contentRev.Bump()
					})
				}
			})
			// Hunk lines
			actIdx := tab.ActivePatchFile
			if actIdx < 0 || actIdx >= len(tab.PatchFiles) {
				actIdx = 0
			}
			pf := tab.PatchFiles[actIdx]
			sv := ui.ScrollView().Key("cmp-patch-sv-"+tab.ID).Style(s.Grow(1), s.MinHeight(0))
			uikit.AttachResponsiveWheelScroll(sv, nil)
			sv.Children(func() {
				ui.Column().Selectable().Style(s.Padding(8, 12), s.Gap(2)).Children(func() {
					for _, hk := range pf.Hunks {
						ui.Text(hk.Header).Direction(ui.LeftToRight).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(600)), s.TextColor(p.Accent), s.Padding(4, 0))
						for _, ln := range hk.Lines {
							bg := s.Transparent
							fg := p.Text
							if ln.Kind == '+' {
								bg = p.SuccessSoft.Alpha(0.45)
								fg = p.Success
							} else if ln.Kind == '-' {
								bg = p.DangerSoft.Alpha(0.45)
								fg = p.Danger
							}
							ui.Row().Direction(ui.LeftToRight).Style(s.Background(bg), s.Padding(1, 6), s.Gap(6)).Children(func() {
								ui.Text(string(ln.Kind)).Style(s.Width(12), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(fg))
								ui.Text(ln.Text).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1))
							})
						}
					}
				})
			})
		})
	})
}

func filterTextDiffRows(all []compare.TextDiffRow, df compare.DisplayFilter) []compare.TextDiffRow {
	if df == compare.DisplayAll || df == "" {
		return all
	}
	out := make([]compare.TextDiffRow, 0, len(all))
	for _, r := range all {
		switch df {
		case compare.DisplayDiffs:
			if r.Status != compare.StatusSame {
				out = append(out, r)
			}
		case compare.DisplaySame:
			if r.Status == compare.StatusSame {
				out = append(out, r)
			}
		default:
			out = append(out, r)
		}
	}
	return out
}

func formatVisibleWS(line string, show bool) string {
	if !show {
		return line
	}
	s := strings.ReplaceAll(line, "\t", "→   ")
	return strings.ReplaceAll(s, " ", "·")
}
