package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo/ui"
)

// renderDiskSidebar 渲染左侧垂直盘符、WSL 发行版与自定义目录导航菜单。
func (m *Module) renderDiskSidebar(c *ui.Context, p uikit.Palette) {
	var winDrives, wslTargets, customDirs []disklens.ScanTarget
	for _, t := range m.diskWS.Targets {
		switch t.Kind {
		case disklens.TargetWSL:
			wslTargets = append(wslTargets, t)
		case disklens.TargetFolder:
			customDirs = append(customDirs, t)
		default:
			winDrives = append(winDrives, t)
		}
	}

	ui.Column(c).Width(198).Shrink(0).FillHeight().Radius(10).Clip().
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 2, 0, p.ShadowCard).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 8).Background(p.SurfaceSub).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			btn := ui.ButtonBase(c.Key("disk-pick-folder")).FillWidth().Height(29).Padding(0, 9).Radius(p.ControlRadius).
				Center().Gap(6).Cursor(ui.CursorPointer).Label(i18n.T("t_disk_btn_scan_folder"))
			if btn.Hovered() {
				btn.Background(p.AccentSoft).Border(1, p.Accent)
			} else {
				btn.Background(p.Card).Border(1, p.BorderStrong)
			}
			btn.Children(func() {
				ui.Icon(c, uikit.IconFolderPlus).Size(13, 13).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_disk_btn_scan_folder")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
			})
			if btn.Clicked() {
				m.PickFolderAndScan()
			}
		})

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 8).Gap(10).Children(func() {
				if len(winDrives) > 0 {
					m.renderDiskSidebarGroup(c, p, i18n.T("t_disk_sidebar_win_drives"), winDrives)
				}
				if len(wslTargets) > 0 {
					m.renderDiskSidebarGroup(c, p, i18n.T("t_disk_sidebar_wsl_distros"), wslTargets)
				}
				if len(customDirs) > 0 {
					m.renderDiskSidebarGroup(c, p, i18n.T("t_disk_sidebar_custom_dirs"), customDirs)
				}
			})
		})
	})
}

func (m *Module) renderDiskSidebarGroup(c *ui.Context, p uikit.Palette, title string, items []disklens.ScanTarget) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, title).Padding(0, 4).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
		for _, tgt := range items {
			t := tgt
			active := m.diskWS.SelectedTargetID == t.ID
			cachedTree := m.diskWS.AnalyzedTrees[t.ID]
			analyzed := cachedTree != nil

			btn := ui.ButtonBase(c.Key("dside-"+t.ID)).FillWidth().Padding(7, 8).Radius(8).
				Cursor(ui.CursorPointer).Label(t.Label)
			if active {
				btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
			} else if btn.Hovered() {
				btn.Background(p.CardHover).Border(1, p.Border)
			} else {
				btn.Background(ui.Transparent).Border(1, ui.Transparent)
			}
			btn.Children(func() {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						iconCol := p.TextSecondary
						if active {
							iconCol = p.Accent
						} else if t.Kind == disklens.TargetWSL {
							iconCol = p.Cyan
						}
						if t.Kind == disklens.TargetFolder {
							ui.Icon(c, uikit.IconFolder).Size(14, 14).TextColor(iconCol).Shrink(0)
						} else {
							uikit.RenderOSIcon(c, p, t.OSFamily, 14, iconCol)
						}
						ui.Text(c, t.Label).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
						if analyzed {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_disk_sidebar_analyzed"))
						} else if t.FileSystem != "" {
							ui.Text(c, t.FileSystem).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Shrink(0).SingleLine()
						}
					})

					if t.TotalBytes > 0 {
						ratio := float32(0)
						if t.UsedBytes > 0 {
							ratio = float32(float64(t.UsedBytes) / float64(t.TotalBytes))
							if ratio > 1 {
								ratio = 1
							}
						}
						freeBytes := t.FreeBytes
						if freeBytes <= 0 && t.TotalBytes > t.UsedBytes {
							freeBytes = t.TotalBytes - t.UsedBytes
						}
						barCol := p.Accent
						freeCol := p.TextSecondary
						if ratio > 0.90 || (t.Kind == disklens.TargetDrive && freeBytes < 10<<30) {
							barCol = p.Danger
							freeCol = p.Danger
						} else if ratio > 0.80 || (t.Kind == disklens.TargetDrive && freeBytes < 25<<30) {
							barCol = p.Warning
							freeCol = p.Warning
						}
						ui.Column(c).FillWidth().Gap(2).Children(func() {
							ui.Box(c).FillWidth().Height(3.5).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
								ui.Box(c).WidthPercent(ratio * 100).Height(3.5).Radius(99).Background(barCol)
							})
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
								ui.Text(c, i18n.Tf("t_disk_sidebar_free", i18n.Args{"free": disklens.FormatBytes(freeBytes)})).
									FontSize(p.FS(10)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(freeCol).SingleLine().Grow(1)
								ui.Text(c, "/ "+disklens.FormatBytes(t.TotalBytes)).
									FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).Shrink(0).SingleLine()
							})
						})
					} else if t.VHDXPhysical > 0 {
						ui.Text(c, "VHDX "+disklens.FormatBytes(t.VHDXPhysical)).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight).SingleLine()
					} else if t.Kind == disklens.TargetFolder {
						ui.Text(c, t.Path).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					}
				})
			})
			if btn.Clicked() {
				m.selectDiskSidebarTarget(t)
			}
		}
	})
}

