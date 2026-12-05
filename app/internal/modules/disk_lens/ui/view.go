package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderDiskModule(c *ui.Context, p uikit.Palette) {
	m.ensureDiskTargetsLoaded()
	selTarget, hasTarget := m.selectedDiskTarget()
	var cachedTree *disklens.ScanTree
	if hasTarget {
		cachedTree = m.diskWS.AnalyzedTrees[selTarget.ID]
	}
	tree := m.diskWS.ActiveTree
	rulesStatus := m.diskWS.RuleMgr.Status(m.config().DiskLens.RulesFeedURL)
	inBrowse := m.diskWS.BrowseMode || tree == nil
	hasCachedTree := cachedTree != nil

	m.handleDiskShortcuts(c, tree, inBrowse)

	ui.Row(c).Grow(1).FillWidth().FillHeight().MinHeight(0).AlignItems(ui.Stretch).Padding(8, 12).Gap(10).Children(func() {
		// 1. 左侧固定宽垂直盘符与 WSL 菜单栏
		m.renderDiskSidebar(c, p)

		// 侧栏点击可能在同一帧切换目标或 ActiveTree，立即重新采样避免旧树/新行索引错位越界
		selTarget, hasTarget = m.selectedDiskTarget()
		cachedTree = nil
		if hasTarget {
			cachedTree = m.diskWS.AnalyzedTrees[selTarget.ID]
		}
		tree = m.diskWS.ActiveTree
		inBrowse = m.diskWS.BrowseMode || tree == nil
		hasCachedTree = cachedTree != nil

		// 2. 右侧主工作区
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Gap(6).Children(func() {
			ui.Row(c).Selectable().FillWidth().Padding(6, 11).Gap(8).Radius(10).AlignItems(ui.Center).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 2, 0, p.ShadowCard).Shrink(0).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
					ui.Icon(c, uikit.IconDisk).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_disk_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					if inBrowse {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_disk_browse_badge"))
					} else if tree != nil {
						m.renderDiskEngineBadge(c, p, tree.Engine)
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_disk_badge_scanned_ms", i18n.Args{"ms": tree.ElapsedMs}))
						if tree.SkippedDirs > 0 {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_disk_badge_skipped", i18n.Args{"count": tree.SkippedDirs}))
						}
					}
					if disklens.IsProcessElevated() {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_disk_badge_admin_ready"))
					}
				})

				ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
					an := m.ensureAnalytics()
					if uikit.RenderPillButton(c, p, "disk-lock-inspect", uikit.IconKey, i18n.T("t_sysops_disk_btn_check_lock"), an.DiskLockPanelOpen) {
						m.TriggerLockInspect(tree, inBrowse)
					}
					if !inBrowse && tree != nil {
						if uikit.RenderPillButton(c, p, "disk-exp-csv", uikit.IconDownload, i18n.T("t_sysops_disk_btn_export_csv"), an.DiskExportBusy) {
							m.ExportReportAsync(tree, "csv")
						}
						if uikit.RenderPillButton(c, p, "disk-exp-json", uikit.IconDownload, i18n.T("t_sysops_disk_btn_export_json"), an.DiskExportBusy) {
							m.ExportReportAsync(tree, "json")
						}
					}
					if uikit.RenderPillButton(c, p, "disk-rules-mgr", uikit.IconTag, i18n.Tf("t_disk_btn_rules_mgr", i18n.Args{"count": rulesStatus.TotalRules}), false) {
						m.OpenRulesModal()
					}

					if m.diskWS.Scanning {
						if uikit.RenderDangerAction(c, p, "disk-stop", uikit.IconStop, i18n.T("t_disk_btn_stop")) {
							m.StopDiskScan()
						}
					} else if hasTarget {
						scanLbl := i18n.T("t_disk_browse_btn_analyze")
						if hasCachedTree {
							scanLbl = i18n.T("t_disk_btn_rescan")
						}
						if selTarget.Kind == disklens.TargetDrive && selTarget.SupportsMFT && !disklens.IsProcessElevated() {
							if uikit.RenderPillButton(c, p, "disk-start-walk", uikit.IconPlay, scanLbl, false) {
								m.StartDiskScan(selTarget, false, false)
							}
							if uikit.RenderPrimaryAction(c, p, "disk-mft-uac", uikit.IconBolt, i18n.T("t_disk_btn_mft_fast")) {
								m.startDiskScanInternal(selTarget, true, true, true)
							}
						} else {
							if uikit.RenderPrimaryAction(c, p, "disk-start", uikit.IconBolt, scanLbl) {
								if m.isDemo() {
									m.selectDiskTarget(selTarget, true)
								} else {
									preferMFT := selTarget.SupportsMFT && disklens.IsProcessElevated()
									m.StartDiskScan(selTarget, preferMFT, false)
								}
							}
						}
					}
				})
			})

			if m.diskWS.Scanning {
				m.renderDiskScanningBanner(c, p)
			} else if m.diskWS.ScanErr != "" {
				ui.Row(c).Selectable().FillWidth().Padding(6, 11).Gap(8).Radius(9).AlignItems(ui.Center).
					Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).Shrink(0).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
					ui.Text(c, m.diskWS.ScanErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
					if uikit.RenderPillButton(c, p, "disk-err-dismiss", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
						m.diskWS.ScanErr = ""
					}
				})
			}

			if m.ensureAnalytics().DiskLockPanelOpen {
				m.renderDiskQuickLockBar(c, p)
			}

			if !inBrowse && tree != nil && tree.VHDX != nil && tree.VHDX.ReclaimableBytes >= 256<<20 {
				m.renderDiskVHDXBanner(c, p, tree.VHDX)
			}
			if !inBrowse && tree != nil {
				m.ensureDiskGrowthTracked(tree)
			}

			if hasCachedTree {
				m.renderDiskToolbar(c, p, cachedTree, inBrowse)
				tree = m.diskWS.ActiveTree
				inBrowse = m.diskWS.BrowseMode || tree == nil
			}

			if inBrowse {
				if !hasTarget {
					ui.Column(c).Selectable().Grow(1).Center().Gap(8).Padding(24).Children(func() {
						if m.diskWS.TargetsLoading {
							ui.Icon(c, uikit.IconRefresh).Size(24, 24).TextColor(p.Accent)
							ui.Text(c, i18n.Tf("t_disk_scanning_title", i18n.Args{"target": i18n.T("t_disk_title")})).FontSize(p.FS(12.5)).TextColor(p.TextSecondary)
						} else {
							ui.Icon(c, uikit.IconDisk).Size(32, 32).TextColor(p.TextMuted)
							ui.Text(c, i18n.T("t_disk_empty_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
							ui.Text(c, i18n.T("t_disk_empty_desc")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
						}
					})
					return
				}
				m.renderDiskBrowseWorkspace(c, p, selTarget)
				return
			}

			ui.Column(c).Grow(1).MinHeight(0).Radius(10).Clip().Background(p.Card).Border(1, p.Border).Children(func() {
				m.renderDiskInlineSummaryStrip(c, p, tree)
				switch m.diskWS.SubTab {
				case 1:
					m.renderDiskTopFilesTab(c, p, tree)
				case 2:
					m.renderDiskByAppTab(c, p, tree)
				case 3:
					m.renderDiskLeftoversTab(c, p, tree)
				case 4:
					m.renderDiskDuplicatesTab(c, p, tree)
				case 5:
					m.renderDiskExtensionsTab(c, p, tree)
				case 6:
					m.renderDiskGrowthDiffTab(c, p, tree)
				default:
					m.renderDiskTreeTab(c, p, tree)
				}
			})

			selSum := m.diskEffectiveSelection(tree)
			if len(selSum.All) > 1 {
				m.renderDiskBatchBar(c, p, tree, selSum)
			} else if len(selSum.All) == 1 {
				m.renderDiskInspectorBar(c, p, tree, selSum.All[0])
			}
		})
	})
}

