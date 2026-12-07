package junkcleaner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/drivers/winclean"
	"agent_deck/internal/drivers/windrv"
	"agent_deck/internal/kit/winfs"
)

// EcoCacheAdapter 是纯逻辑引擎消费开发生态缓存的抽象适配器（避免根包依赖 core/host）。
type EcoCacheAdapter interface {
	ScanEcoCaches(ctx context.Context) []EcoCacheSummary
	CleanEcoCache(ctx context.Context, id string) (int64, error)
}

// EcoCacheSummary 对应跨模块传入的开发生态缓存轻量数据。
type EcoCacheSummary struct {
	ID             string
	Name           string
	Ecosystem      string
	Path           string
	SizeBytes      int64
	FileCount      int
	CleanCmd       string
	Caution        bool
	CanDirectClean bool
}

// ScannedItem 描述单条清理项完成扫描后的实时体积、文件数、进程冲突与安全状态。
type ScannedItem struct {
	Rule             CleanRule              `json:"rule"`
	SizeBytes        int64                  `json:"sizeBytes"`
	FileCount        int                    `json:"fileCount"`
	LockedSkipped    int                    `json:"lockedSkipped,omitempty"`
	RunningConflicts []string               `json:"runningConflicts,omitempty"`
	SamplePaths      []string               `json:"samplePaths,omitempty"`
	DriverPackages   []windrv.DriverPackage `json:"driverPackages,omitempty"`
	DownloadFiles    []string               `json:"downloadFiles,omitempty"`
}

// ScanReport 汇总一次全量垃圾清理扫描报告。
type ScanReport struct {
	Items            []ScannedItem               `json:"items"`
	SafeTotalBytes   int64                       `json:"safeTotalBytes"`
	ReviewTotalBytes int64                       `json:"reviewTotalBytes"`
	WinSxSBytes      int64                       `json:"winSxSBytes"`
	WindowsOldBytes  int64                       `json:"windowsOldBytes"`
	MSIOrphanReport  winclean.MSIOrphanReport    `json:"msiOrphanReport"`
	Winapp2Stats     winclean.Winapp2ImportStats `json:"winapp2Stats"`
	ScannedAt        time.Time                   `json:"scannedAt"`
	ElapsedMs        int64                       `json:"elapsedMs"`
}

// CleanPreview 描述清理前二次确认弹窗所需的全量影响与策略预检摘要。
type CleanPreview struct {
	SelectedCount    int                        `json:"selectedCount"`
	EstimatedBytes   int64                      `json:"estimatedBytes"`
	DeleteMode       string                     `json:"deleteMode"`
	NeedsAdmin       bool                       `json:"needsAdmin"`
	ConflictWarnings []string                   `json:"conflictWarnings,omitempty"`
	RecycleWarnings  []winfs.RecyclePolicyCheck `json:"recycleWarnings,omitempty"`
}

// CleanResult 汇总一次清理执行完成后的精确空间释放、移入回收站体积、跳过原因与占用解锁路径。
type CleanResult struct {
	FreedBytes      int64     `json:"freedBytes"`
	RecycledBytes   int64     `json:"recycledBytes,omitempty"`
	CleanedItems    int       `json:"cleanedItems"`
	DeletedFiles    int       `json:"deletedFiles"`
	SkippedLocked   int       `json:"skippedLocked"`
	SkippedConflict int       `json:"skippedConflict"`
	LockedPaths     []string  `json:"lockedPaths,omitempty"`
	Errors          []string  `json:"errors,omitempty"`
	RebootRequired  bool      `json:"rebootRequired,omitempty"`
	Cancelled       bool      `json:"cancelled,omitempty"`
	FinishedAt      time.Time `json:"finishedAt"`
}

// CleanExecOptions 控制批量清理时的删除方式、排除路径、保护驱动清单与删前备份目录。
type CleanExecOptions struct {
	DeleteMode       string
	BackupRoot       string
	ExcludePaths     []string
	ProtectedDrivers map[string]bool
}

// AuditRecord 记录每次垃圾清理执行的 JSONL 审计日志。
type AuditRecord struct {
	Timestamp     time.Time `json:"timestamp"`
	Action        string    `json:"action"` // clean | clean_artifacts | dism | windows_old | msi_quarantine | msi_restore
	DeleteMode    string    `json:"deleteMode,omitempty"`
	ItemCount     int       `json:"itemCount"`
	DeletedFiles  int       `json:"deletedFiles"`
	FreedBytes    int64     `json:"freedBytes"`
	RecycledBytes int64     `json:"recycledBytes,omitempty"`
	SkippedLocked int       `json:"skippedLocked,omitempty"`
	Summary       string    `json:"summary"`
	Error         string    `json:"error,omitempty"`
}

