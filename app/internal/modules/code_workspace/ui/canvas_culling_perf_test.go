package ui

import (
	"fmt"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

func makeMockCanvasTermSession(id, title, wsKey string) *embeddedTermSession {
	pane := &embeddedTermPane{
		ID:          "tp-" + id,
		Title:       title,
		Running:     false,
		LazyPending: true,
		DemoLines:   []string{"$ ready " + title},
		TailPreview: []string{"$ ready " + title},
	}
	return &embeddedTermSession{
		ID:           id,
		CustomTitle:  title,
		AutoTitle:    title,
		WorkspaceKey: wsKey,
		AgentID:      "shell",
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*embeddedTermPane{pane.ID: pane},
		ActivePaneID: pane.ID,
		Activity:     "idle",
	}
}

func TestCanvasViewportFrustumCullingAndReentry(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutCanvas
	m.codeWS.Data.Canvas = codews.SpatialCanvasState{
		CamX:           0,
		CamY:           0,
		Zoom:           1.0,
		MinimapVisible: false,
		CodePanelOpen:  false,
		Initialized:    true,
	}
	wsKey := m.activeWorkspaceScopeKey()
	sVis := makeMockCanvasTermSession("ts-vis", "VisibleCard", wsKey)
	sOff1 := makeMockCanvasTermSession("ts-off1", "OffscreenCardOne", wsKey)
	sOff2 := makeMockCanvasTermSession("ts-off2", "OffscreenCardTwo", wsKey)
	sStackOff := makeMockCanvasTermSession("ts-st-off", "OffscreenStackCard", wsKey)
	m.term.Sessions = []*embeddedTermSession{sVis, sOff1, sOff2, sStackOff}
	visDir := t.TempDir()
	offDir := t.TempDir()
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{
		{ID: "z-vis", Name: "VisibleZone", Path: visDir},
		{ID: "z-off", Name: "OffscreenZone", Path: offDir},
	}
	m.codeWS.Data.Canvas.Zones = []codews.CanvasZone{
		{FolderID: "z-vis", Title: "VisibleZone", X: 20, Y: 20, W: 700, H: 460},
		{FolderID: "z-off", Title: "OffscreenZone", X: 5200, Y: 20, W: 700, H: 460},
	}
	m.codeWS.Data.Canvas.Windows = []codews.CanvasWindow{
		{ID: "w-vis", Kind: "term", FolderID: "z-vis", SessionID: sVis.ID, Title: "VisibleCard", X: 60, Y: 80, W: 520, H: 340, Z: 1},
		{ID: "w-off1", Kind: "term", FolderID: "z-off", SessionID: sOff1.ID, Title: "OffscreenCardOne", X: 3000, Y: 80, W: 520, H: 340, Z: 2},
		{ID: "w-off2", Kind: "term", FolderID: "z-off", SessionID: sOff2.ID, Title: "OffscreenCardTwo", X: 6000, Y: 80, W: 520, H: 340, Z: 3},
		{ID: "w-st-off", Kind: "term", FolderID: "z-off", SessionID: sStackOff.ID, Title: "OffscreenStackCard", StackGroup: "win", X: 8200, Y: 80, W: 520, H: 340, Z: 4},
	}
	m.codeWS.CanvasViewportW = 1440
	m.codeWS.CanvasViewportH = 880

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		m.renderWorkspaceCanvasLayout(pal)
	}, 1440, 880, ui.TesterOptions{Dark: true})

	// Frame 1: only VisibleCard and VisibleZone are mounted; offscreen windows & stacks are completely skipped.
	tt.Frame()
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in canvas frustum render, got %v", tt.Untracked())
	}
	if !tt.HasText("VisibleCard") {
		t.Fatal("expected VisibleCard to render inside viewport")
	}
	if tt.HasText("OffscreenCardOne") || tt.HasText("OffscreenCardTwo") || tt.HasText("OffscreenStackCard") {
		t.Fatal("expected offscreen canvas windows and offscreen stacks to be culled and skipped")
	}
	if !tt.HasText(visDir) {
		t.Fatal("expected visible zone path to render inside canvas world")
	}
	if tt.HasText(offDir) {
		t.Fatal("expected offscreen zone card to be culled from canvas world")
	}
	tr := &canvasVisibleTracker{}
	m.refreshVisibleCanvasTracker(tr, 1440, 880)
	if len(tr.zones) != 1 || tr.zones[0] != "z-vis" || len(tr.free) != 1 || tr.free[0] != "w-vis" || len(tr.stacks) != 0 {
		t.Fatalf("unexpected visible tracker sets: zones=%v stacks=%v free=%v", tr.zones, tr.stacks, tr.free)
	}

	// Pan camera so OffscreenCardOne (x=3000) enters viewport and VisibleCard (x=60) leaves viewport.
	m.codeWS.Data.Canvas.CamX = -2920
	m.markCanvasDirty()
	tt.Frame()
	if !tt.HasText("OffscreenCardOne") {
		t.Fatal("expected OffscreenCardOne to restore rendering immediately upon panning into viewport")
	}
	if tt.HasText("VisibleCard") {
		t.Fatal("expected VisibleCard to be culled once panned far offscreen")
	}

	// Drag OffscreenCardTwo into the current viewport world range [2920..4360] and verify instant mounting.
	wOff2 := m.findCanvasWindowByID("w-off2")
	if wOff2 == nil {
		t.Fatal("O(1) findCanvasWindowByID returned nil for w-off2")
	}
	wOff2.X = 3600
	m.markCanvasGeomDirty()
	tt.Frame()
	if !tt.HasText("OffscreenCardTwo") {
		t.Fatal("expected dragged-in OffscreenCardTwo to render immediately")
	}

	// Pan to OffscreenStackCard (x=8200) and verify stacked card also mounts immediately.
	m.codeWS.Data.Canvas.CamX = -8100
	m.markCanvasDirty()
	tt.Frame()
	if !tt.HasText("OffscreenStackCard") {
		t.Fatal("expected OffscreenStackCard to render immediately upon panning into viewport")
	}
}

