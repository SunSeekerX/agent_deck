package termtheme

import (
	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ScrollbarWidthPresets 定义终端外观面板的 5 档滚动条滑块宽度预设（DIP）。
var ScrollbarWidthPresets = []struct {
	ID    string
	Width int
}{
	{ID: "slim", Width: 4},
	{ID: "compact", Width: 6},
	{ID: "standard", Width: 10},
	{ID: "wide", Width: 14},
	{ID: "extra_wide", Width: 18},
}

// ResolveScrollbarStyle 根据 TerminalConfig 与终端前景色/明暗模式计算原生 ui.ScrollbarStyle。
// 统一供主终端、代码工作台嵌入式终端（通过 ui.Themed 注入 MyGo terminal.View）与 SSH 终端共用。
func ResolveScrollbarStyle(tc appcfg.TerminalConfig, termFg s.Color, dark bool) ui.ScrollbarStyle {
	if tc.NormalizedScrollbarMode() == "hidden" {
		// Thumb 设置非零 RGB + Alpha=0，防止 ui.ScrollbarStyle.Resolve 回退到全局主题滚动条颜色；
		// TrackWidth 设为极小正值避免右侧边缘抢占鼠标点击。
		return ui.ScrollbarStyle{
			TrackWidth: 0.001,
			ThumbWidth: 0.001,
			MinLength:  1,
			Thumb:      s.RGBA(1, 1, 1, 0),
			Hover:      s.RGBA(1, 1, 1, 0),
			Active:     s.RGBA(1, 1, 1, 0),
		}
	}

	thumbW := float32(tc.EffectiveScrollbarWidth())
	square := tc.NormalizedScrollbarStyle() == "square"
	var trackW, radius float32
	var flush bool
	if square {
		trackW = max(float32(10), thumbW)
		radius = 0
		flush = true
	} else {
		trackW = max(float32(10), thumbW+4)
		radius = thumbW / 2
		flush = false
	}

	minLen := max(float32(28), thumbW*2.6)

	var trackCol s.Color
	switch tc.NormalizedScrollbarTrack() {
	case "hidden":
		trackCol = s.Color{}
	case "always":
		if dark {
			trackCol = s.RGBA(255, 255, 255, 0.11)
		} else {
			trackCol = s.RGBA(15, 23, 42, 0.11)
		}
	default: // "auto"
		if dark {
			trackCol = s.RGBA(255, 255, 255, 0.055)
		} else {
			trackCol = s.RGBA(15, 23, 42, 0.055)
		}
	}

	base := termFg
	if base.A == 0 {
		if dark {
			base = s.Hex("#CBD5E1")
		} else {
			base = s.Hex("#334155")
		}
	}

	thumbAlpha := float32(0.38)
	hoverAlpha := float32(0.56)
	activeAlpha := float32(0.74)
	if !dark {
		thumbAlpha = 0.42
		hoverAlpha = 0.60
		activeAlpha = 0.76
	}

	return ui.ScrollbarStyle{
		TrackWidth: trackW,
		ThumbWidth: thumbW,
		Radius:     radius,
		Square:     square,
		Flush:      flush,
		MinLength:  minLen,
		Track:      trackCol,
		Thumb:      base.Alpha(thumbAlpha),
		Hover:      base.Alpha(hoverAlpha),
		Active:     base.Alpha(activeAlpha),
	}
}

// ScopedTerminalThemeCache 缓存注入了终端滚动条样式的 *ui.Theme，命中时零分配。
type ScopedTerminalThemeCache struct {
	base   *ui.Theme
	mode   string
	width  int
	style  string
	track  string
	dark   bool
	fg     s.Color
	cached *ui.Theme
}

// Theme 返回在 base 基础上仅覆盖 ScrollbarStyle 的派生主题指针。
func (c *ScopedTerminalThemeCache) Theme(base *ui.Theme, tc appcfg.TerminalConfig, termFg s.Color, dark bool) *ui.Theme {
	mode := tc.NormalizedScrollbarMode()
	width := tc.EffectiveScrollbarWidth()
	style := tc.NormalizedScrollbarStyle()
	track := tc.NormalizedScrollbarTrack()
	if c != nil && c.cached != nil && c.base == base && c.mode == mode && c.width == width && c.style == style && c.track == track && c.dark == dark && c.fg == termFg {
		return c.cached
	}
	var cp ui.Theme
	if base != nil {
		cp = *base
	} else if dark {
		cp = *ui.DarkTheme()
	} else {
		cp = *ui.LightTheme()
	}
	barStyle := ResolveScrollbarStyle(tc, termFg, dark)
	cp.ScrollbarStyle = barStyle
	cp.ScrollbarWidth = barStyle.ThumbWidth
	cp.Scrollbar = barStyle.Thumb
	out := &cp
	if c != nil {
		c.base = base
		c.mode = mode
		c.width = width
		c.style = style
		c.track = track
		c.dark = dark
		c.fg = termFg
		c.cached = out
	}
	return out
}

// RenderTerminalView 使用统一滚动条样式（ui.Themed）、拖拽加速与「始终显示」无闪烁接力绘制渲染 MyGo 原生终端。
// layout 回调负责设置外层容器布局（默认 Fill）。
func RenderTerminalView(
	key string,
	term *terminal.Terminal,
	handle *ui.Element,
	tc appcfg.TerminalConfig,
	termFg s.Color,
	dark bool,
	tracker *termkit.ScrollbarTracker,
	themeCache *ScopedTerminalThemeCache,
	layout func(host ui.Element),
) ui.Element {
	c := ui.Current()
	scoped := themeCache.Theme(c.Theme(), tc, termFg, dark)
	barStyle := scoped.ScrollbarStyle
	mode := tc.NormalizedScrollbarMode()

	host := ui.Themed(scoped).Key("tscroll-" + key)
	if layout != nil {
		layout(host)
	} else {
		host.Style(s.Width(s.Fill), s.Height(s.Fill))
	}

	var tv ui.Element
	host.Children(func() {
		tv = terminal.View(term).Key(key).Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Height(s.Fill))
		if handle != nil {
			tv.Ref(handle)
		}
		BoostNativeDragAutoscroll(tv)

		hovered := false
		dragging := false
		if tracker != nil {
			cols, rows := term.Size()
			if cols > 0 && rows > 0 {
				tracker.SetViewportSize(cols, rows)
			}
			host.OnHover(func(in bool) {
				hovered = in
				tv.Repaint()
			})
			tv.OnPointer(func(ev ui.PointerEvent) {
				if ev.Button != 0 {
					return
				}
				pressed := ev.Kind == ui.PointerPress || ev.Kind == ui.PointerMove
				if ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel {
					pressed = false
				}
				bounds := tv.Bounds()
				dragging = tracker.ObserveDrag(bounds.W, bounds.H, ev.X, ev.Y, barStyle.TrackWidth, barStyle.MinLength, barStyle.Flush, pressed)
				tv.Repaint()
			})

			if mode == "always" {
				tv.DrawOver(func(p *ui.Painter, r ui.Rect) {
					cols, rows := term.Size()
					if cols > 0 && rows > 0 {
						tracker.SetViewportSize(cols, rows)
					}
					total, viewRows, offset, altScreen := tracker.Snapshot()
					if altScreen || viewRows <= 0 {
						return
					}
					if total > viewRows {
						// 鼠标悬停或拖拽中由 MyGo 原生 drawScrollbar 直接渲染真实 Ghostty 位置，避免双重绘制
						if hovered || dragging {
							return
						}
						sb := ui.Scrollbar{
							Box:     r,
							View:    float32(viewRows),
							Content: float32(total),
							Offset:  float32(offset),
							Style:   barStyle,
						}
						p.Scrollbar(sb, ui.ScrollbarState{Color: termFg})
						return
					}
					// 尚无历史回滚行时，始终模式展示柔和轨道与极淡静态占位滑块，消除进出悬停闪烁
					drawIdleScrollbar(p, r, barStyle, termFg)
				})
			}
		} else if mode == "always" {
			host.OnHover(func(in bool) {
				hovered = in
				tv.Repaint()
			})
			tv.DrawOver(func(p *ui.Painter, r ui.Rect) {
				if hovered {
					return
				}
				drawIdleScrollbar(p, r, barStyle, termFg)
			})
		}
	})
	return tv
}

