package ui

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/fuzzy"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	maxSavedWorkspaceTerms       = 24
	maxSavedFolderTemplates      = 24
	maxVisibleDockVerticalStrips = 4
	maxVisibleDockSpines         = 5
	maxVisibleCanvasStrips       = 6
	maxVisibleCanvasSpines       = 6
	lazyBatchLaunchSize          = 3
	lazyBatchStaggerDelay        = 180 * time.Millisecond
)

// --- 1. 同目录多终端自动编号与内联重命名 ---

func stripTrailingCopyNumber(title string) string {
	t := strings.TrimSpace(title)
	idx := strings.LastIndex(t, " #")
	if idx <= 0 || idx+2 >= len(t) {
		return t
	}
	suffix := t[idx+2:]
	if n, err := strconv.Atoi(suffix); err == nil && n >= 2 {
		return strings.TrimSpace(t[:idx])
	}
	return t
}

// dedupeWorkspaceTermTitle 为同目录或工作区内同名终端自动分配最小可用编号（#2、#3...），
// 避免同一项目下启动 10+ 个终端时标题完全相同无法区分。
func (m *Module) dedupeWorkspaceTermTitle(baseTitle string) string {
	base := strings.TrimSpace(baseTitle)
	if base == "" {
		return ""
	}
	canonical := stripTrailingCopyNumber(base)
	usedBase := false
	usedNums := make(map[int]bool)

	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		candidates := []string{
			strings.TrimSpace(s.CustomTitle),
			strings.TrimSpace(s.AutoTitle),
		}
		if ap := s.activePane(); ap != nil {
			candidates = append(candidates, strings.TrimSpace(ap.Title))
		}
		for _, cur := range candidates {
			if cur == "" {
				continue
			}
			if strings.EqualFold(cur, canonical) {
				usedBase = true
			}
			if idx := strings.LastIndex(cur, " #"); idx > 0 && idx+2 < len(cur) {
				if strings.EqualFold(strings.TrimSpace(cur[:idx]), canonical) {
					if n, err := strconv.Atoi(cur[idx+2:]); err == nil && n >= 2 {
						usedNums[n] = true
					}
				}
			}
		}
	}

	if !usedBase && len(usedNums) == 0 {
		return base
	}
	for n := 2; n < 1000; n++ {
		if !usedNums[n] {
			return fmt.Sprintf("%s #%d", canonical, n)
		}
	}
	return fmt.Sprintf("%s #%d", canonical, len(m.term.Sessions)+1)
}

const (
	termRenameSidebar = "sidebar"
	termRenameLayer   = "layer"
	termRenameCard    = "card"
)

func (m *Module) beginRenameWorkspaceTerm(sess *embeddedTermSession) {
	m.beginRenameWorkspaceTermAt(sess, "")
}

func (m *Module) beginRenameWorkspaceTermAt(sess *embeddedTermSession, location string) {
	if sess == nil {
		return
	}
	m.codeWS.RenamingTermID = sess.ID
	m.codeWS.RenameTermLocation = location
	m.codeWS.RenameTermDraft = sess.displayTitle()
	m.codeWS.RenameTermFocusPending = true
	if m.codeWS.RenameTermInput != nil && m.codeWS.RenameTermInput.Valid() {
		m.codeWS.RenameTermInput.Focus()
		m.codeWS.RenameTermInput.SetTextSelection(0, math.MaxInt)
	}
	m.bumpTerminalLayout()
}

func (m *Module) renamingWorkspaceTermAt(sessionID, location string) bool {
	if sessionID == "" || m.codeWS.RenamingTermID != sessionID {
		return false
	}
	if m.codeWS.RenameTermLocation == "" ||
		(m.codeWS.RenameTermLocation != location && strings.HasPrefix(location, m.codeWS.RenameTermLocation+":")) {
		m.codeWS.RenameTermLocation = location
	}
	return m.codeWS.RenameTermLocation == location
}

func (m *Module) commitRenameWorkspaceTerm(sess *embeddedTermSession) {
	if sess == nil {
		m.codeWS.RenamingTermID = ""
		m.codeWS.RenameTermLocation = ""
		m.codeWS.RenameTermFocusPending = false
		m.bumpTerminalLayout()
		return
	}
	next := strings.TrimSpace(m.codeWS.RenameTermDraft)
	if next != "" {
		sess.CustomTitle = next
		for i := range m.codeWS.Data.Canvas.Windows {
			if m.codeWS.Data.Canvas.Windows[i].SessionID == sess.ID {
				m.codeWS.Data.Canvas.Windows[i].Title = next
			}
		}
		m.saveCodeWorkspaceAsync()
	}
	m.codeWS.RenamingTermID = ""
	m.codeWS.RenameTermLocation = ""
	m.codeWS.RenameTermFocusPending = false
	m.bumpTerminalLayout()
}

func (m *Module) cancelRenameWorkspaceTerm() {
	m.codeWS.RenamingTermID = ""
	m.codeWS.RenameTermLocation = ""
	m.codeWS.RenameTermDraft = ""
	m.codeWS.RenameTermFocusPending = false
	m.bumpTerminalLayout()
}

func (m *Module) renderInlineRenameTermInput(p uikit.Palette, key string, sess *embeddedTermSession, fontSize float32) {
	draftSig := uikit.BindString(&m.codeWS.RenameTermDraft)
	inp := ui.TextInputBase(draftSig).
		OnSubmit(func() {
			m.commitRenameWorkspaceTerm(sess)
		}).
		OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEnter:
				m.codeWS.RenameTermDraft = k.Text()
				m.commitRenameWorkspaceTerm(sess)
				return true
			case ui.KeyEscape:
				m.cancelRenameWorkspaceTerm()
				return true
			}
			return false
		})
	inp.Key(key).
		AutoFocus().
		Style(style.Grow(1), style.MinWidth(80), style.FontSize(fontSize), style.TextColor(p.Text)).
		Label(i18n.T("t_codews_mt_rename_term"))
	m.codeWS.RenameTermInput = inp
	if m.codeWS.RenameTermFocusPending {
		m.codeWS.RenameTermFocusPending = false
		inp.Focus()
		inp.SetTextSelection(0, math.MaxInt)
	}
}

// --- 2. 画布按环境/角色/子目录拆堆与自适应多列平铺网格 ---

func normalizeZoneStackGroupBy(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "role":
		return "role"
	case "subdir":
		return "subdir"
	default:
		return "env"
	}
}

func (m *Module) folderPathByID(folderID string) string {
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == folderID {
			return f.Path
		}
	}
	return ""
}

func sessionSubdirSlug(s *embeddedTermSession, folderPath string) string {
	if s == nil {
		return "root"
	}
	ap := s.activePane()
	if ap == nil {
		return "root"
	}
	cur := strings.TrimSpace(ap.currentDir())
	root := strings.TrimSpace(folderPath)
	if cur == "" || root == "" {
		return "root"
	}
	// 统一转换为斜杠小写前缀比对，兼容 Windows 路径与 /mnt/<drive> WSL 路径
	normWin := func(p string) string {
		p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
		return strings.TrimRight(p, "/")
	}
	cNorm := normWin(cur)
	rNorm := normWin(root)
	if wslRoot, ok := termkit.WindowsToWSLPath(root); ok && strings.HasPrefix(cNorm, "/") {
		rNorm = normWin(wslRoot)
	} else if _, unixRoot, ok := envscan.ToWSLUnixPath(root); ok && strings.HasPrefix(cNorm, "/") {
		rNorm = normWin(unixRoot)
	}
	cLow := strings.ToLower(cNorm)
	rLow := strings.ToLower(rNorm)
	if cLow == rLow {
		return "root"
	}
	if strings.HasPrefix(cLow, rLow+"/") {
		rel := strings.Trim(cNorm[len(rNorm)+1:], "/")
		if rel != "" {
			// 按一级子目录归类，防止深层路径拆出过多单卡片碎片堆
			if slash := strings.IndexByte(rel, '/'); slash > 0 {
				return rel[:slash]
			}
			return rel
		}
	}
	return "root"
}

func (m *Module) canvasStackGroupForSession(z *codews.CanvasZone, s *embeddedTermSession) string {
	if s == nil {
		return "win"
	}
	envKey := canvasDefaultStackGroupForSession(s)
	groupBy := "env"
	folderPath := ""
	if z != nil {
		groupBy = normalizeZoneStackGroupBy(z.StackGroupBy)
		folderPath = m.folderPathByID(z.FolderID)
	}
	switch groupBy {
	case "role":
		role := strings.ToLower(strings.TrimSpace(s.AgentID))
		if role == "" {
			role = "shell"
		}
		return envKey + ":" + role
	case "subdir":
		return "dir:" + sessionSubdirSlug(s, folderPath)
	default:
		return envKey
	}
}

func (m *Module) setCanvasZoneStackGroupBy(folderID, groupBy string) {
	m.ensureCanvasSynced()
	z := m.findCanvasZone(folderID)
	if z == nil {
		return
	}
	norm := normalizeZoneStackGroupBy(groupBy)
	if normalizeZoneStackGroupBy(z.StackGroupBy) == norm && normalizeZoneStackMode(z.StackMode) == "stacked" {
		return
	}
	z.StackGroupBy = norm
	z.StackMode = "stacked"
	cv := &m.codeWS.Data.Canvas
	for i := range cv.Windows {
		w := &cv.Windows[i]
		if w.Kind != "term" || w.FolderID != folderID {
			continue
		}
		sess := m.workspaceFindSessionByID(w.SessionID)
		w.StackGroup = m.canvasStackGroupForSession(z, sess)
	}
	m.relayoutCanvasZoneInternal(folderID)
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryClick, "workspace.canvas.group_by", "workspace", map[string]string{"group_by": norm})
}

// adaptiveCanvasTileColumns 根据项目区内终端数量自动选择最合理的网格列数（2..4 列）。
func adaptiveCanvasTileColumns(termCount int) int {
	if termCount <= 4 {
		return 2
	}
	if termCount <= 9 {
		return 3
	}
	cols := int(math.Ceil(math.Sqrt(float64(termCount))))
	if cols < 3 {
		cols = 3
	}
	if cols > 4 {
		cols = 4
	}
	return cols
}

func (m *Module) canvasZoneTermCount(folderID string) int {
	cnt := 0
	for _, w := range m.codeWS.Data.Canvas.Windows {
		if w.Kind == "term" && w.FolderID == folderID {
			cnt++
		}
	}
	return cnt
}

// --- 3. 智能护航：重启前台即启 + 后台懒启动 + 自适应回滚缓冲 ---

func (m *Module) totalEmbeddedPaneCount() int {
	total := 0
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		total += len(s.Panes)
	}
	return total
}

func (m *Module) lazyStandbySessionCount(folderID string) int {
	cnt := 0
	for _, s := range m.term.Sessions {
		if s == nil || !s.isLazyStandby() || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		if folderID != "" && !m.sessionBelongsToFolderID(s, folderID) {
			continue
		}
		cnt++
	}
	return cnt
}

func (s *embeddedTermSession) isLazyStandby() bool {
	if s == nil {
		return false
	}
	ap := s.activePane()
	return ap != nil && ap.LazyPending && ap.Term == nil
}

