package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestWorkspaceCMDPathWarningCopiesOriginal(t *testing.T) {
	m, h := newTestCodeWSModule(t, true)
	paths := []string{`C:\My Dir\!USER!.txt`}
	if !m.warnCMDPathPaste(paths, termkit.LaunchSpec{Command: []string{"cmd.exe"}}) {
		t.Fatal("CMD file paste was not consumed")
	}
	if len(h.toasts) == 0 || len(h.copiedTexts) != 0 {
		t.Fatal("expected a warning without an automatic clipboard write")
	}
	notice := h.toasts[len(h.toasts)-1]
	if notice.Action == "" || notice.OnAction == nil {
		t.Fatal("missing copy-original action")
	}
	notice.OnAction()
	if len(h.copiedTexts) != 1 || h.copiedTexts[0] != paths[0] {
		t.Fatalf("original path was changed: %v", h.copiedTexts)
	}
}

type stubWindowControlPort struct {
	lastState   int
	lastPercent int
	calls       int
}

func (s *stubWindowControlPort) SetTaskbarProgress(state int, percent int) {
	s.lastState = state
	s.lastPercent = percent
	s.calls++
}
func (s *stubWindowControlPort) SetAlwaysOnTop(bool)                          {}
func (s *stubWindowControlPort) IsAlwaysOnTop() bool                          { return false }
func (s *stubWindowControlPort) ToggleFullScreen()                            {}
func (s *stubWindowControlPort) IsFullScreen() bool                           { return false }
func (s *stubWindowControlPort) SetWindowOpacity(float64)                     {}
func (s *stubWindowControlPort) WindowOpacity() float64                       { return 1 }
func (s *stubWindowControlPort) UpdateJumpList([]host.JumpListTaskItem) error { return nil }
func (s *stubWindowControlPort) NativeWindowHandle() uintptr                  { return 0 }

func TestWorkspaceEmbeddedTerminalSearchStateAndRender(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	sess := mod.workspaceActiveTerminalSession()
	if sess == nil {
		t.Fatal("expected active demo terminal session")
	}
	ap := sess.activePane()
	if ap == nil {
		t.Fatal("expected active demo terminal pane")
	}

	// Ctrl+F via pane key handler opens floating search overlay
	if !mod.handleTerminalPaneKey(sess.ID, ap.ID, ui.Ctrl, ui.KeyF) {
		t.Fatal("expected Ctrl+F to be handled by embedded terminal pane")
	}
	sess.ensureSearchSignals()
	if !sess.SearchOpen.Peek() {
		t.Fatal("expected SearchOpen=true after Ctrl+F")
	}

	sess.SearchQuery.Set("AgentDeck")
	ap.SearchStatus = terminal.SearchStatus{Selected: 2, Total: 5}
	sess.SearchStatus.Set(ap.SearchStatus)

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.setWorkspaceLayoutMode(codews.LayoutTermOnly)
		mod.Render(pal)
		h.Overlays().RenderAll(pal)
	}, 1200, 720, ui.TesterOptions{Dark: true})
	tt.Frame()

	if !tt.HasText("2 / 5") {
		t.Fatal("expected floating terminal search bar match counter '2 / 5' to render")
	}
	if !tt.HasText(i18n.T("t_codews_find_prev")) || !tt.HasText(i18n.T("t_codews_find_next")) {
		t.Fatal("expected Prev/Next search buttons to render")
	}

	// Escape closes floating search overlay
	if !mod.handleTerminalPaneKey(sess.ID, ap.ID, 0, ui.KeyEscape) {
		t.Fatal("expected Escape to close active search bar")
	}
	if sess.SearchOpen.Peek() {
		t.Fatal("expected SearchOpen=false after Escape")
	}
}

