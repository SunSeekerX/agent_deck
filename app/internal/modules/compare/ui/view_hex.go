package ui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderHexSessionView(p uikit.Palette, tab *compareTab) {
	m.renderEndpointInputRow(p, tab, false, false)

	// Hex Compare Toolbar: Align Mode + Bytes/Line + Search + Goto Offset + Diff Nav
	ui.Row().Style(
		s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.DynamicOn(func() string {
			m.contentRev.Track()
			return fmt.Sprintf("%s|%d|%d|%s|%v|%v|%v", tab.HexRules.AlignMode, tab.HexRules.BytesPerLine, tab.HexRules.GroupSize, tab.DisplayFilter, tab.HexSearchIsHex, tab.DirtyLeft, tab.DirtyRight)
		}, func(_ string) {
			uikit.RenderToggleChip(p, "hx-fast-"+tab.ID, i18n.T("t_compare_hex_fast"), tab.HexRules.AlignMode == compare.HexAlignFast, func() {
				tab.HexRules.AlignMode = compare.HexAlignFast
				tab.HexResult = compare.CompareHex(tab.LeftBytes, tab.RightBytes, tab.HexRules)
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "hx-resync-"+tab.ID, i18n.T("t_compare_hex_resync"), tab.HexRules.AlignMode == compare.HexAlignResync, func() {
				tab.HexRules.AlignMode = compare.HexAlignResync
				tab.HexResult = compare.CompareHex(tab.LeftBytes, tab.RightBytes, tab.HexRules)
				m.contentRev.Bump()
			})
			for _, bpl := range []int{8, 16, 32} {
				v := bpl
				uikit.RenderToggleChip(p, fmt.Sprintf("hx-bpl-%d", v), fmt.Sprintf("%dB", v), tab.HexRules.BytesPerLine == v, func() {
					tab.HexRules.BytesPerLine = v
					tab.HexResult = compare.CompareHex(tab.LeftBytes, tab.RightBytes, tab.HexRules)
					m.contentRev.Bump()
				})
			}
			uikit.RenderToggleChip(p, "hx-diffs-"+tab.ID, i18n.T("t_compare_flt_diffs"), tab.DisplayFilter == compare.DisplayDiffs, func() {
				if tab.DisplayFilter == compare.DisplayDiffs {
					tab.DisplayFilter = compare.DisplayAll
				} else {
					tab.DisplayFilter = compare.DisplayDiffs
				}
				m.contentRev.Bump()
			})
			uikit.RenderPillButton(p, "hx-prev-"+tab.ID, uikit.IconMoveUp, i18n.T("t_compare_nav_prev_diff"), false, func() {
				m.jumpDiff(tab, -1)
			})
			uikit.RenderPillButton(p, "hx-next-"+tab.ID, uikit.IconMoveDown, i18n.T("t_compare_nav_next_diff"), false, func() {
				m.jumpDiff(tab, +1)
			})
			uikit.RenderToggleChip(p, "hx-mode-"+tab.ID, "HEX", tab.HexSearchIsHex, func() {
				tab.HexSearchIsHex = !tab.HexSearchIsHex
				m.contentRev.Bump()
			})
			if tab.DirtyLeft {
				uikit.RenderPrimaryAction(p, "hx-savel-"+tab.ID, uikit.IconSave, i18n.T("t_compare_btn_save_left"), func() {
					m.saveHexSide(tab, true)
				})
			}
			if tab.DirtyRight {
				uikit.RenderPrimaryAction(p, "hx-saver-"+tab.ID, uikit.IconSave, i18n.T("t_compare_btn_save_right"), func() {
					m.saveHexSide(tab, false)
				})
			}
		})

		// Hex / ASCII Find input
		ui.Box().Style(s.Width(170), s.NoShrink(true)).Children(func() {
			sig := uikit.BindString(&tab.HexSearchQuery)
			box := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 7), s.Align(s.Center))
			uikit.StyleInputBox(box, p, false)
			box.Children(func() {
				inp := ui.TextInputBase(sig).Placeholder(i18n.T("t_compare_hex_find_ph"))
				inp.Key("hx-find-"+tab.ID).Label(i18n.T("t_compare_hex_find_ph")).Direction(ui.LeftToRight).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text))
				inp.OnSubmit(func() {
					off := compare.FindHexBytes(tab.LeftBytes, tab.HexSearchQuery, tab.HexSearchIsHex, int(tab.HexActiveOffset)+1)
					if off >= 0 {
						tab.HexActiveOffset = int64(off)
						tab.HexReveal = true
						m.contentRev.Bump()
					} else {
						m.notifyToast(i18n.T("t_compare_hex_not_found"), tab.HexSearchQuery, "info")
					}
				})
			})
		})

		// Goto Offset input
		ui.Box().Style(s.Width(110), s.NoShrink(true)).Children(func() {
			sig := uikit.BindString(&tab.HexGotoInput)
			box := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 7), s.Align(s.Center))
			uikit.StyleInputBox(box, p, false)
			box.Children(func() {
				inp := ui.TextInputBase(sig).Placeholder("0x0000")
				inp.Key("hx-goto-"+tab.ID).Label(i18n.T("t_compare_hex_goto_ph")).Direction(ui.LeftToRight).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text))
				inp.OnSubmit(func() {
					raw := strings.TrimSpace(tab.HexGotoInput)
					base := 10
					if strings.HasPrefix(strings.ToLower(raw), "0x") {
						base = 16
						raw = raw[2:]
					}
					if v, err := strconv.ParseInt(raw, base, 64); err == nil && v >= 0 {
						tab.HexActiveOffset = v
						tab.HexReveal = true
						m.contentRev.Bump()
					}
				})
			})
		})
	})

	// Virtualized Hex Rows + Bottom Data Inspector & Checksums Strip
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		n := 0
		if tab.HexResult != nil {
			n = tab.HexResult.Stats.TotalRows
		}
		return fmt.Sprintf("%v|%p|%d|%s|%d|%s|%s", tab.Loading, tab.HexResult, n, tab.DisplayFilter, tab.HexActiveOffset, tab.LeftPath, tab.RightPath)
	}, func(_ string) {
		if tab.HexResult == nil || tab.HexResult.Stats.TotalRows == 0 {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, false, uikit.IconHex, nil)
			return
		}
		res := tab.HexResult
		rows := res.Indices
		if tab.DisplayFilter == compare.DisplayDiffs {
			rows = res.DiffRowIdxs
		}
		list := ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) {
			row := res.RowAt(i)
			bg := s.Transparent
			if row.HasDiff {
				bg = p.DangerSoft.Alpha(0.24)
			}
			if row.LeftOffset >= 0 && tab.HexActiveOffset >= row.LeftOffset && tab.HexActiveOffset < row.LeftOffset+int64(res.BytesPerLine) {
				bg = p.AccentSoft.Alpha(0.55)
			}
			lo, lh, la := compare.FormatHexRowText(row, true, res.BytesPerLine, tab.HexRules.GroupSize)
			ro, rh, ra := compare.FormatHexRowText(row, false, res.BytesPerLine, tab.HexRules.GroupSize)
			el := ui.Row().Key(fmt.Sprintf("hxr-%d", row.RowIndex)).Selectable().Direction(ui.LeftToRight).Style(
				s.Height(22), s.Width(s.Fill), s.Padding(0, 10), s.Gap(10), s.Align(s.Center),
				s.Background(bg), s.Hover(s.Background(p.CardHover.Alpha(0.6))),
			)
			el.OnClick(func() {
				if row.LeftOffset >= 0 {
					tab.HexActiveOffset = row.LeftOffset
				} else if row.RightOffset >= 0 {
					tab.HexActiveOffset = row.RightOffset
				}
				m.contentRev.Bump()
			})
			el.ContextMenu(func(menu *ui.Menu) {
				if row.HasDiff {
					menu.Item(i18n.T("t_compare_act_copy_bytes_r")).Icon(uikit.MenuIconForSVG(uikit.IconChevronRight)).OnClick(func() {
						tab.RightBytes = compare.CopyHexRowLeftToRight(tab.LeftBytes, tab.RightBytes, row)
						tab.DirtyRight = true
						tab.HexResult = compare.CompareHex(tab.LeftBytes, tab.RightBytes, tab.HexRules)
						m.contentRev.Bump()
					})
					menu.Item(i18n.T("t_compare_act_copy_bytes_l")).Icon(uikit.MenuIconForSVG(uikit.IconChevronLeft)).OnClick(func() {
						tab.LeftBytes = compare.CopyHexRowRightToLeft(tab.LeftBytes, tab.RightBytes, row)
						tab.DirtyLeft = true
						tab.HexResult = compare.CompareHex(tab.LeftBytes, tab.RightBytes, tab.HexRules)
						m.contentRev.Bump()
					})
				}
			})
			el.Children(func() {
				ui.Text(lo).Style(s.Width(68), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.NoShrink(true))
				renderColoredHexRuns(p, row, true, res.BytesPerLine, tab.HexRules.GroupSize, lh)
				ui.Text(la).Style(s.Width(132), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Accent), s.SingleLine(true), s.NoShrink(true))

				ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.Divider), s.NoShrink(true))

				ui.Text(ro).Style(s.Width(68), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.NoShrink(true))
				renderColoredHexRuns(p, row, false, res.BytesPerLine, tab.HexRules.GroupSize, rh)
				ui.Text(ra).Style(s.Width(132), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Success), s.SingleLine(true), s.NoShrink(true))
			})
		})
		list.Style(s.Grow(1), s.MinHeight(0))
		if tab.HexReveal {
			tab.HexReveal = false
			idx := int(tab.HexActiveOffset) / res.BytesPerLine
			if tab.DisplayFilter == compare.DisplayDiffs {
				idx = sort.SearchInts(rows, idx)
			}
			if idx >= 0 && idx < len(rows) {
				list.ScrollTo(idx, s.Center)
			}
		}

		// Bottom Data Inspector + Dual Checksums bar
		insL := compare.InspectBytesAt(tab.LeftBytes, tab.HexActiveOffset)
		insR := compare.InspectBytesAt(tab.RightBytes, tab.HexActiveOffset)
		ui.Column().Selectable().Style(
			s.NoShrink(true), s.Padding(6, 10), s.Gap(3),
			s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0),
		).Children(func() {
			ui.Row().Direction(ui.LeftToRight).Style(s.Gap(12), s.Wrap(true), s.Align(s.Center)).Children(func() {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("@ 0x%08X", tab.HexActiveOffset))
				ui.Text(fmt.Sprintf("L: u8=%d i16=%d u32=%d f32=%.4g | R: u8=%d i16=%d u32=%d f32=%.4g",
					insL.Uint8, insL.Int16LE, insL.Uint32LE, insL.Float32LE,
					insR.Uint8, insR.Int16LE, insR.Uint32LE, insR.Float32LE)).
					Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text))
			})
			ui.Row().Direction(ui.LeftToRight).Style(s.Gap(16), s.Wrap(true)).Children(func() {
				ui.Text(fmt.Sprintf("L CRC32:%s  MD5:%s  (%d B)", res.LeftChecksum.CRC32, res.LeftChecksum.MD5, res.LeftChecksum.Size)).
					Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
				ui.Text(fmt.Sprintf("R CRC32:%s  MD5:%s  (%d B)", res.RightChecksum.CRC32, res.RightChecksum.MD5, res.RightChecksum.Size)).
					Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
			})
		})
	})
}

