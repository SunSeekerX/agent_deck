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

type snapDirEntry struct {
	name      string
	nameLow   string
	nameNoExt string
	isDir     bool
	isLnk     bool
	de        os.DirEntry
}

type snapContainer struct {
	root    string
	entries []snapDirEntry
}

type snapRegSub struct {
	name    string
	nameLow string
}

type snapRegRoot struct {
	key      winreg.Key
	rootName string
	basePath string
	subs     []snapRegSub
}

// leftoverEnvSnapshot 缓存单次文件系统容器目录与 Software 注册表一级子键快照，供批量残留扫描跨软件零重复 I/O 复用。
type leftoverEnvSnapshot struct {
	localApp      string
	containers    []snapContainer
	shortcutRoots []snapContainer
	regRoots      []snapRegRoot
	vendorDirs    map[string][]snapDirEntry
	vendorRegSubs map[string][]snapRegSub
}

func captureLeftoverEnvSnapshot(ctx context.Context) *leftoverEnvSnapshot {
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	roamingApp := strings.TrimSpace(os.Getenv("APPDATA"))
	progData := strings.TrimSpace(os.Getenv("PROGRAMDATA"))
	userProfile := strings.TrimSpace(os.Getenv("USERPROFILE"))
	localLow := ""
	if userProfile != "" {
		localLow = filepath.Join(userProfile, "AppData", "LocalLow")
	}

	snap := &leftoverEnvSnapshot{
		localApp:      localApp,
		vendorDirs:    make(map[string][]snapDirEntry, 16),
		vendorRegSubs: make(map[string][]snapRegSub, 16),
	}

	containerPaths := []string{
		localApp,
		roamingApp,
		localLow,
		progData,
		filepath.Join(localApp, "Programs"),
	}
	for _, root := range containerPaths {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if root == "" {
			continue
		}
		rawEntries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		dirs := make([]snapDirEntry, 0, len(rawEntries))
		for _, de := range rawEntries {
			if !de.IsDir() {
				continue
			}
			name := de.Name()
			dirs = append(dirs, snapDirEntry{
				name:    name,
				nameLow: strings.ToLower(name),
				isDir:   true,
			})
		}
		snap.containers = append(snap.containers, snapContainer{root: root, entries: dirs})
	}

	shortcutPaths := []string{}
	if roamingApp != "" {
		shortcutPaths = append(shortcutPaths, filepath.Join(roamingApp, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if progData != "" {
		shortcutPaths = append(shortcutPaths, filepath.Join(progData, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if userProfile != "" {
		shortcutPaths = append(shortcutPaths, filepath.Join(userProfile, "Desktop"))
	}
	if pub := strings.TrimSpace(os.Getenv("PUBLIC")); pub != "" {
		shortcutPaths = append(shortcutPaths, filepath.Join(pub, "Desktop"))
	}
	for _, sroot := range shortcutPaths {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		rawEntries, err := os.ReadDir(sroot)
		if err != nil {
			continue
		}
		list := make([]snapDirEntry, 0, len(rawEntries))
		for _, de := range rawEntries {
			name := de.Name()
			isDir := de.IsDir()
			ext := filepath.Ext(name)
			isLnk := !isDir && strings.EqualFold(ext, ".lnk")
			if !isDir && !isLnk {
				continue
			}
			nameNoExt := name
			if isLnk {
				nameNoExt = strings.TrimSuffix(name, ext)
			}
			list = append(list, snapDirEntry{
				name:      name,
				nameLow:   strings.ToLower(name),
				nameNoExt: nameNoExt,
				isDir:     isDir,
				isLnk:     isLnk,
				de:        de,
			})
		}
		snap.shortcutRoots = append(snap.shortcutRoots, snapContainer{root: sroot, entries: list})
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
		if ctx != nil && ctx.Err() != nil {
			break
		}
		k, err := winreg.OpenKey(rr.key, rr.basePath, winreg.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		rawSubs, rerr := k.ReadSubKeyNames(-1)
		_ = k.Close()
		if rerr != nil {
			continue
		}
		subs := make([]snapRegSub, 0, len(rawSubs))
		for _, sub := range rawSubs {
			subs = append(subs, snapRegSub{name: sub, nameLow: strings.ToLower(sub)})
		}
		snap.regRoots = append(snap.regRoots, snapRegRoot{
			key:      rr.key,
			rootName: rr.rootName,
			basePath: rr.basePath,
			subs:     subs,
		})
	}
	return snap
}

func (s *leftoverEnvSnapshot) vendorSubDirs(full string) []snapDirEntry {
	key := strings.ToLower(full)
	if cached, ok := s.vendorDirs[key]; ok {
		return cached
	}
	raw, err := os.ReadDir(full)
	if err != nil {
		s.vendorDirs[key] = nil
		return nil
	}
	out := make([]snapDirEntry, 0, len(raw))
	for _, sde := range raw {
		if !sde.IsDir() {
			continue
		}
		name := sde.Name()
		out = append(out, snapDirEntry{name: name, nameLow: strings.ToLower(name), isDir: true})
	}
	s.vendorDirs[key] = out
	return out
}

func (s *leftoverEnvSnapshot) vendorRegSubKeys(rootKey winreg.Key, rootName, fullSub string) []snapRegSub {
	cacheKey := rootName + "|" + strings.ToLower(fullSub)
	if cached, ok := s.vendorRegSubs[cacheKey]; ok {
		return cached
	}
	vk, err := winreg.OpenKey(rootKey, fullSub, winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		s.vendorRegSubs[cacheKey] = nil
		return nil
	}
	raw, rerr := vk.ReadSubKeyNames(-1)
	_ = vk.Close()
	if rerr != nil {
		s.vendorRegSubs[cacheKey] = nil
		return nil
	}
	out := make([]snapRegSub, 0, len(raw))
	for _, vsub := range raw {
		out = append(out, snapRegSub{name: vsub, nameLow: strings.ToLower(vsub)})
	}
	s.vendorRegSubs[cacheKey] = out
	return out
}

// ScanLeftoversBatch 在批量卸载后的多软件残留扫描中共享单次文件系统与注册表快照，避免 N 次重复 ReadDir / ReadSubKeyNames。
func (w *windowsBackend) ScanLeftoversBatch(ctx context.Context, targets []SoftwareEntry, remaining []SoftwareEntry) []LeftoverScanResult {
	if len(targets) == 0 {
		return nil
	}
	var snap *leftoverEnvSnapshot
	results := make([]LeftoverScanResult, 0, len(targets))
	for i := range targets {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		res, usedSnap := w.scanLeftoversWithSnapshot(ctx, targets[i], remaining, snap)
		if snap == nil && usedSnap != nil {
			snap = usedSnap
		}
		results = append(results, res)
	}
	return results
}

// ScanLeftovers 针对已卸载或孤儿软件扫描残留文件目录、AppData/Packages、开始菜单/桌面快捷方式与白名单注册表键。
// 若目标软件当前仍正常安装（非孤儿且仍存在于注册表或 remaining 活跃列表中），严格拒绝将其自身文件标为可清理残留。
func (w *windowsBackend) ScanLeftovers(ctx context.Context, target SoftwareEntry, remaining []SoftwareEntry) LeftoverScanResult {
	res, _ := w.scanLeftoversWithSnapshot(ctx, target, remaining, nil)
	return res
}

func (w *windowsBackend) scanLeftoversWithSnapshot(ctx context.Context, target SoftwareEntry, remaining []SoftwareEntry, snap *leftoverEnvSnapshot) (LeftoverScanResult, *leftoverEnvSnapshot) {
	start := time.Now()
	res := LeftoverScanResult{
		AppID:     target.ID,
		AppName:   target.DisplayName,
		ScannedAt: start,
	}

	if IsTargetActiveInRemaining(target, remaining) {
		res.TargetStillInstalled = true
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res, snap
	}
	registered, registrationErr := w.IsEntryStillRegistered(ctx, target)
	if registrationErr != nil {
		res.Error = registrationErr.Error()
		return res, snap
	}
	if registered {
		if !target.IsOrphaned {
			res.TargetStillInstalled = true
			return res, snap
		}
		current, err := w.currentOrphan(ctx, target)
		if err != nil {
			res.Error = err.Error()
			return res, snap
		}
		if current == nil {
			res.TargetStillInstalled = true
			return res, snap
		}
		target = *current
	} else if target.IsOrphaned && target.InstallLocation != "" {
		if _, err := os.Stat(target.InstallLocation); !os.IsNotExist(err) {
			res.TargetStillInstalled = true
			return res, snap
		}
	}

	if snap == nil {
		snap = captureLeftoverEnvSnapshot(ctx)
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

	// 2a. AppX PackageFamilyName 数据目录
	if tok.FamilyName != "" && snap.localApp != "" {
		pkgDir := filepath.Join(snap.localApp, "Packages", target.PackageFamilyName)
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

	// 2b. 一级容器子目录扫描：先做廉价名称/厂商匹配，命中后再做路径拼接与 ConflictsWithPath 校验
	for _, cont := range snap.containers {
		if ctx.Err() != nil {
			break
		}
		for _, de := range cont.entries {
			if conf, reason, ok := MatchFolderConfidence(de.name, tok); ok {
				full := filepath.Join(cont.root, de.name)
				if !IsProtectedFilePath(full) && !conflicts.ConflictsWithPath(full) {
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
				}
				continue
			}
			// 厂商二级子目录检查（如 AppData\Roaming\<Vendor>\<AppName>）
			if tok.VendorNames[de.nameLow] {
				full := filepath.Join(cont.root, de.name)
				if IsProtectedFilePath(full) || conflicts.ConflictsWithPath(full) {
					continue
				}
				for _, sde := range snap.vendorSubDirs(full) {
					conf, reason, ok := MatchFolderConfidence(sde.name, tok)
					if !ok {
						continue
					}
					subFull := filepath.Join(full, sde.name)
					if IsProtectedFilePath(subFull) || conflicts.ConflictsWithPath(subFull) {
						continue
					}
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

	// 3. 开始菜单与桌面同名快捷方式（先做高置信度名称匹配再做路径保护与冲突检查）
	for _, sc := range snap.shortcutRoots {
		if ctx.Err() != nil {
			break
		}
		for _, de := range sc.entries {
			if de.isLnk {
				conf, _, ok := MatchFolderConfidence(de.nameNoExt, tok)
				if !ok || conf != ConfidenceHigh {
					continue
				}
				full := filepath.Join(sc.root, de.name)
				if IsProtectedFilePath(full) || conflicts.ConflictsWithPath(full) {
					continue
				}
				var sz int64
				if de.de != nil {
					if info, ierr := de.de.Info(); ierr == nil {
						sz = info.Size()
					}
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
			} else if de.isDir {
				conf, _, ok := MatchFolderConfidence(de.name, tok)
				if !ok || conf != ConfidenceHigh {
					continue
				}
				full := filepath.Join(sc.root, de.name)
				if IsProtectedFilePath(full) || conflicts.ConflictsWithPath(full) {
					continue
				}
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

	for _, rr := range snap.regRoots {
		if ctx.Err() != nil {
			break
		}
		for _, sub := range rr.subs {
			if !conflicts.ExactNames[sub.nameLow] {
				if conf, _, ok := MatchFolderConfidence(sub.name, tok); ok {
					fullSub := rr.basePath + `\` + sub.name
					if !IsProtectedRegistryPath(rr.rootName, fullSub) {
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
					}
					continue
				}
			}
			// 厂商二级注册表键（HKCU\Software\<Vendor>\<AppName>）
			if tok.VendorNames[sub.nameLow] {
				fullSub := rr.basePath + `\` + sub.name
				for _, vsub := range snap.vendorRegSubKeys(rr.key, rr.rootName, fullSub) {
					if conflicts.ExactNames[vsub.nameLow] {
						continue
					}
					conf, _, ok := MatchFolderConfidence(vsub.name, tok)
					if !ok {
						continue
					}
					vFull := fullSub + `\` + vsub.name
					if IsProtectedRegistryPath(rr.rootName, vFull) {
						continue
					}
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

	res.ElapsedMs = time.Since(start).Milliseconds()
	ownerCopy := target
	for i := range res.Items {
		res.Items[i].Owner = &ownerCopy
	}
	return FinalizeLeftoverScan(res), snap
}

// currentOrphan 直接按目标注册表单键探测当前是否仍为合法孤儿条目，避免全量重扫数百条 Uninstall 键。
func (w *windowsBackend) currentOrphan(ctx context.Context, target SoftwareEntry) (*SoftwareEntry, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	rootKey, ok := parseRegistryRoot(target.RegistryRoot)
	if !ok || strings.TrimSpace(target.RegistryKeyPath) == "" {
		return nil, nil
	}
	keyPath := strings.Trim(strings.TrimSpace(target.RegistryKeyPath), `\`)
	sub := strings.TrimSpace(target.RegistrySubKey)
	if sub == "" {
		if idx := strings.LastIndexByte(keyPath, '\\'); idx >= 0 && idx+1 < len(keyPath) {
			sub = keyPath[idx+1:]
		} else {
			sub = keyPath
		}
	}
	matchedRoot := win32UninstallRoot{
		rootKey:  rootKey,
		rootName: strings.ToUpper(strings.TrimSpace(target.RegistryRoot)),
		source:   target.Source,
		arch:     target.Arch,
		scope:    target.Scope,
	}
	keyLow := strings.ToLower(keyPath)
	for _, r := range win32UninstallRoots {
		if r.rootKey == rootKey && strings.HasPrefix(keyLow, strings.ToLower(r.regPath)+`\`) {
			matchedRoot = r
			break
		}
	}
	if matchedRoot.source == "" {
		if rootKey == winreg.CURRENT_USER {
			matchedRoot.source, matchedRoot.arch, matchedRoot.scope = SourceWin32User, "x64", "user"
		} else if strings.Contains(keyLow, `\wow6432node\`) {
			matchedRoot.source, matchedRoot.arch, matchedRoot.scope = SourceWin32X86, "x86", "machine"
		} else {
			matchedRoot.source, matchedRoot.arch, matchedRoot.scope = SourceWin32X64, "x64", "machine"
		}
	}
	entry, exists := readWin32UninstallEntry(matchedRoot, keyPath, sub)
	if !exists {
		return nil, nil
	}
	if entry.IsOrphaned && !entry.IsProtected {
		return &entry, nil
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
