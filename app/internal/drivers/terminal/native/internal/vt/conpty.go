package vt

import (
	"bytes"
	"unsafe"
)

// ConPTY re-emits an absolute cursor position after a resize. Windows Terminal
// preserves delayed wrap when that position is unchanged; xterm clears it.
// Only this redundant CUP/HVP is suppressed. The native parser determines both
// ground state and pending wrap, including inside OSC/DCS and split UTF-8.
type conPTYState struct {
	enabled bool
	cup     [32]byte
	n       int
}

func (t *Terminal) SetConPTYCompatibility(enabled bool) {
	if !enabled && t.conPTY.n > 0 {
		t.writeRaw(t.conPTY.cup[:t.conPTY.n])
		t.conPTY.n = 0
	}
	t.conPTY.enabled = enabled
	t.SetResizePullBack(!enabled)
}

func (t *Terminal) writeRaw(p []byte) {
	if len(p) > 0 {
		call(fnTerminalVTWrite, t.h, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)))
	}
}

func (t *Terminal) pendingWrapAtGround() bool {
	var pending bool
	if t.get(dataCursorPendingWrap, unsafe.Pointer(&pending)) != nil || !pending {
		return false
	}
	var consumed uintptr
	return ok(call(fnTerminalVTWriteUntilGround, t.h, 0, 0, uintptr(unsafe.Pointer(&consumed))))
}

// cupEnd recognizes only a plain absolute row/column move, returning its end,
// or zero for a possible incomplete prefix, or -1 for another sequence.
func cupEnd(p []byte) int {
	if len(p) == 0 || p[0] != 0x1b {
		return -1
	}
	if len(p) == 1 {
		return 0
	}
	if p[1] != '[' {
		return -1
	}
	for i := 2; i < len(p); i++ {
		switch b := p[i]; {
		case b == 'H' || b == 'f':
			return i + 1
		case b == ';' || b >= '0' && b <= '9':
		default:
			return -1
		}
	}
	return 0
}

func (t *Terminal) redundantCUP(p []byte) bool {
	if !t.pendingWrapAtGround() || t.AltScreen() || t.Mode(ModeOrigin) {
		return false
	}
	row, col, value, field := 1, 1, 0, 0
	for _, b := range p[2 : len(p)-1] {
		if b == ';' {
			if field != 0 {
				return false
			}
			row, value, field = max(value, 1), 0, 1
		} else {
			value = value*10 + int(b-'0')
			if value > 65535 {
				return false
			}
		}
	}
	if field == 0 {
		row = max(value, 1)
	} else {
		col = max(value, 1)
	}
	x, y := t.Cursor()
	return col == x+1 && row == y+1
}

func (t *Terminal) writeConPTY(p []byte) {
	c := &t.conPTY
	if c.n > 0 {
		for len(p) > 0 && c.n < len(c.cup) {
			c.cup[c.n], c.n, p = p[0], c.n+1, p[1:]
			end := cupEnd(c.cup[:c.n])
			if end != 0 {
				if end < 0 || !t.redundantCUP(c.cup[:c.n]) {
					t.writeRaw(c.cup[:c.n])
				}
				c.n = 0
				break
			}
		}
		if c.n == len(c.cup) {
			t.writeRaw(c.cup[:c.n])
			c.n = 0
		}
		if c.n > 0 {
			return
		}
	}
	start := 0
	for scan := 0; scan < len(p); {
		i := bytes.IndexByte(p[scan:], 0x1b)
		if i < 0 {
			break
		}
		i += scan
		end := cupEnd(p[i:min(i+len(c.cup), len(p))])
		if end < 0 || end == 0 && len(p)-i >= len(c.cup) {
			scan = i + 1
			continue
		}
		t.writeRaw(p[start:i])
		if end == 0 {
			if t.pendingWrapAtGround() {
				c.n = copy(c.cup[:], p[i:])
			} else {
				t.writeRaw(p[i:])
			}
			return
		}
		if !t.redundantCUP(p[i : i+end]) {
			t.writeRaw(p[i : i+end])
		}
		start, scan = i+end, i+end
	}
	t.writeRaw(p[start:])
}
