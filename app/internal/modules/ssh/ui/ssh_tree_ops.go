package ui

import (
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

var (
	iconSSHStarFilled = uikit.SVGFilled(`<polygon points="12 2.8 14.9 8.7 21.4 9.6 16.7 14.2 17.8 20.7 12 17.6 6.2 20.7 7.3 14.2 2.6 9.6 9.1 8.7 12 2.8"/>`)
	iconSSHLock       = uikit.SVGIcon(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`)
	iconSSHUnlock     = uikit.SVGIcon(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 7.6-1.7"/>`)
)

// sshTreeDragFrameMu 记录当帧是否仍有会话树节点处于 Dragging 状态，保证释放帧右侧画布能完整接到 Drop
var (
	sshTreeDragFrameMu     sync.Mutex
	sshTreeDraggingFrame   = map[*sshWorkspaceState]bool{}
	sshDragExpandTimers    = map[*sshWorkspaceState]*time.Timer{}
	sshDragExpandFolderKey = map[*sshWorkspaceState]string{}
)

func setSSHTreeDraggingThisFrame(ws *sshWorkspaceState, active bool) {
	sshTreeDragFrameMu.Lock()
	if active {
		sshTreeDraggingFrame[ws] = true
	} else {
		delete(sshTreeDraggingFrame, ws)
	}
	sshTreeDragFrameMu.Unlock()
}

func isSSHTreeDraggingThisFrame(ws *sshWorkspaceState) bool {
	sshTreeDragFrameMu.Lock()
	v := sshTreeDraggingFrame[ws]
	sshTreeDragFrameMu.Unlock()
	return v
}

func (a *Module) scheduleDragAutoExpandWakeup(ws *sshWorkspaceState, folderID string) {
	if a.win() == nil || ws == nil || folderID == "" {
		return
	}
	sshTreeDragFrameMu.Lock()
	defer sshTreeDragFrameMu.Unlock()
	if sshDragExpandFolderKey[ws] == folderID && sshDragExpandTimers[ws] != nil {
		return
	}
	if prev := sshDragExpandTimers[ws]; prev != nil {
		prev.Stop()
	}
	sshDragExpandFolderKey[ws] = folderID
	sshDragExpandTimers[ws] = time.AfterFunc(460*time.Millisecond, func() {
		sshTreeDragFrameMu.Lock()
		if sshDragExpandFolderKey[ws] == folderID {
			delete(sshDragExpandTimers, ws)
			delete(sshDragExpandFolderKey, ws)
		}
		sshTreeDragFrameMu.Unlock()
		a.updateUI(func() {})
	})
}

func clearDragAutoExpandWakeup(ws *sshWorkspaceState) {
	if ws == nil {
		return
	}
	sshTreeDragFrameMu.Lock()
	if prev := sshDragExpandTimers[ws]; prev != nil {
		prev.Stop()
		delete(sshDragExpandTimers, ws)
	}
	delete(sshDragExpandFolderKey, ws)
	sshTreeDragFrameMu.Unlock()
}

// folderAccentColor 将分组颜色名映射为当前护眼色板中的语义颜色
func folderAccentColor(p uikit.Palette, colorName string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(colorName)) {
	case "red":
		return p.Danger
	case "amber":
		return p.Warning
	case "green":
		return p.Success
	case "blue":
		return p.Accent
	case "purple":
		return p.Purple
	case "cyan":
		return p.Cyan
	default:
		return p.Accent
	}
}

// --- 1. 会话树业务操作方法 ---

func (a *Module) toggleSSHFolderExpanded(folderID string) {
	ws := a.sshWS
	folderID = strings.TrimSpace(folderID)
	if ws == nil || folderID == "" {
		return
	}
	a.touchSSHVaultActivity()
	if ws.folderExpanded == nil {
		ws.folderExpanded = map[string]bool{}
	}
	next := !ws.folderExpanded[folderID]
	ws.folderExpanded[folderID] = next
	for i := range ws.folders {
		if ws.folders[i].ID == folderID {
			ws.folders[i].Expanded = next
			break
		}
	}
	if !a.isDemo() && a.sshStorageReadOnlyErr() == "" && ws.store != nil {
		_ = ws.store.SetFolderExpanded(folderID, next)
	}
}

func (a *Module) setAllSSHFoldersExpanded(expanded bool) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	if ws.folderExpanded == nil {
		ws.folderExpanded = map[string]bool{}
	}
	for i := range ws.folders {
		ws.folders[i].Expanded = expanded
		ws.folderExpanded[ws.folders[i].ID] = expanded
	}
	if !a.isDemo() && a.sshStorageReadOnlyErr() == "" && ws.store != nil {
		_ = ws.store.SetAllFoldersExpanded(expanded)
	}
}

func (a *Module) moveSSHFolderDrop(srcID, targetParentID, anchorID string, insertAfter bool) {
	ws := a.sshWS
	srcID = strings.TrimSpace(srcID)
	targetParentID = strings.TrimSpace(targetParentID)
	anchorID = strings.TrimSpace(anchorID)
	if ws == nil || srcID == "" {
		return
	}
	a.touchSSHVaultActivity()
	if srcID == anchorID {
		return
	}
	if sshcore.IsFolderCycle(srcID, targetParentID, ws.folders) {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.T("t_err_ssh_folder_cycle"), "warning")
		return
	}
	if anchorID != "" && ws.treeSortMode != sshcore.TreeSortManual {
		ws.treeSortMode = sshcore.TreeSortManual
		a.sshCfg.TreeSortMode = string(sshcore.TreeSortManual)
		a.saveSSHConfigAsync()
	}

	if a.isDemo() {
		updated, err := sshcore.ReorderFoldersMemory(ws.folders, srcID, targetParentID, anchorID, insertAfter)
		if err != nil {
			a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "warning")
			return
		}
		ws.folders = updated
		if targetParentID != "" {
			ws.folderExpanded[targetParentID] = true
		}
		return
	}

	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
		return
	}
	if err := ws.store.MoveAndReorderFolder(srcID, targetParentID, anchorID, insertAfter); err != nil {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "warning")
		return
	}
	if targetParentID != "" {
		_ = ws.store.SetFolderExpanded(targetParentID, true)
	}
	a.reloadSSHStoreLocked()
	if targetParentID != "" {
		ws.folderExpanded[targetParentID] = true
	}
}

func (a *Module) moveSSHHostDrop(srcID, targetFolderID, anchorID string, insertAfter bool) {
	ws := a.sshWS
	srcID = strings.TrimSpace(srcID)
	targetFolderID = strings.TrimSpace(targetFolderID)
	anchorID = strings.TrimSpace(anchorID)
	if ws == nil || srcID == "" {
		return
	}
	a.touchSSHVaultActivity()
	if srcID == anchorID {
		return
	}
	if anchorID != "" && ws.treeSortMode != sshcore.TreeSortManual {
		ws.treeSortMode = sshcore.TreeSortManual
		a.sshCfg.TreeSortMode = string(sshcore.TreeSortManual)
		a.saveSSHConfigAsync()
	}

	if a.isDemo() {
		updated, err := sshcore.ReorderHostsMemory(ws.hosts, srcID, targetFolderID, anchorID, insertAfter)
		if err != nil {
			a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "warning")
			return
		}
		ws.hosts = updated
		if targetFolderID != "" {
			ws.folderExpanded[targetFolderID] = true
		}
		return
	}

	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
		return
	}
	if err := ws.store.MoveAndReorderHost(srcID, targetFolderID, anchorID, insertAfter); err != nil {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
		return
	}
	if targetFolderID != "" {
		_ = ws.store.SetFolderExpanded(targetFolderID, true)
	}
	a.reloadSSHStoreLocked()
	if targetFolderID != "" {
		ws.folderExpanded[targetFolderID] = true
	}
}

func (a *Module) stepSSHFolderOrder(folderID string, delta int) {
	ws := a.sshWS
	if ws == nil || folderID == "" || delta == 0 {
		return
	}
	var cur sshcore.Folder
	found := false
	for _, f := range ws.folders {
		if f.ID == folderID {
			cur = f
			found = true
			break
		}
	}
	if !found {
		return
	}
	var sibs []sshcore.Folder
	for _, f := range ws.folders {
		if f.ParentID == cur.ParentID {
			sibs = append(sibs, f)
		}
	}
	sibs = sshcore.SortFoldersSlice(sibs, sshcore.TreeSortManual)
	idx := -1
	for i, f := range sibs {
		if f.ID == folderID {
			idx = i
			break
		}
	}
	targetIdx := idx + delta
	if idx < 0 || targetIdx < 0 || targetIdx >= len(sibs) {
		return
	}
	a.moveSSHFolderDrop(folderID, cur.ParentID, sibs[targetIdx].ID, delta > 0)
}

func (a *Module) stepSSHHostOrder(hostID string, delta int) {
	ws := a.sshWS
	if ws == nil || hostID == "" || delta == 0 {
		return
	}
	cur, ok := a.findSSHHost(hostID)
	if !ok {
		return
	}
	var sibs []sshcore.HostProfile
	for _, h := range ws.hosts {
		if h.FolderID == cur.FolderID {
			sibs = append(sibs, h)
		}
	}
	sibs = sshcore.SortHostsSlice(sibs, sshcore.TreeSortManual, ws.activeHostIDs)
	idx := -1
	for i, h := range sibs {
		if h.ID == hostID {
			idx = i
			break
		}
	}
	targetIdx := idx + delta
	if idx < 0 || targetIdx < 0 || targetIdx >= len(sibs) {
		return
	}
	a.moveSSHHostDrop(hostID, cur.FolderID, sibs[targetIdx].ID, delta > 0)
}

func (a *Module) duplicateSSHHost(hostID string) {
	ws := a.sshWS
	hostID = strings.TrimSpace(hostID)
	if ws == nil || hostID == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	if a.isDemo() {
		updated, cloned, err := sshcore.DuplicateHostMemory(ws.hosts, hostID)
		if err != nil {
			a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
			return
		}
		ws.hosts = updated
		ws.selectedHostID = cloned.ID
		a.pushToast(i18n.T("t_ssh_toast_host_duplicated"), cloned.Name, "success")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
		return
	}
	cloned, err := ws.store.DuplicateHost(hostID)
	if err != nil {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
		return
	}
	a.reloadSSHStoreLocked()
	ws.selectedHostID = cloned.ID
	a.pushToast(i18n.T("t_ssh_toast_host_duplicated"), cloned.Name, "success")
}

func (a *Module) toggleSSHHostPinned(hostID string) {
	ws := a.sshWS
	hostID = strings.TrimSpace(hostID)
	if ws == nil || hostID == "" {
		return
	}
	a.touchSSHVaultActivity()
	idx := -1
	for i := range ws.hosts {
		if ws.hosts[i].ID == hostID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	next := !ws.hosts[idx].Pinned
	if a.isDemo() {
		ws.hosts[idx].Pinned = next
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
		return
	}
	if err := ws.store.SetHostPinned(hostID, next); err != nil {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
		return
	}
	a.reloadSSHStoreLocked()
}

func (a *Module) connectSSHFolderAll(folderID string, mode string, withBroadcast bool) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	hosts := sshcore.CollectFolderHostsRecursive(folderID, ws.folders, ws.hosts)
	if len(hosts) == 0 {
		a.pushToast(i18n.T("t_ssh_tree_empty_folder_hosts"), "", "info")
		return
	}
	targetTabIDs := make(map[string]bool, len(hosts))
	if mode == "grid" {
		openedPane := 0
		for _, h := range hosts {
			if h.EffectiveProtocol() == sshcore.ProtocolRDP {
				a.ConnectSSHHost(h, "", "")
				continue
			}
			var dir sshSplitDir
			if openedPane > 0 {
				if openedPane%2 == 1 {
					dir = splitHorizontal
				} else {
					dir = splitVertical
				}
			}
			if tabID := a.connectSSHHostReturningTabID(h, dir, ""); tabID != "" {
				targetTabIDs[tabID] = true
			}
			openedPane++
		}
	} else {
		for _, h := range hosts {
			if tabID := a.connectSSHHostReturningTabID(h, "", ""); tabID != "" {
				targetTabIDs[tabID] = true
			}
		}
	}
	if withBroadcast && len(targetTabIDs) > 0 {
		ws.broadcastAll = false
		ws.broadcastMembers = targetTabIDs
		ws.broadcastEnabled = true
	}
}

func (a *Module) testSSHFolderHostsAsync(folderID string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	hosts := sshcore.CollectFolderHostsRecursive(folderID, ws.folders, ws.hosts)
	if len(hosts) == 0 {
		a.pushToast(i18n.T("t_ssh_tree_empty_folder_hosts"), "", "info")
		return
	}
	a.testSSHHostsBatchAsync(hosts)
}

