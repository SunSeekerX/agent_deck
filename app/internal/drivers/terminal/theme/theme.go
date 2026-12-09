package termtheme

import (
	"fmt"
	"strings"

	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// EyeCareLight 返回与 AgentDeck 雾瓷白日间色板融合的护眼浅色终端主题。
func EyeCareLight() *terminal.Theme {
	return &terminal.Theme{
		Foreground:         style.Hex("#1B2230"),
		Background:         style.Hex("#F5F7FA"),
		Cursor:             style.Hex("#2563EB"),
		CursorText:         style.Hex("#F8FAFC"),
		Selection:          style.RGBA(37, 99, 235, 0.20),
		Search:             style.Hex("#FDE68A"),
		SearchText:         style.Hex("#1B2230"),
		SearchSelected:     style.Hex("#F59E0B"),
		SearchSelectedText: style.Hex("#FFFFFF"),
		Palette: [16]style.Color{
			style.Hex("#1E293B"), style.Hex("#C81E1E"), style.Hex("#0E8A5D"), style.Hex("#A16207"),
			style.Hex("#2563EB"), style.Hex("#7C3AED"), style.Hex("#0284C7"), style.Hex("#475569"),
			style.Hex("#64748B"), style.Hex("#DC2626"), style.Hex("#059669"), style.Hex("#B45309"),
			style.Hex("#1D4ED8"), style.Hex("#6D28D9"), style.Hex("#0369A1"), style.Hex("#0F172A"),
		},
	}
}

// EyeCareDark 返回与 AgentDeck 曜石蓝灰夜间色板融合的高对比护眼暗色终端主题。
func EyeCareDark() *terminal.Theme {
	return &terminal.Theme{
		Foreground:         style.Hex("#EDF2FA"),
		Background:         style.Hex("#131824"),
		Cursor:             style.Hex("#56CCF2"),
		CursorText:         style.Hex("#131824"),
		Selection:          style.RGBA(96, 165, 250, 0.34),
		Search:             style.Hex("#854D0E"),
		SearchText:         style.Hex("#FEF9C3"),
		SearchSelected:     style.Hex("#F59E0B"),
		SearchSelectedText: style.Hex("#0E121A"),
		Palette: [16]style.Color{
			style.Hex("#3B475E"), style.Hex("#FB7185"), style.Hex("#4ADE80"), style.Hex("#FCD34D"),
			style.Hex("#6CB4FF"), style.Hex("#C4B5FD"), style.Hex("#56CCF2"), style.Hex("#D6E0EE"),
			style.Hex("#90A3BE"), style.Hex("#FDA4AF"), style.Hex("#86EFAC"), style.Hex("#FDE68A"),
			style.Hex("#93C5FD"), style.Hex("#DDD6FE"), style.Hex("#7DD3FC"), style.Hex("#F8FAFC"),
		},
	}
}

// IsDarkColor 基于 Rec.601 相对亮度判断颜色是否属于深色背景。
func IsDarkColor(c style.Color) bool {
	return 299*int(c.R)+587*int(c.G)+114*int(c.B) < 128000
}

func colorFromHexOr(hex string, fallback style.Color) style.Color {
	if r, g, b, ok := termkit.ParseHexRGB(hex); ok {
		return style.RGB(r, g, b)
	}
	return fallback
}

// ColorSchemeToTerminalTheme 将通用 ColorScheme 转换为 MyGo 终端主题。
func ColorSchemeToTerminalTheme(s termkit.ColorScheme) *terminal.Theme {
	base := EyeCareDark()
	if !s.IsDark {
		base = EyeCareLight()
	}
	th := *base
	th.Background = colorFromHexOr(s.Background, base.Background)
	th.Foreground = colorFromHexOr(s.Foreground, base.Foreground)
	if s.Cursor != "" {
		th.Cursor = colorFromHexOr(s.Cursor, base.Cursor)
	}
	if s.CursorText != "" {
		th.CursorText = colorFromHexOr(s.CursorText, base.CursorText)
	}
	if s.Selection != "" {
		c := colorFromHexOr(s.Selection, base.Selection)
		th.Selection = style.RGBA(c.R, c.G, c.B, 0.32)
	}
	if s.SelectionText != "" {
		th.SelectionText = colorFromHexOr(s.SelectionText, base.SelectionText)
	}
	for i := range 16 {
		if s.Palette[i] != "" {
			th.Palette[i] = colorFromHexOr(s.Palette[i], base.Palette[i])
		}
	}
	return &th
}

// TerminalThemeToColorScheme 将 MyGo 终端主题转换为通用 ColorScheme（供导出）。
func TerminalThemeToColorScheme(id, name, source string, th *terminal.Theme) termkit.ColorScheme {
	toHex := func(c style.Color) string {
		if c.A == 0 {
			return ""
		}
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
	var s termkit.ColorScheme
	s.ID = id
	s.Name = name
	s.Source = source
	s.Background = toHex(th.Background)
	s.Foreground = toHex(th.Foreground)
	s.Cursor = toHex(th.Cursor)
	s.CursorText = toHex(th.CursorText)
	s.Selection = toHex(th.Selection)
	s.SelectionText = toHex(th.SelectionText)
	for i := range 16 {
		s.Palette[i] = toHex(th.Palette[i])
	}
	s.IsDark = IsDarkColor(th.Background)
	return s
}

// ResolveSingle 按主题 ID 解析单套终端主题，支持 auto:dark / auto:light、自定义配色与 600+ Ghostty 内置主题。
func ResolveSingle(id string, fallbackDark bool, custom []termkit.ColorScheme) *terminal.Theme {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		if fallbackDark {
			return EyeCareDark()
		}
		return EyeCareLight()
	}
	if strings.EqualFold(trimmed, "auto:light") {
		return EyeCareLight()
	}
	if strings.EqualFold(trimmed, "auto:dark") {
		return EyeCareDark()
	}
	for _, sc := range custom {
		if strings.EqualFold(sc.ID, trimmed) || strings.EqualFold(sc.Name, trimmed) {
			return ColorSchemeToTerminalTheme(sc)
		}
	}
	if gt, err := terminal.GhosttyTheme(trimmed); err == nil && gt != nil {
		return gt
	}
	if fallbackDark {
		return EyeCareDark()
	}
	return EyeCareLight()
}

// ApplyBrightness 按全局界面亮度百分比（70..130）克隆并微调终端主题明暗，不修改共享主题指针。
func ApplyBrightness(src *terminal.Theme, brightness int) *terminal.Theme {
	if src == nil {
		return nil
	}
	brightness = appcfg.ClampThemeBrightness(brightness)
	if brightness == appcfg.DefaultThemeBrightness {
		return src
	}

	th := *src
	delta := float32(brightness-100) / 100.0
	white := style.RGB(255, 255, 255)
	deepBlack := style.RGB(3, 4, 7)
	shift := func(c, target style.Color, t float32) style.Color {
		if c.A == 0 || t <= 0 {
			return c
		}
		if t > 0.92 {
			t = 0.92
		}
		a := c.A
		out := c.Mix(target, t)
		out.A = a
		return out
	}

	if IsDarkColor(th.Background) {
		if delta < 0 {
			mag := -delta
			th.Background = shift(th.Background, deepBlack, mag*1.90)
			th.Foreground = shift(th.Foreground, th.Background, mag*0.26)
			th.Cursor = shift(th.Cursor, deepBlack, mag*0.30)
			th.CursorText = shift(th.CursorText, deepBlack, mag*0.40)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], deepBlack, mag*0.34)
			}
		} else {
			mag := delta
			liftTarget := style.RGB(190, 200, 215).Mix(th.Foreground, 0.32)
			th.Background = shift(th.Background, liftTarget, mag*0.50)
			th.Foreground = shift(th.Foreground, white, mag*0.35)
			th.Cursor = shift(th.Cursor, white, mag*0.28)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], white, mag*0.25)
			}
		}
	} else {
		if delta < 0 {
			mag := -delta
			dimTarget := style.RGB(22, 26, 36).Mix(th.Foreground, 0.22)
			th.Background = shift(th.Background, dimTarget, mag*0.85)
			th.Foreground = shift(th.Foreground, deepBlack, mag*0.20)
			th.Cursor = shift(th.Cursor, deepBlack, mag*0.22)
			for i := range 16 {
				th.Palette[i] = shift(th.Palette[i], deepBlack, mag*0.22)
			}
		} else {
			mag := delta
			th.Background = shift(th.Background, white, mag*1.95)
		}
	}
	return &th
}

