package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo"
)

func (a *App) WindowTitle() string { return i18n.T(pick(a.opts.Demo, "t_nav_window_title_demo", pick(a.opts.DevMode && a.opts.UseRealData, "t_nav_window_title_dev_real", pick(a.opts.DevMode, "t_nav_window_title_dev", "t_nav_window_title_main")))) }
func (a *App) AttachWindow(win *mygo.Window) {
	a.preWinMu.Lock(); a.win = win; queued := a.preWinQueue; a.preWinQueue = nil; a.preWinMu.Unlock()
	for _, fn := range queued { if win != nil && !win.IsDestroyed() { win.Update(fn) } else if win == nil { fn() } }
	a.syncWindowMinimumSize()
	if win != nil { win.OnFileDrop(func(ev *mygo.FileDropEvent) { if ev != nil && len(ev.Paths) > 0 { a.HandleWindowDroppedFiles(ev.Paths) } }) }
	if !a.opts.DisableDesktop && !a.opts.Demo { mygo.App.SetLocale(i18n.HostLocaleTarget(a.opts.LanguageOverride, a.cfg.NormalizedLanguage(), a.preferredLanguages())) }
	a.applyAppearanceToHost(); a.initDevNetworkSubscription()
	if !a.opts.Demo {
		if a.opts.DisableDesktop {
			a.RefreshAll()
			if netPort, ok := host.LookupService[host.NetworkProbePort](a.services); ok && !a.opts.DevMode { netPort.EnsureChecked() }
		}
		go a.backgroundLoop()
	}
}
func (a *App) setVisible(v bool) { prev := a.windowVisible.Swap(v); a.hidden.Store(!v); if v && !prev { a.WakeScheduler() } }
func (a *App) RevealInitialWindow() {
	win := a.focusWindow()
	if win == nil || a.initialBootstrapped { return }
	a.initialBootstrapped = true; onClick(!a.revealed, func() { a.revealed = true; win.Show(); a.setVisible(true) }); updater.ConfirmHealthyStart()
	applog.L("shell").Info("initial window revealed", "elapsed_ms", time.Since(a.startedAt).Milliseconds())
	if a.desktopTrayEnabled() || a.trayCreateHook != nil { a.runOnMainNoRepaint(func() { onClick(!a.quitting, a.syncDesktopIntegrations) }) }
	a.openDevInspectorOnce()
	if delay := pick(a.initialScanDelay > 0, a.initialScanDelay, pick(!a.opts.DisableDesktop, 350*time.Millisecond, 0)); !a.opts.Demo && delay > 0 {
		time.AfterFunc(delay, func() { a.UpdateUI(func() {
			if !a.quitting { onClick(a.lastScanAt.IsZero() && !a.scanning, a.RefreshAll); if netPort, ok := host.LookupService[host.NetworkProbePort](a.services); ok && !a.opts.DevMode { netPort.EnsureChecked() } }
		}) })
	}
	if !a.prevCrashNotified && !a.opts.Demo {
		if prev := applog.PreviousUncleanCrash(); prev != nil { a.prevCrashNotified = true; a.notifySpec(host.NotificationSpec{ID: "prev-crash-" + prev.ID, Category: "system", Level: "warning", Title: i18n.T("t_logs_prev_crash_notice_title"), Body: firstNonEmpty(prev.Summary, prev.FileName), ActionLabel: i18n.T("t_logs_err_boundary_open"), OnClick: func() { a.Navigate(host.ModuleSettings, "logs") }}) }
		if initErr := applog.InitError(); initErr != "" { a.notifySpec(host.NotificationSpec{ID: "log-init-failed", Category: "system", Level: "warning", Title: i18n.T("t_logs_init_failed_title"), Body: initErr, ActionLabel: i18n.T("t_logs_err_boundary_open"), OnClick: func() { a.Navigate(host.ModuleSettings, "logs") }}) }
	}
}
type focusableWindow interface { IsMinimized() bool; Restore(); Show(); SetAlwaysOnTop(bool); Focus(); NativeHandle() uintptr }
func (a *App) focusWindow() focusableWindow { if a.win != nil && !a.opts.DisableDesktop { return a.win }; return a.testWin }
func (a *App) ShowAndFocus() {
	if win, pinned := a.focusWindow(), a.IsAlwaysOnTop(); win != nil {
		a.revealed = true; onClick(win.IsMinimized(), win.Restore); win.Show(); win.SetAlwaysOnTop(true); onClick(!pinned, func() { win.SetAlwaysOnTop(false) }); win.Focus(); pick(a.raiseHook != nil, a.raiseHook, uikit.RaiseAndFocusWindow)(win.NativeHandle(), pinned); a.setVisible(true)
	}
}
func (a *App) ToggleWindowVisible() {
	if a.win != nil && a.win.IsVisible() && !a.win.IsMinimized() { a.win.Hide(); a.setVisible(false); return }
	a.ShowAndFocus()
}
func (a *App) trayID() string { return pick(a.opts.DevMode && a.opts.UseRealData, "agent-deck-dev-real", pick(a.opts.DevMode, "agent-deck-dev", "agent-deck-main")) }
func (a *App) verifyTray(id string) bool { if a.trayVerifyHook != nil { return a.trayVerifyHook(id) }; return uikit.VerifyCurrentProcessTrayIcon(id) }
func (a *App) isTrayOperational() bool { return (a.tray != nil || a.testTray) && (a.tray == nil && a.trayVerifyHook == nil || a.verifyTray(a.trayID())) }
func (a *App) desktopTrayEnabled() bool { return !a.opts.DisableDesktop && !a.opts.DisableTrayAndHotKey }
func (a *App) RequestQuitForRelaunch()  { a.forceQuitForRelaunch = true; a.quitApp() }
func (a *App) CanKeepAliveInTray() bool { return !a.forceQuitForRelaunch && !a.opts.DisableTrayAndHotKey && (!a.opts.DisableDesktop || a.testTray) && a.cfg.EnableTray && a.cfg.CloseToTray && a.isTrayOperational() }
func (a *App) quitApp() {
	if a.quitRequestFn != nil { a.quitRequestFn() } else if !a.opts.DisableDesktop { mygo.App.Quit() }
}

