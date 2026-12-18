package uikit

import (
	"testing"

	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestRenderStyledInputDynamicPasswordReactsToLiveTyping(t *testing.T) {
	val := ""
	lastPassword := false
	var inp *ui.TextInputElement

	p := PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			inp = RenderStyledInputDynamicPassword(p, "priv-live-url", &val, "https://...", "Endpoint", func() bool {
				lastPassword = privacy.IsPrivateEndpoint(val)
				return lastPassword
			})
		})
	}, 640, 240)
	t.Cleanup(tt.Close)
	tt.Frame()

	if lastPassword {
		t.Fatalf("expected empty input to start unmasked (password=false)")
	}
	if inp == nil {
		t.Fatalf("expected input element created")
	}

	inp.Focus()
	tt.Frame()
	tt.Type("https://relay.itssx.com/v1")
	tt.Frame()

	if val != "https://relay.itssx.com/v1" {
		t.Fatalf("expected mirrored val updated, got %q", val)
	}
	if !lastPassword {
		t.Fatalf("#6 expected RenderStyledInputDynamicPassword to immediately flip password=true when typing a private endpoint without external rev bump")
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads, got %v", got)
	}
}
