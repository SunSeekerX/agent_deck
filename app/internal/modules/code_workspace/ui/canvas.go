package ui

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

var canvasZonePaletteOrder = []string{"blue", "emerald", "violet", "amber", "cyan"}

const (
	canvasBaseZoneW    = float32(1240)
	canvasBaseZoneH    = float32(560)
	canvasZoneGapX     = float32(84)
	canvasZoneGapY     = float32(84)
	canvasStackStripH  = float32(34)
	canvasTermDefaultW = float32(580)
	canvasTermDefaultH = float32(360)
	canvasCullMarginPx = float32(140)
	canvasSaveDebounce = 450 * time.Millisecond
)

func canvasZoneColors(p uikit.Palette, tag string) (accent ui.Color, soft ui.Color) {
	switch tag {
	case "emerald":
		return p.Success, p.SuccessSoft
	case "violet":
		return ui.Hex("#8B5CF6"), ui.Hex("#8B5CF6").Alpha(0.12)
	case "amber":
		return p.Warning, p.WarningSoft
	case "cyan":
		return p.Cyan, p.CyanSoft
	default:
		return p.Accent, p.AccentSoft
	}
}

func clampCanvasZoom(z float32) float32 {
	if z < 0.25 {
		return 0.25
	}
	if z > 1.50 {
		return 1.50
	}
	return z
}

func canvasDefaultStackGroupForSession(s *embeddedTermSession) string {
	if isSessionWSL(s) {
		return "wsl"
	}
	return "win"
}

func normalizeZoneStackMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "tiled") {
		return "tiled"
	}
	return "stacked"
}

func (m *Module) markCanvasDirty() {
	if !m.writable() || m.isDemo() {
		return
	}
	m.codeWS.CanvasDirty = true
	m.codeWS.CanvasSaveDue = time.Now().Add(canvasSaveDebounce)
}

func (m *Module) flushDebouncedCanvasSave() {
	if !m.codeWS.CanvasDirty || m.codeWS.CanvasSaveDue.IsZero() {
		return
	}
	if time.Now().Before(m.codeWS.CanvasSaveDue) {
		return
	}
	m.codeWS.CanvasDirty = false
	m.codeWS.CanvasSaveDue = time.Time{}
	m.saveCodeWorkspaceAsync()
}

func isCanvasWorldRectVisible(cv codews.SpatialCanvasState, vw, vh, wx, wy, ww, wh float32) bool {
	if vw < 80 || vh < 80 {
		return true
	}
	z := clampCanvasZoom(cv.Zoom)
	sx := cv.CamX + wx*z
	sy := cv.CamY + wy*z
	sw := ww * z
	sh := wh * z
	return sx+sw >= -canvasCullMarginPx &&
		sx <= vw+canvasCullMarginPx &&
		sy+sh >= -canvasCullMarginPx &&
		sy <= vh+canvasCullMarginPx
}

func (m *Module) ensureCanvasSynced() {
	m.syncCardTabGroups()
	cv := &m.codeWS.Data.Canvas
	if cv.Zoom < 0.25 || cv.Zoom > 1.50 {
		cv.Zoom = 0.85
	}
	if cv.CodeSplitPercent < 22 || cv.CodeSplitPercent > 65 {
		cv.CodeSplitPercent = 38
	}

	folderNames := make(map[string]string, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		folderNames[f.ID] = f.Name
	}
	for i := range cv.Zones {
		if nm, ok := folderNames[cv.Zones[i].FolderID]; ok && nm != "" {
			cv.Zones[i].Title = nm
		}
		cv.Zones[i].StackMode = normalizeZoneStackMode(cv.Zones[i].StackMode)
	}

	aliveTerms := make(map[string]*embeddedTermSession, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		aliveTerms[s.ID] = s
	}
	boundTerm := make(map[string]bool, len(cv.Windows))
	filteredWins := make([]codews.CanvasWindow, 0, len(cv.Windows))
	for _, w := range cv.Windows {
		if w.Kind == "code" {
			continue
		}
		if w.Kind == "term" {
			if _, ok := aliveTerms[w.SessionID]; !ok {
				continue
			}
			if m.isCardSecondaryTab(w.SessionID) || boundTerm[w.SessionID] {
				continue
			}
			boundTerm[w.SessionID] = true
		}
		filteredWins = append(filteredWins, w)
	}
	cv.Windows = filteredWins

	if !cv.Initialized {
		cv.Initialized = true
		cv.MinimapVisible = true
		if m.isDemo() && os.Getenv("AGENT_DECK_DEMO_CANVAS_EMPTY") != "1" {
			m.seedDemoSpatialCanvas()
		} else {
			cv.Zoom = 0.85
			cv.CamX = 0
			cv.CamY = 0
			cv.CodePanelOpen = false
		}
	}
}

func (m *Module) seedDemoSpatialCanvas() {
	cv := &m.codeWS.Data.Canvas
	cv.CodePanelOpen = os.Getenv("AGENT_DECK_DEMO_CANVAS_CODE_CLOSED") != "1"
	cv.CodeSplitPercent = 36

	folders := m.codeWS.Data.Folders
	maxZones := len(folders)
	if maxZones > 2 {
		maxZones = 2
	}
	for idx := 0; idx < maxZones; idx++ {
		z := m.ensureCanvasZoneForFolder(folders[idx].ID)
		z.StackMode = "stacked"
	}

	for _, s := range m.term.Sessions {
		m.attachTerminalToCanvas(s, false)
	}

	if len(cv.Zones) >= 2 {
		z1 := cv.Zones[1]
		cv.Windows = append(cv.Windows, codews.CanvasWindow{
			ID:       "cv-note-demo-1",
			Kind:     "note",
			FolderID: z1.FolderID,
			Title:    i18n.T("t_codews_canvas_note_title"),
			NoteText: i18n.T("t_codews_canvas_demo_note"),
			X:        z1.X + 20,
			Y:        z1.Y + 56,
			W:        460,
			H:        250,
			Z:        m.canvasMaxZ() + 1,
		})
	}

	m.relayoutCanvasZonesKeepingWindows()
	cv.Zoom = 0.82
	cv.CamX = 12
	cv.CamY = 12
}

func (m *Module) hasCanvasZone(folderID string) bool {
	if folderID == "" {
		return false
	}
	for _, z := range m.codeWS.Data.Canvas.Zones {
		if z.FolderID == folderID {
			return true
		}
	}
	return false
}

func (m *Module) findCanvasZone(folderID string) *codews.CanvasZone {
	for i := range m.codeWS.Data.Canvas.Zones {
		if m.codeWS.Data.Canvas.Zones[i].FolderID == folderID {
			return &m.codeWS.Data.Canvas.Zones[i]
		}
	}
	return nil
}

func (m *Module) ensureCanvasZoneForFolder(folderID string) *codews.CanvasZone {
	cv := &m.codeWS.Data.Canvas
	if folderID == "" {
		if af := m.activeCodeFolder(); af != nil {
			folderID = af.ID
		}
	}
	for i := range cv.Zones {
		if cv.Zones[i].FolderID == folderID {
			return &cv.Zones[i]
		}
	}

	title := folderID
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == folderID {
			title = f.Name
			break
		}
	}
	if title == "" {
		title = i18n.T("t_codews_sidebar_title")
	}

	idx := len(cv.Zones)
	x := float32(36)
	y := float32(36)
	if idx > 0 {
		col := idx % 2
		if col == 1 {
			prev := cv.Zones[idx-1]
			x = prev.X + prev.W + canvasZoneGapX
			y = prev.Y
		} else {
			maxBottom := float32(36)
			for _, z := range cv.Zones {
				if z.Y+z.H+canvasZoneGapY > maxBottom {
					maxBottom = z.Y + z.H + canvasZoneGapY
				}
			}
			x = 36
			y = maxBottom
		}
	}

	z := codews.CanvasZone{
		FolderID:  folderID,
		Title:     title,
		X:         x,
		Y:         y,
		W:         canvasBaseZoneW,
		H:         canvasBaseZoneH,
		ColorTag:  canvasZonePaletteOrder[idx%len(canvasZonePaletteOrder)],
		StackMode: "stacked",
	}
	cv.Zones = append(cv.Zones, z)
	return &cv.Zones[len(cv.Zones)-1]
}

func (m *Module) addFolderToCanvas(folderID string, _ bool) {
	m.ensureCanvasSynced()
	z := m.ensureCanvasZoneForFolder(folderID)
	if z == nil {
		return
	}
	m.flyCanvasToRect(z.X, z.Y, z.W, z.H, 0.85)
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.canvas.add_window", "workspace", map[string]string{"kind": "zone"})
}