// renderDiskBrowseWorkspace 渲染未分析状态下的实时普通文件管理界面。
func (m *Module) renderDiskBrowseWorkspace(c *ui.Context, p uikit.Palette, target disklens.ScanTarget) {
	if m.diskWS.BrowseTarget.ID != target.ID || m.diskWS.BrowsePath == "" {
		m.openDiskBrowseDir(target, target.Path)
	}
	visible := m.filteredDiskBrowseEntries()

	ui.Column(c).Grow(1).MinHeight(0).Radius(10).Clip().Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).FillWidth().Padding(6, 12).Gap(6).AlignItems(ui.Center).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			if parent, ok := disklens.ParentDirPath(target, m.diskWS.BrowsePath); ok {
				if uikit.RenderPillButton(c, p, "dbrowse-up", uikit.IconArrowUp, i18n.T("t_disk_btn_parent_dir"), false) {
					m.openDiskBrowseDir(target, parent)
				}
			}

			crumbs := disklens.BrowseBreadcrumbs(target, m.diskWS.BrowsePath)
			ui.Row(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Direction(ui.LeftToRight).Clip().Children(func() {
				for i, cr := range crumbs {
					if i > 0 {
						ui.Text(c, ">").FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					}
					item := cr
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("dbcrumb-%d-%s", i, item.FullPath))).Padding(2, 6).Radius(5).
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
						m.openDiskBrowseDir(target, item.FullPath)
					}
				}
			})

			if uikit.RenderPillButton(c, p, "dbrowse-newdir", uikit.IconFolderPlus, i18n.T("t_disk_browse_btn_new_folder"), false) {
				m.OpenNewFolderModal()
			}
			if uikit.RenderPillButton(c, p, "dbrowse-ref", uikit.IconRefresh, i18n.T("t_disk_action_refresh_dir"), false) {
				m.refreshDiskBrowseDir()
			}
			if uikit.RenderPillButton(c, p, "dbrowse-analyze-cur", uikit.IconBolt, i18n.T("t_disk_browse_btn_analyze_dir"), false) {
				m.AnalyzeFolder(target, m.diskWS.BrowsePath)
			}
		})

		m.renderDiskBrowseHeader(c, p, visible)

		if m.diskWS.BrowseLoading {
			ui.Column(c).Grow(1).Center().Padding(24).Gap(6).Children(func() {
				ui.Icon(c, uikit.IconRefresh).Size(20, 20).TextColor(p.Accent)
				ui.Text(c, i18n.Tf("t_disk_scanning_title", i18n.Args{"target": m.diskWS.BrowsePath})).FontSize(p.FS(12)).TextColor(p.TextSecondary)
			})
		} else if m.diskWS.BrowseErr != "" {
			ui.Column(c).Grow(1).Center().Padding(24).Gap(8).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(22, 22).TextColor(p.Danger)
				ui.Text(c, m.diskWS.BrowseErr).FontSize(p.FS(12)).TextColor(p.Danger)
			})
		} else if len(visible) == 0 {
			ui.Column(c).Grow(1).Center().Padding(24).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_disk_browse_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
			})
		} else {
			m.diskWS.BrowseListState.Key = func(i int) any { return visible[i].FullPath }
			ui.List(c, &m.diskWS.BrowseListState, len(visible), func(i int) {
				m.renderDiskBrowseRow(c, p, target, visible[i], visible)
			}).Grow(1).MinHeight(0)
		}
	})

	sum := m.diskBrowseSelection()
	if len(sum.All) > 1 {
		m.renderDiskBrowseBatchBar(c, p, target, sum)
	} else if len(sum.All) == 1 {
		m.renderDiskBrowseInspectorBar(c, p, target, sum.All[0])
	}
}

