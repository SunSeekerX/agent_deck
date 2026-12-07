package ui

import (
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type swHeaderKey struct {
	rev          uint64
	listRev      uint64
	dataRev      uint64
	viewRev      uint64
	checkedRev   uint64
	query        string
	scanningFast bool
	scanningAppX bool
	syncingWG    bool
	loaded       bool
	scanErr      string
	appxWarn     string
	sourceFilter string
	showSystem   bool
	sortBy       softwaremgr.SortField
	sortAsc      bool
	locale       string
}

type swListKey struct {
	dataRev    uint64
	viewRev    uint64
	query      string
	entryCount int
	locale     string
}

type swDetailKey struct {
	rev         uint64
	dataRev     uint64
	selectedID  string
	detailOpen  bool
	measuringID string
	locale      string
}

func (m *Module) renderSoftwareModule(p uikit.Palette) {
	m.ensureScanned()

	headerKey := func() swHeaderKey {
		m.headerRev.Track()
		m.listRev.Track()
		uikit.TrackQuery()
		return swHeaderKey{
			rev:          m.headerRev.Peek(),
			listRev:      m.listRev.Peek(),
			dataRev:      m.ws.dataRev.Value(),
			viewRev:      m.ws.rev.Value(),
			checkedRev:   m.ws.checkedRev.Value(),
			query:        m.activeQuery(),
			scanningFast: m.ws.ScanningFast,
			scanningAppX: m.ws.ScanningAppX,
			syncingWG:    m.ws.SyncingWinGet,
			loaded:       m.ws.Loaded,
			scanErr:      m.ws.ScanErr,
			appxWarn:     m.ws.Report.AppXWarning,
			sourceFilter: m.ws.SourceFilter,
			showSystem:   m.ws.ShowSystem,
			sortBy:       m.ws.SortBy,
			sortAsc:      m.ws.SortAsc,
			locale:       i18n.Active(),
		}
	}

	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(10, 14), style.Gap(8)).Children(func() {
		ui.Shortcut(ui.Cmd, ui.KeyA, func() {
			if m.hasBlockingModal() {
				return
			}
			if cur := ui.Current(); cur != nil && cur.FocusTakesText() {
				return
			}
			m.selectAllVisible()
		})
		ui.Shortcut(0, ui.KeyEscape, func() {
			if m.hasBlockingModal() {
				return
			}
			if cur := ui.Current(); cur != nil && cur.FocusTakesText() {
				return
			}
			if len(m.ws.CheckedIDs) > 0 {
				m.clearSelection()
				return
			}
			if m.ws.DetailOpen {
				m.ws.DetailOpen = false
				m.detailRev.Bump()
				m.listRev.Bump()
			}
		})

		// 1. 顶部态势横幅 + 动态 Loading 提示 + 2. 多维筛选排序条
		ui.DynamicOn(headerKey, func(_ swHeaderKey) {
			rep := m.ws.Report
			sum := rep.Summary
			items := m.filteredEntries()
			checkedList, _ := m.checkedEntries()

			ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(10), style.Radius(11), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), style.NoShrink(true)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(220), style.Gap(3)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconPackage).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_software_title")).Style(style.FontSize(p.FS(14.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
						if m.ws.ScanningFast {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_software_badge_scanning"))
						} else if m.ws.Loaded {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_software_badge_scanned_ms", i18n.Args{"ms": rep.ElapsedMs}))
						}
						if m.ws.ScanningAppX {
							uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.T("t_software_badge_loading_appx"))
						}
						if rep.WinGetLoaded {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_software_badge_winget_linked", i18n.Args{"count": sum.WinGetCount}))
						}
						if rep.IsAdmin {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_admin_ready"))
						}
					})
					ui.Text(i18n.T("t_software_subtitle")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})

				ui.Row().Style(style.Gap(6), style.NoShrink(true), style.Align(style.Center), style.Wrap(true)).Children(func() {
					rescanLbl := i18n.T("t_software_btn_refresh")
					if m.ws.ScanningFast {
						rescanLbl = i18n.T("t_software_badge_scanning")
					}
					uikit.RenderPillButton(p, "sw-refresh", uikit.IconRefresh, rescanLbl, m.ws.ScanningFast, func() {
						m.ScanAllAsync(true)
						m.headerRev.Bump()
					})

					wgLbl := i18n.T("t_software_btn_sync_winget")
					if m.ws.SyncingWinGet {
						wgLbl = i18n.T("t_software_badge_syncing_winget")
					}
					uikit.RenderPillButton(p, "sw-winget", uikit.IconLink, wgLbl, m.ws.SyncingWinGet, func() {
						m.SyncWinGetAsync()
						m.headerRev.Bump()
					})

					uikit.RenderPillButton(p, "sw-export", uikit.IconDownload, i18n.T("t_software_btn_export"), false, func() {
						m.OpenExportModal()
					})

					if len(checkedList) > 0 {
						uikit.RenderDangerAction(p, "sw-batch-open", uikit.IconTrash, i18n.Tf("t_software_btn_batch_uninstall", i18n.Args{"count": len(checkedList)}), func() {
							m.OpenBatchModal(true)
						})
					}
				})
			})

			if m.ws.ScanningFast || m.ws.SyncingWinGet {
				title := i18n.T("t_software_loading_scan_title")
				desc := i18n.T("t_software_loading_scan_desc")
				if m.ws.SyncingWinGet && !m.ws.ScanningFast {
					title = i18n.T("t_software_loading_winget_title")
					desc = i18n.T("t_software_loading_winget_desc")
				}
				uikit.RenderBusyLoadingCard(p, "sw-busy", title, desc, "", "", false, 0, "", nil)
			} else if m.ws.ScanErr != "" {
				ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(7, 11), style.Gap(8), style.Radius(9), style.Align(style.Center), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35)), style.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
					ui.Text(m.ws.ScanErr).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger), style.Grow(1))
					uikit.RenderPillButton(p, "sw-err-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
						m.ws.ScanErr = ""
						m.headerRev.Bump()
					})
				})
			} else if rep.AppXWarning != "" {
				ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(7, 11), style.Gap(8), style.Radius(9), style.Align(style.Center), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.35)), style.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Warning), style.NoShrink(true))
					ui.Text(i18n.Tf("t_software_appx_warning_banner", i18n.Args{"err": rep.AppXWarning})).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning), style.Grow(1))
					uikit.RenderPillButton(p, "sw-appx-warn-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
						m.ws.Report.AppXWarning = ""
						m.headerRev.Bump()
					})
				})
			}

			ui.Column().Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(7), style.Radius(10), style.NoShrink(true), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				counts := m.sourceCounts()
				allCnt, win32Cnt, appxCnt, wingetCnt, orphanCnt := counts[0], counts[1], counts[2], counts[3], counts[4]
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
					sources := []struct {
						id    string
						label string
					}{
						{"all", i18n.Tf("t_software_filter_all", i18n.Args{"count": allCnt})},
						{"win32", i18n.Tf("t_software_filter_win32", i18n.Args{"count": win32Cnt})},
						{"appx", i18n.Tf("t_software_filter_appx", i18n.Args{"count": appxCnt})},
						{"winget", i18n.Tf("t_software_filter_winget", i18n.Args{"count": wingetCnt})},
						{"orphan", i18n.Tf("t_software_filter_orphan", i18n.Args{"count": orphanCnt})},
					}
					for _, sf := range sources {
						sfID := sf.id
						uikit.RenderToggleChip(p, "sw-sf-"+sfID, sf.label, m.ws.SourceFilter == sfID, func() {
							m.ws.SourceFilter = sfID
							m.ws.rev.Bump()
							m.headerRev.Bump()
							m.listRev.Bump()
						})
					}
					ui.Spacer()
					uikit.RenderToggleChip(p, "sw-show-sys", i18n.Tf("t_software_toggle_system", i18n.Args{"count": sum.SystemCount}), m.ws.ShowSystem, func() {
						m.ws.ShowSystem = !m.ws.ShowSystem
						m.ws.rev.Bump()
						m.headerRev.Bump()
						m.listRev.Bump()
					})
				})

				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_software_sort_label")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true))
					sorts := []struct {
						field softwaremgr.SortField
						label string
					}{
						{softwaremgr.SortBySize, i18n.T("t_software_sort_size")},
						{softwaremgr.SortByName, i18n.T("t_software_sort_name")},
						{softwaremgr.SortByDate, i18n.T("t_software_sort_date")},
						{softwaremgr.SortByPublisher, i18n.T("t_software_sort_publisher")},
					}
					for _, s := range sorts {
						sf := s.field
						active := m.ws.SortBy == sf
						lbl := s.label
						if active {
							if m.ws.SortAsc {
								lbl += " ↑"
							} else {
								lbl += " ↓"
							}
						}
						uikit.RenderToggleChip(p, "sw-sort-"+string(sf), lbl, active, func() {
							m.setSort(sf)
						})
					}
					ui.Spacer()
					ui.Text(i18n.Tf("t_software_summary_strip", i18n.Args{
						"shown": len(items),
						"total": sum.TotalCount,
						"size":  softwaremgr.FormatBytes(sum.VisibleSizeBytes),
					})).Style(style.FontSize(p.FS(11.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
			})
		})

		// 3. 主体双栏区（左：高密度虚拟滚动软件列表；右：按需展开详情面板，ScrollView 永不重置）
		ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Gap(10), style.Align(style.Stretch)).Children(func() {
			// 左侧软件列表面板
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Radius(10), style.Overflow(style.Clip), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				ui.DynamicOn(func() struct {
					allChecked bool
					locale     string
				} {
					m.listRev.Track()
					uikit.TrackQuery()
					return struct {
						allChecked bool
						locale     string
					}{allChecked: m.allVisibleChecked(), locale: i18n.Active()}
				}, func(_ struct {
					allChecked bool
					locale     string
				}) {
					m.renderSoftwareTableHeader(p)
				})

				ui.DynamicOn(func() swListKey {
					m.listRev.Track()
					uikit.TrackQuery()
					return swListKey{
						dataRev:    m.ws.dataRev.Value(),
						viewRev:    m.ws.rev.Value(),
						query:      m.activeQuery(),
						entryCount: len(m.ws.Report.Entries),
						locale:     i18n.Active(),
					}
				}, func(_ swListKey) {
					items := m.filteredEntries()
					if len(items) == 0 {
						m.renderSoftwareEmptyState(p)
					} else {
						m.renderSoftwareList(p, items)
					}
				})
			})

			// 右侧软件详情与操作面板（ScrollView 挂载在 detailRev DynamicOn 外部）
			ui.Show(func() bool {
				m.detailRev.Track()
				m.listRev.Track()
				_, hasSel := m.selectedEntry()
				return m.ws.DetailOpen && hasSel
			}, func() {
				m.renderSoftwareDetailPanel(p)
			})
		})

		// 4. 底部多选批量操作 bar
		ui.DynamicOn(func() struct {
			checkedRev uint64
			dataRev    uint64
			count      int
			locale     string
		} {
			m.listRev.Track()
			m.headerRev.Track()
			checkedList, _ := m.checkedEntries()
			return struct {
				checkedRev uint64
				dataRev    uint64
				count      int
				locale     string
			}{
				checkedRev: m.ws.checkedRev.Value(),
				dataRev:    m.ws.dataRev.Value(),
				count:      len(checkedList),
				locale:     i18n.Active(),
			}
		}, func(bk struct {
			checkedRev uint64
			dataRev    uint64
			count      int
			locale     string
		}) {
			if bk.count == 0 {
				return
			}
			checkedList, checkedBytes := m.checkedEntries()
			if len(checkedList) > 0 {
				m.renderBatchSelectionBar(p, checkedList, checkedBytes)
			}
		})
	})
}

