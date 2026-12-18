package compare

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFilterAndAlignmentOverrides(t *testing.T) {
	t.Parallel()
	cf := CompileFilter(FilterConfig{
		NameFilter: "*.go;*.ts;-*_test.go;-node_modules\\;-.git\\",
		AlignmentOverride: []AlignmentOverride{
			{Pattern: "*.bak", Replacement: "*.txt", Enabled: true},
			{Pattern: `^v1_(.*)$`, Replacement: "v2_$1", Regex: true, Enabled: true},
		},
	})
	if !cf.MatchFile("src/main.go", 100, time.Now(), false, false) {
		t.Fatalf("expected src/main.go to match")
	}
	if cf.MatchFile("src/main_test.go", 100, time.Now(), false, false) {
		t.Fatalf("expected *_test.go to be excluded")
	}
	if cf.MatchDir("node_modules", false, false) {
		t.Fatalf("expected node_modules dir to be excluded")
	}
	if got := cf.AlignKey("notes/readme.bak", true); got != "notes/readme.txt" {
		t.Fatalf("wildcard alignment override failed: got %q", got)
	}
	if got := cf.AlignKey("cfg/v1_app.yaml", true); got != "cfg/v2_app.yaml" {
		t.Fatalf("regex alignment override failed: got %q", got)
	}
}

