package termkit

import (
	"bytes"
	"sync"
	"sync/atomic"
)

type pasteModeParseState uint8

const (
	pasteModeGround pasteModeParseState = iota
	pasteModeEsc
	pasteModeCSIStart
	pasteModeCSIPrivate
	pasteModeCSIBang
)

// PasteModeTracker 流式追踪终端输出中的粘贴协议模式，零堆分配、支持任意分片边界：
//   - DECSET/DECRST 2004（Bracketed Paste）：支持单参数（\x1b[?2004h）与多参数组合（如 \x1b[?1004;2004h）
//   - DECSET/DECRST 5522（Kitty Paste Events）：支持单参数与多参数组合
//   - DECSTR（\x1b[!p）与 RIS（\x1bc）：软/硬重置时自动清空两种粘贴模式
type PasteModeTracker struct {
	mu             sync.Mutex
	state          pasteModeParseState
	curParam       int
	hasDigit       bool
	paramOverflow  bool
	paramCount     int
	params         [16]int
	bracketedPaste atomic.Bool
	kittyPaste     atomic.Bool
}

// BracketedPaste 返回终端当前是否处于 XTERM Bracketed Paste 模式（DEC Private Mode 2004）。
func (t *PasteModeTracker) BracketedPaste() bool {
	if t == nil {
		return false
	}
	return t.bracketedPaste.Load()
}

// KittyPasteEvents 返回终端当前是否处于 Kitty Paste Events 模式（DEC Private Mode 5522）。
func (t *PasteModeTracker) KittyPasteEvents() bool {
	if t == nil {
		return false
	}
	return t.kittyPaste.Load()
}

// Reset 清空解析状态与所有已追踪粘贴模式（用于热重启 PTY 会话）。
func (t *PasteModeTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.state = pasteModeGround
	t.curParam = 0
	t.hasDigit = false
	t.paramOverflow = false
	t.paramCount = 0
	t.bracketedPaste.Store(false)
	t.kittyPaste.Store(false)
	t.mu.Unlock()
}

// Feed 喂入一段来自底层 PTY/ConPTY 的原始输出字节流，实时更新 2004/5522 模式状态。
func (t *PasteModeTracker) Feed(chunk []byte) {
	if t == nil || len(chunk) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	i := 0
	for i < len(chunk) {
		if t.state == pasteModeGround {
			esc := bytes.IndexByte(chunk[i:], 0x1b)
			if esc < 0 {
				return
			}
			i += esc + 1
			t.state = pasteModeEsc
			continue
		}

		b := chunk[i]
		i++
		switch t.state {
		case pasteModeEsc:
			switch b {
			case '[':
				t.state = pasteModeCSIStart
			case 'c':
				// RIS (ESC c): full terminal reset clears bracketed & kitty paste modes.
				t.bracketedPaste.Store(false)
				t.kittyPaste.Store(false)
				t.state = pasteModeGround
			case 0x1b:
				t.state = pasteModeEsc
			default:
				t.state = pasteModeGround
			}

		case pasteModeCSIStart:
			switch b {
			case '?':
				t.state = pasteModeCSIPrivate
				t.curParam = 0
				t.hasDigit = false
				t.paramOverflow = false
				t.paramCount = 0
			case '!':
				t.state = pasteModeCSIBang
			case 0x1b:
				t.state = pasteModeEsc
			default:
				t.state = pasteModeGround
			}

		case pasteModeCSIBang:
			if b == 'p' {
				// DECSTR (CSI ! p): soft terminal reset clears bracketed & kitty paste modes.
				t.bracketedPaste.Store(false)
				t.kittyPaste.Store(false)
				t.state = pasteModeGround
			} else if b == 0x1b {
				t.state = pasteModeEsc
			} else {
				t.state = pasteModeGround
			}

		case pasteModeCSIPrivate:
			switch {
			case b >= '0' && b <= '9':
				t.hasDigit = true
				if !t.paramOverflow {
					t.curParam = t.curParam*10 + int(b-'0')
					if t.curParam > 100000 {
						t.paramOverflow = true
					}
				}
			case b == ';':
				t.flushParam()
			case b == 'h' || b == 'l':
				t.flushParam()
				enable := b == 'h'
				for idx := 0; idx < t.paramCount; idx++ {
					switch t.params[idx] {
					case 2004:
						t.bracketedPaste.Store(enable)
					case 5522:
						t.kittyPaste.Store(enable)
					}
				}
				t.resetCSIParams()
				t.state = pasteModeGround
			case b == 0x1b:
				t.resetCSIParams()
				t.state = pasteModeEsc
			default:
				t.resetCSIParams()
				t.state = pasteModeGround
			}
		}
	}
}

func (t *PasteModeTracker) flushParam() {
	if t.hasDigit && !t.paramOverflow && t.paramCount < len(t.params) {
		t.params[t.paramCount] = t.curParam
		t.paramCount++
	}
	t.curParam = 0
	t.hasDigit = false
	t.paramOverflow = false
}

func (t *PasteModeTracker) resetCSIParams() {
	t.curParam = 0
	t.hasDigit = false
	t.paramOverflow = false
	t.paramCount = 0
}
