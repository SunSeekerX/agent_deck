package ui

import (
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderAccountNoteModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.noteModal.Open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("accounts_note_modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					m.noteModal.Open = false
				}),
			})
			back := ui.Box().Key("anm-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(32)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 32)
			ui.Column().Key("anm-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(33)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				panel := ui.Column().Key("anm-panel").Selectable().Style(s.Width(m.coreModalWidth(420, 32)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_accounts_note_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_accounts_note_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderIconButton(p, "anm-close", uikit.IconClose, i18n.T("t_accounts_action_close"), false, func() {
							m.noteModal.Open = false
							m.bumpModal()
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					ui.Column().Style(s.Padding(14, 16), s.Gap(9)).Children(func() {
						ui.Text(func() string {
							m.modalRev.Track()
							if strings.TrimSpace(m.noteModal.AccountRaw) != "" {
								return m.noteModal.AgentName + " · " + m.FormatAccountDisplay(m.noteModal.AccountRaw)
							}
							return m.noteModal.AccountLabel
						}).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
						uikit.RenderFieldLabel(p, i18n.T("t_accounts_note_modal_label"), i18n.T("t_accounts_note_modal_hint"))
						uikit.RenderStyledInputDynamicPassword(p, "anm-input", &m.noteModal.Note, i18n.T("t_accounts_note_modal_placeholder"), i18n.T("t_accounts_note_modal_aria"), func() bool {
							m.modalRev.Track()
							return m.privacyMask && strings.TrimSpace(m.noteModal.Note) != ""
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Wrap(true)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "anm-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
							m.noteModal.Open = false
							m.bumpModal()
						})

						uikit.RenderPrimaryAction(p, "anm-save", uikit.IconCheck, i18n.T("t_accounts_note_modal_save"), func() {
							m.commitAccountNoteModal()
						})
					})
				})
			})
		})
	})
}

type accountSwitchGuardBodyKey struct {
	modalRev         uint64
	targetID         string
	hasUnsaved       bool
	saveCurrentFirst bool
	busy             bool
	privacyMask      bool
}

func (m *Module) renderAccountSwitchGuardModal(p uikit.Palette) {
	st := &m.switchGuard

	ui.Show(func() bool {
		m.modalRev.Track()
		return st.Open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("accounts_switch_guard_modal", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("asg-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(33)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 33)
			ui.Column().Key("asg-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(34)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				panel := ui.Column().Key("asg-panel").Selectable().Style(s.Width(m.coreModalWidth(470, 32)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_accounts_confirm_switch_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconSwitch).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_accounts_confirm_switch_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderIconButton(p, "asg-close", uikit.IconClose, i18n.T("t_accounts_action_close"), false, func() {
							if !st.Busy {
								st.Open = false
								m.bumpModal()
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.DynamicOn(func() accountSwitchGuardBodyKey {
						m.modalRev.Track()
						return accountSwitchGuardBodyKey{
							modalRev:         m.modalRev.Peek(),
							targetID:         st.Target.ID,
							hasUnsaved:       st.UnsavedCurrent != nil && st.UnsavedCurrent.OAuth != nil,
							saveCurrentFirst: st.SaveCurrentFirst,
							busy:             st.Busy,
							privacyMask:      m.privacyMask,
						}
					}, func(_ accountSwitchGuardBodyKey) {
						ui.Column().Style(s.Width(s.Fill)).Children(func() {
							ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
								msg := i18n.Tf("t_accounts_confirm_switch_msg", i18n.Args{
									"agent":   firstNonEmpty(st.Target.AgentName, st.Target.AgentID),
									"env":     m.maskEnvLabel(firstNonEmpty(st.Target.EnvLabel, st.Target.EnvID)),
									"account": m.FormatAccountDisplay(st.Target.Account),
									"extra":   accountSwitchExtraHint(st.Target.AgentID),
								})

								ui.Text(msg).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.Text))

								if st.UnsavedCurrent != nil && st.UnsavedCurrent.OAuth != nil {
									ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(7), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.45))).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
											ui.Text(i18n.T("t_accounts_guard_unsaved_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Warning))
										})

										ui.Text(i18n.Tf("t_accounts_guard_unsaved_desc", i18n.Args{
											"account": m.FormatAccountDisplay(st.UnsavedCurrent.OAuth.Account),
										})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
										renderModalCheckboxRow(p, "asg-save-first", i18n.T("t_accounts_guard_save_current_first"), st.SaveCurrentFirst, func() {
											st.SaveCurrentFirst = !st.SaveCurrentFirst
											m.bumpModal()
										})
									})
								}
							})

							ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

							ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Wrap(true)).Children(func() {
								ui.Spacer()
								uikit.RenderPillButton(p, "asg-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
									if !st.Busy {
										st.Open = false
										m.bumpModal()
									} else {
										uikit.MarkScopedUpdate()
									}
								})

								okLbl := i18n.T("t_accounts_confirm_switch_ok")
								if st.UnsavedCurrent != nil && st.SaveCurrentFirst {
									okLbl = i18n.T("t_accounts_guard_btn_save_and_switch")
								}
								uikit.RenderPrimaryAction(p, "asg-ok", uikit.IconSwitch, okLbl, func() {
									if !st.Busy {
										target := st.Target
										unsavedCur := st.UnsavedCurrent
										saveFirst := st.SaveCurrentFirst && unsavedCur != nil
										st.Open = false
										m.bumpModal()
										if saveFirst {
											m.captureThenSwitchAccountAsync(*unsavedCur, target)
										} else {
											m.switchSavedAccountAsync(target)
										}
									} else {
										uikit.MarkScopedUpdate()
									}
								})
							})
						})
					})
				})
			})
		})
	})
}

