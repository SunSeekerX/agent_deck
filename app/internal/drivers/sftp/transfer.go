package sftpdrv

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/google/uuid"
	"github.com/pkg/sftp"
)

// TransferDirection 标识传输方向
type TransferDirection string

const (
	DirectionUpload     TransferDirection = "upload"
	DirectionDownload   TransferDirection = "download"
	DirectionRemoteCopy TransferDirection = "remote_copy"
)

// TransferState 标识单条传输任务状态
type TransferState string

const (
	StateQueued    TransferState = "queued"
	StateRunning   TransferState = "running"
	StateCompleted TransferState = "completed"
	StateFailed    TransferState = "failed"
	StateCanceled  TransferState = "canceled"
)

// ConflictPolicy 定义目标文件已存在时的冲突处理策略
type ConflictPolicy string

const (
	ConflictOverwrite      ConflictPolicy = "overwrite"
	ConflictSkip           ConflictPolicy = "skip"
	ConflictRename         ConflictPolicy = "rename"
	ConflictOverwriteNewer ConflictPolicy = "overwrite_newer"
)

// DefaultPackThreshold 默认触发海量小文件远程打包快传的文件数阈值
const DefaultPackThreshold = 15

const (
	packResumeMaxSingleFileBytes  = 16 * 1024 * 1024 // 启用断点续传时，单文件超过 16MB 走逐文件续传
	packResumeMaxAvgFileBytes     = 2 * 1024 * 1024  // 启用断点续传时，平均文件大于 2MB 走逐文件续传
	packMaxAvgFileBytes           = 8 * 1024 * 1024  // 纯大文件目录直接走 64 并发 SFTP 流水线避免多余 gzip CPU
	defaultTransferNotifyInterval = 33 * time.Millisecond
)

// TransferOptions 控制传输冲突策略、断点续传、海量小文件打包快传、双端 SHA-256 校验与 SCP 回退
type TransferOptions struct {
	Conflict         ConflictPolicy `json:"conflict"`
	Resume           bool           `json:"resume"`
	PackSmallFiles   bool           `json:"packSmallFiles"`
	PackThreshold    int            `json:"packThreshold"`
	VerifySHA256     bool           `json:"verifySha256"`
	AllowSCPFallback bool           `json:"allowScpFallback"`
}

// DefaultTransferOptions 返回默认传输选项（启用自适应海量小文件打包快传）
func DefaultTransferOptions() TransferOptions {
	return TransferOptions{
		Conflict:         ConflictOverwrite,
		Resume:           false,
		PackSmallFiles:   true,
		PackThreshold:    DefaultPackThreshold,
		VerifySHA256:     false,
		AllowSCPFallback: true,
	}
}

func shouldPackUploadDir(fileCount int, totalBytes, maxFileBytes int64, remoteExists bool, opts TransferOptions) bool {
	if !opts.PackSmallFiles || opts.VerifySHA256 || fileCount < opts.PackThreshold {
		return false
	}
	if remoteExists && opts.Conflict != ConflictOverwrite {
		return false
	}
	if fileCount <= 0 {
		return false
	}
	avgBytes := totalBytes / int64(fileCount)
	if opts.Resume {
		if maxFileBytes > packResumeMaxSingleFileBytes || avgBytes > packResumeMaxAvgFileBytes {
			return false
		}
	}
	if avgBytes > packMaxAvgFileBytes && maxFileBytes > packResumeMaxSingleFileBytes {
		return false
	}
	return true
}

