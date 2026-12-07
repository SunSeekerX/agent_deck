package ui

import (
	termkit "agent_deck/internal/drivers/terminal/kit"
	"io"
	"testing"
)

type queuedOutputWatchHost struct {
	*stubHostContext
	pending []func()
}

func (h *queuedOutputWatchHost) UpdateUI(f func()) { h.pending = append(h.pending, f) }

type outputWatchChunkConn struct{ chunks [][]byte }

func (r *outputWatchChunkConn) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}
	c := r.chunks[0]
	r.chunks = r.chunks[1:]
	return copy(p, c), nil
}
func (*outputWatchChunkConn) Write(p []byte) (int, error) { return len(p), nil }
func (*outputWatchChunkConn) Close() error                { return nil }

func TestOutputWatchLateDeliveryKeepsReplacement(t *testing.T) {
	h := &queuedOutputWatchHost{stubHostContext: newStubHost(true)}
	m := &Module{host: h}
	conn := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialConn: &outputWatchChunkConn{chunks: [][]byte{[]byte("ERROR")}}})
	defer conn.Close()
	pane := &terminalPane{ID: "p", Conn: conn}
	sess := &terminalSession{ID: "s"}
	lp := m.ensureLocalParity()
	lp.WatchPattern = "ERROR"
	lp.WatchSilenceTxt = "0"
	m.startLocalOutputWatch(sess, pane)
	conn.Read(make([]byte, 128))
	if len(h.pending) != 1 {
		t.Fatalf("expected queued notification, got %d", len(h.pending))
	}
	m.stopLocalOutputWatch(sess.ID)
	lp.WatchPattern = "NEW_PATTERN"
	m.startLocalOutputWatch(sess, pane)
	replacement := lp.WatchActive[sess.ID]
	defer m.stopLocalOutputWatch(sess.ID)
	h.pending[0]()
	if lp.WatchActive[sess.ID] != replacement {
		t.Errorf("late callback from old watch canceled the replacement watch")
	}
}
