package ui

import (
	"strings"
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
)

func TestTerminalProtocolReplyBypassesInputLockAndBroadcast(t *testing.T) {
	primary, secondary := newPasteParityCaptureConn(), newPasteParityCaptureConn()
	mainConn := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialConn: primary})
	otherConn := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialConn: secondary})
	defer mainConn.Close()
	defer otherConn.Close()
	mainConn.SetReadOnly(true)
	conn := &broadcastInputConn{inner: mainConn, targets: func() []*termkit.ReconnectableConn { return []*termkit.ReconnectableConn{otherConn} }}
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("\x1b[6n"))
	if got := primary.waitSent("\x1b[1;1R"); got != "\x1b[1;1R" {
		t.Fatalf("read-only blocked protocol response: %q", got)
	}
	secondary.mu.Lock()
	got := secondary.sent.String()
	secondary.mu.Unlock()
	if got != "" {
		t.Fatalf("cursor response was broadcast into another shell: %q", got)
	}
	mainConn.SetReadOnly(false)
	term.Send([]byte("user input"))
	if got := primary.waitSent("user input"); got != "user input" {
		t.Fatalf("user input changed: %q", got)
	}
	if got := secondary.waitSent("user input"); got != "user input" {
		t.Fatalf("user broadcast changed: %q", got)
	}
	// Also ensure a protocol reply during normal input remains private.
	term.Feed([]byte("\x1b[6n"))
	if got := primary.waitSent("\x1b[1;1R"); !strings.Contains(got, "\x1b[1;1R") {
		t.Fatalf("missing protocol response: %q", got)
	}
	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) {
		secondary.mu.Lock()
		got = secondary.sent.String()
		secondary.mu.Unlock()
		if got != "" {
			t.Fatalf("protocol response reached another pane: %q", got)
		}
		time.Sleep(time.Millisecond)
	}
}
