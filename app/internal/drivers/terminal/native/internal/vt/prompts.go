package vt

import (
	"sort"
	"strings"
	"time"
	"unsafe"

	termkit "agent_deck/internal/drivers/terminal/kit"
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

// PromptAnchor describes one tracked command block in the terminal scrollback.
type PromptAnchor struct {
	ID          uint64
	Row         int
	EndRow      int // -1 when still running or end row unavailable
	Command     string
	PromptLine  string
	Suppressed  bool
	Running     bool
	HasExitCode bool
	ExitCode    int
	StartedAt   time.Time
	FinishedAt  time.Time
	Synthetic   bool
}

type explicitCmd struct {
	text       string
	suppressed bool
}

type promptMark struct {
	id          uint64
	ref         uintptr
	inputRef    uintptr
	endRef      uintptr
	executed    bool
	finished    bool
	suppressed  bool
	hasExitCode bool
	exitCode    int32
	command     string
	startedAt   time.Time
	finishedAt  time.Time
	synthetic   bool
}

func freeMarkRefs(m *promptMark) {
	if m.ref != 0 {
		call(fnTrackedGridRefFree, m.ref)
		m.ref = 0
	}
	if m.inputRef != 0 {
		call(fnTrackedGridRefFree, m.inputRef)
		m.inputRef = 0
	}
	if m.endRef != 0 {
		call(fnTrackedGridRefFree, m.endRef)
		m.endRef = 0
	}
}

type promptNavigation struct {
	marks              []promptMark
	hasPendingExplicit bool
	pendingExplicit    explicitCmd
	nextID             uint64
	gen                uint64
	hasNative          bool
	index              int
	active             bool
	offset             uint64
	bottom             bool
}

func (t *Terminal) freePromptMarks() {
	for i := range t.prompts.marks {
		freeMarkRefs(&t.prompts.marks[i])
	}
	t.prompts = promptNavigation{}
}

func promptPointXY(ref uintptr) (int, int, bool) {
	var p struct {
		x, pad uint16
		y      uint32
	}
	if ref == 0 || !ok(call(fnTrackedGridRefPoint, ref, pointScreen, uintptr(unsafe.Pointer(&p)))) {
		return 0, 0, false
	}
	return int(p.x), int(p.y), true
}

func promptPoint(ref uintptr) (int, bool) {
	_, y, valid := promptPointXY(ref)
	return y, valid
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

func markRow(m promptMark) (int, bool) {
	if m.synthetic {
		return promptPoint(m.ref)
	}
	return promptRow(m.ref)
}

func (t *Terminal) prunePromptMarks() {
	n := &t.prompts
	i := 0
	for i < len(n.marks) {
		if _, ok := markRow(n.marks[i]); ok {
			break
		}
		freeMarkRefs(&n.marks[i])
		n.marks[i] = promptMark{}
		i++
	}
	if i > 0 {
		n.marks = n.marks[i:]
		n.index -= i
		if n.index < 0 {
			n.active = false
		}
		n.gen++
	}
}

// QueueExplicitCommand records the latest command string reported by OSC 633;E
// for the current prompt cycle, replacing any unpaired previous report.
func (t *Terminal) QueueExplicitCommand(cmd string, suppressed bool) {
	n := &t.prompts
	n.hasPendingExplicit = true
	n.pendingExplicit = explicitCmd{
		text:       cmd,
		suppressed: suppressed,
	}
}

// HasSemanticPrompts reports whether the shell has emitted native OSC 133 marks.
func (t *Terminal) HasSemanticPrompts() bool {
	return t.prompts.hasNative
}

// PromptAnchorGen returns a monotonic revision counter for tracked command anchors.
func (t *Terminal) PromptAnchorGen() uint64 {
	return t.prompts.gen
}

func (t *Terminal) screenCellAt(x, screenRow int) (GridRef, bool) {
	if x < 0 || screenRow < 0 {
		return GridRef{}, false
	}
	ref := GridRef{size: unsafe.Sizeof(GridRef{})}
	p := point{tag: pointScreen, x: uint16(min(x, 0xFFFF)), y: uint32(screenRow)}
	return ref, terminalGridRef(t.h, p, &ref) == 0
}

func (t *Terminal) screenRowText(screenRow, startCol int) (string, bool) {
	cols, _ := t.Size()
	if cols <= 0 || screenRow < 0 || startCol >= cols {
		return "", false
	}
	if startCol < 0 {
		startCol = 0
	}
	var sb strings.Builder
	var buf [16]uint32
	wrapped := false
	if firstRef, found := t.screenCellAt(0, screenRow); found {
		var row uint64
		if ok(call(fnGridRefRow, uintptr(unsafe.Pointer(&firstRef)), uintptr(unsafe.Pointer(&row)))) {
			var w bool
			if ok(call(fnRowData, uintptr(row), rowDataWrap, uintptr(unsafe.Pointer(&w)))) {
				wrapped = w
			}
		}
	}
	for x := startCol; x < cols; x++ {
		ref, found := t.screenCellAt(x, screenRow)
		if !found {
			break
		}
		var raw uint64
		if ok(call(fnGridRefCell, uintptr(unsafe.Pointer(&ref)), uintptr(unsafe.Pointer(&raw)))) {
			if w := Wide(cell.wide.of(raw)); w == SpacerTail || w == SpacerHead {
				continue
			}
			if tag := cell.tag.of(raw); tag != 1 {
				r := ' '
				if tag == 0 && cell.codepoint.of(raw) != 0 {
					r = rune(cell.codepoint.of(raw))
				}
				sb.WriteRune(r)
				continue
			}
		}
		var n uintptr
		if !ok(call(fnGridRefGraphemes, uintptr(unsafe.Pointer(&ref)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))) || n == 0 {
			sb.WriteByte(' ')
			continue
		}
		for _, r := range buf[:n] {
			sb.WriteRune(rune(r))
		}
	}
	if wrapped {
		return sb.String(), true
	}
	return strings.TrimRight(sb.String(), " \t"), false
}

func (t *Terminal) readCommandLines(startRow, startCol, maxRow int) string {
	if startRow < 0 {
		return ""
	}
	if maxRow < startRow {
		maxRow = startRow
	}
	if maxRow-startRow > 8 {
		maxRow = startRow + 8
	}
	var out strings.Builder
	prevWrapped := false
	for r := startRow; r <= maxRow; r++ {
		col := 0
		if r == startRow {
			col = startCol
		}
		line, wrapped := t.screenRowText(r, col)
		if out.Len() > 0 && line != "" && !prevWrapped {
			out.WriteByte('\n')
		}
		out.WriteString(line)
		prevWrapped = wrapped
		if !wrapped && r >= maxRow {
			break
		}
	}
	return strings.TrimRight(out.String(), " \t\r\n")
}

func (m *promptMark) setCommand(cmd string, suppressed bool) {
	m.suppressed = suppressed || strings.TrimLeft(cmd, " \t") != cmd
	if m.suppressed {
		m.command = ""
		return
	}
	m.command = strings.TrimSpace(cmd)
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
		// New primary prompt invalidates any unpaired OSC 633;E from an aborted earlier prompt.
		n.hasPendingExplicit = false
		n.pendingExplicit = explicitCmd{}
		if !n.hasNative {
			// Native OSC 133 supersedes any earlier heuristic anchors.
			for i := range n.marks {
				freeMarkRefs(&n.marks[i])
			}
			n.marks = nil
			n.hasNative = true
			n.active = false
		}
		t.prunePromptMarks()
		_, y := t.Cursor()
		row := t.ScrollbackRows() + y
		// If the previous executed command never received an explicit OSC 133;D, close it now.
		if len(n.marks) > 0 {
			prev := &n.marks[len(n.marks)-1]
			if prev.executed && !prev.finished {
				if prevRow, ok := promptRow(prev.ref); ok && prevRow < row {
					prev.finished = true
					prev.finishedAt = time.Now()
					var endRef uintptr
					if terminalGridRefTrack(t.h, point{tag: 0, y: uint32(y)}, &endRef) == 0 {
						prev.endRef = endRef
					}
				}
			}
		}
		// A redraw on the same row replaces the old prompt; moving the cursor
		// back into the active grid also invalidates overwritten later marks.
		for len(n.marks) > 0 {
			last := &n.marks[len(n.marks)-1]
			lastRow, valid := promptRow(last.ref)
			if valid && lastRow < row {
				break
			}
			freeMarkRefs(last)
			n.marks = n.marks[:len(n.marks)-1]
		}
		var ref uintptr
		p := point{tag: 0, y: uint32(y)} // active screen, independent of the viewport
		if terminalGridRefTrack(t.h, p, &ref) == 0 {
			n.nextID++
			n.marks = append(n.marks, promptMark{id: n.nextID, ref: ref})
			n.gen++
		}
		n.active = false

	case 2: // OSC 133 B: command input start (after prompt text).
		n.hasPendingExplicit = false
		n.pendingExplicit = explicitCmd{}
		if len(n.marks) == 0 {
			return
		}
		last := &n.marks[len(n.marks)-1]
		if last.executed {
			return
		}
		x, y := t.Cursor()
		var inRef uintptr
		p := point{tag: 0, x: uint16(max(0, min(x, 0xFFFF))), y: uint32(y)}
		if terminalGridRefTrack(t.h, p, &inRef) == 0 {
			if last.inputRef != 0 {
				call(fnTrackedGridRefFree, last.inputRef)
			}
			last.inputRef = inRef
		}

	case 3: // OSC 133 C: this prompt now has a command, including commands without supplied text.
		if len(n.marks) == 0 {
			return
		}
		last := &n.marks[len(n.marks)-1]
		last.executed = true
		last.finished = false
		last.startedAt = time.Now()

		var explicit explicitCmd
		hasExplicit := n.hasPendingExplicit
		if hasExplicit {
			explicit = n.pendingExplicit
			n.hasPendingExplicit = false
			n.pendingExplicit = explicitCmd{}
		}

		// 显式命令及隐私标记优先，不从屏幕二次采集。
		if hasExplicit {
			last.setCommand(explicit.text, explicit.suppressed)
		} else if event.command.len > 0 && event.command.ptr != 0 {
			last.setCommand(goString(event.command.ptr, event.command.len), false)
		} else {
			_, curY := t.Cursor()
			endRow := t.ScrollbackRows() + curY
			if inCol, inRow, ok := promptPointXY(last.inputRef); ok {
				last.setCommand(t.readCommandLines(inRow, inCol, endRow), endRow-inRow > 8)
			} else if pRow, ok := promptRow(last.ref); ok {
				cmd, known := termkit.CommandAfterPrompt(t.readCommandLines(pRow, 0, endRow))
				last.setCommand(cmd, !known || endRow-pRow > 8)
			} else {
				last.setCommand("", true)
			}
		}
		n.gen++

	case 4: // OSC 133 D: command finished, optionally carrying an exit code.
		_, y := t.Cursor()
		for i := len(n.marks) - 1; i >= 0; i-- {
			m := &n.marks[i]
			if !m.executed {
				continue
			}
			if !m.finished {
				m.finished = true
				m.finishedAt = time.Now()
				m.hasExitCode = event.hasExitCode
				m.exitCode = event.exitCode
				if m.endRef != 0 {
					call(fnTrackedGridRefFree, m.endRef)
					m.endRef = 0
				}
				var endRef uintptr
				if terminalGridRefTrack(t.h, point{tag: 0, y: uint32(y)}, &endRef) == 0 {
					m.endRef = endRef
				}
				n.gen++
			}
			break
		}
	}
}

// RecordHeuristicCommand captures a fallback anchor when a shell does not emit OSC 133 (e.g. cmd.exe).
func (t *Terminal) RecordHeuristicCommand() bool {
	if t.AltScreen() || t.prompts.hasNative {
		return false
	}
	t.prunePromptMarks()
	_, y := t.Cursor()
	sbLen := t.ScrollbackRows()
	screenRow := sbLen + y

	// Walk back across soft-wrapped rows so multi-line commands capture their full text and start row.
	startRow := screenRow
	for steps := 0; steps < 8 && startRow > 0; steps++ {
		_, prevWrapped := t.screenRowText(startRow-1, 0)
		if !prevWrapped {
			break
		}
		startRow--
	}

	rawLine := t.readCommandLines(startRow, 0, screenRow)
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return false
	}
	cmd, known := termkit.CommandAfterPrompt(rawLine)
	if known && strings.TrimSpace(cmd) == "" {
		return false
	}
	// If the line is just a bare prompt with no command typed after it, skip.
	if !known && strings.ContainsAny(trimmed[len(trimmed)-1:], ">$#%") {
		return false
	}
	if startRow > 0 && screenRow-startRow == 8 {
		_, continued := t.screenRowText(startRow-1, 0)
		known = known && !continued
	}

	n := &t.prompts
	now := time.Now()
	if len(n.marks) > 0 {
		prev := &n.marks[len(n.marks)-1]
		if prevRow, ok := promptPoint(prev.ref); ok && prevRow == startRow {
			return false
		}
		if prev.executed && !prev.finished {
			prev.finished = true
			prev.finishedAt = now
			var endRef uintptr
			if terminalGridRefTrack(t.h, point{tag: pointScreen, y: uint32(startRow)}, &endRef) == 0 {
				prev.endRef = endRef
			}
		}
	}
	var ref uintptr
	if terminalGridRefTrack(t.h, point{tag: pointScreen, y: uint32(startRow)}, &ref) != 0 {
		return false
	}
	n.nextID++
	mark := promptMark{id: n.nextID, ref: ref, executed: true, startedAt: now, synthetic: true}
	mark.setCommand(cmd, !known)
	n.marks = append(n.marks, mark)
	n.gen++
	return true
}

