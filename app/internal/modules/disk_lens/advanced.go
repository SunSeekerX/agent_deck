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
	"sync"
	"time"
)

const (
	defaultDupMinBytes   int64 = 1 << 20 // 默认仅查 >= 1MB 重复大文件
	defaultDupMaxGroups        = 200
	dupQuickSampleBytes  int64 = 8 * 1024
	dupHashWorkers             = 8
	defaultExportMaxRows       = 250000
)

// DuplicateFile 表示重复文件组中的单个文件实例（携带路径与文件身份，防止跨重扫下标错位）
type DuplicateFile struct {
	NodeIdx   uint32       `json:"nodeIdx"`
	Path      string       `json:"path"`
	Name      string       `json:"name"`
	SizeBytes int64        `json:"sizeBytes"`
	AllocSize int64        `json:"allocSize"`
	ModTime   int64        `json:"modTime"`
	Identity  FileIdentity `json:"identity,omitempty"`
}

func makeDuplicateFile(tree *ScanTree, idx uint32, fullPath string) DuplicateFile {
	nd := tree.Nodes[idx]
	id, _ := tree.NodeIdentity(idx)
	return DuplicateFile{
		NodeIdx:   idx,
		Path:      fullPath,
		Name:      tree.NodeName(idx),
		SizeBytes: nd.LogicalSize,
		AllocSize: nd.AllocSize,
		ModTime:   nd.ModTime,
		Identity:  id,
	}
}

