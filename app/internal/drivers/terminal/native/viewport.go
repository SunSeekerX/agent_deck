package terminal

// SetResizePullBack controls whether growing the grid pulls rows out of history.
// A ConPTY-backed connection must disable this before its first resize.
func (t *Terminal) SetResizePullBack(enabled bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term != nil {
		t.term.SetResizePullBack(enabled)
	}
}

// ScrollPosition is a snapshot of the real VT viewport, in physical rows.
type ScrollPosition struct {
	Total, Offset, Height int
	AtBottom, AltScreen   bool
}

func (t *Terminal) ScrollPosition() ScrollPosition {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return ScrollPosition{AtBottom: true}
	}
	s := t.term.Scrollbar()
	return ScrollPosition{int(s.Total), int(s.Offset), int(s.Len), t.term.AtBottom(), t.term.AltScreen()}
}

// ScrollToBottom follows live output without serializing or searching history.
func (t *Terminal) ScrollToBottom() {
	t.mu.Lock()
	if t.term != nil {
		t.term.ResetPromptNavigation()
		t.term.ScrollToBottom()
		t.refreshHeldViewport()
	}
	t.mu.Unlock()
	t.redraw()
}

// JumpPrompt moves to a real OSC 133 command prompt: negative goes older,
// positive goes newer and past the last command returns to live output.
// It returns false for alternate screens and terminals without prompt marks.
func (t *Terminal) JumpPrompt(direction int) bool {
	t.mu.Lock()
	ok := t.term != nil && t.term.JumpPrompt(direction)
	if ok {
		t.endSearch()
		t.refreshHeldViewport()
	}
	t.mu.Unlock()
	if ok {
		t.redraw()
	}
	return ok
}

// A user scroll is immediate even while a program holds synchronized output.
// Refresh only the viewport snapshot, keeping the program's hold in effect.
func (t *Terminal) refreshHeldViewport() {
	t.rmu.Lock()
	if t.held && t.rs != nil {
		t.rs.Update(t.term)
	}
	t.rmu.Unlock()
}

// SetConPTYCompatibility uses the Windows cursor/wrap and resize semantics for
// a connection backed by ConPTY. Other connections retain the normal VT rules.
func (t *Terminal) SetConPTYCompatibility(enabled bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term != nil {
		t.term.SetConPTYCompatibility(enabled)
	}
}
