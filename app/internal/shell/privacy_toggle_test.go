package shell

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

func TestShellTopBarShortcutAndCommandPaletteTogglePrivacy(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents)
	defer func() { _ = a.Shutdown() }()

	if !a.Config().PrivacyMask {
		t.Fatalf("expected fresh shell config PrivacyMask=true by default")
	}

	var reasons []string
	unsub := uistore.Subscribe(a.Events(), func(ev host.ConfigChangedEvent) {
		reasons = append(reasons, ev.Reason)
	})
	defer unsub()

	tt := ui.NewTester(a.View, 1280, 800)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. TopBar renders privacy ON pill and clicking it toggles OFF + broadcasts privacy_mask event.
	if !tt.HasText(i18n.T("t_privacy_pill_on")) {
		t.Fatalf("expected topbar-privacy pill ON by default, texts=%v", tt.Texts())
	}
	if err := tt.Click(i18n.T("t_privacy_pill_on")); err != nil {
		t.Fatalf("click topbar-privacy ON failed: %v", err)
	}
	tt.Frame()
	if a.Config().PrivacyMask {
		t.Fatalf("expected PrivacyMask=false after clicking topbar-privacy")
	}
	if !tt.HasText(i18n.T("t_privacy_pill_off")) {
		t.Fatalf("expected topbar-privacy pill to update to OFF state")
	}
	if len(reasons) == 0 || reasons[len(reasons)-1] != "privacy_mask" {
		t.Fatalf("expected ConfigChangedEvent(privacy_mask), got %v", reasons)
	}

	// 2. Global shortcut Ctrl+Alt+P toggles PrivacyMask back ON.
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyP)
	tt.Frame()
	if !a.Config().PrivacyMask {
		t.Fatalf("expected Ctrl+Alt+P shortcut to toggle PrivacyMask back ON")
	}
	if !tt.HasText(i18n.T("t_privacy_pill_on")) {
		t.Fatalf("expected topbar-privacy pill back to ON after Ctrl+Alt+P")
	}

	// 3. Command palette exposes act:privacy and executing it toggles PrivacyMask OFF.
	items := a.CollectCommandPaletteItems()
	var privacyItem *host.CommandAction
	for i := range items {
		if items[i].ID == "act:privacy" {
			privacyItem = &items[i]
			break
		}
	}
	if privacyItem == nil || privacyItem.Execute == nil {
		t.Fatalf("expected act:privacy command in command palette")
	}
	privacyItem.Execute()
	tt.Frame()
	if a.Config().PrivacyMask {
		t.Fatalf("expected act:privacy command to toggle PrivacyMask OFF")
	}

	// 4. (#7) Plaintext copy toast shown while privacy is OFF must disappear immediately when privacy turns back ON.
	a.copyTextToClipboard("OAuth Account", "myPlaintextSecretCopyValue9988")
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "myPlaintextSecretCopyValue9988") {
		t.Fatalf("expected plaintext copy toast visible while PrivacyMask=false")
	}
	host.SetPrivacyMask(a, true)
	tt.Frame()
	for _, wait := range []time.Duration{0, 16 * time.Millisecond, 60 * time.Millisecond, 250 * time.Millisecond} {
		tt.Advance(wait)
		tt.Frame()
		if strings.Contains(strings.Join(tt.Texts(), "\n"), "myPlaintextSecretCopyValue9988") {
			t.Fatalf("plaintext in toast after privacy switch, wait=%v", wait)
		}
	}
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "myPlaintextSecretCopyValue9988") {
		t.Fatalf("#7 plaintext copy toast lingered after re-enabling PrivacyMask: %v", tt.Texts())
	}

	// 5. (#15) Global Ctrl+Alt+P shortcut MUST still toggle PrivacyMask even while a Modal() dialog is open.
	a.OpenShortcutsModal()
	tt.Frame()
	if !a.Overlays().HasBlockingModal() {
		t.Fatalf("expected shortcuts modal to be open and blocking")
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyP)
	tt.Frame()
	if a.Config().PrivacyMask {
		t.Fatalf("#15 Ctrl+Alt+P failed to toggle PrivacyMask OFF while Modal() dialog was open")
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyP)
	tt.Frame()
	if !a.Config().PrivacyMask {
		t.Fatalf("#15 Ctrl+Alt+P failed to toggle PrivacyMask back ON while Modal() dialog was open")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	host.SetPrivacyMask(a, false)
	a.Confirm(host.ConfirmSpec{Title: "Review", Message: "Remove octocat_demo?", MaskedMessage: "Remove oc***mo?", Details: "Host relay.example.com"})
	tt.Frame()
	if !tt.HasText("Remove octocat_demo?") {
		t.Fatal("missing plaintext confirmation")
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyP)
	tt.Frame()
	screen := strings.Join(tt.Texts(), "\n")
	if !tt.HasText("Remove oc***mo?") || strings.Contains(screen, "octocat_demo") || strings.Contains(screen, "relay.example.com") || !a.confirmModal.Open {
		t.Fatalf("open confirmation did not relock in place: %q", screen)
	}
	a.finishConfirmation(false)
	var relocks int
	defer uistore.Subscribe(a.Events(), func(host.PrivacyRelockEvent) { relocks++ })()
	tt.SetWindowActive(true)
	tt.Frame()
	tt.SetWindowActive(false)
	tt.Frame()
	if relocks != 1 || !a.Config().PrivacyMask {
		t.Fatalf("window deactivation should relock once without changing preferences: %d", relocks)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads during shell privacy toggle, got %v", got)
	}
}

