package ui

import (
	"context"
	"errors"

	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
)

// Keep only generations, never whole trees, while a task or its retry is pending.
type deleteVersions map[uint64]uint64

func (m *Module) deleteTreeVersions() deleteVersions {
	ws := &m.diskWS
	v := make(deleteVersions, len(ws.AnalyzedTrees)+1)
	for _, t := range ws.AnalyzedTrees {
		if t != nil {
			v[t.ScanGen] = t.Revision
		}
	}
	if t := ws.ActiveTree; t != nil {
		v[t.ScanGen] = t.Revision
	}
	return v
}

func touchesPaths(target disklens.ScanTarget, root string, paths []string) bool {
	if root == "" {
		return false
	}
	for _, p := range paths {
		if disklens.ContainsDeletePath(target, root, p) || disklens.ContainsDeletePath(target, p, root) {
			return true
		}
	}
	return false
}

func (m *Module) applyDeleteChanges(target disklens.ScanTarget, src *disklens.ScanTree, versions deleteVersions, removed, partial []diskDeleteItem) {
	if (len(removed) == 0 && len(partial) == 0) || m.shuttingDown.Load() {
		return
	}
	ws := &m.diskWS
	m.invalidateRecycleMetaCacheLocked()
	paths := make([]string, 0, len(removed))
	for _, it := range removed {
		paths = append(paths, it.Path)
	}
	changed := make([]string, 0, len(partial))
	for _, it := range partial {
		changed = append(changed, it.Path)
	}

	// A whole-volume scan started before the mutation cannot publish its old snapshot.
	if ws.Scanning && diskTargetSameScope(target, ws.ScanningTarget) &&
		(touchesPaths(target, ws.ScanningTarget.Path, paths) || touchesPaths(target, ws.ScanningTarget.Path, changed)) {
		m.StopDiskScan()
	}
	// A new scan or an intervening edit may already include a replacement under
	// the same name. Re-probe those paths before invalidating any newer root.
	if len(paths) > 0 {
		for _, t := range ws.AnalyzedTrees {
			if t == nil || !diskTargetSameScope(target, t.Target) {
				continue
			}
			if rev, old := versions[t.ScanGen]; old && rev == t.Revision {
				continue
			}
			if touchesPaths(target, t.RootPrefix, paths) {
				changed = append(changed, paths...)
				paths = nil
				break
			}
		}
	}
	if len(paths) > 0 {
		before := ws.BrowsePath
		if src != nil && src == ws.ActiveTree && ws.AnalyzedTrees[src.Target.ID] != src {
			ids := src.FindExactNodesByPaths(paths)
			if len(ids) > 0 {
				m.stopDiskTreeReadersForLocked(src)
				src.MarkDeletedBatch(ids)
				m.ensureValidDrillRootLocked(src)
				m.pruneDeletedDiskTreeSelectionLocked(src)
				m.invalidateAnalyticsForTreeChangeLocked()
				ws.FlatDirty = true
			}
		}
		m.syncAnalyzedCacheAfterDeleteLocked(target, paths)
		m.pruneDeletedDiskBrowseSelectionLocked(target, paths)
		if ws.BrowseMode && diskTargetSameScope(ws.BrowseTarget, target) && ws.BrowsePath == before && browseDirAffectedByPaths(target, before, paths) {
			gone := make(map[string]bool, len(paths))
			for _, p := range paths {
				gone[diskDeletePathLockKey(target, p)] = true
			}
			kept := ws.BrowseEntries[:0]
			for _, e := range ws.BrowseEntries {
				if !gone[diskDeletePathLockKey(target, e.FullPath)] {
					kept = append(kept, e)
				}
			}
			ws.BrowseEntries = kept
			m.openDiskBrowseDirInternal(ws.BrowseTarget, ws.BrowsePath, true, true)
		}
	}
	if len(changed) > 0 {
		m.syncPartialDeleteLocked(target, src, changed)
	} else {
		m.refreshDiskTargetCapacityAsync(target)
	}
}

func (m *Module) retryDiskDelete(target disklens.ScanTarget, src *disklens.ScanTree, versions deleteVersions, items []diskDeleteItem, permanent bool) error {
	ws := &m.diskWS
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws.deleteMu.Lock()
	if m.shuttingDown.Load() {
		ws.deleteMu.Unlock()
		return context.Canceled
	}
	for _, it := range items {
		if ws.DeletePathLock[diskDeletePathLockKey(target, it.Path)] {
			ws.deleteMu.Unlock()
			return errors.New(i18n.T("t_disk_del_bg_already_active"))
		}
	}
	if ws.DeletePathLock == nil {
		ws.DeletePathLock = make(map[string]bool)
	}
	for _, it := range items {
		ws.DeletePathLock[diskDeletePathLockKey(target, it.Path)] = true
	}
	if ws.retryCancels == nil {
		ws.retryCancels = make(map[uint64]context.CancelFunc)
	}
	ws.retryCancelSeq++
	rid := ws.retryCancelSeq
	ws.retryCancels[rid] = cancel
	ws.deleteWG.Add(1)
	ws.deleteMu.Unlock()
	defer ws.deleteWG.Done()
	defer func() {
		ws.deleteMu.Lock()
		delete(ws.retryCancels, rid)
		for _, it := range items {
			delete(ws.DeletePathLock, diskDeletePathLockKey(target, it.Path))
		}
		ws.deleteMu.Unlock()
	}()
	paths := make([]string, len(items))
	ids := make([]*disklens.DeleteTargetIdentity, len(items))
	for i, it := range items {
		paths[i] = it.Path
		ids[i] = it.Identity
	}
	res := disklens.DeleteTargetsBatchDetailed(ctx, target, paths, permanent, disklens.DeleteOptions{ExpectedIdentities: ids, RequireIdentity: true})
	if m.shuttingDown.Load() {
		return context.Canceled
	}
	var firstErr error
	var removed, partial []diskDeleteItem
	for i, r := range res {
		if r.Removed {
			removed = append(removed, items[i])
			continue
		}
		if firstErr == nil {
			firstErr = r.Err
		}
		if r.Started && (r.DeletedFiles > 0 || r.DeletedDirs > 0) {
			partial = append(partial, items[i])
		}
	}
	if len(removed) > 0 || len(partial) > 0 {
		m.updateUI(func() { m.applyDeleteChanges(target, src, versions, removed, partial) })
	}
	return firstErr
}
