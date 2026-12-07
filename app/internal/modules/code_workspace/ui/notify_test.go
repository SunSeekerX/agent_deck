package ui

import (
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func terminalFocusFixture(m *Module, sessions ...*embeddedTermSession) (*ui.Tester, *ui.Element) {
	var editor ui.Element
	sigs := make([]*ui.Signal[string], len(sessions)+1)
	for i := range sigs {
		sigs[i] = ui.NewSignal("")
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		m.focusContext = c
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			for i, sess := range sessions {
				ui.TextInputBase(sigs[i]).Key(sess.ID).Ref(&sess.activePane().ViewHandle).Style(s.Height(40), s.Width(s.Fill))
			}
			ui.TextInputBase(sigs[len(sessions)]).Key("editor").Ref(&editor).Style(s.Height(40), s.Width(s.Fill))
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

func TestWorkspaceProgramStatusLifecycleAndOverlappingFolderKeys(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	pane := &embeddedTermPane{ID: "p1", Running: true}
	sess := &embeddedTermSession{
		ID:           "s1",
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*embeddedTermPane{pane.ID: pane},
		ActivePaneID: pane.ID,
	}
	m.term.Sessions = []*embeddedTermSession{sess}

	// 1. working -> waiting -> done -> error 完整驱动工作台顶部 Tab 提醒
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol:    "osc7501",
		State:       termkit.ProgramStatusWorking,
		Progress:    35,
		HasProgress: true,
	})
	if sess.Activity != "working" || pane.Progress.Percent != 35 {
		t.Fatalf("working state mismatch: act=%q prog=%+v", sess.Activity, pane.Progress)
	}
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc21337",
		State:    termkit.ProgramStatusWaiting,
		Title:    "Waiting",
		Message:  "Confirm command",
	})
	if !sess.NeedsAttention || sess.AttentionKind != "action_required" || len(h.notifs) != 1 {
		t.Fatalf("waiting state mismatch: needs=%v kind=%q notifs=%d", sess.NeedsAttention, sess.AttentionKind, len(h.notifs))
	}

	// clear 仅清进度与工作态，不误清未读提醒
	m.onTerminalPaneProgramStatus(sess.ID, pane, termkit.ProgramStatusReport{
		Protocol: "osc7501",
		State:    termkit.ProgramStatusClear,
	})
	if !sess.NeedsAttention || pane.Progress.State != termkit.ProgressCleared {
		t.Fatalf("clear state mismatch: needs=%v prog=%+v", sess.NeedsAttention, pane.Progress)
	}

	// 2. 重叠父子目录（模拟 D:\code\ssx 与 D:\code\ssx\llysc 同时展开）下所有树行 Key 必须严格唯一
	rootDir := `D:\code\ssx`
	subDir := `D:\code\ssx\llysc`
	sharedChildDir := `D:\code\ssx\llysc\server_go`
	sharedFile := `D:\code\ssx\llysc\README.md`
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "wsf_parent", Name: "ssx", Path: rootDir},
		{ID: "wsf_child", Name: "llysc", Path: subDir},
	}
	m.setWorkspaceDirExpanded("wsf_parent", rootDir, rootDir, true)
	m.setWorkspaceDirExpanded("wsf_parent", rootDir, subDir, true)
	m.setWorkspaceDirExpanded("wsf_child", subDir, subDir, true)
	m.codeWS.DirCache = map[string][]codews.DirEntry{
		rootDir: {
			{Name: "llysc", Path: subDir, IsDir: true},
		},
		subDir: {
			{Name: "server_go", Path: sharedChildDir, IsDir: true},
			{Name: "README.md", Path: sharedFile, IsDir: false},
		},
	}
	rows, _ := m.ensureSidebarTreeRows(m.codeWS.Data.Folders, nil, nil)
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.Key == "" {
			t.Fatalf("empty row key in %+v", r)
		}
		if seen[r.Key] {
			t.Fatalf("duplicate sidebar row key %q across overlapping folders", r.Key)
		}
		seen[r.Key] = true
	}
	if len(rows) != 7 {
		t.Fatalf("expected 7 expanded rows across overlapping parent+child folders, got %d (%+v)", len(rows), rows)
	}
}
