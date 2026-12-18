package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
)

type comparisonInput struct {
	Left, Right, Base, LeftHost, RightHost, Filter string
	Kind                                           compare.SessionKind
}

func (t *compareTab) input() comparisonInput {
	return comparisonInput{compare.CleanPath(t.LeftPath), compare.CleanPath(t.RightPath), compare.CleanPath(t.BasePath), t.LeftHostID, t.RightHostID, t.FilterConfig.NameFilter, t.Kind}
}

func (t *compareTab) dirty() bool {
	if t.DirtyLeft || t.DirtyRight || t.DirtyOut {
		return true
	}
	if t.TextEditorMode && t.DiffViewState != nil {
		ds := t.DiffViewState
		if ds.Old != nil && ds.Old.Version() != t.leftVersion || ds.New != nil && ds.New.Version() != t.rightVersion {
			return true
		}
	}
	return t.MergeOutEdState != nil && t.MergeOutEdState.Buffer != nil && t.MergeOutEdState.Buffer.Version() != t.outputVersion
}

func (m *Module) guardReplace(t *compareTab, apply func()) {
	if t == nil || t.SyncRunning {
		return
	}
	if !t.dirty() {
		apply()
		return
	}
	if m.host == nil {
		return
	}
	m.host.Confirm(host.ConfirmSpec{Title: i18n.T("t_compare_discard_title"), Message: i18n.T("t_compare_unsaved_quit_reason"), ConfirmLabel: i18n.T("t_compare_discard_continue"), Danger: true, OnConfirm: func() {
		if m.findTabByID(t.ID) != t || t.SyncRunning {
			return
		}
		t.DirtyLeft = false
		t.DirtyRight = false
		t.DirtyOut = false
		t.DiffViewState = nil
		t.MergeOutEdState = nil
		t.TextEditorMode = false
		apply()
	}})
}

func (m *Module) invalidate(t *compareTab) {
	m.runner.Cancel(t.ID)
	m.runner.Cancel("preview/" + t.ID)
	t.epoch++
	t.viewVersion++
	t.selectionVersion++
	t.Loading = false
	t.accepted = comparisonInput{}
	t.FolderResult = nil
	t.MergeResult = nil
	t.SyncPlan = nil
	t.FolderActive = ""
	t.FolderPreview = ""
	t.FolderSelected = map[string]bool{}
	t.FolderExpanded = map[string]bool{}
	t.FolderLastClickKey = ""
	t.TextDiff = nil
	t.PatchFiles = nil
	t.TextMerge = nil
	t.StructuredResult = nil
	t.TableResult = nil
	t.PictureResult = nil
	t.HexResult = nil
	t.StatusMsg = ""
	t.ErrorMsg = ""
	m.contentRev.Bump()
	m.shellRev.Bump()
}

func (m *Module) canWrite(t *compareTab) bool {
	if m.isDemo() || m.host != nil && !m.host.Writable() {
		m.notifyToast(i18n.T("t_compare_read_only"), "", "warning")
		return false
	}
	if t == nil || t.Loading || t.SyncRunning || m.findTabByID(t.ID) != t {
		return false
	}
	if t.accepted != t.input() {
		m.notifyToast(i18n.T("t_compare_recompare"), "", "warning")
		return false
	}
	return true
}

type progressFn func(done, total int, rel string)
type writeWork func(context.Context, progressFn) error

