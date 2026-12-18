package compare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FolderProgress reports live folder scan and deep comparison counts to UI/CLI callers.
type FolderProgress struct {
	Stage        string // "scanning" | "comparing" | "building"
	BaseScanned  int64
	LeftScanned  int64
	RightScanned int64
	ContentDone  int64
	ContentTotal int64
}

// FolderNode represents one aligned row in a 2-way Folder Compare tree.
type FolderNode struct {
	Key        string        `json:"key"`
	RelPath    string        `json:"relPath"`
	Name       string        `json:"name"`
	Depth      int           `json:"depth"`
	IsDir      bool          `json:"isDir"`
	Left       *VFSEntry     `json:"left,omitempty"`
	Right      *VFSEntry     `json:"right,omitempty"`
	Status     DiffStatus    `json:"status"`
	Detail     string        `json:"detail,omitempty"` // e.g. "binary", "crc32", "rules", "version 1.2 vs 1.3"
	HasChild   bool          `json:"hasChild"`
	Children   []*FolderNode `json:"children,omitempty"`
	ChildDiffs int           `json:"childDiffs,omitempty"`
}

// FolderCompareStats aggregates folder comparison counts.
type FolderCompareStats struct {
	TotalFiles      int   `json:"totalFiles"`
	TotalDirs       int   `json:"totalDirs"`
	SameFiles       int   `json:"sameFiles"`
	DiffFiles       int   `json:"diffFiles"`
	Unimportant     int   `json:"unimportantFiles"`
	LeftNewerFiles  int   `json:"leftNewerFiles"`
	RightNewerFiles int   `json:"rightNewerFiles"`
	LeftOnlyFiles   int   `json:"leftOnlyFiles"`
	RightOnlyFiles  int   `json:"rightOnlyFiles"`
	LeftTotalBytes  int64 `json:"leftTotalBytes"`
	RightTotalBytes int64 `json:"rightTotalBytes"`
}

// FolderCompareResult holds the complete 2-way comparison tree and statistics.
type FolderCompareResult struct {
	LeftLabel  string             `json:"leftLabel"`
	RightLabel string             `json:"rightLabel"`
	Roots      []*FolderNode      `json:"roots"`
	Flat       []*FolderNode      `json:"flat"`
	Stats      FolderCompareStats `json:"stats"`
	Duration   time.Duration      `json:"duration"`
}

// CompareFolders compares two VFS trees concurrently using BC-compatible criteria and filters.
func CompareFolders(ctx context.Context, leftVFS, rightVFS VFS, criteria FolderCriteria, filterCfg FilterConfig) (*FolderCompareResult, error) {
	return CompareFoldersWithProgress(ctx, leftVFS, rightVFS, criteria, filterCfg, nil)
}

