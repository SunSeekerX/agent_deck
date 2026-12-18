package codews

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// VimMode 表示原生 Vim 键位引擎的当前状态模式。
type VimMode uint8

const (
	VimNormal VimMode = iota
	VimInsert
	VimVisual
	VimVisualLine
	VimReplace
	VimCmdline
	VimSearch
)

func (m VimMode) Label() string {
	switch m {
	case VimInsert:
		return "INSERT"
	case VimVisual:
		return "VISUAL"
	case VimVisualLine:
		return "V-LINE"
	case VimReplace:
		return "REPLACE"
	case VimCmdline:
		return "COMMAND"
	case VimSearch:
		return "SEARCH"
	default:
		return "NORMAL"
	}
}

// VimExCommand 描述解析后的 Vim 命令行指令（:w / :q / :wq / :<line> / :vs / :sp 等）。
type VimExCommand struct {
	Kind string // "save" | "save_all" | "quit" | "quit_force" | "save_quit" | "goto_line" | "split_v" | "split_h" | "noh" | "unknown"
	Line int
	Raw  string
}

// ParseVimExCommand 解析 Vim 底部命令行输入（不含前导 ':'）。
func ParseVimExCommand(raw string) VimExCommand {
	s := strings.TrimSpace(raw)
	if s == "" {
		return VimExCommand{Kind: "noop"}
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return VimExCommand{Kind: "goto_line", Line: n, Raw: s}
	}
	switch s {
	case "w", "write":
		return VimExCommand{Kind: "save", Raw: s}
	case "wa", "wall":
		return VimExCommand{Kind: "save_all", Raw: s}
	case "q", "quit":
		return VimExCommand{Kind: "quit", Raw: s}
	case "q!", "quit!":
		return VimExCommand{Kind: "quit_force", Raw: s}
	case "wq", "wq!", "x", "exit":
		return VimExCommand{Kind: "save_quit", Raw: s}
	case "vs", "vsp", "vsplit":
		return VimExCommand{Kind: "split_v", Raw: s}
	case "sp", "split":
		return VimExCommand{Kind: "split_h", Raw: s}
	case "noh", "nohlsearch":
		return VimExCommand{Kind: "noh", Raw: s}
	default:
		return VimExCommand{Kind: "unknown", Raw: s}
	}
}

// VimEdit 描述纯 Go Vim 状态机输出的原子文本替换范围。
type VimEdit struct {
	Start int
	End   int
	Text  string
}

// VimResult 描述一次 Vim 按键处理后要交由编辑器执行的动作集合。
type VimResult struct {
	Consumed     bool
	Edits        []VimEdit
	SetCursor    bool
	CursorAnchor int
	CursorHead   int
	EditorCmd    string // 可选原生命令："undo"|"redo"|"indent"|"outdent"|"moveToBracket"|"joinLines"|"pageDown"|"pageUp"
	ExCommand    *VimExCommand
	SearchQuery  string
	SearchBack   bool
	SearchNext   int // +1 next, -1 prev
	StatusMsg    string
}

type vimRecordedChange struct {
	keys []vimKeyEvent
}

type vimKeyEvent struct {
	Text string
	Key  string // "esc"|"enter"|"backspace"|"left"|"right"|"up"|"down"|"ctrl+r"|"ctrl+d"|"ctrl+u"|"ctrl+c"
}

// VimState 维护单个编辑器实例的 Vim 模式状态、计数前缀、操作符、寄存器与最近查找。
type VimState struct {
	Mode          VimMode
	Count         int
	OpCount       int  // 操作符前的计数前缀（如 2d3w 中保存 2，再乘以后续 3 = 6）
	PendingOp     byte // 'd' | 'c' | 'y' | '>' | '<' | 0
	PendingPrefix byte // 'g' | 'f' | 'F' | 't' | 'T' | 'r' | 'i' | 'a' | 0
	VisualAnchor  int
	RegisterText  string
	RegisterLine  bool
	LastFindKind  byte // 'f' | 'F' | 't' | 'T'
	LastFindChar  rune
	SearchPattern string
	SearchBack    bool
	CmdBuffer     string
	CmdPrefix     byte // ':' | '/' | '?'

	recording    bool
	curRecord    []vimKeyEvent
	lastChange   vimRecordedChange
	replayingDot bool
}

func NewVimState() *VimState {
	return &VimState{Mode: VimNormal}
}

func (v *VimState) ResetToNormal() {
	v.Mode = VimNormal
	v.Count = 0
	v.OpCount = 0
	v.PendingOp = 0
	v.PendingPrefix = 0
	v.CmdBuffer = ""
	v.CmdPrefix = 0
	v.recording = false
	v.curRecord = nil
}

func (v *VimState) StatusSummary() string {
	if v.Mode == VimCmdline || v.Mode == VimSearch {
		return string(v.CmdPrefix) + v.CmdBuffer
	}
	var b strings.Builder
	b.WriteString("-- ")
	b.WriteString(v.Mode.Label())
	b.WriteString(" --")
	if v.OpCount > 0 || v.Count > 0 || v.PendingOp != 0 || v.PendingPrefix != 0 {
		b.WriteString("  ")
		if v.OpCount > 0 {
			b.WriteString(strconv.Itoa(v.OpCount))
		}
		if v.PendingOp != 0 {
			b.WriteByte(v.PendingOp)
		}
		if v.Count > 0 {
			b.WriteString(strconv.Itoa(v.Count))
		}
		if v.PendingPrefix != 0 {
			b.WriteByte(v.PendingPrefix)
		}
	}
	return b.String()
}

