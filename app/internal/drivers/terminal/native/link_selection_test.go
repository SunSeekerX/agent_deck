package terminal

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTerminalLinkSelectionAndOpen(t *testing.T) {
	loadLib(t)
	for _, tc := range []struct {
		text, visible, target string
		col                   int
		path                  bool
	}{
		{"地址（api.example.com），继续", "api.example.com", "https://api.example.com", 9, false},
		{"see localhost:5173/path?q=a&v=2.", "localhost:5173/path?q=a&v=2", "http://localhost:5173/path?q=a&v=2", 13, false},
		{"web 127.0.0.1:8080/docs", "127.0.0.1:8080/docs", "http://127.0.0.1:8080/docs", 10, false},
		{"open [::1]:3000/", "[::1]:3000/", "http://[::1]:3000/", 6, false},
		{"see (https://example.org/a_(b)?q=1#x), ok", "https://example.org/a_(b)?q=1#x", "https://example.org/a_(b)?q=1#x", 12, false},
		{"at src/main.go:42:7: error", "src/main.go:42:7", "src/main.go:42:7", 8, true},
		{"at D:\\work\\a.ts(7,2): error", "D:\\work\\a.ts(7,2)", "D:\\work\\a.ts:7:2", 9, true},
		{"read README.md.", "README.md", "README.md", 7, true},
		{"read \"D:\\my work\\report.txt\".", "D:\\my work\\report.txt", "D:\\my work\\report.txt", 13, true},
		{"go \x1b]8;;https://target.example/\x1b\\open this site\x1b]8;;\x1b\\ now", "open this site", "https://target.example/", 9, false},
	} {
		t.Run(tc.visible, func(t *testing.T) {
			var opened []string
			term, err := New(Options{Conn: newPipe(), CopyOnSelect: CopyOnSelectClipboard, OpenLink: func(link string) bool {
				opened = append(opened, link)
				return true
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			tt := newTester(func() { show(term) }, 640, 200)
			term.Feed([]byte(tc.text))
			tt.Frame()
			x, y := cellCenter(term, tc.col, 0)
			tt.ClickAt(x, y)
			if tt.Clipboard() != "" || len(opened) > 0 {
				t.Fatal("ordinary click activated a link")
			}
			tt.ClickAt(x, y)
			if got := tt.Clipboard(); got != tc.visible {
				t.Errorf("selected %q, want %q", got, tc.visible)
			}
			if len(opened) != 0 {
				t.Fatalf("double click opened %q", opened)
			}
			tt.HoldModifiers(ui.Cmd)
			if link, path, _ := term.HoveredLink(); link != tc.target || path != tc.path || tt.Cursor() != style.CursorPointer {
				t.Errorf("hover = %q path=%t cursor=%v, want %q path=%t and pointer", link, path, tt.Cursor(), tc.target, tc.path)
			}
			tt.ClickAt(x, y)
			if !slices.Equal(opened, []string{tc.target}) || len(tt.OpenedURLs()) != 0 {
				t.Errorf("opened %q, system %q", opened, tt.OpenedURLs())
			}
			tt.HoldModifiers(0)
			if link, _, _ := term.HoveredLink(); link != "" {
				t.Errorf("hover remained %q", link)
			}
		})
	}
}

func TestTerminalWrappedDomainSelection(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), CopyOnSelect: CopyOnSelectClipboard})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 380, 200)
	domain := "docs.example.com/" + strings.Repeat("a", term.v.cols) + "?x=2&y=7"
	term.Feed([]byte("see " + domain + ".\r\nnext line"))
	tt.Frame()
	x, y := cellCenter(term, 3, 1)
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	if got := tt.Clipboard(); got != domain {
		t.Errorf("double click = %q, want %q", got, domain)
	}
	tt.ClickAt(x, y)
	if got := tt.Clipboard(); got != "see "+domain+"." {
		t.Errorf("triple click = %q", got)
	}
	tt.ClickAtWith(ui.Cmd, x, y)
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{"https://" + domain}) {
		t.Errorf("system opened %q", got)
	}
}

