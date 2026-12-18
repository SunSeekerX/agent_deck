package ui

import (
	"testing"

	"agent_deck/internal/core/uikit"
	"github.com/egoist/mygo/ui"
)

func TestSSHPrivacyPickerValueSurvivesRefresh(t *testing.T) {
	ui.TakeTurn(t)
	m := New()
	field := "old"
	var hidden bool
	tt := ui.NewTester(func() {
		m.renderSSHLTRInputDynamicPassword(uikit.PaletteFor(true), "picker", &field, "", "Key path", func() bool {
			m.modalRev.Track()
			hidden = field != ""
			return hidden
		})
	}, 680, 160)
	defer tt.Close()
	tt.Frame()
	field = "picked"
	m.modalRev.Bump()
	tt.Frame()
	if field != "picked" || !hidden {
		t.Fatal("refresh replayed the previous path")
	}
	if err := tt.Focus("Key path"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnd)
	tt.Type("-edited")
	tt.Frame()
	if field != "picked-edited" || !hidden {
		t.Fatalf("typing after a picker update did not reach the form: %q", field)
	}
}