func TestWorkspacePasteSafetyGuardAndModalLifecycle(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	sess := mod.workspaceActiveTerminalSession()
	pane := sess.activePane()
	if sess == nil || pane == nil {
		t.Fatal("expected active demo session and pane")
	}

	// 1. Multi-line paste triggers confirmation modal instead of direct paste
	beforeLines := len(pane.DemoLines)
	if !mod.handleEmbeddedTerminalPasteText(sess.ID, pane, "echo line1\necho line2") {
		t.Fatal("expected multi-line paste to be intercepted")
	}
	if !mod.term.PasteConfirm.Open {
		t.Fatal("expected PasteConfirm modal to open for multi-line paste")
	}
	if len(pane.DemoLines) != beforeLines {
		t.Fatal("multi-line paste wrote to terminal before user confirmation")
	}
	if mod.term.PasteConfirm.LineCount != 2 || !mod.term.PasteConfirm.IsMultiLine {
		t.Fatalf("unexpected PasteConfirm metadata: %+v", mod.term.PasteConfirm)
	}

	// Render modal in headless mode
	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		h.Overlays().RenderAll(pal)
	}, 1200, 720, ui.TesterOptions{})
	tt.Frame()
	if !tt.HasText(i18n.T("t_term_paste_confirm_title")) || !tt.HasText(i18n.T("t_term_paste_btn_single_line")) {
		t.Fatal("expected PasteConfirm modal title and single-line action button to render")
	}

	// 2. Single-line confirm flattens newlines and wipes modal preview memory
	mod.confirmPasteModal(true)
	if mod.term.PasteConfirm.Open || mod.term.PasteConfirm.PendingText != "" || mod.term.PasteConfirm.Preview != "" {
		t.Fatal("expected PasteConfirm state and sensitive text wiped after confirm")
	}
	if len(pane.DemoLines) != beforeLines+1 || !strings.Contains(pane.DemoLines[len(pane.DemoLines)-1], "echo line1 echo line2") {
		t.Fatalf("expected collapsed single-line paste appended, got %v", pane.DemoLines)
	}

	// 3. Control-character stripping notifies user and blocks native PSReadLine bypass
	rawEvil := "echo safe\x1b[201~evil"
	dec := termkit.EvaluatePasteSafety(rawEvil, false, mod.terminalPastePolicy())
	if !dec.HasUnsafeControl || strings.ContainsRune(dec.Text, '\x1b') {
		t.Fatal("expected unsafe control sequence to be removed from the paste snapshot")
	}
	h.toasts = nil
	mod.handleEmbeddedTerminalPasteText(sess.ID, pane, rawEvil)
	if len(h.toasts) == 0 {
		t.Fatal("expected stripped control char notice toast")
	}

	// 4. Read-only mode blocks paste and emits read-only blocked toast
	mod.toggleEmbeddedPaneReadOnly(pane)
	h.toasts = nil
	beforeRO := len(pane.DemoLines)
	mod.handleEmbeddedTerminalPasteText(sess.ID, pane, "whoami")
	if len(pane.DemoLines) != beforeRO {
		t.Fatal("read-only pane accepted paste")
	}
	if len(h.toasts) == 0 || h.toasts[0].Description != i18n.T("t_term_act_readonly_blocked") {
		t.Fatalf("expected read-only blocked toast, got %+v", h.toasts)
	}
}

