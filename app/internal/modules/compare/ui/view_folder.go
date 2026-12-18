package ui

import (
	"cmp"
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderFolderSessionView(p uikit.Palette, tab *compareTab) {
	showBaseOut := tab.Kind == compare.SessionFolderMerge
	m.renderEndpointInputRow(p, tab, true, showBaseOut)

	// Toolbar row: Display filters + Name Filter + Criteria toggles + Operations.
	ui.Row().Style(
		s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.DynamicOn(func() string {
			m.contentRev.Track()
			return fmt.Sprintf("%v|%s|%s|%v|%s|%d|%v", tab.SyncConfig, tab.DisplayFilter, tab.FolderCriteria.ContentMode, tab.FolderCriteria.FlattenFolders, string(tab.SyncConfig.Preset)+fmt.Sprint(tab.FolderCriteria.ExpandArchives), tab.selectionVersion, tab.FolderShowPreview)
		}, func(_ string) {
			if tab.Kind == compare.SessionFolderMerge {
				for _, df := range []struct {
					f compare.DisplayFilter
					k string
				}{
					{compare.DisplayAll, "t_compare_flt_all"},
					{compare.DisplayConflicts, "t_compare_flt_conflicts"},
					{compare.DisplayMergeable, "t_compare_flt_mergeable"},
					{compare.DisplaySame, "t_compare_flt_same"},
				} {
					item := df
					uikit.RenderToggleChip(p, "fm-"+string(item.f), i18n.T(item.k), tab.DisplayFilter == item.f, func() {
						tab.DisplayFilter = item.f
						m.contentRev.Bump()
					})
				}
				uikit.RenderPrimaryAction(p, "fm-exec-"+tab.ID, uikit.IconPlay, i18n.T("t_compare_btn_merge_now"), func() {
					m.confirmAndRunMerge(tab)
				})
				return
			}

			if tab.Kind == compare.SessionFolderSync {
				for _, pr := range []struct {
					v compare.SyncPreset
					k string
				}{
					{compare.SyncUpdateRight, "t_compare_sync_update_r"},
					{compare.SyncUpdateLeft, "t_compare_sync_update_l"},
					{compare.SyncUpdateBoth, "t_compare_sync_update_both"},
					{compare.SyncMirrorRight, "t_compare_sync_mirror_r"},
					{compare.SyncMirrorLeft, "t_compare_sync_mirror_l"}, {compare.SyncCustom, "t_compare_sync_custom"},
				} {
					item := pr
					uikit.RenderToggleChip(p, "fs-"+string(item.v), i18n.T(item.k), tab.SyncConfig.Preset == item.v, func() {
						if tab.Loading {
							return
						}
						tab.SyncConfig = compare.DefaultSyncConfig(item.v)
						tab.viewVersion++
						if tab.FolderResult != nil {
							tab.SyncPlan = compare.BuildSyncPlan(tab.FolderResult, tab.SyncConfig)
						}
						m.contentRev.Bump()
					})
				}
				if tab.SyncConfig.Preset == compare.SyncCustom {
					m.renderCustomSyncRules(p, tab)
				}
				uikit.RenderPrimaryAction(p, "fs-go-"+tab.ID, uikit.IconPlay, i18n.T("t_compare_btn_sync_now"), func() {
					m.confirmAndRunSync(tab)
				})
				return
			}

			// Standard 2-Way Folder Compare display filters
			for _, df := range []struct {
				f compare.DisplayFilter
				k string
			}{
				{compare.DisplayAll, "t_compare_flt_all"},
				{compare.DisplayDiffs, "t_compare_flt_diffs"},
				{compare.DisplaySame, "t_compare_flt_same"},
				{compare.DisplayOrphans, "t_compare_flt_orphans"},
				{compare.DisplayLeftNewer, "t_compare_flt_left_newer"},
				{compare.DisplayRightNewer, "t_compare_flt_right_newer"},
			} {
				item := df
				uikit.RenderToggleChip(p, "fc-"+string(item.f), i18n.T(item.k), tab.DisplayFilter == item.f, func() {
					tab.DisplayFilter = item.f
					m.contentRev.Bump()
				})
			}

			// Quick Criteria toggles
			uikit.RenderToggleChip(p, "fc-bin-"+tab.ID, i18n.T("t_compare_crit_binary"), tab.FolderCriteria.ContentMode == compare.ContentBinary, func() {
				if tab.FolderCriteria.ContentMode == compare.ContentBinary {
					tab.FolderCriteria.ContentMode = compare.ContentNone
				} else {
					tab.FolderCriteria.ContentMode = compare.ContentBinary
				}
				m.runTabCompare(tab)
			})
			uikit.RenderToggleChip(p, "fc-rules-"+tab.ID, i18n.T("t_compare_crit_rules"), tab.FolderCriteria.ContentMode == compare.ContentRules, func() {
				if tab.FolderCriteria.ContentMode == compare.ContentRules {
					tab.FolderCriteria.ContentMode = compare.ContentNone
				} else {
					tab.FolderCriteria.ContentMode = compare.ContentRules
				}
				m.runTabCompare(tab)
			})
			uikit.RenderToggleChip(p, "fc-flat-"+tab.ID, i18n.T("t_compare_crit_flatten"), tab.FolderCriteria.FlattenFolders, func() {
				tab.FolderCriteria.FlattenFolders = !tab.FolderCriteria.FlattenFolders
				m.runTabCompare(tab)
			})

			uikit.RenderToggleChip(p, "fc-archive-"+tab.ID, i18n.T("t_compare_expand_archives"), tab.FolderCriteria.ExpandArchives, func() { tab.FolderCriteria.ExpandArchives = !tab.FolderCriteria.ExpandArchives; m.runTabCompare(tab) })
			// Folder action buttons
			selPaths := selectedFolderPaths(tab)
			if len(selPaths) > 0 {
				uikit.RenderPillButton(p, "fc-cpr-"+tab.ID, uikit.IconChevronRight, i18n.T("t_compare_act_copy_right"), false, func() {
					m.executeFolderCopyOrDelete(tab, "copy_right", selPaths)
				})
				uikit.RenderPillButton(p, "fc-cpl-"+tab.ID, uikit.IconChevronLeft, i18n.T("t_compare_act_copy_left"), false, func() {
					m.executeFolderCopyOrDelete(tab, "copy_left", selPaths)
				})
				uikit.RenderPillButton(p, "fc-ren-"+tab.ID, uikit.IconEdit, i18n.T("t_compare_act_batch_rename"), false, func() {
					m.openBatchRenameModal(tab, "left", selPaths)
				})
				uikit.RenderPillButton(p, "fc-cpdir-"+tab.ID, uikit.IconFolderOpen, i18n.T("t_compare_act_copy_to_folder"), false, func() {
					m.copyFolderSelectionToDirAsync(tab, "left", selPaths)
				})
			}
			uikit.RenderToggleChip(p, "fc-prev-"+tab.ID, i18n.T("t_compare_btn_preview"), tab.FolderShowPreview, func() {
				tab.FolderShowPreview = !tab.FolderShowPreview
				if !tab.FolderShowPreview {
					tab.FolderPreview = ""
				}
				m.contentRev.Bump()
			})
			uikit.RenderPillButton(p, "fc-prevd-"+tab.ID, uikit.IconMoveUp, i18n.T("t_compare_nav_prev_diff"), false, func() {
				m.jumpDiff(tab, -1)
			})
			uikit.RenderPillButton(p, "fc-nextd-"+tab.ID, uikit.IconMoveDown, i18n.T("t_compare_nav_next_diff"), false, func() {
				m.jumpDiff(tab, +1)
			})
			uikit.RenderPillButton(p, "fc-snap-"+tab.ID, uikit.IconSnapshot, i18n.T("t_compare_btn_snapshot"), false, func() {
				m.openSnapshotModal(tab)
			})
		})

		// Instant live filename search filter (no disk re-scan)
		if tab.Kind == compare.SessionFolder {
			ui.Box().Style(s.Width(156), s.NoShrink(true)).Children(func() {
				sig := uikit.BindString(&tab.SearchQuery, func(_ string) { m.contentRev.Bump() })
				box := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 7), s.Align(s.Center))
				uikit.StyleInputBox(box, p, false)
				box.Children(func() {
					inp := ui.TextInputBase(sig).Placeholder(i18n.T("t_common_search"))
					inp.Key("cmp-fsearch-"+tab.ID).Label(i18n.T("t_common_search")).
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.TextColor(p.Text))
				})
			})
		}

		// Stable outer Select / Tree popover menu button (never rebuilt inside ui.DynamicOn).
		if tab.Kind == compare.SessionFolder {
			selOpenSig := ui.NewSignal(false)
			selBtn := ui.ButtonBase().Key("fc-selmenu-"+tab.ID).Style(
				s.Height(26), s.Padding(0, 8), s.Radius(p.ControlRadius),
				s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
				s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Gap(4),
				s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
			).Label(i18n.T("t_compare_btn_select"))
			selBtn.Children(func() {
				ui.Icon(uikit.IconFilter).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary))
				ui.Text(i18n.T("t_compare_btn_select")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})
			selBtn.PopoverMenuButton(func(menu *ui.Menu) {
				menu.Item(i18n.T("t_compare_sel_all")).OnClick(func() { m.selectFolderNodes(tab, "all") })
				menu.Item(i18n.T("t_compare_sel_diffs")).OnClick(func() { m.selectFolderNodes(tab, "diffs") })
				menu.Item(i18n.T("t_compare_sel_newer")).OnClick(func() { m.selectFolderNodes(tab, "newer") })
				menu.Item(i18n.T("t_compare_sel_orphans")).OnClick(func() { m.selectFolderNodes(tab, "orphans") })
				menu.Item(i18n.T("t_compare_sel_invert")).OnClick(func() { m.selectFolderNodes(tab, "invert") })
				menu.Item(i18n.T("t_compare_sel_clear")).OnClick(func() { m.selectFolderNodes(tab, "clear") })
				menu.Separator()
				menu.Item(i18n.T("t_compare_act_expand_all")).OnClick(func() { m.setFolderExpandAll(tab, true) })
				menu.Item(i18n.T("t_compare_act_collapse_all")).OnClick(func() { m.setFolderExpandAll(tab, false) })
			}, ui.PopoverMenuButtonOptions{Open: selOpenSig})
		}

		// Compact filter input
		ui.Box().Style(s.Width(190), s.NoShrink(true)).Children(func() {
			sig := uikit.BindString(&tab.FilterConfig.NameFilter)
			box := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 7), s.Align(s.Center))
			uikit.StyleInputBox(box, p, false)
			box.Children(func() {
				inp := ui.TextInputBase(sig).Placeholder("*.go;-node_modules\\")
				inp.Key("cmp-nameflt-"+tab.ID).Label(i18n.T("t_compare_name_filter")).Direction(ui.LeftToRight).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text))
				inp.OnSubmit(func() { m.runTabCompare(tab) })
			})
		})
	})

	// Error strip if any
	ui.Show(func() bool {
		m.contentRev.Track()
		return tab.ErrorMsg != ""
	}, func() {
		uikit.RenderStripBanner(p, "cmp-ferr-"+tab.ID, p.DangerSoft, p.Danger.Alpha(0.35), p.Danger, uikit.IconAlert, tab.ErrorMsg)
	})

	switch tab.Kind {
	case compare.SessionFolderMerge:
		m.renderFolderMergeTable(p, tab)
	case compare.SessionFolderSync:
		m.renderFolderSyncTable(p, tab)
	default:
		m.renderFolderCompareTable(p, tab)
	}
}

