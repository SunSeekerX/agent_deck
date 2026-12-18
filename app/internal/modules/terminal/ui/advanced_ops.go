package ui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
)

// tabColorPresets 提供侧栏标签页彩色标识条的精选预设色卡。
var tabColorPresets = []struct {
	Name string
	Hex  string
}{
	{"Blue", "#3B82F6"},
	{"Emerald", "#10B981"},
	{"Amber", "#F59E0B"},
	{"Rose", "#F43F5E"},
	{"Violet", "#8B5CF6"},
	{"Cyan", "#06B6D4"},
	{"Orange", "#F97316"},
	{"Pink", "#EC4899"},
}

func parseTabColor(hex string) (style.Color, bool) {
	r, g, b, ok := termkit.ParseHexRGB(hex)
	if !ok {
		return style.Transparent, false
	}
	return style.RGB(r, g, b), true
}

func colorToHex(col style.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", col.R, col.G, col.B)
}

func findParentSplitAxis(root *termkit.SplitNode, targetID string) termkit.SplitAxis {
	if root == nil || root.IsLeaf() || targetID == "" {
		return termkit.SplitHorizontal
	}
	if (root.First != nil && root.First.IsLeaf() && root.First.PaneID == targetID) ||
		(root.Second != nil && root.Second.IsLeaf() && root.Second.PaneID == targetID) {
		return root.Axis
	}
	if root.First != nil {
		for _, id := range root.First.PaneIDs() {
			if id == targetID {
				return findParentSplitAxis(root.First, targetID)
			}
		}
	}
	if root.Second != nil {
		for _, id := range root.Second.PaneIDs() {
			if id == targetID {
				return findParentSplitAxis(root.Second, targetID)
			}
		}
	}
	return termkit.SplitHorizontal
}

func recordPaneFocusMRU(sess *terminalSession, paneID string) {
	if sess == nil || paneID == "" {
		return
	}
	out := make([]string, 0, len(sess.PaneFocusMRU)+1)
	out = append(out, paneID)
	for _, id := range sess.PaneFocusMRU {
		if id != "" && id != paneID && sess.Panes[id] != nil {
			out = append(out, id)
		}
	}
	if len(out) > 16 {
		out = out[:16]
	}
	sess.PaneFocusMRU = out
}

// --- 全量 49 动作自定义快捷键分派（含 unbound 放行与 multiple_actions 顺序宏） ---

func (m *Module) executeCustomTerminalKeybinding(
	kb appcfg.TerminalKeybinding,
	sess, targetSess *terminalSession,
	pane *terminalPane,
	paneID string,
	isService bool,
) bool {
	return m.executeCustomTerminalKeybindingDepth(kb, sess, targetSess, pane, paneID, isService, 0)
}