func (a *App) HandleWindowClose(e *mygo.CloseEvent) {
	if a.quitting || a.quitApproved { return }
	e.PreventDefault()
	if a.quitModal.Open { if !a.quitModal.Busy { a.cancelPendingQuit() }; return }
	if !a.forceQuitForRelaunch && a.desktopTrayEnabled() && a.cfg.EnableTray && a.cfg.CloseToTray && a.win != nil { a.captureRememberedWindowBounds(true); if a.isTrayOperational() { a.win.Hide() } else { a.win.Minimize() }; a.setVisible(false); return }
	a.requestSavedQuit(false)
}
func (a *App) HandleBeforeQuit(e *mygo.QuitEvent) {
	if a.quitApproved { a.quitting = true; return }
	if e != nil && e.SessionEnding {
		a.captureRememberedWindowBounds(true)
		_ = a.registry.CollectQuitBlockers(true)
		if err := a.saveCoord.FlushAll(); err != nil { applog.L("shell").Error("save flush failed during system shutdown", "error", err); a.quitDiscard = true }
		a.quitApproved, a.quitting = true, true
		return
	}
	onClick(e != nil, func() { e.PreventDefault() })
	a.requestSavedQuit(false)
}
func (a *App) cancelPendingQuit() {
	a.quitModal, a.approvedTerminalCount, a.quitBlockersBypass, a.forceQuitForRelaunch = quitModalState{}, 0, false, false
	updater.ClearScheduledRelaunch(); updater.CancelElevatedHandoff()
	uikit.BumpUI()
}
func (a *App) MarkQuitting(q bool) {
	a.quitting = q
	// 首次 Quit 被 HandleBeforeQuit PreventDefault 暂停进入异步保存/阻塞确认（quitModal.Open==true）时，
	// 绝不能清除已登记的更新重启任务；仅在既无确认窗也未批准退出的真正取消场景下清除。
	if !q && !a.quitModal.Open && !a.quitApproved { a.forceQuitForRelaunch = false; updater.ClearScheduledRelaunch(); updater.CancelElevatedHandoff() }
	if !q && a.quitApproved {
		a.approvedTerminalCount = 0
		discarded := a.quitDiscard
		a.quitApproved, a.quitDiscard, a.quitBlockersBypass = false, false, false
		a.saveCoord.ReopenAll()
		onClick(discarded, a.SaveConfigAsync)
	}
}

