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

const (
	ChangeAfterStateSnapshot = "snapshot"
	ChangeAfterStateAbsent   = "absent"
	ChangeAfterStateMissing  = "missing"
)

// RollbackFileEntry 描述多文件变更（如多文件 OAuth 切号、SQLite 同步）中单个目标与备份快照的精确映射
type RollbackFileEntry struct {
	Notice            string `json:"notice,omitempty"`
	TargetPath        string `json:"targetPath"`
	SnapshotPath      string `json:"snapshotPath,omitempty"`
	ExistedBefore     bool   `json:"existedBefore"`
	Kind              string `json:"kind,omitempty"`              // ""|"file" | "kiro_cli_sqlite"
	AfterSnapshotPath string `json:"afterSnapshotPath,omitempty"` // 紧邻后继记录被删除时承接的变更后快照路径
	AfterState        string `json:"afterState,omitempty"`        // "" | "snapshot" | "absent" | "missing"
}

// RollbackKindHandler 允许业务域注册非普通文件（如 SQLite 表状态）的精确回退处理器
type RollbackKindHandler func(snapDir, agentID string, entry RollbackFileEntry, maxKeep int) (preRollback RollbackFileEntry, err error)

var (
	rollbackHandlersMu    sync.RWMutex
	rollbackHandlers      = map[string]RollbackKindHandler{}
	rollbackSnapshotKinds = map[string]string{}
	rollbackTargetKinds   = map[[2]string]string{}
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

// RegisterRollbackTarget 为使用通用扩展名的虚拟目标注册恢复类型，兼容早期未记录 Kind 的快照。
func RegisterRollbackTarget(agentID, target, kind string) {
	rollbackHandlersMu.Lock()
	defer rollbackHandlersMu.Unlock()
	rollbackTargetKinds[[2]string{agentID, target}] = kind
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
func resolveRollbackEntry(agentID string, entry RollbackFileEntry) (RollbackFileEntry, error) {
	rollbackHandlersMu.RLock()
	targetKind := rollbackTargetKinds[[2]string{agentID, entry.TargetPath}]
	rollbackHandlersMu.RUnlock()
	if targetKind != "" {
		if entry.Kind != "" && entry.Kind != "file" && entry.Kind != targetKind {
			return entry, fmt.Errorf("目标类型 %s 与回退类型 %s 不匹配", targetKind, entry.Kind)
		}
		entry.Kind = targetKind
	}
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
	DeleteChangeRecords(ids []string) (int, error)
	ClearChangeRecords() (int, error)
}

type changeLogAtomicMutator interface {
	DeleteAndUpdateChangeRecords(deleteIDs []string, updates []ChangeRecord) (int, error)
	ClearChangeRecordsSnapshot() ([]ChangeRecord, error)
}

var (
	changeLogMu       sync.Mutex
	changeLogDeleteMu sync.Mutex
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

func normalizeChangeRecordIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// DeleteChangeLogs 按 ID 批量删除持久化变更记录（仅删除更新记录条目，绝不修改目标配置文件或本地快照/baseline；
// 删除中间或后继记录时自动将变更后版本状态承接给紧邻前驱记录，确保剩余记录完整 Diff 不跳变）
func DeleteChangeLogs(dataDir string, ids []string) (int, error) {
	cleanIDs := normalizeChangeRecordIDs(ids)
	if len(cleanIDs) == 0 {
		return 0, nil
	}
	n, _, _, _, err := deleteChangeLogsCore(dataDir, cleanIDs)
	return n, err
}

// ClearChangeLogs 清空全部持久化变更记录（仅清理更新记录条目，绝不修改目标配置文件或本地快照/baseline）
func ClearChangeLogs(dataDir string) (int, error) {
	deletedRecs, err := clearChangeLogsCore(dataDir)
	if err != nil {
		return 0, err
	}
	return len(deletedRecs), nil
}

// ChangeLogDeleteOptions 配置删除更新记录时的附加清理选项。
type ChangeLogDeleteOptions struct {
	SnapDir               string
	DeleteOrphanSnapshots bool
}

// ChangeLogDeleteResult 描述一次更新记录删除操作的精确结果。
type ChangeLogDeleteResult struct {
	RecordsDeleted     int
	DeletedIDs         []string
	UpdatedRecords     []ChangeRecord
	SnapshotsDeleted   int
	SnapshotBytesFreed int64
}

// OrphanSnapshotPreview 描述待删除记录关联的无引用非 baseline 孤立快照统计。
type OrphanSnapshotPreview struct {
	Count      int
	TotalBytes int64
}

func listChangeLogsRaw(dataDir string, limit int) ([]ChangeRecord, error) {
	if backend := getChangeLogBackend(dataDir); backend != nil {
		return backend.ListChangeRecords(limit)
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
		all = append(all, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

func normSnapPathKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(trimmed))
}

func canonicalPathKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return strings.ToLower(cleaned)
	}
	abs = filepath.Clean(abs)
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		return strings.ToLower(filepath.Clean(eval))
	}
	if parentEval, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return strings.ToLower(filepath.Clean(filepath.Join(parentEval, filepath.Base(abs))))
	}
	return strings.ToLower(abs)
}

