package ui

import (
	"fmt"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tearOutWindowEntry 跟踪被撕离到独立原生窗口的活体终端会话。
type tearOutWindowEntry struct {
	Session *terminalSession
	Window  *mygo.Window
	Closing bool
}

// TearOutSession 将指定会话零中断迁移到独立原生窗口（保持活体 ConPTY 与完整分屏树不中断）。
func (m *Module) TearOutSession(sessID string) error {
	idx := -1
	for i, s := range m.ws.Sessions {
		if s != nil && s.ID == sessID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("terminal session not found: %s", sessID)
	}
	sess := m.ws.Sessions[idx]
	m.ws.Sessions = append(m.ws.Sessions[:idx], m.ws.Sessions[idx+1:]...)
	m.onSessionClosedFromGrid(sessID)
	if m.ws.ActiveSessionID == sessID {
		if len(m.ws.Sessions) == 0 {
			m.ws.ActiveSessionID = ""
		} else {
			if idx >= len(m.ws.Sessions) {
				idx = len(m.ws.Sessions) - 1
			}
			m.ws.ActiveSessionID = m.ws.Sessions[idx].ID
		}
	}

	sess.TornOut = true
	if m.ws.TearOutWindows == nil {
		m.ws.TearOutWindows = map[string]*tearOutWindowEntry{}
	}
	entry := &tearOutWindowEntry{
		Session: sess,
	}
	m.ws.TearOutWindows[sess.ID] = entry

	if m.disableDesktop() || m.isDemo() {
		m.bumpSessionsAndChrome()
		return nil
	}

	winTitle := i18n.Tf("t_term_tearout_win_title", i18n.Args{"title": sess.displayTitle()})
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:  winTitle,
		Width:  1020,
		Height: 660,
		Content: ui.View(func() {
			m.renderTearOutWindow(entry)
		}),
	})
	entry.Window = win
	win.OnClose(func(ev *mygo.CloseEvent) {
		if m.quitting || entry.Closing {
			return
		}
		ev.PreventDefault()
		m.ReattachTearOutSession(sess.ID)
	})
	win.Focus()
	m.bumpSessionsAndChrome()
	if ap := sess.activePane(); ap != nil {
		ap.ViewHandle.Focus()
	}
	return nil
}

// ReattachTearOutSession 将独立窗口中的终端会话无缝吸回主工作台并销毁独立窗口。
func (m *Module) ReattachTearOutSession(sessID string) {
	entry := m.ws.TearOutWindows[sessID]
	if entry == nil {
		return
	}
	delete(m.ws.TearOutWindows, sessID)
	sess := entry.Session
	if sess != nil {
		sess.TornOut = false
		insertAt := 0
		for insertAt < len(m.ws.Sessions) && m.ws.Sessions[insertAt].Pinned {
			insertAt++
		}
		m.ws.Sessions = append(m.ws.Sessions, nil)
		copy(m.ws.Sessions[insertAt+1:], m.ws.Sessions[insertAt:])
		m.ws.Sessions[insertAt] = sess
		m.ws.ActiveSessionID = sess.ID
		if ap := sess.activePane(); ap != nil {
			ap.ViewHandle.Focus()
		}
	}
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Closing = true
		entry.Window.Destroy()
	}
	m.bumpSessionsAndChrome()
}

