package terminal

import (
	"strings"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native/internal/vt"
	"github.com/egoist/mygo/ui"
)

const anchorFlashDuration = 850 * time.Millisecond

// CommandAnchor describes one executed command tracked in the terminal scrollback.
type CommandAnchor struct {
	ID          uint64
	Row         int
	EndRow      int // -1 while running or when unavailable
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

// DisplayCommand returns a privacy-safe command label suitable for sticky scroll and anchor lists.
func (a CommandAnchor) DisplayCommand() string {
	if a.Suppressed {
		return ""
	}
	raw := strings.TrimSpace(a.Command)
	if raw == "" {
		raw = strings.TrimSpace(a.PromptLine)
	}
	return termkit.RedactSensitiveCommandDisplay(raw)
}

func convertPromptAnchor(a vt.PromptAnchor) CommandAnchor {
	cmd := ""
	promptLine := ""
	if !a.Suppressed {
		cmd = termkit.RedactSensitiveCommandDisplay(a.Command)
		promptLine = termkit.RedactSensitiveCommandDisplay(a.PromptLine)
	}
	return CommandAnchor{
		ID:          a.ID,
		Row:         a.Row,
		EndRow:      a.EndRow,
		Command:     cmd,
		PromptLine:  promptLine,
		Suppressed:  a.Suppressed,
		Running:     a.Running,
		HasExitCode: a.HasExitCode,
		ExitCode:    a.ExitCode,
		StartedAt:   a.StartedAt,
		FinishedAt:  a.FinishedAt,
		Synthetic:   a.Synthetic,
	}
}

// ViewportRev returns a per-terminal reactive signal bumped only when the viewport
// scroll offset/bounds or command anchor revision actually changes.
func (t *Terminal) ViewportRev() *ui.Signal[uint64] {
	if t == nil {
		return nil
	}
	t.viewportRevOnce.Do(func() {
		t.viewportRevSig = ui.NewSignal[uint64](0)
	})
	return t.viewportRevSig
}

func (t *Terminal) bumpViewportRev() {
	if t == nil || t.viewportRevSig == nil {
		return
	}
	t.viewportRevSig.Set(t.viewportRevSig.Peek() + 1)
}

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

// ScrollToRow moves the viewport to show the given physical scrollback row at the top.
func (t *Terminal) ScrollToRow(row int) {
	t.mu.Lock()
	if t.term != nil && !t.term.AltScreen() {
		t.term.ResetPromptNavigation()
		t.term.ScrollToRow(max(row, 0))
		t.endSearch()
		t.refreshHeldViewport()
	}
	t.mu.Unlock()
	t.redraw()
}

// ScrollToRowAndHighlight scrolls to the given physical row and briefly highlights it
// so the user can immediately spot the anchored command line.
func (t *Terminal) ScrollToRowAndHighlight(row int) {
	target := max(row, 0)
	t.mu.Lock()
	if t.term != nil && !t.term.AltScreen() {
		t.term.ResetPromptNavigation()
		t.term.ScrollToRow(target)
		t.endSearch()
		t.flashRow = target
		t.flashUntil = time.Now().Add(anchorFlashDuration)
		t.refreshHeldViewport()
	}
	t.mu.Unlock()
	t.redraw()
}

// ScrollToBottom follows live output without serializing or searching history.
func (t *Terminal) ScrollToBottom() {
	t.mu.Lock()
	if t.term != nil {
		t.term.ResetPromptNavigation()
		t.term.ScrollToBottom()
		t.flashRow = -1
		t.flashUntil = time.Time{}
		t.refreshHeldViewport()
	}
	t.mu.Unlock()
	t.redraw()
}

// AnchorGen returns the monotonic generation counter of tracked command anchors.
func (t *Terminal) AnchorGen() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return 0
	}
	return t.term.PromptAnchorGen()
}

// CommandAnchors returns all executed command anchors currently present in scrollback.
func (t *Terminal) CommandAnchors() []CommandAnchor {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return nil
	}
	raw := t.term.PromptAnchors()
	if len(raw) == 0 {
		return nil
	}
	out := make([]CommandAnchor, 0, len(raw))
	for _, a := range raw {
		out = append(out, convertPromptAnchor(a))
	}
	return out
}

// StickyCommandAtTop returns the command anchor that should stick to the top of the viewport,
// together with the total executed command count and whether a sticky header should be shown.
func (t *Terminal) StickyCommandAtTop() (CommandAnchor, int, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil || t.term.AltScreen() {
		return CommandAnchor{}, 0, false
	}
	sb := t.term.Scrollbar()
	a, total, ok := t.term.StickyAnchorAt(int(sb.Offset))
	if !ok {
		return CommandAnchor{}, total, false
	}
	return convertPromptAnchor(a), total, true
}

// JumpPrompt moves to a real OSC 133 command prompt: negative goes older,
// positive goes newer and past the last command returns to live output.
// It returns false for alternate screens and terminals without prompt marks.
func (t *Terminal) JumpPrompt(direction int) bool {
	t.mu.Lock()
	ok := t.term != nil && t.term.JumpPrompt(direction)
	if ok {
		t.endSearch()
		if t.term.AtBottom() {
			t.flashRow = -1
			t.flashUntil = time.Time{}
		} else {
			t.flashRow = int(t.term.Scrollbar().Offset)
			t.flashUntil = time.Now().Add(anchorFlashDuration)
		}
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