type vaultCryptoFeedbackKey struct {
	modalRev  uint64
	errMsg    string
	statusMsg string
	busy      bool
}

func (m *Module) renderVaultCryptoModal(p uikit.Palette) {
	st := &m.vaultCrypto

	ui.Show(func() bool {
		m.modalRev.Track()
		return st.Open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("accounts_vault_crypto_modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					if !st.Busy {
						st.ShowPass = false
						st.Open = false
					}
				}),
				Busy: func() bool {
					m.modalRev.Track()
					return st.Busy
				},
			})
			back := ui.Box().Key("acv-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(34)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 34)
			ui.Column().Key("acv-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(35)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				panel := ui.Column().Key("acv-panel").Selectable().Style(s.Width(m.coreModalWidth(520, 32)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_accounts_crypto_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					passSig := uikit.BindString(&st.Passphrase)
					fileSig := uikit.BindString(&st.FilePath)
					payloadSig := uikit.BindString(&st.Payload)
					showPassSig := ui.NewSignal(st.ShowPass)
					modeSig := uikit.BindInt(&st.Mode, func(_ int) {
						st.ShowPass = false
						showPassSig.Set(false)
						st.ErrMsg = ""
						st.StatusMsg = ""
						m.bumpModal()
					})

					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_accounts_crypto_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderIconButton(p, "acv-close", uikit.IconClose, i18n.T("t_accounts_action_close"), false, func() {
							if !st.Busy {
								st.ShowPass = false
								st.Open = false
								m.bumpModal()
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						uikit.RenderSegmented(p, modeSig,
							i18n.T("t_accounts_crypto_tab_export"),
							i18n.T("t_accounts_crypto_tab_import"),
						).Key("acv-mode")

						ui.Text(i18n.T("t_accounts_crypto_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

						// 口令输入（Password(func() bool) 切换显隐零重建不丢焦点）
						ui.Column().Style(s.Gap(5)).Children(func() {
							ui.Row().Style(s.Align(s.Center)).Children(func() {
								ui.Text(i18n.T("t_accounts_crypto_pass_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
								ui.DynamicOn(func() bool {
									m.modalRev.Track()
									return showPassSig.Get() && st.ShowPass
								}, func(shown bool) {
									eyeLbl := i18n.T("t_agents_form_show_key")
									if shown {
										eyeLbl = i18n.T("t_agents_form_hide_key")
									}
									uikit.RenderToggleChip(p, "acv-showpass", eyeLbl, shown, func() {
										next := !(showPassSig.Get() && st.ShowPass)
										st.ShowPass = next
										showPassSig.Set(next)
										uikit.MarkScopedUpdate()
									})
								})
							})
							ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
								box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									ui.TextInputBase(passSig).
										Placeholder(i18n.T("t_accounts_crypto_pass_ph")).
										Password(func() bool {
											m.modalRev.Track()
											return !(showPassSig.Get() && st.ShowPass)
										}).
										Key("acv-pass").
										Label(i18n.T("t_accounts_crypto_pass_aria")).
										Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
								})
							})
						})

						// 文件路径输入
						ui.Column().Style(s.Gap(5)).Children(func() {
							uikit.RenderFieldLabel(p, i18n.T("t_accounts_crypto_file_label"), i18n.T("t_accounts_crypto_file_hint"))
							ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
								box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									ui.TextInputBase(fileSig).
										Placeholder("~/agent_deck_oauth_vault.enc.json").
										Password(func() bool {
											m.modalRev.Track()
											return m.privacyMask && privacy.MaskPath(fileSig.Get()) != fileSig.Get()
										}).
										Key("acv-filepath").
										Label(i18n.T("t_accounts_crypto_file_aria")).
										Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
								})
							})
						})

						ui.Show(func() bool { return modeSig.Get() == 1 }, func() {
							ui.Column().Style(s.Gap(5)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_accounts_crypto_blob_label"), i18n.T("t_accounts_crypto_blob_hint"))
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
									uikit.StyleInputBox(box, p, false)
									box.Children(func() {
										ui.TextInputBase(payloadSig).
											Placeholder(i18n.T("t_accounts_crypto_blob_ph")).
											Key("acv-blob").
											Label(i18n.T("t_accounts_crypto_blob_aria")).
											Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
									})
								})
							})
						})

						ui.DynamicOn(func() vaultCryptoFeedbackKey {
							m.modalRev.Track()
							return vaultCryptoFeedbackKey{
								modalRev:  m.modalRev.Peek(),
								errMsg:    st.ErrMsg,
								statusMsg: st.StatusMsg,
								busy:      st.Busy,
							}
						}, func(fk vaultCryptoFeedbackKey) {
							if fk.errMsg == "" && fk.statusMsg == "" {
								return
							}
							ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
								if fk.errMsg != "" {
									ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(6), s.Radius(7), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)), s.Align(s.Center)).Children(func() {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
										ui.Text(fk.errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
									})
								}
								if fk.statusMsg != "" {
									ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(6), s.Radius(7), s.Background(p.SuccessSoft), s.BorderWidth(1), s.BorderColor(p.Success.Alpha(0.35)), s.Align(s.Center)).Children(func() {
										ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Success), s.NoShrink(true))
										ui.Text(fk.statusMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Success), s.Grow(1))
									})
								}
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.DynamicOn(modeSig.Get, func(mode int) {
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Wrap(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "acv-cancel", nil, i18n.T("t_accounts_action_close"), false, func() {
								if !st.Busy {
									st.ShowPass = false
									st.Open = false
									m.bumpModal()
								} else {
									uikit.MarkScopedUpdate()
								}
							})

							if mode == 0 {
								uikit.RenderPillButton(p, "acv-exp-copy", uikit.IconCopy, i18n.T("t_accounts_crypto_btn_export_copy"), false, func() {
									if !st.Busy {
										m.exportVaultCryptoAsync(false)
										m.bumpModal()
									} else {
										uikit.MarkScopedUpdate()
									}
								})

								uikit.RenderPrimaryAction(p, "acv-exp-file", uikit.IconDownload, i18n.T("t_accounts_crypto_btn_export_file"), func() {
									if !st.Busy {
										m.exportVaultCryptoAsync(true)
										m.bumpModal()
									} else {
										uikit.MarkScopedUpdate()
									}
								})
							} else {
								ui.Show(func() bool {
									return strings.TrimSpace(payloadSig.Get()) != ""
								}, func() {
									uikit.RenderPillButton(p, "acv-imp-text", uikit.IconCheck, i18n.T("t_accounts_crypto_btn_import_text"), false, func() {
										if !st.Busy {
											m.importVaultCryptoAsync(false)
											m.bumpModal()
										} else {
											uikit.MarkScopedUpdate()
										}
									})
								})
								uikit.RenderPrimaryAction(p, "acv-imp-file", uikit.IconUpload, i18n.T("t_accounts_crypto_btn_import_file"), func() {
									if !st.Busy {
										m.importVaultCryptoAsync(true)
										m.bumpModal()
									} else {
										uikit.MarkScopedUpdate()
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

func accountSwitchExtraHint(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "kiro", "kiro_cli":
		return i18n.T("t_accounts_confirm_switch_extra_kiro")
	case "claude":
		return i18n.T("t_accounts_confirm_switch_extra_claude")
	case "copilot", "vscode_copilot":
		return i18n.T("t_accounts_confirm_switch_extra_copilot")
	case "antigravity", "antigravity_cli":
		return i18n.T("t_accounts_confirm_switch_extra_antigravity")
	default:
		return ""
	}
}

type accountEnvSyncBodyKey struct {
	modalRev          uint64
	probeSeq          uint64
	probing           bool
	busy              bool
	mode              int
	targetActiveAcc   string
	targetActiveSaved bool
	targetCanSwitch   bool
	saveTargetFirst   bool
	sourceInTarget    bool
	sourceID          string
	targetEnvID       string
	locale            string
	privacyMask       bool
}

func (m *Module) renderAccountEnvSyncModal(p uikit.Palette) {
	st := &m.envSync

	ui.Show(func() bool {
		m.modalRev.Track()
		return st.Open
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("accounts_env_sync_modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					if !st.Busy {
						st.Open = false
					}
				}),
				Busy: func() bool {
					m.modalRev.Track()
					return st.Busy
				},
			})
			back := ui.Box().Key("aes-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(35), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 35)

			ui.Column().Key("aes-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(36), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				title := i18n.T("t_accounts_env_sync_modal_title")
				panel := ui.Column().Key("aes-panel").Selectable().Style(
					s.Width(m.coreModalWidth(520, 44)),
					s.MaxWidth(s.Percent(100)),
					s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 640, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					modeSig := uikit.BindInt(&st.Mode, func(_ int) {
						m.bumpModal()
					})

					makeBodyKey := func() accountEnvSyncBodyKey {
						m.modalRev.Track()
						activeAcc := ""
						canSwitch := false
						if st.TargetActive != nil && st.TargetActive.Active {
							activeAcc = st.TargetActive.Account
							canSwitch = st.TargetActive.CanSwitch
						}
						return accountEnvSyncBodyKey{
							modalRev:          m.modalRev.Peek(),
							probeSeq:          st.ProbeSeq,
							probing:           st.Probing,
							busy:              st.Busy,
							mode:              st.Mode,
							targetActiveAcc:   activeAcc,
							targetActiveSaved: st.TargetActiveSaved,
							targetCanSwitch:   canSwitch,
							saveTargetFirst:   st.SaveTargetFirst,
							sourceInTarget:    st.SourceInTarget,
							sourceID:          st.Source.ID,
							targetEnvID:       st.TargetEnv.ID,
							locale:            i18n.Active(),
							privacyMask:       m.privacyMask,
						}
					}

					// Header
					ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconSwitch).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderIconButton(p, "aes-close", uikit.IconClose, i18n.T("t_accounts_action_close"), false, func() {
							if !st.Busy {
								st.Open = false
								m.bumpModal()
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Scrollable body
					ui.ScrollView().Key("aes-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(11)).Children(func() {
							// Source -> Target & live target login status summary card
							ui.DynamicOn(makeBodyKey, func(k accountEnvSyncBodyKey) {
								srcEnvLabel := m.maskEnvLabel(firstNonEmpty(st.Source.EnvLabel, st.Source.EnvID))
								dstEnvLabel := m.maskEnvLabel(firstNonEmpty(st.TargetEnv.Label, st.TargetEnv.ID))
								ui.Column().Style(
									s.Width(s.Fill), s.Padding(10, 12), s.Gap(6), s.Radius(8),
									s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
								).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
										uikit.RenderAgentIcon(p, st.Source.AgentID, 22)
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
											ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
												ui.Text(firstNonEmpty(st.Source.AgentName, st.Source.AgentID)).
													Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
												ui.Text(m.FormatAccountDisplay(st.Source.Account)).
													Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
											})
											ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
												ui.Text(i18n.T("t_accounts_env_sync_route_label")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
												ui.Text(srcEnvLabel + " -> " + dstEnvLabel).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
											})
										})
									})

									ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										ui.Text(i18n.T("t_accounts_env_sync_target_status_label")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true))
										switch {
										case k.probing:
											ui.Text(i18n.T("t_accounts_env_sync_probing")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
										case k.targetActiveAcc != "":
											ui.Text(m.FormatAccountDisplay(k.targetActiveAcc)).
												Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
											if k.targetActiveSaved {
												uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_accounts_env_sync_target_saved"))
											} else {
												uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_accounts_env_sync_target_unsaved"))
											}
										default:
											uikit.RenderBadge(p, p.Card, p.TextMuted, i18n.T("t_accounts_env_sync_target_none"))
										}
									})
								})
							})

							// Mode selector (default: 0 = Copy to target vault only)
							uikit.RenderSegmented(p, modeSig,
								i18n.T("t_accounts_env_sync_mode_copy"),
								i18n.T("t_accounts_env_sync_mode_switch"),
							).Key("aes-mode")

							// Mode-specific details & overwrite protection guard
							ui.DynamicOn(makeBodyKey, func(k accountEnvSyncBodyKey) {
								if k.mode == 0 {
									ui.Column().Style(
										s.Width(s.Fill), s.Padding(10, 12), s.Gap(6), s.Radius(8),
										s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
									).Children(func() {
										ui.Text(i18n.T("t_accounts_env_sync_copy_desc")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
										if k.sourceInTarget {
											ui.Text(i18n.T("t_accounts_env_sync_already_in_target")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
										}
									})
									return
								}

								// Mode 1: Copy & Immediately Switch
								ui.Column().Style(s.Width(s.Fill), s.Gap(9)).Children(func() {
									dstEnvLabel := firstNonEmpty(st.TargetEnv.Label, st.TargetEnv.ID)
									ui.Text(i18n.Tf("t_accounts_env_sync_switch_desc", i18n.Args{
										"agent": firstNonEmpty(st.Source.AgentName, st.Source.AgentID),
										"env":   dstEnvLabel,
										"extra": accountSwitchExtraHint(st.Source.AgentID),
									})).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))

									if !k.probing && m.envSyncHasUnsavedTarget() {
										ui.Column().Style(
											s.Width(s.Fill), s.Padding(10, 12), s.Gap(7), s.Radius(8),
											s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.45)),
										).Children(func() {
											ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
												ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
												ui.Text(i18n.T("t_accounts_env_sync_unsaved_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Warning))
											})
											ui.Text(i18n.Tf("t_accounts_env_sync_unsaved_desc", i18n.Args{
												"env":     dstEnvLabel,
												"account": m.FormatAccountDisplay(k.targetActiveAcc),
											})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
											if k.targetCanSwitch && st.TargetAgent != nil {
												renderModalCheckboxRow(p, "aes-save-first", i18n.T("t_accounts_guard_save_current_first"), st.SaveTargetFirst, func() {
													st.SaveTargetFirst = !st.SaveTargetFirst
													m.bumpModal()
												})
											}
										})
									}
								})
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// Footer
					ui.DynamicOn(makeBodyKey, func(k accountEnvSyncBodyKey) {
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Background(p.Card), s.Wrap(true), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "aes-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
								if !st.Busy {
									st.Open = false
									m.bumpModal()
								} else {
									uikit.MarkScopedUpdate()
								}
							})

							if k.mode == 0 {
								uikit.RenderPrimaryAction(p, "aes-ok-copy", uikit.IconCopy, i18n.T("t_accounts_env_sync_btn_copy"), func() {
									m.commitAccountEnvSyncModal()
								})
								return
							}

							if k.probing {
								uikit.RenderPillButton(p, "aes-probing", uikit.IconRefresh, i18n.T("t_accounts_env_sync_probing"), true, nil)
								return
							}

							hasUnsaved := m.envSyncHasUnsavedTarget()
							if hasUnsaved && k.saveTargetFirst && k.targetCanSwitch && st.TargetAgent != nil {
								uikit.RenderPrimaryAction(p, "aes-ok-save-switch", uikit.IconSwitch, i18n.T("t_accounts_guard_btn_save_and_switch"), func() {
									m.commitAccountEnvSyncModal()
								})
								return
							}
							if hasUnsaved {
								uikit.RenderDangerAction(p, "aes-ok-switch-overwrite", uikit.IconSwitch, i18n.T("t_accounts_env_sync_btn_switch_overwrite"), func() {
									m.commitAccountEnvSyncModal()
								})
								return
							}
							uikit.RenderPrimaryAction(p, "aes-ok-copy-switch", uikit.IconSwitch, i18n.T("t_accounts_env_sync_btn_copy_and_switch"), func() {
								m.commitAccountEnvSyncModal()
							})
						})
					})
				})
			})
		})
	})
}

func renderModalCheckboxRow(p uikit.Palette, key, label string, checked bool, onClick func()) {
	btn := ui.ButtonBase().Key(key).Style(
		s.Width(s.Fill), s.Padding(4, 6), s.Radius(6), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(p.Card)), uikit.ControlMotion,
	).Label(label)
	btn.Children(func() {
		if checked {
			ui.Box().Style(
				uikit.SizeAttr(15, 15), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(p.Accent), s.BorderWidth(1), s.BorderColor(p.Accent),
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
			weight = 600
		}

		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(weight))), s.TextColor(fg), s.Grow(1))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}
