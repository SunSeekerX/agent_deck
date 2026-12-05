package ui

import (
	"agent_deck/internal/core/uikit"
	"fmt"
	"path"
	"strings"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

const maxRenderedDiffLines = 1200

// renderSSHExtModals renders all extended SSH/SFTP/Cluster/Share/RevProxy/VaultLock modals.
func (a *Module) renderSSHExtModals(c *ui.Context, p uikit.Palette) {
	if a.sshWS == nil {
		return
	}
	a.renderSSHTermExtModals(c, p)
	a.renderSSHSFTPBookmarkModal(c, p)
	a.renderSSHSFTPSearchModal(c, p)
	a.renderSSHSFTPTailModal(c, p)
	a.renderSSHSFTPDiffModal(c, p)
	a.renderSSHExtEditConflictModal(c, p)
	a.renderSSHClusterModal(c, p)
	a.renderSSHHTTPShareModal(c, p)
	a.renderSSHRevProxyModal(c, p)
	a.renderSSHVaultLockModal(c, p)
}

// renderSSHVaultLockBanner renders a prominent top lock banner with one-click unlock when vault lock is active.
func (a *Module) renderSSHVaultLockBanner(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	if ws == nil || ws.vaultLock == nil || !ws.vaultLock.IsLocked() {
		return
	}
	ui.Row(c.Key("ssh-vault-lock-banner")).Shrink(0).FillWidth().Padding(8, 12).Gap(10).
		Background(p.WarningSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.5)).
		AlignItems(ui.Center).Children(func() {
		ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Warning).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, i18n.T("t_ssh_vault_banner_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Warning).SingleLine()
			ui.Text(c, i18n.T("t_ssh_vault_banner_desc")).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
		})
		if uikit.RenderPrimaryAction(c, p, "ssh-vault-banner-unlock", uikit.IconKey, i18n.T("t_ssh_vault_unlock_btn")) {
			a.openVaultUnlockModal()
		}
	})
}

// --- 1. SFTP bookmark add modal ---

func (a *Module) renderSSHSFTPBookmarkModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpBookmarkModal
	panelW := a.sshModalWidth(c, 430, 470)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-sftpbm-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sftpbm-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_sftp_bm_modal_title")
				panel := ui.Column(c.Key("sftpbm-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconPin).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sftpbm-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
						if h, ok := a.findSSHHost(m.HostID); ok {
							ui.Text(c, h.Name+" ("+h.EndpointLabel()+")").FontSize(p.FS(11)).Font(p.Mono()).
								Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
						}
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_sftp_bm_name_label"), "")
						uikit.RenderStyledInput(c, p, "sftpbm-name", &m.Name, "nginx-conf", i18n.T("t_ssh_sftp_bm_name_label"), false)
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_sftp_bm_path_label"), "")
						a.renderSSHLTRInput(c, p, "sftpbm-path", &m.RemotePath, "/etc/nginx", i18n.T("t_ssh_sftp_bm_path_label"), false)
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sftpbm-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sftpbm-save", uikit.IconCheck, i18n.T("t_ssh_sftp_bm_save_btn")) {
							a.commitSFTPBookmarkModal()
						}
					})
				})
			})
		})
	})
}

// --- 3. Remote SFTP file & content search modal ---

func (a *Module) renderSSHSFTPSearchModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpSearchModal
	panelW := a.sshModalWidth(c, 650, 700)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-sftpsrc-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sftpsrc-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_sftp_search_title")
				panel := ui.Column(c.Key("sftpsrc-panel")).Width(panelW).MaxHeight(600).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSearch).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if h, ok := a.findSSHHost(m.HostID); ok {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, h.Name)
						}
						if uikit.RenderIconButton(c, p, "sftpsrc-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(12, 16).Gap(8).Shrink(0).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Width(200).Shrink(0).Gap(3).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_sftp_search_root_label"), "")
								a.renderSSHLTRInput(c, p, "sftpsrc-root", &m.RootDir, "/home/deploy", i18n.T("t_ssh_sftp_search_root_label"), false)
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_sftp_search_query_label"), "")
								box := ui.Row(c).FillWidth().MinHeight(32).Padding(4, 9).AlignItems(ui.Center).Direction(ui.LeftToRight)
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									inp := ui.TextInputBase(c.Key("sftpsrc-q"), &m.Query).Grow(1).MinWidth(0).
										FontSize(p.FS(12.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).
										TextColor(p.Text).Placeholder(i18n.T("t_ssh_sftp_search_query_placeholder")).Label(i18n.T("t_ssh_sftp_search_query_label"))
									if inp.Shortcut(0, ui.KeyEnter) && !m.Loading {
										a.runSFTPSearchAsync()
									}
								})
							})
						})

						ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							if uikit.RenderToggleChip(c, p, "sftpsrc-m-name", i18n.T("t_ssh_sftp_search_mode_name"), !m.SearchContent) {
								m.SearchContent = false
							}
							if uikit.RenderToggleChip(c, p, "sftpsrc-m-grep", i18n.T("t_ssh_sftp_search_mode_content"), m.SearchContent) {
								m.SearchContent = true
							}
							ui.Spacer(c)
							runLbl := i18n.T("t_ssh_sftp_search_run_btn")
							if m.Loading {
								runLbl = i18n.T("t_ssh_sftp_search_running")
							}
							if uikit.RenderPrimaryAction(c, p, "sftpsrc-go", uikit.IconSearch, runLbl) && !m.Loading {
								a.runSFTPSearchAsync()
							}
						})
						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Padding(10, 14).Gap(5).Children(func() {
							if m.Loading {
								ui.Column(c).FillWidth().Padding(24).AlignItems(ui.Center).Children(func() {
									ui.Text(c, i18n.T("t_ssh_sftp_search_running")).FontSize(p.FS(12)).TextColor(p.TextMuted)
								})
								return
							}
							if len(m.Hits) == 0 {
								ui.Column(c).FillWidth().Padding(24).AlignItems(ui.Center).Children(func() {
									ui.Text(c, i18n.T("t_ssh_sftp_search_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
								})
								return
							}
							ui.Text(c, i18n.Tf("t_ssh_sftp_search_hits_count", i18n.Args{"count": len(m.Hits)})).
								FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted)
							for idx, hit := range m.Hits {
								hCopy := hit
								row := ui.ButtonBase(c.Key(fmt.Sprintf("sftpsrc-hit-%d", idx))).
									FillWidth().Padding(7, 9).Radius(7).
									Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(hCopy.Path)
								if row.Hovered() {
									row.Background(p.CardHover).Border(1, p.AccentBorder)
								} else {
									row.Background(p.Card).Border(1, p.Border)
								}
								row.Children(func() {
									ic := uikit.IconFile
									if hCopy.IsDir {
										ic = uikit.IconFolder
									}
									ui.Icon(c, ic).Size(13, 13).TextColor(p.Accent).Shrink(0)
									ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Row(c).Gap(6).AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
											ui.Text(c, hCopy.Path).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
												Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).SingleLine()
											if hCopy.Line > 0 {
												uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("L%d", hCopy.Line))
											}
										})
										if strings.TrimSpace(hCopy.Snippet) != "" {
											ui.Text(c, hCopy.Snippet).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
												Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
										}
									})
									actionHint := i18n.T("t_ssh_sftp_search_open_editor")
									if hCopy.IsDir {
										actionHint = i18n.T("t_ssh_sftp_menu_open_dir")
									}
									ui.Text(c, actionHint).FontSize(p.FS(10)).TextColor(p.Accent).SingleLine().Shrink(0)
								})
								if row.Clicked() {
									m.Open = false
									if hCopy.IsDir {
										a.loadSFTPDirAsync(m.HostID, hCopy.Path)
									} else {
										a.OpenRemoteFileInEditor(m.HostID, hCopy.Path)
									}
								}
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sftpsrc-done", nil, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
				})
			})
		})
	})
}

