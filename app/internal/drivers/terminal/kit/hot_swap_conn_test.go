package termkit

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockPTYConn struct {
	mu           sync.Mutex
	outR         *io.PipeReader
	outW         *io.PipeWriter
	inBuf        bytes.Buffer
	resizedCols  int
	resizedRows  int
	clearCalls   int
	closed       bool
	exitCode     int
}

func newMockPTYConn(exitCode int) *mockPTYConn {
	r, w := io.Pipe()
	return &mockPTYConn{
		outR:     r,
		outW:     w,
		exitCode: exitCode,
	}
}

func (m *mockPTYConn) PushOutput(s string) {
	_, _ = m.outW.Write([]byte(s))
}

func (m *mockPTYConn) FinishProcess() {
	_ = m.outW.Close()
}

func (m *mockPTYConn) WrittenInput() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inBuf.String()
}

func (m *mockPTYConn) Read(p []byte) (int, error) {
	return m.outR.Read(p)
}

func (m *mockPTYConn) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0, io.ErrClosedPipe
	}
	return m.inBuf.Write(p)
}

func (m *mockPTYConn) Resize(cols, rows int) error {
	m.mu.Lock()
	m.resizedCols = cols
	m.resizedRows = rows
	m.mu.Unlock()
	return nil
}

func (m *mockPTYConn) ClearConsole() error {
	m.mu.Lock()
	m.clearCalls++
	m.mu.Unlock()
	return nil
}

func (m *mockPTYConn) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	_ = m.outW.Close()
	_ = m.outR.Close()
	return nil
}

