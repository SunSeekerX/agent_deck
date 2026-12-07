package termkit

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

type partialMockWriter struct {
	maxPerCall int
	failAfter  int
	buf        bytes.Buffer
	calls      int
}

func (w *partialMockWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.failAfter > 0 && w.calls >= w.failAfter {
		return 0, errors.New("pipe broken")
	}
	n := len(p)
	if w.maxPerCall > 0 && n > w.maxPerCall {
		n = w.maxPerCall
	}
	w.buf.Write(p[:n])
	return n, nil
}

type zeroWriter struct{}

func (zeroWriter) Write([]byte) (int, error) { return 0, nil }

func TestWriteAllChunkedHandlesPartialAndLargeWrites(t *testing.T) {
	payload := bytes.Repeat([]byte("hello-agent-deck-"), 700) // ~11.9KB
	mw := &partialMockWriter{maxPerCall: 333}
	n, err := WriteAllChunked(mw, payload, 1024)
	if err != nil {
		t.Fatalf("WriteAllChunked failed: %v", err)
	}
	if n != len(payload) {
		t.Fatalf("written = %d, want %d", n, len(payload))
	}
	if !bytes.Equal(mw.buf.Bytes(), payload) {
		t.Fatalf("content mismatch after chunked write")
	}
	if mw.calls < 12 {
		t.Fatalf("expected chunked partial writes, got %d calls", mw.calls)
	}
}

func TestWriteAllChunkedHasNoArtificialTypewriterSleep(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 256*1024)
	var dst bytes.Buffer
	start := time.Now()
	n, err := WriteAllChunked(&dst, payload, 4096)
	elapsed := time.Since(start)
	if err != nil || n != len(payload) {
		t.Fatalf("WriteAllChunked = (%d, %v), want (%d, nil)", n, err, len(payload))
	}
	// 无人工 sleep：64 个 4KB 分片应在极短时间内完成，绝不退化为 64*15.6ms 的打字机延迟
	if elapsed > 100*time.Millisecond {
		t.Fatalf("WriteAllChunked took too long (%v), suspected artificial sleep/throttling", elapsed)
	}
}

func TestFilterPasteTextBlocksBracketedBreakout(t *testing.T) {
	raw := "hello\x1b[201~evil\tkeep\r\nline2\x00\x07\u009b31m中文"
	got := FilterPasteText(raw)
	want := "hello[201~evil\tkeep\r\nline231m中文"
	if got != want {
		t.Fatalf("FilterPasteText = %q, want %q", got, want)
	}
}

func TestWriteAllChunkedZeroWriteReturnsErrShortWrite(t *testing.T) {
	n, err := WriteAllChunked(zeroWriter{}, []byte("abc"), 64)
	if !errors.Is(err, io.ErrShortWrite) || n != 0 {
		t.Fatalf("got (%d, %v), want (0, io.ErrShortWrite)", n, err)
	}
}

func TestWriteAllChunkedPropagatesError(t *testing.T) {
	mw := &partialMockWriter{maxPerCall: 10, failAfter: 3}
	n, err := WriteAllChunked(mw, bytes.Repeat([]byte("x"), 100), 32)
	if err == nil || n != 20 {
		t.Fatalf("got (%d, %v), want (20, non-nil err)", n, err)
	}
}
