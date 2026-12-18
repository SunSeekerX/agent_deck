package termemu

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSessionFrameCoalesceZeroIdleWakeupsAndHiddenFlush(t *testing.T) {
	st := newPipeMockStream()
	var dirtyCount atomic.Int64
	dirtyCh := make(chan struct{}, 64)

	sess := NewSession("idle-zero-wakeup-test", st, 80, 24, SessionHooks{
		OnDirty: func() {
			dirtyCount.Add(1)
			select {
			case dirtyCh <- struct{}{}:
			default:
			}
		},
	})
	defer sess.Close()

	// 1. 初始空闲期 300ms：合帧循环与定时器唤醒必须严格为 0 次
	iter0 := sess.coalesceLoopIter.Load()
	timer0 := sess.coalesceTimerHits.Load()
	dirty0 := dirtyCount.Load()
	time.Sleep(300 * time.Millisecond)

	if got := sess.coalesceLoopIter.Load() - iter0; got != 0 {
		t.Fatalf("expected 0 frameCoalesceLoop wakeups during initial 300ms idle, got %d", got)
	}
	if got := sess.coalesceTimerHits.Load() - timer0; got != 0 {
		t.Fatalf("expected 0 coalesce timer ticks during initial 300ms idle, got %d", got)
	}
	if got := dirtyCount.Load() - dirty0; got != 0 {
		t.Fatalf("expected 0 OnDirty callbacks during initial 300ms idle, got %d", got)
	}

	// 2. 突发多批字节：按 ~16ms 合帧合并刷新（显著少于写入批数），且刷新后包含完整内容
	const burstBatches = 24
	tBurstStart := time.Now()
	for i := 0; i < burstBatches; i++ {
		st.feed(fmt.Sprintf("burst-line-%02d\r\n", i))
	}

	waitUntil(t, 2*time.Second, func() bool {
		return dirtyCount.Load() > dirty0 && strings.Contains(snapshotPlainText(sess.Snapshot()), "burst-line-23")
	}, "coalesced flush after burst output")

	// 给当前合帧窗口一个极短收尾时间后确认合并效果
	time.Sleep(40 * time.Millisecond)
	burstDirty := dirtyCount.Load() - dirty0
	burstTimers := sess.coalesceTimerHits.Load() - timer0
	if burstDirty < 1 {
		t.Fatalf("expected at least 1 OnDirty after burst, got %d", burstDirty)
	}
	if burstDirty >= burstBatches {
		t.Fatalf("expected burst output to coalesce (< %d OnDirty calls), got %d in %v", burstBatches, burstDirty, time.Since(tBurstStart))
	}
	if burstTimers < 1 {
		t.Fatalf("expected >= 1 coalesce timer hit after burst, got %d", burstTimers)
	}

	// 3. 突发结束后再空闲 300ms：必须立即恢复 0 次唤醒
	iterAfterBurst := sess.coalesceLoopIter.Load()
	timerAfterBurst := sess.coalesceTimerHits.Load()
	dirtyAfterBurst := dirtyCount.Load()
	time.Sleep(300 * time.Millisecond)

	if got := sess.coalesceLoopIter.Load() - iterAfterBurst; got != 0 {
		t.Fatalf("expected 0 loop wakeups during post-burst 300ms idle, got %d", got)
	}
	if got := sess.coalesceTimerHits.Load() - timerAfterBurst; got != 0 {
		t.Fatalf("expected 0 timer ticks during post-burst 300ms idle, got %d", got)
	}
	if got := dirtyCount.Load() - dirtyAfterBurst; got != 0 {
		t.Fatalf("expected 0 OnDirty during post-burst 300ms idle, got %d", got)
	}

	// 4. 隐藏期间收到输出：不触发 OnDirty 且不唤醒合帧循环；切回可见时立刻刷新一次，零内容遗漏
	sess.SetVisible(false)
	time.Sleep(25 * time.Millisecond)
	iterHidden := sess.coalesceLoopIter.Load()
	timerHidden := sess.coalesceTimerHits.Load()
	dirtyHidden := dirtyCount.Load()

	st.feed("hidden-output-part-1\r\n")
	st.feed("hidden-output-part-2\r\n")
	waitUntil(t, 2*time.Second, func() bool {
		return strings.Contains(sess.TailPlainText(10), "hidden-output-part-2")
	}, "hidden session vt state updated")
	time.Sleep(120 * time.Millisecond)

	if got := dirtyCount.Load() - dirtyHidden; got != 0 {
		t.Fatalf("expected 0 OnDirty while session hidden, got %d", got)
	}
	if got := sess.coalesceLoopIter.Load() - iterHidden; got != 0 {
		t.Fatalf("expected 0 coalesce loop wakeups while session hidden, got %d", got)
	}
	if got := sess.coalesceTimerHits.Load() - timerHidden; got != 0 {
		t.Fatalf("expected 0 timer ticks while session hidden, got %d", got)
	}

	// 切回可见：通过显式唤醒信号立刻刷新一次
	sess.SetVisible(true)
	waitUntil(t, 1*time.Second, func() bool {
		return dirtyCount.Load() > dirtyHidden
	}, "immediate OnDirty flush on SetVisible(true)")

	if snapText := snapshotPlainText(sess.Snapshot()); !strings.Contains(snapText, "hidden-output-part-2") {
		t.Fatalf("expected hidden output present immediately after SetVisible(true), got %q", snapText)
	}

	// 恢复可见刷新后再空闲 300ms，依旧保持 0 次唤醒
	time.Sleep(30 * time.Millisecond)
	iterFinal := sess.coalesceLoopIter.Load()
	timerFinal := sess.coalesceTimerHits.Load()
	time.Sleep(300 * time.Millisecond)
	if got := sess.coalesceLoopIter.Load() - iterFinal; got != 0 {
		t.Fatalf("expected 0 loop wakeups in final 300ms idle, got %d", got)
	}
	if got := sess.coalesceTimerHits.Load() - timerFinal; got != 0 {
		t.Fatalf("expected 0 timer ticks in final 300ms idle, got %d", got)
	}
}
