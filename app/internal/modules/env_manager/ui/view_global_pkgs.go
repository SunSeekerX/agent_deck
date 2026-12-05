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

// renderRuntimeGlobalPackagesPanel 渲染选中开发语言的「全局包管理」视图
func (m *Module) renderRuntimeGlobalPackagesPanel(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, group envmgr.RuntimeGroup) {
	mgrs := envmgr.RuntimeGlobalManagers(group.ID)
	if len(mgrs) == 0 {
		return
	}
	mgrID := m.activeGlobalPkgManager(group.ID)
	m.EnsureGlobalPackagesLoaded(curEnv, mgrID)

	rk := globalPkgReportKey(curEnv.ID, mgrID)
	rep, hasRep := m.ws.GlobalPkgReports[rk]
	loading := m.ws.GlobalPkgLoading[rk]
	checkingUpd := m.ws.GlobalPkgCheckingUpd[rk]

	selectedCount := 0
	var selectedSpecs []envmgr.GlobalPkgActionSpec
	var visiblePkgs []envmgr.GlobalPackage
	q := m.moduleQuery()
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

	ui.Column(c).Gap(9).Children(func() {
		// 1. 顶部包管理器切换 + 检查更新 + 一键全更 + 安装新包
		ui.Column(c).Padding(11, 14).Gap(8).Radius(11).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				m.renderEnvToolIcon(c, p, mgrID, group.Name, "", "", "", 18)
				ui.Text(c, i18n.T("t_env_gpkg_panel_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
				for _, mg := range mgrs {
					mid := mg.ID
					active := mgrID == mid
					chip := ui.ButtonBase(c.Key("gpmgr-"+mid)).Height(24).Padding(0, 8).Radius(99).
						AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(mg.Label).Shrink(0)
					if active {
						chip.Background(p.AccentSoft).Border(1, p.AccentBorder)
					} else if chip.Hovered() {
						chip.Background(p.SurfaceSub).Border(1, p.BorderStrong)
					} else {
						chip.Background(p.Card).Border(1, p.Border)
					}
					fg := p.TextSecondary
					wt := 500
					if active {
						fg = p.Accent
						wt = 700
					}
					chip.Children(func() {
						m.renderEnvToolIcon(c, p, mid, mg.Label, "", "", "", 13)
						ui.Text(c, mg.Label).FontSize(p.FS(11)).FontWeight(p.FW(wt)).TextColor(fg).SingleLine()
					})
					if chip.Clicked() {
						m.ws.GlobalPkgMgrByRT[group.ID] = mid
						m.EnsureGlobalPackagesLoaded(curEnv, mid)
					}
				}
				ui.Spacer(c)
				updLbl := i18n.T("t_env_gpkg_btn_check_outdated")
				if checkingUpd {
					updLbl = i18n.T("t_env_store_checking_upd")
				}
				if m.renderEnvSubTabWithLoading(c, p, "gp-chk-"+mgrID, uikit.IconArrowUp, updLbl, checkingUpd, checkingUpd) {
					m.CheckGlobalPackagesOutdatedAsync(curEnv, mgrID)
				}
				refLbl := i18n.T("t_env_gpkg_btn_refresh")
				if loading {
					refLbl = i18n.T("t_env_badge_scanning")
				}
				if m.renderEnvSubTabWithLoading(c, p, "gp-ref-"+mgrID, uikit.IconRefresh, refLbl, loading, loading) {
					m.LoadGlobalPackagesAsync(curEnv, mgrID, true)
				}
				if len(rep.Packages) > 0 {
					if uikit.RenderPrimaryAction(c, p, "gp-updall-"+mgrID, uikit.IconBolt, i18n.T("t_env_gpkg_btn_upgrade_all")) {
						m.RequestUpgradeAllGlobalPackagesToLatest(curEnv, mgrID)
					}
				}
			})

			// 快捷安装新全局包输入行
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				box := ui.Row(c).Grow(1).MinWidth(0).Height(30).Padding(0, 9).Radius(7).
					Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
				box.Children(func() {
					ui.TextInputBase(c.Key("gp-install-in-"+mgrID), &m.ws.GlobalPkgInstallDraft).
						Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder(i18n.T("t_env_gpkg_install_placeholder")).Label(i18n.T("t_env_gpkg_install_aria"))
				})
				if uikit.RenderPillButton(c, p, "gp-install-btn-"+mgrID, uikit.IconPlus, i18n.T("t_env_gpkg_btn_install_new"), true) {
					m.InstallNewGlobalPackageFromDraft(curEnv, mgrID)
				}
			})

			// 勾选批量控制条 + 过滤芯片 + 执行已选变更
			if len(rep.Packages) > 0 {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					if uikit.RenderToggleChip(c, p, "gpf-all", i18n.Tf("t_env_gpkg_filter_all", i18n.Args{"count": len(rep.Packages)}), m.ws.GlobalPkgFilter == "all") {
						m.ws.GlobalPkgFilter = "all"
					}
					outChipLbl := i18n.Tf("t_env_gpkg_filter_outdated", i18n.Args{"count": rep.OutdatedCount})
					if !rep.CheckedUpdate || checkingUpd {
						if checkingUpd {
							outChipLbl = i18n.T("t_env_gpkg_filter_outdated_checking")
						} else {
							outChipLbl = i18n.T("t_env_gpkg_filter_outdated_unchecked")
						}
					}
					if uikit.RenderToggleChip(c, p, "gpf-out", outChipLbl, m.ws.GlobalPkgFilter == "outdated") {
						m.ws.GlobalPkgFilter = "outdated"
						if !rep.CheckedUpdate && !checkingUpd && len(rep.Packages) > 0 {
							m.checkGlobalPackagesOutdatedAsync(curEnv, mgrID, false)
						}
					}
					if uikit.RenderPillButton(c, p, "gp-sel-all-"+mgrID, uikit.IconCheck, i18n.T("t_env_gpkg_btn_select_all"), false) {
						m.SelectAllGlobalPackages(curEnv, mgrID, false)
					}
					if rep.OutdatedCount > 0 {
						if uikit.RenderPillButton(c, p, "gp-sel-out-"+mgrID, uikit.IconArrowUp, i18n.Tf("t_env_gpkg_btn_select_outdated", i18n.Args{"count": rep.OutdatedCount}), false) {
							m.SelectAllGlobalPackages(curEnv, mgrID, true)
						}
					}
					if selectedCount > 0 {
						if uikit.RenderPillButton(c, p, "gp-sel-clr-"+mgrID, uikit.IconClose, i18n.T("t_env_gpkg_btn_clear_sel"), false) {
							m.ClearGlobalPackageSelection(curEnv, mgrID)
						}
					}
					ui.Spacer(c)
					if selectedCount > 0 {
						if uikit.RenderDangerAction(c, p, "gp-uninst-sel-"+mgrID, uikit.IconTrash, i18n.Tf("t_env_gpkg_btn_uninstall_selected", i18n.Args{"count": selectedCount})) {
							m.RequestUninstallSelectedGlobalPackages(curEnv, mgrID)
						}
						if uikit.RenderPrimaryAction(c, p, "gp-apply-sel-"+mgrID, uikit.IconTerminal, i18n.Tf("t_env_gpkg_btn_apply_selected", i18n.Args{"count": selectedCount})) {
							m.RequestApplySelectedGlobalPackages(curEnv, mgrID)
						}
					}
				})

				if batchPreview != "" {
					ui.Row(c).FillWidth().Padding(5, 9).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Icon(c, uikit.IconTerminal).Size(11.5, 11.5).TextColor(p.Accent).Shrink(0)
						ui.Text(c, "$ "+batchPreview).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
						uikit.RenderCopyIconButton(c, p, "gp-batch-cp-"+mgrID, i18n.T("t_env_btn_copy_cmd"), batchPreview, m.copyToClipboard)
					})
				}
			}
		})

		// 1.5 加载或查更新状态卡
		if checkingUpd {
			elSec := fmt.Sprintf("%.1f", float64(m.ws.GlobalPkgUpdElapsedMs[rk])/1000.0)
			cmdLine := firstNonEmpty(m.ws.GlobalPkgUpdCmd[rk], defaultGlobalOutdatedCmdHint(curEnv, mgrID))
			uikit.RenderBusyLoadingCard(
				c, p, "gp-upd-busy-"+mgrID,
				i18n.T("t_env_gpkg_checking_outdated"),
				"",
				"$ "+cmdLine,
				i18n.Tf("t_env_store_checking_upd_elapsed", i18n.Args{"sec": elSec}),
				false, 0,
				i18n.T("t_env_versions_btn_cancel_fetch"),
				func() { m.CancelGlobalPackagesOutdatedCheck(curEnv, mgrID) },
			)
		} else if loading && !hasRep {
			uikit.RenderBusyLoadingCard(c, p, "gp-list-busy-"+mgrID, i18n.T("t_env_gpkg_loading_list"), "", "", "", false, 0, "", nil)
			return
		}

		if rep.Error != "" && len(rep.Packages) == 0 {
			ui.Row(c).FillWidth().Padding(10, 13).Radius(9).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
				ui.Text(c, rep.Error).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
			})
			return
		}

		if rep.UpdateError != "" {
			ui.Row(c).FillWidth().Padding(10, 13).Radius(9).Background(p.WarningSoft).Gap(8).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
				ui.Text(c, rep.UpdateError).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
			})
		}

		// 2. 已安装全局包列表卡片
		ui.Column(c).Padding(11, 14).Gap(7).Radius(11).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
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
				ui.Text(c, emptyMsg).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(12)
				return
			}
			for idx, pkg := range visiblePkgs {
				m.renderGlobalPackageRow(c, p, curEnv, mgrID, pkg, idx)
			}
		})
	})
}