func addCanonicalPathKeys(dst map[string]struct{}, rawPaths map[string]struct{}, p string) {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return
	}
	cleaned := filepath.Clean(trimmed)
	dst[strings.ToLower(cleaned)] = struct{}{}
	if rawPaths != nil {
		rawPaths[cleaned] = struct{}{}
	}
	if abs, err := filepath.Abs(cleaned); err == nil {
		abs = filepath.Clean(abs)
		dst[strings.ToLower(abs)] = struct{}{}
		if eval, err := filepath.EvalSymlinks(abs); err == nil {
			dst[strings.ToLower(filepath.Clean(eval))] = struct{}{}
		}
		if parentEval, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
			dst[strings.ToLower(filepath.Clean(filepath.Join(parentEval, filepath.Base(abs))))] = struct{}{}
		}
	}
}

func isRegularFilePath(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	fi, err := os.Stat(trimmed)
	return err == nil && !fi.IsDir()
}

func resolveCanonicalDir(dir string) (string, bool) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", false
	}
	abs, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", false
	}
	fi, err := os.Stat(abs)
	if err != nil || !fi.IsDir() {
		return "", false
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(eval), true
	}
	return abs, true
}

func pathStrictlyWithinDir(rootDir, childDir string) bool {
	rel, err := filepath.Rel(rootDir, childDir)
	if err != nil {
		return false
	}
	if rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

type orphanSnapCandidate struct {
	path string
	size int64
}

func collectRecordSnapshotPaths(rec ChangeRecord, out map[string]string) {
	add := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return
		}
		cleaned := filepath.Clean(trimmed)
		k := strings.ToLower(cleaned)
		if _, exists := out[k]; !exists {
			out[k] = cleaned
		}
	}
	add(rec.SnapshotPath)
	for _, f := range rec.Files {
		add(f.SnapshotPath)
		add(f.AfterSnapshotPath)
	}
}

func collectRecordTargetPaths(rec ChangeRecord, keys map[string]struct{}, rawPaths map[string]struct{}) {
	addCanonicalPathKeys(keys, rawPaths, rec.TargetPath)
	for _, f := range rec.Files {
		addCanonicalPathKeys(keys, rawPaths, f.TargetPath)
	}
}

func collectRecordReferencedSnapshots(rec ChangeRecord, keys map[string]struct{}, rawPaths map[string]struct{}) {
	addCanonicalPathKeys(keys, rawPaths, rec.SnapshotPath)
	for _, f := range rec.Files {
		addCanonicalPathKeys(keys, rawPaths, f.SnapshotPath)
		addCanonicalPathKeys(keys, rawPaths, f.AfterSnapshotPath)
	}
}