// CompareFoldersWithProgress compares two VFS trees concurrently while emitting throttled live progress.
func CompareFoldersWithProgress(ctx context.Context, leftVFS, rightVFS VFS, criteria FolderCriteria, filterCfg FilterConfig, onProgress func(FolderProgress)) (*FolderCompareResult, error) {
	started := time.Now()
	cf := CompileFilter(filterCfg)
	if criteria.ExpandArchives {
		if leftVFS != nil {
			expanded := expandTree(leftVFS)
			defer expanded.Close()
			leftVFS = expanded
		}
		if rightVFS != nil {
			expanded := expandTree(rightVFS)
			defer expanded.Close()
			rightVFS = expanded
		}
	}

	var (
		leftEntries  []VFSEntry
		rightEntries []VFSEntry
		leftErr      error
		rightErr     error
		wg           sync.WaitGroup
		leftCount    atomic.Int64
		rightCount   atomic.Int64
		lastEmitNS   atomic.Int64
	)
	emit := func(stage string, done, total int64, force bool) {
		if onProgress == nil {
			return
		}
		now := time.Now().UnixNano()
		if !force {
			prev := lastEmitNS.Load()
			if now-prev < int64(80*time.Millisecond) {
				return
			}
			if !lastEmitNS.CompareAndSwap(prev, now) {
				return
			}
		} else {
			lastEmitNS.Store(now)
		}
		onProgress(FolderProgress{
			Stage:        stage,
			LeftScanned:  leftCount.Load(),
			RightScanned: rightCount.Load(),
			ContentDone:  done,
			ContentTotal: total,
		})
	}
	emit("scanning", 0, 0, true)

	if leftVFS != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			leftErr = leftVFS.Walk(ctx, cf, criteria.FollowSymlinks, func(e VFSEntry) error {
				if err := checkRelative(e.RelPath); err != nil {
					return err
				}
				leftEntries = append(leftEntries, e)
				if leftCount.Add(1)%32 == 0 {
					emit("scanning", 0, 0, false)
				}
				return nil
			})
		}()
	}
	if rightVFS != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rightErr = rightVFS.Walk(ctx, cf, criteria.FollowSymlinks, func(e VFSEntry) error {
				if err := checkRelative(e.RelPath); err != nil {
					return err
				}
				rightEntries = append(rightEntries, e)
				if rightCount.Add(1)%32 == 0 {
					emit("scanning", 0, 0, false)
				}
				return nil
			})
		}()
	}
	wg.Wait()
	if leftErr != nil {
		return nil, fmt.Errorf("scan left: %w", leftErr)
	}
	if rightErr != nil {
		return nil, fmt.Errorf("scan right: %w", rightErr)
	}
	emit("scanning", 0, 0, true)

	type group struct{ left, right []*VFSEntry }
	groups := make(map[string]*group, len(leftEntries)+len(rightEntries))
	for side, entries := range [][]VFSEntry{leftEntries, rightEntries} {
		for i := range entries {
			e := &entries[i]
			rel := e.RelPath
			if criteria.FlattenFolders {
				if e.IsDir {
					continue
				}
				rel = e.Name
			}
			k := rel
			if side == 0 {
				k = cf.AlignKey(rel, criteria.AlignDifferentCase)
			} else if criteria.AlignDifferentCase {
				k = strings.ToLower(rel)
			}
			if groups[k] == nil {
				groups[k] = &group{}
			}
			g := groups[k]
			if side == 0 {
				g.left = append(g.left, e)
			} else {
				g.right = append(g.right, e)
			}
		}
	}
	allNodes := make([]*FolderNode, 0, len(groups))
	var needContent []*FolderNode
	for k, g := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		collision := len(g.left) > 1 || len(g.right) > 1
		// Never pair ambiguous names or discard duplicates. Each physical entry remains inspectable.
		count := 1
		if collision {
			count = len(g.left) + len(g.right)
		}
		for i := 0; i < count; i++ {
			var l, r *VFSEntry
			if !collision {
				if len(g.left) > 0 {
					l = g.left[0]
				}
				if len(g.right) > 0 {
					r = g.right[0]
				}
			} else if i < len(g.left) {
				l = g.left[i]
			} else {
				r = g.right[i-len(g.left)]
			}
			e := l
			if e == nil {
				e = r
			}
			n := &FolderNode{Key: fmt.Sprintf("%d:%s", i, k), RelPath: e.RelPath, Name: e.Name, IsDir: e.IsDir, Left: l, Right: r}
			switch {
			case collision:
				n.Status, n.Detail = StatusConflict, "ambiguous alignment"
			case l != nil && r != nil && l.IsDir != r.IsDir:
				n.Status, n.Detail = StatusConflict, "file/directory conflict"
				n.IsDir = true
			case e.IsSymlink || (r != nil && r.IsSymlink):
				n.Status, n.Detail = StatusConflict, "link"
			case l == nil:
				n.Status = StatusRightOnly
			case r == nil:
				n.Status = StatusLeftOnly
			case e.IsDir:
				n.Status = StatusSame
			default:
				status, detail, deep := classifyFilePairQuick(l, r, criteria)
				n.Status, n.Detail = status, detail
				if deep {
					needContent = append(needContent, n)
				}
			}
			allNodes = append(allNodes, n)
		}
	}
	// Execute content / PE version comparison concurrently with bounded worker pool.
	if len(needContent) > 0 {
		totalDeep := int64(len(needContent))
		var deepDone atomic.Int64
		emit("comparing", 0, totalDeep, true)
		workers := runtime.NumCPU()
		if workers > 8 {
			workers = 8
		}
		if workers < 2 {
			workers = 2
		}
		jobs := make(chan *FolderNode, len(needContent))
		for _, n := range needContent {
			jobs <- n
		}
		close(jobs)
		var cwg sync.WaitGroup
		for i := 0; i < workers; i++ {
			cwg.Add(1)
			go func() {
				defer cwg.Done()
				for node := range jobs {
					if ctx.Err() != nil {
						return
					}
					status, detail := compareFilePairDeep(ctx, leftVFS, rightVFS, node.Left, node.Right, criteria)
					node.Status = status
					node.Detail = detail
					done := deepDone.Add(1)
					emit("comparing", done, totalDeep, false)
				}
			}()
		}
		cwg.Wait()
		emit("comparing", deepDone.Load(), totalDeep, true)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	emit("building", 0, 0, true)

	// Build hierarchical tree (or flat list when FlattenFolders is enabled).
	var roots []*FolderNode
	if criteria.FlattenFolders {
		sortFolderNodes(allNodes)
		roots = allNodes
	} else {
		roots = assembleFolderTree(allNodes, filterCfg.ExcludeEmptyDirs, criteria.AlignDifferentCase)
	}

	var stats FolderCompareStats
	var flat []*FolderNode
	var collect func(nodes []*FolderNode, depth int)
	collect = func(nodes []*FolderNode, depth int) {
		for _, n := range nodes {
			n.Depth = depth
			flat = append(flat, n)
			if n.IsDir {
				stats.TotalDirs++
				collect(n.Children, depth+1)
			} else {
				stats.TotalFiles++
				if n.Left != nil {
					stats.LeftTotalBytes += n.Left.Size
				}
				if n.Right != nil {
					stats.RightTotalBytes += n.Right.Size
				}
				switch n.Status {
				case StatusSame:
					stats.SameFiles++
				case StatusUnimportant:
					stats.Unimportant++
				case StatusLeftNewer:
					stats.LeftNewerFiles++
					stats.DiffFiles++
				case StatusRightNewer:
					stats.RightNewerFiles++
					stats.DiffFiles++
				case StatusLeftOnly:
					stats.LeftOnlyFiles++
				case StatusRightOnly:
					stats.RightOnlyFiles++
				default:
					stats.DiffFiles++
				}
			}
		}
	}
	collect(roots, 0)

	res := &FolderCompareResult{
		Roots:    roots,
		Flat:     flat,
		Stats:    stats,
		Duration: time.Since(started),
	}
	if leftVFS != nil {
		res.LeftLabel = leftVFS.RootLabel()
	}
	if rightVFS != nil {
		res.RightLabel = rightVFS.RootLabel()
	}
	return res, nil
}

