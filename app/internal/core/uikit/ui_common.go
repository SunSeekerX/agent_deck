package uikit

import (
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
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

// RenderIconButton 渲染 30x30 紧凑纯图标按钮（仅用于关闭、日夜/语言等零认知成本图标）
func RenderIconButton(c *ui.Context, p Palette, key string, icon *ui.SVG, tip string, active bool) bool {
	btn := ui.ButtonBase(c.Key("ib-"+key)).Size(30, 30).Radius(p.ControlRadius).Center().
		Cursor(ui.CursorPointer).Label(tip)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub)
	}
	col := p.TextSecondary
	if active {
		col = p.Accent
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(14.5, 14.5).TextColor(col)
	})
	return btn.Clicked()
}

// RenderPillButton 渲染带清晰文字标签与可选图标的次级胶囊按钮
func RenderPillButton(c *ui.Context, p Palette, key string, icon *ui.SVG, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key("pb-"+key)).MinHeight(28).Padding(4, 10).Radius(p.ControlRadius).
		AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
		if p.PresetID == "smartisan" && p.InnerGlow.A > 0 {
			btn.InsetShadow(0, 1, 0, 0, p.InnerGlow)
		}
	}
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(12)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

// RenderPrimaryAction 渲染主题强调色主操作按钮
func RenderPrimaryAction(c *ui.Context, p Palette, key string, icon *ui.SVG, label string) bool {
	btn := ui.ButtonBase(c.Key("pa-"+key)).MinHeight(30).Padding(5, 12).
		AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	StylePrimaryButton(btn, p, btn.Hovered(), btn.Pressed())
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13.5, 13.5).TextColor(p.AccentText).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.AccentText).SingleLine()
	})
	return btn.Clicked()
}

// RenderDangerAction 渲染高风险/删除/终止类危险动作按钮
func RenderDangerAction(c *ui.Context, p Palette, key string, icon *ui.SVG, label string) bool {
	btn := ui.ButtonBase(c.Key("da-"+key)).MinHeight(28).Padding(4, 10).Radius(p.ControlRadius).
		AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if btn.Hovered() {
		btn.Background(p.Danger).Border(1, p.Danger)
	} else {
		btn.Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35))
	}
	fg := p.Danger
	if btn.Hovered() {
		fg = p.AccentText
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

// RenderBadge 渲染圆角胶囊状态徽章
func RenderBadge(c *ui.Context, p Palette, bg, fg ui.Color, text string) {
	ui.Box(c).Padding(2, 7).Radius(99).Background(bg).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
}

// RenderTinyTag 渲染超紧凑元数据微标签
func RenderTinyTag(c *ui.Context, p Palette, bg, fg ui.Color, text string) {
	ui.Box(c).Padding(1, 5).Radius(5).Background(bg).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(p.FS(9.5)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
	})
}

// RenderSectionHeader 渲染模块内统一的区块标题与副说明行
func RenderSectionHeader(c *ui.Context, p Palette, title, subtitle string) {
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		ui.Text(c, title).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
		}
	})
}

// RenderFieldLabel 渲染表单项标题与右侧辅助说明
func RenderFieldLabel(c *ui.Context, p Palette, label, hint string) {
	ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, label).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
		if hint != "" {
			ui.Text(c, hint).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
		}
	})
}

// RenderStyledInput 渲染带主题圆角、描边与拟物内凹效果的文本输入框
func RenderStyledInput(c *ui.Context, p Palette, key string, val *string, placeholder, a11yLabel string, password bool) {
	box := ui.Row(c).FillWidth().MinHeight(32).Padding(4, 9).AlignItems(ui.Center)
	StyleInputBox(box, p, false)
	box.Children(func() {
		inp := ui.TextInputBase(c.Key(key), val).Grow(1).MinWidth(0).
			FontSize(p.FS(12.5)).TextColor(p.Text).Placeholder(placeholder).Label(a11yLabel)
		if password {
			inp.Password()
		}
	})
}

// RenderToggleChip 渲染筛选栏使用的可切换圆角芯片
func RenderToggleChip(c *ui.Context, p Palette, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key("chip-"+key)).MinHeight(25).Padding(3, 9).Radius(p.ChipRadius).
		Center().Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

// RenderMetricTile 渲染指标概览数字卡片（等宽数字对齐）
func RenderMetricTile(c *ui.Context, p Palette, label, value, sub string, valColor ui.Color) {
	tile := ui.Column(c).Selectable().Grow(1).MinWidth(120).Padding(10, 12).Gap(3)
	StyleCard(tile, p, false, false).Children(func() {
		ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(500)).TextColor(p.TextMuted).SingleLine()
		ui.Text(c, value).FontSize(p.FS(19)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(valColor).SingleLine()
		if sub != "" {
			ui.Text(c, sub).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
		}
	})
}

