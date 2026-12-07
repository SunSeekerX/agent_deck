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

// renderRuntimeGlobalPackagesPanel 渲染选中开发语言的「全局包管理」视图
func (m *Module) renderRuntimeGlobalPackagesPanel(p uikit.Palette, curEnv envscan.Environment, group envmgr.RuntimeGroup, verKey func() envVersionsKey) {
	mgrs := envmgr.RuntimeGlobalManagers(group.ID)
	if len(mgrs) == 0 {
		return
	}
	mgrID := m.activeGlobalPkgManager(group.ID)
	m.EnsureGlobalPackagesLoaded(curEnv, mgrID)
	rk := globalPkgReportKey(curEnv.ID, mgrID)

	computeGP := func(q string) (envmgr.GlobalPackagesReport, bool, bool, bool, int, string, []envmgr.GlobalPackage) {
		rep, hasRep := m.ws.GlobalPkgReports[rk]
		loading := m.ws.GlobalPkgLoading[rk]
		checkingUpd := m.ws.GlobalPkgCheckingUpd[rk]
		selectedCount := 0
		var selectedSpecs []envmgr.GlobalPkgActionSpec
		var visiblePkgs []envmgr.GlobalPackage
		for _, pkg := range rep.Packages {
			ik := globalPkgItemKey(curEnv.ID, mgrID, pkg.Name)
			if m.ws.GlobalPkgSelected[ik] {
				selectedCount++
				tv := strings.TrimSpace(m.ws.GlobalPkgTargetVer[ik])
				if tv == "" {
					tv = "latest"
				}
				selectedSpecs = append(selectedSpecs, envmgr.GlobalPkgActionSpec{Name: pkg.Name, TargetVersion: tv})
			}
			if m.ws.GlobalPkgFilter == "outdated" && !pkg.Outdated {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(pkg.Name+" "+pkg.Version+" "+pkg.LatestVersion+" "+pkg.Binaries), q) {
				continue
			}
			visiblePkgs = append(visiblePkgs, pkg)
		}
		batchPreview := envmgr.BuildGlobalPkgBatchCommand(curEnv, mgrID, selectedSpecs)
		return rep, hasRep, loading, checkingUpd, selectedCount, batchPreview, visiblePkgs
	}

	ui.Column().Style(s.Gap(9)).Children(func() {
		// 1. 顶部包管理器切换 + 检查更新 + 一键全更 + 安装新包（输入框永久挂载在 DynamicOn 外部）
		ui.Column().Style(s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
			ui.DynamicOn(verKey, func(vk envVersionsKey) {
				rep, _, loading, checkingUpd, _, _, _ := computeGP(vk.query)
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					m.renderEnvToolIcon(p, mgrID, group.Name, "", "", "", 18)
					ui.Text(i18n.T("t_env_gpkg_panel_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
					for _, mg := range mgrs {
						mid := mg.ID
						active := mgrID == mid
						bg, borderCol := p.Card, p.Border
						fg := p.TextSecondary
						wt := 500
						var hoverAttr s.Attr
						if active {
							bg, borderCol = p.AccentSoft, p.AccentBorder
							fg = p.Accent
							wt = 700
						} else {
							hoverAttr = s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong))
						}
						chip := ui.ButtonBase().Key("gpmgr-"+mid).Style(
							s.Height(24), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
							s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), hoverAttr,
						).Label(mg.Label)
						chip.Children(func() {
							m.renderEnvToolIcon(p, mid, mg.Label, "", "", "", 13)
							ui.Text(mg.Label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(wt))), s.TextColor(fg), s.SingleLine(true))
						})
						chip.OnClick(m.bodyRev.Action(func() {
							m.ws.GlobalPkgMgrByRT[group.ID] = mid
							m.EnsureGlobalPackagesLoaded(curEnv, mid)
						}))
					}
					ui.Spacer()
					updLbl := i18n.T("t_env_gpkg_btn_check_outdated")
					if checkingUpd {
						updLbl = i18n.T("t_env_store_checking_upd")
					}
					m.renderEnvSubTabWithLoading(p, "gp-chk-"+mgrID, uikit.IconArrowUp, updLbl, checkingUpd, checkingUpd, func() {
						m.CheckGlobalPackagesOutdatedAsync(curEnv, mgrID)
					})
					refLbl := i18n.T("t_env_gpkg_btn_refresh")
					if loading {
						refLbl = i18n.T("t_env_badge_scanning")
					}
					m.renderEnvSubTabWithLoading(p, "gp-ref-"+mgrID, uikit.IconRefresh, refLbl, loading, loading, func() {
						m.LoadGlobalPackagesAsync(curEnv, mgrID, true)
					})
					if len(rep.Packages) > 0 {
						uikit.RenderPrimaryAction(p, "gp-updall-"+mgrID, uikit.IconBolt, i18n.T("t_env_gpkg_btn_upgrade_all"), func() {
							m.RequestUpgradeAllGlobalPackagesToLatest(curEnv, mgrID)
						})
					}
				})
			})

			// 快捷安装新全局包输入行（永久挂载不失焦）
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
				box.Children(func() {
					ui.TextInputBase(uikit.BindString(&m.ws.GlobalPkgInstallDraft)).
						Placeholder(i18n.T("t_env_gpkg_install_placeholder")).Key("gp-install-in-"+mgrID).
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
						Label(i18n.T("t_env_gpkg_install_aria"))
				})
				uikit.RenderPillButton(p, "gp-install-btn-"+mgrID, uikit.IconPlus, i18n.T("t_env_gpkg_btn_install_new"), true, func() {
					m.InstallNewGlobalPackageFromDraft(curEnv, mgrID)
				})
			})

			// 勾选批量控制条 + 过滤芯片 + 执行已选变更
			ui.DynamicOn(verKey, func(vk envVersionsKey) {
				rep, _, _, checkingUpd, selectedCount, batchPreview, _ := computeGP(vk.query)
				if len(rep.Packages) > 0 {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						uikit.RenderToggleChip(p, "gpf-all", i18n.Tf("t_env_gpkg_filter_all", i18n.Args{"count": len(rep.Packages)}), m.ws.GlobalPkgFilter == "all", func() {
							m.ws.GlobalPkgFilter = "all"
							m.bodyRev.Bump()
						})
						outChipLbl := i18n.Tf("t_env_gpkg_filter_outdated", i18n.Args{"count": rep.OutdatedCount})
						if !rep.CheckedUpdate || checkingUpd {
							if checkingUpd {
								outChipLbl = i18n.T("t_env_gpkg_filter_outdated_checking")
							} else {
								outChipLbl = i18n.T("t_env_gpkg_filter_outdated_unchecked")
							}
						}
						uikit.RenderToggleChip(p, "gpf-out", outChipLbl, m.ws.GlobalPkgFilter == "outdated", func() {
							m.ws.GlobalPkgFilter = "outdated"
							if !rep.CheckedUpdate && !checkingUpd && len(rep.Packages) > 0 {
								m.checkGlobalPackagesOutdatedAsync(curEnv, mgrID, false)
							}
							m.bodyRev.Bump()
						})
						uikit.RenderPillButton(p, "gp-sel-all-"+mgrID, uikit.IconCheck, i18n.T("t_env_gpkg_btn_select_all"), false, func() {
							m.SelectAllGlobalPackages(curEnv, mgrID, false)
							m.bodyRev.Bump()
						})
						if rep.OutdatedCount > 0 {
							uikit.RenderPillButton(p, "gp-sel-out-"+mgrID, uikit.IconArrowUp, i18n.Tf("t_env_gpkg_btn_select_outdated", i18n.Args{"count": rep.OutdatedCount}), false, func() {
								m.SelectAllGlobalPackages(curEnv, mgrID, true)
								m.bodyRev.Bump()
							})
						}
						if selectedCount > 0 {
							uikit.RenderPillButton(p, "gp-sel-clr-"+mgrID, uikit.IconClose, i18n.T("t_env_gpkg_btn_clear_sel"), false, func() {
								m.ClearGlobalPackageSelection(curEnv, mgrID)
								m.bodyRev.Bump()
							})
						}
						ui.Spacer()
						if selectedCount > 0 {
							uikit.RenderDangerAction(p, "gp-uninst-sel-"+mgrID, uikit.IconTrash, i18n.Tf("t_env_gpkg_btn_uninstall_selected", i18n.Args{"count": selectedCount}), func() {
								m.RequestUninstallSelectedGlobalPackages(curEnv, mgrID)
							})
							uikit.RenderPrimaryAction(p, "gp-apply-sel-"+mgrID, uikit.IconTerminal, i18n.Tf("t_env_gpkg_btn_apply_selected", i18n.Args{"count": selectedCount}), func() {
								m.RequestApplySelectedGlobalPackages(curEnv, mgrID)
							})
						}
					})

					if batchPreview != "" {
						ui.Row().Style(s.Width(s.Fill), s.Padding(5, 9), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text("$ "+batchPreview).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
							uikit.RenderCopyIconButton(p, "gp-batch-cp-"+mgrID, i18n.T("t_env_btn_copy_cmd"), batchPreview, m.copyToClipboard)
						})
					}
				}
			})
		})

		// 1.5 + 2. 加载卡、异常提示与已安装全局包列表卡片
		ui.DynamicOn(verKey, func(vk envVersionsKey) {
			rep, hasRep, loading, checkingUpd, _, _, visiblePkgs := computeGP(vk.query)
			if checkingUpd {
				elSec := fmt.Sprintf("%.1f", float64(m.ws.GlobalPkgUpdElapsedMs[rk])/1000.0)
				cmdLine := firstNonEmpty(m.ws.GlobalPkgUpdCmd[rk], defaultGlobalOutdatedCmdHint(curEnv, mgrID))
				uikit.RenderBusyLoadingCard(
					p, "gp-upd-busy-"+mgrID,
					i18n.T("t_env_gpkg_checking_outdated"),
					"",
					"$ "+cmdLine,
					i18n.Tf("t_env_store_checking_upd_elapsed", i18n.Args{"sec": elSec}),
					false, 0,
					i18n.T("t_env_versions_btn_cancel_fetch"),
					func() { m.CancelGlobalPackagesOutdatedCheck(curEnv, mgrID) },
				)
			} else if loading && !hasRep {
				uikit.RenderBusyLoadingCard(p, "gp-list-busy-"+mgrID, i18n.T("t_env_gpkg_loading_list"), "", "", "", false, 0, "", nil)
				return
			}

			if rep.Error != "" && len(rep.Packages) == 0 {
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 13), s.Radius(9), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(rep.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
				})
				return
			}

			if rep.UpdateError != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 13), s.Radius(9), s.Background(p.WarningSoft), s.Gap(8)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(rep.UpdateError).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
				})
			}

			ui.Column().Style(s.Padding(11, 14), s.Gap(7), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				if len(visiblePkgs) == 0 {
					emptyMsg := i18n.T("t_env_gpkg_empty")
					if len(rep.Packages) > 0 && m.ws.GlobalPkgFilter == "outdated" {
						switch {
						case checkingUpd:
							emptyMsg = i18n.T("t_env_gpkg_checking_outdated")
						case rep.CheckedUpdate:
							emptyMsg = i18n.Tf("t_env_gpkg_all_up_to_date", i18n.Args{"count": len(rep.Packages)})
						default:
							emptyMsg = i18n.T("t_env_gpkg_not_checked_hint")
						}
					}
					ui.Text(emptyMsg).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(12))
					return
				}
				for idx, pkg := range visiblePkgs {
					m.renderGlobalPackageRow(p, curEnv, mgrID, pkg, idx)
				}
			})
		})
	})
}

