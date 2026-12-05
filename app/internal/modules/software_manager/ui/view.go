package ui

import (
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderSoftwareModule(c *ui.Context, p uikit.Palette) {
	m.ensureScanned()
	rep := m.ws.Report
	sum := rep.Summary
	items := m.filteredEntries()
	selEntry, hasSel := m.selectedEntry()
	checkedList, checkedBytes := m.checkedEntries()

	ui.Column(c).Grow(1).MinHeight(0).Padding(10, 14).Gap(8).Children(func() {
		// 1. 顶部态势横幅与核心动作条
		ui.Row(c).Selectable().FillWidth().Padding(8, 12).Gap(10).Radius(11).AlignItems(ui.Center).Wrap().
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Shrink(0).Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(3).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
					ui.Icon(c, uikit.IconPackage).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_software_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					if m.ws.ScanningFast {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_software_badge_scanning"))
					} else if m.ws.Loaded {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_software_badge_scanned_ms", i18n.Args{"ms": rep.ElapsedMs}))
					}
					if m.ws.ScanningAppX {
						uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.T("t_software_badge_loading_appx"))
					}
					if rep.WinGetLoaded {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_software_badge_winget_linked", i18n.Args{"count": sum.WinGetCount}))
					}
					if rep.IsAdmin {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_wintweak_ui_admin_ready"))
					}
				})
				ui.Text(c, i18n.T("t_software_subtitle")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).SingleLine()
			})

			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
				rescanLbl := i18n.T("t_software_btn_refresh")
				if m.ws.ScanningFast {
					rescanLbl = i18n.T("t_software_badge_scanning")
				}
				if uikit.RenderPillButton(c, p, "sw-refresh", uikit.IconRefresh, rescanLbl, m.ws.ScanningFast) {
					m.ScanAllAsync(true)
				}
				wgLbl := i18n.T("t_software_btn_sync_winget")
				if m.ws.SyncingWinGet {
					wgLbl = i18n.T("t_software_badge_syncing_winget")
				}
				if uikit.RenderPillButton(c, p, "sw-winget", uikit.IconLink, wgLbl, m.ws.SyncingWinGet) {
					m.SyncWinGetAsync()
				}
				if uikit.RenderPillButton(c, p, "sw-export", uikit.IconDownload, i18n.T("t_software_btn_export"), false) {
					m.OpenExportModal()
				}
				if len(checkedList) > 0 {
					if uikit.RenderDangerAction(c, p, "sw-batch-open", uikit.IconTrash, i18n.Tf("t_software_btn_batch_uninstall", i18n.Args{"count": len(checkedList)})) {
						m.OpenBatchModal(true)
					}
				}
			})
		})

		// 1.5 动态 Loading 状态提示卡
		if m.ws.ScanningFast || m.ws.SyncingWinGet {
			title := i18n.T("t_software_loading_scan_title")
			desc := i18n.T("t_software_loading_scan_desc")
			if m.ws.SyncingWinGet && !m.ws.ScanningFast {
				title = i18n.T("t_software_loading_winget_title")
				desc = i18n.T("t_software_loading_winget_desc")
			}
			uikit.RenderBusyLoadingCard(c, p, "sw-busy", title, desc, "", "", false, 0, "", nil)
		} else if m.ws.ScanErr != "" {
			ui.Row(c).Selectable().FillWidth().Padding(7, 11).Gap(8).Radius(9).AlignItems(ui.Center).
				Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
				ui.Text(c, m.ws.ScanErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
				if uikit.RenderPillButton(c, p, "sw-err-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
					m.ws.ScanErr = ""
				}
			})
		} else if rep.AppXWarning != "" {
			ui.Row(c).Selectable().FillWidth().Padding(7, 11).Gap(8).Radius(9).AlignItems(ui.Center).
				Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
				ui.Text(c, i18n.Tf("t_software_appx_warning_banner", i18n.Args{"err": rep.AppXWarning})).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
				if uikit.RenderPillButton(c, p, "sw-appx-warn-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
					m.ws.Report.AppXWarning = ""
				}
			})
		}

		// 2. 紧凑内联 KPI 与多维筛选/排序条
		ui.Column(c).FillWidth().Padding(8, 12).Gap(7).Radius(10).Shrink(0).
			Background(p.Card).Border(1, p.Border).Children(func() {
			// 来源筛选芯片 + 系统组件开关（计数严格与当前系统组件显隐状态保持所见即所得一致）
			counts := m.sourceCounts()
			allCnt, win32Cnt, appxCnt, wingetCnt, orphanCnt := counts[0], counts[1], counts[2], counts[3], counts[4]
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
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
					if uikit.RenderToggleChip(c, p, "sw-sf-"+sf.id, sf.label, m.ws.SourceFilter == sf.id) {
						m.ws.SourceFilter = sf.id
						m.ws.rev.Bump()
					}
				}
				ui.Spacer(c)
				if uikit.RenderToggleChip(c, p, "sw-show-sys", i18n.Tf("t_software_toggle_system", i18n.Args{"count": sum.SystemCount}), m.ws.ShowSystem) {
					m.ws.ShowSystem = !m.ws.ShowSystem
					m.ws.rev.Bump()
				}
			})

			// 排序芯片 + 当前显示统计与估算总体积
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_software_sort_label")).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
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
					active := m.ws.SortBy == s.field
					lbl := s.label
					if active {
						if m.ws.SortAsc {
							lbl += " ↑"
						} else {
							lbl += " ↓"
						}
					}
					if uikit.RenderToggleChip(c, p, "sw-sort-"+string(s.field), lbl, active) {
						m.setSort(s.field)
					}
				}
				ui.Spacer(c)
				ui.Text(c, i18n.Tf("t_software_summary_strip", i18n.Args{
					"shown": len(items),
					"total": sum.TotalCount,
					"size":  softwaremgr.FormatBytes(sum.VisibleSizeBytes),
				})).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine()
			})
		})

		// 3. 主体双栏区（左：高密度虚拟滚动软件列表；右：按需展开详情与快捷运维面板）
		ui.Row(c).Grow(1).MinHeight(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
			// 左侧软件列表面板
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Radius(10).Clip().
				Background(p.Card).Border(1, p.Border).Children(func() {
				m.renderSoftwareTableHeader(c, p, items)
				if len(items) == 0 {
					m.renderSoftwareEmptyState(c, p)
				} else {
					m.renderSoftwareList(c, p, items)
				}
			})

			// 右侧软件详情与操作面板
			if m.ws.DetailOpen && hasSel {
				m.renderSoftwareDetailPanel(c, p, selEntry)
			}
		})

		// 4. 底部多选批量操作 bar
		if len(checkedList) > 0 {
			m.renderBatchSelectionBar(c, p, checkedList, checkedBytes)
		}
	})
}

