package ui

import (
	"fmt"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Controller) renderAppUpdateModal(p uikit.Palette) {
	c := ui.Current()
	winSize := c.Size()
	modalWidthAttr := style.Dynamic(func() style.Attr {
		winW := winSize.Get().Width
		modalW := float32(496)
		if winW > 0 && winW-32 < modalW {
			modalW = max(320, winW-32)
		}
		return style.Of(style.Width(modalW), style.MaxWidth(modalW))
	})
	safeTop := uikit.OverlaySafeTop(c)
	maxNotesH := uikit.OverlayMaxHeightLockedFunc(c, 220, 290)

	ui.Show(func() bool {
		m.modalRev.Track()
		return !m.shutDown && m.appUpdate.modalOpen
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock(overlayAppUpdateModal, uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() { m.CloseUpdateModal() }),
				Busy: func() bool {
					m.modalRev.Track()
					m.settingsRev.Track()
					return m.appUpdate.phase == host.AppUpdateApplying
				},
			})
			back := ui.Box().Key("app-update-modal-backdrop").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(53), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 53)

			ui.Column().Key("app-update-modal-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(safeTop), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve),
				style.Align(style.Center), style.Justify(style.Center), style.Padding(12),
				style.ZIndex(54), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				card := ui.Column().Key("app-update-modal-card").Selectable().Style(modalWidthAttr, style.Padding(16), style.Gap(12)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_settings_updater_modal_title"))
				uikit.StyleFloatingPanel(card, p, 14, false)
				mask.BindPanel(card)
				card.Children(func() {
					ui.DynamicOn(func() struct {
						rev    uint64
						locale string
					} {
						m.modalRev.Track()
						m.settingsRev.Track()
						return struct {
							rev    uint64
							locale string
						}{m.appUpdate.rev, i18n.Active()}
					}, func(_ struct {
						rev    uint64
						locale string
					}) {
						snap := m.Snapshot()
						cfg := m.cfg().Updater

						// 顶栏：品牌图标 + 标题 + 版本徽标 + 关闭按钮
						ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
							ui.Image(uikit.IconBrand).Style(uikit.SizeAttr(22, 22), style.NoShrink(true))
							ui.Text(i18n.T("t_settings_updater_modal_title")).Style(
								style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))),
								style.TextColor(p.Text), style.Grow(1), style.SingleLine(true),
							)
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, snap.CurrentVersion)
							if snap.Phase != host.AppUpdateApplying {
								uikit.RenderIconButton(p, "app-upd-close", uikit.IconClose, i18n.T("t_common_close_esc"), false, func() {
									m.CloseUpdateModal()
								})
							}
						})

						// 状态概览条（简洁零啰嗦）
						hasNewer := snap.LatestVersion != "" && (snap.Phase == host.AppUpdateAvailable || snap.Phase == host.AppUpdateDownloading || snap.Phase == host.AppUpdateReady || snap.Phase == host.AppUpdateApplying)
						ui.Column().Style(
							style.Gap(6), style.Padding(10, 12), style.Radius(10),
							style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border),
						).Children(func() {
							if hasNewer {
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
									ui.Text(i18n.Tf("t_settings_updater_ver_compare", i18n.Args{
										"current": snap.CurrentVersion,
										"latest":  snap.LatestVersion,
									})).Style(
										style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))),
										style.FontFeatures("tnum"), style.TextColor(p.Text), style.Grow(1),
									)
									if snap.IsDelta && snap.TotalBytes > 0 && snap.FullSizeBytes > snap.TotalBytes {
										saved := int(((snap.FullSizeBytes - snap.TotalBytes) * 100) / snap.FullSizeBytes)
										uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_settings_updater_delta_badge", i18n.Args{"pct": saved}))
									} else if snap.TotalBytes > 0 {
										uikit.RenderBadge(p, p.Card, p.TextSecondary, formatByteSize(snap.TotalBytes))
									}
								})
							} else {
								statusTitle := i18n.T("t_settings_updater_latest_title")
								if snap.Phase == host.AppUpdateChecking {
									statusTitle = i18n.T("t_settings_updater_checking")
								} else if snap.Phase == host.AppUpdateError {
									statusTitle = i18n.T("t_settings_updater_check_failed")
								}
								ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
									if snap.Phase == host.AppUpdateChecking {
										uikit.RenderLoadingDots("upd-modal-chk-ld", p.Accent, 4)
									} else if snap.Phase == host.AppUpdateError {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
									} else {
										ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Success), style.NoShrink(true))
									}
									ui.Text(statusTitle).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1))
								})
							}

							// 阶段状态说明
							switch snap.Phase {
							case host.AppUpdateReady:
								ui.Text(i18n.T("t_settings_updater_status_ready")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Success))
							case host.AppUpdateAvailable:
								ui.Text(i18n.T("t_settings_updater_status_available")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
							case host.AppUpdateApplying:
								ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
									uikit.RenderLoadingDots("upd-modal-apply-ld", p.Accent, 4)
									ui.Text(i18n.T("t_settings_updater_status_applying")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Accent), style.Grow(1))
								})
							case host.AppUpdateDownloading:
								pct := min(100, max(0, snap.Percent))
								// 原生 GPU 进度条
								ui.Box().Style(style.Width(style.Fill), style.Height(6), style.Radius(99), style.Background(p.Border), style.Overflow(style.Clip)).Children(func() {
									ui.Box().Style(style.Width(style.Percent(float32(pct))), style.Height(style.Fill), style.Radius(99), style.Background(p.Accent))
								})
								metaParts := []string{fmt.Sprintf("%d%%", pct)}
								if snap.TotalBytes > 0 {
									metaParts = append(metaParts, formatByteSize(snap.DownloadedBytes)+" / "+formatByteSize(snap.TotalBytes))
								} else if snap.DownloadedBytes > 0 {
									metaParts = append(metaParts, formatByteSize(snap.DownloadedBytes))
								}
								if snap.SpeedBytesPerSec > 1024 {
									metaParts = append(metaParts, formatByteSize(int64(snap.SpeedBytesPerSec))+"/s")
								}
								ui.Text(strings.Join(metaParts, " · ")).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary))
							default:
								if !snap.CheckedAt.IsZero() {
									ui.Text(i18n.Tf("t_settings_updater_last_checked", i18n.Args{
										"time": m.formatDateTimeWithTZ(snap.CheckedAt),
									})).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
								}
							}

							if snap.RequiresElevation && hasNewer {
								ui.Text(i18n.T("t_settings_updater_uac_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.Warning))
							}
							if snap.Error != "" {
								ui.Text(snap.Error).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
							}
						})

						// 更新说明（仅有内容时显示）
						if hasNewer && snap.Notes != "" {
							ui.Column().Style(style.Gap(4)).Children(func() {
								ui.Text(i18n.T("t_settings_updater_notes_title")).Style(
									style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))),
									style.TextColor(p.TextSecondary),
								)
								notesSV := ui.ScrollView().Key("app-upd-notes-scroll").Style(
									style.Width(style.Fill), style.MaxHeight(maxNotesH),
									style.Padding(8, 10), style.Radius(8),
									style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border),
								)
								uikit.AttachResponsiveWheelScroll(notesSV, nil)
								notesSV.Children(func() {
									ui.Text(snap.Notes).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text))
								})
							})
						}

						// 后台自动下载偏好开关（紧凑单行）
						if snap.CanAutoUpdate {
							autoDL := cfg.EffectiveAutoDownload()
							ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
								ui.Text(i18n.T("t_settings_updater_auto_download")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Grow(1))
								autoDLSig := uikit.BindBool(&autoDL, func(v bool) {
									m.updateConfig(func(c *appcfg.Config) { c.Updater.SetAutoDownload(v) })
									m.saveConfigAsync()
									m.settingsRev.Bump()
									m.modalRev.Bump()
								})
								ui.Switch(autoDLSig, "").Key("upd-modal-auto-dl").Label(i18n.T("t_settings_updater_auto_download"))
							})
						}

						// 底部操作栏（全部带清晰文字标签）
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
							if hasNewer && snap.Phase != host.AppUpdateApplying {
								uikit.RenderPillButton(p, "upd-modal-skip", uikit.IconClose, i18n.T("t_settings_updater_skip_version"), false, func() {
									m.IgnoreVersion(snap.LatestVersion)
								})
							} else {
								uikit.RenderPillButton(p, "upd-modal-settings", uikit.IconSettings, i18n.T("t_settings_updater_open_settings"), false, func() {
									m.CloseUpdateModal()
									if m.host != nil {
										m.host.Navigate(host.ModuleSettings, "storage")
									}
								})
							}
							ui.Spacer()
							switch snap.Phase {
							case host.AppUpdateDownloading:
								uikit.RenderPillButton(p, "upd-modal-cancel", uikit.IconClose, i18n.T("t_settings_updater_cancel_download"), false, func() {
									m.CancelDownload()
								})
								uikit.RenderPillButton(p, "upd-modal-bg", uikit.IconCheck, i18n.T("t_settings_updater_later"), false, func() {
									m.CloseUpdateModal()
								})
							case host.AppUpdateReady:
								uikit.RenderPillButton(p, "upd-modal-later", uikit.IconClock, i18n.T("t_settings_updater_later"), false, func() {
									m.CloseUpdateModal()
								})
								uikit.RenderPrimaryAction(p, "upd-modal-restart", uikit.IconRefresh, i18n.T("t_settings_updater_restart_now"), func() {
									m.ApplyAndRestart()
								})
							case host.AppUpdateAvailable:
								uikit.RenderPillButton(p, "upd-modal-later", uikit.IconClock, i18n.T("t_settings_updater_later"), false, func() {
									m.CloseUpdateModal()
								})
								uikit.RenderPrimaryAction(p, "upd-modal-download", uikit.IconDownload, i18n.T("t_settings_updater_download_now"), func() {
									m.StartDownload()
								})
							case host.AppUpdateApplying:
								// 正在替换中不展示可重复点击按钮
							default:
								checkLbl := i18n.T("t_settings_updater_check_now")
								if snap.Phase == host.AppUpdateChecking {
									checkLbl = i18n.T("t_settings_updater_checking")
								}
								uikit.RenderPrimaryAction(p, "upd-modal-check", uikit.IconRefresh, checkLbl, func() {
									m.CheckNow(true)
								})
							}
						})
					})
				})
			})
		})
	})
}
