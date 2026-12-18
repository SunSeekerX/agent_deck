package uikit

import (
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RenderViewSwitcher 同步快捷键、页面内导航和顶栏单选状态，保留方向键焦点。
func RenderViewSwitcher(p Palette, current func() int, choose func(int), label string, labels ...string) ui.Element {
	selected := ui.NewSignal(current())
	ui.Watch(func() int {
		TrackChrome()
		return current()
	}, func(index, _ int) { selected.Set(index) })
	ui.Watch(selected.Get, func(index, _ int) {
		if index != current() {
			BatchUI(func() { choose(index) })
		}
	})
	group := RenderSegmented(p, selected, labels...)
	group.Label(label).Style(style.Padding(2), style.Gap(1), style.NoShrink(false), style.Shrink(1), style.MinWidth(0))
	for i, title := range labels {
		group.Choice(i).Style(style.Padding(3, 6), style.FontSize(p.FS(11.5)), style.NoShrink(false), style.Shrink(1), style.MinWidth(40), style.Overflow(style.Clip)).Tooltip(title)
	}
	return group.Element
}

type TopBarActions struct {
	Awake, Notify, Privacy, Language, Appearance, Settings func()
	PrivacyActive                                          func() bool
	LanguageName                                           string
}

// RenderBarOverflow 按顶栏和状态徽标的实测宽度收纳次要操作。菜单锚点独立于通知和计时器刷新。
func RenderBarOverflow(top ui.Element, p Palette, padding float32, indicators func(), actions TopBarActions) *ui.Memo[int] {
	size := top.Size()
	badges := ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(indicators).Size()
	level := ui.NewMemo(func() int {
		w := size.Get().Width - padding
		if w <= 0 {
			return 0
		}
		w -= badges.Get().Width
		if w < p.FS(360) {
			return 2
		}
		if w < p.FS(440) {
			return 1
		}
		return 0
	})
	ui.DynamicOn(level.Get, func(n int) {
		if n == 0 {
			return
		}
		RenderPillButton(p, "topbar-more", nil, i18n.T("t_codews_toolbar_more"), false).Menu(func(menu *ui.Menu) {
			menu.Item(i18n.T("t_shell_notify_pill_label")).OnClick(Action(actions.Notify))
			if actions.Awake != nil {
				menu.Item(i18n.T("t_shell_awake_title")).OnClick(Action(actions.Awake))
			}
			if n == 2 {
				if actions.Privacy != nil {
					privKey := "t_palette_act_privacy_enable"
					if actions.PrivacyActive != nil && actions.PrivacyActive() {
						privKey = "t_palette_act_privacy_disable"
					}
					menu.Item(i18n.T(privKey)).OnClick(Action(actions.Privacy))
				}
				if actions.Language != nil && actions.LanguageName != "" {
					menu.Item(actions.LanguageName).OnClick(Action(actions.Language))
				}
				menu.Item(i18n.T("t_palette_act_cycle_appearance")).OnClick(Action(actions.Appearance))
				menu.Item(i18n.T("t_nav_action_settings")).OnClick(Action(actions.Settings))
			}
		})
	})
	return level
}

// RenderBarPill 统一顶栏和底部状态栏操作的标签、状态点和计数。
func RenderBarPill(p Palette, compact bool, key, label, tip string, dot, bg, bd, fg style.Color, icon *ui.SVG, badge string, onTap func()) ui.Element {
	height, padding, gap := float32(28), float32(9), float32(5)
	dotSize, iconSize, font := float32(6), float32(12.5), float32(11.5)
	if compact {
		height, padding, gap = 18, 6, 4
		dotSize, iconSize, font = 5.5, 11, 10.5
	}
	btn := ui.ButtonBase().Key(key).Style(style.Height(height), style.Padding(0, padding), style.Radius(99), style.Align(style.Center), style.Gap(gap), style.Cursor(style.CursorPointer), style.NoShrink(true), ControlMotion).Label(tip)
	if compact {
		if bg.A > 0 {
			btn.Style(style.Background(bg))
		}
		if bd.A > 0 {
			btn.Style(style.BorderWidth(1), style.BorderColor(bd.Alpha(0.55)))
		}
		btn.Style(style.Hover(style.Background(p.AccentSoft)))
	} else {
		if bg.A == 0 {
			bg, bd = p.SurfaceSub.Alpha(0.75), style.Transparent
		} else {
			bd = bd.Alpha(0.65)
		}
		btn.Style(style.Background(bg), style.BorderWidth(1), style.BorderColor(bd), style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)))
	}
	btn.Children(func() {
		if dot.A > 0 {
			ui.Box().Style(SizeAttr(dotSize, dotSize), style.Radius(99), style.Background(dot), style.NoShrink(true))
		}
		if icon != nil {
			ui.Icon(icon).Style(SizeAttr(iconSize, iconSize), style.TextColor(fg), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(font)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(fg), style.SingleLine(true))
		if badge != "" {
			ui.Box().Style(style.MinWidth(16), style.Height(16), style.Padding(0, 4), style.Radius(99), style.Background(p.Danger), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(badge).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(style.Hex("#FFFFFF")), style.SingleLine(true))
			})
		}
	})
	if onTap != nil {
		btn.OnClick(Action(onTap))
	}
	return btn
}

func RenderStripBanner(p Palette, key string, bg, bd, fg style.Color, icon *ui.SVG, text string) {
	ui.Row().Key(key).Selectable().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(8), style.Background(bg), style.BorderColor(bd), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(SizeAttr(13.5, 13.5), style.TextColor(fg), style.NoShrink(true))
		} else {
			ui.Box().Style(SizeAttr(6, 6), style.Radius(99), style.Background(p.Accent), style.NoShrink(true))
		}
		ui.Text(text).Style(style.FontSize(p.FS(11.5)), style.TextColor(fg), style.Grow(1), style.SingleLine(true))
	})
}