func (a *Module) testSSHHostsBatchAsync(targets []sshcore.HostProfile) {
	ws := a.sshWS
	if ws == nil || len(targets) == 0 {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	hostsCopy := append([]sshcore.HostProfile(nil), targets...)
	foldersSnap := append([]sshcore.Folder(nil), ws.folders...)
	if a.isDemo() {
		okCnt := 0
		for _, h := range hostsCopy {
			eff, _ := sshcore.ResolveEffectiveHost(h, foldersSnap)
			res := a.buildDemoConnTestResult(eff)
			res.HostID = h.ID
			ws.testResults[h.ID] = res
			if res.OK {
				okCnt++
			}
		}
		a.pushToast(i18n.T("t_ssh_toast_batch_test_done_demo"), i18n.Tf("t_ssh_toast_batch_test_summary", i18n.Args{"ok": okCnt, "total": len(hostsCopy)}), "success")
		return
	}

	for _, h := range hostsCopy {
		ws.testingHost[h.ID] = true
	}
	pool := ws.pool
	go func() {
		sem := make(chan struct{}, 4)
		doneCh := make(chan sshcore.ConnectionTestResult, len(hostsCopy))
		for _, h := range hostsCopy {
			hc := h
			sem <- struct{}{}
			go func() {
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				eff, _ := sshcore.ResolveEffectiveHost(hc, foldersSnap)
				res := pool.TestConnection(ctx, eff, false)
				res.HostID = hc.ID
				doneCh <- res
			}()
		}
		okCnt := 0
		for range hostsCopy {
			res := <-doneCh
			if res.OK {
				okCnt++
			}
			rCopy := res
			a.updateUI(func() {
				if a.sshWS != ws {
					return
				}
				delete(ws.testingHost, rCopy.HostID)
				ws.testResults[rCopy.HostID] = rCopy
			})
		}
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			kind := "success"
			if okCnt < len(hostsCopy) {
				kind = "warning"
			}
			a.pushToast(i18n.T("t_ssh_toast_batch_test_done"), i18n.Tf("t_ssh_toast_batch_test_summary", i18n.Args{"ok": okCnt, "total": len(hostsCopy)}), kind)
		})
	}()
}

func (a *Module) applySSHTreeSortMode(mode sshcore.TreeSortMode, permanent bool) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	switch mode {
	case sshcore.TreeSortManual, sshcore.TreeSortNameAsc, sshcore.TreeSortNameDesc, sshcore.TreeSortRecent, sshcore.TreeSortOnline:
	default:
		mode = sshcore.TreeSortManual
	}
	if permanent {
		if a.isDemo() {
			applyPermanentSortMemory(ws, mode)
		} else {
			if ro := a.sshStorageReadOnlyErr(); ro != "" {
				a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
				return
			}
			if err := ws.store.ApplyPermanentTreeSort(mode, ws.activeHostIDs); err != nil {
				a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
				return
			}
			a.reloadSSHStoreLocked()
		}
		a.pushToast(i18n.T("t_ssh_tree_sort_saved_toast"), sshTreeSortLabel(mode), "success")
	}
	ws.treeSortMode = mode
	a.sshCfg.TreeSortMode = string(mode)
	a.saveSSHConfigAsync()
}

func applyPermanentSortMemory(ws *sshWorkspaceState, mode sshcore.TreeSortMode) {
	fByParent := make(map[string][]sshcore.Folder)
	for _, f := range ws.folders {
		fByParent[f.ParentID] = append(fByParent[f.ParentID], f)
	}
	fOrd := make(map[string]int, len(ws.folders))
	for _, grp := range fByParent {
		for i, f := range sshcore.SortFoldersSlice(grp, mode) {
			fOrd[f.ID] = (i + 1) * 10
		}
	}
	for i := range ws.folders {
		if o, ok := fOrd[ws.folders[i].ID]; ok {
			ws.folders[i].SortOrder = o
		}
	}

	hByFolder := make(map[string][]sshcore.HostProfile)
	for _, h := range ws.hosts {
		hByFolder[h.FolderID] = append(hByFolder[h.FolderID], h)
	}
	hOrd := make(map[string]int, len(ws.hosts))
	for _, grp := range hByFolder {
		for i, h := range sshcore.SortHostsSlice(grp, mode, ws.activeHostIDs) {
			hOrd[h.ID] = (i + 1) * 10
		}
	}
	for i := range ws.hosts {
		if o, ok := hOrd[ws.hosts[i].ID]; ok {
			ws.hosts[i].SortOrder = o
		}
	}
}

func (a *Module) openMoveTargetModal(kind, srcID string, srcIDs []string, label string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	exclude := map[string]bool{}
	target := ""
	switch kind {
	case "folder":
		exclude = sshcore.FolderDescendantSet(srcID, ws.folders)
		for _, f := range ws.folders {
			if f.ID == srcID {
				target = f.ParentID
				break
			}
		}
	case "host":
		if h, ok := a.findSSHHost(srcID); ok {
			target = h.FolderID
		}
	}
	ws.moveTargetModal = sshMoveTargetModalState{
		Open:         true,
		Kind:         kind,
		SourceID:     srcID,
		SourceIDs:    append([]string(nil), srcIDs...),
		SourceLabel:  label,
		TargetFolder: target,
		ExcludeSet:   exclude,
	}
}

func (a *Module) commitMoveTargetModal() {
	ws := a.sshWS
	if ws == nil || !ws.moveTargetModal.Open {
		return
	}
	m := ws.moveTargetModal
	ws.moveTargetModal.Open = false

	switch m.Kind {
	case "folder":
		a.moveSSHFolderDrop(m.SourceID, m.TargetFolder, "", true)
	case "host":
		a.moveSSHHostDrop(m.SourceID, m.TargetFolder, "", true)
	case "hosts_batch":
		if len(m.SourceIDs) == 0 {
			return
		}
		if a.isDemo() {
			ws.hosts = sshcore.MoveHostsToFolderMemory(ws.hosts, m.SourceIDs, m.TargetFolder)
			if m.TargetFolder != "" {
				ws.folderExpanded[m.TargetFolder] = true
			}
			a.clearSelectedSSHHosts()
			a.pushToast(i18n.T("t_ssh_tree_batch_moved"), i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": len(m.SourceIDs)}), "success")
			return
		}
		if ro := a.sshStorageReadOnlyErr(); ro != "" {
			a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
			return
		}
		if err := ws.store.MoveHostsToFolder(m.SourceIDs, m.TargetFolder); err != nil {
			a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
			return
		}
		if m.TargetFolder != "" {
			_ = ws.store.SetFolderExpanded(m.TargetFolder, true)
		}
		a.reloadSSHStoreLocked()
		if m.TargetFolder != "" {
			ws.folderExpanded[m.TargetFolder] = true
		}
		a.clearSelectedSSHHosts()
		a.pushToast(i18n.T("t_ssh_tree_batch_moved"), i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": len(m.SourceIDs)}), "success")
	}
}

func (a *Module) cloneExternalSSHConfigHost(ext sshcore.ExternalSSHConfigHost) {
	var known []sshcore.HostProfile
	if a.sshWS != nil {
		known = a.sshWS.hosts
	}
	prof := sshcore.ConvertExternalSSHConfigToProfileWithHosts(ext, "", known)
	a.cloneProfileIntoManagedStore(prof)
}

func (a *Module) cloneProfileIntoManagedStore(prof sshcore.HostProfile) {
	_, _ = a.cloneProfileIntoManagedStoreReturning(prof, true)
}

func (a *Module) cloneProfileIntoManagedStoreReturning(prof sshcore.HostProfile, notify bool) (sshcore.HostProfile, bool) {
	ws := a.sshWS
	if ws == nil {
		return sshcore.HostProfile{}, false
	}
	a.touchSSHVaultActivity()
	prof.ID = ""
	if a.isDemo() {
		prof.ID = "demo-ssh-" + uuid.NewString()[:6]
		prof.SortOrder = (len(ws.hosts) + 1) * 10
		ws.hosts = append(ws.hosts, prof)
		ws.selectedHostID = prof.ID
		if notify {
			a.pushToast(i18n.T("t_ssh_toast_ext_cloned"), prof.Name, "success")
		}
		return prof, true
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
		return sshcore.HostProfile{}, false
	}
	saved, err := ws.store.SaveHost(prof)
	if err != nil {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
		return sshcore.HostProfile{}, false
	}
	a.reloadSSHStoreLocked()
	ws.selectedHostID = saved.ID
	if notify {
		a.pushToast(i18n.T("t_ssh_toast_ext_cloned"), saved.Name, "success")
	}
	return saved, true
}

func (a *Module) findSharedCatalogHost(id string) (sshcore.HostProfile, bool) {
	if a.sshWS == nil || a.sshWS.sharedCatalog == nil || strings.TrimSpace(id) == "" {
		return sshcore.HostProfile{}, false
	}
	for _, h := range a.sshWS.sharedCatalog.Hosts {
		if h.ID == id {
			return h, true
		}
	}
	return sshcore.HostProfile{}, false
}

func (a *Module) findMatchingLocalHost(target sshcore.HostProfile) (sshcore.HostProfile, bool) {
	if a.sshWS == nil {
		return sshcore.HostProfile{}, false
	}
	tHost := strings.TrimSpace(target.Host)
	tPort := target.EffectivePort()
	tUser := strings.TrimSpace(target.User)
	tName := strings.TrimSpace(target.Name)
	for _, h := range a.sshWS.hosts {
		if tHost != "" && strings.EqualFold(strings.TrimSpace(h.Host), tHost) && h.EffectivePort() == tPort {
			if tUser == "" || strings.EqualFold(strings.TrimSpace(h.User), tUser) {
				return h, true
			}
		}
	}
	for _, h := range a.sshWS.hosts {
		if tName != "" && strings.EqualFold(strings.TrimSpace(h.Name), tName) &&
			(tHost == "" || strings.EqualFold(strings.TrimSpace(h.Host), tHost)) {
			return h, true
		}
	}
	return sshcore.HostProfile{}, false
}

func formatSSHJumpSpec(h sshcore.HostProfile) string {
	host := strings.TrimSpace(h.Host)
	if host == "" {
		return ""
	}
	spec := host
	if user := strings.TrimSpace(h.User); user != "" {
		spec = user + "@" + spec
	}
	if port := h.EffectivePort(); port != 22 {
		spec = fmt.Sprintf("%s:%d", spec, port)
	}
	return spec
}

func buildSharedJumpProxyCommand(hops []sshcore.HostProfile) string {
	if len(hops) == 0 {
		return ""
	}
	last := hops[len(hops)-1]
	if strings.TrimSpace(last.Host) == "" {
		return ""
	}
	args := []string{"ssh", "-W", "%h:%p"}
	if len(hops) > 1 {
		var prevSpecs []string
		for _, hp := range hops[:len(hops)-1] {
			if sp := formatSSHJumpSpec(hp); sp != "" {
				prevSpecs = append(prevSpecs, sp)
			}
		}
		if len(prevSpecs) > 0 {
			args = append(args, "-J", strings.Join(prevSpecs, ","))
		}
	}
	if kp := strings.TrimSpace(last.KeyPath); kp != "" {
		if strings.ContainsAny(kp, " \t") {
			args = append(args, "-i", fmt.Sprintf("%q", kp))
		} else {
			args = append(args, "-i", kp)
		}
	}
	if port := last.EffectivePort(); port != 22 {
		args = append(args, "-p", fmt.Sprintf("%d", port))
	}
	dest := strings.TrimSpace(last.Host)
	if user := strings.TrimSpace(last.User); user != "" {
		dest = user + "@" + dest
	}
	args = append(args, dest)
	return strings.Join(args, " ")
}

// resolveSharedCatalogHost resolves shared folder defaults and shared jump hosts onto a standalone profile.
func (a *Module) resolveSharedCatalogHost(sc sshcore.HostProfile) sshcore.HostProfile {
	ws := a.sshWS
	if ws == nil || ws.sharedCatalog == nil {
		return sc
	}
	sharedFolders := ws.sharedCatalog.Folders
	eff, _ := sshcore.ResolveEffectiveHost(sc, sharedFolders)
	eff.FolderID = ""
	eff.InheritFolderDefaults = false

	jid := strings.TrimSpace(eff.JumpHostID)
	if jid == "" {
		return eff
	}
	if _, ok := a.findSSHHost(jid); ok {
		return eff
	}
	shJump, ok := a.findSharedCatalogHost(jid)
	if !ok {
		return eff
	}
	jumpEff, _ := sshcore.ResolveEffectiveHost(shJump, sharedFolders)
	if localMatch, matched := a.findMatchingLocalHost(jumpEff); matched {
		eff.JumpHostID = localMatch.ID
		return eff
	}

	// Collect shared jump chain from immediate hop outwards (cycle-guarded), then reverse to outer -> inner.
	visited := map[string]bool{}
	if sc.ID != "" {
		visited[sc.ID] = true
	}
	var chain []sshcore.HostProfile
	curID := jid
	for curID != "" && !visited[curID] {
		visited[curID] = true
		hopRaw, found := a.findSharedCatalogHost(curID)
		if !found {
			break
		}
		hopEff, _ := sshcore.ResolveEffectiveHost(hopRaw, sharedFolders)
		chain = append(chain, hopEff)
		nextID := strings.TrimSpace(hopEff.JumpHostID)
		if nextID == "" {
			break
		}
		if localNext, okLocal := a.findSSHHost(nextID); okLocal {
			localEff, _ := sshcore.ResolveEffectiveHost(localNext, ws.folders)
			chain = append(chain, localEff)
			break
		}
		curID = nextID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	eff.JumpHostID = ""
	if proxyCmd := buildSharedJumpProxyCommand(chain); proxyCmd != "" && (eff.ProxyType == "" || eff.ProxyType == sshcore.ProxyNone) {
		eff.ProxyType = sshcore.ProxyCommand
		eff.ProxyCommand = proxyCmd
	}
	return eff
}

func (a *Module) connectSharedCatalogHost(sc sshcore.HostProfile) {
	resolved := a.resolveSharedCatalogHost(sc)
	a.ConnectSSHHost(resolved, "", "")
}

func (a *Module) cloneSharedCatalogHost(sc sshcore.HostProfile) (sshcore.HostProfile, bool) {
	return a.cloneSharedCatalogHostRecursive(sc, map[string]bool{}, true)
}

func (a *Module) cloneSharedCatalogHostRecursive(sc sshcore.HostProfile, visited map[string]bool, notify bool) (sshcore.HostProfile, bool) {
	ws := a.sshWS
	if ws == nil {
		return sshcore.HostProfile{}, false
	}
	if sc.ID != "" {
		visited[sc.ID] = true
	}
	var sharedFolders []sshcore.Folder
	if ws.sharedCatalog != nil {
		sharedFolders = ws.sharedCatalog.Folders
	}
	eff, _ := sshcore.ResolveEffectiveHost(sc, sharedFolders)
	eff.FolderID = ""
	eff.InheritFolderDefaults = false

	if jid := strings.TrimSpace(eff.JumpHostID); jid != "" {
		if _, ok := a.findSSHHost(jid); !ok {
			if shJump, found := a.findSharedCatalogHost(jid); found {
				jumpEff, _ := sshcore.ResolveEffectiveHost(shJump, sharedFolders)
				if localMatch, matched := a.findMatchingLocalHost(jumpEff); matched {
					eff.JumpHostID = localMatch.ID
				} else if !visited[shJump.ID] {
					if clonedJump, ok := a.cloneSharedCatalogHostRecursive(shJump, visited, false); ok {
						eff.JumpHostID = clonedJump.ID
					} else {
						eff.JumpHostID = ""
					}
				} else {
					eff.JumpHostID = ""
				}
			} else {
				eff.JumpHostID = ""
			}
		}
	}
	return a.cloneProfileIntoManagedStoreReturning(eff, notify)
}

func (a *Module) refreshLocalSSHConfigAsync() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.isDemo() {
		a.pushToast(i18n.T("t_ssh_toast_ext_refreshed"), i18n.Tf("t_ssh_toast_ext_refreshed_desc", i18n.Args{"count": len(ws.extSSHHosts)}), "info")
		return
	}
	if ws.sshCfgWatcher == nil {
		ws.sshCfgWatcher = sshcore.NewSSHConfigWatcher("")
	}
	watcher := ws.sshCfgWatcher
	go func() {
		hosts, _, err := watcher.RefreshIfChanged()
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			if err != nil {
				a.pushToast(i18n.T("t_ssh_toast_ext_refreshed"), i18n.FormatError(err), "error")
				return
			}
			ws.extSSHHosts = hosts
			a.pushToast(i18n.T("t_ssh_toast_ext_refreshed"), i18n.Tf("t_ssh_toast_ext_refreshed_desc", i18n.Args{"count": len(hosts)}), "success")
		})
	}()
}

