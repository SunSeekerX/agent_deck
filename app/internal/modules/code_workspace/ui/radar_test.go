package ui

import (
	"context"
	"testing"
	"time"
)

func workspaceRadarFixture(t *testing.T) (*Module, *stubCodeWSHost, *embeddedTermSession, *embeddedTermPane, chan func()) {
	t.Helper()
	m, h := newTestCodeWSModule(t, false)
	h.cfg.Terminal.IdleAttentionFallback = true
	pane := &embeddedTermPane{ID: "pane", Running: true, OutputPreview: &terminalOutputPreview{}}
	sess := &embeddedTermSession{ID: "session", Panes: map[string]*embeddedTermPane{pane.ID: pane}, ActivePaneID: pane.ID, Activity: "idle", CreatedAt: time.Now().Add(-time.Minute)}
	m.term.Sessions = []*embeddedTermSession{sess}
	queue := make(chan func(), 8)
	h.updateHook = func(fn func()) { queue <- fn }
	return m, h, sess, pane, queue
}

func finishWorkspaceRadar(t *testing.T, queue <-chan func()) {
	t.Helper()
	select {
	case fn := <-queue:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("background terminal sample did not finish")
	}
}

func tickWorkspaceRadar(t *testing.T, m *Module, queue <-chan func(), now time.Time) {
	t.Helper()
	m.OnTick(now, 1)
	finishWorkspaceRadar(t, queue)
}

func TestWorkspaceIdleFallbackSamplesOutputThroughTicker(t *testing.T) {
	m, h, sess, pane, queue := workspaceRadarFixture(t)
	now := time.Now()
	pane.OutputPreview.Write([]byte("initial prompt\r\n"))
	tickWorkspaceRadar(t, m, queue, now)
	if sess.Activity != "idle" || sess.NeedsAttention {
		t.Fatal("initial output was treated as completed work")
	}
	pane.OutputPreview.Write([]byte("build running\r\n"))
	tickWorkspaceRadar(t, m, queue, now.Add(2*time.Second))
	if sess.Activity != "working" || !sess.WorkCyclePending {
		t.Fatal("PTY output did not begin a work cycle")
	}
	tickWorkspaceRadar(t, m, queue, now.Add(4*time.Second))
	if sess.NeedsAttention {
		t.Fatal("output silence was inferred too early")
	}
	tickWorkspaceRadar(t, m, queue, now.Add(6*time.Second))
	if !sess.NeedsAttention || sess.AttentionKind != "idle" || !m.hasVisibleTerminalAlert(sess) {
		t.Fatal("four seconds of silence did not produce a visible fallback alert")
	}
	if len(h.notifs) != 0 {
		t.Fatal("heuristic silence unexpectedly emitted a completion notification")
	}
	m.markSessionSeen(sess)
	tickWorkspaceRadar(t, m, queue, now.Add(8*time.Second))
	if sess.NeedsAttention {
		t.Fatal("viewed silence alert revived without new output")
	}
	pane.OutputPreview.Write([]byte("next task\r\n"))
	tickWorkspaceRadar(t, m, queue, now.Add(10*time.Second))
	m.onTerminalPaneNotify(sess.ID, "Agent", "Complete")
	pane.OutputPreview.Write([]byte("final prompt\r\n"))
	tickWorkspaceRadar(t, m, queue, now.Add(12*time.Second))
	if !sess.NeedsAttention || sess.AttentionKind != "notify" {
		t.Fatal("late output cleared an explicit notification")
	}
}

func TestWorkspaceRadarSkipsStartupAndExplicitWorking(t *testing.T) {
	m, _, sess, pane, queue := workspaceRadarFixture(t)
	now := time.Now()
	sess.CreatedAt = now
	tickWorkspaceRadar(t, m, queue, now)
	pane.OutputPreview.Write([]byte("welcome\r\n"))
	tickWorkspaceRadar(t, m, queue, now.Add(2*time.Second))
	tickWorkspaceRadar(t, m, queue, now.Add(6*time.Second))
	if sess.Activity != "idle" || sess.NeedsAttention {
		t.Fatal("startup prompt triggered a fallback alert")
	}
	m.onTerminalPaneTitle(sess.ID, "Agent | Working")
	tickWorkspaceRadar(t, m, queue, now.Add(20*time.Second))
	if sess.NeedsAttention || sess.Activity != "working" {
		t.Fatal("silence overrode explicit Working status")
	}
}