func (m *Module) executeCustomTerminalKeybindingDepth(
	kb appcfg.TerminalKeybinding,
	sess, targetSess *terminalSession,
	pane *terminalPane,
	paneID string,
	isService bool,
	depth int,
) bool {
	act := strings.ToLower(strings.TrimSpace(kb.Action))
	switch act {
	case termkit.KeyActionUnbound:
		return false

	case termkit.KeyActionMultipleActions:
		if depth >= 4 || len(kb.Actions) == 0 {
			return false
		}
		executed := false
		for _, subName := range kb.Actions {
			sub := appcfg.TerminalKeybinding{
				Action: strings.TrimSpace(subName),
				Input:  kb.Input,
			}
			curSess := sess
			curTarget := targetSess
			curPane := pane
			curPaneID := paneID
			if curSess == nil {
				curSess = m.activeTerminalSession()
				curTarget = curSess
			}
			if curTarget != nil {
				curPane = curTarget.activePane()
				if curPane != nil {
					curPaneID = curPane.ID
				}
			}
			if m.executeCustomTerminalKeybindingDepth(sub, curSess, curTarget, curPane, curPaneID, isService, depth+1) {
				executed = true
			}
		}
		return executed

	case termkit.KeyActionInsertNewline:
		if pane == nil || pane.Term == nil {
			return false
		}
		rootPID := 0
		if pane.RootPID != nil {
			rootPID = pane.RootPID()
		}
		pane.Term.Send(termkit.ResolveInsertNewlineBytes(pane.Spec, rootPID))
		if targetSess != nil {
			targetSess.LastUserInputAt = time.Now()
			if !isService {
				m.MarkSessionSeen(targetSess)
			}
		}
		return true

	case termkit.KeyActionSendInput:
		if pane == nil || pane.Term == nil {
			return false
		}
		data := termkit.DecodeSendInput(kb.Input)
		if len(data) == 0 {
			return false
		}
		pane.Term.Send(data)
		if targetSess != nil {
			targetSess.LastUserInputAt = time.Now()
			if !isService {
				m.MarkSessionSeen(targetSess)
			}
		}
		return true

	case termkit.KeyActionSplitH, termkit.KeyActionSplitRight:
		return m.execSplitKeyAction(sess, paneID, "right")
	case termkit.KeyActionSplitLeft:
		return m.execSplitKeyAction(sess, paneID, "left")
	case termkit.KeyActionSplitV, termkit.KeyActionSplitDown:
		return m.execSplitKeyAction(sess, paneID, "down")
	case termkit.KeyActionSplitUp:
		return m.execSplitKeyAction(sess, paneID, "up")

	case termkit.KeyActionFocusLeft:
		return m.MoveFocusInSession(sess, termkit.FocusLeft)
	case termkit.KeyActionFocusRight:
		return m.MoveFocusInSession(sess, termkit.FocusRight)
	case termkit.KeyActionFocusUp:
		return m.MoveFocusInSession(sess, termkit.FocusUp)
	case termkit.KeyActionFocusDown:
		return m.MoveFocusInSession(sess, termkit.FocusDown)
	case termkit.KeyActionFocusPrev:
		return m.FocusPreviousPaneInSession(sess)

	case termkit.KeyActionSwapPaneNext:
		return m.SwapActivePaneWithDirection(sess, "")
	case termkit.KeyActionMovePaneNewTab:
		if sess == nil {
			return false
		}
		return m.MoveActivePaneToNewTab(sess) == nil
	case termkit.KeyActionToggleSplitOrientation:
		return m.FlipActiveSplitOrientation(sess)

	case termkit.KeyActionResizeLeft:
		return m.ResizeActivePane(sess, termkit.FocusLeft, 5)
	case termkit.KeyActionResizeRight:
		return m.ResizeActivePane(sess, termkit.FocusRight, 5)
	case termkit.KeyActionResizeUp:
		return m.ResizeActivePane(sess, termkit.FocusUp, 5)
	case termkit.KeyActionResizeDown:
		return m.ResizeActivePane(sess, termkit.FocusDown, 5)

	case termkit.KeyActionToggleZoom:
		return m.ToggleActivePaneZoom(sess)

	case termkit.KeyActionClosePane:
		if isService && targetSess != nil {
			m.CloseServiceSession(targetSess.ID)
			return true
		}
		if sess == nil {
			return false
		}
		m.CloseNativeTerminalPane(sess.ID, paneID)
		return true

	case termkit.KeyActionCloseOtherPanes:
		if sess == nil {
			return false
		}
		m.CloseOtherPanesInSession(sess)
		return true

	case termkit.KeyActionNewTab:
		projID := m.activeTerminalProjectID()
		if sess != nil && sess.ProjectID != "" {
			projID = sess.ProjectID
		}
		if _, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProjectID: projID}); err != nil {
			m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		}
		return true

	case termkit.KeyActionDuplicateTab:
		if sess == nil {
			return false
		}
		_, _ = m.DuplicateActiveSession(sess)
		return true

	case termkit.KeyActionCloseOtherTabs:
		if sess == nil {
			return false
		}
		m.CloseOtherTerminalSessions(sess.ID)
		return true

	case termkit.KeyActionRestoreLastClosed:
		m.RestoreLastClosedTerminalWithToast()
		return true

	case termkit.KeyActionToggleReadOnly:
		if pane == nil {
			return false
		}
		m.ToggleActivePaneReadOnly(targetSess, pane)
		return true

	case termkit.KeyActionToggleBroadcast:
		if sess == nil {
			return false
		}
		m.ToggleSessionBroadcast(sess)
		return true

	case termkit.KeyActionRestartConnection:
		if targetSess == nil || pane == nil {
			return false
		}
		if err := m.RestartTerminalPaneInPlace(targetSess.ID, pane.ID); err != nil {
			m.toast(i18n.T("t_terminal_toast_restart_failed"), i18n.FormatError(err), "error")
		}
		return true

	case termkit.KeyActionClearScreen:
		if pane == nil {
			return false
		}
		pane.clearTerminalScreen()
		return true

	case termkit.KeyActionClearScrollback:
		if pane == nil {
			return false
		}
		return m.ClearActivePaneScrollback(pane)

	case termkit.KeyActionExportBuffer:
		if pane == nil {
			return false
		}
		m.ExportActivePaneBuffer(pane)
		return true

	case termkit.KeyActionOpenCWD:
		if pane == nil {
			return false
		}
		m.OpenActivePaneCWD(pane)
		return true

	case termkit.KeyActionSearch:
		if sess == nil {
			return false
		}
		m.openSessionSearch(sess)
		return true

	case termkit.KeyActionSearchCommandHistory:
		m.OpenCommandHistoryModal(targetSess, pane)
		return true

	case termkit.KeyActionCopyAll:
		if pane == nil {
			return false
		}
		m.copyTerminalPaneAllText(pane)
		return true

	case termkit.KeyActionCopyLastOutput:
		if pane == nil {
			return false
		}
		m.CopyLastCommandOutput(pane)
		return true

	case termkit.KeyActionToggleGrid:
		m.ToggleTerminalGridMode()
		return true

	case termkit.KeyActionToggleServiceDrawer:
		m.ToggleServiceDrawer()
		return true

	case termkit.KeyActionToggleShader:
		m.CycleTerminalShader()
		return true

	case termkit.KeyActionOpacityUp:
		m.AdjustTerminalOpacity(5)
		return true

	case termkit.KeyActionOpacityDown:
		m.AdjustTerminalOpacity(-5)
		return true

	case termkit.KeyActionToggleQuake:
		m.ToggleQuakeTerminal()
		return true

	case termkit.KeyActionTearOutTab:
		if sess == nil {
			return false
		}
		_ = m.TearOutSession(sess.ID)
		return true

	case termkit.KeyActionToggleAlwaysOnTop:
		if wc, ok := host.UseService[host.WindowControlPort](m.host); ok && wc != nil {
			wc.SetAlwaysOnTop(!wc.IsAlwaysOnTop())
			return true
		}
		return false

	case termkit.KeyActionToggleFullscreen:
		if wc, ok := host.UseService[host.WindowControlPort](m.host); ok && wc != nil {
			wc.ToggleFullScreen()
			return true
		}
		return false

	case termkit.KeyActionDebugTap:
		m.ToggleDebugTapForActive()
		return true
	}
	return false
}

