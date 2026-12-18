package compare

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// MergeResolution defines the chosen output action for one entry in 3-Way Folder Merge.
type MergeResolution string

const (
	MergeAuto            MergeResolution = "auto"
	MergeTakeLeft        MergeResolution = "take_left"
	MergeTakeRight       MergeResolution = "take_right"
	MergeTakeBase        MergeResolution = "take_base"
	MergeDeleteOut       MergeResolution = "delete"
	MergeResolveText3Way MergeResolution = "merge_text"
	MergeSkip            MergeResolution = "skip"
)

// FolderMergeEntry represents one aligned relative path across Left, Center (Base), Right, and Output.
type FolderMergeEntry struct {
	RelPath    string          `json:"relPath"`
	Name       string          `json:"name"`
	IsDir      bool            `json:"isDir"`
	Left       *VFSEntry       `json:"left,omitempty"`
	Base       *VFSEntry       `json:"base,omitempty"`
	Right      *VFSEntry       `json:"right,omitempty"`
	Status     DiffStatus      `json:"status"`
	Resolution MergeResolution `json:"resolution"`
	Detail     string          `json:"detail,omitempty"`
}

// FolderMergeStats summarizes 3-Way Folder Merge outcomes.
type FolderMergeStats struct {
	Total        int `json:"total"`
	Same         int `json:"same"`
	LeftChanged  int `json:"leftChanged"`
	RightChanged int `json:"rightChanged"`
	BothSame     int `json:"bothSame"`
	Conflicts    int `json:"conflicts"`
	Mergeable    int `json:"mergeable"`
}

// FolderMergeResult holds the complete 3-way folder merge plan.
type FolderMergeResult struct {
	LeftLabel   string              `json:"leftLabel"`
	BaseLabel   string              `json:"baseLabel"`
	RightLabel  string              `json:"rightLabel"`
	OutputLabel string              `json:"outputLabel"`
	Entries     []*FolderMergeEntry `json:"entries"`
	Stats       FolderMergeStats    `json:"stats"`
	Duration    time.Duration       `json:"duration"`
}