// Engine 是垃圾清理垂直业务域纯逻辑核心引擎（零 UI 依赖）。
type Engine struct {
	LogsDir               string
	Eco                   EcoCacheAdapter
	ProtectedDriverKeysFn func() map[string]bool // 可选：从宿主配置读取用户锁定的驱动保护键（零跨模块 import）
	emptyRecycleBin       func(string) error
}

// NewEngine 创建垃圾清理核心逻辑引擎。
func NewEngine(logsDir string, eco EcoCacheAdapter) *Engine {
	return &Engine{LogsDir: logsDir, Eco: eco}
}

// Scan 执行分层并发扫描：内置系统/浏览器/软件规则 + 开发生态缓存 + 过期旧驱动 + 可选严筛 Winapp2.ini + 重型系统维护体积预估。
func (e *Engine) Scan(ctx context.Context, cfg Config, onProgress func(stage string, done, total int)) (ScanReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	rep := ScanReport{ScannedAt: time.Now()}

	runningProcs := winclean.SnapshotRunningProcesses()
	excludeSet := buildExcludeChecker(cfg.ExcludePaths)

	rules := BuiltinRules()
	// 1. 若用户手动配置了外部 Winapp2.ini，实时执行零 RegKey + 55+ 敏感词净化过滤
	if p := strings.TrimSpace(cfg.Winapp2Path); p != "" {
		if wRules, stats, err := winclean.ParseSafeWinapp2File(p); err == nil {
			rep.Winapp2Stats = stats
			for _, wr := range wRules {
				var tSpecs []TargetDirSpec
				for _, wt := range wr.Targets {
					tSpecs = append(tSpecs, TargetDirSpec{
						AllowedRoot: wt.Dir,
						Path:        wt.Dir,
						Patterns:    wt.Patterns,
						Recurse:     wt.Recurse,
						KeepRoot:    !wt.RemoveSelf,
					})
				}
				rules = append(rules, CleanRule{
					ID:             wr.ID,
					Category:       winclean.CatCommunity,
					Kind:           KindWinapp2Rule,
					Tier:           winclean.TierReview,
					DefaultChecked: false,
					NeedsAdmin:     wr.NeedsAdmin,
					TitleLiteral:   wr.Name,
					WhatKey:        "t_cleaner_exp_winapp2_what",
					WhyKey:         "t_cleaner_exp_winapp2_why",
					EffectKey:      "t_cleaner_exp_winapp2_effect",
					Targets:        tSpecs,
				})
			}
		}
	}

	totalSteps := len(rules) + 4
	var mu sync.Mutex
	scannedItems := make([]ScannedItem, 0, len(rules)+16)
	doneSteps := 0
	lastProg := time.Now()
	reportProg := func(stage string) {
		doneSteps++
		if onProgress != nil && (time.Since(lastProg) >= 100*time.Millisecond || doneSteps >= totalSteps) {
			lastProg = time.Now()
			onProgress(stage, doneSteps, totalSteps)
		}
	}

	// 2. 并发扫描常规与外部规则（限制并发 6 避免 IO 抖动）
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, r := range rules {
		rule := r
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			it := scanSingleRule(ctx, rule, runningProcs, excludeSet)
			mu.Lock()
			if it.SizeBytes > 0 || it.Rule.Kind == KindRecycleBin || it.Rule.Kind == KindWUDownload {
				scannedItems = append(scannedItems, it)
			}
			reportProg(rule.ID)
			mu.Unlock()
		}()
	}

	// 3. 并发联动扫描开发生态缓存（通过 EcoCacheAdapter，无水平模块依赖）
	wg.Add(1)
	go func() {
		defer wg.Done()
		if e.Eco == nil || ctx.Err() != nil {
			return
		}
		ecos := e.Eco.ScanEcoCaches(ctx)
		mu.Lock()
		for _, ec := range ecos {
			if ec.SizeBytes <= 0 {
				continue
			}
			tier := winclean.TierSafe
			defCheck := true
			if ec.Caution {
				tier = winclean.TierReview
				defCheck = false
			}
			scannedItems = append(scannedItems, ScannedItem{
				Rule: CleanRule{
					ID:             "eco_" + ec.ID,
					Category:       winclean.CatDevEco,
					Kind:           KindEcoCache,
					Tier:           tier,
					DefaultChecked: defCheck,
					TitleLiteral:   ec.Name,
					WhatKey:        "t_cleaner_exp_eco_what",
					WhyKey:         "t_cleaner_exp_rebuild_auto",
					EffectKey:      "t_cleaner_exp_eco_effect",
					EcoCacheID:     ec.ID,
				},
				SizeBytes:   ec.SizeBytes,
				FileCount:   ec.FileCount,
				SamplePaths: []string{ec.Path},
			})
		}
		reportProg("dev_eco")
		mu.Unlock()
	}()

	// 4. 并发联动 L2 drivers/windrv 识别过期旧版驱动包（与驱动管理共享同一严格偏序判定）
	wg.Add(1)
	go func() {
		defer wg.Done()
		if ctx.Err() != nil {
			return
		}
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		var protKeys map[string]bool
		if e.ProtectedDriverKeysFn != nil {
			protKeys = e.ProtectedDriverKeysFn()
		}
		snap, err := windrv.ScanSnapshot(c, protKeys)
		if err != nil || !snap.LayoutVerified {
			return
		}
		var oldPkgs []windrv.DriverPackage
		var oldBytes int64
		for _, p := range snap.Packages {
			if p.AutoSelectable && !p.Protected {
				oldPkgs = append(oldPkgs, p)
				oldBytes += p.SizeBytes
			}
		}
		if len(oldPkgs) > 0 {
			mu.Lock()
			scannedItems = append(scannedItems, ScannedItem{
				Rule: CleanRule{
					ID:             "drv_old_packages",
					Category:       winclean.CatDrivers,
					Kind:           KindOldDrivers,
					Tier:           winclean.TierReview,
					DefaultChecked: false,
					NeedsAdmin:     true,
					TitleKey:       "t_cleaner_rule_old_drivers",
					WhatKey:        "t_cleaner_exp_olddrv_what",
					WhyKey:         "t_cleaner_exp_olddrv_why",
					EffectKey:      "t_cleaner_exp_olddrv_effect",
				},
				SizeBytes:      oldBytes,
				FileCount:      len(oldPkgs),
				DriverPackages: oldPkgs,
			})
			reportProg("old_drivers")
			mu.Unlock()
		}
	}()

	// 5. 并发预估重型系统维护体积（Windows.old + WinSxS COM 查询，超时 10s 防拖慢）
	wg.Add(1)
	go func() {
		defer wg.Done()
		if ctx.Err() != nil {
			return
		}
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		oldRes := winclean.QueryVolumeCacheSize(c, "Previous Installations", `C:\`)
		updRes := winclean.QueryVolumeCacheSize(c, "Update Cleanup", `C:\`)
		mu.Lock()
		rep.WindowsOldBytes = oldRes.SizeBytes
		rep.WinSxSBytes = updRes.SizeBytes
		reportProg("heavy_vc")
		mu.Unlock()
	}()

	wg.Wait()

	// 按分类顺序与体积降序整理
	catOrder := map[winclean.CategoryID]int{
		winclean.CatSystem:    0,
		winclean.CatBrowser:   1,
		winclean.CatApps:      2,
		winclean.CatDevEco:    3,
		winclean.CatDrivers:   4,
		winclean.CatCommunity: 5,
	}
	sort.Slice(scannedItems, func(i, j int) bool {
		ci, cj := catOrder[scannedItems[i].Rule.Category], catOrder[scannedItems[j].Rule.Category]
		if ci != cj {
			return ci < cj
		}
		if scannedItems[i].Rule.Tier != scannedItems[j].Rule.Tier {
			return scannedItems[i].Rule.Tier == winclean.TierSafe
		}
		return scannedItems[i].SizeBytes > scannedItems[j].SizeBytes
	})

	for _, it := range scannedItems {
		if it.Rule.Tier == winclean.TierSafe {
			rep.SafeTotalBytes += it.SizeBytes
		} else {
			rep.ReviewTotalBytes += it.SizeBytes
		}
	}
	rep.Items = scannedItems
	rep.ElapsedMs = time.Since(start).Milliseconds()
	return rep, nil
}

// BuildCleanPreview 在清理前计算预计释放空间、UAC 需求、进程占用提示与各卷回收站容量/NukeOnDelete 策略校验。
func BuildCleanPreview(items []ScannedItem, deleteMode string) CleanPreview {
	prev := CleanPreview{
		SelectedCount: len(items),
		DeleteMode:    deleteMode,
	}
	volBytes := map[string]int64{}
	volSample := map[string]string{}

	for _, it := range items {
		prev.EstimatedBytes += it.SizeBytes
		if it.Rule.NeedsAdmin {
			prev.NeedsAdmin = true
		}
		if len(it.RunningConflicts) > 0 {
			prev.ConflictWarnings = append(prev.ConflictWarnings, strings.Join(it.RunningConflicts, ", "))
		}
		if deleteMode == "recycle" && !it.Rule.NeedsAdmin && (it.Rule.Kind == KindDirTree || it.Rule.Kind == KindDownloadsOld || it.Rule.Kind == KindWinapp2Rule) {
			sample := ""
			if len(it.SamplePaths) > 0 {
				sample = it.SamplePaths[0]
			} else if len(it.Rule.Targets) > 0 {
				sample = it.Rule.Targets[0].Path
			}
			if sample != "" {
				vol := strings.ToUpper(filepath.VolumeName(sample))
				if vol != "" {
					volBytes[vol] += it.SizeBytes
					volSample[vol] = sample
				}
			}
		}
	}
	if deleteMode == "recycle" {
		for vol, total := range volBytes {
			if chk, err := winfs.CheckRecycleBinPolicy(volSample[vol], total); err != nil || !chk.Allowed {
				prev.RecycleWarnings = append(prev.RecycleWarnings, chk)
			}
		}
	}
	return prev
}

// ExecuteClean 保持向后兼容的便捷入口，委托至 ExecuteCleanWithOptions。
func (e *Engine) ExecuteClean(ctx context.Context, items []ScannedItem, deleteMode string, backupRoot string, onProgress func(itemID string, idx, total int)) CleanResult {
	var prot map[string]bool
	if e.ProtectedDriverKeysFn != nil {
		prot = e.ProtectedDriverKeysFn()
	}
	return e.ExecuteCleanWithOptions(ctx, items, CleanExecOptions{
		DeleteMode:       deleteMode,
		BackupRoot:       backupRoot,
		ProtectedDrivers: prot,
	}, onProgress)
}

// ExecuteCleanWithOptions 执行选定项的批量清理，完整透传排除路径、文件名过滤、递归标记、删除方式与用户锁定驱动保护集。
func (e *Engine) ExecuteCleanWithOptions(ctx context.Context, items []ScannedItem, opts CleanExecOptions, onProgress func(itemID string, idx, total int)) CleanResult {
	if ctx == nil {
		ctx = context.Background()
	}
	deleteMode := strings.TrimSpace(opts.DeleteMode)
	if deleteMode == "" {
		deleteMode = "recycle"
	}
	backupRoot := strings.TrimSpace(opts.BackupRoot)
	isExcluded := buildExcludeChecker(opts.ExcludePaths)
	protDrivers := opts.ProtectedDrivers
	if protDrivers == nil && e.ProtectedDriverKeysFn != nil {
		protDrivers = e.ProtectedDriverKeysFn()
	}

	res := CleanResult{FinishedAt: time.Now()}
	runningProcs := winclean.SnapshotRunningProcesses()
	emptyRecycleBin := e.emptyRecycleBin
	if emptyRecycleBin == nil {
		emptyRecycleBin = winfs.EmptyRecycleBin
	}

	var elevatedSpecs []winclean.ElevatedTreeRequest
	var elevatedItemIDs []string
	var oldDriverPkgs []windrv.DriverPackage

	// 先清空原有回收站，避免永久删除本批次随后回收的文件；不修改扫描报告的切片。
	items = append([]ScannedItem(nil), items...)
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Rule.Kind == KindRecycleBin && items[j].Rule.Kind != KindRecycleBin
	})

	for idx, it := range items {
		if ctx.Err() != nil {
			break
		}
		if onProgress != nil {
			onProgress(it.Rule.ID, idx+1, len(items))
		}
		// 清理瞬间再次检测进程冲突，严禁强杀正在运行中的浏览器或 IDE
		if conflicts := detectRunningConflicts(it.Rule.ConflictProcesses, runningProcs); len(conflicts) > 0 {
			res.SkippedConflict++
			continue
		}

		switch it.Rule.Kind {
		case KindRecycleBin:
			if err := emptyRecycleBin(""); err != nil {
				res.Errors = append(res.Errors, err.Error())
			} else {
				res.CleanedItems++
				res.FreedBytes += it.SizeBytes
				res.DeletedFiles += it.FileCount
			}

		case KindVolumeCache:
			freed, err := winclean.PurgeVolumeCacheElevated(ctx, it.Rule.VolumeCacheName, `C:\`)
			if err != nil {
				res.Errors = append(res.Errors, err.Error())
			} else {
				res.CleanedItems++
				if freed > 0 {
					res.FreedBytes += freed
				} else {
					res.FreedBytes += it.SizeBytes
				}
			}

		case KindWUDownload:
			st, err := winclean.CleanWindowsUpdateDownloadElevated(ctx, deleteMode, opts.ExcludePaths)
			mergeDeleteStats(&res, st)
			if err != nil {
				res.Errors = append(res.Errors, err.Error())
			} else {
				res.CleanedItems++
			}

		case KindEcoCache:
			if e.Eco != nil {
				freed, err := e.Eco.CleanEcoCache(ctx, it.Rule.EcoCacheID)
				if err != nil {
					res.Errors = append(res.Errors, err.Error())
				} else {
					res.CleanedItems++
					res.FreedBytes += freed
				}
			}

		case KindOldDrivers:
			oldDriverPkgs = append(oldDriverPkgs, it.DriverPackages...)

		case KindDownloadsOld:
			cleanedAny := false
			for _, f := range it.DownloadFiles {
				if ctx.Err() != nil {
					break
				}
				if isExcluded(f) || winclean.IsProtectedCleanPath(f) {
					continue
				}
				var sz int64
				if fi, err := os.Lstat(f); err == nil {
					sz = fi.Size()
				}
				if err := deleteUserPath(filepath.Dir(f), f, false, deleteMode); err != nil {
					res.SkippedLocked++
					if len(res.LockedPaths) < 50 {
						res.LockedPaths = append(res.LockedPaths, f)
					}
				} else {
					cleanedAny = true
					res.DeletedFiles++
					if deleteMode == "recycle" {
						res.RecycledBytes += sz
					} else {
						res.FreedBytes += sz
					}
				}
			}
			if cleanedAny {
				res.CleanedItems++
			}

		case KindDirTree, KindWinapp2Rule:
			if it.Rule.NeedsAdmin {
				for _, t := range it.Rule.Targets {
					if isExcluded(t.Path) {
						continue
					}
					elevatedSpecs = append(elevatedSpecs, winclean.ElevatedTreeRequest{
						AllowedRoot:  t.AllowedRoot,
						TargetPath:   t.Path,
						Patterns:     t.Patterns,
						Recurse:      t.Recurse,
						OlderHours:   it.Rule.OlderThanHours,
						KeepRoot:     t.KeepRoot,
						DeleteMode:   deleteMode,
						ExcludePaths: opts.ExcludePaths,
					})
				}
				elevatedItemIDs = append(elevatedItemIDs, it.Rule.ID)
				continue
			}
			older := time.Duration(it.Rule.OlderThanHours) * time.Hour
			var itemStats winfs.DeleteStats
			for _, t := range it.Rule.Targets {
				if ctx.Err() != nil {
					break
				}
				if isExcluded(t.Path) {
					continue
				}
				st := cleanUserTarget(ctx, t, older, deleteMode, opts.ExcludePaths)
				itemStats.DeletedFiles += st.DeletedFiles
				itemStats.DeletedDirs += st.DeletedDirs
				itemStats.FreedBytes += st.FreedBytes
				itemStats.RecycledBytes += st.RecycledBytes
				itemStats.SkippedLocked += st.SkippedLocked
				itemStats.LockedPaths = append(itemStats.LockedPaths, st.LockedPaths...)
				itemStats.Errors = append(itemStats.Errors, st.Errors...)
			}
			mergeDeleteStats(&res, itemStats)
			if itemStats.DeletedFiles > 0 || itemStats.DeletedDirs > 0 {
				res.CleanedItems++
			}
		}
	}

	// 单次 UAC 合并执行全部系统级目录树清理
	if len(elevatedSpecs) > 0 && ctx.Err() == nil {
		st, err := winclean.DeleteElevatedTreesElevated(ctx, elevatedSpecs)
		mergeDeleteStats(&res, st)
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
		} else if st.DeletedFiles > 0 || len(elevatedItemIDs) > 0 {
			res.CleanedItems += len(elevatedItemIDs)
		}
	}

	// 联动清理过期 DriverStore 驱动包（遵守用户锁定保护键 + 删前 SHA-256 备份遇错即止 Fail-Closed + TOCTOU 核验）
	if len(oldDriverPkgs) > 0 && ctx.Err() == nil {
		freshSnap, serr := windrv.ScanSnapshot(ctx, protDrivers)
		if serr != nil || !freshSnap.LayoutVerified {
			reason := freshSnap.LayoutError
			if serr != nil {
				reason = serr.Error()
			}
			res.Errors = append(res.Errors, fmt.Sprintf("old driver cleanup aborted (fail-closed): %s", reason))
		} else {
			safePkgs, skipped := windrv.VerifyTOCTOU(oldDriverPkgs, freshSnap.Packages, false)
			appendSkippedDriverErrors(&res, skipped)
			if len(safePkgs) > 0 {
				if backupRoot == "" {
					res.Errors = append(res.Errors, "old driver cleanup aborted: pre-delete backup root is not configured")
					safePkgs = nil
				} else {
					m, backupErrs, berr := windrv.ExportPackages(ctx, safePkgs, backupRoot)
					for key, backupErr := range backupErrs {
						res.Errors = append(res.Errors, key+": "+backupErr.Error())
					}
					if berr != nil {
						// Fail-Closed：备份或清单落盘失败时绝不继续删除任何驱动包
						res.Errors = append(res.Errors, fmt.Sprintf("old driver pre-delete backup failed (nothing deleted): %v", berr))
						safePkgs = nil
					} else {
						backed := map[string]bool{}
						for _, bp := range m.Packages {
							backed[strings.ToLower(bp.Published)] = true
						}
						var filtered []windrv.DriverPackage
						for _, sp := range safePkgs {
							if backed[strings.ToLower(sp.PublishedName)] {
								filtered = append(filtered, sp)
							}
						}
						safePkgs = filtered
					}
				}
				pubs := make([]string, 0, len(safePkgs))
				sizeMap := map[string]int64{}
				for _, sp := range safePkgs {
					pubs = append(pubs, sp.PublishedName)
					sizeMap[strings.ToLower(sp.PublishedName)] = sp.SizeBytes
				}
				if len(pubs) > 0 {
					dRes, reboot, derr := windrv.DeletePackagesElevated(ctx, pubs, false, false, "")
					if reboot {
						res.RebootRequired = true
					}
					if derr != nil {
						res.Errors = append(res.Errors, derr.Error())
					}
					mergeDriverCleanupResults(&res, dRes, sizeMap)
				}
			}
		}
	}

	res.Cancelled = ctx.Err() != nil
	res.FinishedAt = time.Now()
	e.AppendAudit(AuditRecord{
		Timestamp:     res.FinishedAt,
		Action:        "clean",
		DeleteMode:    deleteMode,
		ItemCount:     res.CleanedItems,
		DeletedFiles:  res.DeletedFiles,
		FreedBytes:    res.FreedBytes,
		RecycledBytes: res.RecycledBytes,
		SkippedLocked: res.SkippedLocked,
		Summary:       fmt.Sprintf("cleaned %d items (%d files, freed %d bytes, recycled %d bytes)", res.CleanedItems, res.DeletedFiles, res.FreedBytes, res.RecycledBytes),
		Error:         strings.Join(res.Errors, "; "),
	})
	return res
}

// CleanArtifacts 安全清理选定的开发者冷项目构建产物（默认优先移入回收站，回收站不计入已释放空间）。
func (e *Engine) CleanArtifacts(ctx context.Context, hits []winclean.ArtifactHit, deleteMode string) CleanResult {
	if ctx == nil {
		ctx = context.Background()
	}
	res := CleanResult{FinishedAt: time.Now()}
	for _, h := range hits {
		if ctx.Err() != nil {
			break
		}
		if winclean.IsProtectedCleanPath(h.ArtifactPath) {
			continue
		}
		if deleteMode == "recycle" {
			if _, verr := winfs.ValidatePathForMutation(h.ProjectRoot, h.ArtifactPath, winclean.IsProtectedCleanPath); verr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", h.ArtifactPath, verr))
				continue
			}
			if err := winfs.MoveToRecycleBin(h.ArtifactPath); err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", h.ArtifactPath, err))
				res.SkippedLocked++
				if len(res.LockedPaths) < 50 {
					res.LockedPaths = append(res.LockedPaths, h.ArtifactPath)
				}
			} else {
				res.CleanedItems++
				res.DeletedFiles += h.FileCount
				res.RecycledBytes += h.SizeBytes
			}
			continue
		}
		st := winfs.DeleteTreeWithinRoot(ctx, h.ProjectRoot, h.ArtifactPath, 0, false, winclean.IsProtectedCleanPath)
		mergeDeleteStats(&res, st)
		if st.DeletedFiles > 0 || st.DeletedDirs > 0 {
			res.CleanedItems++
		}
	}
	res.Cancelled = ctx.Err() != nil
	res.FinishedAt = time.Now()
	e.AppendAudit(AuditRecord{
		Timestamp:     res.FinishedAt,
		Action:        "clean_artifacts",
		DeleteMode:    deleteMode,
		ItemCount:     res.CleanedItems,
		DeletedFiles:  res.DeletedFiles,
		FreedBytes:    res.FreedBytes,
		RecycledBytes: res.RecycledBytes,
		SkippedLocked: res.SkippedLocked,
		Summary:       fmt.Sprintf("cleaned %d project artifact folders (freed %d bytes, recycled %d bytes)", res.CleanedItems, res.FreedBytes, res.RecycledBytes),
	})
	return res
}

// RecentAuditRecords 读取最近的垃圾清理操作审计记录（倒序）。
func (e *Engine) RecentAuditRecords(limit int) []AuditRecord {
	if strings.TrimSpace(e.LogsDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(e.LogsDir, "cleaner_ops.jsonl"))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if limit <= 0 {
		limit = 50
	}
	out := make([]AuditRecord, 0, min(limit, len(lines)))
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var rec AuditRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out
}

// AppendAudit 将单条垃圾清理审计日志以 JSONL 追加写入 <LogsDir>/cleaner_ops.jsonl。
func (e *Engine) AppendAudit(rec AuditRecord) {
	if strings.TrimSpace(e.LogsDir) == "" {
		return
	}
	_ = os.MkdirAll(e.LogsDir, 0o755)
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(e.LogsDir, "cleaner_ops.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}

func scanSingleRule(ctx context.Context, rule CleanRule, runningProcs map[string]bool, isExcluded func(string) bool) ScannedItem {
	it := ScannedItem{
		Rule:             rule,
		RunningConflicts: detectRunningConflicts(rule.ConflictProcesses, runningProcs),
	}
	switch rule.Kind {
	case KindRecycleBin:
		if info, err := winfs.QueryRecycleBin(""); err == nil {
			it.SizeBytes = info.Bytes
			it.FileCount = int(info.Items)
		}
		return it

	case KindVolumeCache:
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		vc := winclean.QueryVolumeCacheSize(c, rule.VolumeCacheName, `C:\`)
		it.SizeBytes = vc.SizeBytes
		if vc.SizeBytes > 0 {
			it.FileCount = 1
		}
		return it

	case KindDownloadsOld:
		home, _ := os.UserHomeDir()
		if home == "" {
			return it
		}
		dlDir := filepath.Join(home, "Downloads")
		selfExe, _ := os.Executable()
		selfClean := strings.ToLower(filepath.Clean(selfExe))
		cutoff := time.Now().Add(-time.Duration(rule.OlderThanHours) * time.Hour)
		entries, err := os.ReadDir(dlDir)
		if err != nil {
			return it
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			// 刻意排除 .img（避免误删树莓派/系统镜像备份）
			if ext != ".exe" && ext != ".msi" && ext != ".msix" && ext != ".appx" && ext != ".iso" {
				continue
			}
			full := filepath.Join(dlDir, ent.Name())
			if strings.ToLower(filepath.Clean(full)) == selfClean || isExcluded(full) {
				continue
			}
			if fi, ierr := ent.Info(); ierr == nil && fi.ModTime().Before(cutoff) {
				it.SizeBytes += fi.Size()
				it.FileCount++
				it.DownloadFiles = append(it.DownloadFiles, full)
				if len(it.SamplePaths) < 8 {
					it.SamplePaths = append(it.SamplePaths, full)
				}
			}
		}
		return it

	case KindDirTree, KindWUDownload, KindWinapp2Rule:
		cutoff := time.Time{}
		if rule.OlderThanHours > 0 {
			cutoff = time.Now().Add(-time.Duration(rule.OlderThanHours) * time.Hour)
		}
		for _, t := range rule.Targets {
			if ctx.Err() != nil {
				break
			}
			sz, cnt, locked, samples := scanTargetDir(ctx, t, cutoff, !rule.NeedsAdmin, isExcluded)
			it.SizeBytes += sz
			it.FileCount += cnt
			it.LockedSkipped += locked
			for _, sp := range samples {
				if len(it.SamplePaths) < 8 {
					it.SamplePaths = append(it.SamplePaths, sp)
				}
			}
		}
		return it
	}
	return it
}

func scanTargetDir(ctx context.Context, t TargetDirSpec, cutoff time.Time, probeDeleteLock bool, isExcluded func(string) bool) (bytes int64, files int, locked int, samples []string) {
	if strings.TrimSpace(t.Path) == "" || isExcluded(t.Path) {
		return 0, 0, 0, nil
	}
	if rep, err := winfs.IsReparsePoint(t.Path); err == nil && rep {
		return 0, 0, 0, nil
	}
	if !t.Recurse {
		entries, err := os.ReadDir(t.Path)
		if err != nil {
			return 0, 0, 0, nil
		}
		for _, e := range entries {
			if e.IsDir() || ctx.Err() != nil {
				continue
			}
			if !matchAnyPattern(e.Name(), t.Patterns) {
				continue
			}
			full := filepath.Join(t.Path, e.Name())
			if winclean.IsProtectedCleanPath(full) || isExcluded(full) {
				continue
			}
			fi, ierr := e.Info()
			if ierr != nil {
				continue
			}
			if !cutoff.IsZero() && fi.ModTime().After(cutoff) {
				continue
			}
			if probeDeleteLock && !winfs.CanDeleteFileProbe(full) {
				locked++
				continue
			}
			bytes += fi.Size()
			files++
			if len(samples) < 4 {
				samples = append(samples, full)
			}
		}
		return bytes, files, locked, samples
	}

	_ = filepath.WalkDir(t.Path, func(p string, d os.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		if p != t.Path {
			if rep, rerr := winfs.IsReparsePoint(p); rerr == nil && rep {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if isExcluded(p) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		if !matchAnyPattern(d.Name(), t.Patterns) {
			return nil
		}
		if winclean.IsProtectedCleanPath(p) {
			return nil
		}
		fi, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if !cutoff.IsZero() && fi.ModTime().After(cutoff) {
			return nil
		}
		if probeDeleteLock && !winfs.CanDeleteFileProbe(p) {
			locked++
			return nil
		}
		bytes += fi.Size()
		files++
		if len(samples) < 4 {
			samples = append(samples, p)
		}
		return nil
	})
	return bytes, files, locked, samples
}

func cleanUserTarget(ctx context.Context, t TargetDirSpec, older time.Duration, deleteMode string, excludePaths []string) winfs.DeleteStats {
	return winfs.DeleteTreeFiltered(ctx, winfs.DeleteTreeOptions{
		AllowedRoot:  t.AllowedRoot,
		TargetPath:   t.Path,
		Patterns:     t.Patterns,
		Recurse:      t.Recurse,
		OlderThan:    older,
		KeepRoot:     t.KeepRoot,
		DeleteMode:   deleteMode,
		ExcludePaths: excludePaths,
		IsProtected:  winclean.IsProtectedCleanPath,
	})
}

func deleteUserPath(allowedRoot, path string, expectDir bool, deleteMode string) error {
	if _, err := winfs.ValidatePathForMutation(allowedRoot, path, winclean.IsProtectedCleanPath); err != nil {
		return err
	}
	if deleteMode == "recycle" {
		return winfs.MoveToRecycleBin(path)
	}
	return winfs.DeleteHandleSafeWithGuard(allowedRoot, path, expectDir, winclean.IsProtectedCleanPath)
}

func matchAnyPattern(name string, patterns []string) bool {
	return winfs.MatchFilePatterns(name, patterns)
}

func detectRunningConflicts(procs []string, running map[string]bool) []string {
	if len(procs) == 0 || len(running) == 0 {
		return nil
	}
	var out []string
	for _, p := range procs {
		low := strings.ToLower(strings.TrimSpace(p))
		if running[low] {
			out = append(out, p)
		}
	}
	return out
}

func buildExcludeChecker(excludes []string) func(string) bool {
	if len(excludes) == 0 {
		return func(string) bool { return false }
	}
	cleaned := make([]string, 0, len(excludes))
	for _, ex := range excludes {
		if c := filepath.Clean(strings.TrimSpace(ex)); c != "" && c != "." {
			cleaned = append(cleaned, c)
		}
	}
	return func(p string) bool {
		for _, root := range cleaned {
			if winfs.IsPathWithinRoot(root, p) {
				return true
			}
		}
		return false
	}
}

func mergeDeleteStats(dst *CleanResult, st winfs.DeleteStats) {
	dst.DeletedFiles += st.DeletedFiles
	dst.FreedBytes += st.FreedBytes
	dst.RecycledBytes += st.RecycledBytes
	dst.SkippedLocked += st.SkippedLocked
	for _, lp := range st.LockedPaths {
		if len(dst.LockedPaths) < 50 {
			dst.LockedPaths = append(dst.LockedPaths, lp)
		}
	}
	dst.Errors = append(dst.Errors, st.Errors...)
}

func appendSkippedDriverErrors(res *CleanResult, skipped map[string]string) {
	keys := make([]string, 0, len(skipped))
	for key := range skipped {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		res.Errors = append(res.Errors, key+": "+skipped[key])
	}
}

func mergeDriverCleanupResults(res *CleanResult, results []windrv.DeleteResult, sizes map[string]int64) {
	cleaned := false
	for _, result := range results {
		if !result.OK {
			res.Errors = append(res.Errors, result.PublishedName+": "+result.Error)
			continue
		}
		cleaned = true
		res.FreedBytes += sizes[strings.ToLower(result.PublishedName)]
		res.DeletedFiles++
	}
	if cleaned {
		res.CleanedItems++
	}
}
