package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

const (
	stackCascadeStepX     = float32(28)
	stackCascadeStepY     = float32(34)
	stackSpineWidth       = float32(48)
	stackSpineGap         = float32(4)
	stackCascadeMaxCanvas = 6
	stackCascadeMaxDock   = 5
)

func stackCascadeVisibleWindow(total, activeIdx, maxSlots int) (start, end int) {
	if total <= 0 {
		return 0, 0
	}
	if maxSlots <= 0 || total <= maxSlots {
		return 0, total
	}
	if activeIdx < 0 {
		activeIdx = 0
	}
	if activeIdx >= total {
		activeIdx = total - 1
	}
	half := maxSlots / 2
	start = activeIdx - half
	if start < 0 {
		start = 0
	}
	end = start + maxSlots
	if end > total {
		end = total
		start = end - maxSlots
	}
	return start, end
}

func (m *Module) effectiveStackStyle() codews.StackStyle {
	switch m.codeWS.Data.StackStyle {
	case codews.StackStyleVertical, codews.StackStyleSpine, codews.StackStyleCascade:
		return m.codeWS.Data.StackStyle
	default:
		return codews.StackStyleCascade
	}
}

func (m *Module) setStackStyle(style codews.StackStyle) {
	switch style {
	case codews.StackStyleVertical, codews.StackStyleSpine, codews.StackStyleCascade:
	default:
		style = codews.StackStyleCascade
	}
	if m.codeWS.Data.StackStyle == style {
		return
	}
	m.codeWS.Data.StackStyle = style
	if m.codeWS.Data.LayoutMode == codews.LayoutCanvas && len(m.codeWS.Data.Canvas.Zones) > 0 {
		m.relayoutCanvasZonesKeepingWindows()
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategorySwitch, "workspace.stack.style", "workspace", map[string]string{"style": string(style)})
}

func (m *Module) renderStackStyleSwitcher(c *ui.Context, p uikit.Palette, keyPrefix string) {
	cur := m.effectiveStackStyle()
	opts := []struct {
		style    codews.StackStyle
		labelKey string
	}{
		{codews.StackStyleCascade, "t_codews_stack_style_cascade"},
		{codews.StackStyleVertical, "t_codews_stack_style_vertical"},
		{codews.StackStyleSpine, "t_codews_stack_style_spine"},
	}
	ui.Row(c.Key(keyPrefix+"-ss-grp")).Gap(3).Padding(2, 3).Radius(7).
		Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
		for _, opt := range opts {
			active := cur == opt.style
			lbl := i18n.T(opt.labelKey)
			btn := ui.ButtonBase(c.Key(keyPrefix+"-ss-"+string(opt.style))).Height(20).Padding(0, 7).Radius(5).
				Center().Cursor(ui.CursorPointer).Label(lbl).Shrink(0)
			if active {
				btn.Background(p.Card).Border(1, p.AccentBorder)
			} else if btn.Hovered() {
				btn.Background(p.CardHover)
			}
			btn.Children(func() {
				fg := p.TextSecondary
				fw := 500
				if active {
					fg = p.Accent
					fw = 600
				}
				ui.Text(c, lbl).FontSize(p.FS(10.5)).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
			})
			if btn.Clicked() {
				m.setStackStyle(opt.style)
			}
		}
	})
}

func formatSpineVerticalTitle(raw string, maxLines int) string {
	s := strings.TrimSpace(raw)
	for _, pref := range []string{"[WSL] ", "[Win] ", "[WSL]", "[Win]", "WSL ", "Win "} {
		s = strings.TrimPrefix(s, pref)
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "T"
	}
	runes := []rune(s)
	var lines []string
	i := 0
	for i < len(runes) && len(lines) < maxLines {
		r := runes[i]
		if r == ' ' || r == '·' || r == '-' {
			i++
			continue
		}
		if r > 127 {
			lines = append(lines, string(r))
			i++
		} else {
			end := i + 3
			if end > len(runes) {
				end = len(runes)
			}
			for j := i; j < end; j++ {
				if runes[j] > 127 || runes[j] == ' ' || runes[j] == '·' {
					end = j
					break
				}
			}
			if end == i {
				end = i + 1
			}
			lines = append(lines, string(runes[i:end]))
			i = end
		}
	}
	if len(lines) == 0 {
		return "T"
	}
	return strings.Join(lines, "\n")
}

func (m *Module) cardHasExplicitAlert(hostSess *embeddedTermSession) bool {
	tabs, _, _ := m.cardTabSessions(hostSess)
	for _, s := range tabs {
		if m.hasVisibleTerminalAlert(s) {
			return true
		}
	}
	return false
}

