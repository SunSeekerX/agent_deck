package termkit

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type blockingStreamWriter struct {
	mu          sync.Mutex
	enteredOnce sync.Once
	enteredCh   chan struct{}
	releaseCh   chan struct{}
	writes      atomic.Int32
	buf         bytes.Buffer
}

func (w *blockingStreamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes.Add(1)
	w.enteredOnce.Do(func() {
		close(w.enteredCh)
	})
	<-w.releaseCh
	return w.buf.Write(p)
}

func (w *blockingStreamWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestReconnectableConnSetStreamLoggerConcurrentDetachWaitsWithoutDeadlock(t *testing.T) {
	t.Parallel()
	pty := newMockPTYConn(0)
	conn := NewReconnectableConn(ReconnectableOptions{
		InitialConn:       pty,
		InitialExitCodeFn: func() int { return 0 },
		DisableKeepAlive:  true,
	})
	defer conn.Close()

	writer := &blockingStreamWriter{
		enteredCh: make(chan struct{}),
		releaseCh: make(chan struct{}),
	}
	conn.SetStreamLogger(writer)

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 256)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()

	// 推送第一批字节并确认读协程正阻塞在外部 writer.Write（且已持有 writer.mu）
	go pty.PushOutput("committed-stream-1\n")
	select {
	case <-writer.enteredCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream logger Write to enter")
	}

	// 并发调用 SetStreamLogger(nil) 解绑：不得与正在阻塞中的 Write 产生 AB-BA 死锁，且必须等待在途 Write 完成
	detachDone := make(chan struct{})
	go func() {
		defer close(detachDone)
		conn.SetStreamLogger(nil)
	}()

	// 解绑在 Write 放行前必须保持阻塞等待，避免提前释放底层资源
	select {
	case <-detachDone:
		t.Fatal("SetStreamLogger(nil) returned while in-flight Write was still blocked")
	case <-time.After(40 * time.Millisecond):
	}

	// 放行在途写入，验证解绑立即完成且已提交字节完整保留
	close(writer.releaseCh)
	select {
	case <-detachDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SetStreamLogger(nil) deadlocked after releasing in-flight Write")
	}

	if got := writer.String(); got != "committed-stream-1\n" {
		t.Fatalf("committed bytes lost or corrupted: got %q", got)
	}

	// 解绑完成后继续推送输出，绝不能再调用旧 writer.Write
	beforeCount := writer.writes.Load()
	go pty.PushOutput("after-detach-chunk\n")
	time.Sleep(40 * time.Millisecond)
	if afterCount := writer.writes.Load(); afterCount != beforeCount {
		t.Fatalf("detached stream logger still received writes: before=%d after=%d", beforeCount, afterCount)
	}

	_ = conn.Close()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("reader goroutine did not exit after Close")
	}
}