func (m *Module) renderFolderCompareTable(p uikit.Palette, tab *compareTab) {
	// Live clickable Summary Stats Strip (Total / Diffs / Left Newer / Right Newer / Orphans / Same + Dual Total Bytes + Duration)
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		if tab.FolderResult == nil {
			return "none"
		}
		st := tab.FolderResult.Stats
		return fmt.Sprintf("%p|%s|%d|%d|%d|%d|%d|%d|%d", tab.FolderResult, tab.DisplayFilter, st.TotalFiles, st.DiffFiles, st.LeftNewerFiles, st.RightNewerFiles, st.LeftOnlyFiles, st.RightOnlyFiles, st.SameFiles)
	}, func(key string) {
		if key == "none" || tab.FolderResult == nil {
			return
		}
		st := tab.FolderResult.Stats
		ui.Row().Unselectable().Style(
			s.Padding(4, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
			s.Background(p.Card.Alpha(0.75)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			statChip := func(id, label string, col s.Color, active bool, fn func()) {
				bg := p.SurfaceSub.Alpha(0.7)
				bd := s.Transparent
				if active {
					bg = col.Alpha(0.18)
					bd = col.Alpha(0.55)
				}
				btn := ui.ButtonBase().Key(id).Style(
					s.Height(21), s.Padding(0, 7), s.Radius(99),
					s.Background(bg), s.BorderWidth(1), s.BorderColor(bd),
					s.Hover(s.Background(col.Alpha(0.14))), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				).Label(label)
				btn.Children(func() {
					ui.Text(label).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(col), s.SingleLine(true))
				})
				btn.OnClick(fn)
			}
			statChip("fst-all-"+tab.ID, fmt.Sprintf("%s %d", i18n.T("t_compare_flt_all"), st.TotalFiles), p.TextSecondary, tab.DisplayFilter == compare.DisplayAll, func() {
				tab.DisplayFilter = compare.DisplayAll
				m.contentRev.Bump()
			})
			statChip("fst-diff-"+tab.ID, fmt.Sprintf("%s %d", i18n.T("t_compare_flt_diffs"), st.TotalFiles-st.SameFiles), p.Danger, tab.DisplayFilter == compare.DisplayDiffs, func() {
				tab.DisplayFilter = compare.DisplayDiffs
				m.contentRev.Bump()
			})
			if st.LeftNewerFiles > 0 {
				statChip("fst-ln-"+tab.ID, fmt.Sprintf("%s %d", i18n.T("t_compare_st_left_newer"), st.LeftNewerFiles), p.Warning, tab.DisplayFilter == compare.DisplayLeftNewer, func() {
					tab.DisplayFilter = compare.DisplayLeftNewer
					m.contentRev.Bump()
				})
			}
			if st.RightNewerFiles > 0 {
				statChip("fst-rn-"+tab.ID, fmt.Sprintf("%s %d", i18n.T("t_compare_st_right_newer"), st.RightNewerFiles), p.Accent, tab.DisplayFilter == compare.DisplayRightNewer, func() {
					tab.DisplayFilter = compare.DisplayRightNewer
					m.contentRev.Bump()
				})
			}
			if st.LeftOnlyFiles+st.RightOnlyFiles > 0 {
				statChip("fst-orp-"+tab.ID, fmt.Sprintf("%s %d/%d", i18n.T("t_compare_flt_orphans"), st.LeftOnlyFiles, st.RightOnlyFiles), p.Purple, tab.DisplayFilter == compare.DisplayOrphans, func() {
					tab.DisplayFilter = compare.DisplayOrphans
					m.contentRev.Bump()
				})
			}
			statChip("fst-same-"+tab.ID, fmt.Sprintf("%s %d", i18n.T("t_compare_st_same"), st.SameFiles), p.Success, tab.DisplayFilter == compare.DisplaySame, func() {
				tab.DisplayFilter = compare.DisplaySame
				m.contentRev.Bump()
			})
			ui.Box().Style(s.Grow(1))
			ui.Text(fmt.Sprintf("L %s ↔ R %s · %dms", uikit.FormatBytes(st.LeftTotalBytes), uikit.FormatBytes(st.RightTotalBytes), tab.FolderResult.Duration.Milliseconds())).
				Direction(ui.LeftToRight).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.NoShrink(true))
		})
	})

	// Beyond Compare Dual-Pane Sortable Column Header: [Left Name | Size | Modified] | [Center Actions & Status] | [Right Name | Size | Modified]
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		return fmt.Sprintf("%s|%v", tab.FolderSortCol, tab.FolderSortDesc)
	}, func(_ string) {
		toggleSort := func(col string) {
			if tab.FolderSortCol == col {
				tab.FolderSortDesc = !tab.FolderSortDesc
			} else {
				tab.FolderSortCol = col
				tab.FolderSortDesc = false
			}
			m.contentRev.Bump()
		}
		sortSuffix := func(col string) string {
			if tab.FolderSortCol != col {
				return ""
			}
			if tab.FolderSortDesc {
				return " ↓"
			}
			return " ↑"
		}
		hdrBtn := func(key, text string, widthAttr s.Attr, col string) {
			btn := ui.ButtonBase().Key(key).Style(
				widthAttr, s.Height(22), s.Padding(0, 3), s.Radius(4),
				s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer),
			).Label(text)
			btn.Children(func() {
				fg := p.TextMuted
				if tab.FolderSortCol == col {
					fg = p.Accent
				}
				ui.Text(text+sortSuffix(col)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
			})
			btn.OnClick(func() { toggleSort(col) })
		}
		ui.Row().Unselectable().Style(
			s.Height(28), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
			s.Background(p.SurfaceSub.Alpha(0.7)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			// Left pane header
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
				hdrBtn("fhl-n-"+tab.ID, i18n.T("t_compare_col_left_name"), s.Of(s.Grow(1), s.MinWidth(0)), "l.name")
				hdrBtn("fhl-s-"+tab.ID, i18n.T("t_compare_col_size"), s.Of(s.Width(68), s.NoShrink(true)), "l.size")
				hdrBtn("fhl-t-"+tab.ID, i18n.T("t_compare_col_time"), s.Of(s.Width(100), s.NoShrink(true)), "l.time")
			})
			// Center gutter header
			ui.Row().Style(
				s.Width(138), s.Height(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
				s.Background(p.Card.Alpha(0.85)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1),
			).Children(func() {
				ui.Text(i18n.T("t_compare_col_status")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
			// Right pane header
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
				hdrBtn("fhr-n-"+tab.ID, i18n.T("t_compare_col_right_name"), s.Of(s.Grow(1), s.MinWidth(0)), "r.name")
				hdrBtn("fhr-s-"+tab.ID, i18n.T("t_compare_col_size"), s.Of(s.Width(68), s.NoShrink(true)), "r.size")
				hdrBtn("fhr-t-"+tab.ID, i18n.T("t_compare_col_time"), s.Of(s.Width(100), s.NoShrink(true)), "r.time")
			})
		})
	})

	// Virtualized Dual-Pane Rows via ui.List (or Loading Card / Dual-Pane Empty Drop Canvas)
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		n := 0
		if tab.FolderResult != nil {
			n = len(tab.FolderResult.Flat)
		}
		return fmt.Sprintf("%v|%p|%d|%s|%s|%d|%d|%s|%s|%s|%s|%s|%v",
			tab.Loading, tab.FolderResult, n, tab.DisplayFilter, tab.SearchQuery,
			tab.viewVersion, tab.selectionVersion, tab.FolderActive,
			tab.LeftPath, tab.RightPath, tab.LoadingDetail, tab.FolderSortCol, tab.FolderSortDesc)
	}, func(_ string) {
		if tab.FolderResult == nil {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, true, uikit.IconFolder, nil)
			return
		}
		visible := compare.FilterVisibleFolderNodes(tab.FolderResult.Roots, tab.FolderExpanded, tab.DisplayFilter, tab.SearchQuery)
		if tab.FolderSortCol != "" && len(visible) > 1 {
			visible = sortVisibleFolderNodes(visible, tab.FolderSortCol, tab.FolderSortDesc)
		}
		if len(visible) == 0 {
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(26, 26), s.TextColor(p.Success))
				ui.Text(i18n.T("t_compare_folder_no_match_filter")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
			})
			return
		}
		renderHalfCell := func(node *compare.FolderNode, entry *compare.VFSEntry, side string, bg, fg s.Color, isSel, isAct bool) {
			dropOver := ui.NewSignal(false)
			cellBg := s.Transparent
			if entry == nil {
				cellBg = p.SurfaceSub.Alpha(0.32)
			} else if isSel || isAct {
				cellBg = p.AccentSoft.Alpha(0.55)
			} else if node.Status != compare.StatusSame {
				cellBg = bg.Alpha(0.24)
			}
			cell := ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 10), s.Gap(6), s.Align(s.Center),
				s.Background(func() s.Color {
					if dropOver.Get() {
						return p.AccentSoft
					}
					return cellBg
				}),
			)
			cell.OnFileDragOver(dropOver.Set)
			cell.OnFileDrop(func(dropped []string) {
				dropOver.Set(false)
				if len(dropped) > 0 {
					m.handleSideFileDrop(tab, side, dropped)
				}
			})
			cell.Children(func() {
				if entry == nil {
					ui.Text("—").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted.Alpha(0.45)), s.Grow(1))
					return
				}
				// Indented Name + Icon
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Padding(0, 0, 0, float32(node.Depth*14))).Children(func() {
					if node.IsDir {
						exp := true
						if v, ok := tab.FolderExpanded[node.RelPath]; ok {
							exp = v
						}
						ic := uikit.IconChevronDown
						if !exp {
							ic = uikit.IconChevronRight
						}
						ui.Icon(ic).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(13, 13), s.TextColor(fg), s.NoShrink(true))
					} else {
						ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(12, 12), s.TextColor(fg), s.NoShrink(true))
					}
					nameColor := p.Text
					if node.Status != compare.StatusSame && !node.IsDir {
						nameColor = fg
					}
					name := entry.Name
					if tab.FolderCriteria.FlattenFolders {
						name = entry.RelPath
					}
					ui.Text(name).Direction(ui.LeftToRight).Style(
						s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(nameColor), s.SingleLine(true), s.Grow(1),
					)
				})
				sz, tm := "", ""
				if !node.IsDir {
					sz = uikit.FormatBytes(entry.Size)
					if !entry.ModTime.IsZero() {
						tm = entry.ModTime.Format("01-02 15:04")
					}
				}
				ui.Text(sz).Direction(ui.LeftToRight).Style(s.Width(68), s.NoShrink(true), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.SingleLine(true))
				ui.Text(tm).Direction(ui.LeftToRight).Style(s.Width(100), s.NoShrink(true), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
		}

		list := ui.List(visible, func(n *compare.FolderNode) string { return n.Key }, func(n *compare.FolderNode, _ ui.ListRow) {
			node := n
			bg, fg := statusPaletteColors(p, node.Status)
			isSel := tab.FolderSelected[node.RelPath]
			isAct := tab.FolderActive == node.RelPath
			row := ui.Row().Key("frow-"+node.Key).Style(
				s.Height(28), s.Width(s.Fill), s.Align(s.Center),
				s.Hover(s.Background(p.CardHover.Alpha(0.55))),
				s.BorderColor(p.Divider.Alpha(0.45)), s.BorderWidth(0, 0, 1, 0),
			)
			row.OnClick(func() {
				now := time.Now()
				isDbl := !node.IsDir && tab.FolderLastClickKey == node.Key && !tab.FolderLastClickAt.IsZero() && now.Sub(tab.FolderLastClickAt) < 380*time.Millisecond
				tab.FolderLastClickKey = node.Key
				tab.FolderLastClickAt = now
				tab.FolderActive = node.RelPath
				if isDbl {
					m.openSubCompareFromFolder(tab, node)
					return
				}
				if node.IsDir {
					cur := true
					if v, ok := tab.FolderExpanded[node.RelPath]; ok {
						cur = v
					}
					tab.FolderExpanded[node.RelPath] = !cur
					tab.viewVersion++
				} else {
					if tab.FolderSelected[node.RelPath] {
						delete(tab.FolderSelected, node.RelPath)
					} else {
						tab.FolderSelected[node.RelPath] = true
					}
					tab.selectionVersion++
					if tab.FolderShowPreview {
						m.loadFolderQuickPreview(tab, node)
					}
				}
				m.contentRev.Bump()
			})
			row.ContextMenu(func(menu *ui.Menu) {
				if !node.IsDir {
					menu.Item(i18n.T("t_compare_ctx_open_diff")).Icon(uikit.MenuIconForSVG(uikit.IconDiff)).OnClick(func() {
						m.openSubCompareFromFolder(tab, node)
					})
					menu.Separator()
				}
				if node.Left != nil {
					menu.Item(i18n.T("t_compare_act_copy_right")).Icon(uikit.MenuIconForSVG(uikit.IconChevronRight)).OnClick(func() {
						m.executeFolderCopyOrDelete(tab, "copy_right", []string{node.RelPath})
					})
					menu.Item(i18n.T("t_compare_act_move_right")).OnClick(func() {
						m.executeFolderCopyOrDelete(tab, "move_right", []string{node.RelPath})
					})
					menu.Item(i18n.T("t_compare_act_copy_to_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(func() {
						m.copyFolderSelectionToDirAsync(tab, "left", []string{node.RelPath})
					})
					menu.Item(i18n.T("t_compare_act_touch_right")).OnClick(func() {
						m.executeFolderCopyOrDelete(tab, "touch_right", []string{node.RelPath})
					})
				}
				if node.Right != nil {
					menu.Item(i18n.T("t_compare_act_copy_left")).Icon(uikit.MenuIconForSVG(uikit.IconChevronLeft)).OnClick(func() {
						m.executeFolderCopyOrDelete(tab, "copy_left", []string{node.RelPath})
					})
					menu.Item(i18n.T("t_compare_act_move_left")).OnClick(func() {
						m.executeFolderCopyOrDelete(tab, "move_left", []string{node.RelPath})
					})
					menu.Item(i18n.T("t_compare_act_touch_left")).OnClick(func() {
						m.executeFolderCopyOrDelete(tab, "touch_left", []string{node.RelPath})
					})
				}
				menu.Separator()
				if node.Left != nil {
					menu.Item(i18n.T("t_compare_act_del_left")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(func() {
						m.confirmDeleteSide(tab, "delete_left", []string{node.RelPath})
					})
				}
				if node.Right != nil {
					menu.Item(i18n.T("t_compare_act_del_right")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(func() {
						m.confirmDeleteSide(tab, "delete_right", []string{node.RelPath})
					})
				}
			})
			row.Children(func() {
				// LEFT PANE HALF
				renderHalfCell(node, node.Left, "left", bg, fg, isSel, isAct)

				// CENTER GUTTER: Copy → | Clickable Diff/Status Pill | Copy ←
				ui.Row().Style(
					s.Width(138), s.Height(s.Fill), s.NoShrink(true), s.Padding(0, 4), s.Gap(3),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(p.Card.Alpha(0.85)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1),
				).Children(func() {
					if node.Left != nil && node.Status != compare.StatusSame {
						rBtn := ui.ButtonBase().Key("fcr-"+node.Key).Style(
							uikit.SizeAttr(20, 20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(p.AccentSoft)), s.NoShrink(true),
						).Label(i18n.T("t_compare_act_copy_right"))
						rBtn.Children(func() {
							ui.Text("→").Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(700)), s.TextColor(p.Accent))
						})
						rBtn.OnClick(func() { m.executeFolderCopyOrDelete(tab, "copy_right", []string{node.RelPath}) })
					} else {
						ui.Box().Style(s.Width(20), s.NoShrink(true))
					}

					if !node.IsDir {
						diffBtn := ui.ButtonBase().Key("fopen-"+node.Key).Style(
							s.Grow(1), s.Height(20), s.Padding(0, 5), s.Radius(4),
							s.Background(bg.Alpha(0.75)), s.Hover(s.Background(p.AccentSoft)),
							s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
						).Label(statusShortLabel(node.Status))
						diffBtn.Children(func() {
							ui.Text(statusShortLabel(node.Status)).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(600)), s.TextColor(fg), s.SingleLine(true))
						})
						diffBtn.OnClick(func() { m.openSubCompareFromFolder(tab, node) })
					} else {
						ui.Box().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							uikit.RenderBadge(p, bg, fg, statusShortLabel(node.Status))
						})
					}

					if node.Right != nil && node.Status != compare.StatusSame {
						lBtn := ui.ButtonBase().Key("fcl-"+node.Key).Style(
							uikit.SizeAttr(20, 20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SuccessSoft)), s.NoShrink(true),
						).Label(i18n.T("t_compare_act_copy_left"))
						lBtn.Children(func() {
							ui.Text("←").Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(700)), s.TextColor(p.Success))
						})
						lBtn.OnClick(func() { m.executeFolderCopyOrDelete(tab, "copy_left", []string{node.RelPath}) })
					} else {
						ui.Box().Style(s.Width(20), s.NoShrink(true))
					}
				})

				// RIGHT PANE HALF
				renderHalfCell(node, node.Right, "right", bg, fg, isSel, isAct)
			})
		})
		list.Style(s.Grow(1), s.MinHeight(0))
		if tab.revealFolder {
			tab.revealFolder = false
			for i, n := range visible {
				if n.RelPath == tab.FolderActive {
					list.ScrollTo(i, s.Center)
					break
				}
			}
		}
	})

	// Optional collapsible quick preview strip for active file
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		if !tab.FolderShowPreview {
			return "off"
		}
		return tab.FolderActive + "|" + tab.FolderPreview
	}, func(k string) {
		if k == "off" {
			return
		}
		ui.Column().Selectable().Key("fc-prev-pane-"+tab.ID).Style(
			s.Height(130), s.NoShrink(true), s.Padding(6, 12), s.Gap(4),
			s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0), s.Overflow(s.Clip),
		).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_compare_btn_preview")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
				if tab.FolderActive != "" {
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, tab.FolderActive)
				}
			})
			txt := tab.FolderPreview
			if strings.TrimSpace(txt) == "" {
				txt = i18n.T("t_compare_folder_preview_hint")
			}
			ui.Text(txt).Direction(ui.LeftToRight).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
		})
	})
}

