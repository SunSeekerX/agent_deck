package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	softwaremgr "agent_deck/internal/modules/software_manager"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type swUninstallModalKey struct {
	rev       uint64
	entryID   string
	mode      softwaremgr.UninstallMode
	scanNext  bool
	running   bool
	done      bool
	errText   string
	cancelled bool
	stillReg  bool
	locale    string
}

type swLeftoverModalKey struct {
	rev       uint64
	target    string
	scanning  bool
	cleaning  bool
	cleanDone bool
	filter    string
	itemCnt   int
	selCnt    int
	lockedCnt int
	errText   string
	stillInst bool
	locale    string
}

type swBatchModalKey struct {
	rev      uint64
	rowCnt   int
	quiet    bool
	scanNext bool
	running  bool
	stopping bool
	done     bool
	locale   string
}

type swExportModalKey struct {
	rev       uint64
	format    softwaremgr.ExportFormat
	scopeAll  bool
	targetCnt int
	savedPath string
	errMsg    string
	locale    string
}

// 1. 单软件卸载确认与执行进度模态弹窗
func (m *Module) renderUninstallModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.UninstallModal.Open
	}, func() {
		closeModal := func() {
			if !m.ws.UninstallModal.Running {
				m.ws.UninstallModal.Open = false
				m.modalRev.Bump()
			}
		}
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("software.uninstall", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("sw-un-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(38)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 38)

			ui.Column().Key("sw-un-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("sw-un-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(540, 48) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_un_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
						ui.DynamicOn(func() swUninstallModalKey {
							m.modalRev.Track()
							um := &m.ws.UninstallModal
							return swUninstallModalKey{
								rev:       m.modalRev.Peek(),
								entryID:   um.Entry.ID,
								mode:      um.Mode,
								scanNext:  um.ScanLeftoverNext,
								running:   um.Running,
								done:      um.Done,
								errText:   um.Result.Error,
								cancelled: um.Result.Cancelled,
								stillReg:  um.Result.StillRegistered,
								locale:    i18n.Active(),
							}
						}, func(_ swUninstallModalKey) {
							um := &m.ws.UninstallModal
							if !um.Open {
								return
							}
							plan := softwaremgr.BuildUninstallPlan(um.Entry, um.Mode)

							ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderColor(p.Danger.Alpha(0.30)), s.BorderWidth(0, 0, 1, 0)).Children(func() {
								ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))
								ui.Text(i18n.Tf("t_software_un_modal_header", i18n.Args{"name": um.Entry.DisplayName})).
									Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
								uikit.RenderIconButton(p, "sw-un-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, closeModal)
							})

							ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_software_un_mode_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
									if um.Entry.Source == softwaremgr.SourceAppX {
										uikit.RenderToggleChip(p, "sw-m-appx", i18n.T("t_software_mode_appx_user"), um.Mode == softwaremgr.UninstallAppX, func() {
											if !um.Running {
												um.Mode = softwaremgr.UninstallAppX
												m.modalRev.Bump()
											}
										})
										uikit.RenderToggleChip(p, "sw-m-appx-all", i18n.T("t_software_mode_appx_all"), um.Mode == softwaremgr.UninstallAppXAllUser, func() {
											if !um.Running {
												um.Mode = softwaremgr.UninstallAppXAllUser
												m.modalRev.Bump()
											}
										})
									} else {
										uikit.RenderToggleChip(p, "sw-m-std", i18n.T("t_software_mode_standard"), um.Mode == softwaremgr.UninstallStandard, func() {
											if !um.Running {
												um.Mode = softwaremgr.UninstallStandard
												m.modalRev.Bump()
											}
										})
										if softwaremgr.SupportsQuietUninstall(um.Entry) {
											uikit.RenderToggleChip(p, "sw-m-quiet", i18n.T("t_software_mode_quiet"), um.Mode == softwaremgr.UninstallQuiet, func() {
												if !um.Running {
													um.Mode = softwaremgr.UninstallQuiet
													m.modalRev.Bump()
												}
											})
										}
									}
									if um.Entry.WingetID != "" {
										uikit.RenderToggleChip(p, "sw-m-wg", i18n.T("t_software_mode_winget"), um.Mode == softwaremgr.UninstallWinGet, func() {
											if !um.Running {
												um.Mode = softwaremgr.UninstallWinGet
												m.modalRev.Bump()
											}
										})
									}
								})

								ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Text(i18n.T("t_software_un_cmd_preview")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1))
										if plan.RequiresElevation {
											uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_software_badge_uac_needed"))
										}
										if plan.QuietInferred {
											uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_software_badge_quiet_inferred"))
										}
									})
									ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
										ui.Text(firstNonEmptyStr(plan.DisplayCommand, "-")).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
									})
								})

								scanRow := ui.ButtonBase().Key("sw-un-scan-next").Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(8), s.Align(s.Center), s.Justify(s.Start), s.Gap(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Cursor(s.CursorPointer)).Label(i18n.T("t_software_un_auto_scan_leftover"))
								scanRow.Children(func() {
									boxAttrs := []s.Attr{uikit.SizeAttr(17, 17), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.BorderWidth(1)}
									if um.ScanLeftoverNext {
										boxAttrs = append(boxAttrs, s.Background(p.Accent), s.BorderColor(p.Accent))
									} else {
										boxAttrs = append(boxAttrs, s.Background(p.Canvas), s.BorderColor(p.BorderStrong))
									}
									box := ui.Box().Style(boxAttrs...)
									box.Children(func() {
										if um.ScanLeftoverNext {
											ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), s.TextColor(p.AccentText))
										}
									})
									ui.Text(i18n.T("t_software_un_auto_scan_leftover")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1))
								})
								scanRow.OnClick(m.modalRev.Action(func() {
									if !um.Running {
										um.ScanLeftoverNext = !um.ScanLeftoverNext
									}
								}))

								if um.Running {
									uikit.RenderBusyLoadingCard(p, "sw-un-busy",
										i18n.T("t_software_un_running_title"),
										i18n.T("t_software_un_running_desc"),
										plan.DisplayCommand, "", false, 0, "", nil)
								} else if um.Done {
									if um.Result.Error != "" {
										ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(7), s.Radius(8), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35))).Children(func() {
											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
											ui.Text(um.Result.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
										})
									} else if um.Result.Cancelled {
										ui.Text(i18n.T("t_software_toast_uninstall_cancelled")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Warning))
									} else if um.Result.StillRegistered {
										ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(7), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35))).Children(func() {
											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
											ui.Text(i18n.T("t_software_un_still_registered_warn")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
										})
									} else {
										ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(7), s.Radius(8), s.Background(p.SuccessSoft), s.BorderWidth(1), s.BorderColor(p.Success.Alpha(0.35))).Children(func() {
											ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))
											ui.Text(i18n.Tf("t_software_un_done_summary", i18n.Args{"ms": um.Result.ElapsedMs})).Style(s.FontSize(p.FS(12)), s.TextColor(p.Success), s.Grow(1))
										})
									}
								}
							})

							ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

							ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
								if um.Done && !um.Running && !um.Result.StillRegistered && !um.Result.Cancelled && um.Result.Error == "" {
									uikit.RenderPillButton(p, "sw-un-go-leftover", uikit.IconSearch, i18n.T("t_software_action_scan_leftover"), false, func() {
										target := um.Entry
										um.Open = false
										m.OpenLeftoverScanModal(target)
									})
								}
								ui.Spacer()
								uikit.RenderPillButton(p, "sw-un-cancel", nil, i18n.T("t_modals_action_close"), false, closeModal)
								if !um.Done && !um.Running && plan.Supported {
									uikit.RenderDangerAction(p, "sw-un-start", uikit.IconTrash, i18n.T("t_software_un_btn_confirm"), func() {
										m.StartSingleUninstallAsync()
									})
								}
							})
						})
					})
				})
		})
	})
}