func (a *Module) pickSharedSessionsFile() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.isDemo() || a.disableDesktop() {
		if ws.sharedCatalog == nil {
			ws.sharedCatalog = &sshcore.SharedSessionCatalog{
				Name:     "Team Infra (Demo)",
				ReadOnly: true,
				Hosts: []sshcore.HostProfile{
					{ID: "shared-demo-1", Name: "shared-k8s-ctrl", Protocol: sshcore.ProtocolSSH, Host: "10.88.0.10", Port: 22, User: "ops"},
				},
			}
		}
		ws.sharedExpanded = true
		a.pushToast(i18n.T("t_ssh_toast_shared_loaded"), ws.sharedCatalog.Name, "success")
		return
	}
	title := i18n.T("t_ssh_dialog_pick_shared_file")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win(),
			Title:  title,
			Filters: []mygo.FileFilter{
				{Name: "JSON / YAML", Extensions: []string{"json", "yaml", "yml"}},
			},
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		cat, lerr := sshcore.LoadSharedSessionsFile(chosen)
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			if lerr != nil {
				a.pushToast(i18n.T("t_ssh_toast_shared_load_failed"), i18n.FormatError(lerr), "error")
				return
			}
			ws.sharedCatalog = cat
			ws.sharedExpanded = true
			a.sshCfg.SharedSessionsPath = chosen
			a.saveSSHConfigAsync()
			a.pushToast(i18n.T("t_ssh_toast_shared_loaded"), cat.Name, "success")
		})
	}()
}

func (a *Module) exportSharedSessionsFile() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	foldersCopy := append([]sshcore.Folder(nil), ws.folders...)
	hostsCopy := append([]sshcore.HostProfile(nil), ws.hosts...)
	data, err := sshcore.ExportSharedSessionsJSON(foldersCopy, hostsCopy, "AgentDeck Shared Sessions")
	if err != nil {
		a.pushToast(i18n.T("t_ssh_toast_shared_export_failed"), i18n.FormatError(err), "error")
		return
	}
	if a.isDemo() || a.disableDesktop() {
		a.pushToast(i18n.T("t_ssh_toast_shared_exported"), fmt.Sprintf("agentdeck_shared_sessions.json (%d B)", len(data)), "success")
		return
	}
	title := i18n.T("t_ssh_dialog_save_shared_file")
	go func() {
		dest, serr := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.win(),
			Title:       title,
			DefaultPath: "agentdeck_shared_sessions.json",
			Filters: []mygo.FileFilter{
				{Name: "JSON", Extensions: []string{"json"}},
			},
		})
		if serr != nil || strings.TrimSpace(dest) == "" {
			return
		}
		if werr := os.WriteFile(dest, data, 0o644); werr != nil {
			a.updateUI(func() {
				a.pushToast(i18n.T("t_ssh_toast_shared_export_failed"), werr.Error(), "error")
			})
			return
		}
		a.updateUI(func() {
			a.pushToast(i18n.T("t_ssh_toast_shared_exported"), dest, "success")
		})
	}()
}

func (a *Module) toggleSelectSSHHost(hostID string, multi bool) {
	ws := a.sshWS
	hostID = strings.TrimSpace(hostID)
	if ws == nil || hostID == "" {
		return
	}
	a.touchSSHVaultActivity()
	if ws.selectedHostIDs == nil {
		ws.selectedHostIDs = map[string]bool{}
	}
	if !multi {
		wasOnly := len(ws.selectedHostIDs) == 1 && ws.selectedHostIDs[hostID]
		clear(ws.selectedHostIDs)
		if !wasOnly {
			ws.selectedHostIDs[hostID] = true
		}
	} else {
		if ws.selectedHostIDs[hostID] {
			delete(ws.selectedHostIDs, hostID)
		} else {
			ws.selectedHostIDs[hostID] = true
		}
	}
	ws.selectedHostID = hostID
	ws.lastClickedHostID = hostID
}

func (a *Module) selectSSHHostRange(toHostID string, visibleOrder []string) {
	ws := a.sshWS
	if ws == nil || toHostID == "" {
		return
	}
	a.touchSSHVaultActivity()
	if ws.selectedHostIDs == nil {
		ws.selectedHostIDs = map[string]bool{}
	}
	anchor := ws.lastClickedHostID
	if anchor == "" {
		a.toggleSelectSSHHost(toHostID, true)
		return
	}
	startIdx, endIdx := -1, -1
	for i, id := range visibleOrder {
		if id == anchor {
			startIdx = i
		}
		if id == toHostID {
			endIdx = i
		}
	}
	if startIdx < 0 || endIdx < 0 {
		a.toggleSelectSSHHost(toHostID, true)
		return
	}
	if startIdx > endIdx {
		startIdx, endIdx = endIdx, startIdx
	}
	for i := startIdx; i <= endIdx; i++ {
		ws.selectedHostIDs[visibleOrder[i]] = true
	}
	ws.selectedHostID = toHostID
}

func (a *Module) clearSelectedSSHHosts() {
	if a.sshWS == nil || a.sshWS.selectedHostIDs == nil {
		return
	}
	clear(a.sshWS.selectedHostIDs)
}

func (a *Module) selectedSSHHostIDList() []string {
	ws := a.sshWS
	if ws == nil || len(ws.selectedHostIDs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(ws.selectedHostIDs))
	for _, h := range ws.hosts {
		if ws.selectedHostIDs[h.ID] {
			ids = append(ids, h.ID)
		}
	}
	return ids
}

