package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestCodeWorkspaceFineGrainedZeroCrosstalk(t *testing.T) {
	t.Run("SplitH_ZeroMadeOnUnrelatedGlobalAndSubdomainBumps", func(t *testing.T) {
		m, h := newTestCodeWSModule(t, true)
		m.codeWS.Data.LayoutMode = codews.LayoutSplitH
		pal := uikit.PaletteFor(true)
		theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

		tt := ui.NewTesterWith(func() {
			c := ui.Current()
			c.SetTheme(theme)
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(264), s.Height(s.Fill)).Children(func() {
					m.RenderSidebar(pal)
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
					m.Render(pal)
				})
			})
			h.Overlays().RenderAll(pal)
		}, 1400, 860, ui.TesterOptions{Dark: true})

		// Warm up initial mount and first settled frame.
		tt.Frame()
		tt.Frame()

		// 1. Unrelated global BumpUI (e.g. another module or shell tick) must rebuild ZERO nodes.
		before := tt.Stats()
		uikit.BumpUI()
		tt.Frame()
		if made := tt.Stats().Made - before.Made; made != 0 {
			t.Fatalf("unrelated global BumpUI rebuilt %d elements in SplitH (want 0)", made)
		}

		// 2. Unrelated subdomain bumps (canvasRev / modalRev / gitRev) must emit zero global UIRev
		//    and rebuild ZERO nodes in SplitH.
		uiBefore := uikit.UIRev().Peek()
		before = tt.Stats()
		m.canvasRev.Bump()
		m.modalRev.Bump()
		m.gitRev.Bump()
		tt.Frame()
		if uikit.UIRev().Peek() != uiBefore {
			t.Fatalf("scoped subdomain bumps unexpectedly bumped global UIRev (%d -> %d)", uiBefore, uikit.UIRev().Peek())
		}
		if made := tt.Stats().Made - before.Made; made != 0 {
			t.Fatalf("unrelated subdomain bumps rebuilt %d elements in SplitH (want 0)", made)
		}

		// 3. Scoped editor tab switch inside uikit.Action must suppress global UIRev broadcast.
		if len(m.codeWS.Tabs) >= 2 {
			target := m.codeWS.Tabs[1].Path
			if equalPath(target, m.codeWS.ActiveTabPath) {
				target = m.codeWS.Tabs[0].Path
			}
			uiBefore = uikit.UIRev().Peek()
			uikit.Action(func() {
				m.openWorkspaceFile(target)
			})()
			tt.Frame()
			if uikit.UIRev().Peek() != uiBefore {
				t.Fatalf("switching editor tab leaked global UIRev bump (%d -> %d)", uiBefore, uikit.UIRev().Peek())
			}
			if !equalPath(m.codeWS.ActiveTabPath, target) {
				t.Fatalf("active tab did not switch to %q (got %q)", target, m.codeWS.ActiveTabPath)
			}
		}

		// 4. Scoped sidebar folder collapse/expand inside uikit.Action must suppress global UIRev broadcast.
		if len(m.codeWS.Data.Folders) > 0 {
			f := m.codeWS.Data.Folders[0]
			uiBefore = uikit.UIRev().Peek()
			uikit.Action(func() {
				m.toggleWorkspaceDirExpandedInFolder(f.ID, f.Path, f.Path)
			})()
			tt.Frame()
			if uikit.UIRev().Peek() != uiBefore {
				t.Fatalf("toggling sidebar folder leaked global UIRev bump (%d -> %d)", uiBefore, uikit.UIRev().Peek())
			}
		}
	})

	t.Run("DockAndCanvas_ZeroMadeOnUnrelatedBumpsAndZeroGlobalCrosstalk", func(t *testing.T) {
		m, _, parent, sub := newWorkspaceCardGroup(t)
		m.codeWS.Data.LayoutMode = codews.LayoutDock
		m.codeWS.Data.ActiveFolderID = "parent"
		m.codeWS.Data.ActiveSubDir = ""
		m.assignDockSessionPlacement(parent.ID, "top")
		other := m.LaunchDockTerminalInDir("parent", m.codeWS.Data.Folders[0].Path, "top", "shell", "win")
		if other == nil {
			t.Fatal("failed to launch second dock terminal")
		}
		m.selectDockTopSession(parent.ID)

		pal := uikit.PaletteFor(true)
		theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
		tt := ui.NewTesterWith(func() {
			c := ui.Current()
			c.SetTheme(theme)
			m.Render(pal)
		}, 1400, 860, ui.TesterOptions{Dark: true})

		tt.Frame()
		tt.Frame()

		// Unrelated global BumpUI in Dock layout -> Made == 0.
		before := tt.Stats()
		uikit.BumpUI()
		tt.Frame()
		if made := tt.Stats().Made - before.Made; made != 0 {
			t.Fatalf("unrelated global BumpUI rebuilt %d elements in Dock (want 0)", made)
		}

		// Unrelated subdomain bumps (editorRev / gitRev / modalRev / canvasRev) -> Made == 0 & no global UIRev.
		uiBefore := uikit.UIRev().Peek()
		before = tt.Stats()
		m.editorRev.Bump()
		m.gitRev.Bump()
		m.modalRev.Bump()
		m.canvasRev.Bump()
		tt.Frame()
		if uikit.UIRev().Peek() != uiBefore {
			t.Fatalf("scoped bumps in Dock leaked global UIRev (%d -> %d)", uiBefore, uikit.UIRev().Peek())
		}
		if made := tt.Stats().Made - before.Made; made != 0 {
			t.Fatalf("unrelated subdomain bumps rebuilt %d elements in Dock (want 0)", made)
		}

		// Switching card sub-tab inside uikit.Action must NOT bump global UIRev.
		uiBefore = uikit.UIRev().Peek()
		uikit.Action(func() {
			m.selectCardTab(parent.ID, sub.ID)
		})()
		tt.Frame()
		if uikit.UIRev().Peek() != uiBefore {
			t.Fatalf("switching card sub-tab leaked global UIRev (%d -> %d)", uiBefore, uikit.UIRev().Peek())
		}

		// Switching Dock top layer inside uikit.Action must NOT bump global UIRev.
		uiBefore = uikit.UIRev().Peek()
		uikit.Action(func() {
			m.selectDockTopSession(other.ID)
		})()
		tt.Frame()
		if uikit.UIRev().Peek() != uiBefore {
			t.Fatalf("switching dock top session leaked global UIRev (%d -> %d)", uiBefore, uikit.UIRev().Peek())
		}

		// Switch to Canvas layout and verify pose zoom produces Made == 0 & zero global UIRev.
		m.codeWS.Data.Canvas.Initialized = true
		m.codeWS.Data.Canvas.Zones = nil
		m.codeWS.Data.Canvas.Windows = nil
		m.attachTerminalToCanvas(other, false)
		m.attachTerminalToCanvas(parent, true)
		m.setWorkspaceLayoutMode(codews.LayoutCanvas)
		tt.Frame()
		tt.Frame()

		before = tt.Stats()
		uikit.BumpUI()
		tt.Frame()
		if made := tt.Stats().Made - before.Made; made != 0 {
			t.Fatalf("unrelated global BumpUI rebuilt %d elements in Canvas (want 0)", made)
		}

		uiBefore = uikit.UIRev().Peek()
		before = tt.Stats()
		uikit.Action(func() {
			m.zoomCanvasByFactor(1.12)
		})()
		tt.Frame()
		if uikit.UIRev().Peek() != uiBefore {
			t.Fatalf("canvas zoom leaked global UIRev (%d -> %d)", uiBefore, uikit.UIRev().Peek())
		}
		if made := tt.Stats().Made - before.Made; made != 0 {
			t.Fatalf("canvas pose zoom rebuilt %d elements (want 0)", made)
		}
	})

	t.Run("ImportModal_ScrollViewAndRowsStayStableOnCheckboxToggle", func(t *testing.T) {
		m, h := newTestCodeWSModule(t, false)
		base := t.TempDir()
		items := make([]codews.ParsedWorkspaceItem, 0, 24)
		for i := 0; i < 24; i++ {
			dir := filepath.Join(base, fmt.Sprintf("repo_%02d", i))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			items = append(items, codews.ParsedWorkspaceItem{
				ID:       fmt.Sprintf("item_%02d", i),
				Name:     fmt.Sprintf("repo_%02d", i),
				OrigName: fmt.Sprintf("repo_%02d", i),
				Path:     dir,
				Exists:   true,
				IsDir:    true,
				Selected: true,
			})
		}
		m.codeWS.ImportModal = workspaceImportModalState{
			Open:              true,
			Gen:               1,
			PreviewLimit:      defaultImportPreviewPageSize,
			TargetMode:        "merge",
			SwitchAfterCreate: true,
			Items:             items,
		}

		pal := uikit.PaletteFor(true)
		theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
		tt := ui.NewTesterWith(func() {
			c := ui.Current()
			c.SetTheme(theme)
			h.Overlays().RenderAll(pal)
		}, 1200, 760, ui.TesterOptions{Dark: true})

		tt.Frame()
		tt.Frame()

		// Unrelated global BumpUI must make ZERO elements in the open Import modal.
		before := tt.Stats()
		uikit.BumpUI()
		tt.Frame()
		if made := tt.Stats().Made - before.Made; made != 0 {
			t.Fatalf("unrelated global BumpUI rebuilt %d elements in ImportModal (want 0)", made)
		}

		// Toggling a single item's Selected flag must NOT bump global UIRev and must NOT rebuild
		// all 24 rows or the enclosing ScrollView (only the toggled checkbox + summary/footer badges).
		uiBefore := uikit.UIRev().Peek()
		before = tt.Stats()
		uikit.Action(func() {
			m.codeWS.ImportModal.Items[0].Selected = false
			m.modalRev.Bump()
		})()
		tt.Frame()
		if uikit.UIRev().Peek() != uiBefore {
			t.Fatalf("toggling import checkbox leaked global UIRev (%d -> %d)", uiBefore, uikit.UIRev().Peek())
		}
		// Full 24-row rebuild would make >240 elements; fine-grained update only touches 1 checkbox + summary + footer.
		if made := tt.Stats().Made - before.Made; made > 40 {
			t.Fatalf("toggling single import checkbox rebuilt too many elements: made=%d (want <= 40, preserving ScrollView & sibling rows)", made)
		}
	})
}

