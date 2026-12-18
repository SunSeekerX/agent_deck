package termtheme

import (
	"io"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTerminalStickyScrollOverlayJumpAndReturnToBottom(t *testing.T) {
	r, w := io.Pipe()
	conn := &scrollbarViewConn{r: r, w: w}
	term, err := terminal.New(terminal.Options{
		Conn:          conn,
		NoExitMessage: true,
		NoBlink:       true,
		Scrollback:    1 << 20,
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
	tc.DisableStickyScroll = false
	tc.StickyScrollMaxLines = 2
	tc.DisableScrollbarCommandMarks = false
	var cache ScopedTerminalThemeCache

	tt := ui.NewTester(func() {
		RenderTerminalView("sticky-view", term, nil, tc, style.Hex("#d8dee9"), true, tracker, &cache, nil)
	}, 640, 260)
	defer tt.Close()

	frame := func() { tt.Frame(); tt.Frame() }
	frame()

	// Run npm run dev with enough output to push command line off the top of viewport.
	stream := "\x1b]133;A\aPS D:\\app> \x1b]133;B\anpm run dev\r\n\x1b]633;E;npm run dev\x07\x1b]133;C\a" +
		strings.Repeat("  VITE v6.0.0 ready in 120 ms\r\n", 36)
	term.Feed([]byte(stream))
	tracker.FeedBytes([]byte(stream))
	frame()

	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("unexpected untracked signal reads during sticky render: %v", u)
	}
	if !tt.HasText("npm run dev") {
		t.Fatal("expected sticky command label 'npm run dev' when command scrolled out of viewport")
	}

	// Click the sticky command bar to anchor-jump directly back to row 0.
	if err := tt.Click("npm run dev"); err != nil {
		t.Fatalf("click sticky command: %v", err)
	}
	frame()

	if pos := term.ScrollPosition(); pos.Offset != 0 {
		t.Fatalf("clicking sticky command did not anchor-jump to row 0: %+v", pos)
	}
	if tt.HasText(i18n.T("t_term_sticky_running")) {
		t.Fatal("sticky bar should hide once the command's own start row is visible at top")
	}

	// Return-to-bottom floating pill should now be visible; clicking it returns to live bottom.
	backLbl := i18n.T("t_term_sticky_back_bottom")
	if !tt.HasText(backLbl) {
		t.Fatal("expected return-to-bottom pill after jumping up to command anchor")
	}
	if err := tt.Click(backLbl); err != nil {
		t.Fatalf("click return-to-bottom pill: %v", err)
	}
	frame()
	if pos := term.ScrollPosition(); !pos.AtBottom {
		t.Fatalf("clicking return-to-bottom pill did not return to bottom: %+v", pos)
	}
	if !tt.HasText("npm run dev") {
		t.Fatal("sticky bar should reappear after returning to live bottom output")
	}
	if u := tt.Untracked(); len(u) != 0 {
		t.Fatalf("unexpected untracked signal reads after interactions: %v", u)
	}
}

func TestTerminalStickyScrollRespectsDisabledConfig(t *testing.T) {
	r, w := io.Pipe()
	conn := &scrollbarViewConn{r: r, w: w}
	term, err := terminal.New(terminal.Options{
		Conn:          conn,
		NoExitMessage: true,
		NoBlink:       true,
		Scrollback:    1 << 20,
		Theme:         terminal.DarkTheme(),
		DarkTheme:     terminal.DarkTheme(),
	})
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })

	tc := appcfg.DefaultConfig().Terminal
	tc.DisableStickyScroll = true
	var cache ScopedTerminalThemeCache

	tt := ui.NewTester(func() {
		RenderTerminalView("sticky-off", term, nil, tc, style.Hex("#d8dee9"), true, nil, &cache, nil)
	}, 520, 220)
	defer tt.Close()

	tt.Frame()
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\anpm run dev\r\n\x1b]633;E;npm run dev\x07\x1b]133;C\a" + strings.Repeat("line\r\n", 30)))
	tt.Frame()
	tt.Frame()

	if tt.HasText(i18n.T("t_term_sticky_running")) {
		t.Fatal("sticky command bar must not render when DisableStickyScroll is true")
	}
}