func (m *Module) renderSoftwareTableHeader(c *ui.Context, p uikit.Palette, items []softwaremgr.SoftwareEntry) {
	allChecked := m.allVisibleChecked()

	ui.Row(c).FillWidth().Height(30).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.Rail).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		if renderSoftCheckbox(c, p, "sw-chk-all", allChecked, false, i18n.T("t_software_action_select_all")) {
			m.selectAllVisible()
		}
		ui.Text(c, i18n.T("t_software_col_name")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Grow(1).SingleLine()
		ui.Text(c, i18n.T("t_software_col_date")).Width(82).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		ui.Text(c, i18n.T("t_software_col_size")).Width(76).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		ui.Text(c, i18n.T("t_software_col_actions")).Width(134).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
	})
}

func (m *Module) renderSoftwareEmptyState(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Grow(1).Center().Gap(8).Padding(28).Children(func() {
		ui.Icon(c, uikit.IconPackage).Size(30, 30).TextColor(p.TextMuted)
		ui.Text(c, i18n.T("t_software_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
		ui.Text(c, i18n.T("t_software_empty_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
		if m.ws.SourceFilter != "all" || m.activeQuery() != "" || !m.ws.ShowSystem {
			if uikit.RenderPillButton(c, p, "sw-empty-reset", uikit.IconRefresh, i18n.T("t_software_btn_reset_filter"), false) {
				m.ws.SourceFilter = "all"
				if m.host != nil {
					m.host.SetQuery("")
				}
				m.ws.rev.Bump()
			}
		}
	})
}

func (m *Module) renderSoftwareList(c *ui.Context, p uikit.Palette, items []softwaremgr.SoftwareEntry) {
	m.ws.ListState.Key = func(i int) any { return items[i].ID }
	ui.List(c, &m.ws.ListState, len(items), func(i int) {
		it := items[i]
		selected := m.ws.SelectedID == it.ID
		checked := m.ws.CheckedIDs[it.ID]
		childClicked := false

		row := ui.ButtonBase(c.Key("sw-row-"+it.ID)).FillWidth().Padding(7, 12).
			AlignItems(ui.Center).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.55)).
			Cursor(ui.CursorPointer).Label(it.DisplayName)
		if selected {
			row.Background(p.AccentSoft)
		} else if checked {
			row.Background(p.CyanSoft.Alpha(0.65))
		} else if row.Hovered() {
			row.Background(p.CardHover)
		}

		row.Children(func() {
			if renderSoftCheckbox(c, p, "sw-chk-"+it.ID, checked, it.IsProtected, it.DisplayName) {
				childClicked = true
				if !it.IsProtected {
					m.toggleChecked(it.ID)
				}
			}

			m.renderSoftwareIcon(c, p, it, 26)

			// 名称、版本、来源/框架徽标与发布者
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, it.DisplayName).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine().Shrink(1)
					if it.Version != "" {
						ui.Text(c, it.Version).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine().Shrink(0)
					}
					m.renderSourceBadge(c, p, it)
					if it.IsOrphaned {
						uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_software_badge_orphan"))
					}
					if it.IsProtected {
						uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_software_badge_protected"))
					}
					if it.WingetID != "" {
						uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, "WinGet")
					}
				})

				subParts := make([]string, 0, 3)
				if it.Publisher != "" {
					subParts = append(subParts, it.Publisher)
				}
				if kLbl := installerKindLabel(it.InstallerKind); kLbl != "" {
					subParts = append(subParts, kLbl)
				}
				if it.InstallLocation != "" {
					subParts = append(subParts, uikit.TruncateText(it.InstallLocation, 56))
				}
				ui.Text(c, strings.Join(subParts, " · ")).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			})

			// 安装日期
			dateStr := it.InstallDate
			if dateStr == "" {
				dateStr = "-"
			}
			ui.Text(c, dateStr).Width(82).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).Shrink(0).SingleLine()

			// 体积（大体积柔和色阶高亮）
			sizeCol := p.TextSecondary
			if it.SizeBytes >= 2<<30 {
				sizeCol = p.Danger
			} else if it.SizeBytes >= 500<<20 {
				sizeCol = p.Warning
			}
			ui.Text(c, softwaremgr.FormatBytes(it.SizeBytes)).Width(76).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(sizeCol).Direction(ui.LeftToRight).Shrink(0).SingleLine()

			// 行操作按钮（均带清晰文字标签）
			ui.Row(c).Width(134).Shrink(0).Gap(5).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if it.IsOrphaned {
					if uikit.RenderDangerAction(c, p, "sw-rmo-"+it.ID, uikit.IconTrash, i18n.T("t_software_btn_clean_short")) {
						childClicked = true
						m.RequestRemoveOrphanKey(it)
					}
				} else if !it.IsProtected {
					if uikit.RenderDangerAction(c, p, "sw-un-"+it.ID, uikit.IconTrash, i18n.T("t_software_btn_uninstall")) {
						childClicked = true
						m.OpenUninstallModal(it, false)
					}
				}
				if uikit.RenderPillButton(c, p, "sw-det-"+it.ID, nil, i18n.T("t_software_btn_detail"), selected && m.ws.DetailOpen) {
					childClicked = true
					if selected && m.ws.DetailOpen {
						m.ws.DetailOpen = false
					} else {
						m.selectEntry(it, true)
					}
				}
			})
		})

		m.attachSoftwareContextMenu(row, it)
		if !childClicked && row.Clicked() {
			m.selectEntry(it, true)
		}
	}).Grow(1).MinHeight(0)
}

