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
	"sync/atomic"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

var (
	iconSSHStarFilled = uikit.SVGFilled(`<polygon points="12 2.8 14.9 8.7 21.4 9.6 16.7 14.2 17.8 20.7 12 17.6 6.2 20.7 7.3 14.2 2.6 9.6 9.1 8.7 12 2.8"/>`)
	iconSSHLock       = uikit.SVGIcon(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`)
	iconSSHUnlock     = uikit.SVGIcon(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 7.6-1.7"/>`)
)

// sshTreeDragFrameMu 记录会话树拖拽状态与拖拽悬停自动展开定时器
var (
	sshTreeDragFrameMu     sync.Mutex
	sshTreeDraggingFrame   = map[*sshWorkspaceState]bool{}
	sshTreeDragSigs        = map[*sshWorkspaceState]*ui.Signal[bool]{}
	sshDragExpandTimers    = map[*sshWorkspaceState]*time.Timer{}
	sshDragExpandFolderKey = map[*sshWorkspaceState]string{}
)

func sshTreeDragSig(ws *sshWorkspaceState) *ui.Signal[bool] {
	sshTreeDragFrameMu.Lock()
	defer sshTreeDragFrameMu.Unlock()
	sig := sshTreeDragSigs[ws]
	if sig == nil {
		sig = ui.NewSignal(ws != nil && ws.isDraggingTree)
		sshTreeDragSigs[ws] = sig
	}
	return sig
}

func setSSHTreeDraggingThisFrame(ws *sshWorkspaceState, active bool) {
	if ws != nil {
		ws.isDraggingTree = active
	}
	sshTreeDragFrameMu.Lock()
	if active {
		sshTreeDraggingFrame[ws] = true
	} else {
		delete(sshTreeDraggingFrame, ws)
	}
	sig := sshTreeDragSigs[ws]
	sshTreeDragFrameMu.Unlock()
	if sig != nil && sig.Peek() != active {
		sig.Set(active)
	}
}

func isSSHTreeDraggingThisFrame(ws *sshWorkspaceState) bool {
	sshTreeDragFrameMu.Lock()
	v := sshTreeDraggingFrame[ws]
	sshTreeDragFrameMu.Unlock()
	return v
}

func (a *Module) scheduleDragAutoExpandWakeup(ws *sshWorkspaceState, folderID string) {
	if ws == nil || folderID == "" {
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
		a.updateUI(func() {
			if ws.dragHoverFolderID == folderID {
				a.toggleSSHFolderExpanded(folderID)
				ws.dragHoverFolderID = ""
				ws.dragHoverSince = time.Time{}
			}
		})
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
func folderAccentColor(p uikit.Palette, colorName string) s.Color {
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
	ws.expandedRev++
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
	ws.expandedRev++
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
		ws.treeRev++
		ws.expandedRev++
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
	a.reloadSSHFoldersOnly()
	if targetParentID != "" {
		ws.folderExpanded[targetParentID] = true
		ws.expandedRev++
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
		ws.treeRev++
		ws.expandedRev++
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
	a.reloadSSHHostsOnly()
	if targetFolderID != "" {
		ws.folderExpanded[targetFolderID] = true
		ws.expandedRev++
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
		ws.treeRev++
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
	a.reloadSSHHostsOnly()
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
		ws.treeRev++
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
	a.reloadSSHHostsOnly()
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
	rawHosts := sshcore.CollectFolderHostsRecursive(folderID, ws.folders, ws.hosts)
	if len(rawHosts) == 0 {
		a.pushToast(i18n.T("t_ssh_tree_empty_folder_hosts"), "", "info")
		return
	}
	// 先解析文件夹级继承（如上级文件夹配置了默认 EnvTier=prod），确保继承自生产目录的主机不会绕过安全排除
	folderByID := make(map[string]sshcore.Folder, len(ws.folders))
	for _, f := range ws.folders {
		folderByID[f.ID] = f
	}
	hosts := make([]sshcore.HostProfile, len(rawHosts))
	for i, h := range rawHosts {
		eff, _ := sshcore.ResolveEffectiveHostWithMap(h, folderByID)
		h.EnvTier = eff.EnvTier
		hosts[i] = h
	}

	// 真实环境应用生产安全与限流保护：默认自动排除 PROD 主机，数量 > 10 时要求确认
	if !a.isDemo() {
		plan := sshcore.PlanFolderConnect(hosts, false)
		if plan.ExcludedProdCount > 0 || plan.NeedsLargeConfirm || plan.TruncatedCount > 0 {
			if len(plan.Targets) == 0 {
				a.confirm(host.ConfirmSpec{
					Title: i18n.T("t_ssh_batch_prod_confirm_title"),
					Message: i18n.Tf("t_ssh_batch_prod_only_msg", i18n.Args{
						"count": plan.ExcludedProdCount,
					}),
					ConfirmLabel: i18n.T("t_ssh_batch_connect_proceed_btn"),
					Danger:       true,
					OnConfirm: func() {
						allPlan := sshcore.PlanFolderConnect(hosts, true)
						a.executeFolderBatchConnect(allPlan.Targets, mode, withBroadcast)
					},
				})
				return
			}
			if plan.NeedsLargeConfirm {
				a.confirm(host.ConfirmSpec{
					Title: i18n.T("t_ssh_batch_large_confirm_title"),
					Message: i18n.Tf("t_ssh_batch_large_confirm_msg", i18n.Args{
						"count":    len(plan.Targets),
						"excluded": plan.ExcludedProdCount,
					}),
					ConfirmLabel: i18n.T("t_ssh_batch_connect_proceed_btn"),
					OnConfirm: func() {
						a.executeFolderBatchConnect(plan.Targets, mode, withBroadcast)
					},
				})
				return
			}
			if plan.ExcludedProdCount > 0 {
				a.pushToast(
					i18n.T("t_ssh_batch_prod_skipped_title"),
					i18n.Tf("t_ssh_batch_prod_skipped_msg", i18n.Args{"excluded": plan.ExcludedProdCount, "count": len(plan.Targets)}),
					"warning",
				)
			}
			a.executeFolderBatchConnect(plan.Targets, mode, withBroadcast)
			return
		}
		a.executeFolderBatchConnect(plan.Targets, mode, withBroadcast)
		return
	}
	a.executeFolderBatchConnect(hosts, mode, withBroadcast)
}

func (a *Module) executeFolderBatchConnect(hosts []sshcore.HostProfile, mode string, withBroadcast bool) {
	ws := a.sshWS
	if ws == nil || len(hosts) == 0 {
		return
	}
	if a.isDemo() {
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
		return
	}

	// 真实环境接入 sshcore.RunBatchConnect：严格 4 路并发限流 + 首次认证失败即刻熔断暂停剩余队列，防止误锁账号
	var sshTargets []sshcore.HostProfile
	for _, raw := range hosts {
		eff := raw
		if eff.EffectiveProtocol() != sshcore.ProtocolSSH {
			a.ConnectSSHHost(eff, "", "")
			continue
		}
		if eff.KeepAliveSec == 0 {
			if a.sshCfg.KeepAliveSec == 0 {
				eff.KeepAliveSec = -1
			} else {
				eff.KeepAliveSec = a.sshCfg.KeepAliveSec
			}
		}
		if eff.ConnectTimeoutSec == 0 {
			eff.ConnectTimeoutSec = a.sshCfg.ConnectTimeoutSec
		}
		if strings.TrimSpace(eff.TermType) == "" {
			eff.TermType = a.sshCfg.TermType
		}
		sshTargets = append(sshTargets, eff)
	}
	if len(sshTargets) == 0 {
		return
	}

	plan := sshcore.BatchConnectPlan{Targets: sshTargets}
	pool := ws.pool
	customDial := ws.batchDialFn
	onDone := ws.onBatchConnectDone

	batchCtx, batchCancel := ws.vaultLock.ConnectionContext(context.Background())
	go func() {
		defer batchCancel()
		go func() {
			select {
			case <-a.stopCh:
				batchCancel()
			case <-batchCtx.Done():
			}
		}()

		var (
			uiMu         sync.Mutex
			openedPane   int
			targetTabIDs = make(map[string]bool, len(sshTargets))
		)

		summary := sshcore.RunBatchConnect(batchCtx, plan, func(ctx context.Context, h sshcore.HostProfile) error {
			if err := ctx.Err(); err != nil {
				return err
			}

			var (
				lease *sshcore.Lease
				err   error
			)
			if customDial != nil {
				lease, err = customDial(ctx, h)
			} else if pool != nil {
				// 透传 batchCtx（不额外套短硬超时）：pool.Acquire 内部自带按阶段连接/握手超时，且在人工核验指纹或 2FA 弹窗时自动暂停计时
				lease, err = pool.Acquire(ctx, h)
			} else {
				err = i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
			}
			if err != nil {
				return err
			}

			var delivery atomic.Int32
			delivered := make(chan struct{})
			a.updateUI(func() {
				if !delivery.CompareAndSwap(0, 1) {
					return
				}
				defer close(delivered)
				if a.sshWS != ws || ctx.Err() != nil || a.isSSHVaultLocked() {
					if lease != nil && pool != nil {
						pool.Release(lease.HostID, true)
					}
					return
				}
				var dir sshSplitDir
				uiMu.Lock()
				if mode == "grid" {
					if openedPane > 0 {
						if openedPane%2 == 1 {
							dir = splitHorizontal
						} else {
							dir = splitVertical
						}
					}
					openedPane++
				}
				uiMu.Unlock()
				if lease == nil {
					return
				}
				if tabID := a.connectSSHHostWithPreAcquiredLease(h, dir, "", lease); tabID != "" {
					uiMu.Lock()
					targetTabIDs[tabID] = true
					uiMu.Unlock()
				}
			})
			select {
			case <-delivered:
			case <-ctx.Done():
				if delivery.CompareAndSwap(0, 2) && lease != nil && pool != nil {
					pool.Release(lease.HostID, true)
				}
				return ctx.Err()
			}
			return nil
		}, nil)

		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			uiMu.Lock()
			if withBroadcast && len(targetTabIDs) > 0 {
				ws.broadcastAll = false
				ws.broadcastMembers = targetTabIDs
				ws.broadcastEnabled = true
			}
			uiMu.Unlock()

			if summary.PausedOnAuthError {
				a.pushToast(
					i18n.T("t_ssh_batch_auth_paused_title"),
					i18n.Tf("t_ssh_batch_auth_paused_msg", i18n.Args{
						"host":    summary.FirstAuthErrHost,
						"skipped": summary.SkippedCount,
					}),
					"error",
				)
			} else if summary.FailedCount > 0 {
				a.pushToast(
					i18n.T("t_ssh_batch_partial_fail_title"),
					i18n.Tf("t_ssh_batch_partial_fail_msg", i18n.Args{
						"ok":   summary.ConnectedCount,
						"fail": summary.FailedCount,
					}),
					"warning",
				)
			}
			if onDone != nil {
				onDone(summary)
			}
		})
	}()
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
	folderByID := make(map[string]sshcore.Folder, len(foldersSnap))
	for _, f := range foldersSnap {
		folderByID[f.ID] = f
	}
	if a.isDemo() {
		okCnt := 0
		for _, h := range hostsCopy {
			eff, _ := sshcore.ResolveEffectiveHostWithMap(h, folderByID)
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
				ctx, cancel := context.WithTimeout(sshcore.WithInteractiveAuth(context.Background(), false), 10*time.Second)
				defer cancel()
				eff, _ := sshcore.ResolveEffectiveHostWithMap(hc, folderByID)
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
			ws.treeRev++
		} else {
			if ro := a.sshStorageReadOnlyErr(); ro != "" {
				a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
				return
			}
			if err := ws.store.ApplyPermanentTreeSort(mode, ws.activeHostIDs); err != nil {
				a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
				return
			}
			a.reloadSSHHostsAndFoldersOnly()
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
			ws.treeRev++
			ws.expandedRev++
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
		a.reloadSSHHostsOnly()
		if m.TargetFolder != "" {
			ws.folderExpanded[m.TargetFolder] = true
			ws.expandedRev++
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
		ws.treeRev++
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
	a.reloadSSHHostsOnly()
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
			ws.treeRev++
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
		ws.treeRev++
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
			ws.treeRev++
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

func (a *Module) isSSHMultiSelectActive() bool {
	ws := a.sshWS
	return ws != nil && (ws.multiSelectMode || len(ws.selectedHostIDs) > 0 || len(ws.selectedFolderIDs) > 0)
}

func (a *Module) toggleSSHMultiSelectMode() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	if a.isSSHMultiSelectActive() {
		a.clearSelectedSSHHosts()
		return
	}
	ws.multiSelectMode = true
	ws.selectionRev++
	a.bumpTree()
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
		wasOnly := len(ws.selectedHostIDs) == 1 && ws.selectedHostIDs[hostID] && len(ws.selectedFolderIDs) == 0
		clear(ws.selectedHostIDs)
		if ws.selectedFolderIDs != nil {
			clear(ws.selectedFolderIDs)
		}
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
	ws.selectionRev++
	a.bumpTree()
}

func (a *Module) toggleSelectSSHFolder(folderID string) {
	ws := a.sshWS
	folderID = strings.TrimSpace(folderID)
	if ws == nil || folderID == "" {
		return
	}
	a.touchSSHVaultActivity()
	if ws.selectedFolderIDs == nil {
		ws.selectedFolderIDs = map[string]bool{}
	}
	if ws.selectedFolderIDs[folderID] {
		delete(ws.selectedFolderIDs, folderID)
	} else {
		ws.selectedFolderIDs[folderID] = true
	}
	ws.selectionRev++
	a.bumpTree()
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
	ws.selectionRev++
	a.bumpTree()
}

func (a *Module) selectAllVisibleSSHTreeItems(visibleFolderIDs, visibleHostIDs []string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	if ws.selectedFolderIDs == nil {
		ws.selectedFolderIDs = map[string]bool{}
	}
	if ws.selectedHostIDs == nil {
		ws.selectedHostIDs = map[string]bool{}
	}
	for _, fid := range visibleFolderIDs {
		if fid != "" {
			ws.selectedFolderIDs[fid] = true
		}
	}
	for _, hid := range visibleHostIDs {
		if hid != "" {
			ws.selectedHostIDs[hid] = true
		}
	}
	ws.multiSelectMode = true
	ws.selectionRev++
	a.bumpTree()
}

func (a *Module) clearSSHSelectionOnly() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if ws.selectedHostIDs != nil {
		clear(ws.selectedHostIDs)
	}
	if ws.selectedFolderIDs != nil {
		clear(ws.selectedFolderIDs)
	}
	ws.selectionRev++
	a.bumpTree()
}

func (a *Module) clearSelectedSSHHosts() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	changed := ws.multiSelectMode || len(ws.selectedHostIDs) > 0 || len(ws.selectedFolderIDs) > 0
	if ws.selectedHostIDs != nil {
		clear(ws.selectedHostIDs)
	}
	if ws.selectedFolderIDs != nil {
		clear(ws.selectedFolderIDs)
	}
	ws.multiSelectMode = false
	if changed {
		ws.selectionRev++
	}
}

func (a *Module) selectedSSHFolderIDList() []string {
	ws := a.sshWS
	if ws == nil || len(ws.selectedFolderIDs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(ws.selectedFolderIDs))
	for _, f := range ws.folders {
		if ws.selectedFolderIDs[f.ID] {
			ids = append(ids, f.ID)
		}
	}
	return ids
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
	a.deleteSelectedSSHItems()
}

func (a *Module) deleteSelectedSSHItems() {
	folderIDs := a.selectedSSHFolderIDList()
	hostIDs := a.selectedSSHHostIDList()
	if len(folderIDs) == 0 && len(hostIDs) == 0 {
		a.clearSelectedSSHHosts()
		return
	}
	a.deleteSSHFoldersAndHosts(folderIDs, hostIDs)
}

func (a *Module) deleteSSHFolderWithHosts(folderID string) {
	folderID = strings.TrimSpace(folderID)
	if folderID == "" {
		return
	}
	a.deleteSSHFoldersAndHosts([]string{folderID}, nil)
}

func (a *Module) deleteSSHFoldersAndHosts(folderIDs, hostIDs []string) {
	ws := a.sshWS
	if ws == nil || (len(folderIDs) == 0 && len(hostIDs) == 0) {
		return
	}
	delFolderIDs, delHostIDs := sshcore.CollectFoldersAndHostsForDelete(ws.folders, ws.hosts, folderIDs, hostIDs)
	if len(delFolderIDs) == 0 && len(delHostIDs) == 0 {
		a.clearSelectedSSHHosts()
		return
	}
	delFSet := make(map[string]bool, len(delFolderIDs))
	for _, id := range delFolderIDs {
		delFSet[id] = true
	}
	delHSet := make(map[string]bool, len(delHostIDs))
	for _, id := range delHostIDs {
		delHSet[id] = true
	}

	var deletedFolders, deletedHosts int
	if a.isDemo() {
		nextF, nextH, df, dh := sshcore.DeleteFoldersAndHostsMemory(ws.folders, ws.hosts, folderIDs, hostIDs)
		ws.folders = nextF
		ws.hosts = nextH
		deletedFolders, deletedHosts = df, dh
		for id := range delFSet {
			delete(ws.folderExpanded, id)
		}
		for id := range delHSet {
			delete(ws.activeHostIDs, id)
			delete(ws.testResults, id)
			delete(ws.testingHost, id)
		}
		if delHSet[ws.selectedHostID] {
			ws.selectedHostID = ""
		}
		if delFSet[ws.inlineRenameFolderID] {
			ws.inlineRenameFolderID = ""
			ws.inlineRenameText = ""
		}
		ws.treeRev++
		ws.expandedRev++
	} else {
		if ro := a.sshStorageReadOnlyErr(); ro != "" {
			a.pushToast(i18n.T("t_ssh_toast_host_delete_failed"), ro, "error")
			return
		}
		if ws.store != nil {
			df, dh, err := ws.store.DeleteFoldersAndHosts(folderIDs, hostIDs)
			if err != nil {
				a.pushToast(i18n.T("t_ssh_toast_host_delete_failed"), i18n.FormatError(err), "error")
				a.reloadSSHHostsAndFoldersOnly()
				a.reloadSSHTunnelsOnly()
				return
			}
			deletedFolders, deletedHosts = df, dh
		}
		for id := range delFSet {
			delete(ws.folderExpanded, id)
		}
		for id := range delHSet {
			delete(ws.activeHostIDs, id)
			delete(ws.testResults, id)
			delete(ws.testingHost, id)
		}
		if delHSet[ws.selectedHostID] {
			ws.selectedHostID = ""
		}
		if delFSet[ws.inlineRenameFolderID] {
			ws.inlineRenameFolderID = ""
			ws.inlineRenameText = ""
		}
		a.reloadSSHHostsAndFoldersOnly()
		a.reloadSSHTunnelsOnly()
	}

	a.clearSelectedSSHHosts()
	a.bumpTreeAndChrome()
	switch {
	case deletedFolders > 0 && deletedHosts > 0:
		a.pushToast(
			i18n.T("t_ssh_tree_batch_deleted_items"),
			i18n.Tf("t_ssh_tree_batch_deleted_summary", i18n.Args{"folders": deletedFolders, "hosts": deletedHosts}),
			"info",
		)
	case deletedFolders > 0:
		a.pushToast(
			i18n.T("t_ssh_tree_batch_deleted_items"),
			i18n.Tf("t_ssh_tree_batch_deleted_folders_summary", i18n.Args{"folders": deletedFolders}),
			"info",
		)
	default:
		a.pushToast(
			i18n.T("t_ssh_tree_batch_deleted"),
			i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": deletedHosts}),
			"info",
		)
	}
}

func (a *Module) confirmDeleteSelectedSSHItems() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	folderIDs := a.selectedSSHFolderIDList()
	hostIDs := a.selectedSSHHostIDList()
	delFolders, delHosts := sshcore.CollectFoldersAndHostsForDelete(ws.folders, ws.hosts, folderIDs, hostIDs)
	if len(delFolders) == 0 && len(delHosts) == 0 {
		return
	}
	title := i18n.T("t_ssh_tree_batch_delete_items_title")
	var msg string
	switch {
	case len(delFolders) == 0:
		title = i18n.T("t_ssh_tree_batch_delete_title")
		msg = i18n.Tf("t_ssh_tree_batch_delete_msg", i18n.Args{"count": len(delHosts)})
	case len(delHosts) == 0:
		msg = i18n.Tf("t_ssh_tree_batch_delete_folders_msg", i18n.Args{"folders": len(delFolders)})
	default:
		msg = i18n.Tf("t_ssh_tree_batch_delete_mixed_msg", i18n.Args{"folders": len(delFolders), "hosts": len(delHosts)})
	}
	a.confirm(host.ConfirmSpec{
		Title:        title,
		Message:      msg,
		ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
		Danger:       true,
		OnConfirm:    func() { a.deleteSelectedSSHItems() },
	})
}

func (a *Module) confirmDeleteSSHFolderWithHosts(f sshcore.Folder) {
	ws := a.sshWS
	if ws == nil || f.ID == "" {
		return
	}
	delFolders, delHosts := sshcore.CollectFoldersAndHostsForDelete(ws.folders, ws.hosts, []string{f.ID}, nil)
	if len(delFolders) == 0 {
		return
	}
	msg := i18n.Tf("t_ssh_confirm_delete_folder_with_hosts_msg", i18n.Args{
		"name":    f.Name,
		"folders": len(delFolders),
		"hosts":   len(delHosts),
	})
	if len(delHosts) == 0 {
		msg = i18n.Tf("t_ssh_tree_batch_delete_folders_msg", i18n.Args{"folders": len(delFolders)})
	}
	a.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_ssh_confirm_delete_folder_with_hosts_title"),
		Message:      msg,
		ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
		Danger:       true,
		OnConfirm:    func() { a.deleteSSHFolderWithHosts(f.ID) },
	})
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
		ws.treeRev++
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), ro, "error")
		return
	}
	if err := ws.store.RenameFolder(fid, newName); err != nil {
		a.pushToast(i18n.T("t_ssh_tree_move_failed"), i18n.FormatError(err), "error")
		return
	}
	a.reloadSSHFoldersOnly()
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

