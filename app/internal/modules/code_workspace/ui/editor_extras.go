package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const maxPreviewImageBytes = 20 << 20 // 20 MiB

func isRasterImagePath(p string) bool {
	return codews.IsRasterImageExt(p)
}

func isSVGPath(p string) bool {
	return strings.EqualFold(filepath.Ext(p), ".svg")
}

func (t *codeEditorTab) isRasterImageFile() bool {
	return t != nil && isRasterImagePath(t.Path)
}

func (t *codeEditorTab) isSVGFile() bool {
	return t != nil && isSVGPath(t.Path)
}

func (t *codeEditorTab) isCSVTableFile() bool {
	return t != nil && codews.IsTablePreviewExt(t.Path)
}

func (t *codeEditorTab) effectiveSVGMode() string {
	if t == nil {
		return "split"
	}
	switch t.SVGViewMode {
	case "source", "preview", "split":
		return t.SVGViewMode
	default:
		return "split"
	}
}

// isImageFile reports whether this tab should render the full-pane visual image/SVG preview.
func (t *codeEditorTab) isImageFile() bool {
	if t == nil {
		return false
	}
	if t.isRasterImageFile() {
		return true
	}
	return t.isSVGFile() && t.effectiveSVGMode() == "preview"
}

func (t *codeEditorTab) isSVGSplitActive() bool {
	return t != nil && t.isSVGFile() && t.effectiveSVGMode() == "split" && t.EditBuf != nil
}

func (t *codeEditorTab) isCSVTableActive() bool {
	return t != nil && t.isCSVTableFile() && !t.TableSourceMode && t.EditBuf != nil && !t.IsBinary && !t.TooLarge
}

// =============================================================================
// 1. Native GPU Image, Multi-Frame ICO/CUR & SVG Preview
// =============================================================================

func copyLoadedImageTabFields(dst, src *codeEditorTab) {
	dst.Loading = false
	dst.LoadErr = src.LoadErr
	dst.Size = src.Size
	dst.ModTime = src.ModTime
	dst.TooLarge = src.TooLarge
	dst.IsBinary = false
	dst.ImageSource = src.ImageSource
	dst.ImageFormat = src.ImageFormat
	dst.ImageWidth = src.ImageWidth
	dst.ImageHeight = src.ImageHeight
	dst.ImageZoom = src.ImageZoom
	dst.ImageFitMode = src.ImageFitMode
	dst.ImageIsCursor = src.ImageIsCursor
	dst.ImageFrames = src.ImageFrames
	dst.ImageDecodedFrame = src.ImageDecodedFrame
	dst.ImageSelectedFrame = src.ImageSelectedFrame
}

func applyRasterImageBytes(tab *codeEditorTab, raw []byte, size int64, modTime time.Time) {
	tab.Loading = false
	tab.LoadErr = ""
	tab.Size = size
	tab.ModTime = modTime
	tab.IsBinary = false
	tab.TooLarge = false
	tab.ImageSource = nil
	tab.ImageDecodedFrame = -1
	tab.ImageSelectedFrame = 0
	tab.ImageFitMode = true
	if tab.ImageZoom <= 0 {
		tab.ImageZoom = 1.0
	}
	prev, err := codews.DecodeImagePreview(tab.Path, raw)
	if err != nil {
		tab.LoadErr = err.Error()
		return
	}
	tab.ImageFormat = prev.Format
	tab.ImageWidth = prev.Width
	tab.ImageHeight = prev.Height
	tab.ImageIsCursor = prev.IsCursor
	tab.ImageFrames = prev.Frames
	if len(prev.Frames) > 0 {
		if decoded, derr := ui.DecodeImage(prev.Frames[0].PNGBytes); derr == nil {
			tab.ImageSource = decoded
			tab.ImageDecodedFrame = 0
		}
	}
}

func loadRasterImageTab(tab *codeEditorTab, filePath string) {
	info, err := os.Stat(filePath)
	if err != nil {
		tab.Loading = false
		tab.LoadErr = err.Error()
		return
	}
	tab.Size = info.Size()
	tab.ModTime = info.ModTime()
	if info.Size() > maxPreviewImageBytes {
		tab.Loading = false
		tab.TooLarge = true
		return
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		tab.Loading = false
		tab.LoadErr = err.Error()
		return
	}
	applyRasterImageBytes(tab, raw, info.Size(), info.ModTime())
}

func (m *Module) loadRemoteRasterImageTab(ctx context.Context, tab *codeEditorTab, uri string) {
	raw, mtime, err := m.readRemoteSSHRawBytes(ctx, uri, maxPreviewImageBytes)
	if err != nil {
		tab.Loading = false
		tab.LoadErr = err.Error()
		return
	}
	applyRasterImageBytes(tab, raw, int64(len(raw)), mtime)
}

func parseSVGPreviewBytes(raw []byte) (w, h float32, parsed *ui.SVG, unsupported []string, errMsg string) {
	if pw, ph, ok := codews.ParseSVGDimensions(raw); ok {
		w, h = pw, ph
	}
	svg, err := ui.ParseSVG(raw)
	if err != nil {
		return w, h, nil, nil, err.Error()
	}
	return w, h, svg, svg.Unsupported(), ""
}

type svgPreviewParseResult struct {
	ver         uint64
	w, h        float32
	svg         *ui.SVG
	unsupported []string
	errMsg      string
}

func (m *Module) scheduleSVGPreviewParse(tab *codeEditorTab) {
	if tab == nil || tab.EditBuf == nil || !tab.isSVGFile() {
		return
	}
	ver := tab.EditBuf.Version()
	if tab.cachedSVGValid && tab.cachedSVGVer == ver {
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		raw := []byte(tab.EditBuf.String())
		w, h, parsed, unsup, errMsg := parseSVGPreviewBytes(raw)
		tab.SVGWidth = w
		tab.SVGHeight = h
		tab.cachedSVG = parsed
		tab.SVGUnsupported = unsup
		tab.cachedSVGErr = errMsg
		tab.cachedSVGVer = ver
		tab.svgQueuedVer = ver
		tab.cachedSVGValid = true
		tab.svgRenderRev++
		return
	}
	runners := tab.ensurePreviewRunners()
	if tab.svgQueuedVer == ver && (tab.svgParseTimer != nil || runners.svg.Running()) {
		return
	}
	tab.svgQueuedVer = ver
	if tab.svgParseTimer != nil {
		tab.svgParseTimer.Stop()
	}
	delay := 90 * time.Millisecond
	if tab.EditBuf.Len() >= 256*1024 {
		delay = 280 * time.Millisecond
	}
	buf, gen := tab.EditBuf, tab.LoadGen
	tab.svgParseTimer = time.AfterFunc(delay, func() {
		m.updateUI(func() {
			if tab.LoadGen != gen || tab.EditBuf != buf || tab.svgQueuedVer != ver {
				uikit.MarkScopedUpdate()
				return
			}
			tab.svgParseTimer = nil
			curVer := buf.Version()
			if tab.cachedSVGValid && tab.cachedSVGVer == curVer {
				uikit.MarkScopedUpdate()
				return
			}
			textSnap := buf.Snapshot()
			uistore.RunLatest(&tab.ensurePreviewRunners().svg, context.Background(), m.updateUI,
				func(ctx context.Context) svgPreviewParseResult {
					if ctx.Err() != nil {
						return svgPreviewParseResult{}
					}
					w, h, parsed, unsup, errMsg := parseSVGPreviewBytes([]byte(textSnap.String()))
					return svgPreviewParseResult{ver: curVer, w: w, h: h, svg: parsed, unsupported: unsup, errMsg: errMsg}
				},
				func(out svgPreviewParseResult) {
					if tab.LoadGen != gen || tab.EditBuf != buf || buf.Version() != out.ver {
						uikit.MarkScopedUpdate()
						return
					}
					tab.SVGWidth = out.w
					tab.SVGHeight = out.h
					tab.cachedSVG = out.svg
					tab.SVGUnsupported = out.unsupported
					tab.cachedSVGErr = out.errMsg
					tab.cachedSVGVer = out.ver
					tab.cachedSVGValid = true
					tab.svgRenderRev++
					m.editorRev.Bump()
				},
			)
			uikit.MarkScopedUpdate()
		})
	})
}

