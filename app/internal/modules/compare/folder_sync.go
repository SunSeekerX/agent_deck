package compare

import (
	"errors"

	"sort"
	"strings"

	"context"
	"fmt"
	"time"
)

// SyncPlanItem describes one planned Folder Sync operation (copy/overwrite/delete/conflict/skip).
type SyncPlanItem struct {
	RelPath  string     `json:"relPath"`
	Name     string     `json:"name"`
	IsDir    bool       `json:"isDir"`
	Status   DiffStatus `json:"status"`
	Action   SyncAction `json:"action"`
	Left     *VFSEntry  `json:"left,omitempty"`
	Right    *VFSEntry  `json:"right,omitempty"`
	Bytes    int64      `json:"bytes"`
	Override bool       `json:"override,omitempty"`
}

// SyncPlanSummary summarizes total planned operations before execution (Dry-Run Preview).
type SyncPlanSummary struct {
	CopyToRightFiles int   `json:"copyToRightFiles"`
	CopyToLeftFiles  int   `json:"copyToLeftFiles"`
	DeleteLeftFiles  int   `json:"deleteLeftFiles"`
	DeleteRightFiles int   `json:"deleteRightFiles"`
	Conflicts        int   `json:"conflicts"`
	Unchanged        int   `json:"unchanged"`
	CopyBytes        int64 `json:"copyBytes"`
	DeleteBytes      int64 `json:"deleteBytes"`
}

// SyncPlan holds the complete Dry-Run preview for Folder Sync.
type SyncPlan struct {
	Preset     SyncPreset      `json:"preset"`
	LeftLabel  string          `json:"leftLabel"`
	RightLabel string          `json:"rightLabel"`
	Items      []*SyncPlanItem `json:"items"`
	Summary    SyncPlanSummary `json:"summary"`
	BuiltAt    time.Time       `json:"builtAt"`
}

// BuildSyncPlan derives a full Folder Sync Dry-Run plan from a FolderCompareResult and SyncConfig.
func BuildSyncPlan(cmp *FolderCompareResult, cfg SyncConfig) *SyncPlan {
	plan := &SyncPlan{
		Preset:  cfg.Preset,
		BuiltAt: time.Now(),
	}
	if cmp == nil {
		return plan
	}
	plan.LeftLabel = cmp.LeftLabel
	plan.RightLabel = cmp.RightLabel

	for _, node := range cmp.Flat {
		if node.IsDir && !cfg.SyncEmptyDirs {
			continue
		}
		act := resolveSyncAction(node.Status, cfg)
		if node.Status == StatusConflict || node.Status == StatusError || node.Left != nil && node.Left.Container != "" || node.Right != nil && node.Right.Container != "" {
			act = SyncConflict
		} else if node.IsDir && node.Left != nil && node.Right != nil {
			// Directories present on both sides don't need direct copy/delete.
			act = SyncNone
		}
		var sz int64
		switch act {
		case SyncCopyToRight, SyncDeleteLeft:
			if node.Left != nil {
				sz = node.Left.Size
			}
		case SyncCopyToLeft, SyncDeleteRight:
			if node.Right != nil {
				sz = node.Right.Size
			}
		}
		item := &SyncPlanItem{
			RelPath: node.RelPath,
			Name:    node.Name,
			IsDir:   node.IsDir,
			Status:  node.Status,
			Action:  act,
			Left:    node.Left,
			Right:   node.Right,
			Bytes:   sz,
		}
		plan.Items = append(plan.Items, item)
	}
	plan.RecomputeSummary()
	return plan
}

// RecomputeSummary recalculates counters after user per-item action overrides.
func (p *SyncPlan) RecomputeSummary() {
	var sum SyncPlanSummary
	for _, it := range p.Items {
		it.Bytes = 0
		if !it.IsDir {
			if it.Left != nil && (it.Action == SyncCopyToRight || it.Action == SyncDeleteLeft) {
				it.Bytes = it.Left.Size
			}
			if it.Right != nil && (it.Action == SyncCopyToLeft || it.Action == SyncDeleteRight) {
				it.Bytes = it.Right.Size
			}
		}
		switch it.Action {
		case SyncCopyToRight:
			sum.CopyToRightFiles++
			sum.CopyBytes += it.Bytes
		case SyncCopyToLeft:
			sum.CopyToLeftFiles++
			sum.CopyBytes += it.Bytes
		case SyncDeleteLeft:
			sum.DeleteLeftFiles++
			sum.DeleteBytes += it.Bytes
		case SyncDeleteRight:
			sum.DeleteRightFiles++
			sum.DeleteBytes += it.Bytes
		case SyncConflict:
			sum.Conflicts++
		default:
			sum.Unchanged++
		}
	}
	p.Summary = sum
}

func resolveSyncAction(st DiffStatus, cfg SyncConfig) SyncAction {
	switch st {
	case StatusLeftOnly:
		return cfg.LeftOrphanAction
	case StatusRightOnly:
		return cfg.RightOrphanAction
	case StatusLeftNewer:
		return cfg.LeftNewerAction
	case StatusRightNewer:
		return cfg.RightNewerAction
	case StatusConflict, StatusError:
		return SyncConflict
	case StatusDiff:
		return cfg.DiffAction
	default:
		return SyncNone
	}
}

