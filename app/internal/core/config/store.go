package appcfg

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"github.com/BurntSushi/toml"
)

// LoadResult 描述配置文件读取结果
type LoadResult struct {
	Config Config
	Found  bool
	Path   string
}

// SnapshotMeta 描述一次配置文件写入前自动留存的历史快照
type SnapshotMeta struct {
	ID              string    `json:"id"`
	AgentID         string    `json:"agentId"`
	TargetPath      string    `json:"targetPath"`
	SnapPath        string    `json:"snapPath"`
	FileName        string    `json:"fileName"`
	Size            int64     `json:"size"`
	CreatedAt       time.Time `json:"createdAt"`
	Kind            string    `json:"kind,omitempty"`
	IsBaseline      bool      `json:"isBaseline,omitempty"`      // 首次修改前自动留存的初始默认备份（永不自动清理）
	BaselineCreated bool      `json:"baselineCreated,omitempty"` // 本次 CreateSnapshot 是否刚刚新建了初始默认备份
}

// DefaultDir 返回应用自身配置与数据根目录（兼容安装版、便携版与环境变量覆盖）
func DefaultDir() (string, error) {
	layout, err := DefaultLayout()
	if err != nil {
		return "", err
	}
	return layout.Root, nil
}

// DefaultConfigPath 返回应用主配置文件路径（<DataRoot>/config/config.toml）
func DefaultConfigPath() (string, error) {
	layout, err := DefaultLayout()
	if err != nil {
		return "", err
	}
	return layout.ConfigFile, nil
}

// DefaultDBPath 返回核心关系事务主库路径（<DataRoot>/core/agent_deck.db）
func DefaultDBPath() (string, error) {
	layout, err := DefaultLayout()
	if err != nil {
		return "", err
	}
	return layout.CoreDBPath, nil
}

// SnapshotsDir 返回配置文件自动快照根目录（<DataRoot>/snapshots）
func SnapshotsDir() (string, error) {
	layout, err := DefaultLayout()
	if err != nil {
		return "", err
	}
	return layout.SnapshotsDir, nil
}

// Load 读取应用配置；文件不存在时返回默认值，文件损坏时返回错误且不覆写
func Load(path string) (LoadResult, error) {
	if strings.TrimSpace(path) == "" {
		p, err := DefaultConfigPath()
		if err != nil {
			return LoadResult{Config: DefaultConfig()}, err
		}
		path = p
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := DefaultConfig()
			return LoadResult{Config: cfg, Found: false, Path: path}, nil
		}
		return LoadResult{Config: DefaultConfig(), Path: path}, i18n.NewError("t_err_appcfg_read_failed", "读取配置失败", nil, err)
	}
	cfg := DefaultConfig()
	metadata, err := toml.Decode(string(raw), &cfg)
	if err != nil {
		return LoadResult{Config: DefaultConfig(), Found: true, Path: path}, i18n.NewError("t_err_appcfg_corrupt_readonly", "配置文件语法损坏（已进入只读保护）", nil, err)
	}
	if metadata.IsDefined("logging", "level") {
		cfg.Logging.Configured = true
	}
	if !metadata.IsDefined("privacy_mask_initialized") {
		cfg.PrivacyMask = true
		cfg.PrivacyMaskInitialized = true
	}
	cfg.Normalize()
	return LoadResult{Config: cfg, Found: true, Path: path}, nil
}

// SaveAtomic 以临时文件 + .bak 原子方式保存应用配置
func SaveAtomic(path string, cfg Config) error {
	if strings.TrimSpace(path) == "" {
		p, err := DefaultConfigPath()
		if err != nil {
			return err
		}
		path = p
	}
	cfg.Normalize()
	// Automatic defaults remain absent on disk so adding level always expresses intent.
	if !cfg.Logging.Configured {
		cfg.Logging.Level = ""
	}

	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return fmt.Errorf("序列化应用配置失败: %w", err)
	}
	return AtomicWriteFile(path, buf.Bytes(), 0o600)
}

// AtomicWriteFile 使用同目录临时文件 + 落盘刷新 + .bak 留存原子写入文件
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录失败 %s: %w", dir, err)
	}

	// 若目标已存在，先写入 .bak 以便异常时手动恢复（.bak 写失败时返回错误，不静默继续）
	if oldBytes, err := os.ReadFile(path); err == nil {
		if bytes.Equal(oldBytes, data) {
			return nil
		}
		if bakErr := writeTempAndReplace(path+".bak", oldBytes, perm); bakErr != nil {
			return fmt.Errorf("写入备份文件 %s.bak 失败（已中止覆盖原文件）: %w", path, bakErr)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return filelock.WrapIfLocked(path, "读取配置备份", fmt.Errorf("读取原文件 %s 失败（已中止覆盖）: %w", path, err))
	}

	if err := writeTempAndReplace(path, data, perm); err != nil {
		wrapped := filelock.WrapIfLocked(path, "写入配置", err)
		if _, isLocked := filelock.AsFileLockError(wrapped); isLocked {
			return wrapped
		}
		return fmt.Errorf("原子替换文件失败 %s: %w", path, err)
	}
	return nil
}

