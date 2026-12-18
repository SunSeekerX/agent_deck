//go:build windows

package disklens

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/kit/applog"
	"golang.org/x/sys/windows"
)

var (
	procSHFileOperationW          = shell32DiskDLL.NewProc("SHFileOperationW")
	procSHCreateItemFromParsingNm = shell32DiskDLL.NewProc("SHCreateItemFromParsingName")
	procCoCreateInstance          = ole32MenuDLL.NewProc("CoCreateInstance")
	procCoUninitializeAct         = ole32MenuDLL.NewProc("CoUninitialize")
)

var (
	clsidFileOperation = windows.GUID{Data1: 0x3AD05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xB8, 0x5B, 0xDB, 0x8E, 0x09}}
	iidIFileOperation  = windows.GUID{Data1: 0x947AAB5F, Data2: 0x0A5C, Data3: 0x4C13, Data4: [8]byte{0xB4, 0xD6, 0x4B, 0xF7, 0x83, 0x6F, 0xC9, 0xF8}}
	iidIShellItem      = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

const (
	foDelete           = 0x0003
	fofSilent          = 0x0004
	fofNoConfirmation  = 0x0010
	fofAllowUndo       = 0x0040
	fofNoErrorUI       = 0x0400
	fofWantNukeWarning = 0x4000
	fofxRecycleOnDel   = 0x00080000 // Win8+：强制移入回收站，若不支持回收站直接报错绝不静默永久删除
	clsctxAll          = 0x17
)

type shFileOpStructW struct {
	Hwnd                  uintptr
	WFunc                 uint32
	PFrom                 *uint16
	PTo                   *uint16
	FFlags                uint16
	FAnyOperationsAborted int32
	HNameMappings         uintptr
	LpszProgressTitle     *uint16
}

var (
	volFSCacheMu sync.RWMutex
	volFSCache   = make(map[string]volFSCacheEntry, 8)
)

type volFSCacheEntry struct {
	fs      string
	expires time.Time
}

