package ui

import (
	"fmt"
	"sort"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tearOutWindowEntry 跟踪被撕离到独立原生悬浮窗口的活体终端会话。
type tearOutWindowEntry struct {
	Session *terminalSession
	Window  *mygo.Window
	Pinned  bool
	Closing bool
}

func computeTermFloatingBoundsAtCursor(width, height int) mygo.Rectangle {
	pt := mygo.Screen.CursorScreenPoint()
	disp := mygo.Screen.DisplayNearestPoint(pt)
	area := disp.WorkArea
	if area.Width <= 0 || area.Height <= 0 {
		area = disp.Bounds
	}
	if area.Width <= 0 || area.Height <= 0 {
		return mygo.Rectangle{X: 120, Y: 120, Width: width, Height: height}
	}
	if width > area.Width-32 {
		width = max(480, area.Width-32)
	}
	if height > area.Height-32 {
		height = max(320, area.Height-32)
	}
	x := pt.X - width/2
	y := pt.Y - 24
	if x < area.X+8 {
		x = area.X + 8
	}
	if y < area.Y+8 {
		y = area.Y + 8
	}
	if x+width > area.X+area.Width-8 {
		x = area.X + area.Width - width - 8
	}
	if y+height > area.Y+area.Height-8 {
		y = area.Y + area.Height - height - 8
	}
	return mygo.Rectangle{X: x, Y: y, Width: width, Height: height}
}

// TearOutSession 将指定会话零中断迁移到独立悬浮原生窗口（默认置顶，可随时取消置顶或吸回主窗）。
func (m *Module) TearOutSession(sessID string) error {
	return m.TearOutSessionWithOptions(sessID, true, false)
}

// TearOutSessionAtCursor 在拖出主窗口时于当前鼠标位置创建悬浮独立终端窗口。
func (m *Module) TearOutSessionAtCursor(sessID string) error {
	return m.TearOutSessionWithOptions(sessID, true, true)
}

func detachTerminalSessionViewHandles(sess *terminalSession) {
	if sess == nil {
		return
	}
	for _, p := range sess.Panes {
		if p != nil {
			p.ViewHandle = ui.Element{}
		}
	}
}

// TearOutSessionWithOptions 将指定会话零中断迁移到独立原生窗口（支持默认悬浮置顶与跟随鼠标落位）。
func (m *Module) TearOutSessionWithOptions(sessID string, pinned, atCursor bool) error {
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
		Pinned:  pinned,
	}
	m.ws.TearOutWindows[sess.ID] = entry

	detachTerminalSessionViewHandles(sess)
	if ap := sess.activePane(); ap != nil {
		ap.requestFocus()
	}

	if m.disableDesktop() || m.isDemo() {
		m.bumpSessionsAndChrome()
		return nil
	}

	winTitle := i18n.Tf("t_term_tearout_win_title", i18n.Args{"title": sess.displayTitle()})
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:       winTitle,
		Width:       1020,
		Height:      660,
		AlwaysOnTop: pinned,
		Content: ui.View(func() {
			m.renderTearOutWindow(entry)
		}),
	})
	if atCursor {
		win.SetBounds(computeTermFloatingBoundsAtCursor(1020, 660))
	}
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
	return nil
}

// ToggleTearOutPinned 切换独立悬浮终端窗口的始终置顶（AlwaysOnTop）状态。
func (m *Module) ToggleTearOutPinned(sessID string) {
	entry := m.ws.TearOutWindows[sessID]
	if entry == nil {
		return
	}
	entry.Pinned = !entry.Pinned
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Window.SetAlwaysOnTop(entry.Pinned)
	}
	m.bumpTearout()
	m.bumpMain()
}

// FocusTearOutWindow 将指定的独立悬浮终端窗口唤起前置。
func (m *Module) FocusTearOutWindow(sessID string) {
	entry := m.ws.TearOutWindows[sessID]
	if entry == nil {
		return
	}
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Window.Show()
		entry.Window.Focus()
	}
	if entry.Session != nil {
		if ap := entry.Session.activePane(); ap != nil {
			ap.requestFocus()
		}
	}
}

// ReattachAllTearOutSessions 将全部悬浮中的独立终端窗口一键吸回主工作台。
func (m *Module) ReattachAllTearOutSessions() {
	for _, id := range m.sortedTearOutIDs() {
		m.ReattachTearOutSession(id)
	}
}

