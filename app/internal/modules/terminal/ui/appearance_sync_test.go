package ui

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/uistore"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAppearanceSelectionPublishesConfigChangedEvent(t *testing.T) {
	h := newStubHost(false)
	h.dataDir = t.TempDir()
	h.cfgPath = filepath.Join(h.dataDir, "config.toml")
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())

	var reasons []string
	unsub := uistore.Subscribe(h.Events(), func(ev host.ConfigChangedEvent) {
		reasons = append(reasons, ev.Reason)
	})
	defer unsub()

	m.ApplyTerminalThemeSelection("Nord")
	if h.Config().Terminal.ThemePreset != "Nord" {
		t.Fatalf("expected ThemePreset=Nord, got %q", h.Config().Terminal.ThemePreset)
	}
	found := false
	for _, r := range reasons {
		if r == "terminal_appearance" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected ApplyTerminalThemeSelection to publish ConfigChangedEvent(terminal_appearance), got %v", reasons)
	}
}

func TestCustomThemeNotificationWaitsUntilDiskSaveCompletes(t *testing.T) {
	h := newStubHost(false)
	h.dataDir = t.TempDir()
	h.cfgPath = filepath.Join(h.dataDir, "config.toml")
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())

	saveStarted := make(chan struct{})
	releaseSave := make(chan struct{})
	origSave := saveCustomSchemesAtomicFn
	var saveOnce sync.Once
	saveCustomSchemesAtomicFn = func(path string, schemes []termkit.ColorScheme) error {
		saveOnce.Do(func() {
			close(saveStarted)
			<-releaseSave
		})
		return termkit.SaveCustomSchemesAtomic(path, schemes)
	}
	defer func() { saveCustomSchemesAtomicFn = origSave }()

	var (
		evMu       sync.Mutex
		themeEvent bool
		diskLoaded []termkit.ColorScheme
		notifiedCh = make(chan struct{}, 4)
	)
	unsub := uistore.Subscribe(h.Events(), func(ev host.ConfigChangedEvent) {
		if ev.Reason != "terminal_themes" {
			return
		}
		// 收到通知的瞬间立即从磁盘读取（模拟工作台与 SSH 模块行为）
		loaded, _ := termkit.LoadCustomSchemes(m.ws.CustomSchemesPath)
		evMu.Lock()
		themeEvent = true
		diskLoaded = loaded
		evMu.Unlock()
		select {
		case notifiedCh <- struct{}{}:
		default:
		}
	})
	defer unsub()

	sampleJSON := `{
		"name": "SyncOrderDark",
		"background": "#10141C",
		"foreground": "#E2E8F0",
		"cursorColor": "#38BDF8",
		"black": "#0F172A", "red": "#F87171", "green": "#4ADE80", "yellow": "#FACC15",
		"blue": "#60A5FA", "purple": "#C084FC", "cyan": "#22D3EE", "white": "#E2E8F0",
		"brightBlack": "#475569", "brightRed": "#FCA5A5", "brightGreen": "#86EFAC", "brightYellow": "#FDE047",
		"brightBlue": "#93C5FD", "brightPurple": "#D8B4FE", "brightCyan": "#67E8F9", "brightWhite": "#F8FAFC"
	}`
	if err := m.ImportSchemesFromText(sampleJSON, "SyncOrderDark"); err != nil {
		t.Fatalf("ImportSchemesFromText failed: %v", err)
	}

	select {
	case <-saveStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async custom theme save to start")
	}

	// 磁盘写入尚未完成前，绝不能提前发布 terminal_themes 事件
	evMu.Lock()
	premature := themeEvent
	evMu.Unlock()
	if premature {
		t.Fatal("terminal_themes notification fired BEFORE custom themes file was written to disk")
	}

	// 放行落盘，随后应立即收到通知，且磁盘文件已包含新导入配色
	close(releaseSave)
	select {
	case <-notifiedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for terminal_themes notification after disk save completed")
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(diskLoaded) != 1 || diskLoaded[0].Name != "SyncOrderDark" || diskLoaded[0].Foreground != "#E2E8F0" {
		t.Fatalf("subscriber read stale custom schemes on notification: %+v", diskLoaded)
	}
}