func (m *Module) renderStackSpineStrip(c *ui.Context, p uikit.Palette, key string, sess *embeddedTermSession, layerNum int, allowClose bool) (clicked, closed bool) {
	if sess == nil {
		return false, false
	}
	tabs, _, dispSess := m.cardTabSessions(sess)
	if dispSess == nil {
		dispSess = sess
	}
	hasAlert := m.cardHasExplicitAlert(sess)
	bg := p.SurfaceSub
	borderCol := p.BorderStrong
	accentBar := p.Accent
	envTag := "Win"
	envBg, envFg := p.AccentSoft, p.Accent
	if isSessionWSL(dispSess) {
		accentBar = p.Cyan
		envTag = "WSL"
		envBg, envFg = p.CyanSoft, p.Cyan
	}
	if hasAlert {
		borderCol = p.Warning.Alpha(0.55)
	}

	spine := ui.ButtonBase(c.Key(key)).Width(stackSpineWidth).Shrink(0).FillHeight().Radius(8).
		Background(bg).Border(1.2, borderCol).Clip().Cursor(ui.CursorPointer).Label(dispSess.displayTitle())
	if spine.Hovered() {
		spine.Background(p.CardHover).Border(1.2, p.AccentBorder)
	}

	closeHit := false
	spine.Children(func() {
		ui.Column(c).Fill().Padding(0).AlignItems(ui.Center).Children(func() {
			ui.Box(c).FillWidth().Height(3).Background(accentBar).Shrink(0)
			ui.Column(c).Grow(1).FillWidth().Padding(7, 4, 6, 4).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, dispSess)).Shrink(0)
					ui.Text(c, fmt.Sprintf("#%d", layerNum)).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
				})
				uikit.RenderTinyTag(c, p, envBg, envFg, envTag)
				if len(tabs) > 1 {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.Accent, i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": len(tabs)}))
				}
				if hasAlert {
					ui.Box(c).Size(18, 18).Radius(99).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.45)).Center().Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconBell).Size(10, 10).TextColor(p.Warning)
					})
				}
				ui.Text(c, formatSpineVerticalTitle(dispSess.displayTitle(), 8)).
					FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).TextAlign(ui.Center)
				ui.Spacer(c)
				if allowClose {
					cls := ui.ButtonBase(c.Key(key+"-cls")).Size(20, 20).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
					if cls.Hovered() {
						cls.Background(p.DangerSoft)
					}
					cls.Children(func() {
						ui.Icon(c, uikit.IconClose).Size(9.5, 9.5).TextColor(p.TextMuted)
					})
					if cls.Clicked() {
						closeHit = true
					}
				}
			})
		})
	})

	if closeHit {
		return false, true
	}
	if spine.Clicked() {
		return true, false
	}
	return false, false
}

