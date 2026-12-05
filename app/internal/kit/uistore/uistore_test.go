package uistore

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRevisionAndMemo(t *testing.T) {
	var agentsRev Revision
	var verRev Revision

	type filterKey struct {
		aRev  uint64
		vRev  uint64
		env   string
		query string
	}

	var memo Memo[filterKey, []string]
	if _, ok := memo.Peek(); ok {
		t.Fatal("expected empty memo before first Get")
	}

	computes := 0
	get := func(env, q string) []string {
		key := filterKey{aRev: agentsRev.Value(), vRev: verRev.Value(), env: env, query: q}
		return memo.Get(key, func() []string {
			computes++
			return []string{env, q}
		})
	}

	// 零值 Revision 首次调用即应命中缓存
	got1 := get("windows", "claude")
	got2 := get("windows", "claude")
	if computes != 1 || !reflect.DeepEqual(got1, []string{"windows", "claude"}) || !reflect.DeepEqual(got2, got1) {
		t.Fatalf("expected single compute and cached hit, computes=%d got=%v", computes, got2)
	}
	if peeked, ok := memo.Peek(); !ok || len(peeked) != 2 {
		t.Fatalf("expected valid Peek result, ok=%v val=%v", ok, peeked)
	}

	// 仅变更筛选键触发重算
	_ = get("wsl", "claude")
	if computes != 2 {
		t.Fatalf("expected recompute on filter change, computes=%d", computes)
	}

	// 任一依赖 Store 版本递增触发重算
	agentsRev.Bump()
	_ = get("wsl", "claude")
	if computes != 3 {
		t.Fatalf("expected recompute after agentsRev bump, computes=%d", computes)
	}
	verRev.Bump()
	_ = get("wsl", "claude")
	if computes != 4 {
		t.Fatalf("expected recompute after verRev bump, computes=%d", computes)
	}

	// Invalidate 后强制重算
	memo.Invalidate()
	if _, ok := memo.Peek(); ok {
		t.Fatal("expected empty Peek after Invalidate")
	}
	_ = get("wsl", "claude")
	if computes != 5 {
		t.Fatalf("expected recompute after Invalidate, computes=%d", computes)
	}
}

