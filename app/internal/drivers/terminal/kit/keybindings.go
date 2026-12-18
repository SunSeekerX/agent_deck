package termkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/formats"
)

// 内置终端自定义快捷键动作常量（兼容 Windows Terminal actions 模型）
const (
	// 原有 11 个基础动作（保持 100% 向后兼容）
	KeyActionInsertNewline       = "insert_newline"
	KeyActionSendInput           = "send_input"
	KeyActionSplitH              = "split_h"
	KeyActionSplitV              = "split_v"
	KeyActionClosePane           = "close_pane"
	KeyActionNewTab              = "new_tab"
	KeyActionClearScreen         = "clear_screen"
	KeyActionSearch              = "search"
	KeyActionCopyAll             = "copy_all"
	KeyActionToggleGrid          = "toggle_grid"
	KeyActionToggleServiceDrawer = "toggle_service_drawer"

	// 分屏与焦点（WT 对齐）
	KeyActionSplitUp                = "split_up"
	KeyActionSplitDown              = "split_down"
	KeyActionSplitLeft              = "split_left"
	KeyActionSplitRight             = "split_right"
	KeyActionFocusLeft              = "focus_left"
	KeyActionFocusRight             = "focus_right"
	KeyActionFocusUp                = "focus_up"
	KeyActionFocusDown              = "focus_down"
	KeyActionFocusPrev              = "focus_prev"
	KeyActionSwapPaneNext           = "swap_pane_next"
	KeyActionMovePaneNewTab         = "move_pane_new_tab"
	KeyActionToggleSplitOrientation = "toggle_split_orientation"
	KeyActionResizeLeft             = "resize_left"
	KeyActionResizeRight            = "resize_right"
	KeyActionResizeUp               = "resize_up"
	KeyActionResizeDown             = "resize_down"
	KeyActionToggleZoom             = "toggle_zoom"
	KeyActionCloseOtherPanes        = "close_other_panes"

	// 控制与会话（WT 对齐）
	KeyActionToggleReadOnly    = "toggle_readonly"
	KeyActionToggleBroadcast   = "toggle_broadcast"
	KeyActionRestartConnection = "restart_connection"
	KeyActionDuplicateTab      = "duplicate_tab"
	KeyActionCloseOtherTabs    = "close_other_tabs"
	KeyActionRestoreLastClosed = "restore_last_closed"
	KeyActionExportBuffer      = "export_buffer"
	KeyActionClearScrollback   = "clear_scrollback"
	KeyActionOpenCWD              = "open_cwd"
	KeyActionCopyLastOutput       = "copy_last_output"
	KeyActionSearchCommandHistory = "search_command_history"

	// 窗口、特效与调试（WT 对齐）
	KeyActionToggleShader      = "toggle_shader"
	KeyActionOpacityUp         = "opacity_up"
	KeyActionOpacityDown       = "opacity_down"
	KeyActionToggleQuake       = "toggle_quake"
	KeyActionTearOutTab        = "tear_out_tab"
	KeyActionToggleAlwaysOnTop = "toggle_always_on_top"
	KeyActionToggleFullscreen  = "toggle_fullscreen"
	KeyActionDebugTap          = "debug_tap"

	// 组合宏与解绑放行（WT 对齐）
	KeyActionMultipleActions = "multiple_actions"
	KeyActionUnbound         = "unbound"
)

// SupportedTerminalKeyActions 返回设置界面可供选择的全部快捷键动作顺序列表。
var SupportedTerminalKeyActions = []string{
	KeyActionInsertNewline,
	KeyActionSendInput,
	KeyActionSplitH,
	KeyActionSplitV,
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
	KeyActionClosePane,
	KeyActionCloseOtherPanes,
	KeyActionNewTab,
	KeyActionDuplicateTab,
	KeyActionCloseOtherTabs,
	KeyActionRestoreLastClosed,
	KeyActionToggleReadOnly,
	KeyActionToggleBroadcast,
	KeyActionRestartConnection,
	KeyActionClearScreen,
	KeyActionClearScrollback,
	KeyActionExportBuffer,
	KeyActionOpenCWD,
	KeyActionSearch,
	KeyActionSearchCommandHistory,
	KeyActionCopyAll,
	KeyActionCopyLastOutput,
	KeyActionToggleGrid,
	KeyActionToggleServiceDrawer,
	KeyActionToggleShader,
	KeyActionOpacityUp,
	KeyActionOpacityDown,
	KeyActionToggleQuake,
	KeyActionTearOutTab,
	KeyActionToggleAlwaysOnTop,
	KeyActionToggleFullscreen,
	KeyActionDebugTap,
	KeyActionMultipleActions,
	KeyActionUnbound,
}

var validTerminalKeyActionSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(SupportedTerminalKeyActions))
	for _, act := range SupportedTerminalKeyActions {
		m[act] = struct{}{}
	}
	return m
}()

// KeyChord 表示与 UI 框架无关的规范化终端组合键。
type KeyChord struct {
	Ctrl  bool
	Shift bool
	Alt   bool
	Super bool
	Key   string
}

// String 返回小写规范化组合键串，如 "shift+enter"、"ctrl+shift+k"。
func (k KeyChord) String() string {
	if k.Key == "" {
		return ""
	}
	parts := make([]string, 0, 5)
	if k.Ctrl {
		parts = append(parts, "ctrl")
	}
	if k.Alt {
		parts = append(parts, "alt")
	}
	if k.Shift {
		parts = append(parts, "shift")
	}
	if k.Super {
		parts = append(parts, "super")
	}
	parts = append(parts, k.Key)
	return strings.Join(parts, "+")
}

// ParseKeyChord 解析 Windows Terminal / 通用组合键文本（如 "shift+enter"、"ctrl+shift+d"、"alt+shift+plus"）。
func ParseKeyChord(raw string) (KeyChord, bool) {
	tokens := splitKeyChordTokens(raw)
	if len(tokens) == 0 {
		return KeyChord{}, false
	}
	var chord KeyChord
	for _, tok := range tokens {
		low := strings.ToLower(strings.TrimSpace(tok))
		if low == "" {
			continue
		}
		switch low {
		case "ctrl", "control":
			chord.Ctrl = true
		case "shift":
			chord.Shift = true
		case "alt", "opt", "option":
			chord.Alt = true
		case "win", "super", "meta", "cmd", "command":
			chord.Super = true
		default:
			if chord.Key != "" {
				return KeyChord{}, false
			}
			norm, ok := normalizeKeyName(low)
			if !ok {
				return KeyChord{}, false
			}
			chord.Key = norm
		}
	}
	if chord.Key == "" {
		return KeyChord{}, false
	}
	return chord, true
}

// NormalizeKeyChord 规范化组合键表达式并返回小写标准串。
func NormalizeKeyChord(raw string) (string, bool) {
	ch, ok := ParseKeyChord(raw)
	if !ok {
		return "", false
	}
	return ch.String(), true
}

// FormatKeyChordLabel 将规范化组合键渲染为易读标签，如 "Shift+Enter"、"Ctrl+Shift+K"。
func FormatKeyChordLabel(raw string) string {
	ch, ok := ParseKeyChord(raw)
	if !ok {
		return strings.TrimSpace(raw)
	}
	parts := make([]string, 0, 5)
	if ch.Ctrl {
		parts = append(parts, "Ctrl")
	}
	if ch.Alt {
		parts = append(parts, "Alt")
	}
	if ch.Shift {
		parts = append(parts, "Shift")
	}
	if ch.Super {
		parts = append(parts, "Super")
	}
	parts = append(parts, displayKeyName(ch.Key))
	return strings.Join(parts, "+")
}

