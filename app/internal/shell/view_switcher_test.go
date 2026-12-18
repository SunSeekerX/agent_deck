package shell

import (
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func TestThreeModesPreserveConsoleAndProjectLayout(t *testing.T) {
	for _, initial := range []host.ModuleID{host.ModuleSessions, host.ModuleAssistant} {
		t.Run(string(initial), func(t *testing.T) {
			ui.TakeTurn(t)
			agents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
			history := &fakeFeature{id: host.ModuleSessions, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Sessions"}}
			workbench := &fakeFeature{id: host.ModuleCodeWorkspace, meta: host.ModuleMeta{Hidden: true, Label: "Workspace"}}
			chat := &fakeFeature{id: host.ModuleAssistant, meta: host.ModuleMeta{Hidden: true, Label: "Assistant"}}
			a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "zh-Hans", InitialModule: initial}, agents, history, workbench, chat)
			defer func() { _ = a.Shutdown() }()
			port := &fakeWorkspacePort{width: 260, termOnly: true}
			host.RegisterService[host.CodeWorkspacePort](a.Services(), port)
			mount := ui.NewSignal(true)
			tt := ui.NewTester(func() { ui.Show(mount.Get, a.View) }, 1080, 680)
			defer func() { mount.Set(false); tt.Close() }()
			click := func(key string) {
				t.Helper()
				tt.Advance(280 * time.Millisecond)
				tt.Frame()
				if err := tt.Click(i18n.T(key)); err != nil {
					t.Fatal(err)
				}
				tt.Advance(280 * time.Millisecond)
				tt.Frame()
			}
			wantConsole := host.ModuleSessions
			if initial == host.ModuleAssistant {
				wantConsole = host.ModuleAgents
				if !a.inConversation() {
					t.Fatal("explicit launch did not enter chat")
				}
			} else {
				click("t_assistant_chat")
				if !a.inConversation() || len(chat.navPayloads) != 1 || chat.navPayloads[0] != "chat" {
					t.Fatal("third mode is not the conversation workspace")
				}
			}
			if _, ok := tt.Find(i18n.T("t_codews_mode_project_terminal")); ok {
				t.Fatal("left an extra terminal mode")
			}
			click("t_codews_mode_workbench")
			if !a.isWorkspaceMode() || a.inConversation() || !port.termOnly {
				t.Fatal("workbench layout was changed by chat")
			}
			click("t_codews_mode_console")
			if a.ActiveModule() != wantConsole || a.isWorkspaceMode() {
				t.Fatalf("unexpected console %s", a.ActiveModule())
			}
			click("t_codews_mode_workbench")
			click("t_assistant_chat")
			if !a.inConversation() || !port.termOnly {
				t.Fatal("failed to return to chat with preserved layout")
			}
			click("t_codews_mode_console")
			if a.ActiveModule() != wantConsole {
				t.Fatal("console selection lost")
			}
			if reads := tt.Untracked(); len(reads) > 0 {
				t.Errorf("unexpected reactive reads: %v", reads)
			}
		})
	}
}

type shortcutAssistantFeature struct {
	fakeFeature
	onRender       func()
	globalShortcut func()
}

func (f *shortcutAssistantFeature) Render(p uikit.Palette) {
	f.fakeFeature.Render(p)
	if f.onRender != nil {
		f.onRender()
	}
}

func (f *shortcutAssistantFeature) HandleShortcut() bool {
	if f.globalShortcut != nil {
		f.globalShortcut()
	}
	return false
}