func (m *Module) renderTearOutWindow(entry *tearOutWindowEntry) {
	c := ui.Current()
	if entry == nil || entry.Session == nil {
		return
	}
	sess := entry.Session
	cfg := m.cfg()
	p := uikit.PaletteForOptions(cfg.NormalizedThemePreset(), m.effectiveDark(c.Theme().Dark), cfg.EffectiveThemeBrightness())

	ui.Column().Key("term-tearout-"+sess.ID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
		ui.Shortcut(ui.Ctrl, ui.KeyF, func() {
			if !m.isTerminalCtrlFUnbound() {
				m.openSessionSearch(sess)
			}
		})

		ui.Row().Unselectable().Style(style.Height(36), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Background(p.Card), style.BorderColor(p.Divider), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Show(func() bool {
				m.tearoutRev.Track()
				m.mainRev.Track()
				_, ok := parseTabColor(sess.TabColor)
				return ok
			}, func() {
				ui.Box().Style(uikit.SizeAttr(7, 7), style.Radius(99), style.Background(func() style.Color {
					m.tearoutRev.Track()
					m.mainRev.Track()
					if tc, ok := parseTabColor(sess.TabColor); ok {
						return tc
					}
					return style.Transparent
				}), style.NoShrink(true))
			})

			ui.Text(func() string {
				m.tearoutRev.Track()
				m.mainRev.Track()
				return sess.displayTitle()
			}).Style(style.FontSize(12), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

			ui.Show(func() bool {
				m.tearoutRev.Track()
				m.mainRev.Track()
				ap := sess.activePane()
				return ap != nil && ap.currentDir() != ""
			}, func() {
				ui.Text("·").Style(style.FontSize(11), style.TextColor(p.TextMuted), style.NoShrink(true))
			})
			ui.Text(func() string {
				m.tearoutRev.Track()
				m.mainRev.Track()
				if ap := sess.activePane(); ap != nil {
					return ap.currentDir()
				}
				return ""
			}).Style(style.FontSize(11), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)

			renderTermTinyBtnReactive(p, "to-find-"+sess.ID,
				func() *ui.SVG { return uikit.IconSearch },
				func() string { return i18n.T("t_terminal_kb_act_search") },
				sess.searchOpenSignal().Get,
				func() {
					if sess.SearchOpen {
						m.closeSessionSearch(sess)
					} else {
						m.openSessionSearch(sess)
					}
					uikit.MarkScopedUpdate()
				})
			renderTermTinyBtn(p, "to-split-h-"+sess.ID, uikit.IconSplitH, i18n.T("t_terminal_menu_split_h"), false, func() {
				_ = m.SplitSessionPaneDirected(sess, "right", "", "", "", 0)
				m.bumpTearout()
			})
			renderTermTinyBtn(p, "to-split-v-"+sess.ID, uikit.IconSplitV, i18n.T("t_terminal_menu_split_v"), false, func() {
				_ = m.SplitSessionPaneDirected(sess, "down", "", "", "", 0)
				m.bumpTearout()
			})
			ui.Show(func() bool {
				m.tearoutRev.Track()
				m.mainRev.Track()
				return sess.activePane() != nil
			}, func() {
				renderTermTinyBtnReactive(p, "to-ro-"+sess.ID,
					func() *ui.SVG { return uikit.IconShield },
					func() string {
						m.tearoutRev.Track()
						m.mainRev.Track()
						if ap := sess.activePane(); ap != nil && ap.ReadOnly {
							return i18n.T("t_term_act_readonly_on")
						}
						return i18n.T("t_term_act_readonly")
					},
					func() bool {
						m.tearoutRev.Track()
						m.mainRev.Track()
						ap := sess.activePane()
						return ap != nil && ap.ReadOnly
					},
					func() {
						if ap := sess.activePane(); ap != nil {
							m.ToggleActivePaneReadOnly(sess, ap)
							m.bumpTearout()
							m.bumpMain()
						}
					})
			})
			uikit.RenderPrimaryAction(p, "to-reattach-"+sess.ID, uikit.IconMonitor, i18n.T("t_term_act_reattach_main"), func() {
				m.ReattachTearOutSession(sess.ID)
			})
		})

		ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Overflow(style.Clip)).Children(func() {
			ui.DynamicOn(func() string {
				m.tearoutRev.Track()
				m.mainRev.Track()
				return m.terminalSessionTreeKey(sess, p.Dark)
			}, func(_ string) {
				if sess.Root != nil {
					m.renderTerminalSplitNode(p, sess, sess.Root)
				}
			})
			m.renderSessionFloatingFindOverlay(p, sess, "tearout")
		})
	})
}

func (m *Module) closeAllTearOutWindows() {
	for id, entry := range m.ws.TearOutWindows {
		if entry != nil {
			entry.Closing = true
			if entry.Window != nil && !entry.Window.IsDestroyed() {
				entry.Window.Destroy()
			}
			if entry.Session != nil {
				for _, p := range entry.Session.Panes {
					if p != nil {
						if p.Term != nil {
							_ = p.Term.Close()
							p.Term = nil
						}
						if p.DebugTapPipe != nil {
							_ = p.DebugTapPipe.Close()
							p.DebugTapPipe = nil
						}
					}
				}
			}
		}
		delete(m.ws.TearOutWindows, id)
	}
}
