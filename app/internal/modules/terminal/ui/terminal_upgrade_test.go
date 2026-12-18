package ui

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTerminalCommandDispatchPortValidateAndExecute(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	port, ok := host.UseService[host.TerminalCommandDispatchPort](h)
	if !ok || port == nil {
		t.Fatal("TerminalCommandDispatchPort was not registered in Module.Init")
	}

	summary, err := port.ValidateTerminalCommandLine(`new-tab --title Dev --tabColor #3B82F6 ; split-pane -H -s 0.4 ; move-focus left`)
	if err != nil {
		t.Fatalf("ValidateTerminalCommandLine valid chain failed: %v", err)
	}
	if !strings.Contains(summary, "new-tab") || !strings.Contains(summary, "split-pane") || !strings.Contains(summary, "move-focus") {
		t.Fatalf("unexpected chain summary: %q", summary)
	}

	if _, err := port.ValidateTerminalCommandLine(`split-pane -s 9.9`); err == nil {
		t.Fatal("expected error for out-of-range split ratio")
	}

	workDir := t.TempDir()
	if err := port.DispatchTerminalCommandLine(`new-tab -d "` + workDir + `" --title MainDev --tabColor #10B981 ; split-pane -H ; move-focus left ; swap-pane right`); err != nil {
		t.Fatalf("DispatchTerminalCommandLine failed: %v", err)
	}
	if len(mod.ws.Sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(mod.ws.Sessions))
	}
	sess := mod.ws.Sessions[0]
	if sess.paneCount() != 2 {
		t.Fatalf("expected 2 split panes, got %d", sess.paneCount())
	}
	if !strings.EqualFold(sess.TabColor, "#10B981") {
		t.Fatalf("expected tab color #10B981, got %q", sess.TabColor)
	}
	if cwd := port.ActiveTerminalCWD(); cwd != workDir {
		t.Fatalf("ActiveTerminalCWD() = %q, want %q", cwd, workDir)
	}

	if !port.PasteIntoActiveTerminal("echo hello") {
		t.Fatal("PasteIntoActiveTerminal returned false")
	}
	if !port.RunInNewTerminal("git status") {
		t.Fatal("RunInNewTerminal returned false")
	}
	if len(mod.ws.Sessions) != 2 {
		t.Fatalf("expected 2 sessions after RunInNewTerminal, got %d", len(mod.ws.Sessions))
	}

	port.ToggleQuakeTerminal()
	if !mod.ws.Quake.Visible || mod.ws.Quake.Session == nil {
		t.Fatal("ToggleQuakeTerminal did not activate Quake session")
	}
	port.ToggleQuakeTerminal()
	if mod.ws.Quake.Visible {
		t.Fatal("second ToggleQuakeTerminal did not hide Quake")
	}
}

func TestTerminalKeybindingsAll49UnboundAndMacros(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// 1. All 49 actions must have localized labels (not raw key fallback)
	if len(termkit.SupportedTerminalKeyActions) < 49 {
		t.Fatalf("expected at least 49 supported actions, got %d", len(termkit.SupportedTerminalKeyActions))
	}
	for _, act := range termkit.SupportedTerminalKeyActions {
		lbl := terminalKeyActionLabel(act)
		if strings.TrimSpace(lbl) == "" || lbl == act {
			t.Errorf("missing localized label for key action %q (got %q)", act, lbl)
		}
	}

	sess, err := mod.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "KB"})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal: %v", err)
	}
	pane := sess.activePane()

	// 2. KeyActionUnbound bypasses built-in Ctrl+F search shortcut
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.Keybindings = []appcfg.TerminalKeybinding{
			{ID: "u1", Keys: "ctrl+f", Action: termkit.KeyActionUnbound},
			{ID: "m1", Keys: "ctrl+alt+m", Action: termkit.KeyActionMultipleActions, Actions: []string{termkit.KeyActionSplitRight, termkit.KeyActionToggleZoom}},
		}
	})
	if handled := mod.handleTerminalPaneKey(sess.ID, pane.ID, ui.Ctrl, ui.KeyF); handled {
		t.Fatal("unbound Ctrl+F should pass through to TUI and return false")
	}
	if sess.SearchOpen {
		t.Fatal("unbound Ctrl+F opened built-in search bar")
	}

	// 3. KeyActionMultipleActions executes sequence atomically
	if handled := mod.handleTerminalPaneKey(sess.ID, pane.ID, ui.Ctrl|ui.Alt, ui.KeyM); !handled {
		t.Fatal("multiple_actions macro was not handled")
	}
	if sess.paneCount() != 2 {
		t.Fatalf("macro split_right did not create 2nd pane: count=%d", sess.paneCount())
	}
	if sess.ZoomedPaneID == "" {
		t.Fatal("macro toggle_zoom did not zoom active pane")
	}

	// 4. Keybinding conflict detection triggers modal and force overwrite succeeds
	mod.ApplyTerminalKeybindingPreset("Ctrl+F", termkit.KeyActionSearch, "", "Find")
	if mod.SaveTerminalKeybindingDraft() {
		t.Fatal("expected conflict check to pause save")
	}
	if !mod.ws.KeybindConflict.Open {
		t.Fatal("expected KeybindConflict modal to open")
	}
	if !mod.saveTerminalKeybindingDraftInternal(true) {
		t.Fatal("force overwrite save failed")
	}
}