func TestWorkspaceTerminalLinkSecurityGuard(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	sess := mod.workspaceActiveTerminalSession()
	pane := sess.activePane()

	// 1. Remote UNC path is blocked with warning toast and does not open confirm modal
	h.toasts = nil
	if !mod.handleTerminalLinkOpen(pane, `\\evil-server\share\payload.txt`) {
		t.Fatal("expected remote UNC link to be intercepted")
	}
	if mod.term.LinkConfirm.Open {
		t.Fatal("blocked remote UNC must not offer confirmation modal")
	}
	if len(h.toasts) == 0 {
		t.Fatal("expected warning toast for blocked remote UNC")
	}

	// 2. Relative/traversal file:// URI is blocked
	h.toasts = nil
	if !mod.handleTerminalLinkOpen(pane, "file:///C:/repo/../../Windows/System32/cmd.exe") {
		t.Fatal("expected relative traversal file:// URI to be intercepted")
	}
	if mod.term.LinkConfirm.Open || len(h.toasts) == 0 {
		t.Fatalf("expected traversal file:// blocked with toast, modal=%v toasts=%d", mod.term.LinkConfirm.Open, len(h.toasts))
	}

	// 3. Executable local path triggers confirmation modal
	if !mod.handleTerminalLinkOpen(pane, `C:\tools\installer.ps1`) {
		t.Fatal("expected executable path to be intercepted for confirmation")
	}
	if !mod.term.LinkConfirm.Open || mod.term.LinkConfirm.ReasonCode != "executable_ext" {
		t.Fatalf("expected LinkConfirm executable_ext modal, got %+v", mod.term.LinkConfirm)
	}
	mod.closeLinkConfirmModal()

	// 4. Untrusted URI scheme triggers confirmation modal
	if !mod.handleTerminalLinkOpen(pane, "ms-msdt:/id") {
		t.Fatal("expected untrusted URI scheme to be intercepted for confirmation")
	}
	if !mod.term.LinkConfirm.Open || mod.term.LinkConfirm.ReasonCode != "untrusted_scheme" {
		t.Fatalf("expected LinkConfirm untrusted_scheme modal, got %+v", mod.term.LinkConfirm)
	}

	// Render link confirmation modal
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		h.Overlays().RenderAll(pal)
	}, 1200, 720, ui.TesterOptions{Dark: true})
	tt.Frame()
	if !tt.HasText(i18n.T("t_term_link_confirm_title")) || !tt.HasText(i18n.T("t_term_link_btn_open")) {
		t.Fatal("expected LinkConfirm modal title and open button to render")
	}
	mod.closeLinkConfirmModal()

	// 5. Safe HTTPS link passes through (returns false so mygo opens with default browser)
	if mod.handleTerminalLinkOpen(pane, "https://example.com/docs") {
		t.Fatal("expected safe ASCII https link to pass through without blocking")
	}

	// 6. IDN homograph HTTPS link triggers confirmation modal with Punycode warning
	if !mod.handleTerminalLinkOpen(pane, "https://\u0430pple.com/login") {
		t.Fatal("expected IDN homograph link to require confirmation")
	}
	if !mod.term.LinkConfirm.Open || !strings.Contains(mod.term.LinkConfirm.IDNWarning, "xn--") {
		t.Fatalf("expected Punycode IDN warning in LinkConfirm, got %+v", mod.term.LinkConfirm)
	}
	mod.closeLinkConfirmModal()

	// 7. Safe local source file resolves and jumps via StatPath hook
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "app.go")
	if err := os.WriteFile(srcFile, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	pane.WorkDir = tmpDir
	pane.Spec.DisplayDir = tmpDir
	pane.Spec.IsWSL = false
	done := make(chan struct{}, 1)
	mod.term.StatPath = os.Stat
	mod.uiUpdateHook = func(fn func()) {
		fn()
		select {
		case done <- struct{}{}:
		default:
		}
	}
	if !mod.handleTerminalLinkOpen(pane, "app.go:2:1") {
		t.Fatal("expected local source link to be handled")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for local source link JumpToLocation callback")
	}
	if !equalPath(mod.codeWS.ActiveTabPath, srcFile) {
		t.Fatalf("expected active tab opened at %s, got %s (pending=%s:%d)",
			srcFile, mod.codeWS.ActiveTabPath, mod.pendingJumpPath, mod.pendingJumpLine)
	}
	if tab := mod.activeCodeTab(); tab == nil || tab.State == nil || tab.State.CursorPos().Line != 1 {
		t.Fatalf("expected cursor jumped to line 2 (0-based 1), got tab=%+v", tab)
	}
}

