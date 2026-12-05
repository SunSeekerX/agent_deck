package ui

import (
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

func terminalFocusFixture(m *Module, sessions ...*embeddedTermSession) (*ui.Tester, *ui.Handle) {
	var editor ui.Handle
	values := make([]string, len(sessions)+1)
	tt := ui.NewTester(func(c *ui.Context) {
		m.focusContext = c
		ui.Column(c).Fill().Children(func() {
			for i, sess := range sessions {
				ui.TextInputBase(c.Key(sess.ID), &values[i]).Bind(&sess.activePane().ViewHandle).Height(40).FillWidth()
			}
			ui.TextInputBase(c.Key("editor"), &values[len(sessions)]).Bind(&editor).Height(40).FillWidth()
		})
	}, 400, 300)
	tt.Frame()
	return tt, &editor
}

func TestWorkspaceRemindersFollowKeyboardFocusAcrossLayouts(t *testing.T) {
	for _, layout := range []codews.LayoutMode{codews.LayoutDock, codews.LayoutStrip, codews.LayoutCanvas, codews.LayoutBento, codews.LayoutStage, codews.LayoutMatrix} {
		t.Run(string(layout), func(t *testing.T) {
			m, h := newTestCodeWSModule(t, false)
			makeSession := func(id string) *embeddedTermSession {
				pane := &embeddedTermPane{ID: id + "_pane", Running: true}
				return &embeddedTermSession{ID: id, Root: termkit.NewLeaf(pane.ID), Panes: map[string]*embeddedTermPane{pane.ID: pane}, ActivePaneID: pane.ID}
			}
			a, b := makeSession("a"), makeSession("b")
			m.term.Sessions = []*embeddedTermSession{a, b}
			m.codeWS.Data.LayoutMode = layout
			m.codeWS.Data.Dock.TopMode = "stack"
			m.codeWS.DockFocusedBottomID, m.codeWS.StripFocusKey = b.ID, b.ID
			m.term.ActiveSessionID, m.codeWS.ActiveTermID = b.ID, b.ID
			tt, editor := terminalFocusFixture(m, a, b)
			a.activePane().ViewHandle.Focus()
			tt.Frame()
			if !m.isSessionDirectlyFocused(a.ID) || m.isSessionDirectlyFocused(b.ID) {
				t.Fatal("layout selection overrode actual keyboard focus")
			}
			m.onTerminalPaneNotify(b.ID, "Agent", "Complete")
			if !b.NeedsAttention || len(h.notifs) != 1 {
				t.Fatal("background terminal completion was swallowed")
			}
			m.onTerminalPaneNotify(a.ID, "Agent", "Complete")
			if a.NeedsAttention || len(h.notifs) != 1 {
				t.Fatal("focused terminal generated an unread notification")
			}
			editor.Focus()
			tt.Frame()
			a.LastAlertSoundAt = time.Time{}
			m.onTerminalPaneNotify(a.ID, "Agent", "Next completion")
			if !a.NeedsAttention || len(h.notifs) != 2 {
				t.Fatal("editing code suppressed the selected terminal's notification")
			}
			a.activePane().ViewHandle.Focus()
			tt.Frame()
			tt.SetFocused(false)
			if m.isSessionDirectlyFocused(a.ID) {
				t.Fatal("inactive window retained direct terminal focus")
			}
		})
	}
}