func TestFolderCompareSyncMergeAndArchiveSnapshot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()
	leftDir := filepath.Join(tmp, "left")
	rightDir := filepath.Join(tmp, "right")
	baseDir := filepath.Join(tmp, "base")
	outDir := filepath.Join(tmp, "out")
	for _, d := range []string{leftDir, rightDir, baseDir, outDir} {
		_ = os.MkdirAll(filepath.Join(d, "sub"), 0o755)
	}

	tOld := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tNew := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

	writeWithTime := func(p, content string, mt time.Time) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		_ = os.Chtimes(p, mt, mt)
	}

	writeWithTime(filepath.Join(baseDir, "same.txt"), "hello\n", tOld)
	writeWithTime(filepath.Join(leftDir, "same.txt"), "hello\n", tOld)
	writeWithTime(filepath.Join(rightDir, "same.txt"), "hello\n", tOld)

	writeWithTime(filepath.Join(baseDir, "mod.txt"), "line1\nline2\nline3\n", tOld)
	writeWithTime(filepath.Join(leftDir, "mod.txt"), "line1-left\nline2\nline3\n", tNew)
	writeWithTime(filepath.Join(rightDir, "mod.txt"), "line1\nline2\nline3-right\n", tOld)

	writeWithTime(filepath.Join(leftDir, "sub", "only_left.go"), "package sub\n", tNew)
	writeWithTime(filepath.Join(rightDir, "sub", "only_right.go"), "package right\n", tOld)

	lv := NewLocalVFS(leftDir)
	rv := NewLocalVFS(rightDir)
	bv := NewLocalVFS(baseDir)
	ov := NewLocalVFS(outDir)

	// 1. Folder Compare with binary content check.
	crit := DefaultFolderCriteria()
	crit.ContentMode = ContentBinary
	res, err := CompareFolders(ctx, lv, rv, crit, FilterConfig{})
	if err != nil {
		t.Fatalf("CompareFolders: %v", err)
	}
	if res.Stats.SameFiles != 1 || res.Stats.LeftOnlyFiles != 1 || res.Stats.RightOnlyFiles != 1 || res.Stats.DiffFiles != 1 {
		t.Fatalf("unexpected folder stats: %+v", res.Stats)
	}

	// 2. Folder Snapshot save + load + compare against local folder.
	snapPath := filepath.Join(tmp, "left.adsnap.json.gz")
	snap, err := CreateFolderSnapshot(ctx, lv, snapPath, SnapshotOptions{ComputeCRC32: true})
	if err != nil || len(snap.Entries) == 0 {
		t.Fatalf("CreateFolderSnapshot: err=%v count=%d", err, len(snap.Entries))
	}
	sv, err := OpenSnapshotVFS(snapPath)
	if err != nil {
		t.Fatalf("OpenSnapshotVFS: %v", err)
	}
	defer sv.Close()
	snapCmp, err := CompareFolders(ctx, lv, sv, DefaultFolderCriteria(), FilterConfig{})
	if err != nil {
		t.Fatalf("compare with snapshot: %v", err)
	}
	if snapCmp.Stats.DiffFiles != 0 || snapCmp.Stats.LeftOnlyFiles != 0 || snapCmp.Stats.RightOnlyFiles != 0 {
		t.Fatalf("expected identical snapshot compare, got %+v", snapCmp.Stats)
	}

	// 3. ZIP Archive VFS read + write mutation.
	zipPath := filepath.Join(tmp, "bundle.zip")
	if err := createTestZip(zipPath, map[string]string{"same.txt": "hello\n", "a/b.txt": "zipdata\n"}); err != nil {
		t.Fatalf("createTestZip: %v", err)
	}
	av, err := OpenArchiveVFS(zipPath)
	if err != nil {
		t.Fatalf("OpenArchiveVFS: %v", err)
	}
	defer av.Close()
	if err := av.Write(ctx, "added.txt", strings.NewReader("new entry"), 0o644, tNew); err != nil {
		t.Fatalf("ArchiveVFS.Write: %v", err)
	}
	gotAdded, err := av.ReadAll(ctx, "added.txt", 0)
	if err != nil || string(gotAdded) != "new entry" {
		t.Fatalf("ArchiveVFS readback failed: %q err=%v", string(gotAdded), err)
	}

	// 4. 3-Way Folder Merge (auto-merges non-overlapping text edits into outDir).
	mPlan, err := AnalyzeFolderMerge(ctx, lv, bv, rv, DefaultFolderCriteria(), FilterConfig{})
	if err != nil {
		t.Fatalf("AnalyzeFolderMerge: %v", err)
	}
	execMerge := ExecuteFolderMerge(ctx, mPlan.Entries, lv, bv, rv, ov, nil)
	if execMerge.AutoMergedText != 1 || len(execMerge.Errors) > 0 {
		t.Fatalf("unexpected 3-way folder merge result: %+v", execMerge)
	}
	mergedBytes, err := os.ReadFile(filepath.Join(outDir, "mod.txt"))
	if err != nil || !strings.Contains(string(mergedBytes), "line1-left") || !strings.Contains(string(mergedBytes), "line3-right") {
		t.Fatalf("unexpected auto-merged content: %q err=%v", string(mergedBytes), err)
	}

	// 5. Folder Sync Mirror Left -> Right.
	syncCfg := DefaultSyncConfig(SyncMirrorRight)
	syncCfg.UseRecycleBin = false
	plan := BuildSyncPlan(res, syncCfg)
	if plan.Summary.CopyToRightFiles != 2 || plan.Summary.DeleteRightFiles != 1 {
		t.Fatalf("unexpected mirror sync summary: %+v", plan.Summary)
	}
	syncExec := ExecuteSyncPlan(ctx, plan, lv, rv, syncCfg, nil)
	if len(syncExec.Errors) > 0 || syncExec.CopiedToRight != 2 || syncExec.DeletedRight != 1 {
		t.Fatalf("unexpected mirror sync exec: %+v", syncExec)
	}
}