func (m *Module) ensureTabImageDecoded(tab *codeEditorTab) (img ui.ImageSource, svg *ui.SVG, errMsg string) {
	if tab == nil {
		return nil, nil, ""
	}
	if tab.isSVGFile() {
		if tab.EditBuf != nil {
			ver := tab.EditBuf.Version()
			if !tab.cachedSVGValid || tab.cachedSVGVer != ver {
				m.scheduleSVGPreviewParse(tab)
			}
			return nil, tab.cachedSVG, tab.cachedSVGErr
		}
		return nil, nil, ""
	}
	if len(tab.ImageFrames) > 0 {
		idx := tab.ImageSelectedFrame
		if idx < 0 || idx >= len(tab.ImageFrames) {
			idx = 0
			tab.ImageSelectedFrame = 0
		}
		if tab.ImageSource != nil && tab.ImageDecodedFrame == idx {
			return tab.ImageSource, nil, ""
		}
		decoded, err := ui.DecodeImage(tab.ImageFrames[idx].PNGBytes)
		if err != nil {
			return nil, nil, err.Error()
		}
		// 仅保留当前激活帧纹理引用，切换尺寸帧时释放旧帧纹理，杜绝多帧图标纹理累积驻留。
		tab.ImageSource = decoded
		tab.ImageDecodedFrame = idx
		return decoded, nil, ""
	}
	return tab.ImageSource, nil, ""
}

func imageScaleBounds(natW, natH float32) (minScale, maxScale float32) {
	major := max(float32(1), max(natW, natH))
	minScale = min(float32(1), float32(16)/major)
	maxScale = min(float32(8.0), float32(16384)/major)
	if maxScale < minScale {
		maxScale = minScale
	}
	return minScale, maxScale
}

func stepImageZoom(curScale, natW, natH float32, zoomIn bool) float32 {
	minScale, maxScale := imageScaleBounds(natW, natH)
	var next float32
	if zoomIn {
		if curScale < 0.5 {
			next = curScale * 1.25
		} else {
			next = curScale + 0.25
		}
	} else {
		if curScale <= 0.5 {
			next = curScale * 0.8
		} else {
			next = curScale - 0.25
		}
	}
	return min(maxScale, max(minScale, next))
}

// computeImageDisplayDims computes aspect-ratio-preserving rendered dimensions and effective zoom factor
// from natural image size and measured viewport size (uniformly clamping scale so W:H never distorts).
func computeImageDisplayDims(natW, natH, viewW, viewH, zoom float32, fitMode, inSplit bool) (w, h, effScale float32) {
	if natW <= 0 || natH <= 0 {
		natW, natH = 256, 256
	}
	if zoom <= 0 {
		zoom = 1.0
	}
	const chromePad = float32(76) // 24*2 outer padding + 14*2 frame padding
	availW := viewW - chromePad
	availH := viewH - chromePad
	if viewW <= 0 || viewH <= 0 {
		fallback := float32(460)
		if inSplit {
			fallback = 340
		}
		availW, availH = fallback, fallback
	}

	availW, availH = max(1, availW), max(1, availH)
	scale := zoom
	if fitMode {
		if natW > availW || natH > availH {
			scale = min(availW/natW, availH/natH)
		} else if natW < 64 && natH < 64 {
			scale = min(float32(4.0), min(128.0/max(natW, natH), min(availW/natW, availH/natH)))
		} else {
			scale = 1.0
		}
	}

	minScale, maxScale := imageScaleBounds(natW, natH)
	scale = min(maxScale, max(minScale, scale))
	return natW * scale, natH * scale, scale
}

func paintTransparencyCheckerboard(pt *ui.Painter, r ui.Rect, dark bool) {
	c1 := style.Hex("#F3F4F6")
	c2 := style.Hex("#E2E6EE")
	if dark {
		c1 = style.Hex("#1E2430")
		c2 = style.Hex("#283040")
	}
	pt.Fill(r, c1, 8)
	const tile = float32(12)
	for y := r.Y; y < r.Y+r.H; y += tile {
		rowIdx := int((y - r.Y) / tile)
		h := min(tile, r.Y+r.H-y)
		for x := r.X; x < r.X+r.W; x += tile {
			colIdx := int((x - r.X) / tile)
			if (rowIdx+colIdx)%2 == 0 {
				continue
			}
			w := min(tile, r.X+r.W-x)
			pt.Fill(ui.Rect{X: x, Y: y, W: w, H: h}, c2, 0)
		}
	}
}

func (m *Module) renderImageFilePreview(p uikit.Palette, tab *codeEditorTab) {
	if tab != nil && tab.isSVGFile() {
		ui.DynamicOn(func() uint64 {
			m.editorRev.Track()
			return tab.svgRenderRev
		}, func(_ uint64) {
			m.renderVisualImagePane(p, tab, false)
		})
		return
	}
	m.renderVisualImagePane(p, tab, false)
}

