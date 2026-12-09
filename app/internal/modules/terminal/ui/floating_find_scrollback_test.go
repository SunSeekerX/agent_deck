package ui

import (
	"bytes"
	"context"
	"fmt"
	"io"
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

type findTestConn struct {
	mu     sync.Mutex
	tx     bytes.Buffer
	rx     chan []byte
	closed chan struct{}
}

func newFindTestConn() *findTestConn {
	return &findTestConn{
		rx:     make(chan []byte, 16),
		closed: make(chan struct{}),
	}
}

func (c *findTestConn) Read(b []byte) (int, error) {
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

func (c *findTestConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.tx.Write(b)
	c.mu.Unlock()
	return len(b), nil
}

func (c *findTestConn) TakeWritten() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.tx.String()
	c.tx.Reset()
	return out
}
func (c *findTestConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

func TestFloatingTerminalFindLiveStatusSplitSyncSelectAllAndNoResize(t *testing.T) {
	i18n.SetActive("en")

	mod, _ := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	sess := &terminalSession{
		ID:           "sess-find",
		CustomTitle:  "Find Test",
		ActivePaneID: "pane-a",
		Panes:        make(map[string]*terminalPane),
		CreatedAt:    time.Now(),
		LastActiveAt: time.Now(),
	}

	makePane := func(id, payload string) (*terminalPane, *findTestConn) {
		conn := newFindTestConn()
		var pane *terminalPane
		term, err := terminal.New(terminal.Options{
			Conn: conn,
			OnSearch: func(st terminal.SearchStatus) {
				if pane != nil {
					pane.setSearchStatus(st)
				}
				if sess.ActivePaneID == id {
					sess.searchStatusSignal().Set(st)
				}
			},
			OnKey: func(mods ui.Modifiers, key ui.Key) bool {
				return mod.handleTerminalPaneKey(sess.ID, id, mods, key)
			},
		})
		if err != nil {
			t.Fatalf("terminal.New(%s): %v", id, err)
		}
		pane = &terminalPane{
			ID:               id,
			Term:             term,
			Running:          true,
			ScrollbarTracker: termkit.NewScrollbarTracker(),
			CreatedAt:        time.Now(),
		}
		t.Cleanup(func() {
			_ = term.Close()
			_ = conn.Close()
		})
		conn.rx <- []byte(payload)
		return pane, conn
	}

	paneA, _ := makePane("pane-a", "NEEDLE_ALPHA one\r\nNEEDLE_ALPHA two\r\nNEEDLE_ALPHA three\r\n")
	paneB, _ := makePane("pane-b", "only one NEEDLE_ALPHA here\r\n")

	sess.Panes[paneA.ID] = paneA
	sess.Panes[paneB.ID] = paneB
	sess.Root = &termkit.SplitNode{PaneID: paneA.ID}
	if !sess.Root.SplitPane(paneA.ID, paneB.ID, termkit.SplitHorizontal) {
		t.Fatal("failed to build split layout")
	}
	mod.ws.Sessions = []*terminalSession{sess}
	mod.ws.ActiveSessionID = sess.ID

	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
	}, 1200, 760)
	tt.SetLocale("en")

	// Wait for both terminals to ingest test payloads.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if strings.Contains(paneA.Term.Text(), "NEEDLE_ALPHA three") && strings.Contains(paneB.Term.Text(), "NEEDLE_ALPHA here") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(paneA.Term.Text(), "NEEDLE_ALPHA three") {
		t.Fatalf("paneA did not render payload: %q", paneA.Term.Text())
	}

	paneA.ViewHandle.Focus()
	tt.Frame()
	beforeBounds := paneA.ViewHandle.Bounds()
	if beforeBounds.H <= 0 {
		t.Fatalf("expected positive terminal height before find, got %+v", beforeBounds)
	}

	// Open floating find via Ctrl+F -> must NOT resize terminal viewport.
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Frame()
	if !sess.SearchOpen {
		t.Fatal("Ctrl+F did not open floating find")
	}
	afterBounds := paneA.ViewHandle.Bounds()
	if afterBounds.H != beforeBounds.H || afterBounds.W != beforeBounds.W {
		t.Fatalf("floating find resized terminal viewport: before=%+v after=%+v", beforeBounds, afterBounds)
	}
	if sess.SearchInput == nil || !sess.SearchInput.Focused() {
		t.Fatal("floating find input was not auto-focused on open")
	}

	// Type search query -> OnSearch updates SearchStatus signal live to 3 matches.
	sess.searchQuerySignal().Set("NEEDLE_ALPHA")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		st := sess.searchStatusSignal().Peek()
		if st.Total == 3 && !st.Searching {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stA := sess.searchStatusSignal().Peek()
	if stA.Total != 3 || stA.Selected != 1 {
		t.Fatalf("paneA floating find status mismatch: got %+v, want Total=3 Selected=1", stA)
	}
	wantCountA := i18n.Tf("t_codews_find_count", i18n.Args{"cur": 1, "total": 3})
	if _, ok := tt.Find(wantCountA); !ok {
		t.Fatalf("floating find UI did not render live count %q; texts=%q", wantCountA, tt.Texts())
	}

	// Switching active split pane syncs search from paneA to paneB.
	sess.ActivePaneID = paneB.ID
	mod.syncSessionSearchToActivePane(sess)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		st := sess.searchStatusSignal().Peek()
		if st.Total == 1 && !st.Searching {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stB := sess.searchStatusSignal().Peek(); stB.Total != 1 {
		t.Fatalf("paneB synced search status mismatch: got %+v, want Total=1", stB)
	}
	if paneA.Term.SearchStatus().Total != 0 {
		t.Fatalf("paneA search was not cleared when switching active pane: %+v", paneA.Term.SearchStatus())
	}

	// Pressing Ctrl+F again focuses and selects all text in the floating input.
	paneB.ViewHandle.Focus()
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Frame()
	if sess.SearchInput == nil || !sess.SearchInput.Focused() {
		t.Fatal("second Ctrl+F did not refocus floating find input")
	}
	selStart, selEnd := sess.SearchInput.TextSelection()
	if selStart != 0 || selEnd != len("NEEDLE_ALPHA") {
		t.Fatalf("second Ctrl+F did not select all query text: got (%d, %d), want (0, %d)", selStart, selEnd, len("NEEDLE_ALPHA"))
	}

	// Pressing Esc closes floating find, clears search, and refocuses active terminal pane.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if sess.SearchOpen {
		t.Fatal("Esc did not close floating find")
	}
	if !paneB.ViewHandle.Focused() {
		t.Fatal("Esc did not restore focus to active terminal pane")
	}
	if paneB.Term.SearchStatus().Total != 0 {
		t.Fatalf("Esc did not end terminal search: %+v", paneB.Term.SearchStatus())
	}
}

