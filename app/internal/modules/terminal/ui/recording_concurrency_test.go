package ui

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
)

type recordingPipePTY struct {
	pr *io.PipeReader
	pw *io.PipeWriter
}

func newRecordingPipePTY() *recordingPipePTY {
	pr, pw := io.Pipe()
	return &recordingPipePTY{pr: pr, pw: pw}
}

func (p *recordingPipePTY) Read(b []byte) (int, error)  { return p.pr.Read(b) }
func (p *recordingPipePTY) Write(b []byte) (int, error) { return len(b), nil }
func (p *recordingPipePTY) Close() error {
	_ = p.pw.Close()
	_ = p.pr.Close()
	return nil
}

type blockingTermLogSink struct {
	mu              sync.Mutex
	enteredOnce     sync.Once
	enteredCh       chan struct{}
	releaseCh       chan struct{}
	closed          bool
	closeCount      int
	writeAfterClose int
	buf             bytes.Buffer
}

func newBlockingTermLogSink() *blockingTermLogSink {
	return &blockingTermLogSink{
		enteredCh: make(chan struct{}),
		releaseCh: make(chan struct{}),
	}
}

func (s *blockingTermLogSink) WriteRaw(p []byte) {
	s.enteredOnce.Do(func() {
		close(s.enteredCh)
	})
	<-s.releaseCh

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		s.writeAfterClose++
		return
	}
	s.buf.Write(p)
}

func (s *blockingTermLogSink) LastError() error { return nil }

func (s *blockingTermLogSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.closeCount++
	return nil
}

func (s *blockingTermLogSink) snapshot() (content string, closed bool, closeCount int, writeAfterClose int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String(), s.closed, s.closeCount, s.writeAfterClose
}

