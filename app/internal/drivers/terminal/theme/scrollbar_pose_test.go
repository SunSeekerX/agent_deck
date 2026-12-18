package termtheme

import (
	"io"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTerminalScrollbarZoomedPoseClickDoesNotFalseDrag(t *testing.T) {
	r, w := io.Pipe()
	conn := &scrollbarViewConn{r: r, w: w}
	term, err := terminal.New(terminal.Options{
		Conn:          conn,
		NoExitMessage: true,
		NoBlink:       true,
		Theme:         terminal.DarkTheme(),
		DarkTheme:     terminal.DarkTheme(),
	})
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	tracker := termkit.NewScrollbarTracker()
	tc := appcfg.DefaultConfig().Terminal
	tc.ScrollbarMode = "always"
	tc.ScrollbarWidth = 10
	var cache ScopedTerminalThemeCache
	var termEl ui.Element

	// Simulate Canvas zoom (0.75 Pose scale): ev.X is in unposed layout space (0..480)
	// while el.Bounds().W is Pose-scaled (360). Clicking at ~74% of layout width
	// (layout X ≈ 355, overlapping Pose-scaled [346..360] scrollbar strip) must not
	// trigger false scrollbar drag in tracker or drift scrollback.
	tt := ui.NewTester(func() {
		ui.Box().Style(style.Width(480), style.Height(240), style.Scale(0.75)).Children(func() {
			RenderTerminalView("zoomed-pose", term, &termEl, tc, style.Hex("#d8dee9"), true, tracker, &cache, nil)
		})
	}, 520, 300)
	t.Cleanup(tt.Close)
	frame := func() { tt.Frame(); tt.Frame() }
	frame()
	cols, rows := term.Size()
	tracker.SetViewportSize(cols, rows)
	data := []byte(strings.Repeat("zoomed-pose-line\r\n", 100))
	term.Feed(data)
	tracker.FeedBytes(data)
	frame()

	b := termEl.Bounds()
	mid := ui.Point{X: b.X + b.W*0.5, Y: b.Y + b.H*0.5}
	for range 5 {
		tt.Wheel(mid, 0, -100, false, 0)
		frame()
	}
	before := term.ScrollPosition()
	if before.AtBottom {
		t.Fatalf("expected terminal scrolled up before click, got %+v", before)
	}

	target := ui.Point{X: b.X + b.W*0.74, Y: b.Y + b.H*0.5}
	tt.Press(target, 0)
	frame()
	if tracker.IsDragging() {
		t.Fatalf("clicking interior of zoomed Pose terminal falsely triggered scrollbar drag (bounds=%+v layout=%+v)", termEl.Bounds(), termEl.LayoutBounds())
	}
	tt.Release(target)
	frame()
	after := term.ScrollPosition()
	if after != before {
		t.Fatalf("clicking zoomed Pose terminal drifted scrollback: before=%+v after=%+v", before, after)
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected zero untracked reads, got %v", tt.Untracked())
	}
}