func TestFloatingTerminalFindRendersInQuakeAndTearOutWindows(t *testing.T) {
	i18n.SetActive("en")

	mod, _ := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// Quake window floating find.
	quakeSess := mod.ensureQuakeSession()
	if quakeSess == nil {
		t.Fatal("ensureQuakeSession returned nil")
	}
	mod.openSessionSearch(quakeSess)
	ttQuake := ui.NewTester(func() {
		mod.renderQuakeWindow()
	}, 960, 480)
	ttQuake.SetLocale("en")
	ttQuake.Frame()
	if _, ok := ttQuake.Find(i18n.T("t_terminal_search_label")); !ok {
		t.Fatalf("Quake window did not render floating find overlay; texts=%q", ttQuake.Texts())
	}

	// Tear-out window floating find.
	tearSess := &terminalSession{
		ID:           "sess-tearout-find",
		CustomTitle:  "TearOut Find",
		ActivePaneID: "pane-to",
		Root:         &termkit.SplitNode{PaneID: "pane-to"},
		Panes: map[string]*terminalPane{
			"pane-to": {
				ID:        "pane-to",
				Running:   true,
				DemoLines: []string{"demo tearout output"},
				CreatedAt: time.Now(),
			},
		},
		TornOut:      true,
		CreatedAt:    time.Now(),
		LastActiveAt: time.Now(),
	}
	mod.openSessionSearch(tearSess)
	entry := &tearOutWindowEntry{Session: tearSess}
	ttTear := ui.NewTester(func() {
		mod.renderTearOutWindow(entry)
	}, 960, 540)
	ttTear.SetLocale("en")
	ttTear.Frame()
	if _, ok := ttTear.Find(i18n.T("t_terminal_search_label")); !ok {
		t.Fatalf("Tear-out window did not render floating find overlay; texts=%q", ttTear.Texts())
	}
}