func TestWorkspaceEngineAlignmentProgressExitPolicySplitAndEnv(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	wc := &stubWindowControlPort{}
	host.ProvideService[host.WindowControlPort](h, wc)

	// 1. Taskbar progress aggregation across active embedded panes
	s1 := mod.term.Sessions[0]
	s2 := mod.term.Sessions[1]
	p1 := s1.activePane()
	p2 := s2.activePane()
	p1.Progress = termkit.ProgressReport{State: termkit.ProgressNormal, Percent: 40}
	p2.Progress = termkit.ProgressReport{State: termkit.ProgressError, Percent: 75}
	mod.syncWorkspaceTaskbarProgress()
	if wc.lastState != int(termkit.ProgressError) || wc.lastPercent != 75 {
		t.Fatalf("expected aggregated Error 75%%, got state=%d pct=%d", wc.lastState, wc.lastPercent)
	}

	// Clearing panes resets taskbar progress to Cleared (0)
	p1.Progress = termkit.ProgressReport{}
	p2.Exited = true
	mod.syncWorkspaceTaskbarProgress()
	if wc.lastState != int(termkit.ProgressCleared) || wc.lastPercent != 0 {
		t.Fatalf("expected taskbar progress cleared, got state=%d pct=%d", wc.lastState, wc.lastPercent)
	}

	// 2. Close-on-exit 4-state policy matrix
	if shouldAutoCloseOnExit("never", 0, false) {
		t.Fatal("never policy must not auto-close")
	}
	if !shouldAutoCloseOnExit("graceful", 0, false) || shouldAutoCloseOnExit("graceful", 1, false) {
		t.Fatal("graceful policy should close only on exit code 0")
	}
	if !shouldAutoCloseOnExit("always", 1, true) {
		t.Fatal("always policy must always auto-close")
	}
	if !shouldAutoCloseOnExit("automatic", 0, false) || shouldAutoCloseOnExit("automatic", 0, true) || shouldAutoCloseOnExit("automatic", 2, false) {
		t.Fatal("automatic policy mismatch")
	}

	// 3. Env builder injects WT_SESSION, WT_PROFILE_ID, and WSLENV without leaking PATH
	builtEnv := buildEmbeddedPTYEnv(nil, "guid-1234", "prof-pwsh", map[string]string{"MY_FLAG": "1"}, false)
	envMap := map[string]string{}
	for _, kv := range builtEnv {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[strings.ToUpper(k)] = v
		}
	}
	if envMap["WT_SESSION"] != "guid-1234" || envMap["WT_PROFILE_ID"] != "prof-pwsh" || envMap["MY_FLAG"] != "1" {
		t.Fatalf("missing injected session env vars: WT_SESSION=%q WT_PROFILE_ID=%q MY_FLAG=%q",
			envMap["WT_SESSION"], envMap["WT_PROFILE_ID"], envMap["MY_FLAG"])
	}
	if !strings.Contains(envMap["WSLENV"], "WT_SESSION") || !strings.Contains(envMap["WSLENV"], "MY_FLAG") {
		t.Fatalf("expected WSLENV to include WT_SESSION and MY_FLAG, got %q", envMap["WSLENV"])
	}

	// 4. OSC 133 CommandHistoryRing LastCommandOutput copy helper
	p1.CommandHistory = termkit.NewCommandHistoryRing(16)
	sniffer := termkit.NewTerminalStreamSniffer(termkit.StreamCallbacks{})
	sniffer.SetCommandHistory(p1.CommandHistory)
	sniffer.Feed([]byte("\x1b]133;A\x07PS> \x1b]133;B\x07echo hi\x1b]133;C\x07hello-osc133\n\x1b]133;D;0\x07"))
	h.copiedTexts = nil
	mod.copyEmbeddedPaneLastOutput(p1)
	if len(h.copiedTexts) != 1 || strings.TrimSpace(h.copiedTexts[0]) != "hello-osc133" {
		t.Fatalf("expected LastCommandOutput 'hello-osc133' copied, got %v", h.copiedTexts)
	}

	// 5. Swap / Flip split helpers
	pExtra := &embeddedTermPane{ID: "tp-extra", Running: true}
	s1.Panes[pExtra.ID] = pExtra
	if !s1.Root.SplitPane(p1.ID, pExtra.ID, termkit.SplitHorizontal) {
		t.Fatal("failed to split test root")
	}
	if !mod.flipEmbeddedSplitOrientation(s1, p1.ID) || s1.Root.Axis != termkit.SplitVertical {
		t.Fatal("expected flipEmbeddedSplitOrientation to toggle Horizontal -> Vertical")
	}
	if !mod.swapEmbeddedPaneNext(s1, p1.ID) || s1.Root.First.PaneID != pExtra.ID {
		t.Fatal("expected swapEmbeddedPaneNext to swap pane positions")
	}

	// 6. ScrollMultiplier & ClipboardRead config wiring
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollMultiplier = 2.0
		c.Terminal.ClipboardReadMode = "deny"
	})
	sm := mod.resolveTerminalScrollMultiplier()
	if sm.Precision != 2.0 || sm.Discrete != 6.0 {
		t.Fatalf("unexpected scroll multiplier: %+v", sm)
	}
	if mod.resolveTerminalClipboardRead() != terminal.ClipboardDeny {
		t.Fatalf("expected ClipboardDeny, got %v", mod.resolveTerminalClipboardRead())
	}
}

