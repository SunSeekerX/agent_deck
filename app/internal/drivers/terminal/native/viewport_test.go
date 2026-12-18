package terminal

import (
	"bytes"
	"strings"
	"testing"
)

func TestPromptReferencesFollowReflowAndDiscardedHistory(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), NoBlink: true, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(20, 4)
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\along command that wraps\r\n\x1b]133;C\a" + strings.Repeat("output\r\n", 20)))
	term.Feed([]byte("\x1b]133;D;0\a\x1b]133;A\a$ \x1b]133;B\along command that wraps\r\n\x1b]133;C\a" + strings.Repeat("output\r\n", 20)))
	term.Resize(40, 4)
	if !term.JumpPrompt(-1) {
		t.Fatal("newest command missing after reflow")
	}
	newer := term.ScrollPosition().Offset
	if !term.JumpPrompt(-1) || term.ScrollPosition().Offset != 0 || newer == 0 {
		t.Fatalf("older command missing: %+v", term.ScrollPosition())
	}
	term.ScrollToBottom()
	term.ClearScrollback()
	if term.JumpPrompt(-1) {
		t.Fatal("discarded prompt remained navigable")
	}
}

func TestViewportMovesDuringSynchronizedOutputPaintImmediately(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), NoBlink: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { View(term).Style(fill) }, 400, 160)
	defer tt.Close()
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\aecho hello\r\n\x1b]133;C\a" + strings.Repeat("history\r\n", 60) + "LIVE>"))
	tt.Frame()
	bottom := bytes.Clone(tt.Image().Pix)
	if !term.JumpPrompt(-1) {
		t.Fatal("no prompt")
	}
	tt.Frame()
	if bytes.Equal(bottom, tt.Image().Pix) {
		t.Fatal("prompt navigation did not paint")
	}
	term.Feed([]byte("\x1b[?2026h"))
	term.ScrollToBottom()
	tt.Frame()
	if !bytes.Equal(bottom, tt.Image().Pix) {
		t.Fatal("held output prevented viewport repaint")
	}
	term.Feed([]byte("\x1b[?2026l"))
}

func BenchmarkScrollToBottomWithHistory(b *testing.B) {
	if err := Load(); err != nil {
		b.Fatal(err)
	}
	term, err := New(Options{Conn: newPipe(), Scrollback: 128 << 20})
	if err != nil {
		b.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte(strings.Repeat("long history line\r\n", 20000)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		term.ScrollToBottom()
	}
}

func TestStickyCommandAnchorLifecycleAndOSC633Split(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), NoBlink: true, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(80, 8)

	// Feed OSC 633;E split across chunk boundaries before OSC 133;C.
	term.Feed([]byte("\x1b]133;A\aPS D:\\app> \x1b]133;B\anpm run dev\r\n\x1b]633;E;npm "))
	term.Feed([]byte("run dev\x07\x1b]133;C\a" + strings.Repeat("vite ready line\r\n", 24)))

	anchor, total, ok := term.StickyCommandAtTop()
	if !ok || total != 1 {
		t.Fatalf("expected sticky running command, got ok=%v total=%d anchor=%+v", ok, total, anchor)
	}
	if anchor.Command != "npm run dev" || !anchor.Running || anchor.Row != 0 {
		t.Fatalf("unexpected sticky anchor: %+v", anchor)
	}

	// Jumping directly to the anchor hides the sticky bar (since row 0 is now visible at offset 0).
	term.ScrollToRowAndHighlight(anchor.Row)
	if pos := term.ScrollPosition(); pos.Offset != 0 {
		t.Fatalf("expected offset 0 after anchor jump, got %+v", pos)
	}
	if _, _, stillSticky := term.StickyCommandAtTop(); stillSticky {
		t.Fatal("sticky header should hide when command start row is already visible at top")
	}

	// Finish command 1 with exit code 130, then run command 2 with exit code 0.
	term.ScrollToBottom()
	term.Feed([]byte("\x1b]133;D;130\a\x1b]133;A\aPS D:\\app> \x1b]133;B\apnpm test\r\n\x1b]633;E;pnpm test\x07\x1b]133;C\a" + strings.Repeat("PASS spec\r\n", 20) + "\x1b]133;D;0\a"))

	anchors := term.CommandAnchors()
	if len(anchors) != 2 {
		t.Fatalf("expected 2 command anchors, got %d: %+v", len(anchors), anchors)
	}
	if anchors[0].Command != "npm run dev" || anchors[0].Running || !anchors[0].HasExitCode || anchors[0].ExitCode != 130 {
		t.Fatalf("unexpected first anchor: %+v", anchors[0])
	}
	if anchors[1].Command != "pnpm test" || anchors[1].Running || !anchors[1].HasExitCode || anchors[1].ExitCode != 0 {
		t.Fatalf("unexpected second anchor: %+v", anchors[1])
	}

	// Scrolling to middle of command 1 should stick command 1; bottom should stick command 2.
	term.ScrollToRow(10)
	a1, _, ok1 := term.StickyCommandAtTop()
	if !ok1 || a1.Command != "npm run dev" {
		t.Fatalf("expected command 1 sticky at row 10, got ok=%v anchor=%+v", ok1, a1)
	}
	term.ScrollToBottom()
	a2, _, ok2 := term.StickyCommandAtTop()
	if !ok2 || a2.Command != "pnpm test" {
		t.Fatalf("expected command 2 sticky at bottom, got ok=%v anchor=%+v", ok2, a2)
	}
}