func TestScrollbackBufferLimitUIAndClamping(t *testing.T) {
	i18n.SetActive("en")

	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.OpenTerminalAppearanceDrawer(2)
	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
		h.Overlays().RenderAll(pal)
	}, 1360, 1400)
	tt.SetLocale("en")
	tt.Frame()

	// Scroll the Interaction tab down until the Engine & Session scrollback controls are in view.
	drawerPt := ui.Point{X: 1120, Y: 500}
	for range 20 {
		rChip, ok1 := tt.Find("256 MB")
		rApply, ok2 := tt.Find(i18n.T("t_term_cfg_scrollback_apply"))
		if ok1 && ok2 && rChip.Y > 160 && rApply.Y+rApply.H < 1340 {
			break
		}
		tt.Scroll(drawerPt, 0, 240)
	}

	// Click 256 MB preset chip.
	if err := tt.Click("256 MB"); err != nil {
		t.Fatalf("failed to click 256 MB preset chip: %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.ScrollbackMB; got != 256 {
		t.Fatalf("after 256 MB chip: ScrollbackMB=%d, want 256", got)
	}
	if _, ok := tt.Find(i18n.Tf("t_term_cfg_scrollback_effective", i18n.Args{"mb": 256})); !ok {
		t.Fatalf("effective scrollback badge did not update to 256 MB")
	}
	if got := termkit.ResolveScrollbackBytes(mod.cfg().Terminal.ScrollbackMB, 1); got != 256<<20 {
		t.Fatalf("ResolveScrollbackBytes(256, 1) = %d, want %d", got, 256<<20)
	}

	// Click Auto preset chip (0 -> effective 128 MB).
	if err := tt.Click(i18n.T("t_term_cfg_scrollback_auto")); err != nil {
		t.Fatalf("failed to click auto scrollback chip: %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.ScrollbackMB; got != 0 {
		t.Fatalf("after auto chip: ScrollbackMB=%d, want 0", got)
	}
	if got := mod.cfg().Terminal.EffectiveScrollbackMB(); got != appcfg.DefaultTerminalScrollbackMB {
		t.Fatalf("after auto chip: EffectiveScrollbackMB=%d, want %d", got, appcfg.DefaultTerminalScrollbackMB)
	}

	// Custom MB below minimum clamps to MinTerminalScrollbackMB (4).
	mod.ws.Appearance.ScrollbackCustomDraft = "2"
	uikit.BumpUI()
	tt.Frame()
	if err := tt.Click(i18n.T("t_term_cfg_scrollback_apply")); err != nil {
		t.Fatalf("failed to click apply scrollback button (min clamp): %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.ScrollbackMB; got != appcfg.MinTerminalScrollbackMB {
		t.Fatalf("min clamp: ScrollbackMB=%d, want %d", got, appcfg.MinTerminalScrollbackMB)
	}

	// Custom MB above maximum clamps to MaxTerminalScrollbackMB (512).
	mod.ws.Appearance.ScrollbackCustomDraft = "999"
	uikit.BumpUI()
	tt.Frame()
	if err := tt.Click(i18n.T("t_term_cfg_scrollback_apply")); err != nil {
		t.Fatalf("failed to click apply scrollback button (max clamp): %v", err)
	}
	tt.Frame()
	if got := mod.cfg().Terminal.ScrollbackMB; got != appcfg.MaxTerminalScrollbackMB {
		t.Fatalf("max clamp: ScrollbackMB=%d, want %d", got, appcfg.MaxTerminalScrollbackMB)
	}
}

func TestLocalOutputSearchLiftedTruncationCap(t *testing.T) {
	mod, _ := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	var sb strings.Builder
	for i := range 2500 {
		fmt.Fprintf(&sb, "line-%04d LONG_FIND_TOKEN payload\n", i)
	}
	rec := &localTermRecorder{stopCh: make(chan struct{})}
	rec.buf.WriteString(sb.String())

	pane := &terminalPane{
		ID:        "pane-long",
		Running:   true,
		CreatedAt: time.Now(),
	}
	sess := &terminalSession{
		ID:           "sess-long-out",
		ActivePaneID: pane.ID,
		Panes: map[string]*terminalPane{
			pane.ID: pane,
		},
	}
	lp := mod.ensureLocalParity()
	lp.Recorders[sess.ID] = rec
	lp.OutputSearchQuery = "LONG_FIND_TOKEN"

	mod.refreshLocalOutputSearchMatches(sess, pane)
	if got := len(lp.OutputMatches); got != 2000 {
		t.Fatalf("expected lifted output search cap to return 2000 matches (not truncated at 200), got %d", got)
	}
}

func TestTerminalModuleClickFocusAndEscapeDeliveryToPTY(t *testing.T) {
	i18n.SetActive("en")

	mod, _ := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	conn := newFindTestConn()
	sess := &terminalSession{
		ID:           "sess-esc",
		CustomTitle:  "Esc Test",
		ActivePaneID: "pane-esc",
		Panes:        make(map[string]*terminalPane),
		CreatedAt:    time.Now(),
		LastActiveAt: time.Now(),
	}
	var pane *terminalPane
	term, err := terminal.New(terminal.Options{
		Conn: conn,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return mod.handleTerminalPaneKey(sess.ID, "pane-esc", mods, key)
		},
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer func() {
		_ = term.Close()
		_ = conn.Close()
	}()
	pane = &terminalPane{
		ID:               "pane-esc",
		Term:             term,
		Running:          true,
		ScrollbarTracker: termkit.NewScrollbarTracker(),
		CreatedAt:        time.Now(),
	}
	sess.Panes[pane.ID] = pane
	sess.Root = &termkit.SplitNode{PaneID: pane.ID}
	mod.ws.Sessions = []*terminalSession{sess}
	mod.ws.ActiveSessionID = sess.ID

	var shellEscCalls int
	pal := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Shortcut(0, ui.KeyEscape, func() { shellEscCalls++ })
		mod.HandleShortcut()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Canvas)).Children(func() {
			mod.Render(pal)
		})
	}, 1000, 680)
	tt.SetLocale("en")
	tt.Frame()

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

	b := pane.ViewHandle.Bounds()
	if b.W <= 0 || b.H <= 0 {
		t.Fatalf("expected valid terminal view bounds, got %+v", b)
	}
	tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
	tt.Frame()
	if !pane.ViewHandle.Focused() {
		t.Fatal("clicking inside terminal module view did not focus terminal.View")
	}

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
		t.Fatalf("terminal.View did not emit focus-in \\x1b[I; got %q", focusBytes)
	}

	// Press Esc with search closed: must deliver raw \x1b to PTY.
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

	// Open search via Ctrl+F, click back to terminal, press Esc: must close search without leaking \x1b.
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Frame()
	if !sess.SearchOpen {
		t.Fatal("Ctrl+F did not open terminal search")
	}
	pane.ViewHandle.Focus()
	tt.Frame()
	conn.TakeWritten()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if sess.SearchOpen {
		t.Fatal("Esc from terminal pane did not close active terminal search")
	}
	time.Sleep(30 * time.Millisecond)
	if leaked := conn.TakeWritten(); leaked != "" {
		t.Fatalf("Esc closing search must not leak bytes to PTY, got %q", leaked)
	}
}