func (m *Module) sortedTearOutIDs() []string {
	if len(m.ws.TearOutWindows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(m.ws.TearOutWindows))
	for id := range m.ws.TearOutWindows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ReattachTearOutSession 将独立窗口中的终端会话无缝吸回主工作台并销毁独立窗口。
func (m *Module) ReattachTearOutSession(sessID string) {
	entry := m.ws.TearOutWindows[sessID]
	if entry == nil {
		return
	}
	delete(m.ws.TearOutWindows, sessID)
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Closing = true
		entry.Window.Destroy()
	}
	sess := entry.Session
	if sess != nil {
		detachTerminalSessionViewHandles(sess)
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
			ap.requestFocus()
		}
	}
	if m.host != nil {
		if win := m.host.Window(); win != nil && !win.IsDestroyed() {
			win.Focus()
		}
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
	sysDark := ui.Untrack(func() bool {
		if c != nil && c.Theme() != nil {
			return c.Theme().Dark
		}
		return false
	})
	p := uikit.PaletteForOptions(cfg.NormalizedThemePreset(), m.effectiveDark(sysDark), cfg.EffectiveThemeBrightness())
	p.FontScale, p.FontWeight = cfg.EffectiveFontScale(), cfg.EffectiveFontWeight()
	p.MonoFont, p.MonoFontWeight = uikit.EffectiveMonoFontFamily(cfg.MonoFontFamily), cfg.EffectiveMonoFontWeight()
	if c != nil {
		uiFont := uikit.EffectiveUIFontFamilyForLocale(cfg.NormalizedFontStyle(), cfg.CustomFontFamily, i18n.Active())
		c.SetTheme(uikit.BuildUIThemeWithOptions(p, uiFont, p.FS(12)))
		c.SetMenuPresentation(ui.PopoverMenus)
	}

	ui.Column().Key("term-tearout-"+sess.ID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
		ui.Shortcut(ui.Ctrl, ui.KeyF, func() {
			if !m.isTerminalCtrlFUnbound() {
				m.openSessionSearch(sess)
			}
		})

		ui.Row().Unselectable().Style(style.Height(36), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Background(p.Card), style.BorderColor(p.Divider), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).DragWindow().Children(func() {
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
			}).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

			ui.Show(func() bool {
				m.tearoutRev.Track()
				m.mainRev.Track()
				ap := sess.activePane()
				return ap != nil && ap.currentDir() != ""
			}, func() {
				ui.Text("·").Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true))
			})
			ui.Text(func() string {
				m.tearoutRev.Track()
				m.mainRev.Track()
				if ap := sess.activePane(); ap != nil {
					return ap.currentDir()
				}
				return ""
			}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)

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
			envSplitBtn := ui.ButtonBase().Key("to-split-env-"+sess.ID).Style(
				style.Height(22), style.Padding(0, 6), style.Radius(6),
				style.Align(style.Center), style.Gap(3), style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border),
				style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
			).Label(i18n.T("t_codews_dock_split_env_menu"))
			envSplitBtn.Children(func() {
				ui.Text(i18n.T("t_codews_dock_split_env_menu")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
				ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9, 9), style.TextColor(p.TextMuted), style.NoShrink(true))
			})
			envSplitBtn.Menu(func(menu *ui.Menu) {
				if len(m.ws.Profiles) == 0 {
					m.refreshTerminalProfiles()
				}
				menu.Submenu(i18n.T("t_terminal_menu_split_h_profile"), func(sub *ui.Menu) {
					for _, prof := range m.ws.Profiles {
						pr := prof
						ico := uikit.MenuIconForShellProfile(pr.Kind, pr.Name, pr.Program, pr.OSFamily)
						sub.Item(pr.Name).Icon(ico).OnClick(func() {
							_ = m.SplitSessionPaneDirected(sess, "right", pr.ID, "", "", 0)
							m.bumpTearout()
						})
					}
				}).Icon(uikit.MenuIconForSVG(uikit.IconSplitH))
				menu.Submenu(i18n.T("t_terminal_menu_split_v_profile"), func(sub *ui.Menu) {
					for _, prof := range m.ws.Profiles {
						pr := prof
						ico := uikit.MenuIconForShellProfile(pr.Kind, pr.Name, pr.Program, pr.OSFamily)
						sub.Item(pr.Name).Icon(ico).OnClick(func() {
							_ = m.SplitSessionPaneDirected(sess, "down", pr.ID, "", "", 0)
							m.bumpTearout()
						})
					}
				}).Icon(uikit.MenuIconForSVG(uikit.IconSplitV))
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
			renderTermTinyBtnReactive(p, "to-pin-"+sess.ID,
				func() *ui.SVG { return uikit.IconPin },
				func() string {
					m.tearoutRev.Track()
					if entry.Pinned {
						return i18n.T("t_term_tearout_pinned")
					}
					return i18n.T("t_term_tearout_pin")
				},
				func() bool {
					m.tearoutRev.Track()
					return entry.Pinned
				},
				func() {
					m.ToggleTearOutPinned(sess.ID)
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