func classifyFilePairQuick(l, r *VFSEntry, criteria FolderCriteria) (DiffStatus, string, bool) {
	if l != nil && r == nil {
		return StatusLeftOnly, "", false
	}
	if l == nil && r != nil {
		return StatusRightOnly, "", false
	}
	if l == nil && r == nil {
		return StatusSame, "", false
	}

	// Version comparison or deep content comparison overrides quick checks.
	if criteria.CompareVersion && (isVersionBinary(l.Name) || isVersionBinary(r.Name)) {
		return StatusDiff, "version", true
	}
	if criteria.ContentMode != ContentNone && criteria.ContentMode != "" {
		// Fast path for binary/crc/sha256: different size implies content differs (except rules-based text compare).
		if criteria.ContentMode != ContentRules && l.Size != r.Size {
			return newerOrDiff(l, r, criteria), string(criteria.ContentMode) + " (size)", false
		}
		if criteria.ContentMode == ContentCRC32 && l.HasCRC && r.HasCRC {
			if l.CRC32 == r.CRC32 {
				return StatusSame, "crc32", false
			}
			return newerOrDiff(l, r, criteria), "crc32", false
		}
		if criteria.ContentMode == ContentSHA256 && l.SHA256 != "" && r.SHA256 != "" {
			if l.SHA256 == r.SHA256 {
				return StatusSame, "sha256", false
			}
			return newerOrDiff(l, r, criteria), "sha256", false
		}
		return StatusDiff, string(criteria.ContentMode), true
	}

	// Quick metadata criteria.
	if criteria.CompareCase && l.Name != r.Name {
		return StatusDiff, "case", false
	}
	if criteria.CompareSize && l.Size != r.Size {
		return newerOrDiff(l, r, criteria), "size", false
	}
	if criteria.CompareTimestamp {
		cmp := compareTimestamps(l.ModTime, r.ModTime, criteria)
		if cmp > 0 {
			return StatusLeftNewer, "timestamp", false
		}
		if cmp < 0 {
			return StatusRightNewer, "timestamp", false
		}
	}
	if criteria.CompareAttributes && (l.ReadOnly != r.ReadOnly || l.Hidden != r.Hidden || l.System != r.System) {
		return StatusDiff, "attributes", false
	}
	return StatusSame, "", false
}