func TestStickyCommandFallbackWithoutOSC633AndPrivacyRedaction(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), NoBlink: true, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(80, 6)

	// OSC 133 only (no OSC 633;E): should extract text after OSC 133;B.
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\agit log --stat\r\n\x1b]133;C\a" + strings.Repeat("commit abc\r\n", 14) + "\x1b]133;D;0\a"))
	// Sensitive command must be redacted before reaching UI.
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\aexport API_KEY=sk-1234567890abcdef123456\r\n\x1b]633;E;export API_KEY=sk-1234567890abcdef123456\x07\x1b]133;C\a" + strings.Repeat("ok\r\n", 14)))

	anchors := term.CommandAnchors()
	if len(anchors) != 2 {
		t.Fatalf("expected 2 anchors, got %d", len(anchors))
	}
	if anchors[0].Command != "git log --stat" {
		t.Fatalf("expected screen-extracted command 'git log --stat', got %q", anchors[0].Command)
	}
	if strings.Contains(anchors[1].Command, "sk-123456") || anchors[1].Command != "export ***" {
		t.Fatalf("sensitive command was not redacted properly: %q", anchors[1].Command)
	}
}

func TestHeuristicAnchorWithoutShellIntegration(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), NoBlink: true, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(80, 6)

	// Simulate cmd.exe without OSC 133: prompt+command typed, user hits Enter (Send "\r"), then output scrolls.
	term.Feed([]byte(`D:\code\app>npm run dev`))
	term.Send([]byte("\r"))
	term.Feed([]byte("\r\n" + strings.Repeat("server listening...\r\n", 18)))

	anchor, total, ok := term.StickyCommandAtTop()
	if !ok || total != 1 || !anchor.Synthetic {
		t.Fatalf("expected heuristic sticky anchor, got ok=%v total=%d anchor=%+v", ok, total, anchor)
	}
	if anchor.Command != "npm run dev" || anchor.Row != 0 {
		t.Fatalf("unexpected heuristic anchor: %+v", anchor)
	}
}

func TestSuppressedOSC633AndUnpairedExplicitAndWrappedHeuristic(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), NoBlink: true, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(80, 6)

	// 1. Empty OSC 633;E; (explicit shell suppression) must never fall back to raw screen PromptLine.
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\asecret-non-regex-cmd --flag\r\n\x1b]633;E;\x07\x1b]133;C\a" + strings.Repeat("out\r\n", 10) + "\x1b]133;D;0\a"))
	// 2. Unpaired OSC 633;E before an aborted prompt (new OSC 133;A arrives without OSC 133;C) must not shift into next command.
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\aaborted-cmd\x1b]633;E;aborted-cmd\x07^C\r\n"))
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\areal-next-cmd\r\n\x1b]133;C\a" + strings.Repeat("ok\r\n", 10) + "\x1b]133;D;0\a"))
	// 3. Bare pasted API key must never expose the key in DisplayCommand().
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\ask-proj-1234567890abcdef\r\n\x1b]633;E;sk-proj-1234567890abcdef\x07\x1b]133;C\a" + strings.Repeat("err\r\n", 10) + "\x1b]133;D;127\a"))

	anchors := term.CommandAnchors()
	if len(anchors) != 3 {
		t.Fatalf("expected 3 anchors, got %d: %+v", len(anchors), anchors)
	}
	if !anchors[0].Suppressed || anchors[0].Command != "" || anchors[0].PromptLine != "" || anchors[0].DisplayCommand() != "" {
		t.Fatalf("suppressed command leaked text: %+v display=%q", anchors[0], anchors[0].DisplayCommand())
	}
	if anchors[1].Command != "real-next-cmd" {
		t.Fatalf("unpaired OSC 633;E shifted into next command: got %q, want %q", anchors[1].Command, "real-next-cmd")
	}
	if strings.Contains(anchors[2].DisplayCommand(), "sk-proj") || anchors[2].DisplayCommand() != "***" {
		t.Fatalf("bare API key leaked in DisplayCommand: %q", anchors[2].DisplayCommand())
	}

	// 4. Wrapped heuristic command (cmd.exe without OSC 133) must capture all soft-wrapped lines and anchor at row 0.
	termWrap, err := New(Options{Conn: newPipe(), NoBlink: true, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer termWrap.Close()
	termWrap.Resize(20, 6)
	longCmd := `C:\>echo alpha-beta-gamma-delta`
	termWrap.Feed([]byte(longCmd))
	termWrap.Send([]byte("\r"))
	termWrap.Feed([]byte("\r\n" + strings.Repeat("line\r\n", 12)))

	wa, total, ok := termWrap.StickyCommandAtTop()
	if !ok || total != 1 {
		t.Fatalf("expected wrapped heuristic anchor, got ok=%v total=%d", ok, total)
	}
	if wa.Row != 0 {
		t.Fatalf("wrapped heuristic anchor should point to start row 0, got %d", wa.Row)
	}
	if wa.Command != "echo alpha-beta-gamma-delta" {
		t.Fatalf("wrapped heuristic command truncated: got %q", wa.Command)
	}
}

func TestStickyPrivateAndWrappedInput(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"$ curl --silent --user alice:example https://example.org", "curl ***"},
		{"$  echo private", ""},
		{"unknown prompt input", ""},
		{"\x1b]133;A\a$ \x1b]133;B\a echo private\r\n\x1b]133;C\a", ""},
		{"\x1b]133;A\a$ \x1b]133;B\acurl --silent --user alice:example https://example.org\r\n\x1b]133;C\a", "curl ***"},
	} {
		term, err := New(Options{Conn: newPipe(), NoBlink: true, Scrollback: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		term.Resize(23, 6)
		term.Feed([]byte(tc.line))
		term.Send([]byte("\r"))
		a := term.CommandAnchors()
		term.Close()
		if len(a) != 1 || a[0].DisplayCommand() != tc.want || a[0].Suppressed != (tc.want == "") || a[0].PromptLine != "" {
			t.Fatalf("incorrect anchor for %q: %+v", tc.line, a)
		}
	}
}