func (m *Module) renderSoftwareTableHeader(p uikit.Palette) {
	allChecked := m.allVisibleChecked()

	ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		renderSoftCheckbox(p, "sw-chk-all", allChecked, false, i18n.T("t_software_action_select_all"), func() {
			m.selectAllVisible()
		})

		ui.Text(i18n.T("t_software_col_name")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
		ui.Text(i18n.T("t_software_col_date")).Style(style.Width(82), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
		ui.Text(i18n.T("t_software_col_size")).Style(style.Width(76), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
		ui.Text(i18n.T("t_software_col_actions")).Style(style.Width(134), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
	})
}

func (m *Module) renderSoftwareEmptyState(p uikit.Palette) {
	ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.Padding(28)).Children(func() {
		ui.Icon(uikit.IconPackage).Style(uikit.SizeAttr(30, 30), style.TextColor(p.TextMuted))
		ui.Text(i18n.T("t_software_empty_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
		ui.Text(i18n.T("t_software_empty_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
		if m.ws.SourceFilter != "all" || m.activeQuery() != "" || !m.ws.ShowSystem {
			uikit.RenderPillButton(p, "sw-empty-reset", uikit.IconRefresh, i18n.T("t_software_btn_reset_filter"), false, func() {
				m.ws.SourceFilter = "all"
				if m.host != nil {
					m.host.SetQuery("")
				}
				m.ws.rev.Bump()
				m.headerRev.Bump()
				m.listRev.Bump()
			})
		}
	})
}

func (m *Module) renderSoftwareList(p uikit.Palette, items []softwaremgr.SoftwareEntry) {
	ui.List(items, func(it softwaremgr.SoftwareEntry) string { return it.ID }, func(it softwaremgr.SoftwareEntry, _ ui.ListRow) {
		entry := it
		id := entry.ID

		row := ui.ButtonBase().Key("sw-row-" + id).Style(
			style.Width(style.Fill),
			style.Padding(7, 12),
			style.Align(style.Center),
			style.Gap(8),
			style.BorderColor(p.Divider.Alpha(0.55)),
			style.Cursor(style.CursorPointer),
			style.BorderWidth(0, 0, 1, 0),
			style.Background(func() style.Color {
				m.listRev.Track()
				if m.ws.SelectedID == id {
					return p.AccentSoft
				}
				if m.ws.CheckedIDs[id] {
					return p.CyanSoft.Alpha(0.65)
				}
				return p.Card
			}),
			style.Hover(style.Background(p.CardHover)),
		).Label(entry.DisplayName)

		row.Children(func() {
			cbOpacity := float32(1)
			cbCursor := style.CursorPointer
			if entry.IsProtected {
				cbOpacity = 0.45
				cbCursor = style.CursorDefault
			}
			cbBtn := ui.ButtonBase().Key("sw-chk-" + id).Style(
				uikit.SizeAttr(17, 17),
				style.Radius(4),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.NoShrink(true),
				style.BorderWidth(1),
				style.Background(func() style.Color {
					m.listRev.Track()
					if entry.IsProtected {
						return p.SurfaceSub
					}
					if m.ws.CheckedIDs[id] {
						return p.Accent
					}
					return p.Canvas
				}),
				style.BorderColor(func() style.Color {
					m.listRev.Track()
					if entry.IsProtected {
						return p.Divider
					}
					if m.ws.CheckedIDs[id] {
						return p.Accent
					}
					return p.BorderStrong
				}),
				style.Opacity(cbOpacity),
				style.Cursor(cbCursor),
			).Label(entry.DisplayName)
			cbBtn.Children(func() {
				ui.Show(func() bool {
					m.listRev.Track()
					return !entry.IsProtected && m.ws.CheckedIDs[id]
				}, func() {
					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), style.TextColor(p.AccentText))
				})
			})
			if !entry.IsProtected {
				cbBtn.OnClick(func() {
					m.toggleChecked(id)
				})
			}

			m.renderSoftwareIcon(p, entry, 26)

			// 名称、版本、来源/框架徽标与发布者
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Text(entry.DisplayName).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true), style.Shrink(1))
					if entry.Version != "" {
						ui.Text(entry.Version).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true)).Direction(ui.LeftToRight)
					}
					m.renderSourceBadge(p, entry)
					if entry.IsOrphaned {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_software_badge_orphan"))
					}
					if entry.IsProtected {
						uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_software_badge_protected"))
					}
					if entry.WingetID != "" {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "WinGet")
					}
				})

				subParts := make([]string, 0, 3)
				if entry.Publisher != "" {
					subParts = append(subParts, entry.Publisher)
				}
				if kLbl := installerKindLabel(entry.InstallerKind); kLbl != "" {
					subParts = append(subParts, kLbl)
				}
				if entry.InstallLocation != "" {
					subParts = append(subParts, uikit.TruncateText(entry.InstallLocation, 56))
				}
				ui.Text(strings.Join(subParts, " · ")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true))
			})

			dateStr := entry.InstallDate
			if dateStr == "" {
				dateStr = "-"
			}
			ui.Text(dateStr).Style(style.Width(82), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)

			sizeCol := p.TextSecondary
			if entry.SizeBytes >= 2<<30 {
				sizeCol = p.Danger
			} else if entry.SizeBytes >= 500<<20 {
				sizeCol = p.Warning
			}
			ui.Text(softwaremgr.FormatBytes(entry.SizeBytes)).Style(style.Width(76), style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(sizeCol), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)

			// 行操作按钮（均带清晰文字标签）
			ui.Row().Style(style.Width(134), style.NoShrink(true), style.Gap(5), style.Justify(style.End), style.Align(style.Center)).Children(func() {
				if entry.IsOrphaned {
					uikit.RenderDangerAction(p, "sw-rmo-"+id, uikit.IconTrash, i18n.T("t_software_btn_clean_short"), func() {
						m.RequestRemoveOrphanKey(entry)
					})
				} else if !entry.IsProtected {
					uikit.RenderDangerAction(p, "sw-un-"+id, uikit.IconTrash, i18n.T("t_software_btn_uninstall"), func() {
						m.OpenUninstallModal(entry, false)
					})
				}
				detBtn := ui.ButtonBase().Key("sw-det-" + id).Style(
					style.Height(26),
					style.Padding(0, 9),
					style.Radius(p.ControlRadius),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Cursor(style.CursorPointer),
					style.NoShrink(true),
					style.BorderWidth(1),
					style.Background(func() style.Color {
						m.listRev.Track()
						m.detailRev.Track()
						if m.ws.SelectedID == id && m.ws.DetailOpen {
							return p.AccentSoft
						}
						return p.Card
					}),
					style.BorderColor(func() style.Color {
						m.listRev.Track()
						m.detailRev.Track()
						if m.ws.SelectedID == id && m.ws.DetailOpen {
							return p.AccentBorder
						}
						return p.Border
					}),
					style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
				).Label(i18n.T("t_software_btn_detail"))
				detBtn.Children(func() {
					ui.Text(i18n.T("t_software_btn_detail")).Style(
						style.FontSize(p.FS(11.5)),
						style.FontWeight(style.Weight(p.FW(500))),
						style.TextColor(func() style.Color {
							m.listRev.Track()
							m.detailRev.Track()
							if m.ws.SelectedID == id && m.ws.DetailOpen {
								return p.Accent
							}
							return p.TextSecondary
						}),
						style.SingleLine(true),
					)
				})
				detBtn.OnClick(func() {
					if m.ws.SelectedID == id && m.ws.DetailOpen {
						m.ws.DetailOpen = false
						m.detailRev.Bump()
						m.listRev.Bump()
					} else {
						m.selectEntry(entry, true)
					}
				})
			})
		})

		m.attachSoftwareContextMenu(row, entry)
		row.OnClick(func() {
			m.selectEntry(entry, true)
		})
	}).Style(style.Grow(1), style.MinHeight(0))
}