func (m *Module) attachTerminalToCanvas(s *embeddedTermSession, focus bool) {
	if s == nil {
		return
	}
	m.ensureCanvasSynced()
	if m.isCardSecondaryTab(s.ID) {
		return
	}
	cv := &m.codeWS.Data.Canvas
	for i := range cv.Windows {
		if cv.Windows[i].Kind == "term" && cv.Windows[i].SessionID == s.ID {
			m.raiseCanvasWindow(cv.Windows[i].ID)
			if focus {
				m.flyCanvasToRect(cv.Windows[i].X, cv.Windows[i].Y, cv.Windows[i].W, cv.Windows[i].H, 0.95)
			}
			return
		}
	}

	targetFolderID := m.inferFolderIDForSession(s)
	z := m.ensureCanvasZoneForFolder(targetFolderID)
	stackMode := "stacked"
	if z != nil {
		stackMode = normalizeZoneStackMode(z.StackMode)
	}

	stackGroup := ""
	var x, y float32
	if stackMode == "stacked" {
		stackGroup = canvasDefaultStackGroupForSession(s)
		x, y = m.pickStackAnchorInZone(targetFolderID, stackGroup)
	} else {
		x, y = m.pickTiledTermSpotInZone(targetFolderID)
	}

	win := codews.CanvasWindow{
		ID:         "cv-term-" + s.ID,
		Kind:       "term",
		FolderID:   targetFolderID,
		SessionID:  s.ID,
		Title:      s.displayTitle(),
		StackGroup: stackGroup,
		X:          x,
		Y:          y,
		W:          canvasTermDefaultW,
		H:          canvasTermDefaultH,
		Z:          m.canvasMaxZ() + 1,
	}
	cv.Windows = append(cv.Windows, win)
	m.fitZoneBoundsToMembers(targetFolderID)
	if focus {
		m.flyCanvasToRect(win.X, win.Y, win.W, win.H, 0.92)
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.canvas.add_window", "workspace", map[string]string{"kind": "term"})
}

func (m *Module) pickStackAnchorInZone(folderID, stackGroup string) (float32, float32) {
	cv := &m.codeWS.Data.Canvas
	for _, w := range cv.Windows {
		if w.Kind == "term" && w.FolderID == folderID && w.StackGroup == stackGroup {
			return w.X, w.Y
		}
	}
	baseX, baseY := float32(56), float32(92)
	if z := m.findCanvasZone(folderID); z != nil {
		baseX = z.X + 20
		baseY = z.Y + 56
	}
	if stackGroup == "win" {
		hasWSL := false
		for _, w := range cv.Windows {
			if w.Kind == "term" && w.FolderID == folderID && w.StackGroup == "wsl" {
				hasWSL = true
				break
			}
		}
		if hasWSL {
			return baseX + canvasTermDefaultW + 24, baseY
		}
	}
	return baseX, baseY
}

func (m *Module) pickTiledTermSpotInZone(folderID string) (float32, float32) {
	cv := &m.codeWS.Data.Canvas
	baseX, baseY := float32(56), float32(92)
	if z := m.findCanvasZone(folderID); z != nil {
		baseX = z.X + 20
		baseY = z.Y + 56
	}
	termCnt := 0
	for _, w := range cv.Windows {
		if w.Kind == "term" && w.FolderID == folderID {
			termCnt++
		}
	}
	col := termCnt % 2
	row := termCnt / 2
	return baseX + float32(col)*(canvasTermDefaultW+24), baseY + float32(row)*(canvasTermDefaultH+20)
}

func (m *Module) setCanvasZoneStackMode(folderID, mode string) {
	m.ensureCanvasSynced()
	z := m.findCanvasZone(folderID)
	if z == nil {
		return
	}
	norm := normalizeZoneStackMode(mode)
	z.StackMode = norm
	cv := &m.codeWS.Data.Canvas
	for i := range cv.Windows {
		w := &cv.Windows[i]
		if w.Kind != "term" || w.FolderID != folderID {
			continue
		}
		if norm == "tiled" {
			w.StackGroup = ""
		} else {
			sess := m.workspaceFindSessionByID(w.SessionID)
			w.StackGroup = canvasDefaultStackGroupForSession(sess)
		}
	}
	m.relayoutCanvasZoneInternal(folderID)
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryClick, "workspace.canvas.arrange", "workspace", map[string]string{"stack_mode": norm})
}

func (m *Module) popCanvasWindowOutOfStack(winID string) {
	cv := &m.codeWS.Data.Canvas
	for i := range cv.Windows {
		if cv.Windows[i].ID == winID && cv.Windows[i].Kind == "term" {
			cv.Windows[i].StackGroup = ""
			cv.Windows[i].X += 44
			cv.Windows[i].Y += 28
			cv.Windows[i].Z = m.canvasMaxZ() + 1
			m.fitZoneBoundsToMembers(cv.Windows[i].FolderID)
			m.saveCodeWorkspaceAsync()
			return
		}
	}
}

func (m *Module) snapCanvasWindowIntoStack(winID string) {
	cv := &m.codeWS.Data.Canvas
	for i := range cv.Windows {
		if cv.Windows[i].ID == winID && cv.Windows[i].Kind == "term" {
			sess := m.workspaceFindSessionByID(cv.Windows[i].SessionID)
			grp := canvasDefaultStackGroupForSession(sess)
			ax, ay := m.pickStackAnchorInZone(cv.Windows[i].FolderID, grp)
			cv.Windows[i].StackGroup = grp
			cv.Windows[i].X = ax
			cv.Windows[i].Y = ay
			cv.Windows[i].Z = m.canvasMaxZ() + 1
			if z := m.findCanvasZone(cv.Windows[i].FolderID); z != nil {
				z.StackMode = "stacked"
			}
			m.fitZoneBoundsToMembers(cv.Windows[i].FolderID)
			m.saveCodeWorkspaceAsync()
			return
		}
	}
}

func (m *Module) promoteCanvasStackCard(winID string) {
	m.raiseCanvasWindow(winID)
	m.markCanvasDirty()
	m.trackFeature(telemetry.CategorySwitch, "workspace.stack.select_layer", "workspace", map[string]string{"layout": "canvas"})
}

func (m *Module) canvasUnboundTerminalCount() int {
	cv := &m.codeWS.Data.Canvas
	bound := make(map[string]bool, len(cv.Windows))
	for _, w := range cv.Windows {
		if w.Kind == "term" && w.SessionID != "" {
			bound[w.SessionID] = true
		}
	}
	cnt := 0
	for _, s := range m.term.Sessions {
		if !bound[s.ID] && !m.isCardSecondaryTab(s.ID) {
			cnt++
		}
	}
	return cnt
}

func (m *Module) importRunningTerminalsToCanvas() {
	m.ensureCanvasSynced()
	for _, s := range m.term.Sessions {
		m.attachTerminalToCanvas(s, false)
	}
	m.relayoutCanvasZonesKeepingWindows()
	m.fitCanvasAllZones()
	m.saveCodeWorkspaceAsync()
}

func (m *Module) removeCanvasZone(folderID string) {
	cv := &m.codeWS.Data.Canvas
	nextZones := make([]codews.CanvasZone, 0, len(cv.Zones))
	for _, z := range cv.Zones {
		if z.FolderID != folderID {
			nextZones = append(nextZones, z)
		}
	}
	nextWins := make([]codews.CanvasWindow, 0, len(cv.Windows))
	for _, w := range cv.Windows {
		if w.FolderID == folderID {
			continue
		}
		nextWins = append(nextWins, w)
	}
	cv.Zones = nextZones
	cv.Windows = nextWins
	m.saveCodeWorkspaceAsync()
}

func (m *Module) clearCanvas() {
	cv := &m.codeWS.Data.Canvas
	cv.Zones = nil
	cv.Windows = nil
	cv.CamX = 0
	cv.CamY = 0
	cv.Zoom = 0.85
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryClick, "workspace.canvas.arrange", "workspace", map[string]string{"action": "clear"})
}

func (m *Module) inferFolderIDForSession(s *embeddedTermSession) string {
	if s == nil {
		return ""
	}
	for _, f := range m.codeWS.Data.Folders {
		if s.ProjectID == f.ID {
			return f.ID
		}
	}
	if ap := s.activePane(); ap != nil {
		d := strings.TrimSpace(ap.currentDir())
		if d != "" {
			for _, f := range m.codeWS.Data.Folders {
				if pathWithinDir(d, f.Path) {
					return f.ID
				}
				if wslPath, ok := termkit.WindowsToWSLPath(f.Path); ok && pathWithinDir(d, wslPath) {
					return f.ID
				}
			}
		}
	}
	if m.codeWS.Data.ActiveFolderID != "" {
		return m.codeWS.Data.ActiveFolderID
	}
	if len(m.codeWS.Data.Canvas.Zones) > 0 {
		return m.codeWS.Data.Canvas.Zones[0].FolderID
	}
	if len(m.codeWS.Data.Folders) > 0 {
		return m.codeWS.Data.Folders[0].ID
	}
	return ""
}

func (m *Module) fitZoneBoundsToMembers(folderID string) {
	cv := &m.codeWS.Data.Canvas
	z := m.findCanvasZone(folderID)
	if z == nil {
		return
	}
	style := m.effectiveStackStyle()
	stackCounts := map[string]int{}
	for _, w := range cv.Windows {
		if w.FolderID == folderID && w.Kind == "term" && w.StackGroup != "" {
			stackCounts[w.StackGroup]++
		}
	}
	maxRight := z.X + canvasBaseZoneW
	maxBottom := z.Y + canvasBaseZoneH
	for _, w := range cv.Windows {
		if w.FolderID != folderID {
			continue
		}
		effW := w.W
		effH := w.H
		if w.Kind == "term" && w.StackGroup != "" {
			if cnt := stackCounts[w.StackGroup]; cnt > 1 {
				occ := cnt - 1
				switch style {
				case codews.StackStyleCascade:
					if occ > 5 {
						occ = 5
					}
					effW += float32(occ) * stackCascadeStepX
					effH += 28 + float32(occ)*stackCascadeStepY
				case codews.StackStyleSpine:
					effW += float32(occ) * (stackSpineWidth + stackSpineGap)
				default:
					effH += float32(occ) * canvasStackStripH
				}
			}
		}
		if w.X+effW+20 > maxRight {
			maxRight = w.X + effW + 20
		}
		if w.Y+effH+20 > maxBottom {
			maxBottom = w.Y + effH + 20
		}
	}
	z.W = maxRight - z.X
	z.H = maxBottom - z.Y
}

