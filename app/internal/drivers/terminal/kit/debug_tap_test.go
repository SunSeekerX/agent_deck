package termkit

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestVisualizeControlCodes(t *testing.T) {
	raw := []byte("\x00\x07\x1b[31mhi\x0d\x0a你好\x7f\x1f")

	withBreak := VisualizeControlCodes(raw, true)
	wantWithBreak := "␀␇␛[31mhi␍␊\r\n你好␡␟"
	if withBreak != wantWithBreak {
		t.Fatalf("VisualizeControlCodes(breakOnLF=true) = %q, want %q", withBreak, wantWithBreak)
	}

	noBreak := VisualizeControlCodes(raw, false)
	wantNoBreak := "␀␇␛[31mhi␍␊你好␡␟"
	if noBreak != wantNoBreak {
		t.Fatalf("VisualizeControlCodes(breakOnLF=false) = %q, want %q", noBreak, wantNoBreak)
	}
}

func TestDebugTapPipeOutputRedInputAndDropOldest(t *testing.T) {
	// 编译期接口守卫：可直接作为 mygo terminal Options.Conn
	var _ io.ReadWriteCloser = (*DebugTapPipe)(nil)
	var _ interface{ Resize(int, int) error } = (*DebugTapPipe)(nil)

	tap := NewDebugTapPipe(3)
	if err := tap.Resize(120, 40); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}
	if n, err := tap.Write([]byte("ignored keystroke")); err != nil || n != len("ignored keystroke") {
		t.Fatalf("Write on open read-only tap = (%d, %v)", n, err)
	}

	// 写入 5 条（容量 3），前 2 条必须被无阻塞丢弃并打标记
	tap.RecordOutput([]byte("drop-1\n"))
	tap.RecordOutput([]byte("drop-2\n"))
	tap.RecordOutput([]byte("\x1b[32mok\r\n"))
	tap.RecordInput([]byte("\x03ls\r"))
	tap.RecordOutput([]byte("done\n"))

	if got := tap.DroppedCount(); got != 2 {
		t.Fatalf("DroppedCount = %d, want 2", got)
	}
	if err := tap.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := tap.Write([]byte("after close")); err != io.ErrClosedPipe {
		t.Fatalf("Write after Close = %v, want io.ErrClosedPipe", err)
	}

	// 使用极小 5 字节缓冲逐段读取，验证分片边界零截断
	var out strings.Builder
	buf := make([]byte, 5)
	for {
		n, err := tap.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Read unexpected error: %v", err)
		}
	}

	got := out.String()
	if strings.Contains(got, "drop-1") || strings.Contains(got, "drop-2") {
		t.Fatalf("oldest chunks should have been dropped, got %q", got)
	}
	if !strings.Contains(got, "\x1b[33m[dropped 2]\x1b[m\r\n") {
		t.Fatalf("missing drop marker in %q", got)
	}
	if !strings.Contains(got, "␛[32mok␍␊\r\n") {
		t.Fatalf("missing visualized output chunk in %q", got)
	}
	if !strings.Contains(got, "\x1b[91m␃ls␍\x1b[m") {
		t.Fatalf("missing bright-red visualized input chunk in %q", got)
	}
	if !strings.Contains(got, "done␊\r\n") {
		t.Fatalf("missing final chunk in %q", got)
	}
}

func TestDebugTapPipeConcurrentNonBlockingAndGracefulClose(t *testing.T) {
	tap := NewDebugTapPipe(8)

	// 高并发写入在无消费者情况下绝不阻塞
	start := time.Now()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if i%2 == 0 {
					tap.RecordOutput([]byte(fmt.Sprintf("g%d-%d\x1b[0m\n", id, i)))
				} else {
					tap.RecordInput([]byte("\x1b[A"))
				}
			}
		}(g)
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("concurrent non-blocking writes took too long: %v", elapsed)
	}
	if tap.DroppedCount() == 0 {
		t.Fatalf("expected bounded ring to drop oldest chunks under burst without reader")
	}

	// 启动读协程排空后阻塞等待，随后 Close() 必须立即唤醒并返回 io.EOF
	tap2 := NewDebugTapPipe(4)
	eofCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		_, err := tap2.Read(buf)
		eofCh <- err
	}()

	time.Sleep(15 * time.Millisecond)
	_ = tap2.Close()
	_ = tap2.Close() // 幂等二次 Close

	select {
	case err := <-eofCh:
		if err != io.EOF {
			t.Fatalf("Read after Close returned %v, want io.EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read did not wake up promptly after Close")
	}
	_ = tap.Close()
}