func (m *Module) handleDiskShortcuts(c *ui.Context, tree *disklens.ScanTree, inBrowse bool) {
	if m.hasBlockingModal() || c.FocusTakesText() {
		return
	}
	if inBrowse {
		if m.diskWS.BrowseLoading {
			return
		}
		visible := m.filteredDiskBrowseEntries()
		if c.Shortcut(ui.Cmd, ui.KeyA) && len(visible) > 0 {
			m.toggleDiskBrowseSelectAll(visible)
			return
		}
		if c.Shortcut(0, ui.KeyBackspace) {
			if parent, ok := disklens.ParentDirPath(m.diskWS.BrowseTarget, m.diskWS.BrowsePath); ok {
				m.openDiskBrowseDir(m.diskWS.BrowseTarget, parent)
			}
			return
		}
		sum := m.diskBrowseSelection()
		if len(sum.All) == 1 && c.Shortcut(0, ui.KeyF2) {
			e := sum.All[0]
			m.OpenRenameModal(m.diskWS.BrowseTarget, e.FullPath, e.Name, true, 0)
			return
		}
		if len(sum.All) > 0 {
			if c.Shortcut(ui.Shift, ui.KeyDelete) {
				m.OpenBrowseDeleteModal(sum.All, true)
				return
			}
			if c.Shortcut(0, ui.KeyDelete) {
				m.OpenBrowseDeleteModal(sum.All, false)
				return
			}
		}
		return
	}

	if tree == nil {
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyA) {
		visible := m.diskVisibleOrderIDs(tree)
		if len(visible) > 0 {
			m.toggleDiskSelectAllVisible(visible)
		}
		return
	}
	selSum := m.diskEffectiveSelection(tree)
	if len(selSum.All) == 1 && c.Shortcut(0, ui.KeyF2) {
		idx := selSum.All[0]
		m.OpenRenameModal(tree.Target, tree.FullPath(idx), tree.NodeName(idx), false, idx)
		return
	}
	if len(selSum.All) > 0 {
		if c.Shortcut(ui.Shift, ui.KeyDelete) {
			m.OpenDeleteSelectedModal(true)
			return
		}
		if c.Shortcut(0, ui.KeyDelete) {
			m.OpenDeleteSelectedModal(false)
			return
		}
	}
}

func (m *Module) renderDiskEngineBadge(c *ui.Context, p uikit.Palette, eng disklens.ScanEngine) {
	switch eng {
	case disklens.EngineMFT:
		uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_disk_engine_mft"))
	case disklens.EngineWSLHelper:
		uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.T("t_disk_engine_wsl_helper"))
	case disklens.EngineWSLFallback:
		uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_disk_engine_wsl_fallback"))
	case disklens.EngineDemo:
		uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_disk_engine_demo"))
	default:
		uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_disk_engine_walk"))
	}
}

func (m *Module) renderDiskScanningBanner(c *ui.Context, p uikit.Palette) {
	pr := m.diskWS.Progress
	ui.Column(c).FillWidth().Padding(7, 11).Gap(4).Radius(9).
		Background(p.AccentSoft).Border(1, p.AccentBorder).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, uikit.IconRefresh).Size(13, 13).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.Tf("t_disk_scanning_title", i18n.Args{"target": pr.Stage})).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
			m.renderDiskEngineBadge(c, p, pr.Engine)
			stats := i18n.Tf("t_disk_scanning_stats", i18n.Args{
				"files": disklens.FormatCount(pr.FilesScanned),
				"dirs":  disklens.FormatCount(pr.DirsScanned),
				"size":  disklens.FormatBytes(pr.BytesScanned),
			})
			ui.Text(c, stats).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Shrink(0).SingleLine()
		})
		pct := pr.Percent
		if pct <= 0.04 {
			pct = 0.35
		}
		if pct > 1 {
			pct = 1
		}
		ui.Box(c).FillWidth().Height(3.5).Radius(99).Background(p.Card).Clip().Children(func() {
			ui.Box(c).WidthPercent(pct * 100).Height(3.5).Radius(99).Background(p.Accent)
		})
	})
}

func (m *Module) renderDiskVHDXBanner(c *ui.Context, p uikit.Palette, v *disklens.VHDXSummary) {
	ui.Row(c).Selectable().FillWidth().Padding(6, 11).Gap(10).Radius(9).AlignItems(ui.Center).
		Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconSparkle).Size(14, 14).TextColor(p.Warning).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, i18n.Tf("t_disk_vhdx_banner_title", i18n.Args{
				"reclaim": disklens.FormatBytes(v.ReclaimableBytes),
			})).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
			ui.Text(c, i18n.Tf("t_disk_vhdx_banner_desc", i18n.Args{
				"physical": disklens.FormatBytes(v.PhysicalBytes),
				"used":     disklens.FormatBytes(v.LogicalUsedBytes),
			})).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
		})
		if uikit.RenderPrimaryAction(c, p, "disk-vhdx-compact", uikit.IconDisk, i18n.T("t_disk_vhdx_btn_compact")) {
			m.openDiskVHDXCompactModal()
		}
	})
}