type sshTreeFlatRowKind uint8

const (
	sshRowFavHeader sshTreeFlatRowKind = iota
	sshRowFavHost
	sshRowDivider
	sshRowRecentHeader
	sshRowRecentHost
	sshRowEmptyManaged
	sshRowFolder
	sshRowFolderAfterSlot
	sshRowHost
	sshRowRootDropZone
	sshRowExtHeader
	sshRowExtEmpty
	sshRowExtHost
	sshRowSharedHeader
	sshRowSharedEmpty
	sshRowSharedHost
)

// sshTreeFlatRow 表示虚拟化会话树中的单行预计算渲染描述符，每行带稳定 Key 与已解析继承结果。
type sshTreeFlatRow struct {
	Kind        sshTreeFlatRowKind
	Key         string
	Count       int
	Title       string
	ParentID    string
	Depth       int
	Indent      float32
	Expanded    bool
	InlineAfter bool // 折叠目录将 after 插入条直接合入同行，展开目录延后到子树尾部
	Folder      sshcore.Folder
	Host        sshcore.HostProfile
	Eff         sshcore.HostProfile
	Inh         sshcore.HostInheritanceInfo
	ExtIdx      int
	ExtHost     sshcore.ExternalSSHConfigHost
	ExtEndpoint string
	SharedIdx   int
}

// sshTreeViewModelCache 单趟 O(H+F) 缓存整个会话树视图模型，命中时 O(1) 零分配。
type sshTreeViewModelCache struct {
	valid             bool
	vmGen             uint64
	treeRev           uint64
	expandedRev       uint64
	hostsLen          int
	foldersLen        int
	activeLen         int
	extLen            int
	sharedCatalog     *sshcore.SharedSessionCatalog
	watchLocalSSH     bool
	globalQ           string
	treeQ             string
	quickF            string
	sortMode          sshcore.TreeSortMode
	favoritesExpanded bool
	recentExpanded    bool
	extSSHExpanded    bool
	sharedExpanded    bool
	privacyMask       bool
	rows              []sshTreeFlatRow
	rowKeys           []string
	rowByKey          map[string]int
	visibleFolderIDs  []string
	visibleHostIDs    []string
}

func (c *sshTreeViewModelCache) rowForKey(key string) (sshTreeFlatRow, bool) {
	if c == nil || c.rowByKey == nil {
		return sshTreeFlatRow{}, false
	}
	idx, ok := c.rowByKey[key]
	if !ok || idx < 0 || idx >= len(c.rows) {
		return sshTreeFlatRow{}, false
	}
	return c.rows[idx], true
}