func (m *Module) execSplitKeyAction(sess *terminalSession, paneID, dir string) bool {
	if sess == nil {
		return false
	}
	if !sess.TornOut && m.ws.Quake.Session != sess {
		m.ws.ActiveSessionID = sess.ID
	}
	if paneID != "" {
		sess.ActivePaneID = paneID
	}
	if err := m.SplitSessionPaneDirected(sess, dir, "", "", "", 0); err != nil {
		toastKey := "t_terminal_toast_split_h_failed"
		if dir == "up" || dir == "down" || dir == "vertical" {
			toastKey = "t_terminal_toast_split_v_failed"
		}
		m.toast(i18n.T(toastKey), i18n.FormatError(err), "error")
	}
	return true
}

// --- 分屏拓扑高级操作 ---

func splitNodeInsert(node *termkit.SplitNode, targetID, newPaneID string, axis termkit.SplitAxis, newFirst bool, ratio float32) bool {
	if node == nil || targetID == "" || newPaneID == "" {
		return false
	}
	if node.IsLeaf() {
		if node.PaneID != targetID {
			return false
		}
		oldID := node.PaneID
		node.PaneID = ""
		node.Axis = axis
		if ratio >= 15 && ratio <= 85 {
			node.Ratio = ratio
		} else {
			node.Ratio = 50
		}
		if newFirst {
			node.First = termkit.NewLeaf(newPaneID)
			node.Second = termkit.NewLeaf(oldID)
		} else {
			node.First = termkit.NewLeaf(oldID)
			node.Second = termkit.NewLeaf(newPaneID)
		}
		return true
	}
	if splitNodeInsert(node.First, targetID, newPaneID, axis, newFirst, ratio) {
		return true
	}
	return splitNodeInsert(node.Second, targetID, newPaneID, axis, newFirst, ratio)
}

// SplitSessionPaneDirected 按四向或水平/垂直拆分会话当前活跃窗格，并支持指定 Profile/工作目录/命令/比例。
func (m *Module) SplitSessionPaneDirected(sess *terminalSession, dir, profileID, workDir, command string, ratio float32) error {
	if sess == nil {
		sess = m.activeTerminalSession()
	}
	if sess == nil {
		_, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProfileID: profileID, WorkDir: workDir, Command: command})
		return err
	}
	cur := sess.activePane()
	if cur == nil {
		return i18n.NewError("t_terminal_err_no_pane_to_split", "No active terminal pane to split", nil, nil)
	}
	prof := cur.Profile
	if profileID != "" {
		if found, ok := m.findTerminalProfile(profileID); ok {
			prof = found
		}
	}
	targetDir := strings.TrimSpace(workDir)
	if targetDir == "" {
		targetDir = cur.currentDir()
	}
	axis := termkit.SplitHorizontal
	newFirst := false
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "left":
		axis = termkit.SplitHorizontal
		newFirst = true
	case "right", "horizontal", "h", "":
		axis = termkit.SplitHorizontal
		newFirst = false
	case "up":
		axis = termkit.SplitVertical
		newFirst = true
	case "down", "vertical", "v":
		axis = termkit.SplitVertical
		newFirst = false
	}

	env := cur.Env
	if prof.ID != cur.Profile.ID {
		env = m.findEnvForProfile(prof, prof.Distro)
	}
	targetDir = adaptSplitWorkDirForProfile(targetDir, prof, env, firstNonEmpty(cur.Profile.Distro, cur.Env.Distro))
	newPane, err := m.createTerminalPane(sess.ID, prof, targetDir, command, env, "")
	if err != nil {
		return err
	}
	if !splitNodeInsert(sess.Root, cur.ID, newPane.ID, axis, newFirst, ratio) {
		if newPane.Term != nil {
			_ = newPane.Term.Close()
		}
		return i18n.NewError("t_terminal_err_split_layout_failed", "Failed to split terminal layout", nil, nil)
	}
	sess.ZoomedPaneID = ""
	sess.Panes[newPane.ID] = newPane
	recordPaneFocusMRU(sess, cur.ID)
	sess.ActivePaneID = newPane.ID
	recordPaneFocusMRU(sess, newPane.ID)
	sess.LastActiveAt = time.Now()
	m.syncSessionSearchToActivePane(sess)
	newPane.ViewHandle.Focus()
	return nil
}

// MoveFocusInSession 使用二维几何邻接算法在分屏树内移动焦点。
func (m *Module) MoveFocusInSession(sess *terminalSession, dir termkit.FocusDirection) bool {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return false
	}
	nextID := sess.Root.MoveFocusGeometric(sess.ActivePaneID, dir)
	if nextID == "" || nextID == sess.ActivePaneID {
		return false
	}
	recordPaneFocusMRU(sess, sess.ActivePaneID)
	sess.ActivePaneID = nextID
	recordPaneFocusMRU(sess, nextID)
	m.syncSessionSearchToActivePane(sess)
	if np := sess.Panes[nextID]; np != nil {
		np.ViewHandle.Focus()
	}
	return true
}

// FocusPreviousPaneInSession 切回同会话最近使用的上一个分屏窗格。
func (m *Module) FocusPreviousPaneInSession(sess *terminalSession) bool {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return false
	}
	targetID := ""
	for _, id := range sess.PaneFocusMRU {
		if id != sess.ActivePaneID && sess.Panes[id] != nil {
			targetID = id
			break
		}
	}
	if targetID == "" {
		targetID = sess.Root.AdjacentPane(sess.ActivePaneID, -1)
	}
	if targetID == "" || targetID == sess.ActivePaneID {
		return false
	}
	prev := sess.ActivePaneID
	sess.ActivePaneID = targetID
	recordPaneFocusMRU(sess, prev)
	recordPaneFocusMRU(sess, targetID)
	m.syncSessionSearchToActivePane(sess)
	if np := sess.Panes[targetID]; np != nil {
		np.ViewHandle.Focus()
	}
	return true
}

