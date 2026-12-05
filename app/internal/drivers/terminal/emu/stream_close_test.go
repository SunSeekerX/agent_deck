package termemu

import (
	"testing"
	"time"
)

type blockedSSHWriter struct {
	release chan struct{}
	done    chan struct{}
}

func (w *blockedSSHWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *blockedSSHWriter) Close() error {
	<-w.release
	close(w.done)
	return nil
}

func TestSSHStreamCloseDoesNotWaitForNetworkCleanup(t *testing.T) {
	writer := &blockedSSHWriter{release: make(chan struct{}), done: make(chan struct{})}
	defer func() {
		close(writer.release)
		select {
		case <-writer.done:
		case <-time.After(time.Second):
			t.Error("network cleanup did not finish after unblocking")
		}
	}()
	stream := &SSHStream{stdin: writer}
	closed := make(chan struct{})
	go func() { _ = stream.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("closing a terminal blocks on network cleanup")
	}
	if !stream.closed.Load() {
		t.Fatal("stream still accepts input after Close")
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
}
