package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTerminalReactivityBudgetZeroRebuildOnUnrelatedGlobalBump(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1280, 800)
	tt.Frame()

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads on initial terminal render, got %v", u)
	}

	// Unrelated global BumpUI must NOT rebuild any retained terminal nodes.
	before := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	after := tt.Stats()
	if delta := after.Made - before.Made; delta != 0 {
		t.Fatalf("expected 0 nodes made on unrelated global BumpUI in terminal workspace, got delta=%d (before=%+v after=%+v)", delta, before, after)
	}

	// Open Appearance drawer on Interaction tab (ScrollView stability + budget check).
	mod.ws.Appearance.Open = true
	mod.ws.Appearance.Tab = 2
	mod.bumpAppear()
	tt.Frame()

	beforeDrawer := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterDrawer := tt.Stats()
	if delta := afterDrawer.Made - beforeDrawer.Made; delta != 0 {
		t.Fatalf("expected 0 nodes made on unrelated global BumpUI with Appearance drawer open, got delta=%d", delta)
	}

	// Toggling an interaction switch must update reactively without rebuilding the ScrollView or cards.
	beforeToggle := tt.Stats()
	mod.updateCfg(func(ac *appcfg.Config) { ac.Terminal.ReuseWTWindow = !ac.Terminal.ReuseWTWindow })
	mod.bumpAppear()
	tt.Frame()
	afterToggle := tt.Stats()
	if delta := afterToggle.Made - beforeToggle.Made; delta != 0 {
		t.Fatalf("expected 0 nodes made when toggling interaction option inside Appearance drawer (preserving ScrollView), got delta=%d", delta)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads after terminal reactivity checks, got %v", u)
	}
}

func TestTerminalOverlaysPlayEnterAndExitGPUAnimations(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1280, 800)
	tt.Frame()
	for i := 0; i < 40 && tt.Animating(); i++ {
		tt.Advance(50 * time.Millisecond)
	}
	if tt.Animating() {
		t.Fatal("expected idle terminal workspace to settle before opening overlays")
	}

	assertOverlayMotion := func(name string, openFn, closeFn func()) {
		t.Helper()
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

	assertOverlayMotion("AppearanceDrawer",
		func() {
			mod.ws.Appearance.Open = true
			mod.bumpAppear()
		},
		func() {
			mod.ws.Appearance.Open = false
			mod.bumpAppear()
		})

	assertOverlayMotion("TaskModal",
		func() {
			mod.ws.TaskModal.Open = true
			mod.bumpModal()
		},
		func() {
			mod.ws.TaskModal.Open = false
			mod.bumpModal()
		})

	assertOverlayMotion("ProjectModal",
		func() {
			mod.ws.ProjectModal.Open = true
			mod.bumpModal()
		},
		func() {
			mod.ws.ProjectModal.Open = false
			mod.bumpModal()
		})

	assertOverlayMotion("PasteConfirmModal",
		func() {
			mod.ws.PasteConfirm.Open = true
			mod.ws.PasteConfirm.FullText = "echo hi\necho world"
			mod.ws.PasteConfirm.Preview = "echo hi\necho world"
			mod.ws.PasteConfirm.LineCount = 2
			mod.ws.PasteConfirm.RuneCount = 18
			mod.bumpModal()
		},
		func() {
			mod.closePasteConfirmModal()
		})
}

func TestTerminalSidebarRenamePreservesInputAcrossStatusRefresh(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, true)
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	if len(mod.ws.Sessions) == 0 {
		t.Fatal("expected at least one demo terminal session")
	}
	sess := mod.ws.Sessions[0]

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1280, 800)
	tt.Frame()

	// Enter sidebar rename mode for sess (with existing title draft).
	mod.ws.RenamingSessionID = sess.ID
	mod.ws.RenameDraft = sess.displayTitle()
	mod.bumpSidebar()
	tt.Frame()

	// Initial selection selects the old title so first typing replaces it with "alpha".
	tt.Type("alpha")
	tt.Frame()
	if mod.ws.RenameDraft != "alpha" {
		t.Fatalf("expected RenameDraft == %q after first input, got %q", "alpha", mod.ws.RenameDraft)
	}

	// Simulate background PTY status refresh (activity + alert + sidebarRev bump).
	sess.Activity = "working"
	sess.AttentionReason = "Needs approval"
	mod.bumpSidebar()
	tt.Frame()

	// Continue typing "beta": rename input must NOT have been rebuilt or re-selected.
	tt.Type("beta")
	tt.Frame()
	if mod.ws.RenameDraft != "alphabeta" {
		t.Fatalf("expected RenameDraft == %q after status refresh + typing, got %q", "alphabeta", mod.ws.RenameDraft)
	}

	// Even if a structural rebuild happens mid-rename (e.g., GridMode toggle), do NOT re-select all.
	mod.ws.GridMode = !mod.ws.GridMode
	mod.bumpSidebar()
	tt.Frame()
	tt.Type("!")
	tt.Frame()
	if !strings.Contains(mod.ws.RenameDraft, "alphabeta") {
		t.Fatalf("expected existing draft preserved across structural rebuild, got %q", mod.ws.RenameDraft)
	}
}
