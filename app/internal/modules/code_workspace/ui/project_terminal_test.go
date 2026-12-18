package ui

import (
	"os"
	"path/filepath"
	"testing"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestProjectTerminalFocusFollowsRemountedPane(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutSplitH
	sess := m.workspaceActiveTerminalSession()
	pane := sess.activePane()
	conn := newEscCaptureConn()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close(); _ = conn.Close() })
	pane.Term = term
	pane.ScrollbarTracker = termkit.NewScrollbarTracker()
	pane.Running, pane.Exited, pane.PendingFocus = true, false, false
	tt := ui.NewTester(func() {
		m.focusContext = ui.Current()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			m.renderCodeWorkspaceMainArea(uikit.PaletteFor(true))
		})
	}, 1200, 760)
	t.Cleanup(tt.Close)
	tt.Frame()
	before := pane.ViewHandle
	if !before.Valid() {
		t.Fatal("workbench terminal not mounted")
	}
	m.SetProjectTerminalMode(true)
	tt.Frame()
	tt.Frame()
	if before.Valid() || !pane.ViewHandle.Valid() || !pane.ViewHandle.Focused() || pane.Term != term {
		t.Fatal("focus did not follow the original session to the new terminal view")
	}
}

func TestProjectTerminalKeepsSessionsAndRestoresWorkbench(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	root := codews.WorkspaceFolder{ID: "root", Name: "projects", Path: t.TempDir()}
	dirA, dirB := filepath.Join(root.Path, "projectA"), filepath.Join(root.Path, "projectB")
	for _, dir := range []string{dirA, dirB} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{root}
	m.codeWS.Data.ActiveFolderID = root.ID
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.ShowAllTerminals = true
	m.codeWS.Data.Dock.BottomScopeProject = false
	m.ensureDirLoaded(root.Path)
	a := m.LaunchDockTerminalInDir(root.ID, dirA, "top", "shell", "win")
	b := m.LaunchDockTerminalInDir(root.ID, dirB, "bottom", "shell", "win")
	if a == nil || b == nil {
		t.Fatal("fixture sessions missing")
	}
	m.setActiveSubDir(root.ID, dirA)
	m.codeWS.Data.Dock.TopMode = "stack"
	m.codeWS.Data.Dock.TopSplitPercent = 63
	dock := m.codeWS.Data.Dock
	m.SetProjectTerminalMode(true)
	m.SetProjectTerminalMode(true)
	if list := m.workspaceFilteredTerminals(); len(list) != 1 || list[0] != a || m.workspaceActiveTerminalSession() != a {
		t.Fatal("project terminal did not reuse the visible session or leaked sibling session")
	}
	if !m.IsTerminalOnlyLayout() || m.codeWS.Data.WorkbenchLayout != codews.LayoutDock {
		t.Fatal("switching twice lost the workbench layout")
	}
	m.setActiveSubDir(root.ID, dirB)
	if m.workspaceActiveTerminalSession() != b || m.term.ActiveSessionID != b.ID {
		t.Fatal("active project changed but terminal input stayed on old session")
	}
	if !m.FocusTerminalSession(a.ID) || m.workspaceActiveTerminalSession() != a || !equalPath(m.codeWS.Data.ActiveSubDir, dirA) {
		t.Fatal("jumping to another project session left its terminal hidden")
	}
	b.WorkspaceKey = "another-workspace"
	if m.FocusTerminalSession(b.ID) || m.workspaceActiveTerminalSession() != a {
		t.Fatal("background workspace stole project terminal focus")
	}
	b.WorkspaceKey = a.WorkspaceKey
	m.SetProjectTerminalMode(false)
	if m.codeWS.Data.LayoutMode != codews.LayoutDock || m.codeWS.Data.Dock != dock || !m.codeWS.Data.ShowAllTerminals || len(m.term.Sessions) != 2 {
		t.Fatalf("workbench state changed: %+v", m.codeWS.Data.Dock)
	}
}

func TestProjectTerminalRestoresLayoutAfterReloadAndOpen(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	file := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(file, []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	m.openWorkspaceFile(file)
	for _, layout := range []codews.LayoutMode{codews.LayoutDock, codews.LayoutCanvas, codews.LayoutCodeOnly, codews.LayoutSplitH, codews.LayoutStage} {
		m.setWorkspaceLayoutMode(layout)
		m.SetProjectTerminalMode(true)
		path := filepath.Join(t.TempDir(), "workspace.json")
		if err := codews.SaveStateAtomic(path, m.snapshotCodeWorkspaceForSave()); err != nil {
			t.Fatal(err)
		}
		loaded, err := codews.LoadState(path)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.LayoutMode != codews.LayoutTermOnly || loaded.WorkbenchLayout != layout {
			t.Fatalf("reload saved layout %q, workbench layout %q, want %q", loaded.LayoutMode, loaded.WorkbenchLayout, layout)
		}
		m.codeWS.Data = loaded
		m.openWorkspaceFilePreview(file)
		if m.codeWS.Data.LayoutMode != layout || len(m.codeWS.Tabs) != 1 {
			t.Fatalf("opening an existing file after project terminal: layout %q, tabs %d", m.codeWS.Data.LayoutMode, len(m.codeWS.Tabs))
		}
	}
}
