//go:build windows

package disklens

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiskFixVHDXPlanKeepsLiteralPath(t *testing.T) {
	p := `D:\$(1+2)\it's data\ext4.vhdx`
	plan := BuildVHDXCompactPlan(&VHDXSummary{VHDXPath: p})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	script := "function wsl {}\nfunction Get-Command {}\nfunction diskpart { $input | Out-String }\n" + plan.FullPowerShell
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		t.Fatalf("evaluate isolated compact plan: %v: %s", err, out)
	}
	if !strings.Contains(string(out), `select vdisk file="`+p+`"`) {
		t.Fatalf("compact plan interpreted literal path: %s", out)
	}
}

func diskFixLinkedTree() (*ScanTree, uint32, uint32, uint32) {
	tr := NewScanTree(ScanTarget{Kind: TargetDrive, Path: `C:\`}, EngineMFT, 32)
	d := tr.AddChild(0, "data", FlagDir, 0, 0, 0)
	a := tr.AddChild(d, "a", 0, 0, 4096, 4096)
	b := tr.AddChild(d, "b", FlagHardlink, 0, 4096, 0)
	tr.RegisterHardlinkGroup([]uint32{a, b})
	tr.Finalize()
	return tr, d, a, b
}
func TestDiskFixSubtreeRefreshRetainsHardlinks(t *testing.T) {
	tr, d, _, _ := diskFixLinkedTree()
	sub, _, _, _ := diskFixLinkedTree()
	part := extractSubtree(sub, 1, ScanTarget{Kind: TargetFolder, Path: `C:\data`})
	// Provide a fully correct independently scanned subtree.
	part.RegisterHardlinkGroup([]uint32{1, 2})
	// extractSubtree iteration can reverse IDs; locate the actual primary before deleting.
	tr.ReplaceSubtree(d, part)
	var primary uint32
	for ch := tr.Nodes[d].FirstChild; ch != 0; ch = tr.Nodes[ch].NextSibling {
		if tr.Nodes[ch].AllocSize > 0 {
			primary = ch
		}
	}
	tr.MarkDeleted(primary)
	if tr.Nodes[0].AllocSize != 4096 {
		t.Errorf("refresh discarded group metadata, deleting one surviving link reports alloc=%d", tr.Nodes[0].AllocSize)
	}
}
func TestDiskFixRootRefreshDropsObsoleteGroups(t *testing.T) {
	tr := NewScanTree(ScanTarget{Kind: TargetDrive, Path: `C:\`}, EngineMFT, 32)
	a := tr.AddChild(0, "old_a", 0, 0, 100, 100)
	b := tr.AddChild(0, "old_b", FlagHardlink, 0, 100, 0)
	tr.RegisterHardlinkGroup([]uint32{a, b})
	tr.Finalize()
	sub := NewScanTree(tr.Target, EngineWalk, 32)
	x := sub.AddChild(0, "unrelated_a", 0, 0, 100, 100)
	sub.AddChild(0, "unrelated_b", 0, 0, 10, 10)
	sub.Finalize()
	tr.ReplaceSubtree(0, sub)
	tr.MarkDeleted(x)
	if tr.Nodes[0].AllocSize != 10 {
		t.Errorf("stale group transferred space to unrelated file: alloc=%d want10", tr.Nodes[0].AllocSize)
	}
}
func TestDiskFixMFTExtractRetainsHardlinks(t *testing.T) {
	tr, d, _, _ := diskFixLinkedTree()
	sub := extractSubtree(tr, d, ScanTarget{Kind: TargetFolder, Path: `C:\data`})
	if len(sub.HardlinkGroups) != 2 {
		t.Errorf("MFT subdirectory scan drops hardlink metadata: group entries=%d", len(sub.HardlinkGroups))
	}
}
func TestDiskFixAlignedExtentsDoNotIncludePadding(t *testing.T) {
	raw := bytes.Repeat([]byte{'X'}, 12288)
	copy(raw[:512], bytes.Repeat([]byte{'A'}, 512))
	copy(raw[8192:8704], bytes.Repeat([]byte{'B'}, 512))
	p := filepath.Join(t.TempDir(), "extents.bin")
	os.WriteFile(p, raw, 0600)
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := readExtentsBytesAligned(windows.Handle(f.Fd()), []mftExtent{{diskOffset: 0, length: 512}, {diskOffset: 8192, length: 512}}, 1024, 512)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[512:], bytes.Repeat([]byte{'B'}, 512)) {
		t.Errorf("padding consumed as logical data: second extent starts %q, want B", got[512:520])
	}
}
func TestDiskFixWSLRootPreservesWhitespace(t *testing.T) {
	tr := NewScanTree(ScanTarget{Kind: TargetWSL, Path: "/home/u/data ", Distro: "Ubuntu"}, EngineWSLHelper, 16)
	ch := tr.AddChild(0, "report", 0, 0, 1, 1)
	if tr.FullPath(ch) != "/home/u/data /report" {
		t.Errorf("analysis tree rewrites source path to %q", tr.FullPath(ch))
	}
}
func TestDiskFixWSLExactUserTagDoesNotAliasOtherDirectory(t *testing.T) {
	rm := NewRuleManager("")
	rm.AddOrUpdateUserRule(UserRuleInput{OS: "wsl", Path: "/home/u/reports ", AppName: "Private tag", Safety: SafetySafe})
	ae := NewAttributionEngine(rm, nil, "wsl")
	got := ae.MatchSinglePath("/home/u/reports", true, 0)
	if got != nil && got.Source == "user" {
		t.Errorf("tag for trailing-space path aliases different directory: %+v", got)
	}
}

func TestDiskFixCrossDirectoryHardlinkRefresh(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(root, n), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pa, pb := filepath.Join(root, "a", "data"), filepath.Join(root, "b", "data")
	if err := os.WriteFile(pa, bytes.Repeat([]byte{1}, 65536), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(pa, pb); err != nil {
		t.Fatal(err)
	}
	tree, err := ScanWindowsWalk(context.Background(), TargetForFolder(root), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	refresh := func(dir string) {
		t.Helper()
		idx, ok := tree.FindNodeByPath(dir)
		if !ok {
			t.Fatal("missing parent")
		}
		sub, err := ScanSubfolderWithOptions(context.Background(), tree.Target, dir, ScanOptions{KnownHardlinks: tree.KnownHardlinks()})
		if err != nil {
			t.Fatal(err)
		}
		tree.ReplaceSubtree(idx, sub)
	}
	refresh(filepath.Dir(pa))
	refresh(filepath.Dir(pb))
	if tree.Nodes[0].AllocSize != 65536 {
		t.Fatalf("refresh double-counts cross-directory hardlinks: %d", tree.Nodes[0].AllocSize)
	}
	if err := os.WriteFile(pa, bytes.Repeat([]byte{2}, 8192), 0600); err != nil {
		t.Fatal(err)
	}
	refresh(filepath.Dir(pa))
	if tree.Nodes[0].AllocSize != 8192 || tree.Nodes[0].LogicalSize != 16384 {
		t.Fatalf("updated hardlink size not propagated: %+v", tree.Nodes[0])
	}
	if err := os.Remove(pa); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pa, bytes.Repeat([]byte{3}, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	refresh(filepath.Dir(pa))
	if tree.Nodes[0].AllocSize != 12288 {
		t.Fatalf("different replacement file incorrectly joined to old inode: %d", tree.Nodes[0].AllocSize)
	}
}
func TestDiskFixWireUsesWireIDsForHardlinks(t *testing.T) {
	var out bytes.Buffer
	w, _ := NewWireWriter(&out)
	node := func(id uint32, name string, flags uint16, alloc uint64) {
		p := binary.LittleEndian.AppendUint32(nil, 1)
		p = binary.LittleEndian.AppendUint32(p, id)
		p = binary.LittleEndian.AppendUint32(p, 0)
		p = binary.LittleEndian.AppendUint16(p, flags)
		p = binary.LittleEndian.AppendUint64(p, 1)
		p = binary.LittleEndian.AppendUint64(p, 64)
		p = binary.LittleEndian.AppendUint64(p, alloc)
		p = binary.LittleEndian.AppendUint16(p, uint16(len(name)))
		p = append(p, name...)
		if err := w.writeFrame(wireFrameNode, p); err != nil {
			t.Fatal(err)
		}
	}
	node(42, "a", 0, 64)
	node(7, "b", FlagHardlink, 0)
	p := binary.LittleEndian.AppendUint64(nil, 1)
	p = binary.LittleEndian.AppendUint64(p, 99)
	p = binary.LittleEndian.AppendUint32(p, 2)
	p = binary.LittleEndian.AppendUint32(p, 42)
	p = binary.LittleEndian.AppendUint32(p, 7)
	w.writeFrame(wireFrameFileLinks, p)
	w.WriteVolumeUsage(1000, 200, 700, 0)
	w.WriteDone(1)
	tree, _, _, err := ReadWireStream(&out, ScanTarget{Kind: TargetWSL, Path: "/"}, EngineWSLHelper, nil)
	if err != nil {
		t.Fatal(err)
	}
	tree.Finalize()
	tree.MarkDeleted(1)
	if tree.Nodes[0].AllocSize != 64 || tree.Target.UsedBytes != 200 || tree.Target.FreeBytes != 700 {
		t.Fatalf("wire identity or volume usage lost: alloc=%d target=%+v", tree.Nodes[0].AllocSize, tree.Target)
	}
}
func TestDiskFixExactLinuxRuleCharacters(t *testing.T) {
	for _, suffix := range []string{"name ", `name\part`, "name*"} {
		t.Run(suffix, func(t *testing.T) {
			rm := NewRuleManager("")
			p := "/home/u/disk_fix/" + suffix
			rm.AddOrUpdateUserRule(UserRuleInput{OS: "wsl", Path: p, AppName: "Exact", Safety: SafetySafe})
			ae := NewAttributionEngine(rm, nil, "wsl")
			if got := ae.MatchSinglePath(p, true, 0); got == nil || got.Source != "user" {
				t.Fatalf("literal path did not match: %q", p)
			}
			for _, other := range []string{"/home/u/disk_fix/name", "/home/u/disk_fix/name/part", "/home/u/disk_fix/name_backup"} {
				if got := ae.MatchSinglePath(other, true, 0); got != nil && got.Source == "user" {
					t.Fatalf("literal rule leaked to %q", other)
				}
			}
			if unc := WSLPathToUNC("Ubuntu", p); unc != "" {
				t.Fatalf("unsafe Windows alias for Linux filename: %s", unc)
			}
		})
	}
}
func TestDiskFixCapacitySeparatesUsedAndAvailable(t *testing.T) {
	total, used, avail, ok := parseWSLCapacity([]byte("Filesystem 1B-blocks Used Available Use% Mounted\n/dev/sda 1000 200 700 20% /\n"))
	if !ok || total != 1000 || used != 200 || avail != 700 {
		t.Fatalf("unexpected df parsing: %d %d %d %v", total, used, avail, ok)
	}
	tr := NewScanTree(ScanTarget{Kind: TargetWSL, Path: "/home/u/project", TotalBytes: total, UsedBytes: used, FreeBytes: avail, VHDXPhysical: 300}, EngineWSLHelper, 16)
	tr.VHDX = &VHDXSummary{}
	tr.AddChild(0, "data", 0, 0, 10, 10)
	tr.Finalize()
	if tr.VHDX.ReclaimableBytes != 100 || tr.VHDX.LogicalUsedBytes != 200 {
		t.Fatalf("reserved blocks counted as used: %+v", tr.VHDX)
	}
	tr.Target.UsedBytes, tr.Target.FreeBytes = 100, 800
	tr.RefreshVHDXSummary()
	if tr.VHDX.ReclaimableBytes != 200 {
		t.Fatalf("stale reclaim: %+v", tr.VHDX)
	}
}
func TestDiskFixFinalizeParallelHierarchy(t *testing.T) {
	tr := NewScanTree(ScanTarget{Kind: TargetDrive, Path: `C:\`}, EngineWalk, 40000)
	for d := 0; d < 512; d++ {
		parent := tr.AddChild(0, fmt.Sprintf("d%d", d), FlagDir, 0, 0, 0)
		for f := 0; f < 64; f++ {
			tr.AddChild(parent, fmt.Sprintf("f%d", f), 0, 1, int64(f+1), int64(f+1))
		}
	}
	tr.Finalize()
	if tr.Nodes[0].FileCount != 512*64 || tr.Nodes[0].AllocSize != 512*64*65/2 {
		t.Fatalf("bad parallel aggregate: %+v", tr.Nodes[0])
	}
}

func TestDiskFixLiteralRulesExportImport(t *testing.T) {
	rm := NewRuleManager("")
	literal := `/home/u/name*`
	if err := rm.AddOrUpdateUserRule(UserRuleInput{OS: "wsl", Path: literal, AppName: "Exact", Safety: SafetySafe}); err != nil {
		t.Fatal(err)
	}
	raw, err := rm.ExportUserRulesJSON()
	if err != nil {
		t.Fatal(err)
	}
	imported := NewRuleManager("")
	if _, _, err := imported.ImportRulesJSON(raw); err != nil {
		t.Fatal(err)
	}
	ae := NewAttributionEngine(imported, nil, "wsl")
	if ae.MatchSinglePath(literal, true, 0) == nil {
		t.Fatal("export lost literal match")
	}
	if a := ae.MatchSinglePath("/home/u/name_other", true, 0); a != nil && a.Source == "online" {
		t.Fatal("import expanded literal wildcard")
	}
}
func TestDiskFixMFTAndWalkShareFileIdentity(t *testing.T) {
	if os.Getenv("RUN_DISK_FIX_MFT") != "1" {
		t.Skip("set RUN_DISK_FIX_MFT=1 for read-only MFT verification")
	}
	if !IsProcessElevated() {
		t.Skip("MFT verification requires elevation; no UAC is launched")
	}
	root := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pa, pb := filepath.Join(root, "a", "file"), filepath.Join(root, "b", "file")
	if err := os.WriteFile(pa, bytes.Repeat([]byte{1}, 65536), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(pa, pb); err != nil {
		t.Fatal(err)
	}
	target := TargetForFolder(root)
	if !target.SupportsMFT {
		t.Skip("fixture volume is not NTFS")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	mft, err := ScanNTFSMFT(ctx, target, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	walk, err := ScanWindowsWalk(ctx, target, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mi, mok := mft.FindNodeByPath(pa)
	wi, wok := walk.FindNodeByPath(pa)
	if !mok || !wok {
		t.Fatal("fixture missing from scan")
	}
	mg, wg := mft.HardlinkGroups[mi], walk.HardlinkGroups[wi]
	if len(mg) != 2 || len(wg) != 2 {
		t.Fatal("hardlink group missing")
	}
	if mft.HardlinkKeys[mg[0]] != walk.HardlinkKeys[wg[0]] {
		t.Fatalf("MFT/Win32 identity mismatch: mft=%+v walk=%+v", mft.HardlinkKeys[mg[0]], walk.HardlinkKeys[wg[0]])
	}
	sub, err := ScanSubfolderWithOptions(ctx, target, filepath.Dir(pa), ScanOptions{KnownHardlinks: mft.KnownHardlinks()})
	if err != nil {
		t.Fatal(err)
	}
	parent, _ := mft.FindNodeByPath(filepath.Dir(pa))
	mft.ReplaceSubtree(parent, sub)
	if mft.Nodes[0].AllocSize != 65536 {
		t.Fatalf("MFT + local refresh double counted: %d", mft.Nodes[0].AllocSize)
	}
	t.Logf("fixture MFT scan completed in %d ms", mft.ElapsedMs)
}