func (m *Module) relayoutCanvasZoneInternal(folderID string) {
	cv := &m.codeWS.Data.Canvas
	z := m.findCanvasZone(folderID)
	if z == nil {
		return
	}
	stackMode := normalizeZoneStackMode(z.StackMode)
	baseX := z.X + 20
	baseY := z.Y + 56

	if stackMode == "stacked" {
		hasGroup := map[string]bool{}
		var groupOrder []string
		for _, g := range []string{"wsl", "win"} {
			for _, w := range cv.Windows {
				if w.FolderID == folderID && w.Kind == "term" && w.StackGroup == g {
					hasGroup[g] = true
					groupOrder = append(groupOrder, g)
					break
				}
			}
		}
		for _, w := range cv.Windows {
			if w.FolderID == folderID && w.Kind == "term" && w.StackGroup != "" && !hasGroup[w.StackGroup] {
				hasGroup[w.StackGroup] = true
				groupOrder = append(groupOrder, w.StackGroup)
			}
		}
		style := m.effectiveStackStyle()
		cntByGroup := map[string]int{}
		for _, w := range cv.Windows {
			if w.FolderID == folderID && w.Kind == "term" && w.StackGroup != "" {
				cntByGroup[w.StackGroup]++
			}
		}
		stackAnchorX := map[string]float32{}
		curX := baseX
		for _, g := range groupOrder {
			stackAnchorX[g] = curX
			effW := canvasTermDefaultW
			if occ := cntByGroup[g] - 1; occ > 0 {
				switch style {
				case codews.StackStyleCascade:
					if occ > 5 {
						occ = 5
					}
					effW += float32(occ) * stackCascadeStepX
				case codews.StackStyleSpine:
					effW += float32(occ) * (stackSpineWidth + stackSpineGap)
				}
			}
			curX += effW + 24
		}

		freeX := curX
		noteIdx := 0
		for i := range cv.Windows {
			w := &cv.Windows[i]
			if w.FolderID != folderID {
				continue
			}
			if w.Kind == "term" && w.StackGroup != "" {
				w.X = stackAnchorX[w.StackGroup]
				w.Y = baseY
				w.W = canvasTermDefaultW
				w.H = canvasTermDefaultH
			} else if w.Kind == "term" {
				w.X = freeX
				freeX += canvasTermDefaultW + 24
				w.Y = baseY
				w.W = canvasTermDefaultW
				w.H = canvasTermDefaultH
			} else {
				w.X = freeX
				w.Y = baseY + float32(noteIdx*270)
				w.W = 440
				w.H = 250
				noteIdx++
			}
		}
	} else {
		termIdx := 0
		noteIdx := 0
		for i := range cv.Windows {
			w := &cv.Windows[i]
			if w.FolderID != folderID {
				continue
			}
			if w.Kind == "term" {
				col := termIdx % 2
				row := termIdx / 2
				termIdx++
				w.X = baseX + float32(col)*(canvasTermDefaultW+24)
				w.Y = baseY + float32(row)*(canvasTermDefaultH+20)
				w.W = canvasTermDefaultW
				w.H = canvasTermDefaultH
			} else {
				w.X = baseX + 2*(canvasTermDefaultW+24)
				w.Y = baseY + float32(noteIdx*270)
				w.W = 440
				w.H = 250
				noteIdx++
			}
		}
	}

	z.W = canvasBaseZoneW
	z.H = canvasBaseZoneH
	m.fitZoneBoundsToMembers(folderID)
}

func (m *Module) canvasMaxZ() int {
	maxZ := 1
	for _, w := range m.codeWS.Data.Canvas.Windows {
		if w.Z > maxZ {
			maxZ = w.Z
		}
	}
	return maxZ
}

func (m *Module) raiseCanvasWindow(id string) {
	cv := &m.codeWS.Data.Canvas
	maxZ := m.canvasMaxZ()
	for i := range cv.Windows {
		if cv.Windows[i].ID == id {
			if cv.Windows[i].Z < maxZ {
				cv.Windows[i].Z = maxZ + 1
			}
			m.codeWS.CanvasFocusedWinID = id
			if cv.Windows[i].Kind == "term" && cv.Windows[i].StackGroup != "" {
				m.codeWS.CanvasFocusedStack = cv.Windows[i].FolderID + "::" + cv.Windows[i].StackGroup
			}
			if cv.Windows[i].Kind == "term" && cv.Windows[i].SessionID != "" {
				actID := cv.Windows[i].SessionID
				var activeSess *embeddedTermSession
				if hs := m.workspaceFindSessionByID(actID); hs != nil {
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
			}
			return
		}
	}
}

func (m *Module) addCanvasNoteWindow(folderID string) {
	m.ensureCanvasSynced()
	if folderID == "" {
		folderID = m.codeWS.Data.ActiveFolderID
	}
	z := m.ensureCanvasZoneForFolder(folderID)
	baseX, baseY := float32(56), float32(92)
	if z != nil {
		baseX = z.X + 20
		baseY = z.Y + 56
	}
	noteCnt := 0
	hasTerm := false
	for _, w := range m.codeWS.Data.Canvas.Windows {
		if w.FolderID == folderID {
			if w.Kind == "note" {
				noteCnt++
			} else if w.Kind == "term" {
				hasTerm = true
			}
		}
	}
	nx := baseX + float32(noteCnt*28)
	ny := baseY + float32(noteCnt*28)
	if hasTerm {
		nx = baseX + canvasTermDefaultW + 24 + float32(noteCnt*24)
	}
	win := codews.CanvasWindow{
		ID:       fmt.Sprintf("cv-note-%d", time.Now().UnixNano()),
		Kind:     "note",
		FolderID: folderID,
		Title:    i18n.T("t_codews_canvas_note_title"),
		NoteText: "",
		X:        nx,
		Y:        ny,
		W:        420,
		H:        250,
		Z:        m.canvasMaxZ() + 1,
	}
	m.codeWS.Data.Canvas.Windows = append(m.codeWS.Data.Canvas.Windows, win)
	m.fitZoneBoundsToMembers(folderID)
	m.flyCanvasToRect(win.X, win.Y, win.W, win.H, 0.95)
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.canvas.add_window", "workspace", map[string]string{"kind": "note"})
}

func (m *Module) removeCanvasWindow(winID string) {
	cv := &m.codeWS.Data.Canvas
	out := make([]codews.CanvasWindow, 0, len(cv.Windows))
	for _, w := range cv.Windows {
		if w.ID == winID {
			if w.Kind == "term" && w.SessionID != "" {
				m.closeCardGroupSessions(w.SessionID)
			}
			continue
		}
		out = append(out, w)
	}
	cv.Windows = out
	m.saveCodeWorkspaceAsync()
}

func (m *Module) zoomCanvasAt(screenX, screenY, nextZoom float32) {
	cv := &m.codeWS.Data.Canvas
	oldZ := clampCanvasZoom(cv.Zoom)
	newZ := clampCanvasZoom(nextZoom)
	if math.Abs(float64(newZ-oldZ)) < 0.001 {
		return
	}
	worldX := (screenX - cv.CamX) / oldZ
	worldY := (screenY - cv.CamY) / oldZ
	cv.Zoom = newZ
	cv.CamX = screenX - worldX*newZ
	cv.CamY = screenY - worldY*newZ
	m.markCanvasDirty()
}

func (m *Module) zoomCanvasByFactor(factor float32) {
	if factor <= 0 || math.Abs(float64(factor-1)) < 0.0001 {
		return
	}
	cv := &m.codeWS.Data.Canvas
	if m.codeWS.CanvasHasLastMouse {
		m.zoomCanvasAt(m.codeWS.CanvasLastMouseX, m.codeWS.CanvasLastMouseY, cv.Zoom*factor)
		return
	}
	m.setCanvasZoomAroundCenter(cv.Zoom * factor)
}

func (m *Module) setCanvasZoomAroundCenter(nextZoom float32) {
	vw := m.codeWS.CanvasViewportW
	vh := m.codeWS.CanvasViewportH
	if vw < 200 {
		vw = 960
	}
	if vh < 200 {
		vh = 640
	}
	m.zoomCanvasAt(vw/2, vh/2, nextZoom)
}

func (m *Module) flyCanvasToRect(wx, wy, ww, wh, targetZoom float32) {
	cv := &m.codeWS.Data.Canvas
	vw := m.codeWS.CanvasViewportW
	vh := m.codeWS.CanvasViewportH
	if vw < 200 {
		vw = 960
	}
	if vh < 200 {
		vh = 640
	}
	z := targetZoom
	if z <= 0 {
		fitX := (vw - 64) / max(float32(200), ww)
		fitY := (vh - 64) / max(float32(200), wh)
		z = min(fitX, fitY)
		if z > 1.0 {
			z = 1.0
		}
	}
	z = clampCanvasZoom(z)
	cv.Zoom = z
	cv.CamX = vw/2 - (wx+ww/2)*z
	cv.CamY = vh/2 - (wy+wh/2)*z
	m.markCanvasDirty()
}

func (m *Module) fitCanvasAllZones() {
	m.ensureCanvasSynced()
	cv := &m.codeWS.Data.Canvas
	minX, minY := float32(1e9), float32(1e9)
	maxX, maxY := float32(-1e9), float32(-1e9)
	hasAny := false
	for _, z := range cv.Zones {
		hasAny = true
		if z.X < minX {
			minX = z.X
		}
		if z.Y < minY {
			minY = z.Y
		}
		if z.X+z.W > maxX {
			maxX = z.X + z.W
		}
		if z.Y+z.H > maxY {
			maxY = z.Y + z.H
		}
	}
	for _, w := range cv.Windows {
		hasAny = true
		if w.X < minX {
			minX = w.X
		}
		if w.Y < minY {
			minY = w.Y
		}
		if w.X+w.W > maxX {
			maxX = w.X + w.W
		}
		if w.Y+w.H > maxY {
			maxY = w.Y + w.H
		}
	}
	if !hasAny {
		cv.CamX, cv.CamY, cv.Zoom = 0, 0, 0.85
		return
	}
	m.flyCanvasToRect(minX, minY, maxX-minX, maxY-minY, 0)
	m.trackFeature(telemetry.CategoryClick, "workspace.canvas.zoom", "workspace", map[string]string{"action": "fit_all"})
}

func (m *Module) relayoutCanvasZonesKeepingWindows() {
	cv := &m.codeWS.Data.Canvas
	for i := range cv.Zones {
		m.relayoutCanvasZoneInternal(cv.Zones[i].FolderID)
	}
	curY := float32(36)
	for rowStart := 0; rowStart < len(cv.Zones); rowStart += 2 {
		curX := float32(36)
		rowMaxH := float32(0)
		for cIdx := 0; cIdx < 2 && rowStart+cIdx < len(cv.Zones); cIdx++ {
			i := rowStart + cIdx
			dx := curX - cv.Zones[i].X
			dy := curY - cv.Zones[i].Y
			cv.Zones[i].X = curX
			cv.Zones[i].Y = curY
			if dx != 0 || dy != 0 {
				for wi := range cv.Windows {
					if cv.Windows[wi].FolderID == cv.Zones[i].FolderID {
						cv.Windows[wi].X += dx
						cv.Windows[wi].Y += dy
					}
				}
			}
			curX += cv.Zones[i].W + canvasZoneGapX
			if cv.Zones[i].H > rowMaxH {
				rowMaxH = cv.Zones[i].H
			}
		}
		curY += rowMaxH + canvasZoneGapY
	}
}

func (m *Module) autoArrangeCanvas() {
	m.ensureCanvasSynced()
	m.relayoutCanvasZonesKeepingWindows()
	m.fitCanvasAllZones()
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryClick, "workspace.canvas.arrange", "workspace", nil)
}