func TestShellStatusBarHostsAwakePrivacyAndLanguageIndicators(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	fSettings := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Settings", Hidden: true}}
	fAssistant := &fakeFeature{id: host.ModuleAssistant, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Chat", Hidden: true}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents, fSettings, fAssistant)
	defer func() { _ = a.Shutdown() }()

	tt := ui.NewTester(a.View, 1280, 800)
	t.Cleanup(tt.Close)
	tt.Frame()

	// Top-left sidebar header hosts the mode switcher with zero position shift when switching to Chat mode.
	rConsole, ok := tt.Find(i18n.T("t_codews_mode_console"))
	if !ok || rConsole.X > 240 || rConsole.Y > 48 {
		t.Fatalf("expected mode switcher in top-left sidebar header (X<=240, Y<=48), ok=%v rect=%+v", ok, rConsole)
	}
	a.Navigate(host.ModuleAssistant, "chat")
	tt.Frame()
	rChat, ok := tt.Find(i18n.T("t_codews_mode_console"))
	if !ok || rChat.X != rConsole.X || rChat.Y != rConsole.Y || rChat.H != rConsole.H {
		t.Fatalf("mode switcher shifted between console %+v and chat %+v", rConsole, rChat)
	}
	a.showConsole()
	tt.Frame()

	// Clicking Preferences once opens settings; clicking a second time closes settings and returns to Agents.
	a.toggleSettings()
	tt.Frame()
	if a.ActiveModule() != host.ModuleSettings {
		t.Fatalf("expected ActiveModule=settings after first toggleSettings, got %s", a.ActiveModule())
	}
	a.toggleSettings()
	tt.Frame()
	if a.ActiveModule() != host.ModuleAgents {
		t.Fatalf("expected ActiveModule=agents after second toggleSettings, got %s", a.ActiveModule())
	}

	// Awake, Privacy, Language, and Notify pills are anchored in the bottom status bar (Y >= 750 in 800px window).
	for _, label := range []string{
		i18n.T("t_shell_awake_pill_smart"),
		i18n.T("t_privacy_pill_on"),
		i18n.InfoFor("en").NativeName,
		i18n.T("t_shell_notify_pill_label"),
	} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("expected status bar indicator %q to be visible, texts=%v", label, tt.Texts())
		}
		if r.Y < 750 {
			t.Fatalf("expected indicator %q in bottom status bar (Y >= 750), got Y=%.1f", label, r.Y)
		}
	}

	// Clicking Awake & Language in bottom status bar opens their popovers cleanly.
	if err := tt.Click(i18n.T("t_shell_awake_pill_smart")); err != nil {
		t.Fatalf("click bottom status bar awake pill failed: %v", err)
	}
	tt.Frame()
	if !a.hubUI.AwakePopoverOpen {
		t.Fatal("expected AwakePopoverOpen=true after clicking sb-awake")
	}

	// Dismiss awake popover before opening language popover
	a.hubUI.AwakePopoverOpen = false
	uikit.BumpUI()
	tt.Frame()

	if err := tt.Click(i18n.InfoFor("en").NativeName); err != nil {
		t.Fatalf("click bottom status bar language pill failed: %v", err)
	}
	tt.Frame()
	if !a.hubUI.LangPopoverOpen {
		t.Fatal("expected LangPopoverOpen=true after clicking sb-lang")
	}
	a.hubUI.LangPopoverOpen = false
	uikit.BumpUI()
	tt.Frame()

	// Appearance toggle lives in the bottom-right status bar (Y >= 750 in 800px window) so window controls stay clean.
	themeTip := i18n.T("t_nav_topbar_appearance_system")
	if r, ok := tt.Find(themeTip); ok && r.Y <= 60 {
		t.Fatalf("expected top bar right to stay clean without appearance toggle, got rect=%+v", r)
	}
	themeLbl := i18n.T("t_settings_appearance_system")
	if r, ok := tt.Find(themeLbl); !ok || r.Y < 750 {
		t.Fatalf("expected appearance toggle %q in bottom status bar (Y >= 750), ok=%v rect=%+v", themeLbl, ok, r)
	}
	if err := tt.Click(themeLbl); err != nil {
		t.Fatalf("click bottom status bar appearance toggle failed: %v", err)
	}
	tt.Frame()
	if a.effectiveAppearanceMode() == appcfg.AppearanceSystem {
		t.Fatal("expected clicking bottom status bar appearance toggle to cycle appearance mode")
	}

	// In conversation mode (no bottom status bar), appearance toggle moves to top-left near brand controls, keeping top-right window controls clean.
	a.Navigate(host.ModuleAssistant, "chat")
	tt.Frame()
	curMode := a.effectiveAppearanceMode()
	convThemeTip := i18n.T(pick(curMode == appcfg.AppearanceLight, "t_nav_topbar_appearance_light", pick(curMode == appcfg.AppearanceDark, "t_nav_topbar_appearance_dark", "t_nav_topbar_appearance_system")))
	if r, ok := tt.Find(convThemeTip); !ok || r.Y > 60 || r.X > 500 {
		t.Fatalf("expected conversation-mode appearance toggle %q in top-left (Y <= 60, X <= 500), ok=%v rect=%+v", convThemeTip, ok, r)
	}

	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked signal reads, got %v", got)
	}
}

