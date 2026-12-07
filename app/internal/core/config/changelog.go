package appcfg

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/i18n"
)

const (
	maxChangeLogKeep = 500
	maxDiffLines     = 240
)

// RollbackFileEntry 描述多文件变更（如多文件 OAuth 切号、SQLite 同步）中单个目标与备份快照的精确映射
type RollbackFileEntry struct {
	TargetPath    string `json:"targetPath"`
	SnapshotPath  string `json:"snapshotPath,omitempty"`
	ExistedBefore bool   `json:"existedBefore"`
	Kind          string `json:"kind,omitempty"` // ""|"file" | "kiro_cli_sqlite"
}

// RollbackKindHandler 允许业务域注册非普通文件（如 SQLite 表状态）的精确回退处理器
type RollbackKindHandler func(snapDir, agentID string, entry RollbackFileEntry, maxKeep int) (preRollback RollbackFileEntry, err error)

var (
	rollbackHandlersMu    sync.RWMutex
	rollbackHandlers      = map[string]RollbackKindHandler{}
	rollbackSnapshotKinds = map[string]string{}
)

// RegisterRollbackHandler 注册自定义 Kind 的回退恢复处理器（如 kiro_cli_sqlite）
func RegisterRollbackHandler(kind string, fn RollbackKindHandler, snapshotSuffixes ...string) {
	k := strings.TrimSpace(kind)
	if k == "" || fn == nil {
		return
	}
	rollbackHandlersMu.Lock()
	rollbackHandlers[k] = fn
	for _, suffix := range snapshotSuffixes {
		if suffix = strings.ToLower(strings.TrimSpace(suffix)); suffix != "" {
			rollbackSnapshotKinds[suffix] = k
		}
	}
	rollbackHandlersMu.Unlock()
}

func snapshotKindForPath(path string) string {
	name := strings.ToLower(filepath.Base(path))
	rollbackHandlersMu.RLock()
	defer rollbackHandlersMu.RUnlock()
	kind, longest := "", 0
	for suffix, candidate := range rollbackSnapshotKinds {
		if len(suffix) > longest && strings.HasSuffix(name, suffix) {
			kind, longest = candidate, len(suffix)
		}
	}
	return kind
}

// resolveRollbackEntry 防止序列化状态快照被当成目标数据库的原始文件写回。
func resolveRollbackEntry(entry RollbackFileEntry) (RollbackFileEntry, error) {
	if kind := snapshotKindForPath(entry.SnapshotPath); kind != "" {
		if entry.Kind != "" && entry.Kind != "file" && entry.Kind != kind {
			return entry, fmt.Errorf("快照类型 %s 与回退类型 %s 不匹配", kind, entry.Kind)
		}
		entry.Kind = kind
	}
	if entry.Kind != "" && entry.Kind != "file" {
		if _, ok := getRollbackHandler(entry.Kind); !ok {
			return entry, fmt.Errorf("缺少 %s 类型的回退处理器", entry.Kind)
		}
		return entry, nil
	}
	if entry.ExistedBefore && isSQLiteSnapshotTarget(entry.TargetPath) {
		f, err := os.Open(entry.SnapshotPath)
		if err != nil {
			return entry, err
		}
		var header [16]byte
		_, readErr := io.ReadFull(f, header[:])
		_ = f.Close()
		if readErr != nil || string(header[:]) != "SQLite format 3\x00" {
			return entry, fmt.Errorf("拒绝将非 SQLite 原始快照覆盖数据库 %s；需要对应类型的回退处理器", filepath.Base(entry.TargetPath))
		}
	}
	return entry, nil
}

func isSQLiteSnapshotTarget(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".db", ".sqlite", ".sqlite3", ".vscdb":
		return true
	default:
		return false
	}
}

func getRollbackHandler(kind string) (RollbackKindHandler, bool) {
	rollbackHandlersMu.RLock()
	fn, ok := rollbackHandlers[strings.TrimSpace(kind)]
	rollbackHandlersMu.RUnlock()
	return fn, ok
}