func TestTextDiffRulesAlignPatchAnd3WayMerge(t *testing.T) {
	t.Parallel()
	left := "alpha\n// left comment\nfoo = 1\nbeta\n"
	right := "alpha\n// right comment\nfoo = 2\nbeta\n"

	rules := DefaultTextRuleConfig()
	rules.IgnoreComments = true
	diff := DiffTextForFile("main.go", left, right, rules)
	if diff.Stats.UnimportantDiffs != 1 || diff.Stats.ImportantDiffs != 1 {
		t.Fatalf("expected 1 unimportant comment diff + 1 important diff, got %+v", diff.Stats)
	}

	// Copy hunk left -> right makes them match on important diff.
	if len(diff.Hunks) == 0 {
		t.Fatalf("expected non-empty hunks")
	}
	copied := CopyHunkLeftToRight(left, right, diff.Hunks[0])
	if !strings.Contains(copied, "foo = 1") {
		t.Fatalf("CopyHunkLeftToRight did not apply hunk: %q", copied)
	}

	// Unified patch roundtrip.
	patch := GenerateUnifiedPatch("a/main.go", "b/main.go", left, right, 1)
	parsed := ParseUnifiedPatch(patch)
	if len(parsed) != 1 || parsed[0].Added == 0 || parsed[0].Deleted == 0 {
		t.Fatalf("ParseUnifiedPatch failed: %+v", parsed)
	}

	// Manual alignment (F6).
	aligned := DiffText("a\nx\nb\n", "a\ny\nz\nb\n", DefaultTextRuleConfig(), ManualAlignment{LeftLine: 1, RightLine: 2})
	foundPin := false
	for _, r := range aligned.Rows {
		if r.LeftLineNum == 2 && r.RightLineNum == 3 {
			foundPin = true
		}
	}
	if !foundPin {
		t.Fatalf("expected manual F6 alignment of L2 <-> R3")
	}

	// 3-Way Text Merge with conflict + resolution.
	base := "header\nval=0\nfooter\n"
	mLeft := "header\nval=1\nfooter\nleft_tail\n"
	mRight := "header\nval=2\nfooter\n"
	merged := MergeText3Way(mLeft, base, mRight, DefaultTextRuleConfig())
	if merged.ConflictCount != 1 || merged.LeftChanges != 1 {
		t.Fatalf("unexpected 3-way text merge counts: conflict=%d left=%d", merged.ConflictCount, merged.LeftChanges)
	}
	for _, ch := range merged.Chunks {
		if ch.Kind == MergeChunkConflict {
			merged.ResolveChunk(ch.Index, ChoiceRight, "")
		}
	}
	out := merged.BuildOutput()
	if !strings.Contains(out, "val=2") || !strings.Contains(out, "left_tail") {
		t.Fatalf("unexpected resolved 3-way merge output: %q", out)
	}

	// Parse Git conflict markers.
	gitConf := "top\n<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> branch\nbottom\n"
	gl, _, gr, hasConf := ParseGitConflictFile(gitConf)
	if !hasConf || !strings.Contains(gl, "ours") || !strings.Contains(gr, "theirs") {
		t.Fatalf("ParseGitConflictFile failed: has=%v l=%q r=%q", hasConf, gl, gr)
	}
}

