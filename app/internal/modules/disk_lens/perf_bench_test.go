package disklens

import (
	"fmt"
	"testing"
)

var (
	benchFlatRowsSink []FlatRow
	benchTopFilesSink []TopFileEntry
)

func buildBenchScanTree20K() *ScanTree {
	const totalNodes = 20_000
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineMFT, totalNodes)

	subdirs := make([]uint32, 0, 200)
	for d := 0; d < 20; d++ {
		top := tree.AddChild(0, fmt.Sprintf("workspace_%02d", d), FlagDir, 1733000000+int64(d), 0, 0)
		for s := 0; s < 10; s++ {
			sub := tree.AddChild(top, fmt.Sprintf("cache_bucket_%02d", s), FlagDir, 1733000100+int64(s), 0, 0)
			subdirs = append(subdirs, sub)
		}
	}

	for len(tree.Nodes) < totalNodes {
		i := len(tree.Nodes)
		parent := subdirs[i%len(subdirs)]
		alloc := int64(((i*7919)%8192 + 1) * 4096)
		tree.AddChild(parent, fmt.Sprintf("artifact_%05d.dat", i), 0, 1733001000+int64(i), alloc, alloc)
	}
	tree.Finalize()

	safeties := []SafetyLevel{SafetySafe, SafetyReauth, SafetyCaution, SafetySystem}
	for i, dirIdx := range subdirs {
		ai := int32(len(tree.Attributions))
		tree.Attributions = append(tree.Attributions, Attribution{
			RuleID:  fmt.Sprintf("rule_%03d", i),
			AppID:   fmt.Sprintf("app_%02d", i%25),
			AppName: fmt.Sprintf("ToolApp %02d", i%25),
			Role:    RoleCache,
			Safety:  safeties[i%len(safeties)],
			Source:  "builtin",
		})
		tree.Nodes[dirIdx].AttrIdx = ai
		tree.AttributedNodes = append(tree.AttributedNodes, dirIdx)
	}
	return tree
}

func BenchmarkFlattenVisibleAttributed(b *testing.B) {
	tree := buildBenchScanTree20K()
	rows := tree.FlattenVisible(0, nil, "", FilterSafetySafe, 0, SortByAlloc, false, "en", 500)
	if len(rows) != 50 {
		b.Fatalf("expected 50 SafetySafe attributed rows, got %d", len(rows))
	}
	b.ReportAllocs()
	b.ResetTimer()
	var out []FlatRow
	for i := 0; i < b.N; i++ {
		out = tree.FlattenVisible(0, nil, "", FilterSafetySafe, 0, SortByAlloc, false, "en", 500)
	}
	benchFlatRowsSink = out
}

func BenchmarkComputeTopFiles(b *testing.B) {
	tree := buildBenchScanTree20K()
	top := tree.ComputeTopFiles(100)
	if len(top) != 100 || top[0].AllocSize < top[99].AllocSize {
		b.Fatalf("unexpected ComputeTopFiles result: len=%d", len(top))
	}
	b.ReportAllocs()
	b.ResetTimer()
	var out []TopFileEntry
	for i := 0; i < b.N; i++ {
		out = tree.ComputeTopFiles(100)
	}
	benchTopFilesSink = out
}
