//go:build windows

package wintweak

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

const imeSchema = 2

// 维护页和更新记录共享同一个当前用户输入法事务。
var imeTransaction sync.Mutex

func imeBackupError(err error) error {
	return i18n.NewError("t_wintweak_err_pre_backup_failed", "回退前保护备份失败（已中止还原）", nil, err)
}

func readIMESnapshot(path string) (IMECleanupSnapshot, error) {
	var snap IMECleanupSnapshot
	info, err := os.Lstat(path)
	if err != nil {
		return snap, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return snap, imeUnsafeError()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return snap, imeUnsafeError()
	}
	if snap.SchemaVersion == 1 {
		return snap, legacyIMESnapshotError()
	}
	if snap.SchemaVersion != imeSchema || snap.Owner == "" {
		return snap, imeUnsafeError()
	}
	return snap, nil
}

// 基线永远不是“上次清理”。回滚后的保护快照只供更新记录撤销使用。
func LatestIMECleanupSnapshot(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", imeBackupError(nil)
	}
	owner, err := imeOwner(defaultIMECleanupScope())
	if err != nil {
		return "", err
	}
	return latestIMESnapshot(dir, owner, "")
}

func latestIMESnapshot(dir, owner, requested string) (string, error) {
	all, err := appcfg.ListSnapshots(dir, "win11_tweak", IMECleanupTargetPath)
	if err != nil {
		return "", err
	}
	consumed := map[string]bool{}
	for _, meta := range all {
		if meta.IsBaseline || !strings.HasSuffix(meta.FileName, ".ime_cleanup.json") {
			continue
		}
		snap, err := readIMESnapshot(meta.SnapPath)
		if err != nil {
			return "", err
		}
		if snap.Owner != owner {
			continue
		}
		if !snap.Complete {
			continue
		}
		if snap.Reverts != "" {
			consumed[snap.Reverts] = true
		}
		if requested != "" {
			if !strings.EqualFold(filepath.Clean(requested), filepath.Clean(meta.SnapPath)) {
				continue
			}
			if consumed[meta.FileName] {
				return "", imeChangedError()
			}
			return meta.SnapPath, nil
		}
		if snap.Cleanup && !consumed[meta.FileName] {
			return meta.SnapPath, nil
		}
	}
	if requested != "" {
		return "", imeUnsafeError()
	}
	if old, err := appcfg.ListSnapshots(dir, "win11_tweak", legacyIMETargetPath); err != nil {
		return "", err
	} else if len(old) > 0 {
		return "", legacyIMESnapshotError()
	}
	return "", nil
}

func captureIMEState(ctx context.Context, scope imeCleanupScope) (imeImage, IMECleanupState, []IMERemovedLangEntry, error) {
	img, st, err := readIMEState(scope)
	if err != nil {
		return img, st, nil, err
	}
	var rows []IMERemovedLangEntry
	if scope.UseWinLangCmdlets {
		rows, err = queryIMELanguages(ctx, scope)
		if err != nil {
			return img, st, nil, err
		}
		if len(rows) != len(img.Languages) {
			return img, st, nil, imeChangedError()
		}
		for i, row := range rows {
			if !strings.EqualFold(row.LanguageTag, img.Languages[i]) {
				return img, st, nil, imeChangedError()
			}
			if IsTraditionalChineseLangTag(row.LanguageTag) {
				img.Win = append(img.Win, row)
			}
		}
	}
	return img, st, rows, img.validate(scope)
}

