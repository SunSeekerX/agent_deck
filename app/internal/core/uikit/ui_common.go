package uikit

import (
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BeijingLoc 保留北京时间固定时区，供基准快照与兼容格式化复用
var BeijingLoc = time.FixedZone("Asia/Shanghai", 8*3600)

// KVLabelWidth 按当前语言是否为 CJK 返回表单键值标签列宽度
func KVLabelWidth(locale string, cjkW, nonCJKW float32) float32 {
	if i18n.IsCJK(locale) {
		return cjkW
	}
	return nonCJKW
}

// TimeZoneBadge 返回时间点在指定时区下的简洁时区标识（如 UTC+8、UTC、EST）
func TimeZoneBadge(t time.Time, loc *time.Location, normalizedTZ string) string {
	if loc == nil {
		loc = time.Local
	}
	lt := t.In(loc)
	if normalizedTZ == "Asia/Shanghai" {
		return "UTC+8"
	}
	if normalizedTZ == "UTC" {
		return "UTC"
	}
	name, offset := lt.Zone()
	if name != "" && len(name) <= 5 && isASCIIAlphaNum(name) {
		return name
	}
	h := offset / 3600
	m := (offset % 3600) / 60
	if m == 0 {
		return fmt.Sprintf("UTC%+d", h)
	}
	if m < 0 {
		m = -m
	}
	return fmt.Sprintf("UTC%+d:%02d", h, m)
}

func isASCIIAlphaNum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '-') {
			return false
		}
	}
	return true
}

// FormatDateTime 按指定时区格式化标准日期时间
func FormatDateTime(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "-"
	}
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc).Format("2006-01-02 15:04:05")
}

// FormatDateTimeWithTZ 按指定时区格式化带时区徽标的日期时间
func FormatDateTimeWithTZ(t time.Time, loc *time.Location, normalizedTZ string) string {
	if t.IsZero() {
		return "-"
	}
	return FormatDateTime(t, loc) + " (" + TimeZoneBadge(t, loc, normalizedTZ) + ")"
}

// FormatDateTimeMillis 按指定时区格式化毫秒时间戳
func FormatDateTimeMillis(ms int64, loc *time.Location) string {
	if ms <= 0 {
		return "-"
	}
	return FormatDateTime(time.UnixMilli(ms), loc)
}

// FormatDateTimeMillisWithTZ 按指定时区格式化带时区徽标的毫秒时间戳
func FormatDateTimeMillisWithTZ(ms int64, loc *time.Location, normalizedTZ string) string {
	if ms <= 0 {
		return "-"
	}
	return FormatDateTimeWithTZ(time.UnixMilli(ms), loc, normalizedTZ)
}

// FormatCompactRelativeTimeAt 将时间点格式化为紧凑友好的相对时间（如 刚刚 / 35s 前 / 12m 前 / 2h 前 / 3d 前）
func FormatCompactRelativeTimeAt(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	diff := now.Sub(t)
	if diff >= -30*time.Second && diff < 5*time.Second {
		return i18n.T("t_time_rel_just_now")
	}
	if diff > 0 {
		switch {
		case diff < time.Minute:
			return i18n.Tf("t_time_rel_seconds_ago", i18n.Args{"n": int(diff / time.Second)})
		case diff < time.Hour:
			return i18n.Tf("t_time_rel_minutes_ago", i18n.Args{"n": int(diff / time.Minute)})
		case diff < 24*time.Hour:
			return i18n.Tf("t_time_rel_hours_ago", i18n.Args{"n": int(diff / time.Hour)})
		case diff < 30*24*time.Hour:
			return i18n.Tf("t_time_rel_days_ago", i18n.Args{"n": int(diff / (24 * time.Hour))})
		case diff < 365*24*time.Hour:
			return i18n.Tf("t_time_rel_months_ago", i18n.Args{"n": int(diff / (30 * 24 * time.Hour))})
		default:
			return i18n.Tf("t_time_rel_years_ago", i18n.Args{"n": int(diff / (365 * 24 * time.Hour))})
		}
	}
	fut := -diff
	switch {
	case fut < time.Minute:
		return i18n.Tf("t_time_rel_in_seconds", i18n.Args{"n": int(fut / time.Second)})
	case fut < time.Hour:
		return i18n.Tf("t_time_rel_in_minutes", i18n.Args{"n": int(fut / time.Minute)})
	case fut < 24*time.Hour:
		return i18n.Tf("t_time_rel_in_hours", i18n.Args{"n": int(fut / time.Hour)})
	default:
		return i18n.Tf("t_time_rel_in_days", i18n.Args{"n": int(fut / (24 * time.Hour))})
	}
}