func newerOrDiff(l, r *VFSEntry, criteria FolderCriteria) DiffStatus {
	cmp := compareTimestamps(l.ModTime, r.ModTime, criteria)
	if cmp > 0 {
		return StatusLeftNewer
	}
	if cmp < 0 {
		return StatusRightNewer
	}
	return StatusDiff
}

// compareTimestamps returns +1 if left is newer, -1 if right is newer, 0 if equal within tolerance/DST/TZ rules.
func compareTimestamps(lt, rt time.Time, criteria FolderCriteria) int {
	if lt.IsZero() && rt.IsZero() {
		return 0
	}
	diffSec := lt.Sub(rt).Seconds()
	absSec := math.Abs(diffSec)
	tol := float64(max(0, criteria.TimestampToleranceS))
	if absSec <= tol {
		return 0
	}
	if criteria.IgnoreDST {
		// Exact 1-hour (3600s) offset within tolerance is treated as equal.
		if math.Abs(absSec-3600) <= tol {
			return 0
		}
	}
	if criteria.IgnoreTimezone {
		// Exact whole-hour offset up to ±24h within tolerance is treated as equal.
		rem := math.Mod(absSec, 3600)
		if absSec <= 24*3600+tol && (rem <= tol || 3600-rem <= tol) {
			return 0
		}
	}
	if diffSec > 0 {
		return 1
	}
	return -1
}