func (m *Module) renderDiskInlineSummaryStrip(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	root := tree.Nodes[0]
	safeBytes := m.diskSafetySummary(tree)
	itemsSummary := i18n.Tf("t_disk_kpi_items_sub", i18n.Args{
		"dirs":  disklens.FormatCount(uint64(root.DirCount)),
		"files": disklens.FormatCount(uint64(root.FileCount)),
	})

	ui.Row(c).FillWidth().MinHeight(29).Padding(4, 12).Gap(8).AlignItems(ui.Center).
		Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		ui.Text(c, tree.RootPrefix).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine().Shrink(0)
		ui.Text(c, "·").FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
		ui.Text(c, i18n.Tf("t_disk_stat_inline_alloc", i18n.Args{"size": disklens.FormatBytes(root.AllocSize)})).
			FontSize(p.FS(11.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Accent).SingleLine().Shrink(0)
		if freeB := tree.Target.FreeBytes; freeB > 0 {
			ui.Text(c, "·").FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
			freeCol := p.Success
			if freeB < 10<<30 {
				freeCol = p.Danger
			} else if freeB < 25<<30 {
				freeCol = p.Warning
			}
			ui.Text(c, i18n.Tf("t_disk_sidebar_free", i18n.Args{"free": disklens.FormatBytes(freeB)})).
				FontSize(p.FS(11.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(freeCol).SingleLine().Shrink(0)
		}
		ui.Text(c, "·").FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
		ui.Text(c, i18n.Tf("t_disk_stat_inline_logic", i18n.Args{"size": disklens.FormatBytes(root.LogicalSize)})).
			FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine().Shrink(0)
		ui.Text(c, "·").FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
		ui.Text(c, itemsSummary).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine().Shrink(1)

		ui.Spacer(c)

		if safeBytes > 0 {
			safeActive := m.diskWS.SubTab == 0 && m.diskWS.SafetyFilter == disklens.FilterSafetySafe
			safeLbl := i18n.Tf("t_disk_stat_inline_safe", i18n.Args{"size": disklens.FormatBytes(safeBytes)})
			btn := ui.ButtonBase(c.Key("dstat-safe")).Padding(2, 8).Radius(99).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(safeLbl).Shrink(0)
			if safeActive {
				btn.Background(p.Success).Border(1, p.Success)
			} else if btn.Hovered() {
				btn.Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.55))
			} else {
				btn.Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.28))
			}
			btn.Children(func() {
				fg := p.Success
				if safeActive {
					fg = ui.Hex("#FFFFFF")
				}
				ui.Text(c, safeLbl).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(fg).SingleLine()
			})
			if btn.Clicked() {
				m.diskWS.SubTab = 0
				if safeActive {
					m.diskWS.SafetyFilter = disklens.FilterSafetyAll
				} else {
					m.diskWS.SafetyFilter = disklens.FilterSafetySafe
				}
				m.diskWS.FlatDirty = true
			}
		}

		if m.diskWS.SubTab == 0 && len(m.diskWS.Expanded) > 0 {
			if uikit.RenderPillButton(c, p, "disk-collapse-all", nil, i18n.T("t_disk_btn_collapse_all"), false) {
				m.diskWS.Expanded = make(map[uint32]bool, 32)
				m.diskWS.FlatDirty = true
			}
		}
	})
}

func (m *Module) renderDiskToolbar(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree, inBrowse bool) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Shrink(0).Children(func() {
		tabs := []struct {
			idx   int
			label string
		}{
			{0, i18n.T("t_disk_tab_tree")},
			{1, i18n.Tf("t_disk_tab_top_files", i18n.Args{"count": len(tree.TopFiles)})},
			{2, i18n.Tf("t_disk_tab_by_app", i18n.Args{"count": len(tree.AppAggregates)})},
			{3, i18n.Tf("t_disk_tab_leftovers", i18n.Args{"count": len(tree.Leftovers)})},
			{4, i18n.T("t_sysops_disk_tab_dups")},
			{5, i18n.T("t_sysops_disk_tab_exts")},
			{6, i18n.T("t_sysops_disk_tab_growth")},
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
			if uikit.RenderPillButton(c, p, "dtab-browse", uikit.IconFolder, i18n.T("t_disk_browse_btn_browse_mode"), inBrowse) {
				m.switchDiskToBrowseMode()
			}
			for _, tb := range tabs {
				active := !inBrowse && m.diskWS.SubTab == tb.idx
				if uikit.RenderPillButton(c, p, fmt.Sprintf("dtab-%d", tb.idx), nil, tb.label, active) {
					m.diskWS.SubTab = tb.idx
					if inBrowse {
						m.switchDiskToAnalysisMode()
					}
				}
			}
		})

		ui.Spacer(c)

		if !inBrowse {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				if uikit.RenderToggleChip(c, p, "dflt-100m", i18n.T("t_disk_filter_gt_100mb"), m.diskWS.MinSize100MB) {
					m.diskWS.MinSize100MB = !m.diskWS.MinSize100MB
					m.diskWS.SubTab = 0
					m.diskWS.FlatDirty = true
				}
				safetyFilters := []struct {
					key   string
					val   disklens.SafetyFilter
					label string
				}{
					{"safe", disklens.FilterSafetySafe, diskSafetyLabel(disklens.SafetySafe)},
					{"reauth", disklens.FilterSafetyReauth, diskSafetyLabel(disklens.SafetyReauth)},
					{"caution", disklens.FilterSafetyCaution, diskSafetyLabel(disklens.SafetyCaution)},
				}
				for _, sf := range safetyFilters {
					active := m.diskWS.SubTab == 0 && m.diskWS.SafetyFilter == sf.val
					if uikit.RenderToggleChip(c, p, "dflt-s-"+sf.key, sf.label, active) {
						m.diskWS.SubTab = 0
						if active {
							m.diskWS.SafetyFilter = disklens.FilterSafetyAll
						} else {
							m.diskWS.SafetyFilter = sf.val
						}
						m.diskWS.FlatDirty = true
					}
				}
			})
		}

		if tree.Target.Kind == disklens.TargetWSL {
			curExclude := m.config().DiskLens.ExcludeWSLMnt
			if uikit.RenderToggleChip(c, p, "dwsl-mnt", i18n.T("t_disk_exclude_wsl_mnt"), curExclude) {
				if m.host != nil {
					m.host.UpdateConfig(func(cfg *appcfg.Config) {
						cfg.DiskLens.ExcludeWSLMnt = !curExclude
					})
					m.host.SaveConfigAsync()
				}
			}
		}
	})
}

func renderDiskCheckbox(c *ui.Context, p uikit.Palette, key string, checked bool, label string) bool {
	box := ui.ButtonBase(c.Key(key)).Size(16, 16).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).Label(label)
	if checked {
		box.Background(p.Accent).Border(1, p.Accent)
	} else if box.Hovered() {
		box.Background(p.Card).Border(1.5, p.Accent)
	} else {
		box.Background(p.Card).Border(1.5, p.BorderStrong)
	}
	box.Children(func() {
		if checked {
			ui.Icon(c, uikit.IconCheck).Size(10, 10).TextColor(ui.Hex("#FFFFFF"))
		}
	})
	return box.Clicked()
}