// SyncExecResult reports execution results of a Folder Sync run.
type SyncExecResult struct {
	CopiedToRight int           `json:"copiedToRight"`
	CopiedToLeft  int           `json:"copiedToLeft"`
	DeletedLeft   int           `json:"deletedLeft"`
	DeletedRight  int           `json:"deletedRight"`
	BytesCopied   int64         `json:"bytesCopied"`
	Errors        []string      `json:"errors,omitempty"`
	Duration      time.Duration `json:"duration"`
}

func (p *SyncPlan) Clone() *SyncPlan {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Items = make([]*SyncPlanItem, len(p.Items))
	for i, it := range p.Items {
		v := *it
		cp.Items[i] = &v
	}
	return &cp
}

func (it *SyncPlanItem) Allows(act SyncAction) bool {
	if act == SyncNone {
		return true
	}
	if it.Status == StatusError || it.Status == StatusConflict || it.Left != nil && it.Left.Container != "" || it.Right != nil && it.Right.Container != "" {
		return false
	}
	switch act {
	case SyncCopyToRight:
		return it.Left != nil
	case SyncCopyToLeft:
		return it.Right != nil
	case SyncDeleteLeft:
		return it.Left != nil
	case SyncDeleteRight:
		return it.Right != nil
	}
	return false
}

func ExecuteSyncPlan(ctx context.Context, plan *SyncPlan, left, right VFS, cfg SyncConfig, onProgress func(int, int, string)) SyncExecResult {
	var res SyncExecResult
	start := time.Now()
	fail := func(err error) SyncExecResult {
		res.Errors = append(res.Errors, err.Error())
		res.Duration = time.Since(start)
		return res
	}
	if plan == nil {
		return fail(errors.New("missing plan"))
	}
	if err := disjointRoots(left, right); err != nil {
		return fail(err)
	}
	if plan.LeftLabel != left.RootLabel() || plan.RightLabel != right.RootLabel() || plan.Preset != cfg.Preset {
		return fail(errors.New("sync endpoints or mode changed, compare again"))
	}
	var writes, deletes []*SyncPlanItem
	for _, it := range plan.Items {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if it.Status == StatusError {
			return fail(fmt.Errorf("read error: %s", it.RelPath))
		}
		if it.Action == SyncNone || it.Action == SyncConflict {
			continue
		}
		if !it.Allows(it.Action) {
			return fail(fmt.Errorf("invalid action %s: %s", it.Action, it.RelPath))
		}
		if err := validateEntry(ctx, left, sidePath(it.Left, it.RelPath), it.Left); err != nil {
			return fail(err)
		}
		if err := validateEntry(ctx, right, sidePath(it.Right, it.RelPath), it.Right); err != nil {
			return fail(err)
		}
		if (left.ReadOnly() && (it.Action == SyncCopyToLeft || it.Action == SyncDeleteLeft)) || (right.ReadOnly() && (it.Action == SyncCopyToRight || it.Action == SyncDeleteRight)) {
			return fail(fmt.Errorf("read-only target: %s", it.RelPath))
		}
		if it.Action == SyncDeleteLeft || it.Action == SyncDeleteRight {
			deletes = append(deletes, it)
		} else {
			writes = append(writes, it)
		}
	}
	sort.SliceStable(deletes, func(i, j int) bool {
		return strings.Count(deletes[i].RelPath, "/") > strings.Count(deletes[j].RelPath, "/")
	})
	total := len(writes) + len(deletes)
	done := 0
	for _, it := range writes {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		src, dst, a, b := left, right, it.Left, it.Right
		if it.Action == SyncCopyToLeft {
			src, dst, a, b = right, left, it.Right, it.Left
		}
		to := sidePath(b, it.RelPath)
		if onProgress != nil {
			onProgress(done, total, to)
		}
		if err := validateEntry(ctx, src, a.RelPath, a); err != nil {
			return fail(err)
		}
		if err := validateEntry(ctx, dst, to, b); err != nil {
			return fail(err)
		}
		if it.IsDir {
			if err := dst.MkdirAll(ctx, to); err != nil {
				return fail(err)
			}
		} else {
			if err := copyFile(ctx, src, dst, a.RelPath, to, *a); err != nil {
				return fail(fmt.Errorf("copy %s: %w", to, err))
			}
			if it.Action == SyncCopyToRight {
				res.CopiedToRight++
			} else {
				res.CopiedToLeft++
			}
			res.BytesCopied += a.Size
		}
		done++
	}
	for _, it := range deletes {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		dst, other, e := right, left, it.Right
		if it.Action == SyncDeleteLeft {
			dst, other, e = left, right, it.Left
		}
		if onProgress != nil {
			onProgress(done, total, e.RelPath)
		}
		if err := validateEntry(ctx, dst, e.RelPath, e); err != nil {
			return fail(err)
		}
		if it.Left == nil || it.Right == nil {
			if err := validateEntry(ctx, other, it.RelPath, nil); err != nil {
				return fail(err)
			}
		}
		if err := dst.Remove(ctx, e.RelPath, cfg.UseRecycleBin); err != nil {
			if !(it.IsDir && errors.Is(err, ErrNotEmpty)) {
				return fail(fmt.Errorf("delete %s: %w", e.RelPath, err))
			}
		} else if !it.IsDir {
			if it.Action == SyncDeleteLeft {
				res.DeletedLeft++
			} else {
				res.DeletedRight++
			}
		}
		done++
	}
	if onProgress != nil {
		onProgress(done, total, "")
	}
	res.Duration = time.Since(start)
	return res
}

var ErrNotEmpty = errors.New("directory still has entries")