// SwapActivePaneWithDirection 互换当前窗格与指定方向（或下一个相邻）窗格的位置。
func (m *Module) SwapActivePaneWithDirection(sess *terminalSession, dir string) bool {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return false
	}
	curID := sess.ActivePaneID
	targetID := ""
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "left":
		targetID = sess.Root.MoveFocusGeometric(curID, termkit.FocusLeft)
	case "right":
		targetID = sess.Root.MoveFocusGeometric(curID, termkit.FocusRight)
	case "up":
		targetID = sess.Root.MoveFocusGeometric(curID, termkit.FocusUp)
	case "down":
		targetID = sess.Root.MoveFocusGeometric(curID, termkit.FocusDown)
	case "previous":
		targetID = sess.Root.AdjacentPane(curID, -1)
	default:
		targetID = sess.Root.AdjacentPane(curID, 1)
	}
	if targetID == "" || targetID == curID {
		return false
	}
	return sess.Root.SwapPane(curID, targetID)
}

// FlipActiveSplitOrientation 翻转当前窗格直接父节点的水平/垂直分屏方向。
func (m *Module) FlipActiveSplitOrientation(sess *terminalSession) bool {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return false
	}
	return sess.Root.ToggleSplitOrientation(sess.ActivePaneID)
}

// ResizeActivePane 按方向微调当前窗格分屏比例。
func (m *Module) ResizeActivePane(sess *terminalSession, dir termkit.FocusDirection, delta float32) bool {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return false
	}
	return sess.Root.ResizePane(sess.ActivePaneID, dir, delta)
}

// ToggleActivePaneZoom 切换单分屏放大占满整个会话视口或还原全部分屏。
func (m *Module) ToggleActivePaneZoom(sess *terminalSession) bool {
	if sess == nil || sess.paneCount() <= 1 {
		if sess != nil {
			sess.ZoomedPaneID = ""
		}
		return false
	}
	if sess.ZoomedPaneID == sess.ActivePaneID {
		sess.ZoomedPaneID = ""
	} else {
		sess.ZoomedPaneID = sess.ActivePaneID
	}
	return true
}

// MoveActivePaneToNewTab 将多屏会话中的当前活跃窗格零中断拆出为独立新会话标签。
func (m *Module) MoveActivePaneToNewTab(sess *terminalSession) error {
	if sess == nil || sess.paneCount() <= 1 {
		return nil
	}
	ap := sess.activePane()
	if ap == nil {
		return nil
	}
	nextRoot, removed := termkit.RemovePane(sess.Root, ap.ID)
	if !removed || nextRoot == nil {
		return nil
	}
	delete(sess.Panes, ap.ID)
	sess.Root = nextRoot
	if sess.ZoomedPaneID == ap.ID {
		sess.ZoomedPaneID = ""
	}
	if ids := sess.Root.PaneIDs(); len(ids) > 0 {
		sess.ActivePaneID = ids[0]
		m.syncSessionSearchToActivePane(sess)
	}

	now := time.Now()
	newSessID := m.nextTerminalID("ts")
	newSess := &terminalSession{
		ID:           newSessID,
		AutoTitle:    ap.displayTitle(),
		ProjectID:    sess.ProjectID,
		AgentID:      sess.AgentID,
		Profile:      ap.Profile,
		Env:          ap.Env,
		Root:         termkit.NewLeaf(ap.ID),
		Panes:        map[string]*terminalPane{ap.ID: ap},
		ActivePaneID: ap.ID,
		TabColor:     sess.TabColor,
		Activity:     "idle",
		LastOutputAt: now,
		CreatedAt:    now,
		LastActiveAt: now,
	}
	insertAt := 0
	for insertAt < len(m.ws.Sessions) && m.ws.Sessions[insertAt].Pinned {
		insertAt++
	}
	m.ws.Sessions = append(m.ws.Sessions, nil)
	copy(m.ws.Sessions[insertAt+1:], m.ws.Sessions[insertAt:])
	m.ws.Sessions[insertAt] = newSess
	m.ws.ActiveSessionID = newSess.ID
	ap.ViewHandle.Focus()
	return nil
}

// CloseOtherPanesInSession 关闭当前会话中除活跃窗格之外的全部其他分屏。
func (m *Module) CloseOtherPanesInSession(sess *terminalSession) int {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return 0
	}
	keepID := sess.ActivePaneID
	newRoot, removed := sess.Root.CloseOtherPanes(keepID)
	if len(removed) == 0 {
		return 0
	}
	for _, pid := range removed {
		if p := sess.Panes[pid]; p != nil {
			if !p.IsDebugTap {
				m.pushClosedPane(sess, p, termkit.SplitHorizontal)
			}
			m.detachDebugTapForPane(sess, p)
			if p.Term != nil {
				_ = p.Term.Close()
				p.Term = nil
			}
			if p.DebugTapPipe != nil {
				_ = p.DebugTapPipe.Close()
				p.DebugTapPipe = nil
			}
			delete(sess.Panes, pid)
		}
	}
	sess.Root = newRoot
	sess.ActivePaneID = keepID
	sess.ZoomedPaneID = ""
	m.syncSessionSearchToActivePane(sess)
	m.syncTaskbarProgress()
	return len(removed)
}

// --- 只读锁、广播输入、复制/导出、诊断与外观热控 ---

