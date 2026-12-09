package vt

import (
	"strings"
	"testing"
)

func TestPromptAnchorsSurviveWrappedCommandReflow(t *testing.T) {
	loadLib(t)
	term, err := NewTerminal(20, 4, Effects{})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Free()
	term.SetScrollback(1 << 20)
	for range 2 {
		term.Write([]byte("\x1b]133;A\a$ \x1b]133;B\along command that wraps\r\n\x1b]133;C\a" + strings.Repeat("output\r\n", 20) + "\x1b]133;D;0\a"))
	}
	term.Resize(40, 4, 8, 16)
	if !term.JumpPrompt(-1) || term.Scrollbar().Offset != 21 {
		t.Fatalf("newest prompt after reflow: %+v", term.Scrollbar())
	}
	if !term.JumpPrompt(-1) || term.Scrollbar().Offset != 0 {
		t.Fatalf("oldest prompt after reflow: %+v", term.Scrollbar())
	}
}