// ChangeRecord 记录每次通过 AgentDeck 触发的配置、规则、MCP、账号或网关变更，支持追溯与一键回退
type ChangeRecord struct {
	ID           string              `json:"id"`
	Timestamp    time.Time           `json:"timestamp"`
	Category     string              `json:"category"` // config | raw | mcp | rule | gateway | account | rollback | env | wintweak
	Action       string              `json:"action"`   // 可视化保存 | 源码修改 | MCP 同步 | 规则保存 | 网关切换 | 切换 OAuth 账号 | 快照回退
	ActionCode   string              `json:"actionCode,omitempty"`
	AgentID      string              `json:"agentId"`
	AgentName    string              `json:"agentName"`
	EnvID        string              `json:"envId"`
	EnvLabel     string              `json:"envLabel"`
	TargetPath   string              `json:"targetPath"`
	SnapshotPath string              `json:"snapshotPath,omitempty"`
	Files        []RollbackFileEntry `json:"files,omitempty"`
	Summary      string              `json:"summary"`
	AddedLines   int                 `json:"addedLines"`
	RemovedLines int                 `json:"removedLines"`
	DiffPreview  string              `json:"diffPreview,omitempty"`
	CanRollback  bool                `json:"canRollback"`
}

// ChangeLogBackend 定义核心数据库对配置变更记录的持久化接口（由 storage.CoreDB 挂载）
type ChangeLogBackend interface {
	InsertChangeRecord(rec ChangeRecord, maxKeep int) error
	ListChangeRecords(limit int) ([]ChangeRecord, error)
}

var (
	changeLogMu       sync.Mutex
	changeLogSeq      atomic.Uint64
	changeLogBackends = map[string]ChangeLogBackend{}
)

func normBackendKey(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		if d, err := DefaultDir(); err == nil {
			dir = d
		}
	}
	return strings.ToLower(filepath.Clean(dir))
}

// RegisterChangeLogBackend 为指定数据根目录挂载数据库变更记录后端（替代散落 JSONL 文件）
func RegisterChangeLogBackend(dataDir string, backend ChangeLogBackend) {
	key := normBackendKey(dataDir)
	changeLogMu.Lock()
	defer changeLogMu.Unlock()
	if backend == nil {
		delete(changeLogBackends, key)
		return
	}
	changeLogBackends[key] = backend
}

func getChangeLogBackend(dataDir string) ChangeLogBackend {
	key := normBackendKey(dataDir)
	changeLogMu.Lock()
	b := changeLogBackends[key]
	changeLogMu.Unlock()
	return b
}

// ChangeLogPath 返回未挂载数据库后端时的回退记录路径
func ChangeLogPath(dataDir string) (string, error) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		d, err := DefaultDir()
		if err != nil {
			return "", err
		}
		dir = d
	}
	return filepath.Join(dir, "logs", "changelog.jsonl"), nil
}

// AppendChangeLog 追加一条变更记录（优先写入核心数据库 change_logs 表，并自动裁剪保留最近 maxChangeLogKeep 条）
func AppendChangeLog(dataDir string, rec ChangeRecord) (ChangeRecord, error) {
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	if rec.ID == "" {
		seq := changeLogSeq.Add(1)
		rec.ID = fmt.Sprintf("chg_%s_%06d", rec.Timestamp.UTC().Format("20060102_150405.000"), seq)
	}
	if rec.ActionCode == "" {
		rec.ActionCode = NormalizeActionCode(rec.Action, rec.Category)
	}
	rec.CanRollback = canRecordRollback(rec)

	if backend := getChangeLogBackend(dataDir); backend != nil {
		if err := backend.InsertChangeRecord(rec, maxChangeLogKeep); err != nil {
			return rec, err
		}
		return rec, nil
	}

	path, err := ChangeLogPath(dataDir)
	if err != nil {
		return rec, err
	}

	changeLogMu.Lock()
	defer changeLogMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return rec, fmt.Errorf("创建变更日志目录失败: %w", err)
	}

	line, err := json.Marshal(rec)
	if err != nil {
		return rec, fmt.Errorf("序列化变更记录失败: %w", err)
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return rec, fmt.Errorf("打开变更日志失败: %w", err)
	}
	_, werr := f.Write(append(line, '\n'))
	cerr := f.Close()
	if werr != nil {
		return rec, werr
	}
	if cerr != nil {
		return rec, cerr
	}

	_ = trimChangeLogLocked(path, maxChangeLogKeep)
	return rec, nil
}