func compareFilePairDeep(ctx context.Context, leftVFS, rightVFS VFS, l, r *VFSEntry, criteria FolderCriteria) (DiffStatus, string) {
	if criteria.CompareVersion && (isVersionBinary(l.Name) || isVersionBinary(r.Name)) {
		lb, lerr := leftVFS.ReadAll(ctx, l.RelPath, 0)
		rb, rerr := rightVFS.ReadAll(ctx, r.RelPath, 0)
		if lerr == nil && rerr == nil {
			lv := ParseBinaryVersionBytes(l.Name, lb)
			rv := ParseBinaryVersionBytes(r.Name, rb)
			if lv.FileVersion != "" || rv.FileVersion != "" {
				if lv.FileVersion == rv.FileVersion && lv.ProductVersion == rv.ProductVersion {
					return StatusSame, "v" + lv.FileVersion
				}
				return newerOrDiff(l, r, criteria), fmt.Sprintf("v%s vs v%s", lv.FileVersion, rv.FileVersion)
			}
		}
	}

	switch criteria.ContentMode {
	case ContentRules:
		lb, lerr := leftVFS.ReadAll(ctx, l.RelPath, 0)
		rb, rerr := rightVFS.ReadAll(ctx, r.RelPath, 0)
		if lerr != nil || rerr != nil {
			return StatusError, "read error"
		}
		lText, _ := ExtractDocumentText(l.Name, lb, criteria.TextRules.LeftEncoding)
		rText, _ := ExtractDocumentText(r.Name, rb, criteria.TextRules.RightEncoding)
		diff := DiffTextForFile(l.Name, lText, rText, criteria.TextRules)
		if diff.Stats.ImportantDiffs == 0 && diff.Stats.UnimportantDiffs == 0 {
			return StatusSame, "rules"
		}
		if diff.Stats.ImportantDiffs == 0 && diff.Stats.UnimportantDiffs > 0 {
			return StatusUnimportant, "rules (unimportant)"
		}
		return newerOrDiff(l, r, criteria), "rules"
	case ContentCRC32:
		var lerr, rerr error
		lc, rc := l.CRC32, r.CRC32
		if !l.HasCRC {
			lc, lerr = streamCRC32(ctx, leftVFS, l.RelPath)
		}
		if !r.HasCRC {
			rc, rerr = streamCRC32(ctx, rightVFS, r.RelPath)
		}
		if lerr != nil || rerr != nil {
			return StatusError, "read error"
		}
		l.CRC32, l.HasCRC = lc, true
		r.CRC32, r.HasCRC = rc, true
		if lc == rc {
			return StatusSame, fmt.Sprintf("crc:%08x", lc)
		}
		return newerOrDiff(l, r, criteria), fmt.Sprintf("crc:%08x!=%08x", lc, rc)
	case ContentSHA256:
		var lerr, rerr error
		lh, rh := l.SHA256, r.SHA256
		if lh == "" {
			lh, lerr = streamSHA256(ctx, leftVFS, l.RelPath)
		}
		if rh == "" {
			rh, rerr = streamSHA256(ctx, rightVFS, r.RelPath)
		}
		if lerr != nil || rerr != nil {
			return StatusError, "read error"
		}
		l.SHA256 = lh
		r.SHA256 = rh
		if lh == rh {
			return StatusSame, "sha256"
		}
		return newerOrDiff(l, r, criteria), "sha256"
	default: // ContentBinary
		eq, err := streamBinaryEqual(ctx, leftVFS, l.RelPath, rightVFS, r.RelPath)
		if err != nil {
			return StatusError, "read error"
		}
		if eq {
			return StatusSame, "binary"
		}
		return newerOrDiff(l, r, criteria), "binary"
	}
}

func streamBinaryEqual(ctx context.Context, lv VFS, lp string, rv VFS, rp string) (bool, error) {
	lr, err := lv.Open(ctx, lp)
	if err != nil {
		return false, err
	}
	defer lr.Close()
	rr, err := rv.Open(ctx, rp)
	if err != nil {
		return false, err
	}
	defer rr.Close()

	const chunk = 64 * 1024
	b1 := make([]byte, chunk)
	b2 := make([]byte, chunk)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n1, e1 := io.ReadFull(lr, b1)
		n2, e2 := io.ReadFull(rr, b2)
		if e1 != nil && e1 != io.EOF && e1 != io.ErrUnexpectedEOF {
			return false, e1
		}
		if e2 != nil && e2 != io.EOF && e2 != io.ErrUnexpectedEOF {
			return false, e2
		}
		if n1 != n2 || !bytes.Equal(b1[:n1], b2[:n2]) {
			return false, nil
		}
		if (e1 == io.EOF || e1 == io.ErrUnexpectedEOF) && (e2 == io.EOF || e2 == io.ErrUnexpectedEOF) {
			return true, nil
		}

	}
}

