package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type envStoreKey struct {
	rev          uint64
	headerRev    uint64
	category     string
	bundleID     string
	statusFilter string
	query        string
	scanning     bool
	checkingUpd  bool
	updElapsed   int64
	itemCount    int
	locale       string
}

// 页签 6：全能开发者工具商店（8 大分类 + 5 场景套装 + 装/切/更/卸/清全生命周期管理）
func (m *Module) renderEnvStoreTab(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	m.EnsureDevStoreScanned(curEnv, rep)
	isWin := curEnv.Kind == envscan.KindWindows
	cats := envmgr.DevStoreCategories()
	bundles := envmgr.DevStoreBundles()

	storeKey := func() envStoreKey {
		m.bodyRev.Track()
		m.headerRev.Track()
		uikit.TrackQuery()
		stRep := m.ws.StoreReports[curEnv.ID]
		return envStoreKey{
			rev:          m.bodyRev.Peek(),
			headerRev:    m.headerRev.Peek(),
			category:     m.ws.StoreCategory,
			bundleID:     m.ws.StoreBundleID,
			statusFilter: m.ws.StoreStatusFilter,
			query:        m.moduleQuery(),
			scanning:     m.ws.StoreScanning[curEnv.ID],
			checkingUpd:  m.ws.StoreCheckingUpd[curEnv.ID],
			updElapsed:   m.ws.StoreUpdElapsedMs[curEnv.ID],
			itemCount:    len(stRep.Items),
			locale:       i18n.Active(),
		}
	}

	computeStore := func(q string) (
		storeRep envmgr.DevStoreReport,
		hasStore bool,
		activeBundle *envmgr.DevStoreBundle,
		catTotal map[string]int,
		catInst map[string]int,
		totalInstalled, totalMissing, totalUpdatable int,
		bundleMissing []envmgr.DevStoreStatus,
		filtered []envmgr.DevStoreStatus,
	) {
		storeRep, hasStore = m.ws.StoreReports[curEnv.ID]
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
		catTotal = map[string]int{}
		catInst = map[string]int{}
		filtered = make([]envmgr.DevStoreStatus, 0, len(storeRep.Items))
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
		return
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		// 1. 顶部工具栏 + 加载/查更新状态卡
		ui.DynamicOn(storeKey, func(sk envStoreKey) {
			curRep, _ := m.currentEnvReport()
			storeRep, hasStore, activeBundle, _, _, totalInstalled, totalMissing, totalUpdatable, bundleMissing, _ := computeStore(sk.query)
			scanning := sk.scanning
			checkingUpd := sk.checkingUpd

			ui.Column().Style(s.Padding(9, 12), s.Gap(7), s.Radius(11), s.NoShrink(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_env_store_bundles_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary), s.NoShrink(true))
					uikit.RenderToggleChip(p, "st-bnd-all", i18n.T("t_env_store_bundle_all"), m.ws.StoreBundleID == "", func() {
						m.ws.StoreBundleID = ""
						m.bodyRev.Bump()
					})
					for _, b := range bundles {
						bid := b.ID
						uikit.RenderToggleChip(p, "st-bnd-"+bid, i18n.T(b.LabelKey), m.ws.StoreBundleID == bid, func() {
							if m.ws.StoreBundleID == bid {
								m.ws.StoreBundleID = ""
							} else {
								m.ws.StoreBundleID = bid
								m.ws.StoreCategory = "all"
							}
							m.bodyRev.Bump()
						})
					}
					ui.Spacer()
					updLbl := i18n.T("t_env_store_btn_check_upd")
					if checkingUpd {
						updLbl = i18n.T("t_env_store_checking_upd")
					}
					m.renderEnvSubTabWithLoading(p, "st-chk-upd", uikit.IconArrowUp, updLbl, checkingUpd, checkingUpd, func() {
						m.CheckDevStoreUpgradesAsync(curEnv)
					})
					rescanLbl := i18n.T("t_env_store_btn_rescan")
					if scanning {
						rescanLbl = i18n.T("t_env_badge_scanning")
					}
					m.renderEnvSubTabWithLoading(p, "st-rescan", uikit.IconRefresh, rescanLbl, scanning, scanning, func() {
						m.ScanDevStoreAsync(curEnv, curRep, true)
					})
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					uikit.RenderToggleChip(p, "st-f-all", i18n.Tf("t_env_store_filter_all", i18n.Args{"count": len(storeRep.Items)}), m.ws.StoreStatusFilter == "all", func() {
						m.ws.StoreStatusFilter = "all"
						m.bodyRev.Bump()
					})
					uikit.RenderToggleChip(p, "st-f-inst", i18n.Tf("t_env_store_filter_installed", i18n.Args{"count": totalInstalled}), m.ws.StoreStatusFilter == "installed", func() {
						m.ws.StoreStatusFilter = "installed"
						m.bodyRev.Bump()
					})
					uikit.RenderToggleChip(p, "st-f-miss", i18n.Tf("t_env_store_filter_missing", i18n.Args{"count": totalMissing}), m.ws.StoreStatusFilter == "missing", func() {
						m.ws.StoreStatusFilter = "missing"
						m.bodyRev.Bump()
					})
					uikit.RenderToggleChip(p, "st-f-upd", i18n.Tf("t_env_store_filter_updatable", i18n.Args{"count": totalUpdatable}), m.ws.StoreStatusFilter == "updatable", func() {
						m.ws.StoreStatusFilter = "updatable"
						m.bodyRev.Bump()
					})
					if activeBundle != nil {
						ui.Spacer()
						ui.Text(i18n.T(activeBundle.DescKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
						if len(bundleMissing) > 0 {
							bnd := *activeBundle
							uikit.RenderPrimaryAction(p, "st-bnd-batch", uikit.IconDownload, i18n.Tf("t_env_store_btn_bundle_install", i18n.Args{"count": len(bundleMissing)}), func() {
								m.StoreRequestInstallBundleMissing(curEnv, bnd, bundleMissing)
							})
						} else {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_env_store_bundle_all_ready"))
						}
					}
				})
			})

			if checkingUpd {
				elSec := fmt.Sprintf("%.1f", float64(sk.updElapsed)/1000.0)
				cmdLine := firstNonEmpty(m.ws.StoreUpdCmd[curEnv.ID], "winget upgrade --disable-interactivity")
				uikit.RenderBusyLoadingCard(
					p, "st-upd-busy",
					i18n.T("t_env_store_checking_upd"),
					i18n.T("t_env_store_checking_upd_desc"),
					"$ "+cmdLine,
					i18n.Tf("t_env_store_checking_upd_elapsed", i18n.Args{"sec": elSec}),
					false, 0,
					i18n.T("t_env_versions_btn_cancel_fetch"),
					func() { m.CancelDevStoreUpgradeCheck(curEnv) },
				)
			} else if scanning && !hasStore {
				uikit.RenderBusyLoadingCard(p, "st-scan-busy", i18n.T("t_env_badge_scanning"), i18n.T("t_env_store_scanning_desc"), "", "", false, 0, "", nil)
			}
		})

		// 2. 主体左右分栏（两侧 ScrollView 永久挂载在 DynamicOn 外部）
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			ui.Column().Style(s.Width(188), s.NoShrink(true), s.MinHeight(0), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.Overflow(s.Clip)).Children(func() {
				ui.DynamicOn(storeKey, func(sk envStoreKey) {
					storeRep, _, _, _, _, totalInstalled, _, _, _, _ := computeStore(sk.query)
					ui.Row().Style(s.Padding(8, 10), s.Align(s.Center), s.Gap(6), s.Background(p.SurfaceSub)).Children(func() {
						ui.Text(i18n.T("t_env_store_cat_header")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						if sk.scanning || sk.checkingUpd {
							uikit.RenderLoadingDots("st-cat-ld", p.Accent, 3)
						} else {
							ui.Textf("%d/%d", totalInstalled, len(storeRep.Items)).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
						}
					})
					if sk.scanning || sk.checkingUpd {
						uikit.RenderIndeterminateBar(p, "st-cat-bar", p.Accent, 1.5)
					} else {
						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					}
				})

				ui.ScrollView().Key("env-store-cat-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Padding(5), s.Gap(3)).Children(func() {
						ui.DynamicOn(storeKey, func(sk envStoreKey) {
							storeRep, _, _, catTotal, catInst, totalInstalled, _, _, _, _ := computeStore(sk.query)
							m.renderStoreCatNavItem(p, "all", i18n.T("t_env_store_cat_all"), totalInstalled, len(storeRep.Items))
							for _, cat := range cats {
								m.renderStoreCatNavItem(p, cat.ID, i18n.T(cat.LabelKey), catInst[cat.ID], catTotal[cat.ID])
							}
						})
					})
				})
			})

			ui.ScrollView().Key("env-store-list-scroll").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				ui.Column().Selectable().Style(s.Gap(8), s.Padding(0, 2, 16, 0)).Children(func() {
					ui.DynamicOn(storeKey, func(sk envStoreKey) {
						curRep, _ := m.currentEnvReport()
						_, hasStore, _, _, _, _, _, _, _, filtered := computeStore(sk.query)
						if sk.scanning && !hasStore {
							return
						}
						if len(filtered) == 0 {
							ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Padding(36), s.Gap(8)).Children(func() {
								ui.Text(i18n.T("t_env_store_empty")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
							})
							return
						}
						for _, item := range filtered {
							m.renderDevStoreCard(p, curEnv, curRep, item, isWin)
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderStoreCatNavItem(p uikit.Palette, catID, label string, installed, total int) {
	sel := m.ws.StoreCategory == catID || (catID == "all" && m.ws.StoreCategory == "")
	var stateStyle s.Attr
	if sel {
		stateStyle = s.Of(s.Background(p.CardSelected), s.BorderWidth(1), s.BorderColor(p.BorderAccent))
	} else {
		stateStyle = s.Of(s.BorderWidth(1), s.BorderColor(s.Transparent), s.Hover(s.Background(p.SurfaceSub)))
	}
	btn := ui.ButtonBase().Key("stcat-"+catID).Style(
		s.Width(s.Fill), s.Padding(7, 8), s.Radius(8), s.Align(s.Center), s.Gap(6), s.Justify(s.Start), s.Cursor(s.CursorPointer),
		stateStyle,
	).Label(label)
	btn.Children(func() {
		fg := p.TextSecondary
		ic := p.TextMuted
		w := 500
		if sel {
			fg = p.Accent
			ic = p.Accent
			w = 700
		}

		ui.Icon(uikit.EnvStoreCategoryIcon(catID)).Style(uikit.SizeAttr(13, 13), s.TextColor(ic), s.NoShrink(true))

		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(w))), s.TextColor(fg), s.Grow(1), s.SingleLine(true))
		tagBg, tagFg := p.SurfaceSub, p.TextMuted
		if installed > 0 && installed == total {
			tagBg, tagFg = p.SuccessSoft, p.Success
		} else if installed > 0 {
			tagBg, tagFg = p.AccentSoft, p.Accent
		}
		uikit.RenderTinyTag(p, tagBg, tagFg, fmt.Sprintf("%d/%d", installed, total))
	})
	btn.OnClick(m.bodyRev.Action(func() {
		m.ws.StoreCategory = catID
	}))
}

func (m *Module) renderDevStoreCard(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, st envmgr.DevStoreStatus, isWin bool) {
	rk := "stitem-" + st.Item.ID
	borderCol := p.Border
	bg := p.Card
	if st.HasUpdate {
		borderCol = p.Warning.Alpha(0.45)
	} else if st.Installed {
		borderCol = p.Success.Alpha(0.28)
	}

	ui.Column().Key(rk).Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(6), s.Radius(10), s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.ShadowCard})).Children(func() {
		// 第一行
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			dotCol := p.TextMuted
			if st.HasUpdate {
				dotCol = p.Warning
			} else if st.Installed {
				dotCol = p.Success
			}
			m.renderEnvToolIcon(p, st.Item.ID, st.Item.Name, "", st.Item.Homepage, envStoreStatusExePath(st), 26)

			ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))

			ui.Text(st.Item.Name).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			if st.Item.Recommended {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_env_store_tag_recommended"))
			}
			if st.Installed && st.Item.RuntimeID != "" && st.Item.ID == st.Item.RuntimeID {
				if mgr := shortRuntimeManagerLabel(runtimeManagerForID(rep, st.Item.RuntimeID)); mgr != "" {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_env_versions_managed_by", i18n.Args{"mgr": mgr}))
				} else if st.CanSwitch {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_env_store_tag_multiver"))
				}
			} else if st.CanSwitch {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_env_store_tag_multiver"))
			}
			if st.Item.WingetID != "" && isWin {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, st.Item.WingetID)
			}
			ui.Spacer()
			if st.HasUpdate && st.AvailableVer != "" {
				if st.Version != "" {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_badge_ver_arrow", i18n.Args{
						"cur":  strings.TrimPrefix(st.Version, "v"),
						"next": strings.TrimPrefix(st.AvailableVer, "v"),
					}))
				} else {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_store_badge_update_avail", i18n.Args{"ver": strings.TrimPrefix(st.AvailableVer, "v")}))
				}
			} else if st.Installed {
				verLbl := i18n.T("t_env_tag_installed")
				if st.Version != "" {
					verLbl = i18n.Tf("t_env_store_badge_installed_ver", i18n.Args{"ver": st.Version})
				}
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, verLbl)
			} else {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_store_badge_not_installed"))
			}
		})

		// 第二行

		ui.Text(st.Item.LocalizedDesc()).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

		// 第三行
		ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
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

				ui.Text(metaText).Style(s.Grow(1), s.MinWidth(200), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(metaCol), s.SingleLine(true)).Direction(ui.LeftToRight)
			} else {
				ui.Spacer()
			}

			ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if !st.Installed {
					if st.InstallCmd != "" {
						uikit.RenderPrimaryAction(p, rk+"-inst", uikit.IconDownload, i18n.T("t_env_store_btn_install"), func() {
							m.StoreInstallItem(curEnv, st)
						})

						uikit.RenderCopyPillButton(p, rk+"-cp", i18n.T("t_env_btn_copy_cmd"), st.Item.Name, st.InstallCmd, m.copyToClipboard)
					}
				} else {
					if st.CanSwitch {
						uikit.RenderPillButton(p, rk+"-sw", uikit.IconSwitch, i18n.T("t_env_store_btn_switch"), true, func() {
							m.StoreSwitchVersion(st)
						})

					}
					if st.CanUpgrade {
						if st.HasUpdate {
							uikit.RenderPrimaryAction(p, rk+"-upd", uikit.IconArrowUp, i18n.T("t_env_store_btn_upgrade"), func() {
								m.StoreUpgradeItem(curEnv, st)
							})

						} else {
							uikit.RenderPillButton(p, rk+"-upd", uikit.IconArrowUp, i18n.T("t_env_store_btn_upgrade"), false, func() {
								m.StoreUpgradeItem(curEnv, st)
							})

						}
					}
					if st.CanClean {
						uikit.RenderPillButton(p, rk+"-cln", uikit.IconArchive, i18n.T("t_env_store_btn_clean"), false, func() {
							m.StoreRequestCleanItem(curEnv, st)
						})

					}
					if st.CanUninstall {
						uikit.RenderPillButton(p, rk+"-uninst", uikit.IconTrash, i18n.T("t_env_store_btn_uninstall"), false, func() {
							m.StoreRequestUninstallItem(curEnv, st)
						})

					}
					if isWin && st.InstallPath != "" {
						uikit.RenderPillButton(p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
							m.openLocalPathInExplorer(st.InstallPath)
						})

					}
				}
				if st.Item.Homepage != "" {
					uikit.RenderPillButton(p, rk+"-web", uikit.IconExternalLink, i18n.T("t_env_store_btn_homepage"), false, func() {
						m.openExternalURL(st.Item.Name, st.Item.Homepage)
					})

				}
			})
		})
	})
}