func (m *Module) renderWorkspaceCanvasLayout(c *ui.Context, p uikit.Palette) {
	m.ensureCanvasSynced()
	cv := &m.codeWS.Data.Canvas
	frameInputFocused := false

	if cv.CodePanelOpen {
		sp := ui.SplitPercent(
			c.Key("cws-canvas-code-split"),
			&cv.CodeSplitPercent,
			func() {
				codeHost := ui.Column(c.Key("cws-canvas-code-host")).Fill().MinWidth(0).MinHeight(0)
				if codeHost.FocusWithin() {
					frameInputFocused = true
				}
				codeHost.Children(func() {
					m.renderCodeWorkspaceEditorPane(c, p)
				})
			},
			func() {
				m.renderSpatialTerminalCanvasCore(c, p, &frameInputFocused)
			},
		).SplitLimits(ui.SplitLimits{FirstMin: 300, SecondMin: 420}).SplitReset(38).Grow(1).MinWidth(0).MinHeight(0)
		if sp.Changed() {
			m.markCanvasDirty()
		}
	} else {
		m.renderSpatialTerminalCanvasCore(c, p, &frameInputFocused)
	}

	m.codeWS.CanvasInputFocused = frameInputFocused
	m.flushDebouncedCanvasSave()
}

func (m *Module) renderSpatialTerminalCanvasCore(c *ui.Context, p uikit.Palette, frameInputFocused *bool) {
	cv := &m.codeWS.Data.Canvas
	zoom := clampCanvasZoom(cv.Zoom)
	wslProfs := m.workspaceAvailableWSLProfiles()
	wslTarget := ""
	if len(wslProfs) > 0 {
		wslTarget = "wsl:" + wslProfs[0].Distro
	}
	activeFolder := m.activeCodeFolder()
	unboundTerms := m.canvasUnboundTerminalCount()

	spacePanActive := !m.codeWS.CanvasInputFocused && c.KeyDown(ui.KeySpace)

	ui.Column(c.Key("cws-canvas-root")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
		ui.Row(c).Unselectable().Padding(5, 10).Gap(6).AlignItems(ui.Center).Wrap().
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			codeBtnLabel := i18n.T("t_codews_canvas_code_panel")
			if tab := m.activeCodeTab(); tab != nil && !cv.CodePanelOpen {
				codeBtnLabel = codeBtnLabel + " · " + tab.Name
			}
			if uikit.RenderToggleChip(c, p, "cv-code-panel-tgl", codeBtnLabel, cv.CodePanelOpen) {
				cv.CodePanelOpen = !cv.CodePanelOpen
				m.saveCodeWorkspaceAsync()
			}

			for zi := range cv.Zones {
				z := cv.Zones[zi]
				acc, soft := canvasZoneColors(p, z.ColorTag)
				wCnt := 0
				for _, w := range cv.Windows {
					if w.FolderID == z.FolderID {
						wCnt++
					}
				}
				zbtn := ui.ButtonBase(c.Key("cv-jump-"+z.FolderID)).Height(25).Padding(0, 8).Radius(99).
					AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(z.Title).Shrink(0)
				if m.codeWS.Data.ActiveFolderID == z.FolderID {
					zbtn.Background(soft).Border(1, acc.Alpha(0.55))
				} else if zbtn.Hovered() {
					zbtn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
				} else {
					zbtn.Background(p.Canvas).Border(1, p.Border)
				}
				zbtn.Children(func() {
					ui.Box(c).Size(7, 7).Radius(99).Background(acc).Shrink(0)
					ui.Text(c, z.Title).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
					ui.Text(c, i18n.Tf("t_codews_canvas_zone_count", i18n.Args{"count": wCnt})).
						FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
				})
				if zbtn.Clicked() {
					m.codeWS.Data.ActiveFolderID = z.FolderID
					m.codeWS.CanvasPanHandle.Focus(c)
					m.flyCanvasToRect(z.X, z.Y, z.W, z.H, 0)
				}
			}

			if activeFolder != nil && !m.hasCanvasZone(activeFolder.ID) {
				if uikit.RenderPillButton(c, p, "cv-add-cur-zone", uikit.IconFolderPlus, i18n.T("t_codews_canvas_add_cur_zone"), true) {
					m.addFolderToCanvas(activeFolder.ID, false)
				}
			}
			if unboundTerms > 0 {
				if uikit.RenderPillButton(c, p, "cv-import-terms", uikit.IconTerminal,
					i18n.Tf("t_codews_canvas_import_terms", i18n.Args{"count": unboundTerms}), false) {
					m.importRunningTerminalsToCanvas()
				}
			}

			ui.Spacer(c)

			if spacePanActive {
				uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_codews_canvas_mode_space_pan"))
			} else if m.codeWS.CanvasInputFocused {
				if uikit.RenderPillButton(c, p, "cv-exit-input", uikit.IconFocus, i18n.T("t_codews_canvas_mode_input"), false) {
					m.codeWS.CanvasPanHandle.Focus(c)
				}
			} else {
				uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_codews_canvas_mode_nav"))
			}

			if wslTarget != "" {
				if uikit.RenderPillButton(c, p, "cv-add-wsl", uikit.IconSparkle, "+ WSL Claude", true) {
					m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
				}
			}
			if uikit.RenderPillButton(c, p, "cv-add-win", uikit.IconTerminal, "+ Win", false) {
				m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
			}
			if uikit.RenderPillButton(c, p, "cv-add-note", uikit.IconEdit, i18n.T("t_codews_canvas_add_note"), false) {
				m.addCanvasNoteWindow(m.codeWS.Data.ActiveFolderID)
			}
			if len(cv.Zones) > 0 || len(cv.Windows) > 0 {
				m.renderStackStyleSwitcher(c, p, "cv-top")
				if uikit.RenderPillButton(c, p, "cv-fit", uikit.IconFocus, i18n.T("t_codews_canvas_fit_all"), false) {
					m.fitCanvasAllZones()
				}
				if uikit.RenderPillButton(c, p, "cv-arrange", uikit.IconGrid, i18n.T("t_codews_canvas_arrange"), false) {
					m.autoArrangeCanvas()
				}
				if uikit.RenderPillButton(c, p, "cv-clear", uikit.IconTrash, i18n.T("t_codews_canvas_clear"), false) {
					m.clearCanvas()
				}
			}
		})

		viewport := ui.Box(c.Key("cws-canvas-viewport")).Grow(1).MinWidth(0).MinHeight(0).Clip().Background(p.SurfaceSub)
		vb := viewport.Bounds()
		if vb.W > 80 && vb.H > 80 {
			m.codeWS.CanvasViewportW = vb.W
			m.codeWS.CanvasViewportH = vb.H
		}
		vw := max(float32(300), m.codeWS.CanvasViewportW)
		vh := max(float32(200), m.codeWS.CanvasViewportH)

		if viewport.Shortcut(0, ui.KeyEscape) {
			m.codeWS.CanvasPanHandle.Focus(c)
		}

		viewport.ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind == ui.InputPointerMove || ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputScroll {
				m.codeWS.CanvasLastMouseX = ev.X
				m.codeWS.CanvasLastMouseY = ev.Y
				m.codeWS.CanvasHasLastMouse = true
			}
		})

		viewport.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputZoom:
				if ev.Scale > 0 && ev.Scale != 1 {
					m.zoomCanvasAt(ev.X, ev.Y, cv.Zoom*ev.Scale)
					return true
				}
				return false
			case ui.InputScroll:
				if ev.Mods&(ui.Ctrl|ui.Super) != 0 || !ev.Precise {
					if ev.DY == 0 {
						return false
					}
					factor := float32(math.Exp(-float64(ev.DY) * 0.0025))
					if factor < 0.72 {
						factor = 0.72
					} else if factor > 1.38 {
						factor = 1.38
					}
					m.zoomCanvasAt(ev.X, ev.Y, cv.Zoom*factor)
					return true
				}
				if ev.DX != 0 || ev.DY != 0 {
					cv.CamX -= ev.DX
					cv.CamY -= ev.DY
					m.markCanvasDirty()
					return true
				}
				return false
			case ui.InputPointerDown:
				if ev.Button == 2 {
					m.codeWS.CanvasMidDragActive = true
					m.codeWS.CanvasMidLastX = ev.X
					m.codeWS.CanvasMidLastY = ev.Y
					return true
				}
			case ui.InputPointerMove:
				if m.codeWS.CanvasMidDragActive {
					cv.CamX += ev.X - m.codeWS.CanvasMidLastX
					cv.CamY += ev.Y - m.codeWS.CanvasMidLastY
					m.codeWS.CanvasMidLastX = ev.X
					m.codeWS.CanvasMidLastY = ev.Y
					m.markCanvasDirty()
					return true
				}
			case ui.InputPointerUp:
				if m.codeWS.CanvasMidDragActive && (ev.Button == 2 || ev.Canceled) {
					m.codeWS.CanvasMidDragActive = false
					m.markCanvasDirty()
					return true
				}
			}
			return false
		})

		dotColor := p.BorderStrong.Alpha(0.42)
		if p.Dark {
			dotColor = p.BorderStrong.Alpha(0.52)
		}
		camXNow, camYNow := cv.CamX, cv.CamY
		viewport.Draw(func(pt *ui.Painter, r ui.Rect) {
			step := float32(32) * zoom
			for step < 24 {
				step *= 2
			}
			for step > 64 {
				step /= 2
			}
			ox := float32(math.Mod(float64(camXNow), float64(step)))
			if ox < 0 {
				ox += step
			}
			oy := float32(math.Mod(float64(camYNow), float64(step)))
			if oy < 0 {
				oy += step
			}
			dotSz := float32(2)
			if zoom < 0.5 {
				dotSz = 1.5
			}
			for y := r.Y + oy; y < r.Y+r.H; y += step {
				for x := r.X + ox; x < r.X+r.W; x += step {
					pt.Fill(ui.Rect{X: x, Y: y, W: dotSz, H: dotSz}, dotColor, dotSz/2)
				}
			}
		})

		viewport.Children(func() {
			panLayer := ui.Box(c.Key("cws-canvas-pan")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Focusable().FocusRing(false).Bind(&m.codeWS.CanvasPanHandle).Cursor(ui.CursorGrab)
			panLayer.HandleInput(func(ev ui.InputEvent) bool {
				if (ev.Kind == ui.InputKeyDown || ev.Kind == ui.InputKeyUp) && ev.Key == ui.KeySpace {
					return true
				}
				return false
			})
			if panLayer.Pressed() || m.codeWS.CanvasMidDragActive {
				panLayer.Cursor(ui.CursorGrabbing)
				m.codeWS.CanvasPanHandle.Focus(c)
			}
			if dx, dy, ok := panLayer.Dragged(); ok && (dx != 0 || dy != 0) {
				cv.CamX += dx
				cv.CamY += dy
				m.markCanvasDirty()
			}
			if panLayer.DoubleClicked() {
				m.fitCanvasAllZones()
			}

			world := ui.Box(c.Key("cws-canvas-world")).Absolute().Left(cv.CamX).Top(cv.CamY).
				Width(1).Height(1).TransformOrigin(0, 0).Scale(zoom, zoom).PassThrough()

			world.Children(func() {
				var removeZoneID string
				for zi := range cv.Zones {
					if m.renderCanvasProjectZone(c, p, zi, wslTarget) {
						removeZoneID = cv.Zones[zi].FolderID
					}
				}

				type stackBucket struct {
					key       string
					folderID  string
					group     string
					memberIdx []int
					maxZ      int
				}
				buckets := map[string]*stackBucket{}
				var bucketList []*stackBucket
				var freeIndices []int

				for wi := range cv.Windows {
					w := cv.Windows[wi]
					if w.Kind == "term" && w.StackGroup != "" {
						bk := w.FolderID + "::" + w.StackGroup
						b := buckets[bk]
						if b == nil {
							b = &stackBucket{key: bk, folderID: w.FolderID, group: w.StackGroup}
							buckets[bk] = b
							bucketList = append(bucketList, b)
						}
						b.memberIdx = append(b.memberIdx, wi)
						if w.Z > b.maxZ {
							b.maxZ = w.Z
						}
					} else {
						freeIndices = append(freeIndices, wi)
					}
				}

				sort.SliceStable(bucketList, func(i, j int) bool {
					return bucketList[i].maxZ < bucketList[j].maxZ
				})
				sort.SliceStable(freeIndices, func(i, j int) bool {
					return cv.Windows[freeIndices[i]].Z < cv.Windows[freeIndices[j]].Z
				})

				var closeWinID, closeTabID, popWinID, snapWinID string
				for _, b := range bucketList {
					cID, tID, pID := m.renderCanvasTerminalStack(c, p, b.key, b.memberIdx, zoom, vw, vh, frameInputFocused)
					if cID != "" {
						closeWinID = cID
					}
					if tID != "" {
						closeTabID = tID
					}
					if pID != "" {
						popWinID = pID
					}
				}
				for _, wi := range freeIndices {
					cID, tID, sID := m.renderCanvasFreeWindow(c, p, wi, zoom, vw, vh, frameInputFocused)
					if cID != "" {
						closeWinID = cID
					}
					if tID != "" {
						closeTabID = tID
					}
					if sID != "" {
						snapWinID = sID
					}
				}

				if closeTabID != "" {
					m.closeTerminalSession(closeTabID)
					m.syncCardTabGroups()
				} else if closeWinID != "" {
					m.removeCanvasWindow(closeWinID)
				} else if popWinID != "" {
					m.popCanvasWindowOutOfStack(popWinID)
				} else if snapWinID != "" {
					m.snapCanvasWindowIntoStack(snapWinID)
				}
				if removeZoneID != "" {
					m.removeCanvasZone(removeZoneID)
				}
			})

			if spacePanActive {
				spOverlay := ui.Box(c.Key("cws-canvas-space-pan")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
					ZIndex(25).Cursor(ui.CursorGrab)
				if spOverlay.Pressed() {
					spOverlay.Cursor(ui.CursorGrabbing)
				}
				if dx, dy, ok := spOverlay.Dragged(); ok && (dx != 0 || dy != 0) {
					cv.CamX += dx
					cv.CamY += dy
					m.markCanvasDirty()
				}
			}

			if len(cv.Zones) == 0 && len(cv.Windows) == 0 {
				ui.Column(c.Key("cws-canvas-empty-wrap")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
					Center().PassThrough().ZIndex(20).Children(func() {
					card := ui.Column(c.Key("cws-canvas-empty-card")).Width(540).Padding(24, 26).Gap(12).
						AlignItems(ui.Center)
					uikit.StyleFloatingPanel(card, p, 14, true)
					card.Children(func() {
						ui.Box(c).Size(44, 44).Radius(12).Background(p.AccentSoft).Border(1, p.Accent.Alpha(0.28)).Center().Children(func() {
							ui.Icon(c, uikit.IconLayers).Size(22, 22).TextColor(p.Accent)
						})
						ui.Text(c, i18n.T("t_codews_canvas_empty_title")).FontSize(p.FS(16)).FontWeight(p.FW(700)).TextColor(p.Text)
						ui.Text(c, i18n.T("t_codews_canvas_empty_desc")).FontSize(p.FS(12.5)).TextColor(p.TextSecondary).TextAlign(ui.Center)

						ui.Row(c).Gap(8).Wrap().Justify(ui.Center).Padding(4, 0, 0, 0).Children(func() {
							if activeFolder != nil {
								if uikit.RenderPrimaryAction(c, p, "cv-empty-add-proj", uikit.IconFolderPlus,
									i18n.Tf("t_codews_canvas_empty_btn_project", i18n.Args{"name": activeFolder.Name})) {
									m.addFolderToCanvas(activeFolder.ID, false)
								}
							}
							if unboundTerms > 0 {
								if uikit.RenderPillButton(c, p, "cv-empty-import-terms", uikit.IconTerminal,
									i18n.Tf("t_codews_canvas_import_terms", i18n.Args{"count": unboundTerms}), false) {
									m.importRunningTerminalsToCanvas()
								}
							}
							if wslTarget != "" {
								if uikit.RenderPillButton(c, p, "cv-empty-wsl", uikit.IconSparkle, "+ WSL Claude", false) {
									m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
								}
							}
						})
					})
				})
			}

			hud := ui.Row(c.Key("cws-canvas-hud")).Absolute().Left(12).Bottom(12).Padding(6, 10).Gap(7).
				AlignItems(ui.Center).ZIndex(30)
			uikit.StyleFloatingPanel(hud, p, 10, true)
			hud.Children(func() {
				if uikit.RenderPillButton(c, p, "cv-z-out", nil, "-", false) {
					m.setCanvasZoomAroundCenter(cv.Zoom - 0.15)
				}
				zPct := float64(cv.Zoom * 100)
				if ui.Slider(c.Key("cv-z-slider"), &zPct, 25, 150).Width(96).Label("Canvas Zoom").Changed() {
					m.setCanvasZoomAroundCenter(float32(zPct / 100.0))
				}
				if uikit.RenderPillButton(c, p, "cv-z-in", nil, "+", false) {
					m.setCanvasZoomAroundCenter(cv.Zoom + 0.15)
				}
				if uikit.RenderPillButton(c, p, "cv-z-100", nil, fmt.Sprintf("%d%%", int(math.Round(float64(cv.Zoom*100)))), false) {
					m.setCanvasZoomAroundCenter(1.0)
				}
				if len(cv.Zones) > 0 || len(cv.Windows) > 0 {
					if uikit.RenderToggleChip(c, p, "cv-mm-tgl", i18n.T("t_codews_canvas_minimap"), cv.MinimapVisible) {
						cv.MinimapVisible = !cv.MinimapVisible
						m.saveCodeWorkspaceAsync()
					}
				}
				ui.Text(c, i18n.T("t_codews_canvas_zoom_hint")).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
			})

			if cv.MinimapVisible && (len(cv.Zones) > 0 || len(cv.Windows) > 0) {
				m.renderCanvasMinimap(c, p)
			}
		})
	})
}

