package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type cleanerPreviewKey struct {
	rev          uint64
	open         bool
	itemCnt      int
	estBytes     int64
	deleteMode   string
	needsAdmin   bool
	recycleWarns int
	conflictCnt  int
	locale       string
}

type cleanerResultKey struct {
	rev       uint64
	open      bool
	freed     int64
	recycled  int64
	cancelled bool
	deleted   int
	locked    int
	conflict  int
	errCnt    int
	locale    string
}

func (m *Module) renderPreviewModal(p uikit.Palette) {
	ui.Show(func() bool { m.modalRev.Track(); return m.ws.PreviewModal.Open }, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("cleaner.preview_modal", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("cln-prev-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(44)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 44)

			ui.Column().Key("cln-prev-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(45), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cln-prev-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(530, 48) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_cleaner_prev_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
						pm := &m.ws.PreviewModal
						prevKey := func() cleanerPreviewKey {
							m.modalRev.Track()
							return cleanerPreviewKey{
								rev:          m.modalRev.Peek(),
								open:         pm.Open,
								itemCnt:      len(pm.Items),
								estBytes:     pm.Preview.EstimatedBytes,
								deleteMode:   pm.Preview.DeleteMode,
								needsAdmin:   pm.Preview.NeedsAdmin,
								recycleWarns: len(pm.Preview.RecycleWarnings),
								conflictCnt:  len(pm.Preview.ConflictWarnings),
								locale:       i18n.Active(),
							}
						}

						// 头部（持久挂载，仅标题文字响应式更新）
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconBroom).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(func() string {
								m.modalRev.Track()
								return i18n.Tf("t_cleaner_prev_header", i18n.Args{
									"count": pm.Preview.SelectedCount,
									"size":  formatBytesClean(pm.Preview.EstimatedBytes),
								})
							}).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							uikit.RenderIconButton(p, "cln-prev-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								if !m.ws.Cleaning {
									pm.Open = false
									m.modalRev.Bump()
								}
							})
						})

						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							// 删除模式与告警摘要
							ui.DynamicOn(prevKey, func(_ cleanerPreviewKey) {
								modeTxt := i18n.T("t_cleaner_mode_recycle")
								if pm.Preview.DeleteMode == "permanent" {
									modeTxt = i18n.T("t_cleaner_mode_permanent")
								}
								ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
									uikit.RenderBadge(p, p.SurfaceSub, p.Text, modeTxt)
									if pm.Preview.NeedsAdmin {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_cleaner_prev_uac_hint"))
									}
								})

								for idx, rw := range pm.Preview.RecycleWarnings {
									ui.Row().Key(fmt.Sprintf("cln-rw-%d", idx)).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(7), s.Background(p.WarningSoft), s.Align(s.Center)).Children(func() {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
										ui.Text(i18n.Tf("t_cleaner_prev_recycle_warn", i18n.Args{
											"vol":    rw.VolumeRoot,
											"reason": rw.Reason,
										})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
									})
								}

								if len(pm.Preview.ConflictWarnings) > 0 {
									ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
										ui.Text(i18n.Tf("t_cleaner_prev_conflict_warn", i18n.Args{"procs": strings.Join(pm.Preview.ConflictWarnings, ", ")})).
											Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
									})
								}
							})

							// 待清理项列表（ScrollView 挂载在 DynamicOn 外部）
							ui.Column().Style(s.Width(s.Fill), s.MaxHeight(200)).Children(func() {
								ui.ScrollView().Key("cln-prev-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
									ui.Column().Style(s.Gap(4)).Children(func() {
										ui.DynamicOn(prevKey, func(_ cleanerPreviewKey) {
											for _, it := range pm.Items {
												ui.Row().Key("prev-it-"+it.Rule.ID).Style(s.Width(s.Fill), s.Padding(5, 8), s.Gap(8), s.Radius(6), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
													ui.Text(ruleDisplayTitle(it.Rule)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
													ui.Text(formatBytesClean(it.SizeBytes)).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.NoShrink(true))
												})
											}
										})
									})
								})
							})

							// 底部动作条（持久挂载）
							ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
								uikit.RenderPillButton(p, "cln-prev-cancel", nil, i18n.T("t_common_cancel"), false, func() {
									if !m.ws.Cleaning {
										pm.Open = false
										m.modalRev.Bump()
									}
								})
								uikit.RenderPrimaryAction(p, "cln-prev-confirm", uikit.IconCheck, i18n.T("t_cleaner_btn_confirm_clean"), func() {
									if !m.ws.Cleaning {
										m.ConfirmAndRunCleanAsync()
									}
								})
							})
						})
					})
				})
		})
	})
}

