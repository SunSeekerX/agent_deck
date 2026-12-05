package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"github.com/egoist/mygo/ui"
)

// 1. 单软件卸载确认与执行进度模态弹窗
func (m *Module) renderUninstallModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("sw-un-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			um := &m.ws.UninstallModal
			if !um.Open {
				return
			}
			back := ui.Box(c.Key("sw-un-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !um.Running {
				um.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sw-un-panel")).Selectable().Width(m.modalWidth(c, 540, 48)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_un_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				plan := softwaremgr.BuildUninstallPlan(um.Entry, um.Mode)

				panel.Children(func() {
					// 标题条
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.DangerSoft).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Danger.Alpha(0.30)).Children(func() {
						ui.Icon(c, uikit.IconTrash).Size(16, 16).TextColor(p.Danger).Shrink(0)
						ui.Text(c, i18n.Tf("t_software_un_modal_header", i18n.Args{"name": um.Entry.DisplayName})).
							FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sw-un-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !um.Running {
							um.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						// 卸载模式选择器
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_software_un_mode_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
							if um.Entry.Source == softwaremgr.SourceAppX {
								if uikit.RenderToggleChip(c, p, "sw-m-appx", i18n.T("t_software_mode_appx_user"), um.Mode == softwaremgr.UninstallAppX) && !um.Running {
									um.Mode = softwaremgr.UninstallAppX
								}
								if uikit.RenderToggleChip(c, p, "sw-m-appx-all", i18n.T("t_software_mode_appx_all"), um.Mode == softwaremgr.UninstallAppXAllUser) && !um.Running {
									um.Mode = softwaremgr.UninstallAppXAllUser
								}
							} else {
								if uikit.RenderToggleChip(c, p, "sw-m-std", i18n.T("t_software_mode_standard"), um.Mode == softwaremgr.UninstallStandard) && !um.Running {
									um.Mode = softwaremgr.UninstallStandard
								}
								if softwaremgr.SupportsQuietUninstall(um.Entry) {
									if uikit.RenderToggleChip(c, p, "sw-m-quiet", i18n.T("t_software_mode_quiet"), um.Mode == softwaremgr.UninstallQuiet) && !um.Running {
										um.Mode = softwaremgr.UninstallQuiet
									}
								}
							}
							if um.Entry.WingetID != "" {
								if uikit.RenderToggleChip(c, p, "sw-m-wg", i18n.T("t_software_mode_winget"), um.Mode == softwaremgr.UninstallWinGet) && !um.Running {
									um.Mode = softwaremgr.UninstallWinGet
								}
							}
						})

						// 命令预览框
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, i18n.T("t_software_un_cmd_preview")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1)
								if plan.RequiresElevation {
									uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_software_badge_uac_needed"))
								}
								if plan.QuietInferred {
									uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_software_badge_quiet_inferred"))
								}
							})
							ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, firstNonEmptyStr(plan.DisplayCommand, "-")).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
							})
						})

						// 卸载后自动扫描残留勾选行（原生勾选框 + 清晰左对齐文案）
						scanRow := ui.ButtonBase(c.Key("sw-un-scan-next")).FillWidth().Padding(7, 10).Radius(8).
							AlignItems(ui.Center).Justify(ui.Start).Gap(8).Background(p.SurfaceSub).Border(1, p.Border).
							Cursor(ui.CursorPointer).Label(i18n.T("t_software_un_auto_scan_leftover"))
						scanRow.Children(func() {
							box := ui.Box(c).Size(17, 17).Radius(4).Center().Shrink(0)
							if um.ScanLeftoverNext {
								box.Background(p.Accent).Border(1, p.Accent)
							} else {
								box.Background(p.Canvas).Border(1, p.BorderStrong)
							}
							box.Children(func() {
								if um.ScanLeftoverNext {
									ui.Icon(c, uikit.IconCheck).Size(11, 11).TextColor(p.AccentText)
								}
							})
							ui.Text(c, i18n.T("t_software_un_auto_scan_leftover")).FontSize(p.FS(12)).FontWeight(p.FW(500)).TextColor(p.Text).Grow(1)
						})
						if scanRow.Clicked() && !um.Running {
							um.ScanLeftoverNext = !um.ScanLeftoverNext
						}

						if um.Running {
							uikit.RenderBusyLoadingCard(c, p, "sw-un-busy",
								i18n.T("t_software_un_running_title"),
								i18n.T("t_software_un_running_desc"),
								plan.DisplayCommand, "", false, 0, "", nil)
						} else if um.Done {
							if um.Result.Error != "" {
								ui.Row(c).FillWidth().Padding(8, 10).Gap(7).Radius(8).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).Children(func() {
									ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
									ui.Text(c, um.Result.Error).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
								})
							} else if um.Result.Cancelled {
								ui.Text(c, i18n.T("t_software_toast_uninstall_cancelled")).FontSize(p.FS(12)).TextColor(p.Warning)
							} else if um.Result.StillRegistered {
								ui.Row(c).FillWidth().Padding(8, 10).Gap(7).Radius(8).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).Children(func() {
									ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
									ui.Text(c, i18n.T("t_software_un_still_registered_warn")).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
								})
							} else {
								ui.Row(c).FillWidth().Padding(8, 10).Gap(7).Radius(8).Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.35)).Children(func() {
									ui.Icon(c, uikit.IconCheck).Size(14, 14).TextColor(p.Success).Shrink(0)
									ui.Text(c, i18n.Tf("t_software_un_done_summary", i18n.Args{"ms": um.Result.ElapsedMs})).FontSize(p.FS(12)).TextColor(p.Success).Grow(1)
								})
							}
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						if um.Done && !um.Running && !um.Result.StillRegistered && !um.Result.Cancelled && um.Result.Error == "" {
							if uikit.RenderPillButton(c, p, "sw-un-go-leftover", uikit.IconSearch, i18n.T("t_software_action_scan_leftover"), false) {
								target := um.Entry
								um.Open = false
								m.OpenLeftoverScanModal(target)
							}
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sw-un-cancel", nil, i18n.T("t_modals_action_close"), false) && !um.Running {
							um.Open = false
						}
						if !um.Done && !um.Running && plan.Supported {
							if uikit.RenderDangerAction(c, p, "sw-un-start", uikit.IconTrash, i18n.T("t_software_un_btn_confirm")) {
								m.StartSingleUninstallAsync()
							}
						}
					})
				})
			})
		})
	})
}

