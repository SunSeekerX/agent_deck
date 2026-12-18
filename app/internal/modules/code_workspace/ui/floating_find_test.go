package ui

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestFloatingTerminalSearchReactiveStatusAndNoViewportShrink(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	sess := mod.workspaceActiveTerminalSession()
	if sess == nil {
		t.Fatal("expected active demo terminal session")
	}
	ap := sess.activePane()
	if ap == nil {
		t.Fatal("expected active demo terminal pane")
	}
	sess.ensureSearchSignals()
	sess.SearchOpen.Set(false)
	sess.SearchQuery.Set("")
	sess.SearchStatus.Set(terminal.SearchStatus{})

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	active := ui.NewSignal(true)
	defer active.Set(false)

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Show(active.Get, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.renderTerminalSplitNode(pal, sess, sess.Root)
			})
		})
	}, 960, 540, ui.TesterOptions{Dark: true})
	tt.Frame()

	beforeHost := ap.HostHandle
	if !beforeHost.Valid() {
		t.Fatal("expected terminal host element to be mounted and valid")
	}
	beforeRect := beforeHost.Bounds()
	if beforeRect.W <= 0 || beforeRect.H <= 0 {
		t.Fatalf("expected non-empty terminal host bounds before search, got %+v", beforeRect)
	}
	if tt.HasText(i18n.T("t_codews_find_prev")) {
		t.Fatal("expected floating search overlay to stay hidden before Ctrl+F")
	}

	// Open floating search via Ctrl+F: must NOT trigger coarse UIRev bump, shrink, or reparent terminal host.
	revBefore := uikit.UIRev().Peek()
	if !mod.handleTerminalPaneKey(sess.ID, ap.ID, ui.Ctrl, ui.KeyF) {
		t.Fatal("expected Ctrl+F to open floating terminal search")
	}
	tt.Frame()

	if !sess.SearchOpen.Peek() {
		t.Fatal("expected SearchOpen=true after Ctrl+F")
	}
	if uikit.UIRev().Peek() != revBefore {
		t.Fatalf("opening floating search triggered coarse UIRev bump (%d -> %d)", revBefore, uikit.UIRev().Peek())
	}
	if ap.HostHandle != beforeHost || !ap.HostHandle.Valid() {
		t.Fatal("opening floating search reparented or remounted the terminal host container")
	}
	openRect := ap.HostHandle.Bounds()
	if openRect != beforeRect {
		t.Fatalf("opening floating search altered terminal viewport bounds: before=%+v during=%+v", beforeRect, openRect)
	}
	if sess.SearchInput == nil || !sess.SearchInput.Valid() {
		t.Fatal("expected floating search TextInputElement ref to be mounted and valid")
	}
	if !tt.HasText(i18n.T("t_codews_find_prev")) || !tt.HasText(i18n.T("t_codews_find_next")) {
		t.Fatal("expected Prev/Next buttons with clear i18n labels in floating search overlay")
	}
	closeRect, ok := tt.Find(i18n.T("t_common_close_esc"))
	if !ok || closeRect.W <= 0 {
		t.Fatalf("expected floating search close button labeled %q", i18n.T("t_common_close_esc"))
	}
	// Floating card is anchored top-right with RightOffset=18 to clear the scrollbar.
	if rightGap := (beforeRect.X + beforeRect.W) - (closeRect.X + closeRect.W); rightGap < 18 {
		t.Fatalf("expected floating search card right margin >= 18px to clear scrollbar, got %.1f (host=%+v close=%+v)", rightGap, beforeRect, closeRect)
	}

	// Drive search status transitions via fine-grained signals WITHOUT uikit.BumpUI().
	sess.SearchQuery.Set("AgentDeck")
	sess.SearchStatus.Set(terminal.SearchStatus{Text: "AgentDeck", Searching: true})
	tt.Frame()
	if !tt.HasText(i18n.T("t_terminal_search_searching")) {
		t.Fatalf("expected searching indicator %q to render reactively", i18n.T("t_terminal_search_searching"))
	}

	sess.SearchStatus.Set(terminal.SearchStatus{Text: "AgentDeck", Selected: 1, Total: 4})
	tt.Frame()
	if !tt.HasText("1 / 4") {
		t.Fatal("expected reactive match counter '1 / 4'")
	}

	sess.SearchStatus.Set(terminal.SearchStatus{Text: "AgentDeck", Selected: 2, Total: 4})
	tt.Frame()
	if !tt.HasText("2 / 4") {
		t.Fatal("expected reactive match counter '2 / 4'")
	}

	sess.SearchStatus.Set(terminal.SearchStatus{Text: "AgentDeck", Selected: 0, Total: 0, Searching: false})
	tt.Frame()
	if !tt.HasText(i18n.T("t_codews_find_no_match")) {
		t.Fatalf("expected no-match label %q to render reactively", i18n.T("t_codews_find_no_match"))
	}

	if uikit.UIRev().Peek() != revBefore {
		t.Fatalf("reactive search status updates unexpectedly bumped UIRev (%d -> %d)", revBefore, uikit.UIRev().Peek())
	}
	if ap.HostHandle != beforeHost || ap.HostHandle.Bounds() != beforeRect {
		t.Fatalf("terminal host mutated during active search: before=%+v now=%+v", beforeRect, ap.HostHandle.Bounds())
	}

	// Escape inside the focused search input closes the floating overlay without shifting terminal viewport.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if sess.SearchOpen.Peek() {
		t.Fatal("expected Escape inside floating search input to close overlay")
	}
	if tt.HasText(i18n.T("t_codews_find_prev")) {
		t.Fatal("expected floating search overlay buttons removed after Escape")
	}
	if ap.HostHandle != beforeHost || !ap.HostHandle.Valid() {
		t.Fatal("closing floating search reparented or remounted the terminal host container")
	}
	afterRect := ap.HostHandle.Bounds()
	if afterRect != beforeRect {
		t.Fatalf("closing floating search altered terminal viewport bounds: before=%+v after=%+v", beforeRect, afterRect)
	}
}

