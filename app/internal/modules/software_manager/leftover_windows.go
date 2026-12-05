//go:build windows

package softwaremgr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/kit/filelock"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

// ScanLeftovers 针对已卸载或孤儿软件扫描残留文件目录、AppData/Packages、开始菜单/桌面快捷方式与白名单注册表键。
// 若目标软件当前仍正常安装（非孤儿且仍存在于注册表或 remaining 活跃列表中），严格拒绝将其自身文件标为可清理残留。
func (w *windowsBackend) ScanLeftovers(ctx context.Context, target SoftwareEntry, remaining []SoftwareEntry) LeftoverScanResult {
	start := time.Now()
	res := LeftoverScanResult{
		AppID:     target.ID,
		AppName:   target.DisplayName,
		ScannedAt: start,
	}

	if IsTargetActiveInRemaining(target, remaining) {
		res.TargetStillInstalled = true
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res
	}
	registered, registrationErr := w.IsEntryStillRegistered(ctx, target)
	if registrationErr != nil {
		res.Error = registrationErr.Error()
		return res
	}
	if registered {
		if !target.IsOrphaned {
			res.TargetStillInstalled = true
			return res
		}
		current, err := w.currentOrphan(ctx, target)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		if current == nil {
			res.TargetStillInstalled = true
			return res
		}
		target = *current
	} else if target.IsOrphaned && target.InstallLocation != "" {
		if _, err := os.Stat(target.InstallLocation); !os.IsNotExist(err) {
			res.TargetStillInstalled = true
			return res
		}
	}

	tok := ExtractAppTokens(target)
	conflicts := NewRemainingConflictIndex(target.ID, remaining)
	seq := 0
	nextID := func(prefix string) string {
		seq++
		return fmt.Sprintf("%s-%d", prefix, seq)
	}

	// 1. 残存的原安装目录
	if loc := cleanRawWinDir(target.InstallLocation); loc != "" && !IsProtectedFilePath(loc) && !conflicts.ConflictsWithPath(loc) {
		if fi, err := os.Stat(loc); err == nil && fi.IsDir() {
			sz, fcnt := quickDirStat(ctx, loc)
			res.Items = append(res.Items, LeftoverItem{
				ID:         nextID("dir"),
				Kind:       LeftoverDir,
				Path:       loc,
				SizeBytes:  sz,
				FileCount:  fcnt,
				Confidence: ConfidenceHigh,
				ReasonCode: "install_dir",
				Selected:   true,
			})
		}
	}

	// 2. AppData (Local / Roaming / LocalLow)、ProgramData 与 AppX Packages
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	roamingApp := strings.TrimSpace(os.Getenv("APPDATA"))
	progData := strings.TrimSpace(os.Getenv("PROGRAMDATA"))
	userProfile := strings.TrimSpace(os.Getenv("USERPROFILE"))
	localLow := ""
	if userProfile != "" {
		localLow = filepath.Join(userProfile, "AppData", "LocalLow")
	}

	// 2a. AppX PackageFamilyName 数据目录
	if tok.FamilyName != "" && localApp != "" {
		pkgDir := filepath.Join(localApp, "Packages", target.PackageFamilyName)
		if !IsProtectedFilePath(pkgDir) && !conflicts.ConflictsWithPath(pkgDir) {
			if fi, err := os.Stat(pkgDir); err == nil && fi.IsDir() {
				sz, fcnt := quickDirStat(ctx, pkgDir)
				res.Items = append(res.Items, LeftoverItem{
					ID:         nextID("pkg"),
					Kind:       LeftoverDir,
					Path:       pkgDir,
					SizeBytes:  sz,
					FileCount:  fcnt,
					Confidence: ConfidenceHigh,
					ReasonCode: "appx_package",
					Selected:   true,
				})
			}
		}
	}

	// 2b. 一级容器子目录扫描（仅单层 os.ReadDir，极速且不递归全盘）
	containers := []string{
		localApp,
		roamingApp,
		localLow,
		progData,
		filepath.Join(localApp, "Programs"),
	}
	for _, root := range containers {
		if ctx.Err() != nil {
			break
		}
		if root == "" {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if !de.IsDir() {
				continue
			}
			full := filepath.Join(root, de.Name())
			if IsProtectedFilePath(full) || conflicts.ConflictsWithPath(full) {
				continue
			}
			if conf, reason, ok := MatchFolderConfidence(de.Name(), tok); ok {
				sz, fcnt := quickDirStat(ctx, full)
				res.Items = append(res.Items, LeftoverItem{
					ID:         nextID("appd"),
					Kind:       LeftoverDir,
					Path:       full,
					SizeBytes:  sz,
					FileCount:  fcnt,
					Confidence: conf,
					ReasonCode: reason,
					Selected:   conf == ConfidenceHigh,
				})
				continue
			}
			// 厂商二级子目录检查（如 AppData\Roaming\<Vendor>\<AppName>）
			if tok.VendorNames[strings.ToLower(de.Name())] {
				subEntries, serr := os.ReadDir(full)
				if serr != nil {
					continue
				}
				for _, sde := range subEntries {
					if !sde.IsDir() {
						continue
					}
					subFull := filepath.Join(full, sde.Name())
					if IsProtectedFilePath(subFull) || conflicts.ConflictsWithPath(subFull) {
						continue
					}
					if conf, reason, ok := MatchFolderConfidence(sde.Name(), tok); ok {
						sz, fcnt := quickDirStat(ctx, subFull)
						res.Items = append(res.Items, LeftoverItem{
							ID:         nextID("vend"),
							Kind:       LeftoverDir,
							Path:       subFull,
							SizeBytes:  sz,
							FileCount:  fcnt,
							Confidence: conf,
							ReasonCode: reason,
							Selected:   conf == ConfidenceHigh,
						})
					}
				}
			}
		}
	}

	// 3. 开始菜单与桌面同名快捷方式（仅高精确匹配 .lnk）
	shortcutRoots := []string{}
	if roamingApp != "" {
		shortcutRoots = append(shortcutRoots, filepath.Join(roamingApp, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if progData != "" {
		shortcutRoots = append(shortcutRoots, filepath.Join(progData, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if userProfile != "" {
		shortcutRoots = append(shortcutRoots, filepath.Join(userProfile, "Desktop"))
	}
	if pub := strings.TrimSpace(os.Getenv("PUBLIC")); pub != "" {
		shortcutRoots = append(shortcutRoots, filepath.Join(pub, "Desktop"))
	}
	for _, sroot := range shortcutRoots {
		if ctx.Err() != nil {
			break
		}
		entries, err := os.ReadDir(sroot)
		if err != nil {
			continue
		}
		for _, de := range entries {
			full := filepath.Join(sroot, de.Name())
			if IsProtectedFilePath(full) || conflicts.ConflictsWithPath(full) {
				continue
			}
			nameNoExt := strings.TrimSuffix(de.Name(), filepath.Ext(de.Name()))
			if !de.IsDir() && strings.EqualFold(filepath.Ext(de.Name()), ".lnk") {
				if conf, _, ok := MatchFolderConfidence(nameNoExt, tok); ok && conf == ConfidenceHigh {
					var sz int64
					if info, ierr := de.Info(); ierr == nil {
						sz = info.Size()
					}
					res.Items = append(res.Items, LeftoverItem{
						ID:         nextID("lnk"),
						Kind:       LeftoverShortcut,
						Path:       full,
						SizeBytes:  sz,
						FileCount:  1,
						Confidence: ConfidenceHigh,
						ReasonCode: "shortcut_broken",
						Selected:   true,
					})
				}
			} else if de.IsDir() {
				if conf, _, ok := MatchFolderConfidence(de.Name(), tok); ok && conf == ConfidenceHigh {
					sz, fcnt := quickDirStat(ctx, full)
					res.Items = append(res.Items, LeftoverItem{
						ID:         nextID("sdir"),
						Kind:       LeftoverDir,
						Path:       full,
						SizeBytes:  sz,
						FileCount:  fcnt,
						Confidence: ConfidenceHigh,
						ReasonCode: "shortcut_broken",
						Selected:   true,
					})
				}
			}
		}
	}

	// 4. 注册表残留扫描（严格限定在安全白名单子树内）
	if target.HasWin32Registry() && !IsProtectedRegistryPath(target.RegistryRoot, target.RegistryKeyPath) {
		if rootKey, ok := parseRegistryRoot(target.RegistryRoot); ok {
			if k, err := winreg.OpenKey(rootKey, target.RegistryKeyPath, winreg.QUERY_VALUE); err == nil {
				_ = k.Close()
				res.Items = append(res.Items, LeftoverItem{
					ID:           nextID("regu"),
					Kind:         LeftoverRegistryKey,
					Path:         target.FullRegistryPath(),
					RegistryRoot: target.RegistryRoot,
					RegistryPath: target.RegistryKeyPath,
					Confidence:   ConfidenceHigh,
					ReasonCode:   "reg_uninstall",
					Selected:     true,
				})
			}
		}
	}

	regSoftwareRoots := []struct {
		key      winreg.Key
		rootName string
		basePath string
	}{
		{winreg.CURRENT_USER, "HKCU", `Software`},
		{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE`},
		{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\WOW6432Node`},
	}
	for _, rr := range regSoftwareRoots {
		if ctx.Err() != nil {
			break
		}
		k, err := winreg.OpenKey(rr.key, rr.basePath, winreg.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		subs, err := k.ReadSubKeyNames(-1)
		_ = k.Close()
		if err != nil {
			continue
		}
		for _, sub := range subs {
			subLow := strings.ToLower(sub)
			fullSub := rr.basePath + `\` + sub
			if !IsProtectedRegistryPath(rr.rootName, fullSub) && !conflicts.ExactNames[subLow] {
				if conf, _, ok := MatchFolderConfidence(sub, tok); ok {
					reason := "reg_software_exact"
					if conf != ConfidenceHigh {
						reason = "reg_software_vendor"
					}
					res.Items = append(res.Items, LeftoverItem{
						ID:           nextID("regs"),
						Kind:         LeftoverRegistryKey,
						Path:         expandRegRoot(rr.rootName) + `\` + fullSub,
						RegistryRoot: rr.rootName,
						RegistryPath: fullSub,
						Confidence:   conf,
						ReasonCode:   reason,
						Selected:     conf == ConfidenceHigh,
					})
					continue
				}
			}
			// 厂商二级注册表键（HKCU\Software\<Vendor>\<AppName>）
			if tok.VendorNames[subLow] {
				vk, verr := winreg.OpenKey(rr.key, fullSub, winreg.ENUMERATE_SUB_KEYS)
				if verr != nil {
					continue
				}
				vsubs, verr := vk.ReadSubKeyNames(-1)
				_ = vk.Close()
				if verr != nil {
					continue
				}
				for _, vsub := range vsubs {
					vsubLow := strings.ToLower(vsub)
					vFull := fullSub + `\` + vsub
					if IsProtectedRegistryPath(rr.rootName, vFull) || conflicts.ExactNames[vsubLow] {
						continue
					}
					if conf, _, ok := MatchFolderConfidence(vsub, tok); ok {
						res.Items = append(res.Items, LeftoverItem{
							ID:           nextID("regv"),
							Kind:         LeftoverRegistryKey,
							Path:         expandRegRoot(rr.rootName) + `\` + vFull,
							RegistryRoot: rr.rootName,
							RegistryPath: vFull,
							Confidence:   conf,
							ReasonCode:   "reg_software_vendor",
							Selected:     conf == ConfidenceHigh,
						})
					}
				}
			}
		}
	}

	res.ElapsedMs = time.Since(start).Milliseconds()
	for i := range res.Items {
		res.Items[i].Owner = &target
	}
	return FinalizeLeftoverScan(res)
}

func (w *windowsBackend) currentOrphan(ctx context.Context, target SoftwareEntry) (*SoftwareEntry, error) {
	entries, err := w.ScanWin32Registry(ctx)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.FullRegistryPath(), target.FullRegistryPath()) && entry.FullRegistryPath() != "" {
			if entry.IsOrphaned && !entry.IsProtected {
				return &entry, nil
			}
			return nil, nil
		}
	}
	return nil, nil
}

var (
	recyclePathFn     = movePathToRecycleBin
	elevatedRecycleFn = recyclePathsElevated
)

// CleanLeftovers 按安全护栏清理已勾选残留：
// 1) 注册表键强制先成功导出唯一 .reg 快照备份，备份失败严禁删除；
// 2) 文件/目录默认走 Windows COM IFileOperation 移入回收站；
// 3) 失败时先用 filelock + Win32 独占打开探针精确识别真实占用并收集 LockedPaths；
// 4) 非占用导致的权限不足路径（普通权限下 Program Files 等）批量走单次 UAC 按需提权移入回收站；
// 5) 精确回报 RemovedIDs 与 FailedIDs，绝不丢失未处理或失败项。
func (w *windowsBackend) CleanLeftovers(ctx context.Context, items []LeftoverItem, snapshotDir string) CleanupResult {
	out := CleanupResult{
		FailedIDs: make(map[string]string),
	}
	var elevationCandidates []LeftoverItem
	elevErrors := make(map[string]string)
	owners := make(map[string]error)

	for _, it := range items {
		if ctx.Err() != nil {
			break
		}
		if !it.Selected || it.Protected {
			out.SkippedCount++
			continue
		}
		if it.Owner != nil {
			key := it.Owner.ID + "|" + it.Owner.FullRegistryPath() + "|" + it.Owner.PackageFullName
			ownerErr, checked := owners[key]
			if !checked {
				var registered bool
				registered, ownerErr = w.IsEntryStillRegistered(ctx, *it.Owner)
				if ownerErr == nil && registered {
					if !it.Owner.IsOrphaned {
						ownerErr = fmt.Errorf("software was reinstalled; refresh before cleaning")
					} else {
						var current *SoftwareEntry
						current, ownerErr = w.currentOrphan(ctx, *it.Owner)
						if current == nil && ownerErr == nil {
							ownerErr = fmt.Errorf("software is no longer an orphan")
						}
					}
				}
				owners[key] = ownerErr
			}
			if ownerErr != nil {
				out.FailedCount++
				out.FailedIDs[it.ID] = ownerErr.Error()
				out.Errors = append(out.Errors, it.Path+": "+ownerErr.Error())
				continue
			}
		}
		if it.Kind == LeftoverRegistryKey {
			if IsProtectedRegistryPath(it.RegistryRoot, it.RegistryPath) {
				out.SkippedCount++
				continue
			}
			bk, berr := exportRegistryKeyBackup(ctx, it.RegistryRoot, it.RegistryPath, snapshotDir)
			if berr != nil {
				msg := "backup failed (deletion skipped): " + berr.Error()
				out.FailedCount++
				out.FailedIDs[it.ID] = msg
				out.Errors = append(out.Errors, it.Path+": "+msg)
				continue
			}
			if bk != "" {
				out.RegistryBackups = append(out.RegistryBackups, bk)
			}
			if err := w.deleteRegistryKeyTree(ctx, it.RegistryRoot, it.RegistryPath); err != nil {
				out.FailedCount++
				out.FailedIDs[it.ID] = err.Error()
				out.Errors = append(out.Errors, it.Path+": "+err.Error())
			} else {
				out.RemovedCount++
				out.RemovedIDs = append(out.RemovedIDs, it.ID)
			}
			continue
		}

		// 文件 / 目录 / 快捷方式：强制安全校验后移入回收站
		if IsProtectedFilePath(it.Path) {
			out.SkippedCount++
			continue
		}
		if _, err := os.Stat(it.Path); os.IsNotExist(err) {
			out.RemovedCount++
			out.RemovedIDs = append(out.RemovedIDs, it.ID)
			continue
		}
		if err := recyclePathFn(it.Path); err != nil {
			// 先精准判断是否为进程文件占用
			if isPathActivelyLocked(it.Path) || looksLikeExplicitSharingError(err) {
				out.FailedCount++
				out.FailedIDs[it.ID] = err.Error()
				out.Errors = append(out.Errors, it.Path+": "+err.Error())
				out.LockedPaths = append(out.LockedPaths, it.Path)
				continue
			}
			// 非进程占用且当前未提权时，归集做单次按需 UAC 提权回收站清理
			if !w.IsElevated() && looksLikePermissionNeedElevation(it.Path, err) {
				elevationCandidates = append(elevationCandidates, it)
				elevErrors[it.ID] = err.Error()
				continue
			}
			out.FailedCount++
			out.FailedIDs[it.ID] = err.Error()
			out.Errors = append(out.Errors, it.Path+": "+err.Error())
		} else {
			out.RemovedCount++
			out.RemovedIDs = append(out.RemovedIDs, it.ID)
			out.ReclaimedBytes += maxInt64(0, it.SizeBytes)
		}
	}

	// 单次 UAC 提权批量移入回收站并逐项复核真实磁盘状态
	if len(elevationCandidates) > 0 && ctx.Err() == nil {
		paths := make([]string, len(elevationCandidates))
		for i, it := range elevationCandidates {
			paths[i] = it.Path
		}
		elevErr := elevatedRecycleFn(ctx, paths)
		for _, it := range elevationCandidates {
			if _, serr := os.Stat(it.Path); os.IsNotExist(serr) {
				out.RemovedCount++
				out.RemovedIDs = append(out.RemovedIDs, it.ID)
				out.ReclaimedBytes += maxInt64(0, it.SizeBytes)
				continue
			}
			msg := elevErrors[it.ID]
			if elevErr != nil {
				msg = elevErr.Error()
			}
			out.FailedCount++
			out.FailedIDs[it.ID] = msg
			out.Errors = append(out.Errors, it.Path+": "+msg)
			if isPathActivelyLocked(it.Path) {
				out.LockedPaths = append(out.LockedPaths, it.Path)
			}
		}
	}

	if len(out.FailedIDs) == 0 {
		out.FailedIDs = nil
	}
	return out
}

func quickDirStat(ctx context.Context, root string) (sizeBytes int64, fileCount int) {
	deadline := time.Now().Add(450 * time.Millisecond)
	const maxFiles = 6000
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil || fileCount >= maxFiles || time.Now().After(deadline) {
			return filepath.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			sizeBytes += info.Size()
			fileCount++
		}
		return nil
	})
	return sizeBytes, fileCount
}

func expandRegRoot(root string) string {
	switch strings.ToUpper(strings.TrimSpace(root)) {
	case "HKLM":
		return "HKEY_LOCAL_MACHINE"
	case "HKCU":
		return "HKEY_CURRENT_USER"
	default:
		return root
	}
}

func looksLikeExplicitSharingError(err error) bool {
	if err == nil {
		return false
	}
	if filelock.IsSharingOrLockError(err) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "0x80070020") ||
		strings.Contains(s, "0x80070021") ||
		strings.Contains(s, "sharing") ||
		strings.Contains(s, "used by another process")
}

func looksLikePermissionNeedElevation(path string, err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "0x80070005") || strings.Contains(s, "access is denied") || strings.Contains(s, "0x80270009") {
		return true
	}
	if strings.Contains(s, "aborted") || strings.Contains(s, "0x802700") {
		norm := NormalizeCleanWinPath(path)
		if strings.Contains(norm, `\program files`) || strings.Contains(norm, `\programdata`) || probePathAccessDenied(path) {
			return true
		}
	}
	return false
}

func probePathAccessDenied(path string) bool {
	pPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS)
	h, err := windows.CreateFile(pPtr, windows.DELETE, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err == nil {
		_ = windows.CloseHandle(h)
		return false
	}
	return err == windows.ERROR_ACCESS_DENIED
}

// isPathActivelyLocked 结合 Win32 零共享独占打开试探与 kit/filelock Restart Manager 精确判定文件或目录是否正被进程占用。
func isPathActivelyLocked(targetPath string) bool {
	fi, err := os.Stat(targetPath)
	if err != nil {
		return false
	}
	if !fi.IsDir() {
		if probeSingleFileLocked(targetPath) {
			return true
		}
	} else {
		// 对目录有界抽检内部文件是否存在独占锁
		checked := 0
		locked := false
		_ = filepath.WalkDir(targetPath, func(p string, d os.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			checked++
			if probeSingleFileLocked(p) {
				locked = true
				return filepath.SkipAll
			}
			if checked >= 64 {
				return filepath.SkipAll
			}
			return nil
		})
		if locked {
			return true
		}
	}
	if lockers, ferr := filelock.FindLockingProcesses(targetPath); ferr == nil && len(lockers) > 0 {
		return true
	}
	return false
}

func probeSingleFileLocked(path string) bool {
	pPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(pPtr, windows.DELETE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err == nil {
		_ = windows.CloseHandle(h)
		return false
	}
	return err == windows.ERROR_SHARING_VIOLATION || err == windows.ERROR_LOCK_VIOLATION
}