// 2. 深度残留扫描与安全清理模态弹窗（BCUninstaller 置信度分级风格 + filelock 解锁联动）
func (m *Module) renderLeftoverModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("sw-lo-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(39).Children(func() {
			lm := &m.ws.LeftoverModal
			if !lm.Open {
				return
			}
			back := ui.Box(c.Key("sw-lo-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !lm.Scanning && !lm.Cleaning {
				lm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sw-lo-panel")).Selectable().Width(m.modalWidth(c, 680, 56)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_leftover_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				res := lm.ScanResult
				selectedCnt := 0
				var selectedBytes int64
				for _, it := range res.Items {
					if it.Selected && !it.Protected {
						selectedCnt++
						selectedBytes += max(int64(0), it.SizeBytes)
					}
				}

				panel.Children(func() {
					// 标题条
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.WarningSoft).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.35)).Children(func() {
						ui.Icon(c, uikit.IconSearch).Size(16, 16).TextColor(p.Warning).Shrink(0)
						ui.Text(c, i18n.Tf("t_software_leftover_header", i18n.Args{"name": lm.Target.DisplayName})).
							FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sw-lo-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !lm.Scanning && !lm.Cleaning {
							lm.Open = false
						}
					})

					ui.Column(c).Padding(12, 16).Gap(9).Children(func() {
						if res.Error != "" && len(res.Items) > 0 {
							ui.Scroll(c).FillWidth().MaxHeight(80).Children(func() {
								ui.Text(c, res.Error).FontSize(p.FS(11.5)).TextColor(p.Warning)
							})
						}
						if lm.Scanning {
							uikit.RenderBusyLoadingCard(c, p, "sw-lo-scan",
								i18n.T("t_software_leftover_scanning"),
								i18n.T("t_software_leftover_scanning_desc"), "", "", false, 0, "", nil)
						} else if res.Error != "" && len(res.Items) == 0 {
							ui.Text(c, i18n.T("t_software_toast_action_failed")).FontSize(p.FS(13)).TextColor(p.Warning)
							ui.Scroll(c).FillWidth().MaxHeight(200).Children(func() {
								ui.Text(c, res.Error).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							})
						} else if res.TargetStillInstalled {
							ui.Column(c).FillWidth().Center().Padding(24, 14).Gap(8).Children(func() {
								ui.Icon(c, uikit.IconShield).Size(28, 28).TextColor(p.Warning)
								ui.Text(c, i18n.T("t_software_leftover_still_installed_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
								ui.Text(c, i18n.T("t_software_leftover_still_installed_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							})
						} else if len(res.Items) == 0 {
							ui.Column(c).FillWidth().Center().Padding(24, 12).Gap(7).Children(func() {
								ui.Icon(c, uikit.IconCheck).Size(26, 26).TextColor(p.Success)
								ui.Text(c, i18n.T("t_software_leftover_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
								ui.Text(c, i18n.T("t_software_leftover_empty_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							})
						} else {
							// 摘要 + 置信度筛选 + 快捷选择按钮
							ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_software_leftover_found_summary", i18n.Args{
									"count": len(res.Items),
									"size":  softwaremgr.FormatBytes(res.TotalBytes),
								}))
								if uikit.RenderToggleChip(c, p, "sw-lo-f-all", i18n.T("t_software_leftover_filter_all"), lm.FilterConf == "all") {
									lm.FilterConf = "all"
								}
								if uikit.RenderToggleChip(c, p, "sw-lo-f-hi", i18n.Tf("t_software_leftover_filter_high", i18n.Args{"count": res.HighCount}), lm.FilterConf == "high") {
									lm.FilterConf = "high"
								}
								if uikit.RenderToggleChip(c, p, "sw-lo-f-rev", i18n.Tf("t_software_leftover_filter_review", i18n.Args{"count": res.MediumCount + res.LowCount}), lm.FilterConf == "review") {
									lm.FilterConf = "review"
								}
								ui.Spacer(c)
								if uikit.RenderPillButton(c, p, "sw-lo-sel-hi", uikit.IconCheck, i18n.T("t_software_leftover_btn_sel_high"), false) {
									for i := range lm.ScanResult.Items {
										lm.ScanResult.Items[i].Selected = lm.ScanResult.Items[i].Confidence == softwaremgr.ConfidenceHigh && !lm.ScanResult.Items[i].Protected
									}
								}
								if uikit.RenderPillButton(c, p, "sw-lo-sel-none", nil, i18n.T("t_software_leftover_btn_sel_none"), false) {
									for i := range lm.ScanResult.Items {
										lm.ScanResult.Items[i].Selected = false
									}
								}
							})

							// 残留列表
							ui.Scroll(c).MaxHeight(300).Children(func() {
								ui.Column(c).Gap(5).Children(func() {
									for i := range lm.ScanResult.Items {
										it := &lm.ScanResult.Items[i]
										if lm.FilterConf == "high" && it.Confidence != softwaremgr.ConfidenceHigh {
											continue
										}
										if lm.FilterConf == "review" && it.Confidence == softwaremgr.ConfidenceHigh {
											continue
										}
										ui.Row(c.Key("sw-lo-it-"+it.ID)).FillWidth().Padding(7, 10).Gap(8).Radius(8).
											AlignItems(ui.Center).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
											if renderSoftCheckbox(c, p, "sw-lo-chk-"+it.ID, it.Selected, it.Protected || lm.Cleaning, it.Path) {
												it.Selected = !it.Selected
											}
											ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
												ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
													renderLeftoverKindTag(c, p, it.Kind)
													renderConfidenceTag(c, p, it.Confidence)
													ui.Text(c, leftoverReasonLabel(it.ReasonCode)).FontSize(p.FS(11)).TextColor(p.TextSecondary)
												})
												ui.Text(c, it.Path).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
												if lm.CleanRes.FailedIDs != nil {
													if ferr := lm.CleanRes.FailedIDs[it.ID]; ferr != "" {
														ui.Text(c, ferr).FontSize(p.FS(10.5)).TextColor(p.Danger).SingleLine()
													}
												}
											})
											if it.SizeBytes > 0 {
												ui.Text(c, softwaremgr.FormatBytes(it.SizeBytes)).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Warning).Direction(ui.LeftToRight).Shrink(0)
											}
										})
									}
								})
							})

							ui.Text(c, i18n.T("t_software_leftover_safety_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
						}

						if lm.Cleaning {
							uikit.RenderBusyLoadingCard(c, p, "sw-lo-clean-busy",
								i18n.T("t_software_leftover_cleaning"),
								i18n.T("t_software_leftover_safety_hint"), "", "", false, 0, "", nil)
						}

						// 清理遇占用文件时自动提供 filelock 解锁入口
						if lm.CleanDone && len(lm.CleanRes.LockedPaths) > 0 {
							ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
								Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).Children(func() {
								ui.Text(c, i18n.T("t_software_leftover_locked_hint")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Danger)
								for idx, lp := range lm.CleanRes.LockedPaths {
									lockedPath := lp
									ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Text(c, lockedPath).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
										if uikit.RenderPillButton(c, p, fmt.Sprintf("sw-lo-unlock-%d", idx), uikit.IconKey, i18n.T("t_software_leftover_btn_unlock"), false) {
											m.RequestUnlockLockedPath(lockedPath)
										}
									})
								}
							})
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						if selectedCnt > 0 {
							ui.Text(c, i18n.Tf("t_software_leftover_selected_summary", i18n.Args{
								"count": selectedCnt,
								"size":  softwaremgr.FormatBytes(selectedBytes),
							})).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.TextSecondary)
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sw-lo-cancel", nil, i18n.T("t_modals_action_close"), false) && !lm.Scanning && !lm.Cleaning {
							lm.Open = false
						}
						if !lm.Scanning && !lm.Cleaning && selectedCnt > 0 {
							if uikit.RenderPrimaryAction(c, p, "sw-lo-clean", uikit.IconTrash, i18n.Tf("t_software_leftover_btn_clean", i18n.Args{"count": selectedCnt})) {
								m.CleanSelectedLeftoversAsync()
							}
						}
					})
				})
			})
		})
	})
}

