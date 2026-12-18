package ui

import (
	"agent_deck/internal/core/uikit"
	"fmt"
	"path"
	"strings"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxRenderedDiffLines = 1200

// renderSSHExtModals renders all extended SSH/SFTP/Cluster/Share/RevProxy/VaultLock modals.
func (a *Module) renderSSHExtModals(p uikit.Palette) {
	if a.sshWS == nil {
		return
	}
	a.renderSSHTermExtModals(p)
	a.renderSSHSFTPBookmarkModal(p)
	a.renderSSHSFTPSearchModal(p)
	a.renderSSHSFTPTailModal(p)
	a.renderSSHSFTPDiffModal(p)
	a.renderSSHExtEditConflictModal(p)
	a.renderSSHClusterModal(p)
	a.renderSSHHTTPShareModal(p)
	a.renderSSHRevProxyModal(p)
	a.renderSSHVaultLockModal(p)
}

// renderSSHVaultLockBanner renders a prominent top lock banner with one-click unlock when vault lock is active.
func (a *Module) renderSSHVaultLockBanner(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	ui.Show(func() bool {
		a.treeRev.Track()
		a.modalRev.Track()
		return ws.vaultLock != nil && ws.vaultLock.IsLocked()
	}, func() {
		ui.Row().Key("ssh-vault-lock-banner").Style(style.NoShrink(true), style.Width(style.Fill), style.Padding(8, 12), style.Gap(10), style.Background(p.WarningSoft), style.BorderColor(p.Warning.Alpha(0.5)), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Warning), style.NoShrink(true))
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
				ui.Text(i18n.T("t_ssh_vault_banner_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Warning), style.SingleLine(true))
				ui.Text(i18n.T("t_ssh_vault_banner_desc")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary), style.SingleLine(true))
			})
			uikit.RenderPrimaryAction(p, "ssh-vault-banner-unlock", uikit.IconKey, i18n.T("t_ssh_vault_unlock_btn"), func() {
				a.openVaultUnlockModal()
				a.bumpModal()
			})
		})
	})
}

// --- 1. SFTP bookmark add modal ---

func (a *Module) renderSSHSFTPBookmarkModal(p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpBookmarkModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(430, 470)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_sftp_bookmark_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sftpbm-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 36)
		ui.Column().Key("sftpbm-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_sftp_bm_modal_title")

			panel := ui.Column().Key("sftpbm-panel").Selectable().Style(style.Width(panelW), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "sftpbm-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Show(func() bool {
							a.modalRev.Track()
							return m.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								a.modalRev.Track()
								return m.ErrMsg
							}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
						})

						if h, ok := a.findSSHHost(m.HostID); ok {

							ui.Text(h.Name+" ("+a.maskSSHEndpoint(h.EndpointLabel())+")").Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						}
						uikit.RenderFieldLabel(p, i18n.T("t_ssh_sftp_bm_name_label"), "")
						uikit.RenderStyledInput(p, "sftpbm-name", &m.Name, "nginx-conf", i18n.T("t_ssh_sftp_bm_name_label"), false)
						uikit.RenderFieldLabel(p, i18n.T("t_ssh_sftp_bm_path_label"), "")
						a.renderSSHLTRInput(p, "sftpbm-path", &m.RemotePath, "/etc/nginx", i18n.T("t_ssh_sftp_bm_path_label"), false)
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16), style.Gap(8)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sftpbm-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
							m.Open = false
						})

						uikit.RenderPrimaryAction(p, "sftpbm-save", uikit.IconCheck, i18n.T("t_ssh_sftp_bm_save_btn"), func() {
							a.commitSFTPBookmarkModal()
						})

					})
				})
			})
	})
}

// --- 3. Remote SFTP file & content search modal ---

func (a *Module) renderSSHSFTPSearchModal(p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpSearchModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(650, 700)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_sftp_search_modal", uikit.DialogMaskLockOptions{
			Busy: func() bool {
				a.modalRev.Track()
				return m.Loading
			},
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sftpsrc-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 36)
		ui.Column().Key("sftpsrc-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_sftp_search_title")

			panel := ui.Column().Key("sftpsrc-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(600), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						if h, ok := a.findSSHHost(m.HostID); ok {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, h.Name)
						}
						uikit.RenderIconButton(p, "sftpsrc-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Column().Style(style.Padding(12, 16), style.Gap(8), style.NoShrink(true)).Children(func() {
						ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Column().Style(style.Width(200), style.NoShrink(true), style.Gap(3)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_sftp_search_root_label"), "")
								a.renderSSHLTRInput(p, "sftpsrc-root", &m.RootDir, "/home/deploy", i18n.T("t_ssh_sftp_search_root_label"), false)
							})
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_sftp_search_query_label"), "")
								box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center)).Direction(ui.LeftToRight)
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									inp := ui.TextInputBase(uikit.BindString(&m.Query)).
										Placeholder(i18n.T("t_ssh_sftp_search_query_placeholder")).
										OnSubmit(uikit.Action(func() {
											if !m.Loading {
												a.runSFTPSearchAsync()
											}
										}))
									inp.Key("sftpsrc-q").Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(
										p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight).
										Label(i18n.T("t_ssh_sftp_search_query_label"))
								})
							})
						})

						ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
							renderSSHToggleChipReactive(p, "sftpsrc-m-name",
								func() string { return i18n.T("t_ssh_sftp_search_mode_name") },
								func() bool { a.modalRev.Track(); return !m.SearchContent },
								func() {
									m.SearchContent = false
									a.bumpModal()
								})
							renderSSHToggleChipReactive(p, "sftpsrc-m-grep",
								func() string { return i18n.T("t_ssh_sftp_search_mode_content") },
								func() bool { a.modalRev.Track(); return m.SearchContent },
								func() {
									m.SearchContent = true
									a.bumpModal()
								})

							ui.Spacer()
							runLblFn := func() string {
								a.modalRev.Track()
								if m.Loading {
									return i18n.T("t_ssh_sftp_search_running")
								}
								return i18n.T("t_ssh_sftp_search_run_btn")
							}
							goBtn := ui.ButtonBase().Key("pa-sftpsrc-go").Style(
								style.MinHeight(29), style.Padding(5, 13), style.Radius(p.ControlRadius),
								style.Align(style.Center), style.Justify(style.Center), style.Gap(5),
								style.Cursor(style.CursorPointer), style.NoShrink(true),
								style.Background(p.Accent), uikit.ControlMotion,
								style.Hover(style.Background(p.AccentHover)),
							).Label(runLblFn)
							goBtn.Children(func() {
								ui.Icon(uikit.IconSearch).Style(style.Width(13), style.Height(13), style.TextColor(p.AccentText), style.NoShrink(true))
								ui.Text(runLblFn).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.AccentText), style.SingleLine(true))
							})
							goBtn.OnClick(uikit.Action(func() {
								if !m.Loading {
									a.runSFTPSearchAsync()
									a.bumpModal()
								}
							}))
						})

						ui.Show(func() bool {
							a.modalRev.Track()
							return m.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								a.modalRev.Track()
								return m.ErrMsg
							}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							h := newSSHHash64()
							h.writeBool(m.Loading)
							h.writeInt(len(m.Hits))
							if len(m.Hits) > 0 {
								h.writeString(m.Hits[0].Path)
								h.writeString(m.Hits[len(m.Hits)-1].Path)
							}
							return h.sum()
						}, func(_ uint64) {
							ui.Column().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(5)).Children(func() {

							if m.Loading {
								ui.Column().Style(style.Width(style.Fill), style.Padding(24), style.Align(style.Center)).Children(func() {

									ui.Text(i18n.T("t_ssh_sftp_search_running")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
								})
								return
							}

							if len(m.Hits) == 0 {
								ui.Column().Style(style.Width(style.Fill), style.Padding(24), style.Align(style.Center)).Children(func() {

									ui.Text(i18n.T("t_ssh_sftp_search_empty")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
								})
								return
							}

							ui.Text(i18n.Tf("t_ssh_sftp_search_hits_count", i18n.Args{"count": len(m.Hits)})).
								Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted))

							for idx, hit := range m.Hits {
								hCopy := hit
								row := ui.ButtonBase().Key(fmt.Sprintf("sftpsrc-hit-%d", idx)).
									Style(
										style.Width(style.Fill),
										style.Padding(7, 9),
										style.Radius(7),
										style.Justify(style.Start),
										style.Align(style.Center),
										style.Gap(8),
										style.Cursor(style.CursorPointer),
										style.Background(p.Card),
										style.BorderWidth(1),
										style.BorderColor(p.Border),
										style.Hover(style.Background(p.CardHover), style.BorderColor(p.AccentBorder)),
									).Label(hCopy.Path)
								row.Children(func() {
									ic := uikit.IconFile
									if hCopy.IsDir {
										ic = uikit.IconFolder
									}

									ui.Icon(ic).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
										ui.Row().Style(style.Gap(6), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {

											ui.Text(hCopy.Path).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
											if hCopy.Line > 0 {
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("L%d", hCopy.Line))
											}
										})
										if strings.TrimSpace(hCopy.Snippet) != "" {

											ui.Text(hCopy.Snippet).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
										}
									})
									actionHint := i18n.T("t_ssh_sftp_search_open_editor")
									if hCopy.IsDir {
										actionHint = i18n.T("t_ssh_sftp_menu_open_dir")
									}

									ui.Text(actionHint).Style(style.FontSize(p.FS(10)), style.TextColor(p.Accent), style.SingleLine(true), style.NoShrink(true))
								})
								row.OnClick(uikit.Action(func() {
									m.Open = false
									if hCopy.IsDir {
										a.loadSFTPDirAsync(m.HostID, hCopy.Path)
									} else {
										a.OpenRemoteFileInEditor(m.HostID, hCopy.Path)
									}
								}))
							}
						})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sftpsrc-done", nil, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
							a.bumpModal()
						})

					})
				})
			})
	})
}

