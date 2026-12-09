package ui

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"agent_deck/internal/drivers/terminal/native"
)

func newCommandNavigationTerminal(t *testing.T, count int) *terminal.Terminal {
	t.Helper()
	pipe := &uiTestPipeConn{ch: make(chan []byte, 1), closed: make(chan struct{})}
	term, err := terminal.New(terminal.Options{Conn: pipe, NoBlink: true, NoExitMessage: true, Scrollback: 128 << 20})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	term.Resize(80, 8)
	var stream strings.Builder
	for run := range count {
		stream.WriteString("\x1b]133;A\a$ \x1b]133;B\anpm run dev\r\n\x1b]133;C\a")
		for row := range 25 {
			fmt.Fprintf(&stream, "RUN_%d_LINE_%d\r\n", run, row)
		}
		stream.WriteString("\x1b]133;D;0\a")
	}
	stream.WriteString("\x1b]133;A\aLIVE$ \x1b]133;B\a")
	term.Feed([]byte(stream.String()))
	return term
}

func TestCommandNavigationIgnoresOutputMatchesAndRapidKeys(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	term := newCommandNavigationTerminal(t, 3)
	term.Feed([]byte("\r\nOUTPUT: npm run dev\r\n" + strings.Repeat("more output\r\n", 20)))
	pane := &embeddedTermPane{Term: term}
	// Neither a UI frame nor a search tick occurs between these key presses.
	for _, offset := range []int{52, 26, 0} {
		if !m.jumpEmbeddedPaneCommandBlock(pane, true) || term.ScrollPosition().Offset != offset {
			t.Fatalf("jump landed on output or lost a key: %+v, want row %d", term.ScrollPosition(), offset)
		}
	}
	if got := term.SearchStatus(); got.Text != "" {
		t.Fatalf("command navigation started a text search: %+v", got)
	}
}

func TestCommandReturnToBottomDuringSynchronizedOutput(t *testing.T) {
	term := newCommandNavigationTerminal(t, 3)
	if !term.JumpPrompt(-1) || term.ScrollPosition().AtBottom {
		t.Fatal("did not leave bottom")
	}
	term.Feed([]byte("\x1b[?2026h"))
	scrollEmbeddedTermToBottom(term)
	if !term.ScrollPosition().AtBottom {
		t.Fatal("synchronized output discarded scroll-to-bottom")
	}
	term.Feed([]byte("\x1b[?2026l"))
}

func TestCommandReturnToBottomDoesNotExportHistory(t *testing.T) {
	term := newCommandNavigationTerminal(t, 1)
	term.Feed([]byte(strings.Repeat("large history line\r\n", 20000)))
	if !term.JumpPrompt(-1) {
		t.Fatal("no prompt")
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	scrollEmbeddedTermToBottom(term)
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<10 {
		t.Fatalf("return-to-bottom allocated %d bytes for history", allocated)
	}
	if !term.ScrollPosition().AtBottom {
		t.Fatal("did not return to bottom")
	}
}