func (m *Module) renderStackCascadeOccludedContent(c *ui.Context, p uikit.Palette, key string, sess *embeddedTermSession, layerNum int, titleAtBottom bool, shell ui.Element) (clicked, closed bool) {
	if sess == nil {
		return false, false
	}
	tabs, _, dispSess := m.cardTabSessions(sess)
	if dispSess == nil {
		dispSess = sess
	}
	hasAlert := m.cardHasExplicitAlert(sess)
	bg := p.SurfaceSub
	headBg := p.Card
	borderCol := p.BorderStrong
	sideCol := p.Accent
	envTag := "Win"
	envBg, envFg := p.AccentSoft, p.Accent
	if isSessionWSL(dispSess) {
		sideCol = p.Cyan
		envTag = "WSL"
		envBg, envFg = p.CyanSoft, p.Cyan
	}
	if hasAlert {
		borderCol = p.Warning.Alpha(0.55)
	}

	shell.Radius(10).Background(bg).Border(1.2, borderCol).
		Shadow(0, 6, 18, 0, p.ShadowCard).Clip().Cursor(ui.CursorPointer).Label(dispSess.displayTitle())
	if shell.Hovered() {
		shell.Border(1.4, p.AccentBorder)
	}

	closeHit := false
	renderBar := func() {
		bwTop, bwBot := float32(0), float32(1)
		if titleAtBottom {
			bwTop, bwBot = 1, 0
		}
		ui.Row(c).Unselectable().Height(stackCascadeStepY).Shrink(0).Padding(0, 10).Gap(6).
			AlignItems(ui.Center).Background(headBg).BorderWidth(bwTop, 0, bwBot, 0).BorderColor(p.Divider).Children(func() {
			ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, dispSess)).Shrink(0)
			ui.Text(c, fmt.Sprintf("#%d", layerNum)).FontSize(p.FS(10)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			uikit.RenderTinyTag(c, p, envBg, envFg, envTag)
			if len(tabs) > 1 {
				uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": len(tabs)}))
			}
			ui.Text(c, dispSess.displayTitle()).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
			if tail := terminalTailPreviewLines(dispSess, 1); len(tail) > 0 {
				ui.Text(c, tail[0]).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).
					Direction(ui.LeftToRight).Grow(1).SingleLine()
			} else {
				ui.Spacer(c)
			}
			if hasAlert {
				m.renderGentleAlertTag(c, p)
			}
			ui.Text(c, i18n.T("t_codews_canvas_stack_bring_front")).FontSize(p.FS(10)).TextColor(p.Accent).SingleLine()
			cls := ui.ButtonBase(c.Key(key+"-cls")).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
			if cls.Hovered() {
				cls.Background(p.DangerSoft)
			}
			cls.Children(func() {
				ui.Icon(c, uikit.IconClose).Size(9.5, 9.5).TextColor(p.TextMuted)
			})
			if cls.Clicked() {
				closeHit = true
			}
		})
	}

	renderBody := func() {
		ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
			if titleAtBottom {
				ui.Box(c).Grow(1).FillHeight().Background(p.Canvas.Alpha(0.35))
				ui.Box(c).Width(stackCascadeStepX - 3).FillHeight().Background(sideCol.Alpha(0.06)).Shrink(0)
				ui.Box(c).Width(3).FillHeight().Background(sideCol.Alpha(0.75)).Shrink(0)
			} else {
				ui.Box(c).Width(3).FillHeight().Background(sideCol.Alpha(0.75)).Shrink(0)
				ui.Box(c).Width(stackCascadeStepX - 3).FillHeight().Background(sideCol.Alpha(0.06)).Shrink(0)
				ui.Box(c).Grow(1).FillHeight().Background(p.Canvas.Alpha(0.35))
			}
		})
	}

	shell.Children(func() {
		ui.Column(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
			if titleAtBottom {
				renderBody()
				renderBar()
			} else {
				renderBar()
				renderBody()
			}
		})
	})

	if closeHit {
		return false, true
	}
	if shell.Clicked() {
		return true, false
	}
	return false, false
}

// --- Per-Card Horizontal Sub-Tabs ---

func (m *Module) syncCardTabGroups() {
	if len(m.codeWS.CardTabGroups) == 0 {
		return
	}
	alive := make(map[string]bool, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		alive[s.ID] = true
	}

	type rekeyItem struct {
		oldHost string
		newHost string
		group   *termCardTabGroup
	}
	var rekeys []rekeyItem
	var deletes []string

	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil {
			deletes = append(deletes, hostID)
			continue
		}
		seen := make(map[string]bool, len(g.Tabs))
		surviving := make([]string, 0, len(g.Tabs))
		prevActiveIdx := -1
		for idx, id := range g.Tabs {
			if id == g.ActiveID {
				prevActiveIdx = idx
			}
			if alive[id] && !seen[id] {
				seen[id] = true
				surviving = append(surviving, id)
			}
		}
		if len(surviving) == 0 {
			deletes = append(deletes, hostID)
			continue
		}
		g.Tabs = surviving
		if !seen[g.ActiveID] {
			pick := prevActiveIdx
			if pick < 0 {
				pick = 0
			}
			if pick >= len(surviving) {
				pick = len(surviving) - 1
			}
			g.ActiveID = surviving[pick]
		}
		newHost := surviving[0]
		if newHost != hostID {
			g.HostID = newHost
			rekeys = append(rekeys, rekeyItem{oldHost: hostID, newHost: newHost, group: g})
		} else if len(surviving) <= 1 {
			deletes = append(deletes, hostID)
		}
	}

	for _, id := range deletes {
		delete(m.codeWS.CardTabGroups, id)
	}
	for _, rk := range rekeys {
		delete(m.codeWS.CardTabGroups, rk.oldHost)
		for _, st := range m.codeWS.DockTopStacks {
			if st == nil {
				continue
			}
			for i, id := range st.Order {
				if id == rk.oldHost {
					st.Order[i] = rk.newHost
				}
			}
			if st.ActiveID == rk.oldHost {
				st.ActiveID = rk.newHost
			}
		}
		for i := range m.codeWS.Data.Canvas.Windows {
			if m.codeWS.Data.Canvas.Windows[i].Kind == "term" && m.codeWS.Data.Canvas.Windows[i].SessionID == rk.oldHost {
				m.codeWS.Data.Canvas.Windows[i].SessionID = rk.newHost
			}
		}
		if m.codeWS.DockPlacement != nil {
			if slot, ok := m.codeWS.DockPlacement[rk.oldHost]; ok {
				m.codeWS.DockPlacement[rk.newHost] = slot
				if slot == "top" {
					delete(m.codeWS.DockBottomVisible, rk.newHost)
				} else if slot == "bottom" {
					if m.codeWS.DockBottomVisible == nil {
						m.codeWS.DockBottomVisible = map[string]bool{}
					}
					if vis, had := m.codeWS.DockBottomVisible[rk.oldHost]; had {
						m.codeWS.DockBottomVisible[rk.newHost] = vis
					} else {
						m.codeWS.DockBottomVisible[rk.newHost] = true
					}
					if m.codeWS.DockFocusedBottomID == rk.oldHost {
						m.codeWS.DockFocusedBottomID = rk.newHost
					}
				}
			}
		}
		if len(rk.group.Tabs) > 1 {
			m.codeWS.CardTabGroups[rk.newHost] = rk.group
		}
	}
}

