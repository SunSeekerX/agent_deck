package termemu

import (
	"io"
	"strings"
	"testing"
)

type anchorTestStream struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func newAnchorTestStream() *anchorTestStream {
	r, w := io.Pipe()
	return &anchorTestStream{r: r, w: w}
}

func (a *anchorTestStream) Read(p []byte) (int, error)  { return a.r.Read(p) }
func (a *anchorTestStream) Write(p []byte) (int, error) { return len(p), nil }
func (a *anchorTestStream) Resize(int, int) error       { return nil }
func (a *anchorTestStream) Wait() error                 { return nil }
func (a *anchorTestStream) Close() error {
	_ = a.w.Close()
	return a.r.Close()
}

func TestSSHCommandAnchorsStickyAndJump(t *testing.T) {
	t.Parallel()

	s := NewSession("ssh-anchor-test", newAnchorTestStream(), 80, 6, SessionHooks{})
	defer s.Close()

	// Write a prompt + command onto the emulator, trigger anchor recording, then scroll out of view.
	s.emuMu.Lock()
	_, _ = s.emu.Write([]byte("root@prod:~# npm run dev"))
	s.emuMu.Unlock()
	s.recordCommandAnchorFromCursor()

	s.emuMu.Lock()
	_, _ = s.emu.Write([]byte("\r\n" + strings.Repeat("listening on :3000\r\n", 20)))
	s.emuMu.Unlock()

	anchor, total, ok := s.StickyCommandAtTop()
	if !ok || total != 1 {
		t.Fatalf("expected sticky SSH anchor, got ok=%v total=%d anchor=%+v", ok, total, anchor)
	}
	if anchor.Command != "npm run dev" || anchor.Row != 0 {
		t.Fatalf("unexpected SSH anchor: %+v", anchor)
	}

	s.ScrollToAbsLineTop(anchor.Row)
	if _, _, stillSticky := s.StickyCommandAtTop(); stillSticky {
		t.Fatal("sticky SSH anchor should hide when scrolled directly to row 0")
	}

	// Sensitive command must be redacted.
	s.ScrollToBottom()
	s.emuMu.Lock()
	_, _ = s.emu.Write([]byte("root@prod:~# export OPENAI_API_KEY=sk-1234567890abcdef123456"))
	s.emuMu.Unlock()
	s.recordCommandAnchorFromCursor()
	s.emuMu.Lock()
	_, _ = s.emu.Write([]byte("\r\n" + strings.Repeat("exported ok\r\n", 18)))
	s.emuMu.Unlock()

	anchors := s.CommandAnchors()
	if len(anchors) != 2 {
		t.Fatalf("expected 2 SSH anchors, got %d", len(anchors))
	}
	if strings.Contains(anchors[1].Command, "sk-123456") || anchors[1].Command != "export ***" {
		t.Fatalf("sensitive SSH command not redacted: %q", anchors[1].Command)
	}

	// Jump backwards should land on the newer anchor, then older anchor, then forward back to bottom.
	row2, ok := s.JumpCommandAnchor(-1)
	if !ok || row2 != anchors[1].Row {
		t.Fatalf("expected first JumpCommandAnchor(-1) to land on anchor 2 (%d), got ok=%v row=%d", anchors[1].Row, ok, row2)
	}
	row1, ok := s.JumpCommandAnchor(-1)
	if !ok || row1 != anchors[0].Row {
		t.Fatalf("expected second JumpCommandAnchor(-1) to land on anchor 1 (%d), got ok=%v row=%d", anchors[0].Row, ok, row1)
	}
	if s.ScrollOffset() == 0 {
		t.Fatal("expected non-zero scroll offset after jumping backwards")
	}
	if rowBack, ok := s.JumpCommandAnchor(1); !ok || rowBack != anchors[1].Row {
		t.Fatalf("expected JumpCommandAnchor(+1) to advance to anchor 2 (%d), got ok=%v row=%d", anchors[1].Row, ok, rowBack)
	}
	if _, ok := s.JumpCommandAnchor(1); !ok || s.ScrollOffset() != 0 {
		t.Fatalf("expected final JumpCommandAnchor(+1) to return to bottom, scrollOffset=%d", s.ScrollOffset())
	}

	// Jumping directly to anchor 2's row must NOT pin anchor 1 on top of anchor 2 (#6).
	s.ScrollToAbsLineTop(anchors[1].Row)
	if a, _, sticky := s.StickyCommandAtTop(); sticky {
		t.Fatalf("expected no sticky bar when scrolled directly onto anchor 2 row %d, got %+v", anchors[1].Row, a)
	}
}

