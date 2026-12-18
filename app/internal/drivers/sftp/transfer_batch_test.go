package sftpdrv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/ssh"
	"golang.org/x/crypto/ssh"
)

func TestTransferQueueEnqueueBatchSingleNotificationLinearTime(t *testing.T) {
	t.Parallel()

	mgr := NewManager()
	q := NewTransferQueue(mgr, 2)

	// 占满并发槽位，确保精准验证 1000 项批量入队本身仅触发 1 次变更通知且不拉起 1000 个协程
	q.sem <- struct{}{}
	q.sem <- struct{}{}

	var changeCount atomic.Int64
	var snapshotItemsCopied atomic.Int64
	q.SetChangeHook(func() {
		changeCount.Add(1)
		snap := q.Snapshot()
		snapshotItemsCopied.Add(int64(len(snap)))
	})

	lease := &sshcore.Lease{
		HostID:  "batch-host",
		Profile: sshcore.HostProfile{ID: "batch-host", Name: "batch-node"},
		Client:  &ssh.Client{},
	}

	const batchN = 1000
	specs := make([]TransferSpec, batchN)
	opts := DefaultTransferOptions()
	for i := 0; i < batchN; i++ {
		name := fmt.Sprintf("file_%04d.txt", i)
		specs[i] = TransferSpec{
			Lease:      lease,
			Direction:  DirectionUpload,
			LocalPath:  filepath.Join("C:\\tmp", name),
			RemotePath: "/remote/" + name,
			FileName:   name,
			TotalBytes: int64(100 + i),
			Options:    &opts,
		}
	}

	t0 := time.Now()
	items := q.EnqueueBatch(specs)
	elapsed := time.Since(t0)

	if len(items) != batchN {
		t.Fatalf("EnqueueBatch returned %d items, want %d", len(items), batchN)
	}
	if got := changeCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 change notification for %d-item batch, got %d", batchN, got)
	}
	if got := snapshotItemsCopied.Load(); got != batchN {
		t.Fatalf("expected %d snapshot items copied (linear), got %d", batchN, got)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("1000-item EnqueueBatch took %v, expected fast linear time", elapsed)
	}

	snap := q.Snapshot()
	if len(snap) != batchN {
		t.Fatalf("Snapshot len = %d, want %d", len(snap), batchN)
	}
	// 最新倒序校验：最后入队的 file_0999.txt 在首项，最早入队的 file_0000.txt 在末项
	if snap[0].FileName != "file_0999.txt" || snap[batchN-1].FileName != "file_0000.txt" {
		t.Fatalf("unexpected reverse snapshot order: first=%q last=%q", snap[0].FileName, snap[batchN-1].FileName)
	}

	q.mu.Lock()
	activeWorkers := q.activeWorkers
	q.mu.Unlock()
	if activeWorkers > 2 {
		t.Fatalf("expected bounded workers <= 2 for 1000 queued items, got %d", activeWorkers)
	}

	// 取消全部待执行任务并释放并发槽位，验证 worker 干净退出无泄漏
	q.mu.Lock()
	for _, job := range q.jobs {
		if job.cancel != nil {
			job.cancel()
		}
		job.item.State = StateCanceled
	}
	q.mu.Unlock()
	<-q.sem
	<-q.sem

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		aw := q.activeWorkers
		q.mu.Unlock()
		if aw == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("transfer queue workers did not drain cleanly after cancellation")
}

func TestTransferQueueEnqueueBatchEndToEndUpload(t *testing.T) {
	remoteHome, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()

	tq := NewTransferQueue(mgr, 3)
	localDir := t.TempDir()

	const n = 8
	specs := make([]TransferSpec, 0, n)
	opts := DefaultTransferOptions()
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("batch_%02d.txt", i)
		lp := filepath.Join(localDir, name)
		body := fmt.Sprintf("payload-%02d", i)
		if err := os.WriteFile(lp, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		fn, remoteTarget := ResolveUploadRemoteTarget(lp, "~")
		optCopy := opts
		specs = append(specs, TransferSpec{
			Lease:      lease,
			Direction:  DirectionUpload,
			LocalPath:  lp,
			RemotePath: remoteTarget,
			FileName:   fn,
			TotalBytes: int64(len(body)),
			Options:    &optCopy,
		})
	}

	items := tq.EnqueueBatch(specs)
	if len(items) != n {
		t.Fatalf("EnqueueBatch len = %d, want %d", len(items), n)
	}
	for _, it := range items {
		waitTransferDone(t, tq, it.ID)
	}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("batch_%02d.txt", i)
		got, err := os.ReadFile(filepath.Join(remoteHome, name))
		want := fmt.Sprintf("payload-%02d", i)
		if err != nil || string(got) != want {
			t.Fatalf("remote %s mismatch: got=%q want=%q err=%v", name, string(got), want, err)
		}
	}
}