func splitKeyChordTokens(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '+' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			} else if i == len(s)-1 || s[i+1] == '+' {
				// 末尾或连续 '+' 代表加号按键本身（如 "ctrl++"）
				out = append(out, "plus")
			}
			continue
		}
		if c == ' ' || c == '\t' {
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func normalizeKeyName(low string) (string, bool) {
	if len(low) == 1 {
		b := low[0]
		if (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') {
			return low, true
		}
		switch b {
		case '=', '-', ',', '.', '/', '\\', ';', '\'', '`', '[', ']':
			return low, true
		case '+':
			return "=", true
		}
	}
	switch low {
	case "enter", "return", "cr":
		return "enter", true
	case "esc", "escape":
		return "escape", true
	case "tab":
		return "tab", true
	case "space", "spacebar":
		return "space", true
	case "backspace", "bksp", "back":
		return "backspace", true
	case "delete", "del":
		return "delete", true
	case "insert", "ins":
		return "insert", true
	case "up", "arrowup":
		return "up", true
	case "down", "arrowdown":
		return "down", true
	case "left", "arrowleft":
		return "left", true
	case "right", "arrowright":
		return "right", true
	case "home":
		return "home", true
	case "end":
		return "end", true
	case "pgup", "pageup":
		return "pageup", true
	case "pgdn", "pagedown":
		return "pagedown", true
	case "plus", "equal", "oem_plus":
		return "=", true
	case "minus", "oem_minus":
		return "-", true
	case "comma", "oem_comma":
		return ",", true
	case "period", "oem_period":
		return ".", true
	case "slash", "oem_2":
		return "/", true
	case "backslash", "oem_5":
		return `\`, true
	case "semicolon", "oem_1":
		return ";", true
	case "quote", "oem_7":
		return "'", true
	case "backquote", "grave", "oem_3", "tilde":
		return "`", true
	case "bracketleft", "oem_4":
		return "[", true
	case "bracketright", "oem_6":
		return "]", true
	case "f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12":
		return low, true
	}
	return "", false
}

func displayKeyName(norm string) string {
	if len(norm) == 1 {
		b := norm[0]
		if b >= 'a' && b <= 'z' {
			return strings.ToUpper(norm)
		}
		return norm
	}
	switch norm {
	case "enter":
		return "Enter"
	case "escape":
		return "Esc"
	case "tab":
		return "Tab"
	case "space":
		return "Space"
	case "backspace":
		return "Backspace"
	case "delete":
		return "Delete"
	case "insert":
		return "Insert"
	case "up":
		return "Up"
	case "down":
		return "Down"
	case "left":
		return "Left"
	case "right":
		return "Right"
	case "home":
		return "Home"
	case "end":
		return "End"
	case "pageup":
		return "PgUp"
	case "pagedown":
		return "PgDn"
	default:
		return strings.ToUpper(norm)
	}
}

// DecodeSendInput 将可读转义串解码为发送到 PTY 的原始字节流。
// 支持 \n、\r、\t、\e、\b、\0、\\、\xHH 与 \uHHHH；也兼容已含真实控制字符的输入。
func DecodeSendInput(spec string) []byte {
	if spec == "" {
		return nil
	}
	out := make([]byte, 0, len(spec))
	for i := 0; i < len(spec); i++ {
		if spec[i] != '\\' || i+1 >= len(spec) {
			out = append(out, spec[i])
			continue
		}
		next := spec[i+1]
		switch next {
		case 'n':
			out = append(out, '\n')
			i++
		case 'r':
			out = append(out, '\r')
			i++
		case 't':
			out = append(out, '\t')
			i++
		case 'b':
			out = append(out, '\b')
			i++
		case 'e', 'E':
			out = append(out, 0x1b)
			i++
		case '0':
			out = append(out, 0x00)
			i++
		case '\\':
			out = append(out, '\\')
			i++
		case 'x', 'X':
			if i+3 < len(spec) {
				if v, err := strconv.ParseUint(spec[i+2:i+4], 16, 8); err == nil {
					out = append(out, byte(v))
					i += 3
					continue
				}
			}
			out = append(out, '\\')
		case 'u':
			if i+5 < len(spec) {
				if v, err := strconv.ParseUint(spec[i+2:i+6], 16, 32); err == nil {
					var buf [utf8.UTFMax]byte
					n := utf8.EncodeRune(buf[:], rune(v))
					out = append(out, buf[:n]...)
					i += 5
					continue
				}
			}
			out = append(out, '\\')
		default:
			out = append(out, '\\')
		}
	}
	return out
}

// EncodeSendInputDisplay 将从 JSON（如 Windows Terminal settings.json）读出的原始发送内容
// 编码为界面可读的转义表示，确保 \n、\r、\x1b 等控制字符清晰可见且经 DecodeSendInput 无损还原。
func EncodeSendInputDisplay(raw string) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw) + 4)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case 0x1b:
			b.WriteString(`\x1b`)
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	return b.String()
}