// RenderCopyIconButton 渲染紧凑复制小图标按钮，并在点击时触发 onCopy 回调
func RenderCopyIconButton(c *ui.Context, p Palette, key, label, value string, onCopy func(label, value string)) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	btn := ui.ButtonBase(c.Key("cp-"+key)).Size(22, 22).Radius(5).Center().
		Cursor(ui.CursorPointer).Label(i18n.Tf("t_common_copy_item", i18n.Args{"item": label})).Shrink(0)
	if btn.Hovered() {
		btn.Background(p.AccentSoft)
	}
	col := p.TextMuted
	if btn.Hovered() {
		col = p.Accent
	}
	btn.Children(func() {
		ui.Icon(c, IconCopy).Size(11.5, 11.5).TextColor(col)
	})
	if btn.Clicked() {
		if onCopy != nil {
			onCopy(label, value)
		}
		return true
	}
	return false
}

// RenderCopyPillButton 渲染带文字的一键复制胶囊按钮，并在点击时触发 onCopy 回调
func RenderCopyPillButton(c *ui.Context, p Palette, key, btnLabel, toastLabel, value string, onCopy func(label, value string)) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	btn := ui.ButtonBase(c.Key("cpb-"+key)).MinHeight(22).Padding(2, 7).Radius(6).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(btnLabel).Shrink(0)
	if btn.Hovered() {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if btn.Hovered() {
		fg = p.Accent
	}
	btn.Children(func() {
		ui.Icon(c, IconCopy).Size(11, 11).TextColor(fg).Shrink(0)
		ui.Text(c, btnLabel).FontSize(p.FS(10.5)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
	})
	if btn.Clicked() {
		if onCopy != nil {
			onCopy(toastLabel, value)
		}
		return true
	}
	return false
}

// RenderLoadingDots 渲染克制柔和的 60fps 三点呼吸指示器
func RenderLoadingDots(c *ui.Context, key string, col ui.Color, dotSize float32) {
	if dotSize <= 0 {
		dotSize = 3.5
	}
	phase := float32(c.Now().UnixMilli()%1350) / 1350.0
	row := ui.Row(c.Key("ld-" + key)).AlignItems(ui.Center).Gap(2.5).Shrink(0)
	_ = row.Animate("ld-p-"+key, phase, 180*time.Millisecond)
	row.Children(func() {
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
			ui.Box(c).Size(dotSize, dotSize).Radius(99).Background(col.Alpha(alpha))
		}
	})
}

// RenderIndeterminateBar 渲染细长柔和的 60fps 往复进度条（默认 3px 细轨）
func RenderIndeterminateBar(c *ui.Context, p Palette, key string, fg ui.Color, trackH float32) {
	if trackH <= 0 {
		trackH = 3
	}
	raw := float32(c.Now().UnixMilli()%2000) / 2000.0
	ping := raw * 2.0
	if ping > 1.0 {
		ping = 2.0 - ping
	}
	eased := ping * ping * (3 - 2*ping)
	track := ui.Row(c.Key("ibar-" + key)).FillWidth().Height(trackH).Radius(99).
		Background(p.SurfaceSub).Clip().Shrink(0).Direction(ui.LeftToRight)
	_ = track.Animate("ibar-p-"+key, eased, 160*time.Millisecond)
	leftPct := eased * 72.0
	track.Children(func() {
		if leftPct > 0.5 {
			ui.Box(c).WidthPercent(leftPct).FillHeight()
		}
		ui.Box(c).WidthPercent(28).FillHeight().Radius(99).Background(fg.Alpha(0.72))
	})
}

// RenderBusyLoadingCard 渲染克制清晰的内容区任务加载状态卡片（中性底色 + 细进度条 + 命令与网速遥测）
func RenderBusyLoadingCard(c *ui.Context, p Palette, key, title, detail, cmdLine, metricsLine string, determinate bool, pct float32, cancelLbl string, onCancel func()) {
	ui.Column(c.Key("blc-"+key)).FillWidth().Padding(9, 13).Gap(6).Radius(10).
		Background(p.SurfaceSub).Border(1, p.Border).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			RenderLoadingDots(c, key+"-dots", p.Accent, 3.5)
			ui.Column(c).Grow(1).MinWidth(180).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
				if detail != "" {
					ui.Text(c, detail).FontSize(p.FS(11)).TextColor(p.TextSecondary)
				}
			})
			if onCancel != nil && cancelLbl != "" {
				if RenderPillButton(c, p, key+"-cancel", IconClose, cancelLbl, false) {
					onCancel()
				}
			}
		})
		if cmdLine != "" {
			ui.Row(c).FillWidth().Padding(4, 8).Radius(6).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, IconTerminal).Size(11.5, 11.5).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, cmdLine).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
			})
		}
		if metricsLine != "" {
			ui.Text(c, metricsLine).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight)
		}
		if determinate {
			clamped := pct
			if clamped < 3 {
				clamped = 3
			}
			if clamped > 100 {
				clamped = 100
			}
			ui.Box(c).FillWidth().Height(3.5).Radius(99).Background(p.Card).Clip().Direction(ui.LeftToRight).Children(func() {
				ui.Box(c).WidthPercent(clamped).FillHeight().Radius(99).Background(p.Accent.Alpha(0.80))
			})
		} else {
			RenderIndeterminateBar(c, p, key+"-bar", p.Accent, 3)
		}
	})
}