func TestFloatingTerminalSearchSyncsAcrossSplitPaneSwitch(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	pane1 := &embeddedTermPane{
		ID:           "pane-left",
		Title:        "Left",
		Running:      true,
		DemoLines:    []string{"$ echo alpha"},
		SearchStatus: terminal.SearchStatus{Text: "alpha", Selected: 1, Total: 3},
	}
	pane2 := &embeddedTermPane{
		ID:           "pane-right",
		Title:        "Right",
		Running:      true,
		DemoLines:    []string{"$ echo alpha beta"},
		SearchStatus: terminal.SearchStatus{Text: "alpha", Selected: 2, Total: 7},
	}
	sess := &embeddedTermSession{
		ID:           "ts-split-find",
		CustomTitle:  "Split Find",
		ActivePaneID: pane1.ID,
		Panes: map[string]*embeddedTermPane{
			pane1.ID: pane1,
			pane2.ID: pane2,
		},
		Root: &termkit.SplitNode{
			Axis:   termkit.SplitHorizontal,
			Ratio:  50,
			First:  &termkit.SplitNode{PaneID: pane1.ID},
			Second: &termkit.SplitNode{PaneID: pane2.ID},
		},
	}
	sess.ensureSearchSignals()
	mod.term.Sessions = append(mod.term.Sessions, sess)

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	active := ui.NewSignal(true)
	defer active.Set(false)

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Show(active.Get, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				mod.renderTerminalSplitNode(pal, sess, sess.Root)
			})
		})
	}, 960, 540, ui.TesterOptions{Dark: true})
	tt.Frame()

	rect1Before := pane1.HostHandle.Bounds()
	rect2Before := pane2.HostHandle.Bounds()

	mod.openEmbeddedTerminalSearch(sess)
	sess.SearchQuery.Set("alpha")
	sess.SearchStatus.Set(pane1.SearchStatus)
	tt.Frame()
	if !tt.HasText("1 / 3") {
		t.Fatal("expected initial active split pane match count '1 / 3'")
	}

	// Switching active split pane while floating search is open must synchronize SearchStatus to the new pane.
	sess.setActivePaneID(pane2.ID)
	tt.Frame()
	if sess.ActivePaneID != pane2.ID {
		t.Fatalf("expected ActivePaneID=%q, got %q", pane2.ID, sess.ActivePaneID)
	}
	if !sess.SearchOpen.Peek() {
		t.Fatal("expected floating search to remain open across split pane switch")
	}
	if got := sess.SearchStatus.Peek(); got != pane2.SearchStatus {
		t.Fatalf("expected SearchStatus synced to pane2 %+v, got %+v", pane2.SearchStatus, got)
	}
	if !tt.HasText("2 / 7") {
		t.Fatal("expected floating search overlay to reactively update to pane2 counter '2 / 7'")
	}
	if pane1.HostHandle.Bounds() != rect1Before || pane2.HostHandle.Bounds() != rect2Before {
		t.Fatalf("split pane bounds shifted during floating search: p1 %+v->%+v, p2 %+v->%+v",
			rect1Before, pane1.HostHandle.Bounds(), rect2Before, pane2.HostHandle.Bounds())
	}

	mod.closeEmbeddedTerminalSearch(sess)
	tt.Frame()
	if sess.SearchOpen.Peek() || pane1.SearchStatus.Total != 0 || pane2.SearchStatus.Total != 0 {
		t.Fatalf("expected closeEmbeddedTerminalSearch to reset all pane search states, got open=%v p1=%+v p2=%+v",
			sess.SearchOpen.Peek(), pane1.SearchStatus, pane2.SearchStatus)
	}
}

