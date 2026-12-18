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

// wsTearOutEntry 跟踪从工作台（顶部叠放/平铺区、底部终端坞或画布）弹出到独立悬浮窗口的活体终端会话。
type wsTearOutEntry struct {
	Session       *embeddedTermSession
	Window        *mygo.Window
	OrigSide      string // "bottom" | "top"
	OrigZoneID    string
	OrigZoneOrder []string
	Pinned        bool
	Closing       bool
}

func computeFloatingWindowBoundsAtCursor(width, height int) mygo.Rectangle {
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

func detachSessionViewHandles(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	for _, p := range sess.Panes {
		if p != nil {
			p.ViewHandle = ui.Element{}
		}
	}
}

// TearOutWorkspaceSession 将工作台中的单个活体终端零中断弹出为独立悬浮窗口（默认置顶，可随时切换置顶或吸回工作台）。
func (m *Module) TearOutWorkspaceSession(sessID string, pinned, atCursor bool) error {
	idx := -1
	for i, s := range m.term.Sessions {
		if s != nil && s.ID == sessID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("workspace terminal session not found: %s", sessID)
	}
	sess := m.term.Sessions[idx]
	origSide := m.codeWS.DockPlacement[sessID]
	if origSide != "bottom" && origSide != "top" {
		origSide = "bottom"
	}
	origZoneID := ""
	var origZoneOrder []string
	if z := m.findDockBottomZoneByPane(sessID); z != nil {
		origZoneID = z.ID
		var tearOuts []*wsTearOutEntry
		for _, tid := range m.sortedWorkspaceTearOutIDs() {
			entry := m.term.TearOutWindows[tid]
			if entry != nil && entry.Session != nil && !entry.Session.IsService && entry.OrigSide != "top" && entry.OrigZoneID == z.ID {
				tearOuts = append(tearOuts, entry)
			}
		}
		origZoneOrder = append([]string(nil), savedDockBottomPaneOrder(z.PaneIDs, tearOuts)...)
		for _, entry := range tearOuts {
			entry.OrigZoneOrder = origZoneOrder
		}
	}

	// 从主窗口会话列表移出，先走 syncCardTabGroups 自动将同组剩余子标签提升为新宿主，再清理本会话自身在停靠/画布中的挂载位，确保同一 live terminal.View 绝不双重挂载
	m.term.Sessions = append(m.term.Sessions[:idx], m.term.Sessions[idx+1:]...)
	m.syncCardTabGroups()
	m.removePaneFromDockBottomZones(sessID)
	delete(m.codeWS.DockPlacement, sessID)
	delete(m.codeWS.DockBottomVisible, sessID)
	for _, st := range m.codeWS.DockTopStacks {
		if st != nil {
			kept := st.Order[:0]
			for _, id := range st.Order {
				if id != sessID {
					kept = append(kept, id)
				}
			}
			st.Order = kept
			if st.ActiveID == sessID {
				st.ActiveID = ""
			}
		}
	}
	if len(m.codeWS.Data.Canvas.Windows) > 0 {
		kept := m.codeWS.Data.Canvas.Windows[:0]
		for _, w := range m.codeWS.Data.Canvas.Windows {
			if w.SessionID != sessID {
				kept = append(kept, w)
			}
		}
		m.codeWS.Data.Canvas.Windows = kept
	}
	if m.codeWS.ActiveTermID == sessID {
		m.codeWS.ActiveTermID = ""
	}
	if m.term.ActiveSessionID == sessID {
		m.term.ActiveSessionID = ""
	}
	if m.codeWS.DockFocusedBottomID == sessID {
		m.codeWS.DockFocusedBottomID = ""
	}

	if m.term.TearOutWindows == nil {
		m.term.TearOutWindows = map[string]*wsTearOutEntry{}
	}
	entry := &wsTearOutEntry{
		Session:       sess,
		OrigSide:      origSide,
		OrigZoneID:    origZoneID,
		OrigZoneOrder: origZoneOrder,
		Pinned:        pinned,
	}
	m.term.TearOutWindows[sess.ID] = entry
	m.invalidateSessionByIDCache()
	m.invalidateDockSync()
	m.ensureDockSynced()

	detachSessionViewHandles(sess)
	if ap := sess.activePane(); ap != nil {
		ap.requestFocus()
	}

	if m.disableDesktop() || m.isDemo() {
		m.termRev.Bump()
		m.dockRev.Bump()
		m.sidebarRev.Bump()
		return nil
	}

	winTitle := i18n.Tf("t_term_tearout_win_title", i18n.Args{"title": sess.displayTitle()})
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:       winTitle,
		Width:       960,
		Height:      600,
		AlwaysOnTop: pinned,
		Content: ui.View(func() {
			m.renderWorkspaceTearOutWindow(entry)
		}),
	})
	if atCursor {
		win.SetBounds(computeFloatingWindowBoundsAtCursor(960, 600))
	}
	_ = uikit.SetWindowCornerPreference(win.NativeHandle(), uikit.WindowCornerRound)
	entry.Window = win
	win.OnClose(func(ev *mygo.CloseEvent) {
		if m.quitting || entry.Closing {
			return
		}
		ev.PreventDefault()
		m.ReattachWorkspaceSession(sess.ID)
	})
	win.Focus()
	m.termRev.Bump()
	m.dockRev.Bump()
	m.sidebarRev.Bump()
	return nil
}

