package ui

import (
	"context"
	"path/filepath"
	"strings"

	disklens "agent_deck/internal/modules/disk_lens"
)

func (m *Module) dismissDiskDeleteModal() {
	dm := &m.diskWS.DeleteModal
	if dm.cancelVerify != nil {
		dm.cancelVerify()
	}
	*dm = diskDeleteModalState{}
}

// Capture the complete immutable confirmation list before enabling the action.
func (m *Module) prepareDeleteModalIdentitiesLocked(seq uint64) {
	dm := &m.diskWS.DeleteModal
	if !dm.Open || dm.ModalSeq != seq || m.shuttingDown.Load() {
		return
	}
	if m.isDemo() {
		dm.IdentitiesReady = true
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	dm.cancelVerify = cancel
	target := dm.Target
	items := append([]diskDeleteItem(nil), dm.Items...)
	capture := m.captureDeleteIDs
	if capture == nil {
		capture = disklens.CaptureTargetIdentitiesContext
	}
	validate := m.recycleInfoValidator
	if validate == nil {
		validate = disklens.IsValidRecycleBinInfoFile
	}
	ws := &m.diskWS
	ws.deleteMu.Lock()
	if m.shuttingDown.Load() {
		ws.deleteMu.Unlock()
		cancel()
		return
	}
	ws.deleteWG.Add(1)
	ws.deleteMu.Unlock()
	go func() {
		defer ws.deleteWG.Done()
		defer cancel()
		paths := make([]string, len(items))
		for i, it := range items {
			paths[i] = it.Path
		}
		ids := capture(ctx, target, paths)
		if ctx.Err() != nil {
			return
		}
		safe, skipped := verifiedDeleteItems(ctx, target, items, ids, validate)
		if ctx.Err() != nil || m.shuttingDown.Load() {
			return
		}
		m.runOnUI(func() {
			cur := &ws.DeleteModal
			if !cur.Open || cur.ModalSeq != seq || m.shuttingDown.Load() {
				return
			}
			cur.cancelVerify = nil
			cur.Items = safe
			cur.TotalBytes, cur.TotalFiles, cur.AutoPairedCount = 0, 0, 0
			for _, it := range safe {
				cur.TotalBytes += it.SizeBytes
				cur.TotalFiles += uint64(it.FileCount)
				if it.AutoPaired {
					cur.AutoPairedCount++
				}
			}
			cur.VerifySkipped = skipped
			cur.IdentitiesReady = true
			m.modalRev.Bump()
		})
	}()
}

func verifiedDeleteItems(ctx context.Context, target disklens.ScanTarget, items []diskDeleteItem, ids []*disklens.DeleteTargetIdentity, validate func(string) bool) ([]diskDeleteItem, int) {
	byPath := make(map[string]int, len(items))
	for i := range items {
		it := &items[i]
		if ctx.Err() != nil {
			return nil, len(items)
		}
		if i < len(ids) {
			it.Identity = ids[i]
		}
		id := it.Identity
		if id == nil || !id.Valid || id.Missing || id.CaptureErr || id.IsWSL != (target.Kind == disklens.TargetWSL) || it.IsDir != id.IsDir {
			continue
		}
		if !id.IsWSL {
			if info, ok := disklens.RecycleBinInfoPathForEntry(it.Path); ok {
				if id.IsReparse || (info == filepath.Clean(it.Path) && (it.IsDir || !validate(info))) {
					continue
				}
				it.Partner, _ = disklens.RecycleBinCompanionPath(it.Path)
			}
		}
		byPath[diskDeletePathLockKey(target, it.Path)] = i
	}
	out := items[:0]
	skipped := 0
	for i, it := range items {
		idx, ok := byPath[diskDeletePathLockKey(target, it.Path)]
		usable := ok && idx == i
		if usable && it.Partner != "" {
			n, found := byPath[diskDeletePathLockKey(target, it.Partner)]
			usable = found && n != i
		}
		if !usable {
			skipped++
			continue
		}
		out = append(out, it)
	}
	return out, skipped
}

// A pair is one reservation. Neither a queued operation nor an unlock retry may
// take one half while the other is owned by another operation.
func (m *Module) reserveDeleteItems(target disklens.ScanTarget, items []diskDeleteItem) []diskDeleteItem {
	ws := &m.diskWS
	ws.deleteMu.Lock()
	defer ws.deleteMu.Unlock()
	if m.shuttingDown.Load() {
		return nil
	}
	if ws.DeletePathLock == nil {
		ws.DeletePathLock = make(map[string]bool)
	}
	out := make([]diskDeleteItem, 0, len(items))
	for _, it := range items {
		key := diskDeletePathLockKey(target, it.Path)
		if ws.DeletePathLock[key] || it.Partner != "" && ws.DeletePathLock[diskDeletePathLockKey(target, it.Partner)] {
			continue
		}
		out = append(out, it)
	}
	for _, it := range out {
		ws.DeletePathLock[diskDeletePathLockKey(target, it.Path)] = true
	}
	return out
}

func (m *Module) releaseDeleteItems(target disklens.ScanTarget, items []diskDeleteItem) {
	ws := &m.diskWS
	ws.deleteMu.Lock()
	defer ws.deleteMu.Unlock()
	for _, it := range items {
		delete(ws.DeletePathLock, diskDeletePathLockKey(target, it.Path))
	}
}

// The unlock dialog must name the payload even if its dependent metadata
// preceded it in the original selection.
func deleteRetryGroup(failed diskDeleteItem, items []diskDeleteItem) []diskDeleteItem {
	group := []diskDeleteItem{failed}
	if failed.Partner == "" {
		return group
	}
	for _, other := range items {
		if filepath.Clean(other.Path) != filepath.Clean(failed.Partner) {
			continue
		}
		if strings.HasPrefix(strings.ToLower(filepath.Base(failed.Path)), "$i") {
			return []diskDeleteItem{other, failed}
		}
		return append(group, other)
	}
	return nil
}