// --- 4. Large remote log Tail live preview modal ---

func (a *Module) renderSSHSFTPTailModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpTailModal
	panelW := a.sshModalWidth(c, 760, 820)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-sftptail-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sftptail-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				a.closeSFTPTailModal()
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_sftp_tail_title")
				panel := ui.Column(c.Key("sftptail-panel")).Width(panelW).Height(620).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconFile).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Shrink(0)
						ui.Text(c, m.RemotePath).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
							Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).SingleLine()
						if m.Following {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_sftp_tail_following_badge"))
						}
						if uikit.RenderIconButton(c, p, "sftptail-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							a.closeSFTPTailModal()
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					// Toolbar: line counts + static refresh + live follow toggle + clear + copy
					ui.Row(c).Padding(8, 16).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
						ui.Text(c, i18n.T("t_ssh_sftp_tail_lines_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
						for _, n := range []int{100, 200, 500, 1000} {
							nc := n
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("tail-n-%d", nc), fmt.Sprintf("%d", nc), m.Lines == nc) {
								m.Lines = nc
								a.loadSFTPTailAsync(m.Following)
							}
						}
						ui.Spacer(c)
						if a.renderSSHTinyBtn(c, p, "tail-reload", uikit.IconRefresh, i18n.T("t_ssh_sftp_tail_reload_btn"), false) {
							a.loadSFTPTailAsync(false)
						}
						if m.Following {
							if uikit.RenderDangerAction(c, p, "tail-stop", uikit.IconStop, i18n.T("t_ssh_sftp_tail_stop_btn")) {
								a.stopSFTPTailStreamLocked()
							}
						} else {
							if uikit.RenderPrimaryAction(c, p, "tail-follow", uikit.IconPlay, i18n.T("t_ssh_sftp_tail_follow_btn")) {
								a.loadSFTPTailAsync(true)
							}
						}
						if a.renderSSHTinyBtn(c, p, "tail-clear", uikit.IconTrash, i18n.T("t_ssh_sftp_tail_clear_btn"), false) {
							m.Content = ""
						}
						if a.renderSSHTinyBtn(c, p, "tail-copy", uikit.IconCopy, i18n.T("t_ssh_sftp_tail_copy_btn"), false) {
							a.copyTextToClipboard(path.Base(m.RemotePath), m.Content)
						}
					})
					if m.ErrMsg != "" {
						ui.Row(c).Padding(6, 16).Background(p.DangerSoft).Shrink(0).Children(func() {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						})
					}
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Background(p.CodeBg).Children(func() {
						ui.Column(c).Selectable().FillWidth().Padding(10, 14).Direction(ui.LeftToRight).Children(func() {
							if m.Loading && m.Content == "" {
								ui.Text(c, i18n.T("t_ssh_sftp_tail_loading")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
								return
							}
							if m.Content == "" {
								ui.Text(c, i18n.T("t_ssh_sftp_tail_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
								return
							}
							ui.Text(c, m.Content).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).
								Direction(ui.LeftToRight).TextColor(p.Text)
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sftptail-done", nil, i18n.T("t_ssh_action_close"), false) {
							a.closeSFTPTailModal()
						}
					})
				})
			})
		})
	})
}

// --- 5. Directory compare/sync & red-green highlighted Unified Diff modal ---

func (a *Module) renderSSHSFTPDiffModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.sftpDiffModal
	panelW := a.sshModalWidth(c, 820, 880)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-sftpdiff-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sftpdiff-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_sftp_diff_file_title")
				if m.Mode == "dir" {
					title = i18n.T("t_ssh_sftp_diff_dir_title")
				}
				panel := ui.Column(c.Key("sftpdiff-panel")).Width(panelW).Height(640).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconDiff).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sftpdiff-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					if m.Mode == "dir" {
						a.renderSSHSFTPDirSyncBody(c, p, m)
					} else {
						a.renderSSHSFTPFileDiffBody(c, p, m)
					}
				})
			})
		})
	})
}

func (a *Module) renderSSHSFTPDirSyncBody(c *ui.Context, p uikit.Palette, m *sshSFTPDiffModalState) {
	hostName := m.HostID
	if h, ok := a.findSSHHost(m.HostID); ok {
		hostName = h.Name
	}

	ui.Column(c).Padding(10, 16).Gap(7).Shrink(0).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			localDisp := firstNonEmpty(m.LocalPath, i18n.T("t_ssh_sftp_sync_not_picked"))
			ui.Text(c, localDisp).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
			ui.Text(c, "<->").FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Accent).SingleLine()
			ui.Text(c, hostName+":"+m.RemotePath).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).SingleLine()
			if a.renderSSHTinyBtn(c, p, "dirsync-pick", uikit.IconFolder, i18n.T("t_ssh_sftp_sync_pick_btn"), false) {
				a.pickLocalDirAndCompareSFTP()
			}
			if a.renderSSHTinyBtn(c, p, "dirsync-re", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false) && m.LocalPath != "" {
				a.compareSFTPDirAsync(m.HostID, m.LocalPath, m.RemotePath)
			}
		})

		checkedCnt := 0
		for _, it := range m.DirItems {
			if sftpDirSyncChecked[it.RelPath] && it.Kind != sftpDiffSame {
				checkedCnt++
			}
		}
		ui.Row(c).Gap(5).AlignItems(ui.Center).Wrap().Children(func() {
			if a.renderSSHTinyBtn(c, p, "ds-sel-all", uikit.IconCheck, i18n.T("t_ssh_sftp_sync_sel_all"), false) {
				for _, it := range m.DirItems {
					if it.Kind != sftpDiffSame {
						sftpDirSyncChecked[it.RelPath] = true
					}
				}
			}
			if a.renderSSHTinyBtn(c, p, "ds-sel-up", uikit.IconUpload, i18n.T("t_ssh_sftp_sync_sel_upload"), false) {
				sftpDirSyncChecked = map[string]bool{}
				for _, it := range m.DirItems {
					if it.Kind == sftpDiffLocalOnly || it.Kind == sftpDiffLocalNewer || it.Kind == sftpDiffSizeDiff {
						sftpDirSyncChecked[it.RelPath] = true
					}
				}
			}
			if a.renderSSHTinyBtn(c, p, "ds-sel-dl", uikit.IconDownload, i18n.T("t_ssh_sftp_sync_sel_download"), false) {
				sftpDirSyncChecked = map[string]bool{}
				for _, it := range m.DirItems {
					if it.Kind == sftpDiffRemoteOnly || it.Kind == sftpDiffRemoteNewer {
						sftpDirSyncChecked[it.RelPath] = true
					}
				}
			}
			if a.renderSSHTinyBtn(c, p, "ds-sel-none", uikit.IconClose, i18n.T("t_ssh_sftp_sync_sel_none"), false) {
				sftpDirSyncChecked = map[string]bool{}
			}
			ui.Spacer(c)
			ui.Text(c, i18n.Tf("t_ssh_sftp_sync_checked_count", i18n.Args{"count": checkedCnt})).
				FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		})

		if m.ErrMsg != "" {
			ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
		}
	})
	ui.Box(c).Height(1).FillWidth().Background(p.Divider)

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(8, 14).Gap(4).Children(func() {
			if m.Loading {
				ui.Column(c).FillWidth().Padding(28).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_ssh_sftp_sync_comparing")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				})
				return
			}
			if len(m.DirItems) == 0 {
				ui.Column(c).FillWidth().Padding(28).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_ssh_sftp_sync_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				})
				return
			}
			for idx, item := range m.DirItems {
				it := item
				isSame := it.Kind == sftpDiffSame
				checked := sftpDirSyncChecked[it.RelPath] && !isSame
				bg, fg, lbl := dirDiffKindStyle(p, it.Kind)

				ui.Row(c.Key(fmt.Sprintf("ds-it-%d-%s", idx, it.RelPath))).FillWidth().MinHeight(30).Padding(4, 8).Gap(7).
					Radius(6).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					if !isSame {
						chkLbl := "[ ]"
						if checked {
							chkLbl = "[x]"
						}
						if uikit.RenderToggleChip(c, p, fmt.Sprintf("ds-chk-%d", idx), chkLbl, checked) {
							sftpDirSyncChecked[it.RelPath] = !checked
						}
					} else {
						ui.Text(c, "=").Width(28).FontSize(p.FS(11)).Font(p.Mono()).TextColor(p.TextMuted).SingleLine()
					}
					ic := uikit.IconFile
					if it.IsDir {
						ic = uikit.IconFolder
					}
					ui.Icon(c, ic).Size(12.5, 12.5).TextColor(p.TextSecondary).Shrink(0)
					ui.Text(c, it.RelPath).FontSize(p.FS(11.5)).Font(p.Mono()).Direction(ui.LeftToRight).
						TextColor(p.Text).Grow(1).SingleLine()
					uikit.RenderBadge(c, p, bg, fg, lbl)
					if !it.IsDir {
						ui.Textf(c, "%s / %s", uikit.FormatBytes(it.LocalSize), uikit.FormatBytes(it.RemoteSize)).
							FontSize(p.FS(10)).Font(p.Mono()).FontFeatures("tnum").Direction(ui.LeftToRight).
							TextColor(p.TextMuted).SingleLine().Shrink(0)
						if it.Kind == sftpDiffLocalNewer || it.Kind == sftpDiffRemoteNewer || it.Kind == sftpDiffSizeDiff {
							if a.renderSSHTinyBtn(c, p, fmt.Sprintf("ds-diff-%d", idx), uikit.IconDiff, i18n.T("t_ssh_sftp_sync_view_diff"), false) {
								a.openSFTPDirItemFileDiff(it)
							}
						}
					}
				})
			}
		})
	})

	ui.Box(c).Height(1).FillWidth().Background(p.Divider)
	ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
		ui.Spacer(c)
		if uikit.RenderPillButton(c, p, "ds-close", nil, i18n.T("t_ssh_action_close"), false) {
			m.Open = false
		}
		if uikit.RenderPrimaryAction(c, p, "ds-run", uikit.IconUpload, i18n.T("t_ssh_sftp_sync_run_btn")) && !m.Loading {
			a.executeSFTPDirSyncSelected()
		}
	})
}

