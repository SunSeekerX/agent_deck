package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/windrv"
	"agent_deck/internal/kit/i18n"
	drivermgr "agent_deck/internal/modules/driver_manager"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type drvDevicesKey struct {
	rev       uint64
	wsRev     uint64
	cat       string
	status    string
	showVirt  bool
	query     string
	devCnt    int
	locale    string
}

type drvStoreKey struct {
	rev        uint64
	wsRev      uint64
	filter     string
	sortMode   string
	query      string
	pkgCnt     int
	selSig     uint64
	actionBusy bool
	locale     string
}

type drvUpdatesKey struct {
	rev          uint64
	wsRev        uint64
	loaded       bool
	enableCat    bool
	verifyingID  string
	wuaCnt       int
	catCnt       int
	vendCnt      int
	wuaErr       string
	catErr       string
	locale       string
}

type drvBackupsKey struct {
	rev        uint64
	wsRev      uint64
	loading    bool
	backupCnt  int
	actionBusy bool
	locale     string
}

type drvDiagKey struct {
	rev        uint64
	wsRev      uint64
	problemCnt int
	auditCnt   int
	locale     string
}

func (m *Module) driverQuery() string {
	if m.host != nil {
		return strings.TrimSpace(m.host.Query())
	}
	return ""
}

func (m *Module) renderDevicesTab(p uikit.Palette) {
	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Gap(7)).Children(func() {
		ui.DynamicOn(func() drvDevicesKey {
			m.listRev.Track()
			uikit.TrackQuery()
			return drvDevicesKey{
				rev:      m.listRev.Peek(),
				wsRev:    m.ws.rev.Value(),
				cat:      m.ws.DeviceCategoryFilter,
				status:   m.ws.DeviceStatusFilter,
				showVirt: m.ws.Cfg.ShowVirtualDevices,
				query:    m.driverQuery(),
				devCnt:   len(m.ws.Snapshot.Devices),
				locale:   i18n.Active(),
			}
		}, func(_ drvDevicesKey) {
			items := m.filteredDevices()
			// 类别与状态筛选条
			ui.Row().Style(style.Width(style.Fill), style.Padding(8, 11), style.Gap(6), style.Radius(10), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
				cats := []struct {
					id  string
					key string
				}{
					{"all", "t_driver_cat_all"},
					{"gpu", "t_driver_cat_gpu"},
					{"network", "t_driver_cat_network"},
					{"audio", "t_driver_cat_audio"},
					{"chipset", "t_driver_cat_chipset"},
					{"storage", "t_driver_cat_storage"},
					{"usb", "t_driver_cat_usb"},
					{"display", "t_driver_cat_display"},
				}
				for _, ct := range cats {
					cid := ct.id
					uikit.RenderToggleChip(p, "dc-"+cid, i18n.T(ct.key), m.ws.DeviceCategoryFilter == cid, func() {
						m.ws.DeviceCategoryFilter = cid
						m.ws.rev.Bump()
						m.listRev.Bump()
					})
				}
				ui.Spacer()
				uikit.RenderToggleChip(p, "ds-prob", i18n.T("t_driver_filter_problem"), m.ws.DeviceStatusFilter == "problem", func() {
					if m.ws.DeviceStatusFilter == "problem" {
						m.ws.DeviceStatusFilter = "all"
					} else {
						m.ws.DeviceStatusFilter = "problem"
					}
					m.ws.rev.Bump()
					m.listRev.Bump()
				})

				uikit.RenderToggleChip(p, "ds-ghost", i18n.T("t_driver_filter_ghost"), m.ws.DeviceStatusFilter == "ghost", func() {
					if m.ws.DeviceStatusFilter == "ghost" {
						m.ws.DeviceStatusFilter = "all"
					} else {
						m.ws.DeviceStatusFilter = "ghost"
					}
					m.ws.rev.Bump()
					m.listRev.Bump()
				})

				uikit.RenderToggleChip(p, "ds-virt", i18n.T("t_driver_toggle_virtual"), m.ws.Cfg.ShowVirtualDevices, func() {
					m.ws.Cfg.ShowVirtualDevices = !m.ws.Cfg.ShowVirtualDevices
					m.saveModuleConfig()
					m.ws.rev.Bump()
					m.listRev.Bump()
				})
			})

			// 虚拟滚动硬件设备列表
			ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
				if len(items) == 0 {
					ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(6)).Children(func() {
						ui.Text(i18n.T("t_driver_empty_devices")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
					})
					return
				}
				ui.List(items, func(dev windrv.DeviceInfo) string { return dev.InstanceID }, func(dev windrv.DeviceInfo, _ ui.ListRow) {
					row := ui.ButtonBase().Key("dev-row-"+dev.InstanceID).Style(
						style.Width(style.Fill), style.Padding(8, 12), style.Align(style.Center), style.Gap(9),
						style.BorderColor(p.Divider.Alpha(0.5)), style.Cursor(style.CursorPointer), style.BorderWidth(0, 0, 1, 0),
						style.Hover(style.Background(p.CardHover)),
					).Label(dev.DisplayName())
					row.Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
								ui.Text(dev.DisplayName()).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
								if dev.ProblemCode != 0 {
									uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, drivermgr.FormatProblemCode(dev.ProblemCode))
								} else if !dev.Present {
									uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_driver_badge_ghost"))
								}
								if dev.SignerLabel != "" {
									bg, fg := p.SuccessSoft, p.Success
									if strings.EqualFold(dev.SignerLabel, "Unsigned") {
										bg, fg = p.DangerSoft, p.Danger
									}
									uikit.RenderTinyTag(p, bg, fg, dev.SignerLabel)
								}
								if len(dev.ExtendedInfs) > 0 {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf("+%d Ext INF", len(dev.ExtendedInfs)))
								}
							})
							meta := strings.TrimSpace(strings.Join(nonEmptyParts(
								dev.Manufacturer,
								dev.Class,
								formatVersionMeta(dev.DriverVersion, dev.FriendlyVer),
								dev.DriverInf,
							), " · "))
							ui.Text(meta).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
						})

						ui.Row().Style(style.Gap(5), style.NoShrink(true), style.Align(style.Center)).Children(func() {
							if !dev.Present {
								uikit.RenderDangerAction(p, "dev-rmg-"+dev.InstanceID, uikit.IconTrash, i18n.T("t_driver_btn_remove_ghost"), func() {
									m.RequestRemoveGhostDevice(dev)
								})
							} else {
								uikit.RenderPillButton(p, "dev-prop-"+dev.InstanceID, uikit.IconSettings, i18n.T("t_driver_btn_properties"), false, func() {
									_ = windrv.OpenNativeDeviceProperties(dev.InstanceID)
								})
								if dev.HWMatch != nil && dev.HWMatch.OfficialSupport != nil {
									uikit.RenderPillButton(p, "dev-web-"+dev.InstanceID, uikit.IconExternalLink, i18n.T("t_driver_btn_vendor_site"), false, func() {
										m.openURL(dev.HWMatch.OfficialSupport.URL)
									})
								}
							}
							uikit.RenderPillButton(p, "dev-det-"+dev.InstanceID, uikit.IconInfo, i18n.T("t_driver_btn_details"), false, func() {
								m.OpenDeviceDetail(dev)
							})
						})
					})
					row.OnClick(m.detailRev.Action(func() {
						m.OpenDeviceDetail(dev)
					}))
				}).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
			})
		})
	})
}

