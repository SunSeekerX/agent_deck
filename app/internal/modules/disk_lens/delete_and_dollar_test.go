package disklens

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

func TestNTFSDollarMetadataAttributionAndHardProtection(t *testing.T) {
	t.Parallel()

	rm := NewRuleManager("")
	ae := NewAttributionEngineWithEnv(rm, nil, "windows", map[string]string{
		"USERPROFILE":  `C:\Users\tester`,
		"LOCALAPPDATA": `C:\Users\tester\AppData\Local`,
		"APPDATA":      `C:\Users\tester\AppData\Roaming`,
		"PROGRAMDATA":  `C:\ProgramData`,
		"WINDIR":       `C:\Windows`,
	})

	target := ScanTarget{ID: "drive:d:", Kind: TargetDrive, Label: `D:\`, Path: `D:\`, FileSystem: "NTFS"}
	tree := NewScanTree(target, EngineMFT, 64)

	mftIdx := tree.AddChild(0, "$MFT", FlagMetadata|FlagSystem, 100, 512<<20, 512<<20)
	logIdx := tree.AddChild(0, "$LogFile", FlagMetadata|FlagSystem, 100, 64<<20, 64<<20)
	bmpIdx := tree.AddChild(0, "$Bitmap", FlagMetadata|FlagSystem, 100, 4<<20, 4<<20)
	secIdx := tree.AddChild(0, "$Secure", FlagMetadata|FlagSystem, 100, 2<<20, 2<<20)
	extDir := tree.AddChild(0, "$Extend", FlagDir|FlagMetadata|FlagSystem, 100, 0, 0)
	usnIdx := tree.AddChild(extDir, "$UsnJrnl", FlagMetadata|FlagSystem, 100, 32<<10, 32<<10) // <8MB 子目录小文件也必须识别
	rmDir := tree.AddChild(extDir, "$RmMetadata", FlagDir|FlagMetadata|FlagSystem, 100, 0, 0)
	txfIdx := tree.AddChild(rmDir, "$TxfLog", FlagDir|FlagMetadata|FlagSystem, 100, 0, 0)
	unknownMetaIdx := tree.AddChild(extDir, "$CustomInternalMeta", FlagMetadata|FlagSystem, 100, 4096, 4096)

	upgDir := tree.AddChild(0, "$WINDOWS.~BT", FlagDir, 100, 0, 0)
	tree.AddChild(upgDir, "setup.bin", 0, 100, 10<<20, 10<<20)
	winREDir := tree.AddChild(0, "$WinREAgent", FlagDir, 100, 0, 0)
	patchDir := tree.AddChild(0, "$PatchCache$", FlagDir, 100, 0, 0)
	dumpIdx := tree.AddChild(0, "DumpStack.log.tmp", FlagHidden|FlagSystem, 100, 16<<10, 16<<10)
	pnpmDir := tree.AddChild(0, ".pnpm-store", FlagDir, 100, 0, 0)

	recDir := tree.AddChild(0, "$RECYCLE.BIN", FlagDir|FlagHidden|FlagSystem, 100, 0, 0)
	sidDir := tree.AddChild(recDir, "S-1-5-21-1000-2000-3000-1001", FlagDir|FlagHidden|FlagSystem, 100, 0, 0)
	infoIdx := tree.AddChild(sidDir, "$IABC123.txt", FlagHidden, 100, 544, 544) // 极小元数据文件也必须识别
	payloadIdx := tree.AddChild(sidDir, "$RABC123.txt", 0, 100, 4096, 4096)
	payloadDir := tree.AddChild(sidDir, "$RDIR999", FlagDir, 100, 0, 0)
	tree.AddChild(payloadDir, "inner.bin", 0, 100, 1<<20, 1<<20)

	tree.Finalize()
	ae.ApplyToTree(tree)

	assertAttr := func(name string, idx uint32, wantSafety SafetyLevel, wantAppID string) {
		t.Helper()
		attr := tree.NodeAttr(idx)
		if attr == nil {
			t.Fatalf("%s: expected non-nil attribution", name)
		}
		if attr.Safety != wantSafety {
			t.Fatalf("%s: safety = %q, want %q (rule=%s)", name, attr.Safety, wantSafety, attr.RuleID)
		}
		if wantAppID != "" && attr.AppID != wantAppID {
			t.Fatalf("%s: appID = %q, want %q", name, attr.AppID, wantAppID)
		}
		if attr.LocalizedNote("zh-Hans") == "" || attr.LocalizedNote("en") == "" {
			t.Fatalf("%s: expected both zh-Hans and en notes, got %+v", name, attr.Notes)
		}
	}

	assertAttr("$MFT", mftIdx, SafetySystem, "ntfs_meta")
	assertAttr("$LogFile", logIdx, SafetySystem, "ntfs_meta")
	assertAttr("$Bitmap", bmpIdx, SafetySystem, "ntfs_meta")
	assertAttr("$Secure", secIdx, SafetySystem, "ntfs_meta")
	assertAttr("$Extend", extDir, SafetySystem, "ntfs_meta")
	assertAttr("$UsnJrnl", usnIdx, SafetySystem, "ntfs_meta")
	assertAttr("$RmMetadata", rmDir, SafetySystem, "ntfs_meta")
	assertAttr("$TxfLog", txfIdx, SafetySystem, "ntfs_meta")
	assertAttr("$CustomInternalMeta", unknownMetaIdx, SafetySystem, "ntfs_meta")
	assertAttr("$WINDOWS.~BT", upgDir, SafetySafe, "windows_os")
	assertAttr("$WinREAgent", winREDir, SafetyCaution, "windows_os")
	assertAttr("$PatchCache$", patchDir, SafetySystem, "windows_os")
	assertAttr("DumpStack.log.tmp", dumpIdx, SafetySystem, "windows_os")
	assertAttr(".pnpm-store", pnpmDir, SafetySafe, "nodejs")
	assertAttr("$RECYCLE.BIN", recDir, SafetySafe, "windows_os")
	assertAttr("SID dir", sidDir, SafetySafe, "windows_os")
	assertAttr("$IABC123.txt", infoIdx, SafetyCaution, "windows_os")
	assertAttr("$RABC123.txt", payloadIdx, SafetySafe, "windows_os")
	assertAttr("$RDIR999", payloadDir, SafetySafe, "windows_os")

	// 单路径浏览模式同样精确识别
	for _, tc := range []struct {
		path   string
		isDir  bool
		safety SafetyLevel
	}{
		{`D:\$MFT`, false, SafetySystem},
		{`D:\$Extend\$UsnJrnl`, false, SafetySystem},
		{`D:\$WINDOWS.~BT`, true, SafetySafe},
		{`D:\.pnpm-store`, true, SafetySafe},
		{`D:\$RECYCLE.BIN\S-1-5-21-1001`, true, SafetySafe},
		{`D:\$RECYCLE.BIN\S-1-5-21-1001\$I999999.zip`, false, SafetyCaution},
		{`D:\$RECYCLE.BIN\S-1-5-21-1001\$R999999.zip`, false, SafetySafe},
	} {
		a := ae.MatchSinglePath(tc.path, tc.isDir, 512)
		if a == nil || a.Safety != tc.safety {
			t.Fatalf("MatchSinglePath(%q) = %+v, want safety %q", tc.path, a, tc.safety)
		}
	}

	// 硬保护断言：NTFS 元文件与 $Extend 子项绝不允许删除
	for _, idx := range []uint32{mftIdx, logIdx, bmpIdx, secIdx, extDir, usnIdx, rmDir, txfIdx, unknownMetaIdx} {
		if _, _, err := CheckDeleteSafety(tree, idx); !errors.Is(err, ErrProtectedSystemPath) {
			t.Fatalf("CheckDeleteSafety(%s) = %v, want ErrProtectedSystemPath", tree.FullPath(idx), err)
		}
	}
	for _, p := range []string{`D:\$MFT`, `C:\$LogFile`, `D:\$Extend`, `D:\$Extend\$UsnJrnl`, `D:\$Extend\$RmMetadata\$TxfLog`} {
		if !IsProtectedPath(p, false) {
			t.Fatalf("IsProtectedPath(%q) = false, want true", p)
		}
	}
	// 回收站内 $R / $I 与升级临时目录允许用户手动删除
	for _, idx := range []uint32{upgDir, infoIdx, payloadIdx, payloadDir} {
		if _, _, err := CheckDeleteSafety(tree, idx); err != nil {
			t.Fatalf("CheckDeleteSafety(%s) unexpected error: %v", tree.FullPath(idx), err)
		}
	}
}

func TestParseRecycleBinInfoV1AndV2AndLookup(t *testing.T) {
	t.Parallel()

	wantTime := time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)
	const winEpochDiff = int64(116444736000000000)
	ft := uint64(wantTime.Unix()*10000000 + winEpochDiff)

	encodeUTF16LE := func(s string) []byte {
		u := utf16.Encode([]rune(s))
		out := make([]byte, (len(u)+1)*2)
		for i, c := range u {
			binary.LittleEndian.PutUint16(out[i*2:], c)
		}
		return out
	}

	// 1. Windows 10/11 v2 格式
	origV2 := `D:\code\ssx\big_project\node_modules`
	pathBytesV2 := encodeUTF16LE(origV2)
	v2 := make([]byte, 28+len(pathBytesV2))
	binary.LittleEndian.PutUint64(v2[0:8], 2)
	binary.LittleEndian.PutUint64(v2[8:16], 123456789)
	binary.LittleEndian.PutUint64(v2[16:24], ft)
	binary.LittleEndian.PutUint32(v2[24:28], uint32(len(pathBytesV2)/2))
	copy(v2[28:], pathBytesV2)

	parsedV2, ok := ParseRecycleBinInfoBytes(v2)
	if !ok {
		t.Fatal("expected ParseRecycleBinInfoBytes(v2) to succeed")
	}
	if parsedV2.OriginalPath != origV2 || parsedV2.OriginalSize != 123456789 {
		t.Fatalf("v2 parsed = %+v", parsedV2)
	}
	if parsedV2.DeletedAt.UTC().Unix() != wantTime.Unix() {
		t.Fatalf("v2 DeletedAt = %v, want %v", parsedV2.DeletedAt.UTC(), wantTime)
	}

	// 2. Vista/Win7 v1 格式
	origV1 := `D:\old_archive\backup.zip`
	v1 := make([]byte, 544)
	binary.LittleEndian.PutUint64(v1[0:8], 1)
	binary.LittleEndian.PutUint64(v1[8:16], 9999)
	binary.LittleEndian.PutUint64(v1[16:24], ft)
	copy(v1[24:], encodeUTF16LE(origV1))

	parsedV1, ok := ParseRecycleBinInfoBytes(v1)
	if !ok || parsedV1.OriginalPath != origV1 || parsedV1.OriginalSize != 9999 {
		t.Fatalf("v1 parsed = %+v, ok=%v", parsedV1, ok)
	}

	// 3. 截断/未知版本不 panic
	if _, ok := ParseRecycleBinInfoBytes([]byte{1, 2, 3}); ok {
		t.Fatal("expected truncated bytes to fail")
	}
	badVer := make([]byte, 64)
	binary.LittleEndian.PutUint64(badVer[0:8], 99)
	if _, ok := ParseRecycleBinInfoBytes(badVer); ok {
		t.Fatal("expected unknown version to fail")
	}

	// 4. LookupRecycleBinOriginalInfo 映射 $R -> $I 真实文件读取
	tmp := t.TempDir()
	sidDir := filepath.Join(tmp, "$RECYCLE.BIN", "S-1-5-21-1001")
	if err := os.MkdirAll(sidDir, 0o755); err != nil {
		t.Fatal(err)
	}
	infoFile := filepath.Join(sidDir, "$IXYZ123.bin")
	payloadFile := filepath.Join(sidDir, "$RXYZ123.bin")
	if err := os.WriteFile(infoFile, v2, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payloadFile, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := RecycleBinInfoPathForEntry(`D:\$RECYCLE.BIN\S-1-5-21-1001\$RXYZ123.bin`); !ok || filepath.Base(got) != "$IXYZ123.bin" {
		t.Fatalf("RecycleBinInfoPathForEntry($R) = %q, ok=%v", got, ok)
	}
	// 常规子目录路径不应误判为回收站条目
	if _, ok := RecycleBinInfoPathForEntry(`D:\code\app\$RXYZ123.bin`); ok {
		t.Fatal("non-recycle-bin path must not match")
	}
}

func TestProtectedPathHandlesExtendedWinPrefixes(t *testing.T) {
	t.Parallel()

	for _, p := range []string{
		`D:\$MFT`,
		`\\?\D:\$MFT`,
		`\\?\d:\$mft`,
		`\\?\D:\$Extend`,
		`\\?\D:\$Extend\$UsnJrnl`,
		`\\.\C:\$LogFile`,
		`\??\D:\$Bitmap`,
	} {
		if !IsProtectedPath(p, false) {
			t.Fatalf("IsProtectedPath(%q) = false, want true", p)
		}
	}
}

func TestRecycleBinStrictSIDAndItemValidationAndTruncation(t *testing.T) {
	t.Parallel()

	rm := NewRuleManager("")
	ae := NewAttributionEngineWithEnv(rm, nil, "windows", map[string]string{
		"USERPROFILE": `C:\Users\tester`,
	})

	// 1. 普通子目录 $RECYCLE.BIN\reports\$Revenue.xlsx 不得被误标为回收站可安全清理
	for _, bogus := range []string{
		`D:\$RECYCLE.BIN\reports\$Revenue.xlsx`,
		`D:\$RECYCLE.BIN\S-1-5-21-1001\$RevenueLong.xlsx`,
		`D:\$RECYCLE.BIN\S-1-5-21-1001\$R12.txt`,
		`D:\$RECYCLE.BIN\not-a-sid\$RABC123.zip`,
	} {
		if a := ae.MatchSinglePath(bogus, false, 1024); a != nil {
			t.Fatalf("MatchSinglePath(%q) = %+v, want nil", bogus, a)
		}
		if _, ok := RecycleBinInfoPathForEntry(bogus); ok {
			t.Fatalf("RecycleBinInfoPathForEntry(%q) = true, want false", bogus)
		}
	}
	// 树归属模式同样不得误标
	target := ScanTarget{ID: "drive:d:", Kind: TargetDrive, Label: `D:\`, Path: `D:\`, FileSystem: "NTFS"}
	tree := NewScanTree(target, EngineWalk, 16)
	rec := tree.AddChild(0, "$RECYCLE.BIN", FlagDir, 100, 0, 0)
	rep := tree.AddChild(rec, "reports", FlagDir, 100, 0, 0)
	rev := tree.AddChild(rep, "$Revenue.xlsx", 0, 100, 4096, 4096)
	tree.Finalize()
	ae.ApplyToTree(tree)
	if a := tree.NodeAttr(rev); a != nil {
		t.Fatalf("tree attribution misclassified $RECYCLE.BIN\\reports\\$Revenue.xlsx as %+v", a)
	}

	// 2. 截断的 v2 与 v1 回收站 $I 元数据必须被拒绝（不得截短后返回部分路径）
	truncV2 := make([]byte, 28+8)
	binary.LittleEndian.PutUint64(truncV2[0:8], 2)
	binary.LittleEndian.PutUint64(truncV2[8:16], 1024)
	binary.LittleEndian.PutUint64(truncV2[16:24], 133000000000000000)
	binary.LittleEndian.PutUint32(truncV2[24:28], 100) // 声明 100 UTF-16 字符，实际只有 4 个
	for i, r := range []rune(`D:\x`) {
		binary.LittleEndian.PutUint16(truncV2[28+i*2:], uint16(r))
	}
	if info, ok := ParseRecycleBinInfoBytes(truncV2); ok {
		t.Fatalf("truncated v2 $I must fail, got %+v", info)
	}

	truncV1 := make([]byte, 24+8) // 缺少 NUL 终止符且不足 544 字节
	binary.LittleEndian.PutUint64(truncV1[0:8], 1)
	binary.LittleEndian.PutUint64(truncV1[8:16], 1024)
	binary.LittleEndian.PutUint64(truncV1[16:24], 133000000000000000)
	for i, r := range []rune(`D:\x`) {
		binary.LittleEndian.PutUint16(truncV1[24+i*2:], uint16(r))
	}
	if info, ok := ParseRecycleBinInfoBytes(truncV1); ok {
		t.Fatalf("truncated v1 $I without NUL must fail, got %+v", info)
	}

	// 3. 配对路径映射 $R <-> $I
	if comp, ok := RecycleBinCompanionPath(`D:\$RECYCLE.BIN\S-1-5-21-1001\$RABC123.zip`); !ok || filepath.Base(comp) != "$IABC123.zip" {
		t.Fatalf("RecycleBinCompanionPath($R) = %q, ok=%v", comp, ok)
	}
	if comp, ok := RecycleBinCompanionPath(`D:\$RECYCLE.BIN\S-1-5-21-1001\$IABC123.zip`); !ok || filepath.Base(comp) != "$RABC123.zip" {
		t.Fatalf("RecycleBinCompanionPath($I) = %q, ok=%v", comp, ok)
	}
}

func TestSmallFileExtensionHeuristicConsistentBetweenTreeAndBrowse(t *testing.T) {
	t.Parallel()

	rm := NewRuleManager("")
	ae := NewAttributionEngineWithEnv(rm, nil, "windows", map[string]string{
		"USERPROFILE": `C:\Users\Test`,
	})
	target := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Label: `C:\`, Path: `C:\`, FileSystem: "NTFS"}
	tree := NewScanTree(target, EngineWalk, 16)
	users := tree.AddChild(0, "Users", FlagDir, 100, 0, 0)
	testUser := tree.AddChild(users, "Test", FlagDir, 100, 0, 0)
	smallISO := tree.AddChild(testUser, "small.iso", 0, 100, 1, 1)
	bigISO := tree.AddChild(testUser, "big.iso", 0, 100, 16<<20, 16<<20)
	tree.Finalize()
	ae.ApplyToTree(tree)

	treeSmall := tree.NodeAttr(smallISO)
	browseSmall := ae.MatchSinglePath(`C:\Users\Test\small.iso`, false, 1)
	if treeSmall != nil || browseSmall != nil {
		t.Fatalf("1-byte small.iso must match consistently as nil in tree (%+v) and browse (%+v)", treeSmall, browseSmall)
	}
	treeBig := tree.NodeAttr(bigISO)
	browseBig := ae.MatchSinglePath(`C:\Users\Test\big.iso`, false, 16<<20)
	if treeBig == nil || browseBig == nil || treeBig.AppID != browseBig.AppID {
		t.Fatalf("16MiB big.iso should match identically in tree (%+v) and browse (%+v)", treeBig, browseBig)
	}
}

func TestNonNTFSVolumeDollarMFTNotLockedOrMisattributed(t *testing.T) {
	t.Parallel()

	rm := NewRuleManager("")
	ae := NewAttributionEngineWithEnv(rm, nil, "windows", nil)
	exfatTarget := ScanTarget{ID: "drive:e:", Kind: TargetDrive, Label: `E:\`, Path: `E:\`, FileSystem: "exFAT"}
	tree := NewScanTree(exfatTarget, EngineWalk, 16)
	mftFile := tree.AddChild(0, "$MFT", 0, 100, 4096, 4096)
	tree.Finalize()
	ae.ApplyToTree(tree)

	if attr := tree.NodeAttr(mftFile); attr != nil {
		t.Fatalf("exFAT $MFT must not be attributed as ntfs_meta, got %+v", attr)
	}
	if attr := ae.MatchSinglePathForFS(`E:\$MFT`, false, 4096, "exFAT"); attr != nil {
		t.Fatalf("MatchSinglePathForFS(exFAT, $MFT) = %+v, want nil", attr)
	}
	if IsProtectedPathForFS(`E:\$MFT`, false, "exFAT") {
		t.Fatal("IsProtectedPathForFS(exFAT, $MFT) = true, want false")
	}
	if _, _, err := CheckDeleteSafety(tree, mftFile); err != nil {
		t.Fatalf("CheckDeleteSafety(exFAT $MFT) = %v, want nil", err)
	}
	// NTFS 卷上仍必须严格保护
	if !IsProtectedPathForFS(`D:\$MFT`, false, "NTFS") {
		t.Fatal("IsProtectedPathForFS(NTFS, $MFT) = false, want true")
	}
}

func TestScanTreeConcurrentDeleteAndAnalyticsRaceFree(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	target := TargetForFolder(tmp)
	tree := NewScanTree(target, EngineWalk, 512)
	dir := tree.AddChild(0, "work", FlagDir, 100, 0, 0)
	nodeIDs := make([]uint32, 0, 240)
	for i := 0; i < 240; i++ {
		name := fmt.Sprintf("item_%03d.bin", i)
		p := filepath.Join(tmp, "work", name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("same-duplicate-content-bytes-123456"), 0o644)
		id := tree.AddChild(dir, name, 0, 100, 35, 4096)
		nodeIDs = append(nodeIDs, id)
	}
	tree.Finalize()

	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 并发读者：扩展名聚合、重复文件查重、目录树扁平搜索、增长快照
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			_ = AggregateByExtensionContext(ctx, tree, 20)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			_, _ = FindDuplicateFiles(ctx, tree, 16, 20)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			_ = tree.FlattenVisibleContext(ctx, 0, nil, "item", FilterSafetyAll, 0, SortByAlloc, false, "en", 100)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			_ = BuildScanSummarySnapshot(tree)
		}
	}()

	// 并发写者：主线程分批删除节点
	for i := 0; i < len(nodeIDs); i += 10 {
		tree.MarkDeletedBatch(nodeIDs[i : i+10])
	}
	wg.Wait()
	if tree.Nodes[0].FileCount != 0 {
		t.Fatalf("expected all 240 files marked deleted, remaining=%d", tree.Nodes[0].FileCount)
	}
}

func TestFindNodesByPathsSixteenThousandSiblingsFast(t *testing.T) {
	t.Parallel()

	target := ScanTarget{ID: "folder:bench", Kind: TargetFolder, Path: `D:\bulk`}
	const count = 16000
	tree := NewScanTree(target, EngineWalk, count+16)
	dir := tree.AddChild(0, "many", FlagDir, 100, 0, 0)
	paths := make([]string, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("f_%05d.dat", i)
		tree.AddChild(dir, name, 0, 100, 1024, 4096)
		paths[i] = `D:\bulk\many\` + name
	}
	tree.Finalize()

	start := time.Now()
	indices := tree.FindNodesByPaths(paths)
	tree.MarkDeletedBatch(indices)
	elapsed := time.Since(start)

	if len(indices) != count {
		t.Fatalf("FindNodesByPaths resolved %d nodes, want %d", len(indices), count)
	}
	if tree.Nodes[0].FileCount != 0 || tree.Nodes[0].AllocSize != 0 {
		t.Fatalf("expected all 16k nodes marked deleted: files=%d alloc=%d", tree.Nodes[0].FileCount, tree.Nodes[0].AllocSize)
	}
	// 即使在 -race 检测模式下也应远低于 500ms（原 O(N^2) 非竞态都需要 1.50s）
	if elapsed > 500*time.Millisecond {
		t.Fatalf("16k sibling FindNodesByPaths+MarkDeletedBatch too slow: %v", elapsed)
	}
}

func TestProtectedPathBlocksVolumeGUIDAndAdminShareUNC(t *testing.T) {
	t.Parallel()

	for _, p := range []string{
		`\\?\Volume{12345678-1234-1234-1234-1234567890ab}\`,
		`\\?\Volume{12345678-1234-1234-1234-1234567890ab}\$MFT`,
		`\\?\Volume{12345678-1234-1234-1234-1234567890ab}\$Extend\$UsnJrnl`,
		`\\?\Volume{12345678-1234-1234-1234-1234567890ab}\Windows`,
		`\\?\UNC\localhost\C$\Windows`,
		`\\?\UNC\localhost\C$\Windows\System32`,
		`\\?\UNC\localhost\ADMIN$`,
		`\\localhost\D$\$MFT`,
		`\\localhost\C$\`,
	} {
		if !IsProtectedPath(p, false) {
			t.Fatalf("IsProtectedPath(%q) = false, want true", p)
		}
	}
	for _, allowed := range []string{
		`\\?\UNC\localhost\C$\Users\tester\temp.txt`,
		`\\fileserver\shared\reports\q1.xlsx`,
		`\\?\Volume{12345678-1234-1234-1234-1234567890ab}\temp_work\cache.bin`,
	} {
		if IsProtectedPath(allowed, false) {
			t.Fatalf("IsProtectedPath(%q) = true, want false", allowed)
		}
	}
}

func TestScanTreeUpdateTargetCapacityConcurrentWithExportJSONRaceFree(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	target := ScanTarget{
		ID:         "drive:d:",
		Kind:       TargetDrive,
		Label:      `D:\`,
		Path:       `D:\`,
		FileSystem: "NTFS",
		TotalBytes: 1 << 40,
		FreeBytes:  512 << 30,
		UsedBytes:  512 << 30,
	}
	tree := NewScanTree(target, EngineWalk, 64)
	dir := tree.AddChild(0, "projects", FlagDir, 100, 0, 0)
	for i := 0; i < 40; i++ {
		tree.AddChild(dir, fmt.Sprintf("f_%02d.dat", i), 0, 100, 4096, 4096)
	}
	tree.Finalize()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			out := filepath.Join(tmp, fmt.Sprintf("export_%02d.json", i))
			if err := ExportTreeJSON(tree, out); err != nil {
				t.Errorf("ExportTreeJSON failed: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 60; i++ {
			upd := target
			upd.FreeBytes = (512 << 30) + int64(i)*4096
			upd.UsedBytes = upd.TotalBytes - upd.FreeBytes
			tree.UpdateTargetCapacity(upd)
		}
	}()
	wg.Wait()
}

func TestFindNodesByPathsAndRelativePathUnicodeCaseFoldNoPanic(t *testing.T) {
	t.Parallel()

	// Ⱥ (U+023A, 2 UTF-8 bytes) -> ⱥ (U+2C65, 3 UTF-8 bytes)；K (U+212A, 3 bytes) -> k (1 byte)
	for _, tc := range []struct {
		name     string
		rootPath string
		queryDir string
	}{
		{name: "latin_A_stroke", rootPath: `D:\Ⱥ`, queryDir: `D:\Ⱥ`},
		{name: "latin_A_stroke_folded", rootPath: `D:\Ⱥ`, queryDir: `d:\ⱥ`},
		{name: "kelvin_sign", rootPath: `D:\K`, queryDir: `D:\K`},
		{name: "kelvin_sign_folded", rootPath: `D:\K`, queryDir: `D:\k`},
	} {
		target := ScanTarget{ID: "folder:" + tc.name, Kind: TargetFolder, Path: tc.rootPath}
		tree := NewScanTree(target, EngineWalk, 32)
		paths := make([]string, 12)
		for i := 0; i < 12; i++ {
			fn := fmt.Sprintf("file_%02d.txt", i)
			tree.AddChild(0, fn, 0, 100, 128, 4096)
			paths[i] = tc.queryDir + `\` + fn
		}
		tree.Finalize()
		got := tree.FindNodesByPaths(paths)
		if len(got) != 12 {
			t.Fatalf("%s: FindNodesByPaths resolved %d nodes, want 12", tc.name, len(got))
		}
		if rel, ok := RelativeTargetPath(target, tc.rootPath, tc.queryDir+`\file_00.txt`); !ok || rel != "file_00.txt" {
			t.Fatalf("%s: RelativeTargetPath = (%q, %v), want (file_00.txt, true)", tc.name, rel, ok)
		}
	}
}

func TestFindNodesByPathsPreservesCaseSensitiveWindowsSiblings(t *testing.T) {
	t.Parallel()

	target := ScanTarget{ID: "folder:cs", Kind: TargetFolder, Path: `D:\cs_dir`}
	tree := NewScanTree(target, EngineWalk, 32)
	pairs := [][2]string{
		{"A.txt", "a.txt"},
		{"B.txt", "b.txt"},
		{"C.txt", "c.txt"},
		{"D.txt", "d.txt"},
		{"E.txt", "e.txt"},
	}
	wantIDs := make(map[uint32]bool, 10)
	paths := make([]string, 0, 10)
	for _, pair := range pairs {
		id1 := tree.AddChild(0, pair[0], 0, 100, 10, 4096)
		id2 := tree.AddChild(0, pair[1], 0, 100, 20, 4096)
		wantIDs[id1] = true
		wantIDs[id2] = true
		paths = append(paths, `D:\cs_dir\`+pair[0], `D:\cs_dir\`+pair[1])
	}
	tree.Finalize()

	got := tree.FindNodesByPaths(paths)
	if len(got) != 10 {
		t.Fatalf("case-sensitive FindNodesByPaths resolved %d nodes, want 10", len(got))
	}
	gotSet := make(map[uint32]bool, len(got))
	for _, id := range got {
		gotSet[id] = true
	}
	for id := range wantIDs {
		if !gotSet[id] {
			t.Fatalf("missing case-sensitive node id %d (%s)", id, tree.FullPath(id))
		}
	}
}

func TestRecycleBinPathRejectsUNCAndInvalidSIDAndSupportsExtendedPrefix(t *testing.T) {
	t.Parallel()

	// 普通 UNC 共享名恰好为 $RECYCLE.BIN 或非法超大 SID 数值必须拒绝
	for _, invalid := range []string{
		`\\server\$RECYCLE.BIN\S-1-5-21-1001\$RABC123.txt`,
		`\\?\UNC\server\$RECYCLE.BIN\S-1-5-21-1001\$RABC123.txt`,
		`D:\$RECYCLE.BIN\S-1-5-99999999999999999999\$RABC123.txt`,
		`D:\$RECYCLE.BIN\S-1-281474976710656-21-1001\$RABC123.txt`,
		`D:\$RECYCLE.BIN\S-1-05-21-1001\$RABC123.txt`,
		`D:\$RECYCLE.BIN\S-1-5\$RABC123.txt`,
	} {
		if comp, ok := RecycleBinCompanionPath(invalid); ok {
			t.Fatalf("RecycleBinCompanionPath(%q) = (%q, true), want false", invalid, comp)
		}
		if info, ok := RecycleBinInfoPathForEntry(invalid); ok {
			t.Fatalf("RecycleBinInfoPathForEntry(%q) = (%q, true), want false", invalid, info)
		}
	}

	// 带 \\?\ 本地扩展前缀的真实回收站路径必须正确识别并保留前缀
	extPayload := `\\?\D:\$RECYCLE.BIN\S-1-5-21-1000-2000-3000-1001\$RABC123.zip`
	comp, ok := RecycleBinCompanionPath(extPayload)
	if !ok || comp != `\\?\D:\$RECYCLE.BIN\S-1-5-21-1000-2000-3000-1001\$IABC123.zip` {
		t.Fatalf("RecycleBinCompanionPath(extended) = (%q, %v)", comp, ok)
	}
	infoPath, ok := RecycleBinInfoPathForEntry(extPayload)
	if !ok || infoPath != comp {
		t.Fatalf("RecycleBinInfoPathForEntry(extended) = (%q, %v)", infoPath, ok)
	}
}
