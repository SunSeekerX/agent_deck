package ui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	maxClosedTabHistory   = 30
	mruCycleSessionWindow = 1800 * time.Millisecond
	maxCompareFileBytes   = 4 << 20
)

// editorTabDrag is the drag payload for reordering editor tabs.
type editorTabDrag struct {
	Path string
}

// compareDiffModalState hosts arbitrary two-file or file-vs-clipboard diff comparisons.
type compareDiffModalState struct {
	Open       bool
	LeftTitle  string
	RightTitle string
	LeftPath   string
	RightPath  string
	Split      bool
	Wrap       bool
	ErrMsg     string
	OldBuf     *editor.Buffer
	NewBuf     *editor.Buffer
	Diff       *editor.DiffState
}

// =============================================================================
// 1. Tab Pinning, Preview Tabs, Reorder, MRU Cycling, Reopen Closed Tabs
// =============================================================================

func (m *Module) isTabPinnedInConfig(p string) bool {
	for _, pinned := range m.codeWS.Data.PinnedFiles {
		if equalPath(pinned, p) {
			return true
		}
	}
	return false
}

func (m *Module) syncPinnedFilesToConfig() {
	var pinned []string
	for _, t := range m.codeWS.Tabs {
		if t != nil && t.Pinned {
			pinned = append(pinned, t.Path)
		}
	}
	m.codeWS.Data.PinnedFiles = pinned
}

func (m *Module) sortPinnedTabsFirst() {
	if len(m.codeWS.Tabs) <= 1 {
		return
	}
	pinned := make([]*codeEditorTab, 0, len(m.codeWS.Tabs))
	rest := make([]*codeEditorTab, 0, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		if t == nil {
			continue
		}
		if t.Pinned {
			pinned = append(pinned, t)
		} else {
			rest = append(rest, t)
		}
	}
	m.codeWS.Tabs = append(pinned, rest...)
}

// TogglePinCodeTab pins or unpins a code tab, keeping pinned tabs grouped at the start.
func (m *Module) TogglePinCodeTab(tabPath string) {
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, tabPath) {
			t.Pinned = !t.Pinned
			if t.Pinned {
				t.Preview = false
			}
			m.sortPinnedTabsFirst()
			m.syncPinnedFilesToConfig()
			m.saveCodeWorkspaceAsync()
			m.bumpEditorTabChange()
			return
		}
	}
}

// PromotePreviewCodeTab converts a transient italic preview tab into a permanent tab.
func (m *Module) PromotePreviewCodeTab(tabPath string) {
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, tabPath) && t.Preview {
			t.Preview = false
			m.bumpEditorTabChange()
			return
		}
	}
}

// ReorderCodeTab moves srcPath before or after targetPath while respecting the pinned boundary.
func (m *Module) ReorderCodeTab(srcPath, targetPath string, insertAfter bool) {
	if equalPath(srcPath, targetPath) || len(m.codeWS.Tabs) <= 1 {
		return
	}
	srcIdx, dstIdx := -1, -1
	for i, t := range m.codeWS.Tabs {
		if t == nil {
			continue
		}
		if equalPath(t.Path, srcPath) {
			srcIdx = i
		}
		if equalPath(t.Path, targetPath) {
			dstIdx = i
		}
	}
	if srcIdx < 0 || dstIdx < 0 || srcIdx == dstIdx {
		return
	}
	srcTab := m.codeWS.Tabs[srcIdx]
	dstTab := m.codeWS.Tabs[dstIdx]
	if srcTab.Pinned != dstTab.Pinned {
		return
	}
	tabs := append([]*codeEditorTab(nil), m.codeWS.Tabs[:srcIdx]...)
	tabs = append(tabs, m.codeWS.Tabs[srcIdx+1:]...)
	if srcIdx < dstIdx {
		dstIdx--
	}
	if insertAfter {
		dstIdx++
	}
	if dstIdx < 0 {
		dstIdx = 0
	}
	if dstIdx > len(tabs) {
		dstIdx = len(tabs)
	}
	out := make([]*codeEditorTab, 0, len(tabs)+1)
	out = append(out, tabs[:dstIdx]...)
	out = append(out, srcTab)
	out = append(out, tabs[dstIdx:]...)
	m.codeWS.Tabs = out
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
}

func (m *Module) touchTabMRU(tabPath string) {
	p := cleanWorkspacePath(tabPath)
	if p == "" {
		return
	}
	m.codeWS.mruCycleOrder = nil
	m.codeWS.mruCycleIdx = 0
	m.codeWS.mruCycleAt = time.Time{}
	filtered := make([]string, 0, len(m.codeWS.tabMRU)+1)
	filtered = append(filtered, p)
	for _, old := range m.codeWS.tabMRU {
		if !equalPath(old, p) {
			filtered = append(filtered, old)
		}
	}
	if len(filtered) > 64 {
		filtered = filtered[:64]
	}
	m.codeWS.tabMRU = filtered
}

func (m *Module) commitActiveMRUCycle() {
	if len(m.codeWS.mruCycleOrder) == 0 {
		return
	}
	active := m.codeWS.ActiveTabPath
	m.codeWS.mruCycleOrder = nil
	m.codeWS.mruCycleIdx = 0
	m.codeWS.mruCycleAt = time.Time{}
	if strings.TrimSpace(active) != "" {
		m.touchTabMRU(active)
	}
}

func (m *Module) pushClosedTabHistory(tabPath string) {
	p := strings.TrimSpace(tabPath)
	if p == "" {
		return
	}
	hist := make([]string, 0, len(m.codeWS.closedTabHistory)+1)
	for _, old := range m.codeWS.closedTabHistory {
		if !equalPath(old, p) {
			hist = append(hist, old)
		}
	}
	hist = append(hist, p)
	if len(hist) > maxClosedTabHistory {
		hist = hist[len(hist)-maxClosedTabHistory:]
	}
	m.codeWS.closedTabHistory = hist
}

