package uistore

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrSaveQueueClosed 表示落盘队列已主动关闭并放弃未落盘任务。
var ErrSaveQueueClosed = errors.New("save queue is closed; pending save was discarded")

type saveJob[T any] struct {
	seq    uint64
	snap   T
	result chan error // 非 nil 表示明确提交任务，不可被合并跳过且独立返回结果
}

type saveErrEvent struct {
	seq uint64
	err error
}

// SerialSaveQueue 提供单协程串行化落盘队列，统一覆盖以下场景：
//   - 高频自动保存（Enqueue）：支持防抖与合并，只保留最新快照不挤爆磁盘或积压内存；
//   - 明确提交保存（Submit / SaveSync）：严格按序执行并返回自身精确错误，不被后续自动保存静默覆盖；
//   - 退出冲刷与失败重试（Flush / RetryLatest / DiscardPending）：保证最新状态可重试落盘或明确放弃；
//   - 错误回调解耦：onError 在独立串行通知协程中执行，回调内可直接调用 RetryLatest/SaveSync/Flush/DiscardPending 不死锁。
//     待派发通知只保留最新未解决的失败；明确提交的独立结果通道不受通知合并影响。
type SerialSaveQueue[T any] struct {
	mu             sync.Mutex
	cond           *sync.Cond
	saveFn         func(T) error
	onError        func(seq uint64, latest bool, err error)
	workerAlive    bool
	errWorkerAlive bool
	closed         bool
	nextSeq        uint64
	savedSeq       uint64
	latestSeq      uint64
	latest         *T
	lastErr        error
	lastErrSeq     uint64
	jobs           []*saveJob[T]
	pendingAuto    *saveJob[T]
	debounced      *saveJob[T]
	debouncedGen   uint64
	timer          *time.Timer
	pendingError   saveErrEvent
}

// NewSerialSaveQueue 创建单协程串行落盘队列；saveFn 负责原子落盘（在后台工作协程调用）。
// onError 的 latest 在派发时核验，若继续排队到 UI，显示前须调用 IsLatestError 再次核验。
func NewSerialSaveQueue[T any](saveFn func(T) error, onError func(seq uint64, latest bool, err error)) *SerialSaveQueue[T] {
	q := &SerialSaveQueue[T]{
		saveFn:  saveFn,
		onError: onError,
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *SerialSaveQueue[T]) ensureCondLocked() {
	if q.cond == nil {
		q.cond = sync.NewCond(&q.mu)
	}
}

// dropPendingAutoLocked 从队列中物理移除已被淘汰的未开始自动保存并清空其快照引用，防止阻塞期内存积压。
func (q *SerialSaveQueue[T]) dropPendingAutoLocked() {
	if q.pendingAuto == nil {
		return
	}
	target := q.pendingAuto
	q.pendingAuto = nil
	var zeroSnap T
	target.snap = zeroSnap
	for i, job := range q.jobs {
		if job == target {
			copy(q.jobs[i:], q.jobs[i+1:])
			q.jobs[len(q.jobs)-1] = nil
			q.jobs = q.jobs[:len(q.jobs)-1]
			break
		}
	}
	if len(q.jobs) == 0 {
		q.jobs = nil
	}
}

// Enqueue 提交一次可合并的异步自动保存；delay > 0 时按指定时长防抖合并。
func (q *SerialSaveQueue[T]) Enqueue(snapshot T, delay time.Duration) uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureCondLocked()
	if q.closed {
		return 0
	}
	q.stopTimerLocked()

	q.nextSeq++
	seq := q.nextSeq
	snapCopy := snapshot
	q.latest = &snapCopy
	q.latestSeq = seq
	q.lastErr = nil
	q.pendingError = saveErrEvent{}
	q.debounced = nil
	q.debouncedGen++

	if delay > 0 {
		q.dropPendingAutoLocked()
		q.debounced = &saveJob[T]{seq: seq, snap: snapshot}
		gen := q.debouncedGen
		q.timer = time.AfterFunc(delay, func() {
			q.promoteDebounced(gen)
		})
		return seq
	}

	if q.pendingAuto != nil {
		q.pendingAuto.seq = seq
		q.pendingAuto.snap = snapshot
	} else {
		job := &saveJob[T]{seq: seq, snap: snapshot}
		q.pendingAuto = job
		q.jobs = append(q.jobs, job)
	}
	q.startWorkerLocked()
	return seq
}

