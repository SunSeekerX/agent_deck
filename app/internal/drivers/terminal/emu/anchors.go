package termemu

import (
	"sort"
	"strings"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	uv "github.com/charmbracelet/ultraviolet"
)

const maxSSHCommandAnchors = 200

// CommandAnchor describes one executed command anchored in the SSH emulator scrollback.
type CommandAnchor struct {
	ID         uint64
	Row        int
	Command    string
	PromptLine string
	Suppressed bool
	StartedAt  time.Time
}

func (s *Session) readAbsRowLocked(absRow, sbLen, cols int) (rawText string, filledWidth int) {
	var sb strings.Builder
	for x := 0; x < cols; x++ {
		var c *uv.Cell
		if absRow < sbLen {
			c = s.emu.ScrollbackCellAt(x, s.sbSkip+absRow)
		} else {
			c = s.emu.CellAt(x, absRow-sbLen)
		}
		if c != nil && c.Content != "" {
			sb.WriteString(c.Content)
			x += max(1, c.Width) - 1
			if strings.TrimSpace(c.Content) != "" {
				filledWidth = x + 1
			}
		} else {
			sb.WriteByte(' ')
		}
	}
	return sb.String(), filledWidth
}

func (s *Session) recordCommandAnchorFromCursor() {
	if s == nil {
		return
	}
	s.emuMu.Lock()
	if s.emu == nil || s.emu.IsAltScreen() {
		s.emuMu.Unlock()
		return
	}
	sbLen := s.scrollbackLenLocked()
	pos := s.emu.CursorPosition()
	cols := s.emu.Width()
	curAbsRow := sbLen + pos.Y

	// Walk backwards across soft-wrapped physical lines until we reach the line holding the prompt
	// or a non-full-width preceding line, so long wrapped commands anchor at their true first row.
	startRow := curAbsRow
	curText, _ := s.readAbsRowLocked(startRow, sbLen, cols)
	rowTexts := []string{curText}
	_, known := termkit.CommandAfterPrompt(curText)
	for steps := 0; steps < 8 && startRow > 0 && !known; steps++ {
		prevText, prevFilled := s.readAbsRowLocked(startRow-1, sbLen, cols)
		if prevFilled < cols-1 {
			break
		}
		startRow--
		rowTexts = append(rowTexts, prevText)
		_, known = termkit.CommandAfterPrompt(prevText)
	}
	var joined strings.Builder
	for i := len(rowTexts) - 1; i >= 0; i-- {
		joined.WriteString(rowTexts[i])
	}
	rawLine := strings.TrimRight(joined.String(), " \t")
	cmd, known := termkit.CommandAfterPrompt(rawLine)
	if rawLine == "" || known && cmd == "" || !known && strings.ContainsAny(rawLine[len(rawLine)-1:], "$#>%") {
		s.emuMu.Unlock()
		return
	}
	suppressed := !known || strings.TrimLeft(cmd, " \t") != cmd
	safeCmd := ""
	if !suppressed {
		safeCmd = termkit.RedactSensitiveCommandDisplay(cmd)
	}

	s.mu.Lock()
	s.emuMu.Unlock()
	if len(s.anchors) > 0 && s.anchors[len(s.anchors)-1].Row == startRow {
		s.mu.Unlock()
		return
	}
	s.nextAnchorID++
	s.anchors = append(s.anchors, CommandAnchor{
		ID:         s.nextAnchorID,
		Row:        startRow,
		Command:    safeCmd,
		Suppressed: suppressed,
		StartedAt:  time.Now(),
	})
	if len(s.anchors) > maxSSHCommandAnchors {
		s.anchors = append([]CommandAnchor(nil), s.anchors[len(s.anchors)-maxSSHCommandAnchors:]...)
	}
	s.anchorGen++
	s.mu.Unlock()
}

func (s *Session) shiftAnchorsLocked(dropped int) {
	if dropped <= 0 || len(s.anchors) == 0 {
		return
	}
	kept := s.anchors[:0]
	for _, a := range s.anchors {
		a.Row -= dropped
		if a.Row >= 0 {
			kept = append(kept, a)
		}
	}
	clear(s.anchors[len(kept):])
	s.anchorGen++
	s.anchors = kept
}