// ListChangeLogs 按最新在前返回持久化变更记录，并核查快照文件是否仍可用于一键回退
func ListChangeLogs(dataDir string, limit int) ([]ChangeRecord, error) {
	if backend := getChangeLogBackend(dataDir); backend != nil {
		list, err := backend.ListChangeRecords(limit)
		if err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].ActionCode == "" {
				list[i].ActionCode = NormalizeActionCode(list[i].Action, list[i].Category)
			}
			list[i].CanRollback = canRecordRollback(list[i])
		}
		return list, nil
	}

	path, err := ChangeLogPath(dataDir)
	if err != nil {
		return nil, err
	}
	changeLogMu.Lock()
	defer changeLogMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var all []ChangeRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var rec ChangeRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			continue
		}
		if rec.ActionCode == "" {
			rec.ActionCode = NormalizeActionCode(rec.Action, rec.Category)
		}
		rec.CanRollback = canRecordRollback(rec)
		all = append(all, rec)
	}

	// 反转为最新在前
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// canRecordRollback 检查变更记录（单文件或多文件事务）是否具备完整可用的回退快照
func canRecordRollback(rec ChangeRecord) bool {
	if len(rec.Files) > 0 {
		for _, f := range rec.Files {
			if strings.TrimSpace(f.TargetPath) == "" {
				return false
			}
			if f.ExistedBefore {
				if strings.TrimSpace(f.SnapshotPath) == "" {
					return false
				}
				if info, err := os.Stat(f.SnapshotPath); err != nil || info.IsDir() {
					return false
				}
			}
		}
		return true
	}
	if strings.TrimSpace(rec.SnapshotPath) == "" || strings.TrimSpace(rec.TargetPath) == "" {
		return false
	}
	info, err := os.Stat(rec.SnapshotPath)
	return err == nil && !info.IsDir()
}

// CreateRawSnapshotBytes 将任意序列化快照字节（例如 SQLite 表状态 JSON）写入快照桶，
// 首次修改前同时自动固化一份永不被 maxKeep 裁剪的永久 baseline 初始备份。
func CreateRawSnapshotBytes(baseDir, agentID, targetPath, ext string, raw []byte, maxKeep int) (SnapshotMeta, error) {
	if strings.TrimSpace(baseDir) == "" {
		d, err := SnapshotsDir()
		if err != nil {
			return SnapshotMeta{}, err
		}
		baseDir = d
	}
	bucket := snapshotBucket(baseDir, agentID, targetPath)
	if err := os.MkdirAll(bucket, 0o755); err != nil {
		return SnapshotMeta{}, fmt.Errorf("创建快照目录失败: %w", err)
	}
	if ext == "" {
		ext = ".json"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}

	baselineCreated := false
	baseName := baselineFilePrefix + ext
	basePath := filepath.Join(bucket, baseName)
	if info, statErr := os.Stat(basePath); errors.Is(statErr, os.ErrNotExist) {
		if berr := writeTempAndReplace(basePath, raw, 0o600); berr != nil {
			return SnapshotMeta{}, fmt.Errorf("写入原始初始默认备份失败: %w", berr)
		}
		baselineCreated = true
	} else if statErr != nil {
		return SnapshotMeta{}, fmt.Errorf("检查原始初始默认备份失败: %w", statErr)
	} else if info.IsDir() {
		return SnapshotMeta{}, fmt.Errorf("原始初始默认备份路径被目录占用: %s", basePath)
	}

	now := time.Now().UTC()
	seq := snapshotSeq.Add(1)
	ts := fmt.Sprintf("%s_%06d", now.Format("20060102_150405.000000000"), seq)
	snapName := ts + ext
	snapPath := filepath.Join(bucket, snapName)
	if err := writeTempAndReplace(snapPath, raw, 0o600); err != nil {
		return SnapshotMeta{}, fmt.Errorf("写入原始快照失败: %w", err)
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
		Kind:            snapshotKindForPath(snapPath),
	}, nil
}