// DrawIdleScrollbar 绘制尚无溢出回滚行时「始终显示」模式的柔和轨道与静态滑块（供原生终端与 SSH 终端共享）。
func DrawIdleScrollbar(p *ui.Painter, r ui.Rect, style ui.ScrollbarStyle, termFg s.Color) {
	drawIdleScrollbar(p, r, style, termFg)
}

func drawIdleScrollbar(p *ui.Painter, r ui.Rect, style ui.ScrollbarStyle, termFg s.Color) {
	if style.TrackWidth < 1 || r.W <= style.TrackWidth || r.H <= 8 {
		return
	}
	if style.Track.A > 0 {
		p.Fill(ui.Rect{
			X: r.X + r.W - style.TrackWidth,
			Y: r.Y,
			W: style.TrackWidth,
			H: r.H,
		}, style.Track, 0)
	}
	inset := float32(2)
	if style.Flush {
		inset = 0
	}
	if r.H <= 2*inset+4 {
		return
	}
	across := (style.TrackWidth - style.ThumbWidth) / 2
	idleCol := termFg.Alpha(0.16)
	if termFg.A == 0 {
		idleCol = style.Thumb.Alpha(0.16)
	}
	p.Fill(ui.Rect{
		X: r.X + r.W - style.TrackWidth + across,
		Y: r.Y + inset,
		W: style.ThumbWidth,
		H: r.H - 2*inset,
	}, idleCol, style.Radius)
}

// ObserveTerminalKeyForScrollbar 将按键事件同步到 ScrollbarTracker，供 terminal.Options.OnKey 复用。
func ObserveTerminalKeyForScrollbar(tracker *termkit.ScrollbarTracker, term *terminal.Terminal, mods ui.Modifiers, key ui.Key) {
	if tracker == nil {
		return
	}
	rows := 24
	if term != nil {
		if _, r := term.Size(); r > 0 {
			rows = r
		}
	}
	scrollMods := mods == ui.Shift || mods == (ui.Ctrl|ui.Shift)
	if scrollMods {
		switch key {
		case ui.KeyPageUp:
			tracker.ObserveKeyScroll(-max(1, rows-1), false, false, false)
			return
		case ui.KeyPageDown:
			tracker.ObserveKeyScroll(max(1, rows-1), false, false, false)
			return
		case ui.KeyHome:
			tracker.ObserveKeyScroll(0, true, false, false)
			return
		case ui.KeyEnd:
			tracker.ObserveKeyScroll(0, false, true, false)
			return
		}
	}
	// 纯修饰键（MyGo 中统一以 KeyUnknown 上报）不触底；其余输入按键会令 Ghostty 自动滚回底部
	if key == ui.KeyUnknown {
		return
	}
	if mods&(ui.Ctrl|ui.Alt|ui.Cmd) == 0 || key == ui.KeyEnter || key == ui.KeyBackspace {
		tracker.ObserveKeyScroll(0, false, false, true)
	}
}
