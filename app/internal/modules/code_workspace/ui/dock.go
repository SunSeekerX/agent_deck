package ui

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

const dockStackStripH = float32(34)

func (m *Module) nextDockStackID() string {
	m.codeWS.DockStackSeq++
	return fmt.Sprintf("dstack-%d", m.codeWS.DockStackSeq)
}

func (m *Module) findDockTopStack(stackID string) *dockTopStack {
	for _, st := range m.codeWS.DockTopStacks {
		if st != nil && st.ID == stackID {
			return st
		}
	}
	return nil
}

func (m *Module) ensureDefaultDockTopStack() *dockTopStack {
	if len(m.codeWS.DockTopStacks) == 0 {
		st := &dockTopStack{ID: m.nextDockStackID()}
		m.codeWS.DockTopStacks = []*dockTopStack{st}
		m.codeWS.DockFocusedStackID = st.ID
		return st
	}
	if st := m.findDockTopStack(m.codeWS.DockFocusedStackID); st != nil {
		return st
	}
	m.codeWS.DockFocusedStackID = m.codeWS.DockTopStacks[0].ID
	return m.codeWS.DockTopStacks[0]
}

func (m *Module) addDockTopStack() *dockTopStack {
	m.ensureDockSynced()
	if len(m.codeWS.DockTopStacks) >= 4 {
		return m.codeWS.DockTopStacks[len(m.codeWS.DockTopStacks)-1]
	}
	st := &dockTopStack{ID: m.nextDockStackID()}
	m.codeWS.DockTopStacks = append(m.codeWS.DockTopStacks, st)
	m.codeWS.DockFocusedStackID = st.ID
	m.codeWS.Data.Dock.TopMode = "stack"
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.dock.add_stack", "workspace", nil)
	return st
}

func (m *Module) removeEmptyDockTopStack(stackID string) {
	if len(m.codeWS.DockTopStacks) <= 1 {
		return
	}
	out := make([]*dockTopStack, 0, len(m.codeWS.DockTopStacks))
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		if st.ID == stackID && len(st.Order) == 0 {
			continue
		}
		out = append(out, st)
	}
	if len(out) == 0 {
		return
	}
	m.codeWS.DockTopStacks = out
	if m.findDockTopStack(m.codeWS.DockFocusedStackID) == nil {
		m.codeWS.DockFocusedStackID = out[0].ID
	}
}

func (m *Module) ensureDockSynced() {
	dk := &m.codeWS.Data.Dock
	if dk.TopMode != "stack" {
		dk.TopMode = "code"
	}
	if dk.TopSplitPercent < 25 || dk.TopSplitPercent > 78 {
		dk.TopSplitPercent = 52
	}
	if dk.MenuWidth < 180 || dk.MenuWidth > 320 {
		dk.MenuWidth = 228
	}
	if dk.TopDefault.Target == "" {
		dk.TopDefault.Target = "wsl"
	}
	if dk.TopDefault.AgentID == "" {
		dk.TopDefault.AgentID = "claude"
	}
	if dk.BottomDefault.Target == "" {
		dk.BottomDefault.Target = "win"
	}
	if dk.BottomDefault.AgentID == "" {
		dk.BottomDefault.AgentID = "shell"
	}
	if m.codeWS.DockPlacement == nil {
		m.codeWS.DockPlacement = map[string]string{}
	}
	if m.codeWS.DockBottomVisible == nil {
		m.codeWS.DockBottomVisible = map[string]bool{}
	}
	m.ensureDefaultDockTopStack()
	m.syncCardTabGroups()

	if m.isDemo() && !m.codeWS.DockDemoSeeded {
		m.codeWS.DockDemoSeeded = true
		firstStack := m.ensureDefaultDockTopStack()
		for _, s := range m.term.Sessions {
			if isSessionWSL(s) {
				m.assignDockSessionPlacement(s.ID, "top:"+firstStack.ID)
			} else {
				m.assignDockSessionPlacement(s.ID, "bottom")
			}
		}

		if os.Getenv("AGENT_DECK_DEMO_DOCK_STACKS") == "2" {
			secondStack := &dockTopStack{ID: m.nextDockStackID()}
			m.codeWS.DockTopStacks = append(m.codeWS.DockTopStacks, secondStack)
			m.launchWorkspaceTerminalWithSlot("codex", "codex --model gpt-5.3-codex", "[WSL] Codex · api-sync", "wsl", false, "top:"+secondStack.ID)
			m.launchWorkspaceTerminalWithSlot("gemini", "gemini -p 'verify diff & tests'", "[WSL] Gemini · verify-review", "wsl", false, "top:"+secondStack.ID)
			m.codeWS.DockFocusedStackID = firstStack.ID
		} else if len(firstStack.Order) < 3 {
			m.launchWorkspaceTerminalWithSlot("codex", "codex --model gpt-5.3-codex", "[WSL] Codex · api-sync", "wsl", false, "top:"+firstStack.ID)
		}

		if len(m.term.Sessions) < 6 {
			m.launchWorkspaceTerminalWithSlot("shell", "go test -v ./internal/modules/code_workspace/ui", "[Win] go test · agent_deck", "win", false, "bottom")
			m.launchWorkspaceTerminalWithSlot("shell", "pnpm dev", "[Win] pnpm dev · admin_ui", "win", false, "bottom")
		}
		if len(firstStack.Order) > 0 {
			activeIdx := len(firstStack.Order) - 1
			if rawIdx := strings.TrimSpace(os.Getenv("AGENT_DECK_DEMO_DOCK_ACTIVE_IDX")); rawIdx != "" {
				if parsed, err := strconv.Atoi(rawIdx); err == nil && parsed >= 0 && parsed < len(firstStack.Order) {
					activeIdx = parsed
				}
			}
			firstStack.ActiveID = firstStack.Order[activeIdx]
			if os.Getenv("AGENT_DECK_DEMO_CARD_TABS") == "1" {
				if hostSess := m.workspaceFindSessionByID(firstStack.ActiveID); hostSess != nil {
					m.launchCardSubTab(hostSess, "wsl", "gemini", "gemini -p 'verify diff & tests'", "[WSL] Gemini · verify")
					m.launchCardSubTab(hostSess, "win", "shell", "go test -v ./internal/modules/code_workspace/ui", "[Win] PS7 · go test")
				}
			}
		}
	}

	alive := make(map[string]*embeddedTermSession, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		alive[s.ID] = s
	}

	for id := range m.codeWS.DockPlacement {
		if _, ok := alive[id]; !ok {
			delete(m.codeWS.DockPlacement, id)
			delete(m.codeWS.DockBottomVisible, id)
		}
	}

	seenTop := map[string]bool{}
	secondaryTabs := map[string]bool{}
	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil {
			continue
		}
		hostSlot := m.codeWS.DockPlacement[hostID]
		if hostSlot != "top" && hostSlot != "bottom" {
			if hs := alive[hostID]; hs != nil && !isSessionWSL(hs) {
				hostSlot = "bottom"
			} else {
				hostSlot = "top"
			}
			m.codeWS.DockPlacement[hostID] = hostSlot
		}
		for _, id := range g.Tabs {
			if id != hostID && alive[id] != nil {
				secondaryTabs[id] = true
				seenTop[id] = true
				m.codeWS.DockPlacement[id] = hostSlot
				delete(m.codeWS.DockBottomVisible, id)
			}
		}
	}
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		nextOrder := make([]string, 0, len(st.Order))
		for _, id := range st.Order {
			if _, ok := alive[id]; ok && m.codeWS.DockPlacement[id] == "top" && !seenTop[id] {
				seenTop[id] = true
				nextOrder = append(nextOrder, id)
			}
		}
		st.Order = nextOrder
	}

	defStack := m.ensureDefaultDockTopStack()
	for _, s := range m.term.Sessions {
		if secondaryTabs[s.ID] {
			continue
		}
		slot, ok := m.codeWS.DockPlacement[s.ID]
		if !ok || (slot != "top" && slot != "bottom") {
			if isSessionWSL(s) {
				slot = "top"
			} else {
				slot = "bottom"
			}
			m.codeWS.DockPlacement[s.ID] = slot
		}
		if slot == "top" && !seenTop[s.ID] {
			seenTop[s.ID] = true
			defStack.Order = append(defStack.Order, s.ID)
			if defStack.ActiveID == "" {
				defStack.ActiveID = s.ID
			}
		}
		if slot == "bottom" {
			if _, exists := m.codeWS.DockBottomVisible[s.ID]; !exists {
				m.codeWS.DockBottomVisible[s.ID] = true
			}
			if m.codeWS.DockFocusedBottomID == "" {
				m.codeWS.DockFocusedBottomID = s.ID
			}
		}
	}

	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		valid := false
		for _, id := range st.Order {
			if id == st.ActiveID {
				valid = true
				break
			}
		}
		if !valid {
			if len(st.Order) > 0 {
				st.ActiveID = st.Order[len(st.Order)-1]
			} else {
				st.ActiveID = ""
			}
		}
	}

	if m.codeWS.DockFocusedBottomID != "" {
		if _, ok := alive[m.codeWS.DockFocusedBottomID]; !ok || m.codeWS.DockPlacement[m.codeWS.DockFocusedBottomID] != "bottom" {
			m.codeWS.DockFocusedBottomID = ""
		}
	}
}

