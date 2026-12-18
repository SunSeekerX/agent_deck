package codews

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
)

const (
	DefaultLocalHistoryRetentionDays = 30
	DefaultLocalHistoryMaxPerFile    = 50
	MaxLocalHistoryFileBytes         = 5 * 1024 * 1024 // 5 MiB 单文件留档上限
)

// ErrLocalHistoryTooLarge 表示文件体积超过 5 MiB 本地历史快照上限，未写入留档。
var ErrLocalHistoryTooLarge = errors.New("file exceeds 5 MiB local history snapshot limit")

// LocalHistoryEntry 描述非 Git 本地时间线（Timeline）中的单条历史快照元数据。
type LocalHistoryEntry struct {
	ID         string    `json:"id"`
	FilePath   string    `json:"filePath"`
	Timestamp  time.Time `json:"timestamp"`
	Label      string    `json:"label"` // "save" | "before_save" | "rename" | "restore" | "conflict" | "manual"
	SizeBytes  int64     `json:"sizeBytes"`
	SHA256     string    `json:"sha256"`
	Preview    string    `json:"preview,omitempty"`
	Encoding   string    `json:"encoding,omitempty"`
	LineEnding string    `json:"lineEnding,omitempty"`
}

type localHistoryIndex struct {
	Version  int                 `json:"version"`
	FilePath string              `json:"filePath"`
	Entries  []LocalHistoryEntry `json:"entries"`
}

// LocalHistoryStore 管理 `<DataDir>/local_history/` 下的按文件分桶 gzip 压缩版本快照与自动滚动清理。
type LocalHistoryStore struct {
	RootDir       string
	RetentionDays int
	MaxPerFile    int
	mu            sync.Mutex
	limitsMu      sync.Mutex
}

func NewLocalHistoryStore(rootDir string, retentionDays, maxPerFile int) *LocalHistoryStore {
	if retentionDays <= 0 {
		retentionDays = DefaultLocalHistoryRetentionDays
	}
	if maxPerFile <= 0 {
		maxPerFile = DefaultLocalHistoryMaxPerFile
	}
	return &LocalHistoryStore{
		RootDir:       strings.TrimSpace(rootDir),
		RetentionDays: retentionDays,
		MaxPerFile:    maxPerFile,
	}
}

// SetLimits 并发安全地更新本地历史保留天数与单文件最大条数上限。
func (s *LocalHistoryStore) SetLimits(retentionDays, maxPerFile int) {
	if s == nil {
		return
	}
	if retentionDays <= 0 {
		retentionDays = DefaultLocalHistoryRetentionDays
	}
	if maxPerFile <= 0 {
		maxPerFile = DefaultLocalHistoryMaxPerFile
	}
	s.limitsMu.Lock()
	s.RetentionDays = retentionDays
	s.MaxPerFile = maxPerFile
	s.limitsMu.Unlock()
}

func (s *LocalHistoryStore) bucketDirForPath(filePath string) string {
	key := PathKey(filePath)
	if key == "" {
		key = strings.TrimSpace(filePath)
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.RootDir, hex.EncodeToString(sum[:16]))
}

func firstNonEmptyPreviewLine(content string) string {
	for _, raw := range strings.Split(content, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if t != "" {
			if len(t) > 96 {
				return t[:96] + "…"
			}
			return t
		}
	}
	return ""
}

// RecordSnapshot 记录一次文件内容快照；若内容未变化（SHA-256 相同）则去重跳过，超过 5 MiB 返回 ErrLocalHistoryTooLarge。
func (s *LocalHistoryStore) RecordSnapshot(filePath, content, label string) (LocalHistoryEntry, bool, error) {
	return s.RecordSnapshotWithMeta(filePath, content, label, "", "")
}

// isSafeHistoryEntryID 严格校验本地历史快照 ID，禁止路径分隔符、相对路径段与 NUL 字节越出所属历史桶目录（#20）。
func isSafeHistoryEntryID(id string) bool {
	if id == "" || strings.TrimSpace(id) != id {
		return false
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") || strings.IndexByte(id, 0) >= 0 {
		return false
	}
	return filepath.Base(id) == id && id != "." && id != ".."
}

