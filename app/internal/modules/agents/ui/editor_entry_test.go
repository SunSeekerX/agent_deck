package ui

import (
	"context"
	"math"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestEditorDialogStableFirstFrame(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()
	ag := m.agents[0]
	label := i18n.Tf("t_agents_drawer_aria_label", i18n.Args{"title": i18n.Tf("t_agents_drawer_title", i18n.Args{"name": ag.Spec.Name})})
	for _, scale := range []float32{1, 1.25, 1.5} {
		p := uikit.PaletteFor(scale != 1)
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.Render(p) })
			h.Overlays().RenderAll(p)
		}, 1280, 800)
		tt.SetScale(scale)
		tt.Advance(400 * time.Millisecond)
		m.OpenAgentEditor(ag.Key, 0)
		tt.Frame()
		if !m.editorDrawer.paramsCacheHasBuf || m.editorDrawer.paramsCacheVersion != m.editorDrawer.EditBuf.Version() {
			t.Fatal("initial parameter cache missing")
		}
		rect, ok := tt.Find(label)
		if !ok || math.Abs(float64(rect.W-dialogWidthForWindow(1280))) > 1 || math.Abs(float64(rect.H-dialogHeightForWindow(800))) > 1 {
			t.Fatalf("scale %v entered with wrong geometry %+v", scale, rect)
		}
		before := tt.Stats().Made
		for _, delta := range []time.Duration{35, 45, 100, 250} {
			tt.Advance(delta * time.Millisecond)
			if cur, ok := tt.Find(label); !ok || cur != rect {
				t.Fatalf("dialog resized during entry: %+v => %+v", rect, cur)
			}
		}
		if n := tt.Stats().Made - before; n != 0 {
			t.Fatalf("animation remounted %d nodes", n)
		}
		m.CloseEditorDrawer()
		tt.Advance(350 * time.Millisecond)
		tt.Close()
	}
}

func TestEditorLoadsSelectedFileOnce(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	m.LoadDemoData()
	ag := m.agents[0]
	if len(ag.Files) < 2 {
		t.Fatal("expected multi-file demo agent")
	}
	file := ag.Files[1]
	m.demoFiles[file.AbsPath] = "{\"tools\": {\"demo\": true}}"
	gen := m.agentEditorLoadGen
	if err := m.OpenFile(host.EditorOpenRequest{AgentKey: ag.Key, SubTab: 1, FileIndex: 1}); err != nil {
		t.Fatal(err)
	}
	if m.agentEditorLoadGen != gen+1 || m.editorDrawer.LoadedPath != file.AbsPath {
		t.Fatalf("loaded %d times, path %q", m.agentEditorLoadGen-gen, m.editorDrawer.LoadedPath)
	}
	if !m.editorDrawer.tocCacheHasBuf || m.editorDrawer.tocCacheVersion != m.editorDrawer.EditBuf.Version() || len(m.editorDrawer.tocCacheEntries) == 0 {
		t.Fatal("outline missing at load completion")
	}
	if m.isEditorConfigFileDirty(file.AbsPath, 1) {
		t.Fatal("fresh file marked dirty")
	}
	m.editorDrawer.EditBuf.Set("{\"new\":false}")
	if !m.isEditorConfigFileDirty(file.AbsPath, 1) {
		t.Fatal("lost unsaved mark")
	}
	if items := m.editorDrawer.cachedOutlineEntries(); len(items) != 1 || items[0].Label != "new" {
		t.Fatalf("stale outline %+v", items)
	}
}