func (m *Module) attachSoftwareContextMenu(row ui.Element, it softwaremgr.SoftwareEntry) {
	row.ContextMenu(func(menu *ui.Menu) {
		if !it.IsProtected {
			if menu.Item(i18n.T("t_software_action_uninstall_std")).Chosen() {
				m.OpenUninstallModal(it, false)
			}
			if softwaremgr.SupportsQuietUninstall(it) {
				if menu.Item(i18n.T("t_software_action_uninstall_quiet")).Chosen() {
					m.OpenUninstallModal(it, true)
				}
			}
			if it.IsOrphaned {
				if menu.Item(i18n.T("t_software_action_scan_leftover")).Chosen() {
					m.OpenLeftoverScanModal(it)
				}
				if menu.Item(i18n.T("t_software_btn_remove_orphan")).Chosen() {
					m.RequestRemoveOrphanKey(it)
				}
			}
			menu.Separator()
		}
		if it.InstallLocation != "" {
			if menu.Item(i18n.T("t_software_btn_open_dir")).Chosen() {
				m.OpenInstallDirAction(it)
			}
			if menu.Item(i18n.T("t_software_btn_analyze_disk")).Chosen() {
				m.AnalyzeInDiskLens(it)
			}
		}
		if it.HasWin32Registry() {
			if menu.Item(i18n.T("t_software_btn_open_reg")).Chosen() {
				m.OpenRegeditAction(it)
			}
		}
		if cmd := firstNonEmptyStr(it.UninstallString, it.QuietUninstallString, it.PackageFullName); cmd != "" {
			if menu.Item(i18n.T("t_software_btn_copy_cmd")).Chosen() {
				m.copyText(i18n.T("t_software_field_uninstall_cmd"), cmd)
			}
		}
		if it.WebsiteURL() != "" {
			if menu.Item(i18n.T("t_software_btn_open_web")).Chosen() {
				m.OpenWebsiteAction(it)
			}
		}
	})
}

