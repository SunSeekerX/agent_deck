package ui

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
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
		if s == nil || !s.isLazyStandby() {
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

func (m *Module) captureSavedWorkspaceTerminals() []codews.PersistedWorkspaceTerm {
	if m.isDemo() || m.cfg().Terminal.NormalizedSessionRestoreMode() == "off" {
		return nil
	}
	if len(m.term.Sessions) == 0 && len(m.term.TearOutWindows) == 0 {
		return nil
	}
	includeContent := m.cfg().Terminal.NormalizedSessionRestoreMode() == "layout_and_content"

	canvasBySess := make(map[string]codews.CanvasWindow, len(m.codeWS.Data.Canvas.Windows))
	for _, w := range m.codeWS.Data.Canvas.Windows {
		if w.Kind == "term" && w.SessionID != "" {
			canvasBySess[w.SessionID] = w
		}
	}
	dockZoneBySess := make(map[string]string, len(m.term.Sessions))
	for idx, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		for _, sid := range st.Order {
			dockZoneBySess[sid] = fmt.Sprintf("top:%d", idx)
		}
	}
	for sid, place := range m.codeWS.DockPlacement {
		if place == "bottom" {
			dockZoneBySess[sid] = "bottom"
		}
	}

	type saveTermItem struct {
		sess     *embeddedTermSession
		dockZone string
	}
	candidates := make([]saveTermItem, 0, len(m.term.Sessions)+len(m.term.TearOutWindows))
	for _, s := range m.term.Sessions {
		if s == nil || s.IsService {
			continue
		}
		candidates = append(candidates, saveTermItem{sess: s, dockZone: dockZoneBySess[s.ID]})
	}
	for _, tid := range m.sortedWorkspaceTearOutIDs() {
		entry := m.term.TearOutWindows[tid]
		if entry == nil || entry.Session == nil || entry.Session.IsService {
			continue
		}
		dz := "bottom"
		if entry.OrigSide == "top" {
			dz = "top:0"
		}
		candidates = append(candidates, saveTermItem{sess: entry.Session, dockZone: dz})
	}

	activeID := firstNonEmpty(m.codeWS.ActiveTermID, m.term.ActiveSessionID)
	out := make([]codews.PersistedWorkspaceTerm, 0, min(len(candidates), maxSavedWorkspaceTerms))
	for _, item := range candidates {
		s := item.sess
		if len(out) >= maxSavedWorkspaceTerms {
			break
		}
		ap := s.activePane()
		if ap == nil {
			continue
		}
		folderID := m.inferFolderIDForSession(s)
		folderPath := m.folderPathByID(folderID)
		if folderPath == "" {
			folderPath = m.sessionFolderPath(s)
		}
		var tail []string
		// 安全红线：提权窗格绝不持久化输出预览内容
		if includeContent && !ap.Elevated {
			if ap.LazyPending && len(ap.LazyRestoreTail) > 0 {
				tail = append([]string(nil), ap.LazyRestoreTail...)
			} else {
				tail = terminalTailPreviewLines(s, 24)
			}
		}
		rec := codews.PersistedWorkspaceTerm{
			SessionID:    s.ID,
			FolderID:     folderID,
			FolderPath:   folderPath,
			WorkDir:      ap.currentDir(),
			Title:        s.displayTitle(),
			CustomTitle:  strings.TrimSpace(s.CustomTitle),
			AgentID:      firstNonEmpty(s.AgentID, "shell"),
			Target:       m.sessionTargetString(s),
			Command:      ap.Command,
			ProfileID:    s.Profile.ID,
			DockZone:     item.dockZone,
			WasActive:    s.ID == activeID,
			RestoredTail: tail,
		}
		if cw, ok := canvasBySess[s.ID]; ok {
			rec.StackGroup = cw.StackGroup
			rec.CanvasX = cw.X
			rec.CanvasY = cw.Y
			rec.CanvasW = cw.W
			rec.CanvasH = cw.H
		}
		out = append(out, rec)
	}
	return out
}

