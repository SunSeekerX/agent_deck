package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

// BackupFileDigest 记录单份备份文件的相对路径、大小与 SHA256 校验值
type BackupFileDigest struct {
	RelPath      string `json:"relPath"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	IsConfigFile bool   `json:"isConfigFile,omitempty"` // 标识通过 --config 指定的外部配置文件，恢复时还原至实际 layout.ConfigFile
}

// BackupInfo 描述一份可校验、可恢复的全量数据备份包
type BackupInfo struct {
	Format     string             `json:"format,omitempty"`
	ID         string             `json:"id"`
	Reason     string             `json:"reason"`
	AppVersion string             `json:"appVersion"`
	CreatedAt  time.Time          `json:"createdAt"`
	DirPath    string             `json:"dirPath"`
	TotalBytes int64              `json:"totalBytes"`
	Files      []BackupFileDigest `json:"files"`
}

// CreateBackup 执行跨引擎检查点刷盘、安全静默 DuckDB 独占锁并将全部不可重建用户数据打包为带 SHA256 清单的备份快照
func (h *Hub) CreateBackup(reason string) (BackupInfo, error) {
	return h.CreateBackupPreserving(reason)
}

// CreateBackupPreserving 与 CreateBackup 相同，但在按 maxBackups 裁剪旧备份时会无条件保留 preserveDirs 指定的备份目录
func (h *Hub) CreateBackupPreserving(reason string, preserveDirs ...string) (BackupInfo, error) {
	if h == nil {
		return BackupInfo{}, i18n.NewError("t_err_storage_hub_not_init", "Storage hub is not initialized", nil, nil)
	}
	if strings.TrimSpace(reason) == "" {
		reason = "manual"
	}

	h.backupMu.Lock()
	defer h.backupMu.Unlock()

	// 备份前先对 Pebble 做刷盘；Turso 在线备份使用 VACUUM INTO 原子 MVCC 快照（不与并发写竞争磁盘文件），
	// DuckDB 在 Windows 上对主文件持有独占锁，通过 WithQuiescedFile 短暂 CHECKPOINT + 释放锁后复制再重连。
	if h.KV != nil {
		_ = h.KV.Flush()
	}

	var (
		info BackupInfo
		berr error
	)
	runBackup := func() error {
		var err error
		info, err = createBackupFromLayoutWithCore(h.Layout, h.appVersion, reason, h.maxBackups, h.Core, preserveDirs...)
		return err
	}
	if h.Analytics != nil && h.Analytics.Path() != "" && h.Analytics.Path() != ":memory:" {
		berr = h.Analytics.WithQuiescedFile(runBackup)
	} else {
		berr = runBackup()
	}
	return info, berr
}

type backupSourceItem struct {
	srcPath      string
	relPath      string
	isConfigFile bool
}

// createBackupFromLayout 在打开引擎前也可独立调用（用于软件升级前自动安全备份）；
// 完整纳入数据库主文件及恢复日志 (-log/-wal/-shm/-journal/.wal)、实际 ConfigFile、配置方案库、快照、Rules 与 Parquet 冷归档。
func createBackupFromLayout(layout appcfg.DataLayout, appVersion, reason string, maxKeep int) (BackupInfo, error) {
	return createBackupFromLayoutWithCore(layout, appVersion, reason, maxKeep, nil)
}

func createBackupFromLayoutWithCore(layout appcfg.DataLayout, appVersion, reason string, maxKeep int, onlineCore *CoreDB, preserveDirs ...string) (BackupInfo, error) {
	if err := os.MkdirAll(layout.BackupsDir, 0o755); err != nil {
		return BackupInfo{}, i18n.NewError("t_err_storage_backup_mkdir_failed", "Failed to create backup directory", nil, err)
	}
	safeReason := sanitizeBackupTag(reason)
	now := time.Now().UTC()
	id := fmt.Sprintf("%s_%s", now.Format("20060102_150405.000"), safeReason)
	id = strings.ReplaceAll(id, ".", "_")
	destDir := filepath.Join(layout.BackupsDir, id)
	for seq := 1; ; seq++ {
		if _, err := os.Stat(destDir); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s_%02d_%s", now.Format("20060102_150405"), seq, safeReason)
		destDir = filepath.Join(layout.BackupsDir, id)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return BackupInfo{}, i18n.NewError("t_err_storage_backup_subdir_failed", "Failed to create backup subdirectory", nil, err)
	}

	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(destDir)
		}
	}()

	useOnlineCoreSnap := onlineCore != nil && onlineCore.Path() != "" && onlineCore.Path() != ":memory:"
	items, err := collectBackupSourcesWithOptions(layout, useOnlineCoreSnap)
	if err != nil {
		return BackupInfo{}, err
	}

	info := BackupInfo{
		Format:     "agent_deck.backup.v1",
		ID:         id,
		Reason:     reason,
		AppVersion: appVersion,
		CreatedAt:  now,
		DirPath:    destDir,
	}

	// 在线热备份时先通过 Turso VACUUM INTO 生成事务级一致单文件核心库快照，绝不直接拷贝正在并发写入的磁盘主库与 WAL
	if useOnlineCoreSnap {
		coreRel := "core/" + filepath.Base(onlineCore.Path())
		if rawRoot := strings.TrimSpace(layout.Root); rawRoot != "" && rawRoot != ":memory:" {
			if absRoot, rerr := filepath.Abs(rawRoot); rerr == nil {
				if absCore, cerr := filepath.Abs(onlineCore.Path()); cerr == nil {
					if rel, relErr := filepath.Rel(absRoot, absCore); relErr == nil && !strings.HasPrefix(rel, "..") {
						coreRel = filepath.ToSlash(rel)
					}
				}
			}
		}
		dstCore := filepath.Join(destDir, filepath.FromSlash(coreRel))
		if err := onlineCore.SnapshotToFile(dstCore); err != nil {
			return BackupInfo{}, i18n.NewError("t_err_storage_backup_file_failed", "Failed to back up file {file}", i18n.Args{"file": coreRel}, err)
		}
		digest, err := fileSHA256(dstCore)
		if err != nil {
			return BackupInfo{}, err
		}
		st, err := os.Stat(dstCore)
		if err != nil {
			return BackupInfo{}, err
		}
		info.Files = append(info.Files, BackupFileDigest{
			RelPath: coreRel,
			Size:    st.Size(),
			SHA256:  digest,
		})
		info.TotalBytes += st.Size()
	}

	for _, item := range items {
		dst := filepath.Join(destDir, filepath.FromSlash(item.relPath))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return BackupInfo{}, err
		}
		digest, n, err := copyFileWithSHA256(item.srcPath, dst)
		if err != nil {
			return BackupInfo{}, i18n.NewError("t_err_storage_backup_file_failed", "Failed to back up file {file}", i18n.Args{"file": item.relPath}, err)
		}
		info.Files = append(info.Files, BackupFileDigest{
			RelPath:      filepath.ToSlash(item.relPath),
			Size:         n,
			SHA256:       digest,
			IsConfigFile: item.isConfigFile,
		})
		info.TotalBytes += n
	}

	sort.Slice(info.Files, func(i, j int) bool {
		return info.Files[i].RelPath < info.Files[j].RelPath
	})

	manifestBytes, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return BackupInfo{}, err
	}
	if err := appcfg.AtomicWriteFile(filepath.Join(destDir, "backup_manifest.json"), manifestBytes, 0o600); err != nil {
		return BackupInfo{}, err
	}

	cleanupOnErr = false
	if maxKeep > 0 {
		_ = pruneBackupsDir(layout.BackupsDir, maxKeep, preserveDirs...)
	}
	return info, nil
}

// collectBackupSources 收集数据根目录下全部不可重建的用户数据及外部 --config 文件：
// 显式排除可重建缓存（kv/、search/）、备份自身（backups/）、运行日志（logs/）与临时锁文件。
func collectBackupSources(layout appcfg.DataLayout) ([]backupSourceItem, error) {
	return collectBackupSourcesWithOptions(layout, false)
}

func collectBackupSourcesWithOptions(layout appcfg.DataLayout, skipLiveCoreDB bool) ([]backupSourceItem, error) {
	rawRoot := strings.TrimSpace(layout.Root)
	var items []backupSourceItem
	seenSrc := map[string]bool{}

	excludedTopDirs := map[string]bool{
		"kv":      true,
		"search":  true,
		"backups": true,
		"logs":    true,
		"tmp":     true,
		"cache":   true,
	}
	excludedFiles := map[string]bool{
		"tray_handles.json": true,
		"lock":              true,
	}

	// 解析规范化 ConfigFile 绝对路径：无论其位于 layout.Root 内部还是外部，均标记 IsConfigFile 以便精准还原至目标 ConfigFile
	var absCfg, normCfg string
	if cfgPath := strings.TrimSpace(layout.ConfigFile); cfgPath != "" {
		if a, err := filepath.Abs(cfgPath); err == nil {
			absCfg = filepath.Clean(a)
		} else {
			absCfg = filepath.Clean(cfgPath)
		}
		normCfg = strings.ToLower(absCfg)
	}

	// 在线备份模式下，跳过正在活跃写入的 core/agent_deck.db 及伴生日志（由 VACUUM INTO 一致快照替代）
	skipCoreFiles := map[string]bool{}
	if skipLiveCoreDB && strings.TrimSpace(layout.CoreDBPath) != "" && layout.CoreDBPath != ":memory:" {
		baseCore := layout.CoreDBPath
		if a, err := filepath.Abs(baseCore); err == nil {
			baseCore = filepath.Clean(a)
		}
		for _, suf := range []string{"", "-wal", "-shm", "-log", "-journal"} {
			skipCoreFiles[strings.ToLower(baseCore+suf)] = true
		}
	}

	// 注意：合法的相对路径（包括 "--data-dir ."）必须经 filepath.Abs 解析后正常遍历，绝不因 "." 而跳过整个数据目录
	if rawRoot != "" && rawRoot != ":memory:" {
		rootAbs, absErr := filepath.Abs(rawRoot)
		if absErr != nil {
			return nil, absErr
		}
		rootAbs = filepath.Clean(rootAbs)
		if st, err := os.Stat(rootAbs); err == nil && st.IsDir() {
			err := filepath.WalkDir(rootAbs, func(p string, d os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if p == rootAbs {
					return nil
				}
				rel, rerr := filepath.Rel(rootAbs, p)
				if rerr != nil {
					return rerr
				}
				relSlash := filepath.ToSlash(rel)
				parts := strings.Split(relSlash, "/")
				top := strings.ToLower(parts[0])
				if d.IsDir() {
					if excludedTopDirs[top] || strings.HasPrefix(strings.ToLower(d.Name()), ".tmp") {
						return filepath.SkipDir
					}
					return nil
				}
				lowerName := strings.ToLower(d.Name())
				if excludedFiles[lowerName] || strings.HasSuffix(lowerName, ".tmp") || strings.HasSuffix(lowerName, ".part") {
					return nil
				}
				normSrc := strings.ToLower(filepath.Clean(p))
				if skipCoreFiles[normSrc] {
					return nil
				}
				seenSrc[normSrc] = true
				items = append(items, backupSourceItem{
					srcPath:      p,
					relPath:      relSlash,
					isConfigFile: normCfg != "" && normSrc == normCfg,
				})
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}

	// 若 --config 指向的配置文件位于 layout.Root 之外，将其一并纳入全量备份并标记 IsConfigFile
	if absCfg != "" && !seenSrc[normCfg] {
		if st, err := os.Stat(absCfg); err == nil && !st.IsDir() {
			items = append(items, backupSourceItem{
				srcPath:      absCfg,
				relPath:      "_external/config.toml",
				isConfigFile: true,
			})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].relPath < items[j].relPath
	})
	return items, nil
}

// ListBackups 返回全部可用数据备份（最新在前）
func ListBackups(backupsDir string) ([]BackupInfo, error) {
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []BackupInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(backupsDir, e.Name())
		raw, rerr := os.ReadFile(filepath.Join(dir, "backup_manifest.json"))
		if rerr != nil {
			continue
		}
		var info BackupInfo
		if json.Unmarshal(raw, &info) == nil {
			info.DirPath = dir
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// VerifyBackup 校验指定备份包中所有文件的 SHA256 完整性
func VerifyBackup(backupDir string) (BackupInfo, error) {
	raw, err := os.ReadFile(filepath.Join(backupDir, "backup_manifest.json"))
	if err != nil {
		return BackupInfo{}, i18n.NewError("t_err_storage_backup_read_manifest", "Failed to read backup manifest", nil, err)
	}
	var info BackupInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return BackupInfo{}, i18n.NewError("t_err_storage_backup_parse_manifest", "Failed to parse backup manifest", nil, err)
	}
	info.DirPath = backupDir
	for _, f := range info.Files {
		full := filepath.Join(backupDir, filepath.FromSlash(f.RelPath))
		got, err := fileSHA256(full)
		if err != nil {
			return info, i18n.NewError("t_err_storage_backup_file_missing", "Backup file missing or unreadable ({file})", i18n.Args{"file": f.RelPath}, err)
		}
		if !strings.EqualFold(got, f.SHA256) {
			return info, i18n.NewError("t_err_storage_backup_checksum_mismatch", "Backup checksum verification failed ({file}): expected {want}, got {got}", i18n.Args{"file": f.RelPath, "want": f.SHA256, "got": got}, nil)
		}
	}
	return info, nil
}

// RestoreBackupToLayout 先校验 SHA256 完整性，清理目标库残留日志后再完整还原备份中的主文件、恢复日志与外部配置（调用方需先关闭引擎）
func RestoreBackupToLayout(layout appcfg.DataLayout, backupDir string) error {
	info, err := VerifyBackup(backupDir)
	if err != nil {
		return err
	}

	// 先统一清理目标目录可能残留的旧 WAL/MVCC 日志，防止与还原后的主库文件失配；
	// 随后按备份清单原样还原（若备份自身包含崩溃前的 -log/.wal 则会一并完整还原）
	for _, dbFile := range []string{layout.CoreDBPath, layout.AnalyticsDBPath} {
		if strings.TrimSpace(dbFile) == "" || dbFile == ":memory:" {
			continue
		}
		for _, suf := range []string{"-wal", "-shm", "-log", "-journal", ".wal"} {
			_ = os.Remove(dbFile + suf)
		}
	}

	// 先还原非 ConfigFile 的常规文件，最后还原 IsConfigFile 项至目标 layout.ConfigFile，
	// 避免备份中残留的默认 config/config.toml 按字典序覆盖实际 --config 文件。
	restoreOne := func(f BackupFileDigest) error {
		// Older backups may contain runtime scratch files. Never revive them.
		top := strings.ToLower(strings.Split(filepath.ToSlash(filepath.Clean(filepath.FromSlash(f.RelPath))), "/")[0])
		if !f.IsConfigFile && (top == "tmp" || top == "cache") {
			return nil
		}
		src := filepath.Join(backupDir, filepath.FromSlash(f.RelPath))
		dst := filepath.Join(layout.Root, filepath.FromSlash(f.RelPath))
		if f.IsConfigFile && strings.TrimSpace(layout.ConfigFile) != "" {
			dst = layout.ConfigFile
		}
		raw, rerr := os.ReadFile(src)
		if rerr != nil {
			return rerr
		}
		if err := appcfg.AtomicWriteFile(dst, raw, 0o600); err != nil {
			return i18n.NewError("t_err_storage_backup_restore_failed", "Failed to restore file {file}", i18n.Args{"file": f.RelPath}, err)
		}
		return nil
	}
	for _, f := range info.Files {
		if f.IsConfigFile {
			continue
		}
		if err := restoreOne(f); err != nil {
			return err
		}
	}
	for _, f := range info.Files {
		if !f.IsConfigFile {
			continue
		}
		if err := restoreOne(f); err != nil {
			return err
		}
	}
	return nil
}

func normalizeBackupDirKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		trimmed = abs
	}
	trimmed = filepath.Clean(trimmed)
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil && strings.TrimSpace(resolved) != "" {
		trimmed = filepath.Clean(resolved)
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(trimmed)
	}
	return trimmed
}

func pruneBackupsDir(backupsDir string, maxKeep int, preserveDirs ...string) error {
	if maxKeep <= 0 {
		return nil
	}
	list, err := ListBackups(backupsDir)
	if err != nil || len(list) <= maxKeep {
		return err
	}
	preserveSet := make(map[string]bool, len(preserveDirs))
	for _, dir := range preserveDirs {
		if key := normalizeBackupDirKey(dir); key != "" {
			preserveSet[key] = true
		}
	}
	for _, old := range list[maxKeep:] {
		if old.DirPath == "" {
			continue
		}
		if len(preserveSet) > 0 && preserveSet[normalizeBackupDirKey(old.DirPath)] {
			continue
		}
		_ = os.RemoveAll(old.DirPath)
	}
	return nil
}

func copyFileWithSHA256(src, dst string) (string, int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return "", 0, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", 0, err
	}
	if err := out.Close(); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sanitizeBackupTag(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "backup"
	}
	return out
}