// ReopenLastClosedCodeTab reopens the most recently closed file tab (Ctrl+Shift+T).
func (m *Module) ReopenLastClosedCodeTab() bool {
	for len(m.codeWS.closedTabHistory) > 0 {
		last := m.codeWS.closedTabHistory[len(m.codeWS.closedTabHistory)-1]
		m.codeWS.closedTabHistory = m.codeWS.closedTabHistory[:len(m.codeWS.closedTabHistory)-1]
		if strings.TrimSpace(last) == "" {
			continue
		}
		if !m.isDemo() && !codews.IsRemoteSSHURI(last) {
			if _, err := os.Stat(last); err != nil {
				continue
			}
		}
		m.openWorkspaceFile(last)
		m.PromotePreviewCodeTab(last)
		m.bumpEditorTabChange()
		m.trackFeature(telemetry.CategoryShortcut, "workspace.tab.reopen", "workspace", nil)
		return true
	}
	return false
}

// EndCodeTabMRUCycle commits any active Ctrl+Tab MRU cycle session immediately.
func (m *Module) EndCodeTabMRUCycle() {
	m.commitActiveMRUCycle()
}

// CycleCodeTabMRU switches active tab using a stable Most Recently Used cycle snapshot
// so consecutive Ctrl+Tab / Ctrl+Shift+Tab presses while Ctrl is held traverse all 3+ open tabs (A -> B -> C -> ...),
// while releasing Ctrl ends the cycle so two independent Ctrl+Tab presses toggle between the two most recent tabs (A -> B -> A).
func (m *Module) CycleCodeTabMRU(delta int) {
	if len(m.codeWS.Tabs) <= 1 {
		return
	}
	openByKey := make(map[string]*codeEditorTab, len(m.codeWS.Tabs))
	for _, t := range m.codeWS.Tabs {
		if t != nil {
			openByKey[canonicalTabPathKey(t.Path)] = t
		}
	}
	if len(openByKey) <= 1 {
		return
	}

	// Continue an active cycle session while Ctrl remains held (or within fallback window when headless).
	continuing := false
	withinWindow := !m.codeWS.mruCycleAt.IsZero() && time.Since(m.codeWS.mruCycleAt) <= mruCycleSessionWindow
	if m.focusContext != nil {
		if ui.Untrack(func() ui.Modifiers { return m.focusContext.Modifiers() })&ui.Ctrl != 0 {
			withinWindow = true
		}
	}
	if len(m.codeWS.mruCycleOrder) > 1 &&
		withinWindow &&
		m.codeWS.mruCycleIdx >= 0 && m.codeWS.mruCycleIdx < len(m.codeWS.mruCycleOrder) &&
		equalPath(m.codeWS.mruCycleOrder[m.codeWS.mruCycleIdx], m.codeWS.ActiveTabPath) {
		validAll := len(m.codeWS.mruCycleOrder) == len(openByKey)
		if validAll {
			for _, p := range m.codeWS.mruCycleOrder {
				if _, ok := openByKey[canonicalTabPathKey(p)]; !ok {
					validAll = false
					break
				}
			}
		}
		continuing = validAll
	}

	if !continuing {
		// Commit any previously landed MRU cycle tab before starting a fresh snapshot.
		if len(m.codeWS.mruCycleOrder) > 0 {
			m.commitActiveMRUCycle()
		}
		ordered := make([]string, 0, len(openByKey))
		seen := make(map[string]bool, len(openByKey))
		for _, p := range m.codeWS.tabMRU {
			k := canonicalTabPathKey(p)
			if t, ok := openByKey[k]; ok && !seen[k] {
				ordered = append(ordered, t.Path)
				seen[k] = true
			}
		}
		for _, t := range m.codeWS.Tabs {
			if t == nil {
				continue
			}
			k := canonicalTabPathKey(t.Path)
			if !seen[k] {
				ordered = append(ordered, t.Path)
				seen[k] = true
			}
		}
		if len(ordered) <= 1 {
			return
		}
		curIdx := 0
		for i, p := range ordered {
			if equalPath(p, m.codeWS.ActiveTabPath) {
				curIdx = i
				break
			}
		}
		m.codeWS.mruCycleOrder = ordered
		m.codeWS.mruCycleIdx = curIdx
	}

	n := len(m.codeWS.mruCycleOrder)
	nextIdx := (m.codeWS.mruCycleIdx + delta%n + n) % n
	m.codeWS.mruCycleIdx = nextIdx
	m.codeWS.mruCycleAt = time.Now()

	targetPath := m.codeWS.mruCycleOrder[nextIdx]
	prevTab := m.activeCodeTab()
	if prevTab != nil && !equalPath(prevTab.Path, targetPath) {
		m.maybeAutoSaveTabOnFocusLoss(prevTab)
		m.recordCurrentCursorForNav()
	}
	m.codeWS.FocusedSplitPane = 0
	m.codeWS.ActiveTabPath = targetPath
	m.maybeAutoRevealInSidebarTree(targetPath)
	m.bumpEditorTabChange()
}

// StepCodeTabLinear moves active tab left (-1) or right (+1) in visual tab bar order (Ctrl+PageUp/Down).
func (m *Module) StepCodeTabLinear(delta int) {
	n := len(m.codeWS.Tabs)
	if n <= 1 {
		return
	}
	curIdx := 0
	for i, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, m.codeWS.ActiveTabPath) {
			curIdx = i
			break
		}
	}
	nextIdx := (curIdx + delta%n + n) % n
	if m.codeWS.Tabs[nextIdx] != nil {
		m.activateCodeTab(m.codeWS.Tabs[nextIdx].Path)
	}
}