func (a *Module) ensureSSHTreeViewModel(globalQ, treeQ, quickF string) *sshTreeViewModelCache {
	ws := a.sshWS
	c := &ws.treeCache
	watchLocal := a.sshCfg.WatchLocalSSHConfig
	if c.valid &&
		c.treeRev == ws.treeRev &&
		c.expandedRev == ws.expandedRev &&
		c.hostsLen == len(ws.hosts) &&
		c.foldersLen == len(ws.folders) &&
		c.activeLen == len(ws.activeHostIDs) &&
		c.extLen == len(ws.extSSHHosts) &&
		c.sharedCatalog == ws.sharedCatalog &&
		c.watchLocalSSH == watchLocal &&
		c.globalQ == globalQ &&
		c.treeQ == treeQ &&
		c.quickF == quickF &&
		c.sortMode == ws.treeSortMode &&
		c.favoritesExpanded == ws.favoritesExpanded &&
		c.recentExpanded == ws.recentExpanded &&
		c.extSSHExpanded == ws.extSSHExpanded &&
		c.sharedExpanded == ws.sharedExpanded &&
		c.privacyMask == a.privacyMask() {
		return c
	}

	// 1. 单趟构建 folderByID 与 childFolders 邻接表
	folderByID := make(map[string]sshcore.Folder, len(ws.folders))
	childFolders := make(map[string][]sshcore.Folder, len(ws.folders)+1)
	for _, f := range ws.folders {
		folderByID[f.ID] = f
		childFolders[f.ParentID] = append(childFolders[f.ParentID], f)
	}
	for pid, list := range childFolders {
		childFolders[pid] = sshcore.SortFoldersSlice(list, ws.treeSortMode)
	}

	// 2. 单趟解析所有主机继承配置并按过滤条件归类（favorites / recent / folder buckets）
	type resolvedHostItem struct {
		raw sshcore.HostProfile
		eff sshcore.HostProfile
		inh sshcore.HostInheritanceInfo
	}
	resolvedByID := make(map[string]resolvedHostItem, len(ws.hosts))
	hostsByFolder := make(map[string][]sshcore.HostProfile, len(ws.folders)+1)
	var pinned []sshcore.HostProfile
	var recent []sshcore.HostProfile

	for _, h := range ws.hosts {
		eff, inh := sshcore.ResolveEffectiveHostWithMap(h, folderByID)
		if !a.sshHostMatchesTreeFilter(h, eff, globalQ, treeQ, quickF) {
			continue
		}
		resolvedByID[h.ID] = resolvedHostItem{raw: h, eff: eff, inh: inh}
		hostsByFolder[h.FolderID] = append(hostsByFolder[h.FolderID], h)
		if h.Pinned {
			pinned = append(pinned, h)
		}
		if h.LastUsedAt > 0 {
			recent = append(recent, h)
		}
	}
	for fid, list := range hostsByFolder {
		hostsByFolder[fid] = sshcore.SortHostsSlice(list, ws.treeSortMode, ws.activeHostIDs)
	}
	if len(pinned) > 1 {
		pinned = sshcore.SortHostsSlice(pinned, ws.treeSortMode, ws.activeHostIDs)
	}
	if len(recent) > 1 {
		sort.SliceStable(recent, func(i, j int) bool {
			if recent[i].LastUsedAt != recent[j].LastUsedAt {
				return recent[i].LastUsedAt > recent[j].LastUsedAt
			}
			return recent[i].Name < recent[j].Name
		})
	}
	if len(recent) > 5 {
		recent = recent[:5]
	}

	// 3. 自底向上 O(F) 记忆化统计各目录递归匹配主机数（带环路保护）
	countByFolder := make(map[string]int, len(ws.folders))
	countComputed := make(map[string]bool, len(ws.folders))
	countInStack := make(map[string]bool, 16)
	var calcCount func(fid string) int
	calcCount = func(fid string) int {
		if countComputed[fid] {
			return countByFolder[fid]
		}
		if countInStack[fid] {
			return 0
		}
		countInStack[fid] = true
		n := len(hostsByFolder[fid])
		for _, sub := range childFolders[fid] {
			n += calcCount(sub.ID)
		}
		delete(countInStack, fid)
		countComputed[fid] = true
		countByFolder[fid] = n
		return n
	}
	for _, f := range ws.folders {
		calcCount(f.ID)
	}

	rows := make([]sshTreeFlatRow, 0, len(ws.hosts)+len(ws.folders)+16)
	visibleFolderIDs := make([]string, 0, len(ws.folders))
	visibleHostIDs := make([]string, 0, len(resolvedByID))

	// 4.1 收藏分组
	if len(pinned) > 0 {
		rows = append(rows, sshTreeFlatRow{
			Kind:  sshRowFavHeader,
			Key:   "sec-fav",
			Count: len(pinned),
		})
		if ws.favoritesExpanded {
			for _, h := range pinned {
				item := resolvedByID[h.ID]
				rows = append(rows, sshTreeFlatRow{
					Kind: sshRowFavHost,
					Key:  "fav-" + h.ID,
					Host: h,
					Eff:  item.eff,
				})
			}
			rows = append(rows, sshTreeFlatRow{Kind: sshRowDivider, Key: "div-fav"})
		}
	}

	// 4.2 最近连接分组
	if len(recent) > 0 {
		rows = append(rows, sshTreeFlatRow{
			Kind:  sshRowRecentHeader,
			Key:   "sec-rec",
			Count: len(recent),
		})
		if ws.recentExpanded {
			for _, h := range recent {
				item := resolvedByID[h.ID]
				rows = append(rows, sshTreeFlatRow{
					Kind: sshRowRecentHost,
					Key:  "rec-" + h.ID,
					Host: h,
					Eff:  item.eff,
				})
			}
			rows = append(rows, sshTreeFlatRow{Kind: sshRowDivider, Key: "div-rec"})
		}
	}

	// 4.3 托管会话树主体扁平展开
	hasFilter := globalQ != "" || treeQ != "" || quickF != "all"
	if len(ws.hosts) == 0 && len(ws.folders) == 0 {
		rows = append(rows, sshTreeFlatRow{Kind: sshRowEmptyManaged, Key: "empty-managed"})
	} else {
		visited := make(map[string]bool, 32)
		var flatten func(parentID string, depth int)
		flatten = func(parentID string, depth int) {
			if parentID != "" {
				if visited[parentID] {
					return
				}
				visited[parentID] = true
				defer delete(visited, parentID)
			}
			indent := float32(min(depth, 8) * 12)
			for _, f := range childFolders[parentID] {
				if visited[f.ID] {
					continue
				}
				hostCount := countByFolder[f.ID]
				if hasFilter && hostCount == 0 {
					lowerName := strings.ToLower(f.Name)
					nameMatch := (globalQ == "" || strings.Contains(lowerName, globalQ)) &&
						(treeQ == "" || strings.Contains(lowerName, treeQ)) &&
						quickF == "all"
					if !nameMatch {
						continue
					}
				}
				expanded := ws.folderExpanded[f.ID]
				if hasFilter {
					expanded = true
				}
				visibleFolderIDs = append(visibleFolderIDs, f.ID)
				rows = append(rows, sshTreeFlatRow{
					Kind:        sshRowFolder,
					Key:         "fld-" + f.ID,
					ParentID:    parentID,
					Depth:       depth,
					Indent:      indent,
					Count:       hostCount,
					Expanded:    expanded,
					InlineAfter: !expanded,
					Folder:      f,
				})
				if expanded {
					flatten(f.ID, depth+1)
					rows = append(rows, sshTreeFlatRow{
						Kind:     sshRowFolderAfterSlot,
						Key:      "fld-after-" + f.ID,
						ParentID: parentID,
						Folder:   f,
					})
				}
			}
			for _, h := range hostsByFolder[parentID] {
				item := resolvedByID[h.ID]
				visibleHostIDs = append(visibleHostIDs, h.ID)
				rows = append(rows, sshTreeFlatRow{
					Kind:     sshRowHost,
					Key:      "host-" + h.ID,
					ParentID: parentID,
					Indent:   indent,
					Host:     h,
					Eff:      item.eff,
					Inh:      item.inh,
				})
			}
		}
		flatten("", 0)
	}

	// 4.4 底部「移至根目录」放置区 + 只读订阅分隔线
	rows = append(rows, sshTreeFlatRow{Kind: sshRowRootDropZone, Key: "drop-root"})
	rows = append(rows, sshTreeFlatRow{Kind: sshRowDivider, Key: "div-sub"})

	// 4.5 只读订阅 ~/.ssh/config
	if watchLocal {
		var filteredExt []sshcore.ExternalSSHConfigHost
		for _, e := range ws.extSSHHosts {
			if globalQ != "" || treeQ != "" {
				hay := strings.ToLower(e.Alias + " " + e.Host + " " + e.User)
				if globalQ != "" && !strings.Contains(hay, globalQ) {
					continue
				}
				if treeQ != "" && !strings.Contains(hay, treeQ) {
					continue
				}
			}
			filteredExt = append(filteredExt, e)
		}
		rows = append(rows, sshTreeFlatRow{
			Kind:  sshRowExtHeader,
			Key:   "sec-ext",
			Count: len(filteredExt),
		})
		if ws.extSSHExpanded {
			if len(filteredExt) == 0 {
				rows = append(rows, sshTreeFlatRow{Kind: sshRowExtEmpty, Key: "ext-empty"})
			} else {
				for idx, ec := range filteredExt {
					port := ec.Port
					if port <= 0 {
						port = 22
					}
					ep := fmt.Sprintf("%s@%s:%d", firstNonEmpty(ec.User, "root"), ec.Host, port)
					rows = append(rows, sshTreeFlatRow{
						Kind:        sshRowExtHost,
						Key:         fmt.Sprintf("ext-%d-%s", idx, ec.Alias),
						ExtIdx:      idx,
						ExtHost:     ec,
						ExtEndpoint: ep,
					})
				}
			}
		}
	}

	// 4.6 只读团队共享清单
	var filteredShared []struct {
		raw sshcore.HostProfile
		eff sshcore.HostProfile
	}
	if ws.sharedCatalog != nil {
		sharedByID := make(map[string]sshcore.Folder, len(ws.sharedCatalog.Folders))
		for _, sf := range ws.sharedCatalog.Folders {
			sharedByID[sf.ID] = sf
		}
		for _, h := range ws.sharedCatalog.Hosts {
			eff, _ := sshcore.ResolveEffectiveHostWithMap(h, sharedByID)
			if globalQ != "" || treeQ != "" {
				hay := strings.ToLower(h.Name + " " + h.Host + " " + eff.User + " " + eff.EnvTier + " " + strings.Join(h.Tags, " "))
				if globalQ != "" && !strings.Contains(hay, globalQ) {
					continue
				}
				if treeQ != "" && !strings.Contains(hay, treeQ) {
					continue
				}
			}
			filteredShared = append(filteredShared, struct {
				raw sshcore.HostProfile
				eff sshcore.HostProfile
			}{raw: h, eff: eff})
		}
	}
	sharedTitle := ""
	if ws.sharedCatalog != nil && ws.sharedCatalog.Name != "" {
		sharedTitle = ws.sharedCatalog.Name
	}
	rows = append(rows, sshTreeFlatRow{
		Kind:  sshRowSharedHeader,
		Key:   "sec-shared",
		Count: len(filteredShared),
		Title: sharedTitle,
	})
	if ws.sharedExpanded {
		if len(filteredShared) == 0 {
			rows = append(rows, sshTreeFlatRow{Kind: sshRowSharedEmpty, Key: "sh-empty"})
		} else {
			for idx, item := range filteredShared {
				rows = append(rows, sshTreeFlatRow{
					Kind:      sshRowSharedHost,
					Key:       fmt.Sprintf("sh-%d-%s", idx, item.raw.ID),
					SharedIdx: idx,
					Host:      item.raw,
					Eff:       item.eff,
				})
			}
		}
	}

	rowKeys := make([]string, len(rows))
	rowByKey := make(map[string]int, len(rows))
	for i := range rows {
		rowKeys[i] = rows[i].Key
		rowByKey[rows[i].Key] = i
	}

	nextGen := c.vmGen + 1
	*c = sshTreeViewModelCache{
		valid:             true,
		vmGen:             nextGen,
		treeRev:           ws.treeRev,
		expandedRev:       ws.expandedRev,
		hostsLen:          len(ws.hosts),
		foldersLen:        len(ws.folders),
		activeLen:         len(ws.activeHostIDs),
		extLen:            len(ws.extSSHHosts),
		sharedCatalog:     ws.sharedCatalog,
		watchLocalSSH:     watchLocal,
		globalQ:           globalQ,
		treeQ:             treeQ,
		quickF:            quickF,
		sortMode:          ws.treeSortMode,
		favoritesExpanded: ws.favoritesExpanded,
		recentExpanded:    ws.recentExpanded,
		extSSHExpanded:    ws.extSSHExpanded,
		sharedExpanded:    ws.sharedExpanded,
		privacyMask:       a.privacyMask(),
		rows:              rows,
		rowKeys:           rowKeys,
		rowByKey:          rowByKey,
		visibleFolderIDs:  visibleFolderIDs,
		visibleHostIDs:    visibleHostIDs,
	}
	return c
}

func (a *Module) countHostsInFolderRecursiveV2(folderID, globalQ, treeQ, quickFilter string, visited map[string]bool) int {
	ws := a.sshWS
	folderByID := make(map[string]sshcore.Folder, len(ws.folders))
	for _, f := range ws.folders {
		folderByID[f.ID] = f
	}
	return a.countHostsInFolderRecursiveWithMap(folderID, globalQ, treeQ, quickFilter, visited, folderByID)
}

func (a *Module) countHostsInFolderRecursiveWithMap(folderID, globalQ, treeQ, quickFilter string, visited map[string]bool, folderByID map[string]sshcore.Folder) int {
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
		eff, _ := sshcore.ResolveEffectiveHostWithMap(h, folderByID)
		if !a.sshHostMatchesTreeFilter(h, eff, globalQ, treeQ, quickFilter) {
			continue
		}
		n++
	}
	for _, f := range ws.folders {
		if f.ParentID == folderID {
			n += a.countHostsInFolderRecursiveWithMap(f.ID, globalQ, treeQ, quickFilter, visited, folderByID)
		}
	}
	return n
}

func (a *Module) renderSSHSessionTreePanelV2(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	treeFilterRev := ui.NewSignal(uint64(0))
	filterSig := uikit.BindString(&ws.treeFilter, func(_ string) {
		treeFilterRev.Set(treeFilterRev.Peek() + 1)
	})
	ui.Watch(func() string {
		a.treeRev.Track()
		return ws.treeFilter
	}, func(next, _ string) {
		if filterSig.Peek() != next {
			filterSig.Set(next)
		}
	})
	latestVM := func() *sshTreeViewModelCache {
		globalQ := strings.ToLower(strings.TrimSpace(a.searchQuery()))
		if a.activeModule() != host.ModuleSSH {
			globalQ = ""
		}
		treeQ := strings.ToLower(strings.TrimSpace(ws.treeFilter))
		quickF := firstNonEmpty(ws.treeQuickFilter, "all")
		return a.ensureSSHTreeViewModel(globalQ, treeQ, quickF)
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		// 1. 操作条：新建主机 / 新建分组 / 密钥库 / 宏 / 文件分享 / 导入 / 导出 / 测速 + 锁屏状态（稳定挂载）
		ui.Row().Style(s.Padding(6, 8, 5, 8), s.Gap(4), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
			a.renderSSHTinyBtn(p, "ssh-add-host", uikit.IconPlus, i18n.T("t_ssh_action_add_host"), false, func() {
				a.openNewHostModal("")
				a.bumpModal()
			})
			a.renderSSHTinyBtn(p, "ssh-add-folder", uikit.IconFolderPlus, i18n.T("t_ssh_action_add_folder"), false, func() {
				a.openNewFolderModal("")
				a.bumpModal()
			})
			a.renderSSHTinyBtnReactive(p, "ssh-key-vault",
				func() *ui.SVG { return uikit.IconKey },
				func() string { return i18n.T("t_ssh_action_key_vault") },
				func() bool { a.modalRev.Track(); return ws.keyVaultModal.Open },
				func() {
					a.openKeyVaultModal()
					a.bumpModal()
				})
			a.renderSSHTinyBtnReactive(p, "ssh-macros",
				func() *ui.SVG { return uikit.IconBolt },
				func() string { return i18n.T("t_ssh_action_macros") },
				func() bool { a.modalRev.Track(); return ws.macroModal.Open },
				func() {
					a.openMacroModal()
					a.bumpModal()
				})
			a.renderSSHTinyBtnReactive(p, "ssh-http-share",
				func() *ui.SVG { return uikit.IconGlobe },
				func() string { return i18n.T("t_ssh_action_http_share") },
				func() bool { a.modalRev.Track(); return ws.httpShareModal.Open },
				func() {
					a.openHTTPShareModal()
					a.bumpModal()
				})
			a.renderSSHTinyBtn(p, "ssh-import", uikit.IconDownload, i18n.T("t_ssh_action_import"), false, func() {
				a.openSSHImportModal("paste")
				a.bumpModal()
			})
			a.renderSSHTinyBtn(p, "ssh-export", uikit.IconUpload, i18n.T("t_ssh_action_export"), false, func() {
				a.openSSHExportModal(sshcore.ExportFormatURI)
				a.bumpModal()
			})
			a.renderSSHTinyBtnReactive(p, "ssh-probe-all",
				func() *ui.SVG { return uikit.IconMonitor },
				func() string {
					a.treeRev.Track()
					if ws.batchTesting {
						return i18n.T("t_ssh_action_probing")
					}
					return i18n.T("t_ssh_action_probe_all")
				},
				func() bool { a.treeRev.Track(); return ws.batchTesting },
				func() {
					a.testAllHostsAsync()
					a.bumpTree()
				})
			// 锁屏状态按钮 + 隐私模式切换 + 多选批量管理开关
			a.renderSSHVaultLockTreeBtn(p)
			ui.DynamicOn(func() struct {
				mask   bool
				locale string
			} {
				a.treeRev.Track()
				return struct {
					mask   bool
					locale string
				}{a.privacyMask(), i18n.Active()}
			}, func(pk struct {
				mask   bool
				locale string
			}) {
				uikit.RenderPrivacyToggleButton(p, "ssh-privacy", pk.mask, true, a.togglePrivacyMask)
			})
			a.renderSSHTinyBtnReactive(p, "ssh-multi-select",
				func() *ui.SVG { return uikit.IconCheck },
				func() string {
					a.treeRev.Track()
					lbl := i18n.T("t_ssh_tree_multi_select")
					if cnt := len(ws.selectedFolderIDs) + len(ws.selectedHostIDs); cnt > 0 {
						return fmt.Sprintf("%s %d", lbl, cnt)
					}
					return lbl
				},
				func() bool {
					a.treeRev.Track()
					return a.isSSHMultiSelectActive()
				},
				func() {
					a.toggleSSHMultiSelectMode()
				})
			ui.Spacer()

			ui.Text(func() string {
				a.treeRev.Track()
				return fmt.Sprintf("%d", len(ws.hosts))
			}).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		})

		// 2. 独立树过滤框（常驻不丢焦） + 排序循环按钮 + 全部展开/折叠
		ui.Column().Style(s.Padding(0, 8, 5, 8), s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(25), s.Padding(0, 6), s.Gap(4), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
					ui.TextInputBase(filterSig).
						Placeholder(i18n.T("t_ssh_tree_filter_placeholder")).Key("ssh-tree-filter").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.TextColor(p.Text)).
						Label(i18n.T("t_ssh_tree_filter_label"))

					ui.Show(func() bool { return filterSig.Get() != "" }, func() {
						clr := ui.ButtonBase().Key("ssh-tree-filter-clr").Style(uikit.SizeAttr(15, 15), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).Label(i18n.T("t_ssh_action_close"))
						clr.Children(func() {
							ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.TextMuted))
						})
						clr.OnClick(func() {
							ws.treeFilter = ""
							filterSig.Set("")
							treeFilterRev.Set(treeFilterRev.Peek() + 1)
						})
					})
				})

				// 排序循环按钮（左键循环，右键含永久保存当前排序，常驻稳定挂载）
				sortHovered := ui.NewSignal(false)
				isSortActive := func() bool {
					a.treeRev.Track()
					return ws.treeSortMode != sshcore.TreeSortManual
				}
				sortLblFn := func() string {
					a.treeRev.Track()
					return sshTreeSortLabel(ws.treeSortMode)
				}
				sortFgFn := func() s.Color {
					if isSortActive() {
						return p.Accent
					}
					return p.TextSecondary
				}
				sortBtn := ui.ButtonBase().Key("ssh-tree-sort").Style(
					s.Height(25), s.Padding(0, 7), s.Radius(6), s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						if isSortActive() {
							return p.AccentSoft
						}
						if sortHovered.Get() {
							return p.CardHover
						}
						return p.Card
					}),
					s.BorderColor(func() s.Color {
						if isSortActive() {
							return p.AccentBorder
						}
						if sortHovered.Get() {
							return p.BorderStrong
						}
						return p.Border
					}),
				).Label(sortLblFn)
				sortBtn.OnHover(func(in bool) { sortHovered.Set(in) })
				sortBtn.Children(func() {
					ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(sortFgFn), s.NoShrink(true))
					ui.Text(sortLblFn).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(sortFgFn), s.SingleLine(true))
				})
				sortBtn.OnClick(uikit.Action(func() {
					a.applySSHTreeSortMode(nextSSHTreeSortMode(ws.treeSortMode), false)
					a.bumpTree()
				}))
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
						m.Item(prefix + sshTreeSortLabel(mc)).OnClick(uikit.Action(func() {
							a.applySSHTreeSortMode(mc, false)
							a.bumpTree()
						}))
					}
					m.Separator()
					m.Item(i18n.T("t_ssh_tree_sort_save_permanent")).OnClick(uikit.Action(func() {
						a.applySSHTreeSortMode(ws.treeSortMode, true)
						a.bumpTree()
					}))
				})
			})

			// 紧凑筛选芯片（全部 / 在线 / 收藏 / PROD）+ 全部展开 / 全部折叠（稳定挂载）
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
				chips := []struct {
					id    string
					label string
				}{
					{"all", i18n.T("t_ssh_tree_chip_all")},
					{"online", i18n.T("t_ssh_tree_chip_online")},
					{"pinned", i18n.T("t_ssh_tree_chip_pinned")},
					{"prod", "PROD"},
				}
				for _, chipItem := range chips {
					ch := chipItem
					a.renderSSHTreeMiniChipReactive(p, "qf-"+ch.id, ch.label,
						func() bool {
							a.treeRev.Track()
							return firstNonEmpty(ws.treeQuickFilter, "all") == ch.id
						},
						func() {
							ws.treeQuickFilter = ch.id
							a.bumpTree()
						})
				}
				ui.Spacer()
				a.renderSSHTreeMiniChip(p, "exp-all", i18n.T("t_ssh_tree_expand_all"), false, func() {
					a.setAllSSHFoldersExpanded(true)
					a.bumpTree()
				})
				a.renderSSHTreeMiniChip(p, "col-all", i18n.T("t_ssh_tree_collapse_all"), false, func() {
					a.setAllSSHFoldersExpanded(false)
					a.bumpTree()
				})
			})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		// 4. 虚拟化滚动区：使用可比较的 rowKey ([]string) 驱动 ui.List，确保行宿主元素跨刷新稳定不卸载；
		// 右键菜单挂载于稳定外层 lr.Element()，避免无关 UIRev / 后台 tick / 悬停状态变化导致弹出菜单消失。
		ui.List(func() []string {
			a.treeRev.Track()
			uikit.TrackQuery()
			_ = treeFilterRev.Get()
			return latestVM().rowKeys
		}, func(key string) string {
			return key
		}, func(rowKey string, lr ui.ListRow) {
			lr.Element().ContextMenu(func(m *ui.Menu) {
				a.buildSSHTreeRowContextMenu(m, rowKey, latestVM)
			})
			ui.DynamicOn(func() sshTreeRowSig {
				a.treeRev.Track()
				uikit.TrackQuery()
				_ = treeFilterRev.Get()
				return a.computeSSHTreeRowSig(latestVM(), rowKey)
			}, func(sig sshTreeRowSig) {
				if sig.missing {
					return
				}
				vm := latestVM()
				row, ok := vm.rowForKey(rowKey)
				if !ok {
					return
				}
				a.renderSSHTreeFlatRow(p, row, latestVM, nil, nil)
			})
		}).EstimatedRowHeight(26).Key("ssh-tree-list").
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(3, 5, 6, 5), s.Gap(1))

		// 5. 底部多选批量操作条（进入多选模式或勾选任意分组/主机时挂载）
		ui.Show(func() bool {
			a.treeRev.Track()
			return a.isSSHMultiSelectActive()
		}, func() {
			a.renderSSHBatchActionBar(p, latestVM)
		})
	})
}

