package ui

import (
	"context"
	"path/filepath"
	"testing"

	termemu "agent_deck/internal/drivers/terminal/emu"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"github.com/egoist/mygo/ui"
)

func TestSSHCustomThemeUpdateInvalidatesLineCacheKey(t *testing.T) {
	dir := t.TempDir()
	schemesPath := filepath.Join(dir, "config", "terminal_themes.json")

	schemeV1 := termkit.ColorScheme{
		ID:         "custom:corp-dark",
		Name:       "Corp Dark",
		Source:     "custom",
		Background: "#10131A",
		Foreground: "#22CC66",
		Cursor:     "#38BDF8",
		Palette: [16]string{
			"#10131A", "#F87171", "#4ADE80", "#FACC15",
			"#60A5FA", "#C084FC", "#22D3EE", "#E2E8F0",
			"#475569", "#FCA5A5", "#86EFAC", "#FDE047",
			"#93C5FD", "#D8B4FE", "#67E8F9", "#F8FAFC",
		},
		IsDark: true,
	}
	if err := termkit.SaveCustomSchemesAtomic(schemesPath, []termkit.ColorScheme{schemeV1}); err != nil {
		t.Fatal(err)
	}

	h := newStubSSHHost(false)
	h.dataDir = dir
	h.cfg.Terminal.ThemeMode = "dark"
	h.cfg.Terminal.ThemePreset = schemeV1.ID
	h.cfg.Terminal.DarkThemePreset = schemeV1.ID

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())

	pal1, key1 := m.resolveSSHTerminalPalette(true, "auto")

	// 填充行渲染缓存，模拟已有终端文字
	w := &terminalWidgetState{
		fontSize:   13,
		fontFamily: "Consolas",
		lineCache:  map[uint64]cachedLinePaint{},
	}
	line := termemu.SnapshotLine{
		AbsIndex: 0,
		Hash:     42,
		Cells: []termemu.SnapshotCell{
			{Text: "A", Width: 1, Fg: termemu.CellColor{Default: true}, Bg: termemu.CellColor{Default: true}},
		},
	}
	baseFont := ui.Font{Family: "Consolas", Size: 13, Weight: 400}
	boldFont := ui.Font{Family: "Consolas", Size: 13, Weight: 700}
	paint1 := w.cachedRunsForLine(line, pal1, true, key1, false, "", "", nil, baseFont, boldFont)
	if len(paint1.runs) == 0 || paint1.runs[0].color != pal1.Fg {
		t.Fatalf("expected initial cached run color=%+v, got %+v", pal1.Fg, paint1.runs)
	}

	// 同名同 ID 更新前景色并落盘，随后重载自定义配色
	schemeV2 := schemeV1
	schemeV2.Foreground = "#FFAA33"
	if err := termkit.SaveCustomSchemesAtomic(schemesPath, []termkit.ColorScheme{schemeV2}); err != nil {
		t.Fatal(err)
	}
	m.loadCustomTerminalSchemes()

	pal2, key2 := m.resolveSSHTerminalPalette(true, "auto")
	if pal2.Fg == pal1.Fg {
		t.Fatalf("expected updated foreground color after reload, both=%+v", pal2.Fg)
	}
	if key2 == key1 {
		t.Fatalf("expected SSH terminal palette cache key to change when custom theme colors update: both=%q", key1)
	}
	paint2 := w.cachedRunsForLine(line, pal2, true, key2, false, "", "", nil, baseFont, boldFont)
	if len(paint2.runs) == 0 || paint2.runs[0].color != pal2.Fg {
		t.Fatalf("cachedRunsForLine reused stale text color: got %+v want %+v", paint2.runs[0].color, pal2.Fg)
	}
}