// FormatCompactRelativeTime 将毫秒时间戳格式化为紧凑友好的相对时间（如 35s 前 / 12m 前 / 2h 前）
func FormatCompactRelativeTime(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	return FormatCompactRelativeTimeAt(time.UnixMilli(ms), now)
}

// FormatDateTimeWithRelative 按业务时区格式化完整日期时间（YYYY-MM-DD HH:mm:ss）并附带友好相对时间
func FormatDateTimeWithRelative(ms int64, now time.Time, loc *time.Location, normalizedTZ string, includeTZBadge bool) string {
	if ms <= 0 {
		return "-"
	}
	var abs string
	if includeTZBadge {
		abs = FormatDateTimeMillisWithTZ(ms, loc, normalizedTZ)
	} else {
		abs = FormatDateTimeMillis(ms, loc)
	}
	rel := FormatCompactRelativeTime(ms, now)
	if rel == "" {
		return abs
	}
	return abs + " · " + rel
}

// FormatShortTime 按指定时区格式化紧凑时间（当日显示时分、当年显示月日时分、跨年显示年月日）
func FormatShortTime(ms int64, loc *time.Location) string {
	if ms <= 0 {
		return "-"
	}
	if loc == nil {
		loc = time.Local
	}
	t := time.UnixMilli(ms).In(loc)
	now := time.Now().In(loc)
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02")
}

// FormatBeijingTime 使用固定北京时间格式化日期时间（兼容历史调用）
func FormatBeijingTime(t time.Time) string {
	return FormatDateTime(t, BeijingLoc)
}

// FormatBeijingMillis 使用固定北京时间格式化毫秒时间戳（兼容历史调用）
func FormatBeijingMillis(ms int64) string {
	return FormatDateTimeMillis(ms, BeijingLoc)
}

// FormatBeijingShort 使用固定北京时间格式化紧凑时间（兼容历史调用）
func FormatBeijingShort(ms int64) string {
	return FormatShortTime(ms, BeijingLoc)
}

// FormatBytes 将字节数格式化为紧凑可读体积（B / KB / MB）
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// FormatTokens 将 Token 数量格式化为紧凑可读字符串（1.2K / 3.45M）
func FormatTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// MaskSecret 对敏感密钥进行前后留 4 位打码展示
func MaskSecret(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return i18n.T("t_common_unconfigured")
	}
	if len(s) <= 8 {
		return "••••••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

// TruncateText 按 Unicode 字符数截断文本并在末尾追加省略号
func TruncateText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	if maxRunes <= 1 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-1]) + "…"
}

