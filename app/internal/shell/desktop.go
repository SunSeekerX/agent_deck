package shell

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
)

func (a *App) WindowTitle() string {
	return i18n.T(pick(a.opts.Demo, "t_nav_window_title_demo", pick(a.opts.DevMode && a.opts.UseRealData, "t_nav_window_title_dev_real", pick(a.opts.DevMode, "t_nav_window_title_dev", "t_nav_window_title_main"))))
}
func (a *App) AttachWindow(win *mygo.Window) {
	a.win = win
	a.syncWindowMinimumSize()
	if !a.opts.DisableDesktop && !a.opts.Demo {
		mygo.App.SetLocale(i18n.HostLocaleTarget(a.opts.LanguageOverride, a.cfg.NormalizedLanguage(), a.preferredLanguages()))
	}
	a.applyAppearanceToHost()
	a.initDevNetworkSubscription()
	if !a.opts.Demo {
		a.RefreshAll()
		if netPort, ok := host.LookupService[host.NetworkProbePort](a.services); ok && !a.opts.DevMode {
			netPort.EnsureChecked()
		}
		go a.backgroundLoop()
	}
}
func (a *App) RevealInitialWindow() {
	if a.win == nil || a.revealed {
		return
	}
	a.revealed = true
	a.win.Show()
	a.hidden.Store(false)
	if a.desktopTrayEnabled() {
		mygo.RunOnMain(func() {
			if !a.quitting {
				a.syncDesktopIntegrations()
			}
		})
	}
	a.openDevInspectorOnce()
	if !a.prevCrashNotified && !a.opts.Demo {
		if prev := applog.PreviousUncleanCrash(); prev != nil { a.prevCrashNotified = true; a.notifySpec(host.NotificationSpec{ID: "prev-crash-" + prev.ID, Category: "system", Level: "warning", Title: i18n.T("t_logs_prev_crash_notice_title"), Body: firstNonEmpty(prev.Summary, prev.FileName), ActionLabel: i18n.T("t_logs_err_boundary_open"), OnClick: func() { a.Navigate(host.ModuleSettings, "logs") }}) }
		if initErr := applog.InitError(); initErr != "" { a.notifySpec(host.NotificationSpec{ID: "log-init-failed", Category: "system", Level: "warning", Title: i18n.T("t_logs_init_failed_title"), Body: initErr, ActionLabel: i18n.T("t_logs_err_boundary_open"), OnClick: func() { a.Navigate(host.ModuleSettings, "logs") }}) }
	}
}
func (a *App) ShowAndFocus() {
	if a.win == nil {
		return
	}
	a.revealed = true
	onClick(a.win.IsMinimized(), a.win.Restore)
	a.win.Show()
	a.win.Focus()
	a.hidden.Store(false)
}
func (a *App) ToggleWindowVisible() {
	if a.win != nil && a.win.IsVisible() && !a.win.IsMinimized() {
		a.win.Hide()
		a.hidden.Store(true)
		return
	}
	a.ShowAndFocus()
}
func (a *App) desktopTrayEnabled() bool {
	return !a.opts.DisableDesktop && !a.opts.DisableTrayAndHotKey
}
func (a *App) RequestQuitForRelaunch() { a.forceQuitForRelaunch = true; a.quitApp() }
func (a *App) CanKeepAliveInTray() bool {
	return !a.forceQuitForRelaunch && a.desktopTrayEnabled() && a.cfg.CloseToTray && a.tray != nil
}
func (a *App) quitApp() {
	if a.quitRequestFn != nil {
		a.quitRequestFn()
	} else if !a.opts.DisableDesktop {
		mygo.App.Quit()
	}
}

func (a *App) HandleWindowClose(e *mygo.CloseEvent) {
	if a.quitting || a.quitApproved {
		return
	}
	e.PreventDefault()
	if a.CanKeepAliveInTray() {
		a.captureRememberedWindowBounds(true)
		a.win.Hide()
		a.hidden.Store(true)
		return
	}
	a.requestSavedQuit(false)
}
func (a *App) HandleBeforeQuit(e *mygo.QuitEvent) {
	if a.quitApproved {
		a.quitting = true
		return
	}
	if e != nil && e.SessionEnding {
		a.captureRememberedWindowBounds(true)
		_ = a.registry.CollectQuitBlockers(true)
		if err := a.saveCoord.FlushAll(); err != nil {
			applog.L("shell").Error("save flush failed during system shutdown", "error", err)
			a.quitDiscard = true
		}
		a.quitApproved, a.quitting = true, true
		return
	}
	onClick(e != nil, func() { e.PreventDefault() })
	a.requestSavedQuit(false)
}
func (a *App) MarkQuitting(q bool) {
	a.quitting = q
	if !q && a.quitApproved {
		discarded := a.quitDiscard
		a.quitApproved, a.quitDiscard, a.quitBlockersBypass = false, false, false
		a.saveCoord.ReopenAll()
		onClick(discarded, a.SaveConfigAsync)
	}
}