func (v *VimState) effectiveCount() int {
	a, b := v.OpCount, v.Count
	if a <= 0 && b <= 0 {
		return 1
	}
	total := 1
	if a > 0 {
		total *= a
	}
	if b > 0 {
		total *= b
	}
	if total > 10000 {
		return 10000
	}
	return total
}

func (v *VimState) clearPending() {
	v.Count = 0
	v.OpCount = 0
	v.PendingOp = 0
	v.PendingPrefix = 0
}

// HandleKey 处理一次按键并返回要执行的编辑、光标或命令动作。
// text 为完整缓冲内容，anchor/head 为当前选区 UTF-8 字节偏移。
func (v *VimState) HandleKey(text string, anchor, head int, keyName, charText string, readOnly bool) VimResult {
	if anchor < 0 {
		anchor = 0
	}
	if head < 0 {
		head = 0
	}
	if anchor > len(text) {
		anchor = len(text)
	}
	if head > len(text) {
		head = len(text)
	}

	// Escape / Ctrl+C 随时回到 Normal 模式
	if keyName == "esc" || keyName == "ctrl+c" {
		if v.Mode == VimNormal && v.Count == 0 && v.PendingOp == 0 && v.PendingPrefix == 0 {
			return VimResult{Consumed: false}
		}
		wasInsert := v.Mode == VimInsert
		if v.recording && !v.replayingDot {
			v.lastChange = vimRecordedChange{keys: append([]vimKeyEvent(nil), v.curRecord...)}
		}
		v.ResetToNormal()
		if wasInsert && head > 0 {
			ls := vimLineStart(text, head)
			if head > ls {
				_, sz := utf8.DecodeLastRuneInString(text[:head])
				head -= sz
			}
		}
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: head, CursorHead: head}
	}

	// Insert 模式直接放行给原生编辑器输入
	if v.Mode == VimInsert {
		return VimResult{Consumed: false}
	}

	// Cmdline (:) / Search (/ ?) 输入态
	if v.Mode == VimCmdline || v.Mode == VimSearch {
		switch keyName {
		case "enter":
			buf := v.CmdBuffer
			pref := v.CmdPrefix
			v.ResetToNormal()
			if pref == ':' {
				cmd := ParseVimExCommand(buf)
				return VimResult{Consumed: true, ExCommand: &cmd}
			}
			back := pref == '?'
			if buf != "" {
				v.SearchPattern = buf
				v.SearchBack = back
			}
			return v.runSearch(text, head, v.SearchPattern, back)
		case "backspace":
			if len(v.CmdBuffer) == 0 {
				v.ResetToNormal()
			} else {
				_, sz := utf8.DecodeLastRuneInString(v.CmdBuffer)
				v.CmdBuffer = v.CmdBuffer[:len(v.CmdBuffer)-sz]
			}
			return VimResult{Consumed: true}
		default:
			if charText != "" {
				v.CmdBuffer += charText
			}
			return VimResult{Consumed: true}
		}
	}

	// Replace 模式：逐字符覆盖当前行字符
	if v.Mode == VimReplace {
		if readOnly || charText == "" {
			return VimResult{Consumed: true}
		}
		le := vimLineEnd(text, head)
		end := head
		if head < le {
			_, sz := utf8.DecodeRuneInString(text[head:])
			end = head + sz
		}
		nextCur := head + len(charText)
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: head, End: end, Text: charText}},
			SetCursor:    true,
			CursorAnchor: nextCur,
			CursorHead:   nextCur,
		}
	}

	// Control 快捷键（Normal / Visual）
	switch keyName {
	case "ctrl+r":
		v.clearPending()
		return VimResult{Consumed: true, EditorCmd: "redo"}
	case "ctrl+d":
		v.clearPending()
		return VimResult{Consumed: true, EditorCmd: "pageDown"}
	case "ctrl+u":
		v.clearPending()
		return VimResult{Consumed: true, EditorCmd: "pageUp"}
	case "left":
		charText = "h"
	case "right":
		charText = "l"
	case "up":
		charText = "k"
	case "down":
		charText = "j"
	case "enter":
		charText = "j"
	case "backspace":
		charText = "h"
	}

	if charText == "" {
		return VimResult{Consumed: false}
	}
	r, _ := utf8.DecodeRuneInString(charText)

	// 1. 等待单字符参数的命令：r<ch> / f/F/t/T<ch>
	if v.PendingPrefix == 'r' {
		v.clearPending()
		if readOnly || head >= vimLineEnd(text, head) {
			return VimResult{Consumed: true}
		}
		_, sz := utf8.DecodeRuneInString(text[head:])
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: head, End: head + sz, Text: charText}},
			SetCursor:    true,
			CursorAnchor: head,
			CursorHead:   head,
		}
	}
	if v.PendingPrefix == 'f' || v.PendingPrefix == 'F' || v.PendingPrefix == 't' || v.PendingPrefix == 'T' {
		kind := v.PendingPrefix
		v.PendingPrefix = 0
		v.LastFindKind = kind
		v.LastFindChar = r
		cnt := v.effectiveCount()
		target, ok := vimFindCharInLine(text, head, kind, r, cnt)
		if !ok {
			v.clearPending()
			return VimResult{Consumed: true}
		}
		return v.applyMotion(text, anchor, head, target, true, false, readOnly)
	}

	// 2. 等待文本对象第二字符：i/a + w/"/'/(/{/[
	if v.PendingPrefix == 'i' || v.PendingPrefix == 'a' {
		around := v.PendingPrefix == 'a'
		v.PendingPrefix = 0
		s0, s1, ok := vimTextObjectRange(text, head, r, around)
		if !ok {
			v.clearPending()
			return VimResult{Consumed: true}
		}
		if v.Mode == VimVisual || v.Mode == VimVisualLine {
			v.VisualAnchor = s0
			v.clearPending()
			// vimTextObjectRange 返回半开区间 [s0, s1)，字符 Visual 操作符对末尾字符采用包含语义，
			// 因此将 CursorHead 回退至最后一个字符起点，避免 viwd/viwy 重复 +1 多删后续空格或标点（#41）。
			visHead := s1
			if v.Mode == VimVisual && s1 > s0 {
				_, lastSz := utf8.DecodeLastRuneInString(text[:s1])
				if s1-lastSz >= s0 {
					visHead = s1 - lastSz
				}
			}
			return VimResult{Consumed: true, SetCursor: true, CursorAnchor: s0, CursorHead: visHead}
		}
		return v.applyOperatorRange(text, s0, s1, false, readOnly)
	}

	// 3. 等待 'g' 前缀（gg）
	if v.PendingPrefix == 'g' {
		v.PendingPrefix = 0
		if r == 'g' {
			targetLine := 1
			if v.Count > 0 {
				targetLine = v.Count
			} else if v.OpCount > 0 {
				targetLine = v.OpCount
			}
			target := vimOffsetOfLine(text, targetLine)
			return v.applyMotion(text, anchor, head, target, false, true, readOnly)
		}
		v.clearPending()
		return VimResult{Consumed: true}
	}

	// 4. 数字前缀（非前导 0）
	if r >= '1' && r <= '9' || (r == '0' && v.Count > 0) {
		v.Count = v.Count*10 + int(r-'0')
		return VimResult{Consumed: true}
	}

	// 5. Visual 模式下的操作符直接作用于当前选区（字符 Visual 末尾字符遵循 Vim 包含语义）
	if (v.Mode == VimVisual || v.Mode == VimVisualLine) && (r == 'd' || r == 'x' || r == 'c' || r == 'y' || r == '>' || r == '<') {
		s0, s1 := min(anchor, head), max(anchor, head)
		linewise := v.Mode == VimVisualLine
		if linewise {
			s0 = vimLineStart(text, s0)
			s1 = vimLineEndWithNL(text, s1)
		} else if s1 < len(text) {
			if text[s1] != '\n' && text[s1] != '\r' {
				_, sz := utf8.DecodeRuneInString(text[s1:])
				s1 += sz
			} else if s1 == s0 {
				_, sz := utf8.DecodeRuneInString(text[s1:])
				s1 += sz
			}
		}
		if r == 'x' {
			v.PendingOp = 'd'
		} else {
			v.PendingOp = byte(r)
		}
		v.Mode = VimNormal
		return v.applyOperatorRange(text, s0, s1, linewise, readOnly)
	}

	// 6. 操作符双键（dd / yy / cc / >> / <<）
	if v.PendingOp != 0 && byte(r) == v.PendingOp {
		cnt := v.effectiveCount()
		s0, s1 := vimLinesSpan(text, head, cnt)
		return v.applyOperatorRange(text, s0, s1, true, readOnly)
	}

	// 7. 文本对象触发（有 PendingOp 或 Visual 模式时）
	if (v.PendingOp != 0 || v.Mode == VimVisual || v.Mode == VimVisualLine) && (r == 'i' || r == 'a') {
		v.PendingPrefix = byte(r)
		return VimResult{Consumed: true}
	}

	// 8. 常用动作（Motion）
	cnt := v.effectiveCount()
	switch r {
	case 'h':
		return v.applyMotion(text, anchor, head, vimMoveLeft(text, head, cnt), false, false, readOnly)
	case 'l':
		return v.applyMotion(text, anchor, head, vimMoveRight(text, head, cnt), false, false, readOnly)
	case 'j':
		return v.applyMotion(text, anchor, head, vimMoveVert(text, head, cnt), false, true, readOnly)
	case 'k':
		return v.applyMotion(text, anchor, head, vimMoveVert(text, head, -cnt), false, true, readOnly)
	case '0':
		return v.applyMotion(text, anchor, head, vimLineStart(text, head), false, false, readOnly)
	case '^':
		return v.applyMotion(text, anchor, head, vimFirstNonBlank(text, head), false, false, readOnly)
	case '$':
		return v.applyMotion(text, anchor, head, vimLineEnd(text, head), true, false, readOnly)
	case 'w':
		return v.applyMotion(text, anchor, head, vimWordForward(text, head, cnt), false, false, readOnly)
	case 'b':
		return v.applyMotion(text, anchor, head, vimWordBackward(text, head, cnt), false, false, readOnly)
	case 'e':
		return v.applyMotion(text, anchor, head, vimWordEnd(text, head, cnt), true, false, readOnly)
	case 'G':
		target := len(text)
		lineSpec := v.Count
		if lineSpec == 0 {
			lineSpec = v.OpCount
		}
		if lineSpec > 0 {
			target = vimOffsetOfLine(text, lineSpec)
		} else {
			target = vimLineStart(text, max(0, len(text)-1))
		}
		return v.applyMotion(text, anchor, head, target, false, true, readOnly)
	case '{':
		return v.applyMotion(text, anchor, head, vimParagraphMove(text, head, -cnt), false, true, readOnly)
	case '}':
		return v.applyMotion(text, anchor, head, vimParagraphMove(text, head, cnt), false, true, readOnly)
	case '%':
		v.clearPending()
		return VimResult{Consumed: true, EditorCmd: "moveToBracket"}
	case 'g', 'f', 'F', 't', 'T':
		v.PendingPrefix = byte(r)
		return VimResult{Consumed: true}
	case ';', ',':
		if v.LastFindKind != 0 {
			kind := v.LastFindKind
			if r == ',' {
				kind = invertVimFindKind(kind)
			}
			if target, ok := vimFindCharInLine(text, head, kind, v.LastFindChar, cnt); ok {
				return v.applyMotion(text, anchor, head, target, true, false, readOnly)
			}
		}
		v.clearPending()
		return VimResult{Consumed: true}
	}

	// 9. 操作符启动（d / c / y / > / <）：将前置计数转存入 OpCount，使 2d3w = 2*3 = 6 正确生效。
	if r == 'd' || r == 'c' || r == 'y' || r == '>' || r == '<' {
		v.OpCount = v.Count
		v.Count = 0
		v.PendingOp = byte(r)
		return VimResult{Consumed: true}
	}

	// 10. 模式切换、编辑与搜索命令（Normal）
	v.clearPending()
	switch r {
	case 'i':
		if !readOnly {
			v.Mode = VimInsert
		}
		return VimResult{Consumed: true}
	case 'a':
		if !readOnly {
			v.Mode = VimInsert
			le := vimLineEnd(text, head)
			if head < le {
				_, sz := utf8.DecodeRuneInString(text[head:])
				head += sz
			}
		}
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: head, CursorHead: head}
	case 'I':
		if !readOnly {
			v.Mode = VimInsert
			head = vimFirstNonBlank(text, head)
		}
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: head, CursorHead: head}
	case 'A':
		if !readOnly {
			v.Mode = VimInsert
			head = vimLineEnd(text, head)
		}
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: head, CursorHead: head}
	case 'o':
		if readOnly {
			return VimResult{Consumed: true}
		}
		le := vimLineEnd(text, head)
		indent := vimLeadingIndent(text, vimLineStart(text, head))
		v.Mode = VimInsert
		ins := "\n" + indent
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: le, End: le, Text: ins}},
			SetCursor:    true,
			CursorAnchor: le + len(ins),
			CursorHead:   le + len(ins),
		}
	case 'O':
		if readOnly {
			return VimResult{Consumed: true}
		}
		ls := vimLineStart(text, head)
		indent := vimLeadingIndent(text, ls)
		v.Mode = VimInsert
		ins := indent + "\n"
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: ls, End: ls, Text: ins}},
			SetCursor:    true,
			CursorAnchor: ls + len(indent),
			CursorHead:   ls + len(indent),
		}
	case 'v':
		if v.Mode == VimVisual {
			v.Mode = VimNormal
			return VimResult{Consumed: true, SetCursor: true, CursorAnchor: head, CursorHead: head}
		}
		v.Mode = VimVisual
		v.VisualAnchor = head
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: head, CursorHead: head}
	case 'V':
		if v.Mode == VimVisualLine {
			v.Mode = VimNormal
			return VimResult{Consumed: true, SetCursor: true, CursorAnchor: head, CursorHead: head}
		}
		v.Mode = VimVisualLine
		ls := vimLineStart(text, head)
		le := vimLineEnd(text, head)
		v.VisualAnchor = ls
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: ls, CursorHead: le}
	case 'r':
		v.PendingPrefix = 'r'
		return VimResult{Consumed: true}
	case 'R':
		if !readOnly {
			v.Mode = VimReplace
		}
		return VimResult{Consumed: true}
	case 'x':
		if readOnly || head >= vimLineEnd(text, head) {
			return VimResult{Consumed: true}
		}
		end := head
		for i := 0; i < cnt && end < vimLineEnd(text, head); i++ {
			_, sz := utf8.DecodeRuneInString(text[end:])
			end += sz
		}
		v.RegisterText = text[head:end]
		v.RegisterLine = false
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: head, End: end, Text: ""}},
			SetCursor:    true,
			CursorAnchor: head,
			CursorHead:   head,
		}
	case 'X':
		if readOnly {
			return VimResult{Consumed: true}
		}
		ls := vimLineStart(text, head)
		start := head
		for i := 0; i < cnt && start > ls; i++ {
			_, sz := utf8.DecodeLastRuneInString(text[:start])
			start -= sz
		}
		if start == head {
			return VimResult{Consumed: true}
		}
		v.RegisterText = text[start:head]
		v.RegisterLine = false
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: start, End: head, Text: ""}},
			SetCursor:    true,
			CursorAnchor: start,
			CursorHead:   start,
		}
	case 'D':
		if readOnly {
			return VimResult{Consumed: true}
		}
		le := vimLineEnd(text, head)
		v.RegisterText = text[head:le]
		v.RegisterLine = false
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: head, End: le, Text: ""}},
			SetCursor:    true,
			CursorAnchor: head,
			CursorHead:   head,
		}
	case 'C':
		if readOnly {
			return VimResult{Consumed: true}
		}
		le := vimLineEnd(text, head)
		v.RegisterText = text[head:le]
		v.RegisterLine = false
		v.Mode = VimInsert
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: head, End: le, Text: ""}},
			SetCursor:    true,
			CursorAnchor: head,
			CursorHead:   head,
		}
	case 's':
		if readOnly {
			return VimResult{Consumed: true}
		}
		end := head
		if end < vimLineEnd(text, head) {
			_, sz := utf8.DecodeRuneInString(text[end:])
			end += sz
		}
		v.Mode = VimInsert
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: head, End: end, Text: ""}},
			SetCursor:    true,
			CursorAnchor: head,
			CursorHead:   head,
		}
	case 'S':
		if readOnly {
			return VimResult{Consumed: true}
		}
		ls := vimLineStart(text, head)
		le := vimLineEnd(text, head)
		indent := vimLeadingIndent(text, ls)
		v.Mode = VimInsert
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: ls, End: le, Text: indent}},
			SetCursor:    true,
			CursorAnchor: ls + len(indent),
			CursorHead:   ls + len(indent),
		}
	case '~':
		if readOnly || head >= vimLineEnd(text, head) {
			return VimResult{Consumed: true}
		}
		ch, sz := utf8.DecodeRuneInString(text[head:])
		swapped := unicode.ToUpper(ch)
		if unicode.IsUpper(ch) {
			swapped = unicode.ToLower(ch)
		}
		next := head + utf8.RuneLen(swapped)
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: head, End: head + sz, Text: string(swapped)}},
			SetCursor:    true,
			CursorAnchor: next,
			CursorHead:   next,
		}
	case 'J':
		if readOnly {
			return VimResult{Consumed: true}
		}
		return VimResult{Consumed: true, EditorCmd: "joinLines"}
	case 'p', 'P':
		if readOnly || v.RegisterText == "" {
			return VimResult{Consumed: true}
		}
		repeatN := max(1, min(cnt, 500))
		if v.RegisterLine {
			unit := v.RegisterText
			if !strings.HasSuffix(unit, "\n") {
				unit += "\n"
			}
			payload := strings.Repeat(unit, repeatN)
			if r == 'p' {
				insAt := vimLineEndWithNL(text, head)
				prefix := ""
				if insAt == len(text) && len(text) > 0 && text[len(text)-1] != '\n' {
					prefix = "\n"
				}
				return VimResult{
					Consumed:     true,
					Edits:        []VimEdit{{Start: insAt, End: insAt, Text: prefix + payload}},
					SetCursor:    true,
					CursorAnchor: insAt + len(prefix),
					CursorHead:   insAt + len(prefix),
				}
			}
			ls := vimLineStart(text, head)
			return VimResult{
				Consumed:     true,
				Edits:        []VimEdit{{Start: ls, End: ls, Text: payload}},
				SetCursor:    true,
				CursorAnchor: ls,
				CursorHead:   ls,
			}
		}
		insAt := head
		if r == 'p' && head < vimLineEnd(text, head) {
			_, sz := utf8.DecodeRuneInString(text[head:])
			insAt = head + sz
		}
		payload := strings.Repeat(v.RegisterText, repeatN)
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: insAt, End: insAt, Text: payload}},
			SetCursor:    true,
			CursorAnchor: insAt + len(payload),
			CursorHead:   insAt + len(payload),
		}
	case 'u':
		return VimResult{Consumed: true, EditorCmd: "undo"}
	case ':':
		v.Mode = VimCmdline
		v.CmdPrefix = ':'
		v.CmdBuffer = ""
		return VimResult{Consumed: true}
	case '/', '?':
		v.Mode = VimSearch
		v.CmdPrefix = byte(r)
		v.CmdBuffer = ""
		return VimResult{Consumed: true}
	case '*':
		word, _, _ := ExtractWordAtOffset(text, head)
		if word != "" {
			v.SearchPattern = word
			v.SearchBack = false
			return v.runSearch(text, head, word, false)
		}
		return VimResult{Consumed: true}
	case 'n':
		if v.SearchPattern != "" {
			return v.runSearch(text, head, v.SearchPattern, v.SearchBack)
		}
		return VimResult{Consumed: true}
	case 'N':
		if v.SearchPattern != "" {
			return v.runSearch(text, head, v.SearchPattern, !v.SearchBack)
		}
		return VimResult{Consumed: true}
	}

	return VimResult{Consumed: true}
}