func (m *Module) renderVisualImagePane(p uikit.Palette, tab *codeEditorTab, inSplit bool) {
	if tab == nil {
		return
	}
	if tab.ImageZoom <= 0 {
		tab.ImageZoom = 1.0
	}
	bgMode := tab.ImageBgMode
	if bgMode == "" {
		bgMode = "checker"
	}
	imgSrc, svgSrc, decErr := m.ensureTabImageDecoded(tab)

	dispW, dispH := float32(tab.ImageWidth), float32(tab.ImageHeight)
	var curFrame *codews.PreviewImageFrame
	if len(tab.ImageFrames) > 0 {
		idx := tab.ImageSelectedFrame
		if idx < 0 || idx >= len(tab.ImageFrames) {
			idx = 0
		}
		curFrame = &tab.ImageFrames[idx]
		dispW, dispH = float32(curFrame.Width), float32(curFrame.Height)
	} else if tab.isSVGFile() && tab.SVGWidth > 0 && tab.SVGHeight > 0 {
		dispW, dispH = tab.SVGWidth, tab.SVGHeight
	}
	if dispW <= 0 || dispH <= 0 {
		dispW, dispH = 256, 256
	}

	vpSizeSig := ui.NewSignal(ui.Size{})
	dimsMemo := ui.NewMemo(func() [3]float32 {
		m.editorRev.Track()
		sz := vpSizeSig.Get()
		w, h, sc := computeImageDisplayDims(dispW, dispH, sz.Width, sz.Height, tab.ImageZoom, tab.ImageFitMode, inSplit)
		return [3]float32{w, h, sc}
	})

	ui.Column().Key("cws-img-prev-"+tab.Path).Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0), style.Width(style.Fill), style.Background(p.Canvas)).Children(func() {
		// Compact zoom, background board & metadata toolbar
		ui.Row().Unselectable().Style(style.MinHeight(30), style.NoShrink(true), style.Padding(3, 10), style.Gap(5), style.Align(style.Center), style.Wrap(true), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			fmtLabel := tab.ImageFormat
			if tab.isSVGFile() {
				fmtLabel = "SVG"
			}
			if fmtLabel != "" {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmtLabel)
			}
			if dispW > 0 && dispH > 0 {
				uikit.RenderBadge(p, p.Card, p.TextSecondary, fmt.Sprintf("%d × %d px", int(dispW+0.5), int(dispH+0.5)))
			}
			if curFrame != nil && curFrame.BitsPerPixel > 0 {
				uikit.RenderBadge(p, p.Card, p.TextMuted, fmt.Sprintf("%dbpp", curFrame.BitsPerPixel))
			}
			if curFrame != nil && tab.ImageIsCursor {
				uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.Tf("t_codews_preview_hotspot_fmt", i18n.Args{"x": curFrame.HotspotX, "y": curFrame.HotspotY}))
			}
			if tab.Size > 0 {
				uikit.RenderBadge(p, p.Card, p.TextMuted, uikit.FormatBytes(tab.Size))
			}
			ui.Spacer()
			for _, bm := range []struct {
				id, lblKey string
			}{
				{"checker", "t_codews_preview_bg_checker"},
				{"light", "t_codews_preview_bg_light"},
				{"dark", "t_codews_preview_bg_dark"},
			} {
				bID := bm.id
				uikit.RenderToggleChip(p, "cws-img-bg-"+bID, i18n.T(bm.lblKey), bgMode == bID, func() {
					tab.ImageBgMode = bID
					m.editorRev.Bump()
				})
			}
			uikit.RenderToggleChip(p, "cws-img-fit", i18n.T("t_codews_preview_zoom_fit"), tab.ImageFitMode, func() {
				tab.ImageFitMode = !tab.ImageFitMode
				if !tab.ImageFitMode {
					tab.ImageZoom = 1.0
				}
				m.editorRev.Bump()
			})
			uikit.RenderPillButton(p, "cws-img-zout", nil, "-", false, func() {
				curScale := dimsMemo.Peek()[2]
				tab.ImageFitMode = false
				tab.ImageZoom = stepImageZoom(curScale, dispW, dispH, false)
				m.editorRev.Bump()
			})
			z100Btn := ui.ButtonBase().Key("cws-img-z100").Style(
				style.Height(24), style.Padding(0, 8), style.Radius(6),
				style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
				style.Hover(style.Background(p.CardHover)), uikit.ControlMotion,
			).Label("100%")
			z100Btn.Children(func() {
				ui.Text(func() string {
					sc := dimsMemo.Get()[2]
					return fmt.Sprintf("%d%%", max(1, int(sc*100+0.5)))
				}).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
			})
			z100Btn.OnClick(uikit.Action(func() {
				tab.ImageFitMode = false
				tab.ImageZoom = 1.0
				m.editorRev.Bump()
			}))
			uikit.RenderPillButton(p, "cws-img-zin", nil, "+", false, func() {
				curScale := dimsMemo.Peek()[2]
				tab.ImageFitMode = false
				tab.ImageZoom = stepImageZoom(curScale, dispW, dispH, true)
				m.editorRev.Bump()
			})
		})

		// Multi-frame selector strip for .ico / .cur containers with multiple resolutions
		if len(tab.ImageFrames) > 1 {
			ui.Row().Key("cws-ico-frames").Unselectable().Style(style.Padding(4, 10), style.Gap(5), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0), style.NoShrink(true)).Children(func() {
				ui.Text(fmt.Sprintf("%s (%d)", i18n.T("t_codews_preview_ico_frames"), len(tab.ImageFrames))).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
				for i, fr := range tab.ImageFrames {
					idx := i
					lbl := fmt.Sprintf("%d×%d", fr.Width, fr.Height)
					if fr.Format != "" {
						lbl += " " + fr.Format
					}
					uikit.RenderToggleChip(p, fmt.Sprintf("cws-ico-fr-%d", idx), lbl, tab.ImageSelectedFrame == idx, func() {
						tab.ImageSelectedFrame = idx
						m.editorRev.Bump()
					})
				}
			})
		}

		if tab.isSVGFile() && len(tab.SVGUnsupported) > 0 && decErr == "" {
			ui.Row().Key("cws-svg-warn").Unselectable().Style(style.Padding(4, 10), style.Gap(6), style.Align(style.Center), style.Background(p.WarningSoft), style.BorderColor(p.Warning.Alpha(0.35)), style.BorderWidth(0, 0, 1, 0), style.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Warning), style.NoShrink(true))
				ui.Text(fmt.Sprintf("%s (%s)", i18n.T("t_codews_preview_svg_unsupported"), strings.Join(tab.SVGUnsupported, ", "))).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Warning), style.Grow(1), style.SingleLine(true))
			})
		}

		if decErr != "" {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(8)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(22, 22), style.TextColor(p.Warning))
				ui.Text(decErr).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
				if tab.isSVGFile() && !inSplit {
					uikit.RenderPillButton(p, "cws-svg-err-src", uikit.IconCode, i18n.T("t_codews_preview_svg_open_source"), false, func() {
						tab.SVGViewMode = "source"
						m.editorRev.Bump()
					})
				}
			})
			return
		}

		viewport := ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
		vpSize := viewport.Size()
		ui.Effect(func() {
			sz := vpSize.Get()
			if sz != vpSizeSig.Peek() {
				vpSizeSig.Set(sz)
			}
		})
		viewport.Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MinHeight(240), style.Padding(24), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				frameAttrs := []style.Attr{
					style.Padding(14), style.Radius(10), style.Overflow(style.Clip),
					style.BorderWidth(1), style.BorderColor(p.Border),
					style.Align(style.Center), style.Justify(style.Center),
				}
				switch bgMode {
				case "light":
					frameAttrs = append(frameAttrs, style.Background(style.Hex("#F8FAFC")))
				case "dark":
					frameAttrs = append(frameAttrs, style.Background(style.Hex("#111622")))
				}
				frame := ui.Box().Style(frameAttrs...)
				if bgMode == "checker" {
					isDark := p.Dark
					frame.Draw(func(pt *ui.Painter, r ui.Rect) {
						paintTransparencyCheckerboard(pt, r, isDark)
					})
				}
				frame.Children(func() {
					imgW := style.Width(func() float32 { return dimsMemo.Get()[0] })
					imgH := style.Height(func() float32 { return dimsMemo.Get()[1] })
					if svgSrc != nil {
						uikit.Image(svgSrc).Style(imgW, imgH)
					} else if imgSrc != nil {
						uikit.Image(imgSrc).Style(imgW, imgH)
					} else if tab.isSVGFile() {
						ui.Text(i18n.T("t_common_loading")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
					} else {
						ui.Text(i18n.T("t_codews_file_binary")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
					}
				})
			})
		})
	})
}