func (m *Module) renderDiskTreeTab(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	if m.diskWS.DrillRoot != 0 {
		ui.Row(c).FillWidth().Padding(5, 12).Gap(6).AlignItems(ui.Center).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			if uikit.RenderPillButton(c, p, "disk-up", uikit.IconArrowUp, i18n.T("t_disk_btn_parent_dir"), false) {
				m.drillUpDiskNode()
			}
			crumbs := tree.Breadcrumb(m.diskWS.DrillRoot)
			ui.Row(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Direction(ui.LeftToRight).Clip().Children(func() {
				for i, cr := range crumbs {
					if i > 0 {
						ui.Text(c, ">").FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					}
					item := cr
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("dcrumb-%d", item.NodeIdx))).Padding(2, 6).Radius(5).
						Cursor(ui.CursorPointer).Label(item.Name).Shrink(0)
					if btn.Hovered() {
						btn.Background(p.Card)
					}
					btn.Children(func() {
						col := p.TextSecondary
						if i == len(crumbs)-1 {
							col = p.Text
						}
						ui.Text(c, item.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(col).SingleLine()
					})
					if btn.Clicked() {
						m.drillIntoDiskNode(item.NodeIdx)
					}
				}
			})
		})
	}

	rows := m.ensureDiskFlatRows()
	visibleOrder := make([]uint32, len(rows))
	for i, r := range rows {
		visibleOrder[i] = r.NodeIdx
	}

	m.renderDiskTableHeader(c, p, visibleOrder)

	if len(rows) == 0 {
		ui.Column(c).Grow(1).Center().Padding(24).Gap(6).Children(func() {
			ui.Text(c, i18n.T("t_disk_filter_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
		})
		return
	}

	m.diskWS.TreeListState.Key = func(i int) any { return rows[i].NodeIdx }
	ui.List(c, &m.diskWS.TreeListState, len(rows), func(i int) {
		m.renderDiskTreeRow(c, p, tree, rows[i], visibleOrder)
	}).Grow(1).MinHeight(0)
}

func (m *Module) renderDiskTableHeader(c *ui.Context, p uikit.Palette, visibleOrder []uint32) {
	allSelected := m.isAllVisibleDiskSelected(visibleOrder)
	ui.Row(c).FillWidth().Height(30).Padding(0, 10).Gap(6).AlignItems(ui.Center).
		Background(p.Rail).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		if renderDiskCheckbox(c, p, "dhdr-selall", allSelected, i18n.T("t_disk_menu_select_all")) {
			m.toggleDiskSelectAllVisible(visibleOrder)
		}
		m.renderDiskSortHeaderCell(c, p, "hdr-name", i18n.T("t_disk_col_name"), disklens.SortByName, 0, true)
		m.renderDiskSortHeaderCell(c, p, "hdr-pct", i18n.T("t_disk_col_percent"), disklens.SortByPercent, 90, false)
		m.renderDiskSortHeaderCell(c, p, "hdr-alloc", i18n.T("t_disk_col_alloc"), disklens.SortByAlloc, 80, false)
		m.renderDiskSortHeaderCell(c, p, "hdr-logic", i18n.T("t_disk_col_logical"), disklens.SortByLogical, 76, false)
		m.renderDiskSortHeaderCell(c, p, "hdr-files", i18n.T("t_disk_col_files"), disklens.SortByFiles, 50, false)
		ui.Box(c).Width(84).Shrink(0).Children(func() {
			ui.Text(c, i18n.T("t_disk_col_safety")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
		})
		m.renderDiskSortHeaderCell(c, p, "hdr-mtime", i18n.T("t_disk_col_mtime"), disklens.SortByModTime, 82, false)
	})
}

func (m *Module) renderDiskSortHeaderCell(c *ui.Context, p uikit.Palette, key, label string, col disklens.SortColumn, width float32, grow bool) {
	active := m.diskWS.SortCol == col
	arrow := ""
	if active {
		if m.diskWS.SortAsc {
			arrow = " ▲"
		} else {
			arrow = " ▼"
		}
	}
	btn := ui.ButtonBase(c.Key(key)).Height(26).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(label)
	if grow {
		btn.Grow(1).MinWidth(180)
	} else {
		btn.Width(width).Shrink(0)
	}
	fg := p.TextMuted
	if active {
		fg = p.Accent
	} else if btn.Hovered() {
		fg = p.Text
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, label+arrow).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
		})
	})
	if btn.Clicked() {
		m.toggleDiskSort(col)
	}
}

func (m *Module) attachDiskTreeRowContextMenu(el ui.Element, tree *disklens.ScanTree, idx uint32, inTreeTab bool) {
	if m.shouldUseNativeWinShellMenu(tree.Target) && !m.isDiskTreeSelectionCrossDir(tree, idx) {
		if el.RightClicked() {
			extended := el.ClickModifiers()&ui.Shift != 0
			m.triggerDiskTreeNativeShellMenu(tree, idx, inTreeTab, extended)
		}
		return
	}
	if el.RightClicked() {
		m.ensureDiskNodeSelectedForContextMenu(idx)
	}
	el.ContextMenu(func(menu *ui.Menu) {
		m.buildDiskRowContextMenu(menu, tree, idx, inTreeTab)
	})
}

