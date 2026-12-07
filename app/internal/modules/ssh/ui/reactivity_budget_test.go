package ui

import (
	"context"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSSHReactivityBudgetZeroRebuildOnUnrelatedGlobalBumpAndNoSidebarSnippets(t *testing.T) {
	prevLang := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prevLang) })

	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.RegisterOverlays(h.Overlays())

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1280, 800)
	tt.Frame()

	// Verify the sidebar quick-snippets card was cleanly removed.
	for _, txt := range tt.Texts() {
		if txt == i18n.T("t_ssh_snippets_title") || txt == i18n.T("t_ssh_snippets_title_broadcast") {
			t.Fatalf("expected SSH sidebar quick-snippets card removed, still found text %q", txt)
		}
	}

	// Verify zero nodes rebuilt on unrelated global BumpUI across all 4 left panel tabs.
	for leftTab := 0; leftTab <= 3; leftTab++ {
		m.sshWS.leftPanelTab = leftTab
		m.bumpTree()
		tt.Frame()

		before := tt.Stats()
		uikit.BumpUI()
		tt.Frame()
		after := tt.Stats()
		if delta := after.Made - before.Made; delta != 0 {
			t.Fatalf("leftTab=%d: expected 0 nodes made on unrelated global BumpUI, got delta=%d (before=%+v after=%+v)", leftTab, delta, before, after)
		}
	}

	// Verify bottom Inspect drawer also stays at 0 nodes made on unrelated BumpUI.
	m.sshWS.leftPanelTab = 0
	m.openSSHInspectDrawer("ssh-gpu-01", 0)
	m.bumpTree()
	m.bumpTerm()
	tt.Frame()

	beforeInspect := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterInspect := tt.Stats()
	if delta := afterInspect.Made - beforeInspect.Made; delta != 0 {
		t.Fatalf("inspect drawer: expected 0 nodes made on unrelated global BumpUI, got delta=%d", delta)
	}
	m.sshWS.inspectDrawer.Open = false
	m.bumpTerm()
	tt.Frame()

	// Verify Settings modal keeps ScrollView stable and makes 0 nodes on unrelated BumpUI.
	m.sshWS.settingsModalOpen = true
	m.bumpModal()
	tt.Frame()

	beforeModal := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	afterModal := tt.Stats()
	if delta := afterModal.Made - beforeModal.Made; delta != 0 {
		t.Fatalf("settings modal: expected 0 nodes made on unrelated global BumpUI, got delta=%d", delta)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero untracked reads in SSH reactivity budget test, got %v", u)
	}
}

func TestSSHOverlaysPlayEnterAndExitGPUAnimations(t *testing.T) {
	prevLang := i18n.Active()
	i18n.SetActive("zh-Hans")
	t.Cleanup(func() { i18n.SetActive(prevLang) })

	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	m.RegisterOverlays(h.Overlays())

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1280, 800)
	tt.Frame()
	for i := 0; i < 40 && tt.Animating(); i++ {
		tt.Advance(50 * time.Millisecond)
	}
	if tt.Animating() {
		t.Fatal("expected idle SSH workspace to settle before opening overlays")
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

	assertOverlayMotion("HostModal",
		func() { m.sshWS.hostModal.Open = true; m.bumpModal() },
		func() { m.sshWS.hostModal.Open = false; m.bumpModal() })

	assertOverlayMotion("SettingsModal",
		func() { m.sshWS.settingsModalOpen = true; m.bumpModal() },
		func() { m.sshWS.settingsModalOpen = false; m.bumpModal() })

	assertOverlayMotion("KeyVaultModal",
		func() { m.sshWS.keyVaultModal.Open = true; m.bumpModal() },
		func() { m.sshWS.keyVaultModal.Open = false; m.bumpModal() })

	assertOverlayMotion("CredPromptModal",
		func() { m.sshWS.credPromptModal.Open = true; m.sshWS.credPromptModal.Seq++; m.bumpModal() },
		func() { m.sshWS.credPromptModal.Open = false; m.bumpModal() })

	assertOverlayMotion("AICopilotModal",
		func() { m.sshWS.aiCopilotModal.Open = true; m.bumpModal() },
		func() { m.sshWS.aiCopilotModal.Open = false; m.bumpModal() })

	assertOverlayMotion("ImportModal",
		func() { m.sshWS.importModal.Open = true; m.bumpModal() },
		func() { m.sshWS.importModal.Open = false; m.bumpModal() })

	assertOverlayMotion("MacroModal",
		func() { m.sshWS.macroModal.Open = true; m.bumpModal() },
		func() { m.sshWS.macroModal.Open = false; m.bumpModal() })

	assertOverlayMotion("MoveTargetModal",
		func() { m.sshWS.moveTargetModal.Open = true; m.bumpModal() },
		func() { m.sshWS.moveTargetModal.Open = false; m.bumpModal() })

	assertOverlayMotion("SFTPBookmarkModal",
		func() { m.sshWS.sftpBookmarkModal.Open = true; m.bumpModal() },
		func() { m.sshWS.sftpBookmarkModal.Open = false; m.bumpModal() })
}