func (m *Module) runWrite(t *compareTab, work writeWork, after func()) {
	if !m.canWrite(t) {
		return
	}
	ctx, cancel := context.WithCancel(m.baseContext())
	t.epoch++
	epoch := t.epoch
	t.cancelWrite = cancel
	t.Loading = true
	t.SyncRunning = true
	t.ErrorMsg = ""
	t.LoadingStarted = time.Now()
	t.LoadingStage = "writing"
	t.LoadingDone = 0
	t.LoadingTotal = 0
	t.LoadingLeft = 0
	t.LoadingRight = 0
	t.LoadingDetail = i18n.T("t_compare_working")
	t.StatusMsg = t.LoadingDetail
	m.writeOps.Add(1)
	m.activeOps.Add(1)
	m.workers.Add(1)
	m.shellRev.Bump()
	m.contentRev.Bump()
	uikit.BumpChrome()
	go func() {
		defer m.workers.Done()
		defer m.activeOps.Add(-1)
		defer m.writeOps.Add(-1)
		defer cancel()
		var last time.Time
		progress := func(done, total int, rel string) {
			if time.Since(last) < 80*time.Millisecond && done < total {
				return
			}
			last = time.Now()
			m.updateUI(func() {
				if t.epoch != epoch || !t.SyncRunning || ctx.Err() != nil {
					return
				}
				t.LoadingStage = "comparing"
				t.LoadingDone = int64(done)
				t.LoadingTotal = int64(total)
				t.LoadingDetail = fmt.Sprintf("%d / %d  %s", done, total, compare.SafeLabel(rel))
				m.contentRev.Bump()
			})
		}
		err := work(ctx, progress)
		m.updateUI(func() {
			if m.findTabByID(t.ID) != t || t.epoch != epoch {
				return
			}
			t.cancelWrite = nil
			t.Loading = false
			t.SyncRunning = false
			t.LoadingStage = ""
			t.LoadingDetail = ""
			t.StatusMsg = ""
			if err != nil {
				if errors.Is(err, context.Canceled) {
					t.StatusMsg = i18n.T("t_compare_status_cancelled")
				} else {
					t.ErrorMsg = err.Error()
					m.notifyToast(i18n.T("t_compare_op_failed"), t.ErrorMsg, "error")
				}
				if t.FolderResult != nil || t.MergeResult != nil {
					t.accepted = comparisonInput{}
					t.SyncPlan = nil
					t.MergeResult = nil
					t.FolderResult = nil
				}
			} else {
				t.StatusMsg = i18n.T("t_compare_op_done")
				if after != nil {
					after()
				}
			}
			m.contentRev.Bump()
			m.shellRev.Bump()
			uikit.BumpChrome()
		})
	}()
}

func openPair(ctx context.Context, l, r compare.EndpointSpec, opts compare.VFSOpenOptions) (compare.VFS, compare.VFS, error) {
	lv, err := compare.OpenVFS(ctx, l, opts)
	if err != nil {
		return nil, nil, err
	}
	rv, err := compare.OpenVFS(ctx, r, opts)
	if err != nil {
		lv.Close()
		return nil, nil, err
	}
	return lv, rv, nil
}
func (m *Module) executeFolderCopyOrDelete(t *compareTab, op string, paths []string) {
	if !m.canWrite(t) || len(paths) == 0 {
		return
	}
	nodes, err := compare.SelectedEntries(t.FolderResult, paths)
	if err != nil {
		m.notifyToast(i18n.T("t_compare_op_failed"), err.Error(), "error")
		return
	}
	action, side, ok := strings.Cut(op, "_")
	if !ok {
		return
	}
	fromLeft := side == "right"
	if action == "delete" {
		fromLeft = !fromLeft
	}
	src, dst := m.endpointFor(t.LeftPath, t.LeftHostID), m.endpointFor(t.RightPath, t.RightHostID)
	if !fromLeft {
		src, dst = dst, src
	}
	useBin, opts := t.SyncConfig.UseRecycleBin, m.vfsOpenOpts()
	m.runWrite(t, func(ctx context.Context, progress progressFn) error {
		sv, err := compare.OpenVFS(ctx, src, opts)
		if err != nil {
			return err
		}
		defer sv.Close()
		var dv compare.VFS
		if action != "delete" {
			dv, err = compare.OpenVFS(ctx, dst, opts)
			if err != nil {
				return err
			}
			defer dv.Close()
		}
		return compare.ApplyFolderSelection(ctx, sv, dv, nodes, fromLeft, action, useBin, progress)
	}, func() { m.runTabCompare(t) })
}

