package termtheme

import (
	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"github.com/egoist/mygo/ui"
)

// UIKeyToName 将 MyGo 键盘键值映射为 termkit 规范化键名（用于匹配与快捷键录制）。
func UIKeyToName(key ui.Key) (string, bool) {
	if key >= ui.KeyA && key <= ui.KeyZ {
		return string(rune('a' + (key - ui.KeyA))), true
	}
	if key >= ui.Key0 && key <= ui.Key9 {
		return string(rune('0' + (key - ui.Key0))), true
	}
	if key >= ui.KeyF1 && key <= ui.KeyF12 {
		names := [...]string{"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12"}
		return names[key-ui.KeyF1], true
	}
	switch key {
	case ui.KeyEnter:
		return "enter", true
	case ui.KeyEscape:
		return "escape", true
	case ui.KeyTab:
		return "tab", true
	case ui.KeySpace:
		return "space", true
	case ui.KeyBackspace:
		return "backspace", true
	case ui.KeyDelete:
		return "delete", true
	case ui.KeyInsert:
		return "insert", true
	case ui.KeyUp:
		return "up", true
	case ui.KeyDown:
		return "down", true
	case ui.KeyLeft:
		return "left", true
	case ui.KeyRight:
		return "right", true
	case ui.KeyHome:
		return "home", true
	case ui.KeyEnd:
		return "end", true
	case ui.KeyPageUp:
		return "pageup", true
	case ui.KeyPageDown:
		return "pagedown", true
	case ui.KeyEqual:
		return "=", true
	case ui.KeyMinus:
		return "-", true
	case ui.KeyComma:
		return ",", true
	case ui.KeyPeriod:
		return ".", true
	case ui.KeySlash:
		return "/", true
	case ui.KeyBackslash:
		return `\`, true
	case ui.KeySemicolon:
		return ";", true
	case ui.KeyQuote:
		return "'", true
	case ui.KeyBackquote:
		return "`", true
	case ui.KeyBracketLeft:
		return "[", true
	case ui.KeyBracketRight:
		return "]", true
	default:
		return "", false
	}
}

// FormatUIKeyChord 将 MyGo 按键事件格式化为规范化组合键串（如 "shift+enter"）。
func FormatUIKeyChord(mods ui.Modifiers, key ui.Key) (string, bool) {
	name, ok := UIKeyToName(key)
	if !ok {
		return "", false
	}
	ch := termkit.KeyChord{
		Ctrl:  mods&ui.Ctrl != 0,
		Shift: mods&ui.Shift != 0,
		Alt:   mods&ui.Alt != 0,
		Super: mods&ui.Super != 0,
		Key:   name,
	}
	return ch.String(), true
}

// MatchCustomKeybinding 匹配当前按键是否命中已启用的用户自定义终端快捷键。
func MatchCustomKeybinding(mods ui.Modifiers, key ui.Key, bindings []appcfg.TerminalKeybinding) (appcfg.TerminalKeybinding, bool) {
	if len(bindings) == 0 {
		return appcfg.TerminalKeybinding{}, false
	}
	pressed, ok := FormatUIKeyChord(mods, key)
	if !ok {
		return appcfg.TerminalKeybinding{}, false
	}
	for _, kb := range bindings {
		if kb.Disabled {
			continue
		}
		if norm, valid := termkit.NormalizeKeyChord(kb.Keys); valid && norm == pressed {
			return kb, true
		}
	}
	return appcfg.TerminalKeybinding{}, false
}