func (m *Module) activateCodeTab(tabPath string) {
	if strings.TrimSpace(tabPath) == "" {
		return
	}
	m.codeWS.FocusedSplitPane = 0
	prevTab := m.activeCodeTab()
	if prevTab != nil && !equalPath(prevTab.Path, tabPath) {
		m.maybeAutoSaveTabOnFocusLoss(prevTab)
		m.recordCurrentCursorForNav()
	}
	m.codeWS.ActiveTabPath = tabPath
	m.touchTabMRU(tabPath)
	m.maybeAutoRevealInSidebarTree(tabPath)
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
}

// openWorkspaceFilePreview opens absPath as a reusable preview tab (italic) when preview tabs are enabled.
func (m *Module) openWorkspaceFilePreview(absPath string) {
	clean := cleanWorkspacePath(absPath)
	if clean == "" || clean == "." {
		return
	}
	// If already open, just activate it.
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, clean) {
			m.ensureCodeEditorVisible()
			m.activateCodeTab(t.Path)
			return
		}
	}
	if m.codeWS.Data.DisablePreviewTabs {
		m.openWorkspaceFile(clean)
		return
	}
	// Replace an existing clean, unpinned preview tab if one exists.
	for i, t := range m.codeWS.Tabs {
		if t != nil && t.Preview && !t.Pinned && !t.modified() {
			m.codeWS.Tabs = append(m.codeWS.Tabs[:i], m.codeWS.Tabs[i+1:]...)
			m.teardownRemovedCodeTab(t)
			break
		}
	}
	m.openWorkspaceFile(clean)
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, clean) && !t.Pinned && !t.modified() {
			t.Preview = true
			break
		}
	}
	m.bumpEditorTabChange()
}

// CloseActiveCodeTab closes the active code tab with unsaved confirmation (Ctrl+W).
func (m *Module) CloseActiveCodeTab() {
	if tab := m.activeCodeTab(); tab != nil {
		m.closeCodeTab(tab.Path)
	}
}

// closeCodeTabsToRight closes all unpinned tabs positioned to the right of anchorPath.
func (m *Module) closeCodeTabsToRight(anchorPath string) {
	anchorIdx := -1
	for i, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, anchorPath) {
			anchorIdx = i
			break
		}
	}
	if anchorIdx < 0 || anchorIdx+1 >= len(m.codeWS.Tabs) {
		return
	}
	var dirtyNames []string
	for _, t := range m.codeWS.Tabs[anchorIdx+1:] {
		if t != nil && !t.Pinned && t.modified() {
			dirtyNames = append(dirtyNames, t.Name)
		}
	}
	doClose := func() {
		kept := make([]*codeEditorTab, 0, len(m.codeWS.Tabs))
		activeGone := false
		for i, t := range m.codeWS.Tabs {
			if t == nil {
				continue
			}
			if i > anchorIdx && !t.Pinned {
				m.teardownRemovedCodeTab(t)
				m.pushClosedTabHistory(t.Path)
				if equalPath(t.Path, m.codeWS.ActiveTabPath) {
					activeGone = true
				}
				continue
			}
			kept = append(kept, t)
		}
		m.codeWS.Tabs = kept
		if activeGone {
			m.codeWS.ActiveTabPath = anchorPath
		}
		if m.codeWS.Data.SecondaryFilePath != "" && m.findWorkspaceCodeTab(m.codeWS.Data.SecondaryFilePath) == nil {
			m.codeWS.Data.SecondaryFilePath = ""
		}
		m.syncTickNeedFlags()
		m.saveCodeWorkspaceAsync()
		m.bumpEditorTabChange()
	}
	if len(dirtyNames) > 0 {
		m.confirm(host.ConfirmSpec{
			Title:        i18n.T("t_codews_dirty_close_title"),
			Message:      i18n.Tf("t_codews_dirty_close_multi_msg", i18n.Args{"count": len(dirtyNames), "files": strings.Join(dirtyNames, ", ")}),
			ConfirmLabel: i18n.T("t_codews_dirty_discard_close"),
			Danger:       true,
			OnConfirm:    doClose,
		})
		return
	}
	doClose()
}

// closeSavedCodeTabs closes all unpinned tabs that have no unsaved modifications.
func (m *Module) closeSavedCodeTabs() {
	kept := make([]*codeEditorTab, 0, len(m.codeWS.Tabs))
	activeStillOpen := false
	closedAny := false
	for _, t := range m.codeWS.Tabs {
		if t == nil {
			continue
		}
		if t.Pinned || t.modified() {
			kept = append(kept, t)
			if equalPath(t.Path, m.codeWS.ActiveTabPath) {
				activeStillOpen = true
			}
		} else {
			m.teardownRemovedCodeTab(t)
			m.pushClosedTabHistory(t.Path)
			closedAny = true
		}
	}
	if !closedAny {
		return
	}
	m.codeWS.Tabs = kept
	if !activeStillOpen {
		if len(kept) > 0 {
			m.codeWS.ActiveTabPath = kept[0].Path
		} else {
			m.codeWS.ActiveTabPath = ""
		}
	}
	if m.codeWS.Data.SecondaryFilePath != "" && m.findWorkspaceCodeTab(m.codeWS.Data.SecondaryFilePath) == nil {
		m.codeWS.Data.SecondaryFilePath = ""
	}
	m.syncTickNeedFlags()
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
}

// =============================================================================
// 2. Split Editor (Ctrl+\ : Horizontal / Vertical Dual-Pane Editing)
// =============================================================================

func (m *Module) isSplitEditorActive() bool {
	mode := m.codeWS.Data.SplitEditorMode
	return mode == "horizontal" || mode == "vertical"
}

