package ui

import (
	"time"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// quakeWindowState 持有无边框置顶下拉 Quake 终端独立窗口与会话状态。
type quakeWindowState struct {
	Win     *mygo.Window
	Session *terminalSession
	Visible bool
	Pinned  bool
}

func (m *Module) ensureQuakeSession() *terminalSession {
	if m.ws.Quake.Session != nil && m.ws.Quake.Session.Root != nil && len(m.ws.Quake.Session.Panes) > 0 {
		return m.ws.Quake.Session
	}
	prof := m.defaultTerminalProfile()
	env := m.findEnvForProfile(prof, prof.Distro)
	sessID := m.nextTerminalID("quake")
	pane, err := m.createTerminalPane(sessID, prof, prof.StartingDir, "", env, i18n.T("t_term_quake_title"))
	if err != nil || pane == nil {
		return nil
	}
	now := time.Now()
	sess := &terminalSession{
		ID:           sessID,
		AutoTitle:    i18n.T("t_term_quake_title"),
		Profile:      prof,
		Env:          env,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*terminalPane{pane.ID: pane},
		ActivePaneID: pane.ID,
		Activity:     "idle",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}
	m.ws.Quake.Session = sess
	return sess
}

func (m *Module) computeQuakeBounds() mygo.Rectangle {
	pt := mygo.Screen.CursorScreenPoint()
	disp := mygo.Screen.DisplayNearestPoint(pt)
	area := disp.WorkArea
	if area.Width <= 0 || area.Height <= 0 {
		area = disp.Bounds
	}
	if area.Width <= 0 || area.Height <= 0 {
		area = mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720}
	}
	pct := m.cfg().Terminal.EffectiveQuakeHeightPercent()
	h := area.Height * pct / 100
	if h < 260 {
		h = min(260, area.Height)
	}
	return mygo.Rectangle{
		X:      area.X,
		Y:      area.Y,
		Width:  area.Width,
		Height: h,
	}
}

// ToggleQuakeTerminal 呼出或收起屏幕顶部置顶无边框下拉 Quake 终端面板（懒创建，失焦自动收起，支持固定）。
func (m *Module) ToggleQuakeTerminal() {
	if m.disableDesktop() || m.isDemo() {
		if m.ws.Quake.Visible {
			m.ws.Quake.Visible = false
			m.bumpQuake()
			m.bumpMain()
			return
		}
		if m.ensureQuakeSession() != nil {
			m.ws.Quake.Visible = true
			m.bumpQuake()
			m.bumpMain()
		}
		return
	}

	if m.ws.Quake.Win != nil && !m.ws.Quake.Win.IsDestroyed() && m.ws.Quake.Win.IsVisible() {
		m.ws.Quake.Win.Hide()
		m.ws.Quake.Visible = false
		m.bumpQuake()
		m.bumpMain()
		return
	}

	sess := m.ensureQuakeSession()
	if sess == nil {
		return
	}
	bounds := m.computeQuakeBounds()

	if m.ws.Quake.Win == nil || m.ws.Quake.Win.IsDestroyed() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:       i18n.T("t_term_quake_title"),
			Panel:       true,
			Frameless:   true,
			AlwaysOnTop: true,
			SkipTaskbar: true,
			Hidden:      true,
			Width:       bounds.Width,
			Height:      bounds.Height,
			Content:     ui.View(m.renderQuakeWindow),
		})
		win.OnBlur(func() {
			if m.quitting || m.ws.Quake.Pinned {
				return
			}
			if m.cfg().Terminal.QuakeAutoHideEnabled() {
				win.Hide()
				m.ws.Quake.Visible = false
				m.bumpQuake()
				m.bumpMain()
			}
		})
		win.OnClose(func(ev *mygo.CloseEvent) {
			if m.quitting {
				return
			}
			ev.PreventDefault()
			win.Hide()
			m.ws.Quake.Visible = false
			m.bumpQuake()
			m.bumpMain()
		})
		m.ws.Quake.Win = win
	}

	m.ws.Quake.Win.SetBounds(bounds)
	m.ws.Quake.Win.Show()
	m.ws.Quake.Win.Focus()
	m.ws.Quake.Visible = true
	m.bumpQuake()
	m.bumpMain()
	if ap := sess.activePane(); ap != nil {
		ap.ViewHandle.Focus()
	}
}

func (m *Module) renderQuakeWindow() {
	c := ui.Current()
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
	sess := m.ensureQuakeSession()
	if sess == nil {
		return
	}

	ui.Column().Key("term-quake-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
		ui.Shortcut(ui.Ctrl, ui.KeyF, func() {
			if !m.isTerminalCtrlFUnbound() {
				m.openSessionSearch(sess)
			}
		})

		ui.Row().Unselectable().Style(s.Height(34), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_term_quake_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))

			ui.Show(func() bool {
				m.quakeRev.Track()
				m.mainRev.Track()
				return shortenTerminalDir(sess.activePane()) != ""
			}, func() {
				ui.Text("·").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(func() string {
					m.quakeRev.Track()
					m.mainRev.Track()
					return shortenTerminalDir(sess.activePane())
				}).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			})
			ui.Spacer()

			renderTermTinyBtnReactive(p, "quake-find",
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
			renderTermTinyBtn(p, "quake-split-h", uikit.IconSplitH, i18n.T("t_terminal_menu_split_h"), false, func() {
				_ = m.SplitSessionPaneDirected(sess, "right", "", "", "", 0)
				m.bumpQuake()
			})
			renderTermTinyBtn(p, "quake-split-v", uikit.IconSplitV, i18n.T("t_terminal_menu_split_v"), false, func() {
				_ = m.SplitSessionPaneDirected(sess, "down", "", "", "", 0)
				m.bumpQuake()
			})
			renderTermTinyBtnReactive(p, "quake-pin",
				func() *ui.SVG { return uikit.IconPin },
				func() string { return i18n.T("t_term_quake_pin") },
				func() bool {
					m.quakeRev.Track()
					return m.ws.Quake.Pinned
				},
				func() {
					m.ws.Quake.Pinned = !m.ws.Quake.Pinned
					m.bumpQuake()
				})
			renderTermTinyBtn(p, "quake-hide", uikit.IconClose, i18n.T("t_term_quake_hide"), false, func() {
				if m.ws.Quake.Win != nil && !m.ws.Quake.Win.IsDestroyed() {
					m.ws.Quake.Win.Hide()
				}
				m.ws.Quake.Visible = false
				m.bumpQuake()
				m.bumpMain()
			})
		})

		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(func() string {
				m.quakeRev.Track()
				m.mainRev.Track()
				return m.terminalSessionTreeKey(sess, p.Dark)
			}, func(_ string) {
				if sess.Root != nil {
					m.renderTerminalSplitNode(p, sess, sess.Root)
				}
			})
			m.renderSessionFloatingFindOverlay(p, sess, "quake")
		})
	})
}

func (m *Module) closeQuakeWindow() {
	m.ws.Quake.Visible = false
	if m.ws.Quake.Win != nil {
		if !m.ws.Quake.Win.IsDestroyed() {
			m.ws.Quake.Win.Destroy()
		}
		m.ws.Quake.Win = nil
	}
	if m.ws.Quake.Session != nil {
		for _, p := range m.ws.Quake.Session.Panes {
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
		m.ws.Quake.Session = nil
	}
}