func (m *Module) renderResultModal(p uikit.Palette) {
	ui.Show(func() bool { m.modalRev.Track(); return m.ws.ResultModal.Open }, func() {
		ui.Overlay(func() {
			back := ui.Box().Key("cln-res-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(45)).Style(uikit.BackdropMotion)
			back.OnClick(m.modalRev.Action(func() {
				m.ws.ResultModal.Open = false
			}))

			ui.Column().Key("cln-res-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(46), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cln-res-panel").Selectable().Style(s.Width(func() float32 { return m.modalWidth(520, 48) }), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_cleaner_res_title"))
					uikit.StyleFloatingPanel(panel, p, 13, false)
					panel.Children(func() {
						rm := &m.ws.ResultModal
						// 头部（持久挂载，标题文字响应式更新）
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.SuccessSoft), s.BorderColor(p.Success.Alpha(0.30)), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Success), s.NoShrink(true))
							ui.Text(func() string {
								m.modalRev.Track()
								hdrText := i18n.Tf("t_cleaner_res_header", i18n.Args{"size": formatBytesClean(rm.Result.FreedBytes)})
								if rm.Result.FreedBytes == 0 && rm.Result.RecycledBytes > 0 {
									hdrText = i18n.Tf("t_cleaner_res_header_recycled", i18n.Args{"size": formatBytesClean(rm.Result.RecycledBytes)})
								}
								if rm.Result.Cancelled {
									hdrText = i18n.T("t_cleaner_result_cancelled")
								}
								return hdrText
							}).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							uikit.RenderIconButton(p, "cln-res-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								rm.Open = false
								m.modalRev.Bump()
							})
						})

						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							ui.DynamicOn(func() cleanerResultKey {
								m.modalRev.Track()
								return cleanerResultKey{
									rev:       m.modalRev.Peek(),
									open:      rm.Open,
									freed:     rm.Result.FreedBytes,
									recycled:  rm.Result.RecycledBytes,
									cancelled: rm.Result.Cancelled,
									deleted:   rm.Result.DeletedFiles,
									locked:    rm.Result.SkippedLocked,
									conflict:  rm.Result.SkippedConflict,
									errCnt:    len(rm.Result.Errors),
									locale:    i18n.Active(),
								}
							}, func(_ cleanerResultKey) {
								ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_cleaner_res_files", i18n.Args{"count": rm.Result.DeletedFiles}))
									if rm.Result.RecycledBytes > 0 {
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_cleaner_res_recycled", i18n.Args{"size": formatBytesClean(rm.Result.RecycledBytes)}))
									}
									if rm.Result.SkippedLocked > 0 {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_cleaner_res_locked", i18n.Args{"count": rm.Result.SkippedLocked}))
									}
									if rm.Result.SkippedConflict > 0 {
										uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_cleaner_res_conflict", i18n.Args{"count": rm.Result.SkippedConflict}))
									}
								})

								// 占用文件一键联动 L0 filelock 进程解锁弹窗
								if len(rm.Result.LockedPaths) > 0 && m.host != nil {
									ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
										ui.Text(i18n.T("t_cleaner_res_locked_hint")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
										maxShow := min(6, len(rm.Result.LockedPaths))
										for idx := 0; idx < maxShow; idx++ {
											lp := rm.Result.LockedPaths[idx]
											ui.Row().Key(fmt.Sprintf("cln-lp-%d", idx)).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
												ui.Text(lp).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
												uikit.RenderPillButton(p, fmt.Sprintf("cln-ul-%d", idx), uikit.IconKey, i18n.T("t_cleaner_btn_unlock_file"), false, func() {
													rm.Open = false
													m.modalRev.Bump()
													m.host.OpenFileLock(host.FileLockSpec{
														Path:      lp,
														Operation: i18n.T("t_nav_module_cleaner"),
													})
												})
											})
										}
									})
								}

								if len(rm.Result.Errors) > 0 {
									ui.Text(strings.Join(rm.Result.Errors[:min(4, len(rm.Result.Errors))], "\n")).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
								}
							})

							ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
								uikit.RenderPrimaryAction(p, "cln-res-ok", uikit.IconCheck, i18n.T("t_modals_action_close"), func() {
									rm.Open = false
									m.modalRev.Bump()
								})
							})
						})
					})
				})
		})
	})
}
