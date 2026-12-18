package ui

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/drivers/terminal/emu"
	"github.com/egoist/mygo/ui"
)

func TestSSHWebLinkPointer(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	pr, pw := io.Pipe()
	stream := &sshScrollbarTestStream{pr: pr, pw: pw}
	sess := termemu.NewSession("ssh-links", stream, 80, 8, termemu.SessionHooks{})
	t.Cleanup(func() { _ = sess.Close(); _ = stream.Close() })
	const raw = "docs.example.com/get?v=2&x=3"
	if _, err := io.WriteString(pw, "地址（"+raw+"），\r\nlocalhost:8080\r\nend"); err != nil {
		t.Fatal(err)
	}
	w := newTerminalWidgetState()
	for deadline := time.Now().Add(2 * time.Second); ; {
		w.lastSnap = sess.Snapshot()
		if len(w.lastSnap.Lines) > 2 && w.lastSnap.Lines[2].Cells[0].Text == "e" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no terminal output")
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.lastW, w.lastH = 900, 200
	w.ensureMetrics(w.fontFamily)
	tab := &sshTerminalTab{ID: "links", session: sess, widget: w}
	click := func(x, y int, mods ui.Modifiers, clicks int) {
		t.Helper()
		ev := ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: clicks, Mods: mods, X: termPadX + (float32(x)+0.5)*w.cellW, Y: termPadY + (float32(y)+0.5)*w.cellH}
		if !m.handleTerminalPointer(tab, ev) {
			t.Fatal("pointer press ignored")
		}
		ev.Kind = ui.PointerRelease
		m.handleTerminalPointer(tab, ev)
	}
	m.sshCfg.CopyOnSelect = false
	click(10, 0, 0, 1)
	click(10, 0, 0, 2)
	if got, ok := w.selectedText(sess); !ok || got != raw {
		t.Fatalf("selected %q, want %q", got, raw)
	}
	n := len(h.toasts)
	click(9, 0, ui.Cmd, 1)
	click(3, 1, ui.Cmd, 1)
	if len(h.toasts) != n+2 || h.toasts[n].Description != "https://"+raw || h.toasts[n+1].Description != "http://localhost:8080" {
		t.Fatalf("opened %+v", h.toasts[n:])
	}
	w.selectWordAt(termCellPos{line: 0, col: 12}, w.lastSnap, ".")
	if got, ok := w.selectedText(sess); !ok || got != "example" {
		t.Fatalf("custom separators selected %q", got)
	}
}

func TestSSHWebLinkBoundaries(t *testing.T) {
	t.Parallel()
	cells := make([]termemu.SnapshotCell, len("example.com"))
	for i, r := range "example.com" {
		cells[i] = termemu.SnapshotCell{Text: string(r), Width: 1, LinkURL: "https://actual.example/"}
	}
	snap := termemu.FrameSnapshot{ScrollbackLen: 20, ScrollOffset: 6, Lines: []termemu.SnapshotLine{{AbsIndex: 14, Cells: cells}}}
	pos := termCellPos{line: 14, col: 3}
	if got := sshWebLinkAt(snap, pos); got != (sshWebLink{"https://actual.example/", 0, len(cells)}) {
		t.Errorf("OSC 8 got %+v", got)
	}
	for _, unsafe := range []string{"file:///C:/foo", "javascript:alert(1)", "ms-windows-store://pdp/"} {
		for i := range cells {
			cells[i].LinkURL = unsafe
		}
		if got := sshWebLinkAt(snap, pos); got.target != "" {
			t.Errorf("unexpected remote link %q", got.target)
		}
	}
	h := newStubSSHHost(true)
	m := New()
	m.host = h
	m.openSSHWebLink("https://\u0430pple.com/login")
	if len(h.confirms) != 1 || !strings.Contains(h.confirms[0].Message, "xn--") || len(h.toasts) != 0 {
		t.Fatalf("missing IDN confirmation: %+v", h.confirms)
	}
	h.cfg.Terminal.SafeURISchemes = []string{"https"}
	m.openSSHWebLink("http://localhost:5173")
	if len(h.confirms) != 2 || len(h.toasts) != 0 {
		t.Fatal("ignored user scheme list")
	}
}