// ReattachWorkspaceSession 将悬浮窗中的工作台终端无缝吸回原位置（底部终端坞/顶部终端区）并销毁浮窗。
func (m *Module) ReattachWorkspaceSession(sessID string) {
	entry := m.term.TearOutWindows[sessID]
	if entry == nil {
		return
	}
	delete(m.term.TearOutWindows, sessID)
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Closing = true
		entry.Window.Destroy()
	}
	sess := entry.Session
	if sess != nil {
		detachSessionViewHandles(sess)
		m.term.Sessions = append([]*embeddedTermSession{sess}, m.term.Sessions...)
		side := entry.OrigSide
		if side != "top" && side != "bottom" {
			side = "bottom"
		}
		if m.codeWS.DockPlacement == nil {
			m.codeWS.DockPlacement = map[string]string{}
		}
		m.codeWS.DockPlacement[sess.ID] = side
		if side == "bottom" {
			m.codeWS.Data.Dock.BottomCollapsed = false
			if m.codeWS.DockBottomVisible == nil {
				m.codeWS.DockBottomVisible = map[string]bool{}
			}
			m.codeWS.DockBottomVisible[sess.ID] = true
			if entry.OrigZoneID != "" {
				if z := m.findDockBottomZone(entry.OrigZoneID); z != nil && len(z.PaneIDs) < dockBottomMaxSplitLen {
					z.PaneIDs = append(z.PaneIDs, sess.ID)
					z.ActivePaneID = sess.ID
					m.codeWS.DockActiveBottomZoneID = z.ID
				} else {
					nz := &dockBottomZone{ID: m.nextDockBottomZoneID(), ActivePaneID: sess.ID, PaneIDs: []string{sess.ID}}
					m.codeWS.DockBottomZones = append(m.codeWS.DockBottomZones, nz)
					m.codeWS.DockActiveBottomZoneID = nz.ID
				}
			} else {
				nz := &dockBottomZone{ID: m.nextDockBottomZoneID(), ActivePaneID: sess.ID, PaneIDs: []string{sess.ID}}
				m.codeWS.DockBottomZones = append(m.codeWS.DockBottomZones, nz)
				m.codeWS.DockActiveBottomZoneID = nz.ID
			}
			if af := m.activeCodeFolder(); af != nil {
				m.recordDockBottomActiveZone(af.ID, m.codeWS.DockActiveBottomZoneID)
			}
			m.codeWS.DockFocusedBottomID = sess.ID
		}
		m.codeWS.ActiveTermID = sess.ID
		m.term.ActiveSessionID = sess.ID
		m.invalidateSessionByIDCache()
		m.invalidateDockSync()
		m.ensureDockSynced()
		if ap := sess.activePane(); ap != nil {
			ap.requestFocus()
		}
	}
	if win := m.window(); win != nil && !win.IsDestroyed() {
		win.Focus()
	}
	m.termRev.Bump()
	m.dockRev.Bump()
	m.sidebarRev.Bump()
}

// ToggleWorkspaceTearOutPinned 切换独立悬浮终端窗口的始终置顶（AlwaysOnTop）状态。
func (m *Module) ToggleWorkspaceTearOutPinned(sessID string) {
	entry := m.term.TearOutWindows[sessID]
	if entry == nil {
		return
	}
	entry.Pinned = !entry.Pinned
	if entry.Window != nil && !entry.Window.IsDestroyed() {
		entry.Window.SetAlwaysOnTop(entry.Pinned)
	}
	m.termRev.Bump()
	m.dockRev.Bump()
}