func (a *App) approveQuitIfHandoffAlive() bool {
	if updater.HasPendingElevatedHandoff() && !updater.IsElevatedHandoffAlive() {
		a.cancelPendingQuit()
		a.showQuitPrompt(quitModalState{Error: i18n.T("t_settings_updater_launch_failed")})
		return false
	}
	return true
}
func (a *App) showQuitPrompt(prompt quitModalState) {
	a.ShowAndFocus()
	prompt.Open = true
	a.quitModal = prompt
	uikit.BumpUI()
}
func (a *App) confirmTerminalQuit() {
	if !a.quitModal.Open || a.quitModal.Terminals == 0 || a.quitModal.Busy { return }
	a.approvedTerminalCount = a.quitModal.Terminals
	retry := a.quitModal.Retry
	a.quitModal = quitModalState{}
	a.requestSavedQuit(retry)
}
func (a *App) promptRunningTerminals(retry bool) bool {
	if a.opts.Demo { return false }
	if n := a.registry.RunningTerminalCount(); n > a.approvedTerminalCount {
		a.showQuitPrompt(quitModalState{Terminals: n, Retry: retry})
		return true
	}
	return false
}
func (a *App) requestSavedQuit(retry bool) {
	if a.quitModal.Busy || a.quitApproved { return }
	if !a.approveQuitIfHandoffAlive() { return }
	if a.quitModal.Open && !retry && !a.quitBlockersBypass { a.ShowAndFocus(); uikit.BumpUI(); return }
	if a.promptRunningTerminals(retry) { return }
	if blockers := a.registry.CollectQuitBlockers(false); len(blockers) > 0 && (!a.quitBlockersBypass || host.HasWaitOnlyBlocker(blockers)) {
		a.showQuitPrompt(quitModalState{Blockers: blockers}); return
	}
	a.quitModal = quitModalState{Open: true, Busy: true}
	uikit.BumpUI()
	a.captureRememberedWindowBounds(true)
	go func() {
		err := pick(retry, a.saveCoord.RetryAll, a.saveCoord.FlushAll)()
		a.UpdateUI(func() {
			a.quitModal.Busy = false
			if err != nil { a.showQuitPrompt(quitModalState{Error: err.Error()}); return }
			if !a.approveQuitIfHandoffAlive() { a.saveCoord.ReopenAll(); return }
			if a.promptRunningTerminals(false) { a.saveCoord.ReopenAll(); return }
			a.quitApproved, a.quitModal = true, quitModalState{}; a.quitApp()
		})
	}()
}
func (a *App) discardAndQuit() {
	if a.quitModal.Busy { return }
	if !a.approveQuitIfHandoffAlive() { return }
	if a.promptRunningTerminals(false) { return }
	if blockers := a.registry.CollectQuitBlockers(false); host.HasWaitOnlyBlocker(blockers) { a.showQuitPrompt(quitModalState{Blockers: blockers}); return }
	blockers := a.quitModal.Blockers
	a.quitModal.Busy, a.quitBlockersBypass = true, true
	for _, b := range blockers { onClick(b.Discard != nil, b.Discard) }
	go func() { a.saveCoord.DiscardAll(); a.UpdateUI(a.finishDiscardQuit) }()
}
func (a *App) finishDiscardQuit() {
	a.quitModal.Busy = false
	if !a.approveQuitIfHandoffAlive() { a.saveCoord.ReopenAll(); a.SaveConfigAsync(); return }
	a.quitDiscard, a.quitApproved, a.quitModal = true, true, quitModalState{}
	a.quitApp()
}
func (a *App) exportUnsavedSettings() {
	if a.quitModal.Busy { return }
	a.quitModal.Busy = true
	snap, blockers := a.cfg.Clone(), append([]host.QuitBlocker(nil), a.quitModal.Blockers...)
	opts := mygo.SaveDialogOptions{Parent: a.win, Title: i18n.T("t_config_exit_export"), DefaultPath: filepath.Join(filepath.Dir(a.layout.ConfigFile), "settings-export.toml"), Filters: []mygo.FileFilter{{Name: "TOML", Extensions: []string{"toml"}}}, CreateDirectories: true}
	go func() {
		path, err := mygo.Dialog.Save(opts)
		if err == nil && path != "" {
			err = pick(strings.EqualFold(filepath.Clean(path), filepath.Clean(a.layout.ConfigFile)), func() error { return fmt.Errorf("%s", i18n.T("t_config_exit_export_other_path")) }, func() error { return appcfg.SaveAtomic(path, snap) })()
			for _, b := range blockers { if err == nil && b.Export != nil { err = b.Export() } }
		}
		a.UpdateUI(func() {
			a.quitModal.Busy = false
			if err != nil { a.quitModal.Error = err.Error() } else if path != "" { a.pushToast(i18n.T("t_config_exit_exported"), pick(a.cfg.PrivacyMask, privacy.MaskPath(path), path), "success") }
		})
	}()
}