// Resolve 根据终端四态/兼容模式配置解析日间与夜间两套终端主题。
//   - auto: 跟随界面日夜切换内置护眼浅/暗主题
//   - dark: 无论界面亮暗，始终使用 DarkThemePreset（默认 auto:dark）
//   - light: 无论界面亮暗，始终使用 LightThemePreset（默认 auto:light）
//   - dual: 日间使用 LightThemePreset，夜间使用 DarkThemePreset
//   - single: 兼容旧固定单色配置
func Resolve(cfg appcfg.Config, custom []termkit.ColorScheme) (light, dark *terminal.Theme) {
	brightness := cfg.EffectiveThemeBrightness()
	switch cfg.Terminal.NormalizedThemeMode() {
	case "dark":
		th := ResolveSingle(cfg.Terminal.DarkThemePreset, true, custom)
		light, dark = th, th
	case "light":
		th := ResolveSingle(cfg.Terminal.LightThemePreset, false, custom)
		light, dark = th, th
	case "dual":
		light = ResolveSingle(cfg.Terminal.LightThemePreset, false, custom)
		dark = ResolveSingle(cfg.Terminal.DarkThemePreset, true, custom)
	case "single":
		id := strings.TrimSpace(cfg.Terminal.ThemePreset)
		if id == "" || strings.EqualFold(id, "auto") {
			light, dark = EyeCareLight(), EyeCareDark()
		} else {
			th := ResolveSingle(id, true, custom)
			light, dark = th, th
		}
	default:
		light, dark = EyeCareLight(), EyeCareDark()
	}
	return ApplyBrightness(light, brightness), ApplyBrightness(dark, brightness)
}