func (m *Module) ToggleActivePaneReadOnly(sess *terminalSession, pane *terminalPane) bool {
	if pane == nil && sess != nil {
		pane = sess.activePane()
	}
	if pane == nil {
		return false
	}
	pane.ReadOnly = !pane.ReadOnly
	if pane.Conn != nil {
		pane.Conn.SetReadOnly(pane.ReadOnly)
	}
	return pane.ReadOnly
}

func (m *Module) ToggleSessionBroadcast(sess *terminalSession) bool {
	if sess == nil {
		return false
	}
	m.broadcastMu.Lock()
	sess.Broadcast = !sess.Broadcast
	on := sess.Broadcast
	m.broadcastMu.Unlock()
	return on
}

func (m *Module) DuplicateActiveSession(sess *terminalSession) (*terminalSession, error) {
	if sess == nil {
		sess = m.activeTerminalSession()
	}
	if sess == nil {
		return m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{})
	}
	ap := sess.activePane()
	req := host.TerminalLaunchRequest{
		ProfileID: sess.Profile.ID,
		ProjectID: sess.ProjectID,
		AgentID:   sess.AgentID,
		Env:       sess.Env,
	}
	if ap != nil {
		req.WorkDir = ap.currentDir()
		req.Command = ap.Command
		req.ProfileID = ap.Profile.ID
		req.Env = ap.Env
	}
	dup, err := m.OpenEmbeddedTerminal(req)
	if err == nil && dup != nil {
		dup.TabColor = sess.TabColor
	}
	return dup, err
}

func (m *Module) CloseOtherTerminalSessions(keepID string) int {
	var toClose []string
	for _, s := range m.ws.Sessions {
		if s != nil && s.ID != keepID && !s.Pinned {
			toClose = append(toClose, s.ID)
		}
	}
	for _, id := range toClose {
		m.CloseTerminalSession(id)
	}
	return len(toClose)
}

func (m *Module) ClearActivePaneScrollback(pane *terminalPane) bool {
	if pane == nil || pane.Term == nil {
		return false
	}
	if pane.ScrollbarTracker != nil {
		pane.ScrollbarTracker.ObserveClear()
	}
	pane.Term.ClearScrollback()
	return true
}

func (m *Module) ExportActivePaneBuffer(pane *terminalPane) {
	if pane == nil {
		return
	}
	raw := captureLocalPaneRawText(pane)
	cleaned := termkit.TrimTerminalCopyText(raw)
	if cleaned == "" {
		m.toast(i18n.T("t_term_act_export_buf"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	defaultName := fmt.Sprintf("terminal_%s.txt", time.Now().Format("20060102_150405"))
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_term_act_export_buf"), i18n.Tf("t_term_act_export_ok", i18n.Args{"path": defaultName}), "success")
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	title := i18n.T("t_term_act_export_buf")
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defaultName,
			Filters: []mygo.FileFilter{
				{Name: "Text (*.txt)", Extensions: []string{"txt"}},
				{Name: "Log (*.log)", Extensions: []string{"log"}},
			},
		})
		if err != nil || strings.TrimSpace(path) == "" {
			return
		}
		if werr := os.WriteFile(path, []byte(cleaned), 0o644); werr != nil {
			m.updateUI(func() {
				m.toast(title, i18n.FormatError(werr), "error")
			})
			return
		}
		m.updateUI(func() {
			m.toast(title, i18n.Tf("t_term_act_export_ok", i18n.Args{"path": path}), "success")
		})
	}()
}

func (m *Module) CopyActivePaneRichText(pane *terminalPane) bool {
	if pane == nil {
		return false
	}
	var ansi string
	if pane.Term != nil {
		ansi = string(pane.Term.Snapshot())
	} else if len(pane.DemoLines) > 0 {
		ansi = strings.Join(pane.DemoLines, "\n")
	}
	if strings.TrimSpace(ansi) == "" {
		m.toast(i18n.T("t_term_act_copy_html"), i18n.T("t_terminal_copy_all_empty"), "info")
		return false
	}
	lightTh, darkTh := m.resolveTerminalThemes()
	th := termtheme.Active(lightTh, darkTh, m.effectiveDark(true))
	font := m.resolveTerminalFont()
	wrote := false
	if m.focusContext != nil && !m.disableDesktop() {
		wrote = uikit.WriteRichClipboard(m.focusContext.Clipboard(), ansi, font.Family, font.Size, colorToHex(th.Foreground), colorToHex(th.Background))
	}
	if !wrote {
		m.copyToClipboard(termkit.TrimTerminalCopyText(captureLocalPaneRawText(pane)))
	}
	m.toast(i18n.T("t_term_act_copy_html"), i18n.T("t_term_act_copy_html_ok"), "success")
	return true
}

func (m *Module) CopyActivePaneANSI(pane *terminalPane) bool {
	if pane == nil {
		return false
	}
	var raw string
	if pane.Term != nil {
		raw = string(pane.Term.Snapshot())
	} else if len(pane.DemoLines) > 0 {
		raw = strings.Join(pane.DemoLines, "\n")
	}
	if strings.TrimSpace(raw) == "" {
		m.toast(i18n.T("t_term_act_copy_ansi"), i18n.T("t_terminal_copy_all_empty"), "info")
		return false
	}
	m.copyToClipboard(raw)
	m.toast(i18n.T("t_common_copied"), i18n.T("t_term_act_copy_ansi"), "success")
	return true
}

func (m *Module) CopyLastCommandOutput(pane *terminalPane) bool {
	if pane == nil {
		return false
	}
	out := ""
	if pane.HistoryRing != nil {
		out = strings.TrimSpace(pane.HistoryRing.LastCommandOutput())
	}
	if out == "" {
		m.toast(i18n.T("t_term_act_copy_last_output"), i18n.T("t_terminal_copy_all_empty"), "info")
		return false
	}
	m.copyToClipboard(out)
	m.toast(i18n.T("t_common_copied"), i18n.T("t_term_act_copy_last_output"), "success")
	return true
}