func TestEmbeddedTerminalScrollbackUsesResolveScrollbackBytes(t *testing.T) {
	if got, want := termkit.ResolveScrollbackBytes(0, 1), termkit.AdaptiveScrollbackBytes(1); got != want {
		t.Fatalf("auto ScrollbackMB=0 got %d bytes, want adaptive %d", got, want)
	}
	if got, want := termkit.ResolveScrollbackBytes(64, 4), 64*1024*1024; got != want {
		t.Fatalf("explicit ScrollbackMB=64 got %d bytes, want %d", got, want)
	}

	raw, err := os.ReadFile("embedded_terminal.go")
	if err != nil {
		t.Fatalf("read embedded_terminal.go: %v", err)
	}
	src := string(raw)
	if !strings.Contains(src, "termkit.ResolveScrollbackBytes(cfg.Terminal.ScrollbackMB, m.totalEmbeddedPaneCount()+1)") {
		t.Fatal("embedded_terminal.go must resolve scrollback via termkit.ResolveScrollbackBytes(cfg.Terminal.ScrollbackMB, ...)")
	}
	if strings.Contains(src, "AdaptiveScrollbackBytes") {
		t.Fatal("embedded_terminal.go should not call legacy AdaptiveScrollbackBytes directly")
	}
}

type escCaptureConn struct {
	mu     sync.Mutex
	tx     bytes.Buffer
	rx     chan []byte
	closed chan struct{}
}

func newEscCaptureConn() *escCaptureConn {
	return &escCaptureConn{rx: make(chan []byte, 16), closed: make(chan struct{})}
}

func (c *escCaptureConn) Read(b []byte) (int, error) {
	select {
	case chunk, ok := <-c.rx:
		if !ok {
			return 0, io.EOF
		}
		return copy(b, chunk), nil
	case <-c.closed:
		return 0, io.EOF
	}
}

func (c *escCaptureConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.tx.Write(b)
	c.mu.Unlock()
	return len(b), nil
}

func (c *escCaptureConn) TakeWritten() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.tx.String()
	c.tx.Reset()
	return out
}