func TestTableHexPictureAudioRegistryAndScript(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Table Compare with Key Column alignment + numeric tolerance.
	csvL := "ID,Name,Score,Note\n2,Bob,99.001,a\n1,Alice,80.0,b\n"
	csvR := "ID,Name,Score,Note\n1,Alice,80.0005,c\n2,Bob,95.0,a\n3,Carol,77.0,d\n"
	tRules := DefaultTableRuleConfig()
	tRules.NumericTolerance = 0.01
	tRules.Columns = []ColumnRule{
		{Index: 0, Role: ColKey},
		{Index: 1, Role: ColStandard},
		{Index: 2, Role: ColStandard, Numeric: true, NumericTolerance: 0.01},
		{Index: 3, Role: ColUnimportant},
	}
	dsL, err := LoadTableDataset("left.csv", []byte(csvL), tRules, "")
	if err != nil {
		t.Fatalf("LoadTableDataset left: %v", err)
	}
	dsR, err := LoadTableDataset("right.csv", []byte(csvR), tRules, "")
	if err != nil {
		t.Fatalf("LoadTableDataset right: %v", err)
	}
	tRes := CompareTables(dsL, dsR, tRules)
	if tRes.Stats.UnimportantRows != 1 || tRes.Stats.DiffRows != 1 || tRes.Stats.RightOnlyRows != 1 {
		t.Fatalf("unexpected table compare stats: %+v", tRes.Stats)
	}

	// 2. Hex Compare Resync + Data Inspector + Search.
	hL := []byte("HEADER_0123456789_TAIL_ABCDEF")
	hR := []byte("HEADER_XX_0123456789_TAIL_ABCDEF")
	hCfg := DefaultHexRuleConfig()
	hCfg.AlignMode = HexAlignResync
	hRes := CompareHex(hL, hR, hCfg)
	if hRes.Stats.RightOnlyBytes != 3 || hRes.Stats.SameBytes != int64(len(hL)) {
		t.Fatalf("expected resync to align 3 inserted bytes cleanly, got %+v", hRes.Stats)
	}
	if off := FindHexBytes(hL, "TAIL", false, 0); off != 18 {
		t.Fatalf("FindHexBytes ASCII expected 18, got %d", off)
	}
	ins := InspectBytesAt([]byte{0x01, 0x02, 0x00, 0x00}, 0)
	if ins.Uint16LE != 0x0201 || ins.Uint32LE != 0x00000201 {
		t.Fatalf("InspectBytesAt mismatch: %+v", ins)
	}

	// 3. Picture Compare across Tolerance / Mismatch / Blend / Swipe + PNG export.
	imgL := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	imgR := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			imgL.SetNRGBA(x, y, color.NRGBA{100, 120, 140, 255})
			imgR.SetNRGBA(x, y, color.NRGBA{100, 120, 140, 255})
		}
	}
	imgR.SetNRGBA(2, 2, color.NRGBA{250, 10, 10, 255})
	imgR.SetNRGBA(3, 3, color.NRGBA{103, 120, 140, 255}) // within tolerance 5
	pCfg := DefaultPictureRuleConfig()
	pCfg.Tolerance = 5
	pRes := ComparePictures(imgL, imgR, "png", "png", pCfg)
	if pRes.Stats.DiffPixels != 1 || pRes.Stats.WithinTolerance != 1 {
		t.Fatalf("unexpected picture stats: %+v", pRes.Stats)
	}
	pngBytes, err := EncodeDiffPNG(pRes.DiffImg)
	if err != nil || len(pngBytes) < 32 {
		t.Fatalf("EncodeDiffPNG failed: err=%v len=%d", err, len(pngBytes))
	}
	if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
		t.Fatalf("exported diff PNG invalid: %v", err)
	}

	// 4. MP3 ID3v2.3 Write + Parse + Compare.
	rawAudio := WriteMP3ID3v23([]byte{0xFF, 0xFB, 0x90, 0x00, 1, 2, 3, 4}, AudioMeta{
		Title:  "Track A",
		Artist: "AgentDeck",
		Album:  "Studio",
		Year:   "2026",
	})
	parsedAudio := ParseAudioMetaBytes("song.mp3", rawAudio)
	if parsedAudio.Title != "Track A" || parsedAudio.Artist != "AgentDeck" || parsedAudio.BitrateKbps != 128 {
		t.Fatalf("ParseAudioMetaBytes mismatch: %+v", parsedAudio)
	}

	// 5. Registry .reg 5.00 Parse + Compare + Export Diff .reg.
	regL := "Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\Demo]\r\n\"Theme\"=\"Dark\"\r\n\"Scale\"=dword:00000064\r\n"
	regR := "Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\Demo]\r\n\"Theme\"=\"Light\"\r\n\"Scale\"=dword:00000064\r\n\"Extra\"=\"Yes\"\r\n"
	rRes := CompareRegistry(ParseRegFileBytes("left.reg", []byte(regL)), ParseRegFileBytes("right.reg", []byte(regR)))
	if rRes.DiffCount != 1 || rRes.RightOnly != 1 || rRes.SameCount != 1 {
		t.Fatalf("CompareRegistry mismatch: %+v", rRes)
	}
	regPatch := ExportRegistryDiffReg(rRes, true)
	if !strings.Contains(regPatch, `"Theme"="Light"`) || !strings.Contains(regPatch, `"Extra"="Yes"`) {
		t.Fatalf("ExportRegistryDiffReg missing changes: %q", regPatch)
	}

	// 6. BC Script Engine end-to-end (load + folder-report HTML + quick compare).
	tmp := t.TempDir()
	d1 := filepath.Join(tmp, "d1")
	d2 := filepath.Join(tmp, "d2")
	_ = os.MkdirAll(d1, 0o755)
	_ = os.MkdirAll(d2, 0o755)
	_ = os.WriteFile(filepath.Join(d1, "a.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(d2, "a.txt"), []byte("world"), 0o644)
	repPath := filepath.Join(tmp, "report.html")
	script := `
criteria binary
load "%1" "%2"
folder-report layout:side-by-side options:display-mismatches output-to:"%3" output-options:html-color
`
	sRes := RunScript(ctx, script, []string{d1, d2, repPath}, VFSOpenOptions{}, nil)
	if sRes.ExitCode != 0 || len(sRes.Reports) != 1 {
		t.Fatalf("RunScript failed: %+v", sRes)
	}
	repRaw, err := os.ReadFile(repPath)
	if err != nil || !strings.Contains(string(repRaw), "a.txt") {
		t.Fatalf("script HTML report missing expected file: err=%v", err)
	}
	qc := QuickCompare(ctx, filepath.Join(d1, "a.txt"), filepath.Join(d2, "a.txt"), ContentBinary, DefaultTextRuleConfig(), VFSOpenOptions{})
	if qc.ExitCode != QuickExitDiff {
		t.Fatalf("QuickCompare expected diff exit 1, got %+v", qc)
	}
}

func TestImportBCSessionsXML(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	xmlPath := filepath.Join(tmp, "BCSessions.xml")
	sample := `<?xml version="1.0" encoding="UTF-8"?>
<BCSessions Version="1" MinVersion="1">
  <TSessionFolder Value="Work">
    <Items>
      <TDirCompareSession Value="Frontend Sync">
        <Specs>
          <Left Value="D:\src\a"/>
          <Right Value="D:\src\b"/>
        </Specs>
        <Filters>
          <NameFilter Value="-node_modules\;-*.tmp"/>
        </Filters>
      </TDirCompareSession>
    </Items>
  </TSessionFolder>
</BCSessions>`
	if err := os.WriteFile(xmlPath, []byte(sample), 0o644); err != nil {
		t.Fatalf("write xml: %v", err)
	}
	imported, err := ImportBCSessionsXML(xmlPath)
	if err != nil || len(imported) != 1 {
		t.Fatalf("ImportBCSessionsXML failed: err=%v len=%d", err, len(imported))
	}
	if imported[0].Name != "Frontend Sync" || imported[0].Folder != "Work" || imported[0].Filter.NameFilter != "-node_modules\\;-*.tmp" {
		t.Fatalf("unexpected imported session: %+v", imported[0])
	}
}

func BenchmarkDiffText1000Lines(b *testing.B) {
	var lb, rb strings.Builder
	for i := 0; i < 1000; i++ {
		if i%40 == 0 {
			lb.WriteString("func changedLeft(x int) int { return x + 1 }\n")
			rb.WriteString("func changedRight(x int) int { return x + 2 }\n")
		} else {
			line := "func commonLine(a, b string) string { return a + b }\n"
			lb.WriteString(line)
			rb.WriteString(line)
		}
	}
	lt, rt := lb.String(), rb.String()
	rules := DefaultTextRuleConfig()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = DiffText(lt, rt, rules)
	}
}