func dirDiffKindStyle(p uikit.Palette, kind sftpSyncDiffKind) (ui.Color, ui.Color, string) {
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

func (a *Module) renderSSHSFTPFileDiffBody(c *ui.Context, p uikit.Palette, m *sshSFTPDiffModalState) {
	ws := a.sshWS
	addCnt, delCnt := 0, 0
	for _, dl := range m.DiffLines {
		if dl.Kind == '+' {
			addCnt++
		} else if dl.Kind == '-' {
			delCnt++
		}
	}

	ui.Column(c).Padding(10, 16).Gap(7).Shrink(0).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, m.OldLabel).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Danger).SingleLine()
			ui.Text(c, "vs").FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, m.NewLabel).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Success).Grow(1).SingleLine()
			uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, fmt.Sprintf("+%d", addCnt))
			uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, fmt.Sprintf("-%d", delCnt))
			if m.UnifiedTxt != "" {
				if a.renderSSHTinyBtn(c, p, "fdiff-copy", uikit.IconCopy, i18n.T("t_ssh_sftp_diff_copy_btn"), false) {
					a.copyTextToClipboard("Unified Diff", m.UnifiedTxt)
				}
			}
		})

		// Cross-host quick compare selector bar
		if len(ws.hosts) > 1 && m.RemotePath != "" {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_ssh_sftp_diff_compare_host_label")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
				for _, h := range ws.hosts {
					if h.ID == m.HostID || h.EffectiveProtocol() != sshcore.ProtocolSSH {
						continue
					}
					hc := h
					if uikit.RenderToggleChip(c, p, "fdiff-rh-"+hc.ID, hc.Name, m.RightHost == hc.ID) {
						m.RightHost = hc.ID
						if strings.TrimSpace(m.RightPath) == "" {
							m.RightPath = m.RemotePath
						}
					}
				}
				if m.RightHost != "" {
					ui.Box(c).Width(200).Children(func() {
						a.renderSSHLTRInput(c, p, "fdiff-rpath", &m.RightPath, m.RemotePath, i18n.T("t_ssh_sftp_remote_path_label"), false)
					})
					if a.renderSSHTinyBtn(c, p, "fdiff-run-hosts", uikit.IconDiff, i18n.T("t_ssh_sftp_diff_compare_btn"), true) && !m.Loading {
						a.openSFTPFileDiffBetweenHosts(m.HostID, m.RemotePath, m.RightHost, m.RightPath)
					}
				}
			})
		}

		if m.ErrMsg != "" {
			ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
		}
	})
	ui.Box(c).Height(1).FillWidth().Background(p.Divider)

	ui.Scroll(c).Grow(1).MinHeight(0).Background(p.CodeBg).Children(func() {
		ui.Column(c).Selectable().FillWidth().Padding(8, 12).Gap(1).Direction(ui.LeftToRight).Children(func() {
			if m.Loading {
				ui.Text(c, i18n.T("t_ssh_sftp_sync_comparing")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				return
			}
			if addCnt == 0 && delCnt == 0 && len(m.DiffLines) > 0 && m.ErrMsg == "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.SuccessSoft).Children(func() {
					ui.Text(c, i18n.T("t_ssh_sftp_diff_identical")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Success)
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
				rowBg := ui.Transparent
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
				ui.Row(c.Key(fmt.Sprintf("fdl-%d", i))).FillWidth().Padding(1, 4).Gap(6).
					Background(rowBg).Direction(ui.LeftToRight).AlignItems(ui.Center).Children(func() {
					ui.Text(c, oldNum).Width(34).FontSize(p.FS(10)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine().Shrink(0)
					ui.Text(c, newNum).Width(34).FontSize(p.FS(10)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine().Shrink(0)
					ui.Text(c, prefix).Width(10).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(fg).SingleLine().Shrink(0)
					ui.Text(c, dl.Text).Grow(1).MinWidth(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).
						Direction(ui.LeftToRight).TextColor(fg)
				})
			}
			if truncated {
				ui.Text(c, i18n.Tf("t_ssh_sftp_diff_truncated", i18n.Args{"shown": maxRenderedDiffLines, "total": len(m.DiffLines)})).
					FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			}
		})
	})

	ui.Box(c).Height(1).FillWidth().Background(p.Divider)
	ui.Row(c).Padding(10, 16).Children(func() {
		ui.Spacer(c)
		if uikit.RenderPillButton(c, p, "fdiff-done", nil, i18n.T("t_ssh_action_close"), false) {
			m.Open = false
		}
	})
}

// --- 6. External editor conservative conflict modal ---

func (a *Module) renderSSHExtEditConflictModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.extEditConflictModal
	panelW := a.sshModalWidth(c, 520, 560)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-extconf-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			if !m.Open {
				return
			}
			ui.Box(c.Key("extconf-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_extedit_conflict_title")
				panel := ui.Column(c.Key("extconf-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1.5, p.Warning).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).Background(p.WarningSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(17, 17).TextColor(p.Warning).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Warning).Grow(1)
					})
					ui.Column(c).Padding(14, 16).Gap(9).Children(func() {
						ui.Text(c, i18n.T("t_ssh_extedit_conflict_desc")).FontSize(p.FS(12)).TextColor(p.Text)
						ui.Column(c).FillWidth().Padding(9, 11).Gap(4).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, m.Conflict.RemotePath).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
								Direction(ui.LeftToRight).TextColor(p.Text)
							ui.Text(c, i18n.Tf("t_ssh_extedit_conflict_expected", i18n.Args{"time": a.formatDateTimeWithTZ(m.Conflict.ExpectedMtime)})).
								FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextSecondary)
							ui.Text(c, i18n.Tf("t_ssh_extedit_conflict_actual", i18n.Args{"time": a.formatDateTimeWithTZ(m.Conflict.ActualMtime)})).
								FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Warning)
						})
						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(7).Wrap().AlignItems(ui.Center).Children(func() {
						if uikit.RenderPillButton(c, p, "extconf-stop", uikit.IconStop, i18n.T("t_ssh_extedit_conflict_stop_btn"), false) && !m.Busy {
							a.resolveExtEditConflict("stop")
						}
						ui.Spacer(c)
						if uikit.RenderPrimaryAction(c, p, "extconf-pull", uikit.IconDownload, i18n.T("t_ssh_extedit_conflict_pull_btn")) && !m.Busy {
							a.resolveExtEditConflict("pull_remote")
						}
						if uikit.RenderDangerAction(c, p, "extconf-push", uikit.IconUpload, i18n.T("t_ssh_extedit_conflict_push_btn")) && !m.Busy {
							a.resolveExtEditConflict("force_push")
						}
					})
				})
			})
		})
	})
}