// RollbackChange 将指定变更记录回退至修改前快照（支持单文件与多文件事务）；
// 回退前强制留存当前状态快照，若备份失败则立即中止，绝不在无兜底情况下覆写真实配置。
func RollbackChange(snapDir, dataDir string, rec ChangeRecord, maxKeep int) (ChangeRecord, error) {
	if len(rec.Files) > 0 {
		return rollbackMultiFiles(snapDir, dataDir, rec, maxKeep)
	}
	if strings.TrimSpace(rec.SnapshotPath) == "" {
		return ChangeRecord{}, fmt.Errorf("该条记录未关联可回退的快照文件")
	}
	if strings.TrimSpace(rec.TargetPath) == "" {
		return ChangeRecord{}, fmt.Errorf("该条记录缺少目标文件路径")
	}
	entry, err := resolveRollbackEntry(RollbackFileEntry{
		TargetPath: rec.TargetPath, SnapshotPath: rec.SnapshotPath, ExistedBefore: true,
	})
	if err != nil {
		return ChangeRecord{}, err
	}
	if entry.Kind != "" && entry.Kind != "file" {
		rec.Files = []RollbackFileEntry{entry}
		return rollbackMultiFiles(snapDir, dataDir, rec, maxKeep)
	}
	snapBytes, err := os.ReadFile(rec.SnapshotPath)
	if err != nil {
		return ChangeRecord{}, fmt.Errorf("读取历史快照失败: %w", err)
	}
	currentBytes, statReadErr := os.ReadFile(rec.TargetPath)
	if statReadErr != nil && !errors.Is(statReadErr, os.ErrNotExist) {
		return ChangeRecord{}, fmt.Errorf("读取当前配置失败（已中止回退）: %w", statReadErr)
	}
	targetExists := statReadErr == nil

	// 回退前对当前磁盘文件强制拍一份安全快照；备份失败直接中止，保证回退本身可撤销
	var preRollbackSnap SnapshotMeta
	if targetExists {
		var serr error
		preRollbackSnap, serr = CreateSnapshot(snapDir, rec.AgentID, rec.TargetPath, maxKeep)
		if serr != nil || strings.TrimSpace(preRollbackSnap.SnapPath) == "" {
			if serr == nil {
				serr = fmt.Errorf("未生成有效回退前快照")
			}
			return ChangeRecord{}, fmt.Errorf("回退前备份当前配置失败（已中止覆盖）: %w", serr)
		}
	}

	if err := AtomicWriteFile(rec.TargetPath, snapBytes, 0o600); err != nil {
		return ChangeRecord{}, err
	}

	preview, add, del := BuildCompactDiff(string(currentBytes), string(snapBytes), maxDiffLines)
	newRec := ChangeRecord{
		Timestamp:    time.Now().UTC(),
		Category:     "rollback",
		Action:       "一键回退",
		ActionCode:   "rollback",
		AgentID:      rec.AgentID,
		AgentName:    rec.AgentName,
		EnvID:        rec.EnvID,
		EnvLabel:     rec.EnvLabel,
		TargetPath:   rec.TargetPath,
		SnapshotPath: preRollbackSnap.SnapPath,
		Files: []RollbackFileEntry{{
			TargetPath:    rec.TargetPath,
			SnapshotPath:  preRollbackSnap.SnapPath,
			ExistedBefore: targetExists,
		}},
		Summary:      fmt.Sprintf("回退至 %s 前快照 (%s)", rec.Action, filepath.Base(rec.TargetPath)),
		AddedLines:   add,
		RemovedLines: del,
		DiffPreview:  preview,
		CanRollback:  preRollbackSnap.SnapPath != "" || !targetExists,
	}
	saved, err := AppendChangeLog(dataDir, newRec)
	if err != nil {
		return newRec, nil
	}
	return saved, nil
}

