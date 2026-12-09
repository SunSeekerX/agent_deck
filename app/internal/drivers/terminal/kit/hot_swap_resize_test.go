package termkit

import (
	"bytes"
	"io"
	"sync"
	"testing"
)

type resizePolicyFrontend struct {
	mu         sync.Mutex
	pullBack   bool
	cols, rows int
}

func (f *resizePolicyFrontend) SetConPTYCompatibility(enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pullBack = !enabled
}
func (f *resizePolicyFrontend) ResizePixels(cols, rows, cw, ch int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cols, f.rows = cols, rows
}

func TestReconnectableResizePreservesOutputBytes(t *testing.T) {
	t.Parallel()
	reader, writer := io.Pipe()
	conn := NewReconnectableConn(ReconnectableOptions{InitialConn: &resizeReadConn{reader}, DisableKeepAlive: true})
	defer conn.Close()
	frontend := &resizePolicyFrontend{pullBack: true}
	conn.SetFrontendResizer(frontend)
	want := []byte("\x1b]0;" + string(bytes.Repeat([]byte("title"), 40)) + "\aX\xe4\xbd\xa0!\x1b[?2026h\x1b[8;2H")
	done := make(chan []byte, 1)
	go func() { data, _ := io.ReadAll(conn); done <- data }()
	for _, chunk := range [][]byte{want[:3], want[3:207], want[207:208], want[208:]} {
		if _, err := writer.Write(chunk); err != nil {
			t.Fatal(err)
		}
		if err := conn.ResizePixels(20, 32, 8, 16); err != nil {
			t.Fatal(err)
		}
	}
	writer.Close()
	if got := <-done; !bytes.Equal(got, want) {
		t.Fatalf("output changed: %q", got)
	}
	frontend.mu.Lock()
	defer frontend.mu.Unlock()
	if frontend.pullBack || frontend.cols != 20 || frontend.rows != 32 {
		t.Fatalf("wrong resize policy/state: %+v", frontend)
	}
}

type resizeReadConn struct{ *io.PipeReader }

func (c *resizeReadConn) Write(p []byte) (int, error) { return len(p), nil }