func (m *Module) isCardSecondaryTab(sessID string) bool {
	if sessID == "" || len(m.codeWS.CardTabGroups) == 0 {
		return false
	}
	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil || hostID == sessID {
			continue
		}
		for _, id := range g.Tabs {
			if id == sessID {
				return true
			}
		}
	}
	return false
}

func (m *Module) findCardHostForSession(sessID string) string {
	if sessID == "" {
		return ""
	}
	if _, ok := m.codeWS.CardTabGroups[sessID]; ok {
		return sessID
	}
	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil {
			continue
		}
		for _, id := range g.Tabs {
			if id == sessID {
				return hostID
			}
		}
	}
	return sessID
}

func (m *Module) cardTabSessions(hostSess *embeddedTermSession) (tabs []*embeddedTermSession, activeIdx int, activeSess *embeddedTermSession) {
	if hostSess == nil {
		return nil, 0, nil
	}
	g := m.codeWS.CardTabGroups[hostSess.ID]
	if g == nil || len(g.Tabs) <= 1 {
		return []*embeddedTermSession{hostSess}, 0, hostSess
	}
	tabs = make([]*embeddedTermSession, 0, len(g.Tabs))
	activeIdx = -1
	for _, id := range g.Tabs {
		if s := m.workspaceFindSessionByID(id); s != nil {
			if id == g.ActiveID {
				activeIdx = len(tabs)
			}
			tabs = append(tabs, s)
		}
	}
	if len(tabs) == 0 {
		return []*embeddedTermSession{hostSess}, 0, hostSess
	}
	if activeIdx < 0 || activeIdx >= len(tabs) {
		activeIdx = len(tabs) - 1
	}
	return tabs, activeIdx, tabs[activeIdx]
}

func (m *Module) cardHasAnyAttention(hostSess *embeddedTermSession) bool {
	tabs, _, _ := m.cardTabSessions(hostSess)
	for _, s := range tabs {
		if s != nil && s.NeedsAttention {
			return true
		}
	}
	return false
}