func (m *Module) assignDockSessionPlacement(sessionID, slot string) {
	if sessionID == "" {
		return
	}
	if m.codeWS.DockPlacement == nil {
		m.codeWS.DockPlacement = map[string]string{}
	}
	if m.codeWS.DockBottomVisible == nil {
		m.codeWS.DockBottomVisible = map[string]bool{}
	}

	isTop := slot == "top" || strings.HasPrefix(slot, "top:")
	if isTop {
		targetStackID := ""
		if strings.HasPrefix(slot, "top:") {
			targetStackID = strings.TrimSpace(slot[4:])
		}
		st := m.findDockTopStack(targetStackID)
		if st == nil {
			st = m.ensureDefaultDockTopStack()
		}
		for _, other := range m.codeWS.DockTopStacks {
			if other == nil || other.ID == st.ID {
				continue
			}
			filtered := make([]string, 0, len(other.Order))
			for _, id := range other.Order {
				if id != sessionID {
					filtered = append(filtered, id)
				}
			}
			other.Order = filtered
			if other.ActiveID == sessionID {
				other.ActiveID = ""
			}
		}
		m.codeWS.DockPlacement[sessionID] = "top"
		delete(m.codeWS.DockBottomVisible, sessionID)
		exists := false
		for _, id := range st.Order {
			if id == sessionID {
				exists = true
				break
			}
		}
		if !exists {
			st.Order = append(st.Order, sessionID)
		}
		st.ActiveID = sessionID
		m.codeWS.DockFocusedStackID = st.ID
		m.codeWS.ActiveTermID = sessionID
		m.term.ActiveSessionID = sessionID
		if m.codeWS.DockFocusedBottomID == sessionID {
			m.codeWS.DockFocusedBottomID = ""
		}
		return
	}

	m.codeWS.DockPlacement[sessionID] = "bottom"
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		filtered := make([]string, 0, len(st.Order))
		for _, id := range st.Order {
			if id != sessionID {
				filtered = append(filtered, id)
			}
		}
		st.Order = filtered
		if st.ActiveID == sessionID {
			st.ActiveID = ""
		}
	}
	m.codeWS.DockBottomVisible[sessionID] = true
	m.codeWS.DockFocusedBottomID = sessionID
	m.codeWS.ActiveTermID = sessionID
	m.term.ActiveSessionID = sessionID
}

func (m *Module) selectDockTopSession(sessionID string) {
	if sessionID == "" {
		return
	}
	hostID := m.findCardHostForSession(sessionID)
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		for _, id := range st.Order {
			if id == hostID {
				st.ActiveID = hostID
				m.codeWS.DockFocusedStackID = st.ID
				actID := hostID
				var activeSess *embeddedTermSession
				if hs := m.workspaceFindSessionByID(hostID); hs != nil {
					activeSess = hs
					if _, _, activeSub := m.cardTabSessions(hs); activeSub != nil {
						actID = activeSub.ID
						activeSess = activeSub
					}
				}
				m.codeWS.ActiveTermID = actID
				m.term.ActiveSessionID = actID
				if activeSess != nil {
					m.markSessionSeen(activeSess)
					if ap := activeSess.activePane(); ap != nil {
						ap.ViewHandle.Focus()
					}
				}
				m.trackFeature(telemetry.CategorySwitch, "workspace.stack.select_layer", "workspace", map[string]string{"layout": "dock"})
				return
			}
		}
	}
}

func (m *Module) promoteDockTopSession(sessionID string) {
	m.selectDockTopSession(sessionID)
}