func (v *VimState) applyMotion(text string, anchor, head, target int, inclusive bool, linewise bool, readOnly bool) VimResult {
	if v.PendingOp != 0 {
		s0, s1 := min(head, target), max(head, target)
		if linewise {
			s0 = vimLineStart(text, s0)
			s1 = vimLineEndWithNL(text, s1)
			return v.applyOperatorRange(text, s0, s1, true, readOnly)
		}
		if inclusive && s1 < len(text) && s1 < vimLineEnd(text, s1) {
			_, sz := utf8.DecodeRuneInString(text[s1:])
			s1 += sz
		}
		return v.applyOperatorRange(text, s0, s1, false, readOnly)
	}
	v.clearPending()
	if v.Mode == VimVisual {
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: v.VisualAnchor, CursorHead: target}
	}
	if v.Mode == VimVisualLine {
		a0, b0 := min(v.VisualAnchor, target), max(v.VisualAnchor, target)
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: vimLineStart(text, a0), CursorHead: vimLineEnd(text, b0)}
	}
	return VimResult{Consumed: true, SetCursor: true, CursorAnchor: target, CursorHead: target}
}

func (v *VimState) applyOperatorRange(text string, s0, s1 int, linewise bool, readOnly bool) VimResult {
	op := v.PendingOp
	v.clearPending()
	if s0 < 0 {
		s0 = 0
	}
	if s1 > len(text) {
		s1 = len(text)
	}
	if s1 < s0 {
		s0, s1 = s1, s0
	}
	switch op {
	case 'y':
		v.RegisterText = text[s0:s1]
		v.RegisterLine = linewise
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: s0, CursorHead: s0, StatusMsg: "Yanked"}
	case 'd':
		if readOnly {
			return VimResult{Consumed: true}
		}
		v.RegisterText = text[s0:s1]
		v.RegisterLine = linewise
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: s0, End: s1, Text: ""}},
			SetCursor:    true,
			CursorAnchor: s0,
			CursorHead:   s0,
		}
	case 'c':
		if readOnly {
			return VimResult{Consumed: true}
		}
		v.RegisterText = text[s0:s1]
		v.RegisterLine = linewise
		v.Mode = VimInsert
		replaceWith := ""
		if linewise && strings.HasSuffix(text[s0:s1], "\n") {
			replaceWith = "\n"
		}
		return VimResult{
			Consumed:     true,
			Edits:        []VimEdit{{Start: s0, End: s1, Text: replaceWith}},
			SetCursor:    true,
			CursorAnchor: s0,
			CursorHead:   s0,
		}
	case '>':
		if readOnly {
			return VimResult{Consumed: true}
		}
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: s0, CursorHead: s1, EditorCmd: "indent"}
	case '<':
		if readOnly {
			return VimResult{Consumed: true}
		}
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: s0, CursorHead: s1, EditorCmd: "outdent"}
	}
	return VimResult{Consumed: true}
}