func TestCustomThemeSaveParticipatesInBeforeQuitAndRetry(t *testing.T) {
	h := newStubHost(false)
	h.dataDir = t.TempDir()
	h.cfgPath = filepath.Join(h.dataDir, "config.toml")
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())

	saveStarted := make(chan struct{})
	releaseSave := make(chan struct{})
	origSave := saveCustomSchemesAtomicFn
	var blockOnce sync.Once
	saveCustomSchemesAtomicFn = func(path string, schemes []termkit.ColorScheme) error {
		blockOnce.Do(func() {
			close(saveStarted)
			<-releaseSave
		})
		return termkit.SaveCustomSchemesAtomic(path, schemes)
	}
	defer func() { saveCustomSchemesAtomicFn = origSave }()

	sampleJSON := `{
		"name": "QuitGuardTheme",
		"background": "#111827",
		"foreground": "#F3F4F6",
		"cursorColor": "#60A5FA",
		"black": "#111827", "red": "#EF4444", "green": "#10B981", "yellow": "#F59E0B",
		"blue": "#3B82F6", "purple": "#8B5CF6", "cyan": "#06B6D4", "white": "#F3F4F6",
		"brightBlack": "#4B5563", "brightRed": "#F87171", "brightGreen": "#34D399", "brightYellow": "#FBBF24",
		"brightBlue": "#60A5FA", "brightPurple": "#A78BFA", "brightCyan": "#22D3EE", "brightWhite": "#FFFFFF"
	}`
	if err := m.ImportSchemesFromText(sampleJSON, "QuitGuardTheme"); err != nil {
		t.Fatalf("ImportSchemesFromText failed: %v", err)
	}
	select {
	case <-saveStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for custom theme save to start")
	}

	// 在途配色保存未完成前，BeforeQuit 必须阻塞等待，绝不可提前放行退出
	quitDone := make(chan *host.QuitBlocker, 1)
	go func() {
		quitDone <- m.BeforeQuit(false)
	}()
	select {
	case b := <-quitDone:
		close(releaseSave)
		t.Fatalf("BeforeQuit returned prematurely (%+v) while custom theme save was still blocked", b)
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseSave)
	select {
	case b := <-quitDone:
		if b != nil {
			t.Fatalf("expected nil QuitBlocker after custom theme save succeeded, got %+v", b)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("BeforeQuit did not unblock after custom theme save completed")
	}
	loaded, err := termkit.LoadCustomSchemes(m.ws.CustomSchemesPath)
	if err != nil || len(loaded) != 1 || loaded[0].Name != "QuitGuardTheme" {
		t.Fatalf("expected flushed custom theme on disk, got loaded=%+v err=%v", loaded, err)
	}

	// 保存失败时，BeforeQuit 必须返回 QuitBlocker 并支持 RetrySave 重试落盘
	wantErr := errors.New("simulated custom theme disk failure")
	var failMu sync.Mutex
	shouldFail := true
	saveCustomSchemesAtomicFn = func(path string, schemes []termkit.ColorScheme) error {
		failMu.Lock()
		fail := shouldFail
		failMu.Unlock()
		if fail {
			return wantErr
		}
		return termkit.SaveCustomSchemesAtomic(path, schemes)
	}
	sampleJSON2 := `{
		"name": "QuitRetryTheme",
		"background": "#0B1020",
		"foreground": "#E5E7EB",
		"cursorColor": "#38BDF8",
		"black": "#0B1020", "red": "#F87171", "green": "#4ADE80", "yellow": "#FACC15",
		"blue": "#60A5FA", "purple": "#C084FC", "cyan": "#22D3EE", "white": "#E5E7EB",
		"brightBlack": "#475569", "brightRed": "#FCA5A5", "brightGreen": "#86EFAC", "brightYellow": "#FDE047",
		"brightBlue": "#93C5FD", "brightPurple": "#D8B4FE", "brightCyan": "#67E8F9", "brightWhite": "#FFFFFF"
	}`
	if err := m.ImportSchemesFromText(sampleJSON2, "QuitRetryTheme"); err != nil {
		t.Fatalf("second ImportSchemesFromText failed: %v", err)
	}
	blocker := m.BeforeQuit(false)
	if blocker == nil || !blocker.HasUnsaved || blocker.RetrySave == nil {
		t.Fatalf("expected QuitBlocker with RetrySave on custom theme write failure, got %+v", blocker)
	}
	failMu.Lock()
	shouldFail = false
	failMu.Unlock()
	if err := blocker.RetrySave(); err != nil {
		t.Fatalf("QuitBlocker.RetrySave failed: %v", err)
	}
	loaded2, err := termkit.LoadCustomSchemes(m.ws.CustomSchemesPath)
	if err != nil || len(loaded2) != 2 {
		t.Fatalf("expected 2 themes on disk after RetrySave, got len=%d err=%v", len(loaded2), err)
	}
}

func TestTerminalScrollMultiplierDiscreteSpeedAndHotSync(t *testing.T) {
	m, h := newIsolatedTerminalModule(t, true)
	defer func() { _ = m.Shutdown(context.Background()) }()

	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollMultiplier = 0.999
	})
	m.captureAppliedAppearanceFingerprints()

	conn := newFindTestConn()
	var scrolled []int
	term, err := terminal.New(terminal.Options{
		Conn:             conn,
		NoExitMessage:    true,
		NoBlink:          true,
		ScrollMultiplier: termtheme.ResolveScrollMultiplier(m.cfg().Terminal),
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

	pane := &terminalPane{
		ID:               "tp-scroll",
		Term:             term,
		Running:          true,
		ScrollbarTracker: termkit.NewScrollbarTracker(),
		CreatedAt:        time.Now(),
	}
	sess := &terminalSession{
		ID:           "ts-scroll",
		ActivePaneID: pane.ID,
		Root:         termkit.NewLeaf(pane.ID),
		Panes:        map[string]*terminalPane{pane.ID: pane},
		CreatedAt:    time.Now(),
		LastActiveAt: time.Now(),
	}
	m.ws.Sessions = append(m.ws.Sessions, sess)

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

	// Fine-grained 0.999 -> 1.0 change via ConfigChangedEvent must hot-sync so first notch scrolls 3 rows (not 2).
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollMultiplier = 1.0
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "terminal_appearance"})
	tt.Wheel(mid, 0, -notchDY, false, 0)
	tt.Frame()

	// Default 1.0x after ApplyTerminalInteractionOnlyToAll must keep 3 rows/notch (same as workspace).
	m.ApplyTerminalInteractionOnlyToAll()
	tt.Wheel(mid, 0, -notchDY, false, 0)
	tt.Frame()

	// Updating ScrollMultiplier via external ConfigChangedEvent must hot-sync via InteractionFingerprint.
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollMultiplier = 2.0
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "terminal_appearance"})
	tt.Wheel(mid, 0, -notchDY, false, 0)
	tt.Frame()

	if len(scrolled) != 3 || scrolled[0] != -3 || scrolled[1] != -3 || scrolled[2] != -6 {
		t.Fatalf("console terminal wheel rows = %v, want [-3 -3 -6]", scrolled)
	}
}
