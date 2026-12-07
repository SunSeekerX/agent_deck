package uikit

import (
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RenderCheckbox 渲染统一风格的多选复选框（支持选中、悬停与禁用状态）。
func RenderCheckbox(p Palette, key string, checked, disabled bool, a11yLabel string, onClick ...func()) ui.Element {
	attrs := []s.Attr{
		s.Width(17),
		s.Height(17),
		s.Radius(4.5),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	}
	switch {
	case disabled:
		attrs = append(attrs, s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Divider), s.Opacity(0.45))
	case checked:
		attrs = append(attrs, s.Background(p.Accent), s.BorderWidth(1), s.BorderColor(p.Accent), s.Cursor(s.CursorPointer))
	default:
		attrs = append(attrs,
			s.Background(p.Canvas),
			s.BorderWidth(1),
			s.BorderColor(p.BorderStrong),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.Accent)),
		)
	}
	btn := ui.ButtonBase().Key(key).Style(attrs...).Label(a11yLabel).Disabled(disabled)
	btn.Children(func() {
		if checked && !disabled {
			ui.Icon(IconCheck).Style(s.Width(11), s.Height(11), s.TextColor(p.AccentText))
		}
	})
	if !disabled && len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(Action(onClick[0]))
	}
	return btn
}

// RenderSelectAllChip 在列表工具栏渲染一键「全选 / 取消全选」切换芯片。
func RenderSelectAllChip(p Palette, key string, sel *uistore.SelectionSet, visibleIDs []string) {
	if sel == nil || len(visibleIDs) == 0 {
		return
	}
	allSel := sel.AllSelected(visibleIDs)
	lbl := i18n.T("t_common_select_all")
	if allSel {
		lbl = i18n.T("t_common_unselect_all")
	}
	RenderToggleChip(p, key, lbl, allSel, func() {
		sel.ToggleAll(visibleIDs)
	})
}

// RenderSelectionBar 渲染统一的底部/顶部多选批量操作条：左侧展示已选计数与全选/反选/清空，右侧承载业务批量按钮。
func RenderSelectionBar(
	p Palette,
	key string,
	sel *uistore.SelectionSet,
	visibleIDs []string,
	renderActions func(),
) {
	if sel == nil || sel.Count() == 0 {
		return
	}
	ui.Row().Key(key).Style(
		s.Width(s.Fill),
		s.Padding(8, 12),
		s.Gap(7),
		s.Radius(10),
		s.Align(s.Center),
		s.Wrap(true),
		s.Background(p.AccentSoft),
		s.BorderWidth(1),
		s.BorderColor(p.AccentBorder),
		s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 6, Spread: 0, Color: p.ShadowCard}),
		s.NoShrink(true),
	).Children(func() {
		RenderBadge(p, p.Accent, p.AccentText, i18n.Tf("t_common_selected_count", i18n.Args{"count": sel.Count()}))
		if len(visibleIDs) > 0 {
			allLbl := i18n.T("t_common_select_all")
			if sel.AllSelected(visibleIDs) {
				allLbl = i18n.T("t_common_unselect_all")
			}
			RenderPillButton(p, key+"-all", nil, allLbl, false, func() {
				sel.ToggleAll(visibleIDs)
			})
			RenderPillButton(p, key+"-inv", nil, i18n.T("t_common_invert_selection"), false, func() {
				sel.Invert(visibleIDs)
			})
		}
		RenderPillButton(p, key+"-clr", IconClose, i18n.T("t_common_clear_selection"), false, func() {
			sel.Clear()
		})
		ui.Spacer()
		if renderActions != nil {
			renderActions()
		}
	})
}