// renderColoredHexRuns batches consecutive same-status bytes into runs for fast per-byte diff coloring.
func renderColoredHexRuns(p uikit.Palette, row compare.HexDiffRow, left bool, bpl, groupSize int, plainFallback string) {
	if !row.HasDiff || len(row.Cells) == 0 {
		ui.Text(plainFallback).Style(s.Grow(1), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
		return
	}
	if bpl <= 0 {
		bpl = 16
	}
	if groupSize <= 0 {
		groupSize = 1
	}
	type hexRun struct {
		status compare.DiffStatus
		text   string
	}
	var runs []hexRun
	var curBuf strings.Builder
	var curSt compare.DiffStatus
	hasCur := false
	flush := func() {
		if hasCur && curBuf.Len() > 0 {
			runs = append(runs, hexRun{status: curSt, text: curBuf.String()})
			curBuf.Reset()
		}
	}
	for i := 0; i < bpl; i++ {
		sep := ""
		if i > 0 && i%groupSize == 0 {
			sep = " "
		}
		var tok string
		st := compare.StatusSame
		if i >= len(row.Cells) {
			tok = "  "
		} else {
			c := row.Cells[i]
			st = c.Status
			has := c.HasRight
			b := c.RightByte
			if left {
				has = c.HasLeft
				b = c.LeftByte
			}
			if !has {
				tok = "--"
			} else {
				tok = fmt.Sprintf("%02X", b)
			}
		}
		if hasCur && st != curSt {
			flush()
		}
		if !hasCur || st != curSt {
			curSt = st
			hasCur = true
		}
		curBuf.WriteString(sep)
		curBuf.WriteString(tok)
	}
	flush()

	ui.Row().Direction(ui.LeftToRight).Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Align(s.Center)).Children(func() {
		for _, r := range runs {
			if r.status == compare.StatusSame {
				ui.Text(r.text).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
				continue
			}
			rbg, rfg := statusPaletteColors(p, r.status)
			ui.Box().Style(s.Background(rbg.Alpha(0.75)), s.Radius(2), s.NoShrink(true)).Children(func() {
				ui.Text(r.text).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(600)), s.TextColor(rfg), s.SingleLine(true))
			})
		}
	})
}