func (m *Module) renderDiskTreeRow(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree, row disklens.FlatRow, visibleOrder []uint32) {
	idx := row.NodeIdx
	if tree == nil || int(idx) >= len(tree.Nodes) {
		return
	}
	nd := tree.Nodes[idx]
	name := tree.NodeName(idx)
	attr := tree.NodeAttr(idx)
	selected := m.isDiskNodeSelected(idx)
	childClicked := false

	rBtn := ui.ButtonBase(c.Key(fmt.Sprintf("drow-%d", idx))).FillWidth().Height(33).Padding(0, 10).
		AlignItems(ui.Center).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.55)).
		Cursor(ui.CursorPointer).Label(name)
	if selected {
		rBtn.Background(p.AccentSoft)
	} else if rBtn.Hovered() {
		rBtn.Background(p.CardHover)
	}

	rBtn.Children(func() {
		if renderDiskCheckbox(c, p, fmt.Sprintf("dchk-%d", idx), selected, name) {
			childClicked = true
			m.toggleDiskNodeSelection(idx)
		}

		indent := float32(row.Depth) * 14
		if indent > 112 {
			indent = 112
		}
		ui.Row(c).Grow(1).MinWidth(180).AlignItems(ui.Center).Gap(5).Clip().Children(func() {
			if indent > 0 {
				ui.Box(c).Width(indent).Shrink(0)
			}
			if row.HasChildren {
				chev := uikit.IconChevronRight
				if row.Expanded {
					chev = uikit.IconChevronDown
				}
				expBtn := ui.ButtonBase(c.Key(fmt.Sprintf("dexp-%d", idx))).Size(17, 17).Radius(4).
					Center().Cursor(ui.CursorPointer).Shrink(0).Label(name)
				if expBtn.Hovered() {
					expBtn.Background(p.SurfaceSub)
				}
				expBtn.Children(func() {
					ui.Icon(c, chev).Size(12, 12).TextColor(p.TextSecondary)
				})
				if expBtn.Clicked() {
					childClicked = true
					m.toggleDiskNodeExpand(idx)
				}
			} else {
				ui.Box(c).Width(17).Shrink(0)
			}

			m.renderDiskEntryIcon(c, p, attr, nd.IsDir(), 18)

			nameWeight := 500
			if nd.IsDir() {
				nameWeight = 600
			}
			nameCol := p.Text
			if nd.Flags&disklens.FlagHidden != 0 {
				nameCol = p.TextSecondary
			}
			ui.Text(c, name).FontSize(p.FS(12.5)).FontWeight(p.FW(nameWeight)).TextColor(nameCol).Direction(ui.LeftToRight).SingleLine().MinWidth(56).Shrink(1)

			if attr != nil {
				appLabel := attr.LocalizedName(m.effectiveLocale())
				roleLabel := diskRoleLabel(attr.Role)
				pillText := appLabel
				if roleLabel != "" && !strings.EqualFold(appLabel, roleLabel) && len([]rune(appLabel)) <= 10 {
					pillText = appLabel + " · " + roleLabel
				}
				bg, fg := diskSafetyColors(p, attr.Safety, attr.IsLeftover)
				uikit.RenderBadge(c, p, bg, fg, uikit.TruncateText(pillText, 16))
				if attr.IsLeftover {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
				}
			}
			if nd.IsHardlink() {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_disk_badge_hardlink"))
			}
		})

		ui.Row(c).Width(90).Shrink(0).AlignItems(ui.Center).Gap(5).Children(func() {
			pct := float32(row.ParentPercent)
			barCol := p.Accent
			if attr != nil && attr.Safety == disklens.SafetySafe {
				barCol = p.Success
			} else if attr != nil && attr.IsLeftover {
				barCol = p.Warning
			} else if pct > 0.55 {
				barCol = p.Warning
			}
			ui.Box(c).Width(42).Height(6).Radius(99).Background(p.SurfaceSub).Clip().Shrink(0).Children(func() {
				ui.Box(c).Width(max(float32(2), 42*pct)).Height(6).Radius(99).Background(barCol)
			})
			ui.Text(c, fmt.Sprintf("%.1f%%", row.ParentPercent*100)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
		})

		allocCol := p.Text
		if nd.AllocSize >= 10<<30 {
			allocCol = p.Danger
		} else if nd.AllocSize >= 1<<30 {
			allocCol = p.Warning
		}
		ui.Box(c).Width(80).Shrink(0).Children(func() {
			ui.Text(c, disklens.FormatBytes(nd.AllocSize)).FontSize(p.FS(12)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(allocCol).Direction(ui.LeftToRight).SingleLine()
		})

		ui.Box(c).Width(76).Shrink(0).Children(func() {
			ui.Text(c, disklens.FormatBytes(nd.LogicalSize)).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
		})

		fCnt := "-"
		if nd.IsDir() {
			fCnt = disklens.FormatCount(uint64(nd.FileCount))
		}
		ui.Box(c).Width(50).Shrink(0).Children(func() {
			ui.Text(c, fCnt).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
		})

		ui.Box(c).Width(84).Shrink(0).Children(func() {
			if attr != nil && attr.Safety != "" {
				bg, fg := diskSafetyColors(p, attr.Safety, false)
				uikit.RenderBadge(c, p, bg, fg, diskSafetyLabel(attr.Safety))
			} else {
				ui.Text(c, "-").FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
			}
		})

		ui.Box(c).Width(82).Shrink(0).Children(func() {
			ui.Text(c, m.formatShortTime(nd.ModTime*1000)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
		})
	})

	m.attachDiskTreeRowContextMenu(rBtn, tree, idx, true)
	if !childClicked {
		if rBtn.DoubleClicked() {
			if nd.IsDir() {
				m.toggleDiskNodeExpand(idx)
				m.selectSingleDiskNode(idx)
			} else if !m.isDemo() {
				m.openDiskItemDefault(tree.Target, tree.FullPath(idx))
			}
		} else if rBtn.Clicked() {
			m.selectDiskRowWithModifiers(idx, rBtn.ClickModifiers(), visibleOrder)
		}
	}
}

func (m *Module) renderDiskTopFilesTab(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	items := m.filteredTopFiles(tree)
	if len(items) == 0 {
		ui.Column(c).Grow(1).Center().Padding(24).Children(func() {
			ui.Text(c, i18n.T("t_disk_filter_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
		})
		return
	}
	visibleOrder := make([]uint32, len(items))
	for i, it := range items {
		visibleOrder[i] = it.NodeIdx
	}

	ui.Row(c).FillWidth().Height(29).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.Rail).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		if renderDiskCheckbox(c, p, "dtop-selall", m.isAllVisibleDiskSelected(visibleOrder), i18n.T("t_disk_menu_select_all")) {
			m.toggleDiskSelectAllVisible(visibleOrder)
		}
		ui.Text(c, i18n.T("t_disk_col_name")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Grow(1).SingleLine()
		ui.Text(c, i18n.T("t_disk_col_alloc")).Width(88).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		ui.Text(c, i18n.T("t_disk_col_percent")).Width(50).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		ui.Box(c).Width(84).Shrink(0)
	})

	m.diskWS.TopListState.Key = func(i int) any { return items[i].NodeIdx }
	ui.List(c, &m.diskWS.TopListState, len(items), func(i int) {
		it := items[i]
		attr := tree.NodeAttr(it.NodeIdx)
		selected := m.isDiskNodeSelected(it.NodeIdx)
		childClicked := false

		row := ui.ButtonBase(c.Key(fmt.Sprintf("dtop-%d", it.NodeIdx))).FillWidth().Padding(7, 12).
			AlignItems(ui.Center).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.55)).
			Cursor(ui.CursorPointer).Label(it.Name)
		if selected {
			row.Background(p.AccentSoft)
		} else if row.Hovered() {
			row.Background(p.CardHover)
		}
		row.Children(func() {
			if renderDiskCheckbox(c, p, fmt.Sprintf("dtop-chk-%d", it.NodeIdx), selected, it.Name) {
				childClicked = true
				m.toggleDiskNodeSelection(it.NodeIdx)
			}
			ui.Text(c, fmt.Sprintf("#%d", i+1)).Width(26).FontSize(p.FS(11)).FontFeatures("tnum").FontWeight(p.FW(700)).TextColor(p.TextMuted).Shrink(0).SingleLine()
			m.renderDiskEntryIcon(c, p, attr, false, 20)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, it.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
					if attr != nil {
						bg, fg := diskSafetyColors(p, attr.Safety, attr.IsLeftover)
						uikit.RenderBadge(c, p, bg, fg, attr.LocalizedName(m.effectiveLocale()))
					}
				})
				ui.Text(c, it.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			})
			ui.Text(c, disklens.FormatBytes(it.AllocSize)).Width(88).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Warning).Direction(ui.LeftToRight).Shrink(0).SingleLine()
			ui.Text(c, fmt.Sprintf("%.1f%%", it.RootPercent*100)).Width(50).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).Shrink(0).SingleLine()
			if uikit.RenderPillButton(c, p, fmt.Sprintf("dtop-loc-%d", it.NodeIdx), uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false) {
				childClicked = true
				m.LocateNodeInTree(it.NodeIdx)
			}
		})
		m.attachDiskTreeRowContextMenu(row, tree, it.NodeIdx, false)
		if !childClicked && row.Clicked() {
			m.selectDiskRowWithModifiers(it.NodeIdx, row.ClickModifiers(), visibleOrder)
		}
	}).Grow(1).MinHeight(0)
}