// RecordSnapshotWithMeta 记录文件内容快照并同时保留原文件编码与换行符元数据。
func (s *LocalHistoryStore) RecordSnapshotWithMeta(filePath, content, label, encodingID, lineEnding string) (LocalHistoryEntry, bool, error) {
	if s == nil || s.RootDir == "" || filePath == "" || (!IsRemoteSSHURI(filePath) && strings.TrimSpace(filePath) == "") {
		return LocalHistoryEntry{}, false, nil
	}
	if len(content) > MaxLocalHistoryFileBytes {
		return LocalHistoryEntry{}, false, ErrLocalHistoryTooLarge
	}
	if label == "" {
		label = "save"
	}
	var normEnc string
	if strings.TrimSpace(encodingID) != "" {
		normEnc = NormalizeEncoding(encodingID)
	}
	normEOL := ""
	if strings.EqualFold(lineEnding, "CRLF") {
		normEOL = "CRLF"
	} else if strings.EqualFold(lineEnding, "LF") {
		normEOL = "LF"
	}
	sumArr := sha256.Sum256([]byte(content))
	hashHex := hex.EncodeToString(sumArr[:])

	s.mu.Lock()
	defer s.mu.Unlock()

	bucketDir := s.bucketDirForPath(filePath)
	idx, err := s.loadIndexLocked(bucketDir)
	if err != nil && !os.IsNotExist(err) {
		return LocalHistoryEntry{}, false, fmt.Errorf("load local history index: %w", err)
	}
	idx.Version = 1
	idx.FilePath = filePath

	// 与最新一条快照内容、编码及换行均完全一致时才去重跳过（仅变更编码或换行也会独立留档，#17）。
	if len(idx.Entries) > 0 && idx.Entries[0].SHA256 == hashHex {
		sameEnc := normEnc == "" || idx.Entries[0].Encoding == normEnc
		sameEOL := normEOL == "" || idx.Entries[0].LineEnding == normEOL
		if sameEnc && sameEOL {
			// The index is not proof that a restorable backup exists.
			if _, err := readHistoryBlob(bucketDir, idx.Entries[0]); err != nil {
				return LocalHistoryEntry{}, false, fmt.Errorf("verify prior local history snapshot: %w", err)
			}
			return idx.Entries[0], false, nil
		}
	}

	if err := os.MkdirAll(bucketDir, 0o755); err != nil {
		return LocalHistoryEntry{}, false, err
	}

	now := time.Now().UTC()
	// 保证严格单调时间戳（防止同一纳秒内 before_save 与 save 排序倒置）
	if len(idx.Entries) > 0 && !now.After(idx.Entries[0].Timestamp) {
		now = idx.Entries[0].Timestamp.Add(time.Nanosecond)
	}
	id := fmt.Sprintf("%d_%s", now.UnixNano(), hashHex[:8])

	var gzBuf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed)
	if err != nil {
		return LocalHistoryEntry{}, false, err
	}
	if _, err := io.WriteString(gw, content); err != nil {
		_ = gw.Close()
		return LocalHistoryEntry{}, false, err
	}
	if err := gw.Close(); err != nil {
		return LocalHistoryEntry{}, false, err
	}

	blobPath := filepath.Join(bucketDir, id+".gz")
	if err := appcfg.AtomicWriteFile(blobPath, gzBuf.Bytes(), 0o600); err != nil {
		return LocalHistoryEntry{}, false, err
	}

	entry := LocalHistoryEntry{
		ID:         id,
		FilePath:   filePath,
		Timestamp:  now,
		Label:      label,
		SizeBytes:  int64(len(content)),
		SHA256:     hashHex,
		Preview:    firstNonEmptyPreviewLine(content),
		Encoding:   normEnc,
		LineEnding: normEOL,
	}
	idx.Entries = append([]LocalHistoryEntry{entry}, idx.Entries...)
	prunedIDs := s.pruneBucketLocked(&idx, now)

	if err := s.saveIndexLocked(bucketDir, idx); err != nil {
		_ = os.Remove(blobPath)
		return LocalHistoryEntry{}, false, err
	}
	// 索引原子落盘成功后再清理已淘汰的快照块，且强制校验 ID 安全杜绝路径越界（#20）。
	for _, rid := range prunedIDs {
		if isSafeHistoryEntryID(rid) {
			_ = os.Remove(filepath.Join(bucketDir, rid+".gz"))
		}
	}
	return entry, true, nil
}

