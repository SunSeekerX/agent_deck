package ui

import (
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

// workspaceCacheRev returns a monotonically non-decreasing revision combining global UIRev
// and all scoped subdomain revisions so memo caches stay coherent under scoped updates.
func (m *Module) workspaceCacheRev() uint64 {
	return uikit.UIRev().Peek() +
		m.sidebarRev.Peek() +
		m.editorRev.Peek() +
		m.dockRev.Peek() +
		m.canvasRev.Peek() +
		m.gitRev.Peek() +
		m.termRev.Peek()
}

// bumpOverlayVisibility notifies both scoped modal/subdomain revisions and global UIRev
// when a registered Shell OverlaySpec transitions between closed and open so Shell's
// overlay host mounts/unmounts it immediately while all semantic keys stay Made==0.
func (m *Module) bumpOverlayVisibility(extra ...*uikit.Rev) {
	uikit.BatchUI(func() {
		m.modalRev.Bump()
		for _, r := range extra {
			r.Bump()
		}
		uikit.BumpUI()
	})
}

// bumpFromAsync bumps scoped revisions from background-originated updateUI callbacks.
// In production (window != nil), host.UpdateUI dispatches on the main UI thread inside
// uikit.RunCoalescedUI so scoped bumps suppress global UIRev crosstalk.
// In headless unit tests without a UI dispatcher (window == nil && uiUpdateHook == nil),
// background goroutines execute stubHost.UpdateUI off-thread, so skipping signal writes
// avoids concurrent access to MyGo's single-threaded reactive engine during Tester.Frame().
func (m *Module) bumpFromAsync(revs ...*uikit.Rev) {
	if m.window() == nil && m.uiUpdateHook == nil {
		return
	}
	uikit.BatchUI(func() {
		if len(revs) == 0 {
			uikit.MarkScopedUpdate()
			return
		}
		for _, r := range revs {
			r.Bump()
		}
	})
}

// bumpWorkspaceAll coalesces a full workspace reload/switch across code_workspace subdomains
// without triggering global UIRev crosstalk to unrelated modules.
func (m *Module) bumpWorkspaceAll() {
	uikit.BatchUI(func() {
		m.sidebarRev.Bump()
		m.editorRev.Bump()
		m.dockRev.Bump()
		m.canvasRev.Bump()
		m.gitRev.Bump()
		m.termRev.Bump()
	})
}

// bumpTerminalLayout coalesces terminal session topology/title/status changes across views
// that display terminal lists (Dock, Canvas, Layouts, Sidebar counts) with zero global UIRev bump.
func (m *Module) bumpTerminalLayout() {
	uikit.BatchUI(func() {
		m.termRev.Bump()
		m.dockRev.Bump()
		m.canvasRev.Bump()
		m.sidebarRev.Bump()
	})
}

// bumpTerminalFocusChange notifies terminal and active layout focus chrome without global UIRev.
func (m *Module) bumpTerminalFocusChange() {
	uikit.BatchUI(func() {
		m.termRev.Bump()
		if m.codeWS.Data.LayoutMode == codews.LayoutDock {
			m.dockRev.Bump()
		} else if m.codeWS.Data.LayoutMode == codews.LayoutCanvas {
			m.canvasRev.Bump()
		}
	})
}

func (m *Module) bumpFolderSelection() {
	uikit.BatchUI(func() {
		m.sidebarRev.Bump()
		m.dockRev.Bump()
		m.canvasRev.Bump()
	})
}

func (m *Module) bumpEditorTabChange() {
	uikit.BatchUI(func() {
		m.editorRev.Bump()
		m.sidebarRev.Bump()
		m.dockRev.Bump()
		m.canvasRev.Bump()
	})
}

// --- Zero-allocation semantic key helpers ---

func hashWSLProfiles(profs []termkit.Profile) uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(profs))
	for _, wp := range profs {
		h = fnvMixStr(h, wp.ID)
		h = fnvMixStr(h, wp.Distro)
		h = fnvMixStr(h, wp.Name)
		h = fnvMixStr(h, wp.OSFamily)
	}
	return h
}

func hashQuickCmds(cmds []codews.ProjectQuickCommand) uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(cmds))
	for _, qc := range cmds {
		h = fnvMixStr(h, qc.Label)
		h = fnvMixStr(h, qc.Source)
		h = fnvMixStr(h, qc.Command)
		h = fnvMixStr(h, qc.PreferEnv)
	}
	return h
}