// 3. 批量队列顺序卸载模态弹窗
func (m *Module) renderBatchModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("sw-bm-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			bm := &m.ws.BatchModal
			if !bm.Open {
				return
			}
			back := ui.Box(c.Key("sw-bm-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !bm.Running {
				bm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sw-bm-panel")).Selectable().Width(m.modalWidth(c, 580, 48)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_batch_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.DangerSoft).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Danger.Alpha(0.30)).Children(func() {
						ui.Icon(c, uikit.IconLayers).Size(16, 16).TextColor(p.Danger).Shrink(0)
						ui.Text(c, i18n.Tf("t_software_batch_modal_header", i18n.Args{"count": len(bm.Rows)})).
							FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sw-bm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !bm.Running {
							bm.Open = false
						}
					})

					ui.Column(c).Padding(12, 16).Gap(9).Children(func() {
						ui.Row(c).Gap(6).Wrap().Children(func() {
							if uikit.RenderToggleChip(c, p, "sw-bm-quiet", i18n.T("t_software_batch_prefer_quiet"), bm.PreferQuiet) && !bm.Running {
								bm.PreferQuiet = !bm.PreferQuiet
							}
							if uikit.RenderToggleChip(c, p, "sw-bm-scan", i18n.T("t_software_un_auto_scan_leftover"), bm.ScanLeftoverNext) && !bm.Running {
								bm.ScanLeftoverNext = !bm.ScanLeftoverNext
							}
						})

						ui.Scroll(c).MaxHeight(260).Children(func() {
							ui.Column(c).Gap(5).Children(func() {
								for i, r := range bm.Rows {
									ui.Row(c.Key(fmt.Sprintf("sw-bm-row-%d", i))).FillWidth().Padding(6, 10).Gap(8).Radius(7).
										AlignItems(ui.Center).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
										ui.Text(c, fmt.Sprintf("%d.", i+1)).Width(22).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0)
										ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
											ui.Text(c, r.Entry.DisplayName).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
											if r.ErrMsg != "" {
												ui.Text(c, r.ErrMsg).FontSize(p.FS(10.5)).TextColor(p.Danger).SingleLine()
											}
										})
										renderBatchStatusBadge(c, p, r.Status)
									})
								}
							})
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if bm.Running {
							if bm.StopRequested {
								uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_software_batch_stopping_after_current"))
							} else if uikit.RenderDangerAction(c, p, "sw-bm-stop", uikit.IconStop, i18n.T("t_software_batch_btn_stop")) {
								m.RequestStopRemainingBatch()
							}
						} else {
							if uikit.RenderPillButton(c, p, "sw-bm-cancel", nil, i18n.T("t_modals_action_close"), false) {
								bm.Open = false
							}
							if !bm.Done {
								if uikit.RenderDangerAction(c, p, "sw-bm-start", uikit.IconTrash, i18n.T("t_software_batch_btn_start")) {
									m.StartBatchUninstallAsync()
								}
							}
						}
					})
				})
			})
		})
	})
}