// --- 4. Large remote log Tail live preview modal ---

func (a *Module) renderSSHSFTPTailModal(p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpTailModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(760, 820)
	ui.Overlay(func() {
		back := ui.Box().Key("sftptail-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
		back.OnClick(uikit.Action(func() {
			a.closeSFTPTailModal()
		}))
		ui.Column().Key("sftptail-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_sftp_tail_title")

			panel := ui.Column().Key("sftptail-panel").Selectable().Style(style.Width(panelW), style.Height(620), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
				panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true))

						ui.Text(m.RemotePath).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
						ui.Show(func() bool {
							a.modalRev.Track()
							return m.Following
						}, func() {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_sftp_tail_following_badge"))
						})
						uikit.RenderIconButton(p, "sftptail-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							a.closeSFTPTailModal()
							a.bumpModal()
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					// Toolbar: line counts + static refresh + live follow toggle + clear + copy
					ui.Row().Style(style.Padding(8, 16), style.Gap(6), style.Align(style.Center), style.Wrap(true), style.NoShrink(true)).Children(func() {

						ui.Text(i18n.T("t_ssh_sftp_tail_lines_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
						for _, n := range []int{100, 200, 500, 1000} {
							nc := n
							renderSSHToggleChipReactive(p, fmt.Sprintf("tail-n-%d", nc),
								func() string { return fmt.Sprintf("%d", nc) },
								func() bool { a.modalRev.Track(); return m.Lines == nc },
								func() {
									m.Lines = nc
									a.loadSFTPTailAsync(m.Following)
									a.bumpModal()
								})
						}
						ui.Spacer()
						a.renderSSHTinyBtn(p, "tail-reload", uikit.IconRefresh, i18n.T("t_ssh_sftp_tail_reload_btn"), false, func() {
							a.loadSFTPTailAsync(false)
							a.bumpModal()
						})
						ui.Show(func() bool {
							a.modalRev.Track()
							return m.Following
						}, func() {
							uikit.RenderDangerAction(p, "tail-stop", uikit.IconStop, i18n.T("t_ssh_sftp_tail_stop_btn"), func() {
								a.stopSFTPTailStreamLocked()
								a.bumpModal()
							})
						}, func() {
							uikit.RenderPrimaryAction(p, "tail-follow", uikit.IconPlay, i18n.T("t_ssh_sftp_tail_follow_btn"), func() {
								a.loadSFTPTailAsync(true)
								a.bumpModal()
							})
						})
						a.renderSSHTinyBtn(p, "tail-clear", uikit.IconTrash, i18n.T("t_ssh_sftp_tail_clear_btn"), false, func() {
							m.Content = ""
							a.bumpModal()
						})
						a.renderSSHTinyBtn(p, "tail-copy", uikit.IconCopy, i18n.T("t_ssh_sftp_tail_copy_btn"), false, func() {
							a.copyTextToClipboard(path.Base(m.RemotePath), m.Content)
						})
					})

					ui.Show(func() bool {
						a.modalRev.Track()
						return m.ErrMsg != ""
					}, func() {
						ui.Row().Style(style.Padding(6, 16), style.Background(p.DangerSoft), style.NoShrink(true)).Children(func() {
							ui.Text(func() string {
								a.modalRev.Track()
								return m.ErrMsg
							}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Background(p.CodeBg)).Children(func() {
						ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(10, 14)).Direction(ui.LeftToRight).Children(func() {
							ui.Text(func() string {
								a.modalRev.Track()
								if m.Loading && m.Content == "" {
									return i18n.T("t_ssh_sftp_tail_loading")
								}
								if m.Content == "" {
									return i18n.T("t_ssh_sftp_tail_empty")
								}
								return m.Content
							}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(func() style.Color {
								a.modalRev.Track()
								if m.Content == "" {
									return p.TextMuted
								}
								return p.Text
							})).Direction(ui.LeftToRight)
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sftptail-done", nil, i18n.T("t_ssh_action_close"), false, func() {
							a.closeSFTPTailModal()
						})

					})
				})
			})
	})
}

// --- 5. Directory compare/sync & red-green highlighted Unified Diff modal ---

func (a *Module) renderSSHSFTPDiffModal(p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpDiffModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(820, 880)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_sftp_diff_modal", uikit.DialogMaskLockOptions{
			Locked: func() bool {
				a.modalRev.Track()
				return m.Mode == "dir" || m.Loading
			},
			Busy: func() bool {
				a.modalRev.Track()
				return m.Loading
			},
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sftpdiff-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 36)
		ui.Column().Key("sftpdiff-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Padding(10, 16, 14, 16), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_sftp_diff_file_title")
			if m.Mode == "dir" {
				title = i18n.T("t_ssh_sftp_diff_dir_title")
			}

			panel := ui.Column().Key("sftpdiff-panel").Selectable().Style(style.Width(panelW), style.MaxWidth(style.Percent(100)), style.Height(uikit.OverlayMaxHeightLockedFunc(ui.Current(), 640, 24)), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "sftpdiff-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.DynamicOn(func() string {
						a.modalRev.Track()
						return m.Mode
					}, func(mode string) {
						if mode == "dir" {
							a.renderSSHSFTPDirSyncBody(p, m)
						} else {
							a.renderSSHSFTPFileDiffBody(p, m)
						}
					})
				})
			})
	})
}