func (m *Module) OpenActivePaneCWD(pane *terminalPane) {
	if pane == nil {
		return
	}
	dir := strings.TrimSpace(pane.currentDir())
	if dir == "" {
		return
	}
	target := dir
	if pane.Spec.IsWSL && strings.HasPrefix(dir, "/") {
		if unc := termkit.WSLUnixToUNCPath(pane.Spec.Distro, dir); unc != "" {
			target = unc
		}
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_term_act_open_cwd"), target, "info")
		return
	}
	m.runTerminalIO("open-cwd:"+target, "t_termcmd_toast_vscode_open_failed", func() error {
		return registry.OpenInExplorer(target)
	}, nil)
}

func (m *Module) DiagnoseActivePaneWithAI(pane *terminalPane) {
	if pane == nil {
		return
	}
	raw := captureLocalPaneRawText(pane)
	cleaned, _ := termkit.CleanTerminalTranscript(raw, 60, 8192)
	redacted := applog.RedactString(strings.TrimSpace(cleaned))
	if redacted == "" {
		m.toast(i18n.T("t_term_act_ai_diagnose"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	prompt := "Diagnose terminal output:\n```\n" + redacted + "\n```"
	m.copyToClipboard(prompt)
	m.toast(i18n.T("t_term_act_ai_diagnose"), i18n.T("t_common_copied"), "success")
	if m.host != nil {
		m.host.Navigate(host.ModuleChat, "arena")
	}
}

func (m *Module) CycleTerminalShader() {
	next := "retro_crt"
	switch m.cfg().Terminal.NormalizedShaderPreset() {
	case "retro_crt":
		next = "soft_glow"
	case "soft_glow":
		next = "none"
	default:
		next = "retro_crt"
	}
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.ShaderPreset = next
	})
	m.saveTerminalConfigAndNotify("terminal_appearance")
}

func (m *Module) AdjustTerminalOpacity(delta int) {
	cur := m.cfg().Terminal.EffectiveBackgroundOpacity()
	next := cur + delta
	if next < 30 {
		next = 30
	} else if next > 100 {
		next = 100
	}
	m.updateCfg(func(ac *appcfg.Config) {
		ac.Terminal.BackgroundOpacity = next
	})
	if wc, ok := host.UseService[host.WindowControlPort](m.host); ok && wc != nil {
		wc.SetWindowOpacity(float64(next) / 100.0)
	}
	m.saveTerminalConfigAndNotify("terminal_appearance")
}

func (m *Module) SetSessionTabColor(sess *terminalSession, hex string) {
	if sess == nil {
		return
	}
	if strings.TrimSpace(hex) == "" {
		sess.TabColor = ""
		return
	}
	if norm, ok := termkit.NormalizeHexColor(hex); ok {
		sess.TabColor = norm
	}
}

// --- VT 原始字节流调试分屏（Debug Tap） ---

func (m *Module) detachDebugTapForPane(sess *terminalSession, pane *terminalPane) {
	if pane == nil {
		return
	}
	if pane.IsDebugTap && pane.DebugTapTarget != "" && sess != nil {
		if target := sess.Panes[pane.DebugTapTarget]; target != nil {
			if target.Conn != nil {
				target.Conn.SetDebugTap(nil)
			}
			if target.DebugTapPaneID == pane.ID {
				target.DebugTapPaneID = ""
			}
		}
	}
	if pane.DebugTapPaneID != "" && sess != nil {
		tapID := pane.DebugTapPaneID
		pane.DebugTapPaneID = ""
		if pane.Conn != nil {
			pane.Conn.SetDebugTap(nil)
		}
		if tapPane := sess.Panes[tapID]; tapPane != nil {
			tapPane.DebugTapTarget = ""
			if tapPane.DebugTapPipe != nil {
				_ = tapPane.DebugTapPipe.Close()
				tapPane.DebugTapPipe = nil
			}
		}
	}
}

// ToggleDebugTapForActive 为当前活跃窗格开启/关闭右侧只读 VT 原始字节流调试分屏。
func (m *Module) ToggleDebugTapForActive() bool {
	sess := m.activeTerminalSession()
	if sess == nil {
		return false
	}
	ap := sess.activePane()
	if ap == nil {
		return false
	}
	if ap.IsDebugTap {
		m.CloseNativeTerminalPane(sess.ID, ap.ID)
		return true
	}
	if ap.DebugTapPaneID != "" {
		tapID := ap.DebugTapPaneID
		if ap.Conn != nil {
			ap.Conn.SetDebugTap(nil)
		}
		ap.DebugTapPaneID = ""
		if sess.Panes[tapID] != nil {
			m.CloseNativeTerminalPane(sess.ID, tapID)
		}
		return true
	}

	pipe := termkit.NewDebugTapPipe(0)
	tapPaneID := m.nextTerminalID("tp")
	tapTitle := i18n.Tf("t_term_act_debug_tap_title", i18n.Args{"title": ap.displayTitle()})
	tapPane := &terminalPane{
		ID:             tapPaneID,
		Title:          tapTitle,
		Profile:        ap.Profile,
		Running:        true,
		ReadOnly:       true,
		IsDebugTap:     true,
		DebugTapTarget: ap.ID,
		DebugTapPipe:   pipe,
		CreatedAt:      time.Now(),
	}

	if m.isDemo() || m.disableDesktop() {
		tapPane.DemoLines = []string{
			tapTitle,
			"␛[32mREADY␛[m ␍␊",
		}
	} else {
		lightTh, darkTh := m.resolveTerminalThemes()
		term, err := terminal.New(terminal.Options{
			Conn:             pipe,
			NoExitMessage:    true,
			Font:             m.resolveTerminalFont(),
			Theme:            lightTh,
			DarkTheme:        darkTh,
			Scrollback:       8 << 20,
			ScrollMultiplier: termtheme.ResolveScrollMultiplier(m.cfg().Terminal),
			Padding:          m.resolveTerminalPadding(),
			PaddingColor:     terminal.PaddingExtend,
		})
		if err != nil {
			_ = pipe.Close()
			return false
		}
		tapPane.Term = term
	}

	if !sess.Root.SplitPane(ap.ID, tapPane.ID, termkit.SplitHorizontal) {
		if tapPane.Term != nil {
			_ = tapPane.Term.Close()
		}
		_ = pipe.Close()
		return false
	}
	if ap.Conn != nil {
		ap.Conn.SetDebugTap(pipe)
	}
	ap.DebugTapPaneID = tapPane.ID
	sess.ZoomedPaneID = ""
	sess.Panes[tapPane.ID] = tapPane
	return true
}

// --- UAC 管理员提权独立终端窗口启动 ---

func (m *Module) LaunchProfileElevated(prof termkit.Profile, workDir string) {
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_term_act_run_admin"), prof.Name, "info")
		return
	}
	spec := termkit.ElevatedLaunchSpec{
		ProfileID: prof.ID,
		Program:   prof.Program,
		Args:      append([]string(nil), prof.Args...),
		WorkDir:   firstNonEmpty(workDir, prof.StartingDir),
		Title:     i18n.Tf("t_term_elevated_win_title", i18n.Args{"title": prof.Name}),
	}
	go func() {
		err := termkit.LaunchElevatedTerminal("", spec)
		if err == nil || errors.Is(err, termkit.ErrElevationCancelled) {
			return
		}
		m.updateUI(func() {
			m.toast(i18n.T("t_term_act_run_admin"), i18n.FormatError(err), "error")
		})
	}()
}