func (m *Module) renderDiskBrowseHeader(c *ui.Context, p uikit.Palette, visible []disklens.BrowseEntry) {
	allSel := m.isAllVisibleDiskBrowseSelected(visible)
	ui.Row(c).FillWidth().Height(30).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.Rail).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		if renderDiskCheckbox(c, p, "dbhdr-selall", allSel, i18n.T("t_disk_menu_select_all")) {
			m.toggleDiskBrowseSelectAll(visible)
		}
		m.renderDiskBrowseSortCell(c, p, "bhdr-name", i18n.T("t_disk_col_name"), disklens.SortByName, 0, true)
		m.renderDiskBrowseSortCell(c, p, "bhdr-size", i18n.T("t_disk_col_alloc"), disklens.SortByAlloc, 96, false)
		ui.Box(c).Width(94).Shrink(0).Children(func() {
			ui.Text(c, i18n.T("t_disk_col_safety")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
		})
		m.renderDiskBrowseSortCell(c, p, "bhdr-mtime", i18n.T("t_disk_col_mtime"), disklens.SortByModTime, 92, false)
	})
}

func (m *Module) renderDiskBrowseSortCell(c *ui.Context, p uikit.Palette, key, label string, col disklens.SortColumn, width float32, grow bool) {
	active := m.diskWS.BrowseSortCol == col
	arrow := ""
	if active {
		if m.diskWS.BrowseSortAsc {
			arrow = " ▲"
		} else {
			arrow = " ▼"
		}
	}
	btn := ui.ButtonBase(c.Key(key)).Height(26).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(label)
	if grow {
		btn.Grow(1).MinWidth(200)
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
		m.toggleDiskBrowseSort(col)
	}
}