func (a *Module) renderSSHSFTPDirSyncBody(p uikit.Palette, m *sshSFTPDiffModalState) {
	hostName := m.HostID
	if h, ok := a.findSSHHost(m.HostID); ok {
		hostName = h.Name
	}

	ui.Column().Style(style.Padding(10, 16), style.Gap(7), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
			localDisp := firstNonEmpty(m.LocalPath, i18n.T("t_ssh_sftp_sync_not_picked"))

			ui.Text(localDisp).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)

			ui.Text("<->").Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Accent), style.SingleLine(true)).Direction(ui.LeftToRight)

			ui.Text(hostName+":"+m.RemotePath).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
			a.renderSSHTinyBtn(p, "dirsync-pick", uikit.IconFolder, i18n.T("t_ssh_sftp_sync_pick_btn"), false, func() {
				a.pickLocalDirAndCompareSFTP()
			})
			a.renderSSHTinyBtn(p, "dirsync-re", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false, func() {
				if m.LocalPath != "" {
					a.compareSFTPDirAsync(m.HostID, m.LocalPath, m.RemotePath)
				}
			})
		})

		checkedCnt := 0
		for _, it := range m.DirItems {
			if sftpDirSyncChecked[it.RelPath] && it.Kind != sftpDiffSame {
				checkedCnt++
			}
		}
		ui.Row().Style(style.Gap(5), style.Align(style.Center), style.Wrap(true)).Children(func() {
			a.renderSSHTinyBtn(p, "ds-sel-all", uikit.IconCheck, i18n.T("t_ssh_sftp_sync_sel_all"), false, func() {
				for _, it := range m.DirItems {
					if it.Kind != sftpDiffSame {
						sftpDirSyncChecked[it.RelPath] = true
					}
				}
			})
			a.renderSSHTinyBtn(p, "ds-sel-up", uikit.IconUpload, i18n.T("t_ssh_sftp_sync_sel_upload"), false, func() {
				sftpDirSyncChecked = map[string]bool{}
				for _, it := range m.DirItems {
					if it.Kind == sftpDiffLocalOnly || it.Kind == sftpDiffLocalNewer || it.Kind == sftpDiffSizeDiff {
						sftpDirSyncChecked[it.RelPath] = true
					}
				}
			})
			a.renderSSHTinyBtn(p, "ds-sel-dl", uikit.IconDownload, i18n.T("t_ssh_sftp_sync_sel_download"), false, func() {
				sftpDirSyncChecked = map[string]bool{}
				for _, it := range m.DirItems {
					if it.Kind == sftpDiffRemoteOnly || it.Kind == sftpDiffRemoteNewer {
						sftpDirSyncChecked[it.RelPath] = true
					}
				}
			})
			a.renderSSHTinyBtn(p, "ds-sel-none", uikit.IconClose, i18n.T("t_ssh_sftp_sync_sel_none"), false, func() {
				sftpDirSyncChecked = map[string]bool{}
			})
			ui.Spacer()

			ui.Text(i18n.Tf("t_ssh_sftp_sync_checked_count", i18n.Args{"count": checkedCnt})).
				Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
		})

		if m.ErrMsg != "" {

			ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
		}
	})

	ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.DynamicOn(func() uint64 {
			a.modalRev.Track()
			h := newSSHHash64()
			h.writeBool(m.Loading)
			h.writeString(m.ErrMsg)
			h.writeString(m.LocalPath)
			h.writeInt(len(m.DirItems))
			for _, it := range m.DirItems {
				h.writeBool(sftpDirSyncChecked[it.RelPath])
			}
			return h.sum()
		}, func(_ uint64) {
			ui.Column().Style(style.Width(style.Fill), style.Padding(8, 14), style.Gap(4)).Children(func() {

			if m.Loading {
				ui.Column().Style(style.Width(style.Fill), style.Padding(28), style.Align(style.Center)).Children(func() {

					ui.Text(i18n.T("t_ssh_sftp_sync_comparing")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
				})
				return
			}

			if len(m.DirItems) == 0 {
				ui.Column().Style(style.Width(style.Fill), style.Padding(28), style.Align(style.Center)).Children(func() {

					ui.Text(i18n.T("t_ssh_sftp_sync_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
				})
				return
			}

			for idx, item := range m.DirItems {
				it := item
				isSame := it.Kind == sftpDiffSame
				checked := sftpDirSyncChecked[it.RelPath] && !isSame
				bg, fg, lbl := dirDiffKindStyle(p, it.Kind)

				ui.Row().Key(fmt.Sprintf("ds-it-%d-%s", idx, it.RelPath)).Style(style.Width(style.Fill), style.MinHeight(30), style.Padding(4, 8), style.Gap(7), style.Radius(6), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
					if !isSame {
						chkLbl := "[ ]"
						if checked {
							chkLbl = "[x]"
						}
						uikit.RenderToggleChip(p, fmt.Sprintf("ds-chk-%d", idx), chkLbl, checked, func() {
							sftpDirSyncChecked[it.RelPath] = !checked
						})

					} else {

						ui.Text("=").Style(style.Width(28), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true))
					}
					ic := uikit.IconFile
					if it.IsDir {
						ic = uikit.IconFolder
					}

					ui.Icon(ic).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.TextSecondary), style.NoShrink(true))

					ui.Text(it.RelPath).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)

					uikit.RenderBadge(p, bg, fg, lbl)
					if !it.IsDir {

						ui.Textf("%s / %s", uikit.FormatBytes(it.LocalSize), uikit.FormatBytes(it.RemoteSize)).
							Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true)).Direction(ui.LeftToRight)

						if it.Kind == sftpDiffLocalNewer || it.Kind == sftpDiffRemoteNewer || it.Kind == sftpDiffSizeDiff {
							a.renderSSHTinyBtn(p, fmt.Sprintf("ds-diff-%d", idx), uikit.IconDiff, i18n.T("t_ssh_sftp_sync_view_diff"), false, func() {
								a.openSFTPDirItemFileDiff(it)
								a.bumpModal()
							})
						}
					}
				})
			}
		})
		})
	})

	ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
	ui.Row().Style(style.Padding(10, 16), style.Gap(8)).Children(func() {
		ui.Spacer()
		uikit.RenderPillButton(p, "ds-close", nil, i18n.T("t_ssh_action_close"), false, func() {
			m.Open = false
		})

		uikit.RenderPrimaryAction(p, "ds-run", uikit.IconUpload, i18n.T("t_ssh_sftp_sync_run_btn"), func() {
			if !m.Loading {
				a.executeSFTPDirSyncSelected()
			}
		})

	})
}

func dirDiffKindStyle(p uikit.Palette, kind sftpSyncDiffKind) (style.Color, style.Color, string) {
	switch kind {
	case sftpDiffLocalOnly:
		return p.SuccessSoft, p.Success, i18n.T("t_ssh_sftp_diff_local_only")
	case sftpDiffLocalNewer:
		return p.AccentSoft, p.Accent, i18n.T("t_ssh_sftp_diff_local_newer")
	case sftpDiffRemoteOnly:
		return p.PurpleSoft, p.Purple, i18n.T("t_ssh_sftp_diff_remote_only")
	case sftpDiffRemoteNewer:
		return p.WarningSoft, p.Warning, i18n.T("t_ssh_sftp_diff_remote_newer")
	case sftpDiffSizeDiff:
		return p.DangerSoft, p.Danger, i18n.T("t_ssh_sftp_diff_size_diff")
	default:
		return p.SurfaceSub, p.TextMuted, i18n.T("t_ssh_sftp_diff_same")
	}
}

