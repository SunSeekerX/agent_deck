//go:build windows

package disklens

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSendMessageTimeoutWTest = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

func TestAuditWindowsShellMenuProtectionCrossDirAndSTAMessageLoop(t *testing.T) {
	// #5: 危险系统右键 verb 校验
	for _, v := range []string{"delete", "cut", "rename", "shred", "wipe", "Delete"} {
		if !isDestructiveShellVerb(v) {
			t.Fatalf("expected verb %q to be classified destructive", v)
		}
	}
	for _, v := range []string{"copy", "properties", "open"} {
		if isDestructiveShellVerb(v) {
			t.Fatalf("expected verb %q to be non-destructive", v)
		}
	}

	// #22: 跨目录多选严禁静默丢弃路径，直接返回 ErrCrossDirectoryShellMenu
	tmp := t.TempDir()
	dir1 := filepath.Join(tmp, "d1")
	dir2 := filepath.Join(tmp, "d2")
	_ = os.MkdirAll(dir1, 0o755)
	_ = os.MkdirAll(dir2, 0o755)
	f1 := filepath.Join(dir1, "a.txt")
	f2 := filepath.Join(dir2, "b.txt")
	_ = os.WriteFile(f1, []byte("a"), 0o644)
	_ = os.WriteFile(f2, []byte("b"), 0o644)

	if PathsShareParentDir([]string{f1, f2}) {
		t.Fatal("expected PathsShareParentDir=false for files in different directories")
	}
	if !PathsShareParentDir([]string{f1, filepath.Join(dir1, "c.txt")}) {
		t.Fatal("expected PathsShareParentDir=true for sibling files")
	}
	_, err := ShowWindowsShellContextMenuWithGuard([]string{f1, f2}, false, false, nil)
	if !errors.Is(err, ErrCrossDirectoryShellMenu) {
		t.Fatalf("expected ErrCrossDirectoryShellMenu for cross-dir selection, got %v", err)
	}

	// #12: 常驻 Shell STA 线程空闲时必须正常派发 Win32/COM 消息，不能 SendMessage 超时
	ensureShellMenuWorker()
	hwnd := shellMenuHostHWND.Load()
	if hwnd == 0 {
		t.Fatal("expected shellMenuHostHWND initialized after ensureShellMenuWorker")
	}
	const (
		wmNull        = 0x0000
		smtoAbortHung = 0x0002
	)
	var lres uintptr
	start := time.Now()
	r1, _, callErr := procSendMessageTimeoutWTest.Call(
		hwnd,
		wmNull,
		0,
		0,
		smtoAbortHung,
		500,
		uintptr(unsafe.Pointer(&lres)),
	)
	if r1 == 0 {
		t.Fatalf("SendMessageTimeoutW to STA host HWND timed out/failed (err=%v, elapsed=%v)", callErr, time.Since(start))
	}
}

func TestAuditWindowsRecycleRejectsRemoteUNC(t *testing.T) {
	// #6: 网络共享路径不支持回收站时，移入回收站必须拒绝执行而非静默永久删除
	tgt := ScanTarget{ID: "folder:unc", Kind: TargetFolder, Path: `\\nonexistent-server-agentdeck\share`}
	err := DeleteTarget(context.Background(), tgt, `\\nonexistent-server-agentdeck\share\file.txt`, false)
	if err == nil {
		t.Fatal("expected DeleteTarget(permanent=false) to reject UNC path instead of silently nuking")
	}
}