func TestMemoHitZeroAllocs(t *testing.T) {
	type k struct {
		rev uint64
		env string
	}
	var m Memo[k, int]
	key := k{rev: 1, env: "windows"}
	_ = m.Get(key, func() int { return 42 })

	allocs := testing.AllocsPerRun(200, func() {
		v := m.Get(key, func() int { return 99 })
		if v != 42 {
			t.Fatalf("unexpected memo value: %d", v)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on Memo hit, got %v", allocs)
	}
}

func TestEventBusTypedOrderReentrantAndUnsubscribe(t *testing.T) {
	type agentChanged struct{ Key string }
	type configChanged struct{ Section string }

	bus := NewEventBus()
	var trace []string

	var unsubB func()
	unsubA := Subscribe(bus, func(e agentChanged) {
		trace = append(trace, "A:"+e.Key)
		// 派发期间取消下游订阅者 B，B 不应被调用
		if unsubB != nil {
			unsubB()
		}
		// 派发期间重入发布另一种事件，不能死锁
		Publish(bus, configChanged{Section: "agents"})
	})
	unsubB = Subscribe(bus, func(e agentChanged) {
		trace = append(trace, "B:"+e.Key)
	})
	unsubC := Subscribe(bus, func(e agentChanged) {
		trace = append(trace, "C:"+e.Key)
	})
	unsubCfg := Subscribe(bus, func(e configChanged) {
		trace = append(trace, "CFG:"+e.Section)
	})

	if !HasSubscribers[agentChanged](bus) || bus.SubscriberCount() != 4 {
		t.Fatalf("unexpected subscriber count: %d", bus.SubscriberCount())
	}

	Publish(bus, agentChanged{Key: "win:claude"})
	want := []string{"A:win:claude", "CFG:agents", "C:win:claude"}
	if !reflect.DeepEqual(trace, want) {
		t.Fatalf("dispatch trace mismatch: got %v want %v", trace, want)
	}

	// 幂等重复取消安全
	unsubB()
	unsubA()
	unsubC()
	unsubCfg()
	if HasSubscribers[agentChanged](bus) || bus.SubscriberCount() != 0 {
		t.Fatalf("expected 0 subscribers after unsubscribe, got %d", bus.SubscriberCount())
	}

	// Clear 清空并停用
	Subscribe(bus, func(e agentChanged) {
		t.Fatal("handler should not fire after Clear")
	})
	bus.Clear()
	Publish(bus, agentChanged{Key: "after-clear"})
	if bus.SubscriberCount() != 0 {
		t.Fatalf("expected 0 subscribers after Clear, got %d", bus.SubscriberCount())
	}

	// nil bus 安全不 panic
	Publish((*EventBus)(nil), agentChanged{Key: "nil"})
	Subscribe((*EventBus)(nil), func(agentChanged) {})()
}

func TestEventBusPublishZeroAllocsFastPath(t *testing.T) {
	type ping struct{ N int }
	bus := NewEventBus()
	sum := 0
	unsub := Subscribe(bus, func(e ping) { sum += e.N })
	defer unsub()

	allocs := testing.AllocsPerRun(200, func() {
		Publish(bus, ping{N: 1})
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for small subscriber publish, got %v", allocs)
	}
	if sum == 0 {
		t.Fatal("expected handler invocations")
	}
}

func TestLatestRunnerDropsStaleAndCancelsPrevious(t *testing.T) {
	var runner LatestRunner
	callbacks := make(chan func(), 8)
	dispatch := func(fn func()) { callbacks <- fn }

	firstStarted := make(chan struct{})
	firstCancelled := make(chan struct{})
	releaseFirst := make(chan struct{})

	var applied []string
	RunLatest(&runner, context.Background(), dispatch, func(ctx context.Context) string {
		close(firstStarted)
		select {
		case <-ctx.Done():
			close(firstCancelled)
		case <-releaseFirst:
		}
		return "stale-1"
	}, func(v string) {
		applied = append(applied, v)
	})

	<-firstStarted

	// 启动第二轮任务，自动取消第一轮
	RunLatest(&runner, context.Background(), dispatch, func(ctx context.Context) string {
		return "fresh-2"
	}, func(v string) {
		applied = append(applied, v)
	})

	select {
	case <-firstCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("expected first run context to be cancelled on supersede")
	}

	select {
	case fn := <-callbacks:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second run UI callback")
	}

	if !reflect.DeepEqual(applied, []string{"fresh-2"}) {
		t.Fatalf("unexpected applied values: %v", applied)
	}
	if runner.Running() {
		t.Fatal("expected runner not running after finish")
	}
}

func TestLatestRunnerInvalidateDropsQueuedCallback(t *testing.T) {
	// 复现 agent_refresh_safety 场景：后台任务已把回调送入 UI 队列，
	// 但在回调执行前用户完成了本地同步切换并调用 Invalidate()，迟到回调必须被丢弃。
	var runner LatestRunner
	callbacks := make(chan func(), 4)
	dispatch := func(fn func()) { callbacks <- fn }

	called := false
	RunLatest(&runner, context.Background(), dispatch, func(ctx context.Context) string {
		return "late-refresh"
	}, func(string) {
		called = true
	})

	var queued func()
	select {
	case queued = <-callbacks:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued callback")
	}

	runner.Invalidate()
	queued()

	if called {
		t.Fatal("stale queued callback must not run after Invalidate")
	}
	if runner.Running() {
		t.Fatal("expected runner idle after Invalidate")
	}
}

func TestLatestRunnerParentTimeoutStillAppliesError(t *testing.T) {
	var runner LatestRunner
	done := make(chan error, 1)

	parent, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	RunLatest(&runner, parent, nil, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}, func(err error) {
		done <- err
	})

	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected onApply to run on parent timeout so UI can clear loading")
	}
	if runner.Running() {
		t.Fatal("expected runner idle after parent timeout apply")
	}
}

func TestKeyedLatestRunnerIsolationAndCleanup(t *testing.T) {
	var kr KeyedLatestRunner[string]
	callbacks := make(chan func(), 8)
	dispatch := func(fn func()) { callbacks <- fn }

	a1Started := make(chan struct{})
	a1Cancelled := make(chan struct{})
	bRelease := make(chan struct{})

	var mu sync.Mutex
	results := map[string]string{}

	RunKeyedLatest(&kr, "win:claude", context.Background(), dispatch, func(ctx context.Context) string {
		close(a1Started)
		<-ctx.Done()
		close(a1Cancelled)
		return "claude-old"
	}, func(v string) {
		mu.Lock()
		results["win:claude"] = v
		mu.Unlock()
	})

	RunKeyedLatest(&kr, "wsl:codex", context.Background(), dispatch, func(ctx context.Context) string {
		<-bRelease
		return "codex-v1"
	}, func(v string) {
		mu.Lock()
		results["wsl:codex"] = v
		mu.Unlock()
	})

	<-a1Started
	if kr.RunningCount() != 2 {
		t.Fatalf("expected 2 running keys, got %d", kr.RunningCount())
	}

	// 仅覆盖 win:claude，不应影响 wsl:codex
	RunKeyedLatest(&kr, "win:claude", context.Background(), dispatch, func(ctx context.Context) string {
		return "claude-new"
	}, func(v string) {
		mu.Lock()
		results["win:claude"] = v
		mu.Unlock()
	})

	select {
	case <-a1Cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("expected old claude run cancelled")
	}

	close(bRelease)

	for i := 0; i < 2; i++ {
		select {
		case fn := <-callbacks:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for callback %d", i)
		}
	}

	if results["win:claude"] != "claude-new" || results["wsl:codex"] != "codex-v1" {
		t.Fatalf("unexpected keyed results: %v", results)
	}
	if kr.RunningCount() != 0 {
		t.Fatalf("expected idle slots cleaned up, got %d", kr.RunningCount())
	}

	// CancelAll 取消全部在途任务
	ctx1, _ := kr.Begin("k1", context.Background())
	ctx2, _ := kr.Begin("k2", context.Background())
	kr.CancelAll()
	if ctx1.Err() == nil || ctx2.Err() == nil || kr.RunningCount() != 0 {
		t.Fatalf("expected CancelAll to cancel all slots and clear map")
	}
}

func TestSerialSaveQueueCoalesceSubmitFlushAndRetry(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})

	var mu sync.Mutex
	var written []string
	var failOnce atomic.Bool
	failOnce.Store(true)
	var errEvents []string

	q := NewSerialSaveQueue(func(snap string) error {
		mu.Lock()
		callNum := len(written)
		mu.Unlock()
		if callNum == 0 {
			close(firstStarted)
			<-releaseFirst
		}
		if snap == "fail-then-ok" && failOnce.Swap(false) {
			return errors.New("disk busy")
		}
		mu.Lock()
		written = append(written, snap)
		mu.Unlock()
		return nil
	}, func(seq uint64, latest bool, err error) {
		mu.Lock()
		errEvents = append(errEvents, err.Error())
		mu.Unlock()
	})

	// 1. 首个任务占用工作协程期间，连续高频 Enqueue 应合并为最后一次快照
	q.Enqueue("v1", 0)
	<-firstStarted
	q.Enqueue("v2-dropped", 0)
	q.Enqueue("v3-dropped", 0)
	q.Enqueue("v4-coalesced", 0)
	close(releaseFirst)

	if err := q.Flush(); err != nil {
		t.Fatalf("unexpected Flush error: %v", err)
	}
	mu.Lock()
	gotPhase1 := append([]string(nil), written...)
	mu.Unlock()
	if !reflect.DeepEqual(gotPhase1, []string{"v1", "v4-coalesced"}) {
		t.Fatalf("expected coalesced writes [v1 v4-coalesced], got %v", gotPhase1)
	}

	// 2. 防抖任务会被更晚的明确 Submit 取代，且 Submit 后紧跟的自动保存不吞掉 Submit 结果
	q.Enqueue("debounced-stale", 200*time.Millisecond)
	commitCh := q.Submit("explicit-commit")
	q.Enqueue("post-commit-auto", 0)
	if err := <-commitCh; err != nil {
		t.Fatalf("explicit Submit failed: %v", err)
	}
	if err := q.Flush(); err != nil {
		t.Fatalf("Flush after submit failed: %v", err)
	}
	mu.Lock()
	gotPhase2 := append([]string(nil), written...)
	mu.Unlock()
	wantPhase2 := []string{"v1", "v4-coalesced", "explicit-commit", "post-commit-auto"}
	if !reflect.DeepEqual(gotPhase2, wantPhase2) {
		t.Fatalf("expected phase2 writes %v, got %v", wantPhase2, gotPhase2)
	}

	// 3. 失败后 RetryLatest 始终重试最新快照并成功清除错误
	q.Enqueue("fail-then-ok", 0)
	if err := q.Flush(); err == nil {
		t.Fatal("expected initial failure for fail-then-ok")
	}
	if q.LastError() == nil {
		t.Fatal("expected LastError retained before retry")
	}
	if err := q.RetryLatest(); err != nil {
		t.Fatalf("expected RetryLatest to succeed, got %v", err)
	}
	if q.LastError() != nil {
		t.Fatalf("expected LastError cleared after retry, got %v", q.LastError())
	}

	// 4. DiscardPending 立即结束阻塞的未开始 Submit 并拒绝后续提交
	blockStart := make(chan struct{})
	blockRelease := make(chan struct{})
	q2 := NewSerialSaveQueue(func(s string) error {
		if s == "in-flight" {
			close(blockStart)
			<-blockRelease
		}
		return nil
	}, nil)
	q2.Enqueue("in-flight", 0)
	<-blockStart
	pendingCh := q2.Submit("queued-unstarted")

	discardDone := make(chan struct{})
	go func() {
		q2.DiscardPending()
		close(discardDone)
	}()

	select {
	case err := <-pendingCh:
		if !errors.Is(err, ErrSaveQueueClosed) {
			t.Fatalf("expected ErrSaveQueueClosed for discarded submit, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected pending Submit unblocked on DiscardPending")
	}

	close(blockRelease)
	select {
	case <-discardDone:
	case <-time.After(3 * time.Second):
		t.Fatal("DiscardPending timed out waiting for in-flight write")
	}

	if err := q2.SaveSync("after-close"); !errors.Is(err, ErrSaveQueueClosed) {
		t.Fatalf("expected ErrSaveQueueClosed after close, got %v", err)
	}
}