func rollbackMultiFiles(snapDir, dataDir string, rec ChangeRecord, maxKeep int) (ChangeRecord, error) {
	type preparedFile struct {
		entry     RollbackFileEntry
		snapBytes []byte
		curExists bool
		preSnap   RollbackFileEntry
	}

	// 阶段 1：先完整校验并读取所有待恢复快照，且对所有现有普通文件强制备份
	prepared := make([]preparedFile, 0, len(rec.Files))
	for _, f := range rec.Files {
		if strings.TrimSpace(f.TargetPath) == "" {
			return ChangeRecord{}, fmt.Errorf("多文件回退记录包含空目标路径")
		}
		var err error
		f, err = resolveRollbackEntry(f)
		if err != nil {
			return ChangeRecord{}, err
		}
		pf := preparedFile{entry: f}
		if f.Kind != "" && f.Kind != "file" {
			if _, ok := getRollbackHandler(f.Kind); !ok {
				return ChangeRecord{}, fmt.Errorf("缺少 %s 类型的回退处理器", f.Kind)
			}
			if f.ExistedBefore {
				if _, err := os.Stat(f.SnapshotPath); err != nil {
					return ChangeRecord{}, fmt.Errorf("读取 %s 历史快照失败: %w", f.Kind, err)
				}
			}
			prepared = append(prepared, pf)
			continue
		}
		if f.ExistedBefore {
			raw, err := os.ReadFile(f.SnapshotPath)
			if err != nil {
				return ChangeRecord{}, fmt.Errorf("读取历史快照 %s 失败: %w", filepath.Base(f.SnapshotPath), err)
			}
			pf.snapBytes = raw
		}
		if _, err := os.Stat(f.TargetPath); err == nil {
			pf.curExists = true
			sm, serr := CreateSnapshot(snapDir, rec.AgentID, f.TargetPath, maxKeep)
			if serr != nil || strings.TrimSpace(sm.SnapPath) == "" {
				if serr == nil {
					serr = fmt.Errorf("未生成有效快照")
				}
				return ChangeRecord{}, fmt.Errorf("回退前备份 %s 失败（已中止操作）: %w", filepath.Base(f.TargetPath), serr)
			}
			pf.preSnap = RollbackFileEntry{
				TargetPath:    f.TargetPath,
				SnapshotPath:  sm.SnapPath,
				ExistedBefore: true,
			}
		} else if errors.Is(err, os.ErrNotExist) {
			pf.preSnap = RollbackFileEntry{
				TargetPath:    f.TargetPath,
				ExistedBefore: false,
			}
		} else {
			return ChangeRecord{}, fmt.Errorf("检查当前配置失败（已中止回退）: %w", err)
		}
		prepared = append(prepared, pf)
	}

	// 阶段 2：按顺序恢复每个目标；若中途失败则立即撤销前面已恢复项
	undoEntries := make([]RollbackFileEntry, 0, len(prepared))
	undoApplied := func() {
		for i := len(undoEntries) - 1; i >= 0; i-- {
			u := undoEntries[i]
			if u.Kind != "" && u.Kind != "file" {
				if fn, ok := getRollbackHandler(u.Kind); ok {
					_, _ = fn(snapDir, rec.AgentID, u, maxKeep)
				}
				continue
			}
			if u.ExistedBefore && u.SnapshotPath != "" {
				if b, err := os.ReadFile(u.SnapshotPath); err == nil {
					_ = AtomicWriteFile(u.TargetPath, b, 0o600)
				}
			} else if !u.ExistedBefore {
				_ = os.Remove(u.TargetPath)
			}
		}
	}

	for _, pf := range prepared {
		if pf.entry.Kind != "" && pf.entry.Kind != "file" {
			fn, _ := getRollbackHandler(pf.entry.Kind)
			preEntry, err := fn(snapDir, rec.AgentID, pf.entry, maxKeep)
			if err != nil {
				undoApplied()
				return ChangeRecord{}, fmt.Errorf("回退 %s 失败（已还原先前项）: %w", filepath.Base(pf.entry.TargetPath), err)
			}
			undoEntries = append(undoEntries, preEntry)
			continue
		}
		if pf.entry.ExistedBefore {
			if err := AtomicWriteFile(pf.entry.TargetPath, pf.snapBytes, 0o600); err != nil {
				undoApplied()
				return ChangeRecord{}, fmt.Errorf("恢复 %s 失败（已还原先前项）: %w", filepath.Base(pf.entry.TargetPath), err)
			}
		} else {
			if err := os.Remove(pf.entry.TargetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				undoApplied()
				return ChangeRecord{}, fmt.Errorf("移除新增文件 %s 失败（已还原先前项）: %w", filepath.Base(pf.entry.TargetPath), err)
			}
		}
		undoEntries = append(undoEntries, pf.preSnap)
	}

	primaryTarget := rec.TargetPath
	if primaryTarget == "" && len(undoEntries) > 0 {
		primaryTarget = undoEntries[0].TargetPath
	}
	primarySnap := ""
	for _, u := range undoEntries {
		if u.ExistedBefore && u.SnapshotPath != "" && (u.Kind == "" || u.Kind == "file") {
			primaryTarget = u.TargetPath
			primarySnap = u.SnapshotPath
			break
		}
	}
	newRec := ChangeRecord{
		Timestamp:    time.Now().UTC(),
		Category:     "rollback",
		Action:       "一键回退",
		ActionCode:   "rollback",
		AgentID:      rec.AgentID,
		AgentName:    rec.AgentName,
		EnvID:        rec.EnvID,
		EnvLabel:     rec.EnvLabel,
		TargetPath:   primaryTarget,
		SnapshotPath: primarySnap,
		Files:        undoEntries,
		Summary:      fmt.Sprintf("完整回退 %s（共恢复 %d 项）", rec.Action, len(prepared)),
		CanRollback:  canRecordRollback(ChangeRecord{Files: undoEntries}),
	}
	saved, err := AppendChangeLog(dataDir, newRec)
	if err != nil {
		return newRec, nil
	}
	return saved, nil
}

// LatestSnapshotPath 查找某目标文件最近一次自动留存的常规时间戳快照路径（排除 baseline，供每次变更精确回退上一步）
func LatestSnapshotPath(snapDir, agentID, targetPath string) string {
	snaps, err := ListSnapshots(snapDir, agentID, targetPath)
	if err != nil || len(snaps) == 0 {
		return ""
	}
	for _, s := range snaps {
		if !s.IsBaseline {
			return s.SnapPath
		}
	}
	return snaps[0].SnapPath
}