func TestLocalTermRecordingConcurrentStopAndShutdownNoDeadlock(t *testing.T) {
	t.Run("stop_and_concurrent_reentry_while_write_blocked", func(t *testing.T) {
		mod, _ := newIsolatedTerminalModule(t, true)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		pty := newRecordingPipePTY()
		conn := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialConn:      pty,
			DisableKeepAlive: true,
		})
		defer conn.Close()

		sink := newBlockingTermLogSink()
		pane := &terminalPane{ID: "pane-rec-1", Conn: conn, Running: true}
		sess := &terminalSession{
			ID:           "sess-rec-1",
			ActivePaneID: pane.ID,
			Panes:        map[string]*terminalPane{pane.ID: pane},
		}
		rec := &localTermRecorder{
			logger:     sink,
			streamPane: pane,
			logPath:    "rec_1.log",
			started:    time.Now(),
			stopCh:     make(chan struct{}),
		}
		rec.streamConn.Store(conn)

		lp := mod.ensureLocalParity()
		lp.Recorders[sess.ID] = rec
		conn.SetStreamLogger(&streamRecorderWriter{rec: rec})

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

		// 推送已提交输出并等待读线程持有 rec.mu 且阻塞在 sink.WriteRaw
		go func() {
			_, _ = pty.pw.Write([]byte("committed-line-alpha\n"))
		}()
		select {
		case <-sink.enteredCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for recorder WriteRaw to block")
		}

		// 在 WriteRaw 阻塞期间并发调用停止录制与二次停止（模拟用户点停止与退出并发）
		stopDone1 := make(chan struct{})
		stopDone2 := make(chan struct{})
		go func() {
			defer close(stopDone1)
			mod.stopLocalTermRecording(sess)
		}()
		go func() {
			defer close(stopDone2)
			rec.stop(nil)
		}()

		// 放行前不得抢先关闭 sink，停止调用必须等待在途写入完成
		select {
		case <-stopDone1:
			t.Fatal("stopLocalTermRecording returned before blocked WriteRaw completed")
		case <-time.After(40 * time.Millisecond):
		}
		if _, closed, _, _ := sink.snapshot(); closed {
			t.Fatal("sink closed prematurely while WriteRaw was still in flight")
		}

		// 放行阻塞写入后，两路停止都必须在无死锁状态下迅速完成
		close(sink.releaseCh)
		for _, ch := range []chan struct{}{stopDone1, stopDone2} {
			select {
			case <-ch:
			case <-time.After(2 * time.Second):
				t.Fatal("concurrent recording stop deadlocked")
			}
		}

		// 解绑后继续向 PTY 写入大量数据，验证不会再写入已关闭的 sink
		go func() {
			_, _ = pty.pw.Write([]byte("post-stop-line-ignored\n"))
		}()
		time.Sleep(40 * time.Millisecond)

		content, closed, closeCount, writeAfterClose := sink.snapshot()
		if !closed || closeCount != 1 {
			t.Fatalf("expected sink closed exactly once, closed=%v count=%d", closed, closeCount)
		}
		if writeAfterClose != 0 {
			t.Fatalf("expected 0 writes after close, got %d", writeAfterClose)
		}
		if content != "committed-line-alpha\n" {
			t.Fatalf("committed content mismatch: got %q", content)
		}
		if got := rec.snapshotTranscript(); got != "committed-line-alpha\n" {
			t.Fatalf("recorder transcript mismatch: got %q", got)
		}

		_ = conn.Close()
		select {
		case <-readDone:
		case <-time.After(2 * time.Second):
			t.Fatal("reader goroutine did not exit after Close")
		}
	})

	t.Run("stop_all_on_exit_under_continuous_output_no_deadlock", func(t *testing.T) {
		mod, _ := newIsolatedTerminalModule(t, true)
		defer func() { _ = mod.Shutdown(context.Background()) }()

		pty := newRecordingPipePTY()
		conn := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialConn:      pty,
			DisableKeepAlive: true,
		})
		defer conn.Close()

		sink := newBlockingTermLogSink()
		pane := &terminalPane{ID: "pane-rec-exit", Conn: conn, Running: true}
		rec := &localTermRecorder{
			logger:     sink,
			streamPane: pane,
			logPath:    "rec_exit.log",
			started:    time.Now(),
			stopCh:     make(chan struct{}),
		}
		rec.streamConn.Store(conn)

		lp := mod.ensureLocalParity()
		lp.Recorders["sess-rec-exit"] = rec
		conn.SetStreamLogger(&streamRecorderWriter{rec: rec})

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

		var writerStop atomic.Bool
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			if _, err := pty.pw.Write([]byte("first-committed-payload\n")); err != nil {
				return
			}
			for i := 0; i < 64 && !writerStop.Load(); i++ {
				if _, err := pty.pw.Write([]byte("stream-noise\n")); err != nil {
					return
				}
			}
		}()

		select {
		case <-sink.enteredCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for continuous output WriteRaw")
		}

		exitDone := make(chan struct{})
		go func() {
			defer close(exitDone)
			mod.stopAllLocalTermRecordings()
		}()

		time.Sleep(30 * time.Millisecond)
		close(sink.releaseCh)

		select {
		case <-exitDone:
		case <-time.After(2 * time.Second):
			t.Fatal("stopAllLocalTermRecordings deadlocked under continuous output")
		}

		writerStop.Store(true)
		_ = conn.Close()

		content, closed, closeCount, writeAfterClose := sink.snapshot()
		if !closed || closeCount != 1 {
			t.Fatalf("expected sink closed once on exit, closed=%v count=%d", closed, closeCount)
		}
		if writeAfterClose != 0 {
			t.Fatalf("unexpected write after close: %d", writeAfterClose)
		}
		if !strings.Contains(content, "first-committed-payload\n") {
			t.Fatalf("expected committed payload preserved before close, got %q", content)
		}

		select {
		case <-readDone:
		case <-time.After(2 * time.Second):
			t.Fatal("reader goroutine did not exit")
		}
		select {
		case <-writerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("writer goroutine did not exit")
		}
	})
}