// GetEntry 查询单条历史快照的元数据（用于还原时读取原编码与换行符）。
func (s *LocalHistoryStore) GetEntry(filePath, entryID string) (LocalHistoryEntry, bool, error) {
	if s == nil || s.RootDir == "" || strings.TrimSpace(filePath) == "" || strings.TrimSpace(entryID) == "" {
		return LocalHistoryEntry{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.loadIndexLocked(s.bucketDirForPath(filePath))
	if err != nil {
		if os.IsNotExist(err) {
			return LocalHistoryEntry{}, false, nil
		}
		return LocalHistoryEntry{}, false, err
	}
	for _, e := range idx.Entries {
		if e.ID == entryID {
			return e, true, nil
		}
	}
	return LocalHistoryEntry{}, false, nil
}

// MigrateFile 在文件重命名或移动后将原路径的本地历史记录与快照迁移并合并到新路径，保持时间线不断裂。
func (s *LocalHistoryStore) MigrateFile(oldPath, newPath string) error {
	if s == nil || s.RootDir == "" || strings.TrimSpace(oldPath) == "" || strings.TrimSpace(newPath) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	oldDir := s.bucketDirForPath(oldPath)
	newDir := s.bucketDirForPath(newPath)
	if oldDir == newDir {
		return nil
	}
	oldIdx, err := s.loadIndexLocked(oldDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(oldIdx.Entries) == 0 {
		return nil
	}

	newIdx, nerr := s.loadIndexLocked(newDir)
	if nerr != nil && !os.IsNotExist(nerr) {
		return nerr
	}
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		return err
	}

	existingIDs := make(map[string]bool, len(newIdx.Entries))
	for _, e := range newIdx.Entries {
		existingIDs[e.ID] = true
	}
	for _, e := range oldIdx.Entries {
		if existingIDs[e.ID] {
			continue
		}
		if !isSafeHistoryEntryID(e.ID) {
			return fmt.Errorf("unsafe local history snapshot id %q during migrate", e.ID)
		}
		srcBlob := filepath.Join(oldDir, e.ID+".gz")
		dstBlob := filepath.Join(newDir, e.ID+".gz")
		raw, rerr := os.ReadFile(srcBlob)
		if rerr != nil {
			// 任一快照读取失败（占用/权限/异常）立即中止迁移并保留原目录完好无损，绝不跳过后删除原目录（#10）。
			return fmt.Errorf("read local history snapshot %s during migrate: %w", e.ID, rerr)
		}
		if werr := appcfg.AtomicWriteFile(dstBlob, raw, 0o600); werr != nil {
			return werr
		}
		e.FilePath = newPath
		newIdx.Entries = append(newIdx.Entries, e)
		existingIDs[e.ID] = true
	}
	sort.SliceStable(newIdx.Entries, func(i, j int) bool {
		return newIdx.Entries[i].Timestamp.After(newIdx.Entries[j].Timestamp)
	})
	newIdx.Version = 1
	newIdx.FilePath = newPath
	prunedIDs := s.pruneBucketLocked(&newIdx, time.Now().UTC())
	if err := s.saveIndexLocked(newDir, newIdx); err != nil {
		return err
	}
	for _, rid := range prunedIDs {
		if isSafeHistoryEntryID(rid) {
			_ = os.Remove(filepath.Join(newDir, rid+".gz"))
		}
	}
	_ = os.RemoveAll(oldDir)
	return nil
}

// ListEntries 按时间倒序返回指定文件的全部本地历史快照记录。
func (s *LocalHistoryStore) ListEntries(filePath string) ([]LocalHistoryEntry, error) {
	if s == nil || s.RootDir == "" || strings.TrimSpace(filePath) == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketDir := s.bucketDirForPath(filePath)
	idx, err := s.loadIndexLocked(bucketDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := append([]LocalHistoryEntry(nil), idx.Entries...)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Timestamp.After(out[j].Timestamp)
	})
	return out, nil
}

// ReadSnapshot 解压读取指定历史版本的完整文本内容。
func (s *LocalHistoryStore) ReadSnapshot(filePath, entryID string) (string, error) {
	if s == nil || s.RootDir == "" || !isSafeHistoryEntryID(entryID) {
		return "", fmt.Errorf("invalid or unsafe snapshot id")
	}

	ent, found, err := s.GetEntry(filePath, entryID)
	if err != nil {
		return "", err
	}
	if !found {
		return "", os.ErrNotExist
	}
	return readHistoryBlob(s.bucketDirForPath(filePath), ent)
}

func readHistoryBlob(bucketDir string, ent LocalHistoryEntry) (string, error) {
	if !isSafeHistoryEntryID(ent.ID) {
		return "", fmt.Errorf("invalid snapshot id")
	}
	raw, err := os.ReadFile(filepath.Join(bucketDir, ent.ID+".gz"))
	if err != nil {
		return "", err
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	defer gr.Close()
	data, err := io.ReadAll(io.LimitReader(gr, MaxLocalHistoryFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxLocalHistoryFileBytes {
		return "", ErrLocalHistoryTooLarge
	}
	hash := sha256.Sum256(data)
	if ent.SHA256 != "" && hex.EncodeToString(hash[:]) != ent.SHA256 {
		return "", errors.New("local history checksum mismatch")
	}
	return string(data), nil
}

// DeleteEntry 删除指定文件的单条本地历史快照。
func (s *LocalHistoryStore) DeleteEntry(filePath, entryID string) error {
	if s == nil || s.RootDir == "" || strings.TrimSpace(entryID) == "" {
		return nil
	}
	if !isSafeHistoryEntryID(entryID) {
		return fmt.Errorf("unsafe snapshot id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketDir := s.bucketDirForPath(filePath)
	idx, err := s.loadIndexLocked(bucketDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	kept := make([]LocalHistoryEntry, 0, len(idx.Entries))
	removed := false
	for _, e := range idx.Entries {
		if e.ID == entryID {
			removed = true
			continue
		}
		kept = append(kept, e)
	}
	if !removed {
		return nil
	}
	idx.Entries = kept
	if len(kept) == 0 {
		return os.RemoveAll(bucketDir)
	}
	if err := s.saveIndexLocked(bucketDir, idx); err != nil {
		return err
	}
	if isSafeHistoryEntryID(entryID) {
		_ = os.Remove(filepath.Join(bucketDir, entryID+".gz"))
	}
	return nil
}

// ClearFile 清空指定文件的全部本地历史记录。
func (s *LocalHistoryStore) ClearFile(filePath string) error {
	if s == nil || s.RootDir == "" || strings.TrimSpace(filePath) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.RemoveAll(s.bucketDirForPath(filePath))
}

func (s *LocalHistoryStore) loadIndexLocked(bucketDir string) (localHistoryIndex, error) {
	raw, err := os.ReadFile(filepath.Join(bucketDir, "index.json"))
	if err != nil {
		return localHistoryIndex{Version: 1}, err
	}
	var idx localHistoryIndex
	if uerr := json.Unmarshal(raw, &idx); uerr != nil {
		return localHistoryIndex{Version: 1}, uerr
	}
	return idx, nil
}

func (s *LocalHistoryStore) saveIndexLocked(bucketDir string, idx localHistoryIndex) error {
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(filepath.Join(bucketDir, "index.json"), raw, 0o600)
}

func (s *LocalHistoryStore) pruneBucketLocked(idx *localHistoryIndex, now time.Time) []string {
	s.limitsMu.Lock()
	cutoff := now.AddDate(0, 0, -max(1, s.RetentionDays))
	maxKeep := max(1, s.MaxPerFile)
	s.limitsMu.Unlock()

	kept := make([]LocalHistoryEntry, 0, min(len(idx.Entries), maxKeep))
	var removed []string
	for _, e := range idx.Entries {
		if len(kept) >= maxKeep || (len(kept) > 0 && !e.Timestamp.IsZero() && e.Timestamp.Before(cutoff)) {
			removed = append(removed, e.ID)
			continue
		}
		kept = append(kept, e)
	}
	idx.Entries = kept
	return removed
}