func (m *Module) renderGlobalPackageRow(p uikit.Palette, curEnv envscan.Environment, mgrID string, pkg envmgr.GlobalPackage, idx int) {
	ik := globalPkgItemKey(curEnv.ID, mgrID, pkg.Name)
	vk := curEnv.ID + ":" + globalPkgVerKey(mgrID, pkg.Name)
	rowKey := fmt.Sprintf("gpkg-%s-%d", mgrID, idx)
	checked := m.ws.GlobalPkgSelected[ik]
	expanded := m.ws.GlobalPkgVerExpanded == vk
	verLoading := m.ws.GlobalPkgVerLoading[vk]
	verOpts := m.ws.GlobalPkgVerOpts[vk]

	targetVal := m.ws.GlobalPkgTargetVer[ik]
	if targetVal == "" {
		if pkg.Outdated && pkg.LatestVersion != "" {
			targetVal = pkg.LatestVersion
		} else {
			targetVal = "latest"
		}
		m.ws.GlobalPkgTargetVer[ik] = targetVal
	}

	bg := p.SurfaceSub
	borderCol := p.Border
	if checked {
		borderCol = p.AccentBorder
		bg = p.AccentSoft.Alpha(0.28)
	} else if pkg.Outdated {
		borderCol = p.Warning.Alpha(0.35)
	}

	ui.Column().Key(rowKey).Style(s.Width(s.Fill), s.Padding(8, 11), s.Gap(6), s.Radius(9), s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			cbBg, cbBorder := p.Card, p.BorderStrong
			if checked {
				cbBg, cbBorder = p.Accent, p.Accent
			}
			cb := ui.ButtonBase().Key(rowKey+"-cb").Style(
				uikit.SizeAttr(18, 18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Background(cbBg), s.BorderWidth(1), s.BorderColor(cbBorder),
			).Label(pkg.Name)
			cb.Children(func() {

				if checked {

					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), s.TextColor(p.AccentText))
				}
			})
			cb.OnClick(m.bodyRev.Action(func() {
				m.ws.GlobalPkgSelected[ik] = !checked
			}))

			ui.Column().Style(s.Grow(1), s.MinWidth(170), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(pkg.Name).Style(s.FontSize(p.FS(12.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(p.Text)).Direction(ui.LeftToRight)
					if pkg.Outdated && pkg.LatestVersion != "" && pkg.Version != "" {
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_badge_ver_arrow", i18n.Args{
							"cur":  strings.TrimPrefix(pkg.Version, "v"),
							"next": strings.TrimPrefix(pkg.LatestVersion, "v"),
						}))
					} else {
						if pkg.Version != "" {
							uikit.RenderTinyTag(p, p.Card, p.TextSecondary, "v"+strings.TrimPrefix(pkg.Version, "v"))
						}
						if pkg.Outdated && pkg.LatestVersion != "" {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_store_badge_update_avail", i18n.Args{"ver": strings.TrimPrefix(pkg.LatestVersion, "v")}))
						}
					}
				})
				if pkg.Binaries != "" {

					ui.Text("bin: "+pkg.Binaries).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
				}
			})

			ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {

				ui.Text(i18n.T("t_env_gpkg_target_ver_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
				changed := false
				verSig := uikit.BindString(&targetVal, func(v string) {
					m.ws.GlobalPkgTargetVer[ik] = v
					m.ws.GlobalPkgSelected[ik] = true
					changed = true
				})

				box := ui.Row().Style(s.Width(112), s.Height(26), s.Padding(0, 7), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight)
				box.Children(func() {
					ui.TextInputBase(verSig).
						Placeholder("latest").
						OnSubmit(uikit.Action(func() { changed = false })).
						Key(rowKey+"-verin").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
						Label(pkg.Name).
						OnFocus(func(in bool) {
							if !in && changed {
								changed = false
								m.bodyRev.Bump()
							}
						})
				})

				m.renderEnvSubTabWithLoading(p, rowKey+"-pick", uikit.IconChevronDown, i18n.T("t_env_gpkg_btn_pick_ver"), expanded, verLoading, func() {
					m.ToggleFetchGlobalPackageVersions(mgrID, pkg.Name)
				})
				uikit.RenderPillButton(p, rowKey+"-apply", uikit.IconDownload, i18n.T("t_env_gpkg_btn_apply_one"), pkg.Outdated, func() {
					m.ApplySingleGlobalPackage(curEnv, mgrID, pkg.Name)
				})

				uikit.RenderPillButton(p, rowKey+"-rm", uikit.IconTrash, i18n.T("t_env_store_btn_uninstall"), false, func() {
					m.RequestUninstallGlobalPackage(curEnv, mgrID, pkg.Name)
				})

			})
		})

		if expanded {

			ui.Column().Style(s.Width(s.Fill), s.Padding(7, 9), s.Gap(5), s.Radius(7), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				if verLoading {
					ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
						uikit.RenderLoadingDots(rowKey+"-vld", p.Accent, 3)

						ui.Text(i18n.T("t_env_gpkg_loading_vers")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
					})
				} else if len(verOpts) == 0 {

					ui.Text(i18n.T("t_env_gpkg_no_vers")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
				} else {
					ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {

						ui.Text(i18n.T("t_env_gpkg_pick_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
						for vi, opt := range verOpts {
							o := opt
							active := strings.EqualFold(strings.TrimSpace(m.ws.GlobalPkgTargetVer[ik]), o.Value)
							uikit.RenderToggleChip(p, fmt.Sprintf("%s-vopt-%d", rowKey, vi), o.Label, active, func() {
								m.ws.GlobalPkgTargetVer[ik] = o.Value
								m.ws.GlobalPkgSelected[ik] = true
								m.bodyRev.Bump()
							})

						}
					})
				}
			})
		}
	})
}