func (m *Module) renderDiskByAppTab(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	items := m.filteredAppAggregates(tree)
	if len(items) == 0 {
		ui.Column(c).Grow(1).Center().Padding(24).Children(func() {
			ui.Text(c, i18n.T("t_disk_apps_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
		})
		return
	}
	m.diskWS.AppListState.Key = func(i int) any { return items[i].AppID }
	ui.List(c, &m.diskWS.AppListState, len(items), func(i int) {
		ag := items[i]
		attr := ag.Attr
		ui.Column(c.Key("dapp-"+ag.AppID)).FillWidth().Padding(8, 14).Gap(6).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.6)).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				m.renderDiskEntryIcon(c, p, &attr, true, 24)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						ui.Text(c, attr.LocalizedName(m.effectiveLocale())).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
						if attr.Vendor != "" {
							ui.Text(c, attr.Vendor).FontSize(p.FS(11)).TextColor(p.TextMuted)
						}
						bg, fg := diskSafetyColors(p, attr.Safety, ag.HasLeftover)
						uikit.RenderBadge(c, p, bg, fg, diskSafetyLabel(attr.Safety))
						if ag.HasLeftover {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
						}
					})
					sub := i18n.Tf("t_disk_app_folders_count", i18n.Args{
						"folders": ag.FolderCount,
						"files":   disklens.FormatCount(ag.FileCount),
					})
					if note := attr.LocalizedNote(m.effectiveLocale()); note != "" {
						sub += " · " + note
					}
					ui.Text(c, sub).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
				})
				ui.Row(c).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
					if m.host != nil && !ag.HasLeftover {
						appQuery := attr.LocalizedName(m.effectiveLocale())
						if uikit.RenderPillButton(c, p, "dapp-sw-"+ag.AppID, uikit.IconPackage, i18n.T("t_disk_action_manage_software"), false) {
							m.host.Navigate(host.ModuleSoftware, appQuery)
						}
					}
					ui.Column(c).AlignItems(ui.End).Gap(2).Shrink(0).Children(func() {
						ui.Text(c, disklens.FormatBytes(ag.TotalAlloc)).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()
						ui.Text(c, fmt.Sprintf("%.1f%%", ag.RootPercent*100)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					})
				})
			})
			if len(ag.TopPaths) > 0 {
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for _, pIdx := range ag.TopPaths {
						nodeIdx := pIdx
						lbl := fmt.Sprintf("%s (%s)", uikit.TruncateText(tree.FullPath(nodeIdx), 44), disklens.FormatBytes(tree.Nodes[nodeIdx].AllocSize))
						if uikit.RenderToggleChip(c, p, fmt.Sprintf("dapp-p-%s-%d", ag.AppID, nodeIdx), lbl, m.isDiskNodeSelected(nodeIdx)) {
							m.LocateNodeInTree(nodeIdx)
						}
					}
				})
			}
		})
	}).Grow(1).MinHeight(0)
}

func (m *Module) renderDiskLeftoversTab(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree) {
	items := tree.Leftovers
	if len(items) == 0 {
		ui.Column(c).Grow(1).Center().Padding(24).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconCheck).Size(24, 24).TextColor(p.Success)
			ui.Text(c, i18n.T("t_disk_leftover_empty")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
		})
		return
	}
	visibleOrder := make([]uint32, len(items))
	for i, lo := range items {
		visibleOrder[i] = lo.NodeIdx
	}

	ui.Row(c).FillWidth().Height(29).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.Rail).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		if renderDiskCheckbox(c, p, "dlo-selall", m.isAllVisibleDiskSelected(visibleOrder), i18n.T("t_disk_menu_select_all")) {
			m.toggleDiskSelectAllVisible(visibleOrder)
		}
		ui.Text(c, i18n.T("t_disk_col_name")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Grow(1).SingleLine()
		ui.Text(c, i18n.T("t_disk_col_alloc")).Width(88).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		ui.Box(c).Width(182).Shrink(0)
	})

	m.diskWS.LeftoverListState.Key = func(i int) any { return items[i].NodeIdx }
	ui.List(c, &m.diskWS.LeftoverListState, len(items), func(i int) {
		lo := items[i]
		attr := lo.Attr
		selected := m.isDiskNodeSelected(lo.NodeIdx)
		childClicked := false

		row := ui.ButtonBase(c.Key(fmt.Sprintf("dlo-%d", lo.NodeIdx))).FillWidth().Padding(8, 12).
			AlignItems(ui.Center).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.6)).
			Cursor(ui.CursorPointer).Label(lo.Path)
		if selected {
			row.Background(p.AccentSoft)
		} else if row.Hovered() {
			row.Background(p.CardHover)
		}
		row.Children(func() {
			if renderDiskCheckbox(c, p, fmt.Sprintf("dlo-chk-%d", lo.NodeIdx), selected, lo.Path) {
				childClicked = true
				m.toggleDiskNodeSelection(lo.NodeIdx)
			}
			m.renderDiskEntryIcon(c, p, &attr, true, 22)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, attr.LocalizedName(m.effectiveLocale())).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
				})
				ui.Text(c, lo.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
				if note := attr.LocalizedNote(m.effectiveLocale()); note != "" {
					ui.Text(c, note).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
				}
			})
			ui.Text(c, disklens.FormatBytes(lo.AllocSize)).Width(88).FontSize(p.FS(13)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Warning).Direction(ui.LeftToRight).Shrink(0).SingleLine()
			if uikit.RenderPillButton(c, p, fmt.Sprintf("dlo-loc-%d", lo.NodeIdx), uikit.IconSearch, i18n.T("t_disk_action_locate_tree"), false) {
				childClicked = true
				m.LocateNodeInTree(lo.NodeIdx)
			}
			if uikit.RenderDangerAction(c, p, fmt.Sprintf("dlo-del-%d", lo.NodeIdx), uikit.IconTrash, i18n.T("t_disk_action_recycle")) {
				childClicked = true
				m.OpenDeleteModal(lo.NodeIdx, false)
			}
		})
		m.attachDiskTreeRowContextMenu(row, tree, lo.NodeIdx, false)
		if !childClicked && row.Clicked() {
			m.selectDiskRowWithModifiers(lo.NodeIdx, row.ClickModifiers(), visibleOrder)
		}
	}).Grow(1).MinHeight(0)
}