// AnalyzeFolderMerge compares Left, Base (Center), and Right trees to build a 3-Way Folder Merge plan.
func AnalyzeFolderMerge(ctx context.Context, leftVFS, baseVFS, rightVFS VFS, criteria FolderCriteria, filterCfg FilterConfig) (*FolderMergeResult, error) {
	return AnalyzeFolderMergeWithProgress(ctx, leftVFS, baseVFS, rightVFS, criteria, filterCfg, nil)
}
func AnalyzeFolderMergeWithProgress(ctx context.Context, leftVFS, baseVFS, rightVFS VFS, criteria FolderCriteria, filterCfg FilterConfig, notify func(FolderProgress)) (*FolderMergeResult, error) {
	started := time.Now()
	cf := CompileFilter(filterCfg)
	var mu sync.Mutex
	pr := FolderProgress{Stage: "scanning"}
	last := time.Time{}
	emit := func(stage string, side int, done, total int, force bool) {
		if notify == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch side {
		case 0:
			pr.LeftScanned++
		case 1:
			pr.BaseScanned++
		case 2:
			pr.RightScanned++
		}
		if !force && time.Since(last) < 80*time.Millisecond {
			return
		}
		last = time.Now()
		pr.Stage = stage
		pr.ContentDone = int64(done)
		pr.ContentTotal = int64(total)
		notify(pr)
	}
	emit("scanning", -1, 0, 0, true)

	var (
		lMap = map[string]VFSEntry{}
		bMap = map[string]VFSEntry{}
		rMap = map[string]VFSEntry{}
		lErr error
		bErr error
		rErr error
		wg   sync.WaitGroup
	)
	walkInto := func(side int, v VFS, dst map[string]VFSEntry, errOut *error) {
		if v == nil {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			*errOut = v.Walk(ctx, cf, criteria.FollowSymlinks, func(e VFSEntry) error {
				k := e.RelPath
				if criteria.AlignDifferentCase {
					k = strings.ToLower(k)
				}
				if err := checkRelative(e.RelPath); err != nil {
					return err
				}
				if _, found := dst[k]; found {
					return fmt.Errorf("ambiguous path %s", e.RelPath)
				}
				dst[k] = e
				emit("scanning", side, 0, 0, false)
				return nil
			})
		}()
	}
	walkInto(0, leftVFS, lMap, &lErr)
	walkInto(1, baseVFS, bMap, &bErr)
	walkInto(2, rightVFS, rMap, &rErr)
	wg.Wait()
	if lErr != nil {
		return nil, fmt.Errorf("scan left: %w", lErr)
	}
	if bErr != nil {
		return nil, fmt.Errorf("scan base: %w", bErr)
	}
	if rErr != nil {
		return nil, fmt.Errorf("scan right: %w", rErr)
	}

	emit("scanning", -1, 0, 0, true)
	keysSet := make(map[string]struct{}, len(lMap)+len(bMap)+len(rMap))
	for k := range lMap {
		keysSet[k] = struct{}{}
	}
	for k := range bMap {
		keysSet[k] = struct{}{}
	}
	for k := range rMap {
		keysSet[k] = struct{}{}
	}
	keys := make([]string, 0, len(keysSet))
	for k := range keysSet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	entries := make([]*FolderMergeEntry, 0, len(keys))
	var stats FolderMergeStats

	emit("comparing", -1, 0, len(keys), true)
	for _, k := range keys {
		var le, be, re *VFSEntry
		if v, ok := lMap[k]; ok {
			cp := v
			le = &cp
		}
		if v, ok := bMap[k]; ok {
			cp := v
			be = &cp
		}
		if v, ok := rMap[k]; ok {
			cp := v
			re = &cp
		}
		var rel string
		var isDir bool
		for _, e := range []*VFSEntry{le, re, be} {
			if e != nil {
				rel = e.RelPath
				isDir = e.IsDir
				break
			}
		}
		me := &FolderMergeEntry{
			RelPath: rel,
			Name:    path.Base(rel),
			IsDir:   isDir,
			Left:    le,
			Base:    be,
			Right:   re,
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, side := range []*VFSEntry{le, be, re} {
			if side != nil && (side.IsSymlink || side.IsDir != isDir) {
				return nil, fmt.Errorf("incompatible entry: %s", rel)
			}
		}
		if isDir {
			me.Status, me.Resolution = classifyDir3Way(le, be, re)
		} else {
			me.Status, me.Resolution, me.Detail = classifyFile3Way(ctx, leftVFS, baseVFS, rightVFS, le, be, re, criteria)
		}
		if me.Status == StatusError {
			return nil, fmt.Errorf("compare %s: %s", rel, me.Detail)
		}
		entries = append(entries, me)
		emit("comparing", -1, len(entries), len(keys), len(entries) == len(keys))
		if !isDir {
			stats.Total++
			switch me.Status {
			case StatusSame:
				stats.Same++
			case StatusLeftChanged, StatusLeftOnly:
				stats.LeftChanged++
				stats.Mergeable++
			case StatusRightChanged, StatusRightOnly:
				stats.RightChanged++
				stats.Mergeable++
			case StatusBothChanged:
				stats.BothSame++
				stats.Mergeable++
			case StatusConflict:
				stats.Conflicts++
			}
		}
	}

	emit("building", -1, len(entries), len(keys), true)
	res := &FolderMergeResult{
		Entries:  entries,
		Stats:    stats,
		Duration: time.Since(started),
	}
	if leftVFS != nil {
		res.LeftLabel = leftVFS.RootLabel()
	}
	if baseVFS != nil {
		res.BaseLabel = baseVFS.RootLabel()
	}
	if rightVFS != nil {
		res.RightLabel = rightVFS.RootLabel()
	}
	return res, nil
}

func classifyDir3Way(l, b, r *VFSEntry) (DiffStatus, MergeResolution) {
	switch {
	case l != nil && r != nil:
		return StatusSame, MergeTakeLeft
	case l != nil && b == nil && r == nil:
		return StatusLeftOnly, MergeTakeLeft
	case r != nil && b == nil && l == nil:
		return StatusRightOnly, MergeTakeRight
	case b != nil && l == nil && r != nil:
		return StatusLeftChanged, MergeDeleteOut
	case b != nil && r == nil && l != nil:
		return StatusRightChanged, MergeDeleteOut
	default:
		return StatusSame, MergeSkip
	}
}

func filesEqualFor3Way(ctx context.Context, a, b VFS, l, r *VFSEntry) (bool, error) {
	if l == nil || r == nil {
		return l == nil && r == nil, nil
	}
	if l.Size != r.Size {
		return false, nil
	}
	if a == nil || b == nil {
		return false, errors.New("missing input")
	}
	return streamBinaryEqual(ctx, a, l.RelPath, b, r.RelPath)
}
func classifyFile3Way(ctx context.Context, lv, bv, rv VFS, l, b, r *VFSEntry, criteria FolderCriteria) (DiffStatus, MergeResolution, string) {
	eqLB, err := filesEqualFor3Way(ctx, lv, bv, l, b)
	if err != nil {
		return StatusError, MergeSkip, err.Error()
	}
	eqRB, err := filesEqualFor3Way(ctx, rv, bv, r, b)
	if err != nil {
		return StatusError, MergeSkip, err.Error()
	}
	eqLR := eqLB && eqRB
	if !eqLB && !eqRB {
		eqLR, err = filesEqualFor3Way(ctx, lv, rv, l, r)
		if err != nil {
			return StatusError, MergeSkip, err.Error()
		}
	}
	switch {
	case eqLB && eqRB:
		return StatusSame, MergeTakeBase, "unchanged"
	case !eqLB && eqRB:
		if l == nil {
			return StatusLeftChanged, MergeDeleteOut, "deleted on left"
		}
		if b == nil {
			return StatusLeftOnly, MergeTakeLeft, "added on left"
		}
		return StatusLeftChanged, MergeTakeLeft, "modified on left"
	case eqLB && !eqRB:
		if r == nil {
			return StatusRightChanged, MergeDeleteOut, "deleted on right"
		}
		if b == nil {
			return StatusRightOnly, MergeTakeRight, "added on right"
		}
		return StatusRightChanged, MergeTakeRight, "modified on right"
	case eqLR:
		if l == nil {
			return StatusBothChanged, MergeDeleteOut, "deleted identically"
		}
		return StatusBothChanged, MergeTakeLeft, "modified identically"
	default:
		// Both sides diverged relative to Base -> Conflict (may still auto-merge cleanly as 3-way text).
		if l != nil && r != nil && DetectSessionKind(l.Name, r.Name) == SessionText {
			return StatusConflict, MergeResolveText3Way, "both modified (text conflict)"
		}
		return StatusConflict, MergeSkip, "both modified (conflict)"
	}
}

// FolderMergeExecStats reports the result of executing a 3-way folder merge into outVFS.
type FolderMergeExecStats struct {
	CopiedFromLeft  int      `json:"copiedFromLeft"`
	CopiedFromRight int      `json:"copiedFromRight"`
	CopiedFromBase  int      `json:"copiedFromBase"`
	AutoMergedText  int      `json:"autoMergedText"`
	Deleted         int      `json:"deleted"`
	SkippedConflict int      `json:"skippedConflict"`
	Errors          []string `json:"errors,omitempty"`
}

// ExecuteFolderMerge applies entries' resolutions to outVFS (writing merged files atomically).
func ExecuteFolderMerge(ctx context.Context, entries []*FolderMergeEntry, leftVFS, baseVFS, rightVFS, outVFS VFS, onProgress func(done, total int, rel string)) FolderMergeExecStats {
	var st FolderMergeExecStats
	if outVFS == nil || outVFS.ReadOnly() {
		st.Errors = append(st.Errors, "output VFS is nil or read-only")
		return st
	}
	fail := func(err error) FolderMergeExecStats { st.Errors = append(st.Errors, err.Error()); return st }
	for _, v := range []VFS{leftVFS, baseVFS, rightVFS} {
		if v != nil {
			if err := disjointRoots(v, outVFS); err != nil {
				return fail(err)
			}
		}
	}
	var deletions []*FolderMergeEntry
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if err := checkRelative(e.RelPath); err != nil {
			return fail(err)
		}
		if e.Resolution == MergeSkip {
			continue
		}
		if !e.Allows(e.Resolution) {
			return fail(fmt.Errorf("invalid resolution: %s", e.RelPath))
		}
		for i, v := range []VFS{leftVFS, baseVFS, rightVFS} {
			item := []*VFSEntry{e.Left, e.Base, e.Right}[i]
			if item == nil {
				continue
			}
			if v == nil {
				return fail(fmt.Errorf("missing source: %s", e.RelPath))
			}
			if err := validateEntry(ctx, v, item.RelPath, item); err != nil {
				return fail(err)
			}
		}
	}
	for i, e := range entries {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if onProgress != nil {
			onProgress(i, len(entries), e.RelPath)
		}
		if e.Resolution == MergeSkip {
			if e.Status == StatusConflict {
				st.SkippedConflict++
			}
			continue
		}
		if e.Resolution == MergeDeleteOut {
			deletions = append(deletions, e)
			continue
		}
		if e.IsDir {
			if err := outVFS.MkdirAll(ctx, e.RelPath); err != nil {
				return fail(err)
			}
			continue
		}
		if e.Resolution == MergeResolveText3Way {
			read := func(v VFS, entry *VFSEntry) (string, string, error) {
				if entry == nil {
					return "", "", nil
				}
				raw, err := v.ReadAll(ctx, entry.RelPath, 0)
				if err != nil {
					return "", "", err
				}
				text, enc := DecodeTextWithEncoding(raw, "auto")
				encoded, err := EncodeTextChecked(text, enc)
				if err != nil || !bytes.Equal(raw, encoded) || strings.ContainsRune(text, 0) {
					return "", "", fmt.Errorf("not losslessly decodable: %s", entry.RelPath)
				}
				return text, enc, nil
			}
			left, lenc, err := read(leftVFS, e.Left)
			if err != nil {
				return fail(err)
			}
			base, benc, err := read(baseVFS, e.Base)
			if err != nil {
				return fail(err)
			}
			right, _, err := read(rightVFS, e.Right)
			if err != nil {
				return fail(err)
			}
			merged := MergeText3Way(left, base, right, DefaultTextRuleConfig())
			if merged.UnresolvedConflicts() != 0 {
				st.SkippedConflict++
				continue
			}
			data, err := EncodeTextChecked(merged.BuildOutput(), firstNonEmptyStr(benc, lenc))
			if err != nil {
				return fail(err)
			}
			if err = outVFS.Write(ctx, e.RelPath, bytes.NewReader(data), e.Left.Mode.Perm(), time.Now()); err != nil {
				return fail(err)
			}
			st.AutoMergedText++
			continue
		}
		src, item, counter := leftVFS, e.Left, &st.CopiedFromLeft
		switch e.Resolution {
		case MergeTakeBase:
			src, item, counter = baseVFS, e.Base, &st.CopiedFromBase
		case MergeTakeRight:
			src, item, counter = rightVFS, e.Right, &st.CopiedFromRight
		}
		if err := copyFile(ctx, src, outVFS, item.RelPath, e.RelPath, *item); err != nil {
			return fail(err)
		}
		*counter++
	}
	for i := len(deletions) - 1; i >= 0; i-- {
		e := deletions[i]
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		present, err := outVFS.Stat(ctx, e.RelPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fail(err)
		}
		if present.IsDir != e.IsDir || present.IsSymlink {
			return fail(fmt.Errorf("unexpected output type: %s", e.RelPath))
		}
		if err = outVFS.Remove(ctx, e.RelPath, true); err != nil {
			return fail(err)
		}
		st.Deleted++
	}
	if onProgress != nil {
		onProgress(len(entries), len(entries), "")
	}
	return st
}

func (e *FolderMergeEntry) Allows(action MergeResolution) bool {
	switch action {
	case MergeSkip, MergeDeleteOut:
		return true
	case MergeTakeLeft:
		return e.Left != nil
	case MergeTakeBase:
		return e.Base != nil
	case MergeTakeRight:
		return e.Right != nil
	case MergeResolveText3Way:
		return !e.IsDir && e.Left != nil && e.Right != nil && e.Detail == "both modified (text conflict)"
	}
	return false
}

func (m *FolderMergeResult) CloneEntries() []*FolderMergeEntry {
	entries := make([]*FolderMergeEntry, len(m.Entries))
	for i, e := range m.Entries {
		cp := *e
		entries[i] = &cp
	}
	return entries
}