func (a *Module) connectSelectedSSHHosts(withBroadcast bool) {
	ws := a.sshWS
	if ws == nil || len(ws.selectedHostIDs) == 0 {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	var targets []sshcore.HostProfile
	for _, h := range ws.hosts {
		if ws.selectedHostIDs[h.ID] {
			targets = append(targets, h)
		}
	}
	if len(targets) == 0 {
		return
	}
	if withBroadcast {
		targetTabIDs := make(map[string]bool, len(targets))
		openedPane := 0
		for _, h := range targets {
			if h.EffectiveProtocol() == sshcore.ProtocolRDP {
				a.ConnectSSHHost(h, "", "")
				continue
			}
			var dir sshSplitDir
			if openedPane > 0 {
				if openedPane%2 == 1 {
					dir = splitHorizontal
				} else {
					dir = splitVertical
				}
			}
			if tabID := a.connectSSHHostReturningTabID(h, dir, ""); tabID != "" {
				targetTabIDs[tabID] = true
			}
			openedPane++
		}
		if len(targetTabIDs) > 0 {
			ws.broadcastAll = false
			ws.broadcastMembers = targetTabIDs
			ws.broadcastEnabled = true
		}
	} else {
		for _, h := range targets {
			a.ConnectSSHHost(h, "", "")
		}
	}
	a.clearSelectedSSHHosts()
}

func (a *Module) deleteSelectedSSHHosts() {
	ws := a.sshWS
	if ws == nil || len(ws.selectedHostIDs) == 0 {
		return
	}
	ids := a.selectedSSHHostIDList()
	if len(ids) == 0 {
		a.clearSelectedSSHHosts()
		return
	}
	if a.isDemo() {
		delSet := make(map[string]bool, len(ids))
		for _, id := range ids {
			delSet[id] = true
			delete(ws.activeHostIDs, id)
		}
		next := make([]sshcore.HostProfile, 0, len(ws.hosts))
		for _, h := range ws.hosts {
			if !delSet[h.ID] {
				next = append(next, h)
			}
		}
		ws.hosts = next
		if delSet[ws.selectedHostID] {
			ws.selectedHostID = ""
		}
		a.clearSelectedSSHHosts()
		a.pushToast(i18n.T("t_ssh_tree_batch_deleted"), i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": len(ids)}), "info")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_toast_host_delete_failed"), ro, "error")
		return
	}
	for _, id := range ids {
		if err := ws.store.DeleteHost(id); err != nil {
			a.pushToast(i18n.T("t_ssh_toast_host_delete_failed"), i18n.FormatError(err), "error")
			a.reloadSSHStoreLocked()
			return
		}
	}
	a.clearSelectedSSHHosts()
	a.reloadSSHStoreLocked()
	a.pushToast(i18n.T("t_ssh_tree_batch_deleted"), i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": len(ids)}), "info")
}

func (a *Module) startInlineRenameFolder(f sshcore.Folder) {
	if a.sshWS == nil || f.ID == "" {
		return
	}
	a.sshWS.inlineRenameFolderID = f.ID
	a.sshWS.inlineRenameText = f.Name
}

func (a *Module) commitInlineRenameFolder() {
	ws := a.sshWS
	if ws == nil || ws.inlineRenameFolderID == "" {
		return
	}
	fid := ws.inlineRenameFolderID
	newName := strings.TrimSpace(ws.inlineRenameText)
	ws.inlineRenameFolderID = ""
	ws.inlineRenameText = ""
	if newName == "" {
		return
	}
	idx := -1
	for i := range ws.folders {
		if ws.folders[i].ID == fid {
			idx = i
			break
		}
	}
	if idx < 0 || ws.folders[idx].Name == newName {
		return
	}
	if a.isDemo() {
		ws.folders[idx].Name = newName
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
		return
	}
	updated := ws.folders[idx]
	updated.Name = newName
	if _, err := ws.store.SaveFolder(updated); err != nil {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
		return
	}
	a.reloadSSHStoreLocked()
}

// orderedSSHFoldersForSelect 按嵌套树顺序展开全部可选文件夹（支持排除指定集合，带防环保护）
func (a *Module) orderedSSHFoldersForSelect(exclude map[string]bool) []sshcore.Folder {
	ws := a.sshWS
	if ws == nil || len(ws.folders) == 0 {
		return nil
	}
	byParent := make(map[string][]sshcore.Folder)
	for _, f := range ws.folders {
		byParent[f.ParentID] = append(byParent[f.ParentID], f)
	}
	for pid := range byParent {
		byParent[pid] = sshcore.SortFoldersSlice(byParent[pid], sshcore.TreeSortManual)
	}
	out := make([]sshcore.Folder, 0, len(ws.folders))
	visited := make(map[string]bool, len(ws.folders))
	var walk func(pid string)
	walk = func(pid string) {
		for _, f := range byParent[pid] {
			if visited[f.ID] {
				continue
			}
			visited[f.ID] = true
			if !exclude[f.ID] {
				out = append(out, f)
			}
			walk(f.ID)
		}
	}
	walk("")
	// 兜底：若有孤儿父级目录也一并列出
	for _, f := range sshcore.SortFoldersSlice(ws.folders, sshcore.TreeSortManual) {
		if !visited[f.ID] && !exclude[f.ID] {
			out = append(out, f)
		}
	}
	return out
}

// --- 2. 完整树面板渲染 renderSSHSessionTreePanelV2 ---

func sshTreeSortLabel(mode sshcore.TreeSortMode) string {
	switch mode {
	case sshcore.TreeSortNameAsc:
		return i18n.T("t_ssh_tree_sort_name_asc")
	case sshcore.TreeSortNameDesc:
		return i18n.T("t_ssh_tree_sort_name_desc")
	case sshcore.TreeSortRecent:
		return i18n.T("t_ssh_tree_sort_recent")
	case sshcore.TreeSortOnline:
		return i18n.T("t_ssh_tree_sort_online")
	default:
		return i18n.T("t_ssh_tree_sort_manual")
	}
}

func nextSSHTreeSortMode(cur sshcore.TreeSortMode) sshcore.TreeSortMode {
	switch cur {
	case sshcore.TreeSortManual:
		return sshcore.TreeSortNameAsc
	case sshcore.TreeSortNameAsc:
		return sshcore.TreeSortNameDesc
	case sshcore.TreeSortNameDesc:
		return sshcore.TreeSortRecent
	case sshcore.TreeSortRecent:
		return sshcore.TreeSortOnline
	default:
		return sshcore.TreeSortManual
	}
}

func sshProtocolShortBadge(proto sshcore.HostProtocol) string {
	switch proto {
	case sshcore.ProtocolSerial:
		return "SER"
	case sshcore.ProtocolTelnet:
		return "TEL"
	case sshcore.ProtocolRDP:
		return "RDP"
	case sshcore.ProtocolDocker:
		return "DKR"
	case sshcore.ProtocolK8s:
		return "K8S"
	default:
		return ""
	}
}

func (a *Module) sshHostMatchesTreeFilter(h, eff sshcore.HostProfile, globalQ, treeQ, quickFilter string) bool {
	ws := a.sshWS
	switch quickFilter {
	case "online":
		if !ws.activeHostIDs[h.ID] {
			return false
		}
	case "pinned":
		if !h.Pinned {
			return false
		}
	case "prod":
		if !strings.EqualFold(eff.EnvTier, "prod") {
			return false
		}
	}
	hay := strings.ToLower(h.Name + " " + h.Host + " " + eff.User + " " + h.Notes + " " + string(h.EffectiveProtocol()) + " " + strings.Join(h.Tags, " "))
	if globalQ != "" && !strings.Contains(hay, globalQ) {
		return false
	}
	if treeQ != "" && !strings.Contains(hay, treeQ) {
		return false
	}
	return true
}

func (a *Module) countHostsInFolderRecursiveV2(folderID, globalQ, treeQ, quickFilter string, visited map[string]bool) int {
	if visited == nil {
		visited = map[string]bool{}
	}
	if visited[folderID] {
		return 0
	}
	visited[folderID] = true
	defer delete(visited, folderID)
	ws := a.sshWS
	n := 0
	for _, h := range ws.hosts {
		if h.FolderID != folderID {
			continue
		}
		eff, _ := sshcore.ResolveEffectiveHost(h, ws.folders)
		if !a.sshHostMatchesTreeFilter(h, eff, globalQ, treeQ, quickFilter) {
			continue
		}
		n++
	}
	for _, f := range ws.folders {
		if f.ParentID == folderID {
			n += a.countHostsInFolderRecursiveV2(f.ID, globalQ, treeQ, quickFilter, visited)
		}
	}
	return n
}

func (a *Module) renderSSHSessionTreePanelV2(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	globalQ := strings.ToLower(strings.TrimSpace(a.searchQuery()))
	if a.activeModule() != host.ModuleSSH {
		globalQ = ""
	}
	treeQ := strings.ToLower(strings.TrimSpace(ws.treeFilter))
	quickF := firstNonEmpty(ws.treeQuickFilter, "all")

	anyDragging := false
	hoverFoldThisFrame := ""
	visibleHostIDs := make([]string, 0, len(ws.hosts))

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// 1. 顶部快速连接栏（支持 user@host:port 回车直连，强制 LTR）
		ui.Row(c).Padding(7, 8, 5, 8).Gap(5).Shrink(0).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 7).Gap(5).Radius(7).Direction(ui.LeftToRight).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconBolt).Size(11.5, 11.5).TextColor(p.Accent).Shrink(0)
				inp := ui.TextInputBase(c.Key("ssh-quick-conn"), &ws.quickConnectText).Grow(1).MinWidth(0).
					FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).
					Placeholder(i18n.T("t_ssh_quick_connect_placeholder")).Label(i18n.T("t_ssh_quick_connect_label"))
				if inp.Shortcut(0, ui.KeyEnter) {
					a.QuickConnectSSH(ws.quickConnectText)
					ws.quickConnectText = ""
				}
			})
			goBtn := ui.ButtonBase(c.Key("ssh-quick-go")).Height(28).Padding(0, 9).Radius(7).
				Center().Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_quick_connect_go")).Shrink(0)
			if goBtn.Hovered() {
				goBtn.Background(p.AccentHover)
			} else {
				goBtn.Background(p.Accent)
			}
			goBtn.Children(func() {
				ui.Text(c, i18n.T("t_ssh_quick_connect_go")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.AccentText).SingleLine()
			})
			if goBtn.Clicked() {
				a.QuickConnectSSH(ws.quickConnectText)
				ws.quickConnectText = ""
			}
		})

		// 2. 操作条：新建主机 / 新建分组 / 密钥库 / 宏 / 文件分享 / 导入 / 导出 / 测速 + 锁屏状态
		ui.Row(c).Padding(0, 8, 6, 8).Gap(4).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
			if a.renderSSHTinyBtn(c, p, "ssh-add-host", uikit.IconPlus, i18n.T("t_ssh_action_add_host"), false) {
				a.openNewHostModal("")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-add-folder", uikit.IconFolderPlus, i18n.T("t_ssh_action_add_folder"), false) {
				a.openNewFolderModal("")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-key-vault", uikit.IconKey, i18n.T("t_ssh_action_key_vault"), ws.keyVaultModal.Open) {
				a.openKeyVaultModal()
			}
			if a.renderSSHTinyBtn(c, p, "ssh-macros", uikit.IconBolt, i18n.T("t_ssh_action_macros"), ws.macroModal.Open) {
				a.openMacroModal()
			}
			if a.renderSSHTinyBtn(c, p, "ssh-http-share", uikit.IconGlobe, i18n.T("t_ssh_action_http_share"), ws.httpShareModal.Open) {
				a.openHTTPShareModal()
			}
			if a.renderSSHTinyBtn(c, p, "ssh-import", uikit.IconDownload, i18n.T("t_ssh_action_import"), false) {
				a.openSSHImportModal("paste")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-export", uikit.IconUpload, i18n.T("t_ssh_action_export"), false) {
				a.openSSHExportModal(sshcore.ExportFormatURI)
			}
			probeLbl := i18n.T("t_ssh_action_probe_all")
			if ws.batchTesting {
				probeLbl = i18n.T("t_ssh_action_probing")
			}
			if a.renderSSHTinyBtn(c, p, "ssh-probe-all", uikit.IconMonitor, probeLbl, ws.batchTesting) {
				a.testAllHostsAsync()
			}
			// 锁屏状态按钮
			a.renderSSHVaultLockTreeBtn(c, p)
			ui.Spacer(c)
			ui.Textf(c, "%d", len(ws.hosts)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		})

		// 3. 独立树过滤框 + 排序循环按钮 + 全部展开/折叠
		ui.Column(c).Padding(0, 8, 6, 8).Gap(5).Shrink(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Height(25).Padding(0, 6).Gap(4).Radius(6).
					Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconSearch).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
					ui.TextInputBase(c.Key("ssh-tree-filter"), &ws.treeFilter).Grow(1).MinWidth(0).
						FontSize(p.FS(11)).TextColor(p.Text).
						Placeholder(i18n.T("t_ssh_tree_filter_placeholder")).Label(i18n.T("t_ssh_tree_filter_label"))
					if ws.treeFilter != "" {
						clr := ui.ButtonBase(c.Key("ssh-tree-filter-clr")).Size(15, 15).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_action_close"))
						clr.Children(func() {
							ui.Icon(c, uikit.IconClose).Size(9.5, 9.5).TextColor(p.TextMuted)
						})
						if clr.Clicked() {
							ws.treeFilter = ""
						}
					}
				})

				// 排序循环按钮（左键循环，右键含永久保存当前排序）
				sortActive := ws.treeSortMode != sshcore.TreeSortManual
				sortLbl := sshTreeSortLabel(ws.treeSortMode)
				sortBtn := ui.ButtonBase(c.Key("ssh-tree-sort")).Height(25).Padding(0, 7).Radius(6).
					AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Label(sortLbl).Shrink(0)
				if sortActive {
					sortBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
				} else if sortBtn.Hovered() {
					sortBtn.Background(p.CardHover).Border(1, p.BorderStrong)
				} else {
					sortBtn.Background(p.Card).Border(1, p.Border)
				}
				sortFg := p.TextSecondary
				if sortActive {
					sortFg = p.Accent
				}
				sortBtn.Children(func() {
					ui.Icon(c, uikit.IconSliders).Size(10.5, 10.5).TextColor(sortFg).Shrink(0)
					ui.Text(c, sortLbl).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(sortFg).SingleLine()
				})
				if sortBtn.Clicked() {
					a.applySSHTreeSortMode(nextSSHTreeSortMode(ws.treeSortMode), false)
				}
				sortBtn.ContextMenu(func(m *ui.Menu) {
					modes := []sshcore.TreeSortMode{
						sshcore.TreeSortManual,
						sshcore.TreeSortNameAsc,
						sshcore.TreeSortNameDesc,
						sshcore.TreeSortRecent,
						sshcore.TreeSortOnline,
					}
					for _, md := range modes {
						mc := md
						prefix := "   "
						if ws.treeSortMode == mc {
							prefix = "✓ "
						}
						if m.Item(prefix + sshTreeSortLabel(mc)).Chosen() {
							a.applySSHTreeSortMode(mc, false)
						}
					}
					m.Separator()
					if m.Item(i18n.T("t_ssh_tree_sort_save_permanent")).Chosen() {
						a.applySSHTreeSortMode(ws.treeSortMode, true)
					}
				})
			})

			// 紧凑筛选芯片（全部 / 在线 / 收藏 / PROD）+ 全部展开 / 全部折叠
			ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				chips := []struct {
					id    string
					label string
				}{
					{"all", i18n.T("t_ssh_tree_chip_all")},
					{"online", i18n.T("t_ssh_tree_chip_online")},
					{"pinned", i18n.T("t_ssh_tree_chip_pinned")},
					{"prod", "PROD"},
				}
				for _, ch := range chips {
					if a.renderSSHTreeMiniChip(c, p, "qf-"+ch.id, ch.label, quickF == ch.id) {
						ws.treeQuickFilter = ch.id
					}
				}
				ui.Spacer(c)
				if a.renderSSHTreeMiniChip(c, p, "exp-all", i18n.T("t_ssh_tree_expand_all"), false) {
					a.setAllSSHFoldersExpanded(true)
				}
				if a.renderSSHTreeMiniChip(c, p, "col-all", i18n.T("t_ssh_tree_collapse_all"), false) {
					a.setAllSSHFoldersExpanded(false)
				}
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		// 4. 滚动区：收藏分组 + 最近分组 + 三段精准拖拽嵌套树 + 移至根目录放置区 + 只读订阅区
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(5, 6, 8, 6).Gap(2).Children(func() {
				// 4.1 收藏（星标）折叠分组
				a.renderSSHFavoritesSection(c, p, globalQ, treeQ, quickF)

				// 4.2 最近连接折叠分组（前 5 台）
				a.renderSSHRecentSection(c, p, globalQ, treeQ, quickF)

				// 4.3 层级托管会话树主体
				if len(ws.hosts) == 0 && len(ws.folders) == 0 {
					ui.Column(c).FillWidth().Padding(20, 12).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSSH).Size(24, 24).TextColor(p.TextMuted)
						ui.Text(c, i18n.T("t_ssh_empty_no_hosts_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_ssh_empty_no_hosts_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
					})
				} else {
					a.renderSSHFolderBranchV2(c, p, "", 0, map[string]bool{}, globalQ, treeQ, quickF, &visibleHostIDs, &anyDragging, &hoverFoldThisFrame)
				}

				// 4.4 底部「移至根目录」放置区
				a.renderSSHRootDropZone(c, p)

				// 4.5 树底只读订阅区（~/.ssh/config + 团队共享清单）
				a.renderSSHReadOnlySubscriptions(c, p, globalQ, treeQ)
			})
		})

		// 5. 底部多选批量操作条（当选中主机数 > 0 时显示）
		if len(ws.selectedHostIDs) > 0 {
			a.renderSSHBatchActionBar(c, p)
		}

		// 6. 底部快捷运维 / AI Agent 命令片段区
		a.renderSSHSnippetsFooterV2(c, p)
	})

	// 同步本帧拖拽与自动展开状态（延迟 1 帧释放 isDraggingTree，确保右侧画布收到 Drop）
	setSSHTreeDraggingThisFrame(ws, anyDragging)
	if anyDragging {
		ws.isDraggingTree = true
	}
	if hoverFoldThisFrame == "" {
		ws.dragHoverFolderID = ""
		ws.dragHoverSince = time.Time{}
		clearDragAutoExpandWakeup(ws)
	}
}

