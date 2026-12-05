package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/google/uuid"
	"github.com/pkg/sftp"
)

// TransferDirection 标识传输方向
type sftpTransferDirection string

const (
	sftpDirectionUpload     sftpTransferDirection = "upload"
	sftpDirectionDownload   sftpTransferDirection = "download"
	sftpDirectionRemoteCopy sftpTransferDirection = "remote_copy"
)

// TransferState 标识单条传输任务状态
type sftpTransferState string

const (
	sftpStateQueued    sftpTransferState = "queued"
	sftpStateRunning   sftpTransferState = "running"
	sftpStateCompleted sftpTransferState = "completed"
	sftpStateFailed    sftpTransferState = "failed"
	sftpStateCanceled  sftpTransferState = "canceled"
)

// ConflictPolicy 定义目标文件已存在时的冲突处理策略
type sftpConflictPolicy string

const (
	sftpConflictOverwrite      sftpConflictPolicy = "overwrite"
	sftpConflictSkip           sftpConflictPolicy = "skip"
	sftpConflictRename         sftpConflictPolicy = "rename"
	sftpConflictOverwriteNewer sftpConflictPolicy = "overwrite_newer"
)

// DefaultPackThreshold 默认触发海量小文件远程打包快传的文件数阈值
const sftpDefaultPackThreshold = 15

// TransferOptions 控制传输冲突策略、断点续传与海量小文件打包快传
type sftpTransferOptions struct {
	Conflict       sftpConflictPolicy `json:"conflict"`
	Resume         bool               `json:"resume"`
	PackSmallFiles bool               `json:"packSmallFiles"`
	PackThreshold  int                `json:"packThreshold"`
}

// DefaultTransferOptions 返回默认传输选项
func sftpDefaultTransferOptions() sftpTransferOptions {
	return sftpTransferOptions{
		Conflict:       sftpConflictOverwrite,
		Resume:         false,
		PackSmallFiles: false,
		PackThreshold:  sftpDefaultPackThreshold,
	}
}

func normalizeTransferOptions(opts sftpTransferOptions) sftpTransferOptions {
	switch opts.Conflict {
	case sftpConflictOverwrite, sftpConflictSkip, sftpConflictRename, sftpConflictOverwriteNewer:
	default:
		opts.Conflict = sftpConflictOverwrite
	}
	if opts.PackThreshold <= 0 {
		opts.PackThreshold = sftpDefaultPackThreshold
	}
	return opts
}

// TransferItem 描述一条 SFTP 上传或下载任务及其进度
type sftpTransferItem struct {
	ID          string                `json:"id"`
	HostID      string                `json:"hostId"`
	HostName    string                `json:"hostName"`
	DstHostID   string                `json:"dstHostId,omitempty"`
	DstHostName string                `json:"dstHostName,omitempty"`
	Direction   sftpTransferDirection `json:"direction"`
	LocalPath   string                `json:"localPath"`
	RemotePath  string                `json:"remotePath"`
	FileName    string                `json:"fileName"`
	TotalBytes  int64                 `json:"totalBytes"`
	DoneBytes   int64                 `json:"doneBytes"`
	SpeedBPS    int64                 `json:"speedBps"`
	State       sftpTransferState     `json:"state"`
	Error       string                `json:"error,omitempty"`
	StartedAt   time.Time             `json:"startedAt"`
	FinishedAt  time.Time             `json:"finishedAt"`
}

