package uikit

import (
	"fmt"
	"math"

	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	diffMinimapWidth        = float32(58)
	diffMinimapPadX         = float32(4)
	diffMinimapPadY         = float32(4)
	diffMinimapRailW        = float32(4)
	diffMinimapRailGap      = float32(2)
	diffMinimapMidGap       = float32(3)
	diffMinimapBarH         = float32(1.2)
	diffMinimapMinHunkH     = float32(3)
	diffMinimapMinSliderH   = float32(20)
	diffMinimapMaxScale     = float64(0.18)
	diffMinimapMaxSample    = 1800
	diffMinimapMaxDrawLines = 260
)

type diffMinimapBand struct {
	hunkIdx int
	hasDel  bool
	delTop  float32
	delH    float32
	hasAdd  bool
	addTop  float32
	addH    float32
	railTop float32
	railH   float32
}

type diffMinimapBar struct {
	y    float32
	x1   float32
	w1   float32
	x2   float32
	w2   float32
	kind uint8
}

type diffMinimapSideCache struct {
	buf    *editor.Buffer
	ver    uint64
	lines  int
	stride int
	rows   []minimapRow
	ready  bool
}

func (sc *diffMinimapSideCache) sync(buf *editor.Buffer) {
	if buf == nil {
		sc.buf = nil
		sc.ver = 0
		sc.lines = 0
		sc.stride = 1
		sc.rows = sc.rows[:0]
		sc.ready = true
		return
	}
	v := buf.Version()
	n := buf.LineCount()
	if sc.ready && sc.buf == buf && sc.ver == v && sc.lines == n {
		return
	}
	sc.buf = buf
	sc.ver = v
	sc.lines = n
	sc.ready = true

	stride := 1
	if n > diffMinimapMaxSample {
		stride = (n + diffMinimapMaxSample - 1) / diffMinimapMaxSample
	}
	sc.stride = stride
	sampled := (n + stride - 1) / stride
	if cap(sc.rows) < sampled {
		sc.rows = make([]minimapRow, sampled)
	} else {
		sc.rows = sc.rows[:sampled]
	}
	for i := 0; i < sampled; i++ {
		sc.rows[i] = summarizeMinimapLine(buf.Line(i * stride))
	}
}

type diffMinimapProjKey struct {
	oldBuf     *editor.Buffer
	newBuf     *editor.Buffer
	fontSize   float32
	lineHeight float32
	wrap       bool
	expanded   bool
	context    int
	oldVer     uint64
	newVer     uint64
	oldLines   int
	newLines   int
	hunkCount  int
	firstHunk  editor.DiffHunk
	lastHunk   editor.DiffHunk
	layout     editor.DiffLayout
	totalH     int64 // 0.1px quantized
	rectW      int32 // 0.5px quantized
	rectH      int32 // 0.5px quantized
}

type diffMinimapCache struct {
	oldSide diffMinimapSideCache
	newSide diffMinimapSideCache

	projValid  bool
	projKey    diffMinimapProjKey
	totalH     float64
	mappedH    float32
	scale      float64
	thumbScale float64

	bands   []diffMinimapBand
	oldBars []diffMinimapBar
	newBars []diffMinimapBar
	sepYs   []float32
}

func diffTotalHeight(ds *editor.DiffState) float64 {
	if ds == nil {
		return 0
	}
	var h float64
	if ds.New != nil {
		h = max(h, ds.LineTop(editor.DiffNew, ds.New.LineCount()))
	}
	if ds.Old != nil {
		h = max(h, ds.LineTop(editor.DiffOld, ds.Old.LineCount()))
	}
	return h
}

func diffMinimapScale(totalH float64, rectH float32) (mappedH float32, scale float64) {
	usableH := max(float32(1), rectH-diffMinimapPadY*2)
	if totalH <= 0 {
		return 0, 0
	}
	mh := min(float64(usableH), totalH*diffMinimapMaxScale)
	if mh < 4 {
		mh = min(float64(usableH), 4)
	}
	return float32(mh), mh / totalH
}