func createTestZip(zipPath string, files map[string]string) error {
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			return err
		}
		if _, err := w.Write([]byte(content)); err != nil {
			_ = zw.Close()
			return err
		}
	}
	return zw.Close()
}

func TestCopyItemsToFolder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub", "keep.txt"), []byte("hello-export"), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := CopyItemsToFolder(ctx, NewLocalVFS(srcDir), []string{"sub/keep.txt"}, dstDir)
	if err != nil || n != 1 {
		t.Fatalf("CopyItemsToFolder n=%d err=%v", n, err)
	}
	got, err := os.ReadFile(filepath.Join(dstDir, "sub", "keep.txt"))
	if err != nil || string(got) != "hello-export" {
		t.Fatalf("expected exported file hello-export, got %q err=%v", string(got), err)
	}
}

func TestAutoAlignPictureOffset(t *testing.T) {
	t.Parallel()
	imgL := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	imgR := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	// Paint a distinct bright square shifted by (+3, +2) on left vs right
	for y := 10; y < 18; y++ {
		for x := 10; x < 18; x++ {
			imgL.SetNRGBA(x+3, y+2, color.NRGBA{R: 255, G: 120, B: 40, A: 255})
			imgR.SetNRGBA(x, y, color.NRGBA{R: 255, G: 120, B: 40, A: 255})
		}
	}
	dx, dy := AutoAlignPictureOffset(imgL, imgR, 6)
	if dx != 3 || dy != 2 {
		t.Fatalf("expected AutoAlignPictureOffset (3, 2), got (%d, %d)", dx, dy)
	}
}