func TestTerminalPasteSafetyAndLinkGuard(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	sess, err := mod.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "Safe"})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal: %v", err)
	}
	pane := sess.activePane()

	// Multi-line paste with ESC control char triggers confirm modal and control-char warning
	raw := "echo \x1b[201~one\necho two\n"
	if !mod.handleTerminalPanePaste(sess.ID, pane, []byte(raw)) {
		t.Fatal("expected multi-line paste to be intercepted")
	}
	if !mod.ws.PasteConfirm.Open || mod.ws.PasteConfirm.LineCount < 2 {
		t.Fatalf("expected PasteConfirm modal open, got %+v", mod.ws.PasteConfirm)
	}
	if strings.Contains(mod.ws.PasteConfirm.FullText, "\x1b") {
		t.Fatal("unsafe ESC control char was not stripped")
	}
	mod.closePasteConfirmModal()
	if mod.ws.PasteConfirm.Open || mod.ws.PasteConfirm.FullText != "" || mod.ws.PasteConfirm.Preview != "" {
		t.Fatal("closePasteConfirmModal did not wipe sensitive paste memory")
	}

	// Link guard: remote UNC blocked
	h.toasts = nil
	if !mod.handleTerminalLinkOpen(pane, `\\evil-server\share\payload.txt`) {
		t.Fatal("remote UNC link should be intercepted")
	}
	if mod.ws.LinkConfirm.Open || len(h.toasts) == 0 {
		t.Fatalf("remote UNC should be hard-blocked with toast, confirm=%v toasts=%d", mod.ws.LinkConfirm.Open, len(h.toasts))
	}

	// Link guard: executable file triggers confirmation modal
	if !mod.handleTerminalLinkOpen(pane, `C:\tools\installer.exe`) {
		t.Fatal("executable link should be intercepted")
	}
	if !mod.ws.LinkConfirm.Open || mod.ws.LinkConfirm.Validation.ReasonCode != "executable_ext" {
		t.Fatalf("expected executable_ext confirm modal, got %+v", mod.ws.LinkConfirm)
	}
	mod.ws.LinkConfirm.clear()

	// Link guard: untrusted scheme triggers confirmation modal
	if !mod.handleTerminalLinkOpen(pane, "javascript:alert(1)") {
		t.Fatal("untrusted scheme should be intercepted")
	}
	if !mod.ws.LinkConfirm.Open || mod.ws.LinkConfirm.Validation.ReasonCode != "untrusted_scheme" {
		t.Fatalf("expected untrusted_scheme confirm modal, got %+v", mod.ws.LinkConfirm)
	}
	mod.ws.LinkConfirm.clear()

	if !mod.handleTerminalLinkOpen(pane, "https://\u0430pple.com/login") || !mod.ws.LinkConfirm.Open || mod.ws.LinkConfirm.Validation.IDNWarning == "" {
		t.Fatal("internationalized host must show its ASCII form before opening")
	}
	mod.ws.LinkConfirm.clear()

	// Link guard: safe https passes through
	if mod.handleTerminalLinkOpen(pane, "https://example.com/docs") {
		t.Fatal("safe https link should pass through to default opener")
	}
}