func TestConversationTopBarRightControlsTwoModeSwitcherAndCtrlBGuard(t *testing.T) {
	ui.TakeTurn(t)
	quickstart := &fakeFeature{id: host.ModuleQuickstart, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Quickstart"}}
	agents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	sessions := &fakeFeature{id: host.ModuleSessions, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Sessions"}}
	settings := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Hidden: true, Label: "Settings"}}
	var a *App
	chatCtrlBHits, globalHits := 0, 0
	chat := &shortcutAssistantFeature{
		fakeFeature: fakeFeature{id: host.ModuleAssistant, meta: host.ModuleMeta{Hidden: true, Label: "Assistant"}},
		onRender: func() {
			ui.Shortcut(ui.Cmd, ui.KeyB, func() { chatCtrlBHits++ })
		},
		globalShortcut: func() {
			ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyI, func() { globalHits++ })
		},
	}

	cfg := appcfg.DefaultConfig()
	cfg.ActiveModule = string(host.ModuleSessions)
	// Intentionally omit CodeWorkspacePort to verify [Console | Chat] 2-mode switcher still renders.
	a = New(Options{
		DataDir:              t.TempDir(),
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "zh-Hans",
		InitialConfig:        &cfg,
		InitialModule:        host.ModuleAssistant,
	}, quickstart, agents, sessions, settings, chat)
	defer func() { _ = a.Shutdown() }()

	if !a.inConversation() {
		t.Fatal("expected initial --module assistant to enter conversation mode")
	}
	if len(chat.navPayloads) != 1 || chat.navPayloads[0] != "chat" {
		t.Fatalf("expected initial --module assistant payload [chat], got %v", chat.navPayloads)
	}

	mount := ui.NewSignal(true)
	tt := ui.NewTester(func() { ui.Show(mount.Get, a.View) }, 1280, 720)
	defer func() { mount.Set(false); tt.Close() }()
	tt.Frame()

	// 1. Two-mode switcher [Console | Chat] present without CodeWorkspacePort, no workbench option.
	for _, key := range []string{"t_codews_mode_console", "t_assistant_chat"} {
		if _, ok := tt.Find(i18n.T(key)); !ok {
			t.Fatalf("expected 2-mode switcher item %s in conversation mode", key)
		}
	}
	if _, ok := tt.Find(i18n.T("t_codews_mode_workbench")); ok {
		t.Fatal("workbench mode should not appear when CodeWorkspacePort is unregistered")
	}

	// 2. Global search omitted, right-side topbar controls remain visible in conversation mode.
	if a.searchInput != nil {
		t.Fatal("expected global searchInput nil in conversation mode")
	}
	if _, ok := tt.Find(i18n.T("t_nav_topbar_global_search")); ok {
		t.Fatal("global search should be hidden in conversation mode")
	}
	for _, key := range []string{"t_nav_action_settings", "t_shell_notify_pill_label"} {
		if _, ok := tt.Find(i18n.T(key)); !ok {
			t.Fatalf("expected right-side topbar control %s visible in conversation mode", key)
		}
	}

	// 3. Ctrl+B in conversation mode must NOT toggle cfg.SidebarCollapsed; view-scoped Ctrl+B and ShortcutProvider work.
	wasCollapsed := a.cfg.SidebarCollapsed
	tt.KeyPress(ui.Cmd, ui.KeyB)
	tt.KeyPress(ui.Cmd|ui.Shift, ui.KeyI)
	tt.Frame()
	if a.cfg.SidebarCollapsed != wasCollapsed {
		t.Fatalf("Ctrl+B toggled cfg.SidebarCollapsed in conversation mode: %v -> %v", wasCollapsed, a.cfg.SidebarCollapsed)
	}
	if chatCtrlBHits != 1 || globalHits != 1 {
		t.Fatalf("expected assistant view Ctrl+B hits=1 & ShortcutProvider hits=1, got %d & %d", chatCtrlBHits, globalHits)
	}

	// 4. Switching back to Console restores saved cfg.ActiveModule (sessions), NOT quickstart!
	if err := tt.Click(i18n.T("t_codews_mode_console")); err != nil {
		t.Fatalf("click console mode: %v", err)
	}
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	if a.ActiveModule() != host.ModuleSessions || a.inConversation() {
		t.Fatalf("expected console return to saved ModuleSessions, got %s (inConv=%v)", a.ActiveModule(), a.inConversation())
	}

	// 5. Ctrl+B in console mode still toggles cfg.SidebarCollapsed!
	tt.KeyPress(ui.Cmd, ui.KeyB)
	tt.Frame()
	if a.cfg.SidebarCollapsed == wasCollapsed {
		t.Fatal("Ctrl+B failed to toggle cfg.SidebarCollapsed in console mode")
	}
	if chatCtrlBHits != 1 {
		t.Fatalf("assistant Ctrl+B should not fire outside conversation mode, hits=%d", chatCtrlBHits)
	}

	// 6. Second-instance routing `--module assistant` wakes cleanly with "chat" payload.
	a.HandleSecondInstanceModule("assistant")
	tt.Frame()
	if !a.inConversation() {
		t.Fatal("HandleSecondInstanceModule(assistant) did not enter conversation mode")
	}
	if len(chat.navPayloads) != 2 || chat.navPayloads[1] != "chat" {
		t.Fatalf("expected second-instance assistant payload [chat, chat], got %v", chat.navPayloads)
	}

	if reads := tt.Untracked(); len(reads) > 0 {
		t.Errorf("unexpected reactive reads: %v", reads)
	}
}