type sshTreeRowSig struct {
	missing     bool
	kind        sshTreeFlatRowKind
	title       string
	subtitle    string
	count       int
	depth       int
	indent      float32
	expanded    bool
	inlineAfter bool
	color       string
	hasInherit  bool
	renaming    bool
	selected    bool
	multiSel    bool
	multiMode   bool
	online      bool
	pinned      bool
	proto       sshcore.HostProtocol
	osFamily    string
	envTier     string
	hasJump     bool
	testing     bool
	hasTestRes  bool
	testOK      bool
	testMs      int64
	lastUsedAt  int64
	privacyMask bool
	profileHash uint64
}

func sshHostProfileHash(h, eff sshcore.HostProfile) uint64 {
	x := newSSHHash64()
	x.writeString(h.ID)
	x.writeString(h.Name)
	x.writeString(h.Host)
	x.writeInt(h.EffectivePort())
	x.writeString(h.User)
	x.writeString(string(h.AuthType))
	x.writeString(string(h.EffectiveProtocol()))
	x.writeString(eff.Host)
	x.writeInt(eff.EffectivePort())
	x.writeString(eff.User)
	x.writeString(string(eff.AuthType))
	x.writeString(string(eff.EffectiveProtocol()))
	x.writeString(eff.KeyID)
	x.writeString(eff.KeyPath)
	x.writeString(eff.JumpHostID)
	x.writeString(h.FolderID)
	x.writeBool(h.InheritFolderDefaults)
	x.writeBool(h.HasPassword)
	x.writeBool(h.HasKeyContent)
	x.writeBool(h.HasPassphrase)
	x.writeBool(h.HasTOTPSecret)
	x.writeString(eff.EnvTier)
	x.writeString(eff.StartupCmd)
	x.writeInt(eff.ConnectTimeoutSec)
	x.writeInt(eff.KeepAliveSec)
	x.writeString(eff.TermType)
	x.writeInt64(h.UpdatedAt)
	return x.sum()
}

func (a *Module) latestSSHHostProfile(fallback sshcore.HostProfile) sshcore.HostProfile {
	if fallback.ID != "" {
		if latest, ok := a.findSSHHost(fallback.ID); ok {
			return latest
		}
	}
	return fallback
}

func (a *Module) computeSSHTreeRowSig(vm *sshTreeViewModelCache, rowKey string) sshTreeRowSig {
	ws := a.sshWS
	if ws == nil || vm == nil {
		return sshTreeRowSig{missing: true}
	}
	r, ok := vm.rowForKey(rowKey)
	if !ok {
		return sshTreeRowSig{missing: true}
	}
	multiMode := a.isSSHMultiSelectActive()
	sig := sshTreeRowSig{
		kind:        r.Kind,
		privacyMask: a.privacyMask(),
	}
	switch r.Kind {
	case sshRowFavHeader:
		sig.expanded = ws.favoritesExpanded
		sig.count = r.Count
	case sshRowFavHost:
		sig.title = r.Host.Name
		sig.subtitle = r.Host.Host
		sig.proto = r.Eff.EffectiveProtocol()
		sig.envTier = r.Eff.EnvTier
		sig.online = ws.activeHostIDs[r.Host.ID]
		sig.profileHash = sshHostProfileHash(r.Host, r.Eff)
	case sshRowDivider:
		sig.title = r.Key
	case sshRowRecentHeader:
		sig.expanded = ws.recentExpanded
		sig.count = r.Count
	case sshRowRecentHost:
		sig.title = r.Host.Name
		sig.subtitle = r.Host.Host
		sig.lastUsedAt = r.Host.LastUsedAt
		sig.online = ws.activeHostIDs[r.Host.ID]
		sig.profileHash = sshHostProfileHash(r.Host, r.Eff)
	case sshRowFolder:
		f := r.Folder
		sig.title = f.Name
		sig.subtitle = r.ParentID
		sig.color = f.Color
		sig.hasInherit = f.HasInheritedDefaults()
		sig.depth = r.Depth
		sig.indent = r.Indent
		sig.count = r.Count
		sig.expanded = r.Expanded
		sig.inlineAfter = r.InlineAfter
		sig.renaming = ws.inlineRenameFolderID == f.ID
		sig.multiSel = ws.selectedFolderIDs[f.ID]
		sig.multiMode = multiMode
	case sshRowFolderAfterSlot:
		sig.title = r.Folder.ID
		sig.subtitle = r.ParentID
	case sshRowHost:
		h := r.Host
		eff := r.Eff
		sig.title = h.Name
		sig.subtitle = eff.Host + "|" + compactHostTreeEndpoint(eff)
		sig.color = r.ParentID
		sig.indent = r.Indent
		sig.proto = eff.EffectiveProtocol()
		sig.osFamily = h.OSFamily
		sig.pinned = h.Pinned
		sig.envTier = eff.EnvTier
		sig.hasJump = eff.JumpHostID != ""
		sig.hasInherit = r.Inh.HasAny()
		sig.multiSel = ws.selectedHostIDs[h.ID]
		sig.multiMode = multiMode
		sig.online = ws.activeHostIDs[h.ID]
		sig.testing = ws.testingHost[h.ID]
		sig.profileHash = sshHostProfileHash(h, eff)
		if tr, hasTR := ws.testResults[h.ID]; hasTR {
			sig.hasTestRes = true
			sig.testOK = tr.OK
			sig.testMs = tr.TotalMs
		}
	case sshRowExtHeader:
		sig.expanded = ws.extSSHExpanded
		sig.count = r.Count
	case sshRowExtHost:
		sig.title = r.ExtHost.Alias
		sig.subtitle = r.ExtEndpoint
		sig.count = r.ExtIdx
	case sshRowSharedHeader:
		sig.expanded = ws.sharedExpanded
		sig.count = r.Count
		sig.title = r.Title
	case sshRowSharedHost:
		sig.title = r.Host.Name
		sig.subtitle = r.Eff.EndpointLabel()
		sig.count = r.SharedIdx
	}
	return sig
}

func (a *Module) buildSSHTreeRowContextMenu(m *ui.Menu, rowKey string, latestVM func() *sshTreeViewModelCache) {
	ws := a.sshWS
	if ws == nil || latestVM == nil {
		return
	}
	r, ok := latestVM().rowForKey(rowKey)
	if !ok {
		return
	}
	switch r.Kind {
	case sshRowFolder:
		if ws.inlineRenameFolderID == r.Folder.ID {
			return
		}
		a.buildSSHFolderContextMenu(m, r.Folder)
	case sshRowHost, sshRowFavHost, sshRowRecentHost:
		h := r.Host
		eff := r.Eff
		if eff.ID == "" {
			eff, _ = sshcore.ResolveEffectiveHost(h, ws.folders)
		}
		a.buildSSHHostContextMenu(m, h, eff)
	case sshRowExtHost:
		a.buildSSHExtHostContextMenu(m, r.ExtHost)
	case sshRowSharedHost:
		a.buildSSHSharedHostContextMenu(m, r.Host)
	}
}

func (a *Module) buildSSHFolderContextMenu(m *ui.Menu, f sshcore.Folder) {
	ws := a.sshWS
	if ws == nil || f.ID == "" {
		return
	}
	m.Item(i18n.T("t_ssh_folder_add_host")).OnClick(uikit.Action(func() {
		a.openNewHostModal(f.ID)
		a.bumpModal()
	}))
	m.Item(i18n.T("t_ssh_folder_add_subfolder")).OnClick(uikit.Action(func() {
		a.openNewFolderModal(f.ID)
		a.bumpModal()
	}))
	m.Item(i18n.T("t_ssh_folder_menu_edit")).OnClick(uikit.Action(func() {
		a.openEditFolderModal(f)
		a.bumpModal()
	}))
	m.Item(i18n.T("t_ssh_folder_menu_rename")).OnClick(uikit.Action(func() {
		a.startInlineRenameFolder(f)
		a.bumpTree()
	}))
	selLbl := i18n.T("t_ssh_folder_menu_select")
	if ws.selectedFolderIDs[f.ID] {
		selLbl = i18n.T("t_ssh_folder_menu_unselect")
	}
	m.Item(selLbl).OnClick(uikit.Action(func() {
		a.toggleSelectSSHFolder(f.ID)
	}))
	m.Separator()
	m.Item(i18n.T("t_ssh_folder_menu_connect_tabs")).OnClick(uikit.Action(func() {
		a.connectSSHFolderAll(f.ID, "tabs", false)
	}))
	m.Item(i18n.T("t_ssh_folder_menu_connect_grid")).OnClick(uikit.Action(func() {
		a.connectSSHFolderAll(f.ID, "grid", false)
	}))
	m.Item(i18n.T("t_ssh_folder_menu_connect_broadcast")).OnClick(uikit.Action(func() {
		a.connectSSHFolderAll(f.ID, "grid", true)
	}))
	m.Item(i18n.T("t_ssh_folder_menu_cluster")).OnClick(uikit.Action(func() {
		a.openClusterRunnerForFolder(f.ID)
		a.bumpModal()
	}))
	m.Item(i18n.T("t_ssh_folder_menu_probe")).OnClick(uikit.Action(func() {
		a.testSSHFolderHostsAsync(f.ID)
	}))
	m.Separator()
	m.Item(i18n.T("t_ssh_tree_menu_move_up")).OnClick(uikit.Action(func() {
		a.stepSSHFolderOrder(f.ID, -1)
	}))
	m.Item(i18n.T("t_ssh_tree_menu_move_down")).OnClick(uikit.Action(func() {
		a.stepSSHFolderOrder(f.ID, 1)
	}))
	m.Item(i18n.T("t_ssh_tree_menu_move_to")).OnClick(uikit.Action(func() {
		a.openMoveTargetModal("folder", f.ID, nil, f.Name)
		a.bumpModal()
	}))
	m.Separator()
	m.Item(i18n.T("t_ssh_folder_delete")).OnClick(uikit.Action(func() {
		a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_folder_title"),
			Message:      i18n.Tf("t_ssh_confirm_delete_folder_msg", i18n.Args{"name": f.Name}),
			ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
			Danger:       true,
			OnConfirm:    func() { a.deleteSSHFolder(f.ID); a.bumpTreeAndChrome() },
		})
	}))
	m.Item(i18n.T("t_ssh_folder_delete_with_hosts")).Danger().OnClick(uikit.Action(func() {
		a.confirmDeleteSSHFolderWithHosts(f)
	}))
}

func (a *Module) buildSSHHostContextMenu(m *ui.Menu, h, eff sshcore.HostProfile) {
	ws := a.sshWS
	if ws == nil || h.ID == "" {
		return
	}
	proto := eff.EffectiveProtocol()
	m.Item(i18n.T("t_ssh_host_menu_connect")).OnClick(uikit.Action(func() {
		a.ConnectSSHHost(a.latestSSHHostProfile(h), "", "")
	}))
	if proto != sshcore.ProtocolRDP {
		m.Item(i18n.T("t_ssh_host_menu_split_h")).OnClick(uikit.Action(func() {
			a.ConnectSSHHost(a.latestSSHHostProfile(h), splitHorizontal, "")
		}))
		m.Item(i18n.T("t_ssh_host_menu_split_v")).OnClick(uikit.Action(func() {
			a.ConnectSSHHost(a.latestSSHHostProfile(h), splitVertical, "")
		}))
	}
	m.Item(i18n.T("t_ssh_host_menu_duplicate")).OnClick(uikit.Action(func() {
		a.duplicateSSHHost(h.ID)
	}))
	pinMenuLbl := i18n.T("t_ssh_host_menu_pin")
	if h.Pinned {
		pinMenuLbl = i18n.T("t_ssh_host_menu_unpin")
	}
	m.Item(pinMenuLbl).OnClick(uikit.Action(func() {
		a.toggleSSHHostPinned(h.ID)
	}))
	selMenuLbl := i18n.T("t_ssh_host_menu_select")
	if ws.selectedHostIDs[h.ID] {
		selMenuLbl = i18n.T("t_ssh_host_menu_unselect")
	}
	m.Item(selMenuLbl).OnClick(uikit.Action(func() {
		a.toggleSelectSSHHost(h.ID, true)
	}))
	m.Separator()
	m.Item(i18n.T("t_ssh_tree_menu_move_up")).OnClick(uikit.Action(func() {
		a.stepSSHHostOrder(h.ID, -1)
	}))
	m.Item(i18n.T("t_ssh_tree_menu_move_down")).OnClick(uikit.Action(func() {
		a.stepSSHHostOrder(h.ID, 1)
	}))
	m.Item(i18n.T("t_ssh_tree_menu_move_to")).OnClick(uikit.Action(func() {
		a.openMoveTargetModal("host", h.ID, nil, h.Name)
		a.bumpModal()
	}))
	m.Separator()
	if proto == sshcore.ProtocolSSH {
		m.Item(i18n.T("t_ssh_host_menu_test")).OnClick(uikit.Action(func() {
			a.testSavedHostAsync(eff)
		}))
		m.Item(i18n.T("t_ssh_host_menu_reset_fp")).OnClick(uikit.Action(func() {
			latest := a.latestSSHHostProfile(h)
			a.confirm(host.ConfirmSpec{
				Title:        i18n.T("t_ssh_confirm_reset_fp_title"),
				Message:      i18n.Tf("t_ssh_confirm_reset_fp_msg", i18n.Args{"name": a.sshHostLabel(latest), "endpoint": a.maskSSHEndpoint(latest.EndpointLabel())}),
				ConfirmLabel: i18n.T("t_ssh_action_confirm_reset_fp"),
				Danger:       true,
				OnConfirm:    func() { a.resetHostKnownKey(latest, nil) },
			})
		}))
		m.Item(i18n.T("t_ssh_host_menu_browse_sftp")).OnClick(uikit.Action(func() {
			ws.selectedHostID = h.ID
			ws.leftPanelTab = 1
			a.loadSFTPDirAsync(h.ID, "~")
		}))
		m.Item(i18n.T("t_ssh_host_menu_sync_agents")).OnClick(uikit.Action(func() {
			a.SyncRemoteHostAgentsAsync(h.ID)
		}))
		m.Separator()
	}
	m.Item(i18n.T("t_ssh_host_menu_edit")).OnClick(uikit.Action(func() {
		a.openEditHostModal(h)
		a.bumpModal()
	}))
	m.Item(i18n.T("t_ssh_host_menu_delete")).Danger().OnClick(uikit.Action(func() {
		a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_confirm_delete_host_title"),
			Message:      i18n.Tf("t_ssh_confirm_delete_host_msg", i18n.Args{"name": h.Name, "endpoint": a.maskSSHEndpoint(eff.EndpointLabel())}),
			ConfirmLabel: i18n.T("t_ssh_action_confirm_delete"),
			Danger:       true,
			OnConfirm:    func() { a.deleteSSHHost(h.ID); a.bumpTreeAndChrome() },
		})
	}))
}