func (m *Module) renderStoreTab(p uikit.Palette) {
	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Gap(7)).Children(func() {
		ui.DynamicOn(func() drvStoreKey {
			m.listRev.Track()
			uikit.TrackQuery()
			return drvStoreKey{
				rev:        m.listRev.Peek(),
				wsRev:      m.ws.rev.Value(),
				filter:     m.ws.StoreFilter,
				sortMode:   m.ws.StoreSort,
				query:      m.driverQuery(),
				pkgCnt:     len(m.ws.Snapshot.Packages),
				selSig:     drvSelectionSig(&m.ws.StoreSelection),
				actionBusy: m.ws.ActionBusy,
				locale:     i18n.Active(),
			}
		}, func(_ drvStoreKey) {
			items := m.filteredPackages()
			visibleIDs := make([]string, 0, len(items))
			for _, it := range items {
				if !it.BootCritical && !it.Protected {
					visibleIDs = append(visibleIDs, it.PublishedName)
				}
			}
			selPkgs, selBytes := m.selectedPackages()

			// 仓库筛选 + 一键选旧包工具条
			ui.Row().Style(style.Width(style.Fill), style.Padding(8, 11), style.Gap(6), style.Radius(10), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.NoShrink(true)).Children(func() {
				filters := []struct {
					id  string
					key string
				}{
					{"all", "t_driver_store_filter_all"},
					{"old", "t_driver_store_filter_old"},
					{"active", "t_driver_store_filter_active"},
					{"ghost", "t_driver_store_filter_ghost"},
					{"review", "t_driver_store_filter_review"},
					{"unsigned", "t_driver_store_filter_unsigned"},
				}
				for _, f := range filters {
					fid := f.id
					uikit.RenderToggleChip(p, "sf-"+fid, i18n.T(f.key), m.ws.StoreFilter == fid, func() {
						m.ws.StoreFilter = fid
						m.ws.rev.Bump()
						m.listRev.Bump()
					})
				}
				ui.Spacer()
				uikit.RenderPrimaryAction(p, "drv-sel-old", uikit.IconSparkle, i18n.T("t_driver_btn_select_safe_old"), func() {
					m.SelectAllSafeOldPackages()
				})

				sortLbl := i18n.T("t_driver_sort_size")
				if m.ws.StoreSort == "date_desc" {
					sortLbl = i18n.T("t_driver_sort_date")
				} else if m.ws.StoreSort == "name_asc" {
					sortLbl = i18n.T("t_driver_sort_name")
				}
				uikit.RenderPillButton(p, "drv-sort", uikit.IconSortDesc, sortLbl, false, func() {
					switch m.ws.StoreSort {
					case "size_desc":
						m.ws.StoreSort = "date_desc"
					case "date_desc":
						m.ws.StoreSort = "name_asc"
					default:
						m.ws.StoreSort = "size_desc"
					}
					m.ws.rev.Bump()
					m.listRev.Bump()
				})
			})

			if len(selPkgs) > 0 {
				uikit.RenderSelectionBar(p, "drv-selbar", &m.ws.StoreSelection, visibleIDs, func() {
					uikit.RenderBadge(p, p.Card, p.Text, formatBytesGB(selBytes))
					uikit.RenderPillButton(p, "drv-batch-bk", uikit.IconArchive, i18n.T("t_driver_btn_export_selected"), m.ws.ActionBusy, func() {
						m.BackupPackagesAsync(selPkgs)
					})
					uikit.RenderDangerAction(p, "drv-batch-del", uikit.IconTrash, i18n.Tf("t_driver_btn_delete_selected", i18n.Args{"count": len(selPkgs)}), func() {
						m.OpenDeleteModal(selPkgs)
					})
				})
			}

			// 虚拟滚动 DriverStore 列表
			ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
				if len(items) == 0 {
					ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(24)).Children(func() {
						ui.Text(i18n.T("t_driver_empty_store")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
					})
					return
				}
				ui.List(items, func(pkg windrv.DriverPackage) string { return pkg.PublishedName }, func(pkg windrv.DriverPackage, _ ui.ListRow) {
					checked := m.ws.StoreSelection.Has(pkg.PublishedName)
					disabled := pkg.BootCritical || pkg.Protected

					rowAttrs := []style.Attr{
						style.Width(style.Fill), style.Padding(8, 12), style.Align(style.Center), style.Gap(9),
						style.BorderColor(p.Divider.Alpha(0.5)), style.Cursor(style.CursorPointer), style.BorderWidth(0, 0, 1, 0),
					}
					if checked {
						rowAttrs = append(rowAttrs, style.Background(p.AccentSoft))
					} else {
						rowAttrs = append(rowAttrs, style.Hover(style.Background(p.CardHover)))
					}
					row := ui.ButtonBase().Key("pkg-row-" + pkg.PublishedName).Style(rowAttrs...).Label(pkg.OriginalName)

					row.Children(func() {
						uikit.RenderCheckbox(p, "pkg-chk-"+pkg.PublishedName, checked, disabled, pkg.PublishedName, func() {
							m.ws.StoreSelection.Toggle(pkg.PublishedName)
							m.listRev.Bump()
						})

						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
								ui.Text(pkg.OriginalName).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
								renderPackageStatusTag(p, pkg)
								if pkg.BootCritical {
									uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_driver_tag_boot_critical"))
								}
								if pkg.Protected {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_driver_tag_protected"))
								}
								if pkg.ExtensionID != "" {
									uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_driver_tag_extension"))
								}
								if windrv.IsPermanentlyExemptInf(pkg.OriginalName) {
									uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_driver_tag_exempt"))
								}
							})
							dateStr := "-"
							if !pkg.Date.IsZero() {
								dateStr = pkg.Date.Format("2006-01-02")
							}
							meta := strings.Join(nonEmptyParts(
								pkg.PublishedName,
								pkg.Class,
								pkg.Provider,
								pkg.Version.String(),
								dateStr,
								pkg.SignerLabel,
							), " · ")
							ui.Text(meta).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
						})

						sizeStr := formatBytesGB(pkg.SizeBytes)
						if !pkg.SizeExact {
							sizeStr += "+"
						}
						ui.Text(sizeStr).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.NoShrink(true))

						ui.Row().Style(style.Gap(5), style.NoShrink(true), style.Align(style.Center)).Children(func() {
							lockLbl := i18n.T("t_driver_btn_lock")
							if pkg.Protected {
								lockLbl = i18n.T("t_driver_btn_unlock")
							}
							uikit.RenderPillButton(p, "pkg-lock-"+pkg.PublishedName, uikit.IconShield, lockLbl, pkg.Protected, func() {
								m.ToggleProtection(pkg)
							})
							if !pkg.BootCritical && !pkg.Protected {
								uikit.RenderDangerAction(p, "pkg-del-"+pkg.PublishedName, uikit.IconTrash, i18n.T("t_driver_btn_delete"), func() {
									m.OpenDeleteModal([]windrv.DriverPackage{pkg})
								})
							}
							uikit.RenderPillButton(p, "pkg-det-"+pkg.PublishedName, uikit.IconInfo, i18n.T("t_driver_btn_details"), false, func() {
								m.OpenPackageDetail(pkg)
							})
						})
					})
					row.OnClick(m.detailRev.Action(func() {
						m.OpenPackageDetail(pkg)
					}))
				}).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
			})
		})
	})
}