func TestCopyTableRowAndHexRowHelpers(t *testing.T) {
	t.Parallel()
	dsL, err := LoadTableDataset("l.csv", []byte("ID,Price\n1,10\n2,20\n"), DefaultTableRuleConfig(), "")
	if err != nil {
		t.Fatal(err)
	}
	dsR, err := LoadTableDataset("r.csv", []byte("ID,Price\n1,15\n2,20\n"), DefaultTableRuleConfig(), "")
	if err != nil {
		t.Fatal(err)
	}
	res := CompareTables(dsL, dsR, DefaultTableRuleConfig())
	if res.Stats.DiffRows != 1 {
		t.Fatalf("expected 1 diff row, got %d", res.Stats.DiffRows)
	}
	for _, r := range res.Rows {
		if r.Status == StatusDiff {
			CopyTableRowToRight(&dsR, r)
		}
	}
	resAfter := CompareTables(dsL, dsR, DefaultTableRuleConfig())
	if resAfter.Stats.DiffRows != 0 {
		t.Fatalf("expected 0 diff rows after CopyTableRowToRight, got %d", resAfter.Stats.DiffRows)
	}

	// CopyTableRowToLeft check
	dsR.Rows[1][1] = "99"
	res2 := CompareTables(dsL, dsR, DefaultTableRuleConfig())
	for _, r := range res2.Rows {
		if r.Status == StatusDiff {
			CopyTableRowToLeft(&dsL, r)
		}
	}
	if CompareTables(dsL, dsR, DefaultTableRuleConfig()).Stats.DiffRows != 0 {
		t.Fatalf("expected 0 diff rows after CopyTableRowToLeft")
	}

	// Hex row copy Left <-> Right
	lb := []byte{0x10, 0x20, 0x30, 0x40}
	rb := []byte{0x10, 0xFF, 0x30, 0x40}
	hRes := CompareHex(lb, rb, DefaultHexRuleConfig())
	if hRes.Stats.DiffBytes != 1 || len(hRes.Rows) == 0 {
		t.Fatalf("expected 1 diff byte, got %+v", hRes.Stats)
	}
	rbSynced := CopyHexRowLeftToRight(lb, rb, hRes.Rows[0])
	if CompareHex(lb, rbSynced, DefaultHexRuleConfig()).Stats.DiffBytes != 0 {
		t.Fatalf("expected 0 diff bytes after CopyHexRowLeftToRight")
	}
	lbSynced := CopyHexRowRightToLeft(lb, rb, hRes.Rows[0])
	if CompareHex(lbSynced, rb, DefaultHexRuleConfig()).Stats.DiffBytes != 0 {
		t.Fatalf("expected 0 diff bytes after CopyHexRowRightToLeft")
	}
}

func TestCompareFoldersWithProgressReporting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	lDir, rDir := t.TempDir(), t.TempDir()
	_ = os.WriteFile(filepath.Join(lDir, "a.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(rDir, "a.txt"), []byte("world"), 0o644)
	_ = os.WriteFile(filepath.Join(lDir, "only_l.txt"), []byte("left"), 0o644)

	var stages []string
	crit := DefaultFolderCriteria()
	crit.ContentMode = ContentBinary
	res, err := CompareFoldersWithProgress(ctx, NewLocalVFS(lDir), NewLocalVFS(rDir), crit, FilterConfig{}, func(p FolderProgress) {
		stages = append(stages, p.Stage)
	})
	if err != nil {
		t.Fatalf("CompareFoldersWithProgress: %v", err)
	}
	if res.Stats.TotalFiles != 2 || res.Stats.LeftOnlyFiles != 1 {
		t.Fatalf("unexpected stats: %+v", res.Stats)
	}
	if len(stages) < 2 {
		t.Fatalf("expected progress callbacks, got %v", stages)
	}
}