// RestoreBaseline 将目标配置文件一键恢复到首次被 AgentDeck 修改前的「初始默认备份」
func RestoreBaseline(snapDir, dataDir, agentID, agentName, envID, envLabel, targetPath string, maxKeep int) (ChangeRecord, error) {
	base, ok := GetBaselineSnapshot(snapDir, agentID, targetPath)
	if !ok {
		return ChangeRecord{}, fmt.Errorf("尚未找到 %s 的初始默认备份", filepath.Base(targetPath))
	}
	return RollbackChange(snapDir, dataDir, ChangeRecord{
		Action:       "初始默认配置",
		ActionCode:   "baseline_capture",
		AgentID:      agentID,
		AgentName:    agentName,
		EnvID:        envID,
		EnvLabel:     envLabel,
		TargetPath:   targetPath,
		SnapshotPath: base.SnapPath,
	}, maxKeep)
}

// BuildCompactDiff 生成易读的精简前后差异文本与增删行数统计
func BuildCompactDiff(before, after string, maxLines int) (preview string, added, removed int) {
	if maxLines <= 0 {
		maxLines = maxDiffLines
	}
	return buildTextDiff(before, after, maxLines)
}

// BuildFullDiff 保留全部变化行；上下文折叠规则与摘要一致，但不设输出行数上限。
func BuildFullDiff(before, after string) (text string, added, removed int) {
	return buildTextDiff(before, after, 0)
}

func buildTextDiff(before, after string, maxLines int) (preview string, added, removed int) {
	oldLines := splitNormLines(before)
	newLines := splitNormLines(after)
	if len(oldLines) == len(newLines) {
		same := true
		for i := range oldLines {
			if oldLines[i] != newLines[i] {
				same = false
				break
			}
		}
		if same {
			return "（内容未发生文本差异）", 0, 0
		}
	}

	// 裁剪共同前后缀以降低大文件 LCS 开销
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	midOld := oldLines[prefix:oldEnd]
	midNew := newLines[prefix:newEnd]

	type diffOp struct {
		kind byte // ' ', '-', '+'
		text string
	}
	var ops []diffOp

	if prefix > 0 {
		ops = append(ops, diffOp{' ', oldLines[prefix-1]})
	}

	// 使用有界 O(ND) Myers 差异算法，在数千行文件中修改少量行时仍能精准计算最小差异（避免退化为整块 +N -N）；
	// 仅当真实编辑距离超过 maxMyersD 时才退回整块替换，防止极端大改写消耗过多内存。
	if myersOps, ok := myersLineDiff(midOld, midNew, 800); ok {
		for _, op := range myersOps {
			ops = append(ops, diffOp{kind: op.kind, text: op.text})
			if op.kind == '+' {
				added++
			} else if op.kind == '-' {
				removed++
			}
		}
	} else {
		for _, l := range midOld {
			ops = append(ops, diffOp{'-', l})
			removed++
		}
		for _, l := range midNew {
			ops = append(ops, diffOp{'+', l})
			added++
		}
	}

	if oldEnd < len(oldLines) {
		ops = append(ops, diffOp{' ', oldLines[oldEnd]})
	}

	// 只保留变化行及其相邻 1 行上下文
	keep := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind != ' ' {
			keep[i] = true
			if i > 0 {
				keep[i-1] = true
			}
			if i+1 < len(ops) {
				keep[i+1] = true
			}
		}
	}

	var out []string
	lastKept := -1
	for i, op := range ops {
		if !keep[i] {
			continue
		}
		if lastKept >= 0 && i > lastKept+1 {
			out = append(out, "  ...")
		}
		lastKept = i
		out = append(out, fmt.Sprintf("%c %s", op.kind, op.text))
		if maxLines > 0 && len(out) >= maxLines {
			out = append(out, fmt.Sprintf("  ...（其余差异已省略，共 +%d -%d 行）", added, removed))
			break
		}
	}
	return strings.Join(out, "\n"), added, removed
}

type compactDiffOp struct {
	kind byte // ' ', '-', '+'
	text string
}

