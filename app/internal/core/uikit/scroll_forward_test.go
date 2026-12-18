package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWheelForwardReversalAtBoundary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bottom bool
		resume bool
	}{
		{name: "top"},
		{name: "bottom", bottom: true},
		{name: "top_then_resume", resume: true},
		{name: "bottom_then_resume", bottom: true, resume: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := ui.NewScrollState()
			tester := ui.NewTester(func() {
				ui.ScrollView().Style(s.Width(300), s.Height(200)).TrackScroll(state).Children(func() {
					ui.Box().Style(s.Width(280), s.Height(2000))
				})
			}, 320, 240)
			defer tester.Close()
			start, delta := float32(0), float32(100)
			if tc.bottom {
				start = ui.Untrack(func() float32 { return state.MaxY() })
				delta = -delta
			}
			state.ScrollTo(0, start)
			tester.Frame()
			forward := newWheelForwardHandler(state)
			if !forward(ui.ScrollEvent{DY: delta}) {
				t.Fatal("initial inward wheel was not consumed")
			}
			if !forward(ui.ScrollEvent{DY: -delta}) {
				t.Fatal("reversal must cancel the queued inward scroll")
			}
			want := start
			if tc.resume {
				if !forward(ui.ScrollEvent{DY: delta / 5}) {
					t.Fatal("scrolling did not resume after cancelling the pending move")
				}
				want += delta / 5
			}
			tester.Frame()
			got := ui.Untrack(func() float32 { return state.Y() })
			if got < want-0.5 || got > want+0.5 {
				t.Fatalf("same-frame reversal: got=%v want=%v", got, want)
			}
		})
	}
}