// --- 7. Folder-level Cluster Runner modal ---

func (a *Module) renderSSHClusterModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.clusterModal
	panelW := a.sshModalWidth(c, 760, 820)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-cluster-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshclu-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() && !m.Running {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_cluster_title")
				panel := ui.Column(c.Key("sshclu-panel")).Width(panelW).Height(640).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconBroadcast).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Shrink(0)
						ui.Text(c, m.FolderLabel).FontSize(p.FS(12)).TextColor(p.TextSecondary).Grow(1).SingleLine()
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_cluster_hosts_count", i18n.Args{"count": len(m.Targets)}))
						if uikit.RenderIconButton(c, p, "sshclu-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							a.cancelClusterRunner()
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(12, 16).Gap(8).Shrink(0).Children(func() {
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_cluster_cmd_label"), "")
						box := ui.Row(c).FillWidth().MinHeight(32).Padding(4, 9).AlignItems(ui.Center).Direction(ui.LeftToRight)
						uikit.StyleInputBox(box, p, false)
						box.Children(func() {
							inp := ui.TextInputBase(c.Key("sshclu-cmd"), &m.Command).Grow(1).MinWidth(0).
								FontSize(p.FS(12.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).
								TextColor(p.Text).Placeholder("uptime && df -h /").Label(i18n.T("t_ssh_cluster_cmd_label"))
							if inp.Shortcut(0, ui.KeyEnter) && !m.Running {
								a.startClusterRunnerAsync()
							}
						})

						ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_ssh_cluster_concurrency_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							ui.Box(c).Width(64).Children(func() {
								a.renderSSHLTRInput(c, p, "sshclu-conc", &m.ConcurrencyTxt, "6", i18n.T("t_ssh_cluster_concurrency_label"), false)
							})
							ui.Text(c, i18n.T("t_ssh_cluster_timeout_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							ui.Box(c).Width(72).Children(func() {
								a.renderSSHLTRInput(c, p, "sshclu-to", &m.TimeoutSecTxt, "30", i18n.T("t_ssh_cluster_timeout_label"), false)
							})
							ui.Spacer(c)
							if len(m.Results) > 0 {
								if uikit.RenderPillButton(c, p, "sshclu-md", uikit.IconCopy, i18n.T("t_ssh_cluster_copy_md_btn"), false) {
									a.copyClusterReportMarkdown()
								}
							}
							if m.Running {
								if uikit.RenderDangerAction(c, p, "sshclu-stop", uikit.IconStop, i18n.T("t_ssh_cluster_cancel_btn")) {
									a.cancelClusterRunner()
								}
							} else {
								if uikit.RenderPrimaryAction(c, p, "sshclu-run", uikit.IconPlay, i18n.T("t_ssh_cluster_run_btn")) {
									a.startClusterRunnerAsync()
								}
							}
						})

						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Padding(10, 14).Gap(6).Children(func() {
							if len(m.Results) == 0 {
								ui.Column(c).FillWidth().Padding(24).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, i18n.T("t_ssh_cluster_empty_hint")).FontSize(p.FS(12)).TextColor(p.TextMuted)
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
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, i18n.Tf("t_ssh_cluster_progress_bar", i18n.Args{
									"done":  doneCnt,
									"total": len(m.Results),
									"ok":    okCnt,
									"fail":  failCnt,
								})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Grow(1)
							})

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

								ui.Column(c.Key(fmt.Sprintf("clu-res-%d-%s", idx, rc.HostID))).FillWidth().Radius(8).
									Background(p.Card).Border(1, borderCol).Clip().Children(func() {
									hdr := ui.ButtonBase(c.Key(fmt.Sprintf("clu-hdr-%d-%s", idx, rc.HostID))).
										FillWidth().MinHeight(34).Padding(6, 10).Justify(ui.Start).AlignItems(ui.Center).
										Gap(7).Cursor(ui.CursorPointer).Label(rc.HostName)
									if hdr.Hovered() {
										hdr.Background(p.CardHover)
									}
									hdr.Children(func() {
										chev := uikit.IconChevronRight
										if expanded {
											chev = uikit.IconChevronDown
										}
										ui.Icon(c, chev).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
										ui.Text(c, rc.HostName).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
										ui.Text(c, rc.Endpoint).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).
											TextColor(p.TextMuted).Grow(1).SingleLine()
										if !rc.Done {
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_ssh_cluster_status_running"))
										} else if rc.Err == "" && rc.ExitCode == 0 {
											uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, "EXIT 0")
										} else {
											uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, fmt.Sprintf("EXIT %d", rc.ExitCode))
										}
										if rc.Done {
											ui.Textf(c, "%dms", rc.DurationMs).FontSize(p.FS(10)).Font(p.Mono()).FontFeatures("tnum").
												Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
										}
										toggleLbl := i18n.T("t_ssh_cluster_expand_btn")
										if expanded {
											toggleLbl = i18n.T("t_ssh_cluster_collapse_btn")
										}
										ui.Text(c, toggleLbl).FontSize(p.FS(10)).TextColor(p.Accent).SingleLine()
									})
									if hdr.Clicked() {
										if expanded {
											m.ExpandedHostID = ""
										} else {
											m.ExpandedHostID = rc.HostID
										}
									}

									if expanded {
										ui.Box(c).Height(1).FillWidth().Background(p.Divider)
										ui.Column(c).Selectable().FillWidth().Padding(8, 10).Gap(6).Background(p.CodeBg).Children(func() {
											if strings.TrimSpace(rc.Err) != "" {
												ui.Text(c, rc.Err).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Danger)
											}
											if strings.TrimSpace(rc.Stdout) != "" {
												ui.Row(c).AlignItems(ui.Center).Children(func() {
													ui.Text(c, "STDOUT").FontSize(p.FS(9.5)).FontWeight(p.FW(700)).TextColor(p.TextMuted).Grow(1)
													if a.renderSSHTinyBtn(c, p, fmt.Sprintf("clu-cp-%d", idx), uikit.IconCopy, i18n.T("t_ssh_cluster_copy_out_btn"), false) {
														a.copyTextToClipboard(rc.HostName, rc.Stdout)
													}
												})
												ui.Text(c, rc.Stdout).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).
													Direction(ui.LeftToRight).TextColor(p.Text)
											}
											if strings.TrimSpace(rc.Stderr) != "" {
												ui.Text(c, "STDERR").FontSize(p.FS(9.5)).FontWeight(p.FW(700)).TextColor(p.Danger)
												ui.Text(c, rc.Stderr).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).
													Direction(ui.LeftToRight).TextColor(p.Danger)
											}
											if strings.TrimSpace(rc.Stdout) == "" && strings.TrimSpace(rc.Stderr) == "" && strings.TrimSpace(rc.Err) == "" {
												ui.Text(c, i18n.T("t_ssh_cluster_no_output")).FontSize(p.FS(11)).TextColor(p.TextMuted)
											}
										})
									}
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshclu-done", nil, i18n.T("t_ssh_action_close"), false) {
							a.cancelClusterRunner()
							m.Open = false
						}
					})
				})
			})
		})
	})
}

