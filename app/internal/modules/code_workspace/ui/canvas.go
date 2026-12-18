package ui

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var canvasZonePaletteOrder = []string{"blue", "emerald", "violet", "amber", "cyan"}

const (
	canvasBaseZoneW    = float32(1240)
	canvasBaseZoneH    = float32(560)
	canvasZoneGapX     = float32(84)
	canvasZoneGapY     = float32(84)
	canvasStackStripH  = float32(34)
	canvasTermDefaultW    = float32(580)
	canvasTermDefaultH    = float32(360)
	canvasCullMarginPx    = float32(140)
	canvasSpatialCellSize = float32(1024)
	canvasSaveDebounce    = 450 * time.Millisecond
)

func canvasZoneColors(p uikit.Palette, tag string) (accent mygostyle.Color, soft mygostyle.Color) {
	switch tag {
	case "emerald":
		return p.Success, p.SuccessSoft
	case "violet":
		return mygostyle.Hex("#8B5CF6"), mygostyle.Hex("#8B5CF6").Alpha(0.12)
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

func (m *Module) canvasPoseSignal() *ui.Signal[uint64] {
	if m.codeWS.CanvasPoseRev == nil {
		m.codeWS.CanvasPoseRev = ui.NewSignal[uint64](0)
	}
	return m.codeWS.CanvasPoseRev
}

func (m *Module) canvasGeomSignal() *ui.Signal[uint64] {
	if m.codeWS.CanvasGeomRev == nil {
		m.codeWS.CanvasGeomRev = ui.NewSignal[uint64](0)
	}
	return m.codeWS.CanvasGeomRev
}

func (m *Module) canvasZoomedOutSignal() *ui.Signal[bool] {
	if m.codeWS.CanvasZoomedOut == nil {
		m.codeWS.CanvasZoomedOut = ui.NewSignal(clampCanvasZoom(m.codeWS.Data.Canvas.Zoom) < 0.42)
	}
	return m.codeWS.CanvasZoomedOut
}

func (m *Module) bumpCanvasPose() {
	sig := m.canvasPoseSignal()
	sig.Set(sig.Peek() + 1)
	zSig := m.canvasZoomedOutSignal()
	if next := clampCanvasZoom(m.codeWS.Data.Canvas.Zoom) < 0.42; zSig.Peek() != next {
		zSig.Set(next)
	}
	uikit.MarkScopedUpdate()
}

func (m *Module) bumpCanvasGeom() {
	sig := m.canvasGeomSignal()
	sig.Set(sig.Peek() + 1)
	m.invalidateCanvasIndex()
	m.bumpCanvasPose()
}

func (m *Module) scheduleCanvasDebouncedSave() {
	if !m.writable() || m.isDemo() {
		return
	}
	due := time.Now().Add(canvasSaveDebounce)
	m.codeWS.CanvasDirty = true
	m.codeWS.CanvasSaveDue = due
	m.canvasSaveDueNano.Store(due.UnixNano())
}

func (m *Module) markCanvasDirty() {
	m.bumpCanvasPose()
	m.scheduleCanvasDebouncedSave()
}

func (m *Module) markCanvasGeomDirty() {
	m.bumpCanvasGeom()
	m.scheduleCanvasDebouncedSave()
}

type canvasGridCell struct {
	x, y int32
}

type canvasStackIndexEntry struct {
	key       string
	memberIdx []int
	maxZ      int
	minX      float32
	minY      float32
	maxX      float32
	maxY      float32
}

type canvasIndexCache struct {
	valid       bool
	uiRev       uint64
	canvasRev   uint64
	geomRev     uint64
	stackStyle  codews.StackStyle
	zoneLen     int
	winLen      int
	firstZoneID string
	lastZoneID  string
	firstWinID  string
	lastWinID   string

	zoneByFolder map[string]int
	winByID      map[string]int
	stacksByKey  map[string]*canvasStackIndexEntry
	stackKeys    []string
	freeWinIdx   []int
	freeWinIDs   []string

	zoneGrid        map[canvasGridCell][]int
	zoneOversized   []int
	stackGrid       map[canvasGridCell][]int
	stackOversized  []int
	freeGrid        map[canvasGridCell][]int
	freeOversized   []int

	boundsMinX float32
	boundsMinY float32
	boundsMaxX float32
	boundsMaxY float32

	sessByID      map[string]*embeddedTermSession
	sessLen       int
	sessFirst     *embeddedTermSession
	sessLast      *embeddedTermSession

	queryMark uint32
	seenMark  []uint32
	ordScratch []int
}

func (m *Module) invalidateCanvasIndex() {
	m.codeWS.canvasIdx.valid = false
}

func canvasCellCoord(v float32) int32 {
	return int32(math.Floor(float64(v / canvasSpatialCellSize)))
}

func insertCanvasGridBox(grid map[canvasGridCell][]int, oversized *[]int, ord int, minX, minY, maxX, maxY float32) {
	gx0 := canvasCellCoord(minX)
	gx1 := canvasCellCoord(maxX)
	gy0 := canvasCellCoord(minY)
	gy1 := canvasCellCoord(maxY)
	if gx1-gx0 > 32 || gy1-gy0 > 32 {
		*oversized = append(*oversized, ord)
		return
	}
	for gy := gy0; gy <= gy1; gy++ {
		for gx := gx0; gx <= gx1; gx++ {
			cell := canvasGridCell{x: gx, y: gy}
			grid[cell] = append(grid[cell], ord)
		}
	}
}

func (m *Module) ensureCanvasSessionLookup() map[string]*embeddedTermSession {
	idx := &m.codeWS.canvasIdx
	sessions := m.term.Sessions
	var first, last *embeddedTermSession
	if len(sessions) > 0 {
		first = sessions[0]
		last = sessions[len(sessions)-1]
	}
	if idx.sessByID != nil && idx.sessLen == len(sessions) && idx.sessFirst == first && idx.sessLast == last {
		return idx.sessByID
	}
	if idx.sessByID == nil {
		idx.sessByID = make(map[string]*embeddedTermSession, len(sessions))
	} else {
		clear(idx.sessByID)
	}
	for _, s := range sessions {
		if s != nil && s.ID != "" {
			idx.sessByID[s.ID] = s
		}
	}
	idx.sessLen = len(sessions)
	idx.sessFirst = first
	idx.sessLast = last
	return idx.sessByID
}

func (m *Module) ensureCanvasIndex() *canvasIndexCache {
	cv := &m.codeWS.Data.Canvas
	idx := &m.codeWS.canvasIdx
	uiRev := uikit.UIRev().Peek()
	cRev := m.canvasRev.Peek()
	gRev := uint64(0)
	if m.codeWS.CanvasGeomRev != nil {
		gRev = m.codeWS.CanvasGeomRev.Peek()
	}
	st := m.effectiveStackStyle()
	zLen := len(cv.Zones)
	wLen := len(cv.Windows)
	var firstZ, lastZ, firstW, lastW string
	if zLen > 0 {
		firstZ = cv.Zones[0].FolderID
		lastZ = cv.Zones[zLen-1].FolderID
	}
	if wLen > 0 {
		firstW = cv.Windows[0].ID
		lastW = cv.Windows[wLen-1].ID
	}
	if idx.valid &&
		idx.uiRev == uiRev &&
		idx.canvasRev == cRev &&
		idx.geomRev == gRev &&
		idx.stackStyle == st &&
		idx.zoneLen == zLen &&
		idx.winLen == wLen &&
		idx.firstZoneID == firstZ &&
		idx.lastZoneID == lastZ &&
		idx.firstWinID == firstW &&
		idx.lastWinID == lastW {
		return idx
	}

	idx.valid = true
	idx.uiRev = uiRev
	idx.canvasRev = cRev
	idx.geomRev = gRev
	idx.stackStyle = st
	idx.zoneLen = zLen
	idx.winLen = wLen
	idx.firstZoneID = firstZ
	idx.lastZoneID = lastZ
	idx.firstWinID = firstW
	idx.lastWinID = lastW

	if idx.zoneByFolder == nil {
		idx.zoneByFolder = make(map[string]int, zLen)
	} else {
		clear(idx.zoneByFolder)
	}
	if idx.winByID == nil {
		idx.winByID = make(map[string]int, wLen)
	} else {
		clear(idx.winByID)
	}
	if idx.stacksByKey == nil {
		idx.stacksByKey = make(map[string]*canvasStackIndexEntry)
	} else {
		clear(idx.stacksByKey)
	}
	if idx.zoneGrid == nil {
		idx.zoneGrid = make(map[canvasGridCell][]int, zLen)
	} else {
		clear(idx.zoneGrid)
	}
	if idx.stackGrid == nil {
		idx.stackGrid = make(map[canvasGridCell][]int)
	} else {
		clear(idx.stackGrid)
	}
	if idx.freeGrid == nil {
		idx.freeGrid = make(map[canvasGridCell][]int, wLen)
	} else {
		clear(idx.freeGrid)
	}
	idx.stackKeys = idx.stackKeys[:0]
	idx.freeWinIdx = idx.freeWinIdx[:0]
	idx.freeWinIDs = idx.freeWinIDs[:0]
	idx.zoneOversized = idx.zoneOversized[:0]
	idx.stackOversized = idx.stackOversized[:0]
	idx.freeOversized = idx.freeOversized[:0]

	minX, minY := float32(0), float32(0)
	maxX, maxY := float32(2400), float32(1300)

	for zi := range cv.Zones {
		z := &cv.Zones[zi]
		idx.zoneByFolder[z.FolderID] = zi
		insertCanvasGridBox(idx.zoneGrid, &idx.zoneOversized, zi, z.X, z.Y, z.X+z.W, z.Y+z.H)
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

	for wi := range cv.Windows {
		w := &cv.Windows[wi]
		idx.winByID[w.ID] = wi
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
		if w.Kind == "term" && w.StackGroup != "" {
			sk := w.FolderID + "::" + w.StackGroup
			ent := idx.stacksByKey[sk]
			if ent == nil {
				ent = &canvasStackIndexEntry{key: sk, maxZ: w.Z}
				idx.stacksByKey[sk] = ent
				idx.stackKeys = append(idx.stackKeys, sk)
			} else if w.Z > ent.maxZ {
				ent.maxZ = w.Z
			}
			ent.memberIdx = append(ent.memberIdx, wi)
		} else {
			idx.freeWinIdx = append(idx.freeWinIdx, wi)
		}
	}

	sort.SliceStable(idx.stackKeys, func(i, j int) bool {
		return idx.stacksByKey[idx.stackKeys[i]].maxZ < idx.stacksByKey[idx.stackKeys[j]].maxZ
	})
	for ord, sk := range idx.stackKeys {
		ent := idx.stacksByKey[sk]
		if len(ent.memberIdx) == 0 {
			continue
		}
		frontIdx := ent.memberIdx[len(ent.memberIdx)-1]
		bestZ := -1
		for _, wi := range ent.memberIdx {
			if cv.Windows[wi].Z >= bestZ {
				bestZ = cv.Windows[wi].Z
				frontIdx = wi
			}
		}
		frontW := &cv.Windows[frontIdx]
		stackX, stackY := cv.Windows[ent.memberIdx[0]].X, cv.Windows[ent.memberIdx[0]].Y
		stackW := max(float32(340), frontW.W)
		activeH := max(float32(220), frontW.H)
		if frontW.W < 340 {
			stackW = canvasTermDefaultW
		}
		if frontW.H < 220 {
			activeH = canvasTermDefaultH
		}
		cnt := len(ent.memberIdx)
		barOffY := float32(0)
		if cnt > 1 {
			barOffY = 28
		}
		totalW, totalH := stackW, barOffY+activeH
		switch st {
		case codews.StackStyleCascade:
			occ := min(cnt-1, stackCascadeMaxCanvas-1)
			totalW = stackW + float32(occ)*stackCascadeStepX
			totalH = barOffY + activeH + float32(occ)*stackCascadeStepY
		case codews.StackStyleSpine:
			occ := min(cnt-1, maxVisibleCanvasSpines-1)
			totalW = stackW + float32(occ)*(stackSpineWidth+stackSpineGap)
			totalH = barOffY + activeH
		default:
			occ := min(cnt-1, maxVisibleCanvasStrips-1)
			totalW = stackW
			totalH = barOffY + float32(occ)*canvasStackStripH + activeH
		}
		ent.minX = stackX
		ent.minY = stackY
		ent.maxX = stackX + totalW
		ent.maxY = stackY + totalH
		insertCanvasGridBox(idx.stackGrid, &idx.stackOversized, ord, ent.minX, ent.minY, ent.maxX, ent.maxY)
	}

	sort.SliceStable(idx.freeWinIdx, func(i, j int) bool {
		return cv.Windows[idx.freeWinIdx[i]].Z < cv.Windows[idx.freeWinIdx[j]].Z
	})
	for ord, wi := range idx.freeWinIdx {
		w := &cv.Windows[wi]
		idx.freeWinIDs = append(idx.freeWinIDs, w.ID)
		ww := max(float32(300), w.W)
		wh := max(float32(200), w.H)
		insertCanvasGridBox(idx.freeGrid, &idx.freeOversized, ord, w.X, w.Y, w.X+ww, w.Y+wh)
	}

	idx.boundsMinX = minX
	idx.boundsMinY = minY
	idx.boundsMaxX = maxX
	idx.boundsMaxY = maxY
	return idx
}

func (idx *canvasIndexCache) nextQueryMark(total int) uint32 {
	if cap(idx.seenMark) < total {
		idx.seenMark = make([]uint32, total)
		idx.queryMark = 1
		return 1
	}
	idx.seenMark = idx.seenMark[:total]
	idx.queryMark++
	if idx.queryMark == 0 {
		clear(idx.seenMark)
		idx.queryMark = 1
	}
	return idx.queryMark
}

func sortIntsSmall(a []int) {
	if len(a) <= 1 {
		return
	}
	if len(a) <= 24 {
		for i := 1; i < len(a); i++ {
			v := a[i]
			j := i - 1
			for j >= 0 && a[j] > v {
				a[j+1] = a[j]
				j--
			}
			a[j+1] = v
		}
		return
	}
	sort.Ints(a)
}

func (idx *canvasIndexCache) collectVisibleOrds(
	grid map[canvasGridCell][]int,
	oversized []int,
	total int,
	gx0, gy0, gx1, gy1 int32,
	isVis func(ord int) bool,
) []int {
	if total == 0 {
		return nil
	}
	ords := idx.ordScratch[:0]
	cellCount := int64(gx1-gx0+1) * int64(gy1-gy0+1)
	if cellCount <= 64 && int64(total) > cellCount*2 {
		mark := idx.nextQueryMark(total)
		for _, ord := range oversized {
			if ord >= 0 && ord < total && idx.seenMark[ord] != mark {
				idx.seenMark[ord] = mark
				if isVis(ord) {
					ords = append(ords, ord)
				}
			}
		}
		for gy := gy0; gy <= gy1; gy++ {
			for gx := gx0; gx <= gx1; gx++ {
				for _, ord := range grid[canvasGridCell{x: gx, y: gy}] {
					if ord >= 0 && ord < total && idx.seenMark[ord] != mark {
						idx.seenMark[ord] = mark
						if isVis(ord) {
							ords = append(ords, ord)
						}
					}
				}
			}
		}
		sortIntsSmall(ords)
	} else {
		for ord := 0; ord < total; ord++ {
			if isVis(ord) {
				ords = append(ords, ord)
			}
		}
	}
	idx.ordScratch = ords
	return ords
}

type canvasVisibleVersions struct {
	zonesVer  uint64
	stacksVer uint64
	freeVer   uint64
}

type canvasVisibleTracker struct {
	zones         []string
	stacks        []string
	free          []string
	zonesVer      uint64
	stacksVer     uint64
	freeVer       uint64
	syncedOnce    bool
	lastSyncUIRev uint64
	lastSyncCRev  uint64
	lastSyncTRev  uint64
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m *Module) refreshVisibleCanvasTracker(tr *canvasVisibleTracker, vw, vh float32) canvasVisibleVersions {
	cv := m.codeWS.Data.Canvas
	idx := m.ensureCanvasIndex()

	if vw < 80 || vh < 80 {
		// Viewport not measured yet: fall back to full sets without dropping elements.
		changedZ := len(tr.zones) != len(cv.Zones)
		if !changedZ {
			for i := range cv.Zones {
				if tr.zones[i] != cv.Zones[i].FolderID {
					changedZ = true
					break
				}
			}
		}
		if changedZ {
			nextZ := make([]string, len(cv.Zones))
			for i := range cv.Zones {
				nextZ[i] = cv.Zones[i].FolderID
			}
			tr.zones = nextZ
			tr.zonesVer++
		}
		if !stringSlicesEqual(tr.stacks, idx.stackKeys) {
			tr.stacks = append([]string(nil), idx.stackKeys...)
			tr.stacksVer++
		}
		if !stringSlicesEqual(tr.free, idx.freeWinIDs) {
			tr.free = append([]string(nil), idx.freeWinIDs...)
			tr.freeVer++
		}
		return canvasVisibleVersions{zonesVer: tr.zonesVer, stacksVer: tr.stacksVer, freeVer: tr.freeVer}
	}

	z := clampCanvasZoom(cv.Zoom)
	visMinX := (-canvasCullMarginPx - cv.CamX) / z
	visMinY := (-canvasCullMarginPx - cv.CamY) / z
	visMaxX := (vw + canvasCullMarginPx - cv.CamX) / z
	visMaxY := (vh + canvasCullMarginPx - cv.CamY) / z
	gx0 := canvasCellCoord(visMinX)
	gy0 := canvasCellCoord(visMinY)
	gx1 := canvasCellCoord(visMaxX)
	gy1 := canvasCellCoord(visMaxY)

	// 1. Visible zones
	zOrds := idx.collectVisibleOrds(idx.zoneGrid, idx.zoneOversized, len(cv.Zones), gx0, gy0, gx1, gy1, func(zi int) bool {
		zn := &cv.Zones[zi]
		return isCanvasWorldRectVisible(cv, vw, vh, zn.X, zn.Y, zn.W, zn.H)
	})
	zonesChanged := len(zOrds) != len(tr.zones)
	if !zonesChanged {
		for i, zi := range zOrds {
			if tr.zones[i] != cv.Zones[zi].FolderID {
				zonesChanged = true
				break
			}
		}
	}
	if zonesChanged {
		next := make([]string, len(zOrds))
		for i, zi := range zOrds {
			next[i] = cv.Zones[zi].FolderID
		}
		tr.zones = next
		tr.zonesVer++
	}

	// 2. Visible terminal stacks
	sOrds := idx.collectVisibleOrds(idx.stackGrid, idx.stackOversized, len(idx.stackKeys), gx0, gy0, gx1, gy1, func(ord int) bool {
		ent := idx.stacksByKey[idx.stackKeys[ord]]
		return ent != nil && isCanvasWorldRectVisible(cv, vw, vh, ent.minX, ent.minY, ent.maxX-ent.minX, ent.maxY-ent.minY)
	})
	stacksChanged := len(sOrds) != len(tr.stacks)
	if !stacksChanged {
		for i, ord := range sOrds {
			if tr.stacks[i] != idx.stackKeys[ord] {
				stacksChanged = true
				break
			}
		}
	}
	if stacksChanged {
		next := make([]string, len(sOrds))
		for i, ord := range sOrds {
			next[i] = idx.stackKeys[ord]
		}
		tr.stacks = next
		tr.stacksVer++
	}

	// 3. Visible free / tiled windows
	fOrds := idx.collectVisibleOrds(idx.freeGrid, idx.freeOversized, len(idx.freeWinIdx), gx0, gy0, gx1, gy1, func(ord int) bool {
		w := &cv.Windows[idx.freeWinIdx[ord]]
		return isCanvasWorldRectVisible(cv, vw, vh, w.X, w.Y, max(float32(300), w.W), max(float32(200), w.H))
	})
	freeChanged := len(fOrds) != len(tr.free)
	if !freeChanged {
		for i, ord := range fOrds {
			if tr.free[i] != idx.freeWinIDs[ord] {
				freeChanged = true
				break
			}
		}
	}
	if freeChanged {
		next := make([]string, len(fOrds))
		for i, ord := range fOrds {
			next[i] = idx.freeWinIDs[ord]
		}
		tr.free = next
		tr.freeVer++
	}

	return canvasVisibleVersions{
		zonesVer:  tr.zonesVer,
		stacksVer: tr.stacksVer,
		freeVer:   tr.freeVer,
	}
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
	m.canvasSaveDueNano.Store(0)
	m.saveCodeWorkspaceNow()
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
	if cv.CodeSplitPercent <= 0 {
		cv.CodeSplitPercent = 38
	} else if cv.CodeSplitPercent < 15 {
		cv.CodeSplitPercent = 15
	} else if cv.CodeSplitPercent > 75 {
		cv.CodeSplitPercent = 75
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
	m.invalidateCanvasIndex()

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
	return m.findCanvasZoneByFolderID(folderID)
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
		stackGroup = m.canvasStackGroupForSession(z, s)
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
	cols := adaptiveCanvasTileColumns(termCnt + 1)
	col := termCnt % cols
	row := termCnt / cols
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
			w.StackGroup = m.canvasStackGroupForSession(z, sess)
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
			z := m.findCanvasZone(cv.Windows[i].FolderID)
			grp := m.canvasStackGroupForSession(z, sess)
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
	uikit.BatchUI(func() {
		m.raiseCanvasWindow(winID)
		m.markCanvasGeomDirty()
		m.canvasRev.Bump()
		m.termRev.Bump()
	})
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
	if ownerID := m.ownerFolderIDForSession(s); ownerID != "" {
		return ownerID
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
					if occ > stackCascadeMaxCanvas-1 {
						occ = stackCascadeMaxCanvas - 1
					}
					effW += float32(occ) * stackCascadeStepX
					effH += 28 + float32(occ)*stackCascadeStepY
				case codews.StackStyleSpine:
					if occ > maxVisibleCanvasSpines-1 {
						occ = maxVisibleCanvasSpines - 1
					}
					effW += float32(occ) * (stackSpineWidth + stackSpineGap)
					effH += 28
				default:
					if occ > maxVisibleCanvasStrips-1 {
						occ = maxVisibleCanvasStrips - 1
					}
					effH += 28 + float32(occ)*canvasStackStripH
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
					if occ > stackCascadeMaxCanvas-1 {
						occ = stackCascadeMaxCanvas - 1
					}
					effW += float32(occ) * stackCascadeStepX
				case codews.StackStyleSpine:
					if occ > maxVisibleCanvasSpines-1 {
						occ = maxVisibleCanvasSpines - 1
					}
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
		cols := adaptiveCanvasTileColumns(m.canvasZoneTermCount(folderID))
		termIdx := 0
		noteIdx := 0
		for i := range cv.Windows {
			w := &cv.Windows[i]
			if w.FolderID != folderID {
				continue
			}
			if w.Kind == "term" {
				col := termIdx % cols
				row := termIdx / cols
				termIdx++
				w.X = baseX + float32(col)*(canvasTermDefaultW+24)
				w.Y = baseY + float32(row)*(canvasTermDefaultH+20)
				w.W = canvasTermDefaultW
				w.H = canvasTermDefaultH
			} else {
				w.X = baseX + float32(cols)*(canvasTermDefaultW+24)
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
			hasTieOrHigher := false
			for j := range cv.Windows {
				if j != i && cv.Windows[j].Z >= cv.Windows[i].Z {
					hasTieOrHigher = true
					break
				}
			}
			if hasTieOrHigher {
				cv.Windows[i].Z = maxZ + 1
			}
			changed := hasTieOrHigher || m.codeWS.CanvasFocusedWinID != id
			m.codeWS.CanvasFocusedWinID = id
			if cv.Windows[i].Kind == "term" && cv.Windows[i].StackGroup != "" {
				stackKey := cv.Windows[i].FolderID + "::" + cv.Windows[i].StackGroup
				changed = changed || m.codeWS.CanvasFocusedStack != stackKey
				m.codeWS.CanvasFocusedStack = stackKey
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
				changed = changed || m.codeWS.ActiveTermID != actID || m.term.ActiveSessionID != actID
				m.codeWS.ActiveTermID = actID
				m.term.ActiveSessionID = actID
				if activeSess != nil {
					prevRadarRev := activeSess.RadarRevision
					m.markSessionSeen(activeSess)
					changed = changed || activeSess.RadarRevision != prevRadarRev
					if ap := activeSess.activePane(); ap != nil {
						ap.requestFocus()
					}
				}
			}
			if changed {
				uikit.BatchUI(func() {
					m.canvasRev.Bump()
					m.termRev.Bump()
				})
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

func (m *Module) requestRemoveCanvasWindow(winID string) {
	m.requestRemoveCanvasWindowAt(winID, ui.Rect{})
}

func (m *Module) requestRemoveCanvasWindowAt(winID string, triggerRect ui.Rect) {
	cv := &m.codeWS.Data.Canvas
	for _, w := range cv.Windows {
		if w.ID != winID {
			continue
		}
		if w.Kind == "term" && w.SessionID != "" {
			title, tabCount, runningCount := m.cardGroupCloseStats(w.SessionID)
			if tabCount >= 2 {
				if title == "" {
					title = w.Title
				}
				m.confirm(host.ConfirmSpec{
					Title: i18n.T("t_codews_stack_close_layer_confirm_title"),
					Message: i18n.Tf("t_codews_stack_close_layer_confirm_msg", i18n.Args{
						"title":   title,
						"tabs":    tabCount,
						"running": runningCount,
					}),
					ConfirmLabel:  i18n.T("t_codews_stack_close_layer_confirm_btn"),
					Danger:        true,
					RetriggerRect: triggerRect,
					RetriggerKey:  "close_canvas_layer:" + winID,
					OnConfirm: func() {
						m.removeCanvasWindow(winID)
					},
				})
				return
			}
		}
		break
	}
	m.removeCanvasWindow(winID)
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
	m.canvasRev.Bump()
	m.termRev.Bump()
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

type canvasFocusTracker struct {
	m       *Module
	holders map[string]bool
	focused *ui.Signal[bool]
}

func newCanvasFocusTracker(m *Module) *canvasFocusTracker {
	return &canvasFocusTracker{
		m:       m,
		holders: map[string]bool{},
		focused: ui.NewSignal(false),
	}
}

func (t *canvasFocusTracker) set(key string, on bool) {
	if on {
		t.holders[key] = true
	} else {
		delete(t.holders, key)
	}
	anyFocused := len(t.holders) > 0
	t.m.codeWS.CanvasInputFocused = anyFocused
	if t.focused.Peek() != anyFocused {
		t.focused.Set(anyFocused)
	}
}

func bindCanvasPointerDrag(
	el ui.Element,
	onPress func(ev ui.PointerEvent),
	onDrag func(dx, dy float32),
	onDoubleClick func(),
	onEnd func(),
) {
	dragging := false
	var lastX, lastY float32
	el.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			if ev.Clicks >= 2 && onDoubleClick != nil {
				dragging = false
				if onEnd != nil {
					onEnd()
				}
				onDoubleClick()
				return
			}
			dragging = true
			lastX, lastY = ev.Window.X, ev.Window.Y
			if onPress != nil {
				onPress(ev)
			}
		case ui.PointerMove:
			if !dragging {
				return
			}
			dx := ev.Window.X - lastX
			dy := ev.Window.Y - lastY
			lastX, lastY = ev.Window.X, ev.Window.Y
			if (dx != 0 || dy != 0) && onDrag != nil {
				onDrag(dx, dy)
			}
		case ui.PointerRelease, ui.PointerCancel:
			if dragging {
				dragging = false
				if onEnd != nil {
					onEnd()
				}
			}
		}
	})
}

func (m *Module) renderWorkspaceCanvasLayout(p uikit.Palette) {
	m.ensureCanvasSynced()
	cv := &m.codeWS.Data.Canvas
	focusTracker := newCanvasFocusTracker(m)

	ui.DynamicOn(func() bool {
		m.canvasRev.Track()
		return cv.CodePanelOpen
	}, func(codeOpen bool) {
		if codeOpen {
			ui.SplitPercent(
				uikit.BindFloat32(&cv.CodeSplitPercent, func(float32) {
					m.markCanvasDirty()
				}),
				func() {
					codeHost := ui.Column().Key("cws-canvas-code-host").Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
					ui.Watch(codeHost.FocusWithin, func(focused, _ bool) {
						focusTracker.set("code-host", focused)
					})
					ui.OnCleanup(func() {
						focusTracker.set("code-host", false)
					})
					codeHost.Children(func() {
						m.renderCodeWorkspaceEditorPaneCore(p, true)
					})
				},
				func() {
					m.renderSpatialTerminalCanvasCore(p, focusTracker)
				},
			).Limits(ui.SplitLimits{FirstMin: 300, SecondMin: 420}).Reset(38).
				Key("cws-canvas-code-split").Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
		} else {
			m.renderSpatialTerminalCanvasCore(p, focusTracker)
		}
	})
}

type canvasTermBodyKey struct {
	sessionID string
	zoomedOut bool
}

func (m *Module) renderSpatialTerminalCanvasCore(p uikit.Palette, focusTracker *canvasFocusTracker) {
	c := ui.Current()
	cv := &m.codeWS.Data.Canvas
	poseSig := m.canvasPoseSignal()
	midDragSig := ui.NewSignal(false)

	spacePanActive := func() bool {
		m.canvasRev.Track()
		_ = m.termRev.Get()
		if focusTracker.focused.Get() || m.codeWS.RenamingTermID != "" {
			return false
		}
		return c.KeyDown(ui.KeySpace)
	}

	ui.Column().Key("cws-canvas-root").Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
		type canvasTopBarKey struct {
			codeOpen       bool
			activeTabName  string
			activeFolderID string
			activeFolderNm string
			hasActiveZone  bool
			unboundTerms   int
			isSpacePan     bool
			isInputFocused bool
			wslTarget      string
			zonesHash      uint64
			winCount       int
			stackStyle     codews.StackStyle
			locale         string
		}
		ui.DynamicOn(func() canvasTopBarKey {
			m.canvasRev.Track()
			_ = m.termRev.Get()
			_ = m.editorRev.Get()
			_ = m.sidebarRev.Get()
			_ = m.dockRev.Get()
			m.ensureCanvasSynced()
			afID, afName := m.activeFolderDisplayPair()
			h := uint64(fnvOffset64)
			h = fnvMixInt(h, len(cv.Zones))
			winCountByFolder := make(map[string]int, len(cv.Zones))
			for i := range cv.Windows {
				if fid := cv.Windows[i].FolderID; fid != "" {
					winCountByFolder[fid]++
				}
			}
			for _, z := range cv.Zones {
				h = fnvMixStr(h, z.FolderID)
				h = fnvMixStr(h, z.Title)
				h = fnvMixStr(h, z.ColorTag)
				h = fnvMixInt(h, winCountByFolder[z.FolderID])
			}
			return canvasTopBarKey{
				codeOpen:       cv.CodePanelOpen,
				activeTabName:  m.activeTabDisplayName(),
				activeFolderID: afID,
				activeFolderNm: afName,
				hasActiveZone:  afID != "" && m.hasCanvasZone(afID),
				unboundTerms:   m.canvasUnboundTerminalCount(),
				isSpacePan:     spacePanActive(),
				isInputFocused: focusTracker.focused.Get() || m.codeWS.RenamingTermID != "",
				wslTarget:      firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
				zonesHash:      h,
				winCount:       len(cv.Windows),
				stackStyle:     m.effectiveStackStyle(),
				locale:         i18n.Active(),
			}
		}, func(tk canvasTopBarKey) {
			wslTarget := tk.wslTarget
			activeFolder := m.activeCodeFolder()
			unboundTerms := tk.unboundTerms
			isSpacePan := tk.isSpacePan
			isInputFocused := tk.isInputFocused

			ui.Row().Unselectable().Style(mygostyle.Padding(5, 10), mygostyle.Gap(6), mygostyle.Align(mygostyle.Center), mygostyle.Wrap(true), mygostyle.Background(p.Card), mygostyle.BorderColor(p.Divider), mygostyle.NoShrink(true), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
				codeBtnLabel := i18n.T("t_codews_canvas_code_panel")
				if tk.activeTabName != "" && !cv.CodePanelOpen {
					codeBtnLabel = codeBtnLabel + " · " + tk.activeTabName
				}
				uikit.RenderToggleChip(p, "cv-code-panel-tgl", codeBtnLabel, cv.CodePanelOpen, func() {
					cv.CodePanelOpen = !cv.CodePanelOpen
					m.saveCodeWorkspaceAsync()
					m.canvasRev.Bump()
				})

				winCountByFolder := make(map[string]int, len(cv.Zones))
				for i := range cv.Windows {
					if fid := cv.Windows[i].FolderID; fid != "" {
						winCountByFolder[fid]++
					}
				}

				for zi := range cv.Zones {
					z := cv.Zones[zi]
					acc, soft := canvasZoneColors(p, z.ColorTag)
					wCnt := winCountByFolder[z.FolderID]
					isActiveZ := m.codeWS.Data.ActiveFolderID == z.FolderID
					bgCol := p.Canvas
					borderCol := p.Border
					hoverAttr := mygostyle.Hover(mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.BorderStrong))
					if isActiveZ {
						bgCol = soft
						borderCol = acc.Alpha(0.55)
						hoverAttr = mygostyle.Hover(mygostyle.Background(soft), mygostyle.BorderColor(acc.Alpha(0.55)))
					}
					zbtn := ui.ButtonBase().Key("cv-jump-"+z.FolderID).Style(
						mygostyle.Height(25), mygostyle.Padding(0, 8), mygostyle.Radius(99),
						mygostyle.Align(mygostyle.Center), mygostyle.Gap(5), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
						mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
					).Label(z.Title)
					zbtn.Children(func() {
						ui.Box().Style(uikit.SizeAttr(7, 7), mygostyle.Radius(99), mygostyle.Background(acc), mygostyle.NoShrink(true))
						ui.Text(z.Title).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Text), mygostyle.SingleLine(true))
						ui.Text(i18n.Tf("t_codews_canvas_zone_count", i18n.Args{"count": wCnt})).
							Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
					})
					zbtn.OnClick(uikit.Action(func() {
						m.codeWS.Data.ActiveFolderID = z.FolderID
						m.codeWS.CanvasPanHandle.Focus()
						m.flyCanvasToRect(z.X, z.Y, z.W, z.H, 0)
						m.bumpFolderSelection()
					}))
				}

				if activeFolder != nil && !m.hasCanvasZone(activeFolder.ID) {
					uikit.RenderPillButton(p, "cv-add-cur-zone", uikit.IconFolderPlus, i18n.T("t_codews_canvas_add_cur_zone"), true, func() {
						m.addFolderToCanvas(activeFolder.ID, false)
					})
				}
				if unboundTerms > 0 {
					uikit.RenderPillButton(p, "cv-import-terms", uikit.IconTerminal,
						i18n.Tf("t_codews_canvas_import_terms", i18n.Args{"count": unboundTerms}), false, func() {
							m.importRunningTerminalsToCanvas()
						})
				}

				ui.Spacer()

				if isSpacePan {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_codews_canvas_mode_space_pan"))
				} else if isInputFocused {
					uikit.RenderPillButton(p, "cv-exit-input", uikit.IconFocus, i18n.T("t_codews_canvas_mode_input"), false, func() {
						m.codeWS.CanvasPanHandle.Focus()
					})
				}

				if wslTarget != "" {
					renderWorkspaceAgentQuickBtn(p, "cv-add-wsl", "claude", "+ WSL Claude", true, func() {
						m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
					})
				}
				renderWorkspaceOSQuickBtn(p, "cv-add-win", "windows11", "+ Win", false, func() {
					m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
				})
				uikit.RenderPillButton(p, "cv-add-note", uikit.IconEdit, i18n.T("t_codews_canvas_add_note"), false, func() {
					m.addCanvasNoteWindow(m.codeWS.Data.ActiveFolderID)
				})

				if len(cv.Zones) > 0 || len(cv.Windows) > 0 {
					m.renderStackStyleSwitcher(p, "cv-top")
					uikit.RenderPillButton(p, "cv-fit", uikit.IconFocus, i18n.T("t_codews_canvas_fit_all"), false, func() {
						m.fitCanvasAllZones()
					})
					uikit.RenderPillButton(p, "cv-arrange", uikit.IconGrid, i18n.T("t_codews_canvas_arrange"), false, func() {
						m.autoArrangeCanvas()
					})
					uikit.RenderPillButton(p, "cv-clear", uikit.IconTrash, i18n.T("t_codews_canvas_clear"), false, func() {
						m.clearCanvas()
					})
				}
			})
		})

		viewport := ui.Box().Key("cws-canvas-viewport").Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Overflow(mygostyle.Clip), mygostyle.Background(p.SurfaceSub))
		initVW, initVH := m.codeWS.CanvasViewportW, m.codeWS.CanvasViewportH
		if initVW < 80 || initVH < 80 {
			if sz := ui.Untrack(func() ui.Size { return c.Size().Get() }); sz.Width >= 80 && sz.Height >= 80 {
				initVW, initVH = sz.Width, sz.Height
			}
		}
		vpSizeSig := ui.NewSignal([2]float32{initVW, initVH})
		updateViewportBounds := func() {
			if vb := viewport.Bounds(); vb.W > 80 && vb.H > 80 {
				m.codeWS.CanvasViewportW = vb.W
				m.codeWS.CanvasViewportH = vb.H
				prev := vpSizeSig.Peek()
				if math.Abs(float64(prev[0]-vb.W)) > 0.5 || math.Abs(float64(prev[1]-vb.H)) > 0.5 {
					vpSizeSig.Set([2]float32{vb.W, vb.H})
				}
			}
		}
		ui.Effect(func() {
			_ = c.Size().Get()
			_ = poseSig.Get()
			updateViewportBounds()
			viewport.Repaint()
		})

		viewport.OnShortcut(0, ui.KeyEscape, func() {
			m.codeWS.CanvasPanHandle.Focus()
		})

		viewport.OnPointerMove(func(x, y float32) {
			updateViewportBounds()
			m.codeWS.CanvasLastMouseX = x
			m.codeWS.CanvasLastMouseY = y
			m.codeWS.CanvasHasLastMouse = true
		})

		viewport.OnPinch(func(pn ui.Pinch) {
			updateViewportBounds()
			if pn.Scale > 0 && pn.Scale != 1 {
				m.zoomCanvasAt(pn.X, pn.Y, cv.Zoom*pn.Scale)
			}
		})

		viewport.OnScroll(func(ev ui.ScrollEvent) bool {
			updateViewportBounds()
			m.codeWS.CanvasLastMouseX = ev.X
			m.codeWS.CanvasLastMouseY = ev.Y
			m.codeWS.CanvasHasLastMouse = true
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
		})

		viewport.OnPointer(func(ev ui.PointerEvent) {
			updateViewportBounds()
			m.codeWS.CanvasLastMouseX = ev.X
			m.codeWS.CanvasLastMouseY = ev.Y
			m.codeWS.CanvasHasLastMouse = true
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 2 {
					m.codeWS.CanvasMidDragActive = true
					midDragSig.Set(true)
					m.codeWS.CanvasMidLastX = ev.Window.X
					m.codeWS.CanvasMidLastY = ev.Window.Y
				}
			case ui.PointerMove:
				if m.codeWS.CanvasMidDragActive {
					cv.CamX += ev.Window.X - m.codeWS.CanvasMidLastX
					cv.CamY += ev.Window.Y - m.codeWS.CanvasMidLastY
					m.codeWS.CanvasMidLastX = ev.Window.X
					m.codeWS.CanvasMidLastY = ev.Window.Y
					m.markCanvasDirty()
				}
			case ui.PointerRelease, ui.PointerCancel:
				if m.codeWS.CanvasMidDragActive && (ev.Button == 2 || ev.Kind == ui.PointerCancel) {
					m.codeWS.CanvasMidDragActive = false
					midDragSig.Set(false)
					m.markCanvasDirty()
				}
			}
		})

		gridColor := p.BorderStrong.Alpha(0.18)
		if p.Dark {
			gridColor = p.BorderStrong.Alpha(0.24)
		}
		viewport.Draw(func(pt *ui.Painter, r ui.Rect) {
			if r.W > 80 && r.H > 80 {
				m.codeWS.CanvasViewportW = r.W
				m.codeWS.CanvasViewportH = r.H
			}
			zoomNow := clampCanvasZoom(cv.Zoom)
			step := float32(48) * zoomNow
			for step < 36 {
				step *= 2
			}
			for step > 72 {
				step /= 2
			}
			ox := float32(math.Mod(float64(cv.CamX), float64(step)))
			if ox < 0 {
				ox += step
			}
			oy := float32(math.Mod(float64(cv.CamY), float64(step)))
			if oy < 0 {
				oy += step
			}
			for x := r.X + ox; x < r.X+r.W; x += step {
				pt.Fill(ui.Rect{X: x, Y: r.Y, W: 1, H: r.H}, gridColor, 0)
			}
			for y := r.Y + oy; y < r.Y+r.H; y += step {
				pt.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: 1}, gridColor, 0)
			}
		})

		viewport.Children(func() {
			panPressed := ui.NewSignal(false)
			panLayer := ui.Box().Key("cws-canvas-pan").Style(
				mygostyle.Position(mygostyle.Absolute), mygostyle.Left(0), mygostyle.Top(0), mygostyle.Right(0), mygostyle.Bottom(0),
				mygostyle.Cursor(func() mygostyle.CursorShape {
					if panPressed.Get() || midDragSig.Get() {
						return mygostyle.CursorGrabbing
					}
					return mygostyle.CursorGrab
				}),
			).Focusable().FocusRing(false).Ref(&m.codeWS.CanvasPanHandle)
			panLayer.OnKey(func(ev ui.KeyEvent) bool {
				return ev.Key == ui.KeySpace
			})
			bindCanvasPointerDrag(
				panLayer,
				func(_ ui.PointerEvent) {
					panPressed.Set(true)
					m.codeWS.CanvasPanHandle.Focus()
				},
				func(dx, dy float32) {
					cv.CamX += dx
					cv.CamY += dy
					m.markCanvasDirty()
				},
				func() {
					m.canvasRev.Action(func() { m.fitCanvasAllZones() })()
				},
				func() {
					panPressed.Set(false)
				},
			)

			world := ui.Box().Key("cws-canvas-world").Style(
				mygostyle.Position(mygostyle.Absolute),
				mygostyle.Left(func() float32 { _ = poseSig.Get(); return cv.CamX }),
				mygostyle.Top(func() float32 { _ = poseSig.Get(); return cv.CamY }),
				mygostyle.Width(1), mygostyle.Height(1),
				mygostyle.Origin(0, 0),
				mygostyle.Scale(func() float32 { _ = poseSig.Get(); return clampCanvasZoom(cv.Zoom) }),
			).PassThrough(true)

			world.Children(func() {
				geomSig := m.canvasGeomSignal()
				visTracker := &canvasVisibleTracker{}
				visMemo := ui.NewMemoFunc(func() canvasVisibleVersions {
					m.canvasRev.Track()
					uiRev := uikit.UIRev().Peek()
					cRev := m.canvasRev.Peek()
					tRev := m.termRev.Get()
					_ = geomSig.Get()
					_ = poseSig.Get()
					vp := vpSizeSig.Get()
					if !visTracker.syncedOnce || visTracker.lastSyncUIRev != uiRev || visTracker.lastSyncCRev != cRev || visTracker.lastSyncTRev != tRev {
						m.ensureCanvasSynced()
						visTracker.syncedOnce = true
						visTracker.lastSyncUIRev = uiRev
						visTracker.lastSyncCRev = cRev
						visTracker.lastSyncTRev = tRev
					}
					vw, vh := vp[0], vp[1]
					if m.codeWS.CanvasViewportW >= 80 && m.codeWS.CanvasViewportH >= 80 {
						vw, vh = m.codeWS.CanvasViewportW, m.codeWS.CanvasViewportH
					}
					return m.refreshVisibleCanvasTracker(visTracker, vw, vh)
				}, func(a, b canvasVisibleVersions) bool {
					return a == b
				})
				zonesVisMemo := ui.NewMemoFunc(func() uint64 { return visMemo.Get().zonesVer }, func(a, b uint64) bool { return a == b })
				stacksVisMemo := ui.NewMemoFunc(func() uint64 { return visMemo.Get().stacksVer }, func(a, b uint64) bool { return a == b })
				freeVisMemo := ui.NewMemoFunc(func() uint64 { return visMemo.Get().freeVer }, func(a, b uint64) bool { return a == b })

				ui.For(func() []string {
					_ = zonesVisMemo.Get()
					return visTracker.zones
				}, func(id string) string { return id }, func(folderID string) {
					m.renderCanvasProjectZone(p, folderID)
				})

				ui.For(func() []string {
					_ = stacksVisMemo.Get()
					return visTracker.stacks
				}, func(k string) string { return k }, func(stackKey string) {
					m.renderCanvasTerminalStack(p, stackKey, focusTracker)
				})

				ui.For(func() []string {
					_ = freeVisMemo.Get()
					return visTracker.free
				}, func(id string) string { return id }, func(winID string) {
					m.renderCanvasFreeWindow(p, winID, focusTracker)
				})
			})

			ui.Show(spacePanActive, func() {
				spPressed := ui.NewSignal(false)
				spOverlay := ui.Box().Key("cws-canvas-space-pan").Style(
					mygostyle.Position(mygostyle.Absolute), mygostyle.Left(0), mygostyle.Top(0), mygostyle.Right(0), mygostyle.Bottom(0),
					mygostyle.ZIndex(25),
					mygostyle.Cursor(func() mygostyle.CursorShape {
						if spPressed.Get() {
							return mygostyle.CursorGrabbing
						}
						return mygostyle.CursorGrab
					}),
				)
				bindCanvasPointerDrag(
					spOverlay,
					func(_ ui.PointerEvent) { spPressed.Set(true) },
					func(dx, dy float32) {
						cv.CamX += dx
						cv.CamY += dy
						m.markCanvasDirty()
					},
					nil,
					func() { spPressed.Set(false) },
				)
			})

			ui.Show(func() bool {
				m.canvasRev.Track()
				return len(cv.Zones) == 0 && len(cv.Windows) == 0
			}, func() {
				type canvasEmptyKey struct {
					folderID     string
					folderName   string
					unboundTerms int
					wslTarget    string
					locale       string
				}
				ui.DynamicOn(func() canvasEmptyKey {
					m.canvasRev.Track()
					_ = m.sidebarRev.Get()
					_ = m.termRev.Get()
					afID, afName := m.activeFolderDisplayPair()
					return canvasEmptyKey{
						folderID:     afID,
						folderName:   afName,
						unboundTerms: m.canvasUnboundTerminalCount(),
						wslTarget:    firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
						locale:       i18n.Active(),
					}
				}, func(ek canvasEmptyKey) {
					wslTarget := ek.wslTarget
					ui.Column().Key("cws-canvas-empty-wrap").Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Left(0), mygostyle.Top(0), mygostyle.Right(0), mygostyle.Bottom(0), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.ZIndex(20)).PassThrough(true).Children(func() {
						card := ui.Column().Key("cws-canvas-empty-card").Style(mygostyle.Width(540), mygostyle.Padding(24, 26), mygostyle.Gap(12), mygostyle.Align(mygostyle.Center))
						uikit.StyleFloatingPanel(card, p, 14, true)
						card.Children(func() {
							ui.Box().Style(uikit.SizeAttr(44, 44), mygostyle.Radius(12), mygostyle.Background(p.AccentSoft), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Accent.Alpha(0.28)), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center)).Children(func() {
								ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(22, 22), mygostyle.TextColor(p.Accent))
							})
							ui.Text(i18n.T("t_codews_canvas_empty_title")).Style(mygostyle.FontSize(p.FS(16)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text))
							ui.Text(i18n.T("t_codews_canvas_empty_desc")).Style(mygostyle.FontSize(p.FS(12.5)), mygostyle.TextColor(p.TextSecondary), mygostyle.TextAlign(mygostyle.Center))
							ui.Row().Style(mygostyle.Gap(8), mygostyle.Wrap(true), mygostyle.Justify(mygostyle.Center), mygostyle.Padding(4, 0, 0, 0)).Children(func() {
								if ek.folderID != "" {
									fid := ek.folderID
									uikit.RenderPrimaryAction(p, "cv-empty-add-proj", uikit.IconFolderPlus,
										i18n.Tf("t_codews_canvas_empty_btn_project", i18n.Args{"name": ek.folderName}), func() {
											m.addFolderToCanvas(fid, false)
										})
								}
								if ek.unboundTerms > 0 {
									uikit.RenderPillButton(p, "cv-empty-import-terms", uikit.IconTerminal,
										i18n.Tf("t_codews_canvas_import_terms", i18n.Args{"count": ek.unboundTerms}), false, func() {
											m.importRunningTerminalsToCanvas()
										})
								}
								if wslTarget != "" {
									uikit.RenderPillButton(p, "cv-empty-wsl", uikit.IconSparkle, "+ WSL Claude", false, func() {
										m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
									})
								}
							})
						})
					})
				})
			})

			zoomPctSig := ui.NewSignal(float64(clampCanvasZoom(cv.Zoom) * 100))
			ui.Watch(poseSig.Get, func(_, _ uint64) {
				pct := float64(clampCanvasZoom(cv.Zoom) * 100)
				if math.Abs(zoomPctSig.Peek()-pct) > 0.01 {
					zoomPctSig.Set(pct)
				}
			})

			hud := ui.Row().Key("cws-canvas-hud").Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Left(12), mygostyle.Bottom(12), mygostyle.Padding(6, 10), mygostyle.Gap(7), mygostyle.Align(mygostyle.Center), mygostyle.ZIndex(30))
			uikit.StyleFloatingPanel(hud, p, 10, true)
			hud.Children(func() {
				uikit.RenderPillButton(p, "cv-z-out", nil, "-", false, func() {
					m.setCanvasZoomAroundCenter(cv.Zoom - 0.15)
				})

				ui.Slider(zoomPctSig, 25, 150).OnChange(func() {
					m.setCanvasZoomAroundCenter(float32(zoomPctSig.Peek() / 100.0))
				}).Key("cv-z-slider").Style(mygostyle.Width(96)).Label("Canvas Zoom")

				uikit.RenderPillButton(p, "cv-z-in", nil, "+", false, func() {
					m.setCanvasZoomAroundCenter(cv.Zoom + 0.15)
				})

				zResetBtn := ui.ButtonBase().Key("cv-z-100").Style(
					mygostyle.Height(24), mygostyle.Padding(0, 8), mygostyle.Radius(6),
					mygostyle.Background(p.SurfaceSub), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border),
					mygostyle.Hover(mygostyle.Background(p.CardHover), mygostyle.BorderColor(p.BorderStrong)),
					mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
					mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
				).Label("100%")
				zResetBtn.Children(func() {
					ui.Text(func() string {
						_ = poseSig.Get()
						return fmt.Sprintf("%d%%", int(math.Round(float64(clampCanvasZoom(cv.Zoom)*100))))
					}).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextSecondary), mygostyle.SingleLine(true))
				})
				zResetBtn.OnClick(uikit.Action(func() {
					m.setCanvasZoomAroundCenter(1.0)
				}))

				type canvasMinimapToggleKey struct {
					hasAny  bool
					visible bool
					locale  string
				}
				ui.DynamicOn(func() canvasMinimapToggleKey {
					m.canvasRev.Track()
					return canvasMinimapToggleKey{
						hasAny:  len(cv.Zones) > 0 || len(cv.Windows) > 0,
						visible: cv.MinimapVisible,
						locale:  i18n.Active(),
					}
				}, func(mk canvasMinimapToggleKey) {
					if mk.hasAny {
						uikit.RenderToggleChip(p, "cv-mm-tgl", i18n.T("t_codews_canvas_minimap"), mk.visible, func() {
							cv.MinimapVisible = !cv.MinimapVisible
							m.saveCodeWorkspaceAsync()
							m.canvasRev.Bump()
						})
					}
				})

				ui.Text(i18n.T("t_codews_canvas_zoom_hint")).Style(mygostyle.FontSize(p.FS(10)), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
			})

			ui.Show(func() bool {
				m.canvasRev.Track()
				return cv.MinimapVisible && (len(cv.Zones) > 0 || len(cv.Windows) > 0)
			}, func() {
				m.renderCanvasMinimap(p)
			})
		})
	})
}

