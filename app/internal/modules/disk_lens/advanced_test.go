package disklens

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFindDuplicateFilesThreeStageExactDedup(t *testing.T) {
	root := t.TempDir()
	// 构造 32KB 文件，覆盖 8KB 首尾快速指纹与中间字节差异场景
	makePayload := func(head, mid, tail byte) []byte {
		b := make([]byte, 32*1024)
		for i := 0; i < 8*1024; i++ {
			b[i] = head
		}
		for i := 8 * 1024; i < 24*1024; i++ {
			b[i] = mid
		}
		for i := 24 * 1024; i < 32*1024; i++ {
			b[i] = tail
		}
		return b
	}

	writeF := func(rel string, data []byte) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	dupPayload := makePayload('A', 'M', 'Z')
	sameHeadTailDiffMid := makePayload('A', 'X', 'Z') // 同大小且首尾8KB完全一致，但中间不同 -> 必须被 Stage 3 剔除！
	sameSizeDiffTail := makePayload('A', 'M', 'Q')    // 同大小但尾部不同 -> 必须被 Stage 2 剔除！
	smallDup := []byte("tiny")

	writeF("dir1/copy1.bin", dupPayload)
	writeF("dir2/copy2.bin", dupPayload)
	writeF("dir2/copy3.bin", dupPayload)
	writeF("dir1/diff_mid.bin", sameHeadTailDiffMid)
	writeF("dir1/diff_tail.bin", sameSizeDiffTail)
	writeF("dir1/small1.txt", smallDup)
	writeF("dir2/small2.txt", smallDup)

	tree := NewScanTree(ScanTarget{ID: "test_dup", Kind: TargetFolder, Path: root}, EngineWalk, 32)
	d1 := tree.AddChild(0, "dir1", FlagDir, 100, 0, 0)
	d2 := tree.AddChild(0, "dir2", FlagDir, 100, 0, 0)
	sz := int64(len(dupPayload))
	tree.AddChild(d1, "copy1.bin", 0, 100, sz, sz)
	tree.AddChild(d2, "copy2.bin", 0, 100, sz, sz)
	tree.AddChild(d2, "copy3.bin", 0, 100, sz, sz)
	// 硬链接标记必须被跳过，不能误判为可释放重复
	tree.AddChild(d2, "copy2_hl.bin", FlagHardlink, 100, sz, 0)
	tree.AddChild(d1, "diff_mid.bin", 0, 100, sz, sz)
	tree.AddChild(d1, "diff_tail.bin", 0, 100, sz, sz)
	tree.AddChild(d1, "small1.txt", 0, 100, int64(len(smallDup)), int64(len(smallDup)))
	tree.AddChild(d2, "small2.txt", 0, 100, int64(len(smallDup)), int64(len(smallDup)))
	tree.Finalize()

	groups, err := FindDuplicateFiles(context.Background(), tree, 1024, 50)
	if err != nil {
		t.Fatalf("FindDuplicateFiles: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("expected exactly 1 exact duplicate group, got %d: %+v", len(groups), groups)
	}
	g := groups[0]
	if len(g.Files) != 3 {
		t.Fatalf("expected 3 identical files in group, got %d: %+v", len(g.Files), g.Files)
	}
	wantWasted := sz * 2
	if g.WastedBytes != wantWasted {
		t.Fatalf("WastedBytes = %d, want %d", g.WastedBytes, wantWasted)
	}
	if len(g.Hash) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %q", g.Hash)
	}
}

func TestAggregateByExtension(t *testing.T) {
	tree := NewScanTree(ScanTarget{ID: "test_ext", Kind: TargetFolder, Path: `D:\work`}, EngineWalk, 16)
	d := tree.AddChild(0, "models", FlagDir, 100, 0, 0)
	tree.AddChild(d, "llama.GGUF", 0, 100, 4000, 4000)
	tree.AddChild(d, "qwen.gguf", 0, 100, 3000, 3000)
	tree.AddChild(d, "ext4.vhdx", 0, 100, 2000, 2000)
	tree.AddChild(d, "archive.zip", 0, 100, 600, 600)
	tree.AddChild(d, "README", 0, 100, 400, 400)
	tree.AddChild(d, "deleted.vhdx", FlagDeleted, 100, 9999, 9999)
	tree.Finalize()

	res := AggregateByExtension(tree, 3)
	if len(res) != 3 {
		t.Fatalf("expected top 3 entries (2 + other), got %d: %+v", len(res), res)
	}
	if res[0].Ext != ".gguf" || res[0].FileCount != 2 || res[0].TotalAlloc != 7000 {
		t.Fatalf("unexpected ext[0]: %+v", res[0])
	}
	if res[1].Ext != ".vhdx" || res[1].TotalAlloc != 2000 {
		t.Fatalf("unexpected ext[1]: %+v", res[1])
	}
	if res[2].Ext != "other" || res[2].TotalAlloc != 1000 {
		t.Fatalf("unexpected ext[2] other bucket: %+v", res[2])
	}
}