// restoreSavedWorkspaceTerminals 启动恢复工作台终端：
// 仅立即拉起 1 个前台活跃终端的 ConPTY，其余后台终端一律以零进程开销的懒启动占位态还原，
// 用户点击/聚焦或一键「全部启动」时再原地拉起真实 ConPTY。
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

	activeIdx := 0
	for i, rec := range saved {
		if rec.WasActive {
			activeIdx = i
			break
		}
	}

	restoredLazy := 0
	restoredLive := 0
	var activeSess *embeddedTermSession
	// 桌面真实启动期：先以零开销懒占位完成 Init（不阻塞窗口首帧显示），窗口显现后立即异步拉起前台活跃终端 ConPTY；
	// 无头测试模式（disableDesktop）保持同步拉起以确保单测断言确定性。
	deferActiveLive := !m.disableDesktop() && !m.isDemo()

	for idx, rec := range saved {
		if idx >= maxSavedWorkspaceTerms {
			break
		}
		var folder *codews.WorkspaceFolder
		for i := range m.codeWS.Data.Folders {
			f := &m.codeWS.Data.Folders[i]
			if (rec.FolderID != "" && f.ID == rec.FolderID) ||
				(rec.FolderPath != "" && (equalPath(f.Path, rec.FolderPath) || pathWithinDir(rec.FolderPath, f.Path))) {
				folder = f
				break
			}
		}
		workDir := firstNonEmpty(rec.WorkDir, rec.FolderPath)
		if workDir == "" && folder != nil {
			workDir = folder.Path
		}
		dockSlot := m.resolveRestoredDockSlot(rec.DockZone)

		var sess *embeddedTermSession
		if idx == activeIdx && !deferActiveLive {
			// 前台活跃终端立即拉起真实 ConPTY
			sess = m.launchWorkspaceTerminalCustom(folder, workDir, rec.AgentID, rec.Command, rec.Title, rec.Target, false, dockSlot)
			if sess != nil {
				if rec.CustomTitle != "" {
					sess.CustomTitle = rec.CustomTitle
				}
				activeSess = sess
				restoredLive++
			}
		} else {
			// 后台终端（以及桌面启动期首帧前的前台活跃终端）以零进程懒启动态还原，避免 ConPTY 阻塞首帧显示
			sess = m.createLazyWorkspaceSession(folder, workDir, rec, dockSlot)
			if sess != nil {
				if idx == activeIdx {
					activeSess = sess
					restoredLive++
				} else {
					restoredLazy++
				}
			}
		}

		if sess != nil && m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.applyRestoredCanvasCoords(sess, rec)
		}
	}

	if activeSess != nil {
		m.codeWS.ActiveTermID = activeSess.ID
		m.term.ActiveSessionID = activeSess.ID
		if isSessionWSL(activeSess) {
			m.codeWS.ActiveWSLTermID = activeSess.ID
		} else {
			m.codeWS.ActiveWinTermID = activeSess.ID
		}
		if deferActiveLive && activeSess.isLazyStandby() {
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

func (m *Module) resolveRestoredDockSlot(dockZone string) string {
	if strings.HasPrefix(dockZone, "top:") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(dockZone, "top:")); err == nil && idx >= 0 {
			for len(m.codeWS.DockTopStacks) <= idx && len(m.codeWS.DockTopStacks) < 4 {
				m.codeWS.DockTopStacks = append(m.codeWS.DockTopStacks, &dockTopStack{ID: m.nextDockStackID()})
			}
			if idx < len(m.codeWS.DockTopStacks) && m.codeWS.DockTopStacks[idx] != nil {
				return "top:" + m.codeWS.DockTopStacks[idx].ID
			}
		}
		return "top"
	}
	if dockZone == "bottom" || dockZone == "top" {
		return dockZone
	}
	return ""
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
	prof, isWSL, env, err := m.workspaceResolveTerminalTarget(rec.Target)
	if err != nil {
		prof = m.defaultTerminalProfile()
		isWSL = isWSLTermProfile(prof)
	}
	workDir := strings.TrimSpace(dirOverride)
	if workDir != "" && isWSL {
		if _, unixPath, ok := envscan.ToWSLUnixPath(workDir); ok {
			workDir = unixPath
		} else if wslDir, ok := termkit.WindowsToWSLPath(workDir); ok {
			workDir = wslDir
		}
	}
	spec := termkit.BuildLaunchSpecWithOptions(prof, workDir, rec.Command, env, termkit.LaunchOptions{})

	sessID := m.nextTerminalID("ts")
	paneID := m.nextTerminalID("tp")
	title := strings.TrimSpace(rec.Title)
	if title == "" {
		title = firstNonEmpty(prof.Name, "Terminal")
	}
	now := time.Now()
	pane := &embeddedTermPane{
		ID:              paneID,
		Title:           title,
		Profile:         prof,
		Spec:            spec,
		Env:             env,
		WorkDir:         workDir,
		Command:         rec.Command,
		Running:         false,
		Exited:          false,
		LazyPending:     true,
		LazyRestoreTail: append([]string(nil), rec.RestoredTail...),
		TailPreview:     append([]string(nil), rec.RestoredTail...),
		CommandHistory:  termkit.NewCommandHistoryRing(termkit.DefaultCommandHistoryLimit),
		CreatedAt:       now,
	}

	projID := rec.FolderID
	if folder != nil {
		projID = m.resolveOrSyncProjectIDForFolder(folder)
	}
	sess := &embeddedTermSession{
		ID:           sessID,
		CustomTitle:  strings.TrimSpace(rec.CustomTitle),
		AutoTitle:    title,
		ProjectID:    projID,
		AgentID:      firstNonEmpty(rec.AgentID, "shell"),
		Profile:      prof,
		Env:          env,
		Root:         termkit.NewLeaf(paneID),
		Panes:        map[string]*embeddedTermPane{paneID: pane},
		ActivePaneID: paneID,
		Activity:     "idle",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}

	m.term.Sessions = append(m.term.Sessions, sess)
	if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
		m.attachTerminalToCanvas(sess, false)
	} else if m.codeWS.Data.LayoutMode == codews.LayoutDock || dockSlot != "" {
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
	return sess
}

