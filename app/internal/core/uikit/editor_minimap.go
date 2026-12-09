package uikit

import (
	"math"
	"strings"
	"sync"
	"sync/atomic"

	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	editorMinimapWidth     = float32(76)
	editorMinimapPadX      = float32(6)
	editorMinimapPadY      = float32(6)
	editorMinimapRowPitch  = float32(2.2)
	editorMinimapBarH      = float32(1.3)
	editorMinimapMaxCols   = float32(96)
	editorMinimapMaxSample = 4500
)

var (
	editorMinimapVisAtom  atomic.Bool
	editorMinimapRevOnce  sync.Once
	editorMinimapRevSig   *ui.Signal[uint64]
	editorMinimapHookMu   sync.RWMutex
	editorMinimapOnChange func(visible bool)
)

func init() {
	editorMinimapVisAtom.Store(true)
}

// EditorMinimapRev 返回编辑器文件小地图开关的专属响应式信号。
func EditorMinimapRev() *ui.Signal[uint64] {
	editorMinimapRevOnce.Do(func() {
		editorMinimapRevSig = ui.NewSignal[uint64](0)
	})
	return editorMinimapRevSig
}

func bumpEditorMinimapRev() {
	if editorMinimapRevSig == nil {
		return
	}
	editorMinimapRevSig.Set(editorMinimapRevSig.Peek() + 1)
}

// EditorMinimapVisible 返回当前文件小地图是否显示（默认 true）。
func EditorMinimapVisible() bool {
	return editorMinimapVisAtom.Load()
}

// SetEditorMinimapVisible 同步小地图显示状态（不触发持久化回调，供配置加载或设置页直接写入）。
func SetEditorMinimapVisible(visible bool) {
	if editorMinimapVisAtom.Swap(visible) != visible {
		bumpEditorMinimapRev()
	}
}

// BindEditorMinimap 由 L4 Shell 在启动时绑定初始开关与持久化回调。
func BindEditorMinimap(initial bool, onChange func(visible bool)) {
	editorMinimapHookMu.Lock()
	editorMinimapOnChange = onChange
	editorMinimapHookMu.Unlock()
	if editorMinimapVisAtom.Swap(initial) != initial {
		bumpEditorMinimapRev()
	}
}

// ToggleEditorMinimap 切换文件小地图显示状态并通知持久化。
func ToggleEditorMinimap() bool {
	next := !editorMinimapVisAtom.Load()
	editorMinimapVisAtom.Store(next)
	bumpEditorMinimapRev()
	editorMinimapHookMu.RLock()
	fn := editorMinimapOnChange
	editorMinimapHookMu.RUnlock()
	if fn != nil {
		fn(next)
	}
	return next
}

const (
	mmKindBlank uint8 = iota
	mmKindCode
	mmKindComment
	mmKindAccent
	mmKindString
)

const (
	mmDiffNone uint8 = iota
	mmDiffModified
	mmDiffAdded
)

type minimapRow struct {
	indent  uint8
	len1    uint8
	off2    uint8
	len2    uint8
	kind    uint8
	diffTag uint8
}

type minimapCache struct {
	bufVer      uint64
	baseVer     uint64
	totalLines  int
	stride      int
	rows        []minimapRow
	initialized bool
}

func (mc *minimapCache) sync(buf, base *editor.Buffer) {
	if buf == nil {
		mc.totalLines = 0
		mc.rows = mc.rows[:0]
		mc.initialized = true
		return
	}
	bv := buf.Version()
	var baseV uint64
	if base != nil {
		baseV = base.Version()
	}
	n := buf.LineCount()
	if mc.initialized && mc.bufVer == bv && mc.baseVer == baseV && mc.totalLines == n {
		return
	}
	mc.bufVer = bv
	mc.baseVer = baseV
	mc.totalLines = n
	mc.initialized = true

	stride := 1
	if n > editorMinimapMaxSample {
		stride = (n + editorMinimapMaxSample - 1) / editorMinimapMaxSample
	}
	mc.stride = stride
	sampled := (n + stride - 1) / stride
	if cap(mc.rows) < sampled {
		mc.rows = make([]minimapRow, sampled)
	} else {
		mc.rows = mc.rows[:sampled]
	}

	baseCount := 0
	if base != nil {
		baseCount = base.LineCount()
	}
	for idx := 0; idx < sampled; idx++ {
		lineIdx := idx * stride
		line := buf.Line(lineIdx)
		row := summarizeMinimapLine(line)
		if base != nil {
			if lineIdx >= baseCount {
				row.diffTag = mmDiffAdded
			} else if base.Line(lineIdx) != line {
				row.diffTag = mmDiffModified
			}
		}
		mc.rows[idx] = row
	}
}