// FocusWorkspaceTearOutWindow 将指定的悬浮终端窗口唤起前置。
func (m *Module) FocusWorkspaceTearOutWindow(sessID string) {
	entry := m.term.TearOutWindows[sessID]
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

// ReattachAllWorkspaceTearOutSessions 将全部悬浮中的工作台终端一键吸回主窗。
func (m *Module) ReattachAllWorkspaceTearOutSessions() {
	ids := m.sortedWorkspaceTearOutIDs()
	for _, id := range ids {
		m.ReattachWorkspaceSession(id)
	}
}

func (m *Module) sortedWorkspaceTearOutIDs() []string {
	if len(m.term.TearOutWindows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(m.term.TearOutWindows))
	for id := range m.term.TearOutWindows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m *Module) renderWorkspaceTearOutWindow(entry *wsTearOutEntry) {
	c := ui.Current()
	if entry == nil || entry.Session == nil {
		return
	}
	sess := entry.Session
	palMemo := uikit.BindSecondaryWindowChrome(c, m.cfg, &m.termRev)
	pInit := ui.Untrack(palMemo.Get)

	ui.Column().Key("cws-tearout-"+sess.ID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(func() style.Color {
		return palMemo.Get().Canvas
	})).Children(func() {
		ui.DynamicOn(palMemo.Get, func(p uikit.Palette) {
			ui.Row().Unselectable().Style(
				style.Height(36), style.NoShrink(true), style.Padding(0, 10), style.Gap(6),
				style.Background(p.Card), style.BorderColor(p.Divider), style.Align(style.Center),
				style.BorderWidth(0, 0, 1, 0),
			).DragWindow().Children(func() {
				if isSessionWSL(sess) {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "WSL")
				} else {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "Win")
				}
				ui.Text(func() string {
					m.termRev.Track()
					return sess.displayTitle()
				}).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

				ui.Text(func() string {
					m.termRev.Track()
					if ap := sess.activePane(); ap != nil {
						return ap.currentDir()
					}
					return ""
				}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)

				ui.DynamicOn(func() bool {
					m.termRev.Track()
					return entry.Pinned
				}, func(pinned bool) {
					pinLbl := i18n.T("t_term_tearout_pin")
					if pinned {
						pinLbl = i18n.T("t_term_tearout_pinned")
					}
					uikit.RenderPillButton(p, "cws-to-pin-"+sess.ID, uikit.IconPin, pinLbl, pinned, func() {
						m.ToggleWorkspaceTearOutPinned(sess.ID)
					})
				})

				uikit.RenderPrimaryAction(p, "cws-to-reattach-"+sess.ID, uikit.IconMonitor, i18n.T("t_term_act_reattach_main"), func() {
					m.ReattachWorkspaceSession(sess.ID)
				})
			})
		})

		ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Background(func() style.Color {
			return m.activeTerminalBackground(palMemo.Get().Dark)
		}), style.Overflow(style.Clip)).Children(func() {
			if sess.Root != nil {
				m.renderTerminalSplitNode(pInit, sess, sess.Root)
			}
		})
	})
}

func (m *Module) closeAllWorkspaceTearOutWindows() {
	for id, entry := range m.term.TearOutWindows {
		if entry != nil {
			entry.Closing = true
			if entry.Window != nil && !entry.Window.IsDestroyed() {
				entry.Window.Destroy()
			}
			if entry.Session != nil {
				for _, pane := range entry.Session.Panes {
					if pane != nil && pane.Term != nil {
						_ = pane.Term.Close()
						pane.Term = nil
					}
				}
			}
		}
		delete(m.term.TearOutWindows, id)
	}
}

func isPointerOutsideWindow(ev ui.PointerEvent, c *ui.Context) bool {
	if c == nil {
		return false
	}
	sz := c.Size().Peek()
	if sz.Width <= 0 || sz.Height <= 0 {
		return false
	}
	const margin = float32(28)
	return ev.Window.X < -margin || ev.Window.Y < -margin || ev.Window.X > sz.Width+margin || ev.Window.Y > sz.Height+margin
}