func (m *Module) cycleWorkspaceStackLayer(delta int) {
	if delta == 0 {
		return
	}
	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutDock:
		if m.codeWS.Data.Dock.TopMode != "stack" {
			return
		}
		st := m.ensureDefaultDockTopStack()
		n := len(st.Order)
		if n < 2 {
			return
		}
		cur := n - 1
		for i, id := range st.Order {
			if id == st.ActiveID {
				cur = i
				break
			}
		}
		next := (cur + delta%n + n) % n
		m.selectDockTopSession(st.Order[next])
	case codews.LayoutCanvas:
		cv := &m.codeWS.Data.Canvas
		buckets := map[string][]int{}
		bucketMaxZ := map[string]int{}
		var bucketKeys []string
		for i, w := range cv.Windows {
			if w.Kind != "term" || w.StackGroup == "" {
				continue
			}
			k := w.FolderID + "::" + w.StackGroup
			if _, ok := buckets[k]; !ok {
				bucketKeys = append(bucketKeys, k)
			}
			buckets[k] = append(buckets[k], i)
			if w.Z > bucketMaxZ[k] {
				bucketMaxZ[k] = w.Z
			}
		}
		targetKey := ""
		if m.codeWS.CanvasFocusedStack != "" && len(buckets[m.codeWS.CanvasFocusedStack]) >= 2 {
			targetKey = m.codeWS.CanvasFocusedStack
		}
		if targetKey == "" && m.codeWS.CanvasFocusedWinID != "" {
			for _, w := range cv.Windows {
				if w.ID == m.codeWS.CanvasFocusedWinID && w.Kind == "term" && w.StackGroup != "" {
					k := w.FolderID + "::" + w.StackGroup
					if len(buckets[k]) >= 2 {
						targetKey = k
					}
					break
				}
			}
		}
		if targetKey == "" {
			bestZ := -1
			for _, k := range bucketKeys {
				if len(buckets[k]) >= 2 && bucketMaxZ[k] >= bestZ {
					bestZ = bucketMaxZ[k]
					targetKey = k
				}
			}
		}
		group := buckets[targetKey]
		if len(group) < 2 {
			return
		}
		cur := 0
		bestZ := -1
		for pos, idx := range group {
			if cv.Windows[idx].Z >= bestZ {
				bestZ = cv.Windows[idx].Z
				cur = pos
			}
		}
		next := (cur + delta%len(group) + len(group)) % len(group)
		m.promoteCanvasStackCard(cv.Windows[group[next]].ID)
	}
}

func (m *Module) launchDockPresetTerminal(slot string) *embeddedTermSession {
	m.ensureDockSynced()
	dk := &m.codeWS.Data.Dock
	isTop := slot == "top" || strings.HasPrefix(slot, "top:")
	preset := dk.BottomDefault
	if isTop {
		preset = dk.TopDefault
		dk.TopMode = "stack"
	}
	agentID := strings.TrimSpace(preset.AgentID)
	if agentID == "" {
		agentID = "shell"
	}
	target := strings.TrimSpace(preset.Target)
	if target == "" {
		target = "win"
	}
	m.trackFeature(telemetry.CategoryLaunch, "workspace.dock.launch_preset", "workspace", map[string]string{
		"slot":  slot,
		"agent": agentID,
	})
	return m.launchWorkspaceTerminalWithSlot(agentID, "", "", target, false, slot)
}

func (m *Module) launchDockTempTerminal(slot, target, agentID string) *embeddedTermSession {
	m.ensureDockSynced()
	if slot == "top" || strings.HasPrefix(slot, "top:") {
		m.codeWS.Data.Dock.TopMode = "stack"
	}
	if strings.TrimSpace(agentID) == "" {
		agentID = "shell"
	}
	m.trackFeature(telemetry.CategoryLaunch, "workspace.dock.launch_preset", "workspace", map[string]string{
		"slot":  slot,
		"agent": agentID,
		"temp":  "1",
	})
	return m.launchWorkspaceTerminalWithSlot(agentID, "", "", target, false, slot)
}

func (m *Module) dockPresetSummary(preset codews.TerminalLaunchPreset) string {
	envLabel := "Win"
	lowTarget := strings.ToLower(strings.TrimSpace(preset.Target))
	if lowTarget == "wsl" || strings.HasPrefix(lowTarget, "wsl:") {
		distro := ""
		if strings.HasPrefix(lowTarget, "wsl:") {
			distro = strings.TrimSpace(preset.Target[4:])
		}
		if distro == "" {
			if wslProfs := m.workspaceAvailableWSLProfiles(); len(wslProfs) > 0 {
				distro = wslProfs[0].Distro
			}
		}
		if distro != "" {
			envLabel = "WSL " + distro
		} else {
			envLabel = "WSL"
		}
	}

	toolLabel := i18n.T("t_codews_dock_tool_shell")
	if preset.AgentID != "" && preset.AgentID != "shell" {
		if ap := termkit.FindAgentPreset(preset.AgentID); ap.ShortLabel != "" {
			toolLabel = ap.ShortLabel
		} else {
			toolLabel = preset.AgentID
		}
	}
	return envLabel + " · " + toolLabel
}

func (m *Module) renderDockPresetPickerButton(c *ui.Context, p uikit.Palette, key string, preset *codews.TerminalLaunchPreset, fullWidth bool) {
	wslProfs := m.workspaceAvailableWSLProfiles()
	label := i18n.Tf("t_codews_dock_default_fmt", i18n.Args{"preset": m.dockPresetSummary(*preset)})

	btn := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 8).Radius(6).
		AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(label)
	if fullWidth {
		btn.FillWidth()
	} else {
		btn.Shrink(0)
	}
	if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Canvas).Border(1, p.Border)
	}
	btn.Children(func() {
		ui.Icon(c, uikit.IconSliders).Size(11, 11).TextColor(p.Accent).Shrink(0)
		if fullWidth {
			ui.Text(c, label).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
		} else {
			ui.Text(c, label).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
		}
		ui.Icon(c, uikit.IconChevronDown).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
	})

	btn.Menu(func(menu *ui.Menu) {
		curTarget := strings.ToLower(strings.TrimSpace(preset.Target))
		isWinSel := curTarget == "" || curTarget == "win"
		if menu.Item(i18n.T("t_codews_dock_env_win")).Checked(isWinSel).Chosen() {
			preset.Target = "win"
			m.saveCodeWorkspaceAsync()
		}
		for _, wp := range wslProfs {
			wpCopy := wp
			tVal := "wsl:" + wpCopy.Distro
			isSel := curTarget == strings.ToLower(tVal) || (curTarget == "wsl" && wpCopy.Distro == wslProfs[0].Distro)
			if menu.Item("WSL · " + wpCopy.Distro).Checked(isSel).Chosen() {
				preset.Target = tVal
				m.saveCodeWorkspaceAsync()
			}
		}
		menu.Separator()
		curAgent := strings.ToLower(strings.TrimSpace(preset.AgentID))
		if menu.Item(i18n.T("t_codews_dock_tool_shell")).Checked(curAgent == "" || curAgent == "shell").Chosen() {
			preset.AgentID = "shell"
			m.saveCodeWorkspaceAsync()
		}
		for _, ap := range termkit.BuiltinAgentPresets() {
			apCopy := ap
			if menu.Item(apCopy.ShortLabel).Checked(curAgent == strings.ToLower(apCopy.ID)).Chosen() {
				preset.AgentID = apCopy.ID
				m.saveCodeWorkspaceAsync()
			}
		}
	})
}