func streamCRC32(ctx context.Context, v VFS, relPath string) (uint32, error) {
	rc, err := v.Open(ctx, relPath)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	h := crc32.NewIEEE()
	if _, err := io.Copy(h, contextReader{ctx, rc}); err != nil {
		return 0, err
	}
	return h.Sum32(), nil
}

func streamSHA256(ctx context.Context, v VFS, relPath string) (string, error) {
	rc, err := v.Open(ctx, relPath)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, contextReader{ctx, rc}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func assembleFolderTree(all []*FolderNode, excludeEmptyDirs, fold bool) []*FolderNode {
	dirKey := func(s string) string {
		if fold {
			return strings.ToLower(s)
		}
		return s
	}
	dirByRel := map[string]*FolderNode{}
	for _, n := range all {
		if n.IsDir {
			dirByRel[dirKey(n.RelPath)] = n
		}
	}
	var ensureParent func(rel string) *FolderNode
	ensureParent = func(rel string) *FolderNode {
		parentRel := path.Dir(rel)
		if parentRel == "." || parentRel == "/" || parentRel == "" {
			return nil
		}
		lk := dirKey(parentRel)
		if existing, ok := dirByRel[lk]; ok {
			return existing
		}
		created := &FolderNode{
			Key:     "d:" + lk,
			RelPath: parentRel,
			Name:    path.Base(parentRel),
			IsDir:   true,
			Status:  StatusSame,
		}
		dirByRel[lk] = created
		if gp := ensureParent(parentRel); gp != nil {
			gp.Children = append(gp.Children, created)
			gp.HasChild = true
		}
		return created
	}

	var roots []*FolderNode
	seen := map[*FolderNode]bool{}
	for _, n := range all {
		parent := ensureParent(n.RelPath)
		if parent == nil {
			if !seen[n] {
				roots = append(roots, n)
				seen[n] = true
			}
		} else {
			parent.Children = append(parent.Children, n)
			parent.HasChild = true
		}
	}
	// Ensure synthesized root dirs are also added to roots.
	for _, d := range dirByRel {
		if path.Dir(d.RelPath) == "." && !seen[d] {
			roots = append(roots, d)
			seen[d] = true
		}
	}

	var finalize func(nodes []*FolderNode) ([]*FolderNode, DiffStatus, int)
	finalize = func(nodes []*FolderNode) ([]*FolderNode, DiffStatus, int) {
		sortFolderNodes(nodes)
		out := make([]*FolderNode, 0, len(nodes))
		aggStatus := StatusSame
		totalDiffs := 0
		for _, n := range nodes {
			if n.IsDir {
				children, childSt, childDiffs := finalize(n.Children)
				n.Children = children
				n.HasChild = len(children) > 0
				n.ChildDiffs = childDiffs
				if excludeEmptyDirs && len(children) == 0 {
					continue
				}
				if n.Left != nil && n.Right != nil && n.Status != StatusConflict && childSt != StatusSame {
					n.Status = childSt
					if childSt == StatusLeftOnly || childSt == StatusRightOnly {
						n.Status = StatusDiff
					}
				}
				if n.Status != StatusSame {
					totalDiffs += max(1, childDiffs)
				}
			} else if n.Status != StatusSame {
				totalDiffs++
			}
			aggStatus = mergeFolderStatus(aggStatus, n.Status)
			out = append(out, n)
		}
		return out, aggStatus, totalDiffs
	}

	roots, _, _ = finalize(roots)
	return roots
}

func mergeFolderStatus(a, b DiffStatus) DiffStatus {
	if b == StatusSame {
		return a
	}
	if a == StatusSame {
		return b
	}
	if a == b {
		return a
	}
	if a == StatusConflict || b == StatusConflict {
		return StatusConflict
	}
	if a == StatusUnimportant && b != StatusUnimportant {
		return b
	}
	if b == StatusUnimportant && a != StatusUnimportant {
		return a
	}
	return StatusDiff
}

func sortFolderNodes(nodes []*FolderNode) {
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].IsDir != nodes[j].IsDir {
			return nodes[i].IsDir
		}
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
}