func findSafeOrphanSnapshots(deletedRecords, remainingRecords []ChangeRecord, snapDir string) []orphanSnapCandidate {
	if len(deletedRecords) == 0 {
		return nil
	}
	snapRoot, ok := resolveCanonicalDir(snapDir)
	if !ok {
		return nil
	}

	candidates := make(map[string]string)
	protectedTargets := make(map[string]struct{})
	referenced := make(map[string]struct{})
	protectedRawPaths := make(map[string]struct{})

	for _, rec := range deletedRecords {
		collectRecordSnapshotPaths(rec, candidates)
		collectRecordTargetPaths(rec, protectedTargets, protectedRawPaths)
	}
	if len(candidates) == 0 {
		return nil
	}
	for _, rec := range remainingRecords {
		collectRecordTargetPaths(rec, protectedTargets, protectedRawPaths)
		collectRecordReferencedSnapshots(rec, referenced, protectedRawPaths)
	}

	// 额外收集仍被引用或受保护文件的 FileInfo，用 os.SameFile 兜底防硬链接/盘符映射/8.3短路径别名碰撞
	protectedInfos := make([]os.FileInfo, 0, len(protectedRawPaths))
	for raw := range protectedRawPaths {
		if fi, err := os.Stat(raw); err == nil && !fi.IsDir() {
			protectedInfos = append(protectedInfos, fi)
		}
	}

	seenCanon := make(map[string]struct{}, len(candidates))
	out := make([]orphanSnapCandidate, 0, len(candidates))
	for normKey, origPath := range candidates {
		if _, stillUsed := referenced[normKey]; stillUsed {
			continue
		}
		if _, isTarget := protectedTargets[normKey]; isTarget {
			continue
		}
		base := filepath.Base(origPath)
		if isBaselineFileName(base) {
			continue
		}
		absPath, err := filepath.Abs(origPath)
		if err != nil {
			continue
		}
		absPath = filepath.Clean(absPath)
		absKey := strings.ToLower(absPath)
		if _, stillUsed := referenced[absKey]; stillUsed {
			continue
		}
		if _, isTarget := protectedTargets[absKey]; isTarget {
			continue
		}
		fi, err := os.Lstat(absPath)
		if err != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		parentEval, err := filepath.EvalSymlinks(filepath.Dir(absPath))
		if err != nil {
			continue
		}
		parentEval = filepath.Clean(parentEval)
		if !pathStrictlyWithinDir(snapRoot, parentEval) {
			continue
		}
		canonPath := filepath.Clean(filepath.Join(parentEval, base))
		if isBaselineFileName(filepath.Base(canonPath)) {
			continue
		}
		canonKey := strings.ToLower(canonPath)
		if _, dup := seenCanon[canonKey]; dup {
			continue
		}
		if _, stillUsed := referenced[canonKey]; stillUsed {
			continue
		}
		if _, isTarget := protectedTargets[canonKey]; isTarget {
			continue
		}
		sameAsProtected := false
		for _, pfi := range protectedInfos {
			if os.SameFile(fi, pfi) {
				sameAsProtected = true
				break
			}
		}
		if sameAsProtected {
			continue
		}
		seenCanon[canonKey] = struct{}{}
		out = append(out, orphanSnapCandidate{path: canonPath, size: fi.Size()})
	}
	return out
}

func extractAfterStateFromSuccessor(nextRec ChangeRecord, targetKey string) (afterState string, afterSnap string) {
	for _, f := range nextRec.Files {
		if canonicalPathKey(f.TargetPath) != targetKey {
			continue
		}
		if kind := strings.TrimSpace(f.Kind); kind != "" && kind != "file" {
			return ChangeAfterStateMissing, ""
		}
		if !f.ExistedBefore {
			return ChangeAfterStateAbsent, ""
		}
		if strings.TrimSpace(f.SnapshotPath) != "" && isRegularFilePath(f.SnapshotPath) {
			return ChangeAfterStateSnapshot, f.SnapshotPath
		}
		return ChangeAfterStateMissing, ""
	}
	if canonicalPathKey(nextRec.TargetPath) == targetKey {
		if strings.TrimSpace(nextRec.SnapshotPath) != "" && isRegularFilePath(nextRec.SnapshotPath) {
			return ChangeAfterStateSnapshot, nextRec.SnapshotPath
		}
		return ChangeAfterStateMissing, ""
	}
	return ChangeAfterStateMissing, ""
}

func cloneChangeRecord(rec ChangeRecord) ChangeRecord {
	cp := rec
	if len(rec.Files) > 0 {
		cp.Files = make([]RollbackFileEntry, len(rec.Files))
		copy(cp.Files, rec.Files)
	}
	return cp
}