func (m *Module) selectFolderNodes(tab *compareTab, mode string) {
	if tab == nil || tab.FolderResult == nil {
		return
	}
	tab.selectionVersion++
	if mode == "clear" {
		tab.FolderSelected = map[string]bool{}
		m.contentRev.Bump()
		return
	}
	next := map[string]bool{}
	for _, n := range tab.FolderResult.Flat {
		if n.IsDir {
			continue
		}
		switch mode {
		case "all":
			next[n.RelPath] = true
		case "diffs":
			if n.Status != compare.StatusSame {
				next[n.RelPath] = true
			}
		case "newer":
			if n.Status == compare.StatusLeftNewer || n.Status == compare.StatusRightNewer {
				next[n.RelPath] = true
			}
		case "orphans":
			if n.Status == compare.StatusLeftOnly || n.Status == compare.StatusRightOnly {
				next[n.RelPath] = true
			}
		case "invert":
			if !tab.FolderSelected[n.RelPath] {
				next[n.RelPath] = true
			}
		}
	}
	tab.FolderSelected = next
	m.contentRev.Bump()
}

func (m *Module) setFolderExpandAll(tab *compareTab, expanded bool) {
	if tab == nil || tab.FolderResult == nil {
		return
	}
	for _, n := range tab.FolderResult.Flat {
		if n.IsDir {
			tab.FolderExpanded[n.RelPath] = expanded
			tab.viewVersion++
		}
	}
	m.contentRev.Bump()
}