// Submit 提交一次不可被合并跳过的明确保存，返回缓冲大小为 1 的结果通道。
func (q *SerialSaveQueue[T]) Submit(snapshot T) <-chan error {
	ch := make(chan error, 1)
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureCondLocked()
	if q.closed {
		ch <- ErrSaveQueueClosed
		return ch
	}
	q.stopTimerLocked()
	q.debounced = nil
	q.debouncedGen++
	q.dropPendingAutoLocked()

	q.nextSeq++
	seq := q.nextSeq
	snapCopy := snapshot
	q.latest = &snapCopy
	q.latestSeq = seq
	q.lastErr = nil
	q.pendingError = saveErrEvent{}

	job := &saveJob[T]{seq: seq, snap: snapshot, result: ch}
	q.jobs = append(q.jobs, job)
	q.startWorkerLocked()
	return ch
}

// SaveSync 同步等待一次明确提交保存落盘并返回结果。
func (q *SerialSaveQueue[T]) SaveSync(snapshot T) error {
	return <-q.Submit(snapshot)
}

// Flush 立即提升所有防抖任务并等待当前队列排空，返回最新版本的保存错误（若有）。
func (q *SerialSaveQueue[T]) Flush() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureCondLocked()
	q.promoteDebouncedLocked()
	for q.workerAlive || len(q.jobs) > 0 || q.debounced != nil {
		q.cond.Wait()
		q.promoteDebouncedLocked()
	}
	return q.lastErr
}

// RetryLatest 始终重新提交队列中记录的最新快照并等待其落盘结果，不捕获陈旧闭包。
func (q *SerialSaveQueue[T]) RetryLatest() error {
	q.mu.Lock()
	q.ensureCondLocked()
	if !q.closed && q.latest != nil && q.lastErr != nil {
		q.stopTimerLocked()
		q.debounced = nil
		q.debouncedGen++
		q.dropPendingAutoLocked()
		q.nextSeq++
		seq := q.nextSeq
		snapCopy := *q.latest
		q.latestSeq = seq
		q.lastErr = nil
		q.pendingError = saveErrEvent{}
		job := &saveJob[T]{seq: seq, snap: snapCopy}
		q.pendingAuto = job
		q.jobs = append(q.jobs, job)
		q.startWorkerLocked()
	}
	q.mu.Unlock()
	return q.Flush()
}

// DiscardPending 关闭队列并放弃所有尚未执行的任务，等待在途落盘结束后返回。
// 不会将未实际落盘的丢弃任务计入 SavedSeq。
func (q *SerialSaveQueue[T]) DiscardPending() {
	q.mu.Lock()
	q.ensureCondLocked()
	q.closed = true
	q.stopTimerLocked()
	q.debounced = nil
	q.debouncedGen++
	q.pendingAuto = nil
	q.pendingError = saveErrEvent{}
	var zeroSnap T
	for i, job := range q.jobs {
		job.snap = zeroSnap
		if job.result != nil {
			job.result <- ErrSaveQueueClosed
		}
		q.jobs[i] = nil
	}
	q.jobs = nil
	for q.workerAlive {
		q.cond.Wait()
	}
	q.latest = nil
	q.lastErr = nil
	q.mu.Unlock()
}

// LastError 返回最新快照最近一次保存失败的错误。
func (q *SerialSaveQueue[T]) LastError() error {
	q.mu.Lock()
	err := q.lastErr
	q.mu.Unlock()
	return err
}