func (m *Module) findCanvasZoneByFolderID(folderID string) *codews.CanvasZone {
	cv := &m.codeWS.Data.Canvas
	if len(cv.Zones) == 0 || folderID == "" {
		return nil
	}
	idx := m.ensureCanvasIndex()
	if i, ok := idx.zoneByFolder[folderID]; ok && i >= 0 && i < len(cv.Zones) && cv.Zones[i].FolderID == folderID {
		return &cv.Zones[i]
	}
	m.invalidateCanvasIndex()
	idx = m.ensureCanvasIndex()
	if i, ok := idx.zoneByFolder[folderID]; ok && i >= 0 && i < len(cv.Zones) && cv.Zones[i].FolderID == folderID {
		return &cv.Zones[i]
	}
	return nil
}

func (m *Module) renderCanvasProjectZone(p uikit.Palette, folderID string) {
	cv := &m.codeWS.Data.Canvas
	geomSig := m.canvasGeomSignal()
	zInit := m.findCanvasZoneByFolderID(folderID)
	if zInit == nil {
		return
	}
	acc, soft := canvasZoneColors(p, zInit.ColorTag)

	zoneBox := ui.Column().Key("cv-zone-"+folderID).Style(
		mygostyle.Position(mygostyle.Absolute),
		mygostyle.Left(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if z := m.findCanvasZoneByFolderID(folderID); z != nil {
				return z.X
			}
			return 0
		}),
		mygostyle.Top(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if z := m.findCanvasZoneByFolderID(folderID); z != nil {
				return z.Y
			}
			return 0
		}),
		mygostyle.Width(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if z := m.findCanvasZoneByFolderID(folderID); z != nil {
				return z.W
			}
			return 0
		}),
		mygostyle.Height(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if z := m.findCanvasZoneByFolderID(folderID); z != nil {
				return z.H
			}
			return 0
		}),
		mygostyle.Radius(14), mygostyle.Background(soft.Alpha(0.55)),
		mygostyle.BorderWidth(1.5), mygostyle.BorderColor(acc.Alpha(0.45)),
		mygostyle.Overflow(mygostyle.Clip), mygostyle.ZIndex(1),
	)
	zoneBox.Children(func() {
		hdr := ui.Row().Key("cv-zhdr-"+folderID).Unselectable().Style(mygostyle.Height(42), mygostyle.NoShrink(true), mygostyle.Padding(0, 12), mygostyle.Gap(7), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Card.Alpha(0.92)), mygostyle.BorderColor(acc.Alpha(0.30)), mygostyle.Cursor(mygostyle.CursorMove), mygostyle.BorderWidth(0, 0, 1, 0))
		bindCanvasPointerDrag(
			hdr,
			func(_ ui.PointerEvent) {
				m.codeWS.CanvasPanHandle.Focus()
			},
			func(dx, dy float32) {
				z := m.findCanvasZoneByFolderID(folderID)
				if z == nil {
					return
				}
				zoom := clampCanvasZoom(cv.Zoom)
				wdx, wdy := dx/zoom, dy/zoom
				z.X += wdx
				z.Y += wdy
				for i := range cv.Windows {
					if cv.Windows[i].FolderID == folderID {
						cv.Windows[i].X += wdx
						cv.Windows[i].Y += wdy
					}
				}
				m.markCanvasGeomDirty()
			},
			func() {
				uikit.Action(func() {
					if z := m.findCanvasZoneByFolderID(folderID); z != nil {
						m.codeWS.Data.ActiveFolderID = z.FolderID
						m.flyCanvasToRect(z.X, z.Y, z.W, z.H, 0)
						m.bumpFolderSelection()
					}
				})()
			},
			nil,
		)
		hdr.Children(func() {
			type canvasZoneHdrKey struct {
				title        string
				folderPath   string
				stackMode    string
				stackGroupBy string
				wslTarget    string
				iconPack     uikit.FileIconPackID
				locale       string
			}
			ui.DynamicOn(func() canvasZoneHdrKey {
				m.canvasRev.Track()
				_ = m.sidebarRev.Get()
				_ = m.termRev.Get()
				z := m.findCanvasZoneByFolderID(folderID)
				if z == nil {
					return canvasZoneHdrKey{}
				}
				fPath := ""
				for _, f := range m.codeWS.Data.Folders {
					if f.ID == z.FolderID {
						fPath = f.Path
						break
					}
				}
				return canvasZoneHdrKey{
					title:        z.Title,
					folderPath:   fPath,
					stackMode:    normalizeZoneStackMode(z.StackMode),
					stackGroupBy: normalizeZoneStackGroupBy(z.StackGroupBy),
					wslTarget:    firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
					iconPack:     m.effectiveFileIconPack(),
					locale:       i18n.Active(),
				}
			}, func(zk canvasZoneHdrKey) {
				z := m.findCanvasZoneByFolderID(folderID)
				if z == nil {
					return
				}
				wslTarget := zk.wslTarget
				isStacked := zk.stackMode == "stacked"

				m.renderFolderIcon(p, zk.title, true, true, 16)
				ui.Text(zk.title).Style(mygostyle.FontSize(p.FS(13.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text), mygostyle.SingleLine(true))

				if zk.folderPath != "" {
					ui.Text(zk.folderPath).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())), mygostyle.TextColor(p.TextMuted), mygostyle.Grow(1), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
				}

				if isStacked {
					curGroupBy := zk.stackGroupBy
					ui.Row().Key("cvz-gby-"+z.FolderID).Style(mygostyle.Gap(2), mygostyle.Padding(2, 3), mygostyle.Radius(6), mygostyle.Background(p.SurfaceSub), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
						for _, gOpt := range []struct{ id, key string }{
							{"env", "t_codews_mt_group_env"},
							{"role", "t_codews_mt_group_role"},
							{"subdir", "t_codews_mt_group_subdir"},
						} {
							gID := gOpt.id
							uikit.RenderToggleChip(p, "cvz-gb-"+z.FolderID+"-"+gID, i18n.T(gOpt.key), curGroupBy == gID, func() {
								m.setCanvasZoneStackGroupBy(z.FolderID, gID)
							})
						}
					})
					uikit.RenderPillButton(p, "cvz-tile-"+z.FolderID, uikit.IconGrid, i18n.T("t_codews_canvas_expand_tile"), false, func() {
						m.setCanvasZoneStackMode(z.FolderID, "tiled")
					})
				} else {
					uikit.RenderPillButton(p, "cvz-stack-"+z.FolderID, uikit.IconLayers, i18n.T("t_codews_canvas_collapse_stack"), true, func() {
						m.setCanvasZoneStackMode(z.FolderID, "stacked")
					})
				}
				if wslTarget != "" {
					uikit.RenderPillButton(p, "cvz-wsl-"+z.FolderID, uikit.IconSparkle, "+ WSL", false, func() {
						m.codeWS.Data.ActiveFolderID = z.FolderID
						m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
					})
				}
				uikit.RenderPillButton(p, "cvz-win-"+z.FolderID, uikit.IconTerminal, "+ Win", false, func() {
					m.codeWS.Data.ActiveFolderID = z.FolderID
					m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
				})
				uikit.RenderPillButton(p, "cvz-note-"+z.FolderID, uikit.IconEdit, i18n.T("t_codews_canvas_add_note"), false, func() {
					m.addCanvasNoteWindow(z.FolderID)
				})
				uikit.RenderPillButton(p, "cvz-rm-"+z.FolderID, uikit.IconClose, i18n.T("t_codews_canvas_remove_zone"), false, func() {
					m.removeCanvasZone(z.FolderID)
				})
			})
		})
	})
}

