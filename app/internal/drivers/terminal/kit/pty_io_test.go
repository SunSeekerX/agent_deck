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

func TestNormalizePasteForTerminalInputMatchesWindowsTerminal(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain_spaces", "  Hello   World  ", "  Hello   World  "},
		{"single_cr", "Hello World\r", "Hello World\r"},
		{"single_lf", "Hello World\n", "Hello World\r"},
		{"single_crlf", "Hello World\r\n", "Hello World\r"},
		{"multi_cr", "Hello\r  World\r", "Hello\r  World\r"},
		{"multi_lf", "Hello\n  World\n", "Hello\r  World\r"},
		{"multi_crlf", "Hello\r\n  World\r\n", "Hello\r  World\r"},
		{"multi_blank_lines_crlf", "line1\r\n\r\n  line2\r\n123", "line1\r\r  line2\r123"},
		{"tabs_and_spaces_preserved", "\tfoo   bar\r\n  baz\tqux\n", "\tfoo   bar\r  baz\tqux\r"},
		{"controls_with_crlf", "Hello\r\nWorld\r\n\x01\x02\x03 123", "Hello\rWorld\r 123"},
		{"backspaces_and_crlf", "e\bc\bh\bo\b \bhi\r\nsleep 1\r\n", "echo hi\rsleep 1\r"},
		{"bracketed_breakout", "echo\x1b[201~", "echo[201~"},
		{"c1_control", "echo\u009c", "echo"},
		{"unicode_crlf", "你好\r\n\x01  世界\x02\r\n123", "你好\r  世界\r123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizePasteForTerminalInput(tc.in); got != tc.want {
				t.Fatalf("NormalizePasteForTerminalInput(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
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
