package ui

import (
	"os"
	"path/filepath"
	"testing"

	codews "agent_deck/internal/modules/code_workspace"
)

func newWorkspaceCardGroup(t *testing.T) (*Module, *stubCodeWSHost, *embeddedTermSession, *embeddedTermSession) {
	t.Helper()
	m, h := newTestCodeWSModule(t, true)
	m.term.Sessions = nil
	m.term.Workspaces = nil
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.BottomScopeProject = true
	m.codeWS.DockDemoSeeded = true
	m.codeWS.DockPlacement = map[string]string{}
	m.codeWS.DockTopStacks = nil
	m.codeWS.DockBottomZones = nil
	m.codeWS.CardTabGroups = map[string]*termCardTabGroup{}
	root := t.TempDir()
	child := filepath.Join(root, "child")
	if err := os.MkdirAll(child, 0o700); err != nil {
		t.Fatal(err)
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "parent", Name: "Parent", Path: root},
		{ID: "child", Name: "Child", Path: child},
	}
	m.codeWS.Data.ActiveFolderID = "parent"
	m.codeWS.Data.Dock.TopDefault = codews.TerminalLaunchPreset{Target: "win", AgentID: "shell"}
	m.codeWS.Data.Dock.BottomDefault = m.codeWS.Data.Dock.TopDefault
	m.syncWorkspaceFoldersToTerminalProjects()
	parent := m.LaunchDockTerminalInDir("parent", root, "bottom", "shell", "win")
	if parent == nil {
		t.Fatal("parent launch failed")
	}
	sub := m.launchCardSubTab(parent, "win", "shell", "", "Child tab")
	if sub == nil {
		t.Fatal("subtab launch failed")
	}
	sub.activePane().ReportedCWD = child
	return m, h, parent, sub
}

func TestWorkspaceFolderActionsKeepCardGroupOwnership(t *testing.T) {
	for _, action := range []string{"close_child", "close_parent", "close_exited_child", "template_parent"} {
		t.Run(action, func(t *testing.T) {
			m, h, parent, sub := newWorkspaceCardGroup(t)
			child := m.LaunchDockTerminalInDir("child", m.codeWS.Data.Folders[1].Path, "bottom", "shell", "win")
			if child == nil {
				t.Fatal("child launch failed")
			}
			groups, _ := m.aggregateSidebarFolderSessions(m.codeWS.Data.Folders)
			if len(groups["parent"]) != 2 || len(groups["child"]) != 1 {
				t.Fatal("unexpected sidebar groups")
			}
			switch action {
			case "close_child":
				m.RequestCloseWorkspaceTerminalsForFolder("child")
				if len(h.confirms) != 1 {
					t.Fatal("expected one confirmation")
				}
				h.confirms[0].OnConfirm()
			case "close_parent":
				m.RequestCloseWorkspaceTerminalsForFolder("parent")
				if len(h.confirms) != 1 {
					t.Fatal("expected one confirmation")
				}
				h.confirms[0].OnConfirm()
				if m.workspaceFindSessionByID(parent.ID) != nil || m.workspaceFindSessionByID(sub.ID) != nil || m.workspaceFindSessionByID(child.ID) == nil {
					t.Fatal("parent close did not close exactly the parent's card group")
				}
				return
			case "close_exited_child":
				for _, s := range []*embeddedTermSession{parent, sub, child} {
					s.activePane().Running = false
					s.activePane().Exited = true
				}
				if got := m.CloseExitedWorkspaceTerminals("child"); got != 1 {
					t.Fatalf("closed %d sessions; want only child's own terminal", got)
				}
			case "template_parent":
				tpl, ok := m.SaveFolderTermTemplate(m.codeWS.Data.Folders[0], "Parent group")
				if !ok || len(tpl.Items) != 2 {
					t.Fatalf("parent template lost its subtab: ok=%t items=%d", ok, len(tpl.Items))
				}
				return
			}
			if m.workspaceFindSessionByID(parent.ID) == nil || m.workspaceFindSessionByID(sub.ID) == nil || m.workspaceFindSessionByID(child.ID) != nil {
				t.Fatal("child action changed the parent card group")
			}
		})
	}
}

func TestWorkspaceSidebarSelectsExactSubtabInHostFolder(t *testing.T) {
	for _, layout := range []codews.LayoutMode{codews.LayoutDock, codews.LayoutCanvas} {
		t.Run(string(layout), func(t *testing.T) {
			m, _, parent, sub := newWorkspaceCardGroup(t)
			m.codeWS.Data.LayoutMode = layout
			if layout == codews.LayoutCanvas {
				m.codeWS.Data.Canvas.Windows = nil
				m.attachTerminalToCanvas(parent, false)
			}
			m.selectCardTab(parent.ID, parent.ID)
			m.codeWS.Data.ActiveFolderID = "child"
			m.focusAndJumpToWorkspaceSession(sub)
			if m.codeWS.Data.ActiveFolderID != "parent" {
				t.Fatalf("switched to %s instead of card owner's folder", m.codeWS.Data.ActiveFolderID)
			}
			if _, _, active := m.cardTabSessions(parent); active != sub {
				t.Fatal("did not activate the clicked subtab")
			}
			if active := m.workspaceActiveTerminalSession(); active != sub {
				t.Fatal("paste target differs from clicked subtab")
			}
			if layout == codews.LayoutDock {
				_, shown, _, _, _ := m.dockBottomScopedView()
				if len(shown) != 1 || shown[0] != parent {
					t.Fatal("target host card is hidden")
				}
			} else {
				found := false
				for _, w := range m.codeWS.Data.Canvas.Windows {
					found = found || w.SessionID == parent.ID && w.ID == m.codeWS.CanvasFocusedWinID
				}
				if !found {
					t.Fatal("canvas did not focus the host window")
				}
			}
		})
	}
}

func TestWorkspaceFolderActionsPreserveBackgroundWorkspace(t *testing.T) {
	m, h, parent, _ := newWorkspaceCardGroup(t)
	background := m.launchCardSubTab(parent, "win", "shell", "", "Background")
	if background == nil {
		t.Fatal("launch failed")
	}
	background.WorkspaceKey = "other_workspace"
	m.codeWS.CardTabGroups = nil
	m.RequestCloseWorkspaceTerminalsForFolder("parent")
	if len(h.confirms) != 1 {
		t.Fatal("expected confirmation")
	}
	h.confirms[0].OnConfirm()
	if m.workspaceFindSessionByID(background.ID) == nil {
		t.Fatal("closed a terminal owned by a background workspace")
	}
}