func TestScanGrowthSnapshotAndDiff(t *testing.T) {
	dataDir := t.TempDir()
	target := ScanTarget{ID: "drive:C", Kind: TargetDrive, Path: `C:\`}

	tree1 := NewScanTree(target, EngineWalk, 16)
	tree1.ScannedAt = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	u1 := tree1.AddChild(0, "Users", FlagDir, 100, 0, 0)
	cache1 := tree1.AddChild(u1, "Cache", FlagDir, 100, 0, 0)
	tree1.AddChild(cache1, "a.bin", 0, 100, 1000, 1000)
	oldDir := tree1.AddChild(0, "TempOld", FlagDir, 100, 0, 0)
	tree1.AddChild(oldDir, "old.log", 0, 100, 5000, 5000)
	tree1.Finalize()

	if _, err := SaveScanSummarySnapshot(dataDir, tree1); err != nil {
		t.Fatalf("SaveScanSummarySnapshot #1: %v", err)
	}

	latest1, err := LoadLatestScanSummary(dataDir, target.ID)
	if err != nil || latest1 == nil || latest1.RootAlloc != 6000 {
		t.Fatalf("LoadLatestScanSummary #1 unexpected: %+v, err=%v", latest1, err)
	}

	tree2 := NewScanTree(target, EngineWalk, 16)
	tree2.ScannedAt = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	u2 := tree2.AddChild(0, "Users", FlagDir, 200, 0, 0)
	cache2 := tree2.AddChild(u2, "Cache", FlagDir, 200, 0, 0)
	tree2.AddChild(cache2, "a.bin", 0, 200, 9000, 9000) // +8000 暴涨
	models2 := tree2.AddChild(0, "Models", FlagDir, 200, 0, 0)
	tree2.AddChild(models2, "m.gguf", 0, 200, 4000, 4000) // 新增目录 +4000
	tree2.Finalize()

	if _, err := SaveScanSummarySnapshot(dataDir, tree2); err != nil {
		t.Fatalf("SaveScanSummarySnapshot #2: %v", err)
	}

	hist, err := LoadScanGrowthHistory(dataDir, target.ID)
	if err != nil || hist == nil || hist.Previous == nil || hist.Latest == nil {
		t.Fatalf("expected both Previous and Latest snapshots, got: %+v, err=%v", hist, err)
	}

	diff := DiffScanSummaries(hist.Previous, hist.Latest, 10)
	if !diff.HasPrevious || diff.RootDeltaBytes != 7000 {
		t.Fatalf("unexpected root diff: %+v", diff)
	}
	if len(diff.TopGrown) < 2 {
		t.Fatalf("expected grown directories, got: %+v", diff.TopGrown)
	}
	if diff.TopGrown[0].DeltaBytes != 8000 {
		t.Fatalf("expected largest growth +8000, got: %+v", diff.TopGrown[0])
	}
	if len(diff.TopShrunk) != 1 || diff.TopShrunk[0].DeltaBytes != -5000 {
		t.Fatalf("expected TempOld shrunk -5000, got: %+v", diff.TopShrunk)
	}
}

func TestExportTreeCSVAndJSON(t *testing.T) {
	dir := t.TempDir()
	tree := NewScanTree(ScanTarget{ID: "exp", Kind: TargetFolder, Path: `D:\proj`}, EngineWalk, 16)
	sub := tree.AddChild(0, "logs", FlagDir, 1700000000, 0, 0)
	tree.AddChild(sub, "app.log", 0, 1700000000, 2048, 4096)
	tree.Finalize()

	csvPath := filepath.Join(dir, "report.csv")
	if err := ExportTreeCSV(tree, csvPath); err != nil {
		t.Fatalf("ExportTreeCSV: %v", err)
	}
	csvRaw, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatalf("read csv: %v", err)
	}
	if !bytes.HasPrefix(csvRaw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected UTF-8 BOM in CSV export")
	}
	records, err := csv.NewReader(bytes.NewReader(csvRaw[3:])).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(records) != 4 { // header + root + logs + app.log
		t.Fatalf("expected 4 CSV rows, got %d: %+v", len(records), records)
	}
	if !strings.HasSuffix(records[3][0], "app.log") || records[3][3] != "4096" {
		t.Fatalf("unexpected CSV file row: %+v", records[3])
	}

	jsonPath := filepath.Join(dir, "report.json")
	if err := ExportTreeJSON(tree, jsonPath); err != nil {
		t.Fatalf("ExportTreeJSON: %v", err)
	}
	jsonRaw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read json: %v", err)
	}
	var report TreeJSONReport
	if err := json.Unmarshal(jsonRaw, &report); err != nil {
		t.Fatalf("unmarshal json report: %v", err)
	}
	if report.RootAllocBytes != 4096 || report.TotalFiles != 1 || len(report.Extensions) != 1 || report.Extensions[0].Ext != ".log" {
		t.Fatalf("unexpected JSON report: %+v", report)
	}
}

func TestFindDuplicateFilesBranchAndBoundAndSmallFastPath(t *testing.T) {
	root := t.TempDir()
	tree := NewScanTree(ScanTarget{ID: "test_dup_bb", Kind: TargetFolder, Path: root}, EngineWalk, 64)
	dir := tree.AddChild(0, "files", FlagDir, 100, 0, 0)

	addDupGroup := func(prefix string, size int, copies int, fill byte) {
		payload := bytes.Repeat([]byte{fill}, size)
		for i := 0; i < copies; i++ {
			name := fmt.Sprintf("%s_%d.bin", prefix, i)
			p := filepath.Join(root, "files", name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			tree.AddChild(dir, name, 0, 100, int64(size), int64(size))
		}
	}

	// Large >32KB duplicates (goes through parallel Stage 2 + Stage 3)
	addDupGroup("large_a", 40*1024, 3, 'A') // waste = 80KB
	addDupGroup("large_b", 36*1024, 2, 'B') // waste = 36KB
	// Small <=16KB duplicates (hits Stage 2 full-file hash fast-path, skips Stage 3)
	addDupGroup("small_c", 4*1024, 3, 'C') // waste = 8KB
	addDupGroup("small_d", 2*1024, 2, 'D') // waste = 2KB
	tree.Finalize()

	// Request top 2 groups -> branch-and-bound prunes small buckets
	top2, err := FindDuplicateFiles(context.Background(), tree, 1024, 2)
	if err != nil {
		t.Fatalf("FindDuplicateFiles(maxGroups=2): %v", err)
	}
	if len(top2) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(top2))
	}
	if top2[0].WastedBytes != 80*1024 || top2[1].WastedBytes != 36*1024 {
		t.Fatalf("unexpected top2 wasted bytes: [%d, %d]", top2[0].WastedBytes, top2[1].WastedBytes)
	}

	// Request all 4 groups -> verifies <=16KB fast-path produces exact 64-char SHA-256 hashes
	all4, err := FindDuplicateFiles(context.Background(), tree, 1024, 10)
	if err != nil {
		t.Fatalf("FindDuplicateFiles(maxGroups=10): %v", err)
	}
	if len(all4) != 4 {
		t.Fatalf("expected 4 groups, got %d", len(all4))
	}
	for i, g := range all4 {
		if len(g.Hash) != 64 {
			t.Fatalf("group[%d] invalid sha256 hex %q", i, g.Hash)
		}
	}
	if all4[2].WastedBytes != 8*1024 || all4[3].WastedBytes != 2*1024 {
		t.Fatalf("unexpected small fast-path groups: %+v", all4[2:])
	}

	// Verify DeleteTargetsBatch removes multiple files in one call and rejects protected path
	p1 := filepath.Join(root, "files", "small_d_0.bin")
	p2 := filepath.Join(root, "files", "small_d_1.bin")
	errs := DeleteTargetsBatch(context.Background(), ScanTarget{Kind: TargetFolder, Path: root}, []string{p1, p2}, true)
	if len(errs) != 2 || errs[0] != nil || errs[1] != nil {
		t.Fatalf("DeleteTargetsBatch permanent failed: %v", errs)
	}
	if _, err := os.Stat(p1); !os.IsNotExist(err) {
		t.Fatalf("expected %s deleted", p1)
	}
	if _, err := os.Stat(p2); !os.IsNotExist(err) {
		t.Fatalf("expected %s deleted", p2)
	}
}

func TestVerifyDuplicateFileNodeRejectsRescanIndexMismatch(t *testing.T) {
	t.Parallel()
	target := ScanTarget{ID: "folder:same_target", Kind: TargetFolder, Path: `D:\workspace`}

	tree1 := NewScanTree(target, EngineWalk, 16)
	idxDupA1 := tree1.AddChild(0, "dup_a.bin", 0, 1700000100, 4096, 4096)
	_ = tree1.AddChild(0, "dup_b.bin", 0, 1700000100, 4096, 4096)
	_ = tree1.AddChild(0, "precious.db", 0, 1700000200, 8192, 8192)
	tree1.Finalize()

	tree2 := NewScanTree(target, EngineWalk, 16)
	_ = tree2.AddChild(0, "precious.db", 0, 1700000200, 8192, 8192)
	_ = tree2.AddChild(0, "dup_b.bin", 0, 1700000100, 4096, 4096)
	_ = tree2.AddChild(0, "dup_a.bin", 0, 1700000100, 4096, 4096)
	tree2.Finalize()

	if tree1.ScanGen == 0 || tree2.ScanGen == 0 || tree1.ScanGen == tree2.ScanGen {
		t.Fatalf("expected distinct monotonic ScanGen across scans, got tree1=%d tree2=%d", tree1.ScanGen, tree2.ScanGen)
	}
	if tree1.Revision != tree2.Revision {
		t.Fatalf("fixture requires identical local Revision, got %d vs %d", tree1.Revision, tree2.Revision)
	}

	entry := makeDuplicateFile(tree1, idxDupA1, tree1.FullPath(idxDupA1))
	if !VerifyDuplicateFileNode(tree1, entry) {
		t.Fatalf("expected duplicate entry valid on original tree: %+v", entry)
	}
	if VerifyDuplicateFileNode(tree2, entry) {
		t.Fatalf("expected duplicate entry rejected on rescanned tree with reordered indices (node %d is %q)", entry.NodeIdx, tree2.FullPath(entry.NodeIdx))
	}

	// 同路径同下标但文件大小/修改时间/文件身份变化也必须拒绝
	tree3 := NewScanTree(target, EngineWalk, 16)
	idxSame := tree3.AddChild(0, "dup_a.bin", 0, 1700000999, 4096, 4096)
	tree3.Finalize()
	if idxSame != idxDupA1 || VerifyDuplicateFileNode(tree3, entry) {
		t.Fatal("expected ModTime change at same index/path to be rejected")
	}

	tree4 := NewScanTree(target, EngineWalk, 16)
	idxID1 := tree4.AddChild(0, "dup_a.bin", 0, 1700000100, 4096, 4096)
	idxID2 := tree4.AddChild(0, "dup_a_link.bin", FlagHardlink, 1700000100, 4096, 0)
	tree4.RegisterFileLinks([]uint32{idxID1, idxID2}, FileIdentity{Device: 1, File: 1001})
	tree4.Finalize()
	entryWithID := makeDuplicateFile(tree4, idxID1, tree4.FullPath(idxID1))
	if !VerifyDuplicateFileNode(tree4, entryWithID) {
		t.Fatal("expected matching FileIdentity entry to verify")
	}

	tree5 := NewScanTree(target, EngineWalk, 16)
	idxOther1 := tree5.AddChild(0, "dup_a.bin", 0, 1700000100, 4096, 4096)
	idxOther2 := tree5.AddChild(0, "dup_a_link.bin", FlagHardlink, 1700000100, 4096, 0)
	tree5.RegisterFileLinks([]uint32{idxOther1, idxOther2}, FileIdentity{Device: 1, File: 2002})
	tree5.Finalize()
	if VerifyDuplicateFileNode(tree5, entryWithID) {
		t.Fatal("expected mismatched FileIdentity (MFT/Inode) at same path/size/mtime to be rejected")
	}
}
