package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderDiskSidebar 渲染左侧垂直盘符、WSL 发行版与自定义目录导航菜单（外框与 ScrollView 常驻不重建）。
func (m *Module) renderDiskSidebar(p uikit.Palette) {
	ui.Column().Style(s.Width(198), s.NoShrink(true), s.Height(s.Fill), s.Radius(10), s.Overflow(s.Clip), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.DynamicOn(func() string {
			m.sidebarRev.Track()
			return m.effectiveLocale()
		}, func(_ string) {
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 8), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				btn := ui.ButtonBase().Key("disk-pick-folder").Style(
					s.Width(s.Fill),
					s.Height(29),
					s.Padding(0, 9),
					s.Radius(p.ControlRadius),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Gap(6),
					s.Cursor(s.CursorPointer),
					s.Background(p.Card),
					s.BorderWidth(1),
					s.BorderColor(p.BorderStrong),
					s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.Accent)),
				).Label(i18n.T("t_disk_btn_scan_folder"))
				btn.Children(func() {
					ui.Icon(uikit.IconFolderPlus).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_disk_btn_scan_folder")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
				})
				btn.OnClick(uikit.Action(func() {
					m.PickFolderAndScan()
				}))
			})
		})

		type diskSidebarKey struct {
			targetsSeq    uint64
			targetsCount  int
			selectedID    string
			analyzedCount int
			capSig        uint64
			locale        string
		}
		ui.ScrollView().Key("disk-sidebar-scroll").Style(s.Grow(1), s.MinHeight(0)).TrackScroll(m.diskWS.SidebarScroll).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 8), s.Gap(10)).Children(func() {
				ui.DynamicOn(func() diskSidebarKey {
					m.sidebarRev.Track()
					var capSig uint64
					for i, t := range m.diskWS.Targets {
						capSig ^= uint64(i+1)*1315423911 ^ uint64(t.FreeBytes) ^ (uint64(t.UsedBytes) << 1) ^ (uint64(t.VHDXPhysical) << 2)
					}
					return diskSidebarKey{
						targetsSeq:    m.diskWS.TargetsSeq,
						targetsCount:  len(m.diskWS.Targets),
						selectedID:    m.diskWS.SelectedTargetID,
						analyzedCount: len(m.diskWS.AnalyzedTrees),
						capSig:        capSig,
						locale:        m.effectiveLocale(),
					}
				}, func(_ diskSidebarKey) {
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
					ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						if len(winDrives) > 0 {
							m.renderDiskSidebarGroup(p, i18n.T("t_disk_sidebar_win_drives"), winDrives)
						}
						if len(wslTargets) > 0 {
							m.renderDiskSidebarGroup(p, i18n.T("t_disk_sidebar_wsl_distros"), wslTargets)
						}
						if len(customDirs) > 0 {
							m.renderDiskSidebarGroup(p, i18n.T("t_disk_sidebar_custom_dirs"), customDirs)
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskSidebarGroup(p uikit.Palette, title string, items []disklens.ScanTarget) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {

		ui.Text(title).Style(s.Padding(0, 4), s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
		for _, tgt := range items {
			t := tgt
			active := m.diskWS.SelectedTargetID == t.ID
			cachedTree := m.diskWS.AnalyzedTrees[t.ID]
			analyzed := cachedTree != nil

			var btnState s.Attr
			if active {
				btnState = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder))
			} else {
				btnState = s.Of(
					s.Background(s.Transparent),
					s.BorderWidth(1),
					s.BorderColor(s.Transparent),
					s.Hover(s.Background(p.CardHover), s.BorderColor(p.Border)),
				)
			}
			btn := ui.ButtonBase().Key("dside-"+t.ID).Style(s.Width(s.Fill), s.Padding(7, 8), s.Radius(8), s.Cursor(s.CursorPointer), btnState).Label(t.Label)
			btn.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						iconCol := p.TextSecondary
						if active {
							iconCol = p.Accent
						} else if t.Kind == disklens.TargetWSL {
							iconCol = p.Cyan
						}
						if t.Kind == disklens.TargetFolder {

							ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(14, 14), s.TextColor(iconCol), s.NoShrink(true))
						} else {
							uikit.RenderOSIcon(p, t.OSFamily, 14, iconCol)
						}

						ui.Text(t.Label).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))

						if analyzed {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_disk_sidebar_analyzed"))
						} else if t.FileSystem != "" {

							ui.Text(t.FileSystem).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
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
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {

							ui.Box().Style(s.Width(s.Fill), s.Height(3.5), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {

								ui.Box().Style(s.Width(s.Percent(ratio*100)), s.Height(3.5), s.Radius(99), s.Background(barCol))
							})
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {

								ui.Text(i18n.Tf("t_disk_sidebar_free", i18n.Args{"free": disklens.FormatBytes(freeBytes)})).
									Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(freeCol), s.SingleLine(true), s.Grow(1))

								ui.Text("/ "+disklens.FormatBytes(t.TotalBytes)).
									Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true)).Direction(ui.LeftToRight)
							})
						})
					} else if t.VHDXPhysical > 0 {

						ui.Text("VHDX "+disklens.FormatBytes(t.VHDXPhysical)).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.Cyan), s.SingleLine(true)).Direction(ui.LeftToRight)
					} else if t.Kind == disklens.TargetFolder {

						ui.Text(t.Path).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
					}
				})
			})
			btn.OnClick(uikit.Action(func() {
				m.selectDiskSidebarTarget(t)
				m.bumpAllScoped()
				uikit.BumpChrome()
			}))
		}
	})
}