func (a *App) requestSavedQuit(retry bool) {
	if a.quitModal.Busy || a.quitApproved {
		return
	}
	if !a.quitBlockersBypass {
		if blockers := a.registry.CollectQuitBlockers(false); len(blockers) > 0 {
			a.quitModal = quitModalState{Open: true, Blockers: blockers}
			a.ShowAndFocus()
			return
		}
	}
	a.quitModal = quitModalState{Open: true, Busy: true}
	a.captureRememberedWindowBounds(true)
	go func() {
		err := pick(retry, a.saveCoord.RetryAll, a.saveCoord.FlushAll)()
		a.UpdateUI(func() {
			a.quitModal.Busy = false
			if err != nil {
				a.quitModal.Open, a.quitModal.Error = true, err.Error()
				a.ShowAndFocus()
				return
			}
			a.quitApproved, a.quitModal = true, quitModalState{}
			a.quitApp()
		})
	}()
}
func (a *App) discardAndQuit() {
	if a.quitModal.Busy {
		return
	}
	blockers := a.quitModal.Blockers
	a.quitModal.Busy, a.quitBlockersBypass = true, true
	for _, b := range blockers {
		onClick(b.Discard != nil, b.Discard)
	}
	go func() {
		a.saveCoord.DiscardAll()
		a.UpdateUI(func() { a.quitDiscard, a.quitApproved, a.quitModal = true, true, quitModalState{}; a.quitApp() })
	}()
}
func (a *App) exportUnsavedSettings() {
	if a.quitModal.Busy {
		return
	}
	a.quitModal.Busy = true
	snap, blockers := a.cfg.Clone(), append([]host.QuitBlocker(nil), a.quitModal.Blockers...)
	opts := mygo.SaveDialogOptions{Parent: a.win, Title: i18n.T("t_config_exit_export"), DefaultPath: filepath.Join(filepath.Dir(a.layout.ConfigFile), "settings-export.toml"), Filters: []mygo.FileFilter{{Name: "TOML", Extensions: []string{"toml"}}}, CreateDirectories: true}
	go func() {
		path, err := mygo.Dialog.Save(opts)
		if err == nil && path != "" {
			err = pick(strings.EqualFold(filepath.Clean(path), filepath.Clean(a.layout.ConfigFile)), func() error { return fmt.Errorf("%s", i18n.T("t_config_exit_export_other_path")) }, func() error { return appcfg.SaveAtomic(path, snap) })()
			for _, b := range blockers {
				if err == nil && b.Export != nil {
					err = b.Export()
				}
			}
		}
		a.UpdateUI(func() {
			a.quitModal.Busy = false
			if err != nil {
				a.quitModal.Error = err.Error()
			} else if path != "" {
				a.pushToast(i18n.T("t_config_exit_exported"), path, "success")
			}
		})
	}()
}