// --- 8. Portable temporary HTTP file share modal ---

func (a *Module) renderSSHHTTPShareModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.httpShareModal
	panelW := a.sshModalWidth(c, 580, 620)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-share-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(35).Children(func() {
			if !m.Open {
				return
			}
			if !a.isDemo() && ws.httpShare != nil {
				m.Status = ws.httpShare.Status()
			}
			back := ui.Box(c.Key("sshshr-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_share_title")
				panel := ui.Column(c.Key("sshshr-panel")).Width(panelW).MaxHeight(620).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconGlobe).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if m.Status.Running {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_share_running_badge"))
						}
						if uikit.RenderIconButton(c, p, "sshshr-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							ui.Text(c, i18n.T("t_ssh_share_security_hint")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							if m.ErrMsg != "" {
								ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
							}

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_share_path_label"), "")
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Grow(1).MinWidth(0).Children(func() {
									a.renderSSHLTRInput(c, p, "sshshr-path", &m.LocalPath, `C:\path\to\file_or_dir`, i18n.T("t_ssh_share_path_label"), false)
								})
								if uikit.RenderPillButton(c, p, "sshshr-pf", uikit.IconFile, i18n.T("t_ssh_share_pick_file_btn"), false) {
									a.pickHTTPSharePath(false)
								}
								if uikit.RenderPillButton(c, p, "sshshr-pd", uikit.IconFolder, i18n.T("t_ssh_share_pick_dir_btn"), false) {
									a.pickHTTPSharePath(true)
								}
							})

							ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
								ui.Text(c, i18n.T("t_ssh_share_bind_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
								if uikit.RenderToggleChip(c, p, "sshshr-b-lo", i18n.T("t_ssh_share_bind_localhost"), !m.BindLAN) {
									m.BindLAN = false
								}
								if uikit.RenderToggleChip(c, p, "sshshr-b-lan", i18n.T("t_ssh_share_bind_lan"), m.BindLAN) {
									m.BindLAN = true
								}
							})

							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								ui.Column(c).Width(130).Gap(3).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_share_port_label"), "")
									a.renderSSHLTRInput(c, p, "sshshr-port", &m.PortTxt, "0", i18n.T("t_ssh_share_port_label"), false)
								})
								ui.Column(c).Width(140).Gap(3).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_share_ttl_label"), "")
									a.renderSSHLTRInput(c, p, "sshshr-ttl", &m.TTLMinTxt, "30", i18n.T("t_ssh_share_ttl_label"), false)
								})
								ui.Spacer(c)
								if uikit.RenderPrimaryAction(c, p, "sshshr-start", uikit.IconPlay, i18n.T("t_ssh_share_start_btn")) {
									a.startHTTPShare()
								}
							})

							if m.Status.Running {
								rem := m.Status.ExpiresAt.Sub(c.Now())
								remStr := formatCountdownDuration(rem)
								ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(9).
									Background(p.SurfaceSub).Border(1, p.Success.Alpha(0.45)).Children(func() {
									ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
										uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_ssh_share_expires_in", i18n.Args{"time": remStr}))
										uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_share_downloads_count", i18n.Args{"count": m.Status.Downloads}))
										ui.Spacer(c)
										if a.renderSSHTinyBtn(c, p, "sshshr-ext", uikit.IconPlus, i18n.T("t_ssh_share_extend_btn"), false) {
											a.extendHTTPShare(30)
										}
										if uikit.RenderDangerAction(c, p, "sshshr-stop", uikit.IconStop, i18n.T("t_ssh_share_stop_btn")) {
											a.stopHTTPShare()
										}
									})

									for idx, u := range m.Status.URLs {
										uCopy := u
										ui.Row(c.Key(fmt.Sprintf("sshshr-u-%d", idx))).FillWidth().Padding(5, 8).Gap(6).Radius(6).
											Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
											ui.Text(c, uCopy).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).
												TextColor(p.Text).Grow(1).SingleLine()
											if a.renderSSHTinyBtn(c, p, fmt.Sprintf("sshshr-cu-%d", idx), uikit.IconCopy, i18n.T("t_ssh_share_copy_url_btn"), false) {
												a.copyTextToClipboard("URL", uCopy)
											}
										})
									}

									if m.Status.CurlCmd != "" {
										ui.Row(c).FillWidth().Padding(5, 8).Gap(6).Radius(6).
											Background(p.CodeBg).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
											ui.Text(c, m.Status.CurlCmd).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).
												TextColor(p.Accent).Grow(1).SingleLine()
											if a.renderSSHTinyBtn(c, p, "sshshr-curl", uikit.IconCopy, i18n.T("t_ssh_share_copy_curl_btn"), false) {
												a.copyTextToClipboard("curl", m.Status.CurlCmd)
											}
										})
									}
									if m.Status.WgetCmd != "" {
										ui.Row(c).FillWidth().Padding(5, 8).Gap(6).Radius(6).
											Background(p.CodeBg).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
											ui.Text(c, m.Status.WgetCmd).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).
												TextColor(p.TextSecondary).Grow(1).SingleLine()
											if a.renderSSHTinyBtn(c, p, "sshshr-wget", uikit.IconCopy, i18n.T("t_ssh_share_copy_wget_btn"), false) {
												a.copyTextToClipboard("wget", m.Status.WgetCmd)
											}
										})
									}
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshshr-done", nil, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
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