type canvasStackGeom struct {
	memberIdx   []int
	activePos   int
	frontIdx    int
	frontW      *codews.CanvasWindow
	frontSess   *embeddedTermSession
	activeSub   *embeddedTermSession
	stackX      float32
	stackY      float32
	stackW      float32
	activeH     float32
	totalW      float32
	totalH      float32
	frontLeftX  float32
	frontTopY   float32
	barOffY     float32
	showBar     bool
	style       codews.StackStyle
	casStart    int
	casEnd      int
	casStepX    float32
	casStepY    float32
	spStart     int
	spEnd       int
	vtStart     int
	vtEnd       int
	valid       bool
}

func (m *Module) computeCanvasStackGeom(stackKey string) canvasStackGeom {
	cv := &m.codeWS.Data.Canvas
	idx := m.ensureCanvasIndex()
	ent := idx.stacksByKey[stackKey]
	if ent == nil || len(ent.memberIdx) == 0 {
		m.invalidateCanvasIndex()
		idx = m.ensureCanvasIndex()
		ent = idx.stacksByKey[stackKey]
		if ent == nil || len(ent.memberIdx) == 0 {
			return canvasStackGeom{}
		}
	}
	memberIdx := ent.memberIdx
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
	st := m.effectiveStackStyle()

	casStart, casEnd := stackCascadeVisibleWindow(len(memberIdx), activePos, stackCascadeMaxCanvas)
	casOcc := max(0, (casEnd-casStart)-1)
	casStepX, casStepY := stackCascadeStepX, stackCascadeStepY
	casActiveRel := activePos - casStart

	spStart, spEnd := stackCascadeVisibleWindow(len(memberIdx), activePos, maxVisibleCanvasSpines)
	spOcc := max(0, (spEnd-spStart)-1)
	vtStart, vtEnd := stackCascadeVisibleWindow(len(memberIdx), activePos, maxVisibleCanvasStrips)
	vtOcc := max(0, (vtEnd-vtStart)-1)

	const canvasStackLayerBarH = float32(28)
	showBar := occludedCnt > 0
	barOffY := float32(0)
	if showBar {
		barOffY = canvasStackLayerBarH
	}

	totalW := stackW
	totalH := activeH
	frontLeftX := float32(0)
	frontTopY := barOffY
	switch st {
	case codews.StackStyleCascade:
		totalW = stackW + float32(casOcc)*casStepX
		totalH = barOffY + activeH + float32(casOcc)*casStepY
		frontLeftX = float32(casActiveRel) * casStepX
		frontTopY = barOffY + float32(casActiveRel)*casStepY
	case codews.StackStyleSpine:
		totalW = stackW + float32(spOcc)*(stackSpineWidth+stackSpineGap)
		totalH = barOffY + activeH
		frontLeftX = float32(activePos-spStart) * (stackSpineWidth + stackSpineGap)
		frontTopY = barOffY
	default:
		totalW = stackW
		totalH = barOffY + float32(vtOcc)*canvasStackStripH + activeH
		frontLeftX = 0
		frontTopY = barOffY + float32(activePos-vtStart)*canvasStackStripH
	}

	for _, idx := range memberIdx {
		cv.Windows[idx].X = stackX
		cv.Windows[idx].Y = stackY
		cv.Windows[idx].W = stackW
		cv.Windows[idx].H = activeH
	}

	frontSess := m.workspaceFindSessionByID(frontW.SessionID)
	if frontSess == nil {
		return canvasStackGeom{}
	}
	_, _, activeSub := m.cardTabSessions(frontSess)
	if activeSub == nil {
		activeSub = frontSess
	}
	frontW.Title = activeSub.displayTitle()

	return canvasStackGeom{
		memberIdx:  memberIdx,
		activePos:  activePos,
		frontIdx:   frontIdx,
		frontW:     frontW,
		frontSess:  frontSess,
		activeSub:  activeSub,
		stackX:     stackX,
		stackY:     stackY,
		stackW:     stackW,
		activeH:    activeH,
		totalW:     totalW,
		totalH:     totalH,
		frontLeftX: frontLeftX,
		frontTopY:  frontTopY,
		barOffY:    barOffY,
		showBar:    showBar,
		style:      st,
		casStart:   casStart,
		casEnd:     casEnd,
		casStepX:   casStepX,
		casStepY:   casStepY,
		spStart:    spStart,
		spEnd:      spEnd,
		vtStart:    vtStart,
		vtEnd:      vtEnd,
		valid:      true,
	}
}

