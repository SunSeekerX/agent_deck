package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	termemu "agent_deck/internal/drivers/terminal/emu"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type sshScrollbarTestStream struct {
	pr *io.PipeReader
	pw *io.PipeWriter
}

func (s *sshScrollbarTestStream) Read(p []byte) (int, error)  { return s.pr.Read(p) }
func (s *sshScrollbarTestStream) Write(p []byte) (int, error) { return len(p), nil }
func (s *sshScrollbarTestStream) Resize(_, _ int) error       { return nil }
func (s *sshScrollbarTestStream) Wait() error                 { return nil }
func (s *sshScrollbarTestStream) Close() error {
	_ = s.pw.Close()
	_ = s.pr.Close()
	return nil
}

func TestSSHTerminalScrollbarDragAndVisibilityConfig(t *testing.T) {
	t.Parallel()

	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})

	pr, pw := io.Pipe()
	stream := &sshScrollbarTestStream{pr: pr, pw: pw}
	sess := termemu.NewSession("ssh-sb-test", stream, 80, 10, termemu.SessionHooks{})
	t.Cleanup(func() {
		sess.Close()
		_ = stream.Close()
	})

	var b strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, "ssh-scroll-line-%03d\r\n", i)
	}
	_, _ = pw.Write([]byte(b.String()))

	deadline := time.Now().Add(2 * time.Second)
	var snap termemu.FrameSnapshot
	for time.Now().Before(deadline) {
		snap = sess.Snapshot()
		if snap.ScrollbackLen >= 50 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap.ScrollbackLen < 50 {
		t.Fatalf("expected non-empty scrollback >= 50, got %d", snap.ScrollbackLen)
	}

	w := newTerminalWidgetState()
	w.lastW = 600
	w.lastH = 240
	w.lastSnap = snap
	tc := appcfg.DefaultConfig().Terminal
	tc.ScrollbarMode = "always"
	tc.ScrollbarWidth = 14
	w.scrollbarMode = tc.NormalizedScrollbarMode()
	w.scrollbarStyle = termtheme.ResolveScrollbarStyle(tc, style.Hex("#EDF2FA"), true)

	tab := &sshTerminalTab{
		ID:      "tab-sb",
		session: sess,
		widget:  w,
	}

	// Pointer press near top of right scrollbar strip should jump scroll offset upward
	if !m.handleTerminalPointer(tab, ui.PointerEvent{Kind: ui.PointerPress, Button: 0, X: 594, Y: 20}) {
		t.Fatal("expected scrollbar PointerPress to be consumed")
	}
	if !w.scrollbarDrag {
		t.Fatal("expected w.scrollbarDrag=true after pressing scrollbar")
	}
	if sess.ScrollOffset() <= 0 {
		t.Fatalf("expected ScrollOffset > 0 after jumping near top of track, got %d", sess.ScrollOffset())
	}

	// Pointer move down toward bottom should reduce ScrollOffset back toward 0
	topOff := sess.ScrollOffset()
	if !m.handleTerminalPointer(tab, ui.PointerEvent{Kind: ui.PointerMove, Button: 0, X: 594, Y: 230}) {
		t.Fatal("expected scrollbar PointerMove during drag to be consumed")
	}
	if sess.ScrollOffset() >= topOff {
		t.Fatalf("expected dragging downward to reduce ScrollOffset below %d, got %d", topOff, sess.ScrollOffset())
	}

	// Release ends drag
	if !m.handleTerminalPointer(tab, ui.PointerEvent{Kind: ui.PointerRelease, Button: 0, X: 594, Y: 230}) {
		t.Fatal("expected scrollbar PointerRelease to be consumed")
	}
	if w.scrollbarDrag {
		t.Fatal("expected w.scrollbarDrag=false after PointerUp")
	}

	// Hidden mode disables scrollbar hit-testing
	w.scrollbarMode = "hidden"
	if w.overSSHScrollbar(594, 100) {
		t.Fatal("expected overSSHScrollbar=false when mode is hidden")
	}
}