func (a *Module) renderSSHVaultLockTreeBtn(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	locked := ws.vaultLock != nil && ws.vaultLock.IsLocked()
	enabled := ws.vaultLock != nil && ws.vaultLock.IsEnabled()

	lbl := i18n.T("t_ssh_vault_btn_setup")
	ic := iconSSHUnlock
	if locked {
		lbl = i18n.T("t_ssh_vault_btn_locked")
		ic = iconSSHLock
	} else if enabled {
		lbl = i18n.T("t_ssh_vault_btn_lock")
		ic = iconSSHLock
	}

	btn := ui.ButtonBase(c.Key("st-ssh-vault-lock")).Height(24).Padding(0, 7).Radius(6).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(lbl).Shrink(0)
	fg := p.TextSecondary
	if locked {
		btn.Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.55))
		fg = p.Warning
	} else if enabled {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
		fg = p.Accent
	} else if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	btn.Children(func() {
		ui.Icon(c, ic).Size(11.5, 11.5).TextColor(fg).Shrink(0)
		ui.Text(c, lbl).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	if btn.Clicked() {
		if locked {
			a.openVaultUnlockModal()
		} else if enabled {
			a.lockVaultNow()
		} else {
			a.openVaultSetupModal()
		}
	}
	btn.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("t_ssh_vault_menu_manage")).Chosen() {
			a.openVaultSetupModal()
		}
		if enabled && !locked {
			if m.Item(i18n.T("t_ssh_vault_btn_lock")).Chosen() {
				a.lockVaultNow()
			}
		}
	})
}

func (a *Module) renderSSHTreeMiniChip(c *ui.Context, p uikit.Palette, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key("tmc-"+key)).Height(21).Padding(0, 6).Radius(5).
		Center().Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (a *Module) renderSSHFavoritesSection(c *ui.Context, p uikit.Palette, globalQ, treeQ, quickF string) {
	ws := a.sshWS
	var pinned []sshcore.HostProfile
	for _, h := range ws.hosts {
		if !h.Pinned {
			continue
		}
		eff, _ := sshcore.ResolveEffectiveHost(h, ws.folders)
		if !a.sshHostMatchesTreeFilter(h, eff, globalQ, treeQ, quickF) {
			continue
		}
		pinned = append(pinned, h)
	}
	if len(pinned) == 0 {
		return
	}
	pinned = sshcore.SortHostsSlice(pinned, ws.treeSortMode, ws.activeHostIDs)

	hdr := ui.ButtonBase(c.Key("ssh-sec-fav")).FillWidth().Height(24).Padding(0, 6).Radius(6).
		Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_tree_section_favorites"))
	if hdr.Hovered() {
		hdr.Background(p.SurfaceSub)
	}
	hdr.Children(func() {
		chev := uikit.IconChevronRight
		if ws.favoritesExpanded {
			chev = uikit.IconChevronDown
		}
		ui.Icon(c, chev).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
		ui.Icon(c, iconSSHStarFilled).Size(11, 11).TextColor(p.Warning).Shrink(0)
		ui.Text(c, i18n.T("t_ssh_tree_section_favorites")).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.TextSecondary).Grow(1).SingleLine()
		ui.Textf(c, "%d", len(pinned)).FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
	})
	if hdr.Clicked() {
		ws.favoritesExpanded = !ws.favoritesExpanded
	}
	if !ws.favoritesExpanded {
		return
	}
	for _, h := range pinned {
		hc := h
		eff, _ := sshcore.ResolveEffectiveHost(hc, ws.folders)
		online := ws.activeHostIDs[hc.ID]
		row := ui.ButtonBase(c.Key("ssh-fav-h-"+hc.ID)).FillWidth().Height(25).Padding(0, 6).PaddingStart(20).Radius(6).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(hc.Name)
		if ws.selectedHostID == hc.ID {
			row.Background(p.CardSelected).Border(1, p.AccentBorder)
		} else if row.Hovered() {
			row.Background(p.CardHover)
		}
		var doConn bool
		row.Children(func() {
			dotCol := p.BorderStrong
			if online {
				dotCol = p.Success
			}
			ui.Box(c).Size(5.5, 5.5).Radius(99).Background(dotCol).Shrink(0)
			if protoBadge := sshProtocolShortBadge(eff.EffectiveProtocol()); protoBadge != "" {
				ui.Box(c).Padding(0, 3).Radius(3).Background(p.PurpleSoft).Shrink(0).Direction(ui.LeftToRight).Children(func() {
					ui.Text(c, protoBadge).FontSize(p.FS(8)).FontWeight(p.FW(700)).TextColor(p.Purple).SingleLine()
				})
			}
			ui.Text(c, firstNonEmpty(hc.Name, hc.Host)).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
			if eff.EnvTier != "" {
				a.renderSSHEnvTierBadge(c, p, eff.EnvTier)
			}
			if row.Hovered() {
				if a.renderSSHTreeInlineAction(c, p, "fav-go-"+hc.ID, i18n.T("t_ssh_host_btn_connect"), true, false) {
					doConn = true
				}
			}
		})
		if doConn || row.DoubleClicked() {
			ws.selectedHostID = hc.ID
			a.ConnectSSHHost(hc, "", "")
		} else if row.Clicked() {
			ws.selectedHostID = hc.ID
		}
	}
	ui.Box(c).Height(1).FillWidth().Background(p.Divider.Alpha(0.6))
}

func (a *Module) renderSSHRecentSection(c *ui.Context, p uikit.Palette, globalQ, treeQ, quickF string) {
	ws := a.sshWS
	var recent []sshcore.HostProfile
	for _, h := range ws.hosts {
		if h.LastUsedAt <= 0 {
			continue
		}
		eff, _ := sshcore.ResolveEffectiveHost(h, ws.folders)
		if !a.sshHostMatchesTreeFilter(h, eff, globalQ, treeQ, quickF) {
			continue
		}
		recent = append(recent, h)
	}
	if len(recent) == 0 {
		return
	}
	sort.SliceStable(recent, func(i, j int) bool {
		if recent[i].LastUsedAt != recent[j].LastUsedAt {
			return recent[i].LastUsedAt > recent[j].LastUsedAt
		}
		return recent[i].Name < recent[j].Name
	})
	if len(recent) > 5 {
		recent = recent[:5]
	}

	hdr := ui.ButtonBase(c.Key("ssh-sec-rec")).FillWidth().Height(24).Padding(0, 6).Radius(6).
		Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_tree_section_recent"))
	if hdr.Hovered() {
		hdr.Background(p.SurfaceSub)
	}
	hdr.Children(func() {
		chev := uikit.IconChevronRight
		if ws.recentExpanded {
			chev = uikit.IconChevronDown
		}
		ui.Icon(c, chev).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
		ui.Icon(c, uikit.IconHistory).Size(11, 11).TextColor(p.Accent).Shrink(0)
		ui.Text(c, i18n.T("t_ssh_tree_section_recent")).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.TextSecondary).Grow(1).SingleLine()
		ui.Textf(c, "%d", len(recent)).FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
	})
	if hdr.Clicked() {
		ws.recentExpanded = !ws.recentExpanded
	}
	if !ws.recentExpanded {
		return
	}
	for _, h := range recent {
		hc := h
		row := ui.ButtonBase(c.Key("ssh-rec-h-"+hc.ID)).FillWidth().Height(24).Padding(0, 6).PaddingStart(20).Radius(6).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(hc.Name)
		if row.Hovered() {
			row.Background(p.CardHover)
		}
		row.Children(func() {
			dotCol := p.BorderStrong
			if ws.activeHostIDs[hc.ID] {
				dotCol = p.Success
			}
			ui.Box(c).Size(5.5, 5.5).Radius(99).Background(dotCol).Shrink(0)
			ui.Text(c, firstNonEmpty(hc.Name, hc.Host)).FontSize(p.FS(11)).FontWeight(p.FW(500)).TextColor(p.Text).Grow(1).SingleLine()
			ui.Text(c, a.formatShortTime(hc.LastUsedAt)).FontSize(p.FS(9.5)).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
		})
		if row.DoubleClicked() {
			ws.selectedHostID = hc.ID
			a.ConnectSSHHost(hc, "", "")
		} else if row.Clicked() {
			ws.selectedHostID = hc.ID
		}
	}
	ui.Box(c).Height(1).FillWidth().Background(p.Divider.Alpha(0.6))
}

func (a *Module) renderSSHFolderBranchV2(c *ui.Context, p uikit.Palette, parentID string, depth int, visited map[string]bool, globalQ, treeQ, quickF string, visibleHostIDs *[]string, anyDragging *bool, hoverFold *string) {
	if visited == nil {
		visited = map[string]bool{}
	}
	if parentID != "" {
		if visited[parentID] {
			return
		}
		visited[parentID] = true
		defer delete(visited, parentID)
	}
	ws := a.sshWS
	indent := float32(min(depth, 8) * 14)
	hasFilter := globalQ != "" || treeQ != "" || quickF != "all"

	// 先收集并按当前排序策略排序本层子文件夹
	var levelFolders []sshcore.Folder
	for _, fld := range ws.folders {
		if fld.ParentID == parentID {
			levelFolders = append(levelFolders, fld)
		}
	}
	levelFolders = sshcore.SortFoldersSlice(levelFolders, ws.treeSortMode)

	for _, fld := range levelFolders {
		f := fld
		if visited[f.ID] {
			continue
		}
		hostCount := a.countHostsInFolderRecursiveV2(f.ID, globalQ, treeQ, quickF, map[string]bool{})
		nameMatch := (globalQ == "" || strings.Contains(strings.ToLower(f.Name), globalQ)) &&
			(treeQ == "" || strings.Contains(strings.ToLower(f.Name), treeQ)) &&
			quickF == "all"
		if hasFilter && hostCount == 0 && !nameMatch {
			continue
		}
		expanded := ws.folderExpanded[f.ID]
		if hasFilter {
			expanded = true
		}

		// 节点前 5px 透明插入条（悬停亮 2px 蓝线，松手同级插前）
		a.renderSSHFolderInsertSlot(c, p, "before", parentID, f.ID, false)

		// 文件夹行主体（内联重命名态 或 常规可拖拽行）
		if ws.inlineRenameFolderID == f.ID {
			a.renderSSHFolderInlineRenameRow(c, p, f, indent)
		} else {
			a.renderSSHFolderRowV2(c, p, f, depth, indent, hostCount, expanded, anyDragging, hoverFold)
		}

		if expanded {
			a.renderSSHFolderBranchV2(c, p, f.ID, depth+1, visited, globalQ, treeQ, quickF, visibleHostIDs, anyDragging, hoverFold)
		}

		// 节点后 5px 透明插入条（悬停亮 2px 蓝线，松手同级插后）
		a.renderSSHFolderInsertSlot(c, p, "after", parentID, f.ID, true)
	}

	// 再收集并按当前排序策略排序本层主机
	var levelHosts []sshcore.HostProfile
	for _, host := range ws.hosts {
		if host.FolderID == parentID {
			levelHosts = append(levelHosts, host)
		}
	}
	levelHosts = sshcore.SortHostsSlice(levelHosts, ws.treeSortMode, ws.activeHostIDs)

	for _, host := range levelHosts {
		h := host
		eff, inh := sshcore.ResolveEffectiveHost(h, ws.folders)
		if !a.sshHostMatchesTreeFilter(h, eff, globalQ, treeQ, quickF) {
			continue
		}
		*visibleHostIDs = append(*visibleHostIDs, h.ID)

		// 节点前 5px 透明插入条
		a.renderSSHHostInsertSlot(c, p, "before", parentID, h.ID, false)

		// 主机行主体
		a.renderSSHHostTreeRowV2(c, p, h, eff, inh, indent, visibleHostIDs, anyDragging)

		// 节点后 5px 透明插入条
		a.renderSSHHostInsertSlot(c, p, "after", parentID, h.ID, true)
	}
}

func (a *Module) renderSSHFolderInsertSlot(c *ui.Context, p uikit.Palette, edge, parentID, anchorID string, insertAfter bool) {
	ws := a.sshWS
	slot := ui.Box(c.Key("ssh-fld-" + edge + "-" + anchorID)).FillWidth().Height(5).Center()
	src, over := ui.DragOver[sshTreeDragPayload](slot)
	validOver := over && src.ID != "" && (src.Kind == "host" || (src.Kind == "folder" && src.ID != anchorID && !sshcore.IsFolderCycle(src.ID, parentID, ws.folders)))
	if validOver {
		slot.Children(func() {
			ui.Box(c).FillWidth().Height(2).Radius(99).Background(p.Accent)
		})
	}
	if dsrc, dropped := ui.Drop[sshTreeDragPayload](slot); dropped && dsrc.ID != "" {
		switch dsrc.Kind {
		case "folder":
			if dsrc.ID != anchorID {
				a.moveSSHFolderDrop(dsrc.ID, parentID, anchorID, insertAfter)
			}
		case "host":
			a.moveSSHHostDrop(dsrc.ID, parentID, "", false)
		}
	}
}

