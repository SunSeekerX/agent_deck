package ui

import (
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) modalWidthAttr(cjkW, nonCJKDelta float32) s.Attr {
	c := ui.Current()
	if c == nil {
		return s.Width(m.modalWidthFor(0, cjkW, nonCJKDelta))
	}
	size := c.Size()
	return s.Width(func() float32 {
		return m.modalWidthFor(size.Get().Width, cjkW, nonCJKDelta)
	})
}

func (m *Module) renderSFTPDualModal(p uikit.Palette) {
	m.trackMountedView()
	d := m.ensureState()
	modal := &d.Modal
	ui.Show(func() bool {
		m.modalRev.Track()
		return modal.Open
	}, func() {
		ui.Overlay(func() {
			isBusy := func() bool {
				m.modalRev.Track()
				return modal.Busy
			}
			mask := uikit.NewDialogMaskLock("sftp.dual_action", uikit.DialogMaskLockOptions{
				Busy: isBusy,
				OnClose: m.modalRev.Action(func() {
					modal.Open = false
				}),
			})
			back := ui.Box().Key("sftp-dm-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(44)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 44)

			valSig := ui.NewSignal(modal.Value)
			ui.Watch(valSig.Get, func(v, _ string) {
				if modal.Value != v {
					modal.Value = v
				}
			})
			ui.Watch(func() string {
				m.modalRev.Track()
				return modal.Value
			}, func(v, _ string) {
				if valSig.Peek() != v {
					valSig.Set(v)
				}
			})

			ui.Column().Key("sftp-dm-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(45)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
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

				panel := ui.Column().Key("sftp-dm-panel").Selectable().Style(m.modalWidthAttr(430, 40), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "sftp-dm-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							if !modal.Busy {
								modal.Open = false
								m.modalRev.Bump()
							}
						})
					})
					ui.Column().Disabled(isBusy).Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						ui.Show(func() bool {
							m.modalRev.Track()
							return modal.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return m.maskFreeText(modal.ErrMsg)
							}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
						})

						if len(modal.TargetPaths) > 0 {
							ui.Text(i18n.Tf("t_sftp_modal_targets_count", i18n.Args{"count": len(modal.TargetPaths)})).
								Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
						}

						if modal.Kind == "chmod" {
							ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
								ui.DynamicOn(func() string {
									m.modalRev.Track()
									_ = valSig.Get()
									return modal.Value
								}, func(curVal string) {
									for _, oct := range []string{"755", "644", "600", "700", "775"} {
										octCopy := oct
										uikit.RenderToggleChip(p, "dchm-"+octCopy, octCopy, curVal == octCopy, func() {
											modal.Value = octCopy
											valSig.Set(octCopy)
											m.modalRev.Bump()
										})
									}
								})
							})
						}

						if modal.Kind == "compress" {
							ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
								ui.DynamicOn(func() string {
									m.modalRev.Track()
									return modal.Format
								}, func(curFmt string) {
									for _, fm := range []string{"tar.gz", "zip", "tar"} {
										fmCopy := fm
										uikit.RenderToggleChip(p, "dcmp-"+fmCopy, fmCopy, curFmt == fmCopy, func() {
											modal.Format = fmCopy
											base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(modal.Value, ".tar.gz"), ".zip"), ".tar")
											if base == "" {
												base = "archive"
											}
											modal.Value = base + "." + fmCopy
											m.modalRev.Bump()
										})
									}
								})
							})
						}
						m.renderLTRInputSignal(p, "sftp-dm-val", valSig, placeholder, title, false, func() {
							if !modal.Busy {
								m.commitDualModal()
							}
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Disabled(isBusy).Unselectable().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sftp-dm-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							if !modal.Busy {
								modal.Open = false
								m.modalRev.Bump()
							}
						})

						uikit.RenderPrimaryAction(p, "sftp-dm-ok", uikit.IconCheck, i18n.T("t_common_confirm"), func() {
							if !modal.Busy {
								m.commitDualModal()
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderRemoteSaveConflictModal(p uikit.Palette) {
	m.trackMountedView()
	d := m.ensureState()
	modal := &d.RemoteConflictModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return modal.Open
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("sftp.remote_conflict", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("sftp-mtime-conflict-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(45)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 45)
			ui.Column().Key("sftp-mtime-conflict-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(46)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				panel := ui.Column().Key("sftp-mtime-conflict-panel").Selectable().Style(m.modalWidthAttr(480, 40), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_sftp_conflict_modal_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Warning), s.NoShrink(true))
						ui.Text(i18n.T("t_sftp_conflict_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "sftp-cf-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							modal.Open = false
							m.modalRev.Bump()
						})
					})
					ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						ui.Text(i18n.T("t_sftp_conflict_modal_desc")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
						ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return modal.HostName + ":" + m.maskPath(modal.RemotePath)
							}).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Text(i18n.Tf("t_sftp_conflict_mtime_compare", i18n.Args{
								"loaded": modal.LoadedMtime.Format("2006-01-02 15:04:05"),
								"remote": modal.RemoteMtime.Format("2006-01-02 15:04:05"),
							})).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.Warning)).Direction(ui.LeftToRight)
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Unselectable().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
						uikit.RenderPillButton(p, "sftp-cf-reload", uikit.IconRefresh, i18n.T("t_sftp_conflict_btn_reload"), false, func() {
							hostID, rp := modal.HostID, modal.RemotePath
							modal.Open = false
							m.modalRev.Bump()
							m.openRemoteFileInEditor(hostID, rp)
						})

						ui.Spacer()
						uikit.RenderPillButton(p, "sftp-cf-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							modal.Open = false
							m.modalRev.Bump()
						})

						uikit.RenderDangerAction(p, "sftp-cf-force", uikit.IconCheck, i18n.T("t_sftp_conflict_btn_force"), func() {
							closeAfter := modal.CloseAfter
							onForce := modal.OnForceSave
							modal.Open = false
							m.modalRev.Bump()
							if onForce != nil {
								onForce(closeAfter)
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderExtEditConflictModal(p uikit.Palette) {
	m.trackMountedView()
	d := m.ensureState()
	modal := &d.ExtEditConflictModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return modal.Open
	}, func() {
		ui.Overlay(func() {
			loc := m.config().EffectiveLocation()
			tzName := m.config().TimeZone
			isBusy := func() bool {
				m.modalRev.Track()
				return modal.Busy
			}

			mask := uikit.NewDialogMaskLock("sftp.ext_edit_conflict", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("sftp-extconf-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(46)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 46)
			ui.Column().Key("sftp-extconf-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(47)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				title := i18n.T("t_ssh_extedit_conflict_title")

				panel := ui.Column().Key("sftp-extconf-panel").Selectable().Style(m.modalWidthAttr(520, 40), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Style(s.BorderWidth(1.5), s.BorderColor(p.Warning))
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Background(p.WarningSoft), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(17, 17), s.TextColor(p.Warning), s.NoShrink(true))
						ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Warning), s.Grow(1), s.SingleLine(true))
					})
					ui.Column().Disabled(isBusy).Style(s.Padding(14, 16), s.Gap(9)).Children(func() {
						ui.Text(i18n.T("t_ssh_extedit_conflict_desc")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))

						ui.Column().Style(s.Width(s.Fill), s.Padding(9, 11), s.Gap(4), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return m.maskPath(modal.Conflict.RemotePath)
							}).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text)).Direction(ui.LeftToRight)
							ui.Text(i18n.Tf("t_ssh_extedit_conflict_expected", i18n.Args{
								"time": uikit.FormatDateTimeWithTZ(modal.Conflict.ExpectedMtime, loc, tzName),
							})).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
							ui.Text(i18n.Tf("t_ssh_extedit_conflict_actual", i18n.Args{
								"time": uikit.FormatDateTimeWithTZ(modal.Conflict.ActualMtime, loc, tzName),
							})).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.Warning))
						})

						ui.Show(func() bool {
							m.modalRev.Track()
							return modal.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return m.maskFreeText(modal.ErrMsg)
							}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Disabled(isBusy).Unselectable().Style(s.Padding(10, 16), s.Gap(7), s.Wrap(true), s.Align(s.Center), s.Background(p.Card)).Children(func() {
						uikit.RenderPillButton(p, "sftp-extconf-stop", uikit.IconStop, i18n.T("t_ssh_extedit_conflict_stop_btn"), false, func() {
							if !modal.Busy {
								m.resolveExtEditConflict("stop")
							}
						})

						ui.Spacer()
						uikit.RenderPrimaryAction(p, "sftp-extconf-pull", uikit.IconDownload, i18n.T("t_ssh_extedit_conflict_pull_btn"), func() {
							if !modal.Busy {
								m.resolveExtEditConflict("pull_remote")
							}
						})

						uikit.RenderDangerAction(p, "sftp-extconf-push", uikit.IconUpload, i18n.T("t_ssh_extedit_conflict_push_btn"), func() {
							if !modal.Busy {
								m.resolveExtEditConflict("force_push")
							}
						})
					})
				})
			})
		})
	})
}
