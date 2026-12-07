package ui

import (
	"context"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSessionsReactivityBudgetZeroRebuildOnUnrelatedBumpUI(t *testing.T) {
	h := newStubSessionsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()
	m.LoadDemoData()

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 800)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	before := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	after := tt.Stats()
	if delta := after.Made - before.Made; delta != 0 {
		t.Fatalf("Sessions module rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in Sessions: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites in Sessions: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects in Sessions: %v", got)
	}
}
