package termkit

import (
	"reflect"
	"testing"

	appcfg "agent_deck/internal/core/config"
)

func TestSupportedTerminalKeyActionsAllValidAndUnique(t *testing.T) {
	expectedAll := []string{
		// 原有 11 个
		KeyActionInsertNewline,
		KeyActionSendInput,
		KeyActionSplitH,
		KeyActionSplitV,
		KeyActionClosePane,
		KeyActionNewTab,
		KeyActionClearScreen,
		KeyActionSearch,
		KeyActionCopyAll,
		KeyActionToggleGrid,
		KeyActionToggleServiceDrawer,
		// 分屏与焦点 18 个
		KeyActionSplitUp,
		KeyActionSplitDown,
		KeyActionSplitLeft,
		KeyActionSplitRight,
		KeyActionFocusLeft,
		KeyActionFocusRight,
		KeyActionFocusUp,
		KeyActionFocusDown,
		KeyActionFocusPrev,
		KeyActionSwapPaneNext,
		KeyActionMovePaneNewTab,
		KeyActionToggleSplitOrientation,
		KeyActionResizeLeft,
		KeyActionResizeRight,
		KeyActionResizeUp,
		KeyActionResizeDown,
		KeyActionToggleZoom,
		KeyActionCloseOtherPanes,
		// 控制与会话 10 个
		KeyActionToggleReadOnly,
		KeyActionToggleBroadcast,
		KeyActionRestartConnection,
		KeyActionDuplicateTab,
		KeyActionCloseOtherTabs,
		KeyActionRestoreLastClosed,
		KeyActionExportBuffer,
		KeyActionClearScrollback,
		KeyActionOpenCWD,
		KeyActionCopyLastOutput,
		// 窗口与特效与调试 8 个
		KeyActionToggleShader,
		KeyActionOpacityUp,
		KeyActionOpacityDown,
		KeyActionToggleQuake,
		KeyActionTearOutTab,
		KeyActionToggleAlwaysOnTop,
		KeyActionToggleFullscreen,
		KeyActionDebugTap,
		KeyActionSearchCommandHistory,
		// 组合与解绑 2 个
		KeyActionMultipleActions,
		KeyActionUnbound,
	}

	if len(SupportedTerminalKeyActions) != len(expectedAll) {
		t.Fatalf("SupportedTerminalKeyActions len=%d, want %d", len(SupportedTerminalKeyActions), len(expectedAll))
	}
	seen := map[string]bool{}
	for _, act := range SupportedTerminalKeyActions {
		if seen[act] {
			t.Fatalf("duplicate action in SupportedTerminalKeyActions: %q", act)
		}
		seen[act] = true
		if !IsValidTerminalKeyAction(act) {
			t.Fatalf("IsValidTerminalKeyAction(%q) = false, want true", act)
		}
	}
	for _, want := range expectedAll {
		if !seen[want] {
			t.Fatalf("missing action %q in SupportedTerminalKeyActions", want)
		}
	}
	if IsValidTerminalKeyAction("nonexistent_action") {
		t.Fatal("IsValidTerminalKeyAction should reject unknown action")
	}
}

