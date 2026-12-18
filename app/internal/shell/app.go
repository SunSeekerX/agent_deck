package shell

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Options configures the L4 shell microkernel instance.
type Options struct {
	Demo, DevMode, UseRealData, Portable, DisableDesktop, DisableTrayAndHotKey bool
	DataDir, ConfigPath, LanguageOverride, LogLevelOverride, InitialImportURI  string
	AppearanceOverride                                                         appcfg.AppearanceMode
	InitialModule                                                              host.ModuleID
	InitialLayout                                                              *appcfg.DataLayout
	InitialConfig                                                              *appcfg.Config
	InitialConfigErr                                                           error
	OnHubOpened                                                                func(layout appcfg.DataLayout, hub *storage.Hub)
	OnHubClosing                                                               func(layout appcfg.DataLayout)
}

type themeCache struct { theme *ui.Theme; dark bool; preset, font, loc string; bright, fontSize int }

// App is the thin L4 desktop shell microkernel hosting vertical feature modules.
type App struct {
	opts                                                                                     Options
	layout                                                                                   appcfg.DataLayout
	cfg                                                                                      appcfg.Config
	loadErr, query, scanStage, registeredHotKey, registeredQuakeKey, renderCrashMsg, renderCrashFile, lastSyncKey string
	writable, scanning, revealed, initialBootstrapped, testTray, quitting, quitApproved, quitDiscard, quitBlockersBypass bool
	forceQuitForRelaunch, devInspectorOpened, syncingLocale, shutdownDone, prevCrashNotified, alwaysOnTop, fullScreen, prevSettingsWasWS bool
	winOpacity                                                                               float64
	hub                                                                                      *storage.Hub
	storageRestoreMu, preWinMu                                                               sync.Mutex
	telemetry                                                                                *telemetry.Collector
	startedAt, lastScanAt                                                                    time.Time
	lastScanElap, schedActiveInterval, schedIdleInterval, initialScanDelay                   time.Duration
	registry                                                                                 *host.FeatureRegistry
	overlays                                                                                 *host.OverlayStack
	events                                                                                   *uistore.EventBus
	services                                                                                 *host.ServiceStore
	saveCoord                                                                                *host.SaveCoordinator
	cfgSavePart                                                                              *host.SerialSaveParticipant[appcfg.Config]
	cfgSaveFn                                                                                func(string, appcfg.Config) error
	activeModule, lastConsole, prevSettingsMod host.ModuleID
	searchInput                                                                              *ui.TextInputElement
	querySig                                                                                 *ui.Signal[string]
	themeRev                                                                                 *ui.Signal[uint64]
	envMu                                                                                    sync.RWMutex
	envs                                                                                     []envscan.Environment
	refreshRunner                                                                            uistore.LatestRunner
	win                                                                                      *mygo.Window
	testWin                                                                                  focusableWindow
	raiseHook                                                                                func(uintptr, bool); trayCreateHook, trayVerifyHook func(string) bool
	tray                                                                                     *mygo.Tray
	lastButtonsTheme                                                                         mygo.ThemeSource
	hidden, windowVisible, shutdownAtomic, inBgTick                                          atomic.Bool
	awakeTimerUntilUnix, awakeGraceUntilUnix, schedWakeCount                                 atomic.Int64
	stopCh, schedWakeCh                                                                      chan struct{}
	stopOnce                                                                                 sync.Once
	quitRequestFn                                                                            func()
	uiUpdateHook                                                                             func(func()); preWinQueue []func()
	desktopNotifyHook                                                                        func(mygo.NotificationOptions, func())
	theme                                                                                    themeCache
	pendingToasts                                                                            []host.ToastSpec
	clearActiveToasts                                                                        bool
	confirmModal                                                                             confirmModalState
	fileLockModal                                                                            fileLockModalState
	quitModal                                                                                quitModalState
	approvedTerminalCount                                                                    int
	hubUI                                                                                    shellHubState
	devNet                                                                                   devNetworkPanelState
}
var (
	_ host.HostContext        = (*App)(nil)
	_ host.EditorPort         = (*App)(nil)
	_ host.StorageRestorePort = (*App)(nil)
	_ host.WindowControlPort  = (*App)(nil)
)
func pick[T any](cond bool, a, b T) T { if cond { return a }; return b }
func firstNonEmpty(vals ...string) string {
	for _, v := range vals { if s := strings.TrimSpace(v); s != "" { return s } }
	return ""
}

