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