func (m *Module) renderUpdatesTab(p uikit.Palette) {
	ui.ScrollView().Key("drv-scroll-updates").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Gap(10), style.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() drvUpdatesKey {
				m.listRev.Track()
				return drvUpdatesKey{
					rev:         m.listRev.Peek(),
					wsRev:       m.ws.rev.Value(),
					loaded:      m.ws.UpdatesLoaded,
					enableCat:   m.ws.Cfg.EnableCatalogCheck,
					verifyingID: m.ws.VerifyingCandID,
					wuaCnt:      len(m.ws.Updates.WUACandidates),
					catCnt:      len(m.ws.Updates.CatalogCandidates),
					vendCnt:     len(m.ws.Updates.OfficialVendors),
					wuaErr:      m.ws.Updates.WUAError,
					catErr:      m.ws.Updates.CatalogError,
					locale:      i18n.Active(),
				}
			}, func(_ drvUpdatesKey) {
				rep := m.ws.Updates
				// 控制栏：WUA 官方主通道 + 可选 Microsoft Update Catalog
				ui.Row().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(10), style.Radius(11), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(220), style.Gap(2)).Children(func() {
						ui.Text(i18n.T("t_driver_upd_header")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
						ui.Text(i18n.T("t_driver_upd_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
					})
					uikit.RenderToggleChip(p, "upd-cat-tog", i18n.T("t_driver_upd_include_catalog"), m.ws.Cfg.EnableCatalogCheck, func() {
						m.ws.Cfg.EnableCatalogCheck = !m.ws.Cfg.EnableCatalogCheck
						m.saveModuleConfig()
						m.listRev.Bump()
					})
					uikit.RenderPrimaryAction(p, "upd-run", uikit.IconRefresh, i18n.T("t_driver_btn_check_updates"), func() {
						m.CheckUpdatesAsync(m.ws.Cfg.EnableCatalogCheck)
					})
					uikit.RenderPillButton(p, "upd-win-opt", uikit.IconExternalLink, i18n.T("t_driver_btn_open_win_update"), false, func() {
						m.openURL("ms-settings:windowsupdate-optionalupdates")
					})
				})

			// 1. Windows Update (WUA) 官方驱动更新结果

			ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(7), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				uikit.RenderSectionHeader(p, i18n.Tf("t_driver_upd_wua_title", i18n.Args{"count": len(rep.WUACandidates)}), i18n.T("t_driver_upd_wua_sub"))

				if rep.WUAError != "" {

					ui.Text(rep.WUAError).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning))
				} else if !m.ws.UpdatesLoaded {

					ui.Text(i18n.T("t_driver_upd_not_checked")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				} else if len(rep.WUACandidates) == 0 {

					ui.Text(i18n.T("t_driver_upd_wua_none")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Success))
				} else {
					for _, cand := range rep.WUACandidates {
						m.renderUpdateCandidateRow(p, cand)
					}
				}
			})

			// 2. Microsoft Update Catalog 辅助检测结果（QueryOnly -> 下载验 .cat 签名 + INF 精确 HWID -> Verified）

			ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(7), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				uikit.RenderSectionHeader(p, i18n.Tf("t_driver_upd_cat_title", i18n.Args{"count": len(rep.CatalogCandidates)}), i18n.T("t_driver_upd_cat_sub"))

				if rep.CatalogError != "" {

					ui.Text(rep.CatalogError).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning))
				}

				if len(rep.CatalogCandidates) == 0 {

					ui.Text(i18n.T("t_driver_upd_cat_none")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				} else {
					for _, cand := range rep.CatalogCandidates {
						m.renderUpdateCandidateRow(p, cand)
					}
				}
			})

			// 3. 本机硬件厂商官方支持页直达（零第三方私服）

			ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(8), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				uikit.RenderSectionHeader(p, i18n.T("t_driver_upd_vendors_title"), i18n.T("t_driver_upd_vendors_sub"))

				if len(rep.OfficialVendors) == 0 {

					ui.Text(i18n.T("t_driver_upd_vendors_empty")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				} else {
					ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Wrap(true)).Children(func() {
						for _, v := range rep.OfficialVendors {
							vend := v
							card := ui.Row().Key("vend-"+vend.ID).Style(style.Padding(8, 12), style.Gap(10), style.Align(style.Center), style.Radius(9))
							uikit.StyleCard(card, p, false, false).Children(func() {
								ui.Column().Style(style.Gap(2)).Children(func() {

									ui.Text(vend.Name).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
									if vend.HelperTool != "" {

										ui.Text(vend.HelperTool).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
									}
								})
								uikit.RenderPillButton(p, "vend-go-"+vend.ID, uikit.IconExternalLink, i18n.T("t_driver_btn_vendor_site"), false, func() {
									m.openURL(vend.URL)
								})

							})
						}
					})
				}
			})
			})
		})
	})
}

