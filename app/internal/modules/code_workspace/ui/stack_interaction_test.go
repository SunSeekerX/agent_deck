package ui

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDockStackOccludedClickSurvivesAgentTitleSpinner(t *testing.T) {
	styles := []codews.StackStyle{
		codews.StackStyleCascade,
		codews.StackStyleVertical,
		codews.StackStyleSpine,
	}

	for _, stackStyle := range styles {
		t.Run(string(stackStyle), func(t *testing.T) {
			m, _ := newTestCodeWSModule(t, true)
			m.codeWS.Data.LayoutMode = codews.LayoutDock
			m.codeWS.Data.StackStyle = stackStyle
			m.codeWS.Data.Dock.BottomCollapsed = true
			dir := m.codeWS.Data.Folders[0].Path
			folderID := m.codeWS.Data.Folders[0].ID
			m.codeWS.Data.ActiveFolderID = folderID

			s1 := m.LaunchDockTerminalInDir(folderID, dir, "top", "shell", "win")
			s2 := m.LaunchDockTerminalInDir(folderID, dir, "top", "shell", "win")
			s3 := m.LaunchDockTerminalInDir(folderID, dir, "top", "shell", "win")
			if s1 == nil || s2 == nil || s3 == nil {
				t.Fatal("failed to launch 3 dock stack sessions")
			}
			s1.activePane().Title = "⠋ Agent Alpha"
			s2.activePane().Title = "Agent Beta"
			s3.activePane().Title = "Agent Gamma"
			m.selectDockTopSession(s1.ID)

			pal := uikit.PaletteFor(true)
			theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
			tt := ui.NewTesterWith(func() {
				c := ui.Current()
				c.SetTheme(theme)
				m.Render(pal)
			}, 1360, 820, ui.TesterOptions{Dark: true})
			tt.SetLocale("zh-Hans")
			tt.Frame()
			tt.Frame()

			if untracked := tt.Untracked(); len(untracked) != 0 {
				t.Fatalf("expected 0 untracked reads in dock stack (%s), got %v", stackStyle, untracked)
			}

			// 1. Rapid agent Braille spinner title updates must rebuild ZERO nodes in occluded cards / headers.
			before := tt.Stats()
			for _, frame := range []string{"⠙ Agent Alpha", "⠹ Agent Alpha", "⠸ Agent Alpha"} {
				s1.activePane().Title = frame
				s2.activePane().Title = "⠋ Agent Beta"
				m.termRev.Bump()
				tt.Frame()
			}
			if made := tt.Stats().Made - before.Made; made != 0 {
				t.Fatalf("spinner title updates rebuilt %d elements in dock stack (%s), want 0", made, stackStyle)
			}

			// 2. Simulate pointer press on occluded layer s2, fire a spinner tick mid-click, then release.
			// Before the fix, DynamicOn destroyed the pressed ButtonBase and silently dropped OnClick.
			btnRect, ok := tt.Find("⠋ Agent Beta")
			if !ok {
				// Spine renders vertical text (one rune/chunk per line), locate by layer number "#2".
				btnRect, ok = tt.Find("#2")
			}
			if !ok {
				t.Fatalf("failed to locate occluded stack card s2 in style %s", stackStyle)
			}

			tt.Press(btnRect.Center(), 0)
			// Running agents emit spinner ticks while the mouse button is held down!
			s1.activePane().Title = "⠼ Agent Alpha"
			s2.activePane().Title = "⠙ Agent Beta"
			m.termRev.Bump()
			tt.Frame()
			tt.Release(btnRect.Center())
			tt.Frame()

			if m.codeWS.ActiveTermID != s2.ID {
				t.Fatalf("click on occluded stack layer (%s) was dropped during spinner tick: active=%s, want=%s", stackStyle, m.codeWS.ActiveTermID, s2.ID)
			}
			if untracked := tt.Untracked(); len(untracked) != 0 {
				t.Fatalf("expected 0 untracked reads after stack click (%s), got %v", stackStyle, untracked)
			}
		})
	}
}