// BoolToFloat 将布尔值转换为动画插值用的 0/1 浮点值
func BoolToFloat(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// --- 共享原生 GPU 控件封装 ---

func activeAccentFG(p Palette) style.Color {
	if p.AccentActiveFG.A > 0 {
		return p.AccentActiveFG
	}
	return computeActiveAccentFG(p)
}

// RenderIconButton 渲染 30x30 紧凑纯图标按钮（仅用于关闭、日夜/语言等零认知成本图标）
func RenderIconButton(p Palette, key string, icon *ui.SVG, tip string, active bool, onClick ...func()) ui.Element {
	attrs := []style.Attr{
		style.Width(30),
		style.Height(30),
		style.Radius(p.ControlRadius),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Cursor(style.CursorPointer),
		style.BorderWidth(1),
		ControlMotion,
	}
	if active {
		attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs, style.BorderColor(style.Transparent), style.Hover(style.Background(p.SurfaceSub)))
	}
	btn := ui.ButtonBase().Key("ib-"+key).Style(attrs...).Label(tip)
	col := p.TextSecondary
	if active {
		col = activeAccentFG(p)
	}
	btn.Children(func() {
		ui.Icon(icon).Style(style.Width(14.5), style.Height(14.5), style.TextColor(col))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(Action(onClick[0]))
	}
	return btn
}

// RenderPillButton 渲染带清晰文字标签与可选图标的次级胶囊按钮
func RenderPillButton(p Palette, key string, icon *ui.SVG, label string, active bool, onClick ...func()) ui.Element {
	attrs := []style.Attr{
		style.MinHeight(28),
		style.Padding(4, 10),
		style.Radius(p.ControlRadius),
		style.Align(style.Center),
		style.Gap(5),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.BorderWidth(1),
		ControlMotion,
	}
	if active {
		attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder.Alpha(0.55)))
	} else {
		attrs = append(attrs,
			style.Background(p.SurfaceSub.Alpha(0.76)),
			style.BorderColor(style.Transparent),
			style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
		)
		if p.PresetID == "smartisan" && p.InnerGlow.A > 0 {
			attrs = append(attrs, style.Shadow(style.BoxShadow{X: 0, Y: 1, Color: p.InnerGlow, Inset: true}))
		}
	}
	btn := ui.ButtonBase().Key("pb-"+key).Style(attrs...).Label(label)
	fg := p.TextSecondary
	if active {
		fg = activeAccentFG(p)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(13), style.Height(13), style.TextColor(fg), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(Action(onClick[0]))
	}
	return btn
}

// RenderPrimaryAction 渲染主题强调色主操作按钮
func RenderPrimaryAction(p Palette, key string, icon *ui.SVG, label string, onClick ...func()) ui.Element {
	btn := ui.ButtonBase().Key("pa-"+key).Style(
		style.MinHeight(30),
		style.Padding(5, 12),
		style.Align(style.Center),
		style.Gap(6),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		ControlMotion,
	).Label(label)
	StylePrimaryButton(btn, p, false, false)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(13.5), style.Height(13.5), style.TextColor(p.AccentText), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.AccentText), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(Action(onClick[0]))
	}
	return btn
}

// RenderDangerAction 渲染高风险/删除/终止类危险动作按钮
func RenderDangerAction(p Palette, key string, icon *ui.SVG, label string, onClick ...func()) ui.Element {
	btn := ui.ButtonBase().Key("da-"+key).Style(
		style.MinHeight(28),
		style.Padding(4, 10),
		style.Radius(p.ControlRadius),
		style.Align(style.Center),
		style.Gap(5),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Background(p.DangerSoft),
		style.BorderWidth(1),
		style.BorderColor(style.Transparent),
		style.TextColor(p.Danger),
		style.Hover(style.Background(p.Danger), style.BorderColor(p.Danger), style.TextColor(p.AccentText)),
		ControlMotion,
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(13), style.Height(13), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(Action(onClick[0]))
	}
	return btn
}

// RenderBadge 渲染圆角胶囊状态徽章
func RenderBadge(p Palette, bg, fg style.Color, text string) {
	ui.Box().Style(style.Padding(2, 7), style.Radius(99), style.Background(bg), style.NoShrink(true)).Children(func() {
		ui.Text(text).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true))
	})
}

// RenderTinyTag 渲染超紧凑元数据微标签
func RenderTinyTag(p Palette, bg, fg style.Color, text string) {
	ui.Box().Style(style.Padding(1, 5), style.Radius(5), style.Background(bg), style.NoShrink(true)).Children(func() {
		ui.Text(text).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.SingleLine(true))
	})
}

// RenderSectionHeader 渲染模块内统一的区块标题与副说明行
func RenderSectionHeader(p Palette, title, subtitle string) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.Text(title).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
		if subtitle != "" {
			ui.Text(subtitle).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
		}
	})
}