// 2. 深度残留扫描与安全清理模态弹窗（ScrollView 挂载在 DynamicOn 外部，勾选不重置滚动）
func (m *Module) renderLeftoverModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.LeftoverModal.Open
	}, func() {
		loKey := func() swLeftoverModalKey {
			m.modalRev.Track()
			lm := &m.ws.LeftoverModal
			selCnt := 0
			for _, it := range lm.ScanResult.Items {
				if it.Selected && !it.Protected {
					selCnt++
				}
			}
			return swLeftoverModalKey{
				rev:       m.modalRev.Peek(),
				target:    lm.Target.DisplayName,
				scanning:  lm.Scanning,
				cleaning:  lm.Cleaning,
				cleanDone: lm.CleanDone,
				filter:    lm.FilterConf,
				itemCnt:   len(lm.ScanResult.Items),
				selCnt:    selCnt,
				lockedCnt: len(lm.CleanRes.LockedPaths),
				errText:   lm.ScanResult.Error,
				stillInst: lm.ScanResult.TargetStillInstalled,
				locale:    i18n.Active(),
			}
		}
		closeModal := func() {
			lm := &m.ws.LeftoverModal
			if !lm.Scanning && !lm.Cleaning {
				lm.Open = false
				m.modalRev.Bump()
			}
		}

		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("software.leftover", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("sw-lo-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(39)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 39)

			ui.Column().Key("sw-lo-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(40), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("sw-lo-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(680, 56) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_leftover_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
						// 标题条
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.WarningSoft), s.BorderColor(p.Warning.Alpha(0.35)), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Warning), s.NoShrink(true))
							ui.Text(func() string {
								m.modalRev.Track()
								return i18n.Tf("t_software_leftover_header", i18n.Args{"name": m.ws.LeftoverModal.Target.DisplayName})
							}).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							uikit.RenderIconButton(p, "sw-lo-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, closeModal)
						})

						ui.Column().Style(s.Padding(12, 16), s.Gap(9)).Children(func() {
							// 顶部状态/筛选栏
							ui.DynamicOn(loKey, func(_ swLeftoverModalKey) {
								lm := &m.ws.LeftoverModal
								res := lm.ScanResult
								if res.Error != "" && len(res.Items) > 0 {
									ui.Box().Style(s.Width(s.Fill), s.MaxHeight(80), s.Overflow(s.Clip)).Children(func() {
										ui.Text(res.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning))
									})
								}
								if lm.Scanning {
									uikit.RenderBusyLoadingCard(p, "sw-lo-scan",
										i18n.T("t_software_leftover_scanning"),
										i18n.T("t_software_leftover_scanning_desc"), "", "", false, 0, "", nil)
								} else if res.Error != "" && len(res.Items) == 0 {
									ui.Text(i18n.T("t_software_toast_action_failed")).Style(s.FontSize(p.FS(13)), s.TextColor(p.Warning))
									ui.Text(res.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
								} else if res.TargetStillInstalled {
									ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24, 14), s.Gap(8)).Children(func() {
										ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(28, 28), s.TextColor(p.Warning))
										ui.Text(i18n.T("t_software_leftover_still_installed_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
										ui.Text(i18n.T("t_software_leftover_still_installed_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
									})
								} else if len(res.Items) == 0 {
									ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24, 12), s.Gap(7)).Children(func() {
										ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(26, 26), s.TextColor(p.Success))
										ui.Text(i18n.T("t_software_leftover_empty_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
										ui.Text(i18n.T("t_software_leftover_empty_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
									})
								} else {
									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_software_leftover_found_summary", i18n.Args{
											"count": len(res.Items),
											"size":  softwaremgr.FormatBytes(res.TotalBytes),
										}))
										uikit.RenderToggleChip(p, "sw-lo-f-all", i18n.T("t_software_leftover_filter_all"), lm.FilterConf == "all", func() {
											lm.FilterConf = "all"
											m.modalRev.Bump()
										})
										uikit.RenderToggleChip(p, "sw-lo-f-hi", i18n.Tf("t_software_leftover_filter_high", i18n.Args{"count": res.HighCount}), lm.FilterConf == "high", func() {
											lm.FilterConf = "high"
											m.modalRev.Bump()
										})
										uikit.RenderToggleChip(p, "sw-lo-f-rev", i18n.Tf("t_software_leftover_filter_review", i18n.Args{"count": res.MediumCount + res.LowCount}), lm.FilterConf == "review", func() {
											lm.FilterConf = "review"
											m.modalRev.Bump()
										})
										ui.Spacer()
										uikit.RenderPillButton(p, "sw-lo-sel-hi", uikit.IconCheck, i18n.T("t_software_leftover_btn_sel_high"), false, func() {
											for i := range lm.ScanResult.Items {
												lm.ScanResult.Items[i].Selected = lm.ScanResult.Items[i].Confidence == softwaremgr.ConfidenceHigh && !lm.ScanResult.Items[i].Protected
											}
											m.modalRev.Bump()
										})
										uikit.RenderPillButton(p, "sw-lo-sel-none", nil, i18n.T("t_software_leftover_btn_sel_none"), false, func() {
											for i := range lm.ScanResult.Items {
												lm.ScanResult.Items[i].Selected = false
											}
											m.modalRev.Bump()
										})
									})
								}
							})

							// 残留列表 ScrollView 永久挂载在 DynamicOn 外部
							ui.Show(func() bool {
								m.modalRev.Track()
								lm := &m.ws.LeftoverModal
								return !lm.Scanning && !lm.ScanResult.TargetStillInstalled && len(lm.ScanResult.Items) > 0
							}, func() {
								ui.ScrollView().Key("sw-lo-scroll").Style(s.MaxHeight(300)).Children(func() {
									ui.Column().Style(s.Gap(5)).Children(func() {
										ui.DynamicOn(loKey, func(_ swLeftoverModalKey) {
											lm := &m.ws.LeftoverModal
											for i := range lm.ScanResult.Items {
												it := &lm.ScanResult.Items[i]
												if lm.FilterConf == "high" && it.Confidence != softwaremgr.ConfidenceHigh {
													continue
												}
												if lm.FilterConf == "review" && it.Confidence == softwaremgr.ConfidenceHigh {
													continue
												}
												itemIdx := i
												itemCopy := *it
												ui.Row().Key("sw-lo-it-"+itemCopy.ID).Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
													renderSoftCheckbox(p, "sw-lo-chk-"+itemCopy.ID, itemCopy.Selected, itemCopy.Protected || lm.Cleaning, itemCopy.Path, func() {
														if itemIdx < len(lm.ScanResult.Items) {
															lm.ScanResult.Items[itemIdx].Selected = !lm.ScanResult.Items[itemIdx].Selected
															m.modalRev.Bump()
														}
													})
													ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
														ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
															renderLeftoverKindTag(p, itemCopy.Kind)
															renderConfidenceTag(p, itemCopy.Confidence)
															ui.Text(leftoverReasonLabel(itemCopy.ReasonCode)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
														})
														ui.Text(itemCopy.Path).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
														if lm.CleanRes.FailedIDs != nil {
															if ferr := lm.CleanRes.FailedIDs[itemCopy.ID]; ferr != "" {
																ui.Text(ferr).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger), s.SingleLine(true))
															}
														}
													})
													if itemCopy.SizeBytes > 0 {
														ui.Text(softwaremgr.FormatBytes(itemCopy.SizeBytes)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Warning), s.NoShrink(true)).Direction(ui.LeftToRight)
													}
												})
											}
										})
									})
								})
								ui.Text(i18n.T("t_software_leftover_safety_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							})

							ui.DynamicOn(loKey, func(_ swLeftoverModalKey) {
								lm := &m.ws.LeftoverModal
								if lm.Cleaning {
									uikit.RenderBusyLoadingCard(p, "sw-lo-clean-busy",
										i18n.T("t_software_leftover_cleaning"),
										i18n.T("t_software_leftover_safety_hint"), "", "", false, 0, "", nil)
								}
								if lm.CleanDone && len(lm.CleanRes.LockedPaths) > 0 {
									ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35))).Children(func() {
										ui.Text(i18n.T("t_software_leftover_locked_hint")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Danger))
										for idx, lp := range lm.CleanRes.LockedPaths {
											lockedPath := lp
											ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
												ui.Text(lockedPath).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
												uikit.RenderPillButton(p, fmt.Sprintf("sw-lo-unlock-%d", idx), uikit.IconKey, i18n.T("t_software_leftover_btn_unlock"), false, func() {
													m.RequestUnlockLockedPath(lockedPath)
												})
											})
										}
									})
								}
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.DynamicOn(loKey, func(_ swLeftoverModalKey) {
							lm := &m.ws.LeftoverModal
							selectedCnt := 0
							var selectedBytes int64
							for _, it := range lm.ScanResult.Items {
								if it.Selected && !it.Protected {
									selectedCnt++
									selectedBytes += max(int64(0), it.SizeBytes)
								}
							}
							ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
								if selectedCnt > 0 {
									ui.Text(i18n.Tf("t_software_leftover_selected_summary", i18n.Args{
										"count": selectedCnt,
										"size":  softwaremgr.FormatBytes(selectedBytes),
									})).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
								}
								ui.Spacer()
								uikit.RenderPillButton(p, "sw-lo-cancel", nil, i18n.T("t_modals_action_close"), false, closeModal)
								if !lm.Scanning && !lm.Cleaning && selectedCnt > 0 {
									uikit.RenderPrimaryAction(p, "sw-lo-clean", uikit.IconTrash, i18n.Tf("t_software_leftover_btn_clean", i18n.Args{"count": selectedCnt}), func() {
										m.CleanSelectedLeftoversAsync()
									})
								}
							})
						})
					})
				})
		})
	})
}