func TestLinkPreviewTracksChangedOutput(t *testing.T) {
	loadLib(t)
	var previews []string
	term, err := New(Options{Conn: newPipe(), OnHoverLink: func(target string, _ bool, _ ui.Rect) {
		previews = append(previews, target)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 540, 200)
	term.Feed([]byte("one.example.com"))
	tt.Frame()
	x, y := cellCenter(term, 3, 0)
	tt.Move(x, y)
	tt.HoldModifiers(ui.Cmd)
	term.Feed([]byte("\rtwo.example.com"))
	tt.Frame()
	if !slices.Equal(previews, []string{"https://one.example.com", "https://two.example.com"}) {
		t.Fatalf("previews before click: %q", previews)
	}
	tt.ClickAt(x, y)
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{"https://two.example.com"}) {
		t.Fatalf("opened %q", got)
	}
	term.Feed([]byte("\r\x1b[2Kplain"))
	tt.Frame()
	if previews[len(previews)-1] != "" {
		t.Errorf("stale preview: %q", previews)
	}
	tt.ClickAt(x, y)
	if len(tt.OpenedURLs()) != 1 {
		t.Error("cleared link still active")
	}
}

func TestLinkSelectionJitterAndShift(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), CopyOnSelect: CopyOnSelectClipboard})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 620, 200)
	term.Feed([]byte("visit https://example.com?q=1 and more\r\nsecond"))
	tt.Frame()
	x, y := cellCenter(term, 16, 0)
	tt.ClickAt(x, y)
	tt.Press(x, y)
	tt.Move(x+1, y)
	tt.Release(x+1, y)
	if got := tt.Clipboard(); got != "https://example.com?q=1" {
		t.Errorf("jitter changed selection to %q", got)
	}
	x, y = cellCenter(term, 5, 1)
	tt.ClickAtWith(ui.Shift, x, y)
	if got := tt.Clipboard(); got != "https://example.com?q=1 and more\nsecond" {
		t.Errorf("shift extension = %q", got)
	}
}

func TestLinkHitScrollAndEmbeddedHyperlink(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), NoBlink: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 520, 180)
	term.Feed([]byte("example.\x1b]8;;https://other.example/\x1b\\com\x1b]8;;\x1b\\\r\nsecond.example.org\r\n" + strings.Repeat("plain\r\n", term.v.rows)))
	term.mu.Lock()
	term.term.ScrollToTop()
	term.mu.Unlock()
	tt.Frame()
	x, y := cellCenter(term, 1, 0)
	tt.ClickAtWith(ui.Cmd, x, y)
	x2, _ := cellCenter(term, 9, 0)
	tt.ClickAtWith(ui.Cmd, x2, y)
	term.mu.Lock()
	term.term.ScrollBy(1)
	term.mu.Unlock()
	tt.ClickAtWith(ui.Cmd, x, y)
	term.ScrollToBottom()
	tt.Frame()
	tt.ClickAtWith(ui.Cmd, x, y)
	want := []string{"https://example.com", "https://other.example/", "https://second.example.org"}
	if got := tt.OpenedURLs(); !slices.Equal(got, want) {
		t.Errorf("opened %q, want %q", got, want)
	}
}

func TestTerminalDomainDoesNotStealMouseOrCopy(t *testing.T) {
	loadLib(t)
	conn := newPipe()
	term, err := New(Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 540, 200)
	term.Feed([]byte("web.example.com/path?q=2.\r\n\x1b[?1002h\x1b[?1006h"))
	tt.Frame()
	tt.SetClipboard("sentinel")
	x, y := cellCenter(term, 5, 0)
	tt.ClickAt(x, y)
	tt.ClickAtWith(ui.Cmd, x, y)
	if got := conn.take(term); strings.Count(got, "\x1b[<") != 2 {
		t.Errorf("unexpected mouse reports %q", got)
	}
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{"https://web.example.com/path?q=2"}) {
		t.Errorf("opened %q", got)
	}
	term.Feed([]byte("\x1b[?1002l\x1b[?1006l"))
	tt.Frame()
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	if got := tt.Clipboard(); got != "sentinel" {
		t.Fatalf("copy-on-select off changed clipboard: %q", got)
	}
	tt.Command("copy")
	if got := tt.Clipboard(); got != "web.example.com/path?q=2" {
		t.Errorf("manual copy = %q", got)
	}
}

func BenchmarkTerminalLinkHit(b *testing.B) {
	if err := Load(); err != nil {
		b.Fatal(err)
	}
	term, err := New(Options{Conn: newPipe(), OpenLink: func(string) bool { return true }})
	if err != nil {
		b.Fatal(err)
	}
	defer term.Close()
	tt := newTester(func() { show(term) }, 1200, 400)
	term.Feed([]byte("visit docs.example.com/path?q=query#part now"))
	tt.Frame()
	v := term.v
	term.mu.Lock()
	defer term.mu.Unlock()
	for _, name := range []string{"stationary", "moving"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				col := 8
				if name == "moving" {
					col += i % 22
				}
				link, _, _ := v.linkAt(col, 0, true)
				if link != "https://docs.example.com/path?q=query#part" {
					b.Fatal(link)
				}
			}
		})
	}
}