func (a *Module) renderSSHRevProxyModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.revProxyModal
	panelW := a.sshModalWidth(c, 540, 580)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-revproxy-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(35).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshrp-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_revproxy_title")
				sess, active := a.activeRevProxyForHost(m.HostID)
				panel := ui.Column(c.Key("sshrp-panel")).Width(panelW).MaxHeight(580).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconTunnel).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if active {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_revproxy_active_badge"))
						}
						if uikit.RenderIconButton(c, p, "sshrp-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							ui.Text(c, i18n.T("t_ssh_revproxy_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							if m.ErrMsg != "" {
								ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
							}

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_revproxy_host_label"), "")
							ui.Row(c).Gap(5).Wrap().Children(func() {
								for _, h := range ws.hosts {
									if h.EffectiveProtocol() != sshcore.ProtocolSSH {
										continue
									}
									hc := h
									if uikit.RenderToggleChip(c, p, "sshrp-h-"+hc.ID, hc.Name, m.HostID == hc.ID) {
										m.HostID = hc.ID
										if cur, ok := a.activeRevProxyForHost(hc.ID); ok {
											m.LocalProxyAddr = cur.LocalProxyAddr
										}
									}
								}
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_revproxy_local_label"), "")
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Grow(1).MinWidth(0).Children(func() {
									a.renderSSHLTRInput(c, p, "sshrp-addr", &m.LocalProxyAddr, "127.0.0.1:7890", i18n.T("t_ssh_revproxy_local_label"), false)
								})
								if uikit.RenderPillButton(c, p, "sshrp-detect", uikit.IconSearch, i18n.T("t_ssh_revproxy_detect_btn"), false) {
									a.detectRevProxyLocalAddrAsync(false)
								}
							})

							if uikit.RenderToggleChip(c, p, "sshrp-auto", i18n.T("t_ssh_revproxy_auto_inject"), m.AutoInject) {
								m.AutoInject = !m.AutoInject
							}

							if active {
								ui.Column(c).FillWidth().Padding(10, 12).Gap(7).Radius(9).
									Background(p.SurfaceSub).Border(1, p.Success.Alpha(0.45)).Children(func() {
									ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
										ui.Text(c, sess.RemoteAddr+" -> "+sess.LocalProxyAddr).FontSize(p.FS(11.5)).
											Font(p.Mono()).FontWeight(p.MonoFW(700)).Direction(ui.LeftToRight).TextColor(p.Success).Grow(1).SingleLine()
										uikit.RenderBadge(c, p, p.Card, p.TextSecondary, uikit.FormatBytes(sess.BytesTransferred))
									})
									ui.Column(c).FillWidth().Padding(7, 9).Gap(4).Radius(6).Background(p.CodeBg).Border(1, p.Border).Children(func() {
										ui.Text(c, sess.ExportCmd).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text)
									})
									ui.Row(c).Gap(6).Wrap().Children(func() {
										if a.renderSSHTinyBtn(c, p, "sshrp-cp", uikit.IconCopy, i18n.T("t_ssh_revproxy_copy_export_btn"), false) {
											a.copyTextToClipboard("export proxy", sess.ExportCmd)
										}
										if a.renderSSHTinyBtn(c, p, "sshrp-inj", uikit.IconTerminal, i18n.T("t_ssh_revproxy_inject_now_btn"), true) {
											a.sendCommandToHostTerminal(m.HostID, sess.ExportCmd, true)
										}
										ui.Spacer(c)
										if uikit.RenderDangerAction(c, p, "sshrp-stop-unset", uikit.IconStop, i18n.T("t_ssh_revproxy_stop_unset_btn")) {
											a.stopRevProxy(m.HostID, true)
										}
									})
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						if active {
							if uikit.RenderPillButton(c, p, "sshrp-stop-only", uikit.IconStop, i18n.T("t_ssh_revproxy_stop_only_btn"), false) {
								a.stopRevProxy(m.HostID, false)
							}
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshrp-cancel", nil, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
						if !active {
							if uikit.RenderPrimaryAction(c, p, "sshrp-start", uikit.IconPlay, i18n.T("t_ssh_revproxy_start_btn")) {
								a.startRevProxyAsync()
							}
						}
					})
				})
			})
		})
	})
}