// myersLineDiff 运行有界 O(ND) Myers 最小编辑脚本算法；当真实差异步数超过 maxD 时返回 false。
func myersLineDiff(a, b []string, maxD int) ([]compactDiffOp, bool) {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil, true
	}
	if n == 0 {
		ops := make([]compactDiffOp, m)
		for i, l := range b {
			ops[i] = compactDiffOp{kind: '+', text: l}
		}
		return ops, true
	}
	if m == 0 {
		ops := make([]compactDiffOp, n)
		for i, l := range a {
			ops[i] = compactDiffOp{kind: '-', text: l}
		}
		return ops, true
	}
	if maxD <= 0 {
		maxD = 800
	}
	if n+m < maxD {
		maxD = n + m
	}

	offset := maxD
	v := make([]int, 2*maxD+1)
	for i := range v {
		v[i] = -1
	}

	// d == 0: 仅沿主对角线前进
	x0, y0 := 0, 0
	for x0 < n && y0 < m && a[x0] == b[y0] {
		x0++
		y0++
	}
	v[offset] = x0
	if x0 == n && y0 == m {
		ops := make([]compactDiffOp, n)
		for i, l := range a {
			ops[i] = compactDiffOp{kind: ' ', text: l}
		}
		return ops, true
	}

	choosePrev := func(prev []int, d, k int) (prevK int, x int, ok bool) {
		downX := -1
		if k < d {
			if px := prev[k+1+d]; px >= 0 && px <= n && px-k >= 0 && px-k <= m {
				downX = px
			}
		}
		rightX := -1
		if k > -d {
			if px := prev[k-1+d]; px >= 0 && px+1 <= n && (px+1)-k >= 0 && (px+1)-k <= m {
				rightX = px + 1
			}
		}
		if downX < 0 && rightX < 0 {
			return 0, -1, false
		}
		if rightX < 0 || (downX >= 0 && downX >= rightX) {
			return k + 1, downX, true
		}
		return k - 1, rightX, true
	}

	trace := make([][]int, 0, 32)
	foundD := -1
	for d := 1; d <= maxD; d++ {
		snap := make([]int, 2*d+1)
		copy(snap, v[offset-d:offset+d+1])
		trace = append(trace, snap)

		for k := -d; k <= d; k += 2 {
			_, x, ok := choosePrev(snap, d, k)
			if !ok {
				v[offset+k] = -1
				continue
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x == n && y == m {
				foundD = d
				break
			}
		}
		if foundD >= 0 {
			break
		}
	}
	if foundD < 0 {
		return nil, false
	}

	rev := make([]compactDiffOp, 0, n+m)
	x, y := n, m
	for d := foundD; d >= 1; d-- {
		snap := trace[d-1]
		k := x - y
		prevK, startX, ok := choosePrev(snap, d, k)
		if !ok {
			return nil, false
		}
		prevX := snap[prevK+d]
		prevY := prevX - prevK
		startY := startX - k
		for x > startX && y > startY {
			x--
			y--
			rev = append(rev, compactDiffOp{kind: ' ', text: a[x]})
		}
		if prevK == k+1 {
			y--
			rev = append(rev, compactDiffOp{kind: '+', text: b[y]})
		} else {
			x--
			rev = append(rev, compactDiffOp{kind: '-', text: a[x]})
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, compactDiffOp{kind: ' ', text: a[x]})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, true
}

func splitNormLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func trimChangeLogLocked(path string, maxKeep int) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) <= maxKeep {
		return nil
	}
	kept := strings.Join(lines[len(lines)-maxKeep:], "\n") + "\n"
	return os.WriteFile(path, []byte(kept), 0o600)
}

var (
	localizedActionCodeOnce sync.Once
	localizedActionCodeMap  map[string]string
)