func (c *diffMinimapCache) syncProjection(ds *editor.DiffState, hunks []editor.DiffHunk, rectW, rectH float32) {
	c.oldSide.sync(ds.Old)
	c.newSide.sync(ds.New)

	totalH := diffTotalHeight(ds)
	key := diffMinimapProjKey{
		oldBuf: ds.Old, newBuf: ds.New, fontSize: ds.Font.Size, lineHeight: ds.LineHeight,
		wrap: ds.Wrap, expanded: ds.ExpandUnchanged, context: ds.ContextLines,
		oldVer:    c.oldSide.ver,
		newVer:    c.newSide.ver,
		oldLines:  c.oldSide.lines,
		newLines:  c.newSide.lines,
		hunkCount: len(hunks),
		layout:    ds.Layout,
		totalH:    int64(math.Round(totalH * 10)),
		rectW:     int32(math.Round(float64(rectW) * 2)),
		rectH:     int32(math.Round(float64(rectH) * 2)),
	}
	if len(hunks) > 0 {
		key.firstHunk = hunks[0]
		key.lastHunk = hunks[len(hunks)-1]
	}
	if c.projValid && c.projKey == key {
		return
	}
	// Wrapped lines are measured lazily. Keep the thumb stable when scroll is
	// the only input; use the latest measured extent for positioning and hits.
	prev := c.projKey
	prev.totalH = key.totalH
	keepThumb := ds.Wrap && c.projValid && prev == key && c.thumbScale > 0
	c.projValid = true
	c.projKey = key
	c.totalH = totalH
	c.mappedH, c.scale = diffMinimapScale(totalH, rectH)
	if !keepThumb {
		c.thumbScale = c.scale
	}

	c.bands = c.bands[:0]
	c.oldBars = c.oldBars[:0]
	c.newBars = c.newBars[:0]
	c.sepYs = c.sepYs[:0]

	if totalH <= 0 || c.scale <= 0 {
		return
	}

	atY := func(diffY float64) float32 {
		if diffY < 0 {
			diffY = 0
		}
		if diffY > totalH {
			diffY = totalH
		}
		return diffMinimapPadY + float32(diffY*c.scale)
	}

	contentW := max(float32(10), rectW-diffMinimapPadX*2-diffMinimapRailW-diffMinimapRailGap-2)
	isSplit := ds.Layout == editor.DiffSplit

	// 1. 预计算全部差异块在局部坐标中的精确区间（保证微小修改行至少 3px 可见）
	for idx, hk := range hunks {
		band := diffMinimapBand{hunkIdx: idx}
		hasDel := hk.OldEnd > hk.OldStart
		hasAdd := hk.NewEnd > hk.NewStart

		if hasDel {
			delTopY := ds.LineTop(editor.DiffOld, hk.OldStart)
			var delBotY float64
			if isSplit {
				delBotY = ds.LineTop(editor.DiffOld, hk.OldEnd)
			} else {
				// 统一视图中删除行紧贴 NewStart 上方；若在文末则延伸至文末总高
				if ds.New != nil && hk.NewStart < ds.New.LineCount() {
					delBotY = ds.LineTop(editor.DiffNew, hk.NewStart)
				} else {
					delBotY = totalH
				}
			}
			if delBotY < delTopY {
				delBotY = delTopY
			}
			top := atY(delTopY)
			bot := atY(delBotY)
			band.hasDel = true
			band.delTop = top
			band.delH = max(diffMinimapMinHunkH, bot-top)
		}

		if hasAdd {
			addTopY := ds.LineTop(editor.DiffNew, hk.NewStart)
			addBotY := ds.LineTop(editor.DiffNew, hk.NewEnd)
			if addBotY < addTopY {
				addBotY = addTopY
			}
			top := atY(addTopY)
			bot := atY(addBotY)
			band.hasAdd = true
			band.addTop = top
			band.addH = max(diffMinimapMinHunkH, bot-top)
		}

		switch {
		case band.hasDel && band.hasAdd:
			top := min(band.delTop, band.addTop)
			bot := max(band.delTop+band.delH, band.addTop+band.addH)
			band.railTop = top
			band.railH = max(diffMinimapMinHunkH, bot-top)
		case band.hasDel:
			band.railTop = band.delTop
			band.railH = band.delH
		case band.hasAdd:
			band.railTop = band.addTop
			band.railH = band.addH
		}

		// 避免底部最小高度溢出 mappedH
		maxBottom := diffMinimapPadY + c.mappedH
		if band.hasDel && band.delTop+band.delH > maxBottom {
			band.delTop = max(diffMinimapPadY, maxBottom-band.delH)
		}
		if band.hasAdd && band.addTop+band.addH > maxBottom {
			band.addTop = max(diffMinimapPadY, maxBottom-band.addH)
		}
		if band.railTop+band.railH > maxBottom {
			band.railTop = max(diffMinimapPadY, maxBottom-band.railH)
		}

		if band.hasDel || band.hasAdd {
			c.bands = append(c.bands, band)
		}
	}

	// 2. 预投影可见代码缩略轮廓与折叠分隔线（跳过折叠进同一分隔条的重复行，杜绝堆叠噪点）
	projectSide := func(side editor.DiffSide, sc *diffMinimapSideCache, colOffset, colW float32, dst *[]diffMinimapBar, recordSeps bool) {
		if len(sc.rows) == 0 || colW < 4 {
			return
		}
		step := 1
		if len(sc.rows) > diffMinimapMaxDrawLines {
			step = (len(sc.rows) + diffMinimapMaxDrawLines - 1) / diffMinimapMaxDrawLines
		}
		colScale := colW / editorMinimapMaxCols
		lastDiffY := -1.0
		lastDrawnY := float32(-10)
		lastSepY := float32(-10)
		for i := 0; i < len(sc.rows); i += step {
			lineIdx := i * sc.stride
			dy := ds.LineTop(side, lineIdx)
			if lastDiffY >= 0 && math.Abs(dy-lastDiffY) < 0.5 {
				if recordSeps {
					sy := atY(dy)
					if sy-lastSepY >= 6 {
						c.sepYs = append(c.sepYs, sy)
						lastSepY = sy
					}
				}
				continue
			}
			lastDiffY = dy
			y := atY(dy)
			if y-lastDrawnY < 1.9 {
				continue
			}
			row := sc.rows[i]
			if row.kind == mmKindBlank || row.len1 == 0 {
				continue
			}
			lastDrawnY = y
			x1 := colOffset + float32(row.indent)*colScale
			if x1 >= colOffset+colW-1 {
				continue
			}
			w1 := min(max(float32(1.4), float32(row.len1)*colScale), colOffset+colW-x1)
			bar := diffMinimapBar{
				y:    y,
				x1:   x1,
				w1:   w1,
				kind: row.kind,
			}
			if row.len2 > 0 {
				x2 := colOffset + float32(row.off2)*colScale
				if x2 < colOffset+colW-1 {
					bar.x2 = x2
					bar.w2 = min(max(float32(1.2), float32(row.len2)*colScale), colOffset+colW-x2)
				}
			}
			*dst = append(*dst, bar)
		}
	}

	if isSplit {
		colW := max(float32(4), (contentW-diffMinimapMidGap)/2)
		projectSide(editor.DiffOld, &c.oldSide, diffMinimapPadX, colW, &c.oldBars, false)
		projectSide(editor.DiffNew, &c.newSide, diffMinimapPadX+colW+diffMinimapMidGap, colW, &c.newBars, true)
	} else {
		projectSide(editor.DiffNew, &c.newSide, diffMinimapPadX, contentW, &c.newBars, true)
	}
}