// Progress 返回 0.0~1.0 的传输进度
func (t sftpTransferItem) Progress() float32 {
	if t.State == sftpStateCompleted {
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

type transferJob struct {
	item     sftpTransferItem
	opts     sftpTransferOptions
	lease    *sshcore.Lease
	dstLease *sshcore.Lease
	cancel   context.CancelFunc
}

// TransferQueue 提供带并发限制、实时速率、冲突策略、断点续传与打包快传能力的 SFTP 传输队列
type sftpTransferQueue struct {
	mgr         *sftpManager
	sem         chan struct{}
	mu          sync.Mutex
	order       []string
	jobs        map[string]*transferJob
	onChange    func()
	defaultOpts sftpTransferOptions
}

// NewTransferQueue 创建传输队列（默认并发数 3）
func sftpNewTransferQueue(mgr *sftpManager, maxConcurrent int) *sftpTransferQueue {
	if maxConcurrent <= 0 {
		maxConcurrent = 3
	}
	return &sftpTransferQueue{
		mgr:         mgr,
		sem:         make(chan struct{}, maxConcurrent),
		jobs:        map[string]*transferJob{},
		defaultOpts: sftpDefaultTransferOptions(),
	}
}

// SetDefaultOptions 更新队列默认传输选项
func (q *sftpTransferQueue) SetDefaultOptions(opts sftpTransferOptions) {
	norm := normalizeTransferOptions(opts)
	q.mu.Lock()
	q.defaultOpts = norm
	q.mu.Unlock()
}

// DefaultOptions 返回当前队列默认传输选项
func (q *sftpTransferQueue) DefaultOptions() sftpTransferOptions {
	q.mu.Lock()
	defer q.mu.Unlock()
	return normalizeTransferOptions(q.defaultOpts)
}

// SetChangeHook 设置任务状态/进度变更回调（限频触发 UI 刷新）
func (q *sftpTransferQueue) SetChangeHook(fn func()) {
	q.mu.Lock()
	q.onChange = fn
	q.mu.Unlock()
}

func (q *sftpTransferQueue) emitChange() {
	q.mu.Lock()
	cb := q.onChange
	q.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// EnqueueUpload 将本地文件或目录加入上传队列（零阻塞入队：目录大小统计与 ~ 路径展开全部移交后台传输协程）
func (q *sftpTransferQueue) EnqueueUpload(lease *sshcore.Lease, localPath, remoteDir string) (sftpTransferItem, error) {
	return q.EnqueueUploadWithOptions(lease, localPath, remoteDir, q.DefaultOptions())
}

// EnqueueUploadWithOptions 使用指定选项将本地文件或目录加入上传队列
func (q *sftpTransferQueue) EnqueueUploadWithOptions(lease *sshcore.Lease, localPath, remoteDir string, opts sftpTransferOptions) (sftpTransferItem, error) {
	if lease == nil || lease.IsClosed() {
		return sftpTransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return sftpTransferItem{}, i18n.NewError("t_err_sftp_read_local_failed", "Failed to read local file", nil, err)
	}
	base := filepath.Base(localPath)
	dirClean := strings.TrimSpace(remoteDir)
	var remoteTarget string
	switch {
	case dirClean == "" || dirClean == "~":
		remoteTarget = "~/" + base
	case strings.HasPrefix(dirClean, "~/"):
		remoteTarget = "~/" + path.Join(strings.TrimPrefix(dirClean, "~/"), base)
	default:
		remoteTarget = path.Join(dirClean, base)
	}
	total := int64(0)
	if !info.IsDir() {
		total = info.Size()
	}
	return q.enqueue(lease, sftpDirectionUpload, localPath, remoteTarget, base, total, normalizeTransferOptions(opts)), nil
}

// EnqueueDownload 将远端文件或目录加入下载队列
func (q *sftpTransferQueue) EnqueueDownload(lease *sshcore.Lease, remotePath, localDir string, totalBytes int64) (sftpTransferItem, error) {
	return q.EnqueueDownloadWithOptions(lease, remotePath, localDir, totalBytes, q.DefaultOptions())
}

// EnqueueDownloadWithOptions 使用指定选项将远端文件或目录加入下载队列
func (q *sftpTransferQueue) EnqueueDownloadWithOptions(lease *sshcore.Lease, remotePath, localDir string, totalBytes int64, opts sftpTransferOptions) (sftpTransferItem, error) {
	if lease == nil || lease.IsClosed() {
		return sftpTransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	base := path.Base(remotePath)
	localTarget := filepath.Join(localDir, base)
	return q.enqueue(lease, sftpDirectionDownload, localTarget, remotePath, base, totalBytes, normalizeTransferOptions(opts)), nil
}

// EnqueueRemoteCopy 将远端到远端流式透传任务加入传输队列（不落本地大临时文件）
func (q *sftpTransferQueue) EnqueueRemoteCopy(srcLease, dstLease *sshcore.Lease, srcPath, dstDir string, totalBytes int64) (sftpTransferItem, error) {
	return q.EnqueueRemoteCopyWithOptions(srcLease, dstLease, srcPath, dstDir, totalBytes, q.DefaultOptions())
}

// EnqueueRemoteCopyWithOptions 使用指定选项将远端到远端流式透传任务加入传输队列
func (q *sftpTransferQueue) EnqueueRemoteCopyWithOptions(srcLease, dstLease *sshcore.Lease, srcPath, dstDir string, totalBytes int64, opts sftpTransferOptions) (sftpTransferItem, error) {
	if srcLease == nil || srcLease.IsClosed() || dstLease == nil || dstLease.IsClosed() {
		return sftpTransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	base := path.Base(strings.TrimRight(strings.TrimSpace(srcPath), "/"))
	if base == "" || base == "." || base == "/" {
		base = "item"
	}
	dirClean := strings.TrimSpace(dstDir)
	var dstTarget string
	switch {
	case dirClean == "" || dirClean == "~":
		dstTarget = "~/" + base
	case strings.HasPrefix(dirClean, "~/"):
		dstTarget = "~/" + path.Join(strings.TrimPrefix(dirClean, "~/"), base)
	default:
		dstTarget = path.Join(dirClean, base)
	}
	id := "xfer-" + uuid.NewString()[:8]
	item := sftpTransferItem{
		ID:          id,
		HostID:      srcLease.HostID,
		HostName:    srcLease.Profile.Name,
		DstHostID:   dstLease.HostID,
		DstHostName: dstLease.Profile.Name,
		Direction:   sftpDirectionRemoteCopy,
		LocalPath:   srcPath,
		RemotePath:  dstTarget,
		FileName:    base,
		TotalBytes:  totalBytes,
		State:       sftpStateQueued,
		StartedAt:   time.Now(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &transferJob{
		item:     item,
		opts:     normalizeTransferOptions(opts),
		lease:    srcLease,
		dstLease: dstLease,
		cancel:   cancel,
	}

	q.mu.Lock()
	q.order = append([]string{id}, q.order...)
	q.jobs[id] = job
	q.mu.Unlock()

	q.emitChange()
	go q.runJob(ctx, job)
	return item, nil
}

func (q *sftpTransferQueue) enqueue(lease *sshcore.Lease, dir sftpTransferDirection, localPath, remotePath, name string, total int64, opts sftpTransferOptions) sftpTransferItem {
	id := "xfer-" + uuid.NewString()[:8]
	item := sftpTransferItem{
		ID:         id,
		HostID:     lease.HostID,
		HostName:   lease.Profile.Name,
		Direction:  dir,
		LocalPath:  localPath,
		RemotePath: remotePath,
		FileName:   name,
		TotalBytes: total,
		State:      sftpStateQueued,
		StartedAt:  time.Now(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &transferJob{item: item, opts: opts, lease: lease, cancel: cancel}

	q.mu.Lock()
	q.order = append([]string{id}, q.order...)
	q.jobs[id] = job
	q.mu.Unlock()

	q.emitChange()
	go q.runJob(ctx, job)
	return item
}

// Cancel 取消指定传输任务
func (q *sftpTransferQueue) Cancel(id string) {
	q.mu.Lock()
	job, ok := q.jobs[id]
	if ok && (job.item.State == sftpStateQueued || job.item.State == sftpStateRunning) {
		if job.cancel != nil {
			job.cancel()
		}
		job.item.State = sftpStateCanceled
		job.item.FinishedAt = time.Now()
	}
	q.mu.Unlock()
	q.emitChange()
}

// Retry 对失败或已取消的传输任务复用原参数与 Lease 重新入队执行
func (q *sftpTransferQueue) Retry(id string) (sftpTransferItem, error) {
	q.mu.Lock()
	job, ok := q.jobs[id]
	if !ok {
		q.mu.Unlock()
		return sftpTransferItem{}, i18n.NewError("t_err_sftp_transfer_not_found", "Transfer task not found", nil, nil)
	}
	if job.item.State != sftpStateFailed && job.item.State != sftpStateCanceled {
		q.mu.Unlock()
		return sftpTransferItem{}, i18n.NewError("t_err_sftp_transfer_not_retryable", "Only failed or canceled tasks can be retried", nil, nil)
	}
	if job.lease == nil || job.lease.IsClosed() {
		q.mu.Unlock()
		return sftpTransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if job.item.Direction == sftpDirectionRemoteCopy && (job.dstLease == nil || job.dstLease.IsClosed()) {
		q.mu.Unlock()
		return sftpTransferItem{}, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	job.cancel = cancel
	job.item.State = sftpStateQueued
	job.item.DoneBytes = 0
	job.item.SpeedBPS = 0
	job.item.Error = ""
	job.item.StartedAt = time.Now()
	job.item.FinishedAt = time.Time{}
	item := job.item
	q.mu.Unlock()

	q.emitChange()
	go q.runJob(ctx, job)
	return item, nil
}

// RetryAllFailed 批量重试队列中所有失败或已取消的任务，返回成功重新入队的任务数
func (q *sftpTransferQueue) RetryAllFailed() int {
	q.mu.Lock()
	retryIDs := make([]string, 0, len(q.order))
	for _, id := range q.order {
		if j, ok := q.jobs[id]; ok && (j.item.State == sftpStateFailed || j.item.State == sftpStateCanceled) {
			retryIDs = append(retryIDs, id)
		}
	}
	q.mu.Unlock()

	retried := 0
	for _, id := range retryIDs {
		if _, err := q.Retry(id); err == nil {
			retried++
		}
	}
	return retried
}

// ClearFinished 清理已完成/已取消/失败的历史记录
func (q *sftpTransferQueue) ClearFinished() {
	q.mu.Lock()
	kept := make([]string, 0, len(q.order))
	for _, id := range q.order {
		j := q.jobs[id]
		if j != nil && (j.item.State == sftpStateQueued || j.item.State == sftpStateRunning) {
			kept = append(kept, id)
		} else {
			delete(q.jobs, id)
		}
	}
	q.order = kept
	q.mu.Unlock()
	q.emitChange()
}

// Snapshot 返回按最新倒序排列的任务快照
func (q *sftpTransferQueue) Snapshot() []sftpTransferItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]sftpTransferItem, 0, len(q.order))
	for _, id := range q.order {
		if j, ok := q.jobs[id]; ok {
			out = append(out, j.item)
		}
	}
	return out
}

func (q *sftpTransferQueue) runJob(ctx context.Context, job *transferJob) {
	select {
	case q.sem <- struct{}{}:
		defer func() { <-q.sem }()
	case <-ctx.Done():
		return
	}

	q.mu.Lock()
	if job.item.State == sftpStateCanceled {
		q.mu.Unlock()
		return
	}
	job.item.State = sftpStateRunning
	job.item.StartedAt = time.Now()
	dir := job.item.Direction
	localPath := job.item.LocalPath
	remotePath := job.item.RemotePath
	q.mu.Unlock()
	q.emitChange()

	var err error
	switch dir {
	case sftpDirectionUpload:
		err = q.execUpload(ctx, job, localPath, remotePath)
	case sftpDirectionRemoteCopy:
		err = q.execRemoteCopy(ctx, job, localPath, remotePath)
	default:
		err = q.execDownload(ctx, job, remotePath, localPath)
	}

	q.mu.Lock()
	job.item.FinishedAt = time.Now()
	job.item.SpeedBPS = 0
	if ctx.Err() != nil {
		job.item.State = sftpStateCanceled
	} else if err != nil {
		job.item.State = sftpStateFailed
		job.item.Error = err.Error()
	} else {
		job.item.State = sftpStateCompleted
		if job.item.TotalBytes > 0 {
			job.item.DoneBytes = job.item.TotalBytes
		}
	}
	q.mu.Unlock()
	q.emitChange()
}

func (q *sftpTransferQueue) addDoneBytes(job *transferJob, delta int64) {
	if delta <= 0 {
		return
	}
	q.mu.Lock()
	job.item.DoneBytes += delta
	q.mu.Unlock()
	q.emitChange()
}

type conflictAction int

const (
	conflictActionWrite conflictAction = iota
	conflictActionSkip
	conflictActionRename
)

// evaluateConflict 根据冲突策略与源/目标修改时间判定写入行为
func evaluateConflict(policy sftpConflictPolicy, dstExists bool, srcMtime, dstMtime time.Time) conflictAction {
	if !dstExists {
		return conflictActionWrite
	}
	switch policy {
	case sftpConflictSkip:
		return conflictActionSkip
	case sftpConflictRename:
		return conflictActionRename
	case sftpConflictOverwriteNewer:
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

func (q *sftpTransferQueue) execUpload(ctx context.Context, job *transferJob, localPath, remotePath string) error {
	cli, home, err := q.mgr.Client(ctx, job.lease)
	if err != nil {
		return err
	}
	remotePath = sftpResolvePath(remotePath, home)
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

	// 在后台工作协程中统计目录总字节数与文件数，彻底避免 UI 主线程遍历阻塞
	dirTotal, fileCount := calcLocalDirStats(localPath)
	q.mu.Lock()
	job.item.TotalBytes = dirTotal
	q.mu.Unlock()
	q.emitChange()

	// 达到小文件数量阈值且满足策略安全条件时，自动尝试远程打包快传，失败则无缝回退逐文件 SFTP
	if job.opts.PackSmallFiles && fileCount >= job.opts.PackThreshold {
		_, rStatErr := cli.Stat(remotePath)
		remoteExists := rStatErr == nil
		if job.opts.Conflict == sftpConflictOverwrite || !remoteExists {
			lastEmit := time.Now()
			packErr := sftpPackAndUploadDir(ctx, job.lease, localPath, remotePath, func(done, total int64) {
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
					q.emitChange()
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
			q.emitChange()
		}
	}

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
			return cli.MkdirAll(rTarget)
		}
		return q.uploadSingleFile(ctx, cli, job, p, rTarget, false)
	})
}

func (q *sftpTransferQueue) uploadSingleFile(ctx context.Context, cli *sftp.Client, job *transferJob, localPath, remotePath string, singleFileTask bool) error {
	srcInfo, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if parent := path.Dir(remotePath); parent != "" && parent != "/" && parent != "." {
		_ = cli.MkdirAll(parent)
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
			q.emitChange()
		}
	}

	src, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	// 断点续传：目标已存在且小于源文件（且未触发 skip/rename）
	// 必须先流式校验远端已存在的前 [0, offset) 字节与源文件前缀一致，防止拼接不相关文件造成静默损坏
	if job.opts.Resume && dstExists && dstInfo != nil && dstInfo.Size() > 0 && dstInfo.Size() < srcInfo.Size() {
		offset := dstInfo.Size()
		prefixMatched := false
		if verifyDst, verr := cli.Open(remotePath); verr == nil {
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
			dst, oerr := cli.OpenFile(remotePath, os.O_WRONLY)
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
			_ = cli.Chtimes(remotePath, time.Now(), srcInfo.ModTime())
			return nil
		}
		// 前缀不一致或校验读取失败：复位源文件偏移量，回退安全全量原子替换
		if _, serr := src.Seek(0, io.SeekStart); serr != nil {
			return serr
		}
	}

	// 非断点续传模式采用同目录临时文件 + 原子替换/备份回滚，防止半写损坏与新旧双失
	tmpRemote := path.Join(path.Dir(remotePath), ".agentdeck.upload."+job.item.ID+".tmp")
	cleanupTmp := func() {
		_ = cli.Remove(tmpRemote)
	}
	dst, err := cli.Create(tmpRemote)
	if err != nil {
		return err
	}
	if err := q.copyWithProgress(ctx, job, dst, src); err != nil {
		_ = dst.Close()
		cleanupTmp()
		return err
	}
	if err := dst.Close(); err != nil {
		cleanupTmp()
		return err
	}
	if dstExists && dstInfo != nil && dstInfo.Mode().Perm() != 0 {
		_ = cli.Chmod(tmpRemote, dstInfo.Mode().Perm())
	}
	if err := sftpSafeReplaceRemoteFile(cli, tmpRemote, remotePath, dstExists); err != nil {
		return err
	}
	_ = cli.Chtimes(remotePath, time.Now(), srcInfo.ModTime())
	return nil
}

func (q *sftpTransferQueue) execRemoteCopy(ctx context.Context, job *transferJob, srcPath, dstPath string) error {
	start := time.Now()
	lastEmit := time.Now()
	return sftpCopyRemoteToRemoteWithOptionsHook(ctx, q.mgr, job.lease, srcPath, job.dstLease, dstPath, job.opts, func(done, total int64) {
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
			q.emitChange()
		}
	}, func(finalDst string) {
		if finalDst == "" {
			return
		}
		q.mu.Lock()
		job.item.RemotePath = finalDst
		job.item.FileName = path.Base(finalDst)
		q.mu.Unlock()
		q.emitChange()
	})
}

func (q *sftpTransferQueue) execDownload(ctx context.Context, job *transferJob, remotePath, localPath string) error {
	cli, home, err := q.mgr.Client(ctx, job.lease)
	if err != nil {
		return err
	}
	remotePath = sftpResolvePath(remotePath, home)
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

	// 达到小文件数量阈值且满足策略安全条件时，自动尝试远程打包快传，失败则无缝回退递归 SFTP
	if job.opts.PackSmallFiles {
		_, lStatErr := os.Stat(localPath)
		localExists := lStatErr == nil
		if job.opts.Conflict == sftpConflictOverwrite || !localExists {
			if countRemoteDirFilesAtLeast(ctx, job.lease, cli, remotePath, job.opts.PackThreshold) {
				lastEmit := time.Now()
				packErr := sftpPackAndDownloadDir(ctx, job.lease, remotePath, localPath, func(done, total int64) {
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
						q.emitChange()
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
				q.emitChange()
			}
		}
	}

	return q.downloadDirRecursive(ctx, cli, job, remotePath, localPath)
}

func (q *sftpTransferQueue) downloadDirRecursive(ctx context.Context, cli *sftp.Client, job *transferJob, remoteDir, localDir string) error {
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

func (q *sftpTransferQueue) downloadSingleFile(ctx context.Context, cli *sftp.Client, job *transferJob, remotePath, localPath string, singleFileTask bool) error {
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
			q.emitChange()
		}
	}

	src, err := cli.Open(remotePath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	tmpLocal := localPath + ".agentdeck.part"

	if job.opts.Resume {
		// 优先续传残留的 .agentdeck.part 临时文件（必须先校验前 [0, offset) 字节与源文件严格一致）
		if partInfo, perr := os.Stat(tmpLocal); perr == nil && !partInfo.IsDir() && partInfo.Size() > 0 && partInfo.Size() < srcInfo.Size() {
			offset := partInfo.Size()
			prefixMatched := false
			if verifyPart, verr := os.Open(tmpLocal); verr == nil {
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
			if verifyDst, verr := os.Open(localPath); verr == nil {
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
	if err := q.copyWithProgress(ctx, job, dst, src); err != nil {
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
	if err := replaceLocalFileAtomic(tmpLocal, localPath); err != nil {
		return err
	}
	_ = os.Chtimes(localPath, time.Now(), srcInfo.ModTime())
	return nil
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

func (q *sftpTransferQueue) copyWithProgress(ctx context.Context, job *transferJob, dst io.Writer, src io.Reader) error {
	buf := make([]byte, 32*1024)
	lastTick := time.Now()
	var windowBytes int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			windowBytes += int64(n)
			now := time.Now()
			q.mu.Lock()
			job.item.DoneBytes += int64(n)
			elapsed := now.Sub(lastTick)
			if elapsed >= 250*time.Millisecond {
				job.item.SpeedBPS = int64(float64(windowBytes) / elapsed.Seconds())
				windowBytes = 0
				lastTick = now
				q.mu.Unlock()
				q.emitChange()
			} else {
				q.mu.Unlock()
			}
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
func sftpPackAndUploadDir(ctx context.Context, lease *sshcore.Lease, localDir, remoteDir string, progressFn func(done, total int64)) error {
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
func sftpPackAndDownloadDir(ctx context.Context, lease *sshcore.Lease, remoteDir, localDir string, progressFn func(done, total int64)) error {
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

func calcLocalDirStats(root string) (totalBytes int64, fileCount int) {
	_ = filepath.Walk(root, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			totalBytes += fi.Size()
			fileCount++
		}
		return nil
	})
	return totalBytes, fileCount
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
