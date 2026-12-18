package uikit

import (
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RenderToast 在创建卡片时一并保护可见文字与无障碍标签。
func RenderToast(p Palette, tb ui.ToastParts, masked bool) {
	t := tb.Toast
	if masked {
		t.Title = privacy.MaskFreeText(t.Title)
		t.Description = privacy.MaskFreeText(t.Description)
		t.Action = privacy.MaskFreeText(t.Action)
	}
	col, icon := p.Accent, IconSparkle
	switch t.Type {
	case "success":
		col, icon = p.Success, IconCheck
	case "warning":
		col, icon = p.Warning, IconAlert
	case "error":
		col, icon = p.Danger, IconAlert
	case "bell":
		icon = IconBell
	}
	// 明文预览可能是无特征的值，开启隐私时移除它不能留下退场帧。
	motion := PageEnterMotion
	if masked {
		motion = ToastMotion
	}
	StyleFloatingPanel(tb.Root.Label(t.Title).Style(s.MaxWidth(370), s.Padding(9, 12), motion), p, max(p.CardRadius, 8), false)
	ui.Row().Style(s.Gap(9), s.Align(s.Center)).Children(func() {
		ui.Icon(icon).Style(SizeAttr(14, 14), s.TextColor(col), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(t.Title).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			if t.Description != "" {
				ui.Text(t.Description).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.MaxLines(2))
			}
		})
		if t.Action != "" {
			tb.ActionButton().Style(s.Height(24), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
				s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Cursor(s.CursorPointer), s.NoShrink(true)).
				Label(t.Action).Children(func() {
				ui.Text(t.Action).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
			})
		}
		tb.CloseButton().Style(SizeAttr(20, 20), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
			Label(i18n.T("t_modals_toast_close_aria")).Children(func() {
			ui.Icon(IconClose).Style(SizeAttr(11, 11), s.TextColor(p.TextMuted))
		})
	})
}