// findVimCaseInsensitiveOffsets locates all case-insensitive matches of pattern inside text,
// returning exact UTF-8 byte offsets in the original text (safe when Unicode ToLower changes byte length).
func findVimCaseInsensitiveOffsets(text, pattern string) []int {
	patRunes := []rune(strings.ToLower(pattern))
	if len(patRunes) == 0 || text == "" {
		return nil
	}
	type runePos struct {
		low rune
		off int
	}
	var seq []runePos
	seq = make([]runePos, 0, len(text))
	for off, r := range text {
		seq = append(seq, runePos{low: unicode.ToLower(r), off: off})
	}
	pLen := len(patRunes)
	if len(seq) < pLen {
		return nil
	}
	var hits []int
	for i := 0; i <= len(seq)-pLen; i++ {
		ok := true
		for j := 0; j < pLen; j++ {
			if seq[i+j].low != patRunes[j] {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, seq[i].off)
		}
	}
	return hits
}

func (v *VimState) runSearch(text string, head int, pattern string, backward bool) VimResult {
	if pattern == "" || text == "" {
		return VimResult{Consumed: true}
	}
	hits := findVimCaseInsensitiveOffsets(text, pattern)
	if len(hits) == 0 {
		return VimResult{Consumed: true, StatusMsg: "Pattern not found: " + pattern}
	}
	if !backward {
		for _, pos := range hits {
			if pos > head {
				return VimResult{Consumed: true, SetCursor: true, CursorAnchor: pos, CursorHead: pos, SearchQuery: pattern}
			}
		}
		pos := hits[0]
		return VimResult{Consumed: true, SetCursor: true, CursorAnchor: pos, CursorHead: pos, SearchQuery: pattern}
	}
	for i := len(hits) - 1; i >= 0; i-- {
		if hits[i] < head {
			pos := hits[i]
			return VimResult{Consumed: true, SetCursor: true, CursorAnchor: pos, CursorHead: pos, SearchQuery: pattern, SearchBack: true}
		}
	}
	pos := hits[len(hits)-1]
	return VimResult{Consumed: true, SetCursor: true, CursorAnchor: pos, CursorHead: pos, SearchQuery: pattern, SearchBack: true}
}