func (a *Module) renderSSHSFTPFileDiffBody(p uikit.Palette, m *sshSFTPDiffModalState) {
	ws := a.sshWS
	addCnt, delCnt := 0, 0
	for _, dl := range m.DiffLines {
		if dl.Kind == '+' {
			addCnt++
		} else if dl.Kind == '-' {
			delCnt++
		}
	}

	ui.Column().Style(style.Padding(10, 16), style.Gap(7), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {

			ui.Text(m.OldLabel).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Danger), style.SingleLine(true)).Direction(ui.LeftToRight)

			ui.Text("vs").Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))

			ui.Text(m.NewLabel).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Success), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
			uikit.RenderBadge(p, p.SuccessSoft, p.Success, fmt.Sprintf("+%d", addCnt))
			uikit.RenderBadge(p, p.DangerSoft, p.Danger, fmt.Sprintf("-%d", delCnt))
			if m.UnifiedTxt != "" {
				a.renderSSHTinyBtn(p, "fdiff-copy", uikit.IconCopy, i18n.T("t_ssh_sftp_diff_copy_btn"), false, func() {
					a.copyTextToClipboard("Unified Diff", m.UnifiedTxt)
				})
			}
		})

		// Cross-host quick compare selector bar

		if len(ws.hosts) > 1 && m.RemotePath != "" {
			ui.Row().Style(style.Gap(5), style.Align(style.Center), style.Wrap(true)).Children(func() {

				ui.Text(i18n.T("t_ssh_sftp_diff_compare_host_label")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
				for _, h := range ws.hosts {
					if h.ID == m.HostID || h.EffectiveProtocol() != sshcore.ProtocolSSH {
						continue
					}
					hc := h
					uikit.RenderToggleChip(p, "fdiff-rh-"+hc.ID, hc.Name, m.RightHost == hc.ID, func() {
						m.RightHost = hc.ID
						if strings.TrimSpace(m.RightPath) == "" {
							m.RightPath = m.RemotePath
						}
					})

				}
				if m.RightHost != "" {
					ui.Box().Style(style.Width(200)).Children(func() {
						a.renderSSHLTRInput(p, "fdiff-rpath", &m.RightPath, m.RemotePath, i18n.T("t_ssh_sftp_remote_path_label"), false)
					})
					a.renderSSHTinyBtn(p, "fdiff-run-hosts", uikit.IconDiff, i18n.T("t_ssh_sftp_diff_compare_btn"), true, func() {
						if !m.Loading {
							a.openSFTPFileDiffBetweenHosts(m.HostID, m.RemotePath, m.RightHost, m.RightPath)
						}
					})
				}
			})
		}

		if m.ErrMsg != "" {

			ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
		}
	})

	ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Background(p.CodeBg)).Children(func() {
		ui.DynamicOn(func() uint64 {
			a.modalRev.Track()
			h := newSSHHash64()
			h.writeBool(m.Loading)
			h.writeString(m.ErrMsg)
			h.writeString(m.OldLabel)
			h.writeString(m.NewLabel)
			h.writeInt(len(m.DiffLines))
			h.writeInt(len(m.UnifiedTxt))
			return h.sum()
		}, func(_ uint64) {
			ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(1)).Direction(ui.LeftToRight).Children(func() {

			if m.Loading {

				ui.Text(i18n.T("t_ssh_sftp_sync_comparing")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
				return
			}

			if addCnt == 0 && delCnt == 0 && len(m.DiffLines) > 0 && m.ErrMsg == "" {

				ui.Box().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(7), style.Background(p.SuccessSoft)).Children(func() {

					ui.Text(i18n.T("t_ssh_sftp_diff_identical")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Success))
				})
			}
			limit := len(m.DiffLines)
			truncated := false
			if limit > maxRenderedDiffLines {
				limit = maxRenderedDiffLines
				truncated = true
			}

			for i := 0; i < limit; i++ {
				dl := m.DiffLines[i]
				rowBg := style.Transparent
				fg := p.Text
				prefix := " "
				if dl.Kind == '+' {
					rowBg = p.SuccessSoft
					fg = p.Success
					prefix = "+"
				} else if dl.Kind == '-' {
					rowBg = p.DangerSoft
					fg = p.Danger
					prefix = "-"
				}
				oldNum := ""
				if dl.OldLine > 0 {
					oldNum = fmt.Sprintf("%4d", dl.OldLine)
				}
				newNum := ""
				if dl.NewLine > 0 {
					newNum = fmt.Sprintf("%4d", dl.NewLine)
				}
				ui.Row().Key(fmt.Sprintf("fdl-%d", i)).Style(style.Width(style.Fill), style.Padding(1, 4), style.Gap(6), style.Background(rowBg), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {

					ui.Text(oldNum).Style(style.Width(34), style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))

					ui.Text(newNum).Style(style.Width(34), style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))

					ui.Text(prefix).Style(style.Width(10), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(fg), style.SingleLine(true), style.NoShrink(true))

					ui.Text(dl.Text).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(fg)).Direction(ui.LeftToRight)
				})
			}
			if truncated {

				ui.Text(i18n.Tf("t_ssh_sftp_diff_truncated", i18n.Args{"shown": maxRenderedDiffLines, "total": len(m.DiffLines)})).
					Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
			}
		})
		})
	})

	ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
	ui.Row().Style(style.Padding(10, 16)).Children(func() {
		ui.Spacer()
		uikit.RenderPillButton(p, "fdiff-done", nil, i18n.T("t_ssh_action_close"), false, func() {
			m.Open = false
		})

	})
}

// --- 6. External editor conservative conflict modal ---

func (a *Module) renderSSHExtEditConflictModal(p uikit.Palette) {
	m := &a.sshWS.extEditConflictModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(520, 560)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_ext_edit_conflict_modal", uikit.DialogMaskLockOptions{
			Strict: true,
		})
		back := ui.Box().Key("extconf-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(38), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 38)
		ui.Column().Key("extconf-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_extedit_conflict_title")

			panel := ui.Column().Key("extconf-panel").Selectable().Style(style.Width(panelW), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1.5), style.BorderColor(p.Warning), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {

					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Background(p.WarningSoft), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(17, 17), style.TextColor(p.Warning), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Warning), style.Grow(1))
					})
					ui.Column().Style(style.Padding(14, 16), style.Gap(9)).Children(func() {

						ui.Text(i18n.T("t_ssh_extedit_conflict_desc")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))

						ui.Column().Style(style.Width(style.Fill), style.Padding(9, 11), style.Gap(4), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

							ui.Text(m.Conflict.RemotePath).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text)).Direction(ui.LeftToRight)

							ui.Text(i18n.Tf("t_ssh_extedit_conflict_expected", i18n.Args{"time": a.formatDateTimeWithTZ(m.Conflict.ExpectedMtime)})).
								Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary))

							ui.Text(i18n.Tf("t_ssh_extedit_conflict_actual", i18n.Args{"time": a.formatDateTimeWithTZ(m.Conflict.ActualMtime)})).
								Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.Warning))
						})

						if m.ErrMsg != "" {

							ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
						}
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16), style.Gap(7), style.Wrap(true), style.Align(style.Center)).Children(func() {
						uikit.RenderPillButton(p, "extconf-stop", uikit.IconStop, i18n.T("t_ssh_extedit_conflict_stop_btn"), false, func() {
							if !m.Busy {
								a.resolveExtEditConflict("stop")
							}
						})

						ui.Spacer()
						uikit.RenderPrimaryAction(p, "extconf-pull", uikit.IconDownload, i18n.T("t_ssh_extedit_conflict_pull_btn"), func() {
							if !m.Busy {
								a.resolveExtEditConflict("pull_remote")
							}
						})

						uikit.RenderDangerAction(p, "extconf-push", uikit.IconUpload, i18n.T("t_ssh_extedit_conflict_push_btn"), func() {
							if !m.Busy {
								a.resolveExtEditConflict("force_push")
							}
						})

					})
				})
			})
	})
}