func (s *Session) clearAnchorsLocked() {
	if len(s.anchors) > 0 {
		s.anchors = nil
		s.anchorGen++
	}
}

// CommandAnchors returns a snapshot of all live command anchors in this SSH session.
func (s *Session) CommandAnchors() []CommandAnchor {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.anchors) == 0 {
		return nil
	}
	out := make([]CommandAnchor, len(s.anchors))
	copy(out, s.anchors)
	return out
}

// AnchorGen returns the monotonic anchor mutation generation.
func (s *Session) AnchorGen() uint64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.anchorGen
}

// StickyCommandAtTop returns the command anchor owning the current top of the viewport.
func (s *Session) StickyCommandAtTop() (CommandAnchor, int, bool) {
	if s == nil {
		return CommandAnchor{}, 0, false
	}
	s.emuMu.Lock()
	if s.emu == nil || s.emu.IsAltScreen() {
		s.emuMu.Unlock()
		return CommandAnchor{}, 0, false
	}
	sbLen := s.scrollbackLenLocked()
	s.emuMu.Unlock()

	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.anchors) == 0 {
		return CommandAnchor{}, 0, false
	}
	viewTop := sbLen - s.scrollOffset
	if viewTop <= 0 {
		return CommandAnchor{}, len(s.anchors), false
	}
	idx := sort.Search(len(s.anchors), func(i int) bool {
		return s.anchors[i].Row >= viewTop
	})
	// When the top visible row is already an anchor's start row, don't pin the previous command over it.
	if idx < len(s.anchors) && s.anchors[idx].Row == viewTop {
		return CommandAnchor{}, len(s.anchors), false
	}
	if idx <= 0 {
		return CommandAnchor{}, len(s.anchors), false
	}
	return s.anchors[idx-1], len(s.anchors), true
}

// ScrollToAbsLineTop places absLine exactly at the first visible row of the viewport.
func (s *Session) ScrollToAbsLineTop(absLine int) {
	if s == nil {
		return
	}
	s.emuMu.Lock()
	if s.emu == nil || s.emu.IsAltScreen() {
		s.emuMu.Unlock()
		return
	}
	sbLen := s.scrollbackLenLocked()
	s.emuMu.Unlock()

	if absLine < 0 {
		absLine = 0
	}
	offset := sbLen - absLine
	if offset < 0 {
		offset = 0
	}
	if offset > sbLen {
		offset = sbLen
	}
	s.mu.Lock()
	s.scrollOffset = offset
	s.revision++
	s.mu.Unlock()
	s.markDirty()
}

// JumpCommandAnchor jumps to the previous (dir < 0) or next (dir > 0) tracked command anchor.
func (s *Session) JumpCommandAnchor(dir int) (int, bool) {
	if s == nil || dir == 0 {
		return 0, false
	}
	s.emuMu.Lock()
	if s.emu == nil || s.emu.IsAltScreen() {
		s.emuMu.Unlock()
		return 0, false
	}
	sbLen := s.scrollbackLenLocked()
	s.emuMu.Unlock()

	s.mu.RLock()
	if len(s.anchors) == 0 {
		s.mu.RUnlock()
		return 0, false
	}
	viewTop := sbLen - s.scrollOffset
	anchors := append([]CommandAnchor(nil), s.anchors...)
	s.mu.RUnlock()

	if dir < 0 {
		idx := sort.Search(len(anchors), func(i int) bool {
			return anchors[i].Row >= viewTop
		})
		if idx <= 0 {
			return 0, false
		}
		target := anchors[idx-1].Row
		s.ScrollToAbsLineTop(target)
		return target, true
	}
	idx := sort.Search(len(anchors), func(i int) bool {
		return anchors[i].Row > viewTop
	})
	if idx < len(anchors) {
		target := anchors[idx].Row
		s.ScrollToAbsLineTop(target)
		return target, true
	}
	s.ScrollToBottom()
	return sbLen, true
}