// planChangeLogDeletion 计算待删除记录、剩余记录，以及需要承接“紧邻后继前状态”的前驱记录。
// 当连续变更 A -> B -> C 中删除 B 时，将 B 的变更前快照（即 A 的精确变更后版本）封存到 A.Files[].AfterSnapshotPath/AfterState，
// 防止 A 的完整 Diff 错误跳过 B 混入 C/当前文件修改，并确保孤立快照清理不会误删 A 仍需引用的快照。
func planChangeLogDeletion(allNewestFirst []ChangeRecord, dropSet map[string]struct{}) (deletedRecs, remainingRecs, updatedPredecessors []ChangeRecord) {
	if len(allNewestFirst) == 0 || len(dropSet) == 0 {
		return nil, allNewestFirst, nil
	}
	working := make([]ChangeRecord, len(allNewestFirst))
	for i, r := range allNewestFirst {
		working[i] = cloneChangeRecord(r)
	}

	// 按目标路径建立时间升序（旧 -> 新）的时间线索引
	timelines := make(map[string][]int)
	for i := len(working) - 1; i >= 0; i-- {
		rec := working[i]
		seenTarget := make(map[string]struct{})
		addTarget := func(p string) {
			k := canonicalPathKey(p)
			if k == "" {
				return
			}
			if _, dup := seenTarget[k]; dup {
				return
			}
			seenTarget[k] = struct{}{}
			timelines[k] = append(timelines[k], i)
		}
		for _, f := range rec.Files {
			addTarget(f.TargetPath)
		}
		addTarget(rec.TargetPath)
	}

	modified := make([]bool, len(working))
	for targetKey, indices := range timelines {
		for k := 0; k < len(indices)-1; k++ {
			predIdx := indices[k]
			nextIdx := indices[k+1]
			if _, predDropped := dropSet[working[predIdx].ID]; predDropped {
				continue
			}
			if _, nextDropped := dropSet[working[nextIdx].ID]; !nextDropped {
				continue
			}

			afterState, afterSnap := extractAfterStateFromSuccessor(working[nextIdx], targetKey)
			pred := &working[predIdx]

			if len(pred.Files) > 0 {
				for fi := range pred.Files {
					f := &pred.Files[fi]
					if canonicalPathKey(f.TargetPath) != targetKey {
						continue
					}
					if kind := strings.TrimSpace(f.Kind); kind != "" && kind != "file" {
						continue
					}
					if strings.TrimSpace(f.AfterState) != "" {
						continue
					}
					// 仅当前驱记录自身具备可用变更前状态时才持有后继快照，避免为已失效前驱永久锁死快照文件
					beforeUsable := !f.ExistedBefore || (strings.TrimSpace(f.SnapshotPath) != "" && isRegularFilePath(f.SnapshotPath))
					if beforeUsable {
						f.AfterState = afterState
						f.AfterSnapshotPath = afterSnap
					} else {
						f.AfterState = ChangeAfterStateMissing
						f.AfterSnapshotPath = ""
					}
					modified[predIdx] = true
				}
			} else if canonicalPathKey(pred.TargetPath) == targetKey && strings.TrimSpace(pred.SnapshotPath) != "" {
				entry := RollbackFileEntry{
					TargetPath:    pred.TargetPath,
					SnapshotPath:  pred.SnapshotPath,
					ExistedBefore: true,
				}
				if isRegularFilePath(pred.SnapshotPath) {
					entry.AfterState = afterState
					entry.AfterSnapshotPath = afterSnap
				} else {
					entry.AfterState = ChangeAfterStateMissing
				}
				pred.Files = []RollbackFileEntry{entry}
				modified[predIdx] = true
			}
		}
	}

	for i, r := range working {
		if _, drop := dropSet[r.ID]; drop {
			deletedRecs = append(deletedRecs, r)
			continue
		}
		if modified[i] {
			r.CanRollback = canRecordRollback(r)
			updatedPredecessors = append(updatedPredecessors, r)
		}
		remainingRecs = append(remainingRecs, r)
	}
	return deletedRecs, remainingRecs, updatedPredecessors
}