func TestWorkspaceTearOutScrollMultiplierHotSync(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	conn := newEscCaptureConn()
	var scrolled []int
	term, err := terminal.New(terminal.Options{
		Conn:             conn,
		NoExitMessage:    true,
		NoBlink:          true,
		ScrollMultiplier: mod.resolveTerminalScrollMultiplier(),
		OnScroll: func(rows int) bool {
			scrolled = append(scrolled, rows)
			return true
		},
	})
	if err != nil {
		_ = conn.Close()
		t.Fatalf("terminal.New: %v", err)
	}
	t.Cleanup(func() {
		_ = term.Close()
		_ = conn.Close()
	})

	pane := &embeddedTermPane{
		ID:               "ws-tearout-scroll",
		Term:             term,
		Running:          true,
		ScrollbarTracker: termkit.NewScrollbarTracker(),
	}
	sess := &embeddedTermSession{
		ID:           "ws-sess-tearout-scroll",
		ActivePaneID: pane.ID,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*embeddedTermPane{pane.ID: pane},
	}
	if mod.term.TearOutWindows == nil {
		mod.term.TearOutWindows = map[string]*wsTearOutEntry{}
	}
	mod.term.TearOutWindows[sess.ID] = &wsTearOutEntry{Session: sess}

	var termEl ui.Element
	tt := ui.NewTester(func() {
		terminal.View(term).Ref(&termEl).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 400, 240)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	b := termEl.Bounds()
	mid := ui.Point{X: b.X + b.W*0.5, Y: b.Y + b.H*0.5}
	notchDY := float32(40)
	switch runtime.GOOS {
	case "windows":
		notchDY = 99
	case "linux":
		notchDY = 50
	}

	tt.Wheel(mid, 0, -notchDY, false, 0)
	tt.Frame()

	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollMultiplier = 2.0
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "terminal_appearance"})
	tt.Wheel(mid, 0, -notchDY, false, 0)
	tt.Frame()

	if len(scrolled) != 2 || scrolled[0] != -3 || scrolled[1] != -6 {
		t.Fatalf("workspace tearout terminal wheel rows = %v, want [-3 -6]", scrolled)
	}
}

