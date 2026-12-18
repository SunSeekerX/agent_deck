package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mcpSyncPreviewBodyKey struct {
	modalRev        uint64
	planSeq         uint64
	loading         bool
	executing       bool
	includeRemovals bool
	adds            int
	updates         int
	removes         int
	errs            int
	risks           int
	envID           string
	locale          string
	privacyMask     bool
}

func (ctrl *Controller) renderMCPSyncPreviewModal(p uikit.Palette) {
	st := &ctrl.syncPreview

	ui.Show(func() bool {
		ctrl.modalRev.Track()
		return st.Open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("mcp_sync_preview_modal", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("mcp-sync-prev-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(35), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 35)

			ui.Column().Key("mcp-sync-prev-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(36), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				title := i18n.T("t_mcp_sync_preview_title")
				panel := ui.Column().Key("mcp-sync-prev-panel").Selectable().Style(
					s.Width(ctrl.coreModalWidth(620, 52)),
					s.MaxWidth(s.Percent(100)),
					s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 680, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					// Header
					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, ctrl.maskEnvLabel(shortEnvChipLabel(st.Env)))
						uikit.RenderIconButton(p, "mcp-sync-prev-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !st.Executing {
								st.Open = false
								ctrl.modalRev.Bump()
							}
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					makeBodyKey := func() mcpSyncPreviewBodyKey {
						ctrl.modalRev.Track()
						return mcpSyncPreviewBodyKey{
							modalRev:        ctrl.modalRev.Peek(),
							planSeq:         st.PlanSeq,
							loading:         st.Loading,
							executing:       st.Executing,
							includeRemovals: st.IncludeRemovals,
							adds:            len(st.Plan.Adds),
							updates:         len(st.Plan.Updates),
							removes:         len(st.Plan.Removes),
							errs:            len(st.Plan.Errors),
							risks:           len(st.RiskyServers),
							envID:           st.Env.ID,
							locale:          i18n.Active(),
							privacyMask:     ctrl.privacyMask(),
						}
					}

					// Body
					ui.ScrollView().Key("mcp-sync-prev-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.DynamicOn(makeBodyKey, func(k mcpSyncPreviewBodyKey) {
							ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(11)).Children(func() {
								if k.loading {
									ui.Row().Style(s.Width(s.Fill), s.Padding(18, 12), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
										ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
										ui.Text(i18n.T("t_mcp_sync_preview_loading")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextSecondary))
									})
									return
								}

								plan := st.Plan

								// Summary strip
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
									ui.Text(i18n.Tf("t_mcp_sync_preview_target_env", i18n.Args{
										"env": ctrl.maskEnvLabel(firstNonEmpty(st.Env.Label, st.Env.ID)),
									})).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
									ui.Spacer()
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_mcp_sync_preview_badge_add", i18n.Args{"count": len(plan.Adds)}))
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_mcp_sync_preview_badge_update", i18n.Args{"count": len(plan.Updates)}))
									if len(plan.Removes) > 0 {
										remBg, remFg := p.WarningSoft, p.Warning
										if st.IncludeRemovals {
											remBg, remFg = p.DangerSoft, p.Danger
										}
										uikit.RenderBadge(p, remBg, remFg, i18n.Tf("t_mcp_sync_preview_badge_remove", i18n.Args{"count": len(plan.Removes)}))
									}
								})

								// High-severity security audit risks
								if len(st.RiskyServers) > 0 {
									ui.Column().Style(
										s.Width(s.Fill), s.Padding(10, 12), s.Gap(6), s.Radius(8),
										s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.5)),
									).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
											ui.Text(i18n.Tf("t_mcp_sync_preview_risk_title", i18n.Args{"count": len(st.RiskyServers)})).
												Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger))
										})
										ui.Text(i18n.T("t_mcp_sync_preview_risk_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
										for _, r := range st.RiskyServers {
											line := r.ServerName
											if strings.TrimSpace(r.Summary) != "" {
												line = fmt.Sprintf("%s: %s", r.ServerName, uikit.TruncateText(r.Summary, 160))
											}
											ui.Text(line).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
										}
									})
								}

								// Planned adds & updates grouped by agent
								if plan.HasWriteChanges() {
									ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
										ui.Text(i18n.Tf("t_mcp_sync_preview_writes_title", i18n.Args{
											"adds":    len(plan.Adds),
											"updates": len(plan.Updates),
										})).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

										for _, agPlan := range plan.ByAgent {
											if len(agPlan.Adds) == 0 && len(agPlan.Updates) == 0 {
												continue
											}
											ui.Column().Key("mcp-sp-w-"+agPlan.AgentID).Style(
												s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8),
												s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
											).Children(func() {
												ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
													uikit.RenderAgentIcon(p, agPlan.AgentID, 16)
													ui.Text(shortAgentName(agPlan.AgentID)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.NoShrink(true))
													if agPlan.TargetPath != "" {
														ui.Text(ctrl.maskPath(agPlan.TargetPath)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
													}
												})
												ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
													for _, it := range agPlan.Adds {
														ui.Row().Style(s.Padding(2, 7), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Background(p.SuccessSoft)).Children(func() {
															ui.Text(i18n.T("t_mcp_sync_preview_action_add")).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Success))
															ui.Text(firstNonEmpty(it.ServerName, it.ServerID)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
														})
													}
													for _, it := range agPlan.Updates {
														ui.Row().Style(s.Padding(2, 7), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Background(p.AccentSoft)).Children(func() {
															ui.Text(i18n.T("t_mcp_sync_preview_action_update")).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent))
															ui.Text(firstNonEmpty(it.ServerName, it.ServerID)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
														})
													}
												})
											})
										}
									})
								} else if !plan.HasRemovals() && len(plan.Errors) == 0 {
									ui.Row().Style(
										s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(8), s.Align(s.Center),
										s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
									).Children(func() {
										ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))
										ui.Text(i18n.T("t_mcp_sync_preview_no_changes")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary), s.Grow(1))
									})
								}

								// Unchecked tools containing matching existing entries (opt-in removal section)
								if len(plan.Removes) > 0 {
									cardBg := p.WarningSoft
									cardBorder := p.Warning.Alpha(0.45)
									titleColor := p.Warning
									if st.IncludeRemovals {
										cardBg = p.DangerSoft
										cardBorder = p.Danger.Alpha(0.55)
										titleColor = p.Danger
									}
									ui.Column().Style(
										s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(8),
										s.Background(cardBg), s.BorderWidth(1), s.BorderColor(cardBorder),
									).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(titleColor), s.NoShrink(true))
											ui.Text(i18n.Tf("t_mcp_sync_preview_unchecked_title", i18n.Args{"count": len(plan.Removes)})).
												Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(titleColor))
										})
										ui.Text(i18n.T("t_mcp_sync_preview_unchecked_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))

										ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
											for _, agPlan := range plan.ByAgent {
												if len(agPlan.Removes) == 0 {
													continue
												}
												ui.Column().Key("mcp-sp-r-"+agPlan.AgentID).Style(
													s.Width(s.Fill), s.Padding(7, 9), s.Gap(5), s.Radius(7),
													s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
												).Children(func() {
													ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
														uikit.RenderAgentIcon(p, agPlan.AgentID, 15)
														ui.Text(shortAgentName(agPlan.AgentID)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.NoShrink(true))
														if agPlan.TargetPath != "" {
															ui.Text(ctrl.maskPath(agPlan.TargetPath)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
														}
													})
													ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
														actLbl := i18n.T("t_mcp_sync_preview_action_keep")
														actBg, actFg := p.SurfaceSub, p.TextSecondary
														if st.IncludeRemovals {
															actLbl = i18n.T("t_mcp_sync_preview_action_remove")
															actBg, actFg = p.DangerSoft, p.Danger
														}
														for _, it := range agPlan.Removes {
															ui.Row().Style(s.Padding(2, 7), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Background(actBg)).Children(func() {
																ui.Text(actLbl).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(actFg))
																ui.Text(it.ServerID).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
															})
														}
													})
												})
											}
										})

										renderMCPSyncCheckboxRow(
											p,
											"mcp-sync-opt-remove",
											i18n.Tf("t_mcp_sync_preview_opt_in_remove", i18n.Args{"count": len(plan.Removes)}),
											st.IncludeRemovals,
											true,
											func() {
												st.IncludeRemovals = !st.IncludeRemovals
												ctrl.modalRev.Bump()
											},
										)
									})
								}

								// Pre-check errors
								if len(plan.Errors) > 0 {
									ui.Column().Style(
										s.Width(s.Fill), s.Padding(9, 11), s.Gap(5), s.Radius(8),
										s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.4)),
									).Children(func() {
										ui.Text(i18n.Tf("t_mcp_sync_preview_errors_title", i18n.Args{"count": len(plan.Errors)})).
											Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger))
										for _, it := range plan.Errors {
											ui.Text(fmt.Sprintf("%s (%s): %s", shortAgentName(it.AgentID), firstNonEmpty(it.ServerID, it.ServerName), it.Error)).
												Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
										}
									})
								}
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Footer
					ui.DynamicOn(makeBodyKey, func(k mcpSyncPreviewBodyKey) {
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Wrap(true), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "mcp-sync-prev-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() {
								if !st.Executing {
									st.Open = false
									ctrl.modalRev.Bump()
								}
							})

							if k.loading || k.executing {
								uikit.RenderPillButton(p, "mcp-sync-prev-busy", uikit.IconRefresh, i18n.T("t_mcp_sync_preview_btn_syncing"), true, nil)
								return
							}

							if k.includeRemovals && k.removes > 0 {
								uikit.RenderDangerAction(p, "mcp-sync-prev-confirm-rm", uikit.IconTrash, i18n.T("t_mcp_sync_preview_btn_confirm_remove"), func() {
									ctrl.commitSyncAllMCPPreview()
								})
								return
							}

							if k.risks > 0 {
								uikit.RenderDangerAction(p, "mcp-sync-prev-confirm-risk", uikit.IconAlert, i18n.T("t_mcp_sync_preview_btn_sync_checked"), func() {
									ctrl.commitSyncAllMCPPreview()
								})
								return
							}

							uikit.RenderPrimaryAction(p, "mcp-sync-prev-confirm-ok", uikit.IconCheck, i18n.T("t_mcp_sync_preview_btn_sync_checked"), func() {
								ctrl.commitSyncAllMCPPreview()
							})
						})
					})
				})
			})
		})
	})
}

func renderMCPSyncCheckboxRow(p uikit.Palette, key, label string, checked bool, dangerAccent bool, onClick func()) {
	btn := ui.ButtonBase().Key(key).Style(
		s.Width(s.Fill), s.Padding(5, 7), s.Radius(6), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(p.Card)), uikit.ControlMotion,
	).Label(label)
	btn.Children(func() {
		if checked {
			boxBg := p.Accent
			if dangerAccent {
				boxBg = p.Danger
			}
			ui.Box().Style(
				uikit.SizeAttr(15, 15), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(boxBg), s.BorderWidth(1), s.BorderColor(boxBg),
			).Children(func() {
				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10, 10), s.TextColor(p.AccentText))
			})
		} else {
			ui.Box().Style(
				uikit.SizeAttr(15, 15), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.BorderStrong),
			)
		}
		fg := p.TextSecondary
		weight := 500
		if checked {
			fg = p.Text
			if dangerAccent {
				fg = p.Danger
			}
			weight = 600
		}
		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(weight))), s.TextColor(fg), s.Grow(1))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}