func (m *Module) attachSessionAsCardTab(hostID, newSessID string) {
	if hostID == "" || newSessID == "" || hostID == newSessID {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	if m.codeWS.CardTabGroups == nil {
		m.codeWS.CardTabGroups = map[string]*termCardTabGroup{}
	}
	g := m.codeWS.CardTabGroups[hostID]
	if g == nil {
		g = &termCardTabGroup{
			HostID:   hostID,
			Tabs:     []string{hostID},
			ActiveID: hostID,
		}
		m.codeWS.CardTabGroups[hostID] = g
	}
	exists := false
	for _, id := range g.Tabs {
		if id == newSessID {
			exists = true
			break
		}
	}
	if !exists {
		g.Tabs = append(g.Tabs, newSessID)
	}
	g.ActiveID = newSessID

	if m.codeWS.DockPlacement == nil {
		m.codeWS.DockPlacement = map[string]string{}
	}
	hostSlot := m.codeWS.DockPlacement[hostID]
	if hostSlot != "bottom" {
		hostSlot = "top"
	}
	m.codeWS.DockPlacement[newSessID] = hostSlot
	delete(m.codeWS.DockBottomVisible, newSessID)
	m.codeWS.ActiveTermID = newSessID
	m.term.ActiveSessionID = newSessID
}

func (m *Module) selectCardTab(hostID, tabSessID string) {
	if hostID == "" || tabSessID == "" {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	g := m.codeWS.CardTabGroups[hostID]
	if g == nil {
		return
	}
	for _, id := range g.Tabs {
		if id == tabSessID {
			g.ActiveID = tabSessID
			m.codeWS.ActiveTermID = tabSessID
			m.term.ActiveSessionID = tabSessID
			if ts := m.workspaceFindSessionByID(tabSessID); ts != nil {
				m.markSessionSeen(ts)
				if ap := ts.activePane(); ap != nil {
					ap.ViewHandle.Focus()
				}
			}
			m.trackFeature(telemetry.CategorySwitch, "workspace.card.switch_tab", "workspace", map[string]string{"via": "click"})
			return
		}
	}
}

func (m *Module) cycleCardTab(hostID string, delta int) {
	if hostID == "" || delta == 0 {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	g := m.codeWS.CardTabGroups[hostID]
	if g == nil || len(g.Tabs) < 2 {
		return
	}
	n := len(g.Tabs)
	cur := 0
	for i, id := range g.Tabs {
		if id == g.ActiveID {
			cur = i
			break
		}
	}
	next := (cur + delta%n + n) % n
	g.ActiveID = g.Tabs[next]
	m.codeWS.ActiveTermID = g.ActiveID
	m.term.ActiveSessionID = g.ActiveID
	if ts := m.workspaceFindSessionByID(g.ActiveID); ts != nil {
		m.markSessionSeen(ts)
		if ap := ts.activePane(); ap != nil {
			ap.ViewHandle.Focus()
		}
	}
	dir := "next"
	if delta < 0 {
		dir = "prev"
	}
	m.trackFeature(telemetry.CategorySwitch, "workspace.card.switch_tab", "workspace", map[string]string{"via": "cycle", "dir": dir})
}

func (m *Module) cycleFocusedWorkspaceCardTab(delta int) {
	if delta == 0 {
		return
	}
	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutDock:
		if m.codeWS.Data.Dock.TopMode == "stack" {
			st := m.ensureDefaultDockTopStack()
			if st != nil && st.ActiveID != "" {
				m.cycleCardTab(st.ActiveID, delta)
				return
			}
		}
		if m.codeWS.DockFocusedBottomID != "" {
			m.cycleCardTab(m.codeWS.DockFocusedBottomID, delta)
		}
	case codews.LayoutCanvas:
		cv := &m.codeWS.Data.Canvas
		targetHost := ""
		if m.codeWS.CanvasFocusedWinID != "" {
			for _, w := range cv.Windows {
				if w.ID == m.codeWS.CanvasFocusedWinID && w.Kind == "term" && w.SessionID != "" {
					targetHost = w.SessionID
					break
				}
			}
		}
		if targetHost == "" && m.codeWS.ActiveTermID != "" {
			actHost := m.findCardHostForSession(m.codeWS.ActiveTermID)
			for _, w := range cv.Windows {
				if w.Kind == "term" && w.SessionID == actHost {
					targetHost = w.SessionID
					break
				}
			}
		}
		if targetHost == "" {
			bestZ := -1
			for _, w := range cv.Windows {
				if w.Kind == "term" && w.SessionID != "" && w.Z >= bestZ {
					bestZ = w.Z
					targetHost = w.SessionID
				}
			}
		}
		if targetHost != "" {
			m.cycleCardTab(targetHost, delta)
		}
	}
}

func (m *Module) closeCardGroupSessions(hostID string) {
	if hostID == "" {
		return
	}
	hostID = m.findCardHostForSession(hostID)
	ids := []string{hostID}
	if g := m.codeWS.CardTabGroups[hostID]; g != nil && len(g.Tabs) > 0 {
		ids = append([]string(nil), g.Tabs...)
	}
	delete(m.codeWS.CardTabGroups, hostID)
	for _, id := range ids {
		m.closeTerminalSession(id)
	}
}

func (m *Module) launchCardSubTab(hostSess *embeddedTermSession, targetOverride, agentID, customCmd, titleOverride string) *embeddedTermSession {
	if hostSess == nil {
		return nil
	}
	_, _, curSess := m.cardTabSessions(hostSess)
	if curSess == nil {
		curSess = hostSess
	}

	target := strings.TrimSpace(targetOverride)
	if target == "" {
		if m.codeWS.Data.LayoutMode == codews.LayoutDock && strings.TrimSpace(m.codeWS.Data.Dock.TopDefault.Target) != "" {
			target = m.codeWS.Data.Dock.TopDefault.Target
		} else if isSessionWSL(curSess) {
			if curSess.Profile.Distro != "" {
				target = "wsl:" + curSess.Profile.Distro
			} else {
				target = "wsl"
			}
		} else {
			target = "win"
		}
	}
	agent := strings.TrimSpace(agentID)
	if agent == "" {
		if m.codeWS.Data.LayoutMode == codews.LayoutDock && strings.TrimSpace(m.codeWS.Data.Dock.TopDefault.AgentID) != "" {
			agent = m.codeWS.Data.Dock.TopDefault.AgentID
		} else {
			agent = "shell"
		}
	}

	prof, isWSL, env, err := m.workspaceResolveTerminalTarget(target)
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return nil
	}

	projID := curSess.ProjectID
	projName := ""
	workDir := ""
	if ap := curSess.activePane(); ap != nil {
		rawDir := strings.TrimSpace(ap.currentDir())
		if rawDir != "" {
			if isWSL {
				if strings.HasPrefix(rawDir, "/") {
					workDir = rawDir
				} else if wslDir, ok := termkit.WindowsToWSLPath(rawDir); ok {
					workDir = wslDir
				} else {
					workDir = rawDir
				}
			} else {
				sourceEnv := ap.Env
				if sourceEnv.Distro == "" {
					sourceEnv.Distro = curSess.Profile.Distro
				}
				workDir = resolveSafeWindowsWorkDir(rawDir, sourceEnv)
			}
		}
	}
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == projID {
			projName = f.Name
			if workDir == "" {
				if isWSL {
					if wslDir, ok := termkit.WindowsToWSLPath(f.Path); ok {
						workDir = wslDir
					} else {
						workDir = f.Path
					}
				} else {
					workDir = resolveSafeWindowsWorkDir(f.Path, env)
				}
			}
			break
		}
	}
	if workDir == "" {
		if af := m.activeCodeFolder(); af != nil {
			if projID == "" {
				projID = af.ID
			}
			if projName == "" {
				projName = af.Name
			}
			if isWSL {
				if wslDir, ok := termkit.WindowsToWSLPath(af.Path); ok {
					workDir = wslDir
				} else {
					workDir = af.Path
				}
			} else {
				workDir = resolveSafeWindowsWorkDir(af.Path, env)
			}
		}
	}
	if !isWSL {
		workDir = resolveSafeWindowsWorkDir(workDir, env)
	}
	if projName == "" && workDir != "" {
		projName = filepath.Base(strings.TrimRight(workDir, `/\`))
	}

	if !isWSL && m.confirmCompatibleWindowsShell(prof, workDir, func(profileID string) {
		m.launchCardSubTab(hostSess, "profile:"+profileID, agentID, customCmd, titleOverride)
	}) {
		return nil
	}

	cmd := strings.TrimSpace(customCmd)
	preset := termkit.FindAgentPreset(agent)
	if cmd == "" && agent != "" && agent != "shell" {
		cmd = preset.Command
	}
	envTag := "Win"
	if isWSL {
		envTag = "WSL"
	}
	title := strings.TrimSpace(titleOverride)
	if title == "" {
		base := preset.ShortLabel
		if base == "" {
			if prof.Name != "" && (agent == "" || agent == "shell") {
				base = prof.Name
			} else {
				base = "Shell"
			}
		}
		if projName != "" {
			title = fmt.Sprintf("[%s] %s · %s", envTag, base, projName)
		} else {
			title = fmt.Sprintf("[%s] %s", envTag, base)
		}
	}

	sess, err := m.openEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:             title,
		WorkDir:           workDir,
		Command:           cmd,
		Env:               env,
		ProfileID:         prof.ID,
		ProjectID:         projID,
		AgentID:           agent,
		StayInCurrentView: true,
	})
	if err != nil {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return nil
	}
	if sess != nil {
		m.attachSessionAsCardTab(hostSess.ID, sess.ID)
		m.trackFeature(telemetry.CategoryLaunch, "workspace.card.new_tab", "workspace", map[string]string{
			"env":   strings.ToLower(envTag),
			"agent": strings.ToLower(agent),
		})
	}
	return sess
}

func (m *Module) buildTerminalEnvAgentMenu(menu *ui.Menu, onPick func(target, agentID string)) {
	winProfs := m.workspaceAvailableWinProfiles()
	wslProfs := m.workspaceAvailableWSLProfiles()
	menu.Submenu("Windows", func(sm *ui.Menu) {
		if len(winProfs) == 0 {
			if sm.Item(i18n.T("t_codews_dock_env_win")).Chosen() {
				onPick("win", "shell")
			}
		} else {
			for _, wp := range winProfs {
				wpCopy := wp
				if sm.Item(wpCopy.Name).Chosen() {
					onPick("profile:"+wpCopy.ID, "shell")
				}
			}
		}
		sm.Separator()
		for _, ap := range termkit.BuiltinAgentPresets() {
			apCopy := ap
			if sm.Item(apCopy.ShortLabel).Chosen() {
				onPick("win", apCopy.ID)
			}
		}
	})
	for _, wslp := range wslProfs {
		wslCopy := wslp
		menu.Submenu("WSL · "+wslCopy.Distro, func(sm *ui.Menu) {
			target := "wsl:" + wslCopy.Distro
			if sm.Item(i18n.T("t_codews_dock_tool_shell")).Chosen() {
				onPick(target, "shell")
			}
			sm.Separator()
			for _, ap := range termkit.BuiltinAgentPresets() {
				apCopy := ap
				if sm.Item(apCopy.ShortLabel).Chosen() {
					onPick(target, apCopy.ID)
				}
			}
		})
	}
}

func (m *Module) renderCardHeaderTabArea(c *ui.Context, p uikit.Palette, keyPrefix string, hostSess *embeddedTermSession) (closeTabID string) {
	tabs, _, activeSess := m.cardTabSessions(hostSess)
	if activeSess == nil {
		return ""
	}
	multi := len(tabs) > 1

	if !multi {
		if isSessionWSL(activeSess) {
			uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, "WSL")
		} else {
			uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, "Win")
		}
		ui.Text(c, activeSess.displayTitle()).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
	} else {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Height(26).Gap(4).AlignItems(ui.Center).Children(func() {
				for _, ts := range tabs {
					tsCopy := ts
					isCur := tsCopy.ID == activeSess.ID
					hasAlert := m.hasVisibleTerminalAlert(tsCopy)
					tabBtn := ui.ButtonBase(c.Key(keyPrefix+"-ctab-"+tsCopy.ID)).Height(23).Padding(0, 6, 0, 8).Radius(6).
						AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(tsCopy.displayTitle()).Shrink(0)
					if isCur {
						tabBtn.Background(p.Accent).Border(1, p.Accent).Shadow(0, 1, 4, 0, p.Accent.Alpha(0.24))
					} else if tabBtn.Hovered() {
						tabBtn.Background(p.CardHover).Border(1, p.BorderStrong)
					} else if hasAlert {
						tabBtn.Background(p.Card).Border(1, p.Warning.Alpha(0.5))
					} else {
						tabBtn.Background(p.SurfaceSub).Border(1, p.Border.Alpha(0.65))
					}

					clsHit := false
					tabBtn.Children(func() {
						if hasAlert && !isCur {
							ui.Icon(c, uikit.IconBell).Size(9.5, 9.5).TextColor(p.Warning).Shrink(0)
						} else {
							dotCol := m.workspaceTerminalStatusDot(p, tsCopy)
							if isCur {
								dotCol = p.AccentText
								if !tsCopy.hasRunningPane() {
									dotCol = p.AccentText.Alpha(0.55)
								}
							}
							ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
						}
						envLabel := "Win"
						envCol := p.Accent
						if isSessionWSL(tsCopy) {
							envLabel = "WSL"
							envCol = p.Cyan
						}
						if isCur {
							envCol = p.AccentText.Alpha(0.85)
						}
						ui.Text(c, envLabel).FontSize(p.FS(9)).FontWeight(p.FW(700)).TextColor(envCol).SingleLine()

						fg := p.TextSecondary
						fw := 500
						if isCur {
							fg = p.AccentText
							fw = 700
						} else if hasAlert {
							fg = p.Text
							fw = 600
						}
						ui.Text(c, tsCopy.displayTitle()).FontSize(p.FS(11)).FontWeight(p.FW(fw)).TextColor(fg).MaxWidth(170).SingleLine()

						tCls := ui.ButtonBase(c.Key(keyPrefix+"-ctab-cls-"+tsCopy.ID)).Size(15, 15).Radius(4).
							Center().Cursor(ui.CursorPointer).Label(i18n.T("t_codews_card_close_tab")).Shrink(0)
						if tCls.Hovered() {
							if isCur {
								tCls.Background(p.AccentText.Alpha(0.22))
							} else {
								tCls.Background(p.DangerSoft)
							}
						}
						clsIcoCol := p.TextMuted
						if isCur {
							clsIcoCol = p.AccentText.Alpha(0.8)
						}
						tCls.Children(func() {
							ui.Icon(c, uikit.IconClose).Size(8.5, 8.5).TextColor(clsIcoCol)
						})
						if tCls.Clicked() {
							clsHit = true
							closeTabID = tsCopy.ID
						}
					})
					if tabBtn.Clicked() && !clsHit {
						m.selectCardTab(hostSess.ID, tsCopy.ID)
					}
				}
			})
		})

		prevBtn := ui.ButtonBase(c.Key(keyPrefix+"-cprev-"+hostSess.ID)).Height(22).Padding(0, 6).Radius(5).
			AlignItems(ui.Center).Gap(2).Cursor(ui.CursorPointer).Label(i18n.T("t_codews_card_tab_prev")).Shrink(0)
		if prevBtn.Hovered() {
			prevBtn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
		} else {
			prevBtn.Background(p.Canvas).Border(1, p.Border)
		}
		prevBtn.Children(func() {
			ui.Icon(c, uikit.IconChevronLeft).Size(10, 10).TextColor(p.TextSecondary).Shrink(0)
			ui.Text(c, i18n.T("t_codews_card_tab_prev")).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
		})
		if prevBtn.Clicked() {
			m.cycleCardTab(hostSess.ID, -1)
		}

		nextBtn := ui.ButtonBase(c.Key(keyPrefix+"-cnext-"+hostSess.ID)).Height(22).Padding(0, 6).Radius(5).
			AlignItems(ui.Center).Gap(2).Cursor(ui.CursorPointer).Label(i18n.T("t_codews_card_tab_next")).Shrink(0)
		if nextBtn.Hovered() {
			nextBtn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
		} else {
			nextBtn.Background(p.Canvas).Border(1, p.Border)
		}
		nextBtn.Children(func() {
			ui.Text(c, i18n.T("t_codews_card_tab_next")).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
			ui.Icon(c, uikit.IconChevronRight).Size(10, 10).TextColor(p.TextSecondary).Shrink(0)
		})
		if nextBtn.Clicked() {
			m.cycleCardTab(hostSess.ID, 1)
		}
	}

	addBtn := ui.ButtonBase(c.Key(keyPrefix+"-cadd-"+hostSess.ID)).Height(22).Padding(0, 7).Radius(5).
		AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Label(i18n.T("t_codews_dock_stack_new_term")).Shrink(0)
	if addBtn.Hovered() {
		addBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else {
		addBtn.Background(p.Canvas).Border(1, p.Border)
	}
	addBtn.Children(func() {
		ui.Icon(c, uikit.IconPlus).Size(10, 10).TextColor(p.Accent).Shrink(0)
		ui.Text(c, i18n.T("t_codews_dock_stack_new_term")).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
	})
	if addBtn.Clicked() {
		m.launchCardSubTab(hostSess, "", "", "", "")
	}

	pickLbl := i18n.T("t_codews_dock_stack_pick_agent")
	pickBtn := ui.ButtonBase(c.Key(keyPrefix+"-cpick-"+hostSess.ID)).Height(22).Padding(0, 7).Radius(5).
		AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Label(pickLbl).Shrink(0)
	if pickBtn.Hovered() {
		pickBtn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		pickBtn.Background(p.Canvas).Border(1, p.Border)
	}
	pickBtn.Children(func() {
		ui.Icon(c, uikit.IconBolt).Size(10, 10).TextColor(p.Cyan).Shrink(0)
		ui.Text(c, pickLbl).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
		ui.Icon(c, uikit.IconChevronDown).Size(8.5, 8.5).TextColor(p.TextMuted).Shrink(0)
	})
	pickBtn.Menu(func(menu *ui.Menu) {
		m.buildTerminalEnvAgentMenu(menu, func(target, agentID string) {
			m.launchCardSubTab(hostSess, target, agentID, "", "")
		})
	})

	if !multi {
		cls := ui.ButtonBase(c.Key(keyPrefix+"-ccls-"+hostSess.ID)).Size(20, 20).Radius(4).Center().
			Cursor(ui.CursorPointer).Label(i18n.T("t_common_close")).Shrink(0)
		if cls.Hovered() {
			cls.Background(p.DangerSoft)
		}
		cls.Children(func() {
			ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
		})
		if cls.Clicked() {
			closeTabID = activeSess.ID
		}
	}

	return closeTabID
}

func (m *Module) renderGentleAlertTag(c *ui.Context, p uikit.Palette) {
	ui.Row(c).Height(18).Padding(0, 6).Gap(3).Radius(99).
		Background(p.WarningSoft.Alpha(0.78)).Border(1, p.Warning.Alpha(0.38)).
		AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconBell).Size(9.5, 9.5).TextColor(p.Warning).Shrink(0)
		ui.Text(c, i18n.T("t_term_alert_badge_short")).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(p.Warning).SingleLine()
	})
}