func (m *Module) renderUpdateCandidateRow(p uikit.Palette, cand windrv.UpdateCandidate) {

	ui.Row().Key("upd-cand-"+cand.ID).Style(style.Width(style.Fill), style.Padding(8, 11), style.Gap(8), style.Radius(8), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

				ui.Text(cand.Title).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
				switch cand.TrustLevel {
				case "official_wua":
					uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_driver_trust_wua"))
				case "verified":
					uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_driver_trust_verified"))
				default:
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_driver_trust_query_only"))
				}
			})
			dateStr := ""
			if !cand.Date.IsZero() {
				dateStr = cand.Date.Format("2006-01-02")
			}
			meta := strings.Join(nonEmptyParts(cand.DeviceName, cand.Version, dateStr, formatBytesGB(cand.SizeBytes), cand.VerifiedSigner), " · ")

			ui.Text(meta).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
		})

		if cand.Source == "wua" {
			uikit.RenderPillButton(p, "cand-wua-"+cand.ID, uikit.IconExternalLink, i18n.T("t_driver_btn_open_win_update"), false, func() {
				m.openURL("ms-settings:windowsupdate-optionalupdates")
			})

		} else if cand.TrustLevel != "verified" {
			busy := m.ws.VerifyingCandID == cand.ID
			lbl := i18n.T("t_driver_btn_download_verify")
			if busy {
				lbl = i18n.T("t_driver_busy_verifying_backup")
			}
			uikit.RenderPillButton(p, "cand-ver-"+cand.ID, uikit.IconShield, lbl, busy, func() {
				m.VerifyAndPrepareCatalogCandidateAsync(cand)
			})

		} else {
			uikit.RenderPrimaryAction(p, "cand-inst-"+cand.ID, uikit.IconDownload, i18n.T("t_driver_btn_install_verified"), func() {
				m.InstallVerifiedCatalogCandidate(cand)
			})

		}
	})
}

