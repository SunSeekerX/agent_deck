package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/winfs"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type recycleSupportStatus uint8

const (
	recycleStatusSupported recycleSupportStatus = iota
	recycleStatusUnsupportedPath
	recycleStatusDisabledByPolicy
	recycleStatusProbeError
)

type projectOccupancyKind string

const (
	occKindWorkspaceTerm projectOccupancyKind = "ws_term"
	occKindCommanderTerm projectOccupancyKind = "cmd_term"
	occKindCommanderSvc  projectOccupancyKind = "cmd_service"
	occKindBuiltinLSP    projectOccupancyKind = "builtin_lsp"
	occKindExternalProc  projectOccupancyKind = "ext_proc"
)

type projectOccupancyItem struct {
	Key         string
	Kind        projectOccupancyKind
	Title       string
	Subtitle    string
	Badge       string
	Running     bool
	CanClose    bool
	IsWindow    bool
	IsManualIDE bool
	TermID      string
	PaneID      string
	CrossID     string
	LSPPoolKey  string
	LSPServer   string
	LSPRootDir  string
	Locker      filelock.LockerProcess
}

func (it projectOccupancyItem) isBuiltin() bool {
	switch it.Kind {
	case occKindWorkspaceTerm, occKindCommanderTerm, occKindCommanderSvc, occKindBuiltinLSP:
		return true
	default:
		return false
	}
}

type deleteTargetEntry struct {
	CleanPath   string
	FolderID    string
	DisplayName string
	IsDir       bool
	IsWSLUNC    bool
	WSLDistro   string
	WSLUnixPath string
	Identity    winfs.PathIdentity
	Recycle     recycleSupportStatus
	IsRemainder bool
}

type workspaceDeleteFolderModalState struct {
	Open             bool
	Gen              uint64
	FolderID         string // 单根项目模式下的工作区根文件夹 ID
	DisplayName      string
	TargetPath       string
	TargetSignature  string
	Targets          []deleteTargetEntry
	IsWSLUNC         bool
	WSLDistro        string
	WSLUnixPath      string
	CanRecycle       bool
	RecycleDenyKey   string
	DeleteMode       string // "recycle" | "permanent"
	UserChoseMode    bool
	ChosenMode       string
	Blocked          bool
	ConfirmPermanent bool
	Epoch            uint64
	Revision         uint64
	ProbeSeq         uint64
	cancelProbe      context.CancelFunc
	UnsavedTabCount  int
	OpenTabCount     int
	UnsavedSnapshot  map[string]uint64

	Inspecting      bool
	Releasing       bool
	Deleting        bool
	ProbeIncomplete bool
	Occupancy       []projectOccupancyItem
	ErrMsg          string
}

func (dm *workspaceDeleteFolderModalState) dismiss() {
	if dm.cancelProbe != nil {
		dm.cancelProbe()
		dm.cancelProbe = nil
	}
	dm.Open = false
}

func (dm *workspaceDeleteFolderModalState) busy() bool {
	return dm.Inspecting || dm.Releasing || dm.Deleting
}

func (dm *workspaceDeleteFolderModalState) isMultiTarget() bool {
	return len(dm.Targets) > 1
}

// OpenDeleteWorkspaceProjectModal 打开工作区根项目文件夹的专属预检删除弹窗。
func (m *Module) OpenDeleteWorkspaceProjectModal(folderID string) {
	if !m.allowWorkspaceChange() {
		return
	}
	var target *codews.WorkspaceFolder
	for i := range m.codeWS.Data.Folders {
		if m.codeWS.Data.Folders[i].ID == folderID {
			f := m.codeWS.Data.Folders[i]
			target = &f
			break
		}
	}
	if target == nil {
		return
	}
	rawPath := strings.TrimSpace(target.Path)
	if rawPath != target.Path {
		m.toast(i18n.T("t_codews_delproj_modal_title"), i18n.T("t_codews_delproj_err_identity_changed"), "error")
		return
	}
	if target.Source == "ssh" || codews.IsRemoteSSHURI(rawPath) {
		m.toast(i18n.T("t_codews_delproj_modal_title"), i18n.T("t_codews_delproj_err_ssh_unsupported"), "warning")
		return
	}
	clean := filepath.Clean(rawPath)
	if clean == "" || clean == "." {
		return
	}
	disp := firstNonEmpty(strings.TrimSpace(target.Name), filepath.Base(clean))
	m.openDeleteModalWithItems([]treeSelectionItem{{path: clean, dir: true}}, target.ID, disp)
}

// OpenDeleteSubFolderModal 打开工作区内子文件夹（如集合目录下的子项目文件夹）的预检删除弹窗。
func (m *Module) OpenDeleteSubFolderModal(dirPath string) {
	raw := strings.TrimSpace(dirPath)
	if raw != dirPath {
		m.toast(i18n.T("t_codews_delproj_modal_title"), i18n.T("t_codews_delproj_err_identity_changed"), "error")
		return
	}
	if raw == "" {
		return
	}
	// 先校验远程 SSH URI，防止 Windows 上 filepath.Clean 改写 ssh:// 前缀导致绕过（#26）
	if codews.IsRemoteSSHURI(raw) {
		m.toast(i18n.T("t_codews_delproj_subdir_modal_title"), i18n.T("t_codews_delproj_err_ssh_unsupported"), "warning")
		return
	}
	if !m.allowWorkspaceChange() {
		return
	}
	clean := filepath.Clean(raw)
	if clean == "" || clean == "." {
		return
	}
	folderID := ""
	dispName := filepath.Base(clean)
	if rf := m.workspaceRootFolderByPath(clean); rf != nil {
		folderID = rf.ID
		dispName = firstNonEmpty(strings.TrimSpace(rf.Name), dispName)
	}
	m.openDeleteModalWithItems([]treeSelectionItem{{path: clean, dir: true}}, folderID, dispName)
}

// OpenDeleteTreeSelectionModal 打开侧栏多选（包含一个或多个文件夹/子项目）的聚合占用预检删除弹窗。
func (m *Module) OpenDeleteTreeSelectionModal(items []treeSelectionItem) {
	if len(items) == 0 {
		return
	}
	for _, it := range items {
		if codews.IsRemoteSSHURI(strings.TrimSpace(it.path)) {
			m.toast(i18n.T("t_codews_delproj_subdir_modal_title"), i18n.T("t_codews_delproj_err_ssh_unsupported"), "warning")
			return
		}
	}
	if !m.allowWorkspaceChange() {
		return
	}
	if len(items) == 1 && items[0].dir {
		m.OpenDeleteSubFolderModal(items[0].path)
		return
	}
	m.openDeleteModalWithItems(items, "", "")
}

func (m *Module) openDeleteModalWithItems(items []treeSelectionItem, explicitFolderID, explicitDisp string) {
	targets := make([]deleteTargetEntry, 0, len(items))
	seenKeys := make(map[string]bool, len(items))
	allCanRecycle := runtime.GOOS == "windows"
	denyKey := ""

	for _, it := range items {
		raw := strings.TrimSpace(it.path)
		if raw != it.path {
			m.toast(i18n.T("t_codews_delproj_modal_title"), i18n.T("t_codews_delproj_err_identity_changed"), "error")
			return
		}
		if raw == "" {
			return
		}
		if codews.IsRemoteSSHURI(raw) {
			m.toast(i18n.T("t_codews_delproj_modal_title"), i18n.T("t_codews_delproj_err_ssh_unsupported"), "warning")
			return
		}
		clean := filepath.Clean(raw)
		if clean == "" || clean == "." {
			continue
		}
		pk := normalizeWorkspaceOccupancyDirKey(clean, "")
		if seenKeys[pk] {
			continue
		}
		seenKeys[pk] = true

		distro, unixPath, isWSLUNC := envscan.ToWSLUnixPath(clean)
		if isProtectedFolderDeleteTargetOS(clean, isWSLUNC, unixPath) {
			m.toast(i18n.T("t_codews_delproj_modal_title"), i18n.T("t_codews_delproj_err_protected"), "error")
			return
		}
		if isWSLUNC || strings.HasPrefix(clean, `\\`) {
			allCanRecycle = false
			denyKey = "t_codews_delproj_perm_only_wsl"
		}

		fid := ""
		disp := filepath.Base(clean)
		if len(items) == 1 && explicitFolderID != "" {
			fid = explicitFolderID
			disp = firstNonEmpty(strings.TrimSpace(explicitDisp), disp)
		} else if it.dir {
			if rf := m.workspaceRootFolderByPath(clean); rf != nil {
				fid = rf.ID
				disp = firstNonEmpty(strings.TrimSpace(rf.Name), disp)
			}
		}
		support := recycleStatusSupported
		if isWSLUNC || strings.HasPrefix(clean, "\\\\") || runtime.GOOS != "windows" {
			support = recycleStatusUnsupportedPath
		}
		targets = append(targets, deleteTargetEntry{
			Recycle:     support,
			CleanPath:   clean,
			FolderID:    fid,
			DisplayName: disp,
			IsDir:       it.dir,
			IsWSLUNC:    isWSLUNC,
			WSLDistro:   distro,
			WSLUnixPath: unixPath,
		})
	}
	if len(targets) == 0 {
		return
	}
	if !allCanRecycle && denyKey == "" {
		denyKey = "t_codews_delproj_perm_only_wsl"
	}
	defMode := "permanent"
	if allCanRecycle {
		defMode = "recycle"
	}

	first := targets[0]
	dispTitle := firstNonEmpty(strings.TrimSpace(explicitDisp), first.DisplayName)
	singleFolderID := ""
	if len(targets) == 1 {
		singleFolderID = first.FolderID
	} else {
		dispTitle = treeItemSummary(first.DisplayName, len(targets))
	}
	sig := buildDeleteTargetsSignature(targets)
	openCnt, unsavedCnt, unsavedSnap := m.snapshotOpenTabsWithinTargets(targets)

	// 单调递增代数计数器（永不归零），与 TargetSignature 双重锁定防止历史异步探测串台覆盖（#8）
	m.codeWS.DeleteFolderModalSeq++
	nextGen := m.codeWS.DeleteFolderModalSeq

	m.codeWS.DeleteFolderModal.dismiss()
	m.codeWS.DeleteFolderModal = workspaceDeleteFolderModalState{
		Open:  true,
		Epoch: m.codeWS.WorkspaceEpoch, Revision: m.codeWS.WorkspaceRevision,
		Gen:             nextGen,
		FolderID:        singleFolderID,
		DisplayName:     dispTitle,
		TargetPath:      first.CleanPath,
		TargetSignature: sig,
		Targets:         targets,
		IsWSLUNC:        first.IsWSLUNC,
		WSLDistro:       first.WSLDistro,
		WSLUnixPath:     first.WSLUnixPath,
		CanRecycle:      allCanRecycle,
		RecycleDenyKey:  denyKey,
		DeleteMode:      defMode,
		UserChoseMode:   false,
		OpenTabCount:    openCnt,
		UnsavedTabCount: unsavedCnt,
		UnsavedSnapshot: unsavedSnap,
	}
	m.bumpOverlayVisibility(&m.modalRev)
	m.RefreshDeleteFolderOccupancyAsync()
}