func TestTerminalSplitOpsDebugTapReadOnlyBroadcastAndTearOut(t *testing.T) {
	mod, _ := newIsolatedTerminalModule(t, false)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	sess, err := mod.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "Ops"})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal: %v", err)
	}
	firstPaneID := sess.ActivePaneID

	if err := mod.SplitSessionPaneDirected(sess, "right", "", "", "", 0); err != nil {
		t.Fatalf("SplitSessionPaneDirected right: %v", err)
	}
	secondPaneID := sess.ActivePaneID
	if sess.paneCount() != 2 || secondPaneID == firstPaneID {
		t.Fatalf("expected 2 distinct panes, got %d (%s vs %s)", sess.paneCount(), firstPaneID, secondPaneID)
	}

	// Geometric focus left -> back to firstPaneID
	if !mod.MoveFocusInSession(sess, termkit.FocusLeft) || sess.ActivePaneID != firstPaneID {
		t.Fatalf("MoveFocusInSession left failed: active=%s want=%s", sess.ActivePaneID, firstPaneID)
	}
	// MRU focus previous -> back to secondPaneID
	if !mod.FocusPreviousPaneInSession(sess) || sess.ActivePaneID != secondPaneID {
		t.Fatalf("FocusPreviousPaneInSession failed: active=%s want=%s", sess.ActivePaneID, secondPaneID)
	}
	// Flip split orientation
	if !mod.FlipActiveSplitOrientation(sess) || sess.Root.Axis != termkit.SplitVertical {
		t.Fatalf("FlipActiveSplitOrientation failed: axis=%v", sess.Root.Axis)
	}
	// Resize pane
	origRatio := sess.Root.Ratio
	if !mod.ResizeActivePane(sess, termkit.FocusDown, 5) || sess.Root.Ratio == origRatio {
		t.Fatalf("ResizeActivePane did not change ratio: %v -> %v", origRatio, sess.Root.Ratio)
	}
	// Zoom / unzoom
	if !mod.ToggleActivePaneZoom(sess) || sess.ZoomedPaneID != sess.ActivePaneID {
		t.Fatal("ToggleActivePaneZoom failed to zoom")
	}
	mod.ToggleActivePaneZoom(sess)
	if sess.ZoomedPaneID != "" {
		t.Fatal("ToggleActivePaneZoom failed to unzoom")
	}

	// Read-only & Broadcast
	ap := sess.activePane()
	if !mod.ToggleActivePaneReadOnly(sess, ap) || !ap.ReadOnly {
		t.Fatal("ToggleActivePaneReadOnly failed")
	}
	if !mod.ToggleSessionBroadcast(sess) || !sess.Broadcast {
		t.Fatal("ToggleSessionBroadcast failed")
	}

	// VT Debug Tap toggle on/off
	if !mod.ToggleDebugTapForActive() || ap.DebugTapPaneID == "" || sess.paneCount() != 3 {
		t.Fatalf("ToggleDebugTapForActive failed to attach: tapID=%q count=%d", ap.DebugTapPaneID, sess.paneCount())
	}
	if !mod.ToggleDebugTapForActive() || ap.DebugTapPaneID != "" || sess.paneCount() != 2 {
		t.Fatalf("ToggleDebugTapForActive failed to detach: tapID=%q count=%d", ap.DebugTapPaneID, sess.paneCount())
	}

	// Move pane to new tab
	if err := mod.MoveActivePaneToNewTab(sess); err != nil {
		t.Fatalf("MoveActivePaneToNewTab: %v", err)
	}
	if len(mod.ws.Sessions) != 2 || sess.paneCount() != 1 {
		t.Fatalf("expected 2 sessions after move pane, got sessions=%d origPanes=%d", len(mod.ws.Sessions), sess.paneCount())
	}

	// Tear out & Reattach
	if err := mod.TearOutSession(sess.ID); err != nil {
		t.Fatalf("TearOutSession: %v", err)
	}
	if len(mod.ws.Sessions) != 1 || mod.ws.TearOutWindows[sess.ID] == nil {
		t.Fatal("TearOutSession did not move session to TearOutWindows")
	}
	mod.ReattachTearOutSession(sess.ID)
	if len(mod.ws.Sessions) != 2 || mod.ws.TearOutWindows[sess.ID] != nil || sess.TornOut {
		t.Fatal("ReattachTearOutSession did not restore session to main list")
	}
}