// --- 7. Folder-level Cluster Runner modal ---

func (a *Module) renderSSHClusterModal(p uikit.Palette) {
	m := &a.sshWS.clusterModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(760, 820)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_cluster_modal", uikit.DialogMaskLockOptions{
			Busy: func() bool {
				a.modalRev.Track()
				return m.Running
			},
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshclu-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(36), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 36)
		ui.Column().Key("sshclu-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_cluster_title")

			panel := ui.Column().Key("sshclu-panel").Selectable().Style(style.Width(panelW), style.Height(640), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconBroadcast).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true))

						ui.Text(m.FolderLabel).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_cluster_hosts_count", i18n.Args{"count": len(m.Targets)}))
						uikit.RenderIconButton(p, "sshclu-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							a.cancelClusterRunner()
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Column().Style(style.Padding(12, 16), style.Gap(8), style.NoShrink(true)).Children(func() {
						uikit.RenderFieldLabel(p, i18n.T("t_ssh_cluster_cmd_label"), "")
						box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center)).Direction(ui.LeftToRight)
						uikit.StyleInputBox(box, p, false)
						box.Children(func() {
							inp := ui.TextInputBase(uikit.BindString(&m.Command)).
								Placeholder("uptime && df -h /").
								OnSubmit(uikit.Action(func() {
									if !m.Running {
										a.startClusterRunnerAsync()
									}
								}))
							inp.Key("sshclu-cmd").Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(
								p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight).
								Label(i18n.T("t_ssh_cluster_cmd_label"))
						})

						ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {

							ui.Text(i18n.T("t_ssh_cluster_concurrency_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
							ui.Box().Style(style.Width(64)).Children(func() {
								a.renderSSHLTRInput(p, "sshclu-conc", &m.ConcurrencyTxt, "6", i18n.T("t_ssh_cluster_concurrency_label"), false)
							})

							ui.Text(i18n.T("t_ssh_cluster_timeout_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
							ui.Box().Style(style.Width(72)).Children(func() {
								a.renderSSHLTRInput(p, "sshclu-to", &m.TimeoutSecTxt, "30", i18n.T("t_ssh_cluster_timeout_label"), false)
							})
							renderSSHToggleChipReactive(p, "sshclu-canary",
								func() string { return i18n.T("t_ssh_cluster_canary_toggle") },
								func() bool { a.modalRev.Track(); return m.CanaryMode },
								func() {
									if !m.Running {
										m.CanaryMode = !m.CanaryMode
										a.bumpModal()
									}
								})
							renderSSHToggleChipReactive(p, "sshclu-grp",
								func() string { return i18n.T("t_ssh_cluster_group_toggle") },
								func() bool { a.modalRev.Track(); return m.GroupedView },
								func() {
									m.GroupedView = !m.GroupedView
									a.bumpModal()
								})

							ui.Spacer()
							ui.Show(func() bool {
								a.modalRev.Track()
								return len(m.Results) > 0
							}, func() {
								uikit.RenderPillButton(p, "sshclu-md", uikit.IconCopy, i18n.T("t_ssh_cluster_copy_md_btn"), false, func() {
									a.copyClusterReportMarkdown()
								})
								uikit.RenderPillButton(p, "sshclu-tsv", uikit.IconCopy, i18n.T("t_ssh_cluster_copy_tsv_btn"), false, func() {
									a.copyClusterReportTSV()
								})
								uikit.RenderPillButton(p, "sshclu-json", uikit.IconCopy, i18n.T("t_ssh_cluster_copy_json_btn"), false, func() {
									a.copyClusterReportJSON()
								})
							})
							ui.Show(func() bool {
								a.modalRev.Track()
								return m.Running
							}, func() {
								uikit.RenderDangerAction(p, "sshclu-stop", uikit.IconStop, i18n.T("t_ssh_cluster_cancel_btn"), func() {
									a.cancelClusterRunner()
									a.bumpModal()
								})
							}, func() {
								uikit.RenderPrimaryAction(p, "sshclu-run", uikit.IconPlay, i18n.T("t_ssh_cluster_run_btn"), func() {
									a.startClusterRunnerAsync()
									a.bumpModal()
								})
							})
						})

						ui.Show(func() bool {
							a.modalRev.Track()
							return m.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								a.modalRev.Track()
								return m.ErrMsg
							}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							h := newSSHHash64()
							h.writeBool(m.Running)
							h.writeBool(m.GroupedView)
							h.writeString(m.ExpandedHostID)
							h.writeBool(m.Summary.AuthCircuitTripped)
							h.writeInt(len(m.Results))
							for _, r := range m.Results {
								h.writeBool(r.Done)
								h.writeInt(r.ExitCode)
								h.writeInt(len(r.Stdout))
								h.writeInt(len(r.Stderr))
								h.writeString(r.Err)
							}
							return h.sum()
						}, func(_ uint64) {
							ui.Column().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(6)).Children(func() {

							if len(m.Results) == 0 {
								ui.Column().Style(style.Width(style.Fill), style.Padding(24), style.Gap(6), style.Align(style.Center)).Children(func() {

									ui.Text(i18n.T("t_ssh_cluster_empty_hint")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
								})
								return
							}
							doneCnt, okCnt, failCnt := 0, 0, 0
							for _, r := range m.Results {
								if r.Done {
									doneCnt++
									if r.Err == "" && r.ExitCode == 0 {
										okCnt++
									} else {
										failCnt++
									}
								}
							}
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {

								ui.Text(i18n.Tf("t_ssh_cluster_progress_bar", i18n.Args{
									"done":  doneCnt,
									"total": len(m.Results),
									"ok":    okCnt,
									"fail":  failCnt,
								})).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.Grow(1))
							})

							if m.Summary.AuthCircuitTripped {

								ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(7), style.Radius(7), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.45)), style.Align(style.Center)).Children(func() {

									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Danger), style.NoShrink(true))

									ui.Text(i18n.Tf("t_ssh_cluster_auth_breaker_banner", i18n.Args{"skipped": m.Summary.NotStartedCount})).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger), style.Grow(1))
								})
							} else if m.Summary.HaltedOnCanary {

								ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(7), style.Radius(7), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.45)), style.Align(style.Center)).Children(func() {

									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Warning), style.NoShrink(true))

									ui.Text(i18n.Tf("t_ssh_cluster_canary_halt_banner", i18n.Args{"skipped": m.Summary.NotStartedCount})).Style(style.FontSize(p.FS(11)), style.TextColor(p.Warning), style.Grow(1))
								})
							}

							if m.GroupedView && !m.Running {
								groups := m.Summary.Groups
								if len(groups) == 0 {
									groups = sshcore.GroupClusterResults(m.Results)
								}
								for gIdx, grp := range groups {
									gc := grp
									gBorder := p.Success.Alpha(0.45)
									gBadgeBg, gBadgeFg := p.SuccessSoft, p.Success
									gStatus := fmt.Sprintf("EXIT %d", gc.ExitCode)
									if gc.Status == "fail" {
										gBorder = p.Danger.Alpha(0.5)
										gBadgeBg, gBadgeFg = p.DangerSoft, p.Danger
									} else if gc.Status == "skipped" {
										gBorder = p.Warning.Alpha(0.45)
										gBadgeBg, gBadgeFg = p.WarningSoft, p.Warning
										gStatus = i18n.T("t_ssh_cluster_status_skipped")
									}

									ui.Column().Key(fmt.Sprintf("clu-grp-%d-%s", gIdx, gc.Key)).Style(style.Width(style.Fill), style.Padding(9, 11), style.Gap(5), style.Radius(8), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(gBorder)).Children(func() {
										ui.Row().Style(style.Gap(7), style.Align(style.Center), style.Wrap(true)).Children(func() {
											uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_cluster_group_hosts_badge", i18n.Args{"count": len(gc.HostNames)}))
											uikit.RenderBadge(p, gBadgeBg, gBadgeFg, gStatus)

											ui.Text(strings.Join(gc.HostNames, ", ")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
										})
										if strings.TrimSpace(gc.Err) != "" {

											ui.Text(gc.Err).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.Danger)).Direction(ui.LeftToRight)
										}
										if strings.TrimSpace(gc.Stdout) != "" {

											ui.Box().Style(style.Width(style.Fill), style.Padding(6, 8), style.Radius(6), style.Background(p.CodeBg)).Children(func() {

												ui.Text(uikit.TruncateText(strings.TrimSpace(gc.Stdout), 420)).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
											})
										}
										if strings.TrimSpace(gc.Stderr) != "" {

											ui.Box().Style(style.Width(style.Fill), style.Padding(6, 8), style.Radius(6), style.Background(p.DangerSoft)).Children(func() {

												ui.Text(uikit.TruncateText(strings.TrimSpace(gc.Stderr), 240)).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.Danger)).Direction(ui.LeftToRight)
											})
										}
									})
								}
								return
							}

							for idx, res := range m.Results {
								rc := res
								expanded := m.ExpandedHostID == rc.HostID
								borderCol := p.Border
								if rc.Done {
									if rc.Err == "" && rc.ExitCode == 0 {
										borderCol = p.Success.Alpha(0.45)
									} else {
										borderCol = p.Danger.Alpha(0.5)
									}
								}

								ui.Column().Key(fmt.Sprintf("clu-res-%d-%s", idx, rc.HostID)).Style(style.Width(style.Fill), style.Radius(8), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(borderCol), style.Overflow(style.Clip)).Children(func() {
									hdr := ui.ButtonBase().Key(fmt.Sprintf("clu-hdr-%d-%s", idx, rc.HostID)).
										Style(
											style.Width(style.Fill),
											style.MinHeight(34),
											style.Padding(6, 10),
											style.Justify(style.Start),
											style.Align(style.Center),
											style.Gap(7),
											style.Cursor(style.CursorPointer),
											style.Hover(style.Background(p.CardHover)),
										).Label(rc.HostName)
									hdr.Children(func() {
										chev := uikit.IconChevronRight
										if expanded {
											chev = uikit.IconChevronDown
										}

										ui.Icon(chev).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))

										ui.Text(rc.HostName).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

										ui.Text(rc.Endpoint).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)

										if !rc.Done {
											uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_ssh_cluster_status_running"))
										} else if rc.Err == "" && rc.ExitCode == 0 {
											uikit.RenderBadge(p, p.SuccessSoft, p.Success, "EXIT 0")
										} else {
											uikit.RenderBadge(p, p.DangerSoft, p.Danger, fmt.Sprintf("EXIT %d", rc.ExitCode))
										}
										if rc.Done {

											ui.Textf("%dms", rc.DurationMs).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
										}
										toggleLbl := i18n.T("t_ssh_cluster_expand_btn")
										if expanded {
											toggleLbl = i18n.T("t_ssh_cluster_collapse_btn")
										}

										ui.Text(toggleLbl).Style(style.FontSize(p.FS(10)), style.TextColor(p.Accent), style.SingleLine(true))
									})
									hdr.OnClick(uikit.Action(func() {
										if expanded {
											m.ExpandedHostID = ""
										} else {
											m.ExpandedHostID = rc.HostID
										}
									}))

									if expanded {

										ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

										ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(6), style.Background(p.CodeBg)).Children(func() {
											if strings.TrimSpace(rc.Err) != "" {

												ui.Text(rc.Err).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Danger)).Direction(ui.LeftToRight)
											}
											if strings.TrimSpace(rc.Stdout) != "" {
												ui.Row().Style(style.Align(style.Center)).Children(func() {

													ui.Text("STDOUT").Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.TextMuted), style.Grow(1))
													a.renderSSHTinyBtn(p, fmt.Sprintf("clu-cp-%d", idx), uikit.IconCopy, i18n.T("t_ssh_cluster_copy_out_btn"), false, func() {
														a.copyTextToClipboard(rc.HostName, rc.Stdout)
													})
												})

												ui.Text(rc.Stdout).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
											}
											if strings.TrimSpace(rc.Stderr) != "" {

												ui.Text("STDERR").Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Danger))

												ui.Text(rc.Stderr).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Danger)).Direction(ui.LeftToRight)
											}
											if strings.TrimSpace(rc.Stdout) == "" && strings.TrimSpace(rc.Stderr) == "" && strings.TrimSpace(rc.Err) == "" {

												ui.Text(i18n.T("t_ssh_cluster_no_output")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
											}
										})
									}
								})
							}
						})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sshclu-done", nil, i18n.T("t_ssh_action_close"), false, func() {
							a.cancelClusterRunner()
							m.Open = false
							a.bumpModal()
						})

					})
				})
			})
	})
}