func (m *Module) renderCanvasProjectZone(c *ui.Context, p uikit.Palette, zi int, wslTarget string) (wantRemove bool) {
	cv := &m.codeWS.Data.Canvas
	z := &cv.Zones[zi]
	acc, soft := canvasZoneColors(p, z.ColorTag)
	isStacked := normalizeZoneStackMode(z.StackMode) == "stacked"

	zoneBox := ui.Column(c.Key("cv-zone-"+z.FolderID)).Absolute().Left(z.X).Top(z.Y).Width(z.W).Height(z.H).
		Radius(14).Background(soft.Alpha(0.55)).Border(1.5, acc.Alpha(0.45)).Clip().ZIndex(1)
	zoneBox.Children(func() {
		hdr := ui.Row(c.Key("cv-zhdr-"+z.FolderID)).Unselectable().Height(42).Shrink(0).Padding(0, 12).Gap(7).
			AlignItems(ui.Center).Background(p.Card.Alpha(0.92)).BorderWidth(0, 0, 1, 0).BorderColor(acc.Alpha(0.30)).Cursor(ui.CursorMove)
		if hdr.Pressed() {
			m.codeWS.CanvasPanHandle.Focus(c)
		}
		if dx, dy, ok := hdr.Dragged(); ok && (dx != 0 || dy != 0) {
			z.X += dx
			z.Y += dy
			for i := range cv.Windows {
				if cv.Windows[i].FolderID == z.FolderID {
					cv.Windows[i].X += dx
					cv.Windows[i].Y += dy
				}
			}
			m.markCanvasDirty()
		}
		if hdr.DoubleClicked() {
			m.codeWS.Data.ActiveFolderID = z.FolderID
			m.flyCanvasToRect(z.X, z.Y, z.W, z.H, 0)
		}
		hdr.Children(func() {
			m.renderFolderIcon(c, p, z.Title, true, true, 16)
			ui.Text(c, z.Title).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
			for _, f := range m.codeWS.Data.Folders {
				if f.ID == z.FolderID {
					ui.Text(c, f.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).Grow(1).SingleLine()
					break
				}
			}
			if isStacked {
				if uikit.RenderPillButton(c, p, "cvz-tile-"+z.FolderID, uikit.IconGrid, i18n.T("t_codews_canvas_expand_tile"), false) {
					m.setCanvasZoneStackMode(z.FolderID, "tiled")
				}
			} else {
				if uikit.RenderPillButton(c, p, "cvz-stack-"+z.FolderID, uikit.IconLayers, i18n.T("t_codews_canvas_collapse_stack"), true) {
					m.setCanvasZoneStackMode(z.FolderID, "stacked")
				}
			}
			if wslTarget != "" {
				if uikit.RenderPillButton(c, p, "cvz-wsl-"+z.FolderID, uikit.IconSparkle, "+ WSL", false) {
					m.codeWS.Data.ActiveFolderID = z.FolderID
					m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
				}
			}
			if uikit.RenderPillButton(c, p, "cvz-win-"+z.FolderID, uikit.IconTerminal, "+ Win", false) {
				m.codeWS.Data.ActiveFolderID = z.FolderID
				m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
			}
			if uikit.RenderPillButton(c, p, "cvz-note-"+z.FolderID, uikit.IconEdit, i18n.T("t_codews_canvas_add_note"), false) {
				m.addCanvasNoteWindow(z.FolderID)
			}
			if uikit.RenderPillButton(c, p, "cvz-rm-"+z.FolderID, uikit.IconClose, i18n.T("t_codews_canvas_remove_zone"), false) {
				wantRemove = true
			}
		})
	})
	return wantRemove
}