func (a *Module) renderSSHHostInsertSlot(c *ui.Context, p uikit.Palette, edge, parentID, anchorID string, insertAfter bool) {
	slot := ui.Box(c.Key("ssh-host-" + edge + "-" + anchorID)).FillWidth().Height(5).Center()
	src, over := ui.DragOver[sshTreeDragPayload](slot)
	if over && src.Kind == "host" && src.ID != "" && src.ID != anchorID {
		slot.Children(func() {
			ui.Box(c).FillWidth().Height(2).Radius(99).Background(p.Accent)
		})
	}
	if dsrc, dropped := ui.Drop[sshTreeDragPayload](slot); dropped && dsrc.ID != "" {
		if dsrc.Kind == "host" && dsrc.ID != anchorID {
			a.moveSSHHostDrop(dsrc.ID, parentID, anchorID, insertAfter)
		} else if dsrc.Kind == "folder" {
			a.moveSSHFolderDrop(dsrc.ID, parentID, "", true)
		}
	}
}

func (a *Module) renderSSHFolderInlineRenameRow(c *ui.Context, p uikit.Palette, f sshcore.Folder, indent float32) {
	ws := a.sshWS
	ui.Row(c.Key("ssh-fld-ren-"+f.ID)).FillWidth().Height(28).Padding(0, 6).PaddingStart(6+indent).Gap(4).
		Radius(6).Background(p.Card).Border(1.5, p.Accent).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, uikit.IconFolder).Size(12.5, 12.5).TextColor(folderAccentColor(p, f.Color)).Shrink(0)
		inp := ui.TextInputBase(c.Key("ssh-fld-ren-inp-"+f.ID), &ws.inlineRenameText).Grow(1).MinWidth(0).
			FontSize(p.FS(11.5)).TextColor(p.Text).Label(i18n.T("t_ssh_folder_menu_rename"))
		if inp.Shortcut(0, ui.KeyEnter) {
			a.commitInlineRenameFolder()
		}
		if inp.Shortcut(0, ui.KeyEscape) {
			ws.inlineRenameFolderID = ""
			ws.inlineRenameText = ""
		}
		if a.renderSSHTreeInlineAction(c, p, "ren-ok-"+f.ID, i18n.T("t_ssh_inline_save"), true, false) {
			a.commitInlineRenameFolder()
		}
		cls := ui.ButtonBase(c.Key("ren-can-"+f.ID)).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_action_cancel"))
		cls.Children(func() {
			ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
		})
		if cls.Clicked() {
			ws.inlineRenameFolderID = ""
			ws.inlineRenameText = ""
		}
	})
}

func (a *Module) renderSSHFolderRowV2(c *ui.Context, p uikit.Palette, f sshcore.Folder, depth int, indent float32, hostCount int, expanded bool, anyDragging *bool, hoverFold *string) {
	ws := a.sshWS
	row := ui.ButtonBase(c.Key("ssh-fld-v2-"+f.ID)).FillWidth().Height(27).Padding(0, 6).PaddingStart(6 + indent).Radius(6).
		Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(f.Name)
	row.Drag(sshTreeDragPayload{Kind: "folder", ID: f.ID})
	if row.Dragging() {
		*anyDragging = true
	}

	src, over := ui.DragOver[sshTreeDragPayload](row)
	validDrop := over && src.ID != "" && (src.Kind == "host" || (src.Kind == "folder" && src.ID != f.ID && !sshcore.IsFolderCycle(src.ID, f.ID, ws.folders)))
	if validDrop {
		row.Background(p.AccentSoft).Border(1.5, p.Accent)
		if !expanded {
			*hoverFold = f.ID
			now := c.Now()
			if ws.dragHoverFolderID != f.ID {
				ws.dragHoverFolderID = f.ID
				ws.dragHoverSince = now
				a.scheduleDragAutoExpandWakeup(ws, f.ID)
			} else if now.Sub(ws.dragHoverSince) >= 450*time.Millisecond {
				a.toggleSSHFolderExpanded(f.ID)
				ws.dragHoverFolderID = ""
				ws.dragHoverSince = time.Time{}
				clearDragAutoExpandWakeup(ws)
			}
		}
	} else if row.Dragging() {
		row.Background(p.SurfaceSub.Alpha(0.5)).Border(1, p.AccentBorder)
	} else if row.Hovered() {
		row.Background(p.SurfaceSub)
	}

	if dsrc, dropped := ui.Drop[sshTreeDragPayload](row); dropped && dsrc.ID != "" {
		ws.dragHoverFolderID = ""
		ws.dragHoverSince = time.Time{}
		clearDragAutoExpandWakeup(ws)
		switch dsrc.Kind {
		case "host":
			a.moveSSHHostDrop(dsrc.ID, f.ID, "", true)
		case "folder":
			if dsrc.ID != f.ID {
				a.moveSSHFolderDrop(dsrc.ID, f.ID, "", true)
			}
		}
	}

	fldCol := folderAccentColor(p, f.Color)
	row.Children(func() {
		chev := uikit.IconChevronRight
		if expanded {
			chev = uikit.IconChevronDown
		}
		ui.Icon(c, chev).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
		if strings.TrimSpace(f.Color) != "" {
			ui.Box(c).Size(6, 6).Radius(99).Background(fldCol).Shrink(0)
		}
		ui.Icon(c, uikit.IconFolder).Size(13, 13).TextColor(fldCol).Shrink(0)
		ui.Text(c, f.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
		if depth > 8 {
			ui.Box(c).Padding(0, 4).Radius(4).Background(p.SurfaceSub).Border(1, p.Border).Direction(ui.LeftToRight).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprintf("L%d", depth)).FontSize(p.FS(8.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			})
		}
		if f.HasInheritedDefaults() {
			ui.Box(c).Padding(0, 4).Radius(4).Background(p.AccentSoft).Border(1, p.AccentBorder).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("t_ssh_folder_inherit_badge")).FontSize(p.FS(8.5)).FontWeight(p.FW(700)).TextColor(p.Accent).SingleLine()
			})
		}
		if hostCount > 0 {
			ui.Textf(c, "%d", hostCount).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		}
	})

	if row.Clicked() {
		a.toggleSSHFolderExpanded(f.ID)
	}

	row.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("t_ssh_folder_add_host")).Chosen() {
			a.openNewHostModal(f.ID)
		}
		if m.Item(i18n.T("t_ssh_folder_add_subfolder")).Chosen() {
			a.openNewFolderModal(f.ID)
		}
		if m.Item(i18n.T("t_ssh_folder_menu_edit")).Chosen() {
			a.openEditFolderModal(f)
		}
		if m.Item(i18n.T("t_ssh_folder_menu_rename")).Chosen() {
			a.startInlineRenameFolder(f)
		}
		m.Separator()
		if m.Item(i18n.T("t_ssh_folder_menu_connect_tabs")).Chosen() {
			a.connectSSHFolderAll(f.ID, "tabs", false)
		}
		if m.Item(i18n.T("t_ssh_folder_menu_connect_grid")).Chosen() {
			a.connectSSHFolderAll(f.ID, "grid", false)
		}
		if m.Item(i18n.T("t_ssh_folder_menu_connect_broadcast")).Chosen() {
			a.connectSSHFolderAll(f.ID, "grid", true)
		}
		if m.Item(i18n.T("t_ssh_folder_menu_cluster")).Chosen() {
			a.openClusterRunnerForFolder(f.ID)
		}
		if m.Item(i18n.T("t_ssh_folder_menu_probe")).Chosen() {
			a.testSSHFolderHostsAsync(f.ID)
		}
		m.Separator()
		if m.Item(i18n.T("t_ssh_tree_menu_move_up")).Chosen() {
			a.stepSSHFolderOrder(f.ID, -1)
		}
		if m.Item(i18n.T("t_ssh_tree_menu_move_down")).Chosen() {
			a.stepSSHFolderOrder(f.ID, 1)
		}
		if m.Item(i18n.T("t_ssh_tree_menu_move_to")).Chosen() {
			a.openMoveTargetModal("folder", f.ID, nil, f.Name)
		}
		m.Separator()
		if m.Item(i18n.T("t_ssh_folder_delete")).Chosen() {
			a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_folder_title"),
				Message:      i18n.Tf("t_ssh_confirm_delete_folder_msg", i18n.Args{"name": f.Name}),
				ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
				Danger:       true,
				OnConfirm:    func() { a.deleteSSHFolder(f.ID) },
			})
		}
	})
}