func buildDeleteTargetsSignature(targets []deleteTargetEntry) string {
	keys := make([]string, 0, len(targets))
	for _, t := range targets {
		keys = append(keys, codews.PathKey(t.CleanPath))
	}
	return strings.Join(keys, "\x00")
}

func pathMatchesAnyDeleteTarget(candidate string, targets []deleteTargetEntry) bool {
	if strings.TrimSpace(candidate) == "" || codews.IsRemoteSSHURI(candidate) {
		return false
	}
	ck := normalizeWorkspaceOccupancyDirKey(candidate, "")
	for _, t := range targets {
		tk := normalizeWorkspaceOccupancyDirKey(t.CleanPath, t.WSLDistro)
		if ck == tk || t.IsDir && isWorkspaceOccKeyWithinTarget(ck, tk) {
			return true
		}
	}
	return false
}

func (m *Module) snapshotOpenTabsWithinTargets(targets []deleteTargetEntry) (total, unsaved int, dirtyVersions map[string]uint64) {
	dirtyVersions = make(map[string]uint64)
	for _, tab := range m.codeWS.Tabs {
		if tab == nil || tab.Untitled || strings.TrimSpace(tab.Path) == "" {
			continue
		}
		if pathMatchesAnyDeleteTarget(tab.Path, targets) {
			total++
			if tab.modified() {
				unsaved++
				ver := uint64(1)
				if tab.EditBuf != nil {
					ver = tab.EditBuf.Version()
				}
				dirtyVersions[canonicalTabPathKey(tab.Path)] = ver
			}
		}
	}
	return total, unsaved, dirtyVersions
}

func hasNewUnsavedChangesSinceSnapshot(prev, cur map[string]uint64) bool {
	for k, curVer := range cur {
		prevVer, existed := prev[k]
		if !existed || curVer != prevVer {
			return true
		}
	}
	return false
}

func (m *Module) cancelAutoSaveTimersWithinTargets(targets []deleteTargetEntry) {
	for _, tab := range m.codeWS.Tabs {
		if tab == nil || tab.Untitled || strings.TrimSpace(tab.Path) == "" {
			continue
		}
		if pathMatchesAnyDeleteTarget(tab.Path, targets) {
			m.cancelAutoSaveTimer(tab.Path)
		}
	}
}