// renderDiskBrowseWorkspace 渲染未分析状态下的实时普通文件管理界面。
func (m *Module) renderDiskBrowseWorkspace(p uikit.Palette) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(6)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Radius(10), s.Overflow(s.Clip), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
			// 顶部面包屑与目录操作条
			type browseBarKey struct {
				targetID   string
				browsePath string
				locale     string
			}
			ui.DynamicOn(func() browseBarKey {
				m.contentRev.Track()
				m.sidebarRev.Track()
				tgt, _ := m.selectedDiskTarget()
				return browseBarKey{
					targetID:   tgt.ID,
					browsePath: m.diskWS.BrowsePath,
					locale:     m.effectiveLocale(),
				}
			}, func(_ browseBarKey) {
				target, ok := m.selectedDiskTarget()
				if !ok {
					return
				}
				if m.diskWS.BrowseTarget.ID != target.ID || m.diskWS.BrowsePath == "" {
					m.openDiskBrowseDir(target, target.Path)
				}
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 12), s.Gap(6), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
					if parent, hasParent := disklens.ParentDirPath(target, m.diskWS.BrowsePath); hasParent {
						uikit.RenderPillButton(p, "dbrowse-up", uikit.IconArrowUp, i18n.T("t_disk_btn_parent_dir"), false, func() {
							m.openDiskBrowseDir(target, parent)
							m.contentRev.Bump()
						})
					}

					crumbs := disklens.BrowseBreadcrumbs(target, m.diskWS.BrowsePath)
					ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(3), s.Align(s.Center), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
						for i, cr := range crumbs {
							if i > 0 {
								ui.Text(">").Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
							}
							item := cr
							btn := ui.ButtonBase().Key(fmt.Sprintf("dbcrumb-%d-%s", i, item.FullPath)).Style(
								s.Padding(2, 6),
								s.Radius(5),
								s.Cursor(s.CursorPointer),
								s.NoShrink(true),
								s.Hover(s.Background(p.Card)),
							).Label(item.Name)
							btn.Children(func() {
								col := p.TextSecondary
								if i == len(crumbs)-1 {
									col = p.Text
								}
								ui.Text(item.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(col), s.SingleLine(true))
							})
							btn.OnClick(uikit.Action(func() {
								m.openDiskBrowseDir(target, item.FullPath)
								m.contentRev.Bump()
							}))
						}
					})

					uikit.RenderPillButton(p, "dbrowse-newdir", uikit.IconFolderPlus, i18n.T("t_disk_browse_btn_new_folder"), false, func() {
						m.OpenNewFolderModal()
						m.modalRev.Bump()
					})

					uikit.RenderPillButton(p, "dbrowse-ref", uikit.IconRefresh, i18n.T("t_disk_action_refresh_dir"), false, func() {
						m.refreshDiskBrowseDir()
						m.contentRev.Bump()
					})

					uikit.RenderPillButton(p, "dbrowse-analyze-cur", uikit.IconBolt, i18n.T("t_disk_browse_btn_analyze_dir"), false, func() {
						m.AnalyzeFolder(target, m.diskWS.BrowsePath)
						m.bumpAllScoped()
						uikit.BumpChrome()
					})
				})
			})

			// 文件列表区（行选中不重建 ui.List，滚动位置由 TrackScroll 保持）
			type browseListKey struct {
				targetID   string
				browsePath string
				browseSeq  uint64
				loading    bool
				errText    string
				sortCol    disklens.SortColumn
				sortAsc    bool
				entryCount int
				firstPath  string
				query      string
				locale     string
			}
			ui.DynamicOn(func() browseListKey {
				m.contentRev.Track()
				m.sidebarRev.Track()
				uikit.TrackQuery()
				tgt, _ := m.selectedDiskTarget()
				firstPath := ""
				if len(m.diskWS.BrowseEntries) > 0 {
					firstPath = m.diskWS.BrowseEntries[0].FullPath
				}
				return browseListKey{
					targetID:   tgt.ID,
					browsePath: m.diskWS.BrowsePath,
					browseSeq:  m.diskWS.BrowseSeq,
					loading:    m.diskWS.BrowseLoading,
					errText:    m.diskWS.BrowseErr,
					sortCol:    m.diskWS.BrowseSortCol,
					sortAsc:    m.diskWS.BrowseSortAsc,
					entryCount: len(m.diskWS.BrowseEntries),
					firstPath:  firstPath,
					query:      m.activeQuery(),
					locale:     m.effectiveLocale(),
				}
			}, func(bk browseListKey) {
				target, ok := m.selectedDiskTarget()
				if !ok {
					return
				}
				if m.diskWS.BrowseTarget.ID != target.ID || m.diskWS.BrowsePath == "" {
					m.openDiskBrowseDir(target, target.Path)
				}
				visible := m.filteredDiskBrowseEntries()

				ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					m.renderDiskBrowseHeader(p, visible)

					if bk.loading {
						ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(6)).Children(func() {
							ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(20, 20), s.TextColor(p.Accent))
							ui.Text(i18n.Tf("t_disk_scanning_title", i18n.Args{"target": m.diskWS.BrowsePath})).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
						})
					} else if bk.errText != "" {
						ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(22, 22), s.TextColor(p.Danger))
							ui.Text(bk.errText).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
						})
					} else if len(visible) == 0 {
						ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(6)).Children(func() {
							ui.Text(i18n.T("t_disk_browse_empty")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
						})
					} else {
						ui.List(visible, func(entry disklens.BrowseEntry) string { return entry.FullPath }, func(entry disklens.BrowseEntry, _ ui.ListRow) {
							m.renderDiskBrowseRow(p, target, entry, visible)
						}).RowHeight(34).Style(s.Grow(1), s.MinHeight(0)).TrackScroll(m.diskWS.BrowseScroll)
					}
				})
			})
		})

		// 底部文件管理批量条 / 属性检视条
		type browseFooterKey struct {
			targetID   string
			selCount   int
			activePath string
			entryCount int
			recycleSeq uint64
			locale     string
		}
		ui.DynamicOn(func() browseFooterKey {
			m.contentRev.Track()
			tgt, _ := m.selectedDiskTarget()
			return browseFooterKey{
				targetID:   tgt.ID,
				selCount:   len(m.diskWS.BrowseSelected),
				activePath: m.diskWS.BrowseActivePath,
				entryCount: len(m.diskWS.BrowseEntries),
				recycleSeq: m.diskWS.recycleMetaSeq,
				locale:     m.effectiveLocale(),
			}
		}, func(_ browseFooterKey) {
			target, ok := m.selectedDiskTarget()
			if !ok {
				return
			}
			sum := m.diskBrowseSelection()
			if len(sum.All) > 1 {
				m.renderDiskBrowseBatchBar(p, target, sum)
			} else if len(sum.All) == 1 {
				m.renderDiskBrowseInspectorBar(p, target, sum.All[0])
			}
		})
	})
}