func (m *Module) secondarySplitTab() *codeEditorTab {
	if !m.isSplitEditorActive() || len(m.codeWS.Tabs) == 0 {
		return nil
	}
	if secPath := cleanWorkspacePath(m.codeWS.Data.SecondaryFilePath); secPath != "" {
		for _, t := range m.codeWS.Tabs {
			if t != nil && equalPath(t.Path, secPath) {
				return t
			}
		}
	}
	// Fallback: second most recently used tab, or active tab itself (dual-view of same file).
	active := m.activeCodeTab()
	for _, p := range m.codeWS.tabMRU {
		if active != nil && equalPath(p, active.Path) {
			continue
		}
		for _, t := range m.codeWS.Tabs {
			if t != nil && equalPath(t.Path, p) {
				m.codeWS.Data.SecondaryFilePath = t.Path
				return t
			}
		}
	}
	for _, t := range m.codeWS.Tabs {
		if t != nil && (active == nil || !equalPath(t.Path, active.Path)) {
			m.codeWS.Data.SecondaryFilePath = t.Path
			return t
		}
	}
	if active != nil {
		m.codeWS.Data.SecondaryFilePath = active.Path
	}
	return active
}

func (m *Module) ensureTabSecondaryState(tab *codeEditorTab) *editor.State {
	if tab == nil || tab.EditBuf == nil {
		return nil
	}
	if tab.SecondaryState != nil && tab.SecondaryState.Buffer == tab.EditBuf {
		tab.SecondaryState.SoftWrap = tab.SoftWrap
		if tab.State != nil {
			tab.SecondaryState.DiffBase = tab.State.DiffBase
			tab.SecondaryState.Indent = tab.State.Indent
			tab.SecondaryState.TabSize = tab.State.TabSize
		}
		m.applyEditorViewOptionsToState(tab, tab.SecondaryState)
		return tab.SecondaryState
	}
	st := &editor.State{
		Buffer:   tab.EditBuf,
		SoftWrap: tab.SoftWrap,
	}
	if tab.State != nil {
		st.DiffBase = tab.State.DiffBase
		st.Indent = tab.State.Indent
		st.TabSize = tab.State.TabSize
	}
	tab.SecondaryState = st
	m.configureCodeEditorState(tab, st, true)
	return st
}

// focusedCodeTab returns the editor tab currently focused by the user,
// honoring the secondary split pane when split editing is active and focused.
func (m *Module) focusedCodeTab() *codeEditorTab {
	tab, _ := m.focusedCodeTabWithPane()
	return tab
}

func (m *Module) focusedCodeTabWithPane() (tab *codeEditorTab, isSecondary bool) {
	if m.isSplitEditorActive() {
		if sec := m.secondarySplitTab(); sec != nil {
			if sec.SecondaryEditorHandle.Valid() && sec.SecondaryEditorHandle.Focused() {
				return sec, true
			}
			if m.codeWS.FocusedSplitPane == 1 {
				primary := m.activeCodeTab()
				if primary == nil || !primary.EditorHandle.Valid() || !primary.EditorHandle.Focused() {
					return sec, true
				}
			}
		}
	}
	return m.activeCodeTab(), false
}

// ToggleSplitEditor toggles dual-pane side-by-side split editor (Ctrl+\).
func (m *Module) ToggleSplitEditor() {
	if m.isSplitEditorActive() {
		m.codeWS.Data.SplitEditorMode = ""
		m.codeWS.FocusedSplitPane = 0
	} else {
		m.codeWS.Data.SplitEditorMode = "horizontal"
		if m.codeWS.Data.SplitEditorPercent < 15 || m.codeWS.Data.SplitEditorPercent > 85 {
			m.codeWS.Data.SplitEditorPercent = 50
		}
		_ = m.secondarySplitTab()
	}
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.editor.split_toggle", "workspace", nil)
}