func (m *Module) buildDiskRowContextMenu(menu *ui.Menu, tree *disklens.ScanTree, idx uint32, inTreeTab bool) {
	if tree == nil || idx == 0 || int(idx) >= len(tree.Nodes) || tree.Nodes[idx].IsDeleted() {
		return
	}
	if !m.isDiskNodeSelected(idx) {
		m.selectSingleDiskNode(idx)
	}
	sum := m.diskEffectiveSelection(tree)
	isWSL := tree.Target.Kind == disklens.TargetWSL

	if len(sum.All) > 1 {
		menu.Item(i18n.Tf("t_disk_multi_selected_summary", i18n.Args{
			"count": len(sum.All),
			"size":  disklens.FormatBytes(sum.TotalBytes),
		})).Disabled(true)
		menu.Separator()
		if menu.Item(i18n.T("t_disk_multi_btn_copy_paths")).Chosen() {
			m.copySelectedDiskPaths()
		}
		if menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).Chosen() {
			m.toggleDiskSelectAllVisible(m.diskVisibleOrderIDs(tree))
		}
		if menu.Item(i18n.T("t_disk_multi_btn_clear")).Shortcut(0, ui.KeyEscape).Chosen() {
			m.clearDiskSelection()
		}
		if !m.isDemo() && !m.disableDesktop() {
			paths := make([]string, 0, len(sum.All))
			for _, id := range sum.All {
				p := tree.FullPath(id)
				if isWSL {
					p = disklens.WSLPathToUNC(tree.Target.Distro, p)
				}
				if p != "" {
					paths = append(paths, p)
				}
			}
			sameParent := disklens.PathsShareParentDir(paths)
			menu.Separator()
			if menu.Item(i18n.T("t_disk_menu_win_shell")).Disabled(!sameParent).Chosen() {
				m.triggerDiskTreeNativeShellMenu(tree, idx, inTreeTab, false)
			}
		}
		menu.Separator()
		noDel := len(sum.Deletable) == 0
		if !isWSL {
			if menu.Item(i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)})).
				Disabled(noDel).Shortcut(0, ui.KeyDelete).Chosen() {
				m.OpenDeleteBatchModal(sum.All, false)
			}
		}
		if menu.Item(i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)})).
			Danger().Disabled(noDel).Shortcut(ui.Shift, ui.KeyDelete).Chosen() {
			m.OpenDeleteBatchModal(sum.All, true)
		}
		return
	}

	nd := tree.Nodes[idx]
	fullPath := tree.FullPath(idx)
	_, _, delErr := disklens.CheckDeleteSafety(tree, idx)
	protected := delErr != nil

	if inTreeTab && nd.IsDir() {
		if m.diskWS.Expanded[idx] {
			if menu.Item(i18n.T("t_disk_menu_collapse")).Chosen() {
				m.toggleDiskNodeExpand(idx)
			}
		} else {
			if menu.Item(i18n.T("t_disk_menu_expand")).Chosen() {
				m.toggleDiskNodeExpand(idx)
			}
		}
		if menu.Item(i18n.T("t_disk_action_enter")).Chosen() {
			m.drillIntoDiskNode(idx)
		}
		if menu.Item(i18n.T("t_disk_action_refresh_dir")).Disabled(m.isDemo()).Chosen() {
			m.RefreshSubfolderAsync(idx)
		}
		menu.Separator()
	} else if !inTreeTab {
		if menu.Item(i18n.T("t_disk_action_locate_tree")).Chosen() {
			m.LocateNodeInTree(idx)
		}
		menu.Separator()
	}

	if menu.Item(i18n.T("t_disk_action_reveal")).Chosen() {
		m.revealDiskItem(tree.Target, fullPath, nd.IsDir())
	}
	if menu.Item(i18n.T("t_disk_action_terminal")).Chosen() {
		m.openDiskNodeInTerminal(idx)
	}
	if menu.Item(i18n.T("t_disk_action_copy_path")).Chosen() {
		m.copyText(i18n.T("t_disk_action_copy_path"), fullPath)
	}
	if menu.Item(i18n.T("t_disk_action_tag")).Chosen() {
		m.OpenTagModal(idx)
	}
	if menu.Item(i18n.T("t_disk_browse_btn_rename")).Disabled(protected).Shortcut(0, ui.KeyF2).Chosen() {
		m.OpenRenameModal(tree.Target, fullPath, tree.NodeName(idx), false, idx)
	}
	if !m.isDemo() && !m.disableDesktop() {
		menu.Separator()
		if menu.Item(i18n.T("t_disk_menu_win_shell")).Chosen() {
			m.triggerDiskTreeNativeShellMenu(tree, idx, inTreeTab, false)
		}
	}
	menu.Separator()
	if menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).Chosen() {
		m.toggleDiskSelectAllVisible(m.diskVisibleOrderIDs(tree))
	}
	menu.Separator()
	if !isWSL {
		if menu.Item(i18n.T("t_disk_action_recycle")).Disabled(protected).Shortcut(0, ui.KeyDelete).Chosen() {
			m.OpenDeleteModal(idx, false)
		}
	}
	if menu.Item(i18n.T("t_disk_action_delete_perm")).Danger().Disabled(protected).Shortcut(ui.Shift, ui.KeyDelete).Chosen() {
		m.OpenDeleteModal(idx, true)
	}
}

func (m *Module) renderDiskBatchBar(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree, sum diskSelectionSummary) {
	isWSL := tree.Target.Kind == disklens.TargetWSL
	ui.Row(c).Selectable().FillWidth().Padding(8, 12).Gap(8).Radius(10).AlignItems(ui.Center).Wrap().
		Background(p.AccentSoft).Border(1, p.AccentBorder).Shadow(0, 1, 3, 0, p.ShadowCard).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconCheck).Size(15, 15).TextColor(p.Accent).Shrink(0)
		ui.Text(c, i18n.Tf("t_disk_multi_selected_summary", i18n.Args{
			"count": len(sum.All),
			"size":  disklens.FormatBytes(sum.TotalBytes),
		})).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text).SingleLine()

		if sum.ProtectedCount > 0 {
			uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_disk_multi_protected_skipped", i18n.Args{
				"count": sum.ProtectedCount,
			}))
		}

		ui.Spacer(c)

		if uikit.RenderPillButton(c, p, "dbatch-copy", uikit.IconCopy, i18n.T("t_disk_multi_btn_copy_paths"), false) {
			m.copySelectedDiskPaths()
		}
		if uikit.RenderPillButton(c, p, "dbatch-clear", uikit.IconClose, i18n.T("t_disk_multi_btn_clear"), false) {
			m.clearDiskSelection()
		}

		if len(sum.Deletable) > 0 {
			if !isWSL {
				if uikit.RenderPillButton(c, p, "dbatch-rec", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)}), false) {
					m.OpenDeleteBatchModal(sum.All, false)
				}
			}
			if uikit.RenderDangerAction(c, p, "dbatch-perm", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)})) {
				m.OpenDeleteBatchModal(sum.All, true)
			}
		} else {
			ui.Row(c).Padding(4, 10).Radius(p.ControlRadius).Gap(5).AlignItems(ui.Center).Background(p.DangerSoft).Children(func() {
				ui.Icon(c, uikit.IconShield).Size(13, 13).TextColor(p.Danger).Shrink(0)
				ui.Text(c, i18n.T("t_disk_protected_hint")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Danger).SingleLine()
			})
		}
	})
}