// initLocalizedActionCodeMap 聚合全部 16 种语种的历史动作文案到规范动作码的反向索引，
// 保证 v2 旧库升级后任意语言下写入的历史标题（如 Remote Rule Save / Remote-Regel-Speicherung）都能准确还原为规范 ActionCode。
func initLocalizedActionCodeMap() {
	localizedActionCodeMap = make(map[string]string, 512)
	// 先注册语义更具体的动作，避免同分类内宽泛文案抢占精确动作码
	entries := []struct {
		key  string
		code string
	}{
		{"t_history_action_remote_rule_save", "remote_rule_save"},
		{"t_history_action_rule_sync_all", "rule_sync_all"},
		{"t_history_action_mcp_sync_all", "mcp_sync_all"},
		{"t_history_action_restore_baseline", "restore_baseline"},
		{"t_common_changelog_restore_baseline_action", "restore_baseline"},
		{"t_history_action_baseline_capture", "baseline_capture"},
		{"t_history_action_snapshot_rollback", "snapshot_rollback"},
		{"t_agents_changelog_snapshot_rollback", "snapshot_rollback"},
		{"t_history_action_snapshot_history", "snapshot_history"},
		{"t_agents_changelog_history_snapshot", "snapshot_history"},
		{"t_history_action_sftp_save", "sftp_save"},
		{"t_ssh_changelog_sftp_save_action", "sftp_save"},
		{"t_history_action_env_path_append", "env_path_append"},
		{"t_history_action_wintweak_revert", "wintweak_revert"},
		{"t_wintweak_changelog_action_revert", "wintweak_revert"},
		{"t_history_action_wintweak_apply", "wintweak_apply"},
		{"t_wintweak_changelog_action_apply", "wintweak_apply"},
		{"t_history_action_gateway_switch", "gateway_switch"},
		{"t_agents_changelog_gateway_switch", "gateway_switch"},
		{"t_demo_changelog_c1_action", "gateway_switch"},
		{"t_history_action_oauth_switch", "oauth_switch"},
		{"t_accounts_changelog_switch_action", "oauth_switch"},
		{"t_err_account_changelog_action", "oauth_switch"},
		{"t_history_action_mcp_sync", "mcp_sync"},
		{"t_history_action_rule_save", "rule_save"},
		{"t_demo_changelog_c4_action", "rule_save"},
		{"t_history_action_raw_edit", "raw_edit"},
		{"t_common_changelog_raw_edit", "raw_edit"},
		{"t_demo_changelog_c3_action", "raw_edit"},
		{"t_history_action_visual_save", "visual_save"},
		{"t_common_changelog_visual_save", "visual_save"},
		{"t_demo_changelog_c2_action", "visual_save"},
		{"t_profiles_changelog_switch_action", "visual_save"},
		{"t_history_action_rollback", "rollback"},
		{"t_common_changelog_rollback_action", "rollback"},
	}
	for _, e := range entries {
		for _, loc := range i18n.SupportedLocales {
			b := i18n.BundleFor(loc.Tag)
			if v, ok := b.Raw(e.key); ok {
				norm := strings.ToLower(strings.TrimSpace(v))
				if norm != "" {
					if _, exists := localizedActionCodeMap[norm]; !exists {
						localizedActionCodeMap[norm] = e.code
					}
				}
			}
		}
	}
}

// NormalizeActionCode 将存量多语言 Action 或分类映射为语言无关的规范动作码，保障多语言切换与 v2 旧库升级时历史记录可实时本地化
func NormalizeActionCode(action, category string) string {
	trimmed := strings.TrimSpace(action)
	switch trimmed {
	case "可视化保存", "visual_save":
		return "visual_save"
	case "源码修改", "raw_edit":
		return "raw_edit"
	case "MCP 同步", "mcp_sync":
		return "mcp_sync"
	case "MCP 全量同步", "mcp_sync_all":
		return "mcp_sync_all"
	case "规则保存", "rule_save":
		return "rule_save"
	case "远端规则保存", "remote_rule_save":
		return "remote_rule_save"
	case "规则批量同步", "rule_sync_all":
		return "rule_sync_all"
	case "网关路由切换", "网关切换", "gateway_switch":
		return "gateway_switch"
	case "切换 OAuth 账号", "oauth_switch":
		return "oauth_switch"
	case "一键回退", "rollback":
		return "rollback"
	case "快照回退", "snapshot_rollback":
		return "snapshot_rollback"
	case "恢复初始默认", "restore_baseline":
		return "restore_baseline"
	case "初始默认配置", "baseline_capture":
		return "baseline_capture"
	case "历史快照", "snapshot_history":
		return "snapshot_history"
	case "追加用户 PATH", "env_path_append":
		return "env_path_append"
	case "SFTP 远程保存", "SFTP Remote Save", "SFTP Save", "sftp_save":
		return "sftp_save"
	case "Win11 系统调优", "Windows 系统优化", "Windows Optimize", "wintweak_apply":
		return "wintweak_apply"
	case "回退 Win11 调优", "回退 Windows 优化", "Revert Windows Optimize", "wintweak_revert":
		return "wintweak_revert"
	}
	if trimmed != "" {
		localizedActionCodeOnce.Do(initLocalizedActionCodeMap)
		if code, ok := localizedActionCodeMap[strings.ToLower(trimmed)]; ok {
			return code
		}
	}
	switch strings.TrimSpace(category) {
	case "config":
		return "visual_save"
	case "raw":
		return "raw_edit"
	case "mcp":
		return "mcp_sync"
	case "rule":
		return "rule_save"
	case "remote":
		return "sftp_save"
	case "gateway":
		return "gateway_switch"
	case "account":
		return "oauth_switch"
	case "rollback":
		return "rollback"
	}
	return ""
}