func TestSerialSaveQueueErrorCallbackReentrancy(t *testing.T) {
	t.Run("retry_latest", func(t *testing.T) {
		entered := make(chan struct{})
		returned := make(chan error, 1)
		var attempts atomic.Int32
		var q *SerialSaveQueue[string]
		q = NewSerialSaveQueue(func(s string) error {
			if attempts.Add(1) == 1 {
				return errors.New("temporary write failure")
			}
			return nil
		}, func(_ uint64, latest bool, _ error) {
			if !latest {
				return
			}
			close(entered)
			returned <- q.RetryLatest()
		})

		q.Enqueue("snapshot", 0)
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for onError callback")
		}
		select {
		case err := <-returned:
			if err != nil {
				t.Fatalf("RetryLatest inside onError failed: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("deadlock calling RetryLatest synchronously inside onError")
		}
		if got := attempts.Load(); got != 2 {
			t.Fatalf("expected 2 save attempts, got %d", got)
		}
		if q.SavedSeq() != 2 || q.LastError() != nil {
			t.Fatalf("expected savedSeq=2 lastErr=nil, got savedSeq=%d lastErr=%v", q.SavedSeq(), q.LastError())
		}
	})

	t.Run("save_sync", func(t *testing.T) {
		returned := make(chan error, 1)
		var q *SerialSaveQueue[string]
		q = NewSerialSaveQueue(func(s string) error {
			if s == "bad" {
				return errors.New("write failed")
			}
			return nil
		}, func(_ uint64, _ bool, _ error) {
			returned <- q.SaveSync("recovered")
		})

		q.Enqueue("bad", 0)
		select {
		case err := <-returned:
			if err != nil {
				t.Fatalf("SaveSync inside onError failed: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("deadlock calling SaveSync synchronously inside onError")
		}
		if q.SavedSeq() != 2 {
			t.Fatalf("expected savedSeq=2, got %d", q.SavedSeq())
		}
	})

	t.Run("discard_pending", func(t *testing.T) {
		done := make(chan struct{})
		var q *SerialSaveQueue[string]
		q = NewSerialSaveQueue(func(s string) error {
			return errors.New("fatal write failure")
		}, func(_ uint64, _ bool, _ error) {
			q.DiscardPending()
			close(done)
		})

		q.Enqueue("bad", 0)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("deadlock calling DiscardPending synchronously inside onError")
		}
		if q.SavedSeq() != 0 {
			t.Fatalf("expected savedSeq=0 after failed write + discard, got %d", q.SavedSeq())
		}
	})
}

func TestSerialSaveQueueDebouncedCoalescingDropsObsoleteSnapshots(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	type snapshot struct {
		n    int
		data []byte
	}
	var mu sync.Mutex
	var savedNums []int

	q := NewSerialSaveQueue(func(s snapshot) error {
		if s.n == 0 {
			close(started)
			<-release
		}
		mu.Lock()
		savedNums = append(savedNums, s.n)
		mu.Unlock()
		return nil
	}, nil)

	q.Enqueue(snapshot{n: 0}, 0)
	<-started

	for i := 1; i <= 32; i++ {
		q.Enqueue(snapshot{n: i, data: make([]byte, 64*1024)}, time.Millisecond)
		deadline := time.Now().Add(2 * time.Second)
		for {
			q.mu.Lock()
			promoted := q.debounced == nil
			q.mu.Unlock()
			if promoted {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("debounced timer did not promote in time")
			}
			time.Sleep(time.Millisecond)
		}
	}

	q.mu.Lock()
	queued := len(q.jobs)
	var tailNum int
	if queued == 1 {
		tailNum = q.jobs[0].snap.n
	}
	q.mu.Unlock()
	if queued != 1 || tailNum != 32 {
		t.Fatalf("expected exactly 1 retained snapshot (n=32), got queued=%d tailNum=%d", queued, tailNum)
	}

	// 验证明确 Submit 与防抖 Enqueue 混排时同样不保留过期自动保存且不丢明确提交
	commitCh := q.Submit(snapshot{n: 100})
	q.Enqueue(snapshot{n: 101}, 0)
	q.Enqueue(snapshot{n: 102}, 0)
	q.mu.Lock()
	mixedLen := len(q.jobs)
	q.mu.Unlock()
	if mixedLen != 2 {
		t.Fatalf("expected [explicit(100), auto(102)] len=2, got %d", mixedLen)
	}

	close(release)
	if err := <-commitCh; err != nil {
		t.Fatalf("explicit commit failed: %v", err)
	}
	if err := q.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	mu.Lock()
	got := append([]int(nil), savedNums...)
	mu.Unlock()
	if !reflect.DeepEqual(got, []int{0, 100, 102}) {
		t.Fatalf("expected writes [0 100 102], got %v", got)
	}
}

func TestSerialSaveQueueDiscardPreservesActualSavedSeq(t *testing.T) {
	t.Run("discard_before_any_write", func(t *testing.T) {
		var writes atomic.Int32
		q := NewSerialSaveQueue(func(s string) error {
			writes.Add(1)
			return nil
		}, nil)
		submitted := q.Enqueue("never-written", time.Hour)
		q.DiscardPending()
		if submitted != 1 || writes.Load() != 0 || q.SavedSeq() != 0 {
			t.Fatalf("expected submitted=1 writes=0 savedSeq=0, got submitted=%d writes=%d savedSeq=%d", submitted, writes.Load(), q.SavedSeq())
		}
	})

	t.Run("discard_preserves_prior_saved_seq", func(t *testing.T) {
		q := NewSerialSaveQueue(func(s string) error { return nil }, nil)
		if err := q.SaveSync("persisted"); err != nil {
			t.Fatalf("SaveSync failed: %v", err)
		}
		if q.SavedSeq() != 1 {
			t.Fatalf("expected savedSeq=1 after SaveSync, got %d", q.SavedSeq())
		}
		q.Enqueue("abandoned-debounced", time.Hour)
		q.DiscardPending()
		if q.SavedSeq() != 1 {
			t.Fatalf("expected savedSeq to remain 1 after discarding seq 2, got %d", q.SavedSeq())
		}
	})

	t.Run("discard_keeps_completed_inflight_seq", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		q := NewSerialSaveQueue(func(s string) error {
			if s == "in-flight" {
				close(started)
				<-release
			}
			return nil
		}, nil)
		q.Enqueue("in-flight", 0)
		<-started
		pendingCh := q.Submit("discarded-second")

		done := make(chan struct{})
		go func() {
			q.DiscardPending()
			close(done)
		}()

		if err := <-pendingCh; !errors.Is(err, ErrSaveQueueClosed) {
			t.Fatalf("expected ErrSaveQueueClosed, got %v", err)
		}
		close(release)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("DiscardPending timed out")
		}
		if q.SavedSeq() != 1 {
			t.Fatalf("expected savedSeq=1 for completed in-flight write, got %d", q.SavedSeq())
		}
	})
}

