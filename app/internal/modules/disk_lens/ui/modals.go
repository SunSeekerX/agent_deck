package ui

import (
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderDiskDeleteModal(p uikit.Palette) {
	dm := &m.diskWS.DeleteModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return dm.Open
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("disk.delete", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("ddel-back").
				Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Column().Key("ddel-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_disk_del_title_recycle")
				if dm.Permanent {
					title = i18n.T("t_disk_del_title_perm")
				}
				panel := ui.Column().Key("ddel-panel").Selectable().Style(style.Width(m.modalWidth(520, 40)), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(ui.Current(), 620, 32)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					hdrBg := p.WarningSoft
					hdrCol := p.Warning
					if dm.Permanent {
						hdrBg = p.DangerSoft
						hdrCol = p.Danger
					}

					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(hdrBg), style.BorderColor(hdrCol.Alpha(0.30)), style.BorderWidth(0, 0, 1, 0), style.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(16, 16), style.TextColor(hdrCol), style.NoShrink(true))
						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "ddel-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !dm.Busy {
								m.dismissDiskDeleteModal()
								m.modalRev.Bump()
							}
						})
					})

					type verifiedList struct {
						seq   uint64
						ready bool
					}
					ui.DynamicOn(func() verifiedList {
						m.modalRev.Track()
						return verifiedList{dm.ModalSeq, dm.IdentitiesReady}
					}, func(list verifiedList) {
						ui.ScrollView().Key("ddel-body-scroll").Style(style.Width(style.Fill), style.Shrink(1), style.MinHeight(0)).Children(func() {
							ui.Column().Style(style.Width(style.Fill), style.Padding(14, 16), style.Gap(10)).Children(func() {
								if !list.ready {
									ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
										uikit.RenderLoadingDots("ddel-verifying", p.Accent, 3.5)
										ui.Text(i18n.T("t_disk_del_verifying")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
									})
									return
								}
								if dm.VerifySkipped > 0 {
									ui.Text(i18n.Tf("t_disk_del_unverified_skipped", i18n.Args{"count": dm.VerifySkipped})).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning))
								}
								if dm.ProtectedSkip > 0 {
									uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_disk_multi_protected_skipped", i18n.Args{"count": dm.ProtectedSkip}))
								}
								if len(dm.Items) == 0 {
									return
								}
								if len(dm.Items) == 1 {
									it := dm.Items[0]
									ui.ScrollView().Key("ddel-path-scroll").Style(style.Width(style.Fill), style.MaxHeight(132), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
										ui.Box().Style(style.Width(style.Fill), style.Padding(8, 10)).Children(func() {
											ui.Text(it.Path).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
										})
									})
									ui.Text(i18n.Tf("t_disk_del_target_size", i18n.Args{
										"size":  disklens.FormatBytes(it.SizeBytes),
										"files": disklens.FormatCount(uint64(it.FileCount)),
									})).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text))
									if it.Attr != nil {
										ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
											bg, fg := diskSafetyColors(p, it.Attr.Safety, it.Attr.IsLeftover)
											uikit.RenderBadge(p, bg, fg, it.Attr.LocalizedName(m.effectiveLocale()))
											uikit.RenderBadge(p, bg, fg, diskSafetyLabel(it.Attr.Safety))
										})
										if note := it.Attr.LocalizedNote(m.effectiveLocale()); note != "" {
											ui.Text(note).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
										}
									}
								} else {
									summaryKey := "t_disk_del_batch_summary"
									if !dm.Permanent {
										summaryKey = "t_disk_del_batch_summary_recycle"
									}
									ui.Text(i18n.Tf(summaryKey, i18n.Args{
										"count": len(dm.Items),
										"size":  disklens.FormatBytes(dm.TotalBytes),
									})).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text))
									if dm.AutoPairedCount > 0 {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_disk_del_auto_paired_badge", i18n.Args{"count": dm.AutoPairedCount}))
									}
									ordered := orderedDeleteModalItems(dm.Items)
									const rowH float32 = 32
									listH := float32(len(ordered)) * rowH
									if listH > 220 {
										listH = 220
									}
									ui.List(ordered, func(it diskDeleteItem) string { return it.Path }, func(it diskDeleteItem, _ ui.ListRow) {
										ui.Row().Style(style.Width(style.Fill), style.Height(28), style.Padding(0, 8), style.Margin(0, 0, 4, 0), style.Radius(6), style.Gap(8), style.Align(style.Center), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
											if it.AutoPaired {
												uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_disk_del_paired_tag"))
											}
											ui.Text(it.Path).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
											ui.Text(disklens.FormatBytes(it.SizeBytes)).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.NoShrink(true), style.SingleLine(true)).Direction(ui.LeftToRight)
										})
									}).RowHeight(rowH).Key("ddel-items-list").Style(style.Width(style.Fill), style.Height(listH))
								}

								if dm.IsWSL {
									ui.Text(i18n.T("t_disk_del_warning_wsl")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning))
								} else if dm.Permanent {
									ui.Text(i18n.T("t_disk_del_warning_perm")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
								}

								ui.DynamicOn(func() string {
									m.modalRev.Track()
									return dm.ErrMsg
								}, func(errText string) {
									if errText != "" {
										ui.Text(errText).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
									}
								})
							})
						})

					})
					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider), style.NoShrink(true))

					type delFooterKey struct {
						busy      bool
						ready     bool
						permanent bool
						locale    string
					}
					ui.DynamicOn(func() delFooterKey {
						m.modalRev.Track()
						return delFooterKey{ready: dm.IdentitiesReady && len(dm.Items) > 0, busy: dm.Busy, permanent: dm.Permanent, locale: i18n.Active()}
					}, func(fk delFooterKey) {
						ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.NoShrink(true)).Children(func() {
							ui.Spacer()
							if fk.busy {
								uikit.RenderLoadingDots("ddel-busy", p.Danger, 3.5)
								return
							}
							uikit.RenderPillButton(p, "ddel-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
								if !dm.Busy {
									m.dismissDiskDeleteModal()
									m.modalRev.Bump()
								}
							})

							if !fk.ready {
								return
							}
							if fk.permanent {
								uikit.RenderDangerAction(p, "ddel-ok", uikit.IconTrash, i18n.T("t_disk_del_confirm_perm"), func() {
									if !dm.Busy {
										m.confirmDiskDeleteAsync()
									}
								})
							} else {
								uikit.RenderPrimaryAction(p, "ddel-ok", uikit.IconTrash, i18n.T("t_disk_del_confirm_recycle"), func() {
									if !dm.Busy {
										m.confirmDiskDeleteAsync()
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

// orderedDeleteModalItems 将自动附带的回收站配对项置顶展示，保证用户一眼确认全部新增待删目标。
func orderedDeleteModalItems(items []diskDeleteItem) []diskDeleteItem {
	ordered := make([]diskDeleteItem, 0, len(items))
	for _, it := range items {
		if it.AutoPaired {
			ordered = append(ordered, it)
		}
	}
	for _, it := range items {
		if !it.AutoPaired {
			ordered = append(ordered, it)
		}
	}
	return ordered
}

func (m *Module) renderDiskTagModal(p uikit.Palette) {
	tm := &m.diskWS.TagModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return tm.Open
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("disk.tag", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					tm.Open = false
				}),
			})
			back := ui.Box().Key("dtag-back").
				Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Column().Key("dtag-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("dtag-panel").Selectable().Style(style.Width(m.modalWidth(520, 40)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_tag_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconTag).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_disk_tag_modal_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "dtag-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							tm.Open = false
							m.modalRev.Bump()
						})
					})

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Box().Style(style.Width(style.Fill), style.Padding(6, 10), style.Radius(7), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
							ui.Text(tm.Path).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
						})

						uikit.RenderFieldLabel(p, i18n.T("t_disk_tag_field_app"), "")
						uikit.RenderStyledInput(p, "dtag-app", &tm.AppName, i18n.T("t_disk_tag_field_app_ph"), i18n.T("t_disk_tag_field_app"), false)

						uikit.RenderFieldLabel(p, i18n.T("t_disk_tag_field_role"), "")
						roles := []disklens.FolderRole{
							disklens.RoleCache, disklens.RoleTemp, disklens.RoleBuild, disklens.RoleModels,
							disklens.RoleUserData, disklens.RoleProgram, disklens.RoleLogs, disklens.RoleOther,
						}
						ui.DynamicOn(func() disklens.FolderRole {
							m.modalRev.Track()
							return tm.Role
						}, func(activeRole disklens.FolderRole) {
							ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
								for _, r := range roles {
									rCopy := r
									uikit.RenderToggleChip(p, "dtr-"+string(rCopy), diskRoleLabel(rCopy), activeRole == rCopy, func() {
										tm.Role = rCopy
										m.modalRev.Bump()
									})
								}
							})
						})

						uikit.RenderFieldLabel(p, i18n.T("t_disk_tag_field_safety"), "")
						safeties := []disklens.SafetyLevel{
							disklens.SafetySafe, disklens.SafetyReauth, disklens.SafetyCaution,
						}
						ui.DynamicOn(func() disklens.SafetyLevel {
							m.modalRev.Track()
							return tm.Safety
						}, func(activeSafety disklens.SafetyLevel) {
							ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
								for _, s := range safeties {
									sCopy := s
									uikit.RenderToggleChip(p, "dts-"+string(sCopy), diskSafetyLabel(sCopy), activeSafety == sCopy, func() {
										tm.Safety = sCopy
										m.modalRev.Bump()
									})
								}
							})
						})

						uikit.RenderFieldLabel(p, i18n.T("t_disk_tag_field_note"), "")
						uikit.RenderStyledInput(p, "dtag-note", &tm.Note, i18n.T("t_disk_tag_field_note_ph"), i18n.T("t_disk_tag_field_note"), false)

						ui.DynamicOn(func() string {
							m.modalRev.Track()
							return tm.ErrMsg
						}, func(errText string) {
							if errText != "" {
								ui.Text(errText).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							}
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "dtag-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
							tm.Open = false
							m.modalRev.Bump()
						})
						uikit.RenderPrimaryAction(p, "dtag-save", uikit.IconCheck, i18n.T("t_disk_tag_btn_save"), func() {
							m.saveDiskCustomTag()
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskRulesModal(p uikit.Palette) {
	rm := &m.diskWS.RulesModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return rm.Open
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("disk.rules", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return rm.Syncing
				},
				OnClose: m.modalRev.Action(func() {
					rm.Open = false
				}),
			})
			back := ui.Box().Key("drules-back").
				Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Column().Key("drules-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("drules-panel").Selectable().Style(style.Width(m.modalWidth(580, 48)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_rules_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_disk_rules_modal_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "drules-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !rm.Syncing {
								rm.Open = false
								m.modalRev.Bump()
							}
						})
					})

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						type rulesStatKey struct {
							builtinVer   string
							builtinApps  int
							builtinRules int
							onlineVer    string
							onlineRules  int
							userRules    int
							locale       string
						}
						ui.DynamicOn(func() rulesStatKey {
							m.modalRev.Track()
							st := m.diskWS.RuleMgr.Status(m.config().DiskLens.RulesFeedURL)
							return rulesStatKey{
								builtinVer:   st.BuiltinVersion,
								builtinApps:  st.BuiltinApps,
								builtinRules: st.BuiltinRules,
								onlineVer:    st.OnlineVersion,
								onlineRules:  st.OnlineRules,
								userRules:    st.UserRules,
								locale:       i18n.Active(),
							}
						}, func(sk rulesStatKey) {
							ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(5), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
								ui.Text(i18n.Tf("t_disk_rules_builtin_stat", i18n.Args{
									"ver":   sk.builtinVer,
									"apps":  sk.builtinApps,
									"rules": sk.builtinRules,
								})).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))

								if sk.onlineRules > 0 {
									ui.Text(i18n.Tf("t_disk_rules_online_stat", i18n.Args{
										"ver":   sk.onlineVer,
										"rules": sk.onlineRules,
									})).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Success))
								} else {
									ui.Text(i18n.T("t_disk_rules_online_none")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
								}

								ui.Text(i18n.Tf("t_disk_rules_user_stat", i18n.Args{"count": sk.userRules})).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Accent))
							})
						})

						uikit.RenderFieldLabel(p, i18n.T("t_disk_rules_feed_label"), "")
						uikit.RenderStyledInput(p, "drules-url", &rm.FeedURLDraft, i18n.T("t_disk_rules_feed_ph"), i18n.T("t_disk_rules_feed_label"), false)

						type rulesMsgKey struct {
							status string
							errMsg string
						}
						ui.DynamicOn(func() rulesMsgKey {
							m.modalRev.Track()
							return rulesMsgKey{status: rm.StatusMsg, errMsg: rm.ErrMsg}
						}, func(mk rulesMsgKey) {
							if mk.status != "" || mk.errMsg != "" {
								ui.Column().Style(style.Gap(4)).Children(func() {
									if mk.status != "" {
										ui.Text(mk.status).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Success))
									}
									if mk.errMsg != "" {
										ui.Text(mk.errMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
									}
								})
							}
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					type rulesFooterKey struct {
						hasOnline bool
						syncing   bool
						locale    string
					}
					ui.DynamicOn(func() rulesFooterKey {
						m.modalRev.Track()
						st := m.diskWS.RuleMgr.Status(m.config().DiskLens.RulesFeedURL)
						return rulesFooterKey{
							hasOnline: st.OnlineRules > 0,
							syncing:   rm.Syncing,
							locale:    i18n.Active(),
						}
					}, func(fk rulesFooterKey) {
						ui.Row().Style(style.Padding(10, 16), style.Gap(7), style.Align(style.Center), style.Background(p.Card), style.Wrap(true)).Children(func() {
							uikit.RenderPillButton(p, "drules-import", uikit.IconUpload, i18n.T("t_disk_rules_btn_import"), false, func() {
								m.importDiskRulesFileAsync()
							})
							uikit.RenderPillButton(p, "drules-export", uikit.IconDownload, i18n.T("t_disk_rules_btn_export"), false, func() {
								m.exportDiskUserRulesFileAsync()
							})
							if fk.hasOnline {
								uikit.RenderPillButton(p, "drules-clear", uikit.IconTrash, i18n.T("t_disk_rules_btn_clear_online"), false, func() {
									_ = m.diskWS.RuleMgr.ClearOnlineRules()
									m.reattributeActiveDiskTree()
									m.headerRev.Bump()
									m.contentRev.Bump()
									m.modalRev.Bump()
								})
							}
							ui.Spacer()
							syncLbl := i18n.T("t_disk_rules_btn_sync")
							if fk.syncing {
								syncLbl = i18n.T("t_disk_rules_btn_syncing")
							}
							uikit.RenderPrimaryAction(p, "drules-sync", uikit.IconRefresh, syncLbl, func() {
								if !rm.Syncing {
									m.syncDiskOnlineRulesAsync()
								}
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskVHDXModal(p uikit.Palette) {
	vm := &m.diskWS.VHDXModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return vm.Open && vm.Summary != nil
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("disk.vhdx", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					vm.Open = false
				}),
			})
			back := ui.Box().Key("dvhdx-back").
				Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Column().Key("dvhdx-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("dvhdx-panel").Selectable().Style(style.Width(m.modalWidth(580, 48)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_vhdx_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.WarningSoft), style.BorderColor(p.Warning.Alpha(0.30)), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconDisk).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Warning), style.NoShrink(true))
						ui.Text(i18n.T("t_disk_vhdx_modal_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "dvhdx-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							vm.Open = false
							m.modalRev.Bump()
						})
					})

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Text(i18n.Tf("t_disk_vhdx_banner_desc", i18n.Args{
							"physical": disklens.FormatBytes(vm.Summary.PhysicalBytes),
							"used":     disklens.FormatBytes(vm.Summary.LogicalUsedBytes),
						})).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
						ui.Text(i18n.T("t_disk_vhdx_modal_warn")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning))
						ui.Box().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
							ui.Text(vm.Plan.FullPowerShell).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card)).Children(func() {
						uikit.RenderPillButton(p, "dvhdx-copy", uikit.IconCopy, i18n.T("t_disk_vhdx_btn_copy_ps"), false, func() {
							m.copyText(i18n.T("t_disk_vhdx_btn_copy_ps"), vm.Plan.FullPowerShell)
						})
						ui.Spacer()
						uikit.RenderPillButton(p, "dvhdx-cancel", nil, i18n.T("t_modals_action_close"), false, func() {
							vm.Open = false
							m.modalRev.Bump()
						})
						uikit.RenderPrimaryAction(p, "dvhdx-run", uikit.IconTerminal, i18n.T("t_disk_vhdx_btn_run_term"), func() {
							m.runDiskVHDXCompactInTerminal()
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskNewFolderModal(p uikit.Palette) {
	nm := &m.diskWS.NewFolderModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return nm.Open
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("disk.new_folder", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return nm.Busy
				},
				OnClose: m.modalRev.Action(func() {
					nm.Open = false
				}),
			})
			back := ui.Box().Key("dnewdir-back").
				Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Column().Key("dnewdir-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("dnewdir-panel").Selectable().Style(style.Width(m.modalWidth(440, 40)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_modal_new_folder_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_disk_modal_new_folder_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "dnewdir-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !nm.Busy {
								nm.Open = false
								m.modalRev.Bump()
							}
						})
					})

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Box().Style(style.Width(style.Fill), style.Padding(6, 10), style.Radius(7), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
							ui.Text(nm.ParentDir).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
						})
						submit := uikit.Action(func() {
							if !nm.Busy {
								m.confirmDiskNewFolderAsync()
							}
						})
						uikit.RenderStyledInput(p, "dnewdir-name", &nm.NameDraft, i18n.T("t_disk_modal_new_folder_ph"), i18n.T("t_disk_modal_new_folder_title"), false).
							OnSubmit(submit)
						ui.Shortcut(0, ui.KeyEnter, submit)

						ui.DynamicOn(func() string {
							m.modalRev.Track()
							return nm.ErrMsg
						}, func(errText string) {
							if errText != "" {
								ui.Text(errText).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							}
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					type newDirFooterKey struct {
						busy   bool
						locale string
					}
					ui.DynamicOn(func() newDirFooterKey {
						m.modalRev.Track()
						return newDirFooterKey{busy: nm.Busy, locale: i18n.Active()}
					}, func(fk newDirFooterKey) {
						ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card)).Children(func() {
							if fk.busy {
								uikit.RenderLoadingDots("dnewdir-busy", p.Accent, 3.5)
								ui.Text(i18n.T("t_disk_modal_creating")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
								ui.Spacer()
								return
							}
							ui.Spacer()
							uikit.RenderPillButton(p, "dnewdir-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
								if !nm.Busy {
									nm.Open = false
									m.modalRev.Bump()
								}
							})
							uikit.RenderPrimaryAction(p, "dnewdir-ok", uikit.IconCheck, i18n.T("t_disk_browse_btn_new_folder"), func() {
								if !nm.Busy {
									m.confirmDiskNewFolderAsync()
								}
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskRenameModal(p uikit.Palette) {
	rm := &m.diskWS.RenameModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return rm.Open
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("disk.rename", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return rm.Busy
				},
				OnClose: m.modalRev.Action(func() {
					rm.Open = false
				}),
			})
			back := ui.Box().Key("dren-back").
				Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			ui.Column().Key("dren-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("dren-panel").Selectable().Style(style.Width(m.modalWidth(460, 40)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_modal_rename_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)

				panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Rail), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_disk_modal_rename_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "dren-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !rm.Busy {
								rm.Open = false
								m.modalRev.Bump()
							}
						})
					})

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Box().Style(style.Width(style.Fill), style.Padding(6, 10), style.Radius(7), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
							ui.Text(rm.TargetPath).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
						})
						submit := uikit.Action(func() {
							if !rm.Busy {
								m.confirmDiskRenameAsync()
							}
						})
						uikit.RenderStyledInput(p, "dren-name", &rm.NameDraft, i18n.T("t_disk_modal_rename_ph"), i18n.T("t_disk_modal_rename_title"), false).
							OnSubmit(submit)
						ui.Shortcut(0, ui.KeyEnter, submit)

						ui.DynamicOn(func() string {
							m.modalRev.Track()
							return rm.ErrMsg
						}, func(errText string) {
							if errText != "" {
								ui.Text(errText).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							}
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					type renFooterKey struct {
						busy   bool
						locale string
					}
					ui.DynamicOn(func() renFooterKey {
						m.modalRev.Track()
						return renFooterKey{busy: rm.Busy, locale: i18n.Active()}
					}, func(fk renFooterKey) {
						ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card)).Children(func() {
							if fk.busy {
								uikit.RenderLoadingDots("dren-busy", p.Accent, 3.5)
								ui.Text(i18n.T("t_disk_modal_renaming")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
								ui.Spacer()
								return
							}
							ui.Spacer()
							uikit.RenderPillButton(p, "dren-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
								if !rm.Busy {
									rm.Open = false
									m.modalRev.Bump()
								}
							})
							uikit.RenderPrimaryAction(p, "dren-ok", uikit.IconCheck, i18n.T("t_disk_browse_btn_rename"), func() {
								if !rm.Busy {
									m.confirmDiskRenameAsync()
								}
							})
						})
					})
				})
			})
		})
	})
}