func (m *Module) executeFolderSync(t *compareTab) {
	if !m.canWrite(t) || t.SyncPlan == nil {
		return
	}
	l, r := m.endpointFor(t.LeftPath, t.LeftHostID), m.endpointFor(t.RightPath, t.RightHostID)
	plan, cfg, opts := t.SyncPlan.Clone(), t.SyncConfig, m.vfsOpenOpts()
	var result compare.SyncExecResult
	m.runWrite(t, func(ctx context.Context, p progressFn) error {
		lv, rv, err := openPair(ctx, l, r, opts)
		if err != nil {
			return err
		}
		defer lv.Close()
		defer rv.Close()
		result = compare.ExecuteSyncPlan(ctx, plan, lv, rv, cfg, p)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(result.Errors) > 0 {
			return errors.New(strings.Join(result.Errors, "\n"))
		}
		return nil
	}, func() {
		m.notifyToast(i18n.T("t_compare_sync_complete"), i18n.Tf("t_compare_sync_done_desc", i18n.Args{"copied": result.CopiedToLeft + result.CopiedToRight, "deleted": result.DeletedLeft + result.DeletedRight}), "success")
		m.runTabCompare(t)
	})
}

func (m *Module) executeFolderMergeNow(t *compareTab) {
	if !m.canWrite(t) || t.MergeResult == nil {
		return
	}
	if strings.TrimSpace(t.OutputPath) == "" {
		m.notifyToast(i18n.T("t_compare_merge_need_output"), "", "warning")
		return
	}
	l, r := m.endpointFor(t.LeftPath, t.LeftHostID), m.endpointFor(t.RightPath, t.RightHostID)
	base, out := m.endpointFor(t.BasePath, ""), m.endpointFor(t.OutputPath, "")
	entries, opts := t.MergeResult.CloneEntries(), m.vfsOpenOpts()
	var result compare.FolderMergeExecStats
	m.runWrite(t, func(ctx context.Context, p progressFn) error {
		lv, rv, err := openPair(ctx, l, r, opts)
		if err != nil {
			return err
		}
		defer lv.Close()
		defer rv.Close()
		bv, err := compare.OpenVFS(ctx, base, opts)
		if err != nil {
			return err
		}
		defer bv.Close()
		ov, err := compare.OpenVFS(ctx, out, opts)
		if err != nil {
			return err
		}
		defer ov.Close()
		result = compare.ExecuteFolderMerge(ctx, entries, lv, bv, rv, ov, p)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(result.Errors) > 0 {
			return errors.New(strings.Join(result.Errors, "\n"))
		}
		return nil
	}, func() {
		m.notifyToast(i18n.T("t_compare_merge_exec_done"), i18n.Tf("t_compare_merge_exec_summary", i18n.Args{"copied": result.CopiedFromLeft + result.CopiedFromRight + result.CopiedFromBase, "merged": result.AutoMergedText, "skipped": result.SkippedConflict}), "success")
	})
}

func (m *Module) exportFile(work func(context.Context) error) {
	if m.isDemo() || m.host == nil || !m.host.Writable() {
		return
	}
	ctx := m.baseContext()
	m.writeOps.Add(1)
	m.activeOps.Add(1)
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer m.activeOps.Add(-1)
		defer m.writeOps.Add(-1)
		err := work(ctx)
		if errors.Is(err, context.Canceled) {
			return
		}
		m.updateUI(func() {
			if err != nil {
				m.notifyToast(i18n.T("t_compare_save_failed"), err.Error(), "error")
			} else {
				m.notifyToast(i18n.T("t_compare_saved_title"), "", "success")
			}
		})
	}()
}

func (m *Module) clearLoadedInputs(t *compareTab) {
	t.LeftText, t.RightText, t.BaseText, t.OutputText = "", "", "", ""
	t.LeftBytes, t.RightBytes = nil, nil
	t.leftLoaded, t.rightLoaded = false, false
	t.mergeSource, t.mergeEncoding = "", ""
	t.LeftImgRaw, t.RightImgRaw = nil, nil
	t.LeftBmp, t.RightBmp, t.DiffBmp = nil, nil, nil
	t.DiffViewState, t.MergeOutEdState = nil, nil
	t.leftEd, t.rightEd = nil, nil
	t.LeftTable, t.RightTable = compare.TableDataset{}, compare.TableDataset{}
	t.LeftDetectedEnc, t.RightDetectedEnc = "", ""
	t.LeftAudio, t.RightAudio = compare.AudioMeta{}, compare.AudioMeta{}
	t.TableColumnStart = 0
	t.TextEditorMode = false
}