func (m *Module) copyFolderSelectionToDirAsync(t *compareTab, side string, paths []string) {
	if !m.canWrite(t) {
		return
	}
	nodes, err := compare.SelectedEntries(t.FolderResult, paths)
	if err != nil {
		m.notifyToast(i18n.T("t_compare_op_failed"), err.Error(), "error")
		return
	}
	spec := m.endpointFor(t.LeftPath, t.LeftHostID)
	if side == "right" {
		spec = m.endpointFor(t.RightPath, t.RightHostID)
	}
	opts := m.vfsOpenOpts()
	m.runWrite(t, func(ctx context.Context, p progressFn) error {
		out, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: i18n.T("t_compare_act_copy_to_folder"), Directory: true})
		if err != nil {
			return err
		}
		if len(out) == 0 || out[0] == "" {
			return context.Canceled
		}
		src, err := compare.OpenVFS(ctx, spec, opts)
		if err != nil {
			return err
		}
		defer src.Close()
		return compare.ApplyFolderSelection(ctx, src, compare.NewLocalVFS(out[0]), nodes, side == "left", "export", true, p)
	}, nil)
}

func (m *Module) renderFolderSyncTable(p uikit.Palette, tab *compareTab) {
	// Dry-Run Summary bar
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		if tab.SyncPlan == nil {
			return "none"
		}
		sm := tab.SyncPlan.Summary
		return fmt.Sprintf("%d|%d|%d|%d|%d|%d", sm.CopyToRightFiles, sm.CopyToLeftFiles, sm.DeleteLeftFiles, sm.DeleteRightFiles, sm.Conflicts, sm.CopyBytes)
	}, func(_ string) {
		if tab.SyncPlan == nil {
			return
		}
		sm := tab.SyncPlan.Summary
		ui.Row().Style(s.Padding(6, 12), s.Gap(8), s.Align(s.Center), s.NoShrink(true), s.Background(p.AccentSoft.Alpha(0.35)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			uikit.RenderBadge(p, p.SuccessSoft, p.Success, fmt.Sprintf("→ %d", sm.CopyToRightFiles))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("← %d", sm.CopyToLeftFiles))
			uikit.RenderBadge(p, p.DangerSoft, p.Danger, fmt.Sprintf("✕ L:%d R:%d", sm.DeleteLeftFiles, sm.DeleteRightFiles))
			if sm.Conflicts > 0 {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, fmt.Sprintf("! %d", sm.Conflicts))
			}
			ui.Text(i18n.Tf("t_compare_sync_bytes_preview", i18n.Args{"bytes": uikit.FormatBytes(sm.CopyBytes)})).
				Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1))
		})
	})

	// Dual-pane header for Folder Sync
	ui.Row().Unselectable().Style(
		s.Height(26), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
		s.Background(p.SurfaceSub.Alpha(0.7)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.Text(i18n.T("t_compare_col_left_name")).Style(s.Grow(1), s.Padding(0, 10), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		ui.Row().Style(s.Width(180), s.Height(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Card.Alpha(0.85)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1)).Children(func() {
			ui.Text(i18n.T("t_compare_col_status")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		})
		ui.Text(i18n.T("t_compare_col_right_name")).Style(s.Grow(1), s.Padding(0, 10), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
	})

	ui.DynamicOn(func() string {
		m.contentRev.Track()
		n := 0
		if tab.SyncPlan != nil {
			n = len(tab.SyncPlan.Items)
		}
		return fmt.Sprintf("%d|%v|%p|%d|%s|%s|%s", tab.viewVersion, tab.Loading, tab.SyncPlan, n, tab.LeftPath, tab.RightPath, tab.LoadingDetail)
	}, func(_ string) {
		if tab.SyncPlan == nil {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, true, uikit.IconSwitch, nil)
			return
		}
		if len(tab.SyncPlan.Items) == 0 {
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(26, 26), s.TextColor(p.Success))
				ui.Text(i18n.T("t_compare_st_same")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
			})
			return
		}
		ui.List(tab.SyncPlan.Items, func(it *compare.SyncPlanItem) string { return it.RelPath }, func(it *compare.SyncPlanItem, _ ui.ListRow) {
			item := it
			bg, fg := statusPaletteColors(p, item.Status)
			ui.Row().Key("srow-"+item.RelPath).Style(
				s.Height(28), s.Width(s.Fill), s.Align(s.Center),
				s.BorderColor(p.Divider.Alpha(0.45)), s.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				// Left half
				lBg := bg.Alpha(0.20)
				if item.Left == nil {
					lBg = p.SurfaceSub.Alpha(0.32)
				}
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Background(lBg)).Children(func() {
					if item.Left != nil {
						ui.Text(item.Left.RelPath).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
						ui.Text(uikit.FormatBytes(item.Left.Size)).Direction(ui.LeftToRight).Style(s.Width(64), s.NoShrink(true), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
					} else {
						ui.Text("—").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted.Alpha(0.45)))
					}
				})
				// Center sync action pill
				ui.Row().Style(s.Width(180), s.Height(s.Fill), s.NoShrink(true), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Card.Alpha(0.85)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1)).Children(func() {
					uikit.RenderPillButton(p, "sact-"+item.RelPath, nil, syncActionLabel(item.Action), item.Action != compare.SyncNone, func() {
						if tab.Loading {
							return
						}
						item.Action = nextSyncAction(item.Action)
						for !item.Allows(item.Action) {
							item.Action = nextSyncAction(item.Action)
						}
						tab.viewVersion++
						item.Override = true
						tab.SyncPlan.RecomputeSummary()
						m.contentRev.Bump()
					})
				})
				// Right half
				rBg := bg.Alpha(0.20)
				if item.Right == nil {
					rBg = p.SurfaceSub.Alpha(0.32)
				}
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Background(rBg)).Children(func() {
					if item.Right != nil {
						ui.Text(item.Right.RelPath).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
						ui.Text(uikit.FormatBytes(item.Right.Size)).Direction(ui.LeftToRight).Style(s.Width(64), s.NoShrink(true), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
					} else {
						ui.Text("—").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted.Alpha(0.45)))
					}
				})
				_ = fg
			})
		}).Style(s.Grow(1), s.MinHeight(0))
	})
}

