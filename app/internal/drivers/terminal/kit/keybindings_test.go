package termkit

import (
	"testing"

	appcfg "agent_deck/internal/core/config"
)

func TestParseAndFormatKeyChord(t *testing.T) {
	cases := []struct {
		raw       string
		canonical string
		label     string
		ok        bool
	}{
		{"Shift+Enter", "shift+enter", "Shift+Enter", true},
		{"shift+return", "shift+enter", "Shift+Enter", true},
		{"ALT + SHIFT + D", "alt+shift+d", "Alt+Shift+D", true},
		{"ctrl+shift+k", "ctrl+shift+k", "Ctrl+Shift+K", true},
		{"ctrl++", "ctrl+=", "Ctrl+=", true},
		{"ctrl+plus", "ctrl+=", "Ctrl+=", true},
		{"ctrl+minus", "ctrl+-", "Ctrl+-", true},
		{"ctrl+esc", "ctrl+escape", "Ctrl+Esc", true},
		{"ctrl+backspace", "ctrl+backspace", "Ctrl+Backspace", true},
		{"shift+pgup", "shift+pageup", "Shift+PgUp", true},
		{"", "", "", false},
		{"ctrl+not_a_real_key", "", "", false},
	}
	for _, tc := range cases {
		ch, ok := ParseKeyChord(tc.raw)
		if ok != tc.ok {
			t.Fatalf("ParseKeyChord(%q) ok=%v, want %v", tc.raw, ok, tc.ok)
		}
		if !ok {
			continue
		}
		if got := ch.String(); got != tc.canonical {
			t.Fatalf("ParseKeyChord(%q).String() = %q, want %q", tc.raw, got, tc.canonical)
		}
		if got := FormatKeyChordLabel(tc.raw); got != tc.label {
			t.Fatalf("FormatKeyChordLabel(%q) = %q, want %q", tc.raw, got, tc.label)
		}
	}
}

func TestDecodeAndEncodeSendInputRoundTrip(t *testing.T) {
	cases := []struct {
		raw     string
		want    string
		display string
	}{
		{`\n`, "\n", `\n`},
		{"\n", "\n", `\n`},
		{`\x1b\r`, "\x1b\r", `\x1b\r`},
		{`\u001b[200~hi\u001b[201~`, "\x1b[200~hi\x1b[201~", `\x1b[200~hi\x1b[201~`},
		{`\x17`, "\x17", `\x17`},
		{`hello\tworld\\`, "hello\tworld\\", `hello\tworld\\`},
	}
	for _, tc := range cases {
		got := string(DecodeSendInput(tc.raw))
		if got != tc.want {
			t.Fatalf("DecodeSendInput(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		disp := EncodeSendInputDisplay(got)
		if disp != tc.display {
			t.Fatalf("EncodeSendInputDisplay(%q) = %q, want %q", got, disp, tc.display)
		}
		if re := string(DecodeSendInput(disp)); re != tc.want {
			t.Fatalf("round-trip DecodeSendInput(%q) = %q, want %q", disp, re, tc.want)
		}
	}
}

func TestParseWindowsTerminalKeybindingsModernAndLegacy(t *testing.T) {
	raw := `{
		// JSONC 注释测试
		"actions": [
			{
				"command": {
					"action": "sendInput",
					"input": "\n"
				},
				"id": "User.sendInput.DFCDAF06"
			},
			{
				"command": {
					"action": "sendInput",
					"input": "\u001b\r"
				},
				"keys": "alt+enter"
			},
			{
				"command": "clearBuffer",
				"keys": "ctrl+shift+l"
			},
		],
		"keybindings": [
			{
				"id": "Terminal.CopyToClipboard",
				"keys": "ctrl+c"
			},
			{
				"id": "Terminal.PasteFromClipboard",
				"keys": "ctrl+v"
			},
			{
				"id": "User.sendInput.DFCDAF06",
				"keys": "shift+enter"
			},
			{
				"id": "Terminal.DuplicatePaneAuto",
				"keys": "alt+shift+d"
			},
			{
				"command": "unbound",
				"keys": "ctrl+shift+f"
			}
		]
	}`

	list, err := ParseWindowsTerminalKeybindings(raw)
	if err != nil {
		t.Fatalf("ParseWindowsTerminalKeybindings failed: %v", err)
	}
	byKey := map[string]appcfg.TerminalKeybinding{}
	for _, kb := range list {
		byKey[kb.Keys] = kb
	}
	if _, hasCopy := byKey["ctrl+c"]; hasCopy {
		t.Fatalf("ctrl+c copy binding should be skipped to preserve performable Ctrl+C")
	}
	if _, hasPaste := byKey["ctrl+v"]; hasPaste {
		t.Fatalf("ctrl+v paste binding should be skipped")
	}
	se, ok := byKey["shift+enter"]
	if !ok || se.Action != KeyActionInsertNewline {
		t.Fatalf("shift+enter WT sendInput(\"\\n\") should upgrade to insert_newline: %+v (all=%+v)", se, list)
	}
	if got := string(ResolveInsertNewlineBytes(LaunchSpec{IsWSL: true}, 0)); got != "\x1b\r" {
		t.Fatalf("ResolveInsertNewlineBytes(WSL) want \\x1b\\r, got %q", got)
	}
	ae, ok := byKey["alt+enter"]
	if !ok || ae.Action != KeyActionSendInput || string(DecodeSendInput(ae.Input)) != "\x1b\r" {
		t.Fatalf("alt+enter binding unexpected: %+v", ae)
	}
	sp, ok := byKey["alt+shift+d"]
	if !ok || sp.Action != KeyActionSplitH {
		t.Fatalf("alt+shift+d binding unexpected: %+v", sp)
	}
	cl, ok := byKey["ctrl+shift+l"]
	if !ok || cl.Action != KeyActionClearScreen {
		t.Fatalf("ctrl+shift+l binding unexpected: %+v", cl)
	}
}

func TestMergeTerminalKeybindings(t *testing.T) {
	existing := []appcfg.TerminalKeybinding{
		{ID: "builtin_shift_enter_newline", Keys: "shift+enter", Action: KeyActionSendInput, Input: `\n`},
	}
	incoming := []appcfg.TerminalKeybinding{
		{ID: "wt_1", Keys: "Shift+Enter", Action: KeyActionSendInput, Input: `\x1b\r`, Label: "WT"},
		{ID: "wt_2", Keys: "alt+shift+d", Action: KeyActionSplitH, Label: "WT Split"},
	}
	merged, added, updated := MergeTerminalKeybindings(existing, incoming)
	if added != 1 || updated != 1 || len(merged) != 2 {
		t.Fatalf("merged len=%d added=%d updated=%d, want len=2 added=1 updated=1", len(merged), added, updated)
	}
	if merged[0].ID != "builtin_shift_enter_newline" || merged[0].Input != `\x1b\r` {
		t.Fatalf("existing rule should be updated in place: %+v", merged[0])
	}
	if merged[1].Keys != "alt+shift+d" || merged[1].Action != KeyActionSplitH {
		t.Fatalf("new rule unexpected: %+v", merged[1])
	}
}