func (a *Module) buildSSHExtHostContextMenu(m *ui.Menu, ec sshcore.ExternalSSHConfigHost) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m.Item(i18n.T("t_ssh_host_menu_connect")).OnClick(uikit.Action(func() {
		a.ConnectSSHHost(sshcore.ConvertExternalSSHConfigToProfileWithHosts(ec, "", ws.hosts), "", "")
	}))
	m.Item(i18n.T("t_ssh_tree_clone_to_managed")).OnClick(uikit.Action(func() {
		a.cloneExternalSSHConfigHost(ec)
	}))
}

func (a *Module) buildSSHSharedHostContextMenu(m *ui.Menu, sc sshcore.HostProfile) {
	m.Item(i18n.T("t_ssh_host_menu_connect")).OnClick(uikit.Action(func() {
		a.connectSharedCatalogHost(sc)
	}))
	m.Item(i18n.T("t_ssh_tree_clone_to_managed")).OnClick(uikit.Action(func() {
		_, _ = a.cloneSharedCatalogHost(sc)
	}))
}

func (a *Module) renderSSHTreeFlatRow(p uikit.Palette, r sshTreeFlatRow, latestVM func() *sshTreeViewModelCache, anyDragging *bool, hoverFold *string) {
	ws := a.sshWS
	switch r.Kind {
	case sshRowFavHeader:
		hdr := ui.ButtonBase().Key("ssh-sec-fav").Style(
			s.Width(s.Fill), s.Height(22), s.Padding(0, 5), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.SurfaceSub)),
		).Label(i18n.T("t_ssh_tree_section_favorites"))
		hdr.Children(func() {
			chev := uikit.IconChevronRight
			if ws.favoritesExpanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Icon(iconSSHStarFilled).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Warning), s.NoShrink(true))
			ui.Text(i18n.T("t_ssh_tree_section_favorites")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
			ui.Textf("%d", r.Count).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
		hdr.OnClick(uikit.Action(func() {
			ws.favoritesExpanded = !ws.favoritesExpanded
		}))

	case sshRowFavHost:
		hc := r.Host
		hostID := hc.ID
		eff := r.Eff
		online := ws.activeHostIDs[hostID]
		hoveredSig := ui.NewSignal(false)
		rowAttrs := []s.Attr{
			s.Width(s.Fill), s.Height(24), s.Padding(0, 5), s.PaddingStart(18), s.Radius(5),
			s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
			s.BorderWidth(1),
			s.Background(func() s.Color {
				a.treeRev.Track()
				if ws.selectedHostID == hostID {
					return p.CardSelected
				}
				if hoveredSig.Get() {
					return p.CardHover
				}
				return s.Transparent
			}),
			s.BorderColor(func() s.Color {
				a.treeRev.Track()
				if ws.selectedHostID == hostID {
					return p.AccentBorder
				}
				return s.Transparent
			}),
		}
		label := a.sshHostName(hc)
		row := ui.ButtonBase().Key("ssh-fav-h-"+hostID).Style(rowAttrs...).Label(label)
		row.OnHover(func(in bool) { hoveredSig.Set(in) })
		row.Children(func() {
			dotCol := p.BorderStrong
			if online {
				dotCol = p.Success
			}
			ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
			if protoBadge := sshProtocolShortBadge(eff.EffectiveProtocol()); protoBadge != "" {
				ui.Box().Style(s.Padding(0, 3), s.Radius(3), s.Background(p.PurpleSoft), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
					ui.Text(protoBadge).Style(s.FontSize(p.FS(8)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Purple), s.SingleLine(true))
				})
			}
			a.renderSSHHostNumber(p, hc)
			ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			if eff.EnvTier != "" {
				a.renderSSHEnvTierBadge(p, eff.EnvTier)
			}
			ui.Show(hoveredSig.Get, func() {
				a.renderSSHTreeInlineAction(p, "fav-go-"+hc.ID, i18n.T("t_ssh_host_btn_connect"), true, false, func() {
					ws.selectedHostID = hc.ID
					a.ConnectSSHHost(a.latestSSHHostProfile(hc), "", "")
				})
			})
		})
		row.OnClick(uikit.Action(func() {
			ws.selectedHostID = hc.ID
		}))
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
				uikit.Action(func() {
					ws.selectedHostID = hc.ID
					a.ConnectSSHHost(a.latestSSHHostProfile(hc), "", "")
				})()
			}
		})

	case sshRowDivider:
		alpha := float32(0.6)
		if r.Key == "div-sub" {
			alpha = 0.7
		}
		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider.Alpha(alpha)))

	case sshRowRecentHeader:
		hdr := ui.ButtonBase().Key("ssh-sec-rec").Style(
			s.Width(s.Fill), s.Height(22), s.Padding(0, 5), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.SurfaceSub)),
		).Label(i18n.T("t_ssh_tree_section_recent"))
		hdr.Children(func() {
			chev := uikit.IconChevronRight
			if ws.recentExpanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_ssh_tree_section_recent")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
			ui.Textf("%d", r.Count).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
		hdr.OnClick(uikit.Action(func() {
			ws.recentExpanded = !ws.recentExpanded
		}))

	case sshRowRecentHost:
		hc := r.Host
		label := a.sshHostName(hc)
		row := ui.ButtonBase().Key("ssh-rec-h-"+hc.ID).Style(
			s.Width(s.Fill), s.Height(24), s.Padding(0, 5), s.PaddingStart(18), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.CardHover)),
		).Label(label)
		row.Children(func() {
			dotCol := p.BorderStrong
			if ws.activeHostIDs[hc.ID] {
				dotCol = p.Success
			}
			ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
			a.renderSSHHostNumber(p, hc)
			ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			ui.Text(a.formatShortTime(hc.LastUsedAt)).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
		row.OnClick(uikit.Action(func() {
			ws.selectedHostID = hc.ID
		}))
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
				uikit.Action(func() {
					ws.selectedHostID = hc.ID
					a.ConnectSSHHost(a.latestSSHHostProfile(hc), "", "")
				})()
			}
		})

	case sshRowEmptyManaged:
		ui.Column().Style(s.Width(s.Fill), s.Padding(20, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))
			ui.Text(i18n.T("t_ssh_empty_no_hosts_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
			ui.Text(i18n.T("t_ssh_empty_no_hosts_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
		})

	case sshRowFolder:
		f := r.Folder
		ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
			a.renderSSHFolderInsertSlot(p, "before", r.ParentID, f.ID, false)
			if ws.inlineRenameFolderID == f.ID {
				a.renderSSHFolderInlineRenameRow(p, f, r.Indent)
			} else {
				a.renderSSHFolderRowV2WithMenu(p, f, r.Depth, r.Indent, r.Count, r.Expanded, false)
			}
			if r.InlineAfter {
				a.renderSSHFolderInsertSlot(p, "after", r.ParentID, f.ID, true)
			}
		})

	case sshRowFolderAfterSlot:
		a.renderSSHFolderInsertSlot(p, "after", r.ParentID, r.Folder.ID, true)

	case sshRowHost:
		ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
			a.renderSSHHostInsertSlot(p, "before", r.ParentID, r.Host.ID, false)
			a.renderSSHHostTreeRowV2WithMenu(p, r.Host, r.Eff, r.Inh, r.Indent, latestVM, nil, false)
			a.renderSSHHostInsertSlot(p, "after", r.ParentID, r.Host.ID, true)
		})

	case sshRowRootDropZone:
		a.renderSSHRootDropZone(p)

	case sshRowExtHeader:
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 2), s.Gap(4), s.Align(s.Center)).Children(func() {
			hdr := ui.ButtonBase().Key("ssh-sec-ext").Style(
				s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 5), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(p.SurfaceSub)),
			).Label(i18n.T("t_ssh_tree_section_ext_ssh"))
			hdr.Children(func() {
				chev := uikit.IconChevronRight
				if ws.extSSHExpanded {
					chev = uikit.IconChevronDown
				}
				ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(i18n.T("t_ssh_tree_section_ext_ssh")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
				ui.Textf("%d", r.Count).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
			hdr.OnClick(uikit.Action(func() {
				ws.extSSHExpanded = !ws.extSSHExpanded
			}))
			a.renderSSHTreeInlineAction(p, "ext-ref", i18n.T("t_ssh_action_refresh"), false, false, func() {
				a.refreshLocalSSHConfigAsync()
			})
		})

	case sshRowExtEmpty:
		ui.Text(i18n.T("t_ssh_tree_ext_empty")).Style(s.Padding(2, 18), s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))

	case sshRowExtHost:
		ec := r.ExtHost
		idx := r.ExtIdx
		hoveredSig := ui.NewSignal(false)
		row := ui.ButtonBase().Key(fmt.Sprintf("ssh-ext-%d-%s", idx, ec.Alias)).Style(
			s.Width(s.Fill), s.Height(25), s.Padding(0, 6), s.PaddingStart(18), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.CardHover)),
		).Label(ec.Alias)
		row.OnHover(func(in bool) { hoveredSig.Set(in) })
		row.Children(func() {
			ui.Text(firstNonEmpty(ec.Alias, a.maskHostOrDomain(ec.Host))).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Text(a.maskSSHEndpoint(r.ExtEndpoint)).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Show(hoveredSig.Get, func() {
				a.renderSSHTreeInlineAction(p, fmt.Sprintf("ext-cl-%d", idx), i18n.T("t_ssh_tree_clone_btn"), true, false, func() {
					a.cloneExternalSSHConfigHost(ec)
				})
			})
		})
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
				uikit.Action(func() {
					a.ConnectSSHHost(sshcore.ConvertExternalSSHConfigToProfileWithHosts(ec, "", ws.hosts), "", "")
				})()
			}
		})

	case sshRowSharedHeader:
		sharedTitle := firstNonEmpty(r.Title, i18n.T("t_ssh_tree_section_shared"))
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 2), s.Gap(4), s.Align(s.Center)).Children(func() {
			hdr := ui.ButtonBase().Key("ssh-sec-shared").Style(
				s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 5), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(p.SurfaceSub)),
			).Label(sharedTitle)
			hdr.Children(func() {
				chev := uikit.IconChevronRight
				if ws.sharedExpanded {
					chev = uikit.IconChevronDown
				}
				ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Cyan), s.NoShrink(true))
				ui.Text(sharedTitle).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
				if r.Count > 0 {
					ui.Textf("%d", r.Count).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
				}
			})
			hdr.OnClick(uikit.Action(func() {
				ws.sharedExpanded = !ws.sharedExpanded
			}))
			a.renderSSHTreeInlineAction(p, "sh-open", i18n.T("t_ssh_tree_shared_open"), false, false, func() {
				a.pickSharedSessionsFile()
			})
			a.renderSSHTreeInlineAction(p, "sh-exp", i18n.T("t_ssh_tree_shared_export"), false, false, func() {
				a.exportSharedSessionsFile()
			})
		})

	case sshRowSharedEmpty:
		ui.Text(i18n.T("t_ssh_tree_shared_empty")).Style(s.Padding(2, 18), s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))

	case sshRowSharedHost:
		sc := r.Host
		effSc := r.Eff
		idx := r.SharedIdx
		hoveredSig := ui.NewSignal(false)
		row := ui.ButtonBase().Key(fmt.Sprintf("ssh-sh-%d-%s", idx, sc.ID)).Style(
			s.Width(s.Fill), s.Height(25), s.Padding(0, 6), s.PaddingStart(18), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.CardHover)),
		).Label(sc.Name)
		row.OnHover(func(in bool) { hoveredSig.Set(in) })
		row.Children(func() {
			ui.Text(firstNonEmpty(sc.Name, a.maskHostOrDomain(sc.Host))).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
			ui.Text(a.maskSSHEndpoint(effSc.EndpointLabel())).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Show(hoveredSig.Get, func() {
				a.renderSSHTreeInlineAction(p, fmt.Sprintf("sh-cl-%d", idx), i18n.T("t_ssh_tree_clone_btn"), true, false, func() {
					_, _ = a.cloneSharedCatalogHost(sc)
				})
			})
		})
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
				uikit.Action(func() {
					a.connectSharedCatalogHost(sc)
				})()
			}
		})
	}
}

func (a *Module) renderSSHVaultLockTreeBtn(p uikit.Palette) {
	ws := a.sshWS
	hovered := ui.NewSignal(false)
	lockState := func() (locked, enabled bool) {
		a.treeRev.Track()
		a.modalRev.Track()
		if ws.vaultLock == nil {
			return false, false
		}
		return ws.vaultLock.IsLocked(), ws.vaultLock.IsEnabled()
	}
	lblFn := func() string {
		locked, enabled := lockState()
		if locked {
			return i18n.T("t_ssh_vault_btn_locked")
		}
		if enabled {
			return i18n.T("t_ssh_vault_btn_lock")
		}
		return i18n.T("t_ssh_vault_btn_setup")
	}
	iconFn := func() *ui.SVG {
		locked, enabled := lockState()
		if locked || enabled {
			return iconSSHLock
		}
		return iconSSHUnlock
	}
	fgFn := func() s.Color {
		locked, enabled := lockState()
		if locked {
			return p.Warning
		}
		if enabled {
			return p.Accent
		}
		return p.TextSecondary
	}
	btn := ui.ButtonBase().Key("st-ssh-vault-lock").Style(
		s.Height(24), s.Padding(0, 7), s.Radius(6), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			locked, enabled := lockState()
			if locked {
				return p.WarningSoft
			}
			if enabled {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.CardHover
			}
			return p.Card
		}),
		s.BorderColor(func() s.Color {
			locked, enabled := lockState()
			if locked {
				return p.Warning.Alpha(0.55)
			}
			if enabled {
				return p.AccentBorder
			}
			if hovered.Get() {
				return p.BorderStrong
			}
			return p.Border
		}),
	).Label(lblFn)
	btn.OnHover(func(in bool) { hovered.Set(in) })
	btn.Children(func() {
		ui.Icon(iconFn).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(fgFn), s.NoShrink(true))
		ui.Text(lblFn).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fgFn), s.SingleLine(true))
	})
	btn.OnClick(uikit.Action(func() {
		locked := ws.vaultLock != nil && ws.vaultLock.IsLocked()
		enabled := ws.vaultLock != nil && ws.vaultLock.IsEnabled()
		if locked {
			a.openVaultUnlockModal()
			a.bumpModal()
		} else if enabled {
			a.lockVaultNow()
			a.bumpTree()
		} else {
			a.openVaultSetupModal()
			a.bumpModal()
		}
	}))
	btn.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("t_ssh_vault_menu_manage")).OnClick(uikit.Action(func() {
			a.openVaultSetupModal()
			a.bumpModal()
		}))
		if ws.vaultLock != nil && ws.vaultLock.IsEnabled() && !ws.vaultLock.IsLocked() {
			m.Item(i18n.T("t_ssh_vault_btn_lock")).OnClick(uikit.Action(func() {
				a.lockVaultNow()
				a.bumpTree()
			}))
		}
	})
}