func (m *Module) renderCanvasTerminalStack(c *ui.Context, p uikit.Palette, stackKey string, memberIdx []int, zoom, vw, vh float32, frameInputFocused *bool) (closeWinID, closeTabID, popWinID string) {
	if len(memberIdx) == 0 {
		return "", "", ""
	}
	cv := &m.codeWS.Data.Canvas
	activePos := len(memberIdx) - 1
	bestZ := -1
	for pos, idx := range memberIdx {
		if cv.Windows[idx].Z >= bestZ {
			bestZ = cv.Windows[idx].Z
			activePos = pos
		}
	}
	frontIdx := memberIdx[activePos]
	frontW := &cv.Windows[frontIdx]
	if frontW.W < 340 {
		frontW.W = canvasTermDefaultW
	}
	if frontW.H < 220 {
		frontW.H = canvasTermDefaultH
	}
	stackX, stackY := cv.Windows[memberIdx[0]].X, cv.Windows[memberIdx[0]].Y
	stackW, activeH := frontW.W, frontW.H
	occludedCnt := len(memberIdx) - 1
	style := m.effectiveStackStyle()

	casStart, casEnd := stackCascadeVisibleWindow(len(memberIdx), activePos, stackCascadeMaxCanvas)
	casOcc := min(max(0, len(memberIdx)-1), stackCascadeMaxCanvas-1)
	casStepX, casStepY := stackCascadeStepX, stackCascadeStepY
	if len(memberIdx) > stackCascadeMaxCanvas {
		ratio := float32(casOcc) / float32(len(memberIdx)-1)
		casStepX *= ratio
		casStepY *= ratio
	}
	casActiveRel := activePos

	const canvasStackLayerBarH = float32(28)
	showCanvasLayerBar := occludedCnt > 0 && style == codews.StackStyleCascade
	barOffY := float32(0)
	if showCanvasLayerBar {
		barOffY = canvasStackLayerBarH
	}

	totalW := stackW
	totalH := activeH
	frontLeftX := float32(0)
	frontTopY := barOffY
	switch style {
	case codews.StackStyleCascade:
		totalW = stackW + float32(casOcc)*stackCascadeStepX
		totalH = barOffY + activeH + float32(casOcc)*stackCascadeStepY
		frontLeftX = float32(casActiveRel) * casStepX
		frontTopY = barOffY + float32(casActiveRel)*casStepY
	case codews.StackStyleSpine:
		totalW = stackW + float32(occludedCnt)*(stackSpineWidth+stackSpineGap)
		totalH = activeH
		frontLeftX = float32(activePos) * (stackSpineWidth + stackSpineGap)
		frontTopY = 0
	default:
		totalW = stackW
		totalH = float32(occludedCnt)*canvasStackStripH + activeH
		frontLeftX = 0
		frontTopY = float32(activePos) * canvasStackStripH
	}

	for _, idx := range memberIdx {
		cv.Windows[idx].X = stackX
		cv.Windows[idx].Y = stackY
		cv.Windows[idx].W = stackW
		cv.Windows[idx].H = activeH
	}

	if !isCanvasWorldRectVisible(*cv, vw, vh, stackX, stackY, totalW, totalH) {
		return "", "", ""
	}

	frontSess := m.workspaceFindSessionByID(frontW.SessionID)
	if frontSess == nil {
		return "", "", ""
	}
	_, _, activeSub := m.cardTabSessions(frontSess)
	if activeSub == nil {
		activeSub = frontSess
	}
	frontW.Title = activeSub.displayTitle()

	stackRoot := ui.Box(c.Key("cv-stack-" + stackKey)).Absolute().Left(stackX).Top(stackY).
		Width(totalW).Height(totalH).ZIndex(10 + frontW.Z)

	stackRoot.Children(func() {
		if showCanvasLayerBar {
			ui.ScrollHorizontal(c.Key("cv-lbar-scr-" + stackKey)).Absolute().Left(0).Top(0).Width(totalW).Height(26).ZIndex(105).Children(func() {
				ui.Row(c.Key("cv-lbar-" + stackKey)).Height(24).Gap(4).AlignItems(ui.Center).Children(func() {
					for pos, wi := range memberIdx {
						w := &cv.Windows[wi]
						sess := m.workspaceFindSessionByID(w.SessionID)
						if sess == nil {
							continue
						}
						tabs, _, dispSess := m.cardTabSessions(sess)
						if dispSess == nil {
							dispSess = sess
						}
						hasAlert := m.cardHasExplicitAlert(sess)
						isCur := pos == activePos
						pill := ui.ButtonBase(c.Key("cv-lpill-"+w.ID)).Height(23).Padding(0, 8).Radius(6).
							AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(dispSess.displayTitle()).Shrink(0)
						if isCur {
							pill.Background(p.Accent).Border(1, p.Accent).Shadow(0, 2, 6, 0, p.Accent.Alpha(0.28))
						} else if pill.Hovered() {
							pill.Background(p.CardHover).Border(1, p.BorderStrong)
						} else if hasAlert {
							pill.Background(p.Card).Border(1, p.Warning.Alpha(0.52))
						} else {
							pill.Background(p.Card.Alpha(0.88)).Border(1, p.Border)
						}
						pill.Children(func() {
							if hasAlert && !isCur {
								ui.Icon(c, uikit.IconBell).Size(9.5, 9.5).TextColor(p.Warning).Shrink(0)
							} else {
								dotCol := m.workspaceTerminalStatusDot(p, dispSess)
								if isCur {
									dotCol = p.AccentText
									if !dispSess.hasRunningPane() {
										dotCol = p.AccentText.Alpha(0.55)
									}
								}
								ui.Box(c).Size(5.5, 5.5).Radius(99).Background(dotCol).Shrink(0)
							}
							numCol := p.TextMuted
							fg := p.TextSecondary
							fw := 500
							if isCur {
								numCol = p.AccentText.Alpha(0.85)
								fg = p.AccentText
								fw = 700
							} else if hasAlert {
								numCol = p.Warning
								fg = p.Text
								fw = 600
							}
							ui.Text(c, fmt.Sprintf("#%d", pos+1)).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(numCol).SingleLine()
							ui.Text(c, dispSess.displayTitle()).FontSize(p.FS(10)).FontWeight(p.FW(fw)).TextColor(fg).MaxWidth(140).SingleLine()
							if len(tabs) > 1 {
								if isCur {
									uikit.RenderTinyTag(c, p, p.AccentText.Alpha(0.22), p.AccentText, i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": len(tabs)}))
								} else {
									uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": len(tabs)}))
								}
							}
						})
						if pill.Clicked() {
							m.promoteCanvasStackCard(w.ID)
						}
					}
				})
			})
		}

		switch style {
		case codews.StackStyleCascade:
			for pos := casStart; pos < casEnd; pos++ {
				if pos == activePos {
					continue
				}
				wi := memberIdx[pos]
				relPos := pos
				w := &cv.Windows[wi]
				sess := m.workspaceFindSessionByID(w.SessionID)
				if sess == nil {
					continue
				}
				w.Title = sess.displayTitle()
				titleAtBottom := pos > activePos
				z := 10 + pos - casStart
				if pos > activePos {
					z = 90 - (pos - activePos)
				}
				shell := ui.ButtonBase(c.Key("cv-cas-" + w.ID)).Absolute().
					Left(float32(relPos) * casStepX).
					Top(barOffY + float32(relPos)*casStepY).
					Width(stackW).Height(activeH).ZIndex(z)
				clicked, closed := m.renderStackCascadeOccludedContent(c, p, "cv-cas-"+w.ID, sess, pos+1, titleAtBottom, shell)
				if closed {
					closeWinID = w.ID
				} else if clicked {
					m.promoteCanvasStackCard(w.ID)
				}
			}

		case codews.StackStyleSpine:
			curX := float32(0)
			for pos, wi := range memberIdx {
				if pos == activePos {
					curX += stackW + stackSpineGap
					continue
				}
				w := &cv.Windows[wi]
				sess := m.workspaceFindSessionByID(w.SessionID)
				if sess == nil {
					continue
				}
				w.Title = sess.displayTitle()
				spBox := ui.Box(c.Key("cv-sp-wrap-" + w.ID)).Absolute().
					Left(curX).Top(0).Width(stackSpineWidth).Height(activeH).ZIndex(pos + 1)
				spBox.Children(func() {
					clicked, closed := m.renderStackSpineStrip(c, p, "cv-sp-"+w.ID, sess, pos+1, true)
					if closed {
						closeWinID = w.ID
					} else if clicked {
						m.promoteCanvasStackCard(w.ID)
					}
				})
				curX += stackSpineWidth + stackSpineGap
			}

		default:
			curY := float32(0)
			for pos, wi := range memberIdx {
				if pos == activePos {
					curY += activeH
					continue
				}
				w := &cv.Windows[wi]
				sess := m.workspaceFindSessionByID(w.SessionID)
				if sess == nil {
					continue
				}
				w.Title = sess.displayTitle()
				hasAlert := m.cardHasExplicitAlert(sess)
				bg := p.SurfaceSub
				borderCol := p.BorderStrong
				if hasAlert {
					borderCol = p.Warning.Alpha(0.52)
				}
				strip := ui.ButtonBase(c.Key("cv-strip-"+w.ID)).Absolute().Left(0).Top(curY).
					Width(stackW).Height(canvasStackStripH).Padding(0, 10).
					Radius(8).Background(bg).Border(1.2, borderCol).
					AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(w.Title).ZIndex(pos + 1)
				if strip.Hovered() {
					strip.Background(p.CardHover).Border(1.2, p.AccentBorder)
				}
				strip.Children(func() {
					ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, sess)).Shrink(0)
					ui.Text(c, fmt.Sprintf("#%d", pos+1)).FontSize(p.FS(10)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
					if isSessionWSL(sess) {
						uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, "WSL")
					} else {
						uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, "Win")
					}
					ui.Text(c, w.Title).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
					if tail := terminalTailPreviewLines(sess, 1); len(tail) > 0 {
						ui.Text(c, tail[0]).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).
							Direction(ui.LeftToRight).Grow(1).SingleLine()
					} else {
						ui.Spacer(c)
					}
					if hasAlert {
						m.renderGentleAlertTag(c, p)
					}
					ui.Text(c, i18n.T("t_codews_canvas_stack_bring_front")).FontSize(p.FS(10)).TextColor(p.Accent).SingleLine()
				})
				if strip.Clicked() {
					m.promoteCanvasStackCard(w.ID)
				}
				curY += canvasStackStripH
			}
		}

		isFocusedCard := m.codeWS.CanvasFocusedWinID == frontW.ID
		borderCol := p.BorderStrong
		borderW := float32(1.4)
		topAccentCol := p.Accent.Alpha(0.45)
		if isFocusedCard {
			borderCol = p.AccentBorder
			topAccentCol = p.Accent
		}

		frontBox := ui.Box(c.Key("cv-win-"+frontW.ID)).Absolute().Left(frontLeftX).Top(frontTopY).
			Width(stackW).Height(activeH).Radius(10).Background(p.Canvas).
			Border(borderW, borderCol).Shadow(0, 10, 28, 0, p.ShadowCard).Clip().ZIndex(100)

		frontBox.Children(func() {
			ui.Column(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
				ui.Box(c).FillWidth().Height(2).Background(topAccentCol).Shrink(0)
				titleBar := ui.Row(c.Key("cv-whdr-"+frontW.ID)).Unselectable().Height(33).Shrink(0).Padding(0, 9).Gap(5).
					AlignItems(ui.Center).Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Cursor(ui.CursorMove)
				if titleBar.Pressed() {
					m.codeWS.CanvasPanHandle.Focus(c)
				}
				if dx, dy, ok := titleBar.Dragged(); ok {
					m.raiseCanvasWindow(frontW.ID)
					if dx != 0 || dy != 0 {
						newX := stackX + dx
						newY := stackY + dy
						newFolder := frontW.FolderID
						cx, cy := newX+stackW/2, newY+totalH/2
						for _, z := range cv.Zones {
							if cx >= z.X && cx <= z.X+z.W && cy >= z.Y && cy <= z.Y+z.H {
								newFolder = z.FolderID
								break
							}
						}
						for _, idx := range memberIdx {
							cv.Windows[idx].X = newX
							cv.Windows[idx].Y = newY
							cv.Windows[idx].FolderID = newFolder
						}
						m.markCanvasDirty()
					}
				}
				if titleBar.DoubleClicked() {
					m.raiseCanvasWindow(frontW.ID)
					m.flyCanvasToRect(stackX, stackY, stackW, totalH, 1.0)
				}

				titleBar.Children(func() {
					ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, activeSub)).Shrink(0)
					if len(memberIdx) > 1 {
						uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("#%d", activePos+1))
						uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary,
							i18n.Tf("t_codews_canvas_stack_badge", i18n.Args{"count": len(memberIdx)}))
					}
					if tid := m.renderCardHeaderTabArea(c, p, "cv-front-"+frontW.ID, frontSess); tid != "" {
						closeTabID = tid
					}

					if len(memberIdx) > 1 {
						if uikit.RenderPillButton(c, p, "cv-pop-"+frontW.ID, uikit.IconExternalLink, i18n.T("t_codews_canvas_stack_pop"), false) {
							popWinID = frontW.ID
						}
					}
					if uikit.RenderPillButton(c, p, "cv-wfoc-"+frontW.ID, uikit.IconMaximize, i18n.T("t_codews_canvas_focus_100"), false) {
						m.raiseCanvasWindow(frontW.ID)
						m.flyCanvasToRect(stackX, stackY, stackW, totalH, 1.0)
					}
				})

				winBody := ui.Column(c.Key("cv-wbody-" + frontW.ID)).Grow(1).MinWidth(0).MinHeight(0)
				if winBody.FocusWithin() {
					*frameInputFocused = true
					m.codeWS.CanvasFocusedWinID = frontW.ID
					if frontW.StackGroup != "" {
						m.codeWS.CanvasFocusedStack = frontW.FolderID + "::" + frontW.StackGroup
					}
				}
				winBody.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputZoom {
						return false
					}
					if ev.Kind == ui.InputScroll {
						if ev.Mods&(ui.Ctrl|ui.Super) != 0 {
							return false
						}
						return true
					}
					return false
				})
				winBody.Children(func() {
					if zoom < 0.42 {
						lines := terminalTailPreviewLines(activeSub, 4)
						ui.Column(c).Grow(1).Padding(12).Gap(5).Children(func() {
							for _, ln := range lines {
								ui.Text(c, ln).FontSize(p.FS(13)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
							}
						})
					} else if activeSub.Root != nil {
						m.renderTerminalSplitNode(c, p, activeSub, activeSub.Root)
					}
				})
			})

			grip := ui.Box(c.Key("cv-resize-"+frontW.ID)).Absolute().Right(0).Bottom(0).Size(18, 18).
				Cursor(ui.CursorResizeNWSE).ZIndex(5)
			gripCol := p.TextMuted.Alpha(0.55)
			grip.Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.Line(r.X+6, r.Y+15, r.X+15, r.Y+6, 1.5, gripCol)
				pt.Line(r.X+11, r.Y+15, r.X+15, r.Y+11, 1.5, gripCol)
			})
			if dx, dy, ok := grip.Dragged(); ok && (dx != 0 || dy != 0) {
				m.raiseCanvasWindow(frontW.ID)
				nextW := max(float32(340), min(float32(1400), stackW+dx))
				nextH := max(float32(220), min(float32(1000), activeH+dy))
				for _, idx := range memberIdx {
					cv.Windows[idx].W = nextW
					cv.Windows[idx].H = nextH
				}
				m.markCanvasDirty()
			}
		})
	})
	return closeWinID, closeTabID, popWinID
}