func normalizeWorkspaceOccupancyDirKey(rawPath, fallbackDistro string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return ""
	}
	if distro, unixPath, ok := envscan.ToWSLUnixPath(trimmed); ok {
		if winPath, wok := termkit.WSLToWindowsPath(unixPath); wok {
			return strings.TrimRight(strings.ToLower(strings.ReplaceAll(filepath.Clean(winPath), `\`, "/")), "/")
		}
		uClean := strings.TrimRight(unixPath, "/")
		if uClean == "" {
			uClean = "/"
		}
		return "//wsl.localhost/" + strings.ToLower(strings.TrimSpace(distro)) + uClean
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		if winPath, wok := termkit.WSLToWindowsPath(trimmed); wok {
			return strings.TrimRight(strings.ToLower(strings.ReplaceAll(filepath.Clean(winPath), `\`, "/")), "/")
		}
		uClean := strings.TrimRight(trimmed, "/")
		if uClean == "" {
			uClean = "/"
		}
		if d := strings.ToLower(strings.TrimSpace(fallbackDistro)); d != "" {
			return "//wsl.localhost/" + d + uClean
		}
		return uClean
	}
	return strings.TrimRight(strings.ToLower(strings.ReplaceAll(filepath.Clean(trimmed), `\`, "/")), "/")
}

func isWorkspaceOccKeyWithinTarget(candKey, targetKey string) bool {
	if candKey == "" || targetKey == "" {
		return false
	}
	if candKey == targetKey {
		return true
	}
	return strings.HasPrefix(candKey, targetKey+"/")
}

func orderedEmbeddedPaneIDs(sess *embeddedTermSession) []string {
	if sess == nil || len(sess.Panes) == 0 {
		return nil
	}
	var ids []string
	seen := make(map[string]bool, len(sess.Panes))
	if sess.Root != nil {
		for _, id := range sess.Root.PaneIDs() {
			if sess.Panes[id] != nil && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if len(ids) < len(sess.Panes) {
		extra := make([]string, 0, len(sess.Panes)-len(ids))
		for id, p := range sess.Panes {
			if p != nil && !seen[id] {
				extra = append(extra, id)
			}
		}
		sort.Strings(extra)
		ids = append(ids, extra...)
	}
	return ids
}

// effectiveEmbeddedPaneLiveDir 严格以窗格实时目录（OSC 7 ReportedCWD / Term.Dir / 实时更新的 WorkDir）为最高优先级；
// 一旦终端已通过 cd 离开原项目目录，绝不回退匹配启动时固化的 Spec.DisplayDir / Spec.Dir 或卡片宿主目录（#13、#14）。
func effectiveEmbeddedPaneLiveDir(sess *embeddedTermSession, p *embeddedTermPane) (dir string, distro string) {
	if p == nil {
		return "", ""
	}
	distro = strings.TrimSpace(p.Spec.Distro)
	if distro == "" && sess != nil {
		distro = strings.TrimSpace(sess.Env.Distro)
	}
	if live := strings.TrimSpace(p.ReportedCWD); live != "" {
		return live, distro
	}
	if hd := p.historyDir.Load(); hd != nil && strings.TrimSpace(*hd) != "" {
		return strings.TrimSpace(*hd), distro
	}
	if p.Term != nil {
		if live := strings.TrimSpace(p.Term.Dir()); live != "" {
			return live, distro
		}
	}
	if wd := strings.TrimSpace(p.WorkDir); wd != "" {
		return wd, distro
	}
	for _, initDir := range []string{p.Spec.DisplayDir, p.Spec.Dir} {
		if d := strings.TrimSpace(initDir); d != "" {
			return d, distro
		}
	}
	if sess != nil {
		if d := strings.TrimSpace(sess.OriginFolderPath); d != "" {
			return d, distro
		}
	}
	return "", distro
}

func (m *Module) collectBuiltinOccupancyForTargets(targets []deleteTargetEntry) ([]projectOccupancyItem, map[uint32]bool) {
	var items []projectOccupancyItem
	ownedPIDs := make(map[uint32]bool)

	var dirTargets []deleteTargetEntry
	var targetKeys []string
	for _, t := range targets {
		if t.IsDir {
			dirTargets = append(dirTargets, t)
			if tk := normalizeWorkspaceOccupancyDirKey(t.CleanPath, t.WSLDistro); tk != "" {
				targetKeys = append(targetKeys, tk)
			}
		}
	}
	if len(dirTargets) == 0 {
		return nil, ownedPIDs
	}

	type wsPaneHit struct {
		root   int
		paneID string
		pane   *embeddedTermPane
		dir    string
	}
	seenTermIDs := make(map[string]bool)
	inspectWSSession := func(sess *embeddedTermSession) {
		if sess == nil || seenTermIDs[sess.ID] {
			return
		}
		seenTermIDs[sess.ID] = true
		paneIDs := orderedEmbeddedPaneIDs(sess)
		totalPanes := len(paneIDs)
		var hits []wsPaneHit
		var paneSig strings.Builder
		for _, pid := range paneIDs {
			p := sess.Panes[pid]
			if p == nil {
				continue
			}
			effDir, distro := effectiveEmbeddedPaneLiveDir(sess, p)
			if effDir == "" {
				continue
			}
			ck := normalizeWorkspaceOccupancyDirKey(effDir, distro)
			if ck == "" {
				continue
			}
			for _, tk := range targetKeys {
				if isWorkspaceOccKeyWithinTarget(ck, tk) {
					root := 0
					if p.RootPID != nil && !p.Exited {
						root = p.RootPID()
					}
					if root > 0 {
						ownedPIDs[uint32(root)] = true
					}
					fmt.Fprintf(&paneSig, "%s/%d/%p;", pid, root, p)
					hits = append(hits, wsPaneHit{paneID: pid, pane: p, dir: effDir, root: root})
					break
				}
			}
		}
		if len(hits) == 0 {
			return
		}
		// 若会话全部窗格均位于待删目录，按整会话关闭；若存在其他目录分屏，按单窗格精准剥离（#13、A3）
		if len(hits) >= totalPanes {
			running := sess.hasRunningPane()
			stateLbl := i18n.T("t_codews_delproj_state_idle")
			if running {
				stateLbl = i18n.T("t_codews_delproj_state_running")
			}
			sub := stateLbl + " · " + m.maskPath(hits[0].dir)
			items = append(items, projectOccupancyItem{
				Key:      "wst:" + sess.ID + ":" + paneSig.String(),
				Kind:     occKindWorkspaceTerm,
				Title:    sess.displayTitle(),
				Subtitle: sub,
				Badge:    i18n.T("t_codews_delproj_tag_ws_term"),
				Running:  running,
				CanClose: true,
				TermID:   sess.ID,
			})
			return
		}
		sessTitle := sess.displayTitle()
		for _, h := range hits {
			running := h.pane.Running && !h.pane.Exited
			stateLbl := i18n.T("t_codews_delproj_state_idle")
			if running {
				stateLbl = i18n.T("t_codews_delproj_state_running")
			}
			paneTitle := h.pane.displayTitle()
			title := sessTitle
			if paneTitle != "" && !strings.EqualFold(paneTitle, sessTitle) {
				title = sessTitle + " · " + paneTitle
			}
			items = append(items, projectOccupancyItem{
				Key:      fmt.Sprintf("wstpane:%s:%s:%d:%p", sess.ID, h.paneID, h.root, h.pane),
				Kind:     occKindWorkspaceTerm,
				Title:    title,
				Subtitle: stateLbl + " · " + m.maskPath(h.dir),
				Badge:    i18n.T("t_codews_delproj_tag_ws_term"),
				Running:  running,
				CanClose: true,
				TermID:   sess.ID,
				PaneID:   h.paneID,
			})
		}
	}

	for _, sess := range m.term.Sessions {
		inspectWSSession(sess)
	}
	// 同步扫描工作台撕离独立终端浮窗（#12）
	if len(m.term.TearOutWindows) > 0 {
		tearIDs := make([]string, 0, len(m.term.TearOutWindows))
		for id := range m.term.TearOutWindows {
			tearIDs = append(tearIDs, id)
		}
		sort.Strings(tearIDs)
		for _, id := range tearIDs {
			if entry := m.term.TearOutWindows[id]; entry != nil && entry.Session != nil {
				inspectWSSession(entry.Session)
			}
		}
	}

	// 跨模块查询「原生终端」中的关联终端、撕离浮窗、Quake 下拉终端与常驻开发服务（#12、#14）
	if m.host != nil {
		if occPort, ok := host.LookupService[host.ProjectTerminalOccupancyPort](m.host.Services()); ok {
			seenCross := make(map[string]bool)
			for _, dt := range dirTargets {
				for _, cross := range occPort.ListOccupiedByDir(dt.CleanPath) {
					if seenCross[cross.ID] {
						continue
					}
					seenCross[cross.ID] = true
					for _, pid := range cross.RootPIDs {
						ownedPIDs[pid] = true
					}
					kind := occKindCommanderTerm
					badge := i18n.T("t_codews_delproj_tag_cmd_term")
					if cross.Kind == "service" {
						kind = occKindCommanderSvc
						badge = i18n.T("t_codews_delproj_tag_cmd_svc")
					}
					stateLbl := i18n.T("t_codews_delproj_state_idle")
					if cross.Running {
						stateLbl = i18n.T("t_codews_delproj_state_running")
					}
					sub := stateLbl
					if strings.TrimSpace(cross.WorkDir) != "" {
						sub = stateLbl + " · " + m.maskPath(cross.WorkDir)
					}
					items = append(items, projectOccupancyItem{
						Key:      "cmd:" + cross.ID + ":" + cross.PaneSignature,
						Kind:     kind,
						Title:    cross.Title,
						Subtitle: sub,
						Badge:    badge,
						Running:  cross.Running,
						CanClose: true,
						CrossID:  cross.ID,
					})
				}
			}
		}
	}

	// 查询工作台内置已启动及启动中的该项目 LSP 语言服务器实例（#15、#16）
	if m.codeWS.LSP != nil {
		seenLSP := make(map[string]bool)
		for _, dt := range dirTargets {
			for _, srv := range m.codeWS.LSP.ActiveServersWithinDir(dt.CleanPath) {
				lspKey := srv.PoolKey
				if lspKey == "" {
					lspKey = srv.ServerID + "\x00" + srv.RootDir
				}
				if seenLSP[lspKey] {
					continue
				}
				seenLSP[lspKey] = true
				if srv.PID > 0 {
					ownedPIDs[uint32(srv.PID)] = true
				}
				sub := m.maskPath(srv.RootDir)
				if srv.Starting {
					sub = i18n.T("t_codews_delproj_state_starting") + " · " + sub
				} else if srv.PID > 0 {
					sub = fmt.Sprintf("PID %d · %s", srv.PID, sub)
				}
				items = append(items, projectOccupancyItem{
					Key:        fmt.Sprintf("lsp:%q:%d:%t", lspKey, srv.PID, srv.Starting),
					Kind:       occKindBuiltinLSP,
					Title:      srv.DisplayName,
					Subtitle:   sub,
					Badge:      i18n.T("t_codews_delproj_tag_lsp"),
					Running:    true,
					CanClose:   true,
					LSPPoolKey: srv.PoolKey,
					LSPServer:  srv.ServerID,
					LSPRootDir: srv.RootDir,
				})
			}
		}
	}

	return items, ownedPIDs
}

// RefreshDeleteFolderOccupancyAsync 刷新「删除项目文件夹」弹窗的内置终端、语言服务、对象身份与外部进程占用列表。
func (m *Module) RefreshDeleteFolderOccupancyAsync() {
	dm := &m.codeWS.DeleteFolderModal
	if !dm.Open || dm.Deleting || dm.Releasing || dm.Inspecting || len(dm.Targets) == 0 {
		return
	}
	dm.ProbeSeq++
	seq := dm.ProbeSeq
	dm.ConfirmPermanent = false
	targetsSnap := append([]deleteTargetEntry(nil), dm.Targets...)
	sig := dm.TargetSignature
	gen := dm.Gen

	openCnt, unsavedCnt, unsavedSnap := m.snapshotOpenTabsWithinTargets(targetsSnap)
	dm.OpenTabCount = openCnt
	dm.UnsavedTabCount = unsavedCnt
	dm.UnsavedSnapshot = unsavedSnap

	builtinItems, ownedPIDs := m.collectBuiltinOccupancyForTargets(targetsSnap)
	if m.isDemo() {
		dm.Inspecting = false
		dm.ProbeIncomplete = false
		dm.Occupancy = builtinItems
		m.modalRev.Bump()
		return
	}

	dm.Inspecting = true
	dm.Occupancy = builtinItems
	m.modalRev.Bump()

	inspectFn := m.codeWS.inspectFolderLocksFn
	type probeResult struct {
		canRec          bool
		denyKey         string
		extLockers      []filelock.LockerProcess
		probeIncomplete bool
		updatedTargets  []deleteTargetEntry
		err             error
	}

	ctx, cancel := context.WithCancel(context.Background())
	dm.cancelProbe = cancel
	runProbe := func() probeResult {
		res := probeResult{updatedTargets: append([]deleteTargetEntry(nil), targetsSnap...)}
		defer cancel()
		for i := range res.updatedTargets {
			if ctx.Err() != nil {
				res.err = ctx.Err()
				return res
			}
			t := &res.updatedTargets[i]
			id, err := captureDeleteIdentity(ctx, *t)
			if err != nil {
				res.err = err
				return res
			}
			if !t.Identity.Valid {
				t.Identity = id
			}
			if t.IsRemainder {
				res.denyKey = "t_codews_delproj_remaining"
			} else {
				st, dk := probeFolderRecycleSupportOS(t.diskPath())
				t.Recycle = st
				if st == recycleStatusProbeError {
					res.err = errors.New(i18n.T(dk))
					return res
				}
				if st == recycleStatusSupported {
					res.canRec = true
				} else {
					res.denyKey = dk
				}
			}
			if inspectFn != nil {
				locks, err := inspectFn(t.CleanPath)
				if err != nil {
					res.probeIncomplete = true
				}
				res.extLockers = append(res.extLockers, locks...)
				continue
			}

			locks, partial, err := inspectDeleteLocks(ctx, *t)
			res.probeIncomplete = res.probeIncomplete || partial || err != nil
			res.extLockers = append(res.extLockers, locks...)
		}
		return res
	}

	applyProbe := func(pr probeResult) {
		cur := &m.codeWS.DeleteFolderModal
		if !cur.Open || cur.Gen != gen || cur.TargetSignature != sig || cur.ProbeSeq != seq {
			return
		}
		cur.Inspecting = false
		cur.cancelProbe = nil
		cur.ProbeIncomplete = pr.probeIncomplete
		cur.Targets = pr.updatedTargets
		wasBlocked := cur.Blocked
		cur.Blocked = pr.err != nil
		if cur.Blocked {
			cur.ErrMsg = m.maskFreeText(deleteFailureMessage(pr.err))
			cur.ProbeIncomplete = true
			m.modalRev.Bump()
			return
		}
		if wasBlocked {
			cur.ErrMsg = ""
		}
		cur.CanRecycle = pr.canRec
		cur.RecycleDenyKey = pr.denyKey
		cur.DeleteMode = "recycle"
		if !pr.canRec || (pr.denyKey == "" && cur.UserChoseMode && cur.ChosenMode == "permanent") {
			cur.DeleteMode = "permanent"
		}

		freshBuiltin, freshOwnedPIDs := m.collectBuiltinOccupancyForTargets(cur.Targets)
		for pid := range ownedPIDs {
			freshOwnedPIDs[pid] = true
		}
		cur.OpenTabCount, cur.UnsavedTabCount, cur.UnsavedSnapshot = m.snapshotOpenTabsWithinTargets(cur.Targets)

		merged := make([]projectOccupancyItem, 0, len(freshBuiltin)+len(pr.extLockers))
		merged = append(merged, freshBuiltin...)
		seenExt := make(map[string]bool, len(pr.extLockers))
		for _, lp := range pr.extLockers {
			if lp.IsSelf || (lp.PID != 0 && freshOwnedPIDs[lp.PID] && !strings.HasPrefix(lp.ServiceName, "wsl:")) {
				continue
			}
			extKey := fmt.Sprintf("ext:%s:%d:%d", lp.ServiceName, lp.PID, lp.WindowHandle)
			if seenExt[extKey] {
				continue
			}
			seenExt[extKey] = true
			manualIDE := lp.ManualCloseOnly
			canClose := !lp.Critical && !lp.IsSelf && !manualIDE && (lp.StartTime != 0 || inspectFn != nil)
			isWin := !manualIDE && lp.WindowHandle != 0
			sub := fmt.Sprintf("PID %d", lp.PID)
			if strings.TrimSpace(lp.AppType) != "" {
				sub = fmt.Sprintf("PID %d · %s", lp.PID, lp.AppType)
			}
			badge := firstNonEmpty(strings.TrimSpace(lp.Name), i18n.T("t_err_filelock_type_process"))
			title := firstNonEmpty(strings.TrimSpace(lp.AppName), strings.TrimSpace(lp.Name), i18n.T("t_err_filelock_unknown_process"))
			merged = append(merged, projectOccupancyItem{
				Key:         extKey,
				Kind:        occKindExternalProc,
				Title:       title,
				Subtitle:    sub,
				Badge:       badge,
				Running:     true,
				CanClose:    canClose,
				IsWindow:    isWin,
				IsManualIDE: manualIDE,
				Locker:      lp,
			})
		}
		cur.Occupancy = merged
		m.modalRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		applyProbe(runProbe())
		return
	}
	go func() {
		pr := runProbe()
		m.updateUI(func() {
			applyProbe(pr)
		})
	}()
}

// CloseSingleProjectOccupancyItem 手动关闭或结束单条占用项（工作台终端/窗格 / 原生终端/窗格 / 常驻服务 / 单实例 LSP / 外部进程或唯一 IDE 窗口）。
func (m *Module) CloseSingleProjectOccupancyItem(item projectOccupancyItem) {
	dm := &m.codeWS.DeleteFolderModal
	if !dm.Open || dm.busy() || dm.Blocked || !item.CanClose {
		return
	}
	listed := false
	for _, cur := range dm.Occupancy {
		if cur.Key == item.Key && cur.CanClose && cur.Locker == item.Locker {
			item = cur
			listed = true
			break
		}
	}
	if !listed || (item.isBuiltin() && !m.occupancyStillSelected(dm.Targets, item)) {
		m.RefreshDeleteFolderOccupancyAsync()
		return
	}
	dm.ErrMsg = ""
	gen := dm.Gen
	sig := dm.TargetSignature
	wslUnixTargets := collectWSLUnixTargetDirs(dm.Targets)

	switch item.Kind {
	case occKindWorkspaceTerm:
		if item.PaneID != "" {
			m.closeNativeTerminalPane(item.TermID, item.PaneID)
		} else {
			m.closeTerminalSession(item.TermID)
		}
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.syncDockActiveTargetForCurrentFolder()
		m.RefreshDeleteFolderOccupancyAsync()
		return

	case occKindCommanderTerm, occKindCommanderSvc:
		if m.host != nil {
			if occPort, ok := host.LookupService[host.ProjectTerminalOccupancyPort](m.host.Services()); ok {
				occPort.CloseOccupiedByID(item.CrossID)
			}
		}
		m.RefreshDeleteFolderOccupancyAsync()
		return

	case occKindBuiltinLSP:
		dm.Releasing = true
		m.modalRev.Bump()
		lspMgr := m.codeWS.LSP
		poolKey, srvID, rootDir := item.LSPPoolKey, item.LSPServer, item.LSPRootDir
		doneFn := func() {
			cur := &m.codeWS.DeleteFolderModal
			if !cur.Open || cur.Gen != gen || cur.TargetSignature != sig {
				return
			}
			cur.Releasing = false
			m.RefreshDeleteFolderOccupancyAsync()
		}
		if !m.shouldRunWorkspaceIOAsync() {
			if lspMgr != nil {
				lspMgr.StopServerInstance(poolKey, srvID, rootDir)
			}
			doneFn()
			return
		}
		go func() {
			if lspMgr != nil {
				lspMgr.StopServerInstance(poolKey, srvID, rootDir)
			}
			m.updateUI(doneFn)
		}()
		return

	case occKindExternalProc:
		dm.Releasing = true
		m.modalRev.Bump()
		termFn := m.codeWS.terminateFolderLocksFn
		locker := item.Locker
		execKill := func() string {
			if strings.HasPrefix(locker.ServiceName, "wsl:") && termFn == nil {
				distro := strings.TrimPrefix(locker.ServiceName, "wsl:")
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				err := terminateWSLUnixLockerOS(ctx, distro, locker.PID, locker.StartTime, wslUnixTargets[distro])
				cancel()
				if err != nil {
					return fmt.Sprintf("WSL PID %d: %s", locker.PID, err.Error())
				}
				return ""
			}
			var results []filelock.TerminateResult
			if termFn != nil {
				results = termFn([]filelock.LockerProcess{locker}, true)
			} else {
				results = filelock.TerminateLockers([]filelock.LockerProcess{locker}, true)
				time.Sleep(240 * time.Millisecond)
			}
			for _, r := range results {
				if !r.Success && r.Error != "" {
					return fmt.Sprintf("PID %d: %s", r.PID, r.Error)
				}
			}
			return ""
		}
		finishKill := func(errStr string) {
			cur := &m.codeWS.DeleteFolderModal
			if !cur.Open || cur.Gen != gen || cur.TargetSignature != sig {
				return
			}
			cur.Releasing = false
			if errStr != "" {
				cur.ErrMsg = m.maskFreeText(errStr)
			}
			m.RefreshDeleteFolderOccupancyAsync()
		}
		if !m.shouldRunWorkspaceIOAsync() {
			finishKill(execKill())
			return
		}
		go func() {
			errStr := execKill()
			m.updateUI(func() { finishKill(errStr) })
		}()
	}
}

// ReleaseAllProjectOccupancyAsync 一键结束弹窗中检出的全部可安全关闭内置终端/窗格、常驻服务、LSP 与外部进程/唯一窗口占用。
func (m *Module) ReleaseAllProjectOccupancyAsync() {
	dm := &m.codeWS.DeleteFolderModal
	if !dm.Open || dm.busy() || dm.Blocked {
		return
	}
	dm.ErrMsg = ""
	gen := dm.Gen
	sig := dm.TargetSignature
	wslUnixTargets := collectWSLUnixTargetDirs(dm.Targets)
	snapshot := append([]projectOccupancyItem(nil), dm.Occupancy...)
	fresh, _ := m.collectBuiltinOccupancyForTargets(dm.Targets)
	live := make(map[string]bool, len(fresh))
	for _, it := range fresh {
		live[it.Key] = true
	}
	for _, it := range snapshot {
		if it.isBuiltin() && !live[it.Key] {
			m.RefreshDeleteFolderOccupancyAsync()
			return
		}
	}

	closedWSTerm := false
	type lspStopReq struct {
		poolKey  string
		serverID string
		rootDir  string
	}
	var lspReqs []lspStopReq
	var winLockers []filelock.LockerProcess
	var wslLockers []filelock.LockerProcess

	var occPort host.ProjectTerminalOccupancyPort
	if m.host != nil {
		occPort, _ = host.LookupService[host.ProjectTerminalOccupancyPort](m.host.Services())
	}

	for _, it := range snapshot {
		if !it.CanClose {
			continue
		}
		switch it.Kind {
		case occKindWorkspaceTerm:
			if it.PaneID != "" {
				m.closeNativeTerminalPane(it.TermID, it.PaneID)
			} else {
				m.closeTerminalSession(it.TermID)
			}
			closedWSTerm = true
		case occKindCommanderTerm, occKindCommanderSvc:
			if occPort != nil {
				occPort.CloseOccupiedByID(it.CrossID)
			}
		case occKindBuiltinLSP:
			lspReqs = append(lspReqs, lspStopReq{poolKey: it.LSPPoolKey, serverID: it.LSPServer, rootDir: it.LSPRootDir})
		case occKindExternalProc:
			if strings.HasPrefix(it.Locker.ServiceName, "wsl:") && m.codeWS.terminateFolderLocksFn == nil {
				wslLockers = append(wslLockers, it.Locker)
			} else {
				winLockers = append(winLockers, it.Locker)
			}
		}
	}
	if closedWSTerm {
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.syncDockActiveTargetForCurrentFolder()
	}

	if len(lspReqs) == 0 && len(winLockers) == 0 && len(wslLockers) == 0 {
		m.RefreshDeleteFolderOccupancyAsync()
		return
	}

	dm.Releasing = true
	m.modalRev.Bump()
	lspMgr := m.codeWS.LSP
	termFn := m.codeWS.terminateFolderLocksFn

	runBg := func() string {
		if lspMgr != nil {
			for _, req := range lspReqs {
				lspMgr.StopServerInstance(req.poolKey, req.serverID, req.rootDir)
			}
		}
		var errs []string
		for _, wl := range wslLockers {
			distro := strings.TrimPrefix(wl.ServiceName, "wsl:")
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := terminateWSLUnixLockerOS(ctx, distro, wl.PID, wl.StartTime, wslUnixTargets[distro]); err != nil {
				errs = append(errs, fmt.Sprintf("WSL PID %d: %v", wl.PID, err))
			}
			cancel()
		}
		if len(winLockers) > 0 {
			var res []filelock.TerminateResult
			if termFn != nil {
				res = termFn(winLockers, true)
			} else {
				res = filelock.TerminateLockers(winLockers, true)
				time.Sleep(280 * time.Millisecond)
			}
			for _, r := range res {
				if !r.Success && r.Error != "" {
					errs = append(errs, fmt.Sprintf("PID %d: %s", r.PID, r.Error))
				}
			}
		}
		return strings.Join(errs, "; ")
	}
	finishBg := func(errStr string) {
		cur := &m.codeWS.DeleteFolderModal
		if !cur.Open || cur.Gen != gen || cur.TargetSignature != sig {
			return
		}
		cur.Releasing = false
		if errStr != "" {
			cur.ErrMsg = m.maskFreeText(errStr)
		}
		m.RefreshDeleteFolderOccupancyAsync()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		finishBg(runBg())
		return
	}
	go func() {
		errStr := runBg()
		m.updateUI(func() { finishBg(errStr) })
	}()
}

func collectWSLUnixTargetDirs(targets []deleteTargetEntry) map[string][]string {
	out := make(map[string][]string)
	for _, t := range targets {
		if t.IsWSLUNC && t.WSLDistro != "" && t.WSLUnixPath != "" {
			out[t.WSLDistro] = append(out[t.WSLDistro], t.WSLUnixPath)
		}
	}
	return out
}

// CommitDeleteFolderModalAsync 执行最终项目文件夹（或批量所选目录/条目）磁盘删除并清理工作台状态。
func (m *Module) CommitDeleteFolderModalAsync() {
	dm := &m.codeWS.DeleteFolderModal
	if !dm.Open || dm.busy() || dm.Blocked || len(dm.Targets) == 0 {
		return
	}
	// 根项目、普通子目录与多选删除一律强制校验只读模式与工作区并发变更锁（#21）
	if !m.allowWorkspaceChange() {
		return
	}

	if dm.Epoch != m.codeWS.WorkspaceEpoch || dm.Revision != m.codeWS.WorkspaceRevision {
		dm.Blocked = true
		dm.ErrMsg = i18n.T("t_codews_workspace_changed_retry")
		m.modalRev.Bump()
		return
	}
	// 1. 复核当前主线程内置占用与已检出外部占用：存在任何未解除占用一律硬拦截（#4、A4）
	freshBuiltin, _ := m.collectBuiltinOccupancyForTargets(dm.Targets)
	if len(freshBuiltin) > 0 {
		dm.ErrMsg = i18n.Tf("t_codews_delproj_err_builtin_busy", i18n.Args{"count": len(freshBuiltin)})
		m.RefreshDeleteFolderOccupancyAsync()
		return
	}
	if len(dm.Occupancy) > 0 {
		dm.ErrMsg = i18n.Tf("t_codews_delproj_err_occ_blocking", i18n.Args{"count": len(dm.Occupancy)})
		m.modalRev.Bump()
		return
	}

	// 2. 复核未保存标签快照：若预检结束后用户在主窗或独立编辑浮窗产生新的未保存修改，必须先刷新警告二次确认（#9）
	freshOpen, freshUnsaved, freshSnap := m.snapshotOpenTabsWithinTargets(dm.Targets)
	if hasNewUnsavedChangesSinceSnapshot(dm.UnsavedSnapshot, freshSnap) {
		dm.ConfirmPermanent = false
		dm.OpenTabCount = freshOpen
		dm.UnsavedTabCount = freshUnsaved
		dm.UnsavedSnapshot = freshSnap
		dm.ErrMsg = i18n.Tf("t_codews_delproj_err_new_unsaved", i18n.Args{"count": freshUnsaved})
		m.modalRev.Bump()
		return
	}

	targets := append([]deleteTargetEntry(nil), dm.Targets...)
	for _, t := range targets {
		if !t.Identity.Valid && !m.isDemo() {
			dm.Blocked = true
			dm.ErrMsg = i18n.T("t_codews_delproj_err_identity_changed")
			m.modalRev.Bump()
			return
		}
		if isProtectedFolderDeleteTargetOS(t.CleanPath, t.IsWSLUNC, t.WSLUnixPath) {
			dm.ErrMsg = i18n.T("t_codews_delproj_err_protected")
			m.modalRev.Bump()
			return
		}
	}

	folderID := dm.FolderID
	dispName := dm.DisplayName
	recycle, permanentItems := deleteModes(targets, dm.DeleteMode)
	permanent := len(permanentItems) > 0
	if permanent && (len(targets) > 1 || targets[0].IsRemainder) && !dm.ConfirmPermanent {
		dm.ConfirmPermanent = true
		m.modalRev.Bump()
		return
	}
	dm.ConfirmPermanent = false
	gen := dm.Gen
	sig := dm.TargetSignature

	if m.isDemo() {
		m.finalizeDeletedTargets(folderID, dispName, targets, permanent)
		return
	}

	// 根项目与子目录统一注册工作区忙状态与退出保护（#21）
	wsOp, err := m.beginWorkspaceOperation()
	if err != nil {
		dm.ErrMsg = m.maskFreeText(i18n.FormatError(err))
		m.modalRev.Bump()
		return
	}

	dm.Deleting = true
	dm.ErrMsg = ""

	allTargetPaths := make([]string, 0, len(targets))
	var dirTargetPaths []string
	for _, t := range targets {
		allTargetPaths = append(allTargetPaths, t.CleanPath)
		if t.IsDir {
			dirTargetPaths = append(dirTargetPaths, t.CleanPath)
		}
	}

	// 3. 在物理删除开始前：取消目标目录下全部自动保存定时器、标记活跃删除封锁编辑器新写入、暂停文件监听并封锁 LSP 新启动（#16、#17）
	m.cancelAutoSaveTimersWithinTargets(targets)
	watchDoneChans := m.pauseSidebarWatchesForDeleteBatch(allTargetPaths)
	lspMgr := m.codeWS.LSP
	if lspMgr != nil {
		for _, dp := range dirTargetPaths {
			lspMgr.PauseDirStarts(dp)
		}
	}
	m.modalRev.Bump()

	delFn := m.codeWS.deleteFolderDiskFn
	inspectFn := m.codeWS.inspectFolderLocksFn
	wsQueue := m.codeWS.WSFileQueue

	relocation := m.planWorkspaceRelocation(targets)
	pendingWrites := m.codeWS.activeSaveWG.pending()
	async := m.shouldRunWorkspaceIOAsync()

	runDelete := func() deleteOutcome {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		for _, done := range pendingWrites {
			select {
			case <-done:
			case <-ctx.Done():
				return deleteOutcome{err: ctx.Err()}
			}
		}
		if err := wsQueue.WaitForTargets(targets); err != nil {
			return deleteOutcome{err: err}
		}
		if !waitWatchHandlesClosed(watchDoneChans, 5*time.Second) {
			return deleteOutcome{err: context.DeadlineExceeded}
		}
		for _, t := range targets {
			if err := ctx.Err(); err != nil {
				return deleteOutcome{err: err}
			}
			var locks []filelock.LockerProcess
			var err error
			if inspectFn != nil {
				locks, err = inspectFn(t.CleanPath)
			} else {
				locks, _, err = inspectDeleteLocks(ctx, t)
			}
			if err != nil {
				return deleteOutcome{err: err}
			}
			if err = deletionOccupancyError(t, locks); err != nil {
				return deleteOutcome{err: err}
			}
			if _, err = captureDeleteIdentity(ctx, t); err != nil {
				return deleteOutcome{err: err}
			}
		}
		// Recheck panes that may have moved or started while waiting for background work.
		validate := func() error {
			if live, _ := m.collectBuiltinOccupancyForTargets(targets); len(live) > 0 {
				return i18n.NewError("t_codews_delproj_err_builtin_busy", "{count} sessions still active", i18n.Args{"count": len(live)}, nil)
			}
			return nil
		}
		before := func() error {
			if async {
				return m.editorUIStep(ctx, validate)
			}
			return validate()
		}
		file, err := relocation.reserve(targets)
		if err != nil {
			return deleteOutcome{err: err}
		}
		var out deleteOutcome
		if delFn == nil {
			out = deletePreparedTargets(ctx, recycle, permanentItems, before)
		} else if out.err = before(); out.err == nil {
			for _, t := range targets {
				out.err = delFn(ctx, t.CleanPath, t.IsWSLUNC, t.WSLDistro, t.WSLUnixPath, len(recycle) == 0 || t.Recycle != recycleStatusSupported)
				if out.err != nil {
					break
				}
				out.deletedTargets = append(out.deletedTargets, t)
			}
		}
		if file != "" {
			if pathMatchesAnyDeleteTarget(relocation.original, out.deletedTargets) {
				out.workspaceFile = file
			} else {
				_ = os.Remove(file)
			}
		}
		return out
	}

	// finishDelete 在 UI 主线程执行，严格零磁盘/网络系统调用（#29）
	finishDelete := func(out deleteOutcome) {
		if lspMgr != nil {
			for _, dp := range dirTargetPaths {
				lspMgr.UnblockDirStarts(dp)
			}
		}
		if wsOp != nil {
			m.finishWorkspaceOperation(wsOp, out.err)
		}
		if out.workspaceFile != "" {
			oldKey := m.activeWorkspaceScopeKey()
			m.codeWS.Data.ActiveWorkspaceFile = out.workspaceFile
			m.migrateActiveWorkspaceKey(oldKey, m.activeWorkspaceScopeKey())
			for _, entry := range m.term.TearOutWindows {
				if entry != nil && entry.Session != nil && entry.Session.WorkspaceKey == oldKey {
					entry.Session.WorkspaceKey = m.activeWorkspaceScopeKey()
				}
			}
			m.addRecentWorkspace(out.workspaceFile)
			m.codeWS.WorkspaceEpoch++
			m.codeWS.WorkspaceFileDirty = true
		}
		if out.err == nil {
			m.finalizeDeletedTargets(folderID, dispName, out.deletedTargets, permanent)
			m.resumeSidebarWatchesAfterDeleteBatch(allTargetPaths)
			return
		}

		// 若多目标批量删除中途部分已完成、部分失败，先清理已确认删除成功的目标
		if len(out.deletedTargets) > 0 {
			m.cleanupPartialDeletedTargets(out.deletedTargets)
		}
		m.resumeSidebarWatchesAfterDeleteBatch(allTargetPaths)

		for _, tab := range m.codeWS.Tabs {
			if tab != nil && tab.modified() && pathMatchesAnyDeleteTarget(tab.Path, targets) {
				m.scheduleAutoSaveAfterDelay(tab)
			}
		}
		maskedErr := m.maskFreeText(deleteFailureMessage(out.err))
		cur := &m.codeWS.DeleteFolderModal
		if cur.Open && cur.Gen == gen && cur.TargetSignature == sig {
			cur.Deleting = false
			cur.ErrMsg = maskedErr
			if len(out.deletedTargets) > 0 {
				doneSet := make(map[string]bool, len(out.deletedTargets))
				for _, dt := range out.deletedTargets {
					doneSet[codews.PathKey(dt.CleanPath)] = true
				}
				rem := make([]deleteTargetEntry, 0, len(cur.Targets))
				for _, ct := range cur.Targets {
					if !doneSet[codews.PathKey(ct.CleanPath)] {
						rem = append(rem, ct)
					}
				}
				rem = append(out.remaining, rem...)
				if len(out.remaining) > 0 {
					cur.UserChoseMode = false
					cur.ChosenMode = ""
					cur.ErrMsg = i18n.T("t_codews_delproj_remaining") + " · " + maskedErr
				}
				if len(rem) > 0 {
					cur.DisplayName = treeItemSummary(rem[0].DisplayName, len(rem))
					cur.Epoch = m.codeWS.WorkspaceEpoch
					cur.Revision = m.codeWS.WorkspaceRevision
					cur.FolderID = ""
					if len(rem) == 1 {
						cur.FolderID = rem[0].FolderID
					}
					cur.Targets = rem
					cur.TargetPath = rem[0].CleanPath
					cur.TargetSignature = buildDeleteTargetsSignature(rem)
				}
			}
			m.modalRev.Bump()
			m.RefreshDeleteFolderOccupancyAsync()
		} else {
			m.toast(i18n.T("t_codews_tree_toast_op_failed"), maskedErr, "error")
		}
	}

	if !m.shouldRunWorkspaceIOAsync() {
		finishDelete(runDelete())
		return
	}
	go func() {
		out := runDelete()
		m.updateUI(func() { finishDelete(out) })
	}()
}

func (m *Module) occupancyStillSelected(targets []deleteTargetEntry, item projectOccupancyItem) bool {
	live, _ := m.collectBuiltinOccupancyForTargets(targets)
	for _, cur := range live {
		if cur.Key == item.Key && cur.LSPPoolKey == item.LSPPoolKey {
			return true
		}
	}
	return false
}

func waitWatchHandlesClosed(chans []<-chan struct{}, timeout time.Duration) bool {
	if len(chans) == 0 {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, ch := range chans {
		if ch == nil {
			continue
		}
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
	}
	return true
}

func (m *Module) cleanupPartialDeletedTargets(deleted []deleteTargetEntry) {
	if len(deleted) == 0 {
		return
	}
	var tabsToClose []string
	for _, tab := range m.codeWS.Tabs {
		if tab == nil || tab.Untitled || strings.TrimSpace(tab.Path) == "" {
			continue
		}
		if pathMatchesAnyDeleteTarget(tab.Path, deleted) {
			if tab.modified() {
				m.preserveDeletedDraft(tab)
				continue
			}
			tabsToClose = append(tabsToClose, tab.Path)
		}
	}
	for _, tp := range tabsToClose {
		m.closeCodeTabForce(tp)
	}

	treeItems := make([]treeSelectionItem, 0, len(deleted))
	var deletedDirs []string
	for _, dt := range deleted {
		treeItems = append(treeItems, treeSelectionItem{path: dt.CleanPath, dir: dt.IsDir})
		if dt.IsDir {
			deletedDirs = append(deletedDirs, dt.CleanPath)
		}
	}
	if len(m.codeWS.TreeClipboardPaths) > 0 {
		keptClip := m.codeWS.TreeClipboardPaths[:0]
		for _, cp := range m.codeWS.TreeClipboardPaths {
			if !pathMatchesAnyDeleteTarget(cp, deleted) {
				keptClip = append(keptClip, cp)
			}
		}
		if len(keptClip) == 0 {
			m.clearInternalTreeClipboard()
		} else {
			m.codeWS.TreeClipboardPaths = keptClip
		}
	}
	recent := m.codeWS.Data.RecentWorkspaces[:0]
	for _, f := range m.codeWS.Data.RecentWorkspaces {
		if !pathMatchesAnyDeleteTarget(f, deleted) {
			recent = append(recent, f)
		}
	}
	m.codeWS.Data.RecentWorkspaces = recent
	m.cleanupDeletedTreeItems(treeItems)
	beforeRevision := m.codeWS.WorkspaceRevision
	if len(deletedDirs) > 0 {
		m.removeWorkspaceFoldersMatching("", deletedDirs)
	}
	if beforeRevision == m.codeWS.WorkspaceRevision && m.codeWS.WorkspaceFileDirty && !m.isPathUnderActiveDeletion(m.codeWS.Data.ActiveWorkspaceFile) {
		m.syncActiveWorkspaceFileAsync()
	}
}

func (m *Module) finalizeDeletedTargets(folderID, dispName string, targets []deleteTargetEntry, permanent bool) {
	if len(targets) == 0 {
		return
	}
	m.cleanupPartialDeletedTargets(targets)

	evName := "workspace.subfolder.delete_disk"
	if folderID != "" {
		evName = "workspace.project.delete_disk"
	}
	m.trackFeature(telemetry.CategoryWorkspace, evName, "workspace", map[string]string{
		"permanent": fmt.Sprintf("%v", permanent),
		"count":     strconv.Itoa(len(targets)),
	})

	// 关闭弹窗但绝不归零 m.codeWS.DeleteFolderModalSeq
	m.codeWS.DeleteFolderModal = workspaceDeleteFolderModalState{Gen: m.codeWS.DeleteFolderModalSeq}
	m.bumpOverlayVisibility(&m.modalRev, &m.sidebarRev, &m.editorRev, &m.dockRev, &m.canvasRev, &m.termRev)

	toastKey := "t_codews_delproj_toast_recycled"
	if len(targets) > 1 || !targets[0].IsDir {
		toastKey = "t_codews_delproj_done"
	} else if permanent {
		toastKey = "t_codews_delproj_toast_deleted"
	}
	m.toast(i18n.T(toastKey), m.maskFreeText(dispName), "success")
}

// parseWSLProcLockStream 解析 WSL 探测输出的 NUL 分隔记录流：
// 基于 Linux 内核 /proc/<pid>/stat 的首 '(' 与末 ')' 边界提取 comm 与第 22 字段 starttime，
// 100% 免疫任何含换行符、制表符、空格或右括号的恶意/异常进程名污染（#7、#24）。
func parseWSLProcLockStream(distro string, raw []byte) ([]filelock.LockerProcess, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	tokens := bytes.Split(raw, []byte{0})
	var res []filelock.LockerProcess
	incomplete := len(tokens)%4 != 1 || len(tokens) < 5 || string(tokens[len(tokens)-5]) != "I" || len(tokens[len(tokens)-1]) != 0
	seenPID := make(map[uint32]bool)

	for i := 0; i+3 < len(tokens); i += 4 {
		tag := string(tokens[i])
		switch tag {
		case "I":
			if string(tokens[i+1]) == "1" {
				incomplete = true
			}
		case "M":
			pid64, err := strconv.ParseUint(strings.TrimSpace(string(tokens[i+1])), 10, 32)
			if err != nil || pid64 <= 1 {
				continue
			}
			pid := uint32(pid64)
			if seenPID[pid] {
				continue
			}
			reason := strings.TrimSpace(string(tokens[i+2]))
			statRaw := string(tokens[i+3])
			comm, startTime, ok := parseLinuxProcStatCommAndStart(statRaw)
			if !ok || startTime == 0 || !strings.HasPrefix(statRaw, strconv.FormatUint(pid64, 10)+" (") {
				incomplete = true
				continue
			}
			seenPID[pid] = true
			appType := i18n.T("t_filelock_dir_match_cwd")
			switch reason {
			case "handle":
				appType = i18n.T("t_filelock_dir_match_handle")
			case "module":
				appType = i18n.T("t_filelock_dir_match_module")
			}
			res = append(res, filelock.LockerProcess{
				PID:         pid,
				StartTime:   startTime,
				Name:        comm,
				AppName:     comm + " (WSL " + distro + ")",
				ServiceName: "wsl:" + distro,
				AppType:     appType,
			})
		}
	}
	return res, incomplete
}

func parseLinuxProcStatCommAndStart(statRaw string) (comm string, startTime uint64, ok bool) {
	openIdx := strings.IndexByte(statRaw, '(')
	closeIdx := strings.LastIndexByte(statRaw, ')')
	if openIdx < 0 || closeIdx <= openIdx || closeIdx+2 >= len(statRaw) {
		return "", 0, false
	}
	rawComm := statRaw[openIdx+1 : closeIdx]
	var sb strings.Builder
	sb.Grow(len(rawComm))
	for _, r := range rawComm {
		if r < 0x20 || r == 0x7f {
			sb.WriteByte(' ')
		} else {
			sb.WriteRune(r)
		}
	}
	cleanComm := strings.TrimSpace(sb.String())
	if cleanComm == "" {
		cleanComm = "process"
	}
	fields := strings.Fields(statRaw[closeIdx+1:])
	// fields[0] 是 stat 第 3 字段 state，fields[19] 是第 22 字段 starttime
	if len(fields) < 20 {
		return "", 0, false
	}
	st, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || st == 0 {
		return "", 0, false
	}
	return cleanComm, st, true
}

func (m *Module) deleteModalHeaderTitleKey(dm *workspaceDeleteFolderModalState) string {
	if dm.isMultiTarget() {
		return "t_codews_delproj_multi_modal_title"
	}
	if dm.FolderID == "" {
		return "t_codews_delproj_subdir_modal_title"
	}
	return "t_codews_delproj_modal_title"
}

func (m *Module) renderDeleteTargets(p uikit.Palette, dm *workspaceDeleteFolderModalState) {
	items := dm.Targets
	if dm.ConfirmPermanent {
		_, items = deleteModes(items, dm.DeleteMode)
	}
	height := max(float32(32), p.FS(31))
	draw := func(t deleteTargetEntry, _ ui.ListRow) {
		isPermanent := t.Recycle != recycleStatusSupported || dm.DeleteMode == "permanent"
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(3, 0)).Children(func() {
			if dm.Inspecting || dm.Blocked {
				ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(13, 13), s.TextColor(p.TextMuted))
			} else if isPermanent {
				uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_codews_delproj_mode_permanent"))
			} else {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_codews_delproj_mode_recycle"))
			}
			ui.Text(m.maskPath(t.CleanPath)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0)).Direction(ui.LeftToRight)
			if t.IsRemainder {
				uikit.RenderPillButton(p, "cws-reveal-"+t.CleanPath, uikit.IconFolder, i18n.T("t_codews_menu_reveal_dir"), false, func() {
					go func() {
						if err := registry.OpenInExplorer(t.CleanPath); err != nil {
							m.updateUI(func() { m.toast(i18n.T("t_common_open_dir_failed"), m.maskFreeText(err.Error()), "error") })
						}
					}()
				})
			}
		})
	}
	if len(items) == 1 {
		draw(items[0], ui.ListRow{})
		return
	}
	ui.List(func() []deleteTargetEntry { return items }, func(t deleteTargetEntry) string { return t.CleanPath }, draw).
		EstimatedRowHeight(height).Key("cws-delete-targets").Style(s.Width(s.Fill), s.Height(height*float32(min(4, len(items)))))
}

func (m *Module) renderWorkspaceDeleteFolderModal(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.codeWS.DeleteFolderModal.Open
	}, func() {
		ui.Overlay(func() {
			dm := &m.codeWS.DeleteFolderModal
			safeTop := uikit.OverlaySafeTop(c)

			mask := uikit.NewDialogMaskLock("cws-delproj", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("cws-delproj-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(45), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 45)

			winSz := c.Size().Peek()
			modalW := m.coreModalWidth(560, 40)
			if winSz.Width > 0 && winSz.Width-36 < modalW {
				modalW = max(float32(360), winSz.Width-36)
			}
			maxH := uikit.OverlayMaxHeightLockedFunc(c, 580, 24)

			ui.Column().Key("cws-delproj-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(safeTop), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Align(s.Center), s.Justify(s.Center), s.ZIndex(46), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				titleKey := m.deleteModalHeaderTitleKey(dm)

				panel := ui.Column().Key("cws-delproj-panel").Selectable().Style(
					s.Width(modalW), s.MaxHeight(maxH), s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T(titleKey))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. 顶部标题栏
					ui.Row().Unselectable().Style(
						s.Padding(12, 16), s.Gap(8), s.Align(s.Center),
						s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0), s.NoShrink(true),
					).Children(func() {
						ui.Icon(uikit.IconTrash).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))
						ui.Text(func() string {
							m.modalRev.Track()
							return i18n.T(m.deleteModalHeaderTitleKey(dm)) + " · " + m.maskFreeText(dm.DisplayName)
						}).Style(
							s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))),
							s.TextColor(p.Text), s.Grow(1), s.SingleLine(true),
						)
						uikit.RenderIconButton(p, "cws-delproj-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !dm.Deleting && !dm.Releasing {
								dm.dismiss()
								m.bumpOverlayVisibility(&m.modalRev)
							}
						})
					})

					// 2. 主体内容区：路径、删除方式切换、未保存警告与实时占用检测列表
					type bodyRenderKey struct {
						confirming, blocked bool
						seq                 uint64
						gen                 uint64
						sig                 string
						canRecycle          bool
						denyKey             string
						mode                string
						unsavedTabs         int
						inspecting          bool
						releasing           bool
						deleting            bool
						probeIncomplete     bool
						occCount            int
						occHash             uint64
						errMsg              string
						privacy             bool
						locale              string
					}
					ui.DynamicOn(func() bodyRenderKey {
						m.modalRev.Track()
						var h uint64 = 14695981039346656037
						for _, it := range dm.Occupancy {
							for i := 0; i < len(it.Key); i++ {
								h ^= uint64(it.Key[i])
								h *= 1099511628211
							}
							if it.Running {
								h ^= 1
							}
							if it.CanClose {
								h ^= 2
							}
							h *= 1099511628211
						}
						return bodyRenderKey{
							confirming: dm.ConfirmPermanent, blocked: dm.Blocked, seq: dm.ProbeSeq,
							gen:             dm.Gen,
							sig:             dm.TargetSignature,
							canRecycle:      dm.CanRecycle,
							denyKey:         dm.RecycleDenyKey,
							mode:            dm.DeleteMode,
							unsavedTabs:     dm.UnsavedTabCount,
							inspecting:      dm.Inspecting,
							releasing:       dm.Releasing,
							deleting:        dm.Deleting,
							probeIncomplete: dm.ProbeIncomplete,
							occCount:        len(dm.Occupancy),
							occHash:         h,
							errMsg:          dm.ErrMsg,
							privacy:         m.privacyMask(),
							locale:          i18n.Active(),
						}
					}, func(bk bodyRenderKey) {
						ui.Column().Style(s.Padding(12, 16), s.Gap(10), s.Grow(1), s.MinHeight(0)).Children(func() {
							// 逐项展示删除方式，第二步仅复核永久项。
							ui.Column().Style(s.Width(s.Fill), s.Padding(5, 9), s.Radius(7), s.Background(p.SurfaceSub), s.NoShrink(true)).Children(func() {
								m.renderDeleteTargets(p, dm)
							})
							if bk.confirming {
								note := "t_codews_delproj_confirm_permanent_list"
								if r, _ := deleteModes(dm.Targets, dm.DeleteMode); len(r) > 0 {
									note = "t_codews_delproj_confirm_list"
								}
								ui.Text(i18n.T(note)).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger), s.NoShrink(true))
							} else if bk.canRecycle && bk.denyKey != "" {
								ui.Text(i18n.T("t_codews_delproj_mixed")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.NoShrink(true))
							} else if bk.canRecycle {
								ui.Row().Unselectable().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
									ui.Text(i18n.T("t_codews_delproj_mode_label")).Style(
										s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary),
									)
									modeIdx := 0
									if bk.mode == "permanent" {
										modeIdx = 1
									}
									modeSig := uikit.BindInt(&modeIdx, func(v int) {
										if dm.busy() || dm.Blocked {
											return
										}
										dm.UserChoseMode = true
										dm.ConfirmPermanent = false
										if v == 1 {
											dm.DeleteMode = "permanent"
										} else {
											dm.DeleteMode = "recycle"
										}
										dm.ChosenMode = dm.DeleteMode
										m.modalRev.Bump()
									})
									uikit.RenderSegmented(p, modeSig,
										i18n.T("t_codews_delproj_mode_recycle"),
										i18n.T("t_codews_delproj_mode_permanent"),
									).Key("cws-delproj-mode")
								})
								if bk.mode == "permanent" {
									ui.Row().Style(
										s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Radius(7),
										s.Background(p.DangerSoft), s.Align(s.Center), s.NoShrink(true),
									).Children(func() {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
										ui.Text(i18n.T("t_codews_delproj_perm_warn")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
									})
								}
							} else {
								noteKey := firstNonEmpty(bk.denyKey, "t_codews_delproj_perm_warn")
								ui.Row().Style(
									s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Radius(7),
									s.Background(p.WarningSoft), s.Align(s.Center), s.NoShrink(true),
								).Children(func() {
									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Warning), s.NoShrink(true))
									ui.Text(i18n.T(noteKey)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
								})
							}

							// 未保存标签页提示
							if bk.unsavedTabs > 0 {
								ui.Row().Style(
									s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Radius(7),
									s.Background(p.WarningSoft), s.Align(s.Center), s.NoShrink(true),
								).Children(func() {
									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Warning), s.NoShrink(true))
									ui.Text(i18n.Tf("t_codews_delproj_unsaved_warn", i18n.Args{"count": bk.unsavedTabs})).Style(
										s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Warning), s.Grow(1),
									)
								})
							}

							// 实时占用检测工具条与列表
							closableCount := 0
							for _, it := range dm.Occupancy {
								if it.CanClose {
									closableCount++
								}
							}
							ui.Column().Style(
								s.Width(s.Fill), s.Padding(8, 10), s.Gap(7), s.Radius(8),
								s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
								s.MinHeight(0),
							).Children(func() {
								ui.Row().Unselectable().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									statusColor := p.Success
									statusText := i18n.T("t_codews_delproj_occ_clear")
									statusIcon := uikit.IconCheck
									switch {
									case bk.deleting:
										statusColor = p.Accent
										statusText = i18n.T("t_codews_delproj_deleting_busy")
										statusIcon = uikit.IconRefresh
									case bk.releasing:
										statusColor = p.Accent
										statusText = i18n.T("t_codews_delproj_occ_releasing")
										statusIcon = uikit.IconRefresh
									case bk.inspecting:
										statusColor = p.TextSecondary
										statusText = i18n.T("t_codews_delproj_occ_checking")
										statusIcon = uikit.IconRefresh
									case bk.blocked:
										statusColor = p.Danger
										statusText = i18n.T("t_codews_tree_toast_op_failed")
										statusIcon = uikit.IconAlert
									case bk.occCount > 0:
										statusColor = p.Warning
										statusText = i18n.Tf("t_codews_delproj_occ_found", i18n.Args{"count": bk.occCount})
										statusIcon = uikit.IconAlert
									case bk.probeIncomplete:
										// 探测存在权限受限或预算截断时诚实展示琥珀色提示，绝不伪报绿灯安全（#23）
										statusColor = p.Warning
										statusText = i18n.T("t_codews_delproj_occ_incomplete")
										statusIcon = uikit.IconAlert
									}
									ui.Icon(statusIcon).Style(uikit.SizeAttr(13, 13), s.TextColor(statusColor), s.NoShrink(true))
									ui.Text(statusText).Style(
										s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))),
										s.TextColor(statusColor), s.Grow(1),
									)

									if !dm.busy() {
										uikit.RenderPillButton(p, "cws-delproj-recheck", uikit.IconRefresh, i18n.T("t_codews_delproj_btn_recheck"), false, func() {
											m.RefreshDeleteFolderOccupancyAsync()
										})
										if closableCount > 0 && !bk.blocked {
											uikit.RenderDangerAction(p, "cws-delproj-release-all", uikit.IconBolt, i18n.T("t_codews_delproj_btn_release_all"), func() {
												m.ReleaseAllProjectOccupancyAsync()
											})
										}
									}
								})

								if len(dm.Occupancy) > 0 {
									list := dm.Occupancy
									rowH := max(float32(50), p.FS(48))
									ui.List(func() []projectOccupancyItem { return list }, func(it projectOccupancyItem) string { return it.Key }, func(item projectOccupancyItem, row ui.ListRow) {
										m.renderProjectOccupancyRow(p, ui.Untrack(row.Index), item, dm.busy() || dm.Blocked)
									}).EstimatedRowHeight(rowH).Key("cws-delproj-occ-scroll").Style(s.Width(s.Fill), s.Height(rowH*float32(min(len(list), 3))), s.MinHeight(0))
								}
							})

							// 错误横幅（经过隐私模式脱敏 #30）
							if bk.errMsg != "" {
								ui.Row().Style(
									s.Width(s.Fill), s.Padding(7, 10), s.Gap(6), s.Radius(7),
									s.Background(p.DangerSoft), s.Align(s.Center), s.NoShrink(true),
								).Children(func() {
									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
									ui.Text(m.maskFreeText(bk.errMsg)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
								})
							}
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

					// 3. 底部操作栏
					type footerRenderKey struct {
						confirming, blocked bool
						permanentCount      int
						folderID            string
						isMulti             bool
						canRecycle          bool
						mode                string
						busy                bool
						hasOcc              bool
						locale              string
					}
					ui.DynamicOn(func() footerRenderKey {
						m.modalRev.Track()
						_, permanent := deleteModes(dm.Targets, dm.DeleteMode)
						return footerRenderKey{
							confirming: dm.ConfirmPermanent, blocked: dm.Blocked, permanentCount: len(permanent),
							folderID:   dm.FolderID,
							isMulti:    dm.isMultiTarget(),
							canRecycle: dm.CanRecycle,
							mode:       dm.DeleteMode,
							busy:       dm.busy(),
							hasOcc:     len(dm.Occupancy) > 0,
							locale:     i18n.Active(),
						}
					}, func(fk footerRenderKey) {
						ui.Row().Disabled(func() bool {
							m.modalRev.Track()
							return dm.busy()
						}).Unselectable().Style(
							s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.NoShrink(true),
						).Children(func() {
							if fk.folderID != "" && !fk.isMulti {
								uikit.RenderPillButton(p, "cws-delproj-remove-only", uikit.IconClose, i18n.T("t_codews_delproj_btn_remove_only"), false, func() {
									if dm.busy() {
										return
									}
									fid := dm.FolderID
									dm.dismiss()
									m.RemoveWorkspaceFolder(fid)
									m.bumpOverlayVisibility(&m.modalRev, &m.sidebarRev)
								})
							}
							ui.Spacer()
							uikit.RenderPillButton(p, "cws-delproj-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								if !dm.busy() {
									dm.dismiss()
									m.bumpOverlayVisibility(&m.modalRev)
								}
							})

							confirmLbl := i18n.T("t_codews_delproj_mode_recycle")
							if fk.permanentCount > 0 && !fk.confirming && (fk.isMulti || dm.Targets[0].IsRemainder) {
								confirmLbl = i18n.T("t_codews_delproj_review_permanent")
							} else if !fk.canRecycle || fk.mode == "permanent" {
								confirmLbl = i18n.T("t_codews_delproj_mode_permanent")
							}
							ui.Row().Disabled(func() bool {
								m.modalRev.Track()
								return dm.busy() || dm.Blocked || len(dm.Occupancy) > 0
							}).Children(func() {
								uikit.RenderDangerAction(p, "cws-delproj-confirm", uikit.IconTrash, confirmLbl, func() {
									if !dm.busy() {
										m.CommitDeleteFolderModalAsync()
									}
								})
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderProjectOccupancyRow(p uikit.Palette, idx int, item projectOccupancyItem, modalBusy bool) {
	icon := uikit.IconAlert
	iconCol := p.Warning
	badgeBg := p.WarningSoft
	badgeFg := p.Warning
	if item.isBuiltin() {
		icon = uikit.IconTerminal
		iconCol = p.Accent
		badgeBg = p.AccentSoft
		badgeFg = p.Accent
		if item.Running {
			iconCol = p.Success
			badgeBg = p.SuccessSoft
			badgeFg = p.Success
		}
	}

	actionLabel := i18n.T("t_codews_delproj_act_kill_proc")
	switch item.Kind {
	case occKindWorkspaceTerm, occKindCommanderTerm:
		actionLabel = i18n.T("t_codews_delproj_act_close_term")
	case occKindCommanderSvc, occKindBuiltinLSP:
		actionLabel = i18n.T("t_codews_delproj_act_stop_svc")
	case occKindExternalProc:
		if item.IsWindow {
			actionLabel = i18n.T("t_codews_delproj_act_close_win")
		}
	}

	ui.Row().Key(fmt.Sprintf("cws-delproj-occ-%d-%s", idx, item.Key)).Style(
		s.Width(s.Fill), s.Padding(6, 8), s.Gap(8), s.Radius(6),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Align(s.Center),
	).Children(func() {
		ui.Icon(icon).Style(uikit.SizeAttr(14, 14), s.TextColor(iconCol), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
				ui.Text(m.maskFreeText(item.Title)).Style(
					s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text), s.SingleLine(true),
				)
				uikit.RenderTinyTag(p, badgeBg, badgeFg, m.maskFreeText(item.Badge))
			})
			ui.Text(m.maskFreeText(item.Subtitle)).Style(
				s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true),
			)
		})

		if item.CanClose {
			if !modalBusy {
				uikit.RenderPillButton(p, fmt.Sprintf("cws-delproj-act-%d", idx), uikit.IconStop, actionLabel, false, func() {
					m.CloseSingleProjectOccupancyItem(item)
				})
			}
		} else if item.IsManualIDE {
			uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_codews_delproj_act_manual_ide"))
		} else {
			uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_modals_filelock_protected"))
		}
	})
}
