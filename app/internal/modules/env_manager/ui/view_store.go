package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/ui"
)

// 页签 6：全能开发者工具商店（8 大分类 + 5 场景套装 + 装/切/更/卸/清全生命周期管理）
func (m *Module) renderEnvStoreTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	m.EnsureDevStoreScanned(curEnv, rep)
	storeRep, hasStore := m.ws.StoreReports[curEnv.ID]
	scanning := m.ws.StoreScanning[curEnv.ID]
	checkingUpd := m.ws.StoreCheckingUpd[curEnv.ID]
	isWin := curEnv.Kind == envscan.KindWindows

	cats := envmgr.DevStoreCategories()
	bundles := envmgr.DevStoreBundles()

	var activeBundle *envmgr.DevStoreBundle
	bundleSet := map[string]bool{}
	if m.ws.StoreBundleID != "" {
		for i := range bundles {
			if bundles[i].ID == m.ws.StoreBundleID {
				activeBundle = &bundles[i]
				for _, id := range bundles[i].ItemIDs {
					bundleSet[id] = true
				}
				break
			}
		}
	}

	catTotal := map[string]int{}
	catInst := map[string]int{}
	totalInstalled, totalMissing, totalUpdatable := 0, 0, 0
	var bundleMissing []envmgr.DevStoreStatus

	q := m.moduleQuery()
	filtered := make([]envmgr.DevStoreStatus, 0, len(storeRep.Items))
	for _, st := range storeRep.Items {
		catTotal[st.Item.Category]++
		if st.Installed {
			catInst[st.Item.Category]++
			totalInstalled++
		} else {
			totalMissing++
		}
		if st.HasUpdate {
			totalUpdatable++
		}
		if activeBundle != nil && bundleSet[st.Item.ID] && !st.Installed && st.InstallCmd != "" {
			bundleMissing = append(bundleMissing, st)
		}

		if activeBundle != nil && !bundleSet[st.Item.ID] {
			continue
		}
		if m.ws.StoreCategory != "" && m.ws.StoreCategory != "all" && st.Item.Category != m.ws.StoreCategory {
			continue
		}
		switch m.ws.StoreStatusFilter {
		case "installed":
			if !st.Installed {
				continue
			}
		case "missing":
			if st.Installed {
				continue
			}
		case "updatable":
			if !st.HasUpdate {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(st.Item.ID + " " + st.Item.Name + " " + st.Item.LocalizedDesc() + " " + st.Item.WingetID + " " + st.InstallPath + " " + st.InstallCmd)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, st)
	}

	ui.Column(c).Grow(1).MinHeight(0).Gap(8).Children(func() {
		// 1. 顶部工具栏
		ui.Column(c).Padding(9, 12).Gap(7).Radius(11).Shrink(0).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Icon(c, uikit.IconSparkle).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_env_store_bundles_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.TextSecondary).Shrink(0)
				if uikit.RenderToggleChip(c, p, "st-bnd-all", i18n.T("t_env_store_bundle_all"), m.ws.StoreBundleID == "") {
					m.ws.StoreBundleID = ""
				}
				for _, b := range bundles {
					bid := b.ID
					if uikit.RenderToggleChip(c, p, "st-bnd-"+bid, i18n.T(b.LabelKey), m.ws.StoreBundleID == bid) {
						if m.ws.StoreBundleID == bid {
							m.ws.StoreBundleID = ""
						} else {
							m.ws.StoreBundleID = bid
							m.ws.StoreCategory = "all"
						}
					}
				}
				ui.Spacer(c)
				updLbl := i18n.T("t_env_store_btn_check_upd")
				if checkingUpd {
					updLbl = i18n.T("t_env_store_checking_upd")
				}
				if m.renderEnvSubTabWithLoading(c, p, "st-chk-upd", uikit.IconArrowUp, updLbl, checkingUpd, checkingUpd) {
					m.CheckDevStoreUpgradesAsync(curEnv)
				}
				rescanLbl := i18n.T("t_env_store_btn_rescan")
				if scanning {
					rescanLbl = i18n.T("t_env_badge_scanning")
				}
				if m.renderEnvSubTabWithLoading(c, p, "st-rescan", uikit.IconRefresh, rescanLbl, scanning, scanning) {
					m.ScanDevStoreAsync(curEnv, rep, true)
				}
			})

			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				if uikit.RenderToggleChip(c, p, "st-f-all", i18n.Tf("t_env_store_filter_all", i18n.Args{"count": len(storeRep.Items)}), m.ws.StoreStatusFilter == "all") {
					m.ws.StoreStatusFilter = "all"
				}
				if uikit.RenderToggleChip(c, p, "st-f-inst", i18n.Tf("t_env_store_filter_installed", i18n.Args{"count": totalInstalled}), m.ws.StoreStatusFilter == "installed") {
					m.ws.StoreStatusFilter = "installed"
				}
				if uikit.RenderToggleChip(c, p, "st-f-miss", i18n.Tf("t_env_store_filter_missing", i18n.Args{"count": totalMissing}), m.ws.StoreStatusFilter == "missing") {
					m.ws.StoreStatusFilter = "missing"
				}
				if uikit.RenderToggleChip(c, p, "st-f-upd", i18n.Tf("t_env_store_filter_updatable", i18n.Args{"count": totalUpdatable}), m.ws.StoreStatusFilter == "updatable") {
					m.ws.StoreStatusFilter = "updatable"
				}
				if activeBundle != nil {
					ui.Spacer(c)
					ui.Text(c, i18n.T(activeBundle.DescKey)).FontSize(p.FS(11)).TextColor(p.TextSecondary)
					if len(bundleMissing) > 0 {
						if uikit.RenderPrimaryAction(c, p, "st-bnd-batch", uikit.IconDownload, i18n.Tf("t_env_store_btn_bundle_install", i18n.Args{"count": len(bundleMissing)})) {
							m.StoreRequestInstallBundleMissing(curEnv, *activeBundle, bundleMissing)
						}
					} else {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_store_bundle_all_ready"))
					}
				}
			})
		})

		// 1.5 加载或查更新状态卡
		if checkingUpd {
			elSec := fmt.Sprintf("%.1f", float64(m.ws.StoreUpdElapsedMs[curEnv.ID])/1000.0)
			cmdLine := firstNonEmpty(m.ws.StoreUpdCmd[curEnv.ID], "winget upgrade --disable-interactivity")
			uikit.RenderBusyLoadingCard(
				c, p, "st-upd-busy",
				i18n.T("t_env_store_checking_upd"),
				i18n.T("t_env_store_checking_upd_desc"),
				"$ "+cmdLine,
				i18n.Tf("t_env_store_checking_upd_elapsed", i18n.Args{"sec": elSec}),
				false, 0,
				i18n.T("t_env_versions_btn_cancel_fetch"),
				func() { m.CancelDevStoreUpgradeCheck(curEnv) },
			)
		} else if scanning && !hasStore {
			uikit.RenderBusyLoadingCard(c, p, "st-scan-busy", i18n.T("t_env_badge_scanning"), i18n.T("t_env_store_scanning_desc"), "", "", false, 0, "", nil)
			return
		}

		// 2. 主体左右分栏
		ui.Row(c).Grow(1).MinHeight(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Width(188).Shrink(0).MinHeight(0).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Clip().Children(func() {
				ui.Row(c).Padding(8, 10).AlignItems(ui.Center).Gap(6).Background(p.SurfaceSub).Children(func() {
					ui.Text(c, i18n.T("t_env_store_cat_header")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
					if scanning || checkingUpd {
						uikit.RenderLoadingDots(c, "st-cat-ld", p.Accent, 3)
					} else {
						ui.Textf(c, "%d/%d", totalInstalled, len(storeRep.Items)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted)
					}
				})
				if scanning || checkingUpd {
					uikit.RenderIndeterminateBar(c, p, "st-cat-bar", p.Accent, 1.5)
				} else {
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
				}

				ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).Padding(5).Gap(3).Children(func() {
						m.renderStoreCatNavItem(c, p, "all", i18n.T("t_env_store_cat_all"), totalInstalled, len(storeRep.Items))
						for _, cat := range cats {
							m.renderStoreCatNavItem(c, p, cat.ID, i18n.T(cat.LabelKey), catInst[cat.ID], catTotal[cat.ID])
						}
					})
				})
			})

			ui.Scroll(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				ui.Column(c).Selectable().Gap(8).Padding(0, 2, 16, 0).Children(func() {
					if len(filtered) == 0 {
						ui.Column(c).Center().Padding(36).Gap(8).Children(func() {
							ui.Text(c, i18n.T("t_env_store_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
						})
						return
					}
					for _, item := range filtered {
						m.renderDevStoreCard(c, p, curEnv, rep, item, isWin)
					}
				})
			})
		})
	})
}

