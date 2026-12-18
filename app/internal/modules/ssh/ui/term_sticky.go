package ui

import (
	"fmt"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const sshAnchorMenuPageSize = 40

type sshStickyKey struct {
	show         bool
	sess         *termemu.Session
	anchorID     uint64
	row          int
	cmd          string
	totalAnchors int
	atBottom     bool
	dark         bool
	locale       string
}

type sshBackBottomKey struct {
	show   bool
	sess   *termemu.Session
	dark   bool
	locale string
}

func (a *Module) sshTermConfig() appcfg.TerminalConfig {
	if a != nil && a.host != nil {
		return a.host.Config().Terminal
	}
	return appcfg.DefaultConfig().Terminal
}

func (a *Module) renderSSHTerminalStickyOverlay(p uikit.Palette, tab *sshTerminalTab) {
	if tab == nil || tab.widget == nil {
		return
	}
	w := tab.widget
	anchorsOpen := ui.NewSignal(false)
	rightInset := float32(12)
	if tc := a.sshTermConfig(); tc.NormalizedScrollbarMode() == "hidden" {
		rightInset = 0
	} else {
		rightInset = max(float32(tc.EffectiveScrollbarWidth()+4), 10)
	}
	focusTerm := func() {
		if w.handle.Valid() {
			w.handle.Focus()
		}
	}

	ui.DynamicOn(func() sshStickyKey {
		a.termRev.Track()
		if w.stickyRev != nil {
			_ = w.stickyRev.Get()
		}
		sess := tab.session
		if sess == nil {
			return sshStickyKey{}
		}
		tc := a.sshTermConfig()
		if !tc.StickyScrollEnabled() {
			return sshStickyKey{}
		}
		anchor, total, ok := sess.StickyCommandAtTop()
		if !ok {
			return sshStickyKey{}
		}
		cmd := ""
		if !anchor.Suppressed {
			cmd = strings.TrimSpace(anchor.Command)
			if cmd == "" {
				cmd = strings.TrimSpace(anchor.PromptLine)
			}
		}
		if cmd == "" {
			cmd = i18n.Tf("t_term_sticky_empty_cmd", i18n.Args{"num": anchor.ID})
		}
		return sshStickyKey{
			show:         true,
			sess:         sess,
			anchorID:     anchor.ID,
			row:          anchor.Row,
			cmd:          cmd,
			totalAnchors: total,
			atBottom:     sess.ScrollOffset() == 0,
			dark:         p.Dark,
			locale:       i18n.Active(),
		}
	}, func(sk sshStickyKey) {
		if !sk.show {
			return
		}
		var barBg, barBorder, textCol, mutedCol, btnBg, btnHover, btnBorder style.Color
		if sk.dark {
			barBg = style.RGBA(20, 27, 40, 0.94)
			barBorder = style.RGBA(148, 163, 184, 0.22)
			textCol = style.Hex("#E2E8F0")
			mutedCol = style.Hex("#94A3B8")
			btnBg = style.RGBA(255, 255, 255, 0.06)
			btnHover = style.RGBA(255, 255, 255, 0.13)
			btnBorder = style.RGBA(148, 163, 184, 0.22)
		} else {
			barBg = style.RGBA(244, 247, 252, 0.95)
			barBorder = style.RGBA(15, 23, 42, 0.14)
			textCol = style.Hex("#0F172A")
			mutedCol = style.Hex("#475569")
			btnBg = style.RGBA(15, 23, 42, 0.05)
			btnHover = style.RGBA(15, 23, 42, 0.11)
			btnBorder = style.RGBA(15, 23, 42, 0.14)
		}

		bar := ui.Row().Key("ssh-sticky-"+tab.ID).Direction(ui.LeftToRight).Style(
			style.Position(style.Absolute),
			style.Top(0),
			style.Left(0),
			style.Right(rightInset),
			style.MinHeight(26),
			style.Padding(3, 8, 3, 0),
			style.Gap(6),
			style.Align(style.Center),
			style.Background(barBg),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(barBorder),
			style.ZIndex(6),
		)
		bar.Children(func() {
			ui.Box().Style(style.Width(3), style.Height(style.Fill), style.MinHeight(18), style.Background(p.Accent), style.NoShrink(true))

			jumpBtn := ui.ButtonBase().Key("ssh-sticky-jump-"+tab.ID).Style(
				style.Grow(1),
				style.MinWidth(0),
				style.Padding(2, 6),
				style.Radius(5),
				style.Align(style.Center),
				style.Justify(style.Start),
				style.Gap(6),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(btnHover)),
				uikit.ControlMotion,
			).Label(sk.cmd).Tooltip(sk.cmd + "\n" + i18n.T("t_term_sticky_click_tip"))
			jumpBtn.OnClick(uikit.Action(func() {
				curSess := tab.session
				if curSess == nil {
					return
				}
				curSess.ScrollToAbsLineTop(sk.row)
				w.syncStickyFromSession(curSess)
				w.repaint()
				focusTerm()
			}))
			jumpBtn.Children(func() {
				ui.Box().Style(uikit.SizeAttr(7, 7), style.Radius(99), style.Background(p.Accent), style.NoShrink(true))
				ui.Text(sk.cmd).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(textCol), style.SingleLine(true), style.Grow(1))
			})

			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				renderBtn := func(btnKey, label string, onClick func()) ui.Element {
					b := ui.ButtonBase().Key(btnKey).Style(
						style.Height(20),
						style.Padding(0, 6),
						style.Radius(5),
						style.Background(btnBg),
						style.BorderWidth(1),
						style.BorderColor(btnBorder),
						style.Hover(style.Background(btnHover)),
						style.Align(style.Center),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						uikit.ControlMotion,
					).Label(label)
					b.Children(func() {
						ui.Text(label).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(mutedCol), style.SingleLine(true))
					})
					if onClick != nil {
						b.OnClick(uikit.Action(onClick))
					}
					return b
				}
				if sk.totalAnchors > 1 {
					renderBtn("ssh-sticky-prev-"+tab.ID, i18n.T("t_term_sticky_prev_btn"), func() {
						curSess := tab.session
						if curSess != nil {
							if _, ok := curSess.JumpCommandAnchor(-1); ok {
								w.syncStickyFromSession(curSess)
								w.repaint()
							}
						}
						focusTerm()
					})
					renderBtn("ssh-sticky-next-"+tab.ID, i18n.T("t_term_sticky_next_btn"), func() {
						curSess := tab.session
						if curSess != nil {
							if _, ok := curSess.JumpCommandAnchor(1); ok {
								w.syncStickyFromSession(curSess)
								w.repaint()
							}
						}
						focusTerm()
					})
				}
				anchorsLabel := i18n.Tf("t_term_sticky_anchors_btn", i18n.Args{"count": sk.totalAnchors})
				anchorsBtn := renderBtn("ssh-sticky-list-"+tab.ID, anchorsLabel+" ▾", nil)
				anchorsBtn.PopoverMenuButton(func(menu *ui.Menu) {
					menu.MaxWidth(340)
					curSess := tab.session
					if curSess == nil {
						return
					}
					anchors := curSess.CommandAnchors()
					addAnchorItem := func(dst *ui.Menu, idx int) {
						item := anchors[idx]
						lbl := ""
						if !item.Suppressed {
							lbl = strings.TrimSpace(item.Command)
						}
						if lbl == "" {
							lbl = i18n.Tf("t_term_sticky_empty_cmd", i18n.Args{"num": item.ID})
						}
						targetRow := item.Row
						dst.Item(lbl).Checked(item.ID == sk.anchorID).OnClick(uikit.Action(func() {
							activeSess := tab.session
							if activeSess == nil {
								return
							}
							activeSess.ScrollToAbsLineTop(targetRow)
							w.syncStickyFromSession(activeSess)
							w.repaint()
							focusTerm()
						}))
					}
					recentStart := 0
					if len(anchors) > sshAnchorMenuPageSize {
						recentStart = len(anchors) - sshAnchorMenuPageSize
					}
					for i := len(anchors) - 1; i >= recentStart; i-- {
						addAnchorItem(menu, i)
					}
					if recentStart > 0 {
						menu.Separator()
						for hi := recentStart - 1; hi >= 0; hi -= sshAnchorMenuPageSize {
							lo := max(0, hi-sshAnchorMenuPageSize+1)
							subHi, subLo := hi, lo
							menu.Submenu(fmt.Sprintf("#%d - #%d", anchors[subHi].ID, anchors[subLo].ID), func(sub *ui.Menu) {
								sub.MaxWidth(340)
								for j := subHi; j >= subLo; j-- {
									addAnchorItem(sub, j)
								}
							})
						}
					}
					if !sk.atBottom {
						menu.Separator()
						menu.Item(i18n.T("t_term_sticky_ctx_bottom")).OnClick(uikit.Action(func() {
							activeSess := tab.session
							if activeSess == nil {
								return
							}
							activeSess.ScrollToBottom()
							w.syncStickyFromSession(activeSess)
							w.repaint()
							focusTerm()
						}))
					}
				}, ui.PopoverMenuButtonOptions{Open: anchorsOpen})
			})
		})
	})

	ui.DynamicOn(func() sshBackBottomKey {
		a.termRev.Track()
		if w.stickyRev != nil {
			_ = w.stickyRev.Get()
		}
		curSess := tab.session
		if curSess == nil {
			return sshBackBottomKey{}
		}
		return sshBackBottomKey{
			show:   curSess.ScrollOffset() > 0 && !w.lastSnap.AltScreen,
			sess:   curSess,
			dark:   p.Dark,
			locale: i18n.Active(),
		}
	}, func(bk sshBackBottomKey) {
		if !bk.show {
			return
		}
		lbl := i18n.T("t_term_sticky_back_bottom")
		btn := ui.ButtonBase().Key("ssh-back-bot-"+tab.ID).Style(
			style.Position(style.Absolute),
			style.Right(rightInset+10),
			style.Bottom(10),
			style.Height(26),
			style.Padding(0, 10),
			style.Radius(99),
			style.Background(p.Card.Alpha(0.95)),
			style.BorderWidth(1),
			style.BorderColor(p.Accent.Alpha(0.45)),
			style.Hover(style.Background(p.AccentSoft)),
			style.Align(style.Center),
			style.Gap(4),
			style.Cursor(style.CursorPointer),
			style.ZIndex(6),
			uikit.ControlMotion,
		).Label(lbl)
		btn.Children(func() {
			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11, 11), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(lbl).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
		})
		btn.OnClick(uikit.Action(func() {
			curSess := tab.session
			if curSess == nil {
				return
			}
			curSess.ScrollToBottom()
			w.syncStickyFromSession(curSess)
			w.repaint()
			focusTerm()
		}))
	})
}