func writeTempAndReplace(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".agent_deck_tmp_*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("刷盘失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	_ = os.Chmod(tmpPath, perm)

	if err := replaceFile(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func snapshotBucket(baseDir, agentID, targetPath string) string {
	safeAgent := sanitizeName(agentID)
	if safeAgent == "" {
		safeAgent = "custom"
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(targetPath))))
	hash8 := hex.EncodeToString(sum[:4])
	base := sanitizeName(filepath.Base(targetPath))
	if base == "" {
		base = "config"
	}
	return filepath.Join(baseDir, safeAgent, base+"_"+hash8)
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "._")
}

var snapshotSeq atomic.Uint64

const baselineFilePrefix = "baseline"

func isBaselineFileName(name string) bool {
	return strings.HasPrefix(name, baselineFilePrefix+".") || name == baselineFilePrefix
}

func baselineFilePath(bucket, targetPath string) (string, string) {
	ext := filepath.Ext(targetPath)
	if ext == "" {
		ext = ".bak"
	}
	name := baselineFilePrefix + ext
	return filepath.Join(bucket, name), name
}

// CreateSnapshot 在改写目标配置文件前自动留存一份带时间戳的副本；
// 若目标文件尚未留存过「初始默认备份」，首次修改前会自动固化一份永不清理的 baseline 备份。
func CreateSnapshot(baseDir, agentID, targetPath string, maxKeep int) (SnapshotMeta, error) {
	if strings.TrimSpace(baseDir) == "" {
		d, err := SnapshotsDir()
		if err != nil {
			return SnapshotMeta{}, err
		}
		baseDir = d
	}
	raw, err := os.ReadFile(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SnapshotMeta{}, nil
		}
		return SnapshotMeta{}, fmt.Errorf("读取待快照文件失败: %w", err)
	}
	bucket := snapshotBucket(baseDir, agentID, targetPath)
	if err := os.MkdirAll(bucket, 0o755); err != nil {
		return SnapshotMeta{}, fmt.Errorf("创建快照目录失败: %w", err)
	}

	// 首次修改前自动留存用户原有的初始默认配置备份（已存在则绝不覆写、永不自动裁剪；目录占用或写入失败均中止）
	baselineCreated := false
	basePath, _ := baselineFilePath(bucket, targetPath)
	if info, statErr := os.Stat(basePath); errors.Is(statErr, os.ErrNotExist) {
		if berr := writeTempAndReplace(basePath, raw, 0o600); berr != nil {
			return SnapshotMeta{}, fmt.Errorf("写入初始默认备份失败: %w", berr)
		}
		baselineCreated = true
	} else if statErr != nil {
		return SnapshotMeta{}, fmt.Errorf("检查初始默认备份失败: %w", statErr)
	} else if info.IsDir() {
		return SnapshotMeta{}, fmt.Errorf("初始默认备份路径被目录占用，无法创建基线备份: %s", basePath)
	}

	now := time.Now().UTC()
	seq := snapshotSeq.Add(1)
	ts := fmt.Sprintf("%s_%06d", now.Format("20060102_150405.000000000"), seq)
	ext := filepath.Ext(targetPath)
	if ext == "" {
		ext = ".bak"
	}
	snapName := ts + ext
	snapPath := filepath.Join(bucket, snapName)
	if err := os.WriteFile(snapPath, raw, 0o600); err != nil {
		return SnapshotMeta{}, fmt.Errorf("写入快照失败: %w", err)
	}
	if maxKeep > 0 {
		_ = pruneBucket(bucket, maxKeep)
	}
	return SnapshotMeta{
		ID:              ts,
		AgentID:         agentID,
		TargetPath:      targetPath,
		SnapPath:        snapPath,
		FileName:        snapName,
		Size:            int64(len(raw)),
		CreatedAt:       now,
		BaselineCreated: baselineCreated,
	}, nil
}