// --- Windows 任务栏进度聚合与 Jump List 同步 ---

func (m *Module) syncTaskbarProgress() {
	if m.host == nil || m.disableDesktop() || m.isDemo() {
		return
	}
	wc, ok := host.UseService[host.WindowControlPort](m.host)
	if !ok || wc == nil {
		return
	}
	var reports []termkit.ProgressReport
	for _, s := range m.allManagedTerminalSessions() {
		if s == nil {
			continue
		}
		for _, p := range s.Panes {
			if p != nil && p.Running && !p.Exited && !p.IsDebugTap {
				reports = append(reports, p.Progress)
			}
		}
	}
	agg := termkit.AggregateTaskbarProgress(reports)
	wc.SetTaskbarProgress(int(agg.State), agg.Percent)
}

func (m *Module) syncTerminalJumpList() {
	if m.host == nil || m.disableDesktop() || m.isDemo() || len(m.ws.Profiles) == 0 {
		return
	}
	wc, ok := host.UseService[host.WindowControlPort](m.host)
	if !ok || wc == nil {
		return
	}
	limit := len(m.ws.Profiles)
	if limit > 8 {
		limit = 8
	}
	items := make([]host.JumpListTaskItem, 0, limit)
	for i := 0; i < limit; i++ {
		pr := m.ws.Profiles[i]
		name := strings.TrimSpace(pr.Name)
		if name == "" {
			continue
		}
		escaped := strings.ReplaceAll(name, `"`, `\"`)
		items = append(items, host.JumpListTaskItem{
			Title:       name,
			Description: firstNonEmpty(pr.Program, name),
			Args:        fmt.Sprintf(`--terminal-cmd "new-tab -p \"%s\""`, escaped),
		})
	}
	if len(items) == 0 {
		return
	}
	go func(tasks []host.JumpListTaskItem) {
		_ = wc.UpdateJumpList(tasks)
	}(items)
}

// --- host.TerminalCommandDispatchPort 跨模块复合命令执行端口实现 ---

func (m *Module) resolveProfileByHint(hint string) (termkit.Profile, bool) {
	q := strings.TrimSpace(hint)
	if q == "" {
		return termkit.Profile{}, false
	}
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	for _, p := range m.ws.Profiles {
		if strings.EqualFold(p.ID, q) || strings.EqualFold(p.WTGuid, q) || strings.EqualFold(p.Name, q) || strings.EqualFold(p.WTName, q) {
			return p, true
		}
	}
	low := strings.ToLower(q)
	for _, p := range m.ws.Profiles {
		if strings.Contains(strings.ToLower(p.Name), low) {
			return p, true
		}
	}
	return termkit.Profile{}, false
}

// ValidateTerminalCommandLine 实时校验 WT 风格复合终端命令行并返回紧凑预览摘要。
func (m *Module) ValidateTerminalCommandLine(raw string) (string, error) {
	tokens := termkit.SplitTerminalChainString(raw)
	if len(tokens) == 0 {
		return "", nil
	}
	cmds, err := termkit.ParseTerminalChain(tokens)
	if err != nil {
		return "", err
	}
	return termkit.FormatChainSummary(cmds), nil
}

