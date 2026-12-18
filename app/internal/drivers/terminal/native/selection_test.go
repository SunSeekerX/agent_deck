package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestShiftClickExtendsSelection(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), CopyOnSelect: CopyOnSelectClipboard})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("hello world\r\nsecond line\r\nthird line"))
	tt := newTester(func() { show(term) }, 400, 200)
	x, y := cellCenter(term, 0, 0)
	tt.Press(x-2, y)
	x, y = cellCenter(term, 4, 0)
	tt.Move(x+2, y)
	tt.Release(x+2, y)
	if got := tt.Clipboard(); got != "hello" {
		t.Fatalf("initial selection = %q", got)
	}
	for _, step := range []struct {
		col, row int
		want     string
	}{
		{5, 1, "hello world\nsecond"},
		{9, 2, "hello world\nsecond line\nthird line"},
		{2, 0, "hel"},
	} {
		x, y = cellCenter(term, step.col, step.row)
		tt.ClickAtWith(ui.Shift, x, y)
		if got := tt.Clipboard(); got != step.want {
			t.Errorf("Shift-click (%d,%d) copied %q, want %q", step.col, step.row, got, step.want)
		}
		tt.SetClipboard("sentinel")
		tt.Command("copy")
		if got := tt.Clipboard(); got != step.want {
			t.Errorf("Copy after Shift-click = %q, want %q", got, step.want)
		}
	}
}

func TestShiftClickKeepsSelectionAnchor(t *testing.T) {
	loadLib(t)
	for _, mode := range []string{"reverse", "word", "line", "copy off", "output", "mouse tracking"} {
		t.Run(mode, func(t *testing.T) {
			term, err := New(Options{Conn: newPipe()})
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			term.Feed([]byte("hello world\r\nsecond line\r\nthird line"))
			tt := newTester(func() { show(term) }, 400, 200)
			x, y := cellCenter(term, 0, 0)
			want := "hello world\nsecond"
			switch mode {
			case "reverse":
				x, y = cellCenter(term, 4, 1)
				tt.Press(x+2, y)
				x, y = cellCenter(term, 0, 1)
				tt.Move(x-2, y)
				tt.Release(x-2, y)
				want = "hello world\nsecon"
			case "word", "line":
				clicks := 2
				if mode == "line" {
					clicks = 3
				}
				for range clicks {
					tt.ClickAt(x, y)
				}
			default:
				tt.Press(x-2, y)
				x, y = cellCenter(term, 4, 0)
				tt.Move(x+2, y)
				tt.Release(x+2, y)
			}
			if mode == "output" {
				term.Feed([]byte("\r\nmore output"))
				tt.Frame()
			}
			if mode == "mouse tracking" {
				term.Feed([]byte("\x1b[?1000h\x1b[?1006h"))
			}
			x, y = cellCenter(term, 5, 1)
			if mode == "reverse" {
				x, y = cellCenter(term, 0, 0)
			}
			tt.SetClipboard("untouched")
			tt.ClickAtWith(ui.Shift, x, y)
			if got := tt.Clipboard(); got != "untouched" {
				t.Errorf("copy-on-select disabled: clipboard = %q", got)
			}
			tt.Command("copy")
			if got := tt.Clipboard(); got != want {
				t.Errorf("extended selection = %q, want %q", got, want)
			}
			term.Feed([]byte("\x1b[?1000l\x1b[?1006l"))
			// An ordinary click clears the selection. Shift-click must not
			// revive the previous selection's anchor after it is gone.
			x, y = cellCenter(term, 3, 2)
			tt.ClickAt(x, y)
			x, y = cellCenter(term, 8, 2)
			tt.ClickAtWith(ui.Shift, x, y)
			tt.SetClipboard("untouched")
			tt.Command("copy")
			if got := tt.Clipboard(); got != "untouched" {
				t.Errorf("Shift-click revived a cleared selection: %q", got)
			}
		})
	}
}