// SetSplitEditorMode sets split editor mode: "", "horizontal", or "vertical".
func (m *Module) SetSplitEditorMode(mode string) {
	if mode != "horizontal" && mode != "vertical" {
		mode = ""
	}
	m.codeWS.Data.SplitEditorMode = mode
	if mode == "" {
		m.codeWS.FocusedSplitPane = 0
	} else {
		if m.codeWS.Data.SplitEditorPercent < 15 || m.codeWS.Data.SplitEditorPercent > 85 {
			m.codeWS.Data.SplitEditorPercent = 50
		}
		_ = m.secondarySplitTab()
	}
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

// EnsureSplitEditor ensures split editor is active in mode ("horizontal" for :vs, "vertical" for :sp)
// without closing an already open split.
func (m *Module) EnsureSplitEditor(mode string) {
	if mode != "vertical" {
		mode = "horizontal"
	}
	m.SetSplitEditorMode(mode)
}

// OpenFileInSecondarySplit opens tabPath in the secondary split pane, enabling horizontal split if closed.
func (m *Module) OpenFileInSecondarySplit(tabPath string) {
	clean := cleanWorkspacePath(tabPath)
	if clean == "" {
		return
	}
	// Ensure tab is loaded without necessarily clobbering primary active tab if primary already exists.
	prevActive := m.codeWS.ActiveTabPath
	found := false
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, clean) {
			found = true
			break
		}
	}
	if !found {
		m.openWorkspaceFileInternal(clean, prevActive == "")
	}
	if prevActive != "" {
		m.codeWS.ActiveTabPath = prevActive
	}
	if !m.isSplitEditorActive() {
		m.codeWS.Data.SplitEditorMode = "horizontal"
		if m.codeWS.Data.SplitEditorPercent < 15 || m.codeWS.Data.SplitEditorPercent > 85 {
			m.codeWS.Data.SplitEditorPercent = 50
		}
	}
	m.codeWS.Data.SecondaryFilePath = clean
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) renderSecondarySplitEditorPane(p uikit.Palette) {
	secDragOver := ui.NewSignal(false)
	pane := ui.Column().Key("cws-ed-split-sec").Style(
		style.Position(style.Relative),
		style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0),
		style.Background(p.Canvas),
	)
	pane.OnFileDragOver(func(over bool) {
		secDragOver.Set(over)
	})
	pane.OnFileDrop(func(files []string) {
		secDragOver.Set(false)
		uikit.Action(func() {
			m.HandleEditorDroppedPaths(files, true)
		})()
	})
	pane.OnDragOver(func(src treeEntryDrag, over bool) {
		secDragOver.Set(over && !src.IsDir)
	})
	pane.OnDrop(func(src treeEntryDrag, _ ui.Point) {
		secDragOver.Set(false)
		if !src.IsDir && strings.TrimSpace(src.Path) != "" {
			uikit.Action(func() {
				m.OpenFileInSecondarySplit(src.Path)
				m.PromotePreviewCodeTab(src.Path)
			})()
		}
	})
	pane.OnDragOver(func(src editorTabDrag, over bool) {
		secDragOver.Set(over && strings.TrimSpace(src.Path) != "")
	})
	pane.OnDrop(func(src editorTabDrag, _ ui.Point) {
		secDragOver.Set(false)
		if strings.TrimSpace(src.Path) != "" {
			uikit.Action(func() {
				m.OpenFileInSecondarySplit(src.Path)
			})()
		}
	})
	pane.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			m.codeWS.FocusedSplitPane = 1
		}
	})
	pane.Children(func() {
		type secSplitPaneKey struct {
			body     codeEditorBodyKey
			bufPtr   *editor.Buffer
			modified bool
			tabCnt   int
			mode     string
		}
		ui.DynamicOn(func() secSplitPaneKey {
			m.editorRev.Track()
			sec := m.secondarySplitTab()
			var bp *editor.Buffer
			mod := false
			if sec != nil {
				bp = sec.EditBuf
				mod = sec.modified()
			}
			return secSplitPaneKey{
				body:     buildCodeEditorBodyKey(sec),
				bufPtr:   bp,
				modified: mod,
				tabCnt:   len(m.codeWS.Tabs),
				mode:     m.codeWS.Data.SplitEditorMode,
			}
		}, func(sk secSplitPaneKey) {
			sec := m.secondarySplitTab()
			if sec == nil {
				return
			}
			secCopy := sec
			// Compact header for secondary pane: file picker + independent dirty Save + orient toggle + close split
			ui.Row().Unselectable().Style(
				style.Height(33), style.NoShrink(true), style.Padding(0, 10), style.Gap(6),
				style.Align(style.Center), style.Background(p.SurfaceSub),
				style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				pickBtn := ui.ButtonBase().Key("cws-split-sec-pick").Style(
					style.Height(24), style.Padding(0, 8), style.Radius(6),
					style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
					style.Hover(style.Background(p.CardHover)), style.Align(style.Center), style.Gap(5),
					style.Cursor(style.CursorPointer), style.MaxWidth(280),
				).Label(sec.Name)
				pickBtn.Children(func() {
					m.renderFileIcon(p, sec.Name, 12.5)
					ui.Text(sec.Name).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), style.TextColor(p.TextMuted), style.NoShrink(true))
				})
				pickBtn.Menu(func(menu *ui.Menu) {
					menu.MaxWidth(320)
					for _, t := range m.codeWS.Tabs {
						if t == nil {
							continue
						}
						tCopy := t
						menu.Item(tCopy.Name).Icon(uikit.MenuIconForSVG(uikit.IconFile)).Checked(equalPath(tCopy.Path, sec.Path)).OnClick(uikit.Action(func() {
							m.codeWS.Data.SecondaryFilePath = tCopy.Path
							m.saveCodeWorkspaceAsync()
							m.editorRev.Bump()
						}))
					}
				})

				if sec.State != nil && !sec.TruncatedPreview && sk.modified {
					uikit.RenderPrimaryAction(p, "cws-split-sec-save", uikit.IconCheck, i18n.T("t_codews_btn_save_file"), func() {
						m.saveCodeTab(secCopy, false)
					})
				}

				ui.Spacer()
				nextMode := "vertical"
				orientLbl := i18n.T("t_codews_split_vertical")
				if sk.mode == "vertical" {
					nextMode = "horizontal"
					orientLbl = i18n.T("t_codews_split_horizontal")
				}
				uikit.RenderPillButton(p, "cws-split-orient", uikit.IconLayers, orientLbl, false, func() {
					m.SetSplitEditorMode(nextMode)
				})
				uikit.RenderPillButton(p, "cws-split-close", uikit.IconClose, i18n.T("t_codews_split_close"), false, func() {
					m.SetSplitEditorMode("")
				})
			})

			switch {
			case sk.body.loading:
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.Padding(20)).Children(func() {
					ui.Text(i18n.T("t_common_loading")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
				})
				return
			case sk.body.loadErr != "":
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.Padding(20)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(24, 24), style.TextColor(p.Danger))
					ui.Text(sk.body.loadErr).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
				})
				return
			case sk.body.tooLarge:
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(10), style.Padding(20)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(24, 24), style.TextColor(p.Warning))
					ui.Text(i18n.Tf("t_codews_file_too_large", i18n.Args{"size": uikit.FormatBytes(sec.Size)})).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
				})
				return
			case sk.body.isArchive:
				m.renderArchiveFilePreview(p, sec)
				return
			case sk.body.isSQLite:
				m.renderSQLiteFilePreview(p, sec)
				return
			case sk.body.isFont:
				m.renderFontFilePreview(p, sec)
				return
			case sk.body.isImage:
				m.renderImageFilePreview(p, sec)
				return
			case sk.body.isBinary:
				m.renderBinaryHexPreview(p, sec)
				return
			case sk.body.csvTable:
				m.renderCSVTablePreview(p, sec)
				return
			}
			st := m.ensureTabSecondaryState(sec)
			if st == nil {
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(20)).Children(func() {
					ui.Text(i18n.T("t_common_loading")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
				})
				return
			}
			m.renderCodeTabFindReplaceBarForPane(p, sec, true)
			secLastDirty := sec.modified()
			uikit.RenderEditorWithMinimap(st, p, uikit.EditorMinimapOptions{
				Key:                 fmt.Sprintf("cws-ed-sec-%s-%p", sec.Path, sec.EditBuf),
				HideMinimap:         true,
				EditorRef:           &sec.SecondaryEditorHandle,
				SkipAutoGlobalPrefs: true,
				OnFocusChange: func(focused bool) {
					if focused {
						m.codeWS.FocusedSplitPane = 1
					} else {
						m.maybeAutoSaveTabOnFocusLoss(sec)
					}
				},
				CustomOnInput: func(ev editor.InputEvent) bool {
					return m.handleCodeEditorCustomInput(sec, st, ev)
				},
			})
			ui.Watch(func() uint64 {
				_ = st.Version()
				_ = st.CursorPos()
				if sec.EditBuf == nil {
					return 0
				}
				return sec.EditBuf.Version()
			}, func(curVer, prevVer uint64) {
				if curVer == prevVer {
					return
				}
				if sec.isSVGFile() {
					m.scheduleSVGPreviewParse(sec)
				}
				nowDirty := sec.modified()
				if nowDirty != secLastDirty {
					secLastDirty = nowDirty
					m.syncTickNeedFlags()
					m.editorRev.Bump()
				}
				m.onCodeTabBufferEdited(sec, st, curVer)
			})
		})
		ui.Show(secDragOver.Get, func() {
			renderEditorDropOverlay(p, true, false, true)
		})
	})
}