func deleteChangeLogsCore(dataDir string, cleanIDs []string) (int, []ChangeRecord, []ChangeRecord, []string, error) {
	changeLogDeleteMu.Lock()
	defer changeLogDeleteMu.Unlock()

	allBefore, err := listChangeLogsRaw(dataDir, 0)
	if err != nil {
		return 0, nil, nil, nil, err
	}
	if len(allBefore) == 0 {
		return 0, nil, nil, nil, nil
	}

	dropSet := make(map[string]struct{}, len(cleanIDs))
	for _, id := range cleanIDs {
		dropSet[id] = struct{}{}
	}
	deletedRecs, _, updatedPredecessors := planChangeLogDeletion(allBefore, dropSet)
	if len(deletedRecs) == 0 {
		return 0, nil, nil, nil, nil
	}
	actualDeletedIDs := make([]string, len(deletedRecs))
	for i, r := range deletedRecs {
		actualDeletedIDs[i] = r.ID
	}

	if backend := getChangeLogBackend(dataDir); backend != nil {
		if atomicBackend, ok := backend.(changeLogAtomicMutator); ok {
			n, err := atomicBackend.DeleteAndUpdateChangeRecords(actualDeletedIDs, updatedPredecessors)
			if err != nil {
				return 0, nil, nil, nil, err
			}
			return n, deletedRecs, updatedPredecessors, actualDeletedIDs, nil
		}
		for _, upd := range updatedPredecessors {
			if err := backend.InsertChangeRecord(upd, 0); err != nil {
				return 0, nil, nil, nil, err
			}
		}
		n, err := backend.DeleteChangeRecords(actualDeletedIDs)
		if err != nil {
			return 0, nil, nil, nil, err
		}
		return n, deletedRecs, updatedPredecessors, actualDeletedIDs, nil
	}

	path, err := ChangeLogPath(dataDir)
	if err != nil {
		return 0, nil, nil, nil, err
	}
	changeLogMu.Lock()
	defer changeLogMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil, nil, nil, nil
		}
		return 0, nil, nil, nil, err
	}

	updatedByID := make(map[string]ChangeRecord, len(updatedPredecessors))
	for _, upd := range updatedPredecessors {
		updatedByID[upd.ID] = upd
	}
	var kept []string
	deleted := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var rec ChangeRecord
		if err := json.Unmarshal([]byte(raw), &rec); err == nil {
			if _, drop := dropSet[rec.ID]; drop {
				deleted++
				continue
			}
			if upd, changed := updatedByID[rec.ID]; changed {
				rec.Files = upd.Files
				rec.CanRollback = upd.CanRollback
				if line, merr := json.Marshal(rec); merr == nil {
					kept = append(kept, string(line))
					continue
				}
			}
		}
		kept = append(kept, raw)
	}
	scanErr := scanner.Err()
	_ = f.Close()
	if scanErr != nil {
		return 0, nil, nil, nil, scanErr
	}
	if deleted == 0 {
		return 0, nil, nil, nil, nil
	}
	var payload []byte
	if len(kept) > 0 {
		payload = []byte(strings.Join(kept, "\n") + "\n")
	}
	if err := writeTempAndReplace(path, payload, 0o600); err != nil {
		return 0, nil, nil, nil, err
	}
	return deleted, deletedRecs, updatedPredecessors, actualDeletedIDs, nil
}

func clearChangeLogsCore(dataDir string) ([]ChangeRecord, error) {
	changeLogDeleteMu.Lock()
	defer changeLogDeleteMu.Unlock()

	if backend := getChangeLogBackend(dataDir); backend != nil {
		if atomicBackend, ok := backend.(changeLogAtomicMutator); ok {
			return atomicBackend.ClearChangeRecordsSnapshot()
		}
		allBefore, _ := backend.ListChangeRecords(0)
		n, err := backend.ClearChangeRecords()
		if err != nil {
			return nil, err
		}
		if n == 0 && len(allBefore) == 0 {
			return nil, nil
		}
		return allBefore, nil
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
	var all []ChangeRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var rec ChangeRecord
		if err := json.Unmarshal([]byte(raw), &rec); err == nil {
			all = append(all, rec)
		}
	}
	scanErr := scanner.Err()
	_ = f.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all, nil
}

func removeSafeOrphanSnapshots(candidates []orphanSnapCandidate, snapDir string) (int, int64) {
	if len(candidates) == 0 {
		return 0, 0
	}
	snapRoot, ok := resolveCanonicalDir(snapDir)
	if !ok {
		return 0, 0
	}
	deleted := 0
	var freed int64
	touchedDirs := make(map[string]struct{})
	for _, c := range candidates {
		if err := os.Remove(c.path); err == nil {
			deleted++
			freed += c.size
			touchedDirs[filepath.Dir(c.path)] = struct{}{}
		}
	}
	// 仅尝试清理已完全变空的快照桶目录（绝不删除 snapRoot 本身或含 baseline 的目录）
	for dir := range touchedDirs {
		cur := filepath.Clean(dir)
		for i := 0; i < 2; i++ {
			evalDir, err := filepath.EvalSymlinks(cur)
			if err != nil {
				break
			}
			evalDir = filepath.Clean(evalDir)
			if strings.EqualFold(evalDir, snapRoot) || !pathStrictlyWithinDir(snapRoot, evalDir) {
				break
			}
			entries, rerr := os.ReadDir(evalDir)
			if rerr != nil || len(entries) > 0 {
				break
			}
			if os.Remove(evalDir) != nil {
				break
			}
			cur = filepath.Dir(cur)
		}
	}
	return deleted, freed
}