func (m *Module) attachSoftwareContextMenu(row ui.Element, it softwaremgr.SoftwareEntry) {
	row.ContextMenu(func(menu *ui.Menu) {
		if !it.IsProtected {
			menu.Item(i18n.T("t_software_action_uninstall_std")).OnClick(uikit.Action(func() {
				m.OpenUninstallModal(it, false)
			}))
			if softwaremgr.SupportsQuietUninstall(it) {
				menu.Item(i18n.T("t_software_action_uninstall_quiet")).OnClick(uikit.Action(func() {
					m.OpenUninstallModal(it, true)
				}))
			}
			if it.IsOrphaned {
				menu.Item(i18n.T("t_software_action_scan_leftover")).OnClick(uikit.Action(func() {
					m.OpenLeftoverScanModal(it)
				}))
				menu.Item(i18n.T("t_software_btn_remove_orphan")).OnClick(uikit.Action(func() {
					m.RequestRemoveOrphanKey(it)
				}))
			}
			menu.Separator()
		}
		if it.InstallLocation != "" {
			menu.Item(i18n.T("t_software_btn_open_dir")).OnClick(uikit.Action(func() {
				m.OpenInstallDirAction(it)
			}))
			menu.Item(i18n.T("t_software_btn_analyze_disk")).OnClick(uikit.Action(func() {
				m.AnalyzeInDiskLens(it)
			}))
		}
		if it.HasWin32Registry() {
			menu.Item(i18n.T("t_software_btn_open_reg")).OnClick(uikit.Action(func() {
				m.OpenRegeditAction(it)
			}))
		}
		if cmd := firstNonEmptyStr(it.UninstallString, it.QuietUninstallString, it.PackageFullName); cmd != "" {
			menu.Item(i18n.T("t_software_btn_copy_cmd")).OnClick(uikit.Action(func() {
				m.copyText(i18n.T("t_software_field_uninstall_cmd"), cmd)
			}))
		}
		if it.WebsiteURL() != "" {
			menu.Item(i18n.T("t_software_btn_open_web")).OnClick(uikit.Action(func() {
				m.OpenWebsiteAction(it)
			}))
		}
	})
}