// DispatchTerminalCommandLine 解析并按序执行 WT 风格串联复合命令行（new-tab / split-pane / focus-tab / move-focus / swap-pane / move-pane / quake）。
func (m *Module) DispatchTerminalCommandLine(raw string) error {
	tokens := termkit.SplitTerminalChainString(raw)
	if len(tokens) == 0 {
		return nil
	}
	cmds, err := termkit.ParseTerminalChain(tokens)
	if err != nil {
		return err
	}
	for _, cmd := range cmds {
		if err := m.executeTerminalChainCommand(cmd); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) executeTerminalChainCommand(cmd termkit.ChainCommand) error {
	profID := ""
	var matchedProf termkit.Profile
	if cmd.Profile != "" {
		if p, ok := m.resolveProfileByHint(cmd.Profile); ok {
			profID = p.ID
			matchedProf = p
		}
	}
	cmdLine := strings.Join(cmd.Command, " ")

	switch cmd.Kind {
	case termkit.ChainActionNewTab:
		if cmd.Elevate {
			if matchedProf.ID == "" {
				matchedProf = m.defaultTerminalProfile()
			}
			m.LaunchProfileElevated(matchedProf, cmd.Dir)
			return nil
		}
		var reqEnv envscan.Environment
		if profID == "" {
			if d := strings.TrimSpace(cmd.Dir); d != "" {
				if envscan.IsWSLPath(d) || strings.HasPrefix(d, "/") {
					distro := ""
					if dd, _, ok := envscan.ToWSLUnixPath(d); ok {
						distro = dd
					}
					reqEnv = envscan.Environment{Kind: envscan.KindWSL, Distro: distro}
				} else if len(d) >= 2 && ((d[0] >= 'a' && d[0] <= 'z') || (d[0] >= 'A' && d[0] <= 'Z')) && d[1] == ':' {
					reqEnv = envscan.Environment{Kind: envscan.KindWindows}
				}
			}
		}
		sess, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
			ProfileID: profID,
			WorkDir:   cmd.Dir,
			Title:     cmd.Title,
			Command:   cmdLine,
			Env:       reqEnv,
		})
		if err != nil {
			return err
		}
		if sess != nil && cmd.TabColor != "" {
			m.SetSessionTabColor(sess, cmd.TabColor)
		}
		return nil

	case termkit.ChainActionSplitPane:
		if cmd.Elevate {
			if matchedProf.ID == "" {
				matchedProf = m.defaultTerminalProfile()
			}
			m.LaunchProfileElevated(matchedProf, cmd.Dir)
			return nil
		}
		sess := m.activeTerminalSession()
		if cmd.Duplicate && sess != nil {
			if ap := sess.activePane(); ap != nil {
				if profID == "" {
					profID = ap.Profile.ID
				}
				if cmd.Dir == "" {
					cmd.Dir = ap.currentDir()
				}
			}
		}
		dir := "right"
		if cmd.SplitDir == "vertical" {
			dir = "down"
		} else if cmd.SplitDir == "horizontal" {
			dir = "right"
		}
		var ratio float32
		if cmd.SplitSize > 0 {
			ratio = (1.0 - cmd.SplitSize) * 100.0
		}
		return m.SplitSessionPaneDirected(sess, dir, profID, cmd.Dir, cmdLine, ratio)

	case termkit.ChainActionFocusTab:
		if len(m.ws.Sessions) == 0 {
			return nil
		}
		if cmd.TargetIdx >= 0 && cmd.TargetIdx < len(m.ws.Sessions) {
			m.SelectTerminalSession(m.ws.Sessions[cmd.TargetIdx].ID)
			return nil
		}
		curIdx := 0
		for i, s := range m.ws.Sessions {
			if s.ID == m.ws.ActiveSessionID {
				curIdx = i
				break
			}
		}
		switch strings.ToLower(cmd.FocusDir) {
		case "previous", "prev":
			next := (curIdx - 1 + len(m.ws.Sessions)) % len(m.ws.Sessions)
			m.SelectTerminalSession(m.ws.Sessions[next].ID)
		default:
			next := (curIdx + 1) % len(m.ws.Sessions)
			m.SelectTerminalSession(m.ws.Sessions[next].ID)
		}
		return nil

	case termkit.ChainActionMoveFocus:
		sess := m.activeTerminalSession()
		switch strings.ToLower(cmd.FocusDir) {
		case "left":
			m.MoveFocusInSession(sess, termkit.FocusLeft)
		case "right":
			m.MoveFocusInSession(sess, termkit.FocusRight)
		case "up":
			m.MoveFocusInSession(sess, termkit.FocusUp)
		case "down":
			m.MoveFocusInSession(sess, termkit.FocusDown)
		case "previous", "prev":
			m.FocusPreviousPaneInSession(sess)
		}
		return nil

	case termkit.ChainActionSwapPane:
		m.SwapActivePaneWithDirection(m.activeTerminalSession(), cmd.FocusDir)
		return nil

	case termkit.ChainActionMovePane:
		return m.MoveActivePaneToNewTab(m.activeTerminalSession())

	case termkit.ChainActionQuake:
		if cmd.Elevate {
			if matchedProf.ID == "" {
				matchedProf = m.defaultTerminalProfile()
			}
			m.LaunchProfileElevated(matchedProf, cmd.Dir)
			return nil
		}
		m.ToggleQuakeTerminal()
		return nil
	}
	return nil
}

// PasteIntoActiveTerminal 实现 host.TerminalCommandDispatchPort。
func (m *Module) PasteIntoActiveTerminal(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	return m.PasteToActive(text) == nil
}

// RunInNewTerminal 实现 host.TerminalCommandDispatchPort。
func (m *Module) RunInNewTerminal(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	_, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Command: command})
	return err == nil
}

// ActiveTerminalCWD 实现 host.TerminalCommandDispatchPort。
func (m *Module) ActiveTerminalCWD() string {
	sess := m.activeTerminalSession()
	if sess == nil {
		return ""
	}
	ap := sess.activePane()
	if ap == nil {
		return ""
	}
	return ap.currentDir()
}