// savedDockBottomPaneOrder 将悬浮窗插回仍存活的原相邻窗格旁，保留当前底坞成员的相对顺序。
func savedDockBottomPaneOrder(paneIDs []string, tearOuts []*wsTearOutEntry) []string {
	if len(tearOuts) == 0 {
		return paneIDs
	}
	order := append([]string(nil), paneIDs...)
	pending := make(map[string]*wsTearOutEntry, len(tearOuts))
	var original []string
	for _, entry := range tearOuts {
		pending[entry.Session.ID] = entry
		if len(entry.OrigZoneOrder) > len(original) {
			original = entry.OrigZoneOrder
		}
	}
	entries := make([]*wsTearOutEntry, 0, len(tearOuts))
	for _, sid := range original {
		if entry := pending[sid]; entry != nil {
			entries = append(entries, entry)
			delete(pending, sid)
		}
	}
	for _, entry := range tearOuts {
		if pending[entry.Session.ID] != nil {
			entries = append(entries, entry)
			delete(pending, entry.Session.ID)
		}
	}
	indexOf := func(ids []string, target string) int {
		for i, id := range ids {
			if id == target {
				return i
			}
		}
		return -1
	}
	for _, entry := range entries {
		sid := entry.Session.ID
		if indexOf(order, sid) >= 0 {
			continue
		}
		insertAt := -1
		reference := original
		pos := indexOf(reference, sid)
		if pos < 0 {
			reference = entry.OrigZoneOrder
			pos = indexOf(reference, sid)
		}
		if pos >= 0 {
			for _, next := range reference[pos+1:] {
				if insertAt = indexOf(order, next); insertAt >= 0 {
					break
				}
			}
			if insertAt < 0 {
				for i := pos - 1; i >= 0; i-- {
					if prev := indexOf(order, reference[i]); prev >= 0 {
						insertAt = prev + 1
						break
					}
				}
			}
		}
		if insertAt < 0 {
			insertAt = len(order)
		}
		order = append(order, "")
		copy(order[insertAt+1:], order[insertAt:])
		order[insertAt] = sid
	}
	return order
}

func (m *Module) captureSavedWorkspaceTerminals() []codews.PersistedWorkspaceTerm {
	terms, _ := m.captureSavedWorkspaceTerminalsWithActive()
	return terms
}

func (m *Module) captureSavedWorkspaceTerminalsWithActive() ([]codews.PersistedWorkspaceTerm, map[string]string) {
	if m.isDemo() || m.cfg().Terminal.NormalizedSessionRestoreMode() == "off" {
		return nil, nil
	}
	if len(m.term.Sessions) == 0 && len(m.term.TearOutWindows) == 0 && len(m.codeWS.UnassignedLegacyTerms) == 0 {
		return nil, nil
	}
	includeContent := m.cfg().Terminal.NormalizedSessionRestoreMode() == "layout_and_content"
	curWSKey := m.activeWorkspaceScopeKey()

	canvasBySess := make(map[string]codews.CanvasWindow, len(m.codeWS.Data.Canvas.Windows))
	for _, w := range m.codeWS.Data.Canvas.Windows {
		if w.Kind == "term" && w.SessionID != "" {
			canvasBySess[w.SessionID] = w
		}
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		m.ensureDockSynced()
	}

	dockZoneBySess := make(map[string]string, len(m.term.Sessions))
	bgWSBySess := make(map[string]string)
	for idx, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		for _, sid := range st.Order {
			dockZoneBySess[sid] = fmt.Sprintf("top:%d", idx)
		}
	}
	for idx, z := range m.codeWS.DockBottomZones {
		if z == nil || len(z.PaneIDs) == 0 {
			continue
		}
		tag := fmt.Sprintf("bottom:%d", idx)
		for _, sid := range z.PaneIDs {
			dockZoneBySess[sid] = tag
		}
	}

	bgKeys := make([]string, 0, len(m.codeWS.DockWorkspaceStates))
	for k := range m.codeWS.DockWorkspaceStates {
		if k != "" && k != curWSKey {
			bgKeys = append(bgKeys, k)
		}
	}
	sort.Strings(bgKeys)
	for _, k := range bgKeys {
		rt := m.codeWS.DockWorkspaceStates[k]
		if rt == nil {
			continue
		}
		for idx, st := range rt.TopStacks {
			if st == nil {
				continue
			}
			tag := fmt.Sprintf("top:%d", idx)
			for _, sid := range st.Order {
				bgWSBySess[sid] = k
				if _, ok := dockZoneBySess[sid]; !ok {
					dockZoneBySess[sid] = tag
				}
			}
		}
		for idx, z := range rt.BottomZones {
			if z == nil || len(z.PaneIDs) == 0 {
				continue
			}
			tag := fmt.Sprintf("bottom:%d", idx)
			for _, sid := range z.PaneIDs {
				bgWSBySess[sid] = k
				if _, ok := dockZoneBySess[sid]; !ok {
					dockZoneBySess[sid] = tag
				}
			}
		}
	}

	for sid, place := range m.codeWS.DockPlacement {
		if place == "bottom" || place == "top" {
			if _, ok := dockZoneBySess[sid]; !ok {
				dockZoneBySess[sid] = place
			}
		}
	}

	findAnySession := func(sid string) *embeddedTermSession {
		if s := m.workspaceFindSessionByID(sid); s != nil {
			return s
		}
		if entry := m.term.TearOutWindows[sid]; entry != nil {
			return entry.Session
		}
		return nil
	}
	resolveSessionWSKey := func(s *embeddedTermSession) string {
		if s == nil {
			return ""
		}
		if wsKey := strings.TrimSpace(s.WorkspaceKey); wsKey != "" {
			return wsKey
		}
		if bgKey := bgWSBySess[s.ID]; bgKey != "" {
			return bgKey
		}
		return curWSKey
	}

	type saveTermItem struct {
		sess     *embeddedTermSession
		dockZone string
	}
	candidates := make([]saveTermItem, 0, len(m.term.Sessions)+len(m.term.TearOutWindows))
	seen := make(map[string]bool, len(m.term.Sessions)+len(m.term.TearOutWindows))
	addCandidate := func(s *embeddedTermSession, dz string) {
		if s == nil || s.IsService || s.WorkspaceKey == legacyUnassignedWorkspaceKey || seen[s.ID] {
			return
		}
		seen[s.ID] = true
		candidates = append(candidates, saveTermItem{sess: s, dockZone: dz})
	}
	tearOutIDs := m.sortedWorkspaceTearOutIDs()
	bottomTearOuts := make(map[string][]*wsTearOutEntry, len(tearOutIDs))
	for _, tid := range tearOutIDs {
		entry := m.term.TearOutWindows[tid]
		if entry != nil && entry.Session != nil && !entry.Session.IsService && entry.OrigSide != "top" && entry.OrigZoneID != "" {
			bottomTearOuts[entry.OrigZoneID] = append(bottomTearOuts[entry.OrigZoneID], entry)
		}
	}
	addBottomZone := func(zoneID string, idx int, paneIDs []string) {
		tag := fmt.Sprintf("bottom:%d", idx)
		for _, sid := range savedDockBottomPaneOrder(paneIDs, bottomTearOuts[zoneID]) {
			addCandidate(findAnySession(sid), tag)
		}
	}
	for idx, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		tag := fmt.Sprintf("top:%d", idx)
		for _, sid := range st.Order {
			addCandidate(findAnySession(sid), tag)
		}
	}
	for idx, z := range m.codeWS.DockBottomZones {
		if z == nil {
			continue
		}
		addBottomZone(z.ID, idx, z.PaneIDs)
	}
	for _, k := range bgKeys {
		rt := m.codeWS.DockWorkspaceStates[k]
		if rt == nil {
			continue
		}
		for idx, st := range rt.TopStacks {
			if st == nil {
				continue
			}
			tag := fmt.Sprintf("top:%d", idx)
			for _, sid := range st.Order {
				addCandidate(findAnySession(sid), tag)
			}
		}
		for idx, z := range rt.BottomZones {
			if z == nil {
				continue
			}
			addBottomZone(z.ID, idx, z.PaneIDs)
		}
	}
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		addCandidate(s, dockZoneBySess[s.ID])
	}
	nextBottomZoneIdx := len(m.codeWS.DockBottomZones)
	for _, tid := range tearOutIDs {
		entry := m.term.TearOutWindows[tid]
		if entry == nil || entry.Session == nil || entry.Session.IsService || seen[entry.Session.ID] {
			continue
		}
		dz := "bottom"
		if entry.OrigSide == "top" {
			dz = "top:0"
		} else if len(bottomTearOuts[entry.OrigZoneID]) >= 2 {
			addBottomZone(entry.OrigZoneID, nextBottomZoneIdx, nil)
			nextBottomZoneIdx++
			continue
		}
		addCandidate(entry.Session, dz)
	}

	// 按工作区独立计算每个工作区的活跃终端 ID，杜绝切到空工作区 B 后把 A 的终端误标为 B 的活跃项。
	activeByWS := make(map[string]string, len(bgKeys)+1)
	if candID := firstNonEmpty(m.codeWS.ActiveTermID, m.term.ActiveSessionID); candID != "" {
		if candSess := findAnySession(candID); candSess != nil && resolveSessionWSKey(candSess) == curWSKey {
			activeByWS[curWSKey] = candID
		}
	}
	if activeByWS[curWSKey] == "" && m.term.ActiveSessionID != "" {
		if candSess := findAnySession(m.term.ActiveSessionID); candSess != nil && resolveSessionWSKey(candSess) == curWSKey {
			activeByWS[curWSKey] = m.term.ActiveSessionID
		}
	}
	for _, k := range bgKeys {
		rt := m.codeWS.DockWorkspaceStates[k]
		if rt == nil {
			continue
		}
		pick := func(id string) bool {
			if id == "" {
				return false
			}
			if s := findAnySession(id); s != nil && resolveSessionWSKey(s) == k {
				activeByWS[k] = id
				return true
			}
			return false
		}
		if pick(rt.ActiveTermID) || pick(rt.FocusedBottomID) {
			continue
		}
		for _, st := range rt.TopStacks {
			if st != nil && pick(st.ActiveID) {
				break
			}
		}
	}

	wsActiveOut := map[string]string{}
	out := make([]codews.PersistedWorkspaceTerm, 0, min(len(candidates)+len(m.codeWS.UnassignedLegacyTerms), maxSavedWorkspaceTerms))
	for _, item := range candidates {
		s := item.sess
		if len(out) >= maxSavedWorkspaceTerms {
			break
		}
		ap := s.activePane()
		if ap == nil {
			continue
		}
		wsKey := resolveSessionWSKey(s)
		var folderID, folderPath string
		if wsKey == curWSKey {
			folderID = m.inferFolderIDForSession(s)
			folderPath = m.folderPathByID(folderID)
			if folderPath == "" {
				folderPath = m.sessionFolderPath(s)
			}
		} else {
			folderID = firstNonEmpty(s.OriginFolderID, s.cachedOwnerFolderID, s.ProjectID)
			folderPath = strings.TrimSpace(s.OriginFolderPath)
			if folderPath == "" {
				if d := strings.TrimSpace(ap.currentDir()); d != "" {
					if strings.HasPrefix(d, "/") {
						if win, ok := termkit.WSLToWindowsPath(d); ok {
							folderPath = win
						} else {
							folderPath = d
						}
					} else {
						folderPath = d
					}
				}
			}
		}
		var tail []string
		var recentCmds []string
		// 安全与恢复模式边界：
		//   - 提权窗格绝不持久化输出预览内容与命令历史；
		//   - 仅在 layout_and_content 模式（includeContent == true）下持久化 RecentCommands，
		//     确保「仅恢复布局（layout）」模式零命令内容落盘。
		if includeContent && !ap.Elevated {
			if ap.LazyPending && len(ap.LazyHistory) > 0 {
				recentCmds = termkit.SanitizeWindowCommands(ap.LazyHistory, termkit.MaxWindowCommandHistory)
			} else if ap.CommandHistory != nil {
				recentCmds = ap.CommandHistory.ExportSafeCommands(termkit.MaxWindowCommandHistory)
			}
			if ap.LazyPending && len(ap.LazyRestoreTail) > 0 {
				tail = append([]string(nil), ap.LazyRestoreTail...)
			} else {
				tail = terminalTailPreviewLines(s, 24)
			}
		}

		// 采集内部分屏全窗格拓扑与各自独立 Profile/历史（单窗格时保持极简，多分屏时全量保留不丢窗格）。
		var savedPanes []codews.PersistedWorkspacePane
		var splitRoot *termkit.SplitNode
		var activePaneID string
		if len(s.Panes) > 1 && s.Root != nil {
			paneIDs := s.Root.PaneIDs()
			savedPanes = make([]codews.PersistedWorkspacePane, 0, len(paneIDs))
			for _, pid := range paneIDs {
				p := s.Panes[pid]
				if p == nil {
					continue
				}
				var pCmds []string
				var pTail []string
				if includeContent && !p.Elevated {
					if p.LazyPending && len(p.LazyHistory) > 0 {
						pCmds = termkit.SanitizeWindowCommands(p.LazyHistory, termkit.MaxWindowCommandHistory)
					} else if p.CommandHistory != nil {
						pCmds = p.CommandHistory.ExportSafeCommands(termkit.MaxWindowCommandHistory)
					}
					if p.LazyPending && len(p.LazyRestoreTail) > 0 {
						pTail = append([]string(nil), p.LazyRestoreTail...)
					} else if len(p.TailPreview) > 0 {
						pTail = append([]string(nil), p.TailPreview...)
					}
				}
				launch, cmd := captureWorkspaceLaunch(p, includeContent)
				if p.Command != "" && cmd == "" {
					pTail = nil
				}
				savedPanes = append(savedPanes, codews.PersistedWorkspacePane{
					Launch:         launch,
					PaneID:         p.ID,
					ProfileID:      p.Profile.ID,
					Program:        p.Profile.Program,
					WorkDir:        p.currentDir(),
					Title:          safeWorkspaceTerminalAutoTitle(p.Title, p.Command),
					Command:        cmd,
					Elevated:       p.Elevated,
					RestoredTail:   pTail,
					RecentCommands: pCmds,
				})
			}
			if len(savedPanes) > 1 {
				splitRoot = cloneWorkspaceSplitNode(s.Root)
				activePaneID = ap.ID
			} else {
				savedPanes = nil
			}
		}

		wasActive := wsKey != "" && activeByWS[wsKey] == s.ID
		activeLaunch, activeCmd := captureWorkspaceLaunch(ap, includeContent)
		if ap.Command != "" && activeCmd == "" {
			tail = nil
		}
		rec := codews.PersistedWorkspaceTerm{
			Launch:          activeLaunch,
			WorkspaceID:     wsKey,
			SessionID:       s.ID,
			FolderID:        folderID,
			FolderPath:      folderPath,
			WorkDir:         ap.currentDir(),
			Title:           safeWorkspaceTerminalAutoTitle(s.displayTitle(), ap.Command),
			CustomTitle:     safeWorkspaceTerminalTitle(strings.TrimSpace(s.CustomTitle), ap.Command),
			AgentID:         firstNonEmpty(s.AgentID, "shell"),
			Target:          activeLaunch.Target,
			Command:         activeCmd,
			ProfileID:       firstNonEmpty(ap.Profile.ID, s.Profile.ID),
			Program:         firstNonEmpty(ap.Profile.Program, s.Profile.Program),
			DockZone:        item.dockZone,
			WasActive:       wasActive,
			ManualStartOnly: s.ManualStartOnly,
			RestoredTail:    tail,
			RecentCommands:  recentCmds,
			ActivePaneID:    activePaneID,
			SplitRoot:       splitRoot,
			Panes:           savedPanes,
		}
		if wasActive {
			wsActiveOut[wsKey] = s.ID
		}
		if wsKey == curWSKey {
			if cw, ok := canvasBySess[s.ID]; ok {
				rec.StackGroup = cw.StackGroup
				rec.CanvasX = cw.X
				rec.CanvasY = cw.Y
				rec.CanvasW = cw.W
				rec.CanvasH = cw.H
			}
		}
		out = append(out, rec)
	}
	// 无损保留未能确定归属的旧版记录（不写入 WorkspaceID、不置 WasActive、锁定手动启动），避免跨重启静默丢数据或误执行。
	for _, legacy := range m.codeWS.UnassignedLegacyTerms {
		if len(out) >= maxSavedWorkspaceTerms {
			break
		}
		cp := legacy
		cp.WorkspaceID = ""
		cp.WasActive = false
		cp.ManualStartOnly = true
		sanitizeWorkspaceTerminal(&cp, includeContent)
		out = append(out, cp)
	}
	if len(wsActiveOut) == 0 {
		wsActiveOut = nil
	}
	return out, wsActiveOut
}