func (m *Module) renderFolderMergeTable(p uikit.Palette, tab *compareTab) {
	// Dual-pane header for 3-Way Folder Merge
	ui.Row().Unselectable().Style(
		s.Height(26), s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
		s.Background(p.SurfaceSub.Alpha(0.7)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.Text(i18n.T("t_compare_col_left_name")).Style(s.Grow(1), s.Padding(0, 10), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		ui.Row().Style(s.Width(200), s.Height(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Card.Alpha(0.85)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1)).Children(func() {
			ui.Text(i18n.T("t_compare_col_status")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		})
		ui.Text(i18n.T("t_compare_col_right_name")).Style(s.Grow(1), s.Padding(0, 10), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
	})

	ui.DynamicOn(func() string {
		m.contentRev.Track()
		n := 0
		if tab.MergeResult != nil {
			n = len(tab.MergeResult.Entries)
		}
		return fmt.Sprintf("%d|%v|%p|%d|%s|%s|%s|%s", tab.viewVersion, tab.Loading, tab.MergeResult, n, tab.DisplayFilter, tab.LeftPath, tab.RightPath, tab.LoadingDetail)
	}, func(_ string) {
		if tab.MergeResult == nil {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, true, uikit.IconMerge, nil)
			return
		}
		if len(tab.MergeResult.Entries) == 0 {
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(i18n.T("t_compare_merge_empty_hint")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
			})
			return
		}
		var filtered []*compare.FolderMergeEntry
		for _, e := range tab.MergeResult.Entries {
			switch tab.DisplayFilter {
			case compare.DisplayConflicts:
				if e.Status != compare.StatusConflict {
					continue
				}
			case compare.DisplayMergeable:
				if e.Status == compare.StatusSame || e.Status == compare.StatusConflict {
					continue
				}
			case compare.DisplaySame:
				if e.Status != compare.StatusSame {
					continue
				}
			}
			filtered = append(filtered, e)
		}
		ui.List(filtered, func(e *compare.FolderMergeEntry) string { return e.RelPath }, func(e *compare.FolderMergeEntry, _ ui.ListRow) {
			entry := e
			bg, fg := statusPaletteColors(p, entry.Status)
			ui.Row().Key("mrow-"+entry.RelPath).Style(
				s.Height(28), s.Width(s.Fill), s.Align(s.Center),
				s.BorderColor(p.Divider.Alpha(0.45)), s.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				lBg := bg.Alpha(0.22)
				if entry.Left == nil {
					lBg = p.SurfaceSub.Alpha(0.32)
				}
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Background(lBg)).Children(func() {
					if entry.Left != nil {
						ui.Text(entry.RelPath).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
					} else {
						ui.Text("—").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted.Alpha(0.45)))
					}
				})
				ui.Row().Style(s.Width(200), s.Height(s.Fill), s.NoShrink(true), s.Padding(0, 6), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Card.Alpha(0.85)), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1)).Children(func() {
					uikit.RenderBadge(p, bg, fg, statusShortLabel(entry.Status))
					uikit.RenderPillButton(p, "mres-"+entry.RelPath, nil, mergeResolutionLabel(entry.Resolution), entry.Resolution != compare.MergeSkip, func() {
						if tab.Loading {
							return
						}
						entry.Resolution = nextMergeResolution(entry.Resolution)
						for !entry.Allows(entry.Resolution) {
							entry.Resolution = nextMergeResolution(entry.Resolution)
						}
						tab.viewVersion++
						m.contentRev.Bump()
					})
				})
				rBg := bg.Alpha(0.22)
				if entry.Right == nil {
					rBg = p.SurfaceSub.Alpha(0.32)
				}
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Background(rBg)).Children(func() {
					if entry.Right != nil {
						ui.Text(entry.RelPath).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
					} else {
						ui.Text("—").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted.Alpha(0.45)))
					}
				})
			})
		}).Style(s.Grow(1), s.MinHeight(0))
	})
}