func (m *Module) renderDiskBrowseHeader(p uikit.Palette, visible []disklens.BrowseEntry) {
	ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 12), s.Gap(8), s.Align(s.Center), s.Background(p.Rail), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		renderDiskCheckboxReactive(p, "dbhdr-selall", func() bool {
			m.contentRev.Track()
			return m.isAllVisibleDiskBrowseSelected(visible)
		}, i18n.T("t_disk_menu_select_all"), func() {
			m.toggleDiskBrowseSelectAll(visible)
			m.contentRev.Bump()
		})
		m.renderDiskBrowseSortCell(p, "bhdr-name", i18n.T("t_disk_col_name"), disklens.SortByName, 0, true)
		m.renderDiskBrowseSortCell(p, "bhdr-size", i18n.T("t_disk_col_alloc"), disklens.SortByAlloc, 96, false)
		ui.Box().Style(s.Width(94), s.NoShrink(true)).Children(func() {
			ui.Text(i18n.T("t_disk_col_safety")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
		m.renderDiskBrowseSortCell(p, "bhdr-mtime", i18n.T("t_disk_col_mtime"), disklens.SortByModTime, 92, false)
	})
}

func (m *Module) renderDiskBrowseSortCell(p uikit.Palette, key, label string, col disklens.SortColumn, width float32, grow bool) {
	active := m.diskWS.BrowseSortCol == col
	arrow := ""
	if active {
		if m.diskWS.BrowseSortAsc {
			arrow = " ▲"
		} else {
			arrow = " ▼"
		}
	}
	var sizeAttr s.Attr
	if grow {
		sizeAttr = s.Of(s.Grow(1), s.MinWidth(200))
	} else {
		sizeAttr = s.Of(s.Width(width), s.NoShrink(true))
	}
	var colorAttr s.Attr
	if active {
		colorAttr = s.TextColor(p.Accent)
	} else {
		colorAttr = s.Of(s.TextColor(p.TextMuted), s.Hover(s.TextColor(p.Text)))
	}
	btn := ui.ButtonBase().Key(key).Style(s.Height(26), s.Align(s.Center), s.Cursor(s.CursorPointer), sizeAttr, colorAttr).Label(label)
	btn.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(label+arrow).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.SingleLine(true))
		})
	})
	btn.OnClick(uikit.Action(func() {
		m.toggleDiskBrowseSort(col)
		m.contentRev.Bump()
	}))
}