// GetBaselineSnapshot 查询指定配置文件是否已有首次修改前自动留存的「初始默认备份」
func GetBaselineSnapshot(baseDir, agentID, targetPath string) (SnapshotMeta, bool) {
	if strings.TrimSpace(targetPath) == "" {
		return SnapshotMeta{}, false
	}
	if strings.TrimSpace(baseDir) == "" {
		d, err := SnapshotsDir()
		if err != nil {
			return SnapshotMeta{}, false
		}
		baseDir = d
	}
	bucket := snapshotBucket(baseDir, agentID, targetPath)
	basePath, baseName := baselineFilePath(bucket, targetPath)
	if info, err := os.Stat(basePath); err == nil && !info.IsDir() {
		return SnapshotMeta{
			ID:         baselineFilePrefix,
			AgentID:    agentID,
			TargetPath: targetPath,
			SnapPath:   basePath,
			FileName:   baseName,
			Size:       info.Size(),
			CreatedAt:  info.ModTime().UTC(),
			IsBaseline: true,
			Kind:       snapshotKindForPath(basePath),
		}, true
	}
	// 兼容自定义扩展名的永久基线快照（例如 Kiro CLI SQLite 的 baseline.kiro_cli_snap.json）
	if entries, rerr := os.ReadDir(bucket); rerr == nil {
		for _, entry := range entries {
			if entry.IsDir() || !isBaselineFileName(entry.Name()) {
				continue
			}
			info, ierr := entry.Info()
			if ierr != nil || info.IsDir() {
				continue
			}
			return SnapshotMeta{
				ID:         baselineFilePrefix,
				AgentID:    agentID,
				TargetPath: targetPath,
				SnapPath:   filepath.Join(bucket, entry.Name()),
				FileName:   entry.Name(),
				Size:       info.Size(),
				CreatedAt:  info.ModTime().UTC(),
				IsBaseline: true,
				Kind:       snapshotKindForPath(entry.Name()),
			}, true
		}
	}
	return SnapshotMeta{}, false
}

// ListSnapshots 返回指定目标配置文件的所有历史快照（常规快照最新在前，初始默认备份标记 IsBaseline 并置底/可独立提取）
func ListSnapshots(baseDir, agentID, targetPath string) ([]SnapshotMeta, error) {
	if strings.TrimSpace(baseDir) == "" {
		d, err := SnapshotsDir()
		if err != nil {
			return nil, err
		}
		baseDir = d
	}
	bucket := snapshotBucket(baseDir, agentID, targetPath)
	entries, err := os.ReadDir(bucket)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]SnapshotMeta, 0, len(entries))
	var baseline *SnapshotMeta
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, ierr := entry.Info()
		if ierr != nil {
			continue
		}
		name := entry.Name()
		if isBaselineFileName(name) {
			b := SnapshotMeta{
				ID:         baselineFilePrefix,
				AgentID:    agentID,
				TargetPath: targetPath,
				SnapPath:   filepath.Join(bucket, name),
				FileName:   name,
				Size:       info.Size(),
				CreatedAt:  info.ModTime().UTC(),
				IsBaseline: true,
				Kind:       snapshotKindForPath(name),
			}
			baseline = &b
			continue
		}
		id := strings.TrimSuffix(name, filepath.Ext(name))
		ts := info.ModTime().UTC()
		tsPart := id
		if parts := strings.Split(id, "_"); len(parts) >= 2 {
			tsPart = parts[0] + "_" + parts[1]
		}
		if parsed, perr := time.Parse("20060102_150405.000000000", tsPart); perr == nil {
			ts = parsed
		}
		out = append(out, SnapshotMeta{
			ID:         id,
			AgentID:    agentID,
			TargetPath: targetPath,
			SnapPath:   filepath.Join(bucket, name),
			FileName:   name,
			Size:       info.Size(),
			CreatedAt:  ts,
			Kind:       snapshotKindForPath(name),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].FileName > out[j].FileName
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if baseline != nil {
		out = append([]SnapshotMeta{*baseline}, out...)
	}
	return out, nil
}

// RestoreSnapshot 将指定快照原子恢复到目标路径（恢复前也会把当前版本另存一份快照）
func RestoreSnapshot(baseDir, agentID, snapPath, targetPath string, maxKeep int) error {
	entry, err := resolveRollbackEntry(agentID, RollbackFileEntry{
		TargetPath: targetPath, SnapshotPath: snapPath, ExistedBefore: true,
	})
	if err != nil {
		return err
	}
	if entry.Kind != "" && entry.Kind != "file" {
		fn, _ := getRollbackHandler(entry.Kind)
		_, err := fn(baseDir, agentID, entry, maxKeep)
		return err
	}
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		return fmt.Errorf("读取历史快照失败: %w", err)
	}
	if _, err := CreateSnapshot(baseDir, agentID, targetPath, maxKeep); err != nil {
		return fmt.Errorf("恢复前备份失败（已中止覆盖）: %w", err)
	}
	return AtomicWriteFile(targetPath, raw, 0o600)
}

func pruneBucket(bucket string, maxKeep int) error {
	entries, err := os.ReadDir(bucket)
	if err != nil {
		return err
	}
	// 仅裁剪常规时间戳快照，永久跳过 baseline 初始默认备份
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || isBaselineFileName(e.Name()) {
			continue
		}
		names = append(names, e.Name())
	}
	if len(names) <= maxKeep {
		return nil
	}
	sort.Strings(names)
	for _, name := range names[:len(names)-maxKeep] {
		_ = os.Remove(filepath.Join(bucket, name))
	}
	return nil
}