func (m *Module) confirmDeleteSide(tab *compareTab, op string, relPaths []string) {
	if !m.canWrite(tab) {
		return
	}
	epoch, input := tab.epoch, tab.input()
	nodes, err := compare.SelectedEntries(tab.FolderResult, relPaths)
	if err != nil {
		m.notifyToast(i18n.T("t_compare_op_failed"), err.Error(), "error")
		return
	}
	count := 0
	for _, n := range nodes {
		if op == "delete_left" && n.Left != nil || op == "delete_right" && n.Right != nil {
			count++
		}
	}
	if m.host == nil {
		m.executeFolderCopyOrDelete(tab, op, relPaths)
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_compare_confirm_del_title"),
		Message:      i18n.Tf("t_compare_confirm_del_msg", i18n.Args{"count": count}),
		ConfirmLabel: i18n.T("t_common_delete"),
		Danger:       true,
		OnConfirm: func() {
			if tab.epoch != epoch || tab.input() != input {
				return
			}
			m.executeFolderCopyOrDelete(tab, op, relPaths)
		},
	})
}

func (m *Module) confirmAndRunSync(tab *compareTab) {
	if tab == nil || tab.SyncPlan == nil {
		return
	}
	if !m.canWrite(tab) {
		return
	}
	version, plan, epoch := tab.viewVersion, tab.SyncPlan, tab.epoch
	sm := tab.SyncPlan.Summary
	if m.host == nil {
		m.executeFolderSync(tab)
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title: i18n.T("t_compare_confirm_sync_title"), Details: i18n.T("t_compare_backup_hint"),
		Message: i18n.Tf("t_compare_confirm_sync_msg", i18n.Args{
			"copy":   sm.CopyToRightFiles + sm.CopyToLeftFiles,
			"delete": sm.DeleteLeftFiles + sm.DeleteRightFiles,
		}),
		ConfirmLabel: i18n.T("t_compare_btn_sync_now"),
		Danger:       sm.DeleteLeftFiles+sm.DeleteRightFiles > 0,
		OnConfirm: func() {
			if tab.epoch == epoch && tab.viewVersion == version && tab.SyncPlan == plan {
				m.executeFolderSync(tab)
			}
		},
	})
}