func (m *Module) renderCanvasFreeWindow(c *ui.Context, p uikit.Palette, wi int, zoom, vw, vh float32, frameInputFocused *bool) (closeWinID, closeTabID, snapWinID string) {
	cv := &m.codeWS.Data.Canvas
	w := &cv.Windows[wi]
	if w.W < 300 {
		w.W = 300
	}
	if w.H < 200 {
		w.H = 200
	}

	if !isCanvasWorldRectVisible(*cv, vw, vh, w.X, w.Y, w.W, w.H) {
		return "", "", ""
	}

	var termSess, activeSub *embeddedTermSession
	if w.Kind == "term" {
		termSess = m.workspaceFindSessionByID(w.SessionID)
		if termSess == nil {
			return "", "", ""
		}
		_, _, activeSub = m.cardTabSessions(termSess)
		if activeSub == nil {
			activeSub = termSess
		}
		w.Title = activeSub.displayTitle()
	}

	isFocusedFree := m.codeWS.CanvasFocusedWinID == w.ID
	freeHasAlert := termSess != nil && m.cardHasExplicitAlert(termSess)
	borderCol := p.BorderStrong
	borderW := float32(1.2)
	if isFocusedFree {
		borderCol = p.AccentBorder
		borderW = 1.5
	} else if freeHasAlert {
		borderCol = p.Warning.Alpha(0.55)
		borderW = 1.4
	}
	headBg := p.Card

	winBox := ui.Box(c.Key("cv-win-"+w.ID)).Absolute().Left(w.X).Top(w.Y).Width(w.W).Height(w.H).
		Radius(10).Background(p.Canvas).Border(borderW, borderCol).
		Shadow(0, 8, 24, 0, p.ShadowCard).Clip().ZIndex(10 + w.Z)

	winBox.Children(func() {
		ui.Column(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
			titleBar := ui.Row(c.Key("cv-whdr-"+w.ID)).Unselectable().Height(34).Shrink(0).Padding(0, 9).Gap(5).
				AlignItems(ui.Center).Background(headBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Cursor(ui.CursorMove)
			if titleBar.Pressed() {
				m.codeWS.CanvasPanHandle.Focus(c)
			}
			if dx, dy, ok := titleBar.Dragged(); ok {
				m.raiseCanvasWindow(w.ID)
				if dx != 0 || dy != 0 {
					w.X += dx
					w.Y += dy
					cx, cy := w.X+w.W/2, w.Y+w.H/2
					for _, z := range cv.Zones {
						if cx >= z.X && cx <= z.X+z.W && cy >= z.Y && cy <= z.Y+z.H {
							w.FolderID = z.FolderID
							break
						}
					}
					m.markCanvasDirty()
				}
			}
			if titleBar.DoubleClicked() {
				m.raiseCanvasWindow(w.ID)
				m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 1.0)
			}

			titleBar.Children(func() {
				if w.Kind == "term" {
					ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, activeSub)).Shrink(0)
					if tid := m.renderCardHeaderTabArea(c, p, "cv-free-"+w.ID, termSess); tid != "" {
						closeTabID = tid
					}
					if uikit.RenderPillButton(c, p, "cv-snap-"+w.ID, uikit.IconLayers, i18n.T("t_codews_canvas_stack_snap"), false) {
						snapWinID = w.ID
					}
					if uikit.RenderPillButton(c, p, "cv-wfoc-"+w.ID, uikit.IconMaximize, i18n.T("t_codews_canvas_focus_100"), false) {
						m.raiseCanvasWindow(w.ID)
						m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 1.0)
					}
				} else {
					ui.Icon(c, uikit.IconEdit).Size(13, 13).TextColor(p.Warning).Shrink(0)
					ui.Text(c, firstNonEmpty(w.Title, w.Kind)).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
					if uikit.RenderPillButton(c, p, "cv-wfoc-"+w.ID, uikit.IconMaximize, i18n.T("t_codews_canvas_focus_100"), false) {
						m.raiseCanvasWindow(w.ID)
						m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 1.0)
					}
					cls := ui.ButtonBase(c.Key("cv-wcls-"+w.ID)).Size(20, 20).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
					if cls.Hovered() {
						cls.Background(p.DangerSoft)
					}
					cls.Children(func() {
						ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
					})
					if cls.Clicked() {
						closeWinID = w.ID
					}
				}
			})

			winBody := ui.Column(c.Key("cv-wbody-" + w.ID)).Grow(1).MinWidth(0).MinHeight(0)
			if winBody.FocusWithin() {
				*frameInputFocused = true
			}
			winBody.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputZoom {
					return false
				}
				if ev.Kind == ui.InputScroll {
					if ev.Mods&(ui.Ctrl|ui.Super) != 0 {
						return false
					}
					return true
				}
				return false
			})

			winBody.Children(func() {
				if w.Kind == "term" {
					if zoom < 0.42 {
						lines := terminalTailPreviewLines(activeSub, 4)
						ui.Column(c).Grow(1).Padding(12).Gap(5).Children(func() {
							for _, ln := range lines {
								ui.Text(c, ln).FontSize(p.FS(13)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
							}
						})
					} else if activeSub.Root != nil {
						m.renderTerminalSplitNode(c, p, activeSub, activeSub.Root)
					}
				} else {
					prevNote := w.NoteText
					ui.Column(c).Grow(1).MinHeight(0).Padding(10).Background(p.WarningSoft.Alpha(0.35)).Children(func() {
						ui.TextInputBase(c.Key("cv-note-inp-"+w.ID), &w.NoteText).Multiline(true).
							Grow(1).FillWidth().FontSize(p.FS(12.5)).TextColor(p.Text).
							Placeholder(i18n.T("t_codews_canvas_note_placeholder")).Label(w.Title)
					})
					if w.NoteText != prevNote {
						m.markCanvasDirty()
					}
				}
			})
		})

		grip := ui.Box(c.Key("cv-resize-"+w.ID)).Absolute().Right(0).Bottom(0).Size(18, 18).
			Cursor(ui.CursorResizeNWSE).ZIndex(5)
		gripCol := p.TextMuted.Alpha(0.55)
		grip.Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Line(r.X+6, r.Y+15, r.X+15, r.Y+6, 1.5, gripCol)
			pt.Line(r.X+11, r.Y+15, r.X+15, r.Y+11, 1.5, gripCol)
		})
		if dx, dy, ok := grip.Dragged(); ok && (dx != 0 || dy != 0) {
			m.raiseCanvasWindow(w.ID)
			w.W = max(float32(320), min(float32(1400), w.W+dx))
			w.H = max(float32(220), min(float32(1050), w.H+dy))
			m.markCanvasDirty()
		}
	})
	return closeWinID, closeTabID, snapWinID
}