func (m *Module) renderDiskBrowseRow(p uikit.Palette, target disklens.ScanTarget, entry disklens.BrowseEntry, visible []disklens.BrowseEntry) {
	isSel := func() bool {
		m.contentRev.Track()
		return m.isDiskBrowseSelected(entry.FullPath)
	}
	rBtn := ui.ButtonBase().Key("dbrow-"+entry.FullPath).Style(
		s.Width(s.Fill),
		s.Height(34),
		s.Padding(0, 12),
		s.Align(s.Center),
		s.Gap(8),
		s.BorderColor(p.Divider.Alpha(0.55)),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(0, 0, 1, 0),
		s.Background(func() s.Color {
			if isSel() {
				return p.AccentSoft
			}
			return s.Transparent
		}),
		s.Hover(s.Background(p.CardHover)),
	).Label(entry.Name)

	rBtn.Children(func() {
		renderDiskCheckboxReactive(p, "dbchk-"+entry.FullPath, isSel, entry.Name, func() {
			m.toggleDiskBrowseSelection(entry.FullPath)
			m.contentRev.Bump()
		})

		ui.Row().Style(s.Grow(1), s.MinWidth(200), s.Align(s.Center), s.Gap(7), s.Overflow(s.Clip)).Children(func() {
			m.renderDiskEntryIcon(p, entry.Attr, entry.IsDir, 19)
			nameWeight := 500
			if entry.IsDir {
				nameWeight = 600
			}
			nameCol := p.Text
			if entry.Flags&disklens.FlagHidden != 0 {
				nameCol = p.TextSecondary
			}

			ui.Text(entry.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(nameWeight))), s.TextColor(nameCol), s.SingleLine(true), s.Shrink(1)).Direction(ui.LeftToRight)

			if entry.Attr != nil {
				appLabel := entry.Attr.LocalizedName(m.effectiveLocale())
				roleLabel := diskRoleLabel(entry.Attr.Role)
				pillText := appLabel
				if roleLabel != "" && !strings.EqualFold(appLabel, roleLabel) {
					pillText = appLabel + " · " + roleLabel
				}
				bg, fg := diskSafetyColors(p, entry.Attr.Safety, entry.Attr.IsLeftover)
				uikit.RenderBadge(p, bg, fg, uikit.TruncateText(pillText, 26))
				if entry.Attr.IsLeftover {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_disk_badge_leftover"))
				}
			}
		})

		ui.Box().Style(s.Width(96), s.NoShrink(true)).Children(func() {
			if entry.IsDir {

				ui.Text(i18n.T("t_disk_browse_dir_unmeasured")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
			} else {
				sz := entry.AllocSize
				szCol := p.Text
				if sz >= 1<<30 {
					szCol = p.Warning
				}

				ui.Text(disklens.FormatBytes(sz)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(szCol), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		ui.Box().Style(s.Width(94), s.NoShrink(true)).Children(func() {
			if entry.Attr != nil && entry.Attr.Safety != "" {
				bg, fg := diskSafetyColors(p, entry.Attr.Safety, false)
				uikit.RenderBadge(p, bg, fg, diskSafetyLabel(entry.Attr.Safety))
			} else {

				ui.Text("-").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
			}
		})

		ui.Box().Style(s.Width(92), s.NoShrink(true)).Children(func() {

			ui.Text(m.formatShortTime(entry.ModTime*1000)).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
	})

	if m.shouldUseNativeWinShellMenu(target) {
		rBtn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 {
				uikit.Action(func() {
					extended := ev.Mods&ui.Shift != 0
					m.triggerDiskBrowseNativeShellMenu(target, entry, extended)
				})()
			}
		})
	} else {
		rBtn.ContextMenu(func(menu *ui.Menu) {
			m.ensureDiskBrowseSelectedForContextMenu(entry.FullPath)
			m.contentRev.Bump()
			m.buildDiskBrowseContextMenu(menu, target, entry, visible)
		})
	}

	var dblClicked bool
	onDoubleClick := func() {
		m.diskWS.lastBrowseClickPath = ""
		m.diskWS.lastBrowseClickAt = time.Time{}
		if entry.IsDir {
			m.openDiskBrowseDir(target, entry.FullPath)
			m.contentRev.Bump()
		} else if !m.isDemo() {
			m.openDiskItemDefault(target, entry.FullPath)
		}
	}
	rBtn.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			dblClicked = ev.Clicks >= 2
			if dblClicked {
				uikit.Action(onDoubleClick)()
			}
		}
	})
	rBtn.OnClick(func() {
		if dblClicked {
			dblClicked = false
			return
		}
		mods := ui.Modifiers(0)
		var now time.Time
		if c := ui.Current(); c != nil {
			mods = c.Modifiers()
			now = c.Now()
		}
		if mods == 0 && m.diskWS.lastBrowseClickPath == entry.FullPath && !m.diskWS.lastBrowseClickAt.IsZero() && now.Sub(m.diskWS.lastBrowseClickAt) <= 450*time.Millisecond {
			uikit.Action(onDoubleClick)()
			return
		}
		uikit.Action(func() {
			if mods == 0 {
				m.diskWS.lastBrowseClickPath = entry.FullPath
				m.diskWS.lastBrowseClickAt = now
			} else {
				m.diskWS.lastBrowseClickPath = ""
				m.diskWS.lastBrowseClickAt = time.Time{}
			}
			m.selectDiskBrowseRowWithModifiers(entry.FullPath, mods, visible)
			m.contentRev.Bump()
		})()
	})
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
		menu.Item(i18n.T("t_disk_multi_btn_copy_paths")).OnClick(uikit.Action(func() {
			m.copySelectedDiskBrowsePaths()
		}))
		if len(sum.All) == 2 && m.host != nil {
			if cmp, ok := host.LookupService[host.ComparePort](m.host.Services()); ok {
				p1, p2 := sum.All[0].FullPath, sum.All[1].FullPath
				if isWSL {
					p1, p2 = disklens.WSLPathToUNC(target.Distro, p1), disklens.WSLPathToUNC(target.Distro, p2)
				}
				menu.Item(i18n.T("t_compare_ctx_compare_selected_two")).Icon(uikit.MenuIconForSVG(uikit.IconCompare)).OnClick(uikit.Action(func() {
					cmp.OpenCompare(host.CompareRoutePayload{
						SessionKind: "auto",
						Left:        p1,
						Right:       p2,
					})
				}))
			}
		}
		menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).OnClick(uikit.Action(func() {
			m.toggleDiskBrowseSelectAll(visible)
			m.contentRev.Bump()
		}))
		menu.Item(i18n.T("t_disk_multi_btn_clear")).Shortcut(0, ui.KeyEscape).OnClick(uikit.Action(func() {
			m.clearDiskBrowseSelection()
			m.contentRev.Bump()
		}))
		if !m.isDemo() && !m.disableDesktop() {
			menu.Separator()
			menu.Item(i18n.T("t_disk_menu_win_shell")).OnClick(uikit.Action(func() {
				m.triggerDiskBrowseNativeShellMenu(target, entry, false)
			}))
		}
		menu.Separator()
		noDel := len(sum.Deletable) == 0
		if !isWSL {
			menu.Item(i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)})).
				Disabled(noDel).Shortcut(0, ui.KeyDelete).OnClick(uikit.Action(func() {
				m.OpenBrowseDeleteModal(sum.All, false)
				m.modalRev.Bump()
			}))
		}
		menu.Item(i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)})).
			Danger().Disabled(noDel).Shortcut(ui.Shift, ui.KeyDelete).OnClick(uikit.Action(func() {
			m.OpenBrowseDeleteModal(sum.All, true)
			m.modalRev.Bump()
		}))
		return
	}

	protected := disklens.CheckDeletePathSafety(target, entry.FullPath, entry.Attr) != nil
	if entry.IsDir {
		menu.Item(i18n.T("t_disk_action_enter")).OnClick(uikit.Action(func() {
			m.openDiskBrowseDir(target, entry.FullPath)
			m.contentRev.Bump()
		}))
		menu.Item(i18n.T("t_disk_browse_btn_analyze_dir")).OnClick(uikit.Action(func() {
			m.AnalyzeFolder(target, entry.FullPath)
			m.bumpAllScoped()
			uikit.BumpChrome()
		}))
	} else {
		menu.Item(i18n.T("t_disk_browse_btn_open")).Disabled(m.isDemo()).OnClick(uikit.Action(func() {
			m.openDiskItemDefault(target, entry.FullPath)
		}))
	}
	menu.Separator()
	if m.host != nil {
		if cmp, ok := host.LookupService[host.ComparePort](m.host.Services()); ok {
			fp := entry.FullPath
			if isWSL {
				fp = disklens.WSLPathToUNC(target.Distro, fp)
			}
			menu.Item(i18n.T("t_compare_ctx_select_left")).Icon(uikit.MenuIconForSVG(uikit.IconCompare)).OnClick(uikit.Action(func() {
				cmp.SetPendingLeft(fp, "")
			}))
			if leftP, leftH := cmp.PendingLeft(); leftP != "" && leftP != fp {
				lp, lh := leftP, leftH
				menu.Item(i18n.Tf("t_compare_ctx_compare_with_item", i18n.Args{"item": filepath.Base(lp)})).Icon(uikit.MenuIconForSVG(uikit.IconCompare)).OnClick(uikit.Action(func() {
					cmp.OpenCompare(host.CompareRoutePayload{
						SessionKind: "auto",
						Left:        lp,
						LeftHostID:  lh,
						Right:       fp,
					})
				}))
			}
			menu.Separator()
		}
	}
	menu.Item(i18n.T("t_disk_action_reveal")).OnClick(uikit.Action(func() {
		m.revealDiskItem(target, entry.FullPath, entry.IsDir)
	}))
	menu.Item(i18n.T("t_disk_action_terminal")).OnClick(uikit.Action(func() {
		m.openDiskPathInTerminal(target, entry.FullPath, entry.Name, entry.IsDir)
	}))
	menu.Item(i18n.T("t_disk_action_copy_path")).OnClick(uikit.Action(func() {
		m.copyText(i18n.T("t_disk_action_copy_path"), entry.FullPath)
	}))
	menu.Item(i18n.T("t_disk_action_tag")).OnClick(uikit.Action(func() {
		m.OpenTagModalForPath(target, entry.FullPath, entry.Name, entry.Attr)
		m.modalRev.Bump()
	}))
	menu.Item(i18n.T("t_disk_browse_btn_rename")).Disabled(protected).Shortcut(0, ui.KeyF2).OnClick(uikit.Action(func() {
		m.OpenRenameModal(target, entry.FullPath, entry.Name, true, 0)
		m.modalRev.Bump()
	}))
	if !m.isDemo() && !m.disableDesktop() {
		menu.Separator()
		menu.Item(i18n.T("t_disk_menu_win_shell")).OnClick(uikit.Action(func() {
			m.triggerDiskBrowseNativeShellMenu(target, entry, false)
		}))
	}
	menu.Separator()
	menu.Item(i18n.T("t_disk_browse_btn_new_folder")).OnClick(uikit.Action(func() {
		m.OpenNewFolderModal()
		m.modalRev.Bump()
	}))
	menu.Item(i18n.T("t_disk_menu_select_all")).Shortcut(ui.Cmd, ui.KeyA).OnClick(uikit.Action(func() {
		m.toggleDiskBrowseSelectAll(visible)
		m.contentRev.Bump()
	}))
	menu.Separator()
	if !isWSL {
		menu.Item(i18n.T("t_disk_action_recycle")).Disabled(protected).Shortcut(0, ui.KeyDelete).OnClick(uikit.Action(func() {
			m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, false)
			m.modalRev.Bump()
		}))
	}
	menu.Item(i18n.T("t_disk_action_delete_perm")).Danger().Disabled(protected).Shortcut(ui.Shift, ui.KeyDelete).OnClick(uikit.Action(func() {
		m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, true)
		m.modalRev.Bump()
	}))
}