// --- 8. Portable temporary HTTP file share modal ---

func (a *Module) renderSSHHTTPShareModal(p uikit.Palette) {
	c := ui.Current()
	ws := a.sshWS
	m := &ws.httpShareModal
	if !m.Open {
		return
	}
	if !a.isDemo() && ws.httpShare != nil {
		m.Status = ws.httpShare.Status()
	}
	panelW := a.sshModalWidth(580, 620)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_http_share_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshshr-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(35), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 35)
		ui.Column().Key("sshshr-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(36), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_share_title")

			panel := ui.Column().Key("sshshr-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(620), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						ui.Show(func() bool {
							a.modalRev.Track()
							return m.Status.Running
						}, func() {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_share_running_badge"))
						})
						uikit.RenderIconButton(p, "sshshr-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
							a.bumpModal()
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							h := newSSHHash64()
							h.writeString(m.ErrMsg)
							h.writeBool(m.BindLAN)
							h.writeBool(m.Status.Running)
							h.writeInt64(m.Status.Downloads)
							h.writeInt64(m.Status.ExpiresAt.Unix())
							h.writeInt(len(m.Status.URLs))
							h.writeString(m.Status.CurlCmd)
							h.writeBool(a.privacyMask())
							return h.sum()
						}, func(_ uint64) {
							ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {

								ui.Text(i18n.T("t_ssh_share_security_hint")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))

							if m.ErrMsg != "" {

								ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							}

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_share_path_label"), "")
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
									a.renderSSHLTRInputDynamicPassword(p, "sshshr-path", &m.LocalPath, `C:\path\to\file_or_dir`, i18n.T("t_ssh_share_path_label"), func() bool {
										a.modalRev.Track()
										return a.privacyMask() && strings.TrimSpace(m.LocalPath) != "" && privacy.MaskPath(m.LocalPath) != m.LocalPath
									})
								})
								uikit.RenderPillButton(p, "sshshr-pf", uikit.IconFile, i18n.T("t_ssh_share_pick_file_btn"), false, func() {
									a.pickHTTPSharePath(false)
								})

								uikit.RenderPillButton(p, "sshshr-pd", uikit.IconFolder, i18n.T("t_ssh_share_pick_dir_btn"), false, func() {
									a.pickHTTPSharePath(true)
								})

							})

							ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {

								ui.Text(i18n.T("t_ssh_share_bind_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
								uikit.RenderToggleChip(p, "sshshr-b-lo", i18n.T("t_ssh_share_bind_localhost"), !m.BindLAN, func() {
									m.BindLAN = false
								})

								uikit.RenderToggleChip(p, "sshshr-b-lan", i18n.T("t_ssh_share_bind_lan"), m.BindLAN, func() {
									m.BindLAN = true
								})

							})

							ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
								ui.Column().Style(style.Width(130), style.Gap(3)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_share_port_label"), "")
									a.renderSSHLTRInput(p, "sshshr-port", &m.PortTxt, "0", i18n.T("t_ssh_share_port_label"), false)
								})
								ui.Column().Style(style.Width(140), style.Gap(3)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_share_ttl_label"), "")
									a.renderSSHLTRInput(p, "sshshr-ttl", &m.TTLMinTxt, "30", i18n.T("t_ssh_share_ttl_label"), false)
								})
								ui.Spacer()
								uikit.RenderPrimaryAction(p, "sshshr-start", uikit.IconPlay, i18n.T("t_ssh_share_start_btn"), func() {
									a.startHTTPShare()
								})

							})

							if m.Status.Running {
								rem := m.Status.ExpiresAt.Sub(c.Now())
								remStr := formatCountdownDuration(rem)

								ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Success.Alpha(0.45))).Children(func() {
									ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
										uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_ssh_share_expires_in", i18n.Args{"time": remStr}))
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_share_downloads_count", i18n.Args{"count": m.Status.Downloads}))
										ui.Spacer()
										a.renderSSHTinyBtn(p, "sshshr-ext", uikit.IconPlus, i18n.T("t_ssh_share_extend_btn"), false, func() {
											a.extendHTTPShare(30)
										})
										uikit.RenderDangerAction(p, "sshshr-stop", uikit.IconStop, i18n.T("t_ssh_share_stop_btn"), func() {
											a.stopHTTPShare()
										})

									})

									for idx, u := range m.Status.URLs {
										uCopy := u

										ui.Row().Key(fmt.Sprintf("sshshr-u-%d", idx)).Style(style.Width(style.Fill), style.Padding(5, 8), style.Gap(6), style.Radius(6), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {

											ui.Text(a.maskURL(uCopy)).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)

											a.renderSSHTinyBtn(p, fmt.Sprintf("sshshr-cu-%d", idx), uikit.IconCopy, i18n.T("t_ssh_share_copy_url_btn"), false, func() {
												a.copyTextToClipboard("URL", uCopy)
											})
										})
									}

									if m.Status.CurlCmd != "" {

										ui.Row().Style(style.Width(style.Fill), style.Padding(5, 8), style.Gap(6), style.Radius(6), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {

											ui.Text(a.maskFreeText(m.Status.CurlCmd)).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.Accent), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)

											a.renderSSHTinyBtn(p, "sshshr-curl", uikit.IconCopy, i18n.T("t_ssh_share_copy_curl_btn"), false, func() {
												a.copyTextToClipboard("curl", m.Status.CurlCmd)
											})
										})
									}
									if m.Status.WgetCmd != "" {

										ui.Row().Style(style.Width(style.Fill), style.Padding(5, 8), style.Gap(6), style.Radius(6), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {

											ui.Text(m.Status.WgetCmd).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)

											a.renderSSHTinyBtn(p, "sshshr-wget", uikit.IconCopy, i18n.T("t_ssh_share_copy_wget_btn"), false, func() {
												a.copyTextToClipboard("wget", m.Status.WgetCmd)
											})
										})
									}
								})
							}
						})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sshshr-done", nil, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})
				})
			})
	})
}