func (m *Module) renderSoftwareDetailPanel(p uikit.Palette) {
	detKey := func() swDetailKey {
		m.detailRev.Track()
		m.listRev.Track()
		return swDetailKey{
			rev:         m.detailRev.Peek(),
			dataRev:     m.ws.dataRev.Value(),
			selectedID:  m.ws.SelectedID,
			detailOpen:  m.ws.DetailOpen,
			measuringID: m.ws.MeasuringID,
			locale:      i18n.Active(),
		}
	}

	ui.Column().Style(style.Width(338), style.NoShrink(true), style.MinHeight(0), style.Radius(10), style.Overflow(style.Clip), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		// 详情顶栏
		ui.DynamicOn(detKey, func(_ swDetailKey) {
			it, ok := m.selectedEntry()
			if !ok {
				return
			}
			ui.Row().Style(style.Padding(10, 12), style.Gap(8), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				m.renderSoftwareIcon(p, it, 32)
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(it.DisplayName).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
					verPub := strings.TrimSpace(it.Version)
					if it.Publisher != "" {
						if verPub != "" {
							verPub += " · " + it.Publisher
						} else {
							verPub = it.Publisher
						}
					}
					ui.Text(firstNonEmptyStr(verPub, "-")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
				uikit.RenderIconButton(p, "sw-det-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
					m.ws.DetailOpen = false
					m.detailRev.Bump()
					m.listRev.Bump()
				})
			})
		})

		// ScrollView 永久挂载在 DynamicOn 外部，测算目录大小完成或列表勾选不重置滚动位置
		ui.ScrollView().Key("sw-detail-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Selectable().Style(style.Padding(11, 12), style.Gap(10)).Children(func() {
				ui.DynamicOn(detKey, func(_ swDetailKey) {
					it, ok := m.selectedEntry()
					if !ok {
						return
					}
					if it.IsProtected {
						ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(7), style.Radius(8), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.3)), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
							ui.Text(i18n.T("t_software_protected_notice")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger), style.Grow(1))
						})
					} else if it.IsOrphaned {
						ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(7), style.Radius(8), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.35)), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Warning), style.NoShrink(true))
							ui.Text(i18n.T("t_software_orphan_notice")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning), style.Grow(1))
						})
					}

					ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
						if !it.IsProtected {
							uikit.RenderDangerAction(p, "swd-unstd", uikit.IconTrash, i18n.T("t_software_action_uninstall_std"), func() {
								m.OpenUninstallModal(it, false)
							})
							if softwaremgr.SupportsQuietUninstall(it) {
								uikit.RenderPillButton(p, "swd-unquiet", uikit.IconBolt, i18n.T("t_software_action_uninstall_quiet"), false, func() {
									m.OpenUninstallModal(it, true)
								})
							}
							if it.IsOrphaned {
								uikit.RenderPillButton(p, "swd-leftover", uikit.IconSearch, i18n.T("t_software_action_scan_leftover"), false, func() {
									m.OpenLeftoverScanModal(it)
								})
							}
							if it.IsOrphaned && it.HasWin32Registry() {
								uikit.RenderDangerAction(p, "swd-rmorphan", uikit.IconTrash, i18n.T("t_software_btn_remove_orphan"), func() {
									m.RequestRemoveOrphanKey(it)
								})
							}
						}
					})

					ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
						if it.InstallLocation != "" {
							uikit.RenderPillButton(p, "swd-dir", uikit.IconFolder, i18n.T("t_software_btn_open_dir"), false, func() {
								m.OpenInstallDirAction(it)
							})
							uikit.RenderPillButton(p, "swd-disk", uikit.IconDisk, i18n.T("t_software_btn_analyze_disk"), false, func() {
								m.AnalyzeInDiskLens(it)
							})
						}
						if it.HasWin32Registry() {
							uikit.RenderPillButton(p, "swd-reg", uikit.IconKey, i18n.T("t_software_btn_open_reg"), false, func() {
								m.OpenRegeditAction(it)
							})
						}
						if cmd := firstNonEmptyStr(it.UninstallString, it.QuietUninstallString, it.PackageFullName); cmd != "" {
							uikit.RenderPillButton(p, "swd-copy", uikit.IconCopy, i18n.T("t_software_btn_copy_cmd"), false, func() {
								m.copyText(i18n.T("t_software_field_uninstall_cmd"), cmd)
							})
						}
						if it.WebsiteURL() != "" {
							uikit.RenderPillButton(p, "swd-web", uikit.IconExternalLink, i18n.T("t_software_btn_open_web"), false, func() {
								m.OpenWebsiteAction(it)
							})
						}
					})

					ui.Column().Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(6), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
						sizeText := softwaremgr.FormatBytes(it.SizeBytes)
						if m.ws.MeasuringID == it.ID {
							sizeText += " · " + i18n.T("t_software_measuring_size")
						}
						renderDetailKV(p, i18n.T("t_software_field_source"), sourceLabel(it.Source)+" · "+strings.ToUpper(firstNonEmptyStr(it.Arch, "-")))
						renderDetailKV(p, i18n.T("t_software_field_installer"), installerKindLabel(it.InstallerKind))
						renderDetailKV(p, i18n.T("t_software_field_scope"), scopeLabel(it.Scope))
						renderDetailKV(p, i18n.T("t_software_field_size"), sizeText)
						renderDetailKV(p, i18n.T("t_software_field_date"), firstNonEmptyStr(it.InstallDate, "-"))
						if it.WingetID != "" {
							wgVal := it.WingetID
							if it.WingetAvailable != "" {
								wgVal += " → " + it.WingetAvailable
							}
							renderDetailKV(p, "WinGet ID", wgVal)
						}
					})

					if it.InstallLocation != "" {
						renderMonoDetailBlock(p, i18n.T("t_software_field_install_dir"), it.InstallLocation, func() {
							m.copyText(i18n.T("t_software_field_install_dir"), it.InstallLocation)
						}, "swd-cp-dir")
					}
					if it.HasWin32Registry() {
						renderMonoDetailBlock(p, i18n.T("t_software_field_reg_path"), it.FullRegistryPath(), func() {
							m.copyText(i18n.T("t_software_field_reg_path"), it.FullRegistryPath())
						}, "swd-cp-reg")
					}
					if it.PackageFullName != "" {
						renderMonoDetailBlock(p, i18n.T("t_software_field_pkg_name"), it.PackageFullName, func() {
							m.copyText(i18n.T("t_software_field_pkg_name"), it.PackageFullName)
						}, "swd-cp-pkg")
					}
					if it.UninstallString != "" {
						renderMonoDetailBlock(p, i18n.T("t_software_field_uninstall_cmd"), it.UninstallString, func() {
							m.copyText(i18n.T("t_software_field_uninstall_cmd"), it.UninstallString)
						}, "swd-cp-un")
					}
					if plan := softwaremgr.BuildUninstallPlan(it, softwaremgr.UninstallQuiet); plan.Supported {
						renderMonoDetailBlock(p, i18n.T("t_software_field_quiet_cmd"), plan.DisplayCommand, func() {
							m.copyText(i18n.T("t_software_field_quiet_cmd"), plan.DisplayCommand)
						}, "swd-cp-qu")
					}
				})
			})
		})
	})
}

