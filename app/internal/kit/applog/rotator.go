package applog

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultRotateMaxSizeMB   = 10
	defaultRotateMaxFiles    = 10
	defaultRotateMaxAgeDays  = 14
	defaultRotateFlushPeriod = time.Second
	defaultRotateBufBytes    = 32 * 1024
	maxPendingLogBytes       = 8 * 1024 * 1024
)

var (
	reManagedArchiveName = regexp.MustCompile(`^(app|mcp_serve)(?:_pid\d+)?_\d{8}_\d{6}(?:_\d{2,4})?\.jsonl(?:\.gz)?$`)
	reActiveMCPLogName   = regexp.MustCompile(`^mcp_serve(?:_pid(\d+))?\.jsonl$`)
)

// IsActiveLogFileName 判断文件名是否为 AgentDeck 活跃日志文件（app.jsonl / mcp_serve.jsonl / mcp_serve_pid<N>.jsonl）
func IsActiveLogFileName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	return low == "app.jsonl" || reActiveMCPLogName.MatchString(low)
}

// IsManagedLogArchiveName 判断文件名是否严格匹配 AgentDeck 轮转归档命名规范（杜绝误伤 app_user_notes.jsonl 等用户文件）
func IsManagedLogArchiveName(name string) bool {
	return reManagedArchiveName.MatchString(strings.ToLower(strings.TrimSpace(name)))
}