func TestTerminalSessionRestoreAndUndoClosedHistory(t *testing.T) {
	tmp := t.TempDir()
	h1 := newStubHost(false)
	h1.dataDir = tmp
	h1.cfgPath = filepath.Join(tmp, "config", "config.toml")
	m1 := New()
	if err := m1.Init(h1); err != nil {
		t.Fatalf("m1.Init: %v", err)
	}

	workDir := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(workDir, 0o755)
	sess, err := m1.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "PersistMe", WorkDir: workDir})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal: %v", err)
	}
	m1.SetSessionTabColor(sess, "#F59E0B")
	if err := m1.SplitSessionPaneDirected(sess, "right", "", workDir, "", 0); err != nil {
		t.Fatalf("split: %v", err)
	}
	if err := m1.saveTerminalSessionStateSync(); err != nil {
		t.Fatalf("saveTerminalSessionStateSync: %v", err)
	}

	// Undo closed history stack: close pane then restore, close session then restore
	secondPane := sess.ActivePaneID
	m1.CloseNativeTerminalPane(sess.ID, secondPane)
	if sess.paneCount() != 1 || m1.ClosedTerminalHistoryCount() != 1 {
		t.Fatalf("expected 1 closed pane in stack, panes=%d closed=%d", sess.paneCount(), m1.ClosedTerminalHistoryCount())
	}
	if !m1.RestoreLastClosedTerminal() || sess.paneCount() != 2 {
		t.Fatalf("RestoreLastClosedTerminal did not restore split pane: count=%d", sess.paneCount())
	}
	m1.CloseTerminalSession(sess.ID)
	if len(m1.ws.Sessions) != 0 || m1.ClosedTerminalHistoryCount() != 1 {
		t.Fatalf("expected 1 closed session in stack, sessions=%d closed=%d", len(m1.ws.Sessions), m1.ClosedTerminalHistoryCount())
	}
	if !m1.RestoreLastClosedTerminal() || len(m1.ws.Sessions) != 1 || m1.ws.Sessions[0].paneCount() != 2 {
		t.Fatalf("RestoreLastClosedTerminal did not restore full 2-pane session")
	}

	// Persist again and verify fresh Module restores layout on Init
	if err := m1.saveTerminalSessionStateSync(); err != nil {
		t.Fatalf("second save: %v", err)
	}
	_ = m1.Shutdown(context.Background())

	h2 := newStubHost(false)
	h2.dataDir = tmp
	h2.cfgPath = filepath.Join(tmp, "config", "config.toml")
	m2 := New()
	if err := m2.Init(h2); err != nil {
		t.Fatalf("m2.Init: %v", err)
	}
	defer func() { _ = m2.Shutdown(context.Background()) }()

	if len(m2.ws.Sessions) != 1 || m2.ws.Sessions[0].paneCount() != 2 {
		t.Fatalf("fresh module did not restore 2-pane session: sessions=%d", len(m2.ws.Sessions))
	}
	if !strings.EqualFold(m2.ws.Sessions[0].TabColor, "#F59E0B") {
		t.Fatalf("restored tab color = %q, want #F59E0B", m2.ws.Sessions[0].TabColor)
	}
}

