package disklens

import (
	"bytes"
	"container/heap"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// NewScanTree 初始化一棵以根节点（索引 0）开始的紧凑扫描树
func NewScanTree(target ScanTarget, engine ScanEngine, initNodesCap int) *ScanTree {
	if initNodesCap < 64 {
		initNodesCap = 64
	}
	sep := byte('\\')
	rootPrefix := target.Path
	if target.Kind == TargetWSL {
		sep = '/'
		if rootPrefix == "" {
			rootPrefix = "/"
		}
		if rootPrefix != "/" {
			rootPrefix = strings.TrimRight(rootPrefix, "/")
		}
	} else {
		rootPrefix = filepath.Clean(strings.TrimSpace(rootPrefix))
	}

	t := &ScanTree{
		Target:     target,
		Engine:     engine,
		PathSep:    sep,
		RootPrefix: rootPrefix,
		Nodes:      make([]Node, 0, initNodesCap),
		NameBuf:    make([]byte, 0, initNodesCap*18),
		ScannedAt:  time.Now(),
	}
	rootName := rootPrefix
	if target.Kind == TargetDrive && len(rootName) >= 2 && rootName[1] == ':' {
		rootName = strings.ToUpper(rootName[:2]) + `\`
	}
	t.addRawNodeBytes(0, []byte(rootName), FlagDir, 0, 0, 0)
	return t
}

func (t *ScanTree) addRawNodeBytes(parent uint32, name []byte, flags uint16, modTime, logicalSize, allocSize int64) uint32 {
	idx := uint32(len(t.Nodes))
	nameOff := uint32(len(t.NameBuf))
	if len(name) > 0xFFFF {
		name = name[:0xFFFF]
	}
	t.NameBuf = append(t.NameBuf, name...)

	node := Node{
		Parent:      parent,
		NameOff:     nameOff,
		NameLen:     uint16(len(name)),
		Flags:       flags,
		ModTime:     modTime,
		LogicalSize: logicalSize,
		AllocSize:   allocSize,
		AttrIdx:     -1,
	}
	t.Nodes = append(t.Nodes, node)
	if idx > 0 && int(parent) < len(t.Nodes) {
		t.Nodes[idx].NextSibling = t.Nodes[parent].FirstChild
		t.Nodes[parent].FirstChild = idx
	}
	return idx
}

// AddChild 向指定父目录节点添加一个子节点并返回新节点索引
func (t *ScanTree) AddChild(parent uint32, name string, flags uint16, modTime, logicalSize, allocSize int64) uint32 {
	idx := uint32(len(t.Nodes))
	nameOff := uint32(len(t.NameBuf))
	if len(name) > 0xFFFF {
		name = name[:0xFFFF]
	}
	t.NameBuf = append(t.NameBuf, name...)

	node := Node{
		Parent:      parent,
		NameOff:     nameOff,
		NameLen:     uint16(len(name)),
		Flags:       flags,
		ModTime:     modTime,
		LogicalSize: logicalSize,
		AllocSize:   allocSize,
		AttrIdx:     -1,
	}
	t.Nodes = append(t.Nodes, node)
	if idx > 0 && int(parent) < len(t.Nodes) {
		t.Nodes[idx].NextSibling = t.Nodes[parent].FirstChild
		t.Nodes[parent].FirstChild = idx
	}
	return idx
}

// AddChildBytes 零堆字符串分配添加子节点（用于 300 万级 MFT 与流式解码热路径）
func (t *ScanTree) AddChildBytes(parent uint32, name []byte, flags uint16, modTime, logicalSize, allocSize int64) uint32 {
	return t.addRawNodeBytes(parent, name, flags, modTime, logicalSize, allocSize)
}

// NodeNameBytes 返回节点名称原始字节切片（零拷贝零分配）
func (t *ScanTree) NodeNameBytes(idx uint32) []byte {
	if t == nil || int(idx) >= len(t.Nodes) {
		return nil
	}
	n := t.Nodes[idx]
	end := uint64(n.NameOff) + uint64(n.NameLen)
	if end > uint64(len(t.NameBuf)) {
		return nil
	}
	return t.NameBuf[n.NameOff:end]
}

// NodeName 返回节点短名称
func (t *ScanTree) NodeName(idx uint32) string {
	b := t.NodeNameBytes(idx)
	if len(b) == 0 {
		return ""
	}
	return string(b)
}

// NodeAttr 返回节点关联的软件归属信息（若无则返回 nil）
func (t *ScanTree) NodeAttr(idx uint32) *Attribution {
	if t == nil || int(idx) >= len(t.Nodes) {
		return nil
	}
	ai := t.Nodes[idx].AttrIdx
	if ai < 0 || int(ai) >= len(t.Attributions) {
		return nil
	}
	return &t.Attributions[ai]
}

// FullPath 重建节点的完整路径（Windows 或 WSL 规范格式）
func (t *ScanTree) FullPath(idx uint32) string {
	if t == nil || len(t.Nodes) == 0 || int(idx) >= len(t.Nodes) {
		return ""
	}
	if idx == 0 {
		return t.RootPrefix
	}
	var segs [64][]byte
	var dynSegs [][]byte
	count := 0
	cur := idx
	for cur != 0 && count < 256 {
		nb := t.NodeNameBytes(cur)
		if count < len(segs) {
			segs[count] = nb
		} else {
			if dynSegs == nil {
				dynSegs = make([][]byte, 0, 128)
				dynSegs = append(dynSegs, segs[:]...)
			}
			dynSegs = append(dynSegs, nb)
		}
		count++
		p := t.Nodes[cur].Parent
		if p == cur || int(p) >= len(t.Nodes) {
			break
		}
		cur = p
	}

	var b strings.Builder
	b.Grow(len(t.RootPrefix) + count*14)
	root := t.RootPrefix
	b.WriteString(root)
	needSep := len(root) > 0 && root[len(root)-1] != t.PathSep
	for i := count - 1; i >= 0; i-- {
		var seg []byte
		if dynSegs != nil {
			seg = dynSegs[i]
		} else {
			seg = segs[i]
		}
		if len(seg) == 0 {
			continue
		}
		if needSep {
			b.WriteByte(t.PathSep)
		}
		b.Write(seg)
		needSep = true
	}
	return b.String()
}

// BreadcrumbItem 表示面包屑导航中的单级目录
type BreadcrumbItem struct {
	NodeIdx uint32
	Name    string
}

// Breadcrumb 返回从根节点到指定节点的路径链
func (t *ScanTree) Breadcrumb(idx uint32) []BreadcrumbItem {
	if t == nil || len(t.Nodes) == 0 || int(idx) >= len(t.Nodes) {
		return nil
	}
	var rev []BreadcrumbItem
	cur := idx
	for guard := 0; guard < 256; guard++ {
		rev = append(rev, BreadcrumbItem{NodeIdx: cur, Name: t.NodeName(cur)})
		if cur == 0 {
			break
		}
		p := t.Nodes[cur].Parent
		if p == cur || int(p) >= len(t.Nodes) {
			break
		}
		cur = p
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// Finalize 自底向上高速汇总目录占用、文件数并按物理占用降序排列每个目录的子项（父先于子时走 O(N) 无额外分配逆序快路径）
func (t *ScanTree) Finalize() {
	if t == nil || len(t.Nodes) == 0 {
		return
	}
	t.Revision++
	nodes := t.Nodes
	n := len(nodes)

	// 1. 重置所有目录汇总统计，同时检测树是否满足“父索引 < 子索引”拓扑序（MFT / Walk / WSL 均满足）
	topoOrdered := true
	for i := 0; i < n; i++ {
		if nodes[i].Flags&FlagDir != 0 {
			nodes[i].LogicalSize = 0
			nodes[i].AllocSize = 0
			nodes[i].FileCount = 0
			nodes[i].DirCount = 0
		}
		if i > 0 && int(nodes[i].Parent) >= i {
			topoOrdered = false
		}
	}

	// 2. 极速自底向上汇总（300 万节点快路径约 15ms，零辅助内存）
	if topoOrdered {
		for i := n - 1; i >= 1; i-- {
			nd := &nodes[i]
			if nd.Flags&FlagDeleted != 0 {
				continue
			}
			par := &nodes[nd.Parent]
			par.LogicalSize += nd.LogicalSize
			par.AllocSize += nd.AllocSize
			if nd.Flags&FlagDir != 0 {
				par.DirCount += 1 + nd.DirCount
				par.FileCount += nd.FileCount
			} else {
				par.FileCount += 1
			}
			if nd.ModTime > par.ModTime {
				par.ModTime = nd.ModTime
			}
		}
	} else {
		order := make([]uint32, 0, n)
		stack := make([]uint32, 0, 256)
		visited := make([]bool, n)
		stack = append(stack, 0)
		visited[0] = true
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			order = append(order, cur)
			for ch := nodes[cur].FirstChild; ch != 0; ch = nodes[ch].NextSibling {
				if int(ch) < n && !visited[ch] {
					visited[ch] = true
					stack = append(stack, ch)
				}
			}
		}
		for i := len(order) - 1; i >= 1; i-- {
			idx := order[i]
			nd := &nodes[idx]
			if nd.Flags&FlagDeleted != 0 {
				continue
			}
			pIdx := nd.Parent
			if int(pIdx) >= n || pIdx == idx {
				continue
			}
			par := &nodes[pIdx]
			par.LogicalSize += nd.LogicalSize
			par.AllocSize += nd.AllocSize
			if nd.Flags&FlagDir != 0 {
				par.DirCount += 1 + nd.DirCount
				par.FileCount += nd.FileCount
			} else {
				par.FileCount += 1
			}
			if nd.ModTime > par.ModTime {
				par.ModTime = nd.ModTime
			}
		}
	}

	// 3. 零分配多核并行排序每个目录的直接子项（不同目录的子链表严格互斥，100% 零锁零竞争）
	nameBuf := t.NameBuf
	cmpChild := func(iIdx, jIdx uint32) int {
		a, b := &nodes[iIdx], &nodes[jIdx]
		if a.AllocSize != b.AllocSize {
			if a.AllocSize > b.AllocSize {
				return -1
			}
			return 1
		}
		if a.LogicalSize != b.LogicalSize {
			if a.LogicalSize > b.LogicalSize {
				return -1
			}
			return 1
		}
		aDir := a.Flags&FlagDir != 0
		bDir := b.Flags&FlagDir != 0
		if aDir != bDir {
			if aDir {
				return -1
			}
			return 1
		}
		return bytes.Compare(
			nameBuf[a.NameOff:a.NameOff+uint32(a.NameLen)],
			nameBuf[b.NameOff:b.NameOff+uint32(b.NameLen)],
		)
	}

	sortRange := func(start, end int) {
		childBuf := make([]uint32, 0, 256)
		for i := start; i < end; i++ {
			if nodes[i].Flags&FlagDir == 0 {
				continue
			}
			first := nodes[i].FirstChild
			if first == 0 {
				continue
			}
			second := nodes[first].NextSibling
			if second == 0 {
				continue // 单子项无需排序
			}
			// 快速路径：2 个子项直接一次比较
			if nodes[second].NextSibling == 0 {
				if cmpChild(first, second) > 0 {
					nodes[i].FirstChild = second
					nodes[second].NextSibling = first
					nodes[first].NextSibling = 0
				}
				continue
			}
			childBuf = childBuf[:0]
			for ch := first; ch != 0; ch = nodes[ch].NextSibling {
				childBuf = append(childBuf, ch)
			}
			slices.SortFunc(childBuf, cmpChild)
			nodes[i].FirstChild = childBuf[0]
			for k := 0; k < len(childBuf)-1; k++ {
				nodes[childBuf[k]].NextSibling = childBuf[k+1]
			}
			nodes[childBuf[len(childBuf)-1]].NextSibling = 0
		}
	}

	if n >= 32768 {
		workers := runtime.NumCPU()
		if workers > 8 {
			workers = 8
		}
		if workers < 2 {
			workers = 2
		}
		chunk := (n + workers - 1) / workers
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			lo := w * chunk
			if lo >= n {
				break
			}
			hi := lo + chunk
			if hi > n {
				hi = n
			}
			wg.Add(1)
			go func(a, b int) {
				defer wg.Done()
				sortRange(a, b)
			}(lo, hi)
		}
		wg.Wait()
	} else {
		sortRange(0, n)
	}

	t.TopFiles = t.ComputeTopFiles(200)
	t.RefreshAttributionDerived()
}

// RefreshDerived 重新计算大文件 Top 榜、按软件归属聚合与疑似残留列表
func (t *ScanTree) RefreshDerived(topFilesLimit int) {
	if t == nil || len(t.Nodes) == 0 {
		return
	}
	if topFilesLimit <= 0 {
		topFilesLimit = 200
	}
	t.TopFiles = t.ComputeTopFiles(topFilesLimit)
	t.RefreshAttributionDerived()
}

// RegisterHardlinkGroup 登记同一底层文件的所有硬链接节点下标，确保删除主计费路径时物理占用能无损过户给尚存链接
func (t *ScanTree) RegisterHardlinkGroup(indices []uint32) {
	if t == nil || len(indices) < 2 {
		return
	}
	t.RegisterFileLinks(indices, FileIdentity{})
}

// FindNodeByPath 根据完整路径在当前扫描树中快速定位节点下标（用于文件浏览操作后增量同步分析缓存）
func (t *ScanTree) FindNodeByPath(fullPath string) (uint32, bool) {
	if t == nil || len(t.Nodes) == 0 || fullPath == "" {
		return 0, false
	}
	isWSL := t.Target.Kind == TargetWSL
	root := t.RootPrefix
	var rel string
	if isWSL {
		cleanP := pathCleanWSL(fullPath)
		cleanR := pathCleanWSL(root)
		if cleanP == cleanR {
			return 0, true
		}
		if cleanR == "/" {
			rel = strings.TrimPrefix(cleanP, "/")
		} else if strings.HasPrefix(cleanP, cleanR+"/") {
			rel = cleanP[len(cleanR)+1:]
		} else {
			return 0, false
		}
		cur := uint32(0)
		for _, seg := range strings.Split(rel, "/") {
			if seg == "" {
				continue
			}
			found := false
			for ch := t.Nodes[cur].FirstChild; ch != 0; ch = t.Nodes[ch].NextSibling {
				if !t.Nodes[ch].IsDeleted() && string(t.NodeNameBytes(ch)) == seg {
					cur = ch
					found = true
					break
				}
			}
			if !found {
				return 0, false
			}
		}
		return cur, true
	}

	cleanP := filepath.Clean(strings.TrimSpace(fullPath))
	cleanR := filepath.Clean(strings.TrimSpace(root))
	if strings.EqualFold(cleanP, cleanR) {
		return 0, true
	}
	prefix := strings.TrimRight(cleanR, `\`) + `\`
	if !strings.HasPrefix(strings.ToLower(cleanP), strings.ToLower(prefix)) {
		return 0, false
	}
	rel = cleanP[len(prefix):]
	cur := uint32(0)
	for _, seg := range strings.Split(rel, `\`) {
		if seg == "" {
			continue
		}
		found := false
		for ch := t.Nodes[cur].FirstChild; ch != 0; ch = t.Nodes[ch].NextSibling {
			if !t.Nodes[ch].IsDeleted() && strings.EqualFold(t.NodeName(ch), seg) {
				cur = ch
				found = true
				break
			}
		}
		if !found {
			return 0, false
		}
	}
	return cur, true
}

func pathCleanWSL(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

// RefreshAttributionDerived 仅刷新软件归属聚合、疑似残留、O(1) 安全清理汇总与 VHDX 统计（跳过 300 万节点 TopFiles 重扫）
func (t *ScanTree) RefreshAttributionDerived() {
	if t == nil || len(t.Nodes) == 0 {
		return
	}
	t.AppAggregates = t.ComputeAppAggregates()
	t.Leftovers = t.ComputeLeftovers()
	t.SafeReclaimableBytes = t.ComputeSafeReclaimableBytes()
	t.RefreshVHDXSummary()
}

func (t *ScanTree) RefreshVHDXSummary() {
	if t == nil || t.VHDX == nil || t.Target.Kind != TargetWSL {
		return
	}
	v := t.VHDX
	v.VHDXPath, v.PhysicalBytes = t.Target.VHDXPath, t.Target.VHDXPhysical
	v.WSLTotalBytes, v.WSLFreeBytes = t.Target.TotalBytes, t.Target.FreeBytes
	v.LogicalUsedBytes = t.Target.UsedBytes
	v.ReclaimableBytes = 0
	if v.WSLTotalBytes > 0 && v.LogicalUsedBytes >= 0 && v.LogicalUsedBytes <= v.WSLTotalBytes {
		v.ReclaimableBytes = maxInt64(0, v.PhysicalBytes-v.LogicalUsedBytes)
	}
}

// ComputeSafeReclaimableBytes 基于 AttributedNodes 毫秒级汇总“可安全清理”物理占用（自动祖先去重，供 UI 每帧 O(1) 读取）
func (t *ScanTree) ComputeSafeReclaimableBytes() int64 {
	if t == nil || len(t.Nodes) == 0 || len(t.Attributions) == 0 {
		return 0
	}
	var sum int64
	visit := func(i uint32) {
		nd := t.Nodes[i]
		if nd.IsDeleted() || nd.AttrIdx < 0 || int(nd.AttrIdx) >= len(t.Attributions) {
			return
		}
		if t.Attributions[nd.AttrIdx].Safety != SafetySafe {
			return
		}
		cur := nd.Parent
		for guard := 0; cur != 0 && guard < 128; guard++ {
			pnd := t.Nodes[cur]
			if pnd.AttrIdx >= 0 && int(pnd.AttrIdx) < len(t.Attributions) && t.Attributions[pnd.AttrIdx].Safety == SafetySafe {
				return
			}
			p := pnd.Parent
			if p == cur || int(p) >= len(t.Nodes) {
				break
			}
			cur = p
		}
		sum += nd.AllocSize
	}
	if len(t.AttributedNodes) > 0 {
		for _, idx := range t.AttributedNodes {
			visit(idx)
		}
	} else {
		for i := uint32(1); int(i) < len(t.Nodes); i++ {
			if t.Nodes[i].AttrIdx >= 0 {
				visit(i)
			}
		}
	}
	return sum
}

// ChildrenOf 返回指定目录的所有未删除直接子节点，并按指定列排序
func (t *ScanTree) ChildrenOf(dirIdx uint32, sortCol SortColumn, sortAsc bool) []uint32 {
	if t == nil || int(dirIdx) >= len(t.Nodes) {
		return nil
	}
	var out []uint32
	for ch := t.Nodes[dirIdx].FirstChild; ch != 0; ch = t.Nodes[ch].NextSibling {
		if !t.Nodes[ch].IsDeleted() {
			out = append(out, ch)
		}
	}
	if len(out) <= 1 {
		return out
	}
	if sortCol == SortByAlloc && !sortAsc {
		return out
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := t.Nodes[out[i]], t.Nodes[out[j]]
		var cmp int
		switch sortCol {
		case SortByLogical:
			cmp = cmpInt64(a.LogicalSize, b.LogicalSize)
		case SortByFiles:
			cmp = cmpUint32(a.FileCount, b.FileCount)
		case SortByModTime:
			cmp = cmpInt64(a.ModTime, b.ModTime)
		case SortByName:
			cmp = strings.Compare(strings.ToLower(t.NodeName(out[i])), strings.ToLower(t.NodeName(out[j])))
		default:
			cmp = cmpInt64(a.AllocSize, b.AllocSize)
			if cmp == 0 {
				cmp = cmpInt64(a.LogicalSize, b.LogicalSize)
			}
		}
		if cmp == 0 {
			cmp = bytes.Compare(t.NodeNameBytes(out[i]), t.NodeNameBytes(out[j]))
		}
		if sortAsc {
			return cmp < 0
		}
		return cmp > 0
	})
	return out
}

// FlattenVisible 生成当前虚拟列表要渲染的扁平可见行切片（支持树展开、搜索、安全等级过滤与体积门槛）
func (t *ScanTree) FlattenVisible(
	rootIdx uint32,
	expanded map[uint32]bool,
	query string,
	safetyFilter SafetyFilter,
	minBytes int64,
	sortCol SortColumn,
	sortAsc bool,
	locale string,
	maxRows int,
) []FlatRow {
	if t == nil || len(t.Nodes) == 0 || int(rootIdx) >= len(t.Nodes) {
		return nil
	}
	if maxRows <= 0 {
		maxRows = 50000
	}
	q := strings.ToLower(strings.TrimSpace(query))
	hasFilter := q != "" || (safetyFilter != "" && safetyFilter != FilterSafetyAll) || minBytes > 0

	rootTotal := t.effectiveSize(rootIdx)
	if !hasFilter {
		rows := make([]FlatRow, 0, 256)
		var walk func(parent uint32, depth int)
		walk = func(parent uint32, depth int) {
			if len(rows) >= maxRows {
				return
			}
			pSize := t.effectiveSize(parent)
			children := t.ChildrenOf(parent, sortCol, sortAsc)
			for _, ch := range children {
				if len(rows) >= maxRows {
					return
				}
				nd := t.Nodes[ch]
				chSize := t.effectiveSize(ch)
				hasCh := nd.IsDir() && nd.FirstChild != 0
				isExp := hasCh && expanded[ch]
				rows = append(rows, FlatRow{
					NodeIdx:       ch,
					Depth:         depth,
					Expanded:      isExp,
					HasChildren:   hasCh,
					ParentPercent: safeRatio(chSize, pSize),
					RootPercent:   safeRatio(chSize, rootTotal),
				})
				if isExp {
					walk(ch, depth+1)
				}
			}
		}
		walk(rootIdx, 0)
		return rows
	}

	matched := make([]uint32, 0, 256)
	stack := []uint32{rootIdx}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for ch := t.Nodes[cur].FirstChild; ch != 0; ch = t.Nodes[ch].NextSibling {
			nd := t.Nodes[ch]
			if nd.IsDeleted() {
				continue
			}
			chSize := t.effectiveSize(ch)
			if minBytes > 0 && chSize < minBytes {
				continue
			}
			if t.matchesFilter(ch, q, safetyFilter, locale) {
				matched = append(matched, ch)
			}
			if nd.IsDir() && nd.FirstChild != 0 {
				stack = append(stack, ch)
			}
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		a, b := t.Nodes[matched[i]], t.Nodes[matched[j]]
		var cmp int
		switch sortCol {
		case SortByLogical:
			cmp = cmpInt64(a.LogicalSize, b.LogicalSize)
		case SortByFiles:
			cmp = cmpUint32(a.FileCount, b.FileCount)
		case SortByModTime:
			cmp = cmpInt64(a.ModTime, b.ModTime)
		case SortByName:
			cmp = strings.Compare(strings.ToLower(t.NodeName(matched[i])), strings.ToLower(t.NodeName(matched[j])))
		default:
			cmp = cmpInt64(a.AllocSize, b.AllocSize)
			if cmp == 0 {
				cmp = cmpInt64(a.LogicalSize, b.LogicalSize)
			}
		}
		if sortAsc {
			return cmp < 0
		}
		return cmp > 0
	})
	if len(matched) > maxRows {
		matched = matched[:maxRows]
	}
	rows := make([]FlatRow, 0, len(matched))
	for _, idx := range matched {
		nd := t.Nodes[idx]
		sz := t.effectiveSize(idx)
		pSz := t.effectiveSize(nd.Parent)
		rows = append(rows, FlatRow{
			NodeIdx:       idx,
			Depth:         0,
			Expanded:      false,
			HasChildren:   nd.IsDir() && nd.FirstChild != 0,
			ParentPercent: safeRatio(sz, pSz),
			RootPercent:   safeRatio(sz, rootTotal),
		})
	}
	return rows
}

func (t *ScanTree) matchesFilter(idx uint32, qLower string, safety SafetyFilter, locale string) bool {
	attr := t.NodeAttr(idx)
	if safety != "" && safety != FilterSafetyAll {
		if attr == nil {
			return false
		}
		switch safety {
		case FilterSafetySafe:
			if attr.Safety != SafetySafe {
				return false
			}
		case FilterSafetyReauth:
			if attr.Safety != SafetyReauth {
				return false
			}
		case FilterSafetyCaution:
			if attr.Safety != SafetyCaution {
				return false
			}
		}
	}
	if qLower == "" {
		return true
	}
	if strings.Contains(strings.ToLower(t.NodeName(idx)), qLower) {
		return true
	}
	if attr != nil {
		if strings.Contains(strings.ToLower(attr.LocalizedName(locale)), qLower) ||
			strings.Contains(strings.ToLower(attr.AppName), qLower) ||
			strings.Contains(strings.ToLower(attr.Vendor), qLower) ||
			strings.Contains(strings.ToLower(attr.Category), qLower) ||
			strings.Contains(strings.ToLower(attr.LocalizedNote(locale)), qLower) {
			return true
		}
	}
	return strings.Contains(strings.ToLower(t.FullPath(idx)), qLower)
}

func (t *ScanTree) effectiveSize(idx uint32) int64 {
	if int(idx) >= len(t.Nodes) {
		return 0
	}
	// 严格返回真实物理占用 AllocSize；合法的 0 B 稀疏/空文件绝不错误回退成 LogicalSize
	return t.Nodes[idx].AllocSize
}

// ComputeTopFiles 使用 O(N log K) 最小堆提取全盘物理占用最大的前 limit 个文件（严格按 AllocSize 降序，平局再比 LogicalSize）
func (t *ScanTree) ComputeTopFiles(limit int) []TopFileEntry {
	if t == nil || len(t.Nodes) == 0 || limit <= 0 {
		return nil
	}
	nodes := t.Nodes
	h := make(topFileMinHeap, 0, limit+1)
	better := func(a, b topFileCand) bool {
		if a.alloc != b.alloc {
			return a.alloc > b.alloc
		}
		return a.logic > b.logic
	}
	for i := uint32(1); int(i) < len(nodes); i++ {
		f := nodes[i].Flags
		if f&(FlagDir|FlagDeleted|FlagHardlink) != 0 {
			continue
		}
		al := nodes[i].AllocSize
		lg := nodes[i].LogicalSize
		if al <= 0 && lg <= 0 {
			continue
		}
		cand := topFileCand{idx: i, alloc: al, logic: lg}
		if len(h) < limit {
			heap.Push(&h, cand)
		} else if better(cand, h[0]) {
			h[0] = cand
			heap.Fix(&h, 0)
		}
	}
	sort.Slice(h, func(i, j int) bool {
		return better(h[i], h[j])
	})
	rootTotal := t.effectiveSize(0)
	out := make([]TopFileEntry, 0, len(h))
	for _, item := range h {
		nd := nodes[item.idx]
		out = append(out, TopFileEntry{
			NodeIdx:     item.idx,
			Name:        t.NodeName(item.idx),
			Path:        t.FullPath(item.idx),
			AllocSize:   nd.AllocSize,
			LogicalSize: nd.LogicalSize,
			ModTime:     nd.ModTime,
			RootPercent: safeRatio(nd.AllocSize, rootTotal),
			AttrIdx:     nd.AttrIdx,
		})
	}
	return out
}

// ComputeAppAggregates 按软件归属聚合目录占用（仅遍历已标注节点列表，毫秒级完成）
func (t *ScanTree) ComputeAppAggregates() []AppAggregate {
	if t == nil || len(t.Nodes) == 0 || len(t.Attributions) == 0 {
		return nil
	}
	byApp := make(map[string]*AppAggregate, 64)
	visit := func(i uint32) {
		nd := t.Nodes[i]
		if nd.IsDeleted() || nd.AttrIdx < 0 || int(nd.AttrIdx) >= len(t.Attributions) {
			return
		}
		attr := t.Attributions[nd.AttrIdx]
		if attr.AppID == "" {
			return
		}
		if t.hasAncestorWithAppID(i, attr.AppID) {
			return
		}
		agg, ok := byApp[attr.AppID]
		if !ok {
			agg = &AppAggregate{
				AppID: attr.AppID,
				Attr:  attr,
			}
			byApp[attr.AppID] = agg
		}
		agg.TotalAlloc += nd.AllocSize
		agg.TotalLogic += nd.LogicalSize
		if nd.IsDir() {
			agg.FolderCount++
			agg.FileCount += uint64(nd.FileCount)
		} else {
			agg.FileCount++
		}
		if attr.IsLeftover {
			agg.HasLeftover = true
		}
		if safetySeverity(attr.Safety) > safetySeverity(agg.Attr.Safety) {
			agg.Attr.Safety = attr.Safety
			if attr.Note != "" || len(attr.Notes) > 0 {
				agg.Attr.Note = attr.Note
				agg.Attr.Notes = attr.Notes
			}
		}
		if agg.Attr.ExeIconPath == "" && attr.ExeIconPath != "" {
			agg.Attr.ExeIconPath = attr.ExeIconPath
		}
		agg.TopPaths = append(agg.TopPaths, i)
	}

	if len(t.AttributedNodes) > 0 {
		for _, idx := range t.AttributedNodes {
			visit(idx)
		}
	} else {
		for i := uint32(1); int(i) < len(t.Nodes); i++ {
			if t.Nodes[i].AttrIdx >= 0 {
				visit(i)
			}
		}
	}

	rootTotal := t.effectiveSize(0)
	out := make([]AppAggregate, 0, len(byApp))
	for _, agg := range byApp {
		sort.Slice(agg.TopPaths, func(i, j int) bool {
			return t.effectiveSize(agg.TopPaths[i]) > t.effectiveSize(agg.TopPaths[j])
		})
		if len(agg.TopPaths) > 6 {
			agg.TopPaths = agg.TopPaths[:6]
		}
		agg.RootPercent = safeRatio(agg.TotalAlloc, rootTotal)
		out = append(out, *agg)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalAlloc != out[j].TotalAlloc {
			return out[i].TotalAlloc > out[j].TotalAlloc
		}
		return out[i].TotalLogic > out[j].TotalLogic
	})
	return out
}

func (t *ScanTree) hasAncestorWithAppID(idx uint32, appID string) bool {
	cur := t.Nodes[idx].Parent
	for guard := 0; cur != 0 && guard < 128; guard++ {
		nd := t.Nodes[cur]
		if nd.AttrIdx >= 0 && int(nd.AttrIdx) < len(t.Attributions) {
			if t.Attributions[nd.AttrIdx].AppID == appID {
				return true
			}
		}
		p := nd.Parent
		if p == cur || int(p) >= len(t.Nodes) {
			break
		}
		cur = p
	}
	return false
}

// ComputeLeftovers 收集所有标记为疑似卸载残留的目录并按占用降序排列
func (t *ScanTree) ComputeLeftovers() []LeftoverEntry {
	if t == nil || len(t.Nodes) == 0 || len(t.Attributions) == 0 {
		return nil
	}
	var out []LeftoverEntry
	visit := func(i uint32) {
		nd := t.Nodes[i]
		if nd.IsDeleted() || !nd.IsDir() || nd.AttrIdx < 0 || int(nd.AttrIdx) >= len(t.Attributions) {
			return
		}
		attr := t.Attributions[nd.AttrIdx]
		if !attr.IsLeftover || t.hasAncestorLeftover(i) {
			return
		}
		out = append(out, LeftoverEntry{
			NodeIdx:     i,
			Path:        t.FullPath(i),
			AllocSize:   nd.AllocSize,
			LogicalSize: nd.LogicalSize,
			FileCount:   nd.FileCount,
			ModTime:     nd.ModTime,
			Attr:        attr,
		})
	}
	if len(t.AttributedNodes) > 0 {
		for _, idx := range t.AttributedNodes {
			visit(idx)
		}
	} else {
		for i := uint32(1); int(i) < len(t.Nodes); i++ {
			if t.Nodes[i].AttrIdx >= 0 {
				visit(i)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AllocSize != out[j].AllocSize {
			return out[i].AllocSize > out[j].AllocSize
		}
		return out[i].LogicalSize > out[j].LogicalSize
	})
	return out
}

func (t *ScanTree) hasAncestorLeftover(idx uint32) bool {
	cur := t.Nodes[idx].Parent
	for guard := 0; cur != 0 && guard < 128; guard++ {
		nd := t.Nodes[cur]
		if nd.AttrIdx >= 0 && int(nd.AttrIdx) < len(t.Attributions) && t.Attributions[nd.AttrIdx].IsLeftover {
			return true
		}
		p := nd.Parent
		if p == cur || int(p) >= len(t.Nodes) {
			break
		}
		cur = p
	}
	return false
}

// resortParentChildren 局部重排单个目录的直接子链表以维持默认物理占用降序（删除或局部刷新后调用，亚毫秒级）
func (t *ScanTree) resortParentChildren(dirIdx uint32) {
	if t == nil || int(dirIdx) >= len(t.Nodes) || !t.Nodes[dirIdx].IsDir() {
		return
	}
	nodes := t.Nodes
	first := nodes[dirIdx].FirstChild
	if first == 0 || nodes[first].NextSibling == 0 {
		return
	}
	var children []uint32
	for ch := first; ch != 0; ch = nodes[ch].NextSibling {
		children = append(children, ch)
	}
	nameBuf := t.NameBuf
	slices.SortFunc(children, func(iIdx, jIdx uint32) int {
		a, b := nodes[iIdx], nodes[jIdx]
		if a.AllocSize != b.AllocSize {
			if a.AllocSize > b.AllocSize {
				return -1
			}
			return 1
		}
		if a.LogicalSize != b.LogicalSize {
			if a.LogicalSize > b.LogicalSize {
				return -1
			}
			return 1
		}
		aDir := a.Flags&FlagDir != 0
		bDir := b.Flags&FlagDir != 0
		if aDir != bDir {
			if aDir {
				return -1
			}
			return 1
		}
		return bytes.Compare(
			nameBuf[a.NameOff:a.NameOff+uint32(a.NameLen)],
			nameBuf[b.NameOff:b.NameOff+uint32(b.NameLen)],
		)
	})
	nodes[dirIdx].FirstChild = children[0]
	for k := 0; k < len(children)-1; k++ {
		nodes[children[k]].NextSibling = children[k+1]
	}
	nodes[children[len(children)-1]].NextSibling = 0
}

// MarkDeleted 删除成功后原地标记子树为已删除并沿祖先链即时扣减占用；
// 若被删硬链接为主计费路径且尚存在存活硬链接，自动将物理占用无损过户给尚存链接，并重排受影响父目录保持默认降序。
func (t *ScanTree) MarkDeleted(idx uint32) {
	if t == nil || idx == 0 || int(idx) >= len(t.Nodes) {
		return
	}
	target := &t.Nodes[idx]
	if target.IsDeleted() {
		return
	}
	t.Revision++
	deltaAlloc := target.AllocSize
	deltaLogic := target.LogicalSize
	deltaFiles := target.FileCount
	deltaDirs := target.DirCount
	if target.IsDir() {
		deltaDirs++
	} else {
		deltaFiles++
	}

	deletedNodes := make([]uint32, 0, 8)
	stack := []uint32{idx}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		t.Nodes[cur].Flags |= FlagDeleted
		deletedNodes = append(deletedNodes, cur)
		for ch := t.Nodes[cur].FirstChild; ch != 0; ch = t.Nodes[ch].NextSibling {
			if !t.Nodes[ch].IsDeleted() {
				stack = append(stack, ch)
			}
		}
	}

	affectedParents := make(map[uint32]bool, 16)
	cur := target.Parent
	for guard := 0; guard < 256; guard++ {
		if int(cur) >= len(t.Nodes) {
			break
		}
		par := &t.Nodes[cur]
		par.AllocSize = maxInt64(0, par.AllocSize-deltaAlloc)
		par.LogicalSize = maxInt64(0, par.LogicalSize-deltaLogic)
		if par.FileCount >= deltaFiles {
			par.FileCount -= deltaFiles
		} else {
			par.FileCount = 0
		}
		if par.DirCount >= deltaDirs {
			par.DirCount -= deltaDirs
		} else {
			par.DirCount = 0
		}
		affectedParents[cur] = true
		if cur == 0 {
			break
		}
		p := par.Parent
		if p == cur {
			break
		}
		cur = p
	}

	// 若被删节点包含硬链接主计费路径，且同组尚有存活链接，将物理占用转移给首个存活链接并回加其祖先链
	if len(t.HardlinkGroups) > 0 {
		for _, dIdx := range deletedNodes {
			dNode := t.Nodes[dIdx]
			if dNode.IsDir() || dNode.IsHardlink() || dNode.AllocSize <= 0 {
				continue
			}
			peers := t.HardlinkGroups[dIdx]
			if len(peers) < 2 {
				continue
			}
			var survivor uint32
			for _, peer := range peers {
				if peer != dIdx && int(peer) < len(t.Nodes) && !t.Nodes[peer].IsDeleted() {
					survivor = peer
					break
				}
			}
			if survivor == 0 {
				continue
			}
			transfer := dNode.AllocSize
			t.Nodes[survivor].Flags &^= FlagHardlink
			t.Nodes[survivor].AllocSize += transfer
			acur := t.Nodes[survivor].Parent
			for guard := 0; guard < 256; guard++ {
				if int(acur) >= len(t.Nodes) {
					break
				}
				t.Nodes[acur].AllocSize += transfer
				affectedParents[acur] = true
				if acur == 0 {
					break
				}
				p := t.Nodes[acur].Parent
				if p == acur {
					break
				}
				acur = p
			}
		}
	}

	// 重排全部占用发生变化的父目录子链，确保默认物理占用降序不破坏
	for pIdx := range affectedParents {
		t.resortParentChildren(pIdx)
	}

	t.RefreshDerived(200)
}

// ReplaceSubtree 使用单目录局部重扫结果无痛替换目标子树并更新祖先统计
func (t *ScanTree) ReplaceSubtree(idx uint32, sub *ScanTree) {
	if t == nil || sub == nil || len(sub.Nodes) == 0 || int(idx) >= len(t.Nodes) {
		return
	}
	t.Revision++
	if idx == 0 {
		t.Nodes = sub.Nodes
		t.NameBuf = sub.NameBuf
		t.Attributions = sub.Attributions
		t.AttributedNodes = sub.AttributedNodes
		t.HardlinkGroups = sub.HardlinkGroups
		t.HardlinkKeys = sub.HardlinkKeys
		t.RefreshDerived(200)
		return
	}

	oldLinks := t.hardlinkRecords(nil)
	old := t.Nodes[idx]
	oldAlloc := old.AllocSize
	oldLogic := old.LogicalSize
	oldFiles := old.FileCount
	oldDirs := old.DirCount

	stack := make([]uint32, 0, 32)
	for ch := old.FirstChild; ch != 0; ch = t.Nodes[ch].NextSibling {
		stack = append(stack, ch)
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		t.Nodes[cur].Flags |= FlagDeleted
		for ch := t.Nodes[cur].FirstChild; ch != 0; ch = t.Nodes[ch].NextSibling {
			if !t.Nodes[ch].IsDeleted() {
				stack = append(stack, ch)
			}
		}
	}

	baseNodeOff := uint32(len(t.Nodes))
	baseNameOff := uint32(len(t.NameBuf))
	t.NameBuf = append(t.NameBuf, sub.NameBuf...)

	mapIdx := func(subIdx uint32) uint32 {
		if subIdx == 0 {
			return idx
		}
		return baseNodeOff + subIdx - 1
	}

	t.Nodes[idx].FirstChild = 0
	if sub.Nodes[0].FirstChild != 0 {
		t.Nodes[idx].FirstChild = mapIdx(sub.Nodes[0].FirstChild)
	}
	t.Nodes[idx].AllocSize = sub.Nodes[0].AllocSize
	t.Nodes[idx].LogicalSize = sub.Nodes[0].LogicalSize
	t.Nodes[idx].FileCount = sub.Nodes[0].FileCount
	t.Nodes[idx].DirCount = sub.Nodes[0].DirCount
	t.Nodes[idx].ModTime = sub.Nodes[0].ModTime

	for k := uint32(1); int(k) < len(sub.Nodes); k++ {
		sn := sub.Nodes[k]
		sn.Parent = mapIdx(sn.Parent)
		if sn.FirstChild != 0 {
			sn.FirstChild = mapIdx(sn.FirstChild)
		}
		if sn.NextSibling != 0 {
			sn.NextSibling = mapIdx(sn.NextSibling)
		}
		sn.NameOff += baseNameOff
		sn.AttrIdx = -1
		t.Nodes = append(t.Nodes, sn)
	}

	diffAlloc := sub.Nodes[0].AllocSize - oldAlloc
	diffLogic := sub.Nodes[0].LogicalSize - oldLogic
	diffFiles := int64(sub.Nodes[0].FileCount) - int64(oldFiles)
	diffDirs := int64(sub.Nodes[0].DirCount) - int64(oldDirs)

	cur := t.Nodes[idx].Parent
	for guard := 0; guard < 256; guard++ {
		if int(cur) >= len(t.Nodes) {
			break
		}
		par := &t.Nodes[cur]
		par.AllocSize = maxInt64(0, par.AllocSize+diffAlloc)
		par.LogicalSize = maxInt64(0, par.LogicalSize+diffLogic)
		par.FileCount = uint32(maxInt64(0, int64(par.FileCount)+diffFiles))
		par.DirCount = uint32(maxInt64(0, int64(par.DirCount)+diffDirs))
		t.resortParentChildren(cur)
		if cur == 0 {
			break
		}
		p := par.Parent
		if p == cur {
			break
		}
		cur = p
	}
	t.resortParentChildren(idx)
	newLinks := sub.hardlinkRecords(func(id uint32) (uint32, bool) { return mapIdx(id), true })
	t.restoreHardlinks(append(oldLinks, newLinks...))
	t.RefreshDerived(200)
}

// RenameNode 原地更新已分析树中某个节点的名称（支持扫描根目录直接子项 parent==0），无需整盘重扫即可保持分析缓存同步。
func (t *ScanTree) RenameNode(idx uint32, newName string) bool {
	if t == nil || idx == 0 || int(idx) >= len(t.Nodes) || t.Nodes[idx].IsDeleted() || newName == "" {
		return false
	}
	t.Revision++
	nameOff := uint32(len(t.NameBuf))
	t.NameBuf = append(t.NameBuf, newName...)
	nameLen := len(newName)
	if nameLen > 0xFFFF {
		nameLen = 0xFFFF
	}
	t.Nodes[idx].NameOff = nameOff
	t.Nodes[idx].NameLen = uint16(nameLen)
	t.resortParentChildren(t.Nodes[idx].Parent)
	t.RefreshDerived(200)
	return true
}

func (t *ScanTree) RelocateRoot(newPath string) {
	if t == nil || len(t.Nodes) == 0 {
		return
	}
	t.Target = RelocatedFolderTarget(t.Target, newPath)
	t.RootPrefix = t.Target.Path
	t.Nodes[0].NameOff = uint32(len(t.NameBuf))
	t.Nodes[0].NameLen = uint16(len(t.RootPrefix))
	t.NameBuf = append(t.NameBuf, t.RootPrefix...)
	t.Revision++
	t.RefreshDerived(200)
}

// AddDirChild 在已分析树指定目录节点下原地追加一个空子目录（兼容 parentIdx==0），并同步祖先 DirCount。
func (t *ScanTree) AddDirChild(parentIdx uint32, name string, modTime int64) (uint32, bool) {
	if t == nil || int(parentIdx) >= len(t.Nodes) || !t.Nodes[parentIdx].IsDir() || t.Nodes[parentIdx].IsDeleted() || name == "" {
		return 0, false
	}
	t.Revision++
	idx := t.AddChild(parentIdx, name, FlagDir, modTime, 0, 0)
	cur := parentIdx
	for guard := 0; guard < 256; guard++ {
		if int(cur) >= len(t.Nodes) {
			break
		}
		t.Nodes[cur].DirCount++
		if cur == 0 {
			break
		}
		p := t.Nodes[cur].Parent
		if p == cur {
			break
		}
		cur = p
	}
	t.resortParentChildren(parentIdx)
	return idx, true
}

type topFileCand struct {
	idx   uint32
	alloc int64
	logic int64
}

type topFileMinHeap []topFileCand

func (h topFileMinHeap) Len() int { return len(h) }
func (h topFileMinHeap) Less(i, j int) bool {
	if h[i].alloc != h[j].alloc {
		return h[i].alloc < h[j].alloc
	}
	return h[i].logic < h[j].logic
}
func (h topFileMinHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *topFileMinHeap) Push(x any)   { *h = append(*h, x.(topFileCand)) }
func (h *topFileMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func safeRatio(part, total int64) float64 {
	if total <= 0 || part <= 0 {
		return 0
	}
	r := float64(part) / float64(total)
	if r > 1 {
		return 1
	}
	return r
}

func cmpInt64(a, b int64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func cmpUint32(a, b uint32) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func safetySeverity(s SafetyLevel) int {
	switch s {
	case SafetySystem:
		return 4
	case SafetyCaution:
		return 3
	case SafetyReauth:
		return 2
	case SafetySafe:
		return 1
	default:
		return 0
	}
}

func pickLocaleString(m map[string]string, locale string) string {
	if len(m) == 0 {
		return ""
	}
	if locale != "" {
		if v := strings.TrimSpace(m[locale]); v != "" {
			return v
		}
		if idx := strings.IndexByte(locale, '-'); idx > 0 {
			if v := strings.TrimSpace(m[locale[:idx]]); v != "" {
				return v
			}
		}
		if strings.HasPrefix(strings.ToLower(locale), "zh") {
			if v := strings.TrimSpace(m["zh-Hans"]); v != "" {
				return v
			}
		}
	}
	if v := strings.TrimSpace(m["en"]); v != "" {
		return v
	}
	if v := strings.TrimSpace(m["zh-Hans"]); v != "" {
		return v
	}
	for _, v := range m {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