type canvasStackStructItem struct {
	pos           int
	winID         string
	sessID        string
	sess          *embeddedTermSession
	isCur         bool
	titleAtBottom bool
}

type canvasStackStructSnap struct {
	valid      bool
	showBar    bool
	style      codews.StackStyle
	frontWinID string
	frontZ     int
	allWinIDs  []string
	occWinIDs  []string
	byWinID    map[string]canvasStackStructItem
	sessByID   map[string]*embeddedTermSession
}

type canvasOccRect struct {
	left   float32
	top    float32
	width  float32
	height float32
	z      int
}

type canvasStackPoseSnap struct {
	valid      bool
	stackX     float32
	stackY     float32
	totalW     float32
	totalH     float32
	frontLeftX float32
	frontTopY  float32
	stackW     float32
	activeH    float32
	occRects   map[string]canvasOccRect
}

type canvasPillViewState struct {
	pos      int
	title    string
	tabCount int
	isCur    bool
	hasAlert bool
	running  bool
	lazy     bool
	renaming bool
	dotColor mygostyle.Color
}

func (m *Module) renderCanvasTerminalStack(p uikit.Palette, stackKey string, focusTracker *canvasFocusTracker) {
	cv := &m.codeWS.Data.Canvas
	geomSig := m.canvasGeomSignal()
	zoomedOutSig := m.canvasZoomedOutSignal()

	// 结构快照仅随 canvasRev/dockRev 重算一次，不订阅 termRev/poseSig：
	// 高频 Agent 标题微调与 60fps 平移缩放均 0 次扫描 cv.Windows，单卡片查询严格 O(1)。
	structMemo := ui.NewMemoFunc(func() *canvasStackStructSnap {
		m.canvasRev.Track()
		_ = m.dockRev.Get()
		g := m.computeCanvasStackGeom(stackKey)
		if !g.valid {
			return &canvasStackStructSnap{}
		}
		sessByID := m.ensureCanvasSessionLookup()
		snap := &canvasStackStructSnap{
			valid:     true,
			showBar:   g.showBar,
			style:     g.style,
			allWinIDs: make([]string, 0, len(g.memberIdx)),
			byWinID:   make(map[string]canvasStackStructItem, len(g.memberIdx)),
			sessByID:  sessByID,
		}
		if g.frontW != nil {
			snap.frontWinID = g.frontW.ID
			snap.frontZ = g.frontW.Z
		}
		for pos, wi := range g.memberIdx {
			if wi < 0 || wi >= len(cv.Windows) {
				continue
			}
			w := &cv.Windows[wi]
			snap.allWinIDs = append(snap.allWinIDs, w.ID)
			snap.byWinID[w.ID] = canvasStackStructItem{
				pos:           pos,
				winID:         w.ID,
				sessID:        w.SessionID,
				sess:          sessByID[w.SessionID],
				isCur:         pos == g.activePos,
				titleAtBottom: pos > g.activePos,
			}
		}
		occStart, occEnd := g.vtStart, g.vtEnd
		switch g.style {
		case codews.StackStyleCascade:
			occStart, occEnd = g.casStart, g.casEnd
		case codews.StackStyleSpine:
			occStart, occEnd = g.spStart, g.spEnd
		}
		snap.occWinIDs = make([]string, 0, max(0, occEnd-occStart))
		for pos := occStart; pos < occEnd; pos++ {
			if pos == g.activePos {
				continue
			}
			wi := g.memberIdx[pos]
			if wi >= 0 && wi < len(cv.Windows) && sessByID[cv.Windows[wi].SessionID] != nil {
				snap.occWinIDs = append(snap.occWinIDs, cv.Windows[wi].ID)
			}
		}
		return snap
	}, func(_, _ *canvasStackStructSnap) bool { return false })

	// 几何快照仅随 geomSig/canvasRev/dockRev 重算一次（纯相机平移缩放 0 次重算），所有卡片几何绑定 O(1) 查表。
	poseMemo := ui.NewMemoFunc(func() *canvasStackPoseSnap {
		_ = geomSig.Get()
		m.canvasRev.Track()
		_ = m.dockRev.Get()
		g := m.computeCanvasStackGeom(stackKey)
		if !g.valid {
			return &canvasStackPoseSnap{}
		}
		snap := &canvasStackPoseSnap{
			valid:      true,
			stackX:     g.stackX,
			stackY:     g.stackY,
			totalW:     g.totalW,
			totalH:     g.totalH,
			frontLeftX: g.frontLeftX,
			frontTopY:  g.frontTopY,
			stackW:     g.stackW,
			activeH:    g.activeH,
		}
		switch g.style {
		case codews.StackStyleCascade:
			snap.occRects = make(map[string]canvasOccRect, max(0, g.casEnd-g.casStart))
			for pos := g.casStart; pos < g.casEnd; pos++ {
				if pos == g.activePos {
					continue
				}
				wi := g.memberIdx[pos]
				if wi < 0 || wi >= len(cv.Windows) {
					continue
				}
				relPos := pos - g.casStart
				z := 10 + relPos
				if pos > g.activePos {
					z = 90 - (pos - g.activePos)
				}
				snap.occRects[cv.Windows[wi].ID] = canvasOccRect{
					left:   float32(relPos) * g.casStepX,
					top:    g.barOffY + float32(relPos)*g.casStepY,
					width:  g.stackW,
					height: g.activeH,
					z:      z,
				}
			}
		case codews.StackStyleSpine:
			snap.occRects = make(map[string]canvasOccRect, max(0, g.spEnd-g.spStart))
			curX := float32(0)
			for pos := g.spStart; pos < g.spEnd; pos++ {
				if pos == g.activePos {
					curX += g.stackW + stackSpineGap
					continue
				}
				wi := g.memberIdx[pos]
				if wi < 0 || wi >= len(cv.Windows) {
					continue
				}
				snap.occRects[cv.Windows[wi].ID] = canvasOccRect{
					left:   curX,
					top:    g.barOffY,
					width:  stackSpineWidth,
					height: g.activeH,
					z:      pos + 1,
				}
				curX += stackSpineWidth + stackSpineGap
			}
		default:
			snap.occRects = make(map[string]canvasOccRect, max(0, g.vtEnd-g.vtStart))
			curY := g.barOffY
			for pos := g.vtStart; pos < g.vtEnd; pos++ {
				if pos == g.activePos {
					curY += g.activeH
					continue
				}
				wi := g.memberIdx[pos]
				if wi < 0 || wi >= len(cv.Windows) {
					continue
				}
				snap.occRects[cv.Windows[wi].ID] = canvasOccRect{
					left:   0,
					top:    curY,
					width:  g.stackW,
					height: canvasStackStripH,
					z:      pos + 1,
				}
				curY += canvasStackStripH
			}
		}
		return snap
	}, func(_, _ *canvasStackPoseSnap) bool { return false })

	stackRoot := ui.Box().Key("cv-stack-"+stackKey).Style(
		mygostyle.Position(mygostyle.Absolute),
		mygostyle.Left(func() float32 { return poseMemo.Get().stackX }),
		mygostyle.Top(func() float32 { return poseMemo.Get().stackY }),
		mygostyle.Width(func() float32 { return poseMemo.Get().totalW }),
		mygostyle.Height(func() float32 { return poseMemo.Get().totalH }),
		mygostyle.ZIndex(func() int {
			st := structMemo.Get()
			if !st.valid || st.frontWinID == "" {
				return 10
			}
			return 10 + st.frontZ
		}),
	)

	stackRoot.Children(func() {
		// Layer bar: ScrollView mounted stably outside DynamicOn so promoting cards never resets horizontal scroll.
		ui.Show(func() bool {
			st := structMemo.Get()
			return st.valid && st.showBar
		}, func() {
			ui.ScrollView().Style(
				mygostyle.Direction(mygostyle.Horizontal), mygostyle.Overflow(mygostyle.ScrollX),
				mygostyle.Position(mygostyle.Absolute), mygostyle.Left(0), mygostyle.Top(0),
				mygostyle.Width(func() float32 { return poseMemo.Get().totalW }),
				mygostyle.Height(26), mygostyle.ZIndex(105),
			).Key("cv-lbar-scr-" + stackKey).Children(func() {
				ui.Row().Key("cv-lbar-"+stackKey).Style(mygostyle.Height(24), mygostyle.Gap(4), mygostyle.Align(mygostyle.Center)).Children(func() {
					// 按窗口 ID 键控的 ui.For + 单胶囊可比 Memo：
					// 1) 列表本身仅订阅 structMemo（标题刷新 0 次分配/diff）；
					// 2) 每个胶囊仅做 O(1) 查表，未变化胶囊由值相等 Memo 直接短路全部下游样式/文本绑定。
					ui.For(func() []string {
						st := structMemo.Get()
						if !st.valid || !st.showBar {
							return nil
						}
						return st.allWinIDs
					}, func(id string) string { return id }, func(winID string) {
						wID := winID
						resolveDispUntracked := func() *embeddedTermSession {
							st := ui.Untrack(func() *canvasStackStructSnap { return structMemo.Get() })
							item, ok := st.byWinID[wID]
							if !ok || item.sess == nil {
								return nil
							}
							_, _, dispSess := m.cardTabSessions(item.sess)
							if dispSess == nil {
								return item.sess
							}
							return dispSess
						}
						pillMemo := ui.NewMemo(func() canvasPillViewState {
							st := structMemo.Get()
							m.termRev.Track()
							item, ok := st.byWinID[wID]
							if !ok || item.sess == nil {
								return canvasPillViewState{pos: -1, dotColor: p.TextMuted}
							}
							tabCount, dispSess, hasAlert := m.cardTabSummary(item.sess, st.sessByID)
							if dispSess == nil {
								dispSess = item.sess
							}
							return canvasPillViewState{
								pos:      item.pos,
								title:    dispSess.displayTitle(),
								tabCount: tabCount,
								isCur:    item.isCur,
								hasAlert: hasAlert,
								running:  dispSess.hasRunningPane(),
								lazy:     dispSess.isLazyStandby(),
								renaming: m.renamingWorkspaceTermAt(dispSess.ID, termRenameLayer),
								dotColor: m.workspaceTerminalStatusDot(p, dispSess),
							}
						})

						ui.DynamicOn(func() bool {
							return pillMemo.Get().renaming
						}, func(renaming bool) {
							if renaming {
								if disp := resolveDispUntracked(); disp != nil {
									ui.Row().Key("cv-lpill-rn-"+wID).Style(mygostyle.Height(23), mygostyle.Width(145), mygostyle.Padding(0, 6), mygostyle.Radius(6), mygostyle.Background(p.Input), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
										m.renderInlineRenameTermInput(p, "cv-lp-in-"+disp.ID, disp, p.FS(10))
									})
								}
								return
							}

							pillHovered := ui.NewSignal(false)
							pill := ui.ButtonBase().Key("cv-lpill-" + wID).Style(
								mygostyle.Height(23), mygostyle.Padding(0, 8), mygostyle.Radius(6),
								mygostyle.Align(mygostyle.Center), mygostyle.Gap(4),
								mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
								mygostyle.BorderWidth(1),
								mygostyle.Background(func() mygostyle.Color {
									ps := pillMemo.Get()
									if ps.isCur {
										return p.Accent
									}
									if pillHovered.Get() {
										return p.CardHover
									}
									if ps.hasAlert {
										return p.Card
									}
									return p.Card.Alpha(0.88)
								}),
								mygostyle.BorderColor(func() mygostyle.Color {
									ps := pillMemo.Get()
									if ps.isCur {
										return p.Accent
									}
									if pillHovered.Get() {
										return p.BorderStrong
									}
									if ps.hasAlert {
										return p.Warning.Alpha(0.52)
									}
									return p.Border
								}),
							).Label(func() string {
								if t := pillMemo.Get().title; t != "" {
									return t
								}
								return wID
							})
							pill.OnHover(pillHovered.Set)
							pill.Children(func() {
								ui.Show(func() bool {
									ps := pillMemo.Get()
									return ps.hasAlert && !ps.isCur
								}, func() {
									ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
								})
								ui.Show(func() bool {
									ps := pillMemo.Get()
									return !ps.hasAlert || ps.isCur
								}, func() {
									ui.Box().Style(uikit.SizeAttr(5.5, 5.5), mygostyle.Radius(99), mygostyle.NoShrink(true), mygostyle.Background(func() mygostyle.Color {
										ps := pillMemo.Get()
										if ps.isCur {
											if !ps.running {
												return p.AccentText.Alpha(0.55)
											}
											return p.AccentText
										}
										if ps.lazy {
											return p.Accent.Alpha(0.65)
										}
										return ps.dotColor
									}))
								})
								ui.Text(func() string {
									pos := pillMemo.Get().pos
									if pos < 0 {
										return ""
									}
									return fmt.Sprintf("#%d", pos+1)
								}).Style(
									mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))),
									mygostyle.FontFeatures("tnum"), mygostyle.SingleLine(true),
									mygostyle.TextColor(func() mygostyle.Color {
										ps := pillMemo.Get()
										if ps.isCur {
											return p.AccentText.Alpha(0.85)
										}
										if ps.hasAlert {
											return p.Warning
										}
										return p.TextMuted
									}),
								)
								ui.Text(func() string {
									return pillMemo.Get().title
								}).Style(
									mygostyle.FontSize(p.FS(10)), mygostyle.MaxWidth(140), mygostyle.SingleLine(true),
									mygostyle.FontWeight(func() mygostyle.Weight {
										ps := pillMemo.Get()
										if ps.isCur {
											return mygostyle.Weight(p.FW(700))
										}
										if ps.hasAlert {
											return mygostyle.Weight(p.FW(600))
										}
										return mygostyle.Weight(p.FW(500))
									}),
									mygostyle.TextColor(func() mygostyle.Color {
										ps := pillMemo.Get()
										if ps.isCur {
											return p.AccentText
										}
										if ps.hasAlert {
											return p.Text
										}
										return p.TextSecondary
									}),
								)
								ui.Show(func() bool {
									return pillMemo.Get().lazy
								}, func() {
									uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_term_lazy_badge"))
								})
								ui.Show(func() bool {
									return pillMemo.Get().tabCount > 1
								}, func() {
									ui.Box().Style(
										mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.NoShrink(true),
										mygostyle.Background(func() mygostyle.Color {
											if pillMemo.Get().isCur {
												return p.AccentText.Alpha(0.22)
											}
											return p.AccentSoft
										}),
									).Children(func() {
										ui.Text(func() string {
											return i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": pillMemo.Get().tabCount})
										}).Style(
											mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.SingleLine(true),
											mygostyle.TextColor(func() mygostyle.Color {
												if pillMemo.Get().isCur {
													return p.AccentText
												}
												return p.Accent
											}),
										)
									})
								})
							})
							pill.OnPointer(func(ev ui.PointerEvent) {
								if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
									uikit.Action(func() {
										if disp := resolveDispUntracked(); disp != nil {
											m.beginRenameWorkspaceTermAt(disp, termRenameLayer)
										}
									})()
								}
							})
							pill.OnClick(uikit.Action(func() {
								m.promoteCanvasStackCard(wID)
								if disp := resolveDispUntracked(); disp != nil && disp.isLazyStandby() {
									m.materializeLazySession(disp)
								}
							}))
						})
					})
				})
			})
		})

		// Occluded cards (pure chrome, zero live PTY views; keyed by winID with O(1) snapshot & value-memoized state)
		type canvasOccludedModeKey struct {
			valid bool
			style codews.StackStyle
		}
		ui.DynamicOn(func() canvasOccludedModeKey {
			st := structMemo.Get()
			if !st.valid {
				return canvasOccludedModeKey{}
			}
			return canvasOccludedModeKey{valid: true, style: st.style}
		}, func(ok canvasOccludedModeKey) {
			if !ok.valid {
				return
			}
			resolveOccState := func(wID string, withTail bool) stackOccludedViewState {
				st := structMemo.Get()
				item, exists := st.byWinID[wID]
				if !exists || item.sess == nil {
					return stackOccludedViewState{dotColor: p.TextMuted}
				}
				return m.buildStackOccludedViewState(p, item.sess, st.sessByID, item.pos+1, item.titleAtBottom, withTail)
			}
			trackOcc := func() {
				_ = structMemo.Get()
				m.termRev.Track()
			}
			switch ok.style {
			case codews.StackStyleCascade:
				ui.For(func() []string {
					st := structMemo.Get()
					if !st.valid {
						return nil
					}
					return st.occWinIDs
				}, func(id string) string { return id }, func(winID string) {
					wID := winID
					shell := ui.ButtonBase().Key("cv-cas-"+wID).Style(
						mygostyle.Position(mygostyle.Absolute),
						mygostyle.Left(func() float32 { return poseMemo.Get().occRects[wID].left }),
						mygostyle.Top(func() float32 { return poseMemo.Get().occRects[wID].top }),
						mygostyle.Width(func() float32 { return poseMemo.Get().occRects[wID].width }),
						mygostyle.Height(func() float32 { return poseMemo.Get().occRects[wID].height }),
						mygostyle.ZIndex(func() int { return poseMemo.Get().occRects[wID].z }),
					)
					m.renderStackCascadeOccludedReactive(p, "cv-cas-"+wID, shell, trackOcc,
						func() stackOccludedViewState { return resolveOccState(wID, true) },
						func() { m.promoteCanvasStackCard(wID) },
						func(r ui.Rect) { m.requestRemoveCanvasWindowAt(wID, r) },
					)
				})

			case codews.StackStyleSpine:
				ui.For(func() []string {
					st := structMemo.Get()
					if !st.valid {
						return nil
					}
					return st.occWinIDs
				}, func(id string) string { return id }, func(winID string) {
					wID := winID
					spBox := ui.Box().Key("cv-sp-wrap-"+wID).Style(
						mygostyle.Position(mygostyle.Absolute),
						mygostyle.Left(func() float32 { return poseMemo.Get().occRects[wID].left }),
						mygostyle.Top(func() float32 { return poseMemo.Get().occRects[wID].top }),
						mygostyle.Width(stackSpineWidth),
						mygostyle.Height(func() float32 { return poseMemo.Get().occRects[wID].height }),
						mygostyle.ZIndex(func() int { return poseMemo.Get().occRects[wID].z }),
					)
					spBox.Children(func() {
						m.renderStackSpineStripReactive(p, "cv-sp-"+wID, true, trackOcc,
							func() stackOccludedViewState { return resolveOccState(wID, false) },
							func() { m.promoteCanvasStackCard(wID) },
							func(r ui.Rect) { m.requestRemoveCanvasWindowAt(wID, r) },
						)
					})
				})

			default:
				ui.For(func() []string {
					st := structMemo.Get()
					if !st.valid {
						return nil
					}
					return st.occWinIDs
				}, func(id string) string { return id }, func(winID string) {
					wID := winID
					stateMemo := ui.NewMemo(func() stackOccludedViewState {
						trackOcc()
						return resolveOccState(wID, true)
					})
					hovered := ui.NewSignal(false)
					strip := ui.ButtonBase().Key("cv-strip-"+wID).Style(
						mygostyle.Position(mygostyle.Absolute), mygostyle.Left(0),
						mygostyle.Top(func() float32 { return poseMemo.Get().occRects[wID].top }),
						mygostyle.Width(func() float32 { return poseMemo.Get().occRects[wID].width }),
						mygostyle.Height(canvasStackStripH), mygostyle.Padding(0, 10),
						mygostyle.Radius(8),
						mygostyle.Background(func() mygostyle.Color {
							if hovered.Get() {
								return p.CardHover
							}
							return p.SurfaceSub
						}),
						mygostyle.BorderWidth(1.2),
						mygostyle.BorderColor(func() mygostyle.Color {
							if hovered.Get() {
								return p.AccentBorder
							}
							if stateMemo.Get().hasAlert {
								return p.Warning.Alpha(0.52)
							}
							return p.BorderStrong
						}),
						mygostyle.Align(mygostyle.Center), mygostyle.Gap(6), mygostyle.Cursor(mygostyle.CursorPointer),
						mygostyle.ZIndex(func() int { return poseMemo.Get().occRects[wID].z }),
					).Label(func() string {
						if t := stateMemo.Get().title; t != "" {
							return t
						}
						return wID
					})
					strip.OnHover(hovered.Set)
					strip.Children(func() {
						ui.Box().Style(
							uikit.SizeAttr(6.5, 6.5), mygostyle.Radius(99), mygostyle.NoShrink(true),
							mygostyle.Background(func() mygostyle.Color { return stateMemo.Get().dotColor }),
						)
						ui.Text(func() string {
							num := stateMemo.Get().layerNum
							if num <= 0 {
								return ""
							}
							return fmt.Sprintf("#%d", num)
						}).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
						ui.Box().Style(
							mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.NoShrink(true),
							mygostyle.Background(func() mygostyle.Color {
								if stateMemo.Get().isWSL {
									return p.CyanSoft
								}
								return p.AccentSoft
							}),
						).Children(func() {
							ui.Text(func() string {
								if stateMemo.Get().isWSL {
									return "WSL"
								}
								return "Win"
							}).Style(
								mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.SingleLine(true),
								mygostyle.TextColor(func() mygostyle.Color {
									if stateMemo.Get().isWSL {
										return p.Cyan
									}
									return p.Accent
								}),
							)
						})
						ui.Text(func() string {
							return stateMemo.Get().title
						}).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextSecondary), mygostyle.MaxWidth(220), mygostyle.SingleLine(true))
						ui.Show(func() bool {
							return stateMemo.Get().tail != ""
						}, func() {
							ui.Text("·").Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
						})
						ui.Text(func() string {
							return stateMemo.Get().tail
						}).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())), mygostyle.TextColor(p.TextMuted), mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
						ui.Show(func() bool {
							return stateMemo.Get().hasAlert
						}, func() {
							m.renderGentleAlertTag(p)
						})
					})
					strip.OnClick(uikit.Action(func() {
						m.promoteCanvasStackCard(wID)
					}))
				})
			}
		})

		// Active front card: mounted stably per front window ID
		ui.DynamicOn(func() string {
			st := structMemo.Get()
			if !st.valid {
				return ""
			}
			return st.frontWinID
		}, func(frontWinID string) {
			if frontWinID == "" {
				return
			}
			frontBox := ui.Box().Key("cv-win-"+frontWinID).Style(
				mygostyle.Position(mygostyle.Absolute),
				mygostyle.Left(func() float32 { return poseMemo.Get().frontLeftX }),
				mygostyle.Top(func() float32 { return poseMemo.Get().frontTopY }),
				mygostyle.Width(func() float32 { return poseMemo.Get().stackW }),
				mygostyle.Height(func() float32 { return poseMemo.Get().activeH }),
				mygostyle.Radius(10), mygostyle.Background(p.Canvas), mygostyle.BorderWidth(1.4),
				mygostyle.BorderColor(func() mygostyle.Color {
					m.canvasRev.Track()
					if m.codeWS.CanvasFocusedWinID == frontWinID {
						return p.AccentBorder
					}
					return p.BorderStrong
				}),
				mygostyle.Shadow(mygostyle.BoxShadow{X: 0, Y: 10, Blur: 28, Spread: 0, Color: p.ShadowCard}),
				mygostyle.Overflow(mygostyle.Clip), mygostyle.ZIndex(100),
			)

			frontBox.Children(func() {
				ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
					ui.Box().Style(
						mygostyle.Width(mygostyle.Fill), mygostyle.Height(2),
						mygostyle.Background(func() mygostyle.Color {
							m.canvasRev.Track()
							if m.codeWS.CanvasFocusedWinID == frontWinID {
								return p.Accent
							}
							return p.Accent.Alpha(0.45)
						}),
						mygostyle.NoShrink(true),
					)

					titleBar := ui.Row().Key("cv-whdr-"+frontWinID).Unselectable().Style(mygostyle.Height(33), mygostyle.NoShrink(true), mygostyle.Padding(0, 9), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Card), mygostyle.BorderColor(p.Divider), mygostyle.Cursor(mygostyle.CursorMove), mygostyle.BorderWidth(0, 0, 1, 0))
					bindCanvasPointerDrag(
						titleBar,
						func(_ ui.PointerEvent) {
							g := m.computeCanvasStackGeom(stackKey)
							if g.valid && !m.isCardGroupRenaming(g.frontSess) {
								m.codeWS.CanvasPanHandle.Focus()
							}
						},
						func(dx, dy float32) {
							g := m.computeCanvasStackGeom(stackKey)
							if !g.valid || m.isCardGroupRenaming(g.frontSess) {
								return
							}
							m.raiseCanvasWindow(frontWinID)
							zoom := clampCanvasZoom(cv.Zoom)
							newX := g.stackX + dx/zoom
							newY := g.stackY + dy/zoom
							newFolder := g.frontW.FolderID
							cx, cy := newX+g.stackW/2, newY+g.totalH/2
							for _, z := range cv.Zones {
								if cx >= z.X && cx <= z.X+z.W && cy >= z.Y && cy <= z.Y+z.H {
									newFolder = z.FolderID
									break
								}
							}
							for _, idx := range g.memberIdx {
								cv.Windows[idx].X = newX
								cv.Windows[idx].Y = newY
								cv.Windows[idx].FolderID = newFolder
							}
							m.markCanvasGeomDirty()
						},
						func() {
							uikit.Action(func() {
								g := m.computeCanvasStackGeom(stackKey)
								if !g.valid || m.isCardGroupRenaming(g.frontSess) {
									return
								}
								m.raiseCanvasWindow(frontWinID)
								m.flyCanvasToRect(g.stackX, g.stackY, g.stackW, g.totalH, 1.0)
							})()
						},
						nil,
					)
					titleBar.ContextMenu(func(menu *ui.Menu) {
						g := m.computeCanvasStackGeom(stackKey)
						if !g.valid {
							return
						}
						frontTabs, _, _ := m.cardTabSessions(g.frontSess)
						menu.Submenu(i18n.T("t_codews_dock_card_add_subtab"), func(sub *ui.Menu) {
							sub.Item(i18n.T("t_codews_dock_stack_new_term")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
								m.launchCardSubTab(g.frontSess, "", "", "", "")
							}))
							sub.Separator()
							m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
								m.launchCardSubTab(g.frontSess, target, agentID, "", "")
							})
						}).Icon(uikit.MenuIconForSVG(uikit.IconPlus))
						menu.Item(i18n.T("t_codews_mt_rename_term")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
							m.beginRenameWorkspaceTermAt(g.activeSub, termRenameCard)
						}))
						menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
							m.copyEmbeddedSessionAllText(g.activeSub)
						}))
						menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).OnClick(uikit.Action(func() {
							if g.activeSub != nil {
								m.pasteEmbeddedTerminalClipboardImageChoosePath(g.activeSub.activePane())
							}
						}))
						menu.Separator()
						menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
							m.closeTerminalSession(g.activeSub.ID)
							m.syncCardTabGroups()
						}))
						if len(frontTabs) > 1 {
							menu.Item(i18n.T("t_codews_stack_close_layer_confirm_btn")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
								m.requestRemoveCanvasWindow(frontWinID)
							}))
						}
					})

					titleBar.Children(func() {
						ui.Box().Style(
							uikit.SizeAttr(6.5, 6.5), mygostyle.Radius(99), mygostyle.NoShrink(true),
							mygostyle.Background(func() mygostyle.Color {
								m.canvasRev.Track()
								_ = m.termRev.Get()
								g := m.computeCanvasStackGeom(stackKey)
								if !g.valid {
									return p.TextMuted
								}
								return m.workspaceTerminalStatusDot(p, g.activeSub)
							}),
						)
						ui.Show(func() bool {
							m.canvasRev.Track()
							_ = m.termRev.Get()
							g := m.computeCanvasStackGeom(stackKey)
							return g.valid && len(g.memberIdx) > 1
						}, func() {
							ui.Box().Style(mygostyle.Padding(1, 5), mygostyle.Radius(5), mygostyle.Background(p.AccentSoft), mygostyle.NoShrink(true)).Children(func() {
								ui.Text(func() string {
									m.canvasRev.Track()
									_ = m.termRev.Get()
									g := m.computeCanvasStackGeom(stackKey)
									return fmt.Sprintf("#%d", g.activePos+1)
								}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(500))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
							})
						})
						if g0 := m.computeCanvasStackGeom(stackKey); g0.valid && g0.frontSess != nil {
							m.renderCardHeaderTabArea(p, "cv-front-"+frontWinID, g0.frontSess, func(tid string) {
								m.closeTerminalSession(tid)
								m.syncCardTabGroups()
							})
						}
						type cvStackBadgesKey struct {
							badgesHash uint64
							locale     string
						}
						ui.DynamicOn(func() cvStackBadgesKey {
							m.canvasRev.Track()
							_ = m.termRev.Get()
							g := m.computeCanvasStackGeom(stackKey)
							if !g.valid {
								return cvStackBadgesKey{}
							}
							return cvStackBadgesKey{badgesHash: m.hashSessionBadges(g.activeSub), locale: i18n.Active()}
						}, func(_ cvStackBadgesKey) {
							if g := m.computeCanvasStackGeom(stackKey); g.valid {
								m.renderSessionStatusBadges(p, g.activeSub)
							}
						})
						ui.Show(func() bool {
							m.canvasRev.Track()
							_ = m.termRev.Get()
							g := m.computeCanvasStackGeom(stackKey)
							return g.valid && len(g.memberIdx) > 1
						}, func() {
							uikit.RenderPillButton(p, "cv-pop-"+frontWinID, uikit.IconExternalLink, i18n.T("t_codews_canvas_stack_pop"), false, func() {
								m.popCanvasWindowOutOfStack(frontWinID)
							})
						})
						uikit.RenderPillButton(p, "cv-wfoc-"+frontWinID, uikit.IconMaximize, i18n.T("t_codews_canvas_focus_100"), false, func() {
							if g := m.computeCanvasStackGeom(stackKey); g.valid {
								m.raiseCanvasWindow(frontWinID)
								m.flyCanvasToRect(g.stackX, g.stackY, g.stackW, g.totalH, 1.0)
								m.canvasRev.Bump()
							}
						})
					})

					winBody := ui.Column().Key("cv-wbody-"+frontWinID).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
					ui.Watch(winBody.FocusWithin, func(focused, _ bool) {
						focusTracker.set("stack-"+frontWinID, focused)
						if focused {
							if m.codeWS.CanvasFocusedWinID != frontWinID {
								m.codeWS.CanvasFocusedWinID = frontWinID
								m.codeWS.CanvasFocusedStack = stackKey
								m.canvasRev.Bump()
							}
						}
					})
					ui.OnCleanup(func() {
						focusTracker.set("stack-"+frontWinID, false)
					})
					winBody.OnScroll(func(ev ui.ScrollEvent) bool {
						if ev.Mods&(ui.Ctrl|ui.Super) != 0 {
							return false
						}
						return true
					})
					winBody.Children(func() {
						ui.DynamicOn(func() canvasTermBodyKey {
							m.canvasRev.Track()
							_ = m.termRev.Get()
							zoomedOut := zoomedOutSig.Get()
							st := structMemo.Get()
							if !st.valid || st.frontWinID == "" {
								return canvasTermBodyKey{}
							}
							item, ok := st.byWinID[st.frontWinID]
							if !ok || item.sess == nil {
								return canvasTermBodyKey{}
							}
							_, _, activeSub := m.cardTabSessions(item.sess)
							if activeSub == nil {
								activeSub = item.sess
							}
							return canvasTermBodyKey{
								sessionID: activeSub.ID,
								zoomedOut: zoomedOut,
							}
						}, func(bk canvasTermBodyKey) {
							if bk.sessionID == "" {
								return
							}
							sub := m.workspaceFindSessionByID(bk.sessionID)
							if sub == nil {
								return
							}
							if bk.zoomedOut {
								ui.DynamicOn(func() uint64 {
									m.termRev.Track()
									_ = m.canvasRev.Get()
									return hashTailPreviewLines(terminalTailPreviewLines(sub, 4))
								}, func(_ uint64) {
									lines := terminalTailPreviewLines(sub, 4)
									ui.Column().Style(mygostyle.Grow(1), mygostyle.Padding(12), mygostyle.Gap(5)).Children(func() {
										for _, ln := range lines {
											ui.Text(ln).Style(mygostyle.FontSize(p.FS(13)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())), mygostyle.TextColor(p.Text), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
										}
									})
								})
							} else {
								m.renderTerminalSplitNode(p, sub, sub.Root)
							}
						})
					})
				})

				grip := ui.Box().Key("cv-resize-"+frontWinID).Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Right(0), mygostyle.Bottom(0), mygostyle.Cursor(mygostyle.CursorResizeNWSE), mygostyle.ZIndex(5), uikit.SizeAttr(18, 18))
				gripCol := p.TextMuted.Alpha(0.55)
				grip.Draw(func(pt *ui.Painter, r ui.Rect) {
					pt.Line(r.X+6, r.Y+15, r.X+15, r.Y+6, 1.5, gripCol)
					pt.Line(r.X+11, r.Y+15, r.X+15, r.Y+11, 1.5, gripCol)
				})
				bindCanvasPointerDrag(
					grip,
					nil,
					func(dx, dy float32) {
						g := m.computeCanvasStackGeom(stackKey)
						if !g.valid {
							return
						}
						m.raiseCanvasWindow(frontWinID)
						zoom := clampCanvasZoom(cv.Zoom)
						nextW := max(float32(340), min(float32(1400), g.stackW+dx/zoom))
						nextH := max(float32(220), min(float32(1000), g.activeH+dy/zoom))
						for _, idx := range g.memberIdx {
							cv.Windows[idx].W = nextW
							cv.Windows[idx].H = nextH
						}
						m.markCanvasGeomDirty()
					},
					nil,
					nil,
				)
			})
		})
	})
}