func (a *Module) renderSSHTreeMiniChip(p uikit.Palette, key, label string, active bool, onClick ...func()) ui.Element {
	bg, border, fg := p.Card, p.Border, p.TextSecondary
	attrs := []s.Attr{
		s.Height(21), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1),
	}
	if active {
		bg, border, fg = p.AccentSoft, p.AccentBorder, p.Accent
		attrs = append(attrs, s.Background(bg), s.BorderColor(border))
	} else {
		attrs = append(attrs, s.Background(bg), s.BorderColor(border), s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong)))
	}
	btn := ui.ButtonBase().Key("tmc-"+key).Style(attrs...).Label(label)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

func (a *Module) renderSSHFavoritesSection(p uikit.Palette, globalQ, treeQ, quickF string) {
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

	hdr := ui.ButtonBase().Key("ssh-sec-fav").Style(
		s.Width(s.Fill), s.Height(24), s.Padding(0, 6), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(p.SurfaceSub)),
	).Label(i18n.T("t_ssh_tree_section_favorites"))
	hdr.Children(func() {
		chev := uikit.IconChevronRight
		if ws.favoritesExpanded {
			chev = uikit.IconChevronDown
		}
		ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
		ui.Icon(iconSSHStarFilled).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Warning), s.NoShrink(true))
		ui.Text(i18n.T("t_ssh_tree_section_favorites")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
		ui.Textf("%d", len(pinned)).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
	})
	hdr.OnClick(uikit.Action(func() {
		ws.favoritesExpanded = !ws.favoritesExpanded
	}))
	if !ws.favoritesExpanded {
		return
	}
	for _, h := range pinned {
		hc := h
		eff, _ := sshcore.ResolveEffectiveHost(hc, ws.folders)
		online := ws.activeHostIDs[hc.ID]
		sel := ws.selectedHostID == hc.ID
		hoveredSig := ui.NewSignal(false)
		rowAttrs := []s.Attr{s.Width(s.Fill), s.Height(24), s.Padding(0, 5), s.PaddingStart(18), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer)}
		if sel {
			rowAttrs = append(rowAttrs, s.Background(p.CardSelected), s.BorderWidth(1), s.BorderColor(p.AccentBorder))
		} else {
			rowAttrs = append(rowAttrs, s.Hover(s.Background(p.CardHover)))
		}
		row := ui.ButtonBase().Key("ssh-fav-h-"+hc.ID).Style(rowAttrs...).Label(hc.Name)
		row.OnHover(func(in bool) { hoveredSig.Set(in) })
		row.Children(func() {
			dotCol := p.BorderStrong
			if online {
				dotCol = p.Success
			}
			ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
			if protoBadge := sshProtocolShortBadge(eff.EffectiveProtocol()); protoBadge != "" {
				ui.Box().Style(s.Padding(0, 3), s.Radius(3), s.Background(p.PurpleSoft), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
					ui.Text(protoBadge).Style(s.FontSize(p.FS(8)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Purple), s.SingleLine(true))
				})
			}
			ui.Text(firstNonEmpty(hc.Name, hc.Host)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			if eff.EnvTier != "" {
				a.renderSSHEnvTierBadge(p, eff.EnvTier)
			}
			ui.Show(hoveredSig.Get, func() {
				a.renderSSHTreeInlineAction(p, "fav-go-"+hc.ID, i18n.T("t_ssh_host_btn_connect"), true, false, func() {
					ws.selectedHostID = hc.ID
					a.ConnectSSHHost(a.latestSSHHostProfile(hc), "", "")
				})
			})
		})
		row.OnClick(uikit.Action(func() {
			ws.selectedHostID = hc.ID
		}))
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
				uikit.Action(func() {
					ws.selectedHostID = hc.ID
					a.ConnectSSHHost(a.latestSSHHostProfile(hc), "", "")
				})()
			}
		})
	}

	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider.Alpha(0.6)))
}

func (a *Module) renderSSHRecentSection(p uikit.Palette, globalQ, treeQ, quickF string) {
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

	hdr := ui.ButtonBase().Key("ssh-sec-rec").Style(
		s.Width(s.Fill), s.Height(24), s.Padding(0, 6), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(p.SurfaceSub)),
	).Label(i18n.T("t_ssh_tree_section_recent"))
	hdr.Children(func() {
		chev := uikit.IconChevronRight
		if ws.recentExpanded {
			chev = uikit.IconChevronDown
		}
		ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
		ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(i18n.T("t_ssh_tree_section_recent")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
		ui.Textf("%d", len(recent)).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
	})
	hdr.OnClick(uikit.Action(func() {
		ws.recentExpanded = !ws.recentExpanded
	}))
	if !ws.recentExpanded {
		return
	}
	for _, h := range recent {
		hc := h
		row := ui.ButtonBase().Key("ssh-rec-h-"+hc.ID).Style(
			s.Width(s.Fill), s.Height(24), s.Padding(0, 6), s.PaddingStart(20), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.CardHover)),
		).Label(hc.Name)
		row.Children(func() {
			dotCol := p.BorderStrong
			if ws.activeHostIDs[hc.ID] {
				dotCol = p.Success
			}
			ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
			ui.Text(firstNonEmpty(hc.Name, hc.Host)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			ui.Text(a.formatShortTime(hc.LastUsedAt)).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
		row.OnClick(uikit.Action(func() {
			ws.selectedHostID = hc.ID
		}))
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
				uikit.Action(func() {
					ws.selectedHostID = hc.ID
					a.ConnectSSHHost(a.latestSSHHostProfile(hc), "", "")
				})()
			}
		})
	}

	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider.Alpha(0.6)))
}

func (a *Module) renderSSHFolderBranchV2(p uikit.Palette, parentID string, depth int, visited map[string]bool, globalQ, treeQ, quickF string, visibleHostIDs *[]string, anyDragging *bool, hoverFold *string) {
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
	indent := float32(min(depth, 8) * 12)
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
		a.renderSSHFolderInsertSlot(p, "before", parentID, f.ID, false)

		// 文件夹行主体（内联重命名态 或 常规可拖拽行）
		if ws.inlineRenameFolderID == f.ID {
			a.renderSSHFolderInlineRenameRow(p, f, indent)
		} else {
			a.renderSSHFolderRowV2(p, f, depth, indent, hostCount, expanded, anyDragging, hoverFold)
		}

		if expanded {
			a.renderSSHFolderBranchV2(p, f.ID, depth+1, visited, globalQ, treeQ, quickF, visibleHostIDs, anyDragging, hoverFold)
		}

		// 节点后 5px 透明插入条（悬停亮 2px 蓝线，松手同级插后）
		a.renderSSHFolderInsertSlot(p, "after", parentID, f.ID, true)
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
		a.renderSSHHostInsertSlot(p, "before", parentID, h.ID, false)

		// 主机行主体
		a.renderSSHHostTreeRowV2(p, h, eff, inh, indent, visibleHostIDs, anyDragging)

		// 节点后 5px 透明插入条
		a.renderSSHHostInsertSlot(p, "after", parentID, h.ID, true)
	}
}

func (a *Module) renderSSHFolderInsertSlot(p uikit.Palette, edge, parentID, anchorID string, insertAfter bool) {
	ws := a.sshWS
	dragSig := sshTreeDragSig(ws)
	overSig := ui.NewSignal(false)
	slot := ui.Box().Key("ssh-fld-"+edge+"-"+anchorID).Style(
		s.Width(s.Fill),
		s.Height(func() s.Length {
			if overSig.Get() || dragSig.Get() || ws.isDraggingTree {
				return s.Px(5)
			}
			return s.Px(0)
		}),
		s.Align(s.Center), s.Justify(s.Center),
	)
	slot.OnDragOver(func(src sshTreeDragPayload, over bool) {
		validOver := over && src.ID != "" && (src.Kind == "host" || (src.Kind == "folder" && src.ID != anchorID && !sshcore.IsFolderCycle(src.ID, parentID, ws.folders)))
		overSig.Set(validOver)
	})
	slot.Children(func() {
		ui.Show(overSig.Get, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Radius(99), s.Background(p.Accent))
		})
	})
	slot.OnDrop(func(dsrc sshTreeDragPayload, _ ui.Point) {
		overSig.Set(false)
		if dsrc.ID == "" {
			return
		}
		uikit.Action(func() {
			switch dsrc.Kind {
			case "folder":
				if dsrc.ID != anchorID {
					a.moveSSHFolderDrop(dsrc.ID, parentID, anchorID, insertAfter)
				}
			case "host":
				a.moveSSHHostDrop(dsrc.ID, parentID, "", false)
			}
		})()
	})
}

func (a *Module) renderSSHHostInsertSlot(p uikit.Palette, edge, parentID, anchorID string, insertAfter bool) {
	ws := a.sshWS
	dragSig := sshTreeDragSig(ws)
	overSig := ui.NewSignal(false)
	slot := ui.Box().Key("ssh-host-"+edge+"-"+anchorID).Style(
		s.Width(s.Fill),
		s.Height(func() s.Length {
			if overSig.Get() || dragSig.Get() || ws.isDraggingTree {
				return s.Px(5)
			}
			return s.Px(0)
		}),
		s.Align(s.Center), s.Justify(s.Center),
	)
	slot.OnDragOver(func(src sshTreeDragPayload, over bool) {
		overSig.Set(over && src.Kind == "host" && src.ID != "" && src.ID != anchorID)
	})
	slot.Children(func() {
		ui.Show(overSig.Get, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Radius(99), s.Background(p.Accent))
		})
	})
	slot.OnDrop(func(dsrc sshTreeDragPayload, _ ui.Point) {
		overSig.Set(false)
		if dsrc.ID == "" {
			return
		}
		uikit.Action(func() {
			if dsrc.Kind == "host" && dsrc.ID != anchorID {
				a.moveSSHHostDrop(dsrc.ID, parentID, anchorID, insertAfter)
			} else if dsrc.Kind == "folder" {
				a.moveSSHFolderDrop(dsrc.ID, parentID, "", true)
			}
		})()
	})
}

func (a *Module) renderSSHFolderInlineRenameRow(p uikit.Palette, f sshcore.Folder, indent float32) {
	ws := a.sshWS
	renameSig := uikit.BindString(&ws.inlineRenameText)

	ui.Row().Key("ssh-fld-ren-"+f.ID).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 6), s.PaddingStart(6+indent), s.Gap(4), s.Radius(6), s.Background(p.Card), s.BorderWidth(1.5), s.BorderColor(p.Accent), s.Align(s.Center)).Children(func() {
		ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(folderAccentColor(p, f.Color)), s.NoShrink(true))
		ui.TextInputBase(renameSig).
			OnSubmit(uikit.Action(func() {
				a.commitInlineRenameFolder()
			})).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape && k.Mods == 0 {
					uikit.Action(func() {
						ws.inlineRenameFolderID = ""
						ws.inlineRenameText = ""
					})()
					return true
				}
				return false
			}).
			AutoFocus().
			Key("ssh-fld-ren-inp-"+f.ID).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Label(i18n.T("t_ssh_folder_menu_rename"))
		a.renderSSHTreeInlineAction(p, "ren-ok-"+f.ID, i18n.T("t_ssh_inline_save"), true, false, func() {
			a.commitInlineRenameFolder()
		})
		cls := ui.ButtonBase().Key("ren-can-"+f.ID).Style(uikit.SizeAttr(18, 18), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).Label(i18n.T("t_ssh_action_cancel"))
		cls.Children(func() {
			ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
		})
		cls.OnClick(uikit.Action(func() {
			ws.inlineRenameFolderID = ""
			ws.inlineRenameText = ""
		}))
	})
}

func (a *Module) renderSSHFolderRowV2(p uikit.Palette, f sshcore.Folder, depth int, indent float32, hostCount int, expanded bool, _ *bool, _ *string) {
	a.renderSSHFolderRowV2WithMenu(p, f, depth, indent, hostCount, expanded, true)
}

