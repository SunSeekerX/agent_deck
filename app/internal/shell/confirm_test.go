package shell

import (
	"testing"

	"agent_deck/internal/core/host"
)

func TestConfirmationCompletesExactlyOnce(t *testing.T) {
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true})
	defer a.Shutdown()
	confirmed, cancelled := 0, 0
	spec := host.ConfirmSpec{OnConfirm: func() { confirmed++ }, OnCancel: func() { cancelled++ }}
	a.Confirm(spec)
	if !a.Overlays().HandleEscape() || cancelled != 1 { t.Fatal("escape did not release confirmation") }
	a.finishConfirmation(false)
	if cancelled != 1 { t.Fatal("cancel invoked twice") }
	a.Confirm(spec)
	a.Confirm(spec)
	if cancelled != 2 { t.Fatal("replaced confirmation was not cancelled") }
	a.finishConfirmation(true)
	if confirmed != 1 || cancelled != 2 { t.Fatal("accept/cancel callbacks overlap") }
	a.Confirm(spec)
	if err := a.Shutdown(); err != nil { t.Fatal(err) }
	if cancelled != 3 { t.Fatal("shutdown did not cancel pending confirmation") }
}