func summarizeMinimapLine(line string) minimapRow {
	if len(line) == 0 {
		return minimapRow{}
	}
	col := 0
	firstNonSpace := -1
	lastNonSpace := -1
	gapStart := -1
	seg1End := -1
	seg2Start := -1
	n := len(line)
	for i := 0; i < n && col < 120; i++ {
		b := line[i]
		if b == '\r' || b == '\n' {
			break
		}
		if b == '\t' {
			col += 4 - (col % 4)
			if firstNonSpace >= 0 && seg1End < 0 {
				gapStart = col
			}
			continue
		}
		if b == ' ' {
			if firstNonSpace >= 0 && seg1End < 0 && gapStart < 0 {
				gapStart = col
			}
			col++
			continue
		}
		if firstNonSpace < 0 {
			firstNonSpace = col
		} else if gapStart >= 0 && seg1End < 0 && col-gapStart >= 2 {
			seg1End = gapStart
			seg2Start = col
		}
		lastNonSpace = col + 1
		col++
	}
	if firstNonSpace < 0 || lastNonSpace <= firstNonSpace {
		return minimapRow{}
	}
	trimmed := strings.TrimSpace(line)
	kind := classifyMinimapLine(trimmed)
	clamp8 := func(v int) uint8 {
		if v < 0 {
			return 0
		}
		if v > 120 {
			return 120
		}
		return uint8(v)
	}
	if seg1End > firstNonSpace && seg2Start > seg1End && lastNonSpace > seg2Start {
		return minimapRow{
			indent: clamp8(firstNonSpace),
			len1:   clamp8(seg1End - firstNonSpace),
			off2:   clamp8(seg2Start),
			len2:   clamp8(lastNonSpace - seg2Start),
			kind:   kind,
		}
	}
	// 单段较长代码行按约 28% 处留出细微语义分块感，接近真实代码缩略轮廓
	total := lastNonSpace - firstNonSpace
	if total >= 16 {
		split := total / 3
		if split > 22 {
			split = 22
		}
		return minimapRow{
			indent: clamp8(firstNonSpace),
			len1:   clamp8(split),
			off2:   clamp8(firstNonSpace + split + 2),
			len2:   clamp8(max(2, total-split-2)),
			kind:   kind,
		}
	}
	return minimapRow{
		indent: clamp8(firstNonSpace),
		len1:   clamp8(total),
		kind:   kind,
	}
}

func classifyMinimapLine(trimmed string) uint8 {
	switch {
	case strings.HasPrefix(trimmed, "//"),
		strings.HasPrefix(trimmed, "/*"),
		strings.HasPrefix(trimmed, "* "),
		strings.HasPrefix(trimmed, "<!--"),
		strings.HasPrefix(trimmed, "-- "):
		return mmKindComment
	case strings.HasPrefix(trimmed, "#"):
		// Markdown 标题或注释：##/### 或纯 # 标题高亮，其余归注释
		if strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "##") {
			return mmKindAccent
		}
		return mmKindComment
	case strings.HasPrefix(trimmed, "func "),
		strings.HasPrefix(trimmed, "type "),
		strings.HasPrefix(trimmed, "package "),
		strings.HasPrefix(trimmed, "import "),
		strings.HasPrefix(trimmed, "export "),
		strings.HasPrefix(trimmed, "function "),
		strings.HasPrefix(trimmed, "class "),
		strings.HasPrefix(trimmed, "interface "),
		strings.HasPrefix(trimmed, "def "),
		strings.HasPrefix(trimmed, "fn "),
		strings.HasPrefix(trimmed, "struct "),
		strings.HasPrefix(trimmed, "const "),
		strings.HasPrefix(trimmed, "["):
		return mmKindAccent
	case strings.HasPrefix(trimmed, "\"") || strings.HasPrefix(trimmed, "'") || strings.HasPrefix(trimmed, "`"):
		return mmKindString
	default:
		return mmKindCode
	}
}