func (m *Module) renderBatchSelectionBar(p uikit.Palette, checked []softwaremgr.SoftwareEntry, totalBytes int64) {

	ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(8), style.Radius(10), style.Align(style.Center), style.Wrap(true), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.NoShrink(true)).Children(func() {

		ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))

		ui.Text(i18n.Tf("t_software_batch_bar_summary", i18n.Args{
			"count": len(checked),
			"size":  softwaremgr.FormatBytes(totalBytes),
		})).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.Grow(1))
		uikit.RenderDangerAction(p, "swb-quiet", uikit.IconBolt, i18n.T("t_software_btn_batch_quiet"), func() {
			m.OpenBatchModal(true)
		})

		uikit.RenderPillButton(p, "swb-std", uikit.IconTrash, i18n.T("t_software_btn_batch_std"), false, func() {
			m.OpenBatchModal(false)
		})

		uikit.RenderPillButton(p, "swb-clear", uikit.IconClose, i18n.T("t_software_btn_clear_sel"), false, func() {
			m.clearSelection()
		})

	})
}

func (m *Module) renderSoftwareIcon(p uikit.Palette, it softwaremgr.SoftwareEntry, boxSize float32) {
	resolveImg := func() ui.ImageSource {
		if spec := it.IconSpec(); spec != "" {
			return m.lookupOrScheduleAppIcon(spec)
		}
		if it.Source == softwaremgr.SourceAppX && it.AppXLogoRel != "" {
			return m.lookupOrScheduleAppXLogo(it)
		}
		return nil
	}
	// 图标就绪时直出，未就绪时仅订阅 iconRev 局部就地替换，绝不触发列表重排或滚动重置
	if img := resolveImg(); img != nil {
		r := max(float32(5), boxSize*0.22)
		ui.Box().Style(uikit.SizeAttr(boxSize, boxSize), style.Radius(r), style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
			uikit.Image(img).Style(uikit.SizeAttr(boxSize-2, boxSize-2))
		})
		return
	}
	if (it.IconSpec() != "" || (it.Source == softwaremgr.SourceAppX && it.AppXLogoRel != "")) && !m.isDemo() && !m.disableDesktop() && m.ws.iconCache != nil {
		ui.DynamicOn(func() bool {
			_ = m.iconRev.Get()
			return resolveImg() != nil
		}, func(ready bool) {
			if ready {
				if img := resolveImg(); img != nil {
					r := max(float32(5), boxSize*0.22)
					ui.Box().Style(uikit.SizeAttr(boxSize, boxSize), style.Radius(r), style.Align(style.Center), style.Justify(style.Center), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
						uikit.Image(img).Style(uikit.SizeAttr(boxSize-2, boxSize-2))
					})
					return
				}
			}
			svg, bg, fg := resolveSoftwareFallbackIcon(p, it)
			r := max(float32(5), boxSize*0.24)
			ui.Box().Style(uikit.SizeAttr(boxSize, boxSize), style.Radius(r), style.Background(bg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
				ui.Icon(svg).Style(uikit.SizeAttr(boxSize*0.60, boxSize*0.60), style.TextColor(fg))
			})
		})
		return
	}
	svg, bg, fg := resolveSoftwareFallbackIcon(p, it)
	r := max(float32(5), boxSize*0.24)
	ui.Box().Style(uikit.SizeAttr(boxSize, boxSize), style.Radius(r), style.Background(bg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
		ui.Icon(svg).Style(uikit.SizeAttr(boxSize*0.60, boxSize*0.60), style.TextColor(fg))
	})
}