func (m *Module) renderBackupsTab(p uikit.Palette) {
	ui.ScrollView().Key("drv-scroll-backups").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Gap(10), style.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() drvBackupsKey {
				m.listRev.Track()
				return drvBackupsKey{
					rev:        m.listRev.Peek(),
					wsRev:      m.ws.rev.Value(),
					loading:    m.ws.LoadingBackups,
					backupCnt:  len(m.ws.Backups),
					actionBusy: m.ws.ActionBusy,
					locale:     i18n.Active(),
				}
			}, func(_ drvBackupsKey) {

			ui.Row().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(10), style.Radius(11), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(220), style.Gap(2)).Children(func() {

					ui.Text(i18n.T("t_driver_bk_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))

					ui.Text(m.backupRoot()).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
				})
				uikit.RenderPrimaryAction(p, "bk-export-all", uikit.IconArchive, i18n.T("t_driver_btn_backup_all"), func() {
					m.BackupPackagesAsync(m.ws.Snapshot.Packages)
				})

				uikit.RenderPillButton(p, "bk-pick-restore", uikit.IconFolderOpen, i18n.T("t_driver_btn_pick_backup"), false, func() {
					m.PickBackupFolderForRestore()
				})

				uikit.RenderPillButton(p, "bk-open-dir", uikit.IconFolder, i18n.T("t_driver_btn_open_folder"), false, func() {
					m.openPath(m.backupRoot())
				})

			})

			if len(m.ws.Backups) == 0 {

				ui.Row().Style(style.Width(style.Fill), style.Padding(18), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Justify(style.Center)).Children(func() {

					ui.Text(i18n.T("t_driver_bk_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
				})
			} else {
				for _, bk := range m.ws.Backups {
					item := bk

					ui.Row().Key("bk-row-"+item.ID).Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(10), style.Radius(10), style.Align(style.Center), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

								ui.Text(item.ID).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.Font(p.Mono()), style.TextColor(p.Text)).Direction(ui.LeftToRight)
								if item.Verified {
									uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, "SHA-256")
								} else {
									uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_driver_bk_corrupt"))
								}
							})
							meta := i18n.Tf("t_driver_bk_row_meta", i18n.Args{
								"count": item.PackageCount,
								"size":  formatBytesGB(item.TotalBytes),
								"time":  uikit.FormatDateTime(item.CreatedAt, nil),
							})

							ui.Text(meta).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true))
						})
						uikit.RenderPillButton(p, "bk-open-"+item.ID, uikit.IconFolder, i18n.T("t_driver_btn_open_folder"), false, func() {
							m.openPath(item.Dir)
						})

						if item.Verified {
							uikit.RenderPrimaryAction(p, "bk-rest-"+item.ID, uikit.IconHistory, i18n.T("t_driver_btn_verify_restore"), func() {
								m.OpenRestoreModalForDir(item.Dir)
							})

						}
					})
				}
			}
			})
		})
	})
}