// 3. 批量队列顺序卸载模态弹窗（ScrollView 挂载在 DynamicOn 外部，进度更新不重置滚动）
func (m *Module) renderBatchModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.BatchModal.Open
	}, func() {
		bmKey := func() swBatchModalKey {
			m.modalRev.Track()
			bm := &m.ws.BatchModal
			return swBatchModalKey{
				rev:      m.modalRev.Peek(),
				rowCnt:   len(bm.Rows),
				quiet:    bm.PreferQuiet,
				scanNext: bm.ScanLeftoverNext,
				running:  bm.Running,
				stopping: bm.StopRequested,
				done:     bm.Done,
				locale:   i18n.Active(),
			}
		}
		closeModal := func() {
			if !m.ws.BatchModal.Running {
				m.ws.BatchModal.Open = false
				m.modalRev.Bump()
			}
		}

		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("software.batch", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("sw-bm-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(38)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 38)

			ui.Column().Key("sw-bm-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("sw-bm-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(580, 48) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_batch_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderColor(p.Danger.Alpha(0.30)), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))
							ui.Text(func() string {
								m.modalRev.Track()
								return i18n.Tf("t_software_batch_modal_header", i18n.Args{"count": len(m.ws.BatchModal.Rows)})
							}).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "sw-bm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, closeModal)
						})

						ui.Column().Style(s.Padding(12, 16), s.Gap(9)).Children(func() {
							ui.DynamicOn(bmKey, func(_ swBatchModalKey) {
								bm := &m.ws.BatchModal
								ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "sw-bm-quiet", i18n.T("t_software_batch_prefer_quiet"), bm.PreferQuiet, func() {
										if !bm.Running {
											bm.PreferQuiet = !bm.PreferQuiet
											m.modalRev.Bump()
										}
									})
									uikit.RenderToggleChip(p, "sw-bm-scan", i18n.T("t_software_un_auto_scan_leftover"), bm.ScanLeftoverNext, func() {
										if !bm.Running {
											bm.ScanLeftoverNext = !bm.ScanLeftoverNext
											m.modalRev.Bump()
										}
									})
								})
							})

							// ScrollView 永久挂载在 DynamicOn 外部
							ui.ScrollView().Key("sw-bm-scroll").Style(s.MaxHeight(260)).Children(func() {
								ui.Column().Style(s.Gap(5)).Children(func() {
									ui.DynamicOn(bmKey, func(_ swBatchModalKey) {
										bm := &m.ws.BatchModal
										for i, r := range bm.Rows {
											ui.Row().Key(fmt.Sprintf("sw-bm-row-%d", i)).Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Radius(7), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
												ui.Textf("%d.", i+1).Style(s.Width(22), s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true))
												ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
													ui.Text(r.Entry.DisplayName).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
													if r.ErrMsg != "" {
														ui.Text(r.ErrMsg).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger), s.SingleLine(true))
													}
												})
												renderBatchStatusBadge(p, r.Status)
											})
										}
									})
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.DynamicOn(bmKey, func(_ swBatchModalKey) {
							bm := &m.ws.BatchModal
							ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
								ui.Spacer()
								if bm.Running {
									if bm.StopRequested {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_software_batch_stopping_after_current"))
									} else {
										uikit.RenderDangerAction(p, "sw-bm-stop", uikit.IconStop, i18n.T("t_software_batch_btn_stop"), func() {
											m.RequestStopRemainingBatch()
										})
									}
								} else {
									uikit.RenderPillButton(p, "sw-bm-cancel", nil, i18n.T("t_modals_action_close"), false, closeModal)
									if !bm.Done {
										uikit.RenderDangerAction(p, "sw-bm-start", uikit.IconTrash, i18n.T("t_software_batch_btn_start"), func() {
											m.StartBatchUninstallAsync()
										})
									}
								}
							})
						})
					})
				})
		})
	})
}