// materializeLazyPane 将处于零开销懒启动占位态的终端原地升级为真实运行中的 ConPTY。
func (m *Module) materializeLazyPane(sess *embeddedTermSession, pane *embeddedTermPane) bool {
	if sess == nil || pane == nil || !pane.LazyPending {
		return false
	}
	pane.LazyPending = false
	fresh, err := m.createTerminalPaneWithOptsAndEnv(
		sess.ID,
		pane.Profile,
		pane.WorkDir,
		pane.Command,
		pane.Env,
		pane.Title,
		pane.LaunchOpts,
		pane.ExtraEnv,
		pane.ID,
	)
	if err != nil {
		pane.ErrorMsg = err.Error()
		pane.Exited = true
		pane.ExitCode = 1
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		return false
	}
	if len(pane.LazyRestoreTail) > 0 && fresh.Term == nil && len(fresh.DemoLines) > 0 {
		fresh.TailPreview = append([]string(nil), pane.LazyRestoreTail...)
	}
	sess.Panes[pane.ID] = fresh
	if sess.ActivePaneID == "" {
		sess.ActivePaneID = fresh.ID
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
		if p != nil && p.LazyPending {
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
	if m.quitting || target == nil || !target.isLazyStandby() {
		return false
	}
	if m.workspaceFindSessionByID(target.ID) != target {
		return false
	}
	return m.materializeLazySession(target)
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
		if s == nil || !s.isLazyStandby() {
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
		if m.sessionBelongsToFolder(s, f) {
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
	items := make([]codews.FolderTermTemplateItem, 0, len(sessions))
	for _, s := range sessions {
		ap := s.activePane()
		if ap == nil {
			continue
		}
		sub := sessionSubdirSlug(s, f.Path)
		if sub == "root" {
			sub = ""
		}
		dz := ""
		if p := m.codeWS.DockPlacement[s.ID]; p == "top" || p == "bottom" {
			dz = p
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
	launchOne := func(it codews.FolderTermTemplateItem) bool {
		dir := folderCopy.Path
		if sub := strings.TrimSpace(it.SubDir); sub != "" {
			dir = joinWorkspaceSubPath(folderCopy.Path, sub)
		}
		sess := m.launchWorkspaceTerminalCustom(&folderCopy, dir, it.AgentID, it.Command, it.Title, it.Target, false, it.DockZone)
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