func (a *Module) renderSSHFolderRowV2WithMenu(p uikit.Palette, f sshcore.Folder, depth int, indent float32, hostCount int, expanded bool, attachMenu bool) {
	ws := a.sshWS
	multiMode := a.isSSHMultiSelectActive()
	folderSel := ws.selectedFolderIDs[f.ID]
	draggingSig := ui.NewSignal(false)
	validDropSig := ui.NewSignal(false)
	rowAttrs := []s.Attr{
		s.Width(s.Fill), s.Height(24), s.Padding(0, 5), s.PaddingStart(3 + indent), s.Radius(5),
		s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			if validDropSig.Get() {
				return p.AccentSoft
			}
			if draggingSig.Get() {
				return p.SurfaceSub.Alpha(0.5)
			}
			if folderSel {
				return p.CardSelected
			}
			return s.Transparent
		}),
		s.BorderColor(func() s.Color {
			if validDropSig.Get() {
				return p.Accent
			}
			if draggingSig.Get() || folderSel {
				return p.AccentBorder
			}
			return s.Transparent
		}),
	}
	if !folderSel {
		rowAttrs = append(rowAttrs, s.Hover(s.Background(p.SurfaceSub)))
	}
	row := ui.ButtonBase().Key("ssh-fld-v2-"+f.ID).Style(rowAttrs...).Label(f.Name)
	row.Drag(sshTreeDragPayload{Kind: "folder", ID: f.ID})
	row.OnDragging(func(active bool) {
		draggingSig.Set(active)
		setSSHTreeDraggingThisFrame(ws, active)
		if !active {
			ws.dragHoverFolderID = ""
			ws.dragHoverSince = time.Time{}
			clearDragAutoExpandWakeup(ws)
		}
	})
	row.OnDragOver(func(src sshTreeDragPayload, over bool) {
		validDrop := over && src.ID != "" && (src.Kind == "host" || (src.Kind == "folder" && src.ID != f.ID && !sshcore.IsFolderCycle(src.ID, f.ID, ws.folders)))
		validDropSig.Set(validDrop)
		if validDrop && !expanded {
			if ws.dragHoverFolderID != f.ID {
				ws.dragHoverFolderID = f.ID
				ws.dragHoverSince = time.Now()
				a.scheduleDragAutoExpandWakeup(ws, f.ID)
			}
		} else if !validDrop && ws.dragHoverFolderID == f.ID {
			ws.dragHoverFolderID = ""
			ws.dragHoverSince = time.Time{}
			clearDragAutoExpandWakeup(ws)
		}
	})
	row.OnDrop(func(dsrc sshTreeDragPayload, _ ui.Point) {
		validDropSig.Set(false)
		ws.dragHoverFolderID = ""
		ws.dragHoverSince = time.Time{}
		clearDragAutoExpandWakeup(ws)
		if dsrc.ID == "" {
			return
		}
		uikit.Action(func() {
			switch dsrc.Kind {
			case "host":
				a.moveSSHHostDrop(dsrc.ID, f.ID, "", true)
			case "folder":
				if dsrc.ID != f.ID {
					a.moveSSHFolderDrop(dsrc.ID, f.ID, "", true)
				}
			}
		})()
	})

	fldCol := folderAccentColor(p, f.Color)
	row.Children(func() {
		chev := uikit.IconChevronRight
		if expanded {
			chev = uikit.IconChevronDown
		}
		expBtn := ui.ButtonBase().Key("fexp-"+f.ID).Style(
			uikit.SizeAttr(16, 18), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Hover(s.Background(p.CardHover)),
		).Label("toggle-" + f.ID)
		expBtn.Children(func() {
			ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
		})
		expBtn.OnClick(uikit.Action(func() {
			a.toggleSSHFolderExpanded(f.ID)
			a.bumpTree()
		}))

		if multiMode {
			chkBg, chkBorder := p.Input, p.BorderStrong
			if folderSel {
				chkBg, chkBorder = p.Accent, p.Accent
			}
			chk := ui.ButtonBase().Key("fchk-"+f.ID).Style(
				uikit.SizeAttr(13, 13), s.Radius(3), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Background(chkBg), s.BorderWidth(1), s.BorderColor(chkBorder),
			).Label("select-" + f.ID)
			chk.Children(func() {
				if folderSel {
					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(8.5, 8.5), s.TextColor(p.AccentText))
				}
			})
			chk.OnClick(uikit.Action(func() {
				a.toggleSelectSSHFolder(f.ID)
			}))
		}

		if strings.TrimSpace(f.Color) != "" {
			ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(fldCol), s.NoShrink(true))
		}
		ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(12, 12), s.TextColor(fldCol), s.NoShrink(true))
		ui.Text(f.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		if depth > 8 {
			ui.Box().Style(s.Padding(0, 3.5), s.Radius(3.5), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
				ui.Textf("L%d", depth).Style(s.FontSize(p.FS(8)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
		}
		if f.HasInheritedDefaults() {
			ui.Box().Style(s.Padding(0, 3.5), s.Radius(3.5), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.NoShrink(true)).Children(func() {
				ui.Text(i18n.T("t_ssh_folder_inherit_badge")).Style(s.FontSize(p.FS(8)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent), s.SingleLine(true))
			})
		}
		if hostCount > 0 {
			ui.Textf("%d", hostCount).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
		}
	})

	row.OnClick(uikit.Action(func() {
		mods := ui.Current().Modifiers()
		if mods&(ui.Ctrl|ui.Cmd) != 0 || a.isSSHMultiSelectActive() {
			a.toggleSelectSSHFolder(f.ID)
			return
		}
		a.toggleSSHFolderExpanded(f.ID)
		a.bumpTree()
	}))

	if attachMenu {
		row.ContextMenu(func(m *ui.Menu) {
			a.buildSSHFolderContextMenu(m, f)
		})
	}
}

func compactHostTreeEndpoint(eff sshcore.HostProfile) string {
	switch eff.EffectiveProtocol() {
	case sshcore.ProtocolSSH:
		if eff.Host == "" {
			return ""
		}
		if p := eff.EffectivePort(); p > 0 && p != 22 {
			return fmt.Sprintf("%s:%d", eff.Host, p)
		}
		return eff.Host
	case sshcore.ProtocolRDP:
		if eff.Host == "" {
			return ""
		}
		if p := eff.EffectivePort(); p > 0 && p != 3389 {
			return fmt.Sprintf("%s:%d", eff.Host, p)
		}
		return eff.Host
	case sshcore.ProtocolTelnet:
		if eff.Host == "" {
			return ""
		}
		if p := eff.EffectivePort(); p > 0 && p != 23 {
			return fmt.Sprintf("%s:%d", eff.Host, p)
		}
		return eff.Host
	default:
		return eff.EndpointLabel()
	}
}

func (a *Module) renderSSHHostNumber(p uikit.Palette, h sshcore.HostProfile) {
	if a.privacyMask() && h.EffectiveProtocol() == sshcore.ProtocolSSH {
		ui.Text(strings.TrimSpace(a.sshHostPrefix(sshHostAddress(h)))).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true))
	}
}

func (a *Module) renderSSHHostTreeRowV2(p uikit.Palette, h, eff sshcore.HostProfile, inh sshcore.HostInheritanceInfo, indent float32, visibleHostIDs *[]string, _ *bool) {
	a.renderSSHHostTreeRowV2WithMenu(p, h, eff, inh, indent, nil, visibleHostIDs, true)
}

func (a *Module) renderSSHHostTreeRowV2WithMenu(p uikit.Palette, h, eff sshcore.HostProfile, inh sshcore.HostInheritanceInfo, indent float32, latestVM func() *sshTreeViewModelCache, visibleHostIDs *[]string, attachMenu bool) {
	ws := a.sshWS
	hostID := h.ID
	multiMode := a.isSSHMultiSelectActive()
	multiSel := ws.selectedHostIDs[hostID]
	online := ws.activeHostIDs[hostID]
	proto := eff.EffectiveProtocol()
	protoBadge := sshProtocolShortBadge(proto)
	latestHost := func() sshcore.HostProfile {
		if cur, ok := a.findSSHHost(h.ID); ok {
			return cur
		}
		return h
	}
	resolveVisibleHostIDs := func() []string {
		if latestVM != nil {
			return latestVM().visibleHostIDs
		}
		if visibleHostIDs != nil {
			return *visibleHostIDs
		}
		return nil
	}

	draggingSig := ui.NewSignal(false)
	hoveredSig := ui.NewSignal(false)
	rawDisplayName := firstNonEmpty(h.Name, eff.Host)
	displayName := a.sshHostName(eff)
	subEndpoint := ""
	if eff.Host != "" && !strings.Contains(strings.ToLower(rawDisplayName), strings.ToLower(eff.Host)) {
		subEndpoint = a.maskSSHEndpoint(compactHostTreeEndpoint(eff))
	}

	cardAttrs := []s.Attr{
		s.Width(s.Fill), s.Height(25), s.Padding(0, 5), s.PaddingStart(6 + indent), s.Radius(5),
		s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			a.treeRev.Track()
			if draggingSig.Get() {
				return p.SurfaceSub.Alpha(0.55)
			}
			if multiSel || ws.selectedHostID == hostID {
				return p.CardSelected
			}
			if hoveredSig.Get() {
				return p.CardHover
			}
			return s.Transparent
		}),
		s.BorderColor(func() s.Color {
			a.treeRev.Track()
			if draggingSig.Get() || multiSel || ws.selectedHostID == hostID {
				return p.AccentBorder
			}
			if hoveredSig.Get() {
				return p.Border
			}
			return s.Transparent
		}),
	}
	card := ui.ButtonBase().Key("ssh-host-v2-"+h.ID).Style(cardAttrs...).Label(displayName)
	card.Drag(sshTreeDragPayload{Kind: "host", ID: h.ID})
	card.OnHover(func(in bool) { hoveredSig.Set(in) })
	card.OnDragging(func(active bool) {
		draggingSig.Set(active)
		setSSHTreeDraggingThisFrame(ws, active)
	})
	card.Children(func() {
		// 多选模式下显示复选指示块
		if multiMode {
			chkBg, chkBorder := p.Input, p.BorderStrong
			if multiSel {
				chkBg, chkBorder = p.Accent, p.Accent
			}
			chk := ui.ButtonBase().Key("hchk-"+h.ID).Style(
				uikit.SizeAttr(13, 13), s.Radius(3), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Background(chkBg), s.BorderWidth(1), s.BorderColor(chkBorder),
			).Label("select-" + h.ID)
			chk.Children(func() {
				if multiSel {
					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(8.5, 8.5), s.TextColor(p.AccentText))
				}
			})
			chk.OnClick(uikit.Action(func() {
				a.toggleSelectSSHHost(h.ID, true)
			}))
		}

		dotCol := p.BorderStrong
		if online {
			dotCol = p.Success
		}
		ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))

		if protoBadge != "" {
			ui.Box().Style(s.Padding(0, 3), s.Radius(3), s.Background(p.PurpleSoft), s.BorderWidth(1), s.BorderColor(p.Purple.Alpha(0.3)), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
				ui.Text(protoBadge).Style(s.FontSize(p.FS(8)), s.FontWeight(s.Weight(p.FW(800))), s.TextColor(p.Purple), s.SingleLine(true))
			})
		} else {
			uikit.RenderOSIcon(p, firstNonEmpty(h.OSFamily, "linux"), 12, p.TextSecondary)
		}

		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
			nameAttrs := []s.Attr{
				s.FontSize(p.FS(11.5)),
				s.FontWeight(func() s.Weight {
					a.treeRev.Track()
					if ws.selectedHostID == hostID || multiSel || online {
						return s.Weight(p.FW(600))
					}
					return s.Weight(p.FW(500))
				}),
				s.TextColor(func() s.Color {
					a.treeRev.Track()
					if ws.selectedHostID == hostID || multiSel || online {
						return p.Text
					}
					return p.TextSecondary
				}),
				s.MinWidth(0), s.SingleLine(true),
			}
			if subEndpoint == "" {
				nameAttrs = append(nameAttrs, s.Grow(1))
			}
			a.renderSSHHostNumber(p, eff)
			ui.Text(displayName).Style(nameAttrs...)
			if subEndpoint != "" {
				ui.Show(func() bool { return !hoveredSig.Get() }, func() {
					ui.Text(subEndpoint).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
				})
			}
		})

		// 非悬停时展示紧凑状态微标；悬停时原地切换为单行操作按钮，零高度抖动
		ui.Show(hoveredSig.Get, func() {
			ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				a.renderSSHTreeInlineAction(p, "hc-"+h.ID, i18n.T("t_ssh_host_btn_connect"), true, false, func() {
					ws.selectedHostID = h.ID
					a.ConnectSSHHost(latestHost(), "", "")
				})
				a.renderSSHTreeInlineAction(p, "he-"+h.ID, i18n.T("t_ssh_action_edit"), false, false, func() {
					a.openEditHostModal(latestHost())
					a.bumpModal()
				})
			})
		}, func() {
			if h.Pinned {
				ui.Icon(iconSSHStarFilled).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.Warning), s.NoShrink(true))
			}
			if eff.EnvTier != "" {
				a.renderSSHEnvTierBadge(p, eff.EnvTier)
			}
			if ws.testingHost[h.ID] {
				ui.Box().Style(s.Padding(0, 3.5), s.Radius(3.5), s.Background(p.AccentSoft), s.NoShrink(true)).Children(func() {
					ui.Text(i18n.T("t_ssh_host_badge_probing")).Style(s.FontSize(p.FS(8.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
				})
			} else if tr, hasTR := ws.testResults[h.ID]; hasTR {
				if tr.OK {
					ui.Box().Style(s.Padding(0, 3.5), s.Radius(3.5), s.Background(p.SuccessSoft), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
						ui.Textf("%dms", tr.TotalMs).Style(s.FontSize(p.FS(8.5)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Success), s.SingleLine(true))
					})
				} else {
					ui.Box().Style(s.Padding(0, 3.5), s.Radius(3.5), s.Background(p.DangerSoft), s.NoShrink(true)).Children(func() {
						ui.Text(i18n.T("t_ssh_host_badge_unreachable")).Style(s.FontSize(p.FS(8.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Danger), s.SingleLine(true))
					})
				}
			}
			if eff.JumpHostID != "" {
				ui.Box().Style(s.Padding(0, 3.5), s.Radius(3.5), s.Background(p.AccentSoft), s.NoShrink(true)).Children(func() {
					ui.Text(i18n.T("t_ssh_host_badge_jump")).Style(s.FontSize(p.FS(8.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
				})
			}
			if inh.HasAny() {
				ui.Box().Style(uikit.SizeAttr(4.5, 4.5), s.Radius(99), s.Background(p.Accent.Alpha(0.65)), s.NoShrink(true))
			}
		})
	})

	card.OnClick(uikit.Action(func() {
		a.touchSSHVaultActivity()
		mods := ui.Current().Modifiers()
		if mods&ui.Shift != 0 && ws.lastClickedHostID != "" {
			a.selectSSHHostRange(h.ID, resolveVisibleHostIDs())
		} else if mods&(ui.Ctrl|ui.Cmd) != 0 || a.isSSHMultiSelectActive() {
			a.toggleSelectSSHHost(h.ID, true)
		} else {
			a.clearSelectedSSHHosts()
			ws.selectedHostID = h.ID
			ws.lastClickedHostID = h.ID
			a.bumpTree()
			if ws.sftpFollow && ws.activeHostIDs[h.ID] && proto == sshcore.ProtocolSSH {
				a.loadSFTPDirAsync(h.ID, "~")
			}
		}
	}))
	card.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 && !a.isSSHMultiSelectActive() {
			uikit.Action(func() {
				ws.selectedHostID = h.ID
				a.ConnectSSHHost(latestHost(), "", "")
			})()
		}
	})

	if attachMenu {
		card.ContextMenu(func(m *ui.Menu) {
			a.buildSSHHostContextMenu(m, latestHost(), eff)
		})
	}
}

func (a *Module) renderSSHTreeInlineAction(p uikit.Palette, key, label string, accent, danger bool, onClick ...func()) ui.Element {
	attrs := []s.Attr{
		s.Height(18), s.Padding(0, 5), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1),
	}
	switch {
	case danger:
		attrs = append(attrs,
			s.Background(p.Card), s.BorderColor(p.Border), s.TextColor(p.Danger),
			s.Hover(s.Background(p.DangerSoft), s.BorderColor(p.Danger.Alpha(0.5))),
		)
	case accent:
		attrs = append(attrs,
			s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder), s.TextColor(p.Accent),
		)
	default:
		attrs = append(attrs,
			s.Background(p.Card), s.BorderColor(p.Border), s.TextColor(p.TextSecondary),
			s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong), s.TextColor(p.Text)),
		)
	}
	btn := ui.ButtonBase().Key("tia-"+key).Style(attrs...).Label(label)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

