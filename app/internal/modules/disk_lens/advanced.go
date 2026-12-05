package disklens

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultDupMinBytes   int64 = 1 << 20 // 默认仅查 >= 1MB 重复大文件
	defaultDupMaxGroups        = 200
	dupQuickSampleBytes  int64 = 8 * 1024
	defaultExportMaxRows       = 250000
)

// DuplicateFile 表示重复文件组中的单个文件实例
type DuplicateFile struct {
	NodeIdx uint32 `json:"nodeIdx"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	ModTime int64  `json:"modTime"`
}

// DuplicateGroup 表示一组内容完全一致（SHA-256 相同）的重复文件
type DuplicateGroup struct {
	Hash        string          `json:"hash"`
	SizeBytes   int64           `json:"sizeBytes"`
	WastedBytes int64           `json:"wastedBytes"`
	Files       []DuplicateFile `json:"files"`
}

// ExtBreakdown 表示按文件扩展名聚合的空间占用统计条目
type ExtBreakdown struct {
	Ext        string  `json:"ext"`
	FileCount  uint64  `json:"fileCount"`
	TotalAlloc int64   `json:"totalAlloc"`
	TotalLogic int64   `json:"totalLogic"`
	Percent    float64 `json:"percent"`
}

// ScanSummarySnapshot 保存单次扫描的一级/二级目录空间摘要，用于历史增长对比
type ScanSummarySnapshot struct {
	TargetID   string           `json:"targetId"`
	TargetPath string           `json:"targetPath"`
	RootAlloc  int64            `json:"rootAlloc"`
	ScannedAt  time.Time        `json:"scannedAt"`
	Dirs       map[string]int64 `json:"dirs"`
}

// ScanGrowthHistory 在单个目标缓存文件中成对保存上一次与最新一次扫描摘要
type ScanGrowthHistory struct {
	Previous *ScanSummarySnapshot `json:"previous,omitempty"`
	Latest   *ScanSummarySnapshot `json:"latest,omitempty"`
}

// DirGrowthEntry 表示单个目录相比上次扫描的体积增减变化
type DirGrowthEntry struct {
	Path       string `json:"path"`
	PrevBytes  int64  `json:"prevBytes"`
	CurrBytes  int64  `json:"currBytes"`
	DeltaBytes int64  `json:"deltaBytes"`
	IsNew      bool   `json:"isNew,omitempty"`
}

// GrowthDiffReport 汇总本次扫描与上次扫描的目录空间增长/缩减 Diff 结果
type GrowthDiffReport struct {
	HasPrevious    bool             `json:"hasPrevious"`
	PrevScannedAt  time.Time        `json:"prevScannedAt,omitempty"`
	CurrScannedAt  time.Time        `json:"currScannedAt,omitempty"`
	RootPrevBytes  int64            `json:"rootPrevBytes"`
	RootCurrBytes  int64            `json:"rootCurrBytes"`
	RootDeltaBytes int64            `json:"rootDeltaBytes"`
	TopGrown       []DirGrowthEntry `json:"topGrown"`
	TopShrunk      []DirGrowthEntry `json:"topShrunk"`
}

// FindDuplicateFiles 基于内存 Arena 树零重扫实施三阶段精确去重：
// 1) 按 LogicalSize 分桶过滤唯一大小项；
// 2) 仅对同大小 >=2 项计算 8KB 首尾快速指纹；
// 3) 对通过快速指纹碰撞的候选文件计算全量流式 SHA-256 精确分组，按可节省空间降序返回。
func FindDuplicateFiles(ctx context.Context, tree *ScanTree, minBytes int64, maxGroups int) ([]DuplicateGroup, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tree == nil || len(tree.Nodes) == 0 {
		return nil, nil
	}
	if minBytes <= 0 {
		minBytes = defaultDupMinBytes
	}
	if maxGroups <= 0 {
		maxGroups = defaultDupMaxGroups
	}

	// Stage 1: O(N) 内存 Arena 按逻辑大小分桶
	sizeBuckets := make(map[int64][]uint32, 1024)
	for i := 1; i < len(tree.Nodes); i++ {
		if i&0x3FFF == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		nd := tree.Nodes[i]
		if nd.Flags&(FlagDir|FlagDeleted|FlagHardlink|FlagReparse) != 0 {
			continue
		}
		if nd.LogicalSize < minBytes {
			continue
		}
		sizeBuckets[nd.LogicalSize] = append(sizeBuckets[nd.LogicalSize], uint32(i))
	}

	type sizeCand struct {
		size  int64
		nodes []uint32
	}
	cands := make([]sizeCand, 0, len(sizeBuckets))
	for sz, idxs := range sizeBuckets {
		if len(idxs) >= 2 {
			cands = append(cands, sizeCand{size: sz, nodes: idxs})
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	// 优先处理潜在节省空间最大的桶，保证即使提前取消或海量数据也能聚焦核心大文件
	sort.Slice(cands, func(i, j int) bool {
		wi := int64(len(cands[i].nodes)-1) * cands[i].size
		wj := int64(len(cands[j].nodes)-1) * cands[j].size
		if wi != wj {
			return wi > wj
		}
		return cands[i].size > cands[j].size
	})

	type resolvedNode struct {
		idx    uint32
		path   string
		osPath string
	}

	groups := make([]DuplicateGroup, 0, min(len(cands), maxGroups))
	copyBuf := make([]byte, 64*1024)
	headBuf := make([]byte, dupQuickSampleBytes)
	tailBuf := make([]byte, dupQuickSampleBytes)

	for _, c := range cands {
		if err := ctx.Err(); err != nil {
			return groups, err
		}

		// Stage 2: 8KB 首尾快速指纹过滤
		quickBuckets := make(map[[32]byte][]resolvedNode, len(c.nodes))
		for _, idx := range c.nodes {
			if err := ctx.Err(); err != nil {
				return groups, err
			}
			fullPath := tree.FullPath(idx)
			osPath := resolveNodeOSPath(tree, fullPath)
			qHash, ok := quickHeadTailHash(osPath, c.size, headBuf, tailBuf)
			if !ok {
				continue
			}
			quickBuckets[qHash] = append(quickBuckets[qHash], resolvedNode{
				idx:    idx,
				path:   fullPath,
				osPath: osPath,
			})
		}

		// Stage 3: 全量流式 SHA-256 精确去重
		for _, qNodes := range quickBuckets {
			if len(qNodes) < 2 {
				continue
			}
			fullBuckets := make(map[string][]DuplicateFile, len(qNodes))
			for _, rn := range qNodes {
				if err := ctx.Err(); err != nil {
					return groups, err
				}
				sum, ok := fullFileSHA256(ctx, rn.osPath, copyBuf)
				if !ok {
					continue
				}
				fullBuckets[sum] = append(fullBuckets[sum], DuplicateFile{
					NodeIdx: rn.idx,
					Path:    rn.path,
					Name:    tree.NodeName(rn.idx),
					ModTime: tree.Nodes[rn.idx].ModTime,
				})
			}
			for sum, files := range fullBuckets {
				if len(files) < 2 {
					continue
				}
				sort.Slice(files, func(i, j int) bool {
					return files[i].Path < files[j].Path
				})
				groups = append(groups, DuplicateGroup{
					Hash:        sum,
					SizeBytes:   c.size,
					WastedBytes: int64(len(files)-1) * c.size,
					Files:       files,
				})
			}
		}
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].WastedBytes != groups[j].WastedBytes {
			return groups[i].WastedBytes > groups[j].WastedBytes
		}
		if groups[i].SizeBytes != groups[j].SizeBytes {
			return groups[i].SizeBytes > groups[j].SizeBytes
		}
		return groups[i].Hash < groups[j].Hash
	})
	if len(groups) > maxGroups {
		groups = groups[:maxGroups]
	}
	return groups, nil
}

func resolveNodeOSPath(tree *ScanTree, fullPath string) string {
	if tree != nil && tree.Target.Kind == TargetWSL && tree.Target.Distro != "" {
		if unc := WSLPathToUNC(tree.Target.Distro, fullPath); unc != "" {
			return unc
		}
	}
	return fullPath
}

func quickHeadTailHash(path string, expectedSize int64, headBuf, tailBuf []byte) ([32]byte, bool) {
	var zero [32]byte
	f, err := os.Open(path)
	if err != nil {
		return zero, false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return zero, false
	}
	realSize := info.Size()
	if realSize != expectedSize || realSize <= 0 {
		return zero, false
	}

	h := sha256.New()
	if realSize <= dupQuickSampleBytes*2 {
		n, rerr := io.ReadFull(f, headBuf[:min(realSize, dupQuickSampleBytes)])
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return zero, false
		}
		h.Write(headBuf[:n])
		if realSize > dupQuickSampleBytes {
			rem := realSize - dupQuickSampleBytes
			n2, rerr2 := io.ReadFull(f, tailBuf[:rem])
			if rerr2 != nil && !errors.Is(rerr2, io.EOF) && !errors.Is(rerr2, io.ErrUnexpectedEOF) {
				return zero, false
			}
			h.Write(tailBuf[:n2])
		}
	} else {
		n1, rerr1 := f.ReadAt(headBuf[:dupQuickSampleBytes], 0)
		if rerr1 != nil && !errors.Is(rerr1, io.EOF) {
			return zero, false
		}
		n2, rerr2 := f.ReadAt(tailBuf[:dupQuickSampleBytes], realSize-dupQuickSampleBytes)
		if rerr2 != nil && !errors.Is(rerr2, io.EOF) {
			return zero, false
		}
		h.Write(headBuf[:n1])
		h.Write(tailBuf[:n2])
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum, true
}

func fullFileSHA256(ctx context.Context, path string, buf []byte) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()

	h := sha256.New()
	for {
		if ctx != nil && ctx.Err() != nil {
			return "", false
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", false
		}
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// AggregateByExtension O(N) 一次扫描 Arena 树聚合各类文件扩展名空间占用与占比
func AggregateByExtension(tree *ScanTree, topN int) []ExtBreakdown {
	if tree == nil || len(tree.Nodes) == 0 {
		return nil
	}
	type agg struct {
		count uint64
		alloc int64
		logic int64
	}
	byExt := make(map[string]*agg, 128)
	var totalAlloc int64
	for i := 1; i < len(tree.Nodes); i++ {
		nd := tree.Nodes[i]
		if nd.Flags&(FlagDir|FlagDeleted) != 0 {
			continue
		}
		ext := extractExtLower(tree.NodeNameBytes(uint32(i)))
		entry := byExt[ext]
		if entry == nil {
			entry = &agg{}
			byExt[ext] = entry
		}
		entry.count++
		entry.alloc += nd.AllocSize
		entry.logic += nd.LogicalSize
		totalAlloc += nd.AllocSize
	}
	if len(byExt) == 0 {
		return nil
	}
	if totalAlloc <= 0 && tree.Nodes[0].AllocSize > 0 {
		totalAlloc = tree.Nodes[0].AllocSize
	}

	out := make([]ExtBreakdown, 0, len(byExt))
	for ext, a := range byExt {
		out = append(out, ExtBreakdown{
			Ext:        ext,
			FileCount:  a.count,
			TotalAlloc: a.alloc,
			TotalLogic: a.logic,
			Percent:    safeRatio(a.alloc, totalAlloc),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalAlloc != out[j].TotalAlloc {
			return out[i].TotalAlloc > out[j].TotalAlloc
		}
		if out[i].TotalLogic != out[j].TotalLogic {
			return out[i].TotalLogic > out[j].TotalLogic
		}
		return out[i].Ext < out[j].Ext
	})

	if topN > 0 && len(out) > topN {
		if topN == 1 {
			return out[:1]
		}
		head := out[:topN-1]
		var other ExtBreakdown
		other.Ext = "other"
		for _, rest := range out[topN-1:] {
			other.FileCount += rest.FileCount
			other.TotalAlloc += rest.TotalAlloc
			other.TotalLogic += rest.TotalLogic
		}
		other.Percent = safeRatio(other.TotalAlloc, totalAlloc)
		out = append(head, other)
	}
	return out
}

func extractExtLower(name []byte) string {
	if len(name) == 0 {
		return "(no ext)"
	}
	dot := bytes.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return "(no ext)"
	}
	extBytes := name[dot:]
	if len(extBytes) > 16 {
		return "(other)"
	}
	var buf [16]byte
	for i, ch := range extBytes {
		if ch >= 'A' && ch <= 'Z' {
			buf[i] = ch + ('a' - 'A')
		} else {
			buf[i] = ch
		}
	}
	return string(buf[:len(extBytes)])
}

// GrowthSnapshotPath 返回指定扫描目标的历史增长快照落盘路径 (<dataDir>/cache/disk_growth_<targetHash>.json)
func GrowthSnapshotPath(dataDir, targetID string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(targetID))))
	hash12 := hex.EncodeToString(sum[:6])
	return filepath.Join(dataDir, "cache", "disk_growth_"+hash12+".json")
}

// BuildScanSummarySnapshot 提取扫描树中一级与二级目录体积摘要用于跨次扫描增长 Diff
func BuildScanSummarySnapshot(tree *ScanTree) ScanSummarySnapshot {
	snap := ScanSummarySnapshot{
		Dirs: map[string]int64{},
	}
	if tree == nil || len(tree.Nodes) == 0 {
		return snap
	}
	snap.TargetID = tree.Target.ID
	snap.TargetPath = tree.RootPrefix
	snap.RootAlloc = tree.Nodes[0].AllocSize
	snap.ScannedAt = tree.ScannedAt
	if snap.ScannedAt.IsZero() {
		snap.ScannedAt = time.Now().UTC()
	}

	// 记录一级与二级目录占用
	for ch1 := tree.Nodes[0].FirstChild; ch1 != 0; ch1 = tree.Nodes[ch1].NextSibling {
		n1 := tree.Nodes[ch1]
		if n1.Flags&FlagDeleted != 0 || n1.Flags&FlagDir == 0 {
			continue
		}
		snap.Dirs[tree.FullPath(ch1)] = n1.AllocSize
		for ch2 := n1.FirstChild; ch2 != 0; ch2 = tree.Nodes[ch2].NextSibling {
			n2 := tree.Nodes[ch2]
			if n2.Flags&FlagDeleted != 0 || n2.Flags&FlagDir == 0 {
				continue
			}
			snap.Dirs[tree.FullPath(ch2)] = n2.AllocSize
		}
	}
	return snap
}

// SaveScanSummarySnapshot 将当前扫描摘要原子持久化，并在存在前次不同扫描时自动保留 Previous 用于增长对比
func SaveScanSummarySnapshot(dataDir string, tree *ScanTree) (string, error) {
	if strings.TrimSpace(dataDir) == "" || tree == nil || len(tree.Nodes) == 0 {
		return "", fmt.Errorf("invalid dataDir or empty scan tree")
	}
	targetID := strings.TrimSpace(tree.Target.ID)
	if targetID == "" {
		targetID = tree.RootPrefix
	}
	outPath := GrowthSnapshotPath(dataDir, targetID)
	curr := BuildScanSummarySnapshot(tree)
	curr.TargetID = targetID

	hist, _ := LoadScanGrowthHistory(dataDir, targetID)
	nextHist := ScanGrowthHistory{Latest: &curr}
	if hist != nil {
		if hist.Latest != nil && !hist.Latest.ScannedAt.Equal(curr.ScannedAt) {
			nextHist.Previous = hist.Latest
		} else if hist.Previous != nil {
			nextHist.Previous = hist.Previous
		}
	}

	raw, err := json.MarshalIndent(nextHist, "", "  ")
	if err != nil {
		return "", err
	}
	if err := atomicWriteReportFile(outPath, raw); err != nil {
		return "", err
	}
	return outPath, nil
}

// LoadScanGrowthHistory 读取指定目标保存的最近两次扫描摘要（Previous + Latest）
func LoadScanGrowthHistory(dataDir, targetID string) (*ScanGrowthHistory, error) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(targetID) == "" {
		return nil, nil
	}
	path := GrowthSnapshotPath(dataDir, targetID)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var hist ScanGrowthHistory
	if err := json.Unmarshal(raw, &hist); err == nil && (hist.Latest != nil || hist.Previous != nil) {
		return &hist, nil
	}
	// 兼容旧版直接存储单个 ScanSummarySnapshot 的 JSON
	var single ScanSummarySnapshot
	if err := json.Unmarshal(raw, &single); err == nil && single.TargetID != "" {
		return &ScanGrowthHistory{Latest: &single}, nil
	}
	return nil, fmt.Errorf("invalid growth snapshot format: %s", path)
}

// LoadLatestScanSummary 读取指定目标最近一次保存的目录体积摘要快照
func LoadLatestScanSummary(dataDir, targetID string) (*ScanSummarySnapshot, error) {
	hist, err := LoadScanGrowthHistory(dataDir, targetID)
	if err != nil || hist == nil {
		return nil, err
	}
	return hist.Latest, nil
}

// DiffScanSummaries 对比两次扫描目录摘要，揪出最近暴涨（+DeltaBytes）与缩减 Top 目录
func DiffScanSummaries(prev, curr *ScanSummarySnapshot, topN int) GrowthDiffReport {
	if topN <= 0 {
		topN = 30
	}
	rep := GrowthDiffReport{}
	if curr != nil {
		rep.CurrScannedAt = curr.ScannedAt
		rep.RootCurrBytes = curr.RootAlloc
	}
	if prev == nil || curr == nil {
		return rep
	}
	rep.HasPrevious = true
	rep.PrevScannedAt = prev.ScannedAt
	rep.RootPrevBytes = prev.RootAlloc
	rep.RootDeltaBytes = curr.RootAlloc - prev.RootAlloc

	seen := make(map[string]bool, len(curr.Dirs)+len(prev.Dirs))
	for dirPath, currBytes := range curr.Dirs {
		seen[dirPath] = true
		prevBytes, existed := prev.Dirs[dirPath]
		delta := currBytes - prevBytes
		if delta > 0 {
			rep.TopGrown = append(rep.TopGrown, DirGrowthEntry{
				Path:       dirPath,
				PrevBytes:  prevBytes,
				CurrBytes:  currBytes,
				DeltaBytes: delta,
				IsNew:      !existed,
			})
		} else if delta < 0 {
			rep.TopShrunk = append(rep.TopShrunk, DirGrowthEntry{
				Path:       dirPath,
				PrevBytes:  prevBytes,
				CurrBytes:  currBytes,
				DeltaBytes: delta,
			})
		}
	}
	for dirPath, prevBytes := range prev.Dirs {
		if seen[dirPath] || prevBytes <= 0 {
			continue
		}
		rep.TopShrunk = append(rep.TopShrunk, DirGrowthEntry{
			Path:       dirPath,
			PrevBytes:  prevBytes,
			CurrBytes:  0,
			DeltaBytes: -prevBytes,
		})
	}

	sort.Slice(rep.TopGrown, func(i, j int) bool {
		if rep.TopGrown[i].DeltaBytes != rep.TopGrown[j].DeltaBytes {
			return rep.TopGrown[i].DeltaBytes > rep.TopGrown[j].DeltaBytes
		}
		return rep.TopGrown[i].Path < rep.TopGrown[j].Path
	})
	sort.Slice(rep.TopShrunk, func(i, j int) bool {
		if rep.TopShrunk[i].DeltaBytes != rep.TopShrunk[j].DeltaBytes {
			return rep.TopShrunk[i].DeltaBytes < rep.TopShrunk[j].DeltaBytes
		}
		return rep.TopShrunk[i].Path < rep.TopShrunk[j].Path
	})
	if len(rep.TopGrown) > topN {
		rep.TopGrown = rep.TopGrown[:topN]
	}
	if len(rep.TopShrunk) > topN {
		rep.TopShrunk = rep.TopShrunk[:topN]
	}
	return rep
}

// ExportTreeCSV 将扫描树导出为 UTF-8 BOM CSV 报告（兼容 Excel 直接打开中文路径）
func ExportTreeCSV(tree *ScanTree, outPath string) error {
	if tree == nil || len(tree.Nodes) == 0 {
		return fmt.Errorf("empty scan tree")
	}
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("empty output path")
	}
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"Path", "Name", "Type", "AllocBytes", "LogicalBytes", "Files", "Dirs", "ModTime", "App", "Safety"}); err != nil {
		return err
	}

	written := 0
	var walk func(idx uint32) error
	walk = func(idx uint32) error {
		if written >= defaultExportMaxRows {
			return nil
		}
		nd := tree.Nodes[idx]
		if nd.IsDeleted() {
			return nil
		}
		typ := "file"
		if nd.IsDir() {
			typ = "dir"
		}
		appName := ""
		safety := ""
		if attr := tree.NodeAttr(idx); attr != nil {
			appName = attr.AppName
			safety = string(attr.Safety)
		}
		mtime := ""
		if nd.ModTime > 0 {
			mtime = time.Unix(nd.ModTime, 0).UTC().Format(time.RFC3339)
		}
		if err := w.Write([]string{
			tree.FullPath(idx),
			tree.NodeName(idx),
			typ,
			strconv.FormatInt(nd.AllocSize, 10),
			strconv.FormatInt(nd.LogicalSize, 10),
			strconv.FormatUint(uint64(nd.FileCount), 10),
			strconv.FormatUint(uint64(nd.DirCount), 10),
			mtime,
			appName,
			safety,
		}); err != nil {
			return err
		}
		written++
		for ch := nd.FirstChild; ch != 0; ch = tree.Nodes[ch].NextSibling {
			if err := walk(ch); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return atomicWriteReportFile(outPath, buf.Bytes())
}

// TreeJSONReport 定义结构化 JSON 空间分析导出报告
type TreeJSONReport struct {
	Target           ScanTarget     `json:"target"`
	Engine           ScanEngine     `json:"engine"`
	ScannedAt        time.Time      `json:"scannedAt"`
	ElapsedMs        int64          `json:"elapsedMs"`
	RootAllocBytes   int64          `json:"rootAllocBytes"`
	RootLogicalBytes int64          `json:"rootLogicalBytes"`
	TotalFiles       uint32         `json:"totalFiles"`
	TotalDirs        uint32         `json:"totalDirs"`
	Extensions       []ExtBreakdown `json:"extensions"`
	TopFiles         []TopFileEntry `json:"topFiles"`
	AppAggregates    []AppAggregate `json:"appAggregates"`
	Leftovers        []LeftoverEntry `json:"leftovers"`
	TopDirectories   []DirExportRow `json:"topDirectories"`
}

// DirExportRow 描述 JSON 报告中的一级/二级重点目录占用
type DirExportRow struct {
	Path        string `json:"path"`
	AllocBytes  int64  `json:"allocBytes"`
	LogicalSize int64  `json:"logicalBytes"`
	FileCount   uint32 `json:"fileCount"`
	AppName     string `json:"appName,omitempty"`
	Safety      string `json:"safety,omitempty"`
}

// ExportTreeJSON 将扫描树及扩展名/软件归属/大文件/目录占用汇总导出为格式化 JSON 报告
func ExportTreeJSON(tree *ScanTree, outPath string) error {
	if tree == nil || len(tree.Nodes) == 0 {
		return fmt.Errorf("empty scan tree")
	}
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("empty output path")
	}
	root := tree.Nodes[0]
	topDirs := make([]DirExportRow, 0, 64)
	addDir := func(idx uint32) {
		nd := tree.Nodes[idx]
		if nd.IsDeleted() || !nd.IsDir() {
			return
		}
		row := DirExportRow{
			Path:        tree.FullPath(idx),
			AllocBytes:  nd.AllocSize,
			LogicalSize: nd.LogicalSize,
			FileCount:   nd.FileCount,
		}
		if attr := tree.NodeAttr(idx); attr != nil {
			row.AppName = attr.AppName
			row.Safety = string(attr.Safety)
		}
		topDirs = append(topDirs, row)
	}
	for ch1 := root.FirstChild; ch1 != 0; ch1 = tree.Nodes[ch1].NextSibling {
		addDir(ch1)
		for ch2 := tree.Nodes[ch1].FirstChild; ch2 != 0; ch2 = tree.Nodes[ch2].NextSibling {
			addDir(ch2)
		}
	}
	sort.Slice(topDirs, func(i, j int) bool {
		return topDirs[i].AllocBytes > topDirs[j].AllocBytes
	})
	if len(topDirs) > 200 {
		topDirs = topDirs[:200]
	}

	report := TreeJSONReport{
		Target:           tree.Target,
		Engine:           tree.Engine,
		ScannedAt:        tree.ScannedAt,
		ElapsedMs:        tree.ElapsedMs,
		RootAllocBytes:   root.AllocSize,
		RootLogicalBytes: root.LogicalSize,
		TotalFiles:       root.FileCount,
		TotalDirs:        root.DirCount,
		Extensions:       AggregateByExtension(tree, 30),
		TopFiles:         tree.TopFiles,
		AppAggregates:    tree.AppAggregates,
		Leftovers:        tree.Leftovers,
		TopDirectories:   topDirs,
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteReportFile(outPath, raw)
}

func atomicWriteReportFile(outPath string, data []byte) error {
	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".disklens_export_*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		// Windows 目标已存在时回退删除后替换
		_ = os.Remove(outPath)
		if rerr := os.Rename(tmpPath, outPath); rerr != nil {
			return rerr
		}
	}
	ok = true
	return nil
}