func (m *Module) renderCanvasMinimap(c *ui.Context, p uikit.Palette) {
	cv := &m.codeWS.Data.Canvas
	const (
		mmW   = float32(220)
		mmH   = float32(140)
		mmPad = float32(10)
	)

	minX, minY := float32(0), float32(0)
	maxX, maxY := float32(2400), float32(1300)
	for _, z := range cv.Zones {
		if z.X < minX {
			minX = z.X
		}
		if z.Y < minY {
			minY = z.Y
		}
		if z.X+z.W > maxX {
			maxX = z.X + z.W
		}
		if z.Y+z.H > maxY {
			maxY = z.Y + z.H
		}
	}
	for _, w := range cv.Windows {
		if w.X < minX {
			minX = w.X
		}
		if w.Y < minY {
			minY = w.Y
		}
		if w.X+w.W > maxX {
			maxX = w.X + w.W
		}
		if w.Y+w.H > maxY {
			maxY = w.Y + w.H
		}
	}
	worldW := max(float32(600), maxX-minX+120)
	worldH := max(float32(400), maxY-minY+120)
	scaleX := (mmW - mmPad*2) / worldW
	scaleY := (mmH - mmPad*2) / worldH
	mmScale := min(scaleX, scaleY)

	mmBox := ui.Box(c.Key("cws-canvas-minimap")).Absolute().Right(12).Bottom(12).Width(mmW).Height(mmH).
		Cursor(ui.CursorPointer).ZIndex(30)
	uikit.StyleFloatingPanel(mmBox, p, 10, true)

	zonesSnap := append([]codews.CanvasZone(nil), cv.Zones...)
	type minimapWinSnap struct {
		X, Y, W, H float32
		Color      ui.Color
	}
	winsSnap := make([]minimapWinSnap, 0, len(cv.Windows))
	for _, w := range cv.Windows {
		col := p.Cyan
		if w.Kind == "term" {
			if ts := m.workspaceFindSessionByID(w.SessionID); ts != nil {
				if m.cardHasExplicitAlert(ts) {
					col = p.Warning
				} else if !isSessionWSL(ts) {
					col = p.Accent
				}
			}
		} else {
			col = p.Warning
		}
		winsSnap = append(winsSnap, minimapWinSnap{
			X: w.X, Y: w.Y, W: w.W, H: w.H, Color: col,
		})
	}
	vw := max(float32(300), m.codeWS.CanvasViewportW)
	vh := max(float32(200), m.codeWS.CanvasViewportH)
	zNow := clampCanvasZoom(cv.Zoom)
	vpWorldX := -cv.CamX / zNow
	vpWorldY := -cv.CamY / zNow
	vpWorldW := vw / zNow
	vpWorldH := vh / zNow

	mmBox.Draw(func(pt *ui.Painter, r ui.Rect) {
		toRect := func(wx, wy, ww, wh float32) ui.Rect {
			return ui.Rect{
				X: r.X + mmPad + (wx-minX)*mmScale,
				Y: r.Y + mmPad + (wy-minY)*mmScale,
				W: max(float32(3), ww*mmScale),
				H: max(float32(3), wh*mmScale),
			}
		}
		for _, z := range zonesSnap {
			acc, soft := canvasZoneColors(p, z.ColorTag)
			zr := toRect(z.X, z.Y, z.W, z.H)
			pt.Fill(zr, soft, 3)
			pt.Stroke(zr, acc.Alpha(0.75), 3, 1)
		}
		for _, w := range winsSnap {
			wr := toRect(w.X, w.Y, w.W, w.H)
			pt.Fill(wr, w.Color.Alpha(0.75), 2)
		}
		vr := toRect(vpWorldX, vpWorldY, vpWorldW, vpWorldH)
		pt.Fill(vr, p.Accent.Alpha(0.10), 2)
		pt.Stroke(vr, p.Accent, 2, 1.5)
	})

	if px, py, ok := mmBox.PointerPosition(); ok && (mmBox.Clicked() || mmBox.Pressed()) {
		targetWorldX := minX + (px-mmPad)/mmScale
		targetWorldY := minY + (py-mmPad)/mmScale
		cv.CamX = vw/2 - targetWorldX*zNow
		cv.CamY = vh/2 - targetWorldY*zNow
		m.markCanvasDirty()
	}
}