func resolveSoftwareFallbackIcon(p uikit.Palette, it softwaremgr.SoftwareEntry) (*ui.SVG, style.Color, style.Color) {
	if it.IsOrphaned {
		return uikit.IconAlert, p.WarningSoft, p.Warning
	}
	if it.IsProtected {
		return uikit.IconShield, p.DangerSoft, p.Danger
	}
	low := strings.ToLower(it.DisplayName + " " + it.Publisher)
	switch {
	case strings.Contains(low, "docker"):
		return uikit.DiskSVGDocker, p.CyanSoft, p.Cyan
	case strings.Contains(low, "chrome") || strings.Contains(low, "edge") || strings.Contains(low, "firefox") || strings.Contains(low, "brave"):
		return uikit.DiskSVGChrome, p.CyanSoft, p.Cyan
	case strings.Contains(low, "visual studio") || strings.Contains(low, "jetbrains") || strings.Contains(low, "cursor") || strings.Contains(low, "code"):
		return uikit.DiskSVGCodeApp, p.AccentSoft, p.Accent
	case strings.Contains(low, "git"):
		return uikit.DiskSVGGit, p.WarningSoft, p.Warning
	case strings.Contains(low, "discord") || strings.Contains(low, "wechat") || strings.Contains(low, "whatsapp") || strings.Contains(low, "telegram") || strings.Contains(low, "slack"):
		return uikit.DiskSVGWeChat, p.SuccessSoft, p.Success
	case strings.Contains(low, "steam"):
		return uikit.DiskSVGSteam, p.AccentSoft, p.Accent
	case strings.Contains(low, "nvidia") || strings.Contains(low, "geforce") || strings.Contains(low, "radeon"):
		return uikit.DiskSVGGPU, p.SuccessSoft, p.Success
	case it.Source == softwaremgr.SourceAppX:
		return uikit.DiskSVGWindows, p.CyanSoft, p.Cyan
	default:
		return uikit.IconPackage, p.SurfaceSub, p.TextSecondary
	}
}