// Active 返回当前界面明暗状态下实际生效的终端主题。
func Active(light, dark *terminal.Theme, appDark bool) *terminal.Theme {
	if appDark && dark != nil {
		return dark
	}
	if light != nil {
		return light
	}
	if appDark {
		return EyeCareDark()
	}
	return EyeCareLight()
}

// Cache 按配置指纹稳定缓存 *terminal.Theme 指针，避免相同配置返回新指针触发 MyGo 终端全量重绘闪屏。
type Cache struct {
	fp    string
	rev   uint64
	light *terminal.Theme
	dark  *terminal.Theme
}

// Resolve 返回稳定指针的日/夜终端主题；仅当指纹或自定义配色版本号变化时重新解析。
func (c *Cache) Resolve(cfg appcfg.Config, custom []termkit.ColorScheme, customRev uint64) (light, dark *terminal.Theme) {
	fp := cfg.Terminal.ThemeFingerprint(cfg.EffectiveThemeBrightness())
	if c.light != nil && c.dark != nil && c.fp == fp && c.rev == customRev {
		return c.light, c.dark
	}
	c.light, c.dark = Resolve(cfg, custom)
	c.fp = fp
	c.rev = customRev
	return c.light, c.dark
}

// Invalidate 清空主题指针缓存，供自定义配色增删后强制刷新。
func (c *Cache) Invalidate() {
	c.fp = ""
	c.light = nil
	c.dark = nil
}

// BoostNativeDragAutoscroll 在左键按住拖选并超出 MyGo 终端上下边缘时，
// 按越界像素距离动态缩短下一帧间隔，实现拖出越远滚越快；未按住左键时零开销、不触发额外重绘。
func BoostNativeDragAutoscroll(tv ui.Element) {
	c := ui.Current()
	if c == nil || !tv.Valid() {
		return
	}
	var (
		dragging bool
		lastY    float32
		cancel   func()
	)
	var schedule func()
	schedule = func() {
		if !dragging || !tv.Valid() {
			return
		}
		b := tv.Bounds()
		if interval := termkit.NativeDragAutoscrollInterval(lastY, b.H); interval > 0 {
			cancel = c.After(interval, func() {
				if dragging && tv.Valid() {
					tv.Repaint()
					schedule()
				}
			})
		}
	}
	tv.OnPointer(func(ev ui.PointerEvent) {
		if ev.Button != 0 {
			return
		}
		switch ev.Kind {
		case ui.PointerPress:
			dragging = true
			lastY = ev.Y
		case ui.PointerMove:
			if dragging {
				lastY = ev.Y
				if cancel == nil {
					schedule()
				}
			}
		case ui.PointerRelease, ui.PointerCancel:
			dragging = false
			if cancel != nil {
				cancel()
				cancel = nil
			}
		}
	})
	ui.OnCleanup(func() {
		dragging = false
		if cancel != nil {
			cancel()
			cancel = nil
		}
	})
}