// FilterVisibleFolderNodes flattens the folder tree honoring expand state, DisplayFilter, and text search query.
func FilterVisibleFolderNodes(roots []*FolderNode, expanded map[string]bool, display DisplayFilter, query string) []*FolderNode {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []*FolderNode

	var matchesStatus func(st DiffStatus) bool
	matchesStatus = func(st DiffStatus) bool {
		switch display {
		case DisplayDiffs:
			return st != StatusSame
		case DisplayImportantDiffs:
			return st != StatusSame && st != StatusUnimportant
		case DisplaySame:
			return st == StatusSame
		case DisplayOrphans:
			return st == StatusLeftOnly || st == StatusRightOnly
		case DisplayNoOrphans:
			return st != StatusLeftOnly && st != StatusRightOnly
		case DisplayDiffsNoOrphans:
			return st != StatusSame && st != StatusLeftOnly && st != StatusRightOnly
		case DisplayLeftNewer:
			return st == StatusLeftNewer
		case DisplayRightNewer:
			return st == StatusRightNewer
		case DisplayLeftOrphans:
			return st == StatusLeftOnly
		case DisplayRightOrphans:
			return st == StatusRightOnly
		default:
			return true
		}
	}

	var hasMatchingDescendant func(n *FolderNode) bool
	hasMatchingDescendant = func(n *FolderNode) bool {
		if !n.IsDir {
			if !matchesStatus(n.Status) {
				return false
			}
			if q != "" && !strings.Contains(strings.ToLower(n.RelPath), q) {
				return false
			}
			return true
		}
		if q != "" && strings.Contains(strings.ToLower(n.RelPath), q) && matchesStatus(n.Status) {
			return true
		}
		for _, ch := range n.Children {
			if hasMatchingDescendant(ch) {
				return true
			}
		}
		return len(n.Children) == 0 && matchesStatus(n.Status) && (q == "" || strings.Contains(strings.ToLower(n.RelPath), q))
	}

	var walk func(nodes []*FolderNode)
	walk = func(nodes []*FolderNode) {
		for _, n := range nodes {
			if !hasMatchingDescendant(n) {
				continue
			}
			out = append(out, n)
			if n.IsDir && len(n.Children) > 0 {
				isExp := true
				if expanded != nil {
					if v, ok := expanded[n.RelPath]; ok {
						isExp = v
					}
				}
				if q != "" || isExp {
					walk(n.Children)
				}
			}
		}
	}
	walk(roots)
	return out
}

// --- Folder Operations (Copy / Move / Delete / Touch / Batch Rename) ---

// CopyVFSItem recursively copies relPath (file or directory) from src to dst preserving modTime and mode.
func CopyVFSItem(ctx context.Context, src, dst VFS, relPath string) error {
	return transferItem(ctx, src, dst, relPath, false, true)
}

// MoveVFSItem copies relPath from src to dst then removes it from src.
func MoveVFSItem(ctx context.Context, src, dst VFS, relPath string, useRecycleBin bool) error {
	return transferItem(ctx, src, dst, relPath, true, useRecycleBin)
}

// TouchVFSItem sets modification timestamp of relPath on vfs.
func TouchVFSItem(ctx context.Context, v VFS, relPath string, modTime time.Time) error {
	if v == nil || v.ReadOnly() {
		return fmt.Errorf("target VFS is read-only")
	}
	return v.Chtimes(ctx, relPath, modTime)
}

// CopyItemsToFolder exports selected relative paths from src into a standalone local target folder preserving tree layout (BC "Copy to Folder").
func CopyItemsToFolder(ctx context.Context, src VFS, relPaths []string, destDir string) (int, error) {
	if src == nil {
		return 0, fmt.Errorf("source VFS is nil")
	}
	dst := NewLocalVFS(destDir)
	copied := 0
	for _, rel := range relPaths {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		if err := CopyVFSItem(ctx, src, dst, rel); err != nil {
			return copied, err
		}
		copied++
	}
	return copied, nil
}