func (a *App) captureRememberedWindowBounds(persist bool) {
	if !a.cfg.RememberWindowBounds || a.win == nil || a.opts.Demo || a.opts.DisableDesktop {
		return
	}
	if b, maximized, ok := readWindowRestoreBounds(a.win); ok {
		a.cfg.LastWindowWidth, a.cfg.LastWindowHeight, a.cfg.LastWindowX, a.cfg.LastWindowY, a.cfg.LastWindowMaximized, a.cfg.HasLastWindowPos = b.Width, b.Height, b.X, b.Y, maximized, true
		onClick(persist, a.SaveConfigAsync)
	}
}
func (a *App) syncWindowMinimumSize() {
	if a.win == nil || a.opts.DisableDesktop {
		return
	}
	minW, minH := appcfg.EffectiveMinWindowSize(a.cfg.EffectiveUIScale())
	wb := a.win.Bounds()
	minW, minH = ClampMinWindowSizeForBounds(minW, minH, wb, wb.Width > 0 && wb.Height > 0, mygo.Screen.Displays())
	a.win.SetMinimumSize(minW, minH)
	if !a.win.IsMaximized() && !a.win.IsMinimized() {
		if curW, curH := a.win.Size(); (curW > 0 && curW < minW) || (curH > 0 && curH < minH) {
			a.win.SetSize(max(curW, minW), max(curH, minH))
		}
	}
}
func (a *App) applyWindowButtonsTheme(src mygo.ThemeSource) {
	if a.win != nil && !a.opts.DisableDesktop && a.lastButtonsTheme != src {
		a.win.SetWindowButtonsTheme(src)
		a.lastButtonsTheme = src
	}
}
func (a *App) applyAppearanceToHost() {
	if !a.opts.DisableDesktop {
		src := map[appcfg.AppearanceMode]mygo.ThemeSource{appcfg.AppearanceLight: mygo.ThemeLight, appcfg.AppearanceDark: mygo.ThemeDark}[a.effectiveAppearanceMode()]
		mygo.Theme.SetSource(src)
		a.applyWindowButtonsTheme(src)
	}
}
func (a *App) trayTip() string {
	return i18n.T(pick(a.opts.DevMode && a.opts.UseRealData, "t_nav_tray_tooltip_dev_real", pick(a.opts.DevMode, "t_nav_tray_tooltip_dev", "t_nav_tray_tooltip_main")))
}
func (a *App) refreshHostLocaleUI() {
	if a.opts.DisableDesktop {
		return
	}
	onClick(a.win != nil, func() { a.win.SetTitle(a.WindowTitle()) })
	if a.tray != nil && !a.opts.DisableTrayAndHotKey {
		a.tray.SetToolTip(a.trayTip())
		a.refreshTrayMenu()
	}
}
func (a *App) clearDesktopHooks(clearHotKey bool) {
	onClick(clearHotKey && a.registeredHotKey != "", func() { mygo.GlobalShortcut.Unregister(a.registeredHotKey); a.registeredHotKey = "" })
	onClick(a.tray != nil, func() { a.tray.Destroy(); a.tray = nil })
	clearCurrentTrayHandle(a.layout.Root)
}
func (a *App) syncDesktopIntegrations() {
	if !a.desktopTrayEnabled() {
		return
	}
	if !a.cfg.EnableTray {
		a.clearDesktopHooks(false)
	} else {
		if a.tray == nil {
			trayID := pick(a.opts.DevMode && a.opts.UseRealData, "agent-deck-dev-real", pick(a.opts.DevMode, "agent-deck-dev", "agent-deck-main"))
			reapStaleTrayIcons(a.layout.Root)
			if tr, err := mygo.NewTray(mygo.TrayOptions{ID: trayID, Icon: pick(a.opts.DevMode, uikit.DevTrayIconPNG(), uikit.TrayIconPNG()), ToolTip: a.trayTip()}); err == nil {
				tr.OnClick(a.ShowAndFocus)
				a.tray = tr
				recordCurrentTrayHandle(a.layout.Root, trayID)
			}
		}
		a.refreshTrayMenu()
	}
	if acc := strings.TrimSpace(a.cfg.GlobalShortcut); !a.opts.DevMode && a.registeredHotKey != acc {
		if a.registeredHotKey != "" {
			mygo.GlobalShortcut.Unregister(a.registeredHotKey)
			a.registeredHotKey = ""
		}
		if acc != "" && mygo.GlobalShortcut.Register(acc, a.ToggleWindowVisible) == nil {
			a.registeredHotKey = acc
		}
		a.refreshTrayMenu()
	}
}
func (a *App) cleanupDesktopIntegrations() {
	if a.desktopTrayEnabled() {
		a.clearDesktopHooks(true)
	}
}
func (a *App) refreshTrayMenu() {
	if a.tray == nil || !a.desktopTrayEnabled() {
		return
	}
	gwLabel := i18n.T("t_nav_tray_gateway_start")
	if gw, ok := host.LookupService[host.GatewayRuntimePort](a.services); ok && gw.Running() {
		gwLabel = i18n.Tf("t_nav_tray_gateway_stop", i18n.Args{"addr": firstNonEmpty(gw.Addr(), a.cfg.EffectiveGatewayAddr())})
	}
	item := func(lbl, acc string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: lbl, Accelerator: acc, Click: func(*mygo.MenuItem, *mygo.Window) { fn() }}
	}
	a.tray.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		item(i18n.T("t_nav_tray_open"), a.registeredHotKey, a.ShowAndFocus), mygo.Separator(),
		item(gwLabel, "", func() {
			a.UpdateUI(func() {
				if g, ok := host.LookupService[host.GatewayRuntimePort](a.services); ok {
					_ = pick(g.Running(), g.Stop, g.Start)()
					a.refreshTrayMenu()
				}
			})
		}),
		item(i18n.T("t_nav_tray_refresh_all"), "", func() { a.ShowAndFocus(); a.RefreshAll() }),
		item(i18n.T("t_nav_tray_cycle_appearance"), "", func() { a.UpdateUI(a.CycleAppearance) }),
		mygo.Separator(), item(i18n.T("t_nav_tray_quit"), "", mygo.App.Quit),
	}))
}
func (a *App) backgroundLoop() {
	defer applog.Recover("shell", "background_loop", nil)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for n := 1; ; n++ {
		select {
		case <-a.stopCh:
			return
		case now := <-ticker.C:
			if a.quitting {
				return
			}
			tick := n
			a.UpdateUI(func() {
				if !a.quitting {
					a.registry.DispatchTick(now, tick)
					a.evaluateSmartAwakeAt(now)
				}
			})
		}
	}
}
func (a *App) isMainWindowInteractable() bool {
	return !a.hidden.Load() && (a.opts.DisableDesktop || a.win == nil || (!a.win.IsMinimized() && a.win.IsVisible() && a.win.IsFocused()))
}