func (m *Module) renderDiskBrowseRow(c *ui.Context, p uikit.Palette, target disklens.ScanTarget, entry disklens.BrowseEntry, visible []disklens.BrowseEntry) {
	selected := m.isDiskBrowseSelected(entry.FullPath)
	childClicked := false

	rBtn := ui.ButtonBase(c.Key("dbrow-"+entry.FullPath)).FillWidth().Height(34).Padding(0, 12).
		AlignItems(ui.Center).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider.Alpha(0.55)).
		Cursor(ui.CursorPointer).Label(entry.Name)
	if selected {
		rBtn.Background(p.AccentSoft)
	} else if rBtn.Hovered() {
		rBtn.Background(p.CardHover)
	}

	rBtn.Children(func() {
		if renderDiskCheckbox(c, p, "dbchk-"+entry.FullPath, selected, entry.Name) {
			childClicked = true
			m.toggleDiskBrowseSelection(entry.FullPath)
		}

		ui.Row(c).Grow(1).MinWidth(200).AlignItems(ui.Center).Gap(7).Clip().Children(func() {
			m.renderDiskEntryIcon(c, p, entry.Attr, entry.IsDir, 19)
			nameWeight := 500
			if entry.IsDir {
				nameWeight = 600
			}
			nameCol := p.Text
			if entry.Flags&disklens.FlagHidden != 0 {
				nameCol = p.TextSecondary
			}
			ui.Text(c, entry.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(nameWeight)).TextColor(nameCol).Direction(ui.LeftToRight).SingleLine().Shrink(1)

			if entry.Attr != nil {
				appLabel := entry.Attr.LocalizedName(m.effectiveLocale())
				roleLabel := diskRoleLabel(entry.Attr.Role)
				pillText := appLabel
				if roleLabel != "" && !strings.EqualFold(appLabel, roleLabel) {
					pillText = appLabel + " · " + roleLabel
				}
				bg, fg := diskSafetyColors(p, entry.Attr.Safety, entry.Attr.IsLeftover)
				uikit.RenderBadge(c, p, bg, fg, uikit.TruncateText(pillText, 26))
				if entry.Attr.IsLeftover {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
				}
			}
		})

		ui.Box(c).Width(96).Shrink(0).Children(func() {
			if entry.IsDir {
				ui.Text(c, i18n.T("t_disk_browse_dir_unmeasured")).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
			} else {
				sz := entry.AllocSize
				szCol := p.Text
				if sz >= 1<<30 {
					szCol = p.Warning
				}
				ui.Text(c, disklens.FormatBytes(sz)).FontSize(p.FS(12)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(szCol).Direction(ui.LeftToRight).SingleLine()
			}
		})

		ui.Box(c).Width(94).Shrink(0).Children(func() {
			if entry.Attr != nil && entry.Attr.Safety != "" {
				bg, fg := diskSafetyColors(p, entry.Attr.Safety, false)
				uikit.RenderBadge(c, p, bg, fg, diskSafetyLabel(entry.Attr.Safety))
			} else {
				ui.Text(c, "-").FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
			}
		})

		ui.Box(c).Width(92).Shrink(0).Children(func() {
			ui.Text(c, m.formatShortTime(entry.ModTime*1000)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
		})
	})

	if m.shouldUseNativeWinShellMenu(target) {
		if rBtn.RightClicked() {
			extended := rBtn.ClickModifiers()&ui.Shift != 0
			m.triggerDiskBrowseNativeShellMenu(target, entry, extended)
		}
	} else {
		if rBtn.RightClicked() {
			m.ensureDiskBrowseSelectedForContextMenu(entry.FullPath)
		}
		rBtn.ContextMenu(func(menu *ui.Menu) {
			m.buildDiskBrowseContextMenu(menu, target, entry, visible)
		})
	}

	if !childClicked {
		if rBtn.DoubleClicked() {
			if entry.IsDir {
				m.openDiskBrowseDir(target, entry.FullPath)
			} else if !m.isDemo() {
				m.openDiskItemDefault(target, entry.FullPath)
			}
		} else if rBtn.Clicked() {
			m.selectDiskBrowseRowWithModifiers(entry.FullPath, rBtn.ClickModifiers(), visible)
		}
	}
}

func (m *Module) buildDiskBrowseContextMenu(menu *ui.Menu, target disklens.ScanTarget, entry disklens.BrowseEntry, visible []disklens.BrowseEntry) {
	if !m.isDiskBrowseSelected(entry.FullPath) {
		m.selectSingleDiskBrowseEntry(entry.FullPath)
	}
	sum := m.diskBrowseSelection()
	isWSL := target.Kind == disklens.TargetWSL

	if len(sum.All) > 1 {
		menu.Item(i18n.Tf("t_disk_multi_selected_summary", i18n.Args{
			"count": len(sum.All),
			"size":  disklens.FormatBytes(sum.TotalBytes),
		})).Disabled(true)
		menu.Separator()
		if menu.Item(i18n.T("t_disk_multi_btn_copy_paths")).Chosen() {
			m.copySelectedDiskBrowsePaths()
		}
		if menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).Chosen() {
			m.toggleDiskBrowseSelectAll(visible)
		}
		if menu.Item(i18n.T("t_disk_multi_btn_clear")).Shortcut(0, ui.KeyEscape).Chosen() {
			m.clearDiskBrowseSelection()
		}
		if !m.isDemo() && !m.disableDesktop() {
			menu.Separator()
			if menu.Item(i18n.T("t_disk_menu_win_shell")).Chosen() {
				m.triggerDiskBrowseNativeShellMenu(target, entry, false)
			}
		}
		menu.Separator()
		noDel := len(sum.Deletable) == 0
		if !isWSL {
			if menu.Item(i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)})).
				Disabled(noDel).Shortcut(0, ui.KeyDelete).Chosen() {
				m.OpenBrowseDeleteModal(sum.All, false)
			}
		}
		if menu.Item(i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)})).
			Danger().Disabled(noDel).Shortcut(ui.Shift, ui.KeyDelete).Chosen() {
			m.OpenBrowseDeleteModal(sum.All, true)
		}
		return
	}

	protected := disklens.CheckDeletePathSafety(target, entry.FullPath, entry.Attr) != nil
	if entry.IsDir {
		if menu.Item(i18n.T("t_disk_action_enter")).Chosen() {
			m.openDiskBrowseDir(target, entry.FullPath)
		}
		if menu.Item(i18n.T("t_disk_browse_btn_analyze_dir")).Chosen() {
			m.AnalyzeFolder(target, entry.FullPath)
		}
	} else {
		if menu.Item(i18n.T("t_disk_browse_btn_open")).Disabled(m.isDemo()).Chosen() {
			m.openDiskItemDefault(target, entry.FullPath)
		}
	}
	menu.Separator()
	if menu.Item(i18n.T("t_disk_action_reveal")).Chosen() {
		m.revealDiskItem(target, entry.FullPath, entry.IsDir)
	}
	if menu.Item(i18n.T("t_disk_action_terminal")).Chosen() {
		m.openDiskPathInTerminal(target, entry.FullPath, entry.Name, entry.IsDir)
	}
	if menu.Item(i18n.T("t_disk_action_copy_path")).Chosen() {
		m.copyText(i18n.T("t_disk_action_copy_path"), entry.FullPath)
	}
	if menu.Item(i18n.T("t_disk_action_tag")).Chosen() {
		m.OpenTagModalForPath(target, entry.FullPath, entry.Name, entry.Attr)
	}
	if menu.Item(i18n.T("t_disk_browse_btn_rename")).Disabled(protected).Shortcut(0, ui.KeyF2).Chosen() {
		m.OpenRenameModal(target, entry.FullPath, entry.Name, true, 0)
	}
	if !m.isDemo() && !m.disableDesktop() {
		menu.Separator()
		if menu.Item(i18n.T("t_disk_menu_win_shell")).Chosen() {
			m.triggerDiskBrowseNativeShellMenu(target, entry, false)
		}
	}
	menu.Separator()
	if menu.Item(i18n.T("t_disk_browse_btn_new_folder")).Chosen() {
		m.OpenNewFolderModal()
	}
	if menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).Chosen() {
		m.toggleDiskBrowseSelectAll(visible)
	}
	menu.Separator()
	if !isWSL {
		if menu.Item(i18n.T("t_disk_action_recycle")).Disabled(protected).Shortcut(0, ui.KeyDelete).Chosen() {
			m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, false)
		}
	}
	if menu.Item(i18n.T("t_disk_action_delete_perm")).Danger().Disabled(protected).Shortcut(ui.Shift, ui.KeyDelete).Chosen() {
		m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, true)
	}
}