func formatCountdownDuration(d time.Duration) string {
	if d <= 0 {
		return "00:00"
	}
	secs := int(d.Seconds())
	h := secs / 3600
	m := (secs % 3600) / 60
	s := secs % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm", h, m)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// --- 9. One-click reverse proxy injection modal ---

func (a *Module) renderSSHRevProxyModal(p uikit.Palette) {
	ws := a.sshWS
	m := &ws.revProxyModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(540, 580)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_rev_proxy_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshrp-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(35), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 35)
		ui.Column().Key("sshrp-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(36), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_revproxy_title")

			panel := ui.Column().Key("sshrp-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(580), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconTunnel).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						ui.Show(func() bool {
							a.modalRev.Track()
							a.portRev.Track()
							_, act := a.activeRevProxyForHost(m.HostID)
							return act
						}, func() {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_revproxy_active_badge"))
						})
						uikit.RenderIconButton(p, "sshrp-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
							a.bumpModal()
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							a.portRev.Track()
							h := newSSHHash64()
							h.writeString(m.HostID)
							h.writeString(m.ErrMsg)
							h.writeBool(m.AutoInject)
							s, act := a.activeRevProxyForHost(m.HostID)
							h.writeBool(act)
							if act {
								h.writeString(s.RemoteAddr)
								h.writeString(s.LocalProxyAddr)
								h.writeInt64(s.BytesTransferred)
							}
							return h.sum()
						}, func(_ uint64) {
							sess, active := a.activeRevProxyForHost(m.HostID)
							ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {

								ui.Text(i18n.T("t_ssh_revproxy_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))

							if m.ErrMsg != "" {

								ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							}

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_revproxy_host_label"), "")
							ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
								for _, h := range ws.hosts {
									if h.EffectiveProtocol() != sshcore.ProtocolSSH {
										continue
									}
									hc := h
									uikit.RenderToggleChip(p, "sshrp-h-"+hc.ID, hc.Name, m.HostID == hc.ID, func() {
										m.HostID = hc.ID
										if cur, ok := a.activeRevProxyForHost(hc.ID); ok {
											m.LocalProxyAddr = cur.LocalProxyAddr
										}
									})

								}
							})

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_revproxy_local_label"), "")
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
									a.renderSSHLTRInput(p, "sshrp-addr", &m.LocalProxyAddr, "127.0.0.1:7890", i18n.T("t_ssh_revproxy_local_label"), false)
								})
								uikit.RenderPillButton(p, "sshrp-detect", uikit.IconSearch, i18n.T("t_ssh_revproxy_detect_btn"), false, func() {
									a.detectRevProxyLocalAddrAsync(false)
								})

							})

							uikit.RenderToggleChip(p, "sshrp-auto", i18n.T("t_ssh_revproxy_auto_inject"), m.AutoInject, func() {
								m.AutoInject = !m.AutoInject
							})

							if active {

								ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(7), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Success.Alpha(0.45))).Children(func() {
									ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {

										ui.Text(sess.RemoteAddr+" -> "+sess.LocalProxyAddr).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(
											p.MonoFW(700))), style.TextColor(p.Success), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
										uikit.RenderBadge(p, p.Card, p.TextSecondary, uikit.FormatBytes(sess.BytesTransferred))
									})

									ui.Column().Style(style.Width(style.Fill), style.Padding(7, 9), style.Gap(4), style.Radius(6), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

										ui.Text(sess.ExportCmd).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.Text)).Direction(ui.LeftToRight)
									})
									ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
										a.renderSSHTinyBtn(p, "sshrp-cp", uikit.IconCopy, i18n.T("t_ssh_revproxy_copy_export_btn"), false, func() {
											a.copyTextToClipboard("export proxy", sess.ExportCmd)
										})
										a.renderSSHTinyBtn(p, "sshrp-inj", uikit.IconTerminal, i18n.T("t_ssh_revproxy_inject_now_btn"), true, func() {
											a.sendCommandToHostTerminal(m.HostID, sess.ExportCmd, true)
										})
										ui.Spacer()
										uikit.RenderDangerAction(p, "sshrp-stop-unset", uikit.IconStop, i18n.T("t_ssh_revproxy_stop_unset_btn"), func() {
											a.stopRevProxy(m.HostID, true)
										})

									})
								})
							}
						})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.DynamicOn(func() bool {
						a.modalRev.Track()
						a.portRev.Track()
						_, act := a.activeRevProxyForHost(m.HostID)
						return act
					}, func(act bool) {
						ui.Row().Style(style.Padding(10, 16), style.Gap(8)).Children(func() {
							if act {
								uikit.RenderPillButton(p, "sshrp-stop-only", uikit.IconStop, i18n.T("t_ssh_revproxy_stop_only_btn"), false, func() {
									a.stopRevProxy(m.HostID, false)
									a.bumpModal()
									a.bumpPort()
								})
							}
							ui.Spacer()
							uikit.RenderPillButton(p, "sshrp-cancel", nil, i18n.T("t_ssh_action_close"), false, func() {
								m.Open = false
								a.bumpModal()
							})
							if !act {
								uikit.RenderPrimaryAction(p, "sshrp-start", uikit.IconPlay, i18n.T("t_ssh_revproxy_start_btn"), func() {
									a.startRevProxyAsync()
									a.bumpModal()
									a.bumpPort()
								})
							}
						})
					})
				})
			})
	})
}