// VerifyDuplicateFileNode 复核查重条目下标在当前分析树中是否仍指向同一路径与同一文件身份，防止重扫换树后错位定位或删除。
func VerifyDuplicateFileNode(tree *ScanTree, f DuplicateFile) bool {
	if tree == nil || f.NodeIdx == 0 {
		return false
	}
	tree.RLock()
	defer tree.RUnlock()
	if int(f.NodeIdx) >= len(tree.Nodes) {
		return false
	}
	nd := tree.Nodes[f.NodeIdx]
	if nd.IsDeleted() || nd.IsDir() {
		return false
	}
	if f.Path == "" {
		return false
	}
	curPath := tree.FullPath(f.NodeIdx)
	if tree.Target.Kind == TargetWSL {
		if curPath != f.Path {
			return false
		}
	} else {
		if !strings.EqualFold(filepath.Clean(curPath), filepath.Clean(f.Path)) {
			return false
		}
	}
	if f.SizeBytes > 0 && nd.LogicalSize != f.SizeBytes {
		return false
	}
	if f.AllocSize > 0 && nd.AllocSize != f.AllocSize {
		return false
	}
	if f.ModTime != 0 && nd.ModTime != f.ModTime {
		return false
	}
	curID, hasCurID := tree.NodeIdentity(f.NodeIdx)
	if f.Identity != (FileIdentity{}) {
		if !hasCurID || curID != f.Identity {
			return false
		}
	} else if hasCurID {
		return false
	}
	return true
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

// FindDuplicateFiles 基于内存 Arena 树零重扫实施三阶段并行精确去重：
// 1) 按 LogicalSize 分桶过滤唯一大小项，按潜在可节省空间降序排列；
// 2) 使用有界 8 Worker 并发计算 8KB 首尾快速指纹（<=16KB 文件一步即得完整 SHA-256 跳过第三阶段），
//    并结合 Top-K 最小堆分支定界早停（当后续桶最大潜在节省空间无法超越当前第 K 名时直接终止）；
// 3) 对通过快速指纹碰撞且仍能进入 Top-K 的候选文件并行计算全量流式 SHA-256 精确分组，按可节省空间降序返回。
func FindDuplicateFiles(ctx context.Context, tree *ScanTree, minBytes int64, maxGroups int) ([]DuplicateGroup, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tree == nil {
		return nil, nil
	}
	if minBytes <= 0 {
		minBytes = defaultDupMinBytes
	}
	if maxGroups <= 0 {
		maxGroups = defaultDupMaxGroups
	}

	// Stage 1: O(N) 内存 Arena 按精确逻辑大小分桶（仅在短读锁内扫描内存节点，不持锁执行磁盘 I/O）
	sizeBuckets := make(map[int64][]uint32, 1024)
	tree.RLock()
	if len(tree.Nodes) == 0 {
		tree.RUnlock()
		return nil, nil
	}
	for i := 1; i < len(tree.Nodes); i++ {
		if i&0x3FFF == 0 {
			if err := ctx.Err(); err != nil {
				tree.RUnlock()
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
	tree.RUnlock()

	type sizeCand struct {
		size  int64
		nodes []uint32
	}
	cands := make([]sizeCand, 0, len(sizeBuckets))
	maxBucketLen := 0
	for sz, idxs := range sizeBuckets {
		if len(idxs) >= 2 {
			cands = append(cands, sizeCand{size: sz, nodes: idxs})
			if len(idxs) > maxBucketLen {
				maxBucketLen = len(idxs)
			}
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	// 优先处理潜在节省空间最大的桶，配合 Top-K 分支定界实现提前早停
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
		file   DuplicateFile
	}
	type quickRes struct {
		hash [32]byte
		ok   bool
	}
	type fullRes struct {
		hash string
		ok   bool
	}
	type hashJob struct {
		fullMode     bool
		osPath       string
		expectedSize int64
		quickOut     *quickRes
		fullOut      *fullRes
		wg           *sync.WaitGroup
	}

	// 持久化有界 8 Worker 池：每个 Worker 复用独立 8KB 首尾缓冲与按需分配的 64KB 流式哈希缓冲
	numWorkers := dupHashWorkers
	if maxBucketLen < numWorkers {
		numWorkers = maxBucketLen
	}
	if numWorkers < 1 {
		numWorkers = 1
	}
	jobCh := make(chan hashJob, numWorkers*4)
	var poolWG sync.WaitGroup
	poolWG.Add(numWorkers)
	for w := 0; w < numWorkers; w++ {
		go func() {
			defer poolWG.Done()
			headBuf := make([]byte, dupQuickSampleBytes)
			tailBuf := make([]byte, dupQuickSampleBytes)
			var copyBuf []byte
			for job := range jobCh {
				if ctx.Err() == nil {
					if job.fullMode {
						if copyBuf == nil {
							copyBuf = make([]byte, 64*1024)
						}
						sum, ok := fullFileSHA256(ctx, job.osPath, copyBuf)
						job.fullOut.hash = sum
						job.fullOut.ok = ok
					} else {
						qHash, ok := quickHeadTailHash(job.osPath, job.expectedSize, headBuf, tailBuf)
						job.quickOut.hash = qHash
						job.quickOut.ok = ok
					}
				}
				job.wg.Done()
			}
		}()
	}
	defer func() {
		close(jobCh)
		poolWG.Wait()
	}()

	// 有界 Top-K 最小堆（堆顶为当前最弱条目：WastedBytes 最小，其次 SizeBytes 最小，其次 Hash 最大）
	topHeap := make([]DuplicateGroup, 0, min(len(cands), maxGroups))
	pushGroup := func(g DuplicateGroup) {
		if len(topHeap) < maxGroups {
			topHeap = append(topHeap, g)
			dupHeapSiftUp(topHeap, len(topHeap)-1)
			return
		}
		if dupGroupBetter(g, topHeap[0]) {
			topHeap[0] = g
			dupHeapSiftDown(topHeap, 0)
		}
	}
	canBeatTopK := func(potentialWaste, fileSize int64) bool {
		if len(topHeap) < maxGroups {
			return true
		}
		worst := topHeap[0]
		if potentialWaste != worst.WastedBytes {
			return potentialWaste > worst.WastedBytes
		}
		return fileSize >= worst.SizeBytes
	}
	sortedResult := func() []DuplicateGroup {
		out := make([]DuplicateGroup, len(topHeap))
		copy(out, topHeap)
		sort.Slice(out, func(i, j int) bool {
			return dupGroupBetter(out[i], out[j])
		})
		return out
	}

	type quickSubBucket struct {
		hash  [32]byte
		nodes []resolvedNode
	}

	for _, c := range cands {
		maxPotential := int64(len(c.nodes)-1) * c.size
		// 分支定界早停：cands 已按最大潜在节省空间降序，当前桶无法进入 Top-K 则后续桶必不可能进入
		if !canBeatTopK(maxPotential, c.size) {
			break
		}
		if err := ctx.Err(); err != nil {
			return sortedResult(), err
		}

		// Stage 2: 8 Worker 并发计算 8KB 首尾快速指纹（先在短读锁内快照候选文件元数据，再无锁读盘）
		resolved := make([]resolvedNode, 0, len(c.nodes))
		tree.RLock()
		for _, idx := range c.nodes {
			if int(idx) >= len(tree.Nodes) || tree.Nodes[idx].IsDeleted() || tree.Nodes[idx].IsDir() {
				continue
			}
			fullPath := tree.FullPath(idx)
			osPath := resolveNodeOSPath(tree, fullPath)
			resolved = append(resolved, resolvedNode{
				idx:    idx,
				path:   fullPath,
				osPath: osPath,
				file:   makeDuplicateFile(tree, idx, fullPath),
			})
		}
		tree.RUnlock()
		if len(resolved) < 2 {
			continue
		}
		quickResults := make([]quickRes, len(resolved))
		var batchWG sync.WaitGroup
		batchWG.Add(len(resolved))
		for i := range resolved {
			jobCh <- hashJob{
				fullMode:     false,
				osPath:       resolved[i].osPath,
				expectedSize: c.size,
				quickOut:     &quickResults[i],
				wg:           &batchWG,
			}
		}
		batchWG.Wait()
		if err := ctx.Err(); err != nil {
			return sortedResult(), err
		}

		quickMap := make(map[[32]byte][]resolvedNode, len(resolved))
		for i, res := range quickResults {
			if !res.ok {
				continue
			}
			quickMap[res.hash] = append(quickMap[res.hash], resolved[i])
		}

		subBuckets := make([]quickSubBucket, 0, len(quickMap))
		for qh, qNodes := range quickMap {
			if len(qNodes) >= 2 {
				subBuckets = append(subBuckets, quickSubBucket{hash: qh, nodes: qNodes})
			}
		}
		if len(subBuckets) == 0 {
			continue
		}
		sort.Slice(subBuckets, func(i, j int) bool {
			return len(subBuckets[i].nodes) > len(subBuckets[j].nodes)
		})

		// Stage 3: 对碰撞子桶实施二次分支定界 + 8 Worker 并行全量流式 SHA-256
		quickCoversWholeFile := c.size <= dupQuickSampleBytes*2
		for _, sb := range subBuckets {
			subPotential := int64(len(sb.nodes)-1) * c.size
			if !canBeatTopK(subPotential, c.size) {
				break
			}
			if err := ctx.Err(); err != nil {
				return sortedResult(), err
			}

			if quickCoversWholeFile {
				// <=16KB 文件在 Stage 2 已完成完整内容 SHA-256，免去重复读盘
				files := make([]DuplicateFile, 0, len(sb.nodes))
				for _, rn := range sb.nodes {
					files = append(files, rn.file)
				}
				sort.Slice(files, func(i, j int) bool {
					return files[i].Path < files[j].Path
				})
				pushGroup(DuplicateGroup{
					Hash:        hex.EncodeToString(sb.hash[:]),
					SizeBytes:   c.size,
					WastedBytes: int64(len(files)-1) * c.size,
					Files:       files,
				})
				continue
			}

			fullResults := make([]fullRes, len(sb.nodes))
			batchWG.Add(len(sb.nodes))
			for i := range sb.nodes {
				jobCh <- hashJob{
					fullMode: true,
					osPath:   sb.nodes[i].osPath,
					fullOut:  &fullResults[i],
					wg:       &batchWG,
				}
			}
			batchWG.Wait()
			if err := ctx.Err(); err != nil {
				return sortedResult(), err
			}

			fullBuckets := make(map[string][]DuplicateFile, len(sb.nodes))
			for i, res := range fullResults {
				if !res.ok {
					continue
				}
				rn := sb.nodes[i]
				fullBuckets[res.hash] = append(fullBuckets[res.hash], rn.file)
			}
			for sum, files := range fullBuckets {
				if len(files) < 2 {
					continue
				}
				sort.Slice(files, func(i, j int) bool {
					return files[i].Path < files[j].Path
				})
				pushGroup(DuplicateGroup{
					Hash:        sum,
					SizeBytes:   c.size,
					WastedBytes: int64(len(files)-1) * c.size,
					Files:       files,
				})
			}
		}
	}

	return sortedResult(), nil
}

func dupGroupBetter(a, b DuplicateGroup) bool {
	if a.WastedBytes != b.WastedBytes {
		return a.WastedBytes > b.WastedBytes
	}
	if a.SizeBytes != b.SizeBytes {
		return a.SizeBytes > b.SizeBytes
	}
	return a.Hash < b.Hash
}

func dupHeapSiftUp(h []DuplicateGroup, i int) {
	for i > 0 {
		p := (i - 1) / 2
		if !dupGroupBetter(h[p], h[i]) {
			break
		}
		h[p], h[i] = h[i], h[p]
		i = p
	}
}

func dupHeapSiftDown(h []DuplicateGroup, i int) {
	n := len(h)
	for {
		l := 2*i + 1
		if l >= n {
			break
		}
		worst := l
		if r := l + 1; r < n && dupGroupBetter(h[worst], h[r]) {
			worst = r
		}
		if !dupGroupBetter(h[i], h[worst]) {
			break
		}
		h[i], h[worst] = h[worst], h[i]
		i = worst
	}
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
		firstLen := min(realSize, dupQuickSampleBytes)
		n, rerr := io.ReadFull(f, headBuf[:firstLen])
		if rerr != nil || int64(n) != firstLen {
			return zero, false
		}
		h.Write(headBuf[:n])
		if realSize > dupQuickSampleBytes {
			rem := realSize - dupQuickSampleBytes
			n2, rerr2 := io.ReadFull(f, tailBuf[:rem])
			if rerr2 != nil || int64(n2) != rem {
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
	return AggregateByExtensionContext(context.Background(), tree, topN)
}

// AggregateByExtensionContext 支持取消与并发读锁保护的扩展名占用统计，杜绝与删除回写并发竞态。
func AggregateByExtensionContext(ctx context.Context, tree *ScanTree, topN int) []ExtBreakdown {
	if tree == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	tree.RLock()
	defer tree.RUnlock()
	return aggregateByExtensionLocked(ctx, tree, topN)
}

func aggregateByExtensionLocked(ctx context.Context, tree *ScanTree, topN int) []ExtBreakdown {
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
		if i&0xFFF == 0 && ctx != nil && ctx.Err() != nil {
			return nil
		}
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
	if tree == nil {
		return snap
	}
	tree.RLock()
	defer tree.RUnlock()
	if len(tree.Nodes) == 0 {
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
	if strings.TrimSpace(dataDir) == "" || tree == nil {
		return "", fmt.Errorf("invalid dataDir or empty scan tree")
	}
	curr := BuildScanSummarySnapshot(tree)
	if curr.TargetID == "" && curr.TargetPath == "" && curr.RootAlloc == 0 && len(curr.Dirs) == 0 {
		return "", fmt.Errorf("invalid dataDir or empty scan tree")
	}
	targetID := strings.TrimSpace(curr.TargetID)
	if targetID == "" {
		targetID = curr.TargetPath
	}
	outPath := GrowthSnapshotPath(dataDir, targetID)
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
	if tree == nil {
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

	tree.RLock()
	if len(tree.Nodes) == 0 {
		tree.RUnlock()
		return fmt.Errorf("empty scan tree")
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
	err := walk(0)
	tree.RUnlock()
	if err != nil {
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
	if tree == nil {
		return fmt.Errorf("empty scan tree")
	}
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("empty output path")
	}
	tree.RLock()
	if len(tree.Nodes) == 0 {
		tree.RUnlock()
		return fmt.Errorf("empty scan tree")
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
		Extensions:       aggregateByExtensionLocked(context.Background(), tree, 30),
		TopFiles:         tree.TopFiles,
		AppAggregates:    tree.AppAggregates,
		Leftovers:        tree.Leftovers,
		TopDirectories:   topDirs,
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	tree.RUnlock()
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