func hasLocalPartialFiles(localDir string) bool {
	found := false
	_ = filepath.WalkDir(localDir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".agentdeck.part") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func normalizeTransferOptions(opts TransferOptions) TransferOptions {
	switch opts.Conflict {
	case ConflictOverwrite, ConflictSkip, ConflictRename, ConflictOverwriteNewer:
	default:
		opts.Conflict = ConflictOverwrite
	}
	if opts.PackThreshold <= 0 {
		opts.PackThreshold = DefaultPackThreshold
	}
	return opts
}

// TransferItem 描述一条 SFTP 上传或下载任务及其进度
type TransferItem struct {
	ID              string            `json:"id"`
	HostID          string            `json:"hostId"`
	HostName        string            `json:"hostName"`
	DstHostID       string            `json:"dstHostId,omitempty"`
	DstHostName     string            `json:"dstHostName,omitempty"`
	Direction       TransferDirection `json:"direction"`
	LocalPath       string            `json:"localPath"`
	RemotePath      string            `json:"remotePath"`
	FileName        string            `json:"fileName"`
	TotalBytes      int64             `json:"totalBytes"`
	DoneBytes       int64             `json:"doneBytes"`
	SpeedBPS        int64             `json:"speedBps"`
	State           TransferState     `json:"state"`
	Error           string            `json:"error,omitempty"`
	TransportMode   string            `json:"transportMode,omitempty"`   // "sftp" | "scp"
	IntegrityStatus string            `json:"integrityStatus,omitempty"` // "verified" | "size_only" | ""
	VerifiedSHA256  string            `json:"verifiedSha256,omitempty"`
	StartedAt       time.Time         `json:"startedAt"`
	FinishedAt      time.Time         `json:"finishedAt"`
}

// Progress 返回 0.0~1.0 的传输进度
func (t TransferItem) Progress() float32 {
	if t.State == StateCompleted {
		return 1
	}
	if t.TotalBytes <= 0 {
		return 0
	}
	p := float32(t.DoneBytes) / float32(t.TotalBytes)
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

// TransferSpec 描述一条待批量入队的 SFTP 传输任务规格（调用方可在后台预检后通过 EnqueueBatch 零磁盘 I/O 一次性入队）
type TransferSpec struct {
	Lease      *sshcore.Lease
	DstLease   *sshcore.Lease
	Direction  TransferDirection
	LocalPath  string
	RemotePath string
	FileName   string
	TotalBytes int64
	Options    *TransferOptions // nil 时使用队列默认选项
}

type transferJob struct {
	item     TransferItem
	opts     TransferOptions
	lease    *sshcore.Lease
	dstLease *sshcore.Lease
	ctx      context.Context
	cancel   context.CancelFunc
}

// TransferQueue 提供带并发限制、实时速率、冲突策略、断点续传与打包快传能力的 SFTP 传输队列
type TransferQueue struct {
	mgr            *Manager
	sem            chan struct{}
	mu             sync.Mutex
	order          []string // 按入队时间正序尾部追加（O(1)），Snapshot() 倒序输出最新在前
	jobs           map[string]*transferJob
	pending        []*transferJob
	pendingHead    int
	activeWorkers  int
	runningWorkers int
	onChange       func()
	defaultOpts    TransferOptions

	rev            atomic.Uint64 // 单调队列版本号，用于 UI 侧 O(1) 快照缓存命中
	dirtyJobs      map[string]struct{}
	resetSnapshot  bool
	notifyInterval time.Duration // 变更通知合并窗口（默认 33ms / ~30Hz，空闲零常驻定时器）
	notifyDirty    bool
	notifyTimer    *time.Timer
	notifyTimerGen uint64
	notifyEmitting bool
	notifyFlushNow bool

	execJobFn func(ctx context.Context, job *transferJob) error // 包内单测快速执行钩子（生产恒为 nil）
}

// NewTransferQueue 创建传输队列（默认并发数 3）
func NewTransferQueue(mgr *Manager, maxConcurrent int) *TransferQueue {
	if maxConcurrent <= 0 {
		maxConcurrent = 3
	}
	return &TransferQueue{
		mgr:         mgr,
		sem:         make(chan struct{}, maxConcurrent),
		jobs:        map[string]*transferJob{},
		defaultOpts: DefaultTransferOptions(),
	}
}

// SetDefaultOptions 更新队列默认传输选项
func (q *TransferQueue) SetDefaultOptions(opts TransferOptions) {
	norm := normalizeTransferOptions(opts)
	q.mu.Lock()
	q.defaultOpts = norm
	q.mu.Unlock()
}

// DefaultOptions 返回当前队列默认传输选项
func (q *TransferQueue) DefaultOptions() TransferOptions {
	q.mu.Lock()
	defer q.mu.Unlock()
	return normalizeTransferOptions(q.defaultOpts)
}

// Revision 返回随每次队列状态或进度变更单调递增的版本号（无锁 O(1)）
func (q *TransferQueue) Revision() uint64 {
	if q == nil {
		return 0
	}
	return q.rev.Load()
}

// SetChangeHook 设置任务状态/进度变更回调（按 ~30Hz 合并窗口节流，队列归于空闲时立即送达终态）
func (q *TransferQueue) SetChangeHook(fn func()) {
	q.mu.Lock()
	q.onChange = fn
	if fn == nil {
		q.notifyDirty = false
		q.notifyFlushNow = false
		if q.notifyTimer != nil {
			q.notifyTimer.Stop()
			q.notifyTimer = nil
			q.notifyTimerGen++
		}
	}
	q.mu.Unlock()
}

func (q *TransferQueue) notifyIntervalDuration() time.Duration {
	if q.notifyInterval > 0 {
		return q.notifyInterval
	}
	return defaultTransferNotifyInterval
}

func (q *TransferQueue) emitChange(job *transferJob) {
	q.scheduleChange(false, job)
}

func (q *TransferQueue) emitChangeImmediate() {
	q.scheduleChange(true, nil)
}

func (q *TransferQueue) scheduleChange(immediate bool, job *transferJob) {
	q.mu.Lock()
	q.rev.Add(1)
	if job == nil {
		q.resetSnapshot = true
	} else if !q.resetSnapshot && q.jobs[job.item.ID] == job {
		if q.dirtyJobs == nil {
			q.dirtyJobs = make(map[string]struct{})
		}
		q.dirtyJobs[job.item.ID] = struct{}{}
	}
	if q.onChange == nil {
		q.notifyDirty = false
		q.notifyFlushNow = false
		if q.notifyTimer != nil {
			q.notifyTimer.Stop()
			q.notifyTimer = nil
			q.notifyTimerGen++
		}
		q.mu.Unlock()
		return
	}
	q.notifyDirty = true
	if !immediate {
		if !q.notifyEmitting && q.notifyTimer == nil {
			q.notifyTimerGen++
			gen := q.notifyTimerGen
			interval := q.notifyIntervalDuration()
			q.notifyTimer = time.AfterFunc(interval, func() {
				q.onNotifyTimer(gen)
			})
		}
		q.mu.Unlock()
		return
	}
	if q.notifyTimer != nil {
		q.notifyTimer.Stop()
		q.notifyTimer = nil
		q.notifyTimerGen++
	}
	if q.notifyEmitting {
		q.notifyFlushNow = true
		q.mu.Unlock()
		return
	}
	q.notifyEmitting = true
	q.mu.Unlock()

	q.runNotifyLoop()
}

func (q *TransferQueue) flushPendingChange() {
	q.mu.Lock()
	if q.notifyTimer != nil {
		q.notifyTimer.Stop()
		q.notifyTimer = nil
		q.notifyTimerGen++
	}
	if !q.notifyDirty || q.onChange == nil {
		q.notifyDirty = false
		q.notifyFlushNow = false
		q.mu.Unlock()
		return
	}
	if q.notifyEmitting {
		q.notifyFlushNow = true
		q.mu.Unlock()
		return
	}
	q.notifyEmitting = true
	q.mu.Unlock()

	q.runNotifyLoop()
}

func (q *TransferQueue) onNotifyTimer(gen uint64) {
	q.mu.Lock()
	if q.notifyTimerGen != gen {
		q.mu.Unlock()
		return
	}
	q.notifyTimer = nil
	if !q.notifyDirty || q.onChange == nil || q.notifyEmitting {
		q.mu.Unlock()
		return
	}
	q.notifyEmitting = true
	q.mu.Unlock()

	q.runNotifyLoop()
}

func (q *TransferQueue) runNotifyLoop() {
	for {
		q.mu.Lock()
		if !q.notifyDirty || q.onChange == nil {
			q.notifyDirty = false
			q.notifyFlushNow = false
			q.notifyEmitting = false
			q.mu.Unlock()
			return
		}
		q.notifyDirty = false
		q.notifyFlushNow = false
		cb := q.onChange
		q.mu.Unlock()

		cb()

		q.mu.Lock()
		if !q.notifyDirty || q.onChange == nil {
			q.notifyDirty = false
			q.notifyFlushNow = false
			q.notifyEmitting = false
			q.mu.Unlock()
			return
		}
		if q.notifyFlushNow {
			if q.notifyTimer != nil {
				q.notifyTimer.Stop()
				q.notifyTimer = nil
				q.notifyTimerGen++
			}
			q.mu.Unlock()
			continue
		}
		q.notifyEmitting = false
		if q.notifyTimer == nil {
			q.notifyTimerGen++
			gen := q.notifyTimerGen
			interval := q.notifyIntervalDuration()
			q.notifyTimer = time.AfterFunc(interval, func() {
				q.onNotifyTimer(gen)
			})
		}
		q.mu.Unlock()
		return
	}
}

// ResolveUploadRemoteTarget 计算上传本地路径到远端目录的目标远端路径与显示文件名（不执行磁盘 I/O）
func ResolveUploadRemoteTarget(localPath, remoteDir string) (fileName, remoteTarget string) {
	base := filepath.Base(localPath)
	dirClean := strings.TrimSpace(remoteDir)
	switch {
	case dirClean == "" || dirClean == "~":
		return base, "~/" + base
	case strings.HasPrefix(dirClean, "~/"):
		return base, "~/" + path.Join(strings.TrimPrefix(dirClean, "~/"), base)
	default:
		return base, path.Join(dirClean, base)
	}
}

// ResolveDownloadLocalTarget 计算下载远端路径到本地目录的目标本地路径与显示文件名
func ResolveDownloadLocalTarget(remotePath, localDir string) (fileName, localTarget string) {
	base := path.Base(remotePath)
	return base, filepath.Join(localDir, base)
}

// ResolveRemoteCopyTarget 计算跨机远端复制的目标路径与显示文件名
func ResolveRemoteCopyTarget(srcPath, dstDir string) (fileName, dstTarget string) {
	base := path.Base(strings.TrimRight(strings.TrimSpace(srcPath), "/"))
	if base == "" || base == "." || base == "/" {
		base = "item"
	}
	dirClean := strings.TrimSpace(dstDir)
	switch {
	case dirClean == "" || dirClean == "~":
		return base, "~/" + base
	case strings.HasPrefix(dirClean, "~/"):
		return base, "~/" + path.Join(strings.TrimPrefix(dirClean, "~/"), base)
	default:
		return base, path.Join(dirClean, base)
	}
}

// EnqueueBatch 单次加锁将多条预检通过的传输规格一次性批量插入队列，仅触发一次变更通知并按需调度有界 Worker
func (q *TransferQueue) EnqueueBatch(specs []TransferSpec) []*TransferItem {
	if q == nil || len(specs) == 0 {
		return nil
	}
	defOpts := q.DefaultOptions()
	now := time.Now()
	jobs := make([]*transferJob, 0, len(specs))
	items := make([]*TransferItem, 0, len(specs))

	for _, sp := range specs {
		if sp.Lease == nil || sp.Lease.IsClosed() {
			continue
		}
		if sp.Direction == DirectionRemoteCopy && (sp.DstLease == nil || sp.DstLease.IsClosed()) {
			continue
		}
		opts := defOpts
		if sp.Options != nil {
			opts = normalizeTransferOptions(*sp.Options)
		}
		dir := sp.Direction
		if dir == "" {
			dir = DirectionUpload
		}
		name := strings.TrimSpace(sp.FileName)
		if name == "" {
			switch dir {
			case DirectionDownload:
				name = path.Base(sp.RemotePath)
			case DirectionRemoteCopy:
				name = path.Base(strings.TrimRight(strings.TrimSpace(sp.LocalPath), "/"))
			default:
				name = filepath.Base(sp.LocalPath)
			}
		}
		id := "xfer-" + uuid.NewString()[:8]
		item := TransferItem{
			ID:         id,
			HostID:     sp.Lease.HostID,
			HostName:   sp.Lease.Profile.Name,
			Direction:  dir,
			LocalPath:  sp.LocalPath,
			RemotePath: sp.RemotePath,
			FileName:   name,
			TotalBytes: sp.TotalBytes,
			State:      StateQueued,
			StartedAt:  now,
		}
		if sp.DstLease != nil {
			item.DstHostID = sp.DstLease.HostID
			item.DstHostName = sp.DstLease.Profile.Name
		}
		ctx, cancel := context.WithCancel(context.Background())
		job := &transferJob{
			item:     item,
			opts:     opts,
			lease:    sp.Lease,
			dstLease: sp.DstLease,
			ctx:      ctx,
			cancel:   cancel,
		}
		jobs = append(jobs, job)
		itemCopy := item
		items = append(items, &itemCopy)
	}
	if len(jobs) == 0 {
		return nil
	}

	q.mu.Lock()
	if q.jobs == nil {
		q.jobs = make(map[string]*transferJob, len(jobs))
	}
	if cap(q.order)-len(q.order) < len(jobs) {
		nextOrder := make([]string, len(q.order), len(q.order)+len(jobs))
		copy(nextOrder, q.order)
		q.order = nextOrder
	}
	for _, job := range jobs {
		q.order = append(q.order, job.item.ID)
		q.jobs[job.item.ID] = job
		q.pending = append(q.pending, job)
	}
	q.mu.Unlock()

	q.emitChangeImmediate()

	q.mu.Lock()
	q.dispatchWorkersLocked()
	q.mu.Unlock()

	return items
}

// EnqueueUpload 将本地文件或目录加入上传队列（零阻塞入队：目录大小统计与 ~ 路径展开全部移交后台传输协程）
func (q *TransferQueue) EnqueueUpload(lease *sshcore.Lease, localPath, remoteDir string) (TransferItem, error) {
	return q.EnqueueUploadWithOptions(lease, localPath, remoteDir, q.DefaultOptions())
}

// EnqueueUploadWithOptions 使用指定选项将本地文件或目录加入上传队列
func (q *TransferQueue) EnqueueUploadWithOptions(lease *sshcore.Lease, localPath, remoteDir string, opts TransferOptions) (TransferItem, error) {
	if lease == nil || lease.IsClosed() {
		return TransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return TransferItem{}, i18n.NewError("t_err_sftp_read_local_failed", "Failed to read local file", nil, err)
	}
	base, remoteTarget := ResolveUploadRemoteTarget(localPath, remoteDir)
	total := int64(0)
	if !info.IsDir() {
		total = info.Size()
	}
	return q.enqueue(lease, DirectionUpload, localPath, remoteTarget, base, total, normalizeTransferOptions(opts)), nil
}

// EnqueueDownload 将远端文件或目录加入下载队列
func (q *TransferQueue) EnqueueDownload(lease *sshcore.Lease, remotePath, localDir string, totalBytes int64) (TransferItem, error) {
	return q.EnqueueDownloadWithOptions(lease, remotePath, localDir, totalBytes, q.DefaultOptions())
}

// EnqueueDownloadWithOptions 使用指定选项将远端文件或目录加入下载队列
func (q *TransferQueue) EnqueueDownloadWithOptions(lease *sshcore.Lease, remotePath, localDir string, totalBytes int64, opts TransferOptions) (TransferItem, error) {
	if lease == nil || lease.IsClosed() {
		return TransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	base, localTarget := ResolveDownloadLocalTarget(remotePath, localDir)
	return q.enqueue(lease, DirectionDownload, localTarget, remotePath, base, totalBytes, normalizeTransferOptions(opts)), nil
}

// EnqueueRemoteCopy 将远端到远端流式透传任务加入传输队列（不落本地大临时文件）
func (q *TransferQueue) EnqueueRemoteCopy(srcLease, dstLease *sshcore.Lease, srcPath, dstDir string, totalBytes int64) (TransferItem, error) {
	return q.EnqueueRemoteCopyWithOptions(srcLease, dstLease, srcPath, dstDir, totalBytes, q.DefaultOptions())
}

// EnqueueRemoteCopyWithOptions 使用指定选项将远端到远端流式透传任务加入传输队列
func (q *TransferQueue) EnqueueRemoteCopyWithOptions(srcLease, dstLease *sshcore.Lease, srcPath, dstDir string, totalBytes int64, opts TransferOptions) (TransferItem, error) {
	if srcLease == nil || srcLease.IsClosed() || dstLease == nil || dstLease.IsClosed() {
		return TransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	base, dstTarget := ResolveRemoteCopyTarget(srcPath, dstDir)
	normOpts := normalizeTransferOptions(opts)
	items := q.EnqueueBatch([]TransferSpec{{
		Lease:      srcLease,
		DstLease:   dstLease,
		Direction:  DirectionRemoteCopy,
		LocalPath:  srcPath,
		RemotePath: dstTarget,
		FileName:   base,
		TotalBytes: totalBytes,
		Options:    &normOpts,
	}})
	if len(items) == 0 {
		return TransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	return *items[0], nil
}

func (q *TransferQueue) enqueue(lease *sshcore.Lease, dir TransferDirection, localPath, remotePath, name string, total int64, opts TransferOptions) TransferItem {
	items := q.EnqueueBatch([]TransferSpec{{
		Lease:      lease,
		Direction:  dir,
		LocalPath:  localPath,
		RemotePath: remotePath,
		FileName:   name,
		TotalBytes: total,
		Options:    &opts,
	}})
	if len(items) == 0 {
		return TransferItem{}
	}
	return *items[0]
}

// Cancel 取消指定传输任务
func (q *TransferQueue) Cancel(id string) {
	canceled := false
	q.mu.Lock()
	job, ok := q.jobs[id]
	if ok && (job.item.State == StateQueued || job.item.State == StateRunning) {
		if job.cancel != nil {
			job.cancel()
		}
		job.item.State = StateCanceled
		job.item.FinishedAt = time.Now()
		canceled = true
	}
	q.mu.Unlock()
	if canceled {
		q.scheduleChange(true, job)
	}
}

// CancelAll 单次加锁批量取消所有排队或执行中的传输任务，并仅触发一次变更通知
func (q *TransferQueue) CancelAll() int {
	now := time.Now()
	canceled := 0
	q.mu.Lock()
	for _, job := range q.jobs {
		if job == nil || (job.item.State != StateQueued && job.item.State != StateRunning) {
			continue
		}
		if job.cancel != nil {
			job.cancel()
		}
		job.item.State = StateCanceled
		job.item.FinishedAt = now
		canceled++
	}
	q.pending = nil
	q.pendingHead = 0
	q.mu.Unlock()
	if canceled > 0 {
		q.emitChangeImmediate()
	}
	return canceled
}

// Retry 对失败或已取消的传输任务复用原参数与 Lease 重新入队执行
func (q *TransferQueue) Retry(id string) (TransferItem, error) {
	q.mu.Lock()
	job, ok := q.jobs[id]
	if !ok {
		q.mu.Unlock()
		return TransferItem{}, i18n.NewError("t_err_sftp_transfer_not_found", "Transfer task not found", nil, nil)
	}
	if job.item.State != StateFailed && job.item.State != StateCanceled {
		q.mu.Unlock()
		return TransferItem{}, i18n.NewError("t_err_sftp_transfer_not_retryable", "Only failed or canceled tasks can be retried", nil, nil)
	}
	if job.lease == nil || job.lease.IsClosed() {
		q.mu.Unlock()
		return TransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if job.item.Direction == DirectionRemoteCopy && (job.dstLease == nil || job.dstLease.IsClosed()) {
		q.mu.Unlock()
		return TransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	// 已取消尝试的 I/O 与清理可能尚在收尾，重试必须持有独立的进度和状态。
	job = &transferJob{item: job.item, opts: job.opts, lease: job.lease, dstLease: job.dstLease, ctx: ctx, cancel: cancel}
	job.item.State = StateQueued
	job.item.DoneBytes = 0
	job.item.SpeedBPS = 0
	job.item.Error = ""
	job.item.StartedAt = time.Now()
	job.item.FinishedAt = time.Time{}
	q.jobs[id] = job
	q.pending = append(q.pending, job)
	item := job.item
	q.mu.Unlock()

	q.scheduleChange(true, job)

	q.mu.Lock()
	q.dispatchWorkersLocked()
	q.mu.Unlock()
	return item, nil
}

// RetryAllFailed 批量重试队列中所有失败或已取消的任务（单次加锁合并通知），返回成功重新入队的任务数
func (q *TransferQueue) RetryAllFailed() int {
	now := time.Now()
	retried := 0

	q.mu.Lock()
	for i := len(q.order) - 1; i >= 0; i-- {
		id := q.order[i]
		job, ok := q.jobs[id]
		if !ok || (job.item.State != StateFailed && job.item.State != StateCanceled) {
			continue
		}
		if job.lease == nil || job.lease.IsClosed() {
			continue
		}
		if job.item.Direction == DirectionRemoteCopy && (job.dstLease == nil || job.dstLease.IsClosed()) {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		nextJob := &transferJob{item: job.item, opts: job.opts, lease: job.lease, dstLease: job.dstLease, ctx: ctx, cancel: cancel}
		nextJob.item.State = StateQueued
		nextJob.item.DoneBytes = 0
		nextJob.item.SpeedBPS = 0
		nextJob.item.Error = ""
		nextJob.item.StartedAt = now
		nextJob.item.FinishedAt = time.Time{}
		q.jobs[id] = nextJob
		q.pending = append(q.pending, nextJob)
		retried++
	}
	q.mu.Unlock()

	if retried > 0 {
		q.emitChangeImmediate()
		q.mu.Lock()
		q.dispatchWorkersLocked()
		q.mu.Unlock()
	}
	return retried
}

// ClearFinished 清理已完成/已取消/失败的历史记录
func (q *TransferQueue) ClearFinished() {
	q.mu.Lock()
	kept := make([]string, 0, len(q.order))
	for _, id := range q.order {
		j := q.jobs[id]
		if j != nil && (j.item.State == StateQueued || j.item.State == StateRunning) {
			kept = append(kept, id)
		} else {
			delete(q.jobs, id)
		}
	}
	q.order = kept
	q.mu.Unlock()
	q.emitChangeImmediate()
}

// SnapshotWithRevision 在同一把锁下原子返回最新倒序任务快照与对应的单调版本号
func (q *TransferQueue) SnapshotWithRevision() ([]TransferItem, uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.snapshotLocked(), q.rev.Load()
}

// TakeChanges is consumed by the single change hook. Only structural or
// bulk operations replace the order; other notifications contain changed IDs.
func (q *TransferQueue) TakeChanges() (items []TransferItem, reset bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.resetSnapshot {
		items = q.snapshotLocked()
		reset = true
		q.resetSnapshot = false
	} else {
		items = make([]TransferItem, 0, len(q.dirtyJobs))
		for id := range q.dirtyJobs {
			if job := q.jobs[id]; job != nil {
				items = append(items, job.item)
			}
		}
	}
	clear(q.dirtyJobs)
	return items, reset
}

func (q *TransferQueue) snapshotLocked() []TransferItem {
	out := make([]TransferItem, 0, len(q.order))
	for i := len(q.order) - 1; i >= 0; i-- {
		if j, ok := q.jobs[q.order[i]]; ok {
			out = append(out, j.item)
		}
	}
	return out
}

// Snapshot 返回按最新倒序排列的任务快照
func (q *TransferQueue) Snapshot() []TransferItem {
	snap, _ := q.SnapshotWithRevision()
	return snap
}

func (q *TransferQueue) dispatchWorkersLocked() {
	maxWorkers := cap(q.sem)
	if maxWorkers <= 0 {
		maxWorkers = 1
	}
	avail := len(q.pending) - q.pendingHead
	for q.activeWorkers < maxWorkers && (q.activeWorkers-q.runningWorkers) < avail {
		q.activeWorkers++
		go q.workerLoop()
	}
}

func (q *TransferQueue) workerLoop() {
	defer func() {
		q.mu.Lock()
		q.activeWorkers--
		if q.pendingHead < len(q.pending) {
			q.dispatchWorkersLocked()
		}
		q.mu.Unlock()
	}()

	for {
		q.sem <- struct{}{}

		q.mu.Lock()
		var job *transferJob
		for q.pendingHead < len(q.pending) {
			cand := q.pending[q.pendingHead]
			q.pending[q.pendingHead] = nil
			q.pendingHead++
			if cand == nil || (cand.ctx != nil && cand.ctx.Err() != nil) || cand.item.State == StateCanceled {
				continue
			}
			job = cand
			break
		}
		if q.pendingHead >= len(q.pending) {
			q.pending = nil
			q.pendingHead = 0
		} else if q.pendingHead > 64 && q.pendingHead*2 >= len(q.pending) {
			rem := len(q.pending) - q.pendingHead
			copy(q.pending, q.pending[q.pendingHead:])
			clear(q.pending[rem:])
			q.pending = q.pending[:rem]
			q.pendingHead = 0
		}
		if job == nil {
			drained := q.runningWorkers == 0 && q.pendingHead >= len(q.pending) && q.notifyDirty
			q.mu.Unlock()
			<-q.sem
			if drained {
				q.flushPendingChange()
			}
			return
		}
		q.runningWorkers++
		q.mu.Unlock()

		q.executeJob(job)

		q.mu.Lock()
		q.runningWorkers--
		drained := q.runningWorkers == 0 && q.pendingHead >= len(q.pending) && q.notifyDirty
		q.mu.Unlock()
		<-q.sem
		if drained {
			q.flushPendingChange()
		}
	}
}

func (q *TransferQueue) executeJob(job *transferJob) {
	ctx := job.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}

	q.mu.Lock()
	if job.item.State == StateCanceled {
		q.mu.Unlock()
		return
	}
	job.item.State = StateRunning
	job.item.StartedAt = time.Now()
	dir := job.item.Direction
	localPath := job.item.LocalPath
	remotePath := job.item.RemotePath
	execFn := q.execJobFn
	q.mu.Unlock()
	q.emitChange(job)

	var err error
	if execFn != nil {
		err = execFn(ctx, job)
	} else {
		switch dir {
		case DirectionUpload:
			err = q.execUpload(ctx, job, localPath, remotePath)
		case DirectionRemoteCopy:
			err = q.execRemoteCopy(ctx, job, localPath, remotePath)
		default:
			err = q.execDownload(ctx, job, remotePath, localPath)
		}
	}

	q.mu.Lock()
	job.item.FinishedAt = time.Now()
	job.item.SpeedBPS = 0
	if ctx.Err() != nil {
		job.item.State = StateCanceled
	} else if err != nil {
		job.item.State = StateFailed
		job.item.Error = err.Error()
	} else {
		job.item.State = StateCompleted
		if job.item.TotalBytes > 0 {
			job.item.DoneBytes = job.item.TotalBytes
		}
	}
	q.mu.Unlock()
	q.emitChange(job)
}

func (q *TransferQueue) addDoneBytes(job *transferJob, delta int64) {
	if delta <= 0 {
		return
	}
	q.mu.Lock()
	job.item.DoneBytes += delta
	q.mu.Unlock()
	q.emitChange(job)
}

type conflictAction int

const (
	conflictActionWrite conflictAction = iota
	conflictActionSkip
	conflictActionRename
)

// evaluateConflict 根据冲突策略与源/目标修改时间判定写入行为
func evaluateConflict(policy ConflictPolicy, dstExists bool, srcMtime, dstMtime time.Time) conflictAction {
	if !dstExists {
		return conflictActionWrite
	}
	switch policy {
	case ConflictSkip:
		return conflictActionSkip
	case ConflictRename:
		return conflictActionRename
	case ConflictOverwriteNewer:
		if !srcMtime.After(dstMtime) {
			return conflictActionSkip
		}
		return conflictActionWrite
	default:
		return conflictActionWrite
	}
}

// splitFileNameStemExt 拆分文件名主干与后缀（保留隐藏文件如 .env 不误拆为空主干）
func splitFileNameStemExt(name string) (string, string) {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		return name, ""
	}
	return stem, ext
}

// formatRenamedFileName 生成冲突重命名后的文件名（name_1.ext）
func formatRenamedFileName(name string, index int) string {
	stem, ext := splitFileNameStemExt(name)
	return fmt.Sprintf("%s_%d%s", stem, index, ext)
}

func findUniqueRemotePath(cli *sftp.Client, target string) (string, error) {
	dir := path.Dir(target)
	base := path.Base(target)
	for i := 1; i <= 10000; i++ {
		cand := path.Join(dir, formatRenamedFileName(base, i))
		_, err := cli.Stat(cand)
		if errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", i18n.NewError("t_err_sftp_rename_exhausted", "Unable to generate a unique destination filename", nil, nil)
}

func findUniqueLocalPath(target string) (string, error) {
	dir := filepath.Dir(target)
	base := filepath.Base(target)
	for i := 1; i <= 10000; i++ {
		cand := filepath.Join(dir, formatRenamedFileName(base, i))
		_, err := os.Stat(cand)
		if errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", i18n.NewError("t_err_sftp_rename_exhausted", "Unable to generate a unique destination filename", nil, nil)
}

func (q *TransferQueue) recordIntegrityResult(job *transferJob, status, digest string, singleFileTask bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if singleFileTask {
		job.item.IntegrityStatus = status
		job.item.VerifiedSHA256 = digest
		return
	}
	if job.item.IntegrityStatus == "" {
		job.item.IntegrityStatus = status
	} else if status == IntegritySizeOnly {
		job.item.IntegrityStatus = IntegritySizeOnly
	}
	if job.item.VerifiedSHA256 == "" {
		job.item.VerifiedSHA256 = digest
	}
}

func (q *TransferQueue) execUpload(ctx context.Context, job *transferJob, localPath, remotePath string) error {
	cli, home, _, err := q.mgr.OpenTransferClient(ctx, job.lease)
	if err != nil {
		if job.opts.AllowSCPFallback && IsSFTPSubsystemUnavailable(err) {
			if fi, serr := os.Stat(localPath); serr == nil && !fi.IsDir() {
				q.mu.Lock()
				job.item.TransportMode = "scp"
				if job.item.TotalBytes <= 0 {
					job.item.TotalBytes = fi.Size()
				}
				q.mu.Unlock()
				q.emitChange(job)

				// SCP 回退前严格执行冲突策略判定（跳过、自动改名、仅覆盖较旧文件）
				if job.opts.Conflict != ConflictOverwrite {
					st, stErr := statRemoteFilePOSIX(ctx, job.lease, remotePath)
					if stErr != nil {
						return stErr
					}
					if !st.known {
						return fmt.Errorf("remote host does not support conflict inspection over SCP")
					}
					switch evaluateConflict(job.opts.Conflict, st.exists && !st.isDir, fi.ModTime(), st.modTime) {
					case conflictActionSkip:
						q.addDoneBytes(job, fi.Size())
						return nil
					case conflictActionRename:
						renamed, rerr := findUniqueRemotePathPOSIX(ctx, job.lease, remotePath)
						if rerr != nil {
							return rerr
						}
						remotePath = renamed
						q.mu.Lock()
						job.item.RemotePath = remotePath
						job.item.FileName = path.Base(remotePath)
						q.mu.Unlock()
						q.emitChange(job)
					}
				}

				progressCb := func(done, total int64) {
					q.mu.Lock()
					job.item.DoneBytes = done
					if total > 0 {
						job.item.TotalBytes = total
					}
					q.mu.Unlock()
					q.emitChange(job)
				}

				// SCP always stages before replacing the destination, even when digest verification is off.
				tmpRemote := buildSCPRemoteTempPath(remotePath, job.item.ID)
				committed := false
				defer func() {
					if !committed {
						cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_ = removeRemoteFilePOSIX(cleanCtx, job.lease, tmpRemote)
					}
				}()
				localHex, scpErr := SCPUploadFile(ctx, job.lease, localPath, tmpRemote, progressCb)
				if scpErr != nil {
					return scpErr
				}
				status, digest := "", ""
				if job.opts.VerifySHA256 {
					var verifyErr error
					status, digest, verifyErr = VerifyDualEndSHA256(ctx, job.lease, localPath, tmpRemote, localHex)
					if verifyErr != nil {
						return verifyErr
					}
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := moveRemoteFilePOSIX(ctx, job.lease, tmpRemote, remotePath); err != nil {
					return err
				}
				committed = true
				if status != "" {
					q.recordIntegrityResult(job, status, digest, true)
				}
				return nil
			}
		}
		return err
	}
	defer func() { _ = cli.Close() }()
	q.mu.Lock()
	job.item.TransportMode = "sftp"
	q.mu.Unlock()
	remotePath = ResolvePath(remotePath, home)
	q.mu.Lock()
	job.item.RemotePath = remotePath
	q.mu.Unlock()

	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		q.mu.Lock()
		if job.item.TotalBytes <= 0 {
			job.item.TotalBytes = info.Size()
		}
		q.mu.Unlock()
		return q.uploadSingleFile(ctx, cli, job, localPath, remotePath, true)
	}

	// 在后台工作协程中统计目录总字节数、文件数与最大单文件体积，彻底避免 UI 主线程遍历阻塞
	dirTotal, fileCount, maxFileBytes := calcLocalDirStatsFull(localPath)
	q.mu.Lock()
	job.item.TotalBytes = dirTotal
	q.mu.Unlock()
	q.emitChange(job)

	// 达到小文件数量阈值且满足策略/断点续传安全条件时，自动尝试远程打包快传，失败则无缝回退逐文件 SFTP
	if job.opts.PackSmallFiles && fileCount >= job.opts.PackThreshold {
		_, rStatErr := cli.Stat(remotePath)
		remoteExists := rStatErr == nil
		if shouldPackUploadDir(fileCount, dirTotal, maxFileBytes, remoteExists, job.opts) {
			lastEmit := time.Now()
			packErr := PackAndUploadDir(ctx, job.lease, localPath, remotePath, func(done, total int64) {
				now := time.Now()
				q.mu.Lock()
				job.item.DoneBytes = done
				if total > 0 {
					job.item.TotalBytes = total
				}
				shouldEmit := now.Sub(lastEmit) >= 200*time.Millisecond
				if shouldEmit {
					lastEmit = now
				}
				q.mu.Unlock()
				if shouldEmit {
					q.emitChange(job)
				}
			})
			if packErr == nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// 回退逐文件上传前复位已累计进度，确保进度条准确
			q.mu.Lock()
			job.item.DoneBytes = 0
			q.mu.Unlock()
			q.emitChange(job)
		}
	}

	createdDirs := make(map[string]bool, 32)
	return filepath.Walk(localPath, func(p string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(localPath, p)
		if err != nil {
			return err
		}
		rTarget := remotePath
		if rel != "." {
			rTarget = path.Join(remotePath, filepath.ToSlash(rel))
		}
		if fi.IsDir() {
			if createdDirs[rTarget] {
				return nil
			}
			if err := cli.MkdirAll(rTarget); err != nil {
				return err
			}
			createdDirs[rTarget] = true
			return nil
		}
		return q.uploadSingleFileWithDirCache(ctx, cli, job, p, rTarget, false, createdDirs)
	})
}

func (q *TransferQueue) uploadSingleFile(ctx context.Context, cli *sftp.Client, job *transferJob, localPath, remotePath string, singleFileTask bool) error {
	return q.uploadSingleFileWithDirCache(ctx, cli, job, localPath, remotePath, singleFileTask, nil)
}

func (q *TransferQueue) uploadSingleFileWithDirCache(ctx context.Context, cli *sftp.Client, job *transferJob, localPath, remotePath string, singleFileTask bool, createdDirs map[string]bool) error {
	srcInfo, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if parent := path.Dir(remotePath); parent != "" && parent != "/" && parent != "." {
		if createdDirs == nil || !createdDirs[parent] {
			if mkErr := cli.MkdirAll(parent); mkErr == nil && createdDirs != nil {
				createdDirs[parent] = true
			}
		}
	}

	var dstInfo fs.FileInfo
	var dstModTime time.Time
	dstExists := false
	if st, serr := cli.Stat(remotePath); serr == nil && !st.IsDir() {
		dstInfo = st
		dstModTime = st.ModTime()
		dstExists = true
	}

	switch evaluateConflict(job.opts.Conflict, dstExists, srcInfo.ModTime(), dstModTime) {
	case conflictActionSkip:
		q.addDoneBytes(job, srcInfo.Size())
		return nil
	case conflictActionRename:
		renamed, rerr := findUniqueRemotePath(cli, remotePath)
		if rerr != nil {
			return rerr
		}
		remotePath = renamed
		dstInfo = nil
		dstExists = false
		if singleFileTask {
			q.mu.Lock()
			job.item.RemotePath = remotePath
			job.item.FileName = path.Base(remotePath)
			q.mu.Unlock()
			q.emitChange(job)
		}
	}

	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	// 断点续传：目标已存在且小于源文件（且未触发 skip/rename）
	// 优先使用远端单 RTT 前缀 SHA-256 校验 [0, offset) 字节一致；若远端不支持 exec/head/sha256，平滑回退流式前缀比对
	if job.opts.Resume && dstExists && dstInfo != nil && dstInfo.Size() > 0 && dstInfo.Size() < srcInfo.Size() {
		offset := dstInfo.Size()
		prefixMatched := false
		remoteHex, avail, herr := ComputeRemotePrefixSHA256(ctx, job.lease, remotePath, offset)
		if herr != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if avail {
			localHex, lerr := ComputeLocalPrefixSHA256(ctx, src, offset)
			if lerr != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			prefixMatched = lerr == nil && strings.EqualFold(localHex, remoteHex)
		} else {
			if verifyDst, verr := cli.Open(remotePath); verr == nil {
				matched, merr := verifyReaderPrefixMatch(ctx, src, verifyDst, offset)
				_ = verifyDst.Close()
				if merr != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				prefixMatched = merr == nil && matched
			}
		}
		if prefixMatched {
			if _, err := src.Seek(offset, io.SeekStart); err != nil {
				return err
			}
			tmpRemote := remoteUploadTempPath(remotePath)
			dst, err := stageRemotePrefix(ctx, job.lease, cli, remotePath, tmpRemote, offset)
			if err != nil {
				return err
			}
			q.addDoneBytes(job, offset)
			if err := q.copyWithProgress(ctx, job, dst, src); err != nil {
				canceled := ctx.Err() != nil
				_ = dst.Close()
				q.cleanupRemoteTempCancelAware(cli, job.lease, tmpRemote, canceled)
				return err
			}
			if err := dst.Close(); err != nil {
				_ = cli.Remove(tmpRemote)
				return err
			}
			if dstInfo.Mode().Perm() != 0 {
				_ = cli.Chmod(tmpRemote, dstInfo.Mode().Perm())
			}
			status, digest := "", ""
			if job.opts.VerifySHA256 {
				var verifyErr error
				status, digest, verifyErr = VerifyDualEndSHA256(ctx, job.lease, localPath, tmpRemote, "")
				if verifyErr != nil {
					_ = cli.Remove(tmpRemote)
					return verifyErr
				}
			}
			if err := ctx.Err(); err != nil {
				_ = cli.Remove(tmpRemote)
				return err
			}
			if err := safeReplaceRemoteFile(cli, tmpRemote, remotePath, true); err != nil {
				return err
			}
			if status != "" {
				q.recordIntegrityResult(job, status, digest, singleFileTask)
			}
			_ = cli.Chtimes(remotePath, time.Now(), srcInfo.ModTime())
			return nil
		}
		// 前缀不一致或校验读取失败：复位源文件偏移量，回退安全全量原子替换
		if _, serr := src.Seek(0, io.SeekStart); serr != nil {
			return serr
		}
	}

	// 非断点续传模式采用同目录临时文件 + PosixRename 原子替换，防止半写损坏并确保失败自动清理
	tmpRemote := remoteUploadTempPath(remotePath)
	cleanupTmp := func() {
		_ = cli.Remove(tmpRemote)
	}
	dst, err := cli.Create(tmpRemote)
	if err != nil {
		return err
	}
	var uploadHasher hash.Hash
	if job.opts.VerifySHA256 {
		uploadHasher = sha256.New()
	}
	if err := q.copyWithProgressAndHash(ctx, job, dst, src, uploadHasher); err != nil {
		canceled := ctx.Err() != nil
		_ = dst.Close()
		q.cleanupRemoteTempCancelAware(cli, job.lease, tmpRemote, canceled)
		return err
	}
	if err := dst.Close(); err != nil {
		cleanupTmp()
		return err
	}
	if dstExists && dstInfo != nil && dstInfo.Mode().Perm() != 0 {
		_ = cli.Chmod(tmpRemote, dstInfo.Mode().Perm())
	}
	if job.opts.VerifySHA256 {
		knownLocal := ""
		if uploadHasher != nil {
			knownLocal = hex.EncodeToString(uploadHasher.Sum(nil))
		}
		status, dig, verr := VerifyDualEndSHA256(ctx, job.lease, localPath, tmpRemote, knownLocal)
		if verr != nil {
			cleanupTmp()
			return verr
		}
		q.recordIntegrityResult(job, status, dig, singleFileTask)
	}
	if err := safeReplaceRemoteFile(cli, tmpRemote, remotePath, dstExists); err != nil {
		return err
	}
	_ = cli.Chtimes(remotePath, time.Now(), srcInfo.ModTime())
	return nil
}

func (q *TransferQueue) execRemoteCopy(ctx context.Context, job *transferJob, srcPath, dstPath string) error {
	start := time.Now()
	lastEmit := time.Now()
	return copyRemoteToRemoteWithOptions(ctx, q.mgr, job.lease, srcPath, job.dstLease, dstPath, job.opts, func(done, total int64) {
		now := time.Now()
		elapsed := now.Sub(start).Seconds()
		speed := int64(0)
		if elapsed > 0.05 {
			speed = int64(float64(done) / elapsed)
		}
		q.mu.Lock()
		job.item.DoneBytes = done
		if total > 0 {
			job.item.TotalBytes = total
		}
		job.item.SpeedBPS = speed
		q.mu.Unlock()
		if now.Sub(lastEmit) >= 120*time.Millisecond || (total > 0 && done >= total) {
			lastEmit = now
			q.emitChange(job)
		}
	}, func(finalDst string) {
		if finalDst == "" {
			return
		}
		q.mu.Lock()
		job.item.RemotePath = finalDst
		job.item.FileName = path.Base(finalDst)
		q.mu.Unlock()
		q.emitChange(job)
	}, func(status, dig string, singleFile bool) {
		q.recordIntegrityResult(job, status, dig, singleFile)
	})
}

func (q *TransferQueue) execDownload(ctx context.Context, job *transferJob, remotePath, localPath string) error {
	cli, home, _, err := q.mgr.OpenTransferClient(ctx, job.lease)
	if err != nil {
		if job.opts.AllowSCPFallback && IsSFTPSubsystemUnavailable(err) {
			q.mu.Lock()
			job.item.TransportMode = "scp"
			q.mu.Unlock()
			q.emitChange(job)

			// SCP 回退下载前执行本地冲突策略判定
			var dstModTime time.Time
			dstExists := false
			if st, serr := os.Stat(localPath); serr == nil && !st.IsDir() {
				dstModTime = st.ModTime()
				dstExists = true
			}
			if dstExists && job.opts.Conflict != ConflictOverwrite {
				var srcModTime time.Time
				var remoteSize int64
				if job.opts.Conflict == ConflictOverwriteNewer {
					rst, rstErr := statRemoteFilePOSIX(ctx, job.lease, remotePath)
					if rstErr != nil {
						return rstErr
					}
					if !rst.known {
						return fmt.Errorf("remote host does not support conflict inspection over SCP")
					}
					srcModTime = rst.modTime
					remoteSize = rst.size
				}
				switch evaluateConflict(job.opts.Conflict, dstExists, srcModTime, dstModTime) {
				case conflictActionSkip:
					if remoteSize > 0 {
						q.addDoneBytes(job, remoteSize)
					}
					return nil
				case conflictActionRename:
					renamed, rerr := findUniqueLocalPath(localPath)
					if rerr != nil {
						return rerr
					}
					localPath = renamed
					q.mu.Lock()
					job.item.LocalPath = localPath
					job.item.FileName = filepath.Base(localPath)
					q.mu.Unlock()
					q.emitChange(job)
				}
			}

			// 先下载至本地临时分片文件，完成 SHA-256 校验后再原子替换最终目标，严防校验失败损毁原文件
			tmpLocal := localPath + ".agentdeck.scp." + job.item.ID + ".part"
			localHex, totalSz, fileMode, scpErr := scpDownloadToTemp(ctx, job.lease, remotePath, tmpLocal, func(done, total int64) {
				q.mu.Lock()
				job.item.DoneBytes = done
				if total > 0 {
					job.item.TotalBytes = total
				}
				q.mu.Unlock()
				q.emitChange(job)
			})
			if scpErr != nil {
				_ = os.Remove(tmpLocal)
				return scpErr
			}
			q.mu.Lock()
			if totalSz > 0 {
				job.item.TotalBytes = totalSz
				job.item.DoneBytes = totalSz
			}
			q.mu.Unlock()
			if job.opts.VerifySHA256 {
				status, dig, verr := VerifyDualEndSHA256(ctx, job.lease, tmpLocal, remotePath, localHex)
				if verr != nil {
					_ = os.Remove(tmpLocal)
					return verr
				}
				q.recordIntegrityResult(job, status, dig, true)
			}
			if fileMode != 0 {
				_ = os.Chmod(tmpLocal, fileMode)
			}
			if err := replaceLocalFileAtomic(tmpLocal, localPath); err != nil {
				_ = os.Remove(tmpLocal)
				return err
			}
			return nil
		}
		return err
	}
	defer func() { _ = cli.Close() }()
	q.mu.Lock()
	job.item.TransportMode = "sftp"
	q.mu.Unlock()
	remotePath = ResolvePath(remotePath, home)
	q.mu.Lock()
	job.item.RemotePath = remotePath
	q.mu.Unlock()
	info, err := cli.Stat(remotePath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		q.mu.Lock()
		if job.item.TotalBytes <= 0 {
			job.item.TotalBytes = info.Size()
		}
		q.mu.Unlock()
		return q.downloadSingleFile(ctx, cli, job, remotePath, localPath, true)
	}

	// 达到小文件数量阈值且满足策略/断点续传安全条件时，自动尝试远程打包快传，失败则无缝回退递归 SFTP（开启 SHA-256 校验时跳过打包以确保逐文件校验）
	if job.opts.PackSmallFiles && !job.opts.VerifySHA256 {
		_, lStatErr := os.Stat(localPath)
		localExists := lStatErr == nil
		canPack := (job.opts.Conflict == ConflictOverwrite || !localExists) && !(job.opts.Resume && localExists && hasLocalPartialFiles(localPath))
		if canPack {
			if countRemoteDirFilesAtLeast(ctx, job.lease, cli, remotePath, job.opts.PackThreshold) {
				lastEmit := time.Now()
				packErr := PackAndDownloadDir(ctx, job.lease, remotePath, localPath, func(done, total int64) {
					now := time.Now()
					q.mu.Lock()
					job.item.DoneBytes = done
					if total > 0 && job.item.TotalBytes < total {
						job.item.TotalBytes = total
					}
					shouldEmit := now.Sub(lastEmit) >= 200*time.Millisecond
					if shouldEmit {
						lastEmit = now
					}
					q.mu.Unlock()
					if shouldEmit {
						q.emitChange(job)
					}
				})
				if packErr == nil {
					q.mu.Lock()
					if job.item.TotalBytes < job.item.DoneBytes {
						job.item.TotalBytes = job.item.DoneBytes
					}
					q.mu.Unlock()
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				q.mu.Lock()
				job.item.DoneBytes = 0
				q.mu.Unlock()
				q.emitChange(job)
			}
		}
	}

	return q.downloadDirRecursive(ctx, cli, job, remotePath, localPath)
}

func (q *TransferQueue) downloadDirRecursive(ctx context.Context, cli *sftp.Client, job *transferJob, remoteDir, localDir string) error {
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return err
	}
	entries, err := cli.ReadDir(remoteDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := e.Name()
		if name == "." || name == ".." {
			continue
		}
		rChild := path.Join(remoteDir, name)
		lChild := filepath.Join(localDir, name)
		if e.IsDir() {
			if err := q.downloadDirRecursive(ctx, cli, job, rChild, lChild); err != nil {
				return err
			}
		} else {
			q.mu.Lock()
			job.item.TotalBytes += e.Size()
			q.mu.Unlock()
			if err := q.downloadSingleFile(ctx, cli, job, rChild, lChild, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *TransferQueue) downloadSingleFile(ctx context.Context, cli *sftp.Client, job *transferJob, remotePath, localPath string, singleFileTask bool) error {
	srcInfo, err := cli.Stat(remotePath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}

	var dstInfo fs.FileInfo
	var dstModTime time.Time
	dstExists := false
	if st, serr := os.Stat(localPath); serr == nil && !st.IsDir() {
		dstInfo = st
		dstModTime = st.ModTime()
		dstExists = true
	}

	switch evaluateConflict(job.opts.Conflict, dstExists, srcInfo.ModTime(), dstModTime) {
	case conflictActionSkip:
		q.addDoneBytes(job, srcInfo.Size())
		return nil
	case conflictActionRename:
		renamed, rerr := findUniqueLocalPath(localPath)
		if rerr != nil {
			return rerr
		}
		localPath = renamed
		dstInfo = nil
		dstExists = false
		if singleFileTask {
			q.mu.Lock()
			job.item.LocalPath = localPath
			job.item.FileName = filepath.Base(localPath)
			q.mu.Unlock()
			q.emitChange(job)
		}
	}

	src, err := cli.Open(remotePath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	tmpLocal := localPath + ".agentdeck.part"

	if job.opts.Resume {
		// 优先续传残留的 .agentdeck.part 临时文件（优先远端单 RTT 前缀 SHA-256 校验，失败回退流式比对）
		if partInfo, perr := os.Stat(tmpLocal); perr == nil && !partInfo.IsDir() && partInfo.Size() > 0 && partInfo.Size() < srcInfo.Size() {
			offset := partInfo.Size()
			prefixMatched := false
			remoteHex, avail, herr := ComputeRemotePrefixSHA256(ctx, job.lease, remotePath, offset)
			if herr != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if avail {
				if verifyPart, verr := os.Open(tmpLocal); verr == nil {
					localHex, lerr := ComputeLocalPrefixSHA256(ctx, verifyPart, offset)
					_ = verifyPart.Close()
					if lerr != nil && ctx.Err() != nil {
						return ctx.Err()
					}
					prefixMatched = lerr == nil && strings.EqualFold(localHex, remoteHex)
				}
			} else if verifyPart, verr := os.Open(tmpLocal); verr == nil {
				matched, merr := verifyReaderPrefixMatch(ctx, src, verifyPart, offset)
				_ = verifyPart.Close()
				if merr != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				prefixMatched = merr == nil && matched
			}
			if prefixMatched {
				if _, serr := src.Seek(offset, io.SeekStart); serr != nil {
					return serr
				}
				dst, oerr := os.OpenFile(tmpLocal, os.O_WRONLY, 0o644)
				if oerr != nil {
					return oerr
				}
				if _, serr := dst.Seek(offset, io.SeekStart); serr != nil {
					_ = dst.Close()
					return serr
				}
				q.addDoneBytes(job, offset)
				if cerr := q.copyWithProgress(ctx, job, dst, src); cerr != nil {
					_ = dst.Close()
					return cerr
				}
				if cerr := dst.Close(); cerr != nil {
					return cerr
				}
				if job.opts.VerifySHA256 {
					status, dig, verr := VerifyDualEndSHA256(ctx, job.lease, tmpLocal, remotePath, "")
					if verr != nil {
						_ = os.Remove(tmpLocal)
						return verr
					}
					q.recordIntegrityResult(job, status, dig, singleFileTask)
				}
				if rerr := replaceLocalFileAtomic(tmpLocal, localPath); rerr != nil {
					return rerr
				}
				_ = os.Chtimes(localPath, time.Now(), srcInfo.ModTime())
				return nil
			}
			// 残留 .agentdeck.part 前缀不匹配：清理过期分片并复位远端流
			_ = os.Remove(tmpLocal)
			if _, serr := src.Seek(0, io.SeekStart); serr != nil {
				return serr
			}
		}
		// 若本地目标文件已存在且小于源文件大小，校验前缀一致后从已有长度续传；否则回退全量覆盖
		if dstExists && dstInfo != nil && dstInfo.Size() > 0 && dstInfo.Size() < srcInfo.Size() {
			offset := dstInfo.Size()
			prefixMatched := false
			remoteHex, avail, herr := ComputeRemotePrefixSHA256(ctx, job.lease, remotePath, offset)
			if herr != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if avail {
				if verifyDst, verr := os.Open(localPath); verr == nil {
					localHex, lerr := ComputeLocalPrefixSHA256(ctx, verifyDst, offset)
					_ = verifyDst.Close()
					if lerr != nil && ctx.Err() != nil {
						return ctx.Err()
					}
					prefixMatched = lerr == nil && strings.EqualFold(localHex, remoteHex)
				}
			} else if verifyDst, verr := os.Open(localPath); verr == nil {
				matched, merr := verifyReaderPrefixMatch(ctx, src, verifyDst, offset)
				_ = verifyDst.Close()
				if merr != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				prefixMatched = merr == nil && matched
			}
			if prefixMatched {
				if _, serr := src.Seek(offset, io.SeekStart); serr != nil {
					return serr
				}
				// 开启 SHA-256 校验时避免原地改写既有目标文件：先在临时文件拼接前缀与尾段，校验通过后再原子提交
				if job.opts.VerifySHA256 {
					existingFile, oerr := os.Open(localPath)
					if oerr != nil {
						return oerr
					}
					dst, cerr := os.Create(tmpLocal)
					if cerr != nil {
						_ = existingFile.Close()
						return cerr
					}
					resumeHasher := sha256.New()
					if _, cperr := io.CopyN(io.MultiWriter(dst, resumeHasher), existingFile, offset); cperr != nil {
						_ = existingFile.Close()
						_ = dst.Close()
						_ = os.Remove(tmpLocal)
						return cperr
					}
					_ = existingFile.Close()
					q.addDoneBytes(job, offset)
					if cerr := q.copyWithProgressAndHash(ctx, job, dst, src, resumeHasher); cerr != nil {
						_ = dst.Close()
						_ = os.Remove(tmpLocal)
						return cerr
					}
					if cerr := dst.Close(); cerr != nil {
						_ = os.Remove(tmpLocal)
						return cerr
					}
					knownLocal := hex.EncodeToString(resumeHasher.Sum(nil))
					status, dig, verr := VerifyDualEndSHA256(ctx, job.lease, tmpLocal, remotePath, knownLocal)
					if verr != nil {
						_ = os.Remove(tmpLocal)
						return verr
					}
					q.recordIntegrityResult(job, status, dig, singleFileTask)
					if rerr := replaceLocalFileAtomic(tmpLocal, localPath); rerr != nil {
						_ = os.Remove(tmpLocal)
						return rerr
					}
					_ = os.Chtimes(localPath, time.Now(), srcInfo.ModTime())
					return nil
				}
				dst, oerr := os.OpenFile(localPath, os.O_WRONLY, 0o644)
				if oerr != nil {
					return oerr
				}
				if _, serr := dst.Seek(offset, io.SeekStart); serr != nil {
					_ = dst.Close()
					return serr
				}
				q.addDoneBytes(job, offset)
				if cerr := q.copyWithProgress(ctx, job, dst, src); cerr != nil {
					_ = dst.Close()
					return cerr
				}
				if cerr := dst.Close(); cerr != nil {
					return cerr
				}
				_ = os.Chtimes(localPath, time.Now(), srcInfo.ModTime())
				return nil
			}
			if _, serr := src.Seek(0, io.SeekStart); serr != nil {
				return serr
			}
		}
	}

	dst, err := os.Create(tmpLocal)
	if err != nil {
		return err
	}
	var downloadHasher hash.Hash
	if job.opts.VerifySHA256 {
		downloadHasher = sha256.New()
	}
	if err := q.copyWithProgressAndHash(ctx, job, dst, src, downloadHasher); err != nil {
		_ = dst.Close()
		if !job.opts.Resume {
			_ = os.Remove(tmpLocal)
		}
		return err
	}
	if err := dst.Close(); err != nil {
		if !job.opts.Resume {
			_ = os.Remove(tmpLocal)
		}
		return err
	}
	if job.opts.VerifySHA256 {
		knownLocal := ""
		if downloadHasher != nil {
			knownLocal = hex.EncodeToString(downloadHasher.Sum(nil))
		}
		status, dig, verr := VerifyDualEndSHA256(ctx, job.lease, tmpLocal, remotePath, knownLocal)
		if verr != nil {
			_ = os.Remove(tmpLocal)
			return verr
		}
		q.recordIntegrityResult(job, status, dig, singleFileTask)
	}
	if err := replaceLocalFileAtomic(tmpLocal, localPath); err != nil {
		return err
	}
	_ = os.Chtimes(localPath, time.Now(), srcInfo.ModTime())
	return nil
}

// VerifyReaderPrefixMatch 流式逐块比对 dst 与 src 的前 n 字节是否完全一致（供跨包安全校验复用）
func VerifyReaderPrefixMatch(ctx context.Context, src, dst io.Reader, n int64) (bool, error) {
	return verifyReaderPrefixMatch(ctx, src, dst, n)
}

// verifyReaderPrefixMatch 流式逐块比对 dst 与 src 的前 n 字节是否完全一致；
// 在首个差异字节处立即返回 (false, nil)，防止断点续传拼接不相关文件导致数据损坏。
func verifyReaderPrefixMatch(ctx context.Context, src, dst io.Reader, n int64) (bool, error) {
	if n <= 0 {
		return true, nil
	}
	const chunkSize = 64 * 1024
	srcBuf := make([]byte, chunkSize)
	dstBuf := make([]byte, chunkSize)
	remaining := n
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		want := int64(chunkSize)
		if remaining < want {
			want = remaining
		}
		sn, serr := io.ReadFull(src, srcBuf[:want])
		if serr != nil {
			if errors.Is(serr, io.EOF) || errors.Is(serr, io.ErrUnexpectedEOF) {
				return false, nil
			}
			return false, serr
		}
		dn, derr := io.ReadFull(dst, dstBuf[:sn])
		if derr != nil {
			if errors.Is(derr, io.EOF) || errors.Is(derr, io.ErrUnexpectedEOF) {
				return false, nil
			}
			return false, derr
		}
		if dn != sn || !bytes.Equal(srcBuf[:sn], dstBuf[:dn]) {
			return false, nil
		}
		remaining -= int64(sn)
	}
	return true, nil
}

// ReplaceLocalFileAtomic 将本地临时文件原子替换至目标路径（供兼容包装与回退路径复用）
func ReplaceLocalFileAtomic(tmpLocal, localPath string) error {
	return replaceLocalFileAtomic(tmpLocal, localPath)
}

// replaceLocalFileAtomic 将本地临时文件原子替换至目标路径；
// 当 Windows 只读属性或特殊文件系统导致直接 Rename 覆盖失败时，采用备份换名 + 失败回滚机制保护原文件。
func replaceLocalFileAtomic(tmpLocal, localPath string) error {
	err := os.Rename(tmpLocal, localPath)
	if err == nil {
		return nil
	}
	st, serr := os.Stat(localPath)
	if serr != nil {
		return err
	}
	if st.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(localPath, st.Mode().Perm()|0o200)
		if err2 := os.Rename(tmpLocal, localPath); err2 == nil {
			return nil
		}
	}
	bakLocal := fmt.Sprintf("%s.agentdeck.bak.%d", localPath, time.Now().UnixNano())
	if berr := os.Rename(localPath, bakLocal); berr != nil {
		return err
	}
	if rerr := os.Rename(tmpLocal, localPath); rerr != nil {
		_ = os.Rename(bakLocal, localPath)
		return rerr
	}
	_ = os.Remove(bakLocal)
	return nil
}

type transferProgressTracker struct {
	q           *TransferQueue
	job         *transferJob
	mu          sync.Mutex
	lastTick    time.Time
	windowBytes int64
}

func newTransferProgressTracker(q *TransferQueue, job *transferJob) *transferProgressTracker {
	return &transferProgressTracker{
		q:        q,
		job:      job,
		lastTick: time.Now(),
	}
}

func (t *transferProgressTracker) add(n int64) {
	if n <= 0 {
		return
	}
	t.mu.Lock()
	t.windowBytes += n
	now := time.Now()
	elapsed := now.Sub(t.lastTick)
	emit := false
	var speed int64
	if elapsed >= 250*time.Millisecond {
		speed = int64(float64(t.windowBytes) / elapsed.Seconds())
		t.windowBytes = 0
		t.lastTick = now
		emit = true
	}
	t.mu.Unlock()

	t.q.mu.Lock()
	t.job.item.DoneBytes += n
	if emit {
		t.job.item.SpeedBPS = speed
	}
	t.q.mu.Unlock()
	if emit {
		t.q.emitChange(t.job)
	}
}

func readerRemainingSize(src io.Reader) int64 {
	switch r := src.(type) {
	case interface{ Len() int }:
		return int64(r.Len())
	case *io.LimitedReader:
		return r.N
	case interface{ Stat() (os.FileInfo, error) }:
		info, err := r.Stat()
		if err != nil {
			return -1
		}
		sz := info.Size()
		if seeker, ok := src.(io.Seeker); ok {
			if pos, serr := seeker.Seek(0, io.SeekCurrent); serr == nil && pos >= 0 && pos <= sz {
				return sz - pos
			}
		}
		return sz
	case interface{ Size() int64 }:
		return r.Size()
	default:
		return -1
	}
}

func (q *TransferQueue) cleanupRemoteTempCancelAware(cli *sftp.Client, lease *sshcore.Lease, tmpRemote string, canceled bool) {
	if tmpRemote == "" {
		return
	}
	if !canceled {
		if cli != nil {
			_ = cli.Remove(tmpRemote)
		}
		return
	}
	// 清理使用独立且有界的通道；唯一临时文件名保证迟到清理不触及重试任务。
	mgr := q.mgr
	if mgr == nil || lease == nil || lease.IsClosed() {
		return
	}
	go func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cleanCli, _, _, err := mgr.OpenTransferClient(cleanCtx, lease)
		if err != nil {
			return
		}
		defer func() { _ = cleanCli.Close() }()
		_ = cleanCli.Remove(tmpRemote)
	}()
}

type ctxProgressReader struct {
	ctx     context.Context
	src     io.Reader
	h       hash.Hash
	tracker *transferProgressTracker
}

// Size 向 pkg/sftp File.ReadFrom 暴露剩余可读字节数（未知流返回 -1），
// 从而真正激活 UseConcurrentWrites 并发写流水线而非静默退回串行单包发送。
func (r *ctxProgressReader) Size() int64 {
	return readerRemainingSize(r.src)
}

func (r *ctxProgressReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(p)
	if cerr := r.ctx.Err(); cerr != nil {
		return 0, cerr
	}
	if n > 0 {
		if r.h != nil {
			_, _ = r.h.Write(p[:n])
		}
		if r.tracker != nil {
			r.tracker.add(int64(n))
		}
	}
	return n, err
}

type ctxProgressWriter struct {
	ctx     context.Context
	dst     io.Writer
	h       hash.Hash
	tracker *transferProgressTracker
}

func (w *ctxProgressWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.dst.Write(p)
	if cerr := w.ctx.Err(); cerr != nil {
		return 0, cerr
	}
	if n > 0 {
		if w.h != nil {
			_, _ = w.h.Write(p[:n])
		}
		if w.tracker != nil {
			w.tracker.add(int64(n))
		}
	}
	return n, err
}

func (q *TransferQueue) copyWithProgress(ctx context.Context, job *transferJob, dst io.Writer, src io.Reader) error {
	return q.copyWithProgressAndHash(ctx, job, dst, src, nil)
}

func (q *TransferQueue) copyWithProgressAndHash(ctx context.Context, job *transferJob, dst io.Writer, src io.Reader, h hash.Hash) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tracker := newTransferProgressTracker(q, job)

	// 上传热路径：通过实现了 Size() int64 的 ctxProgressReader 激活 pkg/sftp 并发写流水线；
	// 严禁在取消监听中调用 sftpDst.Close()（会阻塞在 ReadFrom 持有的 File.mu 上），
	// 改由 select <-ctx.Done() 立即释放传输槽位并配合独立通道关闭打断挂起 I/O。
	if sftpDst, ok := dst.(*sftp.File); ok {
		pr := &ctxProgressReader{ctx: ctx, src: src, h: h, tracker: tracker}
		errCh := make(chan error, 1)
		go func() {
			_, err := sftpDst.ReadFrom(pr)
			errCh <- err
		}()
		select {
		case err := <-errCh:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// 下载热路径：激活 pkg/sftp 并发读流水线，并在 ctx 取消时立即返回不阻塞在 File.Close 互斥锁上
	if sftpSrc, ok := src.(*sftp.File); ok {
		pw := &ctxProgressWriter{ctx: ctx, dst: dst, h: h, tracker: tracker}
		errCh := make(chan error, 1)
		go func() {
			_, err := sftpSrc.WriteTo(pw)
			errCh <- err
		}()
		select {
		case err := <-errCh:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// 通用回退路径（内存流/测试 Mock）
	buf := make([]byte, 64*1024)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			if h != nil {
				_, _ = h.Write(buf[:n])
			}
			tracker.add(int64(n))
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// PackAndUploadDir 本地流式 tar.gz 打包并通过 SSH 辅助通道直连远端 tar 解压
func PackAndUploadDir(ctx context.Context, lease *sshcore.Lease, localDir, remoteDir string, progressFn func(done, total int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if lease == nil || lease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	info, err := os.Stat(localDir)
	if err != nil {
		return i18n.NewError("t_err_sftp_read_local_failed", "Failed to read local file", nil, err)
	}
	if !info.IsDir() {
		return i18n.NewError("t_err_sftp_pack_not_dir", "Packed transfer requires a directory path", nil, nil)
	}
	totalBytes, _ := calcLocalDirStats(localDir)

	sess, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = sess.Close() }()

	targetExpr := shellPathExpr(remoteDir)
	remoteCmd := fmt.Sprintf("command -v tar >/dev/null 2>&1 || exit 127; mkdir -p %s && tar -xzf - -C %s", targetExpr, targetExpr)

	stdin, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	var errBuf limitedBuffer
	errBuf.limit = 16 * 1024
	sess.Stderr = &errBuf

	if err := sess.Start(remoteCmd); err != nil {
		_ = stdin.Close()
		return i18n.NewError("t_err_sftp_pack_remote_failed", "Remote tar command failed to start", nil, err)
	}

	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = stdin.Close()
			_ = sess.Close()
		case <-watchDone:
		}
	}()
	defer close(watchDone)

	streamErr := streamLocalDirToTarGzip(ctx, localDir, stdin, totalBytes, progressFn)
	closeErr := stdin.Close()
	waitErr := sess.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		cause := waitErr
		if msg := strings.TrimSpace(errBuf.String()); msg != "" {
			cause = fmt.Errorf("%s: %w", msg, waitErr)
		}
		return i18n.NewError("t_err_sftp_pack_upload_failed", "Remote tar extraction failed", nil, cause)
	}
	if streamErr != nil {
		return streamErr
	}
	return closeErr
}

// PackAndDownloadDir 通过远端 tar -czf 流式打包并在本地安全解压（严格防路径穿越）
func PackAndDownloadDir(ctx context.Context, lease *sshcore.Lease, remoteDir, localDir string, progressFn func(done, total int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if lease == nil || lease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	cleanRemote := strings.TrimSpace(remoteDir)
	if cleanRemote == "" {
		return i18n.NewError("t_err_sftp_pack_empty_remote", "Remote directory path cannot be empty", nil, nil)
	}

	var remoteCmd string
	var stripPrefix string
	if cleanRemote == "/" || cleanRemote == "~" {
		remoteCmd = fmt.Sprintf("command -v tar >/dev/null 2>&1 || exit 127; tar -czf - -C %s .", shellPathExpr(cleanRemote))
		stripPrefix = ""
	} else {
		trimmed := strings.TrimRight(cleanRemote, "/")
		parent := path.Dir(trimmed)
		base := path.Base(trimmed)
		if base == "" || base == "." || base == "/" {
			remoteCmd = fmt.Sprintf("command -v tar >/dev/null 2>&1 || exit 127; tar -czf - -C %s .", shellPathExpr(trimmed))
			stripPrefix = ""
		} else {
			remoteCmd = fmt.Sprintf("command -v tar >/dev/null 2>&1 || exit 127; tar -czf - -C %s %s", shellPathExpr(parent), shellSingleQuote(base))
			stripPrefix = base
		}
	}

	sess, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = sess.Close() }()

	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	var errBuf limitedBuffer
	errBuf.limit = 16 * 1024
	sess.Stderr = &errBuf

	if err := sess.Start(remoteCmd); err != nil {
		return i18n.NewError("t_err_sftp_pack_remote_failed", "Remote tar command failed to start", nil, err)
	}

	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-watchDone:
		}
	}()
	defer close(watchDone)

	extractErr := extractTarGzipSafe(ctx, stdout, localDir, stripPrefix, progressFn)
	if extractErr != nil {
		_ = sess.Close()
	}
	waitErr := sess.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return i18n.NewError("t_err_sftp_pack_download_failed", "Remote tar archive failed", nil, fmt.Errorf("%s: %w", msg, waitErr))
		}
		if extractErr != nil {
			return extractErr
		}
		return i18n.NewError("t_err_sftp_pack_download_failed", "Remote tar archive failed", nil, waitErr)
	}
	return extractErr
}

// streamLocalDirToTarGzip 将本地目录流式写入 tar.gz 输出流
func streamLocalDirToTarGzip(ctx context.Context, localDir string, dst io.Writer, totalBytes int64, progressFn func(done, total int64)) error {
	gw, err := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gw)
	var doneBytes int64
	buf := make([]byte, 32*1024)

	walkErr := filepath.WalkDir(localDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(localDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		tarName := filepath.ToSlash(rel)
		mode := info.Mode()

		switch {
		case mode.IsDir():
			hdr := &tar.Header{
				Typeflag: tar.TypeDir,
				Name:     strings.TrimSuffix(tarName, "/") + "/",
				Mode:     int64(mode.Perm()),
				ModTime:  info.ModTime(),
			}
			return tw.WriteHeader(hdr)
		case mode&fs.ModeSymlink != 0:
			linkTarget, lerr := os.Readlink(p)
			if lerr != nil {
				return lerr
			}
			hdr := &tar.Header{
				Typeflag: tar.TypeSymlink,
				Name:     tarName,
				Linkname: filepath.ToSlash(linkTarget),
				Mode:     int64(mode.Perm()),
				ModTime:  info.ModTime(),
			}
			return tw.WriteHeader(hdr)
		case mode.IsRegular():
			hdr := &tar.Header{
				Typeflag: tar.TypeReg,
				Name:     tarName,
				Size:     info.Size(),
				Mode:     int64(mode.Perm()),
				ModTime:  info.ModTime(),
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			for {
				if err := ctx.Err(); err != nil {
					_ = f.Close()
					return err
				}
				n, rerr := f.Read(buf)
				if n > 0 {
					if _, werr := tw.Write(buf[:n]); werr != nil {
						_ = f.Close()
						return werr
					}
					doneBytes += int64(n)
					if progressFn != nil {
						progressFn(doneBytes, totalBytes)
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					_ = f.Close()
					return rerr
				}
			}
			return f.Close()
		default:
			return nil
		}
	})

	if walkErr != nil {
		_ = tw.Close()
		_ = gw.Close()
		return walkErr
	}
	if err := tw.Close(); err != nil {
		_ = gw.Close()
		return err
	}
	return gw.Close()
}

// safeTarExtractPath 校验 tar 条目路径并防 ZipSlip/路径穿越（拒绝绝对路径、盘符、.. 及目录逃逸）
func safeTarExtractPath(absDest, rawName, stripPrefix string) (targetPath string, skipSelf bool, err error) {
	norm := strings.ReplaceAll(rawName, "\\", "/")
	if norm == "" || norm == "." || norm == "./" {
		return absDest, true, nil
	}
	if strings.HasPrefix(norm, "/") {
		return "", false, i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": rawName}, nil)
	}
	// 拒绝含 Windows 盘符或任意 ".." 段
	trimmed := norm
	for strings.HasPrefix(trimmed, "./") {
		trimmed = strings.TrimPrefix(trimmed, "./")
	}
	segs := strings.Split(trimmed, "/")
	if len(segs) > 0 && strings.Contains(segs[0], ":") {
		return "", false, i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": rawName}, nil)
	}
	for _, seg := range segs {
		if seg == ".." {
			return "", false, i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": rawName}, nil)
		}
	}

	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == "" {
		return absDest, true, nil
	}
	if stripPrefix != "" {
		if cleaned == stripPrefix {
			return absDest, true, nil
		}
		if strings.HasPrefix(cleaned, stripPrefix+"/") {
			cleaned = strings.TrimPrefix(cleaned, stripPrefix+"/")
		}
	}
	cleaned = path.Clean(cleaned)
	if cleaned == "." || cleaned == "" {
		return absDest, true, nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false, i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": rawName}, nil)
	}

	full := filepath.Join(absDest, filepath.FromSlash(cleaned))
	rel, err := filepath.Rel(absDest, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false, i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": rawName}, nil)
	}
	return full, false, nil
}

// validateArchiveLinkTarget 校验 tar 中的符号链接/硬链接目标不得逃逸出解压根目录
func validateArchiveLinkTarget(absDest, linkPath, linkTarget string, isHardLink bool) error {
	norm := strings.ReplaceAll(linkTarget, "\\", "/")
	if norm == "" || strings.HasPrefix(norm, "/") {
		return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": linkTarget}, nil)
	}
	if first, _, _ := strings.Cut(norm, "/"); strings.Contains(first, ":") {
		return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": linkTarget}, nil)
	}
	var resolved string
	if isHardLink {
		resolved = filepath.Clean(filepath.Join(absDest, filepath.FromSlash(norm)))
	} else {
		resolved = filepath.Clean(filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(norm)))
	}
	rel, err := filepath.Rel(absDest, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": linkTarget}, nil)
	}
	return nil
}

// isPathWithinRoot 判断 candidate 是否等于 root 或位于 root 目录子树内（Windows 下不区分大小写）
func isPathWithinRoot(root, candidate string) bool {
	cleanRoot := filepath.Clean(root)
	cleanCand := filepath.Clean(candidate)
	prefix := cleanRoot
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if runtime.GOOS == "windows" {
		if strings.EqualFold(cleanCand, cleanRoot) {
			return true
		}
		return len(cleanCand) >= len(prefix) && strings.EqualFold(cleanCand[:len(prefix)], prefix)
	}
	return cleanCand == cleanRoot || strings.HasPrefix(cleanCand, prefix)
}

// validateExtractPathNoSymlinkEscape 逐级校验目标路径的所有已存在祖先目录（checkFinal 为 true 时含末级目标自身），
// 严格拦截任何磁盘上已存在的符号链接、Windows NTFS 目录联接（Junction/Reparse Point）或真实路径逃逸。
func validateExtractPathNoSymlinkEscape(absDest, realDest, targetPath string, checkFinal bool) error {
	rel, err := filepath.Rel(absDest, targetPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": targetPath}, nil)
	}
	if rel == "." || rel == "" {
		return nil
	}
	slashRel := filepath.ToSlash(rel)
	parts := strings.Split(slashRel, "/")
	limit := len(parts) - 1
	if checkFinal {
		limit = len(parts)
	}

	cur := absDest
	for i := 0; i < limit; i++ {
		seg := parts[i]
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		fi, lerr := os.Lstat(cur)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				break
			}
			return lerr
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": slashRel}, nil)
		}
		resolved, rerr := filepath.EvalSymlinks(cur)
		if rerr != nil {
			return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": slashRel}, rerr)
		}
		if !isPathWithinRoot(realDest, resolved) {
			return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": slashRel}, nil)
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": slashRel}, nil)
		}
	}
	return nil
}

// ExtractTarGzipSafe 安全流式解压 tar.gz 到目标目录（带路径穿越、磁盘符号链接/NTFS联接逃逸与取消保护）
func ExtractTarGzipSafe(ctx context.Context, r io.Reader, destDir, stripPrefix string, progressFn func(done, total int64)) error {
	return extractTarGzipSafe(ctx, r, destDir, stripPrefix, progressFn)
}

// extractTarGzipSafe 安全流式解压 tar.gz 到目标目录（带路径穿越、磁盘符号链接/NTFS联接逃逸与取消保护）
func extractTarGzipSafe(ctx context.Context, r io.Reader, destDir, stripPrefix string, progressFn func(done, total int64)) error {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	absDest = filepath.Clean(absDest)
	realDest, err := filepath.EvalSymlinks(absDest)
	if err != nil {
		realDest = absDest
	}
	realDest = filepath.Clean(realDest)

	gr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	buf := make([]byte, 32*1024)
	var doneBytes int64

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		target, skipSelf, err := safeTarExtractPath(absDest, hdr.Name, stripPrefix)
		if err != nil {
			return err
		}
		if skipSelf {
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := validateExtractPathNoSymlinkEscape(absDest, realDest, target, true); err != nil {
				return err
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			resolvedDir, rerr := filepath.EvalSymlinks(target)
			if rerr != nil || !isPathWithinRoot(realDest, resolvedDir) {
				return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": hdr.Name}, rerr)
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := validateExtractPathNoSymlinkEscape(absDest, realDest, target, true); err != nil {
				return err
			}
			parentDir := filepath.Dir(target)
			if err := os.MkdirAll(parentDir, 0o755); err != nil {
				return err
			}
			resolvedParent, rerr := filepath.EvalSymlinks(parentDir)
			if rerr != nil || !isPathWithinRoot(realDest, resolvedParent) {
				return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": hdr.Name}, rerr)
			}
			if fi, lerr := os.Lstat(target); lerr == nil && fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": hdr.Name}, nil)
			}
			perm := fs.FileMode(hdr.Mode).Perm()
			if perm == 0 {
				perm = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			for {
				if err := ctx.Err(); err != nil {
					_ = f.Close()
					return err
				}
				n, rerr := tr.Read(buf)
				if n > 0 {
					if _, werr := f.Write(buf[:n]); werr != nil {
						_ = f.Close()
						return werr
					}
					doneBytes += int64(n)
					if progressFn != nil {
						progressFn(doneBytes, -1)
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					_ = f.Close()
					return rerr
				}
			}
			if err := f.Close(); err != nil {
				return err
			}
			if !hdr.ModTime.IsZero() {
				_ = os.Chtimes(target, time.Now(), hdr.ModTime)
			}
		case tar.TypeSymlink:
			if err := validateArchiveLinkTarget(absDest, target, hdr.Linkname, false); err != nil {
				return err
			}
			if err := validateExtractPathNoSymlinkEscape(absDest, realDest, target, false); err != nil {
				return err
			}
			parentDir := filepath.Dir(target)
			if err := os.MkdirAll(parentDir, 0o755); err != nil {
				return err
			}
			resolvedParent, rerr := filepath.EvalSymlinks(parentDir)
			if rerr != nil || !isPathWithinRoot(realDest, resolvedParent) {
				return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": hdr.Name}, rerr)
			}
			_ = os.Remove(target)
			if err := os.Symlink(filepath.FromSlash(hdr.Linkname), target); err != nil {
				// Windows 无管理员权限创建 symlink 失败时安全跳过，不阻断普通文件解压
				continue
			}
		case tar.TypeLink:
			cleanLink := strings.ReplaceAll(hdr.Linkname, "\\", "/")
			for strings.HasPrefix(cleanLink, "./") {
				cleanLink = strings.TrimPrefix(cleanLink, "./")
			}
			for _, seg := range strings.Split(cleanLink, "/") {
				if seg == ".." {
					return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": hdr.Linkname}, nil)
				}
			}
			if stripPrefix != "" && strings.HasPrefix(cleanLink, stripPrefix+"/") {
				cleanLink = strings.TrimPrefix(cleanLink, stripPrefix+"/")
			}
			if err := validateArchiveLinkTarget(absDest, target, cleanLink, true); err != nil {
				return err
			}
			if err := validateExtractPathNoSymlinkEscape(absDest, realDest, target, false); err != nil {
				return err
			}
			linkSrc := filepath.Join(absDest, filepath.FromSlash(cleanLink))
			if err := validateExtractPathNoSymlinkEscape(absDest, realDest, linkSrc, true); err != nil {
				return err
			}
			parentDir := filepath.Dir(target)
			if err := os.MkdirAll(parentDir, 0o755); err != nil {
				return err
			}
			resolvedParent, rerr := filepath.EvalSymlinks(parentDir)
			if rerr != nil || !isPathWithinRoot(realDest, resolvedParent) {
				return i18n.NewError("t_err_sftp_unsafe_archive_path", "Blocked unsafe archive path: {path}", i18n.Args{"path": hdr.Name}, rerr)
			}
			_ = os.Remove(target)
			_ = os.Link(linkSrc, target)
		default:
			// 忽略设备节点、FIFO 等非常规条目
		}
	}
}

func countRemoteDirFilesAtLeast(ctx context.Context, lease *sshcore.Lease, cli *sftp.Client, remoteDir string, threshold int) bool {
	if threshold <= 0 {
		return true
	}
	// 优先单次 SSH exec 统计远端文件数（避免海量小文件 SFTP ReadDir RTT 风暴）
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := fmt.Sprintf("find %s -type f 2>/dev/null | head -n %d | wc -l", shellPathExpr(remoteDir), threshold)
	if out, _, err := runAuxCommand(probeCtx, lease, cmd); err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(string(out))); perr == nil {
			return n >= threshold
		}
	}
	// 辅助通道不可用时回退有限 SFTP 计数（达到阈值立即返回）
	count := 0
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if count >= threshold || depth > 8 || ctx.Err() != nil {
			return
		}
		entries, err := cli.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if count >= threshold || ctx.Err() != nil {
				return
			}
			name := e.Name()
			if name == "." || name == ".." {
				continue
			}
			if e.IsDir() {
				if e.Mode()&fs.ModeSymlink == 0 {
					walk(path.Join(dir, name), depth+1)
				}
			} else {
				count++
			}
		}
	}
	walk(remoteDir, 0)
	return count >= threshold
}

func calcLocalDirStatsFull(root string) (totalBytes int64, fileCount int, maxFileBytes int64) {
	_ = filepath.Walk(root, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			sz := fi.Size()
			totalBytes += sz
			fileCount++
			if sz > maxFileBytes {
				maxFileBytes = sz
			}
		}
		return nil
	})
	return totalBytes, fileCount, maxFileBytes
}

func calcLocalDirStats(root string) (totalBytes int64, fileCount int) {
	total, count, _ := calcLocalDirStatsFull(root)
	return total, count
}

func calcLocalDirSize(root string) int64 {
	total, _ := calcLocalDirStats(root)
	return total
}

type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if b.limit <= 0 {
		return origLen, nil
	}
	b.mu.Lock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	b.mu.Unlock()
	return origLen, nil
}

func (b *limitedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	return out
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