// PromptAnchors returns all executed command anchors still alive in scrollback, ordered oldest to newest.
func (t *Terminal) PromptAnchors() []PromptAnchor {
	if t.AltScreen() {
		return nil
	}
	t.prunePromptMarks()
	n := &t.prompts
	if len(n.marks) == 0 {
		return nil
	}
	out := make([]PromptAnchor, 0, len(n.marks))
	for _, m := range n.marks {
		if !m.executed {
			continue
		}
		row, ok := markRow(m)
		if !ok {
			continue
		}
		endRow := -1
		if m.finished && m.endRef != 0 {
			if er, eok := promptPoint(m.endRef); eok {
				endRow = er
			}
		}
		out = append(out, PromptAnchor{
			ID:          m.id,
			Row:         row,
			EndRow:      endRow,
			Command:     m.command,
			Suppressed:  m.suppressed,
			Running:     !m.finished,
			HasExitCode: m.hasExitCode,
			ExitCode:    int(m.exitCode),
			StartedAt:   m.startedAt,
			FinishedAt:  m.finishedAt,
			Synthetic:   m.synthetic,
		})
	}
	return out
}

// StickyAnchorAt returns the command anchor that owns the top of the viewport at offset,
// along with the total count of executed anchors in scrollback.
// It returns ok=false when the command's own prompt row is still visible (row >= offset)
// or when the viewport has scrolled past a finished command's end row.
func (t *Terminal) StickyAnchorAt(offset int) (PromptAnchor, int, bool) {
	if t.AltScreen() || offset <= 0 {
		return PromptAnchor{}, 0, false
	}
	t.prunePromptMarks()
	n := &t.prompts
	if len(n.marks) == 0 {
		return PromptAnchor{}, 0, false
	}
	totalExec := 0
	for _, m := range n.marks {
		if m.executed {
			totalExec++
		}
	}
	if totalExec == 0 {
		return PromptAnchor{}, 0, false
	}
	// Binary search the first mark whose row >= offset; the sticky candidate is right before it.
	idx := sort.Search(len(n.marks), func(i int) bool {
		row, valid := promptPoint(n.marks[i].ref)
		return valid && row >= offset
	})
	for i := idx - 1; i >= 0; i-- {
		m := n.marks[i]
		if !m.executed {
			continue
		}
		row, ok := markRow(m)
		if !ok || row >= offset {
			continue
		}
		endRow := -1
		if m.finished && m.endRef != 0 {
			if er, eok := promptPoint(m.endRef); eok {
				endRow = er
			}
		}
		if m.finished && endRow >= 0 && offset >= endRow {
			return PromptAnchor{}, totalExec, false
		}
		return PromptAnchor{
			ID:          m.id,
			Row:         row,
			EndRow:      endRow,
			Command:     m.command,
			Suppressed:  m.suppressed,
			Running:     !m.finished,
			HasExitCode: m.hasExitCode,
			ExitCode:    int(m.exitCode),
			StartedAt:   m.startedAt,
			FinishedAt:  m.finishedAt,
			Synthetic:   m.synthetic,
		}, totalExec, true
	}
	return PromptAnchor{}, totalExec, false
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
				if row, valid := markRow(n.marks[idx]); valid && row == int(sb.Offset) {
					idx++
				}
			}
		}
	}
	for idx >= 0 && idx < len(n.marks) {
		mark := n.marks[idx]
		if row, valid := markRow(mark); valid && mark.executed {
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