func TestCanvasStackPromoteRefreshesFrontCardAndSurvivesSpinner(t *testing.T) {
	for _, stackStyle := range []codews.StackStyle{codews.StackStyleCascade, codews.StackStyleVertical} {
		t.Run(string(stackStyle), func(t *testing.T) {
			m, _ := newTestCodeWSModule(t, true)
			m.codeWS.Data.LayoutMode = codews.LayoutCanvas
			m.codeWS.Data.StackStyle = stackStyle
			dir := m.codeWS.Data.Folders[0].Path
			folderID := m.codeWS.Data.Folders[0].ID
			m.codeWS.Data.ActiveFolderID = folderID

			s1 := m.LaunchDockTerminalInDir(folderID, dir, "top", "shell", "win")
			s2 := m.LaunchDockTerminalInDir(folderID, dir, "top", "shell", "win")
			if s1 == nil || s2 == nil {
				t.Fatal("failed to launch canvas sessions")
			}
			s1.activePane().Title = "⠋ Canvas One"
			s2.activePane().Title = "Canvas Two"

			m.codeWS.Data.Canvas.Initialized = true
			m.codeWS.Data.Canvas.Zones = nil
			m.codeWS.Data.Canvas.Windows = nil
			m.attachTerminalToCanvas(s1, false)
			m.attachTerminalToCanvas(s2, true)
			// Make w1 the active front card first.
			var w1ID, w2ID string
			for _, w := range m.codeWS.Data.Canvas.Windows {
				if w.SessionID == s1.ID {
					w1ID = w.ID
				}
				if w.SessionID == s2.ID {
					w2ID = w.ID
				}
			}
			if w1ID == "" || w2ID == "" {
				t.Fatalf("expected both canvas windows mounted, got w1=%q w2=%q", w1ID, w2ID)
			}
			m.promoteCanvasStackCard(w1ID)

			// Render the canvas stack directly in a clean container so tt.Find hits the canvas stack card/pill (not topbar radar).
			var stackKey string
			for _, w := range m.codeWS.Data.Canvas.Windows {
				if w.ID == w1ID {
					stackKey = w.FolderID + "::" + w.StackGroup
					break
				}
			}
			if stackKey == "" {
				t.Fatal("expected non-empty stackKey for canvas stack windows")
			}

			pal := uikit.PaletteFor(true)
			theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
			ft := newCanvasFocusTracker(m)
			tt := ui.NewTesterWith(func() {
				c := ui.Current()
				c.SetTheme(theme)
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					m.renderCanvasTerminalStack(pal, stackKey, ft)
				})
			}, 1440, 880, ui.TesterOptions{Dark: true})
			tt.SetLocale("zh-Hans")
			tt.Frame()
			tt.Frame()

			if untracked := tt.Untracked(); len(untracked) != 0 {
				t.Fatalf("expected 0 untracked reads in canvas stack (%s), got %v", stackStyle, untracked)
			}

			// Spinner title update must rebuild ZERO canvas stack nodes.
			before := tt.Stats()
			s1.activePane().Title = "⠙ Canvas One"
			s2.activePane().Title = "⠋ Canvas Two"
			m.termRev.Bump()
			tt.Frame()
			if made := tt.Stats().Made - before.Made; made != 0 {
				t.Fatalf("canvas spinner update rebuilt %d elements (%s), want 0", made, stackStyle)
			}

			// Click occluded layer pill / strip for w2 with a mid-click spinner update, then verify immediate promotion.
			rect, ok := tt.Find("⠋ Canvas Two")
			if !ok {
				t.Fatalf("failed to find occluded canvas card in style %s", stackStyle)
			}
			tt.Press(rect.Center(), 0)
			s1.activePane().Title = "⠹ Canvas One"
			s2.activePane().Title = "⠙ Canvas Two"
			m.termRev.Bump()
			tt.Frame()
			tt.Release(rect.Center())
			tt.Frame()

			if m.codeWS.CanvasFocusedWinID != w2ID || m.codeWS.ActiveTermID != s2.ID {
				t.Fatalf("expected w2 (%s) promoted immediately after click (%s), got focusedWin=%s activeTerm=%s",
					w2ID, stackStyle, m.codeWS.CanvasFocusedWinID, m.codeWS.ActiveTermID)
			}
			// Verify front card actually switched immediately (not waiting for a later termRev).
			var w1Z, w2Z int
			for _, w := range m.codeWS.Data.Canvas.Windows {
				if w.ID == w1ID {
					w1Z = w.Z
				}
				if w.ID == w2ID {
					w2Z = w.Z
				}
			}
			if w2Z <= w1Z {
				t.Fatalf("expected w2 Z (%d) > w1 Z (%d) after promote", w2Z, w1Z)
			}
		})
	}
}