func (m *Module) renderDockTempLaunchButton(c *ui.Context, p uikit.Palette, key, slot, label string) {
	if label == "" {
		label = i18n.T("t_codews_dock_temp_launch")
	}

	btn := ui.ButtonBase(c.Key(key)).Height(23).Padding(0, 8).Radius(6).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Canvas).Border(1, p.Border)
	}
	btn.Children(func() {
		ui.Icon(c, uikit.IconBolt).Size(10.5, 10.5).TextColor(p.Cyan).Shrink(0)
		ui.Text(c, label).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
		ui.Icon(c, uikit.IconChevronDown).Size(9, 9).TextColor(p.TextMuted).Shrink(0)
	})

	btn.Menu(func(menu *ui.Menu) {
		m.buildTerminalEnvAgentMenu(menu, func(target, agentID string) {
			m.launchDockTempTerminal(slot, target, agentID)
		})
	})
}

func (m *Module) dockStackSessions(st *dockTopStack) []*embeddedTermSession {
	if st == nil {
		return nil
	}
	out := make([]*embeddedTermSession, 0, len(st.Order))
	for _, id := range st.Order {
		if s := m.workspaceFindSessionByID(id); s != nil && m.codeWS.DockPlacement[id] == "top" {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) dockTopSessions() []*embeddedTermSession {
	var out []*embeddedTermSession
	for _, st := range m.codeWS.DockTopStacks {
		out = append(out, m.dockStackSessions(st)...)
	}
	return out
}

func (m *Module) dockBottomSessions() []*embeddedTermSession {
	out := make([]*embeddedTermSession, 0, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		if m.codeWS.DockPlacement[s.ID] == "bottom" && !m.isCardSecondaryTab(s.ID) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) renderWorkspaceDockLayout(c *ui.Context, p uikit.Palette) {
	m.ensureDockSynced()
	dk := &m.codeWS.Data.Dock

	sp := ui.SplitVerticalPercent(
		c.Key("cws-dock-vsplit"),
		&dk.TopSplitPercent,
		func() { m.renderDockTopArea(c, p) },
		func() { m.renderDockBottomArea(c, p) },
	).SplitLimits(ui.SplitLimits{FirstMin: 210, SecondMin: 180}).SplitReset(54).Grow(1).MinWidth(0).MinHeight(0)
	if sp.Changed() {
		m.saveCodeWorkspaceAsync()
	}
}

func (m *Module) renderDockTopArea(c *ui.Context, p uikit.Palette) {
	dk := &m.codeWS.Data.Dock
	allTop := m.dockTopSessions()

	topAlertCount := 0
	for _, s := range allTop {
		if m.cardHasExplicitAlert(s) {
			topAlertCount++
		}
	}

	ui.Column(c.Key("cws-dock-top")).Fill().MinWidth(0).MinHeight(0).Background(p.Canvas).Children(func() {
		ui.Row(c).Unselectable().Padding(5, 10).Gap(6).AlignItems(ui.Center).Wrap().
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			codeLbl := i18n.T("t_codews_dock_top_code")
			if tab := m.activeCodeTab(); tab != nil {
				codeLbl = codeLbl + " · " + tab.Name
			}
			if uikit.RenderToggleChip(c, p, "dock-top-mode-code", codeLbl, dk.TopMode == "code") {
				dk.TopMode = "code"
				m.saveCodeWorkspaceAsync()
			}

			stackLbl := i18n.Tf("t_codews_dock_top_stack", i18n.Args{"count": len(allTop)})
			stackBtn := ui.ButtonBase(c.Key("dock-top-mode-stack")).Height(24).Padding(0, 9).Radius(6).
				AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(stackLbl).Shrink(0)
			if dk.TopMode == "stack" {
				stackBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
			} else if stackBtn.Hovered() {
				stackBtn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
			} else if topAlertCount > 0 {
				stackBtn.Background(p.Canvas).Border(1, p.Warning.Alpha(0.5))
			} else {
				stackBtn.Background(p.Canvas).Border(1, p.Border)
			}
			stackBtn.Children(func() {
				if topAlertCount > 0 && dk.TopMode != "stack" {
					ui.Icon(c, uikit.IconBell).Size(11.5, 11.5).TextColor(p.Warning).Shrink(0)
				} else {
					ui.Icon(c, uikit.IconLayers).Size(12, 12).TextColor(p.Accent).Shrink(0)
				}
				fg := p.Text
				if dk.TopMode == "stack" {
					fg = p.Accent
				}
				ui.Text(c, stackLbl).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
				if topAlertCount > 0 && dk.TopMode != "stack" {
					uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, fmt.Sprintf("%d", topAlertCount))
				}
			})
			if stackBtn.Clicked() {
				dk.TopMode = "stack"
				m.saveCodeWorkspaceAsync()
			}

			if dk.TopMode == "stack" {
				m.renderStackStyleSwitcher(c, p, "dock-top")
				if len(m.codeWS.DockTopStacks) < 4 {
					if uikit.RenderPillButton(c, p, "dock-add-stack", uikit.IconSplitH, i18n.T("t_codews_dock_add_stack"), false) {
						m.addDockTopStack()
					}
				}
			}

			ui.Spacer(c)

			m.renderDockPresetPickerButton(c, p, "dock-top-preset", &dk.TopDefault, false)
			if uikit.RenderPrimaryAction(c, p, "dock-top-launch", uikit.IconPlus, i18n.T("t_codews_dock_launch_top")) {
				m.launchDockPresetTerminal("top")
			}
			m.renderDockTempLaunchButton(c, p, "dock-top-temp-launch", "top", "")
		})

		if dk.TopMode == "code" {
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				m.renderCodeWorkspaceEditorPane(c, p)
			})
			return
		}

		var closeTabID, closeLayerHostID, removeStackID string
		multiStack := len(m.codeWS.DockTopStacks) > 1
		ui.Row(c.Key("dock-top-stacks-row")).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			for sIdx, st := range m.codeWS.DockTopStacks {
				if st == nil {
					continue
				}
				if sIdx > 0 {
					ui.Box(c).Width(1).FillHeight().Background(p.Divider).Shrink(0)
				}
				tID, lID, rID := m.renderDockSingleTopStack(c, p, st, sIdx+1, multiStack)
				if tID != "" {
					closeTabID = tID
				}
				if lID != "" {
					closeLayerHostID = lID
				}
				if rID != "" {
					removeStackID = rID
				}
			}
		})

		if closeTabID != "" {
			m.closeTerminalSession(closeTabID)
			m.syncCardTabGroups()
		} else if closeLayerHostID != "" {
			m.closeCardGroupSessions(closeLayerHostID)
		}
		if removeStackID != "" {
			m.removeEmptyDockTopStack(removeStackID)
		}
	})
}

