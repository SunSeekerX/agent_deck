package ui

import (
	"math"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestQuickstartReactivityBudgetAndScrollStability(t *testing.T) {
	h := newMockQuickstartHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 760)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	// 1. Step 1: unrelated global BumpUI() must produce Made == 0
	beforeStep1 := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterStep1 := tt.Stats()
	if delta := afterStep1.Made - beforeStep1.Made; delta != 0 {
		t.Fatalf("Quickstart Step 1 rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}

	// 2. Step 1 ScrollView stability across local toggle update and unrelated BumpUI()
	if cardRect, ok := tt.Find(i18n.T("t_quickstart_tgt_claude_title")); ok {
		tt.Scroll(ui.Point{X: cardRect.X + 40, Y: cardRect.Y + 40}, 0, 240)
		tt.Frame()
		scrolledRect, _ := tt.Find(i18n.T("t_quickstart_tgt_claude_title"))
		if scrolledRect.Y >= cardRect.Y-10 {
			t.Fatalf("expected Quickstart Step 1 ScrollView to scroll down: before Y=%.1f, after Y=%.1f", cardRect.Y, scrolledRect.Y)
		}
		m.state.SyncVSCodePlugin = !m.state.SyncVSCodePlugin
		m.bumpStep()
		tt.Frame()
		afterToggle, _ := tt.Find(i18n.T("t_quickstart_tgt_claude_title"))
		if math.Abs(float64(afterToggle.Y-scrolledRect.Y)) > 4 {
			t.Fatalf("Quickstart Step 1 ScrollView snapped after local toggle: scrolled Y=%.1f, after Y=%.1f", scrolledRect.Y, afterToggle.Y)
		}
	}

	// 3. Step 4 (relay split + form): unrelated global BumpUI() must produce Made == 0
	m.state.Step = 4
	m.bumpStep()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	beforeStep4 := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterStep4 := tt.Stats()
	if delta := afterStep4.Made - beforeStep4.Made; delta != 0 {
		t.Fatalf("Quickstart Step 4 rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}

	// 4. Step 4 Relay Directory header forwards wheel events cleanly (zero dead-zone!)
	//    and rapid wheel scrolling stays responsive without untracked reads.
	if hdrRect, ok := tt.Find(i18n.T("t_quickstart_relaydir_title")); ok {
		firstRelayName := ""
		if entries := m.quickstartFilteredRelays(); len(entries) > 0 {
			firstRelayName = entries[0].Name
		}
		if firstRelayName != "" {
			if beforeCard, found := tt.Find(firstRelayName); found {
				tt.Scroll(hdrRect.Center(), 0, 180)
				tt.Advance(120 * time.Millisecond)
				tt.Frame()
				if afterCard, foundAfter := tt.Find(firstRelayName); foundAfter && afterCard.Y >= beforeCard.Y-20 {
					t.Fatalf("expected wheel over Quickstart Step 4 header to scroll relay list: before Y=%.1f, after Y=%.1f", beforeCard.Y, afterCard.Y)
				}
			}
		}
	}

	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in Quickstart: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites in Quickstart: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects in Quickstart: %v", got)
	}
}