func (m *Module) renderGlobalPackageRow(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, mgrID string, pkg envmgr.GlobalPackage, idx int) {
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

	ui.Column(c.Key(rowKey)).FillWidth().Padding(8, 11).Gap(6).Radius(9).
		Background(bg).Border(1, borderCol).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			cb := ui.ButtonBase(c.Key(rowKey+"-cb")).Size(18, 18).Radius(5).Center().Cursor(ui.CursorPointer).Label(pkg.Name).Shrink(0)
			if checked {
				cb.Background(p.Accent).Border(1, p.Accent)
			} else {
				cb.Background(p.Card).Border(1, p.BorderStrong)
			}
			cb.Children(func() {
				if checked {
					ui.Icon(c, uikit.IconCheck).Size(11, 11).TextColor(p.AccentText)
				}
			})
			if cb.Clicked() {
				m.ws.GlobalPkgSelected[ik] = !checked
			}

			ui.Column(c).Grow(1).MinWidth(170).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, pkg.Name).FontSize(p.FS(12.5)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(p.Text).Direction(ui.LeftToRight)
					if pkg.Outdated && pkg.LatestVersion != "" && pkg.Version != "" {
						uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_badge_ver_arrow", i18n.Args{
							"cur":  strings.TrimPrefix(pkg.Version, "v"),
							"next": strings.TrimPrefix(pkg.LatestVersion, "v"),
						}))
					} else {
						if pkg.Version != "" {
							uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, "v"+strings.TrimPrefix(pkg.Version, "v"))
						}
						if pkg.Outdated && pkg.LatestVersion != "" {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_store_badge_update_avail", i18n.Args{"ver": strings.TrimPrefix(pkg.LatestVersion, "v")}))
						}
					}
				})
				if pkg.Binaries != "" {
					ui.Text(c, "bin: "+pkg.Binaries).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
				}
			})

			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_env_gpkg_target_ver_label")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				origVal := targetVal
				box := ui.Row(c).Width(112).Height(26).Padding(0, 7).Radius(6).
					Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight).Shrink(0)
				box.Children(func() {
					ui.TextInputBase(c.Key(rowKey+"-verin"), &targetVal).
						Grow(1).MinWidth(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder("latest").Label(pkg.Name)
				})
				if targetVal != origVal {
					m.ws.GlobalPkgTargetVer[ik] = targetVal
					m.ws.GlobalPkgSelected[ik] = true
				}

				if m.renderEnvSubTabWithLoading(c, p, rowKey+"-pick", uikit.IconChevronDown, i18n.T("t_env_gpkg_btn_pick_ver"), expanded, verLoading) {
					m.ToggleFetchGlobalPackageVersions(mgrID, pkg.Name)
				}
				if uikit.RenderPillButton(c, p, rowKey+"-apply", uikit.IconDownload, i18n.T("t_env_gpkg_btn_apply_one"), pkg.Outdated) {
					m.ApplySingleGlobalPackage(curEnv, mgrID, pkg.Name)
				}
				if uikit.RenderPillButton(c, p, rowKey+"-rm", uikit.IconTrash, i18n.T("t_env_store_btn_uninstall"), false) {
					m.RequestUninstallGlobalPackage(curEnv, mgrID, pkg.Name)
				}
			})
		})

		if expanded {
			ui.Column(c).FillWidth().Padding(7, 9).Gap(5).Radius(7).Background(p.Card).Border(1, p.Border).Children(func() {
				if verLoading {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						uikit.RenderLoadingDots(c, rowKey+"-vld", p.Accent, 3)
						ui.Text(c, i18n.T("t_env_gpkg_loading_vers")).FontSize(p.FS(11)).TextColor(p.TextSecondary)
					})
				} else if len(verOpts) == 0 {
					ui.Text(c, i18n.T("t_env_gpkg_no_vers")).FontSize(p.FS(11)).TextColor(p.TextMuted)
				} else {
					ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_env_gpkg_pick_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
						for vi, opt := range verOpts {
							o := opt
							active := strings.EqualFold(strings.TrimSpace(m.ws.GlobalPkgTargetVer[ik]), o.Value)
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("%s-vopt-%d", rowKey, vi), o.Label, active) {
								m.ws.GlobalPkgTargetVer[ik] = o.Value
								m.ws.GlobalPkgSelected[ik] = true
							}
						}
					})
				}
			})
		}
	})
}