// RenderFieldLabel 渲染表单项标题与右侧辅助说明
func RenderFieldLabel(p Palette, label, hint string) {
	ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
		if hint != "" {
			ui.Text(hint).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
		}
	})
}

// RenderStyledInput 渲染带主题圆角、描边与拟物内凹效果的文本输入框
func RenderStyledInput(p Palette, key string, val *string, placeholder, a11yLabel string, password bool) *ui.TextInputElement {
	sig := BindString(val)
	var inp *ui.TextInputElement
	box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center))
	StyleInputBox(box, p, false)
	box.Children(func() {
		inp = ui.TextInputBase(sig).Placeholder(placeholder).Password(password)
		inp.Key(key).Label(a11yLabel).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
	})
	return inp
}

// RenderToggleChip 渲染筛选栏使用的可切换圆角芯片
func RenderToggleChip(p Palette, key, label string, active bool, onClick ...func()) ui.Element {
	attrs := []style.Attr{
		style.MinHeight(25),
		style.Padding(3, 9),
		style.Radius(p.ChipRadius),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.BorderWidth(1),
		ControlMotion,
	}
	if active {
		attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder.Alpha(0.55)))
	} else {
		attrs = append(attrs,
			style.Background(p.SurfaceSub.Alpha(0.72)),
			style.BorderColor(style.Transparent),
			style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.Border)),
		)
	}
	btn := ui.ButtonBase().Key("chip-"+key).Style(attrs...).Label(label)
	fg := p.TextSecondary
	if active {
		fg = activeAccentFG(p)
	}
	btn.Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(Action(onClick[0]))
	}
	return btn
}

// RenderMetricTile 渲染指标概览数字卡片（等宽数字对齐）
func RenderMetricTile(p Palette, label, value, sub string, valColor style.Color) {
	tile := ui.Column().Selectable().Style(style.Grow(1), style.MinWidth(120), style.Padding(10, 12), style.Gap(3))
	StyleCard(tile, p, false, false).Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(p.TextMuted), style.SingleLine(true))
		ui.Text(value).Style(style.FontSize(p.FS(19)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(valColor), style.SingleLine(true)).ContentTransition(NumericTransition)
		if sub != "" {
			ui.Text(sub).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary), style.SingleLine(true))
		}
	})
}

// RenderCopyIconButton 渲染紧凑复制小图标按钮，并在点击时触发 onCopy 回调
func RenderCopyIconButton(p Palette, key, label, value string, onCopy func(label, value string)) ui.Element {
	if strings.TrimSpace(value) == "" {
		return ui.Element{}
	}
	btn := ui.ButtonBase().Key("cp-"+key).Style(
		style.Width(22),
		style.Height(22),
		style.Radius(5),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.TextColor(p.TextMuted),
		style.Hover(style.Background(p.AccentSoft), style.TextColor(activeAccentFG(p))),
	).Label(i18n.Tf("t_common_copy_item", i18n.Args{"item": label}))
	btn.Children(func() {
		ui.Icon(IconCopy).Style(style.Width(11.5), style.Height(11.5))
	})
	if onCopy != nil {
		btn.OnClick(Action(func() { onCopy(label, value) }))
	}
	return btn
}

// RenderCopyPillButton 渲染带文字的一键复制胶囊按钮，并在点击时触发 onCopy 回调
func RenderCopyPillButton(p Palette, key, btnLabel, toastLabel, value string, onCopy func(label, value string)) ui.Element {
	if strings.TrimSpace(value) == "" {
		return ui.Element{}
	}
	btn := ui.ButtonBase().Key("cpb-"+key).Style(
		style.MinHeight(22),
		style.Padding(2, 7),
		style.Radius(6),
		style.Align(style.Center),
		style.Gap(4),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Background(p.SurfaceSub.Alpha(0.72)),
		style.BorderWidth(1),
		style.BorderColor(style.Transparent),
		style.TextColor(p.TextSecondary),
		style.Hover(style.Background(p.AccentSoft), style.BorderColor(style.Transparent), style.TextColor(activeAccentFG(p))),
	).Label(btnLabel)
	btn.Children(func() {
		ui.Icon(IconCopy).Style(style.Width(11), style.Height(11), style.NoShrink(true))
		ui.Text(btnLabel).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(500))), style.SingleLine(true))
	})
	if onCopy != nil {
		btn.OnClick(Action(func() { onCopy(toastLabel, value) }))
	}
	return btn
}