func TestAuditWindowsWalkHardlinkAndSparseRealAlloc(t *testing.T) {
	// #13: 普通 Windows 扫描精准去重硬链接，并准确识别稀疏文件真实 0 物理分配
	tmp := t.TempDir()

	// 1. 64 KiB 文件 + 同目录硬链接
	origPath := filepath.Join(tmp, "orig_64k.bin")
	linkPath := filepath.Join(tmp, "link_64k.bin")
	payload := make([]byte, 64*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(origPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(origPath, linkPath); err != nil {
		t.Skipf("os.Link not supported on test volume: %v", err)
	}

	// 2. 64 MiB 逻辑大小、0 物理分配的稀疏文件
	sparsePath := filepath.Join(tmp, "sparse_64m.bin")
	spPtr, err := windows.UTF16PtrFromString(sparsePath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(
		spPtr,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.CREATE_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	const fsctlSetSparse = 0x000900C4
	var bytesRet uint32
	sparseOK := windows.DeviceIoControl(h, fsctlSetSparse, nil, 0, nil, 0, &bytesRet, nil) == nil
	if sparseOK {
		const sparseSize = int64(64 << 20)
		if _, err := windows.Seek(h, sparseSize, 0); err != nil {
			sparseOK = false
		} else if err := windows.SetEndOfFile(h); err != nil {
			sparseOK = false
		}
	}
	_ = windows.CloseHandle(h)
	if !sparseOK {
		_ = os.Remove(sparsePath)
	}

	tree, err := ScanWindowsWalk(context.Background(), TargetForFolder(tmp), ScanOptions{})
	if err != nil {
		t.Fatalf("ScanWindowsWalk failed: %v", err)
	}

	// 查找硬链接对与稀疏文件
	var hardlinkCount int
	var hardlinkAllocSum int64
	var sparseAlloc int64 = -1
	var sparseLogic int64
	for i := uint32(1); int(i) < len(tree.Nodes); i++ {
		name := tree.NodeName(i)
		nd := tree.Nodes[i]
		switch name {
		case "orig_64k.bin", "link_64k.bin":
			hardlinkAllocSum += nd.AllocSize
			if nd.IsHardlink() {
				hardlinkCount++
			}
		case "sparse_64m.bin":
			sparseAlloc = nd.AllocSize
			sparseLogic = nd.LogicalSize
		}
	}
	if hardlinkCount != 1 {
		t.Fatalf("expected exactly 1 secondary hardlink flag, got %d", hardlinkCount)
	}
	if hardlinkAllocSum != 64*1024 {
		t.Fatalf("hardlink pair total alloc = %d, want 65536 (deduplicated, not 131072)", hardlinkAllocSum)
	}
	if len(tree.HardlinkGroups) < 2 {
		t.Fatalf("expected HardlinkGroups registered for hardlink pair, got len=%d", len(tree.HardlinkGroups))
	}
	if sparseOK {
		if sparseLogic != 64<<20 {
			t.Fatalf("sparse LogicalSize = %d, want %d", sparseLogic, int64(64<<20))
		}
		if sparseAlloc != 0 {
			t.Fatalf("sparse AllocSize = %d, want 0 (not 64 MiB)", sparseAlloc)
		}
	}
}

func TestAuditMFTSameDirDistinctHardlinksAndExtentCoverage(t *testing.T) {
	// #14: 同目录下两个不同的非 DOS 硬链接长文件名必须同时保留，不能因为 parentRef 相同被吞掉
	arena := make([]byte, 0, 128)
	addName := func(s string, ns uint8) mftLink {
		off := uint32(len(arena))
		arena = append(arena, s...)
		return mftLink{
			parentRef: 5,
			nameOff:   off,
			nameLen:   uint16(len(s)),
			namespace: ns,
			arenaID:   0,
		}
	}
	lnkAlpha := addName("alpha_long_name.txt", 1)
	lnkBeta := addName("beta_long_name.txt", 1)
	lnkDOS := addName("ALPHAL~1.TXT", 2)

	workerArenas := [][]byte{arena}
	workerExtras := make([][]mftExtraLink, 2)
	var mergedExtras []mftExtraLink
	meta := &mftRecordMeta{inUse: true}

	attachMergedLink(meta, lnkAlpha, workerArenas, workerExtras, &mergedExtras, 1)
	attachMergedLink(meta, lnkBeta, workerArenas, workerExtras, &mergedExtras, 1)
	if !meta.primarySet || meta.extraStart == 0 || len(mergedExtras) != 1 {
		t.Fatalf("expected 2 distinct links in same parent dir (1 primary + 1 extra), got primarySet=%v extras=%d",
			meta.primarySet, len(mergedExtras))
	}
	// 同目录的 DOS 8.3 短名（ns=2）应与长名合并，不能再额外多出第 3 条
	attachMergedLink(meta, lnkDOS, workerArenas, workerExtras, &mergedExtras, 1)
	if len(mergedExtras) != 1 {
		t.Fatalf("expected DOS 8.3 alias not to create a duplicate link, got extras=%d", len(mergedExtras))
	}

	// #15: MFT 区段覆盖校验必须拒绝未完整覆盖 MftValidDataLength 的截断区段
	halfExtents := []mftExtent{{diskOffset: 4096 * 100, length: 40 * 1024}}
	if err := validateMFTExtentCoverage(halfExtents, 80*1024); err == nil {
		t.Fatal("expected validateMFTExtentCoverage to reject extents covering only half of MftValidDataLength")
	}
	if err := validateMFTExtentCoverage(halfExtents, 40*1024); err != nil {
		t.Fatalf("expected full extent coverage accepted, got %v", err)
	}
}