func (m *Module) renderDiskInspectorBar(c *ui.Context, p uikit.Palette, tree *disklens.ScanTree, idx uint32) {
	if tree == nil || int(idx) >= len(tree.Nodes) {
		return
	}
	nd := tree.Nodes[idx]
	fullPath := tree.FullPath(idx)
	attr := tree.NodeAttr(idx)
	_, _, delErr := disklens.CheckDeleteSafety(tree, idx)
	protected := delErr != nil
	isWSL := tree.Target.Kind == disklens.TargetWSL

	ui.Column(c).Selectable().FillWidth().Padding(7, 12).Gap(6).Radius(10).
		Background(p.Card).Border(1, p.BorderStrong).Shadow(0, 1, 2, 0, p.ShadowCard).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			m.renderDiskEntryIcon(c, p, attr, nd.IsDir(), 20)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, fullPath).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine().Shrink(1)
					if attr != nil {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, diskSourceLabel(attr.Source))
					}
				})
				note := i18n.T("t_disk_no_note_hint")
				if attr != nil && attr.LocalizedNote(m.effectiveLocale()) != "" {
					note = attr.LocalizedNote(m.effectiveLocale())
				}
				ui.Text(c, note).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			})
		})

		ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
			if nd.IsDir() {
				if uikit.RenderPillButton(c, p, "dinsp-enter", uikit.IconFolder, i18n.T("t_disk_action_enter"), false) {
					m.drillIntoDiskNode(idx)
				}
			}
			if uikit.RenderPillButton(c, p, "dinsp-reveal", uikit.IconExternalLink, i18n.T("t_disk_action_reveal"), false) {
				m.revealDiskItem(tree.Target, fullPath, nd.IsDir())
			}
			if uikit.RenderPillButton(c, p, "dinsp-term", uikit.IconTerminal, i18n.T("t_disk_action_terminal"), false) {
				m.openDiskNodeInTerminal(idx)
			}
			if uikit.RenderPillButton(c, p, "dinsp-tag", uikit.IconTag, i18n.T("t_disk_action_tag"), false) {
				m.OpenTagModal(idx)
			}
			if !protected {
				if uikit.RenderPillButton(c, p, "dinsp-ren", uikit.IconEdit, i18n.T("t_disk_browse_btn_rename"), false) {
					m.OpenRenameModal(tree.Target, fullPath, tree.NodeName(idx), false, idx)
				}
			}
			if uikit.RenderPillButton(c, p, "dinsp-copy", uikit.IconCopy, i18n.T("t_disk_action_copy_path"), false) {
				m.copyText(i18n.T("t_disk_action_copy_path"), fullPath)
			}

			ui.Spacer(c)

			if protected {
				ui.Row(c).Padding(3, 9).Radius(p.ControlRadius).Gap(5).AlignItems(ui.Center).Background(p.DangerSoft).Children(func() {
					ui.Icon(c, uikit.IconShield).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
					ui.Text(c, i18n.T("t_disk_protected_hint")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Danger).SingleLine()
				})
			} else {
				if !isWSL {
					if uikit.RenderPillButton(c, p, "dinsp-rec", uikit.IconTrash, i18n.T("t_disk_action_recycle"), false) {
						m.OpenDeleteModal(idx, false)
					}
				}
				if uikit.RenderDangerAction(c, p, "dinsp-perm", uikit.IconTrash, i18n.T("t_disk_action_delete_perm")) {
					m.OpenDeleteModal(idx, true)
				}
			}
		})
	})
}

func (m *Module) filteredTopFiles(tree *disklens.ScanTree) []disklens.TopFileEntry {
	q := strings.ToLower(strings.TrimSpace(m.activeQuery()))
	if q == "" {
		return tree.TopFiles
	}
	out := make([]disklens.TopFileEntry, 0, len(tree.TopFiles))
	for _, it := range tree.TopFiles {
		if strings.Contains(strings.ToLower(it.Path), q) || strings.Contains(strings.ToLower(it.Name), q) {
			out = append(out, it)
		}
	}
	return out
}

func (m *Module) filteredAppAggregates(tree *disklens.ScanTree) []disklens.AppAggregate {
	q := strings.ToLower(strings.TrimSpace(m.activeQuery()))
	if q == "" {
		return tree.AppAggregates
	}
	loc := m.effectiveLocale()
	out := make([]disklens.AppAggregate, 0, len(tree.AppAggregates))
	for _, ag := range tree.AppAggregates {
		if strings.Contains(strings.ToLower(ag.Attr.LocalizedName(loc)), q) ||
			strings.Contains(strings.ToLower(ag.Attr.Vendor), q) ||
			strings.Contains(strings.ToLower(ag.AppID), q) {
			out = append(out, ag)
		}
	}
	return out
}

func diskSafetyColors(p uikit.Palette, s disklens.SafetyLevel, isLeftover bool) (ui.Color, ui.Color) {
	if isLeftover {
		return p.WarningSoft, p.Warning
	}
	switch s {
	case disklens.SafetySafe:
		return p.SuccessSoft, p.Success
	case disklens.SafetyReauth:
		return p.CyanSoft, p.Cyan
	case disklens.SafetyCaution:
		return p.WarningSoft, p.Warning
	case disklens.SafetySystem:
		return p.DangerSoft, p.Danger
	default:
		return p.SurfaceSub, p.TextSecondary
	}
}

func diskSafetyLabel(s disklens.SafetyLevel) string {
	switch s {
	case disklens.SafetySafe:
		return i18n.T("t_disk_safety_safe")
	case disklens.SafetyReauth:
		return i18n.T("t_disk_safety_reauth")
	case disklens.SafetyCaution:
		return i18n.T("t_disk_safety_caution")
	case disklens.SafetySystem:
		return i18n.T("t_disk_safety_system")
	default:
		return "-"
	}
}

func diskRoleLabel(r disklens.FolderRole) string {
	switch r {
	case disklens.RoleCache:
		return i18n.T("t_disk_role_cache")
	case disklens.RoleLogs:
		return i18n.T("t_disk_role_logs")
	case disklens.RoleTemp:
		return i18n.T("t_disk_role_temp")
	case disklens.RoleBuild:
		return i18n.T("t_disk_role_build")
	case disklens.RoleModels:
		return i18n.T("t_disk_role_models")
	case disklens.RoleUserData:
		return i18n.T("t_disk_role_user_data")
	case disklens.RoleProgram:
		return i18n.T("t_disk_role_program")
	case disklens.RoleSystem:
		return i18n.T("t_disk_role_system")
	case disklens.RoleBackup:
		return i18n.T("t_disk_role_backup")
	case disklens.RoleVHDX:
		return i18n.T("t_disk_role_vhdx")
	default:
		return i18n.T("t_disk_role_other")
	}
}

func diskSourceLabel(src string) string {
	switch src {
	case "builtin":
		return i18n.T("t_disk_source_builtin")
	case "online":
		return i18n.T("t_disk_source_online")
	case "user":
		return i18n.T("t_disk_source_user")
	case "agent":
		return i18n.T("t_disk_source_agent")
	case "local_app":
		return i18n.T("t_disk_source_local_app")
	default:
		return i18n.T("t_disk_source_heuristic")
	}
}