// BatchRenameRule configures Beyond Compare-style batch filename renaming.
type BatchRenameRule struct {
	Find        string `json:"find"`
	Replace     string `json:"replace"`
	Regex       bool   `json:"regex"`
	CaseMode    string `json:"caseMode"` // keep | lower | upper
	Prefix      string `json:"prefix"`
	Suffix      string `json:"suffix"`
	NumberStart int    `json:"numberStart"` // >0 appends sequential index
}

// BatchRenamePreviewItem previews a single rename operation.
type BatchRenamePreviewItem struct {
	OldRel  string `json:"oldRel"`
	NewRel  string `json:"newRel"`
	Changed bool   `json:"changed"`
}

// PreviewBatchRename computes new paths for selected relative paths without touching disk.
func PreviewBatchRename(relPaths []string, rule BatchRenameRule) ([]BatchRenamePreviewItem, error) {
	var re *regexp.Regexp
	var err error
	if rule.Regex && rule.Find != "" {
		re, err = regexp.Compile(rule.Find)
		if err != nil {
			return nil, fmt.Errorf("invalid regex: %w", err)
		}
	}
	out := make([]BatchRenamePreviewItem, 0, len(relPaths))
	for idx, oldRel := range relPaths {
		norm := normalizeRel(oldRel)
		dir := path.Dir(norm)
		base := path.Base(norm)
		ext := path.Ext(base)
		stem := strings.TrimSuffix(base, ext)

		nextName := base
		if rule.Find != "" {
			if re != nil {
				nextName = re.ReplaceAllString(nextName, rule.Replace)
			} else {
				nextName = strings.ReplaceAll(nextName, rule.Find, rule.Replace)
			}
			ext = path.Ext(nextName)
			stem = strings.TrimSuffix(nextName, ext)
		}
		if rule.Prefix != "" {
			stem = rule.Prefix + stem
		}
		if rule.Suffix != "" {
			stem = stem + rule.Suffix
		}
		if rule.NumberStart > 0 {
			stem = fmt.Sprintf("%s_%03d", stem, rule.NumberStart+idx)
		}
		nextName = stem + ext
		switch rule.CaseMode {
		case "lower":
			nextName = strings.ToLower(nextName)
		case "upper":
			nextName = strings.ToUpper(nextName)
		}
		newRel := nextName
		if dir != "." && dir != "" {
			newRel = dir + "/" + nextName
		}
		out = append(out, BatchRenamePreviewItem{
			OldRel:  norm,
			NewRel:  newRel,
			Changed: norm != newRel,
		})
	}
	return out, nil
}

// ApplyBatchRename executes a previewed batch rename on vfs.
func ApplyBatchRename(ctx context.Context, v VFS, items []BatchRenamePreviewItem) (int, error) {
	if v == nil || v.ReadOnly() {
		return 0, fmt.Errorf("target VFS is read-only")
	}
	if err := validateRenameTargets(ctx, v, items); err != nil {
		return 0, err
	}
	var done []BatchRenamePreviewItem
	rollback := func(cause error) (int, error) {
		var failures []error
		failures = append(failures, cause)
		remaining := len(done)
		for i := len(done) - 1; i >= 0; i-- {
			it := done[i]
			if err := v.Rename(context.WithoutCancel(ctx), it.NewRel, it.OldRel); err != nil {
				failures = append(failures, err)
			} else {
				remaining--
			}
		}
		return remaining, errors.Join(failures...)
	}
	for _, it := range items {
		if !it.Changed {
			continue
		}
		if err := ctx.Err(); err != nil {
			return rollback(err)
		}
		if err := v.Rename(ctx, it.OldRel, it.NewRel); err != nil {
			return rollback(err)
		}
		done = append(done, it)
	}
	return len(done), nil
}
