package termkit

import (
	"strings"
	"testing"
)

func TestScrollbarTrackerStreamAndNavigation(t *testing.T) {
	t.Parallel()

	tr := NewScrollbarTracker()
	tr.SetViewportSize(40, 10)

	// Feed 30 lines via sniffer to verify atomic hook
	sn := NewTerminalStreamSniffer(StreamCallbacks{})
	sn.SetScrollbarTracker(tr)
	for i := 0; i < 30; i++ {
		sn.Feed([]byte("line output text\r\n"))
	}

	total, viewRows, off, alt := tr.Snapshot()
	if alt {
		t.Fatal("expected altScreen=false")
	}
	if viewRows != 10 {
		t.Fatalf("viewRows=%d, want 10", viewRows)
	}
	if total < 30 {
		t.Fatalf("total=%d, want >= 30", total)
	}
	if off != total-viewRows {
		t.Fatalf("expected pinned bottom offset=%d, got %d", total-viewRows, off)
	}

	// Wheel scroll up unpins from bottom
	tr.ObserveWheelScroll(-8)
	_, _, offUp, _ := tr.Snapshot()
	if offUp != off-8 {
		t.Fatalf("after wheel up -8: offset=%d, want %d", offUp, off-8)
	}

	// Alt-screen CSI split across chunks
	sn.Feed([]byte("\x1b[?10"))
	sn.Feed([]byte("49h"))
	_, _, _, altOn := tr.Snapshot()
	if !altOn {
		t.Fatal("expected altScreen=true after split CSI ?1049h")
	}
	sn.Feed([]byte("\x1b[?1049l"))
	_, _, _, altOff := tr.Snapshot()
	if altOff {
		t.Fatal("expected altScreen=false after CSI ?1049l")
	}

	// Keyboard Home -> top, End -> bottom
	tr.ObserveKeyScroll(0, true, false, false)
	_, _, offTop, _ := tr.Snapshot()
	if offTop != 0 {
		t.Fatalf("after Home: offset=%d, want 0", offTop)
	}
	tr.ObserveKeyScroll(0, false, true, false)
	_, _, offEnd, _ := tr.Snapshot()
	if offEnd != total-viewRows {
		t.Fatalf("after End: offset=%d, want %d", offEnd, total-viewRows)
	}

	// Drag on right strip moves offset upward
	dragging := tr.ObserveDrag(400, 200, 395, 190, 14, 28, false, true)
	if !dragging {
		t.Fatal("expected ObserveDrag to engage when pressing on right scrollbar strip")
	}
	tr.ObserveDrag(400, 200, 395, 20, 14, 28, false, true)
	_, _, offDragged, _ := tr.Snapshot()
	if offDragged >= offEnd {
		t.Fatalf("expected dragging thumb upward to reduce offset, got %d >= %d", offDragged, offEnd)
	}
	if tr.ObserveDrag(400, 200, 395, 20, 14, 28, false, false) {
		t.Fatal("expected drag to end on pointer release")
	}

	// CSI 3J clears scrollback
	sn.Feed([]byte("\x1b[3J"))
	totalAfter, viewAfter, offAfter, _ := tr.Snapshot()
	if totalAfter != viewAfter || offAfter != 0 {
		t.Fatalf("after CSI 3J: total=%d view=%d off=%d", totalAfter, viewAfter, offAfter)
	}
}

func TestScrollbarTrackerInPlaceRedrawCreatesNoHistory(t *testing.T) {
	t.Parallel()

	tr := NewScrollbarTracker()
	tr.SetViewportSize(80, 10)

	// 1. Repeated cursor-home redraw (\x1b[Hprogress\r\n) must NOT create scrollback
	data := []byte(strings.Repeat("\x1b[Hprogress\r\n", 100))
	tr.FeedBytes(data)
	total, rows, off, alt := tr.Snapshot()
	if alt || total != rows || off != 0 {
		t.Fatalf("cursor-home redraw created fictitious history: total=%d rows=%d off=%d alt=%v", total, rows, off, alt)
	}

	// 2. Repeated cursor-up + line overwrite (\x1b[1Astatus\r\n) must NOT create scrollback
	tr.FeedBytes([]byte("line0\r\n"))
	tr.FeedBytes([]byte(strings.Repeat("\x1b[1Astatus 50%\r\n", 50)))
	total, rows, off, _ = tr.Snapshot()
	if total != rows || off != 0 {
		t.Fatalf("cursor-up in-place redraw created fictitious history: total=%d rows=%d off=%d", total, rows, off)
	}

	// 3. DECSTBM sub-region scrolling (\x1b[2;8r) must NOT push into scrollback
	tr.FeedBytes([]byte("\x1b[2;8r" + strings.Repeat("inside-region\r\n", 40)))
	total, rows, off, _ = tr.Snapshot()
	if total != rows || off != 0 {
		t.Fatalf("DECSTBM sub-region scroll created fictitious history: total=%d rows=%d off=%d", total, rows, off)
	}

	// 4. Reset scroll region and print 20 lines -> should produce exact scrollback
	tr.FeedBytes([]byte("\x1b[r" + strings.Repeat("real-log\r\n", 20)))
	total, rows, off, _ = tr.Snapshot()
	if total <= rows || off != total-rows {
		t.Fatalf("expected real scrollback after full-screen output, got total=%d rows=%d off=%d", total, rows, off)
	}
}

func TestScrollbarTrackerClearModesAndResize(t *testing.T) {
	t.Parallel()
	tr := NewScrollbarTracker()
	tr.SetViewportSize(80, 10)
	tr.FeedBytes([]byte(strings.Repeat("line\r\n", 30)))
	tr.SetViewportSize(80, 20)
	if total, rows, _, _ := tr.Snapshot(); total-rows != 11 {
		t.Fatalf("growing viewport must pull ten rows out of history, got %d", total-rows)
	}
	tr.SetViewportSize(80, 5)
	if total, rows, _, _ := tr.Snapshot(); total-rows != 26 {
		t.Fatalf("shrinking viewport must move rows into history, got %d", total-rows)
	}
	tr.ObserveClear()
	tr.FeedBytes([]byte("next\r\n"))
	if total, rows, _, _ := tr.Snapshot(); total-rows != 1 {
		t.Fatalf("clear-scrollback must preserve bottom-row cursor, got history %d", total-rows)
	}
	tr.ObserveClearScreen()
	tr.FeedBytes([]byte("prompt\r\n"))
	if total, rows, _, _ := tr.Snapshot(); total != rows {
		t.Fatalf("clear-screen must move prompt to the first row, got history %d", total-rows)
	}
}

func TestScrollbarTrackerAutoWrapModeAndWideEdge(t *testing.T) {
	t.Parallel()
	tr := NewScrollbarTracker()
	tr.SetViewportSize(80, 10)
	tr.FeedBytes([]byte("\x1b[?7l\x1b[10;1H" + strings.Repeat("x", 800)))
	if total, rows, _, _ := tr.Snapshot(); total != rows {
		t.Fatalf("disabled autowrap created %d history rows", total-rows)
	}
	tr.FeedBytes([]byte("\x1b[?7hxy"))
	if total, rows, _, _ := tr.Snapshot(); total-rows != 1 {
		t.Fatalf("re-enabled autowrap must resume scrolling, got %d", total-rows)
	}
	tr.FeedBytes([]byte("\x1bc\x1b[10;80H中"))
	if total, rows, _, _ := tr.Snapshot(); total-rows != 1 {
		t.Fatalf("wide glyph at final column must wrap before printing, got %d", total-rows)
	}
}