func TestCanvasO1IndexLookupAndDirectMutationHealing(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	wsKey := m.activeWorkspaceScopeKey()
	m.term.Sessions = nil
	m.codeWS.Data.Canvas.Zones = make([]codews.CanvasZone, 10)
	for i := 0; i < 10; i++ {
		m.codeWS.Data.Canvas.Zones[i] = codews.CanvasZone{
			FolderID: fmt.Sprintf("zone-%d", i),
			Title:    fmt.Sprintf("Zone %d", i),
			X:        float32(i * 1500),
			Y:        0,
			W:        1200,
			H:        600,
		}
	}
	m.codeWS.Data.Canvas.Windows = make([]codews.CanvasWindow, 0, 160)
	for i := 0; i < 160; i++ {
		sid := fmt.Sprintf("ts-idx-%d", i)
		m.term.Sessions = append(m.term.Sessions, makeMockCanvasTermSession(sid, fmt.Sprintf("Card-%d", i), wsKey))
		group := ""
		if i%4 == 0 {
			group = "win"
		}
		m.codeWS.Data.Canvas.Windows = append(m.codeWS.Data.Canvas.Windows, codews.CanvasWindow{
			ID:         fmt.Sprintf("win-%d", i),
			Kind:       "term",
			FolderID:   fmt.Sprintf("zone-%d", i%10),
			SessionID:  sid,
			Title:      fmt.Sprintf("Card-%d", i),
			StackGroup: group,
			X:          float32(i * 2200),
			Y:          80,
			W:          520,
			H:          340,
			Z:          i + 1,
		})
	}
	m.canvasRev.Bump()

	for i := 0; i < 160; i++ {
		id := fmt.Sprintf("win-%d", i)
		w := m.findCanvasWindowByID(id)
		if w == nil || w.ID != id {
			t.Fatalf("findCanvasWindowByID(%q) = %+v", id, w)
		}
	}
	for i := 0; i < 10; i++ {
		fid := fmt.Sprintf("zone-%d", i)
		z := m.findCanvasZoneByFolderID(fid)
		if z == nil || z.FolderID != fid {
			t.Fatalf("findCanvasZoneByFolderID(%q) = %+v", fid, z)
		}
	}
	g := m.computeCanvasStackGeom("zone-0::win")
	if !g.valid || len(g.memberIdx) == 0 {
		t.Fatalf("expected valid stack geom for zone-0::win, got %+v", g)
	}

	// Verify O(1) lookup heals cleanly even if a caller mutates slice order without bumping canvasRev.
	m.codeWS.Data.Canvas.Windows[0], m.codeWS.Data.Canvas.Windows[159] = m.codeWS.Data.Canvas.Windows[159], m.codeWS.Data.Canvas.Windows[0]
	if w := m.findCanvasWindowByID("win-159"); w == nil || w.ID != "win-159" {
		t.Fatalf("expected self-healing lookup after swap, got %+v", w)
	}
}

func BenchmarkCanvasPanOffscreenScaling(b *testing.B) {
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

	for _, totalWins := range []int{4, 16, 64, 160} {
		b.Run(fmt.Sprintf("Windows_%d", totalWins), func(b *testing.B) {
			m := New()
			h := newStubCodeWSHost(b.TempDir(), true)
			if err := m.Init(h); err != nil {
				b.Fatalf("Init: %v", err)
			}
			m.codeWS.Data.LayoutMode = codews.LayoutCanvas
			m.codeWS.Data.Canvas = codews.SpatialCanvasState{
				CamX:           0,
				CamY:           0,
				Zoom:           1.0,
				MinimapVisible: false,
				CodePanelOpen:  false,
				Initialized:    true,
			}
			wsKey := m.activeWorkspaceScopeKey()
			m.term.Sessions = make([]*embeddedTermSession, 0, totalWins)
			m.codeWS.Data.Canvas.Zones = nil
			m.codeWS.Data.Canvas.Windows = make([]codews.CanvasWindow, 0, totalWins)
			for i := 0; i < totalWins; i++ {
				sid := fmt.Sprintf("ts-pan-%d", i)
				title := fmt.Sprintf("Term-%d", i)
				m.term.Sessions = append(m.term.Sessions, makeMockCanvasTermSession(sid, title, wsKey))
				m.codeWS.Data.Canvas.Windows = append(m.codeWS.Data.Canvas.Windows, codews.CanvasWindow{
					ID:        fmt.Sprintf("w-pan-%d", i),
					Kind:      "term",
					SessionID: sid,
					Title:     title,
					X:         float32(60 + i*2200),
					Y:         80,
					W:         520,
					H:         340,
					Z:         i + 1,
				})
			}
			m.codeWS.CanvasViewportW = 1440
			m.codeWS.CanvasViewportH = 880

			tt := ui.NewTesterWith(func() {
				c := ui.Current()
				c.SetTheme(theme)
				m.renderWorkspaceCanvasLayout(pal)
			}, 1440, 880, ui.TesterOptions{Dark: true})

			// Warm up initial mount & layout before timing pan frames.
			tt.Frame()
			tt.Frame()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				// Oscillate camera gently within [0, -160] so exactly 1 window stays visible while N-1 stay offscreen.
				m.codeWS.Data.Canvas.CamX = -float32((i % 16) * 10)
				m.bumpCanvasPose()
				tt.Frame()
			}
		})
	}
}