func (m *Module) hashSessionBadges(sess *embeddedTermSession) uint64 {
	if sess == nil {
		return 0
	}
	h := uint64(fnvOffset64)
	anyRO := false
	for _, pane := range sess.Panes {
		if pane == nil {
			continue
		}
		if pane.ReadOnly {
			anyRO = true
		}
		if pane.Running && !pane.Exited && pane.Progress.State != termkit.ProgressCleared {
			h = fnvMixInt(h, int(pane.Progress.State))
			h = fnvMixInt(h, pane.Progress.Percent)
		}
	}
	if anyRO {
		h = fnvMixInt(h, 1)
	}
	if ap := sess.activePane(); ap != nil {
		if ap.Exited {
			h = fnvMixInt(h, 10)
			h = fnvMixInt(h, ap.ExitCode)
		} else if ap.HasLastCmdExit && ap.LastCmdExitCode != 0 {
			h = fnvMixInt(h, 20)
			h = fnvMixInt(h, ap.LastCmdExitCode)
		}
	}
	return h
}

func (m *Module) hashSessionList(sessions []*embeddedTermSession, activeID string) uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(sessions))
	h = fnvMixStr(h, activeID)
	for _, s := range sessions {
		if s == nil {
			continue
		}
		h = fnvMixStr(h, s.ID)
		h = fnvMixStr(h, s.displayTitle())
		if s.hasRunningPane() {
			h = fnvMixInt(h, 1)
		}
		if m.hasVisibleTerminalAlert(s) {
			h = fnvMixInt(h, 2)
		}
		if s.isLazyStandby() {
			h = fnvMixInt(h, 4)
		}
	}
	return h
}

func (m *Module) hashCardHeaderTabs(hostSess *embeddedTermSession) uint64 {
	if hostSess == nil {
		return 0
	}
	tabs, _, activeSess := m.cardTabSessions(hostSess)
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(tabs))
	if activeSess != nil {
		h = fnvMixStr(h, activeSess.ID)
		h = fnvMixStr(h, activeSess.displayTitle())
	}
	h = fnvMixStr(h, m.codeWS.RenamingTermID)
	h = fnvMixStr(h, m.codeWS.RenameTermLocation)
	for _, ts := range tabs {
		if ts == nil {
			continue
		}
		h = fnvMixStr(h, ts.ID)
		h = fnvMixStr(h, ts.displayTitle())
		if isSessionWSL(ts) {
			h = fnvMixInt(h, 1)
		}
		if ts.hasRunningPane() {
			h = fnvMixInt(h, 2)
		}
		if m.hasVisibleTerminalAlert(ts) {
			h = fnvMixInt(h, 4)
		}
		if ts.isLazyStandby() {
			h = fnvMixInt(h, 8)
		}
	}
	return h
}

func hashTailPreviewLines(lines []string) uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(lines))
	for _, ln := range lines {
		h = fnvMixStr(h, ln)
	}
	return h
}

type embeddedPaneToolbarKey struct {
	paneID      string
	isActive    bool
	multiPane   bool
	running     bool
	exited      bool
	exitCode    int
	errMsg      string
	readOnly    bool
	title       string
	dir         string
	progState   termkit.ProgressState
	progVal     int
	hasLastExit bool
	lastExit    int
	hasLastOut  bool
	shader      string
	locale      string
}

func (m *Module) computeEmbeddedPaneToolbarKey(sess *embeddedTermSession, pane *embeddedTermPane, multiPane bool) embeddedPaneToolbarKey {
	if pane == nil || sess == nil {
		return embeddedPaneToolbarKey{}
	}
	hasLastOut := pane.CommandHistory != nil && pane.CommandHistory.LastCommandOutput() != ""
	return embeddedPaneToolbarKey{
		paneID:      pane.ID,
		isActive:    sess.ActivePaneID == pane.ID,
		multiPane:   multiPane,
		running:     pane.Running,
		exited:      pane.Exited,
		exitCode:    pane.ExitCode,
		errMsg:      pane.ErrorMsg,
		readOnly:    pane.ReadOnly,
		title:       pane.displayTitle(),
		dir:         shortenTerminalDir(pane),
		progState:   pane.Progress.State,
		progVal:     pane.Progress.Percent,
		hasLastExit: pane.HasLastCmdExit,
		lastExit:    pane.LastCmdExitCode,
		hasLastOut:  hasLastOut,
		shader:      m.cfg().Terminal.NormalizedShaderPreset(),
		locale:      i18n.Active(),
	}
}

func firstWSLDistroTarget(profs []termkit.Profile) string {
	if len(profs) == 0 {
		return ""
	}
	return "wsl:" + profs[0].Distro
}

func (m *Module) activeFolderDisplayPair() (id, name string) {
	if af := m.activeCodeFolder(); af != nil {
		return af.ID, af.Name
	}
	return "", ""
}

func (m *Module) activeTabDisplayName() string {
	if tab := m.activeCodeTab(); tab != nil {
		return tab.Name
	}
	return ""
}

func repoBaseName(repoRoot, folderPath string) string {
	name := filepath.Base(firstNonEmpty(repoRoot, folderPath))
	if name == "." {
		return ""
	}
	return strings.TrimSpace(name)
}

// Keep ui imported even if future refactors shift helpers.
var _ = ui.Current
