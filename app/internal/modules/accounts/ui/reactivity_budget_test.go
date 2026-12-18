package ui

import (
	"context"
	"math"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAccountsReactivityBudgetZeroRebuildOnUnrelatedBumpUI(t *testing.T) {
	h := newStubAccountsHost(true)
	fx := sampleAccountsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()
	m.RegisterOverlays(h.Overlays())

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 560)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	before := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	after := tt.Stats()
	if delta := after.Made - before.Made; delta != 0 {
		t.Fatalf("Accounts module rebuilt %d nodes on unrelated uikit.BumpUI(), want 0", delta)
	}

	// Verify Accounts main ScrollView keeps scroll offset across unrelated BumpUI()
	if secRect, ok := tt.Find(i18n.T("t_accounts_section_live")); ok {
		tt.Scroll(ui.Point{X: secRect.X + 80, Y: secRect.Y + 80}, 0, 240)
		tt.Frame()
		scrolledRect, _ := tt.Find(i18n.T("t_accounts_section_live"))
		if scrolledRect.Y >= secRect.Y-10 {
			t.Fatalf("expected Accounts main ScrollView to scroll down: before Y=%.1f, after Y=%.1f", secRect.Y, scrolledRect.Y)
		}
		uikit.BumpUI()
		tt.Frame()
		afterBumpRect, _ := tt.Find(i18n.T("t_accounts_section_live"))
		if math.Abs(float64(afterBumpRect.Y-scrolledRect.Y)) > 2 {
			t.Fatalf("Accounts ScrollView snapped after uikit.BumpUI(): scrolled Y=%.1f, afterBump Y=%.1f", scrolledRect.Y, afterBumpRect.Y)
		}
	}

	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads in Accounts: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites in Accounts: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects in Accounts: %v", got)
	}
}

func TestAccountsModalOverlayPlaysEnterAndExitAnimations(t *testing.T) {
	h := newStubAccountsHost(true)
	fx := sampleAccountsFixture(h.envs)
	host.ProvideService[registry.AgentRuntimePort](h, fx)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()
	m.RegisterOverlays(h.Overlays())

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 560)
	tt.Frame()
	for i := 0; i < 40 && tt.Animating(); i++ {
		tt.Advance(50 * time.Millisecond)
	}
	if tt.Animating() {
		t.Fatal("expected idle state to settle before opening modal")
	}

	assertModalMotion := func(name string, openFn, closeFn func()) {
		t.Helper()
		// 1) Opening modal must trigger GPU Enter animation (BackdropMotion + ModalMotion).
		openFn()
		tt.Frame()
		if !tt.Animating() {
			t.Fatalf("%s: expected GPU enter animation (tt.Animating() == true), got false", name)
		}
		for i := 0; i < 60 && tt.Animating(); i++ {
			tt.Advance(50 * time.Millisecond)
		}
		if tt.Animating() {
			t.Fatalf("%s: enter animation did not settle within 3s", name)
		}

		// 2) Closing modal must trigger GPU Exit animation before overlay removal.
		closeFn()
		tt.Frame()
		if !tt.Animating() {
			t.Fatalf("%s: expected GPU exit animation (tt.Animating() == true), got false", name)
		}
		for i := 0; i < 60 && tt.Animating(); i++ {
			tt.Advance(50 * time.Millisecond)
		}
		if tt.Animating() {
			t.Fatalf("%s: exit animation did not settle within 3s", name)
		}
	}

	assertModalMotion("noteModal",
		func() {
			m.noteModal.Open = true
			m.noteModal.AccountLabel = "alice@example.com"
			m.bumpModal()
		},
		func() {
			m.noteModal.Open = false
			m.bumpModal()
		},
	)

	assertModalMotion("switchGuard",
		func() {
			m.switchGuard.Open = true
			m.bumpModal()
		},
		func() {
			m.switchGuard.Open = false
			m.bumpModal()
		},
	)

	assertModalMotion("vaultCrypto",
		func() {
			m.vaultCrypto.Open = true
			m.bumpModal()
		},
		func() {
			m.vaultCrypto.Open = false
			m.bumpModal()
		},
	)

	assertModalMotion("envSync",
		func() {
			m.OpenAccountEnvSyncModal(fx.savedAccounts[0], h.envs[1])
		},
		func() {
			m.envSync.Open = false
			m.bumpModal()
		},
	)

	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads during modal animations: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites during modal animations: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects during modal animations: %v", got)
	}
}