func TestAssistantInitialStartupWithoutSavedModuleFallsBackToAgentsNotQuickstart(t *testing.T) {
	ui.TakeTurn(t)
	quickstart := &fakeFeature{id: host.ModuleQuickstart, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Quickstart"}}
	agents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	chat := &fakeFeature{id: host.ModuleAssistant, meta: host.ModuleMeta{Hidden: true, Label: "Assistant"}}

	a := New(Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		InitialModule:        host.ModuleAssistant,
	}, quickstart, agents, chat)
	defer func() { _ = a.Shutdown() }()

	if !a.inConversation() {
		t.Fatal("expected conversation mode")
	}
	mount := ui.NewSignal(true)
	tt := ui.NewTester(func() { ui.Show(mount.Get, a.View) }, 1080, 680)
	defer func() { mount.Set(false); tt.Close() }()
	tt.Frame()
	wasCollapsed := a.cfg.SidebarCollapsed
	tt.KeyPress(ui.Cmd, ui.KeyB)
	tt.Frame()
	if a.cfg.SidebarCollapsed != wasCollapsed {
		t.Fatalf("Ctrl+B without assistant shortcut must still not toggle SidebarCollapsed in conversation mode")
	}

	a.showConsole()
	if a.ActiveModule() != host.ModuleAgents {
		t.Fatalf("expected fallback console module agents (not quickstart), got %s", a.ActiveModule())
	}
}

func TestBrandLogoAboutAndPreferencesCloseReturnPath(t *testing.T) {
	ui.TakeTurn(t)
	agents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	network := &fakeFeature{id: host.ModuleNetwork, meta: host.ModuleMeta{Group: host.GroupConnect, Label: "Network"}}
	settings := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Hidden: true, Label: "Settings"}}
	workbench := &fakeFeature{id: host.ModuleCodeWorkspace, meta: host.ModuleMeta{Hidden: true, Label: "Workspace"}}
	chat := &fakeFeature{id: host.ModuleAssistant, meta: host.ModuleMeta{Hidden: true, Label: "Assistant"}}

	a := New(Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "zh-Hans",
		InitialModule:        host.ModuleAgents,
	}, agents, network, settings, workbench, chat)
	defer func() { _ = a.Shutdown() }()

	port := &fakeWorkspacePort{width: 260}
	host.RegisterService[host.CodeWorkspacePort](a.Services(), port)

	mount := ui.NewSignal(true)
	tt := ui.NewTester(func() { ui.Show(mount.Get, a.View) }, 1200, 720)
	defer func() { mount.Set(false); tt.Close() }()
	tt.Frame()

	clickLabel := func(lbl string) {
		t.Helper()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		if err := tt.Click(lbl); err != nil {
			t.Fatalf("Click(%q) failed: %v", lbl, err)
		}
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}

	// 1. Enter Workbench -> open full-page Preferences -> close Preferences (returns to Workbench).
	clickLabel(i18n.T("t_codews_mode_workbench"))
	if !a.isWorkspaceMode() {
		t.Fatal("expected Workbench mode")
	}
	clickLabel(i18n.T("t_nav_action_settings"))
	if a.isWorkspaceMode() || a.ActiveModule() != host.ModuleSettings {
		t.Fatalf("expected full-page Settings from Workbench, ws=%v mod=%s", a.isWorkspaceMode(), a.ActiveModule())
	}
	clickLabel(i18n.T("t_nav_action_settings"))
	if !a.isWorkspaceMode() {
		t.Fatal("expected closing Preferences to return to Workbench")
	}

	// 2. Switch to Console -> enter Network -> click Brand Logo (About) -> click Preferences to close.
	// Must return to Console / Network, NOT stale Workbench!
	clickLabel(i18n.T("t_codews_mode_console"))
	clickLabel("Network")
	if a.isWorkspaceMode() || a.ActiveModule() != host.ModuleNetwork {
		t.Fatalf("expected Console Network active, ws=%v mod=%s", a.isWorkspaceMode(), a.ActiveModule())
	}
	clickLabel("AgentDeck " + updater.DisplayVersion())
	if a.ActiveModule() != host.ModuleSettings {
		t.Fatalf("expected Brand Logo click to navigate to Settings/About, got %s", a.ActiveModule())
	}
	clickLabel(i18n.T("t_nav_action_settings"))
	if a.isWorkspaceMode() || a.ActiveModule() != host.ModuleNetwork {
		t.Fatalf("expected closing Preferences after Brand Logo About to return to Network (not Workbench), ws=%v mod=%s",
			a.isWorkspaceMode(), a.ActiveModule())
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked signal reads: %v", untracked)
	}
}