func (a *Module) renderSSHHostTreeRowV2(c *ui.Context, p uikit.Palette, h, eff sshcore.HostProfile, inh sshcore.HostInheritanceInfo, indent float32, visibleHostIDs *[]string, anyDragging *bool) {
	ws := a.sshWS
	selected := ws.selectedHostID == h.ID
	multiSel := ws.selectedHostIDs[h.ID]
	online := ws.activeHostIDs[h.ID]
	proto := eff.EffectiveProtocol()
	protoBadge := sshProtocolShortBadge(proto)

	card := ui.ButtonBase(c.Key("ssh-host-v2-"+h.ID)).FillWidth().Padding(5, 6).PaddingStart(8 + indent).Radius(7).
		Justify(ui.Start).AlignItems(ui.Stretch).Cursor(ui.CursorPointer).Label(h.Name)
	card.Drag(sshTreeDragPayload{Kind: "host", ID: h.ID})
	if card.Dragging() {
		*anyDragging = true
	}

	if card.Dragging() {
		card.Background(p.SurfaceSub.Alpha(0.55)).Border(1, p.AccentBorder)
	} else if multiSel || selected {
		card.Background(p.CardSelected).Border(1, p.AccentBorder)
	} else if card.Hovered() {
		card.Background(p.CardHover).Border(1, p.Border)
	} else {
		card.Background(ui.Transparent).Border(1, ui.Transparent)
	}

	hovered := card.Hovered()
	var doConn, doSplit, doPin, doEdit, doToggleMulti bool
	card.Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				// 多选模式下显示复选指示块
				if len(ws.selectedHostIDs) > 0 {
					chk := ui.ButtonBase(c.Key("hchk-"+h.ID)).Size(14, 14).Radius(3.5).Center().Cursor(ui.CursorPointer).Shrink(0).Label(h.Name)
					if multiSel {
						chk.Background(p.Accent).Border(1, p.Accent)
					} else {
						chk.Background(p.Input).Border(1, p.BorderStrong)
					}
					chk.Children(func() {
						if multiSel {
							ui.Icon(c, uikit.IconCheck).Size(9, 9).TextColor(p.AccentText)
						}
					})
					if chk.Clicked() {
						doToggleMulti = true
					}
				}

				dotCol := p.BorderStrong
				if online {
					dotCol = p.Success
				}
				ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
				if protoBadge != "" {
					ui.Box(c).Padding(0, 3.5).Radius(4).Background(p.PurpleSoft).Border(1, p.Purple.Alpha(0.35)).Shrink(0).Direction(ui.LeftToRight).Children(func() {
						ui.Text(c, protoBadge).FontSize(p.FS(8.5)).FontWeight(p.FW(800)).TextColor(p.Purple).SingleLine()
					})
				} else {
					uikit.RenderOSIcon(c, p, firstNonEmpty(h.OSFamily, "linux"), 13, p.TextSecondary)
				}

				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
						fw := 500
						fg := p.TextSecondary
						if selected || multiSel || online {
							fw = 600
							fg = p.Text
						}
						ui.Text(c, firstNonEmpty(h.Name, h.Host)).FontSize(p.FS(12)).FontWeight(p.FW(fw)).TextColor(fg).Grow(1).SingleLine()
						if h.Pinned {
							ui.Icon(c, iconSSHStarFilled).Size(10.5, 10.5).TextColor(p.Warning).Shrink(0)
						}
						if eff.EnvTier != "" {
							a.renderSSHEnvTierBadge(c, p, eff.EnvTier)
						}
						if ws.testingHost[h.ID] {
							ui.Box(c).Padding(0, 4).Radius(4).Background(p.AccentSoft).Shrink(0).Children(func() {
								ui.Text(c, i18n.T("t_ssh_host_badge_probing")).FontSize(p.FS(9)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
							})
						} else if tr, hasTR := ws.testResults[h.ID]; hasTR {
							if tr.OK {
								ui.Box(c).Padding(0, 4).Radius(4).Background(p.SuccessSoft).Shrink(0).Direction(ui.LeftToRight).Children(func() {
									ui.Textf(c, "%dms", tr.TotalMs).FontSize(p.FS(9)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success).SingleLine()
								})
							} else {
								ui.Box(c).Padding(0, 4).Radius(4).Background(p.DangerSoft).Shrink(0).Children(func() {
									ui.Text(c, i18n.T("t_ssh_host_badge_unreachable")).FontSize(p.FS(9)).FontWeight(p.FW(600)).TextColor(p.Danger).SingleLine()
								})
							}
						}
						if eff.JumpHostID != "" {
							ui.Box(c).Padding(0, 4).Radius(4).Background(p.AccentSoft).Shrink(0).Children(func() {
								ui.Text(c, i18n.T("t_ssh_host_badge_jump")).FontSize(p.FS(9)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
							})
						}
					})
					ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Text(c, eff.EndpointLabel()).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
						if inh.HasAny() {
							ui.Box(c).Size(5, 5).Radius(99).Background(p.Accent.Alpha(0.65)).Shrink(0)
						}
					})
				})
			})

			// 悬停或选中时展示带清晰简短文字的紧凑操作行（避免纯图标按钮且不挤占主机名）
			if hovered || selected {
				ui.Row(c).FillWidth().PaddingStart(16).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
					if a.renderSSHTreeInlineAction(c, p, "hc-"+h.ID, i18n.T("t_ssh_host_btn_connect"), true, false) {
						doConn = true
					}
					if proto != sshcore.ProtocolRDP {
						if a.renderSSHTreeInlineAction(c, p, "hs-"+h.ID, i18n.T("t_ssh_host_btn_split"), false, false) {
							doSplit = true
						}
					}
					pinLbl := i18n.T("t_ssh_host_btn_pin")
					if h.Pinned {
						pinLbl = i18n.T("t_ssh_host_btn_unpin")
					}
					if a.renderSSHTreeInlineAction(c, p, "hp-"+h.ID, pinLbl, h.Pinned, false) {
						doPin = true
					}
					if a.renderSSHTreeInlineAction(c, p, "he-"+h.ID, i18n.T("t_ssh_action_edit"), false, false) {
						doEdit = true
					}
				})
			}
		})
	})

	switch {
	case doToggleMulti:
		a.toggleSelectSSHHost(h.ID, true)
	case doConn:
		ws.selectedHostID = h.ID
		a.ConnectSSHHost(h, "", "")
	case doSplit:
		ws.selectedHostID = h.ID
		a.ConnectSSHHost(h, splitHorizontal, "")
	case doPin:
		a.toggleSSHHostPinned(h.ID)
	case doEdit:
		a.openEditHostModal(h)
	case card.DoubleClicked():
		ws.selectedHostID = h.ID
		a.ConnectSSHHost(h, "", "")
	case card.Clicked():
		a.touchSSHVaultActivity()
		mods := card.ClickModifiers()
		if mods&(ui.Ctrl|ui.Cmd) != 0 {
			a.toggleSelectSSHHost(h.ID, true)
		} else if mods&ui.Shift != 0 && ws.lastClickedHostID != "" {
			a.selectSSHHostRange(h.ID, *visibleHostIDs)
		} else {
			a.clearSelectedSSHHosts()
			ws.selectedHostID = h.ID
			ws.lastClickedHostID = h.ID
			if ws.sftpFollow && online && proto == sshcore.ProtocolSSH {
				a.loadSFTPDirAsync(h.ID, "~")
			}
		}
	}

	card.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("t_ssh_host_menu_connect")).Chosen() {
			a.ConnectSSHHost(h, "", "")
		}
		if proto != sshcore.ProtocolRDP {
			if m.Item(i18n.T("t_ssh_host_menu_split_h")).Chosen() {
				a.ConnectSSHHost(h, splitHorizontal, "")
			}
			if m.Item(i18n.T("t_ssh_host_menu_split_v")).Chosen() {
				a.ConnectSSHHost(h, splitVertical, "")
			}
		}
		if m.Item(i18n.T("t_ssh_host_menu_duplicate")).Chosen() {
			a.duplicateSSHHost(h.ID)
		}
		pinMenuLbl := i18n.T("t_ssh_host_menu_pin")
		if h.Pinned {
			pinMenuLbl = i18n.T("t_ssh_host_menu_unpin")
		}
		if m.Item(pinMenuLbl).Chosen() {
			a.toggleSSHHostPinned(h.ID)
		}
		selMenuLbl := i18n.T("t_ssh_host_menu_select")
		if multiSel {
			selMenuLbl = i18n.T("t_ssh_host_menu_unselect")
		}
		if m.Item(selMenuLbl).Chosen() {
			a.toggleSelectSSHHost(h.ID, true)
		}
		m.Separator()
		if m.Item(i18n.T("t_ssh_tree_menu_move_up")).Chosen() {
			a.stepSSHHostOrder(h.ID, -1)
		}
		if m.Item(i18n.T("t_ssh_tree_menu_move_down")).Chosen() {
			a.stepSSHHostOrder(h.ID, 1)
		}
		if m.Item(i18n.T("t_ssh_tree_menu_move_to")).Chosen() {
			a.openMoveTargetModal("host", h.ID, nil, h.Name)
		}
		m.Separator()
		if proto == sshcore.ProtocolSSH {
			if m.Item(i18n.T("t_ssh_host_menu_test")).Chosen() {
				a.testSavedHostAsync(eff)
			}
			if m.Item(i18n.T("t_ssh_host_menu_browse_sftp")).Chosen() {
				ws.selectedHostID = h.ID
				ws.leftPanelTab = 1
				a.loadSFTPDirAsync(h.ID, "~")
			}
			if m.Item(i18n.T("t_ssh_host_menu_sync_agents")).Chosen() {
				a.SyncRemoteHostAgentsAsync(h.ID)
			}
			m.Separator()
		}
		if m.Item(i18n.T("t_ssh_host_menu_edit")).Chosen() {
			a.openEditHostModal(h)
		}
		if m.Item(i18n.T("t_ssh_host_menu_delete")).Chosen() {
			a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_host_title"),
				Message:      i18n.Tf("t_ssh_confirm_delete_host_msg", i18n.Args{"name": h.Name, "endpoint": eff.EndpointLabel()}),
				ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
				Danger:       true,
				OnConfirm:    func() { a.deleteSSHHost(h.ID) },
			})
		}
	})
}

func (a *Module) renderSSHTreeInlineAction(c *ui.Context, p uikit.Palette, key, label string, accent, danger bool) bool {
	btn := ui.ButtonBase(c.Key("tia-"+key)).Height(19).Padding(0, 6).Radius(4).
		Center().Cursor(ui.CursorPointer).Label(label).Shrink(0)
	fg := p.TextSecondary
	if danger {
		fg = p.Danger
		if btn.Hovered() {
			btn.Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.5))
		} else {
			btn.Background(p.Card).Border(1, p.Border)
		}
	} else if accent {
		fg = p.Accent
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		fg = p.Text
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (a *Module) renderSSHRootDropZone(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	zone := ui.Box(c.Key("ssh-drop-root")).FillWidth().Radius(7).Center()
	src, over := ui.DragOver[sshTreeDragPayload](zone)
	validOver := over && src.ID != "" && (src.Kind == "host" || src.Kind == "folder")

	if validOver {
		zone.Height(30).Background(p.AccentSoft).Border(1.5, p.Accent).Children(func() {
			ui.Text(c, i18n.T("t_ssh_tree_drop_root_hint")).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.Accent).SingleLine()
		})
	} else if ws.isDraggingTree {
		zone.Height(26).Background(p.SurfaceSub.Alpha(0.75)).Border(1, p.BorderStrong).Children(func() {
			ui.Text(c, i18n.T("t_ssh_tree_drop_root_hint")).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
		})
	} else {
		zone.Height(8)
	}

	if dsrc, dropped := ui.Drop[sshTreeDragPayload](zone); dropped && dsrc.ID != "" {
		switch dsrc.Kind {
		case "folder":
			a.moveSSHFolderDrop(dsrc.ID, "", "", true)
		case "host":
			a.moveSSHHostDrop(dsrc.ID, "", "", true)
		}
	}
}

func (a *Module) renderSSHReadOnlySubscriptions(c *ui.Context, p uikit.Palette, globalQ, treeQ string) {
	ws := a.sshWS
	ui.Box(c).Height(1).FillWidth().Background(p.Divider.Alpha(0.7))

	// 1. 只读订阅 ~/.ssh/config
	if a.sshCfg.WatchLocalSSHConfig {
		var filteredExt []sshcore.ExternalSSHConfigHost
		for _, e := range ws.extSSHHosts {
			hay := strings.ToLower(e.Alias + " " + e.Host + " " + e.User)
			if globalQ != "" && !strings.Contains(hay, globalQ) {
				continue
			}
			if treeQ != "" && !strings.Contains(hay, treeQ) {
				continue
			}
			filteredExt = append(filteredExt, e)
		}
		ui.Row(c).FillWidth().Padding(2, 2).Gap(4).AlignItems(ui.Center).Children(func() {
			hdr := ui.ButtonBase(c.Key("ssh-sec-ext")).Grow(1).MinWidth(0).Height(24).Padding(0, 5).Radius(5).
				Justify(ui.Start).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_tree_section_ext_ssh"))
			if hdr.Hovered() {
				hdr.Background(p.SurfaceSub)
			}
			hdr.Children(func() {
				chev := uikit.IconChevronRight
				if ws.extSSHExpanded {
					chev = uikit.IconChevronDown
				}
				ui.Icon(c, chev).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
				ui.Icon(c, uikit.IconFile).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, i18n.T("t_ssh_tree_section_ext_ssh")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1).SingleLine()
				ui.Textf(c, "%d", len(filteredExt)).FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			})
			if hdr.Clicked() {
				ws.extSSHExpanded = !ws.extSSHExpanded
			}
			if a.renderSSHTreeInlineAction(c, p, "ext-ref", i18n.T("t_ssh_action_refresh"), false, false) {
				a.refreshLocalSSHConfigAsync()
			}
		})
		if ws.extSSHExpanded {
			if len(filteredExt) == 0 {
				ui.Text(c, i18n.T("t_ssh_tree_ext_empty")).Padding(2, 18).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
			} else {
				for idx, ext := range filteredExt {
					ec := ext
					row := ui.ButtonBase(c.Key(fmt.Sprintf("ssh-ext-%d-%s", idx, ec.Alias))).FillWidth().Height(25).Padding(0, 6).PaddingStart(18).Radius(6).
						Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(ec.Alias)
					if row.Hovered() {
						row.Background(p.CardHover)
					}
					var doClone bool
					row.Children(func() {
						ui.Text(c, firstNonEmpty(ec.Alias, ec.Host)).FontSize(p.FS(11)).FontWeight(p.FW(600)).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
						port := ec.Port
						if port <= 0 {
							port = 22
						}
						ep := fmt.Sprintf("%s@%s:%d", firstNonEmpty(ec.User, "root"), ec.Host, port)
						ui.Text(c, ep).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
						if row.Hovered() {
							if a.renderSSHTreeInlineAction(c, p, fmt.Sprintf("ext-cl-%d", idx), i18n.T("t_ssh_tree_clone_btn"), true, false) {
								doClone = true
							}
						}
					})
					if doClone {
						a.cloneExternalSSHConfigHost(ec)
					} else if row.DoubleClicked() {
						a.ConnectSSHHost(sshcore.ConvertExternalSSHConfigToProfileWithHosts(ec, "", ws.hosts), "", "")
					}
					row.ContextMenu(func(m *ui.Menu) {
						if m.Item(i18n.T("t_ssh_host_menu_connect")).Chosen() {
							a.ConnectSSHHost(sshcore.ConvertExternalSSHConfigToProfileWithHosts(ec, "", ws.hosts), "", "")
						}
						if m.Item(i18n.T("t_ssh_tree_clone_to_managed")).Chosen() {
							a.cloneExternalSSHConfigHost(ec)
						}
					})
				}
			}
		}
	}

	// 2. 只读团队共享清单分组
	sharedCnt := 0
	var filteredShared []sshcore.HostProfile
	if ws.sharedCatalog != nil {
		for _, h := range ws.sharedCatalog.Hosts {
			eff, _ := sshcore.ResolveEffectiveHost(h, ws.sharedCatalog.Folders)
			hay := strings.ToLower(h.Name + " " + h.Host + " " + eff.User + " " + eff.EnvTier + " " + strings.Join(h.Tags, " "))
			if globalQ != "" && !strings.Contains(hay, globalQ) {
				continue
			}
			if treeQ != "" && !strings.Contains(hay, treeQ) {
				continue
			}
			filteredShared = append(filteredShared, h)
		}
		sharedCnt = len(filteredShared)
	}
	sharedTitle := i18n.T("t_ssh_tree_section_shared")
	if ws.sharedCatalog != nil && ws.sharedCatalog.Name != "" {
		sharedTitle = ws.sharedCatalog.Name
	}
	ui.Row(c).FillWidth().Padding(2, 2).Gap(4).AlignItems(ui.Center).Children(func() {
		hdr := ui.ButtonBase(c.Key("ssh-sec-shared")).Grow(1).MinWidth(0).Height(24).Padding(0, 5).Radius(5).
			Justify(ui.Start).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(sharedTitle)
		if hdr.Hovered() {
			hdr.Background(p.SurfaceSub)
		}
		hdr.Children(func() {
			chev := uikit.IconChevronRight
			if ws.sharedExpanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(c, chev).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
			ui.Icon(c, uikit.IconLayers).Size(11, 11).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, sharedTitle).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1).SingleLine()
			if sharedCnt > 0 {
				ui.Textf(c, "%d", sharedCnt).FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			}
		})
		if hdr.Clicked() {
			ws.sharedExpanded = !ws.sharedExpanded
		}
		if a.renderSSHTreeInlineAction(c, p, "sh-open", i18n.T("t_ssh_tree_shared_open"), false, false) {
			a.pickSharedSessionsFile()
		}
		if a.renderSSHTreeInlineAction(c, p, "sh-exp", i18n.T("t_ssh_tree_shared_export"), false, false) {
			a.exportSharedSessionsFile()
		}
	})
	if ws.sharedExpanded {
		if len(filteredShared) == 0 {
			ui.Text(c, i18n.T("t_ssh_tree_shared_empty")).Padding(2, 18).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
		} else {
			for idx, sh := range filteredShared {
				sc := sh
				effSc, _ := sshcore.ResolveEffectiveHost(sc, ws.sharedCatalog.Folders)
				row := ui.ButtonBase(c.Key(fmt.Sprintf("ssh-sh-%d-%s", idx, sc.ID))).FillWidth().Height(25).Padding(0, 6).PaddingStart(18).Radius(6).
					Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(sc.Name)
				if row.Hovered() {
					row.Background(p.CardHover)
				}
				var doClone bool
				row.Children(func() {
					ui.Text(c, firstNonEmpty(sc.Name, sc.Host)).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
					ui.Text(c, effSc.EndpointLabel()).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
					if row.Hovered() {
						if a.renderSSHTreeInlineAction(c, p, fmt.Sprintf("sh-cl-%d", idx), i18n.T("t_ssh_tree_clone_btn"), true, false) {
							doClone = true
						}
					}
				})
				if doClone {
					_, _ = a.cloneSharedCatalogHost(sc)
				} else if row.DoubleClicked() {
					a.connectSharedCatalogHost(sc)
				}
				row.ContextMenu(func(m *ui.Menu) {
					if m.Item(i18n.T("t_ssh_host_menu_connect")).Chosen() {
						a.connectSharedCatalogHost(sc)
					}
					if m.Item(i18n.T("t_ssh_tree_clone_to_managed")).Chosen() {
						_, _ = a.cloneSharedCatalogHost(sc)
					}
				})
			}
		}
	}
}