func (m *Module) renderSourceBadge(p uikit.Palette, it softwaremgr.SoftwareEntry) {
	switch it.Source {
	case softwaremgr.SourceAppX:
		uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_software_source_appx"))
	case softwaremgr.SourceWin32User:
		uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_software_source_user"))
	case softwaremgr.SourceWin32X86:
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, "Win32 x86")
	default:
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, "Win32 x64")
	}
}

func renderSoftCheckbox(p uikit.Palette, key string, checked, disabled bool, label string, onClick func()) {
	attrs := []style.Attr{
		uikit.SizeAttr(17, 17),
		style.Radius(4),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.NoShrink(true),
		style.BorderWidth(1),
	}
	if disabled {
		attrs = append(attrs, style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.Opacity(0.45))
	} else if checked {
		attrs = append(attrs, style.Background(p.Accent), style.BorderColor(p.Accent), style.Cursor(style.CursorPointer))
	} else {
		attrs = append(attrs, style.Background(p.Canvas), style.BorderColor(p.BorderStrong), style.Cursor(style.CursorPointer))
	}
	btn := ui.ButtonBase().Key(key).Style(attrs...).Label(label)
	btn.Children(func() {
		if checked && !disabled {

			ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), style.TextColor(p.AccentText))
		}
	})
	if !disabled && onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}