func (m *Module) renderStoreCatNavItem(c *ui.Context, p uikit.Palette, catID, label string, installed, total int) {
	sel := m.ws.StoreCategory == catID || (catID == "all" && m.ws.StoreCategory == "")
	btn := ui.ButtonBase(c.Key("stcat-"+catID)).FillWidth().Padding(7, 8).Radius(8).
		AlignItems(ui.Center).Gap(6).Justify(ui.Start).Cursor(ui.CursorPointer).Label(label)
	if sel {
		btn.Background(p.CardSelected).Border(1, p.BorderAccent)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub)
	}
	btn.Children(func() {
		fg := p.TextSecondary
		ic := p.TextMuted
		w := 500
		if sel {
			fg = p.Accent
			ic = p.Accent
			w = 700
		}
		ui.Icon(c, uikit.EnvStoreCategoryIcon(catID)).Size(13, 13).TextColor(ic).Shrink(0)
		ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(w)).TextColor(fg).Grow(1).SingleLine()
		tagBg, tagFg := p.SurfaceSub, p.TextMuted
		if installed > 0 && installed == total {
			tagBg, tagFg = p.SuccessSoft, p.Success
		} else if installed > 0 {
			tagBg, tagFg = p.AccentSoft, p.Accent
		}
		uikit.RenderTinyTag(c, p, tagBg, tagFg, fmt.Sprintf("%d/%d", installed, total))
	})
	if btn.Clicked() {
		m.ws.StoreCategory = catID
	}
}