// IsOwnedLogFile 校验指定日志文件（支持 .jsonl 与 .jsonl.gz）首条非空记录是否确为 AgentDeck JSONL 归属格式
func IsOwnedLogFile(path string, isGzip bool) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var r io.Reader = f
	if isGzip {
		gr, gerr := gzip.NewReader(f)
		if gerr != nil {
			return false
		}
		defer gr.Close()
		r = gr
	}

	sc := bufio.NewScanner(io.LimitReader(r, 1024*1024+1))
	sc.Buffer(make([]byte, 0, 4096), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			App   string `json:"app"`
			TS    string `json:"ts"`
			Level string `json:"level"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			return false
		}
		return rec.App == "agent_deck" && strings.TrimSpace(rec.TS) != "" && strings.TrimSpace(rec.Level) != ""
	}
	return false
}

// RotatorConfig 控制结构化日志文件的滚动轮转、压缩与保留策略
type RotatorConfig struct {
	Dir           string
	FileName      string        // 默认 "app.jsonl"
	ArchivePrefix string        // 可选：归档清理前缀（如 PID 隔离的 mcp_serve_pid1234.jsonl 统一归属 "mcp_serve_" 保留配额）
	MaxSizeMB     int           // 单文件上限（MB），默认 10
	MaxFiles      int           // 历史归档最大数量，默认 10
	MaxAgeDays    int           // 历史归档最大保留天数，默认 14
	Compress      bool          // 轮转归档是否 gzip 压缩，默认 true
	FlushInterval time.Duration // 定时刷盘间隔，默认 1s
}

func (c *RotatorConfig) normalize() {
	if strings.TrimSpace(c.FileName) == "" {
		c.FileName = "app.jsonl"
	}
	if c.MaxSizeMB <= 0 {
		c.MaxSizeMB = defaultRotateMaxSizeMB
	}
	if c.MaxSizeMB > 256 {
		c.MaxSizeMB = 256
	}
	if c.MaxFiles <= 0 {
		c.MaxFiles = defaultRotateMaxFiles
	}
	if c.MaxFiles > 100 {
		c.MaxFiles = 100
	}
	if c.MaxAgeDays <= 0 {
		c.MaxAgeDays = defaultRotateMaxAgeDays
	}
	if c.MaxAgeDays > 365 {
		c.MaxAgeDays = 365
	}
	if c.FlushInterval <= 0 {
		c.FlushInterval = defaultRotateFlushPeriod
	}
}

type logSink interface {
	io.WriteCloser
	Sync() error
	Stat() (os.FileInfo, error)
}

// RotatingWriter 提供并发安全、带缓冲刷盘、按大小轮转、错误自愈、gzip 归档与归属校验清理的日志文件写入器
type RotatingWriter struct {
	mu              sync.Mutex
	cfg             RotatorConfig
	activePath      string
	prefix          string
	prunePrefix     string
	archiveRe       *regexp.Regexp
	ext             string
	file            logSink
	pending         []byte
	size            int64
	dirty           bool
	lastWriteFailed bool
	closed          bool
	activeSize      atomic.Int64
	writeErrors     atomic.Uint64
	rotations       atomic.Uint64
	lastErrVal      atomic.Value // string
	flushTimer      *time.Timer
	compressQueue   []string
	compressRunning bool
	compressDone    chan struct{}
	nowFn           func() time.Time
	openFileFn      func(path string) (logSink, error)
}

// NewRotatingWriter 创建并打开轮转日志写入器，执行一次存量归档清理并按需启用惰性定时刷盘
func NewRotatingWriter(cfg RotatorConfig) (*RotatingWriter, error) {
	cfg.normalize()
	dir := strings.TrimSpace(cfg.Dir)
	if dir == "" {
		return nil, fmt.Errorf("applog: log directory is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("applog: create log directory %s: %w", dir, err)
	}
	ext := filepath.Ext(cfg.FileName)
	stem := strings.TrimSuffix(cfg.FileName, ext)
	if stem == "" {
		stem = "app"
	}
	prunePrefix := strings.TrimSpace(cfg.ArchivePrefix)
	if prunePrefix == "" {
		prunePrefix = stem + "_"
	}
	pruneStem := strings.TrimSuffix(prunePrefix, "_")
	rePattern := `^` + regexp.QuoteMeta(pruneStem) + `(?:_pid\d+)?_\d{8}_\d{6}(?:_\d{2,4})?` + regexp.QuoteMeta(ext) + `(?:\.gz)?$`

	w := &RotatingWriter{
		cfg:         cfg,
		activePath:  filepath.Join(dir, cfg.FileName),
		prefix:      stem + "_",
		prunePrefix: prunePrefix,
		archiveRe:   regexp.MustCompile(rePattern),
		ext:         ext,
		nowFn:       time.Now,
		openFileFn: func(p string) (logSink, error) {
			return os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		},
	}
	if err := w.openLocked(); err != nil {
		return nil, err
	}
	w.pruneArchivesLocked()
	return w, nil
}

// ActivePath 返回当前活跃日志文件的完整路径
func (w *RotatingWriter) ActivePath() string {
	if w == nil {
		return ""
	}
	return w.activePath
}

// MemoryStats 返回纯内存原子指标（零磁盘 I/O、零互斥锁争用，供高频 UI 帧渲染读取）
func (w *RotatingWriter) MemoryStats() (activeBytes int64, rotations, writeErrs uint64, lastErr string) {
	if w == nil {
		return 0, 0, 0, ""
	}
	if v, ok := w.lastErrVal.Load().(string); ok {
		lastErr = v
	}
	return w.activeSize.Load(), w.rotations.Load(), w.writeErrors.Load(), lastErr
}

// UpdatePolicy 在运行期热更新轮转与保留策略（立即生效并触发一次清理）
func (w *RotatingWriter) UpdatePolicy(maxSizeMB, maxFiles, maxAgeDays int, compress bool) {
	if w == nil {
		return
	}
	w.waitCompressDone()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg.MaxSizeMB = maxSizeMB
	w.cfg.MaxFiles = maxFiles
	w.cfg.MaxAgeDays = maxAgeDays
	w.cfg.Compress = compress
	w.cfg.normalize()
	if !w.closed {
		w.pruneArchivesLocked()
	}
}

func (w *RotatingWriter) recordError(err error) {
	if err == nil {
		return
	}
	w.writeErrors.Add(1)
	w.lastErrVal.Store(err.Error())
}

// recoverWriteErrorLocked retains unwritten bytes; repeated failures reopen the
// append handle without discarding a partially written record.
func (w *RotatingWriter) recoverWriteErrorLocked(err error) {
	w.recordError(err)
	w.dirty = true
	if w.lastWriteFailed && w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	w.lastWriteFailed = true
}

// WriteRecord queues one complete record. A failed flush preserves all unwritten
// bytes for the next write or timer retry; an exhausted queue rejects new records.
func (w *RotatingWriter) WriteRecord(line []byte, immediateSync bool) error {
	return w.writeRecord(line, immediateSync, immediateSync)
}

func (w *RotatingWriter) writeRecord(line []byte, flushOS, fsync bool) error {
	if w == nil || len(line) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return os.ErrClosed
	}
	if len(w.pending)+len(line) > maxPendingLogBytes {
		_ = w.syncLocked()
		if len(w.pending)+len(line) > maxPendingLogBytes {
			err := fmt.Errorf("applog: pending log buffer is full; new record was not accepted (%d bytes pending)", len(w.pending))
			w.recordError(err)
			return err
		}
	}
	if err := w.ensureReadyLocked(); err != nil {
		w.recordError(err)
		return err
	}
	maxBytes := int64(w.cfg.MaxSizeMB) * 1024 * 1024
	if maxBytes > 0 && w.size > 0 && w.size+int64(len(line)) > maxBytes {
		if err := w.rotateLocked(); err != nil {
			w.recordError(err)
			if w.file == nil {
				return err
			}
		}
	}
	w.pending = append(w.pending, line...)
	w.size += int64(len(line))
	w.activeSize.Store(w.size)
	w.dirty = true
	if fsync {
		err := w.syncLocked()
		if err != nil {
			w.armFlushTimerLocked()
		}
		return err
	}
	if flushOS || len(w.pending) >= defaultRotateBufBytes {
		err := w.flushPendingLocked()
		w.armFlushTimerLocked()
		return err
	}
	w.armFlushTimerLocked()
	return nil
}

// Sync 立即将缓冲区内容刷盘并调用底层 file.Sync()
func (w *RotatingWriter) Sync() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	return w.syncLocked()
}

// PruneNow 主动按当前保留策略清理过期/超量历史归档，返回清理数量与释放字节数
func (w *RotatingWriter) PruneNow() (removed int, freedBytes int64) {
	if w == nil {
		return 0, 0
	}
	w.waitCompressDone()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pruneArchivesLocked()
}

// ClearArchives 删除全部已归档历史日志文件（不删除当前活跃日志与未知用户文件），返回清理数量与释放字节数
func (w *RotatingWriter) ClearArchives() (removed int, freedBytes int64) {
	if w == nil {
		return 0, 0
	}
	w.waitCompressDone()
	w.mu.Lock()
	defer w.mu.Unlock()
	archives := w.listArchivesLocked()
	for _, a := range archives {
		if err := os.Remove(a.path); err == nil {
			removed++
			freedBytes += a.size
		}
	}
	return removed, freedBytes
}

// RotateNow 强制触发一次立即轮转（主要用于测试或诊断）
func (w *RotatingWriter) RotateNow() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	return w.rotateLocked()
}

// DiskStats 统计当前活跃日志与历史归档的磁盘占用与写错误指标（涉及磁盘 I/O，仅在后台线程调用）
func (w *RotatingWriter) DiskStats() (activeBytes int64, archiveCount int, archiveBytes int64, rotations, writeErrs uint64, lastErr string) {
	if w == nil {
		return 0, 0, 0, 0, 0, ""
	}
	w.waitCompressDone()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dirty {
		_ = w.syncLocked()
	}
	if st, err := os.Stat(w.activePath); err == nil {
		activeBytes = st.Size()
		w.activeSize.Store(activeBytes)
	} else {
		activeBytes = w.size
	}
	archives := w.listArchivesLocked()
	archiveCount = len(archives)
	for _, a := range archives {
		archiveBytes += a.size
	}
	if v, ok := w.lastErrVal.Load().(string); ok {
		lastErr = v
	}
	return activeBytes, archiveCount, archiveBytes, w.rotations.Load(), w.writeErrors.Load(), lastErr
}

// Close 停止惰性刷盘定时器、等待异步归档压缩收尾、执行最终刷盘与 Sync 并释放 OS 文件句柄
func (w *RotatingWriter) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	if w.flushTimer != nil {
		w.flushTimer.Stop()
		w.flushTimer = nil
	}
	w.mu.Unlock()

	w.waitCompressDone()

	w.mu.Lock()
	defer w.mu.Unlock()
	var firstErr error
	if err := w.syncLocked(); err != nil && firstErr == nil {
		firstErr = err
	}
	if w.file != nil {
		if err := w.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		w.file = nil
	}
	return firstErr
}

func (w *RotatingWriter) armFlushTimerLocked() {
	if w.closed || !w.dirty || w.flushTimer != nil {
		return
	}
	w.flushTimer = time.AfterFunc(w.cfg.FlushInterval, w.onFlushTimer)
}

func (w *RotatingWriter) onFlushTimer() {
	w.mu.Lock()
	w.flushTimer = nil
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.dirty {
		_ = w.syncLocked()
		if w.dirty && !w.closed {
			w.armFlushTimerLocked()
		}
	}
	w.mu.Unlock()
}

func (w *RotatingWriter) enqueueCompressLocked(dst string) {
	w.compressQueue = append(w.compressQueue, dst)
	if !w.compressRunning {
		w.compressRunning = true
		done := make(chan struct{})
		w.compressDone = done
		go w.runCompressQueue(done)
	}
}

func (w *RotatingWriter) runCompressQueue(done chan struct{}) {
	defer close(done)
	for {
		w.mu.Lock()
		if len(w.compressQueue) == 0 {
			if !w.closed {
				w.pruneArchivesLocked()
			}
			w.compressRunning = false
			w.compressDone = nil
			w.mu.Unlock()
			return
		}
		dst := w.compressQueue[0]
		w.compressQueue[0] = ""
		w.compressQueue = w.compressQueue[1:]
		if len(w.compressQueue) == 0 {
			w.compressQueue = w.compressQueue[:0]
		}
		w.mu.Unlock()

		if err := compressFileGzip(dst, dst+".gz"); err == nil {
			_ = os.Remove(dst)
		}
	}
}

func (w *RotatingWriter) waitCompressDone() {
	for {
		w.mu.Lock()
		ch := w.compressDone
		w.mu.Unlock()
		if ch == nil {
			return
		}
		<-ch
	}
}

func (w *RotatingWriter) ensureReadyLocked() error {
	if w.file == nil {
		return w.openLocked()
	}
	return nil
}

func (w *RotatingWriter) openLocked() error {
	if err := os.MkdirAll(w.cfg.Dir, 0o755); err != nil {
		return err
	}
	f, err := w.openFileFn(w.activePath)
	if err != nil {
		return err
	}
	var size int64
	if info, serr := f.Stat(); serr == nil && info != nil {
		size = info.Size()
	}
	w.file = f
	w.size = size + int64(len(w.pending))
	w.activeSize.Store(w.size)
	return nil
}

func (w *RotatingWriter) flushPendingLocked() error {
	if err := w.ensureReadyLocked(); err != nil {
		w.recoverWriteErrorLocked(err)
		return err
	}
	hadPending := len(w.pending) > 0
	for len(w.pending) > 0 {
		n, err := w.file.Write(w.pending)
		if n < 0 || n > len(w.pending) {
			n, err = 0, io.ErrShortWrite
		}
		if n > 0 {
			copy(w.pending, w.pending[n:])
			w.pending = w.pending[:len(w.pending)-n]
		}
		if err == nil && n == 0 {
			err = io.ErrShortWrite
		}
		if err != nil {
			w.recoverWriteErrorLocked(err)
			return err
		}
	}
	if hadPending {
		w.lastWriteFailed = false
	}
	return nil
}

func (w *RotatingWriter) syncLocked() error {
	if w.file == nil && len(w.pending) == 0 && !w.dirty {
		return nil
	}
	if err := w.flushPendingLocked(); err != nil {
		return err
	}
	if err := w.file.Sync(); err != nil {
		w.recoverWriteErrorLocked(err)
		return err
	}
	w.dirty = false
	w.lastWriteFailed = false
	if w.flushTimer != nil {
		w.flushTimer.Stop()
		w.flushTimer = nil
	}
	return nil
}

func (w *RotatingWriter) rotateLocked() error {
	if err := w.syncLocked(); err != nil {
		return err
	}
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			w.file = nil
			return err
		}
		w.file = nil
	}

	now := w.nowFn().UTC()
	baseName := fmt.Sprintf("%s%s%s", w.prefix, now.Format("20060102_150405.000"), w.ext)
	baseName = strings.ReplaceAll(baseName, ".", "_")
	if w.ext != "" {
		extNoDot := strings.TrimPrefix(w.ext, ".")
		baseName = strings.TrimSuffix(baseName, "_"+extNoDot) + w.ext
	}
	dst := filepath.Join(w.cfg.Dir, baseName)
	for seq := 1; seq < 1000; seq++ {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			if _, gzErr := os.Stat(dst + ".gz"); os.IsNotExist(gzErr) {
				break
			}
		}
		alt := fmt.Sprintf("%s%s_%03d%s", w.prefix, now.Format("20060102_150405"), seq, w.ext)
		dst = filepath.Join(w.cfg.Dir, alt)
	}

	renameErr := os.Rename(w.activePath, dst)
	if renameErr == nil {
		w.rotations.Add(1)
		if w.cfg.Compress {
			w.enqueueCompressLocked(dst)
		} else {
			w.pruneArchivesLocked()
		}
	}

	if err := w.openLocked(); err != nil {
		return err
	}
	return renameErr
}

type archiveFile struct {
	path    string
	name    string
	modTime time.Time
	size    int64
}

func (w *RotatingWriter) isOwnedManagedArchiveLocked(name, fullPath string) bool {
	if strings.EqualFold(fullPath, w.activePath) {
		return false
	}
	low := strings.ToLower(name)
	isGzip := strings.HasSuffix(low, ".gz")

	// 1. 严格匹配轮转时间戳归档命名规范
	matched := w.archiveRe.MatchString(low)
	// 2. 对于共享 MCP 配额前缀（mcp_serve_），同时纳入已退出旧 PID 留下的孤儿 mcp_serve_pid<dead>.jsonl
	if !matched && strings.EqualFold(w.prunePrefix, "mcp_serve_") {
		if m := reActiveMCPLogName.FindStringSubmatch(low); len(m) == 2 && m[1] != "" {
			if pid, err := strconv.Atoi(m[1]); err == nil && pid > 0 && pid != os.Getpid() && !processAlive(pid) {
				matched = true
			}
		}
	}
	if !matched {
		return false
	}
	// 3. 内容归属校验：仅认领确认属于 AgentDeck JSONL 协议（app="agent_deck"）的文件，绝不误删未知用户文件
	return IsOwnedLogFile(fullPath, isGzip)
}

func (w *RotatingWriter) listArchivesLocked() []archiveFile {
	entries, err := os.ReadDir(w.cfg.Dir)
	if err != nil {
		return nil
	}
	var out []archiveFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		fullPath := filepath.Join(w.cfg.Dir, name)
		if !w.isOwnedManagedArchiveLocked(name, fullPath) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		out = append(out, archiveFile{
			path:    fullPath,
			name:    name,
			modTime: info.ModTime(),
			size:    info.Size(),
		})
	}
	// 最新在前
	sort.Slice(out, func(i, j int) bool {
		if !out[i].modTime.Equal(out[j].modTime) {
			return out[i].modTime.After(out[j].modTime)
		}
		return out[i].name > out[j].name
	})
	return out
}

func (w *RotatingWriter) pruneArchivesLocked() (removed int, freedBytes int64) {
	archives := w.listArchivesLocked()
	if len(archives) == 0 {
		return 0, 0
	}
	cutoff := w.nowFn().Add(-time.Duration(w.cfg.MaxAgeDays) * 24 * time.Hour)
	kept := 0
	for _, a := range archives {
		expired := w.cfg.MaxAgeDays > 0 && a.modTime.Before(cutoff)
		excess := w.cfg.MaxFiles > 0 && kept >= w.cfg.MaxFiles
		if expired || excess {
			if err := os.Remove(a.path); err == nil {
				removed++
				freedBytes += a.size
			}
			continue
		}
		kept++
	}
	return removed, freedBytes
}

func compressFileGzip(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	tmpPath := dstPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gw, err := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	if err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	_, copyErr := io.Copy(gw, src)
	closeGzipErr := gw.Close()
	syncErr := dst.Sync()
	closeDstErr := dst.Close()
	if copyErr != nil || closeGzipErr != nil || syncErr != nil || closeDstErr != nil {
		_ = os.Remove(tmpPath)
		if copyErr != nil {
			return copyErr
		}
		if closeGzipErr != nil {
			return closeGzipErr
		}
		if syncErr != nil {
			return syncErr
		}
		return closeDstErr
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