func (m *Module) renderDiskBrowseBatchBar(c *ui.Context, p uikit.Palette, target disklens.ScanTarget, sum diskBrowseSelectionSummary) {
	isWSL := target.Kind == disklens.TargetWSL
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

		if uikit.RenderPillButton(c, p, "dbbatch-copy", uikit.IconCopy, i18n.T("t_disk_multi_btn_copy_paths"), false) {
			m.copySelectedDiskBrowsePaths()
		}
		if uikit.RenderPillButton(c, p, "dbbatch-clear", uikit.IconClose, i18n.T("t_disk_multi_btn_clear"), false) {
			m.clearDiskBrowseSelection()
		}
		if len(sum.Deletable) > 0 {
			if !isWSL {
				if uikit.RenderPillButton(c, p, "dbbatch-rec", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)}), false) {
					m.OpenBrowseDeleteModal(sum.All, false)
				}
			}
			if uikit.RenderDangerAction(c, p, "dbbatch-perm", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)})) {
				m.OpenBrowseDeleteModal(sum.All, true)
			}
		} else {
			ui.Row(c).Padding(4, 10).Radius(p.ControlRadius).Gap(5).AlignItems(ui.Center).Background(p.DangerSoft).Children(func() {
				ui.Icon(c, uikit.IconShield).Size(13, 13).TextColor(p.Danger).Shrink(0)
				ui.Text(c, i18n.T("t_disk_protected_hint")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Danger).SingleLine()
			})
		}
	})
}