func (m *Module) findCanvasWindowByID(winID string) *codews.CanvasWindow {
	cv := &m.codeWS.Data.Canvas
	if len(cv.Windows) == 0 || winID == "" {
		return nil
	}
	idx := m.ensureCanvasIndex()
	if i, ok := idx.winByID[winID]; ok && i >= 0 && i < len(cv.Windows) && cv.Windows[i].ID == winID {
		return &cv.Windows[i]
	}
	m.invalidateCanvasIndex()
	idx = m.ensureCanvasIndex()
	if i, ok := idx.winByID[winID]; ok && i >= 0 && i < len(cv.Windows) && cv.Windows[i].ID == winID {
		return &cv.Windows[i]
	}
	return nil
}

func (m *Module) renderCanvasFreeWindow(p uikit.Palette, winID string, focusTracker *canvasFocusTracker) {
	cv := &m.codeWS.Data.Canvas
	geomSig := m.canvasGeomSignal()
	zoomedOutSig := m.canvasZoomedOutSignal()
	wInit := m.findCanvasWindowByID(winID)
	if wInit == nil {
		return
	}
	if wInit.W < 300 {
		wInit.W = 300
	}
	if wInit.H < 200 {
		wInit.H = 200
	}
	if wInit.Kind == "term" && m.workspaceFindSessionByID(wInit.SessionID) == nil {
		return
	}

	winBox := ui.Box().Key("cv-win-"+winID).Style(
		mygostyle.Position(mygostyle.Absolute),
		mygostyle.Left(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if w := m.findCanvasWindowByID(winID); w != nil {
				return w.X
			}
			return 0
		}),
		mygostyle.Top(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if w := m.findCanvasWindowByID(winID); w != nil {
				return w.Y
			}
			return 0
		}),
		mygostyle.Width(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if w := m.findCanvasWindowByID(winID); w != nil {
				return max(float32(300), w.W)
			}
			return 300
		}),
		mygostyle.Height(func() float32 {
			_ = geomSig.Get()
			m.canvasRev.Track()
			if w := m.findCanvasWindowByID(winID); w != nil {
				return max(float32(200), w.H)
			}
			return 200
		}),
		mygostyle.Radius(10), mygostyle.Background(p.Canvas),
		mygostyle.BorderWidth(1.5),
		mygostyle.BorderColor(func() mygostyle.Color {
			m.canvasRev.Track()
			_ = m.termRev.Get()
			if m.codeWS.CanvasFocusedWinID == winID {
				return p.AccentBorder
			}
			if w := m.findCanvasWindowByID(winID); w != nil && w.Kind == "term" {
				if ts := m.workspaceFindSessionByID(w.SessionID); ts != nil && m.cardHasExplicitAlert(ts) {
					return p.Warning.Alpha(0.55)
				}
			}
			return p.BorderStrong
		}),
		mygostyle.Shadow(mygostyle.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: 0, Color: p.ShadowCard}),
		mygostyle.Overflow(mygostyle.Clip),
		mygostyle.ZIndex(func() int {
			m.canvasRev.Track()
			if w := m.findCanvasWindowByID(winID); w != nil {
				return 10 + w.Z
			}
			return 10
		}),
	)

	winBox.Children(func() {
		ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
			titleBar := ui.Row().Key("cv-whdr-"+winID).Unselectable().Style(mygostyle.Height(34), mygostyle.NoShrink(true), mygostyle.Padding(0, 9), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Card), mygostyle.BorderColor(p.Divider), mygostyle.Cursor(mygostyle.CursorMove), mygostyle.BorderWidth(0, 0, 1, 0))
			isRenaming := func() bool {
				w := m.findCanvasWindowByID(winID)
				if w == nil || w.Kind != "term" {
					return false
				}
				ts := m.workspaceFindSessionByID(w.SessionID)
				return ts != nil && m.isCardGroupRenaming(ts)
			}
			bindCanvasPointerDrag(
				titleBar,
				func(_ ui.PointerEvent) {
					if !isRenaming() {
						m.codeWS.CanvasPanHandle.Focus()
					}
				},
				func(dx, dy float32) {
					if isRenaming() {
						return
					}
					w := m.findCanvasWindowByID(winID)
					if w == nil {
						return
					}
					m.raiseCanvasWindow(winID)
					zoom := clampCanvasZoom(cv.Zoom)
					w.X += dx / zoom
					w.Y += dy / zoom
					cx, cy := w.X+w.W/2, w.Y+w.H/2
					for _, z := range cv.Zones {
						if cx >= z.X && cx <= z.X+z.W && cy >= z.Y && cy <= z.Y+z.H {
							w.FolderID = z.FolderID
							break
						}
					}
					m.markCanvasGeomDirty()
				},
				func() {
					uikit.Action(func() {
						if isRenaming() {
							return
						}
						if w := m.findCanvasWindowByID(winID); w != nil {
							m.raiseCanvasWindow(winID)
							m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 1.0)
						}
					})()
				},
				nil,
			)

			if wInit.Kind == "term" {
				titleBar.ContextMenu(func(menu *ui.Menu) {
					w := m.findCanvasWindowByID(winID)
					if w == nil {
						return
					}
					termSess := m.workspaceFindSessionByID(w.SessionID)
					if termSess == nil {
						return
					}
					freeTabs, _, activeSub := m.cardTabSessions(termSess)
					if activeSub == nil {
						activeSub = termSess
					}
					menu.Submenu(i18n.T("t_codews_dock_card_add_subtab"), func(sub *ui.Menu) {
						sub.Item(i18n.T("t_codews_dock_stack_new_term")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
							m.launchCardSubTab(termSess, "", "", "", "")
						}))
						sub.Separator()
						m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
							m.launchCardSubTab(termSess, target, agentID, "", "")
						})
					}).Icon(uikit.MenuIconForSVG(uikit.IconPlus))
					menu.Item(i18n.T("t_codews_mt_rename_term")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
						m.beginRenameWorkspaceTermAt(activeSub, termRenameCard)
					}))
					menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
						m.copyEmbeddedSessionAllText(activeSub)
					}))
					menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).OnClick(uikit.Action(func() {
						if activeSub != nil {
							m.pasteEmbeddedTerminalClipboardImageChoosePath(activeSub.activePane())
						}
					}))
					menu.Separator()
					menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
						m.closeTerminalSession(activeSub.ID)
						m.syncCardTabGroups()
					}))
					if len(freeTabs) > 1 {
						menu.Item(i18n.T("t_codews_stack_close_layer_confirm_btn")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
							m.requestRemoveCanvasWindow(winID)
						}))
					}
				})
			}

			titleBar.Children(func() {
				if wInit.Kind == "term" {
					termSess0 := m.workspaceFindSessionByID(wInit.SessionID)
					ui.Box().Style(
						uikit.SizeAttr(6.5, 6.5), mygostyle.Radius(99), mygostyle.NoShrink(true),
						mygostyle.Background(func() mygostyle.Color {
							m.canvasRev.Track()
							_ = m.termRev.Get()
							w := m.findCanvasWindowByID(winID)
							if w == nil {
								return p.TextMuted
							}
							ts := m.workspaceFindSessionByID(w.SessionID)
							if ts == nil {
								return p.TextMuted
							}
							_, _, activeSub := m.cardTabSessions(ts)
							if activeSub == nil {
								activeSub = ts
							}
							return m.workspaceTerminalStatusDot(p, activeSub)
						}),
					)
					if termSess0 != nil {
						m.renderCardHeaderTabArea(p, "cv-free-"+winID, termSess0, func(tid string) {
							m.closeTerminalSession(tid)
							m.syncCardTabGroups()
						})
					}
					type cvFreeBadgesKey struct {
						badgesHash uint64
						locale     string
					}
					ui.DynamicOn(func() cvFreeBadgesKey {
						m.canvasRev.Track()
						_ = m.termRev.Get()
						w := m.findCanvasWindowByID(winID)
						if w == nil {
							return cvFreeBadgesKey{}
						}
						ts := m.workspaceFindSessionByID(w.SessionID)
						if ts == nil {
							return cvFreeBadgesKey{}
						}
						_, _, activeSub := m.cardTabSessions(ts)
						if activeSub == nil {
							activeSub = ts
						}
						w.Title = activeSub.displayTitle()
						return cvFreeBadgesKey{badgesHash: m.hashSessionBadges(activeSub), locale: i18n.Active()}
					}, func(_ cvFreeBadgesKey) {
						if w := m.findCanvasWindowByID(winID); w != nil {
							if ts := m.workspaceFindSessionByID(w.SessionID); ts != nil {
								_, _, activeSub := m.cardTabSessions(ts)
								if activeSub == nil {
									activeSub = ts
								}
								m.renderSessionStatusBadges(p, activeSub)
							}
						}
					})
					uikit.RenderPillButton(p, "cv-snap-"+winID, uikit.IconLayers, i18n.T("t_codews_canvas_stack_snap"), false, func() {
						m.snapCanvasWindowIntoStack(winID)
					})
					uikit.RenderPillButton(p, "cv-wfoc-"+winID, uikit.IconMaximize, i18n.T("t_codews_canvas_focus_100"), false, func() {
						if w := m.findCanvasWindowByID(winID); w != nil {
							m.raiseCanvasWindow(winID)
							m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 1.0)
							m.canvasRev.Bump()
						}
					})
				} else {
					ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(13, 13), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
					ui.Text(func() string {
						m.canvasRev.Track()
						if w := m.findCanvasWindowByID(winID); w != nil {
							return firstNonEmpty(w.Title, w.Kind)
						}
						return ""
					}).Style(mygostyle.FontSize(p.FS(12)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text), mygostyle.Grow(1), mygostyle.SingleLine(true))
					uikit.RenderPillButton(p, "cv-wfoc-"+winID, uikit.IconMaximize, i18n.T("t_codews_canvas_focus_100"), false, func() {
						if w := m.findCanvasWindowByID(winID); w != nil {
							m.raiseCanvasWindow(winID)
							m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 1.0)
							m.canvasRev.Bump()
						}
					})
					cls := ui.ButtonBase().Key("cv-wcls-"+winID).Style(
						uikit.SizeAttr(20, 20), mygostyle.Radius(4), mygostyle.Align(mygostyle.Center),
						mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer),
						mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
					).Label(i18n.T("t_common_close"))
					cls.Children(func() {
						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.TextMuted))
					})
					cls.OnClick(uikit.Action(func() {
						m.requestRemoveCanvasWindowAt(winID, cls.Bounds())
					}))
				}
			})

			winBody := ui.Column().Key("cv-wbody-"+winID).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
			ui.Watch(winBody.FocusWithin, func(focused, _ bool) {
				focusTracker.set("free-"+winID, focused)
				if focused && m.codeWS.CanvasFocusedWinID != winID {
					m.codeWS.CanvasFocusedWinID = winID
					m.canvasRev.Bump()
				}
			})
			ui.OnCleanup(func() {
				focusTracker.set("free-"+winID, false)
			})
			winBody.OnScroll(func(ev ui.ScrollEvent) bool {
				if ev.Mods&(ui.Ctrl|ui.Super) != 0 {
					return false
				}
				return true
			})

			winBody.Children(func() {
				if wInit.Kind == "term" {
					ui.DynamicOn(func() canvasTermBodyKey {
						m.canvasRev.Track()
						_ = m.termRev.Get()
						zoomedOut := zoomedOutSig.Get()
						w := m.findCanvasWindowByID(winID)
						if w == nil {
							return canvasTermBodyKey{}
						}
						termSess := m.workspaceFindSessionByID(w.SessionID)
						if termSess == nil {
							return canvasTermBodyKey{}
						}
						_, _, activeSub := m.cardTabSessions(termSess)
						if activeSub == nil {
							activeSub = termSess
						}
						return canvasTermBodyKey{
							sessionID: activeSub.ID,
							zoomedOut: zoomedOut,
						}
					}, func(bk canvasTermBodyKey) {
						if bk.sessionID == "" {
							return
						}
						sub := m.workspaceFindSessionByID(bk.sessionID)
						if sub == nil {
							return
						}
						if bk.zoomedOut {
							ui.DynamicOn(func() uint64 {
								m.termRev.Track()
								_ = m.canvasRev.Get()
								return hashTailPreviewLines(terminalTailPreviewLines(sub, 4))
							}, func(_ uint64) {
								lines := terminalTailPreviewLines(sub, 4)
								ui.Column().Style(mygostyle.Grow(1), mygostyle.Padding(12), mygostyle.Gap(5)).Children(func() {
									for _, ln := range lines {
										ui.Text(ln).Style(mygostyle.FontSize(p.FS(13)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())), mygostyle.TextColor(p.Text), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
									}
								})
							})
						} else {
							m.renderTerminalSplitNode(p, sub, sub.Root)
						}
					})
				} else {
					noteSig := ui.NewSignal(wInit.NoteText)
					ui.Watch(noteSig.Get, func(val, _ string) {
						if w := m.findCanvasWindowByID(winID); w != nil && w.NoteText != val {
							w.NoteText = val
							m.markCanvasDirty()
						}
					})
					ui.Column().Style(mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Padding(10), mygostyle.Background(p.WarningSoft.Alpha(0.35))).Children(func() {
						ui.TextAreaBase(noteSig).
							Placeholder(i18n.T("t_codews_canvas_note_placeholder")).
							Key("cv-note-inp-"+winID).
							Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.FontSize(p.FS(12.5)), mygostyle.TextColor(p.Text)).
							Label(wInit.Title)
					})
				}
			})
		})

		grip := ui.Box().Key("cv-resize-"+winID).Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Right(0), mygostyle.Bottom(0), mygostyle.Cursor(mygostyle.CursorResizeNWSE), mygostyle.ZIndex(5), uikit.SizeAttr(18, 18))
		gripCol := p.TextMuted.Alpha(0.55)
		grip.Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Line(r.X+6, r.Y+15, r.X+15, r.Y+6, 1.5, gripCol)
			pt.Line(r.X+11, r.Y+15, r.X+15, r.Y+11, 1.5, gripCol)
		})
		bindCanvasPointerDrag(
			grip,
			nil,
			func(dx, dy float32) {
				w := m.findCanvasWindowByID(winID)
				if w == nil {
					return
				}
				m.raiseCanvasWindow(winID)
				zoom := clampCanvasZoom(cv.Zoom)
				w.W = max(float32(320), min(float32(1400), w.W+dx/zoom))
				w.H = max(float32(220), min(float32(1050), w.H+dy/zoom))
				m.markCanvasGeomDirty()
			},
			nil,
			nil,
		)
	})
}