func (m *Module) renderDiskBrowseBatchBar(p uikit.Palette, target disklens.ScanTarget, sum diskBrowseSelectionSummary) {
	isWSL := target.Kind == disklens.TargetWSL

	ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(10), s.Align(s.Center), s.Wrap(true), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {

		ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))

		ui.Text(i18n.Tf("t_disk_multi_selected_summary", i18n.Args{
			"count": len(sum.All),
			"size":  disklens.FormatBytes(sum.TotalBytes),
		})).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true))

		if sum.ProtectedCount > 0 {
			uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_disk_multi_protected_skipped", i18n.Args{
				"count": sum.ProtectedCount,
			}))
		}

		ui.Spacer()

		uikit.RenderPillButton(p, "dbbatch-copy", uikit.IconCopy, i18n.T("t_disk_multi_btn_copy_paths"), false, func() {
			m.copySelectedDiskBrowsePaths()
		})

		uikit.RenderPillButton(p, "dbbatch-clear", uikit.IconClose, i18n.T("t_disk_multi_btn_clear"), false, func() {
			m.clearDiskBrowseSelection()
			m.contentRev.Bump()
		})

		if len(sum.Deletable) > 0 {
			if !isWSL {
				uikit.RenderPillButton(p, "dbbatch-rec", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)}), false, func() {
					m.OpenBrowseDeleteModal(sum.All, false)
					m.modalRev.Bump()
				})

			}
			uikit.RenderDangerAction(p, "dbbatch-perm", uikit.IconTrash, i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)}), func() {
				m.OpenBrowseDeleteModal(sum.All, true)
				m.modalRev.Bump()
			})

		} else {

			ui.Row().Style(s.Padding(4, 10), s.Radius(p.ControlRadius), s.Gap(5), s.Align(s.Center), s.Background(p.DangerSoft)).Children(func() {

				ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))

				ui.Text(i18n.T("t_disk_protected_hint")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Danger), s.SingleLine(true))
			})
		}
	})
}

