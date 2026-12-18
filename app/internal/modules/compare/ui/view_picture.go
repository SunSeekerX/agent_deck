package ui

import (
	"bytes"
	"context"
	"fmt"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderPictureSessionView(p uikit.Palette, tab *compareTab) {
	m.renderEndpointInputRow(p, tab, false, false)

	// Picture Compare Toolbar: Tolerance / Mismatch / Blend / Swipe + Zoom + Tolerance/Blend/Swipe controls + Rotate/Flip/Offset + Export PNG
	ui.Row().Style(
		s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.DynamicOn(func() string {
			m.contentRev.Track()
			r := tab.PictureRules
			return fmt.Sprintf("%s|%d|%.2f|%.2f|%v|%v|%d|%v|%d|%d",
				r.Mode, r.Tolerance, r.BlendRatio, r.SwipePosition, r.IgnoreAlpha, r.Checkerboard,
				tab.PicZoomPercent, tab.PicFocusDiffOnly, r.OffsetX, r.OffsetY)
		}, func(_ string) {
			for _, pm := range []struct {
				mode compare.PictureCompareMode
				key  string
			}{
				{compare.PicModeTolerance, "t_compare_pic_tolerance"},
				{compare.PicModeMismatch, "t_compare_pic_mismatch"},
				{compare.PicModeBlend, "t_compare_pic_blend"},
				{compare.PicModeSwipe, "t_compare_pic_swipe"},
			} {
				item := pm
				uikit.RenderToggleChip(p, "pm-"+string(item.mode), i18n.T(item.key), tab.PictureRules.Mode == item.mode, func() {
					tab.PictureRules.Mode = item.mode
					tab.recomputePictureDiff()
					m.contentRev.Bump()
				})
			}

			// Mode-specific parameter quick step controls
			switch tab.PictureRules.Mode {
			case compare.PicModeTolerance:
				for _, tv := range []int{0, 4, 12, 28, 64} {
					v := tv
					uikit.RenderToggleChip(p, fmt.Sprintf("ptol-%d", v), fmt.Sprintf("Δ≤%d", v), tab.PictureRules.Tolerance == v, func() {
						tab.PictureRules.Tolerance = v
						tab.recomputePictureDiff()
						m.contentRev.Bump()
					})
				}
			case compare.PicModeBlend:
				for _, bv := range []float32{0.0, 0.25, 0.5, 0.75, 1.0} {
					v := bv
					uikit.RenderToggleChip(p, fmt.Sprintf("pbl-%.2f", v), fmt.Sprintf("%d%%", int(v*100)), tab.PictureRules.BlendRatio == v, func() {
						tab.PictureRules.BlendRatio = v
						tab.recomputePictureDiff()
						m.contentRev.Bump()
					})
				}
			case compare.PicModeSwipe:
				for _, sv := range []float32{0.2, 0.35, 0.5, 0.65, 0.8} {
					v := sv
					uikit.RenderToggleChip(p, fmt.Sprintf("psw-%.2f", v), fmt.Sprintf("%d%%", int(v*100)), tab.PictureRules.SwipePosition == v, func() {
						tab.PictureRules.SwipePosition = v
						tab.recomputePictureDiff()
						m.contentRev.Bump()
					})
				}
				uikit.RenderToggleChip(p, "psw-vert-"+tab.ID, i18n.T("t_compare_pic_swipe_vert"), tab.PictureRules.SwipeVertical, func() {
					tab.PictureRules.SwipeVertical = !tab.PictureRules.SwipeVertical
					tab.recomputePictureDiff()
					m.contentRev.Bump()
				})
			}

			// Zoom presets
			for _, zp := range []int{50, 100, 200, 400} {
				v := zp
				uikit.RenderToggleChip(p, fmt.Sprintf("pzm-%d", v), fmt.Sprintf("%d%%", v), tab.PicZoomPercent == v, func() {
					tab.PicZoomPercent = v
					tab.applyPictureResult(tab.PictureResult)
					m.contentRev.Bump()
				})
			}

			uikit.RenderToggleChip(p, "p-focus-"+tab.ID, i18n.T("t_compare_pic_focus_diff"), tab.PicFocusDiffOnly, func() {
				tab.PicFocusDiffOnly = !tab.PicFocusDiffOnly
				m.contentRev.Bump()
			})
			uikit.RenderToggleChip(p, "p-alpha-"+tab.ID, i18n.T("t_compare_pic_ignore_alpha"), tab.PictureRules.IgnoreAlpha, func() {
				tab.PictureRules.IgnoreAlpha = !tab.PictureRules.IgnoreAlpha
				tab.recomputePictureDiff()
				m.contentRev.Bump()
			})
			uikit.RenderPillButton(p, "p-rot-"+tab.ID, uikit.IconRefresh, i18n.T("t_compare_pic_rotate_r"), false, func() {
				tab.PictureRules.RotateRight = (tab.PictureRules.RotateRight + 90) % 360
				tab.recomputePictureDiff()
				m.contentRev.Bump()
			})
			uikit.RenderPillButton(p, "p-flip-"+tab.ID, uikit.IconSwitch, i18n.T("t_compare_pic_flip_r"), false, func() {
				tab.PictureRules.FlipRightH = !tab.PictureRules.FlipRightH
				tab.recomputePictureDiff()
				m.contentRev.Bump()
			})
			uikit.RenderPillButton(p, "p-autoalign-"+tab.ID, uikit.IconCompare, i18n.T("t_compare_pic_auto_align"), false, func() {
				if tab.PictureResult == nil {
					return
				}
				dx, dy := compare.AutoAlignPictureOffset(tab.PictureResult.LeftImg, tab.PictureResult.RightImg, 16)
				tab.PictureRules.OffsetX = dx
				tab.PictureRules.OffsetY = dy
				tab.recomputePictureDiff()
				m.notifyToast(i18n.T("t_compare_pic_auto_align"), fmt.Sprintf("Offset (%d, %d)", dx, dy), "info")
				m.contentRev.Bump()
			})
			uikit.RenderPillButton(p, "p-exp-"+tab.ID, uikit.IconDownload, i18n.T("t_compare_pic_export_png"), false, func() {
				m.exportDiffPNGAsync(tab)
			})
		})
	})

	// GPU Image Viewport (3-Pane Side-by-Side or Focus Diff View) + Metrics Footer
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		return fmt.Sprintf("%v|%p|%p|%d|%v|%d|%d|%s|%s", tab.Loading, tab.PictureResult, tab.DiffBmp, tab.PicZoomPercent, tab.PicFocusDiffOnly, tab.PicProbeX, tab.PicProbeY, tab.LeftPath, tab.RightPath)
	}, func(_ string) {
		if tab.PictureResult == nil || tab.DiffBmp == nil {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, false, uikit.IconImage, nil)
			return
		}
		st := tab.PictureResult.Stats
		scale := float32(max(25, tab.PicZoomPercent)) / 100.0

		renderImgPane := func(key, title string, bmp *ui.Bitmap, w, h int) {
			card := ui.Column().Key(key).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(1), s.Radius(p.CardRadius), s.Overflow(s.Clip))
			card.Children(func() {
				ui.Row().Unselectable().Style(s.Height(26), s.Padding(0, 10), s.Align(s.Center), s.Background(p.SurfaceSub.Alpha(0.6)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
					ui.Text(title).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
					ui.Text(fmt.Sprintf("%d × %d", w, h)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted))
				})
				sv := ui.ScrollView().Key(key+"-sv").Style(s.Grow(1), s.MinHeight(0))
				uikit.AttachResponsiveWheelScroll(sv, nil)
				sv.Children(func() {
					ui.Column().Style(s.Padding(12, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						if bmp != nil {
							dw := max(float32(32), float32(w)*scale)
							dh := max(float32(32), float32(h)*scale)
							ui.Image(bmp).Style(s.Width(dw), s.Height(dh))
						}
					})
				})
			})
		}

		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Padding(8, 10), s.Gap(8)).Children(func() {
			if !tab.PicFocusDiffOnly {
				renderImgPane("pic-l-"+tab.ID, i18n.T("t_compare_side_left"), tab.LeftBmp, st.LeftWidth, st.LeftHeight)
			}
			renderImgPane("pic-d-"+tab.ID, i18n.T("t_compare_pic_diff_view"), tab.DiffBmp, st.CanvasWidth, st.CanvasHeight)
			if !tab.PicFocusDiffOnly {
				renderImgPane("pic-r-"+tab.ID, i18n.T("t_compare_side_right"), tab.RightBmp, st.RightWidth, st.RightHeight)
			}
		})

		// Metrics Footer Bar
		ui.Row().Selectable().Style(
			s.NoShrink(true), s.Padding(6, 12), s.Gap(12), s.Align(s.Center), s.Wrap(true),
			s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0),
		).Children(func() {
			uikit.RenderBadge(p, p.DangerSoft, p.Danger, fmt.Sprintf("Diff %.2f%% (%d px)", st.DiffPercent, st.DiffPixels))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("Within Tol: %d px", st.WithinTolerance))
			uikit.RenderBadge(p, p.SuccessSoft, p.Success, fmt.Sprintf("Exact: %d px", st.ExactMatch))
			psnrStr := fmt.Sprintf("PSNR: %.2f dB", st.PSNR)
			if st.PSNR >= 999 {
				psnrStr = "PSNR: ∞"
			}
			ui.Text(fmt.Sprintf("%s · MaxΔ: %d · Offset: (%d, %d)", psnrStr, st.MaxDelta, tab.PictureRules.OffsetX, tab.PictureRules.OffsetY)).
				Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.Grow(1))
			// Nudge Offset buttons
			uikit.RenderPillButton(p, "poff-x-"+tab.ID, nil, "X+1", false, func() {
				tab.PictureRules.OffsetX++
				tab.recomputePictureDiff()
				m.contentRev.Bump()
			})
			uikit.RenderPillButton(p, "poff-y-"+tab.ID, nil, "Y+1", false, func() {
				tab.PictureRules.OffsetY++
				tab.recomputePictureDiff()
				m.contentRev.Bump()
			})
			if tab.PictureRules.OffsetX != 0 || tab.PictureRules.OffsetY != 0 {
				uikit.RenderPillButton(p, "poff-rst-"+tab.ID, nil, "0,0", false, func() {
					tab.PictureRules.OffsetX = 0
					tab.PictureRules.OffsetY = 0
					tab.recomputePictureDiff()
					m.contentRev.Bump()
				})
			}

			// Pixel RGBA Probe strip (color swatches + channel delta)
			pr := tab.PicProbe
			if pr.HasLeft || pr.HasRight {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(fmt.Sprintf("(%d,%d)", pr.X, pr.Y)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted))
					if pr.HasLeft {
						ui.Box().Style(uikit.SizeAttr(12, 12), s.Radius(3), s.BorderWidth(1), s.BorderColor(p.Border),
							s.Background(s.RGBA(pr.Left.R, pr.Left.G, pr.Left.B, float32(pr.Left.A)/255.0)))
						ui.Text(fmt.Sprintf("L#%02X%02X%02X", pr.Left.R, pr.Left.G, pr.Left.B)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
					}
					if pr.HasRight {
						ui.Box().Style(uikit.SizeAttr(12, 12), s.Radius(3), s.BorderWidth(1), s.BorderColor(p.Border),
							s.Background(s.RGBA(pr.Right.R, pr.Right.G, pr.Right.B, float32(pr.Right.A)/255.0)))
						ui.Text(fmt.Sprintf("R#%02X%02X%02X", pr.Right.R, pr.Right.G, pr.Right.B)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
					}
					uikit.RenderBadge(p, p.SurfaceSub, p.Text, fmt.Sprintf("Δ%d", pr.Delta))
					uikit.RenderPillButton(p, "pprb-step-"+tab.ID, nil, "Probe+", false, func() {
						tab.PicProbeX = (tab.PicProbeX + max(1, st.CanvasWidth/10)) % max(1, st.CanvasWidth)
						tab.PicProbeY = (tab.PicProbeY + max(1, st.CanvasHeight/10)) % max(1, st.CanvasHeight)
						tab.PicProbe = compare.ProbePicturePixel(tab.PictureResult, tab.PicProbeX, tab.PicProbeY, tab.PictureRules)
						m.contentRev.Bump()
					})
				})
			}
		})
	})
}

func (m *Module) exportDiffPNGAsync(tab *compareTab) {
	if tab == nil || tab.PictureResult == nil || tab.PictureResult.DiffImg == nil || m.isDemo() {
		return
	}
	image := tab.PictureResult.DiffImg
	m.exportFile(func(ctx context.Context) error {
		pngBytes, err := compare.EncodeDiffPNG(image)
		if err != nil {
			return err
		}
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:             i18n.T("t_compare_pic_export_png"),
			DefaultPath:       "picture_diff.png",
			CreateDirectories: true,
		})
		if err != nil {
			return err
		}
		if dst == "" {
			return context.Canceled
		}
		return compare.SaveLocalFile(ctx, dst, bytes.NewReader(pngBytes), false)
	})
}