// PreviewOrphanSnapshots 统计待删除记录关联的无引用非 baseline 孤立快照数量与体积（纯只读，自动计入前驱完整 Diff 承接引用）。
func PreviewOrphanSnapshots(dataDir, snapDir string, ids []string, clearAll bool) (OrphanSnapshotPreview, error) {
	if strings.TrimSpace(snapDir) == "" {
		return OrphanSnapshotPreview{}, nil
	}
	all, err := listChangeLogsRaw(dataDir, 0)
	if err != nil || len(all) == 0 {
		return OrphanSnapshotPreview{}, err
	}
	var deletedRecs, remainingRecs []ChangeRecord
	if clearAll {
		deletedRecs = all
	} else {
		cleanIDs := normalizeChangeRecordIDs(ids)
		if len(cleanIDs) == 0 {
			return OrphanSnapshotPreview{}, nil
		}
		dropSet := make(map[string]struct{}, len(cleanIDs))
		for _, id := range cleanIDs {
			dropSet[id] = struct{}{}
		}
		deletedRecs, remainingRecs, _ = planChangeLogDeletion(all, dropSet)
	}
	candidates := findSafeOrphanSnapshots(deletedRecs, remainingRecs, snapDir)
	var prev OrphanSnapshotPreview
	prev.Count = len(candidates)
	for _, c := range candidates {
		prev.TotalBytes += c.size
	}
	return prev, nil
}

// DeleteChangeLogsWithOptions 删除指定 ID 的更新记录，承接前驱 Diff 边界，并按选项安全清理无引用的非 baseline 孤立快照。
func DeleteChangeLogsWithOptions(dataDir string, ids []string, opts ChangeLogDeleteOptions) (ChangeLogDeleteResult, error) {
	cleanIDs := normalizeChangeRecordIDs(ids)
	if len(cleanIDs) == 0 {
		return ChangeLogDeleteResult{}, nil
	}
	n, deletedRecs, updatedPredecessors, deletedIDs, err := deleteChangeLogsCore(dataDir, cleanIDs)
	if err != nil {
		return ChangeLogDeleteResult{}, err
	}
	res := ChangeLogDeleteResult{
		RecordsDeleted: n,
		DeletedIDs:     deletedIDs,
		UpdatedRecords: updatedPredecessors,
	}
	wantOrphans := opts.DeleteOrphanSnapshots && strings.TrimSpace(opts.SnapDir) != ""
	if wantOrphans && n > 0 && len(deletedRecs) > 0 {
		remaining, remErr := listChangeLogsRaw(dataDir, 0)
		if remErr == nil {
			candidates := findSafeOrphanSnapshots(deletedRecs, remaining, opts.SnapDir)
			res.SnapshotsDeleted, res.SnapshotBytesFreed = removeSafeOrphanSnapshots(candidates, opts.SnapDir)
		}
	}
	return res, nil
}

// ClearChangeLogsWithOptions 清空全部更新记录，返回被清空记录 ID 列表，并按选项安全清理无引用的非 baseline 孤立快照。
func ClearChangeLogsWithOptions(dataDir string, opts ChangeLogDeleteOptions) (ChangeLogDeleteResult, error) {
	deletedRecs, err := clearChangeLogsCore(dataDir)
	if err != nil {
		return ChangeLogDeleteResult{}, err
	}
	deletedIDs := make([]string, len(deletedRecs))
	for i, r := range deletedRecs {
		deletedIDs[i] = r.ID
	}
	res := ChangeLogDeleteResult{
		RecordsDeleted: len(deletedRecs),
		DeletedIDs:     deletedIDs,
	}
	wantOrphans := opts.DeleteOrphanSnapshots && strings.TrimSpace(opts.SnapDir) != ""
	if wantOrphans && len(deletedRecs) > 0 {
		remaining, remErr := listChangeLogsRaw(dataDir, 0)
		if remErr == nil {
			candidates := findSafeOrphanSnapshots(deletedRecs, remaining, opts.SnapDir)
			res.SnapshotsDeleted, res.SnapshotBytesFreed = removeSafeOrphanSnapshots(candidates, opts.SnapDir)
		}
	}
	return res, nil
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
	entry, err := resolveRollbackEntry(rec.AgentID, RollbackFileEntry{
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
		f, err = resolveRollbackEntry(rec.AgentID, f)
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
	for _, entry := range undoEntries {
		if entry.Notice != "" {
			newRec.Summary += "\n" + entry.Notice
		}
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