// RenderLoadingDots 渲染克制柔和的 60fps 三点呼吸指示器（纯 GPU Painter 零布局重建）
func RenderLoadingDots(key string, col style.Color, dotSize float32) {
	if dotSize <= 0 {
		dotSize = 3.5
	}
	gap := float32(2.5)
	totalW := dotSize*3 + gap*2
	ui.Box().Key("ld-"+key).Style(style.Width(totalW), style.Height(dotSize+2), style.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.AnimationFrame()
		phase := float32(pt.Now().UnixMilli()%1350) / 1350.0
		cy := r.Y + r.H/2
		rad := dotSize / 2
		for i := 0; i < 3; i++ {
			off := phase - float32(i)*0.22
			for off < 0 {
				off += 1.0
			}
			wave := off * 2.0
			if wave > 1.0 {
				wave = 2.0 - wave
			}
			alpha := 0.20 + 0.58*wave
			cx := r.X + rad + float32(i)*(dotSize+gap)
			var dot ui.Path
			dot.Circle(cx, cy, rad)
			pt.FillPath(&dot, col.Alpha(alpha))
		}
	})
}

// RenderIndeterminateBar 渲染细长柔和的 60fps 往复进度条（默认 3px 细轨，纯 GPU Painter 零布局重建）
func RenderIndeterminateBar(p Palette, key string, fg style.Color, trackH float32) {
	if trackH <= 0 {
		trackH = 3
	}
	ui.Box().Key("ibar-"+key).Style(
		style.Width(style.Fill),
		style.Height(trackH),
		style.Radius(99),
		style.Background(p.SurfaceSub),
		style.Overflow(style.Clip),
		style.NoShrink(true),
	).Direction(ui.LeftToRight).Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.AnimationFrame()
		raw := float32(pt.Now().UnixMilli()%2000) / 2000.0
		ping := raw * 2.0
		if ping > 1.0 {
			ping = 2.0 - ping
		}
		eased := ping * ping * (3 - 2*ping)
		barW := r.W * 0.28
		barX := r.X + (r.W-barW)*eased
		pt.Fill(ui.Rect{X: barX, Y: r.Y, W: barW, H: r.H}, fg.Alpha(0.72), trackH/2)
	})
}

// RenderBusyLoadingCard 渲染克制清晰的内容区任务加载状态卡片（中性底色 + 细进度条 + 命令与网速遥测）
func RenderBusyLoadingCard(p Palette, key, title, detail, cmdLine, metricsLine string, determinate bool, pct float32, cancelLbl string, onCancel func()) {
	ui.Column().Key("blc-"+key).Style(
		style.Width(style.Fill),
		style.Padding(9, 13),
		style.Gap(6),
		style.Radius(10),
		style.Background(p.SurfaceSub),
		style.BorderWidth(1),
		style.BorderColor(p.Border),
		style.NoShrink(true),
	).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			RenderLoadingDots(key+"-dots", p.Accent, 3.5)
			ui.Column().Style(style.Grow(1), style.MinWidth(180), style.Gap(1)).Children(func() {
				ui.Text(title).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
				if detail != "" {
					ui.Text(detail).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
				}
			})
			if onCancel != nil && cancelLbl != "" {
				RenderPillButton(p, key+"-cancel", IconClose, cancelLbl, false, onCancel)
			}
		})
		if cmdLine != "" {
			ui.Row().Style(
				style.Width(style.Fill),
				style.Padding(4, 8),
				style.Radius(6),
				style.Background(p.Card),
				style.BorderWidth(1),
				style.BorderColor(p.Border),
				style.Align(style.Center),
				style.Gap(6),
			).Children(func() {
				ui.Icon(IconTerminal).Style(style.Width(11.5), style.Height(11.5), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text(cmdLine).Style(
					style.Grow(1),
					style.MinWidth(0),
					style.FontSize(p.FS(10.5)),
					style.Font(p.Mono()),
					style.FontWeight(style.Weight(p.MonoWeight())),
					style.TextColor(p.TextSecondary),
					style.SingleLine(true),
				).Direction(ui.LeftToRight)
			})
		}
		if metricsLine != "" {
			ui.Text(metricsLine).Style(
				style.FontSize(p.FS(10.5)),
				style.Font(p.Mono()),
				style.FontWeight(style.Weight(p.MonoWeight())),
				style.FontFeatures("tnum"),
				style.TextColor(p.TextSecondary),
			).Direction(ui.LeftToRight)
		}
		if determinate {
			clamped := pct
			if clamped < 3 {
				clamped = 3
			}
			if clamped > 100 {
				clamped = 100
			}
			ui.Box().Style(style.Width(style.Fill), style.Height(3.5), style.Radius(99), style.Background(p.Card), style.Overflow(style.Clip)).Direction(ui.LeftToRight).Children(func() {
				ui.Box().Style(style.Width(style.Percent(clamped)), style.Height(style.Fill), style.Radius(99), style.Background(p.Accent.Alpha(0.80)))
			})
		} else {
			RenderIndeterminateBar(p, key+"-bar", p.Accent, 3)
		}
	})
}