// New constructs and initializes the shell microkernel and registers any provided vertical features.
func New(opts Options, features ...host.Feature) *App {
	a := &App{
		opts: opts, cfg: appcfg.DefaultConfig(), startedAt: time.Now(),
		registry: host.NewFeatureRegistry(), overlays: &host.OverlayStack{},
		events: uistore.NewEventBus(), services: host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(), stopCh: make(chan struct{}), schedWakeCh: make(chan struct{}, 1), hubUI: shellHubState{PaletteCategory: "all"},
		querySig: ui.NewSignal(""), themeRev: ui.NewSignal[uint64](0),
	}
	a.windowVisible.Store(opts.DisableDesktop)
	if opts.Demo {
		a.envs = []envscan.Environment{
			{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11", OSFamily: "windows11", OSVersion: "11 24H2", HomeDir: `C:\Users\demo`, IsPrimary: true, Available: true},
			{ID: "wsl:Ubuntu", Kind: envscan.KindWSL, Label: "WSL · Ubuntu", Distro: "Ubuntu", OSFamily: "ubuntu", OSVersion: "24.04", HomeDir: `\\wsl.localhost\Ubuntu\home\demo`, Available: true},
		}
	} else if layout, cfg, err, lerr := host.ResolveInitialLayoutAndConfig(opts.InitialLayout, opts.InitialConfig, opts.InitialConfigErr, appcfg.LayoutOptions{DataDir: strings.TrimSpace(opts.DataDir), ConfigPath: strings.TrimSpace(opts.ConfigPath), ForcePortable: opts.Portable, DevMode: opts.DevMode, UseRealData: opts.UseRealData}); err != nil {
		a.loadErr = i18n.FormatError(err)
		applog.L("shell").Error("resolve data layout failed", "error", err)
	} else {
		a.layout, a.cfg, a.writable = layout, cfg, lerr == nil
		onClick(lerr != nil, func() { a.loadErr = i18n.FormatError(lerr); applog.L("shell").Warn("load app config failed", "path", layout.ConfigFile, "error", lerr) })
		if hub, herr := storage.OpenHub(layout, storage.HubOptions{AppVersion: updater.BuildVersion, HotCacheMB: a.cfg.Storage.HotCacheMB, MaxBackups: a.cfg.Storage.MaxBackups, EnableZvec: a.cfg.Storage.EnableZvec, BackupBeforeUpgrade: a.cfg.Updater.BackupBeforeUpgrade}); herr == nil {
			a.hub = hub
			onClick(opts.OnHubOpened != nil, func() { opts.OnHubOpened(layout, hub) })
		} else {
			applog.L("shell").Error("open storage hub failed", "root", layout.Root, "error", herr)
		}
	}
	a.cfg.Normalize()
	uikit.BindEditorFontSize(a.cfg.EffectiveEditorFontSize(), func(sz int, reset bool) {
		a.cfg.EditorFontSize = sz
		a.saveAppConfigDebounced(180 * time.Millisecond)
		a.Toast(host.ToastSpec{ID: "editor-font-size", Title: i18n.T(pick(reset, "t_settings_editor_fontsize_reset_title", "t_settings_editor_fontsize_adjusted_title")), Description: i18n.Tf("t_settings_editor_fontsize_current_desc", i18n.Args{"size": sz}), Kind: "info"})
	})
	uikit.BindEditorMinimap(a.cfg.EditorMinimapEnabled(), func(vis bool) { a.cfg.SetEditorMinimapEnabled(vis); a.saveAppConfigDebounced(180 * time.Millisecond) })
	uikit.BindEditorPrefs(a.cfg.Editor)
	i18n.SetActive(i18n.ResolveLocale(opts.LanguageOverride, a.cfg.NormalizedLanguage(), a.preferredLanguages()))
	a.initConfigSaveQueue()
	a.registerShellOverlays()
	uistore.Subscribe(a.events, func(ev host.LocaleChangedEvent) { if !a.syncingLocale { a.applyResolvedLocale(ev.Locale, false); a.syncHostLocale() } })
	uistore.Subscribe(a.events, func(ev host.ConfigChangedEvent) {
		a.theme.theme = nil
		a.hubUI.paletteCache.Invalidate()
		uikit.SetEditorFontSize(a.cfg.EffectiveEditorFontSize())
		uikit.SetEditorMinimapVisible(a.cfg.EditorMinimapEnabled())
		uikit.SetEditorPrefs(a.cfg.Editor)
		a.applyAppearanceToHost(); a.syncWindowMinimumSize(); a.syncDesktopIntegrations()
		a.evaluateSmartAwakeAt(time.Now()); a.WakeScheduler()
		onClick(ev.Reason == "privacy_mask", func() { a.refreshTrayMenu(); uikit.BumpChrome() })
		onClick(ev.Reason == "logging" || ev.Reason == "logging_policy" || ev.Reason == "backup_restore", func() { a.applyLoggingConfig(ev.Reason) })
		if a.telemetry != nil { a.telemetry.SetEnabled(a.cfg.Telemetry.Enabled); if role := a.cfg.NormalizedUserRole(); role != "" { a.telemetry.SetUserRole(role) } }
	})
	uistore.Subscribe(a.events, func(_ host.GatewayStateChangedEvent) { a.refreshTrayMenu(); a.WakeScheduler() })
	uistore.Subscribe(a.events, func(_ host.AppUpdateStateChangedEvent) { uikit.BumpChrome(); a.refreshTrayMenu(); a.WakeScheduler() })
	uistore.Subscribe(a.events, func(ev host.OpenCommandGuideDrawerEvent) { if cg, ok := host.LookupService[host.CommandGuidePort](a.services); ok { cg.OpenDrawer(ev.AgentID) } })
	uistore.Subscribe(a.events, func(ev host.RemoteHostSyncEvent) { a.upsertRemoteEnv(ev.Env) })
	a.telemetry = telemetry.NewCollector(pick(!opts.Demo && a.writable, a.layout.Root, ""), updater.BuildVersion, a.cfg.NormalizedUserRole(), a.cfg.Telemetry.Enabled)
	onClick(opts.Demo, func() { a.telemetry.SeedDemoStats(firstNonEmpty(a.cfg.NormalizedUserRole(), "ai_coder")) })
	host.RegisterService(a.services, a.telemetry); host.RegisterService[host.StorageRestorePort](a.services, a); host.RegisterService[host.WindowControlPort](a.services, a); host.RegisterService[host.CommandPalettePort](a.services, a)
	uistore.Subscribe(a.events, func(ev host.ConfigChangedEvent) {
		if ev.Reason == "privacy_mask" && a.cfg.PrivacyMask {
			a.clearActiveToasts = true
			kept := a.pendingToasts[:0]
			for _, t := range a.pendingToasts { if t.ID == "privacy-mask-toggle" { kept = append(kept, t) } }
			a.pendingToasts = kept
		}
	})
	for _, f := range features { if rerr := a.RegisterFeature(f); rerr != nil { applog.L("shell").Error("register feature failed", "module", string(f.ID()), "error", rerr) } }
	applog.L("shell").Info("shell initialized", "demo", opts.Demo, "dev", opts.DevMode, "mode", string(a.layout.Mode), "features", a.registry.Len())
	saved := host.ModuleID(strings.TrimSpace(a.cfg.ActiveModule))
	_, savedOK := a.registry.Get(saved)
	a.lastConsole, a.activeModule = pick(saved != "" && saved != host.ModuleAssistant && saved != host.ModuleCodeWorkspace && savedOK, saved, a.fallbackConsoleModule()), ""
	if !a.routeModuleName(string(opts.InitialModule)) {
		a.activeModule = pick(saved != "" && savedOK, saved, a.lastConsole)
		onClick(a.activeModule != "", func() { a.registry.DispatchNavigate("", a.activeModule, nil) })
	}
	onClick(strings.TrimSpace(opts.InitialImportURI) != "", func() { a.HandleImportURI(opts.InitialImportURI) })
	return a
}

func (a *App) HostContext() host.HostContext   { return a }
func (a *App) Features() *host.FeatureRegistry { return a.registry }
func (a *App) RegisterFeature(f host.Feature) error {
	if f == nil { return nil }
	a.registry.Replace(f)
	if err := f.Init(a); err != nil { return err }
	if op, ok := f.(host.OverlayProvider); ok { op.RegisterOverlays(a.overlays) }
	if dl, ok := f.(host.DemoLoader); ok && a.opts.Demo { dl.LoadDemoData() }
	if a.activeModule == "" && !f.Meta().Hidden { a.activeModule = f.ID() }
	a.WakeScheduler()
	return nil
}
func (a *App) routeModuleName(raw string) bool {
	switch mod := strings.ToLower(strings.TrimSpace(raw)); mod {
	case "": return false
	case "workspace", string(host.ModuleCodeWorkspace):
		a.SetSidebarMode("workspace")
		a.activeModule = pick(a.activeModule != "", a.activeModule, pick(a.lastConsole != "", a.lastConsole, a.fallbackConsoleModule()))
	case "settings", "about": a.Navigate(host.ModuleSettings, pick(mod == "about", "about", "general"))
	case "heatmap": a.Navigate(host.ModuleHeatmap, nil)
	case string(host.ModuleAssistant):
		if _, ok := a.registry.Get(host.ModuleAssistant); !ok { return false }
		a.Navigate(host.ModuleAssistant, "chat")
	case "sftp":
		_, ok := a.registry.Get(host.ModuleSFTP)
		a.Navigate(pick(ok, host.ModuleSFTP, host.ModuleSSH), pick(ok, any(nil), any("sftp")))
	default:
		if _, ok := a.registry.Get(host.ModuleID(mod)); !ok { return false }
		a.Navigate(host.ModuleID(mod), nil)
	}
	return true
}
func (a *App) fallbackConsoleModule() host.ModuleID {
	if _, ok := a.registry.Get(host.ModuleAgents); ok { return host.ModuleAgents }
	all := a.registry.All()
	for _, f := range all { if !f.Meta().Hidden { return f.ID() } }
	return pick(len(all) > 0, func() host.ModuleID { return all[0].ID() }, func() host.ModuleID { return host.ModuleAgents })()
}
func (a *App) preferredLanguages() []string {
	if a.opts.DisableDesktop || a.opts.Demo { return nil }
	return mygo.App.PreferredLanguages()
}
func (a *App) syncHostLocale() {
	if !a.opts.DisableDesktop && !a.opts.Demo { mygo.App.SetLocale(i18n.HostLocaleTarget(a.opts.LanguageOverride, a.cfg.NormalizedLanguage(), a.preferredLanguages())) }
}
func (a *App) applyResolvedLocale(resolved string, publish bool) {
	a.syncingLocale = true
	defer func() { a.syncingLocale = false }()
	onClick(resolved != "" && resolved != i18n.Active(), func() { i18n.SetActive(resolved) })
	onClick(a.opts.Demo, a.registry.RefreshAllDemoLocalizedData)
	a.theme.theme, a.theme.loc = nil, ""
	a.refreshHostLocaleUI()
	onClick(publish, func() { active := i18n.Active(); uistore.Publish(a.events, host.LocaleChangedEvent{Locale: active, RTL: i18n.IsRTL(active)}) })
}
func (a *App) SetLanguage(lang string) {
	norm := i18n.NormalizeLocale(lang)
	a.opts.LanguageOverride, a.cfg.Language = "", pick(norm != "" && !i18n.IsAutoLocale(lang), norm, "auto")
	a.syncHostLocale()
	a.applyResolvedLocale(i18n.ResolveLocale("", a.cfg.NormalizedLanguage(), a.preferredLanguages()), true)
	a.SaveConfigAsync()
	uikit.BumpUI()
	onClick(a.win != nil, func() { a.win.Update(func() { uikit.BumpUI() }) })
}
func (a *App) HandleHostLocaleChanged(lang string) {
	a.UpdateUI(func() {
		pref := a.preferredLanguages()
		if len(pref) == 0 && strings.TrimSpace(lang) != "" { pref = []string{strings.TrimSpace(lang)} }
		resolved := i18n.ResolveLocale(a.opts.LanguageOverride, a.cfg.NormalizedLanguage(), pref)
		a.applyResolvedLocale(resolved, resolved != i18n.Active())
	})
}
func (a *App) SetSidebarMode(mode string) {
	next := pick(strings.EqualFold(strings.TrimSpace(mode), "workspace"), "workspace", "console")
	if a.cfg.NormalizedSidebarMode() == next { return }
	if next == "workspace" && a.activeModule != "" && a.activeModule != host.ModuleCodeWorkspace { a.fireLifecycle(a.activeModule, false) }
	a.cfg.SidebarMode = next
	a.fireLifecycle(host.ModuleCodeWorkspace, next == "workspace")
	if next == "console" && a.activeModule != "" && a.activeModule != host.ModuleCodeWorkspace { a.fireLifecycle(a.activeModule, true) }
	a.SaveConfigAsync(); a.WakeScheduler(); uikit.BumpUI()
}
func (a *App) fireLifecycle(id host.ModuleID, enter bool) {
	if f, ok := a.registry.Get(id); ok { if lh, ok := f.(host.LifecycleHook); ok { pick(enter, lh.OnEnter, lh.OnLeave)() } }
}
func (a *App) ToggleSidebar() { a.cfg.SidebarCollapsed = !a.cfg.SidebarCollapsed; a.SaveConfigAsync(); uikit.BumpUI() }
func (a *App) toggleSettings() {
	if a.overlays.TopOpenID() == "settings_drawer" && a.overlays.HandleEscape() { return }
	if !a.isWorkspaceMode() && a.activeModule == host.ModuleSettings {
		if a.prevSettingsWasWS {
			a.fireLifecycle(host.ModuleSettings, false)
			if a.prevSettingsMod != "" && a.prevSettingsMod != host.ModuleSettings { a.activeModule = a.prevSettingsMod }
			a.cfg.SidebarMode = "workspace"; a.fireLifecycle(host.ModuleCodeWorkspace, true); a.SaveConfigAsync(); a.WakeScheduler(); uikit.BumpUI(); return
		}
		a.Navigate(pick(a.prevSettingsMod != "" && a.prevSettingsMod != host.ModuleSettings, a.prevSettingsMod, a.fallbackConsoleModule()), nil); return
	}
	a.Navigate(host.ModuleSettings, "general")
}
func (a *App) SetActiveModule(id host.ModuleID) { a.Navigate(id, nil) }
func (a *App) Navigate(id host.ModuleID, payload any) {
	if id == "" { return }
	a.renderCrashMsg, a.renderCrashFile = "", ""
	if id == host.ModuleCodeWorkspace {
		a.SetSidebarMode("workspace")
		if f, ok := a.registry.Get(host.ModuleCodeWorkspace); ok && payload != nil { if rr, ok := f.(host.RouteReceiver); ok { rr.OnNavigate(payload) } }
		uikit.BumpUI(); return
	}
	wasWS, origPrev := a.isWorkspaceMode(), a.activeModule
	if id == host.ModuleSettings && (wasWS || origPrev != host.ModuleSettings) { a.prevSettingsWasWS, a.prevSettingsMod = wasWS, origPrev }
	if wasWS { a.cfg.SidebarMode = "console"; a.fireLifecycle(host.ModuleCodeWorkspace, false) }
	if id == host.ModuleAssistant && origPrev != "" && origPrev != id && origPrev != host.ModuleSettings { a.lastConsole = origPrev }
	a.activeModule = id
	onClick(id != host.ModuleSettings, func() { a.cfg.ActiveModule = string(id) })
	a.registry.DispatchNavigate(pick(wasWS, host.ModuleID(""), origPrev), id, payload)
	onClick(a.telemetry != nil, func() { a.telemetry.EnterModule(string(id)) })
	a.SaveConfigAsync(); a.WakeScheduler(); uikit.BumpUI()
}
func (a *App) HandleImportURI(uri string) { onClick(strings.TrimSpace(uri) != "", func() { a.UpdateUI(func() { a.Navigate(host.ModuleQuickstart, strings.TrimSpace(uri)) }) }) }
func (a *App) HandleSecondInstanceModule(raw string) { onClick(strings.TrimSpace(raw) != "", func() { a.UpdateUI(func() { a.routeModuleName(raw) }) }) }
func (a *App) HandleTerminalCLIArgs(raw string) {
	if cmd := strings.TrimSpace(raw); cmd != "" {
		a.UpdateUI(func() {
			a.ShowAndFocus()
			if td, ok := host.LookupService[host.TerminalCommandDispatchPort](a.services); ok {
				if err := td.DispatchTerminalCommandLine(cmd); err != nil { a.pushToast(i18n.T("t_nav_module_terminal"), err.Error(), "error") }
			}
		})
	}
}
func (a *App) HandleOpenFileArg(spec string) {
	filePath, line, col := host.ParseFileLocationSpec(spec)
	if filePath == "" { return }
	a.UpdateUI(func() {
		a.SetSidebarMode("workspace")
		if cw, ok := host.LookupService[host.CodeWorkspacePort](a.services); ok { cw.JumpToLocation(filePath, line, col) } else { _ = a.OpenFile(host.EditorOpenRequest{Path: filePath, Line: line, Column: col}) }
	})
}
func (a *App) HandleWindowDroppedFiles(paths []string) {
	if len(paths) == 0 || a.overlays.HasBlockingModal() { return }
	a.ShowAndFocus()
	if !a.isWorkspaceMode() && a.ActiveModule() == host.ModuleCompare { if cmp, ok := host.LookupService[host.ComparePort](a.services); ok { cmp.HandleDroppedPaths(paths); return } }
	a.SetSidebarMode("workspace")
	if cw, ok := host.LookupService[host.CodeWorkspacePort](a.services); ok { cw.HandleDroppedPaths(paths) }
}
func (a *App) HandleOpenPathsArg(specs []string) {
	if len(specs) == 0 { return }
	if len(specs) == 1 { if _, line, col := host.ParseFileLocationSpec(specs[0]); line > 0 || col > 0 { a.HandleOpenFileArg(specs[0]); return } }
	a.UpdateUI(func() {
		a.ShowAndFocus()
		a.SetSidebarMode("workspace")
		if cw, ok := host.LookupService[host.CodeWorkspacePort](a.services); ok { cw.HandleDroppedPaths(specs) } else { a.HandleOpenFileArg(specs[0]) }
	})
}
func (a *App) upsertRemoteEnv(env envscan.Environment) {
	if strings.TrimSpace(env.ID) == "" { return }
	a.envMu.Lock(); defer a.envMu.Unlock()
	for i := range a.envs { if a.envs[i].ID == env.ID { a.envs[i] = env; return } }
	a.envs = append(a.envs, env)
}
func (a *App) RefreshAll() {
	initial := a.lastScanAt.IsZero()
	if a.opts.Demo {
		a.lastScanAt, a.lastScanElap = time.Now(), 0
		envs := a.Environments()
		uistore.Publish(a.events, host.RefreshRequestedEvent{At: a.lastScanAt, Environments: envs, Initial: initial})
		uistore.Publish(a.events, host.AgentsRefreshedEvent{At: a.lastScanAt, Count: len(envs)})
		return
	}
	a.scanning, a.scanStage = true, i18n.T("t_nav_scan_stage_envs")
	a.WakeScheduler()
	includeWSL, started := a.cfg.IncludeWSL, time.Now()
	uistore.RunLatest(&a.refreshRunner, context.Background(), a.UpdateUI,
		func(context.Context) []envscan.Environment { return envscan.Discover(includeWSL) },
		func(envs []envscan.Environment) {
			a.envMu.Lock()
			for _, old := range a.envs { if old.Kind == envscan.KindSSH { envs = append(envs, old) } }
			a.envs = envs
			merged := append([]envscan.Environment(nil), envs...)
			a.envMu.Unlock()
			a.scanning, a.scanStage, a.lastScanAt, a.lastScanElap = false, "", time.Now(), time.Since(started)
			uistore.Publish(a.events, host.RefreshRequestedEvent{At: a.lastScanAt, Environments: merged, Initial: initial})
		})
}
func (a *App) CycleAppearance() {
	a.opts.AppearanceOverride = ""
	next := map[appcfg.AppearanceMode][2]string{appcfg.AppearanceSystem: {string(appcfg.AppearanceLight), "t_settings_appearance_switched_light"}, appcfg.AppearanceLight: {string(appcfg.AppearanceDark), "t_settings_appearance_switched_dark"}}[a.cfg.Appearance()]
	if next[0] == "" { next = [2]string{string(appcfg.AppearanceSystem), "t_settings_appearance_switched_system"} }
	a.cfg.Theme, a.theme.theme = next[0], nil
	a.pushToast(i18n.T("t_settings_appearance_switched_title"), i18n.Tf(next[1], i18n.Args{"theme": uikit.ThemePresetName(a.cfg.NormalizedThemePreset())}), "info")
	a.applyAppearanceToHost()
	a.SaveConfigAsync()
	uistore.Publish(a.events, host.ConfigChangedEvent{Reason: "appearance"})
	uikit.BumpUI()
}
func (a *App) Shutdown() error {
	if a.shutdownDone { return nil }
	shutStart := time.Now()
	applog.L("shell").Info("shell shutdown started", "discard", a.quitDiscard)
	onClick(!a.quitApproved, func() { a.captureRememberedWindowBounds(true) })
	if a.quitDiscard {
		a.saveCoord.DiscardAll()
	} else if err := a.saveCoord.FlushAll(); err != nil {
		applog.L("shell").Error("save flush failed on shutdown", "error", err)
		a.quitting, a.quitModal.Open, a.quitModal.Error = false, true, err.Error()
		return err
	}
	a.quitting, a.shutdownDone = true, true
	a.shutdownAtomic.Store(true); a.preWinMu.Lock(); a.preWinQueue = nil; a.preWinMu.Unlock()
	a.finishConfirmation(false); a.releaseAwakeOnQuit(); a.refreshRunner.Cancel()
	a.stopOnce.Do(func() { close(a.stopCh) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutErr := a.registry.ShutdownAll(ctx)
	onClick(!a.quitDiscard, func() { _ = a.saveCoord.FlushAll() })
	onClick(a.telemetry != nil, func() { a.telemetry.Close(); a.telemetry = nil })
	a.stopDevNetworkSubscription(); a.cleanupDesktopIntegrations(); a.events.Clear()
	if a.hub != nil {
		onClick(a.opts.OnHubClosing != nil, func() { a.opts.OnHubClosing(a.layout) })
		hub, closed := a.hub, make(chan error, 1)
		go func() { closed <- hub.Close() }()
		select {
		case cerr := <-closed:
			if cerr != nil { applog.L("shell").Error("storage hub close error", "error", cerr) }
		case <-ctx.Done():
			applog.L("shell").Warn("storage close exceeded shutdown deadline", "error", ctx.Err())
		}
		a.hub = nil
	} else if a.layout.Root != "" { appcfg.RegisterChangeLogBackend(a.layout.Root, nil) }
	applog.L("shell").Info("shell shutdown completed", "elapsed", time.Since(shutStart).String(), "error", shutErr)
	_ = applog.Sync()
	return shutErr
}
func (a *App) applyLoggingConfig(reason string) {
	if reason == "logging" { a.opts.LogLevelOverride = ""; a.cfg.Logging.Configured = true }
	lg := a.cfg.Logging
	applog.Configure(applog.ParseLevel(lg.EffectiveLevel(a.opts.DevMode, a.opts.LogLevelOverride)), lg.MaxSizeMB, lg.MaxFiles, lg.MaxAgeDays, lg.Compress, lg.KeepCrashReports)
}
func (a *App) RestoreBackup(backupDir, backupID string) error {
	a.storageRestoreMu.Lock(); defer a.storageRestoreMu.Unlock()
	err := host.ExecuteBackupRestore(host.BackupRestoreParams{
		Layout: a.layout, CurrentHub: a.hub, CurrentCfg: a.cfg, AppVersion: updater.BuildVersion, BackupDir: backupDir, BackupID: backupID,
		SaveCoord: a.saveCoord, Registry: a.registry, CancelTasks: a.refreshRunner.Cancel, OnHubClosing: a.opts.OnHubClosing, OnHubOpened: a.opts.OnHubOpened,
		SetHub: func(h *storage.Hub) { a.hub = h }, ApplyConfig: func(next appcfg.Config) { a.UpdateUI(func() { a.cfg, a.writable, a.loadErr = next, true, ""; a.cfg.Normalize() }) },
	})
	onClick(err == nil, func() { a.UpdateUI(func() { uistore.Publish(a.events, host.ConfigChangedEvent{Reason: "backup_restore"}); a.RefreshAll() }) })
	return err
}
func AppIconPNG() []byte                                         { return uikit.AppIconPNG() }
func DevAppIconPNG() []byte                                      { return uikit.DevAppIconPNG() }
func PaletteForOptions(pr string, dk bool, br int) uikit.Palette { return uikit.PaletteForOptions(pr, dk, br) }
func (a *App) ActiveModule() host.ModuleID                       { return a.activeModule }
func (a *App) Config() appcfg.Config                             { return a.cfg }
func (a *App) Layout() appcfg.DataLayout                         { return a.layout }
func (a *App) DataDir() string                                   { return a.layout.Root }
func (a *App) SnapDir() string                                   { return a.layout.SnapshotsDir }
func (a *App) ConfigPath() string                                { return a.layout.ConfigFile }
func (a *App) Hub() *storage.Hub                                 { return a.hub }
func (a *App) Writable() bool                                    { return a.writable }
func (a *App) IsDemo() bool                                      { return a.opts.Demo }
func (a *App) IsDev() bool                                       { return a.opts.DevMode }
func (a *App) DisableDesktop() bool                              { return a.opts.DisableDesktop }
func (a *App) EffectiveLocale() string                           { return i18n.Active() }
func (a *App) IsRTL() bool                                       { return i18n.IsRTL(i18n.Active()) }
func (a *App) IsCJK() bool                                       { return i18n.IsCJK(i18n.Active()) }
func (a *App) StartedAt() time.Time                              { return a.startedAt }
func (a *App) Query() string                                     { return a.query }
func (a *App) SetQuery(q string) {
	a.query = q
	if a.querySig != nil && a.querySig.Peek() != q { a.querySig.Set(q) }
	uikit.BumpUI()
}
func (a *App) Window() *mygo.Window                 { return a.win }
func (a *App) Overlays() *host.OverlayStack         { return a.overlays }
func (a *App) Events() *uistore.EventBus            { return a.events }
func (a *App) Services() *host.ServiceStore         { return a.services }
func (a *App) SaveQueues() *host.SaveCoordinator    { return a.saveCoord }
func (a *App) Editor() host.EditorPort              { return a }
func (a *App) CopyToClipboard(text string)          { a.copyTextToClipboard("", text) }
func (a *App) RefreshChangeLogs()                   { uistore.Publish(a.events, host.ChangeLogAppendedEvent{}) }
func (a *App) Notify(s host.NotificationSpec)       { a.notifySpec(s) }
func (a *App) pushToast(title, desc, kind string)   { a.Toast(host.ToastSpec{Title: title, Description: desc, Kind: kind}) }
func (a *App) UpdateConfig(fn func(*appcfg.Config)) { onClick(fn != nil, func() { fn(&a.cfg) }) }
func (a *App) Environments() []envscan.Environment  { a.envMu.RLock(); defer a.envMu.RUnlock(); return append([]envscan.Environment(nil), a.envs...) }
func (a *App) EnvironmentCount() int                { a.envMu.RLock(); n := len(a.envs); a.envMu.RUnlock(); return n }
func (a *App) Terminal() host.TerminalPort {
	return host.TerminalPortFunc(func(req host.TerminalLaunchRequest) error {
		if tc, ok := host.LookupService[host.TerminalControlPort](a.services); ok { return tc.Open(req) }
		if tp, ok := host.LookupService[host.TerminalPort](a.services); ok { return tp.Open(req) }
		return fmt.Errorf("terminal service not registered")
	})
}
func (a *App) resolveEditor() host.EditorPort {
	if ed, ok := host.LookupService[host.EditorPort](a.services); ok { return ed }
	if f, ok := a.registry.Get(host.ModuleAgents); ok { ed, _ := f.(host.EditorPort); return ed }
	return nil
}
func (a *App) OpenFile(req host.EditorOpenRequest) error {
	if req.Path != "" && req.AgentKey == "" && req.RemoteHost == "" && !strings.HasPrefix(req.Path, "ssh://") && !strings.HasPrefix(req.Path, "sftp://") {
		if cw, ok := host.LookupService[host.CodeWorkspacePort](a.services); ok { cw.JumpToLocation(req.Path, req.Line, req.Column); return nil }
	}
	if ed := a.resolveEditor(); ed != nil { return ed.OpenFile(req) }
	a.Navigate(host.ModuleAgents, req)
	return nil
}
func (a *App) OpenAgentConfig(agentKey string, fileIndex int) error {
	if ed := a.resolveEditor(); ed != nil { return ed.OpenAgentConfig(agentKey, fileIndex) }
	a.Navigate(host.ModuleAgents, host.EditorOpenRequest{AgentKey: agentKey, FileIndex: fileIndex})
	return nil
}
func (a *App) SetUIUpdateHook(fn func(func())) { a.uiUpdateHook = fn }
func (a *App) UpdateUI(fn func()) {
	if fn == nil || a.shutdownAtomic.Load() { return }
	safe := func() { if !a.shutdownAtomic.Load() { defer applog.Recover("shell.ui", "update_ui", nil); uikit.RunCoalescedUI(fn) } }
	if a.uiUpdateHook != nil { a.uiUpdateHook(safe); return }
	a.preWinMu.Lock(); w := a.win
	if w == nil && !a.opts.DisableDesktop { a.preWinQueue = append(a.preWinQueue, safe); a.preWinMu.Unlock(); return }
	a.preWinMu.Unlock()
	if w != nil { if !w.IsDestroyed() { w.Update(safe) } } else { safe() }
}
func (a *App) TrackFeature(cat, action, target string, props map[string]any) {
	if a.telemetry == nil { return }
	sp := make(map[string]string, len(props))
	for k, v := range props { sp[k] = fmt.Sprint(v) }
	a.telemetry.Track(telemetry.EventCategory(cat), action, target, sp)
}
func (a *App) RecordChange(rec appcfg.ChangeRecord) {
	if !a.opts.Demo && a.writable { if r, err := appcfg.AppendChangeLog(a.layout.Root, rec); err == nil { rec = r } }
	uistore.Publish(a.events, host.ChangeLogAppendedEvent{Category: rec.Category, RecordID: rec.ID})
}
func (a *App) Toast(spec host.ToastSpec) {
	for i := range a.pendingToasts {
		if spec.ID != "" && a.pendingToasts[i].ID == spec.ID { a.pendingToasts[i] = spec; uikit.BumpUI(); return }
	}
	a.pendingToasts = append(a.pendingToasts, spec)
	uikit.BumpUI()
}
func (a *App) copyTextToClipboard(label, value string) {
	if val := strings.TrimSpace(value); val != "" {
		if !a.opts.DisableDesktop { mygo.Clipboard.WriteText(val) }
		a.pushToast(pick(strings.TrimSpace(label) != "", i18n.Tf("t_common_copied_item", i18n.Args{"item": label}), i18n.T("t_common_copied")), pick(a.cfg.PrivacyMask, i18n.T("t_common_privacy_clipboard_notice"), uikit.TruncateText(val, 68)), "success")
	}
}