// 4. 软件清单导出模态弹窗
func (m *Module) renderExportModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.ExportModal.Open
	}, func() {
		closeModal := func() {
			if !m.ws.ExportModal.Busy {
				m.ws.ExportModal.Open = false
				m.modalRev.Bump()
			}
		}
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("software.export", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return m.ws.ExportModal.Busy
				},
				OnClose: closeModal,
			})
			back := ui.Box().Key("sw-ex-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(37)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 37)

			ui.Column().Key("sw-ex-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(38), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("sw-ex-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(460, 40) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_software_export_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
						ui.DynamicOn(func() swExportModalKey {
							m.modalRev.Track()
							m.listRev.Track()
							uikit.TrackQuery()
							em := &m.ws.ExportModal
							return swExportModalKey{
								rev:       m.modalRev.Peek(),
								format:    em.Format,
								scopeAll:  em.ScopeAll,
								targetCnt: len(m.exportTargetEntries()),
								savedPath: em.SavedPath,
								errMsg:    em.ErrMsg,
								locale:    i18n.Active(),
							}
						}, func(ek swExportModalKey) {
							em := &m.ws.ExportModal
							if !em.Open {
								return
							}

							ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
								ui.Icon(uikit.IconDownload).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
								ui.Text(i18n.T("t_software_export_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
								uikit.RenderIconButton(p, "sw-ex-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, closeModal)
							})

							ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_software_export_format")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
									uikit.RenderToggleChip(p, "sw-ex-csv", "CSV (Excel)", ek.format == softwaremgr.ExportCSV, func() {
										em.Format = softwaremgr.ExportCSV
										m.modalRev.Bump()
									})
									uikit.RenderToggleChip(p, "sw-ex-json", "JSON", ek.format == softwaremgr.ExportJSON, func() {
										em.Format = softwaremgr.ExportJSON
										m.modalRev.Bump()
									})
									uikit.RenderToggleChip(p, "sw-ex-md", "Markdown", ek.format == softwaremgr.ExportMarkdown, func() {
										em.Format = softwaremgr.ExportMarkdown
										m.modalRev.Bump()
									})
								})
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_software_export_scope")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
									uikit.RenderToggleChip(p, "sw-ex-sc-cur", i18n.T("t_software_export_scope_filtered"), !ek.scopeAll, func() {
										em.ScopeAll = false
										m.modalRev.Bump()
									})
									uikit.RenderToggleChip(p, "sw-ex-sc-all", i18n.T("t_software_export_scope_all"), ek.scopeAll, func() {
										em.ScopeAll = true
										m.modalRev.Bump()
									})
								})

								ui.Text(i18n.Tn("t_software_export_count", ek.targetCnt, nil)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
								if ek.savedPath != "" {
									ui.Text(ek.savedPath).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Success)).Direction(ui.LeftToRight)
								}
								if ek.errMsg != "" {
									ui.Text(ek.errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
								}
							})

							ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

							ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
								ui.Spacer()
								uikit.RenderPillButton(p, "sw-ex-copy", uikit.IconCopy, i18n.T("t_software_export_btn_copy"), false, func() {
									m.CopyExportedList()
								})
								uikit.RenderPrimaryAction(p, "sw-ex-save", uikit.IconDownload, i18n.T("t_software_export_btn_save"), func() {
									m.SaveExportedListFile()
								})
							})
						})
					})
				})
		})
	})
}

func renderLeftoverKindTag(p uikit.Palette, kind softwaremgr.LeftoverKind) {
	switch kind {
	case softwaremgr.LeftoverRegistryKey:
		uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_software_leftover_kind_reg"))
	case softwaremgr.LeftoverShortcut:
		uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_software_leftover_kind_shortcut"))
	case softwaremgr.LeftoverFile:
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_software_leftover_kind_file"))
	default:
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_software_leftover_kind_dir"))
	}
}

func renderConfidenceTag(p uikit.Palette, conf softwaremgr.LeftoverConfidence) {
	switch conf {
	case softwaremgr.ConfidenceHigh:
		uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_software_conf_high"))
	case softwaremgr.ConfidenceMedium:
		uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_software_conf_medium"))
	default:
		uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_software_conf_low"))
	}
}

func renderBatchStatusBadge(p uikit.Palette, status string) {
	switch status {
	case "running":
		uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_software_batch_status_running"))
	case "done":
		uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_software_batch_status_done"))
	case "failed":
		uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_software_batch_status_failed"))
	case "still_installed":
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_software_batch_status_still_installed"))
	case "cancelled":
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_software_batch_status_cancelled"))
	default:
		uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_software_batch_status_pending"))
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