// IsValidTerminalKeyAction 校验动作标识是否受支持。
func IsValidTerminalKeyAction(action string) bool {
	_, ok := validTerminalKeyActionSet[strings.ToLower(strings.TrimSpace(action))]
	return ok
}

// FindKeybindingConflict 查询给定组合键是否与现有启用的快捷键冲突（可按 excludeID 排除正在编辑的条目）。
func FindKeybindingConflict(bindings []appcfg.TerminalKeybinding, chord string, excludeID string) (appcfg.TerminalKeybinding, bool) {
	target, ok := NormalizeKeyChord(chord)
	if !ok {
		return appcfg.TerminalKeybinding{}, false
	}
	excl := strings.TrimSpace(excludeID)
	for _, kb := range bindings {
		if kb.Disabled {
			continue
		}
		if excl != "" && strings.EqualFold(strings.TrimSpace(kb.ID), excl) {
			continue
		}
		norm, valid := NormalizeKeyChord(kb.Keys)
		if valid && norm == target {
			return kb, true
		}
	}
	return appcfg.TerminalKeybinding{}, false
}

// IsKeyUnbound 查询给定组合键是否被用户显式配置为 unbound（屏蔽内置快捷键并放行给 TUI）。
func IsKeyUnbound(bindings []appcfg.TerminalKeybinding, chord KeyChord) bool {
	target := chord.String()
	if target == "" {
		return false
	}
	unbound := false
	for _, kb := range bindings {
		if kb.Disabled {
			continue
		}
		norm, ok := NormalizeKeyChord(kb.Keys)
		if !ok || norm != target {
			continue
		}
		unbound = strings.EqualFold(strings.TrimSpace(kb.Action), KeyActionUnbound)
	}
	return unbound
}

// ResolveInsertNewlineBytes 按目标终端与当前是否运行在空闲 PowerShell 提示符返回最佳换行序列：
//   - 空闲 Windows PowerShell（pwsh / powershell）提示符：发送 Win32 Shift+Enter（\x1b[13;28;13;1;16;1_），触发 PSReadLine AddLine 续行；
//   - WSL / Windows Codex / Claude Code / Gemini CLI / OpenCode / 其他 Shell：发送 ESC+CR（\x1b\r），全生态稳定换行且绝不吐出乱码。
func ResolveInsertNewlineBytes(spec LaunchSpec, rootPID int) []byte {
	if !spec.IsWSL && rootPID > 0 && IsPowerShellCommand(spec.Command) && !ProcessHasActiveChild(rootPID) {
		return []byte("\x1b[13;28;13;1;16;1_")
	}
	return []byte("\x1b\r")
}

// MergeTerminalKeybindings 将 incoming 按规范化组合键去重合并到 existing 中：
// 同组合键更新目标动作/输入并启用；新组合键追加至末尾。
func MergeTerminalKeybindings(existing, incoming []appcfg.TerminalKeybinding) (merged []appcfg.TerminalKeybinding, added, updated int) {
	merged = append([]appcfg.TerminalKeybinding(nil), existing...)
	indexByKeys := make(map[string]int, len(merged))
	for i, kb := range merged {
		if norm, ok := NormalizeKeyChord(kb.Keys); ok {
			merged[i].Keys = norm
			indexByKeys[norm] = i
		}
	}
	for _, in := range incoming {
		normKeys, ok := NormalizeKeyChord(in.Keys)
		if !ok || !IsValidTerminalKeyAction(in.Action) {
			continue
		}
		act := strings.ToLower(strings.TrimSpace(in.Action))
		if act == KeyActionSendInput && in.Input == "" {
			continue
		}
		if act == KeyActionMultipleActions {
			cleanedActions := make([]string, 0, len(in.Actions))
			for _, sub := range in.Actions {
				s := strings.ToLower(strings.TrimSpace(sub))
				if s != "" && s != KeyActionMultipleActions && IsValidTerminalKeyAction(s) {
					cleanedActions = append(cleanedActions, s)
				}
			}
			if len(cleanedActions) == 0 {
				continue
			}
			in.Actions = cleanedActions
		}
		in.Keys = normKeys
		in.Action = act
		in.Disabled = false
		if in.ID == "" {
			in.ID = "kb_" + strings.ReplaceAll(normKeys, "+", "_")
		}
		if idx, exists := indexByKeys[normKeys]; exists {
			prev := merged[idx]
			in.ID = prev.ID
			merged[idx] = in
			updated++
		} else {
			indexByKeys[normKeys] = len(merged)
			merged = append(merged, in)
			added++
		}
	}
	return merged, added, updated
}

