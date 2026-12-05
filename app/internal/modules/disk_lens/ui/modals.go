package ui

import (
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderDiskDeleteModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("disk-del-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			dm := &m.diskWS.DeleteModal
			if !dm.Open {
				return
			}
			back := ui.Box(c.Key("ddel-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !dm.Busy {
				dm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("ddel-panel")).Selectable().Width(m.modalWidth(c, 520, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_del_title_perm")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					hdrBg := p.WarningSoft
					hdrCol := p.Warning
					title := i18n.T("t_disk_del_title_recycle")
					if dm.Permanent {
						hdrBg = p.DangerSoft
						hdrCol = p.Danger
						title = i18n.T("t_disk_del_title_perm")
					}
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(hdrBg).
						BorderWidth(0, 0, 1, 0).BorderColor(hdrCol.Alpha(0.30)).Children(func() {
						ui.Icon(c, uikit.IconTrash).Size(16, 16).TextColor(hdrCol).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "ddel-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !dm.Busy {
							dm.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if len(dm.Items) == 1 {
							it := dm.Items[0]
							ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, it.Path).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
							})
							ui.Text(c, i18n.Tf("t_disk_del_target_size", i18n.Args{
								"size":  disklens.FormatBytes(it.SizeBytes),
								"files": disklens.FormatCount(uint64(it.FileCount)),
							})).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text)
							if it.Attr != nil {
								ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
									bg, fg := diskSafetyColors(p, it.Attr.Safety, it.Attr.IsLeftover)
									uikit.RenderBadge(c, p, bg, fg, it.Attr.LocalizedName(m.effectiveLocale()))
									uikit.RenderBadge(c, p, bg, fg, diskSafetyLabel(it.Attr.Safety))
								})
								if note := it.Attr.LocalizedNote(m.effectiveLocale()); note != "" {
									ui.Text(c, note).FontSize(p.FS(12)).TextColor(p.TextSecondary)
								}
							}
						} else {
							ui.Text(c, i18n.Tf("t_disk_del_batch_summary", i18n.Args{
								"count": len(dm.Items),
								"size":  disklens.FormatBytes(dm.TotalBytes),
							})).FontSize(p.FS(13)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text)
							if dm.ProtectedSkip > 0 {
								uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_disk_multi_protected_skipped", i18n.Args{"count": dm.ProtectedSkip}))
							}
							ui.Scroll(c).MaxHeight(200).Children(func() {
								ui.Column(c).Gap(4).Children(func() {
									limit := len(dm.Items)
									if limit > 25 {
										limit = 25
									}
									for i := 0; i < limit; i++ {
										it := dm.Items[i]
										ui.Row(c).FillWidth().Padding(5, 8).Radius(6).Gap(8).AlignItems(ui.Center).
											Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
											ui.Text(c, it.Path).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
											ui.Text(c, disklens.FormatBytes(it.SizeBytes)).FontSize(p.FS(11)).FontFeatures("tnum").FontWeight(p.FW(600)).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Shrink(0).SingleLine()
										})
									}
									if len(dm.Items) > limit {
										ui.Text(c, i18n.Tf("t_disk_del_batch_more", i18n.Args{"count": len(dm.Items) - limit})).FontSize(p.FS(11)).TextColor(p.TextMuted)
									}
								})
							})
						}

						if dm.IsWSL {
							ui.Text(c, i18n.T("t_disk_del_warning_wsl")).FontSize(p.FS(11.5)).TextColor(p.Warning)
						} else if dm.Permanent {
							ui.Text(c, i18n.T("t_disk_del_warning_perm")).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}

						if dm.ErrMsg != "" {
							ui.Text(c, dm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "ddel-cancel", nil, i18n.T("t_accounts_action_cancel"), false) && !dm.Busy {
							dm.Open = false
						}
						if dm.Permanent {
							if uikit.RenderDangerAction(c, p, "ddel-ok", uikit.IconTrash, i18n.T("t_disk_del_confirm_perm")) && !dm.Busy {
								m.confirmDiskDeleteAsync()
							}
						} else {
							if uikit.RenderPrimaryAction(c, p, "ddel-ok", uikit.IconTrash, i18n.T("t_disk_del_confirm_recycle")) && !dm.Busy {
								m.confirmDiskDeleteAsync()
							}
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskTagModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("disk-tag-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			tm := &m.diskWS.TagModal
			if !tm.Open {
				return
			}
			back := ui.Box(c.Key("dtag-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				tm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("dtag-panel")).Selectable().Width(m.modalWidth(c, 520, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_tag_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Rail).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconTag).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_disk_tag_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "dtag-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							tm.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Box(c).FillWidth().Padding(6, 10).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, tm.Path).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_disk_tag_field_app"), "")
						uikit.RenderStyledInput(c, p, "dtag-app", &tm.AppName, i18n.T("t_disk_tag_field_app_ph"), i18n.T("t_disk_tag_field_app"), false)

						uikit.RenderFieldLabel(c, p, i18n.T("t_disk_tag_field_role"), "")
						roles := []disklens.FolderRole{
							disklens.RoleCache, disklens.RoleTemp, disklens.RoleBuild, disklens.RoleModels,
							disklens.RoleUserData, disklens.RoleProgram, disklens.RoleLogs, disklens.RoleOther,
						}
						ui.Row(c).Gap(5).Wrap().Children(func() {
							for _, r := range roles {
								if uikit.RenderToggleChip(c, p, "dtr-"+string(r), diskRoleLabel(r), tm.Role == r) {
									tm.Role = r
								}
							}
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_disk_tag_field_safety"), "")
						safeties := []disklens.SafetyLevel{
							disklens.SafetySafe, disklens.SafetyReauth, disklens.SafetyCaution,
						}
						ui.Row(c).Gap(5).Wrap().Children(func() {
							for _, s := range safeties {
								if uikit.RenderToggleChip(c, p, "dts-"+string(s), diskSafetyLabel(s), tm.Safety == s) {
									tm.Safety = s
								}
							}
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_disk_tag_field_note"), "")
						uikit.RenderStyledInput(c, p, "dtag-note", &tm.Note, i18n.T("t_disk_tag_field_note_ph"), i18n.T("t_disk_tag_field_note"), false)

						if tm.ErrMsg != "" {
							ui.Text(c, tm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "dtag-cancel", nil, i18n.T("t_accounts_action_cancel"), false) {
							tm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "dtag-save", uikit.IconCheck, i18n.T("t_disk_tag_btn_save")) {
							m.saveDiskCustomTag()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskRulesModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("disk-rules-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			rm := &m.diskWS.RulesModal
			if !rm.Open {
				return
			}
			back := ui.Box(c.Key("drules-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !rm.Syncing {
				rm.Open = false
			}

			st := m.diskWS.RuleMgr.Status(m.config().DiskLens.RulesFeedURL)
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("drules-panel")).Selectable().Width(m.modalWidth(c, 580, 48)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_rules_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Rail).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconGlobe).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_disk_rules_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "drules-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !rm.Syncing {
							rm.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Column(c).FillWidth().Padding(10, 12).Gap(5).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, i18n.Tf("t_disk_rules_builtin_stat", i18n.Args{
								"ver":   st.BuiltinVersion,
								"apps":  st.BuiltinApps,
								"rules": st.BuiltinRules,
							})).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)

							if st.OnlineRules > 0 {
								ui.Text(c, i18n.Tf("t_disk_rules_online_stat", i18n.Args{
									"ver":   st.OnlineVersion,
									"rules": st.OnlineRules,
								})).FontSize(p.FS(11.5)).TextColor(p.Success)
							} else {
								ui.Text(c, i18n.T("t_disk_rules_online_none")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							}

							ui.Text(c, i18n.Tf("t_disk_rules_user_stat", i18n.Args{"count": st.UserRules})).FontSize(p.FS(11.5)).TextColor(p.Accent)
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_disk_rules_feed_label"), "")
						uikit.RenderStyledInput(c, p, "drules-url", &rm.FeedURLDraft, i18n.T("t_disk_rules_feed_ph"), i18n.T("t_disk_rules_feed_label"), false)

						if rm.StatusMsg != "" {
							ui.Text(c, rm.StatusMsg).FontSize(p.FS(11.5)).TextColor(p.Success)
						}
						if rm.ErrMsg != "" {
							ui.Text(c, rm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(7).AlignItems(ui.Center).Background(p.Card).Wrap().Children(func() {
						if uikit.RenderPillButton(c, p, "drules-import", uikit.IconUpload, i18n.T("t_disk_rules_btn_import"), false) {
							m.importDiskRulesFileAsync()
						}
						if uikit.RenderPillButton(c, p, "drules-export", uikit.IconDownload, i18n.T("t_disk_rules_btn_export"), false) {
							m.exportDiskUserRulesFileAsync()
						}
						if st.OnlineRules > 0 {
							if uikit.RenderPillButton(c, p, "drules-clear", uikit.IconTrash, i18n.T("t_disk_rules_btn_clear_online"), false) {
								_ = m.diskWS.RuleMgr.ClearOnlineRules()
								m.reattributeActiveDiskTree()
							}
						}
						ui.Spacer(c)
						syncLbl := i18n.T("t_disk_rules_btn_sync")
						if rm.Syncing {
							syncLbl = i18n.T("t_disk_rules_btn_syncing")
						}
						if uikit.RenderPrimaryAction(c, p, "drules-sync", uikit.IconRefresh, syncLbl) && !rm.Syncing {
							m.syncDiskOnlineRulesAsync()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskVHDXModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("disk-vhdx-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			vm := &m.diskWS.VHDXModal
			if !vm.Open || vm.Summary == nil {
				return
			}
			back := ui.Box(c.Key("dvhdx-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				vm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("dvhdx-panel")).Selectable().Width(m.modalWidth(c, 580, 48)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_vhdx_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.WarningSoft).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.30)).Children(func() {
						ui.Icon(c, uikit.IconDisk).Size(16, 16).TextColor(p.Warning).Shrink(0)
						ui.Text(c, i18n.T("t_disk_vhdx_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "dvhdx-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							vm.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Text(c, i18n.Tf("t_disk_vhdx_banner_desc", i18n.Args{
							"physical": disklens.FormatBytes(vm.Summary.PhysicalBytes),
							"used":     disklens.FormatBytes(vm.Summary.LogicalUsedBytes),
						})).FontSize(p.FS(12.5)).TextColor(p.Text)

						ui.Text(c, i18n.T("t_disk_vhdx_modal_warn")).FontSize(p.FS(11.5)).TextColor(p.Warning)

						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, vm.Plan.FullPowerShell).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						if uikit.RenderPillButton(c, p, "dvhdx-copy", uikit.IconCopy, i18n.T("t_disk_vhdx_btn_copy_ps"), false) {
							m.copyText(i18n.T("t_disk_vhdx_btn_copy_ps"), vm.Plan.FullPowerShell)
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "dvhdx-cancel", nil, i18n.T("t_modals_action_close"), false) {
							vm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "dvhdx-run", uikit.IconTerminal, i18n.T("t_disk_vhdx_btn_run_term")) {
							m.runDiskVHDXCompactInTerminal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskNewFolderModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("disk-newdir-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			nm := &m.diskWS.NewFolderModal
			if !nm.Open {
				return
			}
			back := ui.Box(c.Key("dnewdir-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !nm.Busy {
				nm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("dnewdir-panel")).Selectable().Width(m.modalWidth(c, 440, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_modal_new_folder_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Rail).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconFolder).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_disk_modal_new_folder_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "dnewdir-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !nm.Busy {
							nm.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Box(c).FillWidth().Padding(6, 10).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, nm.ParentDir).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
						})
						uikit.RenderStyledInput(c, p, "dnewdir-name", &nm.NameDraft, i18n.T("t_disk_modal_new_folder_ph"), i18n.T("t_disk_modal_new_folder_title"), false)
						if c.Shortcut(0, ui.KeyEnter) && !nm.Busy {
							m.confirmDiskNewFolderAsync()
						}
						if nm.ErrMsg != "" {
							ui.Text(c, nm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "dnewdir-cancel", nil, i18n.T("t_accounts_action_cancel"), false) && !nm.Busy {
							nm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "dnewdir-ok", uikit.IconCheck, i18n.T("t_disk_browse_btn_new_folder")) && !nm.Busy {
							m.confirmDiskNewFolderAsync()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderDiskRenameModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("disk-rename-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			rm := &m.diskWS.RenameModal
			if !rm.Open {
				return
			}
			back := ui.Box(c.Key("dren-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !rm.Busy {
				rm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("dren-panel")).Selectable().Width(m.modalWidth(c, 460, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_disk_modal_rename_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Rail).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconEdit).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_disk_modal_rename_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "dren-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !rm.Busy {
							rm.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Box(c).FillWidth().Padding(6, 10).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, rm.TargetPath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
						})
						uikit.RenderStyledInput(c, p, "dren-name", &rm.NameDraft, i18n.T("t_disk_modal_rename_ph"), i18n.T("t_disk_modal_rename_title"), false)
						if c.Shortcut(0, ui.KeyEnter) && !rm.Busy {
							m.confirmDiskRenameAsync()
						}
						if rm.ErrMsg != "" {
							ui.Text(c, rm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "dren-cancel", nil, i18n.T("t_accounts_action_cancel"), false) && !rm.Busy {
							rm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "dren-ok", uikit.IconCheck, i18n.T("t_disk_browse_btn_rename")) && !rm.Busy {
							m.confirmDiskRenameAsync()
						}
					})
				})
			})
		})
	})
}