func TestShiftClickDragAutoscroll(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), CopyOnSelect: CopyOnSelectClipboard})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	for row := range 40 {
		term.Feed(fmt.Appendf(nil, "row%02d\r\n", row))
	}
	tt := newTester(func() { show(term) }, 400, 200)
	term.mu.Lock()
	term.term.ScrollToTop()
	term.mu.Unlock()
	tt.Frame()
	x, y := cellCenter(term, 0, 0)
	tt.Press(x-2, y)
	x, y = cellCenter(term, 4, 0)
	tt.Move(x+2, y)
	tt.Release(x+2, y)
	if got := tt.Clipboard(); got != "row00" {
		t.Fatalf("initial selection = %q", got)
	}
	v := term.v
	x, y = cellCenter(term, 4, 1)
	// A held Shift-click, followed by dragging beyond the bottom edge.
	// Use the view's real input handler so the button remains pressed.
	v.input(ptrEvent{kind: ui.PointerPress, mods: ui.Shift, x: x, y: y})
	v.input(ptrEvent{kind: ui.PointerMove, x: x, y: 240, button: -1})
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	v.input(ptrEvent{kind: ui.PointerRelease, x: x, y: 240})
	got := tt.Clipboard()
	if !strings.HasPrefix(got, "row00\nrow01\n") || !strings.Contains(got, fmt.Sprintf("row%02d", v.rows)) {
		t.Errorf("drag did not keep the anchor and scroll to another row: %q", got)
	}
	if v.selecting || v.ticking {
		t.Error("release left selection dragging or autoscroll active")
	}
}

func TestClickInPaddingAndStaleSizeDoNotDriftScrollback(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	for row := range 80 {
		term.Feed(fmt.Appendf(nil, "line-%03d content for scrollback stability\r\n", row))
	}
	tt := newTester(func() { show(term) }, 420, 215)
	term.mu.Lock()
	term.term.ScrollToTop()
	term.term.ScrollBy(10)
	before := term.term.Scrollbar()
	term.mu.Unlock()
	tt.Frame()

	v := term.v
	// 1. Click with 1px mouse jitter inside the bottom padding area (below the last
	// cell row but still inside the terminal box) must not trigger Ghostty autoscroll.
	bottomPadY := float32(v.oy+v.rows*v.cellH)/v.scale + 2
	if bottomPadY >= 214 {
		bottomPadY = 213
	}
	tt.Press(120, bottomPadY)
	tt.Move(121, bottomPadY+1)
	tt.Frame()
	tt.Release(121, bottomPadY+1)
	tt.Frame()

	term.mu.Lock()
	afterPad := term.term.Scrollbar()
	term.mu.Unlock()
	if afterPad.Offset != before.Offset {
		t.Fatalf("bottom-padding click jitter drifted scroll offset from %d to %d", before.Offset, afterPad.Offset)
	}
	if v.ticking || v.selecting {
		t.Fatalf("bottom-padding click left ticking=%v selecting=%v", v.ticking, v.selecting)
	}

	// 2. Stale narrower v.size (e.g. immediately after widening or remounting) must
	// not cause a click in the middle of the terminal to hit-test the scrollbar.
	v.size[0] = 200
	tt.Press(195, 100)
	tt.Release(195, 100)
	tt.Frame()

	term.mu.Lock()
	afterStale := term.term.Scrollbar()
	term.mu.Unlock()
	if afterStale.Offset != before.Offset {
		t.Fatalf("stale v.size caused mid-terminal click to jump scroll offset from %d to %d", before.Offset, afterStale.Offset)
	}

	// 3. Hover move with no button pressed must clear any leaked barHeld/selecting state.
	v.barHeld = true
	v.input(ptrEvent{kind: ui.PointerMove, x: 100, y: 180, button: -1, hoverOnly: true})
	tt.Frame()
	if v.barHeld {
		t.Fatal("hover-only move failed to clear stale barHeld")
	}
	term.mu.Lock()
	afterHover := term.term.Scrollbar()
	term.mu.Unlock()
	if afterHover.Offset != before.Offset {
		t.Fatalf("hover-only move drifted scroll offset from %d to %d", before.Offset, afterHover.Offset)
	}
}