func TestTerminalCommandsNeutralNameAndLivePreviewRollback(t *testing.T) {
	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	origShader := h.Config().Terminal.ShaderPreset
	origTheme := h.Config().Terminal.ThemePreset

	cmds := mod.Commands()
	if len(cmds) < 15 {
		t.Fatalf("expected rich upgraded command list, got %d", len(cmds))
	}
	var shaderCmd, themeCmd *host.CommandAction
	for i := range cmds {
		if strings.TrimSpace(cmds[i].LanguageNeutralName) == "" {
			t.Errorf("command %q missing LanguageNeutralName", cmds[i].ID)
		}
		if cmds[i].ID == "terminal.shader.retro_crt" {
			shaderCmd = &cmds[i]
		}
		if cmds[i].ID == "terminal.theme.dracula" {
			themeCmd = &cmds[i]
		}
	}
	if shaderCmd == nil || shaderCmd.OnPreview == nil || shaderCmd.OnCancelPreview == nil {
		t.Fatal("missing retro_crt shader preview command")
	}
	shaderCmd.OnPreview()
	if h.Config().Terminal.ShaderPreset != "retro_crt" {
		t.Fatalf("shader OnPreview did not apply retro_crt, got %q", h.Config().Terminal.ShaderPreset)
	}
	shaderCmd.OnCancelPreview()
	if h.Config().Terminal.ShaderPreset != origShader {
		t.Fatalf("shader OnCancelPreview did not restore %q, got %q", origShader, h.Config().Terminal.ShaderPreset)
	}

	if themeCmd == nil || themeCmd.OnPreview == nil || themeCmd.OnCancelPreview == nil {
		t.Fatal("missing dracula theme preview command")
	}
	themeCmd.OnPreview()
	if h.Config().Terminal.ThemePreset != "Dracula" {
		t.Fatalf("theme OnPreview did not apply Dracula, got %q", h.Config().Terminal.ThemePreset)
	}
	themeCmd.OnCancelPreview()
	if h.Config().Terminal.ThemePreset != origTheme {
		t.Fatalf("theme OnCancelPreview did not restore %q, got %q", origTheme, h.Config().Terminal.ThemePreset)
	}
}

func TestTerminalUpgradeNewModalsHeadlessRender(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	mod, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = mod.Shutdown(context.Background()) }()

	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		tt := ui.NewTester(func() {

			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
			})
			h.Overlays().RenderAll(pal)
		}, 1360, 860)

		// Render all 5 newly registered safety / MRU / snippet modals
		mod.ws.PasteConfirm = pasteConfirmModalState{
			Open:      true,
			Preview:   "echo line1\necho line2",
			Reason:    "both",
			LineCount: 2,
			RuneCount: 6000,
		}
		tt.Frame()
		mod.closePasteConfirmModal()

		mod.ws.LinkConfirm = linkConfirmModalState{
			Open: true,
			Validation: termkit.LinkValidation{
				Raw:        "https://xn--80ak6aa92e.com",
				Normalized: "https://xn--80ak6aa92e.com",
				Scheme:     "https",
				Risk:       termkit.LinkNeedsConfirm,
				ReasonCode: "untrusted_scheme",
				IDNWarning: "xn--80ak6aa92e.com (apple.com)",
			},
		}
		tt.Frame()
		mod.ws.LinkConfirm.clear()

		mod.ws.KeybindConflict = keybindConflictModalState{
			Open:           true,
			KeysLabel:      "Ctrl+Shift+D",
			ExistingAction: "Split Right",
		}
		tt.Frame()
		mod.ws.KeybindConflict.clear()

		mod.openMRUSwitcher(1)
		tt.Frame()
		mod.ws.MRUSwitcher.Open = false

		mod.openSaveSnippetModal(t.TempDir(), "npm test")
		tt.Frame()
		mod.ws.SaveSnippet.clear()

		// Render Interaction tab with all 4 new configuration cards
		mod.OpenTerminalAppearanceDrawer(2)
		tt.Frame()
		mod.ws.Appearance.Open = false
	}
}