func TestTerminalTearOutReattachAutoFocusesMainWindow(t *testing.T) {
	mod, _ := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	sess := mod.activeTerminalSession()
	if sess == nil {
		t.Fatal("expected active demo terminal session")
	}
	ap := sess.activePane()
	if ap == nil {
		t.Fatal("expected active demo terminal pane")
	}
	conn := newFindTestConn()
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

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)

	if err := mod.TearOutSessionWithOptions(sess.ID, true, false); err != nil {
		t.Fatalf("TearOutSessionWithOptions: %v", err)
	}
	entry := mod.ws.TearOutWindows[sess.ID]
	if entry == nil {
		t.Fatal("expected tear-out window entry created")
	}
	if !ap.PendingFocus {
		t.Fatal("expected PendingFocus=true before tear-out window mounts terminal")
	}

	floatTT := ui.NewTesterWith(func() {
		ui.Current().SetTheme(theme)
		mod.renderTearOutWindow(entry)
	}, 900, 560, ui.TesterOptions{Dark: true})
	floatTT.Frame()
	if !ap.ViewHandle.Valid() {
		t.Fatal("expected tear-out terminal ViewHandle valid after floatTT.Frame()")
	}
	floatHandle := ap.ViewHandle

	mod.ReattachTearOutSession(sess.ID)
	if !ap.PendingFocus {
		t.Fatal("ReattachTearOutSession cleared PendingFocus on dying tear-out handle")
	}
	if ap.ViewHandle == floatHandle {
		t.Fatal("ReattachTearOutSession left stale tear-out ViewHandle attached")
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

	if !ap.ViewHandle.Valid() || ap.ViewHandle == floatHandle || ap.PendingFocus {
		t.Fatalf("main window failed to re-mount and focus reattached terminal: valid=%v same=%v pending=%v",
			ap.ViewHandle.Valid(), ap.ViewHandle == floatHandle, ap.PendingFocus)
	}
	if !mod.HasFocusedTerminal() {
		t.Fatal("expected main window terminal to hold focus after reattach")
	}
}