func TestDockBottomPathFirstHelpers(t *testing.T) {
	t.Parallel()
	// 1. truncatePathMiddle respects maxRunes and preserves drive + leaf.
	longWin := `D:\code\ssx\workspace\services\agent_deck\app`
	trunc := truncatePathMiddle(longWin, 30)
	if utf8.RuneCountInString(trunc) > 30 {
		t.Fatalf("truncatePathMiddle exceeded budget: %q (%d runes)", trunc, utf8.RuneCountInString(trunc))
	}
	if !strings.HasPrefix(trunc, `D:\`) || !strings.HasSuffix(trunc, `\app`) || !strings.Contains(trunc, "…") {
		t.Fatalf("truncatePathMiddle unexpected shape: %q", trunc)
	}

	// 2. splitBottomDisplayPath returns last 2 segments + parent prefix.
	short, parent := splitBottomDisplayPath(longWin)
	if short != `agent_deck\app` {
		t.Fatalf("shortPath = %q, want %q", short, `agent_deck\app`)
	}
	if !strings.HasPrefix(parent, `D:\`) {
		t.Fatalf("parentPath = %q, expected Windows drive prefix", parent)
	}

	shortWSL, parentWSL := splitBottomDisplayPath("/home/ssx/code/agent_deck/website")
	if shortWSL != "agent_deck/website" || parentWSL != "/home/ssx/code" {
		t.Fatalf("WSL split = (%q, %q), want (%q, %q)", shortWSL, parentWSL, "agent_deck/website", "/home/ssx/code")
	}

	// 3. stripAdminAndBareShellTitle strips Admin prefixes and bare shell names, keeps real commands/agents.
	adminZH := string([]rune{0x7ba1, 0x7406, 0x5458, ':'}) + " PowerShell 7"
	if got := stripAdminAndBareShellTitle(adminZH, nil); got != "" {
		t.Fatalf("expected bare elevated Chinese PowerShell title stripped, got %q", got)
	}
	if got := stripAdminAndBareShellTitle("Administrator: Windows PowerShell", nil); got != "" {
		t.Fatalf("expected bare elevated English PowerShell title stripped, got %q", got)
	}
	if got := stripAdminAndBareShellTitle(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil); got != "" {
		t.Fatalf("expected bare powershell.exe path stripped, got %q", got)
	}
	if got := stripAdminAndBareShellTitle("ssx@devbox: ~/work/agent_deck", nil); got != "" {
		t.Fatalf("expected default bash user@host:path title stripped, got %q", got)
	}
	adminCmd := string([]rune{0x7ba1, 0x7406, 0x5458, ':'}) + " npm run dev"
	if got := stripAdminAndBareShellTitle(adminCmd, nil); got != "npm run dev" {
		t.Fatalf("expected elevated real command preserved without Admin prefix, got %q", got)
	}

	// 4. Legacy multi-accumulated localized admin prefixes (6+ layers) must be completely stripped
	// so idle shells fall back to parent path instead of rendering "Admin · Admin · ...".
	zhAdmin := string([]rune{0x7ba1, 0x7406, 0x5458, ' ', 0x00b7, ' '})
	pollutedShell := strings.Repeat(zhAdmin, 6) + "Windows PowerShell"
	if got := stripAdminAndBareShellTitle(pollutedShell, nil); got != "" {
		t.Fatalf("expected multi-accumulated bare shell title stripped, got %q", got)
	}
	pollutedCmd := strings.Repeat(zhAdmin, 6) + "npm run dev"
	if got := stripAdminAndBareShellTitle(pollutedCmd, nil); got != "npm run dev" {
		t.Fatalf("expected multi-accumulated command title stripped to command, got %q", got)
	}

	// 5. Persistence sanitization strips accumulated elevated prefixes from auto titles
	// while keeping intentional CustomTitle intact.
	rec := codews.PersistedWorkspaceTerm{
		Title:       pollutedShell,
		CustomTitle: "My Server",
		Panes: []codews.PersistedWorkspacePane{
			{PaneID: "p1", Title: pollutedCmd},
		},
	}
	sanitizeWorkspaceTerminal(&rec, true)
	if rec.Title != "Windows PowerShell" {
		t.Fatalf("sanitizeWorkspaceTerminal rec.Title = %q, want %q", rec.Title, "Windows PowerShell")
	}
	if rec.Panes[0].Title != "npm run dev" {
		t.Fatalf("sanitizeWorkspaceTerminal pane title = %q, want %q", rec.Panes[0].Title, "npm run dev")
	}
	if rec.CustomTitle != "My Server" {
		t.Fatalf("sanitizeWorkspaceTerminal altered CustomTitle = %q", rec.CustomTitle)
	}
}

func TestDockBottomPathFirstAndTwoLineCommandUI(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.BottomCollapsed = false
	m.codeWS.Data.Dock.BottomSidebarCollapsed = false
	folder := m.codeWS.Data.Folders[0]
	m.codeWS.Data.ActiveFolderID = folder.ID

	dirA := filepath.Join(folder.Path, "services", "api_server")
	dirB := filepath.Join(folder.Path, "clients", "web_app")

	sA := m.LaunchDockTerminalInDir(folder.ID, dirA, "bottom", "shell", "win")
	sB := m.LaunchDockTerminalInDir(folder.ID, dirB, "bottom", "shell", "win")
	if sA == nil || sB == nil {
		t.Fatal("failed to launch bottom dock terminals")
	}
	// Reset ActiveSubDir to project root so both subdirectory terminals are visible in the project scope.
	m.codeWS.Data.ActiveSubDir = ""

	// Simulate Windows elevated shell noisy titles + real OSC 133 running command on sA.
	adminPS := string([]rune{0x7ba1, 0x7406, 0x5458, ':'}) + " PowerShell 7"
	paneA := sA.activePane()
	paneA.ReportedCWD = dirA
	paneA.Title = adminPS
	paneA.CommandHistory = termkit.NewCommandHistoryRing(16)
	snifferA := termkit.NewTerminalStreamSniffer(termkit.StreamCallbacks{})
	snifferA.SetCommandHistory(paneA.CommandHistory)
	snifferA.Feed([]byte("\x1b]133;A\x07PS> \x1b]133;B\x07go test ./internal/...\r\n\x1b]133;C\x07"))

	paneB := sB.activePane()
	paneB.ReportedCWD = dirB
	paneB.Title = adminPS

	zA := m.findDockBottomZoneByPane(sA.ID)
	zB := m.findDockBottomZoneByPane(sB.ID)
	if zA == nil || zB == nil {
		t.Fatal("expected bottom zones created for sA and sB")
	}
	m.selectDockBottomPane(zA.ID, sA.ID)

	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.renderDockBottomArea(pal)
		})
	}, 1280, 420, ui.TesterOptions{Dark: true})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("expected 0 untracked reads in bottom dock, got %v", untracked)
	}

	// 1. Path and running command are both visible; noisy Admin / PowerShell 7 title is stripped!
	if _, ok := tt.Find(fmt.Sprintf("▸ %s", "go test ./internal/...")); !ok {
		t.Fatal("expected running command visible in bottom dock 2-line header/list")
	}
	if _, ok := tt.Find("PowerShell 7"); ok {
		t.Fatal("expected bare 'PowerShell 7' shell name stripped from bottom dock UI")
	}
	if _, ok := tt.Find(adminPS); ok {
		t.Fatal("expected elevated Admin prefix stripped from bottom dock UI")
	}

	// 2. Right zone list rows survive rapid title/command updates with ZERO rebuilds and click still switches zone.
	before := tt.Stats()
	paneA.Title = "⠋ busy"
	m.termRev.Bump()
	tt.Frame()
	if made := tt.Stats().Made - before.Made; made != 0 {
		t.Fatalf("bottom dock title tick rebuilt %d elements, want 0", made)
	}

	// Click zone B in right zone list (located by its short path "clients\web_app" or "clients/web_app").
	shortB, _ := splitBottomDisplayPath(dirB)
	zBRect, ok := tt.Find(shortB)
	if !ok {
		t.Fatalf("expected right zone list to show short path %q", shortB)
	}
	tt.Press(zBRect.Center(), 0)
	paneA.Title = "⠙ busy"
	m.termRev.Bump()
	tt.Frame()
	tt.Release(zBRect.Center())
	tt.Frame()

	if m.codeWS.DockActiveBottomZoneID != zB.ID {
		t.Fatalf("clicking bottom right zone row failed during title tick: activeZone=%s, want=%s",
			m.codeWS.DockActiveBottomZoneID, zB.ID)
	}

	// Topbar focused path should now reflect dirB!
	gotDir, _, _, _ := m.resolveDockBottomTopBarTarget()
	if gotDir != dirB {
		t.Fatalf("resolveDockBottomTopBarTarget() = %q, want %q", gotDir, dirB)
	}
}

func TestDockBottomExitedShellClearsRunningIndicator(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.LayoutMode = codews.LayoutDock
	m.codeWS.Data.Dock.BottomCollapsed = false
	m.codeWS.Data.Dock.BottomSidebarCollapsed = false
	folder := m.codeWS.Data.Folders[0]
	m.codeWS.Data.ActiveFolderID = folder.ID

	sess := m.LaunchDockTerminalInDir(folder.ID, folder.Path, "bottom", "shell", "win")
	if sess == nil {
		t.Fatal("failed to launch bottom terminal")
	}
	pane := sess.activePane()
	pane.ReportedCWD = folder.Path
	pane.CommandHistory = termkit.NewCommandHistoryRing(16)
	sniffer := termkit.NewTerminalStreamSniffer(termkit.StreamCallbacks{})
	sniffer.SetCommandHistory(pane.CommandHistory)

	// Simulate user running "exit" which sends OSC 133;C and then exits before any OSC 133;D arrives.
	sniffer.Feed([]byte("\x1b]133;A\x07PS> \x1b]133;B\x07exit\r\n\x1b]133;C\x07"))
	pane.Running = true
	pane.Exited = false
	if d := resolveBottomSessionDisplay(sess); !d.CmdRunning || d.secondaryCommandLine(72) != "▸ exit" {
		t.Fatalf("while running expected (CmdRunning=true, \"▸ exit\"), got (%v, %q)", d.CmdRunning, d.secondaryCommandLine(72))
	}

	// Even before CommandHistory.MarkProcessExited is invoked, pane exit state must clear CmdRunning.
	pane.Running = false
	pane.Exited = true
	if d := resolveBottomSessionDisplay(sess); d.CmdRunning || d.secondaryCommandLine(72) != "exit" {
		t.Fatalf("after pane exited expected (CmdRunning=false, \"exit\"), got (%v, %q)", d.CmdRunning, d.secondaryCommandLine(72))
	}
	pane.CommandHistory.MarkProcessExited(0)
	if cmd, running := pane.CommandHistory.LatestCommand(); cmd != "exit" || running {
		t.Fatalf("expected CommandHistory running cleared after MarkProcessExited, got (%q, %v)", cmd, running)
	}

	z := m.findDockBottomZoneByPane(sess.ID)
	m.selectDockBottomPane(z.ID, sess.ID)
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.renderDockBottomArea(pal)
		})
	}, 1100, 360, ui.TesterOptions{Dark: true})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if _, found := tt.Find("▸ exit"); found {
		t.Fatal("exited shell must not display running indicator '▸ exit'")
	}
	if _, found := tt.Find("exit"); !found {
		t.Fatal("expected last command 'exit' still displayed without running indicator")
	}
}

func TestDockBottomOpenDirActionsAreNonBlocking(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	h.demo = false
	h.allowDesktop = true
	expToastDone := make(chan struct{}, 1)
	m.uiUpdateHook = func(fn func()) {
		if fn != nil {
			fn()
		}
		select {
		case expToastDone <- struct{}{}:
		default:
		}
	}

	expStarted := make(chan string, 1)
	expRelease := make(chan struct{})
	m.term.ExplorerLauncher = func(path string) error {
		expStarted <- path
		<-expRelease
		return nil
	}

	vscStarted := make(chan registry.VSCodeOpenOptions, 1)
	vscRelease := make(chan struct{})
	vscDone := make(chan struct{})
	m.term.VSCodeLauncher = func(opts registry.VSCodeOpenOptions) error {
		defer close(vscDone)
		vscStarted <- opts
		<-vscRelease
		return nil
	}

	dir := t.TempDir()
	pane := &embeddedTermPane{WorkDir: dir}

	// Both calls must return immediately on the UI thread even while the underlying launchers block.
	start := time.Now()
	m.openBottomDirInExplorer(dir, pane)
	m.openBottomDirInVSCode(dir, pane)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		close(expRelease)
		close(vscRelease)
		t.Fatalf("openBottomDir actions blocked caller for %v (must dispatch asynchronously)", elapsed)
	}

	select {
	case got := <-expStarted:
		if got != dir {
			close(expRelease)
			close(vscRelease)
			t.Fatalf("ExplorerLauncher got %q, want %q", got, dir)
		}
	case <-time.After(2 * time.Second):
		close(expRelease)
		close(vscRelease)
		t.Fatal("ExplorerLauncher was not invoked in background goroutine")
	}
	select {
	case got := <-vscStarted:
		if got.Path != dir {
			close(expRelease)
			close(vscRelease)
			t.Fatalf("VSCodeLauncher got %+v, want Path=%q", got, dir)
		}
	case <-time.After(2 * time.Second):
		close(expRelease)
		close(vscRelease)
		t.Fatal("VSCodeLauncher was not invoked in background goroutine")
	}

	close(expRelease)
	close(vscRelease)

	select {
	case <-expToastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("ExplorerLauncher completion did not marshal toast callback back to UI")
	}
	select {
	case <-vscDone:
	case <-time.After(2 * time.Second):
		t.Fatal("VSCodeLauncher goroutine did not finish cleanly")
	}
}

func TestCanvasFocusFailedPaneKeepsHeaderAndCloseTarget(t *testing.T) {
	for _, stackStyle := range []codews.StackStyle{codews.StackStyleCascade, codews.StackStyleVertical, codews.StackStyleSpine} {
		t.Run(string(stackStyle), func(t *testing.T) {
			m, _ := newTestCodeWSModule(t, true)
			folder := m.codeWS.Data.Folders[0]
			a := m.LaunchDockTerminalInDir(folder.ID, folder.Path, "top", "shell", "win")
			b := m.LaunchDockTerminalInDir(folder.ID, folder.Path, "top", "shell", "win")
			if a == nil || b == nil {
				t.Fatal("failed to create canvas sessions")
			}
			a.activePane().Title = "Failed session A"
			a.activePane().Running = false
			a.activePane().Exited = true
			a.activePane().ErrorMsg = "restore failed"
			a.activePane().LazyPending = false
			b.activePane().Title = "Running session B"
			conn := newEscCaptureConn()
			term, err := terminal.New(terminal.Options{Conn: conn, NoBlink: true})
			if err != nil {
				_ = conn.Close()
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = term.Close(); _ = conn.Close() })
			b.activePane().Term = term
			b.activePane().OutputPreview = &terminalOutputPreview{}
			b.activePane().ScrollbarTracker = termkit.NewScrollbarTracker()

			m.codeWS.Data.LayoutMode = codews.LayoutCanvas
			m.codeWS.Data.StackStyle = stackStyle
			m.codeWS.Data.Canvas.Initialized = true
			m.codeWS.Data.Canvas.Windows = nil
			m.codeWS.Data.Canvas.Zones = nil
			m.attachTerminalToCanvas(a, false)
			m.attachTerminalToCanvas(b, true)
			m.codeWS.Data.Canvas.CodePanelOpen = false
			m.codeWS.Data.Canvas.MinimapVisible = false
			pal := uikit.PaletteFor(true)
			theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
			tt := ui.NewTesterWith(func() {
				ui.Current().SetTheme(theme)
				m.Render(pal)
			}, 1440, 880, ui.TesterOptions{Dark: true})
			t.Cleanup(tt.Close)
			for range 4 {
				tt.Frame()
			}
			b.activePane().ViewHandle.Focus()
			tt.Frame()
			uikit.Action(func() {
				if !m.FocusTerminalSession(a.ID) {
					t.Fatal("failed to focus error pane")
				}
			})()
			for range 4 {
				tt.Frame()
			}

			// Locate the front header by its unique action, without changing production labels.
			pop, ok := tt.Find(i18n.T("t_codews_canvas_stack_pop"))
			if !ok {
				t.Fatal("front header not found")
			}
			var closeRect ui.Rect
			headerIsA := false
			for _, item := range tt.AccessAll() {
				if item.Offscreen || math.Abs(float64(item.Bounds.Center().Y-pop.Center().Y)) > 2 {
					continue
				}
				if item.Name == a.displayTitle() {
					headerIsA = true
				}
				if item.Name == i18n.T("t_common_close") && item.Bounds.X < pop.X && item.Bounds.X > closeRect.X {
					closeRect = item.Bounds
				}
			}
			if !headerIsA {
				t.Error("focused error pane A still has the previous session header")
			}
			if closeRect.W <= 0 || closeRect.H <= 0 {
				t.Fatal("front header close button not found")
			}
			tt.ClickAt(closeRect.Center())
			tt.Frame()
			if m.workspaceFindSessionByID(a.ID) != nil || m.workspaceFindSessionByID(b.ID) == nil {
				t.Fatal("front header closed the background session instead of the focused error pane")
			}
			if reads := tt.Untracked(); len(reads) != 0 {
				t.Fatalf("unexpected untracked reads: %v", reads)
			}
		})
	}
}

func TestCanvasRaiseInvalidatesOnlyChangedSelection(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	m.codeWS.Data.Canvas.Windows = []codews.CanvasWindow{
		{ID: "window_a", Kind: "note", Z: 1},
		{ID: "window_b", Kind: "note", Z: 2},
	}
	m.codeWS.CanvasFocusedWinID = "window_b"
	beforeCanvas, beforeTerm := m.canvasRev.Peek(), m.termRev.Peek()
	m.raiseCanvasWindow("window_a")
	if m.canvasRev.Peek() == beforeCanvas || m.termRev.Peek() == beforeTerm {
		t.Fatal("raising another window did not invalidate the cached front selection")
	}
	beforeCanvas, beforeTerm = m.canvasRev.Peek(), m.termRev.Peek()
	for range 30 {
		m.raiseCanvasWindow("window_a")
	}
	if m.canvasRev.Peek() != beforeCanvas || m.termRev.Peek() != beforeTerm {
		t.Fatal("dragging the already focused window repeatedly invalidated structural caches")
	}
}

func TestDockCascadeFollowsDividerAndWindowSize(t *testing.T) {
	m, _ := newTestCodeWSModule(t, true)
	folder := m.codeWS.Data.Folders[0]
	var active *embeddedTermSession
	for range 5 {
		active = m.LaunchDockTerminalInDir(folder.ID, folder.Path, "top", "shell", "win")
		if active == nil {
			t.Fatal("failed to create dock session")
		}
	}
	m.codeWS.Data.StackStyle = codews.StackStyleCascade
	m.codeWS.Data.Dock.BottomCollapsed = false
	m.codeWS.Data.Dock.TopSplitPercent = 70
	pal := uikit.PaletteFor(true)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		ui.Current().SetTheme(theme)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.renderWorkspaceDockLayout(pal)
		})
	}, 1100, 800, ui.TesterOptions{Dark: true})
	t.Cleanup(tt.Close)
	settle := func() {
		for range 4 {
			tt.Frame()
		}
	}
	settle()
	checkGeometry := func() {
		t.Helper()
		before := active.activePane().HostHandle.Bounds()
		m.dockRev.Bump()
		settle()
		after := active.activePane().HostHandle.Bounds()
		if math.Abs(float64(before.H-after.H)) > 1 || math.Abs(float64(before.W-after.W)) > 1 || math.Abs(float64(before.Y-after.Y)) > 1 {
			t.Fatalf("layout needed an unrelated dock revision to catch up: before=%+v after=%+v", before, after)
		}
		if before.H <= 0 || before.W <= 0 {
			t.Fatalf("active terminal was squeezed out: %+v", before)
		}
	}
	checkGeometry()
	for _, y := range []float32{280, 420, 220, 560} {
		divider, ok := tt.Find("Divider")
		if !ok {
			t.Fatal("dock divider not found")
		}
		from := divider.Center()
		tt.Drag(from, ui.Point{X: from.X, Y: y})
		settle()
		checkGeometry()
	}
	tt.Resize(1200, 680)
	settle()
	checkGeometry()
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("unexpected untracked reads: %v", reads)
	}
}

func BenchmarkCanvasStackTitleTick(b *testing.B) {
	for _, layerCount := range []int{64, 160} {
		b.Run(fmt.Sprintf("layers_%d", layerCount), func(b *testing.B) {
			m, _ := newTestCodeWSModule(b, true)
			m.codeWS.Data.LayoutMode = codews.LayoutCanvas
			m.codeWS.Data.StackStyle = codews.StackStyleCascade
			folder := m.codeWS.Data.Folders[0]
			m.codeWS.Data.ActiveFolderID = folder.ID
			m.term.Sessions = nil
			m.codeWS.Data.Canvas.Initialized = true
			m.codeWS.Data.Canvas.Zones = []codews.CanvasZone{{
				FolderID:  folder.ID,
				X:         40,
				Y:         40,
				W:         800,
				H:         560,
				StackMode: "stacked",
			}}
			m.codeWS.Data.Canvas.Windows = make([]codews.CanvasWindow, 0, layerCount)

			sessions := make([]*embeddedTermSession, 0, layerCount)
			for i := 0; i < layerCount; i++ {
				sid := fmt.Sprintf("bench-s-%d", i)
				pid := fmt.Sprintf("bench-p-%d", i)
				pane := &embeddedTermPane{
					ID:      pid,
					Title:   fmt.Sprintf("Agent %d", i),
					WorkDir: folder.Path,
					Running: true,
				}
				sess := &embeddedTermSession{
					ID:           sid,
					ProjectID:    folder.ID,
					ActivePaneID: pid,
					Root:         termkit.NewLeaf(pid),
					Panes:        map[string]*embeddedTermPane{pid: pane},
				}
				sessions = append(sessions, sess)
				m.codeWS.Data.Canvas.Windows = append(m.codeWS.Data.Canvas.Windows, codews.CanvasWindow{
					ID:         "cv-term-" + sid,
					Kind:       "term",
					FolderID:   folder.ID,
					SessionID:  sid,
					StackGroup: "main",
					X:          60,
					Y:          80,
					W:          640,
					H:          420,
					Z:          i + 1,
				})
			}
			m.term.Sessions = sessions
			stackKey := folder.ID + "::main"

			pal := uikit.PaletteFor(true)
			theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
			ft := newCanvasFocusTracker(m)
			tt := ui.NewTesterWith(func() {
				c := ui.Current()
				c.SetTheme(theme)
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					m.renderCanvasTerminalStack(pal, stackKey, ft)
				})
			}, 1440, 880, ui.TesterOptions{Dark: true})
			tt.SetLocale("zh-Hans")
			tt.Frame()
			tt.Frame()

			frames := []string{"⠋ Agent 0", "⠙ Agent 0", "⠹ Agent 0", "⠸ Agent 0"}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				sessions[0].activePane().Title = frames[i%len(frames)]
				m.termRev.Bump()
				tt.Frame()
			}
		})
	}
}

type pasteWireCaptureConn struct {
	mu     sync.Mutex
	rx     chan []byte
	closed chan struct{}
	sent   bytes.Buffer
}

func newPasteWireCaptureConn() *pasteWireCaptureConn {
	return &pasteWireCaptureConn{rx: make(chan []byte, 8), closed: make(chan struct{})}
}

func (c *pasteWireCaptureConn) Read(p []byte) (int, error) {
	select {
	case b := <-c.rx:
		return copy(p, b), nil
	case <-c.closed:
		return 0, io.EOF
	}
}

func (c *pasteWireCaptureConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.sent.Write(p)
	c.mu.Unlock()
	return len(p), nil
}

func (c *pasteWireCaptureConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

func (c *pasteWireCaptureConn) waitSent(want string) string {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		got := c.sent.String()
		if len(got) >= len(want) {
			c.sent.Reset()
			c.mu.Unlock()
			return got
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	got := c.sent.String()
	c.sent.Reset()
	return got
}

func TestEmbeddedTerminalPasteMatchesWindowsTerminalWireFormat(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	conn := newPasteWireCaptureConn()
	defer conn.Close()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()

	pane := &embeddedTermPane{ID: "p-wt-paste", Running: true, Term: term}
	sess := &embeddedTermSession{
		ID:           "s-wt-paste",
		ActivePaneID: pane.ID,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*embeddedTermPane{pane.ID: pane},
	}
	m.term.Sessions = append(m.term.Sessions, sess)

	// 1. Combined DECSET (\x1b[?1004;2004h) enables bracketed paste without trimming or modal,
	//    and normalizes LF/CRLF to CR inside \x1b[200~...\x1b[201~ exactly like Windows Terminal.
	pane.updateBracketedPasteMode([]byte("\x1b[?1004;2004h"))
	if !pane.isBracketedPasteActive() {
		t.Fatal("expected combined DECSET \\x1b[?1004;2004h to enable bracketed paste tracking")
	}
	term.Feed([]byte("\x1b[?1004;2004h"))
	time.Sleep(20 * time.Millisecond)

	rawBracketed := "  line 1   spaces\n  line 2\r\n\nline 3  \n"
	if !m.handleEmbeddedTerminalPasteText(sess.ID, pane, rawBracketed) {
		t.Fatal("expected bracketed paste handled")
	}
	if m.term.PasteConfirm.Open {
		t.Fatal("bracketed paste under automatic policy must not open confirm modal")
	}
	wantBracketed := "\x1b[200~  line 1   spaces\r  line 2\r\rline 3  \r\x1b[201~"
	if got := conn.waitSent(wantBracketed); got != wantBracketed {
		t.Fatalf("bracketed paste wire = %q, want %q", got, wantBracketed)
	}

	// 2. Disable bracketed paste via combined DECRST; multiline CRLF direct confirm must emit single CR (no \r\r) and preserve all spaces.
	pane.updateBracketedPasteMode([]byte("\x1b[?1004;2004l"))
	if pane.isBracketedPasteActive() {
		t.Fatal("expected combined DECRST \\x1b[?1004;2004l to disable bracketed paste tracking")
	}
	term.Feed([]byte("\x1b[?1004;2004l"))
	time.Sleep(20 * time.Millisecond)

	rawUnbracketed := "  line A   sp\r\n  line B\r\n"
	if !m.handleEmbeddedTerminalPasteText(sess.ID, pane, rawUnbracketed) {
		t.Fatal("expected unbracketed multiline paste intercepted for confirm")
	}
	if !m.term.PasteConfirm.Open {
		t.Fatal("expected PasteConfirm modal open for unbracketed multiline paste")
	}
	m.confirmPasteModal(false)
	wantUnbracketed := "  line A   sp\r  line B\r"
	if got := conn.waitSent(wantUnbracketed); got != wantUnbracketed {
		t.Fatalf("unbracketed direct confirm wire = %q, want %q", got, wantUnbracketed)
	}

	// 3. Single-line unbracketed paste preserves leading and interior spaces, trims only trailing ASCII whitespace.
	if !m.handleEmbeddedTerminalPasteText(sess.ID, pane, "  echo   hi  \r\n") {
		t.Fatal("expected single-line paste handled")
	}
	wantSingle := "  echo   hi"
	if got := conn.waitSent(wantSingle); got != wantSingle {
		t.Fatalf("single-line paste wire = %q, want %q", got, wantSingle)
	}
}