func TestReconnectableConnHotSwapPreservesStreamAndInjectsDECSTR(t *testing.T) {
	var _ io.ReadWriteCloser = (*ReconnectableConn)(nil)
	var _ interface{ Resize(int, int) error } = (*ReconnectableConn)(nil)
	var _ interface{ ClearConsole() error } = (*ReconnectableConn)(nil)

	pty1 := newMockPTYConn(42)
	pty2 := newMockPTYConn(0)

	var (
		spawnCols int
		spawnRows int
		spawnCnt  atomic.Int32
		exitCodes []int
		exitMu    sync.Mutex
		exitCh    = make(chan int, 2)
	)

	conn := NewReconnectableConn(ReconnectableOptions{
		InitialConn: pty1,
		InitialExitCodeFn: func() int {
			return pty1.exitCode
		},
		InitialCols: 100,
		InitialRows: 30,
		Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
			spawnCnt.Add(1)
			spawnCols = cols
			spawnRows = rows
			return pty2, func() int { return pty2.exitCode }, nil
		},
		FormatExitBanner: func(code int) string {
			return fmt.Sprintf("\r\n[exit:%d]\r\n", code)
		},
		OnProcessExit: func(code int) {
			exitMu.Lock()
			exitCodes = append(exitCodes, code)
			exitMu.Unlock()
			exitCh <- code
		},
	})

	// 后台持续模拟 mygo 读循环，收集全部收到的字节
	var (
		readMu  sync.Mutex
		readBuf bytes.Buffer
		eofCh   = make(chan error, 1)
	)
	go func() {
		tmp := make([]byte, 256)
		for {
			n, err := conn.Read(tmp)
			if n > 0 {
				readMu.Lock()
				readBuf.Write(tmp[:n])
				readMu.Unlock()
			}
			if err != nil {
				eofCh <- err
				return
			}
		}
	}()

	waitOutputContains := func(substr string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			readMu.Lock()
			s := readBuf.String()
			readMu.Unlock()
			if strings.Contains(s, substr) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		readMu.Lock()
		got := readBuf.String()
		readMu.Unlock()
		t.Fatalf("timed out waiting for %q in output %q", substr, got)
	}

	pty1.PushOutput("session-1-ready\r\n")
	waitOutputContains("session-1-ready\r\n")

	// 进程 1 退出：必须输出横幅、回调退出码 42，但绝不向 mygo 传递 EOF！
	pty1.FinishProcess()
	select {
	case code := <-exitCh:
		if code != 42 {
			t.Fatalf("OnProcessExit code = %d, want 42", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnProcessExit")
	}
	waitOutputContains("[exit:42]\r\n")

	select {
	case err := <-eofCh:
		t.Fatalf("Read unexpectedly exited with %v during keep-alive wait", err)
	case <-time.After(50 * time.Millisecond):
	}
	if !conn.IsExited() {
		t.Fatalf("expected IsExited() == true while waiting for Restart")
	}
	if code, ok := conn.LastExitCode(); !ok || code != 42 {
		t.Fatalf("LastExitCode = (%d, %v), want (42, true)", code, ok)
	}

	// 退出等待期间调整尺寸，Restart 时必须按新尺寸拉起 pty2
	if err := conn.Resize(132, 45); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}
	if err := conn.Restart(); err != nil {
		t.Fatalf("Restart failed: %v", err)
	}
	if spawnCnt.Load() != 1 || spawnCols != 132 || spawnRows != 45 {
		t.Fatalf("spawn args = (cnt=%d, cols=%d, rows=%d), want (1, 132, 45)", spawnCnt.Load(), spawnCols, spawnRows)
	}

	pty2.PushOutput("session-2-alive\r\n")
	waitOutputContains(HotSwapResetSequence + "session-2-alive\r\n")

	// ClearConsole 应透传到当前活跃的 pty2
	if err := conn.ClearConsole(); err != nil {
		t.Fatalf("ClearConsole failed: %v", err)
	}
	pty2.mu.Lock()
	clears := pty2.clearCalls
	pty2.mu.Unlock()
	if clears != 1 {
		t.Fatalf("expected pty2 ClearConsole called once, got %d", clears)
	}

	// Close 必须立即唤醒并让读协程退出（零泄漏）
	if err := conn.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	select {
	case err := <-eofCh:
		if err != io.EOF {
			t.Fatalf("Read exit err = %v, want io.EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader goroutine leaked after Close")
	}
	exitMu.Lock()
	gotExits := append([]int(nil), exitCodes...)
	exitMu.Unlock()
	if len(gotExits) != 1 || gotExits[0] != 42 {
		t.Fatalf("OnProcessExit invocations = %v, want [42]", gotExits)
	}
}

func TestReconnectableConnFiveBypassHooks(t *testing.T) {
	pty := newMockPTYConn(0)
	var blockedCount atomic.Int32

	conn := NewReconnectableConn(ReconnectableOptions{
		InitialConn: pty,
		OnReadOnlyBlocked: func() {
			blockedCount.Add(1)
		},
	})
	defer conn.Close()

	// 1. Sniffer 钩子
	var (
		gotProgress ProgressReport
		gotCWD      string
	)
	sniffer := NewTerminalStreamSniffer(StreamCallbacks{
		OnProgress: func(r ProgressReport) { gotProgress = r },
		OnCWD:      func(path string) { gotCWD = path },
	})
	conn.SetSniffer(sniffer)

	// 2. DebugTap 双向镜像钩子
	tap := NewDebugTapPipe(32)
	defer tap.Close()
	conn.SetDebugTap(tap)

	// 3. StreamLogger 钩子
	var logBuf bytes.Buffer
	conn.SetStreamLogger(&logBuf)

	// 4. OutputWatcher 钩子
	var watchBuf bytes.Buffer
	conn.SetOutputWatcher(func(p []byte) {
		watchBuf.Write(p)
	})

	// 5. ReadOnly 拦截钩子
	conn.SetReadOnly(true)
	if !conn.IsReadOnly() {
		t.Fatal("expected IsReadOnly() == true")
	}
	if n, err := conn.Write([]byte("blocked-input")); err != nil || n != len("blocked-input") {
		t.Fatalf("Write in read-only mode = (%d, %v)", n, err)
	}
	if blockedCount.Load() != 1 {
		t.Fatalf("expected OnReadOnlyBlocked called once, got %d", blockedCount.Load())
	}
	if pty.WrittenInput() != "" {
		t.Fatalf("read-only mode leaked bytes to PTY: %q", pty.WrittenInput())
	}

	// 解除只读后正常写入并同步镜像到 DebugTap（亮红色）
	conn.SetReadOnly(false)
	if conn.IsReadOnly() {
		t.Fatal("expected IsReadOnly() == false")
	}
	if _, err := conn.Write([]byte("ls\r")); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if pty.WrittenInput() != "ls\r" {
		t.Fatalf("PTY input = %q, want %q", pty.WrittenInput(), "ls\r")
	}

	// 推送带 OSC 的 PTY 输出并读取
	payload := "\x1b]9;4;1;75\x07\x1b]9;9;\"D:\\code\"\x07hello\n"
	go func() {
		pty.PushOutput(payload)
	}()

	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != payload {
		t.Fatalf("Read = (%q, %v), want (%q, nil)", string(buf[:n]), err, payload)
	}

	if gotProgress != (ProgressReport{State: ProgressNormal, Percent: 75}) {
		t.Fatalf("sniffer progress = %+v, want {Normal 75}", gotProgress)
	}
	if gotCWD != `D:\code` {
		t.Fatalf("sniffer CWD = %q, want D:\\code", gotCWD)
	}
	if logBuf.String() != payload {
		t.Fatalf("streamLogger = %q, want %q", logBuf.String(), payload)
	}
	if watchBuf.String() != payload {
		t.Fatalf("outputWatcher = %q, want %q", watchBuf.String(), payload)
	}

	// 解绑 logger 与 watcher 后不再接收后续输出
	conn.SetStreamLogger(nil)
	conn.SetOutputWatcher(nil)
	go func() {
		pty.PushOutput("after-detach")
	}()
	n2, err := conn.Read(buf)
	if err != nil || string(buf[:n2]) != "after-detach" {
		t.Fatalf("second Read = (%q, %v)", string(buf[:n2]), err)
	}
	if strings.Contains(logBuf.String(), "after-detach") || strings.Contains(watchBuf.String(), "after-detach") {
		t.Fatalf("detached hooks should not receive subsequent bytes")
	}

	// 验证独立 AddOutputWatcher / RemoveOutputWatcher 绝不覆盖或清空主 SetOutputWatcher（如 Bracketed Paste 追踪）
	var primaryBuf, extraBuf bytes.Buffer
	conn.SetOutputWatcher(func(p []byte) {
		primaryBuf.Write(p)
	})
	conn.AddOutputWatcher("output_watch", func(p []byte) {
		extraBuf.Write(p)
	})
	go func() {
		pty.PushOutput("\x1b[?2004hchunk1")
	}()
	n3, err := conn.Read(buf)
	if err != nil || string(buf[:n3]) != "\x1b[?2004hchunk1" {
		t.Fatalf("third Read = (%q, %v)", string(buf[:n3]), err)
	}
	if !strings.Contains(primaryBuf.String(), "\x1b[?2004h") || !strings.Contains(extraBuf.String(), "chunk1") {
		t.Fatalf("expected both primary and extra watchers to receive chunk1: primary=%q extra=%q", primaryBuf.String(), extraBuf.String())
	}
	conn.RemoveOutputWatcher("output_watch")
	go func() {
		pty.PushOutput("\x1b[?2004lchunk2")
	}()
	n4, err := conn.Read(buf)
	if err != nil || string(buf[:n4]) != "\x1b[?2004lchunk2" {
		t.Fatalf("fourth Read = (%q, %v)", string(buf[:n4]), err)
	}
	if !strings.Contains(primaryBuf.String(), "\x1b[?2004l") {
		t.Fatalf("primary watcher was clobbered after RemoveOutputWatcher: primary=%q", primaryBuf.String())
	}
	if strings.Contains(extraBuf.String(), "chunk2") {
		t.Fatalf("removed extra watcher still received chunk2: extra=%q", extraBuf.String())
	}

	// 校验 DebugTap 双向记录（红字输入 + 正常输出）
	_ = tap.Close()
	tapRaw, err := io.ReadAll(tap)
	if err != nil {
		t.Fatalf("ReadAll DebugTap failed: %v", err)
	}
	tapStr := string(tapRaw)
	if !strings.Contains(tapStr, "\x1b[91mls␍\x1b[m") {
		t.Fatalf("DebugTap missing bright-red input mirror: %q", tapStr)
	}
	if !strings.Contains(tapStr, "hello␊\r\n") {
		t.Fatalf("DebugTap missing visualized output mirror: %q", tapStr)
	}
}

func TestReconnectableConnCloseWakesExitedWaitAndLiveRestart(t *testing.T) {
	// 子测试 1：退出阻塞等待态调用 Close() 立即唤醒返回 io.EOF
	t.Run("close_wakes_exited_wait", func(t *testing.T) {
		pty := newMockPTYConn(0)
		exited := make(chan struct{}, 1)
		conn := NewReconnectableConn(ReconnectableOptions{
			InitialConn: pty,
			OnProcessExit: func(int) {
				exited <- struct{}{}
			},
		})
		eofCh := make(chan error, 1)
		go func() {
			buf := make([]byte, 64)
			for {
				_, err := conn.Read(buf)
				if err != nil {
					eofCh <- err
					return
				}
			}
		}()

		pty.FinishProcess()
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for exit callback")
		}

		// 确保 Read 已进入阻塞等待
		time.Sleep(20 * time.Millisecond)
		_ = conn.Close()
		select {
		case err := <-eofCh:
			if err != io.EOF {
				t.Fatalf("Read err after Close = %v, want io.EOF", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Close failed to wake Read in exited wait state")
		}
		if err := conn.Restart(); err != ErrReconnectConnClosed {
			t.Fatalf("Restart after Close = %v, want ErrReconnectConnClosed", err)
		}
	})

	// 子测试 2：惰性启动 + 运行中直接热重启（不误触发 OnProcessExit）
	t.Run("lazy_spawn_and_live_restart", func(t *testing.T) {
		pty1 := newMockPTYConn(0)
		pty2 := newMockPTYConn(0)
		var spawnIdx atomic.Int32
		var exitTriggered atomic.Int32

		conn := NewReconnectableConn(ReconnectableOptions{
			InitialCols: 90,
			InitialRows: 28,
			Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
				if spawnIdx.Add(1) == 1 {
					return pty1, func() int { return 0 }, nil
				}
				return pty2, func() int { return 0 }, nil
			},
			OnProcessExit: func(int) {
				exitTriggered.Add(1)
			},
		})

		var (
			mu   sync.Mutex
			acc  bytes.Buffer
			done = make(chan error, 1)
		)
		go func() {
			buf := make([]byte, 128)
			for {
				n, err := conn.Read(buf)
				if n > 0 {
					mu.Lock()
					acc.Write(buf[:n])
					mu.Unlock()
				}
				if err != nil {
					done <- err
					return
				}
			}
		}()

		pty1.PushOutput("first-boot")
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			ok := strings.Contains(acc.String(), "first-boot")
			mu.Unlock()
			if ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		// 首次惰性拉起不应注入 DECSTR
		mu.Lock()
		firstOut := acc.String()
		mu.Unlock()
		if firstOut != "first-boot" {
			t.Fatalf("initial lazy spawn output = %q, want %q", firstOut, "first-boot")
		}

		// pty1 仍在运行态，直接热重启切换到 pty2
		if err := conn.Restart(); err != nil {
			t.Fatalf("live Restart failed: %v", err)
		}
		pty2.PushOutput("second-boot")

		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			ok := strings.Contains(acc.String(), HotSwapResetSequence+"second-boot")
			mu.Unlock()
			if ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		full := acc.String()
		mu.Unlock()
		if !strings.Contains(full, HotSwapResetSequence+"second-boot") {
			t.Fatalf("live Restart output missing DECSTR + second-boot: %q", full)
		}
		if exitTriggered.Load() != 0 {
			t.Fatalf("live Restart must not trigger OnProcessExit, got %d", exitTriggered.Load())
		}

		_ = conn.Close()
		select {
		case err := <-done:
			if err != io.EOF {
				t.Fatalf("final close err = %v, want io.EOF", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("reader goroutine leaked after Close")
		}
	})
}

func TestReconnectableConnAutoRepliesOSC7501Probe(t *testing.T) {
	t.Parallel()
	pty := newMockPTYConn(0)
	var roBlocked atomic.Int32
	var querySeen atomic.Int32

	conn := NewReconnectableConn(ReconnectableOptions{
		InitialConn:       pty,
		InitialExitCodeFn: func() int { return 0 },
		DisableKeepAlive:  true,
		OnReadOnlyBlocked: func() { roBlocked.Add(1) },
	})
	conn.SetReadOnly(true)

	sniffer := NewTerminalStreamSniffer(StreamCallbacks{
		OnProgramStatusQuery: func() {
			querySeen.Add(1)
		},
	})
	conn.SetSniffer(sniffer)

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 256)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()

	// 模拟 agy 启动时发出的 OSC 7501 能力探针
	pty.PushOutput("\x1b]7501;?\x07")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(pty.WrittenInput(), string(OSC7501SupportReply)) && querySeen.Load() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if got := pty.WrittenInput(); got != string(OSC7501SupportReply) {
		t.Fatalf("auto OSC 7501 reply = %q, want %q", got, string(OSC7501SupportReply))
	}
	if querySeen.Load() != 1 {
		t.Fatalf("OnProgramStatusQuery count = %d, want 1", querySeen.Load())
	}
	if roBlocked.Load() != 0 {
		t.Fatalf("protocol probe reply must not trigger OnReadOnlyBlocked, got %d", roBlocked.Load())
	}

	_ = conn.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reader goroutine did not exit after Close")
	}
}