// --- Vim Pure-Go Buffer Geometry Helpers ---

func vimLineStart(text string, off int) int {
	if off <= 0 {
		return 0
	}
	if off > len(text) {
		off = len(text)
	}
	if idx := strings.LastIndexByte(text[:off], '\n'); idx >= 0 {
		return idx + 1
	}
	return 0
}

func vimLineEnd(text string, off int) int {
	if off < 0 {
		off = 0
	}
	if off >= len(text) {
		return len(text)
	}
	if idx := strings.IndexByte(text[off:], '\n'); idx >= 0 {
		end := off + idx
		if end > off && text[end-1] == '\r' {
			end--
		}
		return end
	}
	return len(text)
}

func vimLineEndWithNL(text string, off int) int {
	if off >= len(text) {
		return len(text)
	}
	if idx := strings.IndexByte(text[off:], '\n'); idx >= 0 {
		return off + idx + 1
	}
	return len(text)
}

func vimFirstNonBlank(text string, off int) int {
	ls := vimLineStart(text, off)
	le := vimLineEnd(text, off)
	for ls < le && (text[ls] == ' ' || text[ls] == '\t') {
		ls++
	}
	return ls
}

func vimLeadingIndent(text string, ls int) string {
	le := vimLineEnd(text, ls)
	i := ls
	for i < le && (text[i] == ' ' || text[i] == '\t') {
		i++
	}
	return text[ls:i]
}