// =============================================================================
// 2. Git HEAD Gutter DiffBase Loader (Gutter Bars + Alt+F5 + Ctrl+Alt+Z)
// =============================================================================

func (m *Module) loadTabGitHeadDiffBaseAsync(tab *codeEditorTab) {
	if tab == nil || tab.State == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.isRasterImageFile() {
		return
	}
	if tab.GitHeadLoading || m.isDemo() {
		return
	}
	var rootPath string
	for _, f := range m.codeWS.Data.Folders {
		if (tab.FolderID != "" && f.ID == tab.FolderID) || isPathWithinRoot(tab.Path, f.Path) {
			rootPath = f.Path
			break
		}
	}
	if rootPath == "" {
		return
	}
	gitRoot := m.effectiveGitRootForPath(rootPath, tab.Path)
	if gitRoot == "" {
		return
	}
	rel, err := filepath.Rel(gitRoot, tab.Path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return
	}
	relSlash := filepath.ToSlash(rel)
	tab.GitHeadLoading = true
	tab.GitHeadGen++
	loadGen := tab.LoadGen
	headGen := tab.GitHeadGen

	applyHead := func(headText string, ok bool) {
		tab.GitHeadLoading = false
		if tab.LoadGen != loadGen || tab.GitHeadGen != headGen || tab.State == nil {
			return
		}
		tab.GitHeadLoaded = true
		if ok {
			headBuf := editor.NewBuffer(headText)
			tab.GitHeadBuf = headBuf
			tab.State.DiffBase = headBuf
			if tab.SecondaryState != nil {
				tab.SecondaryState.DiffBase = headBuf
			}
		} else {
			tab.GitHeadBuf = nil
			tab.State.DiffBase = tab.OrigBuf
			if tab.SecondaryState != nil {
				tab.SecondaryState.DiffBase = tab.OrigBuf
			}
		}
		m.syncTearOutWindowForTab(tab)
		m.editorRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		// In headless/sync mode, only spawn git when a real .git marker exists at or above gitRoot.
		hasGit := false
		cur := gitRoot
		for i := 0; i < 6 && cur != "" && cur != filepath.Dir(cur); i++ {
			if _, serr := os.Stat(filepath.Join(cur, ".git")); serr == nil {
				hasGit = true
				break
			}
			cur = filepath.Dir(cur)
		}
		if !hasGit {
			tab.GitHeadLoading = false
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		headText, ok := gitops.ReadHeadFile(ctx, gitRoot, relSlash)
		cancel()
		applyHead(headText, ok)
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		headText, ok := gitops.ReadHeadFile(ctx, gitRoot, relSlash)
		cancel()
		m.updateUI(func() {
			applyHead(headText, ok)
		})
	}()
}

// refreshOpenTabsGitHeadDiffBase invalidates and reloads Git HEAD gutter DiffBase buffers
// for all open tabs belonging to repoDir (or all open tabs when repoDir is empty).
func (m *Module) refreshOpenTabsGitHeadDiffBase(repoDir string) {
	if m.isDemo() {
		return
	}
	cleanRepo := filepath.Clean(strings.TrimSpace(repoDir))
	for _, tab := range m.codeWS.Tabs {
		if tab == nil || tab.State == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.isRasterImageFile() {
			continue
		}
		if cleanRepo != "" && !equalPath(tab.Path, cleanRepo) && !isPathWithinRoot(tab.Path, cleanRepo) {
			continue
		}
		tab.GitHeadLoaded = false
		tab.GitHeadLoading = false
		m.loadTabGitHeadDiffBaseAsync(tab)
	}
}

// =============================================================================
// 3. Document Formatting (Shift+Alt+F) & Status Bar Actions
// =============================================================================

// FormatActiveCodeTab formats the currently active source tab (Shift+Alt+F).
func (m *Module) FormatActiveCodeTab() {
	m.FormatCodeTab(m.focusedCodeTab())
}

// FormatCodeTab formats the explicitly specified editor tab (used by main pane, context menus, and tear-out windows).
func (m *Module) FormatCodeTab(tab *codeEditorTab) {
	if tab == nil || tab.EditBuf == nil || tab.IsBinary || tab.TooLarge || tab.isRasterImageFile() {
		return
	}
	if tab.ReadOnly || tab.TruncatedPreview {
		m.toast(i18n.T("t_codews_readonly_toast_title"), tab.Name, "warning")
		return
	}
	orig := tab.EditBuf.String()
	tabPath := tab.Path
	tabName := tab.Name
	query := m.captureLSPQuery(tab)
	tabSize := 4
	insertSpaces := true
	if tab.State != nil {
		if tab.State.TabSize > 0 {
			tabSize = tab.State.TabSize
		}
		if tab.State.Indent == editor.IndentTabs {
			insertSpaces = false
		}
	}
	langID := m.tabLSPLanguageID(tab)
	wsRoot := m.workspaceFolderRootForPath(tabPath)

	applyFormatted := func(formatted, tool string, changed bool, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_format_err_title"), err.Error(), "error")
			return
		}
		if !changed || !query.current(m) || !writableLSPTab(tab) {
			if !changed {
				m.toast(i18n.T("t_codews_format_already_clean"), tabName, "info")
			}
			return
		}
		tab.EditBuf.Edit(editor.Edit{Start: 0, End: len(orig), Text: formatted})
		tab.Preview = false
		tab.invalidateCachedText()
		m.syncTearOutWindowForTab(tab)
		m.editorRev.Bump()
		m.toast(i18n.Tf("t_codews_format_done_toast", i18n.Args{"tool": tool}), tabName, "success")
		m.trackFeature(telemetry.CategoryShortcut, "workspace.editor.format", "workspace", nil)
	}

	runFormat := func() (string, string, bool, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if formatted, tool, ok := m.tryFormatViaLSPWithOpts(ctx, tabPath, wsRoot, langID, orig, query, tabSize, insertSpaces); ok {
			return formatted, tool, formatted != orig, nil
		}
		return codews.FormatDocumentContent(ctx, tabPath, orig)
	}

	if !m.shouldRunWorkspaceIOAsync() {
		out, tool, changed, err := runFormat()
		applyFormatted(out, tool, changed, err)
		return
	}

	go func() {
		out, tool, changed, err := runFormat()
		m.updateUI(func() {
			if !m.quitting {
				applyFormatted(out, tool, changed, err)
			}
		})
	}()
}