// DiffMinimapOptions 配置原生 DiffView 与右侧差异小地图的联动选项。
type DiffMinimapOptions struct {
	Key            string
	FontOffset     float32
	HideMinimap    bool
	MinimapEnabled func() bool
	OnView         func()
}

// JumpDiffHunk 跳转到上一处（delta < 0）或下一处（delta >= 0）差异块并居中显示（支持首尾循环）。
func JumpDiffHunk(ds *editor.DiffState, delta int) (index, total int, ok bool) {
	if ds == nil {
		return 0, 0, false
	}
	var (
		hunks  []editor.DiffHunk
		cur    int
		inside bool
	)
	ui.Untrack(func() struct{} {
		hunks = ds.Hunks()
		if len(hunks) > 0 {
			cur, inside = ds.CurrentHunk()
		}
		return struct{}{}
	})
	total = len(hunks)
	if total == 0 {
		return 0, 0, false
	}
	var target int
	if delta >= 0 {
		if cur < 0 {
			target = 0
		} else {
			target = (cur + 1) % total
		}
	} else {
		switch {
		case cur < 0:
			target = total - 1
		case inside:
			target = (cur - 1 + total) % total
		default:
			target = cur
		}
	}
	ds.GoToHunk(target)
	return target, total, true
}

func renderDiffNavMiniBtn(p Palette, key string, icon *ui.SVG, label string, onClick func()) ui.Element {
	btn := ui.ButtonBase().Key(key).Style(
		style.MinHeight(24),
		style.Padding(3, 8),
		style.Radius(p.ControlRadius),
		style.Align(style.Center),
		style.Gap(4),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Background(p.SurfaceSub.Alpha(0.76)),
		style.BorderWidth(1),
		style.BorderColor(style.Transparent),
		style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
		ControlMotion,
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(11.5), style.Height(11.5), style.TextColor(p.TextSecondary), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(p.TextSecondary), style.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(Action(onClick))
	}
	return btn
}