func TestTransferQueueBatchExecutionCoalescesNotificationsLinearTime(t *testing.T) {
	t.Parallel()

	mgr := NewManager()
	q := NewTransferQueue(mgr, 4)

	const batchN = 1000
	q.execJobFn = func(_ context.Context, job *transferJob) error {
		q.addDoneBytes(job, job.item.TotalBytes/2)
		runtime.Gosched()
		return nil
	}

	var (
		changeCount         atomic.Int64
		snapshotItemsCopied atomic.Int64
		lastRev             atomic.Uint64
		mu                  sync.Mutex
		lastSnap            []TransferItem
		doneOnce            sync.Once
		allDoneCh           = make(chan struct{})
	)
	q.SetChangeHook(func() {
		changeCount.Add(1)
		snap, rev := q.SnapshotWithRevision()
		snapshotItemsCopied.Add(int64(len(snap)))
		if prev := lastRev.Swap(rev); rev < prev {
			t.Errorf("queue revision moved backwards: prev=%d cur=%d", prev, rev)
		}
		completed := 0
		for _, it := range snap {
			if it.State == StateCompleted && it.DoneBytes == it.TotalBytes {
				completed++
			}
		}
		mu.Lock()
		lastSnap = snap
		mu.Unlock()
		if completed == batchN {
			doneOnce.Do(func() { close(allDoneCh) })
		}
	})

	lease := &sshcore.Lease{
		HostID:  "batch-coalesce-host",
		Profile: sshcore.HostProfile{ID: "batch-coalesce-host", Name: "batch-node"},
		Client:  &ssh.Client{},
	}
	specs := make([]TransferSpec, batchN)
	opts := DefaultTransferOptions()
	for i := 0; i < batchN; i++ {
		name := fmt.Sprintf("item_%04d.bin", i)
		specs[i] = TransferSpec{
			Lease:      lease,
			Direction:  DirectionUpload,
			LocalPath:  filepath.Join("C:\\tmp", name),
			RemotePath: "/remote/" + name,
			FileName:   name,
			TotalBytes: int64(1024 + i),
			Options:    &opts,
		}
	}

	t0 := time.Now()
	items := q.EnqueueBatch(specs)
	if len(items) != batchN {
		t.Fatalf("EnqueueBatch returned %d items, want %d", len(items), batchN)
	}

	select {
	case <-allDoneCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %d transfers to complete and notify via onChange (changes=%d)", batchN, changeCount.Load())
	}
	elapsed := time.Since(t0)

	// Wait for workers to exit and verify zero idle timers remain armed.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		idle := q.activeWorkers == 0 && q.runningWorkers == 0 && q.notifyTimer == nil && !q.notifyDirty
		q.mu.Unlock()
		if idle {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	q.mu.Lock()
	activeWorkers := q.activeWorkers
	timerNil := q.notifyTimer == nil
	dirty := q.notifyDirty
	q.mu.Unlock()
	if activeWorkers != 0 || !timerNil || dirty {
		t.Fatalf("expected clean idle queue after completion: activeWorkers=%d timerNil=%v dirty=%v", activeWorkers, timerNil, dirty)
	}

	gotChanges := changeCount.Load()
	gotCopied := snapshotItemsCopied.Load()
	if gotChanges < 2 || gotChanges > 40 {
		t.Fatalf("expected coalesced onChange notifications in [2, 40] for %d-item batch lifecycle, got %d (copied=%d, elapsed=%v)", batchN, gotChanges, gotCopied, elapsed)
	}
	if gotCopied > 40*batchN {
		t.Fatalf("expected linear snapshot copies <= %d, got %d", 40*batchN, gotCopied)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("1000-item batch lifecycle took %v, expected fast linear completion", elapsed)
	}

	mu.Lock()
	finalSnap := lastSnap
	mu.Unlock()
	if len(finalSnap) != batchN {
		t.Fatalf("final notified snapshot len = %d, want %d", len(finalSnap), batchN)
	}
	for i, it := range finalSnap {
		if it.State != StateCompleted || it.DoneBytes != it.TotalBytes {
			t.Fatalf("item %d (%s) not cleanly completed in final notification: state=%s done=%d total=%d", i, it.FileName, it.State, it.DoneBytes, it.TotalBytes)
		}
	}

	// Sustained multi-window batch: verify periodic coalesced timer ticks fire while running and stop cleanly at idle.
	t.Run("multi_window_coalesced_ticks", func(t *testing.T) {
		q2 := NewTransferQueue(NewManager(), 4)
		q2.notifyInterval = 15 * time.Millisecond

		var processed atomic.Int64
		q2.execJobFn = func(_ context.Context, job *transferJob) error {
			q2.addDoneBytes(job, job.item.TotalBytes/2)
			if processed.Add(1)%125 == 0 {
				time.Sleep(18 * time.Millisecond)
			}
			return nil
		}

		var (
			changes2  atomic.Int64
			copied2   atomic.Int64
			doneOnce2 sync.Once
			doneCh2   = make(chan struct{})
		)
		q2.SetChangeHook(func() {
			changes2.Add(1)
			snap := q2.Snapshot()
			copied2.Add(int64(len(snap)))
			doneCnt := 0
			for _, it := range snap {
				if it.State == StateCompleted {
					doneCnt++
				}
			}
			if doneCnt == batchN {
				doneOnce2.Do(func() { close(doneCh2) })
			}
		})

		q2.EnqueueBatch(specs)
		select {
		case <-doneCh2:
		case <-time.After(5 * time.Second):
			t.Fatalf("multi-window batch timed out (changes=%d)", changes2.Load())
		}

		deadline2 := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline2) {
			q2.mu.Lock()
			idle := q2.activeWorkers == 0 && q2.notifyTimer == nil && !q2.notifyDirty
			q2.mu.Unlock()
			if idle {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		q2.mu.Lock()
		idleOK := q2.activeWorkers == 0 && q2.notifyTimer == nil && !q2.notifyDirty
		q2.mu.Unlock()
		if !idleOK {
			t.Fatalf("multi-window queue left non-idle timer or worker behind")
		}
		if got := changes2.Load(); got < 3 || got > 40 {
			t.Fatalf("expected multi-window coalesced changes in [3, 40] for %d items, got %d (copied=%d)", batchN, got, copied2.Load())
		}
	})
}

func TestTransferQueueSustainedChangesCopyOnlyDirtyJobs(t *testing.T) {
	for _, n := range []int{64, 128} {
		q := NewTransferQueue(NewManager(), 3)
		q.notifyInterval = time.Millisecond
		q.execJobFn = func(context.Context, *transferJob) error {
			time.Sleep(4 * time.Millisecond)
			return nil
		}
		specs := make([]TransferSpec, n)
		lease := &sshcore.Lease{HostID: "stub", Client: &ssh.Client{}}
		for i := range specs {
			specs[i] = TransferSpec{Lease: lease, Direction: DirectionUpload, LocalPath: "mock", RemotePath: "mock", TotalBytes: 1}
		}
		done := make(chan int, 1)
		copied := 0
		completed := make(map[string]bool)
		q.SetChangeHook(func() {
			items, reset := q.TakeChanges()
			if reset != (copied == 0) {
				t.Errorf("unexpected reset=%v after %d copied rows", reset, copied)
			}
			copied += len(items)
			for _, it := range items {
				if it.State == StateCompleted {
					completed[it.ID] = true
				}
			}
			if len(completed) == n {
				select {
				case done <- copied:
				default:
				}
			}
		})
		q.EnqueueBatch(specs)
		select {
		case count := <-done:
			t.Logf("jobs=%d copied=%d", n, count)
			if count > n*3 {
				t.Fatalf("copied %d rows for %d jobs", count, n)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("queue did not deliver all completions")
		}
	}
}

func TestTransferQueueCancelAllSingleNotification(t *testing.T) {
	t.Parallel()

	mgr := NewManager()
	q := NewTransferQueue(mgr, 2)
	q.sem <- struct{}{}
	q.sem <- struct{}{}

	var changeCount atomic.Int64
	q.SetChangeHook(func() {
		changeCount.Add(1)
	})

	lease := &sshcore.Lease{
		HostID:  "cancel-all-host",
		Profile: sshcore.HostProfile{ID: "cancel-all-host", Name: "cancel-node"},
		Client:  &ssh.Client{},
	}
	const batchN = 500
	specs := make([]TransferSpec, batchN)
	for i := 0; i < batchN; i++ {
		specs[i] = TransferSpec{
			Lease:      lease,
			Direction:  DirectionUpload,
			LocalPath:  fmt.Sprintf("C:\\tmp\\c_%04d.txt", i),
			RemotePath: fmt.Sprintf("/remote/c_%04d.txt", i),
			FileName:   fmt.Sprintf("c_%04d.txt", i),
			TotalBytes: 64,
		}
	}
	q.EnqueueBatch(specs)
	if got := changeCount.Load(); got != 1 {
		t.Fatalf("expected 1 notification after EnqueueBatch, got %d", got)
	}

	canceled := q.CancelAll()
	if canceled != batchN {
		t.Fatalf("CancelAll returned %d, want %d", canceled, batchN)
	}
	if got := changeCount.Load(); got != 2 {
		t.Fatalf("expected single coalesced notification for CancelAll (%d items), got total=%d", batchN, got)
	}

	<-q.sem
	<-q.sem

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		idle := q.activeWorkers == 0 && q.notifyTimer == nil
		q.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("workers did not drain cleanly after CancelAll")
}
