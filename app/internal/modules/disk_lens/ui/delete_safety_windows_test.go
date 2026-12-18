//go:build windows

package ui

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	disklens "agent_deck/internal/modules/disk_lens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

func writeValidRecycleInfoV2(t *testing.T, infoPath, origPath string, origSize uint64) {
	t.Helper()
	u := utf16.Encode([]rune(origPath))
	buf := make([]byte, 28+(len(u)+1)*2)
	binary.LittleEndian.PutUint64(buf[0:8], 2)
	binary.LittleEndian.PutUint64(buf[8:16], origSize)
	binary.LittleEndian.PutUint64(buf[16:24], 133000000000000000)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(len(u)+1))
	for i, c := range u {
		binary.LittleEndian.PutUint16(buf[28+i*2:], c)
	}
	if err := os.WriteFile(infoPath, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

func openExclusiveNoDeleteLock(t *testing.T, p string) windows.Handle {
	t.Helper()
	u16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(
		u16,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		t.Fatalf("CreateFile lock(%q) failed: %v", p, err)
	}
	return h
}

func drainDiskUIUntil(t *testing.T, uiCh <-chan func(), timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	for !cond() {
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for disk UI condition")
		}
	}
}

func TestPartialDeleteFailureAndBrowseSyncRefreshesRemainingFiles(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "partial_dir")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	freeFile := filepath.Join(workDir, "free.bin")
	lockedFile := filepath.Join(workDir, "locked.bin")
	if err := os.WriteFile(freeFile, []byte("delete-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockedFile, []byte("stay-locked"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 以不带 FILE_SHARE_DELETE 的句柄占用 locked.bin，模拟真实程序锁文件导致目录部分删除失败 (#8)
	u16, err := windows.UTF16PtrFromString(lockedFile)
	if err != nil {
		t.Fatal(err)
	}
	lockHandle, err := windows.CreateFile(
		u16,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		t.Fatalf("CreateFile lock failed: %v", err)
	}
	defer windows.CloseHandle(lockHandle)

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 256)
	stHost.updateHook = func(fn func()) { uiCh <- fn }

	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 32)
	dirIdx := tree.AddChild(0, "partial_dir", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree.AddChild(dirIdx, "free.bin", 0, time.Now().Unix(), 9, 4096)
	tree.AddChild(dirIdx, "locked.bin", 0, time.Now().Unix(), 11, 4096)
	tree.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	// 从浏览模式提交删除，同时验证 #8（普通部分失败触发局部刷新）与 #9（浏览模式同步已缓存分析树）
	mod.diskWS.BrowseMode = true
	mod.diskWS.BrowseTarget = target
	mod.diskWS.BrowsePath = root
	mod.OpenBrowseDeleteModal([]disklens.BrowseEntry{{
		Name:     "partial_dir",
		FullPath: workDir,
		IsDir:    true,
	}}, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()

	deadline := time.After(8 * time.Second)
	for mod.diskWS.DeleteJob.Active || mod.diskWS.RefreshBusyCount > 0 || tree.Nodes[0].FileCount != 1 {
		select {
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for partial refresh: active=%v refreshBusy=%d treeFiles=%d",
				mod.diskWS.DeleteJob.Active, mod.diskWS.RefreshBusyCount, tree.Nodes[0].FileCount)
		}
	}

	if _, err := os.Lstat(freeFile); !os.IsNotExist(err) {
		t.Fatalf("expected unlocked free.bin removed from disk, err=%v", err)
	}
	if _, err := os.Stat(lockedFile); err != nil {
		t.Fatalf("expected locked.bin still on disk, err=%v", err)
	}
	if tree.Nodes[0].FileCount != 1 {
		t.Fatalf("expected analyzed ScanTree refreshed to 1 remaining file, got %d", tree.Nodes[0].FileCount)
	}
}