func TestSSHAnchorsWrappedRedactionAndFirstScrollbackCapEviction(t *testing.T) {
	t.Parallel()

	// 1. Wrapped command on narrow terminal captures full command + anchors at first row,
	// and redacts secrets even if the secret lands on a wrapped continuation line (#2, #7).
	s := NewSession("ssh-wrap-test", newAnchorTestStream(), 20, 6, SessionHooks{})
	defer s.Close()

	s.emuMu.Lock()
	_, _ = s.emu.Write([]byte("$ curl -H 'Authorization: Bearer sk-1234567890abcdef' https://x"))
	s.emuMu.Unlock()
	s.recordCommandAnchorFromCursor()

	anchors := s.CommandAnchors()
	if len(anchors) != 1 {
		t.Fatalf("expected 1 wrapped anchor, got %d", len(anchors))
	}
	if anchors[0].Row != 0 {
		t.Fatalf("wrapped SSH anchor should point to row 0, got %d", anchors[0].Row)
	}
	if strings.Contains(anchors[0].Command, "sk-123456") || anchors[0].Command != "curl ***" {
		t.Fatalf("wrapped SSH secret command not redacted properly: %q", anchors[0].Command)
	}

	// 2. Bare pasted secret on SSH must return "***", never exposing the key (#2).
	s.emuMu.Lock()
	_, _ = s.emu.Write([]byte("\r\n$ sk-proj-1234567890abcdef"))
	s.emuMu.Unlock()
	s.recordCommandAnchorFromCursor()
	anchors = s.CommandAnchors()
	if len(anchors) != 2 || anchors[1].Command != "***" {
		t.Fatalf("bare SSH secret leaked: %+v", anchors)
	}

	// 3. First chunk crossing sbLimit must shift anchors by exact evicted rows (#8).
	s2 := NewSession("ssh-evict-test", newAnchorTestStream(), 40, 5, SessionHooks{})
	defer s2.Close()
	s2.SetScrollbackSize(500)
	s2.writeOutput([]byte(strings.Repeat("\r\n", 502)), 1)
	s2.writeOutput([]byte("$ tail -f app.log"), 2)
	s2.recordCommandAnchorFromCursor()
	s2.writeOutput([]byte(strings.Repeat("\r\n", 20)), 3)
	if a := s2.CommandAnchors(); len(a) != 1 || a[0].Row != 484 {
		t.Fatalf("first eviction: %+v", a)
	}
	s2.writeOutput([]byte(strings.Repeat("x", 121)), 4)
	if a := s2.CommandAnchors(); len(a) != 1 || a[0].Row != 481 {
		t.Fatalf("soft wraps: %+v", a)
	}
	s2.ScrollToAbsLineTop(481)
	if got := s2.Snapshot(); got.ScrollbackLen != 500 || !strings.HasPrefix(snapshotPlainText(got), "$ tail -f app.log") {
		t.Fatalf("misplaced anchor: %q", snapshotPlainText(got))
	}
	s2.writeOutput([]byte(strings.Repeat("\r\n", 1100)+"$ next"), 5)
	if len(s2.CommandAnchors()) != 0 || s2.Snapshot().ScrollbackLen != 500 {
		t.Fatal("expired anchor or excess rows after compaction")
	}
}

func TestSSHPrivateAndWrappedPrompt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ line, want string }{
		{"$ curl --silent --user alice:example https://example.org", "curl ***"},
		{"$  echo private", ""},
		{"unknown prompt input", ""},
		{"$ echo hello > file", "echo hello > file"},
	} {
		s := NewSession("privacy", newAnchorTestStream(), 23, 5, SessionHooks{})
		s.writeOutput([]byte(tc.line), 1)
		s.recordCommandAnchorFromCursor()
		a := s.CommandAnchors()
		s.Close()
		if len(a) != 1 || a[0].Command != tc.want || a[0].Suppressed != (tc.want == "") || a[0].PromptLine != "" {
			t.Fatalf("incorrect anchor for %q: %+v", tc.line, a)
		}
	}
}