func (m *Module) resolveLegacyTermWorkspaceOwner(
	rec codews.PersistedWorkspaceTerm,
	curWSKey string,
	wsFoldersCache map[string][]codews.WorkspaceFolder,
) (wsKey string, matchedFolder *codews.WorkspaceFolder, ok bool) {
	targetDir := strings.TrimSpace(rec.FolderPath)
	if targetDir == "" {
		targetDir = strings.TrimSpace(rec.WorkDir)
	}
	if targetDir == "" {
		return "", nil, false
	}
	for i := range m.codeWS.Data.Folders {
		if equalPath(m.codeWS.Data.Folders[i].Path, targetDir) {
			return curWSKey, &m.codeWS.Data.Folders[i], true
		}
	}

	// 检查已知托管/最近工作区文件中是否有唯一精确命中根文件夹的工作区。
	candidatePaths := make([]string, 0, len(m.codeWS.ManagedWorkspaces)+len(m.codeWS.Data.RecentWorkspaces))
	seenWS := map[string]bool{curWSKey: true}
	addWSPath := func(raw string) {
		clean := strings.TrimSpace(raw)
		if clean == "" || !codews.IsAgentDeckWorkspaceFile(clean) {
			return
		}
		k := workspaceScopeKeyForPath(clean)
		if seenWS[k] {
			return
		}
		seenWS[k] = true
		candidatePaths = append(candidatePaths, clean)
	}
	for _, ws := range m.codeWS.ManagedWorkspaces {
		addWSPath(ws.Path)
	}
	for _, p := range m.codeWS.Data.RecentWorkspaces {
		addWSPath(p)
	}

	matchedWSKey := ""
	for _, wsPath := range candidatePaths {
		k := workspaceScopeKeyForPath(wsPath)
		folders, cached := wsFoldersCache[k]
		if !cached {
			_, loaded, err := codews.LoadWorkspaceFile(wsPath)
			if err != nil {
				wsFoldersCache[k] = nil
				continue
			}
			folders = loaded
			wsFoldersCache[k] = loaded
		}
		for _, f := range folders {
			if equalPath(f.Path, targetDir) {
				if matchedWSKey != "" && matchedWSKey != k {
					// 多个工作区包含同一根文件夹，无法唯一确定旧记录归属，拒绝误绑定。
					return "", nil, false
				}
				matchedWSKey = k
				break
			}
		}
	}
	if matchedWSKey != "" {
		return matchedWSKey, nil, true
	}
	return "", nil, false
}

func (m *Module) restoreBackgroundDockSession(
	wsKey string,
	sess *embeddedTermSession,
	rec codews.PersistedWorkspaceTerm,
	bgBottomZones map[string]map[int]*dockBottomZone,
	isWSActive bool,
) {
	if wsKey == "" || sess == nil {
		return
	}
	if m.codeWS.DockWorkspaceStates == nil {
		m.codeWS.DockWorkspaceStates = map[string]*dockWorkspaceRuntime{}
	}
	if m.codeWS.DockPlacement == nil {
		m.codeWS.DockPlacement = map[string]string{}
	}
	rt := m.codeWS.DockWorkspaceStates[wsKey]
	if rt == nil {
		rt = &dockWorkspaceRuntime{
			TopActiveByFolder:     map[string]string{},
			BottomActiveZoneByDir: map[string]string{},
			ActiveSideByFolder:    map[string]string{},
			BottomVisible:         map[string]bool{},
		}
		m.codeWS.DockWorkspaceStates[wsKey] = rt
	}
	if rt.BottomVisible == nil {
		rt.BottomVisible = map[string]bool{}
	}

	dockZone := strings.TrimSpace(rec.DockZone)
	if dockZone == "" {
		if isSessionWSL(sess) {
			dockZone = "top:0"
		} else {
			dockZone = "bottom"
		}
	}

	if dockZone == "top" || strings.HasPrefix(dockZone, "top:") {
		idx := 0
		if strings.HasPrefix(dockZone, "top:") {
			if parsed, err := strconv.Atoi(strings.TrimPrefix(dockZone, "top:")); err == nil && parsed >= 0 && parsed < 4 {
				idx = parsed
			}
		}
		for len(rt.TopStacks) <= idx && len(rt.TopStacks) < 4 {
			rt.TopStacks = append(rt.TopStacks, &dockTopStack{ID: m.nextDockStackID()})
		}
		if idx < len(rt.TopStacks) {
			st := rt.TopStacks[idx]
			st.Order = append(st.Order, sess.ID)
			if isWSActive || st.ActiveID == "" {
				st.ActiveID = sess.ID
			}
			if isWSActive || rt.FocusedStackID == "" {
				rt.FocusedStackID = st.ID
			}
		}
		m.codeWS.DockPlacement[sess.ID] = "top"
	} else {
		var zone *dockBottomZone
		if strings.HasPrefix(dockZone, "bottom:") {
			if idx, err := strconv.Atoi(strings.TrimPrefix(dockZone, "bottom:")); err == nil && idx >= 0 {
				wsMap := bgBottomZones[wsKey]
				if wsMap == nil {
					wsMap = map[int]*dockBottomZone{}
					bgBottomZones[wsKey] = wsMap
				}
				zone = wsMap[idx]
				if zone == nil {
					zone = &dockBottomZone{ID: m.nextDockBottomZoneID()}
					wsMap[idx] = zone
					rt.BottomZones = append(rt.BottomZones, zone)
				}
			}
		}
		if zone == nil {
			zone = &dockBottomZone{ID: m.nextDockBottomZoneID()}
			rt.BottomZones = append(rt.BottomZones, zone)
		}
		zone.PaneIDs = append(zone.PaneIDs, sess.ID)
		if isWSActive || zone.ActivePaneID == "" {
			zone.ActivePaneID = sess.ID
		}
		rt.BottomVisible[sess.ID] = true
		if isWSActive || rt.ActiveBottomZoneID == "" {
			rt.ActiveBottomZoneID = zone.ID
		}
		if isWSActive || rt.FocusedBottomID == "" {
			rt.FocusedBottomID = sess.ID
		}
		m.codeWS.DockPlacement[sess.ID] = "bottom"
	}

	if isWSActive {
		rt.ActiveTermID = sess.ID
		if isSessionWSL(sess) {
			rt.ActiveWSLTermID = sess.ID
		} else {
			rt.ActiveWinTermID = sess.ID
		}
	}
}