func (a *Module) renderSSHRootDropZone(p uikit.Palette) {
	ws := a.sshWS
	dragSig := sshTreeDragSig(ws)
	overSig := ui.NewSignal(false)
	zone := ui.Box().Key("ssh-drop-root").Style(
		s.Width(s.Fill), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
		s.BorderWidth(1),
		s.Height(func() s.Length {
			if overSig.Get() {
				return s.Px(30)
			}
			if dragSig.Get() || ws.isDraggingTree {
				return s.Px(26)
			}
			return s.Px(4)
		}),
		s.Background(func() s.Color {
			if overSig.Get() {
				return p.AccentSoft
			}
			if dragSig.Get() || ws.isDraggingTree {
				return p.SurfaceSub.Alpha(0.75)
			}
			return s.Transparent
		}),
		s.BorderColor(func() s.Color {
			if overSig.Get() {
				return p.Accent
			}
			if dragSig.Get() || ws.isDraggingTree {
				return p.BorderStrong
			}
			return s.Transparent
		}),
	)
	zone.OnDragOver(func(src sshTreeDragPayload, over bool) {
		overSig.Set(over && src.ID != "" && (src.Kind == "host" || src.Kind == "folder"))
	})
	zone.Children(func() {
		ui.Show(func() bool { return overSig.Get() || dragSig.Get() || ws.isDraggingTree }, func() {
			ui.Text(i18n.T("t_ssh_tree_drop_root_hint")).Style(
				s.FontSize(p.FS(10)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(func() s.Color {
					if overSig.Get() {
						return p.Accent
					}
					return p.TextMuted
				}),
				s.SingleLine(true),
			)
		})
	})
	zone.OnDrop(func(dsrc sshTreeDragPayload, _ ui.Point) {
		overSig.Set(false)
		if dsrc.ID == "" {
			return
		}
		uikit.Action(func() {
			switch dsrc.Kind {
			case "folder":
				a.moveSSHFolderDrop(dsrc.ID, "", "", true)
			case "host":
				a.moveSSHHostDrop(dsrc.ID, "", "", true)
			}
		})()
	})
}

func (a *Module) renderSSHReadOnlySubscriptions(p uikit.Palette, globalQ, treeQ string) {
	ws := a.sshWS

	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider.Alpha(0.7)))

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
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 2), s.Gap(4), s.Align(s.Center)).Children(func() {
			hdr := ui.ButtonBase().Key("ssh-sec-ext").Style(
				s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 5), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(p.SurfaceSub)),
			).Label(i18n.T("t_ssh_tree_section_ext_ssh"))
			hdr.Children(func() {
				chev := uikit.IconChevronRight
				if ws.extSSHExpanded {
					chev = uikit.IconChevronDown
				}
				ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(i18n.T("t_ssh_tree_section_ext_ssh")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
				ui.Textf("%d", len(filteredExt)).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
			hdr.OnClick(uikit.Action(func() {
				ws.extSSHExpanded = !ws.extSSHExpanded
			}))
			a.renderSSHTreeInlineAction(p, "ext-ref", i18n.T("t_ssh_action_refresh"), false, false, func() {
				a.refreshLocalSSHConfigAsync()
			})
		})
		if ws.extSSHExpanded {
			if len(filteredExt) == 0 {
				ui.Text(i18n.T("t_ssh_tree_ext_empty")).Style(s.Padding(2, 18), s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
			} else {
				for idx, ext := range filteredExt {
					ec := ext
					idxCopy := idx
					hoveredSig := ui.NewSignal(false)
					row := ui.ButtonBase().Key(fmt.Sprintf("ssh-ext-%d-%s", idxCopy, ec.Alias)).Style(
						s.Width(s.Fill), s.Height(25), s.Padding(0, 6), s.PaddingStart(18), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.CardHover)),
					).Label(ec.Alias)
					row.OnHover(func(in bool) { hoveredSig.Set(in) })
					row.Children(func() {
						ui.Text(firstNonEmpty(ec.Alias, ec.Host)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
						port := ec.Port
						if port <= 0 {
							port = 22
						}
						ep := fmt.Sprintf("%s@%s:%d", firstNonEmpty(ec.User, "root"), ec.Host, port)
						ui.Text(ep).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
						ui.Show(hoveredSig.Get, func() {
							a.renderSSHTreeInlineAction(p, fmt.Sprintf("ext-cl-%d", idxCopy), i18n.T("t_ssh_tree_clone_btn"), true, false, func() {
								a.cloneExternalSSHConfigHost(ec)
							})
						})
					})
					row.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
							uikit.Action(func() {
								a.ConnectSSHHost(sshcore.ConvertExternalSSHConfigToProfileWithHosts(ec, "", ws.hosts), "", "")
							})()
						}
					})
					row.ContextMenu(func(m *ui.Menu) {
						m.Item(i18n.T("t_ssh_host_menu_connect")).OnClick(uikit.Action(func() {
							a.ConnectSSHHost(sshcore.ConvertExternalSSHConfigToProfileWithHosts(ec, "", ws.hosts), "", "")
						}))
						m.Item(i18n.T("t_ssh_tree_clone_to_managed")).OnClick(uikit.Action(func() {
							a.cloneExternalSSHConfigHost(ec)
						}))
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
	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 2), s.Gap(4), s.Align(s.Center)).Children(func() {
		hdr := ui.ButtonBase().Key("ssh-sec-shared").Style(
			s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 5), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.SurfaceSub)),
		).Label(sharedTitle)
		hdr.Children(func() {
			chev := uikit.IconChevronRight
			if ws.sharedExpanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(chev).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Cyan), s.NoShrink(true))
			ui.Text(sharedTitle).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
			if sharedCnt > 0 {
				ui.Textf("%d", sharedCnt).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
			}
		})
		hdr.OnClick(uikit.Action(func() {
			ws.sharedExpanded = !ws.sharedExpanded
		}))
		a.renderSSHTreeInlineAction(p, "sh-open", i18n.T("t_ssh_tree_shared_open"), false, false, func() {
			a.pickSharedSessionsFile()
		})
		a.renderSSHTreeInlineAction(p, "sh-exp", i18n.T("t_ssh_tree_shared_export"), false, false, func() {
			a.exportSharedSessionsFile()
		})
	})

	if ws.sharedExpanded {
		if len(filteredShared) == 0 {
			ui.Text(i18n.T("t_ssh_tree_shared_empty")).Style(s.Padding(2, 18), s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
		} else {
			for idx, sh := range filteredShared {
				sc := sh
				idxCopy := idx
				effSc, _ := sshcore.ResolveEffectiveHost(sc, ws.sharedCatalog.Folders)
				hoveredSig := ui.NewSignal(false)
				row := ui.ButtonBase().Key(fmt.Sprintf("ssh-sh-%d-%s", idxCopy, sc.ID)).Style(
					s.Width(s.Fill), s.Height(25), s.Padding(0, 6), s.PaddingStart(18), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(p.CardHover)),
				).Label(sc.Name)
				row.OnHover(func(in bool) { hoveredSig.Set(in) })
				row.Children(func() {
					ui.Text(firstNonEmpty(sc.Name, sc.Host)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
					ui.Text(effSc.EndpointLabel()).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
					ui.Show(hoveredSig.Get, func() {
						a.renderSSHTreeInlineAction(p, fmt.Sprintf("sh-cl-%d", idxCopy), i18n.T("t_ssh_tree_clone_btn"), true, false, func() {
							_, _ = a.cloneSharedCatalogHost(sc)
						})
					})
				})
				row.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
						uikit.Action(func() {
							a.connectSharedCatalogHost(sc)
						})()
					}
				})
				row.ContextMenu(func(m *ui.Menu) {
					m.Item(i18n.T("t_ssh_host_menu_connect")).OnClick(uikit.Action(func() {
						a.connectSharedCatalogHost(sc)
					}))
					m.Item(i18n.T("t_ssh_tree_clone_to_managed")).OnClick(uikit.Action(func() {
						_, _ = a.cloneSharedCatalogHost(sc)
					}))
				})
			}
		}
	}
}

func (a *Module) renderSSHBatchActionBar(p uikit.Palette, latestVM func() *sshTreeViewModelCache) {
	ws := a.sshWS

	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.AccentBorder))

	type batchBarSig struct {
		selectionRev uint64
		hostCnt      int
		folderCnt    int
	}
	ui.DynamicOn(func() batchBarSig {
		a.treeRev.Track()
		return batchBarSig{
			selectionRev: ws.selectionRev,
			hostCnt:      len(ws.selectedHostIDs),
			folderCnt:    len(ws.selectedFolderIDs),
		}
	}, func(k batchBarSig) {
		totalSel := k.hostCnt + k.folderCnt
		var summary string
		switch {
		case totalSel == 0:
			summary = i18n.T("t_ssh_tree_batch_pick_hint")
		case k.folderCnt == 0:
			summary = i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": k.hostCnt})
		case k.hostCnt == 0:
			summary = i18n.Tf("t_ssh_tree_batch_selected_folders", i18n.Args{"count": k.folderCnt})
		default:
			summary = i18n.Tf("t_ssh_tree_batch_selected_mixed", i18n.Args{"folders": k.folderCnt, "hosts": k.hostCnt})
		}

		ui.Column().Key("ssh-batch-bar").Style(s.NoShrink(true), s.Padding(6, 8), s.Gap(5), s.Background(p.AccentSoft)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Text(summary).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				if latestVM != nil {
					a.renderSSHTreeInlineAction(p, "batch-sel-all", i18n.T("t_ssh_tree_batch_select_all"), false, false, func() {
						vm := latestVM()
						a.selectAllVisibleSSHTreeItems(vm.visibleFolderIDs, vm.visibleHostIDs)
					})
				}
				if totalSel > 0 {
					a.renderSSHTreeInlineAction(p, "batch-clr", i18n.T("t_ssh_tree_batch_clear"), false, false, func() {
						a.clearSSHSelectionOnly()
					})
				}
				a.renderSSHTreeInlineAction(p, "batch-can", i18n.T("t_ssh_tree_multi_select_done"), false, false, func() {
					a.clearSelectedSSHHosts()
					a.bumpTree()
				})
			})
			if totalSel > 0 {
				ui.Row().Style(s.Gap(4), s.Wrap(true)).Children(func() {
					if k.hostCnt > 0 {
						a.renderSSHTreeInlineAction(p, "batch-conn", i18n.T("t_ssh_tree_batch_connect"), true, false, func() {
							a.connectSelectedSSHHosts(false)
							a.bumpTermAndChrome()
						})
						a.renderSSHTreeInlineAction(p, "batch-bc", i18n.T("t_ssh_tree_batch_broadcast"), false, false, func() {
							a.connectSelectedSSHHosts(true)
							a.bumpTermAndChrome()
						})
						a.renderSSHTreeInlineAction(p, "batch-mv", i18n.T("t_ssh_tree_batch_move"), false, false, func() {
							ids := a.selectedSSHHostIDList()
							a.openMoveTargetModal("hosts_batch", "", ids, i18n.Tf("t_ssh_tree_batch_selected", i18n.Args{"count": len(ids)}))
							a.bumpModal()
						})
					}
					a.renderSSHTreeInlineAction(p, "batch-del", i18n.T("t_ssh_tree_batch_delete"), false, true, func() {
						a.confirmDeleteSelectedSSHItems()
					})
				})
			}
		})
	})
}

// --- 3. 移动到目标分组弹窗 renderSSHMoveTargetModal ---

func (a *Module) renderSSHMoveTargetModal(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.moveTargetModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(440, 480)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_move_target_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshmv-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 36)
		ui.Column().Key("sshmv-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_move_modal_title")

			panel := ui.Column().Key("sshmv-panel").Selectable().Style(s.Width(panelW), s.MaxHeight(520), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "sshmv-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					ui.Column().Style(s.Padding(12, 16), s.Gap(8), s.Grow(1), s.MinHeight(0)).Children(func() {
						if m.SourceLabel != "" {
							ui.Text(i18n.Tf("t_ssh_move_modal_source", i18n.Args{"label": m.SourceLabel})).
								Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
						}
						uikit.RenderFieldLabel(p, i18n.T("t_ssh_move_modal_target_label"), "")
						ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.MaxHeight(300)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
								renderTargetRow := func(id, label, colorName string) {
									hovered := ui.NewSignal(false)
									isActive := func() bool {
										a.modalRev.Track()
										return m.TargetFolder == id
									}
									row := ui.ButtonBase().Key("mv-dst-"+id).Style(
										s.Width(s.Fill), s.Height(30), s.Padding(0, 10), s.Radius(7), s.Justify(s.Start), s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer),
										s.BorderWidth(1),
										s.Background(func() s.Color {
											if isActive() {
												return p.AccentSoft
											}
											if hovered.Get() {
												return p.CardHover
											}
											return p.Card
										}),
										s.BorderColor(func() s.Color {
											if isActive() {
												return p.AccentBorder
											}
											return p.Border
										}),
									).Label(label)
									row.OnHover(func(in bool) { hovered.Set(in) })
									row.Children(func() {
										ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(13, 13), s.TextColor(folderAccentColor(p, colorName)), s.NoShrink(true))
										ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(func() s.Color {
											if isActive() {
												return p.Accent
											}
											return p.TextSecondary
										}), s.Grow(1), s.SingleLine(true))
										ui.Show(isActive, func() {
											ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
										})
									})
									row.OnClick(uikit.Action(func() {
										m.TargetFolder = id
										a.bumpModal()
									}))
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

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					ui.Row().Style(s.Padding(10, 16), s.Gap(8)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sshmv-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
							m.Open = false
							a.bumpModal()
						})
						uikit.RenderPrimaryAction(p, "sshmv-ok", uikit.IconCheck, i18n.T("t_ssh_move_modal_submit"), func() {
							a.commitMoveTargetModal()
							a.bumpTree()
							a.bumpModal()
						})
					})
				})
			})
	})
}

// --- 4. 右侧终端画布拖拽定向分屏覆盖层 renderSSHCanvasDropOverlay ---

func (a *Module) renderSSHCanvasDropOverlay(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	dragSig := sshTreeDragSig(ws)
	ui.Show(func() bool {
		a.treeRev.Track()
		return (dragSig.Get() || ws.isDraggingTree) && !ws.leftCollapsed
	}, func() {
		ui.Box().Key("ssh-canvas-drop-overlay").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.ZIndex(25)).PassThrough(true).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6), s.Gap(6)).PassThrough(true).Children(func() {
				// 上边缘落点条
				a.renderSSHCanvasDropZone(p, "top", i18n.T("t_ssh_canvas_drop_top"), 0, 22)

				// 中段：左边缘 + 中央新标签 + 右边缘
				ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).PassThrough(true).Children(func() {
					a.renderSSHCanvasDropZone(p, "left", i18n.T("t_ssh_canvas_drop_left"), 22, 0)
					a.renderSSHCanvasDropZone(p, "center", i18n.T("t_ssh_canvas_drop_tab"), 0, 0)
					a.renderSSHCanvasDropZone(p, "right", i18n.T("t_ssh_canvas_drop_right"), 22, 0)
				})

				// 下边缘落点条
				a.renderSSHCanvasDropZone(p, "bottom", i18n.T("t_ssh_canvas_drop_bottom"), 0, 22)
			})
		})
	})
}

func (a *Module) renderSSHCanvasDropZone(p uikit.Palette, zone, label string, widthPct, heightPct float32) {
	overSig := ui.NewSignal(false)
	attrs := []s.Attr{
		s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
		s.BorderWidth(2),
		s.Background(func() s.Color {
			if overSig.Get() {
				return p.Accent.Alpha(0.24)
			}
			return p.Accent.Alpha(0.05)
		}),
		s.BorderColor(func() s.Color {
			if overSig.Get() {
				return p.Accent
			}
			return p.AccentBorder.Alpha(0.45)
		}),
	}
	if widthPct > 0 {
		attrs = append(attrs, s.Width(s.Percent(widthPct)), s.Height(s.Fill))
	} else if heightPct > 0 {
		attrs = append(attrs, s.Width(s.Fill), s.Height(s.Percent(heightPct)))
	} else {
		attrs = append(attrs, s.Grow(1), s.Height(s.Fill))
	}
	box := ui.Box().Key("ssh-cdrop-"+zone).Style(attrs...)
	box.OnDragOver(func(src sshTreeDragPayload, over bool) {
		overSig.Set(over && src.Kind == "host" && src.ID != "")
	})
	box.OnDrop(func(dsrc sshTreeDragPayload, _ ui.Point) {
		overSig.Set(false)
		if dsrc.Kind == "host" && dsrc.ID != "" {
			uikit.Action(func() {
				a.connectSSHHostAtCanvasZone(dsrc.ID, zone)
			})()
		}
	})
	box.Children(func() {
		ui.Show(overSig.Get, func() {
			ui.Box().Style(s.Padding(6, 12), s.Radius(8), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
				ui.Text(label).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent), s.SingleLine(true))
			})
		}, func() {
			ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent.Alpha(0.8)), s.SingleLine(true))
		})
	})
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