func resolveEffectiveFileSystem(target ScanTarget, rawPath string) string {
	if fs := strings.TrimSpace(target.FileSystem); fs != "" {
		return fs
	}
	if target.Kind == TargetWSL {
		return "ext4"
	}
	norm := normalizeWinPathForProtection(rawPath)
	if len(norm) < 2 || norm[1] != ':' {
		return ""
	}
	root := strings.ToUpper(norm[:2]) + `\`
	now := time.Now()
	volFSCacheMu.RLock()
	if ent, ok := volFSCache[root]; ok && now.Before(ent.expires) {
		volFSCacheMu.RUnlock()
		return ent.fs
	}
	volFSCacheMu.RUnlock()

	_, fs := queryVolumeInfo(root)
	volFSCacheMu.Lock()
	volFSCache[root] = volFSCacheEntry{fs: fs, expires: now.Add(2 * time.Minute)}
	volFSCacheMu.Unlock()
	return fs
}

// CaptureTargetIdentity 采集单个路径此刻的磁盘对象身份（VolumeSerial+FileIndex+CreationTime 或 WSL dev+ino），
// 用于删除队列排队后防路径被重命名/替换导致的误删。
func CaptureTargetIdentity(target ScanTarget, fullPath string) *DeleteTargetIdentity {
	ids := CaptureTargetIdentitiesBatch(target, []string{fullPath})
	if len(ids) == 0 {
		return nil
	}
	return ids[0]
}

// CaptureTargetIdentitiesBatch 批量采集目标路径此刻的磁盘对象身份（Windows 零子进程句柄读取，WSL 分块无 NUL 参数安全批采）。
// 对每个输入路径均返回非空结果：Valid=true（已采集）、Missing=true（目标已不存在）或 CaptureErr=true（采集失败）。
func CaptureTargetIdentitiesBatch(target ScanTarget, fullPaths []string) []*DeleteTargetIdentity {
	if len(fullPaths) == 0 {
		return nil
	}
	return CaptureTargetIdentitiesContext(context.Background(), target, fullPaths)
}

func CaptureTargetIdentitiesContext(ctx context.Context, target ScanTarget, fullPaths []string) []*DeleteTargetIdentity {
	if target.Kind == TargetWSL {
		return captureWSLIdentities(ctx, target, fullPaths)
	}
	out := make([]*DeleteTargetIdentity, len(fullPaths))
	for i, p := range fullPaths {
		if ctx.Err() != nil {
			break
		}
		out[i] = captureWinIdentityFromPath(p)
	}
	return out
}

// DeleteTarget 根据目标环境与选项安全删除文件或目录（Windows 移入回收站支持 COM 取消并严格拒绝静默永久删除，永久删除走句柄锚定并发 FileDispositionInfoEx 内核，WSL 经 wsl.exe 删除）
func DeleteTarget(ctx context.Context, target ScanTarget, fullPath string, permanent bool) error {
	return DeleteTargetWithOptions(ctx, target, fullPath, permanent, DeleteOptions{})
}

// DeleteTargetWithOptions 在 DeleteTarget 基础上支持自定义并发度、目标身份防替换核验与实时删除进度回调。
func DeleteTargetWithOptions(ctx context.Context, target ScanTarget, fullPath string, permanent bool, opts DeleteOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var expID *DeleteTargetIdentity
	if len(opts.ExpectedIdentities) > 0 {
		expID = opts.ExpectedIdentities[0]
	}
	tracker := newDeleteProgressTracker(1, permanent)
	tracker.setCurrentPath(fullPath)
	stopPump := startDeleteProgressPump(ctx, tracker, opts.OnProgress)

	var itemStats deleteItemCounters
	hl := newHardlinkFreedTracker()
	res := deleteTargetInternal(ctx, target, fullPath, expID, opts.RequireIdentity, permanent, opts.Workers, 0, tracker, &itemStats, hl)
	if !permanent && res.Removed && (expID == nil || !expID.Missing) {
		tracker.markRecycled(0)
	}
	tracker.markItemDoneOnce(0)
	// 先显式等待进度泵 goroutine 退出再发最终快照，彻底消除最终回调与定时回调并发竞态
	stopPump()
	if opts.OnProgress != nil {
		opts.OnProgress(tracker.snapshot())
	}
	return res.Err
}

func deleteTargetInternal(
	ctx context.Context,
	target ScanTarget,
	fullPath string,
	expectedID *DeleteTargetIdentity,
	requireIdentity bool,
	permanent bool,
	workers int,
	itemIdx int,
	tracker *deleteProgressTracker,
	itemStats *deleteItemCounters,
	hl *hardlinkFreedTracker,
) DeleteItemResult {
	var res DeleteItemResult
	fsName := resolveEffectiveFileSystem(target, fullPath)
	if IsProtectedPathForFS(fullPath, target.Kind == TargetWSL, fsName) {
		res.Err = ErrProtectedSystemPath
		return res
	}
	if err := ctx.Err(); err != nil {
		res.Err = err
		return res
	}
	tracker.setCurrentPath(fullPath)

	if target.Kind == TargetWSL {
		one := make([]DeleteItemResult, 1)
		deleteWSLTargetsBatch(ctx, target, []string{fullPath}, []*DeleteTargetIdentity{expectedID}, requireIdentity, one, tracker)
		return one[0]
	}
	clean := filepath.Clean(fullPath)
	if !permanent {
		if err := verifyWinPathIdentityStrict(clean, expectedID, requireIdentity); err != nil {
			res.Err = err
			return res
		}
		if expectedID != nil && expectedID.Missing {
			if _, statErr := os.Lstat(toLongWinPath(clean)); os.IsNotExist(statErr) {
				res.Started = true
				res.Removed = true
				return res
			}
		}
		res.Started = true
		err := moveToWindowsRecycleBin(ctx, clean, expectedID, requireIdentity, itemIdx, tracker)
		res.Err = err
		res.Removed = err == nil
		return res
	}

	res.Started = true
	err := fastRemovePathWin(ctx, clean, expectedID, requireIdentity, workers, tracker, itemStats, hl)
	if itemStats != nil {
		res.DeletedFiles = itemStats.filesDeleted.Load()
		res.DeletedDirs = itemStats.dirsDeleted.Load()
		res.FreedBytes = itemStats.bytesFreed.Load()
	}
	res.Err = err
	if err == nil {
		res.Removed = true
	} else if !errors.Is(err, ErrTargetIdentityMismatch) {
		if _, statErr := os.Lstat(toLongWinPath(clean)); os.IsNotExist(statErr) {
			res.Removed = true
		}
	}
	return res
}

// DeleteTargetsBatch 批量安全删除多个路径，返回与 fullPaths 等长的逐项错误切片。
func DeleteTargetsBatch(ctx context.Context, target ScanTarget, fullPaths []string, permanent bool) []error {
	return DeleteTargetsBatchWithOptions(ctx, target, fullPaths, permanent, DeleteOptions{})
}

// DeleteTargetsBatchWithOptions 在 DeleteTargetsBatch 基础上支持实时进度回调、并发度控制与身份校验。
func DeleteTargetsBatchWithOptions(ctx context.Context, target ScanTarget, fullPaths []string, permanent bool, opts DeleteOptions) []error {
	results := DeleteTargetsBatchDetailed(ctx, target, fullPaths, permanent, opts)
	if len(results) == 0 {
		return nil
	}
	errs := make([]error, len(results))
	for i := range results {
		errs[i] = results[i].Err
	}
	return errs
}

// DeleteTargetsBatchDetailed 批量安全删除并返回逐项精确变更结果（含 Started/Removed/DeletedFiles/DeletedDirs/FreedBytes）与结构化日志审计。
func DeleteTargetsBatchDetailed(ctx context.Context, target ScanTarget, fullPaths []string, permanent bool, opts DeleteOptions) []DeleteItemResult {
	if len(fullPaths) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	startedAt := time.Now()
	firstPath := fullPaths[0]
	logger := applog.L("disk_lens")
	logger.Info("delete started",
		"target", target.ID,
		"kind", string(target.Kind),
		"permanent", permanent,
		"items", len(fullPaths),
		"first_path", firstPath,
	)

	tracker := newDeleteProgressTracker(len(fullPaths), permanent)
	tracker.setCurrentPath(firstPath)
	if opts.OnProgress != nil {
		opts.OnProgress(tracker.snapshot())
	}
	stopPump := startDeleteProgressPump(ctx, tracker, opts.OnProgress)

	expectedAt := func(i int) *DeleteTargetIdentity {
		if i >= 0 && i < len(opts.ExpectedIdentities) {
			return opts.ExpectedIdentities[i]
		}
		return nil
	}

	results := make([]DeleteItemResult, len(fullPaths))
	hl := newHardlinkFreedTracker()
	switch {
	case len(fullPaths) == 1:
		var itemStats deleteItemCounters
		results[0] = deleteTargetInternal(ctx, target, fullPaths[0], expectedAt(0), opts.RequireIdentity, permanent, opts.Workers, 0, tracker, &itemStats, hl)
		tracker.markItemDoneOnce(0)
	case target.Kind == TargetWSL:
		deleteWSLTargetsBatch(ctx, target, fullPaths, opts.ExpectedIdentities, opts.RequireIdentity, results, tracker)
	case permanent:
		deleteWindowsPermanentBatch(ctx, target, fullPaths, opts.ExpectedIdentities, opts.RequireIdentity, results, opts.Workers, tracker, hl)
	default:
		deleteWindowsRecycleBinBatch(ctx, target, fullPaths, opts.ExpectedIdentities, opts.RequireIdentity, results, tracker)
	}

	if !permanent && target.Kind != TargetWSL {
		for i, res := range results {
			if id := expectedAt(i); res.Removed && res.Err == nil && (id == nil || !id.Missing) {
				tracker.markRecycled(i)
			}
		}
	}

	// 先等待进度泵退出建立同步屏障，再发最终快照
	stopPump()
	snap := tracker.snapshot()
	if opts.OnProgress != nil {
		opts.OnProgress(snap)
	}

	var okCount, failCount, cancelCount int
	var firstErrMsg string
	for _, r := range results {
		if r.Err == nil {
			okCount++
			continue
		}
		if errors.Is(r.Err, context.Canceled) || errors.Is(r.Err, context.DeadlineExceeded) {
			cancelCount++
		} else {
			failCount++
		}
		if firstErrMsg == "" {
			firstErrMsg = r.Err.Error()
		}
	}
	elapsedMs := time.Since(startedAt).Milliseconds()
	if failCount > 0 {
		logger.Warn("delete finished with errors",
			"target", target.ID,
			"permanent", permanent,
			"ok", okCount,
			"failed", failCount,
			"cancelled", cancelCount,
			"files_deleted", snap.FilesDeleted,
			"dirs_deleted", snap.DirsDeleted,
			"bytes_freed", snap.BytesFreed,
			"elapsed_ms", elapsedMs,
			"first_err", firstErrMsg,
		)
	} else {
		logger.Info("delete finished",
			"target", target.ID,
			"permanent", permanent,
			"ok", okCount,
			"cancelled", cancelCount,
			"files_deleted", snap.FilesDeleted,
			"dirs_deleted", snap.DirsDeleted,
			"bytes_freed", snap.BytesFreed,
			"elapsed_ms", elapsedMs,
		)
	}

	return results
}

func deleteWindowsPermanentBatch(
	ctx context.Context,
	target ScanTarget,
	fullPaths []string,
	expected []*DeleteTargetIdentity,
	requireIdentity bool,
	results []DeleteItemResult,
	requestedWorkers int,
	tracker *deleteProgressTracker,
	hl *hardlinkFreedTracker,
) {
	if hl == nil {
		hl = newHardlinkFreedTracker()
	}
	totalWorkers := normalizeDeleteWorkers(requestedWorkers)
	// 检测同批中的回收站配对项（$R 实体 + $I 元数据）：强制先删 $R，仅当 $R 彻底移除后再删 $I，
	// 若 $R 被占用或失败则保留 $I 原样不动，避免丢失原路径还原元数据。
	// 支持标准卷根 X:\$RECYCLE.BIN\S-1-...\... 以及卷挂载点下已核验 $I 二进制头的配对项（仅重排同批内已有项，绝不扩大删除范围）。
	matchRecycleBatchItem := func(p string, prefix byte) (string, string, bool) {
		if dir, base, ok := parseLocalRecycleBinPath(p); ok && isRecycleBinItemName(base, prefix) {
			return dir, base, true
		}
		clean := filepath.Clean(strings.TrimSpace(p))
		if strings.HasPrefix(clean, `\\`) && !strings.HasPrefix(clean, `\\?\`) {
			return "", "", false
		}
		base := filepath.Base(clean)
		if !isRecycleBinItemName(base, prefix) {
			return "", "", false
		}
		sidDir := filepath.Dir(clean)
		rbDir := filepath.Dir(sidDir)
		if strings.EqualFold(filepath.Base(rbDir), "$RECYCLE.BIN") && isWindowsSIDFolderName(filepath.Base(sidDir)) {
			return sidDir, base, true
		}
		return "", "", false
	}
	infoIdxByKey := make(map[string]int, 8)
	for i, p := range fullPaths {
		if dir, base, ok := matchRecycleBatchItem(p, 'i'); ok {
			infoIdxByKey[WindowsDeletePath(filepath.Join(dir, "$I"+base[2:]))] = i
		}
	}
	pairedInfoForR := make(map[int]int, 8)
	deferredInfo := make(map[int]bool, 8)
	for i, p := range fullPaths {
		if dir, base, ok := matchRecycleBatchItem(p, 'r'); ok {
			compKey := WindowsDeletePath(filepath.Join(dir, "$I"+base[2:]))
			if iIdx, exists := infoIdxByKey[compKey]; exists && iIdx != i && !deferredInfo[iIdx] {
				pairedInfoForR[i] = iIdx
				deferredInfo[iIdx] = true
			}
		}
	}

	validIdx := make([]int, 0, len(fullPaths))
	for i, p := range fullPaths {
		if deferredInfo[i] {
			continue
		}
		if IsProtectedPathForFS(p, false, resolveEffectiveFileSystem(target, p)) {
			results[i] = DeleteItemResult{Err: ErrProtectedSystemPath}
			tracker.markItemDoneOnce(i)
			if iIdx, hasPaired := pairedInfoForR[i]; hasPaired {
				results[iIdx] = DeleteItemResult{Err: ErrProtectedSystemPath}
				tracker.markItemDoneOnce(iIdx)
			}
			continue
		}
		validIdx = append(validIdx, i)
	}
	if len(validIdx) == 0 {
		return
	}

	batchWorkers := totalWorkers
	if len(validIdx) < batchWorkers {
		batchWorkers = len(validIdx)
	}
	if batchWorkers < 1 {
		batchWorkers = 1
	}
	innerWorkers := totalWorkers / batchWorkers
	if innerWorkers < 2 {
		innerWorkers = 2
	}

	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < batchWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				pos := int(next.Add(1) - 1)
				if pos >= len(validIdx) {
					return
				}
				idx := validIdx[pos]
				iIdx, hasPaired := pairedInfoForR[idx]
				if err := ctx.Err(); err != nil {
					results[idx] = DeleteItemResult{Err: err}
					if hasPaired {
						results[iIdx] = DeleteItemResult{Err: err}
					}
					continue
				}
				var expID *DeleteTargetIdentity
				if idx < len(expected) {
					expID = expected[idx]
				}
				if hasPaired {
					// Metadata may have changed while the operation waited in the queue.
					// Never delete a payload on the strength of a stale or unreadable record.
					var infoID *DeleteTargetIdentity
					if iIdx < len(expected) {
						infoID = expected[iIdx]
					}
					if !isValidRecycleBinInfoContent(fullPaths[iIdx]) || verifyWinPathIdentityStrict(fullPaths[iIdx], infoID, requireIdentity) != nil {
						err := &os.PathError{Op: "verify", Path: fullPaths[iIdx], Err: ErrTargetIdentityMismatch}
						results[idx] = DeleteItemResult{Err: err}
						results[iIdx] = DeleteItemResult{Err: err}
						tracker.markItemDoneOnce(idx)
						tracker.markItemDoneOnce(iIdx)
						continue
					}
				}
				var itemStats deleteItemCounters
				results[idx] = deleteTargetInternal(ctx, target, fullPaths[idx], expID, requireIdentity, true, innerWorkers, idx, tracker, &itemStats, hl)
				tracker.markItemDoneOnce(idx)

				if hasPaired {
					if (results[idx].Err == nil || results[idx].Removed) && ctx.Err() == nil {
						var pairExp *DeleteTargetIdentity
						if iIdx < len(expected) {
							pairExp = expected[iIdx]
						}
						var pairStats deleteItemCounters
						results[iIdx] = deleteTargetInternal(ctx, target, fullPaths[iIdx], pairExp, requireIdentity, true, 1, iIdx, tracker, &pairStats, hl)
						tracker.markItemDoneOnce(iIdx)
					} else {
						cause := results[idx].Err
						if cause == nil {
							cause = ctx.Err()
						}
						if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
							results[iIdx] = DeleteItemResult{Err: cause}
						} else {
							results[iIdx] = DeleteItemResult{
								Err: fmt.Errorf("kept Recycle Bin metadata because paired payload could not be removed: %w", cause),
							}
						}
						tracker.markItemDoneOnce(iIdx)
					}
				}
			}
		}()
	}
	wg.Wait()
}

// ProbeMissingPaths 批量核验指定路径在磁盘（本地 Windows 或 WSL）上是否已不存在，供取消/部分失败后的局部树刷新精准同步已删文件与目录 (#17)。
func ProbeMissingPaths(target ScanTarget, paths []string) map[string]bool {
	return ProbeMissingPathsContext(context.Background(), target, paths)
}

func ProbeMissingPathsContext(ctx context.Context, target ScanTarget, paths []string) map[string]bool {
	out := make(map[string]bool, len(paths))
	if len(paths) == 0 {
		return out
	}
	if target.Kind == TargetWSL {
		ids := captureWSLIdentities(ctx, target, paths)
		for i, id := range ids {
			if id != nil && id.Missing {
				out[paths[i]] = true
			}
		}
		return out
	}
	for _, p := range paths {
		if ctx.Err() != nil {
			break
		}
		if _, err := os.Lstat(toLongWinPath(filepath.Clean(p))); os.IsNotExist(err) {
			out[p] = true
		}
	}
	return out
}

func deleteWindowsRecycleBinBatch(
	ctx context.Context,
	target ScanTarget,
	fullPaths []string,
	expected []*DeleteTargetIdentity,
	requireIdentity bool,
	results []DeleteItemResult,
	tracker *deleteProgressTracker,
) {
	type batchItem struct {
		origIdx int
		clean   string
		expID   *DeleteTargetIdentity
	}
	items := make([]batchItem, 0, len(fullPaths))
	for i, p := range fullPaths {
		if IsProtectedPathForFS(p, false, resolveEffectiveFileSystem(target, p)) {
			results[i] = DeleteItemResult{Err: ErrProtectedSystemPath}
			tracker.markItemDoneOnce(i)
			continue
		}
		clean := filepath.Clean(p)
		if err := validateWindowsRecycleBinPath(clean); err != nil {
			results[i] = DeleteItemResult{Err: fmt.Errorf("move to Recycle Bin failed: %w", err)}
			tracker.markItemDoneOnce(i)
			continue
		}
		var expID *DeleteTargetIdentity
		if i < len(expected) {
			expID = expected[i]
		}
		if err := verifyWinPathIdentityStrict(clean, expID, requireIdentity); err != nil {
			results[i] = DeleteItemResult{Err: err}
			tracker.markItemDoneOnce(i)
			continue
		}
		if expID != nil && expID.Missing {
			if _, statErr := os.Lstat(toLongWinPath(clean)); os.IsNotExist(statErr) {
				results[i] = DeleteItemResult{Started: true, Removed: true}
				tracker.markItemDoneOnce(i)
				continue
			}
		}
		items = append(items, batchItem{origIdx: i, clean: clean, expID: expID})
	}
	if len(items) == 0 {
		return
	}
	if err := ctx.Err(); err != nil {
		for _, it := range items {
			results[it.origIdx] = DeleteItemResult{Err: err}
		}
		return
	}

	cleanPaths := make([]string, len(items))
	trackerIndices := make([]int, len(items))
	expSlice := make([]*DeleteTargetIdentity, len(items))
	for i, it := range items {
		cleanPaths[i] = it.clean
		trackerIndices[i] = it.origIdx
		expSlice[i] = it.expID
		results[it.origIdx].Started = true
	}
	tracker.setCurrentPath(cleanPaths[0])

	handled, prepErrs, sinkItemErrs, perfErr, cancelled := moveBatchToRecycleBinViaIFileOperation(ctx, cleanPaths, trackerIndices, expSlice, requireIdentity, tracker)
	if handled {
		if errors.Is(perfErr, ErrTargetIdentityMismatch) {
			for i, it := range items {
				switch {
				case prepErrs[i] != nil:
					results[it.origIdx].Err = prepErrs[i]
				case sinkItemErrs[i] != nil:
					results[it.origIdx].Err = sinkItemErrs[i]
				case confirmRecycled(it.clean) == nil:
					results[it.origIdx].Removed = true
				default:
					results[it.origIdx].Err = perfErr
				}
				tracker.markItemDoneOnce(it.origIdx)
			}
			return
		}
		if perfErr == nil && !cancelled {
			for i, it := range items {
				if prepErrs[i] != nil {
					results[it.origIdx].Err = fmt.Errorf("move to Recycle Bin failed: %w", prepErrs[i])
					tracker.markItemDoneOnce(it.origIdx)
				} else if sinkItemErrs[i] != nil {
					results[it.origIdx].Err = sinkItemErrs[i]
					tracker.markItemDoneOnce(it.origIdx)
				} else if err := confirmRecycled(it.clean); err != nil {
					results[it.origIdx].Err = err
					tracker.markItemDoneOnce(it.origIdx)
				} else {
					results[it.origIdx].Removed = true
					tracker.markItemDoneOnce(it.origIdx)
				}
			}
			return
		}
		if cancelled || ctx.Err() != nil {
			cErr := ctx.Err()
			if cErr == nil {
				cErr = context.Canceled
			}
			for i, it := range items {
				if prepErrs[i] != nil {
					results[it.origIdx].Err = fmt.Errorf("move to Recycle Bin failed: %w", prepErrs[i])
					tracker.markItemDoneOnce(it.origIdx)
					continue
				}
				if sinkItemErrs[i] != nil {
					results[it.origIdx].Err = sinkItemErrs[i]
					tracker.markItemDoneOnce(it.origIdx)
					continue
				}
				if _, statErr := os.Lstat(toLongWinPath(it.clean)); os.IsNotExist(statErr) {
					results[it.origIdx].Removed = true
					tracker.markItemDoneOnce(it.origIdx)
					continue
				}
				results[it.origIdx].Err = cErr
			}
			return
		}
		// 批量事务部分失败：先采信逐项 COM 身份不匹配/单项失败结果，其余已移除项记成功，仍存项逐项精确重试
		for i, it := range items {
			if prepErrs[i] != nil {
				results[it.origIdx].Err = fmt.Errorf("move to Recycle Bin failed: %w", prepErrs[i])
				tracker.markItemDoneOnce(it.origIdx)
				continue
			}
			if sinkItemErrs[i] != nil {
				results[it.origIdx].Err = sinkItemErrs[i]
				tracker.markItemDoneOnce(it.origIdx)
				continue
			}
			if _, statErr := os.Lstat(toLongWinPath(it.clean)); os.IsNotExist(statErr) {
				results[it.origIdx].Removed = true
				tracker.markItemDoneOnce(it.origIdx)
				continue
			}
			if err := ctx.Err(); err != nil {
				results[it.origIdx].Err = err
				continue
			}
			results[it.origIdx] = deleteTargetInternal(ctx, target, it.clean, it.expID, requireIdentity, false, 1, it.origIdx, tracker, nil, nil)
			tracker.markItemDoneOnce(it.origIdx)
		}
		return
	}

	// COM 不可用时降级到 SHFileOperationW（启用身份校验时逐项即时核验缩小时间窗，否则按 16 项分块）
	shChunkSize := 16
	if requireIdentity {
		shChunkSize = 1
	}
	for start := 0; start < len(items); start += shChunkSize {
		if err := ctx.Err(); err != nil {
			for _, it := range items[start:] {
				results[it.origIdx].Err = err
			}
			return
		}
		end := start + shChunkSize
		if end > len(items) {
			end = len(items)
		}
		chunkItems := items[start:end]
		var chunkPaths []string
		var validChunk []batchItem
		for _, it := range chunkItems {
			if err := verifyWinPathIdentityStrict(it.clean, it.expID, requireIdentity); err != nil {
				results[it.origIdx].Err = err
				tracker.markItemDoneOnce(it.origIdx)
				continue
			}
			chunkPaths = append(chunkPaths, it.clean)
			validChunk = append(validChunk, it)
		}
		if len(chunkPaths) == 0 {
			continue
		}
		tracker.setCurrentPath(chunkPaths[0])
		if err := moveBatchToRecycleBinViaSHFileOp(chunkPaths); err != nil {
			for _, it := range validChunk {
				if _, statErr := os.Lstat(toLongWinPath(it.clean)); os.IsNotExist(statErr) {
					results[it.origIdx].Removed = true
					tracker.markItemDoneOnce(it.origIdx)
					continue
				}
				if ctxErr := ctx.Err(); ctxErr != nil {
					results[it.origIdx].Err = ctxErr
					continue
				}
				results[it.origIdx] = deleteTargetInternal(ctx, target, it.clean, it.expID, requireIdentity, false, 1, it.origIdx, tracker, nil, nil)
				tracker.markItemDoneOnce(it.origIdx)
			}
		} else {
			for _, it := range validChunk {
				err := confirmRecycled(it.clean)
				results[it.origIdx].Err = err
				results[it.origIdx].Removed = err == nil
				tracker.markItemDoneOnce(it.origIdx)
			}
		}
	}
}

func validateWindowsRecycleBinPath(cleanPath string) error {
	if strings.HasPrefix(cleanPath, `\\`) {
		return errors.New("network UNC path does not support Windows Recycle Bin; use permanent delete if intended")
	}
	if len(cleanPath) >= 2 && cleanPath[1] == ':' {
		root := strings.ToUpper(cleanPath[:2]) + `\`
		if dt := getDriveType(root); dt == driveRemote {
			return errors.New("network drive does not support Windows Recycle Bin; use permanent delete if intended")
		}
	}
	return nil
}

func confirmRecycled(cleanPath string) error {
	_, err := os.Lstat(toLongWinPath(cleanPath))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot verify recycle operation: %w", err)
	}
	return &os.PathError{Op: "recycle", Path: cleanPath, Err: errors.New("item is still present")}
}

// moveToWindowsRecycleBin 优先使用 Win8+ COM IFileOperation + FOFX_RECYCLEONDELETE + ProgressSink（支持中途取消与 PreDeleteItem 即时身份核验），
// 在网络盘、禁用回收站或超大容量等场景下明确报错拒绝，彻底杜绝静默永久删除；老系统回退时强制带 FOF_WANTNUKEWARNING。
func moveToWindowsRecycleBin(ctx context.Context, cleanPath string, expectedID *DeleteTargetIdentity, requireIdentity bool, itemIdx int, tracker *deleteProgressTracker) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateWindowsRecycleBinPath(cleanPath); err != nil {
		return err
	}

	if handled, prepErrs, sinkItemErrs, perfErr, cancelled := moveBatchToRecycleBinViaIFileOperation(
		ctx,
		[]string{cleanPath},
		[]int{itemIdx},
		[]*DeleteTargetIdentity{expectedID},
		requireIdentity,
		tracker,
	); handled {
		if len(prepErrs) > 0 && prepErrs[0] != nil {
			return prepErrs[0]
		}
		if len(sinkItemErrs) > 0 && sinkItemErrs[0] != nil {
			return sinkItemErrs[0]
		}
		if cancelled || (perfErr != nil && ctx.Err() != nil) {
			if _, statErr := os.Lstat(toLongWinPath(cleanPath)); os.IsNotExist(statErr) {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return context.Canceled
		}
		if perfErr != nil {
			return perfErr
		}
		return confirmRecycled(cleanPath)
	}

	if err := verifyWinPathIdentityStrict(cleanPath, expectedID, requireIdentity); err != nil {
		return err
	}
	if err := moveBatchToRecycleBinViaSHFileOp([]string{cleanPath}); err != nil {
		return err
	}
	return confirmRecycled(cleanPath)
}

func moveBatchToRecycleBinViaSHFileOp(cleanPaths []string) error {
	if len(cleanPaths) == 0 {
		return nil
	}
	u16 := make([]uint16, 0, len(cleanPaths)*64+2)
	for _, p := range cleanPaths {
		seg, err := windows.UTF16FromString(p)
		if err != nil {
			return err
		}
		u16 = append(u16, seg...)
	}
	u16 = append(u16, 0)
	op := shFileOpStructW{
		WFunc:  foDelete,
		PFrom:  &u16[0],
		FFlags: fofAllowUndo | fofWantNukeWarning | fofNoConfirmation | fofSilent | fofNoErrorUI,
	}
	ret, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if ret != 0 {
		return fmt.Errorf("SHFileOperationW error code 0x%X", ret)
	}
	if op.FAnyOperationsAborted != 0 {
		return errors.New("recycle bin operation aborted")
	}
	return nil
}

func moveBatchToRecycleBinViaIFileOperation(
	ctx context.Context,
	cleanPaths []string,
	trackerIndices []int,
	expected []*DeleteTargetIdentity,
	requireIdentity bool,
	tracker *deleteProgressTracker,
) (handled bool, prepErrs []error, sinkItemErrs []error, perfErr error, cancelled bool) {
	if len(cleanPaths) == 0 {
		return true, nil, nil, nil, false
	}
	prepErrs = make([]error, len(cleanPaths))
	sinkItemErrs = make([]error, len(cleanPaths))
	if ctx != nil && ctx.Err() != nil {
		return true, prepErrs, sinkItemErrs, ctx.Err(), true
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hrInit, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hrInit) >= 0 {
		defer procCoUninitializeAct.Call()
	}

	var fileOp *comObj
	hrCreate, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOperation)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIFileOperation)),
		uintptr(unsafe.Pointer(&fileOp)),
	)
	if int32(hrCreate) < 0 || fileOp == nil {
		if requireIdentity {
			return true, prepErrs, sinkItemErrs, fmt.Errorf("cannot verify recycle operation (0x%08X)", uint32(hrCreate)), false
		}
		return false, nil, nil, nil, false
	}
	defer fileOp.release()

	// FOFX_RECYCLEONDELETE 明确要求移入回收站，无法回收时直接失败而不是静默永久删除
	flags := uintptr(fofAllowUndo | fofSilent | fofNoConfirmation | fofNoErrorUI | fofWantNukeWarning | fofxRecycleOnDel)
	hrFlags, _, _ := syscall.SyscallN(fileOp.vtbl[5], fileOp.ptr(), flags) // SetOperationFlags
	if int32(hrFlags) < 0 {
		return true, prepErrs, sinkItemErrs, fmt.Errorf("IFileOperation.SetOperationFlags failed: 0x%08X", uint32(hrFlags)), false
	}

	// 挂载 COM IFileOperationProgressSink：逐项 PreDeleteItem 即时核验身份 + 响应取消 + PostDeleteItem 逐项记录真实 HRESULT
	var cookie uint32
	sink := newPinnedRecycleSink(ctx, tracker, cleanPaths, trackerIndices, expected, requireIdentity)
	defer sink.close()
	hrAdv, _, _ := syscall.SyscallN(fileOp.vtbl[3], fileOp.ptr(), sink.ptr(), uintptr(unsafe.Pointer(&cookie)))
	if int32(hrAdv) < 0 {
		return true, prepErrs, sinkItemErrs, fmt.Errorf("IFileOperation.Advise failed: 0x%08X", uint32(hrAdv)), false
	}
	defer syscall.SyscallN(fileOp.vtbl[4], fileOp.ptr(), uintptr(cookie))

	queued := 0
	for i, cleanPath := range cleanPaths {
		if ctx != nil && ctx.Err() != nil {
			return true, prepErrs, sinkItemErrs, ctx.Err(), true
		}
		u16, uerr := windows.UTF16PtrFromString(cleanPath)
		if uerr != nil {
			prepErrs[i] = uerr
			continue
		}
		var shellItem *comObj
		hrItem, _, _ := procSHCreateItemFromParsingNm.Call(
			uintptr(unsafe.Pointer(u16)),
			0,
			uintptr(unsafe.Pointer(&iidIShellItem)),
			uintptr(unsafe.Pointer(&shellItem)),
		)
		if int32(hrItem) < 0 || shellItem == nil {
			prepErrs[i] = fmt.Errorf("SHCreateItemFromParsingName failed: 0x%08X", uint32(hrItem))
			continue
		}
		hrDel, _, _ := syscall.SyscallN(fileOp.vtbl[18], fileOp.ptr(), shellItem.ptr(), 0) // DeleteItem
		shellItem.release()
		if int32(hrDel) < 0 {
			prepErrs[i] = fmt.Errorf("IFileOperation.DeleteItem failed: 0x%08X", uint32(hrDel))
			continue
		}
		queued++
	}
	if queued == 0 {
		return true, prepErrs, sinkItemErrs, nil, false
	}

	hrPerf, _, _ := syscall.SyscallN(fileOp.vtbl[21], fileOp.ptr()) // PerformOperations
	var aborted int32
	hrAbort, _, _ := syscall.SyscallN(fileOp.vtbl[22], fileOp.ptr(), uintptr(unsafe.Pointer(&aborted))) // GetAnyOperationsAborted

	// 提取每项在 PreDeleteItem/PostDeleteItem 中的精确结果，杜绝整体 S_OK 掩盖单项失败或身份不匹配
	for i, cleanPath := range cleanPaths {
		if prepErrs[i] != nil {
			continue
		}
		if sink.wasMismatched(cleanPath) {
			sinkItemErrs[i] = &os.PathError{Op: "recycle", Path: cleanPath, Err: ErrTargetIdentityMismatch}
			continue
		}
		if hr, seen := sink.itemResult(cleanPath); seen && hr != 0 {
			if uint32(hr) == uint32(hrCopyEngineUserCancelled) {
				sinkItemErrs[i] = context.Canceled
			} else {
				sinkItemErrs[i] = fmt.Errorf("move to Recycle Bin failed (0x%08X)", uint32(hr))
			}
		}
	}

	if sink.state.guardFailed.Load() || int32(hrAbort) < 0 {
		for i, p := range cleanPaths {
			if prepErrs[i] == nil && sinkItemErrs[i] == nil && confirmRecycled(p) != nil {
				sinkItemErrs[i] = &os.PathError{Op: "recycle", Path: p, Err: ErrTargetIdentityMismatch}
			}
		}
		return true, prepErrs, sinkItemErrs, ErrTargetIdentityMismatch, false
	}
	sinkCancelled := sink.wasCancelled()
	if uint32(hrPerf) == uint32(hrCopyEngineUserCancelled) || (sinkCancelled && (int32(hrPerf) < 0 || aborted != 0)) {
		return true, prepErrs, sinkItemErrs, context.Canceled, true
	}
	if int32(hrPerf) < 0 {
		return true, prepErrs, sinkItemErrs, fmt.Errorf("cannot move to Recycle Bin (0x%08X; Recycle Bin may be disabled or file too large)", uint32(hrPerf)), false
	}
	if aborted != 0 {
		if ctx != nil && ctx.Err() != nil {
			return true, prepErrs, sinkItemErrs, ctx.Err(), true
		}
		return true, prepErrs, sinkItemErrs, errors.New("recycle bin operation aborted"), false
	}
	return true, prepErrs, sinkItemErrs, nil, false
}

// RevealInExplorer 在 Windows 资源管理器中打开并高亮选中目标路径（自动支持 WSL UNC 映射）
func RevealInExplorer(target ScanTarget, fullPath string, isDir bool) error {
	winPath := fullPath
	if target.Kind == TargetWSL {
		winPath = WSLPathToUNC(target.Distro, fullPath)
		if winPath == "" {
			return ErrWSLWindowsPath
		}
	}
	if strings.TrimSpace(winPath) == "" {
		return errors.New("empty path")
	}
	var cmd *exec.Cmd
	if isDir {
		cmd = exec.Command("explorer.exe", winPath)
	} else {
		cmd = exec.Command("explorer.exe", "/select,"+winPath)
	}
	return cmd.Start()
}