// restoreSavedWorkspaceTerminals 启动恢复工作台终端：
// 严格按工作区归属还原：仅明确归属当前工作区的 1 个前台活跃终端立即拉起 ConPTY，
// 其余后台终端与其他工作区的终端一律以零进程开销的懒启动占位态还原并隔离到各自工作区，
// 旧版无 WorkspaceID 归属记录绝不自动执行命令。
func (m *Module) restoreSavedWorkspaceTerminals() {
	if m.isDemo() || m.cfg().Terminal.NormalizedSessionRestoreMode() == "off" {
		return
	}
	saved := m.codeWS.Data.SavedTerminals
	if len(saved) == 0 {
		return
	}
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}

	curWSKey := m.activeWorkspaceScopeKey()
	m.codeWS.UnassignedLegacyTerms = nil
	wsFoldersCache := map[string][]codews.WorkspaceFolder{}

	type resolvedSavedTerm struct {
		rec            codews.PersistedWorkspaceTerm
		wsKey          string
		matchedFolder  *codews.WorkspaceFolder
		allowAutoStart bool
	}
	resolved := make([]resolvedSavedTerm, 0, min(len(saved), maxSavedWorkspaceTerms))
	for idx, rec := range saved {
		sanitizeWorkspaceTerminal(&rec, m.embeddedCommandHistoryPersistenceEnabled())
		if idx >= maxSavedWorkspaceTerms {
			break
		}
		explicitWS := strings.TrimSpace(rec.WorkspaceID)
		if explicitWS != "" {
			resolved = append(resolved, resolvedSavedTerm{
				rec:            rec,
				wsKey:          explicitWS,
				allowAutoStart: explicitWS == curWSKey && !rec.ManualStartOnly,
			})
			continue
		}
		// 旧版无 WorkspaceID 记录：绝不自动启动/自动执行命令；仅目录路径精确命中某工作区根文件夹时才安全懒归属并锁定手动启动。
		ownerKey, matchedFolder, ok := m.resolveLegacyTermWorkspaceOwner(rec, curWSKey, wsFoldersCache)
		if !ok {
			cp := rec
			cp.WorkspaceID = ""
			cp.WasActive = false
			cp.ManualStartOnly = true
			m.codeWS.UnassignedLegacyTerms = append(m.codeWS.UnassignedLegacyTerms, cp)
			continue
		}
		cp := rec
		cp.ManualStartOnly = true
		resolved = append(resolved, resolvedSavedTerm{
			rec:            cp,
			wsKey:          ownerKey,
			matchedFolder:  matchedFolder,
			allowAutoStart: false,
		})
	}
	if len(resolved) == 0 {
		return
	}

	// 仅从明确归属当前工作区且允许自动启动的记录中挑选 1 个前台活跃终端。
	activeIdx := -1
	preferredCurActiveID := ""
	if m.codeWS.Data.WorkspaceActiveTerms != nil {
		preferredCurActiveID = strings.TrimSpace(m.codeWS.Data.WorkspaceActiveTerms[curWSKey])
	}
	if preferredCurActiveID != "" {
		for i, item := range resolved {
			if item.wsKey == curWSKey && item.allowAutoStart && item.rec.SessionID == preferredCurActiveID {
				activeIdx = i
				break
			}
		}
	}
	if activeIdx < 0 {
		for i, item := range resolved {
			if item.wsKey == curWSKey && item.allowAutoStart && item.rec.WasActive {
				activeIdx = i
				break
			}
		}
	}
	if activeIdx < 0 {
		for i, item := range resolved {
			if item.wsKey == curWSKey && item.allowAutoStart {
				activeIdx = i
				break
			}
		}
	}
	// 当前工作区中若仅有旧版精确匹配记录（禁止自动启动），最多记录焦点选中项，绝不拉起进程。
	legacyFocusIdx := -1
	if activeIdx < 0 {
		for i, item := range resolved {
			if item.wsKey == curWSKey && item.rec.WasActive {
				legacyFocusIdx = i
				break
			}
		}
	}

	restoredLazy := 0
	restoredLive := 0
	shouldDeferMaterialize := false
	var activeSess *embeddedTermSession
	restoredBottomZones := make(map[int]string)
	bgBottomZones := make(map[string]map[int]*dockBottomZone)
	prevCollapsed := m.codeWS.Data.Dock.BottomCollapsed
	prevTileAll := m.codeWS.Data.Dock.BottomTileAll
	// 桌面真实启动期：先以零开销懒占位完成 Init（不阻塞窗口首帧显示），窗口显现后立即异步拉起前台活跃终端 ConPTY；
	// 无头测试模式（disableDesktop）保持同步拉起以确保单测断言确定性。
	deferActiveLive := !m.disableDesktop() && !m.isDemo()

	for idx, item := range resolved {
		rec := item.rec
		if item.wsKey != curWSKey {
			workDir := firstNonEmpty(rec.WorkDir, rec.FolderPath)
			sess := m.createLazyWorkspaceSessionForWorkspace(item.wsKey, nil, workDir, rec, "", false)
			if sess != nil {
				isWSActive := rec.WasActive
				if m.codeWS.Data.WorkspaceActiveTerms != nil {
					if wantID := strings.TrimSpace(m.codeWS.Data.WorkspaceActiveTerms[item.wsKey]); wantID != "" {
						isWSActive = (rec.SessionID == wantID)
					}
				}
				m.restoreBackgroundDockSession(item.wsKey, sess, rec, bgBottomZones, isWSActive)
			}
			continue
		}

		folder := item.matchedFolder
		if folder == nil {
			for i := range m.codeWS.Data.Folders {
				f := &m.codeWS.Data.Folders[i]
				if (rec.FolderID != "" && f.ID == rec.FolderID) ||
					(rec.FolderPath != "" && (equalPath(f.Path, rec.FolderPath) || pathWithinDir(rec.FolderPath, f.Path))) {
					folder = f
					break
				}
			}
		}
		workDir := firstNonEmpty(rec.WorkDir, rec.FolderPath)
		if workDir == "" && folder != nil {
			workDir = folder.Path
		}
		dockSlot, bottomIdx, hasBottomIdx := m.resolveRestoredDockSlot(rec.DockZone, restoredBottomZones)

		sess := m.createLazyWorkspaceSessionForWorkspace(curWSKey, folder, workDir, rec, dockSlot, true)
		if sess != nil {
			if idx == activeIdx && item.allowAutoStart {
				activeSess = sess
				if deferActiveLive {
					shouldDeferMaterialize = true
					restoredLive++
				} else if m.materializeRestorablePanes(sess) {
					restoredLive++
				} else {
					restoredLazy++
				}
			} else {
				restoredLazy++
				if activeSess == nil && idx == legacyFocusIdx {
					activeSess = sess
				}
			}
		}
		m.recordRestoredBottomZone(sess, bottomIdx, hasBottomIdx, restoredBottomZones)

		if sess != nil && m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.applyRestoredCanvasCoords(sess, rec)
		}
	}

	m.codeWS.Data.Dock.BottomCollapsed = prevCollapsed
	m.codeWS.Data.Dock.BottomTileAll = prevTileAll

	if activeSess != nil {
		m.codeWS.ActiveTermID = activeSess.ID
		m.term.ActiveSessionID = activeSess.ID
		if isSessionWSL(activeSess) {
			m.codeWS.ActiveWSLTermID = activeSess.ID
		} else {
			m.codeWS.ActiveWinTermID = activeSess.ID
		}
		if m.codeWS.DockPlacement[activeSess.ID] == "bottom" {
			if z := m.findDockBottomZoneByPane(activeSess.ID); z != nil {
				z.ActivePaneID = activeSess.ID
				m.codeWS.DockActiveBottomZoneID = z.ID
				m.codeWS.DockFocusedBottomID = activeSess.ID
				if scopeKey := m.activeDockScopeKey(); scopeKey != "" {
					m.recordDockBottomActiveZone(scopeKey, z.ID)
					m.recordDockActiveSide(scopeKey, "bottom")
				}
			}
		} else if m.codeWS.DockPlacement[activeSess.ID] == "top" {
			for _, st := range m.codeWS.DockTopStacks {
				if st == nil {
					continue
				}
				for _, sid := range st.Order {
					if sid == activeSess.ID {
						st.ActiveID = activeSess.ID
						m.codeWS.DockFocusedStackID = st.ID
						if scopeKey := m.activeDockScopeKey(); scopeKey != "" {
							m.recordDockTopActive(st.ID, scopeKey, activeSess.ID)
							m.recordDockActiveSide(scopeKey, "top")
						}
						break
					}
				}
			}
		}
		if deferActiveLive && shouldDeferMaterialize && activeSess.isLazyStandby() {
			target := activeSess
			time.AfterFunc(120*time.Millisecond, func() {
				m.updateUI(func() {
					m.materializeDeferredActiveSession(target)
				})
			})
		}
	}
	if restoredLive+restoredLazy > 0 && restoredLazy > 0 {
		m.toast(
			i18n.T("t_term_restored_label"),
			i18n.Tf("t_codews_mt_restored_lazy_toast", i18n.Args{"live": restoredLive, "lazy": restoredLazy}),
			"info",
		)
	}
}

func (m *Module) resolveRestoredDockSlot(dockZone string, restoredBottomZones map[int]string) (slot string, bottomIdx int, hasBottomIdx bool) {
	if strings.HasPrefix(dockZone, "top:") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(dockZone, "top:")); err == nil && idx >= 0 {
			for len(m.codeWS.DockTopStacks) <= idx && len(m.codeWS.DockTopStacks) < 4 {
				m.codeWS.DockTopStacks = append(m.codeWS.DockTopStacks, &dockTopStack{ID: m.nextDockStackID()})
			}
			if idx < len(m.codeWS.DockTopStacks) && m.codeWS.DockTopStacks[idx] != nil {
				return "top:" + m.codeWS.DockTopStacks[idx].ID, 0, false
			}
		}
		return "top", 0, false
	}
	if strings.HasPrefix(dockZone, "bottom:") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(dockZone, "bottom:")); err == nil && idx >= 0 {
			if restoredBottomZones != nil {
				if zoneID := restoredBottomZones[idx]; zoneID != "" {
					return "bottom:" + zoneID, idx, true
				}
			}
			return "bottom", idx, true
		}
		return "bottom", 0, false
	}
	if dockZone == "bottom" || dockZone == "top" {
		return dockZone, 0, false
	}
	return "", 0, false
}

func (m *Module) recordRestoredBottomZone(sess *embeddedTermSession, bottomIdx int, hasBottomIdx bool, restoredBottomZones map[int]string) {
	if sess == nil || !hasBottomIdx || restoredBottomZones == nil {
		return
	}
	if _, exists := restoredBottomZones[bottomIdx]; exists {
		return
	}
	if z := m.findDockBottomZoneByPane(sess.ID); z != nil {
		restoredBottomZones[bottomIdx] = z.ID
	}
}

func (m *Module) applyRestoredCanvasCoords(sess *embeddedTermSession, rec codews.PersistedWorkspaceTerm) {
	if sess == nil {
		return
	}
	for i := range m.codeWS.Data.Canvas.Windows {
		w := &m.codeWS.Data.Canvas.Windows[i]
		if w.Kind == "term" && w.SessionID == sess.ID {
			if rec.CanvasW > 120 {
				w.W = rec.CanvasW
			}
			if rec.CanvasH > 120 {
				w.H = rec.CanvasH
			}
			if rec.CanvasX != 0 || rec.CanvasY != 0 {
				w.X = rec.CanvasX
				w.Y = rec.CanvasY
			}
			if rec.StackGroup != "" {
				w.StackGroup = rec.StackGroup
			}
			m.fitZoneBoundsToMembers(w.FolderID)
			return
		}
	}
}