func (m *Module) renderDiagnosisTab(p uikit.Palette) {
	ui.ScrollView().Key("drv-scroll-diag").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Gap(10), style.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() drvDiagKey {
				m.listRev.Track()
				return drvDiagKey{
					rev:        m.listRev.Peek(),
					wsRev:      m.ws.rev.Value(),
					problemCnt: m.ws.Snapshot.ProblemDeviceCount,
					auditCnt:   len(m.ws.AuditRecords),
					locale:     i18n.Active(),
				}
			}, func(_ drvDiagKey) {
				var problems []windrv.DeviceInfo
				for _, d := range m.ws.Snapshot.Devices {
					if d.Present && d.ProblemCode != 0 {
						problems = append(problems, d)
					}
				}
			if len(problems) == 0 {

				ui.Row().Style(style.Width(style.Fill), style.Padding(16), style.Gap(10), style.Radius(10), style.Background(p.SuccessSoft), style.BorderWidth(1), style.BorderColor(p.Success.Alpha(0.35)), style.Align(style.Center)).Children(func() {

					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Success), style.NoShrink(true))

					ui.Text(i18n.T("t_driver_diag_all_healthy")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Success))
				})
			} else {
				for _, dev := range problems {
					d := dev
					diag := drivermgr.DiagnoseProblemCode(d.ProblemCode)

					ui.Column().Key("diag-"+d.InstanceID).Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(6), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35))).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, drivermgr.FormatProblemCode(d.ProblemCode))

							ui.Text(d.DisplayName()).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
							if diag.CanEnable {
								uikit.RenderPrimaryAction(p, "diag-en-"+d.InstanceID, uikit.IconPlay, i18n.T("t_driver_btn_enable_device"), func() {
									m.RequestToggleDevice(d, true)
								})

							}
							if diag.CanRollbk {
								uikit.RenderPillButton(p, "diag-rb-"+d.InstanceID, uikit.IconHistory, i18n.T("t_driver_btn_rollback"), false, func() {
									m.RequestRollbackDevice(d)
								})

							}
							uikit.RenderPillButton(p, "diag-prop-"+d.InstanceID, uikit.IconSettings, i18n.T("t_driver_btn_properties"), false, func() {
								_ = windrv.OpenNativeDeviceProperties(d.InstanceID)
							})

						})

						ui.Text(i18n.T(diag.TitleKey)).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Danger))

						ui.Text(i18n.T(diag.AdviceKey)).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))

						ui.Text(d.InstanceID).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
					})
				}
			}

			// 最近操作审计记录

			if len(m.ws.AuditRecords) > 0 {

				ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(6), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
					uikit.RenderSectionHeader(p, i18n.T("t_driver_audit_title"), "")
					for idx, rec := range m.ws.AuditRecords {
						if idx >= 15 {
							break
						}

						ui.Row().Key(fmt.Sprintf("drv-aud-%d", idx)).Style(style.Width(style.Fill), style.Padding(6, 9), style.Gap(8), style.Radius(7), style.Background(p.SurfaceSub), style.Align(style.Center)).Children(func() {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, rec.Action)

							ui.Text(rec.Summary).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))

							ui.Text(uikit.FormatDateTime(rec.Timestamp, nil)).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
						})
					}
				})
			}
			})
		})
	})
}

func renderPackageStatusTag(p uikit.Palette, pkg windrv.DriverPackage) {
	switch pkg.Status {
	case windrv.StatusActive:
		uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_driver_status_active"))
	case windrv.StatusDisconnectedOnly:
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_driver_status_ghost"))
	case windrv.StatusOldSuperseded:
		uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_driver_status_old"))
	case windrv.StatusOldDuplicate:
		uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_driver_status_duplicate"))
	case windrv.StatusReview:
		uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_driver_status_review"))
	default:
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_driver_status_unused"))
	}
}

func nonEmptyParts(vals ...string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func formatVersionMeta(ver, friendly string) string {
	if friendly != "" && ver != "" {
		return fmt.Sprintf("%s (%s)", friendly, ver)
	}
	return ver
}