// ParseWindowsTerminalKeybindings 解析 Windows Terminal settings.json（JSONC）中的
// actions 与 keybindings（同时兼容新版 id 关联格式与旧版内联 keys 格式）。
func ParseWindowsTerminalKeybindings(raw string) ([]appcfg.TerminalKeybinding, error) {
	trimmed := strings.TrimPrefix(raw, "\uFEFF")
	cleaned := formats.StripJSONCComments(trimmed)
	if strings.TrimSpace(cleaned) == "" {
		return nil, fmt.Errorf("empty Windows Terminal settings")
	}
	var doc struct {
		Actions     []json.RawMessage `json:"actions"`
		Keybindings []json.RawMessage `json:"keybindings"`
	}
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, fmt.Errorf("parse Windows Terminal settings: %w", err)
	}

	type wtParsedAction struct {
		action  string
		input   string
		actions []string
	}
	type wtRawCommandObj struct {
		Action    string            `json:"action"`
		Input     string            `json:"input"`
		Split     string            `json:"split"`
		Direction string            `json:"direction"`
		Clear     string            `json:"clear"`
		Opacity   *float64          `json:"opacity"`
		Relative  *bool             `json:"relative"`
		Name      string            `json:"name"`
		Window    string            `json:"window"`
		Actions   []json.RawMessage `json:"actions"`
	}

	mapWTActionSpec := func(obj wtRawCommandObj) wtParsedAction {
		low := strings.ToLower(strings.TrimSpace(obj.Action))
		switch low {
		case "sendinput":
			if obj.Input == "" {
				return wtParsedAction{}
			}
			return wtParsedAction{
				action: KeyActionSendInput,
				input:  EncodeSendInputDisplay(obj.Input),
			}
		case "splitpane":
			switch strings.ToLower(strings.TrimSpace(obj.Split)) {
			case "up":
				return wtParsedAction{action: KeyActionSplitUp}
			case "down":
				return wtParsedAction{action: KeyActionSplitDown}
			case "left":
				return wtParsedAction{action: KeyActionSplitLeft}
			case "right":
				return wtParsedAction{action: KeyActionSplitRight}
			case "horizontal":
				return wtParsedAction{action: KeyActionSplitV}
			default:
				return wtParsedAction{action: KeyActionSplitH}
			}
		case "movefocus":
			switch strings.ToLower(strings.TrimSpace(obj.Direction)) {
			case "left":
				return wtParsedAction{action: KeyActionFocusLeft}
			case "right":
				return wtParsedAction{action: KeyActionFocusRight}
			case "up":
				return wtParsedAction{action: KeyActionFocusUp}
			case "down":
				return wtParsedAction{action: KeyActionFocusDown}
			case "previous", "previousinorder", "prev":
				return wtParsedAction{action: KeyActionFocusPrev}
			default:
				return wtParsedAction{}
			}
		case "swappane":
			return wtParsedAction{action: KeyActionSwapPaneNext}
		case "movepane":
			return wtParsedAction{action: KeyActionMovePaneNewTab}
		case "togglesplitorientation":
			return wtParsedAction{action: KeyActionToggleSplitOrientation}
		case "resizepane":
			switch strings.ToLower(strings.TrimSpace(obj.Direction)) {
			case "left":
				return wtParsedAction{action: KeyActionResizeLeft}
			case "right":
				return wtParsedAction{action: KeyActionResizeRight}
			case "up":
				return wtParsedAction{action: KeyActionResizeUp}
			case "down":
				return wtParsedAction{action: KeyActionResizeDown}
			default:
				return wtParsedAction{}
			}
		case "togglepanezoom":
			return wtParsedAction{action: KeyActionToggleZoom}
		case "closepane":
			return wtParsedAction{action: KeyActionClosePane}
		case "closeotherpanes":
			return wtParsedAction{action: KeyActionCloseOtherPanes}
		case "togglereadonlymode":
			return wtParsedAction{action: KeyActionToggleReadOnly}
		case "togglebroadcastinput":
			return wtParsedAction{action: KeyActionToggleBroadcast}
		case "restartconnection":
			return wtParsedAction{action: KeyActionRestartConnection}
		case "newtab":
			return wtParsedAction{action: KeyActionNewTab}
		case "duplicatetab":
			return wtParsedAction{action: KeyActionDuplicateTab}
		case "closeothertabs":
			return wtParsedAction{action: KeyActionCloseOtherTabs}
		case "restorelastclosed":
			return wtParsedAction{action: KeyActionRestoreLastClosed}
		case "exportbuffer":
			return wtParsedAction{action: KeyActionExportBuffer}
		case "clearbuffer":
			if strings.EqualFold(strings.TrimSpace(obj.Clear), "scrollback") {
				return wtParsedAction{action: KeyActionClearScrollback}
			}
			return wtParsedAction{action: KeyActionClearScreen}
		case "clearscrollback":
			return wtParsedAction{action: KeyActionClearScrollback}
		case "opencwd":
			return wtParsedAction{action: KeyActionOpenCWD}
		case "copylastoutput":
			return wtParsedAction{action: KeyActionCopyLastOutput}
		case "find":
			return wtParsedAction{action: KeyActionSearch}
		case "commandhistory", "searchcommandhistory":
			return wtParsedAction{action: KeyActionSearchCommandHistory}
		case "toggleshader", "toggleshadereffects":
			return wtParsedAction{action: KeyActionToggleShader}
		case "adjustopacity":
			if obj.Opacity != nil {
				if *obj.Opacity < 0 {
					return wtParsedAction{action: KeyActionOpacityDown}
				}
				if *obj.Opacity > 0 {
					return wtParsedAction{action: KeyActionOpacityUp}
				}
			}
			return wtParsedAction{}
		case "togglealwaysontop":
			return wtParsedAction{action: KeyActionToggleAlwaysOnTop}
		case "togglefullscreen":
			return wtParsedAction{action: KeyActionToggleFullscreen}
		case "quakemode":
			return wtParsedAction{action: KeyActionToggleQuake}
		case "globalsummon":
			if strings.EqualFold(strings.TrimSpace(obj.Name), "_quake") {
				return wtParsedAction{action: KeyActionToggleQuake}
			}
			return wtParsedAction{}
		case "tearouttab":
			return wtParsedAction{action: KeyActionTearOutTab}
		case "movetab":
			if strings.EqualFold(strings.TrimSpace(obj.Window), "new") {
				return wtParsedAction{action: KeyActionTearOutTab}
			}
			return wtParsedAction{}
		case "debugtap", "toggledebugtap":
			return wtParsedAction{action: KeyActionDebugTap}
		case "unbound":
			return wtParsedAction{action: KeyActionUnbound}
		default:
			// copy / paste 等保留 AgentDeck 内置 performable 行为，不重复覆盖
			return wtParsedAction{}
		}
	}

	var parseEntryCommand func(rawCmd json.RawMessage, depth int) (wtParsedAction, bool)
	parseEntryCommand = func(rawCmd json.RawMessage, depth int) (wtParsedAction, bool) {
		if depth > 8 {
			return wtParsedAction{}, false
		}
		trimmedCmd := bytes.TrimSpace(rawCmd)
		if len(trimmedCmd) == 0 {
			return wtParsedAction{}, false
		}
		if bytes.Equal(trimmedCmd, []byte("null")) {
			return wtParsedAction{action: KeyActionUnbound}, true
		}
		var strCmd string
		if json.Unmarshal(trimmedCmd, &strCmd) == nil {
			pa := mapWTActionSpec(wtRawCommandObj{Action: strCmd})
			return pa, pa.action != ""
		}
		var obj wtRawCommandObj
		if json.Unmarshal(trimmedCmd, &obj) != nil {
			return wtParsedAction{}, false
		}
		if strings.EqualFold(strings.TrimSpace(obj.Action), "multipleActions") {
			subActions := make([]string, 0, len(obj.Actions))
			firstInput := ""
			for _, subRaw := range obj.Actions {
				sub, ok := parseEntryCommand(subRaw, depth+1)
				if !ok || sub.action == "" {
					continue
				}
				if sub.action == KeyActionMultipleActions {
					subActions = append(subActions, sub.actions...)
				} else {
					subActions = append(subActions, sub.action)
				}
				if sub.action == KeyActionSendInput && firstInput == "" && sub.input != "" {
					firstInput = sub.input
				}
			}
			if len(subActions) == 0 {
				return wtParsedAction{}, false
			}
			return wtParsedAction{
				action:  KeyActionMultipleActions,
				input:   firstInput,
				actions: subActions,
			}, true
		}
		pa := mapWTActionSpec(obj)
		return pa, pa.action != ""
	}

	actionsByID := map[string]wtParsedAction{}
	var out []appcfg.TerminalKeybinding
	seenKeys := map[string]int{}

	addBinding := func(keysRaw, id string, act wtParsedAction) {
		normKeys, ok := NormalizeKeyChord(keysRaw)
		if !ok || act.action == "" {
			return
		}
		// Windows Terminal 用户最常配置 shift+enter -> sendInput("\n" / "\r\n" / "\x1b\r") 用于多行输入换行；
		// 在 ConPTY 中 Codex CLI（WSL 与 Windows）会忽略裸 LF（0x0a），自动升级为智能换行 insert_newline 以兼顾全生态。
		if normKeys == "shift+enter" && act.action == KeyActionSendInput {
			dec := string(DecodeSendInput(act.input))
			if dec == "\n" || dec == "\r\n" || dec == "\x1b\r" {
				act.action = KeyActionInsertNewline
				act.input = ""
			}
		}
		kb := appcfg.TerminalKeybinding{
			ID:     strings.TrimSpace(id),
			Keys:   normKeys,
			Action: act.action,
			Input:  act.input,
		}
		if len(act.actions) > 0 {
			kb.Actions = append([]string(nil), act.actions...)
		}
		if kb.ID == "" {
			kb.ID = "wt_" + strings.ReplaceAll(normKeys, "+", "_")
		}
		if idx, exists := seenKeys[normKeys]; exists {
			out[idx] = kb
		} else {
			seenKeys[normKeys] = len(out)
			out = append(out, kb)
		}
	}

	parseKeysField := func(rawKeys json.RawMessage) []string {
		if len(rawKeys) == 0 {
			return nil
		}
		var single string
		if json.Unmarshal(rawKeys, &single) == nil && strings.TrimSpace(single) != "" {
			return []string{single}
		}
		var multi []string
		if json.Unmarshal(rawKeys, &multi) == nil {
			return multi
		}
		return nil
	}

	hasJSONKey := func(rawObj json.RawMessage, key string) bool {
		var m map[string]json.RawMessage
		if json.Unmarshal(rawObj, &m) != nil {
			return false
		}
		_, ok := m[key]
		return ok
	}

	type wtActionItem struct {
		ID      *string         `json:"id"`
		Command json.RawMessage `json:"command"`
		Keys    json.RawMessage `json:"keys"`
	}

	// 1. 先解析 actions 表（记录 id -> action，同时支持旧版内联 keys）
	for _, rawItem := range doc.Actions {
		var item wtActionItem
		if json.Unmarshal(rawItem, &item) != nil {
			continue
		}
		pa, ok := parseEntryCommand(item.Command, 0)
		if !ok {
			continue
		}
		id := ""
		if item.ID != nil {
			id = strings.TrimSpace(*item.ID)
			if id != "" {
				actionsByID[id] = pa
			}
		}
		for _, k := range parseKeysField(item.Keys) {
			addBinding(k, id, pa)
		}
	}

	// 2. 再解析 keybindings 表（支持通过 id 关联 actions、WT 内置 id、id: null 解绑与内联 command）
	for _, rawItem := range doc.Keybindings {
		var item wtActionItem
		if json.Unmarshal(rawItem, &item) != nil {
			continue
		}
		keys := parseKeysField(item.Keys)
		if len(keys) == 0 {
			continue
		}
		if len(bytes.TrimSpace(item.Command)) > 0 {
			if pa, ok := parseEntryCommand(item.Command, 0); ok {
				id := ""
				if item.ID != nil {
					id = strings.TrimSpace(*item.ID)
				}
				for _, k := range keys {
					addBinding(k, id, pa)
				}
			}
			continue
		}
		if item.ID == nil {
			// 新版 WT 中 {"id": null, "keys": "..."} 表示显式解绑（unbound）并放行给 TUI
			if hasJSONKey(rawItem, "id") {
				for _, k := range keys {
					addBinding(k, "", wtParsedAction{action: KeyActionUnbound})
				}
			}
			continue
		}
		id := strings.TrimSpace(*item.ID)
		if id == "" {
			continue
		}
		if pa, ok := actionsByID[id]; ok {
			for _, k := range keys {
				addBinding(k, id, pa)
			}
			continue
		}
		if act := mapWTBuiltinID(id); act != "" {
			for _, k := range keys {
				addBinding(k, id, wtParsedAction{action: act})
			}
		}
	}

	return out, nil
}