func (m *Module) createLazyWorkspaceSession(folder *codews.WorkspaceFolder, dirOverride string, rec codews.PersistedWorkspaceTerm, dockSlot string) *embeddedTermSession {
	wsKey := firstNonEmpty(strings.TrimSpace(rec.WorkspaceID), m.activeWorkspaceScopeKey())
	return m.createLazyWorkspaceSessionForWorkspace(wsKey, folder, dirOverride, rec, dockSlot, true)
}

func cloneWorkspaceSplitNode(node *termkit.SplitNode) *termkit.SplitNode {
	if node == nil {
		return nil
	}
	if node.IsLeaf() {
		return termkit.NewLeaf(node.PaneID)
	}
	return &termkit.SplitNode{
		Axis:   node.Axis,
		Ratio:  node.Ratio,
		First:  cloneWorkspaceSplitNode(node.First),
		Second: cloneWorkspaceSplitNode(node.Second),
	}
}

func remapWorkspaceSplitNodeIDs(node *termkit.SplitNode, idMap map[string]string) *termkit.SplitNode {
	if node == nil {
		return nil
	}
	if node.IsLeaf() {
		newID := idMap[node.PaneID]
		if newID == "" {
			return nil
		}
		return termkit.NewLeaf(newID)
	}
	first := remapWorkspaceSplitNodeIDs(node.First, idMap)
	second := remapWorkspaceSplitNodeIDs(node.Second, idMap)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return &termkit.SplitNode{
		Axis:   node.Axis,
		Ratio:  node.Ratio,
		First:  first,
		Second: second,
	}
}

func (m *Module) buildLazyWorkspacePane(
	prof termkit.Profile,
	isWSL bool,
	env envscan.Environment,
	workDir, command, title string,
	savedElevated bool,
	restoredTail, recentCommands []string,
	now time.Time,
	opts termkit.LaunchOptions,
) *embeddedTermPane {
	wd := strings.TrimSpace(workDir)
	if wd != "" && isWSL {
		if _, unixPath, ok := envscan.ToWSLUnixPath(wd); ok {
			wd = unixPath
		} else if wslDir, ok := termkit.WindowsToWSLPath(wd); ok {
			wd = wslDir
		}
	}
	spec := termkit.BuildLaunchSpecWithOptions(prof, wd, command, env, opts)
	paneID := m.nextTerminalID("tp")
	t := strings.TrimSpace(title)
	if t == "" {
		t = firstNonEmpty(prof.Name, "Terminal")
	}
	elevated := savedElevated || m.isPaneElevated(prof.Elevate)
	m.refreshHistoryPolicy()
	histRing := termkit.NewCommandHistoryRing(termkit.DefaultCommandHistoryLimit)
	histRing.BindPersistence(&m.historyAllowed)
	var histCopy []string
	if !elevated && len(recentCommands) > 0 {
		histCopy = termkit.SanitizeWindowCommands(recentCommands, termkit.MaxWindowCommandHistory)
		histRing.SeedCommands(histCopy)
	}
	var tailCopy []string
	if !elevated && len(restoredTail) > 0 {
		tailCopy = append([]string(nil), restoredTail...)
	}
	p := &embeddedTermPane{
		ID:              paneID,
		Title:           t,
		Profile:         prof,
		Spec:            spec,
		Env:             env,
		WorkDir:         wd,
		Command:         command,
		Running:         false,
		Exited:          false,
		Elevated:        elevated,
		LazyPending:     true,
		LaunchOpts:      opts,
		LazyRestoreTail: tailCopy,
		LazyHistory:     histCopy,
		TailPreview:     append([]string(nil), tailCopy...),
		CommandHistory:  histRing,
		CreatedAt:       now,
	}
	p.historyDir.Store(&wd)
	return p
}

func (m *Module) createLazyWorkspaceSessionForWorkspace(
	wsKey string,
	folder *codews.WorkspaceFolder,
	dirOverride string,
	rec codews.PersistedWorkspaceTerm,
	dockSlot string,
	attachToActiveUI bool,
) *embeddedTermSession {
	sanitizeWorkspaceTerminal(&rec, m.embeddedCommandHistoryPersistenceEnabled())
	sessID := m.nextTerminalID("ts")
	title := strings.TrimSpace(rec.Title)
	var prof termkit.Profile
	var env envscan.Environment
	var isWSL bool
	now := time.Now()

	panes := make(map[string]*embeddedTermPane, max(1, len(rec.Panes)))
	var rootNode *termkit.SplitNode
	activePaneID := ""

	if len(rec.Panes) > 1 {
		idMap := make(map[string]string, len(rec.Panes))
		var firstPane *embeddedTermPane
		for _, pspec := range rec.Panes {
			pspec.WorkDir = firstNonEmpty(pspec.WorkDir, dirOverride)
			pspec.Title = firstNonEmpty(pspec.Title, title)
			p := m.restoredWorkspacePane(pspec, rec.Target, now)
			panes[p.ID] = p
			idMap[pspec.PaneID] = p.ID
			if firstPane == nil {
				firstPane = p
			}
			if rec.ActivePaneID != "" && pspec.PaneID == rec.ActivePaneID {
				activePaneID = p.ID
			}
		}
		if rec.SplitRoot != nil {
			rootNode = remapWorkspaceSplitNodeIDs(rec.SplitRoot, idMap)
		}
		if rootNode == nil && firstPane != nil {
			rootNode = termkit.NewLeaf(firstPane.ID)
			for _, p := range panes {
				if p.ID != firstPane.ID {
					rootNode = &termkit.SplitNode{
						Axis:   termkit.SplitVertical,
						Ratio:  0.5,
						First:  rootNode,
						Second: termkit.NewLeaf(p.ID),
					}
				}
			}
		}
		if activePaneID == "" && firstPane != nil {
			activePaneID = firstPane.ID
		}
	}
	if len(panes) == 0 {
		pane := m.restoredWorkspacePane(codews.PersistedWorkspacePane{Launch: rec.Launch, ProfileID: rec.ProfileID, Program: rec.Program, WorkDir: dirOverride, Command: rec.Command, Title: title, RestoredTail: rec.RestoredTail, RecentCommands: rec.RecentCommands}, rec.Target, now)
		panes[pane.ID] = pane
		rootNode = termkit.NewLeaf(pane.ID)
		activePaneID = pane.ID
	}
	if ap := panes[activePaneID]; ap != nil {
		prof = ap.Profile
		env = ap.Env
		isWSL = ap.Spec.IsWSL
		title = firstNonEmpty(title, ap.Title)
	}

	projID := rec.FolderID
	originFolderID := rec.FolderID
	originFolderPath := firstNonEmpty(rec.FolderPath, dirOverride)
	if folder != nil {
		projID = m.resolveOrSyncProjectIDForFolder(folder)
		originFolderID = folder.ID
		originFolderPath = folder.Path
	}
	if strings.TrimSpace(wsKey) == "" {
		wsKey = m.activeWorkspaceScopeKey()
	}
	sess := &embeddedTermSession{
		ID:               sessID,
		CustomTitle:      strings.TrimSpace(rec.CustomTitle),
		AutoTitle:        title,
		WorkspaceKey:     wsKey,
		OriginFolderID:   originFolderID,
		OriginFolderPath: originFolderPath,
		ProjectID:        projID,
		AgentID:          firstNonEmpty(rec.AgentID, "shell"),
		Profile:          prof,
		Env:              env,
		Root:             rootNode,
		Panes:            panes,
		ActivePaneID:     activePaneID,
		ManualStartOnly:  rec.ManualStartOnly || strings.TrimSpace(rec.WorkspaceID) == "",
		SearchOpen:       ui.NewSignal(false), SearchQuery: ui.NewSignal(""), SearchStatus: ui.NewSignal(terminal.SearchStatus{}),
		Activity:     "idle",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}

	m.term.Sessions = append(m.term.Sessions, sess)
	m.invalidateSessionByIDCache()
	if attachToActiveUI {
		if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.attachTerminalToCanvas(sess, false)
		}
		if m.codeWS.Data.LayoutMode == codews.LayoutDock || dockSlot != "" {
			slot := dockSlot
			if slot == "" {
				if isWSL {
					slot = "top"
				} else {
					slot = "bottom"
				}
			}
			m.assignDockSessionPlacement(sess.ID, slot)
		}
	}
	return sess
}

// materializeLazyPane 将处于零开销懒启动占位态的终端原地升级为真实运行中的 ConPTY。
func (m *Module) materializeLazyPane(sess *embeddedTermSession, pane *embeddedTermPane) bool {
	if sess == nil || pane == nil || sess.Panes[pane.ID] != pane || !pane.LazyPending || !m.canMaterializeWorkspacePane(pane) {
		return false
	}
	seedHistory := pane.LazyHistory
	if !m.embeddedCommandHistoryPersistenceEnabled() || pane.Elevated {
		seedHistory = nil
		pane.LazyRestoreTail = nil
	}
	pane.LaunchOpts.SanitizeEnv = pane.LaunchOpts.SanitizeEnv || m.cfg().Terminal.DefaultSanitizedEnv
	fresh, err := m.createTerminalPaneWithSeed(
		sess.ID,
		pane.Profile,
		pane.WorkDir,
		pane.Command,
		pane.Env,
		pane.Title,
		pane.LaunchOpts,
		pane.ExtraEnv,
		pane.ID,
		seedHistory,
	)
	if err != nil {
		pane.ErrorMsg = err.Error()
		pane.Exited = true
		pane.ExitCode = 1
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return false
	}
	pane.LazyPending = false
	pane.LazyHistory = nil
	if len(pane.LazyRestoreTail) > 0 && fresh.Term == nil && len(fresh.DemoLines) > 0 {
		fresh.TailPreview = append([]string(nil), pane.LazyRestoreTail...)
	}
	sess.Panes[pane.ID] = fresh
	if sess.ActivePaneID == "" {
		sess.ActivePaneID = fresh.ID
	}
	hasLazyPane := false
	for _, p := range sess.Panes {
		if p != nil && p.LazyPending {
			hasLazyPane = true
			break
		}
	}
	if !hasLazyPane {
		sess.ManualStartOnly = false
	}
	sess.Activity = "working"
	sess.LastActiveAt = time.Now()
	fresh.requestFocus()
	m.bumpTerminalLayout()
	return true
}

func (m *Module) materializeLazySession(sess *embeddedTermSession) bool {
	if sess == nil {
		return false
	}
	started := false
	for _, p := range sess.Panes {
		if p != nil && p.LazyPending && (!p.ManualStartOnly || sess.ManualStartOnly && p.ID == sess.ActivePaneID) {
			if m.materializeLazyPane(sess, p) {
				started = true
			}
		}
	}
	return started
}

// MaterializeAllLazyWorkspaceTerminals 批量启动全部（或指定目录）处于懒启动待机状态的终端，
// 桌面端自动按每批 3 个错峰拉起避免瞬间 CPU/WSL 尖峰。
// materializeDeferredActiveSession 仅在会话尚未被关闭且仍存在于 m.term.Sessions 活跃列表时才拉起 ConPTY，
// 防止启动延迟恢复定时回调复活用户在首帧后已手动关闭的会话。
func (m *Module) materializeDeferredActiveSession(target *embeddedTermSession) bool {
	if m.quitting || target == nil || target.ManualStartOnly || !target.isLazyStandby() {
		return false
	}
	if m.workspaceFindSessionByID(target.ID) != target {
		return false
	}
	return m.materializeRestorablePanes(target)
}