func vimOffsetOfLine(text string, line1 int) int {
	if line1 <= 1 {
		return 0
	}
	cur := 1
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			cur++
			if cur == line1 {
				return i + 1
			}
		}
	}
	return vimLineStart(text, max(0, len(text)-1))
}

func vimMoveLeft(text string, off, cnt int) int {
	ls := vimLineStart(text, off)
	cur := off
	for i := 0; i < cnt && cur > ls; i++ {
		_, sz := utf8.DecodeLastRuneInString(text[:cur])
		cur -= sz
	}
	return cur
}

func vimMoveRight(text string, off, cnt int) int {
	le := vimLineEnd(text, off)
	cur := off
	for i := 0; i < cnt && cur < le; i++ {
		_, sz := utf8.DecodeRuneInString(text[cur:])
		if cur+sz > le {
			break
		}
		cur += sz
	}
	return cur
}

func vimMoveVert(text string, off, delta int) int {
	ls := vimLineStart(text, off)
	colRunes := utf8.RuneCountInString(text[ls:off])
	curLS := ls
	if delta > 0 {
		for i := 0; i < delta; i++ {
			next := vimLineEndWithNL(text, curLS)
			if next >= len(text) {
				break
			}
			curLS = next
		}
	} else {
		for i := 0; i < -delta && curLS > 0; i++ {
			curLS = vimLineStart(text, curLS-1)
		}
	}
	curLE := vimLineEnd(text, curLS)
	pos := curLS
	for i := 0; i < colRunes && pos < curLE; i++ {
		_, sz := utf8.DecodeRuneInString(text[pos:])
		pos += sz
	}
	return pos
}

