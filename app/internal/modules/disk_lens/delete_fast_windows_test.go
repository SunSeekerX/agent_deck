//go:build windows

package disklens

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestFastPermanentDeleteTreeReadOnlyJunctionProgressAndCancel(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	targetRoot := filepath.Join(tmp, "heavy_dir")
	externalSafe := filepath.Join(tmp, "external_keep")
	if err := os.MkdirAll(externalSafe, 0o755); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(externalSafe, "precious.txt")
	if err := os.WriteFile(keepFile, []byte("must survive junction delete"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 构造多级嵌套目录 + 只读文件（模拟 .git/objects）+ 1200 个小文件
	const dirCount = 24
	const filesPerDir = 50
	for d := 0; d < dirCount; d++ {
		sub := filepath.Join(targetRoot, fmt.Sprintf("pkg_%02d", d), "nested")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < filesPerDir; f++ {
			fp := filepath.Join(sub, fmt.Sprintf("file_%03d.dat", f))
			if err := os.WriteFile(fp, []byte("agentdeck-fast-delete-test-payload"), 0o644); err != nil {
				t.Fatal(err)
			}
			// 每 5 个文件设置只读属性，验证 FileDispositionInfoEx 免二次遍历直接删除
			if f%5 == 0 {
				u16, err := windows.UTF16PtrFromString(toLongWinPath(fp))
				if err == nil {
					_ = windows.SetFileAttributes(u16, windows.FILE_ATTRIBUTE_READONLY)
				}
			}
		}
	}

	// 在待删目录内挂一个指向 externalSafe 的 NTFS Junction，验证绝不穿透删除外部文件
	junctionPath := filepath.Join(targetRoot, "link_to_external")
	cmd := exec.Command("cmd.exe", "/C", "mklink", "/J", junctionPath, externalSafe)
	hideWinConsole(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}

	var progCalls atomic.Int32
	var lastProg DeleteProgress
	tgt := TargetForFolder(tmp)
	errs := DeleteTargetsBatchWithOptions(context.Background(), tgt, []string{targetRoot}, true, DeleteOptions{
		Workers: 6,
		OnProgress: func(p DeleteProgress) {
			progCalls.Add(1)
			lastProg = p
		},
	})
	if len(errs) != 1 || errs[0] != nil {
		t.Fatalf("DeleteTargetsBatchWithOptions failed: %v", errs)
	}
	if _, err := os.Lstat(targetRoot); !os.IsNotExist(err) {
		t.Fatalf("expected targetRoot removed, stat err = %v", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("external file behind NTFS Junction was damaged or deleted: %v", err)
	}
	if progCalls.Load() == 0 {
		t.Fatal("expected progress callbacks during fast delete")
	}
	if lastProg.FilesDeleted != dirCount*filesPerDir {
		t.Fatalf("FilesDeleted = %d, want %d", lastProg.FilesDeleted, dirCount*filesPerDir)
	}
	if lastProg.DirsDeleted == 0 || lastProg.BytesFreed == 0 {
		t.Fatalf("unexpected progress counters: %+v", lastProg)
	}

	// 验证取消语义：已取消 ctx 不得删除目标文件并立即返回 context.Canceled
	cancelFile := filepath.Join(tmp, "should_remain.txt")
	if err := os.WriteFile(cancelFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cerr := DeleteTargetWithOptions(canceledCtx, tgt, cancelFile, true, DeleteOptions{})
	if !errors.Is(cerr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", cerr)
	}
	if _, err := os.Stat(cancelFile); err != nil {
		t.Fatalf("file should remain intact when ctx already cancelled: %v", err)
	}

	// 验证混合批量永久删除 + 受保护路径拦截
	batchPaths := make([]string, 0, 26)
	for i := 0; i < 25; i++ {
		p := filepath.Join(tmp, fmt.Sprintf("batch_%02d.txt", i))
		if err := os.WriteFile(p, []byte("batch"), 0o644); err != nil {
			t.Fatal(err)
		}
		batchPaths = append(batchPaths, p)
	}
	batchPaths = append(batchPaths, `D:\$MFT`)
	bErrs := DeleteTargetsBatchWithOptions(context.Background(), tgt, batchPaths, true, DeleteOptions{})
	if len(bErrs) != len(batchPaths) {
		t.Fatalf("len(bErrs) = %d, want %d", len(bErrs), len(batchPaths))
	}
	for i := 0; i < 25; i++ {
		if bErrs[i] != nil {
			t.Fatalf("batch[%d] unexpected error: %v", i, bErrs[i])
		}
		if _, err := os.Lstat(batchPaths[i]); !os.IsNotExist(err) {
			t.Fatalf("batch[%d] still exists", i)
		}
	}
	if !errors.Is(bErrs[25], ErrProtectedSystemPath) {
		t.Fatalf("expected D:\\$MFT rejected with ErrProtectedSystemPath, got %v", bErrs[25])
	}
}

func TestMFTDeepReverseOrderAndInvalidParents(t *testing.T) {
	t.Parallel()
	page := make([]mftRecordMeta, 400)
	var arena []byte
	add := func(i, parent int, name string, dir bool) {
		page[i] = mftRecordMeta{inUse: true, primarySet: true, isDir: dir, primary: mftLink{parentRef: uint64(parent), nameOff: uint32(len(arena)), nameLen: uint16(len(name)), namespace: 1}}
		arena = append(arena, name...)
	}
	for n := 16; n < 316; n++ {
		add(n, n+1, "x", true)
	}
	add(316, 5, "top", true)
	add(317, 16, "chosen", false)
	add(318, 319, "cycle1", true)
	add(319, 318, "cycle2", true)
	add(320, 318, "must_not_be_at_root", false)
	add(321, 500, "orphan", false)
	target := ScanTarget{Kind: TargetDrive, Path: "D:\\", FileSystem: "NTFS"}
	tr := buildTreeFromMFTRecords(target, [][]mftRecordMeta{page}, 400, [][]byte{arena}, nil, 400)
	tr.Finalize()
	p := "D:\\top\\" + strings.Repeat("x\\", 300) + "chosen"
	if id, ok := tr.FindExactNodeByPath(p); !ok || tr.FullPath(id) != p {
		t.Fatal("deep reverse-order ancestry lost")
	}
	if len(tr.Nodes) != 303 {
		t.Fatalf("invalid records reached scan tree: %d nodes", len(tr.Nodes))
	}
}

func TestWin32FindDataWExactNativeSize(t *testing.T) {
	t.Parallel()
	if got := unsafe.Sizeof(win32FindDataW{}); got != 592 {
		t.Fatalf("sizeof(win32FindDataW) = %d, want exact native WIN32_FIND_DATAW size 592", got)
	}
}

func TestDeleteTargetIdentityBlocksReplacedFile(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	tgt := TargetForFolder(tmp)
	filePath := filepath.Join(tmp, "queued_target.txt")
	if err := os.WriteFile(filePath, []byte("original-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := CaptureTargetIdentity(tgt, filePath)
	if id == nil || !id.Valid {
		t.Fatalf("expected valid captured identity, got %+v", id)
	}

	// 模拟排队期间用户把原文件改名，并在原路径创建了全新文件
	movedPath := filepath.Join(tmp, "renamed_original.txt")
	if err := os.Rename(filePath, movedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("brand-new-precious-file"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{filePath}, true, DeleteOptions{
		ExpectedIdentities: []*DeleteTargetIdentity{id},
	})
	if len(res) != 1 || !errors.Is(res[0].Err, ErrTargetIdentityMismatch) {
		t.Fatalf("expected ErrTargetIdentityMismatch, got %+v", res)
	}
	gotNew, err := os.ReadFile(filePath)
	if err != nil || string(gotNew) != "brand-new-precious-file" {
		t.Fatalf("new file at original path was damaged or removed: err=%v content=%q", err, string(gotNew))
	}
	if _, err := os.Stat(movedPath); err != nil {
		t.Fatalf("renamed original file should remain intact: %v", err)
	}
}

func TestHandlePinnedDeleteDynamicJunctionSwapSafety(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	externalSafe := filepath.Join(tmp, "external_safe")
	if err := os.MkdirAll(externalSafe, 0o755); err != nil {
		t.Fatal(err)
	}
	precious := filepath.Join(externalSafe, "precious.txt")
	if err := os.WriteFile(precious, []byte("do-not-touch"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 反复在删除期间并发将待删子树内的子目录替换成指向 externalSafe 的 Junction，验证句柄锚定遍历绝不越界删除外部目录
	for round := 0; round < 4; round++ {
		targetRoot := filepath.Join(tmp, fmt.Sprintf("root_%d", round))
		swapDir := filepath.Join(targetRoot, "sub_swap")
		if err := os.MkdirAll(swapDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 60; i++ {
			if err := os.WriteFile(filepath.Join(targetRoot, fmt.Sprintf("pad_%02d.txt", i)), []byte("pad"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(swapDir, fmt.Sprintf("inner_%02d.txt", i)), []byte("in"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		stopSwap := make(chan struct{})
		var swapWG sync.WaitGroup
		swapWG.Add(1)
		go func() {
			defer swapWG.Done()
			for {
				select {
				case <-stopSwap:
					return
				default:
					_ = os.RemoveAll(swapDir)
					cmd := exec.Command("cmd.exe", "/C", "mklink", "/J", swapDir, externalSafe)
					hideWinConsole(cmd)
					_ = cmd.Run()
					time.Sleep(time.Millisecond)
				}
			}
		}()

		_ = fastRemovePathWin(context.Background(), targetRoot, nil, false, 4, nil, nil, nil)
		close(stopSwap)
		swapWG.Wait()

		got, err := os.ReadFile(precious)
		if err != nil || string(got) != "do-not-touch" {
			t.Fatalf("round %d: external file behind dynamic Junction was harmed: err=%v got=%q", round, err, string(got))
		}
	}
}

func TestHardlinkDeleteReportsZeroFreedWhilePeerSurvives(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	tgt := TargetForFolder(tmp)
	linkA := filepath.Join(tmp, "link_a.bin")
	linkB := filepath.Join(tmp, "link_b.bin")
	payload := make([]byte, 1<<20) // 1 MiB
	for i := range payload {
		payload[i] = byte(i%251 + 1)
	}
	if err := os.WriteFile(linkA, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(linkA, linkB); err != nil {
		t.Fatalf("os.Link failed: %v", err)
	}

	var progA DeleteProgress
	resA := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{linkA}, true, DeleteOptions{
		OnProgress: func(p DeleteProgress) { progA = p },
	})
	if len(resA) != 1 || resA[0].Err != nil || !resA[0].Removed {
		t.Fatalf("delete linkA failed: %+v", resA)
	}
	if resA[0].FreedBytes != 0 || progA.BytesFreed != 0 {
		t.Fatalf("deleting hardlink with surviving peer must report 0 freed bytes: res=%d prog=%d", resA[0].FreedBytes, progA.BytesFreed)
	}
	if _, err := os.Stat(linkB); err != nil {
		t.Fatalf("surviving hardlink peer missing: %v", err)
	}

	// 删除最后一个存活链接后应真实统计释放空间
	var progB DeleteProgress
	resB := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{linkB}, true, DeleteOptions{
		OnProgress: func(p DeleteProgress) { progB = p },
	})
	if len(resB) != 1 || resB[0].Err != nil || !resB[0].Removed {
		t.Fatalf("delete linkB failed: %+v", resB)
	}
	if resB[0].FreedBytes < 1<<20 || progB.BytesFreed != resB[0].FreedBytes {
		t.Fatalf("deleting last hardlink should report >=1MiB and match progress: res=%d prog=%d", resB[0].FreedBytes, progB.BytesFreed)
	}
}

func TestDeleteTargetWithOptionsProgressNoConcurrentCallback(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	tgt := TargetForFolder(tmp)
	for round := 0; round < 5; round++ {
		dir := filepath.Join(tmp, fmt.Sprintf("single_%d", round))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 80; i++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f_%02d.txt", i)), []byte("payload"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		// 非原子变量在 -race 下若定时回调与最终回调并发执行会直接触发 DATA RACE
		var lastFiles uint64
		var callbacks int
		err := DeleteTargetWithOptions(context.Background(), tgt, dir, true, DeleteOptions{
			OnProgress: func(p DeleteProgress) {
				if p.FilesDeleted < lastFiles {
					t.Errorf("progress regressed: %d < %d", p.FilesDeleted, lastFiles)
				}
				lastFiles = p.FilesDeleted
				callbacks++
			},
		})
		if err != nil {
			t.Fatalf("round %d DeleteTargetWithOptions failed: %v", round, err)
		}
		if callbacks == 0 || lastFiles != 80 {
			t.Fatalf("round %d unexpected callbacks=%d lastFiles=%d", round, callbacks, lastFiles)
		}
	}
}

func TestRecycleBinCOMProgressSinkCancelBehavior(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	tracker := newDeleteProgressTracker(2, false)
	sink := newPinnedRecycleSink(ctx, tracker, nil, nil, nil, false)
	defer sink.close()

	// 1. QueryInterface 识别 IID_IFileOperationProgressSink 并返回 S_OK（Pin 住输出槽模拟原生 COM 非移动内存地址）
	var pinner runtime.Pinner
	outObj := new(uintptr)
	iidCopy := iidFileOpProgressSinkLocal
	pinner.Pin(outObj)
	pinner.Pin(&iidCopy)
	defer pinner.Unpin()
	hr, _, _ := syscall.SyscallN(
		comRecycleSinkVtbl.queryInterface,
		sink.ptr(),
		uintptr(unsafe.Pointer(&iidCopy)),
		uintptr(unsafe.Pointer(outObj)),
	)
	if hr != hrOK || *outObj != sink.ptr() {
		t.Fatalf("QueryInterface(IID_IFileOperationProgressSink) hr=0x%x out=0x%x want 0x%x", hr, *outObj, sink.ptr())
	}

	// 2. 未取消时 PreDeleteItem 返回 S_OK，PostDeleteItem 累计 ItemsDone
	hr, _, _ = syscall.SyscallN(comRecycleSinkVtbl.preDeleteItem, sink.ptr(), 0, 0)
	if hr != hrOK {
		t.Fatalf("PreDeleteItem(active) hr=0x%x want S_OK", hr)
	}
	hr, _, _ = syscall.SyscallN(comRecycleSinkVtbl.postDeleteItem, sink.ptr(), 0, 0, hrOK, 0)
	if hr != hrOK || tracker.snapshot().ItemsDone != 1 {
		t.Fatalf("PostDeleteItem(active) hr=0x%x itemsDone=%d", hr, tracker.snapshot().ItemsDone)
	}

	// 3. 取消后 PreDeleteItem / PostDeleteItem / UpdateProgress 立即返回 COPYENGINE_E_USER_CANCELLED
	cancel()
	hr, _, _ = syscall.SyscallN(comRecycleSinkVtbl.preDeleteItem, sink.ptr(), 0, 0)
	if hr != hrCopyEngineUserCancelled || !sink.wasCancelled() {
		t.Fatalf("PreDeleteItem(cancelled) hr=0x%x cancelled=%v want 0x%x", hr, sink.wasCancelled(), hrCopyEngineUserCancelled)
	}
	hr, _, _ = syscall.SyscallN(comRecycleSinkVtbl.updateProgress, sink.ptr(), 10, 1)
	if hr != hrCopyEngineUserCancelled {
		t.Fatalf("UpdateProgress(cancelled) hr=0x%x want 0x%x", hr, hrCopyEngineUserCancelled)
	}
}

func TestStreamingDeleteAndEnumerationErrorPropagation(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	tgt := TargetForFolder(tmp)
	bigDir := filepath.Join(tmp, "streaming_dir")
	if err := os.MkdirAll(bigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const fileN = 320
	for i := 0; i < fileN; i++ {
		if err := os.WriteFile(filepath.Join(bigDir, fmt.Sprintf("item_%04d.txt", i)), []byte("stream"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var prog DeleteProgress
	res := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{bigDir}, true, DeleteOptions{
		Workers:    4,
		OnProgress: func(p DeleteProgress) { prog = p },
	})
	if len(res) != 1 || res[0].Err != nil || !res[0].Removed || res[0].DeletedFiles != fileN {
		t.Fatalf("streaming delete failed: %+v prog=%+v", res, prog)
	}

	// 验证 queryDirEntriesChunkWin 在非法句柄上返回真实 NTSTATUS 错，绝不当作正常枚举结束吞掉
	buf := make([]byte, 4096)
	_, done, err := queryDirEntriesChunkWin(windows.InvalidHandle, buf, true)
	if err == nil || done {
		t.Fatalf("expected non-nil error and done=false on invalid handle, got done=%v err=%v", done, err)
	}
}

func TestMFTBuildTreeIncludesCoreMetaFilesExceptBadClus(t *testing.T) {
	t.Parallel()

	var arena []byte
	addName := func(s string) (uint32, uint16) {
		off := uint32(len(arena))
		arena = append(arena, s...)
		return off, uint16(len(s))
	}

	page := make([]mftRecordMeta, 16)
	addRec := func(id uint64, parent uint64, name string, isDir bool, alloc int64) {
		off, nlen := addName(name)
		page[id] = mftRecordMeta{
			inUse:       true,
			isDir:       isDir,
			primarySet:  true,
			allocSize:   alloc,
			logicalSize: alloc,
			primary: mftLink{
				parentRef: parent,
				nameOff:   off,
				nameLen:   nlen,
				namespace: 1,
				arenaID:   0,
			},
		}
	}

	addRec(0, mftRootRecordID, "$MFT", false, 64<<20)
	addRec(1, mftRootRecordID, "$MFTMirr", false, 4096)
	addRec(2, mftRootRecordID, "$LogFile", false, 32<<20)
	addRec(3, mftRootRecordID, "$Volume", false, 4096)
	addRec(4, mftRootRecordID, "$AttrDef", false, 4096)
	addRec(5, mftRootRecordID, ".", true, 0)
	addRec(6, mftRootRecordID, "$Bitmap", false, 2<<20)
	addRec(7, mftRootRecordID, "$Boot", false, 8192)
	addRec(8, mftRootRecordID, "$BadClus", false, 500<<30) // 必须跳过，不能把整卷虚拟尺寸算进来
	addRec(9, mftRootRecordID, "$Secure", false, 1<<20)
	addRec(10, mftRootRecordID, "$UpCase", false, 131072)
	addRec(11, mftRootRecordID, "$Extend", true, 0)

	target := ScanTarget{ID: "drive:d:", Kind: TargetDrive, Label: `D:\`, Path: `D:\`, FileSystem: "NTFS"}
	tree := buildTreeFromMFTRecords(target, [][]mftRecordMeta{page}, 16, [][]byte{arena}, nil, 32)
	tree.Finalize()

	for _, mustExist := range []string{
		`D:\$MFT`, `D:\$MFTMirr`, `D:\$LogFile`, `D:\$Volume`,
		`D:\$AttrDef`, `D:\$Bitmap`, `D:\$Boot`, `D:\$Secure`,
		`D:\$UpCase`, `D:\$Extend`,
	} {
		idx, ok := tree.FindNodeByPath(mustExist)
		if !ok || idx == 0 {
			t.Fatalf("expected MFT metadata node %q in built tree", mustExist)
		}
		if tree.Nodes[idx].Flags&FlagMetadata == 0 {
			t.Fatalf("expected %q to carry FlagMetadata", mustExist)
		}
	}
	if _, ok := tree.FindNodeByPath(`D:\$BadClus`); ok {
		t.Fatal("$BadClus sparse stream must be excluded from MFT tree")
	}
}

func TestDeleteMissingAndFailedIdentityBlocksNewReplacementFile(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	tgt := TargetForFolder(tmp)
	pathB := filepath.Join(tmp, "b.txt")
	if err := os.WriteFile(pathB, []byte("old-b"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 1. 确认前 B 被移走 -> CaptureTargetIdentity 返回非空 Missing=true
	movedB := filepath.Join(tmp, "b_moved.txt")
	if err := os.Rename(pathB, movedB); err != nil {
		t.Fatal(err)
	}
	missingID := CaptureTargetIdentity(tgt, pathB)
	if missingID == nil || missingID.Valid || !missingID.Missing {
		t.Fatalf("expected non-nil Missing identity, got %+v", missingID)
	}
	// 在原路径新建全新文件 B
	if err := os.WriteFile(pathB, []byte("brand-new-b"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{pathB}, true, DeleteOptions{
		ExpectedIdentities: []*DeleteTargetIdentity{missingID},
		RequireIdentity:    true,
	})
	if len(res) != 1 || !errors.Is(res[0].Err, ErrTargetIdentityMismatch) || res[0].Removed {
		t.Fatalf("expected ErrTargetIdentityMismatch for Missing identity when new file appeared, got %+v", res)
	}
	got, err := os.ReadFile(pathB)
	if err != nil || string(got) != "brand-new-b" {
		t.Fatalf("brand new file B was harmed: err=%v content=%q", err, string(got))
	}

	// 2. CaptureErr=true 或 nil+RequireIdentity=true 也必须坚决拒删
	resErr := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{pathB}, true, DeleteOptions{
		ExpectedIdentities: []*DeleteTargetIdentity{{Valid: false, CaptureErr: true}},
		RequireIdentity:    true,
	})
	if len(resErr) != 1 || !errors.Is(resErr[0].Err, ErrTargetIdentityMismatch) {
		t.Fatalf("expected ErrTargetIdentityMismatch for CaptureErr, got %+v", resErr)
	}
	resNil := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{pathB}, true, DeleteOptions{
		ExpectedIdentities: []*DeleteTargetIdentity{nil},
		RequireIdentity:    true,
	})
	if len(resNil) != 1 || !errors.Is(resNil[0].Err, ErrTargetIdentityMismatch) {
		t.Fatalf("expected ErrTargetIdentityMismatch for nil identity with RequireIdentity=true, got %+v", resNil)
	}
	if _, err := os.Stat(pathB); err != nil {
		t.Fatalf("file B must survive CaptureErr and nil identity rejections: %v", err)
	}
}

func TestWSLIdentityCaptureFailClosedAndLiveEndToEnd(t *testing.T) {
	// 1. 缺省/不存在发行版必须返回 CaptureErr=true（非 nil），且 RequireIdentity=true 必须拒绝误删
	badTarget := ScanTarget{ID: "wsl:missing", Kind: TargetWSL, Distro: "AgentDeckNonExistentDistro_XYZ987"}
	ids := CaptureTargetIdentitiesBatch(badTarget, []string{"/tmp/nonexistent_a", "/tmp/nonexistent_b"})
	if len(ids) != 2 || ids[0] == nil || !ids[0].CaptureErr || ids[1] == nil || !ids[1].CaptureErr {
		t.Fatalf("expected non-nil CaptureErr identities for invalid WSL distro, got %+v", ids)
	}
	emptyDistro := ScanTarget{ID: "wsl:empty", Kind: TargetWSL, Distro: ""}
	idsEmpty := CaptureTargetIdentitiesBatch(emptyDistro, []string{"/tmp/a"})
	if len(idsEmpty) != 1 || idsEmpty[0] == nil || !idsEmpty[0].CaptureErr {
		t.Fatalf("expected CaptureErr for empty distro, got %+v", idsEmpty)
	}

	// 2. 若本机有可用的 WSL 发行版，在隔离 /tmp 临时目录内真实验证无 NUL 参数的 dev:ino 采集、替换拦截与取消探活
	wslCtx, wslCancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer wslCancel()
	listCmd := exec.CommandContext(wslCtx, "wsl.exe", "-l", "-q")
	hideWinConsole(listCmd)
	rawOut, err := listCmd.Output()
	if err != nil || len(rawOut) == 0 {
		return
	}
	var distro string
	// wsl.exe -l -q 输出 UTF-16LE
	if len(rawOut) >= 2 && rawOut[1] == 0 {
		u16 := make([]uint16, len(rawOut)/2)
		for i := range u16 {
			u16[i] = binary.LittleEndian.Uint16(rawOut[i*2:])
		}
		for _, line := range strings.Split(string(utf16.Decode(u16)), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
			if line != "" && !strings.HasPrefix(strings.ToLower(line), "docker-desktop") {
				distro = line
				break
			}
		}
	}
	if distro == "" {
		return
	}
	mkCmd := exec.CommandContext(wslCtx, "wsl.exe", "-d", distro, "-e", "mktemp", "-d", "/tmp/agentdeck_wsl_id_test.XXXXXX")
	hideWinConsole(mkCmd)
	dirOut, err := mkCmd.Output()
	if err != nil {
		return
	}
	wslDir := strings.TrimSpace(string(dirOut))
	if !strings.HasPrefix(wslDir, "/tmp/agentdeck_wsl_id_test.") {
		return
	}
	defer func() {
		rmCtx, rmCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer rmCancel()
		rm := exec.CommandContext(rmCtx, "wsl.exe", "-d", distro, "-e", "rm", "-rf", "--", wslDir)
		hideWinConsole(rm)
		_ = rm.Run()
	}()

	fileA := wslDir + "/keep_delete.txt"
	fileB := wslDir + "/swap_protect.txt"
	fileMissing := wslDir + "/already_gone.txt"
	prep := exec.CommandContext(wslCtx, "wsl.exe", "-d", distro, "-e", "sh", "-c", `printf 'a' > "$1"; printf 'b-old' > "$2"`, "_", fileA, fileB)
	hideWinConsole(prep)
	if err := prep.Run(); err != nil {
		t.Fatalf("WSL prep failed: %v", err)
	}

	wslTarget := ScanTarget{ID: "wsl:" + distro, Kind: TargetWSL, Distro: distro, Path: "/"}
	capIDs := CaptureTargetIdentitiesBatch(wslTarget, []string{fileA, fileB, fileMissing})
	if len(capIDs) != 3 {
		t.Fatalf("expected 3 WSL identities, got %d", len(capIDs))
	}
	if capIDs[0] == nil || !capIDs[0].Valid || capIDs[0].WSLInode == 0 {
		t.Fatalf("expected valid WSL identity for fileA, got %+v", capIDs[0])
	}
	if capIDs[1] == nil || !capIDs[1].Valid || capIDs[1].WSLInode == 0 {
		t.Fatalf("expected valid WSL identity for fileB, got %+v", capIDs[1])
	}
	if capIDs[2] == nil || capIDs[2].Valid || !capIDs[2].Missing {
		t.Fatalf("expected Missing WSL identity for absent file, got %+v", capIDs[2])
	}

	// 替换 fileB 为新 inode 文件，并在 fileMissing 路径创建全新文件
	swap := exec.CommandContext(wslCtx, "wsl.exe", "-d", distro, "-e", "sh", "-c",
		`mv "$1" "$1.orig"; printf 'b-new' > "$1"; printf 'c-new' > "$2"`, "_", fileB, fileMissing)
	hideWinConsole(swap)
	if err := swap.Run(); err != nil {
		t.Fatalf("WSL swap failed: %v", err)
	}

	res := DeleteTargetsBatchDetailed(context.Background(), wslTarget, []string{fileA, fileB, fileMissing}, true, DeleteOptions{
		ExpectedIdentities: capIDs,
		RequireIdentity:    true,
	})
	if len(res) != 3 {
		t.Fatalf("expected 3 WSL delete results, got %d", len(res))
	}
	if res[0].Err != nil || !res[0].Removed {
		t.Fatalf("expected untouched WSL fileA deleted cleanly, got %+v", res[0])
	}
	if !errors.Is(res[1].Err, ErrTargetIdentityMismatch) || res[1].Removed {
		t.Fatalf("expected replaced WSL fileB protected with ErrTargetIdentityMismatch, got %+v", res[1])
	}
	if !errors.Is(res[2].Err, ErrTargetIdentityMismatch) || res[2].Removed {
		t.Fatalf("expected newly created file at Missing WSL path protected, got %+v", res[2])
	}

	// Recreate by unlinking, rather than renaming, so ext4 can recycle the inode.
	for n := 1; n <= 2; n++ {
		p := wslDir + fmt.Sprintf("/same %d\\tail ", n)
		paths := []string{p}
		if n == 2 {
			paths = append(paths, wslDir+"/second")
		}
		run := func(script string, paths ...string) {
			t.Helper()
			cmd := exec.CommandContext(wslCtx, "wsl.exe", append([]string{"-d", distro, "-e", "sh", "-c", script, "_"}, paths...)...)
			hideWinConsole(cmd)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("WSL fixture: %v %s", err, out)
			}
		}
		run(`for p do printf old > "$p"; done`, paths...)
		ids := CaptureTargetIdentitiesBatch(wslTarget, paths)
		if !ids[0].Valid {
			t.Fatal("could not capture initial WSL file")
		}
		run(`rm -- "$1" && printf replacement > "$1"`, p)
		current := CaptureTargetIdentity(wslTarget, p)
		if !current.Valid || current.WSLBirthSec == ids[0].WSLBirthSec && current.WSLBirthNS == ids[0].WSLBirthNS {
			t.Fatalf("missing file generation: %+v", current)
		}
		t.Logf("WSL %s, batch %d, inode reused=%t", distro, n, current.WSLInode == ids[0].WSLInode)
		actual := DeleteTargetsBatchDetailed(wslCtx, wslTarget, paths, true, DeleteOptions{RequireIdentity: true, ExpectedIdentities: ids})
		if !errors.Is(actual[0].Err, ErrTargetIdentityMismatch) || actual[0].Removed {
			t.Fatalf("accepted recreated file: %+v", actual[0])
		}
		if n == 2 && !actual[1].Removed {
			t.Fatalf("valid sibling was not removed: %+v", actual[1])
		}
		run(`test "$(cat -- "$1")" = replacement`, p)
	}
	folder := wslDir + "/owned"
	external := wslDir + "/external"
	prep = exec.CommandContext(wslCtx, "wsl.exe", "-d", distro, "-e", "sh", "-c", `mkdir -p -- "$1/a/b" "$2" && printf ok > "$2/keep" && ln -s -- "$2" "$1/a/link" && touch "$1/a/b/tmp"`, "_", folder, external)
	hideWinConsole(prep)
	if err := prep.Run(); err != nil {
		t.Fatal(err)
	}
	checked := CaptureTargetIdentity(wslTarget, folder)
	res = DeleteTargetsBatchDetailed(wslCtx, wslTarget, []string{folder}, true, DeleteOptions{RequireIdentity: true, ExpectedIdentities: []*DeleteTargetIdentity{checked}})
	if !res[0].Removed || res[0].DeletedFiles != 2 || res[0].DeletedDirs != 3 {
		t.Fatalf("unexpected WSL directory result: %+v", res)
	}
	probe := CaptureTargetIdentitiesBatch(wslTarget, []string{folder, external + "/keep"})
	if !probe[0].Missing || !probe[1].Valid {
		t.Fatal("WSL link escaped or directory remained")
	}

	// 验证 ProbeMissingPaths 精准识别已删的 fileA 与存活的 fileB (#17)
	gone := ProbeMissingPaths(wslTarget, []string{fileA, fileB})
	if !gone[fileA] || gone[fileB] {
		t.Fatalf("ProbeMissingPaths mismatch: gone=%+v want fileA=true fileB=false", gone)
	}
}

func TestRecycleBinSinkPerItemVerifySingleCountAndHRFailure(t *testing.T) {
	t.Parallel()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hrInit, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hrInit) >= 0 {
		defer procCoUninitializeAct.Call()
	}

	tmp := t.TempDir()
	file1 := filepath.Join(tmp, "item1.txt")
	file2 := filepath.Join(tmp, "item2.txt")
	if err := os.WriteFile(file1, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file2, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	id1 := captureWinIdentityFromPath(file1)
	id2 := captureWinIdentityFromPath(file2)

	makeShellItem := func(p string) *comObj {
		t.Helper()
		u16, err := windows.UTF16PtrFromString(p)
		if err != nil {
			t.Fatal(err)
		}
		var item *comObj
		hr, _, _ := procSHCreateItemFromParsingNm.Call(
			uintptr(unsafe.Pointer(u16)),
			0,
			uintptr(unsafe.Pointer(&iidIShellItem)),
			uintptr(unsafe.Pointer(&item)),
		)
		if int32(hr) < 0 || item == nil {
			t.Fatalf("SHCreateItemFromParsingName(%q) failed: 0x%08X", p, uint32(hr))
		}
		return item
	}

	item1 := makeShellItem(file1)
	defer item1.release()
	item2 := makeShellItem(file2)
	defer item2.release()

	tracker := newDeleteProgressTracker(2, false)
	sink := newPinnedRecycleSink(context.Background(), tracker, []string{file1, file2}, []int{0, 1}, []*DeleteTargetIdentity{id1, id2}, true)
	defer sink.close()

	// 1. 身份匹配时 PreDeleteItem 放行；PostDeleteItem 成功 + 外层再次 markItemDoneOnce(0) 不重复计数 (#19)
	for _, item := range []uintptr{0, item2.ptr()} {
		strict := newPinnedRecycleSink(context.Background(), tracker, []string{file1}, []int{0}, []*DeleteTargetIdentity{id1}, true)
		hr, _, _ := syscall.SyscallN(comRecycleSinkVtbl.preDeleteItem, strict.ptr(), 0, item)
		denied := strict.state.guardFailed.Load()
		strict.close()
		if hr != hrAccessDenied || !denied {
			t.Fatalf("unverifiable ShellItem admitted: %x", hr)
		}
	}
	hr, _, _ := syscall.SyscallN(comRecycleSinkVtbl.preDeleteItem, sink.ptr(), 0, item1.ptr())
	if hr != hrOK {
		t.Fatalf("PreDeleteItem(matching) hr=0x%08X want S_OK", uint32(hr))
	}
	hr, _, _ = syscall.SyscallN(comRecycleSinkVtbl.postDeleteItem, sink.ptr(), 0, item1.ptr(), hrOK, 0)
	if hr != hrOK {
		t.Fatalf("PostDeleteItem(S_OK) hr=0x%08X", uint32(hr))
	}
	tracker.markItemDoneOnce(0) // 外层幂等调用不得把 1 变成 2
	if got := tracker.snapshot().ItemsDone; got != 1 {
		t.Fatalf("ItemsDone = %d, want 1 (must not double-count)", got)
	}

	// 2. 替换 file2 后立即在 PreDeleteItem 拦截，返回 hrAccessDenied 并标记 mismatch (#3)
	moved2 := filepath.Join(tmp, "item2_orig.txt")
	if err := os.Rename(file2, moved2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file2, []byte("brand-new-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	hr, _, _ = syscall.SyscallN(comRecycleSinkVtbl.preDeleteItem, sink.ptr(), 0, item2.ptr())
	if hr != hrAccessDenied || !sink.wasMismatched(file2) {
		t.Fatalf("PreDeleteItem(replaced) hr=0x%08X mismatch=%v want hrAccessDenied+true", uint32(hr), sink.wasMismatched(file2))
	}

	// 3. PostDeleteItem 记录单项失败 HRESULT，且不累加 ItemsDone (#19)
	hr, _, _ = syscall.SyscallN(comRecycleSinkVtbl.postDeleteItem, sink.ptr(), 0, item2.ptr(), hrAccessDenied, 0)
	if hr != hrOK {
		t.Fatalf("PostDeleteItem(failure hr) returned 0x%08X", uint32(hr))
	}
	gotHR, seen := sink.itemResult(file2)
	if !seen || uint32(gotHR) != uint32(hrAccessDenied) {
		t.Fatalf("sink.itemResult(file2) = (0x%08X, %v), want (0x%08X, true)", uint32(gotHR), seen, uint32(hrAccessDenied))
	}
	if got := tracker.snapshot().ItemsDone; got != 1 {
		t.Fatalf("failed item must not increment ItemsDone: got %d want 1", got)
	}
}

func TestRecycleBinPairedDeletePreservesInfoWhenPayloadLocked(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	sidDir := filepath.Join(tmp, "$RECYCLE.BIN", "S-1-5-21-1000-2000-3000-1001")
	if err := os.MkdirAll(sidDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payloadPath := filepath.Join(sidDir, "$RABC123.dat")
	infoPath := filepath.Join(sidDir, "$IABC123.dat")
	if err := os.WriteFile(payloadPath, []byte("payload-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 写入合法 v2 $I 元数据
	uOrig := utf16.Encode([]rune(`D:\work\precious.dat`))
	v2 := make([]byte, 28+(len(uOrig)+1)*2)
	binary.LittleEndian.PutUint64(v2[0:8], 2)
	binary.LittleEndian.PutUint64(v2[8:16], 13)
	binary.LittleEndian.PutUint64(v2[16:24], 133000000000000000)
	binary.LittleEndian.PutUint32(v2[24:28], uint32(len(uOrig)+1))
	for i, c := range uOrig {
		binary.LittleEndian.PutUint16(v2[28+i*2:], c)
	}
	if err := os.WriteFile(infoPath, v2, 0o644); err != nil {
		t.Fatal(err)
	}

	// 独占占用 $R 文件实体（无 FILE_SHARE_DELETE），并发提交 [$I, $R] 永久删除
	u16, err := windows.UTF16PtrFromString(payloadPath)
	if err != nil {
		t.Fatal(err)
	}
	lockHandle, err := windows.CreateFile(u16, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("CreateFile lock failed: %v", err)
	}
	lockOpen := true
	defer func() {
		if lockOpen {
			_ = windows.CloseHandle(lockHandle)
		}
	}()

	tgt := TargetForFolder(tmp)
	res := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{infoPath, payloadPath}, true, DeleteOptions{Workers: 4})
	if len(res) != 2 {
		t.Fatalf("expected 2 results, got %d", len(res))
	}
	if res[1].Err == nil || res[1].Removed {
		t.Fatalf("locked $R payload should fail delete, got %+v", res[1])
	}
	if res[0].Err == nil || res[0].Removed {
		t.Fatalf("$I metadata must NOT be removed when paired $R failed: got %+v", res[0])
	}
	if _, err := os.Stat(infoPath); err != nil {
		t.Fatalf("$I metadata file was lost while $R still exists: %v", err)
	}

	// 解锁 $R 后再次提交，配对项依次彻底删除
	lockOpen = false
	_ = windows.CloseHandle(lockHandle)
	res2 := DeleteTargetsBatchDetailed(context.Background(), tgt, []string{infoPath, payloadPath}, true, DeleteOptions{Workers: 4})
	if res2[0].Err != nil || !res2[0].Removed || res2[1].Err != nil || !res2[1].Removed {
		t.Fatalf("expected both $R and $I removed after unlock, got %+v", res2)
	}
	if _, err := os.Lstat(infoPath); !os.IsNotExist(err) {
		t.Fatalf("expected $I removed, err=%v", err)
	}
	if _, err := os.Lstat(payloadPath); !os.IsNotExist(err) {
		t.Fatalf("expected $R removed, err=%v", err)
	}
}

func TestConcurrentAllHardlinksDeleteCreditsFullAllocation(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	tgt := TargetForFolder(tmp)
	const pairs = 48
	const fileSize = 64 << 10 // 64 KiB each -> 3 MiB total physical allocation
	payload := make([]byte, fileSize)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xFF)
	}

	paths := make([]string, 0, pairs*2)
	for i := 0; i < pairs; i++ {
		pA := filepath.Join(tmp, fmt.Sprintf("hl_%02d_a.bin", i))
		pB := filepath.Join(tmp, fmt.Sprintf("hl_%02d_b.bin", i))
		if err := os.WriteFile(pA, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(pA, pB); err != nil {
			t.Fatalf("os.Link failed: %v", err)
		}
		paths = append(paths, pA, pB)
	}

	var lastProg DeleteProgress
	res := DeleteTargetsBatchDetailed(context.Background(), tgt, paths, true, DeleteOptions{
		Workers:    8,
		OnProgress: func(p DeleteProgress) { lastProg = p },
	})
	var totalFreed int64
	for i, r := range res {
		if r.Err != nil || !r.Removed {
			t.Fatalf("res[%d] failed: %+v", i, r)
		}
		totalFreed += r.FreedBytes
	}
	const wantMin = int64(pairs * fileSize) // 3,145,728 B
	const wantMax = wantMin + pairs*8192    // 允许少量簇对齐冗余，但绝不得双倍计算
	if totalFreed < wantMin || totalFreed > wantMax {
		t.Fatalf("concurrent hardlink delete freed = %d B, want in [%d, %d] B", totalFreed, wantMin, wantMax)
	}
	if lastProg.BytesFreed != totalFreed {
		t.Fatalf("progress BytesFreed (%d) != sum(res.FreedBytes) (%d)", lastProg.BytesFreed, totalFreed)
	}
}

func TestFastDeleteManyDirectSubdirsBoundedBackpressure(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	root := filepath.Join(tmp, "wide_dirs")
	const subCount = 350
	for i := 0; i < subCount; i++ {
		sub := filepath.Join(root, fmt.Sprintf("sub_%04d", i))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "f.txt"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var stats deleteItemCounters
	tracker := newDeleteProgressTracker(1, true)
	err := fastRemovePathWin(context.Background(), root, nil, false, 4, tracker, &stats, nil)
	if err != nil {
		t.Fatalf("fastRemovePathWin(350 subdirs) failed: %v", err)
	}
	if _, statErr := os.Lstat(root); !os.IsNotExist(statErr) {
		t.Fatalf("expected wide_dirs removed, stat err=%v", statErr)
	}
	if stats.filesDeleted.Load() != subCount || stats.dirsDeleted.Load() < subCount+1 {
		t.Fatalf("unexpected counts: files=%d dirs=%d", stats.filesDeleted.Load(), stats.dirsDeleted.Load())
	}
}

func TestRenameItemRespectsNonNTFSFileSystem(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	exfatFile := filepath.Join(tmp, "$MFT")
	if err := os.WriteFile(exfatFile, []byte("plain-user-file"), 0o644); err != nil {
		t.Fatal(err)
	}
	exfatTarget := ScanTarget{ID: "folder:exfat", Kind: TargetFolder, Path: tmp, FileSystem: "exFAT"}
	newPath, err := RenameItem(context.Background(), exfatTarget, exfatFile, "renamed_mft.txt")
	if err != nil {
		t.Fatalf("RenameItem on exFAT $MFT failed: %v", err)
	}
	if filepath.Base(newPath) != "renamed_mft.txt" {
		t.Fatalf("unexpected renamed path: %q", newPath)
	}

	// NTFS 卷上同名根目录元文件依然严格拦截
	ntfsTarget := ScanTarget{ID: "drive:d:", Kind: TargetDrive, Path: `D:\`, FileSystem: "NTFS"}
	if _, err := RenameItem(context.Background(), ntfsTarget, `D:\$MFT`, "hacked.txt"); !errors.Is(err, ErrProtectedSystemPath) {
		t.Fatalf("RenameItem on NTFS D:\\$MFT = %v, want ErrProtectedSystemPath", err)
	}
}

func BenchmarkFastPermanentDeleteTree(b *testing.B) {
	setup := func(b *testing.B) string {
		b.Helper()
		root := filepath.Join(b.TempDir(), "bench_tree")
		for d := 0; d < 16; d++ {
			sub := filepath.Join(root, fmt.Sprintf("d_%02d", d))
			if err := os.MkdirAll(sub, 0o755); err != nil {
				b.Fatal(err)
			}
			for f := 0; f < 40; f++ {
				fp := filepath.Join(sub, fmt.Sprintf("f_%02d.txt", f))
				if err := os.WriteFile(fp, []byte("x"), 0o644); err != nil {
					b.Fatal(err)
				}
				if f%4 == 0 {
					if u16, err := windows.UTF16PtrFromString(toLongWinPath(fp)); err == nil {
						_ = windows.SetFileAttributes(u16, windows.FILE_ATTRIBUTE_READONLY)
					}
				}
			}
		}
		return root
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		root := setup(b)
		b.StartTimer()
		if err := fastRemovePathWin(context.Background(), root, nil, false, 6, nil, nil, nil); err != nil {
			b.Fatalf("fastRemovePathWin failed: %v", err)
		}
	}
}

func BenchmarkLegacyOsRemoveAllWithReadOnly(b *testing.B) {
	setup := func(b *testing.B) string {
		b.Helper()
		root := filepath.Join(b.TempDir(), "bench_tree")
		for d := 0; d < 16; d++ {
			sub := filepath.Join(root, fmt.Sprintf("d_%02d", d))
			if err := os.MkdirAll(sub, 0o755); err != nil {
				b.Fatal(err)
			}
			for f := 0; f < 40; f++ {
				fp := filepath.Join(sub, fmt.Sprintf("f_%02d.txt", f))
				if err := os.WriteFile(fp, []byte("x"), 0o644); err != nil {
					b.Fatal(err)
				}
				if f%4 == 0 {
					if u16, err := windows.UTF16PtrFromString(toLongWinPath(fp)); err == nil {
						_ = windows.SetFileAttributes(u16, windows.FILE_ATTRIBUTE_READONLY)
					}
				}
			}
		}
		return root
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		root := setup(b)
		b.StartTimer()
		if err := os.RemoveAll(root); err != nil {
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
				if werr == nil {
					if u16, uerr := windows.UTF16PtrFromString(toLongWinPath(p)); uerr == nil {
						if attrs, aerr := windows.GetFileAttributes(u16); aerr == nil && attrs&fileAttrReadOnly != 0 {
							_ = windows.SetFileAttributes(u16, attrs&^fileAttrReadOnly)
						}
					}
				}
				return nil
			})
			if err2 := os.RemoveAll(root); err2 != nil {
				b.Fatalf("os.RemoveAll retry failed: %v", err2)
			}
		}
	}
}

func TestRecycleIdentityRejectionDoesNotClaimSuccess(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	p := filepath.Join(tmp, "kept")
	if err := os.WriteFile(p, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	var last DeleteProgress
	results := DeleteTargetsBatchDetailed(context.Background(), TargetForFolder(tmp), []string{p}, false, DeleteOptions{RequireIdentity: true, ExpectedIdentities: []*DeleteTargetIdentity{{CaptureErr: true}}, OnProgress: func(p DeleteProgress) { last = p }})
	if !errors.Is(results[0].Err, ErrTargetIdentityMismatch) || last.ItemsRecycled != 0 || last.ItemsDone != 1 {
		t.Fatalf("incorrect rejection: %+v %+v", results, last)
	}
	if confirmRecycled(p) == nil || confirmRecycled(p+"\x00") == nil || confirmRecycled(p+".gone") != nil {
		t.Fatal("only confirmed absence should be successful")
	}
}

func TestRecycleInfoRejectsMalformedPathAndTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		v    uint64
		name string
		date uint64
	}{
		{2, "X", 0}, {2, "X\x00", 133000000000000000}, {2, "D:\\file", 133000000000000000}, {2, "D:\\file\x00", 0}, {2, "D:\\file\x00hidden\x00", 133000000000000000}, {1, "D:\\file\x00", 133000000000000000},
	} {
		u := utf16.Encode([]rune(tc.name))
		off := 28
		if tc.v == 1 {
			off = 24
		}
		b := make([]byte, off+2*len(u))
		binary.LittleEndian.PutUint64(b, tc.v)
		binary.LittleEndian.PutUint64(b[16:], tc.date)
		if tc.v == 2 {
			binary.LittleEndian.PutUint32(b[24:], uint32(len(u)))
		}
		for i, v := range u {
			binary.LittleEndian.PutUint16(b[off+2*i:], v)
		}
		if _, ok := ParseRecycleBinInfoBytes(b); ok {
			t.Fatalf("accepted malformed header %+v", tc)
		}
	}
}

func TestNestedDirectoryOverflowHandlesWideChildren(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	root := filepath.Join(tmp, "wide")
	for i := 0; i < 90; i++ {
		d := filepath.Join(root, fmt.Sprintf("item_%04d", i))
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
		if i >= 64 {
			for j := 0; j < 8; j++ {
				if err := os.MkdirAll(filepath.Join(d, fmt.Sprint(j), "deep"), 0755); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	res := DeleteTargetsBatchDetailed(context.Background(), TargetForFolder(tmp), []string{root}, true, DeleteOptions{Workers: 1})
	if res[0].Err != nil || res[0].DeletedDirs != 1+90+26*16 {
		t.Fatalf("overflow lost work: %+v", res)
	}
}