// =============================================================================
// 3. Compare Arbitrary Files & Compare With Clipboard (editor.DiffSplit)
// =============================================================================

// SelectFileForCompare remembers a source file in the file tree for subsequent comparison.
func (m *Module) SelectFileForCompare(filePath string) {
	p := filepath.Clean(strings.TrimSpace(filePath))
	if p == "" {
		return
	}
	m.codeWS.CompareSourcePath = p
	m.toast(i18n.T("t_codews_compare_selected_toast"), filepath.Base(p), "info")
	m.sidebarRev.Bump()
}

func (m *Module) lookupOpenFileContentForCompare(filePath string) (string, bool) {
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, filePath) && t.EditBuf != nil {
			return t.EditBuf.String(), true
		}
	}
	if m.isDemo() {
		if raw, ok := m.codeWS.DemoVirtualFile[filePath]; ok {
			return raw, true
		}
	}
	return "", false
}

func readFileContentForCompareFS(filePath string) (string, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("cannot compare directory: %s", filepath.Base(filePath))
	}
	if info.Size() > maxCompareFileBytes {
		return "", fmt.Errorf("file too large (%s)", uikit.FormatBytes(info.Size()))
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxCompareFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxCompareFileBytes {
		return "", fmt.Errorf("file too large (> %s)", uikit.FormatBytes(maxCompareFileBytes))
	}
	decoded, _, isBin := codews.DetectAndDecodeText(raw)
	if isBin {
		return "", fmt.Errorf("cannot compare binary file: %s", filepath.Base(filePath))
	}
	return decoded, nil
}

func (m *Module) readFileContentForCompare(filePath string) (string, error) {
	if cached, ok := m.lookupOpenFileContentForCompare(filePath); ok {
		return cached, nil
	}
	return readFileContentForCompareFS(filePath)
}

// CompareFiles opens a split Diff modal comparing leftPath (base) vs rightPath (target).
// Disk reads check file size before reading and execute off the UI thread in desktop mode.
func (m *Module) CompareFiles(leftPath, rightPath string) {
	leftMem, hasLeft := m.lookupOpenFileContentForCompare(leftPath)
	rightMem, hasRight := m.lookupOpenFileContentForCompare(rightPath)
	if hasLeft && hasRight {
		m.openCompareDiffModal(filepath.Base(leftPath), filepath.Base(rightPath), leftPath, rightPath, leftMem, rightMem)
		return
	}
	load := func() (string, string, error) {
		var err error
		lTxt, rTxt := leftMem, rightMem
		if !hasLeft {
			lTxt, err = readFileContentForCompareFS(leftPath)
			if err != nil {
				return "", "", err
			}
		}
		if !hasRight {
			rTxt, err = readFileContentForCompareFS(rightPath)
			if err != nil {
				return "", "", err
			}
		}
		return lTxt, rTxt, nil
	}
	finish := func(lTxt, rTxt string, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_compare_title"), err.Error(), "error")
			return
		}
		m.openCompareDiffModal(filepath.Base(leftPath), filepath.Base(rightPath), leftPath, rightPath, lTxt, rTxt)
	}
	if !m.shouldRunWorkspaceIOAsync() {
		lTxt, rTxt, err := load()
		finish(lTxt, rTxt, err)
		return
	}
	go func() {
		lTxt, rTxt, err := load()
		m.updateUI(func() { finish(lTxt, rTxt, err) })
	}()
}

// CompareFileWithClipboard opens a split Diff modal comparing filePath against clipboard text.
func (m *Module) CompareFileWithClipboard(filePath string) {
	clipData := m.readClipboardTransferData(m.focusContext, transfer.Text)
	clipBytes, _ := clipData.Read(transfer.Text)
	clipText := string(clipBytes)
	if rightMem, ok := m.lookupOpenFileContentForCompare(filePath); ok {
		m.openCompareDiffModal(i18n.T("t_codews_compare_clipboard_label"), filepath.Base(filePath), "", filePath, clipText, rightMem)
		return
	}
	finish := func(rTxt string, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_compare_title"), err.Error(), "error")
			return
		}
		m.openCompareDiffModal(i18n.T("t_codews_compare_clipboard_label"), filepath.Base(filePath), "", filePath, clipText, rTxt)
	}
	if !m.shouldRunWorkspaceIOAsync() {
		rTxt, err := readFileContentForCompareFS(filePath)
		finish(rTxt, err)
		return
	}
	go func() {
		rTxt, err := readFileContentForCompareFS(filePath)
		m.updateUI(func() { finish(rTxt, err) })
	}()
}