func TestDragAutoscrollSpeedMatchesWindowsTerminalCurve(t *testing.T) {
	// 2px 死区内不滚动
	for _, d := range []float64{0, 1.0, 2.0} {
		if got := dragAutoscrollSpeed(d, 0); got != 0 {
			t.Fatalf("overshoot %.1f within deadzone returned %.2f, want 0", d, got)
		}
	}
	// 严格对齐 Windows Terminal v(d) = d^2/25 + 2
	cases := []struct {
		d    float64
		want float64
	}{
		{5, 3.0},
		{15, 11.0},
		{30, 38.0},
		{60, 146.0},
		{100, 402.0},
		{150, 902.0},
	}
	for _, tc := range cases {
		if got := dragAutoscrollSpeed(tc.d, 0); got != tc.want {
			t.Fatalf("dragAutoscrollSpeed(%.0f, 0) = %.2f, want %.2f", tc.d, got, tc.want)
		}
	}
	// 贴边精细区 (<24px) 持续按住不乱加速，便于逐行瞄准
	if got := dragAutoscrollSpeed(10, 2*time.Second); got != dragAutoscrollSpeed(10, 0) {
		t.Fatalf("near-border precision zone accelerated on hold: got %.2f, want %.2f", got, dragAutoscrollSpeed(10, 0))
	}
	// 中远距 (>=24px) 持续按住 1.35s 平滑增益至 2.5x，方便贴近屏幕底边时也能快速拖完长历史
	base := dragAutoscrollSpeed(40, 0)
	boosted := dragAutoscrollSpeed(40, 1500*time.Millisecond)
	if boosted != base*2.5 {
		t.Fatalf("sustained hold boost at 40px = %.2f, want %.2f (2.5x)", boosted, base*2.5)
	}
}

func TestDragAutoscrollAcceleratesWithDistanceAndStopsInsideViewport(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	for row := range 600 {
		term.Feed(fmt.Appendf(nil, "hist-%04d payload line for drag autoscroll acceleration\r\n", row))
	}
	tt := newTester(func() { show(term) }, 420, 200)
	tt.Frame()
	v := term.v

	measureUpwardScroll := func(dragY float32, dur time.Duration) uint64 {
		term.mu.Lock()
		term.term.ScrollToBottom()
		startOff := term.term.Scrollbar().Offset
		term.mu.Unlock()
		tt.Frame()

		cx, cy := cellCenter(term, 4, v.rows-2)
		v.input(ptrEvent{kind: ui.PointerPress, x: cx, y: cy})
		v.input(ptrEvent{kind: ui.PointerMove, x: cx, y: dragY, button: -1})
		tt.Frame()
		tt.Advance(dur)
		v.input(ptrEvent{kind: ui.PointerRelease, x: cx, y: dragY})
		tt.Frame()

		term.mu.Lock()
		endOff := term.term.Scrollbar().Offset
		term.mu.Unlock()
		if startOff <= endOff {
			return 0
		}
		return startOff - endOff
	}

	// 1. 2px 死区内 (-1.5px) 不应滚动
	if dead := measureUpwardScroll(-1.5, 160*time.Millisecond); dead != 0 {
		t.Fatalf("drag within 2px deadzone scrolled %d rows, want 0", dead)
	}

	// 2. 越界距离越远，相同时间内滚动行数按二次曲线显著加速
	nearRows := measureUpwardScroll(-20, 200*time.Millisecond)
	midRows := measureUpwardScroll(-60, 200*time.Millisecond)
	farRows := measureUpwardScroll(-140, 200*time.Millisecond)
	if nearRows < 1 || midRows <= nearRows*3 || farRows <= midRows*3 {
		t.Fatalf("expected strong quadratic drag-scroll acceleration (near=%d, mid=%d, far=%d)", nearRows, midRows, farRows)
	}

	// 3. 拖回视口内部必须立即停止自动滚动并清空状态
	term.mu.Lock()
	term.term.ScrollToBottom()
	term.mu.Unlock()
	tt.Frame()
	cx, cy := cellCenter(term, 4, v.rows-2)
	v.input(ptrEvent{kind: ui.PointerPress, x: cx, y: cy})
	v.input(ptrEvent{kind: ui.PointerMove, x: cx, y: -100, button: -1})
	tt.Frame()
	tt.Advance(64 * time.Millisecond)
	v.input(ptrEvent{kind: ui.PointerMove, x: cx, y: cy, button: -1})
	tt.Frame()
	if v.ticking {
		t.Fatal("moving pointer back inside viewport did not stop autoscroll")
	}
	term.mu.Lock()
	offInside := term.term.Scrollbar().Offset
	term.mu.Unlock()
	tt.Advance(160 * time.Millisecond)
	term.mu.Lock()
	offAfterWait := term.term.Scrollbar().Offset
	term.mu.Unlock()
	v.input(ptrEvent{kind: ui.PointerRelease, x: cx, y: cy})
	if offAfterWait != offInside {
		t.Fatalf("autoscroll kept drifting after returning inside viewport: %d -> %d", offInside, offAfterWait)
	}
}