func TestOverlayStackPriorityBlockingAndEscape(t *testing.T) {
	var stack OverlayStack[string, int]

	toastOpen := true
	drawerOpen := true
	modalOpen := true
	criticalOpen := true
	var rendered []string

	stack.Register(OverlaySpec[string, int]{
		ID:     "confirm_modal",
		Kind:   OverlayModal,
		Order:  10,
		IsOpen: func() bool { return modalOpen },
		OnEscape: func() bool {
			modalOpen = false
			return true
		},
		Render: func(c string, p int) { rendered = append(rendered, "modal") },
	})
	stack.Register(OverlaySpec[string, int]{
		ID:     "toast",
		Kind:   OverlayPassive,
		Order:  0,
		IsOpen: func() bool { return toastOpen },
		Render: func(c string, p int) { rendered = append(rendered, "toast") },
	})
	stack.Register(OverlaySpec[string, int]{
		ID:     "editor_drawer",
		Kind:   OverlayDrawer,
		Order:  5,
		IsOpen: func() bool { return drawerOpen },
		OnEscape: func() bool {
			drawerOpen = false
			return true
		},
		Render: func(c string, p int) { rendered = append(rendered, "drawer") },
	})
	stack.Register(OverlaySpec[string, int]{
		ID:     "quit_guard",
		Kind:   OverlayCritical,
		Order:  0,
		IsOpen: func() bool { return criticalOpen },
		// 故意不提供 OnEscape：阻塞态关键弹窗不得让 Esc 穿透到底层
		Render: func(c string, p int) { rendered = append(rendered, "critical") },
	})

	stack.RenderAll("ctx", 1)
	if !reflect.DeepEqual(rendered, []string{"toast", "drawer", "modal", "critical"}) {
		t.Fatalf("unexpected z-order render sequence: %v", rendered)
	}

	if !stack.HasBlockingModal() || !stack.HasOpenDrawer() || stack.TopOpenID() != "quit_guard" {
		t.Fatalf("unexpected overlay state: blocking=%v drawer=%v top=%s", stack.HasBlockingModal(), stack.HasOpenDrawer(), stack.TopOpenID())
	}

	// 顶层无 OnEscape 的 Critical 弹窗必须消费 Esc，防止误关下层 modal/drawer
	if !stack.HandleEscape() || !modalOpen || !drawerOpen {
		t.Fatalf("critical modal without OnEscape must block Escape from leaking")
	}

	// 关闭 critical 后，依次关闭 modal -> drawer -> 最终返回 false
	criticalOpen = false
	if stack.TopOpenID() != "confirm_modal" {
		t.Fatalf("expected confirm_modal on top, got %s", stack.TopOpenID())
	}
	if !stack.HandleEscape() || modalOpen {
		t.Fatal("expected Escape to close confirm_modal")
	}
	if stack.HasBlockingModal() {
		t.Fatal("expected HasBlockingModal false when only drawer and toast remain open")
	}
	if !stack.HandleEscape() || drawerOpen {
		t.Fatal("expected Escape to close editor_drawer")
	}
	if stack.HandleEscape() {
		t.Fatal("expected Escape not consumed when only passive toast is open")
	}

	// 校验 SkipRenderWhenClosed
	rendered = nil
	stack.Register(OverlaySpec[string, int]{
		ID:                   "lazy_modal",
		Kind:                 OverlayModal,
		Order:                20,
		SkipRenderWhenClosed: true,
		IsOpen:               func() bool { return false },
		Render:               func(c string, p int) { rendered = append(rendered, "lazy") },
	})
	stack.RenderAll("ctx", 1)
	for _, r := range rendered {
		if r == "lazy" {
			t.Fatal("expected SkipRenderWhenClosed layer skipped when closed")
		}
	}
	if !stack.Unregister("lazy_modal") || stack.Len() != 4 {
		t.Fatalf("expected lazy_modal unregistered cleanly, len=%d", stack.Len())
	}
}