func (c *escCaptureConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

func TestCodeWorkspaceNativeTerminalClickFocusAndEscapeDeliveryToPTY(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	sess := mod.workspaceActiveTerminalSession()
	if sess == nil {
		t.Fatal("expected active workspace terminal session")
	}
	ap := sess.activePane()
	if ap == nil {
		t.Fatal("expected active workspace terminal pane")
	}
	conn := newEscCaptureConn()
	term, err := terminal.New(terminal.Options{
		Conn: conn,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return mod.handleTerminalPaneKey(sess.ID, ap.ID, mods, key)
		},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer func() {
		_ = term.Close()
		_ = conn.Close()
	}()
	ap.Term = term
	ap.ScrollbarTracker = termkit.NewScrollbarTracker()
	ap.Running = true
	ap.Exited = false
	ap.PendingFocus = false
	sess.ensureSearchSignals()
	sess.SearchOpen.Set(false)

	var shellEscCalls int
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		ui.Current().SetTheme(theme)
		ui.Shortcut(0, ui.KeyEscape, func() { shellEscCalls++ })
		mod.HandleShortcut()
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.renderTerminalSplitNode(pal, sess, sess.Root)
		})
	}, 960, 540, ui.TesterOptions{Dark: true})
	tt.Frame()

	// Feed real ConPTY startup banner (filtered as in production).
	var filter termkit.ConPTYOutputFilter
	conn.rx <- filter.Filter([]byte("\x1b[1t\x1b[c\x1b[?1004h\x1b[?9001hREADY\r\n"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if strings.Contains(term.Text(), "READY") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	b := ap.ViewHandle.Bounds()
	if b.W <= 0 || b.H <= 0 {
		t.Fatalf("expected valid terminal view bounds, got %+v", b)
	}
	tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
	tt.Frame()
	if !ap.ViewHandle.Focused() {
		t.Fatal("clicking inside workspace native terminal did not focus terminal.View")
	}

	// Wait for focus-in (\x1b[I) emitted asynchronously by terminal.View's internal OnFocus handler.
	var focusBytes string
	focusDeadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(focusDeadline) {
		focusBytes += conn.TakeWritten()
		if strings.Contains(focusBytes, "\x1b[I") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(focusBytes, "\x1b[I") {
		t.Fatalf("terminal.View did not emit focus-in \\x1b[I (OnFocus may have been overwritten!); got %q", focusBytes)
	}

	// Press Esc with search closed: must deliver raw \x1b to PTY and NOT invoke shell Escape shortcut.
	if !mod.HasFocusedTerminal() {
		t.Fatal("expected mod.HasFocusedTerminal() == true while embedded terminal focused")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	deadline = time.Now().Add(1 * time.Second)
	var gotEsc string
	for time.Now().Before(deadline) {
		gotEsc += conn.TakeWritten()
		if strings.Contains(gotEsc, "\x1b") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if gotEsc != "\x1b" {
		t.Fatalf("expected raw \\x1b delivered to PTY on Esc, got %q (shellEscCalls=%d)", gotEsc, shellEscCalls)
	}
	if shellEscCalls != 0 {
		t.Fatalf("expected shell Escape shortcut not to fire while terminal focused, got %d", shellEscCalls)
	}

	// Open search via Ctrl+F, return focus to terminal, press Esc: must close search without sending \x1b.
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Frame()
	if !sess.isSearchOpen() {
		t.Fatal("Ctrl+F did not open workspace terminal search")
	}
	ap.ViewHandle.Focus()
	tt.Frame()
	// 焦点报告和按键经同一个异步写队列。用内存连接里的标记分隔两批，避免把迟到的焦点报告当作 Esc。
	drain := func() string {
		t.Helper()
		const marker = "<input-drained>"
		term.Send([]byte(marker))
		var written strings.Builder
		until := time.Now().Add(time.Second)
		for time.Now().Before(until) {
			written.WriteString(conn.TakeWritten())
			if data, ok := strings.CutSuffix(written.String(), marker); ok {
				return data
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("terminal input queue did not flush: %q", written.String())
		return ""
	}
	drain()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if sess.isSearchOpen() {
		t.Fatal("Esc from terminal pane did not close active workspace terminal search")
	}
	if leaked := drain(); leaked != "" {
		t.Fatalf("Esc closing search must not leak bytes to PTY, got %q", leaked)
	}
}

func TestWorkspaceTearOutReattachAutoFocusesMainWindowTerminal(t *testing.T) {
	mod, _ := newTestCodeWSModule(t, true)
	sess := mod.workspaceActiveTerminalSession()
	if sess == nil {
		t.Fatal("expected active workspace terminal session")
	}
	ap := sess.activePane()
	if ap == nil {
		t.Fatal("expected active workspace terminal pane")
	}
	conn := newEscCaptureConn()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer func() {
		_ = term.Close()
		_ = conn.Close()
	}()
	ap.Term = term
	ap.ScrollbarTracker = termkit.NewScrollbarTracker()
	ap.Running = true
	ap.Exited = false
	ap.PendingFocus = false
	sess.ensureSearchSignals()

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

	if err := mod.TearOutWorkspaceSession(sess.ID, true, false); err != nil {
		t.Fatalf("TearOutWorkspaceSession: %v", err)
	}
	entry := mod.term.TearOutWindows[sess.ID]
	if entry == nil {
		t.Fatal("expected tear-out window entry created")
	}
	if !ap.PendingFocus {
		t.Fatal("expected PendingFocus=true before tear-out window mounts terminal")
	}

	floatTT := ui.NewTesterWith(func() {
		ui.Current().SetTheme(theme)
		mod.renderWorkspaceTearOutWindow(entry)
	}, 900, 560, ui.TesterOptions{Dark: true})
	floatTT.Frame()
	if !ap.ViewHandle.Valid() {
		t.Fatal("expected tear-out terminal ViewHandle valid after floatTT.Frame()")
	}
	if ap.PendingFocus {
		t.Fatal("expected tear-out window mount to consume PendingFocus")
	}
	floatHandle := ap.ViewHandle

	mod.ReattachWorkspaceSession(sess.ID)
	if !ap.PendingFocus {
		t.Fatal("ReattachWorkspaceSession cleared PendingFocus on dying tear-out handle instead of deferring to main window")
	}
	if ap.ViewHandle == floatHandle {
		t.Fatal("ReattachWorkspaceSession left stale tear-out ViewHandle attached")
	}
	floatTT.Close()

	mainTT := ui.NewTesterWith(func() {
		ui.Current().SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			mod.renderTerminalSplitNode(pal, sess, sess.Root)
		})
	}, 960, 540, ui.TesterOptions{Dark: true})
	t.Cleanup(mainTT.Close)
	mainTT.Frame()

	if !ap.ViewHandle.Valid() {
		t.Fatal("expected main window terminal ViewHandle valid after reattach")
	}
	if ap.ViewHandle == floatHandle {
		t.Fatal("main window reused stale tear-out handle")
	}
	if ap.PendingFocus {
		t.Fatal("expected main window mount to consume PendingFocus")
	}
	if !mod.HasFocusedTerminal() {
		t.Fatal("expected main window terminal to receive keyboard focus after reattach")
	}
}