func TestShellPreWindowUpdateQueueSettingsReturnPathsAndCollapsedAlignment(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	fNetwork := &fakeFeature{id: host.ModuleNetwork, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Network"}}
	fCodeWS := &fakeFeature{id: host.ModuleCodeWorkspace, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Workspace", Hidden: true}}
	fSettings := &fakeFeature{id: host.ModuleSettings, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Settings", Hidden: true}}
	fAssistant := &fakeFeature{id: host.ModuleAssistant, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Chat", Hidden: true}}

	// 1. Review #1: Before AttachWindow runs in desktop mode (DisableDesktop=false, win==nil, uiUpdateHook==nil),
	// background timer/worker calls to UpdateUI MUST queue rather than executing concurrently on background goroutines.
	aPre := New(Options{Demo: true, DisableDesktop: false, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents)
	var ran atomic.Bool
	doneBg := make(chan struct{})
	go func() {
		defer close(doneBg)
		aPre.UpdateUI(func() { ran.Store(true) })
	}()
	<-doneBg
	if ran.Load() {
		_ = aPre.Shutdown()
		t.Fatal("UpdateUI executed immediately on background goroutine before AttachWindow")
	}
	aPre.preWinMu.Lock()
	queued := len(aPre.preWinQueue)
	aPre.preWinMu.Unlock()
	if queued != 1 {
		_ = aPre.Shutdown()
		t.Fatalf("expected 1 queued pre-window UI callback, got %d", queued)
	}
	_ = aPre.Shutdown()
	aPre.preWinMu.Lock()
	afterShutdown := len(aPre.preWinQueue)
	aPre.preWinMu.Unlock()
	if afterShutdown != 0 {
		t.Fatalf("expected preWinQueue cleared on Shutdown, got %d", afterShutdown)
	}

	// 2. Review #8 (Shell): Switching from Network to Workbench fires Network.OnLeave() immediately.
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"},
		fAgents, fNetwork, fCodeWS, fSettings, fAssistant)
	defer func() { _ = a.Shutdown() }()

	a.Navigate(host.ModuleNetwork, nil)
	leaveBefore := fNetwork.leaveCount
	a.SetSidebarMode("workspace")
	if fNetwork.leaveCount != leaveBefore+1 {
		t.Fatalf("expected Network.OnLeave on SetSidebarMode(workspace): before=%d after=%d", leaveBefore, fNetwork.leaveCount)
	}

	// 3. Review #22a: Opening full-page Preferences from Workbench and closing it restores Workbench AND activeModule,
	// so clicking Console next returns to Network (not Settings).
	a.toggleSettings()
	if a.ActiveModule() != host.ModuleSettings || a.isWorkspaceMode() {
		t.Fatalf("expected full-page Settings open, active=%s ws=%v", a.ActiveModule(), a.isWorkspaceMode())
	}
	a.toggleSettings()
	if !a.isWorkspaceMode() {
		t.Fatal("expected closing Settings to return to Workbench mode")
	}
	a.showConsole()
	if a.ActiveModule() != host.ModuleNetwork {
		t.Fatalf("expected Console after Workbench->Settings->Workbench to restore Network, got %s", a.ActiveModule())
	}

	// A direct route from the logo must replace the previous workspace return target.
	a.Navigate(host.ModuleSettings, "about")
	a.Navigate(host.ModuleSettings, "logs")
	a.toggleSettings()
	if a.ActiveModule() != host.ModuleNetwork || a.isWorkspaceMode() {
		t.Fatalf("direct settings route restored stale destination: active=%s workspace=%v", a.ActiveModule(), a.isWorkspaceMode())
	}

	// Opening full-page Preferences from Chat and closing it must NOT overwrite lastConsole with ModuleSettings.
	a.Navigate(host.ModuleAssistant, "chat")
	a.toggleSettings()
	if a.ActiveModule() != host.ModuleSettings {
		t.Fatalf("expected Settings open from Chat, got %s", a.ActiveModule())
	}
	a.toggleSettings()
	if a.ActiveModule() != host.ModuleAssistant {
		t.Fatalf("expected return to Chat after closing Settings, got %s", a.ActiveModule())
	}
	a.showConsole()
	if a.ActiveModule() != host.ModuleNetwork {
		t.Fatalf("expected Console after Chat->Settings->Chat to restore Network (not Settings), got %s", a.ActiveModule())
	}

	// 4. Review #22b: Collapsed sidebar mode switcher must have 0.00px horizontal shift vs Chat mode.
	a.UpdateConfig(func(cfg *appcfg.Config) { cfg.SidebarCollapsed = true })
	tt := ui.NewTester(a.View, 1280, 800)
	t.Cleanup(tt.Close)
	tt.Frame()

	rCollapsed, ok := tt.Find(i18n.T("t_codews_mode_console"))
	if !ok {
		t.Fatal("missing mode switcher in collapsed console mode")
	}
	a.Navigate(host.ModuleAssistant, "chat")
	tt.Frame()
	rChat, ok := tt.Find(i18n.T("t_codews_mode_console"))
	if !ok {
		t.Fatal("missing mode switcher in chat mode")
	}
	if rCollapsed.X != rChat.X || rCollapsed.Y != rChat.Y || rCollapsed.H != rChat.H {
		t.Fatalf("collapsed mode switcher shifted vs chat: collapsed=%+v chat=%+v", rCollapsed, rChat)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}