func (m *Module) lazyStandbySessionCountForScope(scope dockScopeTarget) int {
	cnt := 0
	idx := m.ensureFolderIndex()
	for _, s := range m.term.Sessions {
		if s == nil || !s.isLazyStandby() || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		if scope.Active && !m.sessionMatchesDockScope(idx, s, scope) {
			continue
		}
		cnt++
	}
	return cnt
}

func (m *Module) MaterializeAllLazyWorkspaceTerminalsForScope(scope dockScopeTarget) int {
	if !scope.Active || !scope.IsSubDir {
		folderID := ""
		if scope.Active && scope.Folder != nil {
			folderID = scope.Folder.ID
		}
		return m.MaterializeAllLazyWorkspaceTerminals(folderID)
	}
	idx := m.ensureFolderIndex()
	var targets []*embeddedTermSession
	for _, s := range m.term.Sessions {
		if s == nil || !s.isLazyStandby() || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		if !m.sessionMatchesDockScope(idx, s, scope) {
			continue
		}
		targets = append(targets, s)
	}
	return m.materializeLazySessionTargets(targets)
}

func (m *Module) materializeLazySessionTargets(targets []*embeddedTermSession) int {
	if len(targets) == 0 {
		return 0
	}
	if m.disableDesktop() || m.isDemo() || len(targets) <= lazyBatchLaunchSize {
		started := 0
		for _, s := range targets {
			if m.materializeLazySession(s) {
				started++
			}
		}
		return started
	}
	started := 0
	for i := 0; i < lazyBatchLaunchSize && i < len(targets); i++ {
		if m.materializeLazySession(targets[i]) {
			started++
		}
	}
	rest := append([]*embeddedTermSession(nil), targets[lazyBatchLaunchSize:]...)
	go func() {
		for i := 0; i < len(rest); i += lazyBatchLaunchSize {
			time.Sleep(lazyBatchStaggerDelay)
			end := min(i+lazyBatchLaunchSize, len(rest))
			batch := rest[i:end]
			m.updateUI(func() {
				if m.quitting {
					return
				}
				for _, s := range batch {
					if m.workspaceFindSessionByID(s.ID) != nil && s.isLazyStandby() {
						m.materializeLazySession(s)
					}
				}
			})
		}
	}()
	return started + len(rest)
}

func (m *Module) MaterializeAllLazyWorkspaceTerminals(folderID string) int {
	var targets []*embeddedTermSession
	for _, s := range m.term.Sessions {
		if s == nil || !s.isLazyStandby() || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		if folderID != "" && !m.sessionBelongsToFolderID(s, folderID) {
			continue
		}
		targets = append(targets, s)
	}
	return m.materializeLazySessionTargets(targets)
}

func (m *Module) renderLazyStandbyPanePlaceholder(p uikit.Palette, sess *embeddedTermSession, pane *embeddedTermPane) {

	ui.Column().Key("lazy-ph-"+pane.ID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(18, 22), style.Gap(10), style.Align(style.Center), style.Justify(style.Center), style.Background(m.activeTerminalBackground(p.Dark))).Children(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {

			ui.Icon(uikit.IconClock).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Accent))
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_lazy_badge"))
			if isSessionWSL(sess) {
				uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "WSL")
			} else {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, "Win")
			}
		})

		ui.Text(sess.displayTitle()).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

		if dir := pane.currentDir(); dir != "" {

			ui.Text(dir).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
		}

		ui.Text(i18n.T("t_term_lazy_standby_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))

		if len(pane.LazyRestoreTail) > 0 {
			preview := pane.LazyRestoreTail
			if len(preview) > 6 {
				preview = preview[len(preview)-6:]
			}

			ui.Column().Style(style.MaxWidth(520), style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Gap(2), style.Background(p.Card.Alpha(0.75)), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				for _, line := range preview {

					ui.Text(line).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
				}
			})
		}
		uikit.RenderPrimaryAction(p, "lazy-start-"+pane.ID, uikit.IconPlay, i18n.T("t_term_lazy_start_btn"), func() {
			m.materializeLazyPane(sess, pane)
		})

	})
}

// --- 4. 目录终端归属、模糊检索、一键聚焦与批量清理 ---

func (m *Module) sessionBelongsToFolder(s *embeddedTermSession, f codews.WorkspaceFolder) bool {
	return m.sessionBelongsToActiveWorkspace(s) && m.sessionMatchesFolder(s, &f)
}

func (m *Module) sessionBelongsToFolderID(s *embeddedTermSession, folderID string) bool {
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == folderID {
			return m.sessionBelongsToFolder(s, f)
		}
	}
	return false
}

// folderSessionsAll 返回某项目目录下的全部终端（含运行中、懒启动待机、已退出）。
func (m *Module) folderSessionsAll(f codews.WorkspaceFolder) []*embeddedTermSession {
	out := make([]*embeddedTermSession, 0, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		if m.sessionBelongsToActiveWorkspace(s) && m.sessionBelongsToFolder(s, f) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) filterSessionsByQuery(list []*embeddedTermSession, query string) []*embeddedTermSession {
	q := strings.TrimSpace(query)
	if q == "" || len(list) == 0 {
		return list
	}
	qLow := strings.ToLower(q)
	type scored struct {
		sess  *embeddedTermSession
		score int
	}
	matched := make([]scored, 0, len(list))
	for _, s := range list {
		if s == nil {
			continue
		}
		if qLow == "exit" || qLow == "exited" {
			if !s.hasRunningPane() && !s.isLazyStandby() {
				matched = append(matched, scored{sess: s, score: 100})
			}
			continue
		}
		if qLow == "lazy" || qLow == "standby" {
			if s.isLazyStandby() {
				matched = append(matched, scored{sess: s, score: 100})
			}
			continue
		}
		fields := []string{
			s.displayTitle(),
			s.AgentID,
			s.Profile.Name,
		}
		if ap := s.activePane(); ap != nil {
			if dir := strings.TrimSpace(ap.currentDir()); dir != "" {
				fields = append(fields, filepath.Base(dir))
				if short, _ := splitBottomDisplayPath(dir); short != "" {
					fields = append(fields, short)
				}
			}
			if cmd, _ := ap.CommandHistory.LatestCommand(); cmd != "" {
				fields = append(fields, cmd)
			}
		}
		if tail := terminalTailPreviewLines(s, 1); len(tail) > 0 {
			fields = append(fields, tail[0])
		}
		bestScore := 0
		found := false
		for _, field := range fields {
			if strings.TrimSpace(field) == "" {
				continue
			}
			if res, ok := fuzzy.Match(q, field); ok {
				if !found || res.Score > bestScore {
					bestScore = res.Score
					found = true
				}
			}
		}
		if found {
			matched = append(matched, scored{sess: s, score: bestScore})
		}
	}
	for i := 1; i < len(matched); i++ {
		for j := i; j > 0 && matched[j].score > matched[j-1].score; j-- {
			matched[j], matched[j-1] = matched[j-1], matched[j]
		}
	}
	out := make([]*embeddedTermSession, 0, len(matched))
	for _, it := range matched {
		out = append(out, it.sess)
	}
	return out
}

// focusAndJumpToWorkspaceSession 跨布局一键定位并聚焦到指定终端（若为懒启动占位态则立即原地拉起 ConPTY）。
func (m *Module) focusAndJumpToWorkspaceSession(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	if sess.isLazyStandby() {
		m.materializeLazySession(sess)
	}
	m.codeWS.ActiveTermID = sess.ID
	if isSessionWSL(sess) {
		m.codeWS.ActiveWSLTermID = sess.ID
	} else {
		m.codeWS.ActiveWinTermID = sess.ID
	}
	m.selectTerminalSession(sess.ID)

	hostSess := m.workspaceCardHostSession(sess)
	m.selectCardTab(hostSess.ID, sess.ID)
	if fid := m.inferFolderIDForSession(hostSess); fid != "" {
		m.codeWS.Data.ActiveFolderID = fid
		m.codeWS.Data.ActiveSubDir = ""
		if af := m.activeCodeFolder(); af != nil {
			if subDir := m.inferSubDirForSessionInFolder(hostSess, af); subDir != "" {
				m.codeWS.Data.ActiveSubDir = subDir
			}
		}
	}

	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutCanvas:
		m.ensureCanvasSynced()
		for _, w := range m.codeWS.Data.Canvas.Windows {
			if w.Kind == "term" && w.SessionID == hostSess.ID {
				m.promoteCanvasStackCard(w.ID)
				m.flyCanvasToRect(w.X, w.Y, w.W, w.H, 0.92)
				break
			}
		}
	case codews.LayoutDock:
		m.ensureDockSynced()
		hostID := hostSess.ID
		if m.codeWS.DockPlacement[hostID] == "bottom" {
			m.codeWS.Data.Dock.BottomCollapsed = false
			if z := m.findDockBottomZoneByPane(hostID); z != nil {
				m.selectDockBottomPane(z.ID, hostID)
			}
		} else {
			m.codeWS.Data.Dock.TopMode = "stack"
			m.codeWS.Data.Dock.BottomMaximized = false
			m.selectDockTopSession(hostID)
		}
	case codews.LayoutStrip:
		m.codeWS.StripFocusKey = sess.ID
		m.codeWS.StripScrollIntoKey = sess.ID
	case codews.LayoutStage:
		m.codeWS.StageTarget = "term:" + sess.ID
	case codews.LayoutCodeOnly:
		m.codeWS.Data.LayoutMode = codews.LayoutBento
	}
}