func (m *Module) renderDockSingleTopStack(c *ui.Context, p uikit.Palette, st *dockTopStack, stackNum int, multiStack bool) (closeTabID, closeLayerHostID, removeStackID string) {
	dk := &m.codeWS.Data.Dock
	list := m.dockStackSessions(st)
	isFocusedStack := m.codeWS.DockFocusedStackID == st.ID
	slotKey := "top:" + st.ID

	stackCol := ui.Column(c.Key("dock-stcol-" + st.ID)).Grow(1).MinWidth(0).FillHeight().Background(p.Canvas)
	if stackCol.Pressed() && !isFocusedStack {
		m.codeWS.DockFocusedStackID = st.ID
	}

	stackCol.Children(func() {
		if multiStack {
			lineCol := ui.Transparent
			if isFocusedStack {
				lineCol = p.Accent
			}
			ui.Box(c).FillWidth().Height(2).Background(lineCol).Shrink(0)
		}

		ui.Row(c.Key("dock-stbar-"+st.ID)).Unselectable().Height(34).Shrink(0).Padding(0, 10).Gap(5).AlignItems(ui.Center).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			if multiStack {
				uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent,
					i18n.Tf("t_codews_dock_stack_group_label", i18n.Args{"num": stackNum}))
			}

			ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Height(26).Gap(4).AlignItems(ui.Center).Children(func() {
					if len(list) == 0 {
						ui.Text(c, i18n.T("t_codews_dock_stack_bar_empty")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
					}
					for pos, s := range list {
						sCopy := s
						tabs, _, dispSess := m.cardTabSessions(sCopy)
						if dispSess == nil {
							dispSess = sCopy
						}
						hasAlert := m.cardHasExplicitAlert(sCopy)
						isCur := sCopy.ID == st.ActiveID
						isPrimaryActive := isCur && (!multiStack || isFocusedStack)
						pill := ui.ButtonBase(c.Key("dock-lpill-"+st.ID+"-"+sCopy.ID)).Height(24).Padding(0, 9).Radius(6).
							AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(dispSess.displayTitle()).Shrink(0)
						if isPrimaryActive {
							pill.Background(p.Accent).Border(1, p.Accent).Shadow(0, 2, 6, 0, p.Accent.Alpha(0.28))
						} else if isCur {
							pill.Background(p.AccentSoft).Border(1.2, p.Accent)
						} else if pill.Hovered() {
							pill.Background(p.CardHover).Border(1, p.BorderStrong)
						} else if hasAlert {
							pill.Background(p.Card).Border(1, p.Warning.Alpha(0.52))
						} else {
							pill.Background(p.Canvas.Alpha(0.65)).Border(1, p.Border.Alpha(0.65))
						}
						pill.Children(func() {
							if hasAlert && !isCur {
								ui.Icon(c, uikit.IconBell).Size(10, 10).TextColor(p.Warning).Shrink(0)
							} else {
								dotCol := m.workspaceTerminalStatusDot(p, dispSess)
								if isPrimaryActive {
									dotCol = p.AccentText
									if !dispSess.hasRunningPane() {
										dotCol = p.AccentText.Alpha(0.55)
									}
								}
								ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
							}
							numCol := p.TextMuted
							fg := p.TextSecondary
							fw := 500
							if isPrimaryActive {
								numCol = p.AccentText.Alpha(0.85)
								fg = p.AccentText
								fw = 700
							} else if isCur {
								numCol = p.Accent
								fg = p.Accent
								fw = 700
							} else if hasAlert {
								numCol = p.Warning
								fg = p.Text
								fw = 600
							}
							ui.Text(c, fmt.Sprintf("#%d", pos+1)).FontSize(p.FS(10)).FontWeight(p.FW(700)).FontFeatures("tnum").
								TextColor(numCol).SingleLine()
							ui.Text(c, dispSess.displayTitle()).FontSize(p.FS(10.5)).FontWeight(p.FW(fw)).TextColor(fg).MaxWidth(155).SingleLine()
							if len(tabs) > 1 {
								if isPrimaryActive {
									uikit.RenderTinyTag(c, p, p.AccentText.Alpha(0.22), p.AccentText, i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": len(tabs)}))
								} else {
									uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": len(tabs)}))
								}
							}
						})
						if pill.Clicked() {
							m.selectDockTopSession(sCopy.ID)
						}
					}
				})
			})

			if uikit.RenderPillButton(c, p, "dock-st-add-"+st.ID, uikit.IconPlus, i18n.T("t_codews_dock_stack_new_term"), false) {
				m.launchDockPresetTerminal(slotKey)
			}
			m.renderDockTempLaunchButton(c, p, "dock-st-agent-"+st.ID, slotKey, i18n.T("t_codews_dock_stack_pick_agent"))
			if multiStack && len(list) == 0 {
				if uikit.RenderPillButton(c, p, "dock-st-rm-"+st.ID, uikit.IconClose, i18n.T("t_codews_dock_remove_empty_stack"), false) {
					removeStackID = st.ID
				}
			}
		})

		if len(list) == 0 {
			ui.Column(c).Grow(1).Center().Gap(10).Padding(16).Children(func() {
				ui.Icon(c, uikit.IconLayers).Size(24, 24).TextColor(p.Accent)
				ui.Text(c, i18n.T("t_codews_dock_top_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.Tf("t_codews_dock_top_empty_desc", i18n.Args{"preset": m.dockPresetSummary(dk.TopDefault)})).
					FontSize(p.FS(11.5)).TextColor(p.TextSecondary).TextAlign(ui.Center)
				ui.Row(c).Gap(8).Children(func() {
					if uikit.RenderPrimaryAction(c, p, "dock-st-empty-go-"+st.ID, uikit.IconSparkle, i18n.T("t_codews_dock_launch_top")) {
						m.launchDockPresetTerminal(slotKey)
					}
					m.renderDockTempLaunchButton(c, p, "dock-st-empty-pick-"+st.ID, slotKey, i18n.T("t_codews_dock_stack_pick_agent"))
				})
			})
			return
		}

		activeIdx := len(list) - 1
		for idx, s := range list {
			if s.ID == st.ActiveID {
				activeIdx = idx
				break
			}
		}
		front := list[activeIdx]
		style := m.effectiveStackStyle()

		renderFrontCardContent := func(container ui.Element, radius float32) {
			_, _, activeSub := m.cardTabSessions(front)
			if activeSub == nil {
				activeSub = front
			}
			borderCol := p.AccentBorder
			topAccentCol := p.Accent
			if multiStack && !isFocusedStack {
				borderCol = p.BorderStrong
				topAccentCol = p.Accent.Alpha(0.35)
			}
			container.Radius(radius).Background(p.Canvas).Border(1.4, borderCol).Clip().Children(func() {
				ui.Box(c).FillWidth().Height(2).Background(topAccentCol).Shrink(0)
				ui.Row(c).Unselectable().Height(33).Shrink(0).Padding(0, 10).Gap(5).AlignItems(ui.Center).
					Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
					ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, activeSub)).Shrink(0)
					uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("#%d", activeIdx+1))
					if len(list) > 1 {
						uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary,
							i18n.Tf("t_codews_canvas_stack_badge", i18n.Args{"count": len(list)}))
					}
					if tid := m.renderCardHeaderTabArea(c, p, "dock-front-"+st.ID, front); tid != "" {
						closeTabID = tid
					}
				})

				ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
					if activeSub.Root != nil {
						m.renderTerminalSplitNode(c, p, activeSub, activeSub.Root)
					}
				})
			})
		}

		switch style {
		case codews.StackStyleCascade:
			casBox := ui.Box(c.Key("dock-cas-box-"+st.ID)).Grow(1).MinWidth(0).MinHeight(0).Margin(8, 10, 8, 10)
			cb := casBox.Bounds()
			if cb.W > 120 {
				m.codeWS.DockCascadeW = cb.W
			}
			if cb.H > 120 {
				m.codeWS.DockCascadeH = cb.H
			}
			boxW := m.codeWS.DockCascadeW
			boxH := m.codeWS.DockCascadeH
			if boxW < 120 {
				boxW = 900
			}
			if boxH < 120 {
				boxH = 380
			}
			visStart, visEnd := stackCascadeVisibleWindow(len(list), activeIdx, stackCascadeMaxDock)
			visCnt := len(list)
			stepX := stackCascadeStepX
			stepY := stackCascadeStepY
			if visCnt > 1 {
				occ := float32(visCnt - 1)
				const minActiveH = float32(160)
				const minActiveW = float32(260)
				maxAvailY := max(float32(0), boxH-minActiveH)
				maxAvailX := max(float32(0), boxW-minActiveW)
				if occ*stepY > maxAvailY {
					stepY = maxAvailY / occ
				}
				if occ*stepX > maxAvailX {
					stepX = maxAvailX / occ
				}
			}
			casBox.Children(func() {
				for pos := visStart; pos < visEnd; pos++ {
					sCopy := list[pos]
					relPos := pos
					left := float32(relPos) * stepX
					top := float32(relPos) * stepY
					right := float32(visCnt-1-relPos) * stepX
					bottom := float32(visCnt-1-relPos) * stepY

					if pos == activeIdx {
						frontBox := ui.Column(c.Key("dock-top-front-"+sCopy.ID)).Absolute().
							Left(left).Top(top).Right(right).Bottom(bottom).
							Shadow(0, 10, 28, 0, p.ShadowCard).ZIndex(100)
						renderFrontCardContent(frontBox, 10)
						continue
					}

					titleAtBottom := pos > activeIdx
					z := 10 + pos - visStart
					if pos > activeIdx {
						z = 90 - (pos - activeIdx)
					}
					shell := ui.ButtonBase(c.Key("dock-cas-" + sCopy.ID)).Absolute().
						Left(left).Top(top).Right(right).Bottom(bottom).ZIndex(z)
					clicked, closed := m.renderStackCascadeOccludedContent(c, p, "dock-cas-"+sCopy.ID, sCopy, pos+1, titleAtBottom, shell)
					if closed {
						closeLayerHostID = sCopy.ID
					} else if clicked {
						m.selectDockTopSession(sCopy.ID)
					}
				}
			})

		case codews.StackStyleSpine:
			ui.Row(c.Key("dock-sp-row-"+st.ID)).Grow(1).MinWidth(0).MinHeight(0).Padding(6, 10, 6, 10).
				Gap(stackSpineGap).AlignItems(ui.Stretch).Children(func() {
				for pos, s := range list {
					sCopy := s
					if pos == activeIdx {
						frontCol := ui.Column(c.Key("dock-top-front-" + sCopy.ID)).Grow(1).MinWidth(0).FillHeight()
						renderFrontCardContent(frontCol, 8)
						continue
					}
					clicked, closed := m.renderStackSpineStrip(c, p, "dock-sp-"+sCopy.ID, sCopy, pos+1, true)
					if closed {
						closeLayerHostID = sCopy.ID
					} else if clicked {
						m.selectDockTopSession(sCopy.ID)
					}
				}
			})

		default:
			ui.Column(c.Key("dock-vt-col-"+st.ID)).Grow(1).MinWidth(0).MinHeight(0).Padding(6, 10, 6, 10).Gap(2).Children(func() {
				for pos, s := range list {
					sCopy := s
					if pos == activeIdx {
						frontCol := ui.Column(c.Key("dock-top-front-" + sCopy.ID)).Grow(1).MinWidth(0).MinHeight(0)
						renderFrontCardContent(frontCol, 8)
						continue
					}
					tabs, _, dispSess := m.cardTabSessions(sCopy)
					if dispSess == nil {
						dispSess = sCopy
					}
					hasAlert := m.cardHasExplicitAlert(sCopy)
					bg := p.SurfaceSub
					borderCol := p.BorderStrong
					if hasAlert {
						borderCol = p.Warning.Alpha(0.52)
					}
					strip := ui.ButtonBase(c.Key("dock-strip-"+sCopy.ID)).FillWidth().Height(dockStackStripH).Shrink(0).
						Padding(0, 10).Radius(8).Background(bg).Border(1, borderCol).
						AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(dispSess.displayTitle())
					if strip.Hovered() {
						strip.Background(p.CardHover).Border(1, p.AccentBorder)
					}
					actionHit := false
					strip.Children(func() {
						ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, dispSess)).Shrink(0)
						ui.Text(c, fmt.Sprintf("#%d", pos+1)).FontSize(p.FS(10)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
						if isSessionWSL(dispSess) {
							uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, "WSL")
						} else {
							uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, "Win")
						}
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
						cls := ui.ButtonBase(c.Key("dock-strip-cls-"+sCopy.ID)).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
						if cls.Hovered() {
							cls.Background(p.DangerSoft)
						}
						cls.Children(func() {
							ui.Icon(c, uikit.IconClose).Size(9.5, 9.5).TextColor(p.TextMuted)
						})
						if cls.Clicked() {
							actionHit = true
							closeLayerHostID = sCopy.ID
						}
					})
					if strip.Clicked() && !actionHit {
						m.selectDockTopSession(sCopy.ID)
					}
				}
			})
		}
	})
	return closeTabID, closeLayerHostID, removeStackID
}