func (m *Module) effectiveAutoSaveMode() string {
	switch strings.ToLower(strings.TrimSpace(m.codeWS.Data.AutoSaveMode)) {
	case "onfocuschange":
		return "onFocusChange"
	case "afterdelay":
		return "afterDelay"
	default:
		return "off"
	}
}

func (m *Module) SetAutoSaveMode(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "onfocuschange":
		m.codeWS.Data.AutoSaveMode = "onFocusChange"
		m.cancelAllAutoSaveTimers()
	case "afterdelay":
		m.codeWS.Data.AutoSaveMode = "afterDelay"
	default:
		m.codeWS.Data.AutoSaveMode = "off"
		m.cancelAllAutoSaveTimers()
	}
	val := m.codeWS.Data.AutoSaveMode
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.AutoSaveMode = val })
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) convertTabLineEnding(tab *codeEditorTab, target string) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	if strings.EqualFold(target, "CRLF") {
		target = "CRLF"
	} else {
		target = "LF"
	}
	if tab.DiskLineEnding == "" {
		if tab.LineEnding != "" {
			tab.DiskLineEnding = tab.LineEnding
		} else {
			tab.DiskLineEnding = "LF"
		}
	}
	tab.LineEnding = target
	tab.UserOverrodeEOL = true
	if target == "CRLF" {
		tab.EditBuf.SetLineEnding("\r\n")
	} else {
		tab.EditBuf.SetLineEnding("\n")
	}
	tab.invalidateCachedText()
	m.syncTickNeedFlags()
	m.scheduleAutoSaveAfterDelay(tab)
	m.scheduleCodeWorkspaceSaveDebounced(1500 * time.Millisecond)
	m.editorRev.Bump()
}

func (m *Module) setTabLanguageOverride(tab *codeEditorTab, langName string) {
	if tab == nil || tab.EditBuf == nil {
		return
	}
	tab.CustomLangName = langName
	var lang *editor.Language
	if langName == "" || langName == "Auto" {
		tab.CustomLangName = ""
		lang = resolveEditorLanguage(tab.Name, tab.EditBuf.String())
	} else if langName != "Plain Text" {
		lang = editor.LanguageFor(langName)
		if lang == nil {
			lang = resolveEditorLanguage("file."+strings.ToLower(langName), "")
		}
	}
	tab.EditBuf.SetLanguage(lang)
	if tab.OrigBuf != nil {
		tab.OrigBuf.SetLanguage(lang)
	}
	m.scheduleTabDiagnostics(tab)
	m.editorRev.Bump()
}

func editorTabLanguageDisplayName(tab *codeEditorTab) string {
	if tab == nil {
		return "Plain Text"
	}
	if tab.CustomLangName != "" {
		return tab.CustomLangName
	}
	if tab.EditBuf != nil {
		if lang := resolveEditorLanguage(tab.Name, ""); lang != nil && lang.Name != "" {
			return lang.Name
		}
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(tab.Name)), ".")
	if ext != "" {
		return strings.ToUpper(ext)
	}
	return "Plain Text"
}

func editorTabIndentLabel(tab *codeEditorTab) string {
	if tab == nil || tab.State == nil {
		return "Spaces: 4"
	}
	sz := tab.State.TabSize
	if sz <= 0 {
		sz = 4
	}
	if tab.State.Indent == editor.IndentTabs {
		return fmt.Sprintf("Tabs: %d", sz)
	}
	return fmt.Sprintf("Spaces: %d", sz)
}

var quickSwitchLanguages = []string{
	"Auto", "Plain Text", "Go", "TypeScript", "JavaScript", "Python", "Rust",
	"JSON", "YAML", "TOML", "Markdown", "HTML", "CSS", "Shell", "SQL", "Dockerfile",
}

type editorLiveSnap struct {
	bufVer   uint64
	line     int
	col      int
	selChars int
	selLines int
}

func computeEditorLiveSnap(tab *codeEditorTab) editorLiveSnap {
	if tab == nil || tab.State == nil {
		return editorLiveSnap{}
	}
	pos := tab.State.CursorPos()
	sel := tab.State.Selection()
	var ver uint64
	if tab.EditBuf != nil {
		ver = tab.EditBuf.Version()
	}
	selChars, selLines := 0, 0
	s0, s1 := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
	if s1 > s0 && tab.EditBuf != nil {
		// Read selection text only when bounded so huge select-all doesn't allocate heavily on every cursor blink.
		if s1-s0 <= 64*1024 {
			st := tab.State.SelectedText()
			selChars = utf8.RuneCountInString(st)
			selLines = strings.Count(st, "\n") + 1
		} else {
			selChars = s1 - s0
			p0, p1 := tab.EditBuf.Pos(s0), tab.EditBuf.Pos(s1)
			selLines = max(1, p1.Line-p0.Line+1)
		}
	}
	return editorLiveSnap{
		bufVer:   ver,
		line:     pos.Line,
		col:      pos.Col,
		selChars: selChars,
		selLines: selLines,
	}
}