// AttachResponsiveWheelScroll 为纵向 ScrollView 绑定响应式快速滚轮加速，并可选将标题/工具栏等非滚区（forwarders）的滚轮透传到该 ScrollView：
//   - 触控板精准滚动（Precise=true）保持原生 1:1 像素跟随，不干扰惯性手势；
//   - 鼠标滚轮短时间内连续同向快速滚动时平滑加速（1.25× → 2.55×）并缩短缓动时长（90ms EaseOut），消除长列表在紧凑视口中发粘/不敏感的手感；
//   - 滚动已触达顶/底边界时返回 false，自动把滚轮交还外层容器。
func AttachResponsiveWheelScroll(sv ui.Element, st *ui.ScrollState, forwarders ...ui.Element) *ui.ScrollState {
	if st == nil {
		st = ui.NewScrollState()
	}
	sv.TrackScroll(st)

	handleWheel := newResponsiveWheelHandler(st)
	sv.OnScroll(func(ev ui.ScrollEvent) bool {
		return handleWheel(ev, false)
	})
	for _, f := range forwarders {
		f.OnScroll(func(ev ui.ScrollEvent) bool {
			return handleWheel(ev, true)
		})
	}
	return st
}

func newResponsiveWheelHandler(st *ui.ScrollState) func(ev ui.ScrollEvent, fromForwarder bool) bool {
	var (
		lastAt   time.Time
		lastDir  float32
		streak   int
		lastCurY float32
		targetY  float32
	)
	return func(ev ui.ScrollEvent, fromForwarder bool) bool {
		if ev.DY == 0 || ev.Mods != 0 {
			return false
		}
		curY, maxY := st.Y(), st.MaxY()
		if maxY <= 0.5 {
			return false
		}
		if ev.Precise {
			if !fromForwarder {
				return false
			}
			nextY := curY + ev.DY
			if nextY < 0 {
				nextY = 0
			} else if nextY > maxY {
				nextY = maxY
			}
			if nextY == curY {
				return false
			}
			lastAt = time.Time{}
			streak = 0
			lastCurY = nextY
			targetY = nextY
			st.ScrollTo(st.X(), nextY)
			return true
		}

		dir := float32(1)
		if ev.DY < 0 {
			dir = -1
		}
		now := time.Now()
		dt := now.Sub(lastAt)
		externalMoved := false
		if !lastAt.IsZero() && dir == lastDir {
			const eps = float32(1.5)
			if dir > 0 {
				if curY < lastCurY-eps || curY > targetY+eps {
					externalMoved = true
				}
			} else {
				if curY > lastCurY+eps || curY < targetY-eps {
					externalMoved = true
				}
			}
			if !externalMoved && dt > 110*time.Millisecond {
				diff := curY - targetY
				if diff < 0 {
					diff = -diff
				}
				if diff > eps {
					externalMoved = true
				}
			}
		}
		if lastAt.IsZero() || dt > 220*time.Millisecond || dir != lastDir || externalMoved {
			targetY = curY
			streak = 0
		} else if dt < 150*time.Millisecond {
			if streak < 6 {
				streak++
			}
		} else if streak > 0 {
			streak--
		}
		if (dir > 0 && targetY < curY) || (dir < 0 && targetY > curY) {
			targetY = curY
			streak = 0
		}

		if (dir > 0 && curY >= maxY-0.5 && targetY >= maxY-0.5) || (dir < 0 && curY <= 0.5 && targetY <= 0.5) {
			streak = 0
			return false
		}

		mult := float32(1.25) + float32(streak)*0.22
		nextY := targetY + ev.DY*mult
		if nextY < 0 {
			nextY = 0
		} else if nextY > maxY {
			nextY = maxY
		}
		lastCurY = curY
		targetY = nextY
		lastDir = dir
		lastAt = now
		st.ScrollTo(st.X(), nextY, ui.Animation{Duration: 90 * time.Millisecond, Ease: ui.EaseOut})
		return true
	}
}