func vimCharClass(r rune) int {
	if unicode.IsSpace(r) {
		return 0
	}
	if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
		return 1
	}
	return 2
}

func vimWordForward(text string, off, cnt int) int {
	cur := off
	for step := 0; step < cnt && cur < len(text); step++ {
		r, sz := utf8.DecodeRuneInString(text[cur:])
		cls := vimCharClass(r)
		for cur < len(text) {
			nr, nsz := utf8.DecodeRuneInString(text[cur:])
			if vimCharClass(nr) != cls {
				break
			}
			cur += nsz
		}
		for cur < len(text) {
			nr, nsz := utf8.DecodeRuneInString(text[cur:])
			if vimCharClass(nr) != 0 {
				break
			}
			cur += nsz
		}
		_ = sz
	}
	return cur
}

func vimWordBackward(text string, off, cnt int) int {
	cur := off
	for step := 0; step < cnt && cur > 0; step++ {
		for cur > 0 {
			pr, psz := utf8.DecodeLastRuneInString(text[:cur])
			if vimCharClass(pr) != 0 {
				break
			}
			cur -= psz
		}
		if cur == 0 {
			break
		}
		pr, _ := utf8.DecodeLastRuneInString(text[:cur])
		cls := vimCharClass(pr)
		for cur > 0 {
			nr, nsz := utf8.DecodeLastRuneInString(text[:cur])
			if vimCharClass(nr) != cls {
				break
			}
			cur -= nsz
		}
	}
	return cur
}

