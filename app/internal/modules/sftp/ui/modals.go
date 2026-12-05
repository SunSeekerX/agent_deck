package ui

import (
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderSFTPDualModal(c *ui.Context, p uikit.Palette) {
	d := m.ensureState()
	modal := &d.Modal
	ui.Overlay(c, func() {
		ui.Box(c.Key("sftp-dual-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(44).Children(func() {
			if !modal.Open {
				return
			}
			back := ui.Box(c.Key("sftp-dm-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !modal.Busy {
				modal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_sftp_modal_title_default")
				placeholder := ""
				switch modal.Kind {
				case "chmod":
					title = i18n.T("t_sftp_btn_chmod")
					placeholder = "755"
				case "compress":
					title = i18n.T("t_sftp_btn_compress")
					placeholder = "archive.tar.gz"
				case "mkdir":
					title = i18n.T("t_sftp_btn_new_folder")
					placeholder = "new_folder"
				case "newfile":
					title = i18n.T("t_sftp_btn_new_file")
					placeholder = "config.yaml"
				case "rename":
					title = i18n.T("t_ssh_sftp_menu_rename")
					placeholder = "new_name"
				case "bookmark":
					title = i18n.T("t_sftp_btn_pin_dir")
					placeholder = "workspace"
				}

				panel := ui.Column(c.Key("sftp-dm-panel")).Width(m.modalWidth(c, 430, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sftp-dm-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) && !modal.Busy {
							modal.Open = false
						}
					})
					ui.Column(c).Disabled(modal.Busy).Padding(14, 16).Gap(10).Children(func() {
						if modal.ErrMsg != "" {
							ui.Text(c, modal.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
						if len(modal.TargetPaths) > 0 {
							ui.Text(c, i18n.Tf("t_sftp_modal_targets_count", i18n.Args{"count": len(modal.TargetPaths)})).
								FontSize(p.FS(11)).TextColor(p.TextSecondary)
						}
						if modal.Kind == "chmod" {
							ui.Row(c).Gap(5).Wrap().Children(func() {
								for _, oct := range []string{"755", "644", "600", "700", "775"} {
									if uikit.RenderToggleChip(c, p, "dchm-"+oct, oct, modal.Value == oct) {
										modal.Value = oct
									}
								}
							})
						}
						if modal.Kind == "compress" {
							ui.Row(c).Gap(5).Wrap().Children(func() {
								for _, fm := range []string{"tar.gz", "zip", "tar"} {
									if uikit.RenderToggleChip(c, p, "dcmp-"+fm, fm, modal.Format == fm) {
										modal.Format = fm
										base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(modal.Value, ".tar.gz"), ".zip"), ".tar")
										if base == "" {
											base = "archive"
										}
										modal.Value = base + "." + fm
									}
								}
							})
						}
						m.renderLTRInput(c, p, "sftp-dm-val", &modal.Value, placeholder, title, false)
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Disabled(modal.Busy).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sftp-dm-cancel", nil, i18n.T("t_common_cancel"), false) && !modal.Busy {
							modal.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sftp-dm-ok", uikit.IconCheck, i18n.T("t_common_confirm")) && !modal.Busy {
							m.commitDualModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderRemoteSaveConflictModal(c *ui.Context, p uikit.Palette) {
	d := m.ensureState()
	modal := &d.RemoteConflictModal
	ui.Overlay(c, func() {
		ui.Box(c.Key("sftp-mtime-conflict-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(45).Children(func() {
			if !modal.Open {
				return
			}
			back := ui.Box(c.Key("sftp-mtime-conflict-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				modal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sftp-mtime-conflict-panel")).Width(m.modalWidth(c, 480, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_sftp_conflict_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(15, 15).TextColor(p.Warning).Shrink(0)
						ui.Text(c, i18n.T("t_sftp_conflict_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sftp-cf-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							modal.Open = false
						}
					})
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Text(c, i18n.T("t_sftp_conflict_modal_desc")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
						ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, modal.HostName+":"+modal.RemotePath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
								TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
							ui.Text(c, i18n.Tf("t_sftp_conflict_mtime_compare", i18n.Args{
								"loaded": modal.LoadedMtime.Format("2006-01-02 15:04:05"),
								"remote": modal.RemoteMtime.Format("2006-01-02 15:04:05"),
							})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Warning).Direction(ui.LeftToRight)
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						if uikit.RenderPillButton(c, p, "sftp-cf-reload", uikit.IconRefresh, i18n.T("t_sftp_conflict_btn_reload"), false) {
							hostID, rp := modal.HostID, modal.RemotePath
							modal.Open = false
							m.openRemoteFileInEditor(hostID, rp)
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sftp-cf-cancel", nil, i18n.T("t_common_cancel"), false) {
							modal.Open = false
						}
						if uikit.RenderDangerAction(c, p, "sftp-cf-force", uikit.IconCheck, i18n.T("t_sftp_conflict_btn_force")) {
							closeAfter := modal.CloseAfter
							onForce := modal.OnForceSave
							modal.Open = false
							if onForce != nil {
								onForce(closeAfter)
							}
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderExtEditConflictModal(c *ui.Context, p uikit.Palette) {
	d := m.ensureState()
	modal := &d.ExtEditConflictModal
	loc := m.config().EffectiveLocation()
	tzName := m.config().TimeZone
	ui.Overlay(c, func() {
		ui.Box(c.Key("sftp-extconf-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(46).Children(func() {
			if !modal.Open {
				return
			}
			ui.Box(c.Key("sftp-extconf-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_extedit_conflict_title")
				panel := ui.Column(c.Key("sftp-extconf-panel")).Width(m.modalWidth(c, 520, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Border(1.5, p.Warning)
				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).Background(p.WarningSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(17, 17).TextColor(p.Warning).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Warning).Grow(1).SingleLine()
					})
					ui.Column(c).Disabled(modal.Busy).Padding(14, 16).Gap(9).Children(func() {
						ui.Text(c, i18n.T("t_ssh_extedit_conflict_desc")).FontSize(p.FS(12)).TextColor(p.Text)
						ui.Column(c).FillWidth().Padding(9, 11).Gap(4).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, modal.Conflict.RemotePath).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
								Direction(ui.LeftToRight).TextColor(p.Text)
							ui.Text(c, i18n.Tf("t_ssh_extedit_conflict_expected", i18n.Args{
								"time": uikit.FormatDateTimeWithTZ(modal.Conflict.ExpectedMtime, loc, tzName),
							})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextSecondary)
							ui.Text(c, i18n.Tf("t_ssh_extedit_conflict_actual", i18n.Args{
								"time": uikit.FormatDateTimeWithTZ(modal.Conflict.ActualMtime, loc, tzName),
							})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Warning)
						})
						if modal.ErrMsg != "" {
							ui.Text(c, modal.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Disabled(modal.Busy).Unselectable().Padding(10, 16).Gap(7).Wrap().AlignItems(ui.Center).Background(p.Card).Children(func() {
						if uikit.RenderPillButton(c, p, "sftp-extconf-stop", uikit.IconStop, i18n.T("t_ssh_extedit_conflict_stop_btn"), false) && !modal.Busy {
							m.resolveExtEditConflict("stop")
						}
						ui.Spacer(c)
						if uikit.RenderPrimaryAction(c, p, "sftp-extconf-pull", uikit.IconDownload, i18n.T("t_ssh_extedit_conflict_pull_btn")) && !modal.Busy {
							m.resolveExtEditConflict("pull_remote")
						}
						if uikit.RenderDangerAction(c, p, "sftp-extconf-push", uikit.IconUpload, i18n.T("t_ssh_extedit_conflict_push_btn")) && !modal.Busy {
							m.resolveExtEditConflict("force_push")
						}
					})
				})
			})
		})
	})
}