func cleanExtraTraditionalIMEScoped(ctx context.Context, dir string, scope imeCleanupScope, confirmed IMECleanupState) (IMECleanupResult, error) {
	imeTransaction.Lock()
	defer imeTransaction.Unlock()
	var res IMECleanupResult
	if strings.TrimSpace(dir) == "" {
		return res, imeBackupError(nil)
	}
	owner, err := imeOwner(scope)
	if err != nil {
		return res, err
	}
	before, st, rows, err := captureIMEState(ctx, scope)
	if err != nil {
		return res, err
	}
	if !st.Supported {
		return res, i18n.NewError("t_wintweak_err_ime_cleanup_unsupported", "当前系统未配置可安全清理的简体中文输入语言列表", nil, nil)
	}
	if !confirmed.HasExtraTraditional || !confirmed.Supported || confirmed.Revision == "" || confirmed.Revision != st.Revision {
		return res, imeChangedError()
	}
	after, err := imeCleanTarget(scope, before, st, rows)
	if err != nil {
		return res, err
	}
	rec := IMECleanupSnapshot{SchemaVersion: imeSchema, CreatedAt: time.Now().UTC(), Owner: owner, Cleanup: true, Before: before, After: after}
	res, err = executeIMEChange(ctx, dir, scope, st, rows, rec)
	for _, items := range [][]string{st.DetectedLangTags, st.DetectedPreloadIDs, st.DetectedCTFLangIDs} {
		for _, v := range items {
			res.RemovedItems = appendUniqueCI(res.RemovedItems, v)
		}
	}
	if st.HasWinUIOverrideLock {
		res.RemovedItems = append(res.RemovedItems, "WindowsOverride")
	}
	if st.InputMethodOverride != "" {
		res.RemovedItems = append(res.RemovedItems, "InputMethodOverride")
	}
	return res, err
}

func restoreExtraTraditionalIMEScoped(ctx context.Context, path, dir string, scope imeCleanupScope) (IMECleanupResult, error) {
	imeTransaction.Lock()
	defer imeTransaction.Unlock()
	var res IMECleanupResult
	if strings.TrimSpace(dir) == "" {
		return res, imeBackupError(nil)
	}
	owner, err := imeOwner(scope)
	if err != nil {
		return res, err
	}
	snap, err := readIMESnapshot(path)
	if err != nil {
		return res, err
	}
	if base, ok := appcfg.GetBaselineSnapshot(dir, "win11_tweak", IMECleanupTargetPath); ok && strings.EqualFold(filepath.Clean(path), filepath.Clean(base.SnapPath)) {
		// 只有明确选择基线时才可使用首次清理对应的已完成记录。
		all, listErr := appcfg.ListSnapshots(dir, "win11_tweak", IMECleanupTargetPath)
		if listErr != nil {
			return res, listErr
		}
		for _, meta := range all {
			if meta.IsBaseline || !strings.HasSuffix(meta.FileName, ".ime_cleanup.json") {
				continue
			}
			candidate, readErr := readIMESnapshot(meta.SnapPath)
			if readErr == nil && candidate.Complete && candidate.Owner == snap.Owner && candidate.CreatedAt.Equal(snap.CreatedAt) && reflect.DeepEqual(snap.Before, candidate.Before) {
				snap, path = candidate, meta.SnapPath
				break
			}
		}
	}
	if snap.Owner != owner || !snap.Complete {
		return res, imeUnsafeError()
	}
	if _, err := latestIMESnapshot(dir, owner, path); err != nil {
		return res, err
	}
	if err := snap.Before.validate(scope); err != nil {
		return res, err
	}
	if err := snap.After.validate(scope); err != nil {
		return res, err
	}
	before, st, rows, err := captureIMEState(ctx, scope)
	if err != nil {
		return res, err
	}
	if !snap.Cleanup && !st.Supported {
		return res, imeChangedError()
	}
	after, skipped := imeRestoreTarget(scope, before, snap)
	if reflect.DeepEqual(before, after) {
		res.Skipped = skipped
		if len(skipped) > 0 {
			return res, nil
		}
		return res, imeChangedError()
	}
	rec := IMECleanupSnapshot{SchemaVersion: imeSchema, CreatedAt: time.Now().UTC(), Owner: owner, Cleanup: !snap.Cleanup, Reverts: filepath.Base(path), Before: before, After: after}
	res, err = executeIMEChange(ctx, dir, scope, st, rows, rec)
	res.Skipped = skipped
	return res, err
}

func saveIMEIntent(dir string, snap IMECleanupSnapshot) (appcfg.SnapshotMeta, error) {
	if strings.TrimSpace(dir) == "" {
		return appcfg.SnapshotMeta{}, imeBackupError(nil)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return appcfg.SnapshotMeta{}, err
	}
	meta, err := appcfg.CreateRawSnapshotBytes(dir, "win11_tweak", IMECleanupTargetPath, ".ime_cleanup.json", raw, 20)
	if err != nil || meta.SnapPath == "" {
		return appcfg.SnapshotMeta{}, imeBackupError(err)
	}
	return meta, nil
}