func (a *App) captureRememberedWindowBounds(persist bool) {
	if !a.cfg.RememberWindowBounds || a.win == nil || a.opts.Demo || a.opts.DisableDesktop { return }
	if b, maximized, ok := readWindowRestoreBounds(a.win); ok {
		a.cfg.LastWindowWidth, a.cfg.LastWindowHeight, a.cfg.LastWindowX, a.cfg.LastWindowY, a.cfg.LastWindowMaximized, a.cfg.HasLastWindowPos = b.Width, b.Height, b.X, b.Y, maximized, true
		onClick(persist, a.SaveConfigAsync)
	}
}
func (a *App) syncWindowMinimumSize() {
	if a.win == nil || a.opts.DisableDesktop { return }
	minW, minH := appcfg.EffectiveMinWindowSize(a.cfg.EffectiveUIScale())
	wb := a.win.Bounds()
	minW, minH = ClampMinWindowSizeForBounds(minW, minH, wb, wb.Width > 0 && wb.Height > 0, mygo.Screen.Displays())
	a.win.SetMinimumSize(minW, minH)
	if !a.win.IsMaximized() && !a.win.IsMinimized() {
		if curW, curH := a.win.Size(); (curW > 0 && curW < minW) || (curH > 0 && curH < minH) { a.win.SetSize(max(curW, minW), max(curH, minH)) }
	}
}
func (a *App) applyWindowButtonsTheme(src mygo.ThemeSource) {
	if a.win != nil && !a.opts.DisableDesktop && a.lastButtonsTheme != src { a.win.SetWindowButtonsTheme(src); a.lastButtonsTheme = src }
}
func (a *App) applyAppearanceToHost() {
	if !a.opts.DisableDesktop {
		src := map[appcfg.AppearanceMode]mygo.ThemeSource{appcfg.AppearanceLight: mygo.ThemeLight, appcfg.AppearanceDark: mygo.ThemeDark}[a.effectiveAppearanceMode()]
		mygo.Theme.SetSource(src)
		a.applyWindowButtonsTheme(src)
	}
}
func (a *App) trayTip() string { return i18n.T(pick(a.opts.DevMode && a.opts.UseRealData, "t_nav_tray_tooltip_dev_real", pick(a.opts.DevMode, "t_nav_tray_tooltip_dev", "t_nav_tray_tooltip_main"))) }
func (a *App) refreshHostLocaleUI() {
	if a.opts.DisableDesktop { return }
	onClick(a.win != nil, func() { a.win.SetTitle(a.WindowTitle()) })
	if a.tray != nil && !a.opts.DisableTrayAndHotKey { a.tray.SetToolTip(a.trayTip()); a.refreshTrayMenu() }
}
func (a *App) clearDesktopHooks(clearHotKey bool) {
	onClick(clearHotKey && a.registeredHotKey != "", func() { mygo.GlobalShortcut.Unregister(a.registeredHotKey); a.registeredHotKey = "" })
	onClick(clearHotKey && a.registeredQuakeKey != "", func() { mygo.GlobalShortcut.Unregister(a.registeredQuakeKey); a.registeredQuakeKey = "" })
	onClick(a.tray != nil, func() { a.tray.Destroy(); a.tray = nil }); a.testTray = false; uikit.ClearCurrentTrayHandle(a.layout.Root)
}
func (a *App) syncDesktopIntegrations() {
	if !a.desktopTrayEnabled() && a.trayCreateHook == nil { return }
	if !a.cfg.EnableTray {
		a.clearDesktopHooks(false)
	} else {
		if trayID := a.trayID(); a.tray == nil && !a.testTray {
			if a.trayCreateHook != nil {
				a.testTray = a.trayCreateHook(trayID) && (a.trayVerifyHook == nil || a.trayVerifyHook(trayID))
			} else if uikit.ReapStaleTrayIcons(a.layout.Root); true {
				if tr, err := mygo.NewTray(mygo.TrayOptions{ID: trayID, Icon: pick(a.opts.DevMode, uikit.DevTrayIconPNG(), uikit.TrayIconPNG()), ToolTip: a.trayTip()}); err == nil {
					tr.OnClick(func() { mygo.RunOnMain(a.ShowAndFocus) }); uikit.RecordCurrentTrayHandle(a.layout.Root, trayID); _ = tr.Bounds()
					a.tray = tr; onClick(!a.verifyTray(trayID), func() { applog.L("shell").Warn("waiting for the system notification area", "tray_id", trayID) })
				}
			}
		}
		a.refreshTrayMenu()
	}
	if !a.desktopTrayEnabled() { return }
	if acc := strings.TrimSpace(a.cfg.GlobalShortcut); !a.opts.DevMode && a.registeredHotKey != acc {
		onClick(a.registeredHotKey != "", func() { mygo.GlobalShortcut.Unregister(a.registeredHotKey); a.registeredHotKey = "" })
		if acc != "" && mygo.GlobalShortcut.Register(acc, a.ToggleWindowVisible) == nil { a.registeredHotKey = acc }
		a.refreshTrayMenu()
	}
	if qAcc := strings.TrimSpace(a.cfg.Terminal.QuakeShortcut); !a.opts.DevMode && a.registeredQuakeKey != qAcc {
		onClick(a.registeredQuakeKey != "", func() { mygo.GlobalShortcut.Unregister(a.registeredQuakeKey); a.registeredQuakeKey = "" })
		if qAcc != "" && mygo.GlobalShortcut.Register(qAcc, func() {
			a.UpdateUI(func() {
				if td, ok := host.LookupService[host.TerminalCommandDispatchPort](a.services); ok { td.ToggleQuakeTerminal() }
			})
		}) == nil { a.registeredQuakeKey = qAcc }
	}
}
func (a *App) cleanupDesktopIntegrations() { onClick(a.desktopTrayEnabled(), func() { a.clearDesktopHooks(true) }) }
func (a *App) buildTrayMenuItems() []*mygo.MenuItem {
	gwLabel := i18n.T("t_nav_tray_gateway_start")
	if gw, ok := host.LookupService[host.GatewayRuntimePort](a.services); ok && gw.Running() {
		addr := firstNonEmpty(gw.Addr(), a.cfg.EffectiveGatewayAddr()); gwLabel = i18n.Tf("t_nav_tray_gateway_stop", i18n.Args{"addr": pick(a.cfg.PrivacyMask, privacy.MaskEndpoint(addr), addr)})
	}
	item := func(lbl, acc string, fn func()) *mygo.MenuItem { return &mygo.MenuItem{Label: lbl, Accelerator: acc, Click: func(*mygo.MenuItem, *mygo.Window) { fn() }} }
	updLabel, updReady := i18n.T("t_settings_updater_tray_check"), false
	if upd, ok := host.LookupService[host.AppUpdaterPort](a.services); ok {
		if snap := upd.Snapshot(); snap.Phase == host.AppUpdateReady && snap.LatestVersion != "" { updLabel, updReady = i18n.Tf("t_settings_updater_tray_restart", i18n.Args{"version": snap.LatestVersion}), true }
	}
	return []*mygo.MenuItem{
		item(i18n.T("t_nav_tray_open"), a.registeredHotKey, a.ShowAndFocus),
		{Label: i18n.T("t_term_act_always_on_top"), Type: mygo.MenuItemCheckbox, Checked: a.IsAlwaysOnTop(), Click: func(*mygo.MenuItem, *mygo.Window) { a.SetAlwaysOnTop(!a.IsAlwaysOnTop()) }},
		mygo.Separator(), item(gwLabel, "", a.toggleGatewayFromTray), item(i18n.T("t_nav_tray_refresh_all"), "", func() { a.ShowAndFocus(); a.RefreshAll() }),
		item(i18n.T("t_nav_tray_cycle_appearance"), "", func() { a.UpdateUI(a.CycleAppearance) }), item(updLabel, "", func() { a.openUpdaterFromTray(updReady) }), mygo.Separator(), item(i18n.T("t_nav_tray_quit"), "", mygo.App.Quit),
	}
}
func (a *App) refreshTrayMenu() { onClick(a.tray != nil && a.desktopTrayEnabled(), func() { a.tray.SetMenu(mygo.NewMenu(a.buildTrayMenuItems())) }) }
func (a *App) toggleGatewayFromTray() {
	a.UpdateUI(func() { if g, ok := host.LookupService[host.GatewayRuntimePort](a.services); ok { _ = pick(g.Running(), g.Stop, g.Start)(); a.refreshTrayMenu() } })
}
func (a *App) openUpdaterFromTray(ready bool) {
	a.ShowAndFocus()
	a.UpdateUI(func() { if upd, ok := host.LookupService[host.AppUpdaterPort](a.services); ok { upd.OpenUpdateModal(); onClick(!ready, func() { upd.CheckNow(true) }) } })
}
func (a *App) WakeScheduler() { if a != nil && a.schedWakeCh != nil { select { case a.schedWakeCh <- struct{}{}: default: } } }
func schedInterval(custom, def time.Duration) time.Duration { return pick(custom > 0, custom, def) }
func (a *App) schedulerNeedsFastTick(now time.Time, nextTick int) bool {
	return a.awakeTimerUntilUnix.Load() > 0 || a.awakeGraceUntilUnix.Load() > now.Unix() || a.registry.NeedsUITick(now, uint64(max(1, nextTick)), false) || a.registry.NeedsUITick(now.Add(10*time.Second), 60, false)
}
func (a *App) nextBackgroundDelay(now time.Time, nextTick int) time.Duration {
	return pick(a.schedulerNeedsFastTick(now, nextTick), schedInterval(a.schedActiveInterval, time.Second), schedInterval(a.schedIdleInterval, time.Minute))
}
func (a *App) runOnMainNoRepaint(fn func()) {
	safe := func() { defer applog.Recover("shell.ui", "bg_tick", nil); fn() }
	if !a.opts.DisableDesktop && a.win != nil && !a.win.IsDestroyed() { mygo.RunOnMain(safe) } else { safe() }
}
func (a *App) runBgMain(fn func()) { if !a.quitting { a.inBgTick.Store(true); defer a.inBgTick.Store(false); fn() } }
func (a *App) runTickOnMain(now time.Time, tick int, unchecked bool) { a.runBgMain(func() { a.registry.DispatchTickIfNeeded(now, tick, unchecked); a.evaluateSmartAwakeAt(now) }) }
func (a *App) runAwakeCheckOnMain(now time.Time) { a.runBgMain(func() { if a.evaluateSmartAwakeAt(now) && a.win != nil && !a.win.IsDestroyed() { a.win.Invalidate() } }) }
func (a *App) handleBackgroundTick(now time.Time, tick int) bool {
	mode, unchecked := a.registry.PlanBackgroundTick(now, tick, a.windowVisible.Load(), a.awakeTimerUntilUnix.Load() > 0)
	switch mode {
	case host.TickSilent: a.runOnMainNoRepaint(func() { a.runTickOnMain(now, tick, unchecked) })
	case host.TickUI: a.UpdateUI(func() { a.runTickOnMain(now, tick, unchecked) })
	case host.TickAwakeOnly: a.runOnMainNoRepaint(func() { a.runAwakeCheckOnMain(now) })
	default: return false
	}
	return true
}
func (a *App) advanceSchedulerTick(n int, delay time.Duration) int {
	step := max(1, int(delay/time.Second))
	return pick(delay >= schedInterval(a.schedIdleInterval, time.Minute), ((n+step+9)/10)*10, n+step)
}
func (a *App) backgroundLoop() {
	defer applog.Recover("shell", "background_loop", nil)
	var lastTick time.Time
	n, delay := 0, a.nextBackgroundDelay(time.Now(), 1)
	timer := time.NewTimer(delay); defer timer.Stop()
	for {
		var now time.Time
		woke := false
		select {
		case <-a.stopCh: return
		case <-a.schedWakeCh:
			if !timer.Stop() { select { case <-timer.C: default: } }
			now, woke = time.Now(), true
		case now = <-timer.C:
			a.schedWakeCount.Add(1); n = a.advanceSchedulerTick(n, delay)
		}
		if a.shutdownAtomic.Load() { return }
		active := schedInterval(a.schedActiveInterval, time.Second)
		if woke && !lastTick.IsZero() && now.Sub(lastTick) < active {
			if delay = a.nextBackgroundDelay(now, n+1); delay <= active { delay = max(time.Millisecond, active-now.Sub(lastTick)) }
		} else {
			if woke { n++ }
			if a.handleBackgroundTick(now, n) { lastTick = now }
			delay = a.nextBackgroundDelay(now, n+1)
		}
		timer.Reset(delay)
	}
}
func (a *App) isMainWindowInteractable() bool { return !a.hidden.Load() && (a.opts.DisableDesktop || a.win == nil || (!a.win.IsMinimized() && a.win.IsVisible() && a.win.IsFocused())) }
func (a *App) SetTaskbarProgress(state, percent int) {
	if a.win == nil || a.opts.DisableDesktop { return }
	st := map[int]mygo.ProgressState{host.TaskbarProgressNormal: mygo.ProgressNormal, host.TaskbarProgressError: mygo.ProgressError, host.TaskbarProgressIndeterminate: mygo.ProgressIndeterminate, host.TaskbarProgressPaused: mygo.ProgressPaused}[state]
	val := pick(st == mygo.ProgressNone, 0.0, float64(min(max(percent, 0), 100))/100.0)
	a.win.SetProgressBar(mygo.ProgressBar{State: st, Value: val})
}
func (a *App) SetAlwaysOnTop(on bool) { a.alwaysOnTop = on; a.refreshTrayMenu(); if w := a.focusWindow(); w != nil { if on { a.ShowAndFocus() } else { w.SetAlwaysOnTop(false) } } }
func (a *App) IsAlwaysOnTop() bool    { return a.alwaysOnTop }
func (a *App) ToggleFullScreen() { a.fullScreen = !a.fullScreen; onClick(a.win != nil && !a.opts.DisableDesktop, func() { a.win.ToggleFullScreen() }) }
func (a *App) IsFullScreen() bool { if a.win != nil && !a.opts.DisableDesktop { return a.win.IsFullScreen() }; return a.fullScreen }
func (a *App) SetWindowOpacity(opacity float64) {
	if !(opacity >= 0.3) { opacity = 0.3 } else if opacity > 1.0 { opacity = 1.0 }
	a.winOpacity = opacity
	onClick(a.win != nil && !a.opts.DisableDesktop, func() { a.win.SetOpacity(opacity) })
}
func (a *App) WindowOpacity() float64 { if a.win != nil && !a.opts.DisableDesktop { return a.win.Opacity() }; return pick(a.winOpacity > 0, a.winOpacity, 1.0) }
func (a *App) NativeWindowHandle() uintptr { if a.win != nil && !a.opts.DisableDesktop { return a.win.NativeHandle() }; return 0 }
func (a *App) UpdateJumpList(tasks []host.JumpListTaskItem) error {
	if a.opts.DisableDesktop || a.opts.Demo { return nil }
	list := make([]mygo.JumpListTask, 0, len(tasks))
	for _, t := range tasks {
		if title := strings.TrimSpace(t.Title); title != "" { list = append(list, mygo.JumpListTask{Title: title, Description: strings.TrimSpace(t.Description), Args: splitJumpArgs(strings.TrimSpace(t.Args))}) }
	}
	if !mygo.App.IsReady() { mygo.App.WhenReady(func() { _ = mygo.App.JumpList.SetTasks(list) }); return nil }
	return mygo.App.JumpList.SetTasks(list)
}
func splitJumpArgs(s string) []string { return host.SplitJumpArgs(s) }