func TestConfirmLargeBatchNonBlockingAndMissingIdentityProtected(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	// Part A (#8): 3200 文件大批量确认绝不在 UI 主线程同步阻塞
	bulkRoot := t.TempDir()
	bulkTarget := disklens.TargetForFolder(bulkRoot)
	const bulkN = 3200
	bulkTree := disklens.NewScanTree(bulkTarget, disklens.EngineWalk, bulkN+16)
	bulkIndices := make([]uint32, bulkN)
	for i := 0; i < bulkN; i++ {
		name := fmt.Sprintf("bulk_%04d.tmp", i)
		if err := os.WriteFile(filepath.Join(bulkRoot, name), []byte("test"), 0644); err != nil {
			t.Fatal(err)
		}
		bulkIndices[i] = bulkTree.AddChild(0, name, 0, time.Now().Unix(), 16, 4096)
	}
	bulkTree.Finalize()

	stHostA := newStubDiskHost(t.TempDir(), false)
	uiChA := make(chan func(), 1024)
	stHostA.updateHook = func(fn func()) { uiChA <- fn }
	modA := New()
	if err := modA.Init(stHostA); err != nil {
		t.Fatalf("Init bulk: %v", err)
	}
	modA.diskWS.AnalyzedTrees[bulkTarget.ID] = bulkTree
	modA.setActiveDiskTreeLocked(bulkTree)

	modA.OpenDeleteBatchModal(bulkIndices, true)
	modA.confirmDiskDeleteAsync()
	if modA.diskWS.DeleteJob.Active || !modA.diskWS.DeleteModal.Open {
		t.Fatal("unverified batch was accepted")
	}
	waitDeleteVerification(t, modA, uiChA)
	if len(modA.diskWS.DeleteModal.Items) != bulkN {
		t.Fatal("verified items missing")
	}
	confirmStart := time.Now()
	modA.confirmDiskDeleteAsync()
	confirmElapsed := time.Since(confirmStart)
	if confirmElapsed > 80*time.Millisecond {
		t.Fatalf("confirmDiskDeleteAsync(3200 items) blocked UI thread for %v (want <80ms)", confirmElapsed)
	}
	if modA.diskWS.DeleteModal.Open || !modA.diskWS.DeleteJob.Active {
		t.Fatalf("expected modal closed and DeleteJob active immediately after confirm")
	}
	modA.CancelDiskDelete()
	drainDiskUIUntil(t, uiChA, 10*time.Second, func() bool { return !modA.diskWS.DeleteJob.Active })
	_ = modA.Shutdown(context.Background())

	// Part B (#1): 确认前 B 已移走（Missing=true），排队期间在原路径新建全新文件 B，绝不误删新文件 B
	root := t.TempDir()
	pathA := filepath.Join(root, "a.txt")
	pathB := filepath.Join(root, "b.txt")
	movedB := filepath.Join(root, "b_moved.txt")
	if err := os.WriteFile(pathA, []byte("file-a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, []byte("old-b"), 0o644); err != nil {
		t.Fatal(err)
	}

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	idxA := tree.AddChild(0, "a.txt", 0, time.Now().Unix(), 6, 4096)
	idxB := tree.AddChild(0, "b.txt", 0, time.Now().Unix(), 5, 4096)
	tree.Finalize()

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 256)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	// 模拟确认前 B 已被移走
	if err := os.Rename(pathB, movedB); err != nil {
		t.Fatal(err)
	}
	mod.OpenDeleteModal(idxA, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	mod.OpenDeleteModal(idxB, true)
	waitDeleteVerification(t, mod, uiCh)
	if len(mod.diskWS.DeleteModal.Items) != 0 || mod.diskWS.DeleteModal.VerifySkipped != 1 {
		t.Fatalf("missing B must be excluded, got %+v", mod.diskWS.DeleteModal)
	}
	if err := os.WriteFile(pathB, []byte("brand-new-precious-b"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()

	drainDiskUIUntil(t, uiCh, 8*time.Second, func() bool {
		return !mod.diskWS.DeleteJob.Active && len(mod.diskWS.DeleteQueue) == 0
	})
	if _, err := os.Lstat(pathA); !os.IsNotExist(err) {
		t.Fatalf("expected original A deleted, err=%v", err)
	}
	gotB, err := os.ReadFile(pathB)
	if err != nil || string(gotB) != "brand-new-precious-b" {
		t.Fatalf("brand-new file B was deleted or corrupted: err=%v content=%q", err, string(gotB))
	}
	if _, err := os.Stat(movedB); err != nil {
		t.Fatalf("moved original B should remain intact: %v", err)
	}
}

func TestRecycleBinModalShowsAllAutoPairedItemsAndRejectsFakeInfoDir(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	root := t.TempDir()
	sidDir := filepath.Join(root, "$RECYCLE.BIN", "S-1-5-21-1000-2000-3000-1001")
	if err := os.MkdirAll(sidDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 模拟真实卷根 Q:\$RECYCLE.BIN\S-1-5-21-...，并通过真实磁盘临时文件执行 IsValidRecycleBinInfoFile 二进制头校验（绝不触碰宿主机真实回收站）
	target := disklens.ScanTarget{ID: "drive:q:", Kind: disklens.TargetDrive, Label: `Q:\`, Path: `Q:\`, FileSystem: "NTFS"}
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 128)
	rbNode := tree.AddChild(0, "$RECYCLE.BIN", disklens.FlagDir, time.Now().Unix(), 0, 0)
	sidNode := tree.AddChild(rbNode, "S-1-5-21-1000-2000-3000-1001", disklens.FlagDir, time.Now().Unix(), 0, 0)

	infoIndices := make([]uint32, 0, 25)
	for i := 0; i < 25; i++ {
		code := fmt.Sprintf("P%05d.dat", i)
		iName := "$I" + code
		rName := "$R" + code
		writeValidRecycleInfoV2(t, filepath.Join(sidDir, iName), fmt.Sprintf(`Q:\orig\file_%02d.dat`, i), 4096)
		if err := os.WriteFile(filepath.Join(sidDir, rName), []byte("payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		iIdx := tree.AddChild(sidNode, iName, 0, time.Now().Unix(), 80, 4096)
		tree.AddChild(sidNode, rName, 0, time.Now().Unix(), 7, 4096)
		infoIndices = append(infoIndices, iIdx)
	}

	// 构造同名假 $I 目录（含子文件）和无效非元数据 $I 文件，验证绝不被自动加入删除清单 (#4)
	fakeInfoDir := filepath.Join(sidDir, "$IFAKED1")
	if err := os.MkdirAll(fakeInfoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeInfoDir, "keep_child.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakePayload := filepath.Join(sidDir, "$RFAKED1")
	if err := os.WriteFile(fakePayload, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	badInfoFile := filepath.Join(sidDir, "$IBAD001.txt")
	if err := os.WriteFile(badInfoFile, []byte("not-a-valid-recycle-header"), 0o644); err != nil {
		t.Fatal(err)
	}
	if disklens.IsValidRecycleBinInfoFile(fakeInfoDir) {
		t.Fatal("IsValidRecycleBinInfoFile must reject directory named $I...")
	}
	if disklens.IsValidRecycleBinInfoFile(badInfoFile) {
		t.Fatal("IsValidRecycleBinInfoFile must reject plain text file without valid $I header")
	}
	fakeDirIdx := tree.AddChild(sidNode, "$IFAKED1", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree.AddChild(fakeDirIdx, "keep_child.txt", 0, time.Now().Unix(), 4, 4096)
	fakePayloadIdx := tree.AddChild(sidNode, "$RFAKED1", 0, time.Now().Unix(), 4, 4096)
	tree.AddChild(sidNode, "$IBAD001.txt", 0, time.Now().Unix(), 26, 4096)
	badPayloadIdx := tree.AddChild(sidNode, "$RBAD001.txt", 0, time.Now().Unix(), 10, 4096)
	tree.Finalize()

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 64)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	mod.captureDeleteIDs = func(ctx context.Context, target disklens.ScanTarget, paths []string) []*disklens.DeleteTargetIdentity {
		mapped := make([]string, len(paths))
		for i, p := range paths {
			mapped[i] = filepath.Join(sidDir, filepath.Base(p))
		}
		return disklens.CaptureTargetIdentitiesContext(ctx, disklens.TargetForFolder(sidDir), mapped)
	}
	mod.recycleInfoValidator = func(p string) bool {
		diskPath := filepath.Join(sidDir, filepath.Base(p))
		st, err := os.Lstat(diskPath)
		if err != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Size() < 28 || st.Size() > 64*1024 {
			return false
		}
		raw, err := os.ReadFile(diskPath)
		if err != nil {
			return false
		}
		_, ok := disklens.ParseRecycleBinInfoBytes(raw)
		return ok
	}
	mod.RegisterOverlays(stHost.Overlays())
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	mod.diskWS.TargetsLoaded = true
	mod.diskWS.Targets = []disklens.ScanTarget{target}
	mod.diskWS.SelectedTargetID = target.ID
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)
	mod.diskWS.BrowseMode = false
	mod.diskWS.FlatDirty = true

	// 1. 选中 25 个合法 $I -> 自动附带 25 个 $R，且所有自动配对项排在最前面并可见
	mod.OpenDeleteBatchModal(infoIndices, true)
	waitDeleteVerification(t, mod, uiCh)
	dm := &mod.diskWS.DeleteModal
	if dm.AutoPairedCount != 25 || len(dm.Items) != 50 {
		t.Fatalf("AutoPairedCount=%d len(Items)=%d, want 25 and 50", dm.AutoPairedCount, len(dm.Items))
	}
	ordered := orderedDeleteModalItems(dm.Items)
	for i := 0; i < 25; i++ {
		if !ordered[i].AutoPaired || !strings.HasPrefix(filepath.Base(ordered[i].Path), "$R") {
			t.Fatalf("ordered[%d] expected auto-paired $R payload first, got %+v", i, ordered[i])
		}
	}

	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		stHost.Overlays().RenderAll(pal)
	}, 1080, 680, ui.TesterOptions{Dark: false})
	tt.Frame()
	if !tt.HasText(i18n.Tf("t_disk_del_auto_paired_badge", i18n.Args{"count": 25})) {
		t.Fatal("expected auto-paired count badge rendered in delete confirmation dialog")
	}
	if !tt.HasText(i18n.T("t_disk_del_paired_tag")) {
		t.Fatal("expected per-row paired tag rendered at top of delete confirmation list")
	}

	// 2. 选中 $RFAKED1 -> 同名 $IFAKED1 是目录，绝不被自动配对加入删除清单
	mod.OpenDeleteModal(fakePayloadIdx, true)
	waitDeleteVerification(t, mod, uiCh)
	if mod.diskWS.DeleteModal.AutoPairedCount != 0 || len(mod.diskWS.DeleteModal.Items) != 0 || mod.diskWS.DeleteModal.VerifySkipped != 2 {
		t.Fatalf("fake $I directory must NOT be auto-paired: auto=%d items=%+v",
			mod.diskWS.DeleteModal.AutoPairedCount, mod.diskWS.DeleteModal.Items)
	}
	// 3. 选中 $RBAD001.txt -> 同名 $IBAD001.txt 不是有效回收站元数据文件，同样绝不自动配对
	mod.OpenDeleteModal(badPayloadIdx, true)
	waitDeleteVerification(t, mod, uiCh)
	if mod.diskWS.DeleteModal.AutoPairedCount != 0 || len(mod.diskWS.DeleteModal.Items) != 0 || mod.diskWS.DeleteModal.VerifySkipped != 2 {
		t.Fatalf("invalid $I text file must NOT be auto-paired: auto=%d items=%+v",
			mod.diskWS.DeleteModal.AutoPairedCount, mod.diskWS.DeleteModal.Items)
	}
}

func TestDeleteCapacitySyncAndExportReportConcurrentRaceFree(t *testing.T) {
	tmp := t.TempDir()
	target := disklens.ScanTarget{
		ID:         "folder:cap_race",
		Kind:       disklens.TargetFolder,
		Label:      "CapRace",
		Path:       tmp,
		TotalBytes: 100 << 30,
		FreeBytes:  40 << 30,
		UsedBytes:  60 << 30,
	}
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 32)
	for i := 0; i < 20; i++ {
		tree.AddChild(0, fmt.Sprintf("doc_%02d.txt", i), 0, time.Now().Unix(), 1024, 4096)
	}
	tree.Finalize()

	stHost := newStubDiskHost(t.TempDir(), false)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	mod.diskWS.Targets = []disklens.ScanTarget{target}
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 15; i++ {
			out := filepath.Join(tmp, fmt.Sprintf("rep_%02d.json", i))
			if err := disklens.ExportTreeJSON(tree, out); err != nil {
				t.Errorf("ExportTreeJSON failed: %v", err)
				return
			}
		}
	}()
	for i := 0; i < 40; i++ {
		upd := target
		upd.FreeBytes = (40 << 30) + int64(i)*4096
		upd.UsedBytes = upd.TotalBytes - upd.FreeBytes
		mod.syncDiskTargetCapacityLocked(upd)
	}
	wg.Wait()
}

func TestPruneBrowseSelectionFourThousandFilesFast(t *testing.T) {
	stHost := newStubDiskHost(t.TempDir(), false)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.ScanTarget{ID: "folder:browse_4k", Kind: disklens.TargetFolder, Path: `D:\browse_4k`}
	mod.diskWS.BrowseTarget = target
	mod.diskWS.BrowseSelected = make(map[string]bool, 4001)
	delPaths := make([]string, 4000)
	for i := 0; i < 4000; i++ {
		p := fmt.Sprintf(`D:\browse_4k\item_%04d.dat`, i)
		mod.diskWS.BrowseSelected[p] = true
		delPaths[i] = p
	}
	survivor := `D:\browse_4k\keep_me.dat`
	mod.diskWS.BrowseSelected[survivor] = true

	start := time.Now()
	mod.pruneDeletedDiskBrowseSelectionLocked(target, delPaths)
	elapsed := time.Since(start)

	if len(mod.diskWS.BrowseSelected) != 1 || !mod.diskWS.BrowseSelected[survivor] {
		t.Fatalf("unexpected remaining browse selection: len=%d survivor=%v", len(mod.diskWS.BrowseSelected), mod.diskWS.BrowseSelected[survivor])
	}
	// 原 O(N^2) 实现 4000 项耗时 13.56s；新 O(M + N*depth) 即使在 -race 下也远低于 150ms
	if elapsed > 150*time.Millisecond {
		t.Fatalf("pruneDeletedDiskBrowseSelectionLocked(4000) too slow: %v", elapsed)
	}
}

func TestDeleteDoesNotCancelOrFreezeUnrelatedTreeAnalytics(t *testing.T) {
	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 64)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	treeA := disklens.NewScanTree(disklens.ScanTarget{ID: "drive:a", Kind: disklens.TargetDrive, Path: `D:\`}, disklens.EngineWalk, 8)
	treeA.AddChild(0, "a.bin", 0, 100, 100, 4096)
	treeA.Finalize()
	treeB := disklens.NewScanTree(disklens.ScanTarget{ID: "drive:b", Kind: disklens.TargetDrive, Path: `E:\`}, disklens.EngineWalk, 8)
	treeB.AddChild(0, "b.bin", 0, 100, 200, 4096)
	treeB.Finalize()

	started := make(chan struct{})
	release := make(chan struct{})
	mod.analytics.DiskExtTree = treeB
	mod.analytics.DiskExtComputing = true
	uistore.RunLatest(
		&mod.analytics.DiskExtRunner,
		context.Background(),
		mod.updateUI,
		func(ctx context.Context) int {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return 1
		},
		func(int) {},
	)
	<-started

	// 1. 删除 treeA 不得取消无关磁盘 treeB 的在途统计任务 (#11)
	mod.stopDiskTreeReadersForLocked(treeA)
	if !mod.analytics.DiskExtRunner.Running() || !mod.analytics.DiskExtComputing {
		t.Fatal("deleting on treeA must NOT cancel unrelated treeB analytics")
	}

	// 2. 删除 treeB 时取消 treeB 统计，同时必须复位 DiskExtComputing=false 并清空缓存键，避免永久卡在 Loading (#11)
	mod.stopDiskTreeReadersForLocked(treeB)
	close(release)
	if mod.analytics.DiskExtComputing || mod.analytics.DiskExtTree != nil {
		t.Fatalf("expected DiskExtComputing=false and DiskExtTree=nil after stopping treeB, got computing=%v tree=%v",
			mod.analytics.DiskExtComputing, mod.analytics.DiskExtTree)
	}
}

func TestStaleSubtreeRefreshDoesNotResurrectDeletedFile(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stayPath := filepath.Join(workDir, "stay.bin")
	delPath := filepath.Join(workDir, "del.bin")
	if err := os.WriteFile(stayPath, []byte("stay"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(delPath, []byte("del"), 0o644); err != nil {
		t.Fatal(err)
	}

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 64)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	dirIdx := tree.AddChild(0, "work", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree.AddChild(dirIdx, "stay.bin", 0, time.Now().Unix(), 4, 4096)
	delIdx := tree.AddChild(dirIdx, "del.bin", 0, time.Now().Unix(), 3, 4096)
	tree.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	// 启动局部刷新并等待第一批旧快照回调入队（尚未在 UI 线程执行）
	mod.RefreshSubfolderAsync(dirIdx)
	var staleCallback func()
	select {
	case staleCallback = <-uiCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial refresh callback")
	}

	// 在旧快照应用前，磁盘与扫描树已经删除 del.bin（tree.Revision 递增）
	if err := os.Remove(delPath); err != nil {
		t.Fatal(err)
	}
	tree.MarkDeletedBatch([]uint32{delIdx})
	if _, exists := tree.FindNodeByPath(delPath); exists {
		t.Fatal("expected del.bin marked deleted before stale callback")
	}

	// 应用旧快照回调：必须识别 Revision 过期、拒绝把 del.bin 复活写回，并按磁盘最新状态重扫
	staleCallback()
	drainDiskUIUntil(t, uiCh, 5*time.Second, func() bool { return mod.diskWS.RefreshBusyCount == 0 })

	if _, exists := tree.FindNodeByPath(delPath); exists {
		t.Fatal("stale subtree refresh resurrected already-deleted file del.bin")
	}
	if _, exists := tree.FindNodeByPath(stayPath); !exists || tree.Nodes[0].FileCount != 1 {
		t.Fatalf("expected only stay.bin remaining (FileCount=1), got %d", tree.Nodes[0].FileCount)
	}
}

func TestPartialParentDeleteInvalidatesDeletedChildTreeCache(t *testing.T) {
	root := t.TempDir()
	projectDir := filepath.Join(root, "project")
	nestedDir := filepath.Join(projectDir, "nested")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockedPath := filepath.Join(projectDir, "locked.bin")
	nestedFile := filepath.Join(nestedDir, "child.bin")
	if err := os.WriteFile(lockedPath, []byte("lock"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte("nested"), 0o644); err != nil {
		t.Fatal(err)
	}

	lockH := openExclusiveNoDeleteLock(t, lockedPath)
	defer windows.CloseHandle(lockH)

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 256)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	// 分别分析 root（含 project）与独立子目录 root/project/nested (#13)
	rootTarget := disklens.TargetForFolder(root)
	rootTree := disklens.NewScanTree(rootTarget, disklens.EngineWalk, 16)
	projIdx := rootTree.AddChild(0, "project", disklens.FlagDir, time.Now().Unix(), 0, 0)
	rootTree.AddChild(projIdx, "locked.bin", 0, time.Now().Unix(), 4, 4096)
	nIdx := rootTree.AddChild(projIdx, "nested", disklens.FlagDir, time.Now().Unix(), 0, 0)
	rootTree.AddChild(nIdx, "child.bin", 0, time.Now().Unix(), 6, 4096)
	rootTree.Finalize()

	nestedTarget := disklens.TargetForFolder(nestedDir)
	nestedTree := disklens.NewScanTree(nestedTarget, disklens.EngineWalk, 8)
	nestedTree.AddChild(0, "child.bin", 0, time.Now().Unix(), 6, 4096)
	nestedTree.Finalize()

	mod.diskWS.AnalyzedTrees[rootTarget.ID] = rootTree
	mod.diskWS.AnalyzedTrees[nestedTarget.ID] = nestedTree
	mod.setActiveDiskTreeLocked(rootTree)

	mod.OpenDeleteModal(projIdx, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	drainDiskUIUntil(t, uiCh, 8*time.Second, func() bool {
		return !mod.diskWS.DeleteJob.Active && mod.diskWS.RefreshBusyCount == 0
	})

	if _, err := os.Lstat(nestedDir); !os.IsNotExist(err) {
		t.Fatalf("expected nested dir removed on disk, err=%v", err)
	}
	if _, stillCached := mod.diskWS.AnalyzedTrees[nestedTarget.ID]; stillCached {
		t.Fatal("independent subdirectory cache D:\\project\\nested must be evicted after parent partial delete removed it")
	}
	if rootTree.Nodes[0].FileCount != 1 {
		t.Fatalf("expected rootTree refreshed to 1 remaining locked file, got %d", rootTree.Nodes[0].FileCount)
	}
}

func TestFileLockRetryPartialFailureRefreshesTree(t *testing.T) {
	root := t.TempDir()
	lockDir := filepath.Join(root, "lockdir")
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(lockDir, "a.bin")
	fileB := filepath.Join(lockDir, "b.bin")
	if err := os.WriteFile(fileA, []byte("aaa"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("bbb"), 0o644); err != nil {
		t.Fatal(err)
	}

	lockA := openExclusiveNoDeleteLock(t, fileA)
	lockB := openExclusiveNoDeleteLock(t, fileB)
	defer windows.CloseHandle(lockB)

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 256)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	dirIdx := tree.AddChild(0, "lockdir", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree.AddChild(dirIdx, "a.bin", 0, time.Now().Unix(), 3, 4096)
	tree.AddChild(dirIdx, "b.bin", 0, time.Now().Unix(), 3, 4096)
	tree.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	// 第一次删除两个文件都被锁 -> 弹出 FileLock 并提供 RetryAction
	mod.OpenDeleteModal(dirIdx, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	drainDiskUIUntil(t, uiCh, 8*time.Second, func() bool { return !mod.diskWS.DeleteJob.Active })
	if len(stHost.lockSpecs) == 0 || stHost.lockSpecs[0].RetryAction == nil {
		t.Fatalf("expected FileLockSpec with RetryAction, got %+v", stHost.lockSpecs)
	}

	// 解锁 a.bin 但保持 b.bin 占用，执行 RetryAction -> 再次部分失败时必须局部刷新树从 2 文件降至 1 文件 (#14)
	_ = windows.CloseHandle(lockA)
	retryDone := make(chan error, 1)
	go func() {
		retryDone <- stHost.lockSpecs[0].RetryAction()
	}()
	var retryErr error
	deadline := time.After(8 * time.Second)
	gotRetry := false
	for !gotRetry || mod.diskWS.RefreshBusyCount > 0 || tree.Nodes[0].FileCount != 1 {
		select {
		case retryErr = <-retryDone:
			gotRetry = true
		case fn := <-uiCh:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for FileLock retry partial refresh: gotRetry=%v busy=%d files=%d err=%v",
				gotRetry, mod.diskWS.RefreshBusyCount, tree.Nodes[0].FileCount, retryErr)
		}
	}
	if retryErr == nil {
		t.Fatal("expected retry to return error because b.bin is still locked")
	}
	if tree.Nodes[0].FileCount != 1 {
		t.Fatalf("expected ScanTree refreshed to 1 file after partial retry, got %d", tree.Nodes[0].FileCount)
	}
}

func TestBrowseModeDeleteCurrentDirWithoutAnalyzedTreesRollsBackToParent(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "sub_to_delete")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 128)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	// AnalyzedTrees 保持为空（从未做过空间分析，纯浏览模式 #15）
	target := disklens.TargetForFolder(root)
	mod.diskWS.BrowseMode = true
	mod.diskWS.BrowseTarget = target
	mod.diskWS.BrowsePath = root
	mod.OpenBrowseDeleteModal([]disklens.BrowseEntry{{
		Name:     "sub_to_delete",
		FullPath: subDir,
		IsDir:    true,
	}}, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	// 删除进行中用户进入待删目录
	mod.diskWS.BrowsePath = subDir

	drainDiskUIUntil(t, uiCh, 8*time.Second, func() bool { return !mod.diskWS.DeleteJob.Active })
	if !strings.EqualFold(filepath.Clean(mod.diskWS.BrowsePath), filepath.Clean(root)) {
		t.Fatalf("expected BrowsePath rolled back to surviving parent %q, still at %q", root, mod.diskWS.BrowsePath)
	}
}

func TestSubtreeRefreshPreservesSurvivingSelectedFile(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "sel_dir")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	freePath := filepath.Join(workDir, "a_free.bin")
	lockedPath := filepath.Join(workDir, "z_locked.bin")
	if err := os.WriteFile(freePath, []byte("free"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockedPath, []byte("locked"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockH := openExclusiveNoDeleteLock(t, lockedPath)
	defer windows.CloseHandle(lockH)

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 256)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 16)
	dirIdx := tree.AddChild(0, "sel_dir", disklens.FlagDir, time.Now().Unix(), 0, 0)
	tree.AddChild(dirIdx, "a_free.bin", 0, time.Now().Unix(), 4, 4096)
	lockedIdx := tree.AddChild(dirIdx, "z_locked.bin", 0, time.Now().Unix(), 6, 4096)
	tree.Finalize()
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	mod.OpenDeleteModal(dirIdx, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()
	// 删除进行中，用户选中最终仍存活的 z_locked.bin (#16)
	mod.selectSingleDiskNode(lockedIdx)

	drainDiskUIUntil(t, uiCh, 8*time.Second, func() bool {
		return !mod.diskWS.DeleteJob.Active && mod.diskWS.RefreshBusyCount == 0
	})
	if mod.diskWS.SelectedNode == 0 || len(mod.diskWS.SelectedSet) != 1 {
		t.Fatalf("surviving selected file lost selection after ReplaceSubtree: sel=%d map=%+v",
			mod.diskWS.SelectedNode, mod.diskWS.SelectedSet)
	}
	if gotPath := tree.FullPath(mod.diskWS.SelectedNode); !strings.EqualFold(gotPath, lockedPath) {
		t.Fatalf("selected node remapped to wrong path %q, want %q", gotPath, lockedPath)
	}
}

func TestAllSucceededDeleteNotReportedAsCancelled(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	root := t.TempDir()
	p := filepath.Join(root, "one.txt")
	if err := os.WriteFile(p, []byte("12345678"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := disklens.TargetForFolder(root)
	tree := disklens.NewScanTree(target, disklens.EngineWalk, 8)
	idx := tree.AddChild(0, "one.txt", 0, time.Now().Unix(), 8, 4096)
	tree.Finalize()

	stHost := newStubDiskHost(t.TempDir(), false)
	uiCh := make(chan func(), 64)
	stHost.updateHook = func(fn func()) { uiCh <- fn }
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })
	mod.diskWS.AnalyzedTrees[target.ID] = tree
	mod.setActiveDiskTreeLocked(tree)

	mod.OpenDeleteModal(idx, true)
	waitDeleteVerification(t, mod, uiCh)
	mod.confirmDiskDeleteAsync()

	// 等待文件已在磁盘彻底删除（完成回调排队中），此时模拟用户在回调应用前点击“取消删除” (#20)
	deadline := time.After(5 * time.Second)
	for {
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for file removal on disk")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	mod.CancelDiskDelete()
	drainDiskUIUntil(t, uiCh, 5*time.Second, func() bool { return !mod.diskWS.DeleteJob.Active })

	stHost.mu.Lock()
	toasts := append([]byte(nil), []byte(fmt.Sprintf("%+v", stHost.toasts))...)
	lastToast := stHost.toasts[len(stHost.toasts)-1]
	stHost.mu.Unlock()
	if lastToast.Kind != "success" || strings.Contains(lastToast.Description, i18n.T("t_disk_del_cancelled")) {
		t.Fatalf("all-succeeded delete must report success, not cancelled: last=%+v all=%s", lastToast, string(toasts))
	}
}

func TestShutdownTimeoutReturnsDeadlineExceededAndKeepsActive(t *testing.T) {
	stHost := newStubDiskHost(t.TempDir(), false)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init: %v", err)
	}
	mod.shutdownWaitTimeout = 40 * time.Millisecond
	mod.diskWS.DeleteJob.Active = true
	mod.diskWS.deleteWG.Add(1)
	defer mod.diskWS.deleteWG.Done()

	err := mod.Shutdown(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown timeout err = %v, want context.DeadlineExceeded", err)
	}
	if !mod.diskWS.DeleteJob.Active {
		t.Fatal("DeleteJob.Active must remain true when delete goroutine did not exit before Shutdown timeout")
	}
}

func TestDeletePathLockKeyDistinguishesCaseSensitiveWinNames(t *testing.T) {
	tgt := disklens.ScanTarget{ID: "folder:cs", Kind: disklens.TargetFolder, Path: `C:\cs`}
	kUpper := diskDeletePathLockKey(tgt, `C:\cs\A.txt`)
	kLower := diskDeletePathLockKey(tgt, `C:\cs\a.txt`)
	kDriveLower := diskDeletePathLockKey(tgt, `c:\cs\A.txt`)
	if kUpper == kLower {
		t.Fatalf("case-sensitive Windows siblings must not collide in DeletePathLock: %q == %q", kUpper, kLower)
	}
	if kUpper != kDriveLower {
		t.Fatalf("drive letter case should normalize identically: %q != %q", kUpper, kDriveLower)
	}
}