func renderDetailKV(p uikit.Palette, label, value string) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {

		ui.Text(label).Style(style.Width(78), style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))

		ui.Text(firstNonEmptyStr(value, "-")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
	})
}

func renderMonoDetailBlock(p uikit.Palette, label, value string, onCopy func(), key string) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {

			ui.Text(label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))
			uikit.RenderPillButton(p, key, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
				if onCopy != nil {
					onCopy()
				}
			})

		})

		ui.Box().Style(style.Width(style.Fill), style.Padding(6, 8), style.Radius(7), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

			ui.Text(value).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
		})
	})
}

func sourceLabel(s softwaremgr.SoftwareSource) string {
	switch s {
	case softwaremgr.SourceAppX:
		return i18n.T("t_software_source_appx")
	case softwaremgr.SourceWin32User:
		return i18n.T("t_software_source_user")
	case softwaremgr.SourceWin32X86:
		return "Win32 (x86)"
	default:
		return "Win32 (x64)"
	}
}

func scopeLabel(scope string) string {
	if scope == "user" {
		return i18n.T("t_software_scope_user")
	}
	return i18n.T("t_software_scope_machine")
}

func installerKindLabel(k softwaremgr.InstallerKind) string {
	switch k {
	case softwaremgr.InstallerMSI:
		return "MSI"
	case softwaremgr.InstallerInno:
		return "Inno Setup"
	case softwaremgr.InstallerNSIS:
		return "NSIS"
	case softwaremgr.InstallerWiXBurn:
		return "WiX Burn"
	case softwaremgr.InstallerSquirrel:
		return "Squirrel"
	case softwaremgr.InstallerInstallShield:
		return "InstallShield"
	case softwaremgr.InstallerAppX:
		return "MSIX / AppX"
	case softwaremgr.InstallerEXE:
		return "EXE"
	default:
		return i18n.T("t_software_installer_unknown")
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
