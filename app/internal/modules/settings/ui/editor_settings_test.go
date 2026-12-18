package ui

import (
	"context"
	"slices"
	"testing"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSettingsEditorSectionRenderAndInteractions(t *testing.T) {
	h := newStubHost(t, true)
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("settings init: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.ctrl
	ctrl.JumpSection("editor")

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(pal)
		})
	}, 1180, 780)
	defer tt.Close()

	tt.Frame()
	tt.Frame()
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("settings editor section had %d untracked signal reads: %v", len(u), u)
	}
	if !tt.HasText(i18n.T("t_set_ed_tab_size")) || !tt.HasText(i18n.T("t_set_ed_rulers")) {
		t.Fatal("expected editor settings section to render Tab Size and Column Rulers controls")
	}

	// Customize TabSize and Rulers via controller helpers and verify persistence + customization count.
	ctrl.editorTabSizeInput = "2"
	ctrl.commitEditorTabSizeInput()
	ctrl.editorRulersInput = "80, 100, 120"
	ctrl.commitEditorRulersInput()
	tt.Frame()

	cfg := h.Config()
	if cfg.Editor.EffectiveTabSize() != 2 {
		t.Fatalf("expected global tab size 2, got %d", cfg.Editor.EffectiveTabSize())
	}
	if !slices.Equal(cfg.Editor.Rulers, []int{80, 100, 120}) {
		t.Fatalf("expected global rulers [80 100 120], got %v", cfg.Editor.Rulers)
	}
	if ctrl.editorRulersErr != "" {
		t.Fatalf("unexpected rulers error: %q", ctrl.editorRulersErr)
	}
	if got := cfg.EditorCustomizedCount(); got != 2 {
		t.Fatalf("expected 2 customized editor settings, got %d", got)
	}

	// Invalid ruler input must report inline error without overwriting valid rulers.
	ctrl.editorRulersInput = "5, bad"
	ctrl.commitEditorRulersInput()
	tt.Frame()
	if ctrl.editorRulersErr == "" {
		t.Fatal("expected inline error for invalid rulers input")
	}
	if !slices.Equal(h.Config().Editor.Rulers, []int{80, 100, 120}) {
		t.Fatalf("invalid rulers overwrote existing config: %v", h.Config().Editor.Rulers)
	}

	// Reset defaults restores all editor preferences cleanly.
	ctrl.resetAllEditorDefaults()
	tt.Frame()
	if got := h.Config().EditorCustomizedCount(); got != 0 {
		t.Fatalf("expected 0 customized items after reset, got %d", got)
	}
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("untracked signal reads after editor setting mutations: %v", u)
	}

	// Verify search hits the new editor section on tabsize / rulers queries.
	for _, q := range []string{"tabsize", "rulers", "format"} {
		h.query = q
		uikit.BumpQuery()
		tt.Frame()
		if !tt.HasText(i18n.T("t_set_ed_card_indent_rulers")) {
			t.Fatalf("settings search query %q did not surface editor section", q)
		}
	}
}