func TestWorkspaceRadarRestartsStartupGraceForNewPane(t *testing.T) {
	m, _, sess, pane, queue := workspaceRadarFixture(t)
	now := time.Now()
	sess.CreatedAt = now.Add(-time.Hour)
	pane.CreatedAt = now
	tickWorkspaceRadar(t, m, queue, now)
	pane.OutputPreview.Write([]byte("restarted shell prompt\r\n"))
	tickWorkspaceRadar(t, m, queue, now.Add(2*time.Second))
	tickWorkspaceRadar(t, m, queue, now.Add(6*time.Second))
	if sess.Activity != "idle" || sess.NeedsAttention {
		t.Fatal("restart output reused the old session age and triggered an idle alert")
	}
}

func TestWorkspaceRadarRejectsStaleSamples(t *testing.T) {
	for _, event := range []string{"notify", "seen", "pane_replaced", "pane_switched", "session_removed", "disabled", "shutdown"} {
		t.Run(event, func(t *testing.T) {
			m, h, sess, pane, queue := workspaceRadarFixture(t)
			now := time.Now()
			tickWorkspaceRadar(t, m, queue, now)
			pane.OutputPreview.Write([]byte("output\r\n"))
			tickWorkspaceRadar(t, m, queue, now.Add(2*time.Second))
			if event == "seen" {
				m.onTerminalPaneBell(sess.ID, "Complete")
			}
			m.OnTick(now.Add(6*time.Second), 1)
			switch event {
			case "notify":
				m.onTerminalPaneNotify(sess.ID, "Agent", "Complete")
			case "seen":
				m.markSessionSeen(sess)
			case "pane_replaced":
				sess.Panes[pane.ID] = &embeddedTermPane{ID: pane.ID, Running: true, OutputPreview: &terminalOutputPreview{}}
			case "pane_switched":
				sess.Panes["other"] = &embeddedTermPane{ID: "other", Running: true, OutputPreview: &terminalOutputPreview{}}
				sess.ActivePaneID = "other"
			case "session_removed":
				m.term.Sessions = nil
			case "disabled":
				h.cfg.Terminal.IdleAttentionFallback = false
			case "shutdown":
				// Wait until the worker has dispatched so shutdown invalidates a queued completion.
				select {
				case fn := <-queue:
					_ = m.Shutdown(context.Background())
					fn()
				case <-time.After(3 * time.Second):
					t.Fatal("sample did not dispatch")
				}
				return
			}
			activity, kind, unread := sess.Activity, sess.AttentionKind, sess.NeedsAttention
			finishWorkspaceRadar(t, queue)
			if sess.Activity != activity || sess.AttentionKind != kind || sess.NeedsAttention != unread {
				t.Fatal("stale sample overwrote a newer state or applied to a different pane")
			}
		})
	}
}

func TestWorkspaceRadarDisabledByDefaultAndFocusedSilenceIsRead(t *testing.T) {
	m, h, sess, pane, queue := workspaceRadarFixture(t)
	now := time.Now()
	h.cfg.Terminal.IdleAttentionFallback = false
	m.OnTick(now, 1)
	if m.radarRunner.Running() || len(queue) != 0 {
		t.Fatal("disabled compatibility mode scheduled background sampling")
	}
	h.cfg.Terminal.IdleAttentionFallback = true
	tt, _ := terminalFocusFixture(m, sess)
	pane.ViewHandle.Focus()
	tt.Frame()
	tickWorkspaceRadar(t, m, queue, now)
	pane.OutputPreview.Write([]byte("output\n"))
	tickWorkspaceRadar(t, m, queue, now.Add(2*time.Second))
	tickWorkspaceRadar(t, m, queue, now.Add(6*time.Second))
	if sess.NeedsAttention || sess.Activity != "idle" {
		t.Fatal("focused terminal received an unread silence alert")
	}
}
