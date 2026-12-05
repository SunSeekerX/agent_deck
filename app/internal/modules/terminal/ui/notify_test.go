package ui

import (
	"context"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"github.com/egoist/mygo/ui"
)

func TestConsoleRemindersUseLiveFocusAndOwningModule(t *testing.T) {
	m, h, sess, pane := newRadarFixture(t)
	defer m.Shutdown(context.Background())
	h.active = host.ModuleTerminal
	m.ws.ActiveSessionID = sess.ID
	var editor ui.Handle
	var terminalText, editorText string
	tt := ui.NewTester(func(c *ui.Context) {
		m.focusContext = c
		ui.Column(c).Fill().Children(func() {
			ui.TextInputBase(c.Key("terminal"), &terminalText).Bind(&pane.ViewHandle).Height(40).FillWidth()
			ui.TextInputBase(c.Key("editor"), &editorText).Bind(&editor).Height(40).FillWidth()
		})
	}, 400, 200)
	pane.ViewHandle.Focus()
	tt.Frame()
	for _, grid := range []bool{false, true} {
		m.ws.GridMode = grid
		if !m.isSessionDirectlyFocused(sess.ID) {
			t.Fatal("focused terminal was rejected")
		}
	}
	sess.LastUserInputAt = time.Now()
	m.onTerminalPaneBell(sess.ID, "typing")
	if len(h.notifs) != 0 {
		t.Fatal("typing bell was not suppressed")
	}
	editor.Focus()
	tt.Frame()
	m.onTerminalPaneNotify(sess.ID, "Agent", "Complete")
	if !sess.NeedsAttention || len(h.notifs) != 1 {
		t.Fatal("unfocused terminal completion was suppressed")
	}
	m.MarkSessionSeen(sess)
	sess.LastAlertSoundAt = time.Time{}
	h.notifs = nil
	pane.ViewHandle.Focus()
	tt.Frame()
	host.ProvideService[host.CodeWorkspacePort](h, &stubCodeWorkspacePort{workspaceMode: true})
	m.onTerminalPaneNotify(sess.ID, "Agent", "Complete")
	if !sess.NeedsAttention || len(h.notifs) != 1 {
		t.Fatal("console hidden behind workspace still counted as focused")
	}
}