func mapWTBuiltinID(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "terminal.duplicatepaneauto", "terminal.duplicatepanevertical", "terminal.splitpanevertical":
		return KeyActionSplitH
	case "terminal.duplicatepanehorizontal", "terminal.splitpanehorizontal":
		return KeyActionSplitV
	case "terminal.splitpaneup":
		return KeyActionSplitUp
	case "terminal.splitpanedown":
		return KeyActionSplitDown
	case "terminal.splitpaneleft":
		return KeyActionSplitLeft
	case "terminal.splitpaneright":
		return KeyActionSplitRight
	case "terminal.movefocusleft":
		return KeyActionFocusLeft
	case "terminal.movefocusright":
		return KeyActionFocusRight
	case "terminal.movefocusup":
		return KeyActionFocusUp
	case "terminal.movefocusdown":
		return KeyActionFocusDown
	case "terminal.movefocusprevious", "terminal.movefocuspreviousinorder":
		return KeyActionFocusPrev
	case "terminal.swappanefirst", "terminal.swappaneleft", "terminal.swappaneright",
		"terminal.swappaneup", "terminal.swappanedown", "terminal.swappaneprevious", "terminal.swappanepreviousinorder":
		return KeyActionSwapPaneNext
	case "terminal.movepane", "terminal.movepanenewtab":
		return KeyActionMovePaneNewTab
	case "terminal.togglesplitorientation":
		return KeyActionToggleSplitOrientation
	case "terminal.resizepaneleft":
		return KeyActionResizeLeft
	case "terminal.resizepaneright":
		return KeyActionResizeRight
	case "terminal.resizepaneup":
		return KeyActionResizeUp
	case "terminal.resizepanedown":
		return KeyActionResizeDown
	case "terminal.togglepanezoom":
		return KeyActionToggleZoom
	case "terminal.closepane":
		return KeyActionClosePane
	case "terminal.closeotherpanes":
		return KeyActionCloseOtherPanes
	case "terminal.togglereadonlymode":
		return KeyActionToggleReadOnly
	case "terminal.togglebroadcastinput":
		return KeyActionToggleBroadcast
	case "terminal.restartconnection":
		return KeyActionRestartConnection
	case "terminal.opennewtab":
		return KeyActionNewTab
	case "terminal.duplicatetab":
		return KeyActionDuplicateTab
	case "terminal.closeothertabs":
		return KeyActionCloseOtherTabs
	case "terminal.restorelastclosed":
		return KeyActionRestoreLastClosed
	case "terminal.exportbuffer":
		return KeyActionExportBuffer
	case "terminal.clearbuffer":
		return KeyActionClearScreen
	case "terminal.clearscrollback":
		return KeyActionClearScrollback
	case "terminal.opencwd":
		return KeyActionOpenCWD
	case "terminal.findtext":
		return KeyActionSearch
	case "terminal.toggleshader", "terminal.toggleshadereffects":
		return KeyActionToggleShader
	case "terminal.togglealwaysontop":
		return KeyActionToggleAlwaysOnTop
	case "terminal.togglefullscreen":
		return KeyActionToggleFullscreen
	case "terminal.quakemode":
		return KeyActionToggleQuake
	default:
		return ""
	}
}