// RenderDiffHunkNav 渲染紧凑的差异块跳转控件（上一处 / 下一处 + 变更块计数）与共享小地图开关芯片。
func RenderDiffHunkNav(ds *editor.DiffState, p Palette, keyPrefix string) {
	if ds == nil {
		return
	}
	type diffNavKey struct {
		hunks      int
		comparing  bool
		minimapVis bool
		locale     string
	}
	ui.DynamicOn(func() diffNavKey {
		_ = EditorMinimapRev().Get()
		return diffNavKey{
			hunks:      len(ds.Hunks()),
			comparing:  ds.Comparing(),
			minimapVis: EditorMinimapVisible(),
			locale:     i18n.Active(),
		}
	}, func(k diffNavKey) {
		ui.Row().Style(style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
			if k.hunks > 0 {
				RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_diff_hunk_count", i18n.Args{"count": k.hunks}))
				renderDiffNavMiniBtn(p, keyPrefix+"-prev-hunk", IconMoveUp, i18n.T("t_diff_prev_hunk"), func() {
					JumpDiffHunk(ds, -1)
				})
				renderDiffNavMiniBtn(p, keyPrefix+"-next-hunk", IconMoveDown, i18n.T("t_diff_next_hunk"), func() {
					JumpDiffHunk(ds, 1)
				})
			}
			RenderToggleChip(p, keyPrefix+"-minimap", i18n.T("t_editor_minimap_label"), k.minimapVis, func() {
				ToggleEditorMinimap()
			})
		})
	})
}