func (m *Module) openCompareDiffModal(leftTitle, rightTitle, leftPath, rightPath, leftText, rightText string) {
	pw := m.ensureCWSPower()
	cm := &pw.CompareModal
	oldBuf := editor.NewBuffer(leftText)
	newBuf := editor.NewBuffer(rightText)
	langName := rightTitle
	if langName == "" {
		langName = leftTitle
	}
	if lang := resolveEditorLanguage(langName, rightText); lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	defLayout := m.defaultDiffLayout()
	defWrap := m.defaultDiffSoftWrap()
	diff := &editor.DiffState{
		Old:    oldBuf,
		New:    newBuf,
		Layout: defLayout,
		Wrap:   defWrap,
	}
	cm.Open = true
	cm.LeftTitle = leftTitle
	cm.RightTitle = rightTitle
	cm.LeftPath = leftPath
	cm.RightPath = rightPath
	cm.Split = defLayout == editor.DiffSplit
	cm.Wrap = defWrap
	cm.ErrMsg = ""
	cm.OldBuf = oldBuf
	cm.NewBuf = newBuf
	cm.Diff = diff
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.compare.open", "workspace", nil)
}

func (m *Module) renderCompareDiffModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.CompareModal.Open
	}, func() {
		ui.Overlay(func() {
			cm := &m.cwsPower.CompareModal
			c := ui.Current()
			back := ui.Box().Key("cws-cmp-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(44), uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				cm.Open = false
				m.bumpOverlayVisibility()
			}))

			winSz := c.Size().Peek()
			modalW := float32(1180)
			modalH := float32(760)
			if winSz.Width > 0 {
				modalW = min(max(float32(560), winSz.Width*0.90), float32(1520))
			}
			if winSz.Height > 0 {
				safeTop := uikit.OverlaySafeTop(c)
				modalH = min(max(float32(420), (winSz.Height-safeTop-20)*0.90), float32(940))
			}

			ui.Box().Key("cws-cmp-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(0), style.Padding(8, 12, 12, 12), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(45), uikit.ModalMotion).PassThrough(true).Children(func() {
				cmpDragOver := ui.NewSignal(false)
				panel := ui.Column().Key("cws-cmp-panel").Selectable().Style(
					style.Position(style.Relative),
					style.Width(modalW), style.MaxWidth(style.Percent(100)),
					style.Height(modalH), style.MaxHeight(style.Percent(100)),
					style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_compare_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.OnFileDragOver(func(over bool) {
					cmpDragOver.Set(over)
				})
				panel.OnFileDrop(func(files []string) {
					cmpDragOver.Set(false)
					uikit.Action(func() {
						m.HandleCompareModalDroppedPaths(files)
					})()
				})

				panel.Children(func() {
					ui.DynamicOn(func() struct {
						split  bool
						wrap   bool
						left   string
						right  string
						locale string
					} {
						m.modalRev.Track()
						return struct {
							split  bool
							wrap   bool
							left   string
							right  string
							locale string
						}{
							split:  cm.Split,
							wrap:   cm.Wrap,
							left:   cm.LeftTitle,
							right:  cm.RightTitle,
							locale: i18n.Active(),
						}
					}, func(hk struct {
						split  bool
						wrap   bool
						left   string
						right  string
						locale string
					}) {
						ui.Row().Unselectable().Style(style.MinHeight(46), style.NoShrink(true), style.Padding(6, 14), style.Gap(6), style.Wrap(true), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(fmt.Sprintf("%s  ↔  %s", hk.left, hk.right)).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
							if cm.Diff != nil {
								uikit.RenderDiffHunkNav(cm.Diff, p, "cws-cmp")
							}
							uikit.RenderToggleChip(p, "cws-cmp-split", i18n.T("t_git_review_layout_split"), hk.split, func() {
								cm.Split = true
								if cm.Diff != nil {
									cm.Diff.Layout = editor.DiffSplit
								}
								m.modalRev.Bump()
							})
							uikit.RenderToggleChip(p, "cws-cmp-uni", i18n.T("t_git_review_layout_unified"), !hk.split, func() {
								cm.Split = false
								if cm.Diff != nil {
									cm.Diff.Layout = editor.DiffUnified
								}
								m.modalRev.Bump()
							})
							uikit.RenderToggleChip(p, "cws-cmp-wrap", i18n.T("t_git_review_soft_wrap"), hk.wrap, func() {
								cm.Wrap = !cm.Wrap
								if cm.Diff != nil {
									cm.Diff.Wrap = cm.Wrap
								}
								m.modalRev.Bump()
							})
							uikit.RenderIconButton(p, "cws-cmp-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								cm.Open = false
								m.bumpOverlayVisibility()
							})
						})
					})

					if cm.Diff != nil {
						uikit.RenderDiffWithMinimap(cm.Diff, p, uikit.DiffMinimapOptions{
							Key:        "cws-cmp-diff-view",
							FontOffset: -0.5,
						})
					}
					ui.Show(cmpDragOver.Get, func() {
						ui.Column().Key("cws-cmp-drop-overlay").PassThrough(true).Style(
							style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
							style.ZIndex(20), style.Padding(12), style.Align(style.Center), style.Justify(style.Center),
							style.Background(p.Backdrop.Alpha(0.35)),
						).Children(func() {
							ui.Column().PassThrough(true).Style(
								style.Padding(16, 24), style.Radius(10), style.Align(style.Center), style.Gap(6),
								style.Background(p.AccentSoft.Alpha(0.95)), style.BorderWidth(2), style.BorderColor(p.Accent),
							).Children(func() {
								ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(20, 20), style.TextColor(p.Accent))
								ui.Text(i18n.T("t_codews_drop_compare_hint")).Style(
									style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))),
									style.TextColor(p.Accent), style.SingleLine(true),
								)
							})
						})
					})
				})
			})
		})
	})
}

// =============================================================================
// 4. Placeholder hooks resolved in Step 5 & Step 6 (auto-save / image / reveal)
// =============================================================================