func TestWorkspaceScrollMultiplierFineGrainedHotSyncFrom0999To10(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollMultiplier = 0.999
	})
	mod.captureTerminalAppearanceFingerprints()

	conn := newEscCaptureConn()
	var scrolled []int
	term, err := terminal.New(terminal.Options{
		Conn:             conn,
		NoExitMessage:    true,
		NoBlink:          true,
		ScrollMultiplier: mod.resolveTerminalScrollMultiplier(),
		OnScroll: func(rows int) bool {
			scrolled = append(scrolled, rows)
			return true
		},
	})
	if err != nil {
		_ = conn.Close()
		t.Fatalf("terminal.New: %v", err)
	}
	t.Cleanup(func() {
		_ = term.Close()
		_ = conn.Close()
	})

	pane := &embeddedTermPane{
		ID:               "ws-fine-scroll",
		Term:             term,
		Running:          true,
		ScrollbarTracker: termkit.NewScrollbarTracker(),
	}
	sess := &embeddedTermSession{
		ID:           "ws-sess-fine-scroll",
		ActivePaneID: pane.ID,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*embeddedTermPane{pane.ID: pane},
	}
	mod.term.Sessions = append(mod.term.Sessions, sess)

	var termEl ui.Element
	tt := ui.NewTester(func() {
		terminal.View(term).Ref(&termEl).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 400, 240)
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()

	// Switching 0.999 -> 1.0 before the first notch must hot-sync so the first notch scrolls 3 rows (not 2).
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollMultiplier = 1.0
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "terminal_appearance"})

	b := termEl.Bounds()
	mid := ui.Point{X: b.X + b.W*0.5, Y: b.Y + b.H*0.5}
	notchDY := float32(40)
	switch runtime.GOOS {
	case "windows":
		notchDY = 99
	case "linux":
		notchDY = 50
	}
	tt.Wheel(mid, 0, -notchDY, false, 0)
	tt.Frame()

	if len(scrolled) != 1 || scrolled[0] != -3 {
		t.Fatalf("first notch after 0.999 -> 1.0 hot-sync = %v, want [-3]", scrolled)
	}
}

func TestWorkspaceMarkdownCodeBlockPasteAndRunCallbacks(t *testing.T) {
	mod, h := newTestCodeWSModule(t, true)
	sess := mod.workspaceActiveTerminalSession()
	pane := sess.activePane()
	if sess == nil || pane == nil {
		t.Fatal("expected active demo session")
	}

	// 1. OnPaste fills active workspace terminal without trailing newline
	before := len(pane.DemoLines)
	mod.handleMarkdownCodePaste("go test ./...\r\n")
	if len(pane.DemoLines) != before+1 || pane.DemoLines[len(pane.DemoLines)-1] != "$ go test ./..." {
		t.Fatalf("expected markdown paste into active workspace pane without newline, got %v", pane.DemoLines)
	}

	// 2. OnRun launches a new workspace terminal running the command in project directory
	sessCountBefore := len(mod.term.Sessions)
	mod.handleMarkdownCodeRun("npm run build")
	if len(mod.term.Sessions) != sessCountBefore+1 {
		t.Fatalf("expected OnRun to spawn a new workspace terminal, before=%d after=%d", sessCountBefore, len(mod.term.Sessions))
	}
	newest := mod.workspaceActiveTerminalSession()
	if newest == nil || newest.activePane() == nil || newest.activePane().Command != "npm run build" {
		t.Fatalf("expected new terminal command 'npm run build', got %+v", newest)
	}

	// 3. When no workspace terminal exists, OnPaste publishes host.TerminalPasteRequestEvent fallback
	var fallbackEvents []host.TerminalPasteRequestEvent
	unsub := uistore.Subscribe(h.Events(), func(ev host.TerminalPasteRequestEvent) {
		fallbackEvents = append(fallbackEvents, ev)
	})
	defer unsub()

	mod.closeAllEmbeddedTerminals()
	mod.handleMarkdownCodePaste("git status\n")
	if len(fallbackEvents) != 1 || fallbackEvents[0].Text != "git status" {
		t.Fatalf("expected fallback TerminalPasteRequestEvent('git status'), got %+v", fallbackEvents)
	}

	// 4. Headless render of Markdown preview shows enhanced code block Paste & Run buttons
	mdBuf := editor.NewBuffer("# Guide\n\n```bash\necho hello\n```\n")
	mdTab := &codeEditorTab{
		Path:         filepath.Join(t.TempDir(), "README.md"),
		Name:         "README.md",
		RelPath:      "README.md",
		MarkdownPrev: true,
		EditBuf:      mdBuf,
		OrigBuf:      editor.NewBuffer(mdBuf.String()),
		State:        &editor.State{Buffer: mdBuf},
	}
	mod.codeWS.Tabs = []*codeEditorTab{mdTab}
	mod.codeWS.ActiveTabPath = mdTab.Path
	mod.setWorkspaceLayoutMode(codews.LayoutCodeOnly)

	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.Render(pal)
	}, 1200, 720, ui.TesterOptions{})
	tt.Frame()

	if !tt.HasText(i18n.T("t_md_code_paste_terminal")) || !tt.HasText(i18n.T("t_md_code_run_terminal")) {
		t.Fatal("expected Markdown preview code block Paste and Run buttons to render")
	}
}