func (m *Module) renderDiskBrowseInspectorBar(c *ui.Context, p uikit.Palette, target disklens.ScanTarget, entry disklens.BrowseEntry) {
	protected := disklens.CheckDeletePathSafety(target, entry.FullPath, entry.Attr) != nil
	isWSL := target.Kind == disklens.TargetWSL

	ui.Column(c).Selectable().FillWidth().Padding(7, 12).Gap(6).Radius(10).
		Background(p.Card).Border(1, p.BorderStrong).Shadow(0, 1, 2, 0, p.ShadowCard).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			m.renderDiskEntryIcon(c, p, entry.Attr, entry.IsDir, 20)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, entry.FullPath).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine().Shrink(1)
					if entry.Attr != nil {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, diskSourceLabel(entry.Attr.Source))
					}
				})
				note := i18n.T("t_disk_no_note_hint")
				if entry.Attr != nil && entry.Attr.LocalizedNote(m.effectiveLocale()) != "" {
					note = entry.Attr.LocalizedNote(m.effectiveLocale())
				}
				ui.Text(c, note).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			})
		})

		ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
			if entry.IsDir {
				if uikit.RenderPillButton(c, p, "dbinsp-analyze", uikit.IconBolt, i18n.T("t_disk_browse_btn_analyze_dir"), false) {
					m.AnalyzeFolder(target, entry.FullPath)
				}
			} else if !m.isDemo() {
				if uikit.RenderPillButton(c, p, "dbinsp-open", uikit.IconExternalLink, i18n.T("t_disk_browse_btn_open"), false) {
					m.openDiskItemDefault(target, entry.FullPath)
				}
			}
			if uikit.RenderPillButton(c, p, "dbinsp-reveal", uikit.IconExternalLink, i18n.T("t_disk_action_reveal"), false) {
				m.revealDiskItem(target, entry.FullPath, entry.IsDir)
			}
			if uikit.RenderPillButton(c, p, "dbinsp-term", uikit.IconTerminal, i18n.T("t_disk_action_terminal"), false) {
				m.openDiskPathInTerminal(target, entry.FullPath, entry.Name, entry.IsDir)
			}
			if uikit.RenderPillButton(c, p, "dbinsp-tag", uikit.IconTag, i18n.T("t_disk_action_tag"), false) {
				m.OpenTagModalForPath(target, entry.FullPath, entry.Name, entry.Attr)
			}
			if !protected {
				if uikit.RenderPillButton(c, p, "dbinsp-ren", uikit.IconEdit, i18n.T("t_disk_browse_btn_rename"), false) {
					m.OpenRenameModal(target, entry.FullPath, entry.Name, true, 0)
				}
			}
			if uikit.RenderPillButton(c, p, "dbinsp-copy", uikit.IconCopy, i18n.T("t_disk_action_copy_path"), false) {
				m.copyText(i18n.T("t_disk_action_copy_path"), entry.FullPath)
			}

			ui.Spacer(c)

			if protected {
				ui.Row(c).Padding(3, 9).Radius(p.ControlRadius).Gap(5).AlignItems(ui.Center).Background(p.DangerSoft).Children(func() {
					ui.Icon(c, uikit.IconShield).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
					ui.Text(c, i18n.T("t_disk_protected_hint")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Danger).SingleLine()
				})
			} else {
				if !isWSL {
					if uikit.RenderPillButton(c, p, "dbinsp-rec", uikit.IconTrash, i18n.T("t_disk_action_recycle"), false) {
						m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, false)
					}
				}
				if uikit.RenderDangerAction(c, p, "dbinsp-perm", uikit.IconTrash, i18n.T("t_disk_action_delete_perm")) {
					m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, true)
				}
			}
		})
	})
}