func (m *Module) renderSoftwareDetailPanel(c *ui.Context, p uikit.Palette, it softwaremgr.SoftwareEntry) {
	ui.Column(c).Width(338).Shrink(0).MinHeight(0).Radius(10).Clip().
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		// 详情顶栏
		ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).Background(p.SurfaceSub).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			m.renderSoftwareIcon(c, p, it, 32)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, it.DisplayName).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
				verPub := strings.TrimSpace(it.Version)
				if it.Publisher != "" {
					if verPub != "" {
						verPub += " · " + it.Publisher
					} else {
						verPub = it.Publisher
					}
				}
				ui.Text(c, firstNonEmptyStr(verPub, "-")).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			})
			if uikit.RenderIconButton(c, p, "sw-det-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
				m.ws.DetailOpen = false
			}
		})

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Selectable().Padding(11, 12).Gap(10).Children(func() {
				// 保护或孤儿状态提示
				if it.IsProtected {
					ui.Row(c).FillWidth().Padding(8, 10).Gap(7).Radius(8).
						Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.3)).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(14, 14).TextColor(p.Danger).Shrink(0)
						ui.Text(c, i18n.T("t_software_protected_notice")).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
					})
				} else if it.IsOrphaned {
					ui.Row(c).FillWidth().Padding(8, 10).Gap(7).Radius(8).
						Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
						ui.Text(c, i18n.T("t_software_orphan_notice")).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
					})
				}

				// 主操作按钮组（清晰带文字标签）
				ui.Row(c).Gap(6).Wrap().Children(func() {
					if !it.IsProtected {
						if uikit.RenderDangerAction(c, p, "swd-unstd", uikit.IconTrash, i18n.T("t_software_action_uninstall_std")) {
							m.OpenUninstallModal(it, false)
						}
						if softwaremgr.SupportsQuietUninstall(it) {
							if uikit.RenderPillButton(c, p, "swd-unquiet", uikit.IconBolt, i18n.T("t_software_action_uninstall_quiet"), false) {
								m.OpenUninstallModal(it, true)
							}
						}
						if it.IsOrphaned {
							if uikit.RenderPillButton(c, p, "swd-leftover", uikit.IconSearch, i18n.T("t_software_action_scan_leftover"), false) {
								m.OpenLeftoverScanModal(it)
							}
						}
						if it.IsOrphaned && it.HasWin32Registry() {
							if uikit.RenderDangerAction(c, p, "swd-rmorphan", uikit.IconTrash, i18n.T("t_software_btn_remove_orphan")) {
								m.RequestRemoveOrphanKey(it)
							}
						}
					}
				})

				// 辅助快捷入口
				ui.Row(c).Gap(6).Wrap().Children(func() {
					if it.InstallLocation != "" {
						if uikit.RenderPillButton(c, p, "swd-dir", uikit.IconFolder, i18n.T("t_software_btn_open_dir"), false) {
							m.OpenInstallDirAction(it)
						}
						if uikit.RenderPillButton(c, p, "swd-disk", uikit.IconDisk, i18n.T("t_software_btn_analyze_disk"), false) {
							m.AnalyzeInDiskLens(it)
						}
					}
					if it.HasWin32Registry() {
						if uikit.RenderPillButton(c, p, "swd-reg", uikit.IconKey, i18n.T("t_software_btn_open_reg"), false) {
							m.OpenRegeditAction(it)
						}
					}
					if cmd := firstNonEmptyStr(it.UninstallString, it.QuietUninstallString, it.PackageFullName); cmd != "" {
						if uikit.RenderPillButton(c, p, "swd-copy", uikit.IconCopy, i18n.T("t_software_btn_copy_cmd"), false) {
							m.copyText(i18n.T("t_software_field_uninstall_cmd"), cmd)
						}
					}
					if it.WebsiteURL() != "" {
						if uikit.RenderPillButton(c, p, "swd-web", uikit.IconExternalLink, i18n.T("t_software_btn_open_web"), false) {
							m.OpenWebsiteAction(it)
						}
					}
				})

				// 元数据卡片
				ui.Column(c).FillWidth().Padding(9, 10).Gap(6).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
					sizeText := softwaremgr.FormatBytes(it.SizeBytes)
					if m.ws.MeasuringID == it.ID {
						sizeText += " · " + i18n.T("t_software_measuring_size")
					}
					renderDetailKV(c, p, i18n.T("t_software_field_source"), sourceLabel(it.Source)+" · "+strings.ToUpper(firstNonEmptyStr(it.Arch, "-")))
					renderDetailKV(c, p, i18n.T("t_software_field_installer"), installerKindLabel(it.InstallerKind))
					renderDetailKV(c, p, i18n.T("t_software_field_scope"), scopeLabel(it.Scope))
					renderDetailKV(c, p, i18n.T("t_software_field_size"), sizeText)
					renderDetailKV(c, p, i18n.T("t_software_field_date"), firstNonEmptyStr(it.InstallDate, "-"))
					if it.WingetID != "" {
						wgVal := it.WingetID
						if it.WingetAvailable != "" {
							wgVal += " → " + it.WingetAvailable
						}
						renderDetailKV(c, p, "WinGet ID", wgVal)
					}
				})

				// 路径与命令明细（显式 LTR 锁定）
				if it.InstallLocation != "" {
					renderMonoDetailBlock(c, p, i18n.T("t_software_field_install_dir"), it.InstallLocation, func() {
						m.copyText(i18n.T("t_software_field_install_dir"), it.InstallLocation)
					}, "swd-cp-dir")
				}
				if it.HasWin32Registry() {
					renderMonoDetailBlock(c, p, i18n.T("t_software_field_reg_path"), it.FullRegistryPath(), func() {
						m.copyText(i18n.T("t_software_field_reg_path"), it.FullRegistryPath())
					}, "swd-cp-reg")
				}
				if it.PackageFullName != "" {
					renderMonoDetailBlock(c, p, i18n.T("t_software_field_pkg_name"), it.PackageFullName, func() {
						m.copyText(i18n.T("t_software_field_pkg_name"), it.PackageFullName)
					}, "swd-cp-pkg")
				}
				if it.UninstallString != "" {
					renderMonoDetailBlock(c, p, i18n.T("t_software_field_uninstall_cmd"), it.UninstallString, func() {
						m.copyText(i18n.T("t_software_field_uninstall_cmd"), it.UninstallString)
					}, "swd-cp-un")
				}
				if plan := softwaremgr.BuildUninstallPlan(it, softwaremgr.UninstallQuiet); plan.Supported {
					renderMonoDetailBlock(c, p, i18n.T("t_software_field_quiet_cmd"), plan.DisplayCommand, func() {
						m.copyText(i18n.T("t_software_field_quiet_cmd"), plan.DisplayCommand)
					}, "swd-cp-qu")
				}
			})
		})
	})
}