func TestWorkspaceTerminalAlignmentStaticI18nAndPlaceholders(t *testing.T) {
	zh := i18n.BundleFor("zh-Hans")
	en := i18n.BundleFor("en")
	staticKeyRe := regexp.MustCompile(`^t_[a-z0-9_]+$`)
	singlePhRe := regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	var violations []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if pkgIdent, ok := sel.X.(*ast.Ident); ok && pkgIdent.Name == "i18n" && (sel.Sel.Name == "T" || sel.Sel.Name == "Tf") && len(call.Args) > 0 {
						if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							key, uerr := strconv.Unquote(lit.Value)
							if uerr == nil && staticKeyRe.MatchString(key) && !strings.HasSuffix(key, "_") {
								tmpl, zhOK := zh.Raw(key)
								_, enOK := en.Raw(key)
								pos := fset.Position(call.Pos()).String()
								if !zhOK || !enOK {
									violations = append(violations, pos+": missing i18n key "+key)
									return true
								}
								matches := singlePhRe.FindAllStringSubmatch(tmpl, -1)
								if len(matches) > 0 && sel.Sel.Name == "T" {
									violations = append(violations, pos+": i18n.T("+key+") requires placeholders")
								}
								if len(matches) > 0 && sel.Sel.Name == "Tf" && len(call.Args) > 1 {
									if comp, ok := call.Args[1].(*ast.CompositeLit); ok {
										provided := map[string]bool{}
										for _, elt := range comp.Elts {
											if kv, ok := elt.(*ast.KeyValueExpr); ok {
												if kl, ok := kv.Key.(*ast.BasicLit); ok && kl.Kind == token.STRING {
													if ks, kerr := strconv.Unquote(kl.Value); kerr == nil {
														provided[ks] = true
													}
												}
											}
										}
										for _, m := range matches {
											if !provided[m[1]] {
												violations = append(violations, pos+": i18n.Tf("+key+") missing placeholder {"+m[1]+"}")
											}
										}
									}
								}
							}
						}
					}
				}
			}
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil || !staticKeyRe.MatchString(val) || strings.HasSuffix(val, "_") {
				return true
			}
			_, zhOK := zh.Raw(val)
			_, enOK := en.Raw(val)
			if !zhOK || !enOK {
				violations = append(violations, fset.Position(lit.Pos()).String()+": missing static i18n key "+val)
			}
			return true
		})
	}
	if len(violations) > 0 {
		t.Fatalf("found %d static i18n violations:\n%s", len(violations), strings.Join(violations, "\n"))
	}
}