func TestTerminalMultiSessionLazyRestore(t *testing.T) {
	tmp := t.TempDir()
	h1 := newStubHost(false)
	h1.dataDir = tmp
	h1.cfgPath = filepath.Join(tmp, "config", "config.toml")
	m1 := New()
	if err := m1.Init(h1); err != nil {
		t.Fatalf("m1.Init: %v", err)
	}
	defer func() { _ = m1.Shutdown(context.Background()) }()

	workDir := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(workDir, 0o755)
	s1, err := m1.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "TermA", WorkDir: workDir})
	if err != nil {
		t.Fatalf("open s1: %v", err)
	}
	if _, err := m1.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "TermB", WorkDir: workDir}); err != nil {
		t.Fatalf("open s2: %v", err)
	}
	if _, err := m1.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "TermC", WorkDir: workDir}); err != nil {
		t.Fatalf("open s3: %v", err)
	}
	m1.ws.ActiveSessionID = s1.ID
	if err := m1.saveTerminalSessionStateSync(); err != nil {
		t.Fatalf("saveTerminalSessionStateSync: %v", err)
	}

	h2 := newStubHost(false)
	h2.dataDir = tmp
	h2.cfgPath = filepath.Join(tmp, "config", "config.toml")
	m2 := New()
	if err := m2.Init(h2); err != nil {
		t.Fatalf("m2.Init: %v", err)
	}
	defer func() { _ = m2.Shutdown(context.Background()) }()

	if len(m2.ws.Sessions) != 3 {
		t.Fatalf("expected 3 restored sessions, got %d", len(m2.ws.Sessions))
	}
	lazyCnt := 0
	var lazySess *terminalSession
	for _, s := range m2.ws.Sessions {
		if ap := s.activePane(); ap != nil && ap.LazyPending {
			lazyCnt++
			lazySess = s
		}
	}
	if lazyCnt != 2 || lazySess == nil {
		t.Fatalf("expected 2 background lazy restored sessions (1 active live), got %d", lazyCnt)
	}
	m2.SelectTerminalSession(lazySess.ID)
	if ap := lazySess.activePane(); ap == nil || ap.LazyPending {
		t.Fatal("SelectTerminalSession did not materialize lazy restored terminal")
	}

	// 验证延迟恢复定时回调在会话已被用户关闭后不会复活已删除会话
	var closedLazy *terminalSession
	for _, s := range m2.ws.Sessions {
		if ap := s.activePane(); ap != nil && ap.LazyPending {
			closedLazy = s
			break
		}
	}
	if closedLazy == nil {
		t.Fatal("expected another lazy session for closed-session deferred-restore guard test")
	}
	m2.CloseTerminalSession(closedLazy.ID)
	if ok := m2.materializeDeferredActiveTerminal(closedLazy); ok {
		t.Fatal("materializeDeferredActiveTerminal resurrected a closed terminal session")
	}
	if ap := closedLazy.activePane(); ap != nil && ap.Running {
		t.Fatal("closed standalone lazy terminal unexpectedly became Running")
	}
}

func TestOutputWatchCrossChunkAndColorHTMLExport(t *testing.T) {
	// Issue #17: ERROR 拆分到 ER / ROR 两块以及 ANSI 序列跨块时必须命中
	re := regexp.MustCompile(`ERROR|FATAL`)
	wm := newLocalOutputWatchMatcher(re)
	if hit, ok := wm.Feed([]byte("\x1b[3")); ok || hit != "" {
		t.Fatalf("unexpected match on incomplete ESC: %q", hit)
	}
	if hit, ok := wm.Feed([]byte("1mER")); ok || hit != "" {
		t.Fatalf("unexpected match on ER prefix: %q", hit)
	}
	hit, ok := wm.Feed([]byte("ROR\x1b[0m happened"))
	if !ok || hit != "ERROR" {
		t.Fatalf("expected cross-chunk match ERROR, got (%q, %v)", hit, ok)
	}

	// Issue #18: HTML 导出必须保留 ANSI 颜色样式而非退化为无色纯文本
	pane := &terminalPane{
		DemoLines: []string{"\x1b[31mRED_ALERT\x1b[0m normal"},
	}
	raw := captureLocalPaneANSI(pane)
	if !strings.Contains(raw, "\x1b[31m") {
		t.Fatalf("captureLocalPaneANSI lost ANSI SGR codes: %q", raw)
	}
	htmlDoc := termkit.ExportTerminalHTML("Color Test", raw, true)
	if !strings.Contains(htmlDoc, "color:#") || !strings.Contains(htmlDoc, "RED_ALERT") {
		t.Fatalf("ExportTerminalHTML missing color span for red terminal text: %s", htmlDoc)
	}
}