func finishIMERecord(meta appcfg.SnapshotMeta, snap IMECleanupSnapshot) error {
	snap.Complete = true
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if err := appcfg.AtomicWriteFile(meta.SnapPath, raw, 0600); err != nil {
		return err
	}
	// 此处只清理本次新建的预写副本，不触碰已有历史文件。
	_ = os.Remove(meta.SnapPath + ".bak")
	return nil
}

func executeIMEChange(ctx context.Context, dir string, scope imeCleanupScope, st IMECleanupState, rows []IMERemovedLangEntry, rec IMECleanupSnapshot) (IMECleanupResult, error) {
	before, after := rec.Before, rec.After
	res := IMECleanupResult{KeptLangTags: after.Languages}
	if err := after.validate(scope); err != nil {
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	needsLanguage := !sameIMETags(before.Languages, after.Languages)
	res.ChangedWinUIOverride = !reflect.DeepEqual(before.WindowsOverride, after.WindowsOverride)
	usePS := scope.UseWinLangCmdlets && (needsLanguage || res.ChangedWinUIOverride || !reflect.DeepEqual(before.InputOverride, after.InputOverride))
	var req imeLanguageRequest
	var err error
	if usePS {
		req, err = imeListRequest(before, after, rows, rec.Cleanup)
		if err != nil {
			return res, err
		}
	}
	meta, err := saveIMEIntent(dir, rec)
	if err != nil {
		return res, err
	}
	_, now, err := readIMEState(scope)
	if err != nil {
		return res, err
	}
	if now.Revision != st.Revision {
		return res, imeChangedError()
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if usePS {
		err = applyIMELanguages(ctx, scope, req)
		if errors.Is(err, errIMEPrecondition) {
			return res, err
		}
	}
	if err == nil {
		err = applyIMERegistry(scope, before, after, usePS)
	}
	actual, _, readErr := readIMEState(scope)
	if readErr != nil {
		return res, errors.Join(err, readErr)
	}
	actual.Win = after.Win
	if err != nil || !sameIMEState(actual, after) {
		if err == nil {
			err = imeChangedError()
		}
		if sameIMEState(actual, before) {
			return res, err
		}
		// 失败也要保留已写入部分的恢复入口，未执行的操作不能宣称已完成。
		actual.Win = nil
		if scope.UseWinLangCmdlets {
			current, _, _, captureErr := captureIMEState(ctx, scope)
			if captureErr != nil {
				return res, errors.Join(err, captureErr)
			}
			actual = current
		}
	}
	rec.After = actual
	if werr := finishIMERecord(meta, rec); werr != nil {
		return res, errors.Join(err, werr)
	}
	res.SnapshotMeta = meta
	if err != nil {
		return res, err
	}
	res.RequiresSignOut = res.ChangedWinUIOverride
	if rec.Cleanup && scope.UnloadLiveHKLs {
		removed := map[string]bool{}
		for _, r := range []string{"0404", "0c04", "1404"} {
			if !reflect.DeepEqual(imeRegionState(scope, before, r), imeRegionState(scope, actual, r)) {
				removed[r] = true
			}
		}
		var probeErr error
		res.UnloadedLiveCount, res.StillLoadedCount, probeErr = scope.unloadLayouts(removed)
		res.LayoutStatusUnknown = probeErr != nil
		res.RequiresSignOut = res.RequiresSignOut || res.LayoutStatusUnknown || res.StillLoadedCount > 0
	}
	return res, nil
}

func sameIMEState(a, b imeImage) bool {
	return sameIMETags(a.Languages, b.Languages) && slices.Equal(a.Preload, b.Preload) && slices.Equal(a.SortOrder, b.SortOrder) &&
		reflect.DeepEqual(a.InputOverride, b.InputOverride) && reflect.DeepEqual(a.WindowsOverride, b.WindowsOverride) &&
		reflect.DeepEqual(a.Tips, b.Tips) && reflect.DeepEqual(a.Trees, b.Trees)
}