// RenderDiffWithMinimap 渲染原生 editor.DiffView 及右侧 GPU 差异小地图：
// 支持分栏双轨（红删 / 绿增）与统一单轨概览、折叠分隔线感知、当前视口滑块拖拽、点击定位与滚轮透传。
// 借助 DiffState.OnView 同帧同步重绘，静置严格 0 FPS、零轮询、零未追踪信号读。
func RenderDiffWithMinimap(ds *editor.DiffState, p Palette, opts DiffMinimapOptions) {
	if ds == nil {
		return
	}

	var mmBox ui.Element
	var mmMounted bool
	repaintMinimap := func() {
		if mmMounted {
			mmBox.Repaint()
		}
	}

	// 绑定 DiffState.OnView 以便滚动、展开折叠行、调整尺寸时同帧同步重绘小地图
	userOnView := opts.OnView
	ds.OnView = func() {
		repaintMinimap()
		if userOnView != nil {
			userOnView()
		}
	}
	ui.OnCleanup(func() {
		mmMounted = false
	})

	showMinimap := func() bool {
		if opts.HideMinimap {
			return false
		}
		_ = EditorMinimapRev().Get()
		if opts.MinimapEnabled != nil {
			return opts.MinimapEnabled()
		}
		return EditorMinimapVisible()
	}

	diffHost := ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Align(style.Stretch)).Direction(ui.LeftToRight)
	AttachDiffFont(ds, p, opts.FontOffset, diffHost)
	diffHost.Children(func() {
		dv := editor.DiffView(ds).Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill))
		if opts.Key != "" {
			dv.Key(opts.Key)
		}

		ui.Show(showMinimap, func() {
			cache := &diffMinimapCache{}
			hovered := false
			dragging := false
			dragGrabOffset := float32(0)
			lastRectH := float32(0)
			lastSliderTop := diffMinimapPadY
			lastSliderH := diffMinimapMinSliderH

			mmKey := "diff-minimap"
			if opts.Key != "" {
				mmKey = opts.Key + "-minimap"
			}
			mmBox = ui.Box().Key(mmKey).Unselectable().Style(
				style.Width(diffMinimapWidth),
				style.Height(style.Fill),
				style.NoShrink(true),
				style.Background(p.SurfaceSub.Alpha(0.55)),
				style.BorderColor(p.Divider),
				style.BorderWidth(0, 0, 0, 1),
				style.Cursor(style.CursorPointer),
				style.Overflow(style.Clip),
			).Label(i18n.T("t_diff_minimap_label"))
			mmMounted = true
			ui.OnCleanup(func() { mmMounted = false })

			ui.Effect(func() {
				_ = EditorFontRev().Get()
				repaintMinimap()
			})
			ui.Effect(func() {
				_ = ds.Hunks()
				_ = ds.Comparing()
				repaintMinimap()
			})

			calcSlider := func(totalH float64, mappedH float32, scale float64) (sliderTop, sliderH float32, maxScroll float64) {
				if totalH <= 0 || mappedH <= 0 || scale <= 0 {
					return diffMinimapPadY, diffMinimapMinSliderH, 0
				}
				viewH := ds.ViewportHeight()
				scrollY := ds.ScrollY()
				if viewH <= 0 || totalH <= viewH {
					return diffMinimapPadY, max(float32(16), mappedH), 0
				}
				maxScroll = totalH - viewH
				if ds.ScrollPastEnd && !ds.FitContent {
					lh := ds.LineHeight
					if lh <= 0 {
						lh = 1.5
					}
					maxScroll = max(0, totalH-float64(ds.Font.Size*lh))
				}
				sliderH = float32(viewH * cache.thumbScale)
				if sliderH < diffMinimapMinSliderH {
					sliderH = diffMinimapMinSliderH
				}
				if sliderH > mappedH {
					sliderH = mappedH
				}
				ratio := scrollY / maxScroll
				if ratio < 0 {
					ratio = 0
				} else if ratio > 1 {
					ratio = 1
				}
				sliderTop = diffMinimapPadY + float32(ratio)*max(0, mappedH-sliderH)
				return sliderTop, sliderH, maxScroll
			}

			mmBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.W < 10 || r.H < 10 {
					return
				}
				lastRectH = r.H

				var (
					hunks     []editor.DiffHunk
					curHunk   = -1
					inHunk    bool
					comparing bool
				)
				ui.Untrack(func() struct{} {
					comparing = ds.Comparing()
					hunks = ds.Hunks()
					if len(hunks) > 0 {
						curHunk, inHunk = ds.CurrentHunk()
					}
					return struct{}{}
				})
				if comparing && len(hunks) == 0 {
					return
				}

				cache.syncProjection(ds, hunks, r.W, r.H)
				if cache.totalH <= 0 || cache.mappedH <= 0 {
					return
				}

				sliderTop, sliderH, _ := calcSlider(cache.totalH, cache.mappedH, cache.scale)
				lastSliderTop = sliderTop
				lastSliderH = sliderH

				isSplit := ds.Layout == editor.DiffSplit
				contentW := max(float32(10), r.W-diffMinimapPadX*2-diffMinimapRailW-diffMinimapRailGap-2)
				railX := r.X + r.W - diffMinimapRailW - 2

				// 1. 分栏中轴细线与折叠分隔提示线
				if isSplit {
					colW := max(float32(4), (contentW-diffMinimapMidGap)/2)
					midX := r.X + diffMinimapPadX + colW + diffMinimapMidGap/2
					pt.Fill(ui.Rect{X: midX, Y: r.Y + diffMinimapPadY, W: 1, H: cache.mappedH}, p.Divider.Alpha(0.55), 0)
				}
				sepCol := p.Divider.Alpha(0.55)
				for _, sy := range cache.sepYs {
					pt.Fill(ui.Rect{X: r.X + diffMinimapPadX, Y: r.Y + sy, W: contentW, H: 1}, sepCol, 0)
				}

				// 2. 视口滑块底色（位于差异色带与代码轮廓下方）
				sliderRect := ui.Rect{X: r.X + 1, Y: r.Y + sliderTop, W: max(0, r.W-2), H: sliderH}
				sliderBg := p.Text.Alpha(0.08)
				sliderBd := p.Text.Alpha(0.18)
				if dragging {
					sliderBg = p.Accent.Alpha(0.22)
					sliderBd = p.Accent.Alpha(0.62)
				} else if hovered {
					sliderBg = p.Text.Alpha(0.13)
					sliderBd = p.Accent.Alpha(0.38)
				}
				pt.Fill(sliderRect, sliderBg, 3)

				// 3. 红删 / 绿增差异色带（作为代码缩略轮廓的柔和底色，兼顾结构可读性与变更对比度）
				delBandCol := p.Danger.Alpha(0.36)
				addBandCol := p.Success.Alpha(0.36)
				delRailCol := p.Danger.Alpha(0.92)
				addRailCol := p.Success.Alpha(0.92)
				if !p.Dark {
					delBandCol = p.Danger.Alpha(0.28)
					addBandCol = p.Success.Alpha(0.28)
				}

				colW := max(float32(4), (contentW-diffMinimapMidGap)/2)
				oldColX := r.X + diffMinimapPadX
				newColX := oldColX + colW + diffMinimapMidGap

				for _, b := range cache.bands {
					if isSplit {
						if b.hasDel {
							pt.Fill(ui.Rect{X: oldColX, Y: r.Y + b.delTop, W: colW, H: b.delH}, delBandCol, 1)
						}
						if b.hasAdd {
							pt.Fill(ui.Rect{X: newColX, Y: r.Y + b.addTop, W: colW, H: b.addH}, addBandCol, 1)
						}
					} else {
						if b.hasDel {
							pt.Fill(ui.Rect{X: oldColX, Y: r.Y + b.delTop, W: contentW, H: b.delH}, delBandCol, 1)
						}
						if b.hasAdd {
							pt.Fill(ui.Rect{X: oldColX, Y: r.Y + b.addTop, W: contentW, H: b.addH}, addBandCol, 1)
						}
					}
				}

				// 4. 缩略代码轮廓微块（绘于差异柔和底色之上，清晰呈现改动区域内的代码缩进与长度轮廓）
				codeCol := p.TextSecondary.Alpha(0.46)
				commentCol := p.Success.Alpha(0.40)
				accentCol := p.Accent.Alpha(0.56)
				strCol := p.Cyan.Alpha(0.46)
				if !p.Dark {
					codeCol = p.TextSecondary.Alpha(0.42)
					commentCol = p.Success.Alpha(0.44)
					accentCol = p.Accent.Alpha(0.50)
				}
				drawBars := func(bars []diffMinimapBar) {
					for _, b := range bars {
						col := codeCol
						switch b.kind {
						case mmKindComment:
							col = commentCol
						case mmKindAccent:
							col = accentCol
						case mmKindString:
							col = strCol
						}
						pt.Fill(ui.Rect{X: r.X + b.x1, Y: r.Y + b.y, W: b.w1, H: diffMinimapBarH}, col, 0.5)
						if b.w2 > 0 {
							pt.Fill(ui.Rect{X: r.X + b.x2, Y: r.Y + b.y, W: b.w2, H: diffMinimapBarH}, col.Alpha(0.72), 0.5)
						}
					}
				}
				if isSplit {
					drawBars(cache.oldBars)
					drawBars(cache.newBars)
				} else {
					drawBars(cache.newBars)
				}

				// 5. 右侧 4px 高对比度总览刻度轨（纯增绿、纯删红、修改红绿双拼）与当前差异块高亮框
				for _, b := range cache.bands {
					switch {
					case b.hasDel && b.hasAdd:
						halfW := diffMinimapRailW / 2
						pt.Fill(ui.Rect{X: railX, Y: r.Y + b.railTop, W: halfW, H: b.railH}, delRailCol, 0.5)
						pt.Fill(ui.Rect{X: railX + halfW, Y: r.Y + b.railTop, W: halfW, H: b.railH}, addRailCol, 0.5)
					case b.hasDel:
						pt.Fill(ui.Rect{X: railX, Y: r.Y + b.railTop, W: diffMinimapRailW, H: b.railH}, delRailCol, 0.5)
					case b.hasAdd:
						pt.Fill(ui.Rect{X: railX, Y: r.Y + b.railTop, W: diffMinimapRailW, H: b.railH}, addRailCol, 0.5)
					}

					if inHunk && b.hunkIdx == curHunk {
						pt.Border(ui.Rect{X: railX - 1, Y: r.Y + b.railTop - 0.5, W: diffMinimapRailW + 2, H: b.railH + 1}, p.Accent.Alpha(0.95), 1, 1)
					}
				}

				// 6. 视口滑块外框置顶绘制，确保滚动位置始终清晰可辨
				pt.Border(sliderRect, sliderBd, 1, 3)
			})

			scrollToMinimapY := func(py float32, useGrabOffset bool) {
				if lastRectH <= 0 {
					return
				}
				totalH := diffTotalHeight(ds)
				mappedH, scale := diffMinimapScale(totalH, lastRectH)
				_, sliderH, maxScroll := calcSlider(totalH, mappedH, scale)
				if maxScroll <= 0 {
					ds.SetScrollY(0)
					repaintMinimap()
					return
				}
				span := max(float32(1), mappedH-sliderH)
				var pos float32
				if useGrabOffset {
					pos = py - dragGrabOffset - diffMinimapPadY
				} else {
					pos = py - diffMinimapPadY - sliderH/2
				}
				ratio := float64(pos / span)
				if ratio < 0 {
					ratio = 0
				} else if ratio > 1 {
					ratio = 1
				}
				ds.SetScrollY(ratio * maxScroll)
				repaintMinimap()
			}

			mmBox.OnHover(func(in bool) {
				hovered = in
				repaintMinimap()
			})
			mmBox.OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button == 0 {
						dragging = true
						if ev.Y >= lastSliderTop && ev.Y <= lastSliderTop+lastSliderH {
							dragGrabOffset = ev.Y - lastSliderTop
						} else {
							dragGrabOffset = lastSliderH / 2
							scrollToMinimapY(ev.Y, false)
						}
						repaintMinimap()
					}
				case ui.PointerMove:
					if dragging {
						scrollToMinimapY(ev.Y, true)
					}
				case ui.PointerRelease, ui.PointerCancel:
					if dragging {
						dragging = false
						repaintMinimap()
					}
				}
			})
			c := ui.Current()
			mmBox.OnScroll(func(ev ui.ScrollEvent) bool {
				if c != nil && c.Modifiers() == ui.Cmd && ev.DY != 0 {
					if ev.DY < 0 {
						StepEditorFontSize(1)
					} else {
						StepEditorFontSize(-1)
					}
					repaintMinimap()
					return true
				}
				if ev.DY != 0 {
					ds.SetScrollY(max(0, ds.ScrollY()+float64(ev.DY)))
					repaintMinimap()
					return true
				}
				return false
			})
		})
	})
}

// DiffHunkLabel 返回当前差异块序号或总数短文本（测试与工具栏辅助）。
func DiffHunkLabel(cur, total int) string {
	if total <= 0 {
		return ""
	}
	if cur >= 0 && cur < total {
		return fmt.Sprintf("%d/%d", cur+1, total)
	}
	return fmt.Sprintf("%d", total)
}
