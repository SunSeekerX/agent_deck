package termtheme

import (
	"testing"

	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"github.com/egoist/mygo/ui"
)

func TestMatchCustomKeybinding(t *testing.T) {
	rules := []appcfg.TerminalKeybinding{
		{ID: "se", Keys: "shift+enter", Action: termkit.KeyActionSendInput, Input: `\n`},
		{ID: "off", Keys: "alt+enter", Action: termkit.KeyActionSendInput, Input: `\x1b\r`, Disabled: true},
		{ID: "split", Keys: "alt+shift+d", Action: termkit.KeyActionSplitH},
	}

	if kb, ok := MatchCustomKeybinding(ui.Shift, ui.KeyEnter, rules); !ok || kb.ID != "se" {
		t.Fatalf("expected shift+enter to match se, got ok=%v kb=%+v", ok, kb)
	}
	if _, ok := MatchCustomKeybinding(0, ui.KeyEnter, rules); ok {
		t.Fatalf("plain Enter must not match shift+enter")
	}
	if _, ok := MatchCustomKeybinding(ui.Ctrl|ui.Shift, ui.KeyEnter, rules); ok {
		t.Fatalf("ctrl+shift+enter must not match shift+enter")
	}
	if _, ok := MatchCustomKeybinding(ui.Alt, ui.KeyEnter, rules); ok {
		t.Fatalf("disabled rule alt+enter must not match")
	}
	if kb, ok := MatchCustomKeybinding(ui.Alt|ui.Shift, ui.KeyD, rules); !ok || kb.ID != "split" {
		t.Fatalf("expected alt+shift+d to match split, got ok=%v kb=%+v", ok, kb)
	}
	if chord, ok := FormatUIKeyChord(ui.Ctrl|ui.Shift, ui.KeyBackspace); !ok || chord != "ctrl+shift+backspace" {
		t.Fatalf("FormatUIKeyChord unexpected: chord=%q ok=%v", chord, ok)
	}
}
