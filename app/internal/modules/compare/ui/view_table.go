package ui

import (
	"fmt"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderTableSessionView(p uikit.Palette, tab *compareTab) {
	m.renderEndpointInputRow(p, tab, false, false)

	// Table Compare Toolbar (Display filters + Sort by Key + Tolerance + Ignore Case/WS + Sheet selectors).
	ui.Row().Style(
		s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.DynamicOn(func() string {
			m.contentRev.Track()
			return fmt.Sprintf("%s|%v|%v|%v|%.4f|%s|%s|%d|%d|%v|%v",
				tab.DisplayFilter, tab.TableRules.SortByKeys, tab.TableRules.IgnoreCase, tab.TableRules.IgnoreWhitespace,
				tab.TableRules.NumericTolerance, tab.TableRules.LeftSheet, tab.TableRules.RightSheet,
				len(tab.LeftTable.Sheets), len(tab.RightTable.Sheets), tab.DirtyLeft, tab.DirtyRight)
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
				uikit.RenderToggleChip(p, "tblf-"+string(item.f), i18n.T(item.k), tab.DisplayFilter == item.f, func() {
					tab.DisplayFilter = item.f
					m.contentRev.Bump()
				})
			}
			uikit.RenderToggleChip(p, "tbl-sort-"+tab.ID, i18n.T("t_compare_tbl_sort_keys"), tab.TableRules.SortByKeys, func() {
				tab.TableRules.SortByKeys = !tab.TableRules.SortByKeys
				tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "tbl-icase-"+tab.ID, i18n.T("t_compare_rule_ignore_case"), tab.TableRules.IgnoreCase, func() {
				tab.TableRules.IgnoreCase = !tab.TableRules.IgnoreCase
				tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "tbl-iws-"+tab.ID, i18n.T("t_compare_rule_ignore_ws"), tab.TableRules.IgnoreWhitespace, func() {
				tab.TableRules.IgnoreWhitespace = !tab.TableRules.IgnoreWhitespace
				tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
				m.contentRev.Bump()
			})
			for _, tol := range []float64{0, 0.001, 0.01, 0.1} {
				tv := tol
				lbl := fmt.Sprintf("±%g", tv)
				uikit.RenderToggleChip(p, fmt.Sprintf("tbl-tol-%g", tv), lbl, tab.TableRules.NumericTolerance == tv, func() {
					tab.TableRules.NumericTolerance = tv
					tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
					m.contentRev.Bump()
				})
			}
			// Multi-sheet Excel switchers when >1 sheet exists
			if len(tab.LeftTable.Sheets) > 1 {
				for _, sn := range tab.LeftTable.Sheets {
					sh := sn
					active := tab.LeftTable.SheetName == sh
					uikit.RenderToggleChip(p, "tbl-ls-"+sh, "L:"+sh, active, func() {
						tab.TableRules.LeftSheet = sh
						m.runTabCompare(tab)
					})
				}
			}
			if len(tab.RightTable.Sheets) > 1 {
				for _, sn := range tab.RightTable.Sheets {
					sh := sn
					active := tab.RightTable.SheetName == sh
					uikit.RenderToggleChip(p, "tbl-rs-"+sh, "R:"+sh, active, func() {
						tab.TableRules.RightSheet = sh
						m.runTabCompare(tab)
					})
				}
			}
			if tab.DirtyLeft {
				uikit.RenderPrimaryAction(p, "tbl-savel-"+tab.ID, uikit.IconSave, i18n.T("t_compare_btn_save_left"), func() {
					m.saveTableSide(tab, true)
				})
			}
			if tab.DirtyRight {
				uikit.RenderPrimaryAction(p, "tbl-saver-"+tab.ID, uikit.IconSave, i18n.T("t_compare_btn_save_right"), func() {
					m.saveTableSide(tab, false)
				})
			}
		})
	})

	// Table Grid + Column Role Toggle Headers (click column header to cycle KEY -> STD -> IGN)
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		n := 0
		if tab.TableResult != nil {
			n = len(tab.TableResult.Rows)
		}
		return fmt.Sprintf("%d|%v|%p|%d|%s|%d|%s|%s", tab.TableColumnStart, tab.Loading, tab.TableResult, n, tab.DisplayFilter, tab.ActiveTableRow, tab.LeftPath, tab.RightPath)
	}, func(_ string) {
		if tab.TableResult == nil || len(tab.TableResult.Rows) == 0 {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, false, uikit.IconTable, nil)
			return
		}
		res := tab.TableResult
		const page = 6
		start := max(0, min(tab.TableColumnStart, max(0, len(res.Headers)-1)))
		maxCols := min(len(res.Headers), start+page)
		if len(res.Headers) > page {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 10)).Children(func() {
				uikit.RenderPillButton(p, "table-back-"+tab.ID, uikit.IconChevronLeft, i18n.T("t_compare_prev_columns"), false, func() { tab.TableColumnStart = max(0, start-page); m.contentRev.Bump() })
				ui.Text(fmt.Sprintf("%d–%d / %d", start+1, maxCols, len(res.Headers))).Style(s.FontSize(p.FS(11)), s.TextColor(p.Text))
				uikit.RenderPillButton(p, "table-next-"+tab.ID, uikit.IconChevronRight, i18n.T("t_compare_next_columns"), false, func() {
					if maxCols < len(res.Headers) {
						tab.TableColumnStart = maxCols
						m.contentRev.Bump()
					}
				})
			})
		}

		// Column header row (clickable to cycle column role: Key / Standard / Unimportant)
		ui.Row().Unselectable().Style(
			s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(4), s.Align(s.Center),
			s.Background(p.SurfaceSub.Alpha(0.7)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Text("#").Style(s.Width(38), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted))
			ui.Text(i18n.T("t_compare_col_status")).Style(s.Width(72), s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
			for ci := start; ci < maxCols; ci++ {
				colIdx := ci
				role := compare.ColStandard
				if colIdx < len(res.Columns) {
					role = res.Columns[colIdx].Role
				}
				roleTag := "STD"
				tagCol := p.TextMuted
				if role == compare.ColKey {
					roleTag = "KEY"
					tagCol = p.Accent
				} else if role == compare.ColUnimportant {
					roleTag = "IGN"
					tagCol = p.Warning
				}
				btn := ui.ButtonBase().Key(fmt.Sprintf("tbl-hdr-%d", colIdx)).Style(
					s.Grow(1), s.MinWidth(80), s.Height(24), s.Padding(0, 6), s.Radius(4),
					s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(p.CardHover)),
				).Label(res.Headers[colIdx])
				btn.Children(func() {
					ui.Text(res.Headers[colIdx]).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1))
					ui.Text(roleTag).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(700)), s.TextColor(tagCol), s.NoShrink(true))
				})
				btn.OnClick(func() {
					if colIdx < len(tab.TableRules.Columns) {
						switch tab.TableRules.Columns[colIdx].Role {
						case compare.ColKey:
							tab.TableRules.Columns[colIdx].Role = compare.ColStandard
						case compare.ColStandard:
							tab.TableRules.Columns[colIdx].Role = compare.ColUnimportant
						default:
							tab.TableRules.Columns[colIdx].Role = compare.ColKey
						}
						tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
						m.contentRev.Bump()
					}
				})
			}
		})

		// Filter visible rows
		var visible []compare.TableRowDiff
		for _, r := range res.Rows {
			if tab.DisplayFilter == compare.DisplayDiffs && r.Status == compare.StatusSame {
				continue
			}
			if tab.DisplayFilter == compare.DisplaySame && r.Status != compare.StatusSame {
				continue
			}
			visible = append(visible, r)
		}

		ui.List(visible, func(r compare.TableRowDiff) int { return r.RowIndex }, func(r compare.TableRowDiff, _ ui.ListRow) {
			row := r
			bg, fg := statusPaletteColors(p, row.Status)
			rowBg := bg.Alpha(0.20)
			if row.RowIndex == tab.ActiveTableRow {
				rowBg = p.AccentSoft.Alpha(0.55)
			}
			el := ui.Row().Key(fmt.Sprintf("tblr-%d", row.RowIndex)).Selectable().Style(
				s.Height(26), s.Width(s.Fill), s.Padding(0, 10), s.Gap(4), s.Align(s.Center),
				s.Background(rowBg), s.Hover(s.Background(p.CardHover.Alpha(0.6))),
				s.BorderColor(p.Divider.Alpha(0.35)), s.BorderWidth(0, 0, 1, 0),
			)
			el.OnClick(func() {
				tab.ActiveTableRow = row.RowIndex
				m.contentRev.Bump()
			})
			el.ContextMenu(func(menu *ui.Menu) {
				if row.Status != compare.StatusSame {
					menu.Item(i18n.T("t_compare_act_copy_row_r")).Disabled(row.LeftRowNum == 0 || tab.Loading).Icon(uikit.MenuIconForSVG(uikit.IconChevronRight)).OnClick(func() {
						compare.CopyTableRowToRight(&tab.RightTable, row)
						tab.DirtyRight = true
						m.shellRev.Bump()
						tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
						m.contentRev.Bump()
					})
					menu.Item(i18n.T("t_compare_act_copy_row_l")).Disabled(row.RightRowNum == 0 || tab.Loading).Icon(uikit.MenuIconForSVG(uikit.IconChevronLeft)).OnClick(func() {
						compare.CopyTableRowToLeft(&tab.LeftTable, row)
						tab.DirtyLeft = true
						m.shellRev.Bump()
						tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
						m.contentRev.Bump()
					})
				}
			})
			el.Children(func() {
				ui.Text(fmt.Sprintf("%d", row.RowIndex+1)).Style(s.Width(38), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted))
				ui.Box().Style(s.Width(72)).Children(func() {
					uikit.RenderBadge(p, bg, fg, statusShortLabel(row.Status))
				})
				if row.Status != compare.StatusSame {
					if row.LeftRowNum > 0 && !tab.Loading {
						crBtn := ui.ButtonBase().Key(fmt.Sprintf("tbl-cr-%d", row.RowIndex)).Style(
							uikit.SizeAttr(20, 18), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(p.AccentSoft)), s.NoShrink(true),
						).Label(i18n.T("t_compare_act_copy_row_r"))
						crBtn.Children(func() {
							ui.Text("→").Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(700)), s.TextColor(p.Accent))
						})
						crBtn.OnClick(func() {
							compare.CopyTableRowToRight(&tab.RightTable, row)
							tab.DirtyRight = true
							m.shellRev.Bump()
							tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
							m.contentRev.Bump()
						})
					}
					if row.RightRowNum > 0 && !tab.Loading {
						clBtn := ui.ButtonBase().Key(fmt.Sprintf("tbl-cl-%d", row.RowIndex)).Style(
							uikit.SizeAttr(20, 18), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SuccessSoft)), s.NoShrink(true),
						).Label(i18n.T("t_compare_act_copy_row_l"))
						clBtn.Children(func() {
							ui.Text("←").Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(700)), s.TextColor(p.Success))
						})
						clBtn.OnClick(func() {
							compare.CopyTableRowToLeft(&tab.LeftTable, row)
							tab.DirtyLeft = true
							m.shellRev.Bump()
							tab.TableResult = compare.CompareTables(tab.LeftTable, tab.RightTable, tab.TableRules)
							m.contentRev.Bump()
						})
					}
				}
				for ci := start; ci < maxCols && ci < len(row.Cells); ci++ {
					cell := row.Cells[ci]
					cbg := s.Transparent
					cfg := p.Text
					txt := cell.Left
					if cell.Status == compare.StatusDiff {
						cbg = p.DangerSoft.Alpha(0.65)
						cfg = p.Danger
						txt = cell.Left + " → " + cell.Right
					} else if cell.Status == compare.StatusRightOnly {
						cbg = p.PurpleSoft.Alpha(0.55)
						cfg = p.Purple
						txt = cell.Right
					} else if cell.Status == compare.StatusLeftOnly {
						cbg = p.SuccessSoft.Alpha(0.55)
						cfg = p.Success
					} else if cell.Status == compare.StatusUnimportant {
						cfg = p.TextMuted
					}
					ui.Box().Style(s.Grow(1), s.MinWidth(80), s.Padding(2, 5), s.Radius(3), s.Background(cbg)).Children(func() {
						ui.Text(txt).Direction(ui.LeftToRight).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(cfg), s.SingleLine(true))
					})
				}
			})
		}).Style(s.Grow(1), s.MinHeight(0))

		// Bottom active-row field-by-field inspector bar
		if tab.ActiveTableRow >= 0 && tab.ActiveTableRow < len(res.Rows) {
			act := res.Rows[tab.ActiveTableRow]
			ui.Row().Selectable().Style(
				s.NoShrink(true), s.Padding(6, 10), s.Gap(10), s.Align(s.Center), s.Wrap(true),
				s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0),
			).Children(func() {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("#%d", act.RowIndex+1))
				for ci := start; ci < len(act.Cells) && ci < maxCols; ci++ {
					cell := act.Cells[ci]
					hdr := fmt.Sprintf("C%d", ci+1)
					if ci < len(res.Headers) {
						hdr = res.Headers[ci]
					}
					val := cell.Left
					fgc := p.TextSecondary
					if cell.Status == compare.StatusDiff {
						val = cell.Left + " → " + cell.Right
						fgc = p.Danger
					} else if cell.Status == compare.StatusRightOnly {
						val = "∅ → " + cell.Right
						fgc = p.Purple
					} else if cell.Status == compare.StatusLeftOnly {
						val = cell.Left + " → ∅"
						fgc = p.Success
					}
					ui.Text(fmt.Sprintf("%s: %s", hdr, val)).Direction(ui.LeftToRight).Style(
						s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(fgc),
					)
				}
			})
		}
	})
}
