//go:build windows

package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
)

type deleteFixture struct {
	mod  *Module
	host *stubDiskHost
	tree *disklens.ScanTree
	root string
	ui   chan func()
}

func newDeleteFixture(t *testing.T) *deleteFixture {
	t.Helper()
	x := &deleteFixture{mod: New(), root: t.TempDir(), host: newStubDiskHost(t.TempDir(), false), ui: make(chan func(), 1024)}
	x.host.updateHook = func(fn func()) { x.ui <- fn }
	if err := x.mod.Init(x.host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := x.mod.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	target := disklens.TargetForFolder(x.root)
	x.tree = disklens.NewScanTree(target, disklens.EngineWalk, 64)
	ws := &x.mod.diskWS
	ws.TargetsLoaded = true
	ws.Targets = []disklens.ScanTarget{target}
	ws.SelectedTargetID = target.ID
	ws.AnalyzedTrees[target.ID] = x.tree
	x.mod.setActiveDiskTreeLocked(x.tree)
	return x
}
func (x *deleteFixture) file(t *testing.T, name string) uint32 {
	t.Helper()
	if err := os.WriteFile(filepath.Join(x.root, name), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	return x.tree.AddChild(0, name, 0, 1, 4, 4096)
}
func (x *deleteFixture) submit(t *testing.T, ids ...uint32) {
	t.Helper()
	x.mod.OpenDeleteBatchModal(ids, true)
	waitDeleteVerification(t, x.mod, x.ui)
	x.mod.confirmDiskDeleteAsync()
	if !x.mod.diskWS.DeleteJob.Active {
		t.Fatal("verified deletion never started")
	}
}
func (x *deleteFixture) complete(t *testing.T) {
	t.Helper()
	ws := &x.mod.diskWS
	drainDiskUIUntil(t, x.ui, 15*time.Second, func() bool { return !ws.DeleteJob.Active && !ws.Busy && !ws.BrowseLoading })
}

func TestDeleteVerificationRequiresPositiveConfirmation(t *testing.T) {
	x := newDeleteFixture(t)
	var ids []uint32
	for i := 0; i < 700; i++ {
		ids = append(ids, x.file(t, fmt.Sprintf("small_%d", i)))
	}
	id := x.file(t, "selected")
	ids = append(ids, id)
	x.tree.Finalize()
	ws := &x.mod.diskWS
	x.mod.OpenDeleteBatchModal(ids, true)
	x.mod.confirmDiskDeleteAsync()
	if !ws.DeleteModal.Open || ws.DeleteJob.Active || len(ws.DeleteQueue) > 0 {
		t.Fatal("unverified confirmation took effect")
	}
	waitDeleteVerification(t, x.mod, x.ui)
	if ws.DeleteJob.Active || len(ws.DeleteModal.Items) != len(ids) {
		t.Fatal("verification must not submit")
	}
	x.mod.confirmDiskDeleteAsync()
	// Use a second already-verified batch for a deterministic replacement before execution.
	p := filepath.Join(x.root, "deferred")
	if err := os.WriteFile(p, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	before := disklens.CaptureTargetIdentity(x.tree.Target, p)
	x.mod.diskWS.DeleteModal = diskDeleteModalState{Open: true, IdentitiesReady: true, IsBrowse: true, Target: x.tree.Target, Permanent: true, Items: []diskDeleteItem{{Path: p, Identity: before}}}
	x.mod.confirmDiskDeleteAsync()
	if err := os.Rename(p, p+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	x.complete(t)
	if got, err := os.ReadFile(p); err != nil || string(got) != "new" {
		t.Fatal("replacement lost")
	}
	if _, err := os.Stat(filepath.Join(x.root, "selected")); !os.IsNotExist(err) {
		t.Fatal("verified batch did not run")
	}
}

func TestDeletePairedMetadataReplacedWhileQueued(t *testing.T) {
	x := newDeleteFixture(t)
	dir := filepath.Join(x.root, "$RECYCLE.BIN", "S-1-5-21-1001")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	p, q := filepath.Join(dir, "$RABC123.txt"), filepath.Join(dir, "$IABC123.txt")
	if err := os.WriteFile(p, []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	writeValidRecycleInfoV2(t, q, "D:\\original.txt", 4)
	target := x.tree.Target
	ids := disklens.CaptureTargetIdentitiesBatch(target, []string{p, q})
	if err := os.Rename(q, q+".old"); err != nil {
		t.Fatal(err)
	}
	writeValidRecycleInfoV2(t, q, "D:\\replacement.txt", 15)
	result := disklens.DeleteTargetsBatchDetailed(context.Background(), target, []string{p, q}, true, disklens.DeleteOptions{RequireIdentity: true, ExpectedIdentities: ids})
	for i, r := range result {
		if r.Removed || !errors.Is(r.Err, disklens.ErrTargetIdentityMismatch) {
			t.Fatalf("unsafe pair member %d: %+v", i, r)
		}
	}
	for _, item := range []string{p, q, q + ".old"} {
		if _, err := os.Stat(item); err != nil {
			t.Fatal(err)
		}
	}
}
func TestDeleteMixedVerificationKeepsOnlySafeItems(t *testing.T) {
	target := disklens.ScanTarget{Kind: disklens.TargetDrive, ID: "drive:q:", Path: "Q:\\"}
	info := "Q:\\$RECYCLE.BIN\\S-1-5-21-1001\\$I000001.txt"
	payload, ok := disklens.RecycleBinCompanionPath(info)
	if !ok {
		t.Fatal("no companion")
	}
	for _, tc := range []struct{ badInfo, invalidID bool }{{true, false}, {false, true}} {
		items := []diskDeleteItem{{Path: payload}, {Path: "Q:\\ok"}, {Path: info, AutoPaired: true}}
		ids := []*disklens.DeleteTargetIdentity{{Valid: true}, {Valid: true}, {Valid: !tc.invalidID, CaptureErr: tc.invalidID}}
		valid, skipped := verifiedDeleteItems(context.Background(), target, items, ids, func(string) bool { return !tc.badInfo })
		if skipped != 2 || len(valid) != 1 || valid[0].Path != "Q:\\ok" {
			t.Fatalf("bad pair not skipped together: skipped=%d list=%v", skipped, valid)
		}
	}
}

func TestDeleteRejectsBothStaleResultOrders(t *testing.T) {
	t.Run("late_scan", func(t *testing.T) {
		x := newDeleteFixture(t)
		id := x.file(t, "remove")
		x.tree.Finalize()
		ws := &x.mod.diskWS
		ws.LocalApps = &disklens.LocalAppIndex{}
		x.mod.OpenDeleteModal(id, true)
		waitDeleteVerification(t, x.mod, x.ui)
		x.mod.StartDiskScan(x.tree.Target, false, false)
		var delayed func()
		select {
		case delayed = <-x.ui:
		case <-time.After(5 * time.Second):
			t.Fatal("scan did not return")
		}
		x.mod.confirmDiskDeleteAsync()
		x.complete(t)
		delayed()
		if ws.Scanning || ws.ActiveTree == nil {
			t.Fatal("stale scan remained active")
		}
		if _, exists := ws.ActiveTree.FindNodeByPath(filepath.Join(x.root, "remove")); exists {
			t.Fatal("a late full scan resurrected a deleted file")
		}
	})
	t.Run("late_delete", func(t *testing.T) {
		x := newDeleteFixture(t)
		id := x.file(t, "replace")
		x.tree.Finalize()
		p := x.tree.FullPath(id)
		x.submit(t, id)
		ws := &x.mod.diskWS
		ws.deleteWG.Wait()
		if err := os.WriteFile(p, []byte("replacement"), 0644); err != nil {
			t.Fatal(err)
		}
		tree, err := disklens.ScanWindowsWalk(context.Background(), x.tree.Target, disklens.ScanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ws.AnalyzedTrees[tree.Target.ID] = tree
		x.mod.setActiveDiskTreeLocked(tree)
		x.complete(t)
		if _, exists := tree.FindNodeByPath(p); !exists {
			t.Fatal("a stale delete removed a newer node")
		}
	})
}

func TestDeleteRefreshDoesNotRetainOldTree(t *testing.T) {
	x := newDeleteFixture(t)
	ws := &x.mod.diskWS
	for i := 0; i < 3; i++ {
		ws.LocalApps = &disklens.LocalAppIndex{}
		x.mod.StartDiskScan(x.tree.Target, false, false)
		drainDiskUIUntil(t, x.ui, 5*time.Second, func() bool { return !ws.Scanning })
		x.mod.RefreshSubfolderAsync(0)
		x.complete(t)
		if len(ws.treeRefreshes) != 0 || len(ws.AnalyzedTrees) != 1 {
			t.Fatalf("refresh queues=%d trees=%d", len(ws.treeRefreshes), len(ws.AnalyzedTrees))
		}
	}
	x.mod.refreshDiskTreePathsBatchAsync(ws.ActiveTree, []string{filepath.Join(x.root, "absent")})
	if len(ws.treeRefreshes) != 0 {
		t.Fatal("empty refresh retained a tree")
	}
}

func TestDeleteChildViewOnPartialParent(t *testing.T) {
	for _, browse := range []bool{false, true} {
		t.Run(fmt.Sprint(browse), func(t *testing.T) {
			x := newDeleteFixture(t)
			ws := &x.mod.diskWS
			parent := filepath.Join(x.root, "parent")
			gone := filepath.Join(parent, "gone")
			kept := filepath.Join(parent, "kept")
			p := filepath.Join(kept, "locked")
			for _, d := range []string{gone, kept} {
				if err := os.MkdirAll(d, 0755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(p, []byte("locked"), 0644); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			target := disklens.TargetForFolder(parent)
			tr := disklens.NewScanTree(target, disklens.EngineWalk, 12)
			old := tr.AddChild(0, "gone", disklens.FlagDir, 0, 0, 0)
			dir := tr.AddChild(0, "kept", disklens.FlagDir, 0, 0, 0)
			saved := tr.AddChild(dir, "locked", 0, 1, 6, 4096)
			tr.Finalize()
			ws.BrowseMode = true
			ws.BrowseTarget = x.tree.Target
			ws.BrowsePath = x.root
			ws.AnalyzedTrees = make(map[string]*disklens.ScanTree)
			x.mod.setActiveDiskTreeLocked(nil)
			x.mod.OpenBrowseDeleteModal([]disklens.BrowseEntry{{Name: "parent", IsDir: true, FullPath: parent}}, true)
			waitDeleteVerification(t, x.mod, x.ui)
			if !browse {
				ws.AnalyzedTrees[target.ID] = tr
			}
			x.mod.confirmDiskDeleteAsync()
			if browse {
				ws.BrowsePath = gone
			} else {
				ws.BrowseMode = false
				ws.SelectedTargetID = target.ID
				x.mod.setActiveDiskTreeLocked(tr)
				ws.DrillRoot = old
				x.mod.selectSingleDiskNode(saved)
			}
			x.complete(t)
			if _, err := os.Stat(gone); !os.IsNotExist(err) {
				t.Fatalf("expected directory to be gone: %v", err)
			}
			if browse {
				if ws.BrowsePath != parent || ws.BrowseErr != "" {
					t.Fatalf("failed to navigate to surviving parent: %q %s", ws.BrowsePath, ws.BrowseErr)
				}
			} else if ws.DrillRoot != 0 || ws.SelectedNode == 0 || tr.FullPath(ws.SelectedNode) != p {
				t.Fatalf("incorrect drill=%d selection=%d %q", ws.DrillRoot, ws.SelectedNode, tr.FullPath(ws.SelectedNode))
			}
		})
	}
}

func TestDeleteExactCaseForCacheAndSelection(t *testing.T) {
	x := newDeleteFixture(t)
	ws := &x.mod.diskWS
	target := disklens.TargetForFolder("D:\\cases\\A")
	if target.ID == disklens.TargetForFolder("D:\\cases\\a").ID || target.ID == disklens.RelocatedFolderTarget(target, "D:\\cases\\a").ID {
		t.Fatal("independent cache keys merged case-sensitive folders")
	}
	tr := disklens.NewScanTree(target, disklens.EngineWalk, 10)
	id := tr.AddChild(0, "data", 0, 1, 50, 4096)
	tr.Finalize()
	ws.AnalyzedTrees[target.ID] = tr
	ws.BrowseTarget = target
	ws.BrowseSelected[tr.FullPath(id)] = true
	for _, p := range []string{"D:\\cases\\a\\data", "D:\\cases\\a", "D:\\cases\\A\\Data"} {
		x.mod.syncAnalyzedCacheAfterDeleteLocked(target, []string{p})
		x.mod.pruneDeletedDiskBrowseSelectionLocked(target, []string{p})
	}
	if ws.AnalyzedTrees[target.ID] != tr || tr.Nodes[id].IsDeleted() || !ws.BrowseSelected[tr.FullPath(id)] {
		t.Fatal("case-distinct sibling was removed")
	}
}

func TestDeleteVerificationSkipAndCancel(t *testing.T) {
	x := newDeleteFixture(t)
	a, b := x.file(t, "safe"), x.file(t, "missing")
	x.tree.Finalize()
	if err := os.Remove(x.tree.FullPath(b)); err != nil {
		t.Fatal(err)
	}
	x.mod.OpenDeleteBatchModal([]uint32{a, b}, true)
	waitDeleteVerification(t, x.mod, x.ui)
	dm := x.mod.diskWS.DeleteModal
	if dm.VerifySkipped != 1 || len(dm.Items) != 1 || dm.Items[0].NodeIdx != a || dm.TotalFiles != 1 {
		t.Fatalf("mixed list not filtered: %+v", dm)
	}
	if err := os.WriteFile(x.tree.FullPath(b), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	x.mod.confirmDiskDeleteAsync()
	x.complete(t)
	if _, err := os.Stat(x.tree.FullPath(a)); !os.IsNotExist(err) {
		t.Fatalf("safe item still exists: %v", err)
	}
	if _, err := os.Stat(x.tree.FullPath(b)); err != nil {
		t.Fatalf("skipped item removed: %v", err)
	}
	for _, shutdown := range []bool{false, true} {
		started := make(chan struct{})
		exited := make(chan struct{})
		x.mod.captureDeleteIDs = func(ctx context.Context, _ disklens.ScanTarget, _ []string) []*disklens.DeleteTargetIdentity {
			close(started)
			<-ctx.Done()
			close(exited)
			return nil
		}
		x.mod.OpenDeleteModal(b, true)
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("verification not started")
		}
		if shutdown {
			if err := x.mod.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
			default:
				t.Fatal("verification outlived shutdown")
			}
		} else if !x.mod.closeDiskModalOnEscape() {
			t.Fatal("cannot cancel preflight")
		}
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
			t.Fatal("capture not canceled")
		}
		if x.mod.diskWS.DeleteModal.Open || x.mod.diskWS.DeleteJob.Active {
			t.Fatal("unexpected pending deletion")
		}
	}
}

func TestDeleteDeepWalkPreservesFullPath(t *testing.T) {
	x := newDeleteFixture(t)
	original := filepath.Join(x.root, "outer")
	other := x.root
	for i := 0; i < 255; i++ {
		original = filepath.Join(original, "x")
		other = filepath.Join(other, "x")
	}
	for _, p := range []string{original, other} {
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "data"), []byte("keep"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	original = filepath.Join(original, "data")
	other = filepath.Join(other, "data")
	tr, err := disklens.ScanWindowsWalk(context.Background(), x.tree.Target, disklens.ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id, ok := tr.FindNodeByPath(original)
	if !ok || tr.FullPath(id) != original {
		t.Fatal("deep path truncated")
	}
	x.mod.diskWS.AnalyzedTrees[tr.Target.ID] = tr
	x.mod.setActiveDiskTreeLocked(tr)
	x.submit(t, id)
	x.complete(t)
	if _, err := os.Stat(original); !os.IsNotExist(err) {
		t.Fatal("selected file survived")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("unselected sibling removed")
	}
	if tr.Nodes[0].FileCount != 1 {
		t.Fatalf("incorrect deep ancestor file count %d", tr.Nodes[0].FileCount)
	}
}

func TestDeleteDuringOtherDriveSearchAndDuplicateScan(t *testing.T) {
	x := newDeleteFixture(t)
	id := x.file(t, "on_drive_a")
	x.tree.Finalize()
	x.submit(t, id)
	ws := &x.mod.diskWS
	ws.deleteWG.Wait()
	b := disklens.NewScanTree(disklens.ScanTarget{Kind: disklens.TargetDrive, ID: "drive:e", Path: "E:\\"}, disklens.EngineWalk, 4)
	b.AddChild(0, "needleresult.txt", 0, 0, 40, 4096)
	b.Finalize()
	ws.AnalyzedTrees[b.Target.ID] = b
	x.mod.setActiveDiskTreeLocked(b)
	ws.SelectedTargetID = b.Target.ID
	x.host.SetQuery("needle")
	x.mod.ensureDiskFlatRows()
	ws.flatSearchWG.Wait()
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	x.mod.analytics.findDuplicatesFn = func(ctx context.Context, _ *disklens.ScanTree, _ int64, _ int) ([]disklens.DuplicateGroup, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return nil, nil
		}
	}
	x.mod.RunDuplicateScanAsync(b)
	<-entered
	x.complete(t)
	drainDiskUIUntil(t, x.ui, 3*time.Second, func() bool { return !ws.FlatSearching })
	if !x.mod.analytics.DiskDupRunner.Running() || len(x.mod.ensureDiskFlatRows()) != 1 {
		t.Fatal("other drive search or analytics canceled")
	}
}

func TestDeleteRecyclePairRetryBothOrders(t *testing.T) {
	for _, infoFirst := range []bool{true, false} {
		t.Run(fmt.Sprint(infoFirst), func(t *testing.T) {
			x := newDeleteFixture(t)
			dir := filepath.Join(x.root, "$RECYCLE.BIN", "S-1-5-21-1001")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			p, q := filepath.Join(dir, "$RABC123.txt"), filepath.Join(dir, "$IABC123.txt")
			if err := os.WriteFile(p, []byte("file"), 0644); err != nil {
				t.Fatal(err)
			}
			writeValidRecycleInfoV2(t, q, "D:\\original.txt", 4)
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			target := x.tree.Target
			pair := []diskDeleteItem{{Path: p, Partner: q, Identity: disklens.CaptureTargetIdentity(target, p)}, {Path: q, Partner: p, Identity: disklens.CaptureTargetIdentity(target, q)}}
			if infoFirst {
				pair[0], pair[1] = pair[1], pair[0]
			}
			ws := &x.mod.diskWS
			ws.DeleteModal = diskDeleteModalState{Open: true, IdentitiesReady: true, IsBrowse: true, Permanent: true, Target: target, Items: pair}
			x.mod.confirmDiskDeleteAsync()
			x.complete(t)
			if len(x.host.lockSpecs) != 1 || x.host.lockSpecs[0].Path != p {
				t.Fatalf("unlock should reference payload, got %+v", x.host.lockSpecs)
			}
			retry := x.host.lockSpecs[0].RetryAction
			if err := retry(); err == nil {
				t.Fatal("locked retry succeeded")
			}
			if _, e := os.Stat(q); e != nil {
				t.Fatalf("lost metadata: %v", e)
			}
			f.Close()
			reserved := x.mod.reserveDeleteItems(target, pair)
			if err := retry(); err == nil || err.Error() != i18n.T("t_disk_del_bg_already_active") {
				t.Fatalf("retry bypassed reservation: %v", err)
			}
			x.mod.releaseDeleteItems(target, reserved)
			if err := retry(); err != nil {
				t.Fatal(err)
			}
			for _, fp := range []string{p, q} {
				if _, e := os.Stat(fp); !os.IsNotExist(e) {
					t.Fatal("pair was split")
				}
			}
		})
	}
}