func vimWordEnd(text string, off, cnt int) int {
	cur := off
	for step := 0; step < cnt && cur < len(text); step++ {
		_, sz := utf8.DecodeRuneInString(text[cur:])
		cur += sz
		for cur < len(text) {
			nr, nsz := utf8.DecodeRuneInString(text[cur:])
			if vimCharClass(nr) != 0 {
				break
			}
			cur += nsz
		}
		if cur >= len(text) {
			return len(text)
		}
		r, _ := utf8.DecodeRuneInString(text[cur:])
		cls := vimCharClass(r)
		lastStart := cur
		for cur < len(text) {
			nr, nsz := utf8.DecodeRuneInString(text[cur:])
			if vimCharClass(nr) != cls {
				break
			}
			lastStart = cur
			cur += nsz
		}
		cur = lastStart
	}
	return cur
}

func vimParagraphMove(text string, off, delta int) int {
	curLS := vimLineStart(text, off)
	if delta > 0 {
		for step := 0; step < delta; step++ {
			passedContent := false
			for {
				next := vimLineEndWithNL(text, curLS)
				if next >= len(text) {
					return len(text)
				}
				curLS = next
				blank := strings.TrimSpace(text[curLS:vimLineEnd(text, curLS)]) == ""
				if !blank {
					passedContent = true
				} else if passedContent {
					break
				}
			}
		}
		return curLS
	}
	for step := 0; step < -delta && curLS > 0; step++ {
		passedContent := false
		for curLS > 0 {
			curLS = vimLineStart(text, curLS-1)
			blank := strings.TrimSpace(text[curLS:vimLineEnd(text, curLS)]) == ""
			if !blank {
				passedContent = true
			} else if passedContent {
				break
			}
		}
	}
	return curLS
}

func vimLinesSpan(text string, off, cnt int) (int, int) {
	s0 := vimLineStart(text, off)
	s1 := s0
	for i := 0; i < cnt && s1 < len(text); i++ {
		s1 = vimLineEndWithNL(text, s1)
	}
	return s0, s1
}

func invertVimFindKind(k byte) byte {
	switch k {
	case 'f':
		return 'F'
	case 'F':
		return 'f'
	case 't':
		return 'T'
	case 'T':
		return 't'
	default:
		return k
	}
}

func vimFindCharInLine(text string, off int, kind byte, target rune, cnt int) (int, bool) {
	ls := vimLineStart(text, off)
	le := vimLineEnd(text, off)
	if kind == 'f' || kind == 't' {
		pos := off
		if pos < le {
			_, sz := utf8.DecodeRuneInString(text[pos:])
			pos += sz
		}
		found := 0
		for pos < le {
			r, sz := utf8.DecodeRuneInString(text[pos:])
			if r == target {
				found++
				if found == cnt {
					if kind == 't' && pos > off {
						_, psz := utf8.DecodeLastRuneInString(text[:pos])
						return pos - psz, true
					}
					return pos, true
				}
			}
			pos += sz
		}
		return off, false
	}
	pos := off
	found := 0
	for pos > ls {
		r, sz := utf8.DecodeLastRuneInString(text[:pos])
		pos -= sz
		if r == target {
			found++
			if found == cnt {
				if kind == 'T' && pos+sz <= le {
					return pos + sz, true
				}
				return pos, true
			}
		}
	}
	return off, false
}

func vimTextObjectRange(text string, off int, obj rune, around bool) (int, int, bool) {
	if obj == 'w' || obj == 'W' {
		_, s0, s1 := ExtractWordAtOffset(text, off)
		if s1 <= s0 {
			return 0, 0, false
		}
		if around {
			for s1 < len(text) && (text[s1] == ' ' || text[s1] == '\t') {
				s1++
			}
		}
		return s0, s1, true
	}
	// 成对引号
	if obj == '"' || obj == '\'' || obj == '`' {
		ls := vimLineStart(text, off)
		le := vimLineEnd(text, off)
		q := byte(obj)
		left := strings.LastIndexByte(text[ls:off], q)
		if left >= 0 {
			left += ls
		} else {
			rel := strings.IndexByte(text[off:le], q)
			if rel < 0 {
				return 0, 0, false
			}
			left = off + rel
		}
		rightRel := strings.IndexByte(text[left+1:le], q)
		if rightRel < 0 {
			return 0, 0, false
		}
		right := left + 1 + rightRel
		if around {
			return left, right + 1, true
		}
		return left + 1, right, true
	}
	// 成对括号
	var openB, closeB byte
	switch obj {
	case '(', ')', 'b':
		openB, closeB = '(', ')'
	case '{', '}', 'B':
		openB, closeB = '{', '}'
	case '[', ']':
		openB, closeB = '[', ']'
	case '<', '>':
		openB, closeB = '<', '>'
	default:
		return 0, 0, false
	}
	depth := 0
	left := -1
	for i := min(off, len(text)-1); i >= 0; i-- {
		if text[i] == closeB && i < off {
			depth++
		} else if text[i] == openB {
			if depth == 0 {
				left = i
				break
			}
			depth--
		}
	}
	if left < 0 {
		return 0, 0, false
	}
	depth = 0
	right := -1
	for i := left + 1; i < len(text); i++ {
		if text[i] == openB {
			depth++
		} else if text[i] == closeB {
			if depth == 0 {
				right = i
				break
			}
			depth--
		}
	}
	if right < 0 {
		return 0, 0, false
	}
	if around {
		return left, right + 1, true
	}
	return left + 1, right, true
}