func (m *Module) renderBatchSelectionBar(c *ui.Context, p uikit.Palette, checked []softwaremgr.SoftwareEntry, totalBytes int64) {
	ui.Row(c).Selectable().FillWidth().Padding(8, 12).Gap(8).Radius(10).AlignItems(ui.Center).Wrap().
		Background(p.AccentSoft).Border(1, p.AccentBorder).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconLayers).Size(14, 14).TextColor(p.Accent).Shrink(0)
		ui.Text(c, i18n.Tf("t_software_batch_bar_summary", i18n.Args{
			"count": len(checked),
			"size":  softwaremgr.FormatBytes(totalBytes),
		})).FontSize(p.FS(12)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Text).Grow(1)
		if uikit.RenderDangerAction(c, p, "swb-quiet", uikit.IconBolt, i18n.T("t_software_btn_batch_quiet")) {
			m.OpenBatchModal(true)
		}
		if uikit.RenderPillButton(c, p, "swb-std", uikit.IconTrash, i18n.T("t_software_btn_batch_std"), false) {
			m.OpenBatchModal(false)
		}
		if uikit.RenderPillButton(c, p, "swb-clear", uikit.IconClose, i18n.T("t_software_btn_clear_sel"), false) {
			m.clearSelection()
		}
	})
}

