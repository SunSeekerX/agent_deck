package termtheme

import (
	"image"
	"io"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type scrollbarViewConn struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (c *scrollbarViewConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *scrollbarViewConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *scrollbarViewConn) Resize(int, int) error       { return nil }
func (c *scrollbarViewConn) Close() error {
	_ = c.w.Close()
	return c.r.Close()
}

func TestTerminalScrollbarKeepsNativeHoverAndResizes(t *testing.T) {
	for _, mode := range []string{"always", "hover"} {
		t.Run(mode, func(t *testing.T) {
			r, w := io.Pipe()
			conn := &scrollbarViewConn{r: r, w: w}
			term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true, NoBlink: true, Theme: terminal.DarkTheme(), DarkTheme: terminal.DarkTheme()})
			if err != nil {
				_ = conn.Close()
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = term.Close() })
			tracker := termkit.NewScrollbarTracker()
			tc := appcfg.DefaultConfig().Terminal
			tc.ScrollbarMode = mode
			tc.ScrollbarStyle = "square"
			tc.ScrollbarTrack = "always"
			var cache ScopedTerminalThemeCache
			tt := ui.NewTester(func() {
				RenderTerminalView("scrollbar-view", term, nil, tc, style.Hex("#d8dee9"), true, tracker, &cache, nil)
			}, 480, 240)
			frame := func() { tt.Frame(); tt.Frame() }
			frame()
			cols, rows := term.Size()
			tracker.SetViewportSize(cols, rows)
			data := []byte(strings.Repeat("output\r\n", 100))
			term.Feed(data)
			tracker.FeedBytes(data)
			frame()
			before := scrollbarStripPixels(tt.Image())
			tt.MoveTo(ui.Point{X: 180, Y: 100})
			frame()
			inside := scrollbarStripPixels(tt.Image())
			if inside == 0 {
				t.Fatal("entering the terminal hides the scrollbar: native hover handler was replaced")
			}
			tt.MoveTo(ui.Point{X: 600, Y: 300})
			frame()
			after := scrollbarStripPixels(tt.Image())
			if mode == "always" && (before == 0 || after == 0) {
				t.Fatalf("always mode must paint outside hover: before=%d after=%d", before, after)
			}
			if mode == "hover" && (before != 0 || after != 0) {
				t.Fatalf("hover mode must hide outside hover: before=%d after=%d", before, after)
			}
			if mode == "always" {
				tt.Resize(480, 360)
				frame()
				_, wantRows := term.Size()
				_, gotRows, _, _ := tracker.Snapshot()
				if gotRows != wantRows {
					t.Fatalf("retained view resize left tracker at %d rows; terminal has %d", gotRows, wantRows)
				}
			}
		})
	}
}

func scrollbarStripPixels(img *image.RGBA) int {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y + 10; y < b.Max.Y-10; y++ {
		bg := img.RGBAAt(b.Max.X-30, y)
		for x := b.Max.X - 10; x < b.Max.X; x++ {
			if img.RGBAAt(x, y) != bg {
				n++
			}
		}
	}
	return n
}