func TestConcurrencyRaceStress(t *testing.T) {
	// 1. EventBus 并发订阅/退订/发布
	type tickEvt struct{ ID int }
	bus := NewEventBus()
	var wg sync.WaitGroup
	var fired atomic.Int64
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				unsub := Subscribe(bus, func(e tickEvt) {
					fired.Add(1)
				})
				Publish(bus, tickEvt{ID: id*100 + i})
				unsub()
			}
		}(g)
	}
	wg.Wait()
	if bus.SubscriberCount() != 0 {
		t.Fatalf("expected 0 leaked subscribers, got %d", bus.SubscriberCount())
	}

	// 2. KeyedLatestRunner 高并发抢占与清理
	var kr KeyedLatestRunner[int]
	var applied atomic.Int64
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := id % 4
			for i := 0; i < 20; i++ {
				RunKeyedLatest(&kr, key, context.Background(), nil, func(ctx context.Context) int {
					return i
				}, func(int) {
					applied.Add(1)
				})
			}
		}(g)
	}
	wg.Wait()
	kr.CancelAll()
	if kr.RunningCount() != 0 {
		t.Fatalf("expected 0 running keys after CancelAll, got %d", kr.RunningCount())
	}

	// 3. SerialSaveQueue 并发 Enqueue / Submit / Flush
	var saveCount atomic.Int64
	var lastSaved atomic.Int64
	q := NewSerialSaveQueue(func(v int64) error {
		saveCount.Add(1)
		lastSaved.Store(v)
		return nil
	}, nil)
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(base int64) {
			defer wg.Done()
			for i := int64(1); i <= 15; i++ {
				if i%5 == 0 {
					_ = q.SaveSync(base*100 + i)
				} else {
					q.Enqueue(base*100+i, 2*time.Millisecond)
				}
			}
		}(int64(g + 1))
	}
	wg.Wait()
	if err := q.Flush(); err != nil {
		t.Fatalf("concurrent Flush failed: %v", err)
	}
	if saveCount.Load() == 0 || lastSaved.Load() == 0 {
		t.Fatalf("expected saves executed, count=%d last=%d", saveCount.Load(), lastSaved.Load())
	}
	q.DiscardPending()
}
