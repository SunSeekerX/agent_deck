package termemu

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

type gatedCaptureStream struct {
	mu          sync.Mutex
	buf         bytes.Buffer
	firstWrite  chan struct{}
	firstOnce   sync.Once
	releaseGate chan struct{}
	closed      chan struct{}
	closeOnce   sync.Once
}

func newGatedCaptureStream() *gatedCaptureStream {
	return &gatedCaptureStream{
		firstWrite:  make(chan struct{}),
		releaseGate: make(chan struct{}),
		closed:      make(chan struct{}),
	}
}

func (g *gatedCaptureStream) Read([]byte) (int, error) {
	<-g.closed
	return 0, io.EOF
}

func (g *gatedCaptureStream) Write(p []byte) (int, error) {
	g.firstOnce.Do(func() {
		close(g.firstWrite)
		select {
		case <-g.releaseGate:
		case <-g.closed:
		}
	})
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.Write(p)
}

func (g *gatedCaptureStream) Resize(int, int) error { return nil }
func (g *gatedCaptureStream) Wait() error           { <-g.closed; return nil }
func (g *gatedCaptureStream) Close() error {
	g.closeOnce.Do(func() { close(g.closed) })
	return nil
}

func (g *gatedCaptureStream) String() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.String()
}

func TestSessionLargePastePreservesInputOrderAndNonBlocking(t *testing.T) {
	st := newGatedCaptureStream()
	sess := NewSession("fifo-paste-test", st, 80, 24, SessionHooks{})
	defer sess.Close()

	bigPaste := strings.Repeat("P", 16*1024)

	// 发起大粘贴并等待底层流进入首次阻塞写
	start := time.Now()
	sess.Paste(bigPaste)
	select {
	case <-st.firstWrite:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for large paste write to begin")
	}

	// 大粘贴阻塞期间，紧随其后的普通文本、回车键、Raw 字节与小粘贴必须：
	// 1) 立即入队返回（绝不阻塞调用方/UI 主线程）
	// 2) 全部严格排在大粘贴之后按 FIFO 顺序送达
	sess.SendText("AFTER")
	sess.SendKey(uv.KeyPressEvent{Code: uv.KeyEnter})
	if err := sess.SendRaw([]byte("RAW")); err != nil {
		t.Fatalf("SendRaw failed: %v", err)
	}
	sess.Paste("SMALL")
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("subsequent input blocked caller while large paste in flight: %v", elapsed)
	}

	// 放行底层写通道并等待全部字节送达
	close(st.releaseGate)
	want := bigPaste + "AFTER\rRAWSMALL"
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(st.String()) >= len(want) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := st.String()
	if got != want {
		prefixLen := min(32, len(got))
		suffixStart := max(0, len(got)-32)
		t.Fatalf("FIFO input order violated: len(got)=%d len(want)=%d prefix=%q suffix=%q",
			len(got), len(want), got[:prefixLen], got[suffixStart:])
	}
}

func TestSessionPasteFiltersUnsafeControlChars(t *testing.T) {
	st := newGatedCaptureStream()
	close(st.releaseGate)
	sess := NewSession("paste-filter-test", st, 80, 24, SessionHooks{})
	defer sess.Close()

	sess.Paste("safe\x1b[201~injected\tline")
	want := "safe[201~injected\tline"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(st.String()) >= len(want) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := st.String(); got != want {
		t.Fatalf("filtered paste = %q, want %q", got, want)
	}
}

func TestSessionPasteNormalizesNewlinesLikeWindowsTerminal(t *testing.T) {
	st := newGatedCaptureStream()
	close(st.releaseGate)
	sess := NewSession("paste-crlf-test", st, 80, 24, SessionHooks{})
	defer sess.Close()

	sess.Paste("  line 1   sp\r\n  line 2\n\nline 3\r\n")
	want := "  line 1   sp\r  line 2\r\rline 3\r"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(st.String()) >= len(want) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := st.String(); got != want {
		t.Fatalf("normalized ssh paste = %q, want %q", got, want)
	}
}