// OverlaySafeTop 返回弹窗/抽屉的安全上边距，避免大弹窗或最大化弹窗侵入 Windows 隐藏标题栏（46px）与原生关闭按钮区域。
func OverlaySafeTop(c *ui.Context) float32 {
	top := float32(46)
	if c != nil {
		bar := c.TitleBar().Peek()
		if h := max(bar.Height, bar.Bottom); h > top {
			top = h
		}
	}
	return top
}

// OverlayMaxHeightFunc 返回随窗口尺寸动态收敛的弹窗最大高度，确保弹窗绝不侵入顶栏安全区或溢出底边。
func OverlayMaxHeightFunc(c *ui.Context, want, margin float32) func() float32 {
	return func() float32 {
		safeTop := OverlaySafeTop(c)
		avail := want
		if c != nil {
			if winH := c.Size().Get().Height; winH > 0 {
				avail = max(float32(280), winH-safeTop-margin)
			}
		}
		if want > 0 && want < avail {
			return want
		}
		return avail
	}
}

// RenderSegmented 构建严格跟随全局主题字号（p.FS(12)）、字重（p.FW）与配色令牌的分段切换控件，
// 保留 MyGo 原生键盘方向键与 ARIA RadioGroup 语义，避免裸 ui.Segmented 沿用默认大字号与硬编码样式。
func RenderSegmented(p Palette, selected *ui.Signal[int], labels ...string) *ui.ChoiceElement {
	ch := ui.Segmented(selected, labels...)
	trackRad := p.ControlRadius + 1.5
	if trackRad < 7 {
		trackRad = 7
	}
	segRad := p.ControlRadius - 0.5
	if segRad < 5 {
		segRad = 5
	}
	ch.Style(
		style.Padding(2.5),
		style.Gap(2),
		style.Radius(trackRad),
		style.Background(p.SurfaceSub),
		style.BorderWidth(1),
		style.BorderColor(p.Border),
	)
	activeShadow := style.BoxShadow{X: 0, Y: 1, Blur: 2, Color: p.ShadowCard}
	for i := range labels {
		ch.Choice(i).Style(
			style.MinHeight(26),
			style.Padding(4, 10),
			style.Radius(segRad),
			style.Cursor(style.CursorPointer),
			style.FontSize(p.FS(12)),
			style.FontWeight(style.Weight(p.FW(500))),
			style.TextColor(p.TextSecondary),
			style.Hover(style.Background(p.CardHover), style.TextColor(p.Text)),
			style.Pressed(style.Background(p.CardSelected)),
			style.Checked(
				style.Background(p.Card),
				style.TextColor(p.Text),
				style.FontWeight(style.Weight(p.FW(600))),
				style.Shadow(activeShadow),
			),
			ControlMotion,
		)
	}
	return ch
}