// 4. 软件清单导出模态弹窗
func (m *Module) renderExportModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("sw-ex-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(37).Children(func() {
			em := &m.ws.ExportModal
			if !em.Open {
				return
			}
			back := ui.Box(c.Key("sw-ex-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				em.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sw-ex-panel")).Selectable().Width(m.modalWidth(c, 460, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_export_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				targetCount := len(m.exportTargetEntries())

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.SurfaceSub).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconDownload).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_software_export_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sw-ex-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							em.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_software_export_format")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
							if uikit.RenderToggleChip(c, p, "sw-ex-csv", "CSV (Excel)", em.Format == softwaremgr.ExportCSV) {
								em.Format = softwaremgr.ExportCSV
							}
							if uikit.RenderToggleChip(c, p, "sw-ex-json", "JSON", em.Format == softwaremgr.ExportJSON) {
								em.Format = softwaremgr.ExportJSON
							}
							if uikit.RenderToggleChip(c, p, "sw-ex-md", "Markdown", em.Format == softwaremgr.ExportMarkdown) {
								em.Format = softwaremgr.ExportMarkdown
							}
						})
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_software_export_scope")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
							if uikit.RenderToggleChip(c, p, "sw-ex-sc-cur", i18n.T("t_software_export_scope_filtered"), !em.ScopeAll) {
								em.ScopeAll = false
							}
							if uikit.RenderToggleChip(c, p, "sw-ex-sc-all", i18n.T("t_software_export_scope_all"), em.ScopeAll) {
								em.ScopeAll = true
							}
						})
						ui.Text(c, i18n.Tn("t_software_export_count", targetCount, nil)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						if em.SavedPath != "" {
							ui.Text(c, em.SavedPath).FontSize(p.FS(11)).Font(p.Mono()).TextColor(p.Success).Direction(ui.LeftToRight)
						}
						if em.ErrMsg != "" {
							ui.Text(c, em.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sw-ex-copy", uikit.IconCopy, i18n.T("t_software_export_btn_copy"), false) {
							m.CopyExportedList()
						}
						if uikit.RenderPrimaryAction(c, p, "sw-ex-save", uikit.IconDownload, i18n.T("t_software_export_btn_save")) {
							m.SaveExportedListFile()
						}
					})
				})
			})
		})
	})
}