func TestCodeWorkspaceModalOverlayEnterAndExitMotion(t *testing.T) {
	m, h := newTestCodeWSModule(t, true)
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Text("workspace-root")
		})
		h.Overlays().RenderAll(pal)
	}, 1280, 800, ui.TesterOptions{Dark: true})

	hasDialogRole := func() bool {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleDialog {
				return true
			}
		}
		return false
	}

	// Closed state: no dormant Modal/Dialog layers mounted and no active animation.
	tt.Frame()
	tt.Frame()
	if tt.Animating() {
		t.Fatalf("expected idle closed overlays to not animate")
	}
	if hasDialogRole() {
		t.Fatalf("expected zero mounted RoleDialog overlays while all modals are closed")
	}

	cases := []struct {
		name  string
		open  func()
		close func()
	}{
		{
			name: "QuickOpenModal",
			open: func() {
				m.OpenQuickOpenModal()
			},
			close: func() {
				m.codeWS.QuickOpen.Open = false
				m.bumpOverlayVisibility()
			},
		},
		{
			name: "CreateWorkspaceModal",
			open: func() {
				m.OpenCreateWorkspaceModal()
			},
			close: func() {
				m.codeWS.CreateModal.Open = false
				m.bumpOverlayVisibility()
			},
		},
		{
			name: "GitReviewModal",
			open: func() {
				m.ensureGitUI()
				m.gitUI.Review.Open = true
				m.bumpOverlayVisibility(&m.gitRev)
			},
			close: func() {
				m.gitUI.Review.Open = false
				m.bumpOverlayVisibility(&m.gitRev)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Open -> Enter GPU motion must be active immediately on mount frame.
			tc.open()
			tt.Frame()
			if !tt.Animating() {
				t.Fatalf("%s: expected Enter GPU animation (tt.Animating() == true) after opening", tc.name)
			}
			if !hasDialogRole() {
				t.Fatalf("%s: expected RoleDialog mounted while open", tc.name)
			}

			// Settle Enter animation.
			tt.Advance(1500 * time.Millisecond)
			if tt.Animating() {
				t.Fatalf("%s: expected Enter animation to settle after 1500ms", tc.name)
			}

			// Close -> Exit GPU motion must be active on unmount frame.
			tc.close()
			tt.Frame()
			if !tt.Animating() {
				t.Fatalf("%s: expected Exit GPU animation (tt.Animating() == true) after closing", tc.name)
			}

			// Settle Exit animation -> overlay fully unmounted with no dormant Modal layer.
			tt.Advance(500 * time.Millisecond)
			if tt.Animating() {
				t.Fatalf("%s: expected Exit animation to settle after 500ms", tc.name)
			}
			if hasDialogRole() {
				t.Fatalf("%s: expected RoleDialog unmounted after Exit animation completes", tc.name)
			}
		})
	}
}
