package ui

import (
	"os"
	"path/filepath"
	"testing"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceTerminalRenameHasOneEditor(t *testing.T) {
	for _, layout := range []codews.LayoutMode{codews.LayoutDock, codews.LayoutCanvas} {
		for _, location := range []string{termRenameSidebar, termRenameLayer, termRenameCard} {
			t.Run(string(layout)+"/"+location, func(t *testing.T) {
				m, _, parent, sub := newWorkspaceCardGroup(t)
				m.codeWS.Data.LayoutMode = layout
				m.codeWS.Data.ActiveFolderID = "parent"
				m.codeWS.Data.ActiveSubDir = ""
				m.codeWS.Data.Dock.BottomCollapsed = true
				m.assignDockSessionPlacement(parent.ID, "top")
				other := m.LaunchDockTerminalInDir("parent", m.codeWS.Data.Folders[0].Path, "top", "shell", "win")
				if other == nil {
					t.Fatal("launch failed")
				}
				m.selectDockTopSession(parent.ID)
				if layout == codews.LayoutCanvas {
					m.codeWS.Data.LayoutMode = layout
					m.codeWS.Data.Canvas.Initialized = true
					m.codeWS.Data.Canvas.Zones = nil
					m.codeWS.Data.Canvas.Windows = nil
					m.attachTerminalToCanvas(other, false)
					m.attachTerminalToCanvas(parent, true)
				}
				m.codeWS.ExpandedFolderTerms = map[string]bool{"parent": true}
				p := uikit.PaletteFor(true)
				tt := ui.NewTester(func() {
					ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						ui.Column().Style(s.Width(262), s.Height(s.Fill)).Children(func() { m.renderCodeWorkspaceSidebar(p) })
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() { m.renderCodeWorkspaceMainArea(p) })
					})
				}, 1440, 900)
				tt.Frame()
				m.beginRenameWorkspaceTermAt(sub, location)
				tt.Frame()
				editors := 0
				for _, a := range tt.AccessAll() {
					if a.Role == ui.RoleTextField && a.Name == i18n.T("t_codews_mt_rename_term") && !a.Offscreen {
						editors++
					}
				}
				if editors != 1 {
					t.Fatalf("visible rename editors=%d, want 1", editors)
				}
				tt.Type("New")
				tt.Type(" ")
				tt.Type("Name")
				tt.Key(0, ui.KeyEnter)
				tt.Frame()
				if sub.CustomTitle != "New Name" || m.codeWS.RenamingTermID != "" {
					t.Fatalf("rename failed: title=%q draft=%q", sub.CustomTitle, m.codeWS.RenameTermDraft)
				}
			})
		}
	}
}

func TestWorkspaceSidebarRootAndSubdirRenameSingleEditor(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	child := filepath.Join(root, "project")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	f := codews.WorkspaceFolder{ID: "root", Name: "container", Path: root}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID
	m.codeWS.DirCache[root] = []codews.DirEntry{{Name: "project", Path: child, IsDir: true}}
	m.codeWS.DirMetaCache[codews.PathKey(root)] = codews.DirMeta{}
	m.codeWS.DirMetaCache[codews.PathKey(child)] = codews.DirMeta{HasProjectMarker: true}
	m.codeWS.Data.ExpandedDirs = map[string]bool{root: true}
	m.codeWS.ExpandedFolderTerms = map[string]bool{f.ID: true}
	m.codeWS.ExpandedDirTerms = map[string]bool{sidebarDirTermKey(f.ID, child): true}
	sess := &embeddedTermSession{
		ID:           "one",
		WorkspaceKey: m.activeWorkspaceScopeKey(),
		ProjectID:    f.ID,
		ActivePaneID: "p",
		Panes: map[string]*embeddedTermPane{
			"p": {ID: "p", WorkDir: child, Running: true},
		},
	}
	m.term.Sessions = []*embeddedTermSession{sess}
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(276), s.Height(s.Fill)).Children(func() {
			ft, fr, dt, dr := m.aggregateSidebarDirSessions(m.codeWS.Data.Folders)
			m.renderVirtualizedWorkspaceTree(p, m.codeWS.Data.Folders, ft, fr, dt, dr)
		})
	}, 276, 900)
	tt.Frame()
	m.beginRenameWorkspaceTermAt(sess, termRenameSidebar)
	tt.Frame()
	editors := 0
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleTextField && a.Name == i18n.T("t_codews_mt_rename_term") && !a.Offscreen {
			editors++
		}
	}
	if editors != 1 {
		t.Fatalf("visible sidebar rename editors=%d, want 1", editors)
	}
}