// inferSubDirForSessionInFolder 根据宿主会话工作目录推导其在所属根文件夹下的真实子目录路径（位于根目录时返回空串）。
func (m *Module) inferSubDirForSessionInFolder(hostSess *embeddedTermSession, f *codews.WorkspaceFolder) string {
	if hostSess == nil || f == nil {
		return ""
	}
	ap := hostSess.activePane()
	if ap == nil {
		return ""
	}
	rawDir := strings.TrimSpace(ap.currentDir())
	if rawDir == "" {
		rawDir = strings.TrimSpace(ap.Spec.DisplayDir)
	}
	if rawDir == "" {
		return ""
	}
	candidate := rawDir
	if strings.HasPrefix(rawDir, "/") {
		if isWSLUNCFast(f.Path) {
			if d, _, ok := envscan.ToWSLUnixPath(f.Path); ok && d != "" {
				if unc := termkit.WSLUnixToUNCPath(d, rawDir); unc != "" {
					candidate = unc
				}
			}
		} else if isWindowsMountUnixPath(cleanUnixPathExact(rawDir)) {
			uClean := cleanUnixPathExact(rawDir)
			drive := strings.ToUpper(uClean[5:6])
			rest := ""
			if len(uClean) > 6 {
				rest = strings.ReplaceAll(uClean[6:], "/", `\`)
			}
			candidate = drive + ":" + rest
		}
	}
	chain := codews.DirChainBetween(f.Path, candidate)
	if len(chain) == 0 {
		return ""
	}
	// 如果根文件夹是项目集合目录，对齐到其一级子项目（或更精确的显式作用域）
	scopeDir, isSub := codews.ResolveSmartTerminalScopeDir(f.Path, candidate, codews.SmartScopeCallbacks{
		IsContainer:        m.isDirProjectContainer,
		IsOwnProjectSubdir: m.isDirOwnProjectSubdir,
		HasDedicatedTerm:   m.dirHasDirectTerminal,
		IsExplicitScope:    m.isDirExplicitTerminalScope,
	})
	if isSub && scopeDir != "" && !equalPath(scopeDir, f.Path) {
		return scopeDir
	}
	return ""
}

// CloseExitedWorkspaceTerminalsForScope 按当前终端坞隔离作用域（支持子目录）关闭已退出的终端会话。
func (m *Module) CloseExitedWorkspaceTerminalsForScope(scope dockScopeTarget) int {
	if !scope.Active || !scope.IsSubDir {
		folderID := ""
		if scope.Active && scope.Folder != nil {
			folderID = scope.Folder.ID
		}
		return m.CloseExitedWorkspaceTerminals(folderID)
	}
	return m.CloseExitedWorkspaceTerminalsForDir(scope.Folder.ID, scope.Dir)
}

// CloseExitedWorkspaceTerminalsForDir 批量关闭指定子目录（含子树）内已退出的终端会话。
func (m *Module) CloseExitedWorkspaceTerminalsForDir(folderID, dirPath string) int {
	idx := m.ensureFolderIndex()
	var ids []string
	for _, s := range m.term.Sessions {
		if s == nil || s.hasRunningPane() || s.isLazyStandby() || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		if !m.sessionMatchesSubDir(idx, s, dirPath) {
			continue
		}
		ids = append(ids, s.ID)
	}
	for _, id := range ids {
		m.closeTerminalSession(id)
	}
	if len(ids) > 0 {
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.toast(i18n.T("t_codews_mt_batch_close_exited"), i18n.Tf("t_codews_mt_closed_count_toast", i18n.Args{"count": len(ids)}), "info")
	}
	return len(ids)
}

// RequestCloseWorkspaceTerminalsForDir 批量关闭某子目录（及其子树）下的全部终端（存在运行中进程时弹出安全确认）。
func (m *Module) RequestCloseWorkspaceTerminalsForDir(folderID, dirPath string) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" || clean == "." {
		return
	}
	idx := m.ensureFolderIndex()
	var allIDs []string
	runningCnt := 0
	for _, s := range m.term.Sessions {
		if s == nil || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		if !m.sessionMatchesSubDir(idx, s, clean) {
			continue
		}
		allIDs = append(allIDs, s.ID)
		if s.hasRunningPane() {
			runningCnt++
		}
	}
	if len(allIDs) == 0 {
		return
	}
	dirName := filepath.Base(strings.TrimRight(clean, `/\`))
	doClose := func() {
		for _, id := range allIDs {
			m.closeTerminalSession(id)
		}
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.syncDockActiveTargetForCurrentFolder()
		m.toast(i18n.T("t_codews_mt_batch_close_dir"), i18n.Tf("t_codews_mt_closed_count_toast", i18n.Args{"count": len(allIDs)}), "info")
	}
	if runningCnt == 0 || m.host == nil {
		doClose()
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_codews_mt_batch_close_dir"),
		Message:      i18n.Tf("t_codews_mt_batch_close_confirm", i18n.Args{"folder": dirName, "total": len(allIDs), "running": runningCnt}),
		ConfirmLabel: i18n.T("t_codews_mt_batch_close_dir"),
		Danger:       true,
		OnConfirm:    doClose,
	})
}

// CloseExitedWorkspaceTerminals 批量关闭指定目录（或全部）已退出的终端会话。
func (m *Module) CloseExitedWorkspaceTerminals(folderID string) int {
	var ids []string
	for _, s := range m.term.Sessions {
		if s == nil || s.hasRunningPane() || s.isLazyStandby() {
			continue
		}
		if folderID != "" && !m.sessionBelongsToFolderID(s, folderID) {
			continue
		}
		ids = append(ids, s.ID)
	}
	for _, id := range ids {
		m.closeTerminalSession(id)
	}
	if len(ids) > 0 {
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.toast(i18n.T("t_codews_mt_batch_close_exited"), i18n.Tf("t_codews_mt_closed_count_toast", i18n.Args{"count": len(ids)}), "info")
	}
	return len(ids)
}

// RequestCloseWorkspaceTerminalsForFolder 批量关闭某项目目录下的全部终端（存在运行中进程时弹出安全确认）。
func (m *Module) RequestCloseWorkspaceTerminalsForFolder(folderID string) {
	var allIDs []string
	runningCnt := 0
	folderName := ""
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == folderID {
			folderName = f.Name
			for _, s := range m.folderSessionsAll(f) {
				allIDs = append(allIDs, s.ID)
				if s.hasRunningPane() {
					runningCnt++
				}
			}
			break
		}
	}
	if len(allIDs) == 0 {
		return
	}
	doClose := func() {
		for _, id := range allIDs {
			m.closeTerminalSession(id)
		}
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.toast(i18n.T("t_codews_mt_batch_close_dir"), i18n.Tf("t_codews_mt_closed_count_toast", i18n.Args{"count": len(allIDs)}), "info")
	}
	if runningCnt == 0 || m.host == nil {
		doClose()
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_codews_mt_batch_close_dir"),
		Message:      i18n.Tf("t_codews_mt_batch_close_confirm", i18n.Args{"folder": folderName, "total": len(allIDs), "running": runningCnt}),
		ConfirmLabel: i18n.T("t_codews_mt_batch_close_dir"),
		Danger:       true,
		OnConfirm:    doClose,
	})
}

// --- 5. 单目录多终端编排模板（一键保存与复现） ---

func (m *Module) FolderTemplatesForPath(folderPath string) []codews.FolderTermTemplate {
	clean := strings.TrimSpace(folderPath)
	out := make([]codews.FolderTermTemplate, 0)
	for _, tpl := range m.codeWS.Data.FolderTemplates {
		if clean == "" || tpl.FolderPath == "" || equalPath(tpl.FolderPath, clean) {
			out = append(out, tpl)
		}
	}
	return out
}

func (m *Module) SaveFolderTermTemplate(f codews.WorkspaceFolder, name string) (codews.FolderTermTemplate, bool) {
	sessions := m.folderSessionsAll(f)
	if len(sessions) == 0 {
		m.toast(i18n.T("t_codews_mt_tpl_save"), i18n.T("t_codews_mt_tpl_empty"), "warning")
		return codews.FolderTermTemplate{}, false
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = fmt.Sprintf("%s (%d)", firstNonEmpty(f.Name, filepath.Base(f.Path)), len(sessions))
	}
	canvasBySess := make(map[string]codews.CanvasWindow, len(m.codeWS.Data.Canvas.Windows))
	for _, w := range m.codeWS.Data.Canvas.Windows {
		if w.Kind == "term" && w.SessionID != "" {
			canvasBySess[w.SessionID] = w
		}
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutDock {
		m.ensureDockSynced()
	}
	tplDockZoneBySess := make(map[string]string, len(sessions))
	allowed := make(map[string]*embeddedTermSession, len(sessions))
	for _, s := range sessions {
		if s != nil {
			allowed[s.ID] = s
		}
	}
	ordered := make([]*embeddedTermSession, 0, len(sessions))
	seen := make(map[string]bool, len(sessions))
	addOrdered := func(s *embeddedTermSession) {
		if s == nil || seen[s.ID] {
			return
		}
		seen[s.ID] = true
		ordered = append(ordered, s)
	}
	for idx, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		tag := fmt.Sprintf("top:%d", idx)
		for _, sid := range st.Order {
			tplDockZoneBySess[sid] = tag
			if s := allowed[sid]; s != nil {
				addOrdered(s)
			}
		}
	}
	for idx, z := range m.codeWS.DockBottomZones {
		if z == nil {
			continue
		}
		tag := fmt.Sprintf("bottom:%d", idx)
		for _, sid := range z.PaneIDs {
			tplDockZoneBySess[sid] = tag
			if s := allowed[sid]; s != nil {
				addOrdered(s)
			}
		}
	}
	for _, s := range sessions {
		addOrdered(s)
	}
	items := make([]codews.FolderTermTemplateItem, 0, len(ordered))
	for _, s := range ordered {
		ap := s.activePane()
		if ap == nil {
			continue
		}
		sub := sessionSubdirSlug(s, f.Path)
		if sub == "root" {
			sub = ""
		}
		dz := tplDockZoneBySess[s.ID]
		if dz == "" {
			if p := m.codeWS.DockPlacement[s.ID]; p == "top" || p == "bottom" {
				dz = p
			}
		}
		sg := ""
		if cw, ok := canvasBySess[s.ID]; ok {
			sg = cw.StackGroup
		}
		items = append(items, codews.FolderTermTemplateItem{
			Title:      stripTrailingCopyNumber(s.displayTitle()),
			AgentID:    firstNonEmpty(s.AgentID, "shell"),
			Target:     m.sessionTargetString(s),
			SubDir:     sub,
			Command:    ap.Command,
			DockZone:   dz,
			StackGroup: sg,
		})
	}
	if len(items) == 0 {
		return codews.FolderTermTemplate{}, false
	}
	tpl := codews.FolderTermTemplate{
		ID:         fmt.Sprintf("ftpl_%d", time.Now().UnixNano()),
		Name:       trimmed,
		FolderPath: f.Path,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
		Items:      items,
	}
	next := make([]codews.FolderTermTemplate, 0, min(len(m.codeWS.Data.FolderTemplates)+1, maxSavedFolderTemplates))
	next = append(next, tpl)
	for _, old := range m.codeWS.Data.FolderTemplates {
		if len(next) >= maxSavedFolderTemplates {
			break
		}
		next = append(next, old)
	}
	m.codeWS.Data.FolderTemplates = next
	m.saveCodeWorkspaceAsync()
	m.toast(i18n.T("t_codews_mt_tpl_saved_toast"), fmt.Sprintf("%s (%d)", tpl.Name, len(tpl.Items)), "success")
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder_template.save", "workspace", map[string]string{"count": strconv.Itoa(len(tpl.Items))})
	return tpl, true
}

func (m *Module) LaunchFolderTermTemplate(f codews.WorkspaceFolder, templateID string) int {
	var tpl *codews.FolderTermTemplate
	for i := range m.codeWS.Data.FolderTemplates {
		if m.codeWS.Data.FolderTemplates[i].ID == templateID {
			cp := m.codeWS.Data.FolderTemplates[i]
			tpl = &cp
			break
		}
	}
	if tpl == nil || len(tpl.Items) == 0 {
		return 0
	}
	folderCopy := f
	restoredBottomZones := make(map[int]string)
	launchOne := func(it codews.FolderTermTemplateItem) bool {
		dir := folderCopy.Path
		if sub := strings.TrimSpace(it.SubDir); sub != "" {
			dir = joinWorkspaceSubPath(folderCopy.Path, sub)
		}
		dockSlot, bottomIdx, hasBottomIdx := m.resolveRestoredDockSlot(it.DockZone, restoredBottomZones)
		sess := m.launchWorkspaceTerminalCustom(&folderCopy, dir, it.AgentID, it.Command, it.Title, it.Target, false, dockSlot)
		m.recordRestoredBottomZone(sess, bottomIdx, hasBottomIdx, restoredBottomZones)
		if sess != nil && it.StackGroup != "" && m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			for i := range m.codeWS.Data.Canvas.Windows {
				if m.codeWS.Data.Canvas.Windows[i].SessionID == sess.ID {
					m.codeWS.Data.Canvas.Windows[i].StackGroup = it.StackGroup
					m.fitZoneBoundsToMembers(m.codeWS.Data.Canvas.Windows[i].FolderID)
					break
				}
			}
		}
		return sess != nil
	}

	if m.disableDesktop() || m.isDemo() || len(tpl.Items) <= lazyBatchLaunchSize {
		launched := 0
		for _, it := range tpl.Items {
			if launchOne(it) {
				launched++
			}
		}
		m.toast(i18n.T("t_codews_mt_tpl_launched_toast"), fmt.Sprintf("%s (%d)", tpl.Name, launched), "success")
		return launched
	}

	launched := 0
	for i := 0; i < lazyBatchLaunchSize && i < len(tpl.Items); i++ {
		if launchOne(tpl.Items[i]) {
			launched++
		}
	}
	rest := append([]codews.FolderTermTemplateItem(nil), tpl.Items[lazyBatchLaunchSize:]...)
	go func() {
		for i := 0; i < len(rest); i += lazyBatchLaunchSize {
			time.Sleep(lazyBatchStaggerDelay)
			end := min(i+lazyBatchLaunchSize, len(rest))
			batch := rest[i:end]
			m.updateUI(func() {
				if m.quitting {
					return
				}
				for _, it := range batch {
					launchOne(it)
				}
			})
		}
	}()
	total := launched + len(rest)
	m.toast(i18n.T("t_codews_mt_tpl_launched_toast"), fmt.Sprintf("%s (%d)", tpl.Name, total), "success")
	return total
}

func (m *Module) DeleteFolderTermTemplate(templateID string) bool {
	kept := make([]codews.FolderTermTemplate, 0, len(m.codeWS.Data.FolderTemplates))
	removed := false
	for _, tpl := range m.codeWS.Data.FolderTemplates {
		if tpl.ID == templateID {
			removed = true
			continue
		}
		kept = append(kept, tpl)
	}
	if !removed {
		return false
	}
	m.codeWS.Data.FolderTemplates = kept
	m.saveCodeWorkspaceAsync()
	return true
}

// --- 6. 侧栏项目目录行可展开终端子列表 + 紧凑筛选/批量管理条 ---

func (m *Module) ensureExpandedFolderTermsMap() map[string]bool {
	if m.codeWS.ExpandedFolderTerms == nil {
		m.codeWS.ExpandedFolderTerms = make(map[string]bool)
	}
	return m.codeWS.ExpandedFolderTerms
}

func (m *Module) ensureExpandedDirTermsMap() map[string]bool {
	if m.codeWS.ExpandedDirTerms == nil {
		m.codeWS.ExpandedDirTerms = make(map[string]bool)
	}
	return m.codeWS.ExpandedDirTerms
}

func (m *Module) renderSidebarFolderTerminalSublist(p uikit.Palette, f codews.WorkspaceFolder, allSessions []*embeddedTermSession) {
	m.renderSidebarDirTerminalSublist(p, f, f.Path, "f-"+f.ID, 14, true, allSessions)
}

func (m *Module) renderSidebarDirTerminalSublist(p uikit.Palette, f codews.WorkspaceFolder, targetDir, keySuffix string, leftMargin float32, isRoot bool, allSessions []*embeddedTermSession) {
	if len(allSessions) == 0 {
		return
	}
	visible := m.filterSessionsByQuery(allSessions, m.codeWS.TermFilter)
	lazyCnt := 0
	exitedCnt := 0
	for _, s := range allSessions {
		if s.isLazyStandby() {
			lazyCnt++
		} else if !s.hasRunningPane() {
			exitedCnt++
		}
	}

	ui.Column().Key("cws-fterms-"+keySuffix).Style(style.Width(style.Fill), style.Margin(2, 4, 4, leftMargin), style.Padding(5, 6), style.Gap(4), style.Radius(7), style.Background(p.SurfaceSub.Alpha(0.75)), style.BorderWidth(1), style.BorderColor(p.NavDivider)).Children(func() {
		// 紧凑批量操作条
		ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {

			ui.Text(i18n.Tf("t_codews_mt_dir_terms_header", i18n.Args{"count": len(allSessions)})).
				Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.NavTextSecondary), style.SingleLine(true))
			ui.Spacer()
			if lazyCnt > 0 {
				uikit.RenderPillButton(p, "ft-wake-"+keySuffix, uikit.IconPlay, i18n.Tf("t_codews_mt_wake_all", i18n.Args{"count": lazyCnt}), false, func() {
					if isRoot {
						m.MaterializeAllLazyWorkspaceTerminals(f.ID)
					} else {
						m.MaterializeAllLazyWorkspaceTerminalsForScope(dockScopeTarget{Active: true, Folder: &f, Dir: targetDir, IsSubDir: true})
					}
				})

			}
			if exitedCnt > 0 {
				uikit.RenderPillButton(p, "ft-clx-"+keySuffix, uikit.IconTrash, i18n.T("t_codews_mt_batch_close_exited"), false, func() {
					if isRoot {
						m.CloseExitedWorkspaceTerminals(f.ID)
					} else {
						m.CloseExitedWorkspaceTerminalsForDir(f.ID, targetDir)
					}
				})

			}
			if isRoot {
				uikit.RenderPillButton(p, "ft-tpl-"+keySuffix, uikit.IconArchive, i18n.T("t_codews_mt_tpl_save_short"), false, func() {
					m.SaveFolderTermTemplate(f, "")
				})

			}
			uikit.RenderPillButton(p, "ft-cla-"+keySuffix, uikit.IconClose, i18n.T("t_codews_mt_batch_close_all_short"), false, func() {
				if isRoot {
					m.RequestCloseWorkspaceTerminalsForFolder(f.ID)
				} else {
					m.RequestCloseWorkspaceTerminalsForDir(f.ID, targetDir)
				}
			})

		})

		// 终端数量 >= 4 时展示快捷模糊过滤框
		filterRev := ui.NewSignal[uint64](0)
		if len(allSessions) >= 4 || m.codeWS.TermFilter != "" {

			ui.Row().Style(style.Width(style.Fill), style.Height(23), style.Padding(0, 6), style.Gap(4), style.Radius(5), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {

				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.TextMuted), style.NoShrink(true))
				fltSig := uikit.BindString(&m.codeWS.TermFilter, func(string) {
					filterRev.Set(filterRev.Peek() + 1)
				})
				ui.TextInputBase(fltSig).
					Placeholder(i18n.T("t_codews_mt_filter_placeholder")).Key("cws-ft-flt-"+keySuffix).
					Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(10.5)), style.TextColor(p.Text)).
					Label(i18n.T("t_codews_mt_filter_placeholder"))
				ui.Show(func() bool { return fltSig.Get() != "" }, func() {
					clr := ui.ButtonBase().Key("cws-ft-fclr-"+keySuffix).Style(uikit.SizeAttr(14, 14), style.Radius(99), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer)).Label(i18n.T("t_common_clear"))
					clr.Children(func() {

						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9, 9), style.TextColor(p.TextMuted))
					})
					clr.OnClick(uikit.Action(func() {
						fltSig.Set("")
						m.codeWS.TermFilter = ""
					}))
				})
			})
		}

		ui.DynamicOn(filterRev.Get, func(uint64) {
			curVisible := m.filterSessionsByQuery(allSessions, m.codeWS.TermFilter)
			for _, s := range curVisible {
				sCopy := s
				isActive := sCopy.ID == m.codeWS.ActiveTermID
				isLazy := sCopy.isLazyStandby()
				dotCol := m.workspaceTerminalStatusDot(p, sCopy)
				if isLazy {
					dotCol = p.Accent.Alpha(0.65)
				}
				subSlug := sessionSubdirSlug(sCopy, targetDir)

				rowStyle := []style.Attr{
					style.Width(style.Fill), style.Padding(4, 6), style.Gap(5), style.Radius(5),
					style.Align(style.Center), style.Cursor(style.CursorPointer),
				}
				if isActive {
					rowStyle = append(rowStyle, style.Background(p.NavActiveBg), style.BorderWidth(1), style.BorderColor(p.NavActiveBorder))
				} else {
					rowStyle = append(rowStyle, style.Hover(style.Background(p.NavHoverBg)))
				}
				row := ui.Row().Key("cws-ft-item-" + keySuffix + "-" + sCopy.ID).Group().Style(rowStyle...)
				renameLoc := termRenameSidebar + ":" + keySuffix
				isRenaming := m.renamingWorkspaceTermAt(sCopy.ID, renameLoc)
				row.Children(func() {

					ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dotCol), style.NoShrink(true))
					if isRenaming {
						m.renderInlineRenameTermInput(p, "cws-ft-rn-"+keySuffix+"-"+sCopy.ID, sCopy, p.FS(10.5))
					} else {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {

								ui.Text(sCopy.displayTitle()).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.NavText), style.Grow(1), style.SingleLine(true))
								if subSlug != "" && subSlug != "root" {
									uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, subSlug)
								}
								if isLazy {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_lazy_badge"))
								}
							})
							if tail := terminalTailPreviewLines(sCopy, 1); len(tail) > 0 {

								ui.Text(tail[0]).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.TextColor(p.NavTextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
							}
						})
					}
					ui.Box().Style(style.NoShrink(true), style.Invisible(!isActive), style.GroupHover(style.Invisible(false))).Children(func() {
						cls := ui.ButtonBase().Key("cws-ft-cls-"+keySuffix+"-"+sCopy.ID).Style(
							uikit.SizeAttr(16, 16), style.Radius(4),
							style.Hover(style.Background(p.DangerSoft)),
							style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
						).Label(i18n.T("t_common_close"))
						cls.Children(func() {

							ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9, 9), style.TextColor(p.TextMuted))
						})
						cls.OnClick(uikit.Action(func() {
							m.closeTerminalSession(sCopy.ID)
							m.syncCardTabGroups()
							m.ensureDockSynced()
						}))
					})
				})
				if !isRenaming {
					row.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
							m.beginRenameWorkspaceTermAt(sCopy, renameLoc)
						}
					})
					row.OnClick(uikit.Action(func() {
						m.focusAndJumpToWorkspaceSession(sCopy)
					}))
				}
				row.ContextMenu(func(menu *ui.Menu) {
					if isLazy {
						menu.Item(i18n.T("t_term_lazy_start_btn")).Icon(uikit.MenuIconForSVG(uikit.IconPlay)).OnClick(uikit.Action(func() {
							m.materializeLazySession(sCopy)
						}))
					}
					menu.Item(i18n.T("t_codews_mt_rename_term")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
						m.beginRenameWorkspaceTermAt(sCopy, renameLoc)
					}))
					menu.Separator()
					menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
						m.closeTerminalSession(sCopy.ID)
						m.syncCardTabGroups()
						m.ensureDockSynced()
					}))
				})
			}
		})
		_ = visible
	})
}

func (m *Module) renderDockTermFilterStrip(p uikit.Palette, keyPrefix string, totalCount int) {
	if totalCount < 4 && m.codeWS.TermFilter == "" {
		return
	}

	ui.Row().Key(keyPrefix+"-flt-wrap").Style(style.Width(150), style.Height(23), style.Padding(0, 6), style.Gap(4), style.Radius(6), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.NoShrink(true)).Children(func() {

		ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.TextMuted), style.NoShrink(true))
		fltSig := uikit.BindString(&m.codeWS.TermFilter, func(string) {
			m.dockRev.Bump()
		})
		ui.TextInputBase(fltSig).
			Placeholder(i18n.T("t_codews_mt_filter_placeholder")).Key(keyPrefix+"-flt-inp").
			Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(10.5)), style.TextColor(p.Text)).
			Label(i18n.T("t_codews_mt_filter_placeholder"))

		ui.Show(func() bool { return fltSig.Get() != "" }, func() {
			clr := ui.ButtonBase().Key(keyPrefix+"-flt-clr").Style(uikit.SizeAttr(14, 14), style.Radius(99), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer)).Label(i18n.T("t_common_clear"))
			clr.Children(func() {

				ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9, 9), style.TextColor(p.TextMuted))
			})
			clr.OnClick(uikit.Action(func() {
				fltSig.Set("")
				m.codeWS.TermFilter = ""
				m.dockRev.Bump()
			}))
		})
	})
}