func (m *Module) renderCanvasMinimap(p uikit.Palette) {
	cv := &m.codeWS.Data.Canvas
	poseSig := m.canvasPoseSignal()
	const (
		mmW   = float32(220)
		mmH   = float32(140)
		mmPad = float32(10)
	)

	computeBounds := func() (minX, minY, mmScale float32) {
		idx := m.ensureCanvasIndex()
		minX, minY = idx.boundsMinX, idx.boundsMinY
		maxX, maxY := idx.boundsMaxX, idx.boundsMaxY
		worldW := max(float32(600), maxX-minX+120)
		worldH := max(float32(400), maxY-minY+120)
		scaleX := (mmW - mmPad*2) / worldW
		scaleY := (mmH - mmPad*2) / worldH
		return minX, minY, min(scaleX, scaleY)
	}

	mmBox := ui.Box().Key("cws-canvas-minimap").Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Right(12), mygostyle.Bottom(12), mygostyle.Width(mmW), mygostyle.Height(mmH), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.ZIndex(30))
	uikit.StyleFloatingPanel(mmBox, p, 10, true)

	ui.Effect(func() {
		_ = poseSig.Get()
		m.canvasRev.Track()
		_ = m.termRev.Get()
		mmBox.Repaint()
	})

	mmBox.Draw(func(pt *ui.Painter, r ui.Rect) {
		minX, minY, mmScale := computeBounds()
		sessByID := m.ensureCanvasSessionLookup()
		toRect := func(wx, wy, ww, wh float32) ui.Rect {
			return ui.Rect{
				X: r.X + mmPad + (wx-minX)*mmScale,
				Y: r.Y + mmPad + (wy-minY)*mmScale,
				W: max(float32(3), ww*mmScale),
				H: max(float32(3), wh*mmScale),
			}
		}
		for _, z := range cv.Zones {
			acc, soft := canvasZoneColors(p, z.ColorTag)
			zr := toRect(z.X, z.Y, z.W, z.H)
			pt.Fill(zr, soft, 3)
			pt.Border(zr, acc.Alpha(0.75), 1, 3)
		}
		for _, w := range cv.Windows {
			col := p.Cyan
			if w.Kind == "term" {
				if ts := sessByID[w.SessionID]; ts != nil {
					if m.cardHasExplicitAlert(ts) {
						col = p.Warning
					} else if !isSessionWSL(ts) {
						col = p.Accent
					}
				}
			} else {
				col = p.Warning
			}
			wr := toRect(w.X, w.Y, w.W, w.H)
			pt.Fill(wr, col.Alpha(0.75), 2)
		}
		vw := max(float32(300), m.codeWS.CanvasViewportW)
		vh := max(float32(200), m.codeWS.CanvasViewportH)
		zNow := clampCanvasZoom(cv.Zoom)
		vr := toRect(-cv.CamX/zNow, -cv.CamY/zNow, vw/zNow, vh/zNow)
		pt.Fill(vr, p.Accent.Alpha(0.10), 2)
		pt.Border(vr, p.Accent, 1.5, 2)
	})

	dragging := false
	panTo := func(px, py float32) {
		minX, minY, mmScale := computeBounds()
		vw := max(float32(300), m.codeWS.CanvasViewportW)
		vh := max(float32(200), m.codeWS.CanvasViewportH)
		zNow := clampCanvasZoom(cv.Zoom)
		targetWorldX := minX + (px-mmPad)/mmScale
		targetWorldY := minY + (py-mmPad)/mmScale
		cv.CamX = vw/2 - targetWorldX*zNow
		cv.CamY = vh/2 - targetWorldY*zNow
		m.markCanvasDirty()
	}
	mmBox.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 {
				dragging = true
				panTo(ev.X, ev.Y)
			}
		case ui.PointerMove:
			if dragging {
				panTo(ev.X, ev.Y)
			}
		case ui.PointerRelease, ui.PointerCancel:
			dragging = false
		}
	})
}