func TestParseWindowsTerminalKeybindingsExtendedActionsAndMacros(t *testing.T) {
	raw := `{
		"actions": [
			{ "command": { "action": "splitPane", "split": "up" }, "keys": "ctrl+alt+1" },
			{ "command": { "action": "splitPane", "split": "down" }, "keys": "ctrl+alt+2" },
			{ "command": { "action": "splitPane", "split": "left" }, "keys": "ctrl+alt+3" },
			{ "command": { "action": "splitPane", "split": "right" }, "keys": "ctrl+alt+4" },
			{ "command": { "action": "moveFocus", "direction": "left" }, "keys": "alt+left" },
			{ "command": { "action": "moveFocus", "direction": "right" }, "keys": "alt+right" },
			{ "command": { "action": "moveFocus", "direction": "up" }, "keys": "alt+up" },
			{ "command": { "action": "moveFocus", "direction": "down" }, "keys": "alt+down" },
			{ "command": { "action": "moveFocus", "direction": "previous" }, "keys": "ctrl+alt+left" },
			{ "command": "swapPane", "keys": "ctrl+alt+s" },
			{ "command": "movePane", "keys": "ctrl+alt+m" },
			{ "command": "toggleSplitOrientation", "keys": "ctrl+alt+o" },
			{ "command": { "action": "resizePane", "direction": "left" }, "keys": "alt+shift+left" },
			{ "command": { "action": "resizePane", "direction": "right" }, "keys": "alt+shift+right" },
			{ "command": { "action": "resizePane", "direction": "up" }, "keys": "alt+shift+up" },
			{ "command": { "action": "resizePane", "direction": "down" }, "keys": "alt+shift+down" },
			{ "command": "togglePaneZoom", "keys": "ctrl+shift+z" },
			{ "command": "closeOtherPanes", "keys": "ctrl+alt+w" },
			{ "command": "toggleReadOnlyMode", "keys": "ctrl+shift+r" },
			{ "command": "toggleBroadcastInput", "keys": "alt+shift+b" },
			{ "command": "restartConnection", "keys": "ctrl+alt+r" },
			{ "command": "duplicateTab", "keys": "ctrl+shift+d" },
			{ "command": "closeOtherTabs", "keys": "ctrl+alt+t" },
			{ "command": "restoreLastClosed", "keys": "ctrl+shift+t" },
			{ "command": "exportBuffer", "keys": "ctrl+shift+e" },
			{ "command": { "action": "clearBuffer", "clear": "scrollback" }, "keys": "ctrl+alt+k" },
			{ "command": "openCWD", "keys": "ctrl+alt+e" },
			{ "command": "toggleShaderEffects", "keys": "ctrl+alt+g" },
			{ "command": { "action": "adjustOpacity", "opacity": 5, "relative": true }, "keys": "ctrl+alt+plus" },
			{ "command": { "action": "adjustOpacity", "opacity": -5, "relative": true }, "keys": "ctrl+alt+minus" },
			{ "command": "toggleAlwaysOnTop", "keys": "alt+shift+t" },
			{ "command": "toggleFullscreen", "keys": "f11" },
			{ "command": "quakeMode", "keys": "win+grave" },
			{ "command": "tearOutTab", "keys": "ctrl+alt+n" },
			{ "command": "debugTap", "keys": "ctrl+alt+f12" },
			{
				"id": "User.clearAndSplit",
				"command": {
					"action": "multipleActions",
					"actions": [
						"clearBuffer",
						{ "action": "splitPane", "split": "right" },
						"togglePaneZoom"
					]
				}
			}
		],
		"keybindings": [
			{ "id": "User.clearAndSplit", "keys": "ctrl+shift+m" },
			{ "id": null, "keys": "ctrl+shift+w" },
			{ "command": "unbound", "keys": "ctrl+shift+f" },
			{ "command": null, "keys": "ctrl+shift+p" },
			{ "id": "Terminal.ToggleBroadcastInput", "keys": "ctrl+alt+b" }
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

	wantActions := map[string]string{
		"ctrl+alt+1":      KeyActionSplitUp,
		"ctrl+alt+2":      KeyActionSplitDown,
		"ctrl+alt+3":      KeyActionSplitLeft,
		"ctrl+alt+4":      KeyActionSplitRight,
		"alt+left":        KeyActionFocusLeft,
		"alt+right":       KeyActionFocusRight,
		"alt+up":          KeyActionFocusUp,
		"alt+down":        KeyActionFocusDown,
		"ctrl+alt+left":   KeyActionFocusPrev,
		"ctrl+alt+s":      KeyActionSwapPaneNext,
		"ctrl+alt+m":      KeyActionMovePaneNewTab,
		"ctrl+alt+o":      KeyActionToggleSplitOrientation,
		"alt+shift+left":  KeyActionResizeLeft,
		"alt+shift+right": KeyActionResizeRight,
		"alt+shift+up":    KeyActionResizeUp,
		"alt+shift+down":  KeyActionResizeDown,
		"ctrl+shift+z":    KeyActionToggleZoom,
		"ctrl+alt+w":      KeyActionCloseOtherPanes,
		"ctrl+shift+r":    KeyActionToggleReadOnly,
		"alt+shift+b":     KeyActionToggleBroadcast,
		"ctrl+alt+r":      KeyActionRestartConnection,
		"ctrl+shift+d":    KeyActionDuplicateTab,
		"ctrl+alt+t":      KeyActionCloseOtherTabs,
		"ctrl+shift+t":    KeyActionRestoreLastClosed,
		"ctrl+shift+e":    KeyActionExportBuffer,
		"ctrl+alt+k":      KeyActionClearScrollback,
		"ctrl+alt+e":      KeyActionOpenCWD,
		"ctrl+alt+g":      KeyActionToggleShader,
		"ctrl+alt+=":      KeyActionOpacityUp,
		"ctrl+alt+-":      KeyActionOpacityDown,
		"alt+shift+t":     KeyActionToggleAlwaysOnTop,
		"f11":             KeyActionToggleFullscreen,
		"super+`":         KeyActionToggleQuake,
		"ctrl+alt+n":      KeyActionTearOutTab,
		"ctrl+alt+f12":    KeyActionDebugTap,
		"ctrl+shift+m":    KeyActionMultipleActions,
		"ctrl+shift+w":    KeyActionUnbound,
		"ctrl+shift+f":    KeyActionUnbound,
		"ctrl+shift+p":    KeyActionUnbound,
		"ctrl+alt+b":      KeyActionToggleBroadcast,
	}

	for key, wantAct := range wantActions {
		kb, ok := byKey[key]
		if !ok {
			t.Errorf("missing keybinding for %q (want %q)", key, wantAct)
			continue
		}
		if kb.Action != wantAct {
			t.Errorf("keybinding[%q].Action = %q, want %q", key, kb.Action, wantAct)
		}
	}

	macro := byKey["ctrl+shift+m"]
	wantSub := []string{KeyActionClearScreen, KeyActionSplitRight, KeyActionToggleZoom}
	if !reflect.DeepEqual(macro.Actions, wantSub) {
		t.Fatalf("multipleActions sub-actions = %#v, want %#v", macro.Actions, wantSub)
	}
}