func renderLeftoverKindTag(c *ui.Context, p uikit.Palette, kind softwaremgr.LeftoverKind) {
	switch kind {
	case softwaremgr.LeftoverRegistryKey:
		uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_software_leftover_kind_reg"))
	case softwaremgr.LeftoverShortcut:
		uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_software_leftover_kind_shortcut"))
	case softwaremgr.LeftoverFile:
		uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_software_leftover_kind_file"))
	default:
		uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_software_leftover_kind_dir"))
	}
}

func renderConfidenceTag(c *ui.Context, p uikit.Palette, conf softwaremgr.LeftoverConfidence) {
	switch conf {
	case softwaremgr.ConfidenceHigh:
		uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_software_conf_high"))
	case softwaremgr.ConfidenceMedium:
		uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_software_conf_medium"))
	default:
		uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_software_conf_low"))
	}
}

func renderBatchStatusBadge(c *ui.Context, p uikit.Palette, status string) {
	switch status {
	case "running":
		uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_software_batch_status_running"))
	case "done":
		uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_software_batch_status_done"))
	case "failed":
		uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_software_batch_status_failed"))
	case "still_installed":
		uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_software_batch_status_still_installed"))
	case "cancelled":
		uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_software_batch_status_cancelled"))
	default:
		uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_software_batch_status_pending"))
	}
}

func leftoverReasonLabel(code string) string {
	switch strings.TrimSpace(code) {
	case "install_dir":
		return i18n.T("t_software_reason_install_dir")
	case "appdata_exact":
		return i18n.T("t_software_reason_appdata_exact")
	case "appdata_compact":
		return i18n.T("t_software_reason_appdata_compact")
	case "appx_package":
		return i18n.T("t_software_reason_appx_package")
	case "shortcut_broken":
		return i18n.T("t_software_reason_shortcut")
	case "reg_uninstall":
		return i18n.T("t_software_reason_reg_uninstall")
	case "reg_software_exact":
		return i18n.T("t_software_reason_reg_exact")
	case "reg_software_vendor":
		return i18n.T("t_software_reason_reg_vendor")
	default:
		return i18n.T("t_software_reason_generic")
	}
}