func (m *Module) renderDevStoreCard(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, st envmgr.DevStoreStatus, isWin bool) {
	rk := "stitem-" + st.Item.ID
	borderCol := p.Border
	bg := p.Card
	if st.HasUpdate {
		borderCol = p.Warning.Alpha(0.45)
	} else if st.Installed {
		borderCol = p.Success.Alpha(0.28)
	}

	ui.Column(c.Key(rk)).FillWidth().Padding(10, 13).Gap(6).Radius(10).
		Background(bg).Border(1, borderCol).Shadow(0, 1, 2, 0, p.ShadowCard).Children(func() {
		// 第一行
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			dotCol := p.TextMuted
			if st.HasUpdate {
				dotCol = p.Warning
			} else if st.Installed {
				dotCol = p.Success
			}
			m.renderEnvToolIcon(c, p, st.Item.ID, st.Item.Name, "", st.Item.Homepage, envStoreStatusExePath(st), 26)
			ui.Box(c).Size(6.5, 6.5).Radius(99).Background(dotCol).Shrink(0)
			ui.Text(c, st.Item.Name).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			if st.Item.Recommended {
				uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_env_store_tag_recommended"))
			}
			if st.Installed && st.Item.RuntimeID != "" && st.Item.ID == st.Item.RuntimeID {
				if mgr := shortRuntimeManagerLabel(runtimeManagerForID(rep, st.Item.RuntimeID)); mgr != "" {
					uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_env_versions_managed_by", i18n.Args{"mgr": mgr}))
				} else if st.CanSwitch {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_env_store_tag_multiver"))
				}
			} else if st.CanSwitch {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_env_store_tag_multiver"))
			}
			if st.Item.WingetID != "" && isWin {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, st.Item.WingetID)
			}
			ui.Spacer(c)
			if st.HasUpdate && st.AvailableVer != "" {
				if st.Version != "" {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_badge_ver_arrow", i18n.Args{
						"cur":  strings.TrimPrefix(st.Version, "v"),
						"next": strings.TrimPrefix(st.AvailableVer, "v"),
					}))
				} else {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_store_badge_update_avail", i18n.Args{"ver": strings.TrimPrefix(st.AvailableVer, "v")}))
				}
			} else if st.Installed {
				verLbl := i18n.T("t_env_tag_installed")
				if st.Version != "" {
					verLbl = i18n.Tf("t_env_store_badge_installed_ver", i18n.Args{"ver": st.Version})
				}
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, verLbl)
			} else {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_store_badge_not_installed"))
			}
		})

		// 第二行
		ui.Text(c, st.Item.LocalizedDesc()).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

		// 第三行
		ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
			metaText := ""
			metaCol := p.TextMuted
			if st.Installed && st.InstallPath != "" {
				metaText = st.InstallPath
				metaCol = p.TextSecondary
			} else if st.InstallCmd != "" {
				metaText = "$ " + st.InstallCmd
				metaCol = p.Accent.Alpha(0.85)
			}
			if metaText != "" {
				ui.Text(c, metaText).Grow(1).MinWidth(200).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(metaCol).Direction(ui.LeftToRight).SingleLine()
			} else {
				ui.Spacer(c)
			}

			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
				if !st.Installed {
					if st.InstallCmd != "" {
						if uikit.RenderPrimaryAction(c, p, rk+"-inst", uikit.IconDownload, i18n.T("t_env_store_btn_install")) {
							m.StoreInstallItem(curEnv, st)
						}
						uikit.RenderCopyPillButton(c, p, rk+"-cp", i18n.T("t_env_btn_copy_cmd"), st.Item.Name, st.InstallCmd, m.copyToClipboard)
					}
				} else {
					if st.CanSwitch {
						if uikit.RenderPillButton(c, p, rk+"-sw", uikit.IconSwitch, i18n.T("t_env_store_btn_switch"), true) {
							m.StoreSwitchVersion(st)
						}
					}
					if st.CanUpgrade {
						if st.HasUpdate {
							if uikit.RenderPrimaryAction(c, p, rk+"-upd", uikit.IconArrowUp, i18n.T("t_env_store_btn_upgrade")) {
								m.StoreUpgradeItem(curEnv, st)
							}
						} else {
							if uikit.RenderPillButton(c, p, rk+"-upd", uikit.IconArrowUp, i18n.T("t_env_store_btn_upgrade"), false) {
								m.StoreUpgradeItem(curEnv, st)
							}
						}
					}
					if st.CanClean {
						if uikit.RenderPillButton(c, p, rk+"-cln", uikit.IconArchive, i18n.T("t_env_store_btn_clean"), false) {
							m.StoreRequestCleanItem(curEnv, st)
						}
					}
					if st.CanUninstall {
						if uikit.RenderPillButton(c, p, rk+"-uninst", uikit.IconTrash, i18n.T("t_env_store_btn_uninstall"), false) {
							m.StoreRequestUninstallItem(curEnv, st)
						}
					}
					if isWin && st.InstallPath != "" {
						if uikit.RenderPillButton(c, p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
							m.openLocalPathInExplorer(st.InstallPath)
						}
					}
				}
				if st.Item.Homepage != "" {
					if uikit.RenderPillButton(c, p, rk+"-web", uikit.IconExternalLink, i18n.T("t_env_store_btn_homepage"), false) {
						m.openExternalURL(st.Item.Name, st.Item.Homepage)
					}
				}
			})
		})
	})
}