// IsLatestError 在延迟 UI 回调执行时核验错误是否仍属于当前未保存版本。
func (q *SerialSaveQueue[T]) IsLatestError(seq uint64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.isLatestErrorLocked(seq)
}

func (q *SerialSaveQueue[T]) isLatestErrorLocked(seq uint64) bool {
	return !q.closed && seq != 0 && seq == q.latestSeq && seq == q.lastErrSeq && q.lastErr != nil
}

// SavedSeq 返回最近一次成功落盘的序号。
func (q *SerialSaveQueue[T]) SavedSeq() uint64 {
	q.mu.Lock()
	seq := q.savedSeq
	q.mu.Unlock()
	return seq
}

func (q *SerialSaveQueue[T]) stopTimerLocked() {
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
}

func (q *SerialSaveQueue[T]) promoteDebounced(gen uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.debounced == nil || q.debouncedGen != gen {
		return
	}
	q.promoteDebouncedLocked()
}

func (q *SerialSaveQueue[T]) promoteDebouncedLocked() {
	q.stopTimerLocked()
	if q.debounced == nil {
		return
	}
	job := q.debounced
	q.debounced = nil
	q.debouncedGen++
	q.dropPendingAutoLocked()
	q.pendingAuto = job
	q.jobs = append(q.jobs, job)
	q.startWorkerLocked()
}

func (q *SerialSaveQueue[T]) startWorkerLocked() {
	if !q.workerAlive && len(q.jobs) > 0 {
		q.workerAlive = true
		go q.workerLoop()
	}
}

func (q *SerialSaveQueue[T]) workerLoop() {
	for {
		q.mu.Lock()
		if len(q.jobs) == 0 {
			q.jobs = nil
			q.workerAlive = false
			q.ensureCondLocked()
			q.cond.Broadcast()
			q.mu.Unlock()
			return
		}
		job := q.jobs[0]
		q.jobs[0] = nil
		q.jobs = q.jobs[1:]
		if len(q.jobs) == 0 {
			q.jobs = nil
		}
		if job == q.pendingAuto {
			q.pendingAuto = nil
		}
		saveFn := q.saveFn
		q.mu.Unlock()

		var err error
		if saveFn != nil {
			err = callSaveFnSafe(saveFn, job.snap)
		}

		q.mu.Lock()
		if err == nil && job.seq > q.savedSeq {
			q.savedSeq = job.seq
		}
		closed := q.closed
		isLatest := !closed && job.seq == q.latestSeq && q.debounced == nil
		if isLatest {
			q.lastErr = err
			q.lastErrSeq = job.seq
			q.pendingError = saveErrEvent{}
		}
		if err != nil && isLatest && q.onError != nil {
			q.pendingError = saveErrEvent{seq: job.seq, err: err}
			if !q.errWorkerAlive {
				q.errWorkerAlive = true
				go q.errNotifyLoop()
			}
		}
		q.mu.Unlock()

		if job.result != nil {
			job.result <- err
		}
	}
}

func (q *SerialSaveQueue[T]) errNotifyLoop() {
	for {
		q.mu.Lock()
		if q.pendingError.err == nil {
			q.errWorkerAlive = false
			q.mu.Unlock()
			return
		}
		ev := q.pendingError
		q.pendingError = saveErrEvent{}
		onErr := q.onError
		latest := q.isLatestErrorLocked(ev.seq)
		q.mu.Unlock()

		if latest && onErr != nil {
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						reportPanic("uistore.save_queue_on_error", rec)
					}
				}()
				onErr(ev.seq, latest, ev.err)
			}()
		}
	}
}

func callSaveFnSafe[T any](saveFn func(T) error, snap T) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			reportPanic("uistore.save_queue_worker", rec)
			err = fmt.Errorf("save worker panic: %v", rec)
		}
	}()
	return saveFn(snap)
}
