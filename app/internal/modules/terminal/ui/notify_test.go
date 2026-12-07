package ui

import (
	"context"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	termkit "agent_deck/internal/drivers/terminal/kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestConsoleRemindersUseLiveFocusAndOwningModule(t *testing.T) {
	m, h, sess, pane := newRadarFixture(t)
	defer m.Shutdown(context.Background())
	h.active = host.ModuleTerminal
	m.ws.ActiveSessionID = sess.ID

	var editor ui.Element
	terminalText := ui.NewSignal("")
	editorText := ui.NewSignal("")
	tt := ui.NewTester(func() {
		c := ui.Current()
		m.focusContext = c
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.TextInputBase(terminalText).Key("terminal").Ref(&pane.ViewHandle).Style(s.Height(40), s.Width(s.Fill))
			ui.TextInputBase(editorText).Key("editor").Ref(&editor).Style(s.Height(40), s.Width(s.Fill))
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

func TestConsoleProgramStatusLifecycleAndCooldown(t *testing.T) {
	m, h, sess, pane := newRadarFixture(t)
	defer m.Shutdown(context.Background())
	h.active = host.ModuleAgents // 终端未聚焦
	sess.Activity = "idle"
	sess.WorkCyclePending = false

	// 1. 从未工作过的会话收到 done 不应误报未读提醒
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusDone,
		Title:    "Task complete",
	})
	if sess.NeedsAttention || len(h.notifs) != 0 {
		t.Fatalf("idle session done falsely triggered alert: needs=%v notifs=%d", sess.NeedsAttention, len(h.notifs))
	}

	// 2. working + progress 置工作态并同步进度
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol:    "osc7501",
		State:       termkit.ProgramStatusWorking,
		Progress:    55,
		HasProgress: true,
	})
	if sess.Activity != "working" || pane.ActivityHint != "working" || pane.Progress.Percent != 55 {
		t.Fatalf("unexpected working state: act=%q hint=%q prog=%+v", sess.Activity, pane.ActivityHint, pane.Progress)
	}

	// 3. waiting(blocked) 置待确认未读铃铛与精准原因
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusWaiting,
		Kind:     "permission",
		Title:    "Approve plan",
		Message:  "Run git push",
	})
	if !sess.NeedsAttention || sess.AttentionKind != "action_required" || sess.AttentionReason != "Approve plan · Run git push" || len(h.notifs) != 1 {
		t.Fatalf("waiting state mismatch: needs=%v kind=%q reason=%q notifs=%d", sess.NeedsAttention, sess.AttentionKind, sess.AttentionReason, len(h.notifs))
	}

	// 4. 后续 idle 不能误清尚未查看的显式提醒
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusIdle,
	})
	if !sess.NeedsAttention {
		t.Fatal("idle status cleared unread attention alert")
	}

	// 5. 冷却期内再收到 BEL/done 不重复刷通知
	m.onTerminalPaneBell(sess.ID, "bell")
	if len(h.notifs) != 1 {
		t.Fatalf("expected cooldown dedupe to keep 1 notification, got %d", len(h.notifs))
	}

	// 6. 清除冷却后再进入 working -> done 正常清除进度并触发完成提醒
	m.MarkSessionSeen(sess)
	sess.LastAlertSoundAt = time.Time{}
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol:    "osc7501",
		State:       termkit.ProgramStatusWorking,
		Progress:    80,
		HasProgress: true,
	})
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusDone,
		Title:    "Task complete",
	})
	if !sess.NeedsAttention || sess.AttentionKind != "ready" || pane.Progress.State != termkit.ProgressCleared || len(h.notifs) != 2 {
		t.Fatalf("done state mismatch: needs=%v kind=%q prog=%+v notifs=%d", sess.NeedsAttention, sess.AttentionKind, pane.Progress, len(h.notifs))
	}

	// 7. error 上报 warning 级提醒
	m.MarkSessionSeen(sess)
	sess.LastAlertSoundAt = time.Time{}
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusError,
		Title:    "Agent stopped with an error",
	})
	if !sess.NeedsAttention || sess.AttentionKind != "exit_error" || len(h.notifs) != 3 || h.notifs[2].Level != "warning" {
		t.Fatalf("error state mismatch: needs=%v kind=%q notifs=%+v", sess.NeedsAttention, sess.AttentionKind, h.notifs)
	}
}