func (m *Module) renderDiskBrowseInspectorBar(p uikit.Palette, target disklens.ScanTarget, entry disklens.BrowseEntry) {
	protected := disklens.CheckDeletePathSafety(target, entry.FullPath, entry.Attr) != nil
	isWSL := target.Kind == disklens.TargetWSL

	ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(7, 12), s.Gap(6), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			m.renderDiskEntryIcon(p, entry.Attr, entry.IsDir, 20)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(entry.FullPath).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.SingleLine(true), s.Shrink(1)).Direction(ui.LeftToRight)
					if entry.Attr != nil {
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, diskSourceLabel(entry.Attr.Source))
					}
				})
				note := i18n.T("t_disk_no_note_hint")
				if entry.Attr != nil && entry.Attr.LocalizedNote(m.effectiveLocale()) != "" {
					note = entry.Attr.LocalizedNote(m.effectiveLocale())
				}
				if recHint := m.resolveRecycleBinHint(target, entry.FullPath); recHint != "" {
					note = recHint
				}

				ui.Text(note).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
			if entry.IsDir {
				uikit.RenderPillButton(p, "dbinsp-analyze", uikit.IconBolt, i18n.T("t_disk_browse_btn_analyze_dir"), false, func() {
					m.AnalyzeFolder(target, entry.FullPath)
					m.bumpAllScoped()
					uikit.BumpChrome()
				})
			} else if !m.isDemo() {
				uikit.RenderPillButton(p, "dbinsp-open", uikit.IconExternalLink, i18n.T("t_disk_browse_btn_open"), false, func() {
					m.openDiskItemDefault(target, entry.FullPath)
				})
			}
			uikit.RenderPillButton(p, "dbinsp-reveal", uikit.IconExternalLink, i18n.T("t_disk_action_reveal"), false, func() {
				m.revealDiskItem(target, entry.FullPath, entry.IsDir)
			})
			uikit.RenderPillButton(p, "dbinsp-term", uikit.IconTerminal, i18n.T("t_disk_action_terminal"), false, func() {
				m.openDiskPathInTerminal(target, entry.FullPath, entry.Name, entry.IsDir)
			})
			uikit.RenderPillButton(p, "dbinsp-tag", uikit.IconTag, i18n.T("t_disk_action_tag"), false, func() {
				m.OpenTagModalForPath(target, entry.FullPath, entry.Name, entry.Attr)
				m.modalRev.Bump()
			})
			if !protected {
				uikit.RenderPillButton(p, "dbinsp-ren", uikit.IconEdit, i18n.T("t_disk_browse_btn_rename"), false, func() {
					m.OpenRenameModal(target, entry.FullPath, entry.Name, true, 0)
					m.modalRev.Bump()
				})
			}
			uikit.RenderPillButton(p, "dbinsp-copy", uikit.IconCopy, i18n.T("t_disk_action_copy_path"), false, func() {
				m.copyText(i18n.T("t_disk_action_copy_path"), entry.FullPath)
			})

			ui.Spacer()

			if protected {
				ui.Row().Style(s.Padding(3, 9), s.Radius(p.ControlRadius), s.Gap(5), s.Align(s.Center), s.Background(p.DangerSoft)).Children(func() {
					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(i18n.T("t_disk_protected_hint")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Danger), s.SingleLine(true))
				})
			} else {
				if !isWSL {
					uikit.RenderPillButton(p, "dbinsp-rec", uikit.IconTrash, i18n.T("t_disk_action_recycle"), false, func() {
						m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, false)
						m.modalRev.Bump()
					})
				}
				uikit.RenderDangerAction(p, "dbinsp-perm", uikit.IconTrash, i18n.T("t_disk_action_delete_perm"), func() {
					m.OpenBrowseDeleteModal([]disklens.BrowseEntry{entry}, true)
					m.modalRev.Bump()
				})
			}
		})
	})
}
