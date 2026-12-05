package ui

import (
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderAccountNoteModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("acc-note-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.noteModal.Open {
				return
			}
			back := ui.Box(c.Key("anm-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.noteModal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("anm-panel")).Selectable().Width(m.coreModalWidth(c, 420, 32)).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_accounts_note_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_accounts_note_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "anm-close", uikit.IconClose, i18n.T("t_accounts_action_close"), false) {
							m.noteModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(9).Children(func() {
						ui.Text(c, m.noteModal.AccountLabel).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
						uikit.RenderFieldLabel(c, p, i18n.T("t_accounts_note_modal_label"), i18n.T("t_accounts_note_modal_hint"))
						uikit.RenderStyledInput(c, p, "anm-input", &m.noteModal.Note, i18n.T("t_accounts_note_modal_placeholder"), i18n.T("t_accounts_note_modal_aria"), false)
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Background(p.Card).Wrap().Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "anm-cancel", nil, i18n.T("t_accounts_action_cancel"), false) {
							m.noteModal.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "anm-save", uikit.IconCheck, i18n.T("t_accounts_note_modal_save")) {
							m.commitAccountNoteModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderAccountSwitchGuardModal(c *ui.Context, p uikit.Palette) {
	st := &m.switchGuard
	if !st.Open {
		return
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("acc-swguard-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(33).Children(func() {
			back := ui.Box(c.Key("asg-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !st.Busy {
				st.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("asg-panel")).Selectable().Width(m.coreModalWidth(c, 470, 32)).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_accounts_confirm_switch_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Icon(c, uikit.IconSwitch).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_accounts_confirm_switch_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "asg-close", uikit.IconClose, i18n.T("t_accounts_action_close"), false) && !st.Busy {
							st.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						extra := ""
						switch strings.ToLower(strings.TrimSpace(st.Target.AgentID)) {
						case "kiro":
							extra = i18n.T("t_accounts_confirm_switch_extra_kiro")
						case "claude":
							extra = i18n.T("t_accounts_confirm_switch_extra_claude")
						case "copilot", "vscode_copilot":
							extra = i18n.T("t_accounts_confirm_switch_extra_copilot")
						case "antigravity":
							extra = i18n.T("t_accounts_confirm_switch_extra_antigravity")
						}
						msg := i18n.Tf("t_accounts_confirm_switch_msg", i18n.Args{
							"agent":   firstNonEmpty(st.Target.AgentName, st.Target.AgentID),
							"env":     firstNonEmpty(st.Target.EnvLabel, st.Target.EnvID),
							"account": m.FormatAccountDisplay(st.Target.Account),
							"extra":   extra,
						})
						ui.Text(c, msg).FontSize(p.FS(12.5)).TextColor(p.Text)

						if st.UnsavedCurrent != nil && st.UnsavedCurrent.OAuth != nil {
							ui.Column(c).FillWidth().Padding(10, 12).Gap(7).Radius(8).
								Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.45)).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
									ui.Text(c, i18n.T("t_accounts_guard_unsaved_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Warning)
								})
								ui.Text(c, i18n.Tf("t_accounts_guard_unsaved_desc", i18n.Args{
									"account": m.FormatAccountDisplay(st.UnsavedCurrent.OAuth.Account),
								})).FontSize(p.FS(11.5)).TextColor(p.Text)
								if renderModalCheckboxRow(c, p, "asg-save-first", i18n.T("t_accounts_guard_save_current_first"), st.SaveCurrentFirst) {
									st.SaveCurrentFirst = !st.SaveCurrentFirst
								}
							})
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Background(p.Card).Wrap().Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "asg-cancel", nil, i18n.T("t_accounts_action_cancel"), false) && !st.Busy {
							st.Open = false
						}
						okLbl := i18n.T("t_accounts_confirm_switch_ok")
						if st.UnsavedCurrent != nil && st.SaveCurrentFirst {
							okLbl = i18n.T("t_accounts_guard_btn_save_and_switch")
						}
						if uikit.RenderPrimaryAction(c, p, "asg-ok", uikit.IconSwitch, okLbl) && !st.Busy {
							target := st.Target
							unsavedCur := st.UnsavedCurrent
							saveFirst := st.SaveCurrentFirst && unsavedCur != nil
							st.Open = false
							if saveFirst {
								m.captureThenSwitchAccountAsync(*unsavedCur, target)
							} else {
								m.switchSavedAccountAsync(target)
							}
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderVaultCryptoModal(c *ui.Context, p uikit.Palette) {
	st := &m.vaultCrypto
	if !st.Open {
		return
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("acc-crypto-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(34).Children(func() {
			back := ui.Box(c.Key("acv-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !st.Busy {
				st.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("acv-panel")).Selectable().Width(m.coreModalWidth(c, 520, 32)).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_accounts_crypto_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_accounts_crypto_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "acv-close", uikit.IconClose, i18n.T("t_accounts_action_close"), false) && !st.Busy {
							st.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						prevMode := st.Mode
						ui.Segmented(c.Key("acv-mode"), &st.Mode,
							i18n.T("t_accounts_crypto_tab_export"),
							i18n.T("t_accounts_crypto_tab_import"),
						)
						if st.Mode != prevMode {
							st.ErrMsg = ""
							st.StatusMsg = ""
						}

						ui.Text(c, i18n.T("t_accounts_crypto_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

						// 口令输入
						ui.Column(c).Gap(5).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Children(func() {
								ui.Text(c, i18n.T("t_accounts_crypto_pass_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
								eyeLbl := i18n.T("t_agents_form_show_key")
								if st.ShowPass {
									eyeLbl = i18n.T("t_agents_form_hide_key")
								}
								if uikit.RenderToggleChip(c, p, "acv-showpass", eyeLbl, st.ShowPass) {
									st.ShowPass = !st.ShowPass
								}
							})
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "acv-pass", &st.Passphrase,
									i18n.T("t_accounts_crypto_pass_ph"), i18n.T("t_accounts_crypto_pass_aria"), !st.ShowPass)
							})
						})

						// 文件路径输入
						ui.Column(c).Gap(5).Children(func() {
							uikit.RenderFieldLabel(c, p, i18n.T("t_accounts_crypto_file_label"), i18n.T("t_accounts_crypto_file_hint"))
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "acv-filepath", &st.FilePath,
									"~/agent_deck_oauth_vault.enc.json", i18n.T("t_accounts_crypto_file_aria"), false)
							})
						})

						if st.Mode == 1 {
							ui.Column(c).Gap(5).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_accounts_crypto_blob_label"), i18n.T("t_accounts_crypto_blob_hint"))
								ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(c, p, "acv-blob", &st.Payload,
										i18n.T("t_accounts_crypto_blob_ph"), i18n.T("t_accounts_crypto_blob_aria"), false)
								})
							})
						}

						if st.ErrMsg != "" {
							ui.Row(c).FillWidth().Padding(7, 10).Gap(6).Radius(7).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Danger).Shrink(0)
								ui.Text(c, st.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
							})
						}
						if st.StatusMsg != "" {
							ui.Row(c).FillWidth().Padding(7, 10).Gap(6).Radius(7).Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, uikit.IconCheck).Size(13, 13).TextColor(p.Success).Shrink(0)
								ui.Text(c, st.StatusMsg).FontSize(p.FS(11.5)).TextColor(p.Success).Grow(1)
							})
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Background(p.Card).Wrap().Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "acv-cancel", nil, i18n.T("t_accounts_action_close"), false) && !st.Busy {
							st.Open = false
						}
						if st.Mode == 0 {
							if uikit.RenderPillButton(c, p, "acv-exp-copy", uikit.IconCopy, i18n.T("t_accounts_crypto_btn_export_copy"), false) && !st.Busy {
								m.exportVaultCryptoAsync(false)
							}
							if uikit.RenderPrimaryAction(c, p, "acv-exp-file", uikit.IconDownload, i18n.T("t_accounts_crypto_btn_export_file")) && !st.Busy {
								m.exportVaultCryptoAsync(true)
							}
						} else {
							if strings.TrimSpace(st.Payload) != "" {
								if uikit.RenderPillButton(c, p, "acv-imp-text", uikit.IconCheck, i18n.T("t_accounts_crypto_btn_import_text"), false) && !st.Busy {
									m.importVaultCryptoAsync(false)
								}
							}
							if uikit.RenderPrimaryAction(c, p, "acv-imp-file", uikit.IconUpload, i18n.T("t_accounts_crypto_btn_import_file")) && !st.Busy {
								m.importVaultCryptoAsync(true)
							}
						}
					})
				})
			})
		})
	})
}

func renderModalCheckboxRow(c *ui.Context, p uikit.Palette, key, label string, checked bool) bool {
	btn := ui.ButtonBase(c.Key(key)).FillWidth().Padding(4, 6).Radius(6).
		AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(label)
	if btn.Hovered() {
		btn.Background(p.Card)
	}
	btn.Children(func() {
		box := ui.Box(c).Size(15, 15).Radius(4).Center().Shrink(0)
		if checked {
			box.Background(p.Accent).Border(1, p.Accent).Children(func() {
				ui.Icon(c, uikit.IconCheck).Size(10, 10).TextColor(p.AccentText)
			})
		} else {
			box.Background(p.Card).Border(1, p.BorderStrong)
		}
		fg := p.TextSecondary
		weight := 500
		if checked {
			fg = p.Text
			weight = 600
		}
		ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(weight)).TextColor(fg).Grow(1)
	})
	return btn.Clicked()
}