// onCodeTabBufferEdited unifies post-edit handling across primary editor, secondary split pane,
// and floating tear-out windows, deduplicating by buffer version and debouncing heavy scans/LSP sync.
func (m *Module) onCodeTabBufferEdited(tab *codeEditorTab, st *editor.State, ver uint64) {
	if tab == nil || tab.EditBuf == nil || ver == 0 {
		return
	}
	if tab.lastWatchedEditVer == ver {
		return
	}
	tab.lastWatchedEditVer = ver
	if tab.Preview {
		tab.Preview = false
	}
	tab.invalidateCachedText()
	m.syncTickNeedFlags()

	// Post-insert LSP Signature Help trigger: runs AFTER MyGo has already written '(' or ',' into EditBuf.
	if st != nil && tab.ActiveLSPID != "" {
		sel := ui.Untrack(func() editor.Selection { return st.Selection() })
		if sel.Head > 0 {
			txt := tab.EditBuf.String()
			if sel.Head <= len(txt) {
				ch := txt[sel.Head-1]
				if ch == '(' || ch == ',' {
					m.triggerTabLSPSignatureHelp(tab, st)
				} else if ch == ')' && tab.LSPSigText != "" {
					tab.LSPSigText = ""
					tab.LSPSigParam = ""
					m.editorRev.Bump()
				}
			}
		}
	}

	m.scheduleTabDiagnostics(tab)
	m.scheduleAutoSaveAfterDelay(tab)
	m.scheduleCodeWorkspaceSaveDebounced(1500 * time.Millisecond)

	// Coalesce merge conflict re-scan & LSP didChange on rapid keystrokes in desktop mode.
	if !m.shouldRunWorkspaceIOAsync() {
		m.refreshTabMergeConflicts(tab)
		m.syncTabLSPChange(tab)
		return
	}
	tab.editDebounceGen++
	gen := tab.editDebounceGen
	if tab.editDebounceTimer != nil {
		tab.editDebounceTimer.Stop()
	}
	tab.editDebounceTimer = time.AfterFunc(180*time.Millisecond, func() {
		m.updateUI(func() {
			if m.quitting || tab.editDebounceGen != gen || tab.EditBuf == nil {
				return
			}
			tab.editDebounceTimer = nil
			m.refreshTabMergeConflicts(tab)
			m.syncTabLSPChange(tab)
		})
	})
}

func (m *Module) maybeAutoSaveTabOnFocusLoss(tab *codeEditorTab) {
	if tab == nil || tab.Untitled || tab.ReadOnly || tab.TruncatedPreview || !tab.modified() || tab.Saving {
		return
	}
	if strings.EqualFold(strings.TrimSpace(m.codeWS.Data.AutoSaveMode), "onFocusChange") {
		m.saveCodeTab(tab, false)
	}
}

func (m *Module) cancelAutoSaveTimer(tabPath string) {
	k := canonicalTabPathKey(tabPath)
	if k == "" {
		return
	}
	if m.codeWS.autoSaveTimers != nil {
		if t := m.codeWS.autoSaveTimers[k]; t != nil {
			t.Stop()
		}
		delete(m.codeWS.autoSaveTimers, k)
	}
	if m.codeWS.autoSaveGens == nil {
		m.codeWS.autoSaveGens = map[string]uint64{}
	}
	m.codeWS.autoSaveGens[k]++
	for _, cur := range m.codeWS.Tabs {
		if cur != nil && equalPath(cur.Path, tabPath) {
			cur.autoSavePending = false
			break
		}
	}
}

func (m *Module) cancelAllAutoSaveTimers() {
	for k, t := range m.codeWS.autoSaveTimers {
		if t != nil {
			t.Stop()
		}
		delete(m.codeWS.autoSaveTimers, k)
	}
	if m.codeWS.autoSaveGens == nil {
		m.codeWS.autoSaveGens = map[string]uint64{}
	}
	for k := range m.codeWS.autoSaveGens {
		m.codeWS.autoSaveGens[k]++
	}
	for _, cur := range m.codeWS.Tabs {
		if cur != nil {
			cur.autoSavePending = false
		}
	}
}

func (m *Module) scheduleAutoSaveAfterDelay(tab *codeEditorTab) {
	if tab == nil || tab.Untitled || tab.ReadOnly || tab.TruncatedPreview || m.effectiveAutoSaveMode() != "afterDelay" || m.isPathUnderActiveDeletion(tab.Path) {
		return
	}
	tabPath := tab.Path
	k := canonicalTabPathKey(tabPath)
	if k == "" {
		return
	}
	if m.codeWS.autoSaveTimers == nil {
		m.codeWS.autoSaveTimers = map[string]*time.Timer{}
	}
	if m.codeWS.autoSaveGens == nil {
		m.codeWS.autoSaveGens = map[string]uint64{}
	}
	m.codeWS.autoSaveGens[k]++
	gen := m.codeWS.autoSaveGens[k]
	if prev := m.codeWS.autoSaveTimers[k]; prev != nil {
		prev.Stop()
	}
	if !m.shouldRunWorkspaceIOAsync() {
		return
	}
	delay := time.Duration(m.editorCfg().EffectiveAutoSaveDelayMs()) * time.Millisecond
	m.codeWS.autoSaveTimers[k] = time.AfterFunc(delay, func() {
		m.updateUI(func() {
			if m.quitting || m.effectiveAutoSaveMode() != "afterDelay" || m.codeWS.autoSaveGens[k] != gen {
				return
			}
			delete(m.codeWS.autoSaveTimers, k)
			for _, cur := range m.codeWS.Tabs {
				if cur != nil && equalPath(cur.Path, tabPath) {
					if cur.modified() {
						if cur.Saving {
							cur.autoSavePending = true
							m.scheduleAutoSaveAfterDelay(cur)
						} else {
							cur.autoSavePending = false
							m.saveCodeTab(cur, false)
						}
					}
					break
				}
			}
		})
	})
}
