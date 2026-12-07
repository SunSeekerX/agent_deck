package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTerminalShaderEffectsCompileAndRender(t *testing.T) {
	if fx := TerminalShaderEffect("none"); fx != nil {
		t.Fatalf("expected nil effect for preset none, got %v", fx)
	}
	if fx := TerminalShaderEffect(""); fx != nil {
		t.Fatalf("expected nil effect for empty preset, got %v", fx)
	}
	if fx := TerminalShaderEffect("unknown"); fx != nil {
		t.Fatalf("expected nil effect for unknown preset, got %v", fx)
	}

	for _, preset := range []string{"retro_crt", "soft_glow"} {
		fx := TerminalShaderEffect(preset)
		if fx == nil {
			t.Fatalf("expected compiled ui.Effect for preset %q, got nil", preset)
		}
		tt := ui.NewTester(func() {
			ui.Box().Style(s.Width(120), s.Height(60), s.Background(s.RGB(20, 24, 32))).Effect(fx).Children(func() {
				ui.Text("hello terminal").Style(s.TextColor(s.RGB(220, 230, 240)))
			})
		}, 160, 100)
		img := tt.Image()
		if img == nil || img.Bounds().Dx() != 160 || img.Bounds().Dy() != 100 {
			t.Fatalf("unexpected rendered image for shader preset %q", preset)
		}
	}
}