func (a *Module) renderSSHBatchActionBar(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	cnt := len(ws.selectedHostIDs)
	ui.Box(c).Height(1).FillWidth().Background(p.AccentBorder)
	ui.Column(c.Key("ssh-batch-bar")).Shrink(0).Padding(6, 8).Gap(5).Background(p.AccentSoft).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": cnt})).
				FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Accent).Grow(1).SingleLine()
			if a.renderSSHTreeInlineAction(c, p, "batch-can", i18n.T("t_ssh_action_cancel"), false, false) {
				a.clearSelectedSSHHosts()
			}
		})
		ui.Row(c).Gap(4).Wrap().Children(func() {
			if a.renderSSHTreeInlineAction(c, p, "batch-conn", i18n.T("t_ssh_tree_batch_connect"), true, false) {
				a.connectSelectedSSHHosts(false)
			}
			if a.renderSSHTreeInlineAction(c, p, "batch-bc", i18n.T("t_ssh_tree_batch_broadcast"), false, false) {
				a.connectSelectedSSHHosts(true)
			}
			if a.renderSSHTreeInlineAction(c, p, "batch-mv", i18n.T("t_ssh_tree_batch_move"), false, false) {
				ids := a.selectedSSHHostIDList()
				a.openMoveTargetModal("hosts_batch", "", ids, i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": len(ids)}))
			}
			if a.renderSSHTreeInlineAction(c, p, "batch-del", i18n.T("t_ssh_tree_batch_delete"), false, true) {
				a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_tree_batch_delete_title"),
					Message:      i18n.Tf("t_ssh_tree_batch_delete_msg", i18n.Args{"count": cnt}),
					ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
					Danger:       true,
					OnConfirm:    func() { a.deleteSelectedSSHHosts() },
				})
			}
		})
	})
}

func (a *Module) renderSSHSnippetsFooterV2(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	ui.Box(c).Height(1).FillWidth().Background(p.Divider)
	ui.Column(c).Shrink(0).Padding(7, 8).Gap(5).Background(p.SurfaceSub.Alpha(0.5)).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconBolt).Size(12, 12).TextColor(p.Accent).Shrink(0)
			title := i18n.T("t_ssh_snippets_title")
			if ws.broadcastEnabled {
				title = i18n.T("t_ssh_snippets_title_broadcast")
			}
			ui.Text(c, title).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
			if a.renderSSHTinyBtn(c, p, "ssh-add-snip", uikit.IconPlus, i18n.T("t_ssh_snippets_add_btn"), false) {
				ws.snippetModal = sshSnippetModalState{Open: true, Category: i18n.T("t_ssh_snippet_default_category"), AutoEnter: true}
			}
		})
		ui.Row(c).Gap(4).Wrap().Children(func() {
			for _, sn := range ws.snippets {
				snCopy := sn
				chip := ui.ButtonBase(c.Key("snip-"+snCopy.ID)).Height(23).Padding(0, 7).Radius(6).
					AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(snCopy.Command)
				if chip.Hovered() {
					chip.Background(p.AccentSoft).Border(1, p.AccentBorder)
				} else {
					chip.Background(p.Card).Border(1, p.Border)
				}
				hasParams := len(sshcore.ParseSnippetParams(snCopy.Command)) > 0
				chip.Children(func() {
					fg := p.TextSecondary
					if chip.Hovered() {
						fg = p.Accent
					}
					ui.Text(c, snCopy.Name).FontSize(p.FS(10.5)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
					if hasParams {
						ui.Text(c, "{}").FontSize(p.FS(9)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Accent).SingleLine()
					}
				})
				if chip.Clicked() {
					a.executeSnippet(snCopy, ws.broadcastEnabled)
				}
				chip.ContextMenu(func(m *ui.Menu) {
					if m.Item(i18n.T("t_ssh_snippets_menu_send_active")).Chosen() {
						a.executeSnippet(snCopy, false)
					}
					if m.Item(i18n.T("t_ssh_snippets_menu_broadcast_all")).Chosen() {
						a.executeSnippet(snCopy, true)
					}
					m.Separator()
					if m.Item(i18n.T("t_ssh_snippets_menu_delete")).Chosen() {
						a.deleteSSHSnippet(snCopy.ID)
					}
				})
			}
		})
	})
}

// --- 3. 移动到目标分组弹窗 renderSSHMoveTargetModal ---

func (a *Module) renderSSHMoveTargetModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.moveTargetModal
	panelW := a.sshModalWidth(c, 440, 480)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-move-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshmv-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_move_modal_title")
				panel := ui.Column(c.Key("sshmv-panel")).Width(panelW).MaxHeight(520).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconFolder).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sshmv-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(12, 16).Gap(8).Grow(1).MinHeight(0).Children(func() {
						if m.SourceLabel != "" {
							ui.Text(c, i18n.Tf("t_ssh_move_modal_source", i18n.Args{"label": m.SourceLabel})).
								FontSize(p.FS(11.5)).TextColor(p.TextSecondary).SingleLine()
						}
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_move_modal_target_label"), "")
						ui.Scroll(c).Grow(1).MinHeight(0).MaxHeight(300).Children(func() {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								renderTargetRow := func(id, label, colorName string) {
									active := m.TargetFolder == id
									row := ui.ButtonBase(c.Key("mv-dst-"+id)).FillWidth().Height(30).Padding(0, 10).Radius(7).
										Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(label)
									if active {
										row.Background(p.AccentSoft).Border(1, p.AccentBorder)
									} else if row.Hovered() {
										row.Background(p.CardHover).Border(1, p.Border)
									} else {
										row.Background(p.Card).Border(1, p.Border)
									}
									fg := p.TextSecondary
									if active {
										fg = p.Accent
									}
									row.Children(func() {
										ui.Icon(c, uikit.IconFolder).Size(13, 13).TextColor(folderAccentColor(p, colorName)).Shrink(0)
										ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(fg).Grow(1).SingleLine()
										if active {
											ui.Icon(c, uikit.IconCheck).Size(12, 12).TextColor(p.Accent).Shrink(0)
										}
									})
									if row.Clicked() {
										m.TargetFolder = id
									}
								}
								renderTargetRow("", i18n.T("t_ssh_modal_folder_parent_root"), "")
								for _, f := range a.orderedSSHFoldersForSelect(m.ExcludeSet) {
									crumb := sshcore.BuildFolderBreadcrumb(f.ID, ws.folders)
									if crumb == "" {
										crumb = f.Name
									}
									renderTargetRow(f.ID, crumb, f.Color)
								}
							})
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshmv-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshmv-ok", uikit.IconCheck, i18n.T("t_ssh_move_modal_submit")) {
							a.commitMoveTargetModal()
						}
					})
				})
			})
		})
	})
}

// --- 4. 右侧终端画布拖拽定向分屏覆盖层 renderSSHCanvasDropOverlay ---

func (a *Module) renderSSHCanvasDropOverlay(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	if ws == nil || !ws.isDraggingTree {
		return
	}
	if ws.leftCollapsed {
		ws.isDraggingTree = false
		return
	}

	ui.Box(c.Key("ssh-canvas-drop-overlay")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(25).PassThrough().Children(func() {
		ui.Column(c).Fill().Padding(6).Gap(6).PassThrough().Children(func() {
			// 上边缘落点条
			a.renderSSHCanvasDropZone(c, p, "top", i18n.T("t_ssh_canvas_drop_top"), 0, 22)

			// 中段：左边缘 + 中央新标签 + 右边缘
			ui.Row(c).Grow(1).MinHeight(0).FillWidth().Gap(6).PassThrough().Children(func() {
				a.renderSSHCanvasDropZone(c, p, "left", i18n.T("t_ssh_canvas_drop_left"), 22, 0)
				a.renderSSHCanvasDropZone(c, p, "center", i18n.T("t_ssh_canvas_drop_tab"), 0, 0)
				a.renderSSHCanvasDropZone(c, p, "right", i18n.T("t_ssh_canvas_drop_right"), 22, 0)
			})

			// 下边缘落点条
			a.renderSSHCanvasDropZone(c, p, "bottom", i18n.T("t_ssh_canvas_drop_bottom"), 0, 22)
		})
	})

	// 若左侧会话树本帧已结束拖拽（释放帧），在本层完成 Drop 检测后立即卸载覆盖层
	if !isSSHTreeDraggingThisFrame(ws) {
		ws.isDraggingTree = false
	}
}

func (a *Module) renderSSHCanvasDropZone(c *ui.Context, p uikit.Palette, zone, label string, widthPct, heightPct float32) {
	box := ui.Box(c.Key("ssh-cdrop-" + zone)).Radius(10).Center()
	if widthPct > 0 {
		box.WidthPercent(widthPct).FillHeight()
	} else if heightPct > 0 {
		box.FillWidth().HeightPercent(heightPct)
	} else {
		box.Grow(1).FillHeight()
	}

	src, over := ui.DragOver[sshTreeDragPayload](box)
	if over && src.Kind == "host" && src.ID != "" {
		box.Background(p.Accent.Alpha(0.24)).Border(2, p.Accent).Children(func() {
			ui.Box(c).Padding(6, 12).Radius(8).Background(p.Drawer).Border(1, p.AccentBorder).Children(func() {
				ui.Text(c, label).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Accent).SingleLine()
			})
		})
	} else {
		box.Background(p.Accent.Alpha(0.05)).Border(1, p.AccentBorder.Alpha(0.45)).Children(func() {
			ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Accent.Alpha(0.8)).SingleLine()
		})
	}

	if dsrc, dropped := ui.Drop[sshTreeDragPayload](box); dropped && dsrc.Kind == "host" && dsrc.ID != "" {
		a.connectSSHHostAtCanvasZone(dsrc.ID, zone)
	}
}

func (a *Module) connectSSHHostAtCanvasZone(hostID, zone string) {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return
	}
	h, ok := a.findSSHHost(hostID)
	if !ok {
		return
	}
	ws.selectedHostID = h.ID
	if zone == "center" || h.EffectiveProtocol() == sshcore.ProtocolRDP {
		a.ConnectSSHHost(h, "", "")
		return
	}
	activeWS := a.activeWorkspaceTab()
	prevFocused := ws.focusedTabID
	if activeWS != nil && activeWS.Root != nil && prevFocused == "" {
		prevFocused = firstLeafTabID(activeWS.Root)
	}

	dir := splitHorizontal
	swapOrder := false
	switch zone {
	case "left":
		dir = splitHorizontal
		swapOrder = true
	case "right":
		dir = splitHorizontal
	case "top":
		dir = splitVertical
		swapOrder = true
	case "bottom":
		dir = splitVertical
	}

	a.ConnectSSHHost(h, dir, "")
	if swapOrder && activeWS != nil && activeWS.Root != nil && prevFocused != "" && ws.focusedTabID != "" && ws.focusedTabID != prevFocused {
		swapSplitNodeChildren(activeWS.Root, prevFocused, ws.focusedTabID)
	}
}

func swapSplitNodeChildren(node *sshPaneNode, firstTabID, secondTabID string) bool {
	if node == nil || !node.IsSplit {
		return false
	}
	if node.First != nil && !node.First.IsSplit && node.Second != nil && !node.Second.IsSplit &&
		node.First.TabID == firstTabID && node.Second.TabID == secondTabID {
		node.First, node.Second = node.Second, node.First
		return true
	}
	return swapSplitNodeChildren(node.First, firstTabID, secondTabID) ||
		swapSplitNodeChildren(node.Second, firstTabID, secondTabID)
}