func selectedFolderPaths(tab *compareTab) []string {
	var out []string
	for rel, ok := range tab.FolderSelected {
		if ok {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}

func syncActionLabel(a compare.SyncAction) string {
	switch a {
	case compare.SyncCopyToRight:
		return "→ " + i18n.T("t_compare_sync_act_copy_r")
	case compare.SyncCopyToLeft:
		return "← " + i18n.T("t_compare_sync_act_copy_l")
	case compare.SyncDeleteLeft:
		return "✕ " + i18n.T("t_compare_sync_act_del_l")
	case compare.SyncDeleteRight:
		return "✕ " + i18n.T("t_compare_sync_act_del_r")
	case compare.SyncConflict:
		return "! " + i18n.T("t_compare_st_conflict")
	default:
		return "= " + i18n.T("t_compare_sync_act_skip")
	}
}

func nextSyncAction(a compare.SyncAction) compare.SyncAction {
	order := []compare.SyncAction{
		compare.SyncCopyToRight,
		compare.SyncCopyToLeft,
		compare.SyncDeleteRight,
		compare.SyncDeleteLeft,
		compare.SyncNone,
	}
	for i, cur := range order {
		if cur == a {
			return order[(i+1)%len(order)]
		}
	}
	return compare.SyncNone
}

func mergeResolutionLabel(r compare.MergeResolution) string {
	switch r {
	case compare.MergeTakeLeft:
		return i18n.T("t_compare_take_left")
	case compare.MergeTakeRight:
		return i18n.T("t_compare_take_right")
	case compare.MergeTakeBase:
		return i18n.T("t_compare_take_base")
	case compare.MergeResolveText3Way:
		return i18n.T("t_compare_merge_auto_text")
	case compare.MergeDeleteOut:
		return i18n.T("t_common_delete")
	default:
		return i18n.T("t_compare_sync_act_skip")
	}
}

func nextMergeResolution(r compare.MergeResolution) compare.MergeResolution {
	order := []compare.MergeResolution{
		compare.MergeTakeLeft,
		compare.MergeTakeRight,
		compare.MergeTakeBase,
		compare.MergeResolveText3Way,
		compare.MergeDeleteOut,
		compare.MergeSkip,
	}
	for i, cur := range order {
		if cur == r {
			return order[(i+1)%len(order)]
		}
	}
	return compare.MergeTakeLeft
}

func sortVisibleFolderNodes(in []*compare.FolderNode, col string, desc bool) []*compare.FolderNode {
	right := strings.HasPrefix(col, "r.")
	_, field, ok := strings.Cut(col, ".")
	if !ok {
		field = col
	}
	less := func(a, b *compare.FolderNode) bool {
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		x, y := a.Left, b.Left
		if right {
			x, y = a.Right, b.Right
		}
		if x == nil || y == nil {
			return x != nil
		}
		order := 0
		switch field {
		case "size":
			order = cmp.Compare(x.Size, y.Size)
		case "time":
			order = x.ModTime.Compare(y.ModTime)
		}
		if order == 0 {
			order = strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
		}
		if desc {
			return order > 0
		}
		return order < 0
	}
	var roots, stack []*compare.FolderNode
	byParent := map[*compare.FolderNode][]*compare.FolderNode{}
	for _, n := range in {
		for len(stack) > n.Depth {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			roots = append(roots, n)
		} else {
			p := stack[len(stack)-1]
			byParent[p] = append(byParent[p], n)
		}
		if n.IsDir {
			stack = append(stack, n)
		}
	}
	out := make([]*compare.FolderNode, 0, len(in))
	var walk func([]*compare.FolderNode)
	walk = func(group []*compare.FolderNode) {
		sort.SliceStable(group, func(i, j int) bool { return less(group[i], group[j]) })
		for _, n := range group {
			out = append(out, n)
			if children := byParent[n]; len(children) > 0 {
				walk(children)
			}
		}
	}
	walk(roots)
	return out
}

func (m *Module) renderCustomSyncRules(p uikit.Palette, t *compareTab) {
	c := &t.SyncConfig
	for _, rule := range []struct {
		status compare.DiffStatus
		action *compare.SyncAction
	}{
		{compare.StatusLeftOnly, &c.LeftOrphanAction}, {compare.StatusRightOnly, &c.RightOrphanAction}, {compare.StatusLeftNewer, &c.LeftNewerAction}, {compare.StatusRightNewer, &c.RightNewerAction}, {compare.StatusDiff, &c.DiffAction},
	} {
		uikit.RenderPillButton(p, "custom-"+string(rule.status), nil, statusShortLabel(rule.status)+" · "+syncActionLabel(*rule.action), *rule.action != compare.SyncNone, func() {
			if t.Loading {
				return
			}
			next := nextSyncAction(*rule.action)
			for rule.status == compare.StatusLeftOnly && (next == compare.SyncCopyToLeft || next == compare.SyncDeleteRight) || rule.status == compare.StatusRightOnly && (next == compare.SyncCopyToRight || next == compare.SyncDeleteLeft) {
				next = nextSyncAction(next)
			}
			*rule.action = next
			if t.FolderResult != nil {
				t.SyncPlan = compare.BuildSyncPlan(t.FolderResult, t.SyncConfig)
			}
			t.viewVersion++
			m.contentRev.Bump()
		})
	}
}

func (m *Module) confirmAndRunMerge(t *compareTab) {
	if !m.canWrite(t) || t.MergeResult == nil {
		return
	}
	output, epoch, version := t.OutputPath, t.epoch, t.viewVersion
	if strings.TrimSpace(output) == "" {
		m.notifyToast(i18n.T("t_compare_merge_need_output"), "", "warning")
		return
	}
	copies, deletes := 0, 0
	for _, e := range t.MergeResult.Entries {
		switch e.Resolution {
		case compare.MergeDeleteOut:
			deletes++
		case compare.MergeSkip:
		default:
			copies++
		}
	}
	if m.host == nil {
		return
	}
	m.host.Confirm(host.ConfirmSpec{Title: i18n.T("t_compare_btn_merge_now"), ConfirmLabel: i18n.T("t_compare_btn_merge_now"), Danger: deletes > 0,
		Message: i18n.Tf("t_compare_confirm_sync_msg", i18n.Args{"copy": copies, "delete": deletes}), Details: compare.SafeLabel(output) + "\n" + i18n.T("t_compare_backup_hint"),
		OnConfirm: func() {
			if t.epoch == epoch && t.viewVersion == version && t.OutputPath == output {
				m.executeFolderMergeNow(t)
			}
		}})
}