func renderStatusBarItemBtn(p uikit.Palette, key, label string, accent bool, onClick func()) ui.Element {
	fg := p.TextMuted
	if accent {
		fg = p.Accent
	}
	btn := ui.ButtonBase().Key(key).Style(
		style.Height(20), style.Padding(0, 6), style.Radius(4),
		style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Hover(style.Background(p.CardHover)),
	).Label(label)
	btn.Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(fg), style.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// renderEditorStatusBar renders the VS Code-style interactive bottom status bar for the active code editor.
func (m *Module) renderEditorStatusBar(p uikit.Palette, tab *codeEditorTab, liveSnapSig *ui.Signal[editorLiveSnap]) {
	ui.Row().Unselectable().Style(
		style.Height(24), style.NoShrink(true), style.Padding(0, 8), style.Gap(6),
		style.Background(p.StatusBar), style.BorderColor(p.Divider), style.BorderWidth(1, 0, 0, 0),
		style.Align(style.Center),
	).Children(func() {
		// 1. Clickable Ln/Col (opens Go To Line) + Selection count
		lnBtn := ui.ButtonBase().Key("cws-sb-pos").Style(
			style.Height(20), style.Padding(0, 6), style.Radius(4),
			style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
			style.Hover(style.Background(p.CardHover)),
		).Label(i18n.T("t_codews_sb_goto_line"))
		lnBtn.Children(func() {
			ui.Text(func() string {
				snap := liveSnapSig.Get()
				base := i18n.Tf("t_agents_raw_cursor_pos", i18n.Args{"line": snap.line + 1, "col": snap.col + 1})
				if snap.selChars > 0 {
					if snap.selLines > 1 {
						return base + "  " + i18n.Tf("t_codews_sb_sel_lines", i18n.Args{"chars": snap.selChars, "lines": snap.selLines})
					}
					return base + "  " + i18n.Tf("t_codews_sb_sel_chars", i18n.Args{"chars": snap.selChars})
				}
				return base
			}).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
		})
		lnBtn.OnClick(uikit.Action(func() {
			if tab != nil && tab.State != nil {
				if tab.EditorHandle.Valid() {
					tab.EditorHandle.Focus()
				}
				tab.State.Run(editor.GoToLine)
			}
		}))

		ui.Show(func() bool {
			m.editorRev.Track()
			return tab.modified()
		}, func() {
			ui.Text(i18n.T("t_agents_raw_modified")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.NoShrink(true))
		})

		// Git Gutter Hunk jump/revert when HEAD diff base is active
		ui.Show(func() bool {
			m.editorRev.Track()
			return tab != nil && tab.GitHeadBuf != nil
		}, func() {
			hunkBtn := renderStatusBarItemBtn(p, "cws-sb-hunks", i18n.T("t_codews_sb_git_hunks"), false, nil)
			hunkBtn.Menu(func(menu *ui.Menu) {
				menu.Item(i18n.T("t_codews_sb_hunk_next")).OnClick(uikit.Action(func() {
					if tab.State != nil {
						tab.State.Run(editor.NextHunk)
					}
				}))
				menu.Item(i18n.T("t_codews_sb_hunk_prev")).OnClick(uikit.Action(func() {
					if tab.State != nil {
						tab.State.Run(editor.PreviousHunk)
					}
				}))
				menu.Separator()
				menu.Item(i18n.T("t_codews_sb_hunk_revert")).Danger().OnClick(uikit.Action(func() {
					if tab.State != nil {
						tab.State.Run(editor.RevertHunk)
					}
				}))
				menu.Item(i18n.T("t_git_blame_open")).OnClick(uikit.Action(func() {
					m.OpenFileGitHistoryModal(tab.Path, true)
				}))
				menu.Item(i18n.T("t_git_timeline_open")).OnClick(uikit.Action(func() {
					m.OpenFileGitHistoryModal(tab.Path, false)
				}))
			})
		})

		// Problems & Bookmarks live badges + Vim mode status pill
		type sbLeftDiagKey struct {
			errs      int
			warns     int
			bms       int
			ro        bool
			trunc     bool
			vimStatus string
			ecMatched bool
			locale    string
		}
		ui.DynamicOn(func() sbLeftDiagKey {
			m.editorRev.Track()
			errs, warns := m.totalOpenProblemsCounts()
			return sbLeftDiagKey{
				errs:      errs,
				warns:     warns,
				bms:       m.totalBookmarkCount(),
				ro:        tab.ReadOnly,
				trunc:     tab.TruncatedPreview,
				vimStatus: m.vimStatusLabel(tab),
				ecMatched: !m.codeWS.Data.DisableEditorConfig && tab.EditorConfig.Matched,
				locale:    i18n.Active(),
			}
		}, func(dk sbLeftDiagKey) {
			if dk.vimStatus != "" {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, dk.vimStatus)
			}
			if dk.ecMatched {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, "EC")
			}
			probLbl := fmt.Sprintf("⊗ %d  ⚠ %d", dk.errs, dk.warns)
			probFg := p.TextMuted
			if dk.errs > 0 {
				probFg = p.Danger
			} else if dk.warns > 0 {
				probFg = p.Warning
			}
			probBtn := ui.ButtonBase().Key("cws-sb-problems").Style(
				style.Height(20), style.Padding(0, 6), style.Radius(4),
				style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.Hover(style.Background(p.CardHover)),
			).Label(i18n.T("t_codews_problems_title"))
			probBtn.Children(func() {
				ui.Text(probLbl).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(probFg), style.SingleLine(true))
			})
			probBtn.OnClick(uikit.Action(func() {
				m.OpenProblemsModal("current")
			}))

			if dk.bms > 0 {
				renderStatusBarItemBtn(p, "cws-sb-bookmarks", i18n.Tf("t_codews_sb_bookmarks_fmt", i18n.Args{"count": dk.bms}), true, func() {
					m.OpenProblemsModal("bookmarks")
				})
			}
			if dk.ro || dk.trunc {
				roLbl := i18n.T("t_codews_sb_readonly")
				if dk.trunc {
					roLbl = i18n.T("t_codews_sb_preview_ro")
				}
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, roLbl)
			}
		})

		ui.Spacer()

		// Right side interactive status bar items (dynamic on editorRev)
		type sbRightKey struct {
			indent      string
			eol         string
			encoding    string
			lang        string
			autoSave    string
			stickyOn    bool
			size        int64
			trimOnSave  bool
			eolOnSave   bool
			lineNums    string
			whitespace  string
			rulersCount int
			hideGuides  bool
			vimOn       bool
			mcMod       string
			ecOff       bool
			emmetOff    bool
			snipOff     bool
			lspLabel    string
			lspRunning  bool
			inlayOff    bool
			readOnly    bool
			untitled    bool
			trunc       bool
			locale      string
		}
		ui.DynamicOn(func() sbRightKey {
			m.editorRev.Track()
			eol := tab.LineEnding
			if eol == "" {
				eol = "LF"
			}
			lspLbl, lspRun := m.activeLSPStatusBadgeForTab(tab)
			return sbRightKey{
				indent:      editorTabIndentLabel(tab),
				eol:         eol,
				encoding:    codews.NormalizeEncoding(tab.Encoding),
				lang:        editorTabLanguageDisplayName(tab),
				autoSave:    m.effectiveAutoSaveMode(),
				stickyOn:    !m.codeWS.Data.DisableStickyScroll,
				size:        tab.Size,
				trimOnSave:  m.codeWS.Data.TrimTrailingOnSave,
				eolOnSave:   m.codeWS.Data.InsertNewlineOnSave,
				lineNums:    m.codeWS.Data.EditorLineNumbers,
				whitespace:  m.codeWS.Data.EditorWhitespace,
				rulersCount: len(m.codeWS.Data.EditorRulers),
				hideGuides:  m.codeWS.Data.EditorHideIndentGuides,
				vimOn:       m.codeWS.Data.VimModeEnabled,
				mcMod:       m.codeWS.Data.MultiCursorModifier,
				ecOff:       m.codeWS.Data.DisableEditorConfig,
				emmetOff:    m.codeWS.Data.DisableEmmet,
				snipOff:     m.codeWS.Data.DisableSnippets,
				lspLabel:    lspLbl,
				lspRunning:  lspRun,
				inlayOff:    m.codeWS.Data.DisableInlayHints,
				readOnly:    tab.ReadOnly,
				untitled:    tab.Untitled,
				trunc:       tab.TruncatedPreview,
				locale:      i18n.Active(),
			}
		}, func(rk sbRightKey) {
			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				// View options selector (Line Numbers, Whitespace, Rulers, Indent Guides, Read-Only)
				viewAccent := rk.lineNums != "on" || rk.whitespace != "selection" || rk.rulersCount > 0 || rk.hideGuides || rk.readOnly
				viewBtn := renderStatusBarItemBtn(p, "cws-sb-view", i18n.T("t_codews_sb_view_opts"), viewAccent, nil)
				viewBtn.Menu(func(menu *ui.Menu) {
					menu.Submenu(i18n.T("t_codews_view_line_numbers"), func(sub *ui.Menu) {
						sub.Item(i18n.T("t_codews_view_ln_on")).Radio(rk.lineNums == "" || rk.lineNums == "on").OnClick(uikit.Action(func() {
							m.SetEditorLineNumbers("on")
						}))
						sub.Item(i18n.T("t_codews_view_ln_relative")).Radio(rk.lineNums == "relative").OnClick(uikit.Action(func() {
							m.SetEditorLineNumbers("relative")
						}))
						sub.Item(i18n.T("t_codews_view_ln_off")).Radio(rk.lineNums == "off").OnClick(uikit.Action(func() {
							m.SetEditorLineNumbers("off")
						}))
					})
					menu.Submenu(i18n.T("t_codews_view_whitespace"), func(sub *ui.Menu) {
						sub.Item(i18n.T("t_codews_view_ws_selection")).Radio(rk.whitespace == "" || rk.whitespace == "selection").OnClick(uikit.Action(func() {
							m.SetEditorWhitespace("selection")
						}))
						sub.Item(i18n.T("t_codews_view_ws_all")).Radio(rk.whitespace == "all").OnClick(uikit.Action(func() {
							m.SetEditorWhitespace("all")
						}))
						sub.Item(i18n.T("t_codews_view_ws_trailing")).Radio(rk.whitespace == "trailing").OnClick(uikit.Action(func() {
							m.SetEditorWhitespace("trailing")
						}))
						sub.Item(i18n.T("t_codews_view_ws_boundary")).Radio(rk.whitespace == "boundary").OnClick(uikit.Action(func() {
							m.SetEditorWhitespace("boundary")
						}))
						sub.Item(i18n.T("t_codews_view_ws_none")).Radio(rk.whitespace == "none").OnClick(uikit.Action(func() {
							m.SetEditorWhitespace("none")
						}))
					})
					menu.Submenu(i18n.T("t_codews_view_rulers"), func(sub *ui.Menu) {
						cur := m.codeWS.Data.EditorRulers
						sub.Item(i18n.T("t_codews_view_rulers_off")).Radio(len(cur) == 0).OnClick(uikit.Action(func() {
							m.SetEditorRulers(nil)
						}))
						sub.Item("80").Radio(rulerPresetEquals(cur, []int{80})).OnClick(uikit.Action(func() {
							m.SetEditorRulers([]int{80})
						}))
						sub.Item("100").Radio(rulerPresetEquals(cur, []int{100})).OnClick(uikit.Action(func() {
							m.SetEditorRulers([]int{100})
						}))
						sub.Item("120").Radio(rulerPresetEquals(cur, []int{120})).OnClick(uikit.Action(func() {
							m.SetEditorRulers([]int{120})
						}))
						sub.Item("80, 120").Radio(rulerPresetEquals(cur, []int{80, 120})).OnClick(uikit.Action(func() {
							m.SetEditorRulers([]int{80, 120})
						}))
					})
					menu.Separator()
					menu.Item(i18n.T("t_codews_view_indent_guides")).Checked(!rk.hideGuides).OnClick(uikit.Action(func() {
						m.ToggleEditorIndentGuides()
					}))
					menu.Item(i18n.T("t_codews_view_readonly")).Disabled(rk.trunc).Checked(rk.readOnly || rk.trunc).OnClick(uikit.Action(func() {
						m.ToggleActiveTabReadOnly()
					}))
					menu.Separator()
					menu.Submenu(i18n.T("t_codews_multicursor_mod"), func(sub *ui.Menu) {
						sub.Item("Alt + Click").Radio(rk.mcMod != "cmd").OnClick(uikit.Action(func() {
							m.SetMultiCursorModifier("alt")
						}))
						sub.Item("Ctrl/Cmd + Click").Radio(rk.mcMod == "cmd").OnClick(uikit.Action(func() {
							m.SetMultiCursorModifier("cmd")
						}))
					})
					menu.Item(".editorconfig").Checked(!rk.ecOff).OnClick(uikit.Action(func() {
						m.ToggleEditorConfigEnabled()
					}))
					menu.Item("Emmet (Tab)").Checked(!rk.emmetOff).OnClick(uikit.Action(func() {
						m.ToggleEmmetEnabled()
					}))
					menu.Item(i18n.T("t_codews_snippets_title")).Checked(!rk.snipOff).OnClick(uikit.Action(func() {
						m.ToggleSnippetsEnabled()
					}))
					menu.Item(i18n.T("t_codews_snippets_open_user")).OnClick(uikit.Action(func() {
						m.OpenUserSnippetsFile()
					}))
					menu.Item(i18n.T("t_codews_lsp_inlay_hints")).Checked(!rk.inlayOff).OnClick(uikit.Action(func() {
						m.ToggleInlayHints()
					}))
					menu.Separator()
					menu.Item(i18n.T("t_codews_open_editor_settings")).Icon(uikit.MenuIconForSVG(uikit.IconSettings)).OnClick(uikit.Action(func() {
						m.openGlobalEditorSettings()
					}))
				})

				// LSP Extensions Manager & live language server indicator
				renderStatusBarItemBtn(p, "cws-sb-lsp", rk.lspLabel, rk.lspRunning, func() {
					m.OpenLSPExtensionsModal()
				})

				// Vim mode one-click toggle
				vimLbl := "Vim"
				if rk.vimOn {
					vimLbl = "VIM"
				}
				renderStatusBarItemBtn(p, "cws-sb-vim", vimLbl, rk.vimOn, func() {
					m.ToggleVimMode()
				})

				// Format button
				renderStatusBarItemBtn(p, "cws-sb-fmt", i18n.T("t_codews_sb_format"), false, func() {
					m.FormatActiveCodeTab()
				})

				// Sticky Scroll toggle
				renderStatusBarItemBtn(p, "cws-sb-sticky", i18n.T("t_codews_sb_sticky"), rk.stickyOn, func() {
					m.codeWS.Data.DisableStickyScroll = !m.codeWS.Data.DisableStickyScroll
					dis := m.codeWS.Data.DisableStickyScroll
					m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.DisableStickyScroll = dis })
					m.saveCodeWorkspaceAsync()
					m.editorRev.Bump()
				})

				// Auto Save selector
				asLbl := i18n.T("t_codews_autosave_off")
				asAccent := false
				switch rk.autoSave {
				case "onFocusChange":
					asLbl = i18n.T("t_codews_autosave_focus")
					asAccent = true
				case "afterDelay":
					asLbl = i18n.T("t_codews_autosave_delay")
					asAccent = true
				}
				asBtn := renderStatusBarItemBtn(p, "cws-sb-autosave", asLbl, asAccent, nil)
				asBtn.Menu(func(menu *ui.Menu) {
					menu.Item(i18n.T("t_codews_autosave_opt_off")).Checked(rk.autoSave == "off").OnClick(uikit.Action(func() {
						m.SetAutoSaveMode("off")
					}))
					menu.Item(i18n.T("t_codews_autosave_opt_focus")).Checked(rk.autoSave == "onFocusChange").OnClick(uikit.Action(func() {
						m.SetAutoSaveMode("onFocusChange")
					}))
					menu.Item(i18n.T("t_codews_autosave_opt_delay")).Checked(rk.autoSave == "afterDelay").OnClick(uikit.Action(func() {
						m.SetAutoSaveMode("afterDelay")
					}))
					menu.Separator()
					menu.Item(i18n.T("t_codews_save_format_on_save")).Checked(m.editorCfg().FormatOnSave).OnClick(uikit.Action(func() {
						next := !m.editorCfg().FormatOnSave
						m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.FormatOnSave = next })
						m.editorRev.Bump()
					}))
					menu.Item(i18n.T("t_codews_save_trim_ws")).Checked(rk.trimOnSave).OnClick(uikit.Action(func() {
						m.codeWS.Data.TrimTrailingOnSave = !m.codeWS.Data.TrimTrailingOnSave
						trim := m.codeWS.Data.TrimTrailingOnSave
						m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.TrimTrailingOnSave = trim })
						m.saveCodeWorkspaceAsync()
						m.editorRev.Bump()
					}))
					menu.Item(i18n.T("t_codews_save_final_nl")).Checked(rk.eolOnSave).OnClick(uikit.Action(func() {
						m.codeWS.Data.InsertNewlineOnSave = !m.codeWS.Data.InsertNewlineOnSave
						ins := m.codeWS.Data.InsertNewlineOnSave
						m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.InsertNewlineOnSave = ins })
						m.saveCodeWorkspaceAsync()
						m.editorRev.Bump()
					}))
				})

				// Indentation selector
				indBtn := renderStatusBarItemBtn(p, "cws-sb-indent", rk.indent, false, nil)
				indBtn.Menu(func(menu *ui.Menu) {
					for _, sz := range []int{2, 4, 8} {
						szCopy := sz
						menu.Item(fmt.Sprintf("Spaces: %d", szCopy)).Checked(tab.State != nil && tab.State.Indent == editor.IndentSpaces && tab.State.TabSize == szCopy).OnClick(uikit.Action(func() {
							tab.UserOverrodeIndent = true
							for _, st := range m.allStatesForTab(tab) {
								st.Indent = editor.IndentSpaces
								st.TabSize = szCopy
								st.Refresh()
							}
							m.editorRev.Bump()
						}))
					}
					menu.Separator()
					for _, sz := range []int{2, 4, 8} {
						szCopy := sz
						menu.Item(fmt.Sprintf("Tabs: %d", szCopy)).Checked(tab.State != nil && tab.State.Indent == editor.IndentTabs && tab.State.TabSize == szCopy).OnClick(uikit.Action(func() {
							tab.UserOverrodeIndent = true
							for _, st := range m.allStatesForTab(tab) {
								st.Indent = editor.IndentTabs
								st.TabSize = szCopy
								st.Refresh()
							}
							m.editorRev.Bump()
						}))
					}
					menu.Separator()
					if tab.UserOverrodeIndent {
						menu.Item(i18n.T("t_codews_indent_reset_global")).OnClick(uikit.Action(func() {
							tab.UserOverrodeIndent = false
							m.applyGlobalIndentIfNotOverridden(tab, m.editorCfg())
							if !m.codeWS.Data.DisableEditorConfig && tab.EditorConfig.Matched {
								m.applyTabEditorConfig(tab)
							}
							for _, st := range m.allStatesForTab(tab) {
								st.Refresh()
							}
							m.editorRev.Bump()
						}))
					}
					menu.Item(i18n.T("t_codews_open_editor_settings")).Icon(uikit.MenuIconForSVG(uikit.IconSettings)).OnClick(uikit.Action(func() {
						m.openGlobalEditorSettings()
					}))
				})

				// Line ending selector (LF / CRLF)
				eolBtn := renderStatusBarItemBtn(p, "cws-sb-eol", rk.eol, false, nil)
				eolBtn.Menu(func(menu *ui.Menu) {
					menu.Item("LF (\\n)").Checked(rk.eol == "LF").OnClick(uikit.Action(func() {
						m.convertTabLineEnding(tab, "LF")
					}))
					menu.Item("CRLF (\\r\\n)").Checked(rk.eol == "CRLF").OnClick(uikit.Action(func() {
						m.convertTabLineEnding(tab, "CRLF")
					}))
				})

				// Interactive Encoding selector (Reopen with Encoding / Save with Encoding)
				encBtn := renderStatusBarItemBtn(p, "cws-sb-enc", codews.EncodingDisplayName(rk.encoding), rk.encoding != "utf-8", nil)
				encBtn.Menu(func(menu *ui.Menu) {
					menu.MaxWidth(240)
					menu.Submenu(i18n.T("t_codews_enc_reopen_menu"), func(sub *ui.Menu) {
						for _, spec := range codews.SupportedEncodings() {
							sp := spec
							sub.Item(sp.Label).Radio(rk.encoding == sp.ID).Disabled(rk.untitled || rk.trunc).OnClick(uikit.Action(func() {
								m.ReopenTabWithEncoding(tab, sp.ID)
							}))
						}
					})
					menu.Submenu(i18n.T("t_codews_enc_save_menu"), func(sub *ui.Menu) {
						for _, spec := range codews.SupportedEncodings() {
							sp := spec
							sub.Item(sp.Label).Radio(rk.encoding == sp.ID).Disabled(rk.trunc).OnClick(uikit.Action(func() {
								m.SaveTabWithEncoding(tab, sp.ID)
							}))
						}
					})
				})

				// Language mode switcher
				langBtn := renderStatusBarItemBtn(p, "cws-sb-lang", rk.lang, false, nil)
				langBtn.Menu(func(menu *ui.Menu) {
					menu.MaxWidth(200)
					for _, ln := range quickSwitchLanguages {
						lnCopy := ln
						checked := (lnCopy == "Auto" && tab.CustomLangName == "") || tab.CustomLangName == lnCopy
						menu.Item(lnCopy).Checked(checked).OnClick(uikit.Action(func() {
							m.setTabLanguageOverride(tab, lnCopy)
						}))
					}
				})

				// File size
				ui.Text(uikit.FormatBytes(rk.size)).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
			})
		})
	})
}
