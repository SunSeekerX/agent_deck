package termtheme

import (
	"image"
	"io"
	"testing"

	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestRenderTerminalViewDynamicOnRemountPreservesLiveOutputRefresh(t *testing.T) {
	r, w := io.Pipe()
	conn := &scrollbarViewConn{r: r, w: w}
	term, err := terminal.New(terminal.Options{
		Conn:          conn,
		NoExitMessage: true,
		NoBlink:       true,
		Theme:         terminal.DarkTheme(),
		DarkTheme:     terminal.DarkTheme(),
	})
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })

	tracker := termkit.NewScrollbarTracker()
	tc := appcfg.DefaultConfig().Terminal
	var cache ScopedTerminalThemeCache
	modeSig := ui.NewSignal(0)
	var handle ui.Element
	mountCount := 0

	tt := ui.NewTester(func() {
		ui.DynamicOn(modeSig.Get, func(_ int) {
			RenderTerminalViewWithMount(
				"remount-term", term, &handle, tc,
				style.Hex("#d8dee9"), true, tracker, &cache, nil,
				func(_ ui.Element) {
					mountCount++
				},
			)
		})
	}, 480, 200)

	pump := func() {
		for range 4 {
			tt.Frame()
		}
	}

	pump()
	if mountCount != 1 || !handle.Valid() {
		t.Fatalf("expected initial mountCount=1 and valid handle, got mountCount=%d valid=%v", mountCount, handle.Valid())
	}

	// 1. Trigger a ui.DynamicOn replacement for the exact same *terminal.Terminal
	// (mirrors maximizing/restoring bottom dock, splitting panes, toggling sidebar/theme).
	modeSig.Set(1)
	pump()
	if mountCount != 2 || !handle.Valid() {
		t.Fatalf("expected remount mountCount=2 and valid handle, got mountCount=%d valid=%v", mountCount, handle.Valid())
	}

	// Capture screen before feeding text (should be blank background).
	beforePixels := countNonUniformTerminalPixels(tt.Image())

	// 2. Feed live output WITHOUT hovering or resizing.
	// If old ui.OnCleanup wiped t.draw to nil, this feed will never trigger a repaint.
	term.Feed([]byte("LIVE_OUTPUT_AFTER_DYNAMIC_REMOUNT_12345\r\n"))
	pump()

	afterPixels := countNonUniformTerminalPixels(tt.Image())
	if afterPixels <= beforePixels {
		t.Fatalf("terminal did not repaint live output after ui.DynamicOn remount: before=%d after=%d", beforePixels, afterPixels)
	}
	if len(tt.Untracked()) != 0 {
		t.Fatalf("expected 0 untracked reads, got %v", tt.Untracked())
	}
}

func countNonUniformTerminalPixels(img *image.RGBA) int {
	b := img.Bounds()
	if b.Empty() {
		return 0
	}
	bg := img.RGBAAt(b.Max.X-20, b.Max.Y-20)
	diff := 0
	for y := b.Min.Y + 4; y < b.Max.Y-4; y++ {
		for x := b.Min.X + 4; x < b.Max.X-20; x++ {
			if img.RGBAAt(x, y) != bg {
				diff++
			}
		}
	}
	return diff
}
