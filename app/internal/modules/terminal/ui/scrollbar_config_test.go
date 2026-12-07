package ui

import (
	"context"
	"testing"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTerminalAppearanceDrawerScrollbarControls(t *testing.T) {
	i18n.SetActive("zh-Hans")

	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.OpenTerminalAppearanceDrawer(2)
	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1360, 860)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// Click "宽大 14px", "直角贴边 (VS Code)", "无轨道", and "+1px" -> expect 15px, square, hidden track
	if err := tt.Click(i18n.T("t_term_cfg_scrollbar_size_wide")); err != nil {
		t.Fatalf("failed to click wide scrollbar preset: %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.EffectiveScrollbarWidth(); got != 14 {
		t.Fatalf("after wide preset: width=%d, want 14", got)
	}

	if err := tt.Click(i18n.T("t_term_cfg_scrollbar_width_inc")); err != nil {
		t.Fatalf("failed to click +1px scrollbar width button: %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.EffectiveScrollbarWidth(); got != 15 {
		t.Fatalf("after +1px: width=%d, want 15", got)
	}

	if err := tt.Click(i18n.T("t_term_cfg_scrollbar_style_square")); err != nil {
		t.Fatalf("failed to click square scrollbar style: %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.NormalizedScrollbarStyle(); got != "square" {
		t.Fatalf("after square style: style=%q, want square", got)
	}

	if err := tt.Click(i18n.T("t_term_cfg_scrollbar_track_hidden")); err != nil {
		t.Fatalf("failed to click hidden track: %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.NormalizedScrollbarTrack(); got != "hidden" {
		t.Fatalf("after hidden track: track=%q, want hidden", got)
	}

	if err := tt.Click(i18n.T("t_term_cfg_scrollbar_mode_hover")); err != nil {
		t.Fatalf("failed to click hover visibility mode: %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.NormalizedScrollbarMode(); got != "hover" {
		t.Fatalf("after hover mode: mode=%q, want hover", got)
	}
}