func (m *Module) renderSoftwareIcon(c *ui.Context, p uikit.Palette, it softwaremgr.SoftwareEntry, boxSize float32) {
	// 1. 优先提取真实软件 .exe/.ico/AppX Logo .png
	if spec := it.IconSpec(); spec != "" {
		if img := m.lookupOrScheduleAppIcon(spec); img != nil {
			r := max(float32(5), boxSize*0.22)
			ui.Box(c).Size(boxSize, boxSize).Radius(r).Center().Clip().Shrink(0).Children(func() {
				ui.Image(c, img).Size(boxSize-2, boxSize-2)
			})
			return
		}
	}
	// 2. 语义/品牌矢量回退
	svg, bg, fg := resolveSoftwareFallbackIcon(p, it)
	r := max(float32(5), boxSize*0.24)
	ui.Box(c).Size(boxSize, boxSize).Radius(r).Background(bg).Center().Shrink(0).Children(func() {
		ui.Icon(c, svg).Size(boxSize*0.60, boxSize*0.60).TextColor(fg)
	})
}

func resolveSoftwareFallbackIcon(p uikit.Palette, it softwaremgr.SoftwareEntry) (*ui.SVG, ui.Color, ui.Color) {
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

func (m *Module) renderSourceBadge(c *ui.Context, p uikit.Palette, it softwaremgr.SoftwareEntry) {
	switch it.Source {
	case softwaremgr.SourceAppX:
		uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_software_source_appx"))
	case softwaremgr.SourceWin32User:
		uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_software_source_user"))
	case softwaremgr.SourceWin32X86:
		uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, "Win32 x86")
	default:
		uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, "Win32 x64")
	}
}

func renderSoftCheckbox(c *ui.Context, p uikit.Palette, key string, checked, disabled bool, label string) bool {
	btn := ui.ButtonBase(c.Key(key)).Size(17, 17).Radius(4).Center().Shrink(0).Label(label)
	if disabled {
		btn.Background(p.SurfaceSub).Border(1, p.Divider).Opacity(0.45)
	} else if checked {
		btn.Background(p.Accent).Border(1, p.Accent).Cursor(ui.CursorPointer)
	} else {
		btn.Background(p.Canvas).Border(1, p.BorderStrong).Cursor(ui.CursorPointer)
	}
	btn.Children(func() {
		if checked && !disabled {
			ui.Icon(c, uikit.IconCheck).Size(11, 11).TextColor(p.AccentText)
		}
	})
	return !disabled && btn.Clicked()
}

func renderDetailKV(c *ui.Context, p uikit.Palette, label, value string) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(78).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		ui.Text(c, firstNonEmptyStr(value, "-")).FontSize(p.FS(11.5)).FontWeight(p.FW(500)).TextColor(p.Text).Grow(1).SingleLine()
	})
}

func renderMonoDetailBlock(c *ui.Context, p uikit.Palette, label, value string, onCopy func(), key string) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1).SingleLine()
			if uikit.RenderPillButton(c, p, key, uikit.IconCopy, i18n.T("t_common_copy"), false) && onCopy != nil {
				onCopy()
			}
		})
		ui.Box(c).FillWidth().Padding(6, 8).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
			ui.Text(c, value).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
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
