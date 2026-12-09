package vt

import (
	"sort"
	"unsafe"
)

const optSemanticPrompt = 42

// semanticPrompt is GhosttyTerminalSemanticPrompt, checked against the DLL ABI.
type semanticPrompt struct {
	size               uintptr
	kind, promptKind   int32
	hasExitCode        bool
	exitCode           int32
	command, errorText cString
}

type promptMark struct {
	ref      uintptr
	executed bool
}

type promptNavigation struct {
	marks  []promptMark
	index  int
	active bool
	offset uint64
	bottom bool
}

func (t *Terminal) freePromptMarks() {
	for _, mark := range t.prompts.marks {
		call(fnTrackedGridRefFree, mark.ref)
	}
	t.prompts = promptNavigation{}
}

func promptPoint(ref uintptr) (int, bool) {
	var p struct {
		x, pad uint16
		y      uint32
	}
	if ref == 0 || !ok(call(fnTrackedGridRefPoint, ref, pointScreen, uintptr(unsafe.Pointer(&p)))) {
		return 0, false
	}
	return int(p.y), true
}

func promptRow(ref uintptr) (int, bool) {
	rowPos, valid := promptPoint(ref)
	if !valid {
		return 0, false
	}
	refSnapshot := GridRef{size: unsafe.Sizeof(GridRef{})}
	if !ok(call(fnTrackedGridRefSnapshot, ref, uintptr(unsafe.Pointer(&refSnapshot)))) {
		return 0, false
	}
	var row uint64
	var kind RowPrompt
	if !ok(call(fnGridRefRow, uintptr(unsafe.Pointer(&refSnapshot)), uintptr(unsafe.Pointer(&row)))) ||
		!ok(call(fnRowData, uintptr(row), rowDataSemanticPrompt, uintptr(unsafe.Pointer(&kind)))) || kind == NoPrompt {
		return 0, false
	}
	return rowPos, true
}

func (t *Terminal) prunePromptMarks() {
	n := &t.prompts
	i := 0
	for i < len(n.marks) {
		if _, ok := promptRow(n.marks[i].ref); ok {
			break
		}
		call(fnTrackedGridRefFree, n.marks[i].ref)
		n.marks[i] = promptMark{}
		i++
	}
	if i > 0 {
		n.marks = n.marks[i:]
		n.index -= i
		if n.index < 0 {
			n.active = false
		}
	}
}

func (t *Terminal) semanticPrompt(event *semanticPrompt) {
	if t.AltScreen() {
		return
	}
	n := &t.prompts
	switch event.kind {
	case 1: // OSC 133 A/P, primary prompt only; continuation and right prompts aren't commands.
		if event.promptKind != 0 {
			return
		}
		t.prunePromptMarks()
		_, y := t.Cursor()
		row := t.ScrollbackRows() + y
		// A redraw on the same row replaces the old prompt; moving the cursor
		// back into the active grid also invalidates overwritten later marks.
		for len(n.marks) > 0 {
			last := n.marks[len(n.marks)-1]
			lastRow, valid := promptRow(last.ref)
			if valid && lastRow < row {
				break
			}
			call(fnTrackedGridRefFree, last.ref)
			n.marks = n.marks[:len(n.marks)-1]
		}
		var ref uintptr
		p := point{tag: 0, y: uint32(y)} // active screen, independent of the viewport
		if terminalGridRefTrack(t.h, p, &ref) == 0 {
			n.marks = append(n.marks, promptMark{ref: ref})
		}
		n.active = false
	case 3: // OSC 133 C: this prompt now has a command, including commands without supplied text.
		if len(n.marks) > 0 {
			n.marks[len(n.marks)-1].executed = true
		}
	}
}

func (t *Terminal) ResetPromptNavigation() { t.prompts.active = false }

func (t *Terminal) JumpPrompt(direction int) bool {
	if direction == 0 || t.AltScreen() {
		return false
	}
	t.prunePromptMarks()
	n := &t.prompts
	if len(n.marks) == 0 {
		return false
	}
	sb := t.Scrollbar()
	bottom := t.AtBottom()
	if n.active && (n.offset != sb.Offset || n.bottom != bottom) {
		n.active = false
	}
	step := 1
	if direction < 0 {
		step = -1
	}
	idx := n.index + step
	if !n.active {
		if bottom {
			idx = len(n.marks)
			if step < 0 {
				idx--
			}
		} else {
			idx = sort.Search(len(n.marks), func(i int) bool {
				row, valid := promptPoint(n.marks[i].ref)
				return valid && row >= int(sb.Offset)
			})
			if step < 0 {
				idx--
			} else if idx < len(n.marks) {
				if row, valid := promptRow(n.marks[idx].ref); valid && row == int(sb.Offset) {
					idx++
				}
			}
		}
	}
	for idx >= 0 && idx < len(n.marks) {
		mark := n.marks[idx]
		if row, valid := promptRow(mark.ref); valid && mark.executed {
			t.ScrollToRow(row)
			n.index, n.active = idx, true
			n.offset, n.bottom = t.Scrollbar().Offset, t.AtBottom()
			return true
		}
		idx += step
	}
	if step > 0 {
		t.ScrollToBottom()
		n.active = false
		return true
	}
	// At the oldest command, repeated Up stays put instead of reaching the shell.
	return n.active
}