// EditorMinimapOptions 配置代码/文本编辑器与右侧文件小地图的联动选项。
type EditorMinimapOptions struct {
	Key            string
	FontOffset     float32
	CursorLine     func() int
	CustomOnInput  func(editor.InputEvent) bool
	HideMinimap    bool
	MinimapEnabled func() bool
	EditorRef      *ui.Element
	OnFocusChange  func(focused bool)
	OnScrollChange func(scrollY float64)
}

// RenderEditorWithMinimap 渲染原生 editor.View 及 VS Code 风格 GPU 文件小地图（支持点击跳转、平滑拖拽、滚轮透传、修改行高亮与当前光标线）。
// 零轮询、静置 0 FPS，滚动/拖拽同帧同步重绘，绝不触发 editor.View 重建或失焦。
func RenderEditorWithMinimap(st *editor.State, p Palette, opts EditorMinimapOptions) {
	if st == nil {
		return
	}
	var mmBox ui.Element
	var mmMounted bool
	repaintMinimap := func() {
		if mmMounted {
			mmBox.Repaint()
		}
	}

	editorPointerDown := false
	lastSeenScrollY := st.ScrollY()
	notifyScroll := func() {
		sy := st.ScrollY()
		if sy != lastSeenScrollY {
			lastSeenScrollY = sy
			if opts.OnScrollChange != nil {
				opts.OnScrollChange(sy)
			}
		}
	}
	AttachEditorFontWithInput(st, p, opts.FontOffset, func(ev editor.InputEvent) bool {
		switch ev.Kind {
		case editor.InputScroll, editor.InputKeyDown, editor.InputText, editor.InputCommand:
			repaintMinimap()
			notifyScroll()
		case editor.InputPointerDown:
			editorPointerDown = true
			repaintMinimap()
		case editor.InputPointerMove:
			if editorPointerDown || st.ScrollY() != lastSeenScrollY {
				notifyScroll()
				repaintMinimap()
			}
		case editor.InputPointerUp:
			if editorPointerDown {
				editorPointerDown = false
				notifyScroll()
				repaintMinimap()
			}
		}
		if opts.CustomOnInput != nil {
			return opts.CustomOnInput(ev)
		}
		return false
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

	ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Align(style.Stretch)).Direction(ui.LeftToRight).Children(func() {
		edEl := editor.View(st).Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill))
		if opts.Key != "" {
			edEl.Key(opts.Key)
		}
		// Sync post-scroll viewport position right after editor.View applies wheel/keyboard/drag scroll
		// so Sticky Scroll updates immediately on every single scroll tick without idle polling.
		if opts.OnScrollChange != nil {
			edEl.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
				notifyScroll()
			})
		}
		if opts.EditorRef != nil {
			*opts.EditorRef = edEl
			ref := opts.EditorRef
			ui.OnCleanup(func() {
				if *ref == edEl {
					*ref = ui.Element{}
				}
			})
		}
		if opts.OnFocusChange != nil {
			onFocus := opts.OnFocusChange
			ui.Watch(edEl.Focused, func(cur, prev bool) {
				if cur != prev {
					onFocus(cur)
				}
			})
		}

		ui.Show(showMinimap, func() {
			cache := &minimapCache{}
			hovered := false
			dragging := false
			dragGrabOffset := float32(0)
			lastRectH := float32(0)
			lastSliderTop := float32(0)
			lastSliderH := float32(28)

			mmKey := "ed-minimap"
			if opts.Key != "" {
				mmKey = opts.Key + "-minimap"
			}
			mmBox = ui.Box().Key(mmKey).Unselectable().Style(
				style.Width(editorMinimapWidth),
				style.Height(style.Fill),
				style.NoShrink(true),
				style.Background(p.SurfaceSub.Alpha(0.55)),
				style.BorderColor(p.Divider),
				style.BorderWidth(0, 0, 0, 1),
				style.Cursor(style.CursorPointer),
				style.Overflow(style.Clip),
			).Label(i18n.T("t_editor_minimap_label"))
			mmMounted = true
			ui.OnCleanup(func() { mmMounted = false })

			ui.Effect(func() {
				_ = EditorFontRev().Get()
				repaintMinimap()
			})

			calcMetrics := func(rH float32) (totalLines, visStart, visCount int, contentH, mmOffsetY, sliderTop, sliderH float32) {
				totalLines = 1
				if st.Buffer != nil && st.Buffer.LineCount() > 0 {
					totalLines = st.Buffer.LineCount()
				}
				effLH := st.LineHeight
				if effLH <= 0 {
					effLH = 1.5
				}
				fontSz := st.Font.Size
				if fontSz <= 0 {
					fontSz = 13
				}
				linePx := max(float64(12), float64(fontSz*effLH))
				firstVis, lastVis := st.VisibleLines()
				viewH := st.ViewportHeight()
				if lastVis < firstVis || (firstVis == 0 && lastVis == 0 && viewH > 0) {
					visStart = max(0, min(totalLines-1, int(math.Floor(st.ScrollY()/linePx))))
					visCount = max(1, int(math.Ceil(viewH/linePx)))
				} else {
					visStart = max(0, min(totalLines-1, firstVis))
					visCount = max(1, lastVis-firstVis+1)
				}
				if visCount > totalLines {
					visCount = totalLines
				}

				usableH := max(float32(1), rH-editorMinimapPadY*2)
				sampledLines := totalLines
				if cache.stride > 1 {
					sampledLines = (totalLines + cache.stride - 1) / cache.stride
				}
				contentH = float32(sampledLines) * editorMinimapRowPitch
				maxScrollLines := max(1, totalLines-visCount)
				scrollRatio := float32(visStart) / float32(maxScrollLines)
				if scrollRatio < 0 {
					scrollRatio = 0
				} else if scrollRatio > 1 {
					scrollRatio = 1
				}
				if contentH > usableH {
					mmOffsetY = scrollRatio * (contentH - usableH)
				}
				sliderH = (float32(visCount) / float32(totalLines)) * contentH
				if sliderH < 22 {
					sliderH = 22
				}
				if sliderH > usableH {
					sliderH = usableH
				}
				rawTop := (float32(visStart)/float32(totalLines))*contentH - mmOffsetY
				if rawTop < 0 {
					rawTop = 0
				}
				if rawTop+sliderH > usableH {
					rawTop = max(0, usableH-sliderH)
				}
				sliderTop = editorMinimapPadY + rawTop
				return
			}

			mmBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.W < 8 || r.H < 8 {
					return
				}
				lastRectH = r.H
				cache.sync(st.Buffer, st.DiffBase)
				totalLines, _, _, contentH, mmOffsetY, sliderTop, sliderH := calcMetrics(r.H)
				lastSliderTop = sliderTop
				lastSliderH = sliderH

				// 1. 视口滑块底色（VS Code 风格：静置轻透明、悬浮提亮、拖拽带主题强调色）
				sliderRect := ui.Rect{X: r.X + 1, Y: r.Y + sliderTop, W: max(0, r.W-2), H: sliderH}
				sliderBg := p.Text.Alpha(0.08)
				sliderBd := p.Text.Alpha(0.14)
				if dragging {
					sliderBg = p.Accent.Alpha(0.22)
					sliderBd = p.Accent.Alpha(0.55)
				} else if hovered {
					sliderBg = p.Text.Alpha(0.14)
					sliderBd = p.Accent.Alpha(0.32)
				}
				pt.Fill(sliderRect, sliderBg, 3)
				pt.Border(sliderRect, sliderBd, 1, 3)

				// 2. 逐行绘制代码缩略微块（仅遍历当前小地图视口内行，零堆分配）
				availW := max(float32(8), r.W-editorMinimapPadX*2-2)
				colScale := availW / editorMinimapMaxCols
				codeCol := p.TextSecondary.Alpha(0.48)
				commentCol := p.Success.Alpha(0.42)
				accentCol := p.Accent.Alpha(0.62)
				strCol := p.Cyan.Alpha(0.48)
				if !p.Dark {
					codeCol = p.TextSecondary.Alpha(0.42)
					commentCol = p.Success.Alpha(0.48)
					accentCol = p.Accent.Alpha(0.58)
				}

				firstRow := max(0, int(math.Floor(float64(mmOffsetY/editorMinimapRowPitch))))
				lastRow := min(len(cache.rows)-1, int(math.Ceil(float64((mmOffsetY+r.H)/editorMinimapRowPitch))))
				for i := firstRow; i <= lastRow; i++ {
					row := cache.rows[i]
					y := r.Y + editorMinimapPadY + float32(i)*editorMinimapRowPitch - mmOffsetY
					if y+editorMinimapBarH < r.Y || y > r.Y+r.H {
						continue
					}
					if row.diffTag != mmDiffNone {
						diffCol := p.Warning.Alpha(0.85)
						if row.diffTag == mmDiffAdded {
							diffCol = p.Success.Alpha(0.85)
						}
						pt.Fill(ui.Rect{X: r.X + 1.5, Y: y, W: 2.5, H: editorMinimapRowPitch}, diffCol, 0.5)
					}
					if row.kind == mmKindBlank || row.len1 == 0 {
						continue
					}
					col := codeCol
					switch row.kind {
					case mmKindComment:
						col = commentCol
					case mmKindAccent:
						col = accentCol
					case mmKindString:
						col = strCol
					}
					x1 := r.X + editorMinimapPadX + float32(row.indent)*colScale
					w1 := max(float32(1.5), float32(row.len1)*colScale)
					if x1 < r.X+r.W-2 {
						w1 = min(w1, r.X+r.W-2-x1)
						pt.Fill(ui.Rect{X: x1, Y: y, W: w1, H: editorMinimapBarH}, col, 0.5)
					}
					if row.len2 > 0 {
						x2 := r.X + editorMinimapPadX + float32(row.off2)*colScale
						w2 := max(float32(1.5), float32(row.len2)*colScale)
						if x2 < r.X+r.W-2 {
							w2 = min(w2, r.X+r.W-2-x2)
							pt.Fill(ui.Rect{X: x2, Y: y, W: w2, H: editorMinimapBarH}, col.Alpha(0.72), 0.5)
						}
					}
				}

				// 3. 当前光标行指示细线
				if opts.CursorLine != nil && totalLines > 0 {
					curLine := opts.CursorLine()
					if curLine >= 0 && curLine < totalLines {
						cy := r.Y + editorMinimapPadY + (float32(curLine)/float32(totalLines))*contentH - mmOffsetY
						if cy >= r.Y && cy <= r.Y+r.H-2 {
							pt.Fill(ui.Rect{X: r.X + 1, Y: cy, W: max(0, r.W-2), H: 1.8}, p.Accent.Alpha(0.85), 0.5)
						}
					}
				}
			})

			scrollToMinimapY := func(py float32, useGrabOffset bool) {
				if lastRectH <= 0 || st.Buffer == nil {
					return
				}
				totalLines, _, visCount, contentH, _, _, sliderH := calcMetrics(lastRectH)
				usableH := max(float32(1), lastRectH-editorMinimapPadY*2)
				maxScrollLines := max(0, totalLines-visCount)
				if maxScrollLines == 0 {
					st.SetScrollY(0)
					notifyScroll()
					repaintMinimap()
					return
				}
				var ratio float32
				if contentH <= usableH {
					centerY := py - editorMinimapPadY
					if useGrabOffset {
						topLineY := py - dragGrabOffset - editorMinimapPadY
						ratio = topLineY / max(float32(1), contentH-sliderH)
					} else {
						targetLine := int(math.Round(float64((centerY / max(float32(1), contentH)) * float32(totalLines))))
						topLine := max(0, min(maxScrollLines, targetLine-visCount/2))
						st.SetScrollY(st.LineTop(topLine))
						notifyScroll()
						repaintMinimap()
						return
					}
				} else {
					if useGrabOffset {
						topPos := py - dragGrabOffset - editorMinimapPadY
						ratio = topPos / max(float32(1), usableH-sliderH)
					} else {
						centerPos := py - editorMinimapPadY - sliderH/2
						ratio = centerPos / max(float32(1), usableH-sliderH)
					}
				}
				if ratio < 0 {
					ratio = 0
				} else if ratio > 1 {
					ratio = 1
				}
				topLine := int(math.Round(float64(ratio) * float64(maxScrollLines)))
				topLine = max(0, min(maxScrollLines, topLine))
				st.SetScrollY(st.LineTop(topLine))
				notifyScroll()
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
					st.SetScrollY(max(0, st.ScrollY()+float64(ev.DY)))
					notifyScroll()
					repaintMinimap()
					return true
				}
				return false
			})
		})
	})
}