func (m *Module) renderDockBottomArea(c *ui.Context, p uikit.Palette) {
	dk := &m.codeWS.Data.Dock
	bottomList := m.dockBottomSessions()
	topList := m.dockTopSessions()

	visibleList := make([]*embeddedTermSession, 0, len(bottomList))
	for _, s := range bottomList {
		if m.codeWS.DockBottomVisible[s.ID] {
			visibleList = append(visibleList, s)
		}
	}

	var closeTabID, closeGroupID, soloID string

	ui.Row(c.Key("cws-dock-bottom")).Fill().MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Background(p.Canvas).Children(func() {
		ui.Column(c.Key("cws-dock-left-menu")).Width(dk.MenuWidth).Shrink(0).FillHeight().Background(p.Rail).Children(func() {
			ui.Row(c).Unselectable().Height(34).Shrink(0).Padding(0, 8).Gap(5).AlignItems(ui.Center).
				Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
				ui.Icon(c, uikit.IconTerminal).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_codews_dock_bottom_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
				ui.Text(c, fmt.Sprintf("%d/%d", len(visibleList), len(bottomList))).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).Grow(1).SingleLine()
				if uikit.RenderPrimaryAction(c, p, "dock-btm-launch", uikit.IconPlus, i18n.T("t_codews_dock_launch_short")) {
					m.launchDockPresetTerminal("bottom")
				}
			})

			ui.Column(c).Unselectable().Padding(6, 8).Gap(5).Background(p.SurfaceSub).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				m.renderDockPresetPickerButton(c, p, "dock-btm-preset", &dk.BottomDefault, true)
				ui.Row(c).Gap(5).Wrap().Children(func() {
					m.renderDockTempLaunchButton(c, p, "dock-btm-temp-launch", "bottom", "")
					if len(bottomList) > 1 {
						if uikit.RenderPillButton(c, p, "dock-btm-show-all", uikit.IconGrid, i18n.T("t_codews_dock_show_all"), len(visibleList) == len(bottomList)) {
							for _, s := range bottomList {
								m.codeWS.DockBottomVisible[s.ID] = true
							}
						}
						if uikit.RenderPillButton(c, p, "dock-btm-solo", uikit.IconFocus, i18n.T("t_codews_dock_solo_current"), len(visibleList) == 1) {
							targetID := m.codeWS.DockFocusedBottomID
							if targetID == "" && len(bottomList) > 0 {
								targetID = bottomList[0].ID
							}
							for _, s := range bottomList {
								m.codeWS.DockBottomVisible[s.ID] = (s.ID == targetID)
							}
						}
					}
				})
			})

			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(6).Gap(4).Children(func() {
					if len(bottomList) == 0 {
						ui.Column(c).Padding(12, 6).Gap(4).Children(func() {
							ui.Text(c, i18n.T("t_codews_dock_bottom_empty_menu")).FontSize(p.FS(11)).TextColor(p.TextMuted)
						})
					}
					for _, s := range bottomList {
						sCopy := s
						tabs, _, dispSess := m.cardTabSessions(sCopy)
						if dispSess == nil {
							dispSess = sCopy
						}
						hasAlert := m.cardHasExplicitAlert(sCopy)
						checked := m.codeWS.DockBottomVisible[sCopy.ID]
						focused := m.codeWS.DockFocusedBottomID == sCopy.ID

						row := ui.Row(c.Key("dock-mrow-"+sCopy.ID)).FillWidth().Height(30).Padding(0, 6).Gap(5).
							Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if focused {
							row.Background(p.AccentSoft).Border(1.2, p.Accent)
						} else if row.Hovered() {
							row.Background(p.CardHover).Border(1, p.BorderStrong)
						} else if hasAlert {
							row.Background(p.Card).Border(1, p.Warning.Alpha(0.48))
						} else {
							row.Background(p.Canvas).Border(1, p.Border.Alpha(0.5))
						}

						cbHit := false
						row.Children(func() {
							cb := ui.ButtonBase(c.Key("dock-mcb-"+sCopy.ID)).Size(16, 16).Radius(4).Center().
								Cursor(ui.CursorPointer).Shrink(0).Label(dispSess.displayTitle())
							if checked {
								cb.Background(p.Accent).Border(1, p.Accent)
							} else {
								cb.Background(p.Card).Border(1.2, p.BorderStrong)
							}
							cb.Children(func() {
								if checked {
									ui.Icon(c, uikit.IconCheck).Size(10, 10).TextColor(p.AccentText)
								}
							})
							if cb.Clicked() {
								cbHit = true
								m.codeWS.DockBottomVisible[sCopy.ID] = !checked
								if !checked {
									m.codeWS.DockFocusedBottomID = sCopy.ID
								}
							}

							ui.Box(c).Size(6, 6).Radius(99).Background(m.workspaceTerminalStatusDot(p, dispSess)).Shrink(0)
							if isSessionWSL(dispSess) {
								uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, "WSL")
							} else {
								uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, "Win")
							}
							ui.Text(c, dispSess.displayTitle()).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
							if len(tabs) > 1 {
								uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": len(tabs)}))
							}
							if hasAlert && !focused {
								ui.Icon(c, uikit.IconBell).Size(10, 10).TextColor(p.Warning).Shrink(0)
							}
						})
						if row.Clicked() && !cbHit {
							m.codeWS.DockFocusedBottomID = sCopy.ID
							m.codeWS.DockBottomVisible[sCopy.ID] = true
							m.codeWS.ActiveTermID = dispSess.ID
							m.selectTerminalSession(dispSess.ID)
						}
						row.ContextMenu(func(menu *ui.Menu) {
							if menu.Item(i18n.T("t_codews_dock_solo_this")).Chosen() {
								soloID = sCopy.ID
							}
							menu.Separator()
							if menu.Item(i18n.T("t_common_close")).Chosen() {
								closeGroupID = sCopy.ID
							}
						})
					}
				})
			})

			if len(topList) > 0 {
				ui.Row(c).Unselectable().Height(28).Shrink(0).Padding(0, 8).AlignItems(ui.Center).
					Background(p.StatusBar).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Children(func() {
					if uikit.RenderPillButton(c, p, "dock-jump-top-stack", uikit.IconArrowUp,
						i18n.Tf("t_codews_dock_top_stack", i18n.Args{"count": len(topList)}), dk.TopMode == "stack") {
						dk.TopMode = "stack"
						m.saveCodeWorkspaceAsync()
					}
				})
			}
		})

		ui.Box(c).Width(1).FillHeight().Background(p.Divider).Shrink(0)

		if len(visibleList) == 0 {
			ui.Column(c).Grow(1).MinWidth(0).Center().Gap(10).Padding(20).Children(func() {
				ui.Icon(c, uikit.IconTerminal).Size(26, 26).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_codews_dock_bottom_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.Tf("t_codews_dock_bottom_empty_desc", i18n.Args{"preset": m.dockPresetSummary(dk.BottomDefault)})).
					FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				ui.Row(c).Gap(8).Children(func() {
					if uikit.RenderPrimaryAction(c, p, "dock-btm-empty-launch", uikit.IconPlus, i18n.T("t_codews_dock_launch_bottom")) {
						m.launchDockPresetTerminal("bottom")
					}
					if len(bottomList) > 0 {
						if uikit.RenderPillButton(c, p, "dock-btm-empty-all", uikit.IconGrid, i18n.T("t_codews_dock_show_all"), false) {
							for _, s := range bottomList {
								m.codeWS.DockBottomVisible[s.ID] = true
							}
						}
					}
				})
			})
		} else {
			ui.Row(c.Key("cws-dock-btm-horiz")).Grow(1).MinWidth(0).FillHeight().AlignItems(ui.Stretch).Children(func() {
				for idx, s := range visibleList {
					sCopy := s
					tabs, _, activeSub := m.cardTabSessions(sCopy)
					if activeSub == nil {
						activeSub = sCopy
					}
					hasAlert := m.cardHasExplicitAlert(sCopy)
					if idx > 0 {
						ui.Box(c).Width(1).FillHeight().Background(p.Divider).Shrink(0)
					}
					focused := m.codeWS.DockFocusedBottomID == sCopy.ID
					paneCol := ui.Column(c.Key("dock-btm-pane-" + sCopy.ID)).Grow(1).MinWidth(0).FillHeight().Background(p.Canvas).Clip()
					if paneCol.Pressed() {
						if !focused {
							m.codeWS.DockFocusedBottomID = sCopy.ID
							m.codeWS.ActiveTermID = activeSub.ID
							m.term.ActiveSessionID = activeSub.ID
						}
						m.markSessionSeen(activeSub)
					}
					paneCol.Children(func() {
						topLineCol := ui.Transparent
						if focused {
							topLineCol = p.Accent
						} else if hasAlert {
							topLineCol = p.Warning.Alpha(0.75)
						}
						ui.Box(c).FillWidth().Height(2).Background(topLineCol).Shrink(0)

						headBg := p.Card
						hdrH := float32(28)
						if len(tabs) > 1 {
							hdrH = 32
						}
						ui.Row(c).Unselectable().Height(hdrH).Shrink(0).Padding(0, 7).Gap(5).AlignItems(ui.Center).
							Background(headBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
							ui.Box(c).Size(6, 6).Radius(99).Background(m.workspaceTerminalStatusDot(p, activeSub)).Shrink(0)
							if len(tabs) > 1 {
								if tid := m.renderCardHeaderTabArea(c, p, "dock-btm-"+sCopy.ID, sCopy); tid != "" {
									closeTabID = tid
								}
								if len(visibleList) > 1 {
									if uikit.RenderPillButton(c, p, "dock-p-hide-"+sCopy.ID, uikit.IconEye, i18n.T("t_codews_dock_hide_pane"), false) {
										m.codeWS.DockBottomVisible[sCopy.ID] = false
									}
								}
							} else {
								if isSessionWSL(activeSub) {
									uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, "WSL")
								} else {
									uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, "Win")
								}
								ui.Text(c, activeSub.displayTitle()).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
								if hasAlert && !focused {
									m.renderGentleAlertTag(c, p)
								}

								if len(visibleList) > 1 {
									if uikit.RenderPillButton(c, p, "dock-p-hide-"+sCopy.ID, uikit.IconEye, i18n.T("t_codews_dock_hide_pane"), false) {
										m.codeWS.DockBottomVisible[sCopy.ID] = false
									}
								}
								cls := ui.ButtonBase(c.Key("dock-p-cls-"+sCopy.ID)).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
								if cls.Hovered() {
									cls.Background(p.DangerSoft)
								}
								cls.Children(func() {
									ui.Icon(c, uikit.IconClose).Size(9.5, 9.5).TextColor(p.TextMuted)
								})
								if cls.Clicked() {
									closeTabID = activeSub.ID
								}
							}
						})

						ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
							if activeSub.Root != nil {
								m.renderTerminalSplitNode(c, p, activeSub, activeSub.Root)
							}
						})
					})
				}
			})
		}
	})

	if closeTabID != "" {
		m.closeTerminalSession(closeTabID)
		m.syncCardTabGroups()
	} else if closeGroupID != "" {
		m.closeCardGroupSessions(closeGroupID)
	} else if soloID != "" {
		for _, s := range bottomList {
			m.codeWS.DockBottomVisible[s.ID] = (s.ID == soloID)
		}
		m.codeWS.DockFocusedBottomID = soloID
	}
}
