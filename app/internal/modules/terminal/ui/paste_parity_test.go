package ui

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
)

type pasteParityCaptureConn struct {
	mu     sync.Mutex
	rx     chan []byte
	closed chan struct{}
	sent   bytes.Buffer
}

func newPasteParityCaptureConn() *pasteParityCaptureConn {
	return &pasteParityCaptureConn{rx: make(chan []byte, 8), closed: make(chan struct{})}
}

func (c *pasteParityCaptureConn) Read(p []byte) (int, error) {
	select {
	case b := <-c.rx:
		return copy(p, b), nil
	case <-c.closed:
		return 0, io.EOF
	}
}

func (c *pasteParityCaptureConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.sent.Write(p)
	c.mu.Unlock()
	return len(p), nil
}

func (c *pasteParityCaptureConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

func (c *pasteParityCaptureConn) waitSent(want string) string {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		got := c.sent.String()
		if len(got) >= len(want) {
			c.sent.Reset()
			c.mu.Unlock()
			return got
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	got := c.sent.String()
	c.sent.Reset()
	return got
}

func TestTerminalPanePasteMatchesWindowsTerminalWireFormat(t *testing.T) {
	m, _ := newIsolatedTerminalModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()

	conn := newPasteParityCaptureConn()
	defer conn.Close()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	pane := &terminalPane{ID: "tp-wt-paste", Running: true, Term: term}
	sess := &terminalSession{
		ID:           "ts-wt-paste",
		ActivePaneID: pane.ID,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*terminalPane{pane.ID: pane},
	}
	m.ws.Sessions = append(m.ws.Sessions, sess)

	// 1. Combined DECSET enables bracketed paste; LF/CRLF must become CR inside \x1b[200~...\x1b[201~ and keep all spaces.
	pane.trackBracketedPaste([]byte("\x1b[?1004;2004h"))
	if !pane.bracketedMode.Load() {
		t.Fatal("expected combined DECSET \\x1b[?1004;2004h to enable bracketedMode")
	}
	term.Feed([]byte("\x1b[?1004;2004h"))
	time.Sleep(20 * time.Millisecond)

	rawBracketed := "  first   line\n  second line\r\nthird  \n"
	if !m.handleTerminalPanePaste(sess.ID, pane, []byte(rawBracketed)) {
		t.Fatal("expected normalized bracketed paste to be sent by handleTerminalPanePaste")
	}
	if m.ws.PasteConfirm.Open {
		t.Fatal("bracketed paste under automatic policy must not open confirm modal")
	}
	wantBracketed := "\x1b[200~  first   line\r  second line\rthird  \r\x1b[201~"
	if got := conn.waitSent(wantBracketed); got != wantBracketed {
		t.Fatalf("bracketed paste wire = %q, want %q", got, wantBracketed)
	}

	// 2. RIS full reset clears bracketed mode; unbracketed multiline direct confirm sends single CR (no \r\r) with spaces intact.
	pane.trackBracketedPaste([]byte("\x1bc"))
	if pane.bracketedMode.Load() {
		t.Fatal("expected RIS \\x1bc to clear bracketedMode")
	}
	term.Feed([]byte("\x1bc"))
	time.Sleep(20 * time.Millisecond)

	rawMulti := "  echo   1\r\n  echo   2\r\n"
	if !m.handleTerminalPanePaste(sess.ID, pane, []byte(rawMulti)) {
		t.Fatal("expected unbracketed multiline paste intercepted for confirmation")
	}
	if !m.ws.PasteConfirm.Open {
		t.Fatal("expected PasteConfirm modal open")
	}
	m.confirmPasteModal(false)
	wantMulti := "  echo   1\r  echo   2\r"
	if got := conn.waitSent(wantMulti); got != wantMulti {
		t.Fatalf("unbracketed multiline wire = %q, want %q", got, wantMulti)
	}

	// 3. Plain single-line payload without newlines or trailing spaces keeps handled=false pass-through.
	if m.handleTerminalPanePaste(sess.ID, pane, []byte("  echo   hello")) {
		t.Fatal("plain single-line paste without newlines or unsafe controls must pass through (handled=false)")
	}
}