// --- 10. Master password vault lock modal (unlock / setup / change / disable) ---

func (a *Module) renderSSHVaultLockModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.vaultLockModal
	panelW := a.sshModalWidth(c, 430, 470)
	clearAndClose := func() {
		a.sshWS.vaultLockModal = sshVaultLockModalState{}
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-vault-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(39).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshvl-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				clearAndClose()
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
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

				panel := ui.Column(c.Key("sshvl-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sshvl-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							clearAndClose()
						}
					})
					if a.sshWS.vaultLock != nil && a.sshWS.vaultLock.IsEnabled() && m.Mode != "unlock" {
						ui.Row(c).Padding(0, 16, 8, 16).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							if uikit.RenderToggleChip(c, p, "sshvl-m-chg", i18n.T("t_ssh_vault_change_btn"), m.Mode == "change") {
								a.openVaultChangeModal()
							}
							if uikit.RenderToggleChip(c, p, "sshvl-m-dis", i18n.T("t_ssh_vault_disable_btn"), m.Mode == "disable") {
								a.openVaultDisableModal()
							}
						})
					}
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					renderPWInput := func(key string, val *string, lbl string) {
						uikit.RenderFieldLabel(c, p, lbl, "")
						box := ui.Row(c).FillWidth().MinHeight(32).Padding(4, 9).AlignItems(ui.Center).Direction(ui.LeftToRight)
						uikit.StyleInputBox(box, p, false)
						box.Children(func() {
							inp := ui.TextInputBase(c.Key(key), val).Grow(1).MinWidth(0).
								FontSize(p.FS(12.5)).Direction(ui.LeftToRight).TextColor(p.Text).Password().Label(lbl)
							if inp.Shortcut(0, ui.KeyEnter) {
								a.submitVaultLockModal()
							}
						})
					}

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}

						switch m.Mode {
						case "unlock":
							ui.Text(c, i18n.T("t_ssh_vault_unlock_hint")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							renderPWInput("sshvl-pw", &m.Password, i18n.T("t_ssh_vault_pw_label"))

						case "setup":
							ui.Text(c, i18n.T("t_ssh_vault_setup_hint")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
							renderPWInput("sshvl-new-pw", &m.Password, i18n.T("t_ssh_vault_new_pw_label"))
							renderPWInput("sshvl-cfm-pw", &m.ConfirmPass, i18n.T("t_ssh_vault_confirm_pw_label"))
							a.renderVaultIdleSelector(c, p, m)

						case "change":
							renderPWInput("sshvl-old-pw", &m.OldPassword, i18n.T("t_ssh_vault_old_pw_label"))
							renderPWInput("sshvl-chg-pw", &m.Password, i18n.T("t_ssh_vault_new_pw_label"))
							renderPWInput("sshvl-chg-cfm", &m.ConfirmPass, i18n.T("t_ssh_vault_confirm_pw_label"))
							a.renderVaultIdleSelector(c, p, m)

						case "disable":
							ui.Text(c, i18n.T("t_ssh_vault_disable_hint")).FontSize(p.FS(11.5)).TextColor(p.Warning)
							renderPWInput("sshvl-dis-pw", &m.Password, i18n.T("t_ssh_vault_current_pw_label"))
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshvl-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							clearAndClose()
						}
						if dangerSubmit {
							if uikit.RenderDangerAction(c, p, "sshvl-ok", uikit.IconShield, submitLbl) {
								a.submitVaultLockModal()
							}
						} else {
							if uikit.RenderPrimaryAction(c, p, "sshvl-ok", uikit.IconKey, submitLbl) {
								a.submitVaultLockModal()
							}
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderVaultIdleSelector(c *ui.Context, p uikit.Palette, m *sshVaultLockModalState) {
	uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_vault_idle_label"), "")
	ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
		for _, mins := range []int{0, 5, 15, 30, 60} {
			val := fmt.Sprintf("%d", mins)
			lbl := fmt.Sprintf("%dm", mins)
			if mins == 0 {
				lbl = i18n.T("t_ssh_vault_idle_off")
			}
			if uikit.RenderToggleChip(c, p, "sshvl-idle-"+val, lbl, strings.TrimSpace(m.IdleMinTxt) == val) {
				m.IdleMinTxt = val
			}
		}
		ui.Box(c).Width(70).Children(func() {
			a.renderSSHLTRInput(c, p, "sshvl-idle-inp", &m.IdleMinTxt, "15", i18n.T("t_ssh_vault_idle_label"), false)
		})
	})
}