func TestFindKeybindingConflictAndIsKeyUnbound(t *testing.T) {
	bindings := []appcfg.TerminalKeybinding{
		{ID: "kb_1", Keys: "Shift+Enter", Action: KeyActionInsertNewline},
		{ID: "kb_2", Keys: "ctrl+shift+w", Action: KeyActionUnbound},
		{ID: "kb_3", Keys: "ctrl+shift+k", Action: KeyActionClearScreen, Disabled: true},
		{ID: "kb_4", Keys: "ctrl+shift+f", Action: KeyActionUnbound},
		{ID: "kb_5", Keys: "ctrl+shift+f", Action: KeyActionSearch}, // 后续条目重新绑定，覆盖 unbound
		{ID: "kb_6", Keys: "ctrl+shift+d", Action: KeyActionDuplicateTab},
		{ID: "kb_7", Keys: "ctrl+shift+d", Action: KeyActionUnbound}, // 后续条目解绑，覆盖原绑定
		{ID: "kb_8", Keys: "ctrl+shift+q", Action: KeyActionUnbound, Disabled: true},
	}

	// 1. 冲突检测：忽略大小写/别名，支持排除自身 ID，忽略禁用规则
	conflict, ok := FindKeybindingConflict(bindings, "shift+return", "")
	if !ok || conflict.ID != "kb_1" {
		t.Fatalf("expected conflict with kb_1, got ok=%v conflict=%+v", ok, conflict)
	}
	if _, selfConflict := FindKeybindingConflict(bindings, "shift+enter", "kb_1"); selfConflict {
		t.Fatal("editing rule should not conflict with itself when excludeID matches")
	}
	if _, disabledConflict := FindKeybindingConflict(bindings, "ctrl+shift+k", ""); disabledConflict {
		t.Fatal("disabled binding should not report conflict")
	}
	if _, invalidConflict := FindKeybindingConflict(bindings, "not_a_key", ""); invalidConflict {
		t.Fatal("invalid key chord should not report conflict")
	}

	// 2. IsKeyUnbound 查询
	chW, _ := ParseKeyChord("ctrl+shift+w")
	if !IsKeyUnbound(bindings, chW) {
		t.Fatal("expected ctrl+shift+w to be unbound")
	}
	chF, _ := ParseKeyChord("ctrl+shift+f")
	if IsKeyUnbound(bindings, chF) {
		t.Fatal("expected rebound ctrl+shift+f to NOT be unbound")
	}
	chD, _ := ParseKeyChord("ctrl+shift+d")
	if !IsKeyUnbound(bindings, chD) {
		t.Fatal("expected subsequently unbound ctrl+shift+d to be unbound")
	}
	chQ, _ := ParseKeyChord("ctrl+shift+q")
	if IsKeyUnbound(bindings, chQ) {
		t.Fatal("expected disabled unbound rule ctrl+shift+q to NOT be unbound")
	}
	chSE, _ := ParseKeyChord("shift+enter")
	if IsKeyUnbound(bindings, chSE) {
		t.Fatal("expected normal binding shift+enter to NOT be unbound")
	}

	// 3. MergeTerminalKeybindings 兼容 multiple_actions 与 unbound
	merged, added, updated := MergeTerminalKeybindings(nil, []appcfg.TerminalKeybinding{
		{Keys: "ctrl+shift+w", Action: KeyActionUnbound},
		{Keys: "ctrl+shift+m", Action: KeyActionMultipleActions, Actions: []string{KeyActionClearScreen, KeyActionToggleZoom}},
		{Keys: "ctrl+shift+x", Action: KeyActionMultipleActions, Actions: nil}, // 空宏应被忽略
	})
	if added != 2 || updated != 0 || len(merged) != 2 {
		t.Fatalf("expected 2 merged bindings (unbound + valid macro), got len=%d added=%d updated=%d: %+v", len(merged), added, updated, merged)
	}
}