// --- 10. Master password vault lock modal (unlock / setup / change / disable) ---

func (a *Module) renderSSHVaultLockModal(p uikit.Palette) {
	m := &a.sshWS.vaultLockModal
	panelW := a.sshModalWidth(430, 470)
	clearAndClose := func() {
		a.sshWS.vaultLockModal = sshVaultLockModalState{}
	}
	if !m.Open {
		return
	}
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_vault_lock_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				clearAndClose()
			}),
		})
		back := ui.Box().Key("sshvl-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(39), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 39)
		ui.Column().Key("sshvl-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(40), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_vault_modal_unlock_title")
			switch m.Mode {
			case "setup":
				title = i18n.T("t_ssh_vault_modal_setup_title")
			case "change":
				title = i18n.T("t_ssh_vault_modal_change_title")
			case "disable":
				title = i18n.T("t_ssh_vault_modal_disable_title")
			}

			panel := ui.Column().Key("sshvl-panel").Selectable().Style(style.Width(panelW), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.DynamicOn(func() [3]string {
						a.modalRev.Track()
						return [3]string{m.Mode, m.ErrMsg, m.IdleMinTxt}
					}, func(_ [3]string) {
						title := i18n.T("t_ssh_vault_modal_unlock_title")
						submitLbl := i18n.T("t_ssh_vault_unlock_btn")
						dangerSubmit := false
						switch m.Mode {
						case "setup":
							title = i18n.T("t_ssh_vault_modal_setup_title")
							submitLbl = i18n.T("t_ssh_vault_setup_btn")
						case "change":
							title = i18n.T("t_ssh_vault_modal_change_title")
							submitLbl = i18n.T("t_ssh_vault_change_btn")
						case "disable":
							title = i18n.T("t_ssh_vault_modal_disable_title")
							submitLbl = i18n.T("t_ssh_vault_disable_btn")
							dangerSubmit = true
						}
						ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
							uikit.RenderIconButton(p, "sshvl-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
								clearAndClose()
								a.bumpModal()
							})
						})

						if a.sshWS.vaultLock != nil && a.sshWS.vaultLock.IsEnabled() && m.Mode != "unlock" {
							ui.Row().Style(style.Padding(0, 16, 8, 16), style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
								uikit.RenderToggleChip(p, "sshvl-m-chg", i18n.T("t_ssh_vault_change_btn"), m.Mode == "change", func() {
									a.openVaultChangeModal()
									a.bumpModal()
								})
								uikit.RenderToggleChip(p, "sshvl-m-dis", i18n.T("t_ssh_vault_disable_btn"), m.Mode == "disable", func() {
									a.openVaultDisableModal()
									a.bumpModal()
								})
							})
						}

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

						renderPWInput := func(key string, val *string, lbl string) {
							uikit.RenderFieldLabel(p, lbl, "")
							box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center)).Direction(ui.LeftToRight)
							uikit.StyleInputBox(box, p, false)
							box.Children(func() {
								inp := ui.TextInputBase(uikit.BindString(val)).
									Password(true).
									OnSubmit(uikit.Action(func() {
										a.submitVaultLockModal()
										a.bumpModal()
										a.bumpTree()
									}))
								inp.Key(key).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text)).Direction(ui.LeftToRight).Label(lbl)
							})
						}

						ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
							if m.ErrMsg != "" {
								ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							}

							switch m.Mode {
							case "unlock":
								ui.Text(i18n.T("t_ssh_vault_unlock_hint")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
								renderPWInput("sshvl-pw", &m.Password, i18n.T("t_ssh_vault_pw_label"))

							case "setup":
								ui.Text(i18n.T("t_ssh_vault_setup_hint")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
								renderPWInput("sshvl-new-pw", &m.Password, i18n.T("t_ssh_vault_new_pw_label"))
								renderPWInput("sshvl-cfm-pw", &m.ConfirmPass, i18n.T("t_ssh_vault_confirm_pw_label"))
								a.renderVaultIdleSelector(p, m)

							case "change":
								renderPWInput("sshvl-old-pw", &m.OldPassword, i18n.T("t_ssh_vault_old_pw_label"))
								renderPWInput("sshvl-chg-pw", &m.Password, i18n.T("t_ssh_vault_new_pw_label"))
								renderPWInput("sshvl-chg-cfm", &m.ConfirmPass, i18n.T("t_ssh_vault_confirm_pw_label"))
								a.renderVaultIdleSelector(p, m)

							case "disable":
								ui.Text(i18n.T("t_ssh_vault_disable_hint")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning))
								renderPWInput("sshvl-dis-pw", &m.Password, i18n.T("t_ssh_vault_current_pw_label"))
							}
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
						ui.Row().Style(style.Padding(10, 16), style.Gap(8)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "sshvl-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
								clearAndClose()
								a.bumpModal()
							})
							if dangerSubmit {
								uikit.RenderDangerAction(p, "sshvl-ok", uikit.IconShield, submitLbl, func() {
									a.submitVaultLockModal()
									a.bumpModal()
									a.bumpTree()
								})
							} else {
								uikit.RenderPrimaryAction(p, "sshvl-ok", uikit.IconKey, submitLbl, func() {
									a.submitVaultLockModal()
									a.bumpModal()
									a.bumpTree()
								})
							}
						})
					})
				})
			})
	})
}

func (a *Module) renderVaultIdleSelector(p uikit.Palette, m *sshVaultLockModalState) {
	uikit.RenderFieldLabel(p, i18n.T("t_ssh_vault_idle_label"), "")
	ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
		for _, mins := range []int{0, 5, 15, 30, 60} {
			val := fmt.Sprintf("%d", mins)
			lbl := fmt.Sprintf("%dm", mins)
			if mins == 0 {
				lbl = i18n.T("t_ssh_vault_idle_off")
			}
			uikit.RenderToggleChip(p, "sshvl-idle-"+val, lbl, strings.TrimSpace(m.IdleMinTxt) == val, func() {
				m.IdleMinTxt = val
			})

		}
		ui.Box().Style(style.Width(70)).Children(func() {
			a.renderSSHLTRInput(p, "sshvl-idle-inp", &m.IdleMinTxt, "15", i18n.T("t_ssh_vault_idle_label"), false)
		})
	})
}
